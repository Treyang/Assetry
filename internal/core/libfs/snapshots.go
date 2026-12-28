package libfs

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	// MaxAssetSnapshotBytes 限制单份资产版本快照大小，避免大二进制文件意外塞满主库。
	MaxAssetSnapshotBytes = 64 << 20
	// MaxAssetTextSnapshotBytes 限制直接提交的文本/笔记切片大小。
	MaxAssetTextSnapshotBytes = 1 << 20
)

// IsValidSnapshotSHA 严格校验 64 位小写十六进制 SHA-256，防止路径穿越。
func IsValidSnapshotSHA(sha string) bool {
	if len(sha) != 64 {
		return false
	}
	for i := 0; i < len(sha); i++ {
		c := sha[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// SnapshotFilePath 返回指定内容寻址快照在主库中的绝对路径（仅校验格式，不探测磁盘）。
func SnapshotFilePath(loc LibraryLocation, sha string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(sha))
	if !IsValidSnapshotSHA(s) || strings.TrimSpace(loc.RootPath) == "" {
		return "", false
	}
	return filepath.Join(loc.SnapshotsDirPath(), s[:2], s), true
}

// WriteSnapshotBytes 将字节内容按 SHA-256 内容寻址写入 .assetry/snapshots/（已存在则去重跳过）。
func WriteSnapshotBytes(loc LibraryLocation, data []byte) (string, int64, error) {
	if int64(len(data)) > MaxAssetSnapshotBytes {
		return "", 0, fmt.Errorf("快照内容超过上限（%d MiB）", MaxAssetSnapshotBytes>>20)
	}
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	target, ok := SnapshotFilePath(loc, sha)
	if !ok {
		return "", 0, fmt.Errorf("无法定位快照存储路径")
	}
	if err := ensureSnapshotParent(loc, target); err != nil {
		return "", 0, err
	}
	if info, err := os.Lstat(target); err == nil && info.Mode().IsRegular() {
		return sha, info.Size(), nil
	}
	tmpPath := filepath.Join(loc.TmpDirPath(), fmt.Sprintf("snap-%s-%d", sha[:12], os.Getpid()))
	if err := os.MkdirAll(loc.TmpDirPath(), 0o755); err != nil {
		return "", 0, fmt.Errorf("创建快照临时目录失败: %w", err)
	}
	if err := WriteBytesToTemp(data, tmpPath); err != nil {
		return "", 0, err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(tmpPath)
		if info, statErr := os.Lstat(target); statErr == nil && info.Mode().IsRegular() {
			return sha, info.Size(), nil
		}
		return "", 0, fmt.Errorf("提交快照文件失败: %w", err)
	}
	return sha, int64(len(data)), nil
}

// WriteSnapshotFromFile 流式将本地文件写入内容寻址快照存储，超限立即拒绝。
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
	if err := os.MkdirAll(loc.TmpDirPath(), 0o755); err != nil {
		return "", 0, fmt.Errorf("创建快照临时目录失败: %w", err)
	}
	tmpFile, err := os.CreateTemp(loc.TmpDirPath(), "snap-file-*")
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
	written, copyErr := io.Copy(io.MultiWriter(tmpFile, h), io.LimitReader(f, MaxAssetSnapshotBytes+1))
	syncErr := tmpFile.Sync()
	closeErr := tmpFile.Close()
	if copyErr != nil {
		return "", 0, fmt.Errorf("写入快照临时文件失败: %w", copyErr)
	}
	if written > MaxAssetSnapshotBytes {
		return "", 0, fmt.Errorf("文件超过单份快照上限 %d MiB", MaxAssetSnapshotBytes>>20)
	}
	if syncErr != nil {
		return "", 0, fmt.Errorf("刷新快照临时文件失败: %w", syncErr)
	}
	if closeErr != nil {
		return "", 0, fmt.Errorf("关闭快照临时文件失败: %w", closeErr)
	}
	sha := hex.EncodeToString(h.Sum(nil))
	target, ok := SnapshotFilePath(loc, sha)
	if !ok {
		return "", 0, fmt.Errorf("无法定位快照存储路径")
	}
	if err := ensureSnapshotParent(loc, target); err != nil {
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

// ReadSnapshotBytes 安全读取指定 SHA-256 的不可变快照字节（拒绝符号链接与库外路径）。
func ReadSnapshotBytes(loc LibraryLocation, sha string) ([]byte, error) {
	target, ok := SnapshotFilePath(loc, sha)
	if !ok {
		return nil, errors.New("快照标识非法")
	}
	if err := ensureRealDirWithinLibrary(loc, filepath.Dir(target), "snapshots", "读取快照"); err != nil {
		return nil, err
	}
	info, err := os.Lstat(target)
	if err != nil {
		return nil, fmt.Errorf("快照不存在或不可读取: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, errors.New("快照对象不是普通文件")
	}
	return os.ReadFile(target)
}

func ensureSnapshotParent(loc LibraryLocation, target string) error {
	if err := ensureRealDirWithinLibrary(loc, loc.SnapshotsDirPath(), "snapshots", "写入快照"); err != nil {
		return err
	}
	if err := os.MkdirAll(loc.SnapshotsDirPath(), 0o755); err != nil {
		return fmt.Errorf("创建 snapshots 目录失败: %w", err)
	}
	subDir := filepath.Dir(target)
	if err := ensureRealDirWithinLibrary(loc, subDir, "snapshots", "写入快照"); err != nil {
		return err
	}
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		return fmt.Errorf("创建快照分片目录失败: %w", err)
	}
	return ensureRealDirWithinLibrary(loc, subDir, "snapshots", "写入快照")
}
