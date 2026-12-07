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

// Options 是能力门面的全部外部依赖；生产环境只填 Store，其余留空走 mygo 默认实现，
// 单测可用函数字段注入单线程事件循环、剪贴板与打开处理器替身。
type Options struct {
	// Store 是唯一的领域数据源；门面绝不复刻 core 逻辑。
	Store *core.LibraryStore
	// RunOnMain 把闭包投递到主线程执行；生产默认 mygo.RunOnMain，单测注入单线程事件循环。
	RunOnMain func(func())
	// OpenHandler 打开条目：action 取 "default"|"reveal"|"external"|"quicklook"，target 为绝对路径或 http(s) URL。
	OpenHandler func(action, target string) error
	// ClipboardWriter 写入系统剪贴板；生产默认 mygo.Clipboard.WriteText。
	ClipboardWriter func(text string) error
	// DropIngest 接入异步三段式收容，返回受理条数。
	DropIngest func(paths []string, targetMountUID string) (int, error)
	// RescanMount 触发异步挂载扫描；未注入时回退同步 ReconcileMount。
	RescanMount func(mountUID string) error
	// OnStateChanged 是状态变更通知钩子（如广播 mygo Event），只带简短原因标识。
	OnStateChanged func(reason string)
	// 以下钩子将系统对话框、后台队列、本地桥接配对与界面偏好解耦注入门面（生产默认使用 mygo.Dialog）。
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

// Service 是暴露给 Vue 3 前端的极简能力门面。
// 铁律：全部读写 *core.LibraryStore 的方法都必须经 dispatchMain 投递主线程同步执行，
// 绝不让后台 goroutine 直接并发访问 SQLite 或 LibraryStore 的内存切片。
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

	// GetBootstrap / Search 主线程只读缓存：库修订号未变时 O(1) 复用，零重复分组与投影。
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
	// errNoStore 表示门面尚未接线到资产库。
	errNoStore = errors.New("尚未连接资产库：能力门面缺少 LibraryStore")
	// errHubModeRequired 表示当前库不是 014 多文件夹 Hub 模式（门面不搬迁旧单库逻辑）。
	errHubModeRequired = errors.New("当前不是多文件夹 Hub 模式，能力门面暂只支持 Hub 模式")
	// errMainThreadUnavailable 表示主线程事件循环尚未就绪或已退出，本次请求未执行。
	errMainThreadUnavailable = errors.New("主线程事件循环不可用，本次请求未执行，可稍后重试")
	// errOpenHandlerMissing 表示调用方没有注入打开处理器。
	errOpenHandlerMissing = errors.New("未配置系统打开处理器，无法打开该条目")
	// errClipboardMissing 表示调用方没有注入剪贴板写入器。
	errClipboardMissing = errors.New("未配置剪贴板写入器，无法复制引用")
	// errDropIngestMissing 表示拖入收容尚未接线。
	errDropIngestMissing = errors.New("拖入收容尚未接线，本次未受理任何文件")
	// errMediaNotFound 表示媒体请求的目标不存在或不允许访问（统一 404，绝不泄露真实路径）。
	errMediaNotFound = errors.New("媒体资源不存在")
)

// NewService 构造能力门面并补齐生产默认实现。
func NewService(opts Options) *Service {
	s := &Service{
		store:            opts.Store,
		runOnMain:        opts.RunOnMain,
		openHandler:      opts.OpenHandler,
		clipboardWrite:   opts.ClipboardWriter,
		dropIngest:       opts.DropIngest,
		rescanMount:      opts.RescanMount,
		onStateChanged:   opts.OnStateChanged,
		pickDirectory:    opts.PickDirectoryHandler,
		pickFile:         opts.PickFileHandler,
		saveDialog:       opts.SaveDialogHandler,
		triggerOCR:       opts.TriggerOCR,
		triggerAISummary: opts.TriggerAISummary,
		getBridgeStatus:  opts.GetBridgeStatus,
		resolvePairing:   opts.ResolvePairing,
		revokePairings:   opts.RevokePairings,
		getPreferences:   opts.GetPreferences,
		savePreferences:  opts.SavePreferences,
	}
	if s.runOnMain == nil {
		s.runOnMain = mygo.RunOnMain
	}
	if s.openHandler == nil {
		s.openHandler = defaultOpenHandler
	}
	if s.clipboardWrite == nil {
		s.clipboardWrite = func(text string) error {
			mygo.Clipboard.WriteText(text)
			return nil
		}
	}
	if s.pickDirectory == nil {
		s.pickDirectory = func(title string) (string, error) {
			paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
				Title:             title,
				ButtonLabel:       "选择文件夹",
				Directory:         true,
				CreateDirectories: true,
			})
			if err != nil || len(paths) == 0 {
				return "", err
			}
			return paths[0], nil
		}
	}
	if s.pickFile == nil {
		s.pickFile = func(title string) (string, error) {
			paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
				Title:       title,
				ButtonLabel: "选择文件",
			})
			if err != nil || len(paths) == 0 {
				return "", err
			}
			return paths[0], nil
		}
	}
	if s.saveDialog == nil {
		s.saveDialog = func(title, defaultName string) (string, error) {
			return mygo.Dialog.Save(mygo.SaveDialogOptions{
				Title:       title,
				ButtonLabel: "导出",
				DefaultPath: defaultName,
			})
		}
	}
	return s
}

// defaultOpenHandler 是生产默认打开方式：本地文件走默认 App / 访达 / Quick Look，链接走默认浏览器。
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
	default: // "default" 与 "external" 同义：文件走默认 App，链接走默认浏览器
		if isURL {
			return mygo.Shell.OpenExternal(target)
		}
		return mygo.Shell.OpenPath(target)
	}
}

// dispatchMain 把 fn 同步投递到主线程执行并等待结果：
//   - ctx 已结束或排队期间 ctx 结束时立即返回 ctx.Err()，闭包在真正开始前检查 ctx 并跳过；
//   - 已开始执行的闭包安全跑完再释放（结果写入带缓冲通道，绝不阻塞或泄露 goroutine）；
//   - 闭包 panic 与主线程不可用都转成 error 返回，绝不让宿主的 IPC 调用点崩溃。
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
				// 投递本身失败（事件循环未就绪/已退出/宿主实现 panic）：转成错误返回
				done <- fmt.Errorf("%w（%v）", errMainThreadUnavailable, r)
			} else if !ran.Load() {
				// RunOnMain 在事件循环关闭后会直接丢弃闭包：绝不无限等待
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

// runGuarded 执行闭包并把 panic 转成 error。
func runGuarded(fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("主线程执行异常：%v", r)
		}
	}()
	return fn()
}

// withStore 在主线程校验 Hub 模式后执行 fn；门面只支持多文件夹 Hub 模式，不搬迁旧单库逻辑。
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

// notifyChanged 在主线程广播一次状态变更（回调缺失时静默跳过）。
func (s *Service) notifyChanged(reason string) {
	if s.onStateChanged != nil {
		s.onStateChanged(reason)
	}
}

// MARK: - 首屏与检索

// GetBootstrap 返回 Vue 主窗首屏需要的一次性数据（按库修订号 O(1) 缓存，零重复全库深拷贝）。
func (s *Service) GetBootstrap(ctx context.Context) (BootstrapResponse, error) {
	var out BootstrapResponse
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		rev := st.ReadRevision()
		canUndo := st.HasUndoableDelete()
		ro := st.IsLibraryReadOnly
		hubDir := st.HubDataDir()
		if s.bootstrapCacheValid &&
			s.bootstrapCacheRev == rev &&
			s.bootstrapCacheUndo == canUndo &&
			s.bootstrapCacheRO == ro &&
			s.bootstrapCacheHubDir == hubDir {
			out = s.bootstrapCacheResp
			return nil
		}

		items := st.ReadItemsView()
		groups := model.GroupItems(items)
		counts := CountsDTO{All: len(items)}
		mountGroupCounts := make(map[string]int, len(st.Mounts()))
		for _, g := range groups {
			// 未打标口径与侧栏一致：组内任一无标签即计一张未打标卡（收藏夹卡片同样计入）
			if len(groupTagList(g)) == 0 {
				counts.Untagged++
			}
			if isCollectionGroup(g) {
				counts.Collections++
				continue
			}
			mountGroupCounts[g.Cover.MountUID]++
			if g.Cover.AssetTier == model.AssetTierAsset {
				counts.Assets++
			}
		}
		mounts := st.Mounts()
		mountDTOs := make([]MountDTO, 0, len(mounts))
		for _, m := range mounts {
			mountDTOs = append(mountDTOs, MountDTO{
				UID:        m.UID,
				Name:       m.DisplayName,
				RootPath:   m.RootPath,
				Kind:       string(m.Kind),
				Capability: string(m.Capability),
				State:      string(m.State),
				ItemCount:  mountGroupCounts[m.UID],
				ViewMode:   core.InferMountViewMode(m, items),
				IsSystem:   m.Kind != model.MountKindUser,
			})
		}
		tags := core.TagCounts(items)
		tagDTOs := make([]TagCountDTO, 0, len(tags))
		for _, t := range tags {
			tagDTOs = append(tagDTOs, TagCountDTO{Tag: t.Tag, Count: t.Count})
		}
		out = BootstrapResponse{
			HubDataDir:    hubDir,
			IsReadOnly:    ro,
			Counts:        counts,
			Mounts:        mountDTOs,
			Tags:          tagDTOs,
			CanUndoDelete: canUndo,
		}
		s.bootstrapCacheValid = true
		s.bootstrapCacheRev = rev
		s.bootstrapCacheUndo = canUndo
		s.bootstrapCacheRO = ro
		s.bootstrapCacheHubDir = hubDir
		s.bootstrapCacheResp = out
		return nil
	})
	return out, err
}

// Search 按 015 M1 直觉检索语义查询：有 Query 且未锁定范围时默认全库检索（含收藏夹）。
// 仅调用一次 FilterItemsView（零 cloneItem 分配），单遍同时计算动态格式候选、高频标签与最终匹配分组，
// 并按库修订号缓存最近 16 条查询响应。
func (s *Service) Search(ctx context.Context, req SearchRequest) (SearchResponse, error) {
	var out SearchResponse
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		rev := st.ReadRevision()
		cacheKey := searchReqCacheKey(req)
		if s.searchRespCacheRev == rev && s.searchRespCache != nil {
			if cached, ok := s.searchRespCache[cacheKey]; ok {
				out = cached
				return nil
			}
		}
		query, err := buildItemQuery(req)
		if err != nil {
			return err
		}
		baseQuery := query
		baseQuery.Exts = nil
		baseQuery.Tags = nil
		baseItems := filterByRelPathPrefix(st.FilterItemsView(baseQuery), req)

		// 1) 动态格式候选：基于去掉扩展名/标签约束的基础集一次统计
		extDTOs := make([]ExtCountDTO, 0)
		for _, ec := range core.ExtCounts(baseItems) {
			extDTOs = append(extDTOs, ExtCountDTO{Ext: ec.Ext, Label: ec.Label, Count: ec.Count})
		}

		// 2) 应用扩展名过滤得到 extItems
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

		// 3) 高频标签候选：保留格式约束、去掉标签约束，最多 12 个
		topTags := core.TagCounts(extItems)
		if len(topTags) > topTagLimit {
			topTags = topTags[:topTagLimit]
		}
		tagDTOs := make([]TagCountDTO, 0, len(topTags))
		for _, t := range topTags {
			tagDTOs = append(tagDTOs, TagCountDTO{Tag: t.Tag, Count: t.Count})
		}

		// 4) 应用标签过滤得到最终匹配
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
		}
		if limit > maxSearchLimit {
			limit = maxSearchLimit
		}
		if len(groups) > limit {
			groups = groups[:limit]
		}
		groupDTOs := make([]ItemGroupDTO, 0, len(groups))
		for _, g := range groups {
			groupDTOs = append(groupDTOs, s.buildGroupDTO(st, g))
		}

		out = SearchResponse{Groups: groupDTOs, Total: total, AvailableExts: extDTOs, TopTags: tagDTOs}
		if s.searchRespCacheRev != rev || s.searchRespCache == nil || len(s.searchRespCache) >= 16 {
			s.searchRespCacheRev = rev
			s.searchRespCache = make(map[string]SearchResponse, 8)
		}
		s.searchRespCache[cacheKey] = out
		return nil
	})
	return out, err
}

func searchReqCacheKey(req SearchRequest) string {
	var b strings.Builder
	b.Grow(64)
	b.WriteString(req.Scope)
	b.WriteByte('\x00')
	b.WriteString(req.MountUID)
	b.WriteByte('\x00')
	b.WriteString(req.RelPath)
	b.WriteByte('\x00')
	b.WriteString(req.Platform)
	b.WriteByte('\x00')
	b.WriteString(req.Query)
	b.WriteByte('\x00')
	if req.ScopePinned {
		b.WriteByte('1')
	} else {
		b.WriteByte('0')
	}
	b.WriteByte('\x00')
	if req.AssetsOnly {
		b.WriteByte('1')
	} else {
		b.WriteByte('0')
	}
	b.WriteByte('\x00')
	b.WriteString(req.KindGroup)
	b.WriteByte('\x00')
	b.WriteString(strings.Join(req.Exts, ","))
	b.WriteByte('\x00')
	b.WriteString(strings.Join(req.Tags, ","))
	b.WriteByte('\x00')
	b.WriteString(strconv.Itoa(req.Limit))
	return b.String()
}

func itemHasAllTags(itemTags, reqTags []string) bool {
	for _, reqTag := range reqTags {
		if reqTag == "" {
			continue
		}
		found := false
		for _, t := range itemTags {
			if t == reqTag {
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

const (
	defaultSearchLimit = 200
	maxSearchLimit     = 5000
	topTagLimit        = 12
	mediaScheme        = "assetry-media"
	maxTreeDepth       = 3
)

// filterByRelPathPrefix 在单挂载目录树选中子目录时按相对路径前缀收敛结果（全库搜索未锁定范围时不限制）。
func filterByRelPathPrefix(items []model.AssetItem, req SearchRequest) []model.AssetItem {
	relPrefix := strings.Trim(strings.TrimSpace(req.RelPath), "/")
	if relPrefix == "" {
		return items
	}
	if strings.TrimSpace(req.Query) != "" && !req.ScopePinned {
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

// buildItemQuery 把前端检索请求翻译成 core 的显式查询参数。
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
		filter = model.SidebarFilter{Kind: model.FilterAssets}
	case "collections":
		filter = model.SidebarFilter{Kind: model.FilterCollections, Platform: strings.TrimSpace(req.Platform)}
	case "untagged":
		untaggedOnly = true
	case "mount":
		mountUID := strings.TrimSpace(req.MountUID)
		if mountUID != "" {
			filter = model.SidebarFilter{Kind: model.FilterByMount, MountUID: mountUID}
		}
	default:
		return model.ItemQuery{}, fmt.Errorf("无效的检索范围: %q", req.Scope)
	}

	kindGroup := model.KindGroup(strings.TrimSpace(req.KindGroup))
	if err := validateKindGroup(kindGroup); err != nil {
		return model.ItemQuery{}, err
	}

	// 015 M1：有搜索词且未锁定范围时默认全库检索（含收藏夹与全部文件夹）
	fullLibrary := query != "" && !req.ScopePinned && filter.Kind != model.FilterAll
	if fullLibrary {
		filter = model.SidebarFilter{Kind: model.FilterAll}
		untaggedOnly = false
	}
	exts := append([]string(nil), req.Exts...)
	// 纯收藏夹视图（未走全库检索）不应用 6 大类与文件扩展名过滤
	if !fullLibrary && filter.Kind == model.FilterCollections {
		kindGroup = model.KindGroupAll
		exts = nil
	}
	tags := make([]string, 0, len(req.Tags))
	for _, tag := range req.Tags {
		if trimmed := strings.TrimSpace(tag); trimmed != "" {
			tags = append(tags, trimmed)
		}
	}
	var assetTier model.AssetTier
	if req.AssetsOnly && filter.Kind != model.FilterCollections {
		assetTier = model.AssetTierAsset
	}
	return model.ItemQuery{
		Text:         query,
		Filter:       filter,
		UntaggedOnly: untaggedOnly,
		AssetTier:    assetTier,
		KindGroup:    kindGroup,
		Exts:         exts,
		Tags:         tags,
	}, nil
}

// validateKindGroup 只接受固定 6 大类或空串（全部类型）。
func validateKindGroup(group model.KindGroup) error {
	if group == model.KindGroupAll {
		return nil
	}
	for _, candidate := range model.AllKindGroups() {
		if candidate == group {
			return nil
		}
	}
	return fmt.Errorf("无效的大类型分组: %q", group)
}

// buildGroupDTO 把组卡投影成前端卡片（封面 + 成员数 + 汇总标签 + 展示标题）。
func (s *Service) buildGroupDTO(st *core.LibraryStore, group model.ItemGroup) ItemGroupDTO {
	tags := groupTagList(group)
	if tags == nil {
		tags = []string{}
	}
	return ItemGroupDTO{
		Key:          group.Key,
		Cover:        s.buildSummary(st, group.Cover),
		MemberCount:  len(group.Members),
		HasVideo:     group.HasVideo,
		Tags:         tags,
		DisplayTitle: model.DisplayTitleForGroup(group),
	}
}

// buildSummary 把条目投影成列表卡片字段。
func (s *Service) buildSummary(st *core.LibraryStore, item model.AssetItem) ItemSummaryDTO {
	absPath := itemAbsPath(st, item)
	space := item.Space
	if space == "" {
		space = model.ItemSpaceMount
	}
	dto := ItemSummaryDTO{
		ID:          item.ID,
		UID:         item.UID,
		Title:       item.Title,
		Kind:        string(item.Kind),
		Ext:         item.Ext,
		SizeBytes:   item.SizeBytes,
		PixelWidth:  item.PixelWidth,
		PixelHeight: item.PixelHeight,
		AspectRatio: item.AspectRatio,
		MountUID:    item.MountUID,
		Space:       string(space),
		AssetTier:   string(item.AssetTier),
		TierLocked:  item.TierLocked,
		SourceURL:   item.SourceURL,
		CreatedAt:   formatTime(item.CreatedAt),
		UpdatedAt:   formatTime(item.UpdatedAt),
		OCRStatus:   string(item.OCR.Kind),
		Missing:     item.FileHealth.Missing,
	}
	verSuffix := "?v=" + strconv.FormatInt(st.ItemMediaVersion(item), 10)
	if absPath != "" {
		dto.MediaURL = mediaScheme + "://item/" + item.UID + verSuffix
	}
	// 缩略图优先用已生成的缩略图；图片没有缩略图时由 /thumb 回落原图
	if item.ThumbPath != "" || (item.Kind == model.AssetKindImage && absPath != "") {
		dto.ThumbURL = mediaScheme + "://thumb/" + item.UID + verSuffix
	}
	return dto
}

// MARK: - 条目详情与文本编辑

// GetItem 按条目 ID 或 UID 返回检查器详情（含正文、Prompt 元数据、来源链接与组成员）。
func (s *Service) GetItem(ctx context.Context, idOrUID string) (ItemDetailDTO, error) {
	var out ItemDetailDTO
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		item, ok := findItem(st, idOrUID)
		if !ok {
			return fmt.Errorf("找不到条目: %s", idOrUID)
		}
		detail, err := s.buildDetail(st, item)
		if err != nil {
			return err
		}
		out = detail
		return nil
	})
	return out, err
}

// buildDetail 组装条目详情（含 Prompt 元数据、来源链接与组成员）。
func (s *Service) buildDetail(st *core.LibraryStore, item model.AssetItem) (ItemDetailDTO, error) {
	detail := ItemDetailDTO{ItemSummaryDTO: s.buildSummary(st, item)}
	detail.Note = item.Note
	detail.LocalFilePath = itemAbsPath(st, item)
	detail.RelativePath = item.RelativePath
	if m, ok := st.MountForItem(item); ok {
		detail.MountName = m.DisplayName
	}
	detail.OCRText = item.OCR.ExtractedText()
	detail.AISummary = item.AISummary
	detail.PostText = item.ExternalPostText
	detail.PostAuthor = strings.TrimSpace(item.ExternalAuthorName)
	if detail.PostAuthor == "" {
		detail.PostAuthor = strings.TrimSpace(item.ExternalAuthorHandle)
	}
	// 来源链接：只有 sources 方向（本条目衍生/提升/转存自哪些原始资料或收藏）
	if strings.TrimSpace(item.UID) != "" {
		sources, _, err := st.RelationsForUID(item.UID)
		if err != nil {
			return ItemDetailDTO{}, err
		}
		links := make([]RelationLinkDTO, 0, len(sources))
		for _, rel := range sources {
			link := RelationLinkDTO{UID: rel.ToUID, Kind: string(rel.Kind)}
			if src, ok := st.ItemByUID(rel.ToUID); ok {
				link.Title = model.DisplayTitleForGroup(model.ItemGroup{Cover: src, Members: []model.AssetItem{src}})
			}
			links = append(links, link)
		}
		detail.SourceLinks = links
	}
	if detail.SourceLinks == nil {
		detail.SourceLinks = []RelationLinkDTO{}
	}
	group, ok := st.GroupForItem(item.ID)
	if !ok {
		group = model.ItemGroup{Key: item.ID, Cover: item, Members: []model.AssetItem{item}}
	}
	members := make([]ItemSummaryDTO, 0, len(group.Members))
	for _, member := range group.Members {
		members = append(members, s.buildSummary(st, member))
	}
	detail.Members = members
	detail.Tags = groupTagsOrEmpty(group)
	detail.CanEditText = canEditText(st, item)
	return detail, nil
}

// canEditText 判断条目正文是否可直接编辑：挂载空间内的普通文件 + 文件夹可写。
func canEditText(st *core.LibraryStore, item model.AssetItem) bool {
	if item.RelativePath == "" || item.Space == model.ItemSpaceCollection {
		return false
	}
	m, ok := st.MountForItem(item)
	if !ok || m.State != model.MountStateOnline {
		return false
	}
	return m.Capability.CanWrite()
}

// ReadTextFile 读取条目文本文件的编辑基线（只读文件夹也允许读取用于只读查看）。
func (s *Service) ReadTextFile(ctx context.Context, itemID string) (EditableTextDTO, error) {
	var out EditableTextDTO
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		snap, err := st.ReadEditableTextItem(strings.TrimSpace(itemID))
		if err != nil {
			return err
		}
		out = editableTextDTO(strings.TrimSpace(itemID), snap)
		return nil
	})
	return out, err
}

// SaveTextFile 原子保存正文：写盘前复验三元组基线（MtimeNs 为精确十进制纳秒串），外部程序已改动时返回可识别的冲突错误。
func (s *Service) SaveTextFile(ctx context.Context, req SaveTextRequest) (EditableTextDTO, error) {
	var out EditableTextDTO
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		itemID := strings.TrimSpace(req.ItemID)
		rawMtime := strings.TrimSpace(req.Expected.MtimeNs)
		baseSize := req.Expected.Size
		baseSha := req.Expected.Sha256
		if baseSha == "" && req.BaseSha256 != "" {
			baseSize = req.BaseSize
			rawMtime = strings.TrimSpace(req.BaseMtimeNs)
			baseSha = req.BaseSha256
		}
		var mtimeNs int64
		if rawMtime != "" {
			parsed, parseErr := strconv.ParseInt(rawMtime, 10, 64)
			if parseErr != nil {
				return fmt.Errorf("文本保存基线时间戳格式无效（%q）: %w", rawMtime, parseErr)
			}
			mtimeNs = parsed
		}
		expected := libfs.TextFileSnapshot{Size: baseSize, MtimeNs: mtimeNs, Sha256: baseSha}
		_, snap, err := st.SaveEditableTextItem(itemID, req.Content, expected)
		if err != nil {
			if errors.Is(err, libfs.ErrExternalConflict) {
				// 明确可识别的冲突前缀，前端据此展示「文件已被外部修改」卡片
				return fmt.Errorf("conflict: %w", err)
			}
			return err
		}
		out = editableTextDTO(itemID, snap)
		s.notifyChanged("text:save")
		return nil
	})
	return out, err
}

func editableTextDTO(itemID string, snap libfs.TextFileSnapshot) EditableTextDTO {
	return EditableTextDTO{
		ItemID:  itemID,
		Content: snap.Content,
		Size:    snap.Size,
		MtimeNs: strconv.FormatInt(snap.MtimeNs, 10),
		Sha256:  snap.Sha256,
	}
}

// MARK: - 新建与编辑

// CreateNote 新建笔记：挂载内 Markdown / 当天日记 / 独立收藏夹笔记三条路径。
func (s *Service) CreateNote(ctx context.Context, req CreateNoteRequest) (ItemDetailDTO, error) {
	var out ItemDetailDTO
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		mountUID := strings.TrimSpace(req.MountUID)
		tags := normalizeTags(req.Tags)
		var item model.AssetItem
		if req.JournalToday && mountUID == "" {
			if inbox, ok := st.InboxMount(); ok {
				mountUID = inbox.UID
			}
		}
		if mountUID != "" && req.JournalToday {
			journalItem, _, err := st.OpenOrCreateJournalToday(mountUID, time.Time{})
			if err != nil {
				return err
			}
			item = journalItem
			// 修复 P1 #15：勾选「今天日记」时若用户已填写正文草稿，追加写入日记绝不静默丢弃
			if drafted := strings.TrimSpace(req.Body); drafted != "" {
				if snap, rErr := st.ReadEditableTextItem(item.ID); rErr == nil {
					nextContent := snap.Content
					if strings.TrimSpace(nextContent) != "" && !strings.HasSuffix(nextContent, "\n") {
						nextContent += "\n"
					}
					if strings.TrimSpace(nextContent) != "" {
						nextContent += "\n"
					}
					if title := strings.TrimSpace(req.Title); title != "" {
						nextContent += "## " + title + "\n\n"
					}
					nextContent += drafted + "\n"
					_, _, _ = st.SaveEditableTextItem(item.ID, nextContent, snap)
				}
			}
			for _, tag := range tags {
				if _, err := st.AddTagToItems([]string{item.ID}, tag); err != nil {
					return err
				}
			}
		} else if mountUID != "" {
			created, err := st.CreateMountMarkdown(mountUID, "", req.Title, req.Body, nil)
			if err != nil {
				return err
			}
			item = created
			// 逐个标签写入：AddTagToItems 一次只接受一个标签，不把多个标签拼成一条
			for _, tag := range tags {
				if _, err := st.AddTagToItems([]string{item.ID}, tag); err != nil {
					return err
				}
			}
		} else {
			created, err := st.CreateCollectionNote(req.Title, req.Body, "", tags)
			if err != nil {
				return err
			}
			item = created
		}
		stored, ok := st.ItemByID(item.ID)
		if !ok {
			return fmt.Errorf("笔记已创建，但条目索引未能刷新: %s", item.ID)
		}
		s.notifyChanged("create")
		detail, err := s.buildDetail(st, stored)
		if err != nil {
			return err
		}
		out = detail
		return nil
	})
	return out, err
}

// UpdateItemMeta 更新标题与备注（字段非 nil 才写，整组同步）。
func (s *Service) UpdateItemMeta(ctx context.Context, req UpdateItemMetaRequest) (ItemDetailDTO, error) {
	var out ItemDetailDTO
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		itemID := strings.TrimSpace(req.ItemID)
		if _, ok := findItem(st, itemID); !ok {
			return fmt.Errorf("找不到条目: %s", req.ItemID)
		}
		if req.Title != nil {
			st.UpdateGroupTitle(itemID, *req.Title)
		}
		if req.Note != nil {
			st.UpdateGroupNote(itemID, *req.Note)
		}
		stored, ok := findItem(st, itemID)
		if !ok {
			return fmt.Errorf("条目索引刷新失败: %s", itemID)
		}
		s.notifyChanged("meta")
		detail, err := s.buildDetail(st, stored)
		if err != nil {
			return err
		}
		out = detail
		return nil
	})
	return out, err
}

// AddTag 为多选条目（自动展开整组成员）批量追加同一个标签。
func (s *Service) AddTag(ctx context.Context, req BatchTagRequest) (BatchResultDTO, error) {
	var out BatchResultDTO
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		added, err := st.AddTagToItems(req.ItemIDs, req.Tag)
		if err != nil {
			return err
		}
		out.Affected = added
		out.Updated = added
		s.notifyChanged("tag")
		return nil
	})
	return out, err
}

// AddTagScopedToMount 仅对指定挂载文件夹内的单条条目追加标签，绝不跨挂载或收藏夹展开同组成员（防插件越权）。
func (s *Service) AddTagScopedToMount(ctx context.Context, mountUID, itemID, tag string) (BatchResultDTO, error) {
	var out BatchResultDTO
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		id := strings.TrimSpace(itemID)
		mUID := strings.TrimSpace(mountUID)
		it, ok := st.ItemByID(id)
		if !ok {
			return fmt.Errorf("找不到条目: %s", id)
		}
		if it.Space != model.ItemSpaceMount || !strings.EqualFold(it.MountUID, mUID) {
			return fmt.Errorf("条目不属于指定挂载文件夹 %s，已拒绝跨挂载写入", mUID)
		}
		added, err := st.AddTagSingleItem(it.ID, tag)
		if err != nil {
			return err
		}
		out.Affected = added
		out.Updated = added
		if added > 0 {
			s.notifyChanged("tag:add")
		}
		return nil
	})
	return out, err
}

// SetTierScopedToMount 仅对指定挂载文件夹内的单条条目切换精选/原始资料阶段，绝不跨挂载或收藏夹展开同组成员。
func (s *Service) SetTierScopedToMount(ctx context.Context, mountUID, itemID, tier string) (BatchResultDTO, error) {
	var out BatchResultDTO
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		id := strings.TrimSpace(itemID)
		mUID := strings.TrimSpace(mountUID)
		it, ok := st.ItemByID(id)
		if !ok {
			return fmt.Errorf("找不到条目: %s", id)
		}
		if it.Space != model.ItemSpaceMount || !strings.EqualFold(it.MountUID, mUID) {
			return fmt.Errorf("条目不属于指定挂载文件夹 %s，已拒绝跨挂载修改", mUID)
		}
		var parsed model.AssetTier
		switch strings.ToLower(strings.TrimSpace(tier)) {
		case "asset":
			parsed = model.AssetTierAsset
		case "source":
			parsed = model.AssetTierSource
		default:
			return fmt.Errorf("无效的内容阶段: %q（仅支持 asset / source）", tier)
		}
		if err := st.SetItemsAssetTier([]string{it.ID}, parsed); err != nil {
			return err
		}
		out.Affected = 1
		out.Updated = 1
		s.notifyChanged("tier:set")
		return nil
	})
	return out, err
}

// RemoveTag 从指定条目所在组内全部成员移除标签。
func (s *Service) RemoveTag(ctx context.Context, req RemoveTagRequest) (BatchResultDTO, error) {
	var out BatchResultDTO
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		itemID := strings.TrimSpace(req.ItemID)
		if _, ok := findItem(st, itemID); !ok {
			return fmt.Errorf("找不到条目: %s", req.ItemID)
		}
		st.RemoveTagFromGroup(itemID, req.Tag)
		out.Affected = len(st.GroupMemberIDs(itemID))
		out.Updated = out.Affected
		s.notifyChanged("tag")
		return nil
	})
	return out, err
}

// SetTier 批量切换资产 / 原始资料阶段（并锁定，重扫不再覆盖）。
func (s *Service) SetTier(ctx context.Context, req SetTierRequest) (BatchResultDTO, error) {
	var out BatchResultDTO
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		tier := model.AssetTier(strings.TrimSpace(req.Tier))
		if tier != model.AssetTierAsset && tier != model.AssetTierSource {
			return fmt.Errorf("无效的条目归属: %q（只允许 asset / source）", req.Tier)
		}
		if err := st.SetItemsAssetTier(req.ItemIDs, tier); err != nil {
			return err
		}
		out.Affected = len(req.ItemIDs)
		out.Updated = out.Affected
		s.notifyChanged("tier")
		return nil
	})
	return out, err
}

// MoveToMount 批量移动到另一个可写文件夹。
func (s *Service) MoveToMount(ctx context.Context, req MoveToMountRequest) (BatchResultDTO, error) {
	var out BatchResultDTO
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		moved, err := st.MoveItemsToMount(req.ItemIDs, strings.TrimSpace(req.TargetMountUID))
		if err != nil {
			return err
		}
		out.Affected = moved
		out.Updated = moved
		s.notifyChanged("move")
		return nil
	})
	return out, err
}

// MARK: - 删除与撤回

// DeleteItems 删除条目组；命中库内原文件时先返回待确认，仅当已存在精确匹配的待确认批次时 Confirmed=true 才会真正执行，
// 杜绝单次 Confirmed=true 请求绕过二次确认直接删文件。
func (s *Service) DeleteItems(ctx context.Context, req DeleteItemsRequest) (DeleteResultDTO, error) {
	var out DeleteResultDTO
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		if len(req.ItemIDs) == 0 {
			return errors.New("删除请求缺少条目 ID")
		}
		if req.Confirmed {
			pending := st.PendingInPlaceDelete
			if pending == nil || !pendingExactMatches(st, req.ItemIDs, pending) {
				out = DeleteResultDTO{
					Outcome: "failed",
					Message: "待确认删除批次不存在或与当前请求条目不匹配，请先发起删除并重新确认",
					CanUndo: st.HasUndoableDelete(),
				}
				return nil
			}
			pendingCount := pendingMemberCount(pending)
			if st.ConfirmPendingInPlaceDelete() == core.DeletePerformed {
				out = DeleteResultDTO{
					Outcome:      "performed",
					Message:      "已移入系统废纸篓（可撤回）",
					CanUndo:      st.HasUndoableDelete(),
					PendingCount: pendingCount,
				}
				s.notifyChanged("delete")
				return nil
			}
			out = DeleteResultDTO{
				Outcome: "failed",
				Message: "删除未执行：废纸篓不可用或索引写入失败，现场已保留",
				CanUndo: st.HasUndoableDelete(),
			}
			return nil
		}

		outcome := st.DeleteItemGroups(req.ItemIDs)
		switch outcome {
		case core.DeletePerformed:
			out = DeleteResultDTO{
				Outcome: "performed",
				Message: "已移入系统废纸篓（可撤回）",
				CanUndo: st.HasUndoableDelete(),
			}
			s.notifyChanged("delete")
			return nil
		case core.DeleteNeedsInPlaceConfirm:
			pending := st.PendingInPlaceDelete
			if pending == nil {
				out = DeleteResultDTO{Outcome: "failed", Message: "删除未执行：待确认信息缺失，请重试"}
				return nil
			}
			out = DeleteResultDTO{
				Outcome:      "needs_confirm",
				Message:      fmt.Sprintf("所选条目含库内原文件「%s」，确认后会移入系统废纸篓（可撤回）", pending.Title),
				PendingTitle: pending.Title,
				PendingCount: pendingMemberCount(pending),
				CanUndo:      st.HasUndoableDelete(),
			}
			return nil
		default:
			out = DeleteResultDTO{Outcome: "failed", Message: "删除未执行：只读保护、文件夹离线或索引写入失败，现场已保留"}
			return nil
		}
	})
	return out, err
}

// UndoDelete 撤回最近一次删除批次。
func (s *Service) UndoDelete(ctx context.Context) (UndoResultDTO, error) {
	var out UndoResultDTO
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		restored := st.UndoLastDelete()
		canUndo := st.HasUndoableDelete()
		if restored == nil {
			out = UndoResultDTO{Restored: false, CanUndo: canUndo, Message: "没有可撤回的删除"}
			return nil
		}
		out = UndoResultDTO{
			Restored: true,
			ItemID:   restored.ID,
			Title:    restored.Title,
			Message:  "已恢复「" + restored.Title + "」",
			CanUndo:  canUndo,
		}
		s.notifyChanged("undo")
		return nil
	})
	return out, err
}

// pendingExactMatches 双向精确比对展开后的请求条目集合与当前挂起待确认集合，防子集匹配或串批误删。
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

// MARK: - 打开与复制引用

// OpenItem 打开条目：默认 App / 访达 / 默认浏览器 / Quick Look。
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
		target := ""
		if absPath := itemAbsPath(st, item); absPath != "" {
			if info, err := os.Lstat(absPath); err == nil && info.Mode().IsRegular() {
				target = absPath
			}
		}
		isURL := false
		if target == "" {
			raw := strings.TrimSpace(item.SourceURL)
			if _, ok := model.ParseHTTPURL(raw); ok {
				target = raw
				isURL = true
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

// CopyRef 复制文件路径或 Markdown 引用到系统剪贴板。
func (s *Service) CopyRef(ctx context.Context, req CopyRefRequest) (CopyRefResponse, error) {
	var out CopyRefResponse
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		kind := strings.ToLower(strings.TrimSpace(req.Kind))
		if kind == "" {
			kind = "path"
		}
		item, ok := findItem(st, req.ItemID)
		if !ok {
			return fmt.Errorf("找不到条目: %s", req.ItemID)
		}
		absPath := itemAbsPath(st, item)
		var text string
		switch kind {
		case "path":
			text = absPath
			if text == "" {
				text = strings.TrimSpace(item.SourceURL)
			}
			if text == "" {
				return errors.New("该条目没有可复制的文件路径或链接")
			}
		case "markdown":
			text = formatMarkdownRef(item, absPath)
		default:
			return fmt.Errorf("无效的复制类型: %q（只允许 path / markdown）", req.Kind)
		}
		if s.clipboardWrite == nil {
			return errClipboardMissing
		}
		if err := s.clipboardWrite(text); err != nil {
			return fmt.Errorf("复制到剪贴板失败: %w", err)
		}
		out = CopyRefResponse{Text: text}
		return nil
	})
	return out, err
}

// formatMarkdownRef 生成可直接粘贴到 Obsidian 或 AI 对话的 Markdown 引用（本地文件用 file:// URI）。
func formatMarkdownRef(item model.AssetItem, absPath string) string {
	title := strings.TrimSpace(item.Title)
	if title == "" && absPath != "" {
		title = filepath.Base(absPath)
	}
	if title == "" {
		title = "未命名"
	}
	escapedTitle := escapeMarkdownLinkText(title)
	if absPath != "" {
		fileURL := fileURLForMarkdown(absPath)
		if item.Kind == model.AssetKindImage {
			return "![" + escapedTitle + "](" + fileURL + ")"
		}
		return "[" + escapedTitle + "](" + fileURL + ")"
	}
	if rawURL := strings.TrimSpace(item.SourceURL); rawURL != "" {
		safeURL := strings.ReplaceAll(strings.ReplaceAll(rawURL, "(", "%28"), ")", "%29")
		return "[" + escapedTitle + "](" + safeURL + ")"
	}
	return title
}

// escapeMarkdownLinkText 转义 Markdown 链接方括号文本中的特殊字符，保持单行可读。
func escapeMarkdownLinkText(title string) string {
	s := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(title, "\r", " "), "\n", " "))
	if s == "" {
		return "未命名"
	}
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "[", "\\[")
	s = strings.ReplaceAll(s, "]", "\\]")
	return s
}

// fileURLForMarkdown 把本地绝对路径编码为 Markdown 可用的 file:// URI（空格与括号均转义）。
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
	encoded = strings.ReplaceAll(encoded, "(", "%28")
	encoded = strings.ReplaceAll(encoded, ")", "%29")
	return encoded
}

// MARK: - 挂载

// AddMount 登记一个已存在的文件夹为挂载点（默认权限 read_write，默认归属 asset）。
func (s *Service) AddMount(ctx context.Context, req AddMountRequest) (MountDTO, error) {
	var out MountDTO
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		if strings.TrimSpace(req.DisplayName) == "" && strings.TrimSpace(req.Name) != "" {
			req.DisplayName = req.Name
		}
		opts, err := addMountOptions(req)
		if err != nil {
			return err
		}
		m, err := st.AddMount(req.Path, opts)
		if err != nil {
			return err
		}
		s.notifyChanged("mount:add")
		out = s.buildMountDTO(st, m)
		return nil
	})
	return out, err
}

// CreateWorkspaceMount 在 <数据目录>/workspaces/（或自选父目录）下新建工作区文件夹并立即挂载。
func (s *Service) CreateWorkspaceMount(ctx context.Context, req CreateWorkspaceRequest) (MountDTO, error) {
	var out MountDTO
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		dir, err := libfs.CreateWorkspaceDirectory(st.HubDataDir(), req.ParentDir, req.Name)
		if err != nil {
			return err
		}
		opts, err := addMountOptions(AddMountRequest{
			Path:        dir,
			DisplayName: req.DisplayName,
			DefaultTier: req.DefaultTier,
			Template:    req.Template,
			Capability:  req.Capability,
		})
		if err != nil {
			return err
		}
		if strings.TrimSpace(opts.DisplayName) == "" {
			opts.DisplayName = strings.TrimSpace(req.Name)
		}
		if opts.Template == "" {
			// 新建工作区默认按文档模板起步，内容推断会按实际文件比例自动切换
			opts.Template = model.MountTemplateDocs
		}
		m, err := st.AddMount(dir, opts)
		if err != nil {
			return err
		}
		s.notifyChanged("mount:add")
		out = s.buildMountDTO(st, m)
		return nil
	})
	return out, err
}

// UpdateMountCapability 只允许在「可写 / 只读」两档之间切换（014 界面减法）。
func (s *Service) UpdateMountCapability(ctx context.Context, mountUID, capability string) (MountDTO, error) {
	var out MountDTO
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		cap, err := parseCapability(capability)
		if err != nil {
			return err
		}
		if err := st.UpdateMountCapability(strings.TrimSpace(mountUID), cap); err != nil {
			return err
		}
		m, ok := st.MountByUID(strings.TrimSpace(mountUID))
		if !ok {
			return fmt.Errorf("找不到挂载文件夹: %s", mountUID)
		}
		s.notifyChanged("mount:update")
		out = s.buildMountDTO(st, m)
		return nil
	})
	return out, err
}

// RemoveMount 移除挂载点（只移除索引归属，绝不删除磁盘文件）。
func (s *Service) RemoveMount(ctx context.Context, mountUID string) error {
	return s.withStore(ctx, func(st *core.LibraryStore) error {
		if err := st.RemoveMount(strings.TrimSpace(mountUID)); err != nil {
			return err
		}
		s.notifyChanged("mount:remove")
		return nil
	})
}

// RescanMount 触发挂载扫描：注入异步实现时直接接线，否则回退同步 ReconcileMount。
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

// IngestDroppedFiles 受理拖入文件（接线到 core 的异步三段式收容）。
func (s *Service) IngestDroppedFiles(ctx context.Context, req DropFilesRequest) (BatchResultDTO, error) {
	var out BatchResultDTO
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		if s.dropIngest == nil {
			return errDropIngestMissing
		}
		paths := make([]string, 0, len(req.Paths))
		for _, p := range req.Paths {
			if trimmed := strings.TrimSpace(p); trimmed != "" {
				paths = append(paths, trimmed)
			}
		}
		if len(paths) == 0 {
			return errors.New("拖入请求缺少文件路径")
		}
		accepted, err := s.dropIngest(paths, strings.TrimSpace(req.TargetMountUID))
		if err != nil {
			return err
		}
		out.Affected = accepted
		out.Updated = accepted
		s.notifyChanged("ingest")
		return nil
	})
	return out, err
}

// buildMountDTO 组装挂载点投影（条目数按组卡去重）。
func (s *Service) buildMountDTO(st *core.LibraryStore, m model.Mount) MountDTO {
	items := st.Items()
	count := 0
	for _, g := range model.GroupItems(items) {
		if g.Cover.MountUID == m.UID && !isCollectionGroup(g) {
			count++
		}
	}
	return MountDTO{
		UID:        m.UID,
		Name:       m.DisplayName,
		RootPath:   m.RootPath,
		Kind:       string(m.Kind),
		Capability: string(m.Capability),
		State:      string(m.State),
		ItemCount:  count,
		ViewMode:   core.InferMountViewMode(m, items),
		IsSystem:   m.Kind != model.MountKindUser,
	}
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
	cap, err := parseCapability(req.Capability)
	if err != nil {
		return core.AddMountOptions{}, err
	}
	opts.Capability = cap
	return opts, nil
}

// parseCapability 只接受界面两档：read_write / read_only（空串交给 core 取默认 read_write）。
func parseCapability(raw string) (model.MountCapability, error) {
	switch model.MountCapability(strings.TrimSpace(raw)) {
	case "":
		return "", nil
	case model.MountCapabilityReadWrite:
		return model.MountCapabilityReadWrite, nil
	case model.MountCapabilityReadOnly:
		return model.MountCapabilityReadOnly, nil
	default:
		return "", fmt.Errorf("无效的挂载权限: %q（只允许 read_write / read_only）", raw)
	}
}

// MARK: - 文件夹树

// ListTreeNodes 基于已索引条目的相对路径在内存中构建最多 3 级内联目录树（零额外磁盘遍历）。
func (s *Service) ListTreeNodes(ctx context.Context, mountUID string) ([]TreeNodeDTO, error) {
	var out []TreeNodeDTO
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		out = buildTreeNodes(st.Items(), strings.TrimSpace(mountUID))
		return nil
	})
	return out, err
}

// treeNode 是构建期的目录节点（带父子索引与计数）。
type treeNode struct {
	path     string
	name     string
	depth    int
	files    int
	total    int
	children []*treeNode
}

// buildTreeNodes 把「挂载内相对路径」折叠成最多 3 级目录树：
// 只统计 mount 空间且带相对路径的条目；比第 3 级更深的文件折叠计入第 3 级节点的 fileCount，
// 根目录散落文件不生成节点（其数量可由挂载条目总数减去树内合计得出）。
func buildTreeNodes(items []model.AssetItem, mountUID string) []TreeNodeDTO {
	if mountUID == "" {
		return []TreeNodeDTO{}
	}
	roots := make([]*treeNode, 0)
	index := make(map[string]*treeNode)
	for _, item := range items {
		if !strings.EqualFold(item.MountUID, mountUID) {
			continue
		}
		if item.Space == model.ItemSpaceCollection || item.RelativePath == "" {
			continue
		}
		parts := strings.Split(strings.Trim(item.RelativePath, "/"), "/")
		if len(parts) < 2 {
			continue
		}
		depth := len(parts) - 1
		if depth > maxTreeDepth {
			depth = maxTreeDepth
		}
		var parent *treeNode
		for level := 1; level <= depth; level++ {
			pathKey := strings.Join(parts[:level], "/")
			node := index[pathKey]
			if node == nil {
				node = &treeNode{path: pathKey, name: parts[level-1], depth: level}
				index[pathKey] = node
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
	out := make([]TreeNodeDTO, 0, len(roots))
	for _, root := range roots {
		out = append(out, treeNodeToDTO(root))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// treeNodeToDTO 递归把构建期节点投影成 DTO（子节点按名称排序）。
func treeNodeToDTO(n *treeNode) TreeNodeDTO {
	dto := TreeNodeDTO{
		Path:       n.path,
		Name:       n.name,
		Depth:      n.depth,
		FileCount:  n.files,
		TotalCount: n.total,
	}
	if len(n.children) == 0 {
		return dto
	}
	children := make([]TreeNodeDTO, 0, len(n.children))
	for _, child := range n.children {
		children = append(children, treeNodeToDTO(child))
	}
	sort.SliceStable(children, func(i, j int) bool { return children[i].Name < children[j].Name })
	dto.Children = children
	return dto
}

// MARK: - 公共辅助

// findItem 按条目 ID 或稳定 UID 查找条目。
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

// itemAbsPath 返回条目真实文件绝对路径（无文件条目返回空串）。
func itemAbsPath(st *core.LibraryStore, item model.AssetItem) string {
	if abs := strings.TrimSpace(st.ItemAbsPath(item)); abs != "" {
		return abs
	}
	return strings.TrimSpace(item.LocalFilePath)
}

// isCollectionGroup 判断组卡是否属于收藏夹（Hub 模式严格以 space=collection 为准）。
func isCollectionGroup(group model.ItemGroup) bool {
	return group.Cover.Space == model.ItemSpaceCollection
}

// groupTagsOrEmpty 返回组内去重标签，空时给空切片（保证 JSON 是 [] 而不是 null）。
func groupTagsOrEmpty(group model.ItemGroup) []string {
	tags := groupTagList(group)
	if tags == nil {
		return []string{}
	}
	return tags
}

// groupTagList 汇总组内去重后的标签列表（按首次出现顺序）。
func groupTagList(group model.ItemGroup) []string {
	var tags []string
	seen := make(map[string]bool)
	for _, member := range group.Members {
		for _, tag := range member.Tags {
			if !seen[tag] {
				seen[tag] = true
				tags = append(tags, tag)
			}
		}
	}
	return tags
}

// normalizeTags 清洗前端传入的标签数组（去空白、去空串、去重）。
func normalizeTags(raw []string) []string {
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, tag := range raw {
		trimmed := strings.TrimSpace(tag)
		if trimmed == "" || seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}
	return out
}

// formatTime 以 RFC3339 输出时间；零值返回空串，避免前端显示 0001-01-01。
func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
