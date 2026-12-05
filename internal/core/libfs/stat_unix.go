//go:build unix

package libfs

import (
	"fmt"
	"os"
	"syscall"
)

// StatDirIdentity 读取目录所在卷设备号与 inode，用于外接盘或目录改名后的重定位校验。
func StatDirIdentity(path string) (dev int64, inode int64, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, 0, fmt.Errorf("读取目录标识失败: %w", err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return 0, 0, nil
	}
	return int64(st.Dev), int64(st.Ino), nil
}
