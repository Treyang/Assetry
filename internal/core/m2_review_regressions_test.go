package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"assetry/internal/core/ingest"
	"assetry/internal/core/model"
)

func m2TestPNGBytes() []byte {
	return []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x00, 0x00, 0x0d, 'I', 'H', 'D', 'R', 0, 0, 0, 1, 0, 0, 0, 1, 8, 2, 0, 0, 0, 0x90, 0x77, 0x53, 0xde}
}

func TestM2ReviewB1ExternalImageLandsInCollectionsMediaAndDeletesCleanly(t *testing.T) {
	hubDir := filepath.Join(t.TempDir(), "assetry-hub")
	store := NewLibraryStore()
	t.Cleanup(func() { store.Close() })
	if err := store.OpenHub(hubDir); err != nil {
		t.Fatalf("OpenHub 失败: %v", err)
	}

	coll, ok := store.CollectionsMount()
	if !ok {
		t.Fatal("应存在内置收藏夹媒体挂载")
	}

	ticket, err := store.BeginExternalImageTicket(context.Background())
	if err != nil {
		t.Fatalf("BeginExternalImageTicket 失败: %v", err)
	}
	if ticket.MountID != coll.ID || ticket.MountRoot != coll.RootPath || ticket.Space != model.ItemSpaceCollection {
		t.Fatalf("外部图片票据未绑定收藏夹媒体目录: mountID=%d root=%q space=%q", ticket.MountID, ticket.MountRoot, ticket.Space)
	}

	prep, err := ingest.PrepareExternalImage(context.Background(), ticket, model.ExternalClipInput{
		Kind:       "image",
		URL:        "https://pbs.twimg.com/media/test-hub.png",
		SourceURL:  "https://x.com/tester/status/99887766",
		Title:      "Hub 收藏图片",
		FileName:   "test-hub.png",
		ImageBytes: m2TestPNGBytes(),
	})
	if err != nil {
		t.Fatalf("PrepareExternalImage 失败: %v", err)
	}
	expectedPath := prep.TargetPath
	if !strings.HasPrefix(expectedPath, coll.RootPath+string(os.PathSeparator)) {
		t.Fatalf("外部图片未落入收藏夹/media/，实际落点: %s", expectedPath)
	}
	// 确认 Hub 根目录下绝未创建旧 files/ 目录
	if _, statErr := os.Stat(filepath.Join(hubDir, "files")); !os.IsNotExist(statErr) {
		t.Fatalf("Hub 模式下绝不应在根下创建旧 files/ 目录: err=%v", statErr)
	}

	saved, err := store.CommitExternalImage(context.Background(), prep)
	if err != nil {
		t.Fatalf("CommitExternalImage 失败: %v", err)
	}
	if saved.Space != model.ItemSpaceCollection || saved.MountID != coll.ID {
		t.Fatalf("落库后未记录 collection 空间与收藏挂载: space=%q mountID=%d", saved.Space, saved.MountID)
	}
	if store.ItemAbsPath(saved) != expectedPath {
		t.Fatalf("ItemAbsPath 应解析到收藏夹媒体文件: got=%q want=%q", store.ItemAbsPath(saved), expectedPath)
	}
	// 不应污染资产页或原始资料页
	if got := store.FilterItems(model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterAssets}}); len(got) != 0 {
		t.Fatalf("外部图片不应污染资产页: got=%d", len(got))
	}
	if got := store.FilterItems(model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterCollections}}); len(got) != 1 {
		t.Fatalf("收藏夹应包含该外部图片: got=%d", len(got))
	}

	// 可正常删除与撤回（非用户自定义挂载，直接走废纸篓）
	store.SetTrashService(newTempTrashService(t))
	if outcome := store.DeleteItem(saved.ID); outcome != DeletePerformed {
		t.Fatalf("内置收藏夹图片删除应直接成功，实际=%v", outcome)
	}
	if restored := store.UndoLastDelete(); restored == nil {
		t.Fatal("删除后应可撤回恢复")
	}
	if _, err := os.Stat(expectedPath); err != nil {
		t.Fatalf("撤回后收藏夹媒体文件应原位恢复: %v", err)
	}
}

func TestM2ReviewB2LegacyImportedFileRequiresDeleteConfirmation(t *testing.T) {
	tmp := t.TempDir()
	legacyDir := filepath.Join(tmp, "legacy-v3")
	if err := os.MkdirAll(legacyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	legacyStore := NewLibraryStore()
	if !legacyStore.SelectDirectory(legacyDir, false) {
		t.Fatalf("建旧库失败: %s", legacyStore.OnboardingErrorMessage)
	}
	srcFile := filepath.Join(tmp, "orig-managed.png")
	if err := os.WriteFile(srcFile, m2TestPNGBytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	ingested := legacyStore.IngestFiles([]string{srcFile}, false)
	if len(ingested) != 1 {
		t.Fatalf("旧库导入失败: len=%d", len(ingested))
	}
	origUID := ingested[0].UID
	legacyStore.Close()

	hubDir := filepath.Join(tmp, "hub")
	store := NewLibraryStore()
	t.Cleanup(func() { store.Close() })
	if err := store.OpenHub(hubDir); err != nil {
		t.Fatal(err)
	}
	store.SetTrashService(newTempTrashService(t))

	if _, err := store.ImportLegacyLibrary(legacyDir, "老资产库"); err != nil {
		t.Fatalf("ImportLegacyLibrary 失败: %v", err)
	}
	imported, ok := store.ItemByUID(origUID)
	if !ok {
		t.Fatal("未找到导入条目")
	}
	if imported.Storage != "in_place" {
		t.Fatalf("旧库原文件导入后应标记为 in_place: got=%q", imported.Storage)
	}

	// 删除必须弹二次确认，绝不静默移入废纸篓
	outcome := store.DeleteItem(imported.ID)
	if outcome != DeleteNeedsInPlaceConfirm {
		t.Fatalf("删除旧库原文件必须要求二次确认，实际=%v", outcome)
	}
	if store.PendingInPlaceDelete == nil || store.PendingInPlaceDelete.ItemID != imported.ID {
		t.Fatalf("PendingInPlaceDelete 未挂起: %+v", store.PendingInPlaceDelete)
	}
	if _, err := os.Stat(store.ItemAbsPath(imported)); err != nil {
		t.Fatalf("二次确认前旧库原文件绝不能被移动: %v", err)
	}
}

func TestM2ReviewB3MigrateHubRejectsWhileInFlightIngestActive(t *testing.T) {
	tmp := t.TempDir()
	hubDir := filepath.Join(tmp, "hub-orig")
	newDir := filepath.Join(tmp, "hub-new")
	store := NewLibraryStore()
	t.Cleanup(func() { store.Close() })
	if err := store.OpenHub(hubDir); err != nil {
		t.Fatal(err)
	}

	// 使用独立 gate 避免污染进程级共享 gate 的卡死计数，模拟慢盘不可中断阻塞 IO
	store.ingestGate = ingest.NewIngestGate(2, 4)
	unblock := make(chan struct{})
	started := make(chan struct{}, 1)
	done := make(chan struct{})
	t.Cleanup(func() {
		close(unblock)
		<-done
	})
	store.ingestHooks = &ingest.IngestIOHooks{
		Stall:        unblock,
		StallEntered: started,
	}

	// 构造 >1 MiB 数据以确保进入分块写盘 Stall 钩子
	bigPNG := append(m2TestPNGBytes(), make([]byte, 2*1024*1024)...)
	_, job, err := store.BeginImageBytesIngest(bigPNG, ".png", false)
	if err != nil {
		t.Fatalf("BeginImageBytesIngest 失败: %v", err)
	}
	go func() {
		defer close(done)
		_, _ = ingest.RunIngestJob(job)
	}()

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("等待后台写盘进入阻塞超时")
	}

	// 尝试迁移数据目录：必须拒绝且保持原目录完好可读
	migErr := store.MigrateHubDataDir(newDir)
	if migErr == nil {
		t.Fatal("存在未结束在途收容时 MigrateHubDataDir 必须拒绝迁移")
	}
	if store.HubDataDir() != hubDir || !store.IsDatabaseOpen() {
		t.Fatalf("拒绝迁移后应保持原数据目录和数据库连接完好: dir=%q open=%v", store.HubDataDir(), store.IsDatabaseOpen())
	}
}
