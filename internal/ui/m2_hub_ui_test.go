package appui

import (
	"crypto/sha256"
	"encoding/hex"
	iofs "io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/appconfig"
	"assetry/internal/core/model"
	"github.com/egoist/mygo/ui"
)

func newTestHubController(t *testing.T) (*AppController, string) {
	t.Helper()
	tmp := t.TempDir()
	hubDir := filepath.Join(tmp, "assetry-hub")
	ctrl := &AppController{
		store:            core.NewLibraryStore(),
		view:             NewViewState(),
		bitmaps:          newBitmapCache(),
		prefs:            DefaultPreferences(),
		prefsInitialized: true,
	}
	ctrl.store.SetNotifier(ctrl)
	ctrl.store.SetHubPointerPath(filepath.Join(tmp, "hub-dir.json"))
	ctrl.store.SetLibraryPointerPath(filepath.Join(tmp, "last-library.json"))
	t.Cleanup(func() { ctrl.store.Close() })
	return ctrl, hubDir
}

func TestM2DirectHomeLaunchAndFolderLifecycle(t *testing.T) {
	ctrl, hubDir := newTestHubController(t)
	if !ctrl.launchHubOnStart(hubDir) {
		t.Fatal("launchHubOnStart 应接管启动直进主页")
	}
	if ctrl.store.ShowOnboardingWindow {
		t.Fatal("Hub 模式首启绝不应弹出独立选库引导窗")
	}
	if !ctrl.store.IsHubMode() || !ctrl.store.HasActiveLibrary() {
		t.Fatalf("应处于 Hub 模式且库已就绪: hub=%v active=%v", ctrl.store.IsHubMode(), ctrl.store.HasActiveLibrary())
	}
	if ctrl.view.SidebarFilter.Kind != model.FilterAssets {
		t.Fatalf("主页默认视图应为 FilterAssets（资产页）: got=%+v", ctrl.view.SidebarFilter)
	}

	tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
	tester.Frame()
	for _, want := range []string{"资产", "全部", "仅看精选", "收藏夹", "收件箱", "添加文件夹"} {
		if _, ok := tester.Find(want); !ok {
			t.Fatalf("首启空主页侧栏/主窗应展示 %q", want)
		}
	}

	// 添加自定义原始资料文件夹并扫描
	srcDir := filepath.Join(t.TempDir(), "research-src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	notePath := filepath.Join(srcDir, "paper-notes.md")
	if err := os.WriteFile(notePath, []byte("# 论文笔记\n关键发现：双层解耦零复制"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctrl.openAddMountModal(srcDir)
	ctrl.addMountNameDraft = "科研资料"
	ctrl.addMountTierDraft = model.MountDefaultTierSource
	ctrl.addMountTemplateDraft = model.MountTemplateDocs
	ctrl.addMountCapDraft = model.MountCapabilityReadWrite
	ctrl.confirmAddMount()

	if ctrl.isAddMountModalOpen {
		t.Fatalf("添加文件夹失败: %s", ctrl.addMountErrText)
	}
	if ctrl.view.SourcesCount(ctrl.store) != 1 || ctrl.view.AssetsCount(ctrl.store) != 0 {
		t.Fatalf("扫入原始资料目录后计数异常: assets=%d sources=%d",
			ctrl.view.AssetsCount(ctrl.store), ctrl.view.SourcesCount(ctrl.store))
	}

	// 验证目标文件夹内零 .assetry 污染
	if _, err := os.Stat(filepath.Join(srcDir, ".assetry")); !os.IsNotExist(err) {
		t.Fatalf("用户挂载目录绝不能出现 .assetry 目录: err=%v", err)
	}

	// 单条原地一键标为正式资产（零复制，主页资产页立即可见）
	items := ctrl.store.Items()
	if len(items) != 1 {
		t.Fatalf("期望 1 条扫描条目，got=%d", len(items))
	}
	srcItem := items[0]
	ctrl.view.SelectedItemID = srcItem.ID
	tester.Frame()
	if err := tester.Click("✦ 标为资产（精选）"); err != nil {
		t.Fatalf("点击原地标为资产开关失败: %v", err)
	}
	tester.Frame()
	if ctrl.view.AssetsCount(ctrl.store) != 1 || ctrl.view.SourcesCount(ctrl.store) != 0 {
		t.Fatalf("原地标为资产后计数未更新: assets=%d sources=%d",
			ctrl.view.AssetsCount(ctrl.store), ctrl.view.SourcesCount(ctrl.store))
	}
	updated, ok := ctrl.store.ItemByID(srcItem.ID)
	if !ok || !updated.TierLocked || updated.LocalFilePath != srcItem.LocalFilePath {
		t.Fatalf("原地标为资产应锁定且零复制不改原路径: before=%q after=%q locked=%v",
			srcItem.LocalFilePath, updated.LocalFilePath, updated.TierLocked)
	}

	// 验证顶栏分段切换到「资产」立即可见
	ctrl.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterAssets}
	tester.Frame()
	if len(ctrl.view.FilteredGroups(ctrl.store)) != 1 {
		t.Fatalf("切回资产总览页后应立即可见 1 条资产: got=%d", len(ctrl.view.FilteredGroups(ctrl.store)))
	}

	// 验证拔盘离线仅该目录离线，其他挂载照常
	mounts := ctrl.store.VisibleMounts()
	var customMount model.Mount
	for _, m := range mounts {
		if m.DisplayName == "科研资料" {
			customMount = m
		}
	}
	if customMount.UID == "" {
		t.Fatal("应找到自定义挂载「科研资料」")
	}
	if err := os.RemoveAll(srcDir); err != nil {
		t.Fatal(err)
	}
	ctrl.store.RefreshMountOnlineStates()
	ctrl.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterByMount, MountUID: customMount.UID}
	tester.Frame()
	if _, ok := tester.Find("重新指定位置…"); !ok {
		t.Fatal("离线挂载视图应展示「重新指定位置…」按钮")
	}
	inbox, ok := ctrl.store.InboxMount()
	if !ok || inbox.State != model.MountStateOnline {
		t.Fatalf("拔出外接目录后内置收件箱应保持在线: ok=%v state=%s", ok, inbox.State)
	}
}

func TestM2BidirectionalRelationsJumpInInspector(t *testing.T) {
	ctrl, hubDir := newTestHubController(t)
	if !ctrl.launchHubOnStart(hubDir) {
		t.Fatal("launchHubOnStart 失败")
	}

	dirA := filepath.Join(t.TempDir(), "sources")
	dirB := filepath.Join(t.TempDir(), "assets")
	_ = os.MkdirAll(dirA, 0o755)
	_ = os.MkdirAll(dirB, 0o755)
	_ = os.WriteFile(filepath.Join(dirA, "raw-interview.txt"), []byte("原始访谈记录"), 0o644)
	_ = os.WriteFile(filepath.Join(dirB, "distilled-insight.md"), []byte("# 提炼洞察"), 0o644)

	mSrc, err := ctrl.store.AddMount(dirA, core.AddMountOptions{DisplayName: "访谈资料", DefaultTier: model.MountDefaultTierSource})
	if err != nil {
		t.Fatal(err)
	}
	mAst, err := ctrl.store.AddMount(dirB, core.AddMountOptions{DisplayName: "洞察资产", DefaultTier: model.MountDefaultTierAsset})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.store.ReconcileMount(mSrc.UID); err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.store.ReconcileMount(mAst.UID); err != nil {
		t.Fatal(err)
	}

	var rawItem, astItem model.AssetItem
	for _, it := range ctrl.store.Items() {
		if it.Title == "raw-interview" {
			rawItem = it
		}
		if it.Title == "distilled-insight" {
			astItem = it
		}
	}
	if rawItem.UID == "" || astItem.UID == "" {
		t.Fatalf("未扫到两条测试条目: raw=%+v ast=%+v", rawItem, astItem)
	}
	if err := ctrl.store.AddItemRelation(astItem.UID, rawItem.UID, model.RelationDerivedFrom); err != nil {
		t.Fatalf("写入血缘失败: %v", err)
	}

	tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)

	// 选中资产，检查器应展示简洁「来源」链接，点击直跳原始资料（不再展示重型「已衍生资产」面板）
	ctrl.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterAssets}
	ctrl.view.SelectedItemID = astItem.ID
	tester.Frame()
	if _, ok := tester.Find("来源"); !ok {
		t.Fatal("资产检查器应展示「来源」链接")
	}
	if !ctrl.jumpToItemByUID(rawItem.UID) {
		t.Fatal("从资产跳至来源资料失败")
	}
	if ctrl.view.SelectedItemID != rawItem.ID || ctrl.view.SidebarFilter.Kind != model.FilterAll {
		t.Fatalf("跳转后应选中来源资料并切入全部视图: id=%s filter=%+v", ctrl.view.SelectedItemID, ctrl.view.SidebarFilter)
	}

	// 反向：选中原始资料，检查器不应再展示「已衍生资产」重面板
	tester.Frame()
	if _, ok := tester.Find("已衍生资产 (1)"); ok {
		t.Fatal("015 界面减法后不应再展示「已衍生资产」重面板")
	}
}

func snapshotDirHashes(t *testing.T, root string) map[string]string {
	t.Helper()
	out := make(map[string]string)
	err := filepath.WalkDir(root, func(p string, d iofs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		b, rErr := os.ReadFile(p)
		if rErr != nil {
			return rErr
		}
		sum := sha256.Sum256(b)
		out[filepath.ToSlash(rel)] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		t.Fatalf("快照目录失败: %v", err)
	}
	return out
}

func TestM2LegacyImportBannerPreviewAndZeroWriteImport(t *testing.T) {
	tmp := t.TempDir()
	legacyDir := filepath.Join(tmp, "legacy-v3-lib")
	if err := os.MkdirAll(legacyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 用旧单库模式创建真实 V3 资产库（含本地图片/文档与笔记）
	legacyStore := core.NewLibraryStore()
	if !legacyStore.SelectDirectory(legacyDir, false) {
		t.Fatalf("建旧库失败: %s", legacyStore.OnboardingErrorMessage)
	}
	sampleFile := filepath.Join(tmp, "design-ref.md")
	_ = os.WriteFile(sampleFile, []byte("# 设计参考\n暖纸配色规范"), 0o644)
	ingested := legacyStore.IngestFiles([]string{sampleFile}, false)
	if len(ingested) != 1 {
		t.Fatalf("旧库导入文件失败: len=%d", len(ingested))
	}
	legacyStore.AddTag(ingested[0].ID, "设计规范")
	legacyNote := legacyStore.IngestTextOrURL("随手灵感笔记", false)
	if legacyNote == nil {
		t.Fatal("旧库写入笔记失败")
	}
	origFileUID := ingested[0].UID
	legacyStore.Close()

	// 记录旧库磁盘完整哈希快照（确保零修改）
	beforeHashes := snapshotDirHashes(t, legacyDir)

	// 写 last-library.json 指针，然后用 Hub 模式启动
	hubPtr := filepath.Join(tmp, "hub-dir.json")
	libPtr := filepath.Join(tmp, "last-library.json")
	if err := appconfig.SaveLibraryPointer(libPtr, legacyDir, time.Now()); err != nil {
		t.Fatal(err)
	}
	hubDir := filepath.Join(tmp, "assetry-hub")
	ctrl := &AppController{
		store:            core.NewLibraryStore(),
		view:             NewViewState(),
		bitmaps:          newBitmapCache(),
		prefs:            DefaultPreferences(),
		prefsInitialized: true,
	}
	ctrl.store.SetNotifier(ctrl)
	ctrl.store.SetHubPointerPath(hubPtr)
	ctrl.store.SetLibraryPointerPath(libPtr)
	t.Cleanup(func() { ctrl.store.Close() })

	if !ctrl.launchHubOnStart(hubDir) {
		t.Fatal("launchHubOnStart 失败")
	}
	if ctrl.pendingLegacyDir == "" {
		t.Fatal("启动时应检测到待导入的旧 V3 资产库")
	}

	tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
	tester.Frame()
	if _, ok := tester.Find("预览导入"); !ok {
		t.Fatal("主窗顶部应展示旧版资产库非阻塞横幅与「预览导入」按钮")
	}
	if err := tester.Click("预览导入"); err != nil {
		t.Fatalf("点击预览导入失败: %v", err)
	}
	tester.Frame()
	if ctrl.legacyImportPreview == nil || len(ctrl.legacyImportPreview.Samples) == 0 || len(ctrl.legacyImportPreview.Samples) > 5 {
		t.Fatalf("预演弹窗应展示 1~5 条样本: got=%+v", ctrl.legacyImportPreview)
	}
	if err := tester.Click("确认无损导入"); err != nil {
		t.Fatalf("点击确认无损导入失败: %v", err)
	}
	tester.Frame()

	// 核对导入结果：文件条目保留原 UID 和标签，笔记归收藏夹
	importedFile, ok := ctrl.store.ItemByUID(origFileUID)
	if !ok {
		t.Fatalf("导入后应保留原文件 UID %s", origFileUID)
	}
	if importedFile.AssetTier != model.AssetTierAsset || len(importedFile.Tags) != 1 || importedFile.Tags[0] != "设计规范" {
		t.Fatalf("导入后文件资产归属与标签不符: tier=%s tags=%v", importedFile.AssetTier, importedFile.Tags)
	}
	if ctrl.view.CollectionsCount(ctrl.store) != 1 {
		t.Fatalf("旧库笔记应归入收藏夹: got=%d", ctrl.view.CollectionsCount(ctrl.store))
	}

	// 核对旧库磁盘字节 100% 零改动
	afterHashes := snapshotDirHashes(t, legacyDir)
	if len(beforeHashes) != len(afterHashes) {
		t.Fatalf("旧库目录文件数量发生变化: before=%d after=%d", len(beforeHashes), len(afterHashes))
	}
	for k, v := range beforeHashes {
		if afterHashes[k] != v {
			t.Fatalf("旧库文件 %s 字节被修改！before=%s after=%s", k, v, afterHashes[k])
		}
	}
}

func TestM2MainWindowCorruptCardRestore(t *testing.T) {
	ctrl, hubDir := newTestHubController(t)
	if !ctrl.launchHubOnStart(hubDir) {
		t.Fatal("首次打开 Hub 失败")
	}
	// 制造一次备份（换一天重开触发每日备份）
	ctrl.store.Close()

	// 重新打开已存在的 hub.sqlite，自动触发当日备份，再破坏 hub.sqlite
	ctrl2 := &AppController{
		store:            core.NewLibraryStore(),
		view:             NewViewState(),
		bitmaps:          newBitmapCache(),
		prefs:            DefaultPreferences(),
		prefsInitialized: true,
	}
	ctrl2.store.SetNotifier(ctrl2)
	if !ctrl2.launchHubOnStart(hubDir) {
		t.Fatal("二次打开触发每日备份失败")
	}
	ctrl2.store.Close()

	dbPath := filepath.Join(hubDir, ".assetry", "hub.sqlite")
	if err := os.WriteFile(dbPath, []byte("not-a-valid-sqlite-header"), 0o644); err != nil {
		t.Fatal(err)
	}

	ctrl3 := &AppController{
		store:            core.NewLibraryStore(),
		view:             NewViewState(),
		bitmaps:          newBitmapCache(),
		prefs:            DefaultPreferences(),
		prefsInitialized: true,
	}
	ctrl3.store.SetNotifier(ctrl3)
	t.Cleanup(func() { ctrl3.store.Close() })
	if !ctrl3.launchHubOnStart(hubDir) {
		t.Fatal("损坏态也应直进主窗呈现恢复卡")
	}
	if !ctrl3.store.CorruptState.IsActive {
		t.Fatal("损坏 hub.sqlite 后应激活 CorruptState")
	}
	tester := ui.NewTester(ctrl3.renderMainWindowView, MainWindowWidth, MainWindowHeight)
	tester.Frame()
	if _, ok := tester.Find("从最近备份恢复（推荐）"); !ok {
		t.Fatal("主窗应直接内嵌数据库损坏恢复卡与恢复按钮")
	}
	if err := tester.Click("从最近备份恢复（推荐）"); err != nil {
		t.Fatalf("点击从最近备份恢复失败: %v", err)
	}
	tester.Frame()
	if ctrl3.store.CorruptState.IsActive || !ctrl3.store.HasActiveLibrary() {
		t.Fatalf("从备份恢复后应恢复正常活跃状态: corrupt=%v active=%v",
			ctrl3.store.CorruptState.IsActive, ctrl3.store.HasActiveLibrary())
	}
}

func TestM2ReviewB4MountScanSerializesAndDropsStaleSeq(t *testing.T) {
	ctrl, hubDir := newTestHubController(t)
	if !ctrl.launchHubOnStart(hubDir) {
		t.Fatal("launchHubOnStart 失败")
	}
	dir := filepath.Join(t.TempDir(), "serial-scan")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	file1 := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(file1, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := ctrl.store.AddMount(dir, core.AddMountOptions{DisplayName: "串行测试"})
	if err != nil {
		t.Fatal(err)
	}

	// 捕获主线程派发闭包，验证并发调用同一挂载不会同时起 2 个扫描，而是记录 pending 并在第 1 轮结束后补跑
	callbacks := make(chan func(), 4)
	ctrl.mountScanDispatch = func(fn func()) {
		callbacks <- fn
	}

	ctrl.scanSingleMountAsync(m.UID)
	firstSeq := ctrl.mountScanSeqByUID[m.UID]
	// 第 1 轮在途时再次请求：应被合并为 pending，序号不变
	ctrl.scanSingleMountAsync(m.UID)
	if ctrl.mountScanSeqByUID[m.UID] != firstSeq {
		t.Fatalf("同挂载在途时不应起并发扫描: first=%d got=%d", firstSeq, ctrl.mountScanSeqByUID[m.UID])
	}
	if !ctrl.mountScanPendingByUID[m.UID] {
		t.Fatal("同挂载在途时新请求应登记 pending")
	}

	// 在第 1 轮回调前新增第二个文件，验证第 1 轮结束后自动补跑第 2 轮扫出新文件
	file2 := filepath.Join(dir, "b.txt")
	if err := os.WriteFile(file2, []byte("world"), 0o644); err != nil {
		t.Fatal(err)
	}

	var cb1 func()
	select {
	case cb1 = <-callbacks:
	case <-time.After(3 * time.Second):
		t.Fatal("等待第 1 轮扫描回调超时")
	}
	cb1()

	// 第 1 轮完成后应自动启动第 2 轮（seq 递增）
	if ctrl.mountScanSeqByUID[m.UID] != firstSeq+1 {
		t.Fatalf("第 1 轮结束后应自动触发 pending 第 2 轮扫描: got=%d want=%d", ctrl.mountScanSeqByUID[m.UID], firstSeq+1)
	}
	var cb2 func()
	select {
	case cb2 = <-callbacks:
	case <-time.After(3 * time.Second):
		t.Fatal("等待第 2 轮扫描回调超时")
	}
	cb2()

	if got := ctrl.view.MountItemCount(ctrl.store, m.UID); got != 2 {
		t.Fatalf("串行补跑后应完整索引 2 个文件: got=%d", got)
	}
}
