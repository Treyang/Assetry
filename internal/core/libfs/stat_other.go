//go:build !unix

package libfs

import "os"

func StatDirIdentity(path string) (int64, int64, error) {
	_, err := os.Stat(path)
	return 0, 0, err
}
