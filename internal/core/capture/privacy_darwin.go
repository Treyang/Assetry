//go:build darwin

package capture

import (
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// Carbon 安全输入探测与 AppKit 剪贴板类型读取（纯 Go 经 purego 调用，零 CGO）。
// 任一环节符号缺失或桥接异常时安静降级为「未开启 / 无类型」，绝不阻断正常粘贴收容。
var (
	secureInputOnce sync.Once
	secureInputFn   func() bool
	secureInputOK   bool
)

func loadSecureInputFn() {
	secureInputOnce.Do(func() {
		carbon, err := purego.Dlopen("/System/Library/Frameworks/Carbon.framework/Carbon", purego.RTLD_NOW)
		if err != nil {
			return
		}
		addr, derr := purego.Dlsym(carbon, "IsSecureEventInputEnabled")
		if derr != nil || addr == 0 {
			return
		}
		purego.RegisterFunc(&secureInputFn, addr)
		secureInputOK = true
	})
}

// IsSecureEventInputEnabled 调用 Carbon 的 IsSecureEventInputEnabled()。
func IsSecureEventInputEnabled() (result bool) {
	defer func() {
		if recover() != nil {
			result = false
		}
	}()
	loadSecureInputFn()
	if !secureInputOK || secureInputFn == nil {
		return false
	}
	return secureInputFn()
}

var (
	selGeneralPasteboard = objc.RegisterName("generalPasteboard")
	selPasteboardTypes   = objc.RegisterName("types")
	selCount             = objc.RegisterName("count")
	selObjectAtIndex     = objc.RegisterName("objectAtIndex:")
	selUTF8String        = objc.RegisterName("UTF8String")
)

// PasteboardTypes 读取通用剪贴板的数据类型标识列表；读取失败返回空列表。
func PasteboardTypes() (result []string) {
	result = nil
	defer func() {
		if recover() != nil {
			result = nil
		}
	}()
	cls := objc.GetClass("NSPasteboard")
	if cls == 0 {
		return nil
	}
	pasteboard := objc.Send[objc.ID](objc.ID(cls), selGeneralPasteboard)
	if pasteboard == 0 {
		return nil
	}
	typesArray := objc.Send[objc.ID](pasteboard, selPasteboardTypes)
	if typesArray == 0 {
		return nil
	}
	count := objc.Send[uint64](typesArray, selCount)
	if count == 0 {
		return []string{}
	}
	// 防御异常超大计数（剪贴板类型数量级远低于此）。
	if count > 512 {
		count = 512
	}
	out := make([]string, 0, count)
	for i := uint64(0); i < count; i++ {
		strObj := objc.Send[objc.ID](typesArray, selObjectAtIndex, i)
		if strObj == 0 {
			continue
		}
		ptr := objc.Send[unsafe.Pointer](strObj, selUTF8String)
		if ptr == nil {
			continue
		}
		raw := unsafe.Slice((*byte)(ptr), 256)
		end := 0
		for end < len(raw) && raw[end] != 0 {
			end++
		}
		out = append(out, string(raw[:end]))
	}
	return out
}
