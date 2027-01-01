package facade

import (
	"assetry/internal/core"
	"assetry/internal/core/ai"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"context"
	"errors"
	"fmt"
	"github.com/egoist/mygo"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

type (
	SystemHooks struct {
		StartSnapshotDrag                     func([]string, float32, float32) (bool, error)
		OpenHandler                           func(string, string) error
		StartItemDrag                         func([]string, float32, float32) (bool, error)
		SaveDialogHandler                     func(string, string) (string, error)
		ClipboardWriter                       func(string) error
		ClipboardFileWriter                   func(string, model.AssetKind) error
		DropIngest                            func([]string, string) (int, error)
		RescanMount                           func(string) error
		OnStateChanged                        func(string)
		PickDirectoryHandler, PickFileHandler func(string) (string, error)
		WatchDocument                         func(string, string)
		TextFileSaved                         func(string, string, int64)
		GetBannerToast                        func() string
		GetDesktopIntegrationStatus           func() DesktopIntegrationStatusDTO
		SetOpenAtLogin                        func(bool) (DesktopIntegrationStatusDTO, error)
	}
	BackgroundHooks struct{ TriggerOCR, TriggerAISummary, TriggerEmbeddings, BeginAIActionLocal, EndAIActionLocal func() }
	BridgeHooks     struct {
		GetBridgeStatus func() BridgeStatusDTO
		ResolvePairing  func(bool) error
		RevokePairings  func() error
	}
	PreferenceHooks struct {
		GetPreferences  func() PreferencesDTO
		SavePreferences func(PreferencesDTO) (PreferencesDTO, error)
		SaveSmartViews  func([]SmartViewPresetDTO) ([]SmartViewPresetDTO, error)
	}
	PluginHooks struct {
		ListPlugins, RescanPlugins func() ([]PluginInfoDTO, error)
		EnablePlugin               func(string, []string) (PluginInfoDTO, error)
		DisablePlugin              func(string) (PluginInfoDTO, error)
		UninstallPlugin            func(string, bool) error
		SetMountPluginView         func(string, string) error
		GetMountPluginView         func(string) (string, error)
		SetPluginSlot              func(PluginSlotRequest) error
		SetOverlayToasts           func([]OverlayToastDTO) error
		SetOverlayTooltip          func(OverlayTooltipDTO) error
	}
	CaptureHooks struct {
		GetCaptureStatus, RestoreScreencaptureNow func() (CaptureStatusDTO, error)
		SetCaptureTakeover                        func(SetCaptureTakeoverRequest) (CaptureStatusDTO, error)
	}
	Options struct {
		Store      *core.LibraryStore
		RunOnMain  func(func())
		System     SystemHooks
		Background BackgroundHooks
		Bridge     BridgeHooks
		Preference PreferenceHooks
		Plugin     PluginHooks
		Capture    CaptureHooks
	}
	Service struct {
		displayDirs                                               []string
		store                                                     *core.LibraryStore
		runOnMain                                                 func(func())
		sys                                                       SystemHooks
		bg                                                        BackgroundHooks
		bridge                                                    BridgeHooks
		prefs                                                     PreferenceHooks
		plugins                                                   PluginHooks
		capture                                                   CaptureHooks
		bootstrapCacheValid, bootstrapCacheUndo, bootstrapCacheRO bool
		bootstrapCacheRev, searchCacheRev, detailCacheRev         int64
		bootstrapCacheHubDir                                      string
		bootstrapCacheResp                                        BootstrapResponse
		searchFastCache                                           map[searchFastKey]*searchCacheEntry
		searchFastKeys                                            []searchFastKey
		searchCache                                               map[string]*searchCacheEntry
		searchCacheKeys                                           []string
		detailCache                                               map[string]ItemDetailDTO
		mediaCache                                                *mediaFileCache
		aiActionMu                                                sync.Mutex
		aiActionSeq                                               atomic.Int64
		aiActionCancels                                           map[string]aiActionCancelEntry
	}
	aiActionCancelEntry struct {
		token  int64
		cancel context.CancelFunc
	}
	searchFastKey struct {
		scope, mountUID, relPath, platform, query, kindGroup, sortBy string
		createdAfter, createdBefore                                  int64
		scopePinned, assetsOnly                                      bool
	}
	searchPageKey    struct{ offset, limit int }
	searchCacheEntry struct {
		Groups                      []model.ItemGroup
		AvailableExts               []ExtCountDTO
		TopTags                     []TagCountDTO
		MatchIDs                    []int64
		matchIDsReady, hasFirstPage bool
		firstPageKey                searchPageKey
		firstPageResp               SearchResponse
		Pages                       map[searchPageKey]SearchResponse
	}
	AssetVersionDTO struct {
		VersionNum  int    `json:"versionNum"`
		SnapshotSHA string `json:"snapshotSha"`
		ContentKind string `json:"contentKind"`
		ByteSize    int64  `json:"byteSize"`
		Note        string `json:"note"`
		MimeType    string `json:"mimeType"`
		Ext         string `json:"ext"`
		CreatedAt   string `json:"createdAt"`
		MediaURL    string `json:"mediaUrl,omitempty"`
	}
	AssetTreeNodeDTO struct {
		ID            string            `json:"id"`
		ParentID      string            `json:"parentId"`
		NodeKind      string            `json:"nodeKind"`
		Name          string            `json:"name"`
		AssetKind     string            `json:"assetKind,omitempty"`
		ItemID        string            `json:"itemId,omitempty"`
		ItemUID       string            `json:"itemUid,omitempty"`
		SortOrder     int               `json:"sortOrder"`
		UsageHint     string            `json:"usageHint,omitempty"`
		PinnedVersion int               `json:"pinnedVersion,omitempty"`
		LatestVersion int               `json:"latestVersion,omitempty"`
		Offline       bool              `json:"offline,omitempty"`
		SourceLabel   string            `json:"sourceLabel,omitempty"`
		Versions      []AssetVersionDTO `json:"versions,omitempty"`
	}
	AssetTreeResponse struct {
		Nodes []AssetTreeNodeDTO `json:"nodes"`
	}
	AssetVersionsResponse struct {
		ItemID        string            `json:"itemId"`
		PinnedVersion int               `json:"pinnedVersion"`
		LatestVersion int               `json:"latestVersion"`
		Versions      []AssetVersionDTO `json:"versions"`
	}
	AssetVersionContentDTO struct {
		Version AssetVersionDTO `json:"version"`
		Text    string          `json:"text"`
	}
	CreateTreeBranchRequest struct {
		ParentID string `json:"parentId"`
		Name     string `json:"name"`
	}
	RenameTreeBranchRequest struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	MoveTreeNodeRequest struct {
		ID             string `json:"id"`
		TargetParentID string `json:"targetParentId"`
		BeforeID       string `json:"beforeId"`
	}
	CurateAssetRequest struct {
		ItemID    string `json:"itemId"`
		BranchID  string `json:"branchId"`
		UsageHint string `json:"usageHint"`
		Note      string `json:"note"`
	}
	CommitAssetVersionRequest struct {
		ItemID  string `json:"itemId"`
		Content string `json:"content"`
		Note    string `json:"note"`
	}
	PinAssetVersionRequest struct {
		ItemID     string `json:"itemId"`
		VersionNum int    `json:"versionNum"`
	}
	ReadAssetVersionRequest = PinAssetVersionRequest
	treeNode                struct {
		path, name          string
		depth, files, total int
		children            []*treeNode
	}
)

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
	defaultSearchLimit, maxSearchLimit, topTagLimit, maxSearchCacheEntries, maxDetailCacheEntries = 300, 1000, 12, 16, 128
	maxSmartViews, maxSmartViewNameRunes, defaultSimilarLimit, maxSimilarLimit                    = 100, 40, 12, 100
	mediaScheme                                                                                   = "assetry-media"
)

func NewService(opts Options) *Service {
	s := &Service{store: opts.Store, runOnMain: opts.RunOnMain, sys: opts.System, bg: opts.Background, bridge: opts.Bridge, prefs: opts.Preference, plugins: opts.Plugin, capture: opts.Capture, detailCacheRev: -1, mediaCache: newMediaFileCache()}
	pickDlg := func(dir bool, label string) func(string) (string, error) {
		return func(title string) (string, error) {
			paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: title, ButtonLabel: label, Directory: dir, CreateDirectories: dir})
			if err != nil || len(paths) == 0 {
				return "", err
			}
			return paths[0], nil
		}
	}
	when(s.runOnMain == nil, func() { s.runOnMain = mygo.RunOnMain })
	when(s.sys.OpenHandler == nil, func() { s.sys.OpenHandler = defaultOpenHandler })
	when(s.sys.ClipboardWriter == nil, func() { s.sys.ClipboardWriter = func(text string) error { mygo.Clipboard.WriteText(text); return nil } })
	when(s.sys.ClipboardFileWriter == nil, func() { s.sys.ClipboardFileWriter = WriteAssetToClipboard })
	when(s.sys.PickDirectoryHandler == nil, func() { s.sys.PickDirectoryHandler = pickDlg(true, "选择文件夹") })
	when(s.sys.PickFileHandler == nil, func() { s.sys.PickFileHandler = pickDlg(false, "选择文件") })
	when(s.sys.SaveDialogHandler == nil, func() {
		s.sys.SaveDialogHandler = func(title, def string) (string, error) {
			return mygo.Dialog.Save(mygo.SaveDialogOptions{Title: title, ButtonLabel: "导出", DefaultPath: def})
		}
	})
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
		return pick(isURL, mygo.Shell.OpenExternal, mygo.Shell.OpenPath)(target)
	}
}
func (s *Service) runMainSync(fn func() error) (err error) {
	var ran bool
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%w（%v）", errMainThreadUnavailable, r)
		} else if !ran {
			err = errMainThreadUnavailable
		}
	}()
	s.runOnMain(func() {
		ran = true
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("主线程执行异常：%v", r)
			}
		}()
		err = fn()
	})
	return err
}
func (s *Service) dispatchMain(ctx context.Context, fn func() error) error {
	if fn == nil {
		return nil
	}
	if ctx == nil || ctx.Done() == nil {
		return s.runMainSync(fn)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		done <- s.runMainSync(func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			return fn()
		})
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s *Service) withStore(ctx context.Context, fn func(*core.LibraryStore) error) error {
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
func (s *Service) mutateStore(ctx context.Context, reason string, fn func(*core.LibraryStore) error) error {
	return s.withStore(ctx, func(st *core.LibraryStore) error { return afterErr(fn(st), func() { s.notifyChanged(reason) }) })
}
func callStore[T any](s *Service, ctx context.Context, fn func(*core.LibraryStore) (T, error)) (T, error) {
	var out T
	return out, s.withStore(ctx, func(st *core.LibraryStore) error { v, e := fn(st); when(e == nil, func() { out = v }); return e })
}
func mutateStoreVal[T any](s *Service, ctx context.Context, reason string, fn func(*core.LibraryStore) (T, error)) (T, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (T, error) {
		v, err := fn(st)
		when(err == nil && reason != "", func() { s.notifyChanged(reason) })
		return v, err
	})
}
func callMain[T any](s *Service, ctx context.Context, fn func() (T, error)) (T, error) {
	var out T
	return out, s.dispatchMain(ctx, func() error { v, e := fn(); when(e == nil, func() { out = v }); return e })
}
func (s *Service) callHookNotify(ctx context.Context, reason, missing string, hasHook bool, fn func() error) error {
	return s.dispatchMain(ctx, func() error {
		if !hasHook {
			return errors.New(missing)
		}
		return afterErr(fn(), func() { when(reason != "", func() { s.notifyChanged(reason) }) })
	})
}
func callHookVal[T any](s *Service, ctx context.Context, reason, missing string, hasHook bool, fn func() (T, error)) (T, error) {
	return callMain(s, ctx, func() (T, error) {
		var zero T
		if !hasHook {
			return zero, errors.New(missing)
		}
		v, err := fn()
		when(err == nil && reason != "", func() { s.notifyChanged(reason) })
		return v, err
	})
}
func afterErr(err error, fn func()) error { when(err == nil, fn); return err }
func (s *Service) notifyChanged(reason string) {
	s.invalidateDetailCache()
	when(s.sys.OnStateChanged != nil, func() { s.sys.OnStateChanged(reason) })
}
func (s *Service) invalidateBootstrapCache() {
	s.bootstrapCacheValid = false
	s.invalidateDetailCache()
}
func (s *Service) invalidateDetailCache() { s.detailCacheRev = -1; clear(s.detailCache) }
func pick[T any](cond bool, a, b T) T {
	if cond {
		return a
	}
	return b
}
func when(cond bool, fn func()) {
	if cond {
		fn()
	}
}
func callIf(fn func()) { when(fn != nil, fn) }
func mapSlice[A, B any](in []A, fn func(A) B) []B {
	out := make([]B, len(in))
	for i, v := range in {
		out[i] = fn(v)
	}
	return out
}
func getHookVal[T any](s *Service, ctx context.Context, fn func() T) (T, error) {
	return callMain(s, ctx, func() (T, error) {
		var zero T
		if fn != nil {
			return fn(), nil
		}
		return zero, nil
	})
}
func getHookValErr[T any](s *Service, ctx context.Context, fn func() (T, error)) (T, error) {
	return callMain(s, ctx, func() (T, error) {
		var zero T
		if fn == nil {
			return zero, nil
		}
		return fn()
	})
}
func optHook(s *Service, ctx context.Context, has bool, fn func() error) error {
	return s.dispatchMain(ctx, func() error {
		if !has {
			return nil
		}
		return fn()
	})
}
func nonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
func nonNilSlice[T any](s []T) []T { return pick(s == nil, []T{}, s) }
func compareFoldASCII(a, b string) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		ca, cb := a[i], b[i]
		when(ca >= 'A' && ca <= 'Z', func() { ca |= 0x20 })
		when(cb >= 'A' && cb <= 'Z', func() { cb |= 0x20 })
		if ca != cb {
			return int(ca) - int(cb)
		}
	}
	return len(a) - len(b)
}
func (s *Service) GetBootstrap(ctx context.Context) (BootstrapResponse, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (BootstrapResponse, error) {
		rev, canUndo, ro, hubDir, banner := st.ReadRevision(), st.HasUndoableDelete(), st.IsLibraryReadOnly, st.HubDataDir(), ""
		when(s.sys.GetBannerToast != nil, func() { banner = strings.TrimSpace(s.sys.GetBannerToast()) })
		if s.bootstrapCacheValid && s.bootstrapCacheRev == rev && s.bootstrapCacheUndo == canUndo && s.bootstrapCacheRO == ro && s.bootstrapCacheHubDir == hubDir {
			resp := s.bootstrapCacheResp
			resp.BannerToast = banner
			return resp, nil
		}
		items, groups, mounts := st.ReadItemsView(), st.ReadGroupsView(), st.Mounts()
		counts, mountCounts, tagMap := CountsDTO{}, make(map[string]int, len(mounts)), make(map[string]int, 32)
		untaggedPreviews := make([]string, 0, 20)
		for i := range items {
			if st.IsScreenshotItem(items[i]) || st.IsCollectionBoundItem(items[i]) {
				continue
			}
			counts.All++
			for _, tag := range items[i].Tags {
				tagMap[tag]++
			}
		}
		for i := range groups {
			g := &groups[i]
			if isCollectionGroup(*g) || st.IsCollectionBoundItem(g.Cover) {
				counts.Collections++
				continue
			}
			mountCounts[g.Cover.MountUID]++
			if st.IsScreenshotItem(g.Cover) {
				continue
			}
			when(len(groupTagList(*g)) == 0, func() {
				counts.Untagged++
				if len(untaggedPreviews) < 20 && !g.Cover.FileHealth.Missing {
					dto := s.buildSummary(st, g.Cover)
					preview := dto.ThumbURL
					if preview == "" && g.Cover.Kind == model.AssetKindImage && g.Cover.SizeBytes > 0 && g.Cover.SizeBytes <= 256*1024 {
						preview = dto.MediaURL
					}
					if preview != "" {
						untaggedPreviews = append(untaggedPreviews, preview)
					}
				}
			})
			when(g.Cover.AssetTier == model.AssetTierAsset, func() { counts.Assets++ })
		}
		for _, tag := range st.UserTags() {
			if _, exists := tagMap[tag]; !exists {
				tagMap[tag] = 0
			}
		}
		tags := make([]TagCountDTO, 0, len(tagMap))
		for tag, cnt := range tagMap {
			tags = append(tags, TagCountDTO{Tag: tag, Count: cnt})
		}
		slices.SortFunc(tags, func(a, b TagCountDTO) int {
			return pick(a.Count != b.Count, b.Count-a.Count, compareFoldASCII(a.Tag, b.Tag))
		})
		mountDTOs := mapSlice(mounts, func(m model.Mount) MountDTO { return makeMountDTO(m, mountCounts[m.UID], items) })
		catalog, err := st.TagCatalog()
		if err != nil {
			return BootstrapResponse{}, err
		}
		out := BootstrapResponse{Catalog: catalog, HubDataDir: hubDir, IsReadOnly: ro, Counts: counts, UntaggedPreviews: untaggedPreviews, Mounts: mountDTOs, Tags: tags, CanUndoDelete: canUndo}
		s.bootstrapCacheValid, s.bootstrapCacheRev, s.bootstrapCacheUndo, s.bootstrapCacheRO, s.bootstrapCacheHubDir, s.bootstrapCacheResp = true, rev, canUndo, ro, hubDir, out
		out.BannerToast = banner
		return out, nil
	})
}
func (s *Service) PickDirectory(ctx context.Context, title string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return s.sys.PickDirectoryHandler(nonEmpty(strings.TrimSpace(title), "选择文件夹"))
}
func (s *Service) GetCorruptState(ctx context.Context) (CorruptStateDTO, error) {
	return callMain(s, ctx, func() (CorruptStateDTO, error) {
		if s.store == nil {
			return CorruptStateDTO{}, errNoStore
		}
		cs := s.store.CorruptState
		return CorruptStateDTO{IsActive: cs.IsActive, ErrorText: cs.ErrorText, LatestBackupPath: cs.LatestBackupPath, ReadOnlyMode: s.store.IsLibraryReadOnly}, nil
	})
}
func (s *Service) corruptAction(ctx context.Context, reason string, fn func() error) error {
	return s.dispatchMain(ctx, func() error {
		if s.store == nil {
			return errNoStore
		}
		return afterErr(fn(), func() { s.notifyChanged(reason) })
	})
}
func (s *Service) RecoverFromBackup(ctx context.Context) error {
	return s.corruptAction(ctx, "corrupt:recover", func() error {
		return pick(s.store.RestoreFromLatestBackup(), nil, errors.New(nonEmpty(s.store.CorruptState.ErrorText, "从备份恢复失败")))
	})
}
func (s *Service) OpenCorruptReadOnly(ctx context.Context) error {
	return s.corruptAction(ctx, "corrupt:readonly", func() error {
		return pick(s.store.OpenInReadOnlyProtection(), nil, errors.New("进入只读保护模式失败"))
	})
}
func (s *Service) GetBridgeStatus(ctx context.Context) (BridgeStatusDTO, error) {
	return getHookVal(s, ctx, s.bridge.GetBridgeStatus)
}
func (s *Service) ResolvePairing(ctx context.Context, req ResolvePairingRequest) error {
	return s.callHookNotify(ctx, "bridge:pairing", "本地桥接配对处理尚未接线", s.bridge.ResolvePairing != nil, func() error { return s.bridge.ResolvePairing(req.Approve) })
}
func (s *Service) RevokeAllPairings(ctx context.Context) error {
	return s.callHookNotify(ctx, "bridge:revoke", "本地桥接服务尚未接线", s.bridge.RevokePairings != nil, func() error { return s.bridge.RevokePairings() })
}
func (s *Service) GetPreferences(ctx context.Context) (PreferencesDTO, error) {
	return getHookVal(s, ctx, s.prefs.GetPreferences)
}
func (s *Service) SavePreferences(ctx context.Context, req PreferencesDTO) (PreferencesDTO, error) {
	return callHookVal(s, ctx, "prefs:save", "界面偏好保存尚未接线", s.prefs.SavePreferences != nil, func() (PreferencesDTO, error) { return s.prefs.SavePreferences(req) })
}
func (s *Service) SaveSmartViews(ctx context.Context, views []SmartViewPresetDTO) ([]SmartViewPresetDTO, error) {
	if err := validateSmartViews(views); err != nil {
		return nil, err
	}
	return callHookVal(s, ctx, "smartviews:save", "智能视图保存尚未接线", s.prefs.SaveSmartViews != nil, func() ([]SmartViewPresetDTO, error) {
		saved, err := s.prefs.SaveSmartViews(views)
		return normalizeSmartViewDTOs(saved), err
	})
}
func validateSmartViews(views []SmartViewPresetDTO) error {
	if len(views) > maxSmartViews {
		return fmt.Errorf("智能视图最多保存 %d 条，当前 %d 条，请先删除部分视图再保存", maxSmartViews, len(views))
	}
	seen := make(map[string]bool, len(views))
	for i, v := range views {
		id, name := strings.TrimSpace(v.ID), strings.TrimSpace(v.Name)
		switch {
		case id == "":
			return fmt.Errorf("第 %d 个智能视图缺少 id，无法保存", i+1)
		case seen[id]:
			return fmt.Errorf("智能视图 id 重复：%q，请去重后再保存", id)
		case name == "":
			return fmt.Errorf("第 %d 个智能视图名称不能为空", i+1)
		case utf8.RuneCountInString(name) > maxSmartViewNameRunes:
			return fmt.Errorf("智能视图名称「%s」超过 %d 字，请缩短后再保存", name, maxSmartViewNameRunes)
		}
		seen[id] = true
		if err := ai.ValidateDeterministicFilter(v.Query); err != nil && !parseDiscovery(v.Query, time.Now()).literal {
			return fmt.Errorf("智能视图「%s」：%w", name, err)
		}
		for _, fields := range [][]string{{v.Platform, v.KindGroup}, v.Exts, v.Tags} {
			if err := ai.ValidateDeterministicFields(fields); err != nil {
				return fmt.Errorf("智能视图「%s」：%w", name, err)
			}
		}
	}
	return nil
}
func normalizeSmartViewDTOs(views []SmartViewPresetDTO) []SmartViewPresetDTO {
	return mapSlice(views, func(v SmartViewPresetDTO) SmartViewPresetDTO {
		v.ID, v.Name, v.Query, v.Scope = strings.TrimSpace(v.ID), strings.TrimSpace(v.Name), strings.TrimSpace(v.Query), strings.TrimSpace(v.Scope)
		v.MountUID, v.Platform, v.RelPath, v.CreatedAt = strings.TrimSpace(v.MountUID), strings.TrimSpace(v.Platform), strings.Trim(strings.TrimSpace(v.RelPath), "/"), strings.TrimSpace(v.CreatedAt)
		v.Exts, v.Tags = nonNilSlice(v.Exts), nonNilSlice(v.Tags)
		return v
	})
}
func normalizePluginDTOs(in []PluginInfoDTO) []PluginInfoDTO {
	in = nonNilSlice(in)
	for i := range in {
		in[i].Permissions, in[i].GrantedPermissions, in[i].Warnings = nonNilSlice(in[i].Permissions), nonNilSlice(in[i].GrantedPermissions), nonNilSlice(in[i].Warnings)
		in[i].SidebarPages, in[i].MountViews, in[i].InspectorSections, in[i].NotchEntries = nonNilSlice(in[i].SidebarPages), nonNilSlice(in[i].MountViews), nonNilSlice(in[i].InspectorSections), nonNilSlice(in[i].NotchEntries)
	}
	return in
}
func (s *Service) ListPlugins(ctx context.Context) ([]PluginInfoDTO, error) {
	return callMain(s, ctx, func() ([]PluginInfoDTO, error) {
		if s.plugins.ListPlugins == nil {
			return []PluginInfoDTO{}, nil
		}
		list, err := s.plugins.ListPlugins()
		return normalizePluginDTOs(list), err
	})
}
func (s *Service) RescanPlugins(ctx context.Context) ([]PluginInfoDTO, error) {
	return callHookVal(s, ctx, "plugin:rescan", "插件重新扫描尚未接线", s.plugins.RescanPlugins != nil, func() ([]PluginInfoDTO, error) {
		list, err := s.plugins.RescanPlugins()
		return normalizePluginDTOs(list), err
	})
}
func reqPluginID(id, missing string) (string, error) {
	if id = strings.TrimSpace(id); id == "" {
		return "", errors.New(missing)
	}
	return id, nil
}
func callPluginVal(s *Service, ctx context.Context, reason, hookErr, id, idErr string, has bool, fn func(string) (PluginInfoDTO, error)) (PluginInfoDTO, error) {
	return callHookVal(s, ctx, reason, hookErr, has, func() (PluginInfoDTO, error) {
		k, err := reqPluginID(id, idErr)
		if err != nil {
			return PluginInfoDTO{}, err
		}
		return fn(k)
	})
}
func callPluginErr(s *Service, ctx context.Context, reason, hookErr, id, idErr string, has bool, fn func(string) error) error {
	return s.callHookNotify(ctx, reason, hookErr, has, func() error {
		k, err := reqPluginID(id, idErr)
		if err != nil {
			return err
		}
		return fn(k)
	})
}
func (s *Service) EnablePlugin(ctx context.Context, req EnablePluginRequest) (PluginInfoDTO, error) {
	return callPluginVal(s, ctx, "plugin:enable", "插件启用尚未接线", req.PluginID, "启用请求缺少 pluginId", s.plugins.EnablePlugin != nil, func(id string) (PluginInfoDTO, error) { return s.plugins.EnablePlugin(id, req.Permissions) })
}
func (s *Service) DisablePlugin(ctx context.Context, pluginID string) (PluginInfoDTO, error) {
	return callPluginVal(s, ctx, "plugin:disable", "插件停用尚未接线", pluginID, "停用请求缺少 pluginId", s.plugins.DisablePlugin != nil, func(id string) (PluginInfoDTO, error) { return s.plugins.DisablePlugin(id) })
}
func (s *Service) UninstallPlugin(ctx context.Context, req UninstallPluginRequest) error {
	return callPluginErr(s, ctx, "plugin:uninstall", "插件卸载尚未接线", req.PluginID, "卸载请求缺少 pluginId", s.plugins.UninstallPlugin != nil, func(id string) error { return s.plugins.UninstallPlugin(id, req.RemoveData) })
}
func (s *Service) SetMountPluginView(ctx context.Context, req SetMountPluginViewRequest) error {
	return callPluginErr(s, ctx, "", "挂载视图绑定尚未接线", req.MountUID, "绑定请求缺少 mountUid", s.plugins.SetMountPluginView != nil, func(uid string) error { return s.plugins.SetMountPluginView(uid, strings.TrimSpace(req.ViewKey)) })
}
func (s *Service) GetMountPluginView(ctx context.Context, mountUID string) (string, error) {
	return getHookValErr(s, ctx, func() (string, error) {
		if s.plugins.GetMountPluginView == nil {
			return "", nil
		}
		return s.plugins.GetMountPluginView(strings.TrimSpace(mountUID))
	})
}
func (s *Service) SetPluginSlot(ctx context.Context, req PluginSlotRequest) error {
	return optHook(s, ctx, s.plugins.SetPluginSlot != nil, func() error { return s.plugins.SetPluginSlot(req) })
}
func (s *Service) SetOverlayToasts(ctx context.Context, toasts []OverlayToastDTO) error {
	return optHook(s, ctx, s.plugins.SetOverlayToasts != nil, func() error { return s.plugins.SetOverlayToasts(toasts) })
}
func (s *Service) SetOverlayTooltip(ctx context.Context, tip OverlayTooltipDTO) error {
	return optHook(s, ctx, s.plugins.SetOverlayTooltip != nil, func() error { return s.plugins.SetOverlayTooltip(tip) })
}
func (s *Service) GetCaptureStatus(ctx context.Context) (CaptureStatusDTO, error) {
	return getHookValErr(s, ctx, s.capture.GetCaptureStatus)
}
func (s *Service) SetCaptureTakeover(ctx context.Context, req SetCaptureTakeoverRequest) (CaptureStatusDTO, error) {
	return callHookVal(s, ctx, "capture:set", "截屏接管尚未接线", s.capture.SetCaptureTakeover != nil, func() (CaptureStatusDTO, error) { return s.capture.SetCaptureTakeover(req) })
}
func (s *Service) RestoreScreencaptureNow(ctx context.Context) (CaptureStatusDTO, error) {
	return callHookVal(s, ctx, "capture:restore", "截屏还原尚未接线", s.capture.RestoreScreencaptureNow != nil, func() (CaptureStatusDTO, error) { return s.capture.RestoreScreencaptureNow() })
}
func (s *Service) GetDesktopIntegrationStatus(ctx context.Context) (DesktopIntegrationStatusDTO, error) {
	return callMain(s, ctx, func() (DesktopIntegrationStatusDTO, error) {
		var st DesktopIntegrationStatusDTO
		when(s.sys.GetDesktopIntegrationStatus != nil, func() { st = s.sys.GetDesktopIntegrationStatus() })
		st.Hotkeys = nonNilSlice(st.Hotkeys)
		return st, nil
	})
}
func (s *Service) SetOpenAtLogin(ctx context.Context, req SetOpenAtLoginRequest) (DesktopIntegrationStatusDTO, error) {
	return callMain(s, ctx, func() (DesktopIntegrationStatusDTO, error) {
		if s.sys.SetOpenAtLogin == nil {
			return DesktopIntegrationStatusDTO{Hotkeys: []HotkeyActionStatusDTO{}}, errors.New("开机自动启动尚未接线")
		}
		st, err := s.sys.SetOpenAtLogin(req.Enabled)
		st.Hotkeys = nonNilSlice(st.Hotkeys)
		when(err == nil, func() { s.notifyChanged("desktop:login-item") })
		return st, err
	})
}
func (s *Service) GetAISettings(ctx context.Context) (AISettingsResponse, error) {
	return callMain(s, ctx, func() (AISettingsResponse, error) {
		if s.store == nil {
			return AISettingsResponse{}, errNoStore
		}
		out := AISettingsResponse{Settings: s.store.AISettings(), Progress: s.store.AISummaryProgress()}
		if err := s.store.AISettingsLoadError(); err != nil {
			out.LoadWarning = err.Error()
		}
		return out, nil
	})
}
func (s *Service) SaveAISettings(ctx context.Context, req ai.AISettings) error {
	return s.corruptAction(ctx, "ai:settings", func() error { return afterErr(s.store.UpdateAISettings(req), func() { callIf(s.bg.TriggerAISummary) }) })
}
func withNetTimeout[T any](s *Service, ctx context.Context, d time.Duration, fn func(context.Context) (T, error)) (T, error) {
	var zero T
	if s.store == nil {
		return zero, errNoStore
	}
	netCtx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	return fn(netCtx)
}
func (s *Service) TestAIProvider(ctx context.Context, req TestAIProviderRequest) (string, error) {
	return withNetTimeout(s, ctx, 30*time.Second, func(c context.Context) (string, error) {
		return s.store.TestAIProvider(c, req.Provider, strings.TrimSpace(req.Model))
	})
}
func (s *Service) FetchAIModels(ctx context.Context, provider ai.AIProvider) ([]string, error) {
	return withNetTimeout(s, ctx, 30*time.Second, func(c context.Context) ([]string, error) { return s.store.FetchAIModels(c, provider) })
}
func (s *Service) RunAIRuleTrial(ctx context.Context, req AIRuleTrialRequest) (ai.AIRuleTrialResult, error) {
	job, err := callStore(s, ctx, func(st *core.LibraryStore) (ai.AIRuleTrialJob, error) {
		return st.PrepareAIRuleTrial(ai.AIRuleTrialInput{Rule: req.Rule, ItemID: strings.TrimSpace(req.ItemID)})
	})
	if err != nil {
		return ai.AIRuleTrialResult{}, err
	}
	return withNetTimeout(s, ctx, 60*time.Second, func(c context.Context) (ai.AIRuleTrialResult, error) { return s.store.RunAIRuleTrial(c, job) })
}
func (s *Service) ApplyAIRuleTrial(ctx context.Context, result ai.AIRuleTrialResult) error {
	return s.mutateStore(ctx, "ai:rule_apply", func(st *core.LibraryStore) error { return st.ApplyAIRuleTrial(result) })
}
func (s *Service) StartAISummaryBackfill(ctx context.Context) (BatchResultDTO, error) {
	return mutateStoreVal(s, ctx, "ai:backfill", func(st *core.LibraryStore) (BatchResultDTO, error) {
		prog, err := st.StartAISummaryBackfill()
		if err != nil {
			return BatchResultDTO{}, err
		}
		callIf(s.bg.TriggerAISummary)
		return BatchResultDTO{Affected: prog.Total, Updated: prog.Total, Message: fmt.Sprintf("已排队 %d 组收藏等待生成 AI 标题与概要", prog.Total)}, nil
	})
}
func (s *Service) GetRediscover(ctx context.Context, limit int) ([]ItemGroupDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) ([]ItemGroupDTO, error) {
		items := st.RediscoverItems(time.Now(), limit)
		kept := make([]model.AssetItem, 0, len(items))
		for _, it := range items {
			when(!st.IsCollectionBoundItem(it), func() { kept = append(kept, it) })
		}
		return nonNilSlice(s.buildGroupsForItems(st, kept)), nil
	})
}
func (s *Service) DismissRediscover(ctx context.Context, itemID string) error {
	return s.mutateStore(ctx, "triage:rediscover_dismiss", func(st *core.LibraryStore) error { return st.DismissRediscover(strings.TrimSpace(itemID), time.Now()) })
}
func (s *Service) GetAIProviderPresets(ctx context.Context) ([]AIProviderPresetDTO, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return mapSlice(ai.AIProviderPresets(), func(p ai.AIProviderPreset) AIProviderPresetDTO {
		return AIProviderPresetDTO{ID: p.ID, Name: p.Name, Kind: p.Kind, BaseURL: p.BaseURL, Description: p.Description, RequiresAPIKey: p.RequiresAPIKey}
	}), nil
}
func (s *Service) registerAIActionCancel(requestID string, cancel context.CancelFunc) (string, func()) {
	token := s.aiActionSeq.Add(1)
	key := nonEmpty(strings.TrimSpace(requestID), fmt.Sprintf("auto-%d", token))
	s.aiActionMu.Lock()
	when(s.aiActionCancels == nil, func() { s.aiActionCancels = make(map[string]aiActionCancelEntry) })
	prev := s.aiActionCancels[key]
	s.aiActionCancels[key] = aiActionCancelEntry{token: token, cancel: cancel}
	s.aiActionMu.Unlock()
	callIf(prev.cancel)
	return key, func() {
		s.aiActionMu.Lock()
		when(s.aiActionCancels[key].token == token, func() { delete(s.aiActionCancels, key) })
		s.aiActionMu.Unlock()
	}
}
func (s *Service) CancelAIAction(_ context.Context, requestID string) error {
	if s == nil {
		return nil
	}
	key, toCancel := strings.TrimSpace(requestID), []context.CancelFunc(nil)
	s.aiActionMu.Lock()
	for k, entry := range s.aiActionCancels {
		if key == "" || k == key {
			when(entry.cancel != nil, func() { toCancel = append(toCancel, entry.cancel) })
			delete(s.aiActionCancels, k)
		}
	}
	s.aiActionMu.Unlock()
	for _, fn := range toCancel {
		fn()
	}
	return nil
}
func (s *Service) RunAIAction(ctx context.Context, req RunAIActionRequest) (RunAIActionResponse, error) {
	action, itemID := strings.TrimSpace(req.Action), strings.TrimSpace(req.ItemID)
	if !ai.IsAIActionFeature(action) {
		return RunAIActionResponse{}, fmt.Errorf("未知的基础 AI 动作：%s（只支持 summarize、translate、key_points）", action)
	}
	if itemID == "" {
		return RunAIActionResponse{}, fmt.Errorf("执行 AI 动作缺少 itemId")
	}
	actionCtx, actionCancel := context.WithCancel(ctx)
	defer actionCancel()
	_, unregister := s.registerAIActionCancel(req.RequestID, actionCancel)
	defer unregister()
	type prepared struct {
		input core.AIActionInput
		cfg   ai.AIConfig
	}
	snap, err := callStore(s, actionCtx, func(st *core.LibraryStore) (prepared, error) {
		input, err := st.PrepareAIActionInput(itemID, req.Selection)
		if err != nil {
			return prepared{}, err
		}
		cfg, err := st.AIActionConfig(action)
		return prepared{input, cfg}, err
	})
	if err != nil {
		return RunAIActionResponse{}, err
	}
	if strings.TrimSpace(snap.input.Text) == "" {
		return RunAIActionResponse{}, fmt.Errorf("该条目没有可处理的文本：标题、正文、OCR 与备注都为空，无法执行 AI 动作")
	}
	if ai.IsLoopbackBaseURL(snap.cfg.BaseURL) && s.bg.BeginAIActionLocal != nil {
		s.bg.BeginAIActionLocal()
		if s.bg.EndAIActionLocal != nil {
			defer s.bg.EndAIActionLocal()
		}
	}
	res, err := withNetTimeout(s, actionCtx, 120*time.Second, func(c context.Context) (ai.AIActionResult, error) {
		return s.store.RunAIActionWithConfig(c, snap.cfg, action, snap.input.Text, strings.TrimSpace(req.TargetLang))
	})
	if err != nil {
		return RunAIActionResponse{}, err
	}
	return RunAIActionResponse{Output: res.Output, Model: res.Model, Action: res.Action, CurrentNote: snap.input.CurrentNote}, nil
}
func (s *Service) reloadDetail(st *core.LibraryStore, id, msg string, useFind bool) (ItemDetailDTO, error) {
	item, ok := pick(useFind, findItem, func(st *core.LibraryStore, k string) (model.AssetItem, bool) { return st.ItemByID(k) })(st, id)
	if !ok {
		return ItemDetailDTO{}, fmt.Errorf("%s: %s", msg, id)
	}
	return s.buildDetail(st, item)
}
func (s *Service) ApplyAIActionNote(ctx context.Context, req ApplyAIActionNoteRequest) (ItemDetailDTO, error) {
	return mutateStoreVal(s, ctx, "ai:action_note", func(st *core.LibraryStore) (ItemDetailDTO, error) {
		id := strings.TrimSpace(req.ItemID)
		if err := st.ApplyAIActionNote(id, req.Content, req.ExpectedNote); err != nil {
			return ItemDetailDTO{}, err
		}
		return s.reloadDetail(st, id, "备注已写入，但条目索引刷新失败", true)
	})
}
func (s *Service) SaveAIActionMarkdown(ctx context.Context, req SaveAIActionMarkdownRequest) (ItemDetailDTO, error) {
	return mutateStoreVal(s, ctx, "ai:action_markdown", func(st *core.LibraryStore) (ItemDetailDTO, error) {
		created, err := st.SaveAIActionMarkdown(strings.TrimSpace(req.ItemID), strings.TrimSpace(req.Title), req.Content, strings.TrimSpace(req.TargetMountUID))
		if err != nil {
			return ItemDetailDTO{}, err
		}
		return s.reloadDetail(st, created.ID, "派生 Markdown 已创建，但条目索引刷新失败", false)
	})
}
func (s *Service) triggerEmbeddingsNow() { callIf(s.bg.TriggerEmbeddings) }
func (s *Service) GetSimilarItems(ctx context.Context, req SimilarItemsRequest) ([]ItemGroupDTO, error) {
	itemID := strings.TrimSpace(req.ItemID)
	if itemID == "" {
		return nil, fmt.Errorf("相似素材请求缺少 itemId")
	}
	switch strings.ToLower(strings.TrimSpace(req.Space)) {
	case "", "auto", core.EmbeddingSpaceText, core.EmbeddingSpaceImage:
	default:
		return nil, fmt.Errorf("无效的相似空间: %q（只允许 auto / text / image）", req.Space)
	}
	return callStore(s, ctx, func(st *core.LibraryStore) ([]ItemGroupDTO, error) {
		item, ok := findItem(st, itemID)
		if !ok {
			return nil, fmt.Errorf("找不到条目: %s", req.ItemID)
		}
		if st.IsScreenshotItem(item) {
			return []ItemGroupDTO{}, nil
		}
		limit, targetKey := pick(req.Limit > 0, min(req.Limit, maxSimilarLimit), defaultSimilarLimit), ""
		if g, ok := st.GroupForItem(item.ID); ok {
			targetKey = g.Key
		}
		var items []model.AssetItem
		for _, hit := range st.SimilarItems(item.ID, req.Space, limit*3) {
			if cand, ok := st.ItemByID(hit.ID); ok && st.IsCollectionBoundItem(cand) == st.IsCollectionBoundItem(item) {
				if g, ok := st.GroupForItem(cand.ID); targetKey == "" || !ok || g.Key != targetKey {
					items = append(items, cand)
				}
			}
		}
		groups := nonNilSlice(s.buildGroupsForItems(st, items))
		return groups[:min(len(groups), limit)], nil
	})
}
func (s *Service) GetEmbeddingStatus(ctx context.Context) (EmbeddingStatusDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (EmbeddingStatusDTO, error) {
		e := st.EmbeddingStatus()
		return EmbeddingStatusDTO{TextModel: e.TextModel, ImageModel: e.ImageModel, Indexed: e.Indexed, Total: e.Total, Running: e.Running, LastError: e.LastError}, nil
	})
}
func (s *Service) RebuildEmbeddings(ctx context.Context) error {
	return s.mutateStore(ctx, "embeddings:rebuild", func(st *core.LibraryStore) error { return afterErr(st.RebuildEmbeddings(), s.triggerEmbeddingsNow) })
}
func toAssetVersionDTO(v model.AssetVersion) AssetVersionDTO {
	return AssetVersionDTO{VersionNum: v.VersionNum, SnapshotSHA: v.SnapshotSHA, ContentKind: v.ContentKind, ByteSize: v.ByteSize, Note: v.Note, MimeType: v.MimeType, Ext: v.Ext, CreatedAt: formatTime(v.CreatedAt), MediaURL: pick(v.ContentKind == "image" && v.SnapshotSHA != "", "assetry-media://snapshot/"+v.SnapshotSHA, "")}
}
func toAssetVersionDTOs(vs []model.AssetVersion) []AssetVersionDTO {
	return mapSlice(vs, toAssetVersionDTO)
}
func (s *Service) GetAssetTree(ctx context.Context) (AssetTreeResponse, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (AssetTreeResponse, error) {
		state, err := st.GetAssetTree()
		if err != nil {
			return AssetTreeResponse{Nodes: []AssetTreeNodeDTO{}}, err
		}
		return AssetTreeResponse{Nodes: mapSlice(state.Nodes, func(n model.AssetTreeNode) AssetTreeNodeDTO {
			dto := AssetTreeNodeDTO{ID: n.ID, ParentID: n.ParentID, NodeKind: n.NodeKind, Name: n.Name, AssetKind: n.AssetKind, ItemID: n.ItemID, ItemUID: n.ItemUID, SortOrder: n.SortOrder, UsageHint: n.UsageHint, PinnedVersion: n.PinnedVersion, LatestVersion: n.LatestVersion, Offline: n.Offline, SourceLabel: n.SourceLabel}
			when(len(n.Versions) > 0, func() { dto.Versions = toAssetVersionDTOs(n.Versions) })
			return dto
		})}, nil
	})
}
func (s *Service) CreateTreeBranch(ctx context.Context, req CreateTreeBranchRequest) (AssetTreeNodeDTO, error) {
	return mutateStoreVal(s, ctx, "tree", func(st *core.LibraryStore) (AssetTreeNodeDTO, error) {
		b, err := st.CreateTreeBranch(req.ParentID, req.Name)
		return AssetTreeNodeDTO{ID: b.ID, ParentID: b.ParentID, NodeKind: "branch", Name: b.Name, SortOrder: b.SortOrder}, err
	})
}
func (s *Service) RenameTreeBranch(ctx context.Context, req RenameTreeBranchRequest) error {
	return s.mutateStore(ctx, "tree", func(st *core.LibraryStore) error { return st.RenameTreeBranch(req.ID, req.Name) })
}
func (s *Service) DeleteTreeBranch(ctx context.Context, branchID string) error {
	return s.mutateStore(ctx, "tree", func(st *core.LibraryStore) error { return st.DeleteTreeBranch(branchID) })
}
func (s *Service) MoveTreeNode(ctx context.Context, req MoveTreeNodeRequest) error {
	return s.mutateStore(ctx, "tree", func(st *core.LibraryStore) error { return st.MoveTreeNode(req.ID, req.TargetParentID, req.BeforeID) })
}
func (s *Service) CurateAsset(ctx context.Context, req CurateAssetRequest) (AssetVersionDTO, error) {
	return mutateStoreVal(s, ctx, "tree", func(st *core.LibraryStore) (AssetVersionDTO, error) {
		v, err := st.CurateAsset(req.ItemID, req.BranchID, req.UsageHint, req.Note)
		return toAssetVersionDTO(v), err
	})
}
func (s *Service) CommitAssetVersion(ctx context.Context, req CommitAssetVersionRequest) (AssetVersionDTO, error) {
	return mutateStoreVal(s, ctx, "tree", func(st *core.LibraryStore) (AssetVersionDTO, error) {
		v, err := st.CommitAssetVersion(req.ItemID, req.Content, req.Note)
		return toAssetVersionDTO(v), err
	})
}
func (s *Service) SetAssetPinnedVersion(ctx context.Context, req PinAssetVersionRequest) error {
	if req.VersionNum > 0 {
		if _, err := s.ReadAssetVersionContent(ctx, req); err != nil {
			return err
		}
	}
	return s.mutateStore(ctx, "tree", func(st *core.LibraryStore) error { return st.SetAssetPinnedVersion(req.ItemID, req.VersionNum) })
}
func (s *Service) RetireTreeAsset(ctx context.Context, itemID string) error {
	return s.mutateStore(ctx, "tree", func(st *core.LibraryStore) error { return st.RetireTreeAsset(strings.TrimSpace(itemID)) })
}
func (s *Service) GetAssetVersions(ctx context.Context, itemID string) (AssetVersionsResponse, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (AssetVersionsResponse, error) {
		versions, pinned, err := st.GetAssetVersions(itemID)
		if err != nil {
			return AssetVersionsResponse{ItemID: strings.TrimSpace(itemID), Versions: []AssetVersionDTO{}}, err
		}
		latest := 0
		when(len(versions) > 0, func() { latest = versions[len(versions)-1].VersionNum })
		return AssetVersionsResponse{ItemID: strings.TrimSpace(itemID), PinnedVersion: pinned, LatestVersion: latest, Versions: toAssetVersionDTOs(versions)}, nil
	})
}
func (s *Service) ReadAssetVersionContent(ctx context.Context, req ReadAssetVersionRequest) (AssetVersionContentDTO, error) {
	src, err := callStore(s, ctx, func(st *core.LibraryStore) (displayFile, error) {
		v, err := st.ResolveAssetVersion(req.ItemID, req.VersionNum)
		if err != nil {
			return displayFile{}, err
		}
		return displayFile{loc: *st.CurrentLocation, version: v}, nil
	})
	if err != nil {
		return AssetVersionContentDTO{}, err
	}
	text, err := core.ReadSnapshotText(src.loc, src.version)
	if err != nil {
		return AssetVersionContentDTO{}, err
	}
	return AssetVersionContentDTO{Version: toAssetVersionDTO(src.version), Text: text}, nil
}
func (s *Service) addMountWithReq(st *core.LibraryStore, req AddMountRequest) (MountDTO, error) {
	req.DisplayName = nonEmpty(strings.TrimSpace(req.DisplayName), strings.TrimSpace(req.Name))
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
	if s.sys.RescanMount != nil {
		_ = s.sys.RescanMount(m.UID)
	} else {
		_, _ = st.ReconcileMount(m.UID)
	}
	return s.buildMountDTO(st, m), nil
}
func (s *Service) AddMount(ctx context.Context, req AddMountRequest) (MountDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (MountDTO, error) { return s.addMountWithReq(st, req) })
}
func (s *Service) CreateWorkspaceMount(ctx context.Context, req CreateWorkspaceRequest) (MountDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (MountDTO, error) {
		dir, err := libfs.CreateWorkspaceDirectory(st.HubDataDir(), req.ParentDir, req.Name)
		if err != nil {
			return MountDTO{}, err
		}
		return s.addMountWithReq(st, AddMountRequest{Path: dir, DisplayName: nonEmpty(strings.TrimSpace(req.DisplayName), strings.TrimSpace(req.Name)), DefaultTier: req.DefaultTier, Template: nonEmpty(strings.TrimSpace(req.Template), string(model.MountTemplateGallery)), Capability: req.Capability})
	})
}
func (s *Service) UpdateMountCapability(ctx context.Context, mountUID, capability string) (MountDTO, error) {
	return mutateStoreVal(s, ctx, "mount:update", func(st *core.LibraryStore) (MountDTO, error) {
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
		return s.buildMountDTO(st, m), nil
	})
}
func (s *Service) RenameMount(ctx context.Context, req RenameMountRequest) (MountDTO, error) {
	return mutateStoreVal(s, ctx, "mount:rename", func(st *core.LibraryStore) (MountDTO, error) {
		uid := strings.TrimSpace(req.MountUID)
		if err := st.RenameMount(uid, req.Name); err != nil {
			return MountDTO{}, err
		}
		m, ok := st.MountByUID(uid)
		if !ok {
			return MountDTO{}, fmt.Errorf("找不到挂载文件夹: %s", uid)
		}
		s.invalidateBootstrapCache()
		return s.buildMountDTO(st, m), nil
	})
}
func (s *Service) UpdateMountProps(ctx context.Context, req UpdateMountPropsRequest) (MountDTO, error) {
	return mutateStoreVal(s, ctx, "mount:update", func(st *core.LibraryStore) (MountDTO, error) {
		uid := strings.TrimSpace(req.MountUID)
		if name := strings.TrimSpace(req.Name); name != "" {
			if m, ok := st.MountByUID(uid); ok && m.DisplayName != name {
				if err := st.RenameMount(uid, name); err != nil {
					return MountDTO{}, err
				}
			}
		}
		if strings.TrimSpace(req.Capability) != "" {
			capVal, err := parseCapability(req.Capability)
			if err != nil {
				return MountDTO{}, err
			}
			if err := st.UpdateMountCapability(uid, capVal); err != nil {
				return MountDTO{}, err
			}
		}
		if rawTmpl := strings.TrimSpace(req.Template); rawTmpl != "" {
			tmpl := model.MountTemplate(rawTmpl)
			if !tmpl.Valid() {
				return MountDTO{}, fmt.Errorf("无效的工作台模板: %q", rawTmpl)
			}
			if err := st.UpdateMountTemplate(uid, tmpl); err != nil {
				return MountDTO{}, err
			}
		}
		m, ok := st.MountByUID(uid)
		if !ok {
			return MountDTO{}, fmt.Errorf("找不到挂载文件夹: %s", uid)
		}
		s.invalidateBootstrapCache()
		return s.buildMountDTO(st, m), nil
	})
}
func (s *Service) DissolveMount(ctx context.Context, req DissolveMountRequest) (DissolveMountResponse, error) {
	return mutateStoreVal(s, ctx, "mount:dissolve", func(st *core.LibraryStore) (DissolveMountResponse, error) {
		moved, err := st.DissolveMount(strings.TrimSpace(req.MountUID), req.RemoveItems)
		if err != nil {
			return DissolveMountResponse{}, err
		}
		s.invalidateBootstrapCache()
		msg := "已解散分组并移除内容记录，磁盘原文件未改动"
		if !req.RemoveItems {
			if moved > 0 {
				msg = fmt.Sprintf("已解散分组，%d 项内容已保留在「全部」中", moved)
			} else {
				msg = "已解散空分组"
			}
		}
		return DissolveMountResponse{Moved: moved, RemoveItems: req.RemoveItems, Message: msg}, nil
	})
}
func (s *Service) RemoveMount(ctx context.Context, mountUID string) error {
	return s.mutateStore(ctx, "mount:remove", func(st *core.LibraryStore) error {
		return afterErr(st.RemoveMount(strings.TrimSpace(mountUID)), s.invalidateBootstrapCache)
	})
}
func (s *Service) RescanMount(ctx context.Context, mountUID string) error {
	return s.withStore(ctx, func(st *core.LibraryStore) error {
		uid := strings.TrimSpace(mountUID)
		if uid == "" {
			return errors.New("扫描请求缺少挂载 UID")
		}
		if s.sys.RescanMount != nil {
			return s.sys.RescanMount(uid)
		}
		_, err := st.ReconcileMount(uid)
		return afterErr(err, func() { s.notifyChanged("mount:rescan") })
	})
}
func (s *Service) IngestDroppedFiles(ctx context.Context, req DropFilesRequest) (BatchResultDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (BatchResultDTO, error) {
		if s.sys.DropIngest == nil {
			return BatchResultDTO{}, errDropIngestMissing
		}
		paths := normalizeTags(req.Paths)
		if len(paths) == 0 {
			return BatchResultDTO{}, errors.New("拖入请求缺少文件路径")
		}
		n, err := s.sys.DropIngest(paths, strings.TrimSpace(req.TargetMountUID))
		when(err == nil, func() { s.notifyChanged("ingest"); s.triggerEmbeddingsNow() })
		return BatchResultDTO{Affected: n, Updated: n}, err
	})
}
func makeMountDTO(m model.Mount, count int, items []model.AssetItem) MountDTO {
	return MountDTO{UID: m.UID, Name: m.DisplayName, RootPath: m.RootPath, Kind: string(m.Kind), Capability: string(m.Capability), State: string(m.State), ItemCount: count, ViewMode: core.InferMountViewMode(m, items), IsSystem: core.IsBuiltinMountKind(m.Kind), Hidden: isMountHiddenInFolders(m.Kind)}
}

// isMountHiddenInFolders 标记不进资产库「文件夹」列表的内置目录：
// 「全部」（system_inbox，物理目录 files/）与截屏（system_screenshots）各有独立入口。
func isMountHiddenInFolders(kind model.MountKind) bool {
	return kind == model.MountKindSystemInbox || kind == model.MountKindSystemScreenshots
}
func (s *Service) buildMountDTO(st *core.LibraryStore, m model.Mount) MountDTO {
	items, count := st.ReadItemsView(), 0
	for _, g := range st.ReadGroupsView() {
		when(g.Cover.MountUID == m.UID && !isCollectionGroup(g) && !st.IsCollectionBoundItem(g.Cover), func() { count++ })
	}
	return makeMountDTO(m, count, items)
}
func addMountOptions(req AddMountRequest) (core.AddMountOptions, error) {
	opts := core.AddMountOptions{DisplayName: strings.TrimSpace(req.DisplayName), DefaultTier: model.MountDefaultTier(strings.TrimSpace(req.DefaultTier)), Template: model.MountTemplate(strings.TrimSpace(req.Template))}
	if opts.DefaultTier != "" && !opts.DefaultTier.Valid() {
		return core.AddMountOptions{}, fmt.Errorf("无效的文件夹默认归属: %q", req.DefaultTier)
	}
	if opts.Template != "" && !opts.Template.Valid() {
		return core.AddMountOptions{}, fmt.Errorf("无效的工作台模板: %q", req.Template)
	}
	var err error
	opts.Capability, err = parseCapability(req.Capability)
	return opts, err
}
func parseCapability(raw string) (model.MountCapability, error) {
	switch c := model.MountCapability(strings.TrimSpace(raw)); c {
	case "", model.MountCapabilityReadWrite, model.MountCapabilityReadOnly:
		return c, nil
	default:
		return "", fmt.Errorf("无效的挂载权限: %q（只允许 read_write / read_only）", raw)
	}
}
func (s *Service) ListTreeNodes(ctx context.Context, mountUID string) ([]TreeNodeDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) ([]TreeNodeDTO, error) {
		return buildTreeNodes(st.ReadItemsView(), strings.TrimSpace(mountUID)), nil
	})
}
func buildTreeNodes(items []model.AssetItem, mountUID string) []TreeNodeDTO {
	if mountUID == "" {
		return []TreeNodeDTO{}
	}
	var roots []*treeNode
	index := map[string]*treeNode{}
	for _, item := range items {
		if !strings.EqualFold(item.MountUID, mountUID) || item.Space == model.ItemSpaceCollection || item.RelativePath == "" {
			continue
		}
		parts := strings.Split(strings.Trim(item.RelativePath, "/"), "/")
		if len(parts) < 2 {
			continue
		}
		var parent *treeNode
		for level := 1; level <= len(parts)-1; level++ {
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
		when(parent != nil, func() { parent.files++ })
	}
	return treeNodesToDTO(roots)
}
func treeNodesToDTO(nodes []*treeNode) []TreeNodeDTO {
	out := mapSlice(nodes, func(n *treeNode) TreeNodeDTO {
		dto := TreeNodeDTO{Path: n.path, Name: n.name, Depth: n.depth, FileCount: n.files, TotalCount: n.total, Children: treeNodesToDTO(n.children)}
		return dto
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
func findItem(st *core.LibraryStore, idOrUID string) (model.AssetItem, bool) {
	if key := strings.TrimSpace(idOrUID); key != "" {
		if item, ok := st.ItemByID(key); ok {
			return item, true
		}
		return st.ItemByUID(key)
	}
	return model.AssetItem{}, false
}
func itemAbsPath(st *core.LibraryStore, item model.AssetItem) string {
	return nonEmpty(strings.TrimSpace(st.ItemAbsPath(item)), strings.TrimSpace(item.LocalFilePath))
}
func isCollectionGroup(g model.ItemGroup) bool    { return g.Cover.Space == model.ItemSpaceCollection }
func groupTagsOrEmpty(g model.ItemGroup) []string { return nonNilSlice(groupTagList(g)) }
func groupTagList(g model.ItemGroup) []string {
	var tags []string
	seen := map[string]bool{}
	for _, m := range g.Members {
		for _, t := range m.Tags {
			when(!seen[t], func() { seen[t] = true; tags = append(tags, t) })
		}
	}
	return tags
}
func normalizeTags(raw []string) []string {
	out, seen := make([]string, 0, len(raw)), make(map[string]bool, len(raw))
	for _, tag := range raw {
		if t := strings.TrimSpace(tag); t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out
}
func formatTime(t time.Time) string { return pick(t.IsZero(), "", t.UTC().Format(time.RFC3339)) }
func (s *Service) RelocateMount(ctx context.Context, req RelocateMountRequest) (MountDTO, error) {
	return mutateStoreVal(s, ctx, "mount:relocate", func(st *core.LibraryStore) (MountDTO, error) {
		m, err := st.RelocateMount(strings.TrimSpace(req.MountUID), strings.TrimSpace(req.NewPath))
		if err != nil {
			return MountDTO{}, err
		}
		s.invalidateBootstrapCache()
		return s.buildMountDTO(st, m), nil
	})
}
func (s *Service) MigrateHubDataDir(ctx context.Context, newDir string) (string, error) {
	target := strings.TrimSpace(newDir)
	if target == "" {
		picked, err := s.sys.PickDirectoryHandler("选择新的 assetry 数据目录（须为空目录）")
		if err != nil || strings.TrimSpace(picked) == "" {
			return "", err
		}
		target = picked
	}
	return mutateStoreVal(s, ctx, "hub:migrate", func(st *core.LibraryStore) (string, error) { return st.HubDataDir(), st.MigrateHubDataDir(target) })
}
