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

	// 2. 点击搜索框最左侧 6 大类下拉并选中「代码」，验证二级筛选条浮现且超过 6 格式折叠「更多」
	if err := tester.Click("全部类型"); err != nil {
		t.Fatalf("点击 6 大类下拉触发器失败: %v", err)
	}
	tester.Frame()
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

	// 3. 格式 chip + 高频标签 chip + 关键词 AND 实时组合过滤
	ctrl.view.SearchQuery = "架构设计"
	ctrl.view.ToggleSearchTag("核心")
	if got := len(ctrl.view.FilteredItems(ctrl.store)); got != 2 {
		t.Fatalf("「架构设计」+ 代码大类 + #核心 应命中 .go 与 .ts 共 2 条，got=%d", got)
	}
	ctrl.view.ToggleSearchExt(".go")
	hits := ctrl.view.FilteredItems(ctrl.store)
	if len(hits) != 1 || hits[0].ID != goItem.ID {
		t.Fatalf("再叠加 .go 格式应精确命中 a.go，got=%+v", hits)
	}

	// 4. 作用域跟随 vs ⌘⇧F 跨空间检索
	ctrl.view.ClearSearchFilters()
	ctrl.view.SearchQuery = "架构设计"
	scopedHits := ctrl.view.FilteredItems(ctrl.store)
	for _, it := range scopedHits {
		if it.Space == model.ItemSpaceCollection {
			t.Fatal("默认在「资产」作用域搜索时不应混入收藏夹条目")
		}
	}
	ctrl.view.ToggleCrossSpaceSearch()
	allSpaceHits := ctrl.view.FilteredItems(ctrl.store)
	foundColl := false
	for _, it := range allSpaceHits {
		if it.Space == model.ItemSpaceCollection {
			foundColl = true
			break
		}
	}
	if !foundColl || len(allSpaceHits) <= len(scopedHits) {
		t.Fatalf("开启跨空间检索后应同时搜出收藏夹条目: scoped=%d all=%d", len(scopedHits), len(allSpaceHits))
	}
}
