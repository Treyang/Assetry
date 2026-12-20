package ocrhelper

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const OCRHelperEnvVar, OCRHelperBinaryName = "ASSETRY_OCR_HELPER", "assetry-ocr-helper"

var ocrHelperExecutableFn, ocrHelperDevPath = os.Executable, filepath.Join("ocr-helper", ".build", "debug", OCRHelperBinaryName)

func ResolveOCRHelperPath() (string, error) {
	if custom := strings.TrimSpace(os.Getenv(OCRHelperEnvVar)); custom != "" {
		if err := validateOCRHelperExecutable(custom); err != nil {
			return "", fmt.Errorf("%s 指定的 OCR Helper 不可用（%s）：%w", OCRHelperEnvVar, custom, err)
		}
		return custom, nil
	}
	var cands []string
	if exe, err := ocrHelperExecutableFn(); err == nil && strings.TrimSpace(exe) != "" {
		cands = append(cands, filepath.Join(filepath.Dir(exe), OCRHelperBinaryName), filepath.Join(filepath.Dir(filepath.Dir(exe)), "ocr-helper", ".build", "debug", OCRHelperBinaryName))
	}
	dev := ocrHelperDevPath
	if abs, err := filepath.Abs(dev); err == nil {
		dev = abs
	}
	cands = append(cands, dev)
	for _, c := range cands {
		if validateOCRHelperExecutable(c) == nil {
			return c, nil
		}
	}
	return "", fmt.Errorf("未找到 OCR Helper 可执行文件 %s：已尝试 %s；可用环境变量 %s 指向它，或先在 ocr-helper/ 下执行 swift build", OCRHelperBinaryName, strings.Join(cands, "、"), OCRHelperEnvVar)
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
