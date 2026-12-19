//go:build darwin

package capture

import "unsafe"

// macOS 系统截屏文件携带的截屏屏幕矩形扩展属性（顶左全局坐标 DIP）。
const screenCaptureGlobalRectXattrName = "com.apple.metadata:kMDItemScreenCaptureGlobalRect"

// ScreenCaptureGlobalRect 读取系统截屏文件的屏幕捕获区域，供 Tendedero 形态飞挂动画精准起飞。
func ScreenCaptureGlobalRect(path string) (rect CaptureRect, ok bool) {
	defer func() {
		if recover() != nil {
			rect, ok = CaptureRect{}, false
		}
	}()
	if path == "" {
		return CaptureRect{}, false
	}
	// 复用 xattr_darwin.go 中的懒加载 getxattr 符号。
	_ = IsScreenCaptureXattr(path)
	if !xattrLoadOK || xattrGetCall == nil {
		return CaptureRect{}, false
	}
	n1 := xattrGetCall(path, screenCaptureGlobalRectXattrName, nil, 0, 0, 0)
	if n1 <= 0 || n1 > 64*1024 {
		return CaptureRect{}, false
	}
	buf := make([]byte, n1)
	n2 := xattrGetCall(path, screenCaptureGlobalRectXattrName, unsafe.Pointer(&buf[0]), uint(n1), 0, 0)
	if n2 <= 0 {
		return CaptureRect{}, false
	}
	return ParseScreenCaptureGlobalRect(buf[:n2])
}
