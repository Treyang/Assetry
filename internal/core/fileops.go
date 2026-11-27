package core

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// 托管收容采用的复制策略标识，供实测与诊断核对（跨卷或非 APFS 时退化为普通复制）。
const (
	copyStrategyClone = "clone"
	copyStrategyCopy  = "copy"
)

// cloneOrCopyFile 把 src 复制到 dst：同卷 APFS 优先 clonefile（块共享，不额外占空间），
// 克隆不可用时退化为 tmp → fsync → 改名 的普通复制。返回实际采用的策略。
func cloneOrCopyFile(src, dst string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", fmt.Errorf("创建复制目标目录失败: %w", err)
	}
	if err := tryCloneFile(src, dst); err == nil {
		if syncErr := fsyncFile(dst); syncErr != nil {
			_ = os.Remove(dst)
			return "", syncErr
		}
		return copyStrategyClone, nil
	}
	if err := stageFileToTemp(src, dst); err != nil {
		return "", err
	}
	return copyStrategyCopy, nil
}

// fsyncFile 打开已落盘文件执行 fsync，确保克隆/复制结果真正落盘。
func fsyncFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("打开待 fsync 文件失败: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("fsync 文件失败: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("关闭 fsync 文件失败: %w", err)
	}
	return nil
}

// writeBytesAtomic 把字节写入临时文件 → fsync → 原子改名为目标路径（剪贴板字节入库用）。
func writeBytesAtomic(data []byte, tmpPath, dst string) error {
	if err := os.MkdirAll(filepath.Dir(tmpPath), 0o755); err != nil {
		return fmt.Errorf("创建临时目录失败: %w", err)
	}
	out, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("创建临时文件失败: %w", err)
	}
	if _, err := out.Write(data); err != nil {
		_ = out.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("写入临时文件失败: %w", err)
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("fsync 临时文件失败: %w", err)
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("关闭临时文件失败: %w", err)
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("提交入库文件失败: %w", err)
	}
	syncDirBestEffort(filepath.Dir(dst))
	return nil
}

// sha256File 流式计算文件内容 sha256（十六进制小写）。
func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("打开文件计算 sha256 失败: %w", err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("计算 sha256 失败: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// resolveAvailablePath 在 dir 下为 name 解析不冲突的完整路径：冲突时生成「名 (2).ext」（大小写不敏感比较）。
func resolveAvailablePath(dir, name string) (string, error) {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	tryName := name
	for counter := 2; ; counter++ {
		candidate := filepath.Join(dir, tryName)
		conflict, err := pathConflict(dir, tryName)
		if err != nil {
			return "", err
		}
		if !conflict {
			return candidate, nil
		}
		tryName = fmt.Sprintf("%s (%d)%s", stem, counter, ext)
	}
}

// pathConflict 判断 dir 下是否已存在与 name 大小写不敏感同名的条目。
func pathConflict(dir, name string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("检查目标文件名冲突失败: %w", err)
	}
	for _, entry := range entries {
		if strings.EqualFold(entry.Name(), name) {
			return true, nil
		}
	}
	return false, nil
}
