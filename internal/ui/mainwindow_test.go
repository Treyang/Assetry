package appui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
