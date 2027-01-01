package appui

import (
	"assetry/internal/core"
	"assetry/internal/core/model"
	"assetry/internal/plugin"
	"encoding/json"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"log"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

type organizeEditorMode int

const (
	organizeEditorNone organizeEditorMode = iota
	organizeEditorTag
	organizeEditorNote
)

var notchDropOpts = transfer.DropOptions{Formats: []transfer.Format{transfer.FileList, transfer.URIList, transfer.Text}, Operations: transfer.Copy | transfer.Move}

func (a *AppController) startClotheslineTracker() {
	if a == nil || !a.appReady || a.quitting {
		return
	}
	stop := lockGet(&a.lineTickMu, func() chan struct{} {
		if a.lineTickStop != nil {
			return nil
		}
		a.lineTickStop = make(chan struct{})
		return a.lineTickStop
	})
	if stop == nil {
		return
	}
	var inFlight atomic.Bool
	go func() {
		ticker := time.NewTicker(33 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				if a.quittingAtomic.Load() {
					return
				}
				if inFlight.CompareAndSwap(false, true) {
					mygo.RunOnMain(func() { defer inFlight.Store(false); when(!a.quitting, a.tickClothesline) })
				}
			}
		}
	}()
}
func (a *AppController) stopClotheslineTracker() {
	when(a != nil, func() {
		if stop := lockGet(&a.lineTickMu, func() chan struct{} { s := a.lineTickStop; a.lineTickStop = nil; return s }); stop != nil {
			close(stop)
		}
	})
}
func (a *AppController) tickClothesline() {
	a.ensurePrefs()
	if !a.prefs.Notch.Enabled && (!winAlive(a.vueWin) || !a.vueWin.IsVisible()) {
		return
	}
	mx, my, buttons, dragCount, metrics, ok := queryPointerAndDisplay()
	// 与主窗 CSS 的两段独立栏保持一致。按住时不切换，避免打断拖动。
	if w := a.vueWin; ok && buttons == 0 && winAlive(w) && w.IsVisible() {
		b := w.Bounds()
		x, y := mx-float32(b.X), my-float32(b.Y)
		const edge = 50
		ignore := x >= 0 && x < edge && y >= 0 && y < float32(b.Height) &&
			(x >= 44 || (y >= float32(b.Height-100) && y < float32(b.Height-92)))
		if ignore != w.IgnoresMouseEvents() {
			w.SetIgnoreMouseEvents(ignore)
		}
	}
	if !a.prefs.Notch.Enabled || !winAlive(a.notchWin) {
		return
	}
	if !ok {
		return
	}
	now := time.Now()
	a.lineLastMetrics = metrics
	hits := lockGet(&a.lineHitRectsMu, func() []LineRect { return append([]LineRect(nil), a.lineHitRects...) })
	panelRect := pick(a.linePanelW > 0, LineRect{a.linePanelOriginX, a.linePanelOriginY, a.linePanelW, a.linePanelH}, LineRect{metrics.VisibleFrame.X, metrics.VisibleFrame.Y, metrics.VisibleFrame.W, max(float32(210), a.linePanelH)})
	blocked := primaryDisplayIsFullScreenSpace() || missionControlIsOpen()
	busy := a.miniAnyVisible() || a.linePreview.open || a.organizeEditor != organizeEditorNone || a.lineDragActive || (a.view != nil && a.view.NotchState.Kind == NotchOrganizeToast)
	currentlyDrop := a.view != nil && a.view.NotchState.Kind == NotchDropTarget
	act := a.lineReveal.Tick(RevealTickInput{Now: now, MouseX: mx, MouseY: my, Buttons: buttons, DragPasteboardCount: dragCount, Metrics: metrics, PanelRect: panelRect, HitRects: hits, HoverExpandEnabled: a.prefs.Notch.HoverExpand, HoverDelay: time.Duration(max(0, a.prefs.Notch.HoverDelayMs)) * time.Millisecond, HasVisibleContent: a.hasLineVisibleContent(), BlockedBySystem: blocked, BusyExternal: busy, CurrentlyRevealed: a.lineRevealed, CurrentlyDropTarget: currentlyDrop, LineDraggingOut: a.lineDragActive})
	if act.EnterDrop {
		a.enterClotheslineDropTarget(metrics)
		return
	}
	when(act.LeaveDrop, a.leaveClotheslineDropTarget)
	if act.Reveal {
		a.revealClotheslineOnMetrics(metrics, false, 0)
		return
	}
	if act.Retract {
		a.retractClothesline()
		return
	}
	when(act.CloseGaps, a.closeLineGaps)
	when(a.lineRevealed || currentlyDrop, func() {
		when(a.notchWin.IgnoresMouseEvents() != act.IgnoreMouse, func() { a.notchWin.SetIgnoreMouseEvents(act.IgnoreMouse) })
		a.maybeTriggerBreeze(now)
	})
}
func (a *AppController) maybeTriggerBreeze(now time.Time) {
	if !a.lineRevealed || notchReduceMotion() {
		return
	}
	if a.lineLastGustAt.IsZero() {
		a.lineLastGustAt, a.lineNextGustAfter = now, 4500*time.Millisecond
		return
	}
	if now.Sub(a.lineLastGustAt) < a.lineNextGustAfter {
		return
	}
	a.lineLastGustAt, a.lineNextGustAfter = now, 5*time.Second+time.Duration((now.UnixNano()>>8)%3000)*time.Millisecond
	idx := 0
	for _, pl := range a.buildLineLayout(posOr(a.lineScreenW, float32(1440))).Placements {
		if pl.Kind == LineTileOverflow || pl.Falling {
			continue
		}
		deg := 1.8 + float64((now.UnixNano()+int64(idx*37))%150)/100.0
		deg = pick((idx+int(now.Unix()))%2 == 1, -deg, deg)
		a.nudgeLineCard(pl.Key, deg, now.Add(time.Duration(min(350, idx*45))*time.Millisecond))
		idx++
	}
	when(winAlive(a.notchWin), func() { a.notchWin.Invalidate() })
}
func (a *AppController) enterClotheslineDropTarget(metrics ScreenMetrics) {
	when(a.view != nil, func() { a.view.EnterNotchDropTarget(a.store) })
	a.lineRetractHideGen++
	a.lineRevealed, a.lineRevealChangedAt = true, time.Now()
	a.placeClotheslineOnMetrics(metrics)
	when(winAlive(a.notchWin), func() {
		a.notchWin.SetIgnoreMouseEvents(false)
		a.notchWin.ShowInactive()
		orderFrontClothesline(a.notchWin)
		a.notchWin.Invalidate()
	})
	a.refreshTrayMenu()
}
func (a *AppController) leaveClotheslineDropTarget() {
	if a.view != nil && a.view.NotchState.Kind == NotchDropTarget {
		a.view.ExitNotchDropTarget()
		if a.view.NotchState.Kind == NotchCollapsed {
			a.retractClothesline()
		} else {
			a.syncNotchWindowBounds()
			a.invalidateNotch()
		}
	}
}
func (a *AppController) revealClotheslineOnMetrics(metrics ScreenMetrics, pinned bool, peekFor time.Duration) {
	a.ensurePrefs()
	if !a.prefs.Notch.Enabled {
		return
	}
	now := time.Now()
	a.lineRetractHideGen++
	when(pinned, a.lineReveal.MarkOpenedOnPurpose)
	when(peekFor > 0, func() { a.lineReveal.MarkPeek(now, peekFor) })
	wasRevealed := a.lineRevealed
	a.lineRevealed = true
	when(!wasRevealed, func() {
		a.lineRevealChangedAt, a.lineScroll.X, a.lineLastGustAt, a.lineNextGustAfter = now, 0, now, 4200*time.Millisecond
	})
	when(a.view != nil && a.view.NotchState.Kind == NotchCollapsed, func() { a.view.ExpandNotch(a.store) })
	a.placeClotheslineOnMetrics(metrics)
	when(winAlive(a.notchWin), func() { a.notchWin.ShowInactive(); orderFrontClothesline(a.notchWin); a.notchWin.Invalidate() })
	a.refreshTrayMenu()
}
func (a *AppController) currentScreenMetrics() ScreenMetrics {
	if a.lineLastMetrics.Bounds.W > 0 {
		return a.lineLastMetrics
	}
	if _, _, _, _, m, ok := queryPointerAndDisplay(); ok {
		return m
	}
	return a.fallbackScreenMetrics()
}
func (a *AppController) revealClothesline(pinned bool, peekFor time.Duration) {
	_, _, _, _, m, ok := queryPointerAndDisplay()
	a.revealClotheslineOnMetrics(pick(ok, m, a.fallbackScreenMetrics()), pinned, peekFor)
}
func (a *AppController) peekClothesline(d time.Duration) {
	a.revealClothesline(false, posOr(d, linePeekDuration))
}
func (a *AppController) retractClothesline() {
	if !a.lineRevealed && (a.view == nil || a.view.NotchState.Kind == NotchCollapsed) {
		return
	}
	a.lineRevealed, a.lineRevealChangedAt, a.organizeEditor = false, time.Now(), organizeEditorNone
	a.lineReveal.ResetRetracted()
	when(a.view != nil, func() { a.view.IsNotchPinned = false; a.view.CollapseNotchIfUnpinned() })
	a.closeMiniPopover(miniSlotTrusted)
	a.closeMiniPopover(miniSlotPlugin)
	when(winAlive(a.notchWin), func() { a.notchWin.SetIgnoreMouseEvents(true); a.notchWin.Invalidate() })
	a.refreshTrayMenu()
	a.lineRetractHideGen++
	gen := a.lineRetractHideGen
	if notchReduceMotion() {
		when(winAlive(a.notchWin) && !a.lineRevealed, func() { a.notchWin.Hide() })
		return
	}
	time.AfterFunc(260*time.Millisecond, func() {
		mygo.RunOnMain(func() {
			when(!a.quitting && !a.lineRevealed && gen == a.lineRetractHideGen && winAlive(a.notchWin), func() { a.notchWin.Hide() })
		})
	})
}
func (a *AppController) fallbackScreenMetrics() ScreenMetrics {
	d := mygo.Screen.PrimaryDisplay()
	bw, bh := posOr(float32(d.Bounds.Width), float32(1440)), posOr(float32(d.Bounds.Height), float32(900))
	visY, visW, visH := float32(d.WorkArea.Y), posOr(float32(d.WorkArea.Width), bw), posOr(float32(d.WorkArea.Height), bh-25)
	barH := visY - float32(d.Bounds.Y)
	when(barH < 1, func() { barH, visY = 25, float32(d.Bounds.Y)+25 })
	bx, by := float32(d.Bounds.X), float32(d.Bounds.Y)
	return ScreenMetrics{Bounds: LineRect{bx, by, bw, bh}, VisibleFrame: LineRect{bx, visY, visW, visH}, MenuBar: LineRect{bx, by, bw, barH}}
}
func (a *AppController) placeClotheslineOnMetrics(metrics ScreenMetrics) {
	a.lineScreenW = posOr(metrics.VisibleFrame.W, float32(1440))
	w, h, _ := a.lineExpandedWindowSize(a.lineScreenW)
	a.linePanelOriginX, a.linePanelOriginY, a.linePanelW, a.linePanelH = metrics.VisibleFrame.X, metrics.VisibleFrame.Y, float32(w), float32(h)
	when(winAlive(a.notchWin), func() {
		applyNotchWindowTopmost(a.notchWin, rectFromLine(LineRect{metrics.VisibleFrame.X, metrics.VisibleFrame.Y, float32(w), float32(h)}))
	})
}
func (a *AppController) renderNotchView(c *ui.Context) {
	dark := systemIsDarkAppearance()
	c.SetTheme(pick(dark, darkTheme, lightTheme)())
	c.Root().Background(ui.Transparent)
	a.lineFrameActionKey = ""
	when(c.Shortcut(ui.Cmd, ui.KeyZ) && a.organizeEditor == organizeEditorNone, a.undoLineDelete)
	panelH, reduce, slideY := posOr(a.linePanelH, TileSizeM.PanelHeight()), notchReduceMotion(), float32(0)
	if !reduce {
		var prog float32
		if a.lineRevealed {
			prog = c.Root().Spring("line-slide", 1, ui.SpringOptions{Duration: 420 * time.Millisecond, Bounce: 0.18})
		} else {
			prog = c.Root().AnimateWith("line-slide", 0, 220*time.Millisecond, ui.EaseIn)
		}
		slideY = -(1 - prog) * (panelH + 12)
	} else if !a.lineRevealed {
		return
	}
	root := ui.Box(c.Key("line-root")).Fill().Background(ui.Transparent)
	when(slideY != 0, func() { root.Translate(0, slideY) })
	if !a.lineDragActive {
		if _, over := ui.DataDragOver(root, notchDropOpts); over && a.view != nil && a.view.NotchState.Kind != NotchDropTarget {
			a.view.EnterNotchDropTarget(a.store)
			a.syncNotchWindowBounds()
		}
		if drop, ok := ui.DropData(root, notchDropOpts); ok {
			a.handleDropTransfer(drop, true)
		}
	}
	var frameHits []LineRect
	root.Children(func() {
		kind := NotchExpanded
		when(a.view != nil, func() { kind = a.view.NotchState.Kind })
		switch kind {
		case NotchDropTarget:
			a.renderGlassDropTargetBar(c, dark, &frameHits)
		case NotchOrganizeToast:
			a.renderGlassOrganizeToast(c, dark, a.renderTendederoLineCanvas(c, dark, &frameHits), &frameHits)
		default:
			when(a.lineRevealed || slideY > -(panelH+10), func() {
				bottom := a.renderTendederoLineCanvas(c, dark, &frameHits)
				when(a.view != nil && a.view.IngestBusy, func() { a.renderGlassIngestBusyCapsule(c, dark, bottom, &frameHits) })
			})
		}
	})
	withLock(&a.lineHitRectsMu, func() { a.lineHitRects = frameHits })
}
func (a *AppController) renderGlassDropTargetBar(c *ui.Context, dark bool, hits *[]LineRect) {
	x, y := (posOr(a.lineScreenW, float32(1440))-NotchDropWidth)/2, float32(14)
	*hits = append(*hits, LineRect{x, y, NotchDropWidth, NotchDropHeight})
	fg, sub := glassTextColors(dark)
	ui.Box(c.Key("glass-drop-bar")).Absolute().Left(x).Top(y).Size(NotchDropWidth, NotchDropHeight).Radius(20).Padding(10).Material(glass.Glass{Native: true}).BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.22)).Children(func() {
		ui.Column(c).Fill().Center().Gap(6).Radius(14).Background(ColorNotchAccent.Alpha(0.10)).Border(1.5, ColorNotchAccent.Alpha(0.85)).BorderStyle(ui.BorderDashed).Children(func() {
			ui.Text(c, fmt.Sprintf("松开即可保存到「%s」", a.store.LibraryDisplayName())).FontSize(13.5).Bold().TextColor(fg)
			ui.Text(c, "支持截图、图片、文件、网址和文字").FontSize(11).TextColor(sub)
		})
	})
}
func (a *AppController) renderGlassOrganizeToast(c *ui.Context, dark bool, topY float32, hits *[]LineRect) {
	item, itemID := a.view.ActiveOrganizeItem(a.store), a.view.NotchState.OrganizeItemID
	w, h := NotchOrganizeWidth, pick(a.organizeEditor != organizeEditorNone, float32(104), NotchOrganizeHeight)
	x, y := (posOr(a.lineScreenW, float32(1440))-w)/2, topY+8
	*hits = append(*hits, LineRect{x, y, w, h})
	fg, sub := glassTextColors(dark)
	ui.Column(c.Key("glass-organize")).Absolute().Left(x).Top(y).Size(w, h).Padding(10, 14).Gap(8).Radius(18).Material(glass.Glass{Native: true}).BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).Shadow(0, 8, 20, 0, ui.RGBA(0, 0, 0, 0.20)).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			when(item != nil, func() { drawNotchThumb(c, a.bitmaps, *item, 38, 38).Radius(8) })
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				title := "新素材"
				if item != nil {
					if g, ok := a.store.GroupForItem(item.ID); ok {
						title = model.DisplayTitleForGroup(g)
					} else {
						title = item.Title
					}
				}
				ui.Text(c, "✓ 已保存："+title).FontSize(12).Bold().TextColor(fg).SingleLine().Ellipsis("…")
				if a.view.IngestBusy {
					a.renderIngestBusyInline(c, dark, "glass-org-ingest")
				} else {
					hint := "可顺手加标签或备注"
					when(item != nil && len(item.Tags) > 0, func() { hint = "#" + strings.Join(item.Tags, "  #") })
					ui.Text(c, hint).FontSize(10.5).TextColor(sub).SingleLine().Ellipsis("…")
				}
			})
			toggle := func(mode organizeEditorMode, init func()) {
				if a.organizeEditor == mode {
					a.organizeEditor = organizeEditorNone
				} else {
					init()
					a.organizeEditor = mode
					when(a.notchWin != nil, func() { a.notchWin.Focus() })
				}
				a.syncNotchWindowBounds()
			}
			a.renderOrganizeChip(c, dark, "tag", "标签", a.organizeEditor == organizeEditorTag, func() { toggle(organizeEditorTag, func() { a.organizeTagDraft = "" }) })
			a.renderOrganizeChip(c, dark, "note", "备注", a.organizeEditor == organizeEditorNote, func() {
				toggle(organizeEditorNote, func() { when(item != nil, func() { a.organizeNoteDraft = item.Note }) })
			})
			a.renderOrganizeChip(c, dark, "open", "打开", false, func() { a.view.SelectedItemID = itemID; a.openVueItem(itemID) })
			a.renderOrganizeChip(c, dark, "undo", "撤回", false, func() { a.undoJustCaptured(itemID) })
			doneBtn := ui.Box(c.Key("org-done")).Size(24, 24).Radius(12).Background(ColorNotchGreen).Center().Cursor(ui.CursorPointer)
			when(doneBtn.Clicked(), func() {
				a.organizeEditor = organizeEditorNone
				a.view.DismissOrganizeToast()
				a.syncNotchWindowBounds()
				a.invalidateNotch()
			})
			doneBtn.Children(func() { ui.Text(c, "✓").FontSize(11).Bold().TextColor(ui.Hex("#FFFFFF")) })
		})
		if a.organizeEditor == organizeEditorTag {
			a.renderOrganizeInputRow(c, "org-tag", &a.organizeTagDraft, "输入标签名，回车添加…", "添加", func() {
				a.store.AddTag(itemID, a.organizeTagDraft)
				a.organizeTagDraft = ""
				a.invalidateAll()
				a.notifyVueStateChanged("notch:tag")
			})
		} else if a.organizeEditor == organizeEditorNote {
			a.renderOrganizeInputRow(c, "org-note", &a.organizeNoteDraft, "补充一句备注…", "保存", func() {
				a.store.UpdateNote(itemID, a.organizeNoteDraft)
				a.organizeEditor = organizeEditorNone
				a.syncNotchWindowBounds()
				a.invalidateAll()
				a.notifyVueStateChanged("notch:note")
			})
		}
	})
}
func (a *AppController) renderGlassIngestBusyCapsule(c *ui.Context, dark bool, topY float32, hits *[]LineRect) {
	x, y := (posOr(a.lineScreenW, float32(1440))-180)/2, topY+8
	*hits = append(*hits, LineRect{x, y, 180, 32})
	ui.Row(c.Key("glass-ingest-busy")).Absolute().Left(x).Top(y).Size(180, 32).Padding(0, 12).Gap(8).AlignItems(ui.Center).Radius(16).Material(glass.Glass{Native: true}).BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).Shadow(0, 4, 14, 0, ui.RGBA(0, 0, 0, 0.18)).Children(func() {
		a.renderIngestBusyInline(c, dark, "glass-line-ingest")
	})
}
func (a *AppController) renderIngestBusyInline(c *ui.Context, dark bool, prefix string) {
	fg, sub := glassTextColors(dark)
	ui.Row(c.Key(prefix + "-busy")).Grow(1).Shrink(1).MinWidth(0).AlignItems(ui.Center).Gap(6).Children(func() {
		ui.Text(c, "收纳中…").FontSize(10.5).TextColor(ColorNotchAccent).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
		if !a.view.IngestCancelRequested {
			btn := ui.Box(c.Key(prefix+"-cancel")).Padding(2, 7).Radius(6).Shrink(0).Background(pick(dark, ui.RGBA(255, 255, 255, 0.14), ui.RGBA(0, 0, 0, 0.08))).Cursor(ui.CursorPointer)
			when(btn.Clicked(), a.cancelActiveIngests)
			btn.Children(func() { ui.Text(c, "取消").FontSize(10).Bold().TextColor(fg).NoWrap() })
		} else {
			ui.Text(c, "正在取消…").FontSize(10).TextColor(sub).Shrink(0).NoWrap()
		}
	})
}
func (a *AppController) renderOrganizeInputRow(c *ui.Context, key string, val *string, placeholder, btnLabel string, commit func()) {
	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		when(ui.TextInput(c.Key(key+"-in"), val).Placeholder(placeholder).FontSize(11.5).Grow(1).AutoFocus().Submitted(), commit)
		btn := ui.Box(c.Key(key+"-ok")).Padding(5, 10).Radius(8).Background(ColorNotchAccent).Cursor(ui.CursorPointer)
		when(btn.Clicked(), commit)
		btn.Children(func() { ui.Text(c, btnLabel).FontSize(11).Bold().TextColor(ui.Hex("#FFFFFF")) })
	})
}
func (a *AppController) renderOrganizeChip(c *ui.Context, dark bool, key, title string, active bool, onClick func()) {
	bg := pick(active, ColorNotchAccent, pick(dark, ui.RGBA(255, 255, 255, 0.14), ui.RGBA(0, 0, 0, 0.08)))
	fg := pick(active, ui.Hex("#FFFFFF"), pick(dark, ui.Hex("#F5F5F7"), ui.Hex("#1D1D1F")))
	chip := ui.Box(c.Key("ochip-"+key)).Height(24).Padding(0, 9).Radius(12).Background(bg).Center().Cursor(ui.CursorPointer)
	when(chip.Clicked(), onClick)
	chip.Children(func() { ui.Text(c, title).FontSize(10.5).Bold().TextColor(fg).NoWrap() })
}
func (a *AppController) undoJustCaptured(itemID string) {
	a.organizeEditor = organizeEditorNone
	idx := indexOfItem(a.store, itemID)
	switch a.store.UndoJustCapturedItem(itemID) {
	case core.JustCapturedUndoPerformed:
		a.view.AfterItemRemoved(a.store, itemID, idx)
	case core.JustCapturedUndoNeedsConfirm:
		when(a.view.NotchState.Kind == NotchOrganizeToast, func() { a.view.NotchState = NotchPresentationState{Kind: NotchExpanded} })
	}
	a.syncNotchWindowBounds()
	a.invalidateAll()
	a.notifyVueStateChanged("notch:undo")
}
func notchWindowBoundsForState(kind NotchStateKind, display mygo.Display, _, _, organizeEditorOpen bool) mygo.Rectangle {
	screenW := posOr(display.Bounds.Width, 1440)
	visY := pick(display.WorkArea.Y > display.Bounds.Y, display.WorkArea.Y, display.Bounds.Y+25)
	h := int(TileSizeM.PanelHeight()) + pick(kind == NotchOrganizeToast, int(NotchOrganizeHeight)+28+pick(organizeEditorOpen, 44, 0), 0)
	return mygo.Rectangle{X: display.Bounds.X, Y: visY, Width: screenW, Height: h}
}
func (a *AppController) notchWindowBoundsWithPrefs(_ NotchStateKind) mygo.Rectangle {
	metrics := a.currentScreenMetrics()
	a.lineScreenW = posOr(metrics.VisibleFrame.W, float32(1440))
	w, h, _ := a.lineExpandedWindowSize(a.lineScreenW)
	a.linePanelOriginX, a.linePanelOriginY, a.linePanelW, a.linePanelH = metrics.VisibleFrame.X, metrics.VisibleFrame.Y, float32(w), float32(h)
	return rectFromLine(LineRect{metrics.VisibleFrame.X, metrics.VisibleFrame.Y, float32(w), float32(h)})
}

type NotchStateKind int

const (
	NotchCollapsed NotchStateKind = iota
	NotchExpanded
	NotchDropTarget
	NotchOrganizeToast
)

type NotchPresentationState struct {
	Kind           NotchStateKind
	OrganizeItemID string
}
type ViewState struct {
	NotchState                                                                                                                         NotchPresentationState
	IsNotchPinned, IsNotchSearchExpanded, IsNotchQuickTextOpen, NotchFilterUntagged, IngestBusy, IngestCancelRequested, cachedUntagged bool
	NotchSearchQuery, NotchStatusHint, MainBannerToast, SelectedItemID, IngestStatusText, cachedQuery                                  string
	cachedRev, lineRecentRev                                                                                                           int64
	cachedGroups                                                                                                                       []model.ItemGroup
	lineRecent                                                                                                                         []lineRecentEntry
}
type notchThumbCache struct {
	entries  map[string]*ui.Bitmap
	order    []string
	excerpts map[string]string
}

func NewViewState() *ViewState { return &ViewState{} }
func (v *ViewState) SetIngestBusy(busy bool) {
	v.IngestBusy = busy
	when(!busy, func() { v.IngestCancelRequested = false })
}
func (v *ViewState) MarkIngestCancelRequested() {
	when(v.IngestBusy, func() { v.IngestCancelRequested = true })
}
func (v *ViewState) CanUndoFromBanner(st *core.LibraryStore) bool {
	return st != nil && st.HasUndoableDelete()
}
func (v *ViewState) ApplyNotice(n model.Notice) {
	if n.Channel == model.NoticeChannelNotch {
		v.NotchStatusHint = n.Text
		return
	}
	v.MainBannerToast = pick(n.Kind == model.NoticeClear, "", n.Text)
}
func (v *ViewState) ExpandNotch(st *core.LibraryStore) {
	v.NotchState = NotchPresentationState{Kind: NotchExpanded}
	when(st != nil && st.IsLibraryDisconnected, func() { v.NotchStatusHint = "数据目录暂时不可达" })
}
func (v *ViewState) EnterNotchDropTarget(*core.LibraryStore) {
	v.NotchState = NotchPresentationState{Kind: NotchDropTarget}
}
func (v *ViewState) idleNotchState() NotchPresentationState {
	return NotchPresentationState{Kind: pick(v.IsNotchPinned, NotchExpanded, NotchCollapsed)}
}
func (v *ViewState) ExitNotchDropTarget() {
	when(v.NotchState.Kind == NotchDropTarget, func() { v.NotchState = v.idleNotchState() })
}
func (v *ViewState) EnterOrganizeToast(id string) {
	v.NotchState = NotchPresentationState{Kind: NotchOrganizeToast, OrganizeItemID: id}
}
func (v *ViewState) DismissOrganizeToast() { v.NotchState = v.idleNotchState() }
func (v *ViewState) CollapseNotchIfUnpinned() {
	when(!v.IsNotchPinned, func() {
		v.IsNotchQuickTextOpen, v.IsNotchSearchExpanded, v.NotchSearchQuery, v.NotchState = false, false, "", NotchPresentationState{Kind: NotchCollapsed}
	})
}
func (v *ViewState) ActiveOrganizeItem(st *core.LibraryStore) *model.AssetItem {
	if st == nil || v.NotchState.OrganizeItemID == "" {
		return nil
	}
	if item, ok := st.ItemByID(v.NotchState.OrganizeItemID); ok {
		return &item
	}
	return nil
}
func (v *ViewState) AfterItemRemoved(_ *core.LibraryStore, id string, _ int) {
	when(v.NotchState.Kind == NotchOrganizeToast && v.NotchState.OrganizeItemID == id, func() { v.NotchState = NotchPresentationState{Kind: NotchExpanded} })
	when(v.SelectedItemID == id, func() { v.SelectedItemID = "" })
}
func (v *ViewState) TotalCount(st *core.LibraryStore) int {
	if st == nil {
		return 0
	}
	return st.ItemCount()
}
func (v *ViewState) UntaggedCount(st *core.LibraryStore) int {
	if st == nil {
		return 0
	}
	n := 0
	for _, it := range st.ReadItemsView() {
		if st.IsScreenshotItem(it) || st.IsCollectionBoundItem(it) {
			continue
		}
		when(it.IsUntagged(), func() { n++ })
	}
	return n
}
func (v *ViewState) NotchFilteredGroups(st *core.LibraryStore) []model.ItemGroup {
	if st == nil {
		return nil
	}
	rev, q := st.ReadRevision(), strings.TrimSpace(v.NotchSearchQuery)
	if v.cachedRev == rev && v.cachedQuery == q && v.cachedUntagged == v.NotchFilterUntagged && v.cachedGroups != nil {
		return v.cachedGroups
	}
	items := st.FilterItemsView(model.ItemQuery{Text: q, UntaggedOnly: v.NotchFilterUntagged, Filter: model.SidebarFilter{Kind: model.FilterAll}})
	kept := make([]model.AssetItem, 0, len(items))
	for _, it := range items {
		if !st.IsScreenshotItem(it) && !st.IsCollectionBoundItem(it) {
			kept = append(kept, it)
		}
	}
	items = kept
	v.cachedRev, v.cachedQuery, v.cachedUntagged, v.cachedGroups = rev, q, v.NotchFilterUntagged, model.GroupItems(items)
	return v.cachedGroups
}
func indexOfItem(st *core.LibraryStore, id string) int {
	if st == nil || id == "" {
		return -1
	}
	for i, it := range st.ReadItemsView() {
		if it.ID == id {
			return i
		}
	}
	return -1
}
func newNotchThumbCache() *notchThumbCache {
	return &notchThumbCache{entries: make(map[string]*ui.Bitmap, 32), excerpts: make(map[string]string, 32)}
}
func (c *notchThumbCache) get(thumbPath string) *ui.Bitmap {
	if c == nil || thumbPath == "" {
		return nil
	}
	if bmp, ok := c.entries[thumbPath]; ok {
		return bmp
	}
	raw, err := os.ReadFile(thumbPath)
	if err != nil || len(raw) == 0 || len(raw) > 4*1024*1024 {
		return nil
	}
	bmp, err := ui.DecodeBitmapScaled(raw, 420)
	if err != nil || bmp == nil {
		return nil
	}
	when(len(c.order) >= 32, func() { delete(c.entries, c.order[0]); c.order = c.order[1:] })
	c.entries[thumbPath], c.order = bmp, append(c.order, thumbPath)
	return bmp
}
func (c *notchThumbCache) cachedSize(p string) (float32, float32) {
	if c != nil && p != "" {
		if bmp := c.entries[p]; bmp != nil {
			w, h := bmp.Size()
			return float32(w), float32(h)
		}
	}
	return 0, 0
}
func (c *notchThumbCache) getForItem(item model.AssetItem) *ui.Bitmap {
	if bmp := c.get(strings.TrimSpace(item.ThumbPath)); bmp != nil {
		return bmp
	}
	if item.Kind == model.AssetKindImage {
		return c.get(strings.TrimSpace(item.LocalFilePath))
	}
	return nil
}
func (c *notchThumbCache) evict(p string) {
	when(c != nil && p != "", func() { delete(c.entries, p); delete(c.excerpts, p) })
}
func (c *notchThumbCache) clear() {
	when(c != nil, func() { clear(c.entries); clear(c.excerpts); c.order = c.order[:0] })
}
func (c *notchThumbCache) textExcerpt(p string) string {
	p = strings.TrimSpace(p)
	if c == nil || p == "" {
		return ""
	}
	if s, ok := c.excerpts[p]; ok {
		return s
	}
	f, err := os.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	buf := make([]byte, 1024)
	n, _ := f.Read(buf)
	if n <= 0 {
		return ""
	}
	when(len(c.excerpts) >= 32, func() { clear(c.excerpts) })
	c.excerpts[p] = strings.TrimSpace(string(buf[:n]))
	return c.excerpts[p]
}

var notchThumbKindLabels = map[model.AssetKind]string{model.AssetKindLink: "LINK", model.AssetKindNote: "NOTE", model.AssetKindImage: "IMG"}

func drawNotchThumb(c *ui.Context, cache *notchThumbCache, item model.AssetItem, w, h float32) ui.Element {
	if bmp := cache.getForItem(item); bmp != nil {
		return ui.Image(c, bmp).Size(w, h).Clip()
	}
	label := firstNonEmpty(strings.ToUpper(strings.TrimPrefix(item.Ext, ".")), notchThumbKindLabels[item.Kind], "FILE")
	bg, fg := ui.RGBA(64, 62, 56, 0.82), ColorNotchWhite
	when(model.IsXPostItem(item), func() { bg, fg, label = ui.Hex("#1E2C3A"), ui.Hex("#58B4F5"), "X" })
	box := ui.Box(c).Size(w, h).Background(bg).Center().Clip()
	box.Children(func() { ui.Text(c, label).FontSize(10).Bold().TextColor(fg).NoWrap() })
	return box
}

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
		if blank, shouldDestroy := miniRecycleDue(*r.visible, *r.hiddenSince, a.pluginClock()); destroy {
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
func (a *AppController) miniDark() bool {
	mode := lockGet(&a.prefsMu, func() string { return a.prefs.Appearance.ThemeMode })
	return mode == "dark" || (mode != "light" && systemIsDarkAppearance())
}
func (a *AppController) ensureMiniWindow(slot, targetURL string, w, h int, reuseCheck func() bool, makeOpts func() mygo.WebViewOptions, onPage func(*mygo.Page)) (*mygo.Window, *mygo.WebView) {
	var (
		win, oldWin *mygo.Window
		wv, oldWV   *mygo.WebView
		reused      bool
	)
	withLock(&a.miniMu, func() {
		if r := a.miniRefsLocked(slot); winAlive(*r.win) && wvAlive(*r.wv) && reuseCheck() {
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
	opts := makeOpts()
	opts.BackgroundColor = pick(a.miniDark(), "#090A0D", "#FFFFFF")
	win = mygo.NewWindow(mygo.WindowOptions{Title: "AsseTry 迷你浮窗", Width: w, Height: h, Frameless: true, BackgroundColor: opts.BackgroundColor, CornerRadius: 16, Panel: true, AlwaysOnTop: true, DisableResize: true, DisableMove: true, Hidden: true, Content: ui.View(func(c *ui.Context) { a.renderMiniPopover(c, slot) })})
	applyMiniWindowBehavior(win)
	var err error
	if wv, err = win.NewWebView(opts); err != nil {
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
		func() mygo.WebViewOptions { return mygo.WebViewOptions{URL: u} }, nil)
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
			opts := mygo.WebViewOptions{URL: u, Page: mygo.PageOptions{Untrusted: true, Session: a.pluginSessionFor(pid)}}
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
	dark := a.miniDark()
	ink := ui.Hex(pick(dark, "#F2F3F5", "#181818"))
	surface := ui.Hex(pick(dark, "#090A0D", "#FFFFFF"))
	button := func(key, label string, active bool, onClick func()) {
		fill := ui.Hex(pick(dark, "#1B1E26", "#EBEBEE"))
		btn := ui.Box(c.Key("mini-"+slot+"-"+key)).Padding(4, 8).Radius(8).Shrink(0).Background(pick(active, ink, fill)).Cursor(ui.CursorPointer)
		when(btn.Clicked(), onClick)
		btn.Children(func() {
			ui.Text(c, label).FontSize(11).TextColor(pick(active, surface, ink)).NoWrap()
		})
	}
	root := ui.Column(c.Key("mini-" + slot)).Fill().Background(surface)
	if root.OverlayShortcut(0, ui.KeyEscape) {
		a.closeMiniPopover(slot)
		return
	}
	root.Children(func() {
		ui.Row(c.Key("mini-"+slot+"-bar")).FillWidth().Height(40).Padding(0, 16).Gap(8).AlignItems(ui.Center).Background(surface).Children(func() {
			ui.Text(c, firstNonEmpty(title, "迷你浮窗")).FontSize(13).Bold().TextColor(ink).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
			ui.Box(c).Grow(1).MinWidth(0)
			button("hold", pick(hold, "已钉住", "钉住"), hold, func() { a.toggleMiniHold(slot); a.invalidateMiniWindow(slot) })
			// 快捷便签由页面保存草稿后打开便签板，挂线入口 ID 不是侧栏页 ID。
			if slot != miniSlotPlugin || pid != plugin.BuiltinQuickNoteID {
				button("main", "在主窗打开", false, func() {
					if slot == miniSlotPlugin && pid != "" {
						(&pluginHostBackend{ctrl: a}).OpenSidebarPage(pid, eid)
					} else {
						a.showVueMainWindow()
					}
				})
			}
			button("close", "关闭", false, func() { a.closeMiniPopover(slot) })
		})
		if wvAlive(wv) {
			ui.WebView(c, wv).Fill()
		} else {
			ui.Box(c).Fill().Center().Children(func() { ui.Text(c, "迷你浮窗加载中…").FontSize(12).TextColor(ink) })
		}
	})
}
func (a *AppController) invalidateMiniWindow(slot string) {
	win := lockGet(&a.miniMu, func() *mygo.Window { return *a.miniRefsLocked(slot).win })
	when(winAlive(win), func() { win.Invalidate() })
}
