//go:build !darwin || ios

package appui

import (
	"github.com/egoist/mygo"
)

func applyNotchWindowTopmost(w *mygo.Window, bounds mygo.Rectangle) {
	when(w != nil, func() { w.SetBounds(bounds) })
}
func applyOverlayWindowLevel(w *mygo.Window, _ int, bounds mygo.Rectangle) {
	applyNotchWindowTopmost(w, bounds)
}
func orderFrontClothesline(*mygo.Window)      {}
func orderFrontNonActivatingKey(*mygo.Window) {}
func applyNoFullScreenBehavior(*mygo.Window)  {}
func applyMiniWindowBehavior(*mygo.Window)    {}
func screenMetricsContainingPoint(float32, float32) (ScreenMetrics, bool) {
	return ScreenMetrics{}, false
}
func primaryDisplayHasPhysicalNotch() bool  { return false }
func primaryDisplayIsFullScreenSpace() bool { return false }
func missionControlIsOpen() bool            { return false }
func systemIsDarkAppearance() bool          { return false }
func notchReduceMotion() bool               { return false }
func queryPointerAndDisplay() (float32, float32, uint64, int64, ScreenMetrics, bool) {
	return 0, 0, 0, 0, ScreenMetrics{}, false
}
func beginTendederoDragActive() bool { return false }
func beginTendederoFileDrag(*mygo.Window, string, string, float32, float32, func(uint)) bool {
	return false
}
func beginNativeFilesDrag(*mygo.Window, []string, string, float32, float32, func(uint)) bool {
	return false
}
