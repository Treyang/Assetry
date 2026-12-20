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

const (
	captureWatchDebounce, captureStableWindow, captureSignalFallback = 50 * time.Millisecond, 50 * time.Millisecond, 3 * time.Second
)

func (a *AppController) captureWired() bool {
	return a != nil && (a.captureWiringEnabled || a.captureMgrOverride != nil || a.capturePrefsBackend != nil || a.captureChecker != nil || strings.TrimSpace(a.captureLockPath) != "")
}

func (a *AppController) captureManager() *capture.Manager {
	if a == nil || !a.captureWired() || a.store == nil {
		return nil
	}
	if a.captureMgrOverride != nil {
		return a.captureMgrOverride
	}
	return lockGet(&a.captureMu, func() *capture.Manager {
		if a.captureMgr != nil {
			return a.captureMgr
		}
		backend := pick[capture.PrefsBackend](a.capturePrefsBackend != nil, a.capturePrefsBackend, capture.NewMacDefaultsBackend())
		checker := pick[capture.ProcessChecker](a.captureChecker != nil, a.captureChecker, capture.OSProcessChecker{})
		lockPath := strings.TrimSpace(a.captureLockPath)
		if lockPath == "" {
			p, err := capture.DefaultLockPath()
			if err != nil {
				log.Printf("assetry/capture: 计算截屏接管锁路径失败: %v", err)
				return nil
			}
			lockPath = p
		}
		mgr, err := capture.NewManager(capture.ManagerOptions{Backend: backend, Checker: checker, LockPath: lockPath, PID: os.Getpid(), PIDAlive: capture.OSPIDAlive, OursPath: a.screenshotsTargetDirLocked0(), AppVersion: firstNonEmpty(a.captureVersion, core.AppVersion)})
		if err != nil {
			log.Printf("assetry/capture: 创建截屏接管管理器失败: %v", err)
			return nil
		}
		a.captureMgr = mgr
		return mgr
	})
}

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
func (a *AppController) screenshotsTargetDir() string { return a.screenshotsTargetDirLocked0() }
func (a *AppController) setCaptureConflict(kind, msg, p string) {
	withLock(&a.captureMu, func() { a.captureConflictKind, a.captureConflictMsg, a.captureConflictPath = kind, msg, p })
	when(kind != "" && a.view != nil, func() { a.view.MainBannerToast = msg })
}
func (a *AppController) clearCaptureConflict() {
	withLock(&a.captureMu, func() { a.captureConflictKind, a.captureConflictMsg, a.captureConflictPath = "", "", "" })
}

func (a *AppController) retargetIfActive(mgr *capture.Manager) {
	if mgr != nil && mgr.IsActive() {
		if target := a.screenshotsTargetDir(); target != "" && !capture.EqualLocationPath(target, mgr.OursPath()) {
			if err := mgr.Retarget(target); err != nil {
				log.Printf("assetry/capture: 更新截屏接管目标失败: %v", err)
			}
		}
	}
}

func (a *AppController) initCaptureOnLibraryBound() {
	mgr := a.captureManager()
	if mgr == nil {
		return
	}
	a.ensurePrefs()
	a.retargetIfActive(mgr)
	when(a.prefs.Capture.AutoTakeover, func() { _ = a.startCaptureTakeover(a.prefs.Capture.AllowOverrideCustom) })
}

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

func (a *AppController) startCaptureTakeover(confirmCustom bool) facade.CaptureStatusDTO {
	mgr := a.captureManager()
	if mgr == nil {
		return a.captureStatusDTO()
	}
	a.retargetIfActive(mgr)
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
		when(res.Outcome == capture.TakeoverOutcomeRecovered, func() { a.reportIngestNotice(model.NoticeInfo, res.Message, false) })
	case capture.TakeoverOutcomeExternalRespected:
		a.stopCaptureWatcherOnly()
		a.clearCaptureConflict()
		a.reportIngestNotice(model.NoticeInfo, res.Message, false)
	case capture.TakeoverOutcomeConflictTendedero, capture.TakeoverOutcomeConflictCustom:
		a.setCaptureConflict(res.Conflict.Kind, res.Message, res.Conflict.CurrentPath)
		a.notifyVueStateChanged("capture:conflict")
	default:
		log.Printf("assetry/capture: 截屏接管未执行（%s）: %s", res.Outcome, res.Message)
	}
	return a.captureStatusDTO()
}

func (a *AppController) stopCaptureTakeover(restore bool) {
	a.stopCaptureWatcherOnly()
	if mgr := a.captureManager(); mgr != nil && restore {
		if res, err := mgr.Restore(); err != nil {
			log.Printf("assetry/capture: 还原系统截图位置失败: %v", err)
		} else {
			log.Printf("assetry/capture: %s", res.Message)
		}
	}
}

func (a *AppController) restoreCaptureOnQuit() {
	if !a.captureWired() {
		return
	}
	a.stopCaptureWatcherOnly()
	if mgr := a.captureManager(); mgr != nil {
		if res, err := mgr.Restore(); err != nil {
			log.Printf("assetry/capture: 退出时还原系统截图位置失败: %v", err)
		} else if res.Outcome != capture.RestoreOutcomeNoTakeover {
			log.Printf("assetry/capture: %s", res.Message)
		}
	}
}

func (a *AppController) retargetCaptureAfterHubMigrate() {
	mgr := a.captureManager()
	if mgr == nil || !mgr.IsActive() {
		return
	}
	a.stopCaptureWatcherOnly()
	if target := a.screenshotsTargetDir(); target != "" {
		if err := mgr.Retarget(target); err != nil {
			log.Printf("assetry/capture: 数据目录迁移后更新截屏目标失败: %v", err)
			return
		}
		a.ensureCaptureWatcher()
	}
}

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
	when(overridden, func() {
		a.stopCaptureWatcherOnly()
		a.clearCaptureConflict()
		when(a.view != nil, func() { a.view.MainBannerToast = msg })
		a.notifyVueNotice(msg)
		a.notifyVueStateChanged("capture:external")
		log.Printf("assetry/capture: %s", msg)
	})
}

func (a *AppController) ensureCaptureWatcher() {
	if lockGet(&a.captureMu, func() bool { return a.captureWatcher != nil }) {
		return
	}
	root := firstNonEmpty(a.screenshotsTargetDir(), a.captureManagerOursPath())
	if root == "" {
		return
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		log.Printf("assetry/capture: 创建截屏目录失败: %v", err)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	watcher, err := a.watchFiles(ctx, root, mygo.FileWatchOptions{
		Recursive: false, Debounce: captureWatchDebounce,
		Ignore: func(relPath string, _ bool) bool {
			if idx := strings.LastIndex(relPath, "/"); idx >= 0 {
				relPath = relPath[idx+1:]
			}
			return strings.HasPrefix(relPath, ".")
		},
	})
	if err != nil {
		cancel()
		log.Printf("assetry/capture: 截屏目录监听启动失败（已回退聚焦扫描）: %v", err)
		return
	}
	if !lockGet(&a.captureMu, func() bool {
		if a.quittingAtomic.Load() || a.captureWatcher != nil {
			return false
		}
		a.captureWatcher, a.captureWatchCancel = watcher, cancel
		return true
	}) {
		cancel()
		_ = watcher.Close()
		return
	}
	go a.monitorCaptureWatcher(ctx, watcher, root)
}

func (a *AppController) captureManagerOursPath() string {
	if mgr := a.captureManager(); mgr != nil {
		return mgr.OursPath()
	}
	return ""
}

func (a *AppController) stopCaptureWatcherOnly() {
	var (
		watcher *mygo.FileWatcher
		cancel  context.CancelFunc
	)
	withLock(&a.captureMu, func() {
		watcher, cancel = a.captureWatcher, a.captureWatchCancel
		a.captureWatcher, a.captureWatchCancel = nil, nil
	})
	when(cancel != nil, func() { cancel() })
	when(watcher != nil, func() { _ = watcher.Close() })
}

func (a *AppController) monitorCaptureWatcher(ctx context.Context, watcher *mygo.FileWatcher, root string) {
	for {
		events, err := watcher.Next(ctx)
		if err != nil {
			when(!errors.Is(err, io.EOF) && !errors.Is(err, context.Canceled), func() { log.Printf("assetry/capture: 截屏监听结束：%v（已回退聚焦扫描）", err) })
			withLock(&a.captureMu, func() {
				when(a.captureWatcher == watcher, func() { a.captureWatcher, a.captureWatchCancel = nil, nil })
			})
			return
		}
		for _, ev := range events {
			if ev.IsDir || ev.Op == mygo.FileRemove || strings.HasPrefix(filepath.Base(filepath.FromSlash(ev.Path)), ".") {
				continue
			}
			a.queueScreenshotFile(filepath.Join(root, filepath.FromSlash(ev.Path)))
		}
	}
}

func (a *AppController) queueScreenshotFile(absPath string) {
	if !lockGet(&a.captureMu, func() bool {
		when(a.capturePending == nil, func() { a.capturePending = make(map[string]bool) })
		if a.capturePending[absPath] {
			return false
		}
		a.capturePending[absPath] = true
		return true
	}) {
		return
	}
	go func() {
		defer withLock(&a.captureMu, func() { delete(a.capturePending, absPath) })
		a.processScreenshotFile(absPath)
	}()
}

func (a *AppController) processScreenshotFile(absPath string) {
	waitFn := pick(a.captureWaitFn != nil, a.captureWaitFn, func(ctx context.Context, p string) (bool, string, error) {
		return capture.WaitFileStable(ctx, p, captureStableWindow)
	})
	complete, format, err := waitFn(context.Background(), absPath)
	if err != nil {
		log.Printf("assetry/capture: 等待截屏文件 %s 稳定失败: %v", absPath, err)
		return
	}
	isShot := pick(a.captureXattrFn != nil, a.captureXattrFn, capture.IsScreenCaptureXattr)(absPath)
	fromRect, hasFrom := pick(a.captureRectFn != nil, a.captureRectFn, capture.ScreenCaptureGlobalRect)(absPath)
	tags := pick(isShot, []string{"#截图"}, nil)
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
		items, regErr := pick(register != nil, register, a.store.RegisterMountFiles)(mount.UID, []string{relSlash}, tags)
		if regErr != nil {
			log.Printf("assetry/capture: 登记截屏文件 %s 失败: %v", relSlash, regErr)
			when(len(items) == 0, func() {
				a.reportIngestNotice(model.NoticeError, "新截图已落盘但登记失败："+regErr.Error(), false)
			})
		}
		for i := range items {
			it := items[i]
			a.afterScreenshotIngest(&it, fromRect, hasFrom)
		}
		when(!complete, func() {
			log.Printf("assetry/capture: 文件 %s（%s）尾字节未确认完整，已按普通文件登记，缩略图可能需重建", relSlash, format)
		})
	})
}

func (a *AppController) shouldSkipPasteboardRead() (bool, string) {
	return capture.ShouldSkipPasteboard(pick(a.capturePasteTypesFn != nil, a.capturePasteTypesFn, capture.PasteboardTypes)(), pick(a.captureSecureInputFn != nil, a.captureSecureInputFn, capture.IsSecureEventInputEnabled)())
}

func (a *AppController) installCaptureSignalHandler(ch chan os.Signal) {
	if !lockGet(&a.captureMu, func() bool {
		if a.captureSignalsOn {
			return false
		}
		a.captureSignalsOn = true
		return true
	}) {
		return
	}
	when(ch == nil, func() { ch = make(chan os.Signal, 1); signal.Notify(ch, os.Interrupt, syscall.SIGTERM) })
	go func() {
		<-ch
		if mgr := a.captureManager(); mgr != nil {
			if res, err := mgr.Restore(); err != nil {
				log.Printf("assetry/capture: 信号退出还原失败: %v", err)
			} else if res.Outcome != capture.RestoreOutcomeNoTakeover {
				log.Printf("assetry/capture: %s", res.Message)
			}
		}
		a.runOnMainSafe(a.captureDispatch, a.triggerAppQuit)
		when(a.captureDispatch == nil && a.appQuitFn == nil, func() { time.AfterFunc(captureSignalFallback, func() { os.Exit(0) }) })
	}()
}

func (a *AppController) captureStatusDTO() facade.CaptureStatusDTO {
	a.ensurePrefs()
	dto := facade.CaptureStatusDTO{Enabled: a.prefs.Capture.AutoTakeover, TargetDir: a.screenshotsTargetDir()}
	withLock(&a.captureMu, func() { dto.ConflictKind, dto.ConflictMessage = a.captureConflictKind, a.captureConflictMsg })
	if mgr := a.captureManager(); mgr != nil {
		if st, err := mgr.Status(); err == nil {
			dto.Active, dto.HasBackupLock, dto.OriginalLocation = st.Active, st.HasLock, st.OriginalLocation
			dto.TargetDir = firstNonEmpty(dto.TargetDir, st.OursPath)
		} else {
			log.Printf("assetry/capture: 读取接管状态失败: %v", err)
		}
		return dto
	}
	lockPath := strings.TrimSpace(a.captureLockPath)
	if lockPath == "" {
		lockPath, _ = capture.DefaultLockPath()
	}
	if lockPath != "" {
		if lock, exists, err := capture.LoadLockFile(lockPath); err == nil && exists {
			dto.HasBackupLock, dto.TargetDir = true, firstNonEmpty(dto.TargetDir, lock.OursPath)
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
	when(req.ConfirmCustomOverride, func() { a.prefs.Capture.AllowOverrideCustom = true })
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
