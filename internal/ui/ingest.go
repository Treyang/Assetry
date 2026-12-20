package appui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"github.com/egoist/mygo"
)

const (
	ingestBusyIndicatorDelay = 300 * time.Millisecond
	quitIngestCleanupTimeout = time.Second
)

type activeIngestBatch struct {
	id        uint64
	batch     *ingest.IngestBatch
	fromNotch bool
	remaining int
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
	when(batch != nil && len(jobs) > 0, func() { a.launchIngestBatch(batch, jobs, fromNotch) })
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
	when(batch != nil && job != nil, func() { a.launchIngestBatch(batch, []*ingest.IngestJob{job}, fromNotch) })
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

func (a *AppController) launchIngestBatch(batch *ingest.IngestBatch, jobs []*ingest.IngestJob, fromNotch bool) {
	when(a.activeIngests == nil, func() { a.activeIngests = make(map[uint64]*activeIngestBatch) })
	wasEmpty := len(a.activeIngests) == 0
	a.quitConfirmed = false
	a.ingestSeq++
	entry := &activeIngestBatch{id: a.ingestSeq, batch: batch, fromNotch: fromNotch, remaining: max(len(jobs), batch.Total())}
	a.activeIngests[entry.id] = entry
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
					withLock(&mu, func() { when(firstItem == nil, func() { cp := res.item; firstItem = &cp }) })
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
		a.finishIngestBatchOnMain(entry, firstItem, sub, skip, aband, alreadyIndexed, canceled, lastErr, cleanupErr)
	})
}

func (a *AppController) finishIngestBatchOnMain(entry *activeIngestBatch, firstItem *model.AssetItem, submitted, skipped, abandoned, alreadyIndexed int, canceled bool, lastErr, cleanupErr string) {
	delete(a.activeIngests, entry.id)
	when(len(a.activeIngests) == 0, a.resetIngestBusyUI)
	msg := formatIngestBatchSummary(firstItem, submitted, skipped, abandoned, alreadyIndexed, canceled, lastErr)
	when(cleanupErr != "", func() { msg = pick(msg != "", msg+"；"+cleanupErr, cleanupErr) })
	kind := pick(cleanupErr != "", model.NoticeError, model.NoticeInfo)
	if entry.fromNotch {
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
	a.syncNotchWindowBounds()
	a.notifyVueStateChanged("ingest")
	a.invalidateAll()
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
