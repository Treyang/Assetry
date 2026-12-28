//go:build darwin

package capture

import (
	"context"
	"fmt"
	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"os/exec"
	"sync"
	"time"
	"unsafe"
)

const screenCaptureXattrName = "com.apple.metadata:kMDItemIsScreenCapture"

var (
	xattrOnce    sync.Once
	xattrGetCall func(string, string, unsafe.Pointer, uint, uint32, int) int
)

func readXattr(path, name string, maxLen int) (data []byte) {
	defer func() {
		if recover() != nil {
			data = nil
		}
	}()
	xattrOnce.Do(func() {
		if lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW); err == nil {
			if addr, err := purego.Dlsym(lib, "getxattr"); err == nil && addr != 0 {
				purego.RegisterFunc(&xattrGetCall, addr)
			}
		}
	})
	if xattrGetCall == nil || path == "" {
		return nil
	}
	n1 := xattrGetCall(path, name, nil, 0, 0, 0)
	if n1 <= 0 || (maxLen > 0 && n1 > maxLen) {
		return nil
	}
	buf := make([]byte, n1)
	if n2 := xattrGetCall(path, name, unsafe.Pointer(&buf[0]), uint(n1), 0, 0); n2 > 0 {
		return buf[:n2]
	}
	return nil
}
func IsScreenCaptureXattr(path string) bool {
	for _, b := range readXattr(path, screenCaptureXattrName, 0) {
		if b != 0 {
			return true
		}
	}
	return false
}

const screenCaptureGlobalRectXattrName = "com.apple.metadata:kMDItemScreenCaptureGlobalRect"

func ScreenCaptureGlobalRect(path string) (CaptureRect, bool) {
	return ParseScreenCaptureGlobalRect(readXattr(path, screenCaptureGlobalRectXattrName, 64*1024))
}

var (
	secureInputOnce      sync.Once
	secureInputFn        func() bool
	selGeneralPasteboard = objc.RegisterName("generalPasteboard")
	selPasteboardTypes   = objc.RegisterName("types")
	selCount             = objc.RegisterName("count")
	selObjectAtIndex     = objc.RegisterName("objectAtIndex:")
	selUTF8String        = objc.RegisterName("UTF8String")
)

func IsSecureEventInputEnabled() (result bool) {
	defer func() {
		if recover() != nil {
			result = false
		}
	}()
	secureInputOnce.Do(func() {
		if lib, err := purego.Dlopen("/System/Library/Frameworks/Carbon.framework/Carbon", purego.RTLD_NOW); err == nil {
			if addr, err := purego.Dlsym(lib, "IsSecureEventInputEnabled"); err == nil && addr != 0 {
				purego.RegisterFunc(&secureInputFn, addr)
			}
		}
	})
	return secureInputFn != nil && secureInputFn()
}
func PasteboardTypes() (result []string) {
	defer func() {
		if recover() != nil {
			result = nil
		}
	}()
	cls := objc.GetClass("NSPasteboard")
	if cls == 0 {
		return nil
	}
	pb := objc.Send[objc.ID](objc.ID(cls), selGeneralPasteboard)
	if pb == 0 {
		return nil
	}
	arr := objc.Send[objc.ID](pb, selPasteboardTypes)
	if arr == 0 {
		return nil
	}
	count := min(objc.Send[uint64](arr, selCount), uint64(512))
	out := make([]string, 0, count)
	for i := uint64(0); i < count; i++ {
		if obj := objc.Send[objc.ID](arr, selObjectAtIndex, i); obj != 0 {
			if ptr := objc.Send[unsafe.Pointer](obj, selUTF8String); ptr != nil {
				raw, end := unsafe.Slice((*byte)(ptr), 256), 0
				for end < len(raw) && raw[end] != 0 {
					end++
				}
				out = append(out, string(raw[:end]))
			}
		}
	}
	return out
}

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
