package facade

import (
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

	"assetry/internal/core"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
)

func (s *Service) GetItem(ctx context.Context, idOrUID string) (ItemDetailDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (ItemDetailDTO, error) {
		item, ok := findItem(st, idOrUID)
		if !ok {
			return ItemDetailDTO{}, fmt.Errorf("找不到条目: %s", idOrUID)
		}
		return s.buildDetail(st, item)
	})
}

func (s *Service) buildDetail(st *core.LibraryStore, item model.AssetItem) (ItemDetailDTO, error) {
	detail := ItemDetailDTO{
		ItemSummaryDTO: s.buildSummary(st, item),
		Note:           item.Note, LocalFilePath: itemAbsPath(st, item), RelativePath: item.RelativePath,
		OCRText: item.OCR.ExtractedText(), AISummary: item.AISummary, PostText: item.ExternalPostText,
		PostAuthor:   strings.TrimSpace(item.ExternalAuthorName),
		SourceLinks:  []RelationLinkDTO{},
		DerivedLinks: []RelationLinkDTO{},
		CanEditText:  canEditText(st, item),
	}
	if detail.PostAuthor == "" {
		detail.PostAuthor = strings.TrimSpace(item.ExternalAuthorHandle)
	}
	if m, ok := st.MountForItem(item); ok {
		detail.MountName = m.DisplayName
	}
	if strings.TrimSpace(item.UID) != "" {
		sources, derived, err := st.RelationsForUID(item.UID)
		if err != nil {
			return ItemDetailDTO{}, err
		}
		detail.SourceLinks = relationLinks(st, sources, func(rel model.ItemRelation) string { return rel.ToUID })
		detail.DerivedLinks = relationLinks(st, derived, func(rel model.ItemRelation) string { return rel.FromUID })
	}
	group, ok := st.GroupForItem(item.ID)
	if !ok {
		group = model.ItemGroup{Key: item.ID, Cover: item, Members: []model.AssetItem{item}}
	}
	detail.Members = make([]ItemSummaryDTO, len(group.Members))
	var excerptIDs []string
	if detail.PreviewText == "" && (item.Kind == model.AssetKindText || item.Kind == model.AssetKindCode) {
		excerptIDs = append(excerptIDs, item.ID)
	}
	for i, m := range group.Members {
		detail.Members[i] = s.buildSummary(st, m)
		if detail.Members[i].PreviewText == "" && (m.Kind == model.AssetKindText || m.Kind == model.AssetKindCode) {
			excerptIDs = append(excerptIDs, m.ID)
		}
	}
	if len(excerptIDs) > 0 {
		if excerpts := st.TextExcerpts(excerptIDs); len(excerpts) > 0 {
			if detail.PreviewText == "" {
				if ex := excerpts[item.ID]; ex != "" {
					detail.PreviewText = truncatePreviewText(ex, 600)
				}
			}
			for i := range detail.Members {
				if detail.Members[i].PreviewText == "" {
					if ex := excerpts[detail.Members[i].ID]; ex != "" {
						detail.Members[i].PreviewText = truncatePreviewText(ex, 600)
					}
				}
			}
		}
	}
	detail.Tags = groupTagsOrEmpty(group)
	return detail, nil
}

// relationLinks 把血缘行转为链接 DTO；目标条目已删除/不可用时标 Missing 并给出固定提示标题。
func relationLinks(st *core.LibraryStore, rels []model.ItemRelation, targetUID func(model.ItemRelation) string) []RelationLinkDTO {
	out := make([]RelationLinkDTO, 0, len(rels))
	for _, rel := range rels {
		uid := targetUID(rel)
		link := RelationLinkDTO{UID: uid, Kind: string(rel.Kind)}
		if target, ok := st.ItemByUID(uid); ok {
			link.Title = model.DisplayTitleForGroup(model.ItemGroup{Cover: target, Members: []model.AssetItem{target}})
		} else {
			link.Missing = true
			link.Title = "已移入废纸篓或不可用"
		}
		out = append(out, link)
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

// ReadTextFile 读取条目文本文件的编辑基线。
func (s *Service) ReadTextFile(ctx context.Context, itemID string) (EditableTextDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (EditableTextDTO, error) {
		id := strings.TrimSpace(itemID)
		snap, err := st.ReadEditableTextItem(id)
		if err != nil {
			return EditableTextDTO{}, err
		}
		return editableTextDTO(id, snap), nil
	})
}

// SaveTextFile 原子保存正文并复验三元组基线。
func (s *Service) SaveTextFile(ctx context.Context, req SaveTextRequest) (EditableTextDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (EditableTextDTO, error) {
		itemID := strings.TrimSpace(req.ItemID)
		rawMtime, baseSize, baseSha := strings.TrimSpace(req.Expected.MtimeNs), req.Expected.Size, req.Expected.Sha256
		if baseSha == "" && req.BaseSha256 != "" {
			baseSize, rawMtime, baseSha = req.BaseSize, strings.TrimSpace(req.BaseMtimeNs), req.BaseSha256
		}
		var mtimeNs int64
		if rawMtime != "" {
			parsed, err := strconv.ParseInt(rawMtime, 10, 64)
			if err != nil {
				return EditableTextDTO{}, fmt.Errorf("文本保存基线时间戳格式无效（%q）: %w", rawMtime, err)
			}
			mtimeNs = parsed
		}
		_, snap, err := st.SaveEditableTextItem(itemID, req.Content, libfs.TextFileSnapshot{Size: baseSize, MtimeNs: mtimeNs, Sha256: baseSha})
		if err != nil {
			if errors.Is(err, libfs.ErrExternalConflict) {
				return EditableTextDTO{}, fmt.Errorf("conflict: %w", err)
			}
			return EditableTextDTO{}, err
		}
		// 保存成功后通知文档监听登记自写基线，500ms 内同 mtime 事件按回声忽略。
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
	return EditableTextDTO{
		ItemID: itemID, Content: snap.Content, Size: snap.Size,
		MtimeNs: strconv.FormatInt(snap.MtimeNs, 10), Sha256: snap.Sha256,
	}
}

// CreateNote 新建笔记：挂载内 Markdown / 当天日记 / 独立收藏夹笔记。
func (s *Service) CreateNote(ctx context.Context, req CreateNoteRequest) (ItemDetailDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (ItemDetailDTO, error) {
		mountUID := strings.TrimSpace(req.MountUID)
		tags := normalizeTags(req.Tags)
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
			if err != nil {
				return ItemDetailDTO{}, err
			}
			if drafted := strings.TrimSpace(req.Body); drafted != "" {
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
				if _, _, sErr := st.SaveEditableTextItem(item.ID, next+drafted+"\n", snap); sErr != nil {
					return ItemDetailDTO{}, fmt.Errorf("写入今日日记失败: %w", sErr)
				}
			}
		case mountUID != "":
			item, err = st.CreateMountMarkdown(mountUID, "", req.Title, req.Body, nil)
			if err != nil {
				return ItemDetailDTO{}, err
			}
		default:
			item, err = st.CreateCollectionNote(req.Title, req.Body, "", tags)
			if err != nil {
				return ItemDetailDTO{}, err
			}
			tags = nil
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

// UpdateItemMeta 更新标题与备注（整组同步）。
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
		if err != nil {
			return BatchResultDTO{}, err
		}
		s.notifyChanged("tag")
		return BatchResultDTO{Affected: n, Updated: n}, nil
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
		n := len(req.ItemIDs)
		s.notifyChanged("tier")
		return BatchResultDTO{Affected: n, Updated: n}, nil
	})
}

func (s *Service) MoveToMount(ctx context.Context, req MoveToMountRequest) (BatchResultDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (BatchResultDTO, error) {
		n, err := st.MoveItemsToMount(req.ItemIDs, strings.TrimSpace(req.TargetMountUID))
		if err != nil {
			return BatchResultDTO{}, err
		}
		s.notifyChanged("move")
		return BatchResultDTO{Affected: n, Updated: n}, nil
	})
}

// DeleteItems 删除条目组；命中原文件须经两阶段精确核对确认。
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
			pc := pendingMemberCount(pending)
			if st.ConfirmPendingInPlaceDelete() == core.DeletePerformed {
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
			pending := st.PendingInPlaceDelete
			if pending == nil {
				return DeleteResultDTO{Outcome: "failed", Message: "删除未执行：待确认信息缺失，请重试"}, nil
			}
			return DeleteResultDTO{
				Outcome: "needs_confirm", PendingTitle: pending.Title, PendingCount: pendingMemberCount(pending),
				Message: fmt.Sprintf("所选条目含库内原文件「%s」，确认后会移入系统废纸篓（可撤回）", pending.Title),
				CanUndo: st.HasUndoableDelete(),
			}, nil
		default:
			return DeleteResultDTO{Outcome: "failed", Message: "删除未执行：只读保护、文件夹离线或索引写入失败，现场已保留"}, nil
		}
	})
}

func (s *Service) UndoDelete(ctx context.Context) (UndoResultDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (UndoResultDTO, error) {
		restored := st.UndoLastDelete()
		canUndo := st.HasUndoableDelete()
		if restored == nil {
			return UndoResultDTO{Restored: false, CanUndo: canUndo, Message: "没有可撤回的删除"}, nil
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
	pendingSet := make(map[string]bool, len(members))
	for _, id := range members {
		if id != "" {
			pendingSet[id] = true
		}
	}
	if len(pendingSet) == 0 {
		return false
	}
	reqSet := make(map[string]bool, len(reqIDs))
	for _, id := range reqIDs {
		if strings.TrimSpace(id) == "" {
			continue
		}
		expanded := st.GroupMemberIDs(id)
		if len(expanded) == 0 {
			reqSet[id] = true
			continue
		}
		for _, mid := range expanded {
			if mid != "" {
				reqSet[mid] = true
			}
		}
	}
	return maps.Equal(reqSet, pendingSet)
}

func pendingMemberCount(pending *core.PendingInPlaceDelete) int {
	if pending == nil {
		return 0
	}
	if len(pending.MemberIDs) > 1 {
		return len(pending.MemberIDs)
	}
	return 1
}

func (s *Service) OpenItem(ctx context.Context, req OpenItemRequest) error {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		action = "default"
	}
	switch action {
	case "default", "reveal", "external", "quicklook":
	default:
		return fmt.Errorf("无效的打开方式: %q", req.Action)
	}
	return s.withStore(ctx, func(st *core.LibraryStore) error {
		item, ok := findItem(st, req.ItemID)
		if !ok {
			return fmt.Errorf("找不到条目: %s", req.ItemID)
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
		if target == "" {
			return errors.New("该条目没有可打开的文件或链接")
		}
		if isURL && (action == "reveal" || action == "quicklook") {
			return errors.New("链接条目无法在访达中显示或使用 Quick Look 预览")
		}
		if s.sys.OpenHandler == nil {
			return errOpenHandlerMissing
		}
		return s.sys.OpenHandler(action, target)
	})
}

func (s *Service) CopyRef(ctx context.Context, req CopyRefRequest) (CopyRefResponse, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (CopyRefResponse, error) {
		kind := strings.ToLower(strings.TrimSpace(req.Kind))
		if kind == "" {
			kind = "path"
		}
		item, ok := findItem(st, req.ItemID)
		if !ok {
			return CopyRefResponse{}, fmt.Errorf("找不到条目: %s", req.ItemID)
		}
		absPath := itemAbsPath(st, item)
		var text string
		switch kind {
		case "path":
			if text = absPath; text == "" {
				text = strings.TrimSpace(item.SourceURL)
			}
			if text == "" {
				return CopyRefResponse{}, errors.New("该条目没有可复制的文件路径或链接")
			}
		case "markdown":
			text = formatMarkdownRef(item, absPath)
		default:
			return CopyRefResponse{}, fmt.Errorf("无效的复制类型: %q（只允许 path / markdown）", req.Kind)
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
	escaped := escapeMarkdownLinkText(title)
	if absPath != "" {
		fileURL := fileURLForMarkdown(absPath)
		if item.Kind == model.AssetKindImage {
			return "![" + escaped + "](" + fileURL + ")"
		}
		return "[" + escaped + "](" + fileURL + ")"
	}
	if rawURL := strings.TrimSpace(item.SourceURL); rawURL != "" {
		safeURL := strings.ReplaceAll(strings.ReplaceAll(rawURL, "(", "%28"), ")", "%29")
		return "[" + escaped + "](" + safeURL + ")"
	}
	return escaped
}

func escapeMarkdownLinkText(title string) string {
	s := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(title, "\r", " "), "\n", " "))
	if s == "" {
		return "未命名"
	}
	return strings.NewReplacer("\\", "\\\\", "[", "\\[", "]", "\\]").Replace(s)
}

func fileURLForMarkdown(absPath string) string {
	cleaned := filepath.Clean(strings.TrimSpace(absPath))
	if abs, err := filepath.Abs(cleaned); err == nil {
		cleaned = abs
	}
	slash := filepath.ToSlash(cleaned)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	encoded := (&url.URL{Scheme: "file", Path: slash}).String()
	return strings.NewReplacer("(", "%28", ")", "%29").Replace(encoded)
}

func (s *Service) SaveTextFileCopy(ctx context.Context, req SaveTextRequest) (EditableTextDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (EditableTextDTO, error) {
		created, snap, err := st.SaveEditableTextItemAsCopy(strings.TrimSpace(req.ItemID), req.Content)
		if err != nil {
			return EditableTextDTO{}, err
		}
		s.notifyChanged("text:copy")
		return editableTextDTO(created.ID, snap), nil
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

func (s *Service) ExportCollectionsMarkdown(ctx context.Context) (ExportResultDTO, error) {
	dest, err := s.sys.SaveDialogHandler("导出收藏夹为 Markdown", "assetry-collections.md")
	if err != nil || strings.TrimSpace(dest) == "" {
		return ExportResultDTO{Canceled: err == nil}, err
	}
	return callStore(s, ctx, func(st *core.LibraryStore) (ExportResultDTO, error) {
		res, err := st.ExportCollectionsMarkdown(dest)
		if err != nil {
			return ExportResultDTO{}, err
		}
		return ExportResultDTO{OutputPath: res.OutputPath, ItemCount: res.ItemCount, GroupCount: res.GroupCount, BytesWritten: res.BytesWritten}, nil
	})
}

func (s *Service) ExportMetadataJSON(ctx context.Context) (ExportResultDTO, error) {
	dest, err := s.sys.SaveDialogHandler("导出 assetry 元数据 JSON", "assetry-metadata.json")
	if err != nil || strings.TrimSpace(dest) == "" {
		return ExportResultDTO{Canceled: err == nil}, err
	}
	return callStore(s, ctx, func(st *core.LibraryStore) (ExportResultDTO, error) {
		res, err := st.ExportLibraryMetadataJSON(dest)
		if err != nil {
			return ExportResultDTO{}, err
		}
		return ExportResultDTO{OutputPath: res.OutputPath, ItemCount: res.ItemCount, BytesWritten: res.BytesWritten}, nil
	})
}

func (s *Service) WatchDocument(ctx context.Context, itemID string) error {
	id := strings.TrimSpace(itemID)
	if id == "" {
		return s.dispatchMain(ctx, func() error {
			if s.sys.WatchDocument != nil {
				s.sys.WatchDocument("", "")
			}
			return nil
		})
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

// SetThumbPriority 登记前端可见区条目优先顺序（019），仅影响后台领取排序。
func (s *Service) SetThumbPriority(ctx context.Context, req SetThumbPriorityRequest) error {
	return s.withStore(ctx, func(st *core.LibraryStore) error {
		st.SetThumbPriority(req.ItemIDs)
		return nil
	})
}
