package core

import (
	"assetry/internal/core/model"
	"assetry/internal/core/ocrhelper"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// OCRMaxConcurrency 是契约锁定的固定并发上限（S4：1~2 并发，取 2）。
// 队列本身不持有内存计数器：processing 行数就是真实在飞的任务数。
const OCRMaxConcurrency = 2

// OCRMaxAttempts 是自动尝试上限：首次失败后自动重试 1 次，再失败即 failed。
const OCRMaxAttempts = 2

// ocrClaimScanLimit 是单次领取最多跳过的异常 pending 行数，避免一条内存/路径不一致的脏行卡死整条队列。
const ocrClaimScanLimit = 64

// OCRJob 是主线程从队列领取的一次识字任务；携带条目 id 与版本用于回传时丢弃过期结果。
type OCRJob struct {
	ItemID       string
	Revision     int64  // 条目版本：结果回传时若已变化则丢弃
	AbsolutePath string // 待识别图片的绝对路径
}

// NextOCRJob 按 created_at 升序领取下一条 pending 图片并标记 processing，attempts+1。
// 无任务时 ok=false。只在主线程调用（单测注入替身客户端时同样）。
func (s *LibraryStore) NextOCRJob() (job OCRJob, ok bool, err error) {
	if s.IsLibraryDisconnected {
		return OCRJob{}, false, fmt.Errorf("库路径已失联，OCR 队列暂停")
	}
	if s.db == nil {
		return OCRJob{}, false, fmt.Errorf("数据库连接未建立，无法领取 OCR 任务")
	}
	if s.IsLibraryReadOnly {
		return OCRJob{}, false, fmt.Errorf("当前库处于只读保护模式，OCR 任务领取已被拦截")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	claimSQL := `SELECT id FROM items
WHERE deleted_at IS NULL AND kind = ? AND ocr_status = ? AND rel_path IS NOT NULL AND rel_path <> ''
ORDER BY created_at ASC, id ASC LIMIT ?`
	if s.hubMode {
		claimSQL = `SELECT id FROM items
WHERE deleted_at IS NULL AND kind = ? AND ocr_status = ? AND rel_path IS NOT NULL AND rel_path <> ''
  AND mount_id IN (SELECT id FROM mounts WHERE state = 'online')
ORDER BY created_at ASC, id ASC LIMIT ?`
	}
	rows, err := s.db.Query(ctx, claimSQL,
		string(model.AssetKindImage), string(model.OCRStatusPending), ocrClaimScanLimit)
	if err != nil {
		return OCRJob{}, false, fmt.Errorf("查询待识别图片失败: %w", err)
	}
	if len(rows.Values) == 0 {
		return OCRJob{}, false, nil
	}

	for _, raw := range rows.Values {
		if len(raw) == 0 {
			continue
		}
		dbID, castOK := raw[0].(int64)
		if !castOK || dbID <= 0 {
			continue
		}
		id := dbItemID(dbID)

		idx := slices.IndexFunc(s.baseItems, func(a model.AssetItem) bool { return a.ID == id })
		if idx < 0 {
			// 数据库与内存不一致的异常 pending 行直接跳过，不阻断后续正常图片识别
			continue
		}
		// 先算路径再改状态：缺路径时跳过该行，不留下 processing 残局也不卡死整条队列
		absolutePath := s.ocrItemAbsolutePath(s.baseItems[idx])
		if absolutePath == "" {
			continue
		}

		// 状态与尝试次数统一走 SetItemOCR 落库（含 OCR 正文与 FTS 行同步）
		attempts := s.baseItems[idx].OCR.Attempts + 1
		if err := s.SetItemOCR(id, model.OCRStatus{Kind: model.OCRStatusProcessing, Attempts: attempts}); err != nil {
			return OCRJob{}, false, fmt.Errorf("标记条目 %s 为识别中失败: %w", id, err)
		}

		claimed := s.baseItems[idx]
		return OCRJob{
			ItemID:       claimed.ID,
			Revision:     claimed.UpdatedAt.UnixMilli(),
			AbsolutePath: absolutePath,
		}, true, nil
	}

	// 扫描窗口内全是异常 pending 行：安全停止本轮领取而不报错阻塞调用方
	return OCRJob{}, false, nil
}

// CompleteOCR 把 worker 回传的结果写库（ready/no_text/failed），并处理自动重试 1 次。
// 已删除或版本已变的条目结果被丢弃。只在主线程调用。
func (s *LibraryStore) CompleteOCR(job OCRJob, res ocrhelper.OCRHelperResult, runErr error) error {
	if s.IsLibraryDisconnected {
		return fmt.Errorf("库路径已失联，OCR 结果未写入")
	}
	if s.db == nil {
		return fmt.Errorf("数据库连接未建立，OCR 结果未写入")
	}
	if strings.TrimSpace(job.ItemID) == "" {
		return fmt.Errorf("OCR 结果缺少条目 id，无法回写")
	}

	idx := slices.IndexFunc(s.baseItems, func(a model.AssetItem) bool { return a.ID == job.ItemID })
	if idx < 0 {
		// 条目已删除（软删除或彻底移除）：结果没有可落的对象，直接丢弃；
		// 软删除行若还留着 processing，顺手放回 pending，撤回后仍会重新识别。
		return s.dropOCRResultForDeletedItem(job.ItemID)
	}
	item := s.baseItems[idx]

	// 状态已被重启恢复、手动重试等路径改写：这次结果属于过期快照
	if item.OCR.Kind != model.OCRStatusProcessing {
		return nil
	}
	// 若识别期间归属挂载离线，不写入失败/陈旧结果，放回 pending 待恢复在线后再跑
	if s.isItemMountOffline(item) {
		return s.requeueStaleOCRResult(item)
	}
	// 条目版本或文件路径在识别期间变了（编辑、重连、替换文件）：丢弃本次结果并重新排队
	if job.Revision != item.UpdatedAt.UnixMilli() || job.AbsolutePath != s.ocrItemAbsolutePath(item) {
		return s.requeueStaleOCRResult(item)
	}

	kind, text, failure := classifyOCRResult(res, runErr, s.effectiveOCRTimeout())
	if kind != model.OCRStatusFailed {
		if err := s.SetItemOCR(job.ItemID, model.OCRStatus{Kind: kind, Text: text, Attempts: item.OCR.Attempts}); err != nil {
			return err
		}
		s.invalidateSearchCache()
		return nil
	}

	if item.OCR.Attempts < OCRMaxAttempts {
		// 首次失败：自动重试 1 次，累计尝试次数保留，错误原因先记下
		if err := s.SetItemOCR(job.ItemID, model.OCRStatus{Kind: model.OCRStatusPending, Error: failure, Attempts: item.OCR.Attempts}); err != nil {
			return err
		}
		s.invalidateSearchCache()
		return nil
	}
	if err := s.SetItemOCR(job.ItemID, model.OCRStatus{Kind: model.OCRStatusFailed, Error: failure, Attempts: item.OCR.Attempts}); err != nil {
		return err
	}
	s.invalidateSearchCache()
	return nil
}

// RetryOCR 手动重试：ocr_attempts 清零并置 pending。
func (s *LibraryStore) RetryOCR(id string) error {
	if s.IsLibraryDisconnected {
		return fmt.Errorf("库路径已失联，无法重试 OCR")
	}
	if s.IsLibraryReadOnly {
		s.notifyMain(model.NoticeError, "当前库处于只读保护模式，OCR 重试已被拦截")
		return fmt.Errorf("当前库处于只读保护模式，无法重试 OCR")
	}
	if s.db == nil {
		return fmt.Errorf("数据库连接未建立，无法重试 OCR")
	}
	idx := slices.IndexFunc(s.baseItems, func(a model.AssetItem) bool { return a.ID == id })
	if idx < 0 {
		return fmt.Errorf("找不到条目: %s", id)
	}
	item := s.baseItems[idx]
	if item.Kind != model.AssetKindImage {
		return fmt.Errorf("「%s」不是图片，没有可执行的 OCR 任务", item.Title)
	}
	switch item.OCR.Kind {
	case model.OCRStatusNotApplicable:
		return fmt.Errorf("「%s」不在 OCR 识别范围内", item.Title)
	case model.OCRStatusReady:
		// 已有真实正文，重试会先清空正文再重跑，不静默丢数据
		return fmt.Errorf("「%s」已识别成功，无需重试", item.Title)
	}

	if err := s.SetItemOCR(id, model.OCRStatus{Kind: model.OCRStatusPending}); err != nil {
		return err
	}
	s.invalidateSearchCache()
	s.notifyMain(model.NoticeInfo, fmt.Sprintf("已重新排队识别「%s」", item.Title))
	return nil
}

// ResetInterruptedOCR 打开可写库时把遗留 processing 改回 pending。
// 队列以 SQLite 为准，进程被杀时不会有内存状态需要清理，只复位库里的在飞标记。
func (s *LibraryStore) ResetInterruptedOCR() error {
	if s.db == nil {
		return fmt.Errorf("数据库连接未建立，无法重置 OCR 队列")
	}
	if s.IsLibraryReadOnly {
		return fmt.Errorf("当前库处于只读保护模式，无法重置 OCR 队列")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	nowMs := s.nowFn().UnixMilli()
	// 软删除行的 processing 也一起复位：撤回之后仍能重新识别，不会永久卡在识别中。
	// processing 与 pending 在 FTS 里都不贡献正文，因此这条只改状态、不需要重建 FTS 行。
	// attempts 回退 1：被中断的领取（退出/崩溃/切库）不算一次真实尝试，否则重开后第一次真实失败
	// 就会因预算已被中断烧掉而直接 failed，契约里的「自动重试 1 次」被静默吞掉。保留更早的真实失败次数。
	res, err := s.db.Execute(ctx, `UPDATE items SET ocr_status = ?, ocr_error = NULL, ocr_attempts = MAX(ocr_attempts - 1, 0), updated_at = ? WHERE ocr_status = ?`,
		string(model.OCRStatusPending), nowMs, string(model.OCRStatusProcessing))
	if err != nil {
		msg := fmt.Errorf("重置遗留 OCR 任务失败: %w", err)
		s.notifyMain(model.NoticeError, fmt.Sprintf("%v（OCR 队列可能停滞）", msg))
		return msg
	}

	memoryChanged := 0
	for i := range s.baseItems {
		if s.baseItems[i].OCR.Kind != model.OCRStatusProcessing {
			continue
		}
		s.baseItems[i].OCR.Kind = model.OCRStatusPending
		s.baseItems[i].OCR.Error = ""
		if s.baseItems[i].OCR.Attempts > 0 {
			s.baseItems[i].OCR.Attempts--
		}
		s.baseItems[i].UpdatedAt = s.nowFn()
		memoryChanged++
	}
	if res.Changes > 0 || memoryChanged > 0 {
		s.invalidateSearchCache()
	}
	return nil
}

// PendingOCRCount 返回 pending + processing 的任务数（供 UI 展示/调度判断）。
func (s *LibraryStore) PendingOCRCount() int {
	if s.db == nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rows, err := s.db.Query(ctx, `SELECT COUNT(*) FROM items
WHERE deleted_at IS NULL AND kind = ? AND ocr_status IN (?, ?)`,
		string(model.AssetKindImage), string(model.OCRStatusPending), string(model.OCRStatusProcessing))
	if err != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("读取 OCR 队列数量失败：%v", err))
		return 0
	}
	if len(rows.Values) == 0 || len(rows.Values[0]) == 0 {
		return 0
	}
	// sqlite 插件可能按列类型返回 int64 或 float64，两种都认
	switch n := rows.Values[0][0].(type) {
	case int64:
		return int(n)
	case float64:
		return int(n)
	default:
		return 0
	}
}

// SetOCRClient 注入 Helper 客户端（单测用替身）；nil 恢复 Swift 子进程实现。
func (s *LibraryStore) SetOCRClient(c ocrhelper.OCRClient) {
	s.ocrClient = c
}

// SetOCRTimeout 设置单张超时（默认 30s，单测可注入更短值）。
func (s *LibraryStore) SetOCRTimeout(d time.Duration) {
	if d > 0 {
		s.ocrTimeout = d
	}
}

// OCRContext 返回带超时的 context，供 worker 起子进程。
func (s *LibraryStore) OCRContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), s.effectiveOCRTimeout())
}

// RunOCRJob 用当前注入的客户端（nil 时回落到 Swift 子进程实现）跑一次任务。
// worker 在独立 goroutine 里调用；本方法不写数据库，结果必须回到主线程交给 CompleteOCR。
func (s *LibraryStore) RunOCRJob(ctx context.Context, job OCRJob) (ocrhelper.OCRHelperResult, error) {
	if strings.TrimSpace(job.AbsolutePath) == "" {
		return ocrhelper.OCRHelperResult{}, fmt.Errorf("OCR 任务缺少图片路径（条目 %s）", job.ItemID)
	}
	client := s.ocrClient
	if client == nil {
		client = ocrhelper.SwiftOCRHelperClient{}
	}
	// 调用方没带 deadline 时补上库配置的单张超时，防止子进程卡死
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.effectiveOCRTimeout())
		defer cancel()
	}
	return client.Run(ctx, ocrhelper.OCRRequest{Op: ocrhelper.OCROpOCR, Path: job.AbsolutePath})
}

// effectiveOCRTimeout 返回实际生效的单张超时（未配置时回落到默认 30 s）。
func (s *LibraryStore) effectiveOCRTimeout() time.Duration {
	if s.ocrTimeout > 0 {
		return s.ocrTimeout
	}
	return 30 * time.Second
}

// ocrItemAbsolutePath 返回条目的图片绝对路径：优先内存里的本地路径，否则按条目挂载根拼相对路径。
func (s *LibraryStore) ocrItemAbsolutePath(item model.AssetItem) string {
	if path := strings.TrimSpace(item.LocalFilePath); path != "" {
		return path
	}
	return s.ItemAbsPath(item)
}

// requeueStaleOCRResult 丢弃过期结果后把仍在识别的条目放回 pending，避免永久卡在 processing。
func (s *LibraryStore) requeueStaleOCRResult(item model.AssetItem) error {
	if item.OCR.Kind != model.OCRStatusProcessing {
		return nil
	}
	status := model.OCRStatus{
		Kind:     model.OCRStatusPending,
		Attempts: item.OCR.Attempts,
		Error:    "条目在识别期间已变更，本次结果已丢弃，稍后重新识别",
	}
	if err := s.SetItemOCR(item.ID, status); err != nil {
		return err
	}
	s.invalidateSearchCache()
	return nil
}

// dropOCRResultForDeletedItem 丢弃已删除条目的结果；软删除行上残留的 processing 复位为 pending。
func (s *LibraryStore) dropOCRResultForDeletedItem(id string) error {
	if s.IsLibraryReadOnly {
		return nil
	}
	dbID := parseDBID(id)
	if dbID <= 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := s.db.Execute(ctx, `UPDATE items SET ocr_status = ?, ocr_error = NULL, updated_at = ?
WHERE id = ? AND deleted_at IS NOT NULL AND ocr_status = ?`,
		string(model.OCRStatusPending), s.nowFn().UnixMilli(), dbID, string(model.OCRStatusProcessing)); err != nil {
		return fmt.Errorf("清理已删除条目的 OCR 状态失败: %w", err)
	}
	return nil
}

// classifyOCRResult 把一次 Helper 调用归一成三类结果：
// ready（有真实正文）、no_text（确认无字）、failed（附错误码与中文原因）。
func classifyOCRResult(res ocrhelper.OCRHelperResult, runErr error, timeout time.Duration) (kind model.OCRStatusKind, text string, failure string) {
	if runErr != nil {
		if errors.Is(runErr, context.DeadlineExceeded) {
			return model.OCRStatusFailed, "", ocrFailureText(ocrhelper.OCRCodeTimeout, fmt.Sprintf("识别超时（%s）", timeout))
		}
		if errors.Is(runErr, context.Canceled) {
			return model.OCRStatusFailed, "", ocrFailureText(ocrhelper.OCRCodeTimeout, "识别被取消")
		}
		return model.OCRStatusFailed, "", ocrFailureText(ocrhelper.OCRCodeIO, runErr.Error())
	}

	switch strings.TrimSpace(res.Status) {
	case "ready":
		if strings.TrimSpace(res.Text) == "" {
			// 有字才算 ready；空正文谎报成 ready 会污染搜索
			return model.OCRStatusNoText, "", ""
		}
		return model.OCRStatusReady, res.Text, ""
	case "no_text":
		return model.OCRStatusNoText, "", ""
	case "error":
		code := normalizeOCRCode(res.Code)
		message := strings.TrimSpace(res.Error)
		if message == "" {
			message = ocrCodeDefaultMessage(code)
		}
		if code == ocrhelper.OCRCodeTimeout {
			message = fmt.Sprintf("%s（单张超时 %s）", message, timeout)
		}
		return model.OCRStatusFailed, "", ocrFailureText(code, message)
	default:
		code := normalizeOCRCode(res.Code)
		message := fmt.Sprintf("OCR Helper 返回未知状态 %q", res.Status)
		if msg := strings.TrimSpace(res.Error); msg != "" {
			message += "：" + msg
		}
		return model.OCRStatusFailed, "", ocrFailureText(code, message)
	}
}

// ocrFailureText 统一失败文案：「中文原因（错误码 xxx）」，落库后界面可直接展示。
func ocrFailureText(code, message string) string {
	return fmt.Sprintf("%s（错误码 %s）", message, normalizeOCRCode(code))
}

// normalizeOCRCode 只允许契约里的四个错误码，其余（含空）统一按 io 处理。
func normalizeOCRCode(code string) string {
	switch strings.ToLower(strings.TrimSpace(code)) {
	case ocrhelper.OCRCodeUnsupported:
		return ocrhelper.OCRCodeUnsupported
	case ocrhelper.OCRCodeDecodeFailed:
		return ocrhelper.OCRCodeDecodeFailed
	case ocrhelper.OCRCodeTimeout:
		return ocrhelper.OCRCodeTimeout
	default:
		return ocrhelper.OCRCodeIO
	}
}

// ocrCodeDefaultMessage 返回各错误码的兜底中文说明（Helper 没给说明时使用）。
func ocrCodeDefaultMessage(code string) string {
	switch normalizeOCRCode(code) {
	case ocrhelper.OCRCodeUnsupported:
		return "图片格式不受 Apple Vision 支持"
	case ocrhelper.OCRCodeDecodeFailed:
		return "无法解码图片内容"
	case ocrhelper.OCRCodeTimeout:
		return "识别超时"
	default:
		return "OCR Helper 调用失败"
	}
}
