package appui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"assetry/internal/core"
	"github.com/egoist/mygo/ui"
)

type uiTestTrashService struct {
	root string
}

func (s *uiTestTrashService) MoveToTrash(path string) (string, error) {
	if err := os.MkdirAll(s.root, 0o755); err != nil {
		return "", err
	}
	dst := filepath.Join(s.root, filepath.Base(path))
	if _, err := os.Stat(dst); err == nil {
		ext := filepath.Ext(dst)
		stem := strings.TrimSuffix(filepath.Base(dst), ext)
		for i := 2; ; i++ {
			cand := filepath.Join(s.root, fmt.Sprintf("%s (%d)%s", stem, i, ext))
			if _, stErr := os.Stat(cand); os.IsNotExist(stErr) {
				dst = cand
				break
			}
		}
	}
	if err := os.Rename(path, dst); err != nil {
		return "", err
	}
	return dst, nil
}

func (s *uiTestTrashService) PutBack(trashPath, destinationPath string) error {
	return os.Rename(trashPath, destinationPath)
}

func newUITestController(t *testing.T) (*AppController, string) {
	t.Helper()
	libDir := filepath.Join(t.TempDir(), "lib")
	if err := os.MkdirAll(libDir, 0o755); err != nil {
		t.Fatal(err)
	}
	store := core.NewLibraryStore()
	store.SetTrashService(&uiTestTrashService{root: filepath.Join(t.TempDir(), "trash")})
	if !store.SelectDirectory(libDir, false) {
		t.Fatalf("挂载测试库失败: %s", store.OnboardingErrorMessage)
	}
	t.Cleanup(func() { store.Close() })

	ctrl := &AppController{
		store:   store,
		bitmaps: newBitmapCache(),
	}
	return ctrl, libDir
}

func writeInPlaceFile(t *testing.T, libDir, rel, content string) string {
	t.Helper()
	full := filepath.Join(libDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return full
}

func writeExternalFile(t *testing.T, name, content string) string {
	t.Helper()
	full := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return full
}

// TestM2InPlaceConfirmCardFullyVisibleWithoutScroll 验证在默认窗高 720 pt 与最小窗高 560 pt 下，
// in_place 删除确认卡的标题、说明与两个操作按钮完整可见，不裁切、无需滚动且可直接点击。
func TestM2InPlaceConfirmCardFullyVisibleWithoutScroll(t *testing.T) {
	sizes := []struct {
		name string
		w, h int
	}{
		{name: "默认窗口1100x720", w: MainWindowWidth, h: MainWindowHeight},
		{name: "最小窗口860x560", w: MainWindowMinW, h: MainWindowMinH},
	}

	for _, sz := range sizes {
		t.Run(sz.name, func(t *testing.T) {
			ctrl, libDir := newUITestController(t)
			inPlacePath := writeInPlaceFile(t, libDir, "inplace/assetry-s2-accept-INT-inplace.txt", "CREATE VIRTUAL TABLE items_fts;")
			created := ctrl.store.IngestFiles([]string{inPlacePath}, false)
			if len(created) != 1 {
				t.Fatalf("原地入库失败: %+v", created)
			}
			item := created[0]
			ctrl.store.AddTag(item.ID, "验收")
			ctrl.store.SelectedItemID = item.ID

			if outcome := ctrl.store.DeleteItem(item.ID); outcome != core.DeleteNeedsInPlaceConfirm {
				t.Fatalf("应进入 in_place 待确认态: %v", outcome)
			}

			tester := ui.NewTester(ctrl.renderMainWindowView, sz.w, sz.h)
			tester.Frame()

			titleText := fmt.Sprintf("「%s」是库内原文件（%s）。", item.Title, item.RelativePath)
			descText := "确认后会把该文件移入系统废纸篓，条目软删除且可撤回；取消则文件完全不动。"
			checks := []string{titleText, descText, "确认移入废纸篓", "取消"}
			panelLeft := float32(sz.w) - (InspectorWidth + 10)
			panelRight := float32(sz.w) - 10
			panelBottom := float32(sz.h - 10) // 外层 Padding bottom=10 pt
			for _, text := range checks {
				rect, ok := tester.Find(text)
				if !ok {
					t.Fatalf("窗口 %dx%d 下未找到 %q", sz.w, sz.h, text)
				}
				if rect.X < panelLeft || rect.X+rect.W > panelRight || rect.Y < 0 || rect.Y+rect.H > panelBottom {
					t.Errorf("窗口 %dx%d 下 %q 越界或被裁切: rect=%+v (panelX=[%.1f,%.1f] panelBottom=%.1f)",
						sz.w, sz.h, text, rect, panelLeft, panelRight, panelBottom)
				}
				if rect.H <= 0 || rect.W <= 0 {
					t.Errorf("窗口 %dx%d 下 %q 尺寸异常: rect=%+v", sz.w, sz.h, text, rect)
				}
			}

			// 两个按钮都应保持单行高度且无需滚动即可直接点击
			confirmRect, _ := tester.Find("确认移入废纸篓")
			cancelRect, _ := tester.Find("取消")
			titleRect, _ := tester.Find(titleText)
			descRect, _ := tester.Find(descText)
			t.Logf("窗口 %dx%d 确认卡实测位置: title=%+v desc=%+v confirm=%+v cancel=%+v panelBottom=%.1f",
				sz.w, sz.h, titleRect, descRect, confirmRect, cancelRect, panelBottom)
			if confirmRect.H > 24 || cancelRect.H > 24 {
				t.Errorf("确认卡按钮文本不应折行: confirm=%+v cancel=%+v", confirmRect, cancelRect)
			}
			if err := tester.Click("取消"); err != nil {
				t.Fatalf("窗口 %dx%d 下无法直接点击「取消」按钮: %v", sz.w, sz.h, err)
			}
			if ctrl.store.PendingInPlaceDelete != nil {
				t.Fatal("点击「取消」后待确认态未清除")
			}
		})
	}

	// 额外覆盖：图片条目含 OCR 区块与多标签时，在最小窗口 860x560 下确认卡仍完整可见、无需滚动
	t.Run("含OCR与多标签图片在最小窗口860x560", func(t *testing.T) {
		ctrl, libDir := newUITestController(t)
		pngBytes := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x11, 0x22}
		imgPath := filepath.Join(libDir, "shots", "长图原件.png")
		if err := os.MkdirAll(filepath.Dir(imgPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(imgPath, pngBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		created := ctrl.store.IngestFiles([]string{imgPath}, false)
		if len(created) != 1 {
			t.Fatalf("原地图片入库失败: %+v", created)
		}
		item := created[0]
		ctrl.store.AddTag(item.ID, "灵感")
		ctrl.store.AddTag(item.ID, "排版")
		ctrl.store.AddTag(item.ID, "视觉参考")
		if err := ctrl.store.SetItemOCR(item.ID, core.OCRStatus{
			Kind: core.OCRStatusReady,
			Text: "第一行识别文字\n第二行识别文字\n第三行识别文字\n第四行识别文字",
		}); err != nil {
			t.Fatalf("写入 OCR 失败: %v", err)
		}
		ctrl.store.SelectedItemID = item.ID
		if outcome := ctrl.store.DeleteItem(item.ID); outcome != core.DeleteNeedsInPlaceConfirm {
			t.Fatalf("应进入 in_place 待确认态: %v", outcome)
		}

		tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowMinW, MainWindowMinH)
		tester.Frame()

		panelLeft := float32(MainWindowMinW) - (InspectorWidth + 10)
		panelRight := float32(MainWindowMinW) - 10
		panelBottom := float32(MainWindowMinH - 10)
		for _, text := range []string{
			fmt.Sprintf("「%s」是库内原文件（%s）。", item.Title, item.RelativePath),
			"确认后会把该文件移入系统废纸篓，条目软删除且可撤回；取消则文件完全不动。",
			"确认移入废纸篓",
			"取消",
		} {
			rect, ok := tester.Find(text)
			if !ok {
				t.Fatalf("最小窗高含 OCR 图片下未找到 %q", text)
			}
			if rect.X < panelLeft || rect.X+rect.W > panelRight || rect.Y < 0 || rect.Y+rect.H > panelBottom {
				t.Errorf("最小窗高含 OCR 图片下 %q 越界或被裁切: rect=%+v (panelX=[%.1f,%.1f] panelBottom=%.1f)",
					text, rect, panelLeft, panelRight, panelBottom)
			}
		}
		if err := tester.Click("确认移入废纸篓"); err != nil {
			t.Fatalf("最小窗高含 OCR 图片下无法直接点击「确认移入废纸篓」: %v", err)
		}
		if _, err := os.Stat(imgPath); !os.IsNotExist(err) {
			t.Fatalf("确认后图片原文件应已移入废纸篓: %v", err)
		}
	})
}

// TestM3BannerToastUndoSingleLineAndVisibility 验证：
//  1. M3-a：文案较长时，提示条右侧「撤回」按钮始终保持单行且不被压缩，也不超出画布宽度；
//  2. M3-c：in_place 待确认期间提示条不出现「撤回」（即使此前刚删过其他条目）；
//     点「取消」后也不留带「撤回」的提示；
//     点「确认移入废纸篓」后提示条显示已移入废纸篓并带单行「撤回」，点击后恢复的正是该 in_place 条目。
func TestM3BannerToastUndoSingleLineAndVisibility(t *testing.T) {
	ctrl, libDir := newUITestController(t)

	// 先导入并删除一条长文件名托管条目，留下 lastDeleted 快照
	managedSrc := writeExternalFile(t, "assetry-s2-accept-INT-managed-very-long-filename-for-toast-wrapping-check.txt", "managed-payload")
	managedItems := ctrl.store.IngestFiles([]string{managedSrc}, false)
	if len(managedItems) != 1 {
		t.Fatalf("托管入库失败: %+v", managedItems)
	}
	managedItem := managedItems[0]

	// 再导入一条 in_place 条目
	inPlacePath := writeInPlaceFile(t, libDir, "inplace/assetry-s2-accept-INT-inplace.txt", "inplace-payload")
	inPlaceItems := ctrl.store.IngestFiles([]string{inPlacePath}, false)
	if len(inPlaceItems) != 1 {
		t.Fatalf("原地入库失败: %+v", inPlaceItems)
	}
	inPlaceItem := inPlaceItems[0]

	// 1) 删除托管条目：长文案提示条出现，且「撤回」按钮必须单行、不被压缩
	if outcome := ctrl.store.DeleteItem(managedItem.ID); outcome != core.DeletePerformed {
		t.Fatalf("托管删除失败: %v", outcome)
	}
	ctrl.store.SelectedItemID = inPlaceItem.ID

	for _, sz := range []struct{ w, h int }{
		{MainWindowWidth, MainWindowHeight},
		{MainWindowMinW, MainWindowMinH},
	} {
		tester := ui.NewTester(ctrl.renderMainWindowView, sz.w, sz.h)
		tester.Frame()
		undoRect, ok := tester.Find("撤回")
		if !ok {
			t.Fatalf("窗口 %dx%d 托管删除后提示条应显示「撤回」按钮", sz.w, sz.h)
		}
		dismissRect, ok := tester.Find("✕")
		if !ok {
			t.Fatalf("窗口 %dx%d 提示条应显示关闭按钮", sz.w, sz.h)
		}
		msgRect, ok := tester.Find(ctrl.store.MainBannerToast)
		if !ok {
			t.Fatalf("窗口 %dx%d 提示条应显示完整文案", sz.w, sz.h)
		}
		t.Logf("窗口 %dx%d 长文案提示条实测: msg=%+v undo=%+v dismiss=%+v", sz.w, sz.h, msgRect, undoRect, dismissRect)
		if undoRect.H > 22 {
			t.Errorf("窗口 %dx%d 长文案下「撤回」按钮被挤成多行: rect=%+v", sz.w, sz.h, undoRect)
		}
		if undoRect.W < 20 {
			t.Errorf("窗口 %dx%d 长文案下「撤回」按钮宽度被压缩: rect=%+v", sz.w, sz.h, undoRect)
		}
		// 提示条文案与按钮均应落在中栏画布内，不侵入左右栏
		canvasLeft := SidebarWidth + 1
		canvasRight := float32(sz.w) - (InspectorWidth + 10)
		if msgRect.X < canvasLeft {
			t.Errorf("窗口 %dx%d 提示条文案向左溢出到侧栏: msg=%+v canvasLeft=%.1f", sz.w, sz.h, msgRect, canvasLeft)
		}
		if dismissRect.X+dismissRect.W > canvasRight {
			t.Errorf("窗口 %dx%d 提示条关闭按钮向右溢出到检查器: dismiss=%+v canvasRight=%.1f", sz.w, sz.h, dismissRect, canvasRight)
		}
		if undoRect.X+undoRect.W > dismissRect.X {
			t.Errorf("窗口 %dx%d 「撤回」按钮与关闭按钮重叠: undo=%+v dismiss=%+v", sz.w, sz.h, undoRect, dismissRect)
		}
	}

	// 2) 在旧的 lastDeleted 仍在时，对 in_place 条目发起删除：待确认期间提示条不得出现「撤回」
	tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
	tester.Frame()
	if err := tester.Click("移除条目"); err != nil {
		t.Fatalf("点击移除条目失败: %v", err)
	}
	if ctrl.store.PendingInPlaceDelete == nil || ctrl.store.PendingInPlaceDelete.ItemID != inPlaceItem.ID {
		t.Fatalf("应挂起 in_place 待确认态: %+v", ctrl.store.PendingInPlaceDelete)
	}
	if _, ok := tester.Find("撤回"); ok {
		t.Fatal("in_place 待确认期间提示条不应出现「撤回」按钮")
	}

	// 3) 点「取消」：取消后提示条仍不得出现「撤回」按钮，且原文件完好
	if err := tester.Click("取消"); err != nil {
		t.Fatalf("点击取消失败: %v", err)
	}
	if _, ok := tester.Find("撤回"); ok {
		t.Fatal("取消 in_place 删除后提示条不应留带「撤回」按钮")
	}
	if _, err := os.Stat(inPlacePath); err != nil {
		t.Fatalf("取消后库内原文件不应被移动: %v", err)
	}

	// 4) 重新点「移除条目」→ 点「确认移入废纸篓」→ 提示条出现单行「撤回」→ 点「撤回」恢复的正是该 in_place 条目
	if err := tester.Click("移除条目"); err != nil {
		t.Fatalf("二次点击移除条目失败: %v", err)
	}
	if err := tester.Click("确认移入废纸篓"); err != nil {
		t.Fatalf("点击确认移入废纸篓失败: %v", err)
	}
	if _, err := os.Stat(inPlacePath); !os.IsNotExist(err) {
		t.Fatalf("确认后库内原文件应已移入废纸篓: %v", err)
	}
	undoRect, ok := tester.Find("撤回")
	if !ok {
		t.Fatal("确认移入废纸篓后提示条应显示「撤回」按钮")
	}
	if undoRect.H > 22 || undoRect.W < 20 {
		t.Fatalf("确认后「撤回」按钮应为单行且不被压缩: rect=%+v", undoRect)
	}
	if err := tester.Click("撤回"); err != nil {
		t.Fatalf("点击提示条「撤回」失败: %v", err)
	}
	// 恢复的必须是 in_place 条目（不是更早删掉的 managed 条目）
	if _, err := os.Stat(inPlacePath); err != nil {
		t.Fatalf("点击提示条「撤回」后 in_place 原文件应已放回原位: %v", err)
	}
	if ctrl.store.SelectedItemID != inPlaceItem.ID {
		t.Fatalf("撤回恢复的条目不对: got %s want %s", ctrl.store.SelectedItemID, inPlaceItem.ID)
	}
}

type uiTestOCRClient struct {
	runFn func(ctx context.Context, req core.OCRRequest) (core.OCRHelperResult, error)
}

func (c *uiTestOCRClient) Run(ctx context.Context, req core.OCRRequest) (core.OCRHelperResult, error) {
	return c.runFn(ctx, req)
}

// uiTestOCRQueue 仅用于单测验证 UI 侧 pumpOCR 并发调度与重试联动；
// 所有状态落盘仍走真实 LibraryStore.SetItemOCR，不绕过生产代码。
type uiTestOCRQueue struct {
	store         *core.LibraryStore
	queue         []core.OCRJob
	retriedIDs    []string
	completedJobs []core.OCRJob
	nextRevision  int64
	timeout       time.Duration
	nextCalls     int
	completeCalls int
}

func newUITestOCRQueue(store *core.LibraryStore) *uiTestOCRQueue {
	return &uiTestOCRQueue{
		store:   store,
		timeout: 5 * time.Second,
	}
}

func (q *uiTestOCRQueue) enqueue(item core.AssetItem) {
	q.nextRevision++
	q.queue = append(q.queue, core.OCRJob{
		ItemID:       item.ID,
		Revision:     q.nextRevision,
		AbsolutePath: item.LocalFilePath,
	})
}

func (q *uiTestOCRQueue) NextOCRJob() (core.OCRJob, bool, error) {
	q.nextCalls++
	if len(q.queue) == 0 {
		return core.OCRJob{}, false, nil
	}
	job := q.queue[0]
	q.queue = q.queue[1:]
	if err := q.store.SetItemOCR(job.ItemID, core.OCRStatus{
		Kind:     core.OCRStatusProcessing,
		Attempts: 1,
	}); err != nil {
		return core.OCRJob{}, false, err
	}
	return job, true, nil
}

func (q *uiTestOCRQueue) CompleteOCR(job core.OCRJob, res core.OCRHelperResult, runErr error) error {
	q.completeCalls++
	q.completedJobs = append(q.completedJobs, job)
	if runErr != nil {
		return q.store.SetItemOCR(job.ItemID, core.OCRStatus{
			Kind:     core.OCRStatusFailed,
			Error:    runErr.Error(),
			Attempts: 1,
		})
	}
	switch res.Status {
	case "ready":
		return q.store.SetItemOCR(job.ItemID, core.OCRStatus{
			Kind: core.OCRStatusReady,
			Text: res.Text,
		})
	case "no_text":
		return q.store.SetItemOCR(job.ItemID, core.OCRStatus{
			Kind: core.OCRStatusNoText,
		})
	default:
		return q.store.SetItemOCR(job.ItemID, core.OCRStatus{
			Kind:     core.OCRStatusFailed,
			Error:    res.Error,
			Attempts: 1,
		})
	}
}

func (q *uiTestOCRQueue) RetryOCR(id string) error {
	q.retriedIDs = append(q.retriedIDs, id)
	var target *core.AssetItem
	for _, it := range q.store.Items() {
		if it.ID == id {
			cp := it
			target = &cp
			break
		}
	}
	if target == nil {
		return fmt.Errorf("未找到条目 %s", id)
	}
	if err := q.store.SetItemOCR(id, core.OCRStatus{
		Kind:     core.OCRStatusPending,
		Attempts: 0,
	}); err != nil {
		return err
	}
	q.enqueue(*target)
	return nil
}

func (q *uiTestOCRQueue) OCRContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), q.timeout)
}

func writeTestPNG(t *testing.T, libDir, rel string) string {
	t.Helper()
	pngBytes := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x11, 0x22, 0x33}
	full := filepath.Join(libDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	return full
}

// TestS4InspectorOCRFailedRetryButton 验证检查器 OCR failed 卡片出现单行「重试」按钮，
// 点击后调用 RetryOCR 并回到 pending（P0 桩未合流前如实跳过真实 store 的 pending 终态断言，
// 同时通过队列契约替身验证 failed → pending → ready 完整 UI 闭环）。
func TestS4InspectorOCRFailedRetryButton(t *testing.T) {
	t.Run("真实LibraryStore下failed卡展示重试按钮并点击触发RetryOCR", func(t *testing.T) {
		ctrl, libDir := newUITestController(t)
		fakeClient := &uiTestOCRClient{
			runFn: func(ctx context.Context, req core.OCRRequest) (core.OCRHelperResult, error) {
				return core.OCRHelperResult{Status: "ready", Text: "识别成功正文"}, nil
			},
		}
		ctrl.store.SetOCRClient(fakeClient)
		ctrl.ocrClient = fakeClient

		imgPath := writeTestPNG(t, libDir, "shots/failed-ocr.png")
		created := ctrl.store.IngestFiles([]string{imgPath}, false)
		if len(created) != 1 {
			t.Fatalf("图片入库失败: %+v", created)
		}
		item := created[0]
		if err := ctrl.store.SetItemOCR(item.ID, core.OCRStatus{
			Kind:     core.OCRStatusFailed,
			Error:    "未找到 assetry-ocr-helper",
			Attempts: 2,
		}); err != nil {
			t.Fatalf("设置 OCR failed 状态失败: %v", err)
		}
		ctrl.store.SelectedItemID = item.ID

		tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
		tester.Frame()

		panelLeft := float32(MainWindowWidth) - (InspectorWidth + 10)
		panelRight := float32(MainWindowWidth) - 10
		for _, txt := range []string{"识别失败：未找到 assetry-ocr-helper", "已尝试 2 次，可点击重试。", "重试"} {
			rect, ok := tester.Find(txt)
			if !ok {
				t.Fatalf("检查器 failed 卡片未找到 %q", txt)
			}
			if rect.X < panelLeft || rect.X+rect.W > panelRight || rect.W <= 0 || rect.H <= 0 {
				t.Errorf("检查器 failed 卡片 %q 越界或尺寸异常: rect=%+v panelX=[%.1f,%.1f]", txt, rect, panelLeft, panelRight)
			}
		}
		retryRect, _ := tester.Find("重试")
		if retryRect.H > 24 {
			t.Errorf("「重试」按钮不应折行: rect=%+v", retryRect)
		}

		if err := tester.Click("重试"); err != nil {
			t.Fatalf("点击「重试」按钮失败: %v", err)
		}
		if strings.Contains(ctrl.store.MainBannerToast, "P0 契约桩") {
			t.Skipf("点击已真实触发 store.RetryOCR，但当前 core 为 P0 契约桩（%s），待 B 槽合流后自动验证 pending 终态", ctrl.store.MainBannerToast)
		}
		// RetryOCR 成功时 core 会设「已重新排队识别」成功提示；只有失败 toast 才算重试失败。
		if strings.Contains(ctrl.store.MainBannerToast, "失败") {
			t.Fatalf("重试不应报错: toast=%q", ctrl.store.MainBannerToast)
		}
		got := ctrl.store.SelectedItem()
		if got == nil || got.OCR.Kind != core.OCRStatusPending || got.OCR.Attempts != 0 {
			t.Fatalf("点击「重试」后条目应回到 pending 且 attempts=0: got=%+v", got)
		}
		tester.Frame()
		if _, ok := tester.Find("重试"); ok {
			t.Fatal("回到 pending 后不应继续展示「重试」按钮")
		}
		if _, ok := tester.Find("已排队等待 Swift Vision Helper 识别，完成后自动可搜…"); !ok {
			t.Fatal("回到 pending 后检查器应展示排队提示文案")
		}
	})

	t.Run("点击重试回到pending并经替身OCRClient完成识别", func(t *testing.T) {
		ctrl, libDir := newUITestController(t)
		queue := newUITestOCRQueue(ctrl.store)
		ctrl.ocrQueueOverride = queue

		var gotReq core.OCRRequest
		var hasDeadline bool
		fakeClient := &uiTestOCRClient{
			runFn: func(ctx context.Context, req core.OCRRequest) (core.OCRHelperResult, error) {
				gotReq = req
				_, hasDeadline = ctx.Deadline()
				return core.OCRHelperResult{Status: "ready", Text: "重试识别出的中文文案"}, nil
			},
		}
		ctrl.store.SetOCRClient(fakeClient)
		ctrl.ocrClient = fakeClient

		imgPath := writeTestPNG(t, libDir, "shots/retry-flow.png")
		created := ctrl.store.IngestFiles([]string{imgPath}, false)
		if len(created) != 1 {
			t.Fatalf("图片入库失败: %+v", created)
		}
		item := created[0]
		if err := ctrl.store.SetItemOCR(item.ID, core.OCRStatus{
			Kind:     core.OCRStatusFailed,
			Error:    "图片解码失败",
			Attempts: 2,
		}); err != nil {
			t.Fatalf("设置 OCR failed 状态失败: %v", err)
		}
		ctrl.store.SelectedItemID = item.ID

		// 1) 无窗口（mainWin==nil && ocrDispatch==nil）时点击重试：应回 pending 且 pumpOCR 安全不崩溃
		tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
		tester.Frame()
		if err := tester.Click("重试"); err != nil {
			t.Fatalf("点击「重试」按钮失败: %v", err)
		}
		if len(queue.retriedIDs) != 1 || queue.retriedIDs[0] != item.ID {
			t.Fatalf("应调用 RetryOCR(%s): got=%v", item.ID, queue.retriedIDs)
		}
		got := ctrl.store.SelectedItem()
		if got == nil || got.OCR.Kind != core.OCRStatusPending || got.OCR.Attempts != 0 {
			t.Fatalf("点击重试后条目应回到 pending 且 attempts=0: got=%+v", got)
		}
		tester.Frame()
		if _, ok := tester.Find("已排队等待 Swift Vision Helper 识别，完成后自动可搜…"); !ok {
			t.Fatal("pending 态应显示排队提示")
		}
		if ctrl.ocrInFlight != 0 {
			t.Fatalf("窗口为 nil 时不应启动 worker: inFlight=%d", ctrl.ocrInFlight)
		}

		// 2) 接入主线程回传通道后 pumpOCR：worker 调 OCRClient.Run，结果回主线程写库为 ready
		mainCh := make(chan func(), 8)
		ctrl.ocrDispatch = func(fn func()) { mainCh <- fn }
		ctrl.pumpOCR()
		if ctrl.ocrInFlight != 1 {
			t.Fatalf("应领取 1 个任务进入 inFlight: got=%d", ctrl.ocrInFlight)
		}

		select {
		case fn := <-mainCh:
			fn()
		case <-time.After(2 * time.Second):
			t.Fatal("等待 OCR 主线程回传超时")
		}

		if !hasDeadline {
			t.Fatal("OCRClient.Run 收到的 context 应带超时 deadline")
		}
		if gotReq.Op != core.OCROpOCR || gotReq.Path != item.LocalFilePath {
			t.Fatalf("OCRRequest 不符合契约: got=%+v wantPath=%s", gotReq, item.LocalFilePath)
		}
		if ctrl.ocrInFlight != 0 {
			t.Fatalf("完成后 ocrInFlight 应归零: got=%d", ctrl.ocrInFlight)
		}
		got = ctrl.store.SelectedItem()
		if got == nil || got.OCR.Kind != core.OCRStatusReady || got.OCR.Text != "重试识别出的中文文案" {
			t.Fatalf("完成后条目应更新为 ready 且含正文: got=%+v", got)
		}
		tester.Frame()
		if _, ok := tester.Find("重试识别出的中文文案"); !ok {
			t.Fatal("检查器应刷新展示识别出的 OCR 正文")
		}
		if _, ok := tester.Find("复制 OCR"); !ok {
			t.Fatal("ready 后检查器应展示「复制 OCR」按钮")
		}
	})
}

// TestS4PumpOCRConcurrencyAndGuards 验证并发上限 2、CompleteOCR 自动续拉、quitting 与切库代际防护。
func TestS4PumpOCRConcurrencyAndGuards(t *testing.T) {
	ctrl, libDir := newUITestController(t)
	queue := newUITestOCRQueue(ctrl.store)
	ctrl.ocrQueueOverride = queue

	var items []core.AssetItem
	for i := 1; i <= 3; i++ {
		p := writeTestPNG(t, libDir, fmt.Sprintf("shots/batch-%d.png", i))
		created := ctrl.store.IngestFiles([]string{p}, false)
		if len(created) != 1 {
			t.Fatalf("第 %d 张图片入库失败", i)
		}
		items = append(items, created[0])
		queue.enqueue(created[0])
	}

	var active atomic.Int32
	var maxActive atomic.Int32
	startedCh := make(chan string, 3)
	releaseCh := make(chan struct{})
	var releaseOnce sync.Once

	ctrl.ocrClient = &uiTestOCRClient{
		runFn: func(ctx context.Context, req core.OCRRequest) (core.OCRHelperResult, error) {
			cur := active.Add(1)
			for {
				prev := maxActive.Load()
				if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
					break
				}
			}
			startedCh <- req.Path
			<-releaseCh
			active.Add(-1)
			return core.OCRHelperResult{Status: "ready", Text: "ok-" + filepath.Base(req.Path)}, nil
		},
	}

	mainCh := make(chan func(), 16)
	ctrl.ocrDispatch = func(fn func()) { mainCh <- fn }

	// 启动 pumpOCR：最多并发 2，第 3 张必须等待前 2 张完成
	ctrl.pumpOCR()
	if ctrl.ocrInFlight != maxOCRConcurrency {
		t.Fatalf("并发数应为 %d: got=%d", maxOCRConcurrency, ctrl.ocrInFlight)
	}
	for i := 0; i < 2; i++ {
		select {
		case <-startedCh:
		case <-time.After(2 * time.Second):
			t.Fatalf("等待第 %d 个 worker 启动超时", i+1)
		}
	}
	select {
	case extra := <-startedCh:
		t.Fatalf("超过并发上限 2，不应启动第 3 个 worker: %s", extra)
	case <-time.After(60 * time.Millisecond):
	}

	// 放行前 2 张，回主线程后应自动续拉第 3 张
	releaseOnce.Do(func() { close(releaseCh) })
	for completed := 0; completed < 3; completed++ {
		select {
		case fn := <-mainCh:
			fn()
		case <-time.After(2 * time.Second):
			t.Fatalf("等待第 %d 次主线程完成回调超时", completed+1)
		}
	}

	if maxActive.Load() != 2 {
		t.Fatalf("最大并发数应为 2: got=%d", maxActive.Load())
	}
	if ctrl.ocrInFlight != 0 || queue.completeCalls != 3 {
		t.Fatalf("3 张均应完成: inFlight=%d completeCalls=%d", ctrl.ocrInFlight, queue.completeCalls)
	}

	// 切库代际防护：在途任务返回时若已切换库，应丢弃 CompleteOCR 不污染新库
	blockStale := make(chan struct{})
	ctrl.ocrClient = &uiTestOCRClient{
		runFn: func(ctx context.Context, req core.OCRRequest) (core.OCRHelperResult, error) {
			<-blockStale
			return core.OCRHelperResult{Status: "ready", Text: "stale"}, nil
		},
	}
	queue.enqueue(items[0])
	ctrl.pumpOCR()
	if ctrl.ocrInFlight != 1 {
		t.Fatalf("应启动 1 个在途任务: got=%d", ctrl.ocrInFlight)
	}
	ctrl.ocrGeneration++ // 模拟切库
	close(blockStale)
	select {
	case fn := <-mainCh:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("等待过期任务回传超时")
	}
	if queue.completeCalls != 3 {
		t.Fatalf("切库后过期任务不应再调 CompleteOCR: got=%d want=3", queue.completeCalls)
	}

	// quitting 防护：退出中不再领取新任务
	ctrl.quitting = true
	queue.enqueue(items[1])
	prevNext := queue.nextCalls
	ctrl.pumpOCR()
	if queue.nextCalls != prevNext || ctrl.ocrInFlight != 0 {
		t.Fatalf("quitting 时不应再领取新任务: nextCalls %d->%d inFlight=%d", prevNext, queue.nextCalls, ctrl.ocrInFlight)
	}
}
