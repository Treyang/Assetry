package facade

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"github.com/egoist/mygo"
)

// Options 是能力门面的全部外部依赖；生产环境填 Store，其余留空走 mygo 默认实现。
type Options struct {
	Store                *core.LibraryStore
	RunOnMain            func(func())
	OpenHandler          func(action, target string) error
	ClipboardWriter      func(text string) error
	DropIngest           func(paths []string, targetMountUID string) (int, error)
	RescanMount          func(mountUID string) error
	OnStateChanged       func(reason string)
	PickDirectoryHandler func(title string) (string, error)
	PickFileHandler      func(title string) (string, error)
	SaveDialogHandler    func(title, defaultName string) (string, error)
	TriggerOCR           func()
	TriggerAISummary     func()
	GetBridgeStatus      func() BridgeStatusDTO
	ResolvePairing       func(approve bool) error
	RevokePairings       func() error
	GetPreferences       func() PreferencesDTO
	SavePreferences      func(PreferencesDTO) (PreferencesDTO, error)
}

// Service 是暴露给 Vue 3 主窗的 Go 能力门面；全部 LibraryStore 读写经 dispatchMain 主线程串行。
type Service struct {
	store            *core.LibraryStore
	runOnMain        func(func())
	openHandler      func(action, target string) error
	clipboardWrite   func(text string) error
	dropIngest       func(paths []string, targetMountUID string) (int, error)
	rescanMount      func(mountUID string) error
	onStateChanged   func(reason string)
	pickDirectory    func(title string) (string, error)
	pickFile         func(title string) (string, error)
	saveDialog       func(title, defaultName string) (string, error)
	triggerOCR       func()
	triggerAISummary func()
	getBridgeStatus  func() BridgeStatusDTO
	resolvePairing   func(approve bool) error
	revokePairings   func() error
	getPreferences   func() PreferencesDTO
	savePreferences  func(PreferencesDTO) (PreferencesDTO, error)

	bootstrapCacheValid  bool
	bootstrapCacheRev    int64
	bootstrapCacheUndo   bool
	bootstrapCacheRO     bool
	bootstrapCacheHubDir string
	bootstrapCacheResp   BootstrapResponse

	searchRespCacheRev int64
	searchRespCache    map[string]SearchResponse
}

var (
	errNoStore               = errors.New("尚未连接资产库：能力门面缺少 LibraryStore")
	errHubModeRequired       = errors.New("当前不是多文件夹 Hub 模式，能力门面暂只支持 Hub 模式")
	errMainThreadUnavailable = errors.New("主线程事件循环不可用，本次请求未执行，可稍后重试")
	errOpenHandlerMissing    = errors.New("未配置系统打开处理器，无法打开该条目")
	errClipboardMissing      = errors.New("未配置剪贴板写入器，无法复制引用")
	errDropIngestMissing     = errors.New("拖入收容尚未接线，本次未受理任何文件")
	errMediaNotFound         = errors.New("媒体资源不存在")
)

const (
	defaultSearchLimit = 200
	maxSearchLimit     = 5000
	topTagLimit        = 12
	mediaScheme        = "assetry-media"
	maxTreeDepth       = 3
)

// NewService 构造能力门面并补齐 mygo 默认系统处理器。
func NewService(opts Options) *Service {
	s := &Service{
		store: opts.Store, runOnMain: opts.RunOnMain, openHandler: opts.OpenHandler,
		clipboardWrite: opts.ClipboardWriter, dropIngest: opts.DropIngest, rescanMount: opts.RescanMount,
		onStateChanged: opts.OnStateChanged, pickDirectory: opts.PickDirectoryHandler,
		pickFile: opts.PickFileHandler, saveDialog: opts.SaveDialogHandler,
		triggerOCR: opts.TriggerOCR, triggerAISummary: opts.TriggerAISummary,
		getBridgeStatus: opts.GetBridgeStatus, resolvePairing: opts.ResolvePairing,
		revokePairings: opts.RevokePairings, getPreferences: opts.GetPreferences, savePreferences: opts.SavePreferences,
	}
	if s.runOnMain == nil {
		s.runOnMain = mygo.RunOnMain
	}
	if s.openHandler == nil {
		s.openHandler = defaultOpenHandler
	}
	if s.clipboardWrite == nil {
		s.clipboardWrite = func(text string) error { mygo.Clipboard.WriteText(text); return nil }
	}
	if s.pickDirectory == nil {
		s.pickDirectory = func(title string) (string, error) {
			paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: title, ButtonLabel: "选择文件夹", Directory: true, CreateDirectories: true})
			if err != nil || len(paths) == 0 {
				return "", err
			}
			return paths[0], nil
		}
	}
	if s.pickFile == nil {
		s.pickFile = func(title string) (string, error) {
			paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: title, ButtonLabel: "选择文件"})
			if err != nil || len(paths) == 0 {
				return "", err
			}
			return paths[0], nil
		}
	}
	if s.saveDialog == nil {
		s.saveDialog = func(title, defaultName string) (string, error) {
			return mygo.Dialog.Save(mygo.SaveDialogOptions{Title: title, ButtonLabel: "导出", DefaultPath: defaultName})
		}
	}
	return s
}

func defaultOpenHandler(action, target string) error {
	isURL := strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://")
	switch action {
	case "reveal":
		if isURL {
			return errors.New("链接条目无法在访达中显示")
		}
		mygo.Shell.ShowItemInFolder(target)
		return nil
	case "quicklook":
		if isURL {
			return errors.New("链接条目无法使用 Quick Look 预览")
		}
		return mygo.Shell.PreviewItem(target)
	default:
		if isURL {
			return mygo.Shell.OpenExternal(target)
		}
		return mygo.Shell.OpenPath(target)
	}
}

func (s *Service) dispatchMain(ctx context.Context, fn func() error) error {
	if fn == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		var ran atomic.Bool
		defer func() {
			if r := recover(); r != nil {
				done <- fmt.Errorf("%w（%v）", errMainThreadUnavailable, r)
			} else if !ran.Load() {
				done <- errMainThreadUnavailable
			}
		}()
		s.runOnMain(func() {
			ran.Store(true)
			if err := ctx.Err(); err != nil {
				done <- err
				return
			}
			done <- runGuarded(fn)
		})
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func runGuarded(fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("主线程执行异常：%v", r)
		}
	}()
	return fn()
}

func (s *Service) withStore(ctx context.Context, fn func(st *core.LibraryStore) error) error {
	return s.dispatchMain(ctx, func() error {
		if s.store == nil {
			return errNoStore
		}
		if !s.store.IsHubMode() {
			return errHubModeRequired
		}
		return fn(s.store)
	})
}

func callStore[T any](s *Service, ctx context.Context, fn func(st *core.LibraryStore) (T, error)) (T, error) {
	var out T
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		v, e := fn(st)
		if e != nil {
			return e
		}
		out = v
		return nil
	})
	return out, err
}

func callMain[T any](s *Service, ctx context.Context, fn func() (T, error)) (T, error) {
	var out T
	err := s.dispatchMain(ctx, func() error {
		v, e := fn()
		if e != nil {
			return e
		}
		out = v
		return nil
	})
	return out, err
}

func (s *Service) notifyChanged(reason string) {
	if s.onStateChanged != nil {
		s.onStateChanged(reason)
	}
}

// GetBootstrap 返回主窗首屏数据（按库修订号 O(1) 缓存）。
func (s *Service) GetBootstrap(ctx context.Context) (BootstrapResponse, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (BootstrapResponse, error) {
		rev, canUndo, ro, hubDir := st.ReadRevision(), st.HasUndoableDelete(), st.IsLibraryReadOnly, st.HubDataDir()
		if s.bootstrapCacheValid && s.bootstrapCacheRev == rev && s.bootstrapCacheUndo == canUndo &&
			s.bootstrapCacheRO == ro && s.bootstrapCacheHubDir == hubDir {
			return s.bootstrapCacheResp, nil
		}
		items := st.ReadItemsView()
		groups := model.GroupItems(items)
		counts := CountsDTO{All: len(items)}
		mounts := st.Mounts()
		mountCounts := make(map[string]int, len(mounts))
		for _, g := range groups {
			if len(groupTagList(g)) == 0 {
				counts.Untagged++
			}
			if isCollectionGroup(g) {
				counts.Collections++
				continue
			}
			mountCounts[g.Cover.MountUID]++
			if g.Cover.AssetTier == model.AssetTierAsset {
				counts.Assets++
			}
		}
		mountDTOs := make([]MountDTO, 0, len(mounts))
		for _, m := range mounts {
			mountDTOs = append(mountDTOs, makeMountDTO(m, mountCounts[m.UID], items))
		}
		tags := core.TagCounts(items)
		tagDTOs := make([]TagCountDTO, len(tags))
		for i, t := range tags {
			tagDTOs[i] = TagCountDTO{Tag: t.Tag, Count: t.Count}
		}
		out := BootstrapResponse{
			HubDataDir: hubDir, IsReadOnly: ro, Counts: counts,
			Mounts: mountDTOs, Tags: tagDTOs, CanUndoDelete: canUndo,
		}
		s.bootstrapCacheValid, s.bootstrapCacheRev, s.bootstrapCacheUndo = true, rev, canUndo
		s.bootstrapCacheRO, s.bootstrapCacheHubDir, s.bootstrapCacheResp = ro, hubDir, out
		return out, nil
	})
}

// Search 单遍零拷贝查询并按库修订号缓存最近 16 条响应。
func (s *Service) Search(ctx context.Context, req SearchRequest) (SearchResponse, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (SearchResponse, error) {
		rev := st.ReadRevision()
		cacheKey := searchReqCacheKey(req)
		if s.searchRespCacheRev == rev && s.searchRespCache != nil {
			if cached, ok := s.searchRespCache[cacheKey]; ok {
				return cached, nil
			}
		}
		query, err := buildItemQuery(req)
		if err != nil {
			return SearchResponse{}, err
		}
		baseQuery := query
		baseQuery.Exts, baseQuery.Tags = nil, nil
		baseItems := filterByRelPathPrefix(st.FilterItemsView(baseQuery), req)

		ecs := core.ExtCounts(baseItems)
		extDTOs := make([]ExtCountDTO, len(ecs))
		for i, ec := range ecs {
			extDTOs[i] = ExtCountDTO{Ext: ec.Ext, Label: ec.Label, Count: ec.Count}
		}

		extItems := baseItems
		if len(query.Exts) > 0 {
			extSet := make(map[string]bool, len(query.Exts))
			for _, e := range query.Exts {
				if norm := model.NormalizeExt(e); norm != "" {
					extSet[norm] = true
				}
			}
			extItems = make([]model.AssetItem, 0, len(baseItems))
			for _, it := range baseItems {
				if extSet[model.NormalizeExt(it.Ext)] {
					extItems = append(extItems, it)
				}
			}
		}

		topTags := core.TagCounts(extItems)
		if len(topTags) > topTagLimit {
			topTags = topTags[:topTagLimit]
		}
		tagDTOs := make([]TagCountDTO, len(topTags))
		for i, t := range topTags {
			tagDTOs[i] = TagCountDTO{Tag: t.Tag, Count: t.Count}
		}

		matches := extItems
		if len(query.Tags) > 0 {
			matches = make([]model.AssetItem, 0, len(extItems))
			for _, it := range extItems {
				if itemHasAllTags(it.Tags, query.Tags) {
					matches = append(matches, it)
				}
			}
		}

		groups := model.GroupItems(matches)
		total := len(groups)
		limit := req.Limit
		if limit <= 0 {
			limit = defaultSearchLimit
		} else if limit > maxSearchLimit {
			limit = maxSearchLimit
		}
		if len(groups) > limit {
			groups = groups[:limit]
		}
		groupDTOs := make([]ItemGroupDTO, len(groups))
		for i, g := range groups {
			groupDTOs[i] = s.buildGroupDTO(st, g)
		}
		out := SearchResponse{Groups: groupDTOs, Total: total, AvailableExts: extDTOs, TopTags: tagDTOs}
		if s.searchRespCacheRev != rev || s.searchRespCache == nil || len(s.searchRespCache) >= 16 {
			s.searchRespCacheRev = rev
			s.searchRespCache = make(map[string]SearchResponse, 8)
		}
		s.searchRespCache[cacheKey] = out
		return out, nil
	})
}

func searchReqCacheKey(req SearchRequest) string {
	b := strings.Builder{}
	b.Grow(64)
	boolCh := func(v bool) byte {
		if v {
			return '1'
		}
		return '0'
	}
	for _, s := range []string{req.Scope, req.MountUID, req.RelPath, req.Platform, req.Query} {
		b.WriteString(s)
		b.WriteByte(0)
	}
	b.WriteByte(boolCh(req.ScopePinned))
	b.WriteByte(0)
	b.WriteByte(boolCh(req.AssetsOnly))
	b.WriteByte(0)
	b.WriteString(req.KindGroup)
	b.WriteByte(0)
	b.WriteString(strings.Join(req.Exts, ","))
	b.WriteByte(0)
	b.WriteString(strings.Join(req.Tags, ","))
	b.WriteByte(0)
	b.WriteString(strconv.Itoa(req.Limit))
	return b.String()
}

func itemHasAllTags(itemTags, reqTags []string) bool {
	for _, rt := range reqTags {
		if rt == "" {
			continue
		}
		found := false
		for _, t := range itemTags {
			if t == rt {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func filterByRelPathPrefix(items []model.AssetItem, req SearchRequest) []model.AssetItem {
	relPrefix := strings.Trim(strings.TrimSpace(req.RelPath), "/")
	if relPrefix == "" || (strings.TrimSpace(req.Query) != "" && !req.ScopePinned) {
		return items
	}
	out := make([]model.AssetItem, 0, len(items))
	slashPrefix := relPrefix + "/"
	for _, it := range items {
		norm := strings.Trim(filepath.ToSlash(strings.TrimSpace(it.RelativePath)), "/")
		if norm == relPrefix || strings.HasPrefix(norm, slashPrefix) {
			out = append(out, it)
		}
	}
	return out
}

func buildItemQuery(req SearchRequest) (model.ItemQuery, error) {
	query := strings.TrimSpace(req.Query)
	scope := strings.ToLower(strings.TrimSpace(req.Scope))
	if scope == "" {
		scope = "all"
	}
	filter := model.SidebarFilter{Kind: model.FilterAll}
	untaggedOnly := false
	switch scope {
	case "all":
	case "assets":
		filter.Kind = model.FilterAssets
	case "collections":
		filter = model.SidebarFilter{Kind: model.FilterCollections, Platform: strings.TrimSpace(req.Platform)}
	case "untagged":
		untaggedOnly = true
	case "mount":
		if mUID := strings.TrimSpace(req.MountUID); mUID != "" {
			filter = model.SidebarFilter{Kind: model.FilterByMount, MountUID: mUID}
		}
	default:
		return model.ItemQuery{}, fmt.Errorf("无效的检索范围: %q", req.Scope)
	}
	kindGroup := model.KindGroup(strings.TrimSpace(req.KindGroup))
	if err := validateKindGroup(kindGroup); err != nil {
		return model.ItemQuery{}, err
	}
	fullLibrary := query != "" && !req.ScopePinned && filter.Kind != model.FilterAll
	if fullLibrary {
		filter = model.SidebarFilter{Kind: model.FilterAll}
		untaggedOnly = false
	}
	exts := append([]string(nil), req.Exts...)
	if !fullLibrary && filter.Kind == model.FilterCollections {
		kindGroup, exts = model.KindGroupAll, nil
	}
	var assetTier model.AssetTier
	if req.AssetsOnly && filter.Kind != model.FilterCollections {
		assetTier = model.AssetTierAsset
	}
	return model.ItemQuery{
		Text: query, Filter: filter, UntaggedOnly: untaggedOnly,
		AssetTier: assetTier, KindGroup: kindGroup, Exts: exts, Tags: normalizeTags(req.Tags),
	}, nil
}

func validateKindGroup(group model.KindGroup) error {
	if group == model.KindGroupAll {
		return nil
	}
	for _, c := range model.AllKindGroups() {
		if c == group {
			return nil
		}
	}
	return fmt.Errorf("无效的大类型分组: %q", group)
}

func (s *Service) buildGroupDTO(st *core.LibraryStore, group model.ItemGroup) ItemGroupDTO {
	return ItemGroupDTO{
		Key: group.Key, Cover: s.buildSummary(st, group.Cover), MemberCount: len(group.Members),
		HasVideo: group.HasVideo, Tags: groupTagsOrEmpty(group), DisplayTitle: model.DisplayTitleForGroup(group),
	}
}

func (s *Service) buildSummary(st *core.LibraryStore, item model.AssetItem) ItemSummaryDTO {
	absPath := itemAbsPath(st, item)
	space := item.Space
	if space == "" {
		space = model.ItemSpaceMount
	}
	dto := ItemSummaryDTO{
		ID: item.ID, UID: item.UID, Title: item.Title, Kind: string(item.Kind), Ext: item.Ext,
		SizeBytes: item.SizeBytes, PixelWidth: item.PixelWidth, PixelHeight: item.PixelHeight,
		AspectRatio: item.AspectRatio, MountUID: item.MountUID, Space: string(space),
		AssetTier: string(item.AssetTier), TierLocked: item.TierLocked, SourceURL: item.SourceURL,
		CreatedAt: formatTime(item.CreatedAt), UpdatedAt: formatTime(item.UpdatedAt),
		OCRStatus: string(item.OCR.Kind), Missing: item.FileHealth.Missing,
	}
	verSuffix := "?v=" + strconv.FormatInt(st.ItemMediaVersion(item), 10)
	if absPath != "" {
		dto.MediaURL = mediaScheme + "://item/" + item.UID + verSuffix
	}
	if item.ThumbPath != "" || (item.Kind == model.AssetKindImage && absPath != "") {
		dto.ThumbURL = mediaScheme + "://thumb/" + item.UID + verSuffix
	}
	return dto
}

// GetItem 按条目 ID 或 UID 返回检查器详情。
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
		PostAuthor:  strings.TrimSpace(item.ExternalAuthorName),
		SourceLinks: []RelationLinkDTO{},
		CanEditText: canEditText(st, item),
	}
	if detail.PostAuthor == "" {
		detail.PostAuthor = strings.TrimSpace(item.ExternalAuthorHandle)
	}
	if m, ok := st.MountForItem(item); ok {
		detail.MountName = m.DisplayName
	}
	if strings.TrimSpace(item.UID) != "" {
		sources, _, err := st.RelationsForUID(item.UID)
		if err != nil {
			return ItemDetailDTO{}, err
		}
		detail.SourceLinks = make([]RelationLinkDTO, 0, len(sources))
		for _, rel := range sources {
			link := RelationLinkDTO{UID: rel.ToUID, Kind: string(rel.Kind)}
			if src, ok := st.ItemByUID(rel.ToUID); ok {
				link.Title = model.DisplayTitleForGroup(model.ItemGroup{Cover: src, Members: []model.AssetItem{src}})
			}
			detail.SourceLinks = append(detail.SourceLinks, link)
		}
	}
	group, ok := st.GroupForItem(item.ID)
	if !ok {
		group = model.ItemGroup{Key: item.ID, Cover: item, Members: []model.AssetItem{item}}
	}
	detail.Members = make([]ItemSummaryDTO, len(group.Members))
	for i, m := range group.Members {
		detail.Members[i] = s.buildSummary(st, m)
	}
	detail.Tags = groupTagsOrEmpty(group)
	return detail, nil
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
				if snap, rErr := st.ReadEditableTextItem(item.ID); rErr == nil {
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
					_, _, _ = st.SaveEditableTextItem(item.ID, next+drafted+"\n", snap)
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
		if err := st.SetItemsAssetTier(req.ItemIDs, tier); err != nil {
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
	if len(reqSet) != len(pendingSet) {
		return false
	}
	for id := range reqSet {
		if !pendingSet[id] {
			return false
		}
	}
	return true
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
		if s.openHandler == nil {
			return errOpenHandlerMissing
		}
		return s.openHandler(action, target)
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
		if s.clipboardWrite == nil {
			return CopyRefResponse{}, errClipboardMissing
		}
		if err := s.clipboardWrite(text); err != nil {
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

func (s *Service) AddMount(ctx context.Context, req AddMountRequest) (MountDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (MountDTO, error) {
		if strings.TrimSpace(req.DisplayName) == "" && strings.TrimSpace(req.Name) != "" {
			req.DisplayName = req.Name
		}
		opts, err := addMountOptions(req)
		if err != nil {
			return MountDTO{}, err
		}
		m, err := st.AddMount(req.Path, opts)
		if err != nil {
			return MountDTO{}, err
		}
		s.notifyChanged("mount:add")
		return s.buildMountDTO(st, m), nil
	})
}

func (s *Service) CreateWorkspaceMount(ctx context.Context, req CreateWorkspaceRequest) (MountDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (MountDTO, error) {
		dir, err := libfs.CreateWorkspaceDirectory(st.HubDataDir(), req.ParentDir, req.Name)
		if err != nil {
			return MountDTO{}, err
		}
		opts, err := addMountOptions(AddMountRequest{
			Path: dir, DisplayName: req.DisplayName, DefaultTier: req.DefaultTier,
			Template: req.Template, Capability: req.Capability,
		})
		if err != nil {
			return MountDTO{}, err
		}
		if strings.TrimSpace(opts.DisplayName) == "" {
			opts.DisplayName = strings.TrimSpace(req.Name)
		}
		if opts.Template == "" {
			opts.Template = model.MountTemplateDocs
		}
		m, err := st.AddMount(dir, opts)
		if err != nil {
			return MountDTO{}, err
		}
		s.notifyChanged("mount:add")
		return s.buildMountDTO(st, m), nil
	})
}

func (s *Service) UpdateMountCapability(ctx context.Context, mountUID, capability string) (MountDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (MountDTO, error) {
		capVal, err := parseCapability(capability)
		if err != nil {
			return MountDTO{}, err
		}
		uid := strings.TrimSpace(mountUID)
		if err := st.UpdateMountCapability(uid, capVal); err != nil {
			return MountDTO{}, err
		}
		m, ok := st.MountByUID(uid)
		if !ok {
			return MountDTO{}, fmt.Errorf("找不到挂载文件夹: %s", mountUID)
		}
		s.notifyChanged("mount:update")
		return s.buildMountDTO(st, m), nil
	})
}

func (s *Service) RemoveMount(ctx context.Context, mountUID string) error {
	return s.withStore(ctx, func(st *core.LibraryStore) error {
		if err := st.RemoveMount(strings.TrimSpace(mountUID)); err != nil {
			return err
		}
		s.notifyChanged("mount:remove")
		return nil
	})
}

func (s *Service) RescanMount(ctx context.Context, mountUID string) error {
	return s.withStore(ctx, func(st *core.LibraryStore) error {
		uid := strings.TrimSpace(mountUID)
		if uid == "" {
			return errors.New("扫描请求缺少挂载 UID")
		}
		if s.rescanMount != nil {
			return s.rescanMount(uid)
		}
		if _, err := st.ReconcileMount(uid); err != nil {
			return err
		}
		s.notifyChanged("mount:rescan")
		return nil
	})
}

func (s *Service) IngestDroppedFiles(ctx context.Context, req DropFilesRequest) (BatchResultDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (BatchResultDTO, error) {
		if s.dropIngest == nil {
			return BatchResultDTO{}, errDropIngestMissing
		}
		paths := normalizeTags(req.Paths)
		if len(paths) == 0 {
			return BatchResultDTO{}, errors.New("拖入请求缺少文件路径")
		}
		accepted, err := s.dropIngest(paths, strings.TrimSpace(req.TargetMountUID))
		if err != nil {
			return BatchResultDTO{}, err
		}
		s.notifyChanged("ingest")
		return BatchResultDTO{Affected: accepted, Updated: accepted}, nil
	})
}

func makeMountDTO(m model.Mount, count int, items []model.AssetItem) MountDTO {
	return MountDTO{
		UID: m.UID, Name: m.DisplayName, RootPath: m.RootPath, Kind: string(m.Kind),
		Capability: string(m.Capability), State: string(m.State), ItemCount: count,
		ViewMode: core.InferMountViewMode(m, items), IsSystem: m.Kind != model.MountKindUser,
	}
}

func (s *Service) buildMountDTO(st *core.LibraryStore, m model.Mount) MountDTO {
	items := st.ReadItemsView()
	count := 0
	for _, g := range model.GroupItems(items) {
		if g.Cover.MountUID == m.UID && !isCollectionGroup(g) {
			count++
		}
	}
	return makeMountDTO(m, count, items)
}

func addMountOptions(req AddMountRequest) (core.AddMountOptions, error) {
	opts := core.AddMountOptions{
		DisplayName: strings.TrimSpace(req.DisplayName),
		DefaultTier: model.MountDefaultTier(strings.TrimSpace(req.DefaultTier)),
		Template:    model.MountTemplate(strings.TrimSpace(req.Template)),
	}
	if opts.DefaultTier != "" && !opts.DefaultTier.Valid() {
		return core.AddMountOptions{}, fmt.Errorf("无效的文件夹默认归属: %q", req.DefaultTier)
	}
	if opts.Template != "" && !opts.Template.Valid() {
		return core.AddMountOptions{}, fmt.Errorf("无效的工作台模板: %q", req.Template)
	}
	capVal, err := parseCapability(req.Capability)
	if err != nil {
		return core.AddMountOptions{}, err
	}
	opts.Capability = capVal
	return opts, nil
}

func parseCapability(raw string) (model.MountCapability, error) {
	switch c := model.MountCapability(strings.TrimSpace(raw)); c {
	case "", model.MountCapabilityReadWrite, model.MountCapabilityReadOnly:
		return c, nil
	default:
		return "", fmt.Errorf("无效的挂载权限: %q（只允许 read_write / read_only）", raw)
	}
}

// ListTreeNodes 基于已索引条目的相对路径在内存中构建最多 3 级目录树（零磁盘遍历）。
func (s *Service) ListTreeNodes(ctx context.Context, mountUID string) ([]TreeNodeDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) ([]TreeNodeDTO, error) {
		return buildTreeNodes(st.ReadItemsView(), strings.TrimSpace(mountUID)), nil
	})
}

type treeNode struct {
	path, name   string
	depth, files int
	total        int
	children     []*treeNode
}

func buildTreeNodes(items []model.AssetItem, mountUID string) []TreeNodeDTO {
	if mountUID == "" {
		return []TreeNodeDTO{}
	}
	roots := make([]*treeNode, 0)
	index := make(map[string]*treeNode)
	for _, item := range items {
		if !strings.EqualFold(item.MountUID, mountUID) || item.Space == model.ItemSpaceCollection || item.RelativePath == "" {
			continue
		}
		parts := strings.Split(strings.Trim(item.RelativePath, "/"), "/")
		if len(parts) < 2 {
			continue
		}
		depth := min(len(parts)-1, maxTreeDepth)
		var parent *treeNode
		for level := 1; level <= depth; level++ {
			key := strings.Join(parts[:level], "/")
			node := index[key]
			if node == nil {
				node = &treeNode{path: key, name: parts[level-1], depth: level}
				index[key] = node
				if parent == nil {
					roots = append(roots, node)
				} else {
					parent.children = append(parent.children, node)
				}
			}
			node.total++
			parent = node
		}
		if parent != nil {
			parent.files++
		}
	}
	out := make([]TreeNodeDTO, len(roots))
	for i, r := range roots {
		out[i] = treeNodeToDTO(r)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func treeNodeToDTO(n *treeNode) TreeNodeDTO {
	dto := TreeNodeDTO{Path: n.path, Name: n.name, Depth: n.depth, FileCount: n.files, TotalCount: n.total}
	if len(n.children) == 0 {
		return dto
	}
	dto.Children = make([]TreeNodeDTO, len(n.children))
	for i, c := range n.children {
		dto.Children[i] = treeNodeToDTO(c)
	}
	sort.SliceStable(dto.Children, func(i, j int) bool { return dto.Children[i].Name < dto.Children[j].Name })
	return dto
}

func findItem(st *core.LibraryStore, idOrUID string) (model.AssetItem, bool) {
	key := strings.TrimSpace(idOrUID)
	if key == "" {
		return model.AssetItem{}, false
	}
	if item, ok := st.ItemByID(key); ok {
		return item, true
	}
	return st.ItemByUID(key)
}

func itemAbsPath(st *core.LibraryStore, item model.AssetItem) string {
	if abs := strings.TrimSpace(st.ItemAbsPath(item)); abs != "" {
		return abs
	}
	return strings.TrimSpace(item.LocalFilePath)
}

func isCollectionGroup(group model.ItemGroup) bool {
	return group.Cover.Space == model.ItemSpaceCollection
}

func groupTagsOrEmpty(group model.ItemGroup) []string {
	if tags := groupTagList(group); tags != nil {
		return tags
	}
	return []string{}
}

func groupTagList(group model.ItemGroup) []string {
	var tags []string
	seen := make(map[string]bool)
	for _, m := range group.Members {
		for _, t := range m.Tags {
			if !seen[t] {
				seen[t] = true
				tags = append(tags, t)
			}
		}
	}
	return tags
}

func normalizeTags(raw []string) []string {
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, tag := range raw {
		if t := strings.TrimSpace(tag); t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
