package appui

import (
	"fmt"
	iofs "io/fs"
	"log"
	"net/http"
	"path"
	"strings"
	"sync"

	"assetry/frontend"
	"assetry/internal/core/ingest"
	"assetry/internal/facade"
	"github.com/egoist/mygo"
)

var (
	vueStateChangedEvent = mygo.NewEvent[map[string]string]("assetry:changed")
	vueShellRegisterOnce sync.Once
)

// shouldLaunchVueShell 判断当前 Hub 启动/激活时是否优先拉起 S2 实验性 Vue 3 主窗。
// 仅在多文件夹 Hub 模式下生效；默认保持原生主窗，不搬迁旧单库与引导窗逻辑。
func (a *AppController) shouldLaunchVueShell() bool {
	if a.store == nil || !a.store.IsHubMode() {
		return false
	}
	return a.opts.ExperimentalVueShell || a.prefs.ExperimentalVueShell
}

// buildFacadeService 构造供 Vue 3 实验主窗、轻插件与 MCP 复用的极简 Go 能力门面。
// 所有写库调用均强制经 mygo.RunOnMain 投递到主线程执行，拖入文件复用异步三段式收容管线。
func (a *AppController) buildFacadeService() *facade.Service {
	if a.facadeSvc != nil {
		return a.facadeSvc
	}
	a.facadeSvc = facade.NewService(facade.Options{
		Store:     a.store,
		RunOnMain: mygo.RunOnMain,
		OpenHandler: func(action, target string) error {
			lower := strings.ToLower(strings.TrimSpace(target))
			isHTTP := strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
			switch action {
			case "reveal":
				mygo.Shell.ShowItemInFolder(target)
				return nil
			case "external":
				return mygo.Shell.OpenExternal(target)
			case "quicklook":
				return mygo.Shell.PreviewItem(target)
			default:
				if isHTTP {
					return mygo.Shell.OpenExternal(target)
				}
				return mygo.Shell.OpenPath(target)
			}
		},
		ClipboardWriter: func(text string) error {
			mygo.Clipboard.WriteText(text)
			return nil
		},
		DropIngest: func(paths []string, targetMountUID string) (int, error) {
			return a.ingestDroppedPathsForMount(paths, targetMountUID)
		},
		RescanMount: func(mountUID string) error {
			a.scanSingleMountAsync(mountUID)
			return nil
		},
		OnStateChanged: func(reason string) {
			a.notifyVueStateChanged(reason)
			a.invalidateAll()
		},
	})
	return a.facadeSvc
}

// ingestDroppedPathsForMount 通过 005/013 异步三段式收容流水线接管来自 Vue 主窗原生 OnFileDrop 的真实路径。
// 绝不调用同步 IngestFiles，严格遵守 verify.sh 异步收容守卫与主线程不卡顿底线。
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
	uid := strings.TrimSpace(targetMountUID)
	if a.store.IsHubMode() && uid != "" {
		if m, ok := a.store.MountByUID(uid); ok && m.State == "online" && m.Capability.CanWrite() {
			batch, jobs, err = a.store.BeginMountFileIngest(m.UID, clean, false)
		} else {
			return 0, fmt.Errorf("目标文件夹当前离线或为只读保护，无法拖入文件")
		}
	} else {
		batch, jobs, err = a.store.BeginFileIngest(clean, false)
	}
	if err != nil {
		return 0, err
	}
	if batch == nil || len(jobs) == 0 {
		return 0, nil
	}
	a.launchIngestBatch(batch, jobs, false)
	return len(jobs), nil
}

// ensureVueShellProtocols 在应用启动就绪时一次性注册 Go 能力门面绑定与本地安全协议（assetry-app / assetry-media）。
func (a *AppController) ensureVueShellProtocols() {
	svc := a.buildFacadeService()
	vueShellRegisterOnce.Do(func() {
		mygo.BindAs("Assetry", svc)
		if !mygo.Protocol.IsHandled("assetry-app") {
			if err := mygo.Protocol.Handle("assetry-app", newVueAppAssetHandler()); err != nil {
				log.Printf("assetry/vue: 注册 assetry-app 协议失败: %v", err)
			}
		}
		if !mygo.Protocol.IsHandled("assetry-media") {
			if err := mygo.Protocol.Handle("assetry-media", facade.NewMediaHandler(svc)); err != nil {
				log.Printf("assetry/vue: 注册 assetry-media 协议失败: %v", err)
			}
		}
		if !mygo.Protocol.IsHandled("assetry-plugin") {
			if host := a.ensurePluginHost(); host != nil {
				if err := mygo.Protocol.Handle("assetry-plugin", host.Handler()); err != nil {
					log.Printf("assetry/plugin: 注册 assetry-plugin 协议失败: %v", err)
				}
			}
		}
	})
}

// showVueMainWindow 打开或聚焦 S2 双窗并行的实验性 Vue 3 主窗（与原生 Metal 刘海同进程共存）。
func (a *AppController) showVueMainWindow() {
	if a.store == nil || !a.store.IsHubMode() {
		a.showMainWindow()
		return
	}
	a.ensureVueShellProtocols()
	if a.onboardingWin != nil {
		a.onboardingWin.Hide()
	}
	if a.mainWin != nil {
		a.mainWin.Hide()
	}
	if a.vueWin == nil {
		a.vueWin = mygo.NewWindow(mygo.WindowOptions{
			Title:           "assetry · Vue 3",
			Width:           MainWindowWidth,
			Height:          MainWindowHeight,
			MinWidth:        860,
			MinHeight:       560,
			TitleBarStyle:   mygo.TitleBarHiddenInset,
			BackgroundColor: "#F7F5F0",
			StateKey:        "vue-main-window",
			URL:             "assetry-app://app/",
		})
		a.vueWin.OnClose(func(e *mygo.CloseEvent) {
			if a.quitting {
				return
			}
			e.PreventDefault()
			a.vueWin.Hide()
		})
		a.vueWin.OnFileDrop(func(e *mygo.FileDropEvent) {
			if e == nil || len(e.Paths) == 0 {
				return
			}
			mygo.RunOnMain(func() {
				if _, err := a.ingestDroppedPathsForMount(e.Paths, ""); err != nil {
					log.Printf("assetry/vue: 原生拖入文件失败: %v", err)
				}
			})
		})
	}
	a.vueWin.Show()
	a.vueWin.Focus()
	a.notifyVueStateChanged("show")
}

// notifyVueStateChanged 通知已打开的 Vue 3 实验主窗刷新视图状态，保持与原生主窗、刘海和桥接同步。
func (a *AppController) notifyVueStateChanged(reason string) {
	if a.vueWin == nil || a.quitting {
		return
	}
	_ = vueStateChangedEvent.Emit(a.vueWin, map[string]string{"reason": reason})
}

// newVueAppAssetHandler 返回服务于 assetry-app://app/ 的嵌入式静态前端 HTTP 处理器（含 SPA 回退与方法校验）。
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
		rawPath := r.URL.Path
		if strings.Contains(rawPath, "..") {
			http.NotFound(w, r)
			return
		}
		clean := strings.TrimPrefix(path.Clean("/"+rawPath), "/")
		if clean == "" || clean == "." {
			clean = "index.html"
		}
		if f, openErr := distFS.Open(clean); openErr == nil {
			info, statErr := f.Stat()
			_ = f.Close()
			if statErr == nil && !info.IsDir() {
				fileServer.ServeHTTP(w, r)
				return
			}
		}
		// 仅对无扩展名的前端路由回退 index.html，缺失静态文件如实返回 404
		if strings.Contains(path.Base(clean), ".") {
			http.NotFound(w, r)
			return
		}
		indexBytes, readErr := iofs.ReadFile(distFS, "index.html")
		if readErr != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(indexBytes)
	})
}
