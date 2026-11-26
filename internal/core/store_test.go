package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLibraryLocationSelfContainedAndNormalized(t *testing.T) {
	plain := NewLibraryLocation("/tmp/assetry-a")
	trailing := NewLibraryLocation("/tmp/assetry-a/")

	if plain.RootPath != trailing.RootPath {
		t.Fatalf("尾斜杠标准化不一致: %q vs %q", plain.RootPath, trailing.RootPath)
	}
	if got := plain.DatabasePath(); got != filepath.Join(plain.MetaDirPath(), "assetry.sqlite") {
		t.Fatalf("数据库路径未落在 .assetry 元数据目录: %s", got)
	}
	if got := plain.FilesDirPath(); got != filepath.Join(plain.RootPath, "files") {
		t.Fatalf("文件目录未自包含于库根目录: %s", got)
	}
	if got := plain.MetaDirPath(); got != filepath.Join(plain.RootPath, ".assetry") {
		t.Fatalf("元数据目录路径不正确: %s", got)
	}
}

func TestValidateDirectoryClassifiesAllStates(t *testing.T) {
	root := t.TempDir()

	// 1. 全新空目录（含 .DS_Store 仍视为空目录）
	emptyDir := filepath.Join(root, "empty")
	if err := os.MkdirAll(emptyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(emptyDir, ".DS_Store"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if res := ValidateDirectory(emptyDir); res.Kind != DirectoryEmpty {
		t.Fatalf("空目录分类错误: got %v", res.Kind)
	}

	// 2. 已有 assetry 库目录（.assetry 元数据目录存在即算已有库）
	existingDir := filepath.Join(root, "existing")
	if err := os.MkdirAll(filepath.Join(existingDir, ".assetry"), 0o755); err != nil {
		t.Fatal(err)
	}
	if res := ValidateDirectory(existingDir); res.Kind != DirectoryExistingLibrary {
		t.Fatalf("已有库分类错误: got %v", res.Kind)
	}

	// 2b. 仅有 files/ 目录也算已有库
	filesOnlyDir := filepath.Join(root, "files-only")
	if err := os.MkdirAll(filepath.Join(filesOnlyDir, "files"), 0o755); err != nil {
		t.Fatal(err)
	}
	if res := ValidateDirectory(filesOnlyDir); res.Kind != DirectoryExistingLibrary {
		t.Fatalf("files 目录库分类错误: got %v", res.Kind)
	}

	// 3. 非空非库目录
	busyDir := filepath.Join(root, "desktop-like")
	if err := os.MkdirAll(busyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(busyDir, "note.txt"), []byte("hello"), 0o644)
	_ = os.WriteFile(filepath.Join(busyDir, "report.pdf"), []byte("world"), 0o644)
	if res := ValidateDirectory(busyDir); res.Kind != DirectoryNonEmptyNonLibrary || res.ItemCount != 2 {
		t.Fatalf("非空目录分类错误: got kind=%v count=%d", res.Kind, res.ItemCount)
	}

	// 4. 单个文件
	singleFile := filepath.Join(busyDir, "note.txt")
	if res := ValidateDirectory(singleFile); res.Kind != DirectoryNotADirectory {
		t.Fatalf("单文件应返回 DirectoryNotADirectory, got %v", res.Kind)
	}

	// 5. 不存在路径
	if res := ValidateDirectory(filepath.Join(root, "missing")); res.Kind != DirectoryMissing {
		t.Fatalf("缺失路径应返回 DirectoryMissing, got %v", res.Kind)
	}
}

func TestNonEmptyConfirmationAndRecommendedSubfolder(t *testing.T) {
	root := t.TempDir()
	downloads := filepath.Join(root, "Downloads")
	if err := os.MkdirAll(downloads, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(downloads, "invoice.pdf"), []byte("pdf"), 0o644)

	store := NewLibraryStore()
	t.Cleanup(func() { store.Close() })
	if ok := store.SelectDirectory(downloads, false); ok {
		t.Fatal("非空目录未二次确认前不应直接挂载")
	}
	if store.PendingNonEmptyConfirmPath != NewLibraryLocation(downloads).RootPath || store.PendingNonEmptyItemCount != 1 {
		t.Fatalf("二次确认状态不正确: path=%q count=%d", store.PendingNonEmptyConfirmPath, store.PendingNonEmptyItemCount)
	}

	if ok := store.CreateRecommendedSubfolderAndBind(downloads); !ok {
		t.Fatalf("采纳推荐子目录创建失败: %s", store.OnboardingErrorMessage)
	}
	if !store.HasActiveLibrary() || store.ShowOnboardingWindow {
		t.Fatal("创建推荐子目录后应成功挂载并关闭引导")
	}
	if store.CurrentLocation.DisplayName() != RecommendedSubfolderName {
		t.Fatalf("期望目录名 %s, got %s", RecommendedSubfolderName, store.CurrentLocation.DisplayName())
	}
	if _, err := os.Stat(store.CurrentLocation.FilesDirPath()); err != nil {
		t.Fatalf("files 子目录未创建: %v", err)
	}
	if _, err := os.Stat(store.CurrentLocation.DatabasePath()); err != nil {
		t.Fatalf("assetry.sqlite 未创建: %v", err)
	}
	// 全新空库零示例
	if store.TotalCount() != 0 {
		t.Fatalf("全新空库不应有任何示例数据: got %d", store.TotalCount())
	}
}

func TestEmptyAndNonEmptyNoImageDirsHaveZeroSamples(t *testing.T) {
	// 空库
	emptyRoot := t.TempDir()
	s1 := NewLibraryStore()
	t.Cleanup(func() { s1.Close() })
	if !s1.SelectDirectory(emptyRoot, false) {
		t.Fatalf("挂载空库失败: %s", s1.OnboardingErrorMessage)
	}
	if s1.TotalCount() != 0 {
		t.Fatalf("空库不应灌入示例: got %d", s1.TotalCount())
	}

	// 已有内容但无图片的库（S1 修复点：旧版这里会自动灌 10 条示例）
	busyRoot := t.TempDir()
	_ = os.WriteFile(filepath.Join(busyRoot, "readme.txt"), []byte("占位内容"), 0o644)
	s2 := NewLibraryStore()
	t.Cleanup(func() { s2.Close() })
	if !s2.SelectDirectory(busyRoot, true) {
		t.Fatalf("挂载非空库失败: %s", s2.OnboardingErrorMessage)
	}
	if s2.TotalCount() != 0 {
		t.Fatalf("非空无图目录不应自动灌入示例: got %d", s2.TotalCount())
	}
}

func TestChineseSearchMatchesOCRAndFilters(t *testing.T) {
	store := newTestLibraryStore(t)
	writeSampleItemsIntoLibrary(t, store, time.Now())

	store.SearchQuery = "分布式锁 WAL"
	got := store.FilteredItems()
	if len(got) != 1 || !strings.Contains(got[0].Title, "任务队列") {
		t.Fatalf("多关键词中文 + OCR 搜索未精确命中: %+v", got)
	}

	store.SearchQuery = ""
	store.SidebarFilter = SidebarFilter{Kind: FilterUntagged}
	untagged := store.FilteredItems()
	if len(untagged) != store.UntaggedCount() || len(untagged) == 0 {
		t.Fatalf("未打标筛选数量异常: got %d want %d", len(untagged), store.UntaggedCount())
	}
	for _, item := range untagged {
		if !item.IsUntagged() {
			t.Fatalf("未打标结果中混入了带标签项: %+v", item)
		}
	}

	store.SidebarFilter = SidebarFilter{Kind: FilterAll}
	store.SearchQuery = "绝不可能命中的随机串9988"
	if len(store.FilteredItems()) != 0 {
		t.Fatal("不匹配关键词应返回空切片")
	}
}

func TestIngestionGuardsAndUndo(t *testing.T) {
	root := t.TempDir()
	store := newTestLibraryStore(t)
	base := store.TotalCount()
	if base != 0 {
		t.Fatalf("测试库初始应为空: got %d", base)
	}

	// 0 字节文件与子目录应跳过
	zeroFile := filepath.Join(root, "empty.png")
	_ = os.WriteFile(zeroFile, nil, 0o644)
	subDir := filepath.Join(root, "folder")
	_ = os.MkdirAll(subDir, 0o755)

	if created := store.IngestFiles([]string{zeroFile, subDir}, true); len(created) != 0 {
		t.Fatalf("无效输入不应创建卡片: %+v", created)
	}
	if store.TotalCount() != base || !strings.Contains(store.NotchStatusHint, "未发现有效文件") {
		t.Fatalf("无效文件提示异常: count=%d hint=%q", store.TotalCount(), store.NotchStatusHint)
	}

	// 空剪贴板温和提示
	if item := store.IngestClipboardContent("   \n ", nil, true); item != nil {
		t.Fatal("空白剪贴板不应生成卡片")
	}

	// 合法链接进刘海 -> 切入整理小条 -> 整理小条撤回
	link := store.IngestTextOrURL("https://go.dev/doc", true)
	if link == nil || link.Kind != AssetKindLink {
		t.Fatalf("合法链接未识别为 link: %+v", link)
	}
	if store.NotchState.Kind != NotchOrganizeToast || store.NotchState.OrganizeItemID != link.ID {
		t.Fatalf("刘海未切入整理小条: %+v", store.NotchState)
	}
	store.UndoJustCapturedItem(link.ID)
	if store.TotalCount() != base || store.NotchState.Kind != NotchExpanded {
		t.Fatalf("整理小条撤回失败: count=%d state=%+v", store.TotalCount(), store.NotchState)
	}

	// 真实文件入库 -> 删除 -> 一步撤回
	mdFile := filepath.Join(root, "idea.md")
	_ = os.WriteFile(mdFile, []byte("# 灵感\nMyGo 原生渲染测试"), 0o644)
	created := store.IngestFiles([]string{mdFile}, false)
	if len(created) != 1 || store.TotalCount() != base+1 {
		t.Fatalf("真实文件入库失败: len=%d total=%d", len(created), store.TotalCount())
	}
	// 库外文件应复制进 files/
	if _, err := os.Stat(filepath.Join(store.CurrentLocation.FilesDirPath(), "idea.md")); err != nil {
		t.Fatalf("库外文件未复制进 files/: %v", err)
	}
	store.DeleteItem(created[0].ID)
	if store.TotalCount() != base {
		t.Fatal("删除后总数未减少")
	}
	restored := store.UndoLastDelete()
	if restored == nil || restored.ID != created[0].ID || store.TotalCount() != base+1 {
		t.Fatal("一步撤回恢复失败")
	}
}

func TestNotchPinAndAnomalyRecovery(t *testing.T) {
	root := t.TempDir()
	store := newTestLibraryStore(t)
	writeSampleItemsIntoLibrary(t, store, time.Now())
	base := store.TotalCount()
	if base != 10 {
		t.Fatalf("示例夹具应写入 10 条: got %d", base)
	}

	store.ExpandNotch()
	if store.NotchState.Kind != NotchExpanded {
		t.Fatal("刘海应展开")
	}
	store.ToggleNotchPin()
	store.CollapseNotchIfUnpinned()
	if store.NotchState.Kind != NotchExpanded {
		t.Fatal("钉住状态下移出不应收起")
	}
	store.ForceCollapseNotch()
	if store.NotchState.Kind != NotchCollapsed || store.IsNotchPinned {
		t.Fatal("强制收起应解除钉住并收起")
	}

	store.ApplyAnomalyMode(AnomalyEmptyLibrary)
	if store.TotalCount() != 0 {
		t.Fatal("空库演练应返回 0 条")
	}
	store.ApplyAnomalyMode(AnomalyNone)
	if store.TotalCount() != base {
		t.Fatal("切回正常态应无损恢复底层数据")
	}

	// 原文件缺失演练 -> 重连真实文件恢复
	store.ApplyAnomalyMode(AnomalyMissingFiles)
	var missingID string
	for _, it := range store.Items() {
		if it.FileHealth.Missing {
			missingID = it.ID
			break
		}
	}
	if missingID == "" {
		t.Fatal("原文件缺失演练未标出缺失条目")
	}
	replacement := filepath.Join(root, "recovered.png")
	_ = os.WriteFile(replacement, []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}, 0o644)
	if !store.RelinkMissingFile(missingID, replacement) {
		t.Fatal("重连真实文件失败")
	}
	for _, it := range store.Items() {
		if it.ID == missingID && (it.FileHealth.Missing || it.LocalFilePath != replacement) {
			t.Fatalf("重连后状态未刷新: %+v", it)
		}
	}
}
