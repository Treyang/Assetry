package core

import (
	"os"
	"path/filepath"
	"testing"

	"assetry/internal/core/model"
)

func TestDissolveMountKeepAndRemoveItems(t *testing.T) {
	base := t.TempDir()
	hubDir := filepath.Join(base, "hub")
	keepDir := filepath.Join(base, "keep-group")
	dropDir := filepath.Join(base, "drop-group")
	for _, d := range []string{keepDir, dropDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(keepDir, "keep.txt"), []byte("保留我"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dropDir, "drop.txt"), []byte("移除记录但保留磁盘文件"), 0o644); err != nil {
		t.Fatal(err)
	}

	store := NewLibraryStore()
	defer store.Close()
	if err := store.OpenHub(hubDir); err != nil {
		t.Fatal(err)
	}

	keepMount, err := store.AddMount(keepDir, AddMountOptions{DisplayName: "保留分组", Capability: model.MountCapabilityReadWrite, Template: model.MountTemplateGallery})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReconcileMount(keepMount.UID); err != nil {
		t.Fatal(err)
	}
	dropMount, err := store.AddMount(dropDir, AddMountOptions{DisplayName: "移除分组", Capability: model.MountCapabilityReadWrite, Template: model.MountTemplateGallery})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReconcileMount(dropMount.UID); err != nil {
		t.Fatal(err)
	}

	// 1. 仅解散分组，保留内容在「全部」中（迁入收件箱）
	moved, err := store.DissolveMount(keepMount.UID, false)
	if err != nil {
		t.Fatalf("解散并保留内容失败: %v", err)
	}
	if moved != 1 {
		t.Fatalf("期望迁移 1 项到收件箱，实际 %d", moved)
	}
	if _, ok := store.MountByUID(keepMount.UID); ok {
		t.Fatal("解散后原分组应已移除")
	}
	inbox, ok := store.systemMount(model.MountKindSystemInbox)
	if !ok {
		t.Fatal("应存在系统收件箱")
	}
	var keptFound bool
	for _, it := range store.Items() {
		if it.Title == "keep" || filepath.Base(it.RelativePath) == "keep.txt" {
			keptFound = true
			if it.MountID != inbox.ID {
				t.Fatalf("保留内容应迁入收件箱: got mount_id=%d want=%d", it.MountID, inbox.ID)
			}
			if _, statErr := os.Stat(store.ItemAbsPath(it)); statErr != nil {
				t.Fatalf("保留内容文件应真实可访问: %v", statErr)
			}
		}
	}
	if !keptFound {
		t.Fatal("保留内容应在「全部」条目中继续存在")
	}

	// 2. 解散分组并移除内容记录（磁盘原文件仍保留）
	if _, err := store.DissolveMount(dropMount.UID, true); err != nil {
		t.Fatalf("解散并移除内容失败: %v", err)
	}
	if _, ok := store.MountByUID(dropMount.UID); ok {
		t.Fatal("移除后原分组应已移除")
	}
	for _, it := range store.Items() {
		if filepath.Base(it.RelativePath) == "drop.txt" {
			t.Fatal("选择移除内容时，条目记录应已移出活跃列表")
		}
	}
	if _, err := os.Stat(filepath.Join(dropDir, "drop.txt")); err != nil {
		t.Fatalf("解散分组绝不删除磁盘原文件: %v", err)
	}
}
