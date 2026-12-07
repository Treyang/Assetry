package appui

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// buildTestPNGWithTextChunk 构造最小合法 PNG 字节，附带 tEXt 元数据块（如 A1111 parameters）。
func buildTestPNGWithTextChunk(t *testing.T, key, value string) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	writeChunk := func(typ string, data []byte) {
		var lenBuf [4]byte
		binary.BigEndian.PutUint32(lenBuf[:], uint32(len(data)))
		buf.Write(lenBuf[:])
		buf.WriteString(typ)
		buf.Write(data)
		crc := crc32.NewIEEE()
		crc.Write([]byte(typ))
		crc.Write(data)
		var crcBuf [4]byte
		binary.BigEndian.PutUint32(crcBuf[:], crc.Sum32())
		buf.Write(crcBuf[:])
	}
	// IHDR 1x1 RGB
	ihdr := []byte{0, 0, 0, 1, 0, 0, 0, 1, 8, 2, 0, 0, 0}
	writeChunk("IHDR", ihdr)
	if key != "" {
		textData := append([]byte(key), 0)
		textData = append(textData, []byte(value)...)
		writeChunk("tEXt", textData)
	}
	writeChunk("IEND", nil)
	return buf.Bytes()
}

// TestM1DefaultHomeAssetsAndAllToggle 验证 Hub 启动默认直进「资产」页，且可通过顶栏「仅看精选」或侧栏「全部」一键互切。
func TestM1DefaultHomeAllAndAssetsOnlyToggle(t *testing.T) {
	ctrl, hubDir := newTestHubController(t)
	if !ctrl.launchHubOnStart(hubDir) {
		t.Fatal("launchHubOnStart 失败")
	}
	if ctrl.view.SidebarFilter.Kind != model.FilterAssets {
		t.Fatalf("Hub 默认主页应为 FilterAssets（资产页），got=%+v", ctrl.view.SidebarFilter)
	}
	if got := ctrl.view.DefaultHomeFilter(ctrl.store); got.Kind != model.FilterAssets {
		t.Fatalf("DefaultHomeFilter(hub) 应返回 FilterAssets，got=%+v", got)
	}

	// 放入 1 条精选资产 + 1 条原始资料 + 1 条收藏夹笔记，默认主页「资产」应仅展示 1 条精选资产
	srcDir := filepath.Join(t.TempDir(), "raw-dir")
	astDir := filepath.Join(t.TempDir(), "ast-dir")
	_ = os.MkdirAll(srcDir, 0o755)
	_ = os.MkdirAll(astDir, 0o755)
	_ = os.WriteFile(filepath.Join(srcDir, "raw.md"), []byte("原始资料内容"), 0o644)
	_ = os.WriteFile(filepath.Join(astDir, "star.md"), []byte("精选资产内容"), 0o644)

	mSrc, err := ctrl.store.AddMount(srcDir, core.AddMountOptions{DisplayName: "资料库", DefaultTier: model.MountDefaultTierSource})
	if err != nil {
		t.Fatal(err)
	}
	mAst, err := ctrl.store.AddMount(astDir, core.AddMountOptions{DisplayName: "精选库", DefaultTier: model.MountDefaultTierAsset})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = ctrl.store.ReconcileMount(mSrc.UID)
	_, _ = ctrl.store.ReconcileMount(mAst.UID)
	if note := ctrl.store.IngestTextOrURL("收藏夹里的灵感摘录", false); note == nil {
		t.Fatal("写入收藏夹笔记失败")
	}

	// 默认「资产」主页仅展示 1 条正式资产
	if got := len(ctrl.view.FilteredGroups(ctrl.store)); got != 1 {
		t.Fatalf("默认「资产」主页应仅展示 1 条精选资产，got=%d", got)
	}

	tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
	tester.Frame()
	if _, ok := tester.Find("原始资料"); ok {
		t.Fatal("015 侧栏空间入口不应再显示旧「原始资料」行")
	}
	if _, ok := tester.Find("资产"); !ok {
		t.Fatal("侧栏应显示默认主页「资产」入口")
	}
	if _, ok := tester.Find("仅看精选"); !ok {
		t.Fatal("顶栏在「资产/全部」视图应显示「仅看精选」轻筛开关")
	}

	// 在资产主页点击顶栏「仅看精选」切到 FilterAll（展示全部 3 项：资产 + 原始资料 + 收藏夹）
	if err := tester.Click("仅看精选"); err != nil {
		t.Fatalf("点击「仅看精选」切全部失败: %v", err)
	}
	tester.Frame()
	if ctrl.view.SidebarFilter.Kind != model.FilterAll {
		t.Fatalf("取消「仅看精选」后应切到 FilterAll，got=%+v", ctrl.view.SidebarFilter)
	}
	if got := len(ctrl.view.FilteredGroups(ctrl.store)); got != 3 {
		t.Fatalf("切到「全部」视图后应展示全部 3 项，got=%d", got)
	}

	// 再次点击「仅看精选」切回 FilterAssets
	if err := tester.Click("仅看精选"); err != nil {
		t.Fatalf("再次点击「仅看精选」失败: %v", err)
	}
	tester.Frame()
	if ctrl.view.SidebarFilter.Kind != model.FilterAssets {
		t.Fatalf("再次点击「仅看精选」应切回 FilterAssets，got=%+v", ctrl.view.SidebarFilter)
	}
	if got := len(ctrl.view.FilteredGroups(ctrl.store)); got != 1 {
		t.Fatalf("切回「资产」主页后应仅展示 1 条精选资产，got=%d", got)
	}
}

// TestM1DefaultFullLibrarySearchScopeCapsuleAndCrossDirTags 验证默认全库搜索、搜索框范围胶囊与跨目录标签筛选。
func TestM1DefaultFullLibrarySearchScopeCapsuleAndCrossDirTags(t *testing.T) {
	ctrl, hubDir := newTestHubController(t)
	if !ctrl.launchHubOnStart(hubDir) {
		t.Fatal("launchHubOnStart 失败")
	}

	dirA := filepath.Join(t.TempDir(), "folder-a")
	dirB := filepath.Join(t.TempDir(), "folder-b")
	_ = os.MkdirAll(dirA, 0o755)
	_ = os.MkdirAll(dirB, 0o755)
	_ = os.WriteFile(filepath.Join(dirA, "alpha.md"), []byte("共享关键词 alpha"), 0o644)
	_ = os.WriteFile(filepath.Join(dirB, "beta.md"), []byte("共享关键词 beta"), 0o644)

	mA, err := ctrl.store.AddMount(dirA, core.AddMountOptions{DisplayName: "目录A", DefaultTier: model.MountDefaultTierAsset})
	if err != nil {
		t.Fatal(err)
	}
	mB, err := ctrl.store.AddMount(dirB, core.AddMountOptions{DisplayName: "目录B", DefaultTier: model.MountDefaultTierAsset})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = ctrl.store.ReconcileMount(mA.UID)
	_, _ = ctrl.store.ReconcileMount(mB.UID)
	coll := ctrl.store.IngestTextOrURL("共享关键词 收藏灵感", false)
	if coll == nil {
		t.Fatal("写入收藏夹失败")
	}
	for _, it := range ctrl.store.Items() {
		ctrl.store.AddTag(it.ID, "跨目录标签")
	}

	// 1. 进入「目录A」无关键词时仅展示目录A 内的 1 条
	ctrl.view.SetSidebarFilter(model.SidebarFilter{Kind: model.FilterByMount, MountUID: mA.UID})
	if got := len(ctrl.view.FilteredItems(ctrl.store)); got != 1 {
		t.Fatalf("无搜索词时在目录A应仅见 1 条，got=%d", got)
	}

	// 2. 在目录A内输入搜索词：默认走全库检索（含目录B 与收藏夹，共 3 条）
	ctrl.view.SearchQuery = "共享关键词"
	if got := len(ctrl.view.FilteredItems(ctrl.store)); got != 3 {
		t.Fatalf("局部目录下输入搜索词默认应全库命中 3 条，got=%d", got)
	}
	tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
	tester.Frame()

	// 点击搜索框内「仅限当前」胶囊锁定范围，立刻收窄为目录A内的 1 条
	if _, ok := tester.Find("仅限当前"); !ok {
		t.Fatal("局部范围搜索时搜索框内应展示「仅限当前」按钮")
	}
	if err := tester.Click("仅限当前"); err != nil {
		t.Fatalf("点击「仅限当前」失败: %v", err)
	}
	tester.Frame()
	if !ctrl.view.SearchScopePinned {
		t.Fatal("点击「仅限当前」后 SearchScopePinned 应为 true")
	}
	if got := len(ctrl.view.FilteredItems(ctrl.store)); got != 1 {
		t.Fatalf("锁定「仅限当前」后应仅命中目录A内 1 条，got=%d", got)
	}
	if _, ok := tester.Find("仅限:目录A"); !ok {
		t.Fatal("锁定范围后应展示「仅限:目录A」范围胶囊")
	}

	// 点击 × 解除范围锁定，立即回到全库检索 3 条
	if err := tester.Click("×"); err != nil {
		t.Fatalf("点击范围胶囊 × 失败: %v", err)
	}
	tester.Frame()
	if ctrl.view.SearchScopePinned {
		t.Fatal("点击胶囊 × 后 SearchScopePinned 应复位为 false")
	}
	if got := len(ctrl.view.FilteredItems(ctrl.store)); got != 3 {
		t.Fatalf("解除范围胶囊后应立即恢复全库 3 条结果，got=%d", got)
	}

	// 3. 验证下拉菜单已移除旧「全部空间 ⌘⇧F」
	if err := tester.Click("类型"); err != nil {
		t.Fatalf("打开 6 大类下拉失败: %v", err)
	}
	tester.Frame()
	if _, ok := tester.Find("全部空间 ⌘⇧F"); ok {
		t.Fatal("015 下拉菜单不应再包含「全部空间 ⌘⇧F」")
	}
	ctrl.isKindGroupMenuOpen = false

	// 4. 跨全库按标签筛选（无搜索词时点击二级标签或侧栏标签均可跨目录命中全部 3 条）
	ctrl.view.SearchQuery = ""
	ctrl.view.ToggleSearchTag("跨目录标签")
	if got := len(ctrl.view.FilteredItems(ctrl.store)); got != 3 {
		t.Fatalf("二级筛选条点选标签默认应跨全库命中 3 条，got=%d", got)
	}
	ctrl.view.ClearSearchFilters()
	ctrl.view.SetSidebarFilter(model.SidebarFilter{Kind: model.FilterByTag, Tag: "跨目录标签"})
	if got := len(ctrl.view.FilteredItems(ctrl.store)); got != 3 {
		t.Fatalf("侧栏点选 #标签 应跨全库命中 3 条，got=%d", got)
	}
}

// TestM1SmartViewsSaveRestoreDeleteAndPersist 验证智能视图的保存、侧栏还原、删除与 preferences.json 持久化。
func TestM1SmartViewsSaveRestoreDeleteAndPersist(t *testing.T) {
	ctrl, hubDir := newTestHubController(t)
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	ctrl.setPreferencesPath(prefsPath)
	oldDelay := prefsDebounceDelay
	prefsDebounceDelay = 0
	t.Cleanup(func() { prefsDebounceDelay = oldDelay })

	if !ctrl.launchHubOnStart(hubDir) {
		t.Fatal("launchHubOnStart 失败")
	}
	ctrl.view.SearchQuery = "设计规范"
	ctrl.view.SetSearchKindGroup(model.KindGroupCode)
	ctrl.view.ToggleSearchExt(".go")
	ctrl.view.ToggleSearchTag("核心")

	tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
	tester.Frame()
	if _, ok := tester.Find("存为智能视图"); !ok {
		t.Fatal("有活跃筛选条件时应显示「存为智能视图」按钮")
	}
	if err := tester.Click("存为智能视图"); err != nil {
		t.Fatalf("点击「存为智能视图」失败: %v", err)
	}
	tester.Frame()
	if !ctrl.isSmartViewModalOpen {
		t.Fatal("应打开智能视图命名弹窗")
	}
	ctrl.smartViewNameDraft = "核心 Go 规范"
	if err := tester.Click("保存视图"); err != nil {
		t.Fatalf("点击「保存视图」失败: %v", err)
	}
	tester.Frame()
	if len(ctrl.prefs.SmartViews) != 1 || ctrl.prefs.SmartViews[0].Name != "核心 Go 规范" {
		t.Fatalf("智能视图未保存到 prefs: %+v", ctrl.prefs.SmartViews)
	}
	svID := ctrl.prefs.SmartViews[0].ID

	// 验证落盘到 preferences.json 且重读无损
	reloaded, err := LoadPreferences(prefsPath)
	if err != nil || len(reloaded.SmartViews) != 1 || reloaded.SmartViews[0].Query != "设计规范" ||
		reloaded.SmartViews[0].KindGroup != model.KindGroupCode ||
		!slices.Equal(reloaded.SmartViews[0].Exts, []string{".go"}) ||
		!slices.Equal(reloaded.SmartViews[0].Tags, []string{"核心"}) {
		t.Fatalf("智能视图持久化内容不符: err=%v loaded=%+v", err, reloaded.SmartViews)
	}

	// 清空筛选后，点击侧栏智能视图一键还原全部条件
	ctrl.view.ClearSearchFilters()
	tester.Frame()
	if err := tester.Click("核心 Go 规范"); err != nil {
		t.Fatalf("点击侧栏智能视图还原失败: %v", err)
	}
	if ctrl.view.SearchQuery != "设计规范" || ctrl.view.SearchKindGroup != model.KindGroupCode ||
		!slices.Equal(ctrl.view.SearchExts, []string{".go"}) || !slices.Equal(ctrl.view.SearchTags, []string{"核心"}) {
		t.Fatalf("点击智能视图后未完整还原查询条件: q=%q kg=%q exts=%v tags=%v",
			ctrl.view.SearchQuery, ctrl.view.SearchKindGroup, ctrl.view.SearchExts, ctrl.view.SearchTags)
	}

	// 删除智能视图并验证持久化同步移除
	ctrl.deleteSmartView(svID)
	if len(ctrl.prefs.SmartViews) != 0 {
		t.Fatalf("删除智能视图后应为空: %+v", ctrl.prefs.SmartViews)
	}
	reloaded2, err := LoadPreferences(prefsPath)
	if err != nil || len(reloaded2.SmartViews) != 0 {
		t.Fatalf("删除后 preferences.json 应同步清空智能视图: err=%v sv=%+v", err, reloaded2.SmartViews)
	}
}

// TestM1DailyActionsOpenCopyMarkdownAndInspectorButtons 验证默认 App 打开、指定 App 打开、Finder 定位与复制路径/MD 链接。
func TestM1DailyActionsOpenCopyMarkdownAndInspectorButtons(t *testing.T) {
	ctrl, hubDir := newTestHubController(t)
	if !ctrl.launchHubOnStart(hubDir) {
		t.Fatal("launchHubOnStart 失败")
	}

	workDir := filepath.Join(t.TempDir(), "my assets (v1)")
	_ = os.MkdirAll(workDir, 0o755)
	imgPath := filepath.Join(workDir, "hero [final].png")
	docPath := filepath.Join(workDir, "guide 1.md")
	_ = os.WriteFile(imgPath, buildTestPNGWithTextChunk(t, "", ""), 0o644)
	_ = os.WriteFile(docPath, []byte("# 使用指南"), 0o644)

	m, err := ctrl.store.AddMount(workDir, core.AddMountOptions{DisplayName: "素材", DefaultTier: model.MountDefaultTierAsset})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = ctrl.store.ReconcileMount(m.UID)

	var openedPath, openedURL, revealedPath, openedAppName, copiedText string
	ctrl.shellOpenPathFn = func(p string) error { openedPath = p; return nil }
	ctrl.shellOpenExternalFn = func(u string) error { openedURL = u; return nil }
	ctrl.shellShowInFolderFn = func(p string) { revealedPath = p }
	ctrl.openWithAppFn = func(app OpenWithApp, p string) error { openedAppName = app.Name + ":" + p; return nil }
	ctrl.clipboardWriteTextFn = func(text string) { copiedText = text }

	var imgItem, docItem model.AssetItem
	for _, it := range ctrl.store.Items() {
		if it.Kind == model.AssetKindImage {
			imgItem = it
		} else if it.Ext == ".md" {
			docItem = it
		}
	}
	if imgItem.ID == "" || docItem.ID == "" {
		t.Fatalf("未扫到测试图片与文档: img=%+v doc=%+v", imgItem, docItem)
	}

	// 1. 默认 App 打开本地文件 & 纯链接
	if !ctrl.openItemWithDefaultApp(docItem) || openedPath != docItem.LocalFilePath {
		t.Fatalf("默认 App 打开本地文件失败: got=%q want=%q", openedPath, docItem.LocalFilePath)
	}
	linkItem := model.AssetItem{ID: "lnk-1", Title: "官方文档", Kind: model.AssetKindLink, SourceURL: "https://example.com/docs"}
	if !ctrl.openItemWithDefaultApp(linkItem) || openedURL != linkItem.SourceURL {
		t.Fatalf("默认打开纯链接失败: got=%q", openedURL)
	}

	// 2. Finder 显示 & 指定 App 打开
	if !ctrl.revealItemInFinder(imgItem) || revealedPath != imgItem.LocalFilePath {
		t.Fatalf("在 Finder 中显示失败: got=%q", revealedPath)
	}
	if !ctrl.openItemWithApp(docItem, OpenWithApp{Name: "Obsidian", Path: "/Applications/Obsidian.app"}) ||
		!strings.HasPrefix(openedAppName, "Obsidian:") {
		t.Fatalf("指定 App 打开失败: got=%q", openedAppName)
	}

	// 3. Markdown 引用格式化：图片 / 普通文件 / 纯链接 / 纯笔记
	imgMD := formatItemMarkdownLink(imgItem)
	if !strings.HasPrefix(imgMD, "![") || !strings.Contains(imgMD, "file://") || !strings.Contains(imgMD, "%20") || !strings.Contains(imgMD, "%28v1%29") {
		t.Fatalf("图片 Markdown 链接格式异常: %q", imgMD)
	}
	docMD := formatItemMarkdownLink(docItem)
	if strings.HasPrefix(docMD, "!") || !strings.HasPrefix(docMD, "[") || !strings.Contains(docMD, "file://") {
		t.Fatalf("非图片文件 Markdown 链接格式异常: %q", docMD)
	}
	linkMD := formatItemMarkdownLink(linkItem)
	if linkMD != "[官方文档](https://example.com/docs)" {
		t.Fatalf("纯链接 Markdown 格式异常: %q", linkMD)
	}
	noteMD := formatItemMarkdownLink(model.AssetItem{Title: "速记标题", Note: "正文摘要内容"})
	if !strings.Contains(noteMD, "速记标题") || !strings.Contains(noteMD, "正文摘要内容") {
		t.Fatalf("纯笔记 Markdown 格式异常: %q", noteMD)
	}

	// 4. 检查器点击「复制路径」与「复制 MD 链接」按钮
	ctrl.view.SelectSingleItem(imgItem.ID)
	tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
	tester.Frame()
	if err := tester.Click("复制路径"); err != nil {
		t.Fatalf("点击检查器「复制路径」失败: %v", err)
	}
	if copiedText != imgItem.LocalFilePath {
		t.Fatalf("复制路径结果不符: got=%q want=%q", copiedText, imgItem.LocalFilePath)
	}
	tester.Frame()
	if err := tester.Click("复制 MD 链接"); err != nil {
		t.Fatalf("点击检查器「复制 MD 链接」失败: %v", err)
	}
	if copiedText != imgMD {
		t.Fatalf("复制 MD 链接结果不符: got=%q want=%q", copiedText, imgMD)
	}
}

// TestM1MultiSelectStateMachineBatchOpsDragAndUndo 验证多选状态机、批量打标/精选/移动/删除+单次 ⌘Z 撤回与批量拖出。
func TestM1MultiSelectStateMachineBatchOpsDragAndUndo(t *testing.T) {
	ctrl, hubDir := newTestHubController(t)
	ctrl.store.SetTrashService(&uiTestTrashService{root: t.TempDir()})
	if !ctrl.launchHubOnStart(hubDir) {
		t.Fatal("launchHubOnStart 失败")
	}

	dir1 := filepath.Join(t.TempDir(), "src-folder")
	dir2 := filepath.Join(t.TempDir(), "dst-folder")
	_ = os.MkdirAll(dir1, 0o755)
	_ = os.MkdirAll(dir2, 0o755)
	for _, name := range []string{"a.md", "b.md", "c.md"} {
		_ = os.WriteFile(filepath.Join(dir1, name), []byte("内容 "+name), 0o644)
	}

	m1, err := ctrl.store.AddMount(dir1, core.AddMountOptions{DisplayName: "源目录", DefaultTier: model.MountDefaultTierSource})
	if err != nil {
		t.Fatal(err)
	}
	m2, err := ctrl.store.AddMount(dir2, core.AddMountOptions{DisplayName: "目标目录", DefaultTier: model.MountDefaultTierAsset})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = ctrl.store.ReconcileMount(m1.UID)
	_, _ = ctrl.store.ReconcileMount(m2.UID)
	// 默认主页为「资产」页；本用例测试在「全部」视图中多选原始资料批量打标/标精选/移动/删撤
	ctrl.view.SetSidebarFilter(model.SidebarFilter{Kind: model.FilterAll})

	ordered := ctrl.visibleGroupCoverIDs()
	if len(ordered) != 3 {
		t.Fatalf("期望 3 条可见条目，got=%d", len(ordered))
	}

	// 1. 多选状态机：单选 -> ⌘ 点选 -> ⇧ 连选 -> ⌘A 全选 -> ClearMultiSelection
	ctrl.view.SelectSingleItem(ordered[0])
	if ctrl.view.SelectedCount() != 1 || !ctrl.view.IsItemSelected(ordered[0]) {
		t.Fatalf("单选状态异常: count=%d", ctrl.view.SelectedCount())
	}
	ctrl.view.ToggleItemSelection(ordered[2])
	if ctrl.view.SelectedCount() != 2 || !ctrl.view.IsItemSelected(ordered[0]) || !ctrl.view.IsItemSelected(ordered[2]) {
		t.Fatalf("⌘ 点选应选中 2 项: ids=%v", ctrl.view.SelectedItemIDs)
	}
	ctrl.view.SelectSingleItem(ordered[0])
	ctrl.view.SelectItemRange(ordered, ordered[2])
	if ctrl.view.SelectedCount() != 3 {
		t.Fatalf("⇧ 连选应覆盖 3 项: ids=%v", ctrl.view.SelectedItemIDs)
	}
	ctrl.view.ClearMultiSelection()
	if ctrl.view.SelectedCount() != 1 || ctrl.view.SelectedItemID != ordered[2] {
		t.Fatalf("ClearMultiSelection 应退回主焦点单选: sel=%q ids=%v", ctrl.view.SelectedItemID, ctrl.view.SelectedItemIDs)
	}
	ctrl.view.SelectAllItems(ordered)
	if ctrl.view.SelectedCount() != 3 {
		t.Fatalf("SelectAllItems 应全选 3 项: count=%d", ctrl.view.SelectedCount())
	}

	// 2. 批量拖出打包全部已选组文件路径
	firstGroup := ctrl.view.FilteredGroups(ctrl.store)[0]
	dragData := ctrl.makeTransferDataForDrag(firstGroup)
	dragFiles, err := dragData.Files()
	if err != nil || len(dragFiles) != 3 {
		t.Fatalf("多选拖出应打包全部 3 个文件路径: err=%v files=%v", err, dragFiles)
	}

	// 3. 批量操作栏渲染 + 批量打标 + 批量标精选 + 批量移动
	tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
	tester.Frame()
	for _, want := range []string{"已选 3 项", "批量打标", "移动到文件夹…", "移入废纸篓", "取消选择"} {
		if _, ok := tester.Find(want); !ok {
			t.Fatalf("多选批量操作栏应展示 %q", want)
		}
	}

	// 仅选中前 2 项验证批量打标、标精选、移动与删除撤回
	ctrl.view.SelectSingleItem(ordered[0])
	ctrl.view.ToggleItemSelection(ordered[1])

	tagged, err := ctrl.batchAddTag("批量标签")
	if err != nil || tagged != 2 {
		t.Fatalf("批量打标失败: tagged=%d err=%v", tagged, err)
	}
	for _, id := range ordered[:2] {
		it, _ := ctrl.store.ItemByID(id)
		if !slices.Contains(it.Tags, "批量标签") {
			t.Fatalf("条目 %s 未写入批量标签: tags=%v", id, it.Tags)
		}
	}

	if err := ctrl.batchSetAssetTier(model.AssetTierAsset); err != nil {
		t.Fatalf("批量标精选失败: %v", err)
	}
	for _, id := range ordered[:2] {
		it, _ := ctrl.store.ItemByID(id)
		if it.AssetTier != model.AssetTierAsset {
			t.Fatalf("条目 %s 未更新为精选资产: tier=%s", id, it.AssetTier)
		}
	}

	moved, err := ctrl.batchMoveToMount(m2.UID)
	if err != nil || moved != 2 {
		t.Fatalf("批量移动到目标文件夹失败: moved=%d err=%v", moved, err)
	}
	for _, id := range ordered[:2] {
		it, _ := ctrl.store.ItemByID(id)
		if it.MountUID != m2.UID {
			t.Fatalf("移动后条目 %s 归属未更新: got=%s want=%s", id, it.MountUID, m2.UID)
		}
	}

	// 4. 批量移入废纸篓（确认后整批删除 + 单次 ⌘Z 撤回全部恢复）
	outcome := ctrl.deleteSelectedItems()
	if outcome == core.DeleteNeedsInPlaceConfirm {
		tester.Frame()
		if _, ok := tester.Find("确认移入废纸篓"); !ok {
			t.Fatal("批量删除含库内原文件时应展示确认按钮")
		}
		outcome = ctrl.confirmPendingInPlaceDelete()
	}
	if outcome != core.DeletePerformed {
		t.Fatalf("批量删除未完成: outcome=%v toast=%q", outcome, ctrl.view.MainBannerToast)
	}
	if got := len(ctrl.store.Items()); got != 1 {
		t.Fatalf("批量删除 2 项后库内应剩 1 项，got=%d", got)
	}
	if !ctrl.store.HasUndoableDelete() {
		t.Fatal("整批删除后应存在一条可撤回记录")
	}

	// 单次撤回恢复整批 2 项
	ctrl.undoDeleteAndRefresh()
	if got := len(ctrl.store.Items()); got != 3 {
		t.Fatalf("单次 ⌘Z 撤回后应恢复全部 3 项，got=%d", got)
	}
}

// TestM1KeyboardFlowNavigationEnterDeleteSelectAllFocusSearch 验证 ⌘F、方向键、回车、⌘A、Esc 与 ⌘⌫ 完整键盘流。
func TestM1KeyboardFlowNavigationEnterDeleteSelectAllFocusSearch(t *testing.T) {
	ctrl, hubDir := newTestHubController(t)
	ctrl.store.SetTrashService(&uiTestTrashService{root: t.TempDir()})
	if !ctrl.launchHubOnStart(hubDir) {
		t.Fatal("launchHubOnStart 失败")
	}
	workDir := filepath.Join(t.TempDir(), "kbd-dir")
	_ = os.MkdirAll(workDir, 0o755)
	for _, name := range []string{"1.png", "2.png", "3.png", "4.png"} {
		_ = os.WriteFile(filepath.Join(workDir, name), buildTestPNGWithTextChunk(t, "", ""), 0o644)
	}
	m, err := ctrl.store.AddMount(workDir, core.AddMountOptions{DisplayName: "键盘画廊", DefaultTier: model.MountDefaultTierAsset})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = ctrl.store.ReconcileMount(m.UID)

	var openedPaths []string
	ctrl.shellOpenPathFn = func(p string) error {
		openedPaths = append(openedPaths, p)
		return nil
	}

	ordered := ctrl.visibleGroupCoverIDs()
	if len(ordered) != 4 {
		t.Fatalf("期望 4 条画廊图片，got=%d", len(ordered))
	}
	ctrl.masonryCols = 2
	ctrl.view.SelectSingleItem(ordered[0])

	// 1. 瀑布流方向键导航（右 +1，下 +cols，左 -1，上 -cols）
	if !ctrl.moveSelectionByKey(ui.KeyRight) || ctrl.view.SelectedItemID != ordered[1] {
		t.Fatalf("Right 应选中 ordered[1]: got=%s", ctrl.view.SelectedItemID)
	}
	if !ctrl.moveSelectionByKey(ui.KeyDown) || ctrl.view.SelectedItemID != ordered[3] {
		t.Fatalf("Down(cols=2) 应选中 ordered[3]: got=%s", ctrl.view.SelectedItemID)
	}
	if !ctrl.moveSelectionByKey(ui.KeyLeft) || ctrl.view.SelectedItemID != ordered[2] {
		t.Fatalf("Left 应选中 ordered[2]: got=%s", ctrl.view.SelectedItemID)
	}
	if !ctrl.moveSelectionByKey(ui.KeyUp) || ctrl.view.SelectedItemID != ordered[0] {
		t.Fatalf("Up(cols=2) 应回到 ordered[0]: got=%s", ctrl.view.SelectedItemID)
	}

	// 2. 通过真实 Tester 注入按键验证 Enter 打开默认 App、⌘A 全选、Esc 退回单选、⌘F 聚焦搜索框、⌘⌫ 删除
	tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
	tester.Frame()

	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if len(openedPaths) != 1 {
		t.Fatalf("按 Enter 应调用系统默认 App 打开当前选中项: opened=%v", openedPaths)
	}

	tester.Key(ui.Cmd, ui.KeyA)
	tester.Frame()
	if ctrl.view.SelectedCount() != 4 {
		t.Fatalf("按 ⌘A 应全选当前 4 项: count=%d", ctrl.view.SelectedCount())
	}

	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if ctrl.view.SelectedCount() != 1 {
		t.Fatalf("多选态按 Esc 应退回单选: count=%d", ctrl.view.SelectedCount())
	}

	tester.Key(ui.Cmd, ui.KeyF)
	tester.Frame()
	if ctrl.pendingFocusSearch {
		t.Fatal("⌘F 渲染后应消费 pendingFocusSearch 并聚焦搜索框")
	}
	tester.Type("键盘搜索")
	tester.Frame()
	if ctrl.view.SearchQuery != "键盘搜索" {
		t.Fatalf("按 ⌘F 聚焦搜索框后直接打字应写入 SearchQuery，got=%q", ctrl.view.SearchQuery)
	}
	ctrl.view.SearchQuery = ""

	// 退出搜索框聚焦后再测 ⌘⌫ 删除当前选中项
	ctrl.view.SelectSingleItem(ordered[0])
	// 新建一个未聚焦输入的 tester 以确保 FocusTakesText()=false
	tester2 := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
	tester2.Frame()
	tester2.Key(ui.Cmd, ui.KeyBackspace)
	tester2.Frame()
	if ctrl.store.PendingInPlaceDelete == nil && len(ctrl.store.Items()) == 4 {
		t.Fatal("按 ⌘⌫ 应触发删除或库内原文件删除确认")
	}
	if ctrl.store.PendingInPlaceDelete != nil {
		ctrl.store.CancelPendingInPlaceDelete()
	}

	// 3. 右键卡片打开原生 ContextMenu 并验证菜单项与执行「复制 Markdown 链接」
	var copiedMD string
	ctrl.clipboardWriteTextFn = func(s string) { copiedMD = s }
	tester2.Frame()
	if err := tester2.RightClick("1"); err != nil {
		t.Fatalf("右键卡片失败: %v", err)
	}
	menuItems := tester2.Menu()
	for _, want := range []string{"使用默认应用打开", "打开方式…", "在 Finder 中显示", "复制文件路径", "复制 Markdown 链接", "移入废纸篓"} {
		if !slices.Contains(menuItems, want) {
			t.Fatalf("右键菜单缺少预期项 %q，实际菜单=%v", want, menuItems)
		}
	}
	if err := tester2.ChooseMenuItem("复制 Markdown 链接"); err != nil {
		t.Fatalf("选择右键菜单「复制 Markdown 链接」失败: %v", err)
	}
	if !strings.HasPrefix(copiedMD, "![") || !strings.Contains(copiedMD, "file://") {
		t.Fatalf("右键菜单复制 Markdown 链接结果异常: %q", copiedMD)
	}
}

// TestM1UISimplificationTwoTierCapNewWorkspaceAndAutoViewMode 验证 014 界面减法：两档权限、新建工作区、自动推断视图与今天日记。
func TestM1UISimplificationTwoTierCapNewWorkspaceAndAutoViewMode(t *testing.T) {
	ctrl, hubDir := newTestHubController(t)
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	ctrl.setPreferencesPath(prefsPath)
	oldDelay := prefsDebounceDelay
	prefsDebounceDelay = 0
	t.Cleanup(func() { prefsDebounceDelay = oldDelay })

	if !ctrl.launchHubOnStart(hubDir) {
		t.Fatal("launchHubOnStart 失败")
	}

	// 1. 添加文件夹弹窗：去除默认归属/工作台模板，仅留「可写 / 只读」，支持「新建文件夹」模式
	ctrl.openAddMountModal("")
	tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
	tester.Frame()
	for _, want := range []string{"挂载已有文件夹", "新建文件夹", "可写", "只读"} {
		if _, ok := tester.Find(want); !ok {
			t.Fatalf("添加文件夹弹窗应展示 %q", want)
		}
	}
	for _, forbidden := range []string{"默认归属", "工作台模板", "仅废纸篓"} {
		if _, ok := tester.Find(forbidden); ok {
			t.Fatalf("015 减法后添加文件夹弹窗不应再展示 %q", forbidden)
		}
	}

	// 切换到「新建文件夹」模式，在默认 <hubDataDir>/workspaces 创建「生图实验」
	if err := tester.Click("新建文件夹"); err != nil {
		t.Fatalf("切换到「新建文件夹」模式失败: %v", err)
	}
	tester.Frame()
	ctrl.addMountNewNameDraft = "生图实验"
	if err := tester.Click("创建并添加"); err != nil {
		t.Fatalf("点击「创建并添加」失败: %v", err)
	}
	tester.Frame()
	if ctrl.isAddMountModalOpen {
		t.Fatalf("新建工作区文件夹失败: %s", ctrl.addMountErrText)
	}
	wsExpected := filepath.Join(libfs.NewLibraryLocation(hubDir).WorkspacesDirPath(), "生图实验")
	if info, err := os.Stat(wsExpected); err != nil || !info.IsDir() {
		t.Fatalf("应在 workspaces/ 下真实创建目录: path=%q err=%v", wsExpected, err)
	}

	// 再次新建文件夹到自选父目录，验证记住 LastWorkspaceParentDir 到 preferences.json
	customParent := filepath.Join(t.TempDir(), "custom-ws-root")
	_ = os.MkdirAll(customParent, 0o755)
	ctrl.openAddMountModal("")
	ctrl.addMountCreateMode = true
	ctrl.addMountParentDirDraft = customParent
	ctrl.addMountNewNameDraft = "我的笔记"
	ctrl.confirmAddMount()
	if ctrl.isAddMountModalOpen {
		t.Fatalf("在自选父目录新建工作区失败: %s", ctrl.addMountErrText)
	}
	reloadedPrefs, err := LoadPreferences(prefsPath)
	if err != nil || filepath.Clean(reloadedPrefs.LastWorkspaceParentDir) == "" {
		t.Fatalf("应将上次父目录记住到 preferences.json: err=%v dir=%q", err, reloadedPrefs.LastWorkspaceParentDir)
	}

	// 2. 管理文件夹弹窗：历史 managed_trash 友好展示「仅废纸篓」，仅提供「可写」「只读」两档一键切换
	legacyTrashDir := filepath.Join(t.TempDir(), "legacy-trash")
	_ = os.MkdirAll(legacyTrashDir, 0o755)
	mTrash, err := ctrl.store.AddMount(legacyTrashDir, core.AddMountOptions{
		DisplayName: "旧废纸篓目录",
		Capability:  model.MountCapabilityManagedTrash,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctrl.openManageMountModal(mTrash)
	tester.Frame()
	if _, ok := tester.Find("当前：仅废纸篓"); !ok {
		t.Fatal("历史 managed_trash 挂载在设置弹窗应友好显示「当前：仅废纸篓」")
	}
	for _, forbidden := range []string{"默认归属", "工作台模板"} {
		if _, ok := tester.Find(forbidden); ok {
			t.Fatalf("管理文件夹弹窗不应再展示 %q", forbidden)
		}
	}
	if err := tester.Click("可写"); err != nil {
		t.Fatalf("点击切换为「可写」失败: %v", err)
	}
	tester.Frame()
	updatedMount, _ := ctrl.store.MountByUID(mTrash.UID)
	if updatedMount.Capability != model.MountCapabilityReadWrite {
		t.Fatalf("点击「可写」后权限应切换为 ReadWrite: got=%s", updatedMount.Capability)
	}
	ctrl.manageMountUID = ""

	// 3. 自动按内容推断画廊/文档视图，且「今天日记」对任意在线可写 Markdown 目录可用（即使模板是 gallery）
	mdDir := filepath.Join(t.TempDir(), "auto-md")
	imgDir := filepath.Join(t.TempDir(), "auto-img")
	_ = os.MkdirAll(mdDir, 0o755)
	_ = os.MkdirAll(imgDir, 0o755)
	_ = os.WriteFile(filepath.Join(mdDir, "doc1.md"), []byte("# 文档1"), 0o644)
	_ = os.WriteFile(filepath.Join(imgDir, "pic1.png"), buildTestPNGWithTextChunk(t, "", ""), 0o644)

	mMD, _ := ctrl.store.AddMount(mdDir, core.AddMountOptions{DisplayName: "自动文档", Template: model.MountTemplateGallery})
	mImg, _ := ctrl.store.AddMount(imgDir, core.AddMountOptions{DisplayName: "自动画廊", Template: model.MountTemplateDocs})
	_, _ = ctrl.store.ReconcileMount(mMD.UID)
	_, _ = ctrl.store.ReconcileMount(mImg.UID)

	ctrl.view.SetSidebarFilter(model.SidebarFilter{Kind: model.FilterByMount, MountUID: mMD.UID})
	if !ctrl.shouldRenderDocumentWorkbench() {
		t.Fatal("纯 Markdown 目录应自动推断进入文档工作台列表视图")
	}
	tester.Frame()
	if _, ok := tester.Find("今天日记"); !ok {
		t.Fatal("任意在线可写 Markdown 目录均应展示「今天日记」按钮")
	}
	if _, ok := tester.Find("画廊模板"); ok {
		t.Fatal("工作台头部栏不应再展示冗余模板胶囊")
	}

	ctrl.view.SetSidebarFilter(model.SidebarFilter{Kind: model.FilterByMount, MountUID: mImg.UID})
	if ctrl.shouldRenderDocumentWorkbench() {
		t.Fatal("纯图片目录应自动推断进入瀑布流画廊而非文档工作台")
	}
}

// TestM1InspectorImagePromptMetadataCacheAndDisplay 验证检查器读取并缓存 PNG 元数据 / 同名 .md 生图 Prompt。
func TestM1InspectorImagePromptMetadataCacheAndDisplay(t *testing.T) {
	ctrl, hubDir := newTestHubController(t)
	if !ctrl.launchHubOnStart(hubDir) {
		t.Fatal("launchHubOnStart 失败")
	}

	genDir := filepath.Join(t.TempDir(), "ai-gen-out")
	_ = os.MkdirAll(genDir, 0o755)
	a1111Param := "warm sunlit editorial studio portrait, film grain\nNegative prompt: blurry, deformed\nSteps: 28, Sampler: Euler a, CFG scale: 7"
	_ = os.WriteFile(filepath.Join(genDir, "portrait.png"), buildTestPNGWithTextChunk(t, "parameters", a1111Param), 0o644)
	_ = os.WriteFile(filepath.Join(genDir, "scene.jpg"), []byte{0xFF, 0xD8, 0xFF, 0xD9}, 0o644)
	_ = os.WriteFile(filepath.Join(genDir, "scene.md"), []byte("minimalist zen tea house in Kyoto, morning mist"), 0o644)

	m, err := ctrl.store.AddMount(genDir, core.AddMountOptions{DisplayName: "生图输出", DefaultTier: model.MountDefaultTierAsset})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = ctrl.store.ReconcileMount(m.UID)

	var pngItem, jpgItem model.AssetItem
	for _, it := range ctrl.store.Items() {
		if it.Ext == ".png" {
			pngItem = it
		}
		if it.Ext == ".jpg" {
			jpgItem = it
		}
	}
	if pngItem.ID == "" || jpgItem.ID == "" {
		t.Fatalf("未扫到生图测试图片: png=%+v jpg=%+v", pngItem, jpgItem)
	}

	tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)

	// 1. PNG 内嵌 A1111 元数据
	ctrl.view.SelectSingleItem(pngItem.ID)
	tester.Frame()
	for _, want := range []string{"生图 Prompt", "PNG 元数据", "warm sunlit editorial studio portrait", "反向 Prompt", "blurry, deformed"} {
		if !tester.HasText(want) {
			t.Fatalf("PNG 检查器应展示 %q", want)
		}
	}
	if len(ctrl.promptMetaCache) == 0 {
		t.Fatal("读取生图 Prompt 后应写入内存缓存避免每帧重读磁盘")
	}

	// 2. JPG 回退同名 .md
	ctrl.view.SelectSingleItem(jpgItem.ID)
	tester.Frame()
	for _, want := range []string{"生图 Prompt", "同名 .md", "minimalist zen tea house"} {
		if !tester.HasText(want) {
			t.Fatalf("JPG 检查器应展示同名 .md 的 %q", want)
		}
	}
}

// TestM1SmallTextMountRecursiveWatchAndCleanup 验证小型文本目录按需开启递归监听、500ms 去抖重扫与切换/退出时零泄漏关闭。
func TestM1SmallTextMountRecursiveWatchAndCleanup(t *testing.T) {
	ctrl, hubDir := newTestHubController(t)
	if !ctrl.launchHubOnStart(hubDir) {
		t.Fatal("launchHubOnStart 失败")
	}

	textDir := filepath.Join(t.TempDir(), "rules-repo")
	imgDir := filepath.Join(t.TempDir(), "photos-repo")
	_ = os.MkdirAll(textDir, 0o755)
	_ = os.MkdirAll(imgDir, 0o755)
	_ = os.WriteFile(filepath.Join(textDir, "01-rule.md"), []byte("# 规则一"), 0o644)
	_ = os.WriteFile(filepath.Join(imgDir, "photo.png"), buildTestPNGWithTextChunk(t, "", ""), 0o644)

	mText, err := ctrl.store.AddMount(textDir, core.AddMountOptions{DisplayName: "规则库"})
	if err != nil {
		t.Fatal(err)
	}
	mImg, err := ctrl.store.AddMount(imgDir, core.AddMountOptions{DisplayName: "相册"})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = ctrl.store.ReconcileMount(mText.UID)
	_, _ = ctrl.store.ReconcileMount(mImg.UID)

	// 注入测试派发器与短去抖，验证真实 mygo.WatchFiles 递归监听 + 去抖触发 scanSingleMountAsync
	var mu sync.Mutex
	scannedCh := make(chan struct{}, 4)
	ctrl.mountWatchDebounce = 80 * time.Millisecond
	ctrl.mountWatchDispatch = func(fn func()) {
		mu.Lock()
		defer mu.Unlock()
		fn()
		select {
		case scannedCh <- struct{}{}:
		default:
		}
	}

	// 1. 切到图片目录：不应启动递归监听
	ctrl.view.SetSidebarFilter(model.SidebarFilter{Kind: model.FilterByMount, MountUID: mImg.UID})
	ctrl.syncActiveMountWatch()
	if ctrl.mountWatchUID != "" || ctrl.mountWatchCancel != nil {
		t.Fatalf("非小型文本目录不应启动递归监听: uid=%q", ctrl.mountWatchUID)
	}

	// 2. 切到小型文本目录：应启动递归监听
	ctrl.view.SetSidebarFilter(model.SidebarFilter{Kind: model.FilterByMount, MountUID: mText.UID})
	ctrl.syncActiveMountWatch()
	if ctrl.mountWatchUID != mText.UID || ctrl.mountWatchCancel == nil {
		t.Fatalf("小型文本目录应启动递归监听: uid=%q want=%q", ctrl.mountWatchUID, mText.UID)
	}

	// 在子目录写入新文件，等待去抖后自动扫描入库
	subDir := filepath.Join(textDir, "sub")
	_ = os.MkdirAll(subDir, 0o755)
	_ = os.WriteFile(filepath.Join(subDir, "02-new-rule.md"), []byte("# 新增递归规则"), 0o644)

	select {
	case <-scannedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("等待递归目录监听去抖重扫超时")
	}
	mu.Lock()
	foundNew := false
	for _, it := range ctrl.store.Items() {
		if strings.HasSuffix(it.RelativePath, "02-new-rule.md") {
			foundNew = true
			break
		}
	}
	mu.Unlock()
	if !foundNew {
		t.Fatal("递归监听触发重扫后应在库中看到新建的 sub/02-new-rule.md")
	}

	// 3. 切走挂载后立即停止监听
	ctrl.view.SetSidebarFilter(model.SidebarFilter{Kind: model.FilterAll})
	ctrl.syncActiveMountWatch()
	if ctrl.mountWatchUID != "" || ctrl.mountWatchCancel != nil {
		t.Fatalf("切走挂载后应立即停止递归监听: uid=%q", ctrl.mountWatchUID)
	}

	// 4. 再次开启并在 handleBeforeQuit 时验证彻底停止
	ctrl.view.SetSidebarFilter(model.SidebarFilter{Kind: model.FilterByMount, MountUID: mText.UID})
	ctrl.syncActiveMountWatch()
	if ctrl.mountWatchCancel == nil {
		t.Fatal("重新切回小型文本目录应再次开启监听")
	}
	ctrl.handleBeforeQuit(&mygo.QuitEvent{})
	if ctrl.mountWatchUID != "" || ctrl.mountWatchCancel != nil {
		t.Fatalf("应用退出时应彻底停止目录监听: uid=%q", ctrl.mountWatchUID)
	}
}

// TestM1ReviewB1SearchChangePrunesInvisibleSelectionBeforeBatchActions 回归 B1：
// 多选 A/B 后修改搜索词使 A/B 不可见时，SetSearchQuery 立即裁剪旧选择；
// 即使外部直接改写 SearchQuery，批量删除/移动/打标也会二次过滤不可见条目，绝不误删旧结果。
func TestM1ReviewB1SearchChangePrunesInvisibleSelectionBeforeBatchActions(t *testing.T) {
	ctrl, hubDir := newTestHubController(t)
	if !ctrl.launchHubOnStart(hubDir) {
		t.Fatal("launchHubOnStart 失败")
	}
	dir1 := filepath.Join(t.TempDir(), "folder-1")
	dir2 := filepath.Join(t.TempDir(), "folder-2")
	_ = os.MkdirAll(dir1, 0o755)
	_ = os.MkdirAll(dir2, 0o755)
	m1, err := ctrl.store.AddMount(dir1, core.AddMountOptions{DisplayName: "目录一"})
	if err != nil {
		t.Fatal(err)
	}
	m2, err := ctrl.store.AddMount(dir2, core.AddMountOptions{DisplayName: "目录二"})
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(m1.RootPath, "alpha-a.txt"), []byte("alpha content A"), 0o644)
	_ = os.WriteFile(filepath.Join(m1.RootPath, "alpha-b.txt"), []byte("alpha content B"), 0o644)
	_ = os.WriteFile(filepath.Join(m1.RootPath, "zebra-c.txt"), []byte("zebra content C"), 0o644)
	_, _ = ctrl.store.ReconcileMount(m1.UID)

	var idA, idB, idC string
	for _, it := range ctrl.store.Items() {
		switch {
		case strings.Contains(it.Title, "alpha-a"):
			idA = it.ID
		case strings.Contains(it.Title, "alpha-b"):
			idB = it.ID
		case strings.Contains(it.Title, "zebra-c"):
			idC = it.ID
		}
	}
	if idA == "" || idB == "" || idC == "" {
		t.Fatalf("测试条目未就绪: A=%q B=%q C=%q", idA, idB, idC)
	}

	// 1. 多选 A 与 B，然后经 SetSearchQuery 搜索 "zebra" 使 A/B 不可见
	ctrl.view.SelectSingleItem(idA)
	ctrl.view.ToggleItemSelection(idB)
	if ctrl.view.SelectedCount() != 2 {
		t.Fatalf("应选中 2 项: got %d", ctrl.view.SelectedCount())
	}
	ctrl.view.SetSearchQuery(ctrl.store, "zebra")
	if ctrl.view.IsItemSelected(idA) || ctrl.view.IsItemSelected(idB) {
		t.Fatalf("搜索变更后不可见旧选择 A/B 必须被清除: selected=%v", ctrl.view.EffectiveSelectedIDs())
	}
	if !ctrl.view.IsItemSelected(idC) {
		t.Fatalf("搜索变更后应切换到当前可见项 C: selected=%v", ctrl.view.EffectiveSelectedIDs())
	}

	// 2. 再次多选 A 与 B，但模拟直接改写 SearchQuery 为无匹配词后触发批量删除与移动
	ctrl.view.SetSearchQuery(ctrl.store, "")
	ctrl.view.SelectSingleItem(idA)
	ctrl.view.ToggleItemSelection(idB)
	ctrl.view.SearchQuery = "no-such-keyword-xyz"

	if outcome := ctrl.deleteSelectedItems(); outcome == core.DeletePerformed {
		t.Fatal("不可见旧选择绝不应被批量删除执行")
	}
	if _, err := ctrl.batchMoveToMount(m2.UID); err == nil {
		t.Fatal("不可见旧选择绝不应被批量移动执行")
	}
	if _, okA := ctrl.store.ItemByID(idA); !okA {
		t.Fatal("不可见旧条目 A 不应被误删")
	}
	if _, okB := ctrl.store.ItemByID(idB); !okB {
		t.Fatal("不可见旧条目 B 不应被误删")
	}

	// 3. 回归 B1-1：多选库内原文件触发二次确认后，修改搜索词使旧选择不可见，待确认删除必须被取消且确认入口拒绝执行
	ctrl.view.SetSearchQuery(ctrl.store, "")
	ctrl.view.SelectSingleItem(idA)
	ctrl.view.ToggleItemSelection(idB)
	if out := ctrl.deleteSelectedItems(); out != core.DeleteNeedsInPlaceConfirm {
		t.Fatalf("库内原文件批量删除应先进入二次确认: got=%v", out)
	}
	if ctrl.store.PendingInPlaceDelete == nil {
		t.Fatal("预期挂起 PendingInPlaceDelete")
	}
	// 场景 3a：走 SetSearchQuery 修改搜索词应立即取消待确认
	ctrl.view.SetSearchQuery(ctrl.store, "zebra")
	if ctrl.store.PendingInPlaceDelete != nil {
		t.Fatal("SetSearchQuery 变更后应立即取消旧的 PendingInPlaceDelete")
	}
	// 场景 3b：即使外部直接修改 SearchQuery 绕过 UI 输入，confirmPendingInPlaceDelete 也必须拒绝删不可见条目
	ctrl.view.SetSearchQuery(ctrl.store, "")
	ctrl.view.SelectSingleItem(idA)
	ctrl.view.ToggleItemSelection(idB)
	if out := ctrl.deleteSelectedItems(); out != core.DeleteNeedsInPlaceConfirm {
		t.Fatalf("再次触发批量删除应进入二次确认: got=%v", out)
	}
	ctrl.view.SearchQuery = "zebra"
	if out := ctrl.confirmPendingInPlaceDelete(); out == core.DeletePerformed {
		t.Fatal("搜索变化使待确认批次不可见后，confirmPendingInPlaceDelete 绝不能执行删除")
	}
	if ctrl.store.PendingInPlaceDelete != nil {
		t.Fatal("拒绝执行后应清理失效的 PendingInPlaceDelete")
	}
	if _, okA := ctrl.store.ItemByID(idA); !okA {
		t.Fatal("旧选择 A 不应被待确认按钮误删")
	}
	if _, okB := ctrl.store.ItemByID(idB); !okB {
		t.Fatal("旧选择 B 不应被待确认按钮误删")
	}
}
