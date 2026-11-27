package core

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// 托管收容采用的复制策略标识，供实测与诊断核对（跨卷或非 APFS 时退化为普通复制）。
const (
	copyStrategyClone = "clone"
	copyStrategyCopy  = "copy"
)

// errPathExists 由 placeFileNoReplace 返回：目标路径已存在（可能是大小写或 Unicode
// 规范化形式不同、但被文件系统视为同一个名字）。调用方应换下一个冲突后缀重试。
var errPathExists = errors.New("目标路径已存在")

// cloneOrCopyFile 把 src 复制到 dst：同卷 APFS 优先 clonefile（块共享，不额外占空间），
// 克隆不可用时退化为 tmp → fsync → 改名 的普通复制。返回实际采用的策略。
func cloneOrCopyFile(src, dst string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", fmt.Errorf("创建复制目标目录失败: %w", err)
	}
	if err := tryCloneFile(src, dst); err == nil {
		if syncErr := fsyncFile(dst); syncErr != nil {
			return "", removeResidual(dst, syncErr)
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

// writeBytesToTemp 把字节写入暂存文件并 fsync，不改名到正式位置（落位由 placeStagedFile 负责）。
func writeBytesToTemp(data []byte, tmpPath string) error {
	if err := os.MkdirAll(filepath.Dir(tmpPath), 0o755); err != nil {
		return fmt.Errorf("创建临时目录失败: %w", err)
	}
	out, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("创建临时文件失败: %w", err)
	}
	if _, err := out.Write(data); err != nil {
		_ = out.Close()
		return removeResidual(tmpPath, fmt.Errorf("写入临时文件失败: %w", err))
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return removeResidual(tmpPath, fmt.Errorf("fsync 临时文件失败: %w", err))
	}
	if err := out.Close(); err != nil {
		return removeResidual(tmpPath, fmt.Errorf("关闭临时文件失败: %w", err))
	}
	return nil
}

// removeResidual 清理失败现场文件；清理本身失败时把残留路径并入错误，绝不静默吞错。
// 文件已经不存在时视为没有残留，不算新的错误。
func removeResidual(path string, cause error) error {
	if rmErr := os.Remove(path); rmErr != nil && !os.IsNotExist(rmErr) {
		return fmt.Errorf("%w；清理残留文件失败: %v（残留文件: %s）", cause, rmErr, path)
	}
	return cause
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

// collisionName 返回同名冲突时的第 n 个候选文件名：n=1 保留原名，n>=2 追加「 (n)」。
func collisionName(name string, n int) string {
	if n <= 1 {
		return name
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	return fmt.Sprintf("%s (%d)%s", stem, n, ext)
}

// placeFileNoReplace 把 src 落位为 dst：目标已存在时返回包裹 errPathExists 的错误，绝不覆盖。
// 同名判断交给文件系统自己：先用 os.Link 落位（目标已存在时内核返回 EEXIST，大小写与
// Unicode 规范化形式差异都由内核按卷规则判定），成功后再删除 src。文件系统不支持硬链接
// （如 exFAT）时退回「Lstat 检查 + Rename」；这条回退路径的检查与改名之间存在极小的
// 竞态窗口，是不支持硬链接的卷上的已知边界（见 docs/architecture.md）。
func placeFileNoReplace(src, dst string) error {
	if err := os.Link(src, dst); err == nil {
		if rmErr := os.Remove(src); rmErr != nil {
			if undoErr := os.Remove(dst); undoErr != nil {
				return fmt.Errorf("落位后清理暂存文件失败: %v（暂存残留: %s；目标残留: %s）", rmErr, src, dst)
			}
			return fmt.Errorf("落位后清理暂存文件失败: %w（暂存文件: %s）", rmErr, src)
		}
		return nil
	} else if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%s: %w", dst, errPathExists)
	} else if !linkUnsupported(err) {
		return fmt.Errorf("硬链接落位失败: %w", err)
	}

	// 不支持硬链接的卷：按文件系统自己的名字解析先查后改。
	if _, statErr := os.Lstat(dst); statErr == nil {
		return fmt.Errorf("%s: %w", dst, errPathExists)
	} else if !os.IsNotExist(statErr) {
		return fmt.Errorf("检查目标路径失败: %w", statErr)
	}
	if err := os.Rename(src, dst); err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%s: %w", dst, errPathExists)
		}
		return fmt.Errorf("改名落位失败: %w", err)
	}
	return nil
}

// linkUnsupported 判断硬链接失败是否属于「该卷不支持硬链接」（含跨卷）。
func linkUnsupported(err error) bool {
	for _, target := range []error{syscall.ENOTSUP, syscall.EOPNOTSUPP, syscall.ENOSYS, syscall.EPERM, syscall.EXDEV} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

// placeStagedFile 把暂存文件独占落位到库内 files/，从 originalName 起逐个尝试冲突后缀，
// 返回最终文件名。目标是否同名以文件系统自己的判断为准（覆盖大小写与 NFC/NFD 差异）。
func placeStagedFile(loc LibraryLocation, stagedPath, originalName string) (string, error) {
	dir := loc.FilesDirPath()
	// 预解析沿用「大小写不敏感」的既有命名策略，减少一次 EEXIST 往返；
	// 最终是否同名仍由 placeFileNoReplace 交给文件系统判定。
	firstName, err := resolveManagedTargetName(loc, originalName)
	if err != nil {
		return "", err
	}
	if err := placeFileNoReplace(stagedPath, filepath.Join(dir, firstName)); err == nil {
		syncDirBestEffort(dir)
		return firstName, nil
	} else if !errors.Is(err, errPathExists) {
		return "", fmt.Errorf("提交入库文件失败: %w", err)
	}
	// 预解析与落位之间出现同名（或文件系统判定与字面比较不一致）：换下一个后缀再试
	for n := 2; ; n++ {
		name := collisionName(originalName, n)
		err := placeFileNoReplace(stagedPath, filepath.Join(dir, name))
		if err == nil {
			syncDirBestEffort(dir)
			return name, nil
		}
		if errors.Is(err, errPathExists) {
			continue
		}
		return "", fmt.Errorf("提交入库文件失败: %w", err)
	}
}

// resolveAvailablePath 在 dir 下为 name 解析不冲突的完整路径：冲突时生成「名 (2).ext」（大小写不敏感比较）。
func resolveAvailablePath(dir, name string) (string, error) {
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
		tryName = collisionName(name, counter)
	}
}

// pathConflict 判断 dir 下是否已存在与 name 同名的条目。先按文件系统自己的名字解析判断
// （大小写与 NFC/NFD 差异由内核按卷规则处理），再按大小写不敏感扫描目录兜底。
func pathConflict(dir, name string) (bool, error) {
	if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
		return true, nil
	} else if !os.IsNotExist(err) {
		return false, fmt.Errorf("检查目标文件名冲突失败: %w", err)
	}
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
