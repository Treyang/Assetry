package libfs

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	RecommendedSubfolderName = "assetry-library"
	MetaDirName              = ".assetry"
	FilesDirName             = "files"
	LibraryIDFileName        = "library-id"
)

// LibraryLocation 描述自包含资源库根目录布局。
type LibraryLocation struct{ RootPath string }

// NewLibraryLocation 标准化并构造自包含库路径。
func NewLibraryLocation(rawPath string) LibraryLocation {
	cleaned := filepath.Clean(strings.TrimSpace(rawPath))
	if abs, err := filepath.Abs(cleaned); err == nil {
		cleaned = abs
	}
	return LibraryLocation{RootPath: cleaned}
}

func (l LibraryLocation) DatabasePath() string {
	return filepath.Join(l.MetaDirPath(), "assetry.sqlite")
}
func (l LibraryLocation) FilesDirPath() string   { return filepath.Join(l.RootPath, FilesDirName) }
func (l LibraryLocation) MetaDirPath() string    { return filepath.Join(l.RootPath, MetaDirName) }
func (l LibraryLocation) ThumbsDirPath() string  { return filepath.Join(l.MetaDirPath(), "thumbs") }
func (l LibraryLocation) BackupsDirPath() string { return filepath.Join(l.MetaDirPath(), "backups") }
func (l LibraryLocation) TmpDirPath() string     { return filepath.Join(l.MetaDirPath(), "tmp") }
func (l LibraryLocation) LibraryIDPath() string {
	return filepath.Join(l.MetaDirPath(), LibraryIDFileName)
}

// DisplayName 返回末级文件夹名称。
func (l LibraryLocation) DisplayName() string {
	base := filepath.Base(l.RootPath)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return l.RootPath
	}
	return base
}

type DirectoryStatusKind int

const (
	DirectoryExistingLibrary DirectoryStatusKind = iota
	DirectoryEmpty
	DirectoryNonEmptyNonLibrary
	DirectoryUnreadableOrUnwritable
	DirectoryMissing
	DirectoryNotADirectory
)

type DirectoryValidationResult struct {
	Kind      DirectoryStatusKind
	Location  LibraryLocation
	RawPath   string
	ItemCount int
}

// ValidateDirectory 校验目录是否可作为自包含资产库根目录。
func ValidateDirectory(rawPath string) DirectoryValidationResult {
	loc := NewLibraryLocation(rawPath)
	res := func(k DirectoryStatusKind, count int) DirectoryValidationResult {
		return DirectoryValidationResult{Kind: k, Location: loc, RawPath: loc.RootPath, ItemCount: count}
	}
	info, err := os.Stat(loc.RootPath)
	if err != nil {
		if os.IsNotExist(err) {
			return res(DirectoryMissing, 0)
		}
		return res(DirectoryUnreadableOrUnwritable, 0)
	}
	if !info.IsDir() {
		return res(DirectoryNotADirectory, 0)
	}
	entries, err := os.ReadDir(loc.RootPath)
	if err != nil || !isDirectoryWritable(loc.RootPath) {
		return res(DirectoryUnreadableOrUnwritable, 0)
	}
	var count int
	var hasLib bool
	for _, entry := range entries {
		name := entry.Name()
		if name == ".DS_Store" {
			continue
		}
		count++
		if name == "assetry.sqlite" || ((name == MetaDirName || name == FilesDirName) && entry.IsDir()) {
			hasLib = true
		}
	}
	switch {
	case hasLib:
		return res(DirectoryExistingLibrary, count)
	case count == 0:
		return res(DirectoryEmpty, 0)
	default:
		return res(DirectoryNonEmptyNonLibrary, count)
	}
}

// RecommendedSubfolderPath 返回非空父目录下建议创建的隔离库路径。
func RecommendedSubfolderPath(parentPath string) string {
	return filepath.Join(NewLibraryLocation(parentPath).RootPath, RecommendedSubfolderName)
}

type namedDir struct{ path, label string }

func prepareAndVerifyDirs(loc LibraryLocation, dirs []namedDir, action string) error {
	for _, d := range dirs {
		if err := ensureRealDirWithinLibrary(loc, d.path, d.label, action); err != nil {
			return err
		}
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d.path, 0o755); err != nil {
			return fmt.Errorf("创建 %s 目录失败: %w", d.label, err)
		}
		if err := ensureRealDirWithinLibrary(loc, d.path, d.label, action); err != nil {
			return err
		}
	}
	return nil
}

// PrepareLibraryStructure 在库根下初始化标准目录结构，建前建后双验非符号链接且真路径在库内。
func PrepareLibraryStructure(loc LibraryLocation) error {
	if err := os.MkdirAll(loc.RootPath, 0o755); err != nil {
		return fmt.Errorf("创建库根目录失败: %w", err)
	}
	return prepareAndVerifyDirs(loc, []namedDir{
		{loc.FilesDirPath(), FilesDirName},
		{loc.MetaDirPath(), MetaDirName},
		{loc.ThumbsDirPath(), "thumbs"},
		{loc.BackupsDirPath(), "backups"},
		{loc.TmpDirPath(), "tmp"},
	}, "初始化库目录")
}

func ensureRealDirWithinLibrary(loc LibraryLocation, path, label, action string) error {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s 是符号链接，已拒绝%s: %s", label, action, path)
		}
		if !info.IsDir() {
			return fmt.Errorf("%s 路径已存在但不是目录，已拒绝%s: %s", label, action, path)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("检查 %s 路径失败: %w", label, err)
	}
	within, err := RealPathWithinLibrary(loc, path)
	if err != nil {
		return fmt.Errorf("校验 %s 真实位置失败: %w", label, err)
	}
	if !within {
		return fmt.Errorf("%s 真实路径在库外，已拒绝%s: %s", label, action, path)
	}
	return nil
}

// CleanTmpDir 清空 .assetry/tmp/ 残留文件（拒绝符号链接或库外路径）。
func CleanTmpDir(loc LibraryLocation) error {
	tmpDir := loc.TmpDirPath()
	if _, err := os.Lstat(tmpDir); os.IsNotExist(err) {
		return nil
	}
	if err := ensureRealDirWithinLibrary(loc, tmpDir, "tmp", "清理"); err != nil {
		return err
	}
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		return fmt.Errorf("读取 tmp 目录失败: %w", err)
	}
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(tmpDir, entry.Name())); err != nil {
			return fmt.Errorf("清理 tmp 残留文件 %s 失败: %w", entry.Name(), err)
		}
	}
	return nil
}

// RealPathWithinLibrary 判断目标真实路径是否位于库根内。
func RealPathWithinLibrary(loc LibraryLocation, path string) (bool, error) {
	return RealPathWithin(loc.RootPath, path)
}

func evalRealPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	var tail []string
	for cur := abs; ; {
		if real, evalErr := filepath.EvalSymlinks(cur); evalErr == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return filepath.Clean(real), nil
		} else if !os.IsNotExist(evalErr) {
			return "", evalErr
		} else if parent := filepath.Dir(cur); parent == cur {
			return "", evalErr
		} else {
			tail = append(tail, filepath.Base(cur))
			cur = parent
		}
	}
}

// LatestBackup 返回日期最新的一份备份路径。
func LatestBackup(loc LibraryLocation) string {
	names, err := ListBackupNames(loc)
	if err != nil || len(names) == 0 {
		return ""
	}
	return filepath.Join(loc.BackupsDirPath(), names[len(names)-1])
}

// ListBackupNames 升序列出全部 YYYYMMDD.db 备份文件名。
func ListBackupNames(loc LibraryLocation) ([]string, error) {
	entries, err := os.ReadDir(loc.BackupsDirPath())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		datePart, ok := strings.CutSuffix(name, ".db")
		if ok && len(datePart) == 8 && strings.Trim(datePart, "0123456789") == "" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names, nil
}

func isDirectoryWritable(dir string) bool {
	tmp, err := os.CreateTemp(dir, ".assetry-write-probe-*")
	if err != nil {
		return false
	}
	probePath := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(probePath)
	return true
}

// ResolveManagedTargetName 在 files/ 下解析不冲突的目标文件名。
func ResolveManagedTargetName(loc LibraryLocation, originalName string) (string, error) {
	full, err := ResolveAvailablePath(loc.FilesDirPath(), originalName)
	if err != nil {
		return "", err
	}
	return filepath.Base(full), nil
}

// RelPathFromRoot 按双方真实路径计算目标相对库根的 POSIX 相对路径。
func RelPathFromRoot(loc LibraryLocation, path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	root := loc.RootPath
	if realRoot, err1 := evalRealPath(root); err1 == nil {
		if realAbs, err2 := evalRealPath(abs); err2 == nil {
			root, abs = realRoot, realAbs
		}
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil {
		return path
	}
	return filepath.ToSlash(rel)
}
