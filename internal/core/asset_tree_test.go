package core

import (
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"os"
	"path/filepath"
	"testing"
)

func TestAssetTreeLifecycleAndAutoTierBlocked(t *testing.T) {
	base := t.TempDir()
	store := NewLibraryStore()
	if err := store.OpenHub(filepath.Join(base, "hub")); err != nil {
		t.Fatalf("OpenHub 失败: %v", err)
	}
	defer store.Close()
	mountDir := filepath.Join(base, "科研")
	if err := os.MkdirAll(mountDir, 0o755); err != nil {
		t.Fatal(err)
	}
	docPath := filepath.Join(mountDir, "checklist.md")
	if err := os.WriteFile(docPath, []byte("V1 核对单位"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := store.AddMount(mountDir, AddMountOptions{
		DisplayName: "科研",
		DefaultTier: model.MountDefaultTierAsset,
		Capability:  model.MountCapabilityReadWrite,
	})
	if err != nil {
		t.Fatalf("挂载目录失败: %v", err)
	}
	// 1. 即使挂载设为 DefaultTierAsset，扫描与新建也绝不自动赋予资产身份。
	if _, err := store.ReconcileMount(m.UID); err != nil {
		t.Fatalf("扫描失败: %v", err)
	}
	items := store.FilterItems(model.ItemQuery{})
	if len(items) == 0 {
		t.Fatalf("扫描后应索引到文件")
	}
	item := items[0]
	if item.AssetTier == model.AssetTierAsset {
		t.Fatalf("025 规格：扫描文件不得自动标为 asset，实际 %q", item.AssetTier)
	}
	if err := store.UpdateMountDefaultTier(m.UID, model.MountDefaultTierAsset); err != nil {
		t.Fatal(err)
	}
	reloaded, _ := store.ItemByUID(item.UID)
	if reloaded.AssetTier == model.AssetTierAsset {
		t.Fatalf("修改挂载默认归属不得把既有条目自动升格为 asset")
	}
	// 无精选内容时，资产树为空。
	tree, err := store.GetAssetTree()
	if err != nil {
		t.Fatal(err)
	}
	if len(tree.Nodes) != 0 {
		t.Fatalf("无精选资产时树应为空，实际 %d", len(tree.Nodes))
	}
	// 2. 创建逻辑分支并精选上树（写 V1 不可变快照到 .assetry/snapshots/）。
	br1, err := store.CreateTreeBranch("", "组会汇报")
	if err != nil {
		t.Fatalf("创建分支失败: %v", err)
	}
	br2, err := store.CreateTreeBranch("", "开发经验")
	if err != nil {
		t.Fatalf("创建分支失败: %v", err)
	}
	v1, err := store.CurateAsset(item.UID, br1.ID, "每次组会前检查", "初版清单")
	if err != nil {
		t.Fatalf("精选上树失败: %v", err)
	}
	if v1.VersionNum != 1 || !libfs.IsValidSnapshotSHA(v1.SnapshotSHA) {
		t.Fatalf("V1 快照异常: %#v", v1)
	}
	snapPath, ok := libfs.SnapshotFilePath(*store.CurrentLocation, v1.SnapshotSHA)
	if !ok {
		t.Fatalf("快照路径生成失败")
	}
	if _, err := os.Stat(snapPath); err != nil {
		t.Fatalf("快照文件应落在 .assetry/snapshots/: %v", err)
	}
	// 3. 提交 V2、固定 V2、再提交 V3/V4：PinnedVersion 始终保持 2！
	v2, err := store.CommitAssetVersion(item.UID, "V2 补充对照组", "增加对照组")
	if err != nil || v2.VersionNum != 2 {
		t.Fatalf("提交 V2 失败: v=%#v err=%v", v2, err)
	}
	if err := store.SetAssetPinnedVersion(item.UID, 2); err != nil {
		t.Fatalf("固定 V2 失败: %v", err)
	}
	if _, err := store.CommitAssetVersion(item.UID, "V3 投影字号", "可读性"); err != nil {
		t.Fatal(err)
	}
	v4, err := store.CommitAssetVersion(item.UID, "V4 完整检查表", "收尾")
	if err != nil || v4.VersionNum != 4 {
		t.Fatalf("提交 V4 失败: v=%#v err=%v", v4, err)
	}
	versions, pinned, err := store.GetAssetVersions(item.UID)
	if err != nil || len(versions) != 4 || pinned != 2 {
		t.Fatalf("版本或固定状态不符: len=%d pinned=%d err=%v", len(versions), pinned, err)
	}
	_, txtV1, err := store.ReadAssetVersionText(item.UID, 1)
	if err != nil || txtV1 != "V1 核对单位" {
		t.Fatalf("V1 不可变快照被破坏: %q err=%v", txtV1, err)
	}
	_, txtDefault, err := store.ReadAssetVersionText(item.UID, 0)
	if err != nil || txtDefault != "V2 补充对照组" {
		t.Fatalf("默认读取应返回固定版 V2: %q err=%v", txtDefault, err)
	}
	// 4. 逻辑移动不改变磁盘路径，禁止形成循环分支。
	if err := store.MoveTreeNode(item.UID, br2.ID, ""); err != nil {
		t.Fatalf("移动资产节点失败: %v", err)
	}
	if err := store.MoveTreeNode(br1.ID, br1.ID, ""); err == nil {
		t.Fatalf("应拒绝把分支移动到自身下")
	}
	if _, err := os.Stat(docPath); err != nil {
		t.Fatalf("逻辑移动不得移动或删除原文件: %v", err)
	}
	// 5. 取消精选保留原文件和全部版本历史，恢复上树沿用历史。
	if err := store.RetireTreeAsset(item.UID); err != nil {
		t.Fatalf("取消精选失败: %v", err)
	}
	afterRetire, _ := store.GetAssetTree()
	for _, n := range afterRetire.Nodes {
		if n.ItemUID == item.UID {
			t.Fatalf("取消精选后资产不应再出现在树中")
		}
	}
	if _, err := os.Stat(docPath); err != nil {
		t.Fatalf("取消精选不得删除原文件: %v", err)
	}
	restored, err := store.CurateAsset(item.UID, br1.ID, "", "")
	if err != nil || restored.VersionNum != 4 {
		t.Fatalf("恢复上树应保留原有 V1-V4 历史，实际 v=%#v err=%v", restored, err)
	}
	// 6. 收藏帖禁止直接精选上树。
	col, err := store.CreateCollectionNote("收藏测试", "正文", "", nil)
	if err != nil {
		t.Fatalf("创建收藏失败: %v", err)
	}
	if _, err := store.CurateAsset(col.UID, "", "", ""); err == nil {
		t.Fatalf("收藏帖必须先转存副本，禁止直接精选上树")
	}
}
