package appui

import (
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
