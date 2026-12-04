package appui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/bridge"

	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// testMainThread 用单个串行协程模拟桌面端主线程，确保所有 UI 状态读写与 -race 检测完全一致。
type testMainThread struct {
	ch   chan func()
	stop chan struct{}
	done chan struct{}
}

func newTestMainThread(t *testing.T) *testMainThread {
	t.Helper()
	m := &testMainThread{
		ch:   make(chan func(), 128),
		stop: make(chan struct{}),
		done: make(chan struct{}),
	}
	go func() {
		defer close(m.done)
		for {
			select {
			case fn := <-m.ch:
				fn()
			case <-m.stop:
				return
			}
		}
	}()
	t.Cleanup(func() {
		close(m.stop)
		<-m.done
	})
	return m
}

func (m *testMainThread) post(fn func()) {
	select {
	case m.ch <- fn:
	case <-m.stop:
	}
}

func (m *testMainThread) do(fn func()) {
	done := make(chan struct{})
	m.post(func() {
		defer close(done)
		fn()
	})
	<-done
}

// TestViewStateIngestBusyDoesNotConflictWithUndoBanner 验证收容进行中/取消态与删除撤回提示互不冲突。
func TestViewStateIngestBusyDoesNotConflictWithUndoBanner(t *testing.T) {
	ctrl, _ := newUITestController(t)
	item := ctrl.store.IngestTextOrURL("测试撤回与收纳中并存", false)
	if item == nil {
		t.Fatal("前置文本收容失败")
	}
	if outcome := ctrl.store.DeleteItem(item.ID); outcome != core.DeletePerformed {
		t.Fatalf("删除失败: %v", outcome)
	}
	if !ctrl.view.CanUndoFromBanner(ctrl.store) {
		t.Fatal("删除后应允许从提示条撤回")
	}
	origToast := ctrl.view.MainBannerToast

	// 未进入收容中时调用取消标记不应生效。
	ctrl.view.MarkIngestCancelRequested()
	if ctrl.view.IngestCancelRequested {
		t.Fatal("非收纳中状态不应置 IngestCancelRequested")
	}

	// 进入收容中与取消态，绝不破坏删除撤回绑定。
	ctrl.view.SetIngestBusy(true)
	ctrl.view.MarkIngestCancelRequested()
	if !ctrl.view.IngestBusy || !ctrl.view.IngestCancelRequested {
		t.Fatalf("收纳中状态异常: busy=%v cancel=%v", ctrl.view.IngestBusy, ctrl.view.IngestCancelRequested)
	}
	if ctrl.view.MainBannerToast != origToast || !ctrl.view.CanUndoFromBanner(ctrl.store) {
		t.Fatalf("收纳中状态不应影响撤回提示: toast=%q canUndo=%v", ctrl.view.MainBannerToast, ctrl.view.CanUndoFromBanner(ctrl.store))
	}

	// 退出收容中自动复位取消标记，撤回仍可用。
	ctrl.view.SetIngestBusy(false)
	if ctrl.view.IngestBusy || ctrl.view.IngestCancelRequested {
		t.Fatalf("退出收纳中应复位状态: busy=%v cancel=%v", ctrl.view.IngestBusy, ctrl.view.IngestCancelRequested)
	}
	if !ctrl.view.CanUndoFromBanner(ctrl.store) {
		t.Fatal("退出收纳中后撤回提示仍应可用")
	}
}

// TestAsyncIngestFastCompleteDoesNotFlashBusy 验证 300ms 内完成时不显示「收纳中...」，且旧定时器不误触发。
func TestAsyncIngestFastCompleteDoesNotFlashBusy(t *testing.T) {
	ctrl, _ := newUITestController(t)
	mt := newTestMainThread(t)
	ctrl.ingestDispatch = mt.post

	var (
		timerMu      sync.Mutex
		capturedFire func()
		stopped      bool
	)
	ctrl.ingestTimerFn = func(d time.Duration, fn func()) func() {
		if d != 300*time.Millisecond {
			t.Errorf("延迟提示时长应为 300ms，实际 %v", d)
		}
		timerMu.Lock()
		capturedFire = fn
		timerMu.Unlock()
		return func() {
			timerMu.Lock()
			stopped = true
			timerMu.Unlock()
		}
	}

	committed := make(chan struct{}, 1)
	ctrl.ingestBeginFilesFn = func(paths []string, fromNotch bool) (*ingest.IngestBatch, []*ingest.IngestJob, error) {
		batch := ingest.NewIngestBatchForTest(context.Background(), fromNotch, len(paths))
		jobs := make([]*ingest.IngestJob, 0, len(paths))
		for _, p := range paths {
			jobs = append(jobs, &ingest.IngestJob{Batch: batch, SourcePath: p})
		}
		return batch, jobs, nil
	}
	ctrl.ingestRunJobFn = func(job *ingest.IngestJob) (*ingest.PreparedIngest, error) {
		return &ingest.PreparedIngest{Job: job, RelativePath: "files/fast.png"}, nil
	}
	ctrl.ingestCommitFn = func(ctx context.Context, p *ingest.PreparedIngest) (model.AssetItem, ingest.CommitOutcome, error) {
		select {
		case committed <- struct{}{}:
		default:
		}
		return model.AssetItem{ID: "a-fast", Title: "快速素材", Kind: model.AssetKindImage}, ingest.CommitInserted, nil
	}

	mt.do(func() {
		ctrl.ingestFilesFromDialog([]string{"/tmp/fast.png"}, false)
	})

	select {
	case <-committed:
	case <-time.After(2 * time.Second):
		t.Fatal("快速收容未触发提交")
	}

	// 等待批次在主线程收尾。
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var done bool
		mt.do(func() {
			done = len(ctrl.activeIngests) == 0 && ctrl.view.MainBannerToast == "已收容：快速素材"
		})
		if done {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	timerMu.Lock()
	wasStopped := stopped
	fire := capturedFire
	timerMu.Unlock()
	if !wasStopped {
		t.Fatal("快速完成后必须停止 300ms 延迟计时器")
	}

	// 即使旧定时器回调因并发晚到，也不得闪现「收纳中...」。
	if fire != nil {
		fire()
	}
	mt.do(func() {
		if ctrl.view.IngestBusy {
			t.Fatal("快速完成后旧定时器不得误触发收纳中状态")
		}
		if ctrl.view.MainBannerToast != "已收容：快速素材" {
			t.Fatalf("完成汇总文案不符: %q", ctrl.view.MainBannerToast)
		}
	})
}

// TestAsyncIngestSlowShowsBusyBannerNotchLayoutAndCancel 验证超 300ms 显示「收纳中...」与「取消」：
//   - 主窗与刘海均不展示 N/M 计数；
//   - 刘海顶栏「钉 / 主窗 / 切库」不被挤压且互不重叠；
//   - 点击「取消」取消在途任务、清理被拒准备项，批次结束后汇报「已收容 1 项，已放弃 1 项」并关闭收纳中状态。
func TestAsyncIngestSlowShowsBusyBannerNotchLayoutAndCancel(t *testing.T) {
	ctrl, _ := newUITestController(t)
	mt := newTestMainThread(t)
	ctrl.ingestDispatch = mt.post

	// 同时留一条删除撤回提示，验证主窗「收纳中...」与「撤回」互不冲突。
	delItem := ctrl.store.IngestTextOrURL("前置删除项", false)
	ctrl.store.DeleteItem(delItem.ID)

	timerReady := make(chan func(), 1)
	ctrl.ingestTimerFn = func(d time.Duration, fn func()) func() {
		timerReady <- fn
		return func() {}
	}

	var (
		jobCount         atomic.Int32
		discardedCount   atomic.Int32
		storeCancelCalls atomic.Int32
		firstCommitted   = make(chan struct{})
		secondStarted    = make(chan struct{})
		releaseSecond    = make(chan struct{})
	)
	ctrl.ingestCancelAllFn = func() {
		storeCancelCalls.Add(1)
	}
	ctrl.ingestDiscardFn = func(p *ingest.PreparedIngest) error {
		discardedCount.Add(1)
		return nil
	}
	ctrl.ingestBeginFilesFn = func(paths []string, fromNotch bool) (*ingest.IngestBatch, []*ingest.IngestJob, error) {
		batch := ingest.NewIngestBatchForTest(context.Background(), fromNotch, len(paths))
		jobs := make([]*ingest.IngestJob, 0, len(paths))
		for _, p := range paths {
			jobs = append(jobs, &ingest.IngestJob{Batch: batch, SourcePath: p})
		}
		return batch, jobs, nil
	}
	ctrl.ingestRunJobFn = func(job *ingest.IngestJob) (*ingest.PreparedIngest, error) {
		if strings.HasSuffix(job.SourcePath, "first.png") {
			return &ingest.PreparedIngest{Job: job, RelativePath: "files/first.png"}, nil
		}
		jobCount.Add(1)
		close(secondStarted)
		select {
		case <-job.Batch.Ctx().Done():
			<-releaseSecond
			return &ingest.PreparedIngest{Job: job, RelativePath: "files/second.png"}, context.Canceled
		case <-releaseSecond:
			return &ingest.PreparedIngest{Job: job, RelativePath: "files/second.png"}, nil
		}
	}
	ctrl.ingestCommitFn = func(ctx context.Context, p *ingest.PreparedIngest) (model.AssetItem, ingest.CommitOutcome, error) {
		if ctx.Err() != nil {
			return model.AssetItem{}, ingest.CommitRejected, ctx.Err()
		}
		if strings.HasSuffix(p.RelativePath, "first.png") {
			close(firstCommitted)
		}
		return model.AssetItem{ID: "a-first", Title: "首张大图", Kind: model.AssetKindImage}, ingest.CommitInserted, nil
	}

	mt.do(func() {
		ctrl.view.ExpandNotch(ctrl.store)
		ctrl.startFileIngest([]string{"/tmp/first.png", "/tmp/second.png"}, false)
	})

	// 等第 1 条提交完成且第 2 条进入慢盘写盘阻塞。
	select {
	case <-firstCommitted:
	case <-time.After(2 * time.Second):
		t.Fatal("第 1 条任务未完成提交")
	}
	select {
	case <-secondStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("第 2 条任务未进入后台准备")
	}

	// 手动触发 300ms 延迟计时器。
	fire := <-timerReady
	fire()

	// 在主线程校验主窗与刘海的渲染与布局。
	mt.do(func() {
		if !ctrl.view.IngestBusy {
			t.Fatal("超过 300ms 后应进入 IngestBusy")
		}

		// 1. 主窗呈现：收纳中... + 取消 + 撤回并存，绝无 1/2 计数。
		mainTester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
		mainTester.Frame()
		if _, ok := mainTester.Find("收纳中..."); !ok {
			t.Fatal("主窗提示条缺少「收纳中...」")
		}
		if _, ok := mainTester.Find("取消"); !ok {
			t.Fatal("主窗提示条缺少「取消」按钮")
		}
		if _, ok := mainTester.Find("撤回"); !ok {
			t.Fatal("主窗删除撤回按钮不应被收纳中提示吞掉")
		}
		for _, info := range mainTester.AccessAll() {
			if strings.Contains(info.Name, "1/2") || strings.Contains(info.Name, "2/2") || strings.Contains(info.Name, "0/2") {
				t.Fatalf("主窗收纳中提示禁止出现 N/M 计数: %q", info.Name)
			}
		}

		// 2. 刘海展开态呈现：收纳中... + 取消，且右侧「钉 / 主窗 / 切库」不被挤压。
		notchTester := ui.NewTester(ctrl.renderNotchView, NotchCanvasWidth, NotchCanvasHeight)
		notchTester.Frame()
		busyRect, ok := notchTester.Find("收纳中...")
		if !ok {
			t.Fatal("刘海顶栏缺少「收纳中...」")
		}
		cancelRect, ok := notchTester.Find("取消")
		if !ok {
			t.Fatal("刘海顶栏缺少「取消」按钮")
		}
		pinRect, ok := notchTester.Find("钉")
		if !ok {
			t.Fatal("刘海顶栏缺少「钉」按钮")
		}
		mainBtnRect, ok := notchTester.Find("主窗")
		if !ok {
			t.Fatal("刘海顶栏缺少「主窗」按钮")
		}
		libRect, ok := notchTester.Find("切库")
		if !ok {
			t.Fatal("刘海顶栏缺少「切库」按钮")
		}
		totalW := NotchExpandedWidth + NotchEarRadius*2
		innerLeft := (float32(NotchCanvasWidth)-totalW)/2 + NotchEarRadius
		innerRight := (float32(NotchCanvasWidth)+totalW)/2 - NotchEarRadius
		for _, b := range []struct {
			name string
			r    ui.Rect
		}{
			{"收纳中...", busyRect},
			{"取消", cancelRect},
			{"钉", pinRect},
			{"主窗", mainBtnRect},
			{"切库", libRect},
		} {
			if b.r.W <= 0 || b.r.H <= 0 || b.r.H > 24 {
				t.Errorf("刘海顶栏元素 %q 尺寸异常: %+v", b.name, b.r)
			}
			if b.r.X < innerLeft || b.r.X+b.r.W > innerRight {
				t.Errorf("刘海顶栏元素 %q 超出内边距 [%.1f, %.1f]: %+v", b.name, innerLeft, innerRight, b.r)
			}
		}
		if cancelRect.X+cancelRect.W > pinRect.X {
			t.Errorf("刘海「取消」按钮压住「钉」按钮: cancel=%+v pin=%+v", cancelRect, pinRect)
		}
		if pinRect.X+pinRect.W > mainBtnRect.X || mainBtnRect.X+mainBtnRect.W > libRect.X {
			t.Errorf("刘海右侧三按钮重叠: pin=%+v main=%+v lib=%+v", pinRect, mainBtnRect, libRect)
		}

		// 点击刘海「取消」按钮，触发取消。
		if err := notchTester.Click("取消"); err != nil {
			t.Fatalf("点击刘海「取消」失败: %v", err)
		}
		if !ctrl.view.IngestCancelRequested {
			t.Fatal("点击取消后应标记 IngestCancelRequested")
		}
	})

	if storeCancelCalls.Load() == 0 {
		t.Fatal("点击取消后必须通知 store.CancelAllIngest")
	}

	// 放行第 2 条退出并等待批次结束。
	close(releaseSecond)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var finished bool
		mt.do(func() {
			finished = len(ctrl.activeIngests) == 0 && !ctrl.view.IngestBusy
		})
		if finished {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	mt.do(func() {
		if ctrl.view.IngestBusy || ctrl.view.IngestCancelRequested {
			t.Fatalf("批次结束后应关闭收纳中与取消态: busy=%v cancel=%v", ctrl.view.IngestBusy, ctrl.view.IngestCancelRequested)
		}
		want := "已收容 1 项，已放弃 1 项"
		if ctrl.view.MainBannerToast != want {
			t.Fatalf("取消后汇总文案不符: want %q got %q", want, ctrl.view.MainBannerToast)
		}
	})
	if discardedCount.Load() != 1 {
		t.Fatalf("被取消任务返回的 prep 应清理 1 次，实际 %d", discardedCount.Load())
	}
}

// TestAsyncIngestOrganizeEditorKeepsFocusAndCommitOutcomes 验证：
//  1. 刘海整理小条正在编辑标签/备注时，后续后台收容完成不抢夺焦点、不替换 OrganizeItemID；
//  2. CommitAlreadyIndexed 不调用 DiscardPreparedIngest，CommitRejected 必须调用 DiscardPreparedIngest。
func TestAsyncIngestOrganizeEditorKeepsFocusAndCommitOutcomes(t *testing.T) {
	ctrl, _ := newUITestController(t)
	mt := newTestMainThread(t)
	ctrl.ingestDispatch = mt.post
	ctrl.ingestTimerFn = func(time.Duration, func()) func() { return func() {} }

	var (
		discardPaths []string
		discardMu    sync.Mutex
	)
	ctrl.ingestDiscardFn = func(p *ingest.PreparedIngest) error {
		discardMu.Lock()
		discardPaths = append(discardPaths, p.RelativePath)
		discardMu.Unlock()
		return nil
	}
	ctrl.ingestBeginFilesFn = func(paths []string, fromNotch bool) (*ingest.IngestBatch, []*ingest.IngestJob, error) {
		batch := ingest.NewIngestBatchForTest(context.Background(), fromNotch, len(paths))
		jobs := make([]*ingest.IngestJob, 0, len(paths))
		for _, p := range paths {
			jobs = append(jobs, &ingest.IngestJob{Batch: batch, SourcePath: p})
		}
		return batch, jobs, nil
	}
	ctrl.ingestRunJobFn = func(job *ingest.IngestJob) (*ingest.PreparedIngest, error) {
		return &ingest.PreparedIngest{Job: job, RelativePath: job.SourcePath}, nil
	}
	ctrl.ingestCommitFn = func(ctx context.Context, p *ingest.PreparedIngest) (model.AssetItem, ingest.CommitOutcome, error) {
		switch p.RelativePath {
		case "ok.png":
			return model.AssetItem{ID: "a-second", Title: "第二张图", Kind: model.AssetKindImage}, ingest.CommitInserted, nil
		case "in-place.png":
			return model.AssetItem{}, ingest.CommitAlreadyIndexed, nil
		default:
			return model.AssetItem{}, ingest.CommitRejected, errors.New("库已切换")
		}
	}

	mt.do(func() {
		// 模拟用户正在刘海整理小条编辑 a-editing 的标签。
		ctrl.view.NotchState = NotchPresentationState{Kind: NotchOrganizeToast, OrganizeItemID: "a-editing"}
		ctrl.organizeEditor = organizeEditorTag
		ctrl.startFileIngest([]string{"ok.png", "in-place.png", "rejected.png"}, true)
	})

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var done bool
		mt.do(func() { done = len(ctrl.activeIngests) == 0 })
		if done {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	mt.do(func() {
		if ctrl.view.NotchState.Kind != NotchOrganizeToast || ctrl.view.NotchState.OrganizeItemID != "a-editing" {
			t.Fatalf("整理小条编辑中不得切换 OrganizeItemID: %+v", ctrl.view.NotchState)
		}
		if ctrl.organizeEditor != organizeEditorTag {
			t.Fatalf("整理小条编辑态不得被打断: %v", ctrl.organizeEditor)
		}
	})

	discardMu.Lock()
	gotDiscards := append([]string(nil), discardPaths...)
	discardMu.Unlock()
	if len(gotDiscards) != 1 || gotDiscards[0] != "rejected.png" {
		t.Fatalf("仅被拒条目应清理，in_place 已在库绝不能清理: got %v", gotDiscards)
	}
}

// TestQuitInterceptionAndConfirmation 验证退出拦截四大场景：
//  1. SessionEnding=true 不弹窗、不 PreventDefault、立刻同步取消与关库（不等 1 秒清理）；
//  2. 有在途任务且选「继续收容」：PreventDefault、绝不置 quitting=true（关窗仍隐藏）、重入不重复弹窗；
//  3. 有在途任务且选「退出」：确认后置 quitConfirmed 并只触发一次 Quit，二次进入放行并等清理与关库；
//  4. 无在途任务：直接放行不弹窗。
func TestQuitInterceptionAndConfirmation(t *testing.T) {
	t.Run("SessionEnding直退不弹窗", func(t *testing.T) {
		ctrl, _ := newUITestController(t)
		var order []string
		ctrl.ingestInFlightFn = func() int { return 3 }
		ctrl.confirmQuitFn = func(int) bool {
			t.Error("SessionEnding=true 不得弹出退出确认框")
			return false
		}
		ctrl.ingestCancelAllFn = func() { order = append(order, "cancel") }
		ctrl.ingestWaitCleanupFn = func(time.Duration) int {
			order = append(order, "wait")
			return 0
		}
		ctrl.ingestStoreCloseFn = func() { order = append(order, "close") }

		ev := &mygo.QuitEvent{SessionEnding: true}
		ctrl.handleBeforeQuit(ev)

		if ev.DefaultPrevented() {
			t.Fatal("SessionEnding=true 不可调用 PreventDefault")
		}
		if !ctrl.quitting {
			t.Fatal("SessionEnding=true 必须立即置 quitting=true")
		}
		if strings.Join(order, ",") != "cancel,close" {
			t.Fatalf("SessionEnding 清理顺序不符（应立刻取消并关库且不等待）: %v", order)
		}
	})

	t.Run("继续收容保持quitting为false且防重入重复弹窗", func(t *testing.T) {
		ctrl, _ := newUITestController(t)
		mt := newTestMainThread(t)
		ctrl.ingestDispatch = mt.post

		var (
			promptCalls atomic.Int32
			promptSeen  = make(chan int, 2)
			allowReply  = make(chan struct{})
			quitCalls   atomic.Int32
			closeCalls  atomic.Int32
		)
		ctrl.ingestInFlightFn = func() int { return 2 }
		ctrl.confirmQuitFn = func(inFlight int) bool {
			promptCalls.Add(1)
			promptSeen <- inFlight
			<-allowReply
			return false // 用户选择「继续收容」
		}
		ctrl.appQuitFn = func() { quitCalls.Add(1) }
		ctrl.ingestStoreCloseFn = func() { closeCalls.Add(1) }

		ev1 := &mygo.QuitEvent{}
		mt.do(func() {
			ctrl.handleBeforeQuit(ev1)
		})
		if !ev1.DefaultPrevented() {
			t.Fatal("有在途任务时必须 PreventDefault")
		}

		// 等待弹窗确实打开后，再重入触发第二次退出请求，验证不重复弹窗。
		gotCount := <-promptSeen
		if gotCount != 2 {
			t.Fatalf("确认框在途数量不符: want 2 got %d", gotCount)
		}

		ev2 := &mygo.QuitEvent{}
		mt.do(func() {
			if ctrl.quitting {
				t.Fatal("确认弹窗期间绝不可置 quitting=true（否则关窗会被直接销毁而非隐藏）")
			}
			ctrl.handleBeforeQuit(ev2)
		})
		if !ev2.DefaultPrevented() {
			t.Fatal("弹窗期间重入也必须 PreventDefault")
		}

		close(allowReply)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			var open bool
			mt.do(func() { open = ctrl.quitPromptOpen })
			if !open {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}

		mt.do(func() {
			if ctrl.quitting || ctrl.quitConfirmed {
				t.Fatalf("选择继续收容后 quitting=%v quitConfirmed=%v 必须均为 false", ctrl.quitting, ctrl.quitConfirmed)
			}
		})
		if promptCalls.Load() != 1 {
			t.Fatalf("重入不得重复弹窗，实际弹窗次数 %d", promptCalls.Load())
		}
		if quitCalls.Load() != 0 || closeCalls.Load() != 0 {
			t.Fatalf("选择继续收容后不得触发 Quit 或 Close: quit=%d close=%d", quitCalls.Load(), closeCalls.Load())
		}
	})

	t.Run("确认退出只触发一次Quit并按序等待清理后关库", func(t *testing.T) {
		ctrl, _ := newUITestController(t)
		mt := newTestMainThread(t)
		ctrl.ingestDispatch = mt.post

		var (
			order       []string
			orderMu     sync.Mutex
			promptCalls atomic.Int32
			quitCalls   atomic.Int32
			secondQuit  = make(chan *mygo.QuitEvent, 1)
		)
		record := func(step string) {
			orderMu.Lock()
			order = append(order, step)
			orderMu.Unlock()
		}

		ctrl.ingestInFlightFn = func() int { return 4 }
		ctrl.confirmQuitFn = func(inFlight int) bool {
			promptCalls.Add(1)
			return true // 用户点击「退出」
		}
		ctrl.appQuitFn = func() {
			quitCalls.Add(1)
			// 模拟 mygo.App.Quit() 再次派发 OnBeforeQuit
			ev := &mygo.QuitEvent{}
			ctrl.handleBeforeQuit(ev)
			secondQuit <- ev
		}
		ctrl.ingestCancelAllFn = func() { record("cancel") }
		ctrl.ingestWaitCleanupFn = func(timeout time.Duration) int {
			if timeout != time.Second {
				t.Errorf("退出清理等待上限应为 1s，实际 %v", timeout)
			}
			record("wait")
			return 0
		}
		ctrl.ingestStoreCloseFn = func() { record("close") }

		ev1 := &mygo.QuitEvent{}
		mt.do(func() {
			ctrl.handleBeforeQuit(ev1)
		})
		if !ev1.DefaultPrevented() {
			t.Fatal("首次退出有在途任务时应 PreventDefault")
		}

		var ev2 *mygo.QuitEvent
		select {
		case ev2 = <-secondQuit:
		case <-time.After(2 * time.Second):
			t.Fatal("用户确认退出后未触发第二次退出放行")
		}
		if ev2.DefaultPrevented() {
			t.Fatal("用户已确认退出，第二次 OnBeforeQuit 不得再拦截")
		}
		if promptCalls.Load() != 1 {
			t.Fatalf("应只弹窗 1 次，实际 %d", promptCalls.Load())
		}
		if quitCalls.Load() != 1 {
			t.Fatalf("应只触发 1 次 App.Quit，实际 %d", quitCalls.Load())
		}

		orderMu.Lock()
		gotOrder := strings.Join(order, ",")
		orderMu.Unlock()
		if gotOrder != "cancel,wait,close" {
			t.Fatalf("确认退出清理顺序不符: want cancel,wait,close got %s", gotOrder)
		}
		mt.do(func() {
			if !ctrl.quitting {
				t.Fatal("放行退出后 quitting 应为 true")
			}
		})
	})
}

// TestBridgeClipImageTwoPhaseAndPhaseStorageTimeout 验证 B8 右键收图两段式：
//   - 阶段 0 只读不置 started=true；
//   - 阶段 1 在 handler 协程切到 PhaseStorage 执行 PrepareExternalImage；
//   - 阶段 1 超时取消时可被外层撤销并清理磁盘副本，绝不提交；
//   - 阶段 2 提交成功时写入并刷新，提交失败时清理磁盘副本。
func TestBridgeClipImageTwoPhaseAndPhaseStorageTimeout(t *testing.T) {
	t.Run("正常两段式与PhaseStorage标记", func(t *testing.T) {
		ctrl, _ := newUITestController(t)
		var mainCalls atomic.Int32
		ctrl.bridge.dispatch = func(fn func()) {
			mainCalls.Add(1)
			fn()
		}

		var (
			phaseDuringPrepare bridge.CallPhase
			startedAtStage0    bool
			refreshed          atomic.Int32
		)
		backend := &bridgeBackend{ctrl: ctrl}
		call := bridge.NewCall()
		ctrl.bridge.ingestHooks = &bridgeIngestHooks{
			beginImageTicket: func(ctx context.Context) (*ingest.IngestTicket, error) {
				startedAtStage0 = call.Started()
				return &ingest.IngestTicket{Gen: 1}, nil
			},
			prepareImage: func(ctx context.Context, ticket *ingest.IngestTicket, in model.ExternalClipInput) (*ingest.PreparedIngest, error) {
				phaseDuringPrepare = call.Phase()
				return &ingest.PreparedIngest{Ticket: ticket, RelativePath: "files/clip.png"}, nil
			},
			commitImage: func(ctx context.Context, prep *ingest.PreparedIngest) (model.AssetItem, error) {
				return model.AssetItem{ID: "a-clip-1", Title: "网页图"}, nil
			},
			onAfterBridgeWrite: func() {
				refreshed.Add(1)
			},
		}

		id, err := backend.Clip(call, bridge.ClipRequest{
			Kind:       "image",
			FileName:   "clip.png",
			ImageBytes: testPNGBytes(),
		})
		if err != nil {
			t.Fatalf("B8 图片收容失败: %v", err)
		}
		if id != "a-clip-1" {
			t.Fatalf("返回 itemID 不符: %q", id)
		}
		if startedAtStage0 {
			t.Fatal("阶段 0 只读取票绝不能提前置 call.Started=true")
		}
		if phaseDuringPrepare != bridge.PhaseStorage {
			t.Fatalf("阶段 1 写盘准备期间应处于 PhaseStorage，实际 %v", phaseDuringPrepare)
		}
		if call.Phase() != bridge.PhaseMainThread {
			t.Fatalf("进入阶段 2 提交后应切回 PhaseMainThread，实际 %v", call.Phase())
		}
		if mainCalls.Load() != 2 {
			t.Fatalf("应仅经历阶段 0 取票 + 阶段 2 提交两次主线程派发，实际 %d", mainCalls.Load())
		}
		if refreshed.Load() != 1 {
			t.Fatalf("提交成功后应刷新界面 1 次，实际 %d", refreshed.Load())
		}
	})

	t.Run("PhaseStorage期间外层超时取消并清理残留", func(t *testing.T) {
		ctrl, _ := newUITestController(t)
		ctrl.bridge.dispatch = func(fn func()) { fn() }

		var (
			enteredStorage = make(chan struct{})
			releaseStorage = make(chan struct{})
			discarded      atomic.Int32
			committed      atomic.Int32
		)
		backend := &bridgeBackend{ctrl: ctrl}
		call := bridge.NewCall()
		ctrl.bridge.ingestHooks = &bridgeIngestHooks{
			beginImageTicket: func(ctx context.Context) (*ingest.IngestTicket, error) {
				return &ingest.IngestTicket{Gen: 1}, nil
			},
			prepareImage: func(ctx context.Context, ticket *ingest.IngestTicket, in model.ExternalClipInput) (*ingest.PreparedIngest, error) {
				close(enteredStorage)
				<-releaseStorage
				return &ingest.PreparedIngest{Ticket: ticket, RelativePath: "files/orphan.png"}, nil
			},
			commitImage: func(ctx context.Context, prep *ingest.PreparedIngest) (model.AssetItem, error) {
				committed.Add(1)
				return model.AssetItem{ID: "should-not-commit"}, nil
			},
			discardPrepared: func(prep *ingest.PreparedIngest) error {
				discarded.Add(1)
				return nil
			},
		}

		errCh := make(chan error, 1)
		go func() {
			_, err := backend.Clip(call, bridge.ClipRequest{
				Kind:       "image",
				FileName:   "slow.png",
				ImageBytes: testPNGBytes(),
			})
			errCh <- err
		}()

		<-enteredStorage
		if call.Phase() != bridge.PhaseStorage {
			t.Fatalf("写盘阻塞期间阶段应为 PhaseStorage，实际 %v", call.Phase())
		}
		// 关键不变式：阶段 0 未占 started，外层超时调用 Cancel() 必须成功返回 true！
		if !call.Cancel() {
			t.Fatal("PhaseStorage 期间 call.Cancel() 必须返回 true")
		}
		close(releaseStorage)

		err := <-errCh
		var bridgeErr *bridge.Error
		if !errors.As(err, &bridgeErr) || bridgeErr.Code != "storage_write_timeout" {
			t.Fatalf("应返回 storage_write_timeout，实际 %v", err)
		}
		if committed.Load() != 0 {
			t.Fatal("外层超时取消后绝不可进入 CommitExternalImage")
		}
		if discarded.Load() != 1 {
			t.Fatalf("取消后必须在后台清理落位文件 1 次，实际 %d", discarded.Load())
		}
	})
}

// TestBridgeSyncBookmarksTwoPhasePerItemIsolation 验证 B7 X 书签两段式：
//   - 入口 MarkStarted；
//   - 阶段 0 去重后，已存在图片不写盘，新图片在 handler 协程 PrepareExternalSyncImage；
//   - 撞唯一索引返回 skipped 时清理预落位文件；
//   - 单条提交超时撤销且清理预落位文件，计 Failed 且提示本次未写入；
//   - 批结束后异步合并刷新界面一次。
func TestBridgeSyncBookmarksTwoPhasePerItemIsolation(t *testing.T) {
	ctrl, _ := newUITestController(t)
	mt := newTestMainThread(t)
	ctrl.ingestDispatch = mt.post
	gate := &mainThreadGate{release: make(chan struct{}), started: make(chan struct{}, 16)}
	gate.open()
	ctrl.bridge.dispatch = gate.dispatch

	var (
		preparedIDs  []string
		discardedIDs []string
		mu           sync.Mutex
		refreshed    atomic.Int32
		itemCommitN  atomic.Int32
	)
	ctrl.bridge.ingestHooks = &bridgeIngestHooks{
		beginImageTicket: func(ctx context.Context) (*ingest.IngestTicket, error) {
			return &ingest.IngestTicket{Gen: 1}, nil
		},
		lookupExternal: func(ctx context.Context, source string, externalIDs []string) (map[string]model.ExternalExistingState, error) {
			return map[string]model.ExternalExistingState{
				"existing#0": {Exists: true},
			}, nil
		},
		prepareSyncImage: func(ctx context.Context, ticket *ingest.IngestTicket, item model.ExternalSyncItem) (*ingest.PreparedIngest, error) {
			mu.Lock()
			preparedIDs = append(preparedIDs, item.ExternalID)
			mu.Unlock()
			// 在准备第 3 条（timeout#0）时关闭主线程闸门，模拟提交主线程超时。
			if item.ExternalID == "timeout#0" {
				gate.close()
			}
			return &ingest.PreparedIngest{Ticket: ticket, ExternalID: item.ExternalID, RelativePath: "files/" + item.ExternalID + ".png"}, nil
		},
		syncOneBookmark: func(ctx context.Context, batch model.ExternalSyncBatch, item model.ExternalSyncItem, prep *ingest.PreparedIngest) (string, error) {
			itemCommitN.Add(1)
			switch item.ExternalID {
			case "existing#0":
				return "updated", nil
			case "new-ok#0":
				return "inserted", nil
			case "race-skip#0":
				return "skipped", nil
			default:
				return "inserted", nil
			}
		},
		discardPrepared: func(prep *ingest.PreparedIngest) error {
			mu.Lock()
			discardedIDs = append(discardedIDs, prep.ExternalID)
			mu.Unlock()
			return nil
		},
		onAfterBridgeWrite: func() {
			refreshed.Add(1)
		},
	}

	batchCtx, cancel := context.WithTimeout(context.Background(), 220*time.Millisecond)
	defer cancel()

	backend := &bridgeBackend{ctrl: ctrl}
	call := bridge.NewCall()
	res, err := backend.SyncBookmarks(call, bridge.SyncBatch{
		Source: "x_bookmark",
		Ctx:    batchCtx,
		Items: []bridge.SyncItem{
			{ExternalID: "existing#0", Kind: "image", ImageBytes: testPNGBytes(), Image: &bridge.SyncImage{Filename: "e.png"}},
			{ExternalID: "new-ok#0", Kind: "image", ImageBytes: testPNGBytes(), Image: &bridge.SyncImage{Filename: "n.png"}},
			{ExternalID: "race-skip#0", Kind: "image", ImageBytes: testPNGBytes(), Image: &bridge.SyncImage{Filename: "r.png"}},
			{ExternalID: "timeout#0", Kind: "image", ImageBytes: testPNGBytes(), Image: &bridge.SyncImage{Filename: "t.png"}},
		},
	})
	if err != nil {
		t.Fatalf("SyncBookmarks 不应返回顶层错误: %v", err)
	}
	if !call.Started() {
		t.Fatal("SyncBookmarks 入口必须调用 call.MarkStarted()")
	}
	if res.Inserted != 1 || res.Updated != 1 || res.Skipped != 1 || res.Failed != 1 {
		t.Fatalf("汇总计数不符: %+v", res)
	}
	if len(res.Errors) != 1 || res.Errors[0].ExternalID != "timeout#0" || !strings.Contains(res.Errors[0].Message, "本次未写入") {
		t.Fatalf("超时条目失败信息不符: %+v", res.Errors)
	}

	// 放开闸门，验证被取消的 timeout#0 提交闭包绝不会再执行，且批末只合并刷新一次界面。
	gate.open()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && refreshed.Load() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	if itemCommitN.Load() != 3 {
		t.Fatalf("超时撤销的第 4 条绝不能执行提交，实际提交次数 %d", itemCommitN.Load())
	}
	if refreshed.Load() != 1 {
		t.Fatalf("整批结束应合并刷新界面 1 次，实际 %d", refreshed.Load())
	}

	mu.Lock()
	gotPrep := strings.Join(preparedIDs, ",")
	gotDiscard := strings.Join(discardedIDs, ",")
	mu.Unlock()
	if gotPrep != "new-ok#0,race-skip#0,timeout#0" {
		t.Fatalf("已存在图片不应写盘，实际写盘列表: %q", gotPrep)
	}
	if gotDiscard != "race-skip#0,timeout#0" {
		t.Fatalf("skipped 与超时撤销的新图均须清理，实际清理列表: %q", gotDiscard)
	}
}

// TestAppControllerRealEndToEndAsyncFileIngest 验证合流后不依赖测试钩子的真实异步收容闭环：
// 真实 AppController + 真实 LibraryStore + 真实文件复制/in_place 索引 + 真实 SQLite 提交。
func TestAppControllerRealEndToEndAsyncFileIngest(t *testing.T) {
	ctrl, libDir := newUITestController(t)
	mt := newTestMainThread(t)
	ctrl.ingestDispatch = mt.post
	ctrl.ingestTimerFn = func(d time.Duration, fn func()) func() {
		return func() {}
	}

	// 1. 库外真实文件（managed）
	extDir := t.TempDir()
	extPath := filepath.Join(extDir, "hello-async.txt")
	if err := os.WriteFile(extPath, []byte("异步收容真盘落库内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 2. 库内真实文件（in_place）
	inPlacePath := filepath.Join(libDir, "local-note.md")
	if err := os.WriteFile(inPlacePath, []byte("# 原地索引标题\n正文内容"), 0o644); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	mt.post(func() {
		ctrl.startFileIngest([]string{extPath, inPlacePath}, false)
		close(done)
	})
	<-done

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var inFlight int
		var count int
		chk := make(chan struct{})
		mt.post(func() {
			inFlight = ctrl.inFlightIngestCount()
			count = len(ctrl.store.Items())
			close(chk)
		})
		<-chk
		if inFlight == 0 && count == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	var items []model.AssetItem
	var busy bool
	chk := make(chan struct{})
	mt.post(func() {
		items = ctrl.store.Items()
		busy = ctrl.view.IngestBusy
		close(chk)
	})
	<-chk

	if busy {
		t.Fatal("收容完成后 IngestBusy 应恢复为 false")
	}
	if len(items) != 2 {
		t.Fatalf("应入库 2 条真实资产，实际 %d", len(items))
	}
	if ctrl.store.InFlightIngestCount() != 0 {
		t.Fatalf("完成后在途计数应归 0，实际 %d", ctrl.store.InFlightIngestCount())
	}
	if hits := ctrl.store.FilterItems(model.ItemQuery{Text: "真盘落库"}); len(hits) != 1 {
		t.Fatalf("异步收容文本应已建 FTS 索引，实际命中 %d", len(hits))
	}
	if tmpEntries, err := os.ReadDir(filepath.Join(libDir, ".assetry", "tmp")); err == nil && len(tmpEntries) != 0 {
		t.Fatalf(".assetry/tmp 不应有残留文件: %+v", tmpEntries)
	}
}

// TestQuitConfirmationCancelThenRetryStillPromptsAndConsumesToken 验证阻塞项 3 修复：
//   - 首次选择「继续收容」后，后续再次按 Cmd+Q 仍会弹出二次确认；
//   - 选择「退出」触发步骤 3 消费 quitConfirmed 后，即使新发起收容也绝不绕过确认。
func TestQuitConfirmationCancelThenRetryStillPromptsAndConsumesToken(t *testing.T) {
	ctrl, _ := newUITestController(t)
	mt := newTestMainThread(t)
	ctrl.ingestDispatch = mt.post
	ctrl.ingestInFlightFn = func() int { return 2 }

	var prompts atomic.Int32
	var appQuits atomic.Int32
	allowQuit := false
	ctrl.confirmQuitFn = func(n int) bool {
		prompts.Add(1)
		return allowQuit
	}
	ctrl.appQuitFn = func() {
		appQuits.Add(1)
		mt.post(func() {
			ctrl.handleBeforeQuit(&mygo.QuitEvent{})
		})
	}

	// 1. 第一次 Cmd+Q：用户选「继续收容」，quitting 仍为 false，不调用 appQuitFn
	mt.do(func() {
		ctrl.handleBeforeQuit(&mygo.QuitEvent{})
	})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var open bool
		mt.do(func() { open = ctrl.quitPromptOpen })
		if !open && prompts.Load() == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	mt.do(func() {
		if ctrl.quitting || ctrl.quitConfirmed {
			t.Fatalf("选择继续收容后不应置 quitting/quitConfirmed: quitting=%v confirmed=%v", ctrl.quitting, ctrl.quitConfirmed)
		}
	})

	// 2. 第二次 Cmd+Q：依然弹窗；本次用户选「退出」
	allowQuit = true
	mt.do(func() {
		ctrl.handleBeforeQuit(&mygo.QuitEvent{})
	})
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && appQuits.Load() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	if prompts.Load() != 2 || appQuits.Load() != 1 {
		t.Fatalf("取消退出后再次退出必须重新弹窗: prompts=%d quits=%d", prompts.Load(), appQuits.Load())
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var done bool
		mt.do(func() { done = ctrl.quitting && !ctrl.quitConfirmed })
		if done {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	mt.do(func() {
		if ctrl.quitConfirmed {
			t.Fatal("步骤 3 放行时必须消费重置 quitConfirmed")
		}
	})
}

// TestDiscardFailureNotSilentlySwallowed 验证阻塞项 4 修复：清理失败不再静默吞错。
func TestDiscardFailureNotSilentlySwallowed(t *testing.T) {
	ctrl, _ := newUITestController(t)
	mt := newTestMainThread(t)
	ctrl.ingestDispatch = mt.post
	ctrl.bridge.dispatch = mt.do

	var reported atomic.Int32
	ctrl.bridge.ingestHooks = &bridgeIngestHooks{
		beginImageTicket: func(ctx context.Context) (*ingest.IngestTicket, error) {
			return &ingest.IngestTicket{Gen: 1}, nil
		},
		prepareImage: func(ctx context.Context, ticket *ingest.IngestTicket, in model.ExternalClipInput) (*ingest.PreparedIngest, error) {
			return &ingest.PreparedIngest{Ticket: ticket, RelativePath: "files/stuck.png"}, nil
		},
		commitImage: func(ctx context.Context, prep *ingest.PreparedIngest) (model.AssetItem, error) {
			return model.AssetItem{}, errors.New("模拟提交失败")
		},
		discardPrepared: func(prep *ingest.PreparedIngest) error {
			reported.Add(1)
			return errors.New("清理残留文件失败（残留文件: /tmp/stuck.png）")
		},
	}

	backend := &bridgeBackend{ctrl: ctrl}
	_, err := backend.Clip(bridge.NewCall(), bridge.ClipRequest{
		Kind:       "image",
		FileName:   "stuck.png",
		ImageBytes: testPNGBytes(),
	})
	if err == nil || !strings.Contains(err.Error(), "残留文件") {
		t.Fatalf("清理失败错误必须如实合并返回给调用方，实际 %v", err)
	}
	if reported.Load() != 1 {
		t.Fatalf("应调用清理 1 次，实际 %d", reported.Load())
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var toast string
		mt.do(func() { toast = ctrl.view.MainBannerToast })
		if strings.Contains(toast, "残留文件") {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("主窗提示条必须收到残留清理失败提示")
}

// TestAsyncIngestConcurrentTwoWorkersWithinBatch 验证同一批多个文件并发 2 worker：
// 第 1 个文件阻塞在写盘阶段时，第 2 个文件仍可并发完成并提交。
func TestAsyncIngestConcurrentTwoWorkersWithinBatch(t *testing.T) {
	ctrl, _ := newUITestController(t)
	mt := newTestMainThread(t)
	ctrl.ingestDispatch = mt.post
	ctrl.ingestTimerFn = func(d time.Duration, fn func()) func() { return func() {} }

	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	secondCommitted := make(chan struct{})

	ctrl.ingestBeginFilesFn = func(paths []string, fromNotch bool) (*ingest.IngestBatch, []*ingest.IngestJob, error) {
		batch := ingest.NewIngestBatchForTest(context.Background(), fromNotch, len(paths))
		jobs := make([]*ingest.IngestJob, 0, len(paths))
		for _, p := range paths {
			jobs = append(jobs, &ingest.IngestJob{Batch: batch, SourcePath: p})
		}
		return batch, jobs, nil
	}
	ctrl.ingestRunJobFn = func(job *ingest.IngestJob) (*ingest.PreparedIngest, error) {
		if strings.HasSuffix(job.SourcePath, "first.bin") {
			close(firstStarted)
			<-releaseFirst
		}
		return &ingest.PreparedIngest{Job: job, RelativePath: "files/" + filepath.Base(job.SourcePath)}, nil
	}
	ctrl.ingestCommitFn = func(ctx context.Context, p *ingest.PreparedIngest) (model.AssetItem, ingest.CommitOutcome, error) {
		if strings.HasSuffix(p.Job.SourcePath, "second.bin") {
			close(secondCommitted)
		}
		return model.AssetItem{ID: p.Job.SourcePath, Title: filepath.Base(p.Job.SourcePath), Kind: model.AssetKindOther}, ingest.CommitInserted, nil
	}

	mt.do(func() {
		ctrl.ingestFilesFromDialog([]string{"/tmp/first.bin", "/tmp/second.bin"}, false)
	})
	<-firstStarted

	select {
	case <-secondCommitted:
	case <-time.After(2 * time.Second):
		close(releaseFirst)
		t.Fatal("第 1 个文件阻塞期间，第 2 个文件未并发完成提交")
	}
	close(releaseFirst)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var done bool
		mt.do(func() { done = len(ctrl.activeIngests) == 0 })
		if done {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("批次未正常收尾")
}

// TestAsyncIngestQuitDrainsRemainingJobsAndNeverDoubleDiscards 验证第 2 轮审查 B1：
// 退出信号到来时，通道中尚未执行的剩余任务全部被 AbandonIngestJob 注销，且同一份 prep 绝不重复清理。
func TestAsyncIngestQuitDrainsRemainingJobsAndNeverDoubleDiscards(t *testing.T) {
	ctrl, _ := newUITestController(t)
	mt := newTestMainThread(t)
	ctrl.ingestTimerFn = func(d time.Duration, fn func()) func() { return func() {} }

	var (
		abandoned atomic.Int32
		discarded atomic.Int32
		mu        sync.Mutex
		seenPrep  = make(map[string]int)
	)
	enteredCommitDispatch := make(chan struct{}, 2)
	releaseMainThread := make(chan struct{})

	// 阻塞型主线程派发，模拟 quitDone 时主线程闭包还在排队等待。
	ctrl.ingestDispatch = func(fn func()) {
		go func() {
			select {
			case enteredCommitDispatch <- struct{}{}:
			default:
			}
			<-releaseMainThread
			mt.post(fn)
		}()
	}
	ctrl.ingestBeginFilesFn = func(paths []string, fromNotch bool) (*ingest.IngestBatch, []*ingest.IngestJob, error) {
		batch := ingest.NewIngestBatchForTest(context.Background(), fromNotch, len(paths))
		jobs := make([]*ingest.IngestJob, 0, len(paths))
		for _, p := range paths {
			jobs = append(jobs, &ingest.IngestJob{Batch: batch, SourcePath: p})
		}
		return batch, jobs, nil
	}
	ctrl.ingestRunJobFn = func(job *ingest.IngestJob) (*ingest.PreparedIngest, error) {
		return &ingest.PreparedIngest{Job: job, RelativePath: "files/" + filepath.Base(job.SourcePath)}, nil
	}
	ctrl.ingestDiscardFn = func(p *ingest.PreparedIngest) error {
		discarded.Add(1)
		mu.Lock()
		seenPrep[p.RelativePath]++
		mu.Unlock()
		return nil
	}
	ctrl.ingestAbandonFn = func(job *ingest.IngestJob) {
		abandoned.Add(1)
	}

	mt.do(func() {
		ctrl.startFileIngest([]string{"/tmp/1.bin", "/tmp/2.bin", "/tmp/3.bin", "/tmp/4.bin", "/tmp/5.bin"}, false)
	})
	<-enteredCommitDispatch

	// 触发退出放行，再放开主线程调度。
	mt.do(func() {
		ctrl.markQuitting()
	})
	close(releaseMainThread)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if int(discarded.Load()+abandoned.Load()) >= 5 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	// 短暂再观察一次确认无重复清理发生
	time.Sleep(30 * time.Millisecond)

	mu.Lock()
	for path, count := range seenPrep {
		if count != 1 {
			mu.Unlock()
			t.Fatalf("文件 %s 被重复清理或漏清理: count=%d", path, count)
		}
	}
	mu.Unlock()
	if total := discarded.Load() + abandoned.Load(); total != 5 {
		t.Fatalf("5 条任务必须全部收尾（清理+注销）且无泄漏，实际 discarded=%d abandoned=%d", discarded.Load(), abandoned.Load())
	}
}

// TestAsyncIngestCancelCleanupErrorStillReported 验证第 2 轮审查 B2：
// 即使批次处于已取消状态，RunIngestJob 返回 ErrIngestCleanup 时仍必须把清理失败如实报给用户。
func TestAsyncIngestCancelCleanupErrorStillReported(t *testing.T) {
	ctrl, _ := newUITestController(t)
	mt := newTestMainThread(t)
	ctrl.ingestDispatch = mt.post
	ctrl.ingestTimerFn = func(d time.Duration, fn func()) func() { return func() {} }

	ctrl.ingestBeginFilesFn = func(paths []string, fromNotch bool) (*ingest.IngestBatch, []*ingest.IngestJob, error) {
		batch := ingest.NewIngestBatchForTest(context.Background(), fromNotch, len(paths))
		return batch, []*ingest.IngestJob{{Batch: batch, SourcePath: paths[0]}}, nil
	}
	ctrl.ingestRunJobFn = func(job *ingest.IngestJob) (*ingest.PreparedIngest, error) {
		job.Batch.Cancel() // 模拟写盘途中被取消，随后后台兜底清理失败
		return nil, errors.Join(ingest.ErrIngestCanceled, errors.Join(libfs.ErrIngestCleanup, errors.New("残留文件: /tmp/bad.tmp")))
	}

	mt.do(func() {
		ctrl.startFileIngest([]string{"/tmp/bad.bin"}, false)
	})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var toast string
		mt.do(func() { toast = ctrl.view.MainBannerToast })
		if strings.Contains(toast, "清理残留文件失败") && strings.Contains(toast, "bad.tmp") {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("取消状态下的清理残留错误绝不能被吞掉")
}

// TestBridgeSyncCleanupErrorNotElevatedToFatal 验证第 2 轮审查 B3：
// 单条书签清理失败（无论失败项还是跳过项）绝不升级为整批 fatal 500，其余条目继续正常计数并如实记录 Errors。
func TestBridgeSyncCleanupErrorNotElevatedToFatal(t *testing.T) {
	ctrl, _ := newUITestController(t)
	mt := newTestMainThread(t)
	ctrl.ingestDispatch = mt.post
	ctrl.bridge.dispatch = mt.do

	ctrl.bridge.ingestHooks = &bridgeIngestHooks{
		beginImageTicket: func(ctx context.Context) (*ingest.IngestTicket, error) {
			return &ingest.IngestTicket{Gen: 1}, nil
		},
		lookupExternal: func(ctx context.Context, source string, externalIDs []string) (map[string]model.ExternalExistingState, error) {
			return map[string]model.ExternalExistingState{}, nil
		},
		prepareSyncImage: func(ctx context.Context, ticket *ingest.IngestTicket, item model.ExternalSyncItem) (*ingest.PreparedIngest, error) {
			return &ingest.PreparedIngest{Ticket: ticket, ExternalID: item.ExternalID, RelativePath: "files/" + item.ExternalID + ".png"}, nil
		},
		syncOneBookmark: func(ctx context.Context, batch model.ExternalSyncBatch, item model.ExternalSyncItem, prep *ingest.PreparedIngest) (string, error) {
			switch item.ExternalID {
			case "cleanup-fail#0":
				return "failed", errors.Join(libfs.ErrIngestCleanup, errors.New("无法删除 /tmp/cleanup-fail.png"))
			case "skip-cleanup-fail#0":
				return "skipped", nil
			default:
				return "inserted", nil
			}
		},
		discardPrepared: func(prep *ingest.PreparedIngest) error {
			if prep.ExternalID == "skip-cleanup-fail#0" {
				return errors.Join(libfs.ErrIngestCleanup, errors.New("跳过清理失败 /tmp/skip.png"))
			}
			return nil
		},
	}

	backend := &bridgeBackend{ctrl: ctrl}
	res, err := backend.SyncBookmarks(bridge.NewCall(), bridge.SyncBatch{
		Source: "x_bookmark",
		Items: []bridge.SyncItem{
			{ExternalID: "cleanup-fail#0", Kind: "image", ImageBytes: testPNGBytes(), Image: &bridge.SyncImage{Filename: "a.png"}},
			{ExternalID: "skip-cleanup-fail#0", Kind: "image", ImageBytes: testPNGBytes(), Image: &bridge.SyncImage{Filename: "b.png"}},
			{ExternalID: "ok#0", Kind: "image", ImageBytes: testPNGBytes(), Image: &bridge.SyncImage{Filename: "c.png"}},
		},
	})
	if err != nil {
		t.Fatalf("单条清理失败绝不应升级为整批顶层错误: %v", err)
	}
	if res.Inserted != 1 || res.Failed != 2 || len(res.Errors) != 2 {
		t.Fatalf("应正常完成后续条目并记录 2 条清理错误: %+v", res)
	}
}

// TestBridgeSyncRealTimeoutDoesNotElevateToFatal 验证 B3 真实路径：
// 经真实 SyncBookmarks + 真实 SyncOneExternalXBookmark 进入第 2 条图片提交时触发超时（穿过前置守卫、命中提交写库超时），
// 绝不升级为整批顶层错误，真实返回 inserted 1 / failed 1 且清理落位图片。
func TestBridgeSyncRealTimeoutDoesNotElevateToFatal(t *testing.T) {
	if isFatalBridgeSyncError(errors.Join(ingest.ErrIngestCanceled, context.DeadlineExceeded)) {
		t.Fatal("带取消与超时链的错误不应被判定为 fatal")
	}
	ctrl, libDir := newUITestController(t)
	mt := newTestMainThread(t)
	ctrl.ingestDispatch = mt.post

	var (
		batchCancel context.CancelFunc
		dispatchN   atomic.Int32
	)
	// 第 1 次为阶段 0 取票去重，第 2 次为第 1 条成功提交，第 3 次（第 2 条图片已落盘进入主线程提交）在进 SyncOneExternalXBookmark 前触发截止过期。
	ctrl.bridge.dispatch = func(fn func()) {
		n := dispatchN.Add(1)
		mt.do(func() {
			if n == 3 && batchCancel != nil {
				batchCancel()
			}
			fn()
		})
	}

	var ctx context.Context
	ctx, batchCancel = context.WithTimeout(context.Background(), 5*time.Second)
	defer batchCancel()

	backend := &bridgeBackend{ctrl: ctrl}
	res, err := backend.SyncBookmarks(bridge.NewCall(), bridge.SyncBatch{
		Source: "x_bookmark",
		Ctx:    ctx,
		Items: []bridge.SyncItem{
			{ExternalID: "real-note-1", TweetID: "101", Kind: "note", Text: "第一条真落库", URL: "https://x.com/a/status/101"},
			{
				ExternalID: "real-img-timeout#0",
				TweetID:    "102",
				Kind:       "image",
				URL:        "https://x.com/a/status/102",
				ImageBytes: testPNGBytes(),
				Image:      &bridge.SyncImage{Filename: "timeout.png", URL: "https://pbs.twimg.com/t.png"},
			},
		},
	})
	if err != nil {
		t.Fatalf("真实 SyncBookmarks 提交超时绝不应返回顶层错误: %v", err)
	}
	if res.Inserted != 1 || res.Failed != 1 || len(res.Errors) != 1 || res.Errors[0].ExternalID != "real-img-timeout#0" {
		t.Fatalf("应返回 inserted 1 / failed 1: %+v", res)
	}
	if ctrl.store.InFlightIngestCount() != 0 {
		t.Fatalf("同步完成后在途计数应归 0，实际 %d", ctrl.store.InFlightIngestCount())
	}
	if entries, err := os.ReadDir(filepath.Join(libDir, libfs.FilesDirName)); err != nil || len(entries) != 0 {
		t.Fatalf("超时失败的图片不得残留在 files/: err=%v entries=%v", err, entries)
	}
}
