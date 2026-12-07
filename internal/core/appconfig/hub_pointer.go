package appconfig

import (
	"encoding/json"
	"fmt"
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

func DefaultHubPointerPath() (string, error) { return defaultAppConfigPath("hub-dir.json") }

func LoadHubPointer(path string) (string, bool, error) {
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
	if dir := strings.TrimSpace(file.DataDir); dir != "" {
		return dir, true, nil
	}
	return "", false, fmt.Errorf("数据目录指针缺少路径")
}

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
	payload, err := json.Marshal(hubPointerFile{Version: hubPointerVersion, DataDir: abs, SavedAt: now.UnixMilli()})
	if err != nil {
		return fmt.Errorf("序列化数据目录指针失败: %w", err)
	}
	return WriteConfigFileAtomic(path, payload)
}
