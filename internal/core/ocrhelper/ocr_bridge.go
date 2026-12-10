package ocrhelper

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"
)

type OCRHelperResult struct {
	Status string `json:"status"`
	Text   string `json:"text,omitempty"`
	Error  string `json:"error,omitempty"`
	Code   string `json:"code,omitempty"`
	ID     uint64 `json:"id,omitempty"`    // 常驻模式回带请求关联 ID；单次模式缺省
	Proto  int    `json:"proto,omitempty"` // 仅握手行携带，常驻协议版本（2）
	PID    int    `json:"pid,omitempty"`   // 仅握手行携带，Helper 进程号
	// 以下三字段仅 embed 成功响应携带（非 embed 响应省略）：L2 归一化向量、维度与模型键。
	Vector   []float32 `json:"vector,omitempty"`
	Dim      int       `json:"dim,omitempty"`
	ModelKey string    `json:"model_key,omitempty"`
}

const (
	ocrHelperDefaultTimeout     = 30 * time.Second
	ocrHelperOutputExcerptRunes = 200
	ocrHelperWaitDelay          = 2 * time.Second
)

// SwiftOCRHelperClient 通过独立子进程调度 macOS Swift Apple Vision Helper，保持零 CGO。
type SwiftOCRHelperClient struct{ BinaryPath string }

var _ OCRClient = SwiftOCRHelperClient{}

func errResult(code, msg string) OCRHelperResult {
	return OCRHelperResult{Status: "error", Code: code, Error: msg}
}

func (c SwiftOCRHelperClient) Run(ctx context.Context, req OCRRequest) (OCRHelperResult, error) {
	binaryPath := strings.TrimSpace(c.BinaryPath)
	if binaryPath == "" {
		resolved, err := ResolveOCRHelperPath()
		if err != nil {
			return errResult(OCRCodeIO, fmt.Sprintf("未找到 OCR Helper，无法识别：%v", err)), nil
		}
		binaryPath = resolved
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, ocrHelperDefaultTimeout)
		defer cancel()
	}
	if req.Op == "" {
		req.Op = OCROpOCR
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return OCRHelperResult{}, fmt.Errorf("序列化 OCR 请求失败: %w", err)
	}

	cmd := exec.CommandContext(ctx, binaryPath)
	cmd.Stdin = bytes.NewReader(payload)
	cmd.WaitDelay = ocrHelperWaitDelay
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	runErr := cmd.Run()
	if ctxErr := ctx.Err(); ctxErr != nil {
		msg := "OCR Helper 调用超时，子进程已终止"
		if errors.Is(ctxErr, context.Canceled) {
			msg = "OCR Helper 调用已被取消，子进程已终止"
		}
		return errResult(OCRCodeTimeout, msg), nil
	}

	parsed, parseErr := parseOCRHelperJSON(stdout.Bytes())
	if runErr == nil {
		if parseErr != nil {
			return errResult(OCRCodeIO, fmt.Sprintf("OCR Helper 输出不是合法 JSON：%v；原始输出：%s", parseErr, helperOutputExcerpt(stdout.Bytes()))), nil
		}
		return parsed, nil
	}
	if cmd.ProcessState == nil {
		return errResult(OCRCodeIO, fmt.Sprintf("无法启动 OCR Helper（%s）：%v", binaryPath, runErr)), nil
	}
	exitCode := cmd.ProcessState.ExitCode()
	if exitCode == 0 {
		if parseErr == nil && parsed.Status != "" {
			return parsed, nil
		}
		return errResult(OCRCodeIO, fmt.Sprintf("OCR Helper 已以 0 退出，但输出未按期结束（%v）", runErr)), nil
	}
	if parseErr == nil && parsed.Status != "" {
		if parsed.Status == "error" {
			if parsed.Code == "" {
				parsed.Code = OCRCodeIO
			}
			if strings.TrimSpace(parsed.Error) == "" {
				parsed.Error = helperFailureDetail(exitCode, stderr.Bytes(), stdout.Bytes())
			}
			return parsed, nil
		}
		return errResult(OCRCodeIO, fmt.Sprintf("OCR Helper 退出码 %d 却报告状态 %q，结果不采信", exitCode, parsed.Status)), nil
	}
	return errResult(OCRCodeIO, helperFailureDetail(exitCode, stderr.Bytes(), stdout.Bytes())), nil
}

func (c SwiftOCRHelperClient) RecognizeImage(ctx context.Context, imagePath string) (OCRHelperResult, error) {
	return c.Run(ctx, OCRRequest{Op: OCROpOCR, Path: imagePath})
}

func parseOCRHelperJSON(raw []byte) (OCRHelperResult, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return OCRHelperResult{}, errors.New("stdout 为空")
	}
	if trimmed[0] != '{' {
		return OCRHelperResult{}, errors.New("stdout 不是 JSON 对象")
	}
	var res OCRHelperResult
	if err := json.Unmarshal(trimmed, &res); err != nil {
		return OCRHelperResult{}, err
	}
	if strings.TrimSpace(res.Status) == "" {
		return OCRHelperResult{}, errors.New("JSON 缺少 status 字段")
	}
	return res, nil
}

func helperFailureDetail(exitCode int, stderrBytes, stdoutBytes []byte) string {
	prefix := fmt.Sprintf("OCR Helper 调用失败（退出码 %d）", exitCode)
	switch exitCode {
	case 2:
		prefix = "OCR Helper 用法错误（退出码 2，说明 Go 侧请求不合约定的 stdin JSON）"
	case -1:
		prefix = "OCR Helper 被信号终止，未返回退出码"
	}
	detail := strings.TrimSpace(string(stderrBytes))
	if detail == "" {
		detail = strings.TrimSpace(helperOutputExcerpt(stdoutBytes))
	}
	if detail == "" {
		return prefix
	}
	return prefix + "：" + truncateRunes(detail, ocrHelperOutputExcerptRunes)
}

func helperOutputExcerpt(raw []byte) string {
	return truncateRunes(strings.TrimSpace(string(raw)), ocrHelperOutputExcerptRunes)
}

func truncateRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	return string([]rune(s)[:maxRunes]) + "…"
}
