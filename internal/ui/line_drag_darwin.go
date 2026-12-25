//go:build darwin && !ios

package appui

import (
	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo"
	"math"
	"sync"
)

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
func beginTendederoFileDrag(w *mygo.Window, filePath, previewImgPath string, cardW, cardH float32, onEnd func(uint)) (started bool) {
	defer func() {
		if recover() != nil {
			started = false
		}
	}()
	if w == nil || filePath == "" {
		return false
	}
	initLineDragRuntime()
	if !lineDragReady || lineDragSourceClass == 0 || w.NativeHandle() == 0 {
		return false
	}
	view := objc.ID(w.NativeHandle()).Send(sel("contentView"))
	appCls, urlCls, dragItemCls, arrCls := objc.GetClass("NSApplication"), objc.GetClass("NSURL"), objc.GetClass("NSDraggingItem"), objc.GetClass("NSArray")
	if view == 0 || appCls == 0 || urlCls == 0 || dragItemCls == 0 || arrCls == 0 {
		return false
	}
	nsApp := objc.ID(appCls).Send(sel("sharedApplication"))
	if nsApp == 0 {
		return false
	}
	ev := nsApp.Send(sel("currentEvent"))
	if ev == 0 {
		return false
	}
	if evType := objc.Send[int](ev, sel("type")); evType != nsEventTypeLeftMouseDown && evType != nsEventTypeLeftMouseDragged {
		return false
	}
	cfPath := cfStringFromGo(filePath)
	if cfPath == 0 {
		return false
	}
	defer cfRelease(cfPath)
	fileURL := objc.ID(urlCls).Send(sel("fileURLWithPath:"), cfPath)
	if fileURL == 0 {
		return false
	}
	dw, dh := float64(posOr(cardW, float32(140))), float64(posOr(cardH, float32(100)))
	var nsImg objc.ID
	if imgCls := objc.GetClass("NSImage"); imgCls != 0 {
		if cfImg := cfStringFromGo(firstNonEmpty(previewImgPath, filePath)); cfImg != 0 {
			nsImg = objc.ID(imgCls).Send(sel("alloc")).Send(sel("initWithContentsOfFile:"), cfImg)
			cfRelease(cfImg)
		}
		if nsImg != 0 {
			defer nsImg.Send(msgLineRelease)
			if orig := msgLineImageSize(nsImg, sel("size")); orig.W > 0 && orig.H > 0 {
				if scale := math.Min(dw/orig.W, dh/orig.H); scale > 0 {
					dw, dh = math.Max(32, math.Round(orig.W*scale)), math.Max(32, math.Round(orig.H*scale))
				}
			}
			msgLineSetImageSize(nsImg, sel("setSize:"), nsSize{dw, dh})
		} else if wsCls := objc.GetClass("NSWorkspace"); wsCls != 0 {
			if ws := objc.ID(wsCls).Send(sel("sharedWorkspace")); ws != 0 {
				if icon := ws.Send(sel("iconForFile:"), cfPath); icon != 0 {
					nsImg, dw, dh = icon, 64, 64
					msgLineSetImageSize(nsImg, sel("setSize:"), nsSize{dw, dh})
				}
			}
		}
	}
	viewPt := msgLineConvertPtFromView(view, sel("convertPoint:fromView:"), msgLineLocationInWindow(ev, sel("locationInWindow")), 0)
	dragItem := objc.ID(dragItemCls).Send(sel("alloc")).Send(sel("initWithPasteboardWriter:"), fileURL)
	if dragItem == 0 {
		return false
	}
	defer dragItem.Send(msgLineRelease)
	msgLineSetDraggingFrame(dragItem, sel("setDraggingFrame:contents:"), nsRect{viewPt.X - dw/2, viewPt.Y - dh/2, dw, dh}, nsImg)
	items := objc.ID(arrCls).Send(sel("arrayWithObject:"), dragItem)
	srcObj := objc.ID(lineDragSourceClass).Send(sel("alloc")).Send(sel("init"))
	if items == 0 || srcObj == 0 {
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
