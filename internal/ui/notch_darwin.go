//go:build darwin && !ios

package appui

import (
	"fmt"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo"
)

// 对齐 Refto 实测刘海层（layer 27）与纯无标题栏非激活面板掩码：
// 清掉隐藏的 titled 位后，AppKit 允许面板直接压盖系统菜单栏贴齐屏幕最顶边 y=0。
const (
	nsNotchOverlayLevel                 = 27
	nsWindowStyleMaskNonactivatingPanel = 1 << 7
)

// NSWindowCollectionBehavior 位值（与 AppKit 头文件一致）。
const (
	nsCollectionCanJoinAllSpaces    = 1 << 0
	nsCollectionStationary          = 1 << 4
	nsCollectionIgnoresCycle        = 1 << 6
	nsCollectionFullScreenAuxiliary = 1 << 8
)

// ---- 全屏避让（017 M3，对照 Tendedero FullScreen.swift 的做法原创 Go 实现） ----

var (
	cgsOnce           sync.Once
	cgsMainConnID     func() int32
	cgsCopySpaces     func(connID int32) uintptr
	cfStringCreate    func(alloc uintptr, s string, encoding uint32) uintptr
	cfRelease         func(v uintptr)
	cgDisplayUUID     func(displayID uint32) uintptr
	cfUUIDCreateStr   func(alloc uintptr, uuid uintptr) uintptr
	cgsLoadErr        error
	fullScreenCacheMu sync.Mutex
	fullScreenCacheAt time.Time
	fullScreenCacheV  bool
)

const (
	kCFStringEncodingUTF8 = 0x08000100
	fullScreenSpaceType   = 4 // CGS 托管空间类型：4 = 全屏空间
	fullScreenCacheDur    = time.Second
)

// regLib 安全注册库符号（RegisterLibFunc 对缺失符号会直接 panic，故先 Dlsym 探测）。
func regLib(lib uintptr, name string, fn any) bool {
	addr, err := purego.Dlsym(lib, name)
	if err != nil || addr == 0 {
		return false
	}
	purego.RegisterFunc(fn, addr)
	return true
}

// loadCGS 符号懒加载（SkyLight 私有框架 + CoreFoundation/CoreGraphics 常规符号，纯 Go 经 purego 调用）。
func loadCGS() {
	cgsOnce.Do(func() {
		sky, err := purego.Dlopen("/System/Library/PrivateFrameworks/SkyLight.framework/SkyLight", purego.RTLD_NOW)
		if err != nil {
			cgsLoadErr = fmt.Errorf("加载 SkyLight 失败: %w", err)
			return
		}
		okConn := regLib(sky, "CGSMainConnectionID", &cgsMainConnID)
		okSpaces := regLib(sky, "CGSCopyManagedDisplaySpaces", &cgsCopySpaces)
		if !okConn || !okSpaces {
			cgsLoadErr = fmt.Errorf("SkyLight 符号缺失")
			return
		}
		cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW)
		if err != nil {
			cgsLoadErr = fmt.Errorf("加载 CoreFoundation 失败: %w", err)
			return
		}
		regLib(cf, "CFStringCreateWithCString", &cfStringCreate)
		regLib(cf, "CFRelease", &cfRelease)
		regLib(cf, "CFUUIDCreateString", &cfUUIDCreateStr)
		if cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW); err == nil {
			regLib(cg, "CGDisplayCreateUUIDFromDisplayID", &cgDisplayUUID)
		}
		// UUID 链任一缺失时多屏匹配退回单屏路径，不阻断主判定。
		if cfStringCreate == nil || cfRelease == nil {
			cgsLoadErr = fmt.Errorf("CoreFoundation 符号缺失")
		}
	})
}

func cfStringFromGo(s string) uintptr {
	if cfStringCreate == nil {
		return 0
	}
	return cfStringCreate(0, s, kCFStringEncodingUTF8)
}

// cfObjString 借助 toll-free bridging 把 CFStringRef 当 NSString 读 Go 字符串。
func cfObjString(ref uintptr) string {
	if ref == 0 {
		return ""
	}
	id := objc.ID(ref)
	sel := objc.RegisterName("UTF8String")
	if !objc.Send[bool](id, objc.RegisterName("respondsToSelector:"), sel) {
		return ""
	}
	ptr := objc.Send[unsafe.Pointer](id, sel)
	if ptr == nil {
		return ""
	}
	raw := unsafe.Slice((*byte)(ptr), 256)
	out := make([]byte, 0, 40)
	for _, b := range raw {
		if b == 0 {
			break
		}
		out = append(out, b)
	}
	return string(out)
}

// primaryDisplayUUIDString 取主屏 CGDisplay UUID 字符串（多屏匹配用，失败为空串）。
func primaryDisplayUUIDString() string {
	if cgDisplayUUID == nil || cfUUIDCreateStr == nil {
		return ""
	}
	cls := objc.GetClass("NSScreen")
	if cls == 0 {
		return ""
	}
	screens := objc.ID(cls).Send(objc.RegisterName("screens"))
	if screens == 0 || objc.Send[uintptr](screens, objc.RegisterName("count")) == 0 {
		return ""
	}
	screen := screens.Send(objc.RegisterName("objectAtIndex:"), uintptr(0))
	desc := screen.Send(objc.RegisterName("deviceDescription"))
	if desc == 0 {
		return ""
	}
	key := cfStringFromGo("NSScreenNumber")
	if key == 0 {
		return ""
	}
	defer cfRelease(key)
	num := desc.Send(objc.RegisterName("objectForKey:"), key)
	if num == 0 {
		return ""
	}
	displayID := objc.Send[uint32](num, objc.RegisterName("unsignedIntValue"))
	uuidRef := cgDisplayUUID(displayID)
	if uuidRef == 0 {
		return ""
	}
	defer cfRelease(uuidRef)
	strRef := cfUUIDCreateStr(0, uuidRef)
	if strRef == 0 {
		return ""
	}
	defer cfRelease(strRef)
	return cfObjString(strRef)
}

// primaryDisplayIsFullScreenSpaceCgs 核验主机屏当前是否全屏空间（CGS space type==4），失败回退 false。
func primaryDisplayIsFullScreenSpaceCgs() (result bool) {
	defer func() {
		if recover() != nil {
			result = false
		}
	}()
	loadCGS()
	if cgsLoadErr != nil || cgsMainConnID == nil || cgsCopySpaces == nil || cfStringCreate == nil {
		return false
	}
	spacesRef := cgsCopySpaces(cgsMainConnID())
	if spacesRef == 0 {
		return false
	}
	defer cfRelease(spacesRef)
	spaces := objc.ID(spacesRef)
	count := objc.Send[int](spaces, objc.RegisterName("count"))
	if count <= 0 {
		return false
	}
	var entry objc.ID
	if count == 1 {
		entry = spaces.Send(objc.RegisterName("objectAtIndex:"), uintptr(0))
	} else {
		wantUUID := primaryDisplayUUIDString()
		keyDisplayID := cfStringFromGo("Display Identifier")
		if keyDisplayID == 0 {
			return false
		}
		defer cfRelease(keyDisplayID)
		for i := 0; i < count; i++ {
			cand := spaces.Send(objc.RegisterName("objectAtIndex:"), uintptr(i))
			ref := cand.Send(objc.RegisterName("objectForKey:"), keyDisplayID)
			if ref != 0 && cfObjString(uintptr(ref)) == wantUUID && wantUUID != "" {
				entry = cand
				break
			}
		}
	}
	if entry == 0 {
		return false
	}
	keyCurrent := cfStringFromGo("Current Space")
	keyType := cfStringFromGo("type")
	if keyCurrent == 0 || keyType == 0 {
		return false
	}
	defer cfRelease(keyCurrent)
	defer cfRelease(keyType)
	current := entry.Send(objc.RegisterName("objectForKey:"), keyCurrent)
	if current == 0 {
		return false
	}
	typ := current.Send(objc.RegisterName("objectForKey:"), keyType)
	if typ == 0 {
		return false
	}
	return objc.Send[int](typ, objc.RegisterName("intValue")) == fullScreenSpaceType
}

// primaryDisplayIsFullScreenSpace 带 1s 缓存的全屏判定（渲染/可见性同步入口调用，避免逐帧系统调用）。
func primaryDisplayIsFullScreenSpace() bool {
	fullScreenCacheMu.Lock()
	if !fullScreenCacheAt.IsZero() && time.Since(fullScreenCacheAt) < fullScreenCacheDur {
		v := fullScreenCacheV
		fullScreenCacheMu.Unlock()
		return v
	}
	fullScreenCacheMu.Unlock()
	v := primaryDisplayIsFullScreenSpaceCgs()
	fullScreenCacheMu.Lock()
	fullScreenCacheAt, fullScreenCacheV = time.Now(), v
	fullScreenCacheMu.Unlock()
	return v
}

// applyNoFullScreenBehavior 把窗口设为全空间常驻但不进全屏辅助空间：全屏看视频/演示时自动退避不压画面。
func applyNoFullScreenBehavior(w *mygo.Window) {
	if w == nil {
		return
	}
	handle := w.NativeHandle()
	if handle == 0 {
		return
	}
	nsWin := objc.ID(handle)
	selGet := objc.RegisterName("collectionBehavior")
	beh := objc.Send[uintptr](nsWin, selGet)
	beh |= nsCollectionCanJoinAllSpaces | nsCollectionStationary | nsCollectionIgnoresCycle
	beh &^= nsCollectionFullScreenAuxiliary
	nsWin.Send(objc.RegisterName("setCollectionBehavior:"), beh)
}

// applyMiniWindowBehavior 迷你浮窗同样全屏退避（与挂线一致）。
func applyMiniWindowBehavior(w *mygo.Window) { applyNoFullScreenBehavior(w) }

// notchReduceMotion 是否启用 macOS「减弱动态效果」（accessibilityDisplayShouldReduceMotion）。
func notchReduceMotion() (reduced bool) {
	defer func() {
		if recover() != nil {
			reduced = false
		}
	}()
	cls := objc.GetClass("NSWorkspace")
	if cls == 0 {
		return false
	}
	ws := objc.ID(cls).Send(objc.RegisterName("sharedWorkspace"))
	if ws == 0 {
		return false
	}
	sel := objc.RegisterName("accessibilityDisplayShouldReduceMotion")
	if !objc.Send[bool](ws, objc.RegisterName("respondsToSelector:"), sel) {
		return false
	}
	return objc.Send[bool](ws, sel)
}

// nsEdgeInsets 对应 AppKit NSEdgeInsets（4×CGFloat / float64 HFA，32 字节）。
// purego v0.11.1 在 arm64 上走浮点寄存器 v0~v3 返回，在 amd64 上自动走 objc_msgSend_stret，ABI 安全；
// 切勿往该结构体混入整型或填充字段，以免破坏 HFA 判定。
type nsEdgeInsets struct {
	Top    float64
	Left   float64
	Bottom float64
	Right  float64
}

// applyNotchWindowTopmost 将 macOS 刘海宿主窗口提升至 layer 27 压盖系统菜单栏，
// 并把窗口顶部精确贴死屏幕最顶边 y=0。
func applyNotchWindowTopmost(w *mygo.Window, bounds mygo.Rectangle) {
	if w == nil {
		return
	}
	handle := w.NativeHandle()
	if handle == 0 {
		return
	}
	nsWin := objc.ID(handle)
	nsWin.Send(objc.RegisterName("setStyleMask:"), uintptr(nsWindowStyleMaskNonactivatingPanel))
	nsWin.Send(objc.RegisterName("setLevel:"), uintptr(nsNotchOverlayLevel))
	applyNoFullScreenBehavior(w)
	w.SetBounds(bounds)
}

// primaryDisplayHasPhysicalNotch 检测当前 macOS 主屏是否存在物理刘海：
// 优先通过 AppKit NSScreen.screens[0].safeAreaInsets.top > 0（macOS 12+，与 PrimaryDisplay 同源，
// 避免双屏下 mainScreen 随焦点切屏导致收起态药丸宽度跳变）；
// 拿不到时用 mygo.Screen.PrimaryDisplay() 的 WorkArea.Y - Bounds.Y > 30 兜底；
// 任意异常均返回 false（按无刘海窄药丸 84 pt 处理，避免压盖状态栏图标）。
func primaryDisplayHasPhysicalNotch() (hasNotch bool) {
	defer func() {
		if recover() != nil {
			hasNotch = false
		}
	}()

	if cls := objc.GetClass("NSScreen"); cls != 0 {
		var screen objc.ID
		screens := objc.ID(cls).Send(objc.RegisterName("screens"))
		if screens != 0 && objc.Send[uintptr](screens, objc.RegisterName("count")) > 0 {
			screen = screens.Send(objc.RegisterName("objectAtIndex:"), uintptr(0))
		}
		if screen != 0 {
			selSafeArea := objc.RegisterName("safeAreaInsets")
			if objc.Send[bool](screen, objc.RegisterName("respondsToSelector:"), selSafeArea) {
				insets := objc.Send[nsEdgeInsets](screen, selSafeArea)
				return insets.Top > 0
			}
		}
	}

	display := mygo.Screen.PrimaryDisplay()
	if display.Bounds.Width <= 0 {
		return false
	}
	return display.WorkArea.Y-display.Bounds.Y > 30
}
