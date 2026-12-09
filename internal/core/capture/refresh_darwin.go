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

// 平台刷新：先经纯 Go（purego 零 CGO）调用 CFPreferencesAppSynchronize 落盘同步，
// 再精准重启 SystemUIServer 让新截屏位置立即生效（017 决策备注第 3 条已批准此兜底）。
// killall 未匹配到进程时安静成功；同步符号缺失时返回诊断错误由调用方记日志。
var (
	cfSyncOnce         sync.Once
	cfPreferencesSync  func(appID uintptr)
	cfStringCreateWith func(alloc uintptr, cstr string, encoding uint32) uintptr
	cfReleaseFn        func(ref uintptr)
	cfSyncErr          error
)

const kCFStringEncodingUTF8 = 0x08000100

var cfSyncLoaded bool

func loadCFPreferencesSync() {
	cfSyncOnce.Do(func() {
		cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW)
		if err != nil {
			cfSyncErr = fmt.Errorf("加载 CoreFoundation 失败: %w", err)
			return
		}
		reg := func(name string, fn any) bool {
			addr, derr := purego.Dlsym(cf, name)
			if derr != nil || addr == 0 {
				return false
			}
			purego.RegisterFunc(fn, addr)
			return true
		}
		okSync := reg("CFPreferencesAppSynchronize", &cfPreferencesSync)
		reg("CFStringCreateWithCString", &cfStringCreateWith)
		reg("CFRelease", &cfReleaseFn)
		if !okSync {
			cfSyncErr = fmt.Errorf("未找到 CFPreferencesAppSynchronize 符号")
			return
		}
		cfSyncLoaded = true
	})
}

func refreshSystemCapturePlatform() (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("同步系统截屏偏好异常（已忽略继续刷新）: %v", r)
		}
	}()
	loadCFPreferencesSync()
	if cfSyncLoaded && cfPreferencesSync != nil && cfStringCreateWith != nil {
		ref := cfStringCreateWith(0, ScreencaptureDomain, kCFStringEncodingUTF8)
		if ref != 0 {
			cfPreferencesSync(ref)
			if cfReleaseFn != nil {
				cfReleaseFn(ref)
			}
		}
	}
	// 精准刷新截图守护行进程：killall 返回非零表示无匹配进程（系统版本差异），不视为失败。
	killCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(killCtx, "/usr/bin/killall", "SystemUIServer")
	_ = cmd.Run()
	if cfSyncErr != nil {
		// 已执行重启刷新兜底，仅同步失败时把诊断带回（不阻断接管主流程判定由调用方决定）。
		return fmt.Errorf("偏好同步失败但已刷新 SystemUIServer: %w", cfSyncErr)
	}
	return nil
}
