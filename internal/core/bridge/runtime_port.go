package bridge

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// runtimePortFile 是 bridge-runtime.json 的落盘结构，只用于让浏览器扩展等外部进程发现当前实际监听端口。
type runtimePortFile struct {
	Port      int    `json:"port"`
	PID       int    `json:"pid"`
	StartedAt string `json:"started_at"`
}

// DefaultRuntimePortPath 返回 os.UserConfigDir()/assetry/bridge-runtime.json（绝不写进资产库目录）。
func DefaultRuntimePortPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("读取用户配置目录失败: %w", err)
	}
	return filepath.Join(dir, "assetry", "bridge-runtime.json"), nil
}

// writeRuntimePort 原子写入当前监听端口、进程 PID 与启动时间（目录 0700、文件 0600，同目录临时文件 + rename）。
// 失败不应阻塞服务启动，调用方按需忽略返回的错误。
func writeRuntimePort(path string, port int, now time.Time) error {
	if path == "" {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建运行时端口文件目录失败: %w", err)
	}
	payload := runtimePortFile{
		Port:      port,
		PID:       os.Getpid(),
		StartedAt: now.Format(time.RFC3339),
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化运行时端口文件失败: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".bridge-runtime-*.tmp")
	if err != nil {
		return fmt.Errorf("创建运行时端口临时文件失败: %w", err)
	}
	tmpPath := tmp.Name()
	succeeded := false
	defer func() {
		if !succeeded {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("写入运行时端口临时文件失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("关闭运行时端口临时文件失败: %w", err)
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		return fmt.Errorf("设置运行时端口文件权限失败: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("替换运行时端口文件失败: %w", err)
	}
	succeeded = true
	return nil
}

// removeRuntimePortIfOwned 仅当文件内记录的 pid 与当前进程一致时才删除，避免误删其他仍在运行实例的记录。
// 文件不存在或内容已损坏时都视为无需处理，绝不强行删除。
func removeRuntimePortIfOwned(path string) error {
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("读取运行时端口文件失败: %w", err)
	}
	var file runtimePortFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil
	}
	if file.PID != os.Getpid() {
		return nil
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("删除运行时端口文件失败: %w", err)
	}
	return nil
}
