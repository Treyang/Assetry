package appui

import (
	"assetry/frontend"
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
	"cmp"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	iofs "io/fs"
	"log"
	"math"
	"net/http"
	"path"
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
	builtinEditors                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   map[string]*mygo.WebView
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
	overlayTooltip                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   facade.OverlayTooltipDTO
	prefs, prefsPendingSnapshot                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      UIPreferences
	appReady, quitting, lineRevealed, lineDragActive, vueDragActive, paceDelayedGrant, embeddingDrainedNotified, pluginRulesDone, trustedMiniHold, trustedMiniVisible, pluginMiniHold, pluginMiniVisible, captureWiringEnabled, captureSignalsOn, quitConfirmed, quitPromptOpen, quitChClosed, prefsInitialized, prefsDirty, prefsNeedsCorruptBackup, prefsQuitting, hotkeysWiringEnabled, startSilentOnLaunch                                                                                                                                                       bool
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
		img, err := pf.Fetch(ctx, rawURL, "", referer)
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
			a.view.NotchState = NotchPresentationState{Kind: NotchExpanded}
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
		a.startClotheslineTracker()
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

const (
	NotchDropWidth, NotchDropHeight, NotchOrganizeWidth, NotchOrganizeHeight float32 = 420, 104, 520, 62
	MainWindowWidth, MainWindowHeight, MainWindowMinW, MainWindowMinH                = 1120, 740, 860, 560
)

var (
	ColorNotchBlack, ColorNotchCard, ColorNotchCardHov = ui.Hex("#1C1C1E"), ui.Hex("#2C2C2E"), ui.Hex("#3A3A3C")
	ColorNotchAccent, ColorNotchGreen, ColorNotchWarn  = ui.Hex("#DFA183"), ui.Hex("#4CA86B"), ui.Hex("#B86E1A")
	ColorNotchWhite                                    = ui.Hex("#F8F8FA")
)

func mapSlice[A, B any](in []A, fn func(A) B) []B {
	out := make([]B, len(in))
	for i, v := range in {
		out[i] = fn(v)
	}
	return out
}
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
func callIf(fn func()) {
	if fn != nil {
		fn()
	}
}
func withLock(mu *sync.Mutex, fn func()) { mu.Lock(); defer mu.Unlock(); fn() }
func lockGet[T any](mu *sync.Mutex, fn func() T) T {
	mu.Lock()
	defer mu.Unlock()
	return fn()
}
func posOr[T cmp.Ordered](v, fb T) T {
	var z T
	return pick(v > z, v, fb)
}
func clampOrd[T cmp.Ordered](v, lo, hi T) T { return max(lo, min(hi, v)) }
func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if t := strings.TrimSpace(s); t != "" {
			return t
		}
	}
	return ""
}
func winAlive(w *mygo.Window) bool { return w != nil && !w.IsDestroyed() }
func wvAlive(w *mygo.WebView) bool { return w != nil && !w.IsDestroyed() }
func rectFromLine(r LineRect) mygo.Rectangle {
	return mygo.Rectangle{X: int(math.Round(float64(r.X))), Y: int(math.Round(float64(r.Y))), Width: max(1, int(math.Round(float64(r.W)))), Height: max(1, int(math.Round(float64(r.H))))}
}
func newOverlayWindow(title string, r LineRect, view func(*ui.Context)) *mygo.Window {
	rc := rectFromLine(r)
	w := mygo.NewWindow(mygo.WindowOptions{Title: title, X: rc.X, Y: rc.Y, Width: rc.Width, Height: rc.Height, Frameless: true, Transparent: true, AlwaysOnTop: true, DisableResize: true, DisableMove: true, DisableShadow: true, Panel: true, Hidden: true, Content: ui.View(view)})
	w.SetVisibleOnAllWorkspaces(true)
	return w
}

// 水平直挂绳（无弧线），32 像素 2× Retina 整像素对齐：双短夹居中悬挂两张圆角卡片。
// 预渲染为黑色透明模板，明暗着色交由 macOS 菜单栏。
//
//go:embed clothesline.png
var trayIconPNG []byte

func (a *AppController) setupTray() {
	if a == nil || !a.appReady || a.quitting || a.tray != nil {
		return
	}
	t, err := mygo.NewTray(mygo.TrayOptions{ID: "assetry-clothesline", Icon: trayIconPNG, IconIsTemplate: true, ToolTip: "assetry 顶部挂线", Menu: a.buildTrayMenu()})
	if err != nil {
		log.Printf("assetry/tray: 创建菜单栏状态图标失败: %v", err)
		return
	}
	a.tray = t
}
func (a *AppController) buildTrayMenu() *mygo.Menu {
	mi := func(label string, fn func()) *mygo.MenuItem {
		return &mygo.MenuItem{Label: label, Click: func(*mygo.MenuItem, *mygo.Window) { fn() }}
	}
	toggle := pick(a.view != nil && a.view.NotchState.Kind != NotchCollapsed, "收起挂线", "展开挂线")
	return mygo.NewMenu([]*mygo.MenuItem{
		mi(toggle, a.toggleNotchPreview), mi("打开 assetry 主窗口", a.openPrimarySurface), mygo.Separator(),
		mi("粘贴剪贴板到素材库", func() { a.pasteClipboardIntoLibrary(true) }), mi("清空最近截图", a.clearFlowFromLine), mygo.Separator(),
		mi("偏好设置…", a.openVueSettings), mygo.Separator(), mi("退出 assetry", a.triggerAppQuit),
	})
}
func (a *AppController) refreshTrayMenu() {
	when(a != nil && a.tray != nil && !a.quitting, func() { a.tray.SetMenu(a.buildTrayMenu()) })
}
func (a *AppController) cleanupTray() {
	when(a != nil && a.tray != nil, func() { a.tray.Destroy(); a.tray = nil })
}

var (
	vueStateChangedEvent, vueFileChangedEvent         = mygo.NewEvent[map[string]string]("assetry:changed"), mygo.NewEvent[map[string]string]("assetry:file-changed")
	vueOpenSettingsEvent, vueSelectItemEvent          = mygo.NewEvent[map[string]string]("assetry:open-settings"), mygo.NewEvent[map[string]string]("assetry:select-item")
	vueNoticeEvent, vueOpenPluginPageEvent            = mygo.NewEvent[map[string]string]("assetry:notice"), mygo.NewEvent[map[string]string]("assetry:open-plugin-page")
	vuePluginPageCloseEvent, vuePluginPageResizeEvent = mygo.NewEvent[map[string]string]("assetry:plugin-page-close"), mygo.NewEvent[map[string]string]("assetry:plugin-page-resize")
	vueToastActionEvent                               = mygo.NewEvent[map[string]string]("assetry:toast-action")
	vueWorkDropEvent                                  = mygo.NewEvent[map[string]string]("assetry:work-drop")
	// 031：批量收容提交后发现库内已有同 sha256 副本时异步提醒，不打断批量流程。
	vueDuplicatesFoundEvent                 = mygo.NewEvent[map[string]string]("assetry:duplicates-found")
	vueLineFilterEvent, vuePaceChangedEvent = mygo.NewEvent[map[string]string]("assetry:line-filter"), mygo.NewEvent[paceChangedPayload]("assetry:pace-changed")
	vueShellRegisterOnce                    sync.Once
)

type paceChangedPayload struct {
	Level          string `json:"level"`
	Thermal        string `json:"thermal"`
	MemoryPressure string `json:"memoryPressure"`
	OnBattery      bool   `json:"onBattery"`
	MotionPaused   bool   `json:"motionPaused"`
}

func (a *AppController) buildFacadeService() *facade.Service {
	if a.facadeSvc != nil {
		return a.facadeSvc
	}
	a.facadeSvc = facade.NewService(facade.Options{
		Store: a.store, RunOnMain: a.facadeRunOnMain,
		System: facade.SystemHooks{
			OpenHandler: func(action, target string) error {
				lower := strings.ToLower(strings.TrimSpace(target))
				switch action {
				case "reveal":
					mygo.Shell.ShowItemInFolder(target)
					return nil
				case "external":
					return mygo.Shell.OpenExternal(target)
				case "quicklook":
					return mygo.Shell.PreviewItem(target)
				default:
					return pick(strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://"), mygo.Shell.OpenExternal, mygo.Shell.OpenPath)(target)
				}
			},
			StartItemDrag:     a.startVueItemDrag,
			StartSnapshotDrag: func(paths []string, w, h float32) (bool, error) { return a.startVueFileDrag(paths, paths[0], w, h) },
			DropIngest:        a.ingestDroppedPathsForMount,
			RescanMount:       func(uid string) error { a.scanSingleMountAsync(uid); return nil },
			OnStateChanged: func(reason string) {
				when(reason == "hub:migrate", func() {
					a.initPluginManager()
					a.clearPluginSlotOnRebind()
					a.destroyPluginMiniSlot()
					a.retargetCaptureAfterHubMigrate()
				})
				a.syncMountWatchers()
				a.notifyVueStateChanged(reason)
				a.invalidateNotch()
			},
			WatchDocument: a.startDocumentWatch, TextFileSaved: a.noteTextSaved,
			GetBannerToast: func() string {
				return pick(a.view != nil, func() string { return a.view.MainBannerToast }, func() string { return "" })()
			},
			GetDesktopIntegrationStatus: a.facadeGetDesktopIntegrationStatus, SetOpenAtLogin: a.facadeSetOpenAtLogin,
		},
		Background: facade.BackgroundHooks{TriggerOCR: a.pumpOCR, TriggerAISummary: a.pumpAISummary, TriggerEmbeddings: a.pumpEmbeddings, BeginAIActionLocal: a.beginInteractiveAILocal, EndAIActionLocal: a.endInteractiveAILocal},
		Bridge: facade.BridgeHooks{
			GetBridgeStatus: a.bridgeStatusDTO,
			ResolvePairing: func(approve bool) error {
				if a.bridge.pairing == nil {
					return errors.New("当前没有等待审批的扩展配对请求")
				}
				a.resolveBridgePairing(approve)
				return nil
			},
			RevokePairings: func() error {
				if a.bridge.server == nil {
					return errors.New("本地桥接服务未运行")
				}
				if _, err := a.bridge.server.RevokeAll(); err != nil {
					return err
				}
				a.notifyVueStateChanged("bridge:revoke")
				return nil
			},
		},
		Preference: facade.PreferenceHooks{GetPreferences: a.preferencesToFacadeDTO, SavePreferences: a.applyFacadePreferencesDTOValidated, SaveSmartViews: a.saveSmartViewsNow},
		Plugin:     facade.PluginHooks{ListPlugins: a.facadeListPlugins, RescanPlugins: a.facadeRescanPlugins, EnablePlugin: a.facadeEnablePlugin, DisablePlugin: a.facadeDisablePlugin, UninstallPlugin: a.facadeUninstallPlugin, SetMountPluginView: a.facadeSetMountPluginView, GetMountPluginView: a.facadeGetMountPluginView, SetPluginSlot: func(req facade.PluginSlotRequest) error { a.setPluginSlot(req); return nil }, SetOverlayToasts: func(toasts []facade.OverlayToastDTO) error { a.setOverlayToasts(toasts); return nil }, SetOverlayTooltip: func(tip facade.OverlayTooltipDTO) error { a.setOverlayTooltip(tip); return nil }},
		Capture:    facade.CaptureHooks{GetCaptureStatus: a.facadeGetCaptureStatus, SetCaptureTakeover: a.facadeSetCaptureTakeover, RestoreScreencaptureNow: a.facadeRestoreScreencaptureNow},
	})
	return a.facadeSvc
}
func (a *AppController) bridgeStatusDTO() facade.BridgeStatusDTO {
	dto := facade.BridgeStatusDTO{ErrorText: a.bridge.startErr}
	when(a.bridge.server != nil, func() {
		dto.Running, dto.Port, dto.PairedCount = true, a.bridge.server.Port(), a.bridge.server.PairingCount()
	})
	when(a.bridge.pairing != nil, func() {
		dto.PendingPair = &facade.PendingPairDTO{ExtensionID: a.bridge.pairing.extensionID, ExtensionName: a.bridge.pairing.clientName}
	})
	return dto
}
func (a *AppController) ingestDroppedPathsForMount(paths []string, targetMountUID string) (int, error) {
	return a.ingestPaths(paths, targetMountUID, false)
}
func (a *AppController) ingestPaths(paths []string, targetMountUID string, windowDrop bool) (int, error) {
	if a.store == nil || len(paths) == 0 {
		return 0, nil
	}
	clean := make([]string, 0, len(paths))
	for _, p := range paths {
		if t := strings.TrimSpace(p); t != "" {
			clean = append(clean, t)
		}
	}
	if len(clean) == 0 {
		return 0, nil
	}
	var (
		batch *ingest.IngestBatch
		jobs  []*ingest.IngestJob
		err   error
	)
	if uid := strings.TrimSpace(targetMountUID); a.store.IsHubMode() && uid != "" {
		if m, ok := a.store.MountByUID(uid); ok && m.State == "online" && m.Capability.CanWrite() {
			batch, jobs, err = a.store.BeginMountFileIngest(m.UID, clean, false)
		} else {
			return 0, fmt.Errorf("目标文件夹当前离线或为只读保护，无法拖入文件")
		}
	} else {
		batch, jobs, err = a.store.BeginFileIngest(clean, false)
	}
	if err != nil || batch == nil || len(jobs) == 0 {
		return 0, err
	}
	a.launchIngestBatch(batch, jobs, false, windowDrop)
	return len(jobs), nil
}
func (a *AppController) ensureVueShellProtocols() {
	svc := a.buildFacadeService()
	vueShellRegisterOnce.Do(func() {
		mygo.BindAs("Assetry", svc)
		for scheme, h := range map[string]http.Handler{"assetry-app": newVueAppAssetHandler(), "assetry-media": facade.NewMediaHandler(svc), plugin.PluginScheme: &pluginProtocolDispatcher{ctrl: a}} {
			if !mygo.Protocol.IsHandled(scheme) {
				if err := mygo.Protocol.Handle(scheme, h); err != nil {
					log.Printf("assetry/vue: 注册 %s 协议失败: %v", scheme, err)
				}
			}
		}
	})
}
func (a *AppController) showVueMainWindow() {
	if !a.appReady {
		return
	}
	a.ensureVueShellProtocols()
	if a.vueWin == nil {
		// Content 型主窗并排承载受信 Vue 与 Untrusted 插件槽（禁 iframe）；关闭系统轮廓阴影以避免透明外框出现重描边。
		// macOS 27 交通灯按钮高 14px，Y=17 时圆心 Y=17+7=24px，与 --window-bar-height(48px) 顶栏图标中心严格对齐。
		a.vueWin = mygo.NewWindow(mygo.WindowOptions{Title: core.AppName, Width: MainWindowWidth, Height: MainWindowHeight, MinWidth: MainWindowMinW, MinHeight: MainWindowMinH, TitleBarStyle: mygo.TitleBarHiddenInset, Transparent: true, DisableShadow: true, TrafficLightPosition: &mygo.Point{X: 70, Y: 17}, StateKey: "main-window", Content: ui.View(a.renderMainWindow)})
		if vueWV, err := a.vueWin.NewWebView(mygo.WebViewOptions{URL: "assetry-app://app/", Transparent: true}); err != nil {
			log.Printf("assetry/vue: 创建受信 Vue WebView 失败: %v", err)
		} else {
			a.vueWebView = vueWV
		}
		a.vueWin.OnClose(func(e *mygo.CloseEvent) { when(!a.quitting, func() { e.PreventDefault(); a.vueWin.Hide() }) })
		a.vueWin.OnFocus(a.onVueWindowFocus)
		a.vueWin.OnBlur(func() { when(a.paceMonitor() != nil, func() { a.paceMonitor().SetFocused(false) }) })
		a.vueWin.OnFileDrop(func(e *mygo.FileDropEvent) {
			when(e != nil && len(e.Paths) > 0, func() {
				if a.vueDragActive || a.containsStagedDragPath(e.Paths) {
					return
				}
				st, _ := a.pluginSlotSnapshot()
				if pluginSlotContains(st, float64(e.X), float64(e.Y)) {
					if st.PluginID == plugin.BuiltinDiaryID {
						paths := append([]string(nil), e.Paths...)
						a.handleDiaryFileDrop(paths, float64(e.X)-st.X, float64(e.Y)-st.Y)
					}
					return
				}
				mygo.RunOnMain(func() {
					if _, err := a.ingestPaths(e.Paths, "", true); err != nil {
						a.notifyVueNotice(err.Error())
					}
				})
			})
		})
	}
	a.vueWin.Show()
	a.vueWin.Focus()
	a.emitPaceChanged(a.paceDecision())
	a.notifyVueStateChanged("show")
}
func (a *AppController) renderMainWindow(c *ui.Context) {
	slot, slotWV := a.pluginSlotSnapshot()
	toasts := a.overlayToastsSnapshot()
	tooltip := a.overlayTooltipSnapshot()
	dark := a.pluginHostInfo().Theme == "dark"
	ui.Box(c).Fill().Children(func() {
		when(wvAlive(a.vueWebView), func() { ui.WebView(c, a.vueWebView).Fill() })
		when(slot.Visible && wvAlive(slotWV) && slot.Width > 0 && slot.Height > 0, func() {
			el := ui.WebView(c, slotWV).Absolute().Left(float32(slot.X)).Top(float32(slot.Y)).Width(float32(slot.Width)).Height(float32(slot.Height)).ZIndex(50)
			when(slot.Radii != [4]float64{}, func() {
				el.Radius(float32(slot.Radii[0]), float32(slot.Radii[1]), float32(slot.Radii[2]), float32(slot.Radii[3]))
			})
		})
		when(slot.Visible && len(toasts) > 0, func() {
			a.renderOverlayToasts(c, toasts, dark)
		})
		when(slot.Visible && tooltip.Visible && strings.TrimSpace(tooltip.Text) != "", func() {
			a.renderOverlayTooltip(c, tooltip, dark)
		})
	})
}
func (a *AppController) renderOverlayTooltip(c *ui.Context, tip facade.OverlayTooltipDTO, dark bool) {
	bg := pick(dark, ui.Hex("#1B1E26"), ui.Hex("#FFFFFF"))
	fg := pick(dark, ui.Hex("#F2F3F5"), ui.Hex("#181818"))
	border := pick(dark, ui.RGBA(255, 255, 255, 0.08), ui.RGBA(24, 24, 24, 0.08))
	fontPx := float32(max(10, a.pluginHostInfo().FontSizePx-1))
	ui.Row(c.Key("overlay-tooltip")).Absolute().Left(float32(tip.X)).Top(float32(tip.Y)).Padding(4, 8).Radius(8).Background(bg).BorderWidth(0.5).BorderColor(border).Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.08)).ZIndex(110).PassThrough().Children(func() {
		ui.Text(c, tip.Text).FontSize(fontPx).TextColor(fg).NoWrap()
	})
}
func (a *AppController) renderOverlayToasts(c *ui.Context, toasts []facade.OverlayToastDTO, dark bool) {
	pillBg := pick(dark, ui.RGBA(34, 36, 42, 0.92), ui.RGBA(255, 255, 255, 0.92))
	pillFg := pick(dark, ui.Hex("#F5F5F7"), ui.Hex("#18181B"))
	mutedFg := pick(dark, ui.RGBA(245, 245, 247, 0.56), ui.RGBA(24, 24, 27, 0.48))
	btnBg := pick(dark, ui.RGBA(255, 255, 255, 0.08), ui.RGBA(24, 24, 27, 0.06))
	border := pick(dark, ui.RGBA(255, 255, 255, 0.10), ui.RGBA(24, 24, 27, 0.08))
	canUndoNow := a.store != nil && a.view != nil && a.view.CanUndoFromBanner(a.store)
	ui.Column(c).Absolute().Left(24).Right(24).Top(58).Gap(6).AlignItems(ui.Center).ZIndex(100).Children(func() {
		for _, t := range toasts {
			id := fmt.Sprintf("%d", t.ID)
			showUndo := t.ShowUndo && canUndoNow
			ui.Row(c.Key("overlay-toast-"+id)).AlignItems(ui.Center).Gap(8).Padding(5, 8, 5, 12).Radius(10).Background(pillBg).BorderWidth(1).BorderColor(border).Shadow(0, 2, 10, 0, ui.RGBA(0, 0, 0, 0.08)).Children(func() {
				ui.Text(c, t.Message).FontSize(12).TextColor(pillFg).SingleLine().Ellipsis("…")
				when(showUndo, func() {
					btn := ui.Box(c.Key("overlay-toast-undo-"+id)).Padding(2, 8).Radius(8).Background(btnBg).Center()
					btn.Children(func() { ui.Text(c, "撤回 ⌘Z").FontSize(11).TextColor(pillFg).NoWrap() })
					when(btn.Clicked(), func() { a.emitVueEvent(vueToastActionEvent, map[string]string{"action": "undo", "id": id}) })
				})
				closeBtn := ui.Box(c.Key("overlay-toast-close-"+id)).Padding(2, 6).Radius(8).Center()
				closeBtn.Children(func() { ui.Text(c, "×").FontSize(13).TextColor(mutedFg).NoWrap() })
				when(closeBtn.Clicked(), func() { a.emitVueEvent(vueToastActionEvent, map[string]string{"action": "dismiss", "id": id}) })
			})
		}
	})
}
func emitVuePayload[T any](a *AppController, ev *mygo.Event[T], payload T) {
	if a.quitting {
		return
	}
	if wvAlive(a.vueWebView) {
		if pg := a.vueWebView.Page(); pg != nil {
			_ = ev.EmitPage(pg, payload)
			return
		}
	}
	when(winAlive(a.vueWin), func() { _ = ev.Emit(a.vueWin, payload) })
}
func (a *AppController) emitVueEvent(ev *mygo.Event[map[string]string], payload map[string]string) {
	emitVuePayload(a, ev, payload)
}
func (a *AppController) openVueSettings() {
	a.showVueMainWindow()
	when(a.vueWin != nil && !a.quitting, func() { a.emitVueEvent(vueOpenSettingsEvent, map[string]string{"section": "general"}) })
}
func (a *AppController) openVueItem(itemID string) {
	a.showVueMainWindow()
	when(a.vueWin != nil && !a.quitting && strings.TrimSpace(itemID) != "", func() { a.emitVueEvent(vueSelectItemEvent, map[string]string{"itemId": itemID}) })
}
func (a *AppController) notifyVueStateChanged(reason string) {
	when(a.vueWin != nil && !a.quitting, func() {
		a.emitVueEvent(vueStateChangedEvent, map[string]string{"reason": reason})
		a.notifyPluginAssetsChanged(reason)
	})
}
func (a *AppController) notifyVueNotice(msg string) {
	when(a.vueWin != nil && !a.quitting && strings.TrimSpace(msg) != "", func() { a.emitVueEvent(vueNoticeEvent, map[string]string{"message": msg}) })
}
func (a *AppController) emitPaceChanged(d pace.Decision) {
	when(!a.quitting && winAlive(a.vueWin), func() {
		emitVuePayload(a, vuePaceChangedEvent, paceChangedPayload{Level: string(d.Level), Thermal: string(d.Thermal), MemoryPressure: string(d.MemoryPressure), OnBattery: d.OnBattery, MotionPaused: d.MotionPaused})
	})
}
func newVueAppAssetHandler() http.Handler {
	distFS, err := frontend.DistFS()
	if err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "前端资源加载失败: "+err.Error(), http.StatusInternalServerError)
		})
	}
	fs, indexBytes := http.FileServer(http.FS(distFS)), func() []byte { b, _ := iofs.ReadFile(distFS, "index.html"); return b }()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "仅支持 GET / HEAD", http.StatusMethodNotAllowed)
			return
		}
		if strings.Contains(r.URL.Path, "..") {
			http.NotFound(w, r)
			return
		}
		clean := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		clean = pick(clean == "" || clean == ".", "index.html", clean)
		if info, err := iofs.Stat(distFS, clean); err == nil && !info.IsDir() {
			fs.ServeHTTP(w, r)
			return
		}
		if !strings.Contains(path.Base(clean), ".") && len(indexBytes) > 0 {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(indexBytes)
			return
		}
		http.NotFound(w, r)
	})
}
