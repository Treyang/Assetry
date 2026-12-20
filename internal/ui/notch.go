package appui

import (
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/model"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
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
	if !a.prefs.Notch.Enabled || !winAlive(a.notchWin) {
		return
	}
	mx, my, buttons, dragCount, metrics, ok := queryPointerAndDisplay()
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
	act := a.lineReveal.Tick(RevealTickInput{
		Now: now, MouseX: mx, MouseY: my, Buttons: buttons, DragPasteboardCount: dragCount, Metrics: metrics, PanelRect: panelRect, HitRects: hits,
		HoverExpandEnabled: a.prefs.Notch.HoverExpand, HoverDelay: time.Duration(max(0, a.prefs.Notch.HoverDelayMs)) * time.Millisecond,
		HasVisibleContent: a.hasLineVisibleContent(), BlockedBySystem: blocked, BusyExternal: busy, CurrentlyRevealed: a.lineRevealed, CurrentlyDropTarget: currentlyDrop, LineDraggingOut: a.lineDragActive,
	})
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
