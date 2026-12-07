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

// notchDropOpts 允许用户把文件、图片、网址或纯文本直接拖进屏幕顶部刘海。
var notchDropOpts = transfer.DropOptions{
	Formats:    []transfer.Format{transfer.FileList, transfer.URIList, transfer.Text},
	Operations: transfer.Copy | transfer.Move,
}

// buildNotchPath 用 Metal 矢量路径精确绘出带顶部外翻凹弧耳翼与底部大圆角的刘海轮廓。
func buildNotchPath(r ui.Rect, ear, bottom float32) *ui.Path {
	if ear > r.W/8 {
		ear = r.W / 8
	}
	if ear > r.H/4 {
		ear = r.H / 4
	}
	maxBottom := (r.W - ear*2) / 2
	if bottom > maxBottom {
		bottom = maxBottom
	}
	if bottom > r.H-ear {
		bottom = r.H - ear
	}

	x0, y0 := r.X, r.Y
	x1, y1 := r.X+r.W, r.Y+r.H

	p := &ui.Path{}
	p.MoveTo(x0, y0)
	p.LineTo(x1, y0)
	// 右上外翻凹弧耳翼
	p.QuadTo(x1-ear, y0, x1-ear, y0+ear)
	// 右侧竖边
	p.LineTo(x1-ear, y1-bottom)
	// 右下大圆角
	p.QuadTo(x1-ear, y1, x1-ear-bottom, y1)
	// 底边
	p.LineTo(x0+ear+bottom, y1)
	// 左下大圆角
	p.QuadTo(x0+ear, y1, x0+ear, y1-bottom)
	// 左侧竖边
	p.LineTo(x0+ear, y0+ear)
	// 左上外翻凹弧耳翼回到起点
	p.QuadTo(x0+ear, y0, x0, y0)
	p.Close()
	return p
}

// renderNotchView 渲染屏幕顶部刘海悬浮面板的 4 种状态（收起药丸 / 展开盘 / 拖入目标 / 整理小条）。
func (a *AppController) renderNotchView(c *ui.Context) {
	c.SetTheme(darkTheme())
	c.Root().Background(ui.Transparent)

	// 顶层拖放监听：拖拽文件靠近收起药丸或展开面板时即刻切入虚线收集框
	root := ui.Column(c).Fill().AlignItems(ui.Center).Background(ui.Transparent)

	if _, over := ui.DataDragOver(root, notchDropOpts); over {
		if a.view.NotchState.Kind != NotchDropTarget {
			a.view.EnterNotchDropTarget(a.store)
			a.syncNotchWindowBounds()
		}
	}
	if drop, ok := ui.DropData(root, notchDropOpts); ok {
		a.handleDropTransfer(drop, true)
	}

	// 悬停 200ms 展开 + 移出延迟收起
	hovered := root.Hovered()
	a.handleNotchHoverState(c, hovered)

	root.Children(func() {
		switch a.view.NotchState.Kind {
		case NotchCollapsed:
			a.renderNotchCollapsedPill(c)
		case NotchExpanded:
			a.renderNotchExpandedPanel(c)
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
		if a.view.NotchState.Kind == NotchCollapsed {
			if !a.prefs.Notch.HoverExpand {
				a.notchHoverAt = time.Time{}
				return
			}
			hoverDelay := time.Duration(a.prefs.Notch.HoverDelayMs) * time.Millisecond
			if hoverDelay < 0 {
				hoverDelay = 0
			}
			if a.notchHoverAt.IsZero() {
				a.notchHoverAt = now
			}
			elapsed := now.Sub(a.notchHoverAt)
			if elapsed >= hoverDelay {
				a.notchHoverAt = time.Time{}
				a.view.ExpandNotch(a.store)
				a.syncNotchWindowBounds()
			} else {
				c.After(hoverDelay - elapsed)
			}
		}
		return
	}

	// 鼠标移出面板
	a.notchHoverAt = time.Time{}
	if a.view.NotchState.Kind == NotchCollapsed || a.view.IsNotchPinned {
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

// collapsedNotchWidth 根据主屏是否存在物理刘海返回收起态宿主窗口宽度：
// 有物理刘海保持 160 pt，无刘海屏缩至 84 pt（PillWidth+24）避免压住顶部状态栏图标。
func collapsedNotchWidth(hasPhysicalNotch bool) int {
	if hasPhysicalNotch {
		return NotchCollapsedW
	}
	return NotchCollapsedNoNotchW
}

// 1. 收起态：贴顶居中 60×5 pt 暖炭灰药丸，支持点击或悬停展开。
func (a *AppController) renderNotchCollapsedPill(c *ui.Context) {
	zone := ui.Column(c.Key("notch-pill-zone")).Fill().
		AlignItems(ui.Center).Padding(1, 0, 0, 0).Cursor(ui.CursorPointer)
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

// 2. 展开态：680×252 pt 暖炭黑主体 + 左右各 6 pt 外翻耳翼（总宽 692 pt）+ 26 pt 底圆角。
func (a *AppController) renderNotchExpandedPanel(c *ui.Context) {
	a.ensurePrefs()
	if !a.prefs.Notch.ShowQuickText && a.view.IsNotchQuickTextOpen {
		a.view.IsNotchQuickTextOpen = false
	}
	totalW := NotchExpandedWidth + NotchEarRadius*2
	panelH := NotchExpandedHeight
	if !a.notchShowShelf() {
		panelH = NotchExpandedHeight - NotchRecentShelfHeight
	}
	panel := ui.Column(c.Key("notch-expanded")).
		Size(totalW, panelH).
		Padding(10, 18+NotchEarRadius, 14, 18+NotchEarRadius).
		Gap(10).
		Draw(func(p *ui.Painter, r ui.Rect) {
			// 柔和底部投影
			shadowRect := ui.Rect{X: r.X + NotchEarRadius, Y: r.Y + 4, W: r.W - NotchEarRadius*2, H: r.H - 4}
			p.Shadow(shadowRect, NotchBottomRadius, 0, 8, 16, 0, ui.RGBA(28, 22, 15, 0.36))
			path := buildNotchPath(r, NotchEarRadius, NotchBottomRadius)
			p.FillPath(path, ColorNotchBlack)
		})

	panel.Children(func() {
		// 第 1 行：顶栏（左库名，中可省略提示文案，右钉住 / 打开主窗 / 切库）
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			dotColor := ColorNotchAccent
			if a.store.IsLibraryDisconnected {
				dotColor = ColorNotchAmber
			}
			ui.Box(c).Size(7, 7).Radius(3.5).Shrink(0).Background(dotColor)
			ui.Text(c, "assetry").FontSize(12).Bold().TextColor(ColorNotchWhite).Shrink(0).NoWrap()
			ui.Text(c, "·").FontSize(12).TextColor(ColorNotchMuted).Shrink(0).NoWrap()
			ui.Text(c, a.store.LibraryDisplayName()).FontSize(11.5).TextColor(ColorNotchWhite.Alpha(0.82)).
				Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")

			if a.store.IsLibraryDisconnected {
				ui.Box(c).Padding(2, 6).Radius(8).Shrink(0).Background(ColorNotchWarn.Alpha(0.36)).Children(func() {
					ui.Text(c, "路径失联").FontSize(10).Bold().TextColor(ColorNotchAmber).NoWrap()
				})
			}

			if a.view.IngestBusy {
				ui.Row(c.Key("notch-ingest-busy")).Grow(1).Shrink(1).MinWidth(0).AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, "收纳中...").FontSize(10.5).TextColor(ColorNotchAccent).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
					if !a.view.IngestCancelRequested {
						cancelBtn := ui.Box(c.Key("notch-ingest-cancel")).Padding(2, 7).Radius(6).Shrink(0).
							Background(ColorNotchWhite.Alpha(0.14)).Cursor(ui.CursorPointer)
						if cancelBtn.Clicked() {
							a.cancelActiveIngests()
						}
						cancelBtn.Children(func() {
							ui.Text(c, "取消").FontSize(10).Bold().TextColor(ColorNotchWhite).NoWrap()
						})
					} else {
						ui.Text(c, "正在取消...").FontSize(10).TextColor(ColorNotchMuted).Shrink(0).NoWrap()
					}
				})
			} else if a.view.NotchStatusHint != "" {
				ui.Text(c, a.view.NotchStatusHint).FontSize(10.5).TextColor(ColorNotchAccent).
					Grow(1).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…").
					Tooltip(a.view.NotchStatusHint)
			} else {
				ui.Box(c).Grow(1).MinWidth(0)
			}

			a.renderNotchTopButton(c, "pin", "钉", a.view.IsNotchPinned, "钉住 / 取消钉住刘海面板", func() {
				a.view.ToggleNotchPin()
			})
			a.renderNotchTopButton(c, "main", "主窗", false, "打开 assetry 主窗口", func() {
				a.openPrimarySurface()
			})
			a.renderNotchTopButton(c, "lib", "设置", false, "打开 assetry 偏好设置", func() {
				a.openVueSettings()
			})
		})

		// 第 2 行：已拍板 1A 精简键（按快捷栏偏好控制快记文字入口显隐）
		if a.view.IsNotchQuickTextOpen && a.prefs.Notch.ShowQuickText {
			a.renderNotchQuickTextComposer(c)
		} else {
			ui.Row(c).FillWidth().Height(68).Gap(8).Children(func() {
				a.renderNotchActionCard(c, "paste", "粘贴", "⌘V", "剪贴板里的图或文字", func() {
					a.pasteClipboardIntoLibrary(true)
				})
				if a.prefs.Notch.ShowQuickText {
					a.renderNotchActionCard(c, "note", "记笔记", "笔记", "随手记想法或网址", func() {
						a.notchQuickDraft = ""
						a.view.IsNotchSearchExpanded = false
						a.view.IsNotchQuickTextOpen = true
						if a.notchWin != nil {
							a.notchWin.Focus()
						}
					})
				}
				a.renderNotchActionCard(c, "import", "导入文件", "导入", "或直接拖到这里", func() {
					a.importFilesAsync(true)
				})
			})
		}

		// 第 3 行：筛选胶囊与原地青绿搜索框（保持面板总高 252 pt 不变）
		ui.Row(c).FillWidth().Height(24).AlignItems(ui.Center).Gap(8).Children(func() {
			a.renderNotchFilterPill(c, "recent", "最近收集", !a.view.NotchFilterUntagged, func() {
				a.view.NotchFilterUntagged = false
			})
			a.renderNotchFilterPill(c, "untagged", fmt.Sprintf("未打标 (%d)", a.view.UntaggedCount(a.store)), a.view.NotchFilterUntagged, func() {
				a.view.NotchFilterUntagged = true
			})

			if a.view.IsNotchSearchExpanded {
				ui.Row(c.Key("notch-search-box")).Width(248).Height(24).Padding(0, 8).Gap(6).AlignItems(ui.Center).
					Radius(7).Background(ColorNotchInputBg).Border(1.2, ColorNotchFocus).Children(func() {
					ui.Text(c, "搜").FontSize(10.5).Bold().TextColor(ColorNotchAccent)
					inp := ui.TextInput(c.Key("notch-search-input"), &a.view.NotchSearchQuery).
						Placeholder("搜索标题、标签或图中文字…").FontSize(11).Grow(1).AutoFocus()
					_ = inp
					closeBtn := ui.Box(c.Key("notch-search-close")).Padding(2, 4).Cursor(ui.CursorPointer)
					if closeBtn.Clicked() {
						a.view.NotchSearchQuery = ""
						a.view.IsNotchSearchExpanded = false
					}
					closeBtn.Children(func() {
						ui.Text(c, "收起").FontSize(10).TextColor(ColorNotchMuted)
					})
				})
			} else {
				sBtn := ui.Row(c.Key("notch-search-open")).Height(22).Padding(0, 10).Gap(4).AlignItems(ui.Center).
					Radius(11).Background(ColorNotchWhite.Alpha(0.10)).Cursor(ui.CursorPointer)
				if sBtn.Clicked() {
					a.view.IsNotchQuickTextOpen = false
					a.view.IsNotchSearchExpanded = true
					if a.notchWin != nil {
						a.notchWin.Focus()
					}
				}
				sBtn.Children(func() {
					ui.Text(c, "搜索").FontSize(11).TextColor(ColorNotchWhite.Alpha(0.8))
				})
			}

			ui.Box(c).Grow(1)

			allBtn := ui.Row(c.Key("notch-open-all")).Gap(3).AlignItems(ui.Center).Cursor(ui.CursorPointer)
			if allBtn.Clicked() {
				a.openPrimarySurface()
			}
			allBtn.Children(func() {
				ui.Text(c, fmt.Sprintf("全部 %d ›", a.view.TotalCount(a.store))).FontSize(11).TextColor(ColorNotchWhite.Alpha(0.7))
			})
		})

		// 第 4 行：最近卡片横向货架（库失联时始终保留以露出「重新定位」救命入口）
		if a.notchShowShelf() {
			a.renderNotchRecentShelf(c)
		}
	})
}

func (a *AppController) renderNotchTopButton(c *ui.Context, key, label string, active bool, tip string, onClick func()) {
	bg := ColorNotchWhite.Alpha(0.10)
	fg := ColorNotchWhite.Alpha(0.82)
	if active {
		bg = ColorNotchAccent.Alpha(0.22)
		fg = ColorNotchAccent
	}
	btn := ui.Box(c.Key("ntop-"+key)).Padding(3, 8).Radius(6).Shrink(0).Background(bg).Cursor(ui.CursorPointer).Tooltip(tip)
	if btn.Clicked() {
		onClick()
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(10.5).Bold().TextColor(fg).NoWrap()
	})
}

func (a *AppController) renderNotchActionCard(c *ui.Context, key, title, badge, subtitle string, onClick func()) {
	card := ui.Column(c.Key("nact-"+key)).Grow(1).FillHeight().Padding(9, 12).Gap(4).
		Radius(12).Background(ColorNotchCard).Border(1, ColorNotchWhite.Alpha(0.08)).Cursor(ui.CursorPointer)
	if card.Hovered() {
		card.Background(ColorNotchCardHov).Border(1, ColorNotchFocus.Alpha(0.55))
	}
	if card.Clicked() {
		onClick()
	}
	card.Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(7, 7).Radius(3.5).Background(ColorNotchAccent)
			ui.Box(c).Grow(1)
			ui.Box(c).Padding(2, 6).Radius(8).Background(ColorNotchWhite.Alpha(0.09)).Children(func() {
				ui.Text(c, badge).FontSize(9.5).TextColor(ColorNotchMuted)
			})
		})
		ui.Text(c, title).FontSize(12).Bold().TextColor(ColorNotchWhite).NoWrap()
		ui.Text(c, subtitle).FontSize(10).TextColor(ColorNotchMuted).NoWrap()
	})
}

func (a *AppController) renderNotchQuickTextComposer(c *ui.Context) {
	ui.Row(c).FillWidth().Height(68).Gap(8).Children(func() {
		ui.Column(c).Grow(1).FillHeight().Padding(8, 12).Gap(4).Radius(11).
			Background(ColorNotchCard).Border(1.2, ColorNotchTeal.Alpha(0.8)).Children(func() {
			ui.Text(c, "记一条笔记或网址").FontSize(10.5).Bold().TextColor(ColorNotchTeal)
			inp := ui.TextInput(c.Key("notch-quick-input"), &a.notchQuickDraft).
				Placeholder("输入文字或网址，回车保存…").FontSize(12).FillWidth().AutoFocus()
			if inp.Submitted() {
				a.submitNotchQuickText()
			}
		})

		ui.Column(c).Width(64).FillHeight().Gap(6).Children(func() {
			okBtn := ui.Box(c.Key("nq-ok")).FillWidth().Grow(1).Radius(8).Background(ColorNotchTeal).Center().Cursor(ui.CursorPointer)
			if okBtn.Clicked() {
				a.submitNotchQuickText()
			}
			okBtn.Children(func() {
				ui.Text(c, "保存").FontSize(11.5).Bold().TextColor(ColorNotchBlack)
			})

			cancelBtn := ui.Box(c.Key("nq-cancel")).FillWidth().Height(24).Radius(7).Background(ColorNotchWhite.Alpha(0.10)).Center().Cursor(ui.CursorPointer)
			if cancelBtn.Clicked() {
				a.notchQuickDraft = ""
				a.view.IsNotchQuickTextOpen = false
			}
			cancelBtn.Children(func() {
				ui.Text(c, "取消").FontSize(11).TextColor(ColorNotchWhite.Alpha(0.75))
			})
		})
	})
}

func (a *AppController) submitNotchQuickText() {
	if item := a.store.IngestTextOrURL(a.notchQuickDraft, true); item != nil {
		a.afterIngest(item, true)
		a.notchQuickDraft = ""
		a.organizeEditor = organizeEditorNone
		a.syncNotchWindowBounds()
		a.invalidateAll()
		a.notifyVueStateChanged("notch:quicktext")
	}
}

// undoJustCaptured 执行顶部整理小条的「撤回」动作并同步视图状态与窗口尺寸。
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

func (a *AppController) renderNotchFilterPill(c *ui.Context, key, title string, selected bool, onClick func()) {
	bg := ColorNotchWhite.Alpha(0.09)
	fg := ColorNotchWhite.Alpha(0.76)
	if selected {
		bg = ColorNotchWhite
		fg = ColorNotchBlack
	}
	pill := ui.Box(c.Key("npill-"+key)).Height(22).Padding(0, 10).Radius(11).Background(bg).Center().Cursor(ui.CursorPointer)
	if pill.Clicked() {
		onClick()
	}
	pill.Children(func() {
		ui.Text(c, title).FontSize(11).Bold().TextColor(fg)
	})
}

func (a *AppController) renderNotchRecentShelf(c *ui.Context) {
	if a.store.IsLibraryDisconnected {
		ui.Row(c).FillWidth().Height(92).Padding(0, 14).Gap(10).AlignItems(ui.Center).
			Radius(12).Background(ColorNotchCard).Children(func() {
			ui.Column(c).Grow(1).Gap(3).Children(func() {
				ui.Text(c, "资产库目录已失联："+a.store.DisconnectedPathText).FontSize(11.5).Bold().TextColor(ColorNotchWhite)
				ui.Text(c, "请接回硬盘后重新定位，或切到其他本地库；绝不会静默覆盖原数据").FontSize(10.5).TextColor(ColorNotchWhite.Alpha(0.62))
			})
			reBtn := ui.Box(c.Key("notch-reloc")).Padding(6, 12).Radius(8).Background(ColorNotchWarn).Cursor(ui.CursorPointer)
			if reBtn.Clicked() {
				a.openVueSettings()
			}
			reBtn.Children(func() {
				ui.Text(c, "重新定位").FontSize(11).Bold().TextColor(ColorNotchWhite)
			})
		})
		return
	}

	groups := a.view.NotchFilteredGroups(a.store)
	if len(groups) == 0 {
		msg := "这里还没有素材，拖张截图进来或点上方「粘贴剪贴板」试试"
		if a.view.NotchSearchQuery != "" {
			msg = fmt.Sprintf("没有找到匹配「%s」的素材", a.view.NotchSearchQuery)
		}
		ui.Row(c).FillWidth().Height(92).Padding(0, 14).AlignItems(ui.Center).
			Radius(12).Background(ColorNotchCard).Children(func() {
			ui.Text(c, msg).FontSize(11.5).TextColor(ColorNotchWhite.Alpha(0.62)).Grow(1)
			if a.view.NotchSearchQuery != "" {
				clr := ui.Box(c.Key("notch-clr-q")).Padding(4, 8).Cursor(ui.CursorPointer)
				if clr.Clicked() {
					a.view.NotchSearchQuery = ""
				}
				clr.Children(func() {
					ui.Text(c, "清空搜索").FontSize(11).Bold().TextColor(ColorNotchTeal)
				})
			}
		})
		return
	}

	limit := min(12, len(groups))
	ui.ScrollHorizontal(c.Key("notch-shelf")).FillWidth().Height(92).Scrollbars(false).Children(func() {
		ui.Row(c).Gap(8).Children(func() {
			for _, group := range groups[:limit] {
				group := group
				item := group.Cover
				isSel := groupContainsItem(group, a.view.SelectedItemID)
				borderColor := ColorNotchWhite.Alpha(0.10)
				if isSel {
					borderColor = ColorNotchTeal
				}
				card := ui.Column(c.Key("ncard-"+item.ID)).Width(120).Height(90).Padding(4).Gap(4).
					Radius(10).Clip().Background(ColorNotchCard).Border(1, borderColor).Cursor(ui.CursorPointer).
					Tooltip("点击在主窗口查看，或直接拖出到其他应用复用").
					DragDataFrom(func() transfer.Data {
						return makeTransferDataForGroup(group)
					}, transfer.DragOptions{Operations: transfer.Copy})
				if card.Clicked() {
					a.view.SelectedItemID = item.ID
					a.openVueItem(item.ID)
				}
				card.Children(func() {
					ui.Box(c).Size(112, 62).Radius(7).Clip().Children(func() {
						drawNotchThumb(c, a.bitmaps, item, 112, 62)
						if len(group.Members) > 1 {
							ui.Box(c).Absolute().Top(4).Right(4).Padding(1, 5).Radius(7).
								Background(ColorNotchBlack.Alpha(0.76)).Children(func() {
								ui.Text(c, fmt.Sprintf("1/%d", len(group.Members))).FontSize(8.5).Bold().TextColor(ColorNotchWhite).NoWrap()
							})
						}
					})
					ui.Box(c).Width(112).Clip().Children(func() {
						ui.Text(c, model.DisplayTitleForGroup(group)).FontSize(10.5).TextColor(ColorNotchWhite.Alpha(0.88)).NoWrap()
					})
				})
			}
		})
	})
}

// 3. 拖入虚线目标态
func (a *AppController) renderNotchDropTargetPanel(c *ui.Context) {
	totalW := NotchDropWidth + NotchEarRadius*2
	panel := ui.Column(c.Key("notch-drop")).
		Size(totalW, NotchDropHeight).
		Padding(14, 18+NotchEarRadius, 16, 18+NotchEarRadius).
		Draw(func(p *ui.Painter, r ui.Rect) {
			shadowRect := ui.Rect{X: r.X + NotchEarRadius, Y: r.Y + 4, W: r.W - NotchEarRadius*2, H: r.H - 4}
			p.Shadow(shadowRect, 24, 0, 8, 16, 0, ui.RGBA(0, 0, 0, 0.42))
			p.FillPath(buildNotchPath(r, NotchEarRadius, 24), ColorNotchBlack)
		})

	panel.Children(func() {
		ui.Column(c).Fill().Center().Gap(8).Radius(18).
			Background(ColorNotchTeal.Alpha(0.10)).
			Border(1.8, ColorNotchTeal).BorderStyle(ui.BorderDashed).
			Children(func() {
				ui.Text(c, fmt.Sprintf("松开即可保存到「%s」", a.store.LibraryDisplayName())).
					FontSize(14).Bold().TextColor(ColorNotchWhite)
				ui.Text(c, "支持图片、文件、网址和文字").
					FontSize(11).TextColor(ColorNotchWhite.Alpha(0.68))
			})
	})
}

// 4. 紧致灵动岛整理小条（打标 / 备注 / 打开主窗 / 撤回 / 完成）
func (a *AppController) renderNotchOrganizeToast(c *ui.Context) {
	item := a.view.ActiveOrganizeItem(a.store)
	itemID := a.view.NotchState.OrganizeItemID
	panelH := NotchOrganizeHeight
	if a.organizeEditor != organizeEditorNone {
		panelH = 114
	}
	totalW := NotchOrganizeWidth + NotchEarRadius*2

	panel := ui.Column(c.Key("notch-organize")).
		Size(totalW, panelH).
		Padding(12, 16+NotchEarRadius, 12, 16+NotchEarRadius).
		Gap(8).
		Draw(func(p *ui.Painter, r ui.Rect) {
			shadowRect := ui.Rect{X: r.X + NotchEarRadius, Y: r.Y + 4, W: r.W - NotchEarRadius*2, H: r.H - 4}
			p.Shadow(shadowRect, 20, 0, 7, 14, 0, ui.RGBA(0, 0, 0, 0.38))
			p.FillPath(buildNotchPath(r, NotchEarRadius, 20), ColorNotchBlack)
		})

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
					ui.Row(c.Key("notch-org-ingest-busy")).AlignItems(ui.Center).Gap(6).Children(func() {
						ui.Text(c, "收纳中...").FontSize(10.5).TextColor(ColorNotchAccent).NoWrap()
						if !a.view.IngestCancelRequested {
							cancelBtn := ui.Box(c.Key("notch-org-ingest-cancel")).Padding(1, 6).Radius(5).Shrink(0).
								Background(ColorNotchWhite.Alpha(0.14)).Cursor(ui.CursorPointer)
							if cancelBtn.Clicked() {
								a.cancelActiveIngests()
							}
							cancelBtn.Children(func() {
								ui.Text(c, "取消").FontSize(9.5).Bold().TextColor(ColorNotchWhite).NoWrap()
							})
						} else {
							ui.Text(c, "正在取消...").FontSize(9.5).TextColor(ColorNotchMuted).NoWrap()
						}
					})
				} else {
					sub := "可顺手加标签或备注"
					if item != nil && len(item.Tags) > 0 {
						sub = "#" + strings.Join(item.Tags, "  #")
					}
					ui.Text(c, sub).FontSize(10.5).TextColor(ColorNotchTeal).NoWrap()
				}
			})

			a.renderOrganizeChip(c, "tag", "标签", a.organizeEditor == organizeEditorTag, func() {
				if a.organizeEditor == organizeEditorTag {
					a.organizeEditor = organizeEditorNone
				} else {
					a.organizeEditor = organizeEditorTag
					a.organizeTagDraft = ""
					if a.notchWin != nil {
						a.notchWin.Focus()
					}
				}
				a.syncNotchWindowBounds()
			})
			a.renderOrganizeChip(c, "note", "备注", a.organizeEditor == organizeEditorNote, func() {
				if a.organizeEditor == organizeEditorNote {
					a.organizeEditor = organizeEditorNone
				} else {
					if item != nil {
						a.organizeNoteDraft = item.Note
					}
					a.organizeEditor = organizeEditorNote
					if a.notchWin != nil {
						a.notchWin.Focus()
					}
				}
				a.syncNotchWindowBounds()
			})
			a.renderOrganizeChip(c, "open", "打开", false, func() {
				a.view.SelectedItemID = itemID
				a.openVueItem(itemID)
			})
			a.renderOrganizeChip(c, "undo", "撤回", false, func() {
				a.undoJustCaptured(itemID)
			})

			doneBtn := ui.Box(c.Key("org-done")).Size(24, 24).Radius(12).Background(ColorNotchGreen).Center().Cursor(ui.CursorPointer)
			if doneBtn.Clicked() {
				a.organizeEditor = organizeEditorNone
				a.view.DismissOrganizeToast()
				a.syncNotchWindowBounds()
			}
			doneBtn.Children(func() {
				ui.Text(c, "✓").FontSize(11).Bold().TextColor(ColorNotchBlack)
			})
		})

		if a.organizeEditor == organizeEditorTag {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				inp := ui.TextInput(c.Key("org-tag-in"), &a.organizeTagDraft).
					Placeholder("输入标签名，回车添加…").FontSize(11.5).Grow(1).AutoFocus()
				if inp.Submitted() {
					a.store.AddTag(itemID, a.organizeTagDraft)
					a.organizeTagDraft = ""
					a.invalidateAll()
					a.notifyVueStateChanged("notch:tag")
				}
				addBtn := ui.Box(c.Key("org-tag-ok")).Padding(5, 10).Radius(7).Background(ColorNotchTeal).Cursor(ui.CursorPointer)
				if addBtn.Clicked() {
					a.store.AddTag(itemID, a.organizeTagDraft)
					a.organizeTagDraft = ""
					a.invalidateAll()
					a.notifyVueStateChanged("notch:tag")
				}
				addBtn.Children(func() {
					ui.Text(c, "添加").FontSize(11).Bold().TextColor(ColorNotchBlack)
				})
			})
		} else if a.organizeEditor == organizeEditorNote {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				inp := ui.TextInput(c.Key("org-note-in"), &a.organizeNoteDraft).
					Placeholder("补充一句备注…").FontSize(11.5).Grow(1).AutoFocus()
				if inp.Submitted() {
					a.store.UpdateNote(itemID, a.organizeNoteDraft)
					a.organizeEditor = organizeEditorNone
					a.syncNotchWindowBounds()
					a.invalidateAll()
					a.notifyVueStateChanged("notch:note")
				}
				saveBtn := ui.Box(c.Key("org-note-ok")).Padding(5, 10).Radius(7).Background(ColorNotchTeal).Cursor(ui.CursorPointer)
				if saveBtn.Clicked() {
					a.store.UpdateNote(itemID, a.organizeNoteDraft)
					a.organizeEditor = organizeEditorNone
					a.syncNotchWindowBounds()
					a.invalidateAll()
					a.notifyVueStateChanged("notch:note")
				}
				saveBtn.Children(func() {
					ui.Text(c, "保存").FontSize(11).Bold().TextColor(ColorNotchBlack)
				})
			})
		}
	})
}

func (a *AppController) renderOrganizeChip(c *ui.Context, key, title string, active bool, onClick func()) {
	bg := ColorNotchWhite.Alpha(0.12)
	fg := ColorNotchWhite.Alpha(0.88)
	if active {
		bg = ColorNotchTeal
		fg = ColorNotchBlack
	}
	chip := ui.Box(c.Key("ochip-"+key)).Height(24).Padding(0, 9).Radius(12).Background(bg).Center().Cursor(ui.CursorPointer)
	if chip.Clicked() {
		onClick()
	}
	chip.Children(func() {
		ui.Text(c, title).FontSize(10.5).Bold().TextColor(fg)
	})
}

// notchWindowBoundsForDisplay 根据刘海状态、主屏尺寸与物理刘海判定计算宿主窗口矩形（顶边严格贴齐 y=0）。
func notchWindowBoundsForDisplay(kind NotchStateKind, display mygo.Display, hasPhysicalNotch bool) mygo.Rectangle {
	return notchWindowBoundsForDisplayAndPrefs(kind, display, hasPhysicalNotch, true)
}

// notchShowShelf 判断展开态刘海是否需要显示底部货架区（库失联时始终显示以保留「重新定位」入口）。
func (a *AppController) notchShowShelf() bool {
	a.ensurePrefs()
	return a.prefs.Notch.ShowRecentShelf || (a.store != nil && a.store.IsLibraryDisconnected)
}

// notchWindowBoundsForDisplayAndPrefs 按当前刘海形态精确贴合内容高度（修复 P1 #11 整理小条 266pt 透明死区）。
func notchWindowBoundsForDisplayAndPrefs(kind NotchStateKind, display mygo.Display, hasPhysicalNotch bool, showRecentShelf bool) mygo.Rectangle {
	return notchWindowBoundsForState(kind, display, hasPhysicalNotch, showRecentShelf, false)
}

func notchWindowBoundsForState(kind NotchStateKind, display mygo.Display, hasPhysicalNotch bool, showRecentShelf bool, organizeEditorOpen bool) mygo.Rectangle {
	screenW := display.Bounds.Width
	if screenW <= 0 {
		screenW = 1440
	}
	w, h := collapsedNotchWidth(hasPhysicalNotch), NotchCollapsedH
	switch kind {
	case NotchExpanded:
		w, h = NotchCanvasWidth, NotchCanvasHeight
		if !showRecentShelf {
			h = NotchCanvasHeight - int(NotchRecentShelfHeight)
		}
	case NotchDropTarget:
		w = int(NotchDropWidth+NotchEarRadius*2) + 32
		h = int(NotchDropHeight) + 28
	case NotchOrganizeToast:
		w = int(NotchOrganizeWidth+NotchEarRadius*2) + 32
		h = int(NotchOrganizeHeight) + 24
		if organizeEditorOpen {
			h = 114 + 26
		}
	}
	x := display.Bounds.X + (screenW-w)/2
	y := display.Bounds.Y
	return mygo.Rectangle{X: x, Y: y, Width: w, Height: h}
}

// notchWindowBounds 根据当前刘海状态与主屏居中坐标计算宿主窗口矩形（顶边严格贴齐 y=0）。
func notchWindowBounds(kind NotchStateKind) mygo.Rectangle {
	display := mygo.Screen.PrimaryDisplay()
	return notchWindowBoundsForDisplay(kind, display, primaryDisplayHasPhysicalNotch())
}

// notchWindowBoundsWithPrefs 结合当前快捷栏偏好、整理编辑态与失联态计算刘海窗口矩形。
func (a *AppController) notchWindowBoundsWithPrefs(kind NotchStateKind) mygo.Rectangle {
	display := mygo.Screen.PrimaryDisplay()
	return notchWindowBoundsForState(kind, display, primaryDisplayHasPhysicalNotch(), a.notchShowShelf(), a.organizeEditor != organizeEditorNone)
}
