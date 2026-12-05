package libfs

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// RecommendedSubfolderName 是用户误选非空目录时默认推荐新建的隔离库子目录名。
const RecommendedSubfolderName = "assetry-library"

// MetaDirName 存放索引库、缩略图、每日备份与收容临时文件的隐藏元数据目录名。
const MetaDirName = ".assetry"

// FilesDirName 存放托管资产文件的目录名（库根下平铺）。
const FilesDirName = "files"

// LibraryIDFileName 存放库唯一身份标识副本的元数据文件名（位于 .assetry/ 下）。
const LibraryIDFileName = "library-id"

// LibraryLocation 描述用户指定的自包含资源库根目录布局，确保数据与程序安装路径完全解耦。
type LibraryLocation struct {
	RootPath string
}

// NewLibraryLocation 标准化并构造自包含库路径，兼容带尾斜杠与不带尾斜杠输入。
func NewLibraryLocation(rawPath string) LibraryLocation {
	cleaned := filepath.Clean(strings.TrimSpace(rawPath))
	if abs, err := filepath.Abs(cleaned); err == nil {
		cleaned = abs
	}
	return LibraryLocation{RootPath: cleaned}
}

// DatabasePath 返回库内元数据目录下的本地 SQLite 索引路径。
func (l LibraryLocation) DatabasePath() string {
	return filepath.Join(l.MetaDirPath(), "assetry.sqlite")
}

// FilesDirPath 返回库根目录下平铺存放托管资产文件的目录路径。
func (l LibraryLocation) FilesDirPath() string {
	return filepath.Join(l.RootPath, FilesDirName)
}

// MetaDirPath 返回库根目录下的 assetry 元数据目录路径。
func (l LibraryLocation) MetaDirPath() string {
	return filepath.Join(l.RootPath, MetaDirName)
}

// ThumbsDirPath 返回缩略图输出目录路径。
func (l LibraryLocation) ThumbsDirPath() string {
	return filepath.Join(l.MetaDirPath(), "thumbs")
}

// BackupsDirPath 返回每日首开备份目录路径。
func (l LibraryLocation) BackupsDirPath() string {
	return filepath.Join(l.MetaDirPath(), "backups")
}

// TmpDirPath 返回收容临时文件目录路径（启动时清空）。
func (l LibraryLocation) TmpDirPath() string {
	return filepath.Join(l.MetaDirPath(), "tmp")
}

// LibraryIDPath 返回库身份标识副本文件路径（.assetry/library-id）。
func (l LibraryLocation) LibraryIDPath() string {
	return filepath.Join(l.MetaDirPath(), LibraryIDFileName)
}

// DisplayName 返回末级文件夹名称供侧栏与刘海展示。
func (l LibraryLocation) DisplayName() string {
	base := filepath.Base(l.RootPath)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return l.RootPath
	}
	return base
}

// DirectoryStatusKind 表示目标文件夹校验后的状态分类。
type DirectoryStatusKind int

const (
	DirectoryExistingLibrary DirectoryStatusKind = iota
	DirectoryEmpty
	DirectoryNonEmptyNonLibrary
	DirectoryUnreadableOrUnwritable
	DirectoryMissing
	DirectoryNotADirectory
)

// DirectoryValidationResult 携带目录校验结论、标准化路径与非空文件计数。
type DirectoryValidationResult struct {
	Kind      DirectoryStatusKind
	Location  LibraryLocation
	RawPath   string
	ItemCount int
}

// ValidateDirectory 校验用户指定目录是否可作为 assetry 自包含资产库根目录。
func ValidateDirectory(rawPath string) DirectoryValidationResult {
	loc := NewLibraryLocation(rawPath)
	info, err := os.Stat(loc.RootPath)
	if err != nil {
		if os.IsNotExist(err) {
			return DirectoryValidationResult{Kind: DirectoryMissing, Location: loc, RawPath: loc.RootPath}
		}
		return DirectoryValidationResult{Kind: DirectoryUnreadableOrUnwritable, Location: loc, RawPath: loc.RootPath}
	}

	if !info.IsDir() {
		return DirectoryValidationResult{Kind: DirectoryNotADirectory, Location: loc, RawPath: loc.RootPath}
	}

	entries, err := os.ReadDir(loc.RootPath)
	if err != nil {
		return DirectoryValidationResult{Kind: DirectoryUnreadableOrUnwritable, Location: loc, RawPath: loc.RootPath}
	}

	// 验证真实写入权限（在目录内探测建删临时探测文件，兼容只读目录与权限受限卷）
	if !isDirectoryWritable(loc.RootPath) {
		return DirectoryValidationResult{Kind: DirectoryUnreadableOrUnwritable, Location: loc, RawPath: loc.RootPath}
	}

	var effectiveCount int
	var hasDB, hasMeta, hasFilesDir bool
	for _, entry := range entries {
		name := entry.Name()
		if name == ".DS_Store" {
			continue
		}
		effectiveCount++
		if name == "assetry.sqlite" {
			// 兼容极早期原型：库根直接放 assetry.sqlite 的情况
			hasDB = true
		}
		if name == MetaDirName && entry.IsDir() {
			hasMeta = true
		}
		if name == "files" && entry.IsDir() {
			hasFilesDir = true
		}
	}

	if hasDB || hasMeta || hasFilesDir {
		return DirectoryValidationResult{Kind: DirectoryExistingLibrary, Location: loc, RawPath: loc.RootPath, ItemCount: effectiveCount}
	}
	if effectiveCount == 0 {
		return DirectoryValidationResult{Kind: DirectoryEmpty, Location: loc, RawPath: loc.RootPath}
	}
	return DirectoryValidationResult{Kind: DirectoryNonEmptyNonLibrary, Location: loc, RawPath: loc.RootPath, ItemCount: effectiveCount}
}

// RecommendedSubfolderPath 返回非空父目录下建议创建的隔离库路径（`<父目录>/assetry-library`）。
func RecommendedSubfolderPath(parentPath string) string {
	parent := NewLibraryLocation(parentPath)
	return filepath.Join(parent.RootPath, RecommendedSubfolderName)
}

// PrepareLibraryStructure 在已获用户确认的库根目录下初始化标准目录结构。
// `files`、`.assetry` 与它下面要建的子目录都必须是库内真实目录：任何一级是符号链接、或真实路径
// 落在库外时直接报错，库外一个目录都不建（库根本身经符号链接，如 /var → /private/var，照常允许）。
func PrepareLibraryStructure(loc LibraryLocation) error {
	if err := os.MkdirAll(loc.RootPath, 0o755); err != nil {
		return fmt.Errorf("创建库根目录失败: %w", err)
	}
	// 先校验再建：拒绝符号链接逃逸时不能在库外留下任何新建目录
	if err := ensureMetaTreeWithinLibrary(loc); err != nil {
		return err
	}
	if err := ensureFilesDirWithinLibrary(loc); err != nil {
		return err
	}
	if err := os.MkdirAll(loc.FilesDirPath(), 0o755); err != nil {
		return fmt.Errorf("创建 files 目录失败: %w", err)
	}
	// 建完 files 后再校验一次，防止它在检查与创建之间被换成符号链接
	if err := ensureFilesDirWithinLibrary(loc); err != nil {
		return err
	}
	if err := os.MkdirAll(loc.MetaDirPath(), 0o755); err != nil {
		return fmt.Errorf("创建 %s 元数据目录失败: %w", MetaDirName, err)
	}
	// 建完 .assetry 后再校验一次，防止它在检查与创建之间被换成符号链接
	if err := ensureMetaTreeWithinLibrary(loc); err != nil {
		return err
	}
	if err := os.MkdirAll(loc.ThumbsDirPath(), 0o755); err != nil {
		return fmt.Errorf("创建 thumbs 目录失败: %w", err)
	}
	if err := os.MkdirAll(loc.BackupsDirPath(), 0o755); err != nil {
		return fmt.Errorf("创建 backups 目录失败: %w", err)
	}
	if err := os.MkdirAll(loc.TmpDirPath(), 0o755); err != nil {
		return fmt.Errorf("创建 tmp 目录失败: %w", err)
	}
	return nil
}

// ensureFilesDirWithinLibrary 校验 `files/` 目录：已存在时必须是库内真实目录，
// 符号链接或真实路径落在库外一律拒绝（否则托管文件会写到用户库外）。
func ensureFilesDirWithinLibrary(loc LibraryLocation) error {
	return ensureRealDirWithinLibrary(loc, loc.FilesDirPath(), FilesDirName, "初始化库目录")
}

// ensureMetaTreeWithinLibrary 校验 `.assetry` 及其子目录：已存在时必须是真实目录（不是符号链接、
// 不是文件），且解析后的真实路径落在库内。检查不存在的路径时按最近已存在祖先解析，
// 所以符号链接祖先指向库外也会被拓出。
func ensureMetaTreeWithinLibrary(loc LibraryLocation) error {
	targets := []struct {
		path string
		name string
	}{
		{loc.MetaDirPath(), MetaDirName},
		{loc.ThumbsDirPath(), "thumbs"},
		{loc.BackupsDirPath(), "backups"},
		{loc.TmpDirPath(), "tmp"},
	}
	for _, target := range targets {
		if err := ensureRealDirWithinLibrary(loc, target.path, target.name, "初始化库目录"); err != nil {
			return err
		}
	}
	return nil
}

// ensureRealDirWithinLibrary 校验 path 是库内真实目录：已存在时不能是符号链接、不能是文件，
// 并且解析符号链接后的真实路径必须落在库内（不存在的尾部按最近已存在祖先解析）。
func ensureRealDirWithinLibrary(loc LibraryLocation, path, label, action string) error {
	info, err := os.Lstat(path)
	if err == nil {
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

// CleanTmpDir 清空收容临时目录下的残留文件（只处理 `<库>/.assetry/tmp/`，绝不触碰库外或 files/）。
// 清理前先确认 tmp 是库内真实目录：tmp 本身或其父级是符号链接（可能指向库外）时拒绝清理。
func CleanTmpDir(loc LibraryLocation) error {
	tmpDir := loc.TmpDirPath()
	info, err := os.Lstat(tmpDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("检查 tmp 目录失败: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("tmp 目录是符号链接，已拒绝清理: %s", tmpDir)
	}
	if !info.IsDir() {
		return fmt.Errorf("tmp 路径不是目录，已拒绝清理: %s", tmpDir)
	}
	within, err := RealPathWithinLibrary(loc, tmpDir)
	if err != nil {
		return fmt.Errorf("校验 tmp 目录真实位置失败: %w", err)
	}
	if !within {
		return fmt.Errorf("tmp 目录真实路径不在库内，已拒绝清理: %s", tmpDir)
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

// RealPathWithinLibrary 判断目标路径按真实路径（解析符号链接）是否位于库根目录内（含库根本身）；
// 解析失败（路径不存在、无权限等）时返回错误，供删除、清空等必须区分「明确在库外」与
// 「无法解析真实位置」的破坏性操作使用。
func RealPathWithinLibrary(loc LibraryLocation, path string) (bool, error) {
	realRoot, err := evalRealPath(loc.RootPath)
	if err != nil {
		return false, fmt.Errorf("解析库根真实路径失败: %w", err)
	}
	realPath, err := evalRealPath(path)
	if err != nil {
		return false, fmt.Errorf("解析目标真实路径失败: %w", err)
	}
	rel, err := filepath.Rel(realRoot, realPath)
	if err != nil {
		return false, fmt.Errorf("比较库根与目标真实路径失败: %w", err)
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))), nil
}

// evalRealPath 解析路径的真实形式：先对最近的已存在祖先执行 filepath.EvalSymlinks，
// 再把尚不存在的尾部按字面拼回去。既能解析符号链接，也允许目标文件尚未创建。
func evalRealPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	var tail []string
	current := abs
	for {
		real, evalErr := filepath.EvalSymlinks(current)
		if evalErr == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return filepath.Clean(real), nil
		}
		if !os.IsNotExist(evalErr) {
			return "", evalErr
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", evalErr
		}
		tail = append(tail, filepath.Base(current))
		current = parent
	}
}

// LatestBackup 返回每日备份目录中文件名日期最新的一份备份路径；无任何备份时返回空字符串。
func LatestBackup(loc LibraryLocation) string {
	names, err := ListBackupNames(loc)
	if err != nil || len(names) == 0 {
		return ""
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	return filepath.Join(loc.BackupsDirPath(), names[0])
}

// ListBackupNames 列出 backups 目录下全部 `YYYYMMDD.db` 备份文件名（升序）。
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
		if !strings.HasSuffix(name, ".db") {
			continue
		}
		// 文件名主体必须是 8 位纯数字日期
		datePart := strings.TrimSuffix(name, ".db")
		if len(datePart) != 8 {
			continue
		}
		valid := true
		for _, r := range datePart {
			if r < '0' || r > '9' {
				valid = false
				break
			}
		}
		if valid {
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

// ResolveManagedTargetName 在 files/ 下为外部文件解析目标名：大小写不敏感判重，冲突生成「名 (2).ext」。
func ResolveManagedTargetName(loc LibraryLocation, originalName string) (string, error) {
	full, err := ResolveAvailablePath(loc.FilesDirPath(), originalName)
	if err != nil {
		return "", err
	}
	return filepath.Base(full), nil
}

// RelPathFromRoot 计算库内路径相对库根的 POSIX 风格相对路径。
// 库根与目标路径统一按真实路径比较，避免 APFS 符号链接（如 /var → /private/var）
// 导致挂载目录内的原地索引算出越界的相对路径。
func RelPathFromRoot(loc LibraryLocation, path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	root := loc.RootPath
	if realRoot, rootErr := evalRealPath(root); rootErr == nil {
		if realAbs, absErr := evalRealPath(abs); absErr == nil {
			root, abs = realRoot, realAbs
		}
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil {
		return path
	}
	return filepath.ToSlash(rel)
}
