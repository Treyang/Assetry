//go:build !darwin

package capture

func ScreenCaptureGlobalRect(string) (CaptureRect, bool) { return CaptureRect{}, false }
