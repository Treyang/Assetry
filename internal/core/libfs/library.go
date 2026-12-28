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

type LibraryLocation struct{ RootPath string }

func NewLibraryLocation(rawPath string) LibraryLocation {
	c := filepath.Clean(strings.TrimSpace(rawPath))
	if abs, err := filepath.Abs(c); err == nil {
		c = abs
	}
	return LibraryLocation{RootPath: c}
}
func (l LibraryLocation) DatabasePath() string {
	return filepath.Join(l.MetaDirPath(), "assetry.sqlite")
}
func (l LibraryLocation) FilesDirPath() string   { return filepath.Join(l.RootPath, FilesDirName) }
func (l LibraryLocation) MetaDirPath() string    { return filepath.Join(l.RootPath, MetaDirName) }
func (l LibraryLocation) ThumbsDirPath() string  { return filepath.Join(l.MetaDirPath(), "thumbs") }
func (l LibraryLocation) BackupsDirPath() string { return filepath.Join(l.MetaDirPath(), "backups") }
func (l LibraryLocation) SnapshotsDirPath() string {
	return filepath.Join(l.MetaDirPath(), "snapshots")
}
func (l LibraryLocation) TmpDirPath() string { return filepath.Join(l.MetaDirPath(), "tmp") }
func (l LibraryLocation) LibraryIDPath() string {
	return filepath.Join(l.MetaDirPath(), LibraryIDFileName)
}
func (l LibraryLocation) DisplayName() string {
	if base := filepath.Base(l.RootPath); base != "" && base != "." && base != string(filepath.Separator) {
		return base
	}
	return l.RootPath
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

func ValidateDirectory(rawPath string) DirectoryValidationResult {
	loc := NewLibraryLocation(rawPath)
	res := func(k DirectoryStatusKind, n int) DirectoryValidationResult {
		return DirectoryValidationResult{Kind: k, Location: loc, RawPath: loc.RootPath, ItemCount: n}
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
	count, hasLib := 0, false
	for _, e := range entries {
		if name := e.Name(); name != ".DS_Store" {
			count++
			if name == "assetry.sqlite" || ((name == MetaDirName || name == FilesDirName) && e.IsDir()) {
				hasLib = true
			}
		}
	}
	if hasLib {
		return res(DirectoryExistingLibrary, count)
	}
	if count == 0 {
		return res(DirectoryEmpty, 0)
	}
	return res(DirectoryNonEmptyNonLibrary, count)
}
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
func PrepareLibraryStructure(loc LibraryLocation) error {
	if err := os.MkdirAll(loc.RootPath, 0o755); err != nil {
		return fmt.Errorf("创建库根目录失败: %w", err)
	}
	return prepareAndVerifyDirs(loc, []namedDir{{loc.FilesDirPath(), FilesDirName}, {loc.MetaDirPath(), MetaDirName}, {loc.ThumbsDirPath(), "thumbs"}, {loc.BackupsDirPath(), "backups"}, {loc.SnapshotsDirPath(), "snapshots"}, {loc.TmpDirPath(), "tmp"}}, "初始化库目录")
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
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(tmpDir, e.Name())); err != nil {
			return fmt.Errorf("清理 tmp 残留文件 %s 失败: %w", e.Name(), err)
		}
	}
	return nil
}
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
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return filepath.Clean(real), nil
		} else if !os.IsNotExist(err) || filepath.Dir(cur) == cur {
			return "", err
		} else {
			tail, cur = append(tail, filepath.Base(cur)), filepath.Dir(cur)
		}
	}
}
func LatestBackup(loc LibraryLocation) string {
	if names, err := ListBackupNames(loc); err == nil && len(names) > 0 {
		return filepath.Join(loc.BackupsDirPath(), names[len(names)-1])
	}
	return ""
}
func ListBackupNames(loc LibraryLocation) ([]string, error) {
	entries, err := os.ReadDir(loc.BackupsDirPath())
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if d, ok := strings.CutSuffix(e.Name(), ".db"); ok && len(d) == 8 && strings.Trim(d, "0123456789") == "" {
			names = append(names, e.Name())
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
	p := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(p)
	return true
}
func ResolveManagedTargetName(loc LibraryLocation, originalName string) (string, error) {
	full, err := ResolveAvailablePath(loc.FilesDirPath(), originalName)
	if err != nil {
		return "", err
	}
	return filepath.Base(full), nil
}
func RelPathFromRoot(loc LibraryLocation, path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	root := loc.RootPath
	if r1, e1 := evalRealPath(root); e1 == nil {
		if r2, e2 := evalRealPath(abs); e2 == nil {
			root, abs = r1, r2
		}
	}
	if rel, err := filepath.Rel(root, abs); err == nil {
		return filepath.ToSlash(rel)
	}
	return path
}
