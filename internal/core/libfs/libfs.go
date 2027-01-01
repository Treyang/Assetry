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
	"slices"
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
	base := filepath.Base(l.RootPath)
	return pick(base != "" && base != "." && base != string(filepath.Separator), base, l.RootPath)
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
func statDir(path, label string) (info os.FileInfo, err error) {
	defer catchErr(&err)
	info, err = os.Stat(path)
	if err != nil {
		guardf(os.IsNotExist(err), "%s不存在: %s", label, path)
		checkf(err, "检查%s失败", label)
	}
	guardf(!info.IsDir(), "%s不是文件夹: %s", label, path)
	return info, nil
}
func lstatRegular(path, notExistMsg, notRegMsg string) (info os.FileInfo, err error) {
	defer catchErr(&err)
	info, err = os.Lstat(path)
	if err != nil {
		guardf(os.IsNotExist(err) && notExistMsg != "", "%s", notExistMsg)
		checkf(err, "读取文件信息失败")
	}
	guardf(info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular(), "%s", notRegMsg)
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
		return res(pick(os.IsNotExist(err), DirectoryMissing, DirectoryUnreadableOrUnwritable), 0)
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
	return res(pick(count == 0, DirectoryEmpty, DirectoryNonEmptyNonLibrary), count)
}
func prepareAndVerifyDirs(loc LibraryLocation, dirs []namedDir, action string) (err error) {
	defer catchErr(&err)
	for _, d := range dirs {
		check(ensureRealDirWithinLibrary(loc, d.path, d.label, action))
	}
	for _, d := range dirs {
		checkf(os.MkdirAll(d.path, 0o755), "创建 %s 目录失败", d.label)
		check(ensureRealDirWithinLibrary(loc, d.path, d.label, action))
	}
	return nil
}
func PrepareLibraryStructure(loc LibraryLocation) (err error) {
	defer catchErr(&err)
	checkf(os.MkdirAll(loc.RootPath, 0o755), "创建库根目录失败")
	return prepareAndVerifyDirs(loc, []namedDir{{loc.FilesDirPath(), FilesDirName}, {loc.MetaDirPath(), MetaDirName}, {loc.ThumbsDirPath(), "thumbs"}, {loc.BackupsDirPath(), "backups"}, {loc.SnapshotsDirPath(), "snapshots"}, {loc.TmpDirPath(), "tmp"}}, "初始化库目录")
}
func PrepareHubStructure(loc LibraryLocation) (err error) {
	defer catchErr(&err)
	guardf(strings.TrimSpace(loc.RootPath) == "", "数据目录路径为空")
	guardf(IsPathUnderICloudDrive(loc.RootPath), "数据目录不能位于 iCloud Drive 下（云端同步会导致 SQLite 索引损坏）: %s", loc.RootPath)
	checkf(os.MkdirAll(loc.RootPath, 0o755), "创建数据目录失败")
	// 统一数据目录的「全部」兜底目录是 files/；旧库的 收件箱/ 由迁移逻辑并入，初始化阶段不再创建。
	return prepareAndVerifyDirs(loc, []namedDir{{loc.MetaDirPath(), MetaDirName}, {loc.ThumbsDirPath(), "thumbs"}, {loc.BackupsDirPath(), "backups"}, {loc.SnapshotsDirPath(), "snapshots"}, {loc.TmpDirPath(), "tmp"}, {loc.FilesDirPath(), FilesDirName}, {loc.ScreenshotsDirPath(), ScreenshotsDirName}, {loc.WorkspacesDirPath(), WorkspacesDirName}, {filepath.Join(loc.RootPath, CollectionsDirName), CollectionsDirName}, {loc.CollectionsMediaDirPath(), filepath.Join(CollectionsDirName, CollectionsMediaSubdirName)}}, "初始化数据目录")
}
func ensureRealDirWithinLibrary(loc LibraryLocation, path, label, action string) (err error) {
	defer catchErr(&err)
	if info, e := os.Lstat(path); e == nil {
		guardf(info.Mode()&os.ModeSymlink != 0, "%s 是符号链接，已拒绝%s: %s", label, action, path)
		guardf(!info.IsDir(), "%s 路径已存在但不是目录，已拒绝%s: %s", label, action, path)
	} else if !os.IsNotExist(e) {
		checkf(e, "检查 %s 路径失败", label)
	}
	within := mustWrap(RealPathWithinLibrary(loc, path))("校验 %s 真实位置失败", label)
	guardf(!within, "%s 真实路径在库外，已拒绝%s: %s", label, action, path)
	return nil
}
func CleanTmpDir(loc LibraryLocation) (err error) {
	defer catchErr(&err)
	tmpDir := loc.TmpDirPath()
	if _, e := os.Lstat(tmpDir); os.IsNotExist(e) {
		return nil
	}
	check(ensureRealDirWithinLibrary(loc, tmpDir, "tmp", "清理"))
	for _, e := range mustWrap(os.ReadDir(tmpDir))("读取 tmp 目录失败") {
		checkf(os.RemoveAll(filepath.Join(tmpDir, e.Name())), "清理 tmp 残留文件 %s 失败", e.Name())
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
func RealPathWithin(root, path string) (within bool, err error) {
	defer catchErr(&err)
	return isCleanedPathWithin(mustWrap(evalRealPath(root))("解析根目录真实路径失败"), mustWrap(evalRealPath(path))("解析目标真实路径失败")), nil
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
func PathsOverlapOrNested(pathA, pathB string) (overlap bool, err error) {
	defer catchErr(&err)
	realA, realB := must(evalRealPath(pathA)), must(evalRealPath(pathB))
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
func validateMountCandidate(rawPath, dataDir string, existingRoots []string, probeWritable bool) (res MountValidationResult, err error) {
	defer catchErr(&err)
	trimmed := strings.TrimSpace(rawPath)
	guardf(trimmed == "", "文件夹路径不能为空")
	info := must(statDir(trimmed, "文件夹"))
	mustWrap(os.ReadDir(trimmed))("文件夹无读取权限")
	realRoot := mustWrap(evalRealPath(trimmed))("解析文件夹真实路径失败")
	check(checkForbiddenMountRoot(realRoot))
	if strings.TrimSpace(dataDir) != "" && mustWrap(PathsOverlapOrNested(realRoot, dataDir))("校验与数据目录嵌套关系失败") {
		guardf(!must(isWorkspacesMountCandidate(realRoot, dataDir)), "不能挂载 AsseTry 数据目录及其父/子目录: %s", realRoot)
	}
	if mustWrap(isSystemHubDir(realRoot, dataDir))("校验内置目录失败") {
		guardf(true, "「%s」是数据目录的内置目录，不能重复挂载", filepath.Base(realRoot))
	}
	for _, existing := range existingRoots {
		if strings.TrimSpace(existing) == "" {
			continue
		}
		overlap, e := PathsOverlapOrNested(realRoot, existing)
		if e != nil {
			clean := filepath.Clean(existing)
			overlap = isCleanedPathWithin(clean, realRoot) || isCleanedPathWithin(realRoot, clean)
		}
		guardf(overlap, "该文件夹与已挂载目录「%s」重复或存在嵌套关系，无需重复添加", filepath.Base(existing))
	}
	dev, inode, e := StatDirIdentity(realRoot)
	checkf(e, "读取文件夹设备与 inode 标识失败")
	name := filepath.Base(realRoot)
	name = pick(name == "" || name == "." || name == string(filepath.Separator), realRoot, name)
	writable := info.Mode().Perm()&0o222 != 0
	if probeWritable {
		writable = isDirectoryWritable(realRoot)
	}
	return MountValidationResult{RealRootPath: realRoot, DisplayName: name, Dev: dev, Inode: inode, Writable: writable, InICloudDrive: IsPathUnderICloudDrive(realRoot)}, nil
}

// isSystemHubDir 判定 realRoot 是否为数据目录下的内置目录（files / 收件箱 / 收藏夹 / screenshots / .assetry），
// 用于拒绝把内置目录重复登记为用户挂载。dataDir 为空时不做判定。
func isSystemHubDir(realRoot, dataDir string) (isSystem bool, err error) {
	defer catchErr(&err)
	if strings.TrimSpace(dataDir) == "" || strings.TrimSpace(realRoot) == "" {
		return false, nil
	}
	realData := mustWrap(evalRealPath(dataDir))("解析数据目录真实路径失败")
	parent := filepath.Dir(realRoot)
	if parent != realData {
		return false, nil
	}
	base := filepath.Base(realRoot)
	return slices.Contains([]string{MetaDirName, InboxDirName, FilesDirName, CollectionsDirName, ScreenshotsDirName}, base), nil
}
func isWorkspacesMountCandidate(realRoot, dataDir string) (ok bool, err error) {
	defer catchErr(&err)
	realData := mustWrap(evalRealPath(dataDir))("解析数据目录真实路径失败")
	wsPath := filepath.Join(realData, WorkspacesDirName)
	if info, e := os.Lstat(wsPath); e == nil && info.Mode()&os.ModeSymlink != 0 {
		return false, nil
	} else if e != nil && !os.IsNotExist(e) {
		checkf(e, "检查 workspaces 目录失败")
	}
	if !isStrictlyWithinCleaned(mustWrap(evalRealPath(wsPath))("解析 workspaces 真实路径失败"), realRoot) {
		return false, nil
	}
	for _, name := range []string{MetaDirName, InboxDirName, FilesDirName, CollectionsDirName, ScreenshotsDirName} {
		if realRes, e := evalRealPath(filepath.Join(realData, name)); e == nil && (isCleanedPathWithin(realRes, realRoot) || (sameOrAncestorByStat(realRes, realRoot) && sameOrAncestorByStat(realRoot, realRes))) {
			return false, nil
		}
	}
	return true, nil
}
func CreateWorkspaceDirectory(hubDataDir, parentDir, name string) (realTarget string, err error) {
	defer catchErr(&err)
	cleanName := strings.TrimSpace(name)
	check(ValidateMountEntryName(cleanName))
	parent := strings.TrimSpace(parentDir)
	if parent == "" {
		trimmed := strings.TrimSpace(hubDataDir)
		guardf(trimmed == "", "数据目录路径为空，无法定位 workspaces 目录")
		loc := NewLibraryLocation(trimmed)
		must(statDir(loc.RootPath, "数据目录"))
		wsPath := loc.WorkspacesDirPath()
		if info, e := os.Lstat(wsPath); e == nil {
			guardf(info.Mode()&os.ModeSymlink != 0, "%s 是符号链接，已拒绝在其内创建文件夹: %s", WorkspacesDirName, wsPath)
			guardf(!info.IsDir(), "%s 路径已存在但不是文件夹: %s", WorkspacesDirName, wsPath)
		} else if os.IsNotExist(e) {
			if e := os.Mkdir(wsPath, 0o755); e != nil && !os.IsExist(e) {
				checkf(e, "创建 %s 目录失败", WorkspacesDirName)
			}
		} else {
			checkf(e, "检查 %s 目录失败", WorkspacesDirName)
		}
		realWS := mustWrap(evalRealPath(wsPath))("解析 %s 真实路径失败", WorkspacesDirName)
		realRoot := mustWrap(evalRealPath(loc.RootPath))("解析数据目录真实路径失败")
		guardf(!isStrictlyWithinCleaned(realRoot, realWS), "%s 真实路径越出数据目录，已拒绝: %s", WorkspacesDirName, realWS)
		parent = realWS
	} else {
		parent = mustWrap(evalRealPath(parent))("解析父目录真实路径失败")
		must(statDir(parent, "父目录"))
	}
	target := filepath.Join(parent, cleanName)
	if _, e := os.Lstat(target); e == nil {
		guardf(true, "同名文件夹已存在: %s", target)
	} else if !os.IsNotExist(e) {
		checkf(e, "检查目标文件夹失败")
	}
	if e := os.Mkdir(target, 0o755); e != nil {
		guardf(os.IsExist(e), "同名文件夹已存在: %s", target)
		checkf(e, "创建文件夹失败")
	}
	realTarget = mustWrap(evalRealPath(target))("解析新建文件夹真实路径失败")
	guardf(!isStrictlyWithinCleaned(parent, realTarget), "新建文件夹真实路径越出父目录，已拒绝: %s", realTarget)
	return realTarget, nil
}
func checkForbiddenMountRoot(realRoot string) (err error) {
	defer catchErr(&err)
	clean := filepath.Clean(realRoot)
	forbiddenExact := []string{string(filepath.Separator), "/System", "/Applications", "/Library", "/usr", "/bin", "/sbin", "/etc", "/private/etc", "/dev"}
	if home, e := os.UserHomeDir(); e == nil && strings.TrimSpace(home) != "" {
		if realHome, e := evalRealPath(home); e == nil {
			libDir := filepath.Join(realHome, "Library")
			forbiddenExact = append(forbiddenExact, realHome, libDir)
			guardf(isCleanedPathWithin(libDir, clean) && !IsPathUnderICloudDrive(clean), "不支持挂载系统资源库目录: %s", realRoot)
		}
	}
	for _, f := range forbiddenExact {
		if rf, e := evalRealPath(f); (e == nil && (clean == rf || (sameOrAncestorByStat(rf, clean) && sameOrAncestorByStat(clean, rf)))) || (e != nil && clean == filepath.Clean(f)) {
			guardf(true, "不支持直接挂载系统目录或家目录根: %s", realRoot)
		}
	}
	for _, tree := range []string{"/System", "/Applications", "/usr", "/bin", "/sbin"} {
		target := tree
		if rf, e := evalRealPath(tree); e == nil {
			target = rf
		}
		guardf(isCleanedPathWithin(target, clean), "不支持挂载系统受保护目录: %s", realRoot)
	}
	return nil
}
func ShouldExcludeMountEntry(name string, isDir bool, extraGlobs []string) bool {
	if name == "" || strings.HasPrefix(name, ".") || (isDir && (builtinExcludedDirNames[name] || macOSBundleExts[strings.ToLower(filepath.Ext(name))])) || (!isDir && strings.HasSuffix(strings.ToLower(name), ".log")) {
		return true
	}
	return slices.ContainsFunc(extraGlobs, func(p string) bool {
		p = strings.TrimSpace(p)
		if p == "" {
			return false
		}
		ok, err := filepath.Match(p, name)
		return err == nil && ok
	})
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
func writeSnapshotReader(loc LibraryLocation, r io.Reader) (sha string, written int64, err error) {
	defer catchErr(&err)
	checkf(os.MkdirAll(loc.TmpDirPath(), 0o755), "创建快照临时目录失败")
	check(ensureRealDirWithinLibrary(loc, loc.TmpDirPath(), "tmp", "写入快照"))
	tmpFile := mustWrap(os.CreateTemp(loc.TmpDirPath(), "snap-*"))("创建快照临时文件失败")
	tmpPath := tmpFile.Name()
	defer func() {
		if tmpPath != "" {
			_ = os.Remove(tmpPath)
		}
	}()
	h := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(tmpFile, h), io.LimitReader(r, MaxAssetSnapshotBytes+1))
	syncErr, closeErr := tmpFile.Sync(), tmpFile.Close()
	checkf(copyErr, "写入快照临时文件失败")
	guardf(written > MaxAssetSnapshotBytes, "快照内容超过上限（%d MiB）", MaxAssetSnapshotBytes>>20)
	checkf(errors.Join(syncErr, closeErr), "落盘快照临时文件失败")
	sha = hex.EncodeToString(h.Sum(nil))
	target, ok := SnapshotFilePath(loc, sha)
	guardf(!ok, "无法定位快照存储路径")
	check(prepareAndVerifyDirs(loc, []namedDir{{loc.SnapshotsDirPath(), "snapshots"}, {filepath.Dir(target), "snapshots"}}, "写入快照"))
	// 独占落位，冲突时只复用已校验的同一内容，不覆盖损坏文件。
	if e := PlaceFileNoReplace(tmpPath, target); e != nil {
		if !errors.Is(e, ErrPathExists) {
			return "", 0, fmt.Errorf("提交快照文件失败: %w", e)
		}
		if _, e = ReadSnapshotBytes(loc, sha); e != nil {
			return "", 0, e
		}
	} else {
		tmpPath = ""
	}
	return sha, written, nil
}
func WriteSnapshotBytes(loc LibraryLocation, data []byte) (string, int64, error) {
	if int64(len(data)) > MaxAssetSnapshotBytes {
		return "", 0, fmt.Errorf("快照内容超过上限（%d MiB）", MaxAssetSnapshotBytes>>20)
	}
	return writeSnapshotReader(loc, bytes.NewReader(data))
}
func WriteSnapshotFromFile(loc LibraryLocation, srcPath string) (sha string, size int64, err error) {
	defer catchErr(&err)
	info := mustWrap(os.Stat(srcPath))("读取待快照文件失败")
	guardf(!info.Mode().IsRegular(), "待快照路径不是普通文件: %s", srcPath)
	guardf(info.Size() > MaxAssetSnapshotBytes, "文件过大（%.1f MiB），超过单份快照上限 %d MiB", float64(info.Size())/(1<<20), MaxAssetSnapshotBytes>>20)
	f := mustWrap(os.Open(srcPath))("打开待快照文件失败")
	defer f.Close()
	return writeSnapshotReader(loc, f)
}
func ReadSnapshotBytes(loc LibraryLocation, sha string) (data []byte, err error) {
	defer catchErr(&err)
	target, ok := SnapshotFilePath(loc, sha)
	guardf(!ok, "快照标识非法")
	check(ensureRealDirWithinLibrary(loc, filepath.Dir(target), "snapshots", "读取快照"))
	before := must(lstatRegular(target, "快照不存在或不可读取", "快照对象不是普通文件"))
	check(ensureRealDirWithinLibrary(loc, loc.SnapshotsDirPath(), "snapshots", "读取快照"))
	f := mustWrap(os.Open(target))("无法打开快照")
	defer f.Close()
	info := must(f.Stat())
	guardf(!os.SameFile(before, info) || !info.Mode().IsRegular() || info.Size() > MaxAssetSnapshotBytes, "快照异常或超过大小限制")
	data = must(io.ReadAll(io.LimitReader(f, MaxAssetSnapshotBytes+1)))
	guardf(len(data) > MaxAssetSnapshotBytes || HashTextContent(data) != sha, "快照已损坏，内容与保存时不一致")
	return data, nil
}
func CloneOrCopyFile(src, dst string) (strategy string, err error) {
	defer catchErr(&err)
	checkf(os.MkdirAll(filepath.Dir(dst), 0o755), "创建复制目标目录失败")
	if TryCloneFile(src, dst) == nil {
		if e := FsyncFile(dst); e != nil {
			return "", RemoveResidual(dst, e)
		}
		return CopyStrategyClone, nil
	}
	check(StageFileToTemp(src, dst))
	return CopyStrategyCopy, nil
}
func FsyncFile(path string) (err error) {
	defer catchErr(&err)
	f := mustWrap(os.OpenFile(path, os.O_RDWR, 0))("打开待 fsync 文件失败")
	if e := f.Sync(); e != nil {
		_ = f.Close()
		checkf(e, "fsync 文件失败")
	}
	return f.Close()
}
func stageReaderToTemp(in io.Reader, tmpPath string) (err error) {
	defer catchErr(&err)
	checkf(os.MkdirAll(filepath.Dir(tmpPath), 0o755), "创建临时目录失败")
	out, e := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if e != nil {
		guardf(errors.Is(e, os.ErrExist), "暂存文件已存在，已拒绝覆盖: %s", tmpPath)
		checkf(e, "创建临时文件失败")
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
func Sha256File(path string) (sum string, err error) {
	defer catchErr(&err)
	f := mustWrap(os.Open(path))("打开文件计算 sha256 失败")
	defer f.Close()
	h := sha256.New()
	mustWrap(io.Copy(h, f))("计算 sha256 失败")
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
func volumeSupportsHardLinks(dir string) (ok bool, err error) {
	defer catchErr(&err)
	probe := must(os.CreateTemp(dir, ".assetry-link-probe-*"))
	p := probe.Name()
	if e := probe.Close(); e != nil {
		_ = os.Remove(p)
		checkf(e, "关闭硬链接探测文件失败")
	}
	lErr := os.Link(p, p+".link")
	_ = os.Remove(p + ".link")
	_ = os.Remove(p)
	if lErr == nil {
		return true, nil
	}
	return false, pick(linkUnsupported(lErr), nil, lErr)
}
func PlaceFileNoReplace(src, dst string) (err error) {
	defer catchErr(&err)
	if e := linkFile(src, dst); e == nil {
		if rmErr := os.Remove(src); rmErr != nil {
			if undoErr := os.Remove(dst); undoErr != nil {
				return fmt.Errorf("落位后清理暂存文件失败: %v（暂存残留: %s；目标残留: %s）", rmErr, src, dst)
			}
			return fmt.Errorf("落位后清理暂存文件失败: %w（暂存文件: %s）", rmErr, src)
		}
		return nil
	} else if errors.Is(e, os.ErrExist) {
		return fmt.Errorf("%s: %w", dst, ErrPathExists)
	} else if errors.Is(e, syscall.EPERM) {
		supported := mustWrap(volumeSupportsHardLinks(filepath.Dir(dst)))("硬链接落位被拒绝（%v），且无法判定目标卷是否支持硬链接", e)
		if supported {
			checkf(e, "硬链接落位被权限拒绝（目标卷支持硬链接，失败来自访问权限而非文件系统能力）")
		}
	} else if !linkUnsupported(e) {
		checkf(e, "硬链接落位失败")
	}
	if _, statErr := os.Lstat(dst); statErr == nil {
		return fmt.Errorf("%s: %w", dst, ErrPathExists)
	} else if !os.IsNotExist(statErr) {
		checkf(statErr, "检查目标路径失败")
	}
	if e := os.Rename(src, dst); e != nil {
		if errors.Is(e, os.ErrExist) {
			return fmt.Errorf("%s: %w", dst, ErrPathExists)
		}
		checkf(e, "改名落位失败")
	}
	return nil
}
func ResolveManagedTargetName(loc LibraryLocation, originalName string) (string, error) {
	full, err := ResolveAvailablePath(loc.FilesDirPath(), originalName)
	return pick(err == nil, filepath.Base(full), ""), err
}

// LegacyDirMerge 记录旧目录内容安全并入新目录的结果。
// Renames 是「旧相对路径 → 新相对路径」（同名冲突时用 CollisionName 加后缀），
// Rollback 用于数据库写入失败时把本次移动过的文件精确挪回原位。
type LegacyDirMerge struct {
	Moved, Collided int
	Renames         map[string]string
	Rollback        func() error
}

// MergeLegacyDirInto 把 srcDir 内的普通文件逐个挪入 dstDir 并保持子目录层级，
// 同名一律用 CollisionName 加 (2) 后缀，绝不覆盖；每个文件落位后按 SHA-256 校验，
// 任一环节失败都会把本次已移动的文件回滚回 srcDir。符号链接与非常规文件一律拒绝迁移。
func MergeLegacyDirInto(srcDir, dstDir string) (merge LegacyDirMerge, err error) {
	defer catchErr(&err)
	merge.Renames = make(map[string]string)
	srcReal := mustWrap(evalRealPath(srcDir))("解析旧目录真实路径失败")
	dstReal := mustWrap(evalRealPath(dstDir))("解析目标目录真实路径失败")
	guardf(srcReal == dstReal, "旧目录与目标目录相同，无需迁移: %s", srcReal)
	for _, root := range []string{srcReal, dstReal} {
		info := mustWrap(os.Lstat(root))("检查迁移目录失败")
		guardf(info.Mode()&os.ModeSymlink != 0 || !info.IsDir(), "迁移目录不是普通文件夹: %s", root)
	}
	type movedFile struct{ src, dst string }
	var moved []movedFile
	rollback := func() error {
		var errs []error
		for i := len(moved) - 1; i >= 0; i-- {
			mf := moved[i]
			if _, e := os.Lstat(mf.dst); os.IsNotExist(e) {
				continue
			}
			if e := os.MkdirAll(filepath.Dir(mf.src), 0o755); e != nil {
				errs = append(errs, fmt.Errorf("重建原目录失败（%s）: %w", filepath.Dir(mf.src), e))
				continue
			}
			if e := PlaceFileNoReplace(mf.dst, mf.src); e != nil {
				errs = append(errs, fmt.Errorf("回滚文件失败（%s）: %w", filepath.Base(mf.src), e))
			}
		}
		return errors.Join(errs...)
	}
	merge.Rollback = rollback
	fail := func(cause error) (LegacyDirMerge, error) {
		if rbErr := rollback(); rbErr != nil {
			return LegacyDirMerge{}, fmt.Errorf("%w；已有文件回滚失败（文件保留在 %s）: %v", cause, dstReal, rbErr)
		}
		return LegacyDirMerge{}, cause
	}
	// 内层 walk 用 catchErr 把校验类 panic 转成 error，保证失败时一定走到回滚。
	walkErr := func() (walkErr error) {
		defer catchErr(&walkErr)
		return filepath.WalkDir(srcReal, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if p == srcReal {
				return nil
			}
			rel, rErr := filepath.Rel(srcReal, p)
			if rErr != nil {
				return rErr
			}
			if d.IsDir() {
				return os.MkdirAll(filepath.Join(dstReal, rel), 0o755)
			}
			if d.Type()&os.ModeSymlink != 0 || !d.Type().IsRegular() {
				return fmt.Errorf("旧目录内出现不支持的条目（%s），已中止迁移", rel)
			}
			sum, hErr := Sha256File(p)
			if hErr != nil {
				return fmt.Errorf("读取 %s 内容指纹失败: %w", rel, hErr)
			}
			targetDir := filepath.Join(dstReal, filepath.Dir(rel))
			if mkErr := os.MkdirAll(targetDir, 0o755); mkErr != nil {
				return mkErr
			}
			target := mustWrap(ResolveAvailablePath(targetDir, filepath.Base(rel)))("分配目标文件名失败: %w")
			if filepath.Base(target) != filepath.Base(rel) {
				merge.Collided++
			}
			if placeErr := PlaceFileNoReplace(p, target); placeErr != nil {
				return fmt.Errorf("移动 %s 失败: %w", rel, placeErr)
			}
			moved = append(moved, movedFile{p, target})
			got, gErr := Sha256File(target)
			if gErr != nil || got != sum {
				return fmt.Errorf("移动 %s 后内容校验不一致，已回滚", rel)
			}
			newRel, relErr := filepath.Rel(dstReal, target)
			if relErr != nil {
				return relErr
			}
			merge.Moved++
			merge.Renames[filepath.ToSlash(rel)] = filepath.ToSlash(newRel)
			return nil
		})
	}()
	if walkErr != nil {
		return fail(fmt.Errorf("迁移旧目录内容失败: %w", walkErr))
	}
	return merge, nil
}

// RemoveEmptyDirTree 只在目录确实为空时逐层移除：先自底向上删掉空子目录，
// 再在 root 自身为空时移除它，返回 root 里仍然存在的条目数（0 表示 root 已被移除）。
// 任何非空目录与被占用的条目都原样保留，绝不递归删除内容。
func RemoveEmptyDirTree(root string) (left int, err error) {
	defer catchErr(&err)
	info, statErr := os.Lstat(root)
	if os.IsNotExist(statErr) {
		return 0, nil
	}
	checkf(statErr, "检查待清理目录失败")
	guardf(info.Mode()&os.ModeSymlink != 0 || !info.IsDir(), "待清理路径不是普通文件夹: %s", root)
	var dirs []string
	checkf(filepath.WalkDir(root, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() && p != root {
			dirs = append(dirs, p)
		}
		return nil
	}), "遍历待清理目录失败")
	slices.SortFunc(dirs, func(a, b string) int { return len(b) - len(a) })
	for _, dir := range dirs {
		entries, readErr := os.ReadDir(dir)
		checkf(readErr, "读取待清理子目录失败")
		if len(entries) == 0 {
			if rmErr := os.Remove(dir); rmErr != nil && !os.IsNotExist(rmErr) {
				return 0, fmt.Errorf("移除空目录 %s 失败: %w", dir, rmErr)
			}
		}
	}
	entries, readErr := os.ReadDir(root)
	checkf(readErr, "读取待清理目录失败")
	if len(entries) > 0 {
		return len(entries), nil
	}
	if rmErr := os.Remove(root); rmErr != nil && !os.IsNotExist(rmErr) {
		return 0, fmt.Errorf("移除空目录 %s 失败: %w", root, rmErr)
	}
	return 0, nil
}
func ResolveAvailablePath(dir, name string) (path string, err error) {
	defer catchErr(&err)
	for n := 1; ; n++ {
		tryName := CollisionName(name, n)
		if _, e := os.Lstat(filepath.Join(dir, tryName)); e == nil {
			continue
		} else if !os.IsNotExist(e) {
			checkf(e, "检查目标文件名冲突失败")
		}
		entries, e := os.ReadDir(dir)
		if e != nil && !os.IsNotExist(e) {
			checkf(e, "检查目标文件名冲突失败")
		}
		if !slices.ContainsFunc(entries, func(de os.DirEntry) bool { return strings.EqualFold(de.Name(), tryName) }) {
			return filepath.Join(dir, tryName), nil
		}
	}
}
func PlaceStagedFile(loc LibraryLocation, stagedPath, originalName string) (placed string, err error) {
	defer catchErr(&err)
	dir := loc.FilesDirPath()
	check(ensureRealDirWithinLibrary(loc, dir, FilesDirName, "落位入库文件"))
	firstName := must(ResolveManagedTargetName(loc, originalName))
	for n := 1; ; n++ {
		name := pick(n == 1, firstName, CollisionName(originalName, n))
		if e := PlaceFileNoReplace(stagedPath, filepath.Join(dir, name)); e == nil {
			SyncDirBestEffort(dir)
			return name, nil
		} else if !errors.Is(e, ErrPathExists) {
			checkf(e, "提交入库文件失败")
		}
	}
}
func PlaceStagedFileIntoDir(targetDir, stagedPath, originalName string) (placed string, err error) {
	defer catchErr(&err)
	info := mustWrap(os.Lstat(targetDir))("检查目标挂载目录失败")
	guardf(!info.IsDir(), "目标路径不是目录: %s", targetDir)
	realDir := mustWrap(evalRealPath(targetDir))("解析目标挂载目录真实路径失败")
	for n := 1; n <= 10000; n++ {
		name := CollisionName(originalName, n)
		dst := filepath.Join(realDir, name)
		check(requireWithin(realDir, dst, "目标文件真实路径越出挂载目录，已拒绝落位"))
		e := PlaceFileNoReplace(stagedPath, dst)
		if errors.Is(e, syscall.EXDEV) {
			e = copyCrossDevice(stagedPath, dst)
		}
		if e == nil {
			SyncDirBestEffort(realDir)
			return name, nil
		}
		if !errors.Is(e, ErrPathExists) {
			return "", e
		}
	}
	return "", fmt.Errorf("同名文件过多，无法为 %s 分配不冲突的目标文件名", originalName)
}
func copyCrossDevice(src, dst string) (err error) {
	defer catchErr(&err)
	in := mustWrap(os.Open(src))("打开暂存文件失败")
	defer in.Close()
	out, e := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if e != nil {
		if os.IsExist(e) {
			return fmt.Errorf("%s: %w", dst, ErrPathExists)
		}
		checkf(e, "跨卷创建目标文件失败")
	}
	checkf(copyIntoStagedFile(in, out, dst), "跨卷落位文件失败")
	if rmErr := os.Remove(src); rmErr != nil && !os.IsNotExist(rmErr) {
		checkf(rmErr, "跨卷落位后清理暂存文件失败")
	}
	return nil
}
func (SystemTrashService) MoveToTrash(path string) (string, error) {
	return mygo.Shell.TrashItemResult(path)
}
func MoveToSystemTrash(path string) (string, error) { return SystemTrashService{}.MoveToTrash(path) }
func (SystemTrashService) PutBack(trashPath, dst string) (err error) {
	defer catchErr(&err)
	if e := PlaceFileNoReplace(trashPath, dst); e == nil {
		SyncDirBestEffort(filepath.Dir(dst))
		return nil
	} else if !errors.Is(e, syscall.EXDEV) {
		return e
	}
	tmpPath := mustWrap(stageFileToSiblingTemp(trashPath, dst))("从废纸篓复制文件失败")
	if e := PlaceFileNoReplace(tmpPath, dst); e != nil {
		return RemoveResidual(tmpPath, fmt.Errorf("放回原位置失败: %w", e))
	}
	SyncDirBestEffort(filepath.Dir(dst))
	if e := os.Remove(trashPath); e != nil {
		return fmt.Errorf("清理废纸篓原件失败: %w（残留: %s）", e, trashPath)
	}
	return nil
}
func stageFileToSiblingTemp(src, dst string) (tmpPath string, err error) {
	defer catchErr(&err)
	in := must(os.Open(src))
	defer in.Close()
	out := must(os.CreateTemp(filepath.Dir(dst), restoreStagePrefix+"*"+restoreStageSuffix))
	tmpPath = out.Name()
	if e := out.Chmod(0o644); e != nil {
		_ = out.Close()
		_ = os.Remove(tmpPath)
		checkf(e, "修正暂存文件权限失败")
	}
	check(copyIntoStagedFile(in, out, tmpPath))
	return tmpPath, nil
}
func RestoreFileFromTrash(trash TrashService, loc LibraryLocation, trashPath, desiredPath string) (target string, err error) {
	defer catchErr(&err)
	dir := filepath.Dir(desiredPath)
	verifyDir := func() {
		within := mustWrap(RealPathWithinLibrary(loc, dir))("校验放回目录真实位置失败")
		guardf(!within, "放回目录真实路径不在库内（可能是符号链接），已拒绝放回: %s", dir)
	}
	verifyDir()
	checkf(os.MkdirAll(dir, 0o755), "创建放回目录失败")
	verifyDir()
	for n, base := 1, filepath.Base(desiredPath); ; n++ {
		target = filepath.Join(dir, CollisionName(base, n))
		if e := trash.PutBack(trashPath, target); e == nil {
			return target, nil
		} else if !errors.Is(e, ErrPathExists) {
			return "", e
		}
	}
}
func BackupDatabaseOnOpen(loc LibraryLocation, now time.Time) (bool, string, error) {
	return BackupDatabaseFileOnOpen(loc, loc.DatabasePath(), now)
}
func hasNonEmptyFile(path, label string) (nonEmpty bool, err error) {
	defer catchErr(&err)
	info, e := os.Stat(path)
	if os.IsNotExist(e) {
		return false, nil
	}
	checkf(e, "检查%s失败", label)
	guardf(info.IsDir(), "%s路径异常为目录: %s", label, path)
	return info.Size() > 0, nil
}
func BackupDatabaseFileOnOpen(loc LibraryLocation, dbPath string, now time.Time) (created bool, backupPath string, err error) {
	defer catchErr(&err)
	date, backupDir := now.Format("20060102"), loc.BackupsDirPath()
	backupPath = filepath.Join(backupDir, date+".db")
	if info, e := os.Lstat(backupPath); e == nil {
		guardf(info.IsDir(), "当日备份路径异常为目录: %s", backupPath)
		return false, backupPath, nil
	} else if !os.IsNotExist(e) {
		checkf(e, "检查当日备份失败")
	}
	info := mustWrap(os.Stat(dbPath))("主库文件不可读")
	guardf(info.IsDir(), "主库路径异常为目录: %s", dbPath)
	hasWAL := must(hasNonEmptyFile(dbPath+"-wal", "主库 WAL"))
	tmpDir := loc.TmpDirPath()
	for _, d := range []string{backupDir, tmpDir} {
		checkf(os.MkdirAll(d, 0o755), "创建备份目录失败")
	}
	nonce := time.Now().UnixNano()
	tmpBackup, tmpWal := filepath.Join(tmpDir, fmt.Sprintf("backup-%s-%d.tmp", date, nonce)), filepath.Join(tmpDir, fmt.Sprintf("backup-%s-%d.tmp-wal", date, nonce))
	defer func() { _ = os.Remove(tmpBackup); _ = os.Remove(tmpWal) }()
	checkf(StageFileToTemp(dbPath, tmpBackup), "准备主库备份临时文件失败")
	if hasWAL {
		checkf(StageFileToTemp(dbPath+"-wal", tmpWal), "准备主库 WAL 备份临时文件失败")
	}
	backupWal := backupPath + "-wal"
	if e := os.Remove(backupWal); e != nil && !os.IsNotExist(e) {
		checkf(e, "清理残留备份 WAL 失败")
	}
	if hasWAL {
		checkf(os.Rename(tmpWal, backupWal), "提交主库 WAL 备份失败")
	}
	if e := os.Rename(tmpBackup, backupPath); e != nil {
		if hasWAL {
			_ = os.Remove(backupWal)
		}
		checkf(e, "提交主库备份失败")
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
	if os.IsNotExist(err) || err != nil {
		return nil, pick(os.IsNotExist(err), nil, err)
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
	if err == nil {
		sort.Sort(sort.Reverse(sort.StringSlice(names)))
	}
	return names, err
}
func PruneBackups(loc LibraryLocation) (err error) {
	defer catchErr(&err)
	names := must(ListBackupNames(loc))
	if len(names) <= BackupKeepCount {
		return nil
	}
	for _, name := range names[:len(names)-BackupKeepCount] {
		for _, sfx := range []string{"", "-wal"} {
			if e := os.Remove(filepath.Join(loc.BackupsDirPath(), name) + sfx); e != nil && !os.IsNotExist(e) {
				checkf(e, "清理旧备份 %s%s 失败", name, sfx)
			}
		}
	}
	return nil
}
func RestoreFromBackup(loc LibraryLocation, ts time.Time, verifyDB func(stagedDB string) error) error {
	return RestoreDatabaseFileFromBackup(loc, loc.DatabasePath(), ts, verifyDB)
}
func RestoreDatabaseFileFromBackup(loc LibraryLocation, dbPath string, ts time.Time, verifyDB func(stagedDB string) error) (err error) {
	defer catchErr(&err)
	guardf(strings.TrimSpace(dbPath) == "", "待恢复的数据库文件路径为空")
	backup := LatestBackup(loc)
	guardf(backup == "", "没有可用的每日备份")
	checkf(os.MkdirAll(loc.TmpDirPath(), 0o755), "创建恢复临时目录失败")
	stageDir := mustWrap(os.MkdirTemp(loc.TmpDirPath(), "restore-stage-*"))("创建恢复隔离目录失败")
	defer os.RemoveAll(stageDir)
	stagedDB := filepath.Join(stageDir, filepath.Base(dbPath))
	checkf(StageFileToTemp(backup, stagedDB), "读取最近备份失败（%s）", backup)
	if must(hasNonEmptyFile(backup+"-wal", "备份 WAL")) {
		checkf(StageFileToTemp(backup+"-wal", stagedDB+"-wal"), "读取最近备份 WAL 失败")
	}
	if verifyDB != nil {
		checkf(verifyDB(stagedDB), "最近备份校验未通过（%s）", backup)
	}
	base, suffixes := dbPath+".corrupt-"+ts.Format("20060102-150405"), []string{"", "-wal", "-shm"}
	corruptBase := base
	for i := 1; ; i++ {
		if i > 1 {
			corruptBase = fmt.Sprintf("%s-%d", base, i)
		}
		if !slices.ContainsFunc(suffixes, func(sfx string) bool { _, e := os.Lstat(corruptBase + sfx); return e == nil }) {
			break
		}
	}
	var moved [][2]string
	defer func() {
		if r := recover(); r != nil {
			for i := len(moved) - 1; i >= 0; i-- {
				_ = os.Rename(moved[i][1], moved[i][0])
			}
			panic(r)
		}
	}()
	for _, sfx := range suffixes {
		orig, keep := dbPath+sfx, corruptBase+sfx
		info, e := os.Lstat(orig)
		if os.IsNotExist(e) {
			continue
		}
		checkf(e, "检查主库文件 %s 失败", filepath.Base(orig))
		guardf(info.IsDir(), "主库路径 %s 异常为目录，已中止恢复以防误伤", filepath.Base(orig))
		checkf(os.Rename(orig, keep), "移走旧文件 %s 失败", filepath.Base(orig))
		moved = append(moved, [2]string{orig, keep})
	}
	checkf(os.Rename(stagedDB, dbPath), "切换恢复后的主库失败")
	_ = os.Remove(corruptBase + "-shm")
	SyncDirBestEffort(filepath.Dir(dbPath))
	return nil
}
