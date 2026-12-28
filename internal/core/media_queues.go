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

const (
	OCRMaxConcurrency         = 2
	OCRMaxAttempts            = 2
	ocrClaimScanLimit         = 64
	thumbHelperDefaultTimeout = 30 * time.Second
	thumbMaxAttempts          = 2
	thumbClaimScanLimit       = 64
	posterThumbMaxBytes       = 20 << 20
	thumbApplicableSQL        = ` AND ((kind NOT IN (?, ?) AND rel_path IS NOT NULL AND rel_path <> '') OR (kind = ? AND IFNULL(external_meta,'') LIKE '%poster_url%'))`
)

type (
	PosterFetchFunc func(ctx context.Context, posterURL, referer string) ([]byte, error)
	OCRJob          struct {
		ItemID, AbsolutePath string
		Revision             int64
	}
	ThumbJob struct {
		ItemID, AbsolutePath, OutPath, PosterURL, PosterReferer string
		Revision                                                int64
		HighPriority                                            bool
	}
)

func timeoutOr(d, def time.Duration) time.Duration { return pick(d > 0, d, def) }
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
func (s *LibraryStore) checkThumbQueueWritable(action string) (err error) {
	defer catchErr(&err)
	guardf(s.IsLibraryDisconnected, "库路径已失联，%s", action)
	guardf(s.db == nil, "数据库连接未建立，%s", action)
	guardf(s.IsLibraryReadOnly, "当前库处于只读保护模式，%s", action)
	return nil
}
func (s *LibraryStore) queryCountNotify(label, sql string, args ...any) int {
	if s.db == nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rows, err := s.db.Query(ctx, sql, args...)
	if err != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("读取%s队列数量失败：%v", label, err))
		return 0
	}
	return sqliteCountInt(rows)
}
func (s *LibraryStore) runHelper(ctx context.Context, client ocrhelper.OCRClient, timeout time.Duration, req ocrhelper.OCRRequest) (ocrhelper.OCRHelperResult, error) {
	if client == nil {
		client = ocrhelper.SwiftOCRHelperClient{}
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	return client.Run(ctx, req)
}
func normalizeOCRCode(code string) string {
	switch c := strings.ToLower(trim(code)); c {
	case ocrhelper.OCRCodeUnsupported, ocrhelper.OCRCodeDecodeFailed, ocrhelper.OCRCodeTimeout:
		return c
	}
	return ocrhelper.OCRCodeIO
}
func ocrFailureText(code, msg string) string {
	return fmt.Sprintf("%s（错误码 %s）", msg, normalizeOCRCode(code))
}
func classifyOCRResult(res ocrhelper.OCRHelperResult, runErr error, timeout time.Duration) (model.OCRStatusKind, string, string) {
	if runErr != nil {
		switch {
		case errors.Is(runErr, context.DeadlineExceeded):
			return model.OCRStatusFailed, "", ocrFailureText(ocrhelper.OCRCodeTimeout, fmt.Sprintf("识别超时（%s）", timeout))
		case errors.Is(runErr, context.Canceled):
			return model.OCRStatusFailed, "", ocrFailureText(ocrhelper.OCRCodeTimeout, "识别被取消")
		default:
			return model.OCRStatusFailed, "", ocrFailureText(ocrhelper.OCRCodeIO, runErr.Error())
		}
	}
	switch trim(res.Status) {
	case "ready":
		if trim(res.Text) == "" {
			return model.OCRStatusNoText, "", ""
		}
		return model.OCRStatusReady, res.Text, ""
	case "no_text":
		return model.OCRStatusNoText, "", ""
	case "error":
		code := normalizeOCRCode(res.Code)
		msg := firstNonEmpty(trim(res.Error), map[string]string{ocrhelper.OCRCodeUnsupported: "图片格式不受 Apple Vision 支持", ocrhelper.OCRCodeDecodeFailed: "无法解码图片内容", ocrhelper.OCRCodeTimeout: "识别超时"}[code], "OCR Helper 调用失败")
		if code == ocrhelper.OCRCodeTimeout {
			msg = fmt.Sprintf("%s（单张超时 %s）", msg, timeout)
		}
		return model.OCRStatusFailed, "", ocrFailureText(code, msg)
	default:
		msg := fmt.Sprintf("OCR Helper 返回未知状态 %q", res.Status)
		if e := trim(res.Error); e != "" {
			msg += "：" + e
		}
		return model.OCRStatusFailed, "", ocrFailureText(res.Code, msg)
	}
}
func (s *LibraryStore) NextOCRJob() (job OCRJob, ok bool, err error) {
	defer catchErr(&err)
	check(s.checkThumbQueueWritable("无法领取 OCR 任务"))
	mc := pick(s.hubMode, ` AND mount_id IN (SELECT id FROM mounts WHERE state = 'online')`, "")
	rows := mustWrap(s.dbQuery(`SELECT id FROM items WHERE deleted_at IS NULL AND kind = ? AND ocr_status = ? AND rel_path IS NOT NULL AND rel_path <> ''`+mc+` ORDER BY created_at ASC, id ASC LIMIT ?`, string(model.AssetKindImage), string(model.OCRStatusPending), ocrClaimScanLimit))("查询待识别图片失败")
	for _, raw := range rows.Values {
		dbID := rowInt(raw, 0)
		id := dbItemID(dbID)
		idx := s.findItemIndex(id)
		if dbID <= 0 || idx < 0 {
			continue
		}
		absPath := s.thumbItemAbsolutePath(s.baseItems[idx])
		if absPath == "" {
			continue
		}
		checkf(s.setItemOCRNoSnapshot(id, model.OCRStatus{Kind: model.OCRStatusProcessing, Attempts: s.baseItems[idx].OCR.Attempts + 1}, false), "标记条目 %s 为识别中失败", id)
		c := s.baseItems[idx]
		return OCRJob{ItemID: c.ID, Revision: c.UpdatedAt.UnixMilli(), AbsolutePath: absPath}, true, nil
	}
	return job, false, nil
}
func (s *LibraryStore) CompleteOCR(job OCRJob, res ocrhelper.OCRHelperResult, runErr error) (err error) {
	defer catchErr(&err)
	check(s.requireDBReadable("写入 OCR 结果"))
	guard(trim(job.ItemID) == "", "OCR 结果缺少条目 id，无法回写")
	idx := s.findItemIndex(job.ItemID)
	if idx < 0 {
		if dbID := parseDBID(job.ItemID); !s.IsLibraryReadOnly && dbID > 0 {
			_, err = s.dbExec(`UPDATE items SET ocr_status = ?, ocr_error = NULL, updated_at = ? WHERE id = ? AND deleted_at IS NOT NULL AND ocr_status = ?`, string(model.OCRStatusPending), s.nowFn().UnixMilli(), dbID, string(model.OCRStatusProcessing))
		}
		return err
	}
	item := s.baseItems[idx]
	if item.OCR.Kind != model.OCRStatusProcessing {
		return nil
	}
	if s.isItemMountOffline(item) || job.Revision != item.UpdatedAt.UnixMilli() || job.AbsolutePath != s.thumbItemAbsolutePath(item) {
		return s.setItemOCRNoSnapshot(item.ID, model.OCRStatus{Kind: model.OCRStatusPending, Attempts: item.OCR.Attempts, Error: "条目在识别期间已变更，本次结果已丢弃，稍后重新识别"}, false)
	}
	kind, text, failure := classifyOCRResult(res, runErr, timeoutOr(s.ocrTimeout, 30*time.Second))
	next := model.OCRStatus{Kind: pick(kind == model.OCRStatusFailed && item.OCR.Attempts < OCRMaxAttempts, model.OCRStatusPending, kind), Text: text, Error: failure, Attempts: item.OCR.Attempts}
	return s.setItemOCRNoSnapshot(job.ItemID, next, next.Kind == model.OCRStatusReady && next.Text != "")
}
func (s *LibraryStore) RetryOCR(id string) (err error) {
	defer catchErr(&err)
	if s.IsLibraryReadOnly {
		s.notifyMain(model.NoticeError, "当前库处于只读保护模式，OCR 重试已被拦截")
	}
	_, item, e := s.writableItem("重试 OCR", id)
	check(e)
	guardf(item.Kind != model.AssetKindImage, "「%s」不是图片，没有可执行的 OCR 任务", item.Title)
	guardf(item.OCR.Kind == model.OCRStatusNotApplicable, "「%s」不在 OCR 识别范围内", item.Title)
	guardf(item.OCR.Kind == model.OCRStatusReady, "「%s」已识别成功，无需重试", item.Title)
	check(s.setItemOCRNoSnapshot(id, model.OCRStatus{Kind: model.OCRStatusPending}, true))
	s.notifyMain(model.NoticeInfo, fmt.Sprintf("已重新排队识别「%s」", item.Title))
	return nil
}
func (s *LibraryStore) setItemOCRNoSnapshot(id string, ocr model.OCRStatus, clearSearch bool) (err error) {
	defer catchErr(&err)
	if s.IsLibraryReadOnly {
		s.notifyMain(model.NoticeError, "当前库处于只读保护模式，OCR 状态写入已被拦截")
		return errors.New("当前库处于只读保护模式，无法写入 OCR 状态")
	}
	idx := must(s.itemIdx(id))
	guard(s.db == nil, "数据库连接未建立，OCR 状态未持久化")
	candidate := cloneItem(s.baseItems[idx])
	candidate.OCR, candidate.UpdatedAt = ocr, s.nowFn()
	if err := s.withDB(func(ctx context.Context) error { return (&dbStore{db: s.db}).setItemOCR(ctx, candidate) }); err != nil {
		s.reportStoreError(err, false)
		return err
	}
	candidate.OCR.Text = ""
	s.baseItems[idx] = candidate
	s.syncGroupedCacheItem(idx)
	if clearSearch && len(s.searchCache) > 0 {
		s.searchCache = nil
	}
	return nil
}
func (s *LibraryStore) ResetInterruptedOCR() (err error) {
	defer catchErr(&err)
	check(s.requireDBWritable("重置 OCR 队列"))
	res, e := s.dbExec(`UPDATE items SET ocr_status = ?, ocr_error = NULL, ocr_attempts = MAX(ocr_attempts - 1, 0), updated_at = ? WHERE ocr_status = ?`, string(model.OCRStatusPending), s.nowFn().UnixMilli(), string(model.OCRStatusProcessing))
	if e != nil {
		msg := fmt.Errorf("重置遗留 OCR 任务失败: %w", e)
		s.notifyMain(model.NoticeError, fmt.Sprintf("%v（OCR 队列可能停滞）", msg))
		return msg
	}
	changed := res.Changes > 0
	for i := range s.baseItems {
		if s.baseItems[i].OCR.Kind == model.OCRStatusProcessing {
			s.baseItems[i].OCR.Kind, s.baseItems[i].OCR.Error, s.baseItems[i].UpdatedAt, changed = model.OCRStatusPending, "", s.nowFn(), true
			if s.baseItems[i].OCR.Attempts > 0 {
				s.baseItems[i].OCR.Attempts--
			}
		}
	}
	if changed {
		s.invalidateSearchCache()
	}
	return nil
}
func (s *LibraryStore) PendingOCRCount() int {
	return s.queryCountNotify("OCR", `SELECT COUNT(*) FROM items WHERE deleted_at IS NULL AND kind = ? AND ocr_status IN (?, ?) AND rel_path IS NOT NULL AND rel_path <> ''`, string(model.AssetKindImage), string(model.OCRStatusPending), string(model.OCRStatusProcessing))
}
func (s *LibraryStore) SetOCRClient(c ocrhelper.OCRClient) { s.ocrClient = c }
func (s *LibraryStore) SetOCRTimeout(d time.Duration)      { s.ocrTimeout = d }
func (s *LibraryStore) OCRContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), timeoutOr(s.ocrTimeout, 30*time.Second))
}
func (s *LibraryStore) RunOCRJob(ctx context.Context, job OCRJob) (ocrhelper.OCRHelperResult, error) {
	if trim(job.AbsolutePath) == "" {
		return ocrhelper.OCRHelperResult{}, fmt.Errorf("OCR 任务缺少图片路径（条目 %s）", job.ItemID)
	}
	return s.runHelper(ctx, s.ocrClient, timeoutOr(s.ocrTimeout, 30*time.Second), ocrhelper.OCRRequest{Op: ocrhelper.OCROpOCR, Path: job.AbsolutePath})
}
func thumbApplicable(item model.AssetItem) bool {
	if item.Kind == model.AssetKindLink {
		_, ok := model.ParseHTTPURL(item.ExternalPosterURL)
		return ok
	}
	return item.Kind != model.AssetKindNote && trim(item.RelativePath) != ""
}
func (s *LibraryStore) thumbItemAbsolutePath(item model.AssetItem) string {
	return firstNonEmpty(trim(item.LocalFilePath), s.ItemAbsPath(item))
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
func (s *LibraryStore) SetThumbPriority(ids []string) {
	seen, out := make(map[string]struct{}, len(ids)), make([]string, 0, len(ids))
	for _, raw := range ids {
		if id := trim(raw); id != "" {
			if _, dup := seen[id]; !dup {
				seen[id], out = struct{}{}, append(out, id)
			}
		}
	}
	s.thumbPriority = out
}
func (s *LibraryStore) thumbPendingFilterSQL() string {
	mountCond := pick(s.hubMode, ` AND mount_id IN (SELECT id FROM mounts WHERE state = 'online')`, "")
	return `AND ((kind NOT IN (?, ?) AND rel_path IS NOT NULL AND rel_path <> ''` + mountCond + `) OR kind = ?)`
}
func (s *LibraryStore) thumbCandidateIDs(ctx context.Context) (ordered []int64, err error) {
	defer catchErr(&err)
	seen := make(map[int64]struct{})
	add := func(id int64) {
		if id > 0 {
			if _, dup := seen[id]; !dup {
				seen[id], ordered = struct{}{}, append(ordered, id)
			}
		}
	}
	if len(s.thumbPriority) > 0 {
		var prio []int64
		for _, id := range s.thumbPriority {
			if dbID := parseDBID(id); dbID > 0 {
				prio = append(prio, dbID)
			}
		}
		pending := make(map[int64]struct{})
		check(chunked(prio, 500, func(chunk []int64) error {
			ph, idArgs := inPlaceholdersArgs(chunk)
			args := append(append([]any{string(model.OCRStatusPending)}, idArgs...), string(model.AssetKindLink), string(model.AssetKindNote), string(model.AssetKindLink))
			rows, e := s.db.Query(ctx, `SELECT id FROM items WHERE deleted_at IS NULL AND thumb_status = ? AND id IN (`+ph+`) `+s.thumbPendingFilterSQL(), args...)
			if e != nil {
				return fmt.Errorf("查询可见优先缩略图条目失败: %w", e)
			}
			for _, r := range rows.Values {
				if id := rowInt(r, 0); id > 0 {
					pending[id] = struct{}{}
				}
			}
			return nil
		}))
		for _, id := range s.thumbPriority {
			if dbID := parseDBID(id); dbID > 0 {
				if _, ok := pending[dbID]; ok {
					add(dbID)
				}
			}
		}
	}
	rows := mustWrap(s.db.Query(ctx, `SELECT id FROM items WHERE deleted_at IS NULL AND thumb_status = ? `+s.thumbPendingFilterSQL()+` ORDER BY created_at ASC, id ASC LIMIT ?`, string(model.OCRStatusPending), string(model.AssetKindLink), string(model.AssetKindNote), string(model.AssetKindLink), thumbClaimScanLimit))("查询待生成缩略图的条目失败")
	for _, r := range rows.Values {
		add(rowInt(r, 0))
	}
	return ordered, nil
}
func (s *LibraryStore) NextThumbJob() (job ThumbJob, ok bool, err error) {
	defer catchErr(&err)
	check(s.checkThumbQueueWritable("无法领取缩略图任务"))
	guard(s.CurrentLocation == nil, "尚未挂载资产库，无法领取缩略图任务")
	loc := *s.CurrentLocation
	var candidateIDs []int64
	check(s.withDB(func(ctx context.Context) error { candidateIDs, err = s.thumbCandidateIDs(ctx); return err }))
	if len(candidateIDs) == 0 {
		return job, false, nil
	}
	prioSet := make(map[string]struct{}, len(s.thumbPriority))
	for _, pid := range s.thumbPriority {
		prioSet[pid] = struct{}{}
	}
	var firstSkipErr error
	for _, dbID := range candidateIDs {
		id := dbItemID(dbID)
		_, isHigh := prioSet[id]
		idx := s.findItemIndex(id)
		if idx < 0 {
			if firstSkipErr == nil {
				firstSkipErr = fmt.Errorf("待生成缩略图条目 %s 不在当前内存列表中（数据库与内存不一致）", id)
			}
			continue
		}
		c := s.baseItems[idx]
		if c.Kind == model.AssetKindLink {
			posterURL := trim(c.ExternalPosterURL)
			if _, valid := model.ParseHTTPURL(posterURL); !valid {
				checkf(s.setItemThumbStatus(id, model.OCRStatusNotApplicable), "校正链接条目 %s 的缩略图状态失败", id)
				continue
			}
			return s.claimThumbJob(c, loc, ThumbJob{PosterURL: posterURL, PosterReferer: trim(c.SourceURL), HighPriority: isHigh})
		}
		absPath := s.thumbItemAbsolutePath(c)
		if absPath == "" {
			if firstSkipErr == nil {
				firstSkipErr = fmt.Errorf("条目 %s 缺少可生成缩略图的文件路径", id)
			}
			continue
		}
		return s.claimThumbJob(c, loc, ThumbJob{AbsolutePath: absPath, HighPriority: isHigh})
	}
	return job, false, firstSkipErr
}
func (s *LibraryStore) claimThumbJob(item model.AssetItem, loc libfs.LibraryLocation, job ThumbJob) (ThumbJob, bool, error) {
	if err := s.setItemThumbStatus(item.ID, model.OCRStatusProcessing); err != nil {
		return ThumbJob{}, false, fmt.Errorf("标记条目 %s 为缩略图生成中失败: %w", item.ID, err)
	}
	rev := s.bumpItemRevision(item.ID)
	s.thumbInflight = nonNilMap(s.thumbInflight)
	s.thumbInflight[item.ID] = rev
	job.ItemID, job.Revision, job.OutPath = item.ID, rev, filepath.Join(loc.ThumbsDirPath(), item.ID+".jpg.tmp")
	return job, true, nil
}
func (s *LibraryStore) CompleteThumb(job ThumbJob, res ocrhelper.OCRHelperResult, runErr error) (err error) {
	defer catchErr(&err)
	check(s.checkThumbQueueWritable("缩略图结果未写入"))
	guard(trim(job.ItemID) == "", "缩略图结果缺少条目 id，无法回写")
	idx := s.findItemIndex(job.ItemID)
	if idx < 0 {
		s.cleanupThumbJob(job)
		s.clearThumbAttempts(job.ItemID)
		if dbID := parseDBID(job.ItemID); !s.IsLibraryReadOnly && dbID > 0 {
			_, err = s.dbExec(`UPDATE items SET thumb_status = ? WHERE id = ? AND deleted_at IS NOT NULL AND thumb_status = ?`, string(model.OCRStatusPending), dbID, string(model.OCRStatusProcessing))
		}
		return err
	}
	item := s.baseItems[idx]
	if s.thumbInflight == nil || s.thumbInflight[job.ItemID] != job.Revision {
		return nil
	}
	if item.ThumbStatus != model.OCRStatusProcessing {
		s.cleanupThumbJob(job)
		return nil
	}
	if s.isItemMountOffline(item) || !s.thumbJobMatchesItem(job, item) {
		s.cleanupThumbJob(job)
		return s.setItemThumbStatus(item.ID, model.OCRStatusPending)
	}
	if runErr != nil || trim(res.Status) != "ready" {
		return s.failThumb(job, item, thumbFailureCause(res, runErr, timeoutOr(s.thumbTimeout, thumbHelperDefaultTimeout)))
	}
	if err := s.promoteThumbFile(job); err != nil {
		return s.failThumb(job, item, err)
	}
	s.clearThumbAttempts(job.ItemID)
	delete(s.thumbInflight, job.ItemID)
	s.bumpItemRevision(job.ItemID)
	if err := s.setItemThumbStatus(job.ItemID, model.OCRStatusReady); err != nil {
		msg := fmt.Errorf("缩略图已落位但写入 ready 失败（已回退 pending 等待重试）: %w", err)
		if s.setItemThumbStatus(job.ItemID, model.OCRStatusPending) != nil {
			s.forceThumbStatusInMemory(job.ItemID, model.OCRStatusPending)
			msg = fmt.Errorf("缩略图已落位但写入 ready 失败（%v），且回退 pending 也失败", err)
		}
		s.notifyMain(model.NoticeError, msg.Error())
		return msg
	}
	return nil
}
func (s *LibraryStore) thumbJobMatchesItem(job ThumbJob, item model.AssetItem) bool {
	if job.Revision != s.itemRevision(item.ID) {
		return false
	}
	if trim(job.PosterURL) != "" {
		return job.PosterURL == trim(item.ExternalPosterURL) && s.thumbItemAbsolutePath(item) == ""
	}
	return job.AbsolutePath == s.thumbItemAbsolutePath(item)
}
func (s *LibraryStore) RetryThumb(id string) (err error) {
	defer catchErr(&err)
	check(s.checkThumbQueueWritable("无法重试缩略图"))
	item := s.baseItems[must(s.itemIdx(id))]
	guardf(!thumbApplicable(item), "「%s」不在缩略图生成范围内", item.Title)
	guardf(item.ThumbStatus == model.OCRStatusReady, "「%s」已有缩略图，无需重试", item.Title)
	s.clearThumbAttempts(id)
	check(s.setItemThumbStatus(id, model.OCRStatusPending))
	s.notifyMain(model.NoticeInfo, fmt.Sprintf("已重新排队生成缩略图「%s」", item.Title))
	return nil
}
func (s *LibraryStore) ResetInterruptedThumb() (err error) {
	defer catchErr(&err)
	check(s.requireDBWritable("重置缩略图队列"))
	res, e := s.dbExec(`UPDATE items SET thumb_status = ? WHERE thumb_status = ?`, string(model.OCRStatusPending), string(model.OCRStatusProcessing))
	if e != nil {
		msg := fmt.Errorf("重置遗留缩略图任务失败: %w", e)
		s.notifyMain(model.NoticeError, fmt.Sprintf("%v（缩略图队列可能停滞）", msg))
		return msg
	}
	changed := res.Changes > 0
	for i := range s.baseItems {
		if s.baseItems[i].ThumbStatus == model.OCRStatusProcessing {
			s.baseItems[i].ThumbStatus, s.baseItems[i].ThumbPath, changed = model.OCRStatusPending, "", true
		}
	}
	clear(s.thumbAttemptsByID)
	clear(s.thumbInflight)
	if changed {
		s.invalidateSearchCache()
	}
	return nil
}
func (s *LibraryStore) RepairMissingThumbs() (n int, err error) {
	defer catchErr(&err)
	if s.db == nil || s.IsLibraryReadOnly || s.IsLibraryDisconnected || s.CurrentLocation == nil {
		return 0, nil
	}
	loc := *s.CurrentLocation
	rows := mustWrap(s.dbQuery(`SELECT id FROM items WHERE deleted_at IS NULL AND thumb_status = ?`+thumbApplicableSQL+` ORDER BY created_at ASC, id ASC`, string(model.OCRStatusReady), string(model.AssetKindLink), string(model.AssetKindNote), string(model.AssetKindLink)))("扫描缩略图文件完整性失败")
	var missing []int64
	for _, r := range rows.Values {
		if dbID := rowInt(r, 0); dbID > 0 {
			if info, e := os.Stat(thumbFinalPath(loc, dbItemID(dbID))); e != nil && os.IsNotExist(e) || (e == nil && (!info.Mode().IsRegular() || info.Size() <= 0)) {
				missing = append(missing, dbID)
			}
		}
	}
	if len(missing) == 0 {
		return 0, nil
	}
	checkf(chunked(missing, 500, func(chunk []int64) error {
		ph, idArgs := inPlaceholdersArgs(chunk)
		_, e := s.dbExec(`UPDATE items SET thumb_status = ? WHERE thumb_status = ? AND id IN (`+ph+`)`, append([]any{string(model.OCRStatusPending), string(model.OCRStatusReady)}, idArgs...)...)
		return e
	}), "回退缺失缩略图条目状态失败")
	for _, dbID := range missing {
		id := dbItemID(dbID)
		s.forceThumbStatusInMemory(id, model.OCRStatusPending)
		s.clearThumbAttempts(id)
	}
	s.invalidateSearchCache()
	return len(missing), nil
}
func (s *LibraryStore) PendingThumbCount() int {
	return s.queryCountNotify("缩略图", `SELECT COUNT(*) FROM items WHERE deleted_at IS NULL AND thumb_status IN (?, ?)`+thumbApplicableSQL, string(model.OCRStatusPending), string(model.OCRStatusProcessing), string(model.AssetKindLink), string(model.AssetKindNote), string(model.AssetKindLink))
}
func (s *LibraryStore) SetThumbClient(c ocrhelper.OCRClient) { s.thumbClient = c }
func (s *LibraryStore) SetThumbTimeout(d time.Duration)      { s.thumbTimeout = d }
func (s *LibraryStore) SetPosterFetcher(fn PosterFetchFunc) {
	if s != nil {
		s.posterFetcher = fn
	}
}
func (s *LibraryStore) ThumbContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), timeoutOr(s.thumbTimeout, thumbHelperDefaultTimeout))
}
func (s *LibraryStore) RunThumbJob(ctx context.Context, job ThumbJob) (res ocrhelper.OCRHelperResult, err error) {
	defer catchErr(&err)
	guardf(trim(job.OutPath) == "", "缩略图任务缺少输出路径（条目 %s）", job.ItemID)
	checkf(os.MkdirAll(filepath.Dir(job.OutPath), 0o755), "创建缩略图输出目录失败")
	timeout := timeoutOr(s.thumbTimeout, thumbHelperDefaultTimeout)
	if posterURL := trim(job.PosterURL); posterURL != "" {
		if _, ok := ctx.Deadline(); !ok {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
		_, ok := model.ParseHTTPURL(posterURL)
		guardf(!ok, "封面图地址不合法（必须是 http/https）：%s", posterURL)
		guardf(s.posterFetcher == nil, "未配置封面图下载器，无法拉取视频帖封面（条目 %s）", job.ItemID)
		data := mustWrap(s.posterFetcher(ctx, posterURL, trim(job.PosterReferer)))("下载视频帖封面失败")
		guardf(len(data) == 0 || int64(len(data)) > posterThumbMaxBytes, "视频帖封面为空或超过 %d 字节上限", posterThumbMaxBytes)
		if e := validateThumbImageBytes(data); e != nil {
			failf("视频帖封面不是有效图片（%v）", e)
		}
		_, _, e := writeExportFileAtomic(job.OutPath, data)
		check(e)
		return ocrhelper.OCRHelperResult{Status: "ready"}, nil
	}
	guardf(trim(job.AbsolutePath) == "", "缩略图任务缺少原文件路径（条目 %s）", job.ItemID)
	if job.HighPriority {
		ctx = ocrhelper.WithHighPriority(ctx)
	}
	return s.runHelper(ctx, s.thumbClient, timeout, ocrhelper.OCRRequest{Op: ocrhelper.OCROpThumb, Path: job.AbsolutePath, Out: job.OutPath})
}
func validateThumbImageBytes(data []byte) error {
	if bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}) || bytes.HasPrefix(data, []byte{0xFF, 0xD8, 0xFF}) || bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a")) || bytes.HasPrefix(data, []byte{'I', 'I', 0x2A, 0x00}) || bytes.HasPrefix(data, []byte{'M', 'M', 0x00, 0x2A}) || (len(data) >= 12 && bytes.HasPrefix(data, []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP"))) {
		return nil
	}
	return errors.New("文件头不是 PNG / JPEG / GIF / TIFF / WebP")
}
func (s *LibraryStore) setItemThumbStatus(id string, status model.OCRStatusKind) (err error) {
	defer catchErr(&err)
	check(s.requireDBWritable("写入缩略图状态"))
	dbID := parseDBID(id)
	guardf(dbID <= 0, "条目 id 无效，无法写入缩略图状态: %s", id)
	_ = mustWrap(s.dbExec(`UPDATE items SET thumb_status = ? WHERE id = ?`, string(status), dbID))("写入缩略图状态失败")
	if idx, pathChanged := s.forceThumbStatusInMemory(id, status); idx >= 0 {
		s.syncGroupedCacheItem(idx)
		if pathChanged || status == model.OCRStatusReady {
			s.patchMediaEntry(s.baseItems[idx])
		}
	}
	return nil
}
func (s *LibraryStore) forceThumbStatusInMemory(id string, status model.OCRStatusKind) (int, bool) {
	if idx := s.findItemIndex(id); idx >= 0 {
		prev := s.baseItems[idx].ThumbPath
		s.baseItems[idx].ThumbStatus, s.baseItems[idx].ThumbPath = status, thumbDisplayPath(s.CurrentLocation, s.baseItems[idx], status)
		return idx, prev != s.baseItems[idx].ThumbPath
	}
	return -1, false
}
func (s *LibraryStore) clearThumbAttempts(id string) { delete(s.thumbAttemptsByID, id) }
func (s *LibraryStore) cleanupThumbJob(job ThumbJob) {
	if tmp := trim(job.OutPath); tmp != "" && s.CurrentLocation != nil {
		if cleaned := filepath.Clean(tmp); strings.HasPrefix(cleaned, s.CurrentLocation.ThumbsDirPath()+string(filepath.Separator)) {
			_ = os.Remove(cleaned)
		}
	}
	if s.thumbInflight != nil && s.thumbInflight[job.ItemID] == job.Revision {
		delete(s.thumbInflight, job.ItemID)
	}
}
func (s *LibraryStore) promoteThumbFile(job ThumbJob) (err error) {
	defer catchErr(&err)
	tmp := trim(job.OutPath)
	guard(tmp == "", "缩略图任务缺少中转路径")
	info, e := os.Stat(tmp)
	guard(e != nil || info.IsDir() || info.Size() <= 0, "Helper 生成的缩略图中转文件缺失或为空")
	final := strings.TrimSuffix(tmp, ".tmp")
	guardf(final == tmp, "缩略图中转路径缺少 .tmp 后缀: %s", tmp)
	checkf(os.MkdirAll(filepath.Dir(final), 0o755), "创建缩略图目录失败")
	return os.Rename(tmp, final)
}
func (s *LibraryStore) failThumb(job ThumbJob, item model.AssetItem, cause error) error {
	s.cleanupThumbJob(job)
	if cause == nil {
		cause = errors.New("缩略图 Helper 调用失败")
	}
	resolved := firstNonEmpty(item.ID, job.ItemID)
	s.thumbAttemptsByID = nonNilMap(s.thumbAttemptsByID)
	s.thumbAttemptsByID[resolved]++
	next := pick(s.thumbAttemptsByID[resolved] < thumbMaxAttempts, model.OCRStatusPending, model.OCRStatusFailed)
	if err := s.setItemThumbStatus(resolved, next); err != nil {
		return err
	}
	if next == model.OCRStatusFailed && trim(job.PosterURL) == "" {
		s.notifyMain(model.NoticeError, fmt.Sprintf("「%s」缩略图生成失败：%v（可在检查器手动重试）", item.Title, cause))
	}
	return nil
}
func thumbFailureCause(res ocrhelper.OCRHelperResult, runErr error, timeout time.Duration) error {
	if runErr != nil {
		switch {
		case errors.Is(runErr, context.DeadlineExceeded):
			return fmt.Errorf("缩略图生成超时（单张超时 %s）", timeout)
		case errors.Is(runErr, context.Canceled):
			return errors.New("缩略图生成被取消")
		}
		return runErr
	}
	code := normalizeOCRCode(res.Code)
	msg := firstNonEmpty(trim(res.Error), map[string]string{ocrhelper.OCRCodeUnsupported: "该文件类型不支持生成缩略图", ocrhelper.OCRCodeDecodeFailed: "无法解码文件内容", ocrhelper.OCRCodeTimeout: "缩略图生成超时"}[code], "缩略图 Helper 调用失败")
	if st := trim(res.Status); st != "" && st != "error" {
		msg = fmt.Sprintf("缩略图 Helper 返回未知状态 %q：%s", st, msg)
	}
	return fmt.Errorf("%s（错误码 %s）", msg, code)
}
