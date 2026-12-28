package libfs

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/egoist/mygo"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const CopyStrategyClone, CopyStrategyCopy = "clone", "copy"

var (
	ErrIngestCleanup = errors.New("清理残留文件失败")
	ErrPathExists    = errors.New("目标路径已存在")
	linkFile         = os.Link
)

func SetLinkFileHook(fn func(src, dst string) error) func() {
	prev := linkFile
	linkFile = fn
	return func() { linkFile = prev }
}
func CloneOrCopyFile(src, dst string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", fmt.Errorf("创建复制目标目录失败: %w", err)
	}
	if TryCloneFile(src, dst) == nil {
		if err := FsyncFile(dst); err != nil {
			return "", RemoveResidual(dst, err)
		}
		return CopyStrategyClone, nil
	}
	if err := StageFileToTemp(src, dst); err != nil {
		return "", err
	}
	return CopyStrategyCopy, nil
}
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
func stageReaderToTemp(in io.Reader, tmpPath string) error {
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
	return copyIntoStagedFile(in, out, tmpPath)
}
func WriteBytesToTemp(data []byte, tmpPath string) error {
	return stageReaderToTemp(bytes.NewReader(data), tmpPath)
}
func RemoveResidual(path string, cause error) error {
	if rmErr := os.Remove(path); rmErr != nil && !os.IsNotExist(rmErr) {
		return fmt.Errorf("%w；%w: %v（残留文件: %s）", cause, ErrIngestCleanup, rmErr, path)
	}
	return cause
}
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
func CollisionName(name string, n int) string {
	if n <= 1 {
		return name
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	if r := []rune(stem); len(r) > 120 {
		stem = string(r[:120])
	}
	return fmt.Sprintf("%s (%d)%s", stem, n, ext)
}
func PlaceFileNoReplace(src, dst string) error {
	err := linkFile(src, dst)
	if err == nil {
		if rmErr := os.Remove(src); rmErr != nil {
			if undoErr := os.Remove(dst); undoErr != nil {
				return fmt.Errorf("落位后清理暂存文件失败: %v（暂存残留: %s；目标残留: %s）", rmErr, src, dst)
			}
			return fmt.Errorf("落位后清理暂存文件失败: %w（暂存文件: %s）", rmErr, src)
		}
		return nil
	}
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%s: %w", dst, ErrPathExists)
	}
	if errors.Is(err, syscall.EPERM) {
		supported, pErr := volumeSupportsHardLinks(filepath.Dir(dst))
		if pErr != nil {
			return fmt.Errorf("硬链接落位被拒绝（%v），且无法判定目标卷是否支持硬链接: %w", err, pErr)
		}
		if supported {
			return fmt.Errorf("硬链接落位被权限拒绝（目标卷支持硬链接，失败来自访问权限而非文件系统能力）: %w", err)
		}
	} else if !linkUnsupported(err) {
		return fmt.Errorf("硬链接落位失败: %w", err)
	}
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
func linkUnsupported(err error) bool {
	return errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.EOPNOTSUPP) || errors.Is(err, syscall.ENOSYS) || errors.Is(err, syscall.EXDEV)
}
func volumeSupportsHardLinks(dir string) (bool, error) {
	probe, err := os.CreateTemp(dir, ".assetry-link-probe-*")
	if err != nil {
		return false, err
	}
	p := probe.Name()
	if err := probe.Close(); err != nil {
		_ = os.Remove(p)
		return false, fmt.Errorf("关闭硬链接探测文件失败: %w", err)
	}
	lErr := os.Link(p, p+".link")
	_ = os.Remove(p + ".link")
	_ = os.Remove(p)
	if lErr == nil {
		return true, nil
	}
	if linkUnsupported(lErr) {
		return false, nil
	}
	return false, lErr
}
func PlaceStagedFile(loc LibraryLocation, stagedPath, originalName string) (string, error) {
	dir := loc.FilesDirPath()
	if err := ensureRealDirWithinLibrary(loc, dir, FilesDirName, "落位入库文件"); err != nil {
		return "", err
	}
	firstName, err := ResolveManagedTargetName(loc, originalName)
	if err != nil {
		return "", err
	}
	for n := 1; ; n++ {
		name := firstName
		if n > 1 {
			name = CollisionName(originalName, n)
		}
		if err := PlaceFileNoReplace(stagedPath, filepath.Join(dir, name)); err == nil {
			SyncDirBestEffort(dir)
			return name, nil
		} else if !errors.Is(err, ErrPathExists) {
			return "", fmt.Errorf("提交入库文件失败: %w", err)
		}
	}
}
func ResolveAvailablePath(dir, name string) (string, error) {
	for n := 1; ; n++ {
		tryName := CollisionName(name, n)
		if conflict, err := pathConflict(dir, tryName); err != nil {
			return "", err
		} else if !conflict {
			return filepath.Join(dir, tryName), nil
		}
	}
}
func pathConflict(dir, name string) (bool, error) {
	if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
		return true, nil
	} else if !os.IsNotExist(err) {
		return false, fmt.Errorf("检查目标文件名冲突失败: %w", err)
	}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("检查目标文件名冲突失败: %w", err)
	}
	for _, e := range entries {
		if strings.EqualFold(e.Name(), name) {
			return true, nil
		}
	}
	return false, nil
}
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
		if within, wErr := RealPathWithin(realDir, dst); wErr != nil || !within {
			return "", fmt.Errorf("目标文件真实路径越出挂载目录，已拒绝落位: %s", dst)
		}
		if err := placeFileNoReplaceOrCrossDevice(stagedPath, dst); err == nil {
			SyncDirBestEffort(realDir)
			return name, nil
		} else if !errors.Is(err, ErrPathExists) {
			return "", err
		}
	}
	return "", fmt.Errorf("同名文件过多，无法为 %s 分配不冲突的目标文件名", originalName)
}
func placeFileNoReplaceOrCrossDevice(src, dst string) error {
	err := PlaceFileNoReplace(src, dst)
	if err == nil || errors.Is(err, ErrPathExists) || !errors.Is(err, syscall.EXDEV) {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("打开暂存文件失败: %w", err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		if os.IsExist(err) {
			return fmt.Errorf("%s: %w", dst, ErrPathExists)
		}
		return fmt.Errorf("跨卷创建目标文件失败: %w", err)
	}
	if err := copyIntoStagedFile(in, out, dst); err != nil {
		return fmt.Errorf("跨卷落位文件失败: %w", err)
	}
	if rmErr := os.Remove(src); rmErr != nil && !os.IsNotExist(rmErr) {
		return fmt.Errorf("跨卷落位后清理暂存文件失败: %w", rmErr)
	}
	return nil
}

const restoreStagePrefix, restoreStageSuffix = ".assetry-restore-", ".tmp"

type TrashService interface {
	MoveToTrash(path string) (string, error)
	PutBack(trashPath, dst string) error
}
type SystemTrashService struct{}

func (SystemTrashService) MoveToTrash(path string) (string, error) {
	return mygo.Shell.TrashItemResult(path)
}
func (SystemTrashService) PutBack(trashPath, dst string) error {
	err := PlaceFileNoReplace(trashPath, dst)
	if err == nil {
		SyncDirBestEffort(filepath.Dir(dst))
		return nil
	}
	if !errors.Is(err, syscall.EXDEV) {
		return err
	}
	tmpPath, err := stageFileToSiblingTemp(trashPath, dst)
	if err != nil {
		return fmt.Errorf("从废纸篓复制文件失败: %w", err)
	}
	if err := PlaceFileNoReplace(tmpPath, dst); err != nil {
		return RemoveResidual(tmpPath, fmt.Errorf("放回原位置失败: %w", err))
	}
	SyncDirBestEffort(filepath.Dir(dst))
	if err := os.Remove(trashPath); err != nil {
		return fmt.Errorf("清理废纸篓原件失败: %w（残留: %s）", err, trashPath)
	}
	return nil
}
func stageFileToSiblingTemp(src, dst string) (string, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := os.CreateTemp(filepath.Dir(dst), restoreStagePrefix+"*"+restoreStageSuffix)
	if err != nil {
		return "", err
	}
	tmpPath := out.Name()
	if err := out.Chmod(0o644); err != nil {
		_ = out.Close()
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("修正暂存文件权限失败: %w", err)
	}
	if err := copyIntoStagedFile(in, out, tmpPath); err != nil {
		return "", err
	}
	return tmpPath, nil
}
func MoveToSystemTrash(path string) (string, error) { return SystemTrashService{}.MoveToTrash(path) }
func RestoreFileFromTrash(trash TrashService, loc LibraryLocation, trashPath, desiredPath string) (string, error) {
	dir := filepath.Dir(desiredPath)
	check := func() error {
		within, err := RealPathWithinLibrary(loc, dir)
		if err != nil {
			return fmt.Errorf("校验放回目录真实位置失败: %w", err)
		}
		if !within {
			return fmt.Errorf("放回目录真实路径不在库内（可能是符号链接），已拒绝放回: %s", dir)
		}
		return nil
	}
	if err := check(); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("创建放回目录失败: %w", err)
	}
	if err := check(); err != nil {
		return "", err
	}
	for n, base := 1, filepath.Base(desiredPath); ; n++ {
		target := filepath.Join(dir, CollisionName(base, n))
		if err := trash.PutBack(trashPath, target); err == nil {
			return target, nil
		} else if !errors.Is(err, ErrPathExists) {
			return "", err
		}
	}
}
