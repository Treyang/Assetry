package appui

import (
	"assetry/frontend"
	"assetry/internal/core"
	"assetry/internal/core/ingest"
	"assetry/internal/core/pace"
	"assetry/internal/facade"
	"assetry/internal/plugin"
	"errors"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	iofs "io/fs"
	"log"
	"net/http"
	"path"
	"strings"
	"sync"
)

var (
	vueStateChangedEvent, vueFileChangedEvent         = mygo.NewEvent[map[string]string]("assetry:changed"), mygo.NewEvent[map[string]string]("assetry:file-changed")
	vueOpenSettingsEvent, vueSelectItemEvent          = mygo.NewEvent[map[string]string]("assetry:open-settings"), mygo.NewEvent[map[string]string]("assetry:select-item")
	vueNoticeEvent, vueOpenPluginPageEvent            = mygo.NewEvent[map[string]string]("assetry:notice"), mygo.NewEvent[map[string]string]("assetry:open-plugin-page")
	vuePluginPageCloseEvent, vuePluginPageResizeEvent = mygo.NewEvent[map[string]string]("assetry:plugin-page-close"), mygo.NewEvent[map[string]string]("assetry:plugin-page-resize")
	vueToastActionEvent                               = mygo.NewEvent[map[string]string]("assetry:toast-action")
	vueLineFilterEvent, vuePaceChangedEvent           = mygo.NewEvent[map[string]string]("assetry:line-filter"), mygo.NewEvent[paceChangedPayload]("assetry:pace-changed")
	vueShellRegisterOnce                              sync.Once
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
			ClipboardWriter:     func(text string) error { mygo.Clipboard.WriteText(text); return nil },
			ClipboardFileWriter: facade.WriteAssetToClipboard,
			DropIngest:          a.ingestDroppedPathsForMount,
			RescanMount:         func(uid string) error { a.scanSingleMountAsync(uid); return nil },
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
		Plugin:     facade.PluginHooks{ListPlugins: a.facadeListPlugins, RescanPlugins: a.facadeRescanPlugins, EnablePlugin: a.facadeEnablePlugin, DisablePlugin: a.facadeDisablePlugin, UninstallPlugin: a.facadeUninstallPlugin, SetMountPluginView: a.facadeSetMountPluginView, GetMountPluginView: a.facadeGetMountPluginView, SetPluginSlot: func(req facade.PluginSlotRequest) error { a.setPluginSlot(req); return nil }, SetOverlayToasts: func(toasts []facade.OverlayToastDTO) error { a.setOverlayToasts(toasts); return nil }},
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
	a.launchIngestBatch(batch, jobs, false)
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
		// Content 型主窗并排承载受信 Vue 与 Untrusted 插件槽（禁 iframe）。
		a.vueWin = mygo.NewWindow(mygo.WindowOptions{Title: core.AppName, Width: MainWindowWidth, Height: MainWindowHeight, MinWidth: MainWindowMinW, MinHeight: MainWindowMinH, TitleBarStyle: mygo.TitleBarHiddenInset, BackgroundColor: "#F7F5F0", StateKey: "main-window", Content: ui.View(a.renderMainWindow)})
		if vueWV, err := a.vueWin.NewWebView(mygo.WebViewOptions{URL: "assetry-app://app/", BackgroundColor: "#F7F5F0"}); err != nil {
			log.Printf("assetry/vue: 创建受信 Vue WebView 失败: %v", err)
		} else {
			a.vueWebView = vueWV
		}
		a.vueWin.OnClose(func(e *mygo.CloseEvent) { when(!a.quitting, func() { e.PreventDefault(); a.vueWin.Hide() }) })
		a.vueWin.OnFocus(a.onVueWindowFocus)
		a.vueWin.OnBlur(func() { when(a.paceMonitor() != nil, func() { a.paceMonitor().SetFocused(false) }) })
		a.vueWin.OnFileDrop(func(e *mygo.FileDropEvent) {
			when(e != nil && len(e.Paths) > 0, func() {
				st, _ := a.pluginSlotSnapshot()
				if pluginSlotContains(st, float64(e.X), float64(e.Y)) {
					if st.PluginID == plugin.BuiltinDiaryID {
						paths := append([]string(nil), e.Paths...)
						a.handleDiaryFileDrop(paths, float64(e.X)-st.X, float64(e.Y)-st.Y)
					}
					return
				}
				mygo.RunOnMain(func() { _, _ = a.ingestDroppedPathsForMount(e.Paths, "") })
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
	dark := a.pluginHostInfo().Theme == "dark"
	shellBg := pick(dark, ui.Hex("#13151B"), ui.Hex("#F5F5F7"))
	ui.Box(c).Fill().Background(shellBg).Children(func() {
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
	})
}
func (a *AppController) renderOverlayToasts(c *ui.Context, toasts []facade.OverlayToastDTO, dark bool) {
	pillBg := pick(dark, ui.RGBA(34, 36, 42, 0.92), ui.RGBA(255, 255, 255, 0.92))
	pillFg := pick(dark, ui.Hex("#F5F5F7"), ui.Hex("#18181B"))
	mutedFg := pick(dark, ui.RGBA(245, 245, 247, 0.56), ui.RGBA(24, 24, 27, 0.48))
	btnBg := pick(dark, ui.RGBA(255, 255, 255, 0.08), ui.RGBA(24, 24, 27, 0.06))
	border := pick(dark, ui.RGBA(255, 255, 255, 0.10), ui.RGBA(24, 24, 27, 0.08))
	canUndoNow := a.store != nil && a.view != nil && a.view.CanUndoFromBanner(a.store)
	ui.Column(c).Absolute().Left(24).Right(24).Top(61).Gap(6).AlignItems(ui.Center).ZIndex(100).Children(func() {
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
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "前端资源加载失败: "+err.Error(), http.StatusInternalServerError)
		})
	}
	fs := http.FileServer(http.FS(distFS))
	indexBytes, _ := iofs.ReadFile(distFS, "index.html")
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
		if f, err := distFS.Open(clean); err == nil {
			info, statErr := f.Stat()
			_ = f.Close()
			if statErr == nil && !info.IsDir() {
				fs.ServeHTTP(w, r)
				return
			}
		}
		if strings.Contains(path.Base(clean), ".") {
			http.NotFound(w, r)
			return
		}
		if len(indexBytes) > 0 {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(indexBytes)
			return
		}
		http.NotFound(w, r)
	})
}
