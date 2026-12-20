//go:build !darwin

package capture

func IsSecureEventInputEnabled() bool { return false }
func PasteboardTypes() []string       { return nil }
