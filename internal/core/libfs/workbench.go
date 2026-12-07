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
	Content string
	Size    int64
	MtimeNs int64
	Sha256  string
}

func HashTextContent(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

func normalizeMountRoot(mountRoot string) (string, error) {
	trimmed := strings.TrimSpace(mountRoot)
	if trimmed == "" {
		return "", fmt.Errorf("挂载目录路径为空")
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return "", fmt.Errorf("解析挂载目录路径失败: %w", err)
	}
	return filepath.Clean(abs), nil
}

func hasControlRune(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// ValidateMountRelPath 校验挂载内 POSIX 相对路径。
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

// ValidateMountEntryName 校验单层普通文件或目录名（禁止隐藏名、分隔符与控制字符）。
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
	within, err := RealPathWithin(root, absPath)
	if err != nil {
		return "", "", fmt.Errorf("复验目标真实路径失败: %w", err)
	}
	if !within {
		return "", "", fmt.Errorf("目标路径越出挂载目录，已拒绝: %s", relPath)
	}
	return root, absPath, nil
}

func resolveMountDir(mountRoot, relDir, action string) (root, dirAbs, dirRel string, err error) {
	root, err = normalizeMountRoot(mountRoot)
	if err != nil {
		return "", "", "", err
	}
	dirAbs = root
	if strings.TrimSpace(relDir) != "" {
		if err := ValidateMountRelPath(relDir); err != nil {
			return "", "", "", err
		}
		dirRel = path.Clean(relDir)
		dirAbs = filepath.Join(root, filepath.FromSlash(dirRel))
	}
	if within, wErr := RealPathWithin(root, dirAbs); wErr != nil || !within {
		return "", "", "", fmt.Errorf("目标目录真实路径越出挂载目录，已拒绝%s: %s", action, relDir)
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

func relPathFromRoot(root, absPath string) (string, error) {
	rel, err := filepath.Rel(root, absPath)
	if err != nil {
		return "", fmt.Errorf("计算挂载内相对路径失败: %w", err)
	}
	rel = filepath.ToSlash(rel)
	if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", fmt.Errorf("目标路径越出挂载目录，已拒绝: %s", absPath)
	}
	return rel, nil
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

// ReadEditableTextFile 读取 2MB 内合法 UTF-8 文本文件的编辑基线。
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
	return TextFileSnapshot{
		Content: string(raw), Size: int64(len(raw)), MtimeNs: info.ModTime().UnixNano(), Sha256: HashTextContent(raw),
	}, nil
}

// SaveEditableTextFileAtomic 复验三元组基线后原子保存文本文件，防外部修改被覆盖。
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
	if within, err := RealPathWithin(root, dir); err != nil || !within {
		return TextFileSnapshot{}, fmt.Errorf("目标目录真实路径越出挂载目录，已拒绝保存: %s", dir)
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
	if within, err := RealPathWithin(root, absPath); err != nil || !within {
		return TextFileSnapshot{}, RemoveResidual(tmpPath, fmt.Errorf("保存前复验目标真实路径失败，已拒绝覆盖: %s", relPath))
	}
	if err := os.Rename(tmpPath, absPath); err != nil {
		return TextFileSnapshot{}, RemoveResidual(tmpPath, fmt.Errorf("原子替换文件失败: %w", err))
	}
	SyncDirBestEffort(dir)
	saved, err := os.Stat(absPath)
	if err != nil {
		return TextFileSnapshot{}, fmt.Errorf("保存后读取文件状态失败: %w", err)
	}
	return TextFileSnapshot{
		Content: content, Size: int64(len(content)), MtimeNs: saved.ModTime().UnixNano(), Sha256: HashTextContent([]byte(content)),
	}, nil
}

// SaveTextFileCopyAtomic 冲突时在同目录独占另存「(冲突副本)」文本文件。
func SaveTextFileCopyAtomic(mountRoot, origRelPath, content string) (string, string, TextFileSnapshot, error) {
	if err := validateEditableContent(content); err != nil {
		return "", "", TextFileSnapshot{}, err
	}
	root, origAbsPath, err := resolveMountPath(mountRoot, origRelPath)
	if err != nil {
		return "", "", TextFileSnapshot{}, err
	}
	dir := filepath.Dir(origAbsPath)
	if within, err := RealPathWithin(root, dir); err != nil || !within {
		return "", "", TextFileSnapshot{}, fmt.Errorf("目标目录真实路径越出挂载目录，已拒绝另存副本: %s", dir)
	}
	base := filepath.Base(origAbsPath)
	ext := filepath.Ext(base)
	candidateBase := strings.TrimSuffix(base, ext) + " (冲突副本)" + ext
	data := []byte(content)
	for n := 1; n <= 10000; n++ {
		dst := filepath.Join(dir, CollisionName(candidateBase, n))
		if within, err := RealPathWithin(root, dst); err != nil || !within {
			return "", "", TextFileSnapshot{}, fmt.Errorf("副本目标真实路径越出挂载目录，已拒绝: %s", dst)
		}
		if err := writeExclusiveFile(dst, data, 0o644); err != nil {
			if errors.Is(err, ErrPathExists) {
				continue
			}
			return "", "", TextFileSnapshot{}, err
		}
		SyncDirBestEffort(dir)
		rel, err := relPathFromRoot(root, dst)
		if err != nil {
			return "", "", TextFileSnapshot{}, err
		}
		info, err := os.Stat(dst)
		if err != nil {
			return "", "", TextFileSnapshot{}, fmt.Errorf("读取副本文件状态失败: %w", err)
		}
		return rel, dst, TextFileSnapshot{
			Content: content, Size: int64(len(content)), MtimeNs: info.ModTime().UnixNano(), Sha256: HashTextContent(data),
		}, nil
	}
	return "", "", TextFileSnapshot{}, fmt.Errorf("同名冲突副本过多，无法为 %s 分配可用文件名", origRelPath)
}

// CreateSubdirInMount 在挂载内安全新建单层子目录。
func CreateSubdirInMount(mountRoot, parentRelDir, dirName string) (string, error) {
	if err := ValidateMountEntryName(dirName); err != nil {
		return "", err
	}
	root, parentAbs, parentRel, err := resolveMountDir(mountRoot, parentRelDir, "新建目录")
	if err != nil {
		return "", err
	}
	target := filepath.Join(parentAbs, dirName)
	if within, err := RealPathWithin(root, target); err != nil || !within {
		return "", fmt.Errorf("新建目录的目标真实路径越出挂载目录，已拒绝: %s", target)
	}
	if _, err := os.Lstat(target); err == nil {
		return "", fmt.Errorf("同名目录或文件已存在，已拒绝覆盖: %s", dirName)
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("检查目标目录失败: %w", err)
	}
	if err := os.Mkdir(target, 0o755); err != nil {
		return "", fmt.Errorf("创建目录失败: %w", err)
	}
	if within, err := RealPathWithin(root, target); err != nil || !within {
		_ = os.Remove(target)
		return "", fmt.Errorf("新建目录后的真实路径越出挂载目录，已回滚: %s", target)
	}
	SyncDirBestEffort(parentAbs)
	if parentRel != "" {
		return path.Join(parentRel, dirName), nil
	}
	return dirName, nil
}

// EnsureSubdirsInMount 逐段校验并创建挂载内多级子目录。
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
		if within, err := RealPathWithin(root, cur); err != nil || !within {
			return fmt.Errorf("子目录真实路径越出挂载目录，已拒绝创建: %s", cur)
		}
		info, statErr := os.Lstat(cur)
		switch {
		case statErr == nil:
			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("子目录是符号链接，已拒绝继续写入: %s", cur)
			}
			if !info.IsDir() {
				return fmt.Errorf("同名条目已存在但不是目录: %s", cur)
			}
		case os.IsNotExist(statErr):
			if err := os.Mkdir(cur, 0o755); err != nil {
				return fmt.Errorf("创建子目录失败: %w", err)
			}
			SyncDirBestEffort(filepath.Dir(cur))
		default:
			return fmt.Errorf("检查子目录失败: %w", statErr)
		}
	}
	return nil
}

// CreateNewFileInMount 在挂载内独占新建文件，冲突自动避让。
func CreateNewFileInMount(mountRoot, relDir, desiredFileName string, initialContent []byte) (string, string, error) {
	if err := ValidateMountEntryName(desiredFileName); err != nil {
		return "", "", err
	}
	root, dirAbs, dirRel, err := resolveMountDir(mountRoot, relDir, "新建文件")
	if err != nil {
		return "", "", err
	}
	for n := 1; n <= 10000; n++ {
		name := CollisionName(desiredFileName, n)
		target := filepath.Join(dirAbs, name)
		if within, err := RealPathWithin(root, target); err != nil || !within {
			return "", "", fmt.Errorf("新建文件的目标真实路径越出挂载目录，已拒绝: %s", target)
		}
		if err := writeExclusiveFile(target, initialContent, 0o644); err != nil {
			if errors.Is(err, ErrPathExists) {
				continue
			}
			return "", "", err
		}
		SyncDirBestEffort(dirAbs)
		if dirRel != "" {
			return path.Join(dirRel, name), target, nil
		}
		return name, target, nil
	}
	return "", "", fmt.Errorf("同名文件过多，无法为 %s 分配可用文件名", desiredFileName)
}

// RenameFileInMount 在挂载内原地安全重命名文件（独占禁覆盖，支持仅大小写变更两步 rename）。
func RenameFileInMount(mountRoot, oldRelPath, newFileName string) (string, string, error) {
	root, oldAbsPath, err := resolveMountPath(mountRoot, oldRelPath)
	if err != nil {
		return "", "", err
	}
	if err := ValidateMountEntryName(newFileName); err != nil {
		return "", "", err
	}
	oldInfo, err := os.Lstat(oldAbsPath)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "", fmt.Errorf("原文件不存在，无法重命名: %s", oldRelPath)
		}
		return "", "", fmt.Errorf("读取原文件信息失败: %w", err)
	}
	if !oldInfo.Mode().IsRegular() {
		return "", "", fmt.Errorf("目标不是普通文件，暂不支持重命名: %s", oldRelPath)
	}
	dir := filepath.Dir(oldAbsPath)
	if within, err := RealPathWithin(root, dir); err != nil || !within {
		return "", "", fmt.Errorf("原文件所在目录真实路径越出挂载目录，已拒绝: %s", dir)
	}
	newAbs := filepath.Join(dir, newFileName)
	if within, err := RealPathWithin(root, newAbs); err != nil || !within {
		return "", "", fmt.Errorf("重命名目标真实路径越出挂载目录，已拒绝: %s", newFileName)
	}
	if newAbs == oldAbsPath {
		return path.Clean(filepath.ToSlash(oldRelPath)), oldAbsPath, nil
	}
	oldRelDir := path.Dir(path.Clean(filepath.ToSlash(oldRelPath)))
	newRel := newFileName
	if oldRelDir != "." {
		newRel = path.Join(oldRelDir, newFileName)
	}

	if targetInfo, statErr := os.Lstat(newAbs); statErr == nil &&
		targetInfo.Mode()&os.ModeSymlink == 0 && oldInfo.Mode()&os.ModeSymlink == 0 &&
		os.SameFile(oldInfo, targetInfo) && strings.EqualFold(filepath.Base(oldAbsPath), filepath.Base(newAbs)) {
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
		if err := os.Rename(oldAbsPath, tmpPath); err != nil {
			return "", "", fmt.Errorf("改大小写第一步改名失败: %w", err)
		}
		if err := os.Rename(tmpPath, newAbs); err != nil {
			if undoErr := os.Rename(tmpPath, oldAbsPath); undoErr != nil {
				return "", "", fmt.Errorf("改大小写第二步改名失败: %v（回滚也失败，文件当前名为 %s）", err, tmpPath)
			}
			return "", "", fmt.Errorf("改大小写第二步改名失败: %w", err)
		}
		SyncDirBestEffort(dir)
		return newRel, newAbs, nil
	}

	if err := PlaceFileNoReplace(oldAbsPath, newAbs); err != nil {
		if errors.Is(err, ErrPathExists) {
			return "", "", fmt.Errorf("目标文件已存在，已拒绝覆盖: %s", newFileName)
		}
		return "", "", fmt.Errorf("重命名文件失败: %w", err)
	}
	SyncDirBestEffort(dir)
	if within, err := RealPathWithin(root, newAbs); err != nil || !within {
		return "", "", fmt.Errorf("重命名后的真实路径越出挂载目录（原文件已改名: %s）", newRel)
	}
	return newRel, newAbs, nil
}
