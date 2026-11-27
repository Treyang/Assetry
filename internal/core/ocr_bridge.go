package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
)

// OCRHelperResult 对应小型 Swift Apple Vision Helper 输出的标准 JSON 契约。
type OCRHelperResult struct {
	Status string `json:"status"` // "ready" | "no_text" | "error"
	Text   string `json:"text,omitempty"`
	Error  string `json:"error,omitempty"`
	Code   string `json:"code,omitempty"` // unsupported|decode_failed|timeout|io
}

// SwiftOCRHelperClient 通过独立子进程调度 macOS 小型 Swift Vision OCR Helper，保持 Go 主程序零 CGO。
type SwiftOCRHelperClient struct {
	BinaryPath string
}

// RecognizeImage 调用小型 Swift Helper 对指定图片路径执行端侧 Apple Vision 文字识别。
func (c SwiftOCRHelperClient) RecognizeImage(ctx context.Context, imagePath string) (OCRHelperResult, error) {
	if c.BinaryPath == "" {
		return OCRHelperResult{}, fmt.Errorf("未配置 assetry-ocr-helper 可执行路径")
	}
	cmd := exec.CommandContext(ctx, c.BinaryPath, imagePath)
	out, err := cmd.Output()
	if err != nil {
		return OCRHelperResult{}, fmt.Errorf("调用 Swift OCR Helper 失败: %w", err)
	}
	var res OCRHelperResult
	if err := json.Unmarshal(out, &res); err != nil {
		return OCRHelperResult{}, fmt.Errorf("解析 Swift OCR Helper JSON 输出失败: %w", err)
	}
	return res, nil
}
