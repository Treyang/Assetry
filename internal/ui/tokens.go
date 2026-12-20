package appui

import (
	"cmp"
	"math"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	NotchDropWidth, NotchDropHeight, NotchOrganizeWidth, NotchOrganizeHeight float32 = 420, 104, 520, 62
	MainWindowWidth, MainWindowHeight, MainWindowMinW, MainWindowMinH                = 1120, 740, 860, 560
)

var (
	ColorNotchBlack, ColorNotchCard, ColorNotchCardHov = ui.Hex("#1C1C1E"), ui.Hex("#2C2C2E"), ui.Hex("#3A3A3C")
	ColorNotchAccent, ColorNotchGreen, ColorNotchWarn  = ui.Hex("#DFA183"), ui.Hex("#4CA86B"), ui.Hex("#B86E1A")
	ColorNotchWhite                                    = ui.Hex("#F8F8FA")
)

func pick[T any](cond bool, a, b T) T {
	if cond {
		return a
	}
	return b
}
func when(cond bool, fn func()) {
	if cond {
		fn()
	}
}
func callIf(fn func()) {
	if fn != nil {
		fn()
	}
}
func withLock(mu *sync.Mutex, fn func()) { mu.Lock(); defer mu.Unlock(); fn() }
func lockGet[T any](mu *sync.Mutex, fn func() T) T {
	mu.Lock()
	defer mu.Unlock()
	return fn()
}
func posOr[T cmp.Ordered](v, fb T) T {
	var z T
	return pick(v > z, v, fb)
}
func clampOrd[T cmp.Ordered](v, lo, hi T) T { return max(lo, min(hi, v)) }
func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if t := strings.TrimSpace(s); t != "" {
			return t
		}
	}
	return ""
}
func winAlive(w *mygo.Window) bool { return w != nil && !w.IsDestroyed() }
func wvAlive(w *mygo.WebView) bool { return w != nil && !w.IsDestroyed() }
func rectFromLine(r LineRect) mygo.Rectangle {
	return mygo.Rectangle{X: int(math.Round(float64(r.X))), Y: int(math.Round(float64(r.Y))), Width: max(1, int(math.Round(float64(r.W)))), Height: max(1, int(math.Round(float64(r.H))))}
}
func newOverlayWindow(title string, r LineRect, view func(*ui.Context)) *mygo.Window {
	rc := rectFromLine(r)
	w := mygo.NewWindow(mygo.WindowOptions{Title: title, X: rc.X, Y: rc.Y, Width: rc.Width, Height: rc.Height, Frameless: true, Transparent: true, AlwaysOnTop: true, DisableResize: true, DisableMove: true, DisableShadow: true, Panel: true, Hidden: true, Content: ui.View(view)})
	w.SetVisibleOnAllWorkspaces(true)
	return w
}
