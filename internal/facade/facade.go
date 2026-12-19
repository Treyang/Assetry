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

// SystemHooks 收口系统打开、剪贴板、对话框、文档监听与全局状态通知回调。
type SystemHooks struct {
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

// BackgroundHooks 收口后台队列触发与本地环回推理互斥回调。
type BackgroundHooks struct {
	TriggerOCR         func()
	TriggerAISummary   func()
	TriggerEmbeddings  func()
	BeginAIActionLocal func()
	EndAIActionLocal   func()
}

// BridgeHooks 收口浏览器扩展本地桥接状态与配对管理回调。
type BridgeHooks struct {
	GetBridgeStatus func() BridgeStatusDTO
	ResolvePairing  func(approve bool) error
	RevokePairings  func() error
}

// PreferenceHooks 收口本地界面偏好与智能视图持久化回调。
type PreferenceHooks struct {
	GetPreferences  func() PreferencesDTO
	SavePreferences func(PreferencesDTO) (PreferencesDTO, error)
	SaveSmartViews  func(views []SmartViewPresetDTO) ([]SmartViewPresetDTO, error)
}

// PluginHooks 收口插件管理与原生插件槽位回调（facade 保持零依赖 plugin/mygo/ui）。
type PluginHooks struct {
	ListPlugins        func() ([]PluginInfoDTO, error)
	RescanPlugins      func() ([]PluginInfoDTO, error)
	EnablePlugin       func(pluginID string, permissions []string) (PluginInfoDTO, error)
	DisablePlugin      func(pluginID string) (PluginInfoDTO, error)
	UninstallPlugin    func(pluginID string, removeData bool) error
	SetMountPluginView func(mountUID, viewKey string) error
	GetMountPluginView func(mountUID string) (string, error)
	SetPluginSlot      func(req PluginSlotRequest) error
}

// CaptureHooks 收口零 TCC 截屏接管状态与还原回调。
type CaptureHooks struct {
	GetCaptureStatus        func() (CaptureStatusDTO, error)
	SetCaptureTakeover      func(req SetCaptureTakeoverRequest) (CaptureStatusDTO, error)
	RestoreScreencaptureNow func() (CaptureStatusDTO, error)
}

// Options 是能力门面的全部外部依赖；生产环境填 Store 与分组钩子，其余留空走 mygo 默认实现。
type Options struct {
	Store      *core.LibraryStore
	RunOnMain  func(func())
	System     SystemHooks
	Background BackgroundHooks
	Bridge     BridgeHooks
	Preference PreferenceHooks
	Plugin     PluginHooks
	Capture    CaptureHooks
}

// Service 是暴露给 Vue 3 主窗的 Go 能力门面；全部 LibraryStore 读写经 dispatchMain 主线程串行。
type Service struct {
	store     *core.LibraryStore
	runOnMain func(func())
	sys       SystemHooks
	bg        BackgroundHooks
	bridge    BridgeHooks
	prefs     PreferenceHooks
	plugins   PluginHooks
	capture   CaptureHooks

	bootstrapCacheValid  bool
	bootstrapCacheRev    int64
	bootstrapCacheUndo   bool
	bootstrapCacheRO     bool
	bootstrapCacheHubDir string
	bootstrapCacheResp   BootstrapResponse

	searchCacheRev  int64
	searchCache     map[string]*searchCacheEntry
	searchCacheKeys []string

	mediaCache *mediaFileCache
}

type searchPageKey struct{ offset, limit int }

// searchCacheEntry 按 (revision, baseFilterKey) 缓存的完整查询结果与分页 DTO 页缓存。
type searchCacheEntry struct {
	Groups        []model.ItemGroup
	AvailableExts []ExtCountDTO
	TopTags       []TagCountDTO
	// MatchIDs 为关键词命中条目的库内数字 id（按结果顺序），供 M5 hybrid 的 RRF 融合取关键词排名。
	MatchIDs []int64
	Pages    map[searchPageKey]SearchResponse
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
		store:      opts.Store,
		runOnMain:  opts.RunOnMain,
		sys:        opts.System,
		bg:         opts.Background,
		bridge:     opts.Bridge,
		prefs:      opts.Preference,
		plugins:    opts.Plugin,
		capture:    opts.Capture,
		mediaCache: newMediaFileCache(),
	}
	if s.runOnMain == nil {
		s.runOnMain = mygo.RunOnMain
	}
	if s.sys.OpenHandler == nil {
		s.sys.OpenHandler = defaultOpenHandler
	}
	if s.sys.ClipboardWriter == nil {
		s.sys.ClipboardWriter = func(text string) error { mygo.Clipboard.WriteText(text); return nil }
	}
	if s.sys.PickDirectoryHandler == nil {
		s.sys.PickDirectoryHandler = func(title string) (string, error) {
			paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: title, ButtonLabel: "选择文件夹", Directory: true, CreateDirectories: true})
			if err != nil || len(paths) == 0 {
				return "", err
			}
			return paths[0], nil
		}
	}
	if s.sys.PickFileHandler == nil {
		s.sys.PickFileHandler = func(title string) (string, error) {
			paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: title, ButtonLabel: "选择文件"})
			if err != nil || len(paths) == 0 {
				return "", err
			}
			return paths[0], nil
		}
	}
	if s.sys.SaveDialogHandler == nil {
		s.sys.SaveDialogHandler = func(title, defaultName string) (string, error) {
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
	if s.sys.OnStateChanged != nil {
		s.sys.OnStateChanged(reason)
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
		if s.sys.GetBannerToast != nil {
			banner = strings.TrimSpace(s.sys.GetBannerToast())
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
		return CorruptStateDTO{
			IsActive: s.store.CorruptState.IsActive, ErrorText: s.store.CorruptState.ErrorText,
			LatestBackupPath: s.store.CorruptState.LatestBackupPath, ReadOnlyMode: s.store.IsLibraryReadOnly,
		}, nil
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
