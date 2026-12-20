//go:build darwin

package capture

import (
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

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
