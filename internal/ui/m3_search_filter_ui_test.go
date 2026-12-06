package appui

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"assetry/internal/core"
	"assetry/internal/core/model"
	"github.com/egoist/mygo/ui"
)

func TestM3AntiBloatSearchKindGroupsDynamicChipsAndCrossSpace(t *testing.T) {
	ctrl, hubDir := newTestHubController(t)
	if !ctrl.launchHubOnStart(hubDir) {
		t.Fatal("launchHubOnStart 失败")
	}

	// 准备一个含 7 种代码格式 + 文档 + 图片的资产文件夹（触发「超过 6 种格式折叠更多」）
	codeDir := filepath.Join(t.TempDir(), "mixed-assets")
	if err := os.MkdirAll(codeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"a.go":   "package main // 架构设计",
		"b.ts":   "export const x = 1 // 架构设计",
		"c.py":   "# 架构设计 python",
		"d.rs":   "// rust",
		"e.js":   "// js",
		"f.java": "class F {}",
		"g.cpp":  "int main() { return 0; }",
		"h.md":   "# 架构设计文档",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(codeDir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m, err := ctrl.store.AddMount(codeDir, core.AddMountOptions{
		DisplayName: "工程库",
		DefaultTier: model.MountDefaultTierAsset,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.store.ReconcileMount(m.UID); err != nil {
		t.Fatal(err)
	}

	// 给条目打 6 个以上标签验证侧栏常用标签默认折叠
	items := ctrl.store.Items()
	var goItem model.AssetItem
	for i, it := range items {
		ctrl.store.AddTag(it.ID, fmt.Sprintf("标签%d", i+1))
		if it.Ext == ".go" {
			goItem = it
			ctrl.store.AddTag(it.ID, "核心")
		}
		if it.Ext == ".ts" {
			ctrl.store.AddTag(it.ID, "核心")
		}
	}
	// 再往收藏夹放一条含「架构设计」关键词的笔记，用于验证作用域跟随与 ⌘⇧F 跨空间检索
	if note := ctrl.store.IngestTextOrURL("收藏夹里的架构设计灵感", false); note == nil {
		t.Fatal("收藏夹快记失败")
	}

	ctrl.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterAssets}
	tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
	tester.Frame()

	// 1. 侧栏移除了 12 项细碎「类型」，常用标签超 5 个默认折叠并显示「展开」
	if _, ok := tester.Find("展开"); !ok {
		t.Fatal("侧栏常用标签超过 5 个时应默认折叠并显示「展开」按钮")
	}
	if _, ok := tester.Find("压缩包"); ok {
		t.Fatal("Hub 模式侧栏不应再显示旧版 12 项细碎「类型」列表")
	}

	// 2. 点击搜索框最左侧 6 大类下拉并选中「代码」，验证菜单对齐在触发器正下方且超过 6 格式折叠「更多」
	trigRect, ok := tester.Find("类型")
	if !ok {
		t.Fatal("未找到 6 大类下拉触发器「类型」")
	}
	if err := tester.Click("类型"); err != nil {
		t.Fatalf("点击 6 大类下拉触发器失败: %v", err)
	}
	tester.Frame()
	codeOptRect, ok := tester.Find("代码")
	if !ok {
		t.Fatal("展开 6 大类下拉后未找到「代码」选项")
	}
	dx := codeOptRect.X - trigRect.X
	if dx < -40 || dx > 60 || codeOptRect.Y <= trigRect.Y {
		t.Fatalf("6 大类下拉菜单应锚定在「类型」按钮正下方，避免偏到检查器上方: trig=%+v opt=%+v", trigRect, codeOptRect)
	}
	if err := tester.Click("代码"); err != nil {
		t.Fatalf("选择「代码」大类失败: %v", err)
	}
	tester.Frame()

	if ctrl.view.SearchKindGroup != model.KindGroupCode {
		t.Fatalf("期望 SearchKindGroup=code, got=%q", ctrl.view.SearchKindGroup)
	}
	exts := ctrl.view.AvailableExtsForScope(ctrl.store)
	if len(exts) != 7 {
		t.Fatalf("代码大类下应聚合出 7 种真实格式: got=%d (%+v)", len(exts), exts)
	}
	if _, ok := tester.Find("更多 (+1)"); !ok {
		t.Fatal("超过 6 种格式时动态二级筛选条应显示「更多 (+1)」折叠按钮")
	}
	if err := tester.Click("更多 (+1)"); err != nil {
		t.Fatalf("点击展开更多格式失败: %v", err)
	}
	tester.Frame()
	if !ctrl.view.SearchShowMoreExts {
		t.Fatal("点击「更多」后应展开全部格式")
	}

	// 3. 真实点击格式 chip 与高频标签 chip，验证与关键词实时 AND 组合过滤
	ctrl.view.SearchQuery = "架构设计"
	tester.Frame()
	if err := tester.Click("#核心"); err != nil {
		t.Fatalf("点击高频标签 chip #核心 失败: %v", err)
	}
	tester.Frame()
	if got := len(ctrl.view.FilteredItems(ctrl.store)); got != 2 {
		t.Fatalf("「架构设计」+ 代码大类 + #核心 应命中 .go 与 .ts 共 2 条，got=%d", got)
	}
	if err := tester.Click("GO"); err != nil {
		t.Fatalf("点击格式 chip GO 失败: %v", err)
	}
	tester.Frame()
	hits := ctrl.view.FilteredItems(ctrl.store)
	if len(hits) != 1 || hits[0].ID != goItem.ID {
		t.Fatalf("再点击 GO 格式 chip 应精确命中 a.go，got=%+v", hits)
	}

	// B1 回归：从文件夹 A（已选 .go 与 #核心）切换到只有 .md 的文件夹 B，旧二级筛选自动重置，绝不把 B 过滤成空
	dirB := filepath.Join(t.TempDir(), "only-md")
	_ = os.MkdirAll(dirB, 0o755)
	_ = os.WriteFile(filepath.Join(dirB, "readme.md"), []byte("# 独立文档"), 0o644)
	mountB, err := ctrl.store.AddMount(dirB, core.AddMountOptions{DisplayName: "文档目录B", DefaultTier: model.MountDefaultTierAsset})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.store.ReconcileMount(mountB.UID); err != nil {
		t.Fatal(err)
	}
	ctrl.view.SearchQuery = ""
	ctrl.view.SetSearchKindGroup(model.KindGroupAll)
	ctrl.view.ToggleSearchExt(".go")
	ctrl.view.ToggleSearchTag("核心")
	ctrl.view.SetSidebarFilter(model.SidebarFilter{Kind: model.FilterByMount, MountUID: mountB.UID})
	if len(ctrl.view.SearchExts) != 0 || len(ctrl.view.SearchTags) != 0 {
		t.Fatalf("切换作用域后旧格式与标签条件应自动清空: exts=%v tags=%v", ctrl.view.SearchExts, ctrl.view.SearchTags)
	}
	if got := len(ctrl.view.FilteredItems(ctrl.store)); got != 1 {
		t.Fatalf("切换到文档目录 B 后不应被旧条件过滤成空: got=%d", got)
	}

	// 4. 015 M1：搜索默认全库（含收藏夹），支持 SearchScopePinned 仅限当前，以及 A2 回归（从收藏夹搜出混合结果走瀑布流而非帖子流）
	ctrl.view.ClearSearchFilters()
	ctrl.view.SetSidebarFilter(model.SidebarFilter{Kind: model.FilterAssets})
	ctrl.view.SearchQuery = "架构设计"
	allSpaceHits := ctrl.view.FilteredItems(ctrl.store)
	foundColl := false
	for _, it := range allSpaceHits {
		if it.Space == model.ItemSpaceCollection {
			foundColl = true
			break
		}
	}
	if !foundColl {
		t.Fatalf("015 默认全库检索应同时搜出收藏夹条目: got=%d", len(allSpaceHits))
	}
	// 锁定「仅限当前」后，严格限定在 FilterAssets 内不混入收藏夹
	ctrl.view.SearchScopePinned = true
	scopedHits := ctrl.view.FilteredItems(ctrl.store)
	for _, it := range scopedHits {
		if it.Space == model.ItemSpaceCollection {
			t.Fatal("锁定「仅限当前」后不应混入收藏夹条目")
		}
	}
	if len(allSpaceHits) <= len(scopedHits) {
		t.Fatalf("全库检索结果应多于锁定局部范围结果: scoped=%d all=%d", len(scopedHits), len(allSpaceHits))
	}
	// A2 回归：在收藏夹内输入关键词走默认全库检索命中混合结果时，应切瀑布流而非强行帖子流
	ctrl.view.SetSidebarFilter(model.SidebarFilter{Kind: model.FilterCollections})
	ctrl.view.SearchQuery = "架构设计"
	if ctrl.view.ShouldRenderFeed(ctrl.store) {
		t.Fatal("从收藏夹走默认全库检索命中混合结果（含普通资产）时不应强制使用收藏夹帖子流")
	}
}
