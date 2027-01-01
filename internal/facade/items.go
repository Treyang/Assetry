package facade

import (
	"assetry/internal/core"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"html"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

func findItemView(st *core.LibraryStore, idOrUID string) (model.AssetItem, bool) {
	if key := strings.TrimSpace(idOrUID); key != "" {
		if item, ok := st.ItemViewByID(key); ok {
			return item, true
		}
		return st.ItemViewByUID(key)
	}
	return model.AssetItem{}, false
}
func (s *Service) GetItem(ctx context.Context, idOrUID string) (ItemDetailDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (ItemDetailDTO, error) {
		rev, key := st.ReadRevision(), strings.TrimSpace(idOrUID)
		if key != "" && s.detailCacheRev == rev {
			if cached, ok := s.detailCache[key]; ok {
				return cached, nil
			}
		}
		item, ok := findItemView(st, key)
		if !ok {
			return ItemDetailDTO{}, fmt.Errorf("找不到条目: %s", idOrUID)
		}
		detail, err := s.buildDetail(st, item)
		if err != nil {
			return ItemDetailDTO{}, err
		}
		when(s.detailCacheRev != rev, func() { s.detailCacheRev = rev; clear(s.detailCache) })
		when(s.detailCache == nil, func() { s.detailCache = make(map[string]ItemDetailDTO, 16) })
		when(len(s.detailCache) >= maxDetailCacheEntries, func() { clear(s.detailCache) })
		s.detailCache[key] = detail
		return detail, nil
	})
}
func (s *Service) buildDetail(st *core.LibraryStore, item model.AssetItem) (ItemDetailDTO, error) {
	detail := ItemDetailDTO{ItemSummaryDTO: s.buildSummary(st, item), Note: item.Note, LocalFilePath: itemAbsPath(st, item), RelativePath: item.RelativePath, OCRText: item.OCR.ExtractedText(), AISummary: item.AISummary, PostText: item.ExternalPostText, PostAuthor: cmp.Or(strings.TrimSpace(item.ExternalAuthorName), strings.TrimSpace(item.ExternalAuthorHandle)), SourceLinks: []RelationLinkDTO{}, DerivedLinks: []RelationLinkDTO{}, CanEditText: canEditText(st, item)}
	if m, ok := st.MountForItem(item); ok {
		detail.MountName = m.DisplayName
	}
	needOCR := item.OCR.Kind == model.OCRStatusReady && detail.OCRText == ""
	if strings.TrimSpace(item.UID) != "" || needOCR {
		ocrText, sources, derived, err := st.LoadItemDetailExtras(item.ID, item.UID, needOCR)
		if err != nil {
			return ItemDetailDTO{}, err
		}
		when(needOCR && ocrText != "", func() { detail.OCRText = ocrText })
		when(len(sources) > 0, func() {
			detail.SourceLinks = relationLinks(st, sources, func(rel model.ItemRelation) string { return rel.ToUID })
		})
		when(len(derived) > 0, func() {
			detail.DerivedLinks = relationLinks(st, derived, func(rel model.ItemRelation) string { return rel.FromUID })
		})
	}
	group, ok := st.GroupForItem(item.ID)
	when(!ok, func() { group = model.ItemGroup{Key: item.ID, Cover: item, Members: []model.AssetItem{item}} })
	detail.Members = make([]ItemSummaryDTO, len(group.Members))
	var excerptIDs []string
	want := func(id string, k model.AssetKind, prev string) {
		when(prev == "" && (k == model.AssetKindText || k == model.AssetKindCode), func() { excerptIDs = append(excerptIDs, id) })
	}
	want(item.ID, item.Kind, detail.PreviewText)
	for i, m := range group.Members {
		detail.Members[i] = s.buildSummary(st, m)
		want(m.ID, m.Kind, detail.Members[i].PreviewText)
	}
	if len(excerptIDs) > 0 {
		if excerpts := st.TextExcerpts(excerptIDs); len(excerpts) > 0 {
			when(detail.PreviewText == "" && excerpts[item.ID] != "", func() { detail.PreviewText = truncatePreviewText(excerpts[item.ID], 600) })
			for i := range detail.Members {
				when(detail.Members[i].PreviewText == "" && excerpts[detail.Members[i].ID] != "", func() { detail.Members[i].PreviewText = truncatePreviewText(excerpts[detail.Members[i].ID], 600) })
			}
		}
	}
	detail.Tags = groupTagsOrEmpty(group)
	suggestions, err := suggestedTags(st, item, detail.OCRText)
	if err != nil {
		return ItemDetailDTO{}, err
	}
	detail.SuggestedTags = suggestions
	return detail, nil
}
func relationLinks(st *core.LibraryStore, rels []model.ItemRelation, targetUID func(model.ItemRelation) string) []RelationLinkDTO {
	return mapSlice(rels, func(rel model.ItemRelation) RelationLinkDTO {
		uid := targetUID(rel)
		if target, ok := st.ItemViewByUID(uid); ok {
			return RelationLinkDTO{UID: uid, Kind: string(rel.Kind), Title: model.DisplayTitleForGroup(model.ItemGroup{Cover: target, Members: []model.AssetItem{target}})}
		}
		return RelationLinkDTO{UID: uid, Kind: string(rel.Kind), Missing: true, Title: "已移入废纸篓或不可用"}
	})
}
func canEditText(st *core.LibraryStore, item model.AssetItem) bool {
	if item.RelativePath == "" || item.Space == model.ItemSpaceCollection {
		return false
	}
	m, ok := st.MountForItem(item)
	return ok && m.State == model.MountStateOnline && m.Capability.CanWrite()
}
func (s *Service) ReadTextFile(ctx context.Context, itemID string) (EditableTextDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (EditableTextDTO, error) {
		id := strings.TrimSpace(itemID)
		snap, err := st.ReadEditableTextItem(id)
		return editableTextDTO(id, snap), err
	})
}
func (s *Service) SaveTextFile(ctx context.Context, req SaveTextRequest) (EditableTextDTO, error) {
	return mutateStoreVal(s, ctx, "text:save", func(st *core.LibraryStore) (EditableTextDTO, error) {
		itemID, rawMtime, baseSize, baseSha := strings.TrimSpace(req.ItemID), strings.TrimSpace(req.Expected.MtimeNs), req.Expected.Size, req.Expected.Sha256
		when(baseSha == "" && req.BaseSha256 != "", func() { baseSize, rawMtime, baseSha = req.BaseSize, strings.TrimSpace(req.BaseMtimeNs), req.BaseSha256 })
		var mtimeNs int64
		if rawMtime != "" {
			var err error
			if mtimeNs, err = strconv.ParseInt(rawMtime, 10, 64); err != nil {
				return EditableTextDTO{}, fmt.Errorf("文本保存基线时间戳格式无效（%q）: %w", rawMtime, err)
			}
		}
		_, snap, err := st.SaveEditableTextItem(itemID, req.Content, libfs.TextFileSnapshot{Size: baseSize, MtimeNs: mtimeNs, Sha256: baseSha})
		if err != nil {
			return EditableTextDTO{}, pick(errors.Is(err, libfs.ErrExternalConflict), fmt.Errorf("conflict: %w", err), err)
		}
		if s.sys.TextFileSaved != nil {
			if stored, ok := st.ItemByID(itemID); ok {
				if absPath := itemAbsPath(st, stored); absPath != "" {
					s.sys.TextFileSaved(itemID, absPath, snap.MtimeNs)
				}
			}
		}
		return editableTextDTO(itemID, snap), nil
	})
}
func editableTextDTO(itemID string, snap libfs.TextFileSnapshot) EditableTextDTO {
	return EditableTextDTO{ItemID: itemID, Content: snap.Content, Size: snap.Size, MtimeNs: strconv.FormatInt(snap.MtimeNs, 10), Sha256: snap.Sha256}
}
func (s *Service) CreateNote(ctx context.Context, req CreateNoteRequest) (ItemDetailDTO, error) {
	return mutateStoreVal(s, ctx, "create", func(st *core.LibraryStore) (ItemDetailDTO, error) {
		mountUID, tags := strings.TrimSpace(req.MountUID), normalizeTags(req.Tags)
		if req.JournalToday && mountUID == "" {
			if inbox, ok := st.InboxMount(); ok {
				mountUID = inbox.UID
			}
		}
		var item model.AssetItem
		var err error
		switch {
		case mountUID != "" && req.JournalToday:
			item, _, err = st.OpenOrCreateJournalToday(mountUID, time.Time{})
			if err == nil && strings.TrimSpace(req.Body) != "" {
				snap, rErr := st.ReadEditableTextItem(item.ID)
				if rErr != nil {
					return ItemDetailDTO{}, fmt.Errorf("读取今日日记失败: %w", rErr)
				}
				next := snap.Content
				when(strings.TrimSpace(next) != "", func() { next += pick(strings.HasSuffix(next, "\n"), "\n", "\n\n") })
				when(strings.TrimSpace(req.Title) != "", func() { next += "## " + strings.TrimSpace(req.Title) + "\n\n" })
				if _, _, sErr := st.SaveEditableTextItem(item.ID, next+strings.TrimSpace(req.Body)+"\n", snap); sErr != nil {
					return ItemDetailDTO{}, fmt.Errorf("写入今日日记失败: %w", sErr)
				}
			}
		case mountUID != "":
			item, err = st.CreateMountMarkdown(mountUID, "", req.Title, req.Body, nil)
		default:
			item, err = st.CreateCollectionNote(req.Title, req.Body, "", tags)
			tags = nil
		}
		if err != nil {
			return ItemDetailDTO{}, err
		}
		for _, tag := range tags {
			if _, err := st.AddTagToItems([]string{item.ID}, tag); err != nil {
				return ItemDetailDTO{}, err
			}
		}
		s.triggerEmbeddingsNow()
		return s.reloadDetail(st, item.ID, "笔记已创建，但条目索引未能刷新", false)
	})
}
func (s *Service) UpdateItemMeta(ctx context.Context, req UpdateItemMetaRequest) (ItemDetailDTO, error) {
	return mutateStoreVal(s, ctx, "meta", func(st *core.LibraryStore) (ItemDetailDTO, error) {
		id := strings.TrimSpace(req.ItemID)
		if _, ok := findItem(st, id); !ok {
			return ItemDetailDTO{}, fmt.Errorf("找不到条目: %s", req.ItemID)
		}
		when(req.Title != nil, func() { st.UpdateGroupTitle(id, *req.Title) })
		when(req.Note != nil, func() { st.UpdateGroupNote(id, *req.Note) })
		return s.reloadDetail(st, id, "条目索引刷新失败", true)
	})
}
func batchDTO(n int) BatchResultDTO { return BatchResultDTO{Affected: n, Updated: n} }
func (s *Service) AddTag(ctx context.Context, req BatchTagRequest) (BatchResultDTO, error) {
	return mutateStoreVal(s, ctx, "tag", func(st *core.LibraryStore) (BatchResultDTO, error) {
		n, err := st.AddTagToItems(req.ItemIDs, req.Tag)
		return batchDTO(n), err
	})
}
func (s *Service) RemoveTag(ctx context.Context, req RemoveTagRequest) (BatchResultDTO, error) {
	return mutateStoreVal(s, ctx, "tag", func(st *core.LibraryStore) (BatchResultDTO, error) {
		id := strings.TrimSpace(req.ItemID)
		if _, ok := findItem(st, id); !ok {
			return BatchResultDTO{}, fmt.Errorf("找不到条目: %s", req.ItemID)
		}
		st.RemoveTagFromGroup(id, req.Tag)
		return batchDTO(len(st.GroupMemberIDs(id))), nil
	})
}
func (s *Service) SetTier(ctx context.Context, req SetTierRequest) (BatchResultDTO, error) {
	return mutateStoreVal(s, ctx, "tier", func(st *core.LibraryStore) (BatchResultDTO, error) {
		tier := model.AssetTier(strings.TrimSpace(req.Tier))
		if tier != model.AssetTierAsset && tier != model.AssetTierSource {
			return BatchResultDTO{}, fmt.Errorf("无效的条目归属: %q（只允许 asset / source）", req.Tier)
		}
		return batchDTO(len(req.ItemIDs)), st.SetItemsAssetTierWithLock(req.ItemIDs, tier, !req.Unlock)
	})
}
func (s *Service) MoveToMount(ctx context.Context, req MoveToMountRequest) (BatchResultDTO, error) {
	return mutateStoreVal(s, ctx, "move", func(st *core.LibraryStore) (BatchResultDTO, error) {
		n, err := st.MoveItemsToMount(req.ItemIDs, strings.TrimSpace(req.TargetMountUID))
		return batchDTO(n), err
	})
}
func (s *Service) DeleteItems(ctx context.Context, req DeleteItemsRequest) (DeleteResultDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (DeleteResultDTO, error) {
		if len(req.ItemIDs) == 0 {
			return DeleteResultDTO{}, errors.New("删除请求缺少条目 ID")
		}
		if req.Confirmed {
			pending := st.PendingInPlaceDelete
			if pending == nil || !pendingExactMatches(st, req.ItemIDs, pending) {
				return DeleteResultDTO{Outcome: "failed", Message: "待确认删除批次不存在或与当前请求条目不匹配，请先发起删除并重新确认", CanUndo: st.HasUndoableDelete()}, nil
			}
			if pc := max(1, len(pending.MemberIDs)); st.ConfirmPendingInPlaceDelete() == core.DeletePerformed {
				s.notifyChanged("delete")
				return DeleteResultDTO{Outcome: "performed", Message: "已移入系统废纸篓（可撤回）", CanUndo: st.HasUndoableDelete(), PendingCount: pc}, nil
			}
			return DeleteResultDTO{Outcome: "failed", Message: "删除未执行：废纸篓不可用或索引写入失败，现场已保留", CanUndo: st.HasUndoableDelete()}, nil
		}
		switch st.DeleteItemGroups(req.ItemIDs) {
		case core.DeletePerformed:
			s.notifyChanged("delete")
			return DeleteResultDTO{Outcome: "performed", Message: "已移入系统废纸篓（可撤回）", CanUndo: st.HasUndoableDelete()}, nil
		case core.DeleteNeedsInPlaceConfirm:
			if p := st.PendingInPlaceDelete; p != nil {
				return DeleteResultDTO{Outcome: "needs_confirm", PendingTitle: p.Title, PendingCount: max(1, len(p.MemberIDs)), Message: fmt.Sprintf("所选条目含库内原文件「%s」，确认后会移入系统废纸篓（可撤回）", p.Title), CanUndo: st.HasUndoableDelete()}, nil
			}
			return DeleteResultDTO{Outcome: "failed", Message: "删除未执行：待确认信息缺失，请重试"}, nil
		default:
			return DeleteResultDTO{Outcome: "failed", Message: "删除未执行：只读保护、文件夹离线或索引写入失败，现场已保留"}, nil
		}
	})
}
func (s *Service) UndoDelete(ctx context.Context) (UndoResultDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (UndoResultDTO, error) {
		restored, canUndo := st.UndoLastDelete(), st.HasUndoableDelete()
		if restored == nil {
			return UndoResultDTO{CanUndo: canUndo, Message: "没有可撤回的删除"}, nil
		}
		s.notifyChanged("undo")
		return UndoResultDTO{Restored: true, ItemID: restored.ID, Title: restored.Title, Message: "已恢复「" + restored.Title + "」", CanUndo: canUndo}, nil
	})
}
func pendingExactMatches(st *core.LibraryStore, reqIDs []string, pending *core.PendingInPlaceDelete) bool {
	if st == nil || pending == nil || len(reqIDs) == 0 {
		return false
	}
	members := pending.MemberIDs
	when(len(members) == 0 && pending.ItemID != "", func() { members = []string{pending.ItemID} })
	pendingSet, reqSet := make(map[string]bool, len(members)), make(map[string]bool, len(reqIDs))
	for _, id := range members {
		when(id != "", func() { pendingSet[id] = true })
	}
	if len(pendingSet) == 0 {
		return false
	}
	for _, id := range reqIDs {
		if strings.TrimSpace(id) == "" {
			continue
		}
		if expanded := st.GroupMemberIDs(id); len(expanded) == 0 {
			reqSet[id] = true
		} else {
			for _, mid := range expanded {
				when(mid != "", func() { reqSet[mid] = true })
			}
		}
	}
	return maps.Equal(reqSet, pendingSet)
}
func (s *Service) OpenItem(ctx context.Context, req OpenItemRequest) error {
	action := cmp.Or(strings.ToLower(strings.TrimSpace(req.Action)), "default")
	if !slices.Contains([]string{"default", "reveal", "external", "quicklook", "source"}, action) {
		return fmt.Errorf("无效的打开方式: %q", req.Action)
	}
	if req.Displayed && (action == "default" || action == "quicklook") {
		return s.withDisplayFiles(ctx, []string{req.ItemID}, func(paths []string, _ model.AssetKind) error {
			if s.sys.OpenHandler == nil {
				return errOpenHandlerMissing
			}
			return s.openLocal(action, paths[0])
		})
	}
	return s.withStore(ctx, func(st *core.LibraryStore) error {
		item, ok := findItem(st, req.ItemID)
		if !ok {
			return fmt.Errorf("找不到条目: %s", req.ItemID)
		}
		if action == "source" {
			if raw := collectionPostSourceURL(st, item); raw != "" {
				if s.sys.OpenHandler == nil {
					return errOpenHandlerMissing
				}
				return s.sys.OpenHandler("external", raw)
			}
			action = "default"
		}
		target, isURL := "", false
		if absPath := itemAbsPath(st, item); absPath != "" {
			if info, err := os.Lstat(absPath); err == nil && info.Mode().IsRegular() {
				target = absPath
			}
		}
		if target == "" {
			if raw := strings.TrimSpace(item.SourceURL); raw != "" {
				if _, ok := model.ParseHTTPURL(raw); ok {
					target, isURL = raw, true
				}
			}
		}
		switch {
		case target == "":
			return errors.New("该条目没有可打开的文件或链接")
		case isURL && (action == "reveal" || action == "quicklook"):
			return errors.New("链接条目无法在访达中显示或使用 Quick Look 预览")
		case s.sys.OpenHandler == nil:
			return errOpenHandlerMissing
		case action == "default" && !isURL:
			return s.openLocal(action, target)
		default:
			return s.sys.OpenHandler(action, target)
		}
	})
}
func (s *Service) openLocal(action, target string) error {
	if action != "default" {
		return s.sys.OpenHandler(action, target)
	}
	err := s.sys.OpenHandler(action, target)
	if err == nil {
		return nil
	}
	if qlErr := s.sys.OpenHandler("quicklook", target); qlErr == nil {
		return nil
	} else {
		return fmt.Errorf("%w（快速预览回退失败: %v）", err, qlErr)
	}
}
func collectionPostSourceURL(st *core.LibraryStore, item model.AssetItem) string {
	if clean, err := sanitizeHTTPURL(item.SourceURL); err == nil {
		return clean
	}
	if group, ok := st.GroupForItem(item.ID); ok {
		for _, m := range group.Members {
			if clean, err := sanitizeHTTPURL(m.SourceURL); err == nil {
				return clean
			}
		}
	}
	return ""
}

// StartItemDrag 启动原生文件拖出，普通入口传原件，树入口交付经验证的展示版副本。
func (s *Service) StartItemDrag(ctx context.Context, req StartItemDragRequest) (StartItemDragResponse, error) {
	if !req.Displayed && s.sys.StartItemDrag == nil {
		return StartItemDragResponse{}, nil
	}
	ids := make([]string, 0, len(req.ItemIDs))
	seen := make(map[string]struct{}, len(req.ItemIDs))
	for _, raw := range req.ItemIDs {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return StartItemDragResponse{}, nil
	}
	if req.Displayed {
		err := s.withDisplayFiles(ctx, ids, func(paths []string, _ model.AssetKind) error {
			if s.sys.StartSnapshotDrag == nil {
				return errors.New("当前窗口无法拖出展示版")
			}
			ok, e := s.sys.StartSnapshotDrag(paths, req.Width, req.Height)
			if e != nil {
				return e
			}
			if !ok {
				return errors.New("未能启动展示版拖动")
			}
			return nil
		})
		return StartItemDragResponse{Started: err == nil}, err
	}
	return callStore(s, ctx, func(_ *core.LibraryStore) (StartItemDragResponse, error) {
		started, err := s.sys.StartItemDrag(ids, req.Width, req.Height)
		return StartItemDragResponse{Started: started}, err
	})
}
func (s *Service) CopyRef(ctx context.Context, req CopyRefRequest) (CopyRefResponse, error) {
	if req.Displayed && strings.EqualFold(strings.TrimSpace(req.Kind), "asset") {
		var out CopyRefResponse
		err := s.withDisplayFiles(ctx, []string{req.ItemID}, func(paths []string, kind model.AssetKind) error {
			if s.sys.ClipboardFileWriter == nil {
				return errClipboardMissing
			}
			if err := s.sys.ClipboardFileWriter(paths[0], kind); err != nil {
				return err
			}
			out.Text = paths[0]
			return nil
		})
		return out, err
	}
	return callStore(s, ctx, func(st *core.LibraryStore) (CopyRefResponse, error) {
		kind := cmp.Or(strings.ToLower(strings.TrimSpace(req.Kind)), "path")
		item, ok := findItem(st, req.ItemID)
		if !ok {
			return CopyRefResponse{}, fmt.Errorf("找不到条目: %s", req.ItemID)
		}
		absPath, text := itemAbsPath(st, item), ""
		switch kind {
		case "asset":
			if absPath != "" {
				if s.sys.ClipboardFileWriter == nil {
					return CopyRefResponse{}, errClipboardMissing
				}
				if err := s.sys.ClipboardFileWriter(absPath, item.Kind); err != nil {
					return CopyRefResponse{}, fmt.Errorf("复制资产到剪贴板失败: %w", err)
				}
				return CopyRefResponse{Text: absPath}, nil
			}
			if text = cmp.Or(strings.TrimSpace(item.SourceURL), strings.TrimSpace(item.ExternalPostText), strings.TrimSpace(item.Note), strings.TrimSpace(item.Title)); text == "" {
				return CopyRefResponse{}, errors.New("该条目没有可复制的资产文件或文本内容")
			}
		case "path":
			if text = cmp.Or(absPath, strings.TrimSpace(item.SourceURL)); text == "" {
				return CopyRefResponse{}, errors.New("该条目没有可复制的文件路径或链接")
			}
		case "markdown":
			text = formatMarkdownRef(item, absPath)
		default:
			return CopyRefResponse{}, fmt.Errorf("无效的复制类型: %q（只允许 asset / path / markdown）", req.Kind)
		}
		if s.sys.ClipboardWriter == nil {
			return CopyRefResponse{}, errClipboardMissing
		}
		if err := s.sys.ClipboardWriter(text); err != nil {
			return CopyRefResponse{}, fmt.Errorf("复制到剪贴板失败: %w", err)
		}
		return CopyRefResponse{Text: text}, nil
	})
}
func formatMarkdownRef(item model.AssetItem, absPath string) string {
	title := cmp.Or(strings.TrimSpace(item.Title), pick(absPath != "", filepath.Base(absPath), ""))
	escaped := strings.NewReplacer("\\", "\\\\", "[", "\\[", "]", "\\]").Replace(cmp.Or(strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(title)), "未命名"))
	escParens := strings.NewReplacer("(", "%28", ")", "%29")
	if absPath != "" {
		cleaned := filepath.Clean(strings.TrimSpace(absPath))
		if abs, err := filepath.Abs(cleaned); err == nil {
			cleaned = abs
		}
		slash := filepath.ToSlash(cleaned)
		when(!strings.HasPrefix(slash, "/"), func() { slash = "/" + slash })
		return pick(item.Kind == model.AssetKindImage, "![", "[") + escaped + "](" + escParens.Replace((&url.URL{Scheme: "file", Path: slash}).String()) + ")"
	}
	if rawURL := strings.TrimSpace(item.SourceURL); rawURL != "" {
		return "[" + escaped + "](" + escParens.Replace(rawURL) + ")"
	}
	return escaped
}
func (s *Service) SaveTextFileCopy(ctx context.Context, req SaveTextRequest) (EditableTextDTO, error) {
	return mutateStoreVal(s, ctx, "text:copy", func(st *core.LibraryStore) (EditableTextDTO, error) {
		created, snap, err := st.SaveEditableTextItemAsCopy(strings.TrimSpace(req.ItemID), req.Content)
		return editableTextDTO(created.ID, snap), err
	})
}
func (s *Service) RenameItem(ctx context.Context, req RenameItemRequest) (ItemDetailDTO, error) {
	return mutateStoreVal(s, ctx, "rename", func(st *core.LibraryStore) (ItemDetailDTO, error) {
		updated, err := st.RenameMountItem(strings.TrimSpace(req.ItemID), strings.TrimSpace(req.NewName))
		if err != nil {
			return ItemDetailDTO{}, err
		}
		return s.buildDetail(st, updated)
	})
}
func (s *Service) RetryOCR(ctx context.Context, itemID string) error {
	return s.mutateStore(ctx, "ocr:retry", func(st *core.LibraryStore) error {
		return afterErr(st.RetryOCR(strings.TrimSpace(itemID)), func() { callIf(s.bg.TriggerOCR) })
	})
}
func (s *Service) RelinkMissingFile(ctx context.Context, itemID string) (ItemDetailDTO, error) {
	picked, err := s.sys.PickFileHandler("选择要重新关联的原文件")
	if err != nil || strings.TrimSpace(picked) == "" {
		return ItemDetailDTO{}, err
	}
	return mutateStoreVal(s, ctx, "relink", func(st *core.LibraryStore) (ItemDetailDTO, error) {
		id := strings.TrimSpace(itemID)
		if !st.RelinkMissingFile(id, picked) {
			return ItemDetailDTO{}, errors.New("重连原文件失败，请检查所选文件是否有效且未被同目录其他条目占用")
		}
		return s.reloadDetail(st, id, "找不到条目", false)
	})
}
func (s *Service) SaveCollectionToAsset(ctx context.Context, req SaveCollectionRequest) (BatchResultDTO, error) {
	return mutateStoreVal(s, ctx, "collection:save", func(st *core.LibraryStore) (BatchResultDTO, error) {
		res, err := st.SaveCollectionGroupToAsset(strings.TrimSpace(req.ItemID), strings.TrimSpace(req.TargetMountUID))
		if err != nil {
			return BatchResultDTO{}, err
		}
		n := len(res.CreatedItems)
		return BatchResultDTO{Affected: n, Updated: n, Message: fmt.Sprintf("已转存 %d 项到「%s」", n, res.TargetMount.DisplayName)}, nil
	})
}
func (s *Service) exportDialog(ctx context.Context, title, defName string, fn func(*core.LibraryStore, string) (ExportResultDTO, error)) (ExportResultDTO, error) {
	dest, err := s.sys.SaveDialogHandler(title, defName)
	if err != nil || strings.TrimSpace(dest) == "" {
		return ExportResultDTO{Canceled: err == nil}, err
	}
	return callStore(s, ctx, func(st *core.LibraryStore) (ExportResultDTO, error) { return fn(st, dest) })
}
func (s *Service) ExportCollectionsMarkdown(ctx context.Context) (ExportResultDTO, error) {
	return s.exportDialog(ctx, "导出收藏夹为 Markdown", "assetry-collections.md", func(st *core.LibraryStore, dest string) (ExportResultDTO, error) {
		r, err := st.ExportCollectionsMarkdown(dest)
		return ExportResultDTO{OutputPath: r.OutputPath, ItemCount: r.ItemCount, GroupCount: r.GroupCount, BytesWritten: r.BytesWritten}, err
	})
}
func (s *Service) ExportMetadataJSON(ctx context.Context) (ExportResultDTO, error) {
	return s.exportDialog(ctx, "导出 AsseTry 元数据 JSON", "assetry-metadata.json", func(st *core.LibraryStore, dest string) (ExportResultDTO, error) {
		r, err := st.ExportLibraryMetadataJSON(dest)
		return ExportResultDTO{OutputPath: r.OutputPath, ItemCount: r.ItemCount, BytesWritten: r.BytesWritten}, err
	})
}
func (s *Service) WatchDocument(ctx context.Context, itemID string) error {
	id := strings.TrimSpace(itemID)
	if id == "" {
		return optHook(s, ctx, s.sys.WatchDocument != nil, func() error { s.sys.WatchDocument("", ""); return nil })
	}
	return s.withStore(ctx, func(st *core.LibraryStore) error {
		item, ok := findItem(st, id)
		if !ok {
			return fmt.Errorf("找不到条目: %s", itemID)
		}
		absPath := itemAbsPath(st, item)
		if absPath == "" {
			return errors.New("该条目没有本地文件，无法监听文档变化")
		}
		if s.sys.WatchDocument == nil {
			return errors.New("文档监听尚未接线")
		}
		s.sys.WatchDocument(item.ID, absPath)
		return nil
	})
}
func (s *Service) SetThumbPriority(ctx context.Context, req SetThumbPriorityRequest) error {
	return s.withStore(ctx, func(st *core.LibraryStore) error { st.SetThumbPriority(req.ItemIDs); return nil })
}

const maxClipboardImageBytes, maxBookmarkImportBytes = 64 << 20, 12 << 20

var (
	pngMagicHeader = []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}
	reHTMLAnchor   = regexp.MustCompile(`(?is)<a\b([^>]*)>(.*?)</a>`)
	reHTMLAttr     = regexp.MustCompile(`(?i)\b(href|tags)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)
	reHTMLTag      = regexp.MustCompile(`<[^>]+>`)
	reHTMLFolder   = regexp.MustCompile(`(?is)<h3\b[^>]*>(.*?)</h3>`)
	reHTMLDLClose  = regexp.MustCompile(`(?i)</dl>`)
	reHTMLDD       = regexp.MustCompile(`(?is)^\s*<dd\b[^>]*>([^<]*)`)
	reMarkdownLink = regexp.MustCompile(`\[([^\]]+)\]\((https?://[^\s)]+)\)`)
)

func WriteAssetToClipboard(path string, kind model.AssetKind) error {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return errors.New("资产路径为空")
	}
	cleanPath, err := filepath.Abs(trimmed)
	if err != nil {
		return fmt.Errorf("解析资产路径失败: %w", err)
	}
	info, err := os.Stat(cleanPath)
	if err != nil {
		return fmt.Errorf("读取资产文件失败: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("资产路径不是普通文件: %s", cleanPath)
	}
	slashPath := filepath.ToSlash(cleanPath)
	when(!strings.HasPrefix(slashPath, "/"), func() { slashPath = "/" + slashPath })
	fileURL := (&url.URL{Scheme: "file", Path: slashPath}).String()
	reps := []transfer.Representation{transfer.Bytes(transfer.FileList, []byte(fileURL)), transfer.Bytes(transfer.URIList, []byte(fileURL))}
	if isClipboardImageAsset(cleanPath, kind) && info.Size() > 0 && info.Size() <= maxClipboardImageBytes {
		if pngData, err := readImageAsPNG(cleanPath); err == nil && len(pngData) > 0 {
			reps = append(reps, transfer.Bytes(transfer.PNG, pngData))
		}
	}
	return mygo.Clipboard.Write(transfer.New(transfer.NewItem(reps...)))
}
func isClipboardImageAsset(path string, kind model.AssetKind) bool {
	return kind == model.AssetKindImage || slices.Contains([]string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".heic", ".heif", ".bmp", ".tif", ".tiff"}, strings.ToLower(filepath.Ext(path)))
}
func readImageAsPNG(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if bytes.HasPrefix(raw, pngMagicHeader) {
		return raw, nil
	}
	if img, _, err := image.Decode(bytes.NewReader(raw)); err == nil {
		var out bytes.Buffer
		if png.Encode(&out, img) == nil {
			return out.Bytes(), nil
		}
	}
	if runtime.GOOS != "darwin" {
		return nil, image.ErrFormat
	}
	tmp, err := os.CreateTemp("", "assetry-clip-*.png")
	if err != nil {
		return nil, err
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(tmpPath)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "sips", "-s", "format", "png", path, "--out", tmpPath).Run(); err != nil {
		return nil, err
	}
	converted, err := os.ReadFile(tmpPath)
	if err != nil {
		return nil, err
	}
	if !bytes.HasPrefix(converted, pngMagicHeader) {
		return nil, errors.New("sips 输出非有效 PNG")
	}
	return converted, nil
}

type parsedBookmark struct {
	URL, Title, Note string
	Tags             []string
}

func (s *Service) OpenExternalURL(ctx context.Context, rawURL string) error {
	clean, err := sanitizeHTTPURL(rawURL)
	if err != nil {
		return err
	}
	return s.callHookNotify(ctx, "", errOpenHandlerMissing.Error(), s.sys.OpenHandler != nil, func() error { return s.sys.OpenHandler("external", clean) })
}
func (s *Service) PickAndImportBookmarks(ctx context.Context, req ImportBookmarksRequest) (ImportBookmarksResultDTO, error) {
	if s.sys.PickFileHandler == nil {
		return ImportBookmarksResultDTO{}, errors.New("未配置文件选择器")
	}
	picked, err := s.sys.PickFileHandler("选择要导入的书签或收藏夹文件（HTML / JSON / TXT）")
	if err != nil || strings.TrimSpace(picked) == "" {
		return ImportBookmarksResultDTO{Canceled: err == nil}, err
	}
	info, err := os.Stat(picked)
	if err != nil {
		return ImportBookmarksResultDTO{}, fmt.Errorf("读取文件信息失败: %w", err)
	}
	if info.Size() > maxBookmarkImportBytes {
		return ImportBookmarksResultDTO{}, fmt.Errorf("文件过大（超过 12 MB），请拆分后再导入")
	}
	raw, err := os.ReadFile(picked)
	if err != nil {
		return ImportBookmarksResultDTO{}, fmt.Errorf("读取书签文件失败: %w", err)
	}
	res, err := s.ImportBookmarksContent(ctx, ImportBookmarksContentRequest{Content: string(raw), FormatHint: strings.TrimPrefix(strings.ToLower(filepath.Ext(picked)), "."), PlatformID: req.PlatformID, ExtraTags: req.ExtraTags})
	res.Source = filepath.Base(picked)
	return res, err
}
func (s *Service) ImportBookmarksContent(ctx context.Context, req ImportBookmarksContentRequest) (ImportBookmarksResultDTO, error) {
	if len(req.Content) > maxBookmarkImportBytes {
		return ImportBookmarksResultDTO{}, errors.New("导入内容超过 12 MB 上限")
	}
	entries := parseBookmarksAny(req.Content, req.FormatHint)
	if len(entries) == 0 {
		return ImportBookmarksResultDTO{Message: "未解析到有效的 http/https 收藏链接"}, nil
	}
	targetPlatform, extraTags := strings.ToLower(strings.TrimSpace(req.PlatformID)), normalizeTags(req.ExtraTags)
	return callStore(s, ctx, func(st *core.LibraryStore) (ImportBookmarksResultDTO, error) {
		existingURLs := make(map[string]bool)
		for _, it := range st.FilterItemsView(model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterAll}}) {
			if u := normalizeURLKey(it.SourceURL); u != "" {
				existingURLs[u] = true
			}
		}
		res := ImportBookmarksResultDTO{Total: len(entries)}
		for _, entry := range entries {
			cleanURL, err := sanitizeHTTPURL(entry.URL)
			if err != nil {
				res.Failed++
				continue
			}
			matched, urlKey := model.PlatformForURL(cleanURL), normalizeURLKey(cleanURL)
			if (targetPlatform != "" && matched != targetPlatform) || (targetPlatform == "" && matched == "") || existingURLs[urlKey] {
				res.Skipped++
				continue
			}
			saved, ingErr := st.IngestExternalClip(model.ExternalClipInput{Kind: "link", URL: cleanURL, SourceURL: cleanURL, Title: cmp.Or(strings.TrimSpace(entry.Title), cleanURL), Note: strings.TrimSpace(entry.Note)})
			if ingErr != nil {
				res.Failed++
				continue
			}
			existingURLs[urlKey] = true
			res.Imported++
			for _, tag := range normalizeTags(append(append([]string{matched}, entry.Tags...), extraTags...)) {
				_, _ = st.AddTagToItems([]string{saved.ID}, tag)
			}
		}
		when(res.Imported > 0, func() { s.invalidateBootstrapCache(); s.searchCache = nil; s.notifyChanged("bookmarks:import") })
		res.Message = fmt.Sprintf("共识别 %d 条链接：新增 %d 条，跳过 %d 条（非目标平台或已存在），失败 %d 条", res.Total, res.Imported, res.Skipped, res.Failed)
		return res, nil
	})
}
func sanitizeHTTPURL(raw string) (string, error) {
	t := strings.TrimSpace(raw)
	if t == "" {
		return "", errors.New("链接不能为空")
	}
	u, ok := model.ParseHTTPURL(t)
	if !ok {
		return "", fmt.Errorf("仅支持有效的 http/https 链接: %q", raw)
	}
	return u.String(), nil
}
func normalizeURLKey(raw string) string {
	t := strings.TrimSpace(raw)
	if t == "" {
		return ""
	}
	u, err := url.Parse(t)
	if err != nil {
		return strings.ToLower(t)
	}
	u.Fragment, u.Scheme, u.Host = "", strings.ToLower(u.Scheme), cmp.Or(model.NormalizePlatformHost(u.Host), strings.ToLower(strings.TrimPrefix(u.Host, "www.")))
	return strings.TrimRight(u.String(), "/")
}
func parseBookmarksAny(content, hint string) []parsedBookmark {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return nil
	}
	h := strings.ToLower(strings.TrimSpace(hint))
	if h == "json" || strings.HasPrefix(trimmed, "[") || strings.HasPrefix(trimmed, "{") {
		if list := parseBookmarksJSON(trimmed); len(list) > 0 {
			return list
		}
	}
	if h == "html" || h == "htm" || strings.Contains(strings.ToLower(trimmed), "<a ") || strings.Contains(strings.ToLower(trimmed), "netscape-bookmark") {
		if list := parseBookmarksHTML(trimmed); len(list) > 0 {
			return list
		}
	}
	return parseBookmarksLines(trimmed)
}
func parseBookmarksJSON(raw string) []parsedBookmark {
	type jsonEntry struct {
		URL, Href, SourceURL, Title, Name, Note, Text string
		Tags                                          []string
	}
	var arr []jsonEntry
	if json.Unmarshal([]byte(raw), &arr) != nil {
		var w struct{ Items, Bookmarks []jsonEntry }
		if json.Unmarshal([]byte(raw), &w) != nil {
			return nil
		}
		arr = append(w.Items, w.Bookmarks...)
	}
	out := make([]parsedBookmark, 0, len(arr))
	for _, it := range arr {
		if u := cmp.Or(strings.TrimSpace(it.URL), strings.TrimSpace(it.Href), strings.TrimSpace(it.SourceURL)); u != "" {
			out = append(out, parsedBookmark{URL: u, Title: cmp.Or(strings.TrimSpace(it.Title), strings.TrimSpace(it.Name)), Note: cmp.Or(strings.TrimSpace(it.Note), strings.TrimSpace(it.Text)), Tags: it.Tags})
		}
	}
	return out
}
func parseBookmarksHTML(raw string) []parsedBookmark {
	type token struct {
		pos, end     int
		kind, a1, a2 string
	}
	var tokens []token
	cleanText := func(s string) string {
		return strings.TrimSpace(html.UnescapeString(reHTMLTag.ReplaceAllString(s, "")))
	}
	for _, idx := range reHTMLFolder.FindAllStringSubmatchIndex(raw, -1) {
		tokens = append(tokens, token{pos: idx[0], end: idx[1], kind: "folder", a1: cleanText(raw[idx[2]:idx[3]])})
	}
	for _, idx := range reHTMLDLClose.FindAllStringIndex(raw, -1) {
		tokens = append(tokens, token{pos: idx[0], end: idx[1], kind: "close"})
	}
	for _, idx := range reHTMLAnchor.FindAllStringSubmatchIndex(raw, -1) {
		tokens = append(tokens, token{pos: idx[0], end: idx[1], kind: "link", a1: raw[idx[2]:idx[3]], a2: cleanText(raw[idx[4]:idx[5]])})
	}
	slices.SortStableFunc(tokens, func(a, b token) int { return cmp.Compare(a.pos, b.pos) })
	var folderStack []string
	var out []parsedBookmark
	ignore := map[string]bool{"书签栏": true, "bookmarks bar": true, "bookmarks": true, "其他书签": true, "other bookmarks": true, "收藏夹栏": true, "favorites bar": true}
	for _, tok := range tokens {
		switch tok.kind {
		case "folder":
			when(tok.a1 != "", func() { folderStack = append(folderStack, tok.a1) })
		case "close":
			when(len(folderStack) > 0, func() { folderStack = folderStack[:len(folderStack)-1] })
		case "link":
			var href string
			var tags []string
			for _, m := range reHTMLAttr.FindAllStringSubmatch(tok.a1, -1) {
				val := html.UnescapeString(cmp.Or(m[2], m[3], m[4]))
				if strings.EqualFold(m[1], "href") {
					href = strings.TrimSpace(val)
				} else if val != "" {
					tags = append(tags, strings.FieldsFunc(val, func(r rune) bool { return r == ',' || r == ';' })...)
				}
			}
			if !strings.HasPrefix(strings.ToLower(href), "http://") && !strings.HasPrefix(strings.ToLower(href), "https://") {
				continue
			}
			for _, f := range folderStack {
				when(!ignore[strings.ToLower(f)], func() { tags = append(tags, f) })
			}
			var note string
			if dm := reHTMLDD.FindStringSubmatch(raw[tok.end:min(len(raw), tok.end+600)]); len(dm) > 1 {
				note = strings.TrimSpace(html.UnescapeString(dm[1]))
			}
			out = append(out, parsedBookmark{URL: href, Title: tok.a2, Note: note, Tags: tags})
		}
	}
	return out
}
func parseBookmarksLines(raw string) []parsedBookmark {
	var out []parsedBookmark
	for _, line := range strings.Split(raw, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if m := reMarkdownLink.FindStringSubmatch(t); len(m) == 3 {
			out = append(out, parsedBookmark{URL: m[2], Title: strings.TrimSpace(m[1])})
		} else if strings.HasPrefix(t, "http://") || strings.HasPrefix(t, "https://") {
			u := strings.Fields(t)[0]
			out = append(out, parsedBookmark{URL: u, Title: strings.TrimSpace(strings.TrimPrefix(t, u))})
		}
	}
	return out
}
