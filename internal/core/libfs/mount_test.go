package libfs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrepareHubStructureCreatesLayoutAndRejectsSymlinkEscape(t *testing.T) {
	hubRoot := filepath.Join(t.TempDir(), "assetry-hub")
	loc := NewLibraryLocation(hubRoot)
	if err := PrepareHubStructure(loc); err != nil {
		t.Fatalf("初始化数据目录失败: %v", err)
	}
	for _, mustDir := range []string{
		loc.MetaDirPath(),
		loc.ThumbsDirPath(),
		loc.BackupsDirPath(),
		loc.TmpDirPath(),
		loc.FilesDirPath(),
		loc.ScreenshotsDirPath(),
		loc.CollectionsMediaDirPath(),
	} {
		info, err := os.Stat(mustDir)
		if err != nil || !info.IsDir() {
			t.Fatalf("缺少预期目录 %s (err=%v)", mustDir, err)
		}
	}

	// 旧「收件箱」目录不再由初始化创建，只保留常量供旧库定位与迁移使用
	if _, err := os.Stat(loc.InboxDirPath()); !os.IsNotExist(err) {
		t.Fatalf("初始化不应再创建旧「收件箱」目录: %v", err)
	}

	// 符号链接逃逸到数据目录外时必须拒绝
	outside := t.TempDir()
	badRoot := filepath.Join(t.TempDir(), "bad-hub")
	if err := os.MkdirAll(badRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(badRoot, FilesDirName)); err != nil {
		t.Fatal(err)
	}
	if err := PrepareHubStructure(NewLibraryLocation(badRoot)); err == nil {
		t.Fatalf("「全部」直接目录为符号链接逃逸时必须拒绝初始化")
	}
}

func TestValidateMountCandidateRejectsSystemAndNestedPaths(t *testing.T) {
	base := t.TempDir()
	dataDir := filepath.Join(base, "assetry-data")
	if err := PrepareHubStructure(NewLibraryLocation(dataDir)); err != nil {
		t.Fatal(err)
	}
	mountA := filepath.Join(base, "diary")
	mountAChild := filepath.Join(mountA, "2026")
	mountB := filepath.Join(base, "research")
	for _, dir := range []string{mountA, mountAChild, mountB} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// 合法目录应通过
	res, err := ValidateMountCandidate(mountA, dataDir, nil)
	if err != nil {
		t.Fatalf("合法目录挂载被误拒: %v", err)
	}
	if res.DisplayName != "diary" || !res.Writable {
		t.Fatalf("挂载校验返回字段异常: %+v", res)
	}

	// 系统根目录与用户家目录必须拒绝
	if _, err := ValidateMountCandidate("/", dataDir, nil); err == nil {
		t.Fatalf("挂载根目录 / 必须被拒绝")
	}
	if home, hErr := os.UserHomeDir(); hErr == nil && home != "" {
		if _, err := ValidateMountCandidate(home, dataDir, nil); err == nil {
			t.Fatalf("直接挂载用户家目录必须被拒绝")
		}
	}

	// 与数据目录重合、父目录或子目录必须拒绝
	if _, err := ValidateMountCandidate(dataDir, dataDir, nil); err == nil {
		t.Fatalf("挂载数据目录本身必须被拒绝")
	}
	if _, err := ValidateMountCandidate(filepath.Join(dataDir, FilesDirName), dataDir, nil); err == nil {
		t.Fatalf("重复挂载「全部」兜底目录 files/ 必须被拒绝")
	}
	if _, err := ValidateMountCandidate(base, dataDir, nil); err == nil {
		t.Fatalf("挂载数据目录父目录必须被拒绝")
	}

	// 与已有挂载重复、子目录或父目录嵌套必须拒绝
	if _, err := ValidateMountCandidate(mountA, dataDir, []string{res.RealRootPath}); err == nil {
		t.Fatalf("重复挂载同一目录必须被拒绝")
	}
	if _, err := ValidateMountCandidate(mountAChild, dataDir, []string{res.RealRootPath}); err == nil {
		t.Fatalf("挂载已有目录的子目录必须被拒绝")
	}

	// 经符号链接指向同一目录也必须被拦住
	symlinkToA := filepath.Join(base, "diary-link")
	if err := os.Symlink(mountA, symlinkToA); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateMountCandidate(symlinkToA, dataDir, []string{res.RealRootPath}); err == nil {
		t.Fatalf("经符号链接重复挂载必须被拒绝")
	}

	// 平级独立目录 mountB 必须通过
	if _, err := ValidateMountCandidate(mountB, dataDir, []string{res.RealRootPath}); err != nil {
		t.Fatalf("独立平级目录 mountB 应允许挂载，实际失败: %v", err)
	}
}

func TestShouldExcludeMountEntry(t *testing.T) {
	cases := []struct {
		name  string
		isDir bool
		extra []string
		want  bool
	}{
		{".git", true, nil, true},
		{".assetry", true, nil, true},
		{".DS_Store", false, nil, true},
		{".assetry-write-probe-123", false, nil, true},
		{"node_modules", true, nil, true},
		{"Demo.app", true, nil, true},
		{"Photos Library.photoslibrary", true, nil, true},
		{"2026-12-06.md", false, nil, false},
		{"notes", true, nil, false},
		{"draft.tmp", false, []string{"*.tmp"}, true},
	}
	for _, tc := range cases {
		if got := ShouldExcludeMountEntry(tc.name, tc.isDir, tc.extra); got != tc.want {
			t.Errorf("ShouldExcludeMountEntry(%q, isDir=%v, %v) = %v, want %v", tc.name, tc.isDir, tc.extra, got, tc.want)
		}
	}
}
