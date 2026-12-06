package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
)

// batchOpsFixture 是 M1 批量操作单测的固定环境：一个 Hub 数据目录 + 两个用户文件夹挂载，
// 注入临时废纸篓与记录型通知，绝不触碰真实系统废纸篓。
type batchOpsFixture struct {
	store     *LibraryStore
	hubDir    string
	firstDir  string
	secondDir string
	first     model.Mount
	second    model.Mount
}

func newBatchOpsFixture(t *testing.T) *batchOpsFixture {
	t.Helper()
	base := t.TempDir()
	f := &batchOpsFixture{
		hubDir:    filepath.Join(base, "assetry-hub"),
		firstDir:  filepath.Join(base, "一号库"),
		secondDir: filepath.Join(base, "二号库"),
	}
	for _, dir := range []string{f.firstDir, f.secondDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f.store = NewLibraryStore()
	f.store.SetClock(func() time.Time { return time.Now() })
	f.store.SetTrashService(newTempTrashService(t))
	f.store.SetNotifier(newRecordNotifier())
	t.Cleanup(func() { f.store.Close() })
	if err := f.store.OpenHub(f.hubDir); err != nil {
		t.Fatalf("OpenHub 失败: %v", err)
	}
	var err error
	if f.first, err = f.store.AddMount(f.firstDir, AddMountOptions{DisplayName: "一号库"}); err != nil {
		t.Fatalf("挂载一号库失败: %v", err)
	}
	if f.second, err = f.store.AddMount(f.secondDir, AddMountOptions{DisplayName: "二号库"}); err != nil {
		t.Fatalf("挂载二号库失败: %v", err)
	}
	return f
}

// writeMountFile 在指定挂载目录写入一个真实文件。
func (f *batchOpsFixture) writeMountFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// reconcile 扫描指定挂载并返回该挂载下的活跃条目（按标题索引）。
func (f *batchOpsFixture) reconcile(t *testing.T, mount model.Mount) map[string]model.AssetItem {
	t.Helper()
	if _, err := f.store.ReconcileMount(mount.UID); err != nil {
		t.Fatalf("扫描文件夹「%s」失败: %v", mount.DisplayName, err)
	}
	out := make(map[string]model.AssetItem)
	for _, item := range f.store.Items() {
		if item.MountUID == mount.UID {
			out[item.Title] = item
		}
	}
	return out
}

// TestExpandBatchItemIDs 验证多选 ID 展开会去重、保持顺序并跳过空值与不存在的条目。
func TestExpandBatchItemIDs(t *testing.T) {
	f := newBatchOpsFixture(t)
	f.writeMountFile(t, f.firstDir, "alpha.md", "甲")
	f.writeMountFile(t, f.firstDir, "beta.md", "乙")
	items := f.reconcile(t, f.first)
	alpha := items["alpha"]
	beta := items["beta"]

	got := f.store.expandBatchItemIDs([]string{beta.ID, alpha.ID, beta.ID, "", "a-999999"})
	if len(got) != 2 || got[0] != beta.ID || got[1] != alpha.ID {
		t.Fatalf("展开结果错误: %v", got)
	}
	if got := f.store.expandBatchItemIDs(nil); len(got) != 0 {
		t.Fatalf("空输入应返回空: %v", got)
	}
}

// TestBatchAddTagToItems 验证批量打标真实落库、进 FTS 可搜，且只读文件夹条目被如实拒绝。
func TestBatchAddTagToItems(t *testing.T) {
	f := newBatchOpsFixture(t)
	f.writeMountFile(t, f.firstDir, "spring.md", "春天")
	f.writeMountFile(t, f.firstDir, "summer.md", "夏天")
	f.writeMountFile(t, f.secondDir, "autumn.md", "秋天")
	firstItems := f.reconcile(t, f.first)
	secondItems := f.reconcile(t, f.second)

	ids := []string{firstItems["spring"].ID, firstItems["summer"].ID}
	count, err := f.store.AddTagToItems(ids, " #季节 ")
	if err != nil {
		t.Fatalf("批量打标失败: %v", err)
	}
	if count != 2 {
		t.Fatalf("批量打标应更新 2 项，实际 %d", count)
	}
	for _, item := range f.store.Items() {
		for _, tag := range item.Tags {
			if tag == "#季节" || tag == " 季节" {
				t.Fatalf("标签未去空白/去井号: %q", tag)
			}
		}
	}

	// 重新从 SQLite 加载：证明标签真的落库，而不是只有内存状态
	if err := f.store.reloadItemsFromDB(); err != nil {
		t.Fatalf("重新加载条目失败: %v", err)
	}
	for _, item := range f.store.Items() {
		if item.Title != "spring" && item.Title != "summer" {
			continue
		}
		found := false
		for _, tag := range item.Tags {
			if tag == "季节" {
				found = true
			}
		}
		if !found {
			t.Fatalf("「%s」缺少落库标签: %v", item.Title, item.Tags)
		}
	}

	// 重复打同一个标签：不重复写入，也不报错
	if again, err := f.store.AddTagToItems(ids, "季节"); err != nil || again != 0 {
		t.Fatalf("重复打标应无改动且不报错: count=%d err=%v", again, err)
	}

	// 只读文件夹里的条目只跳过不写入，并且必须如实报错（绝不静默吞掉）
	if err := f.store.UpdateMountCapability(f.second.UID, model.MountCapabilityReadOnly); err != nil {
		t.Fatalf("设置只读失败: %v", err)
	}
	mixed := []string{firstItems["spring"].ID, secondItems["autumn"].ID}
	count, err = f.store.AddTagToItems(mixed, "跨库")
	if err == nil || !strings.Contains(err.Error(), "只读") {
		t.Fatalf("含只读条目时必须如实报错: count=%d err=%v", count, err)
	}
	if count != 1 {
		t.Fatalf("只读条目应被跳过，可写条目仍打标: count=%d", count)
	}

	if _, err := f.store.AddTagToItems(ids, "   "); err == nil {
		t.Fatal("空标签必须报错")
	}
}

// TestMoveItemsToMountMovesFilesAndRows 验证批量移动真实搬运文件、更新归属/存储语义/相对路径并重建 FTS。
func TestMoveItemsToMountMovesFilesAndRows(t *testing.T) {
	f := newBatchOpsFixture(t)
	f.writeMountFile(t, f.firstDir, "note-a.md", "第一篇笔记内容：多选批量移动")
	f.writeMountFile(t, f.firstDir, "note-b.md", "第二篇笔记内容：同批移动")
	items := f.reconcile(t, f.first)
	a, b := items["note-a"], items["note-b"]

	// 收藏夹条目（无本地文件）与已在目标文件夹的条目都不该计入移动
	folderNote := f.store.IngestTextOrURL("收藏夹里的纯文本笔记", false)
	if folderNote == nil {
		t.Fatal("创建收藏夹笔记失败")
	}

	count, err := f.store.MoveItemsToMount([]string{a.ID, b.ID, a.ID, folderNote.ID}, f.second.UID)
	if err != nil {
		t.Fatalf("批量移动失败: %v", err)
	}
	if count != 2 {
		t.Fatalf("应移动 2 项，实际 %d", count)
	}

	for _, name := range []string{"note-a.md", "note-b.md"} {
		if _, statErr := os.Stat(filepath.Join(f.firstDir, name)); !os.IsNotExist(statErr) {
			t.Fatalf("源文件应已删除: %s (err=%v)", name, statErr)
		}
		info, statErr := os.Stat(filepath.Join(f.secondDir, name))
		if statErr != nil || info.IsDir() {
			t.Fatalf("目标文件应存在: %s (err=%v)", name, statErr)
		}
	}

	if err := f.store.reloadItemsFromDB(); err != nil {
		t.Fatalf("重新加载条目失败: %v", err)
	}
	moved := 0
	for _, item := range f.store.Items() {
		if item.Title != "note-a" && item.Title != "note-b" {
			continue
		}
		moved++
		if item.MountUID != f.second.UID || item.MountID != f.second.ID {
			t.Fatalf("归属未更新: %+v", item)
		}
		if item.RelativePath != item.Title+".md" {
			t.Fatalf("相对路径未更新: %q", item.RelativePath)
		}
		if item.Storage != "in_place" || item.Space != model.ItemSpaceMount {
			t.Fatalf("存储语义未更新: storage=%q space=%q", item.Storage, item.Space)
		}
		full := filepath.Join(f.second.RootPath, filepath.FromSlash(item.RelativePath))
		if item.LocalFilePath != full {
			t.Fatalf("本地路径未更新: got %q want %q", item.LocalFilePath, full)
		}
	}
	if moved != 2 {
		t.Fatalf("移动后应仍是 2 条条目，实际 %d", moved)
	}

	// FTS 仍可搜到移动后的正文（索引行随移动重建）
	hits := f.store.FilterItems(model.ItemQuery{Text: "多选批量移动", Filter: model.SidebarFilter{Kind: model.FilterAll}})
	if len(hits) != 1 || hits[0].Title != "note-a" {
		t.Fatalf("移动后全文检索结果错误: %+v", hits)
	}

	// 再次移动到同一目标：已在目标文件夹，跳过且不报错
	if again, err := f.store.MoveItemsToMount([]string{a.ID}, f.second.UID); err != nil || again != 0 {
		t.Fatalf("已在该文件夹时不应重复移动: count=%d err=%v", again, err)
	}
}

// TestMoveItemsToMountPartialFailures 验证部分条目校验失败时如实报错、可移动条目照常完成、
// 且目标文件夹不可写时一个文件都不落地（绝不丢源文件）。
func TestMoveItemsToMountPartialFailures(t *testing.T) {
	f := newBatchOpsFixture(t)
	f.writeMountFile(t, f.firstDir, "keep.md", "会被保留的笔记")
	f.writeMountFile(t, f.firstDir, "gone.md", "稍后会被手动删除的笔记")
	items := f.reconcile(t, f.first)
	keep, gone := items["keep"], items["gone"]

	if err := os.Remove(filepath.Join(f.firstDir, "gone.md")); err != nil {
		t.Fatal(err)
	}
	count, err := f.store.MoveItemsToMount([]string{keep.ID, gone.ID}, f.second.UID)
	if err == nil || !strings.Contains(err.Error(), "源文件已缺失") {
		t.Fatalf("源文件缺失必须如实报错: count=%d err=%v", count, err)
	}
	if count != 1 {
		t.Fatalf("可移动条目应照常完成，实际 %d", count)
	}
	if _, statErr := os.Stat(filepath.Join(f.secondDir, "keep.md")); statErr != nil {
		t.Fatalf("可移动条目应已落到目标文件夹: %v", statErr)
	}

	// 目标文件夹不可写：落位失败必须整体中止，源文件与条目原封不动
	f.writeMountFile(t, f.firstDir, "stay.md", "目标不可写时必须留在原地")
	stay := f.reconcile(t, f.first)["stay"]
	if err := os.Chmod(f.secondDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(f.secondDir, 0o755) })
	count, err = f.store.MoveItemsToMount([]string{stay.ID}, f.second.UID)
	if err == nil {
		t.Fatalf("目标文件夹不可写时必须报错: count=%d", count)
	}
	if count != 0 {
		t.Fatalf("失败时不应计入移动条数: %d", count)
	}
	if _, statErr := os.Stat(filepath.Join(f.firstDir, "stay.md")); statErr != nil {
		t.Fatalf("失败时源文件必须留在原地: %v", statErr)
	}
	current, ok := f.store.ItemByID(stay.ID)
	if !ok || current.MountUID != f.first.UID || current.RelativePath != "stay.md" {
		t.Fatalf("失败时条目归属不得改动: %+v", current)
	}
}

// TestMoveItemsToMountRejectsInvalidTarget 验证非 Hub 模式、只读/离线/内置收藏夹目标一律拒绝。
func TestMoveItemsToMountRejectsInvalidTarget(t *testing.T) {
	// 非 Hub 模式（历史单库）
	single := newTestLibraryStore(t)
	if _, err := single.MoveItemsToMount([]string{"a-1"}, "01HX0000000000000000000000"); err == nil {
		t.Fatal("非 Hub 模式必须拒绝移动")
	}

	f := newBatchOpsFixture(t)
	f.writeMountFile(t, f.firstDir, "target.md", "目标校验")
	item := f.reconcile(t, f.first)["target"]

	if err := f.store.UpdateMountCapability(f.second.UID, model.MountCapabilityReadOnly); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.MoveItemsToMount([]string{item.ID}, f.second.UID); err == nil || !strings.Contains(err.Error(), "只读") {
		t.Fatalf("只读目标必须拒绝: %v", err)
	}
	if err := f.store.UpdateMountCapability(f.second.UID, model.MountCapabilityReadWrite); err != nil {
		t.Fatal(err)
	}

	collections, ok := f.store.CollectionsMount()
	if !ok {
		t.Fatal("缺少内置收藏夹挂载")
	}
	if _, err := f.store.MoveItemsToMount([]string{item.ID}, collections.UID); err == nil {
		t.Fatal("内置收藏夹目录不能作为移动目标")
	}

	// 目标离线：把目录改名后刷新在线态
	if err := os.Rename(f.secondDir, f.secondDir+"-moved"); err != nil {
		t.Fatal(err)
	}
	f.store.RefreshMountOnlineStates()
	if _, err := f.store.MoveItemsToMount([]string{item.ID}, f.second.UID); err == nil || !strings.Contains(err.Error(), "离线") {
		t.Fatalf("离线目标必须拒绝: %v", err)
	}

	if _, err := f.store.MoveItemsToMount([]string{item.ID}, "01HX0000000000000000000001"); err == nil {
		t.Fatal("不存在的目标文件夹必须拒绝")
	}
}

// TestDeleteItemGroupsInPlaceConfirmAndSingleUndo 验证多选批量删除：
// 含库内原文件时整批等一次确认，确认后一次撤回就能恢复整批条目与文件。
func TestDeleteItemGroupsInPlaceConfirmAndSingleUndo(t *testing.T) {
	f := newBatchOpsFixture(t)
	for _, name := range []string{"one.md", "two.md", "three.md"} {
		f.writeMountFile(t, f.firstDir, name, "批量删除内容 "+name)
	}
	items := f.reconcile(t, f.first)
	members := []string{items["one"].ID, items["two"].ID, items["three"].ID}

	outcome := f.store.DeleteItemGroups(members)
	if outcome != DeleteNeedsInPlaceConfirm {
		t.Fatalf("含库内原文件的批量删除必须先确认，实际 %v", outcome)
	}
	pending := f.store.PendingInPlaceDelete
	if pending == nil || len(pending.MemberIDs) != 3 {
		t.Fatalf("待确认批次应包含全部 3 项: %+v", pending)
	}
	if !strings.Contains(pending.Title, "3 项") {
		t.Fatalf("待确认标题应注明条数: %q", pending.Title)
	}
	if !strings.Contains(banner(t, f.store), "3 项") {
		t.Fatalf("确认提示应注明条数: %q", banner(t, f.store))
	}
	// 确认前一个文件都不许动
	for _, name := range []string{"one.md", "two.md", "three.md"} {
		if _, err := os.Stat(filepath.Join(f.firstDir, name)); err != nil {
			t.Fatalf("确认前文件必须留在原地: %s (%v)", name, err)
		}
	}

	if outcome := f.store.ConfirmPendingInPlaceDelete(); outcome != DeletePerformed {
		t.Fatalf("确认后应执行整批删除，实际 %v", outcome)
	}
	if len(f.store.Items()) != 0 {
		t.Fatalf("3 条应全部软删除，实际还剩 %d 条", len(f.store.Items()))
	}
	if len(f.store.deleteUndoStack) != 1 || len(f.store.deleteUndoStack[0].items) != 3 {
		t.Fatalf("整批删除必须只压一条合并撤回记录: %+v", f.store.deleteUndoStack)
	}
	for _, name := range []string{"one.md", "two.md", "three.md"} {
		if _, err := os.Stat(filepath.Join(f.firstDir, name)); !os.IsNotExist(err) {
			t.Fatalf("确认后文件应已移入废纸篓: %s (%v)", name, err)
		}
	}

	// 一次撤回完整恢复整批
	if restored := f.store.UndoLastDelete(); restored == nil {
		t.Fatal("一次撤回应恢复整批")
	}
	if len(f.store.Items()) != 3 {
		t.Fatalf("撤回后应恢复 3 条，实际 %d", len(f.store.Items()))
	}
	if f.store.HasUndoableDelete() {
		t.Fatal("整批撤回后不应再有可撤回批次")
	}
	for _, name := range []string{"one.md", "two.md", "three.md"} {
		if _, err := os.Stat(filepath.Join(f.firstDir, name)); err != nil {
			t.Fatalf("撤回后文件应回到原位置: %s (%v)", name, err)
		}
	}
}

// TestDeleteItemGroupsWithoutConfirmDeletesInOneBatch 验证不含库内原文件的批量删除直接执行，
// 并把全部快照压进同一条撤回记录；单选时行为与 DeleteItem 完全一致。
func TestDeleteItemGroupsWithoutConfirmDeletesInOneBatch(t *testing.T) {
	f := newBatchOpsFixture(t)
	first := f.store.IngestTextOrURL("第一条收藏笔记", false)
	second := f.store.IngestTextOrURL("第二条收藏笔记", false)
	if first == nil || second == nil {
		t.Fatal("创建收藏夹笔记失败")
	}

	outcome := f.store.DeleteItemGroups([]string{first.ID, second.ID})
	if outcome != DeletePerformed {
		t.Fatalf("无本地文件的批量删除应直接执行，实际 %v", outcome)
	}
	if got := len(f.store.Items()); got != 0 {
		t.Fatalf("两条笔记应全部删除，实际还剩 %d", got)
	}
	if len(f.store.deleteUndoStack) != 1 || len(f.store.deleteUndoStack[0].items) != 2 {
		t.Fatalf("批量删除必须只压一条合并撤回记录: %+v", f.store.deleteUndoStack)
	}
	if restored := f.store.UndoLastDelete(); restored == nil || len(f.store.Items()) != 2 {
		t.Fatalf("一次撤回应恢复两条笔记: %+v", f.store.Items())
	}

	// 单选走既有单条删除：确认提示不带 MemberIDs
	if _, err := f.store.AddTagToItems([]string{f.store.Items()[0].ID}, "单选"); err != nil {
		t.Fatal(err)
	}
	single := f.store.Items()[0]
	if outcome := f.store.DeleteItemGroups([]string{single.ID}); outcome != DeletePerformed {
		t.Fatalf("单选无文件条目应直接删除，实际 %v", outcome)
	}
	// 单选文件条目仍走既有二次确认（MemberIDs 为空，文案与 DeleteItem 一致）
	f.writeMountFile(t, f.firstDir, "solo.md", "单选文件")
	solo := f.reconcile(t, f.first)["solo"]
	store := f.store
	store.PendingInPlaceDelete = nil
	if outcome := store.DeleteItemGroups([]string{solo.ID}); outcome != DeleteNeedsInPlaceConfirm {
		t.Fatalf("单选文件条目仍须二次确认，实际 %v", outcome)
	}
	if pending := store.PendingInPlaceDelete; pending == nil || len(pending.MemberIDs) != 0 || pending.Title != solo.Title {
		t.Fatalf("单选确认必须与 DeleteItem 一致: %+v", pending)
	}
}

// TestDeleteItemGroupsGuardsReadOnlyLibrary 验证只读保护模式不会删除任何条目。
func TestDeleteItemGroupsGuardsReadOnlyLibrary(t *testing.T) {
	f := newBatchOpsFixture(t)
	f.writeMountFile(t, f.firstDir, "guard.md", "只读保护")
	items := f.reconcile(t, f.first)
	id := items["guard"].ID

	f.store.IsLibraryReadOnly = true
	if outcome := f.store.DeleteItemGroups([]string{id}); outcome != DeleteFailed {
		t.Fatalf("只读保护下批量删除必须失败，实际 %v", outcome)
	}
	if len(f.store.Items()) != 1 {
		t.Fatal("只读保护下条目必须保留")
	}
	f.store.IsLibraryReadOnly = false

	if outcome := f.store.DeleteItemGroups(nil); outcome != DeleteFailed {
		t.Fatalf("空选择必须返回失败，实际 %v", outcome)
	}
}

// TestInferMountViewMode 验证按真实内容推断目录视图，并在无条目时按模板回退。
func TestInferMountViewMode(t *testing.T) {
	mount := model.Mount{UID: "01HXVIEWMODE00000000000000", Template: model.MountTemplateGallery}
	item := func(uid string, ext string, kind model.AssetKind) model.AssetItem {
		return model.AssetItem{MountUID: uid, Ext: ext, Kind: kind}
	}
	other := "01HXOTHERMOUNT000000000000"

	docsCase := []model.AssetItem{
		item(mount.UID, ".md", model.AssetKindText),
		item(mount.UID, ".markdown", model.AssetKindText),
		item(mount.UID, ".png", model.AssetKindImage),
		item(other, ".png", model.AssetKindImage), // 其他挂载的条目不计入
	}
	if got := InferMountViewMode(mount, docsCase); got != "docs" {
		t.Fatalf("2/3 文本应出 docs，实际 %q", got)
	}

	galleryCase := []model.AssetItem{
		item(mount.UID, ".md", model.AssetKindText),
		item(mount.UID, ".png", model.AssetKindImage),
		item(mount.UID, ".jpg", model.AssetKindImage),
	}
	if got := InferMountViewMode(mount, galleryCase); got != "gallery" {
		t.Fatalf("1/3 文本应出 gallery，实际 %q", got)
	}

	// 无条目时按模板回退
	galleryMount := model.Mount{UID: other, Template: model.MountTemplateGallery}
	if got := InferMountViewMode(galleryMount, nil); got != "gallery" {
		t.Fatalf("画廊模板空目录应回退 gallery，实际 %q", got)
	}
	for _, tmpl := range []model.MountTemplate{model.MountTemplateDocs, model.MountTemplateJournal} {
		if got := InferMountViewMode(model.Mount{UID: other, Template: tmpl}, nil); got != "docs" {
			t.Fatalf("模板 %s 的空目录应回退 docs，实际 %q", tmpl, got)
		}
	}
}

// TestIsSmallTextMount 验证小型文本目录判定：在线、非隐藏、1~200 条且文本占比 ≥ 60%。
func TestIsSmallTextMount(t *testing.T) {
	mount := model.Mount{UID: "01HXSMALLTEXT000000000000000", State: model.MountStateOnline}
	textItems := func(n int) []model.AssetItem {
		out := make([]model.AssetItem, 0, n)
		for i := 0; i < n; i++ {
			out = append(out, model.AssetItem{MountUID: mount.UID, Ext: ".md", Kind: model.AssetKindText})
		}
		return out
	}
	if !IsSmallTextMount(mount, textItems(5)) {
		t.Fatal("5 条 Markdown 的小目录应判定为小型文本目录")
	}
	if !IsSmallTextMount(mount, textItems(SmallTextMountMaxItems)) {
		t.Fatal("200 条文本目录仍应判定为小型文本目录")
	}
	if IsSmallTextMount(mount, textItems(SmallTextMountMaxItems+1)) {
		t.Fatalf("%d 条文本目录不应再递归监听", SmallTextMountMaxItems+1)
	}

	mixed := []model.AssetItem{
		{MountUID: mount.UID, Ext: ".md", Kind: model.AssetKindText},
		{MountUID: mount.UID, Ext: ".go", Kind: model.AssetKindCode},
		{MountUID: mount.UID, Ext: ".png", Kind: model.AssetKindImage},
		{MountUID: mount.UID, Ext: ".jpg", Kind: model.AssetKindImage},
	}
	if IsSmallTextMount(mount, mixed) {
		t.Fatal("2/4（50%）文本+代码不足 60%，不应开启递归监听")
	}
	mixed = append(mixed, model.AssetItem{MountUID: mount.UID, Ext: ".txt", Kind: model.AssetKindText})
	if !IsSmallTextMount(mount, mixed) {
		t.Fatal("3/5（60%）文本+代码应满足 60% 门槛")
	}
}

// TestIsSmallTextMountRejectsHiddenAndOffline 验证离线与系统隐藏挂载不会开启递归监听。
func TestIsSmallTextMountRejectsHiddenAndOffline(t *testing.T) {
	uid := "01HXSMALLTEXT000000000000001"
	items := []model.AssetItem{
		{MountUID: uid, Ext: ".md", Kind: model.AssetKindText},
		{MountUID: uid, Ext: ".txt", Kind: model.AssetKindText},
		{MountUID: uid, Ext: ".md", Kind: model.AssetKindText},
	}
	online := model.Mount{UID: uid, State: model.MountStateOnline}
	if !IsSmallTextMount(online, items) {
		t.Fatal("3 条文本目录应为 true")
	}
	offline := online
	offline.State = model.MountStateOffline
	if IsSmallTextMount(offline, items) {
		t.Fatal("离线挂载不得开启递归监听")
	}
	hidden := online
	hidden.Kind = model.MountKindSystemCollections
	if IsSmallTextMount(hidden, items) {
		t.Fatal("系统隐藏挂载不得开启递归监听")
	}
	if IsSmallTextMount(online, nil) {
		t.Fatal("空挂载不得开启递归监听")
	}
}

// TestReadImagePromptMetadataIntegrationWithMount 验证挂在文件夹里的 PNG 能读出真实 Prompt 事实。
func TestReadImagePromptMetadataIntegrationWithMount(t *testing.T) {
	f := newBatchOpsFixture(t)
	pngPath := filepath.Join(f.firstDir, "生成结果.png")
	if err := os.WriteFile(pngPath, []byte("fake"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.firstDir, "生成结果.md"), []byte("同名 Markdown 里的提示词"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.reconcile(t, f.first)
	var pngItem model.AssetItem
	for _, item := range f.store.Items() {
		if item.Ext == ".png" {
			pngItem = item
		}
	}
	if pngItem.RelativePath == "" {
		t.Fatal("图片未入库")
	}
	meta := libfs.ReadImagePromptMetadata(filepath.Join(f.first.RootPath, filepath.FromSlash(pngItem.RelativePath)))
	if meta.Source != "sibling_md" || meta.Prompt != "同名 Markdown 里的提示词" {
		t.Fatalf("扫描入库的图片应能读到同名 .md Prompt: %+v", meta)
	}
}

// TestMoveItemsToMountProtectsExternallyReplacedSource 回归 B2 与 A1：
// 移动复制完成后若外部程序替换源文件，绝不删除新版本源文件，同时回滚目标副本与数据库归属，且错误通知清除旧撤回绑定。
func TestMoveItemsToMountProtectsExternallyReplacedSource(t *testing.T) {
	f := newBatchOpsFixture(t)
	srcPath := filepath.Join(f.first.RootPath, "rules.md")
	if err := os.WriteFile(srcPath, []byte("old-version-v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.reconcile(t, f.first)
	items := f.store.Items()
	if len(items) != 1 {
		t.Fatalf("预期 1 条记录，实际 %d", len(items))
	}
	itemID := items[0].ID

	var lastNoticeKind model.NoticeKind
	f.store.SetNotifier(notifierFunc(func(n model.Notice) {
		if n.Channel == model.NoticeChannelMain {
			lastNoticeKind = n.Kind
		}
	}))

	replaced := false
	f.store.moveBeforeRemoveHook = func(p string) {
		if p == srcPath {
			replaced = true
			_ = os.WriteFile(p, []byte("brand-new-agent-edit-v2"), 0o644)
		}
	}
	defer func() { f.store.moveBeforeRemoveHook = nil }()

	moved, err := f.store.MoveItemsToMount([]string{itemID}, f.second.UID)
	if !replaced {
		t.Fatal("测试钩子未被触发")
	}
	if err == nil {
		t.Fatal("源文件被外部替换后 MoveItemsToMount 应返回冲突错误")
	}
	if moved != 0 {
		t.Fatalf("冲突项不应计为已移动: got %d", moved)
	}
	if lastNoticeKind != model.NoticeErrorClearingUndo {
		t.Fatalf("移动冲突错误应使用 NoticeErrorClearingUndo 防止残留旧撤回条: got %v", lastNoticeKind)
	}

	// 新版本源文件必须完好留在原目录
	gotSrc, readErr := os.ReadFile(srcPath)
	if readErr != nil {
		t.Fatalf("新版本源文件不应被删除: %v", readErr)
	}
	if string(gotSrc) != "brand-new-agent-edit-v2" {
		t.Fatalf("源文件内容应保持最新外部修改: got %q", string(gotSrc))
	}

	// 目标目录不应残留旧副本
	dstPath := filepath.Join(f.secondDir, "rules.md")
	if _, statErr := os.Stat(dstPath); !os.IsNotExist(statErr) {
		t.Fatalf("目标目录旧副本应已回滚清理: statErr=%v", statErr)
	}

	// 数据库与内存归属应回滚为原挂载
	cur, ok := f.store.ItemByID(itemID)
	if !ok {
		t.Fatal("条目不应丢失")
	}
	if cur.MountUID != f.first.UID {
		t.Fatalf("内存条目应回滚回原挂载: got %q want %q", cur.MountUID, f.first.UID)
	}
	// 重开 Hub 验证持久化 DB 也已完整回滚
	f.store.Close()
	reopened := NewLibraryStore()
	defer reopened.Close()
	if openErr := reopened.OpenHub(f.hubDir); openErr != nil {
		t.Fatalf("重开 Hub 失败: %v", openErr)
	}
	persisted, ok := reopened.ItemByID(itemID)
	if !ok || persisted.MountUID != f.first.UID {
		t.Fatalf("数据库条目应回滚回原挂载: ok=%v mount=%q", ok, persisted.MountUID)
	}
}

type notifierFunc func(model.Notice)

func (fn notifierFunc) Notice(n model.Notice) { fn(n) }

// TestMoveItemsToMountQuarantineProtectsPostRenameWrite 回归 B2-1：
// 源文件经同目录原子 rename 隔离后，即便外部程序在同一瞬间向原路径写入新文件，
// 后续删除仅作用在隔离文件上，原路径的新文件完好无损。
func TestMoveItemsToMountQuarantineProtectsPostRenameWrite(t *testing.T) {
	f := newBatchOpsFixture(t)
	srcPath := filepath.Join(f.first.RootPath, "agent-doc.md")
	if err := os.WriteFile(srcPath, []byte("v1-moved-to-second"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.reconcile(t, f.first)
	itemID := f.store.Items()[0].ID

	wroteAfterQuarantine := false
	f.store.moveAfterQuarantineHook = func(p string) {
		if p == srcPath {
			wroteAfterQuarantine = true
			_ = os.WriteFile(p, []byte("v2-created-right-after-quarantine"), 0o644)
		}
	}
	defer func() { f.store.moveAfterQuarantineHook = nil }()

	moved, err := f.store.MoveItemsToMount([]string{itemID}, f.second.UID)
	if !wroteAfterQuarantine {
		t.Fatal("隔离后钩子未触发")
	}
	if err != nil || moved != 1 {
		t.Fatalf("隔离后移动应正常完成: moved=%d err=%v", moved, err)
	}
	gotNew, err := os.ReadFile(srcPath)
	if err != nil || string(gotNew) != "v2-created-right-after-quarantine" {
		t.Fatalf("隔离后外部新写入的原路径文件绝不能被删: err=%v got=%q", err, string(gotNew))
	}
	gotDst, err := os.ReadFile(filepath.Join(f.second.RootPath, "agent-doc.md"))
	if err != nil || string(gotDst) != "v1-moved-to-second" {
		t.Fatalf("目标目录应完整保留被移动的旧版本: err=%v got=%q", err, string(gotDst))
	}
}
