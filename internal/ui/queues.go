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

const (
	workerMaxConcurrency = 2
	// embeddingMaxConcurrency 是语义嵌入后台并发上限（Swift 常驻池 2 槽 / API 并发同口径）。
	embeddingMaxConcurrency = 2
)

type ocrQueueBackend interface {
	NextOCRJob() (core.OCRJob, bool, error)
	CompleteOCR(job core.OCRJob, res ocrhelper.OCRHelperResult, runErr error) error
	OCRContext() (context.Context, context.CancelFunc)
	ResetInterruptedOCR() error
}

type thumbQueueBackend interface {
	NextThumbJob() (core.ThumbJob, bool, error)
	CompleteThumb(job core.ThumbJob, res ocrhelper.OCRHelperResult, runErr error) error
	ThumbContext() (context.Context, context.CancelFunc)
	RunThumbJob(ctx context.Context, job core.ThumbJob) (ocrhelper.OCRHelperResult, error)
	ResetInterruptedThumb() error
	RepairMissingThumbs() (int, error)
}

type aiSummaryQueueBackend interface {
	NextAISummaryJob() (core.AISummaryJob, bool, error)
	RunAISummaryJob(ctx context.Context, job core.AISummaryJob) (string, error)
	CompleteAISummary(job core.AISummaryJob, title string, runErr error) error
	AISummaryContext() (context.Context, context.CancelFunc)
	ResetInterruptedAISummary() error
}

type aiSummaryFullQueueBackend interface {
	RunAISummaryJobFull(ctx context.Context, job core.AISummaryJob) (ai.AISummaryOutput, error)
	CompleteAISummaryOutput(job core.AISummaryJob, out ai.AISummaryOutput, runErr error) error
}

type embeddingQueueBackend interface {
	NextEmbeddingJob() (core.EmbeddingJob, bool, error)
	RunEmbeddingJob(ctx context.Context, job core.EmbeddingJob) ([]float32, string, error)
	CompleteEmbedding(job core.EmbeddingJob, vec []float32, actualModelKey string, runErr error) error
	EmbeddingContext() (context.Context, context.CancelFunc)
}

type ocrClientProvider interface {
	OCRClient() ocrhelper.OCRClient
}

type defaultOCRClient struct{}

func (defaultOCRClient) Run(ctx context.Context, req ocrhelper.OCRRequest) (ocrhelper.OCRHelperResult, error) {
	binPath, err := ocrhelper.ResolveOCRHelperPath()
	if err != nil {
		return ocrhelper.OCRHelperResult{}, err
	}
	return ocrhelper.SwiftOCRHelperClient{BinaryPath: binPath}.Run(ctx, req)
}

// asyncQueueSpec 描述一条后台队列的领取、并发执行、主线程回写与空闲收口，
// 由统一的 pumpAsyncQueue 驱动，消除 OCR/缩略图/摘要/视觉/嵌入五条队列的重复样板。
type asyncQueueSpec[J any, R any] struct {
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
	singleRun bool // true 时每次调用最多派发 1 条（视觉轻量补齐）
}

func pumpAsyncQueue[J any, R any](a *AppController, spec asyncQueueSpec[J, R]) {
	for *spec.running < spec.limit {
		job, ok, err := spec.next()
		if err != nil {
			if spec.onNextErr != nil {
				spec.onNextErr(err)
			}
			return
		}
		if !ok {
			if spec.onEmpty != nil {
				spec.onEmpty()
			}
			return
		}
		if spec.onClaimed != nil {
			spec.onClaimed()
		}
		var ctx context.Context
		var cancel context.CancelFunc
		if spec.newCtx != nil {
			ctx, cancel = spec.newCtx()
		} else {
			ctx = context.Background()
			cancel = func() {}
		}
		*spec.running++
		go func(job J) {
			defer cancel()
			res, runErr := spec.run(ctx, job)
			a.runOnMainSafe(spec.dispatch, func() {
				*spec.running = max(0, *spec.running-1)
				if a.quitting {
					return
				}
				spec.complete(job, res, runErr)
			})
		}(job)
		if spec.singleRun {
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

func (a *AppController) canPumpQueue(customDispatch func(func())) bool {
	if a.quitting || a.store == nil || !a.store.HasActiveLibrary() || a.store.IsLibraryReadOnly || a.store.IsLibraryDisconnected {
		return false
	}
	return customDispatch != nil || a.appReady
}

func (a *AppController) runOnMainSafe(custom func(func()), fn func()) {
	if custom != nil {
		custom(fn)
		return
	}
	if !a.quittingAtomic.Load() {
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

// ensureOCRPool 懒创建并持有共享常驻进程池，同时注入 core 的 OCR 与缩略图客户端，
// 让识别、缩略图与端侧嵌入共用同一长连接池；退出后返回 nil 不再重建。
func (a *AppController) ensureOCRPool() *ocrhelper.Pool {
	a.ocrPoolMu.Lock()
	defer a.ocrPoolMu.Unlock()
	if a.ocrPool != nil {
		return a.ocrPool
	}
	if a.quittingAtomic.Load() {
		return nil
	}
	pool := ocrhelper.NewPool(ocrhelper.PoolOptions{
		OnFallback: func(reason string) {
			log.Printf("assetry/ocr: 常驻 Helper 已降级为单次调用：%s", reason)
		},
	})
	a.ocrPool = pool
	if a.store != nil {
		a.store.SetOCRClient(pool)
		a.store.SetThumbClient(pool)
	}
	return pool
}

// closeOCRPool 关闭共享进程池（幂等），在退出收尾路径调用，绝不留孤儿 Helper 进程。
func (a *AppController) closeOCRPool() {
	a.ocrPoolMu.Lock()
	pool := a.ocrPool
	a.ocrPool = nil
	a.ocrPoolMu.Unlock()
	if pool != nil {
		if err := pool.Close(); err != nil {
			log.Printf("assetry/ocr: 关闭常驻进程池失败: %v", err)
		}
	}
}

func (a *AppController) resolveOCRClient() ocrhelper.OCRClient {
	if a.ocrQueue() != nil {
		if p, ok := a.ocrQueue().(ocrClientProvider); ok {
			if c := p.OCRClient(); c != nil {
				return c
			}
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
		limit:    workerMaxConcurrency,
		running:  &a.ocrRunning,
		dispatch: a.ocrDispatch,
		next:     q.NextOCRJob,
		newCtx:   q.OCRContext,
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
			// 018 M5：OCR 新文本就绪后顺带补文本嵌入（源哈希变化自动重嵌）。
			a.pumpEmbeddings()
		},
	})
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

func (a *AppController) pumpThumb() {
	q := a.thumbQueue()
	if !a.canPumpQueue(a.thumbDispatch) || q == nil || !a.paceAllowsPump() {
		return
	}
	// 与 OCR 共用常驻进程池：thumbClient 已在 ensureOCRPool 注入，RunThumbJob 零改动受益。
	a.ensureOCRPool()
	pumpAsyncQueue(a, asyncQueueSpec[core.ThumbJob, ocrhelper.OCRHelperResult]{
		limit:    workerMaxConcurrency,
		running:  &a.thumbRunning,
		dispatch: a.thumbDispatch,
		next:     q.NextThumbJob,
		newCtx:   q.ThumbContext,
		run:      q.RunThumbJob,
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
			// 018 M2：缩略图就绪后顺带补视觉派生（轻量补齐领取统一走 pumpVisual，节流同口径）。
			if runErr == nil {
				a.pumpVisual()
			}
		},
	})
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

// beginInteractiveAILocal 登记一次打向本机环回地址的交互式 AI 动作（任意协程可调，原子计数）。
func (a *AppController) beginInteractiveAILocal() {
	a.aiInteractiveLocal.Add(1)
}

// endInteractiveAILocal 结束一次交互式本地推理；计数归零时自动恢复补泵后台摘要队列。
func (a *AppController) endInteractiveAILocal() {
	if a.aiInteractiveLocal.Add(-1) <= 0 {
		a.aiInteractiveLocal.Store(0)
		a.runOnMainSafe(a.aiSummaryDispatch, func() { a.pumpAISummary() })
	}
}

func (a *AppController) interactiveAILocalActive() bool {
	return a.aiInteractiveLocal.Load() > 0
}

func (a *AppController) pumpAISummary() {
	// 交互式本地推理进行中：暂停领取新的后台摘要任务（已在飞的任务自然收尾，不强杀）。
	if a.aiInteractiveLocal.Load() > 0 {
		return
	}
	q := a.aiSummaryQueue()
	if !a.canPumpQueue(a.aiSummaryDispatch) || q == nil || !a.paceAllowsPump() {
		return
	}
	pumpAsyncQueue(a, asyncQueueSpec[core.AISummaryJob, func() error]{
		limit:    workerMaxConcurrency,
		running:  &a.aiSummaryRunning,
		dispatch: a.aiSummaryDispatch,
		next:     q.NextAISummaryJob,
		newCtx:   q.AISummaryContext,
		run: func(ctx context.Context, job core.AISummaryJob) (func() error, error) {
			if fullQ, ok := q.(aiSummaryFullQueueBackend); ok {
				out, runErr := fullQ.RunAISummaryJobFull(ctx, job)
				return func() error { return fullQ.CompleteAISummaryOutput(job, out, runErr) }, runErr
			}
			title, runErr := q.RunAISummaryJob(ctx, job)
			return func() error { return q.CompleteAISummary(job, title, runErr) }, runErr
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

// ---- 018 M2 系统负载节流（pace）接线 ----

func (a *AppController) paceMonitor() *pace.Monitor {
	if a.paceOverride != nil {
		return a.paceOverride
	}
	return a.paceMon
}

func (a *AppController) paceDecision() pace.Decision {
	if m := a.paceMonitor(); m != nil {
		return m.Decision()
	}
	return pace.NormalDecision()
}

// paceGate 按当前决策给出门控：paused 时停止领取；reduced 时返回延后时长（倍率 × 1 秒基数）。
func (a *AppController) paceGate() (paused bool, delay time.Duration) {
	d := a.paceDecision()
	if d.PauseBackground {
		return true, 0
	}
	if d.Level == pace.LevelReduced {
		unit := a.paceDelayUnit
		if unit <= 0 {
			unit = time.Second
		}
		return false, time.Duration(float64(unit) * d.IntervalMultiplier)
	}
	return false, 0
}

// paceAllowsPump 是五条后台队列共用的领取门控（paused 不领、reduced 安排延后重泵并在定时器回调内放行本轮）。
func (a *AppController) paceAllowsPump() bool {
	paused, delay := a.paceGate()
	if paused {
		return false
	}
	if delay > 0 {
		if a.paceDelayedGrant {
			return true
		}
		a.schedulePaceDelayedPumps(delay)
		return false
	}
	return true
}

func (a *AppController) schedulePaceDelayedPumps(delay time.Duration) {
	if delay <= 0 {
		delay = time.Second
	}
	if a.pacePumpTimer != nil {
		return
	}
	a.pacePumpTimer = time.AfterFunc(delay, func() {
		a.runOnMainSafe(a.paceDispatch, func() {
			a.pacePumpTimer = nil
			if a.quitting {
				return
			}
			a.paceDelayedGrant = true
			defer func() { a.paceDelayedGrant = false }()
			a.pumpAllBackgroundQueues()
		})
	})
}

// startPaceMonitor 生产启动 5 秒轮询 Monitor 并订阅决策变化（重复调用无副作用；单测注入 override 时跳过）。
func (a *AppController) startPaceMonitor() {
	if a.paceMon != nil || a.paceOverride != nil {
		return
	}
	m := pace.NewMonitor(nil, pace.DefaultPollInterval)
	m.Subscribe(func(d pace.Decision) { a.onPaceDecision(d) })
	a.paceMon = m
	m.Start()
}

// stopPaceMonitor 停机并回收延后定时器（幂等；退出收尾经 flushPreferences 调用）。
func (a *AppController) stopPaceMonitor() {
	if a.pacePumpTimer != nil {
		a.pacePumpTimer.Stop()
		a.pacePumpTimer = nil
	}
	if a.paceMon != nil {
		a.paceMon.Close()
		a.paceMon = nil
	}
}

// onPaceDecision 把决策变化投递主线程：推送 pace-changed 事件，恢复非暂停时补泵各后台队列。
func (a *AppController) onPaceDecision(d pace.Decision) {
	a.runOnMainSafe(a.paceDispatch, func() {
		if a.quitting {
			return
		}
		a.emitPaceChanged(d)
		if !d.PauseBackground {
			a.pumpAllBackgroundQueues()
		}
	})
}

// pumpVisual 轻量补齐历史条目的视觉派生（已有缩略图但缺 item_visual）：
// 单并发在 worker 计算 BlurHash 与主色板，主线程回写并推进修订（CompleteVisual），节流与其它队列同口径。
// 计算失败不连环重泵（避免对坏缩略图忙循环），等待下次库绑定/缩略图就绪/pace 恢复再触发。
func (a *AppController) pumpVisual() {
	if a.store == nil || a.quitting || !a.store.HasActiveLibrary() ||
		a.store.IsLibraryReadOnly || a.store.IsLibraryDisconnected || !a.paceAllowsPump() {
		return
	}
	pumpAsyncQueue(a, asyncQueueSpec[core.VisualJob, core.VisualInfo]{
		limit:     1,
		running:   &a.visualRunning,
		singleRun: true,
		next:      a.store.NextVisualBackfillJob,
		onNextErr: func(err error) {
			log.Printf("assetry/visual: 领取补齐任务失败: %v", err)
		},
		run: a.store.RunVisualJob,
		complete: func(job core.VisualJob, info core.VisualInfo, runErr error) {
			if err := a.store.CompleteVisual(job, info, runErr); err != nil {
				log.Printf("assetry/visual: 回写视觉派生失败(%s): %v", job.ItemID, err)
				return
			}
			if runErr != nil {
				return
			}
			a.notifyVueStateChanged("visual")
			a.pumpVisual()
		},
	})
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

type embeddingRunOutput struct {
	vec            []float32
	actualModelKey string
}

// pumpEmbeddings 泵送语义嵌入后台队列（018 M5）：主线程领取任务，goroutine 计算向量后回主线程写库并续泵。
// 受 pace 节流（paused 不领、reduced 延后重泵，与 OCR/AI 同口径），并发上限 2；
// 退出/切库时 store 推进 embedGeneration 作废在途结果，pump 见 quitting 直接停泵。
func (a *AppController) pumpEmbeddings() {
	q := a.embeddingQueue()
	if !a.canPumpQueue(a.embeddingDispatch) || q == nil || !a.paceAllowsPump() {
		return
	}
	// 图片特征与文本回退嵌入都经同一常驻 Swift 池（已在 ensureOCRPool 注入 store）。
	a.ensureOCRPool()
	pumpAsyncQueue(a, asyncQueueSpec[core.EmbeddingJob, embeddingRunOutput]{
		limit:    embeddingMaxConcurrency,
		running:  &a.embeddingRunning,
		dispatch: a.embeddingDispatch,
		next:     q.NextEmbeddingJob,
		onNextErr: func(err error) {
			log.Printf("assetry/embeddings: 领取嵌入任务失败: %v", err)
		},
		onEmpty: func() {
			if a.embeddingRunning == 0 && !a.embeddingDrainedNotified {
				a.embeddingDrainedNotified = true
				a.notifyVueStateChanged("embeddings")
			}
		},
		onClaimed: func() {
			a.embeddingDrainedNotified = false
		},
		newCtx: q.EmbeddingContext,
		run: func(ctx context.Context, job core.EmbeddingJob) (embeddingRunOutput, error) {
			vec, actualModelKey, runErr := q.RunEmbeddingJob(ctx, job)
			return embeddingRunOutput{vec: vec, actualModelKey: actualModelKey}, runErr
		},
		complete: func(job core.EmbeddingJob, out embeddingRunOutput, runErr error) {
			if err := q.CompleteEmbedding(job, out.vec, out.actualModelKey, runErr); err != nil {
				log.Printf("assetry/embeddings: 回写嵌入向量失败(%s): %v", job.ItemID, err)
			}
			a.pumpEmbeddings()
		},
	})
}
