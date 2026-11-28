package appui

import (
	"testing"
	"time"

	"assetry/internal/core"
)

// captureDeleteBannerTimer 把删除提示定时器替换为手动触发，返回待执行回调列表。
func captureDeleteBannerTimer(t *testing.T) *[]func() {
	t.Helper()
	var pending []func()
	old := deleteBannerTimer
	deleteBannerTimer = func(d time.Duration, fn func()) {
		if d != 3*time.Second {
			t.Errorf("删除提示自动关闭时长应为 3 秒: %v", d)
		}
		pending = append(pending, fn)
	}
	t.Cleanup(func() { deleteBannerTimer = old })
	return &pending
}

// TestDeleteBannerAutoDismissesAfterThreeSeconds 验证删除成功提示三秒后自动消失。
func TestDeleteBannerAutoDismissesAfterThreeSeconds(t *testing.T) {
	pending := captureDeleteBannerTimer(t)
	ctrl, _ := newUITestController(t)
	item := ctrl.store.IngestTextOrURL("删除后自动消失", false)
	if outcome := ctrl.store.DeleteItem(item.ID); outcome != core.DeletePerformed {
		t.Fatalf("删除失败: %v", outcome)
	}
	banner := ctrl.store.MainBannerToast
	if banner == "" {
		t.Fatal("删除成功应有提示条")
	}
	ctrl.scheduleDeleteBannerDismiss()
	if len(*pending) != 1 {
		t.Fatalf("应安排一个自动关闭定时器: %d", len(*pending))
	}
	(*pending)[0]()
	if ctrl.store.MainBannerToast != "" {
		t.Fatalf("三秒后删除成功提示应自动消失: %q", ctrl.store.MainBannerToast)
	}
}

// TestDeleteBannerOldTimerDoesNotDismissNewToast 验证连续删除时旧定时器不误关新提示。
func TestDeleteBannerOldTimerDoesNotDismissNewToast(t *testing.T) {
	pending := captureDeleteBannerTimer(t)
	ctrl, _ := newUITestController(t)

	first := ctrl.store.IngestTextOrURL("第一次删除", false)
	ctrl.store.DeleteItem(first.ID)
	ctrl.scheduleDeleteBannerDismiss()
	firstTimer := (*pending)[0]

	second := ctrl.store.IngestTextOrURL("第二次删除", false)
	ctrl.store.DeleteItem(second.ID)
	secondBanner := ctrl.store.MainBannerToast
	ctrl.scheduleDeleteBannerDismiss()

	// 旧定时器先到期，新提示仍在。
	firstTimer()
	if ctrl.store.MainBannerToast != secondBanner {
		t.Fatalf("旧定时器误关了新删除提示: %q", ctrl.store.MainBannerToast)
	}
	// 新定时器到期，清掉自己的提示。
	(*pending)[1]()
	if ctrl.store.MainBannerToast != "" {
		t.Fatalf("新定时器应关闭新提示: %q", ctrl.store.MainBannerToast)
	}
}

// TestDeleteBannerManualDismissInvalidatesTimer 验证手动关闭后旧定时器不再改动状态。
func TestDeleteBannerManualDismissInvalidatesTimer(t *testing.T) {
	pending := captureDeleteBannerTimer(t)
	ctrl, _ := newUITestController(t)
	item := ctrl.store.IngestTextOrURL("手动关闭", false)
	ctrl.store.DeleteItem(item.ID)
	ctrl.scheduleDeleteBannerDismiss()
	ctrl.dismissBanner()
	if ctrl.store.MainBannerToast != "" {
		t.Fatal("手动关闭应立即清掉提示")
	}
	// 手动关闭后又有新提示（非删除），旧定时器不得动它。
	ctrl.store.MainBannerToast = "其他重要提示"
	(*pending)[0]()
	if ctrl.store.MainBannerToast != "其他重要提示" {
		t.Fatalf("手动关闭后的旧定时器误改了新提示: %q", ctrl.store.MainBannerToast)
	}
}
