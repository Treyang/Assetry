//go:build darwin

package capture

import (
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

const screenCaptureXattrName = "com.apple.metadata:kMDItemIsScreenCapture"

var (
	xattrOnce    sync.Once
	xattrGetCall func(string, string, unsafe.Pointer, uint, uint32, int) int
)

func readXattr(path, name string, maxLen int) (data []byte) {
	defer func() {
		if recover() != nil {
			data = nil
		}
	}()
	xattrOnce.Do(func() {
		if lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW); err == nil {
			if addr, err := purego.Dlsym(lib, "getxattr"); err == nil && addr != 0 {
				purego.RegisterFunc(&xattrGetCall, addr)
			}
		}
	})
	if xattrGetCall == nil || path == "" {
		return nil
	}
	n1 := xattrGetCall(path, name, nil, 0, 0, 0)
	if n1 <= 0 || (maxLen > 0 && n1 > maxLen) {
		return nil
	}
	buf := make([]byte, n1)
	if n2 := xattrGetCall(path, name, unsafe.Pointer(&buf[0]), uint(n1), 0, 0); n2 > 0 {
		return buf[:n2]
	}
	return nil
}

func IsScreenCaptureXattr(path string) bool {
	for _, b := range readXattr(path, screenCaptureXattrName, 0) {
		if b != 0 {
			return true
		}
	}
	return false
}
