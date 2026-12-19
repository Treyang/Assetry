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
	a.quitMu.Lock()
	defer a.quitMu.Unlock()
	if a.quitCh == nil {
		a.quitCh = make(chan struct{})
	}
	return a.quitCh
}

func (a *AppController) markQuitting() {
	a.quitting = true
	a.quittingAtomic.Store(true)
	a.quitMu.Lock()
	if a.quitCh == nil {
		a.quitCh = make(chan struct{})
	}
	if !a.quitChClosed {
		close(a.quitCh)
		a.quitChClosed = true
	}
	a.quitMu.Unlock()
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
		return true
	}
	mygo.RunOnMain(fn)
	return true
}

func (a *AppController) inFlightIngestCount() int {
	uiCount := 0
	for _, entry := range a.activeIngests {
		if entry != nil {
			uiCount += max(1, entry.remaining)
		}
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
	if a.ingestRunJobFn != nil {
		return a.ingestRunJobFn(job)
	}
	return ingest.RunIngestJob(job)
}

func (a *AppController) discardPreparedIngest(prep *ingest.PreparedIngest) error {
	if prep == nil {
		return nil
	}
	if a.ingestDiscardFn != nil {
		return a.ingestDiscardFn(prep)
	}
	return ingest.DiscardPreparedIngest(prep)
}

func (a *AppController) abandonIngestJob(job *ingest.IngestJob) {
	if job == nil {
		return
	}
	if a.ingestAbandonFn != nil {
		a.ingestAbandonFn(job)
		return
	}
	ingest.AbandonIngestJob(job)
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
	if batch != nil && len(jobs) > 0 {
		a.launchIngestBatch(batch, jobs, fromNotch)
	}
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
	if batch != nil && job != nil {
		a.launchIngestBatch(batch, []*ingest.IngestJob{job}, fromNotch)
	}
}

func (a *AppController) ingestTextAndRefresh(raw string, fromNotch bool) {
	a.afterIngest(a.store.IngestTextOrURL(raw, fromNotch), fromNotch)
	a.syncNotchWindowBounds()
	a.invalidateAll()
	a.pumpAISummary()
}

func (a *AppController) exitNotchDropToExpandedIfNeeded(fromNotch bool) {
	if fromNotch && a.view != nil && a.view.NotchState.Kind == NotchDropTarget {
		a.view.NotchState = NotchPresentationState{Kind: NotchExpanded}
		a.syncNotchWindowBounds()
	}
}

func (a *AppController) launchIngestBatch(batch *ingest.IngestBatch, jobs []*ingest.IngestJob, fromNotch bool) {
	if a.activeIngests == nil {
		a.activeIngests = make(map[uint64]*activeIngestBatch)
	}
	wasEmpty := len(a.activeIngests) == 0
	a.quitConfirmed = false
	a.ingestSeq++
	entry := &activeIngestBatch{id: a.ingestSeq, batch: batch, fromNotch: fromNotch, remaining: max(len(jobs), batch.Total())}
	a.activeIngests[entry.id] = entry
	if wasEmpty {
		a.ingestBusyGen++
		a.scheduleIngestBusyTimer(a.ingestBusyGen)
	}
	go a.runIngestBatchWorker(entry, jobs)
}

func (a *AppController) scheduleIngestBusyTimer(gen uint64) {
	if a.ingestBusyTimerStop != nil {
		a.ingestBusyTimerStop()
		a.ingestBusyTimerStop = nil
	}
	fire := func() {
		a.dispatchIngestToMain(func() {
			if a.ingestBusyGen == gen && len(a.activeIngests) > 0 {
				a.view.SetIngestBusy(true)
				a.invalidateAll()
			}
		})
	}
	if a.ingestTimerFn != nil {
		a.ingestBusyTimerStop = a.ingestTimerFn(ingestBusyIndicatorDelay, fire)
		return
	}
	timer := time.AfterFunc(ingestBusyIndicatorDelay, fire)
	a.ingestBusyTimerStop = func() { timer.Stop() }
}

func (a *AppController) resetIngestBusyUI() {
	a.ingestBusyGen++
	if a.ingestBusyTimerStop != nil {
		a.ingestBusyTimerStop()
		a.ingestBusyTimerStop = nil
	}
	if a.view != nil {
		a.view.SetIngestBusy(false)
	}
}

func (a *AppController) cancelActiveIngests() {
	if len(a.activeIngests) == 0 && a.storeInFlightIngestCount() == 0 {
		a.resetIngestBusyUI()
		a.invalidateAll()
		return
	}
	if a.view != nil {
		a.view.MarkIngestCancelRequested()
	}
	a.cancelAllActiveAndStoreIngest()
	a.invalidateAll()
}

func (a *AppController) cancelAllActiveAndStoreIngest() {
	for _, entry := range a.activeIngests {
		if entry != nil && entry.batch != nil {
			entry.batch.Cancel()
		}
	}
	a.cancelAllStoreIngest()
}

func (a *AppController) decrementBatchRemaining(batchID uint64) {
	if entry, ok := a.activeIngests[batchID]; ok && entry.remaining > 0 {
		entry.remaining--
	}
}

func (a *AppController) runIngestBatchWorker(entry *activeIngestBatch, jobs []*ingest.IngestJob) {
	var mu sync.Mutex
	var firstItem *model.AssetItem
	var lastErr, cleanupErr string
	var alreadyIndexed int
	recordErr := func(msg string) {
		if msg = strings.TrimSpace(msg); msg != "" {
			mu.Lock()
			lastErr = msg
			mu.Unlock()
		}
	}
	recordCleanupErr := func(err error) {
		if err != nil {
			mu.Lock()
			cleanupErr = err.Error()
			if lastErr == "" {
				lastErr = cleanupErr
			}
			mu.Unlock()
		}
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
					if !errors.Is(err, libfs.ErrIngestCleanup) && !errors.Is(err, context.Canceled) && !entry.batch.Canceled() {
						recordErr(err.Error())
					}
					dec()
					continue
				}
				if prep == nil || prep.Skipped {
					if prep != nil {
						recordCleanupErr(a.discardPreparedIngest(prep))
					}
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
					if commitErr == nil && outcome == ingest.CommitInserted {
						a.afterIngest(&item, entry.fromNotch)
						a.syncNotchWindowBounds()
						a.invalidateAll()
						a.pumpOCR()
						a.pumpThumb()
						a.pumpAISummary()
					}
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
					res = <-done
					exitingAfterDone = true
				}
				switch {
				case res.err == nil && res.outcome == ingest.CommitInserted:
					entry.batch.RecordSubmitted()
					mu.Lock()
					if firstItem == nil {
						cp := res.item
						firstItem = &cp
					}
					mu.Unlock()
				case res.err == nil && res.outcome == ingest.CommitAlreadyIndexed:
					mu.Lock()
					alreadyIndexed++
					mu.Unlock()
					entry.batch.RecordSkipped()
				default:
					recordCleanupErr(a.discardPreparedIngest(prep))
					entry.batch.RecordAbandoned()
					if res.err != nil && !errors.Is(res.err, context.Canceled) {
						recordErr(res.err.Error())
					}
				}
				if exitingAfterDone {
					drainRemaining()
					return
				}
			}
		}()
	}
	wg.Wait()
	submitted, skipped, abandoned := entry.batch.Counts()
	canceled := entry.batch.Canceled()
	a.dispatchIngestToMain(func() {
		a.finishIngestBatchOnMain(entry, firstItem, submitted, skipped, abandoned, alreadyIndexed, canceled, lastErr, cleanupErr)
	})
}

func (a *AppController) finishIngestBatchOnMain(
	entry *activeIngestBatch, firstItem *model.AssetItem,
	submitted, skipped, abandoned, alreadyIndexed int, canceled bool, lastErr, cleanupErr string,
) {
	delete(a.activeIngests, entry.id)
	if len(a.activeIngests) == 0 {
		a.resetIngestBusyUI()
	}
	msg := formatIngestBatchSummary(firstItem, submitted, skipped, abandoned, alreadyIndexed, canceled, lastErr)
	if cleanupErr != "" {
		if msg != "" {
			msg += "；" + cleanupErr
		} else {
			msg = cleanupErr
		}
	}
	kind := model.NoticeInfo
	if cleanupErr != "" {
		kind = model.NoticeError
	}
	if entry.fromNotch {
		if submitted > 0 && skipped == 0 && abandoned == 0 && cleanupErr == "" {
			a.view.ApplyNotice(model.Notice{Channel: model.NoticeChannelNotch, Kind: model.NoticeClear})
		} else if msg != "" {
			a.view.ApplyNotice(model.Notice{Channel: model.NoticeChannelNotch, Kind: kind, Text: msg})
			if abandoned > 0 || cleanupErr != "" {
				a.view.ApplyNotice(model.Notice{Channel: model.NoticeChannelMain, Kind: kind, Text: msg})
				a.notifyVueNotice(msg)
			}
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
		if canceled {
			return fmt.Sprintf("已取消收容，已放弃 %d 项", abandoned)
		}
		if lastErr != "" {
			return lastErr
		}
		return fmt.Sprintf("收容未完成，已放弃 %d 项", abandoned)
	case submitted == 0 && skipped > 0:
		if alreadyIndexed > 0 && alreadyIndexed == skipped {
			return "所选文件已在当前资产库中"
		}
		return "未发现有效文件（已跳过文件夹、失效路径或 0 字节空文件），未创建空卡片"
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
	ch := model.NoticeChannelMain
	if fromNotch {
		ch = model.NoticeChannelNotch
	}
	if a.view != nil {
		a.view.ApplyNotice(model.Notice{Channel: ch, Kind: kind, Text: msg})
	}
	if ch == model.NoticeChannelMain {
		a.notifyVueNotice(msg)
	}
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
	// 017 M4：正常退出前比较后还原系统截屏位置（用户中途改过的值保留不覆写）。
	a.restoreCaptureOnQuit()
	a.flushPreferences()
	a.stopBridgeServer()
	if waitCleanup {
		a.waitStoreIngestCleanup(quitIngestCleanupTimeout)
	}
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
		if e != nil {
			e.PreventDefault()
		}
		if a.quitPromptOpen {
			return
		}
		a.quitPromptOpen = true
		go func(count int) {
			confirmed := a.promptQuitWithInFlight(count)
			a.dispatchIngestToMain(func() {
				a.quitPromptOpen = false
				if confirmed {
					a.quitConfirmed = true
					a.triggerAppQuit()
				}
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
	res, err := mygo.Dialog.Message(mygo.MessageOptions{
		Parent: a.vueWin, Type: mygo.MessageWarning, Title: "仍有素材正在收容",
		Message: fmt.Sprintf("还有 %d 项在收容，仍要退出吗？", inFlight),
		Detail:  "立即退出会取消尚未完成的收容并清理临时文件。",
		Buttons: []string{"继续收容", "退出"}, DefaultButton: 0, CancelButton: 0, DestructiveButtons: []int{1},
	})
	return err == nil && res.Button == 1
}

func (a *AppController) triggerAppQuit() {
	if a.appQuitFn != nil {
		a.appQuitFn()
		return
	}
	mygo.App.Quit()
}
