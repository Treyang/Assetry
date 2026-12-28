package core

import (
	"assetry/internal/core/ingest"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/egoist/mygo/plugins/sqlite"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

func (s *LibraryStore) notifyChannel(fromNotch bool, kind model.NoticeKind, msg string) {
	if fromNotch {
		s.notifyNotch(kind, msg)
	} else {
		s.notifyMain(kind, msg)
	}
}
func (s *LibraryStore) IngestFiles(paths []string, fromNotch bool) []model.AssetItem {
	if !s.ensureLibraryReady(fromNotch) {
		return nil
	}
	_, jobs, err := s.BeginFileIngest(paths, fromNotch)
	if err != nil {
		s.reportStoreError(err, fromNotch)
		return nil
	}
	var created []model.AssetItem
	skipped := 0
	for _, job := range jobs {
		if item, ok, jErr := s.runIngestJobSync(job); jErr != nil {
			s.reportStoreError(jErr, fromNotch)
		} else if ok {
			created = append(created, item)
		} else {
			skipped++
		}
	}
	if len(created) == 0 {
		s.notifyChannel(fromNotch, model.NoticeInfoIfEmpty, "未发现有效文件（已跳过文件夹、失效路径或 0 字节空文件），未创建空卡片")
		return nil
	}
	if fromNotch {
		s.notifyNotch(model.NoticeClear, "")
		return created
	}
	msg := fmt.Sprintf("已收容：%s", created[0].Title)
	if len(created) > 1 {
		msg = fmt.Sprintf("已批量收容 %d 项素材", len(created))
	}
	if skipped > 0 {
		msg = fmt.Sprintf("已收容 %d 项，自动跳过 %d 个无效项", len(created), skipped)
	}
	s.notifyMain(model.NoticeInfo, msg)
	return created
}
func (s *LibraryStore) runIngestJobSync(job *ingest.IngestJob) (model.AssetItem, bool, error) {
	prepared, err := ingest.RunIngestJob(job)
	if err != nil {
		return model.AssetItem{}, false, err
	}
	if prepared == nil {
		return model.AssetItem{}, false, errors.New("收容准备结果为空")
	}
	if prepared.Skipped {
		_ = ingest.DiscardPreparedIngest(prepared)
		return model.AssetItem{}, false, nil
	}
	item, outcome, err := s.CommitIngest(context.Background(), prepared)
	if err != nil || outcome != ingest.CommitInserted {
		_ = ingest.DiscardPreparedIngest(prepared)
		return model.AssetItem{}, false, err
	}
	return item, true, nil
}
func (s *LibraryStore) insertItemRecord(rec ingest.ItemRecord) (model.AssetItem, error) {
	ctx, cancel := context.WithTimeout(context.Background(), ingestCommitTimeout)
	defer cancel()
	return s.insertItemRecordContext(ctx, rec)
}
func (s *LibraryStore) insertItemRecordContext(ctx context.Context, rec ingest.ItemRecord) (model.AssetItem, error) {
	if s.db == nil {
		return model.AssetItem{}, fmt.Errorf("数据库连接未建立，无法入库")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if rec.Item.ExternalSource == "" {
		rec.Item.MediaIndex = -1
	}
	saved, err := (&dbStore{db: s.db}).insertItem(ctx, rec)
	if err != nil {
		return model.AssetItem{}, err
	}
	s.bumpItemRevision(saved.ID)
	s.baseItems = append([]model.AssetItem{saved}, s.baseItems...)
	s.invalidateSearchCache()
	if model.IsCollectionItem(saved) {
		s.EnqueueNewCollectionAISummary([]string{saved.ID})
	}
	return saved, nil
}
func (s *LibraryStore) buildFileItemForDB(path, base, ext string, kind model.AssetKind, title string, info os.FileInfo) (model.AssetItem, error) {
	return ingest.BuildFileItemForKind(path, ext, kind, title, info.Size(), s.nowFn()), nil
}
func (s *LibraryStore) decorateLoadedItem(item *model.AssetItem) {
	if item.AspectRatio <= 0 {
		item.AspectRatio = 1.24
	}
	if item.OCR.Kind == "" {
		item.OCR.Kind = model.OCRStatusNotApplicable
	}
	if item.Kind != model.AssetKindLink {
		return
	}
	if strings.TrimSpace(item.ExternalPosterURL) == "" {
		item.ThumbStatus, item.ThumbPath = model.OCRStatusNotApplicable, ""
		return
	}
	item.ThumbPath = thumbDisplayPath(s.CurrentLocation, *item, item.ThumbStatus)
}
func (s *LibraryStore) IngestTextOrURL(rawText string, fromNotch bool) *model.AssetItem {
	if !s.ensureLibraryReady(fromNotch) {
		return nil
	}
	trimmed := strings.TrimSpace(rawText)
	if trimmed == "" {
		s.notifyChannel(fromNotch, model.NoticeInfo, "输入内容为空，未创建空白卡片")
		return nil
	}
	if s.IsLibraryReadOnly {
		s.reportStoreError(fmt.Errorf("当前库处于只读保护模式，无法收容新内容（可先从备份恢复或重新选择库）"), fromNotch)
		return nil
	}
	now := s.nowFn()
	var rec ingest.ItemRecord
	if parsed, ok := model.ParseHTTPURL(trimmed); ok {
		title := firstNonEmpty(parsed.Host, "网页链接")
		if tail := filepath.Base(parsed.Path); tail != "" && tail != "/" && tail != "." {
			title += " · " + tail
		}
		item := model.AssetItem{Title: model.TruncateRunes(title, 48), Kind: model.AssetKindLink, Note: trimmed, SourceURL: parsed.String(), OCR: model.OCRStatus{Kind: model.OCRStatusNotApplicable}, AspectRatio: 1.38, CreatedAt: now, UpdatedAt: now}
		rec = ingest.ItemRecordFor(item, "", "", item.Title, "", nil, "", parsed.String(), "")
	} else {
		item := model.AssetItem{Title: collectionNoteTitleFromBody(trimmed), Kind: model.AssetKindNote, Note: trimmed, OCR: model.OCRStatus{Kind: model.OCRStatusNotApplicable}, AspectRatio: 1.18, BodyRuneCount: utf8.RuneCountInString(trimmed), BodyBytes: len(trimmed), CreatedAt: now, UpdatedAt: now}
		rec = ingest.ItemRecordFor(item, "", "", item.Title, "", nil, "", "", trimmed)
	}
	if s.hubMode {
		rec.Item.Space = model.ItemSpaceCollection
	}
	saved, err := s.insertItemRecord(rec)
	if err != nil {
		s.reportStoreError(err, fromNotch)
		return nil
	}
	if fromNotch {
		s.notifyNotch(model.NoticeClear, "")
	} else {
		s.notifyMain(model.NoticeInfo, "已收容："+saved.Title)
	}
	return &saved
}
func (s *LibraryStore) IngestClipboardContent(text string, filePaths []string, fromNotch bool) *model.AssetItem {
	return s.IngestClipboard(ClipboardPayload{Text: text, FilePaths: filePaths}, fromNotch)
}
func (s *LibraryStore) ensureLibraryReady(fromNotch bool) bool {
	if !s.HasActiveLibrary() {
		s.ShowOnboardingWindow = true
		if msg := "请先选定一个文件夹作为资产库，再开始收集内容"; fromNotch {
			s.notifyNotch(model.NoticeOnboardingRequired, msg)
		} else {
			s.OnboardingErrorMessage = msg
		}
		return false
	}
	if s.IsLibraryDisconnected {
		s.notifyChannel(fromNotch, model.NoticeInfo, "当前资产库路径已失联，请先重新定位目录或切换库")
		return false
	}
	return true
}
func (s *LibraryStore) reportStoreError(err error, fromNotch bool) {
	s.notifyChannel(fromNotch, model.NoticeError, fmt.Sprintf("写入数据库失败：%v（本地数据未保存成功）", err))
}
func (s *LibraryStore) UpdateTitle(id, title string) {
	if trimmed := strings.TrimSpace(title); trimmed != "" {
		s.mutateItem(id, func(item *model.AssetItem) {
			item.Title = trimmed
			if model.IsCollectionItem(*item) || model.IsXPostItem(*item) {
				item.TitleLocked = true
			}
		})
	}
}
func (s *LibraryStore) UpdateNote(id, note string) {
	s.mutateItem(id, func(item *model.AssetItem) {
		if model.IsXPostItem(*item) && strings.TrimSpace(item.ExternalPostText) == "" && strings.TrimSpace(item.Note) != "" {
			legacy := model.ParseExternalPost(*item)
			item.ExternalPostText = firstNonEmpty(item.ExternalPostText, legacy.Text)
			item.ExternalAuthorName, item.ExternalAuthorHandle = firstNonEmpty(item.ExternalAuthorName, legacy.AuthorName), firstNonEmpty(item.ExternalAuthorHandle, legacy.AuthorHandle)
			item.ExternalQuotedAuthor, item.ExternalQuotedText, item.ExternalQuotedURL = firstNonEmpty(item.ExternalQuotedAuthor, legacy.QuotedAuthor), firstNonEmpty(item.ExternalQuotedText, legacy.QuotedText), firstNonEmpty(item.ExternalQuotedURL, legacy.QuotedURL)
		}
		item.Note = note
		if item.Kind == model.AssetKindNote && !model.IsXPostItem(*item) {
			item.BodyRuneCount, item.BodyBytes = utf8.RuneCountInString(note), len(note)
		}
	})
}
func (s *LibraryStore) UpdateSourceURL(id, rawURL string) {
	trimmed := strings.TrimSpace(rawURL)
	s.mutateItem(id, func(item *model.AssetItem) { item.SourceURL = trimmed })
	if current, ok := s.itemByID(id); ok && strings.TrimSpace(current.SourceURL) == trimmed {
		s.bumpItemRevision(id)
	}
}
func (s *LibraryStore) itemByID(id string) (model.AssetItem, bool) {
	if idx := s.findItemIndex(id); idx >= 0 {
		return s.baseItems[idx], true
	}
	return model.AssetItem{}, false
}
func (s *LibraryStore) AddTag(id, rawTag string) {
	if clean := strings.TrimSpace(strings.TrimPrefix(rawTag, "#")); clean != "" {
		s.mutateItem(id, func(item *model.AssetItem) {
			if !hasTagFold(item.Tags, clean) {
				item.Tags = append(item.Tags, clean)
			}
		})
	}
}
func (s *LibraryStore) RemoveTag(id, tag string) {
	s.mutateItem(id, func(item *model.AssetItem) {
		item.Tags = slices.DeleteFunc(item.Tags, func(v string) bool { return v == tag })
	})
}
func (s *LibraryStore) AddTagToGroup(itemID, tag string) {
	for _, id := range s.GroupMemberIDs(itemID) {
		s.AddTag(id, tag)
	}
}
func (s *LibraryStore) RemoveTagFromGroup(itemID, tag string) {
	for _, id := range s.GroupMemberIDs(itemID) {
		s.RemoveTag(id, tag)
	}
}
func (s *LibraryStore) UpdateGroupNote(itemID, note string) {
	for _, id := range s.GroupMemberIDs(itemID) {
		s.UpdateNote(id, note)
	}
}
func (s *LibraryStore) UpdateGroupTitle(itemID, title string) {
	for _, id := range s.GroupMemberIDs(itemID) {
		s.UpdateTitle(id, title)
	}
}
func (s *LibraryStore) SetItemOCR(id string, ocr model.OCRStatus) error {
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
	ctx, cancel := dbCtx()
	defer cancel()
	if err := (&dbStore{db: s.db}).setItemOCR(ctx, candidate); err != nil {
		s.reportStoreError(err, false)
		return err
	}
	s.baseItems[idx] = candidate
	s.invalidateSearchCache()
	return nil
}

const (
	RediscoverDefaultLimit = 3
	RediscoverMaxLimit     = 10
)

type triageRowState struct{ snoozeUntil, rediscoveredAt int64 }

func (s *LibraryStore) triageNow() time.Time {
	if s != nil && s.nowFn != nil {
		return s.nowFn()
	}
	return time.Now()
}
func normalizeTriageLimit(limit, def, maxLimit int) int {
	if limit <= 0 {
		return def
	}
	return min(limit, maxLimit)
}
func (s *LibraryStore) triageTableReady(ctx context.Context) bool {
	if s == nil || s.db == nil {
		return false
	}
	cols, err := schema.TableColumns(ctx, s.db, "item_triage")
	return err == nil && cols["snooze_until"] && cols["rediscovered_at"] && cols["item_id"]
}
func (s *LibraryStore) readTriageAndDeleted(ctx context.Context) (map[int64]triageRowState, map[int64]bool) {
	states, deleted := make(map[int64]triageRowState), make(map[int64]bool)
	if s == nil || s.db == nil {
		return states, deleted
	}
	if s.triageTableReady(ctx) {
		if rows, err := s.db.Query(ctx, `SELECT item_id, COALESCE(snooze_until,0), COALESCE(rediscovered_at,0) FROM item_triage`); err != nil {
			log.Printf("assetry/triage: 读取分诊状态失败: %v", err)
		} else {
			for _, r := range rows.Values {
				if id := rowInt(r, 0); len(r) >= 3 && id > 0 {
					states[id] = triageRowState{rowInt(r, 1), rowInt(r, 2)}
				}
			}
		}
	}
	if rows, err := s.db.Query(ctx, `SELECT id FROM items WHERE deleted_at IS NOT NULL AND deleted_at <> 0`); err == nil {
		for _, r := range rows.Values {
			if id := rowInt(r, 0); id > 0 {
				deleted[id] = true
			}
		}
	}
	return states, deleted
}
func (s *LibraryStore) writeTriageStates(dbIDs []int64, snoozeUntil, rediscoveredAt int64, preserveSnooze bool) error {
	nowMs, stmts := s.triageNow().UnixMilli(), make([]sqlite.Statement, len(dbIDs))
	for i, dbID := range dbIDs {
		if preserveSnooze {
			stmts[i] = sqlite.Statement{SQL: `INSERT INTO item_triage (item_id, snooze_until, rediscovered_at, updated_at) VALUES (?, 0, ?, ?) ON CONFLICT(item_id) DO UPDATE SET rediscovered_at=excluded.rediscovered_at, updated_at=excluded.updated_at`, Args: []any{dbID, rediscoveredAt, nowMs}}
		} else {
			stmts[i] = sqlite.Statement{SQL: `INSERT INTO item_triage (item_id, snooze_until, rediscovered_at, updated_at) VALUES (?, ?, 0, ?) ON CONFLICT(item_id) DO UPDATE SET snooze_until=excluded.snooze_until, updated_at=excluded.updated_at`, Args: []any{dbID, snoozeUntil, nowMs}}
		}
	}
	ctx, cancel := dbCtx()
	defer cancel()
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("写入分诊状态失败: %w", err)
	}
	for _, dbID := range dbIDs {
		s.bumpItemRevision(dbItemID(dbID))
	}
	if len(dbIDs) > 0 {
		s.invalidateSearchCache()
	}
	return nil
}
func (s *LibraryStore) requireTriageWritable(action string) error {
	if err := s.requireDBWritable(action); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if !s.triageTableReady(ctx) {
		return fmt.Errorf("当前数据库尚未建立状态表（item_triage），无法%s；请先升级到 SQLite V6 指标库后重试", action)
	}
	return nil
}
func (s *LibraryStore) RediscoverItems(now time.Time, limit int) []model.AssetItem {
	if s == nil || len(s.baseItems) == 0 {
		return nil
	}
	if now.IsZero() {
		now = s.triageNow()
	}
	cutoff := now.AddDate(0, 0, -30)
	cutoffMs := cutoff.UnixMilli()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	states, deleted := s.readTriageAndDeleted(ctx)
	cancel()
	type scored struct {
		item  model.AssetItem
		score [32]byte
	}
	var candidates []scored
	seed := now.Format("2006-01-02") + "|" + strings.TrimSpace(s.libraryUID)
	for _, item := range s.baseItems {
		if item.AssetTier != model.AssetTierAsset || item.FileHealth.Missing || item.CreatedAt.IsZero() || !item.CreatedAt.Before(cutoff) {
			continue
		}
		if dbID := itemDBID(item); deleted[dbID] || states[dbID].rediscoveredAt > cutoffMs {
			continue
		}
		candidates = append(candidates, scored{cloneItem(item), sha256.Sum256([]byte(seed + "|" + firstNonEmpty(strings.TrimSpace(item.UID), item.ID)))})
	}
	sort.Slice(candidates, func(i, j int) bool {
		if c := bytes.Compare(candidates[i].score[:], candidates[j].score[:]); c != 0 {
			return c < 0
		}
		if candidates[i].item.UID != candidates[j].item.UID {
			return candidates[i].item.UID < candidates[j].item.UID
		}
		return candidates[i].item.ID < candidates[j].item.ID
	})
	candidates = candidates[:min(len(candidates), normalizeTriageLimit(limit, RediscoverDefaultLimit, RediscoverMaxLimit))]
	out := make([]model.AssetItem, len(candidates))
	for i, c := range candidates {
		out[i] = c.item
	}
	return out
}
func (s *LibraryStore) DismissRediscover(itemID string, now time.Time) error {
	key := strings.TrimSpace(itemID)
	if key == "" {
		return fmt.Errorf("关闭重温缺少条目标识")
	}
	item, ok := s.ItemByID(key)
	if !ok {
		item, ok = s.ItemByUID(key)
	}
	if !ok || item.ID == "" {
		return fmt.Errorf("找不到条目: %s", itemID)
	}
	if err := s.requireTriageWritable("关闭重温"); err != nil {
		return err
	}
	if err := s.checkItemMetadataWritable(item); err != nil {
		return err
	}
	dbID := itemDBID(item)
	if dbID <= 0 {
		return fmt.Errorf("条目尚未落库，无法记录重温关闭: %s", item.ID)
	}
	if now.IsZero() {
		now = s.triageNow()
	}
	return s.writeTriageStates([]int64{dbID}, 0, now.UnixMilli(), true)
}
