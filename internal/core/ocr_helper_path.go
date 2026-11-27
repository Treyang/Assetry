package core

import "fmt"

// OCRHelperEnvVar 是覆盖 Helper 路径的环境变量名（契约锁定）。
const OCRHelperEnvVar = "ASSETRY_OCR_HELPER"

// ResolveOCRHelperPath 按「环境变量 > 可执行文件同目录 > 开发路径」解析 Helper 可执行文件路径。
// 找不到时返回明确错误，调用方据此把条目标 failed，绝不写假正文。
func ResolveOCRHelperPath() (string, error) {
	return "", fmt.Errorf("Helper 路径解析尚未实现（P0 契约桩）：可通过 %s 指定", OCRHelperEnvVar)
}
