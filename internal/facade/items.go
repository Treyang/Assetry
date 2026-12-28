package facade

import (
	"assetry/internal/core"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func findItemView(st *core.LibraryStore, idOrUID string) (model.AssetItem, bool) {
	key := strings.TrimSpace(idOrUID)
	if key == "" {
		return model.AssetItem{}, false
	}
	if item, ok := st.ItemViewByID(key); ok {
		return item, true
	}
	return st.ItemViewByUID(key)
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
		if s.detailCacheRev != rev {
			s.detailCacheRev = rev
			if s.detailCache != nil {
				clear(s.detailCache)
			}
		}
		if s.detailCache == nil {
			s.detailCache = make(map[string]ItemDetailDTO, 16)
		} else if len(s.detailCache) >= maxDetailCacheEntries {
			clear(s.detailCache)
		}
		s.detailCache[key] = detail
		return detail, nil
	})
}
func (s *Service) buildDetail(st *core.LibraryStore, item model.AssetItem) (ItemDetailDTO, error) {
	detail := ItemDetailDTO{ItemSummaryDTO: s.buildSummary(st, item), Note: item.Note, LocalFilePath: itemAbsPath(st, item), RelativePath: item.RelativePath, OCRText: item.OCR.ExtractedText(), AISummary: item.AISummary, PostText: item.ExternalPostText, PostAuthor: nonEmpty(strings.TrimSpace(item.ExternalAuthorName), strings.TrimSpace(item.ExternalAuthorHandle)), SourceLinks: []RelationLinkDTO{}, DerivedLinks: []RelationLinkDTO{}, CanEditText: canEditText(st, item)}
	if m, ok := st.MountForItem(item); ok {
		detail.MountName = m.DisplayName
	}
	needOCR := item.OCR.Kind == model.OCRStatusReady && detail.OCRText == ""
	if strings.TrimSpace(item.UID) != "" || needOCR {
		ocrText, sources, derived, err := st.LoadItemDetailExtras(item.ID, item.UID, needOCR)
		if err != nil {
			return ItemDetailDTO{}, err
		}
		if needOCR && ocrText != "" {
			detail.OCRText = ocrText
		}
		if len(sources) > 0 {
			detail.SourceLinks = relationLinks(st, sources, func(rel model.ItemRelation) string { return rel.ToUID })
		}
		if len(derived) > 0 {
			detail.DerivedLinks = relationLinks(st, derived, func(rel model.ItemRelation) string { return rel.FromUID })
		}
	}
	group, ok := st.GroupForItem(item.ID)
	if !ok {
		group = model.ItemGroup{Key: item.ID, Cover: item, Members: []model.AssetItem{item}}
	}
	detail.Members = make([]ItemSummaryDTO, len(group.Members))
	var excerptIDs []string
	want := func(id string, k model.AssetKind, prev string) {
		if prev == "" && (k == model.AssetKindText || k == model.AssetKindCode) {
			excerptIDs = append(excerptIDs, id)
		}
	}
	want(item.ID, item.Kind, detail.PreviewText)
	for i, m := range group.Members {
		detail.Members[i] = s.buildSummary(st, m)
		want(m.ID, m.Kind, detail.Members[i].PreviewText)
	}
	if len(excerptIDs) > 0 {
		if excerpts := st.TextExcerpts(excerptIDs); len(excerpts) > 0 {
			if detail.PreviewText == "" && excerpts[item.ID] != "" {
				detail.PreviewText = truncatePreviewText(excerpts[item.ID], 600)
			}
			for i := range detail.Members {
				if detail.Members[i].PreviewText == "" && excerpts[detail.Members[i].ID] != "" {
					detail.Members[i].PreviewText = truncatePreviewText(excerpts[detail.Members[i].ID], 600)
				}
			}
		}
	}
	detail.Tags = groupTagsOrEmpty(group)
	return detail, nil
}
func relationLinks(st *core.LibraryStore, rels []model.ItemRelation, targetUID func(model.ItemRelation) string) []RelationLinkDTO {
	out := make([]RelationLinkDTO, len(rels))
	for i, rel := range rels {
		uid := targetUID(rel)
		out[i] = RelationLinkDTO{UID: uid, Kind: string(rel.Kind), Missing: true, Title: "已移入废纸篓或不可用"}
		if target, ok := st.ItemViewByUID(uid); ok {
			out[i].Missing, out[i].Title = false, model.DisplayTitleForGroup(model.ItemGroup{Cover: target, Members: []model.AssetItem{target}})
		}
	}
	return out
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
	return callStore(s, ctx, func(st *core.LibraryStore) (EditableTextDTO, error) {
		itemID, rawMtime, baseSize, baseSha := strings.TrimSpace(req.ItemID), strings.TrimSpace(req.Expected.MtimeNs), req.Expected.Size, req.Expected.Sha256
		if baseSha == "" && req.BaseSha256 != "" {
			baseSize, rawMtime, baseSha = req.BaseSize, strings.TrimSpace(req.BaseMtimeNs), req.BaseSha256
		}
		var mtimeNs int64
		if rawMtime != "" {
			var err error
			if mtimeNs, err = strconv.ParseInt(rawMtime, 10, 64); err != nil {
				return EditableTextDTO{}, fmt.Errorf("文本保存基线时间戳格式无效（%q）: %w", rawMtime, err)
			}
		}
		_, snap, err := st.SaveEditableTextItem(itemID, req.Content, libfs.TextFileSnapshot{Size: baseSize, MtimeNs: mtimeNs, Sha256: baseSha})
		if err != nil {
			if errors.Is(err, libfs.ErrExternalConflict) {
				return EditableTextDTO{}, fmt.Errorf("conflict: %w", err)
			}
			return EditableTextDTO{}, err
		}
		if s.sys.TextFileSaved != nil {
			if stored, ok := st.ItemByID(itemID); ok {
				if absPath := itemAbsPath(st, stored); absPath != "" {
					s.sys.TextFileSaved(itemID, absPath, snap.MtimeNs)
				}
			}
		}
		s.notifyChanged("text:save")
		return editableTextDTO(itemID, snap), nil
	})
}
func editableTextDTO(itemID string, snap libfs.TextFileSnapshot) EditableTextDTO {
	return EditableTextDTO{ItemID: itemID, Content: snap.Content, Size: snap.Size, MtimeNs: strconv.FormatInt(snap.MtimeNs, 10), Sha256: snap.Sha256}
}
func (s *Service) CreateNote(ctx context.Context, req CreateNoteRequest) (ItemDetailDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (ItemDetailDTO, error) {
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
				if strings.TrimSpace(next) != "" {
					if !strings.HasSuffix(next, "\n") {
						next += "\n"
					}
					next += "\n"
				}
				if t := strings.TrimSpace(req.Title); t != "" {
					next += "## " + t + "\n\n"
				}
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
		stored, ok := st.ItemByID(item.ID)
		if !ok {
			return ItemDetailDTO{}, fmt.Errorf("笔记已创建，但条目索引未能刷新: %s", item.ID)
		}
		s.notifyChanged("create")
		s.triggerEmbeddingsNow()
		return s.buildDetail(st, stored)
	})
}
func (s *Service) UpdateItemMeta(ctx context.Context, req UpdateItemMetaRequest) (ItemDetailDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (ItemDetailDTO, error) {
		id := strings.TrimSpace(req.ItemID)
		if _, ok := findItem(st, id); !ok {
			return ItemDetailDTO{}, fmt.Errorf("找不到条目: %s", req.ItemID)
		}
		if req.Title != nil {
			st.UpdateGroupTitle(id, *req.Title)
		}
		if req.Note != nil {
			st.UpdateGroupNote(id, *req.Note)
		}
		stored, ok := findItem(st, id)
		if !ok {
			return ItemDetailDTO{}, fmt.Errorf("条目索引刷新失败: %s", id)
		}
		s.notifyChanged("meta")
		return s.buildDetail(st, stored)
	})
}
func (s *Service) AddTag(ctx context.Context, req BatchTagRequest) (BatchResultDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (BatchResultDTO, error) {
		n, err := st.AddTagToItems(req.ItemIDs, req.Tag)
		if err == nil {
			s.notifyChanged("tag")
		}
		return BatchResultDTO{Affected: n, Updated: n}, err
	})
}
func (s *Service) RemoveTag(ctx context.Context, req RemoveTagRequest) (BatchResultDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (BatchResultDTO, error) {
		id := strings.TrimSpace(req.ItemID)
		if _, ok := findItem(st, id); !ok {
			return BatchResultDTO{}, fmt.Errorf("找不到条目: %s", req.ItemID)
		}
		st.RemoveTagFromGroup(id, req.Tag)
		n := len(st.GroupMemberIDs(id))
		s.notifyChanged("tag")
		return BatchResultDTO{Affected: n, Updated: n}, nil
	})
}
func (s *Service) SetTier(ctx context.Context, req SetTierRequest) (BatchResultDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (BatchResultDTO, error) {
		tier := model.AssetTier(strings.TrimSpace(req.Tier))
		if tier != model.AssetTierAsset && tier != model.AssetTierSource {
			return BatchResultDTO{}, fmt.Errorf("无效的条目归属: %q（只允许 asset / source）", req.Tier)
		}
		if err := st.SetItemsAssetTierWithLock(req.ItemIDs, tier, !req.Unlock); err != nil {
			return BatchResultDTO{}, err
		}
		s.notifyChanged("tier")
		return BatchResultDTO{Affected: len(req.ItemIDs), Updated: len(req.ItemIDs)}, nil
	})
}
func (s *Service) MoveToMount(ctx context.Context, req MoveToMountRequest) (BatchResultDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (BatchResultDTO, error) {
		n, err := st.MoveItemsToMount(req.ItemIDs, strings.TrimSpace(req.TargetMountUID))
		if err == nil {
			s.notifyChanged("move")
		}
		return BatchResultDTO{Affected: n, Updated: n}, err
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
	if len(members) == 0 && pending.ItemID != "" {
		members = []string{pending.ItemID}
	}
	pendingSet, reqSet := make(map[string]bool, len(members)), make(map[string]bool, len(reqIDs))
	for _, id := range members {
		if id != "" {
			pendingSet[id] = true
		}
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
				if mid != "" {
					reqSet[mid] = true
				}
			}
		}
	}
	return maps.Equal(reqSet, pendingSet)
}
func (s *Service) OpenItem(ctx context.Context, req OpenItemRequest) error {
	action := nonEmpty(strings.ToLower(strings.TrimSpace(req.Action)), "default")
	switch action {
	case "default", "reveal", "external", "quicklook", "source":
	default:
		return fmt.Errorf("无效的打开方式: %q", req.Action)
	}
	return s.withStore(ctx, func(st *core.LibraryStore) error {
		item, ok := findItem(st, req.ItemID)
		if !ok {
			return fmt.Errorf("找不到条目: %s", req.ItemID)
		}
		if action == "source" {
			// 收藏帖子双击：优先在系统浏览器打开原帖链接，即使帖子绑定了本地图片/视频
			if raw := collectionPostSourceURL(st, item); raw != "" {
				if s.sys.OpenHandler == nil {
					return errOpenHandlerMissing
				}
				return s.sys.OpenHandler("external", raw)
			}
			action = "default" // 没有原帖链接（如纯本地笔记）时回退默认打开 / 快速预览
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
			err := s.sys.OpenHandler(action, target)
			if err == nil {
				return nil
			}
			if qlErr := s.sys.OpenHandler("quicklook", target); qlErr == nil {
				return nil
			} else {
				return fmt.Errorf("%w（快速预览回退失败: %v）", err, qlErr)
			}
		default:
			return s.sys.OpenHandler(action, target)
		}
	})
}

// collectionPostSourceURL 返回条目所属收藏帖子的原帖链接（仅接受合法 http/https）。
// 条目自身没有链接时，回退到同组其他成员（帖子绑定的图片/视频与帖子共享原帖链接）。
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

func (s *Service) CopyRef(ctx context.Context, req CopyRefRequest) (CopyRefResponse, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (CopyRefResponse, error) {
		kind := nonEmpty(strings.ToLower(strings.TrimSpace(req.Kind)), "path")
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
			text = nonEmpty(strings.TrimSpace(item.SourceURL), strings.TrimSpace(item.ExternalPostText), strings.TrimSpace(item.Note), strings.TrimSpace(item.Title))
			if text == "" {
				return CopyRefResponse{}, errors.New("该条目没有可复制的资产文件或文本内容")
			}
		case "path":
			if text = nonEmpty(absPath, strings.TrimSpace(item.SourceURL)); text == "" {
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
	title := strings.TrimSpace(item.Title)
	if title == "" && absPath != "" {
		title = filepath.Base(absPath)
	}
	escaped := nonEmpty(strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(title)), "未命名")
	escaped = strings.NewReplacer("\\", "\\\\", "[", "\\[", "]", "\\]").Replace(escaped)
	if absPath != "" {
		cleaned := filepath.Clean(strings.TrimSpace(absPath))
		if abs, err := filepath.Abs(cleaned); err == nil {
			cleaned = abs
		}
		slash := filepath.ToSlash(cleaned)
		if !strings.HasPrefix(slash, "/") {
			slash = "/" + slash
		}
		prefix := "["
		if item.Kind == model.AssetKindImage {
			prefix = "!["
		}
		return prefix + escaped + "](" + strings.NewReplacer("(", "%28", ")", "%29").Replace((&url.URL{Scheme: "file", Path: slash}).String()) + ")"
	}
	if rawURL := strings.TrimSpace(item.SourceURL); rawURL != "" {
		return "[" + escaped + "](" + strings.NewReplacer("(", "%28", ")", "%29").Replace(rawURL) + ")"
	}
	return escaped
}
func (s *Service) SaveTextFileCopy(ctx context.Context, req SaveTextRequest) (EditableTextDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (EditableTextDTO, error) {
		created, snap, err := st.SaveEditableTextItemAsCopy(strings.TrimSpace(req.ItemID), req.Content)
		if err == nil {
			s.notifyChanged("text:copy")
		}
		return editableTextDTO(created.ID, snap), err
	})
}
func (s *Service) RenameItem(ctx context.Context, req RenameItemRequest) (ItemDetailDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (ItemDetailDTO, error) {
		updated, err := st.RenameMountItem(strings.TrimSpace(req.ItemID), strings.TrimSpace(req.NewName))
		if err != nil {
			return ItemDetailDTO{}, err
		}
		s.notifyChanged("rename")
		return s.buildDetail(st, updated)
	})
}
func (s *Service) RetryOCR(ctx context.Context, itemID string) error {
	return s.withStore(ctx, func(st *core.LibraryStore) error {
		if err := st.RetryOCR(strings.TrimSpace(itemID)); err != nil {
			return err
		}
		if s.bg.TriggerOCR != nil {
			s.bg.TriggerOCR()
		}
		s.notifyChanged("ocr:retry")
		return nil
	})
}
func (s *Service) RelinkMissingFile(ctx context.Context, itemID string) (ItemDetailDTO, error) {
	picked, err := s.sys.PickFileHandler("选择要重新关联的原文件")
	if err != nil || strings.TrimSpace(picked) == "" {
		return ItemDetailDTO{}, err
	}
	return callStore(s, ctx, func(st *core.LibraryStore) (ItemDetailDTO, error) {
		id := strings.TrimSpace(itemID)
		if !st.RelinkMissingFile(id, picked) {
			return ItemDetailDTO{}, errors.New("重连原文件失败，请检查所选文件是否有效且未被同目录其他条目占用")
		}
		stored, ok := st.ItemByID(id)
		if !ok {
			return ItemDetailDTO{}, fmt.Errorf("找不到条目: %s", id)
		}
		s.notifyChanged("relink")
		return s.buildDetail(st, stored)
	})
}
func (s *Service) SaveCollectionToAsset(ctx context.Context, req SaveCollectionRequest) (BatchResultDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (BatchResultDTO, error) {
		res, err := st.SaveCollectionGroupToAsset(strings.TrimSpace(req.ItemID), strings.TrimSpace(req.TargetMountUID))
		if err != nil {
			return BatchResultDTO{}, err
		}
		n := len(res.CreatedItems)
		s.notifyChanged("collection:save")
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
	return s.exportDialog(ctx, "导出 assetry 元数据 JSON", "assetry-metadata.json", func(st *core.LibraryStore, dest string) (ExportResultDTO, error) {
		r, err := st.ExportLibraryMetadataJSON(dest)
		return ExportResultDTO{OutputPath: r.OutputPath, ItemCount: r.ItemCount, BytesWritten: r.BytesWritten}, err
	})
}
func (s *Service) WatchDocument(ctx context.Context, itemID string) error {
	if id := strings.TrimSpace(itemID); id == "" {
		return s.dispatchMain(ctx, func() error {
			if s.sys.WatchDocument != nil {
				s.sys.WatchDocument("", "")
			}
			return nil
		})
	} else {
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
}
func (s *Service) SetThumbPriority(ctx context.Context, req SetThumbPriorityRequest) error {
	return s.withStore(ctx, func(st *core.LibraryStore) error { st.SetThumbPriority(req.ItemIDs); return nil })
}
