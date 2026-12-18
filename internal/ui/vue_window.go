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
	vueStateChangedEvent     = mygo.NewEvent[map[string]string]("assetry:changed")
	vueFileChangedEvent      = mygo.NewEvent[map[string]string]("assetry:file-changed")
	vueOpenSettingsEvent     = mygo.NewEvent[map[string]string]("assetry:open-settings")
	vueSelectItemEvent       = mygo.NewEvent[map[string]string]("assetry:select-item")
	vueNoticeEvent           = mygo.NewEvent[map[string]string]("assetry:notice")
	vueOpenPluginPageEvent   = mygo.NewEvent[map[string]string]("assetry:open-plugin-page")
	vuePluginPageCloseEvent  = mygo.NewEvent[map[string]string]("assetry:plugin-page-close")
	vuePluginPageResizeEvent = mygo.NewEvent[map[string]string]("assetry:plugin-page-resize")
	vueLineFilterEvent       = mygo.NewEvent[map[string]string]("assetry:line-filter")
	vuePaceChangedEvent      = mygo.NewEvent[paceChangedPayload]("assetry:pace-changed")
	vueShellRegisterOnce     sync.Once
)

// paceChangedPayload 是 018 冻结的 pace 事件载荷（与前端 html[data-motion-paused] 联动）。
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
		Store:     a.store,
		RunOnMain: a.facadeRunOnMain,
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
					if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
						return mygo.Shell.OpenExternal(target)
					}
					return mygo.Shell.OpenPath(target)
				}
			},
			ClipboardWriter: func(text string) error { mygo.Clipboard.WriteText(text); return nil },
			DropIngest: func(paths []string, targetMountUID string) (int, error) {
				return a.ingestDroppedPathsForMount(paths, targetMountUID)
			},
			RescanMount: func(mountUID string) error { a.scanSingleMountAsync(mountUID); return nil },
			OnStateChanged: func(reason string) {
				if reason == "hub:migrate" {
					// Hub 数据目录迁移后按新目录重绑插件管理器并清空旧插件槽。
					a.initPluginManager()
					a.clearPluginSlotOnRebind()
					a.destroyPluginMiniSlot()
					// 017 M4：截屏接管目标同步迁移到新数据目录的 screenshots/（original 不变）。
					a.retargetCaptureAfterHubMigrate()
				}
				a.syncMountWatchers()
				a.notifyVueStateChanged(reason)
				a.invalidateNotch()
			},
			WatchDocument: func(itemID, absPath string) {
				a.startDocumentWatch(itemID, absPath)
			},
			TextFileSaved: func(itemID, absPath string, mtimeNs int64) {
				a.noteTextSaved(itemID, absPath, mtimeNs)
			},
			GetBannerToast: func() string {
				if a.view == nil {
					return ""
				}
				return a.view.MainBannerToast
			},
			GetDesktopIntegrationStatus: func() facade.DesktopIntegrationStatusDTO {
				return a.facadeGetDesktopIntegrationStatus()
			},
			SetOpenAtLogin: func(enabled bool) (facade.DesktopIntegrationStatusDTO, error) {
				return a.facadeSetOpenAtLogin(enabled)
			},
		},
		Background: facade.BackgroundHooks{
			TriggerOCR:         func() { a.pumpOCR() },
			TriggerAISummary:   func() { a.pumpAISummary() },
			TriggerEmbeddings:  func() { a.pumpEmbeddings() },
			BeginAIActionLocal: func() { a.beginInteractiveAILocal() },
			EndAIActionLocal:   func() { a.endInteractiveAILocal() },
		},
		Bridge: facade.BridgeHooks{
			GetBridgeStatus: func() facade.BridgeStatusDTO { return a.bridgeStatusDTO() },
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
		Preference: facade.PreferenceHooks{
			GetPreferences: func() facade.PreferencesDTO { return a.preferencesToFacadeDTO() },
			SavePreferences: func(dto facade.PreferencesDTO) (facade.PreferencesDTO, error) {
				return a.applyFacadePreferencesDTOValidated(dto)
			},
			SaveSmartViews: func(views []facade.SmartViewPresetDTO) ([]facade.SmartViewPresetDTO, error) {
				return a.saveSmartViewsNow(views)
			},
		},
		Plugin: facade.PluginHooks{
			ListPlugins:        func() ([]facade.PluginInfoDTO, error) { return a.facadeListPlugins() },
			RescanPlugins:      func() ([]facade.PluginInfoDTO, error) { return a.facadeRescanPlugins() },
			EnablePlugin:       func(id string, perms []string) (facade.PluginInfoDTO, error) { return a.facadeEnablePlugin(id, perms) },
			DisablePlugin:      func(id string) (facade.PluginInfoDTO, error) { return a.facadeDisablePlugin(id) },
			UninstallPlugin:    func(id string, removeData bool) error { return a.facadeUninstallPlugin(id, removeData) },
			SetMountPluginView: func(mountUID, viewKey string) error { return a.facadeSetMountPluginView(mountUID, viewKey) },
			GetMountPluginView: func(mountUID string) (string, error) { return a.facadeGetMountPluginView(mountUID) },
			SetPluginSlot:      func(req facade.PluginSlotRequest) error { a.setPluginSlot(req); return nil },
		},
		Capture: facade.CaptureHooks{
			GetCaptureStatus: func() (facade.CaptureStatusDTO, error) { return a.facadeGetCaptureStatus() },
			SetCaptureTakeover: func(req facade.SetCaptureTakeoverRequest) (facade.CaptureStatusDTO, error) {
				return a.facadeSetCaptureTakeover(req)
			},
			RestoreScreencaptureNow: func() (facade.CaptureStatusDTO, error) { return a.facadeRestoreScreencaptureNow() },
		},
	})
	return a.facadeSvc
}

func (a *AppController) bridgeStatusDTO() facade.BridgeStatusDTO {
	dto := facade.BridgeStatusDTO{ErrorText: a.bridge.startErr}
	if srv := a.bridge.server; srv != nil {
		dto.Running, dto.Port, dto.PairedCount = true, srv.Port(), srv.PairingCount()
	}
	if p := a.bridge.pairing; p != nil {
		dto.PendingPair = &facade.PendingPairDTO{ExtensionID: p.extensionID, ExtensionName: p.clientName}
	}
	return dto
}

func (a *AppController) ingestDroppedPathsForMount(paths []string, targetMountUID string) (int, error) {
	if a.store == nil || len(paths) == 0 {
		return 0, nil
	}
	clean := make([]string, 0, len(paths))
	for _, p := range paths {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			clean = append(clean, trimmed)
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
		handlers := map[string]http.Handler{
			"assetry-app":       newVueAppAssetHandler(),
			"assetry-media":     facade.NewMediaHandler(svc),
			plugin.PluginScheme: &pluginProtocolDispatcher{ctrl: a},
		}
		for scheme, h := range handlers {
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
		// 017 M2-B 方案 A：主窗由 URL 型升级为 Content 型，原生布局并排承载
		// 「受信 Vue ui.WebView（全屏）+ 单一复用 Untrusted 插件槽 ui.WebView（Vue 上报矩形贴位）」，
		// 插件页永不进受信页面（禁 iframe）。窗口尺寸/标题栏/背景/状态键/关闭/聚焦/拖放能力保持不变。
		a.vueWin = mygo.NewWindow(mygo.WindowOptions{
			Title: core.AppName, Width: MainWindowWidth, Height: MainWindowHeight,
			MinWidth: MainWindowMinW, MinHeight: MainWindowMinH,
			TitleBarStyle: mygo.TitleBarHiddenInset, BackgroundColor: "#F7F5F0",
			StateKey: "main-window", Content: ui.View(a.renderMainWindow),
		})
		vueWV, err := a.vueWin.NewWebView(mygo.WebViewOptions{URL: "assetry-app://app/", BackgroundColor: "#F7F5F0"})
		if err != nil {
			log.Printf("assetry/vue: 创建受信 Vue WebView 失败: %v", err)
		} else {
			a.vueWebView = vueWV
		}
		a.vueWin.OnClose(func(e *mygo.CloseEvent) {
			if !a.quitting {
				e.PreventDefault()
				a.vueWin.Hide()
			}
		})
		a.vueWin.OnFocus(func() { a.onVueWindowFocus() })
		a.vueWin.OnBlur(func() {
			if m := a.paceMonitor(); m != nil {
				m.SetFocused(false)
			}
		})
		a.vueWin.OnFileDrop(func(e *mygo.FileDropEvent) {
			if e != nil && len(e.Paths) > 0 {
				mygo.RunOnMain(func() {
					if _, err := a.ingestDroppedPathsForMount(e.Paths, ""); err != nil {
						log.Printf("assetry/vue: 原生拖入文件失败: %v", err)
					}
				})
			}
		})
	}
	a.vueWin.Show()
	a.vueWin.Focus()
	// 018 M2：主窗每次显示时补发当前 pace 决策（前端据此恢复动效暂停态）。
	a.emitPaceChanged(a.paceDecision())
	a.notifyVueStateChanged("show")
}

// renderMainWindow Content 型主窗渲染：受信 Vue WebView 全屏铺满，
// 插件槽按 Vue 上报的逻辑矩形绝对定位叠加（不可见/零尺寸时不构建节点）。
func (a *AppController) renderMainWindow(c *ui.Context) {
	root := ui.Box(c).Fill().Background(ui.Hex("#F7F5F0"))
	slot, slotWV := a.pluginSlotSnapshot()
	root.Children(func() {
		if a.vueWebView != nil && !a.vueWebView.IsDestroyed() {
			ui.WebView(c, a.vueWebView).Fill()
		}
		if slot.Visible && slotWV != nil && !slotWV.IsDestroyed() && slot.Width > 0 && slot.Height > 0 {
			ui.WebView(c, slotWV).Absolute().
				Left(float32(slot.X)).Top(float32(slot.Y)).
				Width(float32(slot.Width)).Height(float32(slot.Height)).
				ZIndex(50)
		}
	})
}

// emitVueEvent 向受信 Vue WebView 精确送达桌面事件（Content 型窗口下 EmitPage 直达该页；
// 无 WebView 时回退窗口级 Emit 兼容旧路径）。
func (a *AppController) emitVueEvent(ev *mygo.Event[map[string]string], payload map[string]string) {
	if a.quitting {
		return
	}
	if a.vueWebView != nil && !a.vueWebView.IsDestroyed() {
		if pg := a.vueWebView.Page(); pg != nil {
			_ = ev.EmitPage(pg, payload)
			return
		}
	}
	if a.vueWin != nil && !a.vueWin.IsDestroyed() {
		_ = ev.Emit(a.vueWin, payload)
	}
}

func (a *AppController) openVueSettings() {
	a.showVueMainWindow()
	if a.vueWin != nil && !a.quitting {
		a.emitVueEvent(vueOpenSettingsEvent, map[string]string{"section": "general"})
	}
}

func (a *AppController) openVueItem(itemID string) {
	a.showVueMainWindow()
	if a.vueWin != nil && !a.quitting && strings.TrimSpace(itemID) != "" {
		a.emitVueEvent(vueSelectItemEvent, map[string]string{"itemId": itemID})
	}
}

func (a *AppController) notifyVueStateChanged(reason string) {
	if a.vueWin != nil && !a.quitting {
		a.emitVueEvent(vueStateChangedEvent, map[string]string{"reason": reason})
		// 库变更同步给已授权 assets:read 的活跃插件页（assets.changed）。
		a.notifyPluginAssetsChanged(reason)
	}
}

func (a *AppController) notifyVueNotice(msg string) {
	if a.vueWin != nil && !a.quitting && strings.TrimSpace(msg) != "" {
		a.emitVueEvent(vueNoticeEvent, map[string]string{"message": msg})
	}
}

// emitPaceChanged 向受信 Vue WebView 推送系统负载决策（assetry:pace-changed）。
func (a *AppController) emitPaceChanged(d pace.Decision) {
	if a.quitting || a.vueWin == nil || a.vueWin.IsDestroyed() {
		return
	}
	payload := paceChangedPayload{
		Level: string(d.Level), Thermal: string(d.Thermal),
		MemoryPressure: string(d.MemoryPressure), OnBattery: d.OnBattery,
		MotionPaused: d.MotionPaused,
	}
	if a.vueWebView != nil && !a.vueWebView.IsDestroyed() {
		if pg := a.vueWebView.Page(); pg != nil {
			_ = vuePaceChangedEvent.EmitPage(pg, payload)
			return
		}
	}
	_ = vuePaceChangedEvent.Emit(a.vueWin, payload)
}

func newVueAppAssetHandler() http.Handler {
	distFS, err := frontend.DistFS()
	if err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "前端资源加载失败: "+err.Error(), http.StatusInternalServerError)
		})
	}
	fileServer := http.FileServer(http.FS(distFS))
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
		if clean == "" || clean == "." {
			clean = "index.html"
		}
		if f, err := distFS.Open(clean); err == nil {
			info, statErr := f.Stat()
			_ = f.Close()
			if statErr == nil && !info.IsDir() {
				fileServer.ServeHTTP(w, r)
				return
			}
		}
		if strings.Contains(path.Base(clean), ".") {
			http.NotFound(w, r)
			return
		}
		indexBytes, err := iofs.ReadFile(distFS, "index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(indexBytes)
	})
}
