package ocrhelper

import (
	"os"
	"path/filepath"
	"testing"
)

// TestResolveOCRHelperPathDerivesProjectRootFromExecutable 验证从可执行文件位置推导项目根：
// 可执行文件在 <project>/bin/assetry 时，应能找到 <project>/ocr-helper/.build/debug/assetry-ocr-helper。
func TestResolveOCRHelperPathDerivesProjectRootFromExecutable(t *testing.T) {
	projectRoot := t.TempDir()
	exeDir := filepath.Join(projectRoot, "bin")
	if err := os.MkdirAll(exeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	exePath := filepath.Join(exeDir, "assetry")
	if err := os.WriteFile(exePath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	helperDir := filepath.Join(projectRoot, "ocr-helper", ".build", "debug")
	if err := os.MkdirAll(helperDir, 0o755); err != nil {
		t.Fatal(err)
	}
	helperPath := filepath.Join(helperDir, OCRHelperBinaryName)
	if err := os.WriteFile(helperPath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 同目录没有 Helper，开发路径（CWD 相对）也没有
	withOCRHelperLocations(t, exePath, filepath.Join(t.TempDir(), "dev-helper"))
	t.Setenv(OCRHelperEnvVar, "")

	got, err := ResolveOCRHelperPath()
	if err != nil {
		t.Fatalf("应从可执行文件推导项目根找到 Helper: %v", err)
	}
	if got != helperPath {
		t.Fatalf("应找到项目根下的 Helper: got %q want %q", got, helperPath)
	}
}

// TestResolveOCRHelperPathFallsBackToCWDWhenDerivedPathMissing 验证推导路径不存在时回落到 CWD 开发路径。
func TestResolveOCRHelperPathFallsBackToCWDWhenDerivedPathMissing(t *testing.T) {
	exeDir := t.TempDir()
	exePath := filepath.Join(exeDir, "assetry")
	if err := os.WriteFile(exePath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	cwdHelper := writeFakeHelper(t, "exit 0")
	withOCRHelperLocations(t, exePath, cwdHelper)
	t.Setenv(OCRHelperEnvVar, "")

	got, err := ResolveOCRHelperPath()
	if err != nil {
		t.Fatalf("推导路径不存在时应回落到 CWD 开发路径: %v", err)
	}
	if got != cwdHelper {
		t.Fatalf("应回落到 CWD 开发路径: got %q want %q", got, cwdHelper)
	}
}
