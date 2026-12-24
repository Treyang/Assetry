package appui

import (
	"assetry/internal/core/model"
	"assetry/internal/plugin"
	"fmt"
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"math"
	"net/url"
	"strings"
	"time"
)

func glassTextColors(dark bool) (ui.Color, ui.Color) {
	return pick(dark, ui.Hex("#F5F5F7"), ui.Hex("#1D1D1F")), pick(dark, ui.RGBA(235, 235, 245, 0.62), ui.RGBA(60, 60, 67, 0.65))
}
func glassRimGradient(dark bool) ui.LinearGradient {
	return ui.LinearGradient{Angle: 180, From: ui.RGBA(255, 255, 255, pick(dark, float32(0.34), float32(0.55))), To: ui.RGBA(255, 255, 255, pick(dark, float32(0.08), float32(0.12)))}
}
func cardGlassFill(dark bool) ui.Color {
	return pick(dark, ui.RGBA(40, 40, 44, 0.66), ui.RGBA(236, 238, 242, 0.58))
}
func boolFloat(b bool) float32 { return pick(b, float32(1), float32(0)) }
func drawTendederoRope(p *ui.Painter, r ui.Rect) {
	sag := LineRopeSag(r.W)
	build := func(dy float32) *ui.Path {
		path := &ui.Path{}
		path.MoveTo(r.X-20, r.Y+LineRopeTop+dy)
		path.QuadTo(r.X+r.W/2, r.Y+LineRopeTop+dy+2*sag, r.X+r.W+20, r.Y+LineRopeTop+dy)
		return path
	}
	p.StrokePath(build(1.2), 1.4, ui.RGBA(0, 0, 0, 0.22))
	p.StrokePath(build(0), 1.2, ui.RGBA(140, 140, 140, 1.0))
	p.StrokePath(build(-0.35), 0.4, ui.RGBA(255, 255, 255, 0.45))
}
func drawTendederoKnot(p *ui.Painter, r ui.Rect) {
	cx := r.X + r.W/2
	knot := ui.Rect{X: cx - 3.5, Y: r.Y + 1, W: 7, H: 5.5}
	p.Shadow(knot, 2.75, 0, 1, 1.5, 0, ui.RGBA(0, 0, 0, 0.25))
	p.Fill(knot, ui.RGBA(128, 128, 128, 1.0), 2.75)
	tails := &ui.Path{}
	tails.MoveTo(cx-0.5, r.Y+5.5)
	tails.QuadTo(cx-0.2, r.Y+10.5, cx-2.5, r.Y+14.5)
	tails.MoveTo(cx+0.5, r.Y+5.5)
	tails.QuadTo(cx+1.0, r.Y+10.5, cx+2.8, r.Y+13.5)
	p.StrokePath(tails, 1.0, ui.RGBA(140, 140, 140, 0.95))
}

var (
	// 与 Tendedero LineView.swift 保持一致：.spring(response: 0.55, dampingFraction: 0.78)
	tendederoGapSpring = ui.SpringOptions{Duration: 550 * time.Millisecond, Bounce: 0.22}
	pinBodySilver      = []ui.GradientStop{{ui.RGBA(178, 178, 180, 1), 0}, {ui.RGBA(238, 238, 240, 1), 0.35}, {ui.RGBA(210, 210, 212, 1), 0.65}, {ui.RGBA(158, 158, 162, 1), 1}}
	pinRimSilver       = []ui.GradientStop{{ui.RGBA(255, 255, 255, 0.85), 0}, {ui.RGBA(255, 255, 255, 0.12), 0.25}, {ui.RGBA(0, 0, 0, 0.18), 1}}
	pinBodyDark        = []ui.GradientStop{{ui.RGBA(76, 76, 79, 1), 0}, {ui.RGBA(120, 120, 125, 1), 0.35}, {ui.RGBA(97, 97, 101, 1), 0.65}, {ui.RGBA(61, 61, 64, 1), 1}}
	pinRimDark         = []ui.GradientStop{{ui.RGBA(255, 255, 255, 0.45), 0}, {ui.RGBA(255, 255, 255, 0.08), 0.25}, {ui.RGBA(0, 0, 0, 0.24), 1}}
	ropeFadeMask       = ui.LinearGradient{Angle: 90, Stops: []ui.GradientStop{{ui.RGBA(0, 0, 0, 0), 0}, {ui.RGBA(0, 0, 0, 1), 0.08}, {ui.RGBA(0, 0, 0, 1), 0.92}, {ui.RGBA(0, 0, 0, 0), 1}}}
)

func renderTendederoClothespin(c *ui.Context, key string, left, top float32, pinned bool) {
	body := ui.LinearGradient{Angle: 90, Stops: pick(pinned, pinBodyDark, pinBodySilver)}
	rim := ui.LinearGradient{Angle: 180, Stops: pick(pinned, pinRimDark, pinRimSilver)}
	slotCol, slotHi := pick(pinned, ui.RGBA(0, 0, 0, 0.56), ui.RGBA(0, 0, 0, 0.34)), pick(pinned, ui.RGBA(255, 255, 255, 0.14), ui.RGBA(255, 255, 255, 0.30))
	ui.Box(c.Key(key)).Absolute().Left(left).Top(top).Size(LineClipW, LineClipH).Radius(3.5).LinearGradient(body).BorderWidth(0.6).BorderLinearGradient(rim).Shadow(0, 1.5, 2.5, 0, ui.RGBA(0, 0, 0, 0.30)).Children(func() {
		ui.Box(c.Key(key+"-slot")).Absolute().Left(2).Top(8.5).Size(5, 1.4).Radius(0.7).Background(slotCol)
		ui.Box(c.Key(key+"-slothi")).Absolute().Left(2.3).Top(9.9).Size(4.4, 0.45).Radius(0.2).Background(slotHi)
	})
}
func (a *AppController) renderTendederoLineCanvas(c *ui.Context, dark bool, hits *[]LineRect) float32 {
	a.ensurePrefs()
	screenW := posOr(a.lineScreenW, float32(1440))
	layout := a.buildLineLayout(screenW)
	panelH := posOr(layout.WindowHeight, TileSizeM.PanelHeight())
	descByKey := make(map[string]plugin.NotchEntryDescriptor)
	for _, d := range a.availableNotchEntries() {
		descByKey[d.Key] = d
	}
	ui.Box(c.Key("tendedero-rope")).Absolute().Left(0).Top(0).Size(screenW, LineRopeTop+LineRopeSag(screenW)+12).MaskLinearGradient(ropeFadeMask).Draw(drawTendederoRope)
	when(layout.HasKnot, func() {
		ui.Box(c.Key("tendedero-knot")).Absolute().Left(layout.KnotX-6).Top(layout.KnotY-3).Size(12, 18).Draw(drawTendederoKnot)
	})
	if a.store != nil && a.store.IsLibraryDisconnected {
		a.renderDisconnectedGlassCapsule(c, dark, screenW, hits)
		return LineRopeY(screenW/2, screenW) + 74
	}
	liveVisible := 0
	for _, pl := range layout.Placements {
		when(!pl.Falling, func() { liveVisible++ })
	}
	if liveVisible == 0 && len(a.lineFalling) == 0 {
		a.renderEmptyLineGlassHint(c, dark, screenW, hits)
		return LineRopeY(screenW/2, screenW) + 64
	}
	renderCards := func(scrollOffset float32) {
		for _, pl := range layout.Placements {
			when(!pl.Falling, func() { a.renderTendederoTile(c, pl, screenW, scrollOffset, dark, descByKey, hits) })
		}
		a.renderFallingCards(c, dark, scrollOffset)
	}
	if layout.OverflowScrollMax > 0 {
		ui.ScrollHorizontal(c.Key("tendedero-scroll")).Absolute().Left(0).Top(0).Size(screenW, panelH).Scrollbars(false).TrackScroll(&a.lineScroll).Children(func() {
			ui.Box(c.Key("tendedero-scroll-inner")).Size(screenW+layout.OverflowScrollMax, panelH).Children(func() { renderCards(a.lineScroll.X) })
		})
	} else {
		a.lineScroll.X = 0
		renderCards(0)
	}
	maxBottom := LineRopeY(screenW/2, screenW) + 120
	for _, pl := range layout.Placements {
		maxBottom = max(maxBottom, pl.Rect.Bottom())
	}
	return maxBottom
}
func (a *AppController) renderEmptyLineGlassHint(c *ui.Context, dark bool, screenW float32, hits *[]LineRect) {
	w, h, x, y := float32(256), float32(32), (screenW-256)/2, LineRopeY(screenW/2, screenW)+22
	*hits = append(*hits, LineRect{x, y, w, h})
	_, sub := glassTextColors(dark)
	ui.Box(c.Key("tendedero-empty-hint")).Absolute().Left(x).Top(y).Size(w, h).Radius(16).Center().Material(glass.Glass{Native: true}).BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).Shadow(0, 4, 12, 0, ui.RGBA(0, 0, 0, 0.14)).Children(func() {
		ui.Text(c, "截屏或拖入文件，就会挂在这里").FontSize(12).FontWeight(500).TextColor(sub).NoWrap()
	})
}
func (a *AppController) renderDisconnectedGlassCapsule(c *ui.Context, dark bool, screenW float32, hits *[]LineRect) {
	w, h, x, y := float32(390), float32(46), (screenW-390)/2, LineRopeY(screenW/2, screenW)+20
	*hits = append(*hits, LineRect{x, y, w, h})
	fg, sub := glassTextColors(dark)
	ui.Row(c.Key("tendedero-disconnected")).Absolute().Left(x).Top(y).Size(w, h).Padding(0, 14).Gap(10).AlignItems(ui.Center).Radius(23).Material(glass.Glass{Native: true}).BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).Shadow(0, 6, 16, 0, ui.RGBA(0, 0, 0, 0.20)).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, "数据目录暂时失联").FontSize(11.5).Bold().TextColor(fg).NoWrap()
			ui.Text(c, a.store.DisconnectedPathText).FontSize(10).TextColor(sub).SingleLine().Ellipsis("…")
		})
		btn := ui.Box(c.Key("tendedero-reloc-btn")).Padding(5, 11).Radius(12).Background(ColorNotchWarn).Cursor(ui.CursorPointer)
		when(btn.Clicked(), a.openVueSettings)
		btn.Children(func() { ui.Text(c, "重新定位").FontSize(10.5).Bold().TextColor(ui.Hex("#FFFFFF")).NoWrap() })
	})
}
func (a *AppController) renderFallingCards(c *ui.Context, dark bool, scrollOffset float32) {
	if len(a.lineFalling) == 0 {
		return
	}
	now, needFrame := c.Now(), false
	for uid, fc := range a.lineFalling {
		dropY, rotDeg, opacity, done := FallMotionParams(fc.placement.TiltDeg, now.Sub(fc.startedAt))
		if done {
			delete(a.lineFalling, uid)
			continue
		}
		needFrame = true
		pl := fc.placement
		ui.Box(c.Key("line-fall-"+uid)).Absolute().Left(pl.Rect.X+scrollOffset).Top(pl.ClipY).Size(pl.Rect.W, LineCardOffsetBelowTop+pl.Rect.H).TransformOrigin(0.5, 0).Translate(0, dropY).Rotate(rotDeg).Opacity(opacity).Children(func() {
			a.renderCardBodyOnly(c, pl, fc.item, true, dark, false)
			renderTendederoClothespin(c, "fall-clip-"+uid, pl.Rect.W/2-LineClipW/2, 0, fc.pinned)
		})
	}
	when(needFrame, c.AnimationFrame)
}
func (a *AppController) renderTendederoTile(c *ui.Context, pl TilePlacement, screenW, scrollOffset float32, dark bool, descByKey map[string]plugin.NotchEntryDescriptor, hits *[]LineRect) {
	cx := pl.Rect.CenterX()
	edgeOpacity := clampOrd(min(cx, screenW-cx)/90.0, 0, 1)
	isItem := pl.Kind == LineTilePin || pl.Kind == LineTileFlow
	if edgeOpacity <= 0.02 || (isItem && a.isLineCardFlying(pl.UID)) {
		return
	}
	*hits = append(*hits, LineRect{pl.Rect.X, pl.ClipY, pl.Rect.W, pl.Rect.Bottom() - pl.ClipY})
	if pl.Kind == LineTileOverflow {
		a.renderOverflowGlassCapsule(c, pl, scrollOffset, dark, edgeOpacity)
		return
	}
	var item model.AssetItem
	var itemOK bool
	when(isItem, func() { item, itemOK = a.lineItemByUID(pl.UID) })
	now, reduce := c.Now(), notchReduceMotion()
	a.ensureLineAnimMaps()
	anim, seen := a.lineCardMotion[pl.Key]
	if !seen {
		anim = &lineCardAnim{firstSeenAt: now}
		a.lineCardMotion[pl.Key] = anim
	}
	var swingDeg float64
	animActive := false
	if !reduce {
		if aDeg, aAct := DampedPendulumAngle(lineArriveSwingDeg, lineArriveStiffness, lineArriveDamping, now.Sub(anim.firstSeenAt).Seconds()); aAct {
			swingDeg, animActive = swingDeg+aDeg, true
		}
		if !anim.nudgeAt.IsZero() {
			if el := now.Sub(anim.nudgeAt).Seconds(); el < 0 {
				animActive = true
			} else if nDeg, nAct := NudgeSwingAngle(anim.nudgeDeg, el); nAct {
				swingDeg, animActive = swingDeg+nDeg, true
			}
		}
	}
	showCopied := a.lineCopiedKey == pl.Key && now.Before(a.lineCopiedUntil)
	when(showCopied, func() { c.After(a.lineCopiedUntil.Sub(now)) })
	when(animActive, c.AnimationFrame)
	hanger := ui.Box(c.Key("line-hanger-" + pl.Key))
	posX, posY := pl.Rect.X, pl.ClipY
	if !reduce {
		posX = hanger.Spring("line-x-"+pl.Key, pl.Rect.X, tendederoGapSpring)
		posY = hanger.Spring("line-y-"+pl.Key, pl.ClipY, tendederoGapSpring)
	}
	hanger.Absolute().Left(posX+scrollOffset).Top(posY).Size(pl.Rect.W, LineCardOffsetBelowTop+pl.Rect.H+28).TransformOrigin(0.5, 0)
	dropY, arriveAlpha := float32(0), float32(1)
	if !reduce {
		if landedAt, ok := a.lineLandedAt[pl.UID]; isItem && ok {
			if el := now.Sub(landedAt); el < captureFlightFadeOutDur {
				t := float32(el) / float32(captureFlightFadeOutDur)
				arriveAlpha = 1 - (1-t)*(1-t)
				c.AnimationFrame()
			} else {
				delete(a.lineLandedAt, pl.UID)
			}
		} else {
			arrived := hanger.Spring("line-arrive-"+pl.Key, 1.0, ui.SpringOptions{Duration: 420 * time.Millisecond, Bounce: 0.28})
			dropY, arriveAlpha = -(1-arrived)*46, clampOrd(arrived, 0, 1)
		}
	}
	when(dropY != 0, func() { hanger.Translate(0, dropY) })
	if rotTotal := pl.TiltDeg + float32(swingDeg); rotTotal != 0 {
		hanger.Rotate(rotTotal)
	}
	if alpha := edgeOpacity * arriveAlpha; alpha < 0.999 {
		hanger.Opacity(alpha)
	}
	var cornerHit, cardClicked, cardDoubleClicked bool
	hanger.Children(func() {
		cardBox := ui.Box(c.Key("line-tile-"+pl.Key)).Absolute().Left(0).Top(LineCardOffsetBelowTop).Size(pl.Rect.W, pl.Rect.H).TransformOrigin(0.5, 0).Cursor(ui.CursorPointer)
		hoverT := cardBox.AnimateWith("line-hov-"+pl.Key, boolFloat(cardBox.Hovered()), 180*time.Millisecond, ui.EaseOut)
		if pressT := cardBox.AnimateWith("line-prs-"+pl.Key, boolFloat(cardBox.Pressed()), 240*time.Millisecond, ui.EaseInOut); !reduce {
			if scale := float32(1) + hoverT*0.035 - pressT*0.085; math.Abs(float64(scale-1)) > 0.001 {
				cardBox.Scale(scale, scale)
			}
		}
		cardBox.Radius(LineFrameRadius).Background(cardGlassFill(dark)).BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).
			Shadow(0, 5+hoverT*3, 10+hoverT*4, 0, ui.RGBA(0, 0, 0, 0.18+hoverT*0.08)).
			DrawOver(func(p *ui.Painter, r ui.Rect) { p.Stroke(r, ui.RGBA(0, 0, 0, 0.10), LineFrameRadius, 0.5) })
		when(isItem && a.lineDraggingUID != "" && a.lineDraggingUID == pl.UID, func() { cardBox.Opacity(0.45) })
		if isItem {
			cardBox.DragDataFrom(func() transfer.Data {
				if it, ok := a.lineItemByUID(pl.UID); ok {
					if a.startLineNativeDrag(pl, it) {
						return transfer.Data{}
					}
					a.lineDragActive, a.lineDraggingUID = true, pl.UID
					return a.makeLineTransferData(it)
				}
				return transfer.TextData(pl.UID)
			}, transfer.DragOptions{Operations: transfer.Copy, Done: func(transfer.Result) {
				when(!beginTendederoDragActive(), func() { a.lineDragActive, a.lineDraggingUID = false, ""; a.invalidateNotch() })
			}})
			cardBox.ContextMenu(func(m *ui.Menu) {
				if !itemOK {
					return
				}
				when(m.Item("放大预览").Chosen(), func() { a.openLinePreview(pl.UID) })
				when(m.Item("复制").Chosen(), func() { a.copyItemFromLine(item, pl.Key) })
				when(m.Item("在主窗查看").Chosen(), func() { a.view.SelectedItemID = item.ID; a.openVueItem(item.ID) })
				m.Separator()
				when(m.Item(pick(a.linePrefs().IsPinned(pl.UID), "取消固定", "固定到挂线左区")).Chosen(), func() { a.togglePinFromLine(pl.UID) })
				feat := pick(item.AssetTier == model.AssetTierAsset && item.Space != model.ItemSpaceCollection, "放回原始资料", "标精选 / 入藏")
				when(m.Item(feat).Chosen(), func() { a.toggleFeaturedFromLine(item) })
				m.Separator()
				when(m.Item("移出挂线（不删文件）").Chosen(), func() { a.dismissFromLineWithAnim(pl, item); a.setLineHint("已移出挂线，文件未动") })
				when(m.Item("清空最近截图").Chosen(), a.clearFlowFromLine)
				m.Separator()
				when(m.Item("移入废纸篓").Danger().Chosen(), func() { a.deleteItemFromLine(item) })
			})
		}
		cardBox.Children(func() {
			if pl.Kind == LineTileEntry {
				a.renderLineEntryGlassContent(c, pl, descByKey[pl.EntryKey], dark)
			} else {
				a.renderCardInnerContent(c, pl, item, itemOK, dark)
			}
			if isItem && itemOK && hoverT > 0.02 {
				pinned, cs := pl.Kind == LineTilePin, float32(0.6)+hoverT*0.4
				cornerBtn := ui.Box(c.Key("line-corner-"+pl.Key)).Absolute().Left(5).Top(5).Size(20, 20).Radius(10).Center().Background(cardGlassFill(dark)).BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).Shadow(0, 1, 4, 0, ui.RGBA(0, 0, 0, 0.22)).Opacity(hoverT).Scale(cs, cs).Cursor(ui.CursorPointer).Draw(func(p *ui.Painter, r ui.Rect) { drawCornerGlyph(p, r, pinned, dark) })
				when(cornerBtn.Clicked(), func() { cornerHit = true })
			}
		})
		cardDoubleClicked, cardClicked = cardBox.DoubleClicked(), cardBox.Clicked()
		renderTendederoClothespin(c, "line-clip-"+pl.Key, pl.Rect.W/2-LineClipW/2, 0, pl.Kind == LineTilePin)
		when(showCopied, func() {
			fg, _ := glassTextColors(dark)
			ui.Row(c.Key("line-copied-"+pl.Key)).Absolute().Left((pl.Rect.W-74)/2).Top(LineCardOffsetBelowTop+pl.Rect.H+6).Size(74, 22).Radius(11).Center().Gap(3).Background(cardGlassFill(dark)).BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).Shadow(0, 3, 8, 0, ui.RGBA(0, 0, 0, 0.18)).Children(func() {
				ui.Text(c, "✓ 已复制").FontSize(10.5).FontWeight(600).TextColor(fg).NoWrap()
			})
		})
	})
	if isItem && itemOK && cornerHit {
		a.lineFrameActionKey = pl.Key
		if pl.Kind == LineTilePin {
			a.togglePinFromLine(pl.UID)
		} else {
			a.dismissFromLineWithAnim(pl, item)
			a.setLineHint("已移出挂线，文件未动")
		}
		return
	}
	if pl.Kind == LineTileEntry {
		when(cardClicked, func() {
			if desc, ok := descByKey[pl.EntryKey]; ok {
				a.activateNotchEntry(desc, a.lineTileAnchor(pl))
			} else {
				a.openPrimarySurface()
			}
		})
		return
	}
	if !itemOK {
		return
	}
	if cardDoubleClicked {
		a.openLinePreview(pl.UID)
		return
	}
	when(cardClicked && a.lineFrameActionKey != pl.Key, func() { a.copyItemFromLine(item, pl.Key) })
}
func (a *AppController) renderCardBodyOnly(c *ui.Context, pl TilePlacement, item model.AssetItem, itemOK, dark, _ bool) {
	ui.Box(c.Key("fall-card-"+pl.Key)).Absolute().Left(0).Top(LineCardOffsetBelowTop).Size(pl.Rect.W, pl.Rect.H).Radius(LineFrameRadius).Background(cardGlassFill(dark)).BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).Shadow(0, 5, 10, 0, ui.RGBA(0, 0, 0, 0.22)).Children(func() {
		a.renderCardInnerContent(c, pl, item, itemOK, dark)
	})
}
func (a *AppController) renderCardInnerContent(c *ui.Context, pl TilePlacement, item model.AssetItem, itemOK, dark bool) {
	innerR, innerW, innerH := LineFrameRadius-LineFrameInset, max(float32(1), pl.Rect.W-LineFrameInset*2), max(float32(1), pl.Rect.H-LineFrameInset*2)
	ui.Box(c.Key("line-inner-"+pl.Key)).Absolute().Left(LineFrameInset).Top(LineFrameInset).Size(innerW, innerH).Radius(innerR).Clip().
		DrawOver(func(p *ui.Painter, r ui.Rect) { p.Stroke(r, ui.RGBA(255, 255, 255, 0.18), innerR, 0.5) }).Children(func() {
		if !itemOK {
			fg, _ := glassTextColors(dark)
			ui.Box(c).Fill().Center().Children(func() { ui.Text(c, "已移除").FontSize(10.5).TextColor(fg) })
			return
		}
		if isLineNoteItem(item) {
			renderTendederoNoteSheet(c, a.bitmaps, item, innerW, innerH, dark)
			return
		}
		if bmp := a.bitmaps.getForItem(item); bmp != nil {
			ui.Image(c, bmp).Size(innerW, innerH).Fit(ui.Cover).Clip()
		} else {
			renderFallbackFileSheet(c, item, innerW, innerH, dark)
		}
		when(item.Kind == model.AssetKindVideo, func() {
			ui.Box(c.Key("line-play-"+pl.Key)).Absolute().Left((innerW-28)/2).Top((innerH-28)/2).Size(28, 28).Radius(14).Background(cardGlassFill(dark)).BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).Shadow(0, 2, 6, 0, ui.RGBA(0, 0, 0, 0.24)).Draw(func(p *ui.Painter, r ui.Rect) { drawPlayTriangle(p, r, dark) })
		})
	})
}
func renderTendederoNoteSheet(c *ui.Context, cache *notchThumbCache, item model.AssetItem, w, h float32, dark bool) {
	u := max(float32(0.65), w/136.0)
	pageBG := pick(dark, ui.RGBA(30, 30, 30, 1), ui.Hex("#FFFFFF"))
	ink := pick(dark, ui.RGBA(245, 245, 245, 1), ui.RGBA(28, 28, 30, 1))
	soft := pick(dark, ui.RGBA(255, 255, 255, 0.75), ui.RGBA(61, 61, 65, 1))
	dotCol := pick(dark, ui.RGBA(107, 107, 107, 1), ui.RGBA(199, 194, 181, 1))
	linkCol := pick(dark, ui.RGBA(230, 180, 34, 1), ui.RGBA(201, 154, 0, 1))
	codeBG := pick(dark, ui.RGBA(43, 43, 46, 1), ui.RGBA(242, 242, 247, 1))
	ui.Column(c).Size(w, h).Background(pageBG).Children(func() {
		ui.Box(c).FillWidth().Height(9 * u).LinearGradient(ui.LinearGradient{Angle: 180, From: ui.RGBA(255, 226, 125, 1), To: ui.RGBA(248, 201, 60, 1)})
		ui.Box(c).FillWidth().Height(max(2, 4*u)).Draw(func(p *ui.Painter, r ui.Rect) {
			step, dotR, y := max(float32(3), 3.4*u), max(float32(0.6), 0.65*u), r.Y+r.H/2
			for x := r.X + 6*u; x <= r.X+r.W-6*u; x += step {
				p.Fill(ui.Rect{x - dotR, y - dotR, dotR * 2, dotR * 2}, dotCol, dotR)
			}
		})
		ui.Column(c).FillWidth().Grow(1).MinHeight(0).Padding(3*u, 8*u, 5*u, 8*u).Gap(2.5 * u).Children(func() {
			switch item.Kind {
			case model.AssetKindLink:
				host, p := parseLinkDisplay(item)
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(3 * u).Children(func() {
					ui.Text(c, "↗").FontSize(9.5 * u).Bold().TextColor(linkCol).NoWrap()
					ui.Text(c, host).FontSize(10.5 * u).Bold().TextColor(ink).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
				})
				if sub := pick(p != "", p, pick(strings.TrimSpace(item.Title) != host, strings.TrimSpace(item.Title), "")); sub != "" {
					ui.Text(c, sub).FontSize(8.2 * u).TextColor(soft).SingleLine().Ellipsis("…")
				}
			case model.AssetKindCode:
				snippet := firstNonEmpty(item.Note, cache.textExcerpt(item.LocalFilePath), item.Title)
				ui.Box(c).FillWidth().Grow(1).MinHeight(0).Padding(4 * u).Radius(4 * u).Background(codeBG).Clip().Children(func() { ui.Text(c, snippet).Font("Menlo").FontSize(7.5 * u).TextColor(ink) })
			default:
				title, body := strings.TrimSpace(item.Title), strings.TrimSpace(item.Note)
				when(body == "" && item.LocalFilePath != "", func() { body = cache.textExcerpt(item.LocalFilePath) })
				when(title != "", func() { ui.Text(c, title).FontSize(10.5 * u).Bold().TextColor(ink).SingleLine().Ellipsis("…") })
				when(body != "", func() {
					ui.Box(c).FillWidth().Grow(1).MinHeight(0).Clip().Children(func() { ui.Text(c, body).FontSize(8.3 * u).TextColor(soft) })
				})
			}
			ui.Box(c).Grow(1).MinHeight(0)
			ui.Text(c, formatNoteDate(item.CreatedAt)).FontSize(7.4 * u).TextColor(ui.RGBA(142, 142, 147, 1)).NoWrap()
		})
	})
}
func renderFallbackFileSheet(c *ui.Context, item model.AssetItem, w, h float32, dark bool) {
	fg, sub := glassTextColors(dark)
	ext := firstNonEmpty(strings.ToUpper(strings.TrimPrefix(item.Ext, ".")), "FILE")
	ui.Column(c).Size(w, h).Padding(10, 10, 8, 10).Gap(6).Background(pick(dark, ui.Hex("#242426"), ui.Hex("#F5F5F7"))).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Grow(1).MinHeight(0)
		ui.Box(c).Padding(3, 8).Radius(6).Background(pick(dark, ui.RGBA(255, 255, 255, 0.12), ui.RGBA(0, 0, 0, 0.08))).Children(func() { ui.Text(c, ext).FontSize(10).Bold().TextColor(fg).NoWrap() })
		ui.Text(c, firstNonEmpty(item.Title, ext)).FontSize(10.5).FontWeight(500).TextColor(sub).SingleLine().Ellipsis("…")
		ui.Box(c).Grow(1).MinHeight(0)
	})
}
func (a *AppController) renderLineEntryGlassContent(c *ui.Context, pl TilePlacement, desc plugin.NotchEntryDescriptor, dark bool) {
	innerR, innerW, innerH := LineFrameRadius-LineFrameInset, max(float32(1), pl.Rect.W-LineFrameInset*2), max(float32(1), pl.Rect.H-LineFrameInset*2)
	fg, sub := glassTextColors(dark)
	accent, title := lineAccentColor(pl.Style), firstNonEmpty(desc.Title, pl.EntryKey)
	var (
		badge    int
		summary  string
		progress *float64
	)
	if mgr := a.currentPluginManager(); mgr != nil {
		if st, ok := mgr.EntryRuntimeState(pl.EntryKey); ok {
			summary, progress = st.Summary, st.Progress
			when(st.Badge != nil, func() { badge = *st.Badge })
		}
	}
	ui.Box(c.Key("line-entry-inner-"+pl.Key)).Absolute().Left(LineFrameInset).Top(LineFrameInset).Size(innerW, innerH).Radius(innerR).Background(pick(dark, ui.RGBA(28, 28, 30, 0.56), ui.RGBA(255, 255, 255, 0.52))).Clip().
		DrawOver(func(p *ui.Painter, r ui.Rect) { p.Stroke(r, ui.RGBA(255, 255, 255, 0.18), innerR, 0.5) }).Children(func() {
		switch pl.Style.Size {
		case TileSizeS:
			ui.Column(c).Fill().Center().Gap(2).Padding(11, 4, 4, 4).Children(func() {
				drawEntryIconBox(c, desc.IconName, title, accent, fg, 20)
				ui.Text(c, title).FontSize(9.5).FontWeight(600).TextColor(fg).SingleLine().Ellipsis("…")
			})
		case TileSizeL:
			ui.Row(c).Fill().Padding(12, 12, 8, 12).Gap(10).AlignItems(ui.Center).Children(func() {
				drawEntryIconBox(c, desc.IconName, title, accent, fg, 26)
				ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
					ui.Text(c, title).FontSize(12).Bold().TextColor(fg).SingleLine().Ellipsis("…")
					if progress != nil {
						pct := clampOrd(*progress, 0, 1)
						ui.Box(c).FillWidth().Height(5).Radius(2.5).Background(fg.Alpha(0.14)).Children(func() { ui.Box(c).Width(float32(pct) * 100).FillHeight().Radius(2.5).Background(accent) })
					} else {
						ui.Text(c, firstNonEmpty(summary, "轻点打开")).FontSize(10).TextColor(sub).SingleLine().Ellipsis("…")
					}
				})
			})
		default:
			ui.Column(c).Fill().Center().Padding(12, 6, 6, 6).Gap(4).Children(func() {
				drawEntryIconBox(c, desc.IconName, title, accent, fg, 22)
				ui.Text(c, title).FontSize(11).FontWeight(600).TextColor(fg).SingleLine().Ellipsis("…")
			})
		}
		when(badge > 0, func() {
			ui.Box(c).Absolute().Top(4).Right(4).MinWidth(16).Height(16).Padding(0, 4).Radius(8).Background(accent).Center().Children(func() {
				ui.Text(c, pick(badge > 99, "99+", fmt.Sprintf("%d", badge))).FontSize(9).Bold().TextColor(ui.Hex("#FFFFFF")).NoWrap()
			})
		})
	})
}
func drawEntryIconBox(c *ui.Context, iconName, title string, accent, fg ui.Color, size float32) {
	if iconName == "diary.svg" {
		iconName = "journal"
	}
	box := ui.Box(c).Size(size, size).Radius(size / 3).Background(accent.Alpha(0.16)).Center()
	switch iconName {
	case "main", "journal", "quicknote", "search":
		box.Draw(func(p *ui.Painter, r ui.Rect) { drawBuiltinEntryGlyph(p, r, iconName, accent) })
	default:
		box.Children(func() {
			ui.Text(c, strings.ToUpper(entryInitial(title))).FontSize(size * 0.5).Bold().TextColor(fg).NoWrap()
		})
	}
}
func drawBuiltinEntryGlyph(p *ui.Painter, r ui.Rect, name string, col ui.Color) {
	cx, cy, s := r.X+r.W/2, r.Y+r.H/2, min(r.W, r.H)*0.28
	switch name {
	case "main":
		g, gap := s*0.85, s*0.22
		for _, off := range [][2]float32{{-g - gap/2, -g - gap/2}, {gap / 2, -g - gap/2}, {-g - gap/2, gap / 2}, {gap / 2, gap / 2}} {
			p.Fill(ui.Rect{cx + off[0], cy + off[1], g, g}, col, 1.8)
		}
	case "journal":
		p.Stroke(ui.Rect{cx - s, cy - s*1.1, s * 2, s * 2.2}, col, 2.2, 1.4)
		p.Line(cx-s*0.55, cy-s*0.3, cx+s*0.55, cy-s*0.3, 1.2, col)
		p.Line(cx-s*0.55, cy+s*0.35, cx+s*0.35, cy+s*0.35, 1.2, col)
	case "quicknote":
		path := &ui.Path{}
		path.MoveTo(cx-s*0.7, cy+s*0.7)
		path.LineTo(cx+s*0.65, cy-s*0.65)
		p.StrokePath(path, 1.8, col)
		p.Fill(ui.Rect{cx - s*0.95, cy + s*0.45, 3, 3}, col, 1.5)
	case "search":
		cr := s * 0.8
		p.Stroke(ui.Rect{cx - s*0.95, cy - s*0.95, cr * 2, cr * 2}, col, cr, 1.5)
		h := &ui.Path{}
		h.MoveTo(cx+s*0.35, cy+s*0.35)
		h.LineTo(cx+s*0.95, cy+s*0.95)
		p.StrokePath(h, 1.6, col)
	}
}
func drawCornerGlyph(p *ui.Painter, r ui.Rect, unpin, dark bool) {
	col, cx, cy := pick(dark, ui.Hex("#F5F5F7"), ui.Hex("#1D1D1F")), r.X+r.W/2, r.Y+r.H/2
	if unpin {
		p.Stroke(ui.Rect{cx - 3.5, cy - 3.5, 7, 7}, col, 3.5, 1.3)
		slash := &ui.Path{}
		slash.MoveTo(cx-3.2, cy-3.2)
		slash.LineTo(cx+3.2, cy+3.2)
		p.StrokePath(slash, 1.35, col)
		return
	}
	const arm float32 = 3.2
	cross := &ui.Path{}
	cross.MoveTo(cx-arm, cy-arm)
	cross.LineTo(cx+arm, cy+arm)
	cross.MoveTo(cx+arm, cy-arm)
	cross.LineTo(cx-arm, cy+arm)
	p.StrokePath(cross, 1.5, col)
}
func drawPlayTriangle(p *ui.Painter, r ui.Rect, dark bool) {
	cx, cy := r.X+r.W/2+1, r.Y+r.H/2
	tri := &ui.Path{}
	tri.MoveTo(cx-4, cy-5)
	tri.LineTo(cx+5, cy)
	tri.LineTo(cx-4, cy+5)
	tri.Close()
	p.FillPath(tri, pick(dark, ui.Hex("#F5F5F7"), ui.Hex("#1D1D1F")))
}
func (a *AppController) renderOverflowGlassCapsule(c *ui.Context, pl TilePlacement, scrollOffset float32, dark bool, opacity float32) {
	fg, _ := glassTextColors(dark)
	capBox := ui.Box(c.Key("line-ov-" + pl.Key))
	posX, posY := pl.Rect.X, pl.Rect.Y
	if !notchReduceMotion() {
		posX = capBox.Spring("line-ov-x-"+pl.Key, pl.Rect.X, tendederoGapSpring)
		posY = capBox.Spring("line-ov-y-"+pl.Key, pl.Rect.Y, tendederoGapSpring)
	}
	capBox.Absolute().Left(posX+scrollOffset).Top(posY).Size(pl.Rect.W, pl.Rect.H).Radius(pl.Rect.H/2).Center().Cursor(ui.CursorPointer).Material(glass.Glass{Native: true}).BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).Shadow(0, 4, 12, 0, ui.RGBA(0, 0, 0, 0.16)).Opacity(opacity)
	when(capBox.Clicked(), func() { a.openVueLineFilter(pick(pl.Key == "overflow-left", "pins", "recent")) })
	capBox.Children(func() { ui.Text(c, fmt.Sprintf("+%d", pl.OverflowCount)).FontSize(12).Bold().TextColor(fg).NoWrap() })
}
func (a *AppController) lineTileAnchor(pl TilePlacement) miniAnchor {
	return miniAnchor{a.linePanelOriginX + pl.Rect.X, a.linePanelOriginY + pl.Rect.Y, pl.Rect.W, pl.Rect.H}
}
func lineAccentColor(st TileStyle) ui.Color {
	if c := normalizeHex(st.Accent); c != "" {
		return ui.Hex(c)
	}
	return ColorNotchAccent
}
func entryInitial(title string) string {
	for _, r := range title {
		return string(r)
	}
	return "?"
}
func parseLinkDisplay(item model.AssetItem) (string, string) {
	if u, err := url.Parse(firstNonEmpty(item.SourceURL, item.Note)); err == nil && u.Host != "" {
		return strings.TrimPrefix(u.Host, "www."), pick(u.Path != "" && u.Path != "/", u.Path, "")
	}
	return firstNonEmpty(item.Title, "链接"), ""
}
func formatNoteDate(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	loc, now := t.Local(), time.Now().Local()
	ly, lm, ld := loc.Date()
	if ny, nm, nd := now.Date(); ly == ny && lm == nm && ld == nd {
		return fmt.Sprintf("今天 %02d:%02d", loc.Hour(), loc.Minute())
	}
	if yy, ym, yd := now.AddDate(0, 0, -1).Date(); ly == yy && lm == ym && ld == yd {
		return fmt.Sprintf("昨天 %02d:%02d", loc.Hour(), loc.Minute())
	}
	return fmt.Sprintf("%d月%d日", int(lm), ld)
}
