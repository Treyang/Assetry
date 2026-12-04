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

// OCRHelperResult 对应小型 Swift Apple Vision Helper 输出的标准 JSON 契约。
type OCRHelperResult struct {
	Status string `json:"status"` // "ready" | "no_text" | "error"
	Text   string `json:"text,omitempty"`
	Error  string `json:"error,omitempty"`
	Code   string `json:"code,omitempty"` // unsupported|decode_failed|timeout|io
}

// ocrHelperDefaultTimeout 是单次 Helper 调用的兜底超时：调用方 context 没带 deadline 时补上，
// 防止子进程卡住把主循环一起拖死（正常路径由 LibraryStore.OCRContext 提供 30 s）。
const ocrHelperDefaultTimeout = 30 * time.Second

// ocrHelperOutputExcerptRunes 限制错误信息里回显的 Helper 原始输出长度。
const ocrHelperOutputExcerptRunes = 200

// ocrHelperWaitDelay 限制超时杀进程后等待 stdout/stderr 管道关闭的时间：
// Helper 若自己派生了子进程并继续占用管道，不能让 Wait 无限拖下去。
const ocrHelperWaitDelay = 2 * time.Second

// SwiftOCRHelperClient 通过独立子进程调度 macOS 小型 Swift Vision OCR Helper，保持 Go 主程序零 CGO。
type SwiftOCRHelperClient struct {
	BinaryPath string
}

// 编译期守护：Swift 子进程实现必须满足 OCRClient 契约（零值可用，路径延迟到 ResolveOCRHelperPath 解析）。
var _ OCRClient = SwiftOCRHelperClient{}

// Run 实现 OCRClient：把 OCRRequest 序列化成 JSON 经 stdin 交给 Helper，读取 stdout 的一行 JSON。
// context 到期时由 exec.CommandContext 杀掉子进程，并按超时错误码返回；Helper 缺失、启动失败、
// 输出不是 JSON 一律返回 Status=error 的结果（绝不返回假 ready 正文）。
func (c SwiftOCRHelperClient) Run(ctx context.Context, req OCRRequest) (OCRHelperResult, error) {
	binaryPath := strings.TrimSpace(c.BinaryPath)
	if binaryPath == "" {
		resolved, err := ResolveOCRHelperPath()
		if err != nil {
			return OCRHelperResult{
				Status: "error",
				Code:   OCRCodeIO,
				Error:  fmt.Sprintf("未找到 OCR Helper，无法识别：%v", err),
			}, nil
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
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	runErr := cmd.Run()
	if ctxErr := ctx.Err(); ctxErr != nil {
		message := "OCR Helper 调用超时，子进程已终止"
		if errors.Is(ctxErr, context.Canceled) {
			message = "OCR Helper 调用已被取消，子进程已终止"
		}
		return OCRHelperResult{Status: "error", Code: OCRCodeTimeout, Error: message}, nil
	}

	parsed, parseErr := parseOCRHelperJSON(stdout.Bytes())

	if runErr == nil {
		if parseErr != nil {
			return OCRHelperResult{
				Status: "error",
				Code:   OCRCodeIO,
				Error:  fmt.Sprintf("OCR Helper 输出不是合法 JSON：%v；原始输出：%s", parseErr, helperOutputExcerpt(stdout.Bytes())),
			}, nil
		}
		return parsed, nil
	}

	// 子进程根本没跑起来（路径不存在、无执行权限等）：ProcessState 为空
	if cmd.ProcessState == nil {
		return OCRHelperResult{
			Status: "error",
			Code:   OCRCodeIO,
			Error:  fmt.Sprintf("无法启动 OCR Helper（%s）：%v", binaryPath, runErr),
		}, nil
	}

	exitCode := cmd.ProcessState.ExitCode()

	// 进程以 0 退出但 Run 仍报错：只可能是 WaitDelay 到期时输出管道仍被占用
	if exitCode == 0 {
		if parseErr == nil && parsed.Status != "" {
			return parsed, nil
		}
		return OCRHelperResult{
			Status: "error",
			Code:   OCRCodeIO,
			Error:  fmt.Sprintf("OCR Helper 已以 0 退出，但输出未按期结束（%v）", runErr),
		}, nil
	}

	// 退出码 1/2 时 stdout 里仍可能是一行合法 JSON（错误码在 JSON 里），必须解析出来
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
		// 非 0 退出码却报告成功状态：以退出码为准，不采信
		return OCRHelperResult{
			Status: "error",
			Code:   OCRCodeIO,
			Error:  fmt.Sprintf("OCR Helper 退出码 %d 却报告状态 %q，结果不采信", exitCode, parsed.Status),
		}, nil
	}

	return OCRHelperResult{
		Status: "error",
		Code:   OCRCodeIO,
		Error:  helperFailureDetail(exitCode, stderr.Bytes(), stdout.Bytes()),
	}, nil
}

// RecognizeImage 保留旧的按路径识图入口，内部转为标准 Run 调用。
func (c SwiftOCRHelperClient) RecognizeImage(ctx context.Context, imagePath string) (OCRHelperResult, error) {
	return c.Run(ctx, OCRRequest{Op: OCROpOCR, Path: imagePath})
}

// parseOCRHelperJSON 解析 stdout 的一行 JSON 结果；空输出、非 JSON 对象或缺 status 都算解析失败。
func parseOCRHelperJSON(raw []byte) (OCRHelperResult, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return OCRHelperResult{}, errors.New("stdout 为空")
	}
	if trimmed[0] != '{' {
		return OCRHelperResult{}, fmt.Errorf("stdout 不是 JSON 对象")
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

// helperFailureDetail 组装「退出码 + Helper 说明（优先 stderr，其次 stdout）」的中文错误描述。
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

// helperOutputExcerpt 截取处理后的原始输出，避免把整段噪音塞进数据库错误字段。
func helperOutputExcerpt(raw []byte) string {
	return truncateRunes(strings.TrimSpace(string(raw)), ocrHelperOutputExcerptRunes)
}

func truncateRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	return string(r[:maxRunes]) + "…"
}
