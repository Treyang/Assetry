package appui

import (
	"assetry/internal/core"
	"assetry/internal/core/capture"
	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/facade"
	"context"
	"errors"
	"fmt"
	"github.com/egoist/mygo"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	ingestBusyIndicatorDelay = 300 * time.Millisecond
	quitIngestCleanupTimeout = time.Second
)

type activeIngestBatch struct {
	id         uint64
	batch      *ingest.IngestBatch
	fromNotch  bool
	windowDrop bool
	remaining  int
}

func (a *AppController) quitDone() <-chan struct{} {
	return lockGet(&a.quitMu, func() <-chan struct{} {
		when(a.quitCh == nil, func() { a.quitCh = make(chan struct{}) })
		return a.quitCh
	})
}
func (a *AppController) markQuitting() {
	a.quitting = true
	a.quittingAtomic.Store(true)
	withLock(&a.quitMu, func() {
		when(a.quitCh == nil, func() { a.quitCh = make(chan struct{}) })
		when(!a.quitChClosed, func() { close(a.quitCh); a.quitChClosed = true })
	})
}
func (a *AppController) dispatchIngestToMain(fn func()) bool {
	if fn == nil {
		return false
	}
	if a.ingestDispatch != nil {
		a.ingestDispatch(fn)
		return true
	}
	if a.quittingAtomic.Load() {
		return false
	}
	if a.notchWin != nil {
		a.notchWin.Update(fn)
	} else {
		mygo.RunOnMain(fn)
	}
	return true
}
func (a *AppController) inFlightIngestCount() int {
	uiCount := 0
	for _, entry := range a.activeIngests {
		when(entry != nil, func() { uiCount += max(1, entry.remaining) })
	}
	return max(uiCount, a.storeInFlightIngestCount())
}
func (a *AppController) storeInFlightIngestCount() int {
	if a.ingestInFlightFn != nil {
		return a.ingestInFlightFn()
	}
	if a.store == nil {
		return 0
	}
	return a.store.InFlightIngestCount()
}
func (a *AppController) cancelAllStoreIngest() {
	if a.ingestCancelAllFn != nil {
		a.ingestCancelAllFn()
	} else if a.store != nil {
		a.store.CancelAllIngest()
	}
}
func (a *AppController) waitStoreIngestCleanup(timeout time.Duration) int {
	if a.ingestWaitCleanupFn != nil {
		return a.ingestWaitCleanupFn(timeout)
	}
	if a.store == nil {
		return 0
	}
	return a.store.WaitIngestCleanup(timeout)
}
func (a *AppController) closeStore() {
	if a.ingestStoreCloseFn != nil {
		a.ingestStoreCloseFn()
	} else if a.store != nil {
		a.store.Close()
	}
}
func (a *AppController) resolveNotchDropMountUID(fromNotch bool) string {
	if a.store != nil && a.store.IsHubMode() && fromNotch {
		a.ensurePrefs()
		if m, ok := a.store.ResolveWritableDropMount(a.prefs.Notch.DefaultDropMountUID); ok {
			return m.UID
		}
	}
	return ""
}
func (a *AppController) beginFileIngest(paths []string, fromNotch bool) (*ingest.IngestBatch, []*ingest.IngestJob, error) {
	if a.ingestBeginFilesFn != nil {
		return a.ingestBeginFilesFn(paths, fromNotch)
	}
	if a.store == nil {
		return nil, nil, errors.New("资产库尚未初始化")
	}
	if uid := a.resolveNotchDropMountUID(fromNotch); uid != "" {
		return a.store.BeginMountFileIngest(uid, paths, fromNotch)
	}
	return a.store.BeginFileIngest(paths, fromNotch)
}
func (a *AppController) beginImageBytesIngest(data []byte, ext string, fromNotch bool) (*ingest.IngestBatch, *ingest.IngestJob, error) {
	if a.ingestBeginImgFn != nil {
		return a.ingestBeginImgFn(data, ext, fromNotch)
	}
	if a.store == nil {
		return nil, nil, errors.New("资产库尚未初始化")
	}
	if uid := a.resolveNotchDropMountUID(fromNotch); uid != "" {
		return a.store.BeginMountImageBytesIngest(uid, data, ext, fromNotch)
	}
	return a.store.BeginImageBytesIngest(data, ext, fromNotch)
}
func (a *AppController) runIngestJob(job *ingest.IngestJob) (*ingest.PreparedIngest, error) {
	return pick(a.ingestRunJobFn != nil, a.ingestRunJobFn, ingest.RunIngestJob)(job)
}
func (a *AppController) discardPreparedIngest(prep *ingest.PreparedIngest) error {
	if prep == nil {
		return nil
	}
	return pick(a.ingestDiscardFn != nil, a.ingestDiscardFn, ingest.DiscardPreparedIngest)(prep)
}
func (a *AppController) abandonIngestJob(job *ingest.IngestJob) {
	when(job != nil, func() { pick(a.ingestAbandonFn != nil, a.ingestAbandonFn, ingest.AbandonIngestJob)(job) })
}
func (a *AppController) commitIngest(ctx context.Context, prep *ingest.PreparedIngest) (model.AssetItem, ingest.CommitOutcome, error) {
	if a.ingestCommitFn != nil {
		return a.ingestCommitFn(ctx, prep)
	}
	if a.store == nil {
		return model.AssetItem{}, ingest.CommitRejected, errors.New("资产库尚未初始化")
	}
	return a.store.CommitIngest(ctx, prep)
}
func (a *AppController) ingestFilesFromDialog(paths []string, fromNotch bool) {
	a.startFileIngest(paths, fromNotch)
}
func (a *AppController) startFileIngest(paths []string, fromNotch bool) {
	if len(paths) == 0 {
		return
	}
	batch, jobs, err := a.beginFileIngest(paths, fromNotch)
	if err != nil {
		a.reportIngestNotice(model.NoticeError, err.Error(), fromNotch)
		return
	}
	when(batch != nil && len(jobs) > 0, func() { a.launchIngestBatch(batch, jobs, fromNotch, false) })
}
func (a *AppController) startImageBytesIngest(data []byte, ext string, fromNotch bool) {
	if len(data) == 0 {
		a.reportIngestNotice(model.NoticeInfo, "剪贴板图片内容为空，未创建空白卡片", fromNotch)
		return
	}
	batch, job, err := a.beginImageBytesIngest(data, ext, fromNotch)
	if err != nil {
		a.reportIngestNotice(model.NoticeError, err.Error(), fromNotch)
		return
	}
	when(batch != nil && job != nil, func() { a.launchIngestBatch(batch, []*ingest.IngestJob{job}, fromNotch, false) })
}
func (a *AppController) ingestTextAndRefresh(raw string, fromNotch bool) {
	a.afterIngest(a.store.IngestTextOrURL(raw, fromNotch), fromNotch)
	a.syncNotchWindowBounds()
	a.invalidateAll()
	a.pumpAISummary()
}
func (a *AppController) exitNotchDropToExpandedIfNeeded(fromNotch bool) {
	when(fromNotch && a.view != nil && a.view.NotchState.Kind == NotchDropTarget, func() { a.view.NotchState = NotchPresentationState{Kind: NotchExpanded}; a.syncNotchWindowBounds() })
}
func (a *AppController) launchIngestBatch(batch *ingest.IngestBatch, jobs []*ingest.IngestJob, fromNotch, windowDrop bool) {
	when(a.activeIngests == nil, func() { a.activeIngests = make(map[uint64]*activeIngestBatch) })
	wasEmpty := len(a.activeIngests) == 0
	a.quitConfirmed = false
	a.ingestSeq++
	entry := &activeIngestBatch{id: a.ingestSeq, batch: batch, fromNotch: fromNotch, remaining: max(len(jobs), batch.Total())}
	a.activeIngests[entry.id] = entry
	entry.windowDrop = windowDrop
	if windowDrop {
		a.emitVueEvent(vueWorkDropEvent, map[string]string{"begin": fmt.Sprint(entry.id)})
	}
	when(wasEmpty, func() { a.ingestBusyGen++; a.scheduleIngestBusyTimer(a.ingestBusyGen) })
	go a.runIngestBatchWorker(entry, jobs)
}
func (a *AppController) scheduleIngestBusyTimer(gen uint64) {
	callIf(a.ingestBusyTimerStop)
	a.ingestBusyTimerStop = nil
	fire := func() {
		a.dispatchIngestToMain(func() {
			when(a.ingestBusyGen == gen && len(a.activeIngests) > 0, func() { a.view.SetIngestBusy(true); a.invalidateAll() })
		})
	}
	if a.ingestTimerFn != nil {
		a.ingestBusyTimerStop = a.ingestTimerFn(ingestBusyIndicatorDelay, fire)
		return
	}
	t := time.AfterFunc(ingestBusyIndicatorDelay, fire)
	a.ingestBusyTimerStop = func() { t.Stop() }
}
func (a *AppController) resetIngestBusyUI() {
	a.ingestBusyGen++
	callIf(a.ingestBusyTimerStop)
	a.ingestBusyTimerStop = nil
	when(a.view != nil, func() { a.view.SetIngestBusy(false) })
}
func (a *AppController) cancelActiveIngests() {
	if len(a.activeIngests) == 0 && a.storeInFlightIngestCount() == 0 {
		a.resetIngestBusyUI()
		a.invalidateAll()
		return
	}
	when(a.view != nil, func() { a.view.MarkIngestCancelRequested() })
	a.cancelAllActiveAndStoreIngest()
	a.invalidateAll()
}
func (a *AppController) cancelAllActiveAndStoreIngest() {
	for _, entry := range a.activeIngests {
		when(entry != nil && entry.batch != nil, func() { entry.batch.Cancel() })
	}
	a.cancelAllStoreIngest()
}
func (a *AppController) decrementBatchRemaining(batchID uint64) {
	if entry, ok := a.activeIngests[batchID]; ok && entry.remaining > 0 {
		entry.remaining--
	}
}
func (a *AppController) runIngestBatchWorker(entry *activeIngestBatch, jobs []*ingest.IngestJob) {
	var (
		mu                  sync.Mutex
		firstItem           *model.AssetItem
		createdIDs          []string
		lastErr, cleanupErr string
		alreadyIndexed      int
	)
	recordErr := func(msg string) {
		if msg = strings.TrimSpace(msg); msg != "" {
			withLock(&mu, func() { lastErr = msg })
		}
	}
	recordCleanupErr := func(err error) {
		when(err != nil, func() {
			withLock(&mu, func() { cleanupErr = err.Error(); lastErr = pick(lastErr == "", cleanupErr, lastErr) })
		})
	}
	jobsCh := make(chan *ingest.IngestJob, len(jobs))
	for _, j := range jobs {
		jobsCh <- j
	}
	close(jobsCh)
	dec := func() { a.dispatchIngestToMain(func() { a.decrementBatchRemaining(entry.id) }) }
	drainRemaining := func() {
		for rem := range jobsCh {
			if rem == nil {
				entry.batch.RecordSkipped()
			} else {
				a.abandonIngestJob(rem)
				entry.batch.RecordAbandoned()
			}
			dec()
		}
	}
	var wg sync.WaitGroup
	for range max(1, min(2, len(jobs))) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobsCh {
				if job == nil {
					entry.batch.RecordSkipped()
					dec()
					continue
				}
				if entry.batch.Canceled() || a.quittingAtomic.Load() {
					a.abandonIngestJob(job)
					entry.batch.RecordAbandoned()
					dec()
					continue
				}
				prep, err := a.runIngestJob(job)
				if err != nil {
					if prep != nil {
						recordCleanupErr(a.discardPreparedIngest(prep))
					} else if errors.Is(err, libfs.ErrIngestCleanup) {
						recordCleanupErr(err)
					}
					entry.batch.RecordAbandoned()
					when(!errors.Is(err, libfs.ErrIngestCleanup) && !errors.Is(err, context.Canceled) && !entry.batch.Canceled(), func() { recordErr(err.Error()) })
					dec()
					continue
				}
				if prep == nil || prep.Skipped {
					when(prep != nil, func() { recordCleanupErr(a.discardPreparedIngest(prep)) })
					entry.batch.RecordSkipped()
					dec()
					continue
				}
				type commitResult struct {
					item    model.AssetItem
					outcome ingest.CommitOutcome
					err     error
				}
				done := make(chan commitResult, 1)
				var prepOwner atomic.Int32
				if !a.dispatchIngestToMain(func() {
					if !prepOwner.CompareAndSwap(0, 1) {
						return
					}
					if a.quittingAtomic.Load() {
						a.decrementBatchRemaining(entry.id)
						done <- commitResult{outcome: ingest.CommitRejected, err: context.Canceled}
						return
					}
					item, outcome, commitErr := a.commitIngest(entry.batch.Ctx(), prep)
					a.decrementBatchRemaining(entry.id)
					when(commitErr == nil && outcome == ingest.CommitInserted, func() {
						a.afterIngest(&item, entry.fromNotch)
						a.syncNotchWindowBounds()
						a.invalidateAll()
						a.pumpOCR()
						a.pumpThumb()
						a.pumpAISummary()
					})
					done <- commitResult{item: item, outcome: outcome, err: commitErr}
				}) {
					recordCleanupErr(a.discardPreparedIngest(prep))
					entry.batch.RecordAbandoned()
					dec()
					continue
				}
				var res commitResult
				exitingAfterDone := false
				select {
				case res = <-done:
				case <-a.quitDone():
					if prepOwner.CompareAndSwap(0, 2) {
						recordCleanupErr(a.discardPreparedIngest(prep))
						entry.batch.RecordAbandoned()
						dec()
						drainRemaining()
						return
					}
					res, exitingAfterDone = <-done, true
				}
				switch {
				case res.err == nil && res.outcome == ingest.CommitInserted:
					entry.batch.RecordSubmitted()
					withLock(&mu, func() {
						when(firstItem == nil, func() { cp := res.item; firstItem = &cp })
						createdIDs = append(createdIDs, res.item.ID)
					})
				case res.err == nil && res.outcome == ingest.CommitAlreadyIndexed:
					withLock(&mu, func() { alreadyIndexed++ })
					entry.batch.RecordSkipped()
				default:
					recordCleanupErr(a.discardPreparedIngest(prep))
					entry.batch.RecordAbandoned()
					when(res.err != nil && !errors.Is(res.err, context.Canceled), func() { recordErr(res.err.Error()) })
				}
				if exitingAfterDone {
					drainRemaining()
					return
				}
			}
		}()
	}
	wg.Wait()
	sub, skip, aband := entry.batch.Counts()
	canceled := entry.batch.Canceled()
	a.dispatchIngestToMain(func() {
		var submittedIDs []string
		withLock(&mu, func() { submittedIDs = append([]string(nil), createdIDs...) })
		a.finishIngestBatchOnMain(entry, firstItem, submittedIDs, sub, skip, aband, alreadyIndexed, canceled, lastErr, cleanupErr)
	})
}
func (a *AppController) finishIngestBatchOnMain(entry *activeIngestBatch, firstItem *model.AssetItem, submittedIDs []string, submitted, skipped, abandoned, alreadyIndexed int, canceled bool, lastErr, cleanupErr string) {
	delete(a.activeIngests, entry.id)
	when(len(a.activeIngests) == 0, a.resetIngestBusyUI)
	msg := formatIngestBatchSummary(firstItem, submitted, skipped, abandoned, alreadyIndexed, canceled, lastErr)
	when(cleanupErr != "", func() { msg = pick(msg != "", msg+"；"+cleanupErr, cleanupErr) })
	if kind := pick(cleanupErr != "", model.NoticeError, model.NoticeInfo); entry.fromNotch {
		if submitted > 0 && skipped == 0 && abandoned == 0 && cleanupErr == "" {
			a.view.ApplyNotice(model.Notice{Channel: model.NoticeChannelNotch, Kind: model.NoticeClear})
		} else if msg != "" {
			a.view.ApplyNotice(model.Notice{Channel: model.NoticeChannelNotch, Kind: kind, Text: msg})
			when(abandoned > 0 || cleanupErr != "", func() {
				a.view.ApplyNotice(model.Notice{Channel: model.NoticeChannelMain, Kind: kind, Text: msg})
				a.notifyVueNotice(msg)
			})
		}
	} else if msg != "" {
		a.view.ApplyNotice(model.Notice{Channel: model.NoticeChannelMain, Kind: kind, Text: msg})
		a.notifyVueNotice(msg)
	}
	if entry.windowDrop {
		a.emitVueEvent(vueWorkDropEvent, map[string]string{"end": fmt.Sprint(entry.id), "ids": strings.Join(submittedIDs, ","), "message": msg})
	}
	a.notifyDuplicatesFound(submittedIDs)
	a.syncNotchWindowBounds()
	a.notifyVueStateChanged("ingest")
	a.invalidateAll()
}

// notifyDuplicatesFound 在整批提交完成后才提醒：发现与库内文件字节完全相同的条目时，
// 发一条带动作的居中细条事件打开去重中心，不打断也不回滚批量收容。
func (a *AppController) notifyDuplicatesFound(submittedIDs []string) {
	when(a.store != nil && len(submittedIDs) > 0, func() {
		if count := a.store.CountIngestDuplicates(submittedIDs); count > 0 {
			a.emitVueEvent(vueDuplicatesFoundEvent, map[string]string{"count": fmt.Sprintf("%d", count)})
		}
	})
}
func formatIngestBatchSummary(firstItem *model.AssetItem, submitted, skipped, abandoned, alreadyIndexed int, canceled bool, lastErr string) string {
	switch {
	case submitted > 0 && abandoned > 0:
		return fmt.Sprintf("已收容 %d 项，已放弃 %d 项", submitted, abandoned)
	case submitted == 0 && abandoned > 0:
		return pick(canceled, fmt.Sprintf("已取消收容，已放弃 %d 项", abandoned), pick(lastErr != "", lastErr, fmt.Sprintf("收容未完成，已放弃 %d 项", abandoned)))
	case submitted == 0 && skipped > 0:
		return pick(alreadyIndexed > 0 && alreadyIndexed == skipped, "所选文件已在当前资产库中", "未发现有效文件（已跳过文件夹、失效路径或 0 字节空文件），未创建空卡片")
	case submitted > 0 && skipped > 0:
		return fmt.Sprintf("已收容 %d 项，自动跳过 %d 个无效项", submitted, skipped)
	case submitted == 1 && firstItem != nil:
		return "已收容：" + firstItem.Title
	case submitted > 1:
		return fmt.Sprintf("已批量收容 %d 项素材", submitted)
	default:
		return ""
	}
}
func (a *AppController) reportIngestNotice(kind model.NoticeKind, msg string, fromNotch bool) {
	if msg = strings.TrimSpace(msg); msg == "" {
		return
	}
	ch := pick(fromNotch, model.NoticeChannelNotch, model.NoticeChannelMain)
	when(a.view != nil, func() { a.view.ApplyNotice(model.Notice{Channel: ch, Kind: kind, Text: msg}) })
	when(ch == model.NoticeChannelMain, func() { a.notifyVueNotice(msg) })
	a.syncNotchWindowBounds()
	a.invalidateAll()
}
func (a *AppController) finalizeQuit(waitCleanup bool) {
	if a.quitting {
		return
	}
	a.markQuitting()
	a.cancelAllActiveAndStoreIngest()
	a.stopClotheslineTracker()
	a.cleanupLinePreview()
	a.cleanupCaptureFlight()
	a.cleanupTray()
	a.cleanupPluginSlot()
	a.cleanupMiniPopovers()
	a.unregisterAllGlobalHotkeys()
	a.cleanupLineDragTemp()
	a.restoreCaptureOnQuit()
	a.flushPreferences()
	a.stopBridgeServer()
	when(waitCleanup, func() { a.waitStoreIngestCleanup(quitIngestCleanupTimeout) })
	a.stopAllFileWatchers()
	a.closeOCRPool()
	a.closeStore()
}
func (a *AppController) handleBeforeQuit(e *mygo.QuitEvent) {
	if e != nil && e.SessionEnding {
		a.finalizeQuit(false)
		return
	}
	if inFlight := a.inFlightIngestCount(); inFlight > 0 && !a.quitConfirmed {
		when(e != nil, func() { e.PreventDefault() })
		if a.quitPromptOpen {
			return
		}
		a.quitPromptOpen = true
		go func(count int) {
			confirmed := a.promptQuitWithInFlight(count)
			a.dispatchIngestToMain(func() {
				a.quitPromptOpen = false
				when(confirmed, func() { a.quitConfirmed = true; a.triggerAppQuit() })
			})
		}(inFlight)
		return
	}
	a.quitConfirmed = false
	a.finalizeQuit(true)
}
func (a *AppController) promptQuitWithInFlight(inFlight int) bool {
	if a.confirmQuitFn != nil {
		return a.confirmQuitFn(inFlight)
	}
	res, err := mygo.Dialog.Message(mygo.MessageOptions{Parent: a.vueWin, Type: mygo.MessageWarning, Title: "仍有素材正在收容", Message: fmt.Sprintf("还有 %d 项在收容，仍要退出吗？", inFlight), Detail: "立即退出会取消尚未完成的收容并清理临时文件。", Buttons: []string{"继续收容", "退出"}, DefaultButton: 0, CancelButton: 0, DestructiveButtons: []int{1}})
	return err == nil && res.Button == 1
}
func (a *AppController) triggerAppQuit() { pick(a.appQuitFn != nil, a.appQuitFn, mygo.App.Quit)() }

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
	fromRect, hasFrom := pick(a.captureRectFn != nil, a.captureRectFn, capture.ScreenCaptureGlobalRect)(absPath)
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
		items, regErr := pick(register != nil, register, a.store.RegisterMountFiles)(mount.UID, []string{relSlash}, nil)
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
	when(lockPath == "", func() { lockPath, _ = capture.DefaultLockPath() })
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
