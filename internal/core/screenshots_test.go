package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"assetry/internal/core/model"

	"github.com/egoist/mygo/plugins/sqlite"
)

// screenshotFixture 是一套真实的 Hub 库 + 可拨动的时钟，用于按 created_at 造 3/6/12 个月前的截屏。
type screenshotFixture struct {
	t     *testing.T
	store *LibraryStore
	mount model.Mount
	now   time.Time
}

func newScreenshotFixture(t *testing.T) *screenshotFixture {
	t.Helper()
	store := NewLibraryStore()
	t.Cleanup(func() { store.Close() })
	store.SetTrashService(newTempTrashService(t))
	if err := store.OpenHub(filepath.Join(t.TempDir(), "hub")); err != nil {
		t.Fatalf("OpenHub 失败: %v", err)
	}
	mount, ok := store.ScreenshotsMount()
	if !ok {
		t.Fatal("缺少内置截屏挂载")
	}
	return &screenshotFixture{t: t, store: store, mount: mount, now: time.Now()}
}

// add 在指定月数前写入一张截屏并完成真实挂载扫描，返回条目。
func (f *screenshotFixture) add(monthsAgo int, name string) model.AssetItem {
	f.t.Helper()
	at := f.now.AddDate(0, -monthsAgo, 0)
	f.store.SetClock(func() time.Time { return at })
	abs := filepath.Join(f.mount.RootPath, name)
	if err := os.WriteFile(abs, m2TestPNGBytes(), 0o644); err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.store.ReconcileMount(f.mount.UID); err != nil {
		f.t.Fatalf("扫描截屏目录失败: %v", err)
	}
	f.store.SetClock(func() time.Time { return f.now })
	for _, item := range f.store.Items() {
		if item.MountUID == f.mount.UID && item.RelativePath == name {
			return item
		}
	}
	f.t.Fatalf("扫描后找不到截屏条目 %s", name)
	return model.AssetItem{}
}

func (f *screenshotFixture) itemByRel(rel string) model.AssetItem {
	f.t.Helper()
	for _, item := range f.store.Items() {
		if item.RelativePath == rel {
			return item
		}
	}
	f.t.Fatalf("找不到条目 %s", rel)
	return model.AssetItem{}
}

func previewCounts(t *testing.T, store *LibraryStore, months int) (count, skipped int) {
	t.Helper()
	plan, err := store.PreviewExpiredScreenshots(months)
	if err != nil {
		t.Fatalf("预览 %d 个月前过期截屏失败: %v", months, err)
	}
	return len(plan.Items), plan.Skipped
}

// TestPreviewExpiredScreenshotsSkipsMarkedAndLinkedItems 验证按 created_at 精确区分 3/6/12 个月，
// 并默认跳过有标签、有备注、在资产树精选在用、有血缘引用的截屏。
func TestPreviewExpiredScreenshotsSkipsMarkedAndLinkedItems(t *testing.T) {
	f := newScreenshotFixture(t)
	f.store.SetClock(func() time.Time { return f.now })
	f.add(4, "shot-4m.png")
	f.add(8, "shot-8m.png")
	old := f.add(14, "shot-14m.png")
	tagged := f.add(14, "tagged-14m.png")
	noted := f.add(14, "noted-14m.png")
	placed := f.add(14, "tree-14m.png")
	linked := f.add(14, "linked-14m.png")

	f.store.AddTag(tagged.ID, "灵感")
	f.store.UpdateNote(noted.ID, "留着这张")
	ctx, cancel := dbCtx()
	defer cancel()
	if _, err := f.store.db.Execute(ctx, `INSERT INTO tree_placements(item_uid, branch_id, sort_order, usage_hint, pinned_version, retired, updated_at) VALUES (?, '', 0, '', NULL, 0, ?)`, placed.UID, f.now.UnixMilli()); err != nil {
		t.Fatalf("写入资产树挂靠失败: %v", err)
	}
	if err := f.store.AddItemRelation(linked.UID, tagged.UID, model.RelationDerivedFrom); err != nil {
		t.Fatalf("写入血缘引用失败: %v", err)
	}

	if count, skipped := previewCounts(t, f.store, 3); count != 3 || skipped != 4 {
		t.Fatalf("3 个月前应命中 3 张、跳过 4 张，实际 count=%d skipped=%d", count, skipped)
	}
	if count, skipped := previewCounts(t, f.store, 6); count != 2 || skipped != 4 {
		t.Fatalf("6 个月前应命中 2 张、跳过 4 张，实际 count=%d skipped=%d", count, skipped)
	}
	if count, skipped := previewCounts(t, f.store, 12); count != 1 || skipped != 4 {
		t.Fatalf("12 个月前应只命中 1 张、跳过 4 张，实际 count=%d skipped=%d", count, skipped)
	}
	plan, err := f.store.PreviewExpiredScreenshots(12)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Items) != 1 || plan.Items[0].UID != old.UID {
		t.Fatalf("12 个月前的命中项应为最早的那张: %+v", plan.Items)
	}
	if plan.SizeBytes <= 0 || !plan.Cutoff.Before(f.now) {
		t.Fatalf("预览应给出逻辑大小与截止时间: size=%d cutoff=%v", plan.SizeBytes, plan.Cutoff)
	}
	if _, err := f.store.PreviewExpiredScreenshots(4); err == nil || !strings.Contains(err.Error(), "3 / 6 / 12") {
		t.Fatalf("非法阈值必须被拒绝: %v", err)
	}
}

// TestCleanupExpiredScreenshotsMovesToTrashAndUndoes 验证清理走既有废纸篓路径、单步 Cmd+Z 可整批恢复。
func TestCleanupExpiredScreenshotsMovesToTrashAndUndoes(t *testing.T) {
	f := newScreenshotFixture(t)
	f.store.SetClock(func() time.Time { return f.now })
	expired := []model.AssetItem{f.add(4, "a.png"), f.add(9, "b.png"), f.add(15, "c.png")}
	f.add(1, "fresh.png")
	tagged := f.add(15, "kept.png")
	f.store.AddTag(tagged.ID, "留着")

	result, err := f.store.CleanupExpiredScreenshots(3)
	if err != nil {
		t.Fatalf("清理过期截屏失败: %v", err)
	}
	if result.Deleted != len(expired) || result.Skipped != 1 || !result.CanUndo {
		t.Fatalf("清理结果不符: %+v", result)
	}
	if result.SizeBytes <= 0 || !strings.Contains(result.Message, "系统废纸篓") {
		t.Fatalf("清理结果应含逻辑大小与废纸篓说明: %+v", result)
	}
	for _, item := range expired {
		if _, ok := f.store.ItemByID(item.ID); ok {
			t.Fatalf("过期截屏应已移出库: %s", item.RelativePath)
		}
		if _, statErr := os.Stat(filepath.Join(f.mount.RootPath, item.RelativePath)); !os.IsNotExist(statErr) {
			t.Fatalf("过期截屏原文件应已移入废纸篓: %s", item.RelativePath)
		}
	}
	if _, ok := f.store.ItemByID(tagged.ID); !ok {
		t.Fatal("已打标签的截屏不得被清理")
	}
	if _, statErr := os.Stat(filepath.Join(f.mount.RootPath, "fresh.png")); statErr != nil {
		t.Fatalf("未过期的截屏必须保留: %v", statErr)
	}

	restored := f.store.UndoLastDelete()
	if restored == nil {
		t.Fatal("清理后必须支持单步撤回（Cmd+Z）")
	}
	if f.store.HasUndoableDelete() {
		t.Fatal("单步撤回整批后不应再留下同一批撤回记录")
	}
	ctx, cancel := dbCtx()
	defer cancel()
	rows, err := f.store.db.Query(ctx, `SELECT COUNT(*) FROM items WHERE deleted_at IS NULL AND mount_id = ?`, f.mount.ID)
	if err != nil || len(rows.Values) == 0 || asInt64(rows.Values[0][0]) != 5 {
		t.Fatalf("撤回后截屏条目应恢复为 5 张（3 张已清理 + 1 张未过期 + 1 张打标签保留）: rows=%+v err=%v", rows.Values, err)
	}
}

// TestMoveScreenshotsToLibraryKeepsIdentityAndMetadata 验证截屏移入「全部」：
// 同名加 (2) 后缀、保留 id/uid/标签/备注/OCR/血缘，移入后脱离过期清理并出现在「全部」。
func TestMoveScreenshotsToLibraryKeepsIdentityAndMetadata(t *testing.T) {
	f := newScreenshotFixture(t)
	f.store.SetClock(func() time.Time { return f.now })
	inbox, ok := f.store.InboxMount()
	if !ok {
		t.Fatal("缺少内置「全部」挂载")
	}
	// files/ 里先放一个同名文件，验证移动绝不覆盖
	if err := os.WriteFile(filepath.Join(inbox.RootPath, "shot.png"), []byte("已在全部里的同名文件"), 0o644); err != nil {
		t.Fatal(err)
	}
	shot := f.add(15, "shot.png")
	other := f.add(15, "other.png")
	f.store.AddTag(shot.ID, "可复用")
	f.store.UpdateNote(shot.ID, "这张要留着当设计参考")
	if err := f.store.SetItemOCR(shot.ID, model.OCRStatus{Kind: model.OCRStatusReady, Text: "识别到的文字"}); err != nil {
		t.Fatalf("写入 OCR 失败: %v", err)
	}
	if err := f.store.AddItemRelation(other.UID, shot.UID, model.RelationDerivedFrom); err != nil {
		t.Fatalf("写入血缘失败: %v", err)
	}
	before := f.itemByRel("shot.png")

	moved, err := f.store.MoveScreenshotsToLibrary([]string{shot.ID})
	if err != nil || moved != 1 {
		t.Fatalf("移入「全部」失败: moved=%d err=%v", moved, err)
	}
	after, ok := f.store.ItemByID(shot.ID)
	if !ok {
		t.Fatalf("移入后条目必须保留同一 id")
	}
	if after.UID != before.UID || after.MountUID != inbox.UID || after.MountID != inbox.ID {
		t.Fatalf("移入后必须保留 uid 并切换到「全部」挂载: before=%+v after=%+v", before, after)
	}
	if after.RelativePath != "shot (2).png" || after.Storage != "managed" {
		t.Fatalf("同名冲突应加 (2) 后缀并改为 managed 存储: rel=%q storage=%q", after.RelativePath, after.Storage)
	}
	if got := mustRead(t, filepath.Join(inbox.RootPath, "shot.png")); got != "已在全部里的同名文件" {
		t.Fatalf("绝不能覆盖 files/ 里已有的同名文件: %q", got)
	}
	if !strings.EqualFold(after.Tags[0], "可复用") || after.Note == "" || after.OCR.Text != "识别到的文字" {
		t.Fatalf("移入后必须保留标签/备注/OCR: %+v", after)
	}
	sources, derived, err := f.store.RelationsForUID(shot.UID)
	if err != nil || len(derived) == 0 {
		t.Fatalf("移入后血缘关系必须保留: derived=%+v err=%v", derived, err)
	}
	_ = sources
	// 原截屏文件已从截屏目录移走，且不再出现在截屏挂载下
	if _, statErr := os.Stat(filepath.Join(f.mount.RootPath, "shot.png")); !os.IsNotExist(statErr) {
		t.Fatalf("移入后截屏目录不应再保留原文件: %v", statErr)
	}
	for _, item := range f.store.FilterItems(model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterByMount, MountUID: f.mount.UID}}) {
		if item.UID == shot.UID {
			t.Fatal("移入后不得继续出现在截屏挂载列表")
		}
	}
	// 移入后不再被过期清理命中
	plan, err := f.store.PreviewExpiredScreenshots(12)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range plan.Items {
		if item.UID == shot.UID {
			t.Fatal("已移入「全部」的截屏不得再被过期清理命中")
		}
	}
	// 非截屏条目一律拒绝
	if _, err := f.store.MoveScreenshotsToLibrary([]string{taggedLibraryItemID(t, f.store)}); err == nil {
		t.Fatal("普通文件夹条目不得通过截屏迁移接口移动")
	}
}

// taggedLibraryItemID 在「全部」目录里登记一条普通文件并返回条目 id。
func taggedLibraryItemID(t *testing.T, store *LibraryStore) string {
	t.Helper()
	inbox, ok := store.InboxMount()
	if !ok {
		t.Fatal("缺少内置「全部」挂载")
	}
	if err := os.WriteFile(filepath.Join(inbox.RootPath, "plain.md"), []byte("普通文件"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReconcileMount(inbox.UID); err != nil {
		t.Fatalf("扫描「全部」失败: %v", err)
	}
	for _, item := range store.Items() {
		if item.RelativePath == "plain.md" {
			return item.ID
		}
	}
	t.Fatal("找不到「全部」里的普通文件")
	return ""
}

// TestMoveScreenshotsToLibraryRejectsReadOnlyLibrary 验证只读库硬拒绝迁移与清理。
func TestMoveScreenshotsToLibraryRejectsReadOnlyLibrary(t *testing.T) {
	f := newScreenshotFixture(t)
	f.store.SetClock(func() time.Time { return f.now })
	shot := f.add(15, "readonly.png")
	f.store.IsLibraryReadOnly = true
	if _, err := f.store.MoveScreenshotsToLibrary([]string{shot.ID}); err == nil || !strings.Contains(err.Error(), "只读") {
		t.Fatalf("只读库必须硬拒绝截屏迁移: %v", err)
	}
	if _, err := f.store.CleanupExpiredScreenshots(3); err == nil || !strings.Contains(err.Error(), "只读") {
		t.Fatalf("只读库必须硬拒绝过期清理: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(f.mount.RootPath, "readonly.png")); statErr != nil {
		t.Fatalf("拒绝后原文件必须仍在: %v", statErr)
	}
}

// TestCleanLegacyScreenshotAutoTagsOnce 验证启动清理仅移除截屏挂载上的历史自动「截图」标签，
// 保留截屏上的其他标签与非截屏挂载的手动「截图」标签，且受 meta 标记保护保持幂等。
func TestCleanLegacyScreenshotAutoTagsOnce(t *testing.T) {
	f := newScreenshotFixture(t)
	onlyAuto := f.add(8, "auto-only.png")
	mixed := f.add(8, "auto-mixed.png")
	otherID := taggedLibraryItemID(t, f.store)

	f.store.AddTag(onlyAuto.ID, "截图")
	f.store.AddTag(mixed.ID, "截图")
	f.store.AddTag(mixed.ID, "设计")
	f.store.AddTag(otherID, "截图")

	// 重置一次清理标记以模拟旧库首次升级打开。
	if _, err := f.store.dbTx([]sqlite.Statement{stmt(`DELETE FROM meta WHERE key = ?`, metaKeyScreenshotsAutoTagCleaned)}); err != nil {
		t.Fatalf("清除清理标记失败: %v", err)
	}

	cleaned, err := f.store.cleanLegacyScreenshotAutoTagsOnce()
	if err != nil {
		t.Fatalf("执行历史截图标签清理失败: %v", err)
	}
	if cleaned != 2 {
		t.Fatalf("应清理 2 张截屏上的历史「截图」标签，实际 %d", cleaned)
	}

	if got := f.itemByRel("auto-only.png"); len(got.Tags) != 0 {
		t.Fatalf("仅含自动截图标签的截屏清理后应无标签，实际 %v", got.Tags)
	}
	if got := f.itemByRel("auto-mixed.png"); len(got.Tags) != 1 || got.Tags[0] != "设计" {
		t.Fatalf("截屏上的非截图标签应完整保留，实际 %v", got.Tags)
	}
	if got := f.itemByRel("plain.md"); len(got.Tags) != 1 || got.Tags[0] != "截图" {
		t.Fatalf("非截屏挂载上的手动「截图」标签应保持不变，实际 %v", got.Tags)
	}

	// 清理后 auto-only.png 应能被 6 个月过期清理命中，auto-mixed.png 因仍有「设计」继续跳过。
	if count, skipped := previewCounts(t, f.store, 6); count != 1 || skipped != 1 {
		t.Fatalf("清理自动截图标签后 6 个月预览应为 count=1 skipped=1，实际 count=%d skipped=%d", count, skipped)
	}

	// 幂等验证：再次调用应为 0（即使再手动给截屏加回标签也不再自动删）。
	f.store.AddTag(onlyAuto.ID, "截图")
	if again, err := f.store.cleanLegacyScreenshotAutoTagsOnce(); err != nil || again != 0 {
		t.Fatalf("第二次调用应幂等跳过，got cleaned=%d err=%v", again, err)
	}
}
