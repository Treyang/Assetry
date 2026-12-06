//go:build !unix

package mcp

func withFileLock(_ string, fn func() error) error {
	return fn()
}

func AcquireHubWriterLock(_ string) (func(), error) {
	return func() {}, nil
}
