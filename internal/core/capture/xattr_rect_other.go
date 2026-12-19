//go:build !darwin

package capture

// ScreenCaptureGlobalRect 非 macOS 平台无截屏屏幕坐标扩展属性，恒返回 false。
func ScreenCaptureGlobalRect(path string) (CaptureRect, bool) {
	return CaptureRect{}, false
}
