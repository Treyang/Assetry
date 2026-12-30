package appui

import (
	"context"
	"path/filepath"
	"testing"

	"assetry/internal/plugin"
)

// TestCollectionsIsolatedFromNotchAndPluginSearch 守卫灵动岛列表/无标签计数与插件资产检索不混入收藏夹内容。
func TestCollectionsIsolatedFromNotchAndPluginSearch(t *testing.T) {
	ctrl, _, backend := newPluginWiringController(t)
	ctx := context.Background()
	st := ctrl.store

	created, err := backend.CreateTextAsset(ctx, plugin.CreateTextAssetRequest{
		Target: "inbox", Name: "隔离测试资产.md", Content: "# 隔离关键词资产\n\n隔离关键词 正文", Kind: "text",
	})
	if err != nil {
		t.Fatalf("CreateTextAsset 失败: %v", err)
	}
	view := NewViewState()
	notchBefore := len(view.NotchFilteredGroups(st))
	untaggedBefore := view.UntaggedCount(st)
	pluginBefore, err := backend.SearchAssets(ctx, plugin.AssetSearchRequest{Limit: 100})
	if err != nil {
		t.Fatalf("插件检索失败: %v", err)
	}

	note, err := st.CreateCollectionNote("隔离关键词收藏笔记", "隔离关键词 收藏正文", "", nil)
	if err != nil {
		t.Fatalf("新建收藏笔记失败: %v", err)
	}
	note2, err := st.CreateCollectionNote("隔离关键词收藏笔记二", "隔离关键词 第二条收藏", "", nil)
	if err != nil {
		t.Fatalf("新建第二条收藏笔记失败: %v", err)
	}
	collectionUIDs := map[string]bool{note.UID: true, note2.UID: true}
	bound := 0
	for _, it := range st.Items() {
		if st.IsCollectionBoundItem(it) {
			bound++
			collectionUIDs[it.UID] = true
		}
	}
	if bound < 2 {
		t.Fatalf("测试前提：应至少写入 2 条收藏夹内容，实际 %d", bound)
	}

	view = NewViewState()
	groups := view.NotchFilteredGroups(st)
	if len(groups) != notchBefore {
		t.Fatalf("灵动岛列表不应包含收藏夹内容: before=%d after=%d", notchBefore, len(groups))
	}
	for _, g := range groups {
		if st.IsCollectionBoundItem(g.Cover) {
			t.Fatalf("灵动岛列表混入收藏夹内容: %s", g.Cover.Title)
		}
	}
	view.NotchSearchQuery = "隔离关键词"
	foundAsset := false
	for _, g := range view.NotchFilteredGroups(st) {
		if st.IsCollectionBoundItem(g.Cover) {
			t.Fatalf("灵动岛搜索混入收藏夹内容: %s", g.Cover.Title)
		}
		if g.Cover.UID == created.UID {
			foundAsset = true
		}
	}
	if !foundAsset {
		t.Fatal("测试前提：灵动岛搜索应命中资产库中的隔离关键词资产")
	}
	if got := view.UntaggedCount(st); got != untaggedBefore {
		t.Fatalf("灵动岛「无标签」计数不应包含收藏夹内容: before=%d after=%d", untaggedBefore, got)
	}

	res, err := backend.SearchAssets(ctx, plugin.AssetSearchRequest{Query: "隔离关键词", Limit: 100})
	if err != nil {
		t.Fatalf("插件检索失败: %v", err)
	}
	all, err := backend.SearchAssets(ctx, plugin.AssetSearchRequest{Limit: 100})
	if err != nil {
		t.Fatalf("插件检索失败: %v", err)
	}
	if all.Total != pluginBefore.Total {
		t.Fatalf("插件资产检索总数不应包含收藏夹内容: before=%d after=%d", pluginBefore.Total, all.Total)
	}
	hitAsset := false
	for _, s := range append(res.Items, all.Items...) {
		if collectionUIDs[s.UID] {
			t.Fatalf("插件资产检索混入收藏夹内容: %s", s.Title)
		}
		if s.UID == created.UID {
			hitAsset = true
		}
	}
	if !hitAsset {
		t.Fatal("测试前提：插件检索应命中资产库条目")
	}
}

func TestScreenshotsExcludedFromPluginAndNotchSearch(t *testing.T) {
	ctrl, _, backend := newPluginWiringController(t)
	st := ctrl.store
	m, ok := st.ScreenshotsMount()
	if !ok {
		t.Fatal("找不到截屏目录")
	}
	before := NewViewState().UntaggedCount(st)
	writeTestPNG(t, filepath.Join(m.RootPath, "独有截屏.png"), 6, 4)
	items, err := st.RegisterMountFiles(m.UID, []string{"独有截屏.png"}, nil)
	if err != nil || len(items) != 1 {
		t.Fatalf("登记失败 %v", err)
	}
	view := NewViewState()
	view.NotchSearchQuery = "独有截屏"
	if view.UntaggedCount(st) != before || len(view.NotchFilteredGroups(st)) != 0 {
		t.Error("挂线检索和无标签计数应排除截屏")
	}
	res, err := backend.SearchAssets(context.Background(), plugin.AssetSearchRequest{Query: "独有截屏", Limit: 10})
	if err != nil || res.Total != 0 {
		t.Errorf("插件搜索混入截屏 %v %v", res, err)
	}
}
