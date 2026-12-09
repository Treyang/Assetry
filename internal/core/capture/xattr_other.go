//go:build !darwin

package capture

// 非 macOS 平台无系统截图扩展属性，恒返回 false（标签仅为增强信号，入库不受影响）。
func IsScreenCaptureXattr(path string) bool {
	return false
}
