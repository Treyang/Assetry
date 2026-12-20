package appui

import (
	"context"
	"log"
	"strings"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/ai"
	"assetry/internal/core/ocrhelper"
	"assetry/internal/core/pace"
	"github.com/egoist/mygo"
)

const workerMaxConcurrency, embeddingMaxConcurrency = 2, 2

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
func (a *AppController) ocrQueue() ocrQueueBackend {
	if a.ocrQueueOverride != nil {
		return a.ocrQueueOverride
	}
	if a.store == nil {
		return nil
	}
	return a.store
}
func (a *AppController) thumbQueue() thumbQueueBackend {
	if a.thumbQueueOverride != nil {
		return a.thumbQueueOverride
	}
	if a.store == nil {
		return nil
	}
	return a.store
}
func (a *AppController) aiSummaryQueue() aiSummaryQueueBackend {
	if a.aiSummaryOverride != nil {
		return a.aiSummaryOverride
	}
	if a.store == nil {
		return nil
	}
	return a.store
}
func (a *AppController) embeddingQueue() embeddingQueueBackend {
	if a.embeddingQueueOverride != nil {
		return a.embeddingQueueOverride
	}
	if a.store == nil {
		return nil
	}
	return a.store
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
		run: func(ctx context.Context, job core.OCRJob) (ocrhelper.OCRHelperResult, error) {
			return client.Run(ctx, ocrhelper.OCRRequest{Op: ocrhelper.OCROpOCR, Path: job.AbsolutePath})
		},
		complete: func(job core.OCRJob, res ocrhelper.OCRHelperResult, runErr error) {
			if err := q.CompleteOCR(job, res, runErr); err != nil {
				log.Printf("assetry/ocr: 写入结果失败(%s): %v", job.ItemID, err)
			}
			a.notifyVueStateChanged("ocr")
			a.invalidateNotch()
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
		complete: func(job core.ThumbJob, res ocrhelper.OCRHelperResult, runErr error) {
			if err := q.CompleteThumb(job, res, runErr); err != nil {
				log.Printf("assetry/thumb: 写入结果失败(%s): %v", job.ItemID, err)
			} else if a.bitmaps != nil && job.OutPath != "" {
				a.bitmaps.evict(job.OutPath)
				a.bitmaps.evict(strings.TrimSuffix(job.OutPath, ".tmp"))
			}
			a.notifyVueStateChanged("thumb")
			a.invalidateNotch()
			a.pumpThumb()
			when(runErr == nil, a.pumpVisual)
		},
	})
}

func (a *AppController) beginInteractiveAILocal()       { a.aiInteractiveLocal.Add(1) }
func (a *AppController) interactiveAILocalActive() bool { return a.aiInteractiveLocal.Load() > 0 }
func (a *AppController) endInteractiveAILocal() {
	when(a.aiInteractiveLocal.Add(-1) <= 0, func() { a.aiInteractiveLocal.Store(0); a.runOnMainSafe(a.aiSummaryDispatch, a.pumpAISummary) })
}

func (a *AppController) pumpAISummary() {
	q := a.aiSummaryQueue()
	if a.aiInteractiveLocal.Load() > 0 || !a.canPumpQueue(a.aiSummaryDispatch) || q == nil || !a.paceAllowsPump() {
		return
	}
	pumpAsyncQueue(a, asyncQueueSpec[core.AISummaryJob, func() error]{
		limit: workerMaxConcurrency, running: &a.aiSummaryRunning, dispatch: a.aiSummaryDispatch, next: q.NextAISummaryJob, newCtx: q.AISummaryContext,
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
			a.notifyVueStateChanged("ai:summary")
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
		complete: func(job core.VisualJob, info core.VisualInfo, runErr error) {
			if err := a.store.CompleteVisual(job, info, runErr); err != nil {
				log.Printf("assetry/visual: 回写视觉派生失败(%s): %v", job.ItemID, err)
				return
			}
			when(runErr == nil, func() { a.notifyVueStateChanged("visual"); a.pumpVisual() })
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
