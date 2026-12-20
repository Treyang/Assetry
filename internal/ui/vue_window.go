package appui

import (
	"errors"
	"fmt"
	iofs "io/fs"
	"log"
	"net/http"
	"path"
	"strings"
	"sync"

	"assetry/frontend"
	"assetry/internal/core"
	"assetry/internal/core/ingest"
	"assetry/internal/core/pace"
	"assetry/internal/facade"
	"assetry/internal/plugin"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

var (
	vueStateChangedEvent, vueFileChangedEvent         = mygo.NewEvent[map[string]string]("assetry:changed"), mygo.NewEvent[map[string]string]("assetry:file-changed")
	vueOpenSettingsEvent, vueSelectItemEvent          = mygo.NewEvent[map[string]string]("assetry:open-settings"), mygo.NewEvent[map[string]string]("assetry:select-item")
	vueNoticeEvent, vueOpenPluginPageEvent            = mygo.NewEvent[map[string]string]("assetry:notice"), mygo.NewEvent[map[string]string]("assetry:open-plugin-page")
	vuePluginPageCloseEvent, vuePluginPageResizeEvent = mygo.NewEvent[map[string]string]("assetry:plugin-page-close"), mygo.NewEvent[map[string]string]("assetry:plugin-page-resize")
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
			ClipboardWriter: func(text string) error { mygo.Clipboard.WriteText(text); return nil },
			DropIngest:      a.ingestDroppedPathsForMount,
			RescanMount:     func(uid string) error { a.scanSingleMountAsync(uid); return nil },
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
		Plugin:     facade.PluginHooks{ListPlugins: a.facadeListPlugins, RescanPlugins: a.facadeRescanPlugins, EnablePlugin: a.facadeEnablePlugin, DisablePlugin: a.facadeDisablePlugin, UninstallPlugin: a.facadeUninstallPlugin, SetMountPluginView: a.facadeSetMountPluginView, GetMountPluginView: a.facadeGetMountPluginView, SetPluginSlot: func(req facade.PluginSlotRequest) error { a.setPluginSlot(req); return nil }},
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
			when(e != nil && len(e.Paths) > 0, func() { mygo.RunOnMain(func() { _, _ = a.ingestDroppedPathsForMount(e.Paths, "") }) })
		})
	}
	a.vueWin.Show()
	a.vueWin.Focus()
	a.emitPaceChanged(a.paceDecision())
	a.notifyVueStateChanged("show")
}

func (a *AppController) renderMainWindow(c *ui.Context) {
	slot, slotWV := a.pluginSlotSnapshot()
	ui.Box(c).Fill().Background(ui.Hex("#F7F5F0")).Children(func() {
		when(wvAlive(a.vueWebView), func() { ui.WebView(c, a.vueWebView).Fill() })
		when(slot.Visible && wvAlive(slotWV) && slot.Width > 0 && slot.Height > 0, func() {
			ui.WebView(c, slotWV).Absolute().Left(float32(slot.X)).Top(float32(slot.Y)).Width(float32(slot.Width)).Height(float32(slot.Height)).ZIndex(50)
		})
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
		if b, err := iofs.ReadFile(distFS, "index.html"); err == nil {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(b)
			return
		}
		http.NotFound(w, r)
	})
}
