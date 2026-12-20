//go:build unix

package libfs

import (
	"fmt"
	"os"
	"syscall"
)

func StatDirIdentity(path string) (int64, int64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, 0, fmt.Errorf("读取目录标识失败: %w", err)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st != nil {
		return int64(st.Dev), int64(st.Ino), nil
	}
	return 0, 0, nil
}
