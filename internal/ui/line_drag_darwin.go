//go:build darwin && !ios

package appui

import (
	"math"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo"
)

// 1:1 复刻 Tendedero GrabArea.swift 的原生 macOS 文件拖拽（NSDraggingSession + NSURL）：
// - 传入真实 [NSURL fileURLWithPath:] 作为 NSDraggingItem 的 pasteboardWriter，
//   自动向系统暴露 public.file-url + NSFilenamesPboardType + 真实文件 UTI，
//   确保 Finder、桌面、T3 Code、Chrome/Safari、微信/飞书/Slack/备忘录等任意应用与输入框 100% 识别；
// - sourceOperationMaskForDraggingContext 对应用外(0)返回 Copy(1) 保护库内原件，
//   对应用内(1)返回 None(0) 彻底杜绝挂线自吞变蓝框；
// - 拖拽未落到有效目标时 animatesToStartingPositionsOnCancelOrFail 丝滑飞回挂线卡片原位。

const (
	nsDraggingContextOutsideApplication = 0
	nsDragOperationNone                 = 0
	nsDragOperationCopy                 = 1
	nsEventTypeLeftMouseDown            = 1
	nsEventTypeLeftMouseDragged         = 6
)

type nsSize struct {
	W float64
	H float64
}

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
		msgLineRetain = objc.RegisterName("retain")
		msgLineRelease = objc.RegisterName("release")
		msgLineAutorelease = objc.RegisterName("autorelease")

		superCls := objc.GetClass("NSObject")
		if superCls == 0 {
			return
		}
		var protos []*objc.Protocol
		if p := objc.GetProtocol("NSDraggingSource"); p != nil {
			protos = append(protos, p)
		}
		cls, err := objc.RegisterClass(
			"AssetryLineDragSource",
			superCls,
			protos,
			nil,
			[]objc.MethodDef{
				{
					Cmd: objc.RegisterName("draggingSession:sourceOperationMaskForDraggingContext:"),
					Fn: func(self objc.ID, _ objc.SEL, _ objc.ID, ctx int) uint {
						// 对齐 Tendedero GrabView：仅允许拖到其他应用（Copy 副本不伤原件），应用内返回 None 绝不自吞。
						if ctx == nsDraggingContextOutsideApplication {
							return nsDragOperationCopy
						}
						return nsDragOperationNone
					},
				},
				{
					Cmd: objc.RegisterName("draggingSession:endedAtPoint:operation:"),
					Fn: func(self objc.ID, _ objc.SEL, _ objc.ID, _ nsPoint, op uint) {
						lineDragSourcesMu.Lock()
						cb := lineDragSources[self]
						delete(lineDragSources, self)
						lineDragSourcesMu.Unlock()
						// AppKit 仍在回调中使用 self，用 autorelease 延迟到本轮池末尾释放。
						self.Send(msgLineAutorelease)
						if cb != nil {
							cb(op)
						}
					},
				},
			},
		)
		if err != nil {
			if existing := objc.GetClass("AssetryLineDragSource"); existing != 0 {
				cls = existing
			} else {
				return
			}
		}
		lineDragSourceClass = cls
		lineDragReady = true
	})
}

// beginTendederoDragActive 返回当前是否正有原生 NSDraggingSession 处于活跃拖出中。
func beginTendederoDragActive() bool {
	lineDragSourcesMu.Lock()
	defer lineDragSourcesMu.Unlock()
	return len(lineDragSources) > 0
}

// beginTendederoFileDrag 在挂线窗口当前鼠标拖拽事件上直接启动原生 NSDraggingSession（NSURL 载体）。
func beginTendederoFileDrag(w *mygo.Window, filePath, previewImgPath string, cardW, cardH float32, onEnd func(op uint)) (started bool) {
	defer func() {
		if recover() != nil {
			started = false
		}
	}()
	if w == nil || filePath == "" {
		return false
	}
	initLineDragRuntime()
	if !lineDragReady || lineDragSourceClass == 0 {
		return false
	}
	winHandle := w.NativeHandle()
	if winHandle == 0 {
		return false
	}
	nsWin := objc.ID(winHandle)
	view := nsWin.Send(objc.RegisterName("contentView"))
	if view == 0 {
		return false
	}

	appCls := objc.GetClass("NSApplication")
	if appCls == 0 {
		return false
	}
	nsApp := objc.ID(appCls).Send(objc.RegisterName("sharedApplication"))
	if nsApp == 0 {
		return false
	}
	ev := nsApp.Send(objc.RegisterName("currentEvent"))
	if ev == 0 {
		return false
	}
	evType := objc.Send[int](ev, objc.RegisterName("type"))
	if evType != nsEventTypeLeftMouseDown && evType != nsEventTypeLeftMouseDragged {
		return false
	}

	// 1. 构造标准 NSURL（与 Tendedero NSDraggingItem(pasteboardWriter: url as NSURL) 完全一致）。
	cfPath := cfStringFromGo(filePath)
	if cfPath == 0 {
		return false
	}
	defer cfRelease(cfPath)
	urlCls := objc.GetClass("NSURL")
	if urlCls == 0 {
		return false
	}
	fileURL := objc.ID(urlCls).Send(objc.RegisterName("fileURLWithPath:"), cfPath)
	if fileURL == 0 {
		return false
	}

	// 2. 加载拖拽预览图，按原图宽高比等比缩放到卡片尺寸居中跟随指针。
	dw := float64(cardW)
	dh := float64(cardH)
	if dw <= 0 {
		dw = 140
	}
	if dh <= 0 {
		dh = 100
	}
	var nsImg objc.ID
	imgPath := previewImgPath
	if imgPath == "" {
		imgPath = filePath
	}
	if imgCls := objc.GetClass("NSImage"); imgCls != 0 {
		if cfImg := cfStringFromGo(imgPath); cfImg != 0 {
			allocImg := objc.ID(imgCls).Send(objc.RegisterName("alloc"))
			nsImg = allocImg.Send(objc.RegisterName("initWithContentsOfFile:"), cfImg)
			cfRelease(cfImg)
		}
		if nsImg != 0 {
			defer nsImg.Send(msgLineRelease)
			orig := msgLineImageSize(nsImg, objc.RegisterName("size"))
			if orig.W > 0 && orig.H > 0 {
				scale := math.Min(dw/orig.W, dh/orig.H)
				if scale > 0 {
					dw = math.Max(32, math.Round(orig.W*scale))
					dh = math.Max(32, math.Round(orig.H*scale))
				}
			}
			msgLineSetImageSize(nsImg, objc.RegisterName("setSize:"), nsSize{W: dw, H: dh})
		} else if wsCls := objc.GetClass("NSWorkspace"); wsCls != 0 {
			// 无图片预览（如录屏未生成缩略图）时回退系统文件图标，保证拖拽跟随图始终可见。
			if ws := objc.ID(wsCls).Send(objc.RegisterName("sharedWorkspace")); ws != 0 {
				if icon := ws.Send(objc.RegisterName("iconForFile:"), cfPath); icon != 0 {
					nsImg = icon
					dw, dh = 64, 64
					msgLineSetImageSize(nsImg, objc.RegisterName("setSize:"), nsSize{W: dw, H: dh})
				}
			}
		}
	}

	// 3. 计算拖拽预览在 contentView（flipped 顶左坐标）中的居中帧。
	winPt := msgLineLocationInWindow(ev, objc.RegisterName("locationInWindow"))
	viewPt := msgLineConvertPtFromView(view, objc.RegisterName("convertPoint:fromView:"), winPt, 0)
	dragFrame := nsRect{
		X: viewPt.X - dw/2,
		Y: viewPt.Y - dh/2,
		W: dw,
		H: dh,
	}

	// 4. 创建 NSDraggingItem + NSDraggingSource 并拉起原生拖拽会话。
	dragItemCls := objc.GetClass("NSDraggingItem")
	arrCls := objc.GetClass("NSArray")
	if dragItemCls == 0 || arrCls == 0 {
		return false
	}
	dragItem := objc.ID(dragItemCls).Send(objc.RegisterName("alloc")).
		Send(objc.RegisterName("initWithPasteboardWriter:"), fileURL)
	if dragItem == 0 {
		return false
	}
	defer dragItem.Send(msgLineRelease)
	msgLineSetDraggingFrame(dragItem, objc.RegisterName("setDraggingFrame:contents:"), dragFrame, nsImg)

	items := objc.ID(arrCls).Send(objc.RegisterName("arrayWithObject:"), dragItem)
	if items == 0 {
		return false
	}

	srcObj := objc.ID(lineDragSourceClass).Send(objc.RegisterName("alloc")).Send(objc.RegisterName("init"))
	if srcObj == 0 {
		return false
	}
	lineDragSourcesMu.Lock()
	lineDragSources[srcObj] = onEnd
	lineDragSourcesMu.Unlock()

	session := view.Send(objc.RegisterName("beginDraggingSessionWithItems:event:source:"), items, ev, srcObj)
	if session == 0 {
		lineDragSourcesMu.Lock()
		delete(lineDragSources, srcObj)
		lineDragSourcesMu.Unlock()
		srcObj.Send(msgLineRelease)
		return false
	}
	session.Send(objc.RegisterName("setAnimatesToStartingPositionsOnCancelOrFail:"), true)
	return true
}
