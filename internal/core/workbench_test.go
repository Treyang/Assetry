package core

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
)

// m4WorkbenchFixture 是 M4 文件夹工作台单测的固定环境：
// 一个 Hub 数据目录 + 资产/日记库 + 混合/文档库 + 原始资料/画廊库。
type m4WorkbenchFixture struct {
	store       *LibraryStore
	hubDir      string
	diaryDir    string
	researchDir string
	sourceDir   string
	diary       model.Mount
	research    model.Mount
	source      model.Mount
}

func newM4WorkbenchFixture(t *testing.T) *m4WorkbenchFixture {
	t.Helper()
	base := t.TempDir()
	f := &m4WorkbenchFixture{
		hubDir:      filepath.Join(base, "assetry-hub"),
		diaryDir:    filepath.Join(base, "日记库"),
		researchDir: filepath.Join(base, "科研库"),
		sourceDir:   filepath.Join(base, "论文库"),
	}
	for _, dir := range []string{f.diaryDir, f.researchDir, f.sourceDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f.store = NewLibraryStore()
	t.Cleanup(func() { f.store.Close() })
	if err := f.store.OpenHub(f.hubDir); err != nil {
		t.Fatalf("OpenHub 失败: %v", err)
	}
	var err error
	if f.diary, err = f.store.AddMount(f.diaryDir, AddMountOptions{
		DisplayName: "日记库",
		DefaultTier: model.MountDefaultTierAsset,
		Template:    model.MountTemplateJournal,
	}); err != nil {
		t.Fatalf("挂载日记库失败: %v", err)
	}
	if f.research, err = f.store.AddMount(f.researchDir, AddMountOptions{
		DisplayName: "科研库",
		DefaultTier: model.MountDefaultTierMixed,
		Template:    model.MountTemplateDocs,
	}); err != nil {
		t.Fatalf("挂载科研库失败: %v", err)
	}
	if f.source, err = f.store.AddMount(f.sourceDir, AddMountOptions{
		DisplayName: "论文库",
		DefaultTier: model.MountDefaultTierSource,
		Template:    model.MountTemplateGallery,
	}); err != nil {
		t.Fatalf("挂载论文库失败: %v", err)
	}
	return f
}

// assertNoDotAssetry 断言三个用户挂载目录里都没有 .assetry（014 硬性要求）。
func (f *m4WorkbenchFixture) assertNoDotAssetry(t *testing.T) {
	t.Helper()
	for _, dir := range []string{f.diaryDir, f.researchDir, f.sourceDir} {
		found := false
		err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && d.Name() == libfs.MetaDirName {
				found = true
			}
			return nil
		})
		if err != nil {
			t.Fatalf("遍历挂载目录失败: %v", err)
		}
		if found {
			t.Fatalf("挂载目录绝不能出现 .assetry: %s", dir)
		}
	}
}

func mustReadTextFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取文件失败(%s): %v", path, err)
	}
	return string(raw)
}

func mustWriteTextFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestM4WorkbenchCreateMarkdownJournalAndNoDotAssetry(t *testing.T) {
	f := newM4WorkbenchFixture(t)
	store := f.store

	// 混合工作区新建 Markdown：默认归资产、就地入库、文件名清洗并补 .md
	item, err := store.CreateMountMarkdown(f.research.UID, "", "研究 笔记/初稿: A", "", nil)
	if err != nil {
		t.Fatalf("新建 Markdown 失败: %v", err)
	}
	if item.Storage != "in_place" || item.Space != model.ItemSpaceMount || item.MountID != f.research.ID {
		t.Fatalf("新建条目落库事实不符: %+v", item)
	}
	if item.AssetTier != model.AssetTierSource || item.TierLocked {
		t.Fatalf("025 规格：混合工作区新建笔记默认应为未锁定的 source，实际 tier=%q locked=%v", item.AssetTier, item.TierLocked)
	}
	if !strings.HasSuffix(item.RelativePath, ".md") || strings.ContainsAny(item.RelativePath, "/\\:") {
		t.Fatalf("文件名应清洗并补 .md 后缀，实际 %q", item.RelativePath)
	}
	if item.UID == "" {
		t.Fatal("新建条目必须有稳定 uid")
	}
	absPath := store.ItemAbsPath(item)
	if got := mustReadTextFile(t, absPath); got != "# 研究 笔记-初稿- A\n\n" {
		t.Fatalf("默认正文应为「# 标题」+ 空行，实际 %q", got)
	}

	// 同名再建一次：自动加冲突后缀，原文件内容绝不被覆盖
	second, err := store.CreateMountMarkdown(f.research.UID, "", "研究 笔记/初稿: A", "自定义正文", nil)
	if err != nil {
		t.Fatalf("同名新建 Markdown 失败: %v", err)
	}
	if second.RelativePath == item.RelativePath {
		t.Fatalf("同名新建必须自动加冲突后缀，实际都叫 %q", second.RelativePath)
	}
	if !strings.Contains(second.RelativePath, "(2)") {
		t.Fatalf("第二个同名文件应带 (2) 后缀，实际 %q", second.RelativePath)
	}
	if got := mustReadTextFile(t, absPath); got != "# 研究 笔记-初稿- A\n\n" {
		t.Fatalf("首个文件内容被覆盖了: %q", got)
	}
	if got := mustReadTextFile(t, store.ItemAbsPath(second)); got != "自定义正文" {
		t.Fatalf("第二个文件正文不符: %q", got)
	}

	// 原始资料文件夹里应用内新建同样按「应用内新建」默认值归原始资料
	sourceItem, err := store.CreateMountMarkdown(f.source.UID, "", "论文摘要", "# 摘要\n", nil)
	if err != nil {
		t.Fatalf("原始资料文件夹新建 Markdown 失败: %v", err)
	}
	if sourceItem.AssetTier != model.AssetTierSource {
		t.Fatalf("source 文件夹应用内新建默认应为 source，实际 %q", sourceItem.AssetTier)
	}

	// 日记「今天」：首次创建 YYYY/MM/YYYY-MM-DD.md，再次点击直接打开同一条且不覆盖
	day := time.Date(2026, 12, 6, 9, 30, 0, 0, time.Local)
	journal, created, err := store.OpenOrCreateJournalToday(f.diary.UID, day)
	if err != nil {
		t.Fatalf("首次打开今日日记失败: %v", err)
	}
	if !created {
		t.Fatal("首次打开今日日记应报告 created=true")
	}
	if journal.RelativePath != "2026/12/2026-12-06.md" {
		t.Fatalf("日记相对路径不符: %q", journal.RelativePath)
	}
	if got := mustReadTextFile(t, store.ItemAbsPath(journal)); got != "# 2026-12-06\n\n" {
		t.Fatalf("日记初始正文不符: %q", got)
	}
	if journal.AssetTier != model.AssetTierSource {
		t.Fatalf("025 规格：资产文件夹新建日记默认应为 source，实际 %q", journal.AssetTier)
	}

	again, createdAgain, err := store.OpenOrCreateJournalToday(f.diary.UID, day)
	if err != nil {
		t.Fatalf("再次打开今日日记失败: %v", err)
	}
	if createdAgain || again.ID != journal.ID || again.UID != journal.UID {
		t.Fatalf("再次点击应直接打开同一条日记: created=%v id=%q/%q", createdAgain, again.ID, journal.ID)
	}
	if got := mustReadTextFile(t, store.ItemAbsPath(again)); got != "# 2026-12-06\n\n" {
		t.Fatalf("再次打开改动了已有日记: %q", got)
	}

	// 磁盘上已有用户自己写的日记、但尚未入库：对账后直接返回，绝不覆盖
	legacyDay := "2027/01/2027-01-02.md"
	legacyAbs := filepath.Join(f.diaryDir, filepath.FromSlash(legacyDay))
	mustWriteTextFile(t, legacyAbs, "# 用户自己写的日记\n\n今天很开心\n")
	legacy, createdLegacy, err := store.OpenOrCreateJournalToday(f.diary.UID, time.Date(2027, 1, 2, 8, 0, 0, 0, time.Local))
	if err != nil {
		t.Fatalf("打开已有磁盘日记失败: %v", err)
	}
	if createdLegacy {
		t.Fatal("磁盘已有日记时绝不报告 created=true")
	}
	if legacy.RelativePath != legacyDay {
		t.Fatalf("已有日记相对路径不符: %q", legacy.RelativePath)
	}
	if got := mustReadTextFile(t, legacyAbs); got != "# 用户自己写的日记\n\n今天很开心\n" {
		t.Fatalf("用户已有日记被覆盖了: %q", got)
	}

	if store.CanEditItemText(journal) != true {
		t.Fatal("可写挂载里的 Markdown 应允许直接编辑")
	}
	f.assertNoDotAssetry(t)
}

func TestM4WorkbenchNoteFromSourceLineage(t *testing.T) {
	f := newM4WorkbenchFixture(t)
	store := f.store

	source, err := store.CreateMountMarkdown(f.research.UID, "", "原始资料卡片", "# 原始资料\n\n关键结论\n", nil)
	if err != nil {
		t.Fatalf("创建来源资料失败: %v", err)
	}
	if err := store.SetItemAssetTier(source.ID, model.AssetTierSource); err != nil {
		t.Fatalf("标为原始资料失败: %v", err)
	}
	source, ok := store.ItemByID(source.ID)
	if !ok || source.AssetTier != model.AssetTierSource || !source.TierLocked {
		t.Fatalf("来源资料应已锁定为 source: %+v", source)
	}

	note, err := store.CreateNoteFromSource(source.ID, "", "", "")
	if err != nil {
		t.Fatalf("基于资料新建笔记失败: %v", err)
	}
	if note.MountID != f.research.ID {
		t.Fatalf("未指定目标时应就地新建在来源同一挂载根目录，实际 mount=%d", note.MountID)
	}
	if note.AssetTier != model.AssetTierSource {
		t.Fatalf("025 规格：提炼笔记默认应为 source，实际 %q", note.AssetTier)
	}
	wantTitle := "笔记 - " + source.Title
	if note.Title != wantTitle {
		t.Fatalf("默认标题不符: %q", note.Title)
	}
	body := mustReadTextFile(t, store.ItemAbsPath(note))
	if !strings.HasPrefix(body, "# "+wantTitle+"\n\n> 来源：") || !strings.Contains(body, source.Title) {
		t.Fatalf("默认正文应带来源标注，实际 %q", body)
	}

	// 双向血缘：笔记看来源、来源看衍生资产，都能立即查到
	sources, derived, err := store.RelationsForUID(note.UID)
	if err != nil {
		t.Fatalf("查询笔记来源失败: %v", err)
	}
	if len(sources) != 1 || sources[0].ToUID != source.UID || sources[0].Kind != model.RelationDerivedFrom {
		t.Fatalf("笔记应记录 1 条 derived_from 来源，实际 %+v", sources)
	}
	_, derivedOfSource, err := store.RelationsForUID(source.UID)
	if err != nil {
		t.Fatalf("查询来源衍生资产失败: %v", err)
	}
	if len(derivedOfSource) != 1 || derivedOfSource[0].FromUID != note.UID {
		t.Fatalf("来源应能看到 1 条衍生资产，实际 %+v", derivedOfSource)
	}
	if len(derived) != 0 {
		t.Fatalf("新建笔记本身不应有衍生条目，实际 %+v", derived)
	}

	// 显式指定目标文件夹时落在目标挂载根目录
	inDiary, err := store.CreateNoteFromSource(source.ID, f.diary.UID, "指定目标笔记", "")
	if err != nil {
		t.Fatalf("显式指定目标文件夹失败: %v", err)
	}
	if inDiary.MountID != f.diary.ID {
		t.Fatalf("应落在指定文件夹，实际 mount=%d", inDiary.MountID)
	}
	_, derivedInDiary, err := store.RelationsForUID(source.UID)
	if err != nil {
		t.Fatal(err)
	}
	if len(derivedInDiary) != 2 {
		t.Fatalf("来源应能看到 2 条衍生资产，实际 %+v", derivedInDiary)
	}

	// 来源条目不存在时必须明确报错
	if _, err := store.CreateNoteFromSource("a-999999", "", "", ""); err == nil {
		t.Fatal("来源条目不存在时必须报错")
	}
	f.assertNoDotAssetry(t)
}

func TestM4WorkbenchEditSaveUpdatesHashAndSearch(t *testing.T) {
	f := newM4WorkbenchFixture(t)
	store := f.store

	item, err := store.CreateMountMarkdown(f.research.UID, "", "会议记录", "# 会议记录\n\n苹果香蕉梨\n", nil)
	if err != nil {
		t.Fatalf("新建 Markdown 失败: %v", err)
	}
	hits := store.FilterItems(model.ItemQuery{Text: "苹果香蕉"})
	if len(hits) != 1 || hits[0].ID != item.ID {
		t.Fatalf("新建正文应可立即搜索命中，实际 %+v", hits)
	}

	snap, err := store.ReadEditableTextItem(item.ID)
	if err != nil {
		t.Fatalf("读取编辑基线失败: %v", err)
	}
	if !strings.Contains(snap.Content, "苹果香蕉梨") {
		t.Fatalf("读取内容不符: %q", snap.Content)
	}
	oldSHA := snap.Sha256

	updated, saved, err := store.SaveEditableTextItem(item.ID, "# 会议记录\n\n哈密瓜葡萄\n", snap)
	if err != nil {
		t.Fatalf("保存编辑失败: %v", err)
	}
	if saved.Sha256 != libfs.HashTextContent([]byte("# 会议记录\n\n哈密瓜葡萄\n")) {
		t.Fatalf("保存后基线 sha256 不符: %s", saved.Sha256)
	}
	if updated.Sha256 != saved.Sha256 || updated.Sha256 == oldSHA {
		t.Fatalf("条目 sha256 应立即刷新: old=%s new=%s", oldSHA, updated.Sha256)
	}
	if updated.SizeBytes != int64(len("# 会议记录\n\n哈密瓜葡萄\n")) {
		t.Fatalf("条目字节数应同步: %d", updated.SizeBytes)
	}
	if got := mustReadTextFile(t, store.ItemAbsPath(updated)); got != "# 会议记录\n\n哈密瓜葡萄\n" {
		t.Fatalf("磁盘内容不符: %q", got)
	}

	// FTS5 立即命中新正文、不再命中旧正文（搜索缓存同步失效）
	hits = store.FilterItems(model.ItemQuery{Text: "哈密瓜葡萄"})
	if len(hits) != 1 || hits[0].ID != item.ID {
		t.Fatalf("保存后新正文应可立即搜索命中，实际 %+v", hits)
	}
	if stale := store.FilterItems(model.ItemQuery{Text: "苹果香蕉"}); len(stale) != 0 {
		t.Fatalf("旧正文不应再被搜索命中，实际 %+v", stale)
	}

	// 重新打开库后 sha256/正文仍与磁盘一致（真落库而非内存假象）
	reopened := NewLibraryStore()
	t.Cleanup(func() { reopened.Close() })
	if err := reopened.OpenHub(f.hubDir); err != nil {
		t.Fatalf("重开库失败: %v", err)
	}
	reItem, ok := reopened.ItemByID(item.ID)
	if !ok {
		t.Fatalf("重开后找不到条目: %s", item.ID)
	}
	if reItem.Sha256 != saved.Sha256 || reItem.SizeBytes != saved.Size {
		t.Fatalf("重开后条目事实不符: sha=%s size=%d", reItem.Sha256, reItem.SizeBytes)
	}
	if hits := reopened.FilterItems(model.ItemQuery{Text: "哈密瓜葡萄"}); len(hits) != 1 {
		t.Fatalf("重开后新正文应可搜索命中，实际 %+v", hits)
	}

	// 扫描入库的文本类文件同样允许直接编辑，图片与收藏夹条目不允许
	mustWriteTextFile(t, filepath.Join(f.researchDir, "样式.css"), "body { color: #333; }\n")
	mustWriteTextFile(t, filepath.Join(f.researchDir, "配图.png"), "not-a-real-png")
	if _, err := store.ReconcileMount(f.research.UID); err != nil {
		t.Fatal(err)
	}
	editable := 0
	for _, it := range store.Items() {
		switch it.RelativePath {
		case "样式.css":
			if !store.CanEditItemText(it) {
				t.Fatalf("扫描入库的 .css 文本应允许直接编辑: %+v", it)
			}
			editable++
		case "配图.png":
			if store.CanEditItemText(it) {
				t.Fatal("图片不应允许工作台直接编辑")
			}
		}
	}
	if editable != 1 {
		t.Fatalf("应命中 1 个可编辑文本条目，实际 %d", editable)
	}
	if store.CanEditItemText(model.AssetItem{Space: model.ItemSpaceCollection, RelativePath: "a.md", Ext: ".md"}) {
		t.Fatal("收藏夹条目不应允许工作台直接编辑")
	}
	f.assertNoDotAssetry(t)
}

func TestM4WorkbenchExternalConflictBlocksOverwriteAndCopySaves(t *testing.T) {
	f := newM4WorkbenchFixture(t)
	store := f.store

	item, err := store.CreateMountMarkdown(f.research.UID, "", "冲突测试", "# 冲突测试\n\n我的原稿\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	absPath := store.ItemAbsPath(item)
	snap, err := store.ReadEditableTextItem(item.ID)
	if err != nil {
		t.Fatal(err)
	}

	// 外部编辑器改写文件（内容、大小与 mtime 都变了）
	external := "# 外部程序写入\n\n这段内容绝不能被工作台覆盖\n"
	mustWriteTextFile(t, absPath, external)

	if _, _, err := store.SaveEditableTextItem(item.ID, "我的覆盖内容", snap); !errors.Is(err, libfs.ErrExternalConflict) {
		t.Fatalf("外部修改后保存必须返回 ErrExternalConflict，实际 %v", err)
	}
	if got := mustReadTextFile(t, absPath); got != external {
		t.Fatalf("外部修改内容被覆盖了: %q", got)
	}
	// 数据库仍保持打开时的事实（未写入假数据）
	if current, ok := store.ItemByID(item.ID); !ok || current.Sha256 != item.Sha256 {
		t.Fatalf("冲突被拒后不应改动条目事实: %+v", current)
	}

	// 另存为副本：新文件独占创建并入库，原文件与外部内容都不动
	copied, copiedSnap, err := store.SaveEditableTextItemAsCopy(item.ID, "# 我的冲突副本\n")
	if err != nil {
		t.Fatalf("另存为副本失败: %v", err)
	}
	if copied.ID == item.ID || copied.UID == item.UID {
		t.Fatal("另存副本必须生成新的独立条目")
	}
	if copied.RelativePath == item.RelativePath {
		t.Fatalf("副本不应覆盖原路径: %q", copied.RelativePath)
	}
	if !strings.Contains(copied.RelativePath, "冲突副本") {
		t.Fatalf("副本文件名应含「冲突副本」，实际 %q", copied.RelativePath)
	}
	if copied.AssetTier != item.AssetTier || copied.MountID != item.MountID || copied.Space != model.ItemSpaceMount {
		t.Fatalf("副本应继承原条目阶段与挂载: %+v", copied)
	}
	if got := mustReadTextFile(t, store.ItemAbsPath(copied)); got != "# 我的冲突副本\n" {
		t.Fatalf("副本内容不符: %q", got)
	}
	if copiedSnap.Sha256 != libfs.HashTextContent([]byte("# 我的冲突副本\n")) {
		t.Fatalf("副本基线 sha256 不符: %s", copiedSnap.Sha256)
	}
	if got := mustReadTextFile(t, absPath); got != external {
		t.Fatalf("另存副本后原文件被改动了: %q", got)
	}
	if hits := store.FilterItems(model.ItemQuery{Text: "冲突副本"}); len(hits) != 1 || hits[0].ID != copied.ID {
		t.Fatalf("副本正文应已入库并可搜索命中，实际 %+v", hits)
	}
	f.assertNoDotAssetry(t)
}

func TestM4WorkbenchRenameKeepsIdentityAndRejectsOverwrite(t *testing.T) {
	f := newM4WorkbenchFixture(t)
	store := f.store

	source, err := store.CreateMountMarkdown(f.research.UID, "", "来源资料", "# 来源\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	note, err := store.CreateNoteFromSource(source.ID, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	store.AddTag(note.ID, "重要")
	store.UpdateNote(note.ID, "这是个人备注，改名后必须保留")
	before, ok := store.ItemByID(note.ID)
	if !ok {
		t.Fatal("找不到新建笔记")
	}
	oldAbs := store.ItemAbsPath(before)

	renamed, err := store.RenameMountItem(note.ID, "重命名后的笔记.md")
	if err != nil {
		t.Fatalf("重命名失败: %v", err)
	}
	if renamed.UID != before.UID || renamed.ID != before.ID {
		t.Fatalf("重命名必须保留 uid 与 id: before=%q/%q after=%q/%q", before.UID, before.ID, renamed.UID, renamed.ID)
	}
	if renamed.RelativePath != "重命名后的笔记.md" {
		t.Fatalf("重命名后相对路径不符: %q", renamed.RelativePath)
	}
	if renamed.Title != "重命名后的笔记" || renamed.Ext != ".md" || renamed.Kind != model.AssetKindText {
		t.Fatalf("重命名后名字/扩展名/类型不符: %+v", renamed)
	}
	if len(renamed.Tags) != 1 || renamed.Tags[0] != "重要" {
		t.Fatalf("重命名必须保留标签，实际 %+v", renamed.Tags)
	}
	if renamed.Note != "这是个人备注，改名后必须保留" {
		t.Fatalf("重命名必须保留备注，实际 %q", renamed.Note)
	}
	if _, err := os.Stat(oldAbs); !os.IsNotExist(err) {
		t.Fatalf("重命名后旧文件应已不存在: %v", err)
	}
	if got := mustReadTextFile(t, store.ItemAbsPath(renamed)); !strings.Contains(got, "> 来源：") {
		t.Fatalf("重命名后文件内容应原样保留: %q", got)
	}

	// 血缘关联完全不变（双向都能查到）
	sources, _, err := store.RelationsForUID(renamed.UID)
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 1 || sources[0].ToUID != source.UID {
		t.Fatalf("重命名后血缘应保持不变，实际 %+v", sources)
	}

	// 目标同名文件已存在：拒绝覆盖，双方文件与索引都保持原样
	if _, err := store.CreateMountMarkdown(f.research.UID, "", "占位", "占位内容", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RenameMountItem(note.ID, "占位.md"); err == nil {
		t.Fatal("目标同名文件存在时必须拒绝重命名覆盖")
	}
	afterFail, ok := store.ItemByID(note.ID)
	if !ok || afterFail.RelativePath != "重命名后的笔记.md" {
		t.Fatalf("拒绝覆盖后条目相对路径不应变化: %+v", afterFail)
	}
	if got := mustReadTextFile(t, filepath.Join(f.researchDir, "占位.md")); got != "占位内容" {
		t.Fatalf("目标同名文件被覆盖了: %q", got)
	}
	if got := mustReadTextFile(t, store.ItemAbsPath(afterFail)); !strings.Contains(got, "> 来源：") {
		t.Fatalf("原文件在任何情况下都不应被覆盖: %q", got)
	}
	f.assertNoDotAssetry(t)
}

func TestM4WorkbenchReadOnlyManagedTrashAndOfflineDenyWrites(t *testing.T) {
	f := newM4WorkbenchFixture(t)
	store := f.store

	item, err := store.CreateMountMarkdown(f.research.UID, "", "只读保护测试", "# 只读保护测试\n\n原文\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	absPath := store.ItemAbsPath(item)
	snap, err := store.ReadEditableTextItem(item.ID)
	if err != nil {
		t.Fatal(err)
	}
	source, err := store.CreateMountMarkdown(f.source.UID, "", "来源", "# 来源\n", nil)
	if err != nil {
		t.Fatal(err)
	}

	setCapability := func(cap model.MountCapability) {
		t.Helper()
		for _, uid := range []string{f.research.UID, f.diary.UID} {
			if err := store.UpdateMountCapability(uid, cap); err != nil {
				t.Fatalf("设置文件夹权限失败: %v", err)
			}
		}
	}

	assertAllWritesDenied := func(label string) {
		t.Helper()
		if _, err := store.CreateMountMarkdown(f.research.UID, "", "被拒绝的笔记", "内容", nil); err == nil {
			t.Fatalf("%s：新建 Markdown 必须被拒绝", label)
		}
		if _, err := store.CreateMountSubdir(f.research.UID, "", "被拒绝的目录"); err == nil {
			t.Fatalf("%s：新建子目录必须被拒绝", label)
		}
		if _, _, err := store.SaveEditableTextItem(item.ID, "改写内容", snap); err == nil {
			t.Fatalf("%s：保存编辑必须被拒绝", label)
		}
		if _, _, err := store.SaveEditableTextItemAsCopy(item.ID, "副本内容"); err == nil {
			t.Fatalf("%s：另存副本必须被拒绝", label)
		}
		if _, err := store.RenameMountItem(item.ID, "被拒绝的重命名.md"); err == nil {
			t.Fatalf("%s：重命名必须被拒绝", label)
		}
		if _, _, err := store.OpenOrCreateJournalToday(f.diary.UID, time.Date(2030, 5, 6, 0, 0, 0, 0, time.Local)); err == nil {
			t.Fatalf("%s：新建日记必须被拒绝", label)
		}
		if _, err := store.CreateNoteFromSource(source.ID, f.research.UID, "被拒绝的提炼", ""); err == nil {
			t.Fatalf("%s：基于资料新建笔记必须被拒绝", label)
		}
		// 离线挂载的原文件不可达，只在可达时核对内容未被改动
		if raw, readErr := os.ReadFile(absPath); readErr == nil {
			if string(raw) != "# 只读保护测试\n\n原文\n" {
				t.Fatalf("%s：被拒绝的写操作改动了原文件: %q", label, string(raw))
			}
		} else if !os.IsNotExist(readErr) {
			t.Fatalf("%s：读取原文件失败: %v", label, readErr)
		}
	}

	// read_only：只读浏览可以，任何写入通道一律拒绝
	setCapability(model.MountCapabilityReadOnly)
	if got, err := store.ReadEditableTextItem(item.ID); err != nil || !strings.Contains(got.Content, "原文") {
		t.Fatalf("只读挂载应仍允许读取编辑基线: %v %q", err, got.Content)
	}
	if store.CanEditItemText(item) {
		t.Fatal("只读挂载的条目不应允许直接编辑")
	}
	assertAllWritesDenied("read_only")

	// managed_trash：只允许移入废纸篓，写入通道同样一律拒绝
	setCapability(model.MountCapabilityManagedTrash)
	if store.CanEditItemText(item) {
		t.Fatal("managed_trash 挂载的条目不应允许直接编辑")
	}
	assertAllWritesDenied("managed_trash")

	// 恢复 read_write 后写入恢复可用
	setCapability(model.MountCapabilityReadWrite)
	fresh, err := store.ReadEditableTextItem(item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.SaveEditableTextItem(item.ID, "# 只读保护测试\n\n恢复写入\n", fresh); err != nil {
		t.Fatalf("恢复可写后保存应成功: %v", err)
	}

	// 离线：目录不可达时挂载置 offline，所有写入通道同样拒绝
	movedResearch := f.researchDir + "-moved"
	movedDiary := f.diaryDir + "-moved"
	if err := os.Rename(f.researchDir, movedResearch); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(f.diaryDir, movedDiary); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Rename(movedResearch, f.researchDir)
		_ = os.Rename(movedDiary, f.diaryDir)
	})
	if !store.RefreshMountOnlineStates() {
		t.Fatal("目录不可达时应检测到在线状态变化")
	}
	if m, ok := store.MountByUID(f.research.UID); !ok || m.State != model.MountStateOffline {
		t.Fatalf("挂载应置为 offline，实际 %+v", m)
	}
	assertAllWritesDenied("offline")
	if err := os.Rename(movedResearch, f.researchDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(movedDiary, f.diaryDir); err != nil {
		t.Fatal(err)
	}
	if !store.RefreshMountOnlineStates() {
		t.Fatal("目录恢复后应检测回在线")
	}
}

func TestM4WorkbenchRejectsSymlinkEscapeAndOversize(t *testing.T) {
	f := newM4WorkbenchFixture(t)
	store := f.store

	outsideDir := t.TempDir()
	if err := os.Symlink(outsideDir, filepath.Join(f.researchDir, "外部链接")); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateMountMarkdown(f.research.UID, "外部链接", "逃逸笔记", "内容", nil); err == nil {
		t.Fatal("经符号链接指向挂载根外的子目录必须拒绝新建")
	}
	if _, err := store.CreateMountSubdir(f.research.UID, "外部链接", "逃逸目录"); err == nil {
		t.Fatal("经符号链接指向挂载根外的子目录必须拒绝建目录")
	}
	entries, err := os.ReadDir(outsideDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("挂载根外目录被写入了: %v", entries)
	}

	// 挂载内指向挂载根外的符号链接文件：不参与索引，也不允许编辑
	outsideFile := filepath.Join(outsideDir, "秘密.txt")
	mustWriteTextFile(t, outsideFile, "挂载根外内容")
	if err := os.Symlink(outsideFile, filepath.Join(f.researchDir, "逃逸文件.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReconcileMount(f.research.UID); err != nil {
		t.Fatal(err)
	}
	for _, it := range store.Items() {
		if it.RelativePath == "逃逸文件.txt" {
			t.Fatalf("指向挂载根外的符号链接不应被索引: %+v", it)
		}
	}
	if got := mustReadTextFile(t, outsideFile); got != "挂载根外内容" {
		t.Fatalf("挂载根外文件被改动了: %q", got)
	}

	// 超过 2 MB 的文件不能直接编辑，但可作为只读条目正常浏览
	oversize := make([]byte, libfs.MaxEditableTextBytes+1)
	for i := range oversize {
		oversize[i] = 'a'
	}
	mustWriteTextFile(t, filepath.Join(f.researchDir, "超大笔记.md"), string(oversize))
	if _, err := store.ReconcileMount(f.research.UID); err != nil {
		t.Fatal(err)
	}
	var bigItem model.AssetItem
	for _, it := range store.Items() {
		if it.RelativePath == "超大笔记.md" {
			bigItem = it
		}
	}
	if bigItem.ID == "" {
		t.Fatal("超大文本文件应作为普通条目入库")
	}
	if store.CanEditItemText(bigItem) {
		t.Fatal("超过 2 MB 的文件不应允许直接编辑")
	}
	if _, err := store.ReadEditableTextItem(bigItem.ID); !errors.Is(err, libfs.ErrFileTooLargeToEdit) {
		t.Fatalf("超过 2 MB 的文件读取编辑基线必须返回 ErrFileTooLargeToEdit，实际 %v", err)
	}
	if _, _, err := store.SaveEditableTextItem(bigItem.ID, "改写", libfs.TextFileSnapshot{}); err == nil {
		t.Fatal("超过 2 MB 的文件保存必须被拒绝")
	}
	f.assertNoDotAssetry(t)
}
