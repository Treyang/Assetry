package appui

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"assetry/internal/core"
)

type fakeAISummaryBackend struct {
	nextCalls atomic.Int32
}

func (f *fakeAISummaryBackend) NextAISummaryJob() (core.AISummaryJob, bool, error) {
	f.nextCalls.Add(1)
	return core.AISummaryJob{}, false, nil
}

func (f *fakeAISummaryBackend) RunAISummaryJob(_ context.Context, _ core.AISummaryJob) (string, error) {
	return "", nil
}

func (f *fakeAISummaryBackend) CompleteAISummary(_ core.AISummaryJob, _ string, _ error) error {
	return nil
}

func (f *fakeAISummaryBackend) AISummaryContext() (context.Context, context.CancelFunc) {
	return context.Background(), func() {}
}

func (f *fakeAISummaryBackend) ResetInterruptedAISummary() error { return nil }

var _ aiSummaryQueueBackend = (*fakeAISummaryBackend)(nil)

func TestInteractiveLocalGatePausesAISummaryPump(t *testing.T) {
	prevCooldown := aiInteractiveCooldown
	aiInteractiveCooldown = 0
	defer func() { aiInteractiveCooldown = prevCooldown }()
	ctrl, _ := newUITestController(t)
	backend := &fakeAISummaryBackend{}
	ctrl.aiSummaryOverride = backend
	ctrl.aiSummaryDispatch = syncDispatch
	ctrl.appReady = true

	ctrl.pumpAISummary()
	if backend.nextCalls.Load() == 0 {
		t.Fatal("无门控时泵应领取任务（至少调用 Next）")
	}
	backend.nextCalls.Store(0)

	ctrl.beginInteractiveAILocal()
	ctrl.beginInteractiveAILocal()
	if !ctrl.interactiveAILocalActive() {
		t.Fatal("begin 后门控应激活")
	}
	ctrl.pumpAISummary()
	if backend.nextCalls.Load() != 0 {
		t.Fatalf("本地推理进行中应暂停领取新后台任务, next=%d", backend.nextCalls.Load())
	}
	// 嵌套计数：结束一层仍应保持暂停。
	ctrl.endInteractiveAILocal()
	if !ctrl.interactiveAILocalActive() {
		t.Fatal("嵌套计数未归零前门控应保持")
	}
	ctrl.pumpAISummary()
	if backend.nextCalls.Load() != 0 {
		t.Fatal("嵌套门控期间仍不应领取")
	}
	// 全部结束：计数归零，后续泵恢复领取（自动补泵经主线程派发，此处直接泵验证恢复）。
	ctrl.endInteractiveAILocal()
	if ctrl.interactiveAILocalActive() || ctrl.aiInteractiveLocal.Load() != 0 {
		t.Fatalf("门控应完全释放: load=%d", ctrl.aiInteractiveLocal.Load())
	}
	ctrl.pumpAISummary()
	if backend.nextCalls.Load() == 0 {
		t.Fatal("门控释放后泵应恢复领取")
	}
	// 多减不可变负：计数下限钳制在 0。
	ctrl.endInteractiveAILocal()
	if ctrl.aiInteractiveLocal.Load() < 0 {
		t.Fatal("计数不可为负")
	}
}

func TestInteractiveLocalGateCooldownDelaysAISummaryPump(t *testing.T) {
	prevCooldown := aiInteractiveCooldown
	aiInteractiveCooldown = 60 * time.Millisecond
	defer func() { aiInteractiveCooldown = prevCooldown }()

	ctrl, _ := newUITestController(t)
	backend := &fakeAISummaryBackend{}
	ctrl.aiSummaryOverride = backend
	ctrl.aiSummaryDispatch = syncDispatch
	ctrl.appReady = true

	ctrl.beginInteractiveAILocal()
	ctrl.endInteractiveAILocal()

	ctrl.pumpAISummary()
	if backend.nextCalls.Load() != 0 {
		t.Fatalf("冷却期内不应立即领取后台摘要任务, next=%d", backend.nextCalls.Load())
	}

	deadline := time.Now().Add(400 * time.Millisecond)
	for time.Now().Before(deadline) {
		if backend.nextCalls.Load() > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("冷却期结束后应自动恢复泵送后台 AI 摘要队列")
}
