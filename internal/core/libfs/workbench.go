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

// MaxEditableTextBytes 是文件夹工作台允许直接编辑的单文件上限（2 MB）。
const MaxEditableTextBytes = 2 * 1024 * 1024

var (
	// ErrExternalConflict 表示文件在打开后已被外部程序修改（大小/时间/哈希与打开时基线不一致），
	// 保存会被立即拒绝，绝不静默覆盖用户或外部程序刚写入的内容。
	ErrExternalConflict = errors.New("文件已被外部程序修改，已阻止覆盖")
	// ErrFileTooLargeToEdit 表示目标文件超过 2 MB 直接编辑上限。
	ErrFileTooLargeToEdit = errors.New("文件超过 2 MB，暂不支持直接编辑")
	// ErrFileNotUTF8Text 表示文件不是合法 UTF-8 文本（如二进制文件），暂不支持直接编辑。
	ErrFileNotUTF8Text = errors.New("文件不是有效的 UTF-8 文本，暂不支持直接编辑")
)

// TextFileSnapshot 是一次文本文件读取/保存后的完整基线：
// 内容、字节数、文件 mtime（纳秒）与内容 sha256（小写十六进制）。
// 保存前用同一结构复验磁盘状态，三者任一不符即视为外部修改。
type TextFileSnapshot struct {
	Content string
	Size    int64
	MtimeNs int64
	Sha256  string
}

// HashTextContent 计算内容的 sha256 十六进制小写串（与 Sha256File 口径一致）。
func HashTextContent(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// normalizeMountRoot 校验挂载根非空并返回清理后的绝对路径。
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

// hasControlRune 判断字符串是否含控制字符（含换行、制表与 NUL）。
func hasControlRune(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// ValidateMountRelPath 校验挂载内 POSIX 相对路径：非空、非绝对路径、不含反斜杠与控制字符、
// 不含空片段以及「.」「..」片段（拒绝任何形式的越界与歧义路径）。
func ValidateMountRelPath(relPath string) error {
	if strings.TrimSpace(relPath) == "" {
		return fmt.Errorf("相对路径不能为空")
	}
	if strings.Contains(relPath, "\\") {
		return fmt.Errorf("相对路径不能包含反斜杠: %q", relPath)
	}
	if hasControlRune(relPath) {
		return fmt.Errorf("相对路径不能包含控制字符: %q", relPath)
	}
	if path.IsAbs(relPath) || strings.HasPrefix(relPath, "/") {
		return fmt.Errorf("相对路径不能是绝对路径: %q", relPath)
	}
	for _, seg := range strings.Split(relPath, "/") {
		switch seg {
		case "":
			return fmt.Errorf("相对路径不能包含空片段: %q", relPath)
		case ".", "..":
			return fmt.Errorf("相对路径不能包含「%s」片段: %q", seg, relPath)
		}
	}
	return nil
}

// ValidateMountEntryName 校验单层文件/目录名：非空、非「.」「..」、不含路径分隔符与控制字符、
// 不以「.」开头（隐藏项不参与工作台新建，也绝不允许顺手造出 .assetry 之类的隐藏目录）。
func ValidateMountEntryName(name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("名称不能为空")
	}
	if name == "." || name == ".." {
		return fmt.Errorf("名称不能是「%s」", name)
	}
	if strings.ContainsAny(name, "/\\") {
		return fmt.Errorf("名称不能包含路径分隔符: %q", name)
	}
	if hasControlRune(name) {
		return fmt.Errorf("名称不能包含控制字符: %q", name)
	}
	if strings.HasPrefix(name, ".") {
		return fmt.Errorf("名称不能以「.」开头（隐藏项不参与工作台新建）: %q", name)
	}
	return nil
}

// resolveMountPath 校验相对路径并把挂载根与目标绝对路径统一解析为真实路径作用域内的绝对路径。
func resolveMountPath(mountRoot, relPath string) (root string, absPath string, err error) {
	root, err = normalizeMountRoot(mountRoot)
	if err != nil {
		return "", "", err
	}
	if err := ValidateMountRelPath(relPath); err != nil {
		return "", "", err
	}
	absPath = filepath.Join(root, filepath.FromSlash(path.Clean(relPath)))
	within, wErr := RealPathWithin(root, absPath)
	if wErr != nil {
		return "", "", fmt.Errorf("复验目标真实路径失败: %w", wErr)
	}
	if !within {
		return "", "", fmt.Errorf("目标路径越出挂载目录，已拒绝: %s", relPath)
	}
	return root, absPath, nil
}

// relPathFromRoot 把挂载内绝对路径换算成 POSIX 相对路径，并复验没有越出挂载根。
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

// writeExclusiveFile 以 O_EXCL 独占创建文件并写入字节 + fsync；目标已存在时返回包裹 ErrPathExists 的错误，
// 绝不截断覆盖已有文件。写入失败时清理刚创建的文件，绝不留下半截残留。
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

// ReadEditableTextFile 读取挂载内文本文件的编辑基线（内容 + 大小 + mtime + sha256）：
// 相对路径与真实路径必须仍在挂载根内，目标必须是普通文件（非目录、非符号链接）、
// 不超过 2 MB 且是合法 UTF-8 文本。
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
		Content: string(raw),
		Size:    int64(len(raw)),
		MtimeNs: info.ModTime().UnixNano(),
		Sha256:  HashTextContent(raw),
	}, nil
}

// SaveEditableTextFileAtomic 原子保存挂载内文本文件：
//  1. 校验内容不超过 2 MB 且是合法 UTF-8；
//  2. 复验目标真实路径仍在挂载根内，且是普通文件；
//  3. 保存前复验打开时的三元组基线（大小 + mtime + sha256），任一不符或文件已消失立即返回
//     ErrExternalConflict，绝不静默覆盖外部程序的修改；
//  4. 同目录隐藏临时文件（.assetry-edit-*）写入 + fsync + rename 原子替换 + 目录 fsync。
func SaveEditableTextFileAtomic(mountRoot, relPath, content string, expected TextFileSnapshot) (TextFileSnapshot, error) {
	if len(content) > MaxEditableTextBytes {
		return TextFileSnapshot{}, fmt.Errorf("%w（待保存 %d 字节）", ErrFileTooLargeToEdit, len(content))
	}
	if !utf8.ValidString(content) {
		return TextFileSnapshot{}, ErrFileNotUTF8Text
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
	currentSHA := HashTextContent(raw)
	if int64(len(raw)) != expected.Size || info.ModTime().UnixNano() != expected.MtimeNs || !strings.EqualFold(currentSHA, expected.Sha256) {
		return TextFileSnapshot{}, fmt.Errorf("%w（磁盘文件的大小、修改时间或内容哈希与打开时基线不一致）", ErrExternalConflict)
	}

	dir := filepath.Dir(absPath)
	withinDir, wErr := RealPathWithin(root, dir)
	if wErr != nil || !withinDir {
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
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		return TextFileSnapshot{}, RemoveResidual(tmpPath, fmt.Errorf("写入编辑临时文件失败: %w", err))
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return TextFileSnapshot{}, RemoveResidual(tmpPath, fmt.Errorf("fsync 编辑临时文件失败: %w", err))
	}
	if err := tmp.Close(); err != nil {
		return TextFileSnapshot{}, RemoveResidual(tmpPath, fmt.Errorf("关闭编辑临时文件失败: %w", err))
	}
	if err := os.Chmod(tmpPath, perm); err != nil {
		return TextFileSnapshot{}, RemoveResidual(tmpPath, fmt.Errorf("设置编辑临时文件权限失败: %w", err))
	}
	// rename 前最后一次复验：防止基线校验与替换之间目标目录被换成指向挂载外的符号链接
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
		Content: content,
		Size:    int64(len(content)),
		MtimeNs: saved.ModTime().UnixNano(),
		Sha256:  HashTextContent([]byte(content)),
	}, nil
}

// SaveTextFileCopyAtomic 在冲突时把内容另存为原文件同目录下的副本：
// 以「<主干> (冲突副本)<扩展名>」起名，逐个尝试 O_EXCL 独占创建（绝不覆盖已有文件），
// 写入 + fsync + 目录 fsync 后返回新相对路径、绝对路径与新基线。
func SaveTextFileCopyAtomic(mountRoot, origRelPath, content string) (newRelPath string, absPath string, snap TextFileSnapshot, err error) {
	if len(content) > MaxEditableTextBytes {
		return "", "", TextFileSnapshot{}, fmt.Errorf("%w（待保存 %d 字节）", ErrFileTooLargeToEdit, len(content))
	}
	if !utf8.ValidString(content) {
		return "", "", TextFileSnapshot{}, ErrFileNotUTF8Text
	}
	root, origAbsPath, err := resolveMountPath(mountRoot, origRelPath)
	if err != nil {
		return "", "", TextFileSnapshot{}, err
	}
	dir := filepath.Dir(origAbsPath)
	if within, wErr := RealPathWithin(root, dir); wErr != nil || !within {
		return "", "", TextFileSnapshot{}, fmt.Errorf("目标目录真实路径越出挂载目录，已拒绝另存副本: %s", dir)
	}
	base := filepath.Base(origAbsPath)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	candidateBase := stem + " (冲突副本)" + ext
	data := []byte(content)
	for n := 1; n <= 10000; n++ {
		name := CollisionName(candidateBase, n)
		dst := filepath.Join(dir, name)
		within, wErr := RealPathWithin(root, dst)
		if wErr != nil || !within {
			return "", "", TextFileSnapshot{}, fmt.Errorf("副本目标真实路径越出挂载目录，已拒绝: %s", dst)
		}
		writeErr := writeExclusiveFile(dst, data, 0o644)
		if writeErr != nil {
			if errors.Is(writeErr, ErrPathExists) {
				continue
			}
			return "", "", TextFileSnapshot{}, writeErr
		}
		SyncDirBestEffort(dir)
		rel, relErr := relPathFromRoot(root, dst)
		if relErr != nil {
			return "", "", TextFileSnapshot{}, relErr
		}
		info, statErr := os.Stat(dst)
		if statErr != nil {
			return "", "", TextFileSnapshot{}, fmt.Errorf("读取副本文件状态失败: %w", statErr)
		}
		return rel, dst, TextFileSnapshot{
			Content: content,
			Size:    int64(len(content)),
			MtimeNs: info.ModTime().UnixNano(),
			Sha256:  HashTextContent(data),
		}, nil
	}
	return "", "", TextFileSnapshot{}, fmt.Errorf("同名冲突副本过多，无法为 %s 分配可用文件名", origRelPath)
}

// CreateSubdirInMount 在挂载内新建单层子目录：目录名与父相对路径都严格校验，
// 创建前后复验真实路径仍在挂载根内（符号链接逃逸一律拒绝），返回新目录的 POSIX 相对路径。
func CreateSubdirInMount(mountRoot, parentRelDir, dirName string) (string, error) {
	root, err := normalizeMountRoot(mountRoot)
	if err != nil {
		return "", err
	}
	if err := ValidateMountEntryName(dirName); err != nil {
		return "", err
	}
	parentAbs := root
	parentRel := ""
	if strings.TrimSpace(parentRelDir) != "" {
		if err := ValidateMountRelPath(parentRelDir); err != nil {
			return "", err
		}
		parentAbs = filepath.Join(root, filepath.FromSlash(path.Clean(parentRelDir)))
		parentRel = path.Clean(parentRelDir)
	}
	if within, wErr := RealPathWithin(root, parentAbs); wErr != nil || !within {
		return "", fmt.Errorf("父目录真实路径越出挂载目录，已拒绝新建目录: %s", parentRelDir)
	}
	parentInfo, statErr := os.Stat(parentAbs)
	if statErr != nil {
		return "", fmt.Errorf("父目录不存在或不可访问: %w", statErr)
	}
	if !parentInfo.IsDir() {
		return "", fmt.Errorf("父路径不是目录: %s", parentRelDir)
	}

	target := filepath.Join(parentAbs, dirName)
	if within, wErr := RealPathWithin(root, target); wErr != nil || !within {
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
	if within, wErr := RealPathWithin(root, target); wErr != nil || !within {
		_ = os.Remove(target)
		return "", fmt.Errorf("新建目录后的真实路径越出挂载目录，已回滚: %s", target)
	}
	SyncDirBestEffort(parentAbs)
	rel := dirName
	if parentRel != "" {
		rel = path.Join(parentRel, dirName)
	}
	return rel, nil
}

// EnsureSubdirsInMount 逐段校验并创建挂载内多级目录（如日记库的 YYYY/MM）：
// 每一段都先复验真实路径仍在挂载根内再创建，绝不接受「.」「..」或隐藏目录名，
// 也绝不在用户挂载目录内造出 .assetry 之类的隐藏目录。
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
	segments := strings.Split(path.Clean(filepath.ToSlash(trimmed)), "/")
	cur := root
	for _, seg := range segments {
		if err := ValidateMountEntryName(seg); err != nil {
			return err
		}
		cur = filepath.Join(cur, seg)
		if within, wErr := RealPathWithin(root, cur); wErr != nil || !within {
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

// CreateNewFileInMount 在挂载内的指定相对目录（空串表示挂载根）下独占新建文件：
// 目标文件名从 desiredFileName 起逐个尝试冲突后缀，O_EXCL 创建 + fsync + 目录 fsync，
// 绝不覆盖已有文件，并在创建前后复验真实路径仍在挂载根内。返回最终相对路径与绝对路径。
func CreateNewFileInMount(mountRoot, relDir, desiredFileName string, initialContent []byte) (finalRelPath string, absPath string, err error) {
	root, err := normalizeMountRoot(mountRoot)
	if err != nil {
		return "", "", err
	}
	if err := ValidateMountEntryName(desiredFileName); err != nil {
		return "", "", err
	}
	dirAbs := root
	dirRel := ""
	if strings.TrimSpace(relDir) != "" {
		if err := ValidateMountRelPath(relDir); err != nil {
			return "", "", err
		}
		dirAbs = filepath.Join(root, filepath.FromSlash(path.Clean(relDir)))
		dirRel = path.Clean(relDir)
	}
	if within, wErr := RealPathWithin(root, dirAbs); wErr != nil || !within {
		return "", "", fmt.Errorf("目标目录真实路径越出挂载目录，已拒绝新建文件: %s", relDir)
	}
	dirInfo, statErr := os.Stat(dirAbs)
	if statErr != nil {
		return "", "", fmt.Errorf("目标目录不存在或不可访问: %w", statErr)
	}
	if !dirInfo.IsDir() {
		return "", "", fmt.Errorf("目标路径不是目录: %s", relDir)
	}
	for n := 1; n <= 10000; n++ {
		name := CollisionName(desiredFileName, n)
		target := filepath.Join(dirAbs, name)
		if within, wErr := RealPathWithin(root, target); wErr != nil || !within {
			return "", "", fmt.Errorf("新建文件的目标真实路径越出挂载目录，已拒绝: %s", target)
		}
		writeErr := writeExclusiveFile(target, initialContent, 0o644)
		if writeErr != nil {
			if errors.Is(writeErr, ErrPathExists) {
				continue
			}
			return "", "", writeErr
		}
		SyncDirBestEffort(dirAbs)
		rel := name
		if dirRel != "" {
			rel = path.Join(dirRel, name)
		}
		return rel, target, nil
	}
	return "", "", fmt.Errorf("同名文件过多，无法为 %s 分配可用文件名", desiredFileName)
}

// RenameFileInMount 在挂载内原地重命名文件（纯文件名，不含路径）：同目录不同名时用硬链接独占落位，
// 目标已存在则拒绝覆盖；仅大小写变化（APFS 大小写不敏感卷上 os.SameFile 为真）时走同目录随机中转名
// 两步 rename。源与目标真实路径都必须仍在挂载根内。
func RenameFileInMount(mountRoot, oldRelPath, newFileName string) (newRelPath string, newAbsPath string, err error) {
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
	if within, wErr := RealPathWithin(root, dir); wErr != nil || !within {
		return "", "", fmt.Errorf("原文件所在目录真实路径越出挂载目录，已拒绝: %s", dir)
	}
	oldRelDir := path.Dir(path.Clean(filepath.ToSlash(oldRelPath)))
	if oldRelDir == "." {
		oldRelDir = ""
	}
	newAbs := filepath.Join(dir, newFileName)
	if within, wErr := RealPathWithin(root, newAbs); wErr != nil || !within {
		return "", "", fmt.Errorf("重命名目标真实路径越出挂载目录，已拒绝: %s", newFileName)
	}
	if newAbs == oldAbsPath {
		return path.Clean(filepath.ToSlash(oldRelPath)), oldAbsPath, nil
	}
	newRel := newFileName
	if oldRelDir != "" {
		newRel = path.Join(oldRelDir, newFileName)
	}

	// 目标已存在且与源是同一个文件：仅当文件名仅大小写不同且非符号链接时，走同目录随机中转名两步 rename
	// 使用 os.Lstat 避免穿透符号链接，并校验 EqualFold 防止不同名的硬链接被误当成大小写改名而覆盖。
	if targetInfo, statErr := os.Lstat(newAbs); statErr == nil &&
		targetInfo.Mode()&os.ModeSymlink == 0 &&
		oldInfo.Mode()&os.ModeSymlink == 0 &&
		os.SameFile(oldInfo, targetInfo) &&
		strings.EqualFold(filepath.Base(oldAbsPath), filepath.Base(newAbs)) {
		tmp, createErr := os.CreateTemp(dir, ".assetry-rename-*")
		if createErr != nil {
			return "", "", fmt.Errorf("创建改大小写中转文件失败: %w", createErr)
		}
		tmpPath := tmp.Name()
		if closeErr := tmp.Close(); closeErr != nil {
			return "", "", RemoveResidual(tmpPath, fmt.Errorf("关闭改大小写中转文件失败: %w", closeErr))
		}
		if rmErr := os.Remove(tmpPath); rmErr != nil {
			return "", "", fmt.Errorf("清理改大小写中转文件失败: %w", rmErr)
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

	// 独占落位：内核按卷规则判重（大小写与 NFC/NFD 差异），目标已存在时返回 ErrPathExists，绝不覆盖
	if err := PlaceFileNoReplace(oldAbsPath, newAbs); err != nil {
		if errors.Is(err, ErrPathExists) {
			return "", "", fmt.Errorf("目标文件已存在，已拒绝覆盖: %s", newFileName)
		}
		return "", "", fmt.Errorf("重命名文件失败: %w", err)
	}
	SyncDirBestEffort(dir)
	if within, wErr := RealPathWithin(root, newAbs); wErr != nil || !within {
		return "", "", fmt.Errorf("重命名后的真实路径越出挂载目录（原文件已改名: %s）", newRel)
	}
	return newRel, newAbs, nil
}
