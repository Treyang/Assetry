package appconfig

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// libraryPointerVersion 是上次资产库指针文件的落盘结构版本。
const libraryPointerVersion = 1

// libraryPointerFile 是 last-library.json 的落盘结构：只记库根路径与保存时间，绝不存库数据。
type libraryPointerFile struct {
	Version  int    `json:"version"`
	RootPath string `json:"root_path"`
	SavedAt  int64  `json:"saved_at"`
}

// DefaultLibraryPointerPath 返回 os.UserConfigDir()/assetry/last-library.json。
// 与 bridge-pairing.json 同口径：只落在用户配置目录，绝不写进资产库目录。
func DefaultLibraryPointerPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("读取用户配置目录失败: %w", err)
	}
	return filepath.Join(dir, "assetry", "last-library.json"), nil
}

// LoadLibraryPointer 读取上次资产库路径。
// 文件不存在时返回 ("", false, nil)；内容损坏时返回错误但绝不删除原文件，交由调用方提示用户重新选择。
func LoadLibraryPointer(path string) (root string, ok bool, err error) {
	if strings.TrimSpace(path) == "" {
		return "", false, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("读取上次资产库指针失败: %w", err)
	}
	var file libraryPointerFile
	if err := json.Unmarshal(data, &file); err != nil {
		return "", false, fmt.Errorf("上次资产库指针文件内容损坏: %w", err)
	}
	if file.Version != libraryPointerVersion {
		return "", false, fmt.Errorf("上次资产库指针版本不受支持（%d）", file.Version)
	}
	root = strings.TrimSpace(file.RootPath)
	if root == "" {
		return "", false, fmt.Errorf("上次资产库指针缺少库路径")
	}
	return root, true, nil
}

// SaveLibraryPointer 原子写入上次资产库路径：目录 0700、文件 0600、同目录 temp + fsync + chmod + rename。
// 写入失败时原指针文件保持不变（临时文件会被清理）。
func SaveLibraryPointer(path, root string, now time.Time) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("上次资产库指针文件路径为空")
	}
	trimmedRoot := strings.TrimSpace(root)
	if trimmedRoot == "" {
		return fmt.Errorf("待保存的资产库路径为空")
	}
	absRoot, err := filepath.Abs(trimmedRoot)
	if err != nil {
		return fmt.Errorf("解析资产库绝对路径失败: %w", err)
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建资产库指针目录失败: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("设置资产库指针目录权限失败: %w", err)
	}

	data, err := json.Marshal(libraryPointerFile{
		Version:  libraryPointerVersion,
		RootPath: absRoot,
		SavedAt:  now.UnixMilli(),
	})
	if err != nil {
		return fmt.Errorf("序列化资产库指针失败: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".last-library-*.tmp")
	if err != nil {
		return fmt.Errorf("创建资产库指针临时文件失败: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func(cause error) error {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return cause
	}
	if err := tmp.Chmod(0o600); err != nil {
		return cleanup(fmt.Errorf("设置资产库指针文件权限失败: %w", err))
	}
	if _, err := tmp.Write(data); err != nil {
		return cleanup(fmt.Errorf("写入资产库指针失败: %w", err))
	}
	if err := tmp.Sync(); err != nil {
		return cleanup(fmt.Errorf("fsync 资产库指针失败: %w", err))
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("关闭资产库指针临时文件失败: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("提交资产库指针失败: %w", err)
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
