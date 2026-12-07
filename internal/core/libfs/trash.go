package libfs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/egoist/mygo"
)

// TrashService 抽象系统废纸篓移入与放回。
type TrashService interface {
	MoveToTrash(path string) (string, error)
	PutBack(trashPath, dst string) error
}

// SystemTrashService 基于 mygo Shell 的原生废纸篓实现（须在主循环内调用）。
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
	tmpPath, stageErr := stageFileToSiblingTemp(trashPath, dst)
	if stageErr != nil {
		return fmt.Errorf("从废纸篓复制文件失败: %w", stageErr)
	}
	if placeErr := PlaceFileNoReplace(tmpPath, dst); placeErr != nil {
		return RemoveResidual(tmpPath, fmt.Errorf("放回原位置失败: %w", placeErr))
	}
	SyncDirBestEffort(filepath.Dir(dst))
	if err := os.Remove(trashPath); err != nil {
		return fmt.Errorf("清理废纸篓原件失败: %w（残留: %s）", err, trashPath)
	}
	return nil
}

const (
	restoreStagePrefix = ".assetry-restore-"
	restoreStageSuffix = ".tmp"
)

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

// MoveToSystemTrash 将文件移入系统废纸篓并返回实际路径。
func MoveToSystemTrash(path string) (string, error) {
	return SystemTrashService{}.MoveToTrash(path)
}

// RestoreFileFromTrash 将废纸篓文件安全放回库内目标路径（防符号链接越界，冲突自动避让）。
func RestoreFileFromTrash(trash TrashService, loc LibraryLocation, trashPath, desiredPath string) (string, error) {
	dir := filepath.Dir(desiredPath)
	if err := ensureParentWithinLibrary(loc, dir); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("创建放回目录失败: %w", err)
	}
	if err := ensureParentWithinLibrary(loc, dir); err != nil {
		return "", err
	}
	base := filepath.Base(desiredPath)
	for n := 1; ; n++ {
		target := filepath.Join(dir, CollisionName(base, n))
		if err := trash.PutBack(trashPath, target); err == nil {
			return target, nil
		} else if !errors.Is(err, ErrPathExists) {
			return "", err
		}
	}
}

func ensureParentWithinLibrary(loc LibraryLocation, dir string) error {
	within, err := RealPathWithinLibrary(loc, dir)
	if err != nil {
		return fmt.Errorf("校验放回目录真实位置失败: %w", err)
	}
	if !within {
		return fmt.Errorf("放回目录真实路径不在库内（可能是符号链接），已拒绝放回: %s", dir)
	}
	return nil
}
