package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// AppName 与 AppVersion 供界面与健康自检统一展示。
const (
	AppName    = "astudio"
	AppVersion = "0.1.0-alpha"
)

// RecommendedSubfolderName 是用户误选非空目录时默认推荐新建的隔离库子目录名。
const RecommendedSubfolderName = "astudio-library"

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

// DatabasePath 返回库根目录下的本地 SQLite 索引路径。
func (l LibraryLocation) DatabasePath() string {
	return filepath.Join(l.RootPath, "astudio.sqlite")
}

// FilesDirPath 返回库根目录下的托管资产文件目录路径。
func (l LibraryLocation) FilesDirPath() string {
	return filepath.Join(l.RootPath, "files")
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

// ValidateDirectory 校验用户指定目录是否可作为 astudio 自包含资产库根目录。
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
	var hasDB, hasFilesDir bool
	for _, entry := range entries {
		name := entry.Name()
		if name == ".DS_Store" {
			continue
		}
		effectiveCount++
		if name == "astudio.sqlite" {
			hasDB = true
		}
		if name == "files" && entry.IsDir() {
			hasFilesDir = true
		}
	}

	if hasDB || hasFilesDir {
		return DirectoryValidationResult{Kind: DirectoryExistingLibrary, Location: loc, RawPath: loc.RootPath, ItemCount: effectiveCount}
	}
	if effectiveCount == 0 {
		return DirectoryValidationResult{Kind: DirectoryEmpty, Location: loc, RawPath: loc.RootPath}
	}
	return DirectoryValidationResult{Kind: DirectoryNonEmptyNonLibrary, Location: loc, RawPath: loc.RootPath, ItemCount: effectiveCount}
}

// RecommendedSubfolderPath 返回非空父目录下建议创建的隔离库路径（`<父目录>/astudio-library`）。
func RecommendedSubfolderPath(parentPath string) string {
	parent := NewLibraryLocation(parentPath)
	return filepath.Join(parent.RootPath, RecommendedSubfolderName)
}

// PrepareLibraryStructure 在已获用户确认的库根目录下初始化标准目录结构。
func PrepareLibraryStructure(loc LibraryLocation) error {
	if err := os.MkdirAll(loc.RootPath, 0o755); err != nil {
		return fmt.Errorf("创建库根目录失败: %w", err)
	}
	if err := os.MkdirAll(loc.FilesDirPath(), 0o755); err != nil {
		return fmt.Errorf("创建 files 目录失败: %w", err)
	}
	return nil
}

func isDirectoryWritable(dir string) bool {
	tmp, err := os.CreateTemp(dir, ".astudio-write-probe-*")
	if err != nil {
		return false
	}
	probePath := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(probePath)
	return true
}
