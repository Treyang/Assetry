//go:build !darwin || ios

package appui

import "github.com/egoist/mygo"

func applyNotchWindowTopmost(w *mygo.Window, bounds mygo.Rectangle) {
	if w != nil {
		w.SetBounds(bounds)
	}
}

func orderFrontClothesline(w *mygo.Window) {}

func applyOverlayWindowLevel(w *mygo.Window, level int, bounds mygo.Rectangle) {
	if w != nil {
		w.SetBounds(bounds)
	}
}

func orderFrontNonActivatingKey(w *mygo.Window) {}

func screenMetricsContainingPoint(x, y float32) (ScreenMetrics, bool) {
	return ScreenMetrics{}, false
}

func primaryDisplayHasPhysicalNotch() bool { return false }

func applyNoFullScreenBehavior(w *mygo.Window) {}

func applyMiniWindowBehavior(w *mygo.Window) {}

func primaryDisplayIsFullScreenSpace() bool { return false }

func missionControlIsOpen() bool { return false }

func systemIsDarkAppearance() bool { return false }

func notchReduceMotion() bool { return false }

func queryPointerAndDisplay() (mouseX, mouseY float32, buttons uint64, dragCount int64, metrics ScreenMetrics, ok bool) {
	return 0, 0, 0, 0, ScreenMetrics{}, false
}
