//go:build !darwin

package core

import "fmt"

// tryCloneFile 在非 macOS 平台不可用，直接返回错误由调用方回退普通复制。
func tryCloneFile(src, dst string) error {
	return fmt.Errorf("当前平台不支持 clonefile")
}
