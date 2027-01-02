package core

import (
	"assetry/internal/core/model"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestUserTagCreateRenameDeleteAndEmptyPersistence(t *testing.T) {
	store := newScreenshotFixture(t).store

	// 新建空标签：允许 0 条目长期留在 UserTags 中，即使后续编辑条目触发孤立标签清理也不丢失。
	created, err := store.CreateTag("#设计灵感")
	if err != nil || created != "设计灵感" {
		t.Fatalf("CreateTag 失败: got=%q err=%v", created, err)
	}
	if got := store.UserTags(); !slices.Contains(got, "设计灵感") {
		t.Fatalf("空标签未持久化: %v", got)
	}
	// 重名幂等返回原名
	if dup, err := store.CreateTag("设计灵感"); err != nil || dup != "设计灵感" {
		t.Fatalf("重复 CreateTag 应幂等返回: got=%q err=%v", dup, err)
	}

	// 新建一条笔记并打上该标签 + 另一个临时标签
	store.IngestTextOrURL("测试标签联动", false)
	items := store.ReadItemsView()
	if len(items) == 0 {
		t.Fatal("IngestTextOrURL 失败")
	}
	note := &items[0]
	store.AddTag(note.ID, "设计灵感")
	store.AddTag(note.ID, "临时")
	store.RemoveTag(note.ID, "临时")
	if got := store.UserTags(); !slices.Contains(got, "设计灵感") {
		t.Fatalf("移除其他标签后，用户空标签仍应保留: %v", got)
	}

	// 重命名标签：条目、UserTags 与 FTS 均同步更新
	n, err := store.RenameTag("设计灵感", "视觉参考")
	if err != nil || n != 1 {
		t.Fatalf("RenameTag 失败: affected=%d err=%v", n, err)
	}
	updated, ok := store.ItemByID(note.ID)
	if !ok || !slices.Contains(updated.Tags, "视觉参考") || slices.Contains(updated.Tags, "设计灵感") {
		t.Fatalf("条目标签未同步重命名: %+v", updated.Tags)
	}
	if got := store.UserTags(); !slices.Contains(got, "视觉参考") || slices.Contains(got, "设计灵感") {
		t.Fatalf("UserTags 未同步重命名: %v", got)
	}

	// 删除标签：解除条目上的标签并删掉标签定义，绝不删除条目本身
	removed, err := store.DeleteTag("视觉参考")
	if err != nil || removed != 1 {
		t.Fatalf("DeleteTag 失败: affected=%d err=%v", removed, err)
	}
	afterDel, ok := store.ItemByID(note.ID)
	if !ok || slices.Contains(afterDel.Tags, "视觉参考") {
		t.Fatalf("删除标签后条目必须保留且不再带该标签: ok=%v tags=%v", ok, afterDel.Tags)
	}
	if got := store.UserTags(); slices.Contains(got, "视觉参考") {
		t.Fatalf("UserTags 应已删除该标签: %v", got)
	}
}

func TestUserTagDoesNotLeakCollectionOnlyTags(t *testing.T) {
	store := newScreenshotFixture(t).store
	col, err := store.CreateCollectionNote("收藏测试", "正文", "https://example.com/a", []string{"收藏专属标签"})
	if err != nil || col.Space != model.ItemSpaceCollection {
		t.Fatalf("创建收藏失败: %+v err=%v", col, err)
	}
	if got := store.UserTags(); slices.Contains(got, "收藏专属标签") {
		t.Fatalf("收藏专属标签绝不能混入 UserTags: %v", got)
	}
}

func TestPersonalTagLifecycle(t *testing.T) {
	s := newScreenshotFixture(t).store
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "旧图.png"), m2TestPNGBytes(), 0600); err != nil {
		t.Fatal(err)
	}
	m, err := s.AddMount(dir, AddMountOptions{DisplayName: "测试"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ReconcileMount(m.UID); err != nil {
		t.Fatal(err)
	}
	id := s.ReadItemsView()[0].ID
	s.AddTag(id, "UI")
	s.AddTag(id, "界面")
	edit := func(action, tag, value string) {
		t.Helper()
		if _, err := s.EditTag(action, tag, value); err != nil {
			t.Fatal(err)
		}
	}
	edit("aliases", "UI", "用户界面")
	if _, err := s.CreateTag("用户界面"); err == nil {
		t.Fatal("不能把别名再建成正式标签")
	}
	edit("merge", "界面", "UI")
	edit("archive", "UI", "")
	cat, err := s.TagCatalog()
	if err != nil || !cat.Archived["UI"] || cat.Resolve("用户界面") != "UI" || cat.Resolve("界面") != "UI" {
		t.Fatalf("归档或合并丢失别名 %+v %v", cat, err)
	}
	edit("restore", "UI", "")
	edit("delete", "UI", "")
	s.AddTag(id, "树")
	edit("undo", "", "")
	item, _ := s.ItemByID(id)
	if len(item.Tags) != 2 || !hasTagFold(item.Tags, "树") || !hasTagFold(item.Tags, "UI") {
		t.Fatalf("撤回损坏其它标签 %v", item.Tags)
	}
}

func TestPersonalTagsFollowUndo(t *testing.T) {
	s := newTestLibraryStore(t)
	a := insertVisualTestItem(t, s, "示例", time.Now(), 100)
	b := insertVisualTestItem(t, s, "旧图", time.Now(), 100)
	if _, err := s.CreateTag("UI"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddTagToItems([]string{a.ID, b.ID}, "界面"); err != nil {
		t.Fatal(err)
	}
	if s.DeleteItem(a.ID) != DeletePerformed {
		t.Fatal("删除测试记录失败")
	}
	if _, err := s.EditTag("merge", "界面", "UI"); err != nil {
		t.Fatal(err)
	}
	if got := s.UndoLastDelete(); got == nil || !slices.Equal(got.Tags, []string{"UI"}) {
		t.Fatalf("素材撤回带回旧标签 %+v", got)
	}
	if n, err := s.AddTagToItems([]string{a.ID}, "界面"); n != 0 || err != nil {
		t.Fatalf("旧别名重复打标 %v %v", n, err)
	}
}

func BenchmarkTagCatalogAndResolve(b *testing.B) {
	store := newTestLibraryStore(b)
	for i := 0; i < 40; i++ {
		name := fmt.Sprintf("tag-%02d", i)
		if _, err := store.CreateTag(name); err != nil {
			b.Fatalf("CreateTag: %v", err)
		}
		if _, err := store.EditTag("aliases", name, fmt.Sprintf("alias-%02d-a, alias-%02d-b, alias-%02d-c", i, i, i)); err != nil {
			b.Fatalf("EditTag aliases: %v", err)
		}
	}
	queries := []string{"alias-00-a", "alias-19-b", "alias-39-c", "tag-25", "nonexistent-tag"}
	b.ResetTimer()
	for b.Loop() {
		cat, err := store.TagCatalog()
		if err != nil {
			b.Fatalf("TagCatalog: %v", err)
		}
		for _, q := range queries {
			_ = cat.Resolve(q)
		}
	}
}
