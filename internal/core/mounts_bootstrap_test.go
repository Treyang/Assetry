package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"assetry/internal/core/model"
)

// AddMount 后读修订必须前进（门面 bootstrap 缓存键即 ReadRevision），
// 且新挂载立即可见；系统内置挂载（收件箱/收藏夹媒体/截屏）拒绝重命名。
func TestAddMountAdvancesRevisionAndSystemRenameGuard(t *testing.T) {
	hubDir := filepath.Join(t.TempDir(), "hub")
	store := NewLibraryStore()
	if err := store.OpenHub(hubDir); err != nil {
		t.Fatalf("OpenHub 失败: %v", err)
	}
	defer store.Close()

	userDir := filepath.Join(t.TempDir(), "新工作区")
	if err := os.MkdirAll(userDir, 0o755); err != nil {
		t.Fatal(err)
	}
	revBefore := store.ReadRevision()
	mount, err := store.AddMount(userDir, AddMountOptions{DisplayName: "新工作区"})
	if err != nil {
		t.Fatalf("AddMount 失败: %v", err)
	}
	if got := store.ReadRevision(); got <= revBefore {
		t.Fatalf("AddMount 后 ReadRevision 必须前进: before=%d after=%d", revBefore, got)
	}
	found := false
	for _, m := range store.Mounts() {
		if m.UID == mount.UID {
			found = true
		}
	}
	if !found {
		t.Fatal("AddMount 后立即可在 Mounts() 中查到新挂载")
	}

	// 系统内置挂载不可重命名（收件箱 / 收藏夹媒体 / 截屏）。
	for name, lookup := range map[string]func() (model.Mount, bool){
		"收件箱":   store.InboxMount,
		"收藏夹媒体": store.CollectionsMount,
	} {
		m, ok := lookup()
		if !ok {
			t.Fatalf("应能找到%s挂载", name)
		}
		if err := store.RenameMount(m.UID, "改名"); err == nil {
			t.Fatalf("%s挂载必须拒绝重命名", name)
		}
	}
	if shots, ok := store.ScreenshotsMount(); ok {
		if err := store.RenameMount(shots.UID, "改名"); err == nil {
			t.Fatal("内置截屏挂载必须拒绝重命名")
		}
	} else {
		t.Fatal("OpenHub 后应有内置截屏挂载")
	}
	// 普通用户挂载可正常重命名。
	if err := store.RenameMount(mount.UID, "新工作区改名"); err != nil {
		t.Fatalf("普通挂载重命名应成功: %v", err)
	}
	if renamed, ok := store.MountByUID(mount.UID); !ok || !strings.Contains(renamed.DisplayName, "改名") {
		t.Fatalf("重命名应立即生效: %+v ok=%v", renamed, ok)
	}
}

// AI 队列内存字段原地更新必须推进 searchRevision（groupedCache 与内存字段一致）。
func TestAISummaryInMemorySyncAdvancesRevision(t *testing.T) {
	store := &LibraryStore{baseItems: []model.AssetItem{
		{ID: "item-1", AITitleStatus: "processing"},
	}}
	group := model.ItemGroup{Members: []model.AssetItem{{ID: "item-1"}}}

	revBefore := store.ReadRevision()
	store.syncTitleLockedInMemory(group)
	if !store.baseItems[0].TitleLocked {
		t.Fatal("syncTitleLockedInMemory 应置 TitleLocked")
	}
	if got := store.ReadRevision(); got <= revBefore {
		t.Fatalf("TitleLocked 同步后 ReadRevision 必须前进: before=%d after=%d", revBefore, got)
	}

	revBefore = store.ReadRevision()
	store.resetAIProcessingInMemory(AISummaryJob{ItemID: "item-1"}, "失败回滚")
	if store.baseItems[0].AITitleStatus != "" {
		t.Fatalf("processing 状态应被清空，实际 %q", store.baseItems[0].AITitleStatus)
	}
	if got := store.ReadRevision(); got <= revBefore {
		t.Fatalf("processing 回滚后 ReadRevision 必须前进: before=%d after=%d", revBefore, got)
	}
}

func TestMotionCandidateRequiresSameSource(t *testing.T) {
	photo := model.AssetItem{ID: "p", Kind: model.AssetKindImage, MountID: 1, MountUID: "a", RelativePath: "相册/海边.HEIC"}
	video := model.AssetItem{ID: "v", UID: "movie", Kind: model.AssetKindVideo, MountID: 1, MountUID: "a", RelativePath: "相册/海边.MOV", Ext: ".MOV"}
	candidate := func(p, v model.AssetItem) string {
		s := &LibraryStore{hubMode: true, baseItems: []model.AssetItem{p, v}}
		return s.MotionCandidate(p)
	}
	if got := candidate(photo, video); got != video.UID {
		t.Fatalf("同目录的同名 MOV 应进入配对校验，得到 %q", got)
	}
	for _, change := range []func(*model.AssetItem){
		func(it *model.AssetItem) { it.MountID++ },
		func(it *model.AssetItem) { it.MountUID = "b" },
		func(it *model.AssetItem) { it.RelativePath = "其他/" + it.RelativePath },
		func(it *model.AssetItem) { it.FileHealth.Missing = true },
		func(it *model.AssetItem) { it.Space = model.ItemSpaceCollection },
	} {
		p, v := photo, video
		change(&p)
		change(&v)
		if candidate(p, video) != "" || candidate(photo, v) != "" {
			t.Fatalf("错配照片或视频，照片 %v 视频 %v", p, v)
		}
	}
}
