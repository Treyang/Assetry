package core

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"assetry/internal/core/model"
)

func TestPrepareAIActionInputSelectionPriorityAndCompose(t *testing.T) {
	f := newM4WorkbenchFixture(t)
	store := f.store
	item, err := store.CreateMountMarkdown(f.research.UID, "", "研究笔记", "# 研究笔记\n正文关键句 ABCDEF\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	store.UpdateNote(item.ID, "我的旧备注")

	got, err := store.PrepareAIActionInput(item.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Text, "ABCDEF") {
		t.Fatalf("应综合文档正文: %q", got.Text)
	}
	if got.CurrentNote != "我的旧备注" {
		t.Fatalf("当前备注基线应为条目 Note: %q", got.CurrentNote)
	}
	// selection 优先。
	got, err = store.PrepareAIActionInput(item.ID, "划选的片段 GHIJKL")
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != "划选的片段 GHIJKL" {
		t.Fatalf("选区应优先: %q", got.Text)
	}
	if _, err := store.PrepareAIActionInput("a-999999", ""); err == nil {
		t.Fatal("不存在条目应报错")
	}
}

func TestApplyAIActionNoteCAS(t *testing.T) {
	f := newM4WorkbenchFixture(t)
	store := f.store
	item, err := store.CreateMountMarkdown(f.research.UID, "", "备注测试", "# 正文\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	store.UpdateNote(item.ID, "基线备注")

	// 基线一致 -> 追加写入。
	if err := store.ApplyAIActionNote(item.ID, "AI 产出一段", "基线备注"); err != nil {
		t.Fatal(err)
	}
	stored, ok := store.ItemByID(item.ID)
	if !ok || stored.Note != "基线备注\n\nAI 产出一段" {
		t.Fatalf("追加后备注不符: ok=%v note=%q", ok, stored.Note)
	}
	// 基线过期 -> CAS 冲突且绝不覆盖。
	err = store.ApplyAIActionNote(item.ID, "不应写入", "基线备注")
	if !errors.Is(err, ErrAIActionNoteConflict) {
		t.Fatalf("应返回 CAS 冲突错误: %v", err)
	}
	stored, _ = store.ItemByID(item.ID)
	if strings.Contains(stored.Note, "不应写入") {
		t.Fatalf("冲突时绝不能覆盖: %q", stored.Note)
	}
	// 用新基线再追加成功。
	if err := store.ApplyAIActionNote(item.ID, "第二段产出", stored.Note); err != nil {
		t.Fatal(err)
	}
	stored, _ = store.ItemByID(item.ID)
	if !strings.Contains(stored.Note, "第二段产出") {
		t.Fatalf("二次追加应成功: %q", stored.Note)
	}
	if err := store.ApplyAIActionNote(item.ID, "  ", stored.Note); err == nil {
		t.Fatal("空产出应拒绝")
	}
}

func TestSaveAIActionMarkdownLineageAndReadOnlyReject(t *testing.T) {
	f := newM4WorkbenchFixture(t)
	store := f.store
	source, err := store.CreateMountMarkdown(f.research.UID, "", "来源资料", "# 来源\n原文。\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	created, err := store.SaveAIActionMarkdown(source.ID, "AI 总结", "# 总结\n这是 AI 产出。\n", "")
	if err != nil {
		t.Fatal(err)
	}
	if created.ID == source.ID || !strings.HasSuffix(created.RelativePath, ".md") {
		t.Fatalf("应新建独立 Markdown 条目: %+v", created)
	}
	abs := filepath.Join(f.researchDir, filepath.FromSlash(created.RelativePath))
	data, err := os.ReadFile(abs)
	if err != nil || !strings.Contains(string(data), "AI 产出") {
		t.Fatalf("派生文件应落盘在目标挂载: %v data=%q", err, data)
	}
	if strings.Contains(created.RelativePath, ".assetry") {
		t.Fatal("派生文件绝不能落在 .assetry 下")
	}
	// 双向血缘：新条目 derived_from 来源；来源的派生侧能看到新条目。
	sources, _, err := store.RelationsForUID(created.UID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, rel := range sources {
		if rel.ToUID == source.UID && rel.Kind == model.RelationDerivedFrom {
			found = true
		}
	}
	if !found {
		t.Fatalf("应写 derived_from 血缘: %+v", sources)
	}
	_, derived2, err := store.RelationsForUID(source.UID)
	if err != nil {
		t.Fatal(err)
	}
	found = false
	for _, rel := range derived2 {
		if rel.FromUID == created.UID {
			found = true
		}
	}
	if !found {
		t.Fatalf("来源侧应能反查派生条目: %+v", derived2)
	}
	f.assertNoDotAssetry(t)

	// 只读挂载必须拒绝另存。
	roDir := filepath.Join(t.TempDir(), "只读库")
	if err := os.MkdirAll(roDir, 0o755); err != nil {
		t.Fatal(err)
	}
	roMount, err := store.AddMount(roDir, AddMountOptions{
		DisplayName: "只读库", DefaultTier: model.MountDefaultTierAsset, Capability: model.MountCapabilityReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveAIActionMarkdown(source.ID, "不应成功", "# 内容\n", roMount.UID); err == nil {
		t.Fatal("只读挂载应拒绝另存 Markdown")
	}
}
