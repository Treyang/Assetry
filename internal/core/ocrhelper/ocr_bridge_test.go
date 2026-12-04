package ocrhelper

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeFakeHelper 在临时目录里写一个可执行的假 Helper 脚本，返回其绝对路径。
// 脚本内容由调用方给出（不含 shebang），统一用 /bin/sh 执行。
func writeFakeHelper(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), OCRHelperBinaryName)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatalf("写入假 Helper 失败: %v", err)
	}
	return path
}

// TestS4BridgeSendsRequestJSONOnStdin 验证请求经 stdin 传入（JSON key 与协议一致）且成功结果被解析。
func TestS4BridgeSendsRequestJSONOnStdin(t *testing.T) {
	capturePath := filepath.Join(t.TempDir(), "stdin.json")
	helper := writeFakeHelper(t, `cat > "`+capturePath+`"
printf '%s\n' '{"status":"ready","text":"图里写着：本地优先"}'
exit 0`)

	const imagePath = "/tmp/测试 图.png"
	res, err := (SwiftOCRHelperClient{BinaryPath: helper}).Run(context.Background(), OCRRequest{Op: OCROpOCR, Path: imagePath})
	if err != nil {
		t.Fatalf("Run 不应返回 Go 错误: %v", err)
	}
	if res.Status != "ready" || res.Text != "图里写着：本地优先" {
		t.Fatalf("成功结果解析错误: %+v", res)
	}

	raw, err := os.ReadFile(capturePath)
	if err != nil {
		t.Fatalf("假 Helper 未捕获到 stdin: %v", err)
	}
	var got OCRRequest
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("stdin 不是合法 JSON: %v（原始: %s）", err, raw)
	}
	if got.Op != OCROpOCR || got.Path != imagePath {
		t.Fatalf("stdin 请求字段不符: %+v", got)
	}
	if bytes.Contains(raw, []byte(`"out"`)) {
		t.Fatalf("ocr 请求不应带 out 字段: %s", raw)
	}
}

// TestS4BridgeParsesErrorCodeFromStdoutOnExitOne 验证退出码 1 时仍解析 stdout 里的错误码（旧实现会直接丢输出）。
func TestS4BridgeParsesErrorCodeFromStdoutOnExitOne(t *testing.T) {
	helper := writeFakeHelper(t, `cat > /dev/null
printf '%s\n' '{"status":"error","code":"decode_failed","error":"无法解码图片内容"}'
exit 1`)

	res, err := (SwiftOCRHelperClient{BinaryPath: helper}).Run(context.Background(), OCRRequest{Op: OCROpOCR, Path: "/tmp/bad.png"})
	if err != nil {
		t.Fatalf("退出码 1 应返回带错误码的结果，而不是 Go 错误: %v", err)
	}
	if res.Status != "error" || res.Code != OCRCodeDecodeFailed {
		t.Fatalf("退出码 1 时未解析出错误码: %+v", res)
	}
	if !strings.Contains(res.Error, "无法解码图片内容") {
		t.Fatalf("错误说明丢失: %q", res.Error)
	}
	if res.Text != "" {
		t.Fatalf("失败结果不得携带正文: %q", res.Text)
	}
}

// TestS4BridgeTreatsNonJSONOutputAsIOFailure 验证非 JSON 输出按 io 失败处理，绝不当成正文。
func TestS4BridgeTreatsNonJSONOutputAsIOFailure(t *testing.T) {
	helper := writeFakeHelper(t, `cat > /dev/null
printf '%s\n' '识别失败：这行不是 JSON'
exit 0`)

	res, err := (SwiftOCRHelperClient{BinaryPath: helper}).Run(context.Background(), OCRRequest{Op: OCROpOCR, Path: "/tmp/x.png"})
	if err != nil {
		t.Fatalf("非 JSON 输出应返回失败结果而不是 Go 错误: %v", err)
	}
	if res.Status != "error" || res.Code != OCRCodeIO {
		t.Fatalf("非 JSON 输出应为 io 失败: %+v", res)
	}
	if !strings.Contains(res.Error, "不是合法 JSON") {
		t.Fatalf("错误说明应点明输出不是 JSON: %q", res.Error)
	}
	if res.Text != "" {
		t.Fatalf("非 JSON 输出绝不能当成正文: %q", res.Text)
	}
}

// TestS4BridgeKillsHelperOnTimeout 验证超时会杀子进程并按 timeout 失败返回，且不会无限等待。
func TestS4BridgeKillsHelperOnTimeout(t *testing.T) {
	helper := writeFakeHelper(t, `cat > /dev/null
exec sleep 10`)

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	res, err := (SwiftOCRHelperClient{BinaryPath: helper}).Run(ctx, OCRRequest{Op: OCROpOCR, Path: "/tmp/slow.png"})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("超时应返回带错误码的结果: %v", err)
	}
	if res.Status != "error" || res.Code != OCRCodeTimeout {
		t.Fatalf("超时应返回 timeout 错误码: %+v", res)
	}
	if res.Text != "" {
		t.Fatalf("超时结果不得携带正文: %q", res.Text)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("超时后子进程应立即被杀掉，实际耗时 %s", elapsed)
	}
}

// TestS4BridgeMissingBinaryIsIOFailure 验证配置的 Helper 路径不存在时按 io 失败。
func TestS4BridgeMissingBinaryIsIOFailure(t *testing.T) {
	missing := filepath.Join(t.TempDir(), OCRHelperBinaryName)
	res, err := (SwiftOCRHelperClient{BinaryPath: missing}).Run(context.Background(), OCRRequest{Op: OCROpOCR, Path: "/tmp/x.png"})
	if err != nil {
		t.Fatalf("启动失败应返回失败结果而不是 Go 错误: %v", err)
	}
	if res.Status != "error" || res.Code != OCRCodeIO {
		t.Fatalf("Helper 缺失应为 io 失败: %+v", res)
	}
	if !strings.Contains(res.Error, "无法启动 OCR Helper") || !strings.Contains(res.Error, missing) {
		t.Fatalf("错误说明应含失败原因与路径: %q", res.Error)
	}
}

// TestS4BridgeUsageExitCodeIsIOFailure 验证退出码 2（用法错误）按 io 失败处理。
func TestS4BridgeUsageExitCodeIsIOFailure(t *testing.T) {
	helper := writeFakeHelper(t, `cat > /dev/null
exit 2`)
	res, err := (SwiftOCRHelperClient{BinaryPath: helper}).Run(context.Background(), OCRRequest{Op: OCROpOCR, Path: "/tmp/x.png"})
	if err != nil {
		t.Fatalf("退出码 2 应返回失败结果: %v", err)
	}
	if res.Status != "error" || res.Code != OCRCodeIO {
		t.Fatalf("退出码 2 应为 io 失败: %+v", res)
	}
	if !strings.Contains(res.Error, "用法错误") {
		t.Fatalf("错误说明应点明用法错误: %q", res.Error)
	}
}

// TestS4BridgeUnresolvedHelperIsIOFailure 验证未配置路径时走 ResolveOCRHelperPath，解析失败按 io 失败。
func TestS4BridgeUnresolvedHelperIsIOFailure(t *testing.T) {
	t.Setenv(OCRHelperEnvVar, filepath.Join(t.TempDir(), "missing-ocr-helper"))
	res, err := (SwiftOCRHelperClient{}).Run(context.Background(), OCRRequest{Op: OCROpOCR, Path: "/tmp/x.png"})
	if err != nil {
		t.Fatalf("Helper 未解析成功应返回失败结果: %v", err)
	}
	if res.Status != "error" || res.Code != OCRCodeIO {
		t.Fatalf("Helper 未找到应为 io 失败: %+v", res)
	}
	if !strings.Contains(res.Error, "未找到 OCR Helper") {
		t.Fatalf("错误说明应点明未找到 Helper: %q", res.Error)
	}
}

// TestS4BridgeRecognizeImageStillWorks 验证保留的旧入口内部转调标准 Run（stdin JSON 协议）。
func TestS4BridgeRecognizeImageStillWorks(t *testing.T) {
	capturePath := filepath.Join(t.TempDir(), "stdin.json")
	helper := writeFakeHelper(t, `cat > "`+capturePath+`"
printf '%s\n' '{"status":"no_text"}'
exit 0`)

	res, err := (SwiftOCRHelperClient{BinaryPath: helper}).RecognizeImage(context.Background(), "/tmp/blank.png")
	if err != nil {
		t.Fatalf("RecognizeImage 失败: %v", err)
	}
	if res.Status != "no_text" || res.Text != "" {
		t.Fatalf("无字结果不符: %+v", res)
	}
	raw, err := os.ReadFile(capturePath)
	if err != nil {
		t.Fatalf("未捕获 stdin: %v", err)
	}
	var got OCRRequest
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("stdin 不是合法 JSON: %v", err)
	}
	if got.Op != OCROpOCR || got.Path != "/tmp/blank.png" {
		t.Fatalf("旧入口应转成标准 ocr 请求: %+v", got)
	}
}
