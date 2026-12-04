package ocrhelper

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// withOCRHelperLocations 临时替换 Helper 定位用的包级脚手架（可执行文件位置与开发路径），测试结束还原。
func withOCRHelperLocations(t *testing.T, exePath, devPath string) {
	t.Helper()
	oldExe := ocrHelperExecutableFn
	oldDev := ocrHelperDevPath
	t.Cleanup(func() {
		ocrHelperExecutableFn = oldExe
		ocrHelperDevPath = oldDev
	})
	ocrHelperExecutableFn = func() (string, error) { return exePath, nil }
	ocrHelperDevPath = devPath
}

// TestS4ResolveOCRHelperPathPrefersEnvVar 验证环境变量优先于同目录与开发路径。
func TestS4ResolveOCRHelperPathPrefersEnvVar(t *testing.T) {
	envHelper := writeFakeHelper(t, "exit 0")
	withOCRHelperLocations(t, filepath.Join(t.TempDir(), "assetry"), filepath.Join(t.TempDir(), "dev-helper"))
	t.Setenv(OCRHelperEnvVar, envHelper)

	got, err := ResolveOCRHelperPath()
	if err != nil {
		t.Fatalf("环境变量指向可用 Helper 时应解析成功: %v", err)
	}
	if got != envHelper {
		t.Fatalf("环境变量应最优先: got %q want %q", got, envHelper)
	}
}

// TestS4ResolveOCRHelperPathRejectsBadEnvVar 验证环境变量配置错误时直接报错，不静默回落到别的路径。
func TestS4ResolveOCRHelperPathRejectsBadEnvVar(t *testing.T) {
	fallbackHelper := filepath.Join(t.TempDir(), OCRHelperBinaryName)
	if err := os.WriteFile(fallbackHelper, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("写入备用 Helper 失败: %v", err)
	}
	withOCRHelperLocations(t, fallbackHelper, fallbackHelper)

	missing := filepath.Join(t.TempDir(), "不存在的-helper")
	t.Setenv(OCRHelperEnvVar, missing)
	_, err := ResolveOCRHelperPath()
	if err == nil {
		t.Fatalf("环境变量指向不存在的文件时应报错")
	}
	if !strings.Contains(err.Error(), OCRHelperEnvVar) || !strings.Contains(err.Error(), missing) {
		t.Fatalf("错误应点明环境变量与路径: %v", err)
	}
}

// TestS4ResolveOCRHelperPathRejectsNonExecutable 验证没有可执行权限的文件不算可用 Helper。
func TestS4ResolveOCRHelperPathRejectsNonExecutable(t *testing.T) {
	notExecutable := filepath.Join(t.TempDir(), OCRHelperBinaryName)
	if err := os.WriteFile(notExecutable, []byte("#!/bin/sh\nexit 0\n"), 0o644); err != nil {
		t.Fatalf("写入不可执行文件失败: %v", err)
	}
	withOCRHelperLocations(t, filepath.Join(t.TempDir(), "assetry"), filepath.Join(t.TempDir(), "dev-helper"))
	t.Setenv(OCRHelperEnvVar, notExecutable)

	_, err := ResolveOCRHelperPath()
	if err == nil {
		t.Fatalf("没有可执行权限的文件不应被当成 Helper")
	}
	if !strings.Contains(err.Error(), "可执行") {
		t.Fatalf("错误应点明可执行权限问题: %v", err)
	}
}

// TestS4ResolveOCRHelperPathRejectsDirectory 验证同名目录不算 Helper。
func TestS4ResolveOCRHelperPathRejectsDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), OCRHelperBinaryName)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatalf("创建同名目录失败: %v", err)
	}
	withOCRHelperLocations(t, filepath.Join(t.TempDir(), "assetry"), filepath.Join(t.TempDir(), "dev-helper"))
	t.Setenv(OCRHelperEnvVar, dir)

	_, err := ResolveOCRHelperPath()
	if err == nil {
		t.Fatalf("目录不应被当成 Helper")
	}
	if !strings.Contains(err.Error(), "不是普通文件") {
		t.Fatalf("错误应点明不是普通文件: %v", err)
	}
}

// TestS4ResolveOCRHelperPathFallsBackToExecutableDir 验证未设环境变量时用可执行文件同目录。
func TestS4ResolveOCRHelperPathFallsBackToExecutableDir(t *testing.T) {
	exeDir := t.TempDir()
	sibling := filepath.Join(exeDir, OCRHelperBinaryName)
	if err := os.WriteFile(sibling, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("写入同目录 Helper 失败: %v", err)
	}
	withOCRHelperLocations(t, filepath.Join(exeDir, "assetry"), filepath.Join(t.TempDir(), "dev-helper"))
	t.Setenv(OCRHelperEnvVar, "")

	got, err := ResolveOCRHelperPath()
	if err != nil {
		t.Fatalf("同目录有 Helper 时应解析成功: %v", err)
	}
	if got != sibling {
		t.Fatalf("应回落到可执行文件同目录: got %q want %q", got, sibling)
	}
}

// TestS4ResolveOCRHelperPathFallsBackToDevPath 验证未设环境变量且同目录没有时用开发路径。
func TestS4ResolveOCRHelperPathFallsBackToDevPath(t *testing.T) {
	devHelper := writeFakeHelper(t, "exit 0")
	withOCRHelperLocations(t, filepath.Join(t.TempDir(), "assetry"), devHelper)
	t.Setenv(OCRHelperEnvVar, "")

	got, err := ResolveOCRHelperPath()
	if err != nil {
		t.Fatalf("开发路径有 Helper 时应解析成功: %v", err)
	}
	if got != devHelper {
		t.Fatalf("应回落到开发路径: got %q want %q", got, devHelper)
	}
}

// TestS4ResolveOCRHelperPathReportsAllCandidates 验证都找不到时给出明确错误并列出尝试过的路径。
func TestS4ResolveOCRHelperPathReportsAllCandidates(t *testing.T) {
	exeDir := t.TempDir()
	devPath := filepath.Join(t.TempDir(), "ocr-helper", ".build", "debug", OCRHelperBinaryName)
	withOCRHelperLocations(t, filepath.Join(exeDir, "assetry"), devPath)
	t.Setenv(OCRHelperEnvVar, "")

	_, err := ResolveOCRHelperPath()
	if err == nil {
		t.Fatalf("三处都没有 Helper 时应报错")
	}
	msg := err.Error()
	if !strings.Contains(msg, OCRHelperBinaryName) || !strings.Contains(msg, OCRHelperEnvVar) {
		t.Fatalf("错误应说明找的是什么、可用环境变量覆盖: %v", err)
	}
	if !strings.Contains(msg, filepath.Join(exeDir, OCRHelperBinaryName)) {
		t.Fatalf("错误应列出可执行文件同目录候选: %v", err)
	}
	if !strings.Contains(msg, devPath) {
		t.Fatalf("错误应列出开发路径候选: %v", err)
	}
}
