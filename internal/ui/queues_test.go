package appui

import (
	"assetry/internal/core"
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

func TestQueueNotifyCoalescerBatchesBurstsAndFlushesOnIdle(t *testing.T) {
	prevInterval := queueNotifyCoalesceInterval
	prevHook := queueNotifyEmitHook
	queueNotifyCoalesceInterval = 80 * time.Millisecond
	defer func() {
		queueNotifyCoalesceInterval = prevInterval
		queueNotifyEmitHook = prevHook
	}()

	var emits atomic.Int32
	var notchCount atomic.Int32
	queueNotifyEmitHook = func(_ *AppController, reason string, invalidateNotch bool) {
		if reason == "thumb" {
			emits.Add(1)
			if invalidateNotch {
				notchCount.Add(1)
			}
		}
	}

	ctrl := &AppController{}
	syncDispatch := func(fn func()) { fn() }

	// 连续突发 50 次 thumb 完成通知
	for i := 0; i < 50; i++ {
		ctrl.scheduleQueueNotify("thumb", syncDispatch, true)
	}
	if got := emits.Load(); got != 1 {
		t.Fatalf("突发 50 次通知期间应只触发 1 次前沿通知，实际 %d", got)
	}

	// 队列空闲时立即冲刷，应补发 1 次尾沿通知
	ctrl.flushQueueNotify("thumb")
	if got := emits.Load(); got != 2 || notchCount.Load() != 2 {
		t.Fatalf("空闲冲刷后总通知数应为 2 (notch=2)，实际 emits=%d notch=%d", got, notchCount.Load())
	}
	// 再次冲刷无待发项，不应多发
	ctrl.flushQueueNotify("thumb")
	if got := emits.Load(); got != 2 {
		t.Fatalf("无待发项时冲刷不应多发，实际 %d", got)
	}
}

type burstAISummaryBackend struct {
	remaining atomic.Int32
}

func (b *burstAISummaryBackend) NextAISummaryJob() (core.AISummaryJob, bool, error) {
	n := b.remaining.Add(-1)
	if n < 0 {
		return core.AISummaryJob{}, false, nil
	}
	return core.AISummaryJob{GroupKey: fmt.Sprintf("g-%d", n), ItemID: fmt.Sprintf("db-%d", n)}, true, nil
}
func (b *burstAISummaryBackend) RunAISummaryJob(_ context.Context, _ core.AISummaryJob) (string, error) {
	return "标题", nil
}
func (b *burstAISummaryBackend) CompleteAISummary(_ core.AISummaryJob, _ string, _ error) error {
	return nil
}
func (b *burstAISummaryBackend) AISummaryContext() (context.Context, context.CancelFunc) {
	return context.Background(), func() {}
}
func (b *burstAISummaryBackend) ResetInterruptedAISummary() error { return nil }

func TestAISummaryQueueNotifyCoalescesAndFlushesOnDrain(t *testing.T) {
	prevInterval := queueNotifyCoalesceInterval
	prevHook := queueNotifyEmitHook
	queueNotifyCoalesceInterval = 200 * time.Millisecond
	defer func() {
		queueNotifyCoalesceInterval = prevInterval
		queueNotifyEmitHook = prevHook
	}()

	var emits atomic.Int32
	queueNotifyEmitHook = func(_ *AppController, reason string, _ bool) {
		if reason == "ai:summary" {
			emits.Add(1)
		}
	}

	ctrl, _ := newUITestController(t)
	backend := &burstAISummaryBackend{}
	backend.remaining.Store(20)
	ctrl.aiSummaryOverride = backend
	ctrl.aiSummaryDispatch = syncDispatch
	ctrl.appReady = true

	ctrl.pumpAISummary()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if backend.remaining.Load() < 0 && ctrl.aiSummaryRunning == 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	got := emits.Load()
	if got < 2 || got > 4 {
		t.Fatalf("20 条 ai:summary 突发完成通知应合并为 2~4 次（前沿+空闲尾沿），实际 %d", got)
	}
}
