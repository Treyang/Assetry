package libfs

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/egoist/mygo"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

const (
	RecommendedSubfolderName   = "assetry-library"
	MetaDirName                = ".assetry"
	FilesDirName               = "files"
	LibraryIDFileName          = "library-id"
	DefaultHubDirName          = "assetry"
	HubDatabaseFileName        = "hub.sqlite"
	InboxDirName               = "收件箱"
	CollectionsDirName         = "收藏夹"
	ScreenshotsDirName         = "screenshots"
	CollectionsMediaSubdirName = "media"
	WorkspacesDirName          = "workspaces"
	CopyStrategyClone          = "clone"
	CopyStrategyCopy           = "copy"
	BackupKeepCount            = 7
	MaxAssetSnapshotBytes      = 64 << 20
	MaxAssetTextSnapshotBytes  = 1 << 20
	restoreStagePrefix         = ".assetry-restore-"
	restoreStageSuffix         = ".tmp"
)

type DirectoryStatusKind int

const (
	DirectoryExistingLibrary DirectoryStatusKind = iota
	DirectoryEmpty
	DirectoryNonEmptyNonLibrary
	DirectoryUnreadableOrUnwritable
	DirectoryMissing
	DirectoryNotADirectory
)

type LibraryLocation struct{ RootPath string }
type DirectoryValidationResult struct {
	Kind      DirectoryStatusKind
	Location  LibraryLocation
	RawPath   string
	ItemCount int
}
type MountValidationResult struct {
	RealRootPath, DisplayName string
	Dev, Inode                int64
	Writable, InICloudDrive   bool
}
type TrashService interface {
	MoveToTrash(path string) (string, error)
	PutBack(trashPath, dst string) error
}
type SystemTrashService struct{}
type namedDir struct{ path, label string }

var (
	ErrIngestCleanup        = errors.New("清理残留文件失败")
	ErrPathExists           = errors.New("目标路径已存在")
	linkFile                = os.Link
	macOSBundleExts         = map[string]bool{".app": true, ".photoslibrary": true, ".fcpbundle": true, ".musiclibrary": true, ".tvlibrary": true, ".bundle": true, ".framework": true, ".xcodeproj": true, ".xcworkspace": true, ".kext": true, ".plugin": true, ".prefpane": true, ".appex": true, ".localized": true}
	builtinExcludedDirNames = map[string]bool{"node_modules": true, "dist": true, "build": true, "target": true, "__pycache__": true}
)

func SetLinkFileHook(fn func(src, dst string) error) func() {
	prev := linkFile
	linkFile = fn
	return func() { linkFile = prev }
}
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
func (l LibraryLocation) HubDatabasePath() string {
	return filepath.Join(l.MetaDirPath(), HubDatabaseFileName)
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
func (l LibraryLocation) InboxDirPath() string { return filepath.Join(l.RootPath, InboxDirName) }
func (l LibraryLocation) ScreenshotsDirPath() string {
	return filepath.Join(l.RootPath, ScreenshotsDirName)
}
func (l LibraryLocation) WorkspacesDirPath() string {
	return filepath.Join(l.RootPath, WorkspacesDirName)
}
func (l LibraryLocation) CollectionsMediaDirPath() string {
	return filepath.Join(l.RootPath, CollectionsDirName, CollectionsMediaSubdirName)
}
func (l LibraryLocation) DisplayName() string {
	if base := filepath.Base(l.RootPath); base != "" && base != "." && base != string(filepath.Separator) {
		return base
	}
	return l.RootPath
}
func DefaultHubDataDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", fmt.Errorf("读取用户家目录失败: %w", err)
	}
	return filepath.Join(home, DefaultHubDirName), nil
}
func RecommendedSubfolderPath(parentPath string) string {
	return filepath.Join(NewLibraryLocation(parentPath).RootPath, RecommendedSubfolderName)
}
func statDir(path, label string) (os.FileInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("%s不存在: %s", label, path)
		}
		return nil, fmt.Errorf("检查%s失败: %w", label, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s不是文件夹: %s", label, path)
	}
	return info, nil
}
func lstatRegular(path, notExistMsg, notRegMsg string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) && notExistMsg != "" {
			return nil, errors.New(notExistMsg)
		}
		return nil, fmt.Errorf("读取文件信息失败: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, errors.New(notRegMsg)
	}
	return info, nil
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
func PrepareHubStructure(loc LibraryLocation) error {
	if strings.TrimSpace(loc.RootPath) == "" {
		return fmt.Errorf("数据目录路径为空")
	}
	if IsPathUnderICloudDrive(loc.RootPath) {
		return fmt.Errorf("数据目录不能位于 iCloud Drive 下（云端同步会导致 SQLite 索引损坏）: %s", loc.RootPath)
	}
	if err := os.MkdirAll(loc.RootPath, 0o755); err != nil {
		return fmt.Errorf("创建数据目录失败: %w", err)
	}
	return prepareAndVerifyDirs(loc, []namedDir{{loc.MetaDirPath(), MetaDirName}, {loc.ThumbsDirPath(), "thumbs"}, {loc.BackupsDirPath(), "backups"}, {loc.SnapshotsDirPath(), "snapshots"}, {loc.TmpDirPath(), "tmp"}, {loc.InboxDirPath(), InboxDirName}, {loc.ScreenshotsDirPath(), ScreenshotsDirName}, {loc.WorkspacesDirPath(), WorkspacesDirName}, {filepath.Join(loc.RootPath, CollectionsDirName), CollectionsDirName}, {loc.CollectionsMediaDirPath(), filepath.Join(CollectionsDirName, CollectionsMediaSubdirName)}}, "初始化数据目录")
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
	if within, err := RealPathWithinLibrary(loc, path); err != nil {
		return fmt.Errorf("校验 %s 真实位置失败: %w", label, err)
	} else if !within {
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
func EvalRealPath(path string) (string, error) { return evalRealPath(path) }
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
func RealPathWithinLibrary(loc LibraryLocation, path string) (bool, error) {
	return RealPathWithin(loc.RootPath, path)
}
func RealPathWithin(root, path string) (bool, error) {
	realRoot, err := evalRealPath(root)
	if err != nil {
		return false, fmt.Errorf("解析根目录真实路径失败: %w", err)
	}
	realPath, err := evalRealPath(path)
	if err != nil {
		return false, fmt.Errorf("解析目标真实路径失败: %w", err)
	}
	return isCleanedPathWithin(realRoot, realPath), nil
}
func isCleanedPathWithin(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	return err == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))))
}
func isStrictlyWithinCleaned(root, target string) bool {
	if rel, err := filepath.Rel(root, target); err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	rInfo, e1 := os.Stat(root)
	tInfo, e2 := os.Stat(target)
	return e1 != nil || e2 != nil || !os.SameFile(rInfo, tInfo)
}
func IsPathUnderICloudDrive(path string) bool {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return false
	}
	icloudRoot := filepath.Join(home, "Library", "Mobile Documents")
	if within, err := RealPathWithin(icloudRoot, path); err == nil {
		return within
	}
	abs, err := filepath.Abs(path)
	return err == nil && isCleanedPathWithin(icloudRoot, abs)
}
func PathsOverlapOrNested(pathA, pathB string) (bool, error) {
	realA, err := evalRealPath(pathA)
	if err != nil {
		return false, err
	}
	realB, err := evalRealPath(pathB)
	if err != nil {
		return false, err
	}
	return isCleanedPathWithin(realA, realB) || isCleanedPathWithin(realB, realA) || sameOrAncestorByStat(realA, realB) || sameOrAncestorByStat(realB, realA), nil
}
func sameOrAncestorByStat(ancestor, descendant string) bool {
	ancInfo, err := os.Stat(ancestor)
	if err != nil {
		return false
	}
	for cur := descendant; ; {
		if info, err := os.Stat(cur); err == nil && os.SameFile(ancInfo, info) {
			return true
		}
		if parent := filepath.Dir(cur); parent == cur {
			return false
		} else {
			cur = parent
		}
	}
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
func ValidateMountCandidate(rawPath, dataDir string, existingRoots []string) (MountValidationResult, error) {
	return validateMountCandidate(rawPath, dataDir, existingRoots, true)
}
func ValidateMountCandidateReadOnly(rawPath, dataDir string, existingRoots []string) (MountValidationResult, error) {
	return validateMountCandidate(rawPath, dataDir, existingRoots, false)
}
func validateMountCandidate(rawPath, dataDir string, existingRoots []string, probeWritable bool) (MountValidationResult, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return MountValidationResult{}, fmt.Errorf("文件夹路径不能为空")
	}
	info, err := statDir(trimmed, "文件夹")
	if err != nil {
		return MountValidationResult{}, err
	}
	if _, err := os.ReadDir(trimmed); err != nil {
		return MountValidationResult{}, fmt.Errorf("文件夹无读取权限: %w", err)
	}
	realRoot, err := evalRealPath(trimmed)
	if err != nil {
		return MountValidationResult{}, fmt.Errorf("解析文件夹真实路径失败: %w", err)
	}
	if err := checkForbiddenMountRoot(realRoot); err != nil {
		return MountValidationResult{}, err
	}
	if strings.TrimSpace(dataDir) != "" {
		if overlap, err := PathsOverlapOrNested(realRoot, dataDir); err != nil {
			return MountValidationResult{}, fmt.Errorf("校验与数据目录嵌套关系失败: %w", err)
		} else if overlap {
			if allowed, err := isWorkspacesMountCandidate(realRoot, dataDir); err != nil {
				return MountValidationResult{}, err
			} else if !allowed {
				return MountValidationResult{}, fmt.Errorf("不能挂载 assetry 数据目录及其父/子目录: %s", realRoot)
			}
		}
	}
	for _, existing := range existingRoots {
		if strings.TrimSpace(existing) == "" {
			continue
		}
		overlap, err := PathsOverlapOrNested(realRoot, existing)
		if err != nil {
			clean := filepath.Clean(existing)
			overlap = isCleanedPathWithin(clean, realRoot) || isCleanedPathWithin(realRoot, clean)
		}
		if overlap {
			return MountValidationResult{}, fmt.Errorf("该文件夹与已挂载目录「%s」重复或存在嵌套关系，无需重复添加", filepath.Base(existing))
		}
	}
	dev, inode, err := StatDirIdentity(realRoot)
	if err != nil {
		return MountValidationResult{}, fmt.Errorf("读取文件夹设备与 inode 标识失败: %w", err)
	}
	name := filepath.Base(realRoot)
	if name == "" || name == "." || name == string(filepath.Separator) {
		name = realRoot
	}
	writable := info.Mode().Perm()&0o222 != 0
	if probeWritable {
		writable = isDirectoryWritable(realRoot)
	}
	return MountValidationResult{RealRootPath: realRoot, DisplayName: name, Dev: dev, Inode: inode, Writable: writable, InICloudDrive: IsPathUnderICloudDrive(realRoot)}, nil
}
func isWorkspacesMountCandidate(realRoot, dataDir string) (bool, error) {
	realData, err := evalRealPath(dataDir)
	if err != nil {
		return false, fmt.Errorf("解析数据目录真实路径失败: %w", err)
	}
	wsPath := filepath.Join(realData, WorkspacesDirName)
	if info, err := os.Lstat(wsPath); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return false, nil
	} else if err != nil && !os.IsNotExist(err) {
		return false, fmt.Errorf("检查 workspaces 目录失败: %w", err)
	}
	realWS, err := evalRealPath(wsPath)
	if err != nil {
		return false, fmt.Errorf("解析 workspaces 真实路径失败: %w", err)
	}
	if !isStrictlyWithinCleaned(realWS, realRoot) {
		return false, nil
	}
	for _, name := range []string{MetaDirName, InboxDirName, CollectionsDirName} {
		if realRes, err := evalRealPath(filepath.Join(realData, name)); err == nil &&
			(isCleanedPathWithin(realRes, realRoot) || (sameOrAncestorByStat(realRes, realRoot) && sameOrAncestorByStat(realRoot, realRes))) {
			return false, nil
		}
	}
	return true, nil
}
func CreateWorkspaceDirectory(hubDataDir, parentDir, name string) (string, error) {
	cleanName := strings.TrimSpace(name)
	if err := ValidateMountEntryName(cleanName); err != nil {
		return "", err
	}
	parent := strings.TrimSpace(parentDir)
	if parent == "" {
		trimmed := strings.TrimSpace(hubDataDir)
		if trimmed == "" {
			return "", fmt.Errorf("数据目录路径为空，无法定位 workspaces 目录")
		}
		loc := NewLibraryLocation(trimmed)
		if _, err := statDir(loc.RootPath, "数据目录"); err != nil {
			return "", err
		}
		wsPath := loc.WorkspacesDirPath()
		if info, err := os.Lstat(wsPath); err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return "", fmt.Errorf("%s 是符号链接，已拒绝在其内创建文件夹: %s", WorkspacesDirName, wsPath)
			}
			if !info.IsDir() {
				return "", fmt.Errorf("%s 路径已存在但不是文件夹: %s", WorkspacesDirName, wsPath)
			}
		} else if os.IsNotExist(err) {
			if err := os.Mkdir(wsPath, 0o755); err != nil && !os.IsExist(err) {
				return "", fmt.Errorf("创建 %s 目录失败: %w", WorkspacesDirName, err)
			}
		} else {
			return "", fmt.Errorf("检查 %s 目录失败: %w", WorkspacesDirName, err)
		}
		realWS, err := evalRealPath(wsPath)
		if err != nil {
			return "", fmt.Errorf("解析 %s 真实路径失败: %w", WorkspacesDirName, err)
		}
		realRoot, err := evalRealPath(loc.RootPath)
		if err != nil {
			return "", fmt.Errorf("解析数据目录真实路径失败: %w", err)
		}
		if !isStrictlyWithinCleaned(realRoot, realWS) {
			return "", fmt.Errorf("%s 真实路径越出数据目录，已拒绝: %s", WorkspacesDirName, realWS)
		}
		parent = realWS
	} else {
		realParent, err := evalRealPath(parent)
		if err != nil {
			return "", fmt.Errorf("解析父目录真实路径失败: %w", err)
		}
		if _, err := statDir(realParent, "父目录"); err != nil {
			return "", err
		}
		parent = realParent
	}
	target := filepath.Join(parent, cleanName)
	if _, err := os.Lstat(target); err == nil {
		return "", fmt.Errorf("同名文件夹已存在: %s", target)
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("检查目标文件夹失败: %w", err)
	}
	if err := os.Mkdir(target, 0o755); err != nil {
		if os.IsExist(err) {
			return "", fmt.Errorf("同名文件夹已存在: %s", target)
		}
		return "", fmt.Errorf("创建文件夹失败: %w", err)
	}
	realTarget, err := evalRealPath(target)
	if err != nil {
		return "", fmt.Errorf("解析新建文件夹真实路径失败: %w", err)
	}
	if !isStrictlyWithinCleaned(parent, realTarget) {
		return "", fmt.Errorf("新建文件夹真实路径越出父目录，已拒绝: %s", realTarget)
	}
	return realTarget, nil
}
func checkForbiddenMountRoot(realRoot string) error {
	clean := filepath.Clean(realRoot)
	forbiddenExact := []string{string(filepath.Separator), "/System", "/Applications", "/Library", "/usr", "/bin", "/sbin", "/etc", "/private/etc", "/dev"}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		if realHome, err := evalRealPath(home); err == nil {
			libDir := filepath.Join(realHome, "Library")
			forbiddenExact = append(forbiddenExact, realHome, libDir)
			if isCleanedPathWithin(libDir, clean) && !IsPathUnderICloudDrive(clean) {
				return fmt.Errorf("不支持挂载系统资源库目录: %s", realRoot)
			}
		}
	}
	for _, f := range forbiddenExact {
		if rf, err := evalRealPath(f); (err == nil && (clean == rf || (sameOrAncestorByStat(rf, clean) && sameOrAncestorByStat(clean, rf)))) || (err != nil && clean == filepath.Clean(f)) {
			return fmt.Errorf("不支持直接挂载系统目录或家目录根: %s", realRoot)
		}
	}
	for _, tree := range []string{"/System", "/Applications", "/usr", "/bin", "/sbin"} {
		target := tree
		if rf, err := evalRealPath(tree); err == nil {
			target = rf
		}
		if isCleanedPathWithin(target, clean) {
			return fmt.Errorf("不支持挂载系统受保护目录: %s", realRoot)
		}
	}
	return nil
}
func ShouldExcludeMountEntry(name string, isDir bool, extraGlobs []string) bool {
	if name == "" || strings.HasPrefix(name, ".") || (isDir && (builtinExcludedDirNames[name] || macOSBundleExts[strings.ToLower(filepath.Ext(name))])) || (!isDir && strings.HasSuffix(strings.ToLower(name), ".log")) {
		return true
	}
	for _, p := range extraGlobs {
		if p = strings.TrimSpace(p); p != "" {
			if ok, err := filepath.Match(p, name); err == nil && ok {
				return true
			}
		}
	}
	return false
}
func IsValidSnapshotSHA(sha string) bool {
	if len(sha) != 64 {
		return false
	}
	for i := range len(sha) {
		if c := sha[i]; !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}
func SnapshotFilePath(loc LibraryLocation, sha string) (string, bool) {
	if !IsValidSnapshotSHA(sha) || strings.TrimSpace(loc.RootPath) == "" {
		return "", false
	}
	return filepath.Join(loc.SnapshotsDirPath(), sha[:2], sha), true
}
func writeSnapshotReader(loc LibraryLocation, r io.Reader) (string, int64, error) {
	if err := os.MkdirAll(loc.TmpDirPath(), 0o755); err != nil {
		return "", 0, fmt.Errorf("创建快照临时目录失败: %w", err)
	}
	tmpFile, err := os.CreateTemp(loc.TmpDirPath(), "snap-*")
	if err != nil {
		return "", 0, fmt.Errorf("创建快照临时文件失败: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer func() {
		if tmpPath != "" {
			_ = os.Remove(tmpPath)
		}
	}()
	h := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(tmpFile, h), io.LimitReader(r, MaxAssetSnapshotBytes+1))
	syncErr, closeErr := tmpFile.Sync(), tmpFile.Close()
	if copyErr != nil {
		return "", 0, fmt.Errorf("写入快照临时文件失败: %w", copyErr)
	}
	if written > MaxAssetSnapshotBytes {
		return "", 0, fmt.Errorf("快照内容超过上限（%d MiB）", MaxAssetSnapshotBytes>>20)
	}
	if syncErr != nil || closeErr != nil {
		return "", 0, fmt.Errorf("落盘快照临时文件失败: %w", errors.Join(syncErr, closeErr))
	}
	sha := hex.EncodeToString(h.Sum(nil))
	target, ok := SnapshotFilePath(loc, sha)
	if !ok {
		return "", 0, fmt.Errorf("无法定位快照存储路径")
	}
	if err := prepareAndVerifyDirs(loc, []namedDir{{loc.SnapshotsDirPath(), "snapshots"}, {filepath.Dir(target), "snapshots"}}, "写入快照"); err != nil {
		return "", 0, err
	}
	if existing, err := os.Lstat(target); err == nil && existing.Mode().IsRegular() {
		return sha, existing.Size(), nil
	}
	if err := os.Rename(tmpPath, target); err != nil {
		if existing, statErr := os.Lstat(target); statErr == nil && existing.Mode().IsRegular() {
			return sha, existing.Size(), nil
		}
		return "", 0, fmt.Errorf("提交快照文件失败: %w", err)
	}
	tmpPath = ""
	return sha, written, nil
}
func WriteSnapshotBytes(loc LibraryLocation, data []byte) (string, int64, error) {
	if int64(len(data)) > MaxAssetSnapshotBytes {
		return "", 0, fmt.Errorf("快照内容超过上限（%d MiB）", MaxAssetSnapshotBytes>>20)
	}
	return writeSnapshotReader(loc, bytes.NewReader(data))
}
func WriteSnapshotFromFile(loc LibraryLocation, srcPath string) (string, int64, error) {
	info, err := os.Stat(srcPath)
	if err != nil {
		return "", 0, fmt.Errorf("读取待快照文件失败: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", 0, fmt.Errorf("待快照路径不是普通文件: %s", srcPath)
	}
	if info.Size() > MaxAssetSnapshotBytes {
		return "", 0, fmt.Errorf("文件过大（%.1f MiB），超过单份快照上限 %d MiB", float64(info.Size())/(1<<20), MaxAssetSnapshotBytes>>20)
	}
	f, err := os.Open(srcPath)
	if err != nil {
		return "", 0, fmt.Errorf("打开待快照文件失败: %w", err)
	}
	defer f.Close()
	return writeSnapshotReader(loc, f)
}
func ReadSnapshotBytes(loc LibraryLocation, sha string) ([]byte, error) {
	target, ok := SnapshotFilePath(loc, sha)
	if !ok {
		return nil, errors.New("快照标识非法")
	}
	if err := ensureRealDirWithinLibrary(loc, filepath.Dir(target), "snapshots", "读取快照"); err != nil {
		return nil, err
	}
	if _, err := lstatRegular(target, "快照不存在或不可读取", "快照对象不是普通文件"); err != nil {
		return nil, err
	}
	return os.ReadFile(target)
}
func CloneOrCopyFile(src, dst string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", fmt.Errorf("创建复制目标目录失败: %w", err)
	}
	if TryCloneFile(src, dst) == nil {
		if err := FsyncFile(dst); err != nil {
			return "", RemoveResidual(dst, err)
		}
		return CopyStrategyClone, nil
	}
	if err := StageFileToTemp(src, dst); err != nil {
		return "", err
	}
	return CopyStrategyCopy, nil
}
func FsyncFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("打开待 fsync 文件失败: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("fsync 文件失败: %w", err)
	}
	return f.Close()
}
func stageReaderToTemp(in io.Reader, tmpPath string) error {
	if err := os.MkdirAll(filepath.Dir(tmpPath), 0o755); err != nil {
		return fmt.Errorf("创建临时目录失败: %w", err)
	}
	out, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("暂存文件已存在，已拒绝覆盖: %s", tmpPath)
		}
		return fmt.Errorf("创建临时文件失败: %w", err)
	}
	return copyIntoStagedFile(in, out, tmpPath)
}
func WriteBytesToTemp(data []byte, tmpPath string) error {
	return stageReaderToTemp(bytes.NewReader(data), tmpPath)
}
func StageFileToTemp(src, tmpPath string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	return stageReaderToTemp(in, tmpPath)
}
func copyIntoStagedFile(in io.Reader, out *os.File, tmpPath string) error {
	if _, err := out.ReadFrom(in); err != nil {
		_ = out.Close()
		return RemoveResidual(tmpPath, err)
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return RemoveResidual(tmpPath, fmt.Errorf("fsync 临时文件失败: %w", err))
	}
	if err := out.Close(); err != nil {
		return RemoveResidual(tmpPath, err)
	}
	return nil
}
func CopyFileAtomic(src, tmpPath, dst string) error {
	if err := StageFileToTemp(src, tmpPath); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return RemoveResidual(tmpPath, err)
	}
	return nil
}
func RemoveResidual(path string, cause error) error {
	if rmErr := os.Remove(path); rmErr != nil && !os.IsNotExist(rmErr) {
		return fmt.Errorf("%w；%w: %v（残留文件: %s）", cause, ErrIngestCleanup, rmErr, path)
	}
	return cause
}
func SyncDirBestEffort(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}
func Sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("打开文件计算 sha256 失败: %w", err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("计算 sha256 失败: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func CollisionName(name string, n int) string {
	if n <= 1 {
		return name
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	if r := []rune(stem); len(r) > 120 {
		stem = string(r[:120])
	}
	return fmt.Sprintf("%s (%d)%s", stem, n, ext)
}
func linkUnsupported(err error) bool {
	return errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.EOPNOTSUPP) || errors.Is(err, syscall.ENOSYS) || errors.Is(err, syscall.EXDEV)
}
func volumeSupportsHardLinks(dir string) (bool, error) {
	probe, err := os.CreateTemp(dir, ".assetry-link-probe-*")
	if err != nil {
		return false, err
	}
	p := probe.Name()
	if err := probe.Close(); err != nil {
		_ = os.Remove(p)
		return false, fmt.Errorf("关闭硬链接探测文件失败: %w", err)
	}
	lErr := os.Link(p, p+".link")
	_ = os.Remove(p + ".link")
	_ = os.Remove(p)
	if lErr == nil {
		return true, nil
	}
	if linkUnsupported(lErr) {
		return false, nil
	}
	return false, lErr
}
func PlaceFileNoReplace(src, dst string) error {
	if err := linkFile(src, dst); err == nil {
		if rmErr := os.Remove(src); rmErr != nil {
			if undoErr := os.Remove(dst); undoErr != nil {
				return fmt.Errorf("落位后清理暂存文件失败: %v（暂存残留: %s；目标残留: %s）", rmErr, src, dst)
			}
			return fmt.Errorf("落位后清理暂存文件失败: %w（暂存文件: %s）", rmErr, src)
		}
		return nil
	} else if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%s: %w", dst, ErrPathExists)
	} else if errors.Is(err, syscall.EPERM) {
		if supported, pErr := volumeSupportsHardLinks(filepath.Dir(dst)); pErr != nil {
			return fmt.Errorf("硬链接落位被拒绝（%v），且无法判定目标卷是否支持硬链接: %w", err, pErr)
		} else if supported {
			return fmt.Errorf("硬链接落位被权限拒绝（目标卷支持硬链接，失败来自访问权限而非文件系统能力）: %w", err)
		}
	} else if !linkUnsupported(err) {
		return fmt.Errorf("硬链接落位失败: %w", err)
	}
	if _, statErr := os.Lstat(dst); statErr == nil {
		return fmt.Errorf("%s: %w", dst, ErrPathExists)
	} else if !os.IsNotExist(statErr) {
		return fmt.Errorf("检查目标路径失败: %w", statErr)
	}
	if err := os.Rename(src, dst); err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%s: %w", dst, ErrPathExists)
		}
		return fmt.Errorf("改名落位失败: %w", err)
	}
	return nil
}
func ResolveManagedTargetName(loc LibraryLocation, originalName string) (string, error) {
	full, err := ResolveAvailablePath(loc.FilesDirPath(), originalName)
	if err != nil {
		return "", err
	}
	return filepath.Base(full), nil
}
func ResolveAvailablePath(dir, name string) (string, error) {
	for n := 1; ; n++ {
		tryName := CollisionName(name, n)
		if _, err := os.Lstat(filepath.Join(dir, tryName)); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return "", fmt.Errorf("检查目标文件名冲突失败: %w", err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil && !os.IsNotExist(err) {
			return "", fmt.Errorf("检查目标文件名冲突失败: %w", err)
		}
		conflict := false
		for _, e := range entries {
			if strings.EqualFold(e.Name(), tryName) {
				conflict = true
				break
			}
		}
		if !conflict {
			return filepath.Join(dir, tryName), nil
		}
	}
}
func PlaceStagedFile(loc LibraryLocation, stagedPath, originalName string) (string, error) {
	dir := loc.FilesDirPath()
	if err := ensureRealDirWithinLibrary(loc, dir, FilesDirName, "落位入库文件"); err != nil {
		return "", err
	}
	firstName, err := ResolveManagedTargetName(loc, originalName)
	if err != nil {
		return "", err
	}
	for n := 1; ; n++ {
		name := firstName
		if n > 1 {
			name = CollisionName(originalName, n)
		}
		if err := PlaceFileNoReplace(stagedPath, filepath.Join(dir, name)); err == nil {
			SyncDirBestEffort(dir)
			return name, nil
		} else if !errors.Is(err, ErrPathExists) {
			return "", fmt.Errorf("提交入库文件失败: %w", err)
		}
	}
}
func PlaceStagedFileIntoDir(targetDir, stagedPath, originalName string) (string, error) {
	if info, err := os.Lstat(targetDir); err != nil {
		return "", fmt.Errorf("检查目标挂载目录失败: %w", err)
	} else if !info.IsDir() {
		return "", fmt.Errorf("目标路径不是目录: %s", targetDir)
	}
	realDir, err := evalRealPath(targetDir)
	if err != nil {
		return "", fmt.Errorf("解析目标挂载目录真实路径失败: %w", err)
	}
	for n := 1; n <= 10000; n++ {
		name := CollisionName(originalName, n)
		dst := filepath.Join(realDir, name)
		if err := requireWithin(realDir, dst, "目标文件真实路径越出挂载目录，已拒绝落位"); err != nil {
			return "", err
		}
		err := PlaceFileNoReplace(stagedPath, dst)
		if errors.Is(err, syscall.EXDEV) {
			err = copyCrossDevice(stagedPath, dst)
		}
		if err == nil {
			SyncDirBestEffort(realDir)
			return name, nil
		}
		if !errors.Is(err, ErrPathExists) {
			return "", err
		}
	}
	return "", fmt.Errorf("同名文件过多，无法为 %s 分配不冲突的目标文件名", originalName)
}
func copyCrossDevice(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("打开暂存文件失败: %w", err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		if os.IsExist(err) {
			return fmt.Errorf("%s: %w", dst, ErrPathExists)
		}
		return fmt.Errorf("跨卷创建目标文件失败: %w", err)
	}
	if err := copyIntoStagedFile(in, out, dst); err != nil {
		return fmt.Errorf("跨卷落位文件失败: %w", err)
	}
	if rmErr := os.Remove(src); rmErr != nil && !os.IsNotExist(rmErr) {
		return fmt.Errorf("跨卷落位后清理暂存文件失败: %w", rmErr)
	}
	return nil
}
func (SystemTrashService) MoveToTrash(path string) (string, error) {
	return mygo.Shell.TrashItemResult(path)
}
func MoveToSystemTrash(path string) (string, error) { return SystemTrashService{}.MoveToTrash(path) }
func (SystemTrashService) PutBack(trashPath, dst string) error {
	if err := PlaceFileNoReplace(trashPath, dst); err == nil {
		SyncDirBestEffort(filepath.Dir(dst))
		return nil
	} else if !errors.Is(err, syscall.EXDEV) {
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
func RestoreFileFromTrash(trash TrashService, loc LibraryLocation, trashPath, desiredPath string) (string, error) {
	dir := filepath.Dir(desiredPath)
	check := func() error {
		if within, err := RealPathWithinLibrary(loc, dir); err != nil {
			return fmt.Errorf("校验放回目录真实位置失败: %w", err)
		} else if !within {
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
func BackupDatabaseOnOpen(loc LibraryLocation, now time.Time) (bool, string, error) {
	return BackupDatabaseFileOnOpen(loc, loc.DatabasePath(), now)
}
func hasNonEmptyFile(path, label string) (bool, error) {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("检查%s失败: %w", label, err)
	}
	if info.IsDir() {
		return false, fmt.Errorf("%s路径异常为目录: %s", label, path)
	}
	return info.Size() > 0, nil
}
func BackupDatabaseFileOnOpen(loc LibraryLocation, dbPath string, now time.Time) (bool, string, error) {
	date, backupDir := now.Format("20060102"), loc.BackupsDirPath()
	backupPath := filepath.Join(backupDir, date+".db")
	if info, err := os.Lstat(backupPath); err == nil {
		if info.IsDir() {
			return false, backupPath, fmt.Errorf("当日备份路径异常为目录: %s", backupPath)
		}
		return false, backupPath, nil
	} else if !os.IsNotExist(err) {
		return false, backupPath, fmt.Errorf("检查当日备份失败: %w", err)
	}
	if info, err := os.Stat(dbPath); err != nil {
		return false, backupPath, fmt.Errorf("主库文件不可读: %w", err)
	} else if info.IsDir() {
		return false, backupPath, fmt.Errorf("主库路径异常为目录: %s", dbPath)
	}
	hasWAL, err := hasNonEmptyFile(dbPath+"-wal", "主库 WAL")
	if err != nil {
		return false, backupPath, err
	}
	tmpDir := loc.TmpDirPath()
	for _, d := range []string{backupDir, tmpDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return false, backupPath, fmt.Errorf("创建备份目录失败: %w", err)
		}
	}
	nonce := time.Now().UnixNano()
	tmpBackup, tmpWal := filepath.Join(tmpDir, fmt.Sprintf("backup-%s-%d.tmp", date, nonce)), filepath.Join(tmpDir, fmt.Sprintf("backup-%s-%d.tmp-wal", date, nonce))
	defer func() { _ = os.Remove(tmpBackup); _ = os.Remove(tmpWal) }()
	if err := StageFileToTemp(dbPath, tmpBackup); err != nil {
		return false, backupPath, fmt.Errorf("准备主库备份临时文件失败: %w", err)
	}
	if hasWAL {
		if err := StageFileToTemp(dbPath+"-wal", tmpWal); err != nil {
			return false, backupPath, fmt.Errorf("准备主库 WAL 备份临时文件失败: %w", err)
		}
	}
	backupWal := backupPath + "-wal"
	if err := os.Remove(backupWal); err != nil && !os.IsNotExist(err) {
		return false, backupPath, fmt.Errorf("清理残留备份 WAL 失败: %w", err)
	}
	if hasWAL {
		if err := os.Rename(tmpWal, backupWal); err != nil {
			return false, backupPath, fmt.Errorf("提交主库 WAL 备份失败: %w", err)
		}
	}
	if err := os.Rename(tmpBackup, backupPath); err != nil {
		if hasWAL {
			_ = os.Remove(backupWal)
		}
		return false, backupPath, fmt.Errorf("提交主库备份失败: %w", err)
	}
	SyncDirBestEffort(backupDir)
	return true, backupPath, nil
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
func ListBackupDatesSortedDesc(loc LibraryLocation) ([]string, error) {
	names, err := ListBackupNames(loc)
	if err != nil {
		return nil, err
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	return names, nil
}
func PruneBackups(loc LibraryLocation) error {
	names, err := ListBackupNames(loc)
	if err != nil || len(names) <= BackupKeepCount {
		return err
	}
	for _, name := range names[:len(names)-BackupKeepCount] {
		for _, sfx := range []string{"", "-wal"} {
			if err := os.Remove(filepath.Join(loc.BackupsDirPath(), name) + sfx); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("清理旧备份 %s%s 失败: %w", name, sfx, err)
			}
		}
	}
	return nil
}
func RestoreFromBackup(loc LibraryLocation, ts time.Time, verifyDB func(stagedDB string) error) error {
	return RestoreDatabaseFileFromBackup(loc, loc.DatabasePath(), ts, verifyDB)
}
func RestoreDatabaseFileFromBackup(loc LibraryLocation, dbPath string, ts time.Time, verifyDB func(stagedDB string) error) error {
	if strings.TrimSpace(dbPath) == "" {
		return fmt.Errorf("待恢复的数据库文件路径为空")
	}
	backup := LatestBackup(loc)
	if backup == "" {
		return fmt.Errorf("没有可用的每日备份")
	}
	if err := os.MkdirAll(loc.TmpDirPath(), 0o755); err != nil {
		return fmt.Errorf("创建恢复临时目录失败: %w", err)
	}
	stageDir, err := os.MkdirTemp(loc.TmpDirPath(), "restore-stage-*")
	if err != nil {
		return fmt.Errorf("创建恢复隔离目录失败: %w", err)
	}
	defer os.RemoveAll(stageDir)
	stagedDB := filepath.Join(stageDir, filepath.Base(dbPath))
	if err := StageFileToTemp(backup, stagedDB); err != nil {
		return fmt.Errorf("读取最近备份失败（%s）: %w", backup, err)
	}
	if hasWAL, err := hasNonEmptyFile(backup+"-wal", "备份 WAL"); err != nil {
		return err
	} else if hasWAL {
		if err := StageFileToTemp(backup+"-wal", stagedDB+"-wal"); err != nil {
			return fmt.Errorf("读取最近备份 WAL 失败: %w", err)
		}
	}
	if verifyDB != nil {
		if err := verifyDB(stagedDB); err != nil {
			return fmt.Errorf("最近备份校验未通过（%s）: %w", backup, err)
		}
	}
	base := dbPath + ".corrupt-" + ts.Format("20060102-150405")
	corruptBase := base
	for i := 1; ; i++ {
		if i > 1 {
			corruptBase = fmt.Sprintf("%s-%d", base, i)
		}
		busy := false
		for _, sfx := range []string{"", "-wal", "-shm"} {
			if _, err := os.Lstat(corruptBase + sfx); err == nil {
				busy = true
				break
			}
		}
		if !busy {
			break
		}
	}
	var moved [][2]string
	rollback := func() {
		for i := len(moved) - 1; i >= 0; i-- {
			_ = os.Rename(moved[i][1], moved[i][0])
		}
	}
	for _, sfx := range []string{"", "-wal", "-shm"} {
		orig, keep := dbPath+sfx, corruptBase+sfx
		info, err := os.Lstat(orig)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || info.IsDir() {
			rollback()
			if err != nil {
				return fmt.Errorf("检查主库文件 %s 失败: %w", filepath.Base(orig), err)
			}
			return fmt.Errorf("主库路径 %s 异常为目录，已中止恢复以防误伤", filepath.Base(orig))
		}
		if err := os.Rename(orig, keep); err != nil {
			rollback()
			return fmt.Errorf("移走旧文件 %s 失败: %w", filepath.Base(orig), err)
		}
		moved = append(moved, [2]string{orig, keep})
	}
	if err := os.Rename(stagedDB, dbPath); err != nil {
		rollback()
		return fmt.Errorf("切换恢复后的主库失败: %w", err)
	}
	_ = os.Remove(corruptBase + "-shm")
	SyncDirBestEffort(filepath.Dir(dbPath))
	return nil
}
