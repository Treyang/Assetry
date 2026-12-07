package ocrhelper

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	OCRHelperEnvVar     = "ASSETRY_OCR_HELPER"
	OCRHelperBinaryName = "assetry-ocr-helper"
)

var (
	ocrHelperExecutableFn = os.Executable
	ocrHelperDevPath      = filepath.Join("ocr-helper", ".build", "debug", OCRHelperBinaryName)
)

// ResolveOCRHelperPath 按「环境变量 > 同目录 > 开发路径」解析 Swift Helper 可执行路径。
func ResolveOCRHelperPath() (string, error) {
	if custom := strings.TrimSpace(os.Getenv(OCRHelperEnvVar)); custom != "" {
		if err := validateOCRHelperExecutable(custom); err != nil {
			return "", fmt.Errorf("%s 指定的 OCR Helper 不可用（%s）：%w", OCRHelperEnvVar, custom, err)
		}
		return custom, nil
	}
	var candidates []string
	if exe, err := ocrHelperExecutableFn(); err == nil && strings.TrimSpace(exe) != "" {
		candidates = append(candidates,
			filepath.Join(filepath.Dir(exe), OCRHelperBinaryName),
			filepath.Join(filepath.Dir(filepath.Dir(exe)), "ocr-helper", ".build", "debug", OCRHelperBinaryName),
		)
	}
	devPath := ocrHelperDevPath
	if abs, err := filepath.Abs(devPath); err == nil {
		devPath = abs
	}
	candidates = append(candidates, devPath)
	for _, c := range candidates {
		if validateOCRHelperExecutable(c) == nil {
			return c, nil
		}
	}
	return "", fmt.Errorf("未找到 OCR Helper 可执行文件 %s：已尝试 %s；可用环境变量 %s 指向它，或先在 ocr-helper/ 下执行 swift build",
		OCRHelperBinaryName, strings.Join(candidates, "、"), OCRHelperEnvVar)
}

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
