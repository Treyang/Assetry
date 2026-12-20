package libfs

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const MaxEditableTextBytes = 2 * 1024 * 1024

var (
	ErrExternalConflict   = errors.New("文件已被外部程序修改，已阻止覆盖")
	ErrFileTooLargeToEdit = errors.New("文件超过 2 MB，暂不支持直接编辑")
	ErrFileNotUTF8Text    = errors.New("文件不是有效的 UTF-8 文本，暂不支持直接编辑")
)

type TextFileSnapshot struct {
	Content, Sha256 string
	Size, MtimeNs   int64
}

func HashTextContent(content []byte) string {
	s := sha256.Sum256(content)
	return hex.EncodeToString(s[:])
}

func normalizeMountRoot(mountRoot string) (string, error) {
	t := strings.TrimSpace(mountRoot)
	if t == "" {
		return "", fmt.Errorf("挂载目录路径为空")
	}
	abs, err := filepath.Abs(t)
	if err != nil {
		return "", fmt.Errorf("解析挂载目录路径失败: %w", err)
	}
	return filepath.Clean(abs), nil
}

func hasControlRune(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0
}

func requireWithin(root, target, msg string) error {
	if within, err := RealPathWithin(root, target); err != nil || !within {
		return fmt.Errorf("%s: %s", msg, target)
	}
	return nil
}

func ValidateMountRelPath(relPath string) error {
	switch {
	case strings.TrimSpace(relPath) == "":
		return fmt.Errorf("相对路径不能为空")
	case strings.Contains(relPath, "\\"):
		return fmt.Errorf("相对路径不能包含反斜杠: %q", relPath)
	case hasControlRune(relPath):
		return fmt.Errorf("相对路径不能包含控制字符: %q", relPath)
	case path.IsAbs(relPath) || strings.HasPrefix(relPath, "/"):
		return fmt.Errorf("相对路径不能是绝对路径: %q", relPath)
	}
	for _, seg := range strings.Split(relPath, "/") {
		if seg == "" {
			return fmt.Errorf("相对路径不能包含空片段: %q", relPath)
		}
		if seg == "." || seg == ".." {
			return fmt.Errorf("相对路径不能包含「%s」片段: %q", seg, relPath)
		}
	}
	return nil
}

func ValidateMountEntryName(name string) error {
	switch {
	case strings.TrimSpace(name) == "":
		return fmt.Errorf("名称不能为空")
	case name == "." || name == "..":
		return fmt.Errorf("名称不能是「%s」", name)
	case strings.ContainsAny(name, "/\\"):
		return fmt.Errorf("名称不能包含路径分隔符: %q", name)
	case hasControlRune(name):
		return fmt.Errorf("名称不能包含控制字符: %q", name)
	case strings.HasPrefix(name, "."):
		return fmt.Errorf("名称不能以「.」开头（隐藏项不参与工作台新建）: %q", name)
	}
	return nil
}

func resolveMountPath(mountRoot, relPath string) (string, string, error) {
	root, err := normalizeMountRoot(mountRoot)
	if err != nil {
		return "", "", err
	}
	if err := ValidateMountRelPath(relPath); err != nil {
		return "", "", err
	}
	absPath := filepath.Join(root, filepath.FromSlash(path.Clean(relPath)))
	if err := requireWithin(root, absPath, "目标路径越出挂载目录，已拒绝"); err != nil {
		return "", "", err
	}
	return root, absPath, nil
}

func resolveMountDir(mountRoot, relDir, action string) (root, dirAbs, dirRel string, err error) {
	if root, err = normalizeMountRoot(mountRoot); err != nil {
		return "", "", "", err
	}
	dirAbs = root
	if strings.TrimSpace(relDir) != "" {
		if err = ValidateMountRelPath(relDir); err != nil {
			return "", "", "", err
		}
		dirRel = path.Clean(relDir)
		dirAbs = filepath.Join(root, filepath.FromSlash(dirRel))
	}
	if err = requireWithin(root, dirAbs, "目标目录真实路径越出挂载目录，已拒绝"+action); err != nil {
		return "", "", "", err
	}
	info, statErr := os.Stat(dirAbs)
	if statErr != nil {
		return "", "", "", fmt.Errorf("目标目录不存在或不可访问: %w", statErr)
	}
	if !info.IsDir() {
		return "", "", "", fmt.Errorf("目标路径不是目录: %s", relDir)
	}
	return root, dirAbs, dirRel, nil
}

func validateEditableContent(content string) error {
	if len(content) > MaxEditableTextBytes {
		return fmt.Errorf("%w（待保存 %d 字节）", ErrFileTooLargeToEdit, len(content))
	}
	if !utf8.ValidString(content) {
		return ErrFileNotUTF8Text
	}
	return nil
}

func writeExclusiveFile(absPath string, data []byte, perm os.FileMode) error {
	out, err := os.OpenFile(absPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%s: %w", absPath, ErrPathExists)
		}
		return fmt.Errorf("独占创建文件失败: %w", err)
	}
	if _, err := out.Write(data); err != nil {
		_ = out.Close()
		return RemoveResidual(absPath, fmt.Errorf("写入文件失败: %w", err))
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return RemoveResidual(absPath, fmt.Errorf("fsync 文件失败: %w", err))
	}
	if err := out.Close(); err != nil {
		return RemoveResidual(absPath, fmt.Errorf("关闭文件失败: %w", err))
	}
	return nil
}

func createExclusiveCollision(root, dir, base string, data []byte) (string, string, error) {
	for n := 1; n <= 10000; n++ {
		name := CollisionName(base, n)
		dst := filepath.Join(dir, name)
		if err := requireWithin(root, dst, "目标真实路径越出挂载目录，已拒绝"); err != nil {
			return "", "", err
		}
		if err := writeExclusiveFile(dst, data, 0o644); err == nil {
			SyncDirBestEffort(dir)
			return name, dst, nil
		} else if !errors.Is(err, ErrPathExists) {
			return "", "", err
		}
	}
	return "", "", fmt.Errorf("同名文件过多，无法为 %s 分配可用文件名", base)
}

func ReadEditableTextFile(mountRoot, relPath string) (TextFileSnapshot, error) {
	_, absPath, err := resolveMountPath(mountRoot, relPath)
	if err != nil {
		return TextFileSnapshot{}, err
	}
	info, err := os.Lstat(absPath)
	if err != nil {
		if os.IsNotExist(err) {
			return TextFileSnapshot{}, fmt.Errorf("文件不存在，无法读取编辑基线: %s", relPath)
		}
		return TextFileSnapshot{}, fmt.Errorf("读取文件信息失败: %w", err)
	}
	if !info.Mode().IsRegular() {
		return TextFileSnapshot{}, fmt.Errorf("目标不是普通文件，暂不支持直接编辑: %s", relPath)
	}
	if info.Size() > MaxEditableTextBytes {
		return TextFileSnapshot{}, fmt.Errorf("%w（当前 %d 字节）", ErrFileTooLargeToEdit, info.Size())
	}
	raw, err := os.ReadFile(absPath)
	if err != nil {
		return TextFileSnapshot{}, fmt.Errorf("读取文件内容失败: %w", err)
	}
	if int64(len(raw)) > MaxEditableTextBytes {
		return TextFileSnapshot{}, fmt.Errorf("%w（读取到 %d 字节）", ErrFileTooLargeToEdit, len(raw))
	}
	if !utf8.Valid(raw) {
		return TextFileSnapshot{}, ErrFileNotUTF8Text
	}
	return TextFileSnapshot{Content: string(raw), Size: int64(len(raw)), MtimeNs: info.ModTime().UnixNano(), Sha256: HashTextContent(raw)}, nil
}

func SaveEditableTextFileAtomic(mountRoot, relPath, content string, expected TextFileSnapshot) (TextFileSnapshot, error) {
	if err := validateEditableContent(content); err != nil {
		return TextFileSnapshot{}, err
	}
	root, absPath, err := resolveMountPath(mountRoot, relPath)
	if err != nil {
		return TextFileSnapshot{}, err
	}
	info, err := os.Lstat(absPath)
	if err != nil {
		if os.IsNotExist(err) {
			return TextFileSnapshot{}, fmt.Errorf("%w（文件已不存在，可能被移动或删除）", ErrExternalConflict)
		}
		return TextFileSnapshot{}, fmt.Errorf("读取文件信息失败: %w", err)
	}
	if !info.Mode().IsRegular() {
		return TextFileSnapshot{}, fmt.Errorf("目标不是普通文件，暂不支持直接编辑: %s", relPath)
	}
	raw, err := os.ReadFile(absPath)
	if err != nil {
		return TextFileSnapshot{}, fmt.Errorf("保存前读取文件内容失败: %w", err)
	}
	if int64(len(raw)) != expected.Size || info.ModTime().UnixNano() != expected.MtimeNs || !strings.EqualFold(HashTextContent(raw), expected.Sha256) {
		return TextFileSnapshot{}, fmt.Errorf("%w（磁盘文件的大小、修改时间或内容哈希与打开时基线不一致）", ErrExternalConflict)
	}
	dir := filepath.Dir(absPath)
	if err := requireWithin(root, dir, "目标目录真实路径越出挂载目录，已拒绝保存"); err != nil {
		return TextFileSnapshot{}, err
	}
	perm := info.Mode().Perm()
	if perm == 0 {
		perm = 0o644
	}
	tmp, err := os.CreateTemp(dir, ".assetry-edit-*")
	if err != nil {
		return TextFileSnapshot{}, fmt.Errorf("创建编辑临时文件失败: %w", err)
	}
	tmpPath := tmp.Name()
	if err := copyIntoStagedFile(strings.NewReader(content), tmp, tmpPath); err != nil {
		return TextFileSnapshot{}, err
	}
	if err := os.Chmod(tmpPath, perm); err != nil {
		return TextFileSnapshot{}, RemoveResidual(tmpPath, fmt.Errorf("设置编辑临时文件权限失败: %w", err))
	}
	if err := requireWithin(root, absPath, "保存前复验目标真实路径失败，已拒绝覆盖"); err != nil {
		return TextFileSnapshot{}, RemoveResidual(tmpPath, err)
	}
	if err := os.Rename(tmpPath, absPath); err != nil {
		return TextFileSnapshot{}, RemoveResidual(tmpPath, fmt.Errorf("原子替换文件失败: %w", err))
	}
	SyncDirBestEffort(dir)
	saved, err := os.Stat(absPath)
	if err != nil {
		return TextFileSnapshot{}, fmt.Errorf("保存后读取文件状态失败: %w", err)
	}
	return TextFileSnapshot{Content: content, Size: int64(len(content)), MtimeNs: saved.ModTime().UnixNano(), Sha256: HashTextContent([]byte(content))}, nil
}

func SaveTextFileCopyAtomic(mountRoot, origRelPath, content string) (string, string, TextFileSnapshot, error) {
	if err := validateEditableContent(content); err != nil {
		return "", "", TextFileSnapshot{}, err
	}
	root, origAbs, err := resolveMountPath(mountRoot, origRelPath)
	if err != nil {
		return "", "", TextFileSnapshot{}, err
	}
	dir := filepath.Dir(origAbs)
	if err := requireWithin(root, dir, "目标目录真实路径越出挂载目录，已拒绝另存副本"); err != nil {
		return "", "", TextFileSnapshot{}, err
	}
	base := filepath.Base(origAbs)
	ext := filepath.Ext(base)
	data := []byte(content)
	_, dst, err := createExclusiveCollision(root, dir, strings.TrimSuffix(base, ext)+" (冲突副本)"+ext, data)
	if err != nil {
		return "", "", TextFileSnapshot{}, err
	}
	rel, err := filepath.Rel(root, dst)
	if err != nil {
		return "", "", TextFileSnapshot{}, fmt.Errorf("计算挂载内相对路径失败: %w", err)
	}
	rel = filepath.ToSlash(rel)
	if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", "", TextFileSnapshot{}, fmt.Errorf("目标路径越出挂载目录，已拒绝: %s", dst)
	}
	info, err := os.Stat(dst)
	if err != nil {
		return "", "", TextFileSnapshot{}, fmt.Errorf("读取副本文件状态失败: %w", err)
	}
	return rel, dst, TextFileSnapshot{Content: content, Size: int64(len(content)), MtimeNs: info.ModTime().UnixNano(), Sha256: HashTextContent(data)}, nil
}

func CreateSubdirInMount(mountRoot, parentRelDir, dirName string) (string, error) {
	if err := ValidateMountEntryName(dirName); err != nil {
		return "", err
	}
	root, parentAbs, parentRel, err := resolveMountDir(mountRoot, parentRelDir, "新建目录")
	if err != nil {
		return "", err
	}
	target := filepath.Join(parentAbs, dirName)
	if err := requireWithin(root, target, "新建目录的目标真实路径越出挂载目录，已拒绝"); err != nil {
		return "", err
	}
	if _, err := os.Lstat(target); err == nil {
		return "", fmt.Errorf("同名目录或文件已存在，已拒绝覆盖: %s", dirName)
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("检查目标目录失败: %w", err)
	}
	if err := os.Mkdir(target, 0o755); err != nil {
		return "", fmt.Errorf("创建目录失败: %w", err)
	}
	if err := requireWithin(root, target, "新建目录后的真实路径越出挂载目录，已回滚"); err != nil {
		_ = os.Remove(target)
		return "", err
	}
	SyncDirBestEffort(parentAbs)
	if parentRel != "" {
		return path.Join(parentRel, dirName), nil
	}
	return dirName, nil
}

func EnsureSubdirsInMount(mountRoot, relDir string) error {
	root, err := normalizeMountRoot(mountRoot)
	if err != nil {
		return err
	}
	trimmed := strings.TrimSpace(relDir)
	if trimmed == "" {
		return nil
	}
	if err := ValidateMountRelPath(trimmed); err != nil {
		return err
	}
	cur := root
	for _, seg := range strings.Split(path.Clean(filepath.ToSlash(trimmed)), "/") {
		if err := ValidateMountEntryName(seg); err != nil {
			return err
		}
		cur = filepath.Join(cur, seg)
		if err := requireWithin(root, cur, "子目录真实路径越出挂载目录，已拒绝创建"); err != nil {
			return err
		}
		if info, err := os.Lstat(cur); err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("子目录是符号链接，已拒绝继续写入: %s", cur)
			}
			if !info.IsDir() {
				return fmt.Errorf("同名条目已存在但不是目录: %s", cur)
			}
		} else if os.IsNotExist(err) {
			if err := os.Mkdir(cur, 0o755); err != nil {
				return fmt.Errorf("创建子目录失败: %w", err)
			}
			SyncDirBestEffort(filepath.Dir(cur))
		} else {
			return fmt.Errorf("检查子目录失败: %w", err)
		}
	}
	return nil
}

func CreateNewFileInMount(mountRoot, relDir, desiredFileName string, initialContent []byte) (string, string, error) {
	if err := ValidateMountEntryName(desiredFileName); err != nil {
		return "", "", err
	}
	root, dirAbs, dirRel, err := resolveMountDir(mountRoot, relDir, "新建文件")
	if err != nil {
		return "", "", err
	}
	name, dst, err := createExclusiveCollision(root, dirAbs, desiredFileName, initialContent)
	if err != nil {
		return "", "", err
	}
	if dirRel != "" {
		return path.Join(dirRel, name), dst, nil
	}
	return name, dst, nil
}

func RenameFileInMount(mountRoot, oldRelPath, newFileName string) (string, string, error) {
	root, oldAbs, err := resolveMountPath(mountRoot, oldRelPath)
	if err != nil {
		return "", "", err
	}
	if err := ValidateMountEntryName(newFileName); err != nil {
		return "", "", err
	}
	oldInfo, err := os.Lstat(oldAbs)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "", fmt.Errorf("原文件不存在，无法重命名: %s", oldRelPath)
		}
		return "", "", fmt.Errorf("读取原文件信息失败: %w", err)
	}
	if !oldInfo.Mode().IsRegular() {
		return "", "", fmt.Errorf("目标不是普通文件，暂不支持重命名: %s", oldRelPath)
	}
	dir := filepath.Dir(oldAbs)
	if err := requireWithin(root, dir, "原文件所在目录真实路径越出挂载目录，已拒绝"); err != nil {
		return "", "", err
	}
	newAbs := filepath.Join(dir, newFileName)
	if err := requireWithin(root, newAbs, "重命名目标真实路径越出挂载目录，已拒绝"); err != nil {
		return "", "", err
	}
	if newAbs == oldAbs {
		return path.Clean(filepath.ToSlash(oldRelPath)), oldAbs, nil
	}
	newRel := newFileName
	if oldRelDir := path.Dir(path.Clean(filepath.ToSlash(oldRelPath))); oldRelDir != "." {
		newRel = path.Join(oldRelDir, newFileName)
	}
	if tInfo, err := os.Lstat(newAbs); err == nil && tInfo.Mode()&os.ModeSymlink == 0 && oldInfo.Mode()&os.ModeSymlink == 0 &&
		os.SameFile(oldInfo, tInfo) && strings.EqualFold(filepath.Base(oldAbs), filepath.Base(newAbs)) {
		tmp, err := os.CreateTemp(dir, ".assetry-rename-*")
		if err != nil {
			return "", "", fmt.Errorf("创建改大小写中转文件失败: %w", err)
		}
		tmpPath := tmp.Name()
		if err := tmp.Close(); err != nil {
			return "", "", RemoveResidual(tmpPath, fmt.Errorf("关闭改大小写中转文件失败: %w", err))
		}
		if err := os.Remove(tmpPath); err != nil {
			return "", "", fmt.Errorf("清理改大小写中转文件失败: %w", err)
		}
		if err := os.Rename(oldAbs, tmpPath); err != nil {
			return "", "", fmt.Errorf("改大小写第一步改名失败: %w", err)
		}
		if err := os.Rename(tmpPath, newAbs); err != nil {
			if uErr := os.Rename(tmpPath, oldAbs); uErr != nil {
				return "", "", fmt.Errorf("改大小写第二步改名失败: %v（回滚也失败，文件当前名为 %s）", err, tmpPath)
			}
			return "", "", fmt.Errorf("改大小写第二步改名失败: %w", err)
		}
		SyncDirBestEffort(dir)
		return newRel, newAbs, nil
	}
	if err := PlaceFileNoReplace(oldAbs, newAbs); err != nil {
		if errors.Is(err, ErrPathExists) {
			return "", "", fmt.Errorf("目标文件已存在，已拒绝覆盖: %s", newFileName)
		}
		return "", "", fmt.Errorf("重命名文件失败: %w", err)
	}
	SyncDirBestEffort(dir)
	if err := requireWithin(root, newAbs, "重命名后的真实路径越出挂载目录"); err != nil {
		return "", "", err
	}
	return newRel, newAbs, nil
}
