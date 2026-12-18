package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"assetry/internal/core/ingest"
	"assetry/internal/core/model"
)

func (s *LibraryStore) notifyChannel(fromNotch bool, kind model.NoticeKind, msg string) {
	if fromNotch {
		s.notifyNotch(kind, msg)
	} else {
		s.notifyMain(kind, msg)
	}
}

// IngestFiles 同步兼容入口：按顺序执行三段式收容。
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
		item, ok, jErr := s.runIngestJobSync(job)
		if jErr != nil {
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
	msg := fmt.Sprintf("已收容：%s", created[0].Title)
	if len(created) > 1 {
		msg = fmt.Sprintf("已批量收容 %d 项素材", len(created))
	}
	if skipped > 0 {
		msg = fmt.Sprintf("已收容 %d 项，自动跳过 %d 个无效项", len(created), skipped)
	}
	if fromNotch {
		s.notifyNotch(model.NoticeClear, "")
	} else {
		s.notifyMain(model.NoticeInfo, msg)
	}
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

// IngestTextOrURL 收容纯文本、Prompt 或 http/https 网页链接。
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
		host := firstNonEmpty(parsed.Host, "网页链接")
		title := host
		if tail := filepath.Base(parsed.Path); tail != "" && tail != "/" && tail != "." {
			title = host + " · " + tail
		}
		item := model.AssetItem{
			Title: model.TruncateRunes(title, 48), Kind: model.AssetKindLink, Note: trimmed, SourceURL: parsed.String(),
			OCR: model.OCRStatus{Kind: model.OCRStatusNotApplicable}, AspectRatio: 1.38, CreatedAt: now, UpdatedAt: now,
		}
		rec = ingest.ItemRecordFor(item, "", "", item.Title, "", nil, "", parsed.String(), "")
	} else {
		firstLine := trimmed
		if idx := strings.IndexAny(trimmed, "\r\n"); idx >= 0 {
			firstLine = strings.TrimSpace(trimmed[:idx])
		}
		item := model.AssetItem{
			Title: model.TruncateRunes(firstLine, 28), Kind: model.AssetKindNote, Note: trimmed,
			OCR: model.OCRStatus{Kind: model.OCRStatusNotApplicable}, AspectRatio: 1.18,
			BodyRuneCount: utf8.RuneCountInString(trimmed), BodyBytes: len(trimmed), CreatedAt: now, UpdatedAt: now,
		}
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
		msg := "请先选定一个文件夹作为资产库，再开始收集内容"
		if fromNotch {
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
			item.ExternalAuthorName = firstNonEmpty(item.ExternalAuthorName, legacy.AuthorName)
			item.ExternalAuthorHandle = firstNonEmpty(item.ExternalAuthorHandle, legacy.AuthorHandle)
			item.ExternalQuotedAuthor = firstNonEmpty(item.ExternalQuotedAuthor, legacy.QuotedAuthor)
			item.ExternalQuotedText = firstNonEmpty(item.ExternalQuotedText, legacy.QuotedText)
			item.ExternalQuotedURL = firstNonEmpty(item.ExternalQuotedURL, legacy.QuotedURL)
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
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := (&dbStore{db: s.db}).setItemOCR(ctx, candidate); err != nil {
		s.reportStoreError(err, false)
		return err
	}
	s.baseItems[idx] = candidate
	s.invalidateSearchCache()
	return nil
}
