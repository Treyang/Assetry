package core

import (
	"assetry/internal/core/model"
	"slices"
	"testing"
)

// TestPlatformTableAndInfo 校验平台识别表的内容与查表口径（含返回副本不可改写内部表）。
func TestPlatformTableAndInfo(t *testing.T) {
	want := []model.PlatformSpec{
		{ID: model.PlatformX, DisplayName: "X", ShortLabel: "X 帖子", Hosts: []string{"x.com", "twitter.com"}},
		{ID: model.PlatformDouyin, DisplayName: "抖音", ShortLabel: "抖音", Hosts: []string{"douyin.com", "iesdouyin.com"}},
		{ID: model.PlatformBilibili, DisplayName: "B站", ShortLabel: "B站", Hosts: []string{"bilibili.com", "b23.tv"}},
		{ID: model.PlatformYouTube, DisplayName: "YouTube", ShortLabel: "YouTube", Hosts: []string{"youtube.com", "youtu.be"}},
		{ID: model.PlatformZhihu, DisplayName: "知乎", ShortLabel: "知乎", Hosts: []string{"zhihu.com", "zhuanlan.zhihu.com"}},
	}
	got := model.AllPlatforms()
	if len(got) != len(want) {
		t.Fatalf("平台表数量不符: got %d want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].ID != want[i].ID || got[i].DisplayName != want[i].DisplayName || got[i].ShortLabel != want[i].ShortLabel {
			t.Fatalf("平台表第 %d 项不符: got %+v want %+v", i+1, got[i], want[i])
		}
		if !slices.Equal(got[i].Hosts, want[i].Hosts) {
			t.Fatalf("平台 %s 的主机表不符: got %v want %v", got[i].ID, got[i].Hosts, want[i].Hosts)
		}
	}

	if spec, ok := model.PlatformInfo(model.PlatformDouyin); !ok || spec.DisplayName != "抖音" || spec.ShortLabel != "抖音" {
		t.Fatalf("PlatformInfo(抖音) 不符: ok=%v spec=%+v", ok, spec)
	}
	if _, ok := model.PlatformInfo("unknown-platform"); ok {
		t.Fatalf("未知平台不应命中")
	}

	// 返回的是副本：调用方改写不会污染内部表
	mutated := model.AllPlatforms()
	mutated[0].DisplayName = "被改坏"
	mutated[0].Hosts[0] = "evil.example"
	if model.AllPlatforms()[0].DisplayName != "X" || model.AllPlatforms()[0].Hosts[0] != "x.com" {
		t.Fatalf("AllPlatforms 返回的必须是副本")
	}
}

// TestPlatformForURL 覆盖精确 host、.host 子域、相似域名与非法地址的识别口径。
func TestPlatformForURL(t *testing.T) {
	cases := []struct {
		url  string
		want string
	}{
		{"https://x.com/foo/status/1", model.PlatformX},
		{"https://www.x.com/foo", model.PlatformX},
		{"https://mobile.twitter.com/foo/status/1", model.PlatformX},
		{"https://www.douyin.com/video/123", model.PlatformDouyin},
		{"https://v.iesdouyin.com/share/video/1", model.PlatformDouyin},
		{"https://www.bilibili.com/video/BV1xx", model.PlatformBilibili},
		{"https://b23.tv/abc", model.PlatformBilibili},
		{"https://m.youtube.com/watch?v=1", model.PlatformYouTube},
		{"https://youtu.be/abc", model.PlatformYouTube},
		{"https://zhuanlan.zhihu.com/p/1", model.PlatformZhihu},
		{"https://www.zhihu.com/question/1", model.PlatformZhihu},
		{"  https://X.com/Foo  ", model.PlatformX},
		{"x.com/foo/status/1", model.PlatformX},
		{"https://x.com.evil.example/foo", ""},
		{"https://notx.com/foo", ""},
		{"https://example.com/?next=https://x.com/foo", ""},
		{"not a url", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := model.PlatformForURL(tc.url); got != tc.want {
			t.Fatalf("PlatformForURL(%q) = %q, want %q", tc.url, got, tc.want)
		}
	}
}

// TestPlatformForItemBoundaries 校验「素材库 / 收藏夹」归属边界：本机文件与普通网页剪藏永不进收藏夹。
func TestPlatformForItemBoundaries(t *testing.T) {
	cases := []struct {
		name string
		item model.AssetItem
		want string
	}{
		{"X 书签同步条目", model.AssetItem{ExternalSource: model.ExternalSourceXBookmark}, model.PlatformX},
		{"浏览器剪藏 x.com 链接", model.AssetItem{ExternalSource: model.ExternalSourceBrowserClip, Kind: model.AssetKindLink, SourceURL: "https://x.com/foo/status/1"}, model.PlatformX},
		{"浏览器剪藏 B 站链接", model.AssetItem{ExternalSource: model.ExternalSourceBrowserClip, Kind: model.AssetKindLink, SourceURL: "https://b23.tv/abc"}, model.PlatformBilibili},
		{"浏览器剪藏普通站点", model.AssetItem{ExternalSource: model.ExternalSourceBrowserClip, Kind: model.AssetKindLink, SourceURL: "https://go.dev/doc"}, ""},
		{"本机托管图片（来源 URL 命中平台也不归收藏夹）", model.AssetItem{Storage: "managed", Kind: model.AssetKindImage, SourceURL: "https://x.com/foo/status/2"}, ""},
		{"本机原地索引文件", model.AssetItem{Storage: "in_place", Kind: model.AssetKindPDF, SourceURL: "https://youtu.be/x"}, ""},
		{"手粘 B 站链接（不落文件）", model.AssetItem{Kind: model.AssetKindLink, SourceURL: "https://b23.tv/abc"}, model.PlatformBilibili},
		{"手粘普通网页链接", model.AssetItem{Kind: model.AssetKindLink, SourceURL: "https://example.com/a"}, ""},
		{"纯文字片段", model.AssetItem{Kind: model.AssetKindNote, Note: "一段灵感"}, ""},
	}
	for _, tc := range cases {
		if got := model.PlatformForItem(tc.item); got != tc.want {
			t.Fatalf("%s：PlatformForItem = %q, want %q", tc.name, got, tc.want)
		}
		if got := model.IsCollectionItem(tc.item); got != (tc.want != "") {
			t.Fatalf("%s：IsCollectionItem = %v, want %v", tc.name, got, tc.want != "")
		}
	}

	xGroup := model.ItemGroup{Key: "x:111", Cover: model.AssetItem{ID: "a-1", ExternalSource: model.ExternalSourceXBookmark}}
	xGroup.Members = []model.AssetItem{xGroup.Cover}
	if model.PlatformForGroup(xGroup) != model.PlatformX || !model.IsCollectionGroup(xGroup) {
		t.Fatalf("X 组卡应归收藏夹: platform=%q", model.PlatformForGroup(xGroup))
	}
	materialGroup := model.ItemGroup{Key: "a-2", Cover: model.AssetItem{ID: "a-2", Kind: model.AssetKindImage, Storage: "managed"}, Members: []model.AssetItem{{ID: "a-2", Kind: model.AssetKindImage, Storage: "managed"}}}
	if model.PlatformForGroup(materialGroup) != "" || model.IsCollectionGroup(materialGroup) {
		t.Fatalf("本机素材组卡应归素材库")
	}
}

// TestSidebarFilterMaterialsAndCollections 覆盖素材库 / 收藏夹 / 平台子项 / 类型与标签筛选的真实联动。
func TestSidebarFilterMaterialsAndCollections(t *testing.T) {
	store := newTestLibraryStore(t)

	// 素材库：本机图片 + 普通网页剪藏链接
	localImage := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if localImage == nil {
		t.Fatalf("本机图片入库失败: %s", banner(t, store))
	}
	localLink, err := store.IngestExternalClip(model.ExternalClipInput{
		Kind: "link", URL: "https://go.dev/doc", Title: "Go 官方文档", SourceURL: "https://go.dev/doc",
	})
	if err != nil {
		t.Fatalf("普通站点剪藏失败: %v", err)
	}

	// 收藏夹：x.com 图片帖 + b23.tv 链接帖 + 普通手粘 x.com 链接
	xImage, err := store.IngestExternalClip(model.ExternalClipInput{
		Kind: "image", URL: "https://pbs.twimg.com/media/1.png", SourceURL: "https://x.com/foo/status/1",
		FileName: "x-image.png", ImageBytes: s4PNGBytes(), Title: "X 图片帖",
	})
	if err != nil {
		t.Fatalf("X 图片帖入库失败: %v", err)
	}
	biliLink, err := store.IngestExternalClip(model.ExternalClipInput{
		Kind: "link", URL: "https://www.bilibili.com/video/BV1", Title: "B 站视频", SourceURL: "https://www.bilibili.com/video/BV1",
	})
	if err != nil {
		t.Fatalf("B 站链接入库失败: %v", err)
	}
	pastedX := store.IngestTextOrURL("https://x.com/foo/status/2", false)
	if pastedX == nil {
		t.Fatalf("手粘 x.com 链接入库失败: %s", banner(t, store))
	}
	store.AddTag(pastedX.ID, "筛选题")

	materials := store.FilterItems(model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterMaterials}})
	if got := idsOf(materials); !slices.Equal(got, []string{localLink.ID, localImage.ID}) {
		t.Fatalf("素材库筛选不符: got %v want [%s %s]", got, localLink.ID, localImage.ID)
	}

	collections := store.FilterItems(model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterCollections}})
	if got := idsOf(collections); !slices.Equal(got, []string{pastedX.ID, biliLink.ID, xImage.ID}) {
		t.Fatalf("收藏夹筛选不符: got %v want [%s %s %s]", got, pastedX.ID, biliLink.ID, xImage.ID)
	}

	xOnly := store.FilterItems(model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterCollections, Platform: model.PlatformX}})
	if got := idsOf(xOnly); !slices.Equal(got, []string{pastedX.ID, xImage.ID}) {
		t.Fatalf("X 平台子项筛选不符: got %v", got)
	}
	if got := store.FilterItems(model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterCollections, Platform: model.PlatformDouyin}}); len(got) != 0 {
		t.Fatalf("没有数据的平台子项应为空: %v", idsOf(got))
	}

	// 类型筛选只统计素材库：X 图片帖虽也是 image，但不会混进「图片」筛选
	images := store.FilterItems(model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterByKind, AssetKind: model.AssetKindImage}})
	if got := idsOf(images); !slices.Equal(got, []string{localImage.ID}) {
		t.Fatalf("类型筛选不应包含收藏夹: got %v", got)
	}

	// 标签筛选跨全库
	tagged := store.FilterItems(model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterByTag, Tag: "筛选题"}})
	if got := idsOf(tagged); !slices.Equal(got, []string{pastedX.ID}) {
		t.Fatalf("标签筛选不符: got %v", got)
	}

	// 未打标按当前归属聚合：除已打标的粘贴链接外全部未打标
	untagged := store.FilterItems(model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterUntagged}})
	if got := len(untagged); got != 4 {
		t.Fatalf("未打标数量不符: got %d want 4（%v）", got, idsOf(untagged))
	}

	// 平台计数：条目数与组卡数两种口径都覆盖
	counts := model.PlatformCounts(store.Items())
	if len(counts) != 2 || counts[0].Platform != model.PlatformX || counts[0].Count != 2 || counts[1].Platform != model.PlatformBilibili || counts[1].Count != 1 {
		t.Fatalf("平台条目计数不符: %+v", counts)
	}
	groupCounts := model.GroupPlatformCounts(model.GroupItems(store.Items()))
	if len(groupCounts) != 2 || groupCounts[0].Platform != model.PlatformX || groupCounts[0].Count != 2 || groupCounts[1].Count != 1 {
		t.Fatalf("平台组卡计数不符: %+v", groupCounts)
	}
}
