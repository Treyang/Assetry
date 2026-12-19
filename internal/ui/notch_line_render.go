package appui

import (
	"fmt"
	"math"
	"net/url"
	"strings"
	"time"

	"assetry/internal/core/model"
	"assetry/internal/plugin"
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// Tendedero 形态挂线完整渲染器（024 重做）：
// 1:1 复刻 Tendedero 的抛物线渐变细绳、绳结、拉丝铝制衣夹、同心圆角磨砂玻璃框、
// 真实宽高比缩放、NoteSheet 备忘录纸页、顶锚微倾与阻尼钟摆/微风/悬停/复制胶囊/弃置下坠物理动效。

// glassTextColors 返回随系统明暗色适配的主/副文字色。
func glassTextColors(dark bool) (fg, sub ui.Color) {
	if dark {
		return ui.Hex("#F5F5F7"), ui.RGBA(235, 235, 245, 0.62)
	}
	return ui.Hex("#1D1D1F"), ui.RGBA(60, 60, 67, 0.65)
}

// glassRimGradient 返回 Tendedero 玻璃框顶部亮白到淡白的高光描边渐变（对齐 PeggedView.glassFrame）。
func glassRimGradient(dark bool) ui.LinearGradient {
	if dark {
		return ui.LinearGradient{
			Angle: 180,
			From:  ui.RGBA(255, 255, 255, 0.34),
			To:    ui.RGBA(255, 255, 255, 0.08),
		}
	}
	return ui.LinearGradient{
		Angle: 180,
		From:  ui.RGBA(255, 255, 255, 0.55),
		To:    ui.RGBA(255, 255, 255, 0.12),
	}
}

// cardGlassFill 返回旋转挂卡的半透明磨砂玻璃填充色（更贴近 Tendedero .ultraThinMaterial 冰透感）。
func cardGlassFill(dark bool) ui.Color {
	if dark {
		return ui.RGBA(40, 40, 44, 0.66)
	}
	return ui.RGBA(236, 238, 242, 0.58)
}

// drawTendederoRope 绘制横跨整屏的抛物线细绳（三层描边：黑影 + 灰芯 + 顶光，外层容器带 8% 边缘渐隐）。
func drawTendederoRope(p *ui.Painter, r ui.Rect) {
	const extend float32 = 20
	sag := LineRopeSag(r.W)
	build := func(dy float32) *ui.Path {
		path := &ui.Path{}
		path.MoveTo(r.X-extend, r.Y+LineRopeTop+dy)
		path.QuadTo(r.X+r.W/2, r.Y+LineRopeTop+dy+2*sag, r.X+r.W+extend, r.Y+LineRopeTop+dy)
		return path
	}
	p.StrokePath(build(1.2), 1.4, ui.RGBA(0, 0, 0, 0.22))
	p.StrokePath(build(0), 1.2, ui.RGBA(140, 140, 140, 1.0))
	p.StrokePath(build(-0.35), 0.4, ui.RGBA(255, 255, 255, 0.45))
}

// drawTendederoKnot 绘制 Pin 区与动态流交界处的打结绳结（7×5.5pt 椭圆结 + 两条自然弯曲短绳尾）。
func drawTendederoKnot(p *ui.Painter, r ui.Rect) {
	cx := r.X + r.W/2
	// 绳结本体投影 + 椭圆
	knot := ui.Rect{X: cx - 3.5, Y: r.Y + 1, W: 7, H: 5.5}
	p.Shadow(knot, 2.75, 0, 1, 1.5, 0, ui.RGBA(0, 0, 0, 0.25))
	p.Fill(knot, ui.RGBA(128, 128, 128, 1.0), 2.75)
	// 两条短绳尾自然下垂
	tails := &ui.Path{}
	tails.MoveTo(cx-0.5, r.Y+5.5)
	tails.QuadTo(cx-0.2, r.Y+10.5, cx-2.5, r.Y+14.5)
	tails.MoveTo(cx+0.5, r.Y+5.5)
	tails.QuadTo(cx+1.0, r.Y+10.5, cx+2.8, r.Y+13.5)
	p.StrokePath(tails, 1.0, ui.RGBA(140, 140, 140, 0.95))
}

// renderTendederoClothespin 1:1 复刻 Tendedero PeggedView.Clothespin（GPU SDF 圆角 + 渐变金属高光边）：
// 9×26pt、radius 3.5pt，横向四段拉丝铝渐变（银灰 / 深空灰），外缘严格采用顶白到黑影（0.18）的纵向渐变描边，
// 消除四边实色白边光晕；顶部 8.5pt 处刻 5×1.4pt 穿绳凹槽与微弱底唇高光。
func renderTendederoClothespin(c *ui.Context, key string, left, top float32, pinned bool) {
	bodyGrad := ui.LinearGradient{
		Angle: 90,
		Stops: []ui.GradientStop{
			{Color: ui.RGBA(178, 178, 180, 1), At: 0},
			{Color: ui.RGBA(238, 238, 240, 1), At: 0.35},
			{Color: ui.RGBA(210, 210, 212, 1), At: 0.65},
			{Color: ui.RGBA(158, 158, 162, 1), At: 1},
		},
	}
	rimGrad := ui.LinearGradient{
		Angle: 180,
		Stops: []ui.GradientStop{
			{Color: ui.RGBA(255, 255, 255, 0.85), At: 0},
			{Color: ui.RGBA(255, 255, 255, 0.12), At: 0.25},
			{Color: ui.RGBA(0, 0, 0, 0.18), At: 1},
		},
	}
	slotColor := ui.RGBA(0, 0, 0, 0.34)
	slotHighlight := ui.RGBA(255, 255, 255, 0.30)
	if pinned {
		bodyGrad.Stops = []ui.GradientStop{
			{Color: ui.RGBA(76, 76, 79, 1), At: 0},
			{Color: ui.RGBA(120, 120, 125, 1), At: 0.35},
			{Color: ui.RGBA(97, 97, 101, 1), At: 0.65},
			{Color: ui.RGBA(61, 61, 64, 1), At: 1},
		}
		rimGrad.Stops = []ui.GradientStop{
			{Color: ui.RGBA(255, 255, 255, 0.45), At: 0},
			{Color: ui.RGBA(255, 255, 255, 0.08), At: 0.25},
			{Color: ui.RGBA(0, 0, 0, 0.24), At: 1},
		}
		slotColor = ui.RGBA(0, 0, 0, 0.56)
		slotHighlight = ui.RGBA(255, 255, 255, 0.14)
	}

	pin := ui.Box(c.Key(key)).Absolute().Left(left).Top(top).Size(LineClipW, LineClipH).
		Radius(3.5).
		LinearGradient(bodyGrad).
		BorderWidth(0.6).BorderLinearGradient(rimGrad).
		Shadow(0, 1.5, 2.5, 0, ui.RGBA(0, 0, 0, 0.30))
	pin.Children(func() {
		// 顶部穿绳凹槽（5×1.4pt，top 8.5pt）+ 凹槽下唇微弱高光
		ui.Box(c.Key(key+"-slot")).Absolute().Left(2).Top(8.5).Size(5, 1.4).
			Radius(0.7).Background(slotColor)
		ui.Box(c.Key(key+"-slothi")).Absolute().Left(2.3).Top(9.9).Size(4.4, 0.45).
			Radius(0.2).Background(slotHighlight)
	})
}

// renderTendederoLineCanvas 渲染全屏透明挂线画布，返回内容区底沿 Y（供整理浮条定位）。
func (a *AppController) renderTendederoLineCanvas(c *ui.Context, dark bool, hits *[]LineRect) float32 {
	a.ensurePrefs()
	screenW := a.lineScreenW
	if screenW <= 0 {
		screenW = 1440
	}
	layout := a.buildLineLayout(screenW)
	panelH := layout.WindowHeight
	if panelH <= 0 {
		panelH = TileSizeM.PanelHeight()
	}

	descByKey := make(map[string]plugin.NotchEntryDescriptor)
	for _, d := range a.availableNotchEntries() {
		descByKey[d.Key] = d
	}

	// 1. 抛物线细绳层（左右 8% 线性渐隐，像从屏幕外延伸进来）。
	ropeH := LineRopeTop + LineRopeSag(screenW) + 12
	ui.Box(c.Key("tendedero-rope")).Absolute().Left(0).Top(0).Size(screenW, ropeH).
		MaskLinearGradient(ui.LinearGradient{
			Angle: 90,
			Stops: []ui.GradientStop{
				{Color: ui.RGBA(0, 0, 0, 0), At: 0},
				{Color: ui.RGBA(0, 0, 0, 1), At: 0.08},
				{Color: ui.RGBA(0, 0, 0, 1), At: 0.92},
				{Color: ui.RGBA(0, 0, 0, 0), At: 1},
			},
		}).
		Draw(func(p *ui.Painter, r ui.Rect) { drawTendederoRope(p, r) })

	// 2. 绳结（存在 Pin 固定项时挂在 Pin 区边界绳上）。
	if layout.HasKnot {
		ui.Box(c.Key("tendedero-knot")).Absolute().
			Left(layout.KnotX-6).Top(layout.KnotY-3).Size(12, 18).
			Draw(func(p *ui.Painter, r ui.Rect) { drawTendederoKnot(p, r) })
	}

	// 3. 空挂线温和提示胶囊（所有常驻入口关闭且无素材，或数据目录失联时展示）。
	if a.store != nil && a.store.IsLibraryDisconnected {
		a.renderDisconnectedGlassCapsule(c, dark, screenW, hits)
		return LineRopeY(screenW/2, screenW) + 74
	}
	liveVisible := 0
	for _, pl := range layout.Placements {
		if !pl.Falling {
			liveVisible++
		}
	}
	if liveVisible == 0 && len(a.lineFalling) == 0 {
		a.renderEmptyLineGlassHint(c, dark, screenW, hits)
		return LineRopeY(screenW/2, screenW) + 64
	}

	// 4. 挂线卡片层：溢出时支持触控板双指/滚轮沿绳横向滚动。
	renderCards := func(scrollOffset float32) {
		for _, pl := range layout.Placements {
			if pl.Falling {
				continue
			}
			a.renderTendederoTile(c, pl, screenW, scrollOffset, dark, descByKey, hits)
		}
		a.renderFallingCards(c, dark, scrollOffset)
	}

	if layout.OverflowScrollMax > 0 {
		scrollArea := ui.ScrollHorizontal(c.Key("tendedero-scroll")).Absolute().Left(0).Top(0).
			Size(screenW, panelH).Scrollbars(false).TrackScroll(&a.lineScroll)
		scrollArea.Children(func() {
			inner := ui.Box(c.Key("tendedero-scroll-inner")).Size(screenW+layout.OverflowScrollMax, panelH)
			inner.Children(func() {
				renderCards(a.lineScroll.X)
			})
		})
	} else {
		a.lineScroll.X = 0
		renderCards(0)
	}

	// 计算实际挂卡底沿供整理浮条紧贴下方。
	maxBottom := LineRopeY(screenW/2, screenW) + 120
	for _, pl := range layout.Placements {
		if b := pl.Rect.Bottom(); b > maxBottom {
			maxBottom = b
		}
	}
	return maxBottom
}

func (a *AppController) renderEmptyLineGlassHint(c *ui.Context, dark bool, screenW float32, hits *[]LineRect) {
	w, h := float32(256), float32(32)
	x := (screenW - w) / 2
	y := LineRopeY(screenW/2, screenW) + 22
	*hits = append(*hits, LineRect{X: x, Y: y, W: w, H: h})
	_, sub := glassTextColors(dark)
	pill := ui.Box(c.Key("tendedero-empty-hint")).Absolute().Left(x).Top(y).Size(w, h).
		Radius(16).Center().
		Material(glass.Glass{Native: true}).
		BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).
		Shadow(0, 4, 12, 0, ui.RGBA(0, 0, 0, 0.14))
	pill.Children(func() {
		ui.Text(c, "截屏或拖入文件，就会挂在这里").FontSize(12).FontWeight(500).TextColor(sub).NoWrap()
	})
}

func (a *AppController) renderDisconnectedGlassCapsule(c *ui.Context, dark bool, screenW float32, hits *[]LineRect) {
	w, h := float32(390), float32(46)
	x := (screenW - w) / 2
	y := LineRopeY(screenW/2, screenW) + 20
	*hits = append(*hits, LineRect{X: x, Y: y, W: w, H: h})
	fg, sub := glassTextColors(dark)
	box := ui.Row(c.Key("tendedero-disconnected")).Absolute().Left(x).Top(y).Size(w, h).
		Padding(0, 14).Gap(10).AlignItems(ui.Center).Radius(23).
		Material(glass.Glass{Native: true}).
		BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).
		Shadow(0, 6, 16, 0, ui.RGBA(0, 0, 0, 0.20))
	box.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, "数据目录暂时失联").FontSize(11.5).Bold().TextColor(fg).NoWrap()
			ui.Text(c, a.store.DisconnectedPathText).FontSize(10).TextColor(sub).SingleLine().Ellipsis("…")
		})
		btn := ui.Box(c.Key("tendedero-reloc-btn")).Padding(5, 11).Radius(12).Background(ColorNotchWarn).Cursor(ui.CursorPointer)
		if btn.Clicked() {
			a.openVueSettings()
		}
		btn.Children(func() { ui.Text(c, "重新定位").FontSize(10.5).Bold().TextColor(ui.Hex("#FFFFFF")).NoWrap() })
	})
}

// renderFallingCards 渲染刚点 × 正在加速下坠的卡片（550ms easeIn，对齐 Tendedero CaptureFlight.updateFall）。
func (a *AppController) renderFallingCards(c *ui.Context, dark bool, scrollOffset float32) {
	if len(a.lineFalling) == 0 {
		return
	}
	now := c.Now()
	needFrame := false
	for uid, fc := range a.lineFalling {
		dropY, rotDeg, opacity, done := FallMotionParams(fc.placement.TiltDeg, now.Sub(fc.startedAt))
		if done {
			delete(a.lineFalling, uid)
			continue
		}
		needFrame = true
		pl := fc.placement
		totalH := LineCardOffsetBelowTop + pl.Rect.H
		wrap := ui.Box(c.Key("line-fall-"+uid)).Absolute().
			Left(pl.Rect.X+scrollOffset).Top(pl.ClipY).Size(pl.Rect.W, totalH).
			TransformOrigin(0.5, 0).
			Translate(0, dropY).Rotate(rotDeg).Opacity(opacity)
		wrap.Children(func() {
			a.renderCardBodyOnly(c, pl, fc.item, true, dark, false)
			renderTendederoClothespin(c, "fall-clip-"+uid, pl.Rect.W/2-LineClipW/2, 0, fc.pinned)
		})
	}
	if needFrame {
		c.AnimationFrame()
	}
}

// renderTendederoTile 渲染单张 Tendedero 形态挂卡（衣夹 + 磨砂玻璃框 + 内容 + 全套物理动效 + 交互）。
func (a *AppController) renderTendederoTile(
	c *ui.Context,
	pl TilePlacement,
	screenW float32,
	scrollOffset float32,
	dark bool,
	descByKey map[string]plugin.NotchEntryDescriptor,
	hits *[]LineRect,
) {
	// 边缘渐隐：卡片靠近屏幕左右 90pt 边缘时平滑淡出（对齐 Tendedero LineView）。
	cx := pl.Rect.CenterX()
	edgeOpacity := min(float32(1), max(float32(0), min(cx, screenW-cx)/90.0))
	if edgeOpacity <= 0.02 {
		return
	}

	// 飞行中的截屏卡片在挂线上保留精准落位槽，但实体卡片保持隐身等待飞行动画着陆交接（对齐 PeggedView.flying）。
	isItem := pl.Kind == LineTilePin || pl.Kind == LineTileFlow
	if isItem && a.isLineCardFlying(pl.UID) {
		return
	}

	// 上报屏幕面板局部坐标的热区，用于空白处点击穿透。
	*hits = append(*hits, LineRect{X: pl.Rect.X, Y: pl.ClipY, W: pl.Rect.W, H: pl.Rect.Bottom() - pl.ClipY})

	if pl.Kind == LineTileOverflow {
		a.renderOverflowGlassCapsule(c, pl, scrollOffset, dark, edgeOpacity)
		return
	}

	var item model.AssetItem
	itemOK := false
	if isItem {
		item, itemOK = a.lineItemByUID(pl.UID)
	}

	now := c.Now()
	reduce := notchReduceMotion()
	a.ensureLineAnimMaps()
	anim, seen := a.lineCardMotion[pl.Key]
	if !seen {
		anim = &lineCardAnim{firstSeenAt: now}
		a.lineCardMotion[pl.Key] = anim
	}

	// 计算到达钟摆（16°, stiffness 46, damping 2.6）与微风/复制轻晃（nudge, stiffness 38, damping 2.4）。
	var swingDeg float64
	animActive := false
	if !reduce {
		if aDeg, aAct := DampedPendulumAngle(lineArriveSwingDeg, lineArriveStiffness, lineArriveDamping, now.Sub(anim.firstSeenAt).Seconds()); aAct {
			swingDeg += aDeg
			animActive = true
		}
		if !anim.nudgeAt.IsZero() {
			if el := now.Sub(anim.nudgeAt).Seconds(); el >= 0 {
				if nDeg, nAct := NudgeSwingAngle(anim.nudgeDeg, el); nAct {
					swingDeg += nDeg
					animActive = true
				}
			} else {
				// 错峰微风尚未到达触发时刻，保持帧驱动等待触发。
				animActive = true
			}
		}
	}

	showCopied := a.lineCopiedKey == pl.Key && now.Before(a.lineCopiedUntil)
	if showCopied {
		c.After(a.lineCopiedUntil.Sub(now))
	}
	if animActive {
		c.AnimationFrame()
	}

	// 整体挂件容器（顶沿 = 衣夹顶沿 ClipY，旋转与缩放锚点固定在顶部衣夹中心 0.5, 0）。
	copiedExtraH := float32(28)
	totalH := LineCardOffsetBelowTop + pl.Rect.H + copiedExtraH
	hanger := ui.Box(c.Key("line-hanger-"+pl.Key)).Absolute().
		Left(pl.Rect.X+scrollOffset).Top(pl.ClipY).Size(pl.Rect.W, totalH).
		TransformOrigin(0.5, 0)

	dropY := float32(0)
	arriveAlpha := float32(1)
	if !reduce {
		if isItem && a.lineLandedAt != nil {
			if landedAt, ok := a.lineLandedAt[pl.UID]; ok {
				// 刚由全屏飞行着陆：不跳动不下落，仅 0.16s easeOut 平滑淡入与覆盖层交叉叠化（对齐 PeggedView.swift）。
				el := now.Sub(landedAt)
				if el < captureFlightFadeOutDur {
					t := float32(el) / float32(captureFlightFadeOutDur)
					arriveAlpha = 1 - (1-t)*(1-t)
					c.AnimationFrame()
				} else {
					delete(a.lineLandedAt, pl.UID)
				}
				// 保持不走普通 -46pt 跌落弹簧
				goto applyTransform
			}
		}
		arrived := hanger.Spring("line-arrive-"+pl.Key, 1.0, ui.SpringOptions{
			Duration: 420 * time.Millisecond,
			Bounce:   0.28,
		})
		dropY = -(1 - arrived) * 46
		arriveAlpha = min(1, max(0, arrived))
	}
applyTransform:
	if dropY != 0 {
		hanger.Translate(0, dropY)
	}
	rotTotal := pl.TiltDeg + float32(swingDeg)
	if rotTotal != 0 {
		hanger.Rotate(rotTotal)
	}
	if alpha := edgeOpacity * arriveAlpha; alpha < 0.999 {
		hanger.Opacity(alpha)
	}

	var cornerHit bool
	var cardClicked, cardDoubleClicked bool

	hanger.Children(func() {
		// 卡片主体（位于衣夹下沿 LineCardOffsetBelowTop=14pt 处，衣夹向下叠盖 12pt）。
		cardBox := ui.Box(c.Key("line-tile-"+pl.Key)).Absolute().
			Left(0).Top(LineCardOffsetBelowTop).Size(pl.Rect.W, pl.Rect.H).
			TransformOrigin(0.5, 0).Cursor(ui.CursorPointer)

		hovered := cardBox.Hovered()
		pressed := cardBox.Pressed()
		hoverT := cardBox.AnimateWith("line-hov-"+pl.Key, boolFloat(hovered), 180*time.Millisecond, ui.EaseOut)
		pressT := cardBox.AnimateWith("line-prs-"+pl.Key, boolFloat(pressed), 240*time.Millisecond, ui.EaseInOut)

		if !reduce {
			scale := float32(1) + hoverT*0.035 - pressT*0.085
			if math.Abs(float64(scale-1)) > 0.001 {
				cardBox.Scale(scale, scale)
			}
		}

		// Tendedero 玻璃框 + 顶亮高光边 + 柔和投影（悬停加深）。
		shadowAlpha := float32(0.18) + hoverT*0.08
		shadowBlur := float32(10) + hoverT*4
		shadowY := float32(5) + hoverT*3
		cardBox.Radius(LineFrameRadius).
			Background(cardGlassFill(dark)).
			BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).
			Shadow(0, shadowY, shadowBlur, 0, ui.RGBA(0, 0, 0, shadowAlpha)).
			DrawOver(func(p *ui.Painter, r ui.Rect) {
				p.Stroke(r, ui.RGBA(0, 0, 0, 0.10), LineFrameRadius, 0.5)
			})

		// 拖出中的卡片降为 0.45 透明度（对齐 Tendedero PeggedView.swift），松手恢复。
		if isItem && a.lineDraggingUID != "" && a.lineDraggingUID == pl.UID {
			cardBox.Opacity(0.45)
		}

		if isItem {
			cardBox.
				DragDataFrom(func() transfer.Data {
					if it, ok := a.lineItemByUID(pl.UID); ok {
						// macOS 优先启动 1:1 Tendedero 原生 NSDraggingSession(NSURL)，成功则返回空 Data 让 mygo 静默早退。
						if a.startLineNativeDrag(pl, it) {
							return transfer.Data{}
						}
						a.lineDragActive = true
						a.lineDraggingUID = pl.UID
						return a.makeLineTransferData(it)
					}
					return transfer.TextData(pl.UID)
				}, transfer.DragOptions{
					Operations: transfer.Copy,
					Done: func(_ transfer.Result) {
						// 仅在非原生拖拽回落分支里由 mygo 复位（原生分支由 endedAtPoint 复位）。
						if !beginTendederoDragActive() {
							a.lineDragActive = false
							a.lineDraggingUID = ""
							a.invalidateNotch()
						}
					},
				})
			cardBox.ContextMenu(func(m *ui.Menu) {
				if !itemOK {
					return
				}
				if m.Item("放大预览").Chosen() {
					a.openLinePreview(pl.UID)
				}
				if m.Item("复制").Chosen() {
					a.copyItemFromLine(item, pl.Key)
				}
				if m.Item("在主窗查看").Chosen() {
					a.view.SelectedItemID = item.ID
					a.openVueItem(item.ID)
				}
				m.Separator()
				pinned := a.linePrefs().IsPinned(pl.UID)
				if pinned {
					if m.Item("取消固定").Chosen() {
						a.togglePinFromLine(pl.UID)
					}
				} else {
					if m.Item("固定到挂线左区").Chosen() {
						a.togglePinFromLine(pl.UID)
					}
				}
				featLabel := "标精选 / 入藏"
				if item.AssetTier == model.AssetTierAsset && item.Space != model.ItemSpaceCollection {
					featLabel = "放回原始资料"
				}
				if m.Item(featLabel).Chosen() {
					a.toggleFeaturedFromLine(item)
				}
				m.Separator()
				if m.Item("移出挂线（不删文件）").Chosen() {
					a.dismissFromLineWithAnim(pl, item)
					a.setLineHint("已移出挂线，文件未动")
				}
				if m.Item("清空挂线右区").Chosen() {
					a.clearFlowFromLine()
				}
				m.Separator()
				if m.Item("移入废纸篓").Danger().Chosen() {
					a.deleteItemFromLine(item)
				}
			})
		}

		cardBox.Children(func() {
			if pl.Kind == LineTileEntry {
				a.renderLineEntryGlassContent(c, pl, descByKey[pl.EntryKey], dark)
			} else {
				a.renderCardInnerContent(c, pl, item, itemOK, dark)
			}

			// Tendedero 左上角单枚 20×20pt 圆形磨砂角标（悬停淡入放大，无多余文字提示框：普通项 × 移出挂线，Pin 项解钉）。
			if isItem && itemOK && hoverT > 0.02 {
				pinned := pl.Kind == LineTilePin
				cornerScale := float32(0.6) + hoverT*0.4
				cornerBtn := ui.Box(c.Key("line-corner-"+pl.Key)).Absolute().
					Left(5).Top(5).Size(20, 20).Radius(10).Center().
					Background(cardGlassFill(dark)).
					BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).
					Shadow(0, 1, 4, 0, ui.RGBA(0, 0, 0, 0.22)).
					Opacity(hoverT).Scale(cornerScale, cornerScale).
					Cursor(ui.CursorPointer).
					Draw(func(p *ui.Painter, r ui.Rect) {
						drawCornerGlyph(p, r, pinned, dark)
					})
				if cornerBtn.Clicked() {
					cornerHit = true
				}
			}
		})

		cardDoubleClicked = cardBox.DoubleClicked()
		cardClicked = cardBox.Clicked()

		// 顶部 9×26pt 铝制衣夹（浮在卡片上沿，Pin 项为深空灰，其余为银色）。
		renderTendederoClothespin(c, "line-clip-"+pl.Key, pl.Rect.W/2-LineClipW/2, 0, pl.Kind == LineTilePin)

		// 单击复制后在卡片下沿浮现 1.2s 的「✓ 已复制」磨砂玻璃胶囊（对齐 Tendedero PeggedView）。
		if showCopied {
			fg, _ := glassTextColors(dark)
			pillW, pillH := float32(74), float32(22)
			pill := ui.Row(c.Key("line-copied-"+pl.Key)).Absolute().
				Left((pl.Rect.W-pillW)/2).Top(LineCardOffsetBelowTop+pl.Rect.H+6).
				Size(pillW, pillH).Radius(11).Center().Gap(3).
				Background(cardGlassFill(dark)).
				BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).
				Shadow(0, 3, 8, 0, ui.RGBA(0, 0, 0, 0.18))
			pill.Children(func() {
				ui.Text(c, "✓ 已复制").FontSize(10.5).FontWeight(600).TextColor(fg).NoWrap()
			})
		}
	})

	// 角标动作优先（绝不与卡片单击同时触发复制）。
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
		if cardClicked {
			if desc, ok := descByKey[pl.EntryKey]; ok {
				a.activateNotchEntry(desc, a.lineTileAnchor(pl))
			} else {
				a.openPrimarySurface()
			}
		}
		return
	}
	if !itemOK {
		return
	}
	if cardDoubleClicked {
		a.openLinePreview(pl.UID)
		return
	}
	if cardClicked && a.lineFrameActionKey != pl.Key {
		a.copyItemFromLine(item, pl.Key)
	}
}

// renderCardBodyOnly 供下坠动画复用的无交互玻璃卡片体。
func (a *AppController) renderCardBodyOnly(c *ui.Context, pl TilePlacement, item model.AssetItem, itemOK, dark, hovered bool) {
	_ = hovered
	cardBox := ui.Box(c.Key("fall-card-"+pl.Key)).Absolute().
		Left(0).Top(LineCardOffsetBelowTop).Size(pl.Rect.W, pl.Rect.H).
		Radius(LineFrameRadius).
		Background(cardGlassFill(dark)).
		BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).
		Shadow(0, 5, 10, 0, ui.RGBA(0, 0, 0, 0.22))
	cardBox.Children(func() {
		a.renderCardInnerContent(c, pl, item, itemOK, dark)
	})
}

// renderCardInnerContent 渲染玻璃框内部的同心圆角内容（12pt 圆角：真实比例图 / 视频播放标 / NoteSheet 纸页）。
func (a *AppController) renderCardInnerContent(c *ui.Context, pl TilePlacement, item model.AssetItem, itemOK, dark bool) {
	innerRadius := LineFrameRadius - LineFrameInset
	innerW := max(1, pl.Rect.W-LineFrameInset*2)
	innerH := max(1, pl.Rect.H-LineFrameInset*2)

	inner := ui.Box(c.Key("line-inner-"+pl.Key)).Absolute().
		Left(LineFrameInset).Top(LineFrameInset).Size(innerW, innerH).
		Radius(innerRadius).Clip().
		DrawOver(func(p *ui.Painter, r ui.Rect) {
			p.Stroke(r, ui.RGBA(255, 255, 255, 0.18), innerRadius, 0.5)
		})

	inner.Children(func() {
		if !itemOK {
			fg, _ := glassTextColors(dark)
			ui.Box(c).Fill().Center().Children(func() {
				ui.Text(c, "已移除").FontSize(10.5).TextColor(fg)
			})
			return
		}
		if isLineNoteItem(item) {
			renderTendederoNoteSheet(c, a.bitmaps, item, innerW, innerH, dark)
			return
		}
		// 图片 / 截图 / 视频 / 文件缩略图
		if bmp := a.bitmaps.getForItem(item); bmp != nil {
			ui.Image(c, bmp).Size(innerW, innerH).Fit(ui.Cover).Clip()
		} else {
			renderFallbackFileSheet(c, item, innerW, innerH, dark)
		}
		// 录屏/视频：居中叠 28×28pt 圆形磨砂播放徽标（对齐 Tendedero PeggedView）。
		if item.Kind == model.AssetKindVideo {
			ui.Box(c.Key("line-play-"+pl.Key)).Absolute().
				Left((innerW-28)/2).Top((innerH-28)/2).Size(28, 28).Radius(14).
				Background(cardGlassFill(dark)).
				BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).
				Shadow(0, 2, 6, 0, ui.RGBA(0, 0, 0, 0.24)).
				Draw(func(p *ui.Painter, r ui.Rect) { drawPlayTriangle(p, r, dark) })
		}
	})
}

// renderTendederoNoteSheet 1:1 复刻 Tendedero NoteSheet.swift：
// 顶部明黄渐变压条 + 虚线撕裂孔 + 粗体标题/正文/等宽代码块/黄色链接标 + 底部灰色时间（随系统浅暗色）。
func renderTendederoNoteSheet(c *ui.Context, cache *notchThumbCache, item model.AssetItem, w, h float32, dark bool) {
	u := w / 136.0
	if u < 0.65 {
		u = 0.65
	}
	pageBG := ui.Hex("#FFFFFF")
	ink := ui.RGBA(28, 28, 30, 1)
	soft := ui.RGBA(61, 61, 65, 1)
	dotCol := ui.RGBA(199, 194, 181, 1)
	linkCol := ui.RGBA(201, 154, 0, 1)
	codeBG := ui.RGBA(242, 242, 247, 1)
	if dark {
		pageBG = ui.RGBA(30, 30, 30, 1)
		ink = ui.RGBA(245, 245, 245, 1)
		soft = ui.RGBA(255, 255, 255, 0.75)
		dotCol = ui.RGBA(107, 107, 107, 1)
		linkCol = ui.RGBA(230, 180, 34, 1)
		codeBG = ui.RGBA(43, 43, 46, 1)
	}
	dateCol := ui.RGBA(142, 142, 147, 1)

	sheet := ui.Column(c).Size(w, h).Background(pageBG)
	sheet.Children(func() {
		// 顶部明黄渐变压条（对齐 NoteSheet: rgb(1,0.886,0.49) → rgb(0.973,0.788,0.235), height 9*u）
		ui.Box(c).FillWidth().Height(9 * u).LinearGradient(ui.LinearGradient{
			Angle: 180,
			From:  ui.RGBA(255, 226, 125, 1),
			To:    ui.RGBA(248, 201, 60, 1),
		})
		// 虚线撕裂孔
		ui.Box(c).FillWidth().Height(max(2, 4*u)).Draw(func(p *ui.Painter, r ui.Rect) {
			step := max(float32(3), 3.4*u)
			dotR := max(float32(0.6), 0.65*u)
			y := r.Y + r.H/2
			for x := r.X + 6*u; x <= r.X+r.W-6*u; x += step {
				p.Fill(ui.Rect{X: x - dotR, Y: y - dotR, W: dotR * 2, H: dotR * 2}, dotCol, dotR)
			}
		})

		// 内容区
		ui.Column(c).FillWidth().Grow(1).MinHeight(0).Padding(3*u, 8*u, 5*u, 8*u).Gap(2.5 * u).Children(func() {
			switch item.Kind {
			case model.AssetKindLink:
				host, path := parseLinkDisplay(item)
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(3 * u).Children(func() {
					ui.Text(c, "↗").FontSize(9.5 * u).Bold().TextColor(linkCol).NoWrap()
					ui.Text(c, host).FontSize(10.5 * u).Bold().TextColor(ink).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
				})
				if path != "" {
					ui.Text(c, path).FontSize(8.2 * u).TextColor(soft).SingleLine().Ellipsis("…")
				} else if sub := strings.TrimSpace(item.Title); sub != "" && sub != host {
					ui.Text(c, sub).FontSize(8.2 * u).TextColor(soft).SingleLine().Ellipsis("…")
				}
			case model.AssetKindCode:
				snippet := strings.TrimSpace(item.Note)
				if snippet == "" {
					snippet = cache.textExcerpt(item.LocalFilePath)
				}
				if snippet == "" {
					snippet = strings.TrimSpace(item.Title)
				}
				ui.Box(c).FillWidth().Grow(1).MinHeight(0).Padding(4 * u).Radius(4 * u).Background(codeBG).Clip().Children(func() {
					ui.Text(c, snippet).Font("Menlo").FontSize(7.5 * u).TextColor(ink)
				})
			default:
				title := strings.TrimSpace(item.Title)
				body := strings.TrimSpace(item.Note)
				if body == "" && item.LocalFilePath != "" {
					body = cache.textExcerpt(item.LocalFilePath)
				}
				if title != "" {
					ui.Text(c, title).FontSize(10.5 * u).Bold().TextColor(ink).SingleLine().Ellipsis("…")
				}
				if body != "" {
					ui.Box(c).FillWidth().Grow(1).MinHeight(0).Clip().Children(func() {
						ui.Text(c, body).FontSize(8.3 * u).TextColor(soft)
					})
				}
			}
			ui.Box(c).Grow(1).MinHeight(0)
			ui.Text(c, formatNoteDate(item.CreatedAt)).FontSize(7.4 * u).TextColor(dateCol).NoWrap()
		})
	})
}

func renderFallbackFileSheet(c *ui.Context, item model.AssetItem, w, h float32, dark bool) {
	bg := ui.Hex("#F5F5F7")
	fg, sub := glassTextColors(dark)
	badgeBG := ui.RGBA(0, 0, 0, 0.08)
	if dark {
		bg = ui.Hex("#242426")
		badgeBG = ui.RGBA(255, 255, 255, 0.12)
	}
	ext := strings.ToUpper(strings.TrimPrefix(item.Ext, "."))
	if ext == "" {
		ext = "FILE"
	}
	title := strings.TrimSpace(item.Title)
	if title == "" {
		title = ext
	}
	ui.Column(c).Size(w, h).Padding(10, 10, 8, 10).Gap(6).Background(bg).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Grow(1).MinHeight(0)
		ui.Box(c).Padding(3, 8).Radius(6).Background(badgeBG).Children(func() {
			ui.Text(c, ext).FontSize(10).Bold().TextColor(fg).NoWrap()
		})
		ui.Text(c, title).FontSize(10.5).FontWeight(500).TextColor(sub).SingleLine().Ellipsis("…")
		ui.Box(c).Grow(1).MinHeight(0)
	})
}

// renderLineEntryGlassContent 渲染中轴常驻入口卡（Tendedero 磨砂玻璃框 + 居中图形标 + 标题 + 插件实时状态）。
func (a *AppController) renderLineEntryGlassContent(c *ui.Context, pl TilePlacement, desc plugin.NotchEntryDescriptor, dark bool) {
	innerRadius := LineFrameRadius - LineFrameInset
	innerW := max(1, pl.Rect.W-LineFrameInset*2)
	innerH := max(1, pl.Rect.H-LineFrameInset*2)
	fg, sub := glassTextColors(dark)
	accent := lineAccentColor(pl.Style)

	title := desc.Title
	if title == "" {
		title = pl.EntryKey
	}
	badge := 0
	summary := ""
	progress := (*float64)(nil)
	if mgr := a.currentPluginManager(); mgr != nil {
		if st, ok := mgr.EntryRuntimeState(pl.EntryKey); ok {
			if st.Badge != nil {
				badge = *st.Badge
			}
			summary, progress = st.Summary, st.Progress
		}
	}

	surfaceBG := ui.RGBA(255, 255, 255, 0.52)
	if dark {
		surfaceBG = ui.RGBA(28, 28, 30, 0.56)
	}
	inner := ui.Box(c.Key("line-entry-inner-"+pl.Key)).Absolute().
		Left(LineFrameInset).Top(LineFrameInset).Size(innerW, innerH).
		Radius(innerRadius).Background(surfaceBG).Clip().
		DrawOver(func(p *ui.Painter, r ui.Rect) {
			p.Stroke(r, ui.RGBA(255, 255, 255, 0.18), innerRadius, 0.5)
		})

	inner.Children(func() {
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
						pct := max(0, min(1, *progress))
						ui.Box(c).FillWidth().Height(5).Radius(2.5).Background(fg.Alpha(0.14)).Children(func() {
							ui.Box(c).Width(float32(pct) * 100).FillHeight().Radius(2.5).Background(accent)
						})
					} else if summary != "" {
						ui.Text(c, summary).FontSize(10).TextColor(sub).SingleLine().Ellipsis("…")
					} else {
						ui.Text(c, "轻点打开").FontSize(10).TextColor(sub).NoWrap()
					}
				})
			})
		default: // M
			ui.Column(c).Fill().Center().Padding(12, 6, 6, 6).Gap(4).Children(func() {
				drawEntryIconBox(c, desc.IconName, title, accent, fg, 22)
				ui.Text(c, title).FontSize(11).FontWeight(600).TextColor(fg).SingleLine().Ellipsis("…")
			})
		}

		if badge > 0 {
			label := fmt.Sprintf("%d", badge)
			if badge > 99 {
				label = "99+"
			}
			ui.Box(c).Absolute().Top(4).Right(4).MinWidth(16).Height(16).Padding(0, 4).Radius(8).Background(accent).Center().Children(func() {
				ui.Text(c, label).FontSize(9).Bold().TextColor(ui.Hex("#FFFFFF")).NoWrap()
			})
		}
	})
}

func drawEntryIconBox(c *ui.Context, iconName, title string, accent, fg ui.Color, size float32) {
	box := ui.Box(c).Size(size, size).Radius(size / 3).Background(accent.Alpha(0.16)).Center()
	switch iconName {
	case "main", "journal", "quicknote", "search":
		box.Draw(func(p *ui.Painter, r ui.Rect) {
			drawBuiltinEntryGlyph(p, r, iconName, accent)
		})
	default:
		box.Children(func() {
			ui.Text(c, strings.ToUpper(entryInitial(title))).FontSize(size * 0.5).Bold().TextColor(fg).NoWrap()
		})
	}
}

func drawBuiltinEntryGlyph(p *ui.Painter, r ui.Rect, name string, col ui.Color) {
	cx, cy := r.X+r.W/2, r.Y+r.H/2
	s := min(r.W, r.H) * 0.28
	switch name {
	case "main": // 2×2 网格资产库图标
		g := s * 0.85
		gap := s * 0.22
		p.Fill(ui.Rect{X: cx - g - gap/2, Y: cy - g - gap/2, W: g, H: g}, col, 1.8)
		p.Fill(ui.Rect{X: cx + gap/2, Y: cy - g - gap/2, W: g, H: g}, col, 1.8)
		p.Fill(ui.Rect{X: cx - g - gap/2, Y: cy + gap/2, W: g, H: g}, col, 1.8)
		p.Fill(ui.Rect{X: cx + gap/2, Y: cy + gap/2, W: g, H: g}, col, 1.8)
	case "journal": // 书页横线图标
		p.Stroke(ui.Rect{X: cx - s, Y: cy - s*1.1, W: s * 2, H: s * 2.2}, col, 2.2, 1.4)
		p.Line(cx-s*0.55, cy-s*0.3, cx+s*0.55, cy-s*0.3, 1.2, col)
		p.Line(cx-s*0.55, cy+s*0.35, cx+s*0.35, cy+s*0.35, 1.2, col)
	case "quicknote": // 闪电/钢笔斜线图标
		path := &ui.Path{}
		path.MoveTo(cx-s*0.7, cy+s*0.7)
		path.LineTo(cx+s*0.65, cy-s*0.65)
		p.StrokePath(path, 1.8, col)
		p.Fill(ui.Rect{X: cx - s*0.95, Y: cy + s*0.45, W: 3, H: 3}, col, 1.5)
	case "search": // 放大镜图标
		cr := s * 0.8
		p.Stroke(ui.Rect{X: cx - s*0.95, Y: cy - s*0.95, W: cr * 2, H: cr * 2}, col, cr, 1.5)
		handle := &ui.Path{}
		handle.MoveTo(cx+s*0.35, cy+s*0.35)
		handle.LineTo(cx+s*0.95, cy+s*0.95)
		p.StrokePath(handle, 1.6, col)
	}
}

func drawCornerGlyph(p *ui.Painter, r ui.Rect, unpin, dark bool) {
	col := ui.Hex("#1D1D1F")
	if dark {
		col = ui.Hex("#F5F5F7")
	}
	cx, cy := r.X+r.W/2, r.Y+r.H/2
	if unpin {
		// 极简斜杠解钉图标（mygo Painter.Line 仅支持水平/竖直线，斜线必须走 StrokePath）
		p.Stroke(ui.Rect{X: cx - 3.5, Y: cy - 3.5, W: 7, H: 7}, col, 3.5, 1.3)
		slash := &ui.Path{}
		slash.MoveTo(cx-3.2, cy-3.2)
		slash.LineTo(cx+3.2, cy+3.2)
		p.StrokePath(slash, 1.35, col)
		return
	}
	// 对齐 Tendedero PeggedView 8pt 粗体 xmark：居中两条 45° 交叉矢量路径
	const arm float32 = 3.2
	cross := &ui.Path{}
	cross.MoveTo(cx-arm, cy-arm)
	cross.LineTo(cx+arm, cy+arm)
	cross.MoveTo(cx+arm, cy-arm)
	cross.LineTo(cx-arm, cy+arm)
	p.StrokePath(cross, 1.5, col)
}

func drawPlayTriangle(p *ui.Painter, r ui.Rect, dark bool) {
	col := ui.Hex("#1D1D1F")
	if dark {
		col = ui.Hex("#F5F5F7")
	}
	cx, cy := r.X+r.W/2+1, r.Y+r.H/2
	tri := &ui.Path{}
	tri.MoveTo(cx-4, cy-5)
	tri.LineTo(cx+5, cy)
	tri.LineTo(cx-4, cy+5)
	tri.Close()
	p.FillPath(tri, col)
}

func (a *AppController) renderOverflowGlassCapsule(c *ui.Context, pl TilePlacement, scrollOffset float32, dark bool, opacity float32) {
	fg, _ := glassTextColors(dark)
	capBox := ui.Box(c.Key("line-ov-"+pl.Key)).Absolute().
		Left(pl.Rect.X+scrollOffset).Top(pl.Rect.Y).Size(pl.Rect.W, pl.Rect.H).
		Radius(pl.Rect.H/2).Center().Cursor(ui.CursorPointer).
		Material(glass.Glass{Native: true}).
		BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).
		Shadow(0, 4, 12, 0, ui.RGBA(0, 0, 0, 0.16)).
		Opacity(opacity)
	if capBox.Clicked() {
		filter := "recent"
		if pl.Key == "overflow-left" {
			filter = "pins"
		}
		a.openVueLineFilter(filter)
	}
	capBox.Children(func() {
		ui.Text(c, fmt.Sprintf("+%d", pl.OverflowCount)).FontSize(12).Bold().TextColor(fg).NoWrap()
	})
}

// lineTileAnchor 把卡片面板坐标换算为迷你浮窗屏幕坐标锚点。
func (a *AppController) lineTileAnchor(pl TilePlacement) miniAnchor {
	return miniAnchor{
		X: a.linePanelOriginX + pl.Rect.X,
		Y: a.linePanelOriginY + pl.Rect.Y,
		W: pl.Rect.W,
		H: pl.Rect.H,
	}
}

func lineAccentColor(st TileStyle) ui.Color {
	if st.Accent != "" {
		if c := normalizeHex(st.Accent); c != "" {
			return ui.Hex(c)
		}
	}
	return ColorNotchAccent
}

func boolFloat(b bool) float32 {
	if b {
		return 1
	}
	return 0
}

// entryInitial 取标题首字符（按 rune 整体取，绝不切碎多字节中文/emoji）。
func entryInitial(title string) string {
	for _, r := range title {
		return string(r)
	}
	return "?"
}

func parseLinkDisplay(item model.AssetItem) (host, path string) {
	raw := strings.TrimSpace(item.SourceURL)
	if raw == "" {
		raw = strings.TrimSpace(item.Note)
	}
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		host = strings.TrimPrefix(u.Host, "www.")
		if u.Path != "" && u.Path != "/" {
			path = u.Path
		}
		return host, path
	}
	if t := strings.TrimSpace(item.Title); t != "" {
		return t, ""
	}
	return "链接", ""
}

func formatNoteDate(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	now := time.Now()
	ly, lm, ld := t.Local().Date()
	ny, nm, nd := now.Local().Date()
	if ly == ny && lm == nm && ld == nd {
		return fmt.Sprintf("今天 %02d:%02d", t.Local().Hour(), t.Local().Minute())
	}
	yest := now.AddDate(0, 0, -1).Local()
	yy, ym, yd := yest.Date()
	if ly == yy && lm == ym && ld == yd {
		return fmt.Sprintf("昨天 %02d:%02d", t.Local().Hour(), t.Local().Minute())
	}
	return fmt.Sprintf("%d月%d日", int(lm), ld)
}
