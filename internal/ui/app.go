package appui

import (
	"context"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/ai"
	"assetry/internal/core/appconfig"
	"assetry/internal/core/bridge"
	"assetry/internal/core/capture"
	"assetry/internal/core/ingest"
	"assetry/internal/core/model"
	"assetry/internal/core/ocrhelper"
	"assetry/internal/core/pace"
	"assetry/internal/facade"
	"assetry/internal/plugin"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

type LaunchOptions struct {
	ExpandNotchOnLaunch bool
	CustomHubDataDir    string
	StartHidden         bool // 开机自启或 --start-hidden 时仅静默驻留顶部刘海，不弹主窗口
	AllowMultiInstance  bool // 隔离冒烟测试传 ASSETRY_ALLOW_MULTI_INSTANCE=1 跳过单实例锁
}

// AppController 协调纯 Go 核心、Vue 3 主窗、原生 Metal 顶部刘海、异步收容与后台队列。
type AppController struct {
	store     *core.LibraryStore
	view      *ViewState
	opts      LaunchOptions
	bitmaps   *notchThumbCache
	facadeSvc *facade.Service

	notchWin *mygo.Window
	vueWin   *mygo.Window
	appReady bool
	quitting bool

	organizeEditor    organizeEditorMode
	organizeTagDraft  string
	organizeNoteDraft string

	// 024 Tendedero 形态挂线状态：菜单栏图标、30Hz 指针与显隐状态机、物理摆动、下坠空位与热区。
	tray                 *mygo.Tray
	lineReveal           LineRevealMachine
	lineRevealed         bool
	lineRevealChangedAt  time.Time
	lineRetractHideGen   uint64
	lineTickStop         chan struct{}
	lineTickMu           sync.Mutex
	lineScroll           ui.ScrollState
	lineCardMotion       map[string]*lineCardAnim
	lineFalling          map[string]*lineFallingCard
	lineGapUIDs          map[string]bool
	lineFlyingUIDs       map[string]bool
	lineLandedAt         map[string]time.Time
	linePreview          linePreviewState
	lineFlight           lineFlightState
	lineCopiedKey        string
	lineCopiedUntil      time.Time
	lineLastGustAt       time.Time
	lineNextGustAfter    time.Duration
	lineHitRectsMu       sync.Mutex
	lineHitRects         []LineRect
	linePanelOriginX     float32
	linePanelOriginY     float32
	linePanelW           float32
	linePanelH           float32
	lineLastMetrics      ScreenMetrics
	lineDragActive       bool
	lineDraggingUID      string
	lineDragSeq          uint64
	lineDragDirs         []string
	linePendingDeleteUID string
	lineDragTempDir      string
	lineFrameActionKey   string
	lineScreenW          float32 // 最近一次窗口边界计算的主屏宽缓存（渲染帧内禁止调 Screen API 以免等主线程死锁）

	ocrRunning         int
	ocrPool            *ocrhelper.Pool
	ocrPoolMu          sync.Mutex
	ocrDispatch        func(func())
	ocrQueueOverride   ocrQueueBackend
	thumbRunning       int
	thumbDispatch      func(func())
	thumbQueueOverride thumbQueueBackend
	aiSummaryRunning   int
	aiSummaryDispatch  func(func())
	aiSummaryOverride  aiSummaryQueueBackend
	// 018 M4 本地环回推理互斥：交互式 AI 动作打向环回地址时计数 >0，期间 pumpAISummary 不再领取新任务。
	aiInteractiveLocal atomic.Int32
	// 018 M2 系统负载节流：paceMon 生产运行启用（单测经 paceOverride 注入、paceDispatch 同步派发）。
	paceMon          *pace.Monitor
	paceOverride     *pace.Monitor
	paceDispatch     func(func())
	pacePumpTimer    *time.Timer
	paceDelayedGrant bool          // reduced 档延后定时器触发时置 true，放行本轮各队列领取，避免再次判 reduced 死循环
	paceDelayUnit    time.Duration // 延后基数（零值默认 1 秒，单测可注入更短基数）
	visualRunning    int
	// 018 M5 语义嵌入后台队列：并发 2 由 pumpEmbeddings 泵送，pace 节流与 OCR/AI 同口径；
	// 队列排空时只通知前端一次状态变化（逐条完成不刷前端，避免回填期事件风暴）。
	embeddingRunning         int
	embeddingDispatch        func(func())
	embeddingQueueOverride   embeddingQueueBackend
	embeddingDrainedNotified bool
	lastFocusScanAt          time.Time
	mountScanMu              sync.Mutex
	mountScanInProgress      map[string]bool
	mountScanTriggerFn       func(mountUID string) // 测试钩子：生产恒为 nil，用于断言扫描路由而不触发真实扫盘

	// 实时文件监听（017 M1-B1）：小型文本挂载递归监听 + 文档单文件监听，退出时全部释放。
	mountWatchMu        sync.Mutex
	mountWatchers       map[string]*mountWatcherEntry
	docWatchMu          sync.Mutex
	docWatcher          *mygo.FileWatcher
	docWatchCancel      context.CancelFunc
	docWatchItemID      string
	docWatchPath        string
	lastSelfSavePath    string
	lastSelfSaveMtimeNs int64
	lastSelfSaveAt      time.Time
	watchFilesFn        func(ctx context.Context, path string, opts mygo.FileWatchOptions) (*mygo.FileWatcher, error)
	watchDispatch       func(func())
	docFileChangedFn    func(itemID string, mtimeNs int64)

	bridge bridgeState

	// 017 M2-B 插件宿主：管理器、页面登记表、受信 Vue WebView 与单一复用 Untrusted 插件槽。
	pluginMgrMu         sync.RWMutex
	pluginMgr           *plugin.Manager
	pluginPages         *plugin.PageRegistry
	pluginPagesMu       sync.Mutex
	vueWebView          *mygo.WebView
	pluginSlotMu        sync.Mutex
	pluginSlot          pluginSlotState
	pluginSlotWV        *mygo.WebView
	pluginSlotFor       string // 当前插件槽 WebView 服务的插件 ID（空=未创建）
	pluginLoadedURL     string // 当前插件槽已加载 URL（about:blank 回收后据此重载）
	pluginSessionsMu    sync.Mutex
	pluginSessions      map[string]*mygo.Session
	pluginRulesMu       sync.Mutex
	pluginRules         *mygo.ContentRules
	pluginRulesDone     bool
	pluginHandlerMu     sync.Mutex
	pluginHandlerMgr    *plugin.Manager
	pluginHandler       http.Handler
	pluginSlotGen       uint64
	pluginSlotTimers    []func()
	pluginDispatch      func(func())
	pluginAfterFunc     func(d time.Duration, fn func()) (stop func())
	pluginNowFn         func() time.Time
	pluginTrashOverride func(path string) error

	// 017 M3 双槽池化迷你浮窗：受信槽（内置入口）与 Untrusted 槽（插件 mini 入口）完全独立，绝不混用。
	miniMu                 sync.Mutex
	trustedMiniWin         *mygo.Window
	trustedMiniWV          *mygo.WebView
	trustedMiniEntry       string // 迷你路由段（journal / quicknote / search）
	trustedMiniKey         string // 描述符 Key
	trustedMiniTitle       string
	trustedMiniLoadedURL   string
	trustedMiniHiddenSince time.Time
	trustedMiniHold        bool
	trustedMiniVisible     bool
	pluginMiniWin          *mygo.Window
	pluginMiniWV           *mygo.WebView
	pluginMiniPluginID     string
	pluginMiniEntryKey     string
	pluginMiniEntryID      string
	pluginMiniPage         string
	pluginMiniTitle        string
	pluginMiniLoadedURL    string
	pluginMiniHiddenSince  time.Time
	pluginMiniHold         bool
	pluginMiniVisible      bool
	miniActiveSlot         string // "" | "trusted" | "plugin"
	miniAnchorKey          string
	// 双槽独立代次与回收定时器：打开/关闭一槽绝不取消另一槽的 blank/destroy 计时（须持 miniMu 操作）。
	trustedMiniGen         uint64
	trustedMiniBlankStop   func()
	trustedMiniDestroyStop func()
	pluginMiniGen          uint64
	pluginMiniBlankStop    func()
	pluginMiniDestroyStop  func()

	// 017 M4 零 TCC 截屏接管：管理器与目录监听、冲突状态与待处理集合。
	// 未接线（测试夹具默认）时 captureManager 返回 nil，任何接管路径均不触碰系统偏好。
	captureWiringEnabled bool
	captureMgrOverride   *capture.Manager
	capturePrefsBackend  capture.PrefsBackend
	captureChecker       capture.ProcessChecker
	captureLockPath      string
	captureVersion       string
	captureMu            sync.Mutex
	captureMgr           *capture.Manager
	captureWatcher       *mygo.FileWatcher
	captureWatchCancel   context.CancelFunc
	capturePending       map[string]bool
	captureConflictKind  string
	captureConflictMsg   string
	captureConflictPath  string
	captureSignalsOn     bool
	captureDispatch      func(func())
	captureWaitFn        func(ctx context.Context, path string) (bool, string, error)
	captureXattrFn       func(path string) bool
	captureRectFn        func(path string) (capture.CaptureRect, bool)
	capturePasteTypesFn  func() []string
	captureSecureInputFn func() bool
	captureRegisterFn    func(mountUID string, relPaths []string, tags []string) ([]model.AssetItem, error)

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
	confirmQuitFn       func(inFlight int) bool
	appQuitFn           func()
	quitConfirmed       bool
	quitPromptOpen      bool
	quittingAtomic      atomic.Bool
	quitMu              sync.Mutex
	quitCh              chan struct{}
	quitChClosed        bool

	prefsPath               string
	prefs                   UIPreferences
	prefsInitialized        bool
	prefsMu                 sync.Mutex
	prefsSaveTimer          *time.Timer
	prefsSaveGen            uint64
	prefsPendingSnapshot    UIPreferences
	prefsDirty              bool
	prefsNeedsCorruptBackup bool
	prefsLoadErr            string
	prefsQuitting           bool

	// 023：全局快捷键、开机登录项与静默自启控制（生产由 Run 启接线，单测经 override 注入防触碰宿主机）。
	hotkeysWiringEnabled    bool
	startSilentOnLaunch     bool
	hotkeyMu                sync.Mutex
	registeredHotkeys       []string
	hotkeyStatuses          []facade.HotkeyActionStatusDTO
	hotkeyRegistrarOverride hotkeyRegistrar
	loginItemOverride       loginItemBackend
	hotkeyTriggerOverride   func(action string)
}

func Run(opts LaunchOptions) error {
	ctrl := &AppController{
		store: core.NewLibraryStore(), view: NewViewState(), opts: opts,
		bitmaps: newNotchThumbCache(), prefs: DefaultPreferences(),
		prefsInitialized: true, mountScanInProgress: make(map[string]bool),
	}
	ctrl.store.SetNotifier(ctrl)
	// 023：单实例护栏（二次启动唤醒已有窗口）；隔离测试传 AllowMultiInstance 跳过防撞生产实例。
	mygo.App.SetName(core.AppName)
	mygo.App.SetVersion(core.AppVersion)
	mygo.App.OnSecondInstance(func(args []string, _ string) {
		ctrl.handleSecondInstance(args)
	})
	if !opts.AllowMultiInstance && !mygo.App.RequestSingleInstanceLock() {
		return nil
	}
	// 023：生产路径启用全局快捷键与登录项接线；开机自动启动或显式 --start-hidden 时静默驻留刘海。
	ctrl.hotkeysWiringEnabled = true
	ctrl.startSilentOnLaunch = opts.StartHidden || mygo.App.WasOpenedAtLogin()
	// 017 M4：生产路径开启截屏接管接线并注册退出信号兜底（测试夹具不置位，不触碰系统偏好）。
	ctrl.captureWiringEnabled = true
	ctrl.installCaptureSignalHandler(nil)
	// OCR 与缩略图共用同一常驻进程池（懒启动，首次请求时拉起）。
	ctrl.ensureOCRPool()
	// 018 M2：生产运行启动系统负载节流 Monitor（5 秒轮询），退出时经 flushPreferences 统一停机。
	ctrl.startPaceMonitor()
	if prefsPath, err := DefaultPreferencesPath(); err == nil {
		ctrl.setPreferencesPath(prefsPath)
		if loadErr := ctrl.loadPreferencesFromPath(); loadErr != nil {
			log.Printf("assetry/prefs: 加载界面偏好失败，已保留原文件并使用默认值: %v", loadErr)
		}
	}
	if hubPtrPath, err := appconfig.DefaultHubPointerPath(); err == nil {
		ctrl.store.SetHubPointerPath(hubPtrPath)
	}
	if aiPath, err := ai.DefaultAIConfigPath(); err == nil {
		ctrl.store.SetAIConfigPath(aiPath)
	}
	posterFetcher := bridge.NewImageFetcher(bridge.ImageFetcherOptions{})
	ctrl.store.SetPosterFetcher(func(ctx context.Context, rawURL, referer string) ([]byte, error) {
		img, err := posterFetcher.Fetch(ctx, rawURL, referer, "")
		if err != nil {
			return nil, err
		}
		return img.Bytes, nil
	})

	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) { ctrl.handleBeforeQuit(e) })
	mygo.App.OnActivate(func(hasVisibleWindows bool) {
		if !hasVisibleWindows {
			ctrl.openPrimarySurface()
		}
	})
	mygo.App.WhenReady(func() {
		ctrl.appReady = true
		ctrl.setupAppMenu()
		ctrl.setupTray()
		ctrl.setupWindows()
		ctrl.ensureVueShellProtocols()
		ctrl.startBridgeServer()
		ctrl.launchHubOnStart(opts.CustomHubDataDir)
		ctrl.syncNotchVisibilityFromPrefs()
		ctrl.syncGlobalHotkeysFromPrefs()
	})
	return mygo.App.Run()
}

func (a *AppController) launchHubOnStart(customDataDir string) bool {
	if a.store == nil {
		return false
	}
	if err := a.store.OpenHub(customDataDir); err != nil {
		log.Printf("assetry/hub: 打开统一数据目录失败: %v", err)
		if !a.store.CorruptState.IsActive {
			a.view.MainBannerToast = "打开数据目录失败：" + err.Error()
		}
		a.showVueMainWindow()
		a.notifyVueNotice(a.view.MainBannerToast)
		a.syncNotchWindowBounds()
		a.invalidateAll()
		return true
	}
	a.onLibraryBound()
	a.scanAllMountsAsync()
	return true
}

func (a *AppController) Notice(n model.Notice) {
	if a.view == nil {
		return
	}
	a.view.ApplyNotice(n)
	if n.Channel == model.NoticeChannelMain && n.Text != "" {
		a.notifyVueNotice(n.Text)
	}
	a.notifyVueStateChanged("notice")
	a.invalidateNotch()
}

func (a *AppController) setupAppMenu() {
	mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu},
		{
			Label: "文件",
			Submenu: []*mygo.MenuItem{
				{Label: "打开 assetry 主窗口", Accelerator: "CmdOrCtrl+O", Click: func(*mygo.MenuItem, *mygo.Window) { a.openPrimarySurface() }},
				{Label: "偏好设置…", Accelerator: "CmdOrCtrl+,", Click: func(*mygo.MenuItem, *mygo.Window) { a.openVueSettings() }},
				{Label: "展开 / 收起顶部挂线", Accelerator: "CmdOrCtrl+K", Click: func(*mygo.MenuItem, *mygo.Window) { a.toggleNotchPreview() }},
				{Label: "重新扫描挂载文件夹", Accelerator: "CmdOrCtrl+R", Click: func(*mygo.MenuItem, *mygo.Window) { a.scanAllMountsAsync() }},
				{Label: "断开浏览器扩展连接", Click: func(*mygo.MenuItem, *mygo.Window) { a.disconnectBrowserExtensions() }},
				mygo.Separator(),
				{Role: mygo.RoleClose},
			},
		},
		{Role: mygo.RoleEditMenu},
		{Role: mygo.RoleWindowMenu},
	}))
}

func (a *AppController) setupWindows() {
	if a.opts.ExpandNotchOnLaunch {
		a.lineRevealed = true
		a.lineReveal.MarkOpenedOnPurpose()
		a.view.IsNotchPinned = true
		a.view.NotchState = NotchPresentationState{Kind: NotchExpanded}
	}
	nb := a.notchWindowBoundsWithPrefs(a.view.NotchState.Kind)
	a.notchWin = mygo.NewWindow(mygo.WindowOptions{
		Title: "assetry-clothesline", X: nb.X, Y: nb.Y, Width: nb.Width, Height: nb.Height,
		Frameless: true, Transparent: true, AlwaysOnTop: true, DisableResize: true,
		DisableMove: true, DisableShadow: true, Panel: true, Hidden: true,
		Content: ui.View(a.renderNotchView),
	})
	a.notchWin.SetVisibleOnAllWorkspaces(true)
	a.notchWin.SetIgnoreMouseEvents(true)
	a.notchWin.OnClose(func(e *mygo.CloseEvent) {
		if !a.quitting {
			e.PreventDefault()
			a.retractClothesline()
		}
	})
}

func (a *AppController) openPrimarySurface() { a.showVueMainWindow() }

func (a *AppController) onLibraryBound() {
	a.bitmaps.clear()
	// 切库后旧文档监听失效，挂载监听按新库挂载重新对齐（幂等差分同步）。
	a.stopDocumentWatch()
	a.syncMountWatchers()
	// 017 M2-B：库绑定（含 Hub 迁移后经 hub:migrate 重绑）后初始化/重绑插件管理器并扫描。
	a.initPluginManager()
	a.clearPluginSlotOnRebind()
	a.destroyPluginMiniSlot()
	// 017 M4：库绑定后按「启动自动接管」偏好启动截屏接管与目录监听（冲突只提示不强行覆盖）。
	a.initCaptureOnLibraryBound()
	// 023：开机自动启动静默驻留顶部刘海不弹主窗（仅首启生效一次，库异常损坏或后续重绑仍照常打开主窗）。
	if a.startSilentOnLaunch && (a.store == nil || !a.store.CorruptState.IsActive) {
		a.startSilentOnLaunch = false
	} else {
		a.startSilentOnLaunch = false
		a.showVueMainWindow()
	}
	a.syncNotchWindowBounds()
	a.invalidateAll()
	if q := a.ocrQueue(); q != nil {
		_ = q.ResetInterruptedOCR()
	}
	if q := a.thumbQueue(); q != nil {
		_ = q.ResetInterruptedThumb()
		_, _ = q.RepairMissingThumbs() // 019：重绑后同样自愈幽灵 ready 缺文件条目
	}
	if q := a.aiSummaryQueue(); q != nil {
		_ = q.ResetInterruptedAISummary()
	}
	a.pumpAllBackgroundQueues()
}

func (a *AppController) afterIngest(item *model.AssetItem, fromNotch bool) {
	if item == nil {
		return
	}
	a.view.SelectedItemID = item.ID
	if fromNotch {
		a.view.IsNotchQuickTextOpen = false
		if a.organizeEditor == organizeEditorNone {
			if a.prefs.Notch.ShowOrganizeHint {
				a.view.EnterOrganizeToast(item.ID)
			} else {
				a.view.NotchState = NotchPresentationState{Kind: NotchExpanded}
			}
			a.revealClothesline(false, linePeekDuration)
		}
	} else if a.appReady && a.prefs.Notch.Enabled && isLineScreenshotItem(*item, a.screenshotsMountID()) {
		// 对齐 Tendedero：仅后台新截图入库时挂线自动滑下预览 2.5s 后收回，普通文档/书签不打扰挂线。
		a.peekClothesline(linePeekDuration)
	}
	a.invalidateAll()
	a.notifyVueStateChanged("ingest")
	a.pumpOCR()
	a.pumpThumb()
	a.pumpAISummary()
	a.pumpEmbeddings()
}

func (a *AppController) toggleNotchPreview() {
	if a.notchWin == nil {
		return
	}
	if a.lineRevealed || (a.view != nil && a.view.NotchState.Kind != NotchCollapsed) {
		a.retractClothesline()
	} else {
		a.revealClothesline(true, 0)
	}
}

func (a *AppController) syncNotchWindowBounds() {
	if a.notchWin != nil {
		applyNotchWindowTopmost(a.notchWin, a.notchWindowBoundsWithPrefs(a.view.NotchState.Kind))
	}
}

func (a *AppController) syncNotchVisibilityFromPrefs() {
	if a.notchWin == nil {
		return
	}
	a.ensurePrefs()
	if !a.prefs.Notch.Enabled {
		a.stopClotheslineTracker()
		a.retractClothesline()
		a.notchWin.Hide()
		return
	}
	a.syncNotchWindowBounds()
	a.startClotheslineTracker()
	if a.lineRevealed {
		a.notchWin.ShowInactive()
		orderFrontClothesline(a.notchWin)
	} else {
		a.notchWin.Hide()
	}
	a.refreshTrayMenu()
}

func (a *AppController) invalidateNotch() {
	// 先按最新内容（条目修订/挂载/偏好）同步窗口尺寸，再重绘：
	// 否则面板按新尺寸绘制却被旧小窗口裁切（卡片变多/固定状态变化时尤甚）。
	a.syncNotchWindowBounds()
	if a.notchWin != nil {
		a.notchWin.Invalidate()
	}
}

func (a *AppController) invalidateAll() { a.invalidateNotch() }

func (a *AppController) importFilesAsync(fromNotch bool) {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: "选择要导入到 assetry 的文件", ButtonLabel: "导入", Multiple: true})
		if err == nil && len(paths) > 0 {
			a.dispatchIngestToMain(func() { a.startFileIngest(paths, fromNotch) })
		}
	}()
}

func (a *AppController) pasteClipboardIntoLibrary(fromNotch bool) {
	if a.store == nil {
		return
	}
	// 017 M4：隐私剪贴板守卫——密码类/瞬态/自动生成内容或系统安全输入开启时跳过读取。
	if skip, reason := a.shouldSkipPasteboardRead(); skip {
		a.reportIngestNotice(model.NoticeInfo, capture.PrivacySkipMessage(reason), fromNotch)
		return
	}
	if paths, err := mygo.Clipboard.ReadFiles(); err == nil && len(paths) > 0 {
		a.startFileIngest(paths, fromNotch)
		return
	}
	if pngBytes, err := mygo.Clipboard.ReadFormat(transfer.PNG); err == nil && len(pngBytes) > 0 {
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
	a.reportIngestNotice(model.NoticeInfo, "剪贴板里现在没有可收容的图片、文字或链接", fromNotch)
}

func (a *AppController) handleDropTransfer(drop transfer.Drop, fromNotch bool) {
	if a.store == nil {
		return
	}
	if paths, err := drop.Data.Files(); err == nil && len(paths) > 0 {
		a.exitNotchDropToExpandedIfNeeded(fromNotch)
		a.startFileIngest(paths, fromNotch)
		return
	}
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
	var paths []string
	for _, m := range group.Members {
		if m.LocalFilePath != "" {
			if _, err := os.Stat(m.LocalFilePath); err == nil {
				paths = append(paths, m.LocalFilePath)
			}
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
	t.Background, t.Surface, t.SurfaceHover = ColorNotchBlack, ColorNotchCard, ColorNotchCardHov
	t.Border, t.Accent, t.AccentText = ColorNotchWhite.Alpha(0.14), ColorNotchAccent, ColorNotchBlack
	return t
}

func lightTheme() *ui.Theme {
	t := ui.LightTheme()
	t.Accent, t.AccentText = ColorNotchAccent, ui.Hex("#FFFFFF")
	return t
}
