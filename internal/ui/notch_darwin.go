//go:build darwin && !ios

package appui

import (
	"fmt"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo"
)

// Tendedero 挂线面板窗口参数（024 重做）：
// 使用 NSFloatingWindowLevel（3）+ NonactivatingPanel：悬浮于所有普通窗口之上，
// 又自然位于系统菜单栏（level 24）之下，挂线展开时如同自动隐藏 Dock 般从菜单栏下方滑出，绝不遮挡菜单栏。
const (
	nsFloatingWindowLevel               = 3
	nsWindowStyleMaskNonactivatingPanel = 1 << 7
)

// NSWindowCollectionBehavior 位值（与 AppKit 头文件一致）。
const (
	nsCollectionCanJoinAllSpaces    = 1 << 0
	nsCollectionStationary          = 1 << 4
	nsCollectionIgnoresCycle        = 1 << 6
	nsCollectionFullScreenAuxiliary = 1 << 8
)

// CoreGraphics WindowList 选项（检测 Mission Control 用，无需屏幕录制权限）。
const (
	kCGWindowListOptionOnScreenOnly     = 1 << 0
	kCGWindowListExcludeDesktopElements = 1 << 4
)

// ---- purego HFA 结构体（全 float64 布局，arm64 走浮点寄存器 v0~v3，amd64 走 stret，ABI 安全） ----

type nsPoint struct {
	X float64
	Y float64
}

type nsRect struct {
	X float64
	Y float64
	W float64
	H float64
}

type nsEdgeInsets struct {
	Top    float64
	Left   float64
	Bottom float64
	Right  float64
}

// ---- 系统符号懒加载（SkyLight 全屏判定 + CoreGraphics Mission Control + CoreFoundation） ----

var (
	cgsOnce           sync.Once
	cgsMainConnID     func() int32
	cgsCopySpaces     func(connID int32) uintptr
	cfStringCreate    func(alloc uintptr, s string, encoding uint32) uintptr
	cfRelease         func(v uintptr)
	cgDisplayUUID     func(displayID uint32) uintptr
	cfUUIDCreateStr   func(alloc uintptr, uuid uintptr) uintptr
	cgWindowListCopy  func(option uint32, relativeToWindow uint32) uintptr
	cgsLoadErr        error
	fullScreenCacheMu sync.Mutex
	fullScreenCacheAt time.Time
	fullScreenCacheV  bool

	mcCacheMu sync.Mutex
	mcCacheAt time.Time
	mcCacheV  bool

	darkCacheMu sync.Mutex
	darkCacheAt time.Time
	darkCacheV  bool

	dragPboardOnce sync.Once
	dragPboardName uintptr
)

const (
	kCFStringEncodingUTF8 = 0x08000100
	fullScreenSpaceType   = 4 // CGS 托管空间类型：4 = 全屏空间
	fullScreenCacheDur    = time.Second
	mcCacheDur            = 500 * time.Millisecond
	darkCacheDur          = time.Second
)

// regLib 安全注册库符号（先 Dlsym 探测防 RegisterLibFunc panic）。
func regLib(lib uintptr, name string, fn any) bool {
	addr, err := purego.Dlsym(lib, name)
	if err != nil || addr == 0 {
		return false
	}
	purego.RegisterFunc(fn, addr)
	return true
}

func loadCGS() {
	cgsOnce.Do(func() {
		if cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW); err == nil {
			regLib(cf, "CFStringCreateWithCString", &cfStringCreate)
			regLib(cf, "CFRelease", &cfRelease)
			regLib(cf, "CFUUIDCreateString", &cfUUIDCreateStr)
		}
		if cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW); err == nil {
			regLib(cg, "CGDisplayCreateUUIDFromDisplayID", &cgDisplayUUID)
			regLib(cg, "CGWindowListCopyWindowInfo", &cgWindowListCopy)
		}
		sky, err := purego.Dlopen("/System/Library/PrivateFrameworks/SkyLight.framework/SkyLight", purego.RTLD_NOW)
		if err != nil {
			cgsLoadErr = fmt.Errorf("加载 SkyLight 失败: %w", err)
			return
		}
		okConn := regLib(sky, "CGSMainConnectionID", &cgsMainConnID)
		okSpaces := regLib(sky, "CGSCopyManagedDisplaySpaces", &cgsCopySpaces)
		if !okConn || !okSpaces || cfStringCreate == nil || cfRelease == nil {
			cgsLoadErr = fmt.Errorf("SkyLight/CoreFoundation 符号缺失")
		}
	})
}

func cfStringFromGo(s string) uintptr {
	loadCGS()
	if cfStringCreate == nil {
		return 0
	}
	return cfStringCreate(0, s, kCFStringEncodingUTF8)
}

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
	out := make([]byte, 0, 48)
	for _, b := range raw {
		if b == 0 {
			break
		}
		out = append(out, b)
	}
	return string(out)
}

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

// missionControlIsOpen 检测系统是否处于 Mission Control（对齐 Tendedero AppDelegate.missionControlIsOpen）。
func missionControlIsOpen() bool {
	mcCacheMu.Lock()
	if !mcCacheAt.IsZero() && time.Since(mcCacheAt) < mcCacheDur {
		v := mcCacheV
		mcCacheMu.Unlock()
		return v
	}
	mcCacheMu.Unlock()
	v := missionControlIsOpenCG()
	mcCacheMu.Lock()
	mcCacheAt, mcCacheV = time.Now(), v
	mcCacheMu.Unlock()
	return v
}

func missionControlIsOpenCG() (open bool) {
	defer func() {
		if recover() != nil {
			open = false
		}
	}()
	loadCGS()
	if cgWindowListCopy == nil || cfRelease == nil || cfStringCreate == nil {
		return false
	}
	listRef := cgWindowListCopy(kCGWindowListOptionOnScreenOnly|kCGWindowListExcludeDesktopElements, 0)
	if listRef == 0 {
		return false
	}
	defer cfRelease(listRef)
	arr := objc.ID(listRef)
	count := objc.Send[int](arr, objc.RegisterName("count"))
	if count <= 0 {
		return false
	}
	kOwner := cfStringFromGo("kCGWindowOwnerName")
	kLayer := cfStringFromGo("kCGWindowLayer")
	kBounds := cfStringFromGo("kCGWindowBounds")
	kW := cfStringFromGo("Width")
	kH := cfStringFromGo("Height")
	if kOwner == 0 || kLayer == 0 || kBounds == 0 || kW == 0 || kH == 0 {
		return false
	}
	defer cfRelease(kOwner)
	defer cfRelease(kLayer)
	defer cfRelease(kBounds)
	defer cfRelease(kW)
	defer cfRelease(kH)

	hasShield, hasBar := false, false
	for i := 0; i < count; i++ {
		win := arr.Send(objc.RegisterName("objectAtIndex:"), uintptr(i))
		owner := win.Send(objc.RegisterName("objectForKey:"), kOwner)
		if owner == 0 || cfObjString(uintptr(owner)) != "WindowManager" {
			continue
		}
		layerObj := win.Send(objc.RegisterName("objectForKey:"), kLayer)
		boundsObj := win.Send(objc.RegisterName("objectForKey:"), kBounds)
		if layerObj == 0 || boundsObj == 0 {
			continue
		}
		layer := objc.Send[int](layerObj, objc.RegisterName("intValue"))
		if layer != 19 && layer != 14 {
			continue
		}
		wObj := boundsObj.Send(objc.RegisterName("objectForKey:"), kW)
		hObj := boundsObj.Send(objc.RegisterName("objectForKey:"), kH)
		if wObj == 0 || hObj == 0 {
			continue
		}
		w := objc.Send[float64](wObj, objc.RegisterName("doubleValue"))
		h := objc.Send[float64](hObj, objc.RegisterName("doubleValue"))
		if layer == 19 && w >= 400 && h >= 300 {
			hasShield = true
		}
		if layer == 14 && w >= 400 && h >= 40 {
			hasBar = true
		}
		if hasShield && hasBar {
			return true
		}
	}
	return false
}

// systemIsDarkAppearance 探测当前 macOS 系统是否深色外观（带 1s 缓存），供 NoteSheet 与玻璃描边适配明暗色。
func systemIsDarkAppearance() bool {
	darkCacheMu.Lock()
	if !darkCacheAt.IsZero() && time.Since(darkCacheAt) < darkCacheDur {
		v := darkCacheV
		darkCacheMu.Unlock()
		return v
	}
	darkCacheMu.Unlock()
	v := querySystemDarkAppearance()
	darkCacheMu.Lock()
	darkCacheAt, darkCacheV = time.Now(), v
	darkCacheMu.Unlock()
	return v
}

func querySystemDarkAppearance() (dark bool) {
	defer func() {
		if recover() != nil {
			dark = false
		}
	}()
	appCls := objc.GetClass("NSApplication")
	if appCls == 0 {
		return false
	}
	app := objc.ID(appCls).Send(objc.RegisterName("sharedApplication"))
	if app == 0 {
		return false
	}
	eff := app.Send(objc.RegisterName("effectiveAppearance"))
	if eff == 0 {
		return false
	}
	name := eff.Send(objc.RegisterName("name"))
	if name == 0 {
		return false
	}
	return strings.Contains(strings.ToLower(cfObjString(uintptr(name))), "dark")
}

// queryPointerAndDisplay 读取全局指针顶左坐标、按键掩码、拖拽剪贴板序号及指针所在屏幕几何信息。
func queryPointerAndDisplay() (mouseX, mouseY float32, buttons uint64, dragCount int64, metrics ScreenMetrics, ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	evCls := objc.GetClass("NSEvent")
	scrCls := objc.GetClass("NSScreen")
	if evCls == 0 || scrCls == 0 {
		return 0, 0, 0, 0, ScreenMetrics{}, false
	}
	pt := objc.Send[nsPoint](objc.ID(evCls), objc.RegisterName("mouseLocation"))
	buttons = objc.Send[uint64](objc.ID(evCls), objc.RegisterName("pressedMouseButtons"))

	// 读取系统拖拽剪贴板 changeCount（仅在真实文件/内容拖放时递增，拖动普通窗口标题栏不变）。
	dragPboardOnce.Do(func() {
		dragPboardName = cfStringFromGo("Apple CFPasteboard drag")
	})
	if dragPboardName != 0 {
		if pbCls := objc.GetClass("NSPasteboard"); pbCls != 0 {
			if pb := objc.ID(pbCls).Send(objc.RegisterName("pasteboardWithName:"), dragPboardName); pb != 0 {
				dragCount = objc.Send[int64](pb, objc.RegisterName("changeCount"))
			}
		}
	}

	screens := objc.ID(scrCls).Send(objc.RegisterName("screens"))
	if screens == 0 {
		return 0, 0, 0, 0, ScreenMetrics{}, false
	}
	count := objc.Send[int](screens, objc.RegisterName("count"))
	if count <= 0 {
		return 0, 0, 0, 0, ScreenMetrics{}, false
	}
	selFrame := objc.RegisterName("frame")
	selVisible := objc.RegisterName("visibleFrame")
	primary := screens.Send(objc.RegisterName("objectAtIndex:"), uintptr(0))
	primaryFrame := objc.Send[nsRect](primary, selFrame)
	primaryH := primaryFrame.H
	if primaryH <= 0 {
		primaryH = 900
	}

	// 寻找指针所在的显示器（与 Tendedero LinePanel.screenUnderPointer 一致），未命中退回主屏。
	targetScreen := primary
	targetFrame := primaryFrame
	for i := 0; i < count; i++ {
		sc := screens.Send(objc.RegisterName("objectAtIndex:"), uintptr(i))
		f := objc.Send[nsRect](sc, selFrame)
		if pt.X >= f.X && pt.X <= f.X+f.W && pt.Y >= f.Y && pt.Y <= f.Y+f.H {
			targetScreen = sc
			targetFrame = f
			break
		}
	}
	visible := objc.Send[nsRect](targetScreen, selVisible)

	toTopLeft := func(r nsRect) LineRect {
		return LineRect{
			X: float32(r.X),
			Y: float32(primaryH - (r.Y + r.H)),
			W: float32(r.W),
			H: float32(r.H),
		}
	}

	boundsTL := toTopLeft(targetFrame)
	visibleTL := toTopLeft(visible)
	barH := float32((targetFrame.Y + targetFrame.H) - (visible.Y + visible.H))
	if barH < 1 {
		// 自动隐藏菜单栏时退回安全区顶高或标准系统菜单栏厚度 25pt。
		barH = 25
		selSafe := objc.RegisterName("safeAreaInsets")
		if objc.Send[bool](targetScreen, objc.RegisterName("respondsToSelector:"), selSafe) {
			insets := objc.Send[nsEdgeInsets](targetScreen, selSafe)
			if float32(insets.Top) > barH {
				barH = float32(insets.Top)
			}
		}
	}
	menuBarTL := LineRect{X: boundsTL.X, Y: boundsTL.Y, W: boundsTL.W, H: barH}
	notchTL := screenNotchRect(targetScreen, targetFrame, menuBarTL)

	mouseX = float32(pt.X)
	mouseY = float32(primaryH - pt.Y)
	return mouseX, mouseY, buttons, dragCount, ScreenMetrics{
		Bounds:       boundsTL,
		VisibleFrame: visibleTL,
		MenuBar:      menuBarTL,
		Notch:        notchTL,
	}, true
}

// screenNotchRect 提取显示器顶部物理刘海区域（对齐 Tendedero AppDelegate.notch(of:)）。
func screenNotchRect(screen objc.ID, frame nsRect, menuBar LineRect) *LineRect {
	selLeft := objc.RegisterName("auxiliaryTopLeftArea")
	selRight := objc.RegisterName("auxiliaryTopRightArea")
	if !objc.Send[bool](screen, objc.RegisterName("respondsToSelector:"), selLeft) ||
		!objc.Send[bool](screen, objc.RegisterName("respondsToSelector:"), selRight) {
		return nil
	}
	left := objc.Send[nsRect](screen, selLeft)
	right := objc.Send[nsRect](screen, selRight)
	if left.W <= 0 || right.W <= 0 {
		return nil
	}
	// 兼容局部坐标与全局坐标返回。
	if absDiff(left.X, frame.X) > 1 {
		left.X += frame.X
		right.X += frame.X
	}
	gapLeft := left.X + left.W
	gapRight := right.X
	if gapRight <= gapLeft {
		return nil
	}
	r := LineRect{X: float32(gapLeft), Y: menuBar.Y, W: float32(gapRight - gapLeft), H: menuBar.H}
	return &r
}

func absDiff(a, b float64) float64 {
	if a >= b {
		return a - b
	}
	return b - a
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

func applyMiniWindowBehavior(w *mygo.Window) { applyNoFullScreenBehavior(w) }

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

// applyNotchWindowTopmost 配置 Tendedero 形态透明挂线面板：
// 非激活悬浮层（NSFloatingWindowLevel）、无阴影、全透明背景、失焦不隐藏、全屏避让，并同步至屏幕可见顶部。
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
	nsWin.Send(objc.RegisterName("setLevel:"), uintptr(nsFloatingWindowLevel))
	nsWin.Send(objc.RegisterName("setHasShadow:"), false)
	nsWin.Send(objc.RegisterName("setOpaque:"), false)
	nsWin.Send(objc.RegisterName("setHidesOnDeactivate:"), false)
	if colorCls := objc.GetClass("NSColor"); colorCls != 0 {
		if clear := objc.ID(colorCls).Send(objc.RegisterName("clearColor")); clear != 0 {
			nsWin.Send(objc.RegisterName("setBackgroundColor:"), clear)
		}
	}
	applyNoFullScreenBehavior(w)
	w.SetBounds(bounds)
}

// applyOverlayWindowLevel 配置全屏透明覆盖窗口（飞行动画层 level=4 / 双击放大预览层 level=5）。
// 严守 NonactivatingPanel：悬浮于挂线之上但绝不激活主应用，绝不把后台 Vue 主窗带到前台。
func applyOverlayWindowLevel(w *mygo.Window, level int, bounds mygo.Rectangle) {
	if w == nil {
		return
	}
	handle := w.NativeHandle()
	if handle == 0 {
		return
	}
	nsWin := objc.ID(handle)
	nsWin.Send(objc.RegisterName("setStyleMask:"), uintptr(nsWindowStyleMaskNonactivatingPanel))
	nsWin.Send(objc.RegisterName("setLevel:"), uintptr(level))
	nsWin.Send(objc.RegisterName("setHasShadow:"), false)
	nsWin.Send(objc.RegisterName("setOpaque:"), false)
	nsWin.Send(objc.RegisterName("setHidesOnDeactivate:"), false)
	if colorCls := objc.GetClass("NSColor"); colorCls != 0 {
		if clear := objc.ID(colorCls).Send(objc.RegisterName("clearColor")); clear != 0 {
			nsWin.Send(objc.RegisterName("setBackgroundColor:"), clear)
		}
	}
	applyNoFullScreenBehavior(w)
	w.SetBounds(bounds)
}

// orderFrontNonActivatingKey 使非激活悬浮面板自身成为 Key 窗口接收键盘（Esc/Space/方向键），
// 同时绝不激活整个应用，避免把后台 Vue 主窗拉到前台。
func orderFrontNonActivatingKey(w *mygo.Window) {
	if w == nil {
		return
	}
	handle := w.NativeHandle()
	if handle == 0 {
		return
	}
	nsWin := objc.ID(handle)
	selBecomes := objc.RegisterName("setBecomesKeyOnlyIfNeeded:")
	if objc.Send[bool](nsWin, objc.RegisterName("respondsToSelector:"), selBecomes) {
		nsWin.Send(selBecomes, false)
	}
	nsWin.Send(objc.RegisterName("makeKeyAndOrderFront:"), uintptr(0))
}

// screenMetricsContainingPoint 查找包含给定顶左全局坐标 (x, y) 的显示器几何信息（多屏截屏精准归位）。
func screenMetricsContainingPoint(x, y float32) (metrics ScreenMetrics, ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	scrCls := objc.GetClass("NSScreen")
	if scrCls == 0 {
		return ScreenMetrics{}, false
	}
	screens := objc.ID(scrCls).Send(objc.RegisterName("screens"))
	if screens == 0 {
		return ScreenMetrics{}, false
	}
	count := objc.Send[int](screens, objc.RegisterName("count"))
	if count <= 0 {
		return ScreenMetrics{}, false
	}
	selFrame := objc.RegisterName("frame")
	selVisible := objc.RegisterName("visibleFrame")
	primary := screens.Send(objc.RegisterName("objectAtIndex:"), uintptr(0))
	primaryFrame := objc.Send[nsRect](primary, selFrame)
	primaryH := primaryFrame.H
	if primaryH <= 0 {
		primaryH = 900
	}
	toTopLeft := func(r nsRect) LineRect {
		return LineRect{
			X: float32(r.X),
			Y: float32(primaryH - (r.Y + r.H)),
			W: float32(r.W),
			H: float32(r.H),
		}
	}
	targetScreen := primary
	targetFrame := primaryFrame
	for i := 0; i < count; i++ {
		sc := screens.Send(objc.RegisterName("objectAtIndex:"), uintptr(i))
		f := objc.Send[nsRect](sc, selFrame)
		tl := toTopLeft(f)
		if tl.Contains(x, y) {
			targetScreen = sc
			targetFrame = f
			break
		}
	}
	visible := objc.Send[nsRect](targetScreen, selVisible)
	boundsTL := toTopLeft(targetFrame)
	visibleTL := toTopLeft(visible)
	barH := float32((targetFrame.Y + targetFrame.H) - (visible.Y + visible.H))
	if barH < 1 {
		barH = 25
		selSafe := objc.RegisterName("safeAreaInsets")
		if objc.Send[bool](targetScreen, objc.RegisterName("respondsToSelector:"), selSafe) {
			insets := objc.Send[nsEdgeInsets](targetScreen, selSafe)
			if float32(insets.Top) > barH {
				barH = float32(insets.Top)
			}
		}
	}
	menuBarTL := LineRect{X: boundsTL.X, Y: boundsTL.Y, W: boundsTL.W, H: barH}
	notchTL := screenNotchRect(targetScreen, targetFrame, menuBarTL)
	return ScreenMetrics{
		Bounds:       boundsTL,
		VisibleFrame: visibleTL,
		MenuBar:      menuBarTL,
		Notch:        notchTL,
	}, true
}

// orderFrontClothesline 对齐 Tendedero LinePanel.orderFrontRegardless()：
// 在不激活应用、不抢焦点的前提下，把挂线面板可靠浮到其他前台应用窗口之上。
func orderFrontClothesline(w *mygo.Window) {
	if w == nil {
		return
	}
	handle := w.NativeHandle()
	if handle == 0 {
		return
	}
	objc.ID(handle).Send(objc.RegisterName("orderFrontRegardless"))
}

// primaryDisplayHasPhysicalNotch 检测当前 macOS 主屏是否存在物理刘海。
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
