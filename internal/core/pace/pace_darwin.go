//go:build darwin

package pace

import (
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

const kCFStringEncodingUTF8 = 0x08000100

var (
	libSystemOnce, iokitOnce    sync.Once
	sysctlByName                func(unsafe.Pointer, unsafe.Pointer, *uintptr, unsafe.Pointer, uintptr) int32
	selProcessInfo              = objc.RegisterName("processInfo")
	iokitLoaded                 bool
	fnCopyPowerSourcesInfo      func() uintptr
	fnCopyPowerSourcesList      func(uintptr) uintptr
	fnGetPowerSourceDesc        func(uintptr, uintptr) uintptr
	fnCFArrayGetCount           func(uintptr) int64
	fnCFArrayGetValueAtIndex    func(uintptr, int64) uintptr
	fnCFDictionaryGetValue      func(uintptr, uintptr) uintptr
	fnCFStringCreateWithCString func(uintptr, unsafe.Pointer, uint32) uintptr
	fnCFStringGetCString        func(uintptr, unsafe.Pointer, int64, uint32) bool
	fnCFRelease                 func(uintptr)
	thermalMap                  = [...]ThermalState{ThermalNominal, ThermalFair, ThermalSerious, ThermalCritical}
)

func SampleSystem() Sample {
	return Sample{Thermal: sampleThermalState(), MemoryPressure: sampleMemoryPressure(), OnBattery: sampleOnBattery(), LowPowerMode: sampleLowPowerMode(), Focused: true}
}
func sampleMemoryPressure() (res MemoryPressure) {
	res = MemoryNormal
	defer func() { _ = recover() }()
	libSystemOnce.Do(func() {
		if lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW); err == nil && lib != 0 {
			if addr, err := purego.Dlsym(lib, "sysctlbyname"); err == nil && addr != 0 {
				purego.RegisterFunc(&sysctlByName, addr)
			}
		}
	})
	if sysctlByName == nil {
		return res
	}
	name, v := append([]byte("kern.memorystatus_vm_pressure_level"), 0), int32(0)
	sz := uintptr(unsafe.Sizeof(v))
	if sysctlByName(unsafe.Pointer(&name[0]), unsafe.Pointer(&v), &sz, nil, 0) != 0 {
		return res
	}
	return pick(v >= 3, MemoryCritical, pick(v == 2, MemoryWarning, MemoryNormal))
}
func processInfoSel(name string) (objc.ID, objc.SEL) {
	cls := objc.GetClass("NSProcessInfo")
	if cls == 0 {
		return 0, 0
	}
	pi, sel := objc.Send[objc.ID](objc.ID(cls), selProcessInfo), objc.RegisterName(name)
	if pi == 0 || !objc.Send[bool](pi, objc.RegisterName("respondsToSelector:"), sel) {
		return 0, 0
	}
	return pi, sel
}
func sampleThermalState() (res ThermalState) {
	res = ThermalUnknown
	defer func() { _ = recover() }()
	if pi, sel := processInfoSel("thermalState"); pi != 0 {
		if idx := objc.Send[int](pi, sel); idx >= 0 && idx < len(thermalMap) {
			return thermalMap[idx]
		}
	}
	return res
}
func sampleLowPowerMode() (res bool) {
	defer func() { _ = recover() }()
	pi, sel := processInfoSel("lowPowerModeEnabled")
	return pi != 0 && objc.Send[bool](pi, sel)
}
func loadIOKit() {
	iokitOnce.Do(func() {
		ioKit, e1 := purego.Dlopen("/System/Library/Frameworks/IOKit.framework/IOKit", purego.RTLD_NOW)
		cf, e2 := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW)
		if e1 != nil || ioKit == 0 || e2 != nil || cf == 0 {
			return
		}
		ok := true
		for _, s := range []struct {
			lib uintptr
			n   string
			fn  any
			req bool
		}{
			{ioKit, "IOPSCopyPowerSourcesInfo", &fnCopyPowerSourcesInfo, true}, {ioKit, "IOPSCopyPowerSourcesList", &fnCopyPowerSourcesList, true},
			{ioKit, "IOPSGetPowerSourceDescription", &fnGetPowerSourceDesc, true}, {cf, "CFArrayGetCount", &fnCFArrayGetCount, true},
			{cf, "CFArrayGetValueAtIndex", &fnCFArrayGetValueAtIndex, true}, {cf, "CFDictionaryGetValue", &fnCFDictionaryGetValue, true},
			{cf, "CFStringCreateWithCString", &fnCFStringCreateWithCString, true}, {cf, "CFStringGetCString", &fnCFStringGetCString, true},
			{cf, "CFRelease", &fnCFRelease, false},
		} {
			if addr, err := purego.Dlsym(s.lib, s.n); err == nil && addr != 0 {
				purego.RegisterFunc(s.fn, addr)
			} else if s.req {
				ok = false
			}
		}
		iokitLoaded = ok
	})
}
func cfRelease(ref uintptr) {
	if ref != 0 && fnCFRelease != nil {
		fnCFRelease(ref)
	}
}
func sampleOnBattery() (res bool) {
	defer func() { _ = recover() }()
	loadIOKit()
	if !iokitLoaded {
		return false
	}
	info := fnCopyPowerSourcesInfo()
	if info == 0 {
		return false
	}
	defer cfRelease(info)
	list := fnCopyPowerSourcesList(info)
	if list == 0 {
		return false
	}
	defer cfRelease(list)
	b := append([]byte("Power Source State"), 0)
	key := fnCFStringCreateWithCString(0, unsafe.Pointer(&b[0]), kCFStringEncodingUTF8)
	if key == 0 {
		return false
	}
	defer cfRelease(key)
	for i := range fnCFArrayGetCount(list) {
		if ps := fnCFArrayGetValueAtIndex(list, i); ps != 0 {
			if desc := fnGetPowerSourceDesc(info, ps); desc != 0 {
				var buf [128]byte
				if ref := fnCFDictionaryGetValue(desc, key); ref != 0 && fnCFStringGetCString(ref, unsafe.Pointer(&buf[0]), int64(len(buf)), kCFStringEncodingUTF8) {
					end := 0
					for end < len(buf) && buf[end] != 0 {
						end++
					}
					if string(buf[:end]) == "Battery Power" {
						return true
					}
				}
			}
		}
	}
	return false
}
