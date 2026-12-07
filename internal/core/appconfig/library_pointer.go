package appconfig

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

const libraryPointerVersion = 1

type libraryPointerFile struct {
	Version  int    `json:"version"`
	RootPath string `json:"root_path"`
	SavedAt  int64  `json:"saved_at"`
}

func DefaultLibraryPointerPath() (string, error) { return defaultAppConfigPath("last-library.json") }

func LoadLibraryPointer(path string) (string, bool, error) {
	if strings.TrimSpace(path) == "" {
		return "", false, nil
	}
	data, exists, err := ReadConfigFile(path)
	if err != nil {
		return "", false, fmt.Errorf("读取上次资产库指针失败: %w", err)
	}
	if !exists {
		return "", false, nil
	}
	var file libraryPointerFile
	if err := json.Unmarshal(data, &file); err != nil {
		return "", false, fmt.Errorf("上次资产库指针文件内容损坏: %w", err)
	}
	if file.Version != libraryPointerVersion {
		return "", false, fmt.Errorf("上次资产库指针版本不受支持（%d）", file.Version)
	}
	if root := strings.TrimSpace(file.RootPath); root != "" {
		return root, true, nil
	}
	return "", false, fmt.Errorf("上次资产库指针缺少库路径")
}

func SaveLibraryPointer(path, root string, now time.Time) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("上次资产库指针文件路径为空")
	}
	trimmed := strings.TrimSpace(root)
	if trimmed == "" {
		return fmt.Errorf("待保存的资产库路径为空")
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return fmt.Errorf("解析资产库绝对路径失败: %w", err)
	}
	data, err := json.Marshal(libraryPointerFile{Version: libraryPointerVersion, RootPath: abs, SavedAt: now.UnixMilli()})
	if err != nil {
		return fmt.Errorf("序列化资产库指针失败: %w", err)
	}
	return WriteConfigFileAtomic(path, data)
}
