package core

import (
	"assetry/internal/core/model"
	"assetry/internal/core/ocrhelper"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	OCRMaxConcurrency = 2
	OCRMaxAttempts    = 2
	ocrClaimScanLimit = 64
)

type OCRJob struct {
	ItemID, AbsolutePath string
	Revision             int64
}

func (s *LibraryStore) NextOCRJob() (OCRJob, bool, error) {
	if err := s.checkThumbQueueWritable("无法领取 OCR 任务"); err != nil {
		return OCRJob{}, false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	mountClause := ""
	if s.hubMode {
		mountClause = ` AND mount_id IN (SELECT id FROM mounts WHERE state = 'online')`
	}
	rows, err := s.db.Query(ctx, `SELECT id FROM items WHERE deleted_at IS NULL AND kind = ? AND ocr_status = ? AND rel_path IS NOT NULL AND rel_path <> ''`+mountClause+` ORDER BY created_at ASC, id ASC LIMIT ?`, string(model.AssetKindImage), string(model.OCRStatusPending), ocrClaimScanLimit)
	if err != nil {
		return OCRJob{}, false, fmt.Errorf("查询待识别图片失败: %w", err)
	}
	for _, raw := range rows.Values {
		dbID := rowInt(raw, 0)
		if dbID <= 0 {
			continue
		}
		id := dbItemID(dbID)
		idx := s.findItemIndex(id)
		if idx < 0 {
			continue
		}
		absPath := s.thumbItemAbsolutePath(s.baseItems[idx])
		if absPath == "" {
			continue
		}
		if err := s.setItemOCRNoSnapshot(id, model.OCRStatus{Kind: model.OCRStatusProcessing, Attempts: s.baseItems[idx].OCR.Attempts + 1}, false); err != nil {
			return OCRJob{}, false, fmt.Errorf("标记条目 %s 为识别中失败: %w", id, err)
		}
		claimed := s.baseItems[idx]
		return OCRJob{ItemID: claimed.ID, Revision: claimed.UpdatedAt.UnixMilli(), AbsolutePath: absPath}, true, nil
	}
	return OCRJob{}, false, nil
}
func (s *LibraryStore) CompleteOCR(job OCRJob, res ocrhelper.OCRHelperResult, runErr error) error {
	if err := s.requireDBReadable("写入 OCR 结果"); err != nil {
		return err
	}
	if strings.TrimSpace(job.ItemID) == "" {
		return fmt.Errorf("OCR 结果缺少条目 id，无法回写")
	}
	idx := s.findItemIndex(job.ItemID)
	if idx < 0 {
		return s.dropOCRResultForDeletedItem(job.ItemID)
	}
	item := s.baseItems[idx]
	if item.OCR.Kind != model.OCRStatusProcessing {
		return nil
	}
	if s.isItemMountOffline(item) || job.Revision != item.UpdatedAt.UnixMilli() || job.AbsolutePath != s.thumbItemAbsolutePath(item) {
		return s.setItemOCRNoSnapshot(item.ID, model.OCRStatus{Kind: model.OCRStatusPending, Attempts: item.OCR.Attempts, Error: "条目在识别期间已变更，本次结果已丢弃，稍后重新识别"}, false)
	}
	kind, text, failure := classifyOCRResult(res, runErr, s.effectiveOCRTimeout())
	next := model.OCRStatus{Kind: kind, Text: text, Error: failure, Attempts: item.OCR.Attempts}
	if kind == model.OCRStatusFailed && item.OCR.Attempts < OCRMaxAttempts {
		next.Kind = model.OCRStatusPending
	}
	hasNewText := next.Kind == model.OCRStatusReady && next.Text != ""
	return s.setItemOCRNoSnapshot(job.ItemID, next, hasNewText)
}
func (s *LibraryStore) RetryOCR(id string) error {
	if s.IsLibraryReadOnly {
		s.notifyMain(model.NoticeError, "当前库处于只读保护模式，OCR 重试已被拦截")
	}
	if err := s.requireDBWritable("重试 OCR"); err != nil {
		return err
	}
	idx := s.findItemIndex(id)
	if idx < 0 {
		return fmt.Errorf("找不到条目: %s", id)
	}
	item := s.baseItems[idx]
	if item.Kind != model.AssetKindImage {
		return fmt.Errorf("「%s」不是图片，没有可执行的 OCR 任务", item.Title)
	}
	if item.OCR.Kind == model.OCRStatusNotApplicable {
		return fmt.Errorf("「%s」不在 OCR 识别范围内", item.Title)
	}
	if item.OCR.Kind == model.OCRStatusReady {
		return fmt.Errorf("「%s」已识别成功，无需重试", item.Title)
	}
	if err := s.setItemOCRNoSnapshot(id, model.OCRStatus{Kind: model.OCRStatusPending}, true); err != nil {
		return err
	}
	s.notifyMain(model.NoticeInfo, fmt.Sprintf("已重新排队识别「%s」", item.Title))
	return nil
}

// setItemOCRNoSnapshot persists OCR status/text to SQLite & FTS without rebuilding MediaSnapshot or item indexes.
func (s *LibraryStore) setItemOCRNoSnapshot(id string, ocr model.OCRStatus, clearTextSearchCache bool) error {
	if s.IsLibraryReadOnly {
		s.notifyMain(model.NoticeError, "当前库处于只读保护模式，OCR 状态写入已被拦截")
		return fmt.Errorf("当前库处于只读保护模式，无法写入 OCR 状态")
	}
	idx := s.findItemIndex(id)
	if idx < 0 {
		return fmt.Errorf("找不到条目: %s", id)
	}
	if s.db == nil {
		return fmt.Errorf("数据库连接未建立，OCR 状态未持久化")
	}
	candidate := cloneItem(s.baseItems[idx])
	candidate.OCR, candidate.UpdatedAt = ocr, s.nowFn()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := (&dbStore{db: s.db}).setItemOCR(ctx, candidate); err != nil {
		s.reportStoreError(err, false)
		return err
	}
	// 不在 baseItems 常驻 OCR 长文本，释放内存；详情和单项查询按需从 ocr_text 加载。
	candidate.OCR.Text = ""
	s.baseItems[idx] = candidate
	s.syncGroupedCacheItem(idx)
	if clearTextSearchCache && len(s.searchCache) > 0 {
		s.searchCache = nil
	}
	return nil
}
func (s *LibraryStore) ResetInterruptedOCR() error {
	if err := s.requireDBWritable("重置 OCR 队列"); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, err := s.db.Execute(ctx, `UPDATE items SET ocr_status = ?, ocr_error = NULL, ocr_attempts = MAX(ocr_attempts - 1, 0), updated_at = ? WHERE ocr_status = ?`, string(model.OCRStatusPending), s.nowFn().UnixMilli(), string(model.OCRStatusProcessing))
	if err != nil {
		msg := fmt.Errorf("重置遗留 OCR 任务失败: %w", err)
		s.notifyMain(model.NoticeError, fmt.Sprintf("%v（OCR 队列可能停滞）", msg))
		return msg
	}
	memChanged := 0
	for i := range s.baseItems {
		if s.baseItems[i].OCR.Kind == model.OCRStatusProcessing {
			s.baseItems[i].OCR.Kind, s.baseItems[i].OCR.Error, s.baseItems[i].UpdatedAt = model.OCRStatusPending, "", s.nowFn()
			if s.baseItems[i].OCR.Attempts > 0 {
				s.baseItems[i].OCR.Attempts--
			}
			memChanged++
		}
	}
	if res.Changes > 0 || memChanged > 0 {
		s.invalidateSearchCache()
	}
	return nil
}
func (s *LibraryStore) PendingOCRCount() int {
	if s.db == nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rows, err := s.db.Query(ctx, `SELECT COUNT(*) FROM items WHERE deleted_at IS NULL AND kind = ? AND ocr_status IN (?, ?)`, string(model.AssetKindImage), string(model.OCRStatusPending), string(model.OCRStatusProcessing))
	if err != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("读取 OCR 队列数量失败：%v", err))
		return 0
	}
	return sqliteCountInt(rows)
}
func (s *LibraryStore) SetOCRClient(c ocrhelper.OCRClient) { s.ocrClient = c }
func (s *LibraryStore) SetOCRTimeout(d time.Duration) {
	if d > 0 {
		s.ocrTimeout = d
	}
}
func (s *LibraryStore) effectiveOCRTimeout() time.Duration {
	if s.ocrTimeout > 0 {
		return s.ocrTimeout
	}
	return 30 * time.Second
}
func (s *LibraryStore) OCRContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), s.effectiveOCRTimeout())
}
func (s *LibraryStore) RunOCRJob(ctx context.Context, job OCRJob) (ocrhelper.OCRHelperResult, error) {
	if strings.TrimSpace(job.AbsolutePath) == "" {
		return ocrhelper.OCRHelperResult{}, fmt.Errorf("OCR 任务缺少图片路径（条目 %s）", job.ItemID)
	}
	client := s.ocrClient
	if client == nil {
		client = ocrhelper.SwiftOCRHelperClient{}
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.effectiveOCRTimeout())
		defer cancel()
	}
	return client.Run(ctx, ocrhelper.OCRRequest{Op: ocrhelper.OCROpOCR, Path: job.AbsolutePath})
}
func (s *LibraryStore) dropOCRResultForDeletedItem(id string) error {
	dbID := parseDBID(id)
	if s.IsLibraryReadOnly || dbID <= 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, err := s.db.Execute(ctx, `UPDATE items SET ocr_status = ?, ocr_error = NULL, updated_at = ? WHERE id = ? AND deleted_at IS NOT NULL AND ocr_status = ?`, string(model.OCRStatusPending), s.nowFn().UnixMilli(), dbID, string(model.OCRStatusProcessing))
	return err
}
func classifyOCRResult(res ocrhelper.OCRHelperResult, runErr error, timeout time.Duration) (model.OCRStatusKind, string, string) {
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
			return model.OCRStatusNoText, "", ""
		}
		return model.OCRStatusReady, res.Text, ""
	case "no_text":
		return model.OCRStatusNoText, "", ""
	case "error":
		code := normalizeOCRCode(res.Code)
		defaults := map[string]string{ocrhelper.OCRCodeUnsupported: "图片格式不受 Apple Vision 支持", ocrhelper.OCRCodeDecodeFailed: "无法解码图片内容", ocrhelper.OCRCodeTimeout: "识别超时"}
		msg := firstNonEmpty(strings.TrimSpace(res.Error), defaults[code], "OCR Helper 调用失败")
		if code == ocrhelper.OCRCodeTimeout {
			msg = fmt.Sprintf("%s（单张超时 %s）", msg, timeout)
		}
		return model.OCRStatusFailed, "", ocrFailureText(code, msg)
	default:
		msg := fmt.Sprintf("OCR Helper 返回未知状态 %q", res.Status)
		if e := strings.TrimSpace(res.Error); e != "" {
			msg += "：" + e
		}
		return model.OCRStatusFailed, "", ocrFailureText(res.Code, msg)
	}
}
func ocrFailureText(code, msg string) string {
	return fmt.Sprintf("%s（错误码 %s）", msg, normalizeOCRCode(code))
}
func normalizeOCRCode(code string) string {
	switch c := strings.ToLower(strings.TrimSpace(code)); c {
	case ocrhelper.OCRCodeUnsupported, ocrhelper.OCRCodeDecodeFailed, ocrhelper.OCRCodeTimeout:
		return c
	default:
		return ocrhelper.OCRCodeIO
	}
}
