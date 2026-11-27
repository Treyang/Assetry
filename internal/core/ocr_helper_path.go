package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// OCRHelperEnvVar 是覆盖 Helper 路径的环境变量名（契约锁定）。
const OCRHelperEnvVar = "ASSETRY_OCR_HELPER"

// OCRHelperBinaryName 是 Swift Helper 可执行文件名（与 ocr-helper/Sources 产物一致）。
const OCRHelperBinaryName = "assetry-ocr-helper"

// 开发期脚手架：允许单测替换「可执行文件位置」与「开发路径」，避免依赖本机实际产物。
var (
	ocrHelperExecutableFn = os.Executable
	ocrHelperDevPath      = filepath.Join("ocr-helper", ".build", "debug", OCRHelperBinaryName)
)

// ResolveOCRHelperPath 按「环境变量 > 可执行文件同目录 > 开发路径」解析 Helper 可执行文件路径。
// 找不到时返回明确错误，调用方据此把条目标 failed，绝不写假正文。
func ResolveOCRHelperPath() (string, error) {
	// 1. 环境变量优先：用户显式指定时不静默回落到别的路径，配置错了要直接报出来
	if custom := strings.TrimSpace(os.Getenv(OCRHelperEnvVar)); custom != "" {
		if err := validateOCRHelperExecutable(custom); err != nil {
			return "", fmt.Errorf("%s 指定的 OCR Helper 不可用（%s）：%w", OCRHelperEnvVar, custom, err)
		}
		return custom, nil
	}

	tried := make([]string, 0, 2)

	// 2. 主程序可执行文件同目录（打包分发时 Helper 与主程序放一起）
	if exe, err := ocrHelperExecutableFn(); err == nil && strings.TrimSpace(exe) != "" {
		candidate := filepath.Join(filepath.Dir(exe), OCRHelperBinaryName)
		tried = append(tried, candidate)
		if err := validateOCRHelperExecutable(candidate); err == nil {
			return candidate, nil
		}
	}

	// 3. 开发路径：在仓库根目录执行 swift build 后的产物
	devPath := ocrHelperDevPath
	if abs, absErr := filepath.Abs(devPath); absErr == nil {
		devPath = abs
	}
	tried = append(tried, devPath)
	if err := validateOCRHelperExecutable(devPath); err == nil {
		return devPath, nil
	}

	return "", fmt.Errorf("未找到 OCR Helper 可执行文件 %s：已尝试 %s；可用环境变量 %s 指向它，或先在 ocr-helper/ 下执行 swift build",
		OCRHelperBinaryName, strings.Join(tried, "、"), OCRHelperEnvVar)
}

// validateOCRHelperExecutable 校验路径存在、是普通文件且有可执行权限。
func validateOCRHelperExecutable(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("不是普通文件（mode=%s）", info.Mode())
	}
	if info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("没有可执行权限（mode=%s）", info.Mode())
	}
	return nil
}
