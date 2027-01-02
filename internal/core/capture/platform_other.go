//go:build !darwin

package capture

import (
	"fmt"
)

func IsScreenCaptureXattr(string) bool                   { return false }
func ScreenCaptureGlobalRect(string) (CaptureRect, bool) { return CaptureRect{}, false }
func IsSecureEventInputEnabled() bool                    { return false }
func PasteboardTypes() []string                          { return nil }
func refreshSystemCapturePlatform() error {
	return fmt.Errorf("当前平台不支持刷新系统截屏偏好（仅 macOS）")
}
