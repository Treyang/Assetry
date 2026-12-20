//go:build darwin

package capture

const screenCaptureGlobalRectXattrName = "com.apple.metadata:kMDItemScreenCaptureGlobalRect"

func ScreenCaptureGlobalRect(path string) (CaptureRect, bool) {
	return ParseScreenCaptureGlobalRect(readXattr(path, screenCaptureGlobalRectXattrName, 64*1024))
}
