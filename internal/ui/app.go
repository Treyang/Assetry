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

const (
	workerMaxConcurrency = 2
	// embeddingMaxConcurrency 是语义嵌入后台并发上限（Swift 常驻池 2 槽 / API 并发同口径）。
	embeddingMaxConcurrency = 2
	focusScanMinInterval    = 5 * time.Second
)

type ocrQueueBackend interface {
	NextOCRJob() (core.OCRJob, bool, error)
	CompleteOCR(job core.OCRJob, res ocrhelper.OCRHelperResult, runErr error) error
	OCRContext() (context.Context, context.CancelFunc)
	ResetInterruptedOCR() error
}

type thumbQueueBackend interface {
	NextThumbJob() (core.ThumbJob, bool, error)
	CompleteThumb(job core.ThumbJob, res ocrhelper.OCRHelperResult, runErr error) error
	ThumbContext() (context.Context, context.CancelFunc)
	RunThumbJob(ctx context.Context, job core.ThumbJob) (ocrhelper.OCRHelperResult, error)
	ResetInterruptedThumb() error
	RepairMissingThumbs() (int, error)
}

type aiSummaryQueueBackend interface {
	NextAISummaryJob() (core.AISummaryJob, bool, error)
	RunAISummaryJob(ctx context.Context, job core.AISummaryJob) (string, error)
	CompleteAISummary(job core.AISummaryJob, title string, runErr error) error
	AISummaryContext() (context.Context, context.CancelFunc)
	ResetInterruptedAISummary() error
}

type aiSummaryFullQueueBackend interface {
	RunAISummaryJobFull(ctx context.Context, job core.AISummaryJob) (ai.AISummaryOutput, error)
	CompleteAISummaryOutput(job core.AISummaryJob, out ai.AISummaryOutput, runErr error) error
}

type embeddingQueueBackend interface {
	NextEmbeddingJob() (core.EmbeddingJob, bool, error)
	RunEmbeddingJob(ctx context.Context, job core.EmbeddingJob) ([]float32, string, error)
	CompleteEmbedding(job core.EmbeddingJob, vec []float32, actualModelKey string, runErr error) error
	EmbeddingContext() (context.Context, context.CancelFunc)
}

type ocrClientProvider interface {
	OCRClient() ocrhelper.OCRClient
}

type defaultOCRClient struct{}

func (defaultOCRClient) Run(ctx context.Context, req ocrhelper.OCRRequest) (ocrhelper.OCRHelperResult, error) {
	binPath, err := ocrhelper.ResolveOCRHelperPath()
	if err != nil {
		return ocrhelper.OCRHelperResult{}, err
	}
	return ocrhelper.SwiftOCRHelperClient{BinaryPath: binPath}.Run(ctx, req)
}

type LaunchOptions struct {
	ExpandNotchOnLaunch bool
	CustomHubDataDir    string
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

	notchHoverAt      time.Time
	notchLeaveAt      time.Time
	notchQuickDraft   string
	organizeEditor    organizeEditorMode
	organizeTagDraft  string
	organizeNoteDraft string

	// 017 M3 挂线行状态：待确认删除的条目 UID、拖出临时副本目录、每帧已消费的卡片动作键。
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
}

func Run(opts LaunchOptions) error {
	ctrl := &AppController{
		store: core.NewLibraryStore(), view: NewViewState(), opts: opts,
		bitmaps: newNotchThumbCache(), prefs: DefaultPreferences(),
		prefsInitialized: true, mountScanInProgress: make(map[string]bool),
	}
	ctrl.store.SetNotifier(ctrl)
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
		ctrl.setupWindows()
		ctrl.ensureVueShellProtocols()
		ctrl.startBridgeServer()
		ctrl.launchHubOnStart(opts.CustomHubDataDir)
		ctrl.syncNotchVisibilityFromPrefs()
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
				{Label: "展开 / 收起顶部刘海", Accelerator: "CmdOrCtrl+K", Click: func(*mygo.MenuItem, *mygo.Window) { a.toggleNotchPreview() }},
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
		a.view.IsNotchPinned = true
		a.view.NotchState = NotchPresentationState{Kind: NotchExpanded}
	}
	nb := a.notchWindowBoundsWithPrefs(a.view.NotchState.Kind)
	a.notchWin = mygo.NewWindow(mygo.WindowOptions{
		Title: "assetry-notch", X: nb.X, Y: nb.Y, Width: nb.Width, Height: nb.Height,
		Frameless: true, Transparent: true, AlwaysOnTop: true, DisableResize: true,
		DisableMove: true, DisableShadow: true, Panel: true, Hidden: true,
		Content: ui.View(a.renderNotchView),
	})
	a.notchWin.SetVisibleOnAllWorkspaces(true)
	a.notchWin.OnClose(func(e *mygo.CloseEvent) {
		if !a.quitting {
			e.PreventDefault()
			a.notchWin.Hide()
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
	a.showVueMainWindow()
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
	a.pumpOCR()
	a.pumpThumb()
	a.pumpAISummary()
	a.pumpVisual()
	a.pumpEmbeddings()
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
			a.syncNotchWindowBounds()
		}
	}
	a.invalidateAll()
	a.notifyVueStateChanged("ingest")
	a.pumpOCR()
	a.pumpThumb()
	a.pumpAISummary()
	a.pumpEmbeddings()
}

func (a *AppController) canPumpQueue(customDispatch func(func())) bool {
	if a.quitting || a.store == nil || !a.store.HasActiveLibrary() || a.store.IsLibraryReadOnly || a.store.IsLibraryDisconnected {
		return false
	}
	return customDispatch != nil || a.appReady
}

func (a *AppController) runOnMainSafe(custom func(func()), fn func()) {
	if custom != nil {
		custom(fn)
		return
	}
	if !a.quittingAtomic.Load() {
		mygo.RunOnMain(fn)
	}
}

func (a *AppController) ocrQueue() ocrQueueBackend {
	if a.ocrQueueOverride != nil {
		return a.ocrQueueOverride
	}
	if a.store == nil {
		return nil
	}
	return a.store
}

// ensureOCRPool 懒创建并持有共享常驻进程池，同时注入 core 的 OCR 与缩略图客户端，
// 让识别与缩略图两条队列共用同一长连接池；退出后返回 nil 不再重建。
func (a *AppController) ensureOCRPool() *ocrhelper.Pool {
	a.ocrPoolMu.Lock()
	defer a.ocrPoolMu.Unlock()
	if a.ocrPool != nil {
		return a.ocrPool
	}
	if a.quittingAtomic.Load() {
		return nil
	}
	pool := ocrhelper.NewPool(ocrhelper.PoolOptions{
		OnFallback: func(reason string) {
			log.Printf("assetry/ocr: 常驻 Helper 已降级为单次调用：%s", reason)
		},
	})
	a.ocrPool = pool
	if a.store != nil {
		a.store.SetOCRClient(pool)
		a.store.SetThumbClient(pool)
	}
	return pool
}

// closeOCRPool 关闭共享进程池（幂等），在退出收尾路径调用，绝不留孤儿 Helper 进程。
func (a *AppController) closeOCRPool() {
	a.ocrPoolMu.Lock()
	pool := a.ocrPool
	a.ocrPool = nil
	a.ocrPoolMu.Unlock()
	if pool != nil {
		if err := pool.Close(); err != nil {
			log.Printf("assetry/ocr: 关闭常驻进程池失败: %v", err)
		}
	}
}

func (a *AppController) resolveOCRClient() ocrhelper.OCRClient {
	if a.ocrQueue() != nil {
		if p, ok := a.ocrQueue().(ocrClientProvider); ok {
			if c := p.OCRClient(); c != nil {
				return c
			}
		}
	}
	if pool := a.ensureOCRPool(); pool != nil {
		return pool
	}
	return defaultOCRClient{}
}

func (a *AppController) pumpOCR() {
	q := a.ocrQueue()
	if !a.canPumpQueue(a.ocrDispatch) || q == nil || !a.paceAllowsPump() {
		return
	}
	client := a.resolveOCRClient()
	for a.ocrRunning < workerMaxConcurrency {
		job, ok, err := q.NextOCRJob()
		if err != nil || !ok {
			return
		}
		ctx, cancel := q.OCRContext()
		a.ocrRunning++
		go func(job core.OCRJob) {
			defer cancel()
			res, runErr := client.Run(ctx, ocrhelper.OCRRequest{Op: ocrhelper.OCROpOCR, Path: job.AbsolutePath})
			a.runOnMainSafe(a.ocrDispatch, func() {
				a.ocrRunning = max(0, a.ocrRunning-1)
				if a.quitting {
					return
				}
				if err := q.CompleteOCR(job, res, runErr); err != nil {
					log.Printf("assetry/ocr: 写入结果失败(%s): %v", job.ItemID, err)
				}
				a.notifyVueStateChanged("ocr")
				a.invalidateNotch()
				a.pumpOCR()
				// 018 M5：OCR 新文本就绪后顺带补文本嵌入（源哈希变化自动重嵌）。
				a.pumpEmbeddings()
			})
		}(job)
	}
}

func (a *AppController) thumbQueue() thumbQueueBackend {
	if a.thumbQueueOverride != nil {
		return a.thumbQueueOverride
	}
	if a.store == nil {
		return nil
	}
	return a.store
}

func (a *AppController) pumpThumb() {
	q := a.thumbQueue()
	if !a.canPumpQueue(a.thumbDispatch) || q == nil || !a.paceAllowsPump() {
		return
	}
	// 与 OCR 共用常驻进程池：thumbClient 已在 ensureOCRPool 注入，RunThumbJob 零改动受益。
	a.ensureOCRPool()
	for a.thumbRunning < workerMaxConcurrency {
		job, ok, err := q.NextThumbJob()
		if err != nil || !ok {
			return
		}
		ctx, cancel := q.ThumbContext()
		a.thumbRunning++
		go func(job core.ThumbJob) {
			defer cancel()
			res, runErr := q.RunThumbJob(ctx, job)
			a.runOnMainSafe(a.thumbDispatch, func() {
				a.thumbRunning = max(0, a.thumbRunning-1)
				if a.quitting {
					return
				}
				if err := q.CompleteThumb(job, res, runErr); err != nil {
					log.Printf("assetry/thumb: 写入结果失败(%s): %v", job.ItemID, err)
				} else if a.bitmaps != nil && job.OutPath != "" {
					a.bitmaps.evict(job.OutPath)
					a.bitmaps.evict(strings.TrimSuffix(job.OutPath, ".tmp"))
				}
				a.notifyVueStateChanged("thumb")
				a.invalidateNotch()
				a.pumpThumb()
				// 018 M2：缩略图就绪后顺带补视觉派生（轻量补齐领取统一走 pumpVisual，节流同口径）。
				if runErr == nil {
					a.pumpVisual()
				}
			})
		}(job)
	}
}

func (a *AppController) aiSummaryQueue() aiSummaryQueueBackend {
	if a.aiSummaryOverride != nil {
		return a.aiSummaryOverride
	}
	if a.store == nil {
		return nil
	}
	return a.store
}

// beginInteractiveAILocal 登记一次打向本机环回地址的交互式 AI 动作（任意协程可调，原子计数）。
func (a *AppController) beginInteractiveAILocal() {
	a.aiInteractiveLocal.Add(1)
}

// endInteractiveAILocal 结束一次交互式本地推理；计数归零时自动恢复补泵后台摘要队列。
func (a *AppController) endInteractiveAILocal() {
	if a.aiInteractiveLocal.Add(-1) <= 0 {
		a.aiInteractiveLocal.Store(0)
		a.runOnMainSafe(a.aiSummaryDispatch, func() { a.pumpAISummary() })
	}
}

func (a *AppController) interactiveAILocalActive() bool {
	return a.aiInteractiveLocal.Load() > 0
}

func (a *AppController) pumpAISummary() {
	// 交互式本地推理进行中：暂停领取新的后台摘要任务（已在飞的任务自然收尾，不强杀）。
	if a.aiInteractiveLocal.Load() > 0 {
		return
	}
	q := a.aiSummaryQueue()
	if !a.canPumpQueue(a.aiSummaryDispatch) || q == nil || !a.paceAllowsPump() {
		return
	}
	for a.aiSummaryRunning < workerMaxConcurrency {
		job, ok, err := q.NextAISummaryJob()
		if err != nil || !ok {
			return
		}
		ctx, cancel := q.AISummaryContext()
		a.aiSummaryRunning++
		go func(job core.AISummaryJob) {
			defer cancel()
			var complete func() error
			if fullQ, ok := q.(aiSummaryFullQueueBackend); ok {
				out, runErr := fullQ.RunAISummaryJobFull(ctx, job)
				complete = func() error { return fullQ.CompleteAISummaryOutput(job, out, runErr) }
			} else {
				title, runErr := q.RunAISummaryJob(ctx, job)
				complete = func() error { return q.CompleteAISummary(job, title, runErr) }
			}
			a.runOnMainSafe(a.aiSummaryDispatch, func() {
				a.aiSummaryRunning = max(0, a.aiSummaryRunning-1)
				if a.quitting {
					return
				}
				if err := complete(); err != nil {
					log.Printf("assetry/ai: 回写摘要失败(%s): %v", job.GroupKey, err)
				}
				a.notifyVueStateChanged("ai:summary")
				a.pumpAISummary()
			})
		}(job)
	}
}

// ---- 018 M2 系统负载节流（pace）接线 ----

func (a *AppController) paceMonitor() *pace.Monitor {
	if a.paceOverride != nil {
		return a.paceOverride
	}
	return a.paceMon
}

func (a *AppController) paceDecision() pace.Decision {
	if m := a.paceMonitor(); m != nil {
		return m.Decision()
	}
	return pace.NormalDecision()
}

// paceGate 按当前决策给出门控：paused 时停止领取；reduced 时返回延后时长（倍率 × 1 秒基数）。
func (a *AppController) paceGate() (paused bool, delay time.Duration) {
	d := a.paceDecision()
	if d.PauseBackground {
		return true, 0
	}
	if d.Level == pace.LevelReduced {
		unit := a.paceDelayUnit
		if unit <= 0 {
			unit = time.Second
		}
		return false, time.Duration(float64(unit) * d.IntervalMultiplier)
	}
	return false, 0
}

// paceAllowsPump 是五条后台队列共用的领取门控（paused 不领、reduced 安排延后重泵并在定时器回调内放行本轮）。
func (a *AppController) paceAllowsPump() bool {
	paused, delay := a.paceGate()
	if paused {
		return false
	}
	if delay > 0 {
		if a.paceDelayedGrant {
			return true
		}
		a.schedulePaceDelayedPumps(delay)
		return false
	}
	return true
}

func (a *AppController) schedulePaceDelayedPumps(delay time.Duration) {
	if delay <= 0 {
		delay = time.Second
	}
	if a.pacePumpTimer != nil {
		return
	}
	a.pacePumpTimer = time.AfterFunc(delay, func() {
		a.runOnMainSafe(a.paceDispatch, func() {
			a.pacePumpTimer = nil
			if a.quitting {
				return
			}
			a.paceDelayedGrant = true
			defer func() { a.paceDelayedGrant = false }()
			a.pumpOCR()
			a.pumpThumb()
			a.pumpAISummary()
			a.pumpVisual()
			a.pumpEmbeddings()
		})
	})
}

// startPaceMonitor 生产启动 5 秒轮询 Monitor 并订阅决策变化（重复调用无副作用；单测注入 override 时跳过）。
func (a *AppController) startPaceMonitor() {
	if a.paceMon != nil || a.paceOverride != nil {
		return
	}
	m := pace.NewMonitor(nil, pace.DefaultPollInterval)
	m.Subscribe(func(d pace.Decision) { a.onPaceDecision(d) })
	a.paceMon = m
	m.Start()
}

// stopPaceMonitor 停机并回收延后定时器（幂等；退出收尾经 flushPreferences 调用）。
func (a *AppController) stopPaceMonitor() {
	if a.pacePumpTimer != nil {
		a.pacePumpTimer.Stop()
		a.pacePumpTimer = nil
	}
	if a.paceMon != nil {
		a.paceMon.Close()
		a.paceMon = nil
	}
}

// onPaceDecision 把决策变化投递主线程：推送 pace-changed 事件，恢复非暂停时补泵各后台队列。
func (a *AppController) onPaceDecision(d pace.Decision) {
	a.runOnMainSafe(a.paceDispatch, func() {
		if a.quitting {
			return
		}
		a.emitPaceChanged(d)
		if !d.PauseBackground {
			a.pumpOCR()
			a.pumpThumb()
			a.pumpAISummary()
			a.pumpVisual()
			a.pumpEmbeddings()
		}
	})
}

// pumpVisual 轻量补齐历史条目的视觉派生（已有缩略图但缺 item_visual）：
// 单并发在 worker 计算 BlurHash 与主色板，主线程回写并推进修订（CompleteVisual），节流与其它队列同口径。
// 计算失败不连环重泵（避免对坏缩略图忙循环），等待下次库绑定/缩略图就绪/pace 恢复再触发。
func (a *AppController) pumpVisual() {
	if a.store == nil || a.quitting || !a.store.HasActiveLibrary() ||
		a.store.IsLibraryReadOnly || a.store.IsLibraryDisconnected || !a.paceAllowsPump() {
		return
	}
	for a.visualRunning < 1 {
		job, ok, err := a.store.NextVisualBackfillJob()
		if err != nil {
			log.Printf("assetry/visual: 领取补齐任务失败: %v", err)
			return
		}
		if !ok {
			return
		}
		ctx := context.Background()
		a.visualRunning++
		go func(job core.VisualJob) {
			info, runErr := a.store.RunVisualJob(ctx, job)
			a.runOnMainSafe(nil, func() {
				a.visualRunning = max(0, a.visualRunning-1)
				if a.quitting {
					return
				}
				if err := a.store.CompleteVisual(job, info, runErr); err != nil {
					log.Printf("assetry/visual: 回写视觉派生失败(%s): %v", job.ItemID, err)
					return
				}
				if runErr != nil {
					return
				}
				a.notifyVueStateChanged("visual")
				a.pumpVisual()
			})
		}(job)
		return
	}
}

func (a *AppController) embeddingQueue() embeddingQueueBackend {
	if a.embeddingQueueOverride != nil {
		return a.embeddingQueueOverride
	}
	if a.store == nil {
		return nil
	}
	return a.store
}

// pumpEmbeddings 泵送语义嵌入后台队列（018 M5）：主线程领取任务，goroutine 计算向量后回主线程写库并续泵。
// 受 pace 节流（paused 不领、reduced 延后重泵，与 OCR/AI 同口径），并发上限 2；
// 退出/切库时 store 推进 embedGeneration 作废在途结果，pump 见 quitting 直接停泵。
func (a *AppController) pumpEmbeddings() {
	q := a.embeddingQueue()
	if !a.canPumpQueue(a.embeddingDispatch) || q == nil || !a.paceAllowsPump() {
		return
	}
	// 图片特征与文本回退嵌入都经同一常驻 Swift 池（已在 ensureOCRPool 注入 store）。
	a.ensureOCRPool()
	for a.embeddingRunning < embeddingMaxConcurrency {
		job, ok, err := q.NextEmbeddingJob()
		if err != nil {
			log.Printf("assetry/embeddings: 领取嵌入任务失败: %v", err)
			return
		}
		if !ok {
			if a.embeddingRunning == 0 && !a.embeddingDrainedNotified {
				a.embeddingDrainedNotified = true
				a.notifyVueStateChanged("embeddings")
			}
			return
		}
		a.embeddingDrainedNotified = false
		ctx, cancel := q.EmbeddingContext()
		a.embeddingRunning++
		go func(job core.EmbeddingJob) {
			defer cancel()
			vec, actualModelKey, runErr := q.RunEmbeddingJob(ctx, job)
			a.runOnMainSafe(a.embeddingDispatch, func() {
				a.embeddingRunning = max(0, a.embeddingRunning-1)
				if a.quitting {
					return
				}
				if err := q.CompleteEmbedding(job, vec, actualModelKey, runErr); err != nil {
					log.Printf("assetry/embeddings: 回写嵌入向量失败(%s): %v", job.ItemID, err)
				}
				a.pumpEmbeddings()
			})
		}(job)
	}
}

func (a *AppController) scanAllMountsAsync() {
	if a.store == nil || !a.store.IsHubMode() || a.quitting {
		return
	}
	a.store.RefreshMountOnlineStates()
	for _, m := range a.store.Mounts() {
		if m.State == model.MountStateOnline {
			a.scanSingleMountAsync(m.UID)
		}
	}
}

func (a *AppController) scanSingleMountAsync(mountUID string) {
	if a.store == nil || !a.store.IsHubMode() || a.quitting {
		return
	}
	m, ok := a.store.MountByUID(strings.TrimSpace(mountUID))
	if !ok || m.State != model.MountStateOnline || strings.TrimSpace(m.RootPath) == "" {
		return
	}
	a.mountScanMu.Lock()
	if a.mountScanInProgress == nil {
		a.mountScanInProgress = make(map[string]bool)
	}
	if a.mountScanInProgress[m.UID] {
		a.mountScanMu.Unlock()
		return
	}
	a.mountScanInProgress[m.UID] = true
	a.mountScanMu.Unlock()

	go func(mount model.Mount) {
		defer func() {
			a.mountScanMu.Lock()
			delete(a.mountScanInProgress, mount.UID)
			a.mountScanMu.Unlock()
		}()
		snap, err := core.ScanMountFilesAsync(context.Background(), mount, core.DefaultMountScanMaxFiles)
		if err != nil {
			log.Printf("assetry/mount: 扫描挂载 %s 失败: %v", mount.DisplayName, err)
			return
		}
		a.runOnMainSafe(nil, func() {
			if a.quitting || a.store == nil {
				return
			}
			res, applyErr := a.store.ApplyMountScanSnapshot(snap)
			if applyErr != nil {
				log.Printf("assetry/mount: 应用扫描快照 %s 失败: %v", mount.DisplayName, applyErr)
				return
			}
			if res.Added > 0 || res.Updated > 0 || res.Missing > 0 || res.Restored > 0 || res.Renamed > 0 || res.Purged > 0 {
				a.notifyVueStateChanged("mount:scan")
				a.invalidateNotch()
				a.pumpOCR()
				a.pumpThumb()
				a.pumpEmbeddings()
			}
			a.syncMountWatchers()
		})
	}(m)
}

func (a *AppController) onVueWindowFocus() {
	if m := a.paceMonitor(); m != nil {
		m.SetFocused(true)
	}
	if a.quitting || a.store == nil || !a.store.IsHubMode() {
		return
	}
	// 017 M4：每次聚焦先感知运行期外部篡改（不受下方扫描节流影响）。
	a.checkCaptureExternalOverride()
	now := time.Now()
	if !a.lastFocusScanAt.IsZero() && now.Sub(a.lastFocusScanAt) < focusScanMinInterval {
		return
	}
	a.lastFocusScanAt = now
	a.syncMountWatchers()
	a.scanAllMountsAsync()
}

func (a *AppController) toggleNotchPreview() {
	if a.notchWin == nil {
		return
	}
	if a.view.NotchState.Kind == NotchCollapsed {
		a.view.IsNotchPinned = true
		a.view.ExpandNotch(a.store)
	} else {
		a.view.IsNotchPinned = false
		a.view.CollapseNotchIfUnpinned()
	}
	a.syncNotchWindowBounds()
	a.notchWin.Show()
	a.invalidateNotch()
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
		a.organizeEditor = organizeEditorNone
		a.view.IsNotchPinned = false
		a.view.CollapseNotchIfUnpinned()
		a.notchWin.Hide()
		return
	}
	a.syncNotchWindowBounds()
	a.notchWin.ShowInactive()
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
