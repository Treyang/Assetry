package appui

import (
	"assetry/internal/core/ocrhelper"
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/ai"
	"assetry/internal/core/appconfig"
	"assetry/internal/core/bridge"
	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/facade"
	"assetry/internal/mcp"
	"assetry/internal/plugin"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

const (
	maxOCRConcurrency       = 2
	maxThumbConcurrency     = 2
	maxAISummaryConcurrency = 2
)

// ocrQueueBackend 抽象 OCR 队列主线程契约，生产默认直连 *core.LibraryStore，测试可替换以验证调度逻辑。
type ocrQueueBackend interface {
	NextOCRJob() (core.OCRJob, bool, error)
	CompleteOCR(job core.OCRJob, res ocrhelper.OCRHelperResult, runErr error) error
	RetryOCR(id string) error
	OCRContext() (context.Context, context.CancelFunc)
}

// thumbQueueBackend 抽象缩略图队列契约，生产默认直连 *core.LibraryStore，测试可替换以验证并发调度与代际防护。
type thumbQueueBackend interface {
	NextThumbJob() (core.ThumbJob, bool, error)
	CompleteThumb(job core.ThumbJob, res ocrhelper.OCRHelperResult, runErr error) error
	RetryThumb(id string) error
	ThumbContext() (context.Context, context.CancelFunc)
	RunThumbJob(ctx context.Context, job core.ThumbJob) (ocrhelper.OCRHelperResult, error)
}

// aiSummaryQueueBackend 抽象 AI 标题摘要队列契约，生产默认直连 *core.LibraryStore，测试可替换以验证并发调度与代际防护。
type aiSummaryQueueBackend interface {
	NextAISummaryJob() (core.AISummaryJob, bool, error)
	RunAISummaryJob(ctx context.Context, job core.AISummaryJob) (string, error)
	CompleteAISummary(job core.AISummaryJob, title string, runErr error) error
	AISummaryContext() (context.Context, context.CancelFunc)
}

// aiSummaryFullQueueBackend 扩展标题+完整概要双输出契约；生产默认由 *core.LibraryStore 实现，
// 仅实现旧接口的单测替身仍可平滑走回退分支。
type aiSummaryFullQueueBackend interface {
	RunAISummaryJobFull(ctx context.Context, job core.AISummaryJob) (ai.AISummaryOutput, error)
	CompleteAISummaryOutput(job core.AISummaryJob, out ai.AISummaryOutput, runErr error) error
}

// aiSettingsBackend 抽象 v2 多提供方 AI 配置、模型拉取与三段式规则试跑契约；
// 生产默认直连 *core.LibraryStore，单测可注入替身验证完整交互。
type aiSettingsBackend interface {
	AISettings() ai.AISettings
	AISettingsLoadError() error
	UpdateAISettings(settings ai.AISettings) error
	TestAIProvider(ctx context.Context, provider ai.AIProvider, model string) (string, error)
	FetchAIModels(ctx context.Context, provider ai.AIProvider) ([]string, error)
	PrepareAIRuleTrial(input ai.AIRuleTrialInput) (ai.AIRuleTrialJob, error)
	RunAIRuleTrial(ctx context.Context, job ai.AIRuleTrialJob) (ai.AIRuleTrialResult, error)
	ApplyAIRuleTrial(res ai.AIRuleTrialResult) error
}

// ocrClientProvider 兼容 B 槽在 LibraryStore 暴露 OCRClient() 读取器后的自动对接。
type ocrClientProvider interface {
	OCRClient() ocrhelper.OCRClient
}

// defaultOCRClient 在 LibraryStore 未导出 OCRClient 读取器时，按契约解析 Helper 并执行识别。
type defaultOCRClient struct{}

func (defaultOCRClient) Run(ctx context.Context, req ocrhelper.OCRRequest) (ocrhelper.OCRHelperResult, error) {
	binPath, err := ocrhelper.ResolveOCRHelperPath()
	if err != nil {
		return ocrhelper.OCRHelperResult{}, err
	}
	client := ocrhelper.SwiftOCRHelperClient{BinaryPath: binPath}
	if runner, ok := any(client).(ocrhelper.OCRClient); ok {
		return runner.Run(ctx, req)
	}
	return client.RecognizeImage(ctx, req.Path)
}

// LaunchOptions 控制启动模式，便于普通启动与自动化真机核查。
type LaunchOptions struct {
	ExpandNotchOnLaunch  bool
	ForceOnboarding      bool
	ExperimentalVueShell bool
}

// AppController 统一协调引导窗、顶部刘海悬浮操作盘、三栏主窗口、系统菜单与剪贴板/拖放动作。
type AppController struct {
	opts    LaunchOptions
	store   *core.LibraryStore
	view    *ViewState
	bitmaps *bitmapCache

	onboardingWin        *mygo.Window
	mainWin              *mygo.Window
	vueWin               *mygo.Window
	facadeSvc            *facade.Service
	pluginHost           *plugin.Host
	approvalInbox        *mcp.ApprovalInbox
	pluginWins           map[string]*mygo.Window
	mcpIPCStop           func()
	hubWriterLockRelease func()
	mcpActionBusyID      string
	notchWin             *mygo.Window
	settingsWin          *mygo.Window
	isSettingsWinOpen    bool
	quitting             bool
	quittingAtomic       atomic.Bool
	quitMu               sync.Mutex
	quitCh               chan struct{}
	quitChClosed         bool
	quitConfirmed        bool
	quitPromptOpen       bool
	confirmQuitFn        func(inFlight int) bool
	appQuitFn            func()

	// 本地异步收容批次与 300ms 延迟提示状态（主线程读写；Fn 字段仅供单测注入替身）
	activeIngests       map[uint64]*activeIngestBatch
	ingestSeq           uint64
	ingestBusyTimerStop func()
	ingestBusyGen       uint64
	ingestTimerFn       func(d time.Duration, fn func()) (stop func())
	ingestDispatch      func(func())
	ingestRunJobFn      func(job *ingest.IngestJob) (*ingest.PreparedIngest, error)
	ingestDiscardFn     func(p *ingest.PreparedIngest) error
	ingestAbandonFn     func(job *ingest.IngestJob)
	ingestBeginFilesFn  func(paths []string, fromNotch bool) (*ingest.IngestBatch, []*ingest.IngestJob, error)
	ingestBeginImgFn    func(data []byte, ext string, fromNotch bool) (*ingest.IngestBatch, *ingest.IngestJob, error)
	ingestCommitFn      func(ctx context.Context, p *ingest.PreparedIngest) (model.AssetItem, ingest.CommitOutcome, error)
	ingestInFlightFn    func() int
	ingestCancelAllFn   func()
	ingestWaitCleanupFn func(timeout time.Duration) int
	ingestStoreCloseFn  func()

	// 界面偏好（本地账户、外观、快捷栏），仅落用户配置目录，绝不写入资产库
	prefsMu                 sync.Mutex
	prefsInitialized        bool
	prefsPath               string
	prefs                   UIPreferences
	prefsPendingSnapshot    UIPreferences
	prefsSaveGen            uint64
	prefsQuitting           bool
	prefsLoadErr            string
	prefsNeedsCorruptBackup bool
	prefsDirty              bool
	prefsSaveTimer          *time.Timer

	// 软件更新服务与状态机（生产默认 UnconfiguredUpdateService）
	updateSvc        core.UpdateService
	updatePhase      core.UpdatePhase
	updateStatusText string
	updateInFlight   bool
	updateGen        uint64
	updateDispatch   func(func())

	// 系统字体后台预取缓存
	systemFontsMu      sync.Mutex
	systemFonts        []string
	systemFontsLoaded  bool
	systemFontsLoading bool

	// 外观页与快捷栏设置草稿
	appearanceDraftSynced      bool
	appearancePrimaryDraft     string
	appearanceSurfaceDraft     string
	appearancePrimaryErr       string
	appearanceSurfaceErr       string
	appearanceFontDraft        string
	appearanceFontSearch       string
	appearanceFontSizeMenuOpen bool
	notchDelayDraftSynced      bool
	notchDelayDraft            string

	// 侧栏底部账户卡片上弹菜单状态
	isAccountMenuOpen bool

	// 后台 OCR 队列主线程调度状态（仅在主线程读写）
	ocrInFlight      int
	ocrGeneration    uint64
	ocrClient        ocrhelper.OCRClient
	ocrQueueOverride ocrQueueBackend
	ocrDispatch      func(func())

	// 后台缩略图队列主线程调度状态（仅在主线程读写，与 OCR 并发互不抢占）
	thumbInFlight      int
	thumbGeneration    uint64
	thumbQueueOverride thumbQueueBackend
	thumbDispatch      func(func())

	// 后台 AI 标题摘要队列主线程调度状态（仅在主线程读写，固定并发 2）
	aiSummaryInFlight      int
	aiSummaryGeneration    uint64
	aiSummaryQueueOverride aiSummaryQueueBackend
	aiSummaryDispatch      func(func())

	// 对账调用覆盖（生产默认直连 a.store.Reconcile，仅单测替换）
	reconcileOverride func() (core.ReconcileResult, error)

	// v0.2 浏览器扩展本地桥接（状态只在主线程读写）
	bridge bridgeState

	// 删除成功提示的定时关闭：令牌递增让旧定时器不影响后续提示
	bannerDismissGeneration atomic.Uint64

	// 刘海悬停与内联编辑草稿
	notchHoverAt      time.Time
	notchLeaveAt      time.Time
	notchQuickDraft   string
	organizeEditor    organizeEditorMode
	organizeTagDraft  string
	organizeNoteDraft string

	// 主窗口局部状态与检查器草稿
	masonryScroll        ui.ScrollState
	feedScroll           ui.ScrollState
	masonryCols          int
	masonryReflowUntil   time.Time
	isAnomalyMenuOpen    bool
	isQuickNoteModalOpen bool
	quickNoteModalDraft  string
	inspDraftItemID      string
	inspGroupKey         string
	inspGroupMemberIdx   int
	qlGroupKey           string
	qlGroupMemberIdx     int
	inspTitleDraft       string
	inspTitleFocused     bool
	inspNoteDraft        string
	inspNoteFocused      bool
	inspURLDraft         string
	inspTagDraft         string
	inspEditingPostNote  bool
	copiedTag            string
	copiedUntil          time.Time

	// 模型设置（v2 多提供方、拉取模型、规则编辑与三段式试跑；明文 Key 绝不入日志）
	aiBackendOverride          aiSettingsBackend
	settingsModelDraftLoaded   bool
	settingsModelDirty         bool
	settingsModelLoadedRev     string
	settingsModelDraftRev      string
	settingsModelDiskErr       error
	settingsModelDiskRev       string
	settingsModelSavedSecrets  []string
	settingsModelDiskChecked   bool
	settingsModelDraft         ai.AISettings
	settingsSelectedProviderID string
	settingsProviderTimeoutTxt string
	settingsAIShowKey          bool
	settingsAIEditingKey       bool
	settingsModelSearch        string
	settingsModelDropdownOpen  bool
	settingsModelCustomIDDraft string
	settingsSelectedModelID    string
	settingsModelCtxTxt        string
	settingsModelMaxOutTxt     string
	settingsModelTempTxt       string
	settingsPoolPickerKey      string
	settingsPoolPickerSearch   string
	settingsModelFetching      bool
	settingsModelFetchGen      uint64
	settingsModelFetchText     string
	settingsModelFetchIsErr    bool
	settingsAIStatusText       string
	settingsAIStatusIsErr      bool
	settingsAITesting          bool
	settingsAITestGen          uint64
	settingsAITestText         string
	settingsAITestIsErr        bool
	settingsSelectedRuleID     string
	settingsRulePlatDraft      string
	settingsRuleKindDraft      string
	settingsRuleTagDraft       string
	settingsRuleMaxCharTxt     string
	settingsTrialTargetID      string
	settingsTrialCacheBump     uint64
	settingsTrialCacheKey      string
	settingsTrialCachedItem    *model.AssetItem
	settingsTrialCachedInScope bool
	settingsTrialRunning       bool
	settingsTrialGen           uint64
	settingsTrialResult        *ai.AIRuleTrialResult
	settingsTrialStatusText    string
	settingsTrialStatusErr     bool

	// 014 M2：多挂载文件夹管理、旧 V3 库预演导入与后台挂载扫描
	pendingLegacyDir      string
	legacyBannerDismissed bool
	legacyImportPreview   *core.LegacyImportPreview
	legacyImportNameDraft string
	legacyImportErrText   string
	isAddMountModalOpen   bool
	addMountPathDraft     string
	addMountNameDraft     string
	addMountTierDraft     model.MountDefaultTier
	addMountTemplateDraft model.MountTemplate
	addMountCapDraft      model.MountCapability
	addMountErrText       string
	manageMountUID        string
	manageMountNameDraft  string
	manageMountErrText    string
	mountScanGen          uint64
	mountScanDispatch     func(func())
	mountScanSeqByUID     map[string]uint64
	mountScanActiveByUID  map[string]bool
	mountScanPendingByUID map[string]bool
	lastFocusScanAt       time.Time
	isKindGroupMenuOpen   bool

	// 014 M4：文件夹工作台原生编辑器、单文件 WatchFiles 与新建/重命名状态
	editorItemID          string
	editorState           *editor.State
	editorBaseline        libfs.TextFileSnapshot
	editorReadOnly        bool
	editorExternalChanged bool
	editorConflictActive  bool
	editorStatusText      string
	editorWatchGen        uint64
	editorWatchCancel     func()
	editorWatchDispatch   func(func())
	inspRenameItemID      string
	inspRenameDraft       string
	isNewMdModalOpen      bool
	newMdMountUID         string
	newMdSourceItemID     string
	newMdTitleDraft       string
	newMdErrText          string
	isNewSubdirModalOpen  bool
	newSubdirMountUID     string
	newSubdirNameDraft    string
	newSubdirErrText      string

	// 014 M5：独立收藏夹快记弹窗与「转存为资产」选择弹窗
	isCollNoteModalOpen bool
	collNoteTitleDraft  string
	collNoteBodyDraft   string
	collNoteURLDraft    string
	collNoteTagsDraft   string
	collNoteErrText     string
	saveToAssetItemID   string
	saveToAssetMountUID string
	saveToAssetErrText  string

	// 015 M1：日常操作、多选批量、智能视图、新建工作区、生图 Prompt 缓存与按需目录监听
	pendingFocusSearch     bool
	batchTagDraft          string
	isBatchMoveModalOpen   bool
	isSmartViewModalOpen   bool
	smartViewNameDraft     string
	smartViewErrText       string
	addMountCreateMode     bool
	addMountParentDirDraft string
	addMountNewNameDraft   string

	installedAppsMu      sync.Mutex
	installedApps        []OpenWithApp
	installedAppsLoaded  bool
	installedAppsLoading bool

	promptMetaCache map[promptCacheKey]libfs.PromptMetadata

	mountWatchCancel    func()
	mountWatchUID       string
	mountWatchWarnedUID string
	mountWatchGen       uint64
	mountWatchDispatch  func(func())
	mountWatchDebounce  time.Duration

	// 仅供单测注入的系统外壳/剪贴板替身（生产默认直连 mygo.Shell / mygo.Clipboard）
	shellOpenPathFn      func(path string) error
	shellOpenExternalFn  func(url string) error
	shellShowInFolderFn  func(path string)
	openWithAppFn        func(app OpenWithApp, path string) error
	clipboardWriteTextFn func(text string)
}

// Run 启动基于 Go (mygo) 原生 GPU 渲染的 assetry 桌面应用。
func Run(opts LaunchOptions) error {
	ctrl := &AppController{
		opts:             opts,
		store:            core.NewLibraryStore(),
		view:             NewViewState(),
		bitmaps:          newBitmapCache(),
		prefs:            DefaultPreferences(),
		prefsInitialized: true,
		updateSvc:        core.UnconfiguredUpdateService{},
		updatePhase:      core.UpdatePhaseIdle,
	}
	ctrl.store.SetNotifier(ctrl)
	// 界面偏好（本地账户、外观、快捷栏）只落用户配置目录，路径不可用时回落内存默认值不阻断启动。
	if prefsPath, err := DefaultPreferencesPath(); err == nil {
		ctrl.setPreferencesPath(prefsPath)
		if loadErr := ctrl.loadPreferencesFromPath(); loadErr != nil {
			log.Printf("assetry/prefs: 加载界面偏好失败，已保留原文件并使用默认值: %v", loadErr)
		}
	} else {
		log.Printf("assetry/prefs: 界面偏好路径不可用，改用默认外观与快捷栏设置: %v", err)
		_ = applyAppearance(ctrl.prefs.Appearance)
	}
	// 上次资产库指针只落用户配置目录；取不到时关闭持久化，绝不阻断启动。
	if pointerPath, err := appconfig.DefaultLibraryPointerPath(); err == nil {
		ctrl.store.SetLibraryPointerPath(pointerPath)
	} else {
		log.Printf("assetry/library: 资产库指针路径不可用，旧库检测已关闭: %v", err)
	}
	// 014 可见数据目录指针（hub-dir.json）同样只落用户配置目录。
	if hubPtrPath, err := appconfig.DefaultHubPointerPath(); err == nil {
		ctrl.store.SetHubPointerPath(hubPtrPath)
	} else {
		log.Printf("assetry/hub: 数据目录指针路径不可用，将使用默认 ~/assetry: %v", err)
	}
	// AI 配置文件只落用户配置目录（0600），路径不可用时记录日志不阻断启动。
	if aiConfigPath, err := ai.DefaultAIConfigPath(); err == nil {
		ctrl.store.SetAIConfigPath(aiConfigPath)
	} else {
		log.Printf("assetry/ai: AI 配置文件路径不可用，AI 标题摘要已关闭: %v", err)
	}
	// 视频帖轻封面图下载器复用 bridge.ImageFetcher（防 SSRF、大小上限、系统代理全套规则）。
	posterFetcher := bridge.NewImageFetcher(bridge.ImageFetcherOptions{})
	ctrl.store.SetPosterFetcher(func(ctx context.Context, posterURL, referer string) ([]byte, error) {
		fetched, err := posterFetcher.Fetch(ctx, posterURL, "", referer)
		if err != nil {
			return nil, err
		}
		return fetched.Bytes, nil
	})

	// 遵循已拍板 2B：关闭所有主窗口后不退出应用，保持 Dock 图标且顶部刘海持续常驻
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		ctrl.handleBeforeQuit(e)
	})

	// 点击 Dock 图标时重新拉起主窗口（未绑库时呼出路径引导窗）
	mygo.App.OnActivate(func(hasVisibleWindows bool) {
		if !hasVisibleWindows {
			ctrl.openPrimarySurface()
		}
	})

	mygo.App.WhenReady(func() {
		ctrl.setupAppMenu()
		ctrl.setupWindows()
		ctrl.ensureVueShellProtocols()
		ctrl.startBridgeServer()
		ctrl.prefetchSystemFonts()
		ctrl.prefetchInstalledApps()

		if !opts.ForceOnboarding && ctrl.launchHubOnStart("") {
			// 014 默认直进主页，取消前置启动选库引导窗。
		} else if opts.ForceOnboarding || ctrl.store.ShowOnboardingWindow {
			ctrl.showOnboardingWindow()
		} else {
			ctrl.showMainWindow()
		}

		if ctrl.prefs.Notch.Enabled {
			if opts.ExpandNotchOnLaunch {
				ctrl.view.IsNotchPinned = true
				ctrl.view.ExpandNotch(ctrl.store)
				ctrl.syncNotchWindowBounds()
			}
			ctrl.notchWin.ShowInactive()
			ctrl.syncNotchWindowBounds()
		}
	})

	return mygo.App.Run()
}

// Notice 实现 core.Notifier：把 core 的通知写入视图状态并触发重绘。
// 删除成功提示的 3 秒自动关闭仍由删除调用点显式 scheduleDeleteBannerDismiss 安排，
// 以便沿用既有的递增令牌防误关机制。
func (a *AppController) Notice(n model.Notice) {
	if a.view == nil {
		return
	}
	a.view.ApplyNotice(n)
	a.notifyVueStateChanged("notice")
	a.invalidateAll()
}

func (a *AppController) setupAppMenu() {
	menu := mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu},
		{
			Label: "文件",
			Submenu: []*mygo.MenuItem{
				{Label: "打开 assetry 主窗口", Accelerator: "CmdOrCtrl+O", Click: func(*mygo.MenuItem, *mygo.Window) { a.openPrimarySurface() }},
				{Label: "设置…", Accelerator: "CmdOrCtrl+,", Click: func(*mygo.MenuItem, *mygo.Window) { a.openSettingsWindow("") }},
				{Label: "展开 / 收起顶部刘海", Accelerator: "CmdOrCtrl+K", Click: func(*mygo.MenuItem, *mygo.Window) { a.toggleNotchPreview() }},
				{Label: "添加本地文件夹…", Accelerator: "CmdOrCtrl+N", Click: func(*mygo.MenuItem, *mygo.Window) {
					if a.store != nil && a.store.IsHubMode() {
						a.showMainWindow()
						a.openAddMountModal("")
					} else {
						a.openOnboardingWindow()
					}
				}},
				{Label: "断开浏览器扩展连接", Click: func(*mygo.MenuItem, *mygo.Window) { a.disconnectBrowserExtensions() }},
				mygo.Separator(),
				{Role: mygo.RoleClose},
			},
		},
		{Role: mygo.RoleEditMenu},
		{Role: mygo.RoleWindowMenu},
	})
	mygo.App.SetMenu(menu)
}

func (a *AppController) setupWindows() {
	// 1. 顶部刘海悬浮操作盘（Frameless + Transparent + Panel + AlwaysOnTop）
	nb := notchWindowBounds(a.view.NotchState.Kind)
	a.notchWin = mygo.NewWindow(mygo.WindowOptions{
		Title:         "assetry-notch",
		X:             nb.X,
		Y:             nb.Y,
		Width:         nb.Width,
		Height:        nb.Height,
		Frameless:     true,
		Transparent:   true,
		AlwaysOnTop:   true,
		DisableResize: true,
		DisableMove:   true,
		DisableShadow: true,
		Panel:         true,
		Hidden:        true,
		Content:       ui.View(a.renderNotchView),
	})
	a.notchWin.SetVisibleOnAllWorkspaces(true)

	// 2. 三栏极简主窗口（1100×720 pt，隐藏标题栏保留红黄绿交通灯；关窗仅隐藏保持刘海驻留）
	a.mainWin = mygo.NewWindow(mygo.WindowOptions{
		Title:           "assetry",
		Width:           MainWindowWidth,
		Height:          MainWindowHeight,
		MinWidth:        MainWindowMinW,
		MinHeight:       MainWindowMinH,
		TitleBarStyle:   mygo.TitleBarHiddenInset,
		BackgroundColor: currentPaperHex,
		Hidden:          true,
		Content:         ui.View(a.renderMainWindowView),
	})
	a.mainWin.OnClose(func(e *mygo.CloseEvent) {
		if a.quitting {
			return
		}
		e.PreventDefault()
		a.mainWin.Hide()
	})
	a.mainWin.OnFocus(func() {
		if a.quitting || a.store == nil || !a.store.IsHubMode() || a.store.CorruptState.IsActive || a.store.IsLibraryReadOnly {
			return
		}
		if time.Since(a.lastFocusScanAt) < 3*time.Second {
			return
		}
		a.lastFocusScanAt = time.Now()
		a.scanAllMountsAsync()
	})

	// 3. 首次启动 / 切换库路径引导窗（560×410 pt）
	a.onboardingWin = mygo.NewWindow(mygo.WindowOptions{
		Title:           "assetry · 选择本地资产库",
		Width:           560,
		Height:          410,
		DisableResize:   true,
		TitleBarStyle:   mygo.TitleBarHiddenInset,
		BackgroundColor: "#F5F3EE",
		Hidden:          true,
		Content:         ui.View(a.renderOnboardingView),
	})
	a.onboardingWin.OnClose(func(e *mygo.CloseEvent) {
		if a.quitting {
			return
		}
		e.PreventDefault()
		a.onboardingWin.Hide()
	})

	// 4. 独立原生设置窗口（880×620 默认、760×500 最小，记忆窗口位置尺寸，关闭仅 Hide）
	a.settingsWin = mygo.NewWindow(mygo.WindowOptions{
		Title:           "assetry · 设置",
		Width:           SettingsWindowWidth,
		Height:          SettingsWindowHeight,
		MinWidth:        SettingsWindowMinW,
		MinHeight:       SettingsWindowMinH,
		TitleBarStyle:   mygo.TitleBarHiddenInset,
		BackgroundColor: currentPaperHex,
		Hidden:          true,
		StateKey:        "settings-window",
		Content:         ui.View(a.renderSettingsWindowView),
	})
	a.settingsWin.OnClose(func(e *mygo.CloseEvent) {
		if a.quitting {
			return
		}
		e.PreventDefault()
		a.isSettingsWinOpen = false
		a.resetSensitiveSettingsState(true)
		a.settingsWin.Hide()
	})
}

func (a *AppController) openPrimarySurface() {
	if a.store.IsHubMode() && a.shouldLaunchVueShell() {
		a.showVueMainWindow()
	} else if a.store.IsHubMode() || a.store.HasActiveLibrary() {
		a.showMainWindow()
	} else {
		a.showOnboardingWindow()
	}
}

func (a *AppController) showMainWindow() {
	if a.onboardingWin != nil {
		a.onboardingWin.Hide()
	}
	if a.mainWin != nil {
		a.mainWin.Show()
		a.mainWin.Focus()
		a.mainWin.Invalidate()
	}
}

func (a *AppController) showOnboardingWindow() {
	if a.onboardingWin != nil {
		// 强制恢复固定尺寸并居中
		a.onboardingWin.SetSize(560, 410)
		a.onboardingWin.Center()
		a.onboardingWin.Show()
		a.onboardingWin.Focus()
		a.onboardingWin.Invalidate()
	}
}

func (a *AppController) openOnboardingWindow() {
	a.stopLocalMCPIPCServer()
	a.pluginHost = nil
	a.stopActiveMountWatch()
	a.cancelAllActiveAndStoreIngest()
	a.resetIngestBusyUI()
	a.ocrGeneration++
	a.thumbGeneration++
	a.aiSummaryGeneration++
	a.settingsAITestGen++
	a.settingsModelFetchGen++
	a.settingsTrialGen++
	a.settingsAITesting = false
	a.settingsModelFetching = false
	a.settingsTrialRunning = false
	a.settingsTrialResult = nil
	if a.bitmaps != nil {
		a.bitmaps.clear()
	}
	a.store.ResetToOnboarding()
	a.showOnboardingWindow()
}

func (a *AppController) onLibraryBound() {
	a.stopLocalMCPIPCServer()
	a.pluginHost = nil
	a.stopWorkbenchFileWatch()
	a.stopActiveMountWatch()
	clear(a.promptMetaCache)
	a.editorItemID = ""
	a.editorState = nil
	a.editorConflictActive = false
	a.editorExternalChanged = false
	a.mountScanGen++
	clear(a.mountScanActiveByUID)
	clear(a.mountScanPendingByUID)
	a.ocrGeneration++
	a.thumbGeneration++
	a.aiSummaryGeneration++
	a.settingsAITestGen++
	a.settingsModelFetchGen++
	a.settingsTrialGen++
	a.settingsTrialRunning = false
	a.settingsTrialResult = nil
	a.settingsTrialTargetID = ""
	a.settingsTrialCacheBump++
	a.refreshSettingsModelDiskSnapshot()
	if a.bitmaps != nil {
		a.bitmaps.clear()
	}
	if a.onboardingWin != nil {
		a.onboardingWin.Hide()
	}
	a.showMainWindow()
	a.startLocalMCPIPCServer()
	a.syncNotchWindowBounds()
	// 换库、恢复备份、只读打开后清空旧选中项，避免跨库同 rowid（a-N）撞号误选旧条目。
	a.view.SelectSingleItem("")
	a.view.SyncSelectionAfterReload(a.store)
	a.syncActiveMountWatch()
	a.invalidateAll()
	a.pumpOCR()
	a.pumpThumb()
	a.pumpAISummary()
}

// selectLibrary 绑定资产库：成功后同步选中项并重新加载界面；挂载尝试失败时清空选中项。
func (a *AppController) selectLibrary(path string, allowNonEmptyDirectly bool) bool {
	before := a.store.CurrentLocation
	ok := a.store.SelectDirectory(path, allowNonEmptyDirectly)
	if ok {
		a.view.AnomalyMode = AnomalyNone
		a.onLibraryBound()
		return true
	}
	if a.store.CurrentLocation != before {
		// 目录已通过校验并尝试挂载（数据库损坏等），演练与选中项都不再可信。
		a.view.AnomalyMode = AnomalyNone
		a.view.SelectedItemID = ""
	}
	a.invalidateAll()
	return false
}

// createRecommendedSubfolderAndBind 在非空父目录下创建推荐子目录并挂载。
func (a *AppController) createRecommendedSubfolderAndBind(parentPath string) bool {
	before := a.store.CurrentLocation
	ok := a.store.CreateRecommendedSubfolderAndBind(parentPath)
	if ok {
		a.view.AnomalyMode = AnomalyNone
		a.onLibraryBound()
		return true
	}
	if a.store.CurrentLocation != before {
		a.view.AnomalyMode = AnomalyNone
		a.view.SelectedItemID = ""
	}
	a.invalidateAll()
	return false
}

// afterIngest 在收容成功后同步选中项与顶部面板状态，并退出「空库空态」演练。
func (a *AppController) afterIngest(item *model.AssetItem, fromNotch bool) {
	if item == nil {
		return
	}
	a.ensurePrefs()
	if a.view.AnomalyMode == AnomalyEmptyLibrary {
		a.view.AnomalyMode = AnomalyNone
	}
	// 刘海整理小条正在输入标签或备注时，后台后续完成的收容不抢夺输入焦点，仅随重绘更新最近收容架。
	if fromNotch && a.view.NotchState.Kind == NotchOrganizeToast && a.organizeEditor != organizeEditorNone {
		return
	}
	showOrganize := fromNotch && a.prefs.Notch.ShowOrganizeHint
	a.view.AfterIngest(*item, showOrganize)
	if fromNotch && !showOrganize {
		a.view.IsNotchQuickTextOpen = false
	}
}

// relinkItem 重新关联缺失条目，并记录演练期间的已重连状态。
func (a *AppController) relinkItem(itemID, path string) bool {
	if !a.store.RelinkMissingFile(itemID, path) {
		return false
	}
	a.view.AfterRelink(itemID)
	return true
}

// ocrQueue 返回 OCR 队列后端；生产默认始终直连 *core.LibraryStore。
func (a *AppController) ocrQueue() ocrQueueBackend {
	if a.ocrQueueOverride != nil {
		return a.ocrQueueOverride
	}
	return a.store
}

// resolveOCRClient 返回用于 worker 子进程调用的 OCRClient。
func (a *AppController) resolveOCRClient() ocrhelper.OCRClient {
	if a.ocrClient != nil {
		return a.ocrClient
	}
	if provider, ok := any(a.store).(ocrClientProvider); ok {
		if client := provider.OCRClient(); client != nil {
			return client
		}
	}
	return defaultOCRClient{}
}

// ocrDispatchWindow 选择用于将后台结果回传到主线程的可用窗口。
func (a *AppController) ocrDispatchWindow() *mygo.Window {
	if a.mainWin != nil {
		return a.mainWin
	}
	if a.settingsWin != nil {
		return a.settingsWin
	}
	if a.notchWin != nil {
		return a.notchWin
	}
	return a.onboardingWin
}

// aiBackend 返回模型设置与规则试跑后端；生产默认直连 *core.LibraryStore。
func (a *AppController) aiBackend() aiSettingsBackend {
	if a.aiBackendOverride != nil {
		return a.aiBackendOverride
	}
	if a.store == nil {
		return nil
	}
	return a.store
}

// isInspectorEditingItemNote 判断主窗右侧检查器是否正聚焦编辑指定条目的备注草稿。
func (a *AppController) isInspectorEditingItemNote(itemID string) bool {
	if itemID == "" || (!a.inspNoteFocused && !a.inspEditingPostNote) {
		return false
	}
	if a.inspDraftItemID == itemID {
		return true
	}
	if a.store != nil && a.inspGroupKey != "" {
		if grp, ok := a.store.GroupForItem(itemID); ok && grp.Key == a.inspGroupKey {
			return true
		}
	}
	return false
}

// retryItemOCR 在主线程触发单条图片 OCR 手动重试，并继续拉动后台队列。
func (a *AppController) retryItemOCR(itemID string) {
	if a.store == nil || a.quitting {
		return
	}
	if err := a.ocrQueue().RetryOCR(itemID); err != nil {
		log.Printf("assetry/ocr: RetryOCR(%s) failed: %v", itemID, err)
		a.view.MainBannerToast = "重试识字失败：" + err.Error()
		a.invalidateAll()
		return
	}
	a.invalidateAll()
	a.pumpOCR()
}

// pumpOCR 在主线程按并发上限 2 领取待识别图片任务，派发到后台 goroutine 执行，
// 完成后经 win.Update 回主线程写库并继续拉取下一条任务。
func (a *AppController) pumpOCR() {
	if a.quitting || a.store == nil || !a.store.HasActiveLibrary() || a.store.IsLibraryReadOnly || a.store.IsLibraryDisconnected {
		return
	}
	dispatch := a.ocrDispatch
	win := a.ocrDispatchWindow()
	if dispatch == nil && win == nil {
		return
	}

	queue := a.ocrQueue()
	client := a.resolveOCRClient()
	gen := a.ocrGeneration
	started := false

	for a.ocrInFlight < maxOCRConcurrency {
		job, ok, err := queue.NextOCRJob()
		if err != nil {
			log.Printf("assetry/ocr: NextOCRJob failed: %v", err)
			break
		}
		if !ok {
			break
		}

		ctx, cancel := queue.OCRContext()
		a.ocrInFlight++
		started = true

		go func(job core.OCRJob, client ocrhelper.OCRClient, ctx context.Context, cancel context.CancelFunc, gen uint64, dispatch func(func()), win *mygo.Window) {
			defer cancel()
			res, runErr := client.Run(ctx, ocrhelper.OCRRequest{
				Op:   ocrhelper.OCROpOCR,
				Path: job.AbsolutePath,
			})
			finish := func() {
				a.ocrInFlight--
				if a.ocrInFlight < 0 {
					a.ocrInFlight = 0
				}
				if a.quitting {
					return
				}
				if gen == a.ocrGeneration {
					if err := a.ocrQueue().CompleteOCR(job, res, runErr); err != nil {
						log.Printf("assetry/ocr: CompleteOCR(%s) failed: %v", job.ItemID, err)
						a.view.MainBannerToast = "保存识字结果失败：" + err.Error()
					}
					a.invalidateAll()
				}
				a.pumpOCR()
			}
			if dispatch != nil {
				dispatch(finish)
			} else if win != nil {
				win.Update(finish)
			}
		}(job, client, ctx, cancel, gen, dispatch, win)
	}

	if started {
		a.invalidateAll()
	}
}

// thumbQueue 返回缩略图队列后端；生产默认始终直连 *core.LibraryStore。
func (a *AppController) thumbQueue() thumbQueueBackend {
	if a.thumbQueueOverride != nil {
		return a.thumbQueueOverride
	}
	return a.store
}

// pumpThumb 在主线程按并发上限 2 领取待生成缩略图任务，派发到后台 goroutine 执行 RunThumbJob，
// 完成后经 win.Update 回主线程调用 CompleteThumb 并继续拉取下一条任务；失败重试由队列自身逻辑接管。
func (a *AppController) pumpThumb() {
	if a.quitting || a.store == nil || !a.store.HasActiveLibrary() || a.store.IsLibraryReadOnly || a.store.IsLibraryDisconnected {
		return
	}
	dispatch := a.thumbDispatch
	win := a.ocrDispatchWindow()
	if dispatch == nil && win == nil {
		return
	}

	queue := a.thumbQueue()
	gen := a.thumbGeneration
	started := false

	for a.thumbInFlight < maxThumbConcurrency {
		job, ok, err := queue.NextThumbJob()
		if err != nil {
			log.Printf("assetry/thumb: NextThumbJob failed: %v", err)
			break
		}
		if !ok {
			break
		}

		ctx, cancel := queue.ThumbContext()
		a.thumbInFlight++
		started = true

		go func(job core.ThumbJob, queue thumbQueueBackend, ctx context.Context, cancel context.CancelFunc, gen uint64, dispatch func(func()), win *mygo.Window) {
			defer cancel()
			res, runErr := queue.RunThumbJob(ctx, job)
			finish := func() {
				a.thumbInFlight--
				if a.thumbInFlight < 0 {
					a.thumbInFlight = 0
				}
				if a.quitting {
					return
				}
				if gen == a.thumbGeneration {
					if err := a.thumbQueue().CompleteThumb(job, res, runErr); err != nil {
						log.Printf("assetry/thumb: CompleteThumb(%s) failed: %v", job.ItemID, err)
					} else if a.bitmaps != nil && job.OutPath != "" {
						// 清除旧图或负缓存，确保缩略图就绪后下帧立刻重绘
						a.bitmaps.evict(job.OutPath)
						if finalPath := strings.TrimSuffix(job.OutPath, ".tmp"); finalPath != job.OutPath {
							a.bitmaps.evict(finalPath)
						}
					}
					a.invalidateAll()
				}
				a.pumpThumb()
			}
			if dispatch != nil {
				dispatch(finish)
			} else if win != nil {
				win.Update(finish)
			}
		}(job, queue, ctx, cancel, gen, dispatch, win)
	}

	if started {
		a.invalidateAll()
	}
}

// aiSummaryQueue 返回 AI 标题摘要队列后端；生产默认直连 *core.LibraryStore。
func (a *AppController) aiSummaryQueue() aiSummaryQueueBackend {
	if a.aiSummaryQueueOverride != nil {
		return a.aiSummaryQueueOverride
	}
	return a.store
}

// pumpAISummary 在主线程按并发上限 2 领取待生成 AI 标题的收藏夹组卡，后台执行 RunAISummaryJob，
// 完成后回主线程调 CompleteAISummary，并在当前选中该组且未锁定/未聚焦标题框时即时刷新草稿。
func (a *AppController) pumpAISummary() {
	if a.quitting || a.store == nil || !a.store.HasActiveLibrary() || a.store.IsLibraryReadOnly || a.store.IsLibraryDisconnected {
		return
	}
	dispatch := a.aiSummaryDispatch
	win := a.ocrDispatchWindow()
	if dispatch == nil && win == nil {
		return
	}

	queue := a.aiSummaryQueue()
	gen := a.aiSummaryGeneration
	started := false

	for a.aiSummaryInFlight < maxAISummaryConcurrency {
		job, ok, err := queue.NextAISummaryJob()
		if err != nil {
			log.Printf("assetry/ai: NextAISummaryJob failed: %s", sanitizeSettingsSecret(err.Error(), a.collectAllAISecrets()...))
			break
		}
		if !ok {
			break
		}

		ctx, cancel := queue.AISummaryContext()
		a.aiSummaryInFlight++
		started = true

		go func(job core.AISummaryJob, queue aiSummaryQueueBackend, ctx context.Context, cancel context.CancelFunc, gen uint64, dispatch func(func()), win *mygo.Window) {
			defer cancel()
			var (
				out    ai.AISummaryOutput
				runErr error
				isFull bool
			)
			if fullQ, ok := queue.(aiSummaryFullQueueBackend); ok {
				isFull = true
				out, runErr = fullQ.RunAISummaryJobFull(ctx, job)
			} else {
				var title string
				title, runErr = queue.RunAISummaryJob(ctx, job)
				out.Title = title
			}
			finish := func() {
				a.aiSummaryInFlight--
				if a.aiSummaryInFlight < 0 {
					a.aiSummaryInFlight = 0
				}
				if a.quitting {
					return
				}
				if gen == a.aiSummaryGeneration {
					curQueue := a.aiSummaryQueue()
					var completeErr error
					if isFull {
						if fullCur, ok := curQueue.(aiSummaryFullQueueBackend); ok {
							completeErr = fullCur.CompleteAISummaryOutput(job, out, runErr)
						} else {
							completeErr = curQueue.CompleteAISummary(job, out.Title, runErr)
						}
					} else {
						completeErr = curQueue.CompleteAISummary(job, out.Title, runErr)
					}
					if completeErr != nil {
						log.Printf("assetry/ai: CompleteAISummary(%s) failed: %s", job.GroupKey, sanitizeSettingsSecret(completeErr.Error(), a.collectAllAISecrets()...))
						a.invalidateAll()
						return
					}
					if runErr == nil && strings.TrimSpace(out.Title) != "" && !job.SummaryOnly {
						a.refreshInspectorTitleAfterAISummary(job)
					}
					a.invalidateAll()
				}
				a.pumpAISummary()
			}
			if dispatch != nil {
				dispatch(finish)
			} else if win != nil {
				win.Update(finish)
			}
		}(job, queue, ctx, cancel, gen, dispatch, win)
	}

	if started {
		a.invalidateAll()
	}
}

// refreshInspectorTitleAfterAISummary 在 AI 标题写回成功后，若右侧检查器正展示该组、
// 未手动锁定标题且标题输入框未聚焦，立即同步更新标题草稿。
func (a *AppController) refreshInspectorTitleAfterAISummary(job core.AISummaryJob) {
	if a.store == nil || a.view == nil || a.inspTitleFocused {
		return
	}
	selGroup := a.view.SelectedGroup(a.store)
	if selGroup == nil {
		return
	}
	if selGroup.Key != job.GroupKey && !groupContainsItem(*selGroup, job.ItemID) {
		return
	}
	for _, member := range selGroup.Members {
		if member.TitleLocked {
			return
		}
	}
	a.inspTitleDraft = model.DisplayTitleForGroup(*selGroup)
}

// triggerGroupAISummary 由右侧检查器「生成概要 / 重新生成」按钮触发：把当前组卡排队并立即启动队列。
func (a *AppController) triggerGroupAISummary(itemID string) {
	if a.store == nil || strings.TrimSpace(itemID) == "" {
		return
	}
	if err := a.store.EnqueueGroupAISummary(itemID, true); err != nil {
		if a.view != nil {
			a.view.ApplyNotice(model.Notice{
				Channel: model.NoticeChannelMain,
				Kind:    model.NoticeError,
				Text:    sanitizeSettingsSecret(err.Error(), a.collectAllAISecrets()...),
			})
		}
		a.invalidateAll()
		return
	}
	a.pumpAISummary()
	a.invalidateAll()
}

// deleteGroupRuleOutput 删除组卡中某条 AI 规则写入的产出并刷新界面。
func (a *AppController) deleteGroupRuleOutput(itemID, ruleID string) {
	if a.store == nil || strings.TrimSpace(itemID) == "" || strings.TrimSpace(ruleID) == "" {
		return
	}
	if err := a.store.DeleteRuleOutputForGroup(itemID, ruleID); err != nil {
		if a.view != nil {
			a.view.ApplyNotice(model.Notice{
				Channel: model.NoticeChannelMain,
				Kind:    model.NoticeError,
				Text:    err.Error(),
			})
		}
		a.invalidateAll()
		return
	}
	if a.view != nil {
		a.view.ApplyNotice(model.Notice{
			Channel: model.NoticeChannelMain,
			Kind:    model.NoticeInfo,
			Text:    "已删除该条 AI 规则产出",
		})
	}
	a.invalidateAll()
}

// rescanLibrary 在主线程同步调用 Reconcile 对账资产库，并将结果汇总写入顶部横幅文案。
// 启动时库目录失联（db 未打开）的离线态下，本入口同时承担「插回外接盘后重新挂载」的职责。
func (a *AppController) rescanLibrary() {
	if a.quitting || a.store == nil {
		return
	}
	if a.store.IsHubMode() {
		a.view.MainBannerToast = "正在后台扫描全部已挂载文件夹…"
		a.scanAllMountsAsync()
		a.invalidateAll()
		return
	}
	if !a.store.HasActiveLibrary() {
		a.view.MainBannerToast = "尚未绑定资产库，请先选择本地资产库文件夹"
		a.invalidateAll()
		return
	}
	if a.store.IsLibraryDisconnected && !a.store.IsDatabaseOpen() {
		target := a.disconnectedLibraryPath()
		if target == "" {
			a.view.MainBannerToast = "离线资产库路径未知，请重新选择库文件夹"
			a.invalidateAll()
			return
		}
		if !a.selectLibrary(target, false) {
			msg := a.store.OnboardingErrorMessage
			if msg == "" {
				msg = "资产库仍不可达，请检查磁盘连接后重试"
			}
			a.view.MainBannerToast = "重新连接资产库失败：" + msg
			a.invalidateAll()
			return
		}
	}
	reconcileFn := a.store.Reconcile
	if a.reconcileOverride != nil {
		reconcileFn = a.reconcileOverride
	}
	res, err := reconcileFn()
	if err != nil {
		if a.store.IsLibraryDisconnected {
			// 库根不可达（errLibraryOffline）时由离线横幅接管展示，不再按普通失败报错
			a.view.MainBannerToast = "外接盘已拔出，当前库离线只读"
			a.invalidateAll()
			return
		}
		log.Printf("assetry/reconcile: Reconcile failed: %v", err)
		a.view.MainBannerToast = "重新扫描失败：" + err.Error()
		a.invalidateAll()
		return
	}
	a.view.SyncSelectionAfterReload(a.store)
	a.view.MainBannerToast = formatReconcileBanner(res)
	a.invalidateAll()
	a.pumpOCR()
	a.pumpThumb()
	a.pumpAISummary()
}

func formatReconcileBanner(res core.ReconcileResult) string {
	parts := make([]string, 0, 5)
	if res.Added > 0 {
		parts = append(parts, fmt.Sprintf("新增 %d", res.Added))
	}
	if res.Missing > 0 {
		parts = append(parts, fmt.Sprintf("缺失 %d", res.Missing))
	}
	if res.Restored > 0 {
		parts = append(parts, fmt.Sprintf("恢复 %d", res.Restored))
	}
	if res.Renamed > 0 {
		parts = append(parts, fmt.Sprintf("改名 %d", res.Renamed))
	}
	if res.Updated > 0 {
		parts = append(parts, fmt.Sprintf("更新 %d", res.Updated))
	}
	if len(parts) == 0 {
		return "重新扫描完成：资产库已是最新状态"
	}
	return "重新扫描完成：" + strings.Join(parts, "、")
}

func (a *AppController) toggleNotchPreview() {
	a.ensurePrefs()
	if !a.prefs.Notch.Enabled {
		return
	}
	if a.view.NotchState.Kind == NotchCollapsed {
		if !a.store.HasActiveLibrary() {
			a.openOnboardingWindow()
			return
		}
		a.view.IsNotchPinned = true
		a.view.ExpandNotch(a.store)
	} else {
		a.organizeEditor = organizeEditorNone
		a.view.ForceCollapseNotch()
		if a.notchWin != nil {
			a.notchWin.Blur()
		}
	}
	a.syncNotchWindowBounds()
	a.invalidateAll()
}

func (a *AppController) syncNotchWindowBounds() {
	if a.notchWin == nil {
		return
	}
	b := a.notchWindowBoundsWithPrefs(a.view.NotchState.Kind)
	applyNotchWindowTopmost(a.notchWin, b)
	a.notchWin.Invalidate()
}

func (a *AppController) invalidateAll() {
	if a.mainWin != nil {
		a.mainWin.Invalidate()
	}
	if a.settingsWin != nil {
		a.settingsWin.Invalidate()
	}
	if a.notchWin != nil {
		a.notchWin.Invalidate()
	}
	if a.onboardingWin != nil {
		a.onboardingWin.Invalidate()
	}
}

func (a *AppController) syncInspectorDrafts(item *model.AssetItem) {
	if item == nil {
		a.inspDraftItemID = ""
		return
	}
	if a.inspDraftItemID != item.ID {
		a.inspDraftItemID = item.ID
		a.inspTitleDraft = item.Title
		a.inspNoteDraft = item.Note
		a.inspURLDraft = item.SourceURL
		a.inspTagDraft = ""
	}
}

func (a *AppController) syncInspectorGroupDrafts(group *model.ItemGroup) {
	if group == nil {
		a.inspGroupKey = ""
		a.inspGroupMemberIdx = 0
		a.inspDraftItemID = ""
		a.inspEditingPostNote = false
		return
	}
	if a.inspGroupKey != group.Key {
		a.inspGroupKey = group.Key
		a.inspGroupMemberIdx = 0
		a.inspDraftItemID = group.Cover.ID
		a.inspTitleDraft = group.Cover.Title
		if model.IsXPostGroup(*group) && model.IsAutoGeneratedXTitle(group.Cover.Title) {
			a.inspTitleDraft = model.DisplayTitleForGroup(*group)
		}
		if model.IsXPostGroup(*group) {
			a.inspNoteDraft = model.ExtractGroupUserNote(*group)
		} else {
			a.inspNoteDraft = group.Cover.Note
		}
		a.inspURLDraft = group.Cover.SourceURL
		a.inspTagDraft = ""
		a.inspEditingPostNote = false
	}
	if a.inspGroupMemberIdx < 0 || a.inspGroupMemberIdx >= len(group.Members) {
		a.inspGroupMemberIdx = 0
	}
}

func (a *AppController) openQuickLookForGroup(group model.ItemGroup, memberIdx int) {
	if len(group.Members) == 0 {
		return
	}
	if memberIdx < 0 || memberIdx >= len(group.Members) {
		memberIdx = 0
	}
	a.qlGroupKey = group.Key
	a.qlGroupMemberIdx = memberIdx
	a.view.QuickLookItemID = group.Cover.ID
}

// MARK: - 系统对话框、剪贴板与拖放桥接

func (a *AppController) chooseLibraryFolderAsync() {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:            a.onboardingWin,
			Title:             "选择 assetry 资产库文件夹",
			ButtonLabel:       "选为资产库",
			Directory:         true,
			CreateDirectories: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		if a.onboardingWin != nil {
			a.onboardingWin.Update(func() {
				a.selectLibrary(paths[0], false)
			})
		}
	}()
}

func (a *AppController) importFilesAsync(fromNotch bool) {
	if !a.store.HasActiveLibrary() {
		a.openOnboardingWindow()
		return
	}
	go func() {
		var parent *mygo.Window
		if !fromNotch {
			parent = a.mainWin
		}
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      parent,
			Title:       "选择要收容到 assetry 的文件",
			ButtonLabel: "收容入库",
			Multiple:    true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		target := a.mainWin
		if fromNotch && a.notchWin != nil {
			target = a.notchWin
		}
		if target != nil {
			target.Update(func() {
				a.ingestFilesFromDialog(paths, fromNotch)
			})
		}
	}()
}

func (a *AppController) relinkMissingFileAsync(itemID string) {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      a.mainWin,
			Title:       "重新定位缺失的原文件",
			ButtonLabel: "重新关联",
		})
		if err != nil || len(paths) == 0 {
			return
		}
		if a.mainWin != nil {
			a.mainWin.Update(func() {
				a.relinkItem(itemID, paths[0])
				a.invalidateAll()
			})
		}
	}()
}

func (a *AppController) revealCurrentLibraryInFinder() {
	if a.store.CurrentLocation != nil {
		mygo.Shell.ShowItemInFolder(a.store.CurrentLocation.RootPath)
	} else {
		a.view.MainBannerToast = "尚未绑定资产库，点击左上角库名选择并绑定本地文件夹"
	}
}

func (a *AppController) pasteClipboardIntoLibrary(fromNotch bool) {
	if paths, err := mygo.Clipboard.ReadFiles(); err == nil && len(paths) > 0 {
		a.startFileIngest(paths, fromNotch)
		return
	}
	if pngBytes, err := mygo.Clipboard.ReadFormat(transfer.PNG); err == nil && len(pngBytes) > 0 {
		// 截图以原始字节经后台异步写盘进库，不落系统临时目录（S2 + P1 约定）
		a.startImageBytesIngest(pngBytes, ".png", fromNotch)
		return
	}
	if b, err := mygo.Clipboard.ReadFormat(transfer.Text); err == nil && strings.TrimSpace(string(b)) != "" {
		a.ingestTextAndRefresh(string(b), fromNotch)
		return
	}
	if urls, err := mygo.Clipboard.Read(transfer.URIList); err == nil {
		if uList, uErr := urls.URLs(); uErr == nil && len(uList) > 0 && strings.TrimSpace(uList[0]) != "" {
			a.ingestTextAndRefresh(uList[0], fromNotch)
			return
		}
	}
	a.reportIngestNotice("剪贴板里现在没有可收容的图片、文字或链接", fromNotch)
}

func (a *AppController) handleDropTransfer(drop transfer.Drop, fromNotch bool) {
	if paths, err := drop.Data.Files(); err == nil && len(paths) > 0 {
		a.exitNotchDropToExpandedIfNeeded(fromNotch)
		a.startFileIngest(paths, fromNotch)
		return
	}
	// 浏览器拖入的图片只有字节、没有本地路径：以原始字节走异步写盘入库
	if pngBytes, err := drop.Data.Read(transfer.PNG); err == nil && len(pngBytes) > 0 {
		a.exitNotchDropToExpandedIfNeeded(fromNotch)
		a.startImageBytesIngest(pngBytes, ".png", fromNotch)
		return
	}
	if urls, err := drop.Data.URLs(); err == nil && len(urls) > 0 {
		a.ingestTextAndRefresh(urls[0], fromNotch)
		return
	}
	if b, err := drop.Data.Read(transfer.Text); err == nil && strings.TrimSpace(string(b)) != "" {
		a.ingestTextAndRefresh(string(b), fromNotch)
		return
	}
	if fromNotch {
		a.view.ExitNotchDropTarget()
		a.syncNotchWindowBounds()
	}
}

func (a *AppController) copyPrimaryContent(item model.AssetItem, key string) {
	if item.LocalFilePath != "" {
		if _, err := os.Stat(item.LocalFilePath); err == nil {
			if err := mygo.Clipboard.WriteFiles(item.LocalFilePath); err == nil {
				a.markCopied(key, "已复制「"+item.Title+"」文件到剪贴板")
				return
			}
		}
	}
	payload := primaryCopyText(item)
	a.copyStringToClipboard(payload, key)
}

// primaryCopyText 决定非文件条目的主复制文本：保证 X 帖子在新入库与重启重开后行为完全一致。
func primaryCopyText(item model.AssetItem) string {
	if item.Kind == model.AssetKindLink && item.SourceURL != "" {
		return item.SourceURL
	}
	if model.IsXPostItem(item) {
		post := model.ParseExternalPost(item)
		if t := strings.TrimSpace(post.Text); t != "" {
			return t
		}
		if q := strings.TrimSpace(post.QuotedText); q != "" {
			return q
		}
	}
	if strings.TrimSpace(item.Note) != "" {
		return item.Note
	}
	if ocr := item.OCR.ExtractedText(); ocr != "" {
		return ocr
	}
	return item.Title
}

func (a *AppController) copyStringToClipboard(text, key string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	_ = mygo.Clipboard.Write(transfer.TextData(text))
	a.markCopied(key, "已复制到剪贴板")
}

func (a *AppController) markCopied(key, toast string) {
	a.copiedTag = key
	a.copiedUntil = time.Now().Add(1400 * time.Millisecond)
	a.view.MainBannerToast = toast
	a.invalidateAll()
}

func makeTransferDataForItem(item model.AssetItem) transfer.Data {
	if item.LocalFilePath != "" {
		if _, err := os.Stat(item.LocalFilePath); err == nil {
			if d, err := transfer.FileData(item.LocalFilePath); err == nil {
				return d
			}
		}
	}
	if item.Kind == model.AssetKindLink && item.SourceURL != "" {
		if d, err := transfer.URLData(item.SourceURL); err == nil {
			return d
		}
	}
	return transfer.TextData(primaryCopyText(item))
}

func makeTransferDataForGroup(group model.ItemGroup) transfer.Data {
	paths := make([]string, 0, len(group.Members))
	for _, m := range group.Members {
		if m.LocalFilePath == "" {
			continue
		}
		if _, err := os.Stat(m.LocalFilePath); err == nil {
			paths = append(paths, m.LocalFilePath)
		}
	}
	if len(paths) > 0 {
		if d, err := transfer.FileData(paths...); err == nil {
			return d
		}
	}
	return makeTransferDataForItem(group.Cover)
}

func darkTheme() *ui.Theme {
	t := ui.DarkTheme()
	t.Background = ColorNotchBlack
	t.Surface = ColorNotchCard
	t.SurfaceHover = ColorNotchCardHov
	t.Border = ColorNotchWhite.Alpha(0.14)
	t.Accent = ColorNotchAccent
	t.AccentText = ColorNotchBlack
	t.Focus = ColorNotchFocus
	t.Text = ColorNotchWhite
	t.TextMuted = ColorNotchMuted
	return t
}
