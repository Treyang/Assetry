//go:build !darwin

package libfs

import "fmt"

func TryCloneFile(string, string) error { return fmt.Errorf("当前平台不支持 clonefile") }
