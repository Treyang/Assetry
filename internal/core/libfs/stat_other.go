//go:build !unix

package libfs

import "os"

// StatDirIdentity 在非 Unix 平台的降级实现：只校验目录可达并返回零标识。
func StatDirIdentity(path string) (dev int64, inode int64, err error) {
	if _, err := os.Stat(path); err != nil {
		return 0, 0, err
	}
	return 0, 0, nil
}
