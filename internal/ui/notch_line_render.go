package appui

import (
	"fmt"
	"strings"
	"time"

	"assetry/internal/core/model"
	"assetry/internal/plugin"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// Tendedero 形态挂线渲染（017 M3，原创 Go/mygo 实现，仅对标其几何与动效参数）：
// 顶部细挂绳（抛物线下垂）+ 卡片顶部衣夹 + 下落弹簧（response 0.42 / damping 0.72 →
// Spring Duration 420ms + Bounce 0.28）+ 悬停微抬（1.035 放大、-2pt 上移）。
// 仅动 transform/opacity，系统开启减弱动态效果时不做位移动画。

// lineRopeTop 是绳索端点相对 line-canvas 顶部的 y（端点贴近画布顶、弧垂于画布内）。
const lineRopeTop float32 = 8

// lineRopeY 返回绳子在 x 处的画布相对 y（ropeTop=8，抛物线中点下垂 sag=min(30, w*0.018)）。
func lineRopeY(x, w float32) float32 {
	const ropeTop float32 = lineRopeTop
	if w <= 0 {
		return ropeTop
	}
	sag := min(float32(30), w*0.018)
	f := x / w
	return ropeTop + 4*sag*f*(1-f)
}

// drawLineRope 按画布矩形 r 的原点绘制绳索：端点 y=r.Y+8、弧垂向下，全程落在 line-canvas 内，
// 不侵入其上方的头行标题栏（早先按窗口原点误画会穿透标题文字）。
func drawLineRope(p *ui.Painter, r ui.Rect) {
	const extend float32 = 20
	sag := min(float32(30), r.W*0.018)
	build := func(dy float32) *ui.Path {
		path := &ui.Path{}
		path.MoveTo(r.X-extend, r.Y+lineRopeTop+dy)
		path.QuadTo(r.X+r.W/2, r.Y+lineRopeTop+dy+2*sag, r.X+r.W+extend, r.Y+lineRopeTop+dy)
		return path
	}
	p.StrokePath(build(1.2), 1.4, ui.RGBA(0, 0, 0, 0.22))
	p.StrokePath(build(0), 1.2, ui.RGBA(140, 140, 140, 0.9))
	p.StrokePath(build(-0.35), 0.4, ui.RGBA(255, 255, 255, 0.35))
}

// roundedRectPath 生成圆角矩形 Path（衣夹矢量绘制用）。
func roundedRectPath(r ui.Rect, radius float32) *ui.Path {
	radius = min(radius, min(r.W, r.H)/2)
	p := &ui.Path{}
	x0, y0, x1, y1 := r.X, r.Y, r.X+r.W, r.Y+r.H
	p.MoveTo(x0+radius, y0)
	p.LineTo(x1-radius, y0)
	p.QuadTo(x1, y0, x1, y0+radius)
	p.LineTo(x1, y1-radius)
	p.QuadTo(x1, y1, x1-radius, y1)
	p.LineTo(x0+radius, y1)
	p.QuadTo(x0, y1, x0, y1-radius)
	p.LineTo(x0, y0+radius)
	p.QuadTo(x0, y0, x0+radius, y0)
	p.Close()
	return p
}

// drawClothespin 在 r 内画原创小衣夹（9×20pt）：银灰夹身（Pin 项用深空灰）+ 顶部线槽。
func drawClothespin(p *ui.Painter, r ui.Rect, pinned bool) {
	body := ui.Hex("#C9C9C2")
	stroke := ui.RGBA(60, 58, 52, 0.35)
	if pinned {
		body = ui.Hex("#5B5B55")
		stroke = ui.RGBA(255, 255, 255, 0.35)
	}
	p.FillPath(roundedRectPath(r, 3), body)
	p.StrokePath(roundedRectPath(r, 3), 0.6, stroke)
	slot := ui.Rect{X: r.X + 2, Y: r.Y + 7, W: r.W - 4, H: 1.6}
	p.FillPath(roundedRectPath(slot, 0.8), ui.RGBA(30, 28, 24, 0.45))
	springY := r.Y + r.H*0.45
	p.StrokePath((&ui.Path{}).MoveTo(r.X+1, springY).QuadTo(r.X+r.W/2, springY+2.5, r.X+r.W-1, springY), 0.8, ui.RGBA(30, 28, 24, 0.4))
}

func lineAccentColor(st TileStyle) ui.Color {
	if st.Accent != "" {
		if c := normalizeHex(st.Accent); c != "" {
			return ui.Hex(c)
		}
	}
	return ColorNotchAccent
}

// lineSkinColors 返回皮肤的背景/前景/边框/圆角。
func lineSkinColors(skin TileSkin, accent ui.Color, h float32) (bg, fg, border ui.Color, radius float32) {
	switch skin {
	case TileSkinMinimal:
		return ui.Transparent, ColorNotchWhite, ui.Transparent, 8
	case TileSkinCapsule:
		return accent.Alpha(0.28), ColorNotchWhite, accent.Alpha(0.5), h / 2
	case TileSkinCharcoal:
		return ui.Hex("#22221D"), ColorNotchWhite, ColorNotchWhite.Alpha(0.10), 12
	default: // clip-tag 暖纸签
		return ui.Hex("#F3EDE0"), ui.Hex("#3B352A"), ui.RGBA(90, 78, 58, 0.25), 10
	}
}

// renderNotchLinePanel 展开态：头行 + 三区挂线画布 + 紧凑动作行（替代旧展开面板的货架区）。
func (a *AppController) renderNotchLinePanel(c *ui.Context) {
	a.ensurePrefs()
	// 渲染帧运行在绘制线程：屏宽读控制器缓存（窗口边界计算时刷新），禁止在此调 Screen API 等主线程。
	screenW := a.lineScreenW
	if screenW <= 0 {
		screenW = 1440
	}
	winW, winH, layout := a.lineExpandedWindowSize(screenW)
	// 面板宽绝不超过刘海窗口当前实际宽（窗口尺寸同步滞后一帧时防左右裁切）。
	if a.notchWin != nil && !a.notchWin.IsDestroyed() {
		if bw := a.notchWin.Bounds().Width; bw > 0 && winW > bw {
			winW = bw
		}
	}
	descByKey := make(map[string]plugin.NotchEntryDescriptor)
	for _, d := range a.availableNotchEntries() {
		descByKey[d.Key] = d
	}
	panel := ui.Column(c.Key("notch-line")).Size(float32(winW), float32(winH)).
		AlignItems(ui.Center).
		Padding(10, linePanelPadX, 12, linePanelPadX).Gap(8).
		Draw(func(p *ui.Painter, r ui.Rect) { drawNotchShell(p, r, 22, 0.36) })

	panel.Children(func() {
		// 头行：状态点 + 库名 + 提示 + 钉/主窗/设置。
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			dot := ColorNotchAccent
			if a.store.IsLibraryDisconnected {
				dot = ColorNotchAmber
			}
			ui.Box(c).Size(7, 7).Radius(3.5).Shrink(0).Background(dot)
			ui.Text(c, "assetry").FontSize(12).Bold().TextColor(ColorNotchWhite).Shrink(0).NoWrap()
			ui.Text(c, "·").FontSize(12).TextColor(ColorNotchMuted).Shrink(0).NoWrap()
			ui.Text(c, a.store.LibraryDisplayName()).FontSize(11.5).TextColor(ColorNotchWhite.Alpha(0.82)).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
			if a.store.IsLibraryDisconnected {
				ui.Box(c).Padding(2, 6).Radius(8).Shrink(0).Background(ColorNotchWarn.Alpha(0.36)).Children(func() {
					ui.Text(c, "路径失联").FontSize(10).Bold().TextColor(ColorNotchAmber).NoWrap()
				})
			}
			if a.view.IngestBusy {
				a.renderIngestBusyInline(c, "line-ingest")
			} else if a.view.NotchStatusHint != "" {
				ui.Text(c, a.view.NotchStatusHint).FontSize(10.5).TextColor(ColorNotchAccent).Grow(1).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(a.view.NotchStatusHint)
			} else {
				ui.Box(c).Grow(1).MinWidth(0)
			}
			a.renderNotchTopButton(c, "pin", "钉", a.view.IsNotchPinned, "钉住 / 取消钉住挂线面板", a.view.ToggleNotchPin)
			a.renderNotchTopButton(c, "main", "主窗", false, "打开 assetry 主窗口", a.openPrimarySurface)
			a.renderNotchTopButton(c, "lib", "设置", false, "打开 assetry 偏好设置", a.openVueSettings)
		})

		if a.store.IsLibraryDisconnected {
			ui.Row(c).FillWidth().Height(56).Padding(0, 12).Gap(10).AlignItems(ui.Center).Radius(12).Background(ColorNotchCard).Children(func() {
				ui.Column(c).Grow(1).Gap(2).Children(func() {
					ui.Text(c, "资产库目录已失联："+a.store.DisconnectedPathText).FontSize(11).Bold().TextColor(ColorNotchWhite)
					ui.Text(c, "请接回硬盘后重新定位，或切到其他本地库").FontSize(10).TextColor(ColorNotchWhite.Alpha(0.62))
				})
				reBtn := ui.Box(c.Key("line-reloc")).Padding(5, 10).Radius(8).Background(ColorNotchWarn).Cursor(ui.CursorPointer)
				if reBtn.Clicked() {
					a.openVueSettings()
				}
				reBtn.Children(func() { ui.Text(c, "重新定位").FontSize(10.5).Bold().TextColor(ColorNotchWhite) })
			})
		} else {
			a.renderLineCanvas(c, layout, descByKey)
		}

		a.renderLineActions(c, layout)
	})
}

func (a *AppController) renderLineCanvas(c *ui.Context, layout LineLayoutResult, descByKey map[string]plugin.NotchEntryDescriptor) {
	canvasW, canvasH := layout.WindowWidth, layout.WindowHeight
	canvas := ui.Box(c.Key("line-canvas")).Size(canvasW, canvasH).Draw(func(p *ui.Painter, r ui.Rect) {
		drawLineRope(p, r)
	})
	canvas.Children(func() {
		for _, pl := range layout.Placements {
			a.renderLineTile(c, pl, layout, descByKey)
		}
		// 衣夹层（在卡片之上单独绘制，避免被卡片 Clip 裁掉上沿）。
		for _, pl := range layout.Placements {
			if pl.Kind == LineTileOverflow {
				continue
			}
			if pl.Style.Skin != TileSkinClipTag && pl.Kind == LineTileEntry {
				continue
			}
			relX := pl.Rect.X - layout.WindowX
			cx := relX + pl.Rect.W/2
			ui.Box(c.Key("line-clip-"+pl.Key)).Absolute().Left(cx-4.5).Top(pl.Rect.Y-10).Size(9, 20).
				Draw(func(p *ui.Painter, r ui.Rect) { drawClothespin(p, r, pl.Kind == LineTilePin) })
		}
		if len(layout.Placements) == 0 {
			ui.Box(c).Absolute().Left(canvasW/2 - 130).Top(LineRopeHeight + 18).Width(260).Center().Children(func() {
				ui.Text(c, "拖张截图或点下方「粘贴」开始收集").FontSize(11).TextColor(ColorNotchMuted)
			})
		}
	})
}

func (a *AppController) renderLineActions(c *ui.Context, layout LineLayoutResult) {
	if a.view.IsNotchQuickTextOpen && a.prefs.Notch.ShowQuickText {
		a.renderNotchQuickTextComposer(c)
		return
	}
	hasFlow := false
	for _, pl := range layout.Placements {
		if pl.Zone == LineZoneFlow {
			hasFlow = true
			break
		}
	}
	ui.Row(c).FillWidth().Height(lineActionsHeight).AlignItems(ui.Center).Gap(8).Children(func() {
		a.renderLineActionButton(c, "paste", "粘贴 ⌘V", func() { a.pasteClipboardIntoLibrary(true) })
		if a.prefs.Notch.ShowQuickText {
			a.renderLineActionButton(c, "note", "记笔记", func() {
				a.notchQuickDraft, a.view.IsNotchSearchExpanded, a.view.IsNotchQuickTextOpen = "", false, true
				if a.notchWin != nil {
					a.notchWin.Focus()
				}
			})
		}
		a.renderLineActionButton(c, "import", "导入文件", func() { a.importFilesAsync(true) })
		if a.view.IsNotchSearchExpanded {
			ui.Row(c.Key("line-search-box")).Width(220).Height(30).Padding(0, 8).Gap(6).AlignItems(ui.Center).
				Radius(8).Background(ColorNotchInputBg).Border(1.2, ColorNotchFocus).Children(func() {
				ui.Text(c, "搜").FontSize(10.5).Bold().TextColor(ColorNotchAccent)
				_ = ui.TextInput(c.Key("line-search-input"), &a.view.NotchSearchQuery).Placeholder("搜索标题、标签或图中文字…").FontSize(11).Grow(1).AutoFocus()
				closeBtn := ui.Box(c.Key("line-search-close")).Padding(2, 4).Cursor(ui.CursorPointer)
				if closeBtn.Clicked() {
					a.view.NotchSearchQuery, a.view.IsNotchSearchExpanded = "", false
				}
				closeBtn.Children(func() { ui.Text(c, "收起").FontSize(10).TextColor(ColorNotchMuted) })
			})
		} else {
			a.renderLineActionButton(c, "search", "搜索", func() {
				a.view.IsNotchQuickTextOpen, a.view.IsNotchSearchExpanded = false, true
				if a.notchWin != nil {
					a.notchWin.Focus()
				}
			})
		}
		if hasFlow {
			a.renderLineActionButton(c, "clear-flow", "清空右区", func() { a.clearFlowFromLine() })
		}
		ui.Box(c).Grow(1).MinWidth(0)
		allBtn := ui.Row(c.Key("line-open-all")).Gap(3).AlignItems(ui.Center).Cursor(ui.CursorPointer)
		if allBtn.Clicked() {
			a.openVueMainWindow() // alias kept below
		}
		allBtn.Children(func() {
			ui.Text(c, fmt.Sprintf("全部 %d ›", a.view.TotalCount(a.store))).FontSize(11).TextColor(ColorNotchWhite.Alpha(0.7))
		})
	})
}

func (a *AppController) openVueMainWindow() { a.openPrimarySurface() }

func (a *AppController) renderLineActionButton(c *ui.Context, key, label string, onClick func()) {
	btn := ui.Box(c.Key("line-act-"+key)).Height(30).Padding(0, 12).Radius(8).Background(ColorNotchCard).
		Border(1, ColorNotchWhite.Alpha(0.08)).Center().Cursor(ui.CursorPointer)
	if btn.Hovered() {
		btn.Background(ColorNotchCardHov)
	}
	if btn.Clicked() {
		onClick()
	}
	btn.Children(func() { ui.Text(c, label).FontSize(11).Bold().TextColor(ColorNotchWhite.Alpha(0.88)).NoWrap() })
}

// lineTileAnchor 把卡片屏幕坐标换算为迷你浮窗锚点（窗口左上 + 窗内偏移）。
func (a *AppController) lineTileAnchor(pl TilePlacement, layout LineLayoutResult) miniAnchor {
	relX := pl.Rect.X - layout.WindowX
	winX, winY := float32(0), float32(0)
	if a.notchWin != nil && !a.notchWin.IsDestroyed() {
		b := a.notchWin.Bounds()
		winX, winY = float32(b.X), float32(b.Y)
	}
	return miniAnchor{X: winX + relX, Y: winY + pl.Rect.Y, W: pl.Rect.W, H: pl.Rect.H}
}

func (a *AppController) renderLineTile(c *ui.Context, pl TilePlacement, layout LineLayoutResult, descByKey map[string]plugin.NotchEntryDescriptor) {
	relX := pl.Rect.X - layout.WindowX
	accent := lineAccentColor(pl.Style)
	bg, fg, border, radius := lineSkinColors(pl.Style.Skin, accent, pl.Rect.H)
	w, h := pl.Rect.W, pl.Rect.H

	tile := ui.Box(c.Key("line-tile-"+pl.Key)).Absolute().Left(relX).Top(pl.Rect.Y).Size(w, h).
		Radius(radius).Background(bg).Border(1, border).Clip().Cursor(ui.CursorPointer)
	transpBg := pl.Style.Skin == TileSkinMinimal
	if transpBg {
		tile.Border(0, ui.Transparent)
	}
	reduce := notchReduceMotion()
	hovered := tile.Hovered()
	if !reduce {
		p := tile.Spring("line-drop-"+pl.Key, 1.0, ui.SpringOptions{Duration: 420 * time.Millisecond, Bounce: 0.28})
		lift := tile.AnimateWith("line-hover-"+pl.Key, boolFloat(hovered), 180*time.Millisecond, ui.EaseOut)
		tile.Translate(0, -(1-p)*40-lift*2)
		if lift > 0.01 {
			s := float32(1) + float32(lift)*0.035
			tile.Scale(s, s)
		}
	}

	var pinHit, featHit, closeHit bool
	isItem := pl.Kind == LineTilePin || pl.Kind == LineTileFlow
	var item model.AssetItem
	itemOK := false
	if isItem {
		item, itemOK = a.lineItemByUID(pl.UID)
		tile.Tooltip("单击复制 · 双击在主窗查看 · 拖出自动副本（原文件不动）").
			DragDataFrom(func() transfer.Data {
				if it, ok := a.lineItemByUID(pl.UID); ok {
					return a.makeLineTransferData(it)
				}
				return transfer.TextData(pl.UID)
			}, transfer.DragOptions{Operations: transfer.Copy})
		tile.ContextMenu(func(m *ui.Menu) {
			if itemOK {
				if m.Item("在主窗查看").Chosen() {
					a.view.SelectedItemID = item.ID
					a.openVueItem(item.ID)
				}
				pinned := a.linePrefs().IsPinned(pl.UID)
				pinLabel := "固定到挂线左区"
				if pinned {
					pinLabel = "取消固定"
				}
				if m.Item(pinLabel).Chosen() {
					a.togglePinFromLine(pl.UID)
				}
				featLabel := "标精选 / 入藏"
				if item.AssetTier == model.AssetTierAsset && item.Space != model.ItemSpaceCollection {
					featLabel = "放回原始资料"
				}
				if m.Item(featLabel).Chosen() {
					a.toggleFeaturedFromLine(item)
				}
				m.Separator()
				if m.Item("移入废纸篓").Danger().Chosen() {
					a.deleteItemFromLine(item)
				}
				if m.Item("移出挂线（不删文件）").Chosen() {
					a.dismissFromLine(pl.UID)
					a.setLineHint("已移出挂线，文件未动")
				}
			}
		})
	}

	tile.Children(func() {
		switch pl.Kind {
		case LineTileOverflow:
			ui.Box(c).Fill().Center().Children(func() {
				ui.Text(c, fmt.Sprintf("+%d", pl.OverflowCount)).FontSize(12).Bold().TextColor(fg).NoWrap()
			})
		case LineTileEntry:
			a.renderLineEntryContent(c, pl, descByKey[pl.EntryKey], fg, accent)
		default:
			a.renderLineItemContent(c, pl, item, itemOK, fg)
		}
		if hovered && isItem && itemOK {
			a.renderLineItemActions(c, pl, item, fg, &pinHit, &featHit, &closeHit)
		}
	})

	// 动作行优先（避免与卡片单击同时触发复制）。
	if isItem && itemOK && (pinHit || featHit || closeHit) {
		a.lineFrameActionKey = pl.Key
		switch {
		case closeHit:
			a.dismissFromLine(pl.UID)
			a.setLineHint("已移出挂线，文件未动")
		case pinHit:
			a.togglePinFromLine(pl.UID)
		case featHit:
			a.toggleFeaturedFromLine(item)
		}
		return
	}
	if pl.Kind == LineTileOverflow {
		if tile.Clicked() {
			filter := "recent"
			if pl.Key == "overflow-left" {
				filter = "pins"
			}
			a.openVueLineFilter(filter)
		}
		return
	}
	if pl.Kind == LineTileEntry {
		if tile.Clicked() {
			desc, ok := descByKey[pl.EntryKey]
			if ok {
				a.activateNotchEntry(desc, a.lineTileAnchor(pl, layout))
			} else {
				a.openPrimarySurface()
			}
		}
		return
	}
	if !itemOK {
		return
	}
	if tile.DoubleClicked() {
		a.view.SelectedItemID = item.ID
		a.openVueItem(item.ID)
		return
	}
	if tile.Clicked() && a.lineFrameActionKey != pl.Key {
		a.copyItemFromLine(item)
	}
}

func boolFloat(b bool) float32 {
	if b {
		return 1
	}
	return 0
}

// renderLineItemActions 悬停浮现：固定 / 精选 / ×（× 只移出挂线，绝不删文件）。
func (a *AppController) renderLineItemActions(c *ui.Context, pl TilePlacement, item model.AssetItem, fg ui.Color, pinHit, featHit, closeHit *bool) {
	pinned := a.linePrefs().IsPinned(pl.UID)
	featured := item.AssetTier == model.AssetTierAsset && item.Space != model.ItemSpaceCollection
	darkOnLight := pl.Style.Skin == TileSkinClipTag
	btnBG := func(active bool) ui.Color {
		if active {
			return ColorNotchAccent
		}
		if darkOnLight {
			return ui.RGBA(255, 255, 255, 0.85)
		}
		return ColorNotchBlack.Alpha(0.72)
	}
	btnFG := func(active bool) ui.Color {
		if active {
			return ColorNotchBlack
		}
		if darkOnLight {
			return ui.Hex("#3B352A")
		}
		return ColorNotchWhite
	}
	small := func(key, label, tip string, active bool, hit *bool) {
		btn := ui.Box(c.Key(key)).Padding(2, 5).Radius(8).Shrink(0).Background(btnBG(active)).Cursor(ui.CursorPointer).Tooltip(tip)
		if btn.Clicked() {
			*hit = true
		}
		btn.Children(func() { ui.Text(c, label).FontSize(9.5).Bold().TextColor(btnFG(active)).NoWrap() })
	}
	pinLabel, featLabel, closeLabel := lineHoverActionLabels(pinned, featured)
	// 紧凑单字标签保证整条宽度留在 88pt 标准卡内侧（Top/Right 各 4pt），不再被卡片 Clip 裁掉左半。
	ui.Row(c.Key("line-acts-" + pl.Key)).Absolute().Top(4).Right(4).Gap(3).AlignItems(ui.Center).Children(func() {
		small("line-pin-"+pl.Key, pinLabel, "固定到挂线左区", pinned, pinHit)
		small("line-feat-"+pl.Key, featLabel, "标为精选资产", featured, featHit)
		small("line-close-"+pl.Key, closeLabel, "移出挂线（不删文件）", false, closeHit)
	})
	_ = fg
}

// lineHoverActionLabels 悬停操作条紧凑标签（纯函数）：钉 / 精或★ / ×，保证落进标准卡宽。
func lineHoverActionLabels(pinned, featured bool) (pinLabel, featLabel, closeLabel string) {
	pinLabel = "钉"
	if pinned {
		pinLabel = "已钉"
	}
	featLabel = "精"
	if featured {
		featLabel = "★"
	}
	return pinLabel, featLabel, "×"
}

// entryInitial 取标题首字符（按 rune 整体取，严禁按字节切片切碎多字节字符出 U+FFFD）。
func entryInitial(title string) string {
	for _, r := range title {
		return string(r)
	}
	return "?"
}

func (a *AppController) renderLineEntryContent(c *ui.Context, pl TilePlacement, desc plugin.NotchEntryDescriptor, fg, accent ui.Color) {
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
	initial := strings.ToUpper(entryInitial(title))
	content := func() {
		switch pl.Style.Size {
		case TileSizeS:
			ui.Text(c, initial).FontSize(14).Bold().TextColor(fg).NoWrap()
		case TileSizeL:
			ui.Column(c).Fill().Padding(8, 12).Gap(3).Children(func() {
				ui.Text(c, title).FontSize(12).Bold().TextColor(fg).NoWrap()
				if progress != nil {
					pct := max(0, min(1, *progress))
					ui.Box(c).FillWidth().Height(5).Radius(2.5).Background(fg.Alpha(0.18)).Children(func() {
						ui.Box(c).Width(float32(pct) * 140).FillHeight().Radius(2.5).Background(accent)
					})
				} else if summary != "" {
					ui.Text(c, summary).FontSize(10).TextColor(fg.Alpha(0.75)).SingleLine().Ellipsis("…")
				} else {
					ui.Text(c, "轻点打开").FontSize(10).TextColor(fg.Alpha(0.65)).NoWrap()
				}
			})
		default: // M
			ui.Column(c).Fill().Padding(6, 8).Gap(2).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(8, 8).Radius(4).Background(accent)
				ui.Text(c, title).FontSize(11).Bold().TextColor(fg).NoWrap()
			})
		}
		if badge > 0 {
			label := fmt.Sprintf("%d", badge)
			if badge > 99 {
				label = "99+"
			}
			ui.Box(c).Absolute().Top(3).Right(3).MinWidth(16).Height(16).Padding(0, 4).Radius(8).Background(accent).Center().Children(func() {
				ui.Text(c, label).FontSize(9).Bold().TextColor(ColorNotchBlack).NoWrap()
			})
		}
	}
	ui.Box(c).Fill().Children(content)
}

func (a *AppController) renderLineItemContent(c *ui.Context, pl TilePlacement, item model.AssetItem, itemOK bool, fg ui.Color) {
	title := "条目已不存在"
	if itemOK {
		title = item.Title
		if g, ok := a.store.GroupForItem(item.ID); ok {
			title = model.DisplayTitleForGroup(g)
		}
		if strings.TrimSpace(title) == "" {
			title = "未命名条目"
		}
	}
	switch pl.Style.Size {
	case TileSizeS:
		if itemOK {
			drawNotchThumb(c, a.bitmaps, item, pl.Rect.W, pl.Rect.H)
		} else {
			ui.Box(c).Fill().Center().Children(func() { ui.Text(c, "?").FontSize(12).TextColor(fg) })
		}
	case TileSizeL:
		ui.Row(c).Fill().Padding(6).Gap(8).AlignItems(ui.Center).Children(func() {
			if itemOK {
				ui.Box(c).Size(52, 52).Radius(8).Clip().Shrink(0).Children(func() {
					drawNotchThumb(c, a.bitmaps, item, 52, 52)
				})
			}
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, title).FontSize(11.5).Bold().TextColor(fg).SingleLine().Ellipsis("…")
				sub := "已删除条目"
				if itemOK {
					sub = lineItemSubtitle(item)
				}
				ui.Text(c, sub).FontSize(10).TextColor(fg.Alpha(0.7)).SingleLine().Ellipsis("…")
			})
		})
	default: // M
		ui.Column(c).Fill().Padding(4).Gap(3).Children(func() {
			if itemOK {
				ui.Box(c).FillWidth().Height(pl.Rect.H - 26).Radius(6).Clip().Children(func() {
					drawNotchThumb(c, a.bitmaps, item, pl.Rect.W-8, pl.Rect.H-26)
				})
			}
			ui.Box(c).FillWidth().Clip().Children(func() {
				ui.Text(c, title).FontSize(10.5).TextColor(fg).NoWrap()
			})
		})
	}
}

func lineItemSubtitle(item model.AssetItem) string {
	parts := []string{}
	if item.Ext != "" {
		parts = append(parts, strings.ToUpper(strings.TrimPrefix(item.Ext, ".")))
	} else {
		switch item.Kind {
		case model.AssetKindLink:
			parts = append(parts, "链接")
		case model.AssetKindNote:
			parts = append(parts, "笔记")
		case model.AssetKindImage:
			parts = append(parts, "图片")
		default:
			parts = append(parts, "文件")
		}
	}
	if item.AssetTier == model.AssetTierAsset {
		parts = append(parts, "精选")
	}
	if len(item.Tags) > 0 {
		parts = append(parts, "#"+item.Tags[0])
	}
	return strings.Join(parts, " · ")
}
