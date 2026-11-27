package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestS2PrepareLibraryStructureRefusesSymlinkedMetaDir 验证 `.assetry` 是符号链接时
// 直接报错，库外一个目录都不建。
func TestS2PrepareLibraryStructureRefusesSymlinkedMetaDir(t *testing.T) {
	root := filepath.Join(t.TempDir(), "库")
	outside := filepath.Join(t.TempDir(), "库外")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, MetaDirName)); err != nil {
		t.Fatalf("创建符号链接失败: %v", err)
	}

	err := PrepareLibraryStructure(NewLibraryLocation(root))
	if err == nil {
		t.Fatal(".assetry 是符号链接时必须拒绝初始化")
	}
	if !strings.Contains(err.Error(), "符号链接") {
		t.Fatalf("错误信息应说明是符号链接: %v", err)
	}
	assertDirEmpty(t, outside, "库外目录")
	if _, statErr := os.Lstat(filepath.Join(root, "files")); !os.IsNotExist(statErr) {
		t.Fatalf("拒绝时不应在库内建出 files 目录: %v", statErr)
	}
}

// TestS2PrepareLibraryStructureRefusesSymlinkedMetaSubdir 验证 `.assetry` 本身正常、
// 但子目录（thumbs）指向库外时同样拒绝，且库外目录不多出任何东西。
func TestS2PrepareLibraryStructureRefusesSymlinkedMetaSubdir(t *testing.T) {
	root := filepath.Join(t.TempDir(), "库")
	outside := filepath.Join(t.TempDir(), "库外")
	if err := os.MkdirAll(filepath.Join(root, MetaDirName), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, MetaDirName, "thumbs")); err != nil {
		t.Fatalf("创建符号链接失败: %v", err)
	}

	err := PrepareLibraryStructure(NewLibraryLocation(root))
	if err == nil {
		t.Fatal("thumbs 是符号链接时必须拒绝初始化")
	}
	assertDirEmpty(t, outside, "库外目录")
}

// TestS2PrepareLibraryStructureAllowsSymlinkedRoot 验证库根本身经过符号链接
// （如 /var 指向 /private/var）照常允许初始化。
func TestS2PrepareLibraryStructureAllowsSymlinkedRoot(t *testing.T) {
	realRoot := filepath.Join(t.TempDir(), "真实库")
	if err := os.MkdirAll(realRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	linkRoot := filepath.Join(t.TempDir(), "库符号链接")
	if err := os.Symlink(realRoot, linkRoot); err != nil {
		t.Fatalf("创建库根符号链接失败: %v", err)
	}

	loc := NewLibraryLocation(linkRoot)
	if err := PrepareLibraryStructure(loc); err != nil {
		t.Fatalf("库根经符号链接应允许初始化: %v", err)
	}
	for _, dir := range []string{"files", ".assetry", ".assetry/thumbs", ".assetry/backups", ".assetry/tmp"} {
		if _, err := os.Stat(filepath.Join(realRoot, filepath.FromSlash(dir))); err != nil {
			t.Fatalf("真实库内缺少目录 %s: %v", dir, err)
		}
	}
}

// assertDirEmpty 断言目录里没有任何条目（用于确认「库外一个目录都没多出来」）。
func assertDirEmpty(t *testing.T, dir, label string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取%s失败: %v", label, err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		t.Fatalf("%s不应多出任何条目，实际有: %v", label, names)
	}
}
