package libfs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPrepareHubStructureCreatesWorkspacesDir 验证 workspaces 目录随数据目录一起初始化。
func TestPrepareHubStructureCreatesWorkspacesDir(t *testing.T) {
	hubRoot := filepath.Join(t.TempDir(), "assetry-hub")
	loc := NewLibraryLocation(hubRoot)
	if err := PrepareHubStructure(loc); err != nil {
		t.Fatalf("初始化数据目录失败: %v", err)
	}
	if got, want := loc.WorkspacesDirPath(), filepath.Join(loc.RootPath, WorkspacesDirName); got != want {
		t.Fatalf("WorkspacesDirPath 结果错误: got %q want %q", got, want)
	}
	info, err := os.Stat(loc.WorkspacesDirPath())
	if err != nil || !info.IsDir() {
		t.Fatalf("初始化后应存在 workspaces 目录 (err=%v)", err)
	}
}

// TestValidateMountCandidateAllowsWorkspacesSubdir 验证 <数据目录>/workspaces/ 的严格子目录可挂载，
// 而 workspaces 自身、内置 .assetry/收件箱/收藏夹与其他数据目录子目录继续被拒。
func TestValidateMountCandidateAllowsWorkspacesSubdir(t *testing.T) {
	base := t.TempDir()
	dataDir := filepath.Join(base, "assetry-hub")
	loc := NewLibraryLocation(dataDir)
	if err := PrepareHubStructure(loc); err != nil {
		t.Fatal(err)
	}
	wsChild := filepath.Join(loc.WorkspacesDirPath(), "生图画廊")
	if err := os.Mkdir(wsChild, 0o755); err != nil {
		t.Fatal(err)
	}
	wsGrandChild := filepath.Join(wsChild, "2026")
	if err := os.Mkdir(wsGrandChild, 0o755); err != nil {
		t.Fatal(err)
	}

	for _, allowed := range []string{wsChild, wsGrandChild} {
		res, err := ValidateMountCandidate(allowed, dataDir, nil)
		if err != nil {
			t.Fatalf("workspaces 子目录应允许挂载 (%s): %v", allowed, err)
		}
		if res.RealRootPath == "" || !res.Writable {
			t.Fatalf("workspaces 子目录校验结果异常 (%s): %+v", allowed, res)
		}
	}

	rejected := []string{
		loc.WorkspacesDirPath(),                         // workspaces 自身不算严格子目录
		loc.MetaDirPath(),                               // 内置 .assetry
		loc.FilesDirPath(),                              // 「全部」唯一兜底目录 files/
		filepath.Join(loc.RootPath, "随机目录"),             // 数据目录内其他子目录不享受例外
		filepath.Join(loc.RootPath, CollectionsDirName), // 内置收藏夹
		loc.ScreenshotsDirPath(),                        // 内置截屏目录
	}
	if err := os.MkdirAll(filepath.Join(loc.RootPath, "随机目录"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, path := range rejected {
		if _, err := ValidateMountCandidate(path, dataDir, nil); err == nil {
			t.Fatalf("该路径必须拒绝挂载: %s", path)
		} else if !strings.Contains(err.Error(), "数据目录") {
			t.Fatalf("拒绝原因应说明与数据目录冲突 (%s): %v", path, err)
		}
	}
}

// TestValidateMountCandidateRejectsSymlinkedWorkspaces 验证 workspaces 本身是符号链接时，
// 白名单例外整体失效（绝不顺着链接把数据目录内的路径放出去）。
func TestValidateMountCandidateRejectsSymlinkedWorkspaces(t *testing.T) {
	base := t.TempDir()
	dataDir := filepath.Join(base, "assetry-hub")
	loc := NewLibraryLocation(dataDir)
	if err := PrepareHubStructure(loc); err != nil {
		t.Fatal(err)
	}
	// 把 workspaces 换成指向收藏夹的符号链接：<数据目录>/workspaces/foo 实际落在收藏夹内
	if err := os.RemoveAll(loc.WorkspacesDirPath()); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(loc.RootPath, CollectionsDirName), loc.WorkspacesDirPath()); err != nil {
		t.Fatal(err)
	}
	sneaky := filepath.Join(loc.WorkspacesDirPath(), "收藏夹子目录")
	if err := os.Mkdir(sneaky, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateMountCandidate(sneaky, dataDir, nil); err == nil {
		t.Fatal("workspaces 为符号链接时必须拒绝挂载其子目录")
	}

	// workspaces 子目录里的符号链接指向数据目录之外：按真实路径判定为外部目录，仍可正常挂载
	outside := filepath.Join(base, "外部真目录")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(loc.WorkspacesDirPath()); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(loc.WorkspacesDirPath(), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(loc.WorkspacesDirPath(), "外链")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	res, err := ValidateMountCandidate(link, dataDir, nil)
	if err != nil {
		t.Fatalf("指向数据目录之外的符号链接按外部目录处理，应允许: %v", err)
	}
	realOutside, err := EvalRealPath(outside)
	if err != nil {
		t.Fatal(err)
	}
	if res.RealRootPath != realOutside {
		t.Fatalf("挂载根必须按真实路径归一: got %q want %q", res.RealRootPath, realOutside)
	}
}

// TestCreateWorkspaceDirectory 覆盖默认落点、自选父目录与全部非法输入。
func TestCreateWorkspaceDirectory(t *testing.T) {
	base := t.TempDir()
	hubDir := filepath.Join(base, "assetry-hub")
	loc := NewLibraryLocation(hubDir)
	if err := PrepareHubStructure(loc); err != nil {
		t.Fatal(err)
	}

	// 默认父目录：落在 <数据目录>/workspaces/ 下
	created, err := CreateWorkspaceDirectory(hubDir, "", "生图画廊")
	if err != nil {
		t.Fatalf("默认落点创建失败: %v", err)
	}
	if filepath.Dir(created) != mustRealPath(t, loc.WorkspacesDirPath()) {
		t.Fatalf("默认落点应在 workspaces 下: %s", created)
	}
	if info, statErr := os.Stat(created); statErr != nil || !info.IsDir() {
		t.Fatalf("新建目录不存在: %v", statErr)
	}
	if _, err := CreateWorkspaceDirectory(hubDir, "", "生图画廊"); err == nil {
		t.Fatal("同名文件夹必须报错")
	}

	// workspaces 尚不存在时按需安全创建
	otherHub := filepath.Join(base, "fresh-hub")
	if err := os.MkdirAll(otherHub, 0o755); err != nil {
		t.Fatal(err)
	}
	created2, err := CreateWorkspaceDirectory(otherHub, "", "笔记库")
	if err != nil {
		t.Fatalf("workspaces 不存在时应安全创建: %v", err)
	}
	if filepath.Dir(created2) != mustRealPath(t, filepath.Join(otherHub, WorkspacesDirName)) {
		t.Fatalf("落点错误: %s", created2)
	}

	// 自选父目录必须已存在
	customParent := filepath.Join(base, "自定义父目录")
	if err := os.Mkdir(customParent, 0o755); err != nil {
		t.Fatal(err)
	}
	created3, err := CreateWorkspaceDirectory(hubDir, customParent, "科研项目")
	if err != nil {
		t.Fatalf("自选父目录创建失败: %v", err)
	}
	if filepath.Dir(created3) != mustRealPath(t, customParent) {
		t.Fatalf("自选父目录落点错误: %s", created3)
	}
	if _, err := CreateWorkspaceDirectory(hubDir, filepath.Join(base, "不存在的父目录"), "x"); err == nil {
		t.Fatal("父目录不存在必须报错")
	}

	// 非法名称
	for _, badName := range []string{"", "   ", ".", "..", "a/b", `a\b`, ".隐藏", ".", "..\n"} {
		if _, err := CreateWorkspaceDirectory(hubDir, "", badName); err == nil {
			t.Fatalf("非法文件夹名 %q 必须报错", badName)
		}
	}

	// 数据目录不存在
	if _, err := CreateWorkspaceDirectory(filepath.Join(base, "没有这个数据目录"), "", "x"); err == nil {
		t.Fatal("数据目录不存在时必须报错")
	}

	// workspaces 是符号链接时拒绝创建
	symHub := filepath.Join(base, "sym-hub")
	if err := os.MkdirAll(symHub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(base, filepath.Join(symHub, WorkspacesDirName)); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateWorkspaceDirectory(symHub, "", "外泄"); err == nil {
		t.Fatal("workspaces 为符号链接时必须拒绝创建")
	}
}

// TestShouldExcludeMountEntryBuildArtifacts 验证构建垃圾与日志文件的内置排除规则。
func TestShouldExcludeMountEntryBuildArtifacts(t *testing.T) {
	dirs := map[string]bool{
		"node_modules": true, "dist": true, "build": true, "target": true, "__pycache__": true,
		"Demo.app": true, ".git": true,
		"日记": false, "workspace": false, "builds": false,
	}
	for name, want := range dirs {
		if got := ShouldExcludeMountEntry(name, true, nil); got != want {
			t.Fatalf("目录 %q 排除结果错误: got %v want %v", name, got, want)
		}
	}
	files := map[string]bool{
		"build.log": true, "APP.LOG": true, "x.log": true,
		"build.json": false, "log.txt": false, "dist": false, "logo.png": false,
	}
	for name, want := range files {
		if got := ShouldExcludeMountEntry(name, false, nil); got != want {
			t.Fatalf("文件 %q 排除结果错误: got %v want %v", name, got, want)
		}
	}
	// 用户追加规则继续生效
	if !ShouldExcludeMountEntry("draft.tmp", false, []string{"*.tmp"}) {
		t.Fatal("额外 glob 规则应生效")
	}
}

// mustRealPath 返回路径的真实绝对路径，失败即终止测试。
func mustRealPath(t *testing.T, path string) string {
	t.Helper()
	real, err := EvalRealPath(path)
	if err != nil {
		t.Fatalf("解析真实路径失败 (%s): %v", path, err)
	}
	return real
}
