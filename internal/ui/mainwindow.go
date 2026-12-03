package appui

import (
	"fmt"
	"os"
	"strings"
	"time"

	"assetry/internal/core"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// renderMainWindowView 渲染 1100×720 pt 浅色极简三栏主窗口（左导航 + 中瀑布流 + 右悬浮检查器 + Quick Look 覆层）。
func (a *AppController) renderMainWindowView(c *ui.Context) {
	c.SetTheme(lightTheme())
	a.handleMainWindowShortcuts(c)

	root := ui.Box(c).Fill().Background(ColorWhite)

	// 整窗支持文件/文本拖入收容
	_, draggingOver := ui.DataDragOver(root, notchDropOpts)
	if drop, ok := ui.DropData(root, notchDropOpts); ok {
		a.handleDropTransfer(drop, false)
	}

	root.Children(func() {
		ui.Row(c).Fill().Children(func() {
			if !a.view.IsSidebarCollapsed {
				a.renderSidebar(c)
				ui.Box(c).Width(1).Shrink(0).FillHeight().Background(ColorSidebarDivider)
			}

			// 中栏工作区
			ui.Column(c).Grow(1).MinWidth(0).FillHeight().Background(ColorWhite).Children(func() {
				a.renderMainToolbar(c)
				ui.Box(c).FillWidth().Height(1).Background(ColorSidebarDivider)

				// 真实库离线只读横幅：独立判断 IsLibraryDisconnected，不与原型异常演示开关混在一起
				if a.store.IsLibraryDisconnected {
					a.renderLibraryOfflineBanner(c)
				}

				// 画布主体
				ui.Box(c).Grow(1).MinWidth(0).FillWidth().Background(ColorWhite).Children(func() {
					if a.store.IsLibraryDisconnected {
						a.renderDisconnectedFallback(c)
					} else {
						a.renderMasonryGrid(c)
					}

					if draggingOver {
						ui.Box(c).Fill().Padding(14).Children(func() {
							ui.Box(c).Fill().Center().Radius(14).
								Background(ColorTeal.Alpha(0.08)).
								Border(2, ColorTeal).BorderStyle(ui.BorderDashed).
								Children(func() {
									ui.Box(c).Padding(10, 18).Radius(20).Background(ColorWhite).Children(func() {
										ui.Text(c, "松开以收容到当前资产库").FontSize(14).Bold().TextColor(ColorTeal)
									})
								})
						})
					}

					if a.view.MainBannerToast != "" {
						a.renderBannerToast(c)
					}
				})
			})

			// 右侧悬浮轻检查器
			if a.view.IsInspectorVisible {
				a.renderInspector(c)
			}
		})

		// Quick Look 悬浮大图覆层
		if ql := a.view.QuickLookItem(a.store); ql != nil {
			ui.Overlay(c, func() {
				a.renderQuickLookOverlay(c, *ql)
			})
		}

		// 快捷记文字弹窗
		if a.isQuickNoteModalOpen {
			ui.Overlay(c, func() {
				a.renderQuickNoteModal(c)
			})
		}

		// 浏览器扩展配对确认卡：放在最上层，库未挂载/离线时也必须能看到
		if a.bridge.pairing != nil {
			ui.Overlay(c, func() {
				a.renderBridgePairingCard(c)
			})
		}
	})
}

func (a *AppController) handleMainWindowShortcuts(c *ui.Context) {
	if c.Shortcut(0, ui.KeyEscape) {
		if a.view.QuickLookItemID != "" {
			a.view.QuickLookItemID = ""
		} else if a.isQuickNoteModalOpen {
			a.isQuickNoteModalOpen = false
		}
	}

	// Space / I / Cmd+V 仅在焦点不在文本输入控件时触发，严禁干扰正常打字
	if !c.FocusTakesText() {
		if c.Shortcut(0, ui.KeySpace) {
			if a.view.QuickLookItemID != "" {
				a.view.QuickLookItemID = ""
			} else if a.view.SelectedItemID != "" {
				a.view.QuickLookItemID = a.view.SelectedItemID
			}
		}
		if c.Shortcut(0, ui.KeyI) {
			a.view.IsInspectorVisible = !a.view.IsInspectorVisible
		}
		if c.Shortcut(ui.Cmd, ui.KeyV) {
			a.pasteClipboardIntoLibrary(false)
		}
		if c.Shortcut(ui.Cmd, ui.KeyZ) {
			if a.store.HasUndoableDelete() && a.store.PendingInPlaceDelete == nil {
				a.undoDeleteAndRefresh()
			}
		}
	}
}

// MARK: - 左侧边栏（200 pt，#F5F3EE）

func (a *AppController) renderSidebar(c *ui.Context) {
	tb := c.TitleBar()
	topPad := max(float32(34), tb.Height+6)

	ui.Column(c).Width(SidebarWidth).Shrink(0).FillHeight().Background(ColorSidebarSurface).
		Padding(topPad, 10, 12, 10).Gap(12).Children(func() {
		// 顶部库切换器（36 pt 高）+ Finder 打开按钮
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			switcher := ui.Row(c.Key("lib-switch")).Grow(1).Height(36).Padding(0, 8).Gap(8).AlignItems(ui.Center).
				Radius(9).Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer).
				Tooltip("切换或重选本地资产库文件夹")
			if switcher.Clicked() {
				a.openOnboardingWindow()
			}
			switcher.Children(func() {
				ui.Box(c).Size(24, 24).Radius(7).Background(ColorNotchBlack).Center().Children(func() {
					ui.Text(c, "库").FontSize(11).Bold().TextColor(ColorNotchAccent)
				})
				ui.Column(c).Grow(1).Gap(1).Children(func() {
					ui.Text(c, a.store.LibraryDisplayName()).FontSize(12).Bold().TextColor(ColorInk).NoWrap()
					sub := "本地文件夹"
					if a.store.IsLibraryDisconnected {
						sub = "离线只读"
					} else if a.store.IsLibraryReadOnly {
						sub = "只读保护模式"
					}
					ui.Text(c, sub).FontSize(9.5).TextColor(ColorMuted).NoWrap()
				})
				ui.Text(c, "↕").FontSize(10).TextColor(ColorMuted)
			})

			finderBtn := ui.Box(c.Key("open-finder")).Size(30, 36).Radius(9).Background(ColorSurface).
				Border(1, ColorLine).Center().Cursor(ui.CursorPointer).
				Tooltip("在 Finder 中打开当前资产库目录")
			if finderBtn.Clicked() {
				a.revealCurrentLibraryInFinder()
			}
			finderBtn.Children(func() {
				ui.Text(c, "目").FontSize(11).TextColor(ColorInk)
			})
		})

		// 中段可滚动导航（全部 / 未打标 / 类型 / 标签）
		ui.Scroll(c.Key("sidebar-scroll")).Grow(1).FillWidth().Scrollbars(false).Children(func() {
			ui.Column(c).FillWidth().Gap(14).Children(func() {
				ui.Column(c).FillWidth().Gap(2).Children(func() {
					a.renderSidebarRow(c, "all", "⊞", "全部素材", a.view.TotalCount(a.store), core.SidebarFilter{Kind: core.FilterAll})
					a.renderSidebarRow(c, "untagged", "○", "未打标", a.view.UntaggedCount(a.store), core.SidebarFilter{Kind: core.FilterUntagged})
				})

				ui.Column(c).FillWidth().Gap(3).Children(func() {
					ui.Text(c, "类型").FontSize(10.5).Bold().TextColor(ColorTextMuted).Padding(0, 8)
					for _, kind := range core.AllAssetKinds() {
						icon := "▣"
						if kind == core.AssetKindText {
							icon = "¶"
						} else if kind == core.AssetKindLink {
							icon = "↗"
						}
						a.renderSidebarRow(c, "kind-"+string(kind), icon, kind.DisplayName(), a.view.CountForKind(a.store, kind), core.SidebarFilter{
							Kind:      core.FilterByKind,
							AssetKind: kind,
						})
					}
				})

				tags := a.view.AllTagsWithCounts(a.store)
				ui.Column(c).FillWidth().Gap(3).Children(func() {
					ui.Text(c, fmt.Sprintf("标签 (%d)", len(tags))).FontSize(10.5).Bold().TextColor(ColorTextMuted).Padding(0, 8)
					if len(tags) == 0 {
						ui.Text(c, "暂无标签").FontSize(11.5).TextColor(ColorTextMuted).Padding(4, 8)
					} else {
						for _, tc := range tags {
							a.renderSidebarRow(c, "tag-"+tc.Tag, "#", tc.Tag, tc.Count, core.SidebarFilter{
								Kind: core.FilterByTag,
								Tag:  tc.Tag,
							})
						}
					}
				})
			})
		})

		// 底部原型专设：刘海切换按钮 + 异常态演示开关
		ui.Box(c).FillWidth().Height(1).Background(ColorSidebarDivider)
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			notchBtn := ui.Row(c.Key("toggle-notch-btn")).FillWidth().Padding(6, 9).Gap(6).AlignItems(ui.Center).
				Radius(7).Background(ColorWhite).Border(1, ColorInputBorder).Cursor(ui.CursorPointer)
			if notchBtn.Clicked() {
				a.toggleNotchPreview()
			}
			notchBtn.Children(func() {
				ui.Box(c).Size(8, 8).Radius(2).Background(ColorTeal)
				lbl := "展开并钉住顶部刘海"
				if a.view.NotchState.Kind != NotchCollapsed {
					lbl = "收起顶部刘海"
				}
				ui.Text(c, lbl).FontSize(11.5).Bold().TextColor(ColorTextPrimary).NoWrap()
			})

			rescanBtn := ui.Row(c.Key("rescan-library-btn")).FillWidth().Padding(6, 9).Gap(6).AlignItems(ui.Center).
				Radius(7).Background(ColorWhite).Border(1, ColorInputBorder).Cursor(ui.CursorPointer).
				Tooltip("扫描当前资产库目录，同步新增、改名、更新或缺失文件")
			if rescanBtn.Clicked() {
				a.rescanLibrary()
			}
			rescanBtn.Children(func() {
				ui.Text(c, "↻").FontSize(11.5).Bold().TextColor(ColorTeal)
				ui.Text(c, "重新扫描").FontSize(11.5).Bold().TextColor(ColorTextPrimary).NoWrap()
			})

			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, "原型异常态演示").FontSize(10.5).Bold().TextColor(ColorMuted)
				dotC := ColorOnline
				bdrC := ColorLine
				if a.view.AnomalyMode != AnomalyNone {
					dotC = ColorNotchAmber
					bdrC = ColorNotchAmber
				}
				anomBtn := ui.Row(c.Key("anomaly-btn")).FillWidth().Padding(6, 9).Gap(6).AlignItems(ui.Center).
					Radius(7).Background(ColorWhite).Border(1, bdrC).Cursor(ui.CursorPointer)
				if anomBtn.Clicked() {
					a.isAnomalyMenuOpen = !a.isAnomalyMenuOpen
				}
				anomBtn.Children(func() {
					ui.Box(c).Size(6, 6).Radius(3).Background(dotC)
					ui.Text(c, a.view.AnomalyMode.DisplayName()).FontSize(11.5).Bold().TextColor(ColorTextPrimary).Grow(1)
					ui.Text(c, "▾").FontSize(10).TextColor(ColorTextMuted)
				})

				if a.isAnomalyMenuOpen {
					ui.Column(c.Key("anomaly-list")).FillWidth().Padding(4).Gap(2).Radius(8).
						Background(ColorWhite).Border(1, ColorInputBorder).Children(func() {
						for _, mode := range AllAnomalyModes() {
							mode := mode
							isCur := a.view.AnomalyMode == mode
							row := ui.Row(c.Key("am-"+string(mode))).FillWidth().Padding(4, 7).AlignItems(ui.Center).
								Radius(6).Cursor(ui.CursorPointer)
							if isCur {
								row.Background(ColorTeal.Alpha(0.12))
							} else if row.Hovered() {
								row.Background(ColorInputBg)
							}
							if row.Clicked() {
								a.isAnomalyMenuOpen = false
								a.view.ApplyAnomalyMode(a.store, mode)
								if a.store.ShowOnboardingWindow {
									a.openOnboardingWindow()
								}
								a.invalidateAll()
							}
							row.Children(func() {
								ui.Text(c, mode.DisplayName()).FontSize(11).TextColor(ColorTextPrimary).Grow(1)
								if isCur {
									ui.Text(c, "✓").FontSize(10.5).Bold().TextColor(ColorTeal)
								}
							})
						}
					})
				}
			})
		})
	})
}

func (a *AppController) renderSidebarRow(c *ui.Context, key, icon, title string, count int, filter core.SidebarFilter) {
	selected := a.view.SidebarFilter == filter
	bg := ui.Transparent
	textC := ColorTextSecondary
	iconC := ColorMuted
	cntC := ColorTextLight
	if selected {
		bg = ColorActiveRow
		textC = ColorInk
		iconC = ColorAccent
		cntC = ColorAccent
	}
	row := ui.Row(c.Key("srow-"+key)).FillWidth().Height(27).Padding(0, 8).Gap(7).AlignItems(ui.Center).
		Radius(7).Background(bg).Cursor(ui.CursorPointer)
	if !selected && row.Hovered() {
		row.Background(ColorSoft)
	}
	if row.Clicked() {
		a.view.SidebarFilter = filter
	}
	row.Children(func() {
		ui.Text(c, icon).FontSize(11).TextColor(iconC).Width(13)
		t := ui.Text(c, title).FontSize(12.5).TextColor(textC).Grow(1).NoWrap()
		if selected {
			t.Bold()
		}
		ui.Text(c, fmt.Sprintf("%d", count)).FontSize(10.5).TextColor(cntC)
	})
}

// MARK: - 顶部工具栏（52 pt）

func (a *AppController) renderMainToolbar(c *ui.Context) {
	winW, _ := c.Size()
	canvasW := winW
	if !a.view.IsSidebarCollapsed {
		canvasW -= SidebarWidth + 1
	}
	if a.view.IsInspectorVisible {
		canvasW -= InspectorWidth + 10
	}
	compact := canvasW < 420

	padX := float32(16)
	gap := float32(10)
	btnSize := float32(28)
	titleFont := float32(14)
	searchPadX := float32(10)
	searchGap := float32(6)
	searchFont := float32(12)
	if compact {
		padX = 8
		gap = 4
		btnSize = 24
		titleFont = 12.5
		searchPadX = 6
		searchGap = 4
		searchFont = 11
	}

	ui.Row(c).FillWidth().Height(ToolbarHeight).Padding(0, padX).Gap(gap).AlignItems(ui.Center).
		Background(ColorSurface).DragWindow().Children(func() {
		// 折叠侧栏
		a.renderToolbarIconBtn(c, "fold-side", "◧", false, btnSize, "折叠 / 展开左侧边栏", func() {
			a.view.IsSidebarCollapsed = !a.view.IsSidebarCollapsed
		})

		ui.Column(c).Gap(1).Shrink(0).Children(func() {
			ui.Text(c, a.currentViewTitle()).FontSize(titleFont).Bold().TextColor(ColorInk).NoWrap()
			if !compact {
				ui.Text(c, fmt.Sprintf("%d 项素材", len(a.view.FilteredItems(a.store)))).FontSize(10.5).TextColor(ColorMuted).NoWrap()
			}
		})

		if !compact {
			ui.Box(c).Grow(1).MinWidth(0)
		}

		// 实时中文搜索框（覆盖标题、备注、标签、URL 及 OCR 文字）
		searchBorder := ColorLine
		if a.view.SearchQuery != "" {
			searchBorder = ColorAccent
		}
		searchWrap := ui.Row(c.Key("main-search-wrap")).MinWidth(140).Height(30).Padding(0, searchPadX).Gap(searchGap).AlignItems(ui.Center).
			Radius(8).Background(ColorSurface).Border(1, searchBorder)
		if compact {
			searchWrap.Grow(1).Shrink(1)
		} else {
			searchWrap.Basis(286).MaxWidth(286).Shrink(1)
		}
		searchWrap.Children(func() {
			ui.Text(c, "⌕").FontSize(12.5).TextColor(ColorMuted).Shrink(0)
			ui.TextInput(c.Key("main-search-in"), &a.view.SearchQuery).
				Placeholder("搜索素材或图中文字…").FontSize(searchFont).Grow(1).MinWidth(0)
			if a.view.SearchQuery != "" {
				clr := ui.Box(c.Key("main-search-clr")).Padding(2, 4).Shrink(0).Cursor(ui.CursorPointer)
				if clr.Clicked() {
					a.view.SearchQuery = ""
				}
				clr.Children(func() {
					ui.Text(c, "✕").FontSize(10).TextColor(ColorTextLight)
				})
			}
		})

		a.renderToolbarIconBtn(c, "tb-paste", "贴", false, btnSize, "粘贴剪贴板入库 (⌘V)", func() {
			a.pasteClipboardIntoLibrary(false)
		})
		a.renderToolbarIconBtn(c, "tb-note", "记", false, btnSize, "新建文字 / 链接卡片", func() {
			a.quickNoteModalDraft = ""
			a.isQuickNoteModalOpen = true
		})
		a.renderToolbarIconBtn(c, "tb-import", "+", false, btnSize, "选择本地文件导入", func() {
			a.importFilesAsync(false)
		})
		a.renderToolbarIconBtn(c, "tb-insp", "◨", a.view.IsInspectorVisible, btnSize, "显示 / 隐藏右侧检查器 (I)", func() {
			a.view.IsInspectorVisible = !a.view.IsInspectorVisible
		})
	})
}

func (a *AppController) renderToolbarIconBtn(c *ui.Context, key, label string, active bool, size float32, tip string, onClick func()) {
	bg := ColorSoft
	fg := ColorInk
	if active {
		bg = ColorAccentSoft
		fg = ColorAccent
	}
	btn := ui.Box(c.Key(key)).Size(size, size).Shrink(0).Radius(7).Background(bg).Center().Cursor(ui.CursorPointer).Tooltip(tip)
	if btn.Clicked() {
		onClick()
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(12).Bold().TextColor(fg)
	})
}

func (a *AppController) currentViewTitle() string {
	switch a.view.SidebarFilter.Kind {
	case core.FilterAll:
		return "全部灵感"
	case core.FilterUntagged:
		return "未打标"
	case core.FilterByKind:
		return a.view.SidebarFilter.AssetKind.DisplayName()
	case core.FilterByTag:
		return "#" + a.view.SidebarFilter.Tag
	default:
		return "全部灵感"
	}
}

// MARK: - 中栏瀑布流与空态

func (a *AppController) renderMasonryGrid(c *ui.Context) {
	items := a.view.FilteredItems(a.store)
	if len(items) == 0 {
		a.renderEmptyCanvas(c)
		return
	}

	winW, _ := c.Size()
	canvasW := winW
	if !a.view.IsSidebarCollapsed {
		canvasW -= SidebarWidth + 1
	}
	if a.view.IsInspectorVisible {
		canvasW -= InspectorWidth + 10
	}
	availW := max(float32(280), canvasW-36)

	colCount := 3
	if availW < 460 {
		colCount = 2
	} else if availW >= 760 {
		colCount = 4
	}
	const colGap float32 = 14
	colW := (availW - float32(colCount-1)*colGap) / float32(colCount)

	// 贪心分配到当前累计高度最短的列
	columns := make([][]core.AssetItem, colCount)
	heights := make([]float32, colCount)
	for _, it := range items {
		best := 0
		for i := 1; i < colCount; i++ {
			if heights[i] < heights[best] {
				best = i
			}
		}
		columns[best] = append(columns[best], it)
		ar := float32(min(max(it.AspectRatio, 0.62), 1.85))
		ph := min(max(colW/ar, 118), 320)
		heights[best] += ph + 62
	}

	ui.Scroll(c.Key("masonry-scroll")).Fill().TrackScroll(&a.masonryScroll).Children(func() {
		ui.Row(c).FillWidth().Padding(16, 18).Gap(colGap).AlignItems(ui.Start).Children(func() {
			for colIdx := 0; colIdx < colCount; colIdx++ {
				ui.Column(c.Key(fmt.Sprintf("mcol-%d", colIdx))).Width(colW).Gap(14).Children(func() {
					for _, item := range columns[colIdx] {
						a.renderMasonryCard(c, item, colW)
					}
				})
			}
		})
	})
}

func (a *AppController) renderMasonryCard(c *ui.Context, item core.AssetItem, cardW float32) {
	isSel := a.view.SelectedItemID == item.ID
	ar := float32(min(max(item.AspectRatio, 0.62), 1.85))
	previewH := min(max(cardW/ar, 118), 320)

	bdrW := float32(1)
	bdrC := ColorCardBorder
	if isSel {
		bdrW = 2
		bdrC = ColorTeal
	}

	card := ui.Column(c.Key("card-"+item.ID)).Width(cardW).Radius(12).Clip().
		Background(ColorWhite).Border(bdrW, bdrC).Cursor(ui.CursorPointer).
		DragDataFrom(func() transfer.Data {
			return makeTransferDataForItem(item)
		}, transfer.DragOptions{Operations: transfer.Copy})

	hovered := card.Hovered()
	if card.Clicks() >= 2 {
		a.view.SelectedItemID = item.ID
		a.view.QuickLookItemID = item.ID
	} else if card.Clicked() {
		a.view.SelectedItemID = item.ID
	}

	card.Children(func() {
		// 预览区（常态 100% 干净零遮挡，仅悬停时轻浮现类型标与复制/预览按钮）
		ui.Box(c).Size(cardW, previewH).Clip().Children(func() {
			drawAssetArtwork(c, a.bitmaps, item, cardW, previewH, false)

			if hovered {
				// 左上角轻浮现类型胶囊
				ui.Box(c).Absolute().Top(8).Left(8).Padding(3, 7).Radius(10).Background(ui.RGBA(0, 0, 0, 0.65)).Children(func() {
					ui.Text(c, item.Kind.ShortLabel()).FontSize(9.5).Bold().TextColor(ColorWhite)
				})

				// 右下角快捷复制与预览
				ui.Row(c).Absolute().Bottom(8).Right(8).Gap(6).Children(func() {
					copied := a.copiedTag == "card-"+item.ID && time.Now().Before(a.copiedUntil)
					copyBg := ui.RGBA(0, 0, 0, 0.72)
					copyLbl := "复制"
					if copied {
						copyBg = ColorTeal
						copyLbl = "已复制"
					}
					cpBtn := ui.Box(c.Key("cp-"+item.ID)).Padding(4, 8).Radius(10).Background(copyBg).Cursor(ui.CursorPointer)
					if cpBtn.Clicked() {
						a.copyPrimaryContent(item, "card-"+item.ID)
					}
					cpBtn.Children(func() {
						ui.Text(c, copyLbl).FontSize(10).Bold().TextColor(ColorWhite)
					})

					qlBtn := ui.Box(c.Key("ql-"+item.ID)).Padding(4, 8).Radius(10).Background(ui.RGBA(0, 0, 0, 0.72)).Cursor(ui.CursorPointer)
					if qlBtn.Clicked() {
						a.view.SelectedItemID = item.ID
						a.view.QuickLookItemID = item.ID
					}
					qlBtn.Children(func() {
						ui.Text(c, "预览").FontSize(10).Bold().TextColor(ColorWhite)
					})
				})
			}
		})

		// 卡片底栏：标题 + 单行不折行标签 + 固定宽度 OCR 标
		ui.Column(c).FillWidth().Padding(9, 10).Gap(5).Background(ColorWhite).Children(func() {
			ui.Box(c).FillWidth().Clip().Children(func() {
				ui.Text(c, item.Title).FontSize(12.5).Bold().TextColor(ColorTextPrimary).NoWrap()
			})

			ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
				ui.Row(c).Grow(1).Gap(5).AlignItems(ui.Center).Clip().Children(func() {
					if len(item.Tags) == 0 {
						ui.Text(c, "未打标").FontSize(10).TextColor(ColorTextLight).NoWrap()
					} else {
						limit := min(2, len(item.Tags))
						for _, tag := range item.Tags[:limit] {
							ui.Box(c).Padding(2, 6).Radius(9).Background(ColorAccentSoft).Shrink(0).Children(func() {
								ui.Text(c, "#"+tag).FontSize(10).Bold().TextColor(ColorAccent).NoWrap()
							})
						}
						if len(item.Tags) > 2 {
							ui.Text(c, fmt.Sprintf("+%d", len(item.Tags)-2)).FontSize(10).TextColor(ColorMuted).NoWrap().Shrink(0)
						}
					}
				})

				if item.OCR.ExtractedText() != "" {
					ui.Box(c).Padding(2, 5).Radius(4).Background(ColorSoft).Shrink(0).Children(func() {
						ui.Text(c, "OCR").FontSize(9).Bold().TextColor(ColorMuted).NoWrap()
					})
				}
			})
		})
	})
}

func (a *AppController) renderEmptyCanvas(c *ui.Context) {
	isFilteredEmpty := a.view.TotalCount(a.store) > 0 && (a.view.SearchQuery != "" || a.view.SidebarFilter.Kind != core.FilterAll)
	ui.Column(c).Fill().Center().Gap(12).Padding(32).Children(func() {
		if isFilteredEmpty {
			title := "当前分类下还没有素材"
			if a.view.SearchQuery != "" {
				title = fmt.Sprintf("没有找到匹配「%s」的内容", a.view.SearchQuery)
			}
			ui.Text(c, title).FontSize(15).Bold().TextColor(ColorTextPrimary)
			ui.Text(c, "搜索支持同时匹配标题、备注、标签、来源网址与图片 OCR 文字。").FontSize(12.5).TextColor(ColorTextMuted)
			btn := ui.Box(c.Key("clear-filter")).Padding(7, 14).Radius(8).Background(ColorInputBg).Border(1, ColorInputBorder).Cursor(ui.CursorPointer)
			if btn.Clicked() {
				a.view.SearchQuery = ""
				a.view.SidebarFilter = core.SidebarFilter{Kind: core.FilterAll}
			}
			btn.Children(func() {
				ui.Text(c, "清空搜索与筛选").FontSize(12).Bold().TextColor(ColorTextPrimary)
			})
		} else {
			ui.Text(c, "资产库还是空的").FontSize(15.5).Bold().TextColor(ColorTextPrimary)
			ui.Text(c, "把任意截图、图片或文本拖进这里（或屏幕顶部刘海药丸），也可以按 ⌘V 直接粘贴剪贴板。").
				FontSize(12.5).Wrap().MaxWidth(380).TextAlign(ui.Center).TextColor(ColorTextMuted)
			ui.Row(c).Gap(10).Children(func() {
				imp := ui.Box(c.Key("empty-import")).Padding(8, 14).Radius(8).Background(ColorTeal).Cursor(ui.CursorPointer)
				if imp.Clicked() {
					a.importFilesAsync(false)
				}
				imp.Children(func() {
					ui.Text(c, "选择文件导入").FontSize(12).Bold().TextColor(ColorWhite)
				})

				note := ui.Box(c.Key("empty-quick-note")).Padding(8, 14).Radius(8).Background(ColorWhite).Border(1, ColorInputBorder).Cursor(ui.CursorPointer)
				if note.Clicked() {
					a.quickNoteModalDraft = ""
					a.isQuickNoteModalOpen = true
				}
				note.Children(func() {
					ui.Text(c, "记一条文字 / 链接").FontSize(12).TextColor(ColorTextPrimary)
				})
			})
		}
	})
}

func (a *AppController) disconnectedLibraryPath() string {
	if strings.TrimSpace(a.store.DisconnectedPathText) != "" {
		return a.store.DisconnectedPathText
	}
	if a.store.CurrentLocation != nil {
		return a.store.CurrentLocation.RootPath
	}
	return ""
}

func (a *AppController) renderLibraryOfflineBanner(c *ui.Context) {
	ui.Column(c.Key("lib-offline-banner")).FillWidth().Background(ColorWarnBg).Children(func() {
		ui.Row(c).FillWidth().Padding(8, 16).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(8, 8).Radius(4).Shrink(0).Background(ColorWarnAccent)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, "外接盘已拔出，当前库离线只读").FontSize(12).Bold().TextColor(ColorWarnAccent)
				if p := a.disconnectedLibraryPath(); p != "" {
					ui.Text(c, fmt.Sprintf("目录「%s」暂不可达，已保留原有记录且不写入；插回后可点击重新检测。", p)).
						FontSize(11).Wrap().TextColor(ColorTextSecondary)
				}
			})
			retry := ui.Box(c.Key("offline-banner-rescan")).Shrink(0).Padding(5, 10).Radius(7).
				Background(ColorWhite).Border(1, ColorWarnBorder).Cursor(ui.CursorPointer)
			if retry.Clicked() {
				a.rescanLibrary()
			}
			retry.Children(func() {
				ui.Text(c, "重新检测").FontSize(11).Bold().TextColor(ColorWarnAccent).NoWrap()
			})
		})
		ui.Box(c).FillWidth().Height(1).Background(ColorWarnBorder)
	})
}

func (a *AppController) renderDisconnectedFallback(c *ui.Context) {
	ui.Column(c).Fill().Center().Gap(12).Padding(32).Children(func() {
		ui.Text(c, "当前资产库路径已失联").FontSize(17).Bold().TextColor(ColorTextPrimary)
		ui.Text(c, fmt.Sprintf("找不到「%s」。这通常发生在移动硬盘已拔出或文件夹被改名时。为保护原有数据，assetry 绝不会静默另建空库或覆写原目录。", a.disconnectedLibraryPath())).
			FontSize(13).LineHeight(1.45).Wrap().MaxWidth(440).TextAlign(ui.Center).TextColor(ColorTextMuted)

		ui.Row(c).Gap(10).Children(func() {
			reloc := ui.Box(c.Key("disc-reloc")).Padding(8, 14).Radius(8).Background(ColorTeal).Cursor(ui.CursorPointer)
			if reloc.Clicked() {
				a.openOnboardingWindow()
			}
			reloc.Children(func() {
				ui.Text(c, "重新定位 / 切换其他库").FontSize(12).Bold().TextColor(ColorWhite)
			})

			if a.store.IsLibraryDisconnected {
				retryScan := ui.Box(c.Key("disc-rescan")).Padding(8, 14).Radius(8).Background(ColorWarnBg).Border(1, ColorWarnBorder).Cursor(ui.CursorPointer)
				if retryScan.Clicked() {
					a.rescanLibrary()
				}
				retryScan.Children(func() {
					ui.Text(c, "重试扫描").FontSize(12).Bold().TextColor(ColorWarnAccent)
				})
			}

			if a.view.AnomalyMode == AnomalyDisconnectedLibrary {
				rec := ui.Box(c.Key("disc-recover")).Padding(8, 14).Radius(8).Background(ColorWhite).Border(1, ColorInputBorder).Cursor(ui.CursorPointer)
				if rec.Clicked() {
					a.view.ApplyAnomalyMode(a.store, AnomalyNone)
				}
				rec.Children(func() {
					ui.Text(c, "退出失联演示并恢复").FontSize(12).TextColor(ColorTextPrimary)
				})
			}
		})
	})
}

func (a *AppController) renderBannerToast(c *ui.Context) {
	ui.Box(c).Absolute().Bottom(14).Left(16).Right(16).AlignItems(ui.Center).Children(func() {
		ui.Row(c.Key("toast-pill")).MaxWidthPercent(100).Padding(8, 14).Gap(10).AlignItems(ui.Center).
			Radius(18).Background(ColorToastBg).Children(func() {
			ui.Text(c, a.view.MainBannerToast).FontSize(12).TextColor(ColorNotchWhite).Shrink(1).MinWidth(0)
			if a.view.CanUndoFromBanner(a.store) {
				undo := ui.Box(c.Key("toast-undo")).Shrink(0).Cursor(ui.CursorPointer)
				if undo.Clicked() {
					a.undoDeleteAndRefresh()
				}
				undo.Children(func() {
					ui.Text(c, "撤回").FontSize(12).Bold().TextColor(ColorNotchAccent).NoWrap()
				})
			}
			dismiss := ui.Box(c.Key("toast-x")).Shrink(0).Cursor(ui.CursorPointer)
			if dismiss.Clicked() {
				a.dismissBanner()
			}
			dismiss.Children(func() {
				ui.Text(c, "✕").FontSize(10.5).TextColor(ColorNotchWhite.Alpha(0.65)).NoWrap()
			})
		})
	})
}

// MARK: - 右侧悬浮轻检查器（296 pt，#F5F3EE 悬浮卡片）

func (a *AppController) renderInspector(c *ui.Context) {
	item := a.view.SelectedItem(a.store)
	a.syncInspectorDrafts(item)

	ui.Box(c).Width(InspectorWidth+10).Shrink(0).FillHeight().Padding(8, 10, 10, 0).Background(ColorWhite).Children(func() {
		panel := ui.Box(c).Fill().Radius(12).Background(ColorSidebarSurface).Border(1, ColorInspectorBdr).Clip()
		panel.Children(func() {
			if item == nil {
				ui.Column(c).Fill().Center().Gap(8).Padding(20).Children(func() {
					ui.Text(c, "选中任意素材").FontSize(13.5).Bold().TextColor(ColorTextPrimary)
					ui.Text(c, "在这里查看与编辑标题、备注、标签和图中识别文字。").
						FontSize(11.5).Wrap().TextAlign(ui.Center).TextColor(ColorTextMuted)
				})
				return
			}

			ui.Column(c).Fill().Children(func() {
				ui.Scroll(c.Key("insp-scroll")).Grow(1).MinHeight(0).FillWidth().Scrollbars(false).Children(func() {
					ui.Column(c).FillWidth().Padding(14).Gap(13).Children(func() {
						// 预览缩略图 + 预览按钮
						ui.Box(c).FillWidth().Height(152).Radius(9).Clip().Border(1, ColorTextPrimary.Alpha(0.06)).Cursor(ui.CursorPointer).Children(func() {
							art := drawAssetArtwork(c, a.bitmaps, *item, InspectorWidth-28, 152, false)
							if art.Clicked() {
								a.view.QuickLookItemID = item.ID
							}
							qlBtn := ui.Box(c.Key("insp-ql")).Absolute().Bottom(8).Right(8).Padding(4, 9).Radius(10).
								Background(ui.RGBA(0, 0, 0, 0.68)).Cursor(ui.CursorPointer)
							if qlBtn.Clicked() {
								a.view.QuickLookItemID = item.ID
							}
							qlBtn.Children(func() {
								ui.Text(c, "预览").FontSize(10.5).Bold().TextColor(ColorWhite)
							})
						})

						// 原文件缺失容灾告警条
						if item.FileHealth.Missing {
							ui.Column(c).FillWidth().Padding(10).Gap(6).Radius(9).Background(ColorDangerBg).Border(1, ColorDangerBorder).Children(func() {
								ui.Text(c, "原文件已缺失").FontSize(11.5).Bold().TextColor(ColorDangerText)
								ui.Text(c, fmt.Sprintf("原路径：%s。备注与 OCR 文字均已安全保留。", item.FileHealth.ExpectedRelativePath)).
									FontSize(11).Wrap().TextColor(ColorDangerAccent)
								relink := ui.Box(c.Key("insp-relink")).FillWidth().Padding(6, 10).Radius(7).Background(ColorDangerAccent).Center().Cursor(ui.CursorPointer)
								if relink.Clicked() {
									a.relinkMissingFileAsync(item.ID)
								}
								relink.Children(func() {
									ui.Text(c, "重新定位原文件").FontSize(11.5).Bold().TextColor(ColorWhite)
								})
							})
						}

						// 标题
						ui.Column(c).FillWidth().Gap(4).Children(func() {
							ui.Text(c, "标题").FontSize(11).Bold().TextColor(ColorTextMuted)
							tIn := ui.TextInput(c.Key("insp-title-"+item.ID), &a.inspTitleDraft).
								FontSize(12.5).Bold().FillWidth()
							if tIn.Changed() {
								a.store.UpdateTitle(item.ID, a.inspTitleDraft)
							}
						})

						// 备注 / Prompt
						ui.Column(c).FillWidth().Gap(4).Children(func() {
							ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
								ui.Text(c, "备注 / Prompt").FontSize(11).Bold().TextColor(ColorTextMuted).Grow(1)
								a.renderCopySmallBtn(c, "insp-note", a.inspNoteDraft, "复制")
							})
							nIn := ui.TextArea(c.Key("insp-note-"+item.ID), &a.inspNoteDraft).
								FontSize(12).FillWidth().Height(96)
							if nIn.Changed() {
								a.store.UpdateNote(item.ID, a.inspNoteDraft)
							}
						})

						// 标签增删
						ui.Column(c).FillWidth().Gap(6).Children(func() {
							ui.Text(c, "标签").FontSize(11).Bold().TextColor(ColorTextMuted)
							if len(item.Tags) > 0 {
								ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
									for _, tag := range item.Tags {
										tag := tag
										ui.Row(c.Key("itag-"+item.ID+"-"+tag)).Padding(4, 8).Gap(4).AlignItems(ui.Center).
											Radius(11).Background(ColorTeal.Alpha(0.12)).Children(func() {
											ui.Text(c, "#"+tag).FontSize(11).Bold().TextColor(ColorTeal)
											rm := ui.Box(c.Key("itag-rm-" + item.ID + "-" + tag)).Cursor(ui.CursorPointer)
											if rm.Clicked() {
												a.store.RemoveTag(item.ID, tag)
												a.view.AfterRemoveTag(a.store, tag)
											}
											rm.Children(func() {
												ui.Text(c, "✕").FontSize(9).Bold().TextColor(ColorTeal.Alpha(0.75))
											})
										})
									}
								})
							}
							ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
								tagIn := ui.TextInput(c.Key("insp-newtag-"+item.ID), &a.inspTagDraft).
									Placeholder("添加标签后回车…").FontSize(11.5).Grow(1)
								if tagIn.Submitted() {
									a.store.AddTag(item.ID, a.inspTagDraft)
									a.inspTagDraft = ""
								}
								addBtn := ui.Box(c.Key("insp-tag-add")).Padding(6, 10).Radius(7).Background(ColorWhite).
									Border(1, ColorInputBorder).Cursor(ui.CursorPointer)
								if addBtn.Clicked() {
									a.store.AddTag(item.ID, a.inspTagDraft)
									a.inspTagDraft = ""
								}
								addBtn.Children(func() {
									ui.Text(c, "添加").FontSize(11).TextColor(ColorTextPrimary)
								})
							})
						})

						// 来源链接
						ui.Column(c).FillWidth().Gap(4).Children(func() {
							ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
								ui.Text(c, "来源链接").FontSize(11).Bold().TextColor(ColorTextMuted).Grow(1)
								if item.SourceURL != "" {
									a.renderCopySmallBtn(c, "insp-url", item.SourceURL, "复制")
									if strings.HasPrefix(item.SourceURL, "http://") || strings.HasPrefix(item.SourceURL, "https://") {
										openLink := ui.Box(c.Key("insp-open-url")).Cursor(ui.CursorPointer)
										if openLink.Clicked() {
											_ = mygo.Shell.OpenExternal(item.SourceURL)
										}
										openLink.Children(func() {
											ui.Text(c, "打开 ↗").FontSize(10.5).Bold().TextColor(ColorTeal)
										})
									}
								}
							})
							uIn := ui.TextInput(c.Key("insp-url-"+item.ID), &a.inspURLDraft).
								Placeholder("可选，贴入来源网址…").FontSize(11).FillWidth()
							if uIn.Changed() {
								a.store.UpdateSourceURL(item.ID, a.inspURLDraft)
							}
						})

						// Apple Vision OCR 区块（图片专属）
						if item.Kind == core.AssetKindImage {
							ui.Column(c).FillWidth().Gap(5).Children(func() {
								ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
									ui.Text(c, "识别文字（Apple Vision OCR）").FontSize(11).Bold().TextColor(ColorTextMuted).Grow(1)
									if txt := item.OCR.ExtractedText(); txt != "" {
										a.renderCopySmallBtn(c, "insp-ocr", txt, "复制 OCR")
									}
								})
								switch item.OCR.Kind {
								case core.OCRStatusPending:
									ui.Box(c).FillWidth().Padding(9).Radius(8).Background(ColorWhite).Border(1, ColorInputBorder).Children(func() {
										ui.Text(c, "已排队等待 Swift Vision Helper 识别，完成后自动可搜…").FontSize(11.5).Wrap().TextColor(ColorTextMuted)
									})
								case core.OCRStatusReady:
									ui.Box(c).FillWidth().Padding(9).Radius(8).Background(ColorWhite).Border(1, ColorInputBorder).Children(func() {
										ui.Text(c, item.OCR.Text).FontSize(11.5).LineHeight(1.4).Wrap().Selectable().TextColor(ColorTextSecondary)
									})
								case core.OCRStatusProcessing:
									ui.Box(c).FillWidth().Padding(9).Radius(8).Background(ColorWhite).Border(1, ColorInputBorder).Children(func() {
										ui.Text(c, "Swift OCR Helper 后台识字中，完成后自动可搜…").FontSize(11.5).Wrap().TextColor(ColorTextMuted)
									})
								case core.OCRStatusNoText:
									ui.Box(c).FillWidth().Padding(9).Radius(8).Background(ColorWhite.Alpha(0.75)).Children(func() {
										ui.Text(c, "已完成扫描：纯视觉构图，未检测到可读文字。").FontSize(11.5).Wrap().TextColor(ColorTextMuted)
									})
								case core.OCRStatusFailed:
									ui.Column(c).FillWidth().Padding(9).Gap(6).Radius(8).Background(ColorDangerBg).Border(1, ColorDangerBorder).Children(func() {
										errMsg := strings.TrimSpace(item.OCR.Error)
										if errMsg == "" {
											errMsg = "未知错误"
										}
										ui.Text(c, "识别失败："+errMsg).FontSize(11.5).Wrap().TextColor(ColorDangerAccent)
										ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
											ui.Text(c, fmt.Sprintf("已尝试 %d 次，可点击重试。", max(1, item.OCR.Attempts))).
												FontSize(10.5).Wrap().TextColor(ColorTextMuted).Grow(1).MinWidth(0)
											retryBtn := ui.Box(c.Key("insp-ocr-retry")).Shrink(0).Padding(4, 10).Radius(6).
												Background(ColorWhite).Border(1, ColorDangerBorder).Center().Cursor(ui.CursorPointer)
											if retryBtn.Clicked() {
												a.retryItemOCR(item.ID)
											}
											retryBtn.Children(func() {
												ui.Text(c, "重试").FontSize(10.5).Bold().TextColor(ColorDangerAccent).NoWrap()
											})
										})
									})
								}
							})
						}

						// 元信息
						ui.Column(c).FillWidth().Gap(5).Children(func() {
							ui.Text(c, "元信息").FontSize(11).Bold().TextColor(ColorTextMuted)
							ui.Column(c).FillWidth().Padding(10).Gap(5).Radius(8).Background(ColorWhite).Border(1, ColorInputBorder).Children(func() {
								renderMetaRow(c, "类型", item.Kind.DisplayName())
								renderMetaRow(c, "规格", cardDimensionsText(*item))
								renderMetaRow(c, "大小", cardFileSizeText(*item))
								renderMetaRow(c, "收容时间", item.CreatedAt.Format("01-02 15:04"))
							})
						})
					})
				})

				// 固定在检查器底部的操作区 / in_place 删除确认卡（与侧栏底栏一致），
				// 避免在 720 pt 默认窗高或 560 pt 最小窗高下被滚动区裁切。
				ui.Box(c).FillWidth().Height(1).Shrink(0).Background(ColorSidebarDivider)
				ui.Box(c).FillWidth().Padding(10, 14, 12, 14).Shrink(0).Children(func() {
					if pending := a.store.PendingInPlaceDelete; pending != nil && pending.ItemID == item.ID {
						// in_place 删除的是用户自己的库内文件：先给明确提示，再让用户拍板
						ui.Column(c.Key("insp-del-confirm-card")).FillWidth().Gap(7).Padding(9).Radius(8).Background(ColorDangerBg).Border(1, ColorDangerBorder).Children(func() {
							ui.Text(c, fmt.Sprintf("「%s」是库内原文件（%s）。", pending.Title, pending.RelPath)).
								FontSize(11).Bold().Wrap().TextColor(ColorDangerAccent)
							ui.Text(c, "确认后会把该文件移入系统废纸篓，条目软删除且可撤回；取消则文件完全不动。").
								FontSize(10.5).Wrap().TextColor(ColorTextMuted)
							ui.Row(c).FillWidth().Gap(8).Children(func() {
								confirm := ui.Box(c.Key("insp-del-confirm")).Grow(1).Padding(7, 8).Radius(7).Background(ColorDangerAccent).Center().Cursor(ui.CursorPointer)
								if confirm.Clicked() {
									idx := indexOfItem(a.store, item.ID)
									if a.store.ConfirmPendingInPlaceDelete() == core.DeletePerformed {
										a.view.AfterItemRemoved(a.store, item.ID, idx)
										a.scheduleDeleteBannerDismiss()
									}
									a.invalidateAll()
								}
								confirm.Children(func() {
									ui.Text(c, "确认移入废纸篓").FontSize(11).Bold().TextColor(ColorWhite).NoWrap()
								})
								cancel := ui.Box(c.Key("insp-del-cancel")).Grow(1).Padding(7, 8).Radius(7).Background(ColorWhite).
									Border(1, ColorInputBorder).Center().Cursor(ui.CursorPointer)
								if cancel.Clicked() {
									a.store.CancelPendingInPlaceDelete()
									a.invalidateAll()
								}
								cancel.Children(func() {
									ui.Text(c, "取消").FontSize(11).TextColor(ColorTextPrimary).NoWrap()
								})
							})
						})
					} else {
						ui.Row(c).FillWidth().Gap(8).Children(func() {
							if item.LocalFilePath != "" {
								if _, err := os.Stat(item.LocalFilePath); err == nil {
									rev := ui.Box(c.Key("insp-reveal")).Grow(1).Padding(7, 8).Radius(7).Background(ColorWhite).
										Border(1, ColorInputBorder).Center().Cursor(ui.CursorPointer)
									if rev.Clicked() {
										mygo.Shell.ShowItemInFolder(item.LocalFilePath)
									}
									rev.Children(func() {
										ui.Text(c, "在 Finder 中定位").FontSize(11).TextColor(ColorTextPrimary).NoWrap()
									})
								}
							}
							del := ui.Box(c.Key("insp-del")).Grow(1).Padding(7, 8).Radius(7).Background(ColorDangerBg).
								Border(1, ColorDangerBorder).Center().Cursor(ui.CursorPointer)
							if del.Clicked() {
								idx := indexOfItem(a.store, item.ID)
								if a.store.DeleteItem(item.ID) == core.DeletePerformed {
									a.view.AfterItemRemoved(a.store, item.ID, idx)
									a.scheduleDeleteBannerDismiss()
								}
								a.invalidateAll()
							}
							del.Children(func() {
								ui.Text(c, "移除条目").FontSize(11).Bold().TextColor(ColorDangerAccent).NoWrap()
							})
						})
					}
				})
			})
		})
	})
}

// renderBridgePairingCard 渲染浏览器扩展配对确认卡（覆盖式卡片，用户必须明确允许或拒绝）。
func (a *AppController) renderBridgePairingCard(c *ui.Context) {
	prompt := a.bridge.pairing
	if prompt == nil {
		return
	}
	ui.Column(c.Key("bridge-pair-overlay")).Fill().Center().Padding(24).Background(ui.RGBA(0, 0, 0, 0.28)).Children(func() {
		card := ui.Column(c.Key("bridge-pair-card")).Width(440).Padding(22).Gap(12).
			Radius(14).Background(ColorWhite).Border(1, ColorInputBorder)
		card.Children(func() {
			ui.Text(c, "浏览器扩展请求连接 assetry").FontSize(15).Bold().TextColor(ColorTextPrimary)
			ui.Text(c, fmt.Sprintf("%s · %s", prompt.clientName, prompt.extensionID)).
				FontSize(11).NoWrap().TextColor(ColorTextMuted)
			ui.Text(c, "允许后该扩展可以读取本机库状态、发送网页收藏与同步 X 书签。配对令牌只保存在这台电脑上，可随时在菜单「断开浏览器扩展连接」里撤销。").
				FontSize(12).LineHeight(1.45).Wrap().TextColor(ColorTextMuted)
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				allow := ui.Box(c.Key("bridge-pair-allow")).Grow(1).Padding(8, 10).Radius(8).
					Background(ColorTeal).Center().Cursor(ui.CursorPointer)
				if allow.Clicked() {
					a.resolveBridgePairing(true)
				}
				allow.Children(func() {
					ui.Text(c, "允许连接").FontSize(12).Bold().TextColor(ColorWhite).NoWrap()
				})
				deny := ui.Box(c.Key("bridge-pair-deny")).Grow(1).Padding(8, 10).Radius(8).
					Background(ColorWhite).Border(1, ColorInputBorder).Center().Cursor(ui.CursorPointer)
				if deny.Clicked() {
					a.resolveBridgePairing(false)
				}
				deny.Children(func() {
					ui.Text(c, "拒绝").FontSize(12).TextColor(ColorTextPrimary).NoWrap()
				})
			})
		})
	})
}

func (a *AppController) renderCopySmallBtn(c *ui.Context, key, text, label string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	copied := a.copiedTag == key && time.Now().Before(a.copiedUntil)
	fg := ColorTextMuted
	lbl := label
	if copied {
		fg = ColorTeal
		lbl = "✓ 已复制"
	}
	btn := ui.Box(c.Key("cpy-" + key)).Cursor(ui.CursorPointer)
	if btn.Clicked() {
		a.copyStringToClipboard(text, key)
	}
	btn.Children(func() {
		ui.Text(c, lbl).FontSize(10.5).Bold().TextColor(fg)
	})
}

func renderMetaRow(c *ui.Context, label, value string) {
	ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(11).TextColor(ColorTextMuted).Grow(1)
		ui.Text(c, value).FontSize(11).Bold().TextColor(ColorTextPrimary)
	})
}

// MARK: - Quick Look 悬浮大图覆层 & 快捷记文字弹窗

func (a *AppController) renderQuickLookOverlay(c *ui.Context, item core.AssetItem) {
	list := a.view.FilteredItems(a.store)
	if len(list) == 0 {
		list = a.view.Items(a.store)
	}
	curIdx := -1
	for i, it := range list {
		if it.ID == item.ID {
			curIdx = i
			break
		}
	}

	if c.Shortcut(0, ui.KeyLeft) && curIdx > 0 {
		prev := list[curIdx-1]
		a.view.SelectedItemID = prev.ID
		a.view.QuickLookItemID = prev.ID
	}
	if c.Shortcut(0, ui.KeyRight) && curIdx >= 0 && curIdx+1 < len(list) {
		next := list[curIdx+1]
		a.view.SelectedItemID = next.ID
		a.view.QuickLookItemID = next.ID
	}

	backdrop := ui.Box(c.Key("ql-backdrop")).Fill().Background(ui.RGBA(0, 0, 0, 0.62)).Center()
	if backdrop.Clicked() {
		a.view.QuickLookItemID = ""
	}
	backdrop.Children(func() {
		modal := ui.Column(c.Key("ql-panel")).Width(780).Height(560).Radius(16).Clip().
			Background(ColorQuickLookBg).Border(1, ColorNotchWhite.Alpha(0.14))
		// 阻止点击面板内部冒泡到遮罩关闭
		_ = modal.Clicked()

		modal.Children(func() {
			// 顶栏
			ui.Row(c).FillWidth().Padding(12, 18).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, item.Title).FontSize(14).Bold().TextColor(ColorWhite).Grow(1).NoWrap()
				ui.Text(c, fmt.Sprintf("%s · %s", cardDimensionsText(item), cardFileSizeText(item))).FontSize(11).TextColor(ColorWhite.Alpha(0.6))

				cp := ui.Box(c.Key("ql-copy")).Padding(5, 10).Radius(12).Background(ColorNotchWhite.Alpha(0.14)).Cursor(ui.CursorPointer)
				if cp.Clicked() {
					a.copyPrimaryContent(item, "ql-"+item.ID)
				}
				cp.Children(func() {
					ui.Text(c, "复制内容").FontSize(11.5).Bold().TextColor(ColorWhite)
				})

				cls := ui.Box(c.Key("ql-close")).Size(28, 28).Radius(14).Background(ColorNotchWhite.Alpha(0.14)).Center().Cursor(ui.CursorPointer)
				if cls.Clicked() {
					a.view.QuickLookItemID = ""
				}
				cls.Children(func() {
					ui.Text(c, "✕").FontSize(12).Bold().TextColor(ColorWhite)
				})
			})

			// 中央高清预览
			ui.Box(c).FillWidth().Grow(1).Background(ColorQuickLookStage).Center().Children(func() {
				ar := float32(min(max(item.AspectRatio, 0.6), 1.9))
				pw := float32(620)
				ph := pw / ar
				if ph > 390 {
					ph = 390
					pw = ph * ar
				}
				drawAssetArtwork(c, a.bitmaps, item, pw, ph, false).Radius(10)

				if curIdx > 0 {
					prevBtn := ui.Box(c.Key("ql-prev")).Absolute().Left(14).Size(34, 34).Radius(17).
						Background(ui.RGBA(0, 0, 0, 0.55)).Center().Cursor(ui.CursorPointer)
					if prevBtn.Clicked() {
						prev := list[curIdx-1]
						a.view.SelectedItemID = prev.ID
						a.view.QuickLookItemID = prev.ID
					}
					prevBtn.Children(func() { ui.Text(c, "‹").FontSize(18).Bold().TextColor(ColorWhite) })
				}
				if curIdx >= 0 && curIdx+1 < len(list) {
					nextBtn := ui.Box(c.Key("ql-next")).Absolute().Right(14).Size(34, 34).Radius(17).
						Background(ui.RGBA(0, 0, 0, 0.55)).Center().Cursor(ui.CursorPointer)
					if nextBtn.Clicked() {
						next := list[curIdx+1]
						a.view.SelectedItemID = next.ID
						a.view.QuickLookItemID = next.ID
					}
					nextBtn.Children(func() { ui.Text(c, "›").FontSize(18).Bold().TextColor(ColorWhite) })
				}
			})

			// 底部备注与 OCR 摘要
			if item.Note != "" || item.OCR.ExtractedText() != "" {
				ui.Column(c).FillWidth().Padding(12, 18).Gap(5).Background(ColorQuickLookBg).Children(func() {
					if item.Note != "" {
						ui.Text(c, item.Note).FontSize(12).Wrap().MaxLines(3).TextColor(ColorNotchWhite.Alpha(0.9))
					}
					if ocr := item.OCR.ExtractedText(); ocr != "" {
						ui.Text(c, "OCR："+ocr).FontSize(11).Wrap().MaxLines(2).TextColor(ColorNotchAccent)
					}
				})
			}
		})
	})
}

func (a *AppController) renderQuickNoteModal(c *ui.Context) {
	backdrop := ui.Box(c.Key("qn-backdrop")).Fill().Background(ui.RGBA(0, 0, 0, 0.42)).Center()
	if backdrop.Clicked() {
		a.isQuickNoteModalOpen = false
	}
	backdrop.Children(func() {
		panel := ui.Column(c.Key("qn-panel")).Width(440).Padding(20).Gap(12).Radius(14).
			Background(ColorWhite).Border(1, ColorInputBorder)
		_ = panel.Clicked()
		panel.Children(func() {
			ui.Text(c, "记一条文字 / Prompt / 网页链接").FontSize(15).Bold().TextColor(ColorTextPrimary)
			ui.Text(c, "输入纯 http/https 网址会自动识别为网页链接卡片，其他内容会保存为文本 / Prompt 卡片。").
				FontSize(12).Wrap().TextColor(ColorTextMuted)

			ui.TextArea(c.Key("qn-area"), &a.quickNoteModalDraft).
				Placeholder("粘贴 Prompt、摘录片段或网页链接…").FontSize(12.5).FillWidth().Height(140).AutoFocus()

			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				cancel := ui.Box(c.Key("qn-cancel")).Padding(7, 14).Radius(8).Background(ColorInputBg).Border(1, ColorInputBorder).Cursor(ui.CursorPointer)
				if cancel.Clicked() {
					a.isQuickNoteModalOpen = false
				}
				cancel.Children(func() { ui.Text(c, "取消").FontSize(12).TextColor(ColorTextPrimary) })

				save := ui.Box(c.Key("qn-save")).Padding(7, 14).Radius(8).Background(ColorTeal).Cursor(ui.CursorPointer)
				if save.Clicked() {
					if a.store.IngestTextOrURL(a.quickNoteModalDraft, false) != nil {
						a.isQuickNoteModalOpen = false
						a.quickNoteModalDraft = ""
						a.invalidateAll()
					}
				}
				save.Children(func() { ui.Text(c, "收容进库").FontSize(12).Bold().TextColor(ColorWhite) })
			})
		})
	})
}
