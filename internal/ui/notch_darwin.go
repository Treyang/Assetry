//go:build darwin && !ios

package appui

import (
	"fmt"
	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo"
	"math"
	"strings"
	"sync"
	"time"
	"unsafe"
)

const (
	nsFloatingWindowLevel, nsWindowStyleMaskNonactivatingPanel                                                      = 3, 1 << 7
	nsCollectionCanJoinAllSpaces, nsCollectionStationary, nsCollectionIgnoresCycle, nsCollectionFullScreenAuxiliary = 1 << 0, 1 << 4, 1 << 6, 1 << 8
	kCGWindowListOptionOnScreenOnly, kCGWindowListExcludeDesktopElements                                            = 1 << 0, 1 << 4
	kCFStringEncodingUTF8, fullScreenSpaceType                                                                      = 0x08000100, 4
	fullScreenCacheDur, mcCacheDur, darkCacheDur                                                                    = time.Second, 500 * time.Millisecond, time.Second
)

type nsPoint struct{ X, Y float64 }
type nsRect struct{ X, Y, W, H float64 }
type nsEdgeInsets struct{ Top, Left, Bottom, Right float64 }
type ttlBoolCache struct {
	mu sync.Mutex
	at time.Time
	v  bool
}

func (c *ttlBoolCache) get(dur time.Duration, fn func() bool) bool {
	c.mu.Lock()
	if !c.at.IsZero() && time.Since(c.at) < dur {
		v := c.v
		c.mu.Unlock()
		return v
	}
	c.mu.Unlock()
	v := fn()
	c.mu.Lock()
	c.at, c.v = time.Now(), v
	c.mu.Unlock()
	return v
}

var (
	cgsOnce, dragPboardOnce             sync.Once
	cgsMainConnID                       func() int32
	cgsCopySpaces                       func(int32) uintptr
	cfStringCreate                      func(uintptr, string, uint32) uintptr
	cfRelease                           func(uintptr)
	cgDisplayUUID                       func(uint32) uintptr
	cfUUIDCreateStr                     func(uintptr, uintptr) uintptr
	cgWindowListCopy                    func(uint32, uint32) uintptr
	cgsLoadErr                          error
	fullScreenCache, mcCache, darkCache ttlBoolCache
	dragPboardName                      uintptr
)

func sel(name string) objc.SEL { return objc.RegisterName(name) }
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
		when(!regLib(sky, "CGSMainConnectionID", &cgsMainConnID) || !regLib(sky, "CGSCopyManagedDisplaySpaces", &cgsCopySpaces) || cfStringCreate == nil || cfRelease == nil, func() { cgsLoadErr = fmt.Errorf("SkyLight/CoreFoundation 符号缺失") })
	})
}
func cfStringFromGo(s string) uintptr {
	loadCGS()
	if cfStringCreate == nil {
		return 0
	}
	return cfStringCreate(0, s, kCFStringEncodingUTF8)
}
func objcDictGet(dict objc.ID, key string) objc.ID {
	if dict == 0 {
		return 0
	}
	k := cfStringFromGo(key)
	if k == 0 {
		return 0
	}
	defer cfRelease(k)
	return dict.Send(sel("objectForKey:"), k)
}
func cfObjString(ref uintptr) string {
	if ref == 0 {
		return ""
	}
	id, s := objc.ID(ref), sel("UTF8String")
	if !objc.Send[bool](id, sel("respondsToSelector:"), s) {
		return ""
	}
	ptr := objc.Send[unsafe.Pointer](id, s)
	if ptr == nil {
		return ""
	}
	raw, out := unsafe.Slice((*byte)(ptr), 256), make([]byte, 0, 48)
	for _, b := range raw {
		if b == 0 {
			break
		}
		out = append(out, b)
	}
	return string(out)
}
func primaryDisplayUUIDString() string {
	cls := objc.GetClass("NSScreen")
	if cgDisplayUUID == nil || cfUUIDCreateStr == nil || cls == 0 {
		return ""
	}
	screens := objc.ID(cls).Send(sel("screens"))
	if screens == 0 || objc.Send[uintptr](screens, sel("count")) == 0 {
		return ""
	}
	num := objcDictGet(screens.Send(sel("objectAtIndex:"), uintptr(0)).Send(sel("deviceDescription")), "NSScreenNumber")
	if num == 0 {
		return ""
	}
	uuidRef := cgDisplayUUID(objc.Send[uint32](num, sel("unsignedIntValue")))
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
func primaryDisplayIsFullScreenSpace() bool {
	return fullScreenCache.get(fullScreenCacheDur, primaryDisplayIsFullScreenSpaceCgs)
}
func primaryDisplayIsFullScreenSpaceCgs() (result bool) {
	defer func() { recover() }()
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
	count := objc.Send[int](spaces, sel("count"))
	if count <= 0 {
		return false
	}
	var entry objc.ID
	if count == 1 {
		entry = spaces.Send(sel("objectAtIndex:"), uintptr(0))
	} else if wantUUID := primaryDisplayUUIDString(); wantUUID != "" {
		for i := 0; i < count; i++ {
			cand := spaces.Send(sel("objectAtIndex:"), uintptr(i))
			if ref := objcDictGet(cand, "Display Identifier"); ref != 0 && cfObjString(uintptr(ref)) == wantUUID {
				entry = cand
				break
			}
		}
	}
	typ := objcDictGet(objcDictGet(entry, "Current Space"), "type")
	return typ != 0 && objc.Send[int](typ, sel("intValue")) == fullScreenSpaceType
}
func missionControlIsOpen() bool { return mcCache.get(mcCacheDur, missionControlIsOpenCG) }
func missionControlIsOpenCG() (open bool) {
	defer func() { recover() }()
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
	count := objc.Send[int](arr, sel("count"))
	if count <= 0 {
		return false
	}
	kOwner, kLayer, kBounds, kW, kH := cfStringFromGo("kCGWindowOwnerName"), cfStringFromGo("kCGWindowLayer"), cfStringFromGo("kCGWindowBounds"), cfStringFromGo("Width"), cfStringFromGo("Height")
	if kOwner == 0 || kLayer == 0 || kBounds == 0 || kW == 0 || kH == 0 {
		return false
	}
	defer func() { cfRelease(kOwner); cfRelease(kLayer); cfRelease(kBounds); cfRelease(kW); cfRelease(kH) }()
	sGet, hasShield, hasBar := sel("objectForKey:"), false, false
	for i := 0; i < count; i++ {
		win := arr.Send(sel("objectAtIndex:"), uintptr(i))
		if owner := win.Send(sGet, kOwner); owner == 0 || cfObjString(uintptr(owner)) != "WindowManager" {
			continue
		}
		layerObj, boundsObj := win.Send(sGet, kLayer), win.Send(sGet, kBounds)
		if layerObj == 0 || boundsObj == 0 {
			continue
		}
		layer := objc.Send[int](layerObj, sel("intValue"))
		if layer != 19 && layer != 14 {
			continue
		}
		wObj, hObj := boundsObj.Send(sGet, kW), boundsObj.Send(sGet, kH)
		if wObj == 0 || hObj == 0 {
			continue
		}
		w, h := objc.Send[float64](wObj, sel("doubleValue")), objc.Send[float64](hObj, sel("doubleValue"))
		hasShield = hasShield || (layer == 19 && w >= 400 && h >= 300)
		hasBar = hasBar || (layer == 14 && w >= 400 && h >= 40)
		if hasShield && hasBar {
			return true
		}
	}
	return false
}
func systemIsDarkAppearance() bool { return darkCache.get(darkCacheDur, querySystemDarkAppearance) }
func querySystemDarkAppearance() (dark bool) {
	defer func() { recover() }()
	appCls := objc.GetClass("NSApplication")
	if appCls == 0 {
		return false
	}
	if app := objc.ID(appCls).Send(sel("sharedApplication")); app != 0 {
		if eff := app.Send(sel("effectiveAppearance")); eff != 0 {
			if name := eff.Send(sel("name")); name != 0 {
				return strings.Contains(strings.ToLower(cfObjString(uintptr(name))), "dark")
			}
		}
	}
	return false
}
func findScreenMetrics(match func(f nsRect, toTL func(nsRect) LineRect) bool) (metrics ScreenMetrics, primaryH float64, ok bool) {
	scrCls := objc.GetClass("NSScreen")
	if scrCls == 0 {
		return ScreenMetrics{}, 0, false
	}
	screens := objc.ID(scrCls).Send(sel("screens"))
	if screens == 0 {
		return ScreenMetrics{}, 0, false
	}
	count := objc.Send[int](screens, sel("count"))
	if count <= 0 {
		return ScreenMetrics{}, 0, false
	}
	sFrame, sVis := sel("frame"), sel("visibleFrame")
	primary := screens.Send(sel("objectAtIndex:"), uintptr(0))
	primaryFrame := objc.Send[nsRect](primary, sFrame)
	primaryH = posOr(primaryFrame.H, 900.0)
	toTL := func(r nsRect) LineRect {
		return LineRect{X: float32(r.X), Y: float32(primaryH - (r.Y + r.H)), W: float32(r.W), H: float32(r.H)}
	}
	target, targetFrame := primary, primaryFrame
	for i := 0; i < count; i++ {
		sc := screens.Send(sel("objectAtIndex:"), uintptr(i))
		if f := objc.Send[nsRect](sc, sFrame); match(f, toTL) {
			target, targetFrame = sc, f
			break
		}
	}
	visible := objc.Send[nsRect](target, sVis)
	boundsTL, visibleTL := toTL(targetFrame), toTL(visible)
	barH := float32((targetFrame.Y + targetFrame.H) - (visible.Y + visible.H))
	if barH < 1 {
		barH = 25
		if sSafe := sel("safeAreaInsets"); objc.Send[bool](target, sel("respondsToSelector:"), sSafe) {
			barH = max(barH, float32(objc.Send[nsEdgeInsets](target, sSafe).Top))
		}
	}
	menuBarTL := LineRect{X: boundsTL.X, Y: boundsTL.Y, W: boundsTL.W, H: barH}
	return ScreenMetrics{Bounds: boundsTL, VisibleFrame: visibleTL, MenuBar: menuBarTL, Notch: screenNotchRect(target, targetFrame, menuBarTL)}, primaryH, true
}
func queryPointerAndDisplay() (mouseX, mouseY float32, buttons uint64, dragCount int64, metrics ScreenMetrics, ok bool) {
	defer func() {
		when(recover() != nil, func() { ok = false })
	}()
	evCls := objc.GetClass("NSEvent")
	if evCls == 0 {
		return 0, 0, 0, 0, ScreenMetrics{}, false
	}
	pt := objc.Send[nsPoint](objc.ID(evCls), sel("mouseLocation"))
	buttons = objc.Send[uint64](objc.ID(evCls), sel("pressedMouseButtons"))
	dragPboardOnce.Do(func() { dragPboardName = cfStringFromGo("Apple CFPasteboard drag") })
	if dragPboardName != 0 {
		if pbCls := objc.GetClass("NSPasteboard"); pbCls != 0 {
			if pb := objc.ID(pbCls).Send(sel("pasteboardWithName:"), dragPboardName); pb != 0 {
				dragCount = objc.Send[int64](pb, sel("changeCount"))
			}
		}
	}
	var primaryH float64
	metrics, primaryH, ok = findScreenMetrics(func(f nsRect, _ func(nsRect) LineRect) bool {
		return pt.X >= f.X && pt.X <= f.X+f.W && pt.Y >= f.Y && pt.Y <= f.Y+f.H
	})
	if !ok {
		return 0, 0, 0, 0, ScreenMetrics{}, false
	}
	return float32(pt.X), float32(primaryH - pt.Y), buttons, dragCount, metrics, true
}
func screenMetricsContainingPoint(x, y float32) (metrics ScreenMetrics, ok bool) {
	defer func() {
		when(recover() != nil, func() { ok = false })
	}()
	metrics, _, ok = findScreenMetrics(func(f nsRect, toTL func(nsRect) LineRect) bool { return toTL(f).Contains(x, y) })
	return metrics, ok
}
func screenNotchRect(screen objc.ID, frame nsRect, menuBar LineRect) *LineRect {
	sL, sR := sel("auxiliaryTopLeftArea"), sel("auxiliaryTopRightArea")
	if !objc.Send[bool](screen, sel("respondsToSelector:"), sL) || !objc.Send[bool](screen, sel("respondsToSelector:"), sR) {
		return nil
	}
	left, right := objc.Send[nsRect](screen, sL), objc.Send[nsRect](screen, sR)
	if left.W <= 0 || right.W <= 0 {
		return nil
	}
	when(math.Abs(left.X-frame.X) > 1, func() { left.X += frame.X; right.X += frame.X })
	gapLeft, gapRight := left.X+left.W, right.X
	if gapRight <= gapLeft {
		return nil
	}
	r := LineRect{X: float32(gapLeft), Y: menuBar.Y, W: float32(gapRight - gapLeft), H: menuBar.H}
	return &r
}
func applyNoFullScreenBehavior(w *mygo.Window) {
	if w == nil || w.NativeHandle() == 0 {
		return
	}
	nsWin := objc.ID(w.NativeHandle())
	beh := (objc.Send[uintptr](nsWin, sel("collectionBehavior")) | nsCollectionCanJoinAllSpaces | nsCollectionStationary | nsCollectionIgnoresCycle) &^ nsCollectionFullScreenAuxiliary
	nsWin.Send(sel("setCollectionBehavior:"), beh)
}
func applyMiniWindowBehavior(w *mygo.Window) { applyNoFullScreenBehavior(w) }
func notchReduceMotion() (reduced bool) {
	defer func() { recover() }()
	if cls := objc.GetClass("NSWorkspace"); cls != 0 {
		if ws := objc.ID(cls).Send(sel("sharedWorkspace")); ws != 0 {
			if s := sel("accessibilityDisplayShouldReduceMotion"); objc.Send[bool](ws, sel("respondsToSelector:"), s) {
				return objc.Send[bool](ws, s)
			}
		}
	}
	return false
}
func applyNotchWindowTopmost(w *mygo.Window, bounds mygo.Rectangle) {
	applyOverlayWindowLevel(w, nsFloatingWindowLevel, bounds)
}
func applyOverlayWindowLevel(w *mygo.Window, level int, bounds mygo.Rectangle) {
	if w == nil || w.NativeHandle() == 0 {
		return
	}
	nsWin := objc.ID(w.NativeHandle())
	nsWin.Send(sel("setStyleMask:"), uintptr(nsWindowStyleMaskNonactivatingPanel))
	nsWin.Send(sel("setLevel:"), uintptr(level))
	nsWin.Send(sel("setHasShadow:"), false)
	nsWin.Send(sel("setOpaque:"), false)
	nsWin.Send(sel("setHidesOnDeactivate:"), false)
	if colorCls := objc.GetClass("NSColor"); colorCls != 0 {
		if clear := objc.ID(colorCls).Send(sel("clearColor")); clear != 0 {
			nsWin.Send(sel("setBackgroundColor:"), clear)
		}
	}
	applyNoFullScreenBehavior(w)
	w.SetBounds(bounds)
}
func orderFrontNonActivatingKey(w *mygo.Window) {
	if w == nil || w.NativeHandle() == 0 {
		return
	}
	nsWin := objc.ID(w.NativeHandle())
	if s := sel("setBecomesKeyOnlyIfNeeded:"); objc.Send[bool](nsWin, sel("respondsToSelector:"), s) {
		nsWin.Send(s, false)
	}
	nsWin.Send(sel("makeKeyAndOrderFront:"), uintptr(0))
}
func orderFrontClothesline(w *mygo.Window) {
	when(w != nil && w.NativeHandle() != 0, func() { objc.ID(w.NativeHandle()).Send(sel("orderFrontRegardless")) })
}
func primaryDisplayHasPhysicalNotch() (hasNotch bool) {
	defer func() { recover() }()
	if cls := objc.GetClass("NSScreen"); cls != 0 {
		if screens := objc.ID(cls).Send(sel("screens")); screens != 0 && objc.Send[uintptr](screens, sel("count")) > 0 {
			sc := screens.Send(sel("objectAtIndex:"), uintptr(0))
			if s := sel("safeAreaInsets"); sc != 0 && objc.Send[bool](sc, sel("respondsToSelector:"), s) {
				return objc.Send[nsEdgeInsets](sc, s).Top > 0
			}
		}
	}
	d := mygo.Screen.PrimaryDisplay()
	return d.Bounds.Width > 0 && d.WorkArea.Y-d.Bounds.Y > 30
}

const (
	nsDraggingContextOutsideApplication, nsDraggingContextWithinApplication = 0, 1
	nsDragOperationNone, nsDragOperationCopy                                = 0, 1
	nsEventTypeLeftMouseDown, nsEventTypeLeftMouseDragged                   = 1, 6
)

type nsSize struct{ W, H float64 }

var (
	lineDragOnce             sync.Once
	lineDragReady            bool
	lineDragSourceClass      objc.Class
	lineDragSourcesMu        sync.Mutex
	lineDragSources          = map[objc.ID]func(uint){}
	msgLineSetDraggingFrame  func(objc.ID, objc.SEL, nsRect, objc.ID)
	msgLineLocationInWindow  func(objc.ID, objc.SEL) nsPoint
	msgLineConvertPtFromView func(objc.ID, objc.SEL, nsPoint, objc.ID) nsPoint
	msgLineImageSize         func(objc.ID, objc.SEL) nsSize
	msgLineSetImageSize      func(objc.ID, objc.SEL, nsSize)
	msgWinMouseOutside       func(objc.ID, objc.SEL) nsPoint
	msgSyntheticDragEvent    func(objc.ID, objc.SEL, uint64, nsPoint, uint64, float64, int64, objc.ID, int64, int64, float32) objc.ID
	msgLineRetain            objc.SEL
	msgLineRelease           objc.SEL
	msgLineAutorelease       objc.SEL
)

func initLineDragRuntime() {
	lineDragOnce.Do(func() {
		libObjc, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_NOW)
		if err != nil {
			return
		}
		msgSend, err := purego.Dlsym(libObjc, "objc_msgSend")
		if err != nil || msgSend == 0 {
			return
		}
		purego.RegisterFunc(&msgLineSetDraggingFrame, msgSend)
		purego.RegisterFunc(&msgLineLocationInWindow, msgSend)
		purego.RegisterFunc(&msgLineConvertPtFromView, msgSend)
		purego.RegisterFunc(&msgLineImageSize, msgSend)
		purego.RegisterFunc(&msgLineSetImageSize, msgSend)
		purego.RegisterFunc(&msgWinMouseOutside, msgSend)
		purego.RegisterFunc(&msgSyntheticDragEvent, msgSend)
		msgLineRetain, msgLineRelease, msgLineAutorelease = sel("retain"), sel("release"), sel("autorelease")
		superCls := objc.GetClass("NSObject")
		if superCls == 0 {
			return
		}
		var protos []*objc.Protocol
		if p := objc.GetProtocol("NSDraggingSource"); p != nil {
			protos = append(protos, p)
		}
		cls, err := objc.RegisterClass("AssetryLineDragSource", superCls, protos, nil, []objc.MethodDef{
			{Cmd: sel("draggingSession:sourceOperationMaskForDraggingContext:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID, ctx int) uint {
				return pick[uint](ctx == nsDraggingContextOutsideApplication || ctx == nsDraggingContextWithinApplication, nsDragOperationCopy, nsDragOperationNone)
			}},
			{Cmd: sel("draggingSession:endedAtPoint:operation:"), Fn: func(self objc.ID, _ objc.SEL, _ objc.ID, _ nsPoint, op uint) {
				cb := lockGet(&lineDragSourcesMu, func() func(uint) { fn := lineDragSources[self]; delete(lineDragSources, self); return fn })
				self.Send(msgLineAutorelease)
				when(cb != nil, func() { cb(op) })
			}},
		})
		if err != nil {
			if cls = objc.GetClass("AssetryLineDragSource"); cls == 0 {
				return
			}
		}
		lineDragSourceClass, lineDragReady = cls, true
	})
}
func beginTendederoDragActive() bool {
	return lockGet(&lineDragSourcesMu, func() bool { return len(lineDragSources) > 0 })
}
func beginTendederoFileDrag(w *mygo.Window, filePath, previewImgPath string, cardW, cardH float32, onEnd func(uint)) bool {
	if filePath == "" {
		return false
	}
	return beginNativeFilesDrag(w, []string{filePath}, previewImgPath, cardW, cardH, onEnd)
}
func beginNativeFilesDrag(w *mygo.Window, filePaths []string, previewImgPath string, cardW, cardH float32, onEnd func(uint)) (started bool) {
	defer func() {
		when(recover() != nil, func() { started = false })
	}()
	if w == nil || len(filePaths) == 0 {
		return false
	}
	validPaths := make([]string, 0, len(filePaths))
	seen := make(map[string]struct{}, len(filePaths))
	for _, p := range filePaths {
		if p == "" {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		validPaths = append(validPaths, p)
	}
	if len(validPaths) == 0 {
		return false
	}
	initLineDragRuntime()
	if !lineDragReady || lineDragSourceClass == 0 || w.NativeHandle() == 0 {
		return false
	}
	win := objc.ID(w.NativeHandle())
	view := win.Send(sel("contentView"))
	appCls, evCls, urlCls, dragItemCls, arrCls := objc.GetClass("NSApplication"), objc.GetClass("NSEvent"), objc.GetClass("NSURL"), objc.GetClass("NSDraggingItem"), objc.GetClass("NSMutableArray")
	if view == 0 || appCls == 0 || urlCls == 0 || dragItemCls == 0 || arrCls == 0 {
		return false
	}
	nsApp := objc.ID(appCls).Send(sel("sharedApplication"))
	if nsApp == 0 {
		return false
	}
	ev := nsApp.Send(sel("currentEvent"))
	evType := 0
	when(ev != 0, func() { evType = objc.Send[int](ev, sel("type")) })
	if ev == 0 || (evType != nsEventTypeLeftMouseDown && evType != nsEventTypeLeftMouseDragged) {
		if evCls == 0 {
			return false
		}
		if buttons := objc.Send[uint64](objc.ID(evCls), sel("pressedMouseButtons")); buttons&1 == 0 {
			return false
		}
		pt := msgWinMouseOutside(win, sel("mouseLocationOutsideOfEventStream"))
		winNum := objc.Send[int64](win, sel("windowNumber"))
		ev = msgSyntheticDragEvent(objc.ID(evCls), sel("mouseEventWithType:location:modifierFlags:timestamp:windowNumber:context:eventNumber:clickCount:pressure:"), uint64(nsEventTypeLeftMouseDragged), pt, 0, 0, winNum, 0, 0, 1, 1.0)
		if ev == 0 {
			return false
		}
	}
	dw, dh := float64(posOr(cardW, float32(140))), float64(posOr(cardH, float32(100)))
	var nsImg objc.ID
	ownsImg := false
	firstPath := validPaths[0]
	if cfFirst := cfStringFromGo(firstPath); cfFirst != 0 {
		defer cfRelease(cfFirst)
		if imgCls := objc.GetClass("NSImage"); imgCls != 0 {
			if cfImg := cfStringFromGo(firstNonEmpty(previewImgPath, firstPath)); cfImg != 0 {
				nsImg = objc.ID(imgCls).Send(sel("alloc")).Send(sel("initWithContentsOfFile:"), cfImg)
				cfRelease(cfImg)
			}
			if nsImg != 0 {
				ownsImg = true
				if orig := msgLineImageSize(nsImg, sel("size")); orig.W > 0 && orig.H > 0 {
					if scale := math.Min(dw/orig.W, dh/orig.H); scale > 0 {
						dw, dh = math.Max(32, math.Round(orig.W*scale)), math.Max(32, math.Round(orig.H*scale))
					}
				}
				msgLineSetImageSize(nsImg, sel("setSize:"), nsSize{dw, dh})
			} else if wsCls := objc.GetClass("NSWorkspace"); wsCls != 0 {
				if ws := objc.ID(wsCls).Send(sel("sharedWorkspace")); ws != 0 {
					if icon := ws.Send(sel("iconForFile:"), cfFirst); icon != 0 {
						nsImg, dw, dh = icon, 64, 64
						msgLineSetImageSize(nsImg, sel("setSize:"), nsSize{dw, dh})
					}
				}
			}
		}
	}
	if ownsImg {
		defer nsImg.Send(msgLineRelease)
	}
	viewPt := msgLineConvertPtFromView(view, sel("convertPoint:fromView:"), msgLineLocationInWindow(ev, sel("locationInWindow")), 0)
	items := objc.ID(arrCls).Send(sel("arrayWithCapacity:"), uintptr(len(validPaths)))
	if items == 0 {
		return false
	}
	for i, filePath := range validPaths {
		cfPath := cfStringFromGo(filePath)
		if cfPath == 0 {
			continue
		}
		fileURL := objc.ID(urlCls).Send(sel("fileURLWithPath:"), cfPath)
		cfRelease(cfPath)
		if fileURL == 0 {
			continue
		}
		dragItem := objc.ID(dragItemCls).Send(sel("alloc")).Send(sel("initWithPasteboardWriter:"), fileURL)
		if dragItem == 0 {
			continue
		}
		offset := float64(min(i, 4)) * 6
		msgLineSetDraggingFrame(dragItem, sel("setDraggingFrame:contents:"), nsRect{viewPt.X - dw/2 + offset, viewPt.Y - dh/2 + offset, dw, dh}, nsImg)
		items.Send(sel("addObject:"), dragItem)
		dragItem.Send(msgLineRelease)
	}
	if objc.Send[int](items, sel("count")) == 0 {
		return false
	}
	srcObj := objc.ID(lineDragSourceClass).Send(sel("alloc")).Send(sel("init"))
	if srcObj == 0 {
		return false
	}
	withLock(&lineDragSourcesMu, func() { lineDragSources[srcObj] = onEnd })
	session := view.Send(sel("beginDraggingSessionWithItems:event:source:"), items, ev, srcObj)
	if session == 0 {
		withLock(&lineDragSourcesMu, func() { delete(lineDragSources, srcObj) })
		srcObj.Send(msgLineRelease)
		return false
	}
	session.Send(sel("setAnimatesToStartingPositionsOnCancelOrFail:"), true)
	return true
}
