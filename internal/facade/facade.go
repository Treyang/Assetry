package facade

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"

	"assetry/internal/core"
	"assetry/internal/core/model"
	"github.com/egoist/mygo"
)

type (
	SystemHooks struct {
		OpenHandler                 func(action, target string) error
		ClipboardWriter             func(text string) error
		DropIngest                  func(paths []string, targetMountUID string) (int, error)
		RescanMount                 func(mountUID string) error
		OnStateChanged              func(reason string)
		PickDirectoryHandler        func(title string) (string, error)
		PickFileHandler             func(title string) (string, error)
		SaveDialogHandler           func(title, defaultName string) (string, error)
		WatchDocument               func(itemID, absPath string)
		TextFileSaved               func(itemID, absPath string, mtimeNs int64)
		GetBannerToast              func() string
		GetDesktopIntegrationStatus func() DesktopIntegrationStatusDTO
		SetOpenAtLogin              func(enabled bool) (DesktopIntegrationStatusDTO, error)
	}
	BackgroundHooks struct {
		TriggerOCR, TriggerAISummary, TriggerEmbeddings, BeginAIActionLocal, EndAIActionLocal func()
	}
	BridgeHooks struct {
		GetBridgeStatus func() BridgeStatusDTO
		ResolvePairing  func(approve bool) error
		RevokePairings  func() error
	}
	PreferenceHooks struct {
		GetPreferences  func() PreferencesDTO
		SavePreferences func(PreferencesDTO) (PreferencesDTO, error)
		SaveSmartViews  func(views []SmartViewPresetDTO) ([]SmartViewPresetDTO, error)
	}
	PluginHooks struct {
		ListPlugins, RescanPlugins func() ([]PluginInfoDTO, error)
		EnablePlugin               func(pluginID string, permissions []string) (PluginInfoDTO, error)
		DisablePlugin              func(pluginID string) (PluginInfoDTO, error)
		UninstallPlugin            func(pluginID string, removeData bool) error
		SetMountPluginView         func(mountUID, viewKey string) error
		GetMountPluginView         func(mountUID string) (string, error)
		SetPluginSlot              func(req PluginSlotRequest) error
	}
	CaptureHooks struct {
		GetCaptureStatus        func() (CaptureStatusDTO, error)
		SetCaptureTakeover      func(req SetCaptureTakeoverRequest) (CaptureStatusDTO, error)
		RestoreScreencaptureNow func() (CaptureStatusDTO, error)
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
		bootstrapCacheRev, searchCacheRev                         int64
		bootstrapCacheHubDir                                      string
		bootstrapCacheResp                                        BootstrapResponse
		searchCache                                               map[string]*searchCacheEntry
		searchCacheKeys                                           []string
		mediaCache                                                *mediaFileCache
	}
	searchPageKey    struct{ offset, limit int }
	searchCacheEntry struct {
		Groups        []model.ItemGroup
		AvailableExts []ExtCountDTO
		TopTags       []TagCountDTO
		MatchIDs      []int64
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
	defaultSearchLimit, maxSearchLimit, topTagLimit, maxTreeDepth, maxSearchCacheEntries = 300, 1000, 12, 3, 16
	mediaScheme                                                                          = "assetry-media"
)

func NewService(opts Options) *Service {
	s := &Service{store: opts.Store, runOnMain: opts.RunOnMain, sys: opts.System, bg: opts.Background, bridge: opts.Bridge, prefs: opts.Preference, plugins: opts.Plugin, capture: opts.Capture, mediaCache: newMediaFileCache()}
	if s.runOnMain == nil {
		s.runOnMain = mygo.RunOnMain
	}
	if s.sys.OpenHandler == nil {
		s.sys.OpenHandler = defaultOpenHandler
	}
	if s.sys.ClipboardWriter == nil {
		s.sys.ClipboardWriter = func(text string) error { mygo.Clipboard.WriteText(text); return nil }
	}
	pick := func(dir bool, label string) func(string) (string, error) {
		return func(title string) (string, error) {
			paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: title, ButtonLabel: label, Directory: dir, CreateDirectories: dir})
			if err != nil || len(paths) == 0 {
				return "", err
			}
			return paths[0], nil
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
	return out, s.withStore(ctx, func(st *core.LibraryStore) error {
		v, e := fn(st)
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
	if s.sys.OnStateChanged != nil {
		s.sys.OnStateChanged(reason)
	}
}
func (s *Service) invalidateBootstrapCache() { s.bootstrapCacheValid = false }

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
		counts, mountCounts := CountsDTO{All: len(items)}, make(map[string]int, len(mounts))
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
		out := BootstrapResponse{HubDataDir: hubDir, IsReadOnly: ro, Counts: counts, Mounts: mountDTOs, Tags: toTagCountDTOs(core.TagCounts(items)), CanUndoDelete: canUndo}
		s.bootstrapCacheValid, s.bootstrapCacheRev, s.bootstrapCacheUndo, s.bootstrapCacheRO, s.bootstrapCacheHubDir, s.bootstrapCacheResp = true, rev, canUndo, ro, hubDir, out
		out.BannerToast = banner
		return out, nil
	})
}

func (s *Service) PickDirectory(ctx context.Context, title string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if strings.TrimSpace(title) == "" {
		title = "选择文件夹"
	}
	return s.sys.PickDirectoryHandler(title)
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
			if s.store.CorruptState.ErrorText != "" {
				return errors.New(s.store.CorruptState.ErrorText)
			}
			return errors.New("从备份恢复失败")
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
