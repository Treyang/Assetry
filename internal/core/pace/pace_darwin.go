//go:build darwin

package pace

import (
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// macOS 系统采样（零 CGO，经 purego 调用 libSystem / AppKit / IOKit）：
//   - 内核内存压力：sysctlbyname("kern.memorystatus_vm_pressure_level")；
//   - 热状态与低电量模式：NSProcessInfo.thermalState / lowPowerModeEnabled；
//   - 电池供电：IOKit 电源源字典的 "Power Source State" == "Battery Power"。
//
// 任一环节符号缺失或桥接异常都安静降级为安全默认值（nominal / normal / 非电池），
// 绝不 panic、绝不阻断主流程。

var (
	libSystemOnce sync.Once
	libSystem     uintptr
	sysctlByName  func(name unsafe.Pointer, old unsafe.Pointer, oldLen *uintptr, newp unsafe.Pointer, newLen uintptr) int32
)

// loadLibSystem 懒加载 libSystem 并安全注册 sysctlbyname（符号缺失时保持 nil）。
func loadLibSystem() {
	libSystemOnce.Do(func() {
		lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW)
		if err != nil || lib == 0 {
			return
		}
		libSystem = lib
		addr, derr := purego.Dlsym(lib, "sysctlbyname")
		if derr != nil || addr == 0 {
			return
		}
		purego.RegisterFunc(&sysctlByName, addr)
	})
}

// SampleSystem 读取一次 macOS 三维负载快照（聚焦/隐藏默认为聚焦可见，由 Monitor 覆盖）。
func SampleSystem() (s Sample) {
	s = Sample{
		Thermal:        sampleThermalState(),
		MemoryPressure: sampleMemoryPressure(),
		OnBattery:      sampleOnBattery(),
		LowPowerMode:   sampleLowPowerMode(),
		Focused:        true,
	}
	return s
}

func sampleMemoryPressure() (result MemoryPressure) {
	result = MemoryNormal
	defer func() { _ = recover() }()
	loadLibSystem()
	if sysctlByName == nil {
		return result
	}
	name := append([]byte("kern.memorystatus_vm_pressure_level"), 0)
	var value int32
	size := uintptr(unsafe.Sizeof(value))
	rc := sysctlByName(
		unsafe.Pointer(&name[0]),
		unsafe.Pointer(&value), &size,
		nil, 0,
	)
	if rc != 0 {
		return result
	}
	// 内核约定：1=normal、2=warning、4=critical（值域按 >= 分档，兼容中间值）。
	switch {
	case value >= 3:
		return MemoryCritical
	case value == 2:
		return MemoryWarning
	default:
		return MemoryNormal
	}
}

var selProcessInfo = objc.RegisterName("processInfo")

func processInfo() objc.ID {
	cls := objc.GetClass("NSProcessInfo")
	if cls == 0 {
		return 0
	}
	return objc.Send[objc.ID](objc.ID(cls), selProcessInfo)
}

// respondsTo 检查对象是否响应选择器：Objective-C 未识别选择器会抛出不可恢复的
// NSException 直接终止进程（Go recover 接不住），故任何可选消息发送前必须先过此关。
func respondsTo(id objc.ID, sel objc.SEL) (ok bool) {
	defer func() { _ = recover() }()
	return objc.Send[bool](id, objc.RegisterName("respondsToSelector:"), sel)
}

func sampleThermalState() (result ThermalState) {
	result = ThermalUnknown
	defer func() { _ = recover() }()
	pi := processInfo()
	if pi == 0 {
		return result
	}
	sel := objc.RegisterName("thermalState")
	if !respondsTo(pi, sel) {
		return result
	}
	// NSProcessInfoThermalState：0=nominal、1=fair、2=serious、3=critical。
	switch objc.Send[int](pi, sel) {
	case 0:
		return ThermalNominal
	case 1:
		return ThermalFair
	case 2:
		return ThermalSerious
	case 3:
		return ThermalCritical
	default:
		return ThermalUnknown
	}
}

func sampleLowPowerMode() (result bool) {
	defer func() { _ = recover() }()
	pi := processInfo()
	if pi == 0 {
		return false
	}
	sel := objc.RegisterName("lowPowerModeEnabled")
	if !respondsTo(pi, sel) {
		return false
	}
	return objc.Send[bool](pi, sel)
}

// ---- IOKit 电池供电探测 ----

var (
	iokitOnce   sync.Once
	iokitLoaded bool

	fnCopyPowerSourcesInfo      func() uintptr
	fnCopyPowerSourcesList      func(info uintptr) uintptr
	fnGetPowerSourceDesc        func(info uintptr, ps uintptr) uintptr
	fnCFArrayGetCount           func(arr uintptr) int64
	fnCFArrayGetValueAtIndex    func(arr uintptr, idx int64) uintptr
	fnCFDictionaryGetValue      func(dict uintptr, key uintptr) uintptr
	fnCFStringCreateWithCString func(alloc uintptr, cstr unsafe.Pointer, encoding uint32) uintptr
	fnCFStringGetCString        func(str uintptr, buf unsafe.Pointer, size int64, encoding uint32) bool
	fnCFRelease                 func(ref uintptr)
)

const kCFStringEncodingUTF8 = 0x08000100

func loadIOKit() {
	iokitOnce.Do(func() {
		ioKit, err := purego.Dlopen("/System/Library/Frameworks/IOKit.framework/IOKit", purego.RTLD_NOW)
		if err != nil || ioKit == 0 {
			return
		}
		cf, cfErr := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW)
		if cfErr != nil || cf == 0 {
			return
		}
		reg := func(lib uintptr, name string, fn any) bool {
			addr, derr := purego.Dlsym(lib, name)
			if derr != nil || addr == 0 {
				return false
			}
			purego.RegisterFunc(fn, addr)
			return true
		}
		ok := reg(ioKit, "IOPSCopyPowerSourcesInfo", &fnCopyPowerSourcesInfo)
		ok = reg(ioKit, "IOPSCopyPowerSourcesList", &fnCopyPowerSourcesList) && ok
		ok = reg(ioKit, "IOPSGetPowerSourceDescription", &fnGetPowerSourceDesc) && ok
		reg(cf, "CFArrayGetCount", &fnCFArrayGetCount)
		reg(cf, "CFArrayGetValueAtIndex", &fnCFArrayGetValueAtIndex)
		reg(cf, "CFDictionaryGetValue", &fnCFDictionaryGetValue)
		reg(cf, "CFStringCreateWithCString", &fnCFStringCreateWithCString)
		reg(cf, "CFStringGetCString", &fnCFStringGetCString)
		reg(cf, "CFRelease", &fnCFRelease)
		iokitLoaded = ok && fnCFArrayGetCount != nil && fnCFArrayGetValueAtIndex != nil &&
			fnCFDictionaryGetValue != nil && fnCFStringCreateWithCString != nil && fnCFStringGetCString != nil
	})
}

func cfString(s string) uintptr {
	b := append([]byte(s), 0)
	return fnCFStringCreateWithCString(0, unsafe.Pointer(&b[0]), kCFStringEncodingUTF8)
}

func cfStringValue(ref uintptr) string {
	if ref == 0 || fnCFStringGetCString == nil {
		return ""
	}
	var buf [128]byte
	if !fnCFStringGetCString(ref, unsafe.Pointer(&buf[0]), int64(len(buf)), kCFStringEncodingUTF8) {
		return ""
	}
	end := 0
	for end < len(buf) && buf[end] != 0 {
		end++
	}
	return string(buf[:end])
}

func sampleOnBattery() (result bool) {
	defer func() { _ = recover() }()
	loadIOKit()
	if !iokitLoaded {
		return false
	}
	info := fnCopyPowerSourcesInfo()
	if info == 0 {
		return false
	}
	defer func() {
		if fnCFRelease != nil {
			fnCFRelease(info)
		}
	}()
	list := fnCopyPowerSourcesList(info)
	if list == 0 {
		return false
	}
	defer func() {
		if fnCFRelease != nil {
			fnCFRelease(list)
		}
	}()
	key := cfString("Power Source State")
	if key == 0 {
		return false
	}
	if fnCFRelease != nil {
		defer fnCFRelease(key)
	}
	for i := int64(0); i < fnCFArrayGetCount(list); i++ {
		ps := fnCFArrayGetValueAtIndex(list, i)
		if ps == 0 {
			continue
		}
		desc := fnGetPowerSourceDesc(info, ps)
		if desc == 0 {
			continue
		}
		stateRef := fnCFDictionaryGetValue(desc, key)
		if cfStringValue(stateRef) == "Battery Power" {
			return true
		}
	}
	return false
}
