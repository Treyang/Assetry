package core

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/egoist/mygo"
)

// TrashService 抽象系统废纸篓操作：生产实现走 mygo 的原生 Shell，
// 单测注入临时目录实现（tempTrashService），保证普通单测绝不触碰用户真实废纸篓。
type TrashService interface {
	// MoveToTrash 把文件移入废纸篓，返回该文件在废纸篓内的绝对路径（Finder 可能改名，必须以返回值为准）。
	MoveToTrash(path string) (string, error)
	// PutBack 把废纸篓内的文件放回 dst（跨卷时复制后删除废纸篓原件）。
	PutBack(trashPath, dst string) error
}

// systemTrashService 基于 mygo Shell 的原生废纸篓实现（必须在应用主循环内调用）。
type systemTrashService struct{}

// MoveToTrash 调用 NSFileManager 把文件移入系统废纸篓，并取回废纸篓内的实际路径。
func (systemTrashService) MoveToTrash(path string) (string, error) {
	trashPath, err := mygo.Shell.TrashItemResult(path)
	if err != nil {
		return "", err
	}
	return trashPath, nil
}

// PutBack 把废纸篓内的文件放回原位置；跨卷时退化为复制后删除。
func (systemTrashService) PutBack(trashPath, dst string) error {
	if err := os.Rename(trashPath, dst); err == nil {
		syncDirBestEffort(filepath.Dir(dst))
		return nil
	}
	tmpPath := tmpSiblingPath(dst)
	if err := stageFileToTemp(trashPath, tmpPath); err != nil {
		return fmt.Errorf("从废纸篓复制文件失败: %w", err)
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("放回原位置失败: %w", err)
	}
	syncDirBestEffort(filepath.Dir(dst))
	if err := os.Remove(trashPath); err != nil {
		return fmt.Errorf("清理废纸篓原件失败: %w", err)
	}
	return nil
}

// tmpSiblingPath 生成目标文件同目录的临时文件名（保证改名不跨卷）。
func tmpSiblingPath(dst string) string {
	return filepath.Join(filepath.Dir(dst), "."+filepath.Base(dst)+".assetry-restore.tmp")
}

// MoveToSystemTrash 把文件移入系统废纸篓并返回废纸篓内的实际路径。
// 供真实废纸篓集成实测（`assetry --trash-selftest`）调用，必须在 mygo 应用主循环内执行。
func MoveToSystemTrash(path string) (string, error) {
	return systemTrashService{}.MoveToTrash(path)
}

// restoreFileFromTrash 把废纸篓内的文件放回 desiredPath；目标已存在时按「名 (2).ext」避让。
// 返回最终落位路径。
func restoreFileFromTrash(trash TrashService, trashPath, desiredPath string) (string, error) {
	dir := filepath.Dir(desiredPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("创建放回目录失败: %w", err)
	}
	target, err := resolveAvailablePath(dir, filepath.Base(desiredPath))
	if err != nil {
		return "", err
	}
	if err := trash.PutBack(trashPath, target); err != nil {
		return "", err
	}
	return target, nil
}
