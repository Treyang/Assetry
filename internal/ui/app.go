package appui

import (
	"context"
	"log"
	"os"
	"strings"
	"time"

	"assetry/internal/core"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

const maxOCRConcurrency = 2

// ocrQueueBackend 抽象 OCR 队列主线程契约，生产默认直连 *core.LibraryStore，测试可替换以验证调度逻辑。
type ocrQueueBackend interface {
	NextOCRJob() (core.OCRJob, bool, error)
	CompleteOCR(job core.OCRJob, res core.OCRHelperResult, runErr error) error
	RetryOCR(id string) error
	OCRContext() (context.Context, context.CancelFunc)
}

// ocrClientProvider 兼容 B 槽在 LibraryStore 暴露 OCRClient() 读取器后的自动对接。
type ocrClientProvider interface {
	OCRClient() core.OCRClient
}

// defaultOCRClient 在 LibraryStore 未导出 OCRClient 读取器时，按契约解析 Helper 并执行识别。
type defaultOCRClient struct{}

func (defaultOCRClient) Run(ctx context.Context, req core.OCRRequest) (core.OCRHelperResult, error) {
	binPath, err := core.ResolveOCRHelperPath()
	if err != nil {
		return core.OCRHelperResult{}, err
	}
	client := core.SwiftOCRHelperClient{BinaryPath: binPath}
	if runner, ok := any(client).(core.OCRClient); ok {
		return runner.Run(ctx, req)
	}
	return client.RecognizeImage(ctx, req.Path)
}

// LaunchOptions 控制启动模式，便于普通启动与自动化真机核查。
type LaunchOptions struct {
	ExpandNotchOnLaunch bool
	ForceOnboarding     bool
}

// AppController 统一协调引导窗、顶部刘海悬浮操作盘、三栏主窗口、系统菜单与剪贴板/拖放动作。
type AppController struct {
	opts    LaunchOptions
	store   *core.LibraryStore
	bitmaps *bitmapCache

	onboardingWin *mygo.Window
	mainWin       *mygo.Window
	notchWin      *mygo.Window
	quitting      bool

	// 后台 OCR 队列主线程调度状态（仅在主线程读写）
	ocrInFlight      int
	ocrGeneration    uint64
	ocrClient        core.OCRClient
	ocrQueueOverride ocrQueueBackend
	ocrDispatch      func(func())

	// 刘海悬停与内联编辑草稿
	notchHoverAt      time.Time
	notchLeaveAt      time.Time
	notchQuickDraft   string
	organizeEditor    organizeEditorMode
	organizeTagDraft  string
	organizeNoteDraft string

	// 主窗口局部状态与检查器草稿
	masonryScroll        ui.ScrollState
	isAnomalyMenuOpen    bool
	isQuickNoteModalOpen bool
	quickNoteModalDraft  string
	inspDraftItemID      string
	inspTitleDraft       string
	inspNoteDraft        string
	inspURLDraft         string
	inspTagDraft         string
	copiedTag            string
	copiedUntil          time.Time
}

// Run 启动基于 Go (mygo) 原生 GPU 渲染的 assetry 桌面应用。
func Run(opts LaunchOptions) error {
	ctrl := &AppController{
		opts:    opts,
		store:   core.NewLibraryStore(),
		bitmaps: newBitmapCache(),
	}

	// 遵循已拍板 2B：关闭所有主窗口后不退出应用，保持 Dock 图标且顶部刘海持续常驻
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) {
		ctrl.quitting = true
		ctrl.store.Close() // 退出前执行 WAL checkpoint 并关闭数据库连接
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

		if opts.ForceOnboarding || ctrl.store.ShowOnboardingWindow {
			ctrl.showOnboardingWindow()
		} else {
			ctrl.showMainWindow()
		}

		if opts.ExpandNotchOnLaunch {
			ctrl.store.IsNotchPinned = true
			ctrl.store.ExpandNotch()
			ctrl.syncNotchWindowBounds()
		}
		ctrl.notchWin.ShowInactive()
		ctrl.syncNotchWindowBounds()
	})

	return mygo.App.Run()
}

func (a *AppController) setupAppMenu() {
	menu := mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu},
		{
			Label: "文件",
			Submenu: []*mygo.MenuItem{
				{Label: "打开 assetry 主窗口", Accelerator: "CmdOrCtrl+O", Click: func(*mygo.MenuItem, *mygo.Window) { a.openPrimarySurface() }},
				{Label: "展开 / 收起顶部刘海", Accelerator: "CmdOrCtrl+K", Click: func(*mygo.MenuItem, *mygo.Window) { a.toggleNotchPreview() }},
				{Label: "切换或选择资产库目录…", Accelerator: "CmdOrCtrl+N", Click: func(*mygo.MenuItem, *mygo.Window) { a.openOnboardingWindow() }},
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
	nb := notchWindowBounds(a.store.NotchState.Kind)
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
		BackgroundColor: "#FFFFFF",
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

	// 3. 首次启动 / 切换库路径引导窗（560×410 pt）
	a.onboardingWin = mygo.NewWindow(mygo.WindowOptions{
		Title:           "assetry · 选择本地资产库",
		Width:           560,
		Height:          410,
		DisableResize:   true,
		TitleBarStyle:   mygo.TitleBarHiddenInset,
		BackgroundColor: "#FFFFFF",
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
}

func (a *AppController) openPrimarySurface() {
	if a.store.HasActiveLibrary() {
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
		a.onboardingWin.Center()
		a.onboardingWin.Show()
		a.onboardingWin.Focus()
		a.onboardingWin.Invalidate()
	}
}

func (a *AppController) openOnboardingWindow() {
	a.ocrGeneration++
	a.store.ResetToOnboarding()
	a.showOnboardingWindow()
}

func (a *AppController) onLibraryBound() {
	a.ocrGeneration++
	if a.onboardingWin != nil {
		a.onboardingWin.Hide()
	}
	a.showMainWindow()
	a.syncNotchWindowBounds()
	a.invalidateAll()
	a.pumpOCR()
}

// ocrQueue 返回 OCR 队列后端；生产默认始终直连 *core.LibraryStore。
func (a *AppController) ocrQueue() ocrQueueBackend {
	if a.ocrQueueOverride != nil {
		return a.ocrQueueOverride
	}
	return a.store
}

// resolveOCRClient 返回用于 worker 子进程调用的 OCRClient。
func (a *AppController) resolveOCRClient() core.OCRClient {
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
	if a.notchWin != nil {
		return a.notchWin
	}
	return a.onboardingWin
}

// retryItemOCR 在主线程触发单条图片 OCR 手动重试，并继续拉动后台队列。
func (a *AppController) retryItemOCR(itemID string) {
	if a.store == nil || a.quitting {
		return
	}
	if err := a.ocrQueue().RetryOCR(itemID); err != nil {
		log.Printf("assetry/ocr: RetryOCR(%s) failed: %v", itemID, err)
		a.store.MainBannerToast = "重试 OCR 失败：" + err.Error()
		a.invalidateAll()
		return
	}
	a.invalidateAll()
	a.pumpOCR()
}

// pumpOCR 在主线程按并发上限 2 领取待识别图片任务，派发到后台 goroutine 执行，
// 完成后经 win.Update 回主线程写库并继续拉取下一条任务。
func (a *AppController) pumpOCR() {
	if a.quitting || a.store == nil || !a.store.HasActiveLibrary() || a.store.IsLibraryReadOnly {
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

		go func(job core.OCRJob, client core.OCRClient, ctx context.Context, cancel context.CancelFunc, gen uint64, dispatch func(func()), win *mygo.Window) {
			defer cancel()
			res, runErr := client.Run(ctx, core.OCRRequest{
				Op:   core.OCROpOCR,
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
						a.store.MainBannerToast = "保存 OCR 结果失败：" + err.Error()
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

func (a *AppController) toggleNotchPreview() {
	if a.store.NotchState.Kind == core.NotchCollapsed {
		if !a.store.HasActiveLibrary() {
			a.openOnboardingWindow()
			return
		}
		a.store.IsNotchPinned = true
		a.store.ExpandNotch()
	} else {
		a.organizeEditor = organizeEditorNone
		a.store.ForceCollapseNotch()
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
	b := notchWindowBounds(a.store.NotchState.Kind)
	applyNotchWindowTopmost(a.notchWin, b)
	a.notchWin.Invalidate()
}

func (a *AppController) invalidateAll() {
	if a.mainWin != nil {
		a.mainWin.Invalidate()
	}
	if a.notchWin != nil {
		a.notchWin.Invalidate()
	}
	if a.onboardingWin != nil {
		a.onboardingWin.Invalidate()
	}
}

func (a *AppController) syncInspectorDrafts(item *core.AssetItem) {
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
				if a.store.SelectDirectory(paths[0], false) {
					a.onLibraryBound()
				} else {
					a.invalidateAll()
				}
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
				a.store.IngestFiles(paths, fromNotch)
				a.syncNotchWindowBounds()
				a.invalidateAll()
				a.pumpOCR()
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
				a.store.RelinkMissingFile(itemID, paths[0])
				a.invalidateAll()
			})
		}
	}()
}

func (a *AppController) revealCurrentLibraryInFinder() {
	if a.store.CurrentLocation != nil {
		mygo.Shell.ShowItemInFolder(a.store.CurrentLocation.RootPath)
	} else {
		a.store.MainBannerToast = "尚未绑定资产库，点击左上角库名选择并绑定本地文件夹"
	}
}

func (a *AppController) pasteClipboardIntoLibrary(fromNotch bool) {
	var payload core.ClipboardPayload

	if paths, err := mygo.Clipboard.ReadFiles(); err == nil && len(paths) > 0 {
		payload.FilePaths = paths
	} else if pngBytes, err := mygo.Clipboard.ReadFormat(transfer.PNG); err == nil && len(pngBytes) > 0 {
		// 截图以原始字节直接进库，不落系统临时目录（S2 约定）
		payload.ImageBytes = pngBytes
		payload.ImageExt = ".png"
	} else if b, err := mygo.Clipboard.ReadFormat(transfer.Text); err == nil && len(b) > 0 {
		payload.Text = string(b)
	} else if urls, err := mygo.Clipboard.Read(transfer.URIList); err == nil {
		if uList, uErr := urls.URLs(); uErr == nil && len(uList) > 0 {
			payload.Text = uList[0]
		}
	}

	a.store.IngestClipboard(payload, fromNotch)
	a.syncNotchWindowBounds()
	a.invalidateAll()
	a.pumpOCR()
}

func (a *AppController) handleDropTransfer(drop transfer.Drop, fromNotch bool) {
	if paths, err := drop.Data.Files(); err == nil && len(paths) > 0 {
		a.store.IngestFiles(paths, fromNotch)
		a.syncNotchWindowBounds()
		a.invalidateAll()
		a.pumpOCR()
		return
	}
	// 浏览器拖入的图片只有字节、没有本地路径：直接以字节入库
	if pngBytes, err := drop.Data.Read(transfer.PNG); err == nil && len(pngBytes) > 0 {
		a.store.IngestImageBytes(pngBytes, ".png", fromNotch)
		a.syncNotchWindowBounds()
		a.invalidateAll()
		a.pumpOCR()
		return
	}
	if urls, err := drop.Data.URLs(); err == nil && len(urls) > 0 {
		a.store.IngestTextOrURL(urls[0], fromNotch)
		a.syncNotchWindowBounds()
		a.invalidateAll()
		return
	}
	if b, err := drop.Data.Read(transfer.Text); err == nil && strings.TrimSpace(string(b)) != "" {
		a.store.IngestTextOrURL(string(b), fromNotch)
		a.syncNotchWindowBounds()
		a.invalidateAll()
		return
	}
	if fromNotch {
		a.store.ExitNotchDropTarget()
		a.syncNotchWindowBounds()
	}
}

func (a *AppController) copyPrimaryContent(item core.AssetItem, key string) {
	if item.LocalFilePath != "" {
		if _, err := os.Stat(item.LocalFilePath); err == nil {
			if err := mygo.Clipboard.WriteFiles(item.LocalFilePath); err == nil {
				a.markCopied(key, "已复制「"+item.Title+"」文件到剪贴板")
				return
			}
		}
	}
	payload := item.Note
	if item.Kind == core.AssetKindLink && item.SourceURL != "" {
		payload = item.SourceURL
	} else if payload == "" {
		if ocr := item.OCR.ExtractedText(); ocr != "" {
			payload = ocr
		} else {
			payload = item.Title
		}
	}
	a.copyStringToClipboard(payload, key)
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
	a.store.MainBannerToast = toast
	a.invalidateAll()
}

func makeTransferDataForItem(item core.AssetItem) transfer.Data {
	if item.LocalFilePath != "" {
		if _, err := os.Stat(item.LocalFilePath); err == nil {
			if d, err := transfer.FileData(item.LocalFilePath); err == nil {
				return d
			}
		}
	}
	if item.Kind == core.AssetKindLink && item.SourceURL != "" {
		if d, err := transfer.URLData(item.SourceURL); err == nil {
			return d
		}
	}
	payload := item.Note
	if payload == "" {
		payload = item.Title
	}
	return transfer.TextData(payload)
}

func lightTheme() *ui.Theme {
	t := ui.LightTheme()
	t.Background = ColorWhite
	t.Surface = ColorWhite
	t.Border = ColorInputBorder
	t.Accent = ColorTeal
	t.AccentHover = ui.Hex("#0B7E71")
	t.AccentText = ColorWhite
	t.Text = ColorTextPrimary
	t.TextMuted = ColorTextMuted
	return t
}

func darkTheme() *ui.Theme {
	t := ui.DarkTheme()
	t.Background = ColorNotchBlack
	t.Surface = ColorNotchCard
	t.Border = ColorNotchWhite.Alpha(0.14)
	t.Accent = ColorNotchTeal
	t.AccentText = ColorNotchBlack
	t.Text = ColorNotchWhite
	t.TextMuted = ColorNotchWhite.Alpha(0.65)
	return t
}
