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
	"assetry/internal/facade"
	"github.com/egoist/mygo"
)

var (
	vueStateChangedEvent = mygo.NewEvent[map[string]string]("assetry:changed")
	vueFileChangedEvent  = mygo.NewEvent[map[string]string]("assetry:file-changed")
	vueOpenSettingsEvent = mygo.NewEvent[map[string]string]("assetry:open-settings")
	vueSelectItemEvent   = mygo.NewEvent[map[string]string]("assetry:select-item")
	vueNoticeEvent       = mygo.NewEvent[map[string]string]("assetry:notice")
	vueShellRegisterOnce sync.Once
)

func (a *AppController) buildFacadeService() *facade.Service {
	if a.facadeSvc != nil {
		return a.facadeSvc
	}
	a.facadeSvc = facade.NewService(facade.Options{
		Store: a.store, RunOnMain: mygo.RunOnMain,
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
			a.syncMountWatchers()
			a.notifyVueStateChanged(reason)
			a.invalidateNotch()
		},
		TriggerOCR: func() { a.pumpOCR() }, TriggerAISummary: func() { a.pumpAISummary() },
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
		GetPreferences: func() facade.PreferencesDTO { return a.preferencesToFacadeDTO() },
		SavePreferences: func(dto facade.PreferencesDTO) (facade.PreferencesDTO, error) {
			return a.applyFacadePreferencesDTO(dto), nil
		},
		SaveSmartViews: func(views []facade.SmartViewPresetDTO) ([]facade.SmartViewPresetDTO, error) {
			return a.saveSmartViewsNow(views)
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
		for scheme, h := range map[string]http.Handler{"assetry-app": newVueAppAssetHandler(), "assetry-media": facade.NewMediaHandler(svc)} {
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
		a.vueWin = mygo.NewWindow(mygo.WindowOptions{
			Title: core.AppName, Width: MainWindowWidth, Height: MainWindowHeight,
			MinWidth: MainWindowMinW, MinHeight: MainWindowMinH,
			TitleBarStyle: mygo.TitleBarHiddenInset, BackgroundColor: "#F7F5F0",
			StateKey: "main-window", URL: "assetry-app://app/",
		})
		a.vueWin.OnClose(func(e *mygo.CloseEvent) {
			if !a.quitting {
				e.PreventDefault()
				a.vueWin.Hide()
			}
		})
		a.vueWin.OnFocus(func() { a.onVueWindowFocus() })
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
	a.notifyVueStateChanged("show")
}

func (a *AppController) openVueSettings() {
	a.showVueMainWindow()
	if a.vueWin != nil && !a.quitting {
		_ = vueOpenSettingsEvent.Emit(a.vueWin, map[string]string{"section": "general"})
	}
}

func (a *AppController) openVueItem(itemID string) {
	a.showVueMainWindow()
	if a.vueWin != nil && !a.quitting && strings.TrimSpace(itemID) != "" {
		_ = vueSelectItemEvent.Emit(a.vueWin, map[string]string{"itemId": itemID})
	}
}

func (a *AppController) notifyVueStateChanged(reason string) {
	if a.vueWin != nil && !a.quitting {
		_ = vueStateChangedEvent.Emit(a.vueWin, map[string]string{"reason": reason})
	}
}

func (a *AppController) notifyVueNotice(msg string) {
	if a.vueWin != nil && !a.quitting && strings.TrimSpace(msg) != "" {
		_ = vueNoticeEvent.Emit(a.vueWin, map[string]string{"message": msg})
	}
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
