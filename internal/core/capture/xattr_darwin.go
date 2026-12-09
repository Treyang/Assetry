//go:build darwin

package capture

import (
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

// 系统截图标记扩展属性名：系统对真截屏文件写入该键，手动拖入的普通图片没有。
// 它只用于自动附带「截图」标签，绝不作为入库硬门槛。
const screenCaptureXattrName = "com.apple.metadata:kMDItemIsScreenCapture"

var (
	xattrOnce    sync.Once
	xattrGetCall func(path string, name string, value unsafe.Pointer, size uint, opts uint32, flags int) int
	xattrLoadOK  bool
)

// IsScreenCaptureXattr 经纯 Go 调用 libSystem 的 getxattr 判定系统截图标记（无 CGO）。
func IsScreenCaptureXattr(path string) (result bool) {
	defer func() {
		if recover() != nil {
			result = false
		}
	}()
	xattrOnce.Do(func() {
		lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW)
		if err != nil {
			return
		}
		addr, derr := purego.Dlsym(lib, "getxattr")
		if derr != nil || addr == 0 {
			return
		}
		purego.RegisterFunc(&xattrGetCall, addr)
		xattrLoadOK = true
	})
	if !xattrLoadOK || xattrGetCall == nil || path == "" {
		return false
	}
	n1 := xattrGetCall(path, screenCaptureXattrName, nil, 0, 0, 0)
	if n1 <= 0 {
		return false
	}
	buf := make([]byte, n1)
	n2 := xattrGetCall(path, screenCaptureXattrName, unsafe.Pointer(&buf[0]), uint(n1), 0, 0)
	if n2 <= 0 {
		return false
	}
	data := buf[:n2]
	for _, b := range data {
		if b != 0 {
			return true // 二进制 plist / 非空值即视为系统截图标记
		}
	}
	return false
}
