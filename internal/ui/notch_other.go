//go:build !darwin || ios

package appui

import "github.com/egoist/mygo"

func applyNotchWindowTopmost(w *mygo.Window, bounds mygo.Rectangle) {
	if w != nil {
		w.SetBounds(bounds)
	}
}

func primaryDisplayHasPhysicalNotch() bool {
	return false
}

func applyNoFullScreenBehavior(w *mygo.Window) {}

func applyMiniWindowBehavior(w *mygo.Window) {}

func primaryDisplayIsFullScreenSpace() bool { return false }

func notchReduceMotion() bool { return false }
