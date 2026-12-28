package appui

import (
	"assetry/internal/core"
	"assetry/internal/core/ai"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/ocrhelper"
	"assetry/internal/core/pace"
	"context"
	"errors"
	"github.com/egoist/mygo"
	"io"
	"log"
	"os"
	"strconv"
	"strings"
	"time"
)

const workerMaxConcurrency, embeddingMaxConcurrency = 2, 2

// queueNotifyCoalesceInterval 合并高频后台队列（thumb/ocr/visual/ai:summary）完成通知，避免 10k 素材逐条刷爆前端。
var queueNotifyCoalesceInterval = 600 * time.Millisecond

// aiInteractiveCooldown 交互式 AI 动作结束后延迟恢复后台 AI 摘要队列，避免刚总结完就抢占主线程与本地模型。
var aiInteractiveCooldown = 1500 * time.Millisecond
var queueNotifyEmitHook func(a *AppController, reason string, invalidateNotch bool)

type queueNotifySlot struct {
	lastEmit        time.Time
	pending         bool
	invalidateNotch bool
	timer           *time.Timer
}

func (a *AppController) scheduleQueueNotify(reason string, dispatch func(func()), invalidateNotch bool) {
	if a == nil || a.quitting {
		return
	}
	interval := queueNotifyCoalesceInterval
	if interval <= 0 {
		a.emitQueueNotify(reason, invalidateNotch)
		return
	}
	a.queueNotifyMu.Lock()
	when(a.queueNotifySlots == nil, func() { a.queueNotifySlots = make(map[string]*queueNotifySlot, 4) })
	slot, ok := a.queueNotifySlots[reason]
	if !ok {
		slot = &queueNotifySlot{}
		a.queueNotifySlots[reason] = slot
	}
	now := time.Now()
	elapsed := now.Sub(slot.lastEmit)
	if !slot.pending && (slot.lastEmit.IsZero() || elapsed >= interval) {
		slot.lastEmit = now
		a.queueNotifyMu.Unlock()
		a.emitQueueNotify(reason, invalidateNotch)
		return
	}
	slot.pending = true
	slot.invalidateNotch = slot.invalidateNotch || invalidateNotch
	if slot.timer == nil {
		delay := interval - elapsed
		when(delay < 10*time.Millisecond, func() { delay = interval })
		slot.timer = time.AfterFunc(delay, func() {
			a.runOnMainSafe(dispatch, func() { a.flushQueueNotify(reason) })
		})
	}
	a.queueNotifyMu.Unlock()
}
func (a *AppController) flushQueueNotify(reason string) {
	if a == nil {
		return
	}
	a.queueNotifyMu.Lock()
	slot := a.queueNotifySlots[reason]
	if slot == nil {
		a.queueNotifyMu.Unlock()
		return
	}
	if slot.timer != nil {
		slot.timer.Stop()
		slot.timer = nil
	}
	if !slot.pending || a.quitting {
		slot.pending, slot.invalidateNotch = false, false
		a.queueNotifyMu.Unlock()
		return
	}
	slot.pending = false
	doNotch := slot.invalidateNotch
	slot.invalidateNotch = false
	slot.lastEmit = time.Now()
	a.queueNotifyMu.Unlock()
	a.emitQueueNotify(reason, doNotch)
}
func (a *AppController) emitQueueNotify(reason string, invalidateNotch bool) {
	if queueNotifyEmitHook != nil {
		queueNotifyEmitHook(a, reason, invalidateNotch)
		return
	}
	a.notifyVueStateChanged(reason)
	when(invalidateNotch, func() { a.invalidateNotch() })
}

type ocrQueueBackend interface {
	NextOCRJob() (core.OCRJob, bool, error)
	CompleteOCR(core.OCRJob, ocrhelper.OCRHelperResult, error) error
	OCRContext() (context.Context, context.CancelFunc)
	ResetInterruptedOCR() error
}
type thumbQueueBackend interface {
	NextThumbJob() (core.ThumbJob, bool, error)
	CompleteThumb(core.ThumbJob, ocrhelper.OCRHelperResult, error) error
	ThumbContext() (context.Context, context.CancelFunc)
	RunThumbJob(context.Context, core.ThumbJob) (ocrhelper.OCRHelperResult, error)
	ResetInterruptedThumb() error
	RepairMissingThumbs() (int, error)
}
type aiSummaryQueueBackend interface {
	NextAISummaryJob() (core.AISummaryJob, bool, error)
	RunAISummaryJob(context.Context, core.AISummaryJob) (string, error)
	CompleteAISummary(core.AISummaryJob, string, error) error
	AISummaryContext() (context.Context, context.CancelFunc)
	ResetInterruptedAISummary() error
}
type aiSummaryFullQueueBackend interface {
	RunAISummaryJobFull(context.Context, core.AISummaryJob) (ai.AISummaryOutput, error)
	CompleteAISummaryOutput(core.AISummaryJob, ai.AISummaryOutput, error) error
}
type embeddingQueueBackend interface {
	NextEmbeddingJob() (core.EmbeddingJob, bool, error)
	RunEmbeddingJob(context.Context, core.EmbeddingJob) ([]float32, string, error)
	CompleteEmbedding(core.EmbeddingJob, []float32, string, error) error
	EmbeddingContext() (context.Context, context.CancelFunc)
}
type ocrClientProvider interface{ OCRClient() ocrhelper.OCRClient }
type defaultOCRClient struct{}
type embeddingRunOutput struct {
	vec            []float32
	actualModelKey string
}
type asyncQueueSpec[J, R any] struct {
	limit     int
	running   *int
	dispatch  func(func())
	next      func() (J, bool, error)
	onNextErr func(error)
	onEmpty   func()
	onClaimed func()
	newCtx    func() (context.Context, context.CancelFunc)
	run       func(context.Context, J) (R, error)
	complete  func(J, R, error)
	singleRun bool
}

func (defaultOCRClient) Run(ctx context.Context, req ocrhelper.OCRRequest) (ocrhelper.OCRHelperResult, error) {
	binPath, err := ocrhelper.ResolveOCRHelperPath()
	if err != nil {
		return ocrhelper.OCRHelperResult{}, err
	}
	return ocrhelper.SwiftOCRHelperClient{BinaryPath: binPath}.Run(ctx, req)
}
func pumpAsyncQueue[J, R any](a *AppController, s asyncQueueSpec[J, R]) {
	for *s.running < s.limit {
		job, ok, err := s.next()
		if err != nil {
			when(s.onNextErr != nil, func() { s.onNextErr(err) })
			return
		}
		if !ok {
			callIf(s.onEmpty)
			return
		}
		callIf(s.onClaimed)
		ctx, cancel := context.Background(), context.CancelFunc(func() {})
		when(s.newCtx != nil, func() { ctx, cancel = s.newCtx() })
		*s.running++
		go func(job J) {
			defer cancel()
			res, runErr := s.run(ctx, job)
			a.runOnMainSafe(s.dispatch, func() {
				*s.running = max(0, *s.running-1)
				when(!a.quitting, func() { s.complete(job, res, runErr) })
			})
		}(job)
		if s.singleRun {
			return
		}
	}
}
func (a *AppController) pumpAllBackgroundQueues() {
	a.pumpOCR()
	a.pumpThumb()
	a.pumpAISummary()
	a.pumpVisual()
	a.pumpEmbeddings()
}
func (a *AppController) canPumpQueue(custom func(func())) bool {
	return !a.quitting && a.store != nil && a.store.HasActiveLibrary() && !a.store.IsLibraryReadOnly && !a.store.IsLibraryDisconnected && (custom != nil || a.appReady)
}
func (a *AppController) runOnMainSafe(custom func(func()), fn func()) {
	if custom != nil {
		custom(fn)
	} else if !a.quittingAtomic.Load() {
		mygo.RunOnMain(fn)
	}
}
func resolveQueueBackend[T comparable](override T, store *core.LibraryStore, as T) T {
	var zero T
	if override != zero {
		return override
	}
	if store == nil {
		return zero
	}
	return as
}
func (a *AppController) ocrQueue() ocrQueueBackend {
	return resolveQueueBackend[ocrQueueBackend](a.ocrQueueOverride, a.store, a.store)
}
func (a *AppController) thumbQueue() thumbQueueBackend {
	return resolveQueueBackend[thumbQueueBackend](a.thumbQueueOverride, a.store, a.store)
}
func (a *AppController) aiSummaryQueue() aiSummaryQueueBackend {
	return resolveQueueBackend[aiSummaryQueueBackend](a.aiSummaryOverride, a.store, a.store)
}
func (a *AppController) embeddingQueue() embeddingQueueBackend {
	return resolveQueueBackend[embeddingQueueBackend](a.embeddingQueueOverride, a.store, a.store)
}
func (a *AppController) ensureOCRPool() *ocrhelper.Pool {
	return lockGet(&a.ocrPoolMu, func() *ocrhelper.Pool {
		if a.ocrPool != nil || a.quittingAtomic.Load() {
			return a.ocrPool
		}
		a.ocrPool = ocrhelper.NewPool(ocrhelper.PoolOptions{OnFallback: func(r string) { log.Printf("assetry/ocr: 常驻 Helper 已降级为单次调用：%s", r) }})
		when(a.store != nil, func() { a.store.SetOCRClient(a.ocrPool); a.store.SetThumbClient(a.ocrPool) })
		return a.ocrPool
	})
}
func (a *AppController) closeOCRPool() {
	if pool := lockGet(&a.ocrPoolMu, func() *ocrhelper.Pool { p := a.ocrPool; a.ocrPool = nil; return p }); pool != nil {
		if err := pool.Close(); err != nil {
			log.Printf("assetry/ocr: 关闭常驻进程池失败: %v", err)
		}
	}
}
func (a *AppController) resolveOCRClient() ocrhelper.OCRClient {
	if p, ok := a.ocrQueue().(ocrClientProvider); ok {
		if c := p.OCRClient(); c != nil {
			return c
		}
	}
	if pool := a.ensureOCRPool(); pool != nil {
		return pool
	}
	return defaultOCRClient{}
}
func (a *AppController) pumpOCR() {
	q := a.ocrQueue()
	if !a.canPumpQueue(a.ocrDispatch) || q == nil || !a.paceAllowsPump() {
		return
	}
	client := a.resolveOCRClient()
	pumpAsyncQueue(a, asyncQueueSpec[core.OCRJob, ocrhelper.OCRHelperResult]{
		limit: workerMaxConcurrency, running: &a.ocrRunning, dispatch: a.ocrDispatch, next: q.NextOCRJob, newCtx: q.OCRContext,
		onEmpty: func() { when(a.ocrRunning == 0, func() { a.flushQueueNotify("ocr") }) },
		run: func(ctx context.Context, job core.OCRJob) (ocrhelper.OCRHelperResult, error) {
			return client.Run(ctx, ocrhelper.OCRRequest{Op: ocrhelper.OCROpOCR, Path: job.AbsolutePath})
		},
		complete: func(job core.OCRJob, res ocrhelper.OCRHelperResult, runErr error) {
			if err := q.CompleteOCR(job, res, runErr); err != nil {
				log.Printf("assetry/ocr: 写入结果失败(%s): %v", job.ItemID, err)
			}
			a.scheduleQueueNotify("ocr", a.ocrDispatch, true)
			a.pumpOCR()
			a.pumpEmbeddings()
		},
	})
}
func (a *AppController) pumpThumb() {
	q := a.thumbQueue()
	if !a.canPumpQueue(a.thumbDispatch) || q == nil || !a.paceAllowsPump() {
		return
	}
	a.ensureOCRPool()
	pumpAsyncQueue(a, asyncQueueSpec[core.ThumbJob, ocrhelper.OCRHelperResult]{
		limit: workerMaxConcurrency, running: &a.thumbRunning, dispatch: a.thumbDispatch, next: q.NextThumbJob, newCtx: q.ThumbContext, run: q.RunThumbJob,
		onEmpty: func() { when(a.thumbRunning == 0, func() { a.flushQueueNotify("thumb") }) },
		complete: func(job core.ThumbJob, res ocrhelper.OCRHelperResult, runErr error) {
			if err := q.CompleteThumb(job, res, runErr); err != nil {
				log.Printf("assetry/thumb: 写入结果失败(%s): %v", job.ItemID, err)
			} else if a.bitmaps != nil && job.OutPath != "" {
				a.bitmaps.evict(job.OutPath)
				a.bitmaps.evict(strings.TrimSuffix(job.OutPath, ".tmp"))
			}
			a.scheduleQueueNotify("thumb", a.thumbDispatch, true)
			a.pumpThumb()
			when(runErr == nil, a.pumpVisual)
		},
	})
}
func (a *AppController) beginInteractiveAILocal() {
	a.aiInteractiveLocal.Add(1)
	a.aiInteractiveCooldownUntil.Store(0)
	a.aiInteractiveCooldownMu.Lock()
	if a.aiInteractiveCooldownTimer != nil {
		a.aiInteractiveCooldownTimer.Stop()
		a.aiInteractiveCooldownTimer = nil
	}
	a.aiInteractiveCooldownMu.Unlock()
}
func (a *AppController) interactiveAILocalActive() bool { return a.aiInteractiveLocal.Load() > 0 }
func (a *AppController) interactiveAICooldownActive() bool {
	until := a.aiInteractiveCooldownUntil.Load()
	return until > 0 && time.Now().UnixNano() < until
}
func (a *AppController) endInteractiveAILocal() {
	if a.aiInteractiveLocal.Add(-1) > 0 {
		return
	}
	a.aiInteractiveLocal.Store(0)
	cooldown := aiInteractiveCooldown
	if cooldown <= 0 {
		a.aiInteractiveCooldownUntil.Store(0)
		a.runOnMainSafe(a.aiSummaryDispatch, a.pumpAISummary)
		return
	}
	deadline := time.Now().Add(cooldown).UnixNano()
	a.aiInteractiveCooldownUntil.Store(deadline)
	a.aiInteractiveCooldownMu.Lock()
	when(a.aiInteractiveCooldownTimer != nil, func() { a.aiInteractiveCooldownTimer.Stop() })
	a.aiInteractiveCooldownTimer = time.AfterFunc(cooldown, func() {
		a.aiInteractiveCooldownMu.Lock()
		a.aiInteractiveCooldownTimer = nil
		a.aiInteractiveCooldownMu.Unlock()
		when(a.aiInteractiveCooldownUntil.Load() == deadline, func() { a.aiInteractiveCooldownUntil.Store(0) })
		a.runOnMainSafe(a.aiSummaryDispatch, a.pumpAISummary)
	})
	a.aiInteractiveCooldownMu.Unlock()
}
func (a *AppController) pumpAISummary() {
	q := a.aiSummaryQueue()
	if a.aiInteractiveLocal.Load() > 0 || a.interactiveAICooldownActive() || !a.canPumpQueue(a.aiSummaryDispatch) || q == nil || !a.paceAllowsPump() {
		return
	}
	pumpAsyncQueue(a, asyncQueueSpec[core.AISummaryJob, func() error]{
		limit: workerMaxConcurrency, running: &a.aiSummaryRunning, dispatch: a.aiSummaryDispatch, next: q.NextAISummaryJob, newCtx: q.AISummaryContext,
		onEmpty: func() { when(a.aiSummaryRunning == 0, func() { a.flushQueueNotify("ai:summary") }) },
		run: func(ctx context.Context, job core.AISummaryJob) (func() error, error) {
			if fq, ok := q.(aiSummaryFullQueueBackend); ok {
				out, err := fq.RunAISummaryJobFull(ctx, job)
				return func() error { return fq.CompleteAISummaryOutput(job, out, err) }, err
			}
			title, err := q.RunAISummaryJob(ctx, job)
			return func() error { return q.CompleteAISummary(job, title, err) }, err
		},
		complete: func(job core.AISummaryJob, finish func() error, _ error) {
			if finish != nil {
				if err := finish(); err != nil {
					log.Printf("assetry/ai: 回写摘要失败(%s): %v", job.GroupKey, err)
				}
			}
			a.scheduleQueueNotify("ai:summary", a.aiSummaryDispatch, false)
			a.pumpAISummary()
		},
	})
}
func (a *AppController) paceMonitor() *pace.Monitor {
	return pick(a.paceOverride != nil, a.paceOverride, a.paceMon)
}
func (a *AppController) paceDecision() pace.Decision {
	if m := a.paceMonitor(); m != nil {
		return m.Decision()
	}
	return pace.NormalDecision()
}
func (a *AppController) paceGate() (bool, time.Duration) {
	d := a.paceDecision()
	if d.PauseBackground {
		return true, 0
	}
	if d.Level == pace.LevelReduced {
		return false, time.Duration(float64(posOr(a.paceDelayUnit, time.Second)) * d.IntervalMultiplier)
	}
	return false, 0
}
func (a *AppController) paceAllowsPump() bool {
	paused, delay := a.paceGate()
	if paused {
		return false
	}
	if delay > 0 && !a.paceDelayedGrant {
		a.schedulePaceDelayedPumps(delay)
		return false
	}
	return true
}
func (a *AppController) schedulePaceDelayedPumps(delay time.Duration) {
	when(a.pacePumpTimer == nil, func() {
		a.pacePumpTimer = time.AfterFunc(posOr(delay, time.Second), func() {
			a.runOnMainSafe(a.paceDispatch, func() {
				a.pacePumpTimer = nil
				when(!a.quitting, func() {
					a.paceDelayedGrant = true
					defer func() { a.paceDelayedGrant = false }()
					a.pumpAllBackgroundQueues()
				})
			})
		})
	})
}
func (a *AppController) startPaceMonitor() {
	when(a.paceMon == nil && a.paceOverride == nil, func() {
		m := pace.NewMonitor(nil, pace.DefaultPollInterval)
		m.Subscribe(a.onPaceDecision)
		a.paceMon = m
		m.Start()
	})
}
func (a *AppController) stopPaceMonitor() {
	when(a.pacePumpTimer != nil, func() { a.pacePumpTimer.Stop(); a.pacePumpTimer = nil })
	when(a.paceMon != nil, func() { a.paceMon.Close(); a.paceMon = nil })
}
func (a *AppController) onPaceDecision(d pace.Decision) {
	a.runOnMainSafe(a.paceDispatch, func() {
		when(!a.quitting, func() { a.emitPaceChanged(d); when(!d.PauseBackground, a.pumpAllBackgroundQueues) })
	})
}
func (a *AppController) pumpVisual() {
	if a.store == nil || a.quitting || !a.store.HasActiveLibrary() || a.store.IsLibraryReadOnly || a.store.IsLibraryDisconnected || !a.paceAllowsPump() {
		return
	}
	pumpAsyncQueue(a, asyncQueueSpec[core.VisualJob, core.VisualInfo]{
		limit: 1, running: &a.visualRunning, singleRun: true, next: a.store.NextVisualBackfillJob, run: a.store.RunVisualJob,
		onNextErr: func(err error) { log.Printf("assetry/visual: 领取补齐任务失败: %v", err) },
		onEmpty:   func() { when(a.visualRunning == 0, func() { a.flushQueueNotify("visual") }) },
		complete: func(job core.VisualJob, info core.VisualInfo, runErr error) {
			if err := a.store.CompleteVisual(job, info, runErr); err != nil {
				log.Printf("assetry/visual: 回写视觉派生失败(%s): %v", job.ItemID, err)
				return
			}
			when(runErr == nil, func() { a.scheduleQueueNotify("visual", nil, false); a.pumpVisual() })
		},
	})
}
func (a *AppController) pumpEmbeddings() {
	q := a.embeddingQueue()
	if !a.canPumpQueue(a.embeddingDispatch) || q == nil || !a.paceAllowsPump() {
		return
	}
	a.ensureOCRPool()
	pumpAsyncQueue(a, asyncQueueSpec[core.EmbeddingJob, embeddingRunOutput]{
		limit: embeddingMaxConcurrency, running: &a.embeddingRunning, dispatch: a.embeddingDispatch, next: q.NextEmbeddingJob, newCtx: q.EmbeddingContext,
		onNextErr: func(err error) { log.Printf("assetry/embeddings: 领取嵌入任务失败: %v", err) },
		onEmpty: func() {
			when(a.embeddingRunning == 0 && !a.embeddingDrainedNotified, func() { a.embeddingDrainedNotified = true; a.notifyVueStateChanged("embeddings") })
		},
		onClaimed: func() { a.embeddingDrainedNotified = false },
		run: func(ctx context.Context, job core.EmbeddingJob) (embeddingRunOutput, error) {
			vec, mk, err := q.RunEmbeddingJob(ctx, job)
			return embeddingRunOutput{vec: vec, actualModelKey: mk}, err
		},
		complete: func(job core.EmbeddingJob, out embeddingRunOutput, runErr error) {
			if err := q.CompleteEmbedding(job, out.vec, out.actualModelKey, runErr); err != nil {
				log.Printf("assetry/embeddings: 回写嵌入向量失败(%s): %v", job.ItemID, err)
			}
			a.pumpEmbeddings()
		},
	})
}

const (
	maxMountWatchers, mountWatchMaxEntries                   = 8, 2000
	mountWatchDebounce, docWatchDebounce, selfSaveEchoWindow = 300 * time.Millisecond, 200 * time.Millisecond, 500 * time.Millisecond
)

type mountWatcherEntry struct {
	uid, root string
	ctx       context.Context
	cancel    context.CancelFunc
	watcher   *mygo.FileWatcher
}

func (a *AppController) watchFiles(ctx context.Context, p string, opts mygo.FileWatchOptions) (*mygo.FileWatcher, error) {
	return pick(a.watchFilesFn != nil, a.watchFilesFn, mygo.WatchFiles)(ctx, p, opts)
}
func (a *AppController) syncMountWatchers() {
	if a == nil || a.store == nil || !a.store.IsHubMode() || a.quittingAtomic.Load() {
		return
	}
	mounts, items := a.store.Mounts(), a.store.ReadItemsView()
	desired, order := make(map[string]model.Mount, len(mounts)), make([]string, 0, len(mounts))
	for _, m := range mounts {
		if len(order) >= maxMountWatchers {
			break
		}
		if m.State != model.MountStateOnline || m.IsSystemHidden() || strings.TrimSpace(m.RootPath) == "" || !core.IsSmallTextMount(m, items) {
			continue
		}
		desired[m.UID], order = m, append(order, m.UID)
	}
	var stale []*mountWatcherEntry
	withLock(&a.mountWatchMu, func() {
		when(a.mountWatchers == nil, func() { a.mountWatchers = make(map[string]*mountWatcherEntry) })
		for uid, entry := range a.mountWatchers {
			if want, ok := desired[uid]; !ok || want.RootPath != entry.root {
				stale = append(stale, entry)
				delete(a.mountWatchers, uid)
			}
		}
	})
	for _, e := range stale {
		e.cancel()
		_ = e.watcher.Close()
	}
	for _, uid := range order {
		m := desired[uid]
		if lockGet(&a.mountWatchMu, func() bool { _, ok := a.mountWatchers[uid]; return ok }) || a.quittingAtomic.Load() {
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		watcher, err := a.watchFiles(ctx, m.RootPath, mygo.FileWatchOptions{
			Recursive: true, Debounce: mountWatchDebounce, MaxEntries: mountWatchMaxEntries,
			Ignore: func(relPath string, isDir bool) bool {
				if idx := strings.LastIndex(relPath, "/"); idx >= 0 {
					relPath = relPath[idx+1:]
				}
				return libfs.ShouldExcludeMountEntry(relPath, isDir, m.ExcludeRules)
			},
		})
		if err != nil {
			cancel()
			if errors.Is(err, mygo.ErrWatchLimit) {
				log.Printf("assetry/watch: 挂载「%s」条目超过监听上限，已回退聚焦扫描", m.DisplayName)
			} else {
				log.Printf("assetry/watch: 挂载「%s」监听启动失败，已回退聚焦扫描：%v", m.DisplayName, err)
			}
			continue
		}
		entry := &mountWatcherEntry{uid: uid, root: m.RootPath, ctx: ctx, cancel: cancel, watcher: watcher}
		if !lockGet(&a.mountWatchMu, func() bool {
			if a.quittingAtomic.Load() || a.mountWatchers[uid] != nil {
				return false
			}
			when(a.mountWatchers == nil, func() { a.mountWatchers = make(map[string]*mountWatcherEntry) })
			a.mountWatchers[uid] = entry
			return true
		}) {
			cancel()
			_ = watcher.Close()
			continue
		}
		go a.monitorMountWatcher(entry)
	}
}
func (a *AppController) monitorMountWatcher(entry *mountWatcherEntry) {
	for {
		events, err := entry.watcher.Next(entry.ctx)
		if err != nil {
			when(!errors.Is(err, io.EOF) && !errors.Is(err, context.Canceled), func() {
				log.Printf("assetry/watch: 挂载 %s 监听结束：%v（已回退聚焦扫描）", entry.uid, err)
			})
			withLock(&a.mountWatchMu, func() { when(a.mountWatchers[entry.uid] == entry, func() { delete(a.mountWatchers, entry.uid) }) })
			return
		}
		when(len(events) > 0, func() {
			uid := entry.uid
			a.runOnMainSafe(a.watchDispatch, func() { when(!a.quittingAtomic.Load(), func() { a.scanSingleMountAsync(uid) }) })
		})
	}
}
func (a *AppController) stopAllMountWatchers() {
	entries := lockGet(&a.mountWatchMu, func() []*mountWatcherEntry {
		out := make([]*mountWatcherEntry, 0, len(a.mountWatchers))
		for _, e := range a.mountWatchers {
			out = append(out, e)
		}
		clear(a.mountWatchers)
		return out
	})
	for _, e := range entries {
		e.cancel()
		_ = e.watcher.Close()
	}
}
func (a *AppController) mountWatcherCount() int {
	return lockGet(&a.mountWatchMu, func() int { return len(a.mountWatchers) })
}
func (a *AppController) startDocumentWatch(itemID, absPath string) {
	a.stopDocumentWatch()
	itemID, absPath = strings.TrimSpace(itemID), strings.TrimSpace(absPath)
	if itemID == "" || absPath == "" || a.quittingAtomic.Load() {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	watcher, err := a.watchFiles(ctx, absPath, mygo.FileWatchOptions{Debounce: docWatchDebounce})
	if err != nil {
		cancel()
		log.Printf("assetry/watch: 文档 %s 监听启动失败：%v", itemID, err)
		return
	}
	withLock(&a.docWatchMu, func() {
		a.docWatcher, a.docWatchCancel, a.docWatchItemID, a.docWatchPath = watcher, cancel, itemID, absPath
	})
	go a.monitorDocumentWatcher(itemID, absPath, ctx, watcher)
}
func (a *AppController) monitorDocumentWatcher(itemID, absPath string, ctx context.Context, watcher *mygo.FileWatcher) {
	for {
		events, err := watcher.Next(ctx)
		if err != nil {
			return
		}
		if len(events) == 0 {
			continue
		}
		var mtimeNs int64
		if info, err := os.Stat(absPath); err == nil {
			mtimeNs = info.ModTime().UnixNano()
		}
		if a.isSelfSaveEcho(absPath, mtimeNs) {
			continue
		}
		a.runOnMainSafe(a.watchDispatch, func() { a.notifyDocumentFileChanged(itemID, mtimeNs) })
	}
}
func (a *AppController) isSelfSaveEcho(absPath string, mtimeNs int64) bool {
	return lockGet(&a.docWatchMu, func() bool {
		return a.lastSelfSavePath == absPath && a.lastSelfSaveMtimeNs != 0 && !a.lastSelfSaveAt.IsZero() && time.Since(a.lastSelfSaveAt) <= selfSaveEchoWindow && mtimeNs == a.lastSelfSaveMtimeNs
	})
}
func (a *AppController) noteTextSaved(_ string, absPath string, mtimeNs int64) {
	withLock(&a.docWatchMu, func() { a.lastSelfSavePath, a.lastSelfSaveMtimeNs, a.lastSelfSaveAt = absPath, mtimeNs, time.Now() })
}
func (a *AppController) notifyDocumentFileChanged(itemID string, mtimeNs int64) {
	when(a.docFileChangedFn != nil, func() { a.docFileChangedFn(itemID, mtimeNs) })
	when(a.vueWin != nil && !a.quittingAtomic.Load(), func() {
		a.emitVueEvent(vueFileChangedEvent, map[string]string{"itemId": itemID, "mtimeNs": strconv.FormatInt(mtimeNs, 10)})
	})
}
func (a *AppController) stopDocumentWatch() {
	var (
		w *mygo.FileWatcher
		c context.CancelFunc
	)
	withLock(&a.docWatchMu, func() {
		w, c, a.docWatcher, a.docWatchCancel, a.docWatchItemID, a.docWatchPath = a.docWatcher, a.docWatchCancel, nil, nil, "", ""
	})
	when(c != nil, func() { c() })
	when(w != nil, func() { _ = w.Close() })
}
func (a *AppController) stopAllFileWatchers() { a.stopAllMountWatchers(); a.stopDocumentWatch() }

const focusScanMinInterval = 5 * time.Second

func (a *AppController) isMountActivelyWatched(uid, root string) bool {
	if a == nil || uid == "" || root == "" {
		return false
	}
	return lockGet(&a.mountWatchMu, func() bool { e := a.mountWatchers[uid]; return e != nil && e.root == root })
}
func (a *AppController) scanAllMountsAsync()       { a.scanMountsAsync(false) }
func (a *AppController) scanUnwatchedMountsAsync() { a.scanMountsAsync(true) }
func (a *AppController) scanMountsAsync(skipWatched bool) {
	if a.store == nil || !a.store.IsHubMode() || a.quitting {
		return
	}
	a.store.RefreshMountOnlineStates()
	for _, m := range a.store.Mounts() {
		when(m.State == model.MountStateOnline && (!skipWatched || !a.isMountActivelyWatched(m.UID, m.RootPath)), func() { a.scanSingleMountAsync(m.UID) })
	}
}
func (a *AppController) scanSingleMountAsync(mountUID string) {
	if a.store == nil || !a.store.IsHubMode() || a.quitting {
		return
	}
	m, ok := a.store.MountByUID(strings.TrimSpace(mountUID))
	if !ok || m.State != model.MountStateOnline || strings.TrimSpace(m.RootPath) == "" {
		return
	}
	if a.mountScanTriggerFn != nil {
		a.mountScanTriggerFn(m.UID)
		return
	}
	if !lockGet(&a.mountScanMu, func() bool {
		when(a.mountScanInProgress == nil, func() { a.mountScanInProgress = make(map[string]bool) })
		if a.mountScanInProgress[m.UID] {
			return false
		}
		a.mountScanInProgress[m.UID] = true
		return true
	}) {
		return
	}
	go func(mount model.Mount) {
		defer withLock(&a.mountScanMu, func() { delete(a.mountScanInProgress, mount.UID) })
		snap, err := core.ScanMountFilesAsync(context.Background(), mount, core.DefaultMountScanMaxFiles)
		if err != nil {
			log.Printf("assetry/mount: 扫描挂载 %s 失败: %v", mount.DisplayName, err)
			return
		}
		a.runOnMainSafe(nil, func() {
			if a.quitting || a.store == nil {
				return
			}
			res, applyErr := a.store.ApplyMountScanSnapshot(snap)
			if applyErr != nil {
				log.Printf("assetry/mount: 应用扫描快照 %s 失败: %v", mount.DisplayName, applyErr)
				return
			}
			when(res.Added > 0 || res.Updated > 0 || res.Missing > 0 || res.Restored > 0 || res.Renamed > 0 || res.Purged > 0, func() {
				a.notifyVueStateChanged("mount:scan")
				a.invalidateNotch()
				a.pumpOCR()
				a.pumpThumb()
				a.pumpEmbeddings()
			})
			a.syncMountWatchers()
		})
	}(m)
}
func (a *AppController) onVueWindowFocus() {
	when(a.paceMonitor() != nil, func() { a.paceMonitor().SetFocused(true) })
	if a.quitting || a.store == nil || !a.store.IsHubMode() {
		return
	}
	a.checkCaptureExternalOverride()
	now := time.Now()
	if !a.lastFocusScanAt.IsZero() && now.Sub(a.lastFocusScanAt) < focusScanMinInterval {
		return
	}
	a.lastFocusScanAt = now
	a.syncMountWatchers()
	a.scanUnwatchedMountsAsync()
}
