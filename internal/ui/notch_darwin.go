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
