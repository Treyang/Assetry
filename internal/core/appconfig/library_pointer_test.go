package appconfig

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestDefaultLibraryPointerPathPointsToUserConfig 验证指针落在用户配置目录，绝不写进资产库目录。
func TestDefaultLibraryPointerPathPointsToUserConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	path, err := DefaultLibraryPointerPath()
	if err != nil {
		t.Fatalf("获取默认指针路径失败: %v", err)
	}
	wantSuffix := filepath.Join("assetry", "last-library.json")
	if !strings.HasSuffix(path, wantSuffix) {
		t.Fatalf("默认指针路径应以 %s 结尾: got %q", wantSuffix, path)
	}
	if !strings.HasPrefix(path, home) {
		t.Fatalf("默认指针路径应落在用户配置目录 %q 下: got %q", home, path)
	}
}

// TestLibraryPointerRoundTripAndPermissions 验证原子写入、权限与读取回合。
func TestLibraryPointerRoundTripAndPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "assetry")
	path := filepath.Join(dir, "last-library.json")
	root := filepath.Join(t.TempDir(), "library")
	now := time.UnixMilli(1764700000000)

	if err := SaveLibraryPointer(path, root, now); err != nil {
		t.Fatalf("保存指针失败: %v", err)
	}

	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("指针目录未创建: %v", err)
	}
	if got := dirInfo.Mode().Perm(); got != 0o700 {
		t.Fatalf("指针目录权限应为 0700: got %o", got)
	}
	fileInfo, err := os.Stat(path)
	if err != nil {
		t.Fatalf("指针文件未创建: %v", err)
	}
	if got := fileInfo.Mode().Perm(); got != 0o600 {
		t.Fatalf("指针文件权限应为 0600: got %o", got)
	}

	loaded, ok, err := LoadLibraryPointer(path)
	if err != nil || !ok {
		t.Fatalf("读取指针失败: ok=%v err=%v", ok, err)
	}
	if loaded != root {
		t.Fatalf("指针路径不符: got %q want %q", loaded, root)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var file libraryPointerFile
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatalf("指针内容不是合法 JSON: %v", err)
	}
	if file.Version != 1 || file.RootPath != root || file.SavedAt != now.UnixMilli() {
		t.Fatalf("指针落盘字段不符: %+v", file)
	}
	if strings.Contains(string(data), "items") || strings.Contains(string(data), "sqlite") {
		t.Fatalf("指针文件不得存库数据: %s", data)
	}

	// 同目录不得残留临时文件（原子写入必须清理干净）
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("原子写入后残留临时文件: %s", entry.Name())
		}
	}
}

// TestLibraryPointerMissingFileIsNotAnError 验证文件不存在返回 ("", false, nil)。
func TestLibraryPointerMissingFileIsNotAnError(t *testing.T) {
	root, ok, err := LoadLibraryPointer(filepath.Join(t.TempDir(), "last-library.json"))
	if err != nil || ok || root != "" {
		t.Fatalf("缺失指针应返回空且无错误: root=%q ok=%v err=%v", root, ok, err)
	}
}

// TestLibraryPointerCorruptFileKeptForDiagnosis 验证 JSON 损坏返回错误但绝不删除原文件。
func TestLibraryPointerCorruptFileKeptForDiagnosis(t *testing.T) {
	path := filepath.Join(t.TempDir(), "last-library.json")
	broken := []byte("{ this is not json")
	if err := os.WriteFile(path, broken, 0o600); err != nil {
		t.Fatal(err)
	}

	if _, ok, err := LoadLibraryPointer(path); err == nil || ok {
		t.Fatalf("损坏指针应返回错误: ok=%v err=%v", ok, err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("损坏指针文件不应被删除: %v", err)
	}
	if string(after) != string(broken) {
		t.Fatalf("损坏指针文件不应被改写: got %q", after)
	}
}

// TestLibraryPointerRejectsUnsupportedVersionAndEmptyRoot 验证版本与空路径校验。
func TestLibraryPointerRejectsUnsupportedVersionAndEmptyRoot(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		body string
	}{
		{name: "版本不受支持", body: `{"version":2,"root_path":"/tmp/x","saved_at":1}`},
		{name: "缺少库路径", body: `{"version":1,"root_path":"  ","saved_at":1}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "_")+".json")
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, ok, err := LoadLibraryPointer(path); err == nil || ok {
				t.Fatalf("非法指针应返回错误: ok=%v err=%v", ok, err)
			}
		})
	}
}

// TestSaveLibraryPointerOverwritesAtomically 验证连续保存只保留最后一条，且输入非法时不破坏旧文件。
func TestSaveLibraryPointerOverwritesAtomically(t *testing.T) {
	path := filepath.Join(t.TempDir(), "assetry", "last-library.json")
	first := filepath.Join(t.TempDir(), "first")
	second := filepath.Join(t.TempDir(), "second")
	if err := SaveLibraryPointer(path, first, time.UnixMilli(1)); err != nil {
		t.Fatal(err)
	}
	if err := SaveLibraryPointer(path, second, time.UnixMilli(2)); err != nil {
		t.Fatal(err)
	}
	root, ok, err := LoadLibraryPointer(path)
	if err != nil || !ok || root != second {
		t.Fatalf("覆盖保存后应读到最新路径: root=%q ok=%v err=%v", root, ok, err)
	}

	if err := SaveLibraryPointer(path, "   ", time.UnixMilli(3)); err == nil {
		t.Fatal("空库路径应被拒绝")
	}
	root, ok, err = LoadLibraryPointer(path)
	if err != nil || !ok || root != second {
		t.Fatalf("非法保存不得破坏旧指针: root=%q ok=%v err=%v", root, ok, err)
	}
	if err := SaveLibraryPointer("", second, time.UnixMilli(4)); err == nil {
		t.Fatal("空指针路径应被拒绝")
	}
}
