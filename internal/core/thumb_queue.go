package core

import (
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/ocrhelper"
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/egoist/mygo/plugins/sqlite"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type PosterFetchFunc func(ctx context.Context, posterURL, referer string) ([]byte, error)
type ThumbJob struct {
	ItemID, AbsolutePath, OutPath, PosterURL, PosterReferer string
	Revision                                                int64
	HighPriority                                            bool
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
	}
	return 0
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
func (s *LibraryStore) SetThumbPriority(ids []string) {
	const maxThumbPriority = 1024
	seen, priority := make(map[string]struct{}, len(ids)), make([]string, 0, min(len(ids), maxThumbPriority))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" || parseDBID(id) <= 0 {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id], priority = struct{}{}, append(priority, id)
		if len(priority) >= maxThumbPriority {
			break
		}
	}
	s.thumbPriority = priority
}
func (s *LibraryStore) thumbPendingFilterSQL() string {
	if s.hubMode {
		return `AND ((kind NOT IN (?, ?) AND rel_path IS NOT NULL AND rel_path <> '' AND mount_id IN (SELECT id FROM mounts WHERE state = 'online')) OR kind = ?)`
	}
	return `AND ((kind NOT IN (?, ?) AND rel_path IS NOT NULL AND rel_path <> '') OR kind = ?)`
}
func (s *LibraryStore) thumbCandidateIDs(ctx context.Context) ([]int64, error) {
	var ordered []int64
	seen := make(map[int64]struct{})
	appendID := func(dbID int64) {
		if dbID > 0 {
			if _, dup := seen[dbID]; !dup {
				seen[dbID], ordered = struct{}{}, append(ordered, dbID)
			}
		}
	}
	if len(s.thumbPriority) > 0 {
		var prioDBIDs []int64
		for _, id := range s.thumbPriority {
			if dbID := parseDBID(id); dbID > 0 {
				prioDBIDs = append(prioDBIDs, dbID)
			}
		}
		pending := make(map[int64]struct{})
		for start := 0; start < len(prioDBIDs); start += 500 {
			chunk := prioDBIDs[start:min(start+500, len(prioDBIDs))]
			ph, idArgs := inPlaceholdersArgs(chunk)
			args := append(append([]any{string(model.OCRStatusPending)}, idArgs...), string(model.AssetKindLink), string(model.AssetKindNote), string(model.AssetKindLink))
			rows, err := s.db.Query(ctx, `SELECT id FROM items WHERE deleted_at IS NULL AND thumb_status = ? AND id IN (`+ph+`) `+s.thumbPendingFilterSQL(), args...)
			if err != nil {
				return nil, fmt.Errorf("查询可见优先缩略图条目失败: %w", err)
			}
			for _, r := range rows.Values {
				if dbID := rowInt(r, 0); dbID > 0 {
					pending[dbID] = struct{}{}
				}
			}
		}
		for _, id := range s.thumbPriority {
			if dbID := parseDBID(id); dbID > 0 {
				if _, ok := pending[dbID]; ok {
					appendID(dbID)
				}
			}
		}
	}
	rows, err := s.db.Query(ctx, `SELECT id FROM items WHERE deleted_at IS NULL AND thumb_status = ? `+s.thumbPendingFilterSQL()+` ORDER BY created_at ASC, id ASC LIMIT ?`, string(model.OCRStatusPending), string(model.AssetKindLink), string(model.AssetKindNote), string(model.AssetKindLink), thumbClaimScanLimit)
	if err != nil {
		return nil, fmt.Errorf("查询待生成缩略图的条目失败: %w", err)
	}
	for _, r := range rows.Values {
		appendID(rowInt(r, 0))
	}
	return ordered, nil
}
func (s *LibraryStore) NextThumbJob() (ThumbJob, bool, error) {
	if err := s.checkThumbQueueWritable("无法领取缩略图任务"); err != nil {
		return ThumbJob{}, false, err
	}
	if s.CurrentLocation == nil {
		return ThumbJob{}, false, fmt.Errorf("尚未挂载资产库，无法领取缩略图任务")
	}
	loc := *s.CurrentLocation
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	candidateIDs, err := s.thumbCandidateIDs(ctx)
	cancel()
	if err != nil || len(candidateIDs) == 0 {
		return ThumbJob{}, false, err
	}
	prioritySet := make(map[string]struct{}, len(s.thumbPriority))
	for _, pid := range s.thumbPriority {
		prioritySet[pid] = struct{}{}
	}
	var firstSkipErr error
	for _, dbID := range candidateIDs {
		id := dbItemID(dbID)
		_, isHigh := prioritySet[id]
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
			return s.claimThumbJob(claimed, loc, ThumbJob{PosterURL: posterURL, PosterReferer: strings.TrimSpace(claimed.SourceURL), HighPriority: isHigh})
		}
		absPath := s.thumbItemAbsolutePath(claimed)
		if absPath == "" {
			if firstSkipErr == nil {
				firstSkipErr = fmt.Errorf("条目 %s 缺少可生成缩略图的文件路径", id)
			}
			continue
		}
		return s.claimThumbJob(claimed, loc, ThumbJob{AbsolutePath: absPath, HighPriority: isHigh})
	}
	return ThumbJob{}, false, firstSkipErr
}
func (s *LibraryStore) claimThumbJob(item model.AssetItem, loc libfs.LibraryLocation, job ThumbJob) (ThumbJob, bool, error) {
	if err := s.setItemThumbStatus(item.ID, model.OCRStatusProcessing); err != nil {
		return ThumbJob{}, false, fmt.Errorf("标记条目 %s 为缩略图生成中失败: %w", item.ID, err)
	}
	rev := s.bumpItemRevision(item.ID)
	if s.thumbInflight == nil {
		s.thumbInflight = make(map[string]int64)
	}
	s.thumbInflight[item.ID] = rev
	job.ItemID, job.Revision, job.OutPath = item.ID, rev, thumbStagingPath(loc, item.ID)
	return job, true, nil
}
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
		return s.setItemThumbStatus(item.ID, model.OCRStatusPending)
	}
	if runErr != nil || strings.TrimSpace(res.Status) != "ready" {
		return s.failThumb(job, item, thumbFailureCause(res, runErr, s.effectiveThumbTimeout()))
	}
	if err := s.promoteThumbFile(job); err != nil {
		return s.failThumb(job, item, err)
	}
	s.clearThumbAttempts(job.ItemID)
	s.releaseThumbInflight(job)
	// 先释放 inflight 再 bumpItemRevision，最后写 ready，确保快照版本推进防缓存毒化。
	s.bumpItemRevision(job.ItemID)
	if err := s.setItemThumbStatus(job.ItemID, model.OCRStatusReady); err != nil {
		if pendingErr := s.setItemThumbStatus(job.ItemID, model.OCRStatusPending); pendingErr == nil {
			msg := fmt.Errorf("缩略图已落位但写入 ready 失败（已回退 pending 等待重试）: %w", err)
			s.notifyMain(model.NoticeError, msg.Error())
			return msg
		}
		s.forceThumbStatusInMemory(job.ItemID, model.OCRStatusPending)
		msg := fmt.Errorf("缩略图已落位但写入 ready 失败（%v），且回退 pending 也失败", err)
		s.notifyMain(model.NoticeError, msg.Error())
		return msg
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
func (s *LibraryStore) ResetInterruptedThumb() error {
	if err := s.requireDBWritable("重置缩略图队列"); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, err := s.db.Execute(ctx, `UPDATE items SET thumb_status = ? WHERE thumb_status = ?`, string(model.OCRStatusPending), string(model.OCRStatusProcessing))
	if err != nil {
		msg := fmt.Errorf("重置遗留缩略图任务失败: %w", err)
		s.notifyMain(model.NoticeError, fmt.Sprintf("%v（缩略图队列可能停滞）", msg))
		return msg
	}
	memChanged := 0
	for i := range s.baseItems {
		if s.baseItems[i].ThumbStatus == model.OCRStatusProcessing {
			s.baseItems[i].ThumbStatus, s.baseItems[i].ThumbPath, memChanged = model.OCRStatusPending, "", memChanged+1
		}
	}
	clear(s.thumbAttemptsByID)
	clear(s.thumbInflight)
	if res.Changes > 0 || memChanged > 0 {
		s.invalidateSearchCache()
	}
	return nil
}
func (s *LibraryStore) RepairMissingThumbs() (int, error) {
	if s.db == nil || s.IsLibraryReadOnly || s.IsLibraryDisconnected || s.CurrentLocation == nil {
		return 0, nil
	}
	loc := *s.CurrentLocation
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	rows, err := s.db.Query(ctx, `SELECT id FROM items WHERE deleted_at IS NULL AND thumb_status = ?
AND ((kind NOT IN (?, ?) AND rel_path IS NOT NULL AND rel_path <> '') OR (kind = ? AND IFNULL(external_meta,'') LIKE '%poster_url%'))
ORDER BY created_at ASC, id ASC`, string(model.OCRStatusReady), string(model.AssetKindLink), string(model.AssetKindNote), string(model.AssetKindLink))
	if err != nil {
		return 0, fmt.Errorf("扫描缩略图文件完整性失败: %w", err)
	}
	var missing []int64
	for _, r := range rows.Values {
		dbID := rowInt(r, 0)
		if dbID <= 0 {
			continue
		}
		if info, statErr := os.Stat(thumbFinalPath(loc, dbItemID(dbID))); (statErr == nil && info.Mode().IsRegular() && info.Size() > 0) || (statErr != nil && !os.IsNotExist(statErr)) {
			continue
		}
		missing = append(missing, dbID)
	}
	if len(missing) == 0 {
		return 0, nil
	}
	for start := 0; start < len(missing); start += 500 {
		chunk := missing[start:min(start+500, len(missing))]
		ph, idArgs := inPlaceholdersArgs(chunk)
		args := append([]any{string(model.OCRStatusPending), string(model.OCRStatusReady)}, idArgs...)
		if _, err := s.db.Execute(ctx, `UPDATE items SET thumb_status = ? WHERE thumb_status = ? AND id IN (`+ph+`)`, args...); err != nil {
			return 0, fmt.Errorf("回退缺失缩略图条目状态失败: %w", err)
		}
	}
	for _, dbID := range missing {
		id := dbItemID(dbID)
		s.forceThumbStatusInMemory(id, model.OCRStatusPending)
		s.clearThumbAttempts(id)
	}
	s.invalidateSearchCache()
	return len(missing), nil
}
func (s *LibraryStore) PendingThumbCount() int {
	if s.db == nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rows, err := s.db.Query(ctx, `SELECT COUNT(*) FROM items WHERE deleted_at IS NULL AND thumb_status IN (?, ?)
AND ((kind NOT IN (?, ?) AND rel_path IS NOT NULL AND rel_path <> '') OR (kind = ? AND IFNULL(external_meta,'') LIKE '%poster_url%'))`,
		string(model.OCRStatusPending), string(model.OCRStatusProcessing), string(model.AssetKindLink), string(model.AssetKindNote), string(model.AssetKindLink))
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
	if job.HighPriority {
		ctx = ocrhelper.WithHighPriority(ctx)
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
	if len(data) == 0 || int64(len(data)) > posterThumbMaxBytes {
		return ocrhelper.OCRHelperResult{}, fmt.Errorf("视频帖封面为空或超过 %d 字节上限", posterThumbMaxBytes)
	}
	if err := validateThumbImageBytes(data); err != nil {
		return ocrhelper.OCRHelperResult{}, fmt.Errorf("视频帖封面不是有效图片（%v）", err)
	}
	if _, _, err := writeExportFileAtomic(job.OutPath, data); err != nil {
		return ocrhelper.OCRHelperResult{}, err
	}
	return ocrhelper.OCRHelperResult{Status: "ready"}, nil
}
func validateThumbImageBytes(data []byte) error {
	switch {
	case bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}),
		bytes.HasPrefix(data, []byte{0xFF, 0xD8, 0xFF}), bytes.HasPrefix(data, []byte("GIF87a")), bytes.HasPrefix(data, []byte("GIF89a")),
		bytes.HasPrefix(data, []byte{'I', 'I', 0x2A, 0x00}), bytes.HasPrefix(data, []byte{'M', 'M', 0x00, 0x2A}),
		len(data) >= 12 && bytes.HasPrefix(data, []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return nil
	default:
		return fmt.Errorf("文件头不是 PNG / JPEG / GIF / TIFF / WebP")
	}
}
func (s *LibraryStore) setItemThumbStatus(id string, status model.OCRStatusKind) error {
	if err := s.requireDBWritable("写入缩略图状态"); err != nil {
		return err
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
	idx, pathChanged := s.forceThumbStatusInMemory(id, status)
	if idx >= 0 {
		s.syncGroupedCacheItem(idx)
		if pathChanged || status == model.OCRStatusReady {
			s.patchMediaEntry(s.baseItems[idx])
		}
	}
	return nil
}
func (s *LibraryStore) forceThumbStatusInMemory(id string, status model.OCRStatusKind) (int, bool) {
	if idx := s.findItemIndex(id); idx >= 0 {
		prevPath := s.baseItems[idx].ThumbPath
		s.baseItems[idx].ThumbStatus = status
		nextPath := thumbDisplayPath(s.CurrentLocation, s.baseItems[idx], status)
		s.baseItems[idx].ThumbPath = nextPath
		return idx, prevPath != nextPath
	}
	return -1, false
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
	if err != nil || info.IsDir() || info.Size() <= 0 {
		return fmt.Errorf("Helper 生成的缩略图中转文件缺失或为空")
	}
	finalPath := strings.TrimSuffix(tmpPath, ".tmp")
	if finalPath == tmpPath {
		return fmt.Errorf("缩略图中转路径缺少 .tmp 后缀: %s", tmpPath)
	}
	if err := os.MkdirAll(filepath.Dir(finalPath), 0o755); err != nil {
		return fmt.Errorf("创建缩略图目录失败: %w", err)
	}
	return os.Rename(tmpPath, finalPath)
}
func (s *LibraryStore) failThumb(job ThumbJob, item model.AssetItem, cause error) error {
	s.discardThumbStagingFile(job)
	s.releaseThumbInflight(job)
	if cause == nil {
		cause = errors.New("缩略图 Helper 调用失败")
	}
	resolved := firstNonEmpty(item.ID, job.ItemID)
	if s.thumbAttemptsByID == nil {
		s.thumbAttemptsByID = make(map[string]int)
	}
	s.thumbAttemptsByID[resolved]++
	status := model.OCRStatusPending
	if s.thumbAttemptsByID[resolved] >= thumbMaxAttempts {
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
func (s *LibraryStore) dropThumbResultForDeletedItem(id string) error {
	s.clearThumbAttempts(id)
	dbID := parseDBID(id)
	if s.IsLibraryReadOnly || dbID <= 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, err := s.db.Execute(ctx, `UPDATE items SET thumb_status = ? WHERE id = ? AND deleted_at IS NOT NULL AND thumb_status = ?`, string(model.OCRStatusPending), dbID, string(model.OCRStatusProcessing))
	return err
}
func (s *LibraryStore) discardThumbStagingFile(job ThumbJob) {
	if tmpPath := strings.TrimSpace(job.OutPath); tmpPath != "" && s.CurrentLocation != nil {
		if cleaned := filepath.Clean(tmpPath); strings.HasPrefix(cleaned, s.CurrentLocation.ThumbsDirPath()+string(filepath.Separator)) {
			_ = os.Remove(cleaned)
		}
	}
}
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
	defaults := map[string]string{ocrhelper.OCRCodeUnsupported: "该文件类型不支持生成缩略图", ocrhelper.OCRCodeDecodeFailed: "无法解码文件内容", ocrhelper.OCRCodeTimeout: "缩略图生成超时"}
	msg := firstNonEmpty(strings.TrimSpace(res.Error), defaults[code], "缩略图 Helper 调用失败")
	if st := strings.TrimSpace(res.Status); st != "" && st != "error" {
		msg = fmt.Sprintf("缩略图 Helper 返回未知状态 %q：%s", st, msg)
	}
	return fmt.Errorf("%s（错误码 %s）", msg, code)
}
