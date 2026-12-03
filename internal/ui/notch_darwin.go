//go:build darwin && !ios

package appui

import (
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo"
)

// 对齐 Refto 实测刘海层（layer 27）与纯无标题栏非激活面板掩码：
// 清掉隐藏的 titled 位后，AppKit 允许面板直接压盖系统菜单栏贴齐屏幕最顶边 y=0。
const (
	nsNotchOverlayLevel                 = 27
	nsWindowStyleMaskNonactivatingPanel = 1 << 7
)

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
