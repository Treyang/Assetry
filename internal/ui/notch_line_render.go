package appui

import (
	"assetry/internal/core"
	"assetry/internal/core/capture"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/facade"
	"assetry/internal/plugin"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"hash/fnv"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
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
func styleGlassCard(el ui.Element, r float32, dark bool) ui.Element {
	return el.Radius(r).Background(cardGlassFill(dark)).BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark))
}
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
		styleGlassCard(cardBox, LineFrameRadius, dark).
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
				cornerBtn := styleGlassCard(ui.Box(c.Key("line-corner-"+pl.Key)).Absolute().Left(5).Top(5).Size(20, 20).Center(), 10, dark).Shadow(0, 1, 4, 0, ui.RGBA(0, 0, 0, 0.22)).Opacity(hoverT).Scale(cs, cs).Cursor(ui.CursorPointer).Draw(func(p *ui.Painter, r ui.Rect) { drawCornerGlyph(p, r, pinned, dark) })
				when(cornerBtn.Clicked(), func() { cornerHit = true })
			}
		})
		cardDoubleClicked, cardClicked = cardBox.DoubleClicked(), cardBox.Clicked()
		renderTendederoClothespin(c, "line-clip-"+pl.Key, pl.Rect.W/2-LineClipW/2, 0, pl.Kind == LineTilePin)
		when(showCopied, func() {
			fg, _ := glassTextColors(dark)
			styleGlassCard(ui.Row(c.Key("line-copied-"+pl.Key)).Absolute().Left((pl.Rect.W-74)/2).Top(LineCardOffsetBelowTop+pl.Rect.H+6).Size(74, 22).Center().Gap(3), 11, dark).Shadow(0, 3, 8, 0, ui.RGBA(0, 0, 0, 0.18)).Children(func() {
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
	styleGlassCard(ui.Box(c.Key("fall-card-"+pl.Key)).Absolute().Left(0).Top(LineCardOffsetBelowTop).Size(pl.Rect.W, pl.Rect.H), LineFrameRadius, dark).Shadow(0, 5, 10, 0, ui.RGBA(0, 0, 0, 0.22)).Children(func() { a.renderCardInnerContent(c, pl, item, itemOK, dark) })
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
	when(iconName == "diary.svg", func() { iconName = "journal" })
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

const maxRetainedLineDragCopies = 20

type lineRecentEntry struct {
	UID, ID       string
	CreatedAtNano int64
}
type lineCardAnim struct {
	firstSeenAt, nudgeAt time.Time
	nudgeDeg             float64
}
type lineFallingCard struct {
	startedAt time.Time
	placement TilePlacement
	item      model.AssetItem
	pinned    bool
}
type miniAnchor struct{ X, Y, W, H float32 }

func (a *AppController) linePrefs() NotchLinePrefs {
	a.ensurePrefs()
	return normalizeNotchLinePrefs(a.prefs.Notch.Line)
}
func (a *AppController) saveLinePrefs(mut func(*NotchLinePrefs)) {
	a.ensurePrefs()
	line := normalizeNotchLinePrefs(a.prefs.Notch.Line)
	mut(&line)
	a.prefs.Notch.Line = normalizeNotchLinePrefs(line)
	a.schedulePreferencesSave()
	a.syncNotchWindowBounds()
	a.invalidateNotch()
}
func (a *AppController) availableNotchEntries() []plugin.NotchEntryDescriptor {
	seen, out := map[string]bool{}, []plugin.NotchEntryDescriptor(nil)
	add := func(list []plugin.NotchEntryDescriptor) {
		for _, d := range list {
			when(d.Key != "" && !seen[d.Key], func() { seen[d.Key], out = true, append(out, d) })
		}
	}
	add(builtinNotchEntries())
	when(a.currentPluginManager() != nil, func() { add(a.currentPluginManager().NotchEntryDescriptors()) })
	return out
}
func (a *AppController) orderedEnabledEntries() []plugin.NotchEntryDescriptor {
	line := a.linePrefs()
	type ranked struct {
		desc plugin.NotchEntryDescriptor
		idx  int
	}
	var list []ranked
	for i, d := range a.availableNotchEntries() {
		when(line.EntryEnabled(d.Key), func() { list = append(list, ranked{d, i}) })
	}
	sort.SliceStable(list, func(i, j int) bool {
		oi, oj := line.EntryOrder(list[i].desc.Key), line.EntryOrder(list[j].desc.Key)
		return pick(oi != oj, oi < oj, list[i].idx < list[j].idx)
	})
	out := make([]plugin.NotchEntryDescriptor, len(list))
	for i, r := range list {
		out[i] = r.desc
	}
	return out
}
func (a *AppController) screenshotsMountID() int64 {
	if a != nil && a.store != nil {
		if m, ok := a.store.ScreenshotsMount(); ok {
			return m.ID
		}
	}
	return 0
}
func isLineScreenshotItem(item model.AssetItem, screenshotsMountID int64) bool {
	if item.Kind != model.AssetKindImage && item.Kind != model.AssetKindVideo {
		return false
	}
	if screenshotsMountID > 0 && item.MountID == screenshotsMountID {
		return true
	}
	for _, tag := range item.Tags {
		if c := strings.TrimPrefix(strings.TrimSpace(tag), "#"); c == "截图" || strings.EqualFold(c, "screenshot") {
			return true
		}
	}
	return false
}
func (a *AppController) lineRecentEntries() []lineRecentEntry {
	if a.store == nil || a.view == nil {
		return nil
	}
	rev := a.store.ReadRevision()
	if a.view.lineRecentRev == rev && a.view.lineRecent != nil {
		return a.view.lineRecent
	}
	shotID, items := a.screenshotsMountID(), a.store.ReadItemsView()
	sorted := make([]model.AssetItem, 0, len(items))
	for _, it := range items {
		when(isLineScreenshotItem(it, shotID), func() { sorted = append(sorted, it) })
	}
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].CreatedAt.After(sorted[j].CreatedAt) })
	n := min(120, len(sorted))
	out := make([]lineRecentEntry, n)
	for i, it := range sorted[:n] {
		out[i] = lineRecentEntry{it.UID, it.ID, it.CreatedAt.UnixNano()}
	}
	a.view.lineRecentRev, a.view.lineRecent = rev, out
	return out
}
func (a *AppController) lineItemDimensions(item model.AssetItem) (float32, float32, bool) {
	isNote := isLineNoteItem(item)
	if item.PixelWidth > 0 && item.PixelHeight > 0 {
		return float32(item.PixelWidth), float32(item.PixelHeight), isNote
	}
	if a.bitmaps != nil {
		if bw, bh := a.bitmaps.cachedSize(strings.TrimSpace(item.ThumbPath)); bw > 0 && bh > 0 {
			return bw, bh, isNote
		}
		if item.Kind == model.AssetKindImage {
			if bw, bh := a.bitmaps.cachedSize(strings.TrimSpace(item.LocalFilePath)); bw > 0 && bh > 0 {
				return bw, bh, isNote
			}
		}
	}
	return 0, 0, isNote
}
func isLineNoteItem(item model.AssetItem) bool {
	return item.Kind == model.AssetKindNote || item.Kind == model.AssetKindLink || item.Kind == model.AssetKindText || item.Kind == model.AssetKindCode
}
func (a *AppController) buildLineLayout(screenW float32) LineLayoutResult {
	line := a.linePrefs()
	dismissed, shotID := line.DismissedSet(), a.screenshotsMountID()
	var (
		entries      []LineEntryInput
		pins, recent []LineItemInput
	)
	for _, d := range a.orderedEnabledEntries() {
		entries = append(entries, LineEntryInput{d.Key, line.EntryStyle(d.Key, pluginTileStyle(d.DefaultStyle))})
	}
	if a.store != nil {
		for _, uid := range line.Pins {
			falling := a.lineGapUIDs[uid]
			if !falling && dismissed[uid] {
				continue
			}
			if item, ok := a.store.ItemByUID(uid); ok && isLineScreenshotItem(item, shotID) {
				iw, ih, isNote := a.lineItemDimensions(item)
				pins = append(pins, LineItemInput{uid, line.ItemStyle(uid), item.CreatedAt.UnixNano(), iw, ih, isNote, falling})
			}
		}
	}
	for _, r := range a.lineRecentEntries() {
		var iw, ih float32
		var isNote bool
		if item, ok := a.lineItemByUID(r.UID); ok {
			iw, ih, isNote = a.lineItemDimensions(item)
		}
		recent = append(recent, LineItemInput{r.UID, line.ItemStyle(r.UID), r.CreatedAtNano, iw, ih, isNote, a.lineGapUIDs[r.UID]})
	}
	res := LayoutNotchLine(LineLayoutInput{ScreenW: screenW, Entries: entries, Pins: pins, Recent: recent, ClearedAtNano: line.ClearedAt, Dismissed: dismissed, ScrollX: a.lineScroll.X, FlowSides: a.lineFlowSides})
	a.lineFlowSides = res.AssignedFlowSides
	return res
}
func (a *AppController) hasLineVisibleContent() bool {
	if len(a.orderedEnabledEntries()) > 0 {
		return true
	}
	for _, pl := range a.buildLineLayout(max(float32(1440), a.lineScreenW)).Placements {
		if !pl.Falling {
			return true
		}
	}
	return false
}
func (a *AppController) lineExpandedWindowSize(screenW float32) (int, int, LineLayoutResult) {
	screenW = posOr(screenW, float32(1440))
	layout := a.buildLineLayout(screenW)
	h := int(layout.WindowHeight)
	when(a.view != nil && a.view.NotchState.Kind == NotchOrganizeToast, func() { h += int(NotchOrganizeHeight) + 28 + pick(a.organizeEditor != organizeEditorNone, 44, 0) })
	when(a.view != nil && a.view.NotchState.Kind == NotchDropTarget, func() { h = max(h, int(NotchDropHeight)+56) })
	return int(screenW), max(210, h), layout
}
func (a *AppController) ensureLineAnimMaps() {
	when(a.lineCardMotion == nil, func() { a.lineCardMotion = make(map[string]*lineCardAnim) })
	when(a.lineFalling == nil, func() { a.lineFalling = make(map[string]*lineFallingCard) })
	when(a.lineGapUIDs == nil, func() { a.lineGapUIDs = make(map[string]bool) })
}
func (a *AppController) nudgeLineCard(key string, deg float64, now time.Time) {
	a.ensureLineAnimMaps()
	st, ok := a.lineCardMotion[key]
	if !ok {
		st = &lineCardAnim{firstSeenAt: now.Add(-10 * time.Second)}
		a.lineCardMotion[key] = st
	}
	st.nudgeAt, st.nudgeDeg = now, deg
}
func (a *AppController) closeLineGaps() {
	if len(a.lineGapUIDs) == 0 && len(a.lineFalling) == 0 {
		return
	}
	now, changed := time.Now(), false
	for uid, fc := range a.lineFalling {
		when(now.Sub(fc.startedAt) >= lineFallDuration, func() { delete(a.lineFalling, uid); delete(a.lineGapUIDs, uid); changed = true })
	}
	when(len(a.lineFalling) == 0 && len(a.lineGapUIDs) > 0, func() { clear(a.lineGapUIDs); changed = true })
	when(changed, a.invalidateNotch)
}
func (a *AppController) lineItemByUID(uid string) (model.AssetItem, bool) {
	if a.store == nil {
		return model.AssetItem{}, false
	}
	return a.store.ItemByUID(strings.TrimSpace(uid))
}
func (a *AppController) setLineHint(text string) {
	when(a.view != nil, func() { a.view.NotchStatusHint = text })
}
func (a *AppController) dismissFromLineWithAnim(pl TilePlacement, item model.AssetItem) bool {
	if !notchReduceMotion() && pl.UID != "" {
		a.ensureLineAnimMaps()
		a.lineGapUIDs[pl.UID] = true
		if a.appReady {
			a.startCaptureFall(pl, item)
		} else {
			a.lineFalling[pl.UID] = &lineFallingCard{time.Now(), pl, item, pl.Kind == LineTilePin}
		}
	}
	return a.dismissFromLine(pl.UID)
}
func dropStr(in []string, v string) []string {
	return slices.DeleteFunc(slices.Clone(in), func(s string) bool { return s == v })
}
func (a *AppController) dismissFromLine(uid string) bool {
	if uid = strings.TrimSpace(uid); uid == "" {
		return false
	}
	a.saveLinePrefs(func(l *NotchLinePrefs) { l.Dismissed = append(l.Dismissed, uid); l.Pins = dropStr(l.Pins, uid) })
	when(a.linePendingDeleteUID == uid, func() { a.linePendingDeleteUID = "" })
	return true
}
func (a *AppController) togglePinFromLine(uid string) bool {
	if uid = strings.TrimSpace(uid); uid == "" {
		return false
	}
	line := a.linePrefs()
	if line.IsPinned(uid) {
		a.saveLinePrefs(func(l *NotchLinePrefs) { l.Pins = dropStr(l.Pins, uid) })
		a.setLineHint("已取消固定")
		return true
	}
	if len(line.Pins) >= maxLinePins {
		a.setLineHint(fmt.Sprintf("挂线固定项已满（%d），请先取消一个再固定", maxLinePins))
		a.invalidateNotch()
		return false
	}
	a.saveLinePrefs(func(l *NotchLinePrefs) { l.Pins = append(l.Pins, uid) })
	a.setLineHint("已固定到挂线左区")
	return true
}
func (a *AppController) clearDismissedFromLine() {
	a.saveLinePrefs(func(l *NotchLinePrefs) { l.Dismissed = nil })
	a.setLineHint("已重置已隐藏的挂线项")
}
func (a *AppController) clearFlowFromLine() {
	a.saveLinePrefs(func(l *NotchLinePrefs) { l.ClearedAt = time.Now().UnixNano() })
	a.setLineHint("最近截图已清空，新截屏会重新挂上")
}
func (a *AppController) toggleFeaturedFromLine(item model.AssetItem) {
	if a.store == nil {
		return
	}
	if item.Space == model.ItemSpaceCollection {
		inbox, ok := a.store.InboxMount()
		if !ok {
			a.setLineHint("「全部」目录不可用，暂时无法转存")
			a.invalidateNotch()
			return
		}
		if _, err := a.store.SaveCollectionGroupToAsset(item.ID, inbox.UID); err != nil {
			a.setLineHint("转存为资产失败：" + err.Error())
			a.invalidateNotch()
			return
		}
		a.dismissFromLine(item.UID)
		a.setLineHint("已转存为资产")
		a.notifyVueStateChanged("line:save-collection")
		a.invalidateAll()
		return
	}
	target := pick(item.AssetTier == model.AssetTierAsset, model.AssetTierSource, model.AssetTierAsset)
	if err := a.store.SetItemsAssetTier([]string{item.ID}, target); err != nil {
		a.setLineHint("切换精选状态失败：" + err.Error())
		a.invalidateNotch()
		return
	}
	a.setLineHint(pick(target == model.AssetTierAsset, "已标为精选资产", "已放回原始资料"))
	a.notifyVueStateChanged("line:tier")
	a.invalidateAll()
}
func (a *AppController) deleteItemFromLine(item model.AssetItem) {
	if a.store == nil {
		return
	}
	var fallPl *TilePlacement
	if a.appReady && !notchReduceMotion() {
		layout := a.buildLineLayout(posOr(a.lineScreenW, float32(1440)))
		for i := range layout.Placements {
			if layout.Placements[i].UID == item.UID && !layout.Placements[i].Falling {
				pl := layout.Placements[i]
				fallPl = &pl
				break
			}
		}
	}
	finish := func() {
		when(fallPl != nil, func() { a.startCaptureFall(*fallPl, item) })
		a.linePendingDeleteUID = ""
		a.saveLinePrefs(func(l *NotchLinePrefs) { l.Pins = dropStr(l.Pins, item.UID) })
		a.setLineHint("已移入废纸篓，可按 Cmd+Z 撤回")
		a.notifyVueStateChanged("line:delete")
		a.invalidateAll()
	}
	if a.linePendingDeleteUID == item.UID {
		if a.store.ConfirmPendingInPlaceDelete() == core.DeletePerformed {
			finish()
			return
		}
		a.linePendingDeleteUID = ""
		a.setLineHint("删除未执行：废纸篓不可用或索引写入失败，现场已保留")
		a.invalidateNotch()
		return
	}
	switch a.store.DeleteItemGroup(item.ID) {
	case core.DeletePerformed:
		finish()
	case core.DeleteNeedsInPlaceConfirm:
		a.linePendingDeleteUID = item.UID
		a.setLineHint(fmt.Sprintf("「%s」含库内原文件，再点一次移入废纸篓确认", firstNonEmpty(item.Title, "该条目")))
		a.invalidateNotch()
	default:
		a.setLineHint("删除未执行：文件夹离线或只读保护，现场已保留")
		a.invalidateNotch()
	}
}
func (a *AppController) undoLineDelete() {
	if a.store == nil || !a.store.HasUndoableDelete() {
		return
	}
	a.setLineHint(pick(a.store.UndoLastDelete() != nil, "已撤回删除", "撤回失败：原文件位置可能已被占用"))
	a.notifyVueStateChanged("line:undo-delete")
	a.invalidateAll()
}
func (a *AppController) copyItemFromLine(item model.AssetItem, tileKey string) {
	copied := false
	if item.Kind != model.AssetKindLink && item.LocalFilePath != "" {
		if _, err := os.Stat(item.LocalFilePath); err == nil {
			if d, err := transfer.FileData(item.LocalFilePath); err == nil {
				copied = mygo.Clipboard.Write(d) == nil
			}
		}
	}
	if !copied {
		func() {
			defer func() { _ = recover() }()
			mygo.Clipboard.WriteText(firstNonEmpty(primaryCopyText(item), item.LocalFilePath))
			copied = true
		}()
	}
	if copied {
		now := time.Now()
		a.lineCopiedKey, a.lineCopiedUntil = tileKey, now.Add(lineCopiedFlashDur)
		when(!notchReduceMotion() && tileKey != "", func() { a.nudgeLineCard(tileKey, 3.0, now) })
		a.setLineHint("已复制到剪贴板")
	} else {
		a.setLineHint("复制失败，请稍后再试")
	}
	a.invalidateNotch()
}
func (a *AppController) makeLineTransferData(item model.AssetItem) transfer.Data {
	if item.Kind == model.AssetKindLink {
		if item.SourceURL != "" {
			if d, err := transfer.URLData(item.SourceURL); err == nil {
				return d
			}
		}
		return transfer.TextData(primaryCopyText(item))
	}
	if fp, _ := a.prepareLineDragFile(item); fp != "" {
		if d, err := transfer.FileData(fp); err == nil {
			return d
		}
	}
	return transfer.TextData(primaryCopyText(item))
}
func (a *AppController) isManagedLineFile(item model.AssetItem) bool {
	if strings.Contains(strings.ToLower(item.Storage), "managed") {
		return true
	}
	if a.store == nil || a.store.HubDataDir() == "" || item.LocalFilePath == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(a.store.HubDataDir()), filepath.Clean(item.LocalFilePath))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
func (a *AppController) prepareLineDragFile(item model.AssetItem) (filePath, previewPath string) {
	if item.LocalFilePath != "" {
		if _, err := os.Stat(item.LocalFilePath); err == nil {
			filePath = item.LocalFilePath
			if a.isManagedLineFile(item) {
				if tmpPath, err := a.stageLineDragCopy(item.LocalFilePath); err == nil && tmpPath != "" {
					filePath = tmpPath
				}
			}
		}
	}
	if tp := strings.TrimSpace(item.ThumbPath); tp != "" {
		if _, err := os.Stat(tp); err == nil {
			previewPath = tp
		}
	}
	when(previewPath == "" && item.Kind == model.AssetKindImage, func() { previewPath = filePath })
	return filePath, previewPath
}
func (a *AppController) containsStagedDragPath(paths []string) bool {
	base := filepath.Clean(a.lineDragTempDir) + string(filepath.Separator)
	for _, p := range paths {
		if (a.facadeSvc != nil && a.facadeSvc.IsDisplayCopy(p)) || (a.lineDragTempDir != "" && strings.HasPrefix(filepath.Clean(p), base)) {
			return true
		}
	}
	return false
}
func (a *AppController) startVueItemDrag(itemIDs []string, cardW, cardH float32) (bool, error) {
	if !winAlive(a.vueWin) || a.store == nil || len(itemIDs) == 0 {
		return false, nil
	}
	filePaths := make([]string, 0, len(itemIDs))
	previewPath := ""
	for _, id := range itemIDs {
		item, ok := a.store.ItemByID(id)
		if !ok {
			continue
		}
		if item.LocalFilePath == "" {
			item.LocalFilePath = a.store.ItemAbsPath(item)
		}
		fp, pp := a.prepareLineDragFile(item)
		if fp == "" {
			continue
		}
		filePaths = append(filePaths, fp)
		if previewPath == "" && pp != "" {
			previewPath = pp
		}
	}
	return a.startVueFileDrag(filePaths, previewPath, cardW, cardH)
}
func (a *AppController) startVueFileDrag(filePaths []string, previewPath string, cardW, cardH float32) (bool, error) {
	if !winAlive(a.vueWin) || len(filePaths) == 0 {
		return false, nil
	}
	a.vueDragActive = true
	if !beginNativeFilesDrag(a.vueWin, filePaths, previewPath, cardW, cardH, func(uint) { a.vueDragActive = false }) {
		a.vueDragActive = false
		return false, nil
	}
	return true, nil
}
func (a *AppController) startLineNativeDrag(pl TilePlacement, item model.AssetItem) bool {
	filePath, previewPath := a.prepareLineDragFile(item)
	if filePath == "" {
		return false
	}
	a.lineDragActive, a.lineDraggingUID = true, pl.UID
	if !beginTendederoFileDrag(a.notchWin, filePath, previewPath, pl.PhotoW, pl.PhotoH, func(uint) { a.lineDragActive, a.lineDraggingUID = false, ""; a.invalidateNotch() }) {
		a.lineDragActive, a.lineDraggingUID = false, ""
		return false
	}
	when(winAlive(a.notchWin), func() { a.notchWin.SetIgnoreMouseEvents(true) })
	a.invalidateNotch()
	return true
}
func (a *AppController) stageLineDragCopy(src string) (string, error) {
	if a.lineDragTempDir == "" {
		dir, err := os.MkdirTemp("", "assetry-line-drag-*")
		if err != nil {
			return "", err
		}
		a.lineDragTempDir = dir
	}
	a.lineDragSeq++
	sub := filepath.Join(a.lineDragTempDir, fmt.Sprintf("%d", a.lineDragSeq))
	if err := os.MkdirAll(sub, 0o700); err != nil {
		return "", err
	}
	dst := filepath.Join(sub, filepath.Base(src))
	if _, err := libfs.CloneOrCopyFile(src, dst); err != nil {
		_ = os.RemoveAll(sub)
		return "", err
	}
	a.lineDragDirs = append(a.lineDragDirs, sub)
	for len(a.lineDragDirs) > maxRetainedLineDragCopies {
		_ = os.RemoveAll(a.lineDragDirs[0])
		a.lineDragDirs = a.lineDragDirs[1:]
	}
	return dst, nil
}
func (a *AppController) cleanupLineDragTemp() {
	if a.facadeSvc != nil {
		if err := a.facadeSvc.CleanupDisplayFiles(); err != nil {
			fmt.Printf("清理展示版副本失败：%v\n", err)
		}
	}
	when(a.lineDragTempDir != "", func() { _ = os.RemoveAll(a.lineDragTempDir); a.lineDragTempDir = "" })
	a.lineDragDirs = nil
}
func (a *AppController) activateNotchEntry(desc plugin.NotchEntryDescriptor, anchor miniAnchor) {
	switch desc.Action.Type {
	case "mini":
		if desc.Source == "builtin" {
			a.openTrustedMini(firstNonEmpty(desc.Action.Page, desc.EntryID), desc.Key, anchor)
		} else {
			a.openPluginMini(desc, anchor)
		}
	case "main":
		if desc.PluginID != "" {
			(&pluginHostBackend{ctrl: a}).OpenSidebarPage(desc.PluginID, desc.EntryID)
			return
		}
		a.showVueMainWindow()
	default:
		a.showVueMainWindow()
	}
}
func (a *AppController) openVueLineFilter(filter string) {
	a.showVueMainWindow()
	a.emitVueEvent(vueLineFilterEvent, map[string]string{"filter": filter})
}
func tileStyleToDTO(st TileStyle) facade.TileStyleDTO {
	return facade.TileStyleDTO{Size: string(st.Size), Skin: string(st.Skin), Accent: st.Accent}
}
func tileStyleFromDTO(dto facade.TileStyleDTO) TileStyle {
	return TileStyle{TileSize(strings.TrimSpace(dto.Size)), TileSkin(strings.TrimSpace(dto.Skin)), strings.TrimSpace(dto.Accent)}
}
func notchLineToDTO(p NotchLinePrefs) facade.NotchLinePrefsDTO {
	p = normalizeNotchLinePrefs(p)
	entries, overrides := make([]facade.NotchLineEntryPrefDTO, len(p.Entries)), make(map[string]facade.TileStyleDTO, len(p.StyleOverrides))
	for i, e := range p.Entries {
		entries[i] = facade.NotchLineEntryPrefDTO{Key: e.Key, Enabled: e.Enabled, Order: e.Order}
	}
	for k, v := range p.StyleOverrides {
		overrides[k] = tileStyleToDTO(v)
	}
	return facade.NotchLinePrefsDTO{Entries: entries, StyleOverrides: overrides, DefaultItemSize: string(p.DefaultItemSize), DefaultItemSkin: string(p.DefaultItemSkin), Pins: append([]string{}, p.Pins...), Dismissed: append([]string{}, p.Dismissed...), ClearedAt: p.ClearedAt}
}
func notchLineFromDTO(dto facade.NotchLinePrefsDTO) NotchLinePrefs {
	p := NotchLinePrefs{DefaultItemSize: TileSize(strings.TrimSpace(dto.DefaultItemSize)), DefaultItemSkin: TileSkin(strings.TrimSpace(dto.DefaultItemSkin)), Pins: append([]string(nil), dto.Pins...), Dismissed: append([]string(nil), dto.Dismissed...), ClearedAt: dto.ClearedAt}
	for _, e := range dto.Entries {
		p.Entries = append(p.Entries, NotchLineEntryPref{e.Key, e.Enabled, e.Order})
	}
	if len(dto.StyleOverrides) > 0 {
		p.StyleOverrides = make(map[string]TileStyle, len(dto.StyleOverrides))
		for k, v := range dto.StyleOverrides {
			p.StyleOverrides[k] = tileStyleFromDTO(v)
		}
	}
	return normalizeNotchLinePrefs(p)
}
func notchLineDTOIsZero(dto facade.NotchLinePrefsDTO) bool {
	return dto.ClearedAt == 0 && strings.TrimSpace(dto.DefaultItemSize) == "" && strings.TrimSpace(dto.DefaultItemSkin) == "" && len(dto.Entries) == 0 && len(dto.StyleOverrides) == 0 && len(dto.Pins) == 0 && len(dto.Dismissed) == 0
}
func (a *AppController) availableNotchEntryDTOs() []facade.NotchEntryDescriptorDTO {
	descs, mgr := a.availableNotchEntries(), a.currentPluginManager()
	out := make([]facade.NotchEntryDescriptorDTO, 0, len(descs))
	for _, d := range descs {
		dto := facade.NotchEntryDescriptorDTO{Key: d.Key, Source: d.Source, PluginID: d.PluginID, EntryID: d.EntryID, Title: d.Title, IconName: d.IconName, Action: facade.PluginEntryActionDTO{Type: d.Action.Type, Page: d.Action.Page, Route: d.Action.Route, Width: d.Action.Width, Height: d.Action.Height}, DefaultStyle: tileStyleToDTO(pluginTileStyle(d.DefaultStyle)), BadgeEnabled: d.BadgeEnabled}
		if mgr != nil {
			if st, ok := mgr.EntryRuntimeState(d.Key); ok {
				dto.Summary = st.Summary
				when(st.Badge != nil, func() { v := *st.Badge; dto.Badge = &v })
				when(st.Progress != nil, func() { v := *st.Progress; dto.Progress = &v })
			}
		}
		out = append(out, dto)
	}
	return out
}

const (
	LineRopeTop, LinePinAbove, LineClipW, LineClipH, LineClipOverlap, LineCardOffsetBelowTop float32 = 10, 9.5, 9, 26, 12, 14
	LineFrameRadius, LineFrameInset, LineGap, LineDividerGap, LineBottomMargin               float32 = 16, 4, 20, 30, 56
	LineScreenMargin, LineOverflowTileW, LineOverflowTileH, LineMinWindowWidth               float32 = 48, 52, 34, 240
	LineMaxCenterEntries, LineMaxFlowItems                                                           = 6, 30
)

type LineZone string
type LineTileKind string

const (
	LineZonePin, LineZoneCenter, LineZoneFlow, LineZoneOverflow LineZone     = "pin", "center", "flow", "overflow"
	LineTileEntry, LineTilePin, LineTileFlow, LineTileOverflow  LineTileKind = "entry", "pin", "flow", "overflow"
)

type LineEntryInput struct {
	Key   string
	Style TileStyle
}
type LineItemInput struct {
	UID             string
	Style           TileStyle
	CreatedAtNano   int64
	ImgW, ImgH      float32
	IsNote, Falling bool
}
type LineLayoutInput struct {
	ScreenW, ScrollX float32
	Entries          []LineEntryInput
	Pins, Recent     []LineItemInput
	ClearedAtNano    int64
	Dismissed        map[string]bool
	// FlowSides 记录流动截图已锁定的侧别（"left" / "right"），删除单张后其余保持原侧顺位补齐。
	FlowSides map[string]string
}
type TilePlacement struct {
	Key, EntryKey, UID                    string
	Zone                                  LineZone
	Kind                                  LineTileKind
	Rect                                  LineRect
	ClipX, ClipY, PhotoW, PhotoH, TiltDeg float32
	Falling                               bool
	Style                                 TileStyle
	OverflowCount                         int
}
type LineRect struct{ X, Y, W, H float32 }
type LineLayoutResult struct {
	Placements                                                                                                []TilePlacement
	CenterWidth, SideWidth, KnotX, KnotY, WindowWidth, WindowHeight, WindowX, MaxLineWidth, OverflowScrollMax float32
	LeftOverflow, RightOverflow                                                                               int
	HasKnot                                                                                                   bool
	// AssignedFlowSides 返回本次已放置流动截图对应的侧别，供调用方留存以稳定后续删除排位。
	AssignedFlowSides map[string]string
}
type measuredSideItem struct {
	key, uid                     string
	style                        TileStyle
	cardW, cardH, photoW, photoH float32
	falling                      bool
}

func (r LineRect) Right() float32   { return r.X + r.W }
func (r LineRect) Bottom() float32  { return r.Y + r.H }
func (r LineRect) CenterX() float32 { return r.X + r.W/2 }
func (r LineRect) Contains(x, y float32) bool {
	return x >= r.X && x <= r.X+r.W && y >= r.Y && y <= r.Y+r.H
}
func (r LineRect) Inset(dx, dy float32) LineRect {
	return LineRect{r.X + dx, r.Y + dy, max(0, r.W-2*dx), max(0, r.H-2*dy)}
}
func (r LineRect) Expand(pad float32) LineRect {
	return LineRect{r.X - pad, r.Y - pad, r.W + 2*pad, r.H + 2*pad}
}
func LineRopeSag(width float32) float32 {
	return pick(width <= 0, float32(0), min(float32(30), width*0.018))
}
func LineRopeY(x, width float32) float32 {
	if width <= 0 {
		return LineRopeTop
	}
	f := x / width
	return LineRopeTop + 4*LineRopeSag(width)*f*(1-f)
}
func FitPhotoCardSize(imgW, imgH float32, size TileSize) (cardW, cardH, photoW, photoH float32) {
	if maxW, maxH := size.SlotWidth()-14, size.PhotoMaxHeight(); imgW <= 0 || imgH <= 0 {
		photoW, photoH = maxW, float32(math.Round(float64(maxH)*0.90))
	} else {
		scale, minSide := min(maxW/imgW, maxH/imgH), float32(math.Round(float64(42*size.Scale())))
		photoW, photoH = max(minSide, float32(math.Round(float64(imgW*scale)))), max(minSide, float32(math.Round(float64(imgH*scale))))
	}
	return photoW + LineFrameInset*2, photoH + LineFrameInset*2, photoW, photoH
}
func DeterministicCardTilt(key string) float32 {
	if key == "" {
		return 0
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	deg := (float64(h.Sum32()%10001)/10000.0*2.0 - 1.0) * 2.5
	when(math.Abs(deg) < 0.35, func() { deg = pick(deg < 0, -0.55, 0.55) })
	return float32(math.Round(deg*100) / 100)
}
func measureSideItem(it LineItemInput, prefix string) measuredSideItem {
	iw, ih := it.ImgW, it.ImgH
	when(it.IsNote && (iw <= 0 || ih <= 0), func() { iw, ih = 136, 96 })
	cw, ch, pw, ph := FitPhotoCardSize(iw, ih, it.Style.Size)
	return measuredSideItem{prefix + it.UID, it.UID, it.Style, cw, ch, pw, ph, it.Falling}
}
func LayoutNotchLine(in LineLayoutInput) LineLayoutResult {
	screenW := posOr(in.ScreenW, float32(1440))
	maxLineW := max(float32(200), screenW-LineScreenMargin)
	entries := in.Entries[:min(len(in.Entries), LineMaxCenterEntries)]
	type centerTile struct {
		key   string
		style TileStyle
		w, h  float32
	}
	var centers []centerTile
	var centerW float32
	for _, e := range entries {
		w, h := e.Style.Size.EntryWidth(), e.Style.Size.EntryHeight()
		need := w + pick(len(centers) > 0, LineGap, float32(0))
		if len(centers) > 0 && centerW+need > maxLineW {
			break
		}
		centers, centerW = append(centers, centerTile{e.Key, e.Style, w, h}), centerW+need
	}
	centerX, centerRight := (screenW-centerW)/2, (screenW+centerW)/2
	sideW := pick(len(centers) == 0, (maxLineW-LineDividerGap)/2, (maxLineW-centerW-LineDividerGap*2)/2)
	sideW = pick(sideW < LineOverflowTileW, float32(0), sideW)
	pinSet := make(map[string]bool, len(in.Pins))
	var pinItems, flowItems []measuredSideItem
	for _, p := range in.Pins {
		if p.UID != "" && (p.Falling || !in.Dismissed[p.UID]) && !pinSet[p.UID] {
			pinSet[p.UID] = true
			pinItems = append(pinItems, measureSideItem(p, "pin:"))
		}
	}
	leftPins, leftOverflow := fitSideItems(pinItems, sideW)
	for _, r := range in.Recent {
		if len(flowItems) >= LineMaxFlowItems {
			break
		}
		if r.UID == "" || (!r.Falling && in.Dismissed[r.UID]) || pinSet[r.UID] || (!r.Falling && in.ClearedAtNano > 0 && r.CreatedAtNano <= in.ClearedAtNano) {
			continue
		}
		flowItems = append(flowItems, measureSideItem(r, "flow:"))
	}
	var leftFlow, rightPlaced []measuredSideItem
	var rightOverflow int
	var assignedFlowSides map[string]string
	rightAnchor, scrollMax := pick(len(centers) == 0, screenW/2+LineDividerGap/2, centerRight+LineDividerGap), float32(0)
	if len(centers) == 0 && len(pinItems) == 0 && len(flowItems) > 0 {
		if totalW := totalSideWidth(flowItems); totalW <= maxLineW {
			rightPlaced, rightOverflow, rightAnchor = flowItems, 0, (screenW-totalW)/2
		} else {
			rightPlaced, rightOverflow = fitSideItems(flowItems, maxLineW)
			rightAnchor, scrollMax = (screenW-sideWidthOf(rightPlaced, rightOverflow))/2, max(0, totalW-maxLineW)
		}
		assignedFlowSides = make(map[string]string, len(rightPlaced))
		for _, it := range rightPlaced {
			assignedFlowSides[it.uid] = "right"
		}
	} else {
		leftFlow, rightPlaced, rightOverflow, assignedFlowSides = balanceFlowItems(flowItems, leftPins, leftOverflow, sideW, in.FlowSides)
		if rightOverflow > 0 {
			rightAll := append(append([]measuredSideItem{}, rightPlaced...), flowItems[len(leftFlow)+len(rightPlaced):]...)
			scrollMax = max(0, totalSideWidth(rightAll)-sideW)
		}
	}
	var (
		placements []TilePlacement
		maxBottom  float32
	)
	placeOnRope := func(pl TilePlacement) {
		cx := pl.Rect.X + pl.Rect.W/2
		ry := LineRopeY(cx, screenW)
		pl.ClipX, pl.ClipY = cx-LineClipW/2, ry-LinePinAbove
		if pl.Kind == LineTileOverflow {
			pl.Rect.Y = ry + 10
		} else {
			pl.Rect.Y, pl.TiltDeg = pl.ClipY+LineCardOffsetBelowTop, DeterministicCardTilt(pl.Key)
		}
		placements, maxBottom = append(placements, pl), max(maxBottom, pl.Rect.Bottom())
	}
	leftAnchor := pick(len(centers) == 0, screenW/2-LineDividerGap/2, centerX-LineDividerGap)
	cursor := leftAnchor
	for _, it := range leftPins {
		x := cursor - it.cardW
		placeOnRope(TilePlacement{Key: it.key, Zone: LineZonePin, Kind: LineTilePin, UID: it.uid, Rect: LineRect{X: x, W: it.cardW, H: it.cardH}, PhotoW: it.photoW, PhotoH: it.photoH, Falling: it.falling, Style: it.style})
		cursor = x - LineGap
	}
	for _, it := range leftFlow {
		x := cursor - it.cardW
		placeOnRope(TilePlacement{Key: it.key, Zone: LineZoneFlow, Kind: LineTileFlow, UID: it.uid, Rect: LineRect{X: x, W: it.cardW, H: it.cardH}, PhotoW: it.photoW, PhotoH: it.photoH, Falling: it.falling, Style: it.style})
		cursor = x - LineGap
	}
	when(leftOverflow > 0 && sideW > 0, func() {
		placeOnRope(TilePlacement{Key: "overflow-left", Zone: LineZoneOverflow, Kind: LineTileOverflow, OverflowCount: leftOverflow, Rect: LineRect{X: cursor - LineOverflowTileW, W: LineOverflowTileW, H: LineOverflowTileH}, Style: TileStyle{Size: TileSizeS, Skin: TileSkinCapsule}})
	})
	x := centerX
	for _, ct := range centers {
		placeOnRope(TilePlacement{Key: ct.key, Zone: LineZoneCenter, Kind: LineTileEntry, EntryKey: ct.key, Rect: LineRect{X: x, W: ct.w, H: ct.h}, PhotoW: ct.w - LineFrameInset*2, PhotoH: ct.h - LineFrameInset*2, Style: ct.style})
		x += ct.w + LineGap
	}
	cursor = rightAnchor - clampOrd(in.ScrollX, 0, scrollMax)
	for _, it := range rightPlaced {
		placeOnRope(TilePlacement{Key: it.key, Zone: LineZoneFlow, Kind: LineTileFlow, UID: it.uid, Rect: LineRect{X: cursor, W: it.cardW, H: it.cardH}, PhotoW: it.photoW, PhotoH: it.photoH, Falling: it.falling, Style: it.style})
		cursor += it.cardW + LineGap
	}
	when(rightOverflow > 0 && sideW > 0, func() {
		placeOnRope(TilePlacement{Key: "overflow-right", Zone: LineZoneOverflow, Kind: LineTileOverflow, OverflowCount: rightOverflow, Rect: LineRect{X: cursor, W: LineOverflowTileW, H: LineOverflowTileH}, Style: TileStyle{Size: TileSizeS, Skin: TileSkinCapsule}})
	})
	knotX := pick(len(centers) == 0, screenW/2, leftAnchor+LineDividerGap/2)
	windowX, windowW := centerX, centerW
	if len(placements) > 0 {
		l, r := placements[0].Rect.X, placements[0].Rect.Right()
		for _, pl := range placements[1:] {
			l, r = min(l, pl.Rect.X), max(r, pl.Rect.Right())
		}
		windowX, windowW = l, r-l
	} else if windowW < LineMinWindowWidth {
		windowW, windowX = LineMinWindowWidth, max(0, screenW/2-LineMinWindowWidth/2)
	}
	when(windowW > maxLineW, func() { windowW, windowX = maxLineW, max(0, windowX) })
	return LineLayoutResult{Placements: placements, CenterWidth: centerW, SideWidth: sideW, LeftOverflow: leftOverflow, RightOverflow: rightOverflow, HasKnot: len(leftPins) > 0, KnotX: knotX, KnotY: LineRopeY(knotX, screenW) + 0.5, WindowWidth: windowW, WindowHeight: max(TileSizeM.PanelHeight(), maxBottom+LineBottomMargin), WindowX: windowX, MaxLineWidth: maxLineW, OverflowScrollMax: scrollMax, AssignedFlowSides: assignedFlowSides}
}
func addSideW(curW float32, has bool, w float32) float32 { return pick(has, curW+LineGap+w, w) }
func distributeFlow(items []measuredSideItem, leftBaseW float32, leftBaseHas bool, leftBudget, rightBudget float32, flowSides map[string]string) (leftFlow, rightFlow []measuredSideItem, placed int, assigned map[string]string) {
	estL, estLHas, estR, estRHas := leftBaseW, leftBaseHas, float32(0), false
	for _, it := range items {
		if side := flowSides[it.uid]; side == "left" {
			if next := addSideW(estL, estLHas, it.cardW); leftBudget > 0 && next <= leftBudget {
				estL, estLHas = next, true
			}
		} else if side == "right" {
			if next := addSideW(estR, estRHas, it.cardW); rightBudget > 0 && next <= rightBudget {
				estR, estRHas = next, true
			}
		}
	}
	leftW, leftHas, rightW, rightHas := leftBaseW, leftBaseHas, float32(0), false
	assigned = make(map[string]string, len(items))
	for _, it := range items {
		nextL, nextR := addSideW(leftW, leftHas, it.cardW), addSideW(rightW, rightHas, it.cardW)
		fitL, fitR := leftBudget > 0 && nextL <= leftBudget, rightBudget > 0 && nextR <= rightBudget
		if !fitL && !fitR {
			break
		}
		prev := flowSides[it.uid]
		sticky := (prev == "left" && fitL) || (prev == "right" && fitR)
		if (prev == "left" && fitL) || (!sticky && ((fitL && !fitR) || (fitL && fitR && estL < estR))) {
			leftFlow, leftW, leftHas, assigned[it.uid] = append(leftFlow, it), nextL, true, "left"
			when(!sticky, func() { estL, estLHas = addSideW(estL, estLHas, it.cardW), true })
		} else {
			rightFlow, rightW, rightHas, assigned[it.uid] = append(rightFlow, it), nextR, true, "right"
			when(!sticky, func() { estR, estRHas = addSideW(estR, estRHas, it.cardW), true })
		}
		placed++
	}
	return leftFlow, rightFlow, placed, assigned
}
func balanceFlowItems(flowItems, leftPins []measuredSideItem, leftPinOverflow int, sideW float32, flowSides map[string]string) (leftFlow, rightFlow []measuredSideItem, rightOverflow int, assigned map[string]string) {
	if len(flowItems) == 0 || sideW <= 0 {
		return nil, nil, len(flowItems), nil
	}
	leftBaseW, leftBaseHas := totalSideWidth(leftPins), len(leftPins) > 0
	leftBudget := pick(leftPinOverflow == 0, sideW, float32(0))
	leftFlow, rightFlow, placed, assigned := distributeFlow(flowItems, leftBaseW, leftBaseHas, leftBudget, sideW, flowSides)
	if placed == len(flowItems) {
		return leftFlow, rightFlow, 0, assigned
	}
	// 超出双侧容量时为右侧 +N 胶囊预留宽度后重排，确保可见卡片严格为最新且无断代。
	rightCapBudget := max(float32(0), sideW-LineGap-LineOverflowTileW)
	leftFlow, rightFlow, placed, assigned = distributeFlow(flowItems, leftBaseW, leftBaseHas, leftBudget, rightCapBudget, flowSides)
	return leftFlow, rightFlow, len(flowItems) - placed, assigned
}
func totalSideWidth(items []measuredSideItem) (w float32) {
	for i, it := range items {
		w += it.cardW + pick(i > 0, LineGap, float32(0))
	}
	return w
}
func sideWidthOf(placed []measuredSideItem, overflow int) float32 {
	return totalSideWidth(placed) + pick(overflow > 0, pick(len(placed) > 0, LineGap, float32(0))+LineOverflowTileW, float32(0))
}
func fitSideItems(items []measuredSideItem, sideW float32) ([]measuredSideItem, int) {
	if len(items) == 0 || sideW <= 0 {
		return nil, len(items)
	}
	var placed []measuredSideItem
	for _, it := range items {
		if totalSideWidth(append(append([]measuredSideItem{}, placed...), it)) <= sideW {
			placed = append(placed, it)
		} else {
			break
		}
	}
	overflow := len(items) - len(placed)
	for overflow > 0 && len(placed) > 0 && totalSideWidth(placed)+LineGap+LineOverflowTileW > sideW {
		placed, overflow = placed[:len(placed)-1], overflow+1
	}
	return placed, overflow
}

type TileSize string
type TileSkin string

const (
	TileSizeS, TileSizeM, TileSizeL                                                  TileSize = "S", "M", "L"
	TileSkinMinimal, TileSkinCapsule, TileSkinClipTag, TileSkinCharcoal              TileSkin = "minimal", "capsule", "clip-tag", "charcoal"
	BuiltinEntryMain, BuiltinEntryJournal, BuiltinEntryQuickNote, BuiltinEntrySearch          = "builtin:main", "builtin:journal", "builtin:quicknote", "builtin:search"
	maxLinePins, maxLineDismissed, maxLineEntries                                             = 24, 500, 32
)

type TileStyle struct {
	Size   TileSize `json:"size,omitempty"`
	Skin   TileSkin `json:"skin,omitempty"`
	Accent string   `json:"accent,omitempty"`
}
type NotchLineEntryPref struct {
	Key     string `json:"key"`
	Enabled bool   `json:"enabled"`
	Order   int    `json:"order"`
}
type NotchLinePrefs struct {
	Entries         []NotchLineEntryPref `json:"entries,omitempty"`
	StyleOverrides  map[string]TileStyle `json:"style_overrides,omitempty"`
	DefaultItemSize TileSize             `json:"default_item_size"`
	DefaultItemSkin TileSkin             `json:"default_item_skin"`
	Pins            []string             `json:"pins,omitempty"`
	Dismissed       []string             `json:"dismissed,omitempty"`
	ClearedAt       int64                `json:"cleared_at,omitempty"`
}

func (s TileSize) Scale() float32 {
	return pick(s == TileSizeS, float32(0.8), pick(s == TileSizeL, float32(1.35), float32(1.0)))
}
func (s TileSize) PhotoMaxHeight() float32 { return float32(math.Round(104 * float64(s.Scale()))) }
func (s TileSize) SlotWidth() float32      { return float32(math.Round(150 * float64(s.Scale()))) }
func (s TileSize) PanelHeight() float32    { return s.PhotoMaxHeight() + 106 }
func (s TileSize) EntryWidth() float32 {
	return pick(s == TileSizeS, float32(64), pick(s == TileSizeL, float32(172), float32(104)))
}
func (s TileSize) EntryHeight() float32 {
	return pick(s == TileSizeS, float32(64), pick(s == TileSizeL, float32(92), float32(80)))
}
func (s TileSize) Width() float32   { return s.SlotWidth() - 14 + LineFrameInset*2 }
func (s TileSize) Height() float32  { return s.PhotoMaxHeight() + LineFrameInset*2 }
func ValidTileSize(s TileSize) bool { return s == TileSizeS || s == TileSizeM || s == TileSizeL }
func ValidTileSkin(s TileSkin) bool {
	return s == TileSkinMinimal || s == TileSkinCapsule || s == TileSkinClipTag || s == TileSkinCharcoal
}
func NormalizeTileSizeSkin(size TileSize, skin TileSkin) (TileSize, TileSkin) {
	return pick(ValidTileSize(size), size, TileSize("")), pick(ValidTileSkin(skin), skin, TileSkin(""))
}
func defaultTileSize() TileSize { return TileSizeM }
func defaultTileSkin() TileSkin { return TileSkinClipTag }
func defaultNotchLinePrefs() NotchLinePrefs {
	return NotchLinePrefs{DefaultItemSize: defaultTileSize(), DefaultItemSkin: defaultTileSkin()}
}
func pluginTileStyle(st plugin.TileStyle) TileStyle {
	return TileStyle{Size: TileSize(st.Size), Skin: TileSkin(st.Skin), Accent: st.Accent}
}
func normalizeStoredTileStyle(st TileStyle) TileStyle {
	st.Size, st.Skin = NormalizeTileSizeSkin(st.Size, st.Skin)
	st.Accent = normalizeHex(st.Accent)
	return st
}
func resolveTileStyle(defaults, base, override TileStyle) TileStyle {
	out := TileStyle{Size: defaultTileSize(), Skin: defaultTileSkin()}
	for _, st := range []TileStyle{defaults, base, override} {
		out.Size = pick(ValidTileSize(st.Size), st.Size, out.Size)
		out.Skin = pick(ValidTileSkin(st.Skin), st.Skin, out.Skin)
		if a := normalizeHex(st.Accent); a != "" {
			out.Accent = a
		}
	}
	return out
}
func builtinNotchEntries() []plugin.NotchEntryDescriptor {
	mini := func(id, title, seg string, size TileSize) plugin.NotchEntryDescriptor {
		return plugin.NotchEntryDescriptor{Key: plugin.EntryKey("builtin", "", id), Source: "builtin", EntryID: id, Title: title, IconName: id, Action: plugin.EntryAction{Type: "mini", Page: seg}, DefaultStyle: plugin.TileStyle{Size: string(size), Skin: string(TileSkinClipTag)}}
	}
	return []plugin.NotchEntryDescriptor{{Key: plugin.EntryKey("builtin", "", "main"), Source: "builtin", EntryID: "main", Title: "主窗", IconName: "main", Action: plugin.EntryAction{Type: "main", Route: "home"}, DefaultStyle: plugin.TileStyle{Size: string(TileSizeM), Skin: string(TileSkinClipTag)}}, mini("journal", "今日日记", "journal", TileSizeM), mini("quicknote", "快捷记录", "quicknote", TileSizeM), mini("search", "搜索", "search", TileSizeS)}
}
func normalizeNotchLinePrefs(in NotchLinePrefs) NotchLinePrefs {
	out := in
	out.DefaultItemSize = pick(ValidTileSize(out.DefaultItemSize), out.DefaultItemSize, defaultTileSize())
	out.DefaultItemSkin = pick(ValidTileSkin(out.DefaultItemSkin), out.DefaultItemSkin, defaultTileSkin())
	var list []NotchLineEntryPref
	seen := map[string]bool{}
	for _, e := range in.Entries {
		if k := strings.TrimSpace(e.Key); k != "" && !seen[k] {
			seen[k] = true
			list = append(list, NotchLineEntryPref{Key: k, Enabled: e.Enabled, Order: e.Order})
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Order < list[j].Order })
	when(len(list) > maxLineEntries, func() { list = list[:maxLineEntries] })
	for i := range list {
		list[i].Order = i
	}
	out.Entries, out.StyleOverrides = list, nil
	for key, st := range in.StyleOverrides {
		key = strings.TrimSpace(key)
		if kind, rest, ok := strings.Cut(key, ":"); !ok || strings.TrimSpace(rest) == "" || (kind != "entry" && kind != "pin") {
			continue
		}
		when(out.StyleOverrides == nil, func() { out.StyleOverrides = map[string]TileStyle{} })
		out.StyleOverrides[key] = normalizeStoredTileStyle(st)
	}
	out.Pins, out.Dismissed, out.ClearedAt = dedupeTrimmed(in.Pins, maxLinePins), dedupeKeepLast(in.Dismissed, maxLineDismissed), max(int64(0), out.ClearedAt)
	return out
}
func dedupeTrimmed(in []string, limit int) []string  { return dedupeLineStrings(in, limit, false) }
func dedupeKeepLast(in []string, limit int) []string { return dedupeLineStrings(in, limit, true) }
func dedupeLineStrings(in []string, limit int, keepLast bool) []string {
	var out []string
	seen := map[string]bool{}
	for _, s := range in {
		v := strings.TrimSpace(s)
		if v == "" {
			continue
		}
		if seen[v] {
			if !keepLast {
				continue
			}
			out = slices.DeleteFunc(out, func(x string) bool { return x == v })
		}
		seen[v], out = true, append(out, v)
		if !keepLast && limit > 0 && len(out) >= limit {
			break
		}
	}
	return pick(keepLast && limit > 0 && len(out) > limit, out[max(0, len(out)-limit):], out)
}
func (p NotchLinePrefs) entryIdx(key string) int {
	return slices.IndexFunc(p.Entries, func(e NotchLineEntryPref) bool { return e.Key == key })
}
func (p NotchLinePrefs) EntryEnabled(key string) bool {
	i := p.entryIdx(key)
	return i < 0 || p.Entries[i].Enabled
}
func (p NotchLinePrefs) EntryOrder(key string) int {
	if i := p.entryIdx(key); i >= 0 {
		return p.Entries[i].Order
	}
	return 1 << 30
}
func (p NotchLinePrefs) IsPinned(uid string) bool    { return slices.Contains(p.Pins, uid) }
func (p NotchLinePrefs) IsDismissed(uid string) bool { return slices.Contains(p.Dismissed, uid) }
func stringSet(in []string) map[string]bool {
	set := make(map[string]bool, len(in))
	for _, s := range in {
		set[s] = true
	}
	return set
}
func (p NotchLinePrefs) DismissedSet() map[string]bool { return stringSet(p.Dismissed) }
func (p NotchLinePrefs) EntryStyle(key string, descDef TileStyle) TileStyle {
	return resolveTileStyle(TileStyle{Size: p.DefaultItemSize, Skin: p.DefaultItemSkin}, descDef, p.StyleOverrides["entry:"+key])
}
func (p NotchLinePrefs) ItemStyle(uid string) TileStyle {
	return resolveTileStyle(TileStyle{Size: p.DefaultItemSize, Skin: p.DefaultItemSkin}, TileStyle{}, p.StyleOverrides["pin:"+uid])
}

const (
	lineRevealStillnessPt, lineHitExpandPt, lineFallDistancePt               float32 = 6.0, 4.0, 520.0
	lineRetractDelay, linePeekDuration, lineCopiedFlashDur, lineFallDuration         = 500 * time.Millisecond, 2500 * time.Millisecond, 1200 * time.Millisecond, 550 * time.Millisecond
	lineArriveSwingDeg, lineArriveStiffness, lineArriveDamping               float64 = 16.0, 46.0, 2.6
	lineNudgeRampSec, lineNudgeStiffness, lineNudgeDamping                   float64 = 0.30, 38.0, 2.4
)

type ScreenMetrics struct {
	Bounds, VisibleFrame, MenuBar LineRect
	Notch                         *LineRect
}
type RevealTickInput struct {
	Now                                                                                                                           time.Time
	MouseX, MouseY                                                                                                                float32
	Buttons                                                                                                                       uint64
	DragPasteboardCount                                                                                                           int64
	Metrics                                                                                                                       ScreenMetrics
	PanelRect                                                                                                                     LineRect
	HitRects                                                                                                                      []LineRect
	HoverDelay                                                                                                                    time.Duration
	HoverExpandEnabled, HasVisibleContent, BlockedBySystem, BusyExternal, CurrentlyRevealed, CurrentlyDropTarget, LineDraggingOut bool
}
type RevealTickAction struct{ Reveal, Retract, EnterDrop, LeaveDrop, CloseGaps, IgnoreMouse, PointerInside bool }
type LineRevealMachine struct {
	Pinned, OpenedOnPurpose, MenuBarSuppressed, DragActive bool
	PeekUntil, HotZoneSince, AwaySince                     time.Time
	HotZoneAnchorX, HotZoneAnchorY                         float32
	LastButtons                                            uint64
	DragBaseCount                                          int64
}

func MenuBarRevealRects(menuBar LineRect, notch *LineRect, leaveOutNotch bool) []LineRect {
	if menuBar.W <= 0 || menuBar.H <= 0 {
		return nil
	}
	w := menuBar.W / 3.0
	mid := LineRect{menuBar.X + (menuBar.W-w)/2.0, menuBar.Y, w, menuBar.H}
	if !leaveOutNotch || notch == nil || notch.W <= 0 || notch.Right() <= mid.X || notch.X >= mid.Right() {
		return []LineRect{mid}
	}
	var out []LineRect
	when(notch.X > mid.X, func() { out = append(out, LineRect{mid.X, mid.Y, notch.X - mid.X, mid.H}) })
	when(notch.Right() < mid.Right(), func() { out = append(out, LineRect{notch.Right(), mid.Y, mid.Right() - notch.Right(), mid.H}) })
	return out
}
func ShouldIgnoreMouseEvents(localX, localY float32, hitRects []LineRect, dragging bool) bool {
	if dragging {
		return false
	}
	for _, r := range hitRects {
		if r.Expand(lineHitExpandPt).Contains(localX, localY) {
			return false
		}
	}
	return true
}
func DampedPendulumAngle(initialDeg, stiffness, damping, elapsedSec float64) (float64, bool) {
	if elapsedSec < 0 || math.Abs(initialDeg) < 0.01 || stiffness <= 0 {
		return 0, false
	}
	if elapsedSec == 0 {
		return initialDeg, true
	}
	w0 := math.Sqrt(stiffness)
	zeta := damping / (2 * w0)
	if zeta >= 1 {
		v := initialDeg * math.Exp(-w0*elapsedSec) * (1 + w0*elapsedSec)
		return v, math.Abs(v) > 0.04
	}
	wd, decay := w0*math.Sqrt(1-zeta*zeta), math.Exp(-zeta*w0*elapsedSec)
	if decay*math.Abs(initialDeg) < 0.04 {
		return 0, false
	}
	return initialDeg * decay * (math.Cos(wd*elapsedSec) + (zeta/math.Sqrt(1-zeta*zeta))*math.Sin(wd*elapsedSec)), true
}
func NudgeSwingAngle(peakDeg, elapsedSec float64) (float64, bool) {
	if elapsedSec < 0 || math.Abs(peakDeg) < 0.01 {
		return 0, false
	}
	if elapsedSec < lineNudgeRampSec {
		t := elapsedSec / lineNudgeRampSec
		return peakDeg * (1 - (1-t)*(1-t)), true
	}
	return DampedPendulumAngle(peakDeg, lineNudgeStiffness, lineNudgeDamping, elapsedSec-lineNudgeRampSec)
}
func FallMotionParams(baseTilt float32, elapsed time.Duration) (float32, float32, float32, bool) {
	if elapsed <= 0 {
		return 0, baseTilt, 1, false
	}
	if raw := float64(elapsed) / float64(lineFallDuration); raw >= 1 {
		return lineFallDistancePt, baseTilt + (baseTilt*7 + 20), 0, true
	} else {
		e := float32(raw * raw * raw)
		return lineFallDistancePt * e, baseTilt + (baseTilt*7+20)*e, 1 - e, false
	}
}
func (m *LineRevealMachine) MarkPeek(now time.Time, d time.Duration) {
	if until := now.Add(posOr(d, linePeekDuration)); until.After(m.PeekUntil) {
		m.PeekUntil = until
	}
	m.AwaySince = time.Time{}
}
func (m *LineRevealMachine) MarkOpenedOnPurpose() {
	m.Pinned, m.OpenedOnPurpose, m.AwaySince = true, true, time.Time{}
}
func (m *LineRevealMachine) ResetRetracted() {
	m.Pinned, m.OpenedOnPurpose, m.PeekUntil, m.AwaySince, m.HotZoneSince = false, false, time.Time{}, time.Time{}, time.Time{}
}
func (m *LineRevealMachine) Tick(in RevealTickInput) (act RevealTickAction) {
	leftDown, rightDown := in.Buttons&1 != 0, in.Buttons&2 != 0
	wasLeft, wasRight := m.LastButtons&1 != 0, m.LastButtons&2 != 0
	justClicked := (leftDown && !wasLeft) || (rightDown && !wasRight)
	if !wasLeft && leftDown {
		m.DragBaseCount, m.DragActive = in.DragPasteboardCount, false
	} else if leftDown && in.DragPasteboardCount != m.DragBaseCount {
		m.DragActive = true
	} else if !leftDown {
		m.DragActive = false
	}
	m.LastButtons = in.Buttons
	inMenuBar := in.Metrics.MenuBar.Contains(in.MouseX, in.MouseY)
	when(!inMenuBar, func() { m.MenuBarSuppressed = false })
	if justClicked && inMenuBar {
		m.MenuBarSuppressed, m.HotZoneSince = true, time.Time{}
		if in.CurrentlyRevealed || in.CurrentlyDropTarget {
			m.ResetRetracted()
			return RevealTickAction{Retract: true, IgnoreMouse: true}
		}
	}
	topDropBand := LineRect{in.Metrics.Bounds.X, in.Metrics.Bounds.Y, in.Metrics.Bounds.W, max(float32(44), in.Metrics.MenuBar.H+16)}
	if !in.LineDraggingOut && !in.BusyExternal && m.DragActive && topDropBand.Contains(in.MouseX, in.MouseY) && !in.BlockedBySystem {
		return RevealTickAction{EnterDrop: !in.CurrentlyDropTarget}
	}
	when(in.CurrentlyDropTarget && !leftDown, func() { act.LeaveDrop = true })
	if !in.CurrentlyRevealed {
		act.IgnoreMouse, act.CloseGaps = true, true
		if !in.HoverExpandEnabled || !in.HasVisibleContent || m.MenuBarSuppressed || in.BlockedBySystem {
			m.HotZoneSince = time.Time{}
			return act
		}
		inReveal := false
		for _, r := range MenuBarRevealRects(in.Metrics.MenuBar, in.Metrics.Notch, true) {
			if r.Contains(in.MouseX, in.MouseY) {
				inReveal = true
				break
			}
		}
		if !inReveal {
			m.HotZoneSince = time.Time{}
			return act
		}
		when(!m.HotZoneSince.IsZero() && float32(math.Hypot(float64(in.MouseX-m.HotZoneAnchorX), float64(in.MouseY-m.HotZoneAnchorY))) > lineRevealStillnessPt, func() { m.HotZoneSince = time.Time{} })
		when(m.HotZoneSince.IsZero(), func() { m.HotZoneSince, m.HotZoneAnchorX, m.HotZoneAnchorY = in.Now, in.MouseX, in.MouseY })
		when(in.Now.Sub(m.HotZoneSince) >= max(time.Duration(0), in.HoverDelay), func() { m.HotZoneSince, m.AwaySince, act.Reveal = time.Time{}, time.Time{}, true })
		return act
	}
	if in.BlockedBySystem && !m.OpenedOnPurpose {
		m.ResetRetracted()
		return RevealTickAction{Retract: true, IgnoreMouse: true}
	}
	act.IgnoreMouse = in.LineDraggingOut || ShouldIgnoreMouseEvents(in.MouseX-in.PanelRect.X, in.MouseY-in.PanelRect.Y, in.HitRects, m.DragActive || in.CurrentlyDropTarget)
	zone := LineRect{in.PanelRect.X, in.Metrics.Bounds.Y, in.PanelRect.W, max(0, in.PanelRect.Bottom()-in.Metrics.Bounds.Y)}
	inside := zone.Contains(in.MouseX, in.MouseY)
	act.PointerInside = inside
	when(inside && m.Pinned, func() { m.Pinned = false })
	when(!inside, func() { act.CloseGaps = true })
	if inside || m.Pinned || in.BusyExternal || in.CurrentlyDropTarget || in.Now.Before(m.PeekUntil) {
		m.AwaySince = time.Time{}
		return act
	}
	if m.AwaySince.IsZero() {
		m.AwaySince = in.Now
		return act
	}
	when(in.Now.Sub(m.AwaySince) >= lineRetractDelay, func() { m.ResetRetracted(); act.Retract, act.IgnoreMouse = true, true })
	return act
}

const (
	linePreviewWindowLevel, linePreviewMaxPixels, linePreviewToolbarHeight, linePreviewToolbarGap = 5, 2400, 36, 14
	linePreviewMaxFileBytes                                                                       = 16 * 1024 * 1024
	linePreviewCopiedFlashDur                                                                     = 1200 * time.Millisecond
)

type linePreviewState struct {
	win                         *mygo.Window
	open                        bool
	uid, bmpPath                string
	uids                        []string
	openedAt, copiedUntil       time.Time
	bmp                         *ui.Bitmap
	screenBounds, visibleBounds LineRect
}

func ComputePreviewCardSize(imgW, imgH, availW, availH float32) (cardW, cardH, photoW, photoH float32) {
	aw, ah := posOr(availW, float32(1440)), posOr(availH, float32(875))
	maxW := max(float32(240), min(aw*0.80, float32(1280))-LineFrameInset*2)
	if maxH := max(float32(180), min(ah*0.78, float32(860))-LineFrameInset*2-linePreviewToolbarHeight-linePreviewToolbarGap); imgW <= 0 || imgH <= 0 {
		photoW, photoH = min(maxW, float32(720)), min(maxH, float32(480))
	} else {
		scale := min(float32(2.0), min(maxW/imgW, maxH/imgH))
		photoW, photoH = max(float32(120), float32(math.Round(float64(imgW*scale)))), max(float32(90), float32(math.Round(float64(imgH*scale))))
	}
	return photoW + LineFrameInset*2, photoH + LineFrameInset*2, photoW, photoH
}
func (a *AppController) collectLinePreviewUIDs() []string {
	layout := a.buildLineLayout(posOr(a.lineScreenW, float32(1440)))
	type itemPl struct {
		uid string
		x   float32
	}
	items, seen := make([]itemPl, 0, len(layout.Placements)), make(map[string]bool, len(layout.Placements))
	for _, pl := range layout.Placements {
		if !pl.Falling && pl.UID != "" && !seen[pl.UID] && (pl.Kind == LineTilePin || pl.Kind == LineTileFlow) {
			seen[pl.UID] = true
			items = append(items, itemPl{uid: pl.UID, x: pl.Rect.X})
		}
	}
	slices.SortStableFunc(items, func(a, b itemPl) int {
		if a.x < b.x {
			return -1
		}
		if a.x > b.x {
			return 1
		}
		return 0
	})
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.uid
	}
	return out
}
func (a *AppController) openLinePreview(uid string) bool {
	if uid = strings.TrimSpace(uid); uid == "" {
		return false
	}
	item, ok := a.lineItemByUID(uid)
	if !ok {
		return false
	}
	uids := a.collectLinePreviewUIDs()
	when(!slices.Contains(uids, uid), func() { uids = append([]string{uid}, uids...) })
	metrics := a.currentScreenMetrics()
	a.linePreview.open, a.linePreview.uid, a.linePreview.uids, a.linePreview.openedAt, a.linePreview.copiedUntil = true, uid, uids, time.Now(), time.Time{}
	a.linePreview.screenBounds, a.linePreview.visibleBounds = metrics.Bounds, metrics.VisibleFrame
	a.loadLinePreviewBitmap(item)
	if !a.appReady {
		return true
	}
	if !winAlive(a.linePreview.win) {
		w := newOverlayWindow("assetry-line-preview", metrics.Bounds, a.renderLinePreviewView)
		w.OnClose(func(e *mygo.CloseEvent) { when(!a.quitting, func() { e.PreventDefault(); a.closeLinePreview() }) })
		a.linePreview.win = w
	}
	when(winAlive(a.linePreview.win), func() {
		applyOverlayWindowLevel(a.linePreview.win, linePreviewWindowLevel, rectFromLine(metrics.Bounds))
		a.linePreview.win.SetIgnoreMouseEvents(false)
		a.linePreview.win.ShowInactive()
		orderFrontNonActivatingKey(a.linePreview.win)
		a.linePreview.win.Invalidate()
	})
	return true
}
func (a *AppController) loadLinePreviewBitmap(item model.AssetItem) {
	p := strings.TrimSpace(pick(item.Kind == model.AssetKindImage && strings.TrimSpace(item.LocalFilePath) != "", item.LocalFilePath, item.ThumbPath))
	if p == "" {
		a.linePreview.bmpPath, a.linePreview.bmp = "", nil
		return
	}
	if a.linePreview.bmpPath == p && a.linePreview.bmp != nil {
		return
	}
	a.linePreview.bmpPath, a.linePreview.bmp = p, decodeScaledBitmapFile(p, linePreviewMaxPixels, linePreviewMaxFileBytes)
	when(a.linePreview.bmp == nil && a.bitmaps != nil, func() { a.linePreview.bmp = a.bitmaps.getForItem(item) })
}
func decodeScaledBitmapFile(p string, maxPixels int, maxBytes int64) *ui.Bitmap {
	if p == "" {
		return nil
	}
	if info, err := os.Stat(p); err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > maxBytes {
		return nil
	}
	raw, err := os.ReadFile(p)
	if err != nil || len(raw) == 0 {
		return nil
	}
	bmp, _ := ui.DecodeBitmapScaled(raw, maxPixels)
	return bmp
}
func (a *AppController) stepLinePreview(step int) bool {
	if !a.linePreview.open || len(a.linePreview.uids) <= 1 {
		return false
	}
	idx := slices.Index(a.linePreview.uids, a.linePreview.uid)
	next := idx + step
	if idx < 0 || next < 0 || next >= len(a.linePreview.uids) {
		return false
	}
	nextUID := a.linePreview.uids[next]
	item, ok := a.lineItemByUID(nextUID)
	if !ok {
		return false
	}
	a.linePreview.uid, a.linePreview.copiedUntil = nextUID, time.Time{}
	a.loadLinePreviewBitmap(item)
	when(winAlive(a.linePreview.win), func() { a.linePreview.win.Invalidate() })
	return true
}
func (a *AppController) closeLinePreview() {
	if !a.linePreview.open && !winAlive(a.linePreview.win) {
		return
	}
	a.linePreview.open, a.linePreview.uid, a.linePreview.bmp, a.linePreview.bmpPath = false, "", nil, ""
	when(winAlive(a.linePreview.win), func() { a.linePreview.win.Hide() })
}
func (a *AppController) cleanupLinePreview() {
	a.closeLinePreview()
	when(winAlive(a.linePreview.win), func() { a.linePreview.win.Destroy() })
	a.linePreview.win = nil
}
func (a *AppController) renderLinePreviewView(c *ui.Context) {
	if !a.linePreview.open {
		return
	}
	dark := systemIsDarkAppearance()
	c.SetTheme(pick(dark, darkTheme, lightTheme)())
	c.Root().Background(ui.Transparent)
	if c.Shortcut(0, ui.KeyEscape) || c.Shortcut(0, ui.KeySpace) {
		a.closeLinePreview()
		return
	}
	when(c.Shortcut(0, ui.KeyLeft), func() { a.stepLinePreview(-1) })
	when(c.Shortcut(0, ui.KeyRight), func() { a.stepLinePreview(1) })
	item, ok := a.lineItemByUID(a.linePreview.uid)
	if !ok {
		a.closeLinePreview()
		return
	}
	when(c.Shortcut(ui.Cmd, ui.KeyC), func() {
		a.copyItemFromLine(item, "")
		a.linePreview.copiedUntil = time.Now().Add(linePreviewCopiedFlashDur)
	})
	now := c.Now()
	showCopied := !a.linePreview.copiedUntil.IsZero() && now.Before(a.linePreview.copiedUntil)
	when(showCopied, func() { c.After(a.linePreview.copiedUntil.Sub(now)) })
	scr := pick(a.linePreview.screenBounds.W > 0, a.linePreview.screenBounds, LineRect{W: 1440, H: 900})
	vis := pick(a.linePreview.visibleBounds.W > 0, a.linePreview.visibleBounds, scr)
	var imgW, imgH float32
	if a.linePreview.bmp != nil {
		bw, bh := a.linePreview.bmp.Size()
		imgW, imgH = float32(bw), float32(bh)
	} else if item.PixelWidth > 0 && item.PixelHeight > 0 {
		imgW, imgH = float32(item.PixelWidth), float32(item.PixelHeight)
	}
	cardW, cardH, photoW, photoH := ComputePreviewCardSize(imgW, imgH, vis.W, vis.H)
	vlx, vly := vis.X-scr.X, vis.Y-scr.Y
	cardX, cardY := vlx+(vis.W-cardW)/2, max(vly+24, vly+(vis.H-(cardH+linePreviewToolbarGap+linePreviewToolbarHeight))/2)
	scale, alpha := float32(1), float32(1)
	if !notchReduceMotion() {
		t := c.Root().Spring("line-preview-in-"+a.linePreview.uid, 1.0, ui.SpringOptions{Duration: 260 * time.Millisecond, Bounce: 0.14})
		scale, alpha = 0.92+0.08*t, clampOrd(t, 0, 1)
	}
	var cardHit, toolbarHit bool
	backdrop := ui.Box(c.Key("line-preview-backdrop")).Fill().Background(ui.RGBA(0, 0, 0, 0.36*alpha))
	backdrop.Children(func() {
		frame := ui.Box(c.Key("line-preview-card")).Absolute().Left(cardX).Top(cardY).Size(cardW, cardH).Radius(LineFrameRadius).Background(cardGlassFill(dark)).BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).Shadow(0, 14, 34, 0, ui.RGBA(0, 0, 0, 0.34)).TransformOrigin(0.5, 0.5).Scale(scale, scale).Opacity(alpha)
		frame.Children(func() {
			innerR := LineFrameRadius - LineFrameInset
			ui.Box(c.Key("line-preview-inner")).Absolute().Left(LineFrameInset).Top(LineFrameInset).Size(photoW, photoH).Radius(innerR).Clip().DrawOver(func(p *ui.Painter, r ui.Rect) { p.Stroke(r, ui.RGBA(255, 255, 255, 0.18), innerR, 0.5) }).Children(func() {
				if a.linePreview.bmp != nil {
					ui.Image(c, a.linePreview.bmp).Size(photoW, photoH).Fit(ui.Contain).Clip()
				} else {
					fg, _ := glassTextColors(dark)
					ui.Box(c).Fill().Center().Children(func() { ui.Text(c, "无法加载截图预览").FontSize(13).TextColor(fg) })
				}
			})
			closeBtn := ui.Box(c.Key("line-preview-close-x")).Absolute().Top(10).Right(10).Size(24, 24).Radius(12).Center().Background(cardGlassFill(dark)).BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).Shadow(0, 2, 6, 0, ui.RGBA(0, 0, 0, 0.26)).Cursor(ui.CursorPointer).Tooltip("关闭预览（Esc）").Draw(func(p *ui.Painter, r ui.Rect) { drawCornerGlyph(p, r, false, dark) })
			when(closeBtn.Clicked(), func() { cardHit = true; a.closeLinePreview() })
		})
		if frame.DoubleClicked() {
			cardHit = true
			a.closeLinePreview()
		} else if frame.Clicked() {
			cardHit = true
		}
		idx, total := max(0, slices.Index(a.linePreview.uids, a.linePreview.uid)), len(a.linePreview.uids)
		_, sub := glassTextColors(dark)
		barW := pick(total > 1, float32(360), float32(300))
		bar := ui.Row(c.Key("line-preview-bar")).Absolute().Left(vlx+(vis.W-barW)/2).Top(cardY+cardH+linePreviewToolbarGap).Size(barW, linePreviewToolbarHeight).Padding(0, 12).Gap(8).AlignItems(ui.Center).Radius(18).Material(glass.Glass{Native: true}).BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).Shadow(0, 8, 20, 0, ui.RGBA(0, 0, 0, 0.24)).Opacity(alpha)
		bar.Children(func() {
			when(total > 1, func() {
				when(a.renderPreviewPillBtn(c, "prev", "←", idx > 0, dark).Clicked(), func() { toolbarHit = true; a.stepLinePreview(-1) })
				ui.Text(c, fmt.Sprintf("%d / %d", idx+1, total)).FontSize(11).TextColor(sub).NoWrap()
				when(a.renderPreviewPillBtn(c, "next", "→", idx < total-1, dark).Clicked(), func() { toolbarHit = true; a.stepLinePreview(1) })
			})
			dim := pick(item.PixelWidth > 0 && item.PixelHeight > 0, fmt.Sprintf("%d × %d", item.PixelWidth, item.PixelHeight), strings.TrimSpace(item.Title))
			ui.Text(c, dim).FontSize(11).TextColor(sub).Grow(1).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
			when(a.renderPreviewPillBtn(c, "copy", pick(showCopied, "✓ 已复制", "复制"), true, dark).Clicked(), func() {
				toolbarHit = true
				a.copyItemFromLine(item, "")
				a.linePreview.copiedUntil = time.Now().Add(linePreviewCopiedFlashDur)
			})
			when(item.Kind == model.AssetKindVideo && strings.TrimSpace(item.LocalFilePath) != "", func() {
				when(a.renderPreviewPillBtn(c, "play", "播放", true, dark).Clicked(), func() { toolbarHit = true; _ = mygo.Shell.OpenPath(item.LocalFilePath); a.closeLinePreview() })
			})
			when(a.renderPreviewPillBtn(c, "close", "关闭", true, dark).Clicked(), func() { toolbarHit = true; a.closeLinePreview() })
		})
		when(bar.Clicked(), func() { toolbarHit = true })
	})
	when(backdrop.Clicked() && !cardHit && !toolbarHit, a.closeLinePreview)
}
func (a *AppController) renderPreviewPillBtn(c *ui.Context, key, label string, enabled, dark bool) ui.Element {
	bg, fg := pick(dark, ui.RGBA(255, 255, 255, 0.14), ui.RGBA(0, 0, 0, 0.08)), pick(dark, ui.Hex("#F5F5F7"), ui.Hex("#1D1D1F"))
	when(!enabled, func() { fg = fg.Alpha(0.35) })
	btn := ui.Box(c.Key("prev-btn-"+key)).Height(24).Padding(0, 9).Radius(12).Background(bg).Center()
	when(enabled, func() { btn.Cursor(ui.CursorPointer) })
	btn.Children(func() { ui.Text(c, label).FontSize(11).FontWeight(600).TextColor(fg).NoWrap() })
	return btn
}

const (
	captureFlightWindowLevel, captureFlightMaxConcurrent, captureFlightMaxBitmapPx, captureFlightMinBitmapPx         = 4, 2, 1500, 400
	captureFlightDuration, captureFlightFadeOutDur                                                                   = 650 * time.Millisecond, 160 * time.Millisecond
	captureFlightArcPt                                                                                       float32 = 30.0
	captureLandNudgeDeg                                                                                      float64 = 2.2
	captureFlightMaxFileBytes                                                                                        = 16 * 1024 * 1024
)

type CaptureFlightFrame struct {
	TopX, TopY, W, H, Radius, Inset, InnerRadius, TiltDeg, ChromeOpacity float32
	Progress                                                             float64
}
type activeCaptureFlight struct {
	uid                 string
	bmp                 *ui.Bitmap
	from, to            LineRect
	tilt                float32
	startedAt, landedAt time.Time
	landed              bool
}
type activeCaptureFall struct {
	uid       string
	bmp       *ui.Bitmap
	item      model.AssetItem
	cardRect  LineRect
	tilt      float32
	pinned    bool
	startedAt time.Time
}
type lineFlightState struct {
	win          *mygo.Window
	screenBounds LineRect
	flights      []*activeCaptureFlight
	falls        []*activeCaptureFall
}

func FlightEaseInOutCubic(raw float64) float64 {
	raw = clampOrd(raw, 0, 1)
	if raw < 0.5 {
		return 4 * raw * raw * raw
	}
	t := -2*raw + 2
	return 1 - (t*t*t)/2
}
func FlightSmoothStep(x, a, b float64) float64 {
	if b <= a {
		return pick(x >= b, 1.0, 0.0)
	}
	t := clampOrd((x-a)/(b-a), 0, 1)
	return t * t * (3 - 2*t)
}
func ComputeCaptureFlightFrame(from, to LineRect, baseTilt float32, elapsed time.Duration) (CaptureFlightFrame, bool) {
	raw := max(0.0, float64(elapsed)/float64(captureFlightDuration))
	done := raw >= 1
	k := FlightEaseInOutCubic(min(1.0, raw))
	kf := float32(k)
	lerp := func(a, b float32) float32 { return a + (b-a)*kf }
	radius, inset := lerp(0, LineFrameRadius), LineFrameInset*kf
	return CaptureFlightFrame{TopX: lerp(from.CenterX(), to.CenterX()), TopY: lerp(from.Y, to.Y) - float32(math.Sin(math.Pi*k))*captureFlightArcPt, W: lerp(from.W, to.W), H: lerp(from.H, to.H), Radius: radius, Inset: inset, InnerRadius: max(float32(0), radius-inset), TiltDeg: baseTilt * kf, ChromeOpacity: float32(FlightSmoothStep(k, 0.35, 1.0)), Progress: k}, done
}
func (a *AppController) activeCaptureFlightCount() (n int) {
	for _, f := range a.lineFlight.flights {
		when(!f.landed, func() { n++ })
	}
	return n
}
func (a *AppController) isLineCardFlying(uid string) bool { return uid != "" && a.lineFlyingUIDs[uid] }
func (a *AppController) landFlyingCard(uid string, now time.Time) {
	if uid == "" {
		return
	}
	delete(a.lineFlyingUIDs, uid)
	a.ensureLineAnimMaps()
	when(a.lineLandedAt == nil, func() { a.lineLandedAt = make(map[string]time.Time) })
	a.lineLandedAt[uid] = now
	key := "flow:" + uid
	a.lineCardMotion[key] = &lineCardAnim{firstSeenAt: now.Add(-10 * time.Second)}
	when(!notchReduceMotion(), func() { a.nudgeLineCard(key, captureLandNudgeDeg, now) })
	a.invalidateNotch()
}
func (a *AppController) afterScreenshotIngest(item *model.AssetItem, from capture.CaptureRect, hasFrom bool) {
	if item == nil {
		return
	}
	a.view.SelectedItemID = item.ID
	if !(a.appReady && a.prefs.Notch.Enabled && hasFrom && from.Valid() && !notchReduceMotion() && a.activeCaptureFlightCount() < captureFlightMaxConcurrent && isLineScreenshotItem(*item, a.screenshotsMountID())) {
		a.afterIngest(item, false)
		return
	}
	fromLine := LineRect{from.X, from.Y, from.W, from.H}
	metrics, ok := screenMetricsContainingPoint(fromLine.CenterX(), fromLine.Y+fromLine.H/2)
	when(!ok, func() { metrics = a.currentScreenMetrics() })
	when(a.bitmaps != nil, func() { _ = a.bitmaps.getForItem(*item) })
	when(a.lineFlyingUIDs == nil, func() { a.lineFlyingUIDs = make(map[string]bool) })
	a.lineFlyingUIDs[item.UID] = true
	a.revealClotheslineOnMetrics(metrics, false, captureFlightDuration+linePeekDuration)
	layout := a.buildLineLayout(posOr(a.lineScreenW, metrics.VisibleFrame.W))
	var targetPl *TilePlacement
	for i := range layout.Placements {
		if layout.Placements[i].UID == item.UID && !layout.Placements[i].Falling {
			targetPl = &layout.Placements[i]
			break
		}
	}
	finishQueues := func() {
		a.notifyVueStateChanged("ingest")
		a.pumpOCR()
		a.pumpThumb()
		a.pumpAISummary()
		a.pumpEmbeddings()
	}
	if targetPl == nil {
		a.landFlyingCard(item.UID, time.Now())
		finishQueues()
		return
	}
	maxPx := clampOrd(int(math.Round(float64(max(fromLine.W, fromLine.H)*2.0))), captureFlightMinBitmapPx, captureFlightMaxBitmapPx)
	srcPath := strings.TrimSpace(pick(item.Kind == model.AssetKindImage, item.LocalFilePath, item.ThumbPath))
	bmp := decodeScaledBitmapFile(srcPath, maxPx, captureFlightMaxFileBytes)
	when(bmp == nil && a.bitmaps != nil, func() { bmp = a.bitmaps.getForItem(*item) })
	if bmp == nil {
		a.landFlyingCard(item.UID, time.Now())
		finishQueues()
		return
	}
	toRect := LineRect{a.linePanelOriginX + targetPl.Rect.X, a.linePanelOriginY + targetPl.Rect.Y, targetPl.Rect.W, targetPl.Rect.H}
	a.lineFlight.flights = append(a.lineFlight.flights, &activeCaptureFlight{uid: item.UID, bmp: bmp, from: fromLine, to: toRect, tilt: targetPl.TiltDeg, startedAt: time.Now()})
	a.showFlightOverlayWindow(metrics)
	a.invalidateAll()
	finishQueues()
}
func (a *AppController) startCaptureFall(pl TilePlacement, item model.AssetItem) {
	var bmp *ui.Bitmap
	when(a.bitmaps != nil, func() { bmp = a.bitmaps.getForItem(item) })
	cardGlobal := LineRect{a.linePanelOriginX + pl.Rect.X + a.lineScroll.X, a.linePanelOriginY + pl.Rect.Y, pl.Rect.W, pl.Rect.H}
	a.lineFlight.falls = append(a.lineFlight.falls, &activeCaptureFall{pl.UID, bmp, item, cardGlobal, pl.TiltDeg, pl.Kind == LineTilePin, time.Now()})
	a.showFlightOverlayWindow(a.currentScreenMetrics())
}
func (a *AppController) showFlightOverlayWindow(metrics ScreenMetrics) {
	if !a.appReady {
		return
	}
	a.lineFlight.screenBounds = metrics.Bounds
	if !winAlive(a.lineFlight.win) {
		a.lineFlight.win = newOverlayWindow("assetry-capture-flight", metrics.Bounds, a.renderFlightOverlayView)
		a.lineFlight.win.SetIgnoreMouseEvents(true)
	}
	applyOverlayWindowLevel(a.lineFlight.win, captureFlightWindowLevel, rectFromLine(metrics.Bounds))
	a.lineFlight.win.SetIgnoreMouseEvents(true)
	a.lineFlight.win.ShowInactive()
	orderFrontClothesline(a.lineFlight.win)
	a.lineFlight.win.Invalidate()
}
func (a *AppController) cleanupCaptureFlight() {
	a.lineFlight.flights, a.lineFlight.falls = nil, nil
	clear(a.lineFlyingUIDs)
	when(winAlive(a.lineFlight.win), func() { a.lineFlight.win.Hide(); a.lineFlight.win.Destroy() })
	a.lineFlight.win = nil
}
func (a *AppController) renderFlightOverlayView(c *ui.Context) {
	c.Root().Background(ui.Transparent)
	if len(a.lineFlight.flights) == 0 && len(a.lineFlight.falls) == 0 {
		when(winAlive(a.lineFlight.win), func() { a.lineFlight.win.Hide() })
		return
	}
	dark, now, ox, oy := systemIsDarkAppearance(), c.Now(), a.lineFlight.screenBounds.X, a.lineFlight.screenBounds.Y
	keptFlights := a.lineFlight.flights[:0]
	for _, fl := range a.lineFlight.flights {
		frame, done := ComputeCaptureFlightFrame(fl.from, fl.to, fl.tilt, now.Sub(fl.startedAt))
		when(done && !fl.landed, func() { fl.landed, fl.landedAt = true, now; a.landFlyingCard(fl.uid, now) })
		fade := float32(1)
		if fl.landed {
			el := now.Sub(fl.landedAt)
			if el >= captureFlightFadeOutDur {
				continue
			}
			fade = 1 - float32(el)/float32(captureFlightFadeOutDur)
		}
		keptFlights = append(keptFlights, fl)
		ui.Box(c.Key("flight-hanger-"+fl.uid)).Absolute().Left(frame.TopX-frame.W/2-ox).Top(frame.TopY-LineCardOffsetBelowTop-oy).Size(frame.W, LineCardOffsetBelowTop+frame.H).TransformOrigin(0.5, 0).Rotate(frame.TiltDeg).Opacity(fade).Children(func() {
			ui.Box(c.Key("flight-card-"+fl.uid)).Absolute().Left(0).Top(LineCardOffsetBelowTop).Size(frame.W, frame.H).Radius(frame.Radius).Shadow(0, 5, 10, 0, ui.RGBA(0, 0, 0, 0.24)).Children(func() {
				when(frame.ChromeOpacity > 0.01, func() {
					ui.Box(c.Key("flight-glass-" + fl.uid)).Fill().Radius(frame.Radius).Background(cardGlassFill(dark)).Opacity(frame.ChromeOpacity)
				})
				iw, ih := max(float32(1), frame.W-frame.Inset*2), max(float32(1), frame.H-frame.Inset*2)
				ui.Box(c.Key("flight-photo-"+fl.uid)).Absolute().Left(frame.Inset).Top(frame.Inset).Size(iw, ih).Radius(frame.InnerRadius).Clip().Children(func() {
					when(fl.bmp != nil, func() { ui.Image(c, fl.bmp).Size(iw, ih).Fit(ui.Cover).Clip() })
				})
				when(frame.ChromeOpacity > 0.01, func() {
					ui.Box(c.Key("flight-edge-" + fl.uid)).Fill().Radius(frame.Radius).BorderWidth(1.0).BorderLinearGradient(glassRimGradient(dark)).Opacity(frame.ChromeOpacity)
				})
			})
			when(frame.ChromeOpacity > 0.01, func() {
				ui.Box(c.Key("flight-clip-wrap-"+fl.uid)).Absolute().Left(frame.W/2-LineClipW/2).Top(0).Size(LineClipW, LineClipH).Opacity(frame.ChromeOpacity).Children(func() { renderTendederoClothespin(c, "flight-clip-"+fl.uid, 0, 0, false) })
			})
		})
	}
	a.lineFlight.flights = keptFlights
	keptFalls := a.lineFlight.falls[:0]
	fallClosed := false
	for _, fa := range a.lineFlight.falls {
		dropY, rotDeg, opacity, done := FallMotionParams(fa.tilt, now.Sub(fa.startedAt))
		if done {
			delete(a.lineGapUIDs, fa.uid)
			fallClosed = true
			continue
		}
		keptFalls = append(keptFalls, fa)
		ui.Box(c.Key("flight-fall-"+fa.uid)).Absolute().Left(fa.cardRect.X-ox).Top(fa.cardRect.Y-LineCardOffsetBelowTop-oy).Size(fa.cardRect.W, LineCardOffsetBelowTop+fa.cardRect.H).TransformOrigin(0.5, 0).Translate(0, dropY).Rotate(rotDeg).Opacity(opacity).Children(func() {
			ui.Box(c.Key("flight-fall-card-"+fa.uid)).Absolute().Left(0).Top(LineCardOffsetBelowTop).Size(fa.cardRect.W, fa.cardRect.H).Radius(LineFrameRadius).Background(cardGlassFill(dark)).BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).Shadow(0, 5, 10, 0, ui.RGBA(0, 0, 0, 0.22)).Children(func() {
				iw, ih := max(float32(1), fa.cardRect.W-LineFrameInset*2), max(float32(1), fa.cardRect.H-LineFrameInset*2)
				ui.Box(c.Key("flight-fall-inner-"+fa.uid)).Absolute().Left(LineFrameInset).Top(LineFrameInset).Size(iw, ih).Radius(LineFrameRadius - LineFrameInset).Clip().Children(func() {
					if fa.bmp != nil {
						ui.Image(c, fa.bmp).Size(iw, ih).Fit(ui.Cover).Clip()
					} else {
						renderFallbackFileSheet(c, fa.item, iw, ih, dark)
					}
				})
			})
			renderTendederoClothespin(c, "flight-fall-clip-"+fa.uid, fa.cardRect.W/2-LineClipW/2, 0, fa.pinned)
		})
	}
	a.lineFlight.falls = keptFalls
	when(fallClosed, a.invalidateNotch)
	if len(a.lineFlight.flights) > 0 || len(a.lineFlight.falls) > 0 {
		c.AnimationFrame()
	} else {
		when(winAlive(a.lineFlight.win), func() { a.lineFlight.win.Hide() })
		a.invalidateNotch()
	}
}
