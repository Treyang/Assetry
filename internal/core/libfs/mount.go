package libfs

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// DefaultHubDirName 是用户家目录下的默认可见数据目录名（避开 ~/Documents 防 iCloud 破坏 SQLite）。
	DefaultHubDirName = "assetry"
	// HubDatabaseFileName 是多挂载模式下的全局索引 SQLite 文件名。
	HubDatabaseFileName = "hub.sqlite"
	// InboxDirName 是数据目录内承接刘海/全局拖入的内置收件箱子目录名。
	InboxDirName = "收件箱"
	// CollectionsDirName 是数据目录内承接收藏夹媒体的子目录名。
	CollectionsDirName = "收藏夹"
	// CollectionsMediaSubdirName 是收藏夹目录下存放下载图片的二级目录名。
	CollectionsMediaSubdirName = "media"
	// WorkspacesDirName 是数据目录内承接「新建文件夹」默认落点的内置工作区目录名。
	WorkspacesDirName = "workspaces"
)

// DefaultHubDataDir 返回默认可见数据目录路径（~/assetry）。
func DefaultHubDataDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", fmt.Errorf("读取用户家目录失败: %w", err)
	}
	return filepath.Join(home, DefaultHubDirName), nil
}

// HubDatabasePath 返回数据目录内的全局索引数据库路径（<数据目录>/.assetry/hub.sqlite）。
func (l LibraryLocation) HubDatabasePath() string {
	return filepath.Join(l.MetaDirPath(), HubDatabaseFileName)
}

// InboxDirPath 返回数据目录内置「收件箱/」目录路径。
func (l LibraryLocation) InboxDirPath() string {
	return filepath.Join(l.RootPath, InboxDirName)
}

// CollectionsMediaDirPath 返回数据目录内置「收藏夹/media/」目录路径。
func (l LibraryLocation) CollectionsMediaDirPath() string {
	return filepath.Join(l.RootPath, CollectionsDirName, CollectionsMediaSubdirName)
}

// WorkspacesDirPath 返回数据目录内置「workspaces/」目录路径（新建文件夹的默认父目录）。
func (l LibraryLocation) WorkspacesDirPath() string {
	return filepath.Join(l.RootPath, WorkspacesDirName)
}

// IsPathUnderICloudDrive 判断路径是否落在 macOS iCloud Drive（~/Library/Mobile Documents）范围内。
func IsPathUnderICloudDrive(path string) bool {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return false
	}
	icloudRoot := filepath.Join(home, "Library", "Mobile Documents")
	within, err := RealPathWithin(icloudRoot, path)
	if err != nil {
		// iCloud 目录不存在或不可解析时按规范路径前缀兜底检查
		abs, absErr := filepath.Abs(path)
		if absErr != nil {
			return false
		}
		rel, relErr := filepath.Rel(icloudRoot, abs)
		return relErr == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))))
	}
	return within
}

// PrepareHubStructure 初始化统一可见数据目录（~/assetry 或自定义位置），
// 校验所有内部子目录非符号链接且位于数据目录内，拒绝落在 iCloud Drive 内。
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
	if err := ensureMetaTreeWithinLibrary(loc); err != nil {
		return err
	}
	dirs := []struct {
		path  string
		label string
	}{
		{loc.MetaDirPath(), MetaDirName},
		{loc.ThumbsDirPath(), "thumbs"},
		{loc.BackupsDirPath(), "backups"},
		{loc.TmpDirPath(), "tmp"},
		{loc.InboxDirPath(), InboxDirName},
		{loc.WorkspacesDirPath(), WorkspacesDirName},
		{filepath.Join(loc.RootPath, CollectionsDirName), CollectionsDirName},
		{loc.CollectionsMediaDirPath(), filepath.Join(CollectionsDirName, CollectionsMediaSubdirName)},
	}
	for _, d := range dirs {
		if err := ensureRealDirWithinLibrary(loc, d.path, d.label, "初始化数据目录"); err != nil {
			return err
		}
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d.path, 0o755); err != nil {
			return fmt.Errorf("创建 %s 目录失败: %w", d.label, err)
		}
		if err := ensureRealDirWithinLibrary(loc, d.path, d.label, "初始化数据目录"); err != nil {
			return err
		}
	}
	return nil
}

// EvalRealPath 解析目标路径的真实绝对路径（沿最近存在祖先解析符号链接并拼回未创建尾部）。
func EvalRealPath(path string) (string, error) {
	return evalRealPath(path)
}

// RealPathWithin 判断目标路径按真实路径是否位于指定根目录内（含根目录本身）。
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
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// PathsOverlapOrNested 判断两个目录路径是否相同或存在祖先/子孙嵌套关系。
// 结合真实路径比较与 os.SameFile 逐级向上核对，兼容符号链接与 APFS 大小写不敏感卷。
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
	// 大小写不敏感文件系统下，真实路径字符串大小写不同时仍可能是同一目录或其子孙：
	// 用 os.SameFile 逐级核对各自已存在的祖先链。
	if sameOrAncestorByStat(realA, realB) || sameOrAncestorByStat(realB, realA) {
		return true, nil
	}
	return false, nil
}

func sameOrAncestorByStat(ancestorCandidate, descendantCandidate string) bool {
	ancInfo, err := os.Stat(ancestorCandidate)
	if err != nil {
		return false
	}
	cur := descendantCandidate
	for {
		if info, statErr := os.Stat(cur); statErr == nil {
			if os.SameFile(ancInfo, info) {
				return true
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
	}
}

// MountValidationResult 描述候选挂载目录的安全校验结论。
type MountValidationResult struct {
	RealRootPath  string
	DisplayName   string
	Dev           int64
	Inode         int64
	Writable      bool
	InICloudDrive bool
}

// ValidateMountCandidate 校验用户选中的文件夹是否允许登记为挂载点：
// 拒绝非目录、系统危险目录（/、~、~/Library、/System、/Applications 等）、
// 与数据目录或任意已有挂载重复/互为父子嵌套的路径。
func ValidateMountCandidate(rawPath, dataDir string, existingRoots []string) (MountValidationResult, error) {
	return validateMountCandidate(rawPath, dataDir, existingRoots, true)
}

// ValidateMountCandidateReadOnly 与 ValidateMountCandidate 校验规则完全一致，
// 但绝不在目标目录内创建写探测文件（014 旧库只读导入要求对旧库目录零写入）。
// Writable 按权限位估算，不做实际写探测。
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
		overlap, overlapErr := PathsOverlapOrNested(realRoot, dataDir)
		if overlapErr != nil {
			return MountValidationResult{}, fmt.Errorf("校验与数据目录嵌套关系失败: %w", overlapErr)
		}
		if overlap {
			// 内置 workspaces/ 是「新建文件夹」默认落点，为它的严格子目录开一条受控白名单例外
			allowed, allowErr := isWorkspacesMountCandidate(realRoot, dataDir)
			if allowErr != nil {
				return MountValidationResult{}, allowErr
			}
			if !allowed {
				return MountValidationResult{}, fmt.Errorf("不能挂载 assetry 数据目录及其父/子目录: %s", realRoot)
			}
		}
	}

	for _, existing := range existingRoots {
		if strings.TrimSpace(existing) == "" {
			continue
		}
		overlap, overlapErr := PathsOverlapOrNested(realRoot, existing)
		if overlapErr != nil {
			// 已有离线挂载无法 stat 时降级为规范路径前缀检查
			cleanExisting := filepath.Clean(existing)
			if isCleanedPathWithin(cleanExisting, realRoot) || isCleanedPathWithin(realRoot, cleanExisting) {
				overlap = true
			}
		}
		if overlap {
			return MountValidationResult{}, fmt.Errorf("该文件夹与已挂载目录「%s」重复或存在嵌套关系，无需重复添加", filepath.Base(existing))
		}
	}

	dev, inode, statErr := StatDirIdentity(realRoot)
	if statErr != nil {
		return MountValidationResult{}, fmt.Errorf("读取文件夹设备与 inode 标识失败: %w", statErr)
	}
	name := filepath.Base(realRoot)
	if name == "" || name == "." || name == string(filepath.Separator) {
		name = realRoot
	}
	writable := info.Mode().Perm()&0o222 != 0
	if probeWritable {
		writable = isDirectoryWritable(realRoot)
	}
	return MountValidationResult{
		RealRootPath:  realRoot,
		DisplayName:   name,
		Dev:           dev,
		Inode:         inode,
		Writable:      writable,
		InICloudDrive: IsPathUnderICloudDrive(realRoot),
	}, nil
}

// isWorkspacesMountCandidate 判断候选挂载目录是否允许作为数据目录内置 workspaces/ 的严格子目录放行：
// 只承认真实路径落在 workspaces/ 之内、且既不是 workspaces 本身也不是内置 .assetry / 收件箱 / 收藏夹的目录。
// workspaces 本身是符号链接时边界无法界定，一律不放行（绝不跟随链接把白名单扩到数据目录之外）。
func isWorkspacesMountCandidate(realRoot, dataDir string) (bool, error) {
	realData, err := evalRealPath(dataDir)
	if err != nil {
		return false, fmt.Errorf("解析数据目录真实路径失败: %w", err)
	}
	workspacesPath := filepath.Join(realData, WorkspacesDirName)
	if info, lErr := os.Lstat(workspacesPath); lErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return false, nil
		}
	} else if !os.IsNotExist(lErr) {
		return false, fmt.Errorf("检查 workspaces 目录失败: %w", lErr)
	}
	realWorkspaces, err := evalRealPath(workspacesPath)
	if err != nil {
		return false, fmt.Errorf("解析 workspaces 真实路径失败: %w", err)
	}
	// 必须是 workspaces 的严格子目录：workspaces 自身与大小写不敏感卷上的同一目录都不算
	if !isStrictlyWithinCleaned(realWorkspaces, realRoot) {
		return false, nil
	}
	for _, reserved := range []string{
		filepath.Join(realData, MetaDirName),
		filepath.Join(realData, InboxDirName),
		filepath.Join(realData, CollectionsDirName),
	} {
		realReserved, rErr := evalRealPath(reserved)
		if rErr != nil {
			continue
		}
		// 内置系统目录本身及其内部路径都不允许当作普通文件夹挂载
		if isCleanedPathWithin(realReserved, realRoot) {
			return false, nil
		}
		if sameOrAncestorByStat(realReserved, realRoot) && sameOrAncestorByStat(realRoot, realReserved) {
			return false, nil
		}
	}
	return true, nil
}

// isStrictlyWithinCleaned 判断 target 是否严格位于 root 之内（不含 root 自身）。
// 除规范路径比较外再用 os.SameFile 排除大小写不敏感卷上「同一目录不同写法」的情况。
func isStrictlyWithinCleaned(root, target string) bool {
	if !isCleanedPathWithin(root, target) {
		return false
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	rootInfo, rErr := os.Stat(root)
	if rErr != nil {
		return true
	}
	if targetInfo, tErr := os.Stat(target); tErr == nil && os.SameFile(rootInfo, targetInfo) {
		return false
	}
	return true
}

// validateWorkspaceName 校验新建工作区文件夹名：只允许单层普通目录名。
func validateWorkspaceName(name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	switch {
	case trimmed == "":
		return "", fmt.Errorf("文件夹名称不能为空")
	case trimmed == "." || trimmed == "..":
		return "", fmt.Errorf("文件夹名称不能是 %q", trimmed)
	case strings.ContainsAny(trimmed, "/\\"):
		return "", fmt.Errorf("文件夹名称不能包含路径分隔符: %s", trimmed)
	case strings.HasPrefix(trimmed, "."):
		return "", fmt.Errorf("文件夹名称不能以点开头（隐藏目录不参与挂载）: %s", trimmed)
	case strings.ContainsRune(trimmed, 0):
		return "", fmt.Errorf("文件夹名称不能包含空字符")
	}
	return trimmed, nil
}

// ensureWorkspacesDir 返回 <数据目录>/workspaces/ 的真实路径；目录尚不存在时按数据目录创建。
// 创建前先确认数据目录存在、workspaces 路径不是符号链接，创建后再校验真实路径仍在数据目录内，
// 绝不把默认落点建到数据目录之外。
func ensureWorkspacesDir(hubDataDir string) (string, error) {
	trimmed := strings.TrimSpace(hubDataDir)
	if trimmed == "" {
		return "", fmt.Errorf("数据目录路径为空，无法定位 workspaces 目录")
	}
	loc := NewLibraryLocation(trimmed)
	rootInfo, err := os.Stat(loc.RootPath)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("数据目录不存在: %s", loc.RootPath)
		}
		return "", fmt.Errorf("检查数据目录失败: %w", err)
	}
	if !rootInfo.IsDir() {
		return "", fmt.Errorf("数据目录路径不是文件夹: %s", loc.RootPath)
	}
	workspacesPath := loc.WorkspacesDirPath()
	if info, lErr := os.Lstat(workspacesPath); lErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("%s 是符号链接，已拒绝在其内创建文件夹: %s", WorkspacesDirName, workspacesPath)
		}
		if !info.IsDir() {
			return "", fmt.Errorf("%s 路径已存在但不是文件夹: %s", WorkspacesDirName, workspacesPath)
		}
	} else if os.IsNotExist(lErr) {
		if mkErr := os.Mkdir(workspacesPath, 0o755); mkErr != nil && !os.IsExist(mkErr) {
			return "", fmt.Errorf("创建 %s 目录失败: %w", WorkspacesDirName, mkErr)
		}
	} else {
		return "", fmt.Errorf("检查 %s 目录失败: %w", WorkspacesDirName, lErr)
	}
	realWorkspaces, err := evalRealPath(workspacesPath)
	if err != nil {
		return "", fmt.Errorf("解析 %s 真实路径失败: %w", WorkspacesDirName, err)
	}
	realRoot, err := evalRealPath(loc.RootPath)
	if err != nil {
		return "", fmt.Errorf("解析数据目录真实路径失败: %w", err)
	}
	if !isStrictlyWithinCleaned(realRoot, realWorkspaces) {
		return "", fmt.Errorf("%s 真实路径越出数据目录，已拒绝: %s", WorkspacesDirName, realWorkspaces)
	}
	return realWorkspaces, nil
}

// CreateWorkspaceDirectory 在指定父目录下新建一个工作区文件夹并返回其真实绝对路径。
// parentDir 为空时默认落在 <数据目录>/workspaces/（尚不存在则安全创建）；自选父目录必须已存在。
// 只接受单层普通文件夹名，同名已存在直接报错，绝不覆盖或递归创建多级路径。
func CreateWorkspaceDirectory(hubDataDir, parentDir, name string) (string, error) {
	cleanName, err := validateWorkspaceName(name)
	if err != nil {
		return "", err
	}
	parent := strings.TrimSpace(parentDir)
	if parent == "" {
		workspaces, wsErr := ensureWorkspacesDir(hubDataDir)
		if wsErr != nil {
			return "", wsErr
		}
		parent = workspaces
	} else {
		realParent, pErr := evalRealPath(parent)
		if pErr != nil {
			return "", fmt.Errorf("解析父目录真实路径失败: %w", pErr)
		}
		info, sErr := os.Stat(realParent)
		if sErr != nil {
			if os.IsNotExist(sErr) {
				return "", fmt.Errorf("父目录不存在: %s", parent)
			}
			return "", fmt.Errorf("检查父目录失败: %w", sErr)
		}
		if !info.IsDir() {
			return "", fmt.Errorf("父目录不是文件夹: %s", parent)
		}
		parent = realParent
	}
	target := filepath.Join(parent, cleanName)
	if _, lErr := os.Lstat(target); lErr == nil {
		return "", fmt.Errorf("同名文件夹已存在: %s", target)
	} else if !os.IsNotExist(lErr) {
		return "", fmt.Errorf("检查目标文件夹失败: %w", lErr)
	}
	if mkErr := os.Mkdir(target, 0o755); mkErr != nil {
		if os.IsExist(mkErr) {
			return "", fmt.Errorf("同名文件夹已存在: %s", target)
		}
		return "", fmt.Errorf("创建文件夹失败: %w", mkErr)
	}
	realTarget, err := evalRealPath(target)
	if err != nil {
		return "", fmt.Errorf("解析新建文件夹真实路径失败: %w", err)
	}
	// 新建结果必须仍是父目录的真实子目录（防挂载点或符号链接在创建瞬间被替换）
	if !isStrictlyWithinCleaned(parent, realTarget) {
		return "", fmt.Errorf("新建文件夹真实路径越出父目录，已拒绝: %s", realTarget)
	}
	return realTarget, nil
}

func checkForbiddenMountRoot(realRoot string) error {
	clean := filepath.Clean(realRoot)
	// 禁止挂载文件系统根、系统核心目录与应用目录
	forbiddenExact := []string{
		string(filepath.Separator),
		"/System",
		"/Applications",
		"/Library",
		"/usr",
		"/bin",
		"/sbin",
		"/etc",
		"/private/etc",
		"/dev",
	}
	forbiddenTrees := []string{
		"/System",
		"/Applications",
		"/usr",
		"/bin",
		"/sbin",
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		if realHome, rErr := evalRealPath(home); rErr == nil {
			forbiddenExact = append(forbiddenExact, realHome)
			libDir := filepath.Join(realHome, "Library")
			forbiddenExact = append(forbiddenExact, libDir)
			// 拒绝 ~/Library 及其子目录，但放行 ~/Library/Mobile Documents（iCloud Drive 文档允许挂载并提示）
			if isCleanedPathWithin(libDir, clean) && !IsPathUnderICloudDrive(clean) {
				return fmt.Errorf("不支持挂载系统资源库目录: %s", realRoot)
			}
		}
	}
	for _, f := range forbiddenExact {
		if rf, err := evalRealPath(f); err == nil {
			if clean == rf {
				return fmt.Errorf("不支持直接挂载系统目录或家目录根: %s", realRoot)
			}
			if sameOrAncestorByStat(rf, clean) && sameOrAncestorByStat(clean, rf) {
				return fmt.Errorf("不支持直接挂载系统目录或家目录根: %s", realRoot)
			}
		} else if clean == filepath.Clean(f) {
			return fmt.Errorf("不支持直接挂载系统目录或家目录根: %s", realRoot)
		}
	}
	for _, tree := range forbiddenTrees {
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

// macOSBundleExts 是挂载扫描时应整体跳过的 macOS 包目录扩展名（仅对目录生效）。
var macOSBundleExts = map[string]bool{
	".app":           true,
	".photoslibrary": true,
	".fcpbundle":     true,
	".musiclibrary":  true,
	".tvlibrary":     true,
	".bundle":        true,
	".framework":     true,
	".xcodeproj":     true,
	".xcworkspace":   true,
	".kext":          true,
	".plugin":        true,
	".prefpane":      true,
	".appex":         true,
	".localized":     true,
}

// builtinExcludedDirNames 是挂载扫描内置跳过的依赖与构建产物目录名（仅对目录生效）。
var builtinExcludedDirNames = map[string]bool{
	"node_modules": true,
	"dist":         true,
	"build":        true,
	"target":       true,
	"__pycache__":  true,
}

// ShouldExcludeMountEntry 判断挂载扫描/对账时是否应跳过某目录项。
// 内置规则不可关闭：所有隐藏项（. 开头，含 .git/.assetry/.DS_Store/.Trash/.assetry-* 探针）、
// node_modules 等依赖/构建产物目录、macOS 包目录与 *.log 日志文件；同时支持用户追加的 glob 规则。
func ShouldExcludeMountEntry(name string, isDir bool, extraGlobs []string) bool {
	if name == "" {
		return true
	}
	if strings.HasPrefix(name, ".") {
		return true
	}
	if isDir {
		if builtinExcludedDirNames[name] {
			return true
		}
		ext := strings.ToLower(filepath.Ext(name))
		if macOSBundleExts[ext] {
			return true
		}
	} else if strings.HasSuffix(strings.ToLower(name), ".log") {
		return true
	}
	for _, pattern := range extraGlobs {
		p := strings.TrimSpace(pattern)
		if p == "" {
			continue
		}
		if matched, err := filepath.Match(p, name); err == nil && matched {
			return true
		}
	}
	return false
}
