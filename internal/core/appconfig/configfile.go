package appconfig

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ReadConfigFile 读取用户配置目录下的敏感配置文件：
//   - 文件不存在：返回 (nil, false, nil)；
//   - 其他读取错误：原样返回，绝不吞错。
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

// WriteConfigFileAtomic 原子写入用户配置文件：
// 父目录 0700、同目录临时文件 0600 + write + fsync + close + rename + 目录 fsync，
// 保证写入中断时不留下半截文件，且凭证与偏好文件绝不以宽松权限落地。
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
	base := filepath.Base(trimmed)
	tmp, err := os.CreateTemp(dir, "."+base+"-*.tmp")
	if err != nil {
		return fmt.Errorf("创建配置临时文件失败: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func(cause error) error {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return cause
	}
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

// BackupConfigFile 把 srcPath 的原始字节备份到 backupPath（权限 0600）。
// overwrite=false 且 backupPath 已存在时保持原备份不动，直接返回 nil。
func BackupConfigFile(srcPath, backupPath string, overwrite bool) error {
	if !overwrite {
		if _, err := os.Stat(backupPath); err == nil {
			return nil
		}
	}
	data, exists, err := ReadConfigFile(srcPath)
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	return WriteConfigFileAtomic(backupPath, data)
}
