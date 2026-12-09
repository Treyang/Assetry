//go:build !darwin

package capture

// 非 macOS 平台无 Carbon 安全输入与 NSPasteboard，恒按未开启/无类型处理。
func IsSecureEventInputEnabled() bool { return false }

func PasteboardTypes() []string { return nil }
