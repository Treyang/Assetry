//go:build darwin

package libfs

import (
	"fmt"
	"sync"

	"github.com/ebitengine/purego"
)

var (
	clonefileOnce sync.Once
	clonefileCall func(src string, dst string, flags int) int
	clonefileErr  error
)

// TryCloneFile 调用 libSystem 的 clonefile(2) 生成 APFS 克隆文件。
// 跨卷、非 APFS 或目标已存在时返回错误，由调用方回退普通复制；CGO 关闭时经 purego 调用原生符号。
func TryCloneFile(src, dst string) error {
	clonefileOnce.Do(func() {
		lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW)
		if err != nil {
			clonefileErr = fmt.Errorf("加载 libSystem 失败: %w", err)
			return
		}
		purego.RegisterLibFunc(&clonefileCall, lib, "clonefile")
	})
	if clonefileErr != nil {
		return clonefileErr
	}
	if clonefileCall == nil {
		return fmt.Errorf("未找到 clonefile 符号")
	}
	if rc := clonefileCall(src, dst, 0); rc != 0 {
		return fmt.Errorf("clonefile 返回 %d", rc)
	}
	return nil
}
