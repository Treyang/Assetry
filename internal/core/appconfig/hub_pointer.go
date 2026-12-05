package appconfig

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const hubPointerVersion = 1

type hubPointerFile struct {
	Version int    `json:"version"`
	DataDir string `json:"data_dir"`
	SavedAt int64  `json:"saved_at"`
}

// DefaultHubPointerPath 返回用户配置目录下的自定义数据目录指针路径（hub-dir.json）。
// 与 last-library.json 分离，确保老 V3 资产库指针仍可被检测用于引导只读导入。
func DefaultHubPointerPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("读取用户配置目录失败: %w", err)
	}
	return filepath.Join(dir, "assetry", "hub-dir.json"), nil
}

// LoadHubPointer 读取用户自定义的数据目录路径；未配置返回 ("", false, nil)。
func LoadHubPointer(path string) (dataDir string, ok bool, err error) {
	if strings.TrimSpace(path) == "" {
		return "", false, nil
	}
	raw, exists, err := ReadConfigFile(path)
	if err != nil {
		return "", false, fmt.Errorf("读取数据目录指针失败: %w", err)
	}
	if !exists {
		return "", false, nil
	}
	var file hubPointerFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return "", false, fmt.Errorf("数据目录指针文件已损坏: %w", err)
	}
	if file.Version != hubPointerVersion {
		return "", false, fmt.Errorf("数据目录指针版本不受支持（%d）", file.Version)
	}
	dir := strings.TrimSpace(file.DataDir)
	if dir == "" {
		return "", false, fmt.Errorf("数据目录指针缺少路径")
	}
	return dir, true, nil
}

// SaveHubPointer 原子写入用户自定义的数据目录路径（0700 目录 / 0600 文件）。
func SaveHubPointer(path, dataDir string, now time.Time) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("数据目录指针路径为空")
	}
	trimmed := strings.TrimSpace(dataDir)
	if trimmed == "" {
		return fmt.Errorf("待保存的数据目录路径为空")
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return fmt.Errorf("解析数据目录绝对路径失败: %w", err)
	}
	payload, err := json.Marshal(hubPointerFile{
		Version: hubPointerVersion,
		DataDir: abs,
		SavedAt: now.UnixMilli(),
	})
	if err != nil {
		return fmt.Errorf("序列化数据目录指针失败: %w", err)
	}
	return WriteConfigFileAtomic(path, payload)
}
