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
	// ingestBusyIndicatorDelay 是展示「收纳中...」提示条与刘海状态的延迟阈值（spec 013 第 1.1/1.5 节）。
	ingestBusyIndicatorDelay = 300 * time.Millisecond
	// quitIngestCleanupTimeout 是确认退出时等待未卡死后台清理的上限（spec 013 第 1.5 节）。
	quitIngestCleanupTimeout = time.Second
)

// activeIngestBatch 记录主线程上正在进行的本地异步收容批次。
type activeIngestBatch struct {
	id        uint64
	batch     *ingest.IngestBatch
	fromNotch bool
	remaining int
}

// quitDone 返回在确认放行退出时关闭的只读信号通道，供后台协程在应用退出时快速解除等待。
func (a *AppController) quitDone() <-chan struct{} {
	a.quitMu.Lock()
	defer a.quitMu.Unlock()
	if a.quitCh == nil {
		a.quitCh = make(chan struct{})
	}
	return a.quitCh
}

// markQuitting 标记应用已进入不可逆退出流程（线程安全、可重复调用）。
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

// dispatchIngestToMain 把异步收容相关回调投递回主线程执行；应用已进入退出态且无测试注入时返回 false。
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
	win := a.mainWin
	if win == nil {
		win = a.notchWin
	}
	if win != nil {
		win.Update(fn)
		return true
	}
	fn()
	return true
}

// inFlightIngestCount 返回当前在途收容总数（取 UI 活跃批次剩余数与 store 在途任务数的较大值）。
func (a *AppController) inFlightIngestCount() int {
	uiCount := 0
	for _, entry := range a.activeIngests {
		if entry == nil {
			continue
		}
		if entry.remaining > 0 {
			uiCount += entry.remaining
		} else {
			uiCount++
		}
	}
	storeCount := a.storeInFlightIngestCount()
	if storeCount > uiCount {
		return storeCount
	}
	return uiCount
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
		return
	}
	if a.store != nil {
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
		return
	}
	if a.store != nil {
		a.store.Close()
	}
}

func (a *AppController) beginFileIngest(paths []string, fromNotch bool) (*ingest.IngestBatch, []*ingest.IngestJob, error) {
	if a.ingestBeginFilesFn != nil {
		return a.ingestBeginFilesFn(paths, fromNotch)
	}
	if a.store == nil {
		return nil, nil, errors.New("资产库尚未初始化")
	}
	if a.store.IsHubMode() {
		if fromNotch {
			a.ensurePrefs()
			if m, ok := a.store.ResolveWritableDropMount(a.prefs.Notch.DefaultDropMountUID); ok {
				return a.store.BeginMountFileIngest(m.UID, paths, fromNotch)
			}
		} else if a.view != nil && a.view.SidebarFilter.Kind == model.FilterByMount && a.view.SidebarFilter.MountUID != "" {
			if m, ok := a.store.MountByUID(a.view.SidebarFilter.MountUID); ok && m.State == model.MountStateOnline && m.Capability.CanWrite() {
				return a.store.BeginMountFileIngest(m.UID, paths, fromNotch)
			}
		}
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
	if a.store.IsHubMode() {
		if fromNotch {
			a.ensurePrefs()
			if m, ok := a.store.ResolveWritableDropMount(a.prefs.Notch.DefaultDropMountUID); ok {
				return a.store.BeginMountImageBytesIngest(m.UID, data, ext, fromNotch)
			}
		} else if a.view != nil && a.view.SidebarFilter.Kind == model.FilterByMount && a.view.SidebarFilter.MountUID != "" {
			if m, ok := a.store.MountByUID(a.view.SidebarFilter.MountUID); ok && m.State == model.MountStateOnline && m.Capability.CanWrite() {
				return a.store.BeginMountImageBytesIngest(m.UID, data, ext, fromNotch)
			}
		}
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

// ingestFilesFromDialog 处理系统打开面板选中的文件列表（阶段 0 主线程取票，阶段 1 后台写盘）。
func (a *AppController) ingestFilesFromDialog(paths []string, fromNotch bool) {
	a.startFileIngest(paths, fromNotch)
}

// startFileIngest 启动一批本地文件的异步收容。
func (a *AppController) startFileIngest(paths []string, fromNotch bool) {
	if len(paths) == 0 {
		return
	}
	batch, jobs, err := a.beginFileIngest(paths, fromNotch)
	if err != nil {
		a.reportIngestStartError(err, fromNotch)
		return
	}
	if batch == nil || len(jobs) == 0 {
		return
	}
	a.launchIngestBatch(batch, jobs, fromNotch)
}

// startImageBytesIngest 启动剪贴板/拖放图片字节的异步收容。
func (a *AppController) startImageBytesIngest(data []byte, ext string, fromNotch bool) {
	if len(data) == 0 {
		a.reportIngestNotice("剪贴板图片内容为空，未创建空白卡片", fromNotch)
		return
	}
	batch, job, err := a.beginImageBytesIngest(data, ext, fromNotch)
	if err != nil {
		a.reportIngestStartError(err, fromNotch)
		return
	}
	if batch == nil || job == nil {
		return
	}
	a.launchIngestBatch(batch, []*ingest.IngestJob{job}, fromNotch)
}

// ingestTextAndRefresh 同步收容纯文本或链接（只写 SQLite 不碰盘），并刷新界面与 AI 摘要队列。
func (a *AppController) ingestTextAndRefresh(raw string, fromNotch bool) {
	a.afterIngest(a.store.IngestTextOrURL(raw, fromNotch), fromNotch)
	a.syncNotchWindowBounds()
	a.invalidateAll()
	a.pumpAISummary()
}

// exitNotchDropToExpandedIfNeeded 在顶部刘海松手触发异步收容后立即离开虚线拖入态，
// 避免慢盘写盘期间刘海一直停在「松开即可保存」界面。
func (a *AppController) exitNotchDropToExpandedIfNeeded(fromNotch bool) {
	if !fromNotch || a.view == nil || a.view.NotchState.Kind != NotchDropTarget {
		return
	}
	a.view.NotchState = NotchPresentationState{Kind: NotchExpanded}
	a.syncNotchWindowBounds()
}

// launchIngestBatch 登记活跃收容批次、按需启动 300ms 延迟提示计时器，并派发后台执行协程。
func (a *AppController) launchIngestBatch(batch *ingest.IngestBatch, jobs []*ingest.IngestJob, fromNotch bool) {
	if a.activeIngests == nil {
		a.activeIngests = make(map[uint64]*activeIngestBatch)
	}
	wasEmpty := len(a.activeIngests) == 0
	// 新收容批次开始即失效过往一次性退出确认，保证下一次 Cmd+Q 必重新二次确认。
	a.quitConfirmed = false
	a.ingestSeq++
	remaining := len(jobs)
	if remaining < batch.Total() {
		remaining = batch.Total()
	}
	entry := &activeIngestBatch{
		id:        a.ingestSeq,
		batch:     batch,
		fromNotch: fromNotch,
		remaining: remaining,
	}
	a.activeIngests[entry.id] = entry
	if wasEmpty {
		a.ingestBusyGen++
		a.scheduleIngestBusyTimer(a.ingestBusyGen)
	}
	go a.runIngestBatchWorker(entry, jobs)
}

// scheduleIngestBusyTimer 启动 300ms 延迟提示：若到期时仍有活跃收容未完成，则进入「收纳中...」状态。
func (a *AppController) scheduleIngestBusyTimer(gen uint64) {
	if a.ingestBusyTimerStop != nil {
		a.ingestBusyTimerStop()
		a.ingestBusyTimerStop = nil
	}
	fire := func() {
		a.dispatchIngestToMain(func() {
			if a.ingestBusyGen != gen || len(a.activeIngests) == 0 {
				return
			}
			a.view.SetIngestBusy(true)
			a.invalidateAll()
		})
	}
	if a.ingestTimerFn != nil {
		a.ingestBusyTimerStop = a.ingestTimerFn(ingestBusyIndicatorDelay, fire)
		return
	}
	timer := time.AfterFunc(ingestBusyIndicatorDelay, fire)
	a.ingestBusyTimerStop = func() { timer.Stop() }
}

// resetIngestBusyUI 停止 300ms 计时器并关闭「收纳中...」提示状态（仅在主线程调用）。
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

// cancelActiveIngests 由主窗提示条或刘海「取消」按钮触发，一键取消当前全部在途收容。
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

// cancelAllActiveAndStoreIngest 取消 UI 登记的全部批次并通知 store 取消全部在途任务。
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

// runIngestBatchWorker 在后台最多 2 个并发协程中领取阶段 1 写盘任务，并逐条回主线程执行阶段 2 提交。
// 并发数与核心写盘闸门一致，避免多文件批量收容时一个慢/卡死任务堵死同批后续文件。
func (a *AppController) runIngestBatchWorker(entry *activeIngestBatch, jobs []*ingest.IngestJob) {
	var (
		mu             sync.Mutex
		firstItem      *model.AssetItem
		lastErr        string
		cleanupErr     string
		alreadyIndexed int
	)
	recordErr := func(msg string) {
		msg = strings.TrimSpace(msg)
		if msg == "" {
			return
		}
		mu.Lock()
		lastErr = msg
		mu.Unlock()
	}
	recordCleanupErr := func(err error) {
		if err == nil {
			return
		}
		mu.Lock()
		cleanupErr = err.Error()
		if lastErr == "" {
			lastErr = err.Error()
		}
		mu.Unlock()
	}

	jobsCh := make(chan *ingest.IngestJob, len(jobs))
	for _, job := range jobs {
		jobsCh <- job
	}
	close(jobsCh)

	workers := 2
	if len(jobs) < workers {
		workers = len(jobs)
	}
	if workers < 1 {
		workers = 1
	}

	drainRemaining := func() {
		for rem := range jobsCh {
			if rem == nil {
				entry.batch.RecordSkipped()
			} else {
				a.abandonIngestJob(rem)
				entry.batch.RecordAbandoned()
			}
			a.dispatchIngestToMain(func() { a.decrementBatchRemaining(entry.id) })
		}
	}

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobsCh {
				if job == nil {
					entry.batch.RecordSkipped()
					a.dispatchIngestToMain(func() { a.decrementBatchRemaining(entry.id) })
					continue
				}
				if entry.batch.Canceled() || a.quittingAtomic.Load() {
					a.abandonIngestJob(job)
					entry.batch.RecordAbandoned()
					a.dispatchIngestToMain(func() { a.decrementBatchRemaining(entry.id) })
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
					a.dispatchIngestToMain(func() { a.decrementBatchRemaining(entry.id) })
					continue
				}
				if prep == nil || prep.Skipped {
					if prep != nil {
						recordCleanupErr(a.discardPreparedIngest(prep))
					}
					entry.batch.RecordSkipped()
					a.dispatchIngestToMain(func() { a.decrementBatchRemaining(entry.id) })
					continue
				}

				type commitResult struct {
					item    model.AssetItem
					outcome ingest.CommitOutcome
					err     error
				}
				done := make(chan commitResult, 1)
				// prepOwner 用 CAS 保证「主线程提交」与「退出信号接管」对 prep 清理的互斥所有权，绝不重复清理。
				var prepOwner atomic.Int32
				dispatched := a.dispatchIngestToMain(func() {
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
				})
				if !dispatched {
					recordCleanupErr(a.discardPreparedIngest(prep))
					entry.batch.RecordAbandoned()
					a.dispatchIngestToMain(func() { a.decrementBatchRemaining(entry.id) })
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
						a.dispatchIngestToMain(func() { a.decrementBatchRemaining(entry.id) })
						drainRemaining()
						return
					}
					// 主线程闭包已开始提交：等待单次短提交完成并走统一收敛，避免提前丢弃结果或重复清理。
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
					// in_place 原地文件已在库中：绝不删除用户原文件。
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

// finishIngestBatchOnMain 在主线程收尾批次：移除活跃记录、无在途批次时关闭「收纳中...」并汇报结果。
func (a *AppController) finishIngestBatchOnMain(
	entry *activeIngestBatch,
	firstItem *model.AssetItem,
	submitted, skipped, abandoned, alreadyIndexed int,
	canceled bool,
	lastErr string,
	cleanupErr string,
) {
	delete(a.activeIngests, entry.id)
	if len(a.activeIngests) == 0 {
		a.resetIngestBusyUI()
	}

	msg := formatIngestBatchSummary(firstItem, submitted, skipped, abandoned, alreadyIndexed, canceled, lastErr)
	if cleanupErr != "" {
		if msg != "" {
			msg = fmt.Sprintf("%s；%s", msg, cleanupErr)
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
			}
		}
	} else if msg != "" {
		a.view.ApplyNotice(model.Notice{Channel: model.NoticeChannelMain, Kind: kind, Text: msg})
	}
	a.syncNotchWindowBounds()
	a.notifyVueStateChanged("ingest")
	a.invalidateAll()
}

// formatIngestBatchSummary 按实际提交/跳过/放弃结果生成简洁的中文汇总文案。
func formatIngestBatchSummary(
	firstItem *model.AssetItem,
	submitted, skipped, abandoned, alreadyIndexed int,
	canceled bool,
	lastErr string,
) string {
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
		return fmt.Sprintf("已收容：%s", firstItem.Title)
	case submitted > 1:
		return fmt.Sprintf("已批量收容 %d 项素材", submitted)
	default:
		return ""
	}
}

func (a *AppController) reportIngestStartError(err error, fromNotch bool) {
	if err == nil {
		return
	}
	msg := strings.TrimSpace(err.Error())
	if msg == "" {
		return
	}
	ch := model.NoticeChannelMain
	if fromNotch {
		ch = model.NoticeChannelNotch
	}
	if a.view != nil {
		a.view.ApplyNotice(model.Notice{Channel: ch, Kind: model.NoticeError, Text: msg})
	}
	a.syncNotchWindowBounds()
	a.invalidateAll()
}

func (a *AppController) reportIngestNotice(msg string, fromNotch bool) {
	if msg == "" {
		return
	}
	ch := model.NoticeChannelMain
	if fromNotch {
		ch = model.NoticeChannelNotch
	}
	if a.view != nil {
		a.view.ApplyNotice(model.Notice{Channel: ch, Kind: model.NoticeInfo, Text: msg})
	}
	a.syncNotchWindowBounds()
	a.invalidateAll()
}

// handleBeforeQuit 统一处理应用退出拦截与二次确认（严守 mygo QuitEvent 语义与 spec 013 第 1.5 节顺序）。
func (a *AppController) handleBeforeQuit(e *mygo.QuitEvent) {
	// 1. 系统关机/注销（SessionEnding=true）：不可拦截，立刻同步清理并放行。
	if e != nil && e.SessionEnding {
		if a.quitting {
			return
		}
		a.markQuitting()
		a.stopWorkbenchFileWatch()
		a.stopActiveMountWatch()
		a.cancelAllActiveAndStoreIngest()
		a.flushPreferences()
		a.stopBridgeServer()
		a.stopLocalMCPIPCServer()
		a.closeStore()
		return
	}

	// 2. 仍有在途收容且尚未二次确认：阻止本次退出（绝不置 quitting=true，保证关窗仍按隐藏处理），
	// 在独立 goroutine 弹系统确认框，避免阻塞主线程事件循环；通过 quitPromptOpen 防止重入重复弹窗。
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
				if !confirmed {
					return
				}
				a.quitConfirmed = true
				a.triggerAppQuit()
			})
		}(inFlight)
		return
	}

	// 3. 确认放行退出（消费一次性 quitConfirmed 令牌，并幂等防止重复关库）。
	a.quitConfirmed = false
	if a.quitting {
		return
	}
	a.markQuitting()
	a.stopWorkbenchFileWatch()
	a.stopActiveMountWatch()
	a.cancelAllActiveAndStoreIngest()
	a.flushPreferences()
	a.stopBridgeServer()
	a.stopLocalMCPIPCServer()
	a.waitStoreIngestCleanup(quitIngestCleanupTimeout)
	a.closeStore()
}

func (a *AppController) promptQuitWithInFlight(inFlight int) bool {
	if a.confirmQuitFn != nil {
		return a.confirmQuitFn(inFlight)
	}
	res, err := mygo.Dialog.Message(mygo.MessageOptions{
		Parent:             a.mainWin,
		Type:               mygo.MessageWarning,
		Title:              "仍有素材正在收容",
		Message:            fmt.Sprintf("还有 %d 项在收容，仍要退出吗？", inFlight),
		Detail:             "立即退出会取消尚未完成的收容并清理临时文件。",
		Buttons:            []string{"继续收容", "退出"},
		DefaultButton:      0,
		CancelButton:       0,
		DestructiveButtons: []int{1},
	})
	if err != nil {
		return false
	}
	return res.Button == 1
}

func (a *AppController) triggerAppQuit() {
	if a.appQuitFn != nil {
		a.appQuitFn()
		return
	}
	mygo.App.Quit()
}
