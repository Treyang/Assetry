package libfs

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	DefaultHubDirName          = "assetry"
	HubDatabaseFileName        = "hub.sqlite"
	InboxDirName               = "收件箱"
	CollectionsDirName         = "收藏夹"
	ScreenshotsDirName         = "screenshots"
	CollectionsMediaSubdirName = "media"
	WorkspacesDirName          = "workspaces"
)

func DefaultHubDataDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", fmt.Errorf("读取用户家目录失败: %w", err)
	}
	return filepath.Join(home, DefaultHubDirName), nil
}
func (l LibraryLocation) HubDatabasePath() string {
	return filepath.Join(l.MetaDirPath(), HubDatabaseFileName)
}
func (l LibraryLocation) InboxDirPath() string { return filepath.Join(l.RootPath, InboxDirName) }
func (l LibraryLocation) CollectionsMediaDirPath() string {
	return filepath.Join(l.RootPath, CollectionsDirName, CollectionsMediaSubdirName)
}
func (l LibraryLocation) ScreenshotsDirPath() string {
	return filepath.Join(l.RootPath, ScreenshotsDirName)
}
func (l LibraryLocation) WorkspacesDirPath() string {
	return filepath.Join(l.RootPath, WorkspacesDirName)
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
func EvalRealPath(path string) (string, error) { return evalRealPath(path) }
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
func PathsOverlapOrNested(pathA, pathB string) (bool, error) {
	realA, err := evalRealPath(pathA)
	if err != nil {
		return false, err
	}
	realB, err := evalRealPath(pathB)
	if err != nil {
		return false, err
	}
	if isCleanedPathWithin(realA, realB) || isCleanedPathWithin(realB, realA) {
		return true, nil
	}
	return sameOrAncestorByStat(realA, realB) || sameOrAncestorByStat(realB, realA), nil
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

type MountValidationResult struct {
	RealRootPath, DisplayName string
	Dev, Inode                int64
	Writable, InICloudDrive   bool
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
	info, err := os.Stat(trimmed)
	if err != nil {
		if os.IsNotExist(err) {
			return MountValidationResult{}, fmt.Errorf("文件夹不存在: %s", trimmed)
		}
		return MountValidationResult{}, fmt.Errorf("无法读取文件夹 %s: %w", trimmed, err)
	}
	if !info.IsDir() {
		return MountValidationResult{}, fmt.Errorf("所选路径不是文件夹: %s", trimmed)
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
		overlap, err := PathsOverlapOrNested(realRoot, dataDir)
		if err != nil {
			return MountValidationResult{}, fmt.Errorf("校验与数据目录嵌套关系失败: %w", err)
		}
		if overlap {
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
	if info, err := os.Lstat(wsPath); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return false, nil
		}
	} else if !os.IsNotExist(err) {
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
func isStrictlyWithinCleaned(root, target string) bool {
	if rel, err := filepath.Rel(root, target); err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	rInfo, e1 := os.Stat(root)
	tInfo, e2 := os.Stat(target)
	return e1 != nil || e2 != nil || !os.SameFile(rInfo, tInfo)
}
func ensureWorkspacesDir(hubDataDir string) (string, error) {
	trimmed := strings.TrimSpace(hubDataDir)
	if trimmed == "" {
		return "", fmt.Errorf("数据目录路径为空，无法定位 workspaces 目录")
	}
	loc := NewLibraryLocation(trimmed)
	if info, err := os.Stat(loc.RootPath); err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("数据目录不存在: %s", loc.RootPath)
		}
		return "", fmt.Errorf("检查数据目录失败: %w", err)
	} else if !info.IsDir() {
		return "", fmt.Errorf("数据目录路径不是文件夹: %s", loc.RootPath)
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
	return realWS, nil
}
func CreateWorkspaceDirectory(hubDataDir, parentDir, name string) (string, error) {
	cleanName := strings.TrimSpace(name)
	if err := ValidateMountEntryName(cleanName); err != nil {
		return "", err
	}
	parent := strings.TrimSpace(parentDir)
	if parent == "" {
		var err error
		if parent, err = ensureWorkspacesDir(hubDataDir); err != nil {
			return "", err
		}
	} else {
		realParent, err := evalRealPath(parent)
		if err != nil {
			return "", fmt.Errorf("解析父目录真实路径失败: %w", err)
		}
		if info, err := os.Stat(realParent); err != nil {
			if os.IsNotExist(err) {
				return "", fmt.Errorf("父目录不存在: %s", parent)
			}
			return "", fmt.Errorf("检查父目录失败: %w", err)
		} else if !info.IsDir() {
			return "", fmt.Errorf("父目录不是文件夹: %s", parent)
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

var (
	macOSBundleExts         = map[string]bool{".app": true, ".photoslibrary": true, ".fcpbundle": true, ".musiclibrary": true, ".tvlibrary": true, ".bundle": true, ".framework": true, ".xcodeproj": true, ".xcworkspace": true, ".kext": true, ".plugin": true, ".prefpane": true, ".appex": true, ".localized": true}
	builtinExcludedDirNames = map[string]bool{"node_modules": true, "dist": true, "build": true, "target": true, "__pycache__": true}
)

func ShouldExcludeMountEntry(name string, isDir bool, extraGlobs []string) bool {
	if name == "" || strings.HasPrefix(name, ".") {
		return true
	}
	if isDir && (builtinExcludedDirNames[name] || macOSBundleExts[strings.ToLower(filepath.Ext(name))]) {
		return true
	}
	if !isDir && strings.HasSuffix(strings.ToLower(name), ".log") {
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
