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
	// files/ 是「全部」唯一兜底目录，必须存在；收藏夹图片绝不能落进去
	inbox, ok := store.InboxMount()
	if !ok || filepath.Base(inbox.RootPath) != "files" {
		t.Fatalf("内置「全部」挂载应落在 files/ 兜底目录: ok=%v root=%q", ok, inbox.RootPath)
	}
	if entries, readErr := os.ReadDir(inbox.RootPath); readErr != nil || len(entries) != 0 {
		t.Fatalf("收藏夹图片不得写入「全部」目录: entries=%d err=%v", len(entries), readErr)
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

	// 覆盖公开同步入口：IngestExternalClip 与 SyncExternalXBookmarks 均必须落入 收藏夹/media/，绝不建 files/
	clipItem, err := store.IngestExternalClip(model.ExternalClipInput{
		Kind:       "image",
		URL:        "https://example.com/pic.png",
		SourceURL:  "https://example.com/post",
		Title:      "同步剪藏图",
		FileName:   "sync-clip.png",
		ImageBytes: m2TestPNGBytes(),
	})
	if err != nil {
		t.Fatalf("IngestExternalClip(image) 失败: %v", err)
	}
	if clipItem.Space != model.ItemSpaceCollection || clipItem.MountID != coll.ID || strings.HasPrefix(clipItem.RelativePath, "files/") {
		t.Fatalf("IngestExternalClip 落库空间/路径异常: space=%q mount=%d rel=%q", clipItem.Space, clipItem.MountID, clipItem.RelativePath)
	}
	if _, err := os.Stat(store.ItemAbsPath(clipItem)); err != nil {
		t.Fatalf("IngestExternalClip 真实落盘路径与数据库不一致: path=%q err=%v", store.ItemAbsPath(clipItem), err)
	}

	report, err := store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark,
		Items: []model.ExternalSyncItem{{
			ExternalID: "123456789#0",
			TweetID:    "123456789",
			Kind:       "image",
			Name:       "同步X书签图",
			URL:        "https://x.com/u/status/123456789",
			Image: &model.ExternalImageInput{
				URL:      "https://pbs.twimg.com/media/sync-x.png",
				FileName: "sync-x.png",
				Bytes:    m2TestPNGBytes(),
			},
		}},
	})
	if err != nil || report.Inserted != 1 {
		t.Fatalf("SyncExternalXBookmarks(image) 失败: report=%+v err=%v", report, err)
	}
	// files/ 是「全部」兜底目录，公开同步入口的收藏图片同样不得写进去
	if entries, readErr := os.ReadDir(inbox.RootPath); readErr != nil || len(entries) != 0 {
		t.Fatalf("公开同步入口不得把收藏图片写入「全部」目录: entries=%d err=%v", len(entries), readErr)
	}
	for _, it := range store.Items() {
		if it.ExternalID == "123456789#0" {
			if it.Space != model.ItemSpaceCollection || it.MountID != coll.ID || strings.HasPrefix(it.RelativePath, "files/") {
				t.Fatalf("SyncExternalXBookmarks 落库空间/路径异常: %+v", it)
			}
			if _, err := os.Stat(store.ItemAbsPath(it)); err != nil {
				t.Fatalf("SyncExternalXBookmarks 真实落盘路径与数据库不一致: path=%q err=%v", store.ItemAbsPath(it), err)
			}
		}
	}
}

func TestM2ReviewB2MountInPlaceFileRequiresDeleteConfirmation(t *testing.T) {
	tmp := t.TempDir()
	mountDir := filepath.Join(tmp, "external-folder")
	if err := os.MkdirAll(mountDir, 0o755); err != nil {
		t.Fatal(err)
	}
	srcFile := filepath.Join(mountDir, "orig-managed.png")
	if err := os.WriteFile(srcFile, m2TestPNGBytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	hubDir := filepath.Join(tmp, "hub")
	store := NewLibraryStore()
	t.Cleanup(func() { store.Close() })
	if err := store.OpenHub(hubDir); err != nil {
		t.Fatal(err)
	}
	store.SetTrashService(newTempTrashService(t))

	m, err := store.AddMount(mountDir, AddMountOptions{
		DisplayName: "外部资产目录",
		Capability:  model.MountCapabilityReadWrite,
	})
	if err != nil {
		t.Fatalf("AddMount 失败: %v", err)
	}
	if _, err := store.ReconcileMount(m.UID); err != nil {
		t.Fatalf("ReconcileMount 失败: %v", err)
	}
	items := store.Items()
	if len(items) != 1 {
		t.Fatalf("预期扫描入库 1 条，实际 %d", len(items))
	}
	imported := items[0]
	if imported.Storage != "in_place" {
		t.Fatalf("外部挂载扫描文件应标记为 in_place: got=%q", imported.Storage)
	}

	// 删除必须弹二次确认，绝不静默移入废纸篓
	outcome := store.DeleteItem(imported.ID)
	if outcome != DeleteNeedsInPlaceConfirm {
		t.Fatalf("删除外部原文件必须要求二次确认，实际=%v", outcome)
	}
	if store.PendingInPlaceDelete == nil || store.PendingInPlaceDelete.ItemID != imported.ID {
		t.Fatalf("PendingInPlaceDelete 未挂起: %+v", store.PendingInPlaceDelete)
	}
	if _, err := os.Stat(store.ItemAbsPath(imported)); err != nil {
		t.Fatalf("二次确认前原文件绝不能被移动: %v", err)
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

	// 尝试迁移数据目录：首次必须拒绝且保持原目录完好可读
	migErr := store.MigrateHubDataDir(newDir)
	if migErr == nil {
		t.Fatal("存在未结束在途收容时 MigrateHubDataDir 必须拒绝迁移")
	}
	if store.HubDataDir() != hubDir || !store.IsDatabaseOpen() {
		t.Fatalf("拒绝迁移后应保持原数据目录和数据库连接完好: dir=%q open=%v", store.HubDataDir(), store.IsDatabaseOpen())
	}

	// 保持阻塞不解除，立即发起第二次迁移重试：cleaning 仍非零，第二次也必须拒绝，绝不能绕过门禁
	migErr2 := store.MigrateHubDataDir(newDir)
	if migErr2 == nil {
		t.Fatal("首次拒绝后卡死任务仍在清理中，第二次 MigrateHubDataDir 同样必须拒绝迁移")
	}
	if store.HubDataDir() != hubDir || !store.IsDatabaseOpen() {
		t.Fatalf("二次拒绝迁移后应保持原数据目录和数据库连接完好: dir=%q open=%v", store.HubDataDir(), store.IsDatabaseOpen())
	}
}
