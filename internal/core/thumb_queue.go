package core

import (
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/ocrhelper"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// PosterFetchFunc 是视频帖轻封面图下载器的注入签名：由 UI 层复用 bridge.ImageFetcher 实现
// （含防 SSRF、大小上限、系统代理），core 不反向 import bridge，避免包循环依赖。
// referer 为帖子原始地址；与下载失败相关的错误由调用方当作「缩略图失败」优雅降级。
type PosterFetchFunc func(ctx context.Context, posterURL, referer string) ([]byte, error)

// ThumbJob 描述一次缩略图生成任务：复用 OCR Helper 协议（Op="thumb"），输出到库内 thumbs/ 目录；
// 视频帖轻封面图走另一条路：PosterURL 非空时由注入的下载器拉取，不调用 Swift Helper。
type ThumbJob struct {
	ItemID       string
	Revision     int64  // 条目内存版本号（严格单调递增计数器）：结果回传时若已变化则丢弃
	AbsolutePath string // 待生成缩略图的原始文件绝对路径（视频帖封面图任务为空）
	OutPath      string // 目标 jpg 路径（Go 侧落位前用 .tmp 中转）
	// PosterURL / PosterReferer 非空时表示这是一条「视频帖轻封面图」任务：
	// 用注入的 PosterFetchFunc 下载 PosterURL，并把 PosterReferer 作为 Referer 发送。
	PosterURL     string
	PosterReferer string
}

// thumbHelperDefaultTimeout 是单次 Helper 缩略图调用的兜底超时，语义对齐 ocrHelperDefaultTimeout。
const thumbHelperDefaultTimeout = 30 * time.Second

// thumbMaxAttempts 是缩略图自动尝试上限：首次失败回 pending 自动重试 1 次，第二次才 failed。
// 与 OCR 不同，items 表没有 thumb_attempts 列（S5 零 DDL），次数只记在本进程内存里：
// 进程重启后清零可以接受——重启后又拿到一次自动重试，不会把条目永久钉死在 failed。
const thumbMaxAttempts = 2

// thumbClaimScanLimit 是单次领取最多跳过的「无合法封面图地址的链接」数量：
// 旧库里可能成批躺着 pending 链接条目，这里逐个校正为 not_applicable，但不会无限循环。
const thumbClaimScanLimit = 64

// posterThumbMaxBytes 是视频帖封面图的字节上限（与图片下载器默认上限同量级，防异常巨型响应）。
const posterThumbMaxBytes = 20 << 20

// thumbApplicable 判断条目是否在缩略图适用范围内：
//   - 普通文件条目：非 link/note 且 rel_path 非空（managed 与 in_place 都适用）；
//   - 链接条目：只有带 non-empty poster_url 的视频帖 / 动图帖适用（轻封面图）。
func thumbApplicable(item model.AssetItem) bool {
	if item.Kind == model.AssetKindLink {
		return strings.TrimSpace(item.ExternalPosterURL) != ""
	}
	if item.Kind == model.AssetKindNote {
		return false
	}
	return strings.TrimSpace(item.RelativePath) != ""
}

// thumbItemAbsolutePath 返回条目原文件的绝对路径：优先内存里的本地路径，否则按库根拼相对路径。
func (s *LibraryStore) thumbItemAbsolutePath(item model.AssetItem) string {
	if path := strings.TrimSpace(item.LocalFilePath); path != "" {
		return path
	}
	return s.ItemAbsPath(item)
}

// thumbStagingPath 返回 Helper 输出用的中转路径：<库>/.assetry/thumbs/<id>.jpg.tmp。
func thumbStagingPath(loc libfs.LibraryLocation, id string) string {
	return filepath.Join(loc.ThumbsDirPath(), id+".jpg.tmp")
}

// thumbFinalPath 返回缩略图正式落位路径：<库>/.assetry/thumbs/<id>.jpg。
func thumbFinalPath(loc libfs.LibraryLocation, id string) string {
	return filepath.Join(loc.ThumbsDirPath(), id+".jpg")
}

// thumbDisplayPath 返回条目应当展示的缩略图路径：只有 ready 且条目在适用范围内才给路径。
func thumbDisplayPath(loc *libfs.LibraryLocation, item model.AssetItem, status model.OCRStatusKind) string {
	if loc == nil || status != model.OCRStatusReady || !thumbApplicable(item) {
		return ""
	}
	return thumbFinalPath(*loc, item.ID)
}

// NextThumbJob 按 created_at 升序领取下一条待生成缩略图的条目并标记 processing。
// 适用范围：普通文件（kind 非 link/note 且 rel_path 非空）；视频帖链接另要求 external_meta 里有合法封面图地址。
// 链接条目解析不出合法 http/https 封面时直接校正为 not_applicable 并跳过（不写 files/、不报错）。
// 无任务时 ok=false。只在主线程调用。
func (s *LibraryStore) NextThumbJob() (job ThumbJob, ok bool, err error) {
	if s.IsLibraryDisconnected {
		return ThumbJob{}, false, fmt.Errorf("库路径已失联，缩略图队列暂停")
	}
	if s.db == nil {
		return ThumbJob{}, false, fmt.Errorf("数据库连接未建立，无法领取缩略图任务")
	}
	if s.IsLibraryReadOnly {
		return ThumbJob{}, false, fmt.Errorf("当前库处于只读保护模式，缩略图任务领取已被拦截")
	}
	if s.CurrentLocation == nil {
		return ThumbJob{}, false, fmt.Errorf("尚未挂载资产库，无法领取缩略图任务")
	}
	loc := *s.CurrentLocation

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	claimSQL := `SELECT id FROM items
WHERE deleted_at IS NULL AND thumb_status = ?
  AND ((kind NOT IN (?, ?) AND rel_path IS NOT NULL AND rel_path <> '') OR kind = ?)
ORDER BY created_at ASC, id ASC LIMIT ?`
	if s.hubMode {
		claimSQL = `SELECT id FROM items
WHERE deleted_at IS NULL AND thumb_status = ?
  AND ((kind NOT IN (?, ?) AND rel_path IS NOT NULL AND rel_path <> '' AND mount_id IN (SELECT id FROM mounts WHERE state = 'online')) OR kind = ?)
ORDER BY created_at ASC, id ASC LIMIT ?`
	}
	rows, err := s.db.Query(ctx, claimSQL,
		string(model.OCRStatusPending), string(model.AssetKindLink), string(model.AssetKindNote), string(model.AssetKindLink), thumbClaimScanLimit)
	cancel()
	if err != nil {
		return ThumbJob{}, false, fmt.Errorf("查询待生成缩略图的条目失败: %w", err)
	}
	if len(rows.Values) == 0 {
		return ThumbJob{}, false, nil
	}

	s.ensureItemIndexes()
	var firstSkipErr error
	for _, row := range rows.Values {
		if len(row) == 0 {
			continue
		}
		dbID, castOK := row[0].(int64)
		if !castOK || dbID <= 0 {
			continue
		}
		id := dbItemID(dbID)

		idx, ok := s.itemIndexByID[id]
		if !ok || idx < 0 || idx >= len(s.baseItems) || s.baseItems[idx].ID != id {
			// 单条内存缺失不饿死整条缩略图队列：记录错误继续扫描后续候选
			if firstSkipErr == nil {
				firstSkipErr = fmt.Errorf("待生成缩略图条目 %s 不在当前内存列表中（数据库与内存不一致）", id)
			}
			continue
		}
		claimed := s.baseItems[idx]

		// 链接条目：只有视频帖轻封面图才会进队列；解析不出合法地址就校正为不适用并继续找下一条
		if claimed.Kind == model.AssetKindLink {
			posterURL := strings.TrimSpace(claimed.ExternalPosterURL)
			if _, valid := model.ParseHTTPURL(posterURL); !valid {
				if err := s.setItemThumbStatus(id, model.OCRStatusNotApplicable); err != nil {
					return ThumbJob{}, false, fmt.Errorf("校正链接条目 %s 的缩略图状态失败: %w", id, err)
				}
				continue
			}
			return s.claimThumbJob(claimed, loc, ThumbJob{PosterURL: posterURL, PosterReferer: strings.TrimSpace(claimed.SourceURL)})
		}

		// 文件条目：缺路径时跳过避免单条脏行卡死整条队列
		absolutePath := s.thumbItemAbsolutePath(claimed)
		if absolutePath == "" {
			if firstSkipErr == nil {
				firstSkipErr = fmt.Errorf("条目 %s 缺少可生成缩略图的文件路径", id)
			}
			continue
		}
		return s.claimThumbJob(claimed, loc, ThumbJob{AbsolutePath: absolutePath})
	}
	if firstSkipErr != nil {
		return ThumbJob{}, false, firstSkipErr
	}
	return ThumbJob{}, false, nil
}

// claimThumbJob 把一个候选标记为 processing 并生成带版本号的领取任务。
// 每次领取都分配一个全新的版本号：它同时充当「这次领取的令牌」，
// 旧任务的结果回传时版本必然不等，不会被当成当前任务的结果。
// 用严格单调递增的计数器而不是 updated_at 毫秒：同一毫秒内的多次内容变化用毫秒无法区分。
func (s *LibraryStore) claimThumbJob(item model.AssetItem, loc libfs.LibraryLocation, job ThumbJob) (ThumbJob, bool, error) {
	if err := s.setItemThumbStatus(item.ID, model.OCRStatusProcessing); err != nil {
		return ThumbJob{}, false, fmt.Errorf("标记条目 %s 为缩略图生成中失败: %w", item.ID, err)
	}
	revision := s.bumpItemRevision(item.ID)
	if s.thumbInflight == nil {
		s.thumbInflight = make(map[string]int64)
	}
	s.thumbInflight[item.ID] = revision
	job.ItemID = item.ID
	job.Revision = revision
	job.OutPath = thumbStagingPath(loc, item.ID)
	return job, true, nil
}

// CompleteThumb 把 worker 回传的缩略图结果写库（ready/failed），并处理自动重试 1 次。
// 已删除或版本已变的条目结果被丢弃。只在主线程调用。
func (s *LibraryStore) CompleteThumb(job ThumbJob, res ocrhelper.OCRHelperResult, runErr error) error {
	if s.IsLibraryDisconnected {
		return fmt.Errorf("库路径已失联，缩略图结果未写入")
	}
	if s.db == nil {
		return fmt.Errorf("数据库连接未建立，缩略图结果未写入")
	}
	if s.IsLibraryReadOnly {
		return fmt.Errorf("当前库处于只读保护模式，无法写入缩略图结果")
	}
	if strings.TrimSpace(job.ItemID) == "" {
		return fmt.Errorf("缩略图结果缺少条目 id，无法回写")
	}

	idx := slices.IndexFunc(s.baseItems, func(a model.AssetItem) bool { return a.ID == job.ItemID })
	if idx < 0 {
		// 条目已删除（软删除或彻底移除）：结果没有可落的对象，直接丢弃；
		// 软删除行若还留着 processing，顺手放回 pending，撤回后仍会重新生成。
		s.discardThumbStagingFile(job)
		s.releaseThumbInflight(job)
		return s.dropThumbResultForDeletedItem(job.ItemID)
	}
	item := s.baseItems[idx]

	// 本次结果不是「当前在飞的领取」：更晚的领取已经接手这个条目，本次结果属于过期快照。
	// 什么都不动（连共享的 .tmp 也不删，它可能已经是新任务写的输出）。
	if !s.thumbJobOwnsClaim(job) {
		return nil
	}

	// 状态已被重启恢复、手动重试等路径改写：这次结果属于过期快照
	if item.ThumbStatus != model.OCRStatusProcessing {
		s.discardThumbStagingFile(job)
		s.releaseThumbInflight(job)
		return nil
	}
	// 若生成期间归属挂载变离线，丢弃暂存并放回 pending，不写失败结果
	if s.isItemMountOffline(item) {
		s.discardThumbStagingFile(job)
		s.releaseThumbInflight(job)
		return s.requeueStaleThumbResult(item)
	}
	// 条目版本或文件路径在生成期间变了（编辑、重连、替换文件）：丢弃本次结果并重新排队
	if !s.thumbJobMatchesItem(job, item) {
		s.discardThumbStagingFile(job)
		s.releaseThumbInflight(job)
		return s.requeueStaleThumbResult(item)
	}

	if runErr != nil || strings.TrimSpace(res.Status) != "ready" {
		return s.failThumb(job, item, thumbFailureCause(res, runErr, s.effectiveThumbTimeout()))
	}
	// Helper 成功写完 .tmp 后才允许原子改名成正式文件：改名失败一律按失败处理，绝不写假 ready
	if err := s.promoteThumbFile(job); err != nil {
		return s.failThumb(job, item, err)
	}
	s.clearThumbAttempts(job.ItemID)
	s.releaseThumbInflight(job)
	if err := s.setItemThumbStatus(job.ItemID, model.OCRStatusReady); err != nil {
		// 缩略图文件已落位但写数据库失败。此时绝不能把条目留在 processing：
		// NextThumbJob 只领 pending，留在 processing 就永久卡死，没有任何自动/手动路径能救回来。
		return s.rollbackThumbStatusToPending(job.ItemID, err)
	}
	return nil
}

// thumbJobMatchesItem 判定回传结果是否仍对应条目当前事实（过期快照校验）：
//   - 视频帖轻封面图（job.PosterURL 非空）：版本一致 + 封面地址未变 + 条目仍没有本地原文件；
//   - 本地文件缩略图（job.PosterURL 为空）：版本一致 + 原文件路径未变。
func (s *LibraryStore) thumbJobMatchesItem(job ThumbJob, item model.AssetItem) bool {
	if job.Revision != s.itemRevision(item.ID) {
		return false
	}
	if strings.TrimSpace(job.PosterURL) != "" {
		return job.PosterURL == strings.TrimSpace(item.ExternalPosterURL) && s.thumbItemAbsolutePath(item) == ""
	}
	return job.AbsolutePath == s.thumbItemAbsolutePath(item)
}

// rollbackThumbStatusToPending 是「文件已改名成功、但写 ready 失败」的兜底：
// 立即尝试把状态写回 pending，让 NextThumbJob 还能重新领到它重试；两次写库都失败才算真失败。
// 注意：若数据库连接本身已不可用（连接已关/盘掉），pending 也写不进去，那是「数据库层面」不可救，
// 不属于状态机漏洞；此时至少不吞错、并把内存状态校正为 pending，不把界面永久钉在生成中。
func (s *LibraryStore) rollbackThumbStatusToPending(id string, readyErr error) error {
	if pendingErr := s.setItemThumbStatus(id, model.OCRStatusPending); pendingErr == nil {
		msg := fmt.Errorf("缩略图已落位但写入 ready 失败（已回退 pending 等待重试）: %w", readyErr)
		s.notifyMain(model.NoticeError, msg.Error())
		return msg
	}
	// 数据库彻底不可用：内存状态必须与 pending 一致，否则界面会永远显示「生成中」
	s.forceThumbStatusInMemory(id, model.OCRStatusPending)
	msg := fmt.Errorf("缩略图已落位但写入 ready 失败（%v），且回退 pending 也失败（数据库当前不可用，下次写库成功后由重启复位兜底）", readyErr)
	s.notifyMain(model.NoticeError, msg.Error())
	return msg
}

// RetryThumb 清零重试计数并将条目缩略图状态置回 pending，供检查器/卡片手动重试按钮调用。
func (s *LibraryStore) RetryThumb(id string) error {
	if s.IsLibraryDisconnected {
		return fmt.Errorf("库路径已失联，无法重试缩略图")
	}
	if s.IsLibraryReadOnly {
		return fmt.Errorf("当前库处于只读保护模式，无法重试缩略图")
	}
	if s.db == nil {
		return fmt.Errorf("数据库连接未建立，无法重试缩略图")
	}
	idx := slices.IndexFunc(s.baseItems, func(a model.AssetItem) bool { return a.ID == id })
	if idx < 0 {
		return fmt.Errorf("找不到条目: %s", id)
	}
	item := s.baseItems[idx]
	if !thumbApplicable(item) {
		return fmt.Errorf("「%s」不在缩略图生成范围内", item.Title)
	}
	if item.ThumbStatus == model.OCRStatusReady {
		return fmt.Errorf("「%s」已有缩略图，无需重试", item.Title)
	}

	s.clearThumbAttempts(id)
	if err := s.setItemThumbStatus(id, model.OCRStatusPending); err != nil {
		return err
	}
	s.notifyMain(model.NoticeInfo, fmt.Sprintf("已重新排队生成缩略图「%s」", item.Title))
	return nil
}

// ResetInterruptedThumb 在可写打开库时，把上次进程遗留的 processing 缩略图任务放回 pending。
// 与 OCR 一致：队列以 SQLite 为准，进程被杀时只有库里的在飞标记需要复位。
func (s *LibraryStore) ResetInterruptedThumb() error {
	if s.db == nil {
		return fmt.Errorf("数据库连接未建立，无法重置缩略图队列")
	}
	if s.IsLibraryReadOnly {
		return fmt.Errorf("当前库处于只读保护模式，无法重置缩略图队列")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	// 软删除行的 processing 也一起复位：撤回之后仍能重新生成，不会永久卡在生成中。
	// 这里刻意不加 kind/rel_path/deleted_at 任何附加条件——只要库里还写着 processing 就一律收回 pending，
	// 否则任何一条边界状态（软删除行、被改成 processing 的非适用条目）都会成为永久卡死的漏洞。
	// 不改 updated_at：缩略图状态变化不是内容变化，不该让在飞的 OCR 任务误判版本过期。
	res, err := s.db.Execute(ctx, `UPDATE items SET thumb_status = ? WHERE thumb_status = ?`,
		string(model.OCRStatusPending), string(model.OCRStatusProcessing))
	if err != nil {
		msg := fmt.Errorf("重置遗留缩略图任务失败: %w", err)
		s.notifyMain(model.NoticeError, fmt.Sprintf("%v（缩略图队列可能停滞）", msg))
		return msg
	}

	memoryChanged := 0
	for i := range s.baseItems {
		if s.baseItems[i].ThumbStatus != model.OCRStatusProcessing {
			continue
		}
		s.baseItems[i].ThumbStatus = model.OCRStatusPending
		s.baseItems[i].ThumbPath = ""
		memoryChanged++
	}
	// 被中断的领取不算一次真实尝试：清零内存重试计数，重开后仍享受「自动重试 1 次」
	clear(s.thumbAttemptsByID)
	// 上次进程的在飞任务随进程一起消失，内存里的归属记录一并作废
	clear(s.thumbInflight)
	if res.Changes > 0 || memoryChanged > 0 {
		s.invalidateSearchCache()
	}
	return nil
}

// PendingThumbCount 返回当前等待生成缩略图的条目数（pending + processing），供 UI 展示队列进度；
// 同时覆盖普通文件与带 poster_url 的视频帖。
func (s *LibraryStore) PendingThumbCount() int {
	if s.db == nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rows, err := s.db.Query(ctx, `SELECT COUNT(*) FROM items
WHERE deleted_at IS NULL AND thumb_status IN (?, ?)
  AND ((kind NOT IN (?, ?) AND rel_path IS NOT NULL AND rel_path <> '')
       OR (kind = ? AND IFNULL(external_meta, '') LIKE '%poster_url%'))`,
		string(model.OCRStatusPending), string(model.OCRStatusProcessing),
		string(model.AssetKindLink), string(model.AssetKindNote), string(model.AssetKindLink))
	if err != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("读取缩略图队列数量失败：%v", err))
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

// SetThumbClient 注入缩略图 Helper 客户端（可替身用于单测）。
func (s *LibraryStore) SetThumbClient(c ocrhelper.OCRClient) {
	s.thumbClient = c
}

// SetPosterFetcher 注入视频帖轻封面图下载器（UI 层用 bridge.ImageFetcher 实现，含防 SSRF 校验）；
// 传 nil 表示没有可用的下载器：封面图任务会明确失败并优雅降级为占位卡，绝不写假缩略图。
func (s *LibraryStore) SetPosterFetcher(fn PosterFetchFunc) {
	if s == nil {
		return
	}
	s.posterFetcher = fn
}

// SetThumbTimeout 覆盖缩略图 Helper 调用超时（默认 30s）。
func (s *LibraryStore) SetThumbTimeout(d time.Duration) {
	s.thumbTimeout = d
}

// effectiveThumbTimeout 返回当前生效的缩略图超时：未设置时回退默认值。
func (s *LibraryStore) effectiveThumbTimeout() time.Duration {
	if s.thumbTimeout > 0 {
		return s.thumbTimeout
	}
	return thumbHelperDefaultTimeout
}

// ThumbContext 返回带缩略图默认超时的 context，供主线程派发 worker 前调用。
func (s *LibraryStore) ThumbContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), s.effectiveThumbTimeout())
}

// RunThumbJob 在 worker goroutine 中执行一次缩略图生成：
//   - job.PosterURL 非空：调用注入的封面图下载器拉取字节并原子写入 job.OutPath；
//   - 否则：调用 Swift Helper 从原文件生成缩略图。
//
// 不接触主线程状态；结果必须回到主线程交给 CompleteThumb。
func (s *LibraryStore) RunThumbJob(ctx context.Context, job ThumbJob) (ocrhelper.OCRHelperResult, error) {
	if strings.TrimSpace(job.OutPath) == "" {
		return ocrhelper.OCRHelperResult{}, fmt.Errorf("缩略图任务缺少输出路径（条目 %s）", job.ItemID)
	}
	// thumbs 目录正常由 PrepareLibraryStructure 建好；这里补一次，避免目录被用户删掉后整队列失败
	if err := os.MkdirAll(filepath.Dir(job.OutPath), 0o755); err != nil {
		return ocrhelper.OCRHelperResult{}, fmt.Errorf("创建缩略图输出目录失败: %w", err)
	}

	if posterURL := strings.TrimSpace(job.PosterURL); posterURL != "" {
		return s.runPosterThumbJob(ctx, job, posterURL)
	}

	if strings.TrimSpace(job.AbsolutePath) == "" {
		return ocrhelper.OCRHelperResult{}, fmt.Errorf("缩略图任务缺少原文件路径（条目 %s）", job.ItemID)
	}
	client := s.thumbClient
	if client == nil {
		client = ocrhelper.SwiftOCRHelperClient{}
	}
	// 调用方没带 deadline 时补上库配置的单张超时，防止子进程卡死
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.effectiveThumbTimeout())
		defer cancel()
	}
	return client.Run(ctx, ocrhelper.OCRRequest{Op: ocrhelper.OCROpThumb, Path: job.AbsolutePath, Out: job.OutPath})
}

// runPosterThumbJob 拉取视频帖轻封面图并原子写入 .jpg.tmp：
// 只写 <库>/.assetry/thumbs/，绝不写 files/，也不碰用户原文件。
func (s *LibraryStore) runPosterThumbJob(ctx context.Context, job ThumbJob, posterURL string) (ocrhelper.OCRHelperResult, error) {
	if _, ok := model.ParseHTTPURL(posterURL); !ok {
		return ocrhelper.OCRHelperResult{}, fmt.Errorf("封面图地址不合法（必须是 http/https）：%s", posterURL)
	}
	fetch := s.posterFetcher
	if fetch == nil {
		return ocrhelper.OCRHelperResult{}, fmt.Errorf("未配置封面图下载器，无法拉取视频帖封面（条目 %s）", job.ItemID)
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.effectiveThumbTimeout())
		defer cancel()
	}
	data, err := fetch(ctx, posterURL, strings.TrimSpace(job.PosterReferer))
	if err != nil {
		return ocrhelper.OCRHelperResult{}, fmt.Errorf("下载视频帖封面失败: %w", err)
	}
	if len(data) == 0 {
		return ocrhelper.OCRHelperResult{}, fmt.Errorf("下载到的视频帖封面为空")
	}
	if int64(len(data)) > posterThumbMaxBytes {
		return ocrhelper.OCRHelperResult{}, fmt.Errorf("视频帖封面超过 %d 字节上限，已放弃", posterThumbMaxBytes)
	}
	// 落盘前先验魔数：HTML 错误页 / JSON / 随机文本绝不能被当成 ready 缩略图存进 thumbs/
	if err := validateThumbImageBytes(data); err != nil {
		return ocrhelper.OCRHelperResult{}, fmt.Errorf("视频帖封面不是有效图片（%v）", err)
	}
	if err := writeThumbBytesAtomically(job.OutPath, data); err != nil {
		return ocrhelper.OCRHelperResult{}, err
	}
	return ocrhelper.OCRHelperResult{Status: "ready"}, nil
}

// validateThumbImageBytes 用文件头魔数校验字节是否为真实图片（PNG / JPEG / GIF / TIFF / WebP）。
// 只做文件头嗅探，不解码像素：目标是拦住「服务端返回错误页 / JSON」这类伪图片响应。
func validateThumbImageBytes(data []byte) error {
	switch {
	case bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}):
		return nil
	case bytes.HasPrefix(data, []byte{0xFF, 0xD8, 0xFF}):
		return nil
	case bytes.HasPrefix(data, []byte("GIF87a")), bytes.HasPrefix(data, []byte("GIF89a")):
		return nil
	case bytes.HasPrefix(data, []byte{'I', 'I', 0x2A, 0x00}), bytes.HasPrefix(data, []byte{'M', 'M', 0x00, 0x2A}):
		return nil
	case len(data) >= 12 && bytes.HasPrefix(data, []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return nil
	default:
		return fmt.Errorf("文件头不是 PNG / JPEG / GIF / TIFF / WebP")
	}
}

// writeThumbBytesAtomically 把字节原子写进目标路径：同目录唯一临时文件 → fsync → rename，
// 失败时清掉临时文件；绝不留下半截缩略图。
func writeThumbBytesAtomically(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".poster-thumb-*.part")
	if err != nil {
		return fmt.Errorf("创建封面图中转文件失败: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func(cause error) error {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return cause
	}
	if err := tmp.Chmod(0o644); err != nil {
		return cleanup(fmt.Errorf("设置封面图文件权限失败: %w", err))
	}
	if _, err := tmp.Write(data); err != nil {
		return cleanup(fmt.Errorf("写入封面图失败: %w", err))
	}
	if err := tmp.Sync(); err != nil {
		return cleanup(fmt.Errorf("fsync 封面图失败: %w", err))
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("关闭封面图临时文件失败: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("提交封面图失败: %w", err)
	}
	libfs.SyncDirBestEffort(dir)
	return nil
}

// MARK: - 内部实现

// setItemThumbStatus 只写 thumb_status 列并同步内存条目。
// 不重建 FTS、不动 updated_at：缩略图状态不属于用户内容，也不该让在飞的 OCR 任务误判版本过期。
func (s *LibraryStore) setItemThumbStatus(id string, status model.OCRStatusKind) error {
	if s.db == nil {
		return fmt.Errorf("数据库连接未建立，缩略图状态未写入")
	}
	if s.IsLibraryReadOnly {
		return fmt.Errorf("当前库处于只读保护模式，无法写入缩略图状态")
	}
	dbID := parseDBID(id)
	if dbID <= 0 {
		return fmt.Errorf("条目 id 无效，无法写入缩略图状态: %s", id)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := s.db.Execute(ctx, `UPDATE items SET thumb_status = ? WHERE id = ?`, string(status), dbID); err != nil {
		return fmt.Errorf("写入缩略图状态失败: %w", err)
	}

	s.ensureItemIndexes()
	if idx, ok := s.itemIndexByID[id]; ok && idx >= 0 && idx < len(s.baseItems) {
		s.baseItems[idx].ThumbStatus = status
		s.baseItems[idx].ThumbPath = thumbDisplayPath(s.CurrentLocation, s.baseItems[idx], status)
	}
	s.invalidateSearchCache()
	return nil
}

// forceThumbStatusInMemory 只改内存条目状态（不写库），用于数据库不可用时保证界面不停在「生成中」。
func (s *LibraryStore) forceThumbStatusInMemory(id string, status model.OCRStatusKind) {
	idx := slices.IndexFunc(s.baseItems, func(a model.AssetItem) bool { return a.ID == id })
	if idx < 0 {
		return
	}
	s.baseItems[idx].ThumbStatus = status
	s.baseItems[idx].ThumbPath = thumbDisplayPath(s.CurrentLocation, s.baseItems[idx], status)
}

// thumbJobOwnsClaim 判断这次回传是否仍是该条目当前在飞的领取（更晚的领取会覆盖归属记录）。
func (s *LibraryStore) thumbJobOwnsClaim(job ThumbJob) bool {
	if s.thumbInflight == nil {
		return false
	}
	rev, ok := s.thumbInflight[job.ItemID]
	return ok && rev == job.Revision
}

// releaseThumbInflight 释放条目在飞归属；只释放属于自己的那一次领取。
func (s *LibraryStore) releaseThumbInflight(job ThumbJob) {
	if s.thumbInflight == nil {
		return
	}
	if rev, ok := s.thumbInflight[job.ItemID]; ok && rev == job.Revision {
		delete(s.thumbInflight, job.ItemID)
	}
}

// promoteThumbFile 把 Helper 写好的 <id>.jpg.tmp 原子改名成 <id>.jpg。
func (s *LibraryStore) promoteThumbFile(job ThumbJob) error {
	tmpPath := strings.TrimSpace(job.OutPath)
	if tmpPath == "" {
		return fmt.Errorf("缩略图任务缺少中转路径")
	}
	info, err := os.Stat(tmpPath)
	if err != nil {
		return fmt.Errorf("找不到 Helper 生成的缩略图中转文件: %w", err)
	}
	if info.IsDir() || info.Size() <= 0 {
		return fmt.Errorf("Helper 生成的缩略图为空或不是文件")
	}
	finalPath := strings.TrimSuffix(tmpPath, ".tmp")
	if finalPath == tmpPath {
		return fmt.Errorf("缩略图中转路径缺少 .tmp 后缀: %s", tmpPath)
	}
	if err := os.MkdirAll(filepath.Dir(finalPath), 0o755); err != nil {
		return fmt.Errorf("创建缩略图目录失败: %w", err)
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return fmt.Errorf("缩略图落位失败: %w", err)
	}
	return nil
}

// failThumb 记录一次缩略图失败：首次失败自动回 pending 重试，第二次才 failed。
func (s *LibraryStore) failThumb(job ThumbJob, item model.AssetItem, cause error) error {
	s.discardThumbStagingFile(job)
	s.releaseThumbInflight(job)
	if cause == nil {
		cause = errors.New("缩略图 Helper 调用失败")
	}

	resolved := item.ID
	if resolved == "" {
		resolved = job.ItemID
	}
	attempts := s.thumbAttempts(resolved) + 1
	if s.thumbAttemptsByID == nil {
		s.thumbAttemptsByID = make(map[string]int)
	}
	s.thumbAttemptsByID[resolved] = attempts

	status := model.OCRStatusPending
	if attempts >= thumbMaxAttempts {
		status = model.OCRStatusFailed
	}
	if err := s.setItemThumbStatus(resolved, status); err != nil {
		return err
	}
	if status == model.OCRStatusFailed && item.Kind != model.AssetKindLink {
		// A3：视频帖轻封面图（link）失败不弹错误横幅，界面优雅回退为深炭暖灰小播放方卡，
		// 保留 RetryThumb 手动重试；普通本地文件缩略图失败仍照旧报错。
		s.notifyMain(model.NoticeError, fmt.Sprintf("「%s」缩略图生成失败：%v（可在检查器手动重试）", item.Title, cause))
	}
	return nil
}

// requeueStaleThumbResult 丢弃过期结果后把仍在生成中的条目放回 pending，避免永久卡在 processing。
func (s *LibraryStore) requeueStaleThumbResult(item model.AssetItem) error {
	if item.ThumbStatus != model.OCRStatusProcessing {
		return nil
	}
	return s.setItemThumbStatus(item.ID, model.OCRStatusPending)
}

// dropThumbResultForDeletedItem 丢弃已删除条目的结果；软删除行上残留的 processing 复位为 pending。
func (s *LibraryStore) dropThumbResultForDeletedItem(id string) error {
	s.clearThumbAttempts(id)
	if s.IsLibraryReadOnly {
		return nil
	}
	dbID := parseDBID(id)
	if dbID <= 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := s.db.Execute(ctx, `UPDATE items SET thumb_status = ? WHERE id = ? AND deleted_at IS NOT NULL AND thumb_status = ?`,
		string(model.OCRStatusPending), dbID, string(model.OCRStatusProcessing)); err != nil {
		return fmt.Errorf("清理已删除条目的缩略图状态失败: %w", err)
	}
	return nil
}

// discardThumbStagingFile 删除无效结果留下的中转文件；只删库内 thumbs 目录下的路径，防越界删除。
func (s *LibraryStore) discardThumbStagingFile(job ThumbJob) {
	tmpPath := strings.TrimSpace(job.OutPath)
	if tmpPath == "" || s.CurrentLocation == nil {
		return
	}
	thumbsDir := s.CurrentLocation.ThumbsDirPath()
	cleaned := filepath.Clean(tmpPath)
	if !strings.HasPrefix(cleaned, thumbsDir+string(filepath.Separator)) {
		return
	}
	_ = os.Remove(cleaned)
}

// thumbAttempts 返回该条目在本进程内已记录的失败次数（无记录为 0）。
func (s *LibraryStore) thumbAttempts(id string) int {
	if s.thumbAttemptsByID == nil {
		return 0
	}
	return s.thumbAttemptsByID[id]
}

// clearThumbAttempts 清零该条目的失败次数（手动重试、成功落位、条目删除后调用）。
func (s *LibraryStore) clearThumbAttempts(id string) {
	if s.thumbAttemptsByID == nil {
		return
	}
	delete(s.thumbAttemptsByID, id)
}

// thumbFailureCause 把一次失败的 Helper 调用归一成可直接展示的中文原因（附契约错误码）。
func thumbFailureCause(res ocrhelper.OCRHelperResult, runErr error, timeout time.Duration) error {
	if runErr != nil {
		if errors.Is(runErr, context.DeadlineExceeded) {
			return fmt.Errorf("缩略图生成超时（单张超时 %s）", timeout)
		}
		if errors.Is(runErr, context.Canceled) {
			return fmt.Errorf("缩略图生成被取消")
		}
		return runErr
	}
	code := normalizeOCRCode(res.Code)
	message := strings.TrimSpace(res.Error)
	if message == "" {
		message = thumbCodeDefaultMessage(code)
	}
	if status := strings.TrimSpace(res.Status); status != "" && status != "error" {
		message = fmt.Sprintf("缩略图 Helper 返回未知状态 %q：%s", status, message)
	}
	return fmt.Errorf("%s（错误码 %s）", message, code)
}

// thumbCodeDefaultMessage 返回各错误码的兜底中文说明（Helper 没给说明时使用）。
func thumbCodeDefaultMessage(code string) string {
	switch normalizeOCRCode(code) {
	case ocrhelper.OCRCodeUnsupported:
		return "该文件类型不支持生成缩略图"
	case ocrhelper.OCRCodeDecodeFailed:
		return "无法解码文件内容"
	case ocrhelper.OCRCodeTimeout:
		return "缩略图生成超时"
	default:
		return "缩略图 Helper 调用失败"
	}
}
