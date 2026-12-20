package appui

import (
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"assetry/internal/plugin"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	miniSlotTrusted, miniSlotPlugin        = "trusted", "plugin"
	miniBlankAfter, miniDestroyAfter       = 30 * time.Second, 5 * time.Minute
	miniDefaultW, miniDefaultH             = 360, 420
	miniMinW, miniMinH, miniMaxW, miniMaxH = 240, 200, 640, 720
)

var miniTrustedTitles = map[string]string{"journal": "今日日记", "quicknote": "快捷记录", "search": "迷你快搜"}

type miniSlotRefs struct {
	win                   **mygo.Window
	wv                    **mygo.WebView
	loadedURL, title      *string
	visible, hold         *bool
	hiddenSince           *time.Time
	gen                   *uint64
	blankStop, destroyStp *func()
}

func miniSlotKindFor(desc plugin.NotchEntryDescriptor) string {
	return pick(desc.Source == "builtin", miniSlotTrusted, miniSlotPlugin)
}
func miniRecycleDue(visible bool, hiddenSince, now time.Time) (bool, bool) {
	if visible || hiddenSince.IsZero() {
		return false, false
	}
	d := now.Sub(hiddenSince)
	return d >= miniBlankAfter, d >= miniDestroyAfter
}
func miniPopoverFrame(anchor miniAnchor, popW, popH, screenW, screenH float32) (float32, float32) {
	sw, sh := posOr(screenW, float32(1440)), posOr(screenH, float32(900))
	const m float32 = 12
	return max(m, min(anchor.X+anchor.W/2-popW/2, sw-popW-m)), max(m, min(anchor.Y+anchor.H+8, sh-popH-m))
}
func clampMiniSize(w, h int) (int, int) {
	return clampOrd(posOr(w, miniDefaultW), miniMinW, miniMaxW), clampOrd(posOr(h, miniDefaultH), miniMinH, miniMaxH)
}
func (a *AppController) miniRefsLocked(slot string) miniSlotRefs {
	if slot == miniSlotPlugin {
		return miniSlotRefs{&a.pluginMiniWin, &a.pluginMiniWV, &a.pluginMiniLoadedURL, &a.pluginMiniTitle, &a.pluginMiniVisible, &a.pluginMiniHold, &a.pluginMiniHiddenSince, &a.pluginMiniGen, &a.pluginMiniBlankStop, &a.pluginMiniDestroyStop}
	}
	return miniSlotRefs{&a.trustedMiniWin, &a.trustedMiniWV, &a.trustedMiniLoadedURL, &a.trustedMiniTitle, &a.trustedMiniVisible, &a.trustedMiniHold, &a.trustedMiniHiddenSince, &a.trustedMiniGen, &a.trustedMiniBlankStop, &a.trustedMiniDestroyStop}
}
func (a *AppController) miniWindowsReady() bool { return a != nil && a.appReady && !a.quitting }
func (a *AppController) miniAnyVisible() bool {
	return lockGet(&a.miniMu, func() bool { return a.miniActiveSlot != "" })
}
func (a *AppController) miniSlotVisible(slot string) bool {
	return lockGet(&a.miniMu, func() bool { return *a.miniRefsLocked(slot).visible })
}

func (a *AppController) openMiniSlot(slot, key string, anchor miniAnchor, popW, popH float32, failHint string, setFields func(), ensure func() (*mygo.Window, *mygo.WebView)) {
	if lockGet(&a.miniMu, func() bool {
		return a.miniActiveSlot == slot && a.miniAnchorKey == key && *a.miniRefsLocked(slot).visible
	}) {
		a.closeMiniPopover(slot)
		return
	}
	a.closeMiniPopover(pick(slot == miniSlotPlugin, miniSlotTrusted, miniSlotPlugin))
	activate := func() {
		withLock(&a.miniMu, func() {
			r := a.miniRefsLocked(slot)
			setFields()
			*r.visible, *r.hiddenSince, a.miniActiveSlot, a.miniAnchorKey = true, time.Time{}, slot, key
			a.bumpMiniGenLocked(slot)
		})
	}
	if !a.miniWindowsReady() {
		activate()
		return
	}
	win, wv := ensure()
	if win == nil || wv == nil {
		a.setLineHint(failHint)
		a.invalidateNotch()
		return
	}
	activate()
	a.placeMiniWindow(win, anchor, popW, popH)
	win.Show()
	a.emitMiniVisibility(slot, true)
	a.invalidateNotch()
}

func (a *AppController) openTrustedMini(entry, descKey string, anchor miniAnchor) {
	a.openMiniSlot(miniSlotTrusted, descKey, anchor, miniDefaultW, miniDefaultH, "迷你浮窗打开失败",
		func() {
			a.trustedMiniEntry, a.trustedMiniKey, a.trustedMiniTitle = entry, descKey, firstNonEmpty(miniTrustedTitles[entry], "迷你浮窗")
		},
		func() (*mygo.Window, *mygo.WebView) { return a.ensureTrustedMiniWindow(entry) })
}

func (a *AppController) openPluginMini(desc plugin.NotchEntryDescriptor, anchor miniAnchor) {
	if miniSlotKindFor(desc) != miniSlotPlugin {
		return
	}
	w, h := clampMiniSize(desc.Action.Width, desc.Action.Height)
	a.openMiniSlot(miniSlotPlugin, desc.Key, anchor, float32(w), float32(h), fmt.Sprintf("快捷浮窗「%s」打开失败", desc.Title),
		func() {
			a.pluginMiniPluginID, a.pluginMiniEntryKey, a.pluginMiniEntryID, a.pluginMiniPage, a.pluginMiniTitle = desc.PluginID, desc.Key, desc.EntryID, desc.Action.Page, desc.Title
		},
		func() (*mygo.Window, *mygo.WebView) { return a.ensurePluginMiniWindow(desc) })
}

func (a *AppController) placeMiniWindow(win *mygo.Window, anchor miniAnchor, popW, popH float32) {
	d := mygo.Screen.PrimaryDisplay()
	sw, sh := float32(d.Bounds.Width), float32(d.Bounds.Height)
	popW, popH = pick(sw > 24, min(popW, sw-24), popW), pick(sh > 24, min(popH, sh-24), popH)
	x, y := miniPopoverFrame(anchor, popW, popH, sw, sh)
	win.SetBounds(mygo.Rectangle{X: d.Bounds.X + int(x), Y: d.Bounds.Y + int(y), Width: int(popW), Height: int(popH)})
	applyMiniWindowBehavior(win)
}

func (a *AppController) closeMiniPopover(slot string) {
	if slot != miniSlotPlugin && slot != miniSlotTrusted {
		return
	}
	now := a.pluginClock()
	a.emitMiniVisibility(slot, false)
	win := lockGet(&a.miniMu, func() *mygo.Window {
		r := a.miniRefsLocked(slot)
		*r.visible, *r.hiddenSince = false, now
		when(a.miniActiveSlot == slot, func() { a.miniActiveSlot, a.miniAnchorKey = "", "" })
		a.scheduleMiniTimersLocked(a.bumpMiniGenLocked(slot), slot)
		return *r.win
	})
	when(winAlive(win), func() { win.Hide() })
	a.invalidateNotch()
}

func (a *AppController) bumpMiniGenLocked(slot string) uint64 {
	r := a.miniRefsLocked(slot)
	*r.gen++
	callIf(*r.blankStop)
	callIf(*r.destroyStp)
	*r.blankStop, *r.destroyStp = nil, nil
	return *r.gen
}

func (a *AppController) scheduleMiniTimersLocked(gen uint64, slot string) {
	r := a.miniRefsLocked(slot)
	when(!*r.visible && !r.hiddenSince.IsZero(), func() {
		el := a.pluginClock().Sub(*r.hiddenSince)
		*r.blankStop = a.afterPluginFunc(max(0, miniBlankAfter-el), func() { a.dispatchPlugin(func() { a.miniTimerFired(gen, slot, false) }) })
		*r.destroyStp = a.afterPluginFunc(max(0, miniDestroyAfter-el), func() { a.dispatchPlugin(func() { a.miniTimerFired(gen, slot, true) }) })
	})
}

func (a *AppController) miniTimerFired(gen uint64, slot string, destroy bool) {
	var (
		wv  *mygo.WebView
		win *mygo.Window
	)
	withLock(&a.miniMu, func() {
		r := a.miniRefsLocked(slot)
		if gen != *r.gen {
			return
		}
		blank, shouldDestroy := miniRecycleDue(*r.visible, *r.hiddenSince, a.pluginClock())
		if destroy {
			when(shouldDestroy, func() { wv, win = a.takeMiniSlotLocked(slot) })
		} else if blank && *r.wv != nil && *r.loadedURL != "about:blank" {
			*r.loadedURL = "about:blank"
			when((*r.wv).Page() != nil, func() { _ = (*r.wv).Page().LoadURL("about:blank") })
		}
	})
	when(wv != nil || win != nil, func() { a.destroyTakenMiniSlot(slot, wv, win) })
}

func (a *AppController) takeMiniSlotLocked(slot string) (*mygo.WebView, *mygo.Window) {
	r := a.miniRefsLocked(slot)
	wv, win := *r.wv, *r.win
	*r.wv, *r.win, *r.loadedURL, *r.title, *r.visible, *r.hold, *r.hiddenSince, *r.blankStop, *r.destroyStp = nil, nil, "", "", false, false, time.Time{}, nil, nil
	if slot == miniSlotPlugin {
		a.pluginMiniPluginID, a.pluginMiniEntryKey, a.pluginMiniEntryID, a.pluginMiniPage = "", "", "", ""
	} else {
		a.trustedMiniEntry, a.trustedMiniKey = "", ""
	}
	when(a.miniActiveSlot == slot, func() { a.miniActiveSlot, a.miniAnchorKey = "", "" })
	return wv, win
}

func (a *AppController) destroyTakenMiniSlot(slot string, wv *mygo.WebView, win *mygo.Window) {
	when(slot == miniSlotPlugin && wv != nil && wv.Page() != nil, func() { a.ensurePluginPages().Unregister(wv.Page()) })
	when(wv != nil, func() { wv.Destroy() })
	when(win != nil, func() { win.Destroy() })
}
func (a *AppController) destroyPluginMiniSlot() {
	a.closeMiniPopover(miniSlotPlugin)
	var (
		wv  *mygo.WebView
		win *mygo.Window
	)
	withLock(&a.miniMu, func() { wv, win = a.takeMiniSlotLocked(miniSlotPlugin) })
	a.destroyTakenMiniSlot(miniSlotPlugin, wv, win)
}
func (a *AppController) cleanupMiniPopovers() {
	var (
		tWV, pWV   *mygo.WebView
		tWin, pWin *mygo.Window
	)
	withLock(&a.miniMu, func() {
		a.bumpMiniGenLocked(miniSlotTrusted)
		a.bumpMiniGenLocked(miniSlotPlugin)
		tWV, tWin = a.takeMiniSlotLocked(miniSlotTrusted)
		pWV, pWin = a.takeMiniSlotLocked(miniSlotPlugin)
	})
	a.destroyTakenMiniSlot(miniSlotTrusted, tWV, tWin)
	a.destroyTakenMiniSlot(miniSlotPlugin, pWV, pWin)
}
func (a *AppController) toggleMiniHold(slot string) {
	withLock(&a.miniMu, func() { h := a.miniRefsLocked(slot).hold; *h = !*h })
}

func (a *AppController) emitMiniVisibility(slot string, visible bool) {
	var (
		wv    *mygo.WebView
		entry string
	)
	withLock(&a.miniMu, func() {
		wv, entry = *a.miniRefsLocked(slot).wv, pick(slot == miniSlotPlugin, a.pluginMiniEntryID, a.trustedMiniEntry)
	})
	if !wvAlive(wv) || wv.Page() == nil {
		return
	}
	pg := wv.Page()
	when(slot == miniSlotPlugin, func() {
		_ = pluginPageNotifyEvent.EmitPage(pg, pluginPageNotifyPayload{Name: "visibility", Payload: marshalPluginNotify(map[string]any{"visible": visible})})
	})
	if detail, err := json.Marshal(map[string]any{"visible": visible, "entry": entry}); err == nil {
		_, _ = pg.Eval("window.dispatchEvent(new CustomEvent('assetry:mini-visibility',{detail:" + string(detail) + "}))")
	}
}

func (a *AppController) ensureMiniWindow(slot, targetURL string, w, h int, reuseCheck func() bool, makeOpts func() mygo.WebViewOptions, onPage func(*mygo.Page)) (*mygo.Window, *mygo.WebView) {
	var (
		win, oldWin *mygo.Window
		wv, oldWV   *mygo.WebView
		reused      bool
	)
	withLock(&a.miniMu, func() {
		r := a.miniRefsLocked(slot)
		if winAlive(*r.win) && wvAlive(*r.wv) && reuseCheck() {
			when(*r.loadedURL != targetURL, func() {
				when((*r.wv).Page() != nil, func() { _ = (*r.wv).Page().LoadURL(targetURL) })
				*r.loadedURL = targetURL
			})
			win, wv, reused = *r.win, *r.wv, true
			return
		}
		oldWV, oldWin = a.takeMiniSlotLocked(slot)
	})
	if reused {
		return win, wv
	}
	a.destroyTakenMiniSlot(slot, oldWV, oldWin)
	win = mygo.NewWindow(mygo.WindowOptions{Title: "assetry 迷你浮窗", Width: w, Height: h, Frameless: true, BackgroundColor: "#F7F5F0", CornerRadius: 14, Panel: true, AlwaysOnTop: true, DisableResize: true, DisableMove: true, Hidden: true, Content: ui.View(func(c *ui.Context) { a.renderMiniPopover(c, slot) })})
	applyMiniWindowBehavior(win)
	var err error
	if wv, err = win.NewWebView(makeOpts()); err != nil {
		log.Printf("assetry/mini: 创建迷你浮窗 WebView 失败 (%s): %v", slot, err)
		win.Destroy()
		return nil, nil
	}
	when(onPage != nil && wv.Page() != nil, func() { onPage(wv.Page()) })
	withLock(&a.miniMu, func() { r := a.miniRefsLocked(slot); *r.win, *r.wv, *r.loadedURL = win, wv, targetURL })
	win.OnClose(func(e *mygo.CloseEvent) {
		when(e != nil, func() { e.PreventDefault() })
		a.dispatchPlugin(func() { a.closeMiniPopover(slot) })
	})
	win.OnBlur(func() {
		when(lockGet(&a.miniMu, func() bool { r := a.miniRefsLocked(slot); return *r.visible && !*r.hold }), func() { a.dispatchPlugin(func() { a.closeMiniPopover(slot) }) })
	})
	return win, wv
}

func (a *AppController) ensureTrustedMiniWindow(entry string) (*mygo.Window, *mygo.WebView) {
	u := "assetry-app://app/#/mini/" + firstNonEmpty(entry, "journal")
	return a.ensureMiniWindow(miniSlotTrusted, u, miniDefaultW, miniDefaultH, func() bool { return true },
		func() mygo.WebViewOptions { return mygo.WebViewOptions{URL: u, BackgroundColor: "#F7F5F0"} }, nil)
}

func (a *AppController) ensurePluginMiniWindow(desc plugin.NotchEntryDescriptor) (*mygo.Window, *mygo.WebView) {
	pid, pageRel := strings.TrimSpace(desc.PluginID), strings.TrimSpace(desc.Action.Page)
	if pid == "" || pageRel == "" {
		return nil, nil
	}
	u, w, h := plugin.PluginPageURL(pid, pageRel), 0, 0
	w, h = clampMiniSize(desc.Action.Width, desc.Action.Height)
	win, wv := a.ensureMiniWindow(miniSlotPlugin, u, w, h,
		func() bool { return a.pluginMiniPluginID == pid && a.pluginMiniLoadedURL == u },
		func() mygo.WebViewOptions {
			opts := mygo.WebViewOptions{URL: u, BackgroundColor: "#F7F5F0", Page: mygo.PageOptions{Untrusted: true, Session: a.pluginSessionFor(pid)}}
			if rules := a.compiledPluginRules(); rules != nil {
				opts.Page.ContentRules = []*mygo.ContentRules{rules}
			}
			return opts
		},
		func(pg *mygo.Page) {
			hardenPluginPage(pg, pid)
			a.ensurePluginPages().Register(pg, plugin.PageContext{PluginID: pid, EntryID: desc.EntryID, Page: pageRel, Route: u})
		})
	when(win != nil, func() { withLock(&a.miniMu, func() { a.pluginMiniPluginID = pid }) })
	return win, wv
}

func (a *AppController) renderMiniPopover(c *ui.Context, slot string) {
	var (
		title, pid, eid string
		hold            bool
		wv              *mygo.WebView
	)
	withLock(&a.miniMu, func() {
		r := a.miniRefsLocked(slot)
		title, hold, wv, pid, eid = *r.title, *r.hold, *r.wv, a.pluginMiniPluginID, a.pluginMiniEntryID
	})
	root := ui.Column(c.Key("mini-" + slot)).Fill().Background(ui.Hex("#F7F5F0"))
	if root.OverlayShortcut(0, ui.KeyEscape) {
		a.closeMiniPopover(slot)
		return
	}
	root.Children(func() {
		ui.Row(c.Key("mini-"+slot+"-bar")).FillWidth().Height(30).Padding(0, 8).Gap(6).AlignItems(ui.Center).Background(ui.Hex("#EFE9DC")).Children(func() {
			ui.Text(c, firstNonEmpty(title, "迷你浮窗")).FontSize(11.5).Bold().TextColor(ui.Hex("#3B352A")).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
			ui.Box(c).Grow(1).MinWidth(0)
			a.renderMiniBarButton(c, "mini-"+slot+"-hold", pick(hold, "已钉住", "钉住"), hold, func() { a.toggleMiniHold(slot); a.invalidateMiniWindow(slot) })
			a.renderMiniBarButton(c, "mini-"+slot+"-main", "在主窗打开", false, func() {
				if slot == miniSlotPlugin && pid != "" {
					(&pluginHostBackend{ctrl: a}).OpenSidebarPage(pid, eid)
				} else {
					a.showVueMainWindow()
				}
			})
			a.renderMiniBarButton(c, "mini-"+slot+"-close", "关闭", false, func() { a.closeMiniPopover(slot) })
		})
		if wvAlive(wv) {
			ui.WebView(c, wv).Fill()
		} else {
			ui.Box(c).Fill().Center().Children(func() { ui.Text(c, "迷你浮窗加载中…").FontSize(12).TextColor(ui.Hex("#8A8171")) })
		}
	})
}

func (a *AppController) renderMiniBarButton(c *ui.Context, key, label string, active bool, onClick func()) {
	btn := ui.Box(c.Key(key)).Padding(3, 9).Radius(6).Shrink(0).Background(pick(active, ui.Hex("#C66142"), ui.Hex("#E4DAC4"))).Cursor(ui.CursorPointer)
	when(btn.Clicked(), onClick)
	btn.Children(func() {
		ui.Text(c, label).FontSize(10.5).Bold().TextColor(pick(active, ui.Hex("#FFFFFF"), ui.Hex("#4A4234"))).NoWrap()
	})
}
func (a *AppController) invalidateMiniWindow(slot string) {
	win := lockGet(&a.miniMu, func() *mygo.Window { return *a.miniRefsLocked(slot).win })
	when(winAlive(win), func() { win.Invalidate() })
}
