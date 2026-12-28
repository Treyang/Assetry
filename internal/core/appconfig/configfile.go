package appconfig

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func defaultAppConfigPath(filename string) (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("读取用户配置目录失败: %w", err)
	}
	return filepath.Join(dir, "assetry", filename), nil
}
func ReadConfigFile(path string) ([]byte, bool, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, false, errors.New("配置文件路径为空")
	}
	data, err := os.ReadFile(trimmed)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("读取配置文件失败: %w", err)
	}
	return data, true, nil
}

// WriteConfigFileAtomic 0700 目录 + 0600 同目录 temp + fsync + rename 原子写入。
func WriteConfigFileAtomic(path string, data []byte) error {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return errors.New("配置文件路径为空")
	}
	dir := filepath.Dir(trimmed)
	for _, step := range []struct {
		msg string
		fn  func() error
	}{
		{"创建配置目录失败", func() error { return os.MkdirAll(dir, 0o700) }},
		{"设置配置目录权限失败", func() error { return os.Chmod(dir, 0o700) }},
	} {
		if err := step.fn(); err != nil {
			return fmt.Errorf("%s: %w", step.msg, err)
		}
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(trimmed)+"-*.tmp")
	if err != nil {
		return fmt.Errorf("创建配置临时文件失败: %w", err)
	}
	tmpName := tmp.Name()
	for _, step := range []struct {
		msg string
		fn  func() error
	}{
		{"设置配置文件权限失败", func() error { return tmp.Chmod(0o600) }},
		{"写入配置文件失败", func() error { _, e := tmp.Write(data); return e }},
		{"同步配置文件到磁盘失败", tmp.Sync},
		{"关闭配置临时文件失败", tmp.Close},
		{"替换配置文件失败", func() error { return os.Rename(tmpName, trimmed) }},
	} {
		if err := step.fn(); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
			return fmt.Errorf("%s: %w", step.msg, err)
		}
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
func BackupConfigFile(srcPath, backupPath string, overwrite bool) error {
	if !overwrite {
		if _, err := os.Stat(backupPath); err == nil {
			return nil
		}
	}
	data, exists, err := ReadConfigFile(srcPath)
	if err != nil || !exists {
		return err
	}
	return WriteConfigFileAtomic(backupPath, data)
}
func loadPointer(path, label, field string, wantVer int) (string, bool, error) {
	if strings.TrimSpace(path) == "" {
		return "", false, nil
	}
	raw, exists, err := ReadConfigFile(path)
	if err != nil || !exists {
		return "", false, err
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return "", false, fmt.Errorf("%s文件已损坏: %w", label, err)
	}
	if ver, _ := m["version"].(float64); int(ver) != wantVer {
		return "", false, fmt.Errorf("%s版本不受支持（%d）", label, int(ver))
	}
	if val, _ := m[field].(string); strings.TrimSpace(val) != "" {
		return strings.TrimSpace(val), true, nil
	}
	return "", false, fmt.Errorf("%s缺少路径", label)
}
func savePointer(path, target, label, field string, ver int, now time.Time) error {
	if strings.TrimSpace(path) == "" || strings.TrimSpace(target) == "" {
		return fmt.Errorf("%s路径为空", label)
	}
	abs, err := filepath.Abs(strings.TrimSpace(target))
	if err != nil {
		return fmt.Errorf("解析%s绝对路径失败: %w", label, err)
	}
	data, err := json.Marshal(map[string]any{"version": ver, field: abs, "saved_at": now.UnixMilli()})
	if err != nil {
		return fmt.Errorf("序列化%s失败: %w", label, err)
	}
	return WriteConfigFileAtomic(path, data)
}

const hubPointerVersion = 1

func DefaultHubPointerPath() (string, error) { return defaultAppConfigPath("hub-dir.json") }
func LoadHubPointer(path string) (string, bool, error) {
	return loadPointer(path, "数据目录指针", "data_dir", hubPointerVersion)
}
func SaveHubPointer(path, dir string, now time.Time) error {
	return savePointer(path, dir, "数据目录指针", "data_dir", hubPointerVersion, now)
}

const libraryPointerVersion = 1

type libraryPointerFile struct {
	Version  int    `json:"version"`
	RootPath string `json:"root_path"`
	SavedAt  int64  `json:"saved_at"`
}

func DefaultLibraryPointerPath() (string, error) { return defaultAppConfigPath("last-library.json") }
func LoadLibraryPointer(path string) (string, bool, error) {
	return loadPointer(path, "上次资产库指针", "root_path", libraryPointerVersion)
}
func SaveLibraryPointer(path, root string, now time.Time) error {
	return savePointer(path, root, "上次资产库指针", "root_path", libraryPointerVersion, now)
}
