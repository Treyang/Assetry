package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/egoist/mygo"
)

// TrashService 抽象系统废纸篓操作：生产实现走 mygo 的原生 Shell，
// 单测注入临时目录实现（tempTrashService），保证普通单测绝不触碰用户真实废纸篓。
type TrashService interface {
	// MoveToTrash 把文件移入废纸篓，返回该文件在废纸篓内的绝对路径（Finder 可能改名，必须以返回值为准）。
	MoveToTrash(path string) (string, error)
	// PutBack 把废纸篓内的文件放回 dst（跨卷时复制后删除废纸篓原件）。
	// 目标已存在时必须返回包裹 errPathExists 的错误，绝不覆盖已有文件。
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

// PutBack 把废纸篓内的文件放回原位置；目标已存在时返回 errPathExists，跨卷时退化为复制后删除。
func (systemTrashService) PutBack(trashPath, dst string) error {
	err := placeFileNoReplace(trashPath, dst)
	if err == nil {
		syncDirBestEffort(filepath.Dir(dst))
		return nil
	}
	if !errors.Is(err, syscall.EXDEV) {
		return err
	}
	// 跨卷：先复制到目标同目录的暂存文件（落在目标卷），再独占落位
	tmpPath, stageErr := stageFileToSiblingTemp(trashPath, dst)
	if stageErr != nil {
		return fmt.Errorf("从废纸篓复制文件失败: %w", stageErr)
	}
	if placeErr := placeFileNoReplace(tmpPath, dst); placeErr != nil {
		return removeResidual(tmpPath, fmt.Errorf("放回原位置失败: %w", placeErr))
	}
	syncDirBestEffort(filepath.Dir(dst))
	if err := os.Remove(trashPath); err != nil {
		return fmt.Errorf("清理废纸篓原件失败: %w（残留: %s）", err, trashPath)
	}
	return nil
}

// restoreStagePattern 返回目标文件的放回暂存文件命名规则（同目录、隐藏名、唯一后缀）。
func restoreStagePattern(dst string) (dir, prefix, suffix string) {
	base := filepath.Base(dst)
	return filepath.Dir(dst), "." + base + ".assetry-restore-", ".tmp"
}

// stageFileToSiblingTemp 把 src 复制到 dst 同目录的唯一暂存文件（保证落位改名不跨卷），
// 返回暂存文件实际路径。暂存文件由 os.CreateTemp 以 O_EXCL 创建，永远不截断已有文件；
// 建之前先清理同一目标此前崩溃遗留的旧暂存文件（只匹配本函数自己的命名规则）。
func stageFileToSiblingTemp(src, dst string) (string, error) {
	dir, prefix, suffix := restoreStagePattern(dst)
	sweepStaleRestoreStages(dir, prefix, suffix)
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := os.CreateTemp(dir, prefix+"*"+suffix)
	if err != nil {
		return "", err
	}
	tmpPath := out.Name()
	// os.CreateTemp 固定 0600；暂存文件会被改名成最终文件，权限保持与原实现一致（0644）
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

// sweepStaleRestoreStages 清理同一目录下匹配本函数命名规则的前次残留暂存文件。
// 只删「隐藏前缀 + 固定中缀 + .tmp 后缀」的文件，绝不碰用户或其他临时文件；
// 目录读不到时静默跳过（清理尽力而为，真正建暂存文件失败会显式报错）。
func sweepStaleRestoreStages(dir, prefix, suffix string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, prefix) && strings.HasSuffix(name, suffix) {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

// MoveToSystemTrash 把文件移入系统废纸篓并返回废纸篓内的实际路径。
// 供真实废纸篓集成实测（`assetry --trash-selftest`）调用，必须在 mygo 应用主循环内执行。
func MoveToSystemTrash(path string) (string, error) {
	return systemTrashService{}.MoveToTrash(path)
}

// restoreFileFromTrash 把废纸篓内的文件放回 desiredPath。放回前校验目标父目录的真实路径
// 必须在库内（符号链接指向库外时拒绝放回）；目标已存在时按「名 (2).ext」避让。返回最终落位路径。
func restoreFileFromTrash(trash TrashService, loc LibraryLocation, trashPath, desiredPath string) (string, error) {
	dir := filepath.Dir(desiredPath)
	if err := ensureParentWithinLibrary(loc, dir); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("创建放回目录失败: %w", err)
	}
	// MkdirAll 之后再次校验，防止目录在两步之间被换成符号链接
	if err := ensureParentWithinLibrary(loc, dir); err != nil {
		return "", err
	}
	base := filepath.Base(desiredPath)
	for n := 1; ; n++ {
		target := filepath.Join(dir, collisionName(base, n))
		err := trash.PutBack(trashPath, target)
		if err == nil {
			return target, nil
		}
		if errors.Is(err, errPathExists) {
			continue
		}
		return "", err
	}
}

// ensureParentWithinLibrary 校验目标父目录的真实路径在库内（解析符号链接后）。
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
