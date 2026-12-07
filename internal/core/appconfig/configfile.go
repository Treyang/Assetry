package appconfig

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func defaultAppConfigPath(filename string) (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("读取用户配置目录失败: %w", err)
	}
	return filepath.Join(dir, "assetry", filename), nil
}

// ReadConfigFile 读取用户配置目录下的敏感配置文件（不存在返回 nil, false, nil）。
func ReadConfigFile(path string) ([]byte, bool, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, false, errors.New("配置文件路径为空")
	}
	data, err := os.ReadFile(trimmed)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("读取配置文件失败: %w", err)
	}
	return data, true, nil
}

// WriteConfigFileAtomic 0700 目录 + 0600 同目录 temp + fsync + rename 原子写入配置文件。
func WriteConfigFileAtomic(path string, data []byte) error {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return errors.New("配置文件路径为空")
	}
	dir := filepath.Dir(trimmed)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建配置目录失败: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("设置配置目录权限失败: %w", err)
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(trimmed)+"-*.tmp")
	if err != nil {
		return fmt.Errorf("创建配置临时文件失败: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func(cause error) error { _ = tmp.Close(); _ = os.Remove(tmpName); return cause }
	if err := tmp.Chmod(0o600); err != nil {
		return cleanup(fmt.Errorf("设置配置文件权限失败: %w", err))
	}
	if _, err := tmp.Write(data); err != nil {
		return cleanup(fmt.Errorf("写入配置文件失败: %w", err))
	}
	if err := tmp.Sync(); err != nil {
		return cleanup(fmt.Errorf("同步配置文件到磁盘失败: %w", err))
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("关闭配置临时文件失败: %w", err)
	}
	if err := os.Rename(tmpName, trimmed); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("替换配置文件失败: %w", err)
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// BackupConfigFile 将 srcPath 原始字节以 0600 备份到 backupPath。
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
