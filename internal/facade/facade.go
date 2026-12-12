package facade

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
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
	SaveSmartViews       func(views []SmartViewPresetDTO) ([]SmartViewPresetDTO, error)
	GetBannerToast       func() string
	WatchDocument        func(itemID, absPath string)
	TextFileSaved        func(itemID, absPath string, mtimeNs int64)
	// 017 M2-B 插件管理与插件槽回调（由 internal/ui 接线实现，facade 不直接依赖 plugin/mygo/ui）。
	ListPlugins        func() ([]PluginInfoDTO, error)
	RescanPlugins      func() ([]PluginInfoDTO, error)
	EnablePlugin       func(pluginID string, permissions []string) (PluginInfoDTO, error)
	DisablePlugin      func(pluginID string) (PluginInfoDTO, error)
	UninstallPlugin    func(pluginID string, removeData bool) error
	SetMountPluginView func(mountUID, viewKey string) error
	GetMountPluginView func(mountUID string) (string, error)
	SetPluginSlot      func(req PluginSlotRequest) error
	// 017 M4 截屏接管回调（由 internal/ui 接线实现，facade 不直接依赖 capture 系统偏好后端）。
	GetCaptureStatus        func() (CaptureStatusDTO, error)
	SetCaptureTakeover      func(req SetCaptureTakeoverRequest) (CaptureStatusDTO, error)
	RestoreScreencaptureNow func() (CaptureStatusDTO, error)
	// 018 M4 本地环回推理互斥回调（由 internal/ui 实现计数门控：交互动作打向环回地址时暂停后台摘要领取）。
	BeginAIActionLocal func()
	EndAIActionLocal   func()
	// 018 M5 嵌入后台队列触发回调（由 internal/ui 接线 pumpEmbeddings，受理入/OCR 完成后自动补泵）。
	TriggerEmbeddings func()
}

// Service 是暴露给 Vue 3 主窗的 Go 能力门面；全部 LibraryStore 读写经 dispatchMain 主线程串行。
type Service struct {
	store                   *core.LibraryStore
	runOnMain               func(func())
	openHandler             func(action, target string) error
	clipboardWrite          func(text string) error
	dropIngest              func(paths []string, targetMountUID string) (int, error)
	rescanMount             func(mountUID string) error
	onStateChanged          func(reason string)
	pickDirectory           func(title string) (string, error)
	pickFile                func(title string) (string, error)
	saveDialog              func(title, defaultName string) (string, error)
	triggerOCR              func()
	triggerAISummary        func()
	getBridgeStatus         func() BridgeStatusDTO
	resolvePairing          func(approve bool) error
	revokePairings          func() error
	getPreferences          func() PreferencesDTO
	savePreferences         func(PreferencesDTO) (PreferencesDTO, error)
	saveSmartViews          func(views []SmartViewPresetDTO) ([]SmartViewPresetDTO, error)
	watchDocument           func(itemID, absPath string)
	textFileSaved           func(itemID, absPath string, mtimeNs int64)
	getBannerToast          func() string
	listPlugins             func() ([]PluginInfoDTO, error)
	rescanPlugins           func() ([]PluginInfoDTO, error)
	enablePlugin            func(pluginID string, permissions []string) (PluginInfoDTO, error)
	disablePlugin           func(pluginID string) (PluginInfoDTO, error)
	uninstallPlugin         func(pluginID string, removeData bool) error
	setMountPluginView      func(mountUID, viewKey string) error
	getMountPluginView      func(mountUID string) (string, error)
	setPluginSlot           func(req PluginSlotRequest) error
	getCaptureStatus        func() (CaptureStatusDTO, error)
	setCaptureTakeover      func(req SetCaptureTakeoverRequest) (CaptureStatusDTO, error)
	restoreScreencaptureNow func() (CaptureStatusDTO, error)
	beginAIActionLocal      func()
	endAIActionLocal        func()
	triggerEmbeddings       func()

	bootstrapCacheValid  bool
	bootstrapCacheRev    int64
	bootstrapCacheUndo   bool
	bootstrapCacheRO     bool
	bootstrapCacheHubDir string
	bootstrapCacheResp   BootstrapResponse

	searchCacheRev  int64
	searchCache     map[string]*searchCacheEntry
	searchCacheKeys []string
}

// searchCacheEntry 按 (revision, baseFilterKey) 缓存的完整查询结果（不含 Offset/Limit）。
type searchCacheEntry struct {
	Groups        []model.ItemGroup
	AvailableExts []ExtCountDTO
	TopTags       []TagCountDTO
	// MatchIDs 为关键词命中条目的库内数字 id（按结果顺序），供 M5 hybrid 的 RRF 融合取关键词排名。
	MatchIDs []int64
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
	defaultSearchLimit    = 300
	maxSearchLimit        = 1000
	topTagLimit           = 12
	mediaScheme           = "assetry-media"
	maxTreeDepth          = 3
	maxSearchCacheEntries = 16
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
		saveSmartViews: opts.SaveSmartViews, watchDocument: opts.WatchDocument, textFileSaved: opts.TextFileSaved,
		getBannerToast: opts.GetBannerToast,
		listPlugins:    opts.ListPlugins, rescanPlugins: opts.RescanPlugins, enablePlugin: opts.EnablePlugin,
		disablePlugin: opts.DisablePlugin, uninstallPlugin: opts.UninstallPlugin,
		setMountPluginView: opts.SetMountPluginView, getMountPluginView: opts.GetMountPluginView,
		setPluginSlot:    opts.SetPluginSlot,
		getCaptureStatus: opts.GetCaptureStatus, setCaptureTakeover: opts.SetCaptureTakeover,
		restoreScreencaptureNow: opts.RestoreScreencaptureNow,
		beginAIActionLocal:      opts.BeginAIActionLocal, endAIActionLocal: opts.EndAIActionLocal,
		triggerEmbeddings: opts.TriggerEmbeddings,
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

// invalidateBootstrapCache 使已缓存的首屏 mounts 列表立即失效（挂载增删改路径在主线程调用）。
func (s *Service) invalidateBootstrapCache() {
	s.bootstrapCacheValid = false
}

// GetBootstrap 返回主窗首屏数据（按库修订号 O(1) 缓存）。
func (s *Service) GetBootstrap(ctx context.Context) (BootstrapResponse, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (BootstrapResponse, error) {
		rev, canUndo, ro, hubDir := st.ReadRevision(), st.HasUndoableDelete(), st.IsLibraryReadOnly, st.HubDataDir()
		banner := ""
		if s.getBannerToast != nil {
			banner = strings.TrimSpace(s.getBannerToast())
		}
		if s.bootstrapCacheValid && s.bootstrapCacheRev == rev && s.bootstrapCacheUndo == canUndo &&
			s.bootstrapCacheRO == ro && s.bootstrapCacheHubDir == hubDir {
			resp := s.bootstrapCacheResp
			resp.BannerToast = banner
			return resp, nil
		}
		items := st.ReadItemsView()
		groups := st.ReadGroupsView()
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
		out := BootstrapResponse{
			HubDataDir: hubDir, IsReadOnly: ro, Counts: counts,
			Mounts: mountDTOs, Tags: toTagCountDTOs(core.TagCounts(items)), CanUndoDelete: canUndo,
		}
		s.bootstrapCacheValid, s.bootstrapCacheRev, s.bootstrapCacheUndo = true, rev, canUndo
		s.bootstrapCacheRO, s.bootstrapCacheHubDir, s.bootstrapCacheResp = ro, hubDir, out
		out.BannerToast = banner
		return out, nil
	})
}

// Search 真分页查询：按 (库修订, 基础筛选键) 缓存完整分组与统计（最多 16 条），
// 翻页命中缓存后仅对 [offset:end] 切片构建 DTO；Total 始终为完整组数。
// searchMode=hybrid 且 query 非空时，先在主线程外计算查询向量（2.5 秒短超时），
// 再与关键词命中按 RRF(k=60) 融合排序并按结果顺序分组分页；向量失败/缺失/无矩阵时无缝回落纯关键词，绝不报错阻塞。
// searchMode 为 "" 或 "keyword" 走原路径，保持 µs 级零退化。
func (s *Service) Search(ctx context.Context, req SearchRequest) (SearchResponse, error) {
	if strings.EqualFold(strings.TrimSpace(req.SearchMode), "hybrid") {
		if query := strings.TrimSpace(req.Query); query != "" && s.store != nil {
			if vec, modelKey, err := s.embedHybridQuery(ctx, query); err == nil && len(vec) > 0 {
				return s.searchHybrid(ctx, req, vec, modelKey)
			}
		}
	}
	return callStore(s, ctx, func(st *core.LibraryStore) (SearchResponse, error) {
		rev := st.ReadRevision()
		cacheKey := searchReqCacheKey(req)
		entry, hit := s.searchCacheEntry(rev, cacheKey)
		if !hit {
			computed, err := s.computeSearchEntry(st, req)
			if err != nil {
				return SearchResponse{}, err
			}
			entry = computed
			s.storeSearchCacheEntry(rev, cacheKey, entry)
		}
		return s.searchPage(st, rev, req, entry), nil
	})
}

// embedHybridQuery 在主线程外计算 hybrid 查询向量（短超时 2.5 秒）；失败由上层静默回落关键词。
func (s *Service) embedHybridQuery(ctx context.Context, query string) ([]float32, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	qctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	return s.store.EmbedTextForQuery(qctx, query)
}

const (
	// hybridVectorTopK 是向量路取回的语义候选上限（融合后按 RRF 排序，分页在分组层完成）。
	hybridVectorTopK = 200
)

// searchHybrid 执行关键词 + 向量 RRF 融合检索：关键词排名取缓存完整结果层，
// 向量候选先经与关键词路相同的非文本筛选（范围/类/扩展名/标签/主色）过滤，再按 FuseRRF(k=60) 融合。
func (s *Service) searchHybrid(ctx context.Context, req SearchRequest, queryVec []float32, queryModelKey string) (SearchResponse, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (SearchResponse, error) {
		rev := st.ReadRevision()
		cacheKey := searchReqCacheKey(req)
		entry, hit := s.searchCacheEntry(rev, cacheKey)
		if !hit {
			computed, err := s.computeSearchEntry(st, req)
			if err != nil {
				return SearchResponse{}, err
			}
			entry = computed
			s.storeSearchCacheEntry(rev, cacheKey, entry)
		}
		allowed, err := s.hybridAllowedItems(st, req)
		if err != nil {
			return SearchResponse{}, err
		}
		allowedByDBID := make(map[int64]model.AssetItem, len(allowed))
		for _, item := range allowed {
			if dbID := hybridDBID(item); dbID > 0 {
				allowedByDBID[dbID] = item
			}
		}
		topK := hybridVectorTopK
		if len(allowedByDBID) < topK {
			topK = len(allowedByDBID)
		}
		var vectorIDs []int64
		if snap := st.EmbeddingSnapshot(); snap != nil && topK > 0 {
			for _, hitItem := range snap.SearchSimilar(core.EmbeddingSpaceText, queryModelKey, queryVec, topK, 0) {
				if _, ok := allowedByDBID[hitItem.ItemID]; ok {
					vectorIDs = append(vectorIDs, hitItem.ItemID)
				}
			}
		}
		fused := core.FuseRRF(entry.MatchIDs, vectorIDs, core.DefaultRRFK)
		fusedItems := make([]model.AssetItem, 0, len(fused))
		for _, dbID := range fused {
			if item, ok := allowedByDBID[dbID]; ok {
				fusedItems = append(fusedItems, item)
			}
		}
		groups := model.GroupItems(fusedItems)
		return s.paginateGroups(st, rev, req, groups, entry.AvailableExts, entry.TopTags), nil
	})
}

// hybridAllowedItems 复算与关键词路同口径的非文本筛选集合（清空查询串、保留范围/类/扩展名/标签/主色/排序），
// 供向量候选过滤使用，避免语义命中越出当前范围或筛选。
func (s *Service) hybridAllowedItems(st *core.LibraryStore, req SearchRequest) ([]model.AssetItem, error) {
	query, err := buildItemQuery(req)
	if err != nil {
		return nil, err
	}
	query.Text = ""
	baseItems := filterByRelPathPrefix(st.FilterItemsView(query), req)
	return applyExtAndTagFilters(baseItems, query), nil
}

// applyExtAndTagFilters 按扩展名与标签筛选叠加过滤（facet 统计口径与关键词路共用）。
func applyExtAndTagFilters(items []model.AssetItem, query model.ItemQuery) []model.AssetItem {
	out := items
	if len(query.Exts) > 0 {
		extSet := make(map[string]bool, len(query.Exts))
		for _, e := range query.Exts {
			if norm := model.NormalizeExt(e); norm != "" {
				extSet[norm] = true
			}
		}
		filtered := make([]model.AssetItem, 0, len(out))
		for _, it := range out {
			if extSet[model.NormalizeExt(it.Ext)] {
				filtered = append(filtered, it)
			}
		}
		out = filtered
	}
	if len(query.Tags) > 0 {
		filtered := make([]model.AssetItem, 0, len(out))
		for _, it := range out {
			if itemHasAllTags(it.Tags, query.Tags) {
				filtered = append(filtered, it)
			}
		}
		out = filtered
	}
	return out
}

func hybridDBID(item model.AssetItem) int64 {
	var n int64
	if _, err := fmt.Sscanf(strings.TrimSpace(item.ID), "a-%d", &n); err == nil {
		return n
	}
	return 0
}

// searchCacheEntry 在修订一致时查两层缓存的完整结果层。
func (s *Service) searchCacheEntry(rev int64, key string) (*searchCacheEntry, bool) {
	if s.searchCache == nil || s.searchCacheRev != rev {
		return nil, false
	}
	entry, ok := s.searchCache[key]
	return entry, ok
}

func (s *Service) storeSearchCacheEntry(rev int64, key string, entry *searchCacheEntry) {
	if s.searchCacheRev != rev || s.searchCache == nil {
		s.searchCacheRev = rev
		s.searchCache = make(map[string]*searchCacheEntry, 8)
		s.searchCacheKeys = s.searchCacheKeys[:0]
	}
	if _, exists := s.searchCache[key]; !exists {
		for len(s.searchCacheKeys) >= maxSearchCacheEntries {
			oldest := s.searchCacheKeys[0]
			delete(s.searchCache, oldest)
			s.searchCacheKeys = s.searchCacheKeys[1:]
		}
		s.searchCacheKeys = append(s.searchCacheKeys, key)
	}
	s.searchCache[key] = entry
}

// searchPage 对完整分组按 offset/limit 切片构建当前页 DTO（不重算查询）。
func (s *Service) searchPage(st *core.LibraryStore, rev int64, req SearchRequest, entry *searchCacheEntry) SearchResponse {
	return s.paginateGroups(st, rev, req, entry.Groups, entry.AvailableExts, entry.TopTags)
}

// paginateGroups 对给定完整分组列表按 offset/limit 切片构建当前页 DTO（关键词与 hybrid 共用分页口径）。
func (s *Service) paginateGroups(st *core.LibraryStore, rev int64, req SearchRequest, groups []model.ItemGroup, availableExts []ExtCountDTO, topTags []TagCountDTO) SearchResponse {
	total := len(groups)
	revision := strconv.FormatInt(rev, 10)
	offset := req.Offset
	if offset < 0 {
		offset = 0
	}
	limit := req.Limit
	if limit <= 0 {
		limit = defaultSearchLimit
	} else if limit > maxSearchLimit {
		limit = maxSearchLimit
	}
	if offset >= total {
		return SearchResponse{
			Groups: []ItemGroupDTO{}, Total: total,
			AvailableExts: availableExts, TopTags: topTags,
			Revision: revision, NextOffset: -1,
		}
	}
	end := offset + limit
	if end > total {
		end = total
	}
	groupDTOs := make([]ItemGroupDTO, 0, end-offset)
	for _, g := range groups[offset:end] {
		groupDTOs = append(groupDTOs, s.buildGroupDTO(st, g))
	}
	fillTextPreviewText(st, groupDTOs)
	nextOffset := -1
	if end < total {
		nextOffset = end
	}
	return SearchResponse{
		Groups: groupDTOs, Total: total,
		AvailableExts: availableExts, TopTags: topTags,
		Revision: revision, NextOffset: nextOffset,
	}
}

// computeSearchEntry 执行完整查询并产出不含分页的缓存层结果。
func (s *Service) computeSearchEntry(st *core.LibraryStore, req SearchRequest) (*searchCacheEntry, error) {
	query, err := buildItemQuery(req)
	if err != nil {
		return nil, err
	}
	baseQuery := query
	baseQuery.Exts, baseQuery.Tags = nil, nil
	// 主色筛选与排序属于基础集合（facet 统计同口径），扩展/标签 facet 在此之后叠加并保持排序。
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
	tagDTOs := toTagCountDTOs(topTags)

	matches := extItems
	if len(query.Tags) > 0 {
		matches = make([]model.AssetItem, 0, len(extItems))
		for _, it := range extItems {
			if itemHasAllTags(it.Tags, query.Tags) {
				matches = append(matches, it)
			}
		}
	}

	return &searchCacheEntry{
		Groups:        model.GroupItems(matches),
		AvailableExts: extDTOs,
		TopTags:       tagDTOs,
		MatchIDs:      matchDBIDs(matches),
	}, nil
}

// matchDBIDs 把命中条目列表转为库内数字 id（保持顺序），供 hybrid 的 RRF 关键词排名使用。
func matchDBIDs(items []model.AssetItem) []int64 {
	out := make([]int64, 0, len(items))
	for _, item := range items {
		if dbID := hybridDBID(item); dbID > 0 {
			out = append(out, dbID)
		}
	}
	return out
}

func toTagCountDTOs(tags []model.TagCount) []TagCountDTO {
	out := make([]TagCountDTO, len(tags))
	for i, t := range tags {
		out[i] = TagCountDTO{Tag: t.Tag, Count: t.Count}
	}
	return out
}

// searchReqCacheKey 是不含 Offset/Limit 的基础筛选键（两层缓存的完整结果层键面）。
func searchReqCacheKey(req SearchRequest) string {
	return fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%s\x00%t\x00%t\x00%s\x00%s\x00%s\x00%s\x00%s",
		req.Scope, req.MountUID, req.RelPath, req.Platform, req.Query,
		req.ScopePinned, req.AssetsOnly, req.KindGroup,
		strings.Join(req.Exts, ","), strings.Join(req.Tags, ","),
		strings.Join(req.Colors, ","), req.SortBy)
}

func itemHasAllTags(itemTags, reqTags []string) bool {
	for _, rt := range reqTags {
		if rt != "" && !slices.Contains(itemTags, rt) {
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
	// 018 M2：排序键校验（空 = newest 默认）；非法键明确报错，不静默乱序。
	sortBy := strings.TrimSpace(req.SortBy)
	switch sortBy {
	case "", "newest", "oldest", "name_asc", "name_desc", "size_desc":
	default:
		return model.ItemQuery{}, fmt.Errorf("无效的排序方式: %q（只允许 newest / oldest / name_asc / name_desc / size_desc）", req.SortBy)
	}
	// 018 M5：searchMode=hybrid 由 Search 入口先算查询向量再 RRF 融合；此处仅做模式合法性校验。
	switch mode := strings.TrimSpace(req.SearchMode); mode {
	case "", "keyword", "hybrid":
	default:
		return model.ItemQuery{}, fmt.Errorf("无效的检索模式: %q（只允许 keyword / hybrid）", req.SearchMode)
	}
	return model.ItemQuery{
		Text: query, Filter: filter, UntaggedOnly: untaggedOnly,
		AssetTier: assetTier, KindGroup: kindGroup, Exts: exts, Tags: normalizeTags(req.Tags),
		Colors: normalizeTags(req.Colors), SortBy: sortBy,
	}, nil
}

func validateKindGroup(group model.KindGroup) error {
	if group == model.KindGroupAll || slices.Contains(model.AllKindGroups(), group) {
		return nil
	}
	return fmt.Errorf("无效的大类型分组: %q", group)
}

func (s *Service) buildGroupDTO(st *core.LibraryStore, group model.ItemGroup) ItemGroupDTO {
	dto := ItemGroupDTO{
		Key: group.Key, Cover: s.buildSummary(st, group.Cover), MemberCount: len(group.Members),
		HasVideo: group.HasVideo, Tags: groupTagsOrEmpty(group), DisplayTitle: model.DisplayTitleForGroup(group),
	}
	// 019 悬停播：首个本地视频成员的媒体地址（封面本身为视频时即封面地址）。
	for _, m := range group.Members {
		if m.Kind != model.AssetKindVideo {
			continue
		}
		if itemAbsPath(st, m) != "" {
			dto.HoverVideoURL = mediaScheme + "://item/" + m.UID + "?v=" + strconv.FormatInt(st.ItemMediaVersion(m), 10)
		}
		break
	}
	if dto.HoverVideoURL == "" && group.Cover.Kind == model.AssetKindVideo {
		dto.HoverVideoURL = dto.Cover.MediaURL
	}
	return dto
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
		BlurHash: item.BlurHash,
	}
	if len(item.DominantColors) > 0 {
		dto.DominantColors = append([]string(nil), item.DominantColors...)
	}
	// 019 富占位：笔记类用内存 Note 作正文节选（零额外查库）；文本文件正文不在内存条目里，不填充。
	if item.Kind == model.AssetKindNote {
		dto.PreviewText = truncatePreviewText(item.Note, 300)
	}
	verSuffix := "?v=" + strconv.FormatInt(st.ItemMediaVersion(item), 10)
	if absPath != "" {
		dto.MediaURL = mediaScheme + "://item/" + item.UID + verSuffix
	}
	if item.ThumbPath != "" || (item.Kind == model.AssetKindImage && absPath != "") {
		dto.ThumbURL = mediaScheme + "://thumb/" + item.UID + verSuffix
	}
	// 本地 HTML 悬停实时预览（020）：仅 .html/.htm 且文件在盘时给沙箱 web 路由地址，
	// 前端在卡片悬停时以沙箱 iframe 渲染；其余格式省略，前端回落静态缩略图。
	if absPath != "" && item.Kind == model.AssetKindWeb {
		switch strings.TrimPrefix(strings.ToLower(item.Ext), ".") {
		case "html", "htm":
			dto.HoverHTMLURL = mediaScheme + "://web/" + item.UID + verSuffix
		}
	}
	return dto
}

// fillTextPreviewText 为一组 DTO 中的 text/code 封面批量填正文节选（019 乙）；
// 无正文的封面保持原样，前端回落 QL 缩略图。只在内存 DTO 上赋值，不产生额外缓存副本。
func fillTextPreviewText(st *core.LibraryStore, groups []ItemGroupDTO) {
	var ids []string
	for _, g := range groups {
		if g.Cover.Kind == string(model.AssetKindText) || g.Cover.Kind == string(model.AssetKindCode) {
			ids = append(ids, g.Cover.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	excerpts := st.TextExcerpts(ids)
	if len(excerpts) == 0 {
		return
	}
	for i := range groups {
		if ex, ok := excerpts[groups[i].Cover.ID]; ok {
			groups[i].Cover.PreviewText = truncatePreviewText(ex, 600)
		}
	}
}

// truncatePreviewText 按 rune 截断富占位节选，超限加省略号。
func truncatePreviewText(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "…"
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
		if s.textFileSaved != nil {
			if stored, ok := st.ItemByID(itemID); ok {
				if absPath := itemAbsPath(st, stored); absPath != "" {
					s.textFileSaved(itemID, absPath, snap.MtimeNs)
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
		s.invalidateBootstrapCache()
		s.notifyChanged("mount:add")
		s.triggerInitialMountScan(st, m.UID)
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
		s.invalidateBootstrapCache()
		s.notifyChanged("mount:add")
		s.triggerInitialMountScan(st, m.UID)
		return s.buildMountDTO(st, m), nil
	})
}

// triggerInitialMountScan 登记挂载后立即触发首次扫描：只起文件监听不扫存量时，
// 已有文件要等下次窗口聚焦或文件变更才进库（GUI 实测新挂载长时间 0 条）。
// 异步钩子在位时走它（后台全量扫描），否则同步对账兜底；扫描失败不回滚登记，
// 后续聚焦扫描与监听事件会重试。
func (s *Service) triggerInitialMountScan(st *core.LibraryStore, uid string) {
	if s.rescanMount != nil {
		_ = s.rescanMount(uid)
		return
	}
	_, _ = st.ReconcileMount(uid)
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
		s.invalidateBootstrapCache()
		s.notifyChanged("mount:update")
		return s.buildMountDTO(st, m), nil
	})
}

func (s *Service) RemoveMount(ctx context.Context, mountUID string) error {
	return s.withStore(ctx, func(st *core.LibraryStore) error {
		if err := st.RemoveMount(strings.TrimSpace(mountUID)); err != nil {
			return err
		}
		s.invalidateBootstrapCache()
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
		s.triggerEmbeddingsNow()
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
	for _, g := range st.ReadGroupsView() {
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
