package core

import (
	"assetry/internal/core/model"
	"slices"
	"testing"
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
