package facade

import (
	"assetry/internal/core"
	"assetry/internal/core/model"
	"context"
	"errors"
	"fmt"
	"github.com/egoist/mygo"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

type (
	SystemHooks struct {
		OpenHandler                           func(string, string) error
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
		scopePinned, assetsOnly                                      bool
	}
	searchPageKey    struct{ offset, limit int }
	searchCacheEntry struct {
		Groups        []model.ItemGroup
		AvailableExts []ExtCountDTO
		TopTags       []TagCountDTO
		MatchIDs      []int64
		matchIDsReady bool
		hasFirstPage  bool
		firstPageKey  searchPageKey
		firstPageResp SearchResponse
		Pages         map[searchPageKey]SearchResponse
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
	defaultSearchLimit, maxSearchLimit, topTagLimit, maxTreeDepth, maxSearchCacheEntries, maxDetailCacheEntries = 300, 1000, 12, 3, 16, 128
	mediaScheme                                                                                                 = "assetry-media"
)

func NewService(opts Options) *Service {
	s := &Service{store: opts.Store, runOnMain: opts.RunOnMain, sys: opts.System, bg: opts.Background, bridge: opts.Bridge, prefs: opts.Preference, plugins: opts.Plugin, capture: opts.Capture, detailCacheRev: -1, mediaCache: newMediaFileCache()}
	if s.runOnMain == nil {
		s.runOnMain = mygo.RunOnMain
	}
	if s.sys.OpenHandler == nil {
		s.sys.OpenHandler = defaultOpenHandler
	}
	if s.sys.ClipboardWriter == nil {
		s.sys.ClipboardWriter = func(text string) error { mygo.Clipboard.WriteText(text); return nil }
	}
	if s.sys.ClipboardFileWriter == nil {
		s.sys.ClipboardFileWriter = WriteAssetToClipboard
	}
	pick := func(dir bool, label string) func(string) (string, error) {
		return func(title string) (string, error) {
			if paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: title, ButtonLabel: label, Directory: dir, CreateDirectories: dir}); err != nil || len(paths) == 0 {
				return "", err
			} else {
				return paths[0], nil
			}
		}
	}
	if s.sys.PickDirectoryHandler == nil {
		s.sys.PickDirectoryHandler = pick(true, "选择文件夹")
	}
	if s.sys.PickFileHandler == nil {
		s.sys.PickFileHandler = pick(false, "选择文件")
	}
	if s.sys.SaveDialogHandler == nil {
		s.sys.SaveDialogHandler = func(title, def string) (string, error) {
			return mygo.Dialog.Save(mygo.SaveDialogOptions{Title: title, ButtonLabel: "导出", DefaultPath: def})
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
func callStore[T any](s *Service, ctx context.Context, fn func(*core.LibraryStore) (T, error)) (T, error) {
	var out T
	return out, s.dispatchMain(ctx, func() error {
		if s.store == nil {
			return errNoStore
		}
		if !s.store.IsHubMode() {
			return errHubModeRequired
		}
		v, e := fn(s.store)
		if e == nil {
			out = v
		}
		return e
	})
}
func callMain[T any](s *Service, ctx context.Context, fn func() (T, error)) (T, error) {
	var out T
	return out, s.dispatchMain(ctx, func() error {
		v, e := fn()
		if e == nil {
			out = v
		}
		return e
	})
}
func (s *Service) notifyChanged(reason string) {
	s.invalidateDetailCache()
	if s.sys.OnStateChanged != nil {
		s.sys.OnStateChanged(reason)
	}
}
func (s *Service) invalidateBootstrapCache() {
	s.bootstrapCacheValid = false
	s.invalidateDetailCache()
}
func (s *Service) invalidateDetailCache() {
	s.detailCacheRev = -1
	clear(s.detailCache)
}
func nonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
func nonNilSlice[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
func compareFoldASCII(a, b string) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		ca, cb := a[i]|0x20, b[i]|0x20
		if a[i] < 'A' || a[i] > 'Z' {
			ca = a[i]
		}
		if b[i] < 'A' || b[i] > 'Z' {
			cb = b[i]
		}
		if ca != cb {
			return int(ca) - int(cb)
		}
	}
	return len(a) - len(b)
}
func (s *Service) GetBootstrap(ctx context.Context) (BootstrapResponse, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (BootstrapResponse, error) {
		rev, canUndo, ro, hubDir, banner := st.ReadRevision(), st.HasUndoableDelete(), st.IsLibraryReadOnly, st.HubDataDir(), ""
		if s.sys.GetBannerToast != nil {
			banner = strings.TrimSpace(s.sys.GetBannerToast())
		}
		if s.bootstrapCacheValid && s.bootstrapCacheRev == rev && s.bootstrapCacheUndo == canUndo && s.bootstrapCacheRO == ro && s.bootstrapCacheHubDir == hubDir {
			resp := s.bootstrapCacheResp
			resp.BannerToast = banner
			return resp, nil
		}
		items, groups, mounts := st.ReadItemsView(), st.ReadGroupsView(), st.Mounts()
		counts, mountCounts, tagMap := CountsDTO{}, make(map[string]int, len(mounts)), make(map[string]int, 32)
		for i := range items {
			if st.IsCollectionBoundItem(items[i]) {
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
			if len(groupTagList(*g)) == 0 {
				counts.Untagged++
			}
			mountCounts[g.Cover.MountUID]++
			if g.Cover.AssetTier == model.AssetTierAsset {
				counts.Assets++
			}
		}
		tags := make([]TagCountDTO, 0, len(tagMap))
		for tag, cnt := range tagMap {
			tags = append(tags, TagCountDTO{Tag: tag, Count: cnt})
		}
		slices.SortFunc(tags, func(a, b TagCountDTO) int {
			if a.Count != b.Count {
				return b.Count - a.Count
			}
			return compareFoldASCII(a.Tag, b.Tag)
		})
		mountDTOs := make([]MountDTO, len(mounts))
		for i, m := range mounts {
			mountDTOs[i] = makeMountDTO(m, mountCounts[m.UID], items)
		}
		out := BootstrapResponse{HubDataDir: hubDir, IsReadOnly: ro, Counts: counts, Mounts: mountDTOs, Tags: tags, CanUndoDelete: canUndo}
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
func (s *Service) RecoverFromBackup(ctx context.Context) error {
	return s.dispatchMain(ctx, func() error {
		if s.store == nil {
			return errNoStore
		}
		if !s.store.RestoreFromLatestBackup() {
			return errors.New(nonEmpty(s.store.CorruptState.ErrorText, "从备份恢复失败"))
		}
		s.notifyChanged("corrupt:recover")
		return nil
	})
}
func (s *Service) OpenCorruptReadOnly(ctx context.Context) error {
	return s.dispatchMain(ctx, func() error {
		if s.store == nil {
			return errNoStore
		}
		if !s.store.OpenInReadOnlyProtection() {
			return errors.New("进入只读保护模式失败")
		}
		s.notifyChanged("corrupt:readonly")
		return nil
	})
}
