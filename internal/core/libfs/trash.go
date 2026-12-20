package libfs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/egoist/mygo"
)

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
