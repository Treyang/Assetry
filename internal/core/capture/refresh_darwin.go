//go:build darwin

package capture

import (
	"context"
	"fmt"
	"os/exec"
	"sync"
	"time"

	"github.com/ebitengine/purego"
)

const kCFStringEncodingUTF8 = 0x08000100

var (
	cfSyncOnce         sync.Once
	cfPreferencesSync  func(uintptr)
	cfStringCreateWith func(uintptr, string, uint32) uintptr
	cfReleaseFn        func(uintptr)
	cfSyncErr          error
)

func refreshSystemCapturePlatform() (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("同步系统截屏偏好异常（已忽略继续刷新）: %v", r)
		}
	}()
	cfSyncOnce.Do(func() {
		cf, e := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW)
		if e != nil {
			cfSyncErr = fmt.Errorf("加载 CoreFoundation 失败: %w", e)
			return
		}
		for _, s := range []struct {
			n  string
			fn any
		}{{"CFPreferencesAppSynchronize", &cfPreferencesSync}, {"CFStringCreateWithCString", &cfStringCreateWith}, {"CFRelease", &cfReleaseFn}} {
			if addr, e := purego.Dlsym(cf, s.n); e == nil && addr != 0 {
				purego.RegisterFunc(s.fn, addr)
			}
		}
		if cfPreferencesSync == nil {
			cfSyncErr = fmt.Errorf("未找到 CFPreferencesAppSynchronize 符号")
		}
	})
	if cfPreferencesSync != nil && cfStringCreateWith != nil {
		if ref := cfStringCreateWith(0, ScreencaptureDomain, kCFStringEncodingUTF8); ref != 0 {
			cfPreferencesSync(ref)
			if cfReleaseFn != nil {
				cfReleaseFn(ref)
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, "/usr/bin/killall", "SystemUIServer").Run()
	if cfSyncErr != nil {
		return fmt.Errorf("偏好同步失败但已刷新 SystemUIServer: %w", cfSyncErr)
	}
	return nil
}
