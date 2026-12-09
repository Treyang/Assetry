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

// 双槽池化迷你 WebView 浮窗（017 M3）：
//   - 受信槽只承载内置入口（assetry-app://app/#/mini/<entry>，复用 BindAs("Assetry")）；
//   - Untrusted 槽只承载插件 action.type=="mini" 入口（独立 Session/ContentRules/导航白名单/页面登记）；
// 两槽懒创建、绝不混用；隐藏 30s 导航 about:blank、5 分钟销毁；显示期间锁定挂线不自动收起。

const (
	miniSlotTrusted = "trusted"
	miniSlotPlugin  = "plugin"

	miniBlankAfter   = 30 * time.Second
	miniDestroyAfter = 5 * time.Minute
	miniDefaultW     = 360
	miniDefaultH     = 420
	miniMinW         = 240
	miniMinH         = 200
	miniMaxW         = 640
	miniMaxH         = 720
)

// miniSlotKindFor 按描述符来源选槽：builtin→受信槽，plugin→Untrusted 槽。
func miniSlotKindFor(desc plugin.NotchEntryDescriptor) string {
	if desc.Source == "builtin" {
		return miniSlotTrusted
	}
	return miniSlotPlugin
}

// miniRecycleDue 纯函数：由隐藏时长判断 blank / destroy 回收（便于无头单测）。
func miniRecycleDue(visible bool, hiddenSince, now time.Time) (blank bool, destroy bool) {
	if visible || hiddenSince.IsZero() {
		return false, false
	}
	elapsed := now.Sub(hiddenSince)
	return elapsed >= miniBlankAfter, elapsed >= miniDestroyAfter
}

// miniPopoverFrame 纯函数：浮窗落在锚点卡片正下方（间距 8pt），四周留 12pt 并钳制防屏边溢出。
func miniPopoverFrame(anchor miniAnchor, popW, popH, screenW, screenH float32) (float32, float32) {
	if screenW <= 0 {
		screenW = 1440
	}
	if screenH <= 0 {
		screenH = 900
	}
	x := anchor.X + anchor.W/2 - popW/2
	y := anchor.Y + anchor.H + 8
	const margin float32 = 12
	if x < margin {
		x = margin
	}
	if maxX := screenW - popW - margin; x > maxX {
		x = maxX
	}
	if x < margin {
		x = margin
	}
	if y < margin {
		y = margin
	}
	if maxY := screenH - popH - margin; y > maxY {
		y = maxY
	}
	if y < margin {
		y = margin
	}
	return x, y
}

func (a *AppController) miniWindowsReady() bool {
	return a != nil && a.appReady && !a.quitting
}

// miniAnyVisible 浮窗显示中（挂线锁定不自动收起判据）。
func (a *AppController) miniAnyVisible() bool {
	a.miniMu.Lock()
	defer a.miniMu.Unlock()
	return a.miniActiveSlot != ""
}

func (a *AppController) miniSlotVisible(slot string) bool {
	a.miniMu.Lock()
	defer a.miniMu.Unlock()
	if slot == miniSlotPlugin {
		return a.pluginMiniVisible
	}
	return a.trustedMiniVisible
}

// openTrustedMini 打开内置受信迷你浮窗（journal / quicknote / search）；同入口再次点击收起。
func (a *AppController) openTrustedMini(entry, descKey string, anchor miniAnchor) {
	a.miniMu.Lock()
	if a.miniActiveSlot == miniSlotTrusted && a.trustedMiniKey == descKey && a.trustedMiniVisible {
		a.miniMu.Unlock()
		a.closeMiniPopover(miniSlotTrusted)
		return
	}
	a.miniMu.Unlock()
	a.closeMiniPopover(miniSlotPlugin)
	if !a.miniWindowsReady() {
		a.miniMu.Lock()
		a.trustedMiniEntry, a.trustedMiniKey = entry, descKey
		a.trustedMiniTitle = miniTrustedTitle(entry)
		a.trustedMiniVisible = true
		a.trustedMiniHiddenSince = time.Time{}
		a.miniActiveSlot, a.miniAnchorKey = miniSlotTrusted, descKey
		a.bumpMiniGenLocked(miniSlotTrusted)
		a.miniMu.Unlock()
		return
	}
	win, wv := a.ensureTrustedMiniWindow(entry)
	if win == nil || wv == nil {
		a.setLineHint("迷你浮窗打开失败")
		a.invalidateNotch()
		return
	}
	a.miniMu.Lock()
	a.trustedMiniEntry, a.trustedMiniKey = entry, descKey
	a.trustedMiniTitle = miniTrustedTitle(entry)
	a.trustedMiniVisible = true
	a.trustedMiniHiddenSince = time.Time{}
	a.miniActiveSlot, a.miniAnchorKey = miniSlotTrusted, descKey
	a.bumpMiniGenLocked(miniSlotTrusted)
	a.miniMu.Unlock()
	a.placeMiniWindow(win, anchor, miniDefaultW, miniDefaultH)
	win.Show()
	a.emitMiniVisibility(miniSlotTrusted, true)
	a.invalidateNotch()
}

func miniTrustedTitle(entry string) string {
	switch entry {
	case "journal":
		return "今日日记"
	case "quicknote":
		return "快捷记录"
	case "search":
		return "迷你快搜"
	default:
		return "迷你浮窗"
	}
}

// openPluginMini 打开插件 Untrusted 迷你浮窗（首验 dev.assetry.quicknote:compose）。
func (a *AppController) openPluginMini(desc plugin.NotchEntryDescriptor, anchor miniAnchor) {
	slot := miniSlotKindFor(desc)
	if slot != miniSlotPlugin {
		return
	}
	a.miniMu.Lock()
	if a.miniActiveSlot == miniSlotPlugin && a.pluginMiniEntryKey == desc.Key && a.pluginMiniVisible {
		a.miniMu.Unlock()
		a.closeMiniPopover(miniSlotPlugin)
		return
	}
	a.miniMu.Unlock()
	a.closeMiniPopover(miniSlotTrusted)
	if !a.miniWindowsReady() {
		a.miniMu.Lock()
		a.pluginMiniPluginID, a.pluginMiniEntryKey, a.pluginMiniEntryID = desc.PluginID, desc.Key, desc.EntryID
		a.pluginMiniPage, a.pluginMiniTitle = desc.Action.Page, desc.Title
		a.pluginMiniVisible = true
		a.pluginMiniHiddenSince = time.Time{}
		a.miniActiveSlot, a.miniAnchorKey = miniSlotPlugin, desc.Key
		a.bumpMiniGenLocked(miniSlotPlugin)
		a.miniMu.Unlock()
		return
	}
	win, wv := a.ensurePluginMiniWindow(desc)
	if win == nil || wv == nil {
		a.setLineHint(fmt.Sprintf("快捷浮窗「%s」打开失败", desc.Title))
		a.invalidateNotch()
		return
	}
	a.miniMu.Lock()
	a.pluginMiniPluginID, a.pluginMiniEntryKey, a.pluginMiniEntryID = desc.PluginID, desc.Key, desc.EntryID
	a.pluginMiniPage, a.pluginMiniTitle = desc.Action.Page, desc.Title
	a.pluginMiniVisible = true
	a.pluginMiniHiddenSince = time.Time{}
	a.miniActiveSlot, a.miniAnchorKey = miniSlotPlugin, desc.Key
	a.bumpMiniGenLocked(miniSlotPlugin)
	a.miniMu.Unlock()
	w, h := clampMiniSize(desc.Action.Width, desc.Action.Height)
	a.placeMiniWindow(win, anchor, float32(w), float32(h))
	win.Show()
	a.emitMiniVisibility(miniSlotPlugin, true)
	a.invalidateNotch()
}

func clampMiniSize(w, h int) (int, int) {
	if w <= 0 {
		w = miniDefaultW
	}
	if h <= 0 {
		h = miniDefaultH
	}
	w = max(miniMinW, min(miniMaxW, w))
	h = max(miniMinH, min(miniMaxH, h))
	return w, h
}

func (a *AppController) placeMiniWindow(win *mygo.Window, anchor miniAnchor, popW, popH float32) {
	display := mygo.Screen.PrimaryDisplay()
	screenW := float32(display.Bounds.Width)
	screenH := float32(display.Bounds.Height)
	if popW > screenW-24 && screenW > 24 {
		popW = screenW - 24
	}
	if popH > screenH-24 && screenH > 24 {
		popH = screenH - 24
	}
	x, y := miniPopoverFrame(anchor, popW, popH, screenW, screenH)
	win.SetBounds(mygo.Rectangle{
		X:      display.Bounds.X + int(x),
		Y:      display.Bounds.Y + int(y),
		Width:  int(popW),
		Height: int(popH),
	})
	applyMiniWindowBehavior(win)
}

// closeMiniPopover 收起指定槽浮窗：先发 visibility:false（页面立即保存草稿）再隐藏，并启动回收计时。
func (a *AppController) closeMiniPopover(slot string) {
	now := a.pluginClock()
	a.emitMiniVisibility(slot, false)
	a.miniMu.Lock()
	var win *mygo.Window
	switch slot {
	case miniSlotPlugin:
		win = a.pluginMiniWin
		a.pluginMiniVisible = false
		a.pluginMiniHiddenSince = now
	case miniSlotTrusted:
		win = a.trustedMiniWin
		a.trustedMiniVisible = false
		a.trustedMiniHiddenSince = now
	default:
		a.miniMu.Unlock()
		return
	}
	if a.miniActiveSlot == slot {
		a.miniActiveSlot = ""
		a.miniAnchorKey = ""
	}
	gen := a.bumpMiniGenLocked(slot)
	a.scheduleMiniTimersLocked(gen, slot)
	a.miniMu.Unlock()
	if win != nil && !win.IsDestroyed() {
		win.Hide()
	}
	a.invalidateNotch()
}

// bumpMiniGenLocked 推进指定槽代次并停掉该槽自己的回收定时器（另一槽定时器不受影响）。
func (a *AppController) bumpMiniGenLocked(slot string) uint64 {
	stopSlotTimers := func(blankStop, destroyStop func()) {
		if blankStop != nil {
			blankStop()
		}
		if destroyStop != nil {
			destroyStop()
		}
	}
	switch slot {
	case miniSlotPlugin:
		a.pluginMiniGen++
		stopSlotTimers(a.pluginMiniBlankStop, a.pluginMiniDestroyStop)
		a.pluginMiniBlankStop, a.pluginMiniDestroyStop = nil, nil
		return a.pluginMiniGen
	default:
		a.trustedMiniGen++
		stopSlotTimers(a.trustedMiniBlankStop, a.trustedMiniDestroyStop)
		a.trustedMiniBlankStop, a.trustedMiniDestroyStop = nil, nil
		return a.trustedMiniGen
	}
}

func (a *AppController) miniSlotGenLocked(slot string) uint64 {
	if slot == miniSlotPlugin {
		return a.pluginMiniGen
	}
	return a.trustedMiniGen
}

// scheduleMiniTimersLocked 为刚隐藏的槽排 30s blank / 5min destroy 回收（须持 miniMu）。
func (a *AppController) scheduleMiniTimersLocked(gen uint64, slot string) {
	var hiddenSince time.Time
	var visible bool
	if slot == miniSlotPlugin {
		hiddenSince, visible = a.pluginMiniHiddenSince, a.pluginMiniVisible
	} else {
		hiddenSince, visible = a.trustedMiniHiddenSince, a.trustedMiniVisible
	}
	if visible || hiddenSince.IsZero() {
		return
	}
	now := a.pluginClock()
	blankDelay := maxDuration(0, miniBlankAfter-now.Sub(hiddenSince))
	destroyDelay := maxDuration(0, miniDestroyAfter-now.Sub(hiddenSince))
	stopBlank := a.afterPluginFunc(blankDelay, func() {
		a.dispatchPlugin(func() { a.miniTimerFired(gen, slot, false) })
	})
	stopDestroy := a.afterPluginFunc(destroyDelay, func() {
		a.dispatchPlugin(func() { a.miniTimerFired(gen, slot, true) })
	})
	if slot == miniSlotPlugin {
		a.pluginMiniBlankStop, a.pluginMiniDestroyStop = stopBlank, stopDestroy
	} else {
		a.trustedMiniBlankStop, a.trustedMiniDestroyStop = stopBlank, stopDestroy
	}
}

func maxDuration(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}

func (a *AppController) miniTimerFired(gen uint64, slot string, destroy bool) {
	a.miniMu.Lock()
	if gen != a.miniSlotGenLocked(slot) {
		a.miniMu.Unlock()
		return
	}
	var visible bool
	var hiddenSince time.Time
	if slot == miniSlotPlugin {
		visible, hiddenSince = a.pluginMiniVisible, a.pluginMiniHiddenSince
	} else {
		visible, hiddenSince = a.trustedMiniVisible, a.trustedMiniHiddenSince
	}
	blank, shouldDestroy := miniRecycleDue(visible, hiddenSince, a.pluginClock())
	if destroy {
		if shouldDestroy {
			wv, win := a.takeMiniSlotLocked(slot)
			a.miniMu.Unlock()
			a.destroyTakenMiniSlot(slot, wv, win)
			return
		}
		a.miniMu.Unlock()
		return
	}
	if blank {
		a.blankMiniSlotLocked(slot)
	}
	a.miniMu.Unlock()
}

func (a *AppController) blankMiniSlotLocked(slot string) {
	var wv *mygo.WebView
	if slot == miniSlotPlugin {
		wv = a.pluginMiniWV
		if wv == nil || a.pluginMiniLoadedURL == "about:blank" {
			return
		}
		a.pluginMiniLoadedURL = "about:blank"
	} else {
		wv = a.trustedMiniWV
		if wv == nil || a.trustedMiniLoadedURL == "about:blank" {
			return
		}
		a.trustedMiniLoadedURL = "about:blank"
	}
	if pg := wv.Page(); pg != nil {
		_ = pg.LoadURL("about:blank")
	}
}

// takeMiniSlotLocked 在 miniMu 持有期间取出指定槽窗口并清空字段（不销毁）：
// 调用方必须释放 miniMu 后再 destroyTakenMiniSlot——窗口 Destroy 可能同步触发 OnBlur，
// 持锁销毁会与 OnBlur 回调争抢 miniMu 形成死锁。
func (a *AppController) takeMiniSlotLocked(slot string) (wv *mygo.WebView, win *mygo.Window) {
	if slot == miniSlotPlugin {
		wv, win = a.pluginMiniWV, a.pluginMiniWin
		a.pluginMiniWV, a.pluginMiniWin = nil, nil
		a.pluginMiniLoadedURL, a.pluginMiniPluginID, a.pluginMiniEntryKey = "", "", ""
		a.pluginMiniEntryID, a.pluginMiniPage, a.pluginMiniTitle = "", "", ""
		a.pluginMiniVisible, a.pluginMiniHold = false, false
		a.pluginMiniHiddenSince = time.Time{}
		a.pluginMiniBlankStop, a.pluginMiniDestroyStop = nil, nil
	} else {
		wv, win = a.trustedMiniWV, a.trustedMiniWin
		a.trustedMiniWV, a.trustedMiniWin = nil, nil
		a.trustedMiniLoadedURL, a.trustedMiniEntry, a.trustedMiniKey = "", "", ""
		a.trustedMiniTitle = ""
		a.trustedMiniVisible, a.trustedMiniHold = false, false
		a.trustedMiniHiddenSince = time.Time{}
		a.trustedMiniBlankStop, a.trustedMiniDestroyStop = nil, nil
	}
	if a.miniActiveSlot == slot {
		a.miniActiveSlot = ""
		a.miniAnchorKey = ""
	}
	return wv, win
}

// destroyTakenMiniSlot 销毁已取出（字段已清空）的迷你窗口；必须在 miniMu 之外调用。
func (a *AppController) destroyTakenMiniSlot(slot string, wv *mygo.WebView, win *mygo.Window) {
	if slot == miniSlotPlugin && wv != nil {
		if pg := wv.Page(); pg != nil {
			a.ensurePluginPages().Unregister(pg)
		}
	}
	if wv != nil {
		wv.Destroy()
	}
	if win != nil {
		win.Destroy()
	}
}

// destroyPluginMiniSlot 库重绑时销毁插件槽（管理器已换发，旧页登记作废）。
func (a *AppController) destroyPluginMiniSlot() {
	a.closeMiniPopover(miniSlotPlugin)
	a.miniMu.Lock()
	wv, win := a.takeMiniSlotLocked(miniSlotPlugin)
	a.miniMu.Unlock()
	a.destroyTakenMiniSlot(miniSlotPlugin, wv, win)
}

// cleanupMiniPopovers 退出时统一回收双槽（停计时、销毁窗口），幂等。
func (a *AppController) cleanupMiniPopovers() {
	a.miniMu.Lock()
	a.bumpMiniGenLocked(miniSlotTrusted)
	a.bumpMiniGenLocked(miniSlotPlugin)
	trustedWV, trustedWin := a.takeMiniSlotLocked(miniSlotTrusted)
	pluginWV, pluginWin := a.takeMiniSlotLocked(miniSlotPlugin)
	a.miniMu.Unlock()
	a.destroyTakenMiniSlot(miniSlotTrusted, trustedWV, trustedWin)
	a.destroyTakenMiniSlot(miniSlotPlugin, pluginWV, pluginWin)
}

// toggleMiniHold 切换指定槽钉住（Hold）：钉住后失焦不自动收起。
func (a *AppController) toggleMiniHold(slot string) {
	a.miniMu.Lock()
	defer a.miniMu.Unlock()
	if slot == miniSlotPlugin {
		a.pluginMiniHold = !a.pluginMiniHold
	} else {
		a.trustedMiniHold = !a.trustedMiniHold
	}
}

// emitMiniVisibility 向迷你页送达可见性变化：收起前先发 false 让页面立即保存草稿。
func (a *AppController) emitMiniVisibility(slot string, visible bool) {
	a.miniMu.Lock()
	var wv *mygo.WebView
	entry := ""
	if slot == miniSlotPlugin {
		wv, entry = a.pluginMiniWV, a.pluginMiniEntryID
	} else {
		wv, entry = a.trustedMiniWV, a.trustedMiniEntry
	}
	a.miniMu.Unlock()
	if wv == nil || wv.IsDestroyed() {
		return
	}
	pg := wv.Page()
	if pg == nil {
		return
	}
	if slot == miniSlotPlugin {
		raw := marshalPluginNotify(map[string]any{"visible": visible})
		_ = pluginPageNotifyEvent.EmitPage(pg, pluginPageNotifyPayload{Name: "visibility", Payload: raw})
	}
	detail, err := json.Marshal(map[string]any{"visible": visible, "entry": entry})
	if err == nil {
		_, _ = pg.Eval("window.dispatchEvent(new CustomEvent('assetry:mini-visibility',{detail:" + string(detail) + "}))")
	}
}

// ---- 受信槽窗口 ----

func (a *AppController) ensureTrustedMiniWindow(entry string) (*mygo.Window, *mygo.WebView) {
	seg := strings.TrimSpace(entry)
	if seg == "" {
		seg = "journal"
	}
	targetURL := "assetry-app://app/#/mini/" + seg
	a.miniMu.Lock()
	if a.trustedMiniWin != nil && !a.trustedMiniWin.IsDestroyed() && a.trustedMiniWV != nil && !a.trustedMiniWV.IsDestroyed() {
		if a.trustedMiniLoadedURL != targetURL {
			if pg := a.trustedMiniWV.Page(); pg != nil {
				_ = pg.LoadURL(targetURL)
			}
			a.trustedMiniLoadedURL = targetURL
		}
		win, wv := a.trustedMiniWin, a.trustedMiniWV
		a.miniMu.Unlock()
		return win, wv
	}
	oldWV, oldWin := a.takeMiniSlotLocked(miniSlotTrusted)
	a.miniMu.Unlock()
	a.destroyTakenMiniSlot(miniSlotTrusted, oldWV, oldWin)

	win := mygo.NewWindow(mygo.WindowOptions{
		Title: "assetry 迷你浮窗", Width: miniDefaultW, Height: miniDefaultH,
		Frameless: true, Transparent: false, BackgroundColor: "#F7F5F0", CornerRadius: 14,
		Panel: true, AlwaysOnTop: true, DisableResize: true, DisableMove: true, Hidden: true,
		Content: ui.View(func(c *ui.Context) { a.renderMiniPopover(c, miniSlotTrusted) }),
	})
	applyMiniWindowBehavior(win)
	wv, err := win.NewWebView(mygo.WebViewOptions{URL: targetURL, BackgroundColor: "#F7F5F0"})
	if err != nil {
		log.Printf("assetry/mini: 创建受信迷你浮窗 WebView 失败: %v", err)
		win.Destroy()
		return nil, nil
	}
	a.miniMu.Lock()
	a.trustedMiniWin, a.trustedMiniWV, a.trustedMiniLoadedURL = win, wv, targetURL
	a.miniMu.Unlock()
	win.OnClose(func(e *mygo.CloseEvent) {
		if e != nil {
			e.PreventDefault()
		}
		a.dispatchPlugin(func() { a.closeMiniPopover(miniSlotTrusted) })
	})
	win.OnBlur(func() {
		a.miniMu.Lock()
		hold, visible := a.trustedMiniHold, a.trustedMiniVisible
		a.miniMu.Unlock()
		if visible && !hold {
			a.dispatchPlugin(func() { a.closeMiniPopover(miniSlotTrusted) })
		}
	})
	return win, wv
}

// ---- Untrusted 插件槽窗口 ----

func (a *AppController) ensurePluginMiniWindow(desc plugin.NotchEntryDescriptor) (*mygo.Window, *mygo.WebView) {
	pluginID := strings.TrimSpace(desc.PluginID)
	pageRel := strings.TrimSpace(desc.Action.Page)
	if pluginID == "" || pageRel == "" {
		return nil, nil
	}
	targetURL := plugin.PluginPageURL(pluginID, pageRel)
	a.miniMu.Lock()
	if a.pluginMiniWin != nil && !a.pluginMiniWin.IsDestroyed() && a.pluginMiniWV != nil && !a.pluginMiniWV.IsDestroyed() &&
		a.pluginMiniPluginID == pluginID && a.pluginMiniLoadedURL == targetURL {
		win, wv := a.pluginMiniWin, a.pluginMiniWV
		a.miniMu.Unlock()
		return win, wv
	}
	oldWV, oldWin := a.takeMiniSlotLocked(miniSlotPlugin)
	a.miniMu.Unlock()
	a.destroyTakenMiniSlot(miniSlotPlugin, oldWV, oldWin)

	w, h := clampMiniSize(desc.Action.Width, desc.Action.Height)
	win := mygo.NewWindow(mygo.WindowOptions{
		Title: "assetry 迷你浮窗", Width: w, Height: h,
		Frameless: true, Transparent: false, BackgroundColor: "#F7F5F0", CornerRadius: 14,
		Panel: true, AlwaysOnTop: true, DisableResize: true, DisableMove: true, Hidden: true,
		Content: ui.View(func(c *ui.Context) { a.renderMiniPopover(c, miniSlotPlugin) }),
	})
	applyMiniWindowBehavior(win)
	opts := mygo.WebViewOptions{
		URL:             targetURL,
		BackgroundColor: "#F7F5F0",
		Page:            mygo.PageOptions{Untrusted: true, Session: a.pluginSessionFor(pluginID)},
	}
	if rules := a.compiledPluginRules(); rules != nil {
		opts.Page.ContentRules = []*mygo.ContentRules{rules}
	}
	wv, err := win.NewWebView(opts)
	if err != nil {
		log.Printf("assetry/mini: 创建插件迷你浮窗 WebView 失败 (%s): %v", pluginID, err)
		win.Destroy()
		return nil, nil
	}
	if pg := wv.Page(); pg != nil {
		selfID := pluginID
		pg.OnWillNavigate(func(e *mygo.NavigateEvent) {
			if e != nil && !pluginNavAllowed(e.URL, selfID) {
				e.PreventDefault()
			}
		})
		pg.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions { return nil })
		pg.OnWillDownload(func(e *mygo.DownloadEvent) {
			if e != nil {
				e.PreventDefault()
			}
		})
		pg.SetPermissionHandler(func(req mygo.PermissionRequest) bool { return false })
		a.ensurePluginPages().Register(pg, plugin.PageContext{
			PluginID: pluginID, EntryID: desc.EntryID, Page: pageRel, Route: targetURL,
		})
	}
	a.miniMu.Lock()
	a.pluginMiniWin, a.pluginMiniWV, a.pluginMiniLoadedURL = win, wv, targetURL
	a.pluginMiniPluginID = pluginID
	a.miniMu.Unlock()
	win.OnClose(func(e *mygo.CloseEvent) {
		if e != nil {
			e.PreventDefault()
		}
		a.dispatchPlugin(func() { a.closeMiniPopover(miniSlotPlugin) })
	})
	win.OnBlur(func() {
		a.miniMu.Lock()
		hold, visible := a.pluginMiniHold, a.pluginMiniVisible
		a.miniMu.Unlock()
		if visible && !hold {
			a.dispatchPlugin(func() { a.closeMiniPopover(miniSlotPlugin) })
		}
	})
	return win, wv
}

// renderMiniPopover 迷你浮窗原生外框（标题条：钉住 / 在主窗打开 / 关闭） + WebView 主体。
func (a *AppController) renderMiniPopover(c *ui.Context, slot string) {
	a.miniMu.Lock()
	title := a.trustedMiniTitle
	hold := a.trustedMiniHold
	wv := a.trustedMiniWV
	pluginID, entryID := "", ""
	if slot == miniSlotPlugin {
		title, hold, wv = a.pluginMiniTitle, a.pluginMiniHold, a.pluginMiniWV
		pluginID, entryID = a.pluginMiniPluginID, a.pluginMiniEntryID
	}
	a.miniMu.Unlock()
	if title == "" {
		title = "迷你浮窗"
	}
	root := ui.Column(c.Key("mini-" + slot)).Fill().Background(ui.Hex("#F7F5F0"))
	if root.OverlayShortcut(0, ui.KeyEscape) {
		a.closeMiniPopover(slot)
		return
	}
	root.Children(func() {
		ui.Row(c.Key("mini-"+slot+"-bar")).FillWidth().Height(30).Padding(0, 8).Gap(6).AlignItems(ui.Center).Background(ui.Hex("#EFE9DC")).Children(func() {
			ui.Text(c, title).FontSize(11.5).Bold().TextColor(ui.Hex("#3B352A")).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
			ui.Box(c).Grow(1).MinWidth(0)
			a.renderMiniBarButton(c, "mini-"+slot+"-hold", map[bool]string{true: "已钉住", false: "钉住"}[hold], hold, func() {
				a.toggleMiniHold(slot)
				a.invalidateMiniWindow(slot)
			})
			a.renderMiniBarButton(c, "mini-"+slot+"-main", "在主窗打开", false, func() {
				if slot == miniSlotPlugin && pluginID != "" {
					(&pluginHostBackend{ctrl: a}).OpenSidebarPage(pluginID, entryID)
				} else {
					a.showVueMainWindow()
				}
			})
			a.renderMiniBarButton(c, "mini-"+slot+"-close", "关闭", false, func() { a.closeMiniPopover(slot) })
		})
		if wv != nil && !wv.IsDestroyed() {
			ui.WebView(c, wv).Fill()
		} else {
			ui.Box(c).Fill().Center().Children(func() {
				ui.Text(c, "迷你浮窗加载中…").FontSize(12).TextColor(ui.Hex("#8A8171"))
			})
		}
	})
}

func (a *AppController) renderMiniBarButton(c *ui.Context, key, label string, active bool, onClick func()) {
	bg := ui.Hex("#E4DAC4")
	if active {
		bg = ui.Hex("#C66142")
	}
	btn := ui.Box(c.Key(key)).Padding(3, 9).Radius(6).Shrink(0).Background(bg).Cursor(ui.CursorPointer)
	if btn.Clicked() {
		onClick()
	}
	fg := ui.Hex("#4A4234")
	if active {
		fg = ui.Hex("#FFFFFF")
	}
	btn.Children(func() { ui.Text(c, label).FontSize(10.5).Bold().TextColor(fg).NoWrap() })
}

func (a *AppController) invalidateMiniWindow(slot string) {
	a.miniMu.Lock()
	var win *mygo.Window
	if slot == miniSlotPlugin {
		win = a.pluginMiniWin
	} else {
		win = a.trustedMiniWin
	}
	a.miniMu.Unlock()
	if win != nil && !win.IsDestroyed() {
		win.Invalidate()
	}
}
