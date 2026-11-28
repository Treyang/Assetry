package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestS2DeleteMovesFileIntoTrashAndRecordsPath 验证删除把托管文件移入废纸篓并写入软删除与废纸篓路径。
func TestS2DeleteMovesFileIntoTrashAndRecordsPath(t *testing.T) {
	store := newTestLibraryStore(t)
	src := filepath.Join(t.TempDir(), "交付说明.pdf")
	if err := os.WriteFile(src, []byte("pdf 内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	created := store.IngestFiles([]string{src}, false)
	if len(created) != 1 {
		t.Fatalf("入库失败: %+v", created)
	}
	item := created[0]
	insidePath := filepath.Join(store.CurrentLocation.RootPath, filepath.FromSlash(item.RelativePath))
	if _, err := os.Stat(insidePath); err != nil {
		t.Fatalf("入库副本不存在: %v", err)
	}

	outcome := store.DeleteItem(item.ID)
	if outcome != DeletePerformed {
		t.Fatalf("托管文件删除应直接执行: %v", outcome)
	}
	if _, err := os.Stat(insidePath); !os.IsNotExist(err) {
		t.Fatalf("删除后库内副本仍存在: %v", err)
	}
	if store.TotalCount() != 0 {
		t.Fatalf("删除后视图仍显示条目: %d", store.TotalCount())
	}

	// 文件真实进入注入的临时废纸篓
	trashRoot := tempTrashRoot(t, store)
	entries, err := os.ReadDir(trashRoot)
	if err != nil {
		t.Fatalf("读取临时废纸篓失败: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "交付说明.pdf" {
		t.Fatalf("废纸篓内文件不符合预期: %+v", entries)
	}
	trashPath := filepath.Join(trashRoot, "交付说明.pdf")

	dbID := parseDBID(item.ID)
	deletedAt := queryInt(t, store, `SELECT deleted_at FROM items WHERE id = ?`, dbID)
	if deletedAt < 1_600_000_000_000 {
		t.Fatalf("deleted_at 应为毫秒时间戳: %d", deletedAt)
	}
	if got := queryText(t, store, `SELECT trash_path FROM items WHERE id = ?`, dbID); got != trashPath {
		t.Fatalf("废纸篓路径未落库: got %q want %q", got, trashPath)
	}
	if got := queryInt(t, store, `SELECT COUNT(*) FROM items_fts WHERE rowid = ?`, dbID); got != 0 {
		t.Fatalf("软删除后 FTS 行应被移除: %d", got)
	}
	if !store.HasUndoableDelete() {
		t.Fatal("删除后应保留一步撤回")
	}
}

// TestS2UndoRestoresSameItemWithTagsNoteOCRAndFTS 验证撤回保留同一 id、标签、备注、OCR 文本并重建 FTS 行。
func TestS2UndoRestoresSameItemWithTagsNoteOCRAndFTS(t *testing.T) {
	store := newTestLibraryStore(t)
	png := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x11, 0x22}
	item := store.IngestImageBytes(png, ".png", false)
	if item == nil {
		t.Fatal("图片入库失败")
	}
	store.AddTag(item.ID, "设计")
	store.AddTag(item.ID, "排版")
	store.UpdateNote(item.ID, "这条备注必须在撤回后原样回来")
	if err := store.SetItemOCR(item.ID, OCRStatus{Kind: OCRStatusReady, Text: "WAL checkpoint 中文正文"}); err != nil {
		t.Fatalf("写入 OCR 失败: %v", err)
	}
	beforePtr := findItemByID(store, item.ID)
	if beforePtr == nil {
		t.Fatal("找不到待删除条目")
	}
	before := *beforePtr
	dbID := parseDBID(item.ID)
	ftsBefore := queryInt(t, store, `SELECT COUNT(*) FROM items_fts WHERE rowid = ? AND items_fts MATCH '"WAL" AND "checkpoint"'`, dbID)
	if ftsBefore != 1 {
		t.Fatalf("撤回前 OCR 正文未进入 FTS: %d", ftsBefore)
	}

	if outcome := store.DeleteItem(item.ID); outcome != DeletePerformed {
		t.Fatalf("删除失败: %v", outcome)
	}
	restored := store.UndoLastDelete()
	if restored == nil {
		t.Fatalf("撤回失败: %s", store.MainBannerToast)
	}
	if restored.ID != before.ID {
		t.Fatalf("撤回后 id 变化: got %s want %s", restored.ID, before.ID)
	}
	if len(restored.Tags) != 2 || !containsTag(restored.Tags, "设计") || !containsTag(restored.Tags, "排版") {
		t.Fatalf("撤回后标签未恢复: %v", restored.Tags)
	}
	if restored.Note != before.Note {
		t.Fatalf("撤回后备注未恢复: %q", restored.Note)
	}
	if restored.OCR.Kind != OCRStatusReady || restored.OCR.Text != before.OCR.Text {
		t.Fatalf("撤回后 OCR 文本未恢复: %+v", restored.OCR)
	}

	// 数据库层：软删除字段清空、FTS 行重建、标签关联仍在
	if got := queryInt(t, store, `SELECT COUNT(*) FROM items WHERE id = ? AND deleted_at IS NULL AND trash_path IS NULL`, dbID); got != 1 {
		t.Fatalf("撤回后软删除字段未清空: %d", got)
	}
	if got := queryInt(t, store, `SELECT COUNT(*) FROM items_fts WHERE rowid = ? AND items_fts MATCH '"WAL" AND "checkpoint"'`, dbID); got != 1 {
		t.Fatalf("撤回后 FTS 行未按 OCR 正文重建: %d", got)
	}
	if got := queryInt(t, store, `SELECT COUNT(*) FROM item_tags WHERE item_id = ?`, dbID); got != 2 {
		t.Fatalf("撤回后标签关联未保留: %d", got)
	}
	if got := queryText(t, store, `SELECT text FROM ocr_text WHERE item_id = ?`, dbID); got != "WAL checkpoint 中文正文" {
		t.Fatalf("撤回后 OCR 正文行未保留: %q", got)
	}

	// 文件真实放回原路径
	abs := filepath.Join(store.CurrentLocation.RootPath, filepath.FromSlash(restored.RelativePath))
	if _, err := os.Stat(abs); err != nil {
		t.Fatalf("撤回后文件未回到原位: %v", err)
	}
	trashRoot := tempTrashRoot(t, store)
	if entries, err := os.ReadDir(trashRoot); err == nil && len(entries) != 0 {
		t.Fatalf("撤回后废纸篓内仍留有文件: %+v", entries)
	}
	if store.TotalCount() != 1 {
		t.Fatalf("撤回后视图条目数异常: %d", store.TotalCount())
	}
	if store.HasUndoableDelete() {
		t.Fatal("撤回后不应保留可撤回快照")
	}
}

// TestS2UndoWhenOriginalPathOccupiedAddsSuffix 验证原路径被占用时撤回加后缀落位，并同步更新数据库相对路径。
func TestS2UndoWhenOriginalPathOccupiedAddsSuffix(t *testing.T) {
	store := newTestLibraryStore(t)
	src := filepath.Join(t.TempDir(), "方案.md")
	if err := os.WriteFile(src, []byte("原始内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	item := store.IngestFiles([]string{src}, false)[0]
	if outcome := store.DeleteItem(item.ID); outcome != DeletePerformed {
		t.Fatalf("删除失败: %v", outcome)
	}
	// 在原路径放一个新文件，模拟撤回前路径已被占用
	occupied := filepath.Join(store.CurrentLocation.FilesDirPath(), "方案.md")
	if err := os.WriteFile(occupied, []byte("占位新文件"), 0o644); err != nil {
		t.Fatal(err)
	}

	restored := store.UndoLastDelete()
	if restored == nil {
		t.Fatalf("撤回失败: %s", store.MainBannerToast)
	}
	if restored.RelativePath != "files/方案 (2).md" {
		t.Fatalf("原路径冲突时撤回应加后缀: %q", restored.RelativePath)
	}
	restoredAbs := filepath.Join(store.CurrentLocation.RootPath, filepath.FromSlash(restored.RelativePath))
	got, err := os.ReadFile(restoredAbs)
	if err != nil || string(got) != "原始内容" {
		t.Fatalf("撤回文件内容错误: %q err=%v", got, err)
	}
	if keep, err := os.ReadFile(occupied); err != nil || string(keep) != "占位新文件" {
		t.Fatalf("占位文件被覆盖: %q err=%v", keep, err)
	}
	if got := queryText(t, store, `SELECT rel_path FROM items WHERE id = ?`, parseDBID(item.ID)); got != "files/方案 (2).md" {
		t.Fatalf("撤回后数据库 rel_path 未更新: %q", got)
	}
}

// TestS2InPlaceDeleteRequiresExplicitConfirm 验证 in_place 条目删除前必须确认，且确认后仍可原样撤回。
func TestS2InPlaceDeleteRequiresExplicitConfirm(t *testing.T) {
	store := newTestLibraryStore(t)
	subDir := filepath.Join(store.CurrentLocation.RootPath, "原稿")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	data := []byte("用户自己的原稿内容")
	originalPath := filepath.Join(subDir, "原稿.txt")
	if err := os.WriteFile(originalPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	item := store.IngestFiles([]string{originalPath}, false)[0]
	store.AddTag(item.ID, "原稿")

	outcome := store.DeleteItem(item.ID)
	if outcome != DeleteNeedsInPlaceConfirm {
		t.Fatalf("in_place 删除应先要求确认: %v", outcome)
	}
	if _, err := os.Stat(originalPath); err != nil {
		t.Fatalf("未确认前不得删除用户文件: %v", err)
	}
	if store.TotalCount() != 1 {
		t.Fatalf("未确认前条目不应消失: %d", store.TotalCount())
	}
	if store.PendingInPlaceDelete == nil || store.PendingInPlaceDelete.ItemID != item.ID {
		t.Fatalf("未记录待确认的 in_place 删除: %+v", store.PendingInPlaceDelete)
	}
	if !strings.Contains(store.MainBannerToast, "库内原文件") {
		t.Fatalf("缺少 in_place 删除提示: %q", store.MainBannerToast)
	}

	// 取消后什么都不应发生
	store.CancelPendingInPlaceDelete()
	if store.PendingInPlaceDelete != nil {
		t.Fatal("取消后待确认状态未清除")
	}
	if _, err := os.Stat(originalPath); err != nil {
		t.Fatalf("取消后用户文件不应被删除: %v", err)
	}

	// 重新请求并确认
	if outcome := store.DeleteItem(item.ID); outcome != DeleteNeedsInPlaceConfirm {
		t.Fatalf("二次请求应仍要求确认: %v", outcome)
	}
	if outcome := store.ConfirmPendingInPlaceDelete(); outcome != DeletePerformed {
		t.Fatalf("确认后删除失败: %v", outcome)
	}
	if _, err := os.Stat(originalPath); !os.IsNotExist(err) {
		t.Fatalf("确认后用户文件应已移入废纸篓: %v", err)
	}
	dbID := parseDBID(item.ID)
	if got := queryText(t, store, `SELECT trash_path FROM items WHERE id = ?`, dbID); got == "" {
		t.Fatal("in_place 删除后废纸篓路径未落库")
	}

	restored := store.UndoLastDelete()
	if restored == nil {
		t.Fatalf("in_place 撤回失败: %s", store.MainBannerToast)
	}
	if restored.RelativePath != "原稿/原稿.txt" {
		t.Fatalf("in_place 撤回后相对路径错误: %q", restored.RelativePath)
	}
	back, err := os.ReadFile(originalPath)
	if err != nil || string(back) != string(data) {
		t.Fatalf("in_place 撤回文件内容错误: %q err=%v", back, err)
	}
	if len(restored.Tags) != 1 || restored.Tags[0] != "原稿" {
		t.Fatalf("in_place 撤回后标签未恢复: %v", restored.Tags)
	}
}

// TestS2DeleteAbortsWhenTrashFails 验证废纸篓失败时绝不静默软删除，条目与文件都保留。
func TestS2DeleteAbortsWhenTrashFails(t *testing.T) {
	store := newTestLibraryStore(t)
	src := filepath.Join(t.TempDir(), "重要文件.txt")
	if err := os.WriteFile(src, []byte("必须保住"), 0o644); err != nil {
		t.Fatal(err)
	}
	item := store.IngestFiles([]string{src}, false)[0]
	store.SetTrashService(failingTrashService{})

	outcome := store.DeleteItem(item.ID)
	if outcome != DeleteFailed {
		t.Fatalf("废纸篓失败应中止删除: %v", outcome)
	}
	if store.TotalCount() != 1 {
		t.Fatalf("废纸篓失败后条目不得消失: %d", store.TotalCount())
	}
	abs := filepath.Join(store.CurrentLocation.RootPath, filepath.FromSlash(item.RelativePath))
	if _, err := os.Stat(abs); err != nil {
		t.Fatalf("废纸篓失败后文件不得丢失: %v", err)
	}
	if got := queryInt(t, store, `SELECT COUNT(*) FROM items WHERE id = ? AND deleted_at IS NULL`, parseDBID(item.ID)); got != 1 {
		t.Fatal("废纸篓失败后不得写软删除")
	}
	if !strings.Contains(store.MainBannerToast, "废纸篓") {
		t.Fatalf("废纸篓失败提示缺失: %q", store.MainBannerToast)
	}
}

// TestS2NoteAndLinkDeleteUndoKeepFTS 验证不落文件的条目删除/撤回同样恢复 FTS 行。
func TestS2NoteAndLinkDeleteUndoKeepFTS(t *testing.T) {
	store := newTestLibraryStore(t)
	note := store.IngestTextOrURL("中文分词与短语检索的备注笔记", false)
	if note == nil {
		t.Fatal("笔记入库失败")
	}
	if outcome := store.DeleteItem(note.ID); outcome != DeletePerformed {
		t.Fatalf("笔记删除失败: %v", outcome)
	}
	if store.UndoLastDelete() == nil {
		t.Fatalf("笔记撤回失败: %s", store.MainBannerToast)
	}
	dbID := parseDBID(note.ID)
	if got := queryInt(t, store, `SELECT COUNT(*) FROM items_fts WHERE rowid = ? AND items_fts MATCH '"分 词"'`, dbID); got != 1 {
		t.Fatalf("笔记撤回后 FTS 行未重建: %d", got)
	}
}

// failingTrashService 模拟系统废纸篓不可用。
type failingTrashService struct{}

func (failingTrashService) MoveToTrash(string) (string, error) {
	return "", fmt.Errorf("模拟：系统废纸篓不可用")
}

func (failingTrashService) PutBack(string, string) error {
	return fmt.Errorf("模拟：系统废纸篓不可用")
}

// TestS2UndoNormalizationCollisionDoesNotOverwrite 验证撤回放回时，目标路径被 NFC/NFD
// 变体占用时绝不覆盖，原件与占位文件内容都必须完整保留。
func TestS2UndoNormalizationCollisionDoesNotOverwrite(t *testing.T) {
	store := newTestLibraryStore(t)
	const (
		nfdName = "cafe\u0301-方案.txt"
		nfcName = "caf\u00e9-方案.txt"
	)
	src := filepath.Join(t.TempDir(), nfdName)
	if err := os.WriteFile(src, []byte("原件内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	item := store.IngestFiles([]string{src}, false)[0]
	if outcome := store.DeleteItem(item.ID); outcome != DeletePerformed {
		t.Fatalf("删除失败: %v", outcome)
	}
	// 用另一个规范化形式在原路径放一个占位文件
	occupied := filepath.Join(store.CurrentLocation.FilesDirPath(), nfcName)
	if err := os.WriteFile(occupied, []byte("占位新文件"), 0o644); err != nil {
		t.Fatal(err)
	}

	restored := store.UndoLastDelete()
	if restored == nil {
		t.Fatalf("撤回失败: %s", store.MainBannerToast)
	}
	restoredAbs := filepath.Join(store.CurrentLocation.RootPath, filepath.FromSlash(restored.RelativePath))
	restoredBytes, err := os.ReadFile(restoredAbs)
	if err != nil || string(restoredBytes) != "原件内容" {
		t.Fatalf("撤回文件内容错误: %q err=%v", restoredBytes, err)
	}
	keepBytes, err := os.ReadFile(occupied)
	if err != nil || string(keepBytes) != "占位新文件" {
		t.Fatalf("占位文件被覆盖: %q err=%v", keepBytes, err)
	}
	if got := queryText(t, store, `SELECT rel_path FROM items WHERE id = ?`, parseDBID(item.ID)); got != restored.RelativePath {
		t.Fatalf("撤回后数据库 rel_path 与文件落位不一致: got %q want %q", got, restored.RelativePath)
	}
}

// TestS2UndoRollbackUpdatesTrashPath 验证撤回时数据库恢复失败、文件回滚进废纸篓后，
// 用系统返回的新路径同步更新撤回快照与数据库 trash_path（废纸篓同名自动改名场景）。
func TestS2UndoRollbackUpdatesTrashPath(t *testing.T) {
	store := newTestLibraryStore(t)
	src := filepath.Join(t.TempDir(), "凭证.txt")
	if err := os.WriteFile(src, []byte("不可丢的凭证内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	item := store.IngestFiles([]string{src}, false)[0]
	if outcome := store.DeleteItem(item.ID); outcome != DeletePerformed {
		t.Fatalf("删除失败: %v", outcome)
	}
	trashSvc, ok := store.trash.(*tempTrashService)
	if !ok {
		t.Fatalf("测试库未注入临时废纸篓实现: %T", store.trash)
	}
	oldTrashPath := filepath.Join(trashSvc.root, "凭证.txt")
	if _, err := os.Stat(oldTrashPath); err != nil {
		t.Fatalf("删除后文件未进废纸篓: %v", err)
	}
	// 模拟文件移出废纸篓后、回滚之前，废纸篓同名位置被另一个文件占用
	trashSvc.afterPutBack = func() {
		if err := os.WriteFile(oldTrashPath, []byte("占位：废纸篓里的同名文件"), 0o644); err != nil {
			t.Fatalf("准备废纸篓占位文件失败: %v", err)
		}
	}
	// 注入数据库恢复失败：撤回时间戳校验失败（可控注入，不弄坏真实库）
	store.SetClock(func() time.Time { return time.Time{} })
	if restored := store.UndoLastDelete(); restored != nil {
		t.Fatal("数据库恢复失败时不应报告撤回成功")
	}
	newTrashPath := filepath.Join(trashSvc.root, "凭证 (2).txt")
	snapshot := store.lastDeleted()
	if snapshot == nil {
		t.Fatal("回滚后应保留可撤回快照")
	}
	if snapshot.trashPath != newTrashPath {
		t.Fatalf("撤回快照未更新为系统返回的新路径: got %q want %q", snapshot.trashPath, newTrashPath)
	}
	if got := queryText(t, store, `SELECT trash_path FROM items WHERE id = ?`, parseDBID(item.ID)); got != newTrashPath {
		t.Fatalf("数据库 trash_path 未同步更新: got %q want %q", got, newTrashPath)
	}
	if got := queryInt(t, store, `SELECT deleted_at FROM items WHERE id = ?`, parseDBID(item.ID)); got <= 0 {
		t.Fatal("回滚后条目应保持软删除")
	}
	rolledBack, err := os.ReadFile(newTrashPath)
	if err != nil || string(rolledBack) != "不可丢的凭证内容" {
		t.Fatalf("回滚后的文件内容错误: %q err=%v", rolledBack, err)
	}
	placeholder, err := os.ReadFile(oldTrashPath)
	if err != nil || string(placeholder) != "占位：废纸篓里的同名文件" {
		t.Fatalf("废纸篓占位文件被覆盖: %q err=%v", placeholder, err)
	}
	if !strings.Contains(store.MainBannerToast, newTrashPath) {
		t.Fatalf("错误提示未写明文件当前位置: %q", store.MainBannerToast)
	}

	// 时钟恢复正常后再次撤回，应按更新后的新路径找回文件
	store.SetClock(func() time.Time { return time.Now() })
	restored := store.UndoLastDelete()
	if restored == nil {
		t.Fatalf("按更新后的废纸篓路径再次撤回失败: %s", store.MainBannerToast)
	}
	restoredAbs := filepath.Join(store.CurrentLocation.RootPath, filepath.FromSlash(restored.RelativePath))
	restoredBytes, err := os.ReadFile(restoredAbs)
	if err != nil || string(restoredBytes) != "不可丢的凭证内容" {
		t.Fatalf("再次撤回文件内容错误: %q err=%v", restoredBytes, err)
	}
}

// TestS2UndoRollbackKeepsMemorySnapshotWhenDatabaseUnavailable 验证数据库写不进去时，
// 回滚至少更新内存快照，并给出写明文件当前位置的明确错误。
func TestS2UndoRollbackKeepsMemorySnapshotWhenDatabaseUnavailable(t *testing.T) {
	store := newTestLibraryStore(t)
	src := filepath.Join(t.TempDir(), "备份.txt")
	if err := os.WriteFile(src, []byte("数据库坏掉也不能丢"), 0o644); err != nil {
		t.Fatal(err)
	}
	item := store.IngestFiles([]string{src}, false)[0]
	if outcome := store.DeleteItem(item.ID); outcome != DeletePerformed {
		t.Fatalf("删除失败: %v", outcome)
	}
	trashRoot := tempTrashRoot(t, store)
	oldTrashPath := filepath.Join(trashRoot, "备份.txt")
	// 可控注入数据库不可用：关闭连接后不再真正写库，也不会破坏库文件
	if err := store.db.Close(); err != nil {
		t.Fatalf("关闭数据库连接失败: %v", err)
	}
	t.Cleanup(func() { store.db = nil })

	if restored := store.UndoLastDelete(); restored != nil {
		t.Fatal("数据库不可用时不应报告撤回成功")
	}
	snapshot := store.lastDeleted()
	if snapshot == nil {
		t.Fatal("回滚后应保留可撤回快照")
	}
	if snapshot.trashPath == "" {
		t.Fatal("内存快照未记录废纸篓路径")
	}
	if _, err := os.Stat(snapshot.trashPath); err != nil {
		t.Fatalf("内存快照路径下没有文件: %v", err)
	}
	if snapshot.trashPath != oldTrashPath {
		t.Fatalf("无重名冲突时回滚路径应保持原名: got %q want %q", snapshot.trashPath, oldTrashPath)
	}
	if !strings.Contains(store.MainBannerToast, "废纸篓") || !strings.Contains(store.MainBannerToast, snapshot.trashPath) {
		t.Fatalf("错误提示未写明文件当前位置: %q", store.MainBannerToast)
	}
	rolledBack, err := os.ReadFile(snapshot.trashPath)
	if err != nil || string(rolledBack) != "数据库坏掉也不能丢" {
		t.Fatalf("回滚后的文件内容错误: %q err=%v", rolledBack, err)
	}
}

// uncertainTrashService 把文件移出原位后返回错误，模拟「系统调用报错但文件已离开原路径」的状态不明场景。
type uncertainTrashService struct {
	root string
}

// MoveToTrash 先移动文件再返回错误，用来验证删除流程不会用「原路径没有文件」推断移动成功。
func (s *uncertainTrashService) MoveToTrash(path string) (string, error) {
	if err := os.MkdirAll(s.root, 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(path, filepath.Join(s.root, filepath.Base(path))); err != nil {
		return "", err
	}
	return "", fmt.Errorf("模拟：移动结果不明")
}

// PutBack 模拟不可用。
func (s *uncertainTrashService) PutBack(string, string) error {
	return fmt.Errorf("模拟：不支持放回")
}

// TestS2DeleteDoesNotInferSuccessWhenTrashCallFails 验证废纸篓调用报错时不推断移动成功：
// 状态不明就明确报错并中止，不写软删除、不保留撤回快照。
func TestS2DeleteDoesNotInferSuccessWhenTrashCallFails(t *testing.T) {
	store := newTestLibraryStore(t)
	src := filepath.Join(t.TempDir(), "状态不明.txt")
	if err := os.WriteFile(src, []byte("内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	item := store.IngestFiles([]string{src}, false)[0]
	store.SetTrashService(&uncertainTrashService{root: t.TempDir()})

	if outcome := store.DeleteItem(item.ID); outcome != DeleteFailed {
		t.Fatalf("系统调用失败时不得推断移动成功: %v", outcome)
	}
	if store.HasUndoableDelete() {
		t.Fatal("状态不明时不得保留撤回快照")
	}
	if got := queryInt(t, store, `SELECT COUNT(*) FROM items WHERE id = ? AND deleted_at IS NULL`, parseDBID(item.ID)); got != 1 {
		t.Fatal("状态不明时不得写软删除")
	}
	if store.TotalCount() != 1 {
		t.Fatalf("条目应保留: %d", store.TotalCount())
	}
	if !strings.Contains(store.MainBannerToast, "不明") {
		t.Fatalf("应明确提示状态不明: %q", store.MainBannerToast)
	}
}

// TestS2DeleteRollbackFailureDoesNotClaimPreserved 验证文件回滚失败时不能再提示
// 「文件与条目均已保留」，必须写明文件仍在废纸篓。
func TestS2DeleteRollbackFailureDoesNotClaimPreserved(t *testing.T) {
	store := newTestLibraryStore(t)
	src := filepath.Join(t.TempDir(), "回滚失败.txt")
	if err := os.WriteFile(src, []byte("内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	item := store.IngestFiles([]string{src}, false)[0]
	trashSvc, ok := store.trash.(*tempTrashService)
	if !ok {
		t.Fatalf("测试库未注入临时废纸篓实现: %T", store.trash)
	}
	trashSvc.failNextPutBack = true
	// 注入数据库软删除失败：删除时间戳校验失败（可控注入，不弄坏真实库）
	store.SetClock(func() time.Time { return time.Time{} })
	if outcome := store.DeleteItem(item.ID); outcome != DeleteFailed {
		t.Fatalf("数据库失败时删除应失败: %v", outcome)
	}
	if strings.Contains(store.MainBannerToast, "文件与条目均已保留") {
		t.Fatalf("文件回滚失败时不得声称文件与条目均已保留: %q", store.MainBannerToast)
	}
	if !strings.Contains(store.MainBannerToast, "废纸篓") {
		t.Fatalf("提示未写明文件仍在废纸篓: %q", store.MainBannerToast)
	}
	if store.TotalCount() != 1 {
		t.Fatalf("条目应保留: %d", store.TotalCount())
	}
	if got := queryInt(t, store, `SELECT COUNT(*) FROM items WHERE id = ? AND deleted_at IS NULL`, parseDBID(item.ID)); got != 1 {
		t.Fatal("数据库失败后不得写软删除")
	}
}

// TestS2BannerUndoVisibilityDuringInPlaceConfirmAndCancel 验证 M3-c 提示条「撤回」按钮可见性：
//   - 托管删除后提示条可显示「撤回」；
//   - 在旧撤回快照仍存在时对 in_place 条目发起删除，待确认期间提示条不得显示「撤回」（旧快照不丢）；
//   - 点「取消」后提示条仍不得显示「撤回」；
//   - 点「确认移入废纸篓」后提示条显示已移入废纸篓并可显示「撤回」，撤回恢复的正是该 in_place 条目；
//   - 其他非删除提示覆盖横幅或刘海撤回 in_place 待确认时，提示条不误挂「撤回」。
func TestS2BannerUndoVisibilityDuringInPlaceConfirmAndCancel(t *testing.T) {
	store := newTestLibraryStore(t)

	// 1. 先导入并删除一条托管条目，制造已存在的 lastDeleted 快照
	managedSrc := filepath.Join(t.TempDir(), "旧托管素材.txt")
	if err := os.WriteFile(managedSrc, []byte("managed"), 0o644); err != nil {
		t.Fatal(err)
	}
	managedItem := store.IngestFiles([]string{managedSrc}, false)[0]

	inPlaceDir := filepath.Join(store.CurrentLocation.RootPath, "原稿")
	if err := os.MkdirAll(inPlaceDir, 0o755); err != nil {
		t.Fatal(err)
	}
	inPlacePath := filepath.Join(inPlaceDir, "重要原稿.txt")
	if err := os.WriteFile(inPlacePath, []byte("inplace-content"), 0o644); err != nil {
		t.Fatal(err)
	}
	inPlaceItem := store.IngestFiles([]string{inPlacePath}, false)[0]

	if outcome := store.DeleteItem(managedItem.ID); outcome != DeletePerformed {
		t.Fatalf("托管删除失败: %v", outcome)
	}
	if !store.HasUndoableDelete() || !store.CanUndoFromBanner() {
		t.Fatalf("托管删除后应可从提示条撤回: hasUndo=%v canBanner=%v toast=%q",
			store.HasUndoableDelete(), store.CanUndoFromBanner(), store.MainBannerToast)
	}

	// 2. 在旧撤回记录仍在时发起 in_place 删除：待确认期间提示条不得出现「撤回」
	if outcome := store.DeleteItem(inPlaceItem.ID); outcome != DeleteNeedsInPlaceConfirm {
		t.Fatalf("in_place 删除应要求确认: %v", outcome)
	}
	if !store.HasUndoableDelete() {
		t.Fatal("待确认期间不应擅自丢弃既有撤回快照（不影响 Cmd+Z/显式撤回语义）")
	}
	if store.CanUndoFromBanner() {
		t.Fatalf("in_place 待确认期间提示条不应展示「撤回」: toast=%q", store.MainBannerToast)
	}

	// 3. 取消待确认：取消后的提示条不得保留「撤回」按钮
	store.CancelPendingInPlaceDelete()
	if store.PendingInPlaceDelete != nil {
		t.Fatal("取消后应清空 PendingInPlaceDelete")
	}
	if store.CanUndoFromBanner() {
		t.Fatalf("取消 in_place 删除后提示条不应展示「撤回」: toast=%q", store.MainBannerToast)
	}

	// 4. 再次发起并确认：确认后提示条展示「已进系统废纸篓」且带「撤回」，撤回恢复的正是 in_place 条目
	if outcome := store.DeleteItem(inPlaceItem.ID); outcome != DeleteNeedsInPlaceConfirm {
		t.Fatalf("二次发起 in_place 删除应仍要求确认: %v", outcome)
	}
	if outcome := store.ConfirmPendingInPlaceDelete(); outcome != DeletePerformed {
		t.Fatalf("确认 in_place 删除失败: %v", outcome)
	}
	if !strings.Contains(store.MainBannerToast, "废纸篓") {
		t.Fatalf("确认删除后提示条应说明已移入废纸篓: %q", store.MainBannerToast)
	}
	if !store.CanUndoFromBanner() {
		t.Fatalf("确认移入废纸篓后提示条应展示「撤回」: toast=%q", store.MainBannerToast)
	}
	restored := store.UndoLastDelete()
	if restored == nil {
		t.Fatalf("撤回 in_place 删除失败: %s", store.MainBannerToast)
	}
	if restored.ID != inPlaceItem.ID {
		t.Fatalf("撤回应恢复刚确认删除的 in_place 条目: got %s want %s", restored.ID, inPlaceItem.ID)
	}
	if store.CanUndoFromBanner() {
		t.Fatal("恢复结果提示不应显示「撤回」按钮")
	}
	if !store.HasUndoableDelete() {
		t.Fatal("更早的删除快照仍应保留，供连续撤回")
	}

	// 5. 其他无关横幅覆盖（如新收容提示）后，提示条不再误挂「撤回」；刘海撤回 in_place 也不误挂主窗「撤回」
	note := store.IngestTextOrURL("临时文本", false)
	if note == nil {
		t.Fatal("文本入库失败")
	}
	if outcome := store.DeleteItem(note.ID); outcome != DeletePerformed {
		t.Fatalf("文本删除失败: %v", outcome)
	}
	if !store.CanUndoFromBanner() {
		t.Fatal("文本删除后提示条应展示「撤回」")
	}
	store.MainBannerToast = "已复制到剪贴板"
	if store.CanUndoFromBanner() {
		t.Fatal("非删除横幅不应误显示「撤回」")
	}
	store.UndoJustCapturedItem(inPlaceItem.ID)
	if store.PendingInPlaceDelete == nil || store.PendingInPlaceDelete.ItemID != inPlaceItem.ID {
		t.Fatalf("刘海撤回 in_place 应仅提示去主窗确认: %+v", store.PendingInPlaceDelete)
	}
	if store.CanUndoFromBanner() {
		t.Fatal("刘海触发 in_place 待确认后主窗提示条不应显示「撤回」")
	}
}
