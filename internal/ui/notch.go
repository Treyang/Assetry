package appui

import (
	"fmt"
	"math"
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

var notchDropOpts = transfer.DropOptions{
	Formats:    []transfer.Format{transfer.FileList, transfer.URIList, transfer.Text},
	Operations: transfer.Copy | transfer.Move,
}

// 024 Tendedero 形态挂线控制器：
// - 彻底移除黑色刘海壳体与收起态药丸：收起后向上滑藏并隐藏窗口，屏幕上零残留；
// - 30Hz 指针检测：菜单栏中段 1/3（避开物理刘海）静止悬停滑下、离开 0.5s 自动收回、空白区完全鼠标穿透；
// - 拖放接收与收容整理保留轻量磨砂玻璃浮条，统一跟随系统浅/暗外观。

// startClotheslineTracker 启动 30Hz 指针与显隐轮询（仅生产运行态调用，无头单测不启动）。
func (a *AppController) startClotheslineTracker() {
	if a == nil || !a.appReady || a.quitting {
		return
	}
	a.lineTickMu.Lock()
	if a.lineTickStop != nil {
		a.lineTickMu.Unlock()
		return
	}
	stop := make(chan struct{})
	a.lineTickStop = stop
	a.lineTickMu.Unlock()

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
				if !inFlight.CompareAndSwap(false, true) {
					continue
				}
				mygo.RunOnMain(func() {
					defer inFlight.Store(false)
					if a.quitting {
						return
					}
					a.tickClothesline()
				})
			}
		}
	}()
}

func (a *AppController) stopClotheslineTracker() {
	if a == nil {
		return
	}
	a.lineTickMu.Lock()
	stop := a.lineTickStop
	a.lineTickStop = nil
	a.lineTickMu.Unlock()
	if stop != nil {
		close(stop)
	}
}

// tickClothesline 主线程 30Hz 显隐、鼠标穿透、微风与下坠空位推进。
func (a *AppController) tickClothesline() {
	a.ensurePrefs()
	if !a.prefs.Notch.Enabled || a.notchWin == nil || a.notchWin.IsDestroyed() {
		return
	}
	mx, my, buttons, dragCount, metrics, ok := queryPointerAndDisplay()
	if !ok {
		return
	}
	now := time.Now()
	a.lineLastMetrics = metrics

	a.lineHitRectsMu.Lock()
	hits := append([]LineRect(nil), a.lineHitRects...)
	a.lineHitRectsMu.Unlock()

	panelRect := LineRect{
		X: a.linePanelOriginX, Y: a.linePanelOriginY,
		W: a.linePanelW, H: a.linePanelH,
	}
	if panelRect.W <= 0 {
		panelRect = LineRect{
			X: metrics.VisibleFrame.X, Y: metrics.VisibleFrame.Y,
			W: metrics.VisibleFrame.W, H: max(float32(210), a.linePanelH),
		}
	}

	blocked := primaryDisplayIsFullScreenSpace() || missionControlIsOpen()
	busy := a.miniAnyVisible() || a.linePreview.open || a.organizeEditor != organizeEditorNone ||
		a.lineDragActive || (a.view != nil && a.view.NotchState.Kind == NotchOrganizeToast)

	currentlyDrop := a.view != nil && a.view.NotchState.Kind == NotchDropTarget
	act := a.lineReveal.Tick(RevealTickInput{
		Now:                 now,
		MouseX:              mx,
		MouseY:              my,
		Buttons:             buttons,
		DragPasteboardCount: dragCount,
		Metrics:             metrics,
		PanelRect:           panelRect,
		HitRects:            hits,
		HoverExpandEnabled:  a.prefs.Notch.HoverExpand,
		HoverDelay:          time.Duration(max(0, a.prefs.Notch.HoverDelayMs)) * time.Millisecond,
		HasVisibleContent:   a.hasLineVisibleContent(),
		BlockedBySystem:     blocked,
		BusyExternal:        busy,
		CurrentlyRevealed:   a.lineRevealed,
		CurrentlyDropTarget: currentlyDrop,
		LineDraggingOut:     a.lineDragActive,
	})

	if act.EnterDrop {
		a.enterClotheslineDropTarget(metrics)
		return
	}
	if act.LeaveDrop {
		a.leaveClotheslineDropTarget()
	}
	if act.Reveal {
		a.revealClotheslineOnMetrics(metrics, false, 0)
		return
	}
	if act.Retract {
		a.retractClothesline()
		return
	}
	if act.CloseGaps {
		a.closeLineGaps()
	}

	if a.lineRevealed || currentlyDrop {
		if a.notchWin.IgnoresMouseEvents() != act.IgnoreMouse {
			a.notchWin.SetIgnoreMouseEvents(act.IgnoreMouse)
		}
		a.maybeTriggerBreeze(now)
	}
}

// maybeTriggerBreeze 挂线展开期间按 4.5~8.5s 周期触发微风轻吹（对齐 Tendedero Line.scheduleGust）。
func (a *AppController) maybeTriggerBreeze(now time.Time) {
	if !a.lineRevealed || notchReduceMotion() {
		return
	}
	if a.lineLastGustAt.IsZero() {
		a.lineLastGustAt = now
		a.lineNextGustAfter = 4500 * time.Millisecond
		return
	}
	if now.Sub(a.lineLastGustAt) < a.lineNextGustAfter {
		return
	}
	a.lineLastGustAt = now
	// 确定性伪随机间隔 5.0s ~ 8.0s，避免机械节拍感。
	jitter := time.Duration((now.UnixNano()>>8)%3000) * time.Millisecond
	a.lineNextGustAfter = 5*time.Second + jitter

	screenW := a.lineScreenW
	if screenW <= 0 {
		screenW = 1440
	}
	layout := a.buildLineLayout(screenW)
	idx := 0
	for _, pl := range layout.Placements {
		if pl.Kind == LineTileOverflow || pl.Falling {
			continue
		}
		// 模拟微风从左至右掠过绳索（错峰 0~0.35s，摆角 1.6°~3.4°）。
		delay := time.Duration(min(350, idx*45)) * time.Millisecond
		deg := 1.8 + float64((now.UnixNano()+int64(idx*37))%150)/100.0
		if (idx+int(now.Unix()))%2 == 1 {
			deg = -deg
		}
		a.nudgeLineCard(pl.Key, deg, now.Add(delay))
		idx++
	}
	if a.notchWin != nil && !a.notchWin.IsDestroyed() {
		a.notchWin.Invalidate()
	}
}

func (a *AppController) enterClotheslineDropTarget(metrics ScreenMetrics) {
	if a.view != nil {
		a.view.EnterNotchDropTarget(a.store)
	}
	a.lineRetractHideGen++
	a.lineRevealed = true
	a.lineRevealChangedAt = time.Now()
	a.placeClotheslineOnMetrics(metrics)
	if a.notchWin != nil && !a.notchWin.IsDestroyed() {
		a.notchWin.SetIgnoreMouseEvents(false)
		a.notchWin.ShowInactive()
		orderFrontClothesline(a.notchWin)
		a.notchWin.Invalidate()
	}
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

// revealClotheslineOnMetrics 展开挂线并平滑滑下（pinned=true 主动打开，peekFor>0 新截图预览）。
func (a *AppController) revealClotheslineOnMetrics(metrics ScreenMetrics, pinned bool, peekFor time.Duration) {
	a.ensurePrefs()
	if !a.prefs.Notch.Enabled {
		return
	}
	now := time.Now()
	a.lineRetractHideGen++
	if pinned {
		a.lineReveal.MarkOpenedOnPurpose()
	}
	if peekFor > 0 {
		a.lineReveal.MarkPeek(now, peekFor)
	}
	wasRevealed := a.lineRevealed
	a.lineRevealed = true
	if !wasRevealed {
		a.lineRevealChangedAt = now
		a.lineScroll.X = 0
		a.lineLastGustAt = now
		a.lineNextGustAfter = 4200 * time.Millisecond
	}
	if a.view != nil && a.view.NotchState.Kind == NotchCollapsed {
		a.view.ExpandNotch(a.store)
	}
	a.placeClotheslineOnMetrics(metrics)
	if a.notchWin != nil && !a.notchWin.IsDestroyed() {
		a.notchWin.ShowInactive()
		orderFrontClothesline(a.notchWin)
		a.notchWin.Invalidate()
	}
	a.refreshTrayMenu()
}

// revealClothesline 在当前指针所在屏（或主屏）展开挂线。
func (a *AppController) revealClothesline(pinned bool, peekFor time.Duration) {
	_, _, _, _, metrics, ok := queryPointerAndDisplay()
	if !ok {
		metrics = a.fallbackScreenMetrics()
	}
	a.revealClotheslineOnMetrics(metrics, pinned, peekFor)
}

// peekClothesline 新截图或新素材入库后短暂滑下预览 2.5s（对齐 Tendedero comeDown + reveal(peekFor: 2.5)）。
func (a *AppController) peekClothesline(d time.Duration) {
	if d <= 0 {
		d = linePeekDuration
	}
	a.revealClothesline(false, d)
}

// retractClothesline 平滑收起挂线至菜单栏上方并在动画完成后隐藏窗口（屏幕零残留）。
func (a *AppController) retractClothesline() {
	if !a.lineRevealed && (a.view == nil || a.view.NotchState.Kind == NotchCollapsed) {
		return
	}
	a.lineRevealed = false
	a.lineRevealChangedAt = time.Now()
	a.lineReveal.ResetRetracted()
	a.organizeEditor = organizeEditorNone
	if a.view != nil {
		a.view.IsNotchPinned = false
		a.view.CollapseNotchIfUnpinned()
	}
	a.closeMiniPopover(miniSlotTrusted)
	a.closeMiniPopover(miniSlotPlugin)
	if a.notchWin != nil && !a.notchWin.IsDestroyed() {
		a.notchWin.SetIgnoreMouseEvents(true)
		a.notchWin.Invalidate()
	}
	a.refreshTrayMenu()

	// 等待 220ms 收起动画结束后彻底隐藏窗口，避免透明条残留桌面之上。
	a.lineRetractHideGen++
	gen := a.lineRetractHideGen
	delay := 260 * time.Millisecond
	if notchReduceMotion() {
		delay = 0
	}
	if delay == 0 {
		if a.notchWin != nil && !a.notchWin.IsDestroyed() && !a.lineRevealed {
			a.notchWin.Hide()
		}
		return
	}
	time.AfterFunc(delay, func() {
		mygo.RunOnMain(func() {
			if a.quitting || a.lineRevealed || gen != a.lineRetractHideGen {
				return
			}
			if a.notchWin != nil && !a.notchWin.IsDestroyed() {
				a.notchWin.Hide()
			}
		})
	})
}

func (a *AppController) fallbackScreenMetrics() ScreenMetrics {
	display := mygo.Screen.PrimaryDisplay()
	bw := float32(display.Bounds.Width)
	bh := float32(display.Bounds.Height)
	if bw <= 0 {
		bw = 1440
	}
	if bh <= 0 {
		bh = 900
	}
	visY := float32(display.WorkArea.Y)
	visW := float32(display.WorkArea.Width)
	visH := float32(display.WorkArea.Height)
	if visW <= 0 {
		visW = bw
	}
	if visH <= 0 {
		visH = bh - 25
	}
	barH := visY - float32(display.Bounds.Y)
	if barH < 1 {
		barH = 25
		visY = float32(display.Bounds.Y) + barH
	}
	return ScreenMetrics{
		Bounds:       LineRect{X: float32(display.Bounds.X), Y: float32(display.Bounds.Y), W: bw, H: bh},
		VisibleFrame: LineRect{X: float32(display.Bounds.X), Y: visY, W: visW, H: visH},
		MenuBar:      LineRect{X: float32(display.Bounds.X), Y: float32(display.Bounds.Y), W: bw, H: barH},
	}
}

func (a *AppController) placeClotheslineOnMetrics(metrics ScreenMetrics) {
	screenW := metrics.VisibleFrame.W
	if screenW <= 0 {
		screenW = 1440
	}
	a.lineScreenW = screenW
	w, h, _ := a.lineExpandedWindowSize(screenW)
	a.linePanelOriginX = metrics.VisibleFrame.X
	a.linePanelOriginY = metrics.VisibleFrame.Y
	a.linePanelW = float32(w)
	a.linePanelH = float32(h)
	bounds := mygo.Rectangle{
		X:      int(math.Round(float64(metrics.VisibleFrame.X))),
		Y:      int(math.Round(float64(metrics.VisibleFrame.Y))),
		Width:  w,
		Height: h,
	}
	if a.notchWin != nil && !a.notchWin.IsDestroyed() {
		applyNotchWindowTopmost(a.notchWin, bounds)
	}
}

// renderNotchView Tendedero 形态挂线主渲染回调（完全无黑色刘海壳、无药丸、无顶底工具栏）。
func (a *AppController) renderNotchView(c *ui.Context) {
	dark := systemIsDarkAppearance()
	if dark {
		c.SetTheme(darkTheme())
	} else {
		c.SetTheme(lightTheme())
	}
	c.Root().Background(ui.Transparent)
	a.lineFrameActionKey = ""

	// Cmd+Z 撤回挂线删除（整理输入框编辑态不抢键盘）。
	if c.Shortcut(ui.Cmd, ui.KeyZ) && a.organizeEditor == organizeEditorNone {
		a.undoLineDelete()
	}

	// 计算滑入/滑出位移（对齐 Tendedero LineView：展开 spring 0.42/0.82，收起 easeIn 0.22）。
	panelH := a.linePanelH
	if panelH <= 0 {
		panelH = TileSizeM.PanelHeight()
	}
	reduce := notchReduceMotion()
	slideY := float32(0)
	if !reduce {
		target := float32(0)
		if a.lineRevealed {
			target = 1
		}
		var progress float32
		if a.lineRevealed {
			progress = c.Root().Spring("line-slide", target, ui.SpringOptions{
				Duration: 420 * time.Millisecond,
				Bounce:   0.18,
			})
		} else {
			progress = c.Root().AnimateWith("line-slide", target, 220*time.Millisecond, ui.EaseIn)
		}
		slideY = -(1 - progress) * (panelH + 12)
	} else if !a.lineRevealed {
		return
	}

	root := ui.Box(c.Key("line-root")).Fill().Background(ui.Transparent)
	if slideY != 0 {
		root.Translate(0, slideY)
	}

	// 拖放接收挂在根层，确保顶边拖入外部文件/文字/链接时立即承接；自身从挂线拖出截图时绝不自吞。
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
		if a.view != nil {
			kind = a.view.NotchState.Kind
		}
		switch kind {
		case NotchDropTarget:
			a.renderGlassDropTargetBar(c, dark, &frameHits)
		case NotchOrganizeToast:
			// 整理浮条显示在挂线卡片正下方，既能看到刚挂上的新卡摆动，也能顺手加标签/备注/撤回。
			lineBottom := a.renderTendederoLineCanvas(c, dark, &frameHits)
			a.renderGlassOrganizeToast(c, dark, lineBottom, &frameHits)
		default:
			if a.lineRevealed || slideY > -(panelH+10) {
				lineBottom := a.renderTendederoLineCanvas(c, dark, &frameHits)
				if a.view != nil && a.view.IngestBusy {
					a.renderGlassIngestBusyCapsule(c, dark, lineBottom, &frameHits)
				}
			}
		}
	})

	a.lineHitRectsMu.Lock()
	a.lineHitRects = frameHits
	a.lineHitRectsMu.Unlock()
}

// renderGlassDropTargetBar 顶边拖入接收态：轻量磨砂玻璃胶囊（取代旧黑色刘海拖放框）。
func (a *AppController) renderGlassDropTargetBar(c *ui.Context, dark bool, hits *[]LineRect) {
	screenW := a.lineScreenW
	if screenW <= 0 {
		screenW = 1440
	}
	w, h := NotchDropWidth, NotchDropHeight
	x := (screenW - w) / 2
	y := float32(14)
	*hits = append(*hits, LineRect{X: x, Y: y, W: w, H: h})

	fg, sub := glassTextColors(dark)
	box := ui.Box(c.Key("glass-drop-bar")).Absolute().Left(x).Top(y).Size(w, h).
		Radius(20).Padding(10).
		Material(glass.Glass{Native: true}).
		BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).
		Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.22))
	box.Children(func() {
		ui.Column(c).Fill().Center().Gap(6).Radius(14).
			Background(ColorNotchAccent.Alpha(0.10)).
			Border(1.5, ColorNotchAccent.Alpha(0.85)).BorderStyle(ui.BorderDashed).Children(func() {
			ui.Text(c, fmt.Sprintf("松开即可保存到「%s」", a.store.LibraryDisplayName())).FontSize(13.5).Bold().TextColor(fg)
			ui.Text(c, "支持截图、图片、文件、网址和文字").FontSize(11).TextColor(sub)
		})
	})
}

// renderGlassOrganizeToast 收容后整理浮条：轻量磨砂玻璃胶囊（A2 拍板，支持快打标签/备注/打开/撤回）。
func (a *AppController) renderGlassOrganizeToast(c *ui.Context, dark bool, topY float32, hits *[]LineRect) {
	item := a.view.ActiveOrganizeItem(a.store)
	itemID := a.view.NotchState.OrganizeItemID
	screenW := a.lineScreenW
	if screenW <= 0 {
		screenW = 1440
	}
	w := NotchOrganizeWidth
	h := NotchOrganizeHeight
	if a.organizeEditor != organizeEditorNone {
		h = 104
	}
	x := (screenW - w) / 2
	y := topY + 8
	*hits = append(*hits, LineRect{X: x, Y: y, W: w, H: h})

	fg, sub := glassTextColors(dark)
	bar := ui.Column(c.Key("glass-organize")).Absolute().Left(x).Top(y).Size(w, h).
		Padding(10, 14).Gap(8).Radius(18).
		Material(glass.Glass{Native: true}).
		BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).
		Shadow(0, 8, 20, 0, ui.RGBA(0, 0, 0, 0.20))

	bar.Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			if item != nil {
				drawNotchThumb(c, a.bitmaps, *item, 38, 38).Radius(8)
			}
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
					if item != nil && len(item.Tags) > 0 {
						hint = "#" + strings.Join(item.Tags, "  #")
					}
					ui.Text(c, hint).FontSize(10.5).TextColor(sub).SingleLine().Ellipsis("…")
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
			a.renderOrganizeChip(c, dark, "tag", "标签", a.organizeEditor == organizeEditorTag, func() {
				toggleEditor(organizeEditorTag, func() { a.organizeTagDraft = "" })
			})
			a.renderOrganizeChip(c, dark, "note", "备注", a.organizeEditor == organizeEditorNote, func() {
				toggleEditor(organizeEditorNote, func() {
					if item != nil {
						a.organizeNoteDraft = item.Note
					}
				})
			})
			a.renderOrganizeChip(c, dark, "open", "打开", false, func() {
				a.view.SelectedItemID = itemID
				a.openVueItem(itemID)
			})
			a.renderOrganizeChip(c, dark, "undo", "撤回", false, func() { a.undoJustCaptured(itemID) })
			doneBtn := ui.Box(c.Key("org-done")).Size(24, 24).Radius(12).Background(ColorNotchGreen).Center().Cursor(ui.CursorPointer)
			if doneBtn.Clicked() {
				a.organizeEditor = organizeEditorNone
				a.view.DismissOrganizeToast()
				a.syncNotchWindowBounds()
				a.invalidateNotch()
			}
			doneBtn.Children(func() { ui.Text(c, "✓").FontSize(11).Bold().TextColor(ui.Hex("#FFFFFF")) })
		})

		if a.organizeEditor == organizeEditorTag {
			commitTag := func() {
				a.store.AddTag(itemID, a.organizeTagDraft)
				a.organizeTagDraft = ""
				a.invalidateAll()
				a.notifyVueStateChanged("notch:tag")
			}
			a.renderOrganizeInputRow(c, dark, "org-tag", &a.organizeTagDraft, "输入标签名，回车添加…", "添加", commitTag)
		} else if a.organizeEditor == organizeEditorNote {
			commitNote := func() {
				a.store.UpdateNote(itemID, a.organizeNoteDraft)
				a.organizeEditor = organizeEditorNone
				a.syncNotchWindowBounds()
				a.invalidateAll()
				a.notifyVueStateChanged("notch:note")
			}
			a.renderOrganizeInputRow(c, dark, "org-note", &a.organizeNoteDraft, "补充一句备注…", "保存", commitNote)
		}
	})
}

// renderGlassIngestBusyCapsule 慢盘收容中在挂线下方显示轻量磨砂进度胶囊（含「取消」按钮，空闲时不显示）。
func (a *AppController) renderGlassIngestBusyCapsule(c *ui.Context, dark bool, topY float32, hits *[]LineRect) {
	screenW := a.lineScreenW
	if screenW <= 0 {
		screenW = 1440
	}
	w, h := float32(180), float32(32)
	x := (screenW - w) / 2
	y := topY + 8
	*hits = append(*hits, LineRect{X: x, Y: y, W: w, H: h})
	box := ui.Row(c.Key("glass-ingest-busy")).Absolute().Left(x).Top(y).Size(w, h).
		Padding(0, 12).Gap(8).AlignItems(ui.Center).Radius(16).
		Material(glass.Glass{Native: true}).
		BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).
		Shadow(0, 4, 14, 0, ui.RGBA(0, 0, 0, 0.18))
	box.Children(func() {
		a.renderIngestBusyInline(c, dark, "glass-line-ingest")
	})
}

func (a *AppController) renderIngestBusyInline(c *ui.Context, dark bool, keyPrefix string) {
	fg, sub := glassTextColors(dark)
	ui.Row(c.Key(keyPrefix + "-busy")).Grow(1).Shrink(1).MinWidth(0).AlignItems(ui.Center).Gap(6).Children(func() {
		ui.Text(c, "收纳中…").FontSize(10.5).TextColor(ColorNotchAccent).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
		if !a.view.IngestCancelRequested {
			pillBg := ui.RGBA(0, 0, 0, 0.08)
			if dark {
				pillBg = ui.RGBA(255, 255, 255, 0.14)
			}
			btn := ui.Box(c.Key(keyPrefix+"-cancel")).Padding(2, 7).Radius(6).Shrink(0).Background(pillBg).Cursor(ui.CursorPointer)
			if btn.Clicked() {
				a.cancelActiveIngests()
			}
			btn.Children(func() { ui.Text(c, "取消").FontSize(10).Bold().TextColor(fg).NoWrap() })
		} else {
			ui.Text(c, "正在取消…").FontSize(10).TextColor(sub).Shrink(0).NoWrap()
		}
	})
}

func (a *AppController) renderOrganizeInputRow(c *ui.Context, dark bool, key string, val *string, placeholder, btnLabel string, commit func()) {
	_ = dark
	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		if ui.TextInput(c.Key(key+"-in"), val).Placeholder(placeholder).FontSize(11.5).Grow(1).AutoFocus().Submitted() {
			commit()
		}
		btn := ui.Box(c.Key(key+"-ok")).Padding(5, 10).Radius(8).Background(ColorNotchAccent).Cursor(ui.CursorPointer)
		if btn.Clicked() {
			commit()
		}
		btn.Children(func() { ui.Text(c, btnLabel).FontSize(11).Bold().TextColor(ui.Hex("#FFFFFF")) })
	})
}

func (a *AppController) renderOrganizeChip(c *ui.Context, dark bool, key, title string, active bool, onClick func()) {
	bg := ui.RGBA(0, 0, 0, 0.08)
	fg := ui.Hex("#1D1D1F")
	if dark {
		bg = ui.RGBA(255, 255, 255, 0.14)
		fg = ui.Hex("#F5F5F7")
	}
	if active {
		bg = ColorNotchAccent
		fg = ui.Hex("#FFFFFF")
	}
	chip := ui.Box(c.Key("ochip-"+key)).Height(24).Padding(0, 9).Radius(12).Background(bg).Center().Cursor(ui.CursorPointer)
	if chip.Clicked() {
		onClick()
	}
	chip.Children(func() { ui.Text(c, title).FontSize(10.5).Bold().TextColor(fg).NoWrap() })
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

// ---- 窗口几何兼容函数（供热键定位与既有测试复用） ----

func notchWindowBoundsForDisplay(kind NotchStateKind, display mygo.Display, hasPhysicalNotch bool) mygo.Rectangle {
	_ = hasPhysicalNotch
	return notchWindowBoundsForState(kind, display, false, true, false)
}

func notchWindowBoundsForState(kind NotchStateKind, display mygo.Display, _, _, organizeEditorOpen bool) mygo.Rectangle {
	screenW := display.Bounds.Width
	if screenW <= 0 {
		screenW = 1440
	}
	visY := display.WorkArea.Y
	if visY <= display.Bounds.Y {
		visY = display.Bounds.Y + 25
	}
	h := int(TileSizeM.PanelHeight())
	if kind == NotchOrganizeToast {
		h += int(NotchOrganizeHeight) + 28
		if organizeEditorOpen {
			h += 44
		}
	}
	return mygo.Rectangle{X: display.Bounds.X, Y: visY, Width: screenW, Height: h}
}

func (a *AppController) notchWindowBoundsWithPrefs(kind NotchStateKind) mygo.Rectangle {
	metrics := a.lineLastMetrics
	if metrics.VisibleFrame.W <= 0 {
		if _, _, _, _, m, ok := queryPointerAndDisplay(); ok {
			metrics = m
		} else {
			metrics = a.fallbackScreenMetrics()
		}
	}
	screenW := metrics.VisibleFrame.W
	if screenW <= 0 {
		screenW = 1440
	}
	a.lineScreenW = screenW
	w, h, _ := a.lineExpandedWindowSize(screenW)
	a.linePanelOriginX = metrics.VisibleFrame.X
	a.linePanelOriginY = metrics.VisibleFrame.Y
	a.linePanelW = float32(w)
	a.linePanelH = float32(h)
	return mygo.Rectangle{
		X:      int(math.Round(float64(metrics.VisibleFrame.X))),
		Y:      int(math.Round(float64(metrics.VisibleFrame.Y))),
		Width:  w,
		Height: h,
	}
}
