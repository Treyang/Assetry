package facade

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"assetry/internal/core/model"
)

// seedScreenshot 在指定时间点写入一张截屏并完成真实扫描，返回条目。
func seedScreenshot(t *testing.T, f *fixture, at time.Time, name string) model.AssetItem {
	t.Helper()
	shots, ok := f.store.ScreenshotsMount()
	if !ok {
		t.Fatal("缺少内置截屏挂载")
	}
	f.store.SetClock(func() time.Time { return at })
	abs := filepath.Join(shots.RootPath, name)
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, samplePNG, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ReconcileMount(shots.UID); err != nil {
		t.Fatalf("扫描截屏失败: %v", err)
	}
	f.store.SetClock(nil)
	for _, item := range f.store.Items() {
		if item.MountUID == shots.UID && item.RelativePath == name {
			return item
		}
	}
	t.Fatalf("扫描后找不到截屏 %s", name)
	return model.AssetItem{}
}

func screenshotMountUID(t *testing.T, f *fixture) string {
	t.Helper()
	shots, ok := f.store.ScreenshotsMount()
	if !ok {
		t.Fatal("缺少内置截屏挂载")
	}
	return shots.UID
}

// TestMountDTOHidesInboxAndScreenshotsFromFolderList 验证 MountDTO 标记隐藏内置目录，
// 用户挂载仍然可见可管理。
func TestMountDTOHidesInboxAndScreenshotsFromFolderList(t *testing.T) {
	f := newFixture(t)
	resp, err := f.svc.GetBootstrap(context.Background())
	if err != nil {
		t.Fatalf("GetBootstrap 失败: %v", err)
	}
	kinds := make(map[string]MountDTO, len(resp.Mounts))
	for _, m := range resp.Mounts {
		kinds[m.Kind] = m
	}
	for _, kind := range []string{string(model.MountKindSystemInbox), string(model.MountKindSystemScreenshots)} {
		m, ok := kinds[kind]
		if !ok {
			t.Fatalf("缺少内置挂载 %s", kind)
		}
		if !m.Hidden {
			t.Fatalf("内置目录 %s 必须标记 hidden 才能从「文件夹」列表移出: %+v", kind, m)
		}
	}
	if inbox := kinds[string(model.MountKindSystemInbox)]; inbox.Name != "全部" || filepath.Base(inbox.RootPath) != "files" {
		t.Fatalf("「全部」显示名与兜底目录应归一化: %+v", inbox)
	}
	for _, uid := range []string{f.shelfUID, f.secondUID} {
		for _, m := range resp.Mounts {
			if m.UID == uid && m.Hidden {
				t.Fatalf("用户挂载不得被标记 hidden: %+v", m)
			}
		}
	}
}

// TestSearchCreatedAfterScreenshotRangeAndIsolation 验证截屏时间范围筛选与截屏隔离：
// createdAfter 只影响截屏范围，「全部」永远不含截屏条目。
func TestSearchCreatedAfterScreenshotRangeAndIsolation(t *testing.T) {
	f := newFixture(t)
	now := time.Now()
	seedScreenshot(t, f, now.AddDate(0, -4, 0), "old.png")
	seedScreenshot(t, f, now, "new.png")
	shotsUID := screenshotMountUID(t, f)

	all, err := f.svc.Search(context.Background(), SearchRequest{Scope: "all", Limit: 50})
	if err != nil {
		t.Fatalf("Search(all) 失败: %v", err)
	}
	for _, g := range all.Groups {
		if g.Cover.MountUID == shotsUID {
			t.Fatalf("截屏绝不能混入「全部」: %+v", g.Cover)
		}
	}
	everyShot, err := f.svc.Search(context.Background(), SearchRequest{Scope: "mount", MountUID: shotsUID, Limit: 50})
	if err != nil {
		t.Fatalf("Search(截屏) 失败: %v", err)
	}
	if everyShot.Total != 2 {
		t.Fatalf("「全部截屏」应命中 2 张，实际 %d", everyShot.Total)
	}
	recent, err := f.svc.Search(context.Background(), SearchRequest{Scope: "mount", MountUID: shotsUID, Limit: 50, CreatedAfter: now.AddDate(0, -1, 0).UnixMilli()})
	if err != nil {
		t.Fatalf("Search(今天/本周) 失败: %v", err)
	}
	if recent.Total != 1 {
		t.Fatalf("createdAfter 过滤后应只剩 1 张，实际 %d", recent.Total)
	}
	both, err := f.svc.Search(context.Background(), SearchRequest{Scope: "mount", MountUID: shotsUID, Limit: 50, CreatedAfter: now.AddDate(0, -6, 0).UnixMilli()})
	if err != nil {
		t.Fatalf("Search(更宽范围) 失败: %v", err)
	}
	if both.Total != 2 {
		t.Fatalf("6 个月前起算应包含 2 张，实际 %d", both.Total)
	}
	future, err := f.svc.Search(context.Background(), SearchRequest{Scope: "mount", MountUID: shotsUID, Limit: 50, CreatedAfter: now.Add(time.Hour).UnixMilli()})
	if err != nil {
		t.Fatalf("Search(未来下界) 失败: %v", err)
	}
	if future.Total != 0 {
		t.Fatalf("未来下界不应命中任何截屏，实际 %d", future.Total)
	}
}

// TestScreenshotCleanupAndMoveRPC 验证过期清理与移入「全部」的 RPC 行为与状态通知。
func TestScreenshotCleanupAndMoveRPC(t *testing.T) {
	f := newFixture(t)
	f.store.SetTrashService(&tempTrashService{root: filepath.Join(f.hubDir, "trash")})
	now := time.Now()
	expired := seedScreenshot(t, f, now.AddDate(0, -4, 0), "expired.png")
	keep := seedScreenshot(t, f, now, "keep.png")
	shotsUID := screenshotMountUID(t, f)

	preview, err := f.svc.PreviewExpiredScreenshots(context.Background(), ScreenshotCleanupPreviewRequest{MonthsAgo: 3})
	if err != nil {
		t.Fatalf("预览过期截屏失败: %v", err)
	}
	if preview.Count != 1 || !preview.CanCleanup || len(preview.Items) != 1 || preview.Items[0].ID != expired.ID {
		t.Fatalf("预览结果不符: %+v", preview)
	}
	result, err := f.svc.CleanupExpiredScreenshots(context.Background(), ScreenshotCleanupPreviewRequest{MonthsAgo: 3})
	if err != nil {
		t.Fatalf("清理过期截屏失败: %v", err)
	}
	if result.Deleted != 1 || !result.CanUndo || result.Message == "" {
		t.Fatalf("清理结果不符: %+v", result)
	}
	if len(f.reasons) == 0 || f.reasons[len(f.reasons)-1] != "screenshot:cleanup" {
		t.Fatalf("清理后必须通知前端刷新: %+v", f.reasons)
	}

	moved, err := f.svc.MoveScreenshotsToLibrary(context.Background(), MoveScreenshotsRequest{ItemIDs: []string{keep.ID}})
	if err != nil || moved.Moved != 1 || moved.Message == "" {
		t.Fatalf("移入「全部」失败: result=%+v err=%v", moved, err)
	}
	if resp, _ := f.svc.Search(context.Background(), SearchRequest{Scope: "mount", MountUID: shotsUID, Limit: 50}); resp.Total != 0 {
		t.Fatalf("移入后截屏范围应为空，实际 %d", resp.Total)
	}
	found := false
	if resp, _ := f.svc.Search(context.Background(), SearchRequest{Scope: "all", Limit: 200}); resp.Total > 0 {
		for _, g := range resp.Groups {
			if g.Cover.ID == keep.ID {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("移入「全部」的截屏应出现在「全部」列表中")
	}
	if _, err := f.svc.MoveScreenshotsToLibrary(context.Background(), MoveScreenshotsRequest{}); err == nil {
		t.Fatal("空 itemIds 必须被拒绝")
	}
}
