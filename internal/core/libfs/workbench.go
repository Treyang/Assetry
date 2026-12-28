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

type tryErr struct{ err error }

func catchErr(errp *error) {
	if r := recover(); r != nil {
		if te, ok := r.(tryErr); ok {
			*errp = te.err
			return
		}
		panic(r)
	}
}
func check(err error) {
	if err != nil {
		panic(tryErr{err})
	}
}
func checkf(err error, format string, args ...any) {
	if err != nil {
		panic(tryErr{fmt.Errorf(format+": %w", append(args, err)...)})
	}
}
func must[T any](v T, err error) T { check(err); return v }
func mustWrap[T any](v T, err error) func(string, ...any) T {
	return func(format string, args ...any) T { checkf(err, format, args...); return v }
}
func guardf(bad bool, format string, args ...any) {
	if bad {
		panic(tryErr{fmt.Errorf(format, args...)})
	}
}
func pick[T any](cond bool, a, b T) T {
	if cond {
		return a
	}
	return b
}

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
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("相对路径包含非法片段 %q: %q", seg, relPath)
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
func resolveMountPath(mountRoot, relPath string) (root, absPath string, err error) {
	defer catchErr(&err)
	root = must(normalizeMountRoot(mountRoot))
	check(ValidateMountRelPath(relPath))
	absPath = filepath.Join(root, filepath.FromSlash(path.Clean(relPath)))
	return root, absPath, requireWithin(root, absPath, "目标路径越出挂载目录，已拒绝")
}
func resolveMountDir(mountRoot, relDir, action string) (root, dirAbs, dirRel string, err error) {
	defer catchErr(&err)
	root = must(normalizeMountRoot(mountRoot))
	dirAbs = root
	if strings.TrimSpace(relDir) != "" {
		check(ValidateMountRelPath(relDir))
		dirRel = path.Clean(relDir)
		dirAbs = filepath.Join(root, filepath.FromSlash(dirRel))
	}
	check(requireWithin(root, dirAbs, "目标目录真实路径越出挂载目录，已拒绝"+action))
	must(statDir(dirAbs, "目标目录"))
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
func createExclusiveCollision(root, dir, base string, data []byte) (string, string, error) {
	for n := 1; n <= 10000; n++ {
		name := CollisionName(base, n)
		dst := filepath.Join(dir, name)
		if err := requireWithin(root, dst, "目标真实路径越出挂载目录，已拒绝"); err != nil {
			return "", "", err
		}
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			if errors.Is(err, os.ErrExist) {
				continue
			}
			return "", "", fmt.Errorf("独占创建文件失败: %w", err)
		}
		if err := copyIntoStagedFile(strings.NewReader(string(data)), out, dst); err != nil {
			return "", "", err
		}
		SyncDirBestEffort(dir)
		return name, dst, nil
	}
	return "", "", fmt.Errorf("同名文件过多，无法为 %s 分配可用文件名", base)
}
func ReadEditableTextFile(mountRoot, relPath string) (snap TextFileSnapshot, err error) {
	defer catchErr(&err)
	_, absPath, rErr := resolveMountPath(mountRoot, relPath)
	check(rErr)
	info := must(lstatRegular(absPath, "文件不存在，无法读取编辑基线: "+relPath, "目标不是普通文件，暂不支持直接编辑: "+relPath))
	guardf(info.Size() > MaxEditableTextBytes, "%w（当前 %d 字节）", ErrFileTooLargeToEdit, info.Size())
	raw := mustWrap(os.ReadFile(absPath))("读取文件内容失败")
	guardf(int64(len(raw)) > MaxEditableTextBytes, "%w（读取到 %d 字节）", ErrFileTooLargeToEdit, len(raw))
	if !utf8.Valid(raw) {
		return TextFileSnapshot{}, ErrFileNotUTF8Text
	}
	return TextFileSnapshot{Content: string(raw), Size: int64(len(raw)), MtimeNs: info.ModTime().UnixNano(), Sha256: HashTextContent(raw)}, nil
}
func SaveEditableTextFileAtomic(mountRoot, relPath, content string, expected TextFileSnapshot) (snap TextFileSnapshot, err error) {
	defer catchErr(&err)
	check(validateEditableContent(content))
	root, absPath, rErr := resolveMountPath(mountRoot, relPath)
	check(rErr)
	info, lErr := os.Lstat(absPath)
	if lErr != nil {
		if os.IsNotExist(lErr) {
			return TextFileSnapshot{}, fmt.Errorf("%w（文件已不存在，可能被移动或删除）", ErrExternalConflict)
		}
		checkf(lErr, "读取文件信息失败")
	}
	guardf(!info.Mode().IsRegular(), "目标不是普通文件，暂不支持直接编辑: %s", relPath)
	raw := mustWrap(os.ReadFile(absPath))("保存前读取文件内容失败")
	guardf(int64(len(raw)) != expected.Size || info.ModTime().UnixNano() != expected.MtimeNs || !strings.EqualFold(HashTextContent(raw), expected.Sha256), "%w（磁盘文件的大小、修改时间或内容哈希与打开时基线不一致）", ErrExternalConflict)
	dir := filepath.Dir(absPath)
	check(requireWithin(root, dir, "目标目录真实路径越出挂载目录，已拒绝保存"))
	perm := pick(info.Mode().Perm() != 0, info.Mode().Perm(), os.FileMode(0o644))
	tmp := mustWrap(os.CreateTemp(dir, ".assetry-edit-*"))("创建编辑临时文件失败")
	tmpPath := tmp.Name()
	check(copyIntoStagedFile(strings.NewReader(content), tmp, tmpPath))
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
	saved := mustWrap(os.Stat(absPath))("保存后读取文件状态失败")
	return TextFileSnapshot{Content: content, Size: int64(len(content)), MtimeNs: saved.ModTime().UnixNano(), Sha256: HashTextContent([]byte(content))}, nil
}
func SaveTextFileCopyAtomic(mountRoot, origRelPath, content string) (rel, dst string, snap TextFileSnapshot, err error) {
	defer catchErr(&err)
	check(validateEditableContent(content))
	root, origAbs, rErr := resolveMountPath(mountRoot, origRelPath)
	check(rErr)
	dir := filepath.Dir(origAbs)
	check(requireWithin(root, dir, "目标目录真实路径越出挂载目录，已拒绝另存副本"))
	base, data := filepath.Base(origAbs), []byte(content)
	ext := filepath.Ext(base)
	_, dst, cErr := createExclusiveCollision(root, dir, strings.TrimSuffix(base, ext)+" (冲突副本)"+ext, data)
	check(cErr)
	rel = filepath.ToSlash(mustWrap(filepath.Rel(root, dst))("计算挂载内相对路径失败"))
	guardf(rel == "." || rel == ".." || strings.HasPrefix(rel, "../"), "目标路径越出挂载目录，已拒绝: %s", dst)
	info := mustWrap(os.Stat(dst))("读取副本文件状态失败")
	return rel, dst, TextFileSnapshot{Content: content, Size: int64(len(content)), MtimeNs: info.ModTime().UnixNano(), Sha256: HashTextContent(data)}, nil
}
func CreateSubdirInMount(mountRoot, parentRelDir, dirName string) (out string, err error) {
	defer catchErr(&err)
	check(ValidateMountEntryName(dirName))
	root, parentAbs, parentRel, rErr := resolveMountDir(mountRoot, parentRelDir, "新建目录")
	check(rErr)
	target := filepath.Join(parentAbs, dirName)
	check(requireWithin(root, target, "新建目录的目标真实路径越出挂载目录，已拒绝"))
	if _, lErr := os.Lstat(target); lErr == nil {
		return "", fmt.Errorf("同名目录或文件已存在，已拒绝覆盖: %s", dirName)
	} else if !os.IsNotExist(lErr) {
		checkf(lErr, "检查目标目录失败")
	}
	checkf(os.Mkdir(target, 0o755), "创建目录失败")
	if wErr := requireWithin(root, target, "新建目录后的真实路径越出挂载目录，已回滚"); wErr != nil {
		_ = os.Remove(target)
		return "", wErr
	}
	SyncDirBestEffort(parentAbs)
	return path.Join(parentRel, dirName), nil
}
func EnsureSubdirsInMount(mountRoot, relDir string) (err error) {
	defer catchErr(&err)
	root := must(normalizeMountRoot(mountRoot))
	trimmed := strings.TrimSpace(relDir)
	if trimmed == "" {
		return nil
	}
	check(ValidateMountRelPath(trimmed))
	cur := root
	for _, seg := range strings.Split(path.Clean(filepath.ToSlash(trimmed)), "/") {
		check(ValidateMountEntryName(seg))
		cur = filepath.Join(cur, seg)
		check(requireWithin(root, cur, "子目录真实路径越出挂载目录，已拒绝创建"))
		if info, lErr := os.Lstat(cur); lErr == nil {
			guardf(info.Mode()&os.ModeSymlink != 0, "子目录是符号链接，已拒绝继续写入: %s", cur)
			guardf(!info.IsDir(), "同名条目已存在但不是目录: %s", cur)
		} else if os.IsNotExist(lErr) {
			checkf(os.Mkdir(cur, 0o755), "创建子目录失败")
			SyncDirBestEffort(filepath.Dir(cur))
		} else {
			checkf(lErr, "检查子目录失败")
		}
	}
	return nil
}
func CreateNewFileInMount(mountRoot, relDir, desiredFileName string, initialContent []byte) (rel, dst string, err error) {
	defer catchErr(&err)
	check(ValidateMountEntryName(desiredFileName))
	root, dirAbs, dirRel, rErr := resolveMountDir(mountRoot, relDir, "新建文件")
	check(rErr)
	name, dst, cErr := createExclusiveCollision(root, dirAbs, desiredFileName, initialContent)
	check(cErr)
	return path.Join(dirRel, name), dst, nil
}
func RenameFileInMount(mountRoot, oldRelPath, newFileName string) (newRel, newAbs string, err error) {
	defer catchErr(&err)
	root, oldAbs, rErr := resolveMountPath(mountRoot, oldRelPath)
	check(rErr)
	check(ValidateMountEntryName(newFileName))
	oldInfo := must(lstatRegular(oldAbs, "原文件不存在，无法重命名: "+oldRelPath, "目标不是普通文件，暂不支持重命名: "+oldRelPath))
	dir := filepath.Dir(oldAbs)
	newAbs = filepath.Join(dir, newFileName)
	check(requireWithin(root, dir, "原文件所在目录真实路径越出挂载目录，已拒绝"))
	check(requireWithin(root, newAbs, "重命名目标真实路径越出挂载目录，已拒绝"))
	if newAbs == oldAbs {
		return path.Clean(filepath.ToSlash(oldRelPath)), oldAbs, nil
	}
	oldRelDir := path.Dir(path.Clean(filepath.ToSlash(oldRelPath)))
	newRel = pick(oldRelDir != ".", path.Join(oldRelDir, newFileName), newFileName)
	if tInfo, lErr := os.Lstat(newAbs); lErr == nil && tInfo.Mode()&os.ModeSymlink == 0 && oldInfo.Mode()&os.ModeSymlink == 0 &&
		os.SameFile(oldInfo, tInfo) && strings.EqualFold(filepath.Base(oldAbs), filepath.Base(newAbs)) {
		tmp := mustWrap(os.CreateTemp(dir, ".assetry-rename-*"))("创建改大小写中转文件失败")
		tmpPath := tmp.Name()
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		checkf(os.Rename(oldAbs, tmpPath), "改大小写第一步改名失败")
		if rErr := os.Rename(tmpPath, newAbs); rErr != nil {
			if uErr := os.Rename(tmpPath, oldAbs); uErr != nil {
				return "", "", fmt.Errorf("改大小写第二步改名失败: %v（回滚也失败，文件当前名为 %s）", rErr, tmpPath)
			}
			return "", "", fmt.Errorf("改大小写第二步改名失败: %w", rErr)
		}
		SyncDirBestEffort(dir)
		return newRel, newAbs, nil
	}
	if pErr := PlaceFileNoReplace(oldAbs, newAbs); pErr != nil {
		if errors.Is(pErr, ErrPathExists) {
			return "", "", fmt.Errorf("目标文件已存在，已拒绝覆盖: %s", newFileName)
		}
		checkf(pErr, "重命名文件失败")
	}
	SyncDirBestEffort(dir)
	return newRel, newAbs, requireWithin(root, newAbs, "重命名后的真实路径越出挂载目录")
}
