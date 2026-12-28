package appui

import (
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
	"context"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type LaunchOptions struct {
	ExpandNotchOnLaunch, StartHidden, AllowMultiInstance bool
	CustomHubDataDir                                     string
}

// AppController 协调核心、Vue 3 主窗、原生 Metal 挂线、双槽浮窗、插件槽与后台队列。
type AppController struct {
	store                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            *core.LibraryStore
	view                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             *ViewState
	opts                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             LaunchOptions
	bitmaps                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          *notchThumbCache
	facadeSvc                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        *facade.Service
	notchWin, vueWin, trustedMiniWin, pluginMiniWin                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  *mygo.Window
	vueWebView, pluginSlotWV, trustedMiniWV, pluginMiniWV                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            *mygo.WebView
	tray                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             *mygo.Tray
	organizeEditor                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   organizeEditorMode
	lineReveal                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       LineRevealMachine
	lineScroll                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       ui.ScrollState
	linePreview                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      linePreviewState
	lineFlight                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       lineFlightState
	lineLastMetrics                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  ScreenMetrics
	bridge                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           bridgeState
	pluginSlot                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       pluginSlotState
	overlayToasts                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    []facade.OverlayToastDTO
	prefs, prefsPendingSnapshot                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      UIPreferences
	appReady, quitting, lineRevealed, lineDragActive, paceDelayedGrant, embeddingDrainedNotified, pluginRulesDone, trustedMiniHold, trustedMiniVisible, pluginMiniHold, pluginMiniVisible, captureWiringEnabled, captureSignalsOn, quitConfirmed, quitPromptOpen, quitChClosed, prefsInitialized, prefsDirty, prefsNeedsCorruptBackup, prefsQuitting, hotkeysWiringEnabled, startSilentOnLaunch                                                                                                                                                                      bool
	organizeTagDraft, organizeNoteDraft, lineCopiedKey, lineDraggingUID, linePendingDeleteUID, lineDragTempDir, lineFrameActionKey, docWatchItemID, docWatchPath, lastSelfSavePath, pluginSlotFor, pluginLoadedURL, trustedMiniEntry, trustedMiniKey, trustedMiniTitle, trustedMiniLoadedURL, pluginMiniPluginID, pluginMiniEntryKey, pluginMiniEntryID, pluginMiniPage, pluginMiniTitle, pluginMiniLoadedURL, miniActiveSlot, miniAnchorKey, captureLockPath, captureVersion, captureConflictKind, captureConflictMsg, captureConflictPath, prefsPath, prefsLoadErr string
	lineRevealChangedAt, lineCopiedUntil, lineLastGustAt, lastFocusScanAt, lastSelfSaveAt, trustedMiniHiddenSince, pluginMiniHiddenSince                                                                                                                                                                                                                                                                                                                                                                                                                             time.Time
	lineNextGustAfter, paceDelayUnit                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 time.Duration
	lineRetractHideGen, lineDragSeq, pluginSlotGen, trustedMiniGen, pluginMiniGen, ingestSeq, ingestBusyGen, prefsSaveGen                                                                                                                                                                                                                                                                                                                                                                                                                                            uint64
	ocrRunning, thumbRunning, aiSummaryRunning, visualRunning, embeddingRunning                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      int
	lastSelfSaveMtimeNs                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              int64
	linePanelOriginX, linePanelOriginY, linePanelW, linePanelH, lineScreenW                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          float32
	lineTickMu, lineHitRectsMu, ocrPoolMu, mountScanMu, mountWatchMu, docWatchMu, pluginPagesMu, pluginSlotMu, pluginSessionsMu, pluginRulesMu, pluginHandlerMu, miniMu, captureMu, quitMu, prefsMu, hotkeyMu                                                                                                                                                                                                                                                                                                                                                        sync.Mutex
	pluginMgrMu                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      sync.RWMutex
	aiInteractiveLocal                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               atomic.Int32
	aiInteractiveCooldownUntil                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       atomic.Int64
	aiInteractiveCooldownMu                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          sync.Mutex
	aiInteractiveCooldownTimer                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       *time.Timer
	quittingAtomic                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   atomic.Bool
	lineTickStop, quitCh                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             chan struct{}
	lineCardMotion                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   map[string]*lineCardAnim
	lineFalling                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      map[string]*lineFallingCard
	lineGapUIDs, lineFlyingUIDs, mountScanInProgress, capturePending                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 map[string]bool
	lineLandedAt                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     map[string]time.Time
	lineFlowSides                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    map[string]string
	lineHitRects                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     []LineRect
	lineDragDirs, registeredHotkeys                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  []string
	ocrPool                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          *ocrhelper.Pool
	ocrDispatch, thumbDispatch, aiSummaryDispatch, paceDispatch, embeddingDispatch, watchDispatch, pluginDispatch, captureDispatch, ingestDispatch                                                                                                                                                                                                                                                                                                                                                                                                                   func(func())
	ocrQueueOverride                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 ocrQueueBackend
	thumbQueueOverride                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               thumbQueueBackend
	aiSummaryOverride                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                aiSummaryQueueBackend
	embeddingQueueOverride                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           embeddingQueueBackend
	paceMon, paceOverride                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            *pace.Monitor
	pacePumpTimer, prefsSaveTimer                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    *time.Timer
	mountScanTriggerFn, hotkeyTriggerOverride                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        func(string)
	mountWatchers                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    map[string]*mountWatcherEntry
	docWatcher, captureWatcher                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       *mygo.FileWatcher
	docWatchCancel, captureWatchCancel                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               context.CancelFunc
	watchFilesFn                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     func(context.Context, string, mygo.FileWatchOptions) (*mygo.FileWatcher, error)
	docFileChangedFn                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 func(string, int64)
	pluginMgr, pluginHandlerMgr                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      *plugin.Manager
	pluginPages                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      *plugin.PageRegistry
	pluginSessions                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   map[string]*mygo.Session
	pluginRules                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      *mygo.ContentRules
	pluginHandler                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    http.Handler
	queueNotifyMu                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    sync.Mutex
	queueNotifySlots                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 map[string]*queueNotifySlot
	pluginSlotTimers                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 []func()
	pluginAfterFunc, ingestTimerFn                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   func(time.Duration, func()) func()
	pluginNowFn                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      func() time.Time
	pluginTrashOverride                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              func(string) error
	trustedMiniBlankStop, trustedMiniDestroyStop, pluginMiniBlankStop, pluginMiniDestroyStop, ingestBusyTimerStop, ingestCancelAllFn, ingestStoreCloseFn, appQuitFn                                                                                                                                                                                                                                                                                                                                                                                                  func()
	captureMgrOverride, captureMgr                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   *capture.Manager
	capturePrefsBackend                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              capture.PrefsBackend
	captureChecker                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   capture.ProcessChecker
	captureWaitFn                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    func(context.Context, string) (bool, string, error)
	captureXattrFn                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   func(string) bool
	captureRectFn                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    func(string) (capture.CaptureRect, bool)
	capturePasteTypesFn                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              func() []string
	captureSecureInputFn                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             func() bool
	captureRegisterFn                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                func(string, []string, []string) ([]model.AssetItem, error)
	activeIngests                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    map[uint64]*activeIngestBatch
	ingestRunJobFn                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   func(*ingest.IngestJob) (*ingest.PreparedIngest, error)
	ingestDiscardFn                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  func(*ingest.PreparedIngest) error
	ingestAbandonFn                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  func(*ingest.IngestJob)
	ingestBeginFilesFn                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               func([]string, bool) (*ingest.IngestBatch, []*ingest.IngestJob, error)
	ingestBeginImgFn                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 func([]byte, string, bool) (*ingest.IngestBatch, *ingest.IngestJob, error)
	ingestCommitFn                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   func(context.Context, *ingest.PreparedIngest) (model.AssetItem, ingest.CommitOutcome, error)
	ingestInFlightFn                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 func() int
	ingestWaitCleanupFn                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              func(time.Duration) int
	confirmQuitFn                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    func(int) bool
	hotkeyStatuses                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   []facade.HotkeyActionStatusDTO
	hotkeyRegistrarOverride                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          hotkeyRegistrar
	loginItemOverride                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                loginItemBackend
}

func Run(opts LaunchOptions) error {
	ctrl := &AppController{store: core.NewLibraryStore(), view: NewViewState(), opts: opts, bitmaps: newNotchThumbCache(), prefs: DefaultPreferences(), prefsInitialized: true, mountScanInProgress: make(map[string]bool)}
	ctrl.store.SetNotifier(ctrl)
	mygo.App.SetName(core.AppName)
	mygo.App.SetVersion(core.AppVersion)
	mygo.App.OnSecondInstance(func(args []string, _ string) { ctrl.handleSecondInstance(args) })
	if !opts.AllowMultiInstance && !mygo.App.RequestSingleInstanceLock() {
		return nil
	}
	ctrl.hotkeysWiringEnabled, ctrl.captureWiringEnabled, ctrl.startSilentOnLaunch = true, true, opts.StartHidden || mygo.App.WasOpenedAtLogin()
	ctrl.installCaptureSignalHandler(nil)
	ctrl.ensureOCRPool()
	ctrl.startPaceMonitor()
	if p, err := DefaultPreferencesPath(); err == nil {
		ctrl.setPreferencesPath(p)
		if err := ctrl.loadPreferencesFromPath(); err != nil {
			log.Printf("assetry/prefs: 加载界面偏好失败，已保留原文件并使用默认值: %v", err)
		}
	}
	if p, err := appconfig.DefaultHubPointerPath(); err == nil {
		ctrl.store.SetHubPointerPath(p)
	}
	if p, err := ai.DefaultAIConfigPath(); err == nil {
		ctrl.store.SetAIConfigPath(p)
	}
	pf := bridge.NewImageFetcher(bridge.ImageFetcherOptions{})
	ctrl.store.SetPosterFetcher(func(ctx context.Context, rawURL, referer string) ([]byte, error) {
		img, err := pf.Fetch(ctx, rawURL, referer, "")
		if err != nil {
			return nil, err
		}
		return img.Bytes, nil
	})
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.OnBeforeQuit(ctrl.handleBeforeQuit)
	mygo.App.OnActivate(func(hasVisible bool) { when(!hasVisible, ctrl.openPrimarySurface) })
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
		when(!a.store.CorruptState.IsActive, func() { a.view.MainBannerToast = "打开数据目录失败：" + err.Error() })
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
	when(n.Channel == model.NoticeChannelMain && n.Text != "", func() { a.notifyVueNotice(n.Text) })
	a.notifyVueStateChanged("notice")
	a.invalidateNotch()
}
func (a *AppController) setupAppMenu() {
	mi := func(label, acc string, fn func()) *mygo.MenuItem {
		return &mygo.MenuItem{Label: label, Accelerator: acc, Click: func(*mygo.MenuItem, *mygo.Window) { fn() }}
	}
	mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{{Role: mygo.RoleAppMenu}, {Label: "文件", Submenu: []*mygo.MenuItem{mi("打开 assetry 主窗口", "CmdOrCtrl+O", a.openPrimarySurface), mi("偏好设置…", "CmdOrCtrl+,", a.openVueSettings), mi("展开 / 收起顶部挂线", "CmdOrCtrl+K", a.toggleNotchPreview), mi("重新扫描挂载文件夹", "CmdOrCtrl+R", a.scanAllMountsAsync), mi("断开浏览器扩展连接", "", a.disconnectBrowserExtensions), mygo.Separator(), {Role: mygo.RoleClose}}}, {Role: mygo.RoleEditMenu}, {Role: mygo.RoleWindowMenu}}))
}
func (a *AppController) setupWindows() {
	when(a.opts.ExpandNotchOnLaunch, func() {
		a.lineRevealed, a.view.IsNotchPinned = true, true
		a.lineReveal.MarkOpenedOnPurpose()
		a.view.NotchState = NotchPresentationState{Kind: NotchExpanded}
	})
	nb := a.notchWindowBoundsWithPrefs(a.view.NotchState.Kind)
	a.notchWin = mygo.NewWindow(mygo.WindowOptions{Title: "assetry-clothesline", X: nb.X, Y: nb.Y, Width: nb.Width, Height: nb.Height, Frameless: true, Transparent: true, AlwaysOnTop: true, DisableResize: true, DisableMove: true, DisableShadow: true, Panel: true, Hidden: true, Content: ui.View(a.renderNotchView)})
	a.notchWin.SetVisibleOnAllWorkspaces(true)
	a.notchWin.SetIgnoreMouseEvents(true)
	a.notchWin.OnClose(func(e *mygo.CloseEvent) { when(!a.quitting, func() { e.PreventDefault(); a.retractClothesline() }) })
}
func (a *AppController) openPrimarySurface() { a.showVueMainWindow() }
func (a *AppController) onLibraryBound() {
	a.bitmaps.clear()
	a.stopDocumentWatch()
	a.syncMountWatchers()
	a.initPluginManager()
	a.clearPluginSlotOnRebind()
	a.destroyPluginMiniSlot()
	a.initCaptureOnLibraryBound()
	silent := a.startSilentOnLaunch && (a.store == nil || !a.store.CorruptState.IsActive)
	a.startSilentOnLaunch = false
	when(!silent, a.showVueMainWindow)
	a.syncNotchWindowBounds()
	a.invalidateAll()
	if q := a.ocrQueue(); q != nil {
		_ = q.ResetInterruptedOCR()
	}
	if q := a.thumbQueue(); q != nil {
		_ = q.ResetInterruptedThumb()
		_, _ = q.RepairMissingThumbs()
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
		when(a.organizeEditor == organizeEditorNone, func() {
			when(a.prefs.Notch.ShowOrganizeHint, func() { a.view.EnterOrganizeToast(item.ID) })
			when(!a.prefs.Notch.ShowOrganizeHint, func() { a.view.NotchState = NotchPresentationState{Kind: NotchExpanded} })
			a.revealClothesline(false, linePeekDuration)
		})
	} else if a.appReady && a.prefs.Notch.Enabled && isLineScreenshotItem(*item, a.screenshotsMountID()) {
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
	when(a.notchWin != nil, func() {
		if a.lineRevealed || (a.view != nil && a.view.NotchState.Kind != NotchCollapsed) {
			a.retractClothesline()
		} else {
			a.revealClothesline(true, 0)
		}
	})
}
func (a *AppController) syncNotchWindowBounds() {
	when(a.notchWin != nil, func() { applyNotchWindowTopmost(a.notchWin, a.notchWindowBoundsWithPrefs(a.view.NotchState.Kind)) })
}
func (a *AppController) invalidateNotch() {
	a.syncNotchWindowBounds()
	when(a.notchWin != nil, func() { a.notchWin.Invalidate() })
}
func (a *AppController) invalidateAll() { a.invalidateNotch() }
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
func (a *AppController) pasteClipboardIntoLibrary(fromNotch bool) {
	if a.store == nil {
		return
	}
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
	when(fromNotch, func() { a.view.ExitNotchDropTarget(); a.syncNotchWindowBounds() })
}
func primaryCopyText(item model.AssetItem) string {
	if item.Kind == model.AssetKindLink && item.SourceURL != "" {
		return item.SourceURL
	}
	if model.IsXPostItem(item) {
		p := model.ParseExternalPost(item)
		if s := firstNonEmpty(p.Text, p.QuotedText); s != "" {
			return s
		}
	}
	return pick(strings.TrimSpace(item.Note) != "", item.Note, pick(item.OCR.ExtractedText() != "", item.OCR.ExtractedText(), item.Title))
}
func darkTheme() *ui.Theme {
	t := ui.DarkTheme()
	t.Background, t.Surface, t.SurfaceHover, t.Border, t.Accent, t.AccentText = ColorNotchBlack, ColorNotchCard, ColorNotchCardHov, ColorNotchWhite.Alpha(0.14), ColorNotchAccent, ColorNotchBlack
	return t
}
func lightTheme() *ui.Theme {
	t := ui.LightTheme()
	t.Accent, t.AccentText = ColorNotchAccent, ui.Hex("#FFFFFF")
	return t
}
