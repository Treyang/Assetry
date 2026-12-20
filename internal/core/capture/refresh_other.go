//go:build !darwin

package capture

import "fmt"

func refreshSystemCapturePlatform() error {
	return fmt.Errorf("当前平台不支持刷新系统截屏偏好（仅 macOS）")
}
