package appui

import (
	"context"
	"errors"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/capture"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/facade"
	"github.com/egoist/mygo"
)

// 017 M4 零 TCC 截屏接管接线：系统偏好状态机住在 internal/core/capture，
// 本文件只负责生命周期（绑库启动/聚焦感知/退出与信号还原）、目录监听与新文件入库、粘贴守卫。
// 未接线控制器（单测夹具默认未置 captureWiringEnabled 且无假后端）-manager 为 nil，全部路径安全空转。
const (
	captureWatchDebounce  = 200 * time.Millisecond
	captureStableWindow   = 300 * time.Millisecond
	captureSignalFallback = 3 * time.Second
)

func (a *AppController) captureWired() bool {
	if a == nil {
		return false
	}
	return a.captureWiringEnabled || a.captureMgrOverride != nil || a.capturePrefsBackend != nil || a.captureChecker != nil || strings.TrimSpace(a.captureLockPath) != ""
}

// captureManager 懒创建接管管理器（生产用 defaults 后端，测试经字段注入假后端/假探测）。
func (a *AppController) captureManager() *capture.Manager {
	if a == nil || !a.captureWired() || a.store == nil {
		return nil
	}
	if a.captureMgrOverride != nil {
		return a.captureMgrOverride
	}
	a.captureMu.Lock()
	defer a.captureMu.Unlock()
	if a.captureMgr != nil {
		return a.captureMgr
	}
	backend := a.capturePrefsBackend
	if backend == nil {
		backend = capture.NewMacDefaultsBackend()
	}
	checker := a.captureChecker
	if checker == nil {
		checker = capture.OSProcessChecker{}
	}
	lockPath := strings.TrimSpace(a.captureLockPath)
	if lockPath == "" {
		defPath, err := capture.DefaultLockPath()
		if err != nil {
			log.Printf("assetry/capture: 计算截屏接管锁路径失败: %v", err)
			return nil
		}
		lockPath = defPath
	}
	version := strings.TrimSpace(a.captureVersion)
	if version == "" {
		version = core.AppVersion
	}
	mgr, err := capture.NewManager(capture.ManagerOptions{
		Backend: backend, Checker: checker, LockPath: lockPath,
		PID: os.Getpid(), PIDAlive: capture.OSPIDAlive,
		OursPath: a.screenshotsTargetDirLocked0(), AppVersion: version,
	})
	if err != nil {
		log.Printf("assetry/capture: 创建截屏接管管理器失败: %v", err)
		return nil
	}
	a.captureMgr = mgr
	return mgr
}

// screenshotsTargetDirLocked0 在未持有 captureMu 的构造路径取目标目录（仅建管理器时调用）。
func (a *AppController) screenshotsTargetDirLocked0() string {
	if a == nil || a.store == nil {
		return ""
	}
	if m, ok := a.store.ScreenshotsMount(); ok && strings.TrimSpace(m.RootPath) != "" {
		return m.RootPath
	}
	if hub := strings.TrimSpace(a.store.HubDataDir()); hub != "" {
		return filepath.Join(hub, libfs.ScreenshotsDirName)
	}
	return ""
}

func (a *AppController) screenshotsTargetDir() string {
	return a.screenshotsTargetDirLocked0()
}

func (a *AppController) setCaptureConflict(kind, msg, path string) {
	a.captureMu.Lock()
	a.captureConflictKind, a.captureConflictMsg, a.captureConflictPath = kind, msg, path
	a.captureMu.Unlock()
	if kind != "" && a.view != nil {
		a.view.MainBannerToast = msg
	}
}

func (a *AppController) clearCaptureConflict() {
	a.captureMu.Lock()
	a.captureConflictKind, a.captureConflictMsg, a.captureConflictPath = "", "", ""
	a.captureMu.Unlock()
}

func (a *AppController) initCaptureOnLibraryBound() {
	mgr := a.captureManager()
	if mgr == nil {
		return
	}
	a.ensurePrefs()
	// 重绑/迁移后目标目录可能变化：已激活时把锁内目标刷成新目录（original 不变）。
	if mgr.IsActive() {
		if target := a.screenshotsTargetDir(); target != "" && !capture.EqualLocationPath(target, mgr.OursPath()) {
			if err := mgr.Retarget(target); err != nil {
				log.Printf("assetry/capture: 库重绑后更新截屏目标失败: %v", err)
			}
		}
	}
	if !a.prefs.Capture.AutoTakeover {
		return
	}
	_ = a.startCaptureTakeover(a.prefs.Capture.AllowOverrideCustom)
}

// syncCaptureTakeoverFromPrefs 由偏好 DTO 回写触发：开关变化即对齐接管状态机。
func (a *AppController) syncCaptureTakeoverFromPrefs() {
	if a.captureManager() == nil {
		return
	}
	a.ensurePrefs()
	if a.prefs.Capture.AutoTakeover {
		_ = a.startCaptureTakeover(a.prefs.Capture.AllowOverrideCustom)
	} else {
		a.stopCaptureTakeover(true)
	}
}

// startCaptureTakeover 执行接管并按结果启停监听、登记冲突横幅；返回最新状态 DTO。
func (a *AppController) startCaptureTakeover(confirmCustom bool) facade.CaptureStatusDTO {
	mgr := a.captureManager()
	if mgr == nil {
		return a.captureStatusDTO()
	}
	// 目标目录随当前挂载（迁移后已由 hub:migrate 路径 Retarget，这里再对齐一次防漂移）。
	if target := a.screenshotsTargetDir(); target != "" && !capture.EqualLocationPath(target, mgr.OursPath()) && mgr.IsActive() {
		if err := mgr.Retarget(target); err != nil {
			log.Printf("assetry/capture: 更新截屏接管目标失败: %v", err)
		}
	}
	res, err := mgr.Takeover(confirmCustom)
	if err != nil {
		log.Printf("assetry/capture: 截屏接管失败: %v", err)
		a.setCaptureConflict("", err.Error(), "")
		return a.captureStatusDTO()
	}
	switch res.Outcome {
	case capture.TakeoverOutcomeTookOver, capture.TakeoverOutcomeRecovered, capture.TakeoverOutcomeAlreadyActive:
		a.clearCaptureConflict()
		a.ensureCaptureWatcher()
		if res.Outcome == capture.TakeoverOutcomeRecovered {
			a.reportIngestNotice(model.NoticeInfo, res.Message, false)
		}
	case capture.TakeoverOutcomeExternalRespected:
		a.stopCaptureWatcherOnly()
		a.clearCaptureConflict()
		a.reportIngestNotice(model.NoticeInfo, res.Message, false)
	case capture.TakeoverOutcomeConflictTendedero, capture.TakeoverOutcomeConflictCustom:
		a.setCaptureConflict(res.Conflict.Kind, res.Message, res.Conflict.CurrentPath)
		a.notifyVueStateChanged("capture:conflict")
	default:
		// owned_by_other 等：仅记录，不强行抢占。
		log.Printf("assetry/capture: 截屏接管未执行（%s）: %s", res.Outcome, res.Message)
	}
	return a.captureStatusDTO()
}

// stopCaptureTakeover 停监听并（restore 时）比较后还原系统截图位置。
func (a *AppController) stopCaptureTakeover(restore bool) {
	a.stopCaptureWatcherOnly()
	mgr := a.captureManager()
	if mgr == nil || !restore {
		return
	}
	res, err := mgr.Restore()
	if err != nil {
		log.Printf("assetry/capture: 还原系统截图位置失败: %v", err)
		return
	}
	log.Printf("assetry/capture: %s", res.Message)
}

// restoreCaptureOnQuit 退出收尾：停监听 + 比较后还原（幂等，可与信号路径各调一次）。
func (a *AppController) restoreCaptureOnQuit() {
	if !a.captureWired() {
		return
	}
	a.stopCaptureWatcherOnly()
	mgr := a.captureManager()
	if mgr == nil {
		return
	}
	res, err := mgr.Restore()
	if err != nil {
		log.Printf("assetry/capture: 退出时还原系统截图位置失败: %v", err)
		return
	}
	if res.Outcome != capture.RestoreOutcomeNoTakeover {
		log.Printf("assetry/capture: %s", res.Message)
	}
}

// retargetCaptureAfterHubMigrate 数据目录迁移后把接管目标切到新 screenshots/（original 保持不变）。
func (a *AppController) retargetCaptureAfterHubMigrate() {
	mgr := a.captureManager()
	if mgr == nil || !mgr.IsActive() {
		return
	}
	a.stopCaptureWatcherOnly()
	target := a.screenshotsTargetDir()
	if target == "" {
		return
	}
	if err := mgr.Retarget(target); err != nil {
		log.Printf("assetry/capture: 数据目录迁移后更新截屏目标失败: %v", err)
		return
	}
	a.ensureCaptureWatcher()
}

// checkCaptureExternalOverride 聚焦时感知外部篡改：放弃接管清锁并提示，绝不覆写用户新位置。
func (a *AppController) checkCaptureExternalOverride() {
	mgr := a.captureManager()
	if mgr == nil {
		return
	}
	overridden, msg, err := mgr.CheckExternalOverride()
	if err != nil {
		log.Printf("assetry/capture: 检测截图位置外部篡改失败: %v", err)
		return
	}
	if !overridden {
		return
	}
	a.stopCaptureWatcherOnly()
	a.clearCaptureConflict()
	if a.view != nil {
		a.view.MainBannerToast = msg
	}
	a.notifyVueNotice(msg)
	a.notifyVueStateChanged("capture:external")
	log.Printf("assetry/capture: %s", msg)
}

// ensureCaptureWatcher 非递归监听截屏目录（200ms 防抖，点开头临时文件忽略）。
func (a *AppController) ensureCaptureWatcher() {
	a.captureMu.Lock()
	if a.captureWatcher != nil {
		a.captureMu.Unlock()
		return
	}
	a.captureMu.Unlock()
	root := a.screenshotsTargetDir()
	if root == "" {
		root = a.captureManagerOursPath()
	}
	if strings.TrimSpace(root) == "" {
		return
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		log.Printf("assetry/capture: 创建截屏目录失败: %v", err)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	watcher, err := a.watchFiles(ctx, root, mygo.FileWatchOptions{
		Recursive: false,
		Debounce:  captureWatchDebounce,
		Ignore: func(relPath string, isDir bool) bool {
			name := relPath
			if idx := strings.LastIndex(relPath, "/"); idx >= 0 {
				name = relPath[idx+1:]
			}
			return strings.HasPrefix(name, ".")
		},
	})
	if err != nil {
		cancel()
		log.Printf("assetry/capture: 截屏目录监听启动失败（已回退聚焦扫描）: %v", err)
		return
	}
	a.captureMu.Lock()
	if a.quittingAtomic.Load() || a.captureWatcher != nil {
		a.captureMu.Unlock()
		cancel()
		_ = watcher.Close()
		return
	}
	a.captureWatcher = watcher
	a.captureWatchCancel = cancel
	a.captureMu.Unlock()
	go a.monitorCaptureWatcher(ctx, watcher, root)
}

func (a *AppController) captureManagerOursPath() string {
	if mgr := a.captureManager(); mgr != nil {
		return mgr.OursPath()
	}
	return ""
}

func (a *AppController) stopCaptureWatcherOnly() {
	a.captureMu.Lock()
	watcher, cancel := a.captureWatcher, a.captureWatchCancel
	a.captureWatcher, a.captureWatchCancel = nil, nil
	a.captureMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if watcher != nil {
		_ = watcher.Close()
	}
}

func (a *AppController) monitorCaptureWatcher(ctx context.Context, watcher *mygo.FileWatcher, root string) {
	for {
		events, err := watcher.Next(ctx)
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, context.Canceled) {
				log.Printf("assetry/capture: 截屏监听结束：%v（已回退聚焦扫描）", err)
			}
			a.captureMu.Lock()
			if a.captureWatcher == watcher {
				a.captureWatcher, a.captureWatchCancel = nil, nil
			}
			a.captureMu.Unlock()
			return
		}
		for _, ev := range events {
			if ev.IsDir || ev.Op == mygo.FileRemove {
				continue
			}
			name := filepath.Base(filepath.FromSlash(ev.Path))
			if strings.HasPrefix(name, ".") {
				continue
			}
			absPath := filepath.Join(root, filepath.FromSlash(ev.Path))
			a.queueScreenshotFile(absPath)
		}
	}
}

func (a *AppController) queueScreenshotFile(absPath string) {
	a.captureMu.Lock()
	if a.capturePending == nil {
		a.capturePending = make(map[string]bool)
	}
	if a.capturePending[absPath] {
		a.captureMu.Unlock()
		return
	}
	a.capturePending[absPath] = true
	a.captureMu.Unlock()
	go func() {
		defer func() {
			a.captureMu.Lock()
			delete(a.capturePending, absPath)
			a.captureMu.Unlock()
		}()
		a.processScreenshotFile(absPath)
	}()
}

// processScreenshotFile 异步等待文件写稳并校验尾字节，再回主线程原地入库（xattr 命中附 #截图 标签）。
// 未在窗口内写完的文件仍按普通文件登记（缩略图待重建由队列兜底），不静默丢弃。
func (a *AppController) processScreenshotFile(absPath string) {
	ctx := context.Background()
	waitFn := a.captureWaitFn
	if waitFn == nil {
		waitFn = func(ctx context.Context, path string) (bool, string, error) {
			return capture.WaitFileStable(ctx, path, captureStableWindow)
		}
	}
	complete, format, err := waitFn(ctx, absPath)
	if err != nil {
		log.Printf("assetry/capture: 等待截屏文件 %s 稳定失败: %v", absPath, err)
		return
	}
	xattrFn := a.captureXattrFn
	if xattrFn == nil {
		xattrFn = capture.IsScreenCaptureXattr
	}
	isShot := xattrFn(absPath)
	rectFn := a.captureRectFn
	if rectFn == nil {
		rectFn = capture.ScreenCaptureGlobalRect
	}
	fromRect, hasFrom := rectFn(absPath)
	var tags []string
	if isShot {
		tags = []string{"#截图"}
	}
	// store 读取（ScreenshotsMount）与相对路径计算全部留在主线程闭包内：
	// 后台协程只做等待稳定与 xattr 检查，绝不触碰主线程专属的 LibraryStore 状态。
	register := a.captureRegisterFn
	a.runOnMainSafe(a.captureDispatch, func() {
		if a.quittingAtomic.Load() || a.store == nil {
			return
		}
		mount, ok := a.store.ScreenshotsMount()
		if !ok {
			log.Printf("assetry/capture: 截屏挂载不可用，文件 %s 未登记", absPath)
			return
		}
		rel, relErr := filepath.Rel(mount.RootPath, absPath)
		if relErr != nil {
			log.Printf("assetry/capture: 计算截屏相对路径失败(%s): %v", absPath, relErr)
			return
		}
		relSlash := filepath.ToSlash(rel)
		var items []model.AssetItem
		var regErr error
		if register != nil {
			items, regErr = register(mount.UID, []string{relSlash}, tags)
		} else {
			items, regErr = a.store.RegisterMountFiles(mount.UID, []string{relSlash}, tags)
		}
		if regErr != nil {
			log.Printf("assetry/capture: 登记截屏文件 %s 失败: %v", relSlash, regErr)
			if len(items) == 0 {
				a.reportIngestNotice(model.NoticeError, "新截图已落盘但登记失败："+regErr.Error(), false)
			}
		}
		for i := range items {
			item := items[i]
			a.afterScreenshotIngest(&item, fromRect, hasFrom)
		}
		if !complete {
			log.Printf("assetry/capture: 文件 %s（%s）尾字节未确认完整，已按普通文件登记，缩略图可能需重建", relSlash, format)
		}
	})
}

// shouldSkipPasteboardRead 粘贴收容隐私守卫判定（刘海与主窗共用同一入口函数）。
func (a *AppController) shouldSkipPasteboardRead() (bool, string) {
	typesFn := a.capturePasteTypesFn
	if typesFn == nil {
		typesFn = capture.PasteboardTypes
	}
	secureFn := a.captureSecureInputFn
	if secureFn == nil {
		secureFn = capture.IsSecureEventInputEnabled
	}
	return capture.ShouldSkipPasteboard(typesFn(), secureFn())
}

// installCaptureSignalHandler 注册 SIGINT/SIGTERM 兜底：先同步比较还原，再请求主线程退出。
// ch 为 nil 时装配真实信号通道（生产路径）；测试注入假通道端口径一致。
func (a *AppController) installCaptureSignalHandler(ch chan os.Signal) {
	a.captureMu.Lock()
	if a.captureSignalsOn {
		a.captureMu.Unlock()
		return
	}
	a.captureSignalsOn = true
	a.captureMu.Unlock()
	if ch == nil {
		ch = make(chan os.Signal, 1)
		signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	}
	go func() {
		<-ch
		if mgr := a.captureManager(); mgr != nil {
			if res, err := mgr.Restore(); err != nil {
				log.Printf("assetry/capture: 信号退出还原失败: %v", err)
			} else if res.Outcome != capture.RestoreOutcomeNoTakeover {
				log.Printf("assetry/capture: %s", res.Message)
			}
		}
		a.runOnMainSafe(a.captureDispatch, func() { a.triggerAppQuit() })
		// 生产兜底：主线程若无响应，3 秒后强制退出避免截屏位置悬空（测试注入 dispatch 时不装配）。
		if a.captureDispatch == nil && a.appQuitFn == nil {
			time.AfterFunc(captureSignalFallback, func() { os.Exit(0) })
		}
	}()
}

// ---- facade 状态与窄 IPC 实现（经 facade.Options 回调注入，全部在主线程执行） ----

func (a *AppController) captureStatusDTO() facade.CaptureStatusDTO {
	a.ensurePrefs()
	dto := facade.CaptureStatusDTO{
		Enabled:   a.prefs.Capture.AutoTakeover,
		TargetDir: a.screenshotsTargetDir(),
	}
	a.captureMu.Lock()
	dto.ConflictKind = a.captureConflictKind
	dto.ConflictMessage = a.captureConflictMsg
	a.captureMu.Unlock()
	mgr := a.captureManager()
	if mgr != nil {
		if st, err := mgr.Status(); err == nil {
			dto.Active = st.Active
			dto.HasBackupLock = st.HasLock
			dto.OriginalLocation = st.OriginalLocation
			if dto.TargetDir == "" {
				dto.TargetDir = st.OursPath
			}
		} else {
			log.Printf("assetry/capture: 读取接管状态失败: %v", err)
		}
		return dto
	}
	// 未接线时仅只读核对锁文件存在性（不创建管理器、不触碰系统偏好）。
	lockPath := strings.TrimSpace(a.captureLockPath)
	if lockPath == "" {
		if defPath, err := capture.DefaultLockPath(); err == nil {
			lockPath = defPath
		}
	}
	if lockPath != "" {
		if lock, exists, err := capture.LoadLockFile(lockPath); err == nil && exists {
			dto.HasBackupLock = true
			if dto.TargetDir == "" {
				dto.TargetDir = lock.OursPath
			}
			if snap, ok := lock.Original[capture.KeyLocation]; ok && snap.Present {
				dto.OriginalLocation = snap.Value
			}
		}
	}
	return dto
}

func (a *AppController) facadeGetCaptureStatus() (facade.CaptureStatusDTO, error) {
	return a.captureStatusDTO(), nil
}

func (a *AppController) facadeSetCaptureTakeover(req facade.SetCaptureTakeoverRequest) (facade.CaptureStatusDTO, error) {
	a.ensurePrefs()
	a.prefs.Capture.AutoTakeover = req.Enabled
	if req.ConfirmCustomOverride {
		a.prefs.Capture.AllowOverrideCustom = true
	}
	if err := a.savePreferencesNow(); err != nil {
		return a.captureStatusDTO(), err
	}
	if req.Enabled {
		return a.startCaptureTakeover(req.ConfirmCustomOverride || a.prefs.Capture.AllowOverrideCustom), nil
	}
	a.stopCaptureTakeover(true)
	return a.captureStatusDTO(), nil
}

func (a *AppController) facadeRestoreScreencaptureNow() (facade.CaptureStatusDTO, error) {
	a.stopCaptureTakeover(true)
	return a.captureStatusDTO(), nil
}
