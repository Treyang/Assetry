//go:build unix

package mcp

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// withFileLock 使用进程级 flock 串行化跨进程对审批箱状态文件的读改写，杜绝 --mcp 与桌面 GUI 互相覆盖。
func withFileLock(lockPath string, fn func() error) error {
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return fmt.Errorf("创建锁文件目录失败: %w", err)
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("打开锁文件失败: %w", err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("获取文件锁失败: %w", err)
	}
	defer func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }()
	return fn()
}

// canonicalizeLockHubDir 尽量解析符号链接与绝对路径，确保 /var 与 /private/var 等路径别名命中同一把 Hub 写锁。
func canonicalizeLockHubDir(hubDir string) string {
	abs, err := filepath.Abs(hubDir)
	if err != nil {
		abs = filepath.Clean(hubDir)
	}
	if realPath, err := filepath.EvalSymlinks(abs); err == nil {
		return realPath
	}
	// 目录尚未创建时尝试解析其已存在的父目录
	parent := filepath.Dir(abs)
	if realParent, err := filepath.EvalSymlinks(parent); err == nil {
		return filepath.Join(realParent, filepath.Base(abs))
	}
	return abs
}

// AcquireHubWriterLock 对指定 Hub 数据目录获取非阻塞独占写者锁（用于防止 --mcp 无头模式与 GUI 双写同一库导致内存快照漂移）。
func AcquireHubWriterLock(hubDir string) (func(), error) {
	lockPath := filepath.Join(canonicalizeLockHubDir(hubDir), ".assetry", "hub-writer.lock")
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return nil, fmt.Errorf("创建 Hub 写锁目录失败: %w", err)
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("打开 Hub 写锁失败: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("检测到另一个 assetry 实例正在持有该数据目录的独占写锁，请优先通过桌面端 IPC 接入或关闭冲突实例: %w", err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}
