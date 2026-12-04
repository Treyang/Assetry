package core

import (
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestContinuousUndoRestoresEveryDeleteInReverseOrder 验证连续 Cmd+Z 的真实数据契约：
// 连续删除 3 条后按后进先出逐条恢复，文件内容、标签、备注、OCR 与 FTS 均保留。
func TestContinuousUndoRestoresEveryDeleteInReverseOrder(t *testing.T) {
	store := newTestLibraryStore(t)
	items := make([]model.AssetItem, 0, 3)
	for i, name := range []string{"甲", "乙", "丙"} {
		src := filepath.Join(t.TempDir(), name+".txt")
		content := []byte("必须保留的内容-" + name)
		if err := os.WriteFile(src, content, 0o644); err != nil {
			t.Fatal(err)
		}
		created := store.IngestFiles([]string{src}, false)
		if len(created) != 1 {
			t.Fatalf("第 %d 条入库失败: %s", i+1, banner(t, store))
		}
		item := created[0]
		store.AddTag(item.ID, "连续撤回")
		store.UpdateNote(item.ID, "备注-"+name)
		if err := store.SetItemOCR(item.ID, model.OCRStatus{Kind: model.OCRStatusReady, Text: "OCR-" + name}); err != nil {
			t.Fatal(err)
		}
		items = append(items, item)
		if outcome := store.DeleteItem(item.ID); outcome != DeletePerformed {
			t.Fatalf("第 %d 条删除失败: %v", i+1, outcome)
		}
	}
	if store.TotalCount() != 0 {
		t.Fatalf("三条应都已隐藏: %d", store.TotalCount())
	}

	for i := len(items) - 1; i >= 0; i-- {
		want := items[i]
		restored := store.UndoLastDelete()
		if restored == nil {
			t.Fatalf("第 %d 次撤回失败: %s", len(items)-i, banner(t, store))
		}
		if restored.ID != want.ID {
			t.Fatalf("撤回顺序错误: got %s want %s", restored.ID, want.ID)
		}
		if restored.Note != "备注-"+[]string{"甲", "乙", "丙"}[i] || !containsTag(restored.Tags, "连续撤回") {
			t.Fatalf("备注或标签未恢复: %+v", restored)
		}
		if restored.OCR.Text != "OCR-"+[]string{"甲", "乙", "丙"}[i] {
			t.Fatalf("OCR 未恢复: %+v", restored.OCR)
		}
		abs := filepath.Join(store.CurrentLocation.RootPath, filepath.FromSlash(restored.RelativePath))
		got, err := os.ReadFile(abs)
		if err != nil || string(got) != "必须保留的内容-"+[]string{"甲", "乙", "丙"}[i] {
			t.Fatalf("文件未原样恢复: %q err=%v", got, err)
		}
		q := newTestQuery()
		q.text = "OCR"
		found := false
		for _, item := range q.items(store) {
			if item.ID == want.ID {
				found = true
			}
		}
		if !found {
			t.Fatalf("第 %d 次撤回后 FTS 未命中 %s", len(items)-i, want.ID)
		}
	}
	if store.HasUndoableDelete() {
		t.Fatal("三条全部撤回后不应再有可撤回记录")
	}
}

// TestContinuousUndoFailedRestoreStaysOnStack 验证连续撤回中途失败时不丢失败快照，
// 也不能跳过它去恢复更早的条目。
func TestContinuousUndoFailedRestoreStaysOnStack(t *testing.T) {
	store := newTestLibraryStore(t)
	items := make([]model.AssetItem, 0, 2)
	for _, name := range []string{"旧条目", "新条目"} {
		item := store.IngestTextOrURL("连续撤回 "+name, false)
		if item == nil {
			t.Fatal("入库失败")
		}
		items = append(items, *item)
		if outcome := store.DeleteItem(item.ID); outcome != DeletePerformed {
			t.Fatalf("删除失败: %v", outcome)
		}
	}

	// 零时间会使 restoreItem 的可控校验失败，快照必须留在栈顶。
	store.SetClock(func() time.Time { return time.Time{} })
	if restored := store.UndoLastDelete(); restored != nil {
		t.Fatal("数据库恢复失败时不应返回成功")
	}
	store.SetClock(time.Now)
	restored := store.UndoLastDelete()
	if restored == nil || restored.ID != items[1].ID {
		t.Fatalf("应重试失败的新条目，不能跳到旧条目: %+v", restored)
	}
	if restored := store.UndoLastDelete(); restored == nil || restored.ID != items[0].ID {
		t.Fatalf("新条目恢复后才可继续旧条目: %+v", restored)
	}
}

// TestContinuousUndoJustCapturedDoesNotPolluteStack 验证刘海整理撤回不污染删除栈。
func TestContinuousUndoJustCapturedDoesNotPolluteStack(t *testing.T) {
	store := newTestLibraryStore(t)
	deleted := store.IngestTextOrURL("待撤回删除", false)
	if outcome := store.DeleteItem(deleted.ID); outcome != DeletePerformed {
		t.Fatalf("删除失败: %v", outcome)
	}
	captured := store.IngestTextOrURL("刚收容撤回", false)
	store.UndoJustCapturedItem(captured.ID)
	if !store.HasUndoableDelete() {
		t.Fatal("刘海整理撤回不应清掉此前的删除快照")
	}
	restored := store.UndoLastDelete()
	if restored == nil || restored.ID != deleted.ID {
		t.Fatalf("应恢复此前的删除: %+v", restored)
	}
}

// TestContinuousUndoFailedLibrarySwitchClearsUndoState 验证切库即使失败，也不能把旧库的
// 撤回快照和待确认删除带进新库，更不能把旧库废纸篓文件放到新库目录。
func TestContinuousUndoFailedLibrarySwitchClearsUndoState(t *testing.T) {
	store := newTestLibraryStore(t)
	src := filepath.Join(t.TempDir(), "旧库文件.txt")
	if err := os.WriteFile(src, []byte("旧库内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	deleted := store.IngestFiles([]string{src}, false)[0]
	if outcome := store.DeleteItem(deleted.ID); outcome != DeletePerformed {
		t.Fatalf("删除失败: %v", outcome)
	}
	trashPath := store.lastDeleted().trashPath

	inPlacePath := filepath.Join(store.CurrentLocation.RootPath, "待确认原稿.txt")
	if err := os.WriteFile(inPlacePath, []byte("待确认内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	pending := store.IngestFiles([]string{inPlacePath}, false)[0]
	if outcome := store.DeleteItem(pending.ID); outcome != DeleteNeedsInPlaceConfirm {
		t.Fatalf("原文件删除应先进入待确认状态: %v", outcome)
	}

	brokenRoot := t.TempDir()
	brokenLoc := libfs.NewLibraryLocation(brokenRoot)
	if err := libfs.PrepareLibraryStructure(brokenLoc); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(brokenLoc.DatabasePath(), []byte("不是 SQLite 数据库"), 0o644); err != nil {
		t.Fatal(err)
	}
	if store.SelectDirectory(brokenRoot, false) {
		t.Fatal("损坏的新库不应挂载成功")
	}
	if restored := store.UndoLastDelete(); restored != nil {
		t.Errorf("切库失败后不得恢复旧库删除: %+v", restored)
	}
	if store.HasUndoableDelete() {
		t.Error("切库失败后不应残留旧库撤回栈")
	}
	if store.PendingInPlaceDelete != nil {
		t.Errorf("切库失败后不应残留旧库待确认删除: %+v", store.PendingInPlaceDelete)
	}
	if _, err := os.Stat(trashPath); err != nil {
		t.Errorf("旧库文件应仍在原废纸篓位置: %v", err)
	}
	if _, err := os.Stat(filepath.Join(brokenRoot, filepath.FromSlash(deleted.RelativePath))); !os.IsNotExist(err) {
		t.Errorf("旧库文件不得放入新库: %v", err)
	}
}

// TestContinuousUndoUnavailableDatabaseDoesNotPopSnapshot 验证数据库连接不可用时，
// 撤回不得移动文件、出栈或报告成功，修复连接后仍可重试同一条记录。
func TestContinuousUndoUnavailableDatabaseDoesNotPopSnapshot(t *testing.T) {
	store := newTestLibraryStore(t)
	src := filepath.Join(t.TempDir(), "数据库不可用.txt")
	if err := os.WriteFile(src, []byte("不能丢"), 0o644); err != nil {
		t.Fatal(err)
	}
	item := store.IngestFiles([]string{src}, false)[0]
	if outcome := store.DeleteItem(item.ID); outcome != DeletePerformed {
		t.Fatalf("删除失败: %v", outcome)
	}
	snap := store.lastDeleted()
	store.closeDatabaseQuietly()

	if restored := store.UndoLastDelete(); restored != nil {
		t.Fatalf("数据库不可用时不应报告撤回成功: %+v", restored)
	}
	if store.lastDeleted() != snap {
		t.Fatal("数据库不可用时应保留原撤回快照")
	}
	if !strings.Contains(banner(t, store), "数据库不可用") {
		t.Fatalf("应明确提示数据库不可用: %q", banner(t, store))
	}
	if _, err := os.Stat(snap.trashPath); err != nil {
		t.Fatalf("数据库不可用时文件不得离开废纸篓: %v", err)
	}
}

// TestContinuousUndoRejectsSnapshotFromAnotherLibrary 验证即使状态异常地混入其他库快照，
// 撤回也会在校验阶段中止，不触碰当前库文件或数据库。
func TestContinuousUndoRejectsSnapshotFromAnotherLibrary(t *testing.T) {
	store := newTestLibraryStore(t)
	src := filepath.Join(t.TempDir(), "跨库保护.txt")
	if err := os.WriteFile(src, []byte("仍属旧库"), 0o644); err != nil {
		t.Fatal(err)
	}
	item := store.IngestFiles([]string{src}, false)[0]
	if outcome := store.DeleteItem(item.ID); outcome != DeletePerformed {
		t.Fatalf("删除失败: %v", outcome)
	}
	snap := store.lastDeleted()
	otherLoc := libfs.NewLibraryLocation(t.TempDir())
	if err := libfs.PrepareLibraryStructure(otherLoc); err != nil {
		t.Fatal(err)
	}
	store.CurrentLocation = &otherLoc

	if restored := store.UndoLastDelete(); restored != nil {
		t.Fatalf("其他库的快照不得在当前库撤回: %+v", restored)
	}
	if store.lastDeleted() != snap {
		t.Fatal("库身份校验失败时不得出栈")
	}
	if !strings.Contains(banner(t, store), "不属于当前资产库") {
		t.Fatalf("应明确提示快照不属于当前库: %q", banner(t, store))
	}
	if _, err := os.Stat(snap.trashPath); err != nil {
		t.Fatalf("库身份校验失败时文件不得离开废纸篓: %v", err)
	}
	if _, err := os.Stat(filepath.Join(otherLoc.RootPath, filepath.FromSlash(item.RelativePath))); !os.IsNotExist(err) {
		t.Fatalf("不得把快照文件写入其他库: %v", err)
	}
}

// TestContinuousUndoNotchInPlaceConfirmDoesNotPolluteStack 验证刘海整理撤回原文件时，
// 主窗确认只完成本次撤除，不把该操作追加到连续删除撤回栈。
func TestContinuousUndoNotchInPlaceConfirmDoesNotPolluteStack(t *testing.T) {
	store := newTestLibraryStore(t)
	previous := store.IngestTextOrURL("此前的普通删除", false)
	if outcome := store.DeleteItem(previous.ID); outcome != DeletePerformed {
		t.Fatalf("删除失败: %v", outcome)
	}

	originalPath := filepath.Join(store.CurrentLocation.RootPath, "刘海原稿.txt")
	if err := os.WriteFile(originalPath, []byte("用户原稿"), 0o644); err != nil {
		t.Fatal(err)
	}
	captured := store.IngestFiles([]string{originalPath}, false)[0]
	store.UndoJustCapturedItem(captured.ID)
	if store.PendingInPlaceDelete == nil {
		t.Fatal("刘海撤回原文件应进入待确认状态")
	}
	if outcome := store.ConfirmPendingInPlaceDelete(); outcome != DeletePerformed {
		t.Fatalf("确认撤回失败: %v", outcome)
	}
	if got := len(store.deleteUndoStack); got != 1 {
		t.Fatalf("刘海确认不得追加连续撤回记录: got %d want 1", got)
	}
	if canUndoFromBanner(t, store) {
		t.Fatal("刘海整理撤回的提示不得绑定此前删除的撤回按钮")
	}
	if _, err := os.Stat(originalPath); !os.IsNotExist(err) {
		t.Fatalf("确认后原文件应已移入废纸篓: %v", err)
	}
	restored := store.UndoLastDelete()
	if restored == nil || restored.ID != previous.ID {
		t.Fatalf("连续撤回应恢复此前的普通删除: %+v", restored)
	}
}
