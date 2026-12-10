package appui

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/pace"
)

// fakeEmbeddingQueue 是 pumpEmbeddings 的队列替身：记录领取并回放固定向量结果。
type fakeEmbeddingQueue struct {
	mu        sync.Mutex
	jobs      []core.EmbeddingJob
	nextCalls int
	done      chan core.EmbeddingJob
}

func (f *fakeEmbeddingQueue) NextEmbeddingJob() (core.EmbeddingJob, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextCalls++
	if len(f.jobs) == 0 {
		return core.EmbeddingJob{}, false, nil
	}
	job := f.jobs[0]
	f.jobs = f.jobs[1:]
	return job, true, nil
}

func (f *fakeEmbeddingQueue) RunEmbeddingJob(_ context.Context, _ core.EmbeddingJob) ([]float32, error) {
	return []float32{1, 0}, nil
}

func (f *fakeEmbeddingQueue) CompleteEmbedding(job core.EmbeddingJob, _ []float32, _ error) error {
	f.done <- job
	return nil
}

func (f *fakeEmbeddingQueue) EmbeddingContext() (context.Context, context.CancelFunc) {
	return context.WithCancel(context.Background())
}

func (f *fakeEmbeddingQueue) claims() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.nextCalls
}

func newEmbeddingWiringCtrl(t *testing.T, q *fakeEmbeddingQueue) *AppController {
	t.Helper()
	store := core.NewLibraryStore()
	t.Cleanup(store.Close)
	if err := store.OpenHub(filepath.Join(t.TempDir(), "hub")); err != nil {
		t.Fatalf("打开测试 Hub 失败: %v", err)
	}
	ctrl := &AppController{
		store:                  store,
		embeddingQueueOverride: q,
		embeddingDispatch:      syncDispatch,
	}
	t.Cleanup(ctrl.closeOCRPool)
	return ctrl
}

// TestPumpEmbeddingsCompletesJob 验证正常 pace 下泵领取任务、计算后回写并续泵至排空。
func TestPumpEmbeddingsCompletesJob(t *testing.T) {
	q := &fakeEmbeddingQueue{
		jobs: []core.EmbeddingJob{{ItemID: "a-1", DBID: 1, Space: core.EmbeddingSpaceText, ModelKey: core.SwiftTextEmbeddingModelKey}},
		done: make(chan core.EmbeddingJob, 4),
	}
	ctrl := newEmbeddingWiringCtrl(t, q)
	ctrl.pumpEmbeddings()
	select {
	case job := <-q.done:
		if job.ItemID != "a-1" {
			t.Fatalf("回写任务不符: %+v", job)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("嵌入任务未在 2 秒内回写（泵未领取或未续泵）")
	}
}

// TestPumpEmbeddingsRespectsPacePaused 验证 pace 暂停时不领取任何嵌入任务。
func TestPumpEmbeddingsRespectsPacePaused(t *testing.T) {
	q := &fakeEmbeddingQueue{
		jobs: []core.EmbeddingJob{{ItemID: "a-1", DBID: 1, Space: core.EmbeddingSpaceText}},
		done: make(chan core.EmbeddingJob, 4),
	}
	ctrl := newEmbeddingWiringCtrl(t, q)
	monitor := pace.NewMonitor(func() pace.Sample {
		return pace.Sample{Thermal: pace.ThermalNominal, MemoryPressure: pace.MemoryCritical, Focused: true}
	}, time.Hour)
	monitor.PollNow()
	ctrl.paceOverride = monitor
	t.Cleanup(func() { ctrl.paceOverride.Close() })
	ctrl.pumpEmbeddings()
	if got := q.claims(); got != 0 {
		t.Fatalf("pace 暂停时不应领取嵌入任务，实际领取调用 %d 次", got)
	}
	select {
	case job := <-q.done:
		t.Fatalf("pace 暂停时不应有任务完成，实际完成 %+v", job)
	case <-time.After(50 * time.Millisecond):
	}
}
