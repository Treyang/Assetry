package appui

import (
	"fmt"
	"strings"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/model"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

type organizeEditorMode int

const (
	organizeEditorNone organizeEditorMode = iota
	organizeEditorTag
	organizeEditorNote
)

var notchDropOpts = transfer.DropOptions{
	Formats:    []transfer.Format{transfer.FileList, transfer.URIList, transfer.Text},
	Operations: transfer.Copy | transfer.Move,
}

func buildNotchPath(r ui.Rect, ear, bottom float32) *ui.Path {
	ear = min(ear, min(r.W/8, r.H/4))
	bottom = min(bottom, min((r.W-ear*2)/2, r.H-ear))
	x0, y0, x1, y1 := r.X, r.Y, r.X+r.W, r.Y+r.H
	p := &ui.Path{}
	p.MoveTo(x0, y0)
	p.LineTo(x1, y0)
	p.QuadTo(x1-ear, y0, x1-ear, y0+ear)
	p.LineTo(x1-ear, y1-bottom)
	p.QuadTo(x1-ear, y1, x1-ear-bottom, y1)
	p.LineTo(x0+ear+bottom, y1)
	p.QuadTo(x0+ear, y1, x0+ear, y1-bottom)
	p.LineTo(x0+ear, y0+ear)
	p.QuadTo(x0+ear, y0, x0, y0)
	p.Close()
	return p
}

func drawNotchShell(p *ui.Painter, r ui.Rect, radius float32, shadowAlpha float32) {
	shadowRect := ui.Rect{X: r.X + NotchEarRadius, Y: r.Y + 4, W: r.W - NotchEarRadius*2, H: r.H - 4}
	p.Shadow(shadowRect, radius, 0, 8, 16, 0, ui.RGBA(28, 22, 15, shadowAlpha))
	p.FillPath(buildNotchPath(r, NotchEarRadius, radius), ColorNotchBlack)
}

func (a *AppController) renderNotchView(c *ui.Context) {
	c.SetTheme(darkTheme())
	c.Root().Background(ui.Transparent)
	a.lineFrameActionKey = ""
	// Cmd+Z 撤回挂线删除（输入框编辑态不接管，避免与文本撤销冲突）。
	if c.Shortcut(ui.Cmd, ui.KeyZ) && a.organizeEditor == organizeEditorNone &&
		!a.view.IsNotchQuickTextOpen && !a.view.IsNotchSearchExpanded {
		a.undoLineDelete()
	}
	// 全屏空间退避：未钉住时前台全屏则收起为药丸，绝不压全屏画面（窗口行为本身亦已去 fullScreenAuxiliary）。
	if a.view.NotchState.Kind == NotchExpanded && !a.view.IsNotchPinned && primaryDisplayIsFullScreenSpace() {
		a.view.CollapseNotchIfUnpinned()
		a.syncNotchWindowBounds()
		a.closeMiniPopover(miniSlotTrusted)
		a.closeMiniPopover(miniSlotPlugin)
	}
	root := ui.Column(c).Fill().AlignItems(ui.Center).Background(ui.Transparent)
	if _, over := ui.DataDragOver(root, notchDropOpts); over && a.view.NotchState.Kind != NotchDropTarget {
		a.view.EnterNotchDropTarget(a.store)
		a.syncNotchWindowBounds()
	}
	if drop, ok := ui.DropData(root, notchDropOpts); ok {
		a.handleDropTransfer(drop, true)
	}
	a.handleNotchHoverState(c, root.Hovered())
	root.Children(func() {
		switch a.view.NotchState.Kind {
		case NotchCollapsed:
			a.renderNotchCollapsedPill(c)
		case NotchExpanded:
			a.renderNotchLinePanel(c)
		case NotchDropTarget:
			a.renderNotchDropTargetPanel(c)
		case NotchOrganizeToast:
			a.renderNotchOrganizeToast(c)
		}
	})
}

func (a *AppController) handleNotchHoverState(c *ui.Context, hovered bool) {
	a.ensurePrefs()
	now := c.Now()
	if hovered {
		a.notchLeaveAt = time.Time{}
		if a.view.NotchState.Kind != NotchCollapsed {
			return
		}
		if !a.prefs.Notch.HoverExpand {
			a.notchHoverAt = time.Time{}
			return
		}
		hoverDelay := max(time.Duration(0), time.Duration(a.prefs.Notch.HoverDelayMs)*time.Millisecond)
		if a.notchHoverAt.IsZero() {
			a.notchHoverAt = now
		}
		if elapsed := now.Sub(a.notchHoverAt); elapsed >= hoverDelay {
			a.notchHoverAt = time.Time{}
			a.view.ExpandNotch(a.store)
			a.syncNotchWindowBounds()
		} else {
			c.After(hoverDelay - elapsed)
		}
		return
	}
	a.notchHoverAt = time.Time{}
	if a.view.NotchState.Kind == NotchCollapsed || a.view.IsNotchPinned || a.miniAnyVisible() {
		a.notchLeaveAt = time.Time{}
		return
	}
	delay := 180 * time.Millisecond
	if a.view.IsNotchSearchExpanded || a.view.IsNotchQuickTextOpen || a.organizeEditor != organizeEditorNone {
		delay = 360 * time.Millisecond
	}
	if a.notchLeaveAt.IsZero() {
		a.notchLeaveAt = now
		c.After(delay)
		return
	}
	if now.Sub(a.notchLeaveAt) >= delay {
		a.notchLeaveAt = time.Time{}
		a.organizeEditor = organizeEditorNone
		a.view.CollapseNotchIfUnpinned()
		a.syncNotchWindowBounds()
		if a.notchWin != nil {
			a.notchWin.Blur()
		}
	} else {
		c.After(delay - now.Sub(a.notchLeaveAt))
	}
}

func collapsedNotchWidth(hasPhysicalNotch bool) int {
	if hasPhysicalNotch {
		return NotchCollapsedW
	}
	return NotchCollapsedNoNotchW
}

func (a *AppController) renderNotchCollapsedPill(c *ui.Context) {
	zone := ui.Column(c.Key("notch-pill-zone")).Fill().AlignItems(ui.Center).Padding(1, 0, 0, 0).Cursor(ui.CursorPointer)
	if zone.Clicked() {
		a.view.ExpandNotch(a.store)
		a.syncNotchWindowBounds()
	}
	zone.Children(func() {
		ui.Box(c.Key("notch-pill")).Size(PillWidth, PillHeight).Draw(func(p *ui.Painter, r ui.Rect) {
			p.Fill(r, ColorPill, PillHeight/2)
			p.Stroke(r, ColorNotchWhite.Alpha(0.14), PillHeight/2, 0.5)
		})
	})
}

func (a *AppController) renderIngestBusyInline(c *ui.Context, keyPrefix string) {
	ui.Row(c.Key(keyPrefix + "-busy")).Grow(1).Shrink(1).MinWidth(0).AlignItems(ui.Center).Gap(6).Children(func() {
		ui.Text(c, "收纳中...").FontSize(10.5).TextColor(ColorNotchAccent).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
		if !a.view.IngestCancelRequested {
			btn := ui.Box(c.Key(keyPrefix+"-cancel")).Padding(2, 7).Radius(6).Shrink(0).Background(ColorNotchWhite.Alpha(0.14)).Cursor(ui.CursorPointer)
			if btn.Clicked() {
				a.cancelActiveIngests()
			}
			btn.Children(func() { ui.Text(c, "取消").FontSize(10).Bold().TextColor(ColorNotchWhite).NoWrap() })
		} else {
			ui.Text(c, "正在取消...").FontSize(10).TextColor(ColorNotchMuted).Shrink(0).NoWrap()
		}
	})
}

func (a *AppController) renderNotchTopButton(c *ui.Context, key, label string, active bool, tip string, onClick func()) {
	bg, fg := ColorNotchWhite.Alpha(0.10), ColorNotchWhite.Alpha(0.82)
	if active {
		bg, fg = ColorNotchAccent.Alpha(0.22), ColorNotchAccent
	}
	btn := ui.Box(c.Key("ntop-"+key)).Padding(3, 8).Radius(6).Shrink(0).Background(bg).Cursor(ui.CursorPointer).Tooltip(tip)
	if btn.Clicked() {
		onClick()
	}
	btn.Children(func() { ui.Text(c, label).FontSize(10.5).Bold().TextColor(fg).NoWrap() })
}

func (a *AppController) renderNotchQuickTextComposer(c *ui.Context) {
	ui.Row(c).FillWidth().Height(68).Gap(8).Children(func() {
		ui.Column(c).Grow(1).FillHeight().Padding(8, 12).Gap(4).Radius(11).
			Background(ColorNotchCard).Border(1.2, ColorNotchTeal.Alpha(0.8)).Children(func() {
			ui.Text(c, "记一条笔记或网址").FontSize(10.5).Bold().TextColor(ColorNotchTeal)
			if ui.TextInput(c.Key("notch-quick-input"), &a.notchQuickDraft).Placeholder("输入文字或网址，回车保存…").FontSize(12).FillWidth().AutoFocus().Submitted() {
				a.submitNotchQuickText()
			}
		})
		ui.Column(c).Width(64).FillHeight().Gap(6).Children(func() {
			okBtn := ui.Box(c.Key("nq-ok")).FillWidth().Grow(1).Radius(8).Background(ColorNotchTeal).Center().Cursor(ui.CursorPointer)
			if okBtn.Clicked() {
				a.submitNotchQuickText()
			}
			okBtn.Children(func() { ui.Text(c, "保存").FontSize(11.5).Bold().TextColor(ColorNotchBlack) })
			cancelBtn := ui.Box(c.Key("nq-cancel")).FillWidth().Height(24).Radius(7).Background(ColorNotchWhite.Alpha(0.10)).Center().Cursor(ui.CursorPointer)
			if cancelBtn.Clicked() {
				a.notchQuickDraft, a.view.IsNotchQuickTextOpen = "", false
			}
			cancelBtn.Children(func() { ui.Text(c, "取消").FontSize(11).TextColor(ColorNotchWhite.Alpha(0.75)) })
		})
	})
}

func (a *AppController) submitNotchQuickText() {
	if item := a.store.IngestTextOrURL(a.notchQuickDraft, true); item != nil {
		a.afterIngest(item, true)
		a.notchQuickDraft, a.organizeEditor = "", organizeEditorNone
		a.syncNotchWindowBounds()
		a.invalidateAll()
		a.notifyVueStateChanged("notch:quicktext")
	}
}

func (a *AppController) undoJustCaptured(itemID string) {
	a.organizeEditor = organizeEditorNone
	idx := indexOfItem(a.store, itemID)
	switch a.store.UndoJustCapturedItem(itemID) {
	case core.JustCapturedUndoPerformed:
		a.view.AfterItemRemoved(a.store, itemID, idx)
	case core.JustCapturedUndoNeedsConfirm:
		if a.view.NotchState.Kind == NotchOrganizeToast {
			a.view.NotchState = NotchPresentationState{Kind: NotchExpanded}
		}
	}
	a.syncNotchWindowBounds()
	a.invalidateAll()
	a.notifyVueStateChanged("notch:undo")
}

func (a *AppController) renderNotchDropTargetPanel(c *ui.Context) {
	panel := ui.Column(c.Key("notch-drop")).Size(NotchDropWidth+NotchEarRadius*2, NotchDropHeight).
		Padding(14, 18+NotchEarRadius, 16, 18+NotchEarRadius).
		Draw(func(p *ui.Painter, r ui.Rect) { drawNotchShell(p, r, 24, 0.42) })
	panel.Children(func() {
		ui.Column(c).Fill().Center().Gap(8).Radius(18).Background(ColorNotchTeal.Alpha(0.10)).
			Border(1.8, ColorNotchTeal).BorderStyle(ui.BorderDashed).Children(func() {
			ui.Text(c, fmt.Sprintf("松开即可保存到「%s」", a.store.LibraryDisplayName())).FontSize(14).Bold().TextColor(ColorNotchWhite)
			ui.Text(c, "支持图片、文件、网址和文字").FontSize(11).TextColor(ColorNotchWhite.Alpha(0.68))
		})
	})
}

func (a *AppController) renderNotchOrganizeToast(c *ui.Context) {
	item := a.view.ActiveOrganizeItem(a.store)
	itemID := a.view.NotchState.OrganizeItemID
	panelH := NotchOrganizeHeight
	if a.organizeEditor != organizeEditorNone {
		panelH = 114
	}
	panel := ui.Column(c.Key("notch-organize")).Size(NotchOrganizeWidth+NotchEarRadius*2, panelH).
		Padding(12, 16+NotchEarRadius, 12, 16+NotchEarRadius).Gap(8).
		Draw(func(p *ui.Painter, r ui.Rect) { drawNotchShell(p, r, 20, 0.38) })

	panel.Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			if item != nil {
				drawNotchThumb(c, a.bitmaps, *item, 42, 42).Radius(8)
			}
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				title := "新素材"
				if item != nil {
					if g, ok := a.store.GroupForItem(item.ID); ok {
						title = model.DisplayTitleForGroup(g)
					} else {
						title = item.Title
					}
				}
				ui.Text(c, "✓ 已保存："+title).FontSize(12).Bold().TextColor(ColorNotchWhite).SingleLine().Ellipsis("…")
				if a.view.IngestBusy {
					a.renderIngestBusyInline(c, "notch-org-ingest")
				} else {
					sub := "可顺手加标签或备注"
					if item != nil && len(item.Tags) > 0 {
						sub = "#" + strings.Join(item.Tags, "  #")
					}
					ui.Text(c, sub).FontSize(10.5).TextColor(ColorNotchTeal).NoWrap()
				}
			})
			toggleEditor := func(mode organizeEditorMode, initDraft func()) {
				if a.organizeEditor == mode {
					a.organizeEditor = organizeEditorNone
				} else {
					initDraft()
					a.organizeEditor = mode
					if a.notchWin != nil {
						a.notchWin.Focus()
					}
				}
				a.syncNotchWindowBounds()
			}
			a.renderOrganizeChip(c, "tag", "标签", a.organizeEditor == organizeEditorTag, func() {
				toggleEditor(organizeEditorTag, func() { a.organizeTagDraft = "" })
			})
			a.renderOrganizeChip(c, "note", "备注", a.organizeEditor == organizeEditorNote, func() {
				toggleEditor(organizeEditorNote, func() {
					if item != nil {
						a.organizeNoteDraft = item.Note
					}
				})
			})
			a.renderOrganizeChip(c, "open", "打开", false, func() { a.view.SelectedItemID = itemID; a.openVueItem(itemID) })
			a.renderOrganizeChip(c, "undo", "撤回", false, func() { a.undoJustCaptured(itemID) })
			doneBtn := ui.Box(c.Key("org-done")).Size(24, 24).Radius(12).Background(ColorNotchGreen).Center().Cursor(ui.CursorPointer)
			if doneBtn.Clicked() {
				a.organizeEditor = organizeEditorNone
				a.view.DismissOrganizeToast()
				a.syncNotchWindowBounds()
			}
			doneBtn.Children(func() { ui.Text(c, "✓").FontSize(11).Bold().TextColor(ColorNotchBlack) })
		})

		if a.organizeEditor == organizeEditorTag {
			commitTag := func() {
				a.store.AddTag(itemID, a.organizeTagDraft)
				a.organizeTagDraft = ""
				a.invalidateAll()
				a.notifyVueStateChanged("notch:tag")
			}
			a.renderOrganizeInputRow(c, "org-tag", &a.organizeTagDraft, "输入标签名，回车添加…", "添加", commitTag)
		} else if a.organizeEditor == organizeEditorNote {
			commitNote := func() {
				a.store.UpdateNote(itemID, a.organizeNoteDraft)
				a.organizeEditor = organizeEditorNone
				a.syncNotchWindowBounds()
				a.invalidateAll()
				a.notifyVueStateChanged("notch:note")
			}
			a.renderOrganizeInputRow(c, "org-note", &a.organizeNoteDraft, "补充一句备注…", "保存", commitNote)
		}
	})
}

func (a *AppController) renderOrganizeInputRow(c *ui.Context, key string, val *string, placeholder, btnLabel string, commit func()) {
	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		if ui.TextInput(c.Key(key+"-in"), val).Placeholder(placeholder).FontSize(11.5).Grow(1).AutoFocus().Submitted() {
			commit()
		}
		btn := ui.Box(c.Key(key+"-ok")).Padding(5, 10).Radius(7).Background(ColorNotchTeal).Cursor(ui.CursorPointer)
		if btn.Clicked() {
			commit()
		}
		btn.Children(func() { ui.Text(c, btnLabel).FontSize(11).Bold().TextColor(ColorNotchBlack) })
	})
}

func (a *AppController) renderOrganizeChip(c *ui.Context, key, title string, active bool, onClick func()) {
	bg, fg := ColorNotchWhite.Alpha(0.12), ColorNotchWhite.Alpha(0.88)
	if active {
		bg, fg = ColorNotchTeal, ColorNotchBlack
	}
	chip := ui.Box(c.Key("ochip-"+key)).Height(24).Padding(0, 9).Radius(12).Background(bg).Center().Cursor(ui.CursorPointer)
	if chip.Clicked() {
		onClick()
	}
	chip.Children(func() { ui.Text(c, title).FontSize(10.5).Bold().TextColor(fg) })
}

func (a *AppController) notchShowShelf() bool {
	a.ensurePrefs()
	return a.prefs.Notch.ShowRecentShelf || (a.store != nil && a.store.IsLibraryDisconnected)
}

func notchWindowBoundsForDisplay(kind NotchStateKind, display mygo.Display, hasPhysicalNotch bool) mygo.Rectangle {
	return notchWindowBoundsForState(kind, display, hasPhysicalNotch, true, false)
}

func notchWindowBoundsForDisplayAndPrefs(kind NotchStateKind, display mygo.Display, hasPhysicalNotch bool, showRecentShelf bool) mygo.Rectangle {
	return notchWindowBoundsForState(kind, display, hasPhysicalNotch, showRecentShelf, false)
}

func notchWindowBoundsForState(kind NotchStateKind, display mygo.Display, hasPhysicalNotch, showRecentShelf, organizeEditorOpen bool) mygo.Rectangle {
	screenW := display.Bounds.Width
	if screenW <= 0 {
		screenW = 1440
	}
	w, h := collapsedNotchWidth(hasPhysicalNotch), NotchCollapsedH
	switch kind {
	case NotchExpanded:
		w, h = NotchCanvasWidth, NotchCanvasHeight
		if !showRecentShelf {
			h -= int(NotchRecentShelfHeight)
		}
	case NotchDropTarget:
		w, h = int(NotchDropWidth+NotchEarRadius*2)+32, int(NotchDropHeight)+28
	case NotchOrganizeToast:
		w, h = int(NotchOrganizeWidth+NotchEarRadius*2)+32, int(NotchOrganizeHeight)+24
		if organizeEditorOpen {
			h = 114 + 26
		}
	}
	return mygo.Rectangle{X: display.Bounds.X + (screenW-w)/2, Y: display.Bounds.Y, Width: w, Height: h}
}

func notchWindowBounds(kind NotchStateKind) mygo.Rectangle {
	return notchWindowBoundsForDisplay(kind, mygo.Screen.PrimaryDisplay(), primaryDisplayHasPhysicalNotch())
}

func (a *AppController) notchWindowBoundsWithPrefs(kind NotchStateKind) mygo.Rectangle {
	display := mygo.Screen.PrimaryDisplay()
	if display.Bounds.Width > 0 {
		a.lineScreenW = float32(display.Bounds.Width)
	}
	if kind == NotchExpanded {
		// 017 M3：展开窗口取三区挂线内容包围盒（紧致盒避免透明死区拦截下层应用点击）。
		screenW := display.Bounds.Width
		if screenW <= 0 {
			screenW = 1440
		}
		w, h, _ := a.lineExpandedWindowSize(float32(screenW))
		return mygo.Rectangle{X: display.Bounds.X + (screenW-w)/2, Y: display.Bounds.Y, Width: w, Height: h}
	}
	return notchWindowBoundsForState(kind, display, primaryDisplayHasPhysicalNotch(), a.notchShowShelf(), a.organizeEditor != organizeEditorNone)
}
