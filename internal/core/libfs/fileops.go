package libfs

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
	CopyStrategyClone = "clone"
	CopyStrategyCopy  = "copy"
)

// ErrIngestCleanup 表示取消/被拒后的临时文件或落位副本清理失败（绝不能静默吞掉）。
var ErrIngestCleanup = errors.New("清理残留文件失败")

// ErrPathExists 由 PlaceFileNoReplace 返回：目标路径已存在（可能是大小写或 Unicode
// 规范化形式不同、但被文件系统视为同一个名字）。调用方应换下一个冲突后缀重试。
var ErrPathExists = errors.New("目标路径已存在")

// CloneOrCopyFile 把 src 复制到 dst：同卷 APFS 优先 clonefile（块共享，不额外占空间），
// 克隆不可用时退化为 tmp → fsync → 改名 的普通复制。返回实际采用的策略。
func CloneOrCopyFile(src, dst string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", fmt.Errorf("创建复制目标目录失败: %w", err)
	}
	if err := TryCloneFile(src, dst); err == nil {
		if syncErr := FsyncFile(dst); syncErr != nil {
			return "", RemoveResidual(dst, syncErr)
		}
		return CopyStrategyClone, nil
	}
	if err := StageFileToTemp(src, dst); err != nil {
		return "", err
	}
	return CopyStrategyCopy, nil
}

// FsyncFile 打开已落盘文件执行 fsync，确保克隆/复制结果真正落盘。
func FsyncFile(path string) error {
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

// WriteBytesToTemp 把字节写入暂存文件并 fsync，不改名到正式位置（落位由 PlaceStagedFile 负责）。
// 暂存文件以 O_EXCL 创建：同名文件已存在时直接失败，绝不截断覆盖别人的内容。
func WriteBytesToTemp(data []byte, tmpPath string) error {
	if err := os.MkdirAll(filepath.Dir(tmpPath), 0o755); err != nil {
		return fmt.Errorf("创建临时目录失败: %w", err)
	}
	out, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("暂存文件已存在，已拒绝覆盖: %s", tmpPath)
		}
		return fmt.Errorf("创建临时文件失败: %w", err)
	}
	if _, err := out.Write(data); err != nil {
		_ = out.Close()
		return RemoveResidual(tmpPath, fmt.Errorf("写入临时文件失败: %w", err))
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return RemoveResidual(tmpPath, fmt.Errorf("fsync 临时文件失败: %w", err))
	}
	if err := out.Close(); err != nil {
		return RemoveResidual(tmpPath, fmt.Errorf("关闭临时文件失败: %w", err))
	}
	return nil
}

// RemoveResidual 清理失败现场文件；清理本身失败时把残留路径并入错误，绝不静默吞错。
// 文件已经不存在时视为没有残留，不算新的错误。
func RemoveResidual(path string, cause error) error {
	if rmErr := os.Remove(path); rmErr != nil && !os.IsNotExist(rmErr) {
		return fmt.Errorf("%w；%w: %v（残留文件: %s）", cause, ErrIngestCleanup, rmErr, path)
	}
	return cause
}

// Sha256File 流式计算文件内容 sha256（十六进制小写）。
func Sha256File(path string) (string, error) {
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

// CollisionName 返回同名冲突时的第 n 个候选文件名：n=1 保留原名，n>=2 追加「 (n)」。
func CollisionName(name string, n int) string {
	if n <= 1 {
		return name
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	// A10：加冲突后缀前按 Unicode 码点截断主干，避免 ENAMETOOLONG 且不切断 UTF-8 字符
	// APFS 上限为 255 个 UTF-16 单元；保守按 120 个码点截断（留足 " (999).ext" 空间）
	const maxStemRunes = 120
	runes := []rune(stem)
	if len(runes) > maxStemRunes {
		stem = string(runes[:maxStemRunes])
	}
	return fmt.Sprintf("%s (%d)%s", stem, n, ext)
}

// linkFile 与 os.Link 同签名；单测用它在真实文件系统上注入特定失败码（如 EPERM、ENOTSUP），
// 生产代码恒为 os.Link。
var linkFile = os.Link

// SetLinkFileHook 仅供单测注入 linkFile 失败码，返回恢复函数。
func SetLinkFileHook(fn func(src, dst string) error) func() {
	prev := linkFile
	linkFile = fn
	return func() { linkFile = prev }
}

// placeFileNoReplace 把 src 落位为 dst：目标已存在时返回包裹 errPathExists 的错误，绝不覆盖。
// 同名判断交给文件系统自己：先用 linkFile 落位（目标已存在时内核返回 EEXIST，大小写与
// Unicode 规范化形式差异都由内核按卷规则判定），成功后再删除 src。文件系统确实不支持
// 硬链接（如 exFAT）时退回「Lstat 检查 + Rename」；这条回退路径的检查与改名之间存在极小的
// 竞态窗口，是不支持硬链接的卷上的已知边界（见 docs/architecture.md）。
// EPERM 不当作「卷不支持硬链接」：它可能来自访问权限（macOS 隐私保护 TCC、目录权限、
// 只读标志），此时退化到有竞态的回退路径会白白丢掉独占落位保证，因此先用探测文件
// 判定目标卷是否真支持硬链接，支持则直接报错。
func PlaceFileNoReplace(src, dst string) error {
	if err := linkFile(src, dst); err == nil {
		if rmErr := os.Remove(src); rmErr != nil {
			if undoErr := os.Remove(dst); undoErr != nil {
				return fmt.Errorf("落位后清理暂存文件失败: %v（暂存残留: %s；目标残留: %s）", rmErr, src, dst)
			}
			return fmt.Errorf("落位后清理暂存文件失败: %w（暂存文件: %s）", rmErr, src)
		}
		return nil
	} else if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%s: %w", dst, ErrPathExists)
	} else if errors.Is(err, syscall.EPERM) {
		supported, probeErr := volumeSupportsHardLinks(filepath.Dir(dst))
		if probeErr != nil {
			return fmt.Errorf("硬链接落位被拒绝（%v），且无法判定目标卷是否支持硬链接: %w", err, probeErr)
		}
		if supported {
			return fmt.Errorf("硬链接落位被权限拒绝（目标卷支持硬链接，失败来自访问权限而非文件系统能力）: %w", err)
		}
	} else if !linkUnsupported(err) {
		return fmt.Errorf("硬链接落位失败: %w", err)
	}

	// 确认不支持硬链接的卷：按文件系统自己的名字解析先查后改。
	if _, statErr := os.Lstat(dst); statErr == nil {
		return fmt.Errorf("%s: %w", dst, ErrPathExists)
	} else if !os.IsNotExist(statErr) {
		return fmt.Errorf("检查目标路径失败: %w", statErr)
	}
	if err := os.Rename(src, dst); err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%s: %w", dst, ErrPathExists)
		}
		return fmt.Errorf("改名落位失败: %w", err)
	}
	return nil
}

// linkUnsupported 判断硬链接失败是否确实属于「该卷不支持硬链接」（含跨卷 EXDEV）。
// EPERM 不在此列：它可能是权限问题，由 volumeSupportsHardLinks 单独判定。
func linkUnsupported(err error) bool {
	for _, target := range []error{syscall.ENOTSUP, syscall.EOPNOTSUPP, syscall.ENOSYS, syscall.EXDEV} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

// volumeSupportsHardLinks 用目标目录内的探测文件判定该卷是否支持硬链接：
// 新建一个探测文件并尝试链接一次，链接成功即支持，返回明确的不支持错误码即不支持。
// 探测文件用完立即删除；其他错误（如目录不可写）原样返回，调用方按「无法判定」处理。
func volumeSupportsHardLinks(dir string) (bool, error) {
	probe, err := os.CreateTemp(dir, ".assetry-link-probe-*")
	if err != nil {
		return false, err
	}
	probePath := probe.Name()
	if err := probe.Close(); err != nil {
		_ = os.Remove(probePath)
		return false, fmt.Errorf("关闭硬链接探测文件失败: %w", err)
	}
	linkPath := probePath + ".link"
	linkErr := os.Link(probePath, linkPath)
	_ = os.Remove(linkPath)
	_ = os.Remove(probePath)
	if linkErr == nil {
		return true, nil
	}
	if linkUnsupported(linkErr) {
		return false, nil
	}
	return false, linkErr
}

// placeStagedFile 把暂存文件独占落位到库内 files/，从 originalName 起逐个尝试冲突后缀，
// 返回最终文件名。目标是否同名以文件系统自己的判断为准（覆盖大小写与 NFC/NFD 差异）。
// 落位前再校验一次 files/ 的真实位置：它不是库内真实目录（符号链接、指向库外）时拒绝落位，
// 避免托管文件被写到用户库外。
func PlaceStagedFile(loc LibraryLocation, stagedPath, originalName string) (string, error) {
	dir := loc.FilesDirPath()
	if err := ensureRealDirWithinLibrary(loc, dir, FilesDirName, "落位入库文件"); err != nil {
		return "", err
	}
	// 预解析沿用「大小写不敏感」的既有命名策略，减少一次 EEXIST 往返；
	// 最终是否同名仍由 PlaceFileNoReplace 交给文件系统判定。
	firstName, err := ResolveManagedTargetName(loc, originalName)
	if err != nil {
		return "", err
	}
	if err := PlaceFileNoReplace(stagedPath, filepath.Join(dir, firstName)); err == nil {
		SyncDirBestEffort(dir)
		return firstName, nil
	} else if !errors.Is(err, ErrPathExists) {
		return "", fmt.Errorf("提交入库文件失败: %w", err)
	}
	// 预解析与落位之间出现同名（或文件系统判定与字面比较不一致）：换下一个后缀再试
	for n := 2; ; n++ {
		name := CollisionName(originalName, n)
		err := PlaceFileNoReplace(stagedPath, filepath.Join(dir, name))
		if err == nil {
			SyncDirBestEffort(dir)
			return name, nil
		}
		if errors.Is(err, ErrPathExists) {
			continue
		}
		return "", fmt.Errorf("提交入库文件失败: %w", err)
	}
}

// ResolveAvailablePath 在 dir 下为 name 解析不冲突的完整路径：冲突时生成「名 (2).ext」（大小写不敏感比较）。
func ResolveAvailablePath(dir, name string) (string, error) {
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
		tryName = CollisionName(name, counter)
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

// PlaceStagedFileIntoDir 把暂存文件独占落位到指定挂载目录（平铺在目录根，绝不建 files/ 子目录）。
// 同卷优先硬链接独占落位；跨卷（EXDEV）时用 O_CREATE|O_EXCL 独占创建并拷贝，冲突自动递增后缀，绝不覆盖已有文件。
func PlaceStagedFileIntoDir(targetDir, stagedPath, originalName string) (string, error) {
	info, err := os.Lstat(targetDir)
	if err != nil {
		return "", fmt.Errorf("检查目标挂载目录失败: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("目标路径不是目录: %s", targetDir)
	}
	realDir, err := evalRealPath(targetDir)
	if err != nil {
		return "", fmt.Errorf("解析目标挂载目录真实路径失败: %w", err)
	}
	for n := 1; n <= 10000; n++ {
		name := CollisionName(originalName, n)
		dst := filepath.Join(realDir, name)
		within, wErr := RealPathWithin(realDir, dst)
		if wErr != nil || !within {
			return "", fmt.Errorf("目标文件真实路径越出挂载目录，已拒绝落位: %s", dst)
		}
		err := placeFileNoReplaceOrCrossDevice(stagedPath, dst)
		if err == nil {
			SyncDirBestEffort(realDir)
			return name, nil
		}
		if errors.Is(err, ErrPathExists) {
			continue
		}
		return "", err
	}
	return "", fmt.Errorf("同名文件过多，无法为 %s 分配不冲突的目标文件名", originalName)
}

func placeFileNoReplaceOrCrossDevice(src, dst string) error {
	err := PlaceFileNoReplace(src, dst)
	if err == nil || errors.Is(err, ErrPathExists) {
		return err
	}
	if !errors.Is(err, syscall.EXDEV) {
		return err
	}
	in, openErr := os.Open(src)
	if openErr != nil {
		return fmt.Errorf("打开暂存文件失败: %w", openErr)
	}
	defer in.Close()

	out, createErr := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if createErr != nil {
		if os.IsExist(createErr) {
			return fmt.Errorf("%s: %w", dst, ErrPathExists)
		}
		return fmt.Errorf("跨卷创建目标文件失败: %w", createErr)
	}
	if _, copyErr := io.Copy(out, in); copyErr != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return fmt.Errorf("跨卷拷贝落位文件失败: %w", copyErr)
	}
	if syncErr := out.Sync(); syncErr != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return fmt.Errorf("跨卷刷盘落位文件失败: %w", syncErr)
	}
	if closeErr := out.Close(); closeErr != nil {
		_ = os.Remove(dst)
		return fmt.Errorf("关闭跨卷落位文件失败: %w", closeErr)
	}
	if rmErr := os.Remove(src); rmErr != nil && !os.IsNotExist(rmErr) {
		return fmt.Errorf("跨卷落位后清理暂存文件失败: %w", rmErr)
	}
	return nil
}
