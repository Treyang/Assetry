package ocrhelper

import (
	"bytes"
	"cmp"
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
	Status   string    `json:"status"`
	Text     string    `json:"text,omitempty"`
	Error    string    `json:"error,omitempty"`
	Code     string    `json:"code,omitempty"`
	ID       uint64    `json:"id,omitempty"`
	Proto    int       `json:"proto,omitempty"`
	PID      int       `json:"pid,omitempty"`
	Vector   []float32 `json:"vector,omitempty"`
	Dim      int       `json:"dim,omitempty"`
	ModelKey string    `json:"model_key,omitempty"`
}

const ocrHelperDefaultTimeout, ocrHelperOutputExcerptRunes, ocrHelperWaitDelay = 30 * time.Second, 200, 2 * time.Second

type SwiftOCRHelperClient struct{ BinaryPath string }

var _ OCRClient = SwiftOCRHelperClient{}

func errResult(code, msg string) OCRHelperResult {
	return OCRHelperResult{Status: "error", Code: code, Error: msg}
}
func (c SwiftOCRHelperClient) RecognizeImage(ctx context.Context, p string) (OCRHelperResult, error) {
	return c.Run(ctx, OCRRequest{Op: OCROpOCR, Path: p})
}
func (c SwiftOCRHelperClient) Run(ctx context.Context, req OCRRequest) (OCRHelperResult, error) {
	bp := strings.TrimSpace(c.BinaryPath)
	if bp == "" {
		var err error
		if bp, err = ResolveOCRHelperPath(); err != nil {
			return errResult(OCRCodeIO, fmt.Sprintf("未找到 OCR Helper，无法识别：%v", err)), nil
		}
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, ocrHelperDefaultTimeout)
		defer cancel()
	}
	req.Op = cmp.Or(req.Op, OCROpOCR)
	payload, err := json.Marshal(req)
	if err != nil {
		return OCRHelperResult{}, fmt.Errorf("序列化 OCR 请求失败: %w", err)
	}
	cmd := exec.CommandContext(ctx, bp)
	var stdout, stderr bytes.Buffer
	cmd.Stdin, cmd.WaitDelay, cmd.Stdout, cmd.Stderr = bytes.NewReader(payload), ocrHelperWaitDelay, &stdout, &stderr
	runErr := cmd.Run()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return errResult(OCRCodeTimeout, pick(errors.Is(ctxErr, context.Canceled), "OCR Helper 调用已被取消，子进程已终止", "OCR Helper 调用超时，子进程已终止")), nil
	}
	parsed, parseErr := parseOCRHelperJSON(stdout.Bytes())
	if runErr == nil {
		if parseErr != nil {
			return errResult(OCRCodeIO, fmt.Sprintf("OCR Helper 输出不是合法 JSON：%v；原始输出：%s", parseErr, helperOutputExcerpt(stdout.Bytes()))), nil
		}
		return parsed, nil
	}
	if cmd.ProcessState == nil {
		return errResult(OCRCodeIO, fmt.Sprintf("无法启动 OCR Helper（%s）：%v", bp, runErr)), nil
	}
	ec := cmd.ProcessState.ExitCode()
	if ec == 0 {
		return pick(parseErr == nil && parsed.Status != "", parsed, errResult(OCRCodeIO, fmt.Sprintf("OCR Helper 已以 0 退出，但输出未按期结束（%v）", runErr))), nil
	}
	if parseErr == nil && parsed.Status != "" {
		if parsed.Status != "error" {
			return errResult(OCRCodeIO, fmt.Sprintf("OCR Helper 退出码 %d 却报告状态 %q，结果不采信", ec, parsed.Status)), nil
		}
		parsed.Code, parsed.Error = cmp.Or(parsed.Code, OCRCodeIO), cmp.Or(strings.TrimSpace(parsed.Error), helperFailureDetail(ec, stderr.Bytes(), stdout.Bytes()))
		return parsed, nil
	}
	return errResult(OCRCodeIO, helperFailureDetail(ec, stderr.Bytes(), stdout.Bytes())), nil
}
func parseOCRHelperJSON(raw []byte) (OCRHelperResult, error) {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || t[0] != '{' {
		return OCRHelperResult{}, errors.New(pick(len(t) == 0, "stdout 为空", "stdout 不是 JSON 对象"))
	}
	var res OCRHelperResult
	if err := json.Unmarshal(t, &res); err != nil {
		return OCRHelperResult{}, err
	}
	if strings.TrimSpace(res.Status) == "" {
		return OCRHelperResult{}, errors.New("JSON 缺少 status 字段")
	}
	return res, nil
}
func helperFailureDetail(ec int, stderrB, stdoutB []byte) string {
	pfx := pick(ec == 2, "OCR Helper 用法错误（退出码 2，说明 Go 侧请求不合约定的 stdin JSON）", pick(ec == -1, "OCR Helper 被信号终止，未返回退出码", fmt.Sprintf("OCR Helper 调用失败（退出码 %d）", ec)))
	if detail := cmp.Or(strings.TrimSpace(string(stderrB)), strings.TrimSpace(helperOutputExcerpt(stdoutB))); detail != "" {
		return pfx + "：" + truncateRunes(detail, ocrHelperOutputExcerptRunes)
	}
	return pfx
}
func helperOutputExcerpt(raw []byte) string {
	return truncateRunes(strings.TrimSpace(string(raw)), ocrHelperOutputExcerptRunes)
}
func truncateRunes(s string, maxR int) string {
	if utf8.RuneCountInString(s) <= maxR {
		return s
	}
	return string([]rune(s)[:maxR]) + "…"
}
