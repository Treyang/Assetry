//go:build !darwin

package capture

func IsScreenCaptureXattr(string) bool { return false }
