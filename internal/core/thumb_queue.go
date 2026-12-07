package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/ocrhelper"
	"github.com/egoist/mygo/plugins/sqlite"
)

// PosterFetchFunc 是视频帖轻封面图下载器的注入签名（由 UI 层注入 bridge.ImageFetcher）。
type PosterFetchFunc func(ctx context.Context, posterURL, referer string) ([]byte, error)

// ThumbJob 描述一次缩略图生成任务（本地文件走 Swift Helper，视频帖封面走 PosterFetchFunc）。
type ThumbJob struct {
	ItemID        string
	Revision      int64
	AbsolutePath  string
	OutPath       string
	PosterURL     string
	PosterReferer string
}

const (
	thumbHelperDefaultTimeout = 30 * time.Second
	thumbMaxAttempts          = 2
	thumbClaimScanLimit       = 64
	posterThumbMaxBytes       = 20 << 20
)

func thumbApplicable(item model.AssetItem) bool {
	if item.Kind == model.AssetKindLink {
		return strings.TrimSpace(item.ExternalPosterURL) != ""
	}
	return item.Kind != model.AssetKindNote && strings.TrimSpace(item.RelativePath) != ""
}

func (s *LibraryStore) thumbItemAbsolutePath(item model.AssetItem) string {
	return firstNonEmpty(strings.TrimSpace(item.LocalFilePath), s.ItemAbsPath(item))
}

func thumbStagingPath(loc libfs.LibraryLocation, id string) string {
	return filepath.Join(loc.ThumbsDirPath(), id+".jpg.tmp")
}

func thumbFinalPath(loc libfs.LibraryLocation, id string) string {
	return filepath.Join(loc.ThumbsDirPath(), id+".jpg")
}

func thumbDisplayPath(loc *libfs.LibraryLocation, item model.AssetItem, status model.OCRStatusKind) string {
	if loc == nil || status != model.OCRStatusReady || !thumbApplicable(item) {
		return ""
	}
	return thumbFinalPath(*loc, item.ID)
}

func sqliteCountInt(rows sqlite.Rows) int {
	if len(rows.Values) == 0 || len(rows.Values[0]) == 0 {
		return 0
	}
	switch n := rows.Values[0][0].(type) {
	case int64:
		return int(n)
	case float64:
		return int(n)
	default:
		return 0
	}
}

func (s *LibraryStore) checkThumbQueueWritable(action string) error {
	if s.IsLibraryDisconnected {
		return fmt.Errorf("库路径已失联，%s", action)
	}
	if s.db == nil {
		return fmt.Errorf("数据库连接未建立，%s", action)
	}
	if s.IsLibraryReadOnly {
		return fmt.Errorf("当前库处于只读保护模式，%s", action)
	}
	return nil
}

// NextThumbJob 按 created_at 升序领取下一条待生成缩略图的条目并标记 processing。
func (s *LibraryStore) NextThumbJob() (job ThumbJob, ok bool, err error) {
	if err := s.checkThumbQueueWritable("无法领取缩略图任务"); err != nil {
		return ThumbJob{}, false, err
	}
	if s.CurrentLocation == nil {
		return ThumbJob{}, false, fmt.Errorf("尚未挂载资产库，无法领取缩略图任务")
	}
	loc := *s.CurrentLocation

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	claimSQL := `SELECT id FROM items WHERE deleted_at IS NULL AND thumb_status = ?
  AND ((kind NOT IN (?, ?) AND rel_path IS NOT NULL AND rel_path <> '') OR kind = ?)
ORDER BY created_at ASC, id ASC LIMIT ?`
	if s.hubMode {
		claimSQL = `SELECT id FROM items WHERE deleted_at IS NULL AND thumb_status = ?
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

	var firstSkipErr error
	for _, row := range rows.Values {
		dbID := rowInt(row, 0)
		if dbID <= 0 {
			continue
		}
		id := dbItemID(dbID)
		idx := s.findItemIndex(id)
		if idx < 0 {
			if firstSkipErr == nil {
				firstSkipErr = fmt.Errorf("待生成缩略图条目 %s 不在当前内存列表中（数据库与内存不一致）", id)
			}
			continue
		}
		claimed := s.baseItems[idx]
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
		absolutePath := s.thumbItemAbsolutePath(claimed)
		if absolutePath == "" {
			if firstSkipErr == nil {
				firstSkipErr = fmt.Errorf("条目 %s 缺少可生成缩略图的文件路径", id)
			}
			continue
		}
		return s.claimThumbJob(claimed, loc, ThumbJob{AbsolutePath: absolutePath})
	}
	return ThumbJob{}, false, firstSkipErr
}

func (s *LibraryStore) claimThumbJob(item model.AssetItem, loc libfs.LibraryLocation, job ThumbJob) (ThumbJob, bool, error) {
	if err := s.setItemThumbStatus(item.ID, model.OCRStatusProcessing); err != nil {
		return ThumbJob{}, false, fmt.Errorf("标记条目 %s 为缩略图生成中失败: %w", item.ID, err)
	}
	revision := s.bumpItemRevision(item.ID)
	if s.thumbInflight == nil {
		s.thumbInflight = make(map[string]int64)
	}
	s.thumbInflight[item.ID] = revision
	job.ItemID, job.Revision, job.OutPath = item.ID, revision, thumbStagingPath(loc, item.ID)
	return job, true, nil
}

// CompleteThumb 把 worker 回传的缩略图结果写库（ready/failed），并处理自动重试 1 次。
func (s *LibraryStore) CompleteThumb(job ThumbJob, res ocrhelper.OCRHelperResult, runErr error) error {
	if err := s.checkThumbQueueWritable("缩略图结果未写入"); err != nil {
		return err
	}
	if strings.TrimSpace(job.ItemID) == "" {
		return fmt.Errorf("缩略图结果缺少条目 id，无法回写")
	}
	idx := s.findItemIndex(job.ItemID)
	if idx < 0 {
		s.discardThumbStagingFile(job)
		s.releaseThumbInflight(job)
		return s.dropThumbResultForDeletedItem(job.ItemID)
	}
	item := s.baseItems[idx]
	if !s.thumbJobOwnsClaim(job) {
		return nil
	}
	if item.ThumbStatus != model.OCRStatusProcessing {
		s.discardThumbStagingFile(job)
		s.releaseThumbInflight(job)
		return nil
	}
	if s.isItemMountOffline(item) || !s.thumbJobMatchesItem(job, item) {
		s.discardThumbStagingFile(job)
		s.releaseThumbInflight(job)
		return s.requeueStaleThumbResult(item)
	}
	if runErr != nil || strings.TrimSpace(res.Status) != "ready" {
		return s.failThumb(job, item, thumbFailureCause(res, runErr, s.effectiveThumbTimeout()))
	}
	if err := s.promoteThumbFile(job); err != nil {
		return s.failThumb(job, item, err)
	}
	s.clearThumbAttempts(job.ItemID)
	s.releaseThumbInflight(job)
	if err := s.setItemThumbStatus(job.ItemID, model.OCRStatusReady); err != nil {
		return s.rollbackThumbStatusToPending(job.ItemID, err)
	}
	return nil
}

func (s *LibraryStore) thumbJobMatchesItem(job ThumbJob, item model.AssetItem) bool {
	if job.Revision != s.itemRevision(item.ID) {
		return false
	}
	if strings.TrimSpace(job.PosterURL) != "" {
		return job.PosterURL == strings.TrimSpace(item.ExternalPosterURL) && s.thumbItemAbsolutePath(item) == ""
	}
	return job.AbsolutePath == s.thumbItemAbsolutePath(item)
}

func (s *LibraryStore) rollbackThumbStatusToPending(id string, readyErr error) error {
	if pendingErr := s.setItemThumbStatus(id, model.OCRStatusPending); pendingErr == nil {
		msg := fmt.Errorf("缩略图已落位但写入 ready 失败（已回退 pending 等待重试）: %w", readyErr)
		s.notifyMain(model.NoticeError, msg.Error())
		return msg
	}
	s.forceThumbStatusInMemory(id, model.OCRStatusPending)
	msg := fmt.Errorf("缩略图已落位但写入 ready 失败（%v），且回退 pending 也失败（数据库当前不可用，下次写库成功后由重启复位兜底）", readyErr)
	s.notifyMain(model.NoticeError, msg.Error())
	return msg
}

// RetryThumb 清零重试计数并将条目缩略图状态置回 pending。
func (s *LibraryStore) RetryThumb(id string) error {
	if err := s.checkThumbQueueWritable("无法重试缩略图"); err != nil {
		return err
	}
	idx := s.findItemIndex(id)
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

// ResetInterruptedThumb 在可写打开库时把遗留 processing 缩略图任务放回 pending。
func (s *LibraryStore) ResetInterruptedThumb() error {
	if s.db == nil {
		return fmt.Errorf("数据库连接未建立，无法重置缩略图队列")
	}
	if s.IsLibraryReadOnly {
		return fmt.Errorf("当前库处于只读保护模式，无法重置缩略图队列")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, err := s.db.Execute(ctx, `UPDATE items SET thumb_status = ? WHERE thumb_status = ?`,
		string(model.OCRStatusPending), string(model.OCRStatusProcessing))
	if err != nil {
		msg := fmt.Errorf("重置遗留缩略图任务失败: %w", err)
		s.notifyMain(model.NoticeError, fmt.Sprintf("%v（缩略图队列可能停滞）", msg))
		return msg
	}
	memoryChanged := 0
	for i := range s.baseItems {
		if s.baseItems[i].ThumbStatus == model.OCRStatusProcessing {
			s.baseItems[i].ThumbStatus, s.baseItems[i].ThumbPath = model.OCRStatusPending, ""
			memoryChanged++
		}
	}
	clear(s.thumbAttemptsByID)
	clear(s.thumbInflight)
	if res.Changes > 0 || memoryChanged > 0 {
		s.invalidateSearchCache()
	}
	return nil
}

// PendingThumbCount 返回当前等待生成缩略图的条目数（pending + processing）。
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
	return sqliteCountInt(rows)
}

func (s *LibraryStore) SetThumbClient(c ocrhelper.OCRClient) { s.thumbClient = c }
func (s *LibraryStore) SetThumbTimeout(d time.Duration)      { s.thumbTimeout = d }
func (s *LibraryStore) SetPosterFetcher(fn PosterFetchFunc) {
	if s != nil {
		s.posterFetcher = fn
	}
}

func (s *LibraryStore) effectiveThumbTimeout() time.Duration {
	if s.thumbTimeout > 0 {
		return s.thumbTimeout
	}
	return thumbHelperDefaultTimeout
}

func (s *LibraryStore) ThumbContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), s.effectiveThumbTimeout())
}

// RunThumbJob 在 worker goroutine 中执行一次缩略图生成。
func (s *LibraryStore) RunThumbJob(ctx context.Context, job ThumbJob) (ocrhelper.OCRHelperResult, error) {
	if strings.TrimSpace(job.OutPath) == "" {
		return ocrhelper.OCRHelperResult{}, fmt.Errorf("缩略图任务缺少输出路径（条目 %s）", job.ItemID)
	}
	if err := os.MkdirAll(filepath.Dir(job.OutPath), 0o755); err != nil {
		return ocrhelper.OCRHelperResult{}, fmt.Errorf("创建缩略图输出目录失败: %w", err)
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.effectiveThumbTimeout())
		defer cancel()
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
	return client.Run(ctx, ocrhelper.OCRRequest{Op: ocrhelper.OCROpThumb, Path: job.AbsolutePath, Out: job.OutPath})
}

func (s *LibraryStore) runPosterThumbJob(ctx context.Context, job ThumbJob, posterURL string) (ocrhelper.OCRHelperResult, error) {
	if _, ok := model.ParseHTTPURL(posterURL); !ok {
		return ocrhelper.OCRHelperResult{}, fmt.Errorf("封面图地址不合法（必须是 http/https）：%s", posterURL)
	}
	if s.posterFetcher == nil {
		return ocrhelper.OCRHelperResult{}, fmt.Errorf("未配置封面图下载器，无法拉取视频帖封面（条目 %s）", job.ItemID)
	}
	data, err := s.posterFetcher(ctx, posterURL, strings.TrimSpace(job.PosterReferer))
	if err != nil {
		return ocrhelper.OCRHelperResult{}, fmt.Errorf("下载视频帖封面失败: %w", err)
	}
	if len(data) == 0 {
		return ocrhelper.OCRHelperResult{}, fmt.Errorf("下载到的视频帖封面为空")
	}
	if int64(len(data)) > posterThumbMaxBytes {
		return ocrhelper.OCRHelperResult{}, fmt.Errorf("视频帖封面超过 %d 字节上限，已放弃", posterThumbMaxBytes)
	}
	if err := validateThumbImageBytes(data); err != nil {
		return ocrhelper.OCRHelperResult{}, fmt.Errorf("视频帖封面不是有效图片（%v）", err)
	}
	if err := writeThumbBytesAtomically(job.OutPath, data); err != nil {
		return ocrhelper.OCRHelperResult{}, err
	}
	return ocrhelper.OCRHelperResult{Status: "ready"}, nil
}

func validateThumbImageBytes(data []byte) error {
	switch {
	case bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}),
		bytes.HasPrefix(data, []byte{0xFF, 0xD8, 0xFF}),
		bytes.HasPrefix(data, []byte("GIF87a")), bytes.HasPrefix(data, []byte("GIF89a")),
		bytes.HasPrefix(data, []byte{'I', 'I', 0x2A, 0x00}), bytes.HasPrefix(data, []byte{'M', 'M', 0x00, 0x2A}),
		len(data) >= 12 && bytes.HasPrefix(data, []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return nil
	default:
		return fmt.Errorf("文件头不是 PNG / JPEG / GIF / TIFF / WebP")
	}
}

func writeThumbBytesAtomically(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".poster-thumb-*.part")
	if err != nil {
		return fmt.Errorf("创建封面图中转文件失败: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func(cause error) error { _ = tmp.Close(); _ = os.Remove(tmpName); return cause }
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
	s.forceThumbStatusInMemory(id, status)
	s.invalidateSearchCache()
	return nil
}

func (s *LibraryStore) forceThumbStatusInMemory(id string, status model.OCRStatusKind) {
	if idx := s.findItemIndex(id); idx >= 0 {
		s.baseItems[idx].ThumbStatus = status
		s.baseItems[idx].ThumbPath = thumbDisplayPath(s.CurrentLocation, s.baseItems[idx], status)
	}
}

func (s *LibraryStore) thumbJobOwnsClaim(job ThumbJob) bool {
	return s.thumbInflight != nil && s.thumbInflight[job.ItemID] == job.Revision
}

func (s *LibraryStore) releaseThumbInflight(job ThumbJob) {
	if s.thumbJobOwnsClaim(job) {
		delete(s.thumbInflight, job.ItemID)
	}
}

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

func (s *LibraryStore) failThumb(job ThumbJob, item model.AssetItem, cause error) error {
	s.discardThumbStagingFile(job)
	s.releaseThumbInflight(job)
	if cause == nil {
		cause = errors.New("缩略图 Helper 调用失败")
	}
	resolved := firstNonEmpty(item.ID, job.ItemID)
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
		s.notifyMain(model.NoticeError, fmt.Sprintf("「%s」缩略图生成失败：%v（可在检查器手动重试）", item.Title, cause))
	}
	return nil
}

func (s *LibraryStore) requeueStaleThumbResult(item model.AssetItem) error {
	if item.ThumbStatus != model.OCRStatusProcessing {
		return nil
	}
	return s.setItemThumbStatus(item.ID, model.OCRStatusPending)
}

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

func (s *LibraryStore) discardThumbStagingFile(job ThumbJob) {
	tmpPath := strings.TrimSpace(job.OutPath)
	if tmpPath == "" || s.CurrentLocation == nil {
		return
	}
	cleaned := filepath.Clean(tmpPath)
	if strings.HasPrefix(cleaned, s.CurrentLocation.ThumbsDirPath()+string(filepath.Separator)) {
		_ = os.Remove(cleaned)
	}
}

func (s *LibraryStore) thumbAttempts(id string) int { return s.thumbAttemptsByID[id] }
func (s *LibraryStore) clearThumbAttempts(id string) {
	if s.thumbAttemptsByID != nil {
		delete(s.thumbAttemptsByID, id)
	}
}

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
	message := firstNonEmpty(strings.TrimSpace(res.Error), thumbCodeDefaultMessage(code))
	if status := strings.TrimSpace(res.Status); status != "" && status != "error" {
		message = fmt.Sprintf("缩略图 Helper 返回未知状态 %q：%s", status, message)
	}
	return fmt.Errorf("%s（错误码 %s）", message, code)
}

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
