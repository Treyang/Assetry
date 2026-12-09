//go:build !darwin

package capture

import "fmt"

// 非 macOS 平台无系统截屏偏好刷新通道，生产后端在这些平台读写会先行失败，
// 这里如实返回不支持错误，绝不假装刷新成功。
func refreshSystemCapturePlatform() error {
	return fmt.Errorf("当前平台不支持刷新系统截屏偏好（仅 macOS）")
}
