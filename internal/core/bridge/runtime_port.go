package bridge

import (
	"encoding/json"
	"fmt"
	"os"
	"time"
)

type runtimePortFile struct {
	Port      int    `json:"port"`
	PID       int    `json:"pid"`
	StartedAt string `json:"started_at"`
}

func DefaultRuntimePortPath() (string, error) {
	return defaultBridgeConfigPath("bridge-runtime.json")
}

func writeRuntimePort(path string, port int, now time.Time) error {
	if path == "" {
		return nil
	}
	return writeConfigJSONAtomic(path, ".bridge-runtime-*.tmp", "运行时端口文件", runtimePortFile{
		Port: port, PID: os.Getpid(), StartedAt: now.Format(time.RFC3339),
	})
}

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
	if json.Unmarshal(data, &file) != nil || file.PID != os.Getpid() {
		return nil
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("删除运行时端口文件失败: %w", err)
	}
	return nil
}
