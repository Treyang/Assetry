package appui

import (
	"assetry/internal/core/ocrhelper"
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/model"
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
		view:    NewViewState(),
		bitmaps: newBitmapCache(),
	}
	store.SetNotifier(ctrl)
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
			ctrl.view.SelectedItemID = item.ID

			if outcome := ctrl.store.DeleteItem(item.ID); outcome != core.DeleteNeedsInPlaceConfirm {
				t.Fatalf("应进入 in_place 待确认态: %v", outcome)
			}

			tester := ui.NewTester(ctrl.renderMainWindowView, sz.w, sz.h)
			tester.Frame()

			titleText := fmt.Sprintf("「%s」是库内原文件（%s）。", item.Title, item.RelativePath)
			descText := "确认后会移入废纸篓，可按 ⌘Z 撤回；取消则原文件不动。"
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
		if err := ctrl.store.SetItemOCR(item.ID, model.OCRStatus{
			Kind: model.OCRStatusReady,
			Text: "第一行识别文字\n第二行识别文字\n第三行识别文字\n第四行识别文字",
		}); err != nil {
			t.Fatalf("写入 OCR 失败: %v", err)
		}
		ctrl.view.SelectedItemID = item.ID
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
			"确认后会移入废纸篓，可按 ⌘Z 撤回；取消则原文件不动。",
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
	ctrl.view.SelectedItemID = inPlaceItem.ID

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
		msgRect, ok := tester.Find(ctrl.view.MainBannerToast)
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
	if err := tester.Click("删除"); err != nil {
		t.Fatalf("点击删除失败: %v", err)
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

	// 4) 重新点「删除」→ 点「确认移入废纸篓」→ 提示条出现单行「撤回」→ 点「撤回」恢复的正是该 in_place 条目
	if err := tester.Click("删除"); err != nil {
		t.Fatalf("二次点击删除失败: %v", err)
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
	if ctrl.view.SelectedItemID != inPlaceItem.ID {
		t.Fatalf("撤回恢复的条目不对: got %s want %s", ctrl.view.SelectedItemID, inPlaceItem.ID)
	}
}

type uiTestOCRClient struct {
	runFn func(ctx context.Context, req ocrhelper.OCRRequest) (ocrhelper.OCRHelperResult, error)
}

func (c *uiTestOCRClient) Run(ctx context.Context, req ocrhelper.OCRRequest) (ocrhelper.OCRHelperResult, error) {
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

func (q *uiTestOCRQueue) enqueue(item model.AssetItem) {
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
	if err := q.store.SetItemOCR(job.ItemID, model.OCRStatus{
		Kind:     model.OCRStatusProcessing,
		Attempts: 1,
	}); err != nil {
		return core.OCRJob{}, false, err
	}
	return job, true, nil
}

func (q *uiTestOCRQueue) CompleteOCR(job core.OCRJob, res ocrhelper.OCRHelperResult, runErr error) error {
	q.completeCalls++
	q.completedJobs = append(q.completedJobs, job)
	if runErr != nil {
		return q.store.SetItemOCR(job.ItemID, model.OCRStatus{
			Kind:     model.OCRStatusFailed,
			Error:    runErr.Error(),
			Attempts: 1,
		})
	}
	switch res.Status {
	case "ready":
		return q.store.SetItemOCR(job.ItemID, model.OCRStatus{
			Kind: model.OCRStatusReady,
			Text: res.Text,
		})
	case "no_text":
		return q.store.SetItemOCR(job.ItemID, model.OCRStatus{
			Kind: model.OCRStatusNoText,
		})
	default:
		return q.store.SetItemOCR(job.ItemID, model.OCRStatus{
			Kind:     model.OCRStatusFailed,
			Error:    res.Error,
			Attempts: 1,
		})
	}
}

func (q *uiTestOCRQueue) RetryOCR(id string) error {
	q.retriedIDs = append(q.retriedIDs, id)
	var target *model.AssetItem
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
	if err := q.store.SetItemOCR(id, model.OCRStatus{
		Kind:     model.OCRStatusPending,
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
			runFn: func(ctx context.Context, req ocrhelper.OCRRequest) (ocrhelper.OCRHelperResult, error) {
				return ocrhelper.OCRHelperResult{Status: "ready", Text: "识别成功正文"}, nil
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
		if err := ctrl.store.SetItemOCR(item.ID, model.OCRStatus{
			Kind:     model.OCRStatusFailed,
			Error:    "未找到 assetry-ocr-helper",
			Attempts: 2,
		}); err != nil {
			t.Fatalf("设置 OCR failed 状态失败: %v", err)
		}
		ctrl.view.SelectedItemID = item.ID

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
		if strings.Contains(ctrl.view.MainBannerToast, "P0 契约桩") {
			t.Skipf("点击已真实触发 store.RetryOCR，但当前 core 为 P0 契约桩（%s），待 B 槽合流后自动验证 pending 终态", ctrl.view.MainBannerToast)
		}
		// RetryOCR 成功时 core 会设「已重新排队识别」成功提示；只有失败 toast 才算重试失败。
		if strings.Contains(ctrl.view.MainBannerToast, "失败") {
			t.Fatalf("重试不应报错: toast=%q", ctrl.view.MainBannerToast)
		}
		got := ctrl.view.SelectedItem(ctrl.store)
		if got == nil || got.OCR.Kind != model.OCRStatusPending || got.OCR.Attempts != 0 {
			t.Fatalf("点击「重试」后条目应回到 pending 且 attempts=0: got=%+v", got)
		}
		tester.Frame()
		if _, ok := tester.Find("重试"); ok {
			t.Fatal("回到 pending 后不应继续展示「重试」按钮")
		}
		if _, ok := tester.Find("等待识别图中文字…"); !ok {
			t.Fatal("回到 pending 后检查器应展示排队提示文案")
		}
	})

	t.Run("点击重试回到pending并经替身OCRClient完成识别", func(t *testing.T) {
		ctrl, libDir := newUITestController(t)
		queue := newUITestOCRQueue(ctrl.store)
		ctrl.ocrQueueOverride = queue

		var gotReq ocrhelper.OCRRequest
		var hasDeadline bool
		fakeClient := &uiTestOCRClient{
			runFn: func(ctx context.Context, req ocrhelper.OCRRequest) (ocrhelper.OCRHelperResult, error) {
				gotReq = req
				_, hasDeadline = ctx.Deadline()
				return ocrhelper.OCRHelperResult{Status: "ready", Text: "重试识别出的中文文案"}, nil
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
		if err := ctrl.store.SetItemOCR(item.ID, model.OCRStatus{
			Kind:     model.OCRStatusFailed,
			Error:    "图片解码失败",
			Attempts: 2,
		}); err != nil {
			t.Fatalf("设置 OCR failed 状态失败: %v", err)
		}
		ctrl.view.SelectedItemID = item.ID

		// 1) 无窗口（mainWin==nil && ocrDispatch==nil）时点击重试：应回 pending 且 pumpOCR 安全不崩溃
		tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
		tester.Frame()
		if err := tester.Click("重试"); err != nil {
			t.Fatalf("点击「重试」按钮失败: %v", err)
		}
		if len(queue.retriedIDs) != 1 || queue.retriedIDs[0] != item.ID {
			t.Fatalf("应调用 RetryOCR(%s): got=%v", item.ID, queue.retriedIDs)
		}
		got := ctrl.view.SelectedItem(ctrl.store)
		if got == nil || got.OCR.Kind != model.OCRStatusPending || got.OCR.Attempts != 0 {
			t.Fatalf("点击重试后条目应回到 pending 且 attempts=0: got=%+v", got)
		}
		tester.Frame()
		if _, ok := tester.Find("等待识别图中文字…"); !ok {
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
		if gotReq.Op != ocrhelper.OCROpOCR || gotReq.Path != item.LocalFilePath {
			t.Fatalf("OCRRequest 不符合契约: got=%+v wantPath=%s", gotReq, item.LocalFilePath)
		}
		if ctrl.ocrInFlight != 0 {
			t.Fatalf("完成后 ocrInFlight 应归零: got=%d", ctrl.ocrInFlight)
		}
		got = ctrl.view.SelectedItem(ctrl.store)
		if got == nil || got.OCR.Kind != model.OCRStatusReady || got.OCR.Text != "重试识别出的中文文案" {
			t.Fatalf("完成后条目应更新为 ready 且含正文: got=%+v", got)
		}
		tester.Frame()
		if _, ok := tester.Find("重试识别出的中文文案"); !ok {
			t.Fatal("检查器应刷新展示识别出的 OCR 正文")
		}
		if _, ok := tester.Find("复制"); !ok {
			t.Fatal("ready 后检查器应展示「复制」按钮")
		}
	})
}

// TestS4PumpOCRConcurrencyAndGuards 验证并发上限 2、CompleteOCR 自动续拉、quitting 与切库代际防护。
func TestS4PumpOCRConcurrencyAndGuards(t *testing.T) {
	ctrl, libDir := newUITestController(t)
	queue := newUITestOCRQueue(ctrl.store)
	ctrl.ocrQueueOverride = queue

	var items []model.AssetItem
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
		runFn: func(ctx context.Context, req ocrhelper.OCRRequest) (ocrhelper.OCRHelperResult, error) {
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
			return ocrhelper.OCRHelperResult{Status: "ready", Text: "ok-" + filepath.Base(req.Path)}, nil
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
		runFn: func(ctx context.Context, req ocrhelper.OCRRequest) (ocrhelper.OCRHelperResult, error) {
			<-blockStale
			return ocrhelper.OCRHelperResult{Status: "ready", Text: "stale"}, nil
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

func writeSolidPNG(t *testing.T, dir, name string, c color.RGBA) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("编码测试 PNG 失败: %v", err)
	}
	full := filepath.Join(dir, name)
	if err := os.WriteFile(full, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("写入测试 PNG 失败: %v", err)
	}
	return full
}

// TestS5BitmapCacheLRUAndRelease 验证 bitmapCache 的 LRU 淘汰顺序、上限 200 默认值与淘汰释放。
func TestS5BitmapCacheLRUAndRelease(t *testing.T) {
	defaultCache := newBitmapCache()
	if defaultCache.maxItems != 200 {
		t.Fatalf("默认 bitmapCache LRU 上限应为 200: got=%d", defaultCache.maxItems)
	}

	dir := t.TempDir()
	p1 := writeSolidPNG(t, dir, "1.png", color.RGBA{R: 255, A: 255})
	p2 := writeSolidPNG(t, dir, "2.png", color.RGBA{G: 255, A: 255})
	p3 := writeSolidPNG(t, dir, "3.png", color.RGBA{B: 255, A: 255})
	p4 := writeSolidPNG(t, dir, "4.png", color.RGBA{R: 255, G: 255, A: 255})

	var evicted []string
	var decodeCount int
	cache := newBitmapCacheWithLimit(3)
	cache.decodeFn = func(path string) *ui.Bitmap {
		decodeCount++
		return decodeScaledBitmapFromDisk(path)
	}
	cache.onEvict = func(key string, bmp *ui.Bitmap) {
		evicted = append(evicted, key)
	}

	if cache.get(p1) == nil || cache.get(p2) == nil || cache.get(p3) == nil {
		t.Fatal("真实 PNG 位图解码不应返回 nil")
	}
	if cache.len() != 3 || decodeCount != 3 {
		t.Fatalf("预期缓存 3 项且解码 3 次: len=%d decode=%d", cache.len(), decodeCount)
	}

	// 访问 p1 刷新其活跃度（不应触发重复解码），此时最久未访问应为 p2
	if cache.get(p1) == nil || decodeCount != 3 {
		t.Fatalf("命中缓存不应重新解码: decode=%d", decodeCount)
	}

	// 插入 p4：应淘汰 p2，保留 p1/p3/p4
	if cache.get(p4) == nil {
		t.Fatal("解码 p4 失败")
	}
	if cache.len() != 3 {
		t.Fatalf("超出上限后缓存长度应维持 3: got=%d", cache.len())
	}
	if len(evicted) != 1 || evicted[0] != p2 {
		t.Fatalf("应淘汰最久未访问的 p2: evicted=%v want=%s", evicted, p2)
	}

	// p1 仍在缓存，p2 已被淘汰需要重解码
	if cache.get(p1) == nil || decodeCount != 4 {
		t.Fatalf("p1 应仍命中缓存: decode=%d", decodeCount)
	}
	if cache.get(p2) == nil || decodeCount != 5 {
		t.Fatalf("p2 淘汰后再次访问应触发重解码: decode=%d", decodeCount)
	}

	// clear 应释放并清空所有缓存项
	cache.clear()
	if cache.len() != 0 {
		t.Fatalf("clear 后缓存应为空: len=%d", cache.len())
	}
}

// TestS5DrawAssetArtworkThumbPriority 验证缩略图 ready → 图片原图解码 → 类型图标/占位三级优先级。
func TestS5DrawAssetArtworkThumbPriority(t *testing.T) {
	dir := t.TempDir()
	thumbFile := writeSolidPNG(t, dir, "thumb.png", color.RGBA{R: 10, G: 180, B: 160, A: 255})
	origFile := writeSolidPNG(t, dir, "orig.png", color.RGBA{R: 220, G: 40, B: 40, A: 255})
	videoFile := filepath.Join(dir, "clip.mp4")
	if err := os.WriteFile(videoFile, []byte("fake-mp4-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	origResolver := itemThumbResolver
	t.Cleanup(func() { itemThumbResolver = origResolver })

	t.Run("缩略图ready时优先解码缩略图且不碰原图", func(t *testing.T) {
		var decoded []string
		cache := newBitmapCache()
		cache.decodeFn = func(path string) *ui.Bitmap {
			decoded = append(decoded, path)
			return decodeScaledBitmapFromDisk(path)
		}
		itemThumbResolver = func(model.AssetItem) (model.OCRStatusKind, string) {
			return model.OCRStatusReady, thumbFile
		}
		item := model.AssetItem{
			ID:            "item-thumb-ready",
			Kind:          model.AssetKindImage,
			LocalFilePath: origFile,
		}
		if bmp := resolveArtworkBitmap(cache, item); bmp == nil {
			t.Fatal("ready 缩略图应解码成功")
		}
		if len(decoded) != 1 || decoded[0] != thumbFile {
			t.Fatalf("应只解码缩略图而不触碰原图: decoded=%v", decoded)
		}
	})

	t.Run("图片缩略图未就绪时回退解码原图", func(t *testing.T) {
		var decoded []string
		cache := newBitmapCache()
		cache.decodeFn = func(path string) *ui.Bitmap {
			decoded = append(decoded, path)
			return decodeScaledBitmapFromDisk(path)
		}
		itemThumbResolver = func(model.AssetItem) (model.OCRStatusKind, string) {
			return model.OCRStatusPending, thumbFile
		}
		item := model.AssetItem{
			ID:            "item-img-pending",
			Kind:          model.AssetKindImage,
			LocalFilePath: origFile,
		}
		if bmp := resolveArtworkBitmap(cache, item); bmp == nil {
			t.Fatal("图片缩略图未就绪时应回退解码原图")
		}
		if len(decoded) != 1 || decoded[0] != origFile {
			t.Fatalf("应回退解码原图: decoded=%v", decoded)
		}
	})

	t.Run("非图片缩略图未就绪时不解码原文件，就绪后解码缩略图", func(t *testing.T) {
		var decoded []string
		cache := newBitmapCache()
		cache.decodeFn = func(path string) *ui.Bitmap {
			decoded = append(decoded, path)
			return decodeScaledBitmapFromDisk(path)
		}
		itemThumbResolver = func(model.AssetItem) (model.OCRStatusKind, string) {
			return model.OCRStatusPending, ""
		}
		item := model.AssetItem{
			ID:            "item-video",
			Kind:          model.AssetKindVideo,
			LocalFilePath: videoFile,
		}
		if bmp := resolveArtworkBitmap(cache, item); bmp != nil {
			t.Fatal("非图片无缩略图时不应返回位图")
		}
		if len(decoded) != 0 {
			t.Fatalf("非图片无缩略图时绝不应尝试读取原文件: decoded=%v", decoded)
		}

		// 缩略图就绪后，视频卡片应走缩略图位图
		itemThumbResolver = func(model.AssetItem) (model.OCRStatusKind, string) {
			return model.OCRStatusReady, thumbFile
		}
		if bmp := resolveArtworkBitmap(cache, item); bmp == nil {
			t.Fatal("非图片缩略图就绪后应正常解码缩略图")
		}
		if len(decoded) != 1 || decoded[0] != thumbFile {
			t.Fatalf("应仅解码缩略图路径: decoded=%v", decoded)
		}
	})
}

type uiTestThumbQueue struct {
	queue         []core.ThumbJob
	completedJobs []core.ThumbJob
	nextCalls     int
	completeCalls int
	timeout       time.Duration
	runFn         func(ctx context.Context, job core.ThumbJob) (ocrhelper.OCRHelperResult, error)
}

func (q *uiTestThumbQueue) NextThumbJob() (core.ThumbJob, bool, error) {
	q.nextCalls++
	if len(q.queue) == 0 {
		return core.ThumbJob{}, false, nil
	}
	job := q.queue[0]
	q.queue = q.queue[1:]
	return job, true, nil
}

func (q *uiTestThumbQueue) CompleteThumb(job core.ThumbJob, res ocrhelper.OCRHelperResult, runErr error) error {
	q.completeCalls++
	q.completedJobs = append(q.completedJobs, job)
	return nil
}

func (q *uiTestThumbQueue) RetryThumb(id string) error {
	return nil
}

func (q *uiTestThumbQueue) ThumbContext() (context.Context, context.CancelFunc) {
	d := q.timeout
	if d <= 0 {
		d = 5 * time.Second
	}
	return context.WithTimeout(context.Background(), d)
}

func (q *uiTestThumbQueue) RunThumbJob(ctx context.Context, job core.ThumbJob) (ocrhelper.OCRHelperResult, error) {
	return q.runFn(ctx, job)
}

// TestS5PumpThumbConcurrencyAndGuards 验证 pumpThumb 并发上限 2、自动续拉、切库 thumbGeneration 防护与负缓存清理。
func TestS5PumpThumbConcurrencyAndGuards(t *testing.T) {
	ctrl, libDir := newUITestController(t)

	var active atomic.Int32
	var maxActive atomic.Int32
	startedCh := make(chan string, 4)
	releaseCh := make(chan struct{})
	var releaseOnce sync.Once

	queue := &uiTestThumbQueue{
		timeout: 5 * time.Second,
		runFn: func(ctx context.Context, job core.ThumbJob) (ocrhelper.OCRHelperResult, error) {
			if _, ok := ctx.Deadline(); !ok {
				return ocrhelper.OCRHelperResult{}, errors.New("缺少超时 deadline")
			}
			cur := active.Add(1)
			for {
				prev := maxActive.Load()
				if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
					break
				}
			}
			startedCh <- job.ItemID
			<-releaseCh
			active.Add(-1)
			return ocrhelper.OCRHelperResult{Status: "ready"}, nil
		},
	}

	thumbsDir := filepath.Join(libDir, ".assetry", "thumbs")
	for i := 1; i <= 3; i++ {
		id := fmt.Sprintf("thumb-item-%d", i)
		queue.queue = append(queue.queue, core.ThumbJob{
			ItemID:       id,
			Revision:     int64(i),
			AbsolutePath: filepath.Join(libDir, "files", fmt.Sprintf("f-%d.png", i)),
			OutPath:      filepath.Join(thumbsDir, id+".jpg.tmp"),
		})
	}
	// 预先为第一条塞入负缓存（模拟之前文件尚未生成时尝试读过一次），完成后应自动清除
	firstFinalThumb := filepath.Join(thumbsDir, "thumb-item-1.jpg")
	if got := ctrl.bitmaps.get(firstFinalThumb); got != nil {
		t.Fatal("不存在的缩略图路径预期返回 nil")
	}
	if ctrl.bitmaps.len() != 1 {
		t.Fatalf("预期写入 1 条负缓存: got=%d", ctrl.bitmaps.len())
	}

	mainCh := make(chan func(), 16)
	ctrl.thumbQueueOverride = queue
	ctrl.thumbDispatch = func(fn func()) { mainCh <- fn }

	// 1) 启动 pumpThumb：并发上限 2，第 3 条等待前 2 条回传
	ctrl.pumpThumb()
	if ctrl.thumbInFlight != maxThumbConcurrency {
		t.Fatalf("缩略图并发数应为 %d: got=%d", maxThumbConcurrency, ctrl.thumbInFlight)
	}
	for i := 0; i < 2; i++ {
		select {
		case <-startedCh:
		case <-time.After(2 * time.Second):
			t.Fatalf("等待第 %d 个缩略图 worker 启动超时", i+1)
		}
	}
	select {
	case extra := <-startedCh:
		t.Fatalf("超过并发上限 2，不应启动第 3 个缩略图 worker: %s", extra)
	case <-time.After(60 * time.Millisecond):
	}

	// 放行并执行全部 3 次主线程回调
	releaseOnce.Do(func() { close(releaseCh) })
	for completed := 0; completed < 3; completed++ {
		select {
		case fn := <-mainCh:
			fn()
		case <-time.After(2 * time.Second):
			t.Fatalf("等待第 %d 次缩略图完成回调超时", completed+1)
		}
	}

	if maxActive.Load() != 2 {
		t.Fatalf("缩略图最大并发应为 2: got=%d", maxActive.Load())
	}
	if ctrl.thumbInFlight != 0 || queue.completeCalls != 3 {
		t.Fatalf("3 条缩略图均应完成: inFlight=%d completeCalls=%d", ctrl.thumbInFlight, queue.completeCalls)
	}
	if ctrl.bitmaps.len() != 0 {
		t.Fatalf("缩略图完成后应清除对应路径旧/负缓存: len=%d", ctrl.bitmaps.len())
	}

	// 2) 切库代际防护：在途任务返回时若 thumbGeneration 已递增，丢弃 CompleteThumb
	blockStale := make(chan struct{})
	queue.runFn = func(ctx context.Context, job core.ThumbJob) (ocrhelper.OCRHelperResult, error) {
		<-blockStale
		return ocrhelper.OCRHelperResult{Status: "ready"}, nil
	}
	queue.queue = append(queue.queue, core.ThumbJob{ItemID: "stale-thumb", Revision: 9})
	ctrl.pumpThumb()
	if ctrl.thumbInFlight != 1 {
		t.Fatalf("应启动 1 个在途缩略图任务: got=%d", ctrl.thumbInFlight)
	}
	ctrl.thumbGeneration++
	close(blockStale)
	select {
	case fn := <-mainCh:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("等待过期缩略图回调超时")
	}
	if queue.completeCalls != 3 {
		t.Fatalf("切库后过期缩略图任务不应调用 CompleteThumb: got=%d want=3", queue.completeCalls)
	}

	// 3) 离线与 quitting 防护：不再领取新任务
	ctrl.store.IsLibraryDisconnected = true
	queue.queue = append(queue.queue, core.ThumbJob{ItemID: "offline-thumb", Revision: 10})
	prevNext := queue.nextCalls
	ctrl.pumpThumb()
	if queue.nextCalls != prevNext || ctrl.thumbInFlight != 0 {
		t.Fatalf("库离线时不应领取缩略图任务: nextCalls %d->%d inFlight=%d", prevNext, queue.nextCalls, ctrl.thumbInFlight)
	}
	ctrl.store.IsLibraryDisconnected = false
	ctrl.quitting = true
	ctrl.pumpThumb()
	if queue.nextCalls != prevNext || ctrl.thumbInFlight != 0 {
		t.Fatalf("quitting 时不应领取缩略图任务: nextCalls %d->%d inFlight=%d", prevNext, queue.nextCalls, ctrl.thumbInFlight)
	}
}

// TestS5RescanButtonAndOfflineBanner 验证侧栏底部账户卡片上弹菜单「重新扫描」、对账横幅汇总与独立真实「库离线」横幅。
func TestS5RescanButtonAndOfflineBanner(t *testing.T) {
	ctrl, _ := newUITestController(t)
	ctrl.ensurePrefs()
	ctrl.prefs.Account.DisplayName = "测试本地用户"

	// 1) 通过侧栏底部账户卡片打开上弹菜单点击「重新扫描」：先测多计数汇总，再测无变化汇总，再测普通错误提示
	reconcileCalls := 0
	var nextRes core.ReconcileResult
	var nextErr error
	ctrl.reconcileOverride = func() (core.ReconcileResult, error) {
		reconcileCalls++
		return nextRes, nextErr
	}

	tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
	tester.Frame()

	clickRescanViaAccountMenu := func(step string) {
		t.Helper()
		if !ctrl.isAccountMenuOpen {
			if err := tester.Click("测试本地用户"); err != nil {
				t.Fatalf("[%s] 点击侧栏底部账户卡片失败: %v", step, err)
			}
			tester.Frame()
		}
		if _, ok := tester.Find("重新扫描"); !ok {
			t.Fatalf("[%s] 账户卡片上弹菜单应展示「重新扫描」", step)
		}
		if err := tester.Click("重新扫描"); err != nil {
			t.Fatalf("[%s] 点击菜单「重新扫描」失败: %v", step, err)
		}
		tester.Frame()
	}

	nextRes = core.ReconcileResult{Added: 2, Missing: 1, Restored: 1, Renamed: 1, Updated: 3}
	clickRescanViaAccountMenu("多计数汇总")
	if reconcileCalls != 1 {
		t.Fatalf("点击应触发一次对账: got=%d", reconcileCalls)
	}
	wantToast := "重新扫描完成：新增 2、缺失 1、恢复 1、改名 1、更新 3"
	if ctrl.view.MainBannerToast != wantToast {
		t.Fatalf("对账汇总横幅文案不符: got=%q want=%q", ctrl.view.MainBannerToast, wantToast)
	}

	nextRes = core.ReconcileResult{}
	clickRescanViaAccountMenu("无变化汇总")
	if ctrl.view.MainBannerToast != "重新扫描完成：资产库已是最新状态" {
		t.Fatalf("无变化时横幅文案不符: got=%q", ctrl.view.MainBannerToast)
	}

	nextErr = errors.New("模拟扫描磁盘 I/O 异常")
	clickRescanViaAccountMenu("磁盘异常")
	if !strings.Contains(ctrl.view.MainBannerToast, "重新扫描失败：模拟扫描磁盘 I/O 异常") {
		t.Fatalf("普通错误应展示在横幅提示中: got=%q", ctrl.view.MainBannerToast)
	}

	// 2) 真实库离线（不触碰 AnomalyMode）：应展示独立离线横幅且不出现演练恢复按钮
	nextErr = nil
	ctrl.reconcileOverride = func() (core.ReconcileResult, error) {
		reconcileCalls++
		ctrl.store.IsLibraryDisconnected = true
		return core.ReconcileResult{}, errors.New("库根目录不可达，已进入库离线只读态")
	}
	clickRescanViaAccountMenu("触发离线")
	if ctrl.view.AnomalyMode != AnomalyNone {
		t.Fatalf("真实离线不应修改原型演练开关 AnomalyMode: got=%s", ctrl.view.AnomalyMode)
	}
	tester.Frame()
	if _, ok := tester.Find("外接盘已拔出，当前库离线只读"); !ok {
		t.Fatal("真实库离线时主窗顶部应展示「外接盘已拔出，当前库离线只读」横幅")
	}
	if _, ok := tester.Find("重新检测"); !ok {
		t.Fatal("离线横幅应展示「重新检测」按钮")
	}
	if _, ok := tester.Find("退出失联演示并恢复"); ok {
		t.Fatal("真实库离线（AnomalyMode=none）不应混入演练专用的「退出失联演示并恢复」按钮")
	}

	// 3) 模拟插回外接盘后点横幅「重新检测」：恢复在线并关闭离线横幅
	ctrl.reconcileOverride = func() (core.ReconcileResult, error) {
		reconcileCalls++
		ctrl.store.IsLibraryDisconnected = false
		return core.ReconcileResult{Restored: 1}, nil
	}
	if err := tester.Click("重新检测"); err != nil {
		t.Fatalf("点击离线横幅「重新检测」失败: %v", err)
	}
	tester.Frame()
	if ctrl.store.IsLibraryDisconnected {
		t.Fatal("重新检测恢复后应清除离线标志")
	}
	if _, ok := tester.Find("外接盘已拔出，当前库离线只读"); ok {
		t.Fatal("恢复在线后离线横幅应消失")
	}
	if ctrl.view.MainBannerToast != "重新扫描完成：恢复 1" {
		t.Fatalf("恢复后横幅应汇总对账结果: got=%q", ctrl.view.MainBannerToast)
	}
}

// TestXGroupCardGalleryInspectorAndGroupDeleteUndo 验证 X 4 图推文在主窗画廊、搜索、检查器切图、分段图中文字、
// Quick Look 组内翻页以及整组删除 + 一键撤回全链路。
func TestXGroupCardGalleryInspectorAndGroupDeleteUndo(t *testing.T) {
	ctrl, libDir := newUITestController(t)

	// 构造 4 图 X 推文（真实 PNG）+ 1 条普通笔记
	pngPath := writeSolidPNG(t, libDir, "x-group-seed.png", color.RGBA{R: 60, G: 130, B: 190, A: 255})
	pngBytes, err := os.ReadFile(pngPath)
	if err != nil {
		t.Fatal(err)
	}
	syncItems := make([]model.ExternalSyncItem, 0, 4)
	for i := 0; i < 4; i++ {
		idx := i
		syncItems = append(syncItems, model.ExternalSyncItem{
			ExternalID:   fmt.Sprintf("8801#%d", i),
			TweetID:      "8801",
			Kind:         "image",
			Name:         fmt.Sprintf("X推文封面-%d.png", i+1),
			Note:         "这是 4 图设计灵感推文",
			URL:          "https://x.com/designer/status/8801",
			AuthorHandle: "designer",
			MediaIndex:   &idx,
			MediaTotal:   4,
			Image: &model.ExternalImageInput{
				URL:      fmt.Sprintf("https://pbs.twimg.com/media/8801-%d.png", i),
				FileName: fmt.Sprintf("X推文封面-%d.png", i+1),
				Bytes:    pngBytes,
			},
		})
	}
	report, err := ctrl.store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source:     model.ExternalSourceXBookmark,
		FolderName: "排版",
		Tags:       []string{"灵感"},
		Items:      syncItems,
	})
	if err != nil || report.Inserted != 4 {
		t.Fatalf("同步 4 图推文失败: report=%+v err=%v", report, err)
	}
	noteItem := ctrl.store.IngestTextOrURL("普通对照笔记", false)
	if noteItem == nil {
		t.Fatal("普通笔记入库失败")
	}

	// 给第 1 张和第 3 张图写入 OCR 文字（走真实 NextOCRJob → CompleteOCR 队列流程）
	var firstID, thirdID string
	for _, it := range ctrl.store.Items() {
		switch it.ExternalID {
		case "8801#0":
			firstID = it.ID
		case "8801#2":
			thirdID = it.ID
		}
	}
	if firstID == "" || thirdID == "" {
		t.Fatalf("缺少推文成员 ID: first=%q third=%q", firstID, thirdID)
	}
	for {
		job, ok, err := ctrl.store.NextOCRJob()
		if err != nil {
			t.Fatalf("领取 OCR 任务失败: %v", err)
		}
		if !ok {
			break
		}
		res := ocrhelper.OCRHelperResult{Status: "no_text"}
		switch job.ItemID {
		case firstID:
			res = ocrhelper.OCRHelperResult{Status: "ready", Text: "第一张封面标题"}
		case thirdID:
			res = ocrhelper.OCRHelperResult{Status: "ready", Text: "第三张独有关键词"}
		}
		if err := ctrl.store.CompleteOCR(job, res, nil); err != nil {
			t.Fatalf("写入 OCR 结果失败: %v", err)
		}
	}

	ctrl.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterCollections}
	ctrl.view.SelectedItemID = firstID
	tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
	tester.Frame()

	// 1. 主窗画廊：4 图推文只渲染 1 张卡，显示「1/4」；已彻底删除「有字」UI（OCR 识别与详情页「图中文字」区块保留）
	if _, ok := tester.Find("1/4"); !ok {
		t.Fatal("主窗 4 图组卡应显示「1/4」角标")
	}
	if _, ok := tester.Find("有字"); ok {
		t.Fatal("画廊卡片底栏已彻底删除「有字」UI，不应再显示")
	}

	// 2. 搜第 3 张图 OCR 文字：工具栏显示「找到 1 项」，画廊保留「1/4」
	ctrl.view.SearchQuery = "第三张独有关键词"
	tester.Frame()
	if _, ok := tester.Find("找到 1 项"); !ok {
		t.Fatal("搜索第 3 张图文字命中整组时工具栏应显示「找到 1 项」")
	}
	if _, ok := tester.Find("1/4"); !ok {
		t.Fatal("搜索第 3 张图命中后画廊仍应展示完整组「1/4」")
	}
	ctrl.view.SearchQuery = ""
	tester.Frame()

	// 3. 右侧详情栏：分段图中文字展示「图 1」「图 3」及文本，支持切换多图预览
	if _, ok := tester.Find("图 1"); !ok {
		t.Fatal("多图组详情栏应分段展示「图 1」")
	}
	if _, ok := tester.Find("图 3"); !ok {
		t.Fatal("多图组详情栏应分段展示「图 3」")
	}
	if _, ok := tester.Find("第三张独有关键词"); !ok {
		t.Fatal("多图组详情栏应展示第 3 张图的识别文字")
	}

	// 切换详情栏到第 2 张图（验证状态与顶部 2/4 角标联动）
	ctrl.inspGroupMemberIdx = 1
	tester.Frame()
	if _, ok := tester.Find("2/4"); !ok {
		t.Fatal("切换到第 2 张缩略图后详情栏预览角标应更新为「2/4」")
	}

	// 4. 打开 Quick Look：直接从 2/4 开始，按右方向键翻到 3/4，按 Esc 关闭
	if err := tester.Click("预览"); err != nil {
		t.Fatalf("点击详情栏「预览」失败: %v", err)
	}
	tester.Frame()
	if ctrl.qlGroupMemberIdx != 1 {
		t.Fatalf("Quick Look 应继承检查器当前成员下标 1: got=%d", ctrl.qlGroupMemberIdx)
	}
	tester.Key(0, ui.KeyRight)
	tester.Frame()
	if ctrl.qlGroupMemberIdx != 2 {
		t.Fatalf("Quick Look 按右方向键应在组内翻到下标 2: got=%d", ctrl.qlGroupMemberIdx)
	}
	if _, ok := tester.Find("3/4"); !ok {
		t.Fatal("Quick Look 翻到第 3 张图时顶栏应显示「3/4」")
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if ctrl.view.QuickLookItemID != "" {
		t.Fatalf("按 Esc 应关闭 Quick Look: got=%q", ctrl.view.QuickLookItemID)
	}

	// 5. 点「删除」整组删除 + 点横幅「撤回」一次恢复整组
	if err := tester.Click("删除"); err != nil {
		t.Fatalf("点击详情栏「删除」失败: %v", err)
	}
	tester.Frame()
	if got := len(ctrl.store.Items()); got != 1 {
		t.Fatalf("整组删除后库中应仅剩 1 条普通笔记: got=%d", got)
	}
	if ctrl.view.SelectedItemID != noteItem.ID {
		t.Fatalf("整组删除后应自动选中下一张卡 %s: got=%s", noteItem.ID, ctrl.view.SelectedItemID)
	}
	if _, ok := tester.Find("撤回"); !ok {
		t.Fatalf("整组删除后底部提示条应显示「撤回」按钮: toast=%q", ctrl.view.MainBannerToast)
	}

	if err := tester.Click("撤回"); err != nil {
		t.Fatalf("点击横幅「撤回」失败: %v", err)
	}
	tester.Frame()
	if got := len(ctrl.store.Items()); got != 5 {
		t.Fatalf("一次撤回应恢复整组 4 张图（总计 5 行）: got=%d", got)
	}
	if got := ctrl.view.TotalCount(ctrl.store); got != 2 {
		t.Fatalf("恢复整组后侧栏按组总数应回到 2: got=%d", got)
	}
	if _, ok := tester.Find("1/4"); !ok {
		t.Fatal("恢复整组后主窗画廊应重新展示「1/4」组卡")
	}
}
