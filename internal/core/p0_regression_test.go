package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"assetry/internal/core/model"
)

// TestP0CrossSpaceXPostDoesNotCollideWithSavedMountAsset 回归验证 P0 #1：
// X 收藏帖转存到挂载盘后保留相同 SourceURL，删除收藏帖绝不连带误删用户挂载盘里的正式资产。
func TestP0CrossSpaceXPostDoesNotCollideWithSavedMountAsset(t *testing.T) {
	root := t.TempDir()
	hubDir := filepath.Join(root, "hub")
	wsDir := filepath.Join(root, "ws")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	st := NewLibraryStore()
	defer st.Close()
	st.SetTrashService(newTempTrashService(t))
	if err := st.OpenHub(hubDir); err != nil {
		t.Fatalf("OpenHub: %v", err)
	}
	m, err := st.AddMount(wsDir, AddMountOptions{
		DisplayName: "工作区",
		Capability:  model.MountCapabilityReadWrite,
		DefaultTier: model.MountDefaultTierAsset,
	})
	if err != nil {
		t.Fatalf("AddMount: %v", err)
	}

	tweetURL := "https://x.com/tester/status/998877665544"
	clip, err := st.IngestExternalClip(model.ExternalClipInput{
		Kind:      "link",
		URL:       tweetURL,
		Title:     "测试 X 推文",
		Note:      "推文正文内容",
		SourceURL: tweetURL,
	})
	if err != nil {
		t.Fatalf("IngestExternalClip: %v", err)
	}

	saved, err := st.SaveCollectionGroupToAsset(clip.ID, m.UID)
	if err != nil {
		t.Fatalf("SaveCollectionGroupToAsset: %v", err)
	}
	if len(saved.CreatedItems) == 0 {
		t.Fatal("转存应至少产出 1 条正式资产")
	}

	// 验证 GroupKeyForItem 绝不把挂载盘正式资产与收藏帖归进同组
	for _, sItem := range saved.CreatedItems {
		if key := model.GroupKeyForItem(sItem); key != "" {
			t.Fatalf("挂载盘正式资产不应生成 X 分组键: got %q item=%+v", key, sItem)
		}
	}

	// 删除原收藏帖，必须只删收藏帖，挂载盘正式资产完整无损
	if out := st.DeleteItemGroup(clip.ID); out != DeletePerformed {
		t.Fatalf("删除收藏帖失败: outcome=%v", out)
	}
	for _, sItem := range saved.CreatedItems {
		if _, ok := st.ItemByUID(sItem.UID); !ok {
			t.Fatalf("删除收藏帖误删了挂载盘正式资产: %s", sItem.UID)
		}
		if _, err := os.Stat(sItem.LocalFilePath); err != nil {
			t.Fatalf("挂载盘正式资产文件被误删: %s (%v)", sItem.LocalFilePath, err)
		}
	}
}

// TestP0MoveItemsConflictRollbackNeverOverwritesExternalFile 回归验证 P0 #2：
// MoveItemsToMount 隔离后原路径被外部程序写入新版本，冲突回退必须保留外部新文件绝不覆写。
func TestP0MoveItemsConflictRollbackNeverOverwritesExternalFile(t *testing.T) {
	root := t.TempDir()
	hubDir := filepath.Join(root, "hub")
	srcDir := filepath.Join(root, "src")
	dstDir := filepath.Join(root, "dst")
	for _, d := range []string{srcDir, dstDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	srcFile := filepath.Join(srcDir, "design.txt")
	if err := os.WriteFile(srcFile, []byte("v1-original"), 0o644); err != nil {
		t.Fatal(err)
	}

	st := NewLibraryStore()
	defer st.Close()
	if err := st.OpenHub(hubDir); err != nil {
		t.Fatal(err)
	}
	srcMount, err := st.AddMount(srcDir, AddMountOptions{DisplayName: "源目录", Capability: model.MountCapabilityReadWrite})
	if err != nil {
		t.Fatal(err)
	}
	dstMount, err := st.AddMount(dstDir, AddMountOptions{DisplayName: "目标目录", Capability: model.MountCapabilityReadWrite})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ReconcileMount(srcMount.UID); err != nil {
		t.Fatal(err)
	}
	items := st.Items()
	if len(items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(items))
	}

	// 模拟：在隔离前被外部改成 v2，在隔离后原路径又被外部写入 v3
	st.moveBeforeRemoveHook = func(p string) {
		_ = os.WriteFile(p, []byte("v2-modified-before-quarantine"), 0o644)
	}
	st.moveAfterQuarantineHook = func(p string) {
		_ = os.WriteFile(p, []byte("v3-fresh-external-version"), 0o644)
	}

	moved, _ := st.MoveItemsToMount([]string{items[0].ID}, dstMount.UID)
	if moved != 0 {
		t.Fatalf("外部修改时不应提交移动: moved=%d", moved)
	}
	gotV3, err := os.ReadFile(srcFile)
	if err != nil {
		t.Fatalf("原路径新版本丢失: %v", err)
	}
	if string(gotV3) != "v3-fresh-external-version" {
		t.Fatalf("原路径外部新版本被冲突回退覆写！got=%q", string(gotV3))
	}
	// v2 隔离副本应保存在同目录不冲突文件名（design (2).txt）
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		t.Fatal(err)
	}
	foundV2 := false
	for _, e := range entries {
		if e.Name() == "design.txt" || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		raw, _ := os.ReadFile(filepath.Join(srcDir, e.Name()))
		if string(raw) == "v2-modified-before-quarantine" {
			foundV2 = true
		}
	}
	if !foundV2 {
		t.Fatalf("隔离出来的 v2 版本未安全保留到不冲突副本")
	}
}

// TestP1RelinkMissingFilePersistsAcrossReopen 回归验证 P1 #4：
// RelinkMissingFile 必须将新 rel_path 与 missing=0 落盘 SQLite，重开库后不丢失。
func TestP1RelinkMissingFilePersistsAcrossReopen(t *testing.T) {
	root := t.TempDir()
	hubDir := filepath.Join(root, "hub")
	wsDir := filepath.Join(root, "ws")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	orig := filepath.Join(wsDir, "lost.txt")
	if err := os.WriteFile(orig, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := NewLibraryStore()
	if err := st.OpenHub(hubDir); err != nil {
		t.Fatal(err)
	}
	m, err := st.AddMount(wsDir, AddMountOptions{DisplayName: "工作区", Capability: model.MountCapabilityReadWrite})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ReconcileMount(m.UID); err != nil {
		t.Fatal(err)
	}
	it := st.Items()[0]

	// 删掉原文件并触发对账标缺失
	_ = os.Remove(orig)
	if _, err := st.ReconcileMount(m.UID); err != nil {
		t.Fatal(err)
	}
	replacement := filepath.Join(wsDir, "found.txt")
	if err := os.WriteFile(replacement, []byte("hello-recovered"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !st.RelinkMissingFile(it.ID, replacement) {
		t.Fatal("RelinkMissingFile 失败")
	}
	st.Close()

	// 重开库验证 rel_path 与 missing=0 已落盘
	st2 := NewLibraryStore()
	defer st2.Close()
	if err := st2.OpenHub(hubDir); err != nil {
		t.Fatal(err)
	}
	reloaded, ok := st2.ItemByUID(it.UID)
	if !ok {
		t.Fatal("重开库后条目丢失")
	}
	if reloaded.FileHealth.Missing {
		t.Fatalf("重开库后仍为缺失态: %+v", reloaded)
	}
	if reloaded.RelativePath != "found.txt" {
		t.Fatalf("重开库后新相对路径未落盘: got %q", reloaded.RelativePath)
	}
}
