package appui

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/model"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// renderMainWindowView 渲染 1100×720 pt 极简三栏主窗口（左导航 + 中瀑布流/帖子流 + 右悬浮检查器 + Quick Look 覆层）。
func (a *AppController) renderMainWindowView(c *ui.Context) {
	c.SetTheme(mainTheme())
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
				// 014 M3：动态二级筛选条（选定大类/标签/跨空间时浮现）
				a.renderSecondaryFilterBar(c)

				// 真实库离线只读横幅：独立判断 IsLibraryDisconnected，不与原型异常演示开关混在一起
				if a.store.IsLibraryDisconnected {
					a.renderLibraryOfflineBanner(c)
				}
				// 014：待导入旧版资产库非阻塞横幅、单挂载离线横幅、工作台工具条与收藏夹操作条
				a.renderLegacyImportBanner(c)
				a.renderActiveMountOfflineBanner(c)
				a.renderMountWorkbenchBar(c)
				a.renderCollectionActionBar(c)
				// 015 M1：多选批量操作栏
				a.renderBatchActionBar(c)

				// 画布主体
				ui.Box(c).Grow(1).MinWidth(0).FillWidth().Background(ColorWhite).Children(func() {
					if a.store.CorruptState.IsActive {
						a.renderMainWindowDatabaseCorruptFallback(c)
					} else if a.store.IsLibraryDisconnected {
						a.renderDisconnectedFallback(c)
					} else if a.shouldRenderDocumentWorkbench() {
						a.renderDocumentWorkbenchView(c)
					} else if a.view.ShouldRenderFeed(a.store) {
						a.renderFeedView(c)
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
										ui.Text(c, "松开以收容到当前资产库").FontSize(fs(14)).Bold().TextColor(ColorTeal)
									})
								})
						})
					}

					if a.view.IngestBusy || a.view.MainBannerToast != "" {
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
		if ql := a.view.QuickLookGroup(a.store); ql != nil {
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

		// 014：添加文件夹弹窗 / 管理文件夹弹窗 / 旧版资产库预演弹窗
		if a.isAddMountModalOpen {
			ui.Overlay(c, func() {
				a.renderAddMountModal(c)
			})
		}
		if a.manageMountUID != "" {
			ui.Overlay(c, func() {
				a.renderManageMountModal(c)
			})
		}
		if a.legacyImportPreview != nil {
			ui.Overlay(c, func() {
				a.renderLegacyImportPreviewModal(c)
			})
		}

		// 014 M4：非文档工作台视图下以覆层呈现原生文本编辑器
		if a.editorItemID != "" && !a.shouldRenderDocumentWorkbench() {
			ui.Overlay(c, func() {
				a.renderWorkbenchEditorPane(c, true)
			})
		}

		// 014 M4/M5：新建笔记、建子目录、收藏夹快记、转存为资产弹窗
		if a.isNewMdModalOpen {
			ui.Overlay(c, func() {
				a.renderNewMarkdownModal(c)
			})
		}
		if a.isNewSubdirModalOpen {
			ui.Overlay(c, func() {
				a.renderNewSubdirModal(c)
			})
		}
		if a.isCollNoteModalOpen {
			ui.Overlay(c, func() {
				a.renderCollectionNoteModal(c)
			})
		}
		if a.saveToAssetItemID != "" {
			ui.Overlay(c, func() {
				a.renderSaveToAssetModal(c)
			})
		}
		if a.isBatchMoveModalOpen {
			ui.Overlay(c, func() {
				a.renderBatchMoveModal(c)
			})
		}
		if a.isSmartViewModalOpen {
			ui.Overlay(c, func() {
				a.renderSmartViewModal(c)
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

func (a *AppController) hasOpenModal() bool {
	return a.view.QuickLookItemID != "" ||
		a.isQuickNoteModalOpen ||
		a.isAddMountModalOpen ||
		a.manageMountUID != "" ||
		a.legacyImportPreview != nil ||
		a.isNewMdModalOpen ||
		a.isNewSubdirModalOpen ||
		a.isCollNoteModalOpen ||
		a.saveToAssetItemID != "" ||
		a.isBatchMoveModalOpen ||
		a.isSmartViewModalOpen ||
		a.bridge.pairing != nil ||
		(a.editorItemID != "" && !a.shouldRenderDocumentWorkbench())
}

func (a *AppController) handleMainWindowShortcuts(c *ui.Context) {
	if c.Shortcut(0, ui.KeyEscape) {
		if a.view.QuickLookItemID != "" {
			a.view.QuickLookItemID = ""
		} else if a.isKindGroupMenuOpen {
			a.isKindGroupMenuOpen = false
		} else if a.isSmartViewModalOpen {
			a.isSmartViewModalOpen = false
		} else if a.isBatchMoveModalOpen {
			a.isBatchMoveModalOpen = false
		} else if a.saveToAssetItemID != "" {
			a.saveToAssetItemID = ""
		} else if a.isCollNoteModalOpen {
			a.isCollNoteModalOpen = false
		} else if a.isNewMdModalOpen {
			a.isNewMdModalOpen = false
		} else if a.isNewSubdirModalOpen {
			a.isNewSubdirModalOpen = false
		} else if a.editorItemID != "" && !a.shouldRenderDocumentWorkbench() {
			a.closeWorkbenchEditor()
		} else if a.legacyImportPreview != nil {
			a.legacyImportPreview = nil
			a.legacyImportErrText = ""
		} else if a.isAddMountModalOpen {
			a.isAddMountModalOpen = false
		} else if a.manageMountUID != "" {
			a.manageMountUID = ""
		} else if a.isQuickNoteModalOpen {
			a.isQuickNoteModalOpen = false
		} else if a.view.SelectedCount() > 1 {
			a.view.ClearMultiSelection()
		}
	}

	hasModal := a.hasOpenModal()

	// ⌘F：无论当前焦点在哪都聚焦主窗搜索框（模态窗开启时不抢焦）
	if !hasModal && c.Shortcut(ui.Cmd, ui.KeyF) {
		a.pendingFocusSearch = true
		a.invalidateAll()
	}

	// Space / I / 方向键 / 回车 / ⌘⌫ / ⌘A / ⌘V / ⌘Z 仅在无模态窗且焦点不在文本输入控件时触发
	if !hasModal && !c.FocusTakesText() {
		if c.Shortcut(0, ui.KeyLeft) {
			a.moveSelectionByKey(ui.KeyLeft)
		} else if c.Shortcut(0, ui.KeyRight) {
			a.moveSelectionByKey(ui.KeyRight)
		} else if c.Shortcut(0, ui.KeyUp) {
			a.moveSelectionByKey(ui.KeyUp)
		} else if c.Shortcut(0, ui.KeyDown) {
			a.moveSelectionByKey(ui.KeyDown)
		}
		if c.Shortcut(0, ui.KeyEnter) {
			if sel := a.view.SelectedItem(a.store); sel != nil {
				a.openItemWithDefaultApp(*sel)
			}
		}
		if c.Shortcut(ui.Cmd, ui.KeyBackspace) {
			a.deleteSelectedItems()
		}
		if c.Shortcut(ui.Cmd, ui.KeyA) {
			a.selectAllVisibleItems()
		}
		if c.Shortcut(0, ui.KeySpace) {
			if a.view.QuickLookItemID != "" {
				a.view.QuickLookItemID = ""
			} else if grp := a.view.SelectedGroup(a.store); grp != nil {
				a.openQuickLookForGroup(*grp, a.inspGroupMemberIdx)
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
		// 顶部数据目录头（Hub 模式直进主页，不再弹选库窗；旧单库模式保留切库入口）
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			if a.store.IsHubMode() {
				hubBtn := ui.Row(c.Key("hub-home-header")).Grow(1).MinWidth(0).Height(36).Padding(0, 8).Gap(8).AlignItems(ui.Center).
					Radius(9).Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer).
					Tooltip("打开数据目录与设置")
				if hubBtn.Clicked() {
					a.openSettingsWindow(SettingsSectionGeneral)
				}
				hubBtn.Children(func() {
					ui.Box(c).Size(24, 24).Shrink(0).Radius(7).Background(ColorNotchBlack).Center().Children(func() {
						ui.Text(c, "A").FontSize(fs(11.5)).Bold().TextColor(ColorNotchAccent)
					})
					ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
						ui.Text(c, "assetry").FontSize(fs(12)).Bold().TextColor(ColorInk).SingleLine().Ellipsis("…")
						sub := "多文件夹"
						if a.store.CorruptState.IsActive {
							sub = "待恢复"
						} else if a.store.IsLibraryReadOnly {
							sub = "只读保护"
						}
						ui.Text(c, sub).FontSize(fs(9.5)).TextColor(ColorMuted).NoWrap()
					})
				})
			} else {
				switcher := ui.Row(c.Key("lib-switch")).Grow(1).MinWidth(0).Height(36).Padding(0, 8).Gap(8).AlignItems(ui.Center).
					Radius(9).Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer).
					Tooltip("切换文件夹")
				if switcher.Clicked() {
					a.openOnboardingWindow()
				}
				switcher.Children(func() {
					ui.Box(c).Size(24, 24).Shrink(0).Radius(7).Background(ColorNotchBlack).Center().Children(func() {
						ui.Text(c, "库").FontSize(fs(11)).Bold().TextColor(ColorNotchAccent)
					})
					ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
						ui.Text(c, a.store.LibraryDisplayName()).FontSize(fs(12)).Bold().TextColor(ColorInk).SingleLine().Ellipsis("…")
						sub := "本地"
						if a.store.IsLibraryDisconnected {
							sub = "已离线"
						} else if a.store.IsLibraryReadOnly {
							sub = "只读"
						}
						ui.Text(c, sub).FontSize(fs(9.5)).TextColor(ColorMuted).NoWrap()
					})
					ui.Text(c, "↕").FontSize(fs(10)).TextColor(ColorMuted).Shrink(0)
				})
			}

			finderBtn := ui.Box(c.Key("open-finder")).Size(38, 36).Shrink(0).Radius(9).Background(ColorSurface).
				Border(1, ColorLine).Center().Cursor(ui.CursorPointer).
				Tooltip("在访达中打开数据目录")
			if finderBtn.Clicked() {
				a.revealCurrentLibraryInFinder()
			}
			finderBtn.Children(func() {
				ui.Text(c, "打开").FontSize(fs(11)).TextColor(ColorInk)
			})
		})

		// 中段可滚动导航
		ui.Scroll(c.Key("sidebar-scroll")).Grow(1).FillWidth().Scrollbars(false).Children(func() {
			ui.Column(c).FillWidth().Gap(14).Children(func() {
				if a.store.IsHubMode() {
					// 空间入口（默认主页：资产 / 全部 / 收藏夹 + 动态平台 / 未打标）
					ui.Column(c).FillWidth().Gap(2).Children(func() {
						a.renderSidebarRow(c, "assets", "✦", "资产", a.view.AssetsCount(a.store), model.SidebarFilter{Kind: model.FilterAssets})
						a.renderSidebarRow(c, "all", "⊞", "全部", a.view.TotalCount(a.store), model.SidebarFilter{Kind: model.FilterAll})
						a.renderSidebarRow(c, "collections", "◈", "收藏夹", a.view.CollectionsCount(a.store), model.SidebarFilter{Kind: model.FilterCollections})
						for _, pc := range a.view.CollectionPlatformCounts(a.store) {
							a.renderSidebarPlatformRow(c, pc)
						}
						a.renderSidebarRow(c, "untagged", "○", "未打标", a.view.UntaggedCount(a.store), model.SidebarFilter{Kind: model.FilterUntagged})
					})

					// 015 M1：用户保存的智能视图
					a.renderSidebarSmartViewsSection(c)

					// 自定义文件夹区
					a.renderSidebarMountsSection(c)
				} else {
					ui.Column(c).FillWidth().Gap(2).Children(func() {
						a.renderSidebarRow(c, "materials", "⊞", "素材库", a.view.MaterialsCount(a.store), model.SidebarFilter{Kind: model.FilterMaterials})
						a.renderSidebarRow(c, "collections", "◈", "收藏夹", a.view.CollectionsCount(a.store), model.SidebarFilter{Kind: model.FilterCollections})
						for _, pc := range a.view.CollectionPlatformCounts(a.store) {
							a.renderSidebarPlatformRow(c, pc)
						}
						a.renderSidebarRow(c, "untagged", "○", "未打标", a.view.UntaggedCount(a.store), model.SidebarFilter{Kind: model.FilterUntagged})
					})

					ui.Column(c).FillWidth().Gap(3).Children(func() {
						ui.Text(c, "类型").FontSize(fs(10.5)).Bold().TextColor(ColorTextMuted).Padding(0, 8)
						for _, kind := range model.AllAssetKinds() {
							icon := "▣"
							if kind == model.AssetKindText {
								icon = "¶"
							} else if kind == model.AssetKindLink {
								icon = "↗"
							}
							a.renderSidebarRow(c, "kind-"+string(kind), icon, kind.DisplayName(), a.view.CountForKind(a.store, kind), model.SidebarFilter{
								Kind:      model.FilterByKind,
								AssetKind: kind,
							})
						}
					})
				}

				tags := a.view.AllTagsWithCounts(a.store)
				ui.Column(c).FillWidth().Gap(3).Children(func() {
					ui.Row(c).FillWidth().Padding(0, 8).AlignItems(ui.Center).Children(func() {
						lbl := fmt.Sprintf("标签 (%d)", len(tags))
						if a.store.IsHubMode() {
							lbl = fmt.Sprintf("常用标签 (%d)", len(tags))
						}
						ui.Text(c, lbl).FontSize(fs(10.5)).Bold().TextColor(ColorTextMuted).Grow(1)
						if a.store.IsHubMode() && len(tags) > 5 {
							togLbl := "展开"
							if a.view.SidebarTagsExpanded {
								togLbl = "收起"
							}
							tog := ui.Box(c.Key("sidebar-tags-toggle")).Padding(1, 5).Radius(4).Cursor(ui.CursorPointer)
							if tog.Clicked() {
								a.view.SidebarTagsExpanded = !a.view.SidebarTagsExpanded
							}
							tog.Children(func() {
								ui.Text(c, togLbl).FontSize(fs(10)).Bold().TextColor(ColorAccent)
							})
						}
					})
					if len(tags) == 0 {
						ui.Text(c, "暂无标签").FontSize(fs(11.5)).TextColor(ColorTextMuted).Padding(4, 8)
					} else {
						shownTags := tags
						if a.store.IsHubMode() && !a.view.SidebarTagsExpanded && len(shownTags) > 5 {
							shownTags = shownTags[:5]
						}
						for _, tc := range shownTags {
							a.renderSidebarRow(c, "tag-"+tc.Tag, "#", tc.Tag, tc.Count, model.SidebarFilter{
								Kind: model.FilterByTag,
								Tag:  tc.Tag,
							})
						}
					}
				})
			})
		})

		// 底部一行组合条：本地账户卡片（向上弹菜单）+ 右侧独立软件更新图标按钮
		ui.Box(c).FillWidth().Height(1).Background(ColorSidebarDivider)
		a.renderSidebarAccountFooter(c)
	})
}

func (a *AppController) renderSidebarRow(c *ui.Context, key, icon, title string, count int, filter model.SidebarFilter) {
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
		a.view.SetSidebarFilter(filter)
		a.view.SyncSelectionAfterReload(a.store)
		a.syncActiveMountWatch()
	}
	row.Children(func() {
		ui.Text(c, icon).FontSize(fs(11)).TextColor(iconC).Width(13)
		t := ui.Text(c, title).FontSize(fs(12.5)).TextColor(textC).Grow(1).NoWrap()
		if selected {
			t.Bold()
		}
		ui.Text(c, fmt.Sprintf("%d", count)).FontSize(fs(10.5)).TextColor(cntC)
	})
}

// renderSidebarPlatformRow 渲染「收藏夹」下方缩进的动态平台子项（只展示库里已有数据的平台）。
func (a *AppController) renderSidebarPlatformRow(c *ui.Context, pc model.PlatformCount) {
	filter := model.SidebarFilter{Kind: model.FilterCollections, Platform: pc.Platform}
	selected := a.view.SidebarFilter == filter
	bg := ui.Transparent
	textC := ColorTextSecondary
	dotC := ColorTextLight
	cntC := ColorTextLight
	if selected {
		bg = ColorActiveRow
		textC = ColorInk
		dotC = ColorAccent
		cntC = ColorAccent
	}
	row := ui.Row(c.Key("srow-platform-"+pc.Platform)).FillWidth().Height(25).Padding(0, 8, 0, 22).Gap(6).AlignItems(ui.Center).
		Radius(7).Background(bg).Cursor(ui.CursorPointer)
	if !selected && row.Hovered() {
		row.Background(ColorSoft)
	}
	if row.Clicked() {
		a.view.SetSidebarFilter(filter)
		a.view.SyncSelectionAfterReload(a.store)
		a.syncActiveMountWatch()
	}
	row.Children(func() {
		ui.Text(c, "·").FontSize(fs(12)).Bold().TextColor(dotC).Width(10)
		t := ui.Text(c, pc.DisplayName).FontSize(fs(12)).TextColor(textC).Grow(1).NoWrap()
		if selected {
			t.Bold()
		}
		ui.Text(c, fmt.Sprintf("%d", pc.Count)).FontSize(fs(10.5)).TextColor(cntC)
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

	padX := float32(12)
	gap := float32(7)
	btnSize := float32(28)
	titleFont := fs(14)
	searchPadX := float32(8)
	searchGap := float32(5)
	searchFont := fs(12)
	if compact {
		padX = 8
		gap = 4
		btnSize = 24
		titleFont = fs(12.5)
		searchPadX = 6
		searchGap = 4
		searchFont = fs(11)
	}

	ui.Row(c).FillWidth().Height(ToolbarHeight).Padding(0, padX).Gap(gap).AlignItems(ui.Center).
		Background(ColorSurface).DragWindow().Children(func() {
		// 折叠侧栏
		a.renderToolbarIconBtn(c, "fold-side", "◧", false, btnSize, "收起或展开侧边栏", func() {
			a.view.IsSidebarCollapsed = !a.view.IsSidebarCollapsed
		})

		showAssetsOnlyToggle := a.store != nil && a.store.IsHubMode() &&
			(a.view.SidebarFilter.Kind == model.FilterAll || a.view.SidebarFilter.Kind == model.FilterAssets)
		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Text(c, a.currentViewTitle()).FontSize(titleFont).Bold().TextColor(ColorInk).NoWrap()
			if showAssetsOnlyToggle {
				isAssetsOnly := a.view.SidebarFilter.Kind == model.FilterAssets
				bg, bdr, fg := ColorSoft, ColorLine, ColorTextSecondary
				if isAssetsOnly {
					bg, bdr, fg = ColorAccentSoft, ColorAccent, ColorAccent
				}
				togBtn := ui.Box(c.Key("hub-assets-only-toggle")).Padding(3, 8).Radius(7).
					Background(bg).Border(1, bdr).Cursor(ui.CursorPointer).Shrink(0).
					Tooltip("一键切换「全部」与「仅看精选资产」")
				if togBtn.Clicked() {
					if isAssetsOnly {
						a.view.SetSidebarFilter(model.SidebarFilter{Kind: model.FilterAll})
					} else {
						a.view.SetSidebarFilter(model.SidebarFilter{Kind: model.FilterAssets})
					}
					a.view.SyncSelectionAfterReload(a.store)
					a.syncActiveMountWatch()
				}
				togBtn.Children(func() {
					t := ui.Text(c, "仅看精选").FontSize(fs(11)).TextColor(fg).NoWrap()
					if isAssetsOnly {
						t.Bold()
					}
				})
			}
			// 仅搜索时显示匹配条数，平时不与左侧栏重复显示总数
			if !compact && strings.TrimSpace(a.view.SearchQuery) != "" {
				ui.Text(c, fmt.Sprintf("找到 %d 项", len(a.view.FilteredGroups(a.store)))).FontSize(fs(11)).TextColor(ColorMuted).NoWrap()
			}
		})

		// 实时中文搜索框（最左侧内置 6 大类型下拉，右侧按需展示范围胶囊）
		searchBorder := ColorLine
		if a.view.SearchQuery != "" || a.view.HasActiveSecondaryFilters() {
			searchBorder = ColorAccent
		}
		searchWrap := ui.Row(c.Key("main-search-wrap")).Grow(1).MinWidth(170).MaxWidth(420).Height(30).
			Padding(0, searchPadX).Gap(searchGap).AlignItems(ui.Center).
			Radius(8).Background(ColorSurface).Border(1, searchBorder)
		searchWrap.Children(func() {
			a.renderSearchKindGroupTrigger(c)
			ui.Box(c).Width(2).Shrink(0)
			prevSearchQuery := a.view.SearchQuery
			searchIn := ui.TextInput(c.Key("main-search-in"), &a.view.SearchQuery).
				Placeholder("搜索标题、标签或图中文字").FontSize(searchFont).Grow(1).MinWidth(0)
			if a.view.SearchQuery != prevSearchQuery {
				if strings.TrimSpace(a.view.SearchQuery) == "" {
					a.view.SearchScopePinned = false
				}
				if a.store != nil && a.store.PendingInPlaceDelete != nil {
					a.store.CancelPendingInPlaceDelete()
				}
				a.view.SyncSelectionAfterReload(a.store)
			}
			if a.pendingFocusSearch {
				searchIn.Focus()
				a.pendingFocusSearch = false
			}
			if a.view.SearchQuery != "" {
				clr := ui.Box(c.Key("main-search-clr")).Padding(2, 4).Shrink(0).Cursor(ui.CursorPointer)
				if clr.Clicked() {
					a.view.SetSearchQuery(a.store, "")
				}
				clr.Children(func() {
					ui.Text(c, "✕").FontSize(fs(10)).TextColor(ColorTextLight)
				})
			}
			a.renderSearchScopeToggle(c)
		})

		if !compact && a.store != nil && a.store.IsHubMode() && a.view.CanSaveAsSmartView() && !a.view.ShouldShowSecondaryFilterBar() {
			svQuick := ui.Box(c.Key("tb-save-smart-view")).Padding(4, 8).Radius(7).
				Background(ColorAccentSoft).Border(1, ColorAccent.Alpha(0.3)).Shrink(0).Cursor(ui.CursorPointer).
				Tooltip("将当前搜索或筛选存为侧栏智能视图")
			if svQuick.Clicked() {
				a.openSaveSmartViewModal()
			}
			svQuick.Children(func() {
				ui.Text(c, "存为智能视图").FontSize(fs(10.5)).Bold().TextColor(ColorAccent).NoWrap()
			})
		}

		a.renderToolbarIconBtn(c, "tb-paste", "贴", false, btnSize, "粘贴 (⌘V)", func() {
			a.pasteClipboardIntoLibrary(false)
		})
		a.renderToolbarIconBtn(c, "tb-note", "记", false, btnSize, "记笔记或链接", func() {
			if a.store != nil && a.store.IsHubMode() {
				a.openCollectionNoteModal()
			} else {
				a.quickNoteModalDraft = ""
				a.isQuickNoteModalOpen = true
			}
		})
		a.renderToolbarIconBtn(c, "tb-import", "+", false, btnSize, "导入文件", func() {
			a.importFilesAsync(false)
		})
		a.renderToolbarIconBtn(c, "tb-insp", "◨", a.view.IsInspectorVisible, btnSize, "详情栏 (I)", func() {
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
		ui.Text(c, label).FontSize(fs(12)).Bold().TextColor(fg)
	})
}

func (a *AppController) currentViewTitle() string {
	switch a.view.SidebarFilter.Kind {
	case model.FilterAssets:
		return "资产"
	case model.FilterSources:
		return "原始资料"
	case model.FilterByMount:
		if a.store != nil {
			if m, ok := a.store.MountByUID(a.view.SidebarFilter.MountUID); ok {
				return m.DisplayName
			}
		}
		return "文件夹"
	case model.FilterMaterials:
		if a.store != nil && a.store.IsHubMode() {
			return "全部文件"
		}
		return "素材库"
	case model.FilterCollections:
		if p := strings.TrimSpace(a.view.SidebarFilter.Platform); p != "" {
			if spec, ok := model.PlatformInfo(p); ok && spec.DisplayName != "" {
				return "收藏夹 · " + spec.DisplayName
			}
		}
		return "收藏夹"
	case model.FilterAll:
		if a.store != nil && a.store.IsHubMode() {
			return "全部"
		}
		return "素材库"
	case model.FilterUntagged:
		return "未打标"
	case model.FilterByKind:
		return a.view.SidebarFilter.AssetKind.DisplayName()
	case model.FilterByTag:
		return "#" + a.view.SidebarFilter.Tag
	default:
		if a.store != nil && a.store.IsHubMode() {
			return "全部"
		}
		return "素材库"
	}
}

// MARK: - 中栏瀑布流与空态

const (
	masonryColGap     float32 = 14
	masonryMinCardW   float32 = 168
	masonryMaxCardW   float32 = 260
	masonryIdealCardW float32 = 210
	masonryFooterH    float32 = 58
	masonryReflowDur          = 350 * time.Millisecond
)

// masonryPlacement 描述单张组卡在绝对定位画廊中的精确矩形位置与高度。
type masonryPlacement struct {
	Group    model.ItemGroup
	X        float32
	Y        float32
	W        float32
	PreviewH float32
	TotalH   float32
}

// planMasonryColumns 计算连续自适应且带滞回防抖的瀑布流列数与单卡宽度：
//   - 极窄宽（availW < 2*Min+Gap）保持 2 列，单卡不低于 120 pt；
//   - 正常宽优先沿用 prevCols（只要对应 naturalW 仍在 [Min, Max] 滞回带内），边界微拖绝不反复横跳；
//   - 否则枚举所有合法列数（从 2 起不封顶），挑 naturalW 最接近 Ideal 的列数；
//   - colW 始终等于 naturalW，铺满整个中栏宽度，同列数拖拽窗口时卡片 1:1 实时缩放。
func planMasonryColumns(availW float32, prevCols int) (cols int, colW float32) {
	if availW < 2*masonryMinCardW+masonryColGap {
		cols = 2
		colW = max(float32(120), (availW-masonryColGap)/2)
		return cols, colW
	}
	if prevCols >= 2 {
		w := (availW - float32(prevCols-1)*masonryColGap) / float32(prevCols)
		if w >= masonryMinCardW && w <= masonryMaxCardW {
			return prevCols, w
		}
	}
	maxCols := max(2, int((availW+masonryColGap)/(masonryMinCardW+masonryColGap)))
	bestCols := 0
	var bestW float32
	var bestDist float32
	for n := 2; n <= maxCols; n++ {
		w := (availW - float32(n-1)*masonryColGap) / float32(n)
		if w < masonryMinCardW || w > masonryMaxCardW {
			continue
		}
		dist := w - masonryIdealCardW
		if dist < 0 {
			dist = -dist
		}
		if bestCols == 0 || dist < bestDist {
			bestCols = n
			bestW = w
			bestDist = dist
		}
	}
	if bestCols == 0 {
		bestCols = maxCols
		bestW = (availW - float32(bestCols-1)*masonryColGap) / float32(bestCols)
	}
	return bestCols, bestW
}

// layoutMasonry 贪心把每张组卡放入当前累计高度最短的列，产出精确坐标、尺寸与画廊总高。
func layoutMasonry(groups []model.ItemGroup, cols int, colW float32) ([]masonryPlacement, float32) {
	if len(groups) == 0 {
		return nil, 0
	}
	if cols < 1 {
		cols = 1
	}
	colHeights := make([]float32, cols)
	placements := make([]masonryPlacement, 0, len(groups))
	for _, g := range groups {
		best := 0
		for i := 1; i < cols; i++ {
			if colHeights[i] < colHeights[best] {
				best = i
			}
		}
		var ar float32
		if model.IsXPostGroup(g) && g.Cover.Kind != model.AssetKindImage {
			ar = 1.32 // 无图 X 帖子统一 4:3 黄金比例封面
		} else {
			ar = float32(min(max(g.Cover.AspectRatio, 0.72), 1.50))
		}
		previewH := min(max(colW/ar, 136), 260)
		totalCardH := previewH + masonryFooterH
		y := colHeights[best]
		if y > 0 {
			y += masonryColGap
		}
		x := float32(best) * (colW + masonryColGap)
		colHeights[best] = y + totalCardH
		placements = append(placements, masonryPlacement{
			Group:    g,
			X:        x,
			Y:        y,
			W:        colW,
			PreviewH: previewH,
			TotalH:   totalCardH,
		})
	}
	var totalH float32
	for _, h := range colHeights {
		if h > totalH {
			totalH = h
		}
	}
	return placements, totalH
}

func (a *AppController) renderMasonryGrid(c *ui.Context) {
	groups := a.view.FilteredGroups(a.store)
	if len(groups) == 0 {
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
	cols, colW := planMasonryColumns(availW, a.masonryCols)
	if a.masonryCols > 0 && cols != a.masonryCols {
		a.masonryReflowUntil = c.Now().Add(masonryReflowDur)
	}
	a.masonryCols = cols

	placements, totalH := layoutMasonry(groups, cols, colW)
	orderedIDs := make([]string, 0, len(groups))
	for _, g := range groups {
		orderedIDs = append(orderedIDs, g.Cover.ID)
	}
	animating := !a.masonryReflowUntil.IsZero() && c.Now().Before(a.masonryReflowUntil)

	ui.Scroll(c.Key("masonry-scroll")).Fill().TrackScroll(&a.masonryScroll).Children(func() {
		ui.Box(c).FillWidth().Padding(16, 18).Children(func() {
			ui.Box(c).FillWidth().Height(totalH).Children(func() {
				for _, pl := range placements {
					pl := pl
					slot := ui.Box(c.Key("mslot-" + pl.Group.Cover.ID)).Absolute()
					var ax, ay, aw, ah float32
					if animating {
						ax = slot.AnimateTo("mx", pl.X, ui.Smooth)
						ay = slot.AnimateTo("my", pl.Y, ui.Smooth)
						aw = slot.AnimateTo("mw", pl.W, ui.Smooth)
						ah = slot.AnimateTo("mh", pl.PreviewH, ui.Smooth)
					} else {
						ax = slot.Jump("mx", pl.X)
						ay = slot.Jump("my", pl.Y)
						aw = slot.Jump("mw", pl.W)
						ah = slot.Jump("mh", pl.PreviewH)
					}
					slot.Left(ax).Top(ay).Width(aw).Children(func() {
						a.renderMasonryCard(c, pl.Group, orderedIDs, aw, ah)
					})
				}
			})
		})
	})
}

func (a *AppController) renderMasonryCard(c *ui.Context, group model.ItemGroup, orderedIDs []string, cardW, previewH float32) {
	item := group.Cover
	isSel := a.view.IsGroupSelected(group)
	isMultiSel := a.view.SelectedCount() > 1 && isSel
	tags := groupTags(group)
	isXPost := model.IsXPostGroup(group)
	cardTitle := model.DisplayTitleForGroup(group)
	cardTypeLabel := item.Kind.ShortLabel()
	if isXPost {
		cardTypeLabel = "X 帖子"
	}

	bdrW := float32(1)
	bdrC := ColorCardBorder
	if isSel {
		bdrW = 2
		bdrC = ColorTeal
		if isMultiSel {
			bdrC = ColorAccent
		}
	}

	card := ui.Column(c.Key("card-"+item.ID)).Width(cardW).Radius(12).Clip().
		Background(ColorWhite).Border(bdrW, bdrC).Cursor(ui.CursorPointer).
		DragDataFrom(func() transfer.Data {
			return a.makeTransferDataForDrag(group)
		}, transfer.DragOptions{Operations: transfer.Copy})
	a.attachItemContextMenu(card, group)

	hovered := card.Hovered()
	if card.Clicks() >= 2 {
		a.view.SelectSingleItem(item.ID)
		a.openItemWithDefaultApp(item)
	} else if card.Clicked() {
		a.handleCardClick(orderedIDs, group, card.ClickModifiers())
	}

	card.Children(func() {
		// 预览区（多图组或含视频右上角常驻小胶囊；其余操作仅悬停轻浮现）
		ui.Box(c).Size(cardW, previewH).Clip().Children(func() {
			if isXPost {
				drawXPostCoverArtwork(c, a.bitmaps, group, cardW, previewH, false)
			} else {
				drawAssetArtworkFitted(c, a.bitmaps, item, cardW, previewH, false, true)
			}

			if len(group.Members) > 1 || group.HasVideo || isMultiSel {
				ui.Row(c).Absolute().Top(8).Right(8).Gap(4).AlignItems(ui.Center).Children(func() {
					if group.HasVideo {
						ui.Box(c).Padding(2, 7).Radius(10).Background(ColorNotchBlack.Alpha(0.76)).Children(func() {
							ui.Text(c, "视频").FontSize(fs(9.5)).Bold().TextColor(ColorNotchWhite).NoWrap()
						})
					}
					if len(group.Members) > 1 {
						ui.Box(c).Padding(2, 7).Radius(10).Background(ColorNotchBlack.Alpha(0.76)).Children(func() {
							ui.Text(c, fmt.Sprintf("1/%d", len(group.Members))).FontSize(fs(9.5)).Bold().TextColor(ColorNotchWhite).NoWrap()
						})
					}
					if isMultiSel {
						ui.Box(c).Size(20, 20).Radius(10).Background(ColorAccent).Border(1.5, ColorWhite).Center().Children(func() {
							ui.Text(c, "✓").FontSize(fs(10.5)).Bold().TextColor(ColorAccentText)
						})
					}
				})
			}

			if hovered {
				// 左上角轻浮现类型胶囊
				ui.Box(c).Absolute().Top(8).Left(8).Padding(3, 7).Radius(10).Background(ui.RGBA(0, 0, 0, 0.65)).Children(func() {
					ui.Text(c, cardTypeLabel).FontSize(fs(9.5)).Bold().TextColor(ColorNotchWhite)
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
						ui.Text(c, copyLbl).FontSize(fs(10)).Bold().TextColor(ColorNotchWhite)
					})

					qlBtn := ui.Box(c.Key("ql-"+item.ID)).Padding(4, 8).Radius(10).Background(ui.RGBA(0, 0, 0, 0.72)).Cursor(ui.CursorPointer)
					if qlBtn.Clicked() {
						a.view.SelectedItemID = item.ID
						a.openQuickLookForGroup(group, 0)
					}
					qlBtn.Children(func() {
						ui.Text(c, "预览").FontSize(fs(10)).Bold().TextColor(ColorNotchWhite)
					})
				})
			}
		})

		// 卡片底栏：固定 masonryFooterH 高度，保证与 layoutMasonry 坐标严格一致、零重叠
		ui.Column(c).FillWidth().Height(masonryFooterH).Padding(9, 10).Gap(5).Justify(ui.Center).Background(ColorWhite).Children(func() {
			ui.Box(c).FillWidth().Clip().Children(func() {
				ui.Text(c, cardTitle).FontSize(fs(12.5)).Bold().TextColor(ColorTextPrimary).SingleLine().Ellipsis("…")
			})

			ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
				ui.Row(c).Grow(1).Gap(5).AlignItems(ui.Center).Clip().Children(func() {
					if len(tags) == 0 {
						ui.Text(c, "未打标").FontSize(fs(10)).TextColor(ColorTextLight).NoWrap()
					} else {
						limit := min(2, len(tags))
						for _, tag := range tags[:limit] {
							ui.Box(c).Padding(2, 6).Radius(9).Background(ColorAccentSoft).Shrink(0).Children(func() {
								ui.Text(c, "#"+tag).FontSize(fs(10)).Bold().TextColor(ColorAccent).NoWrap()
							})
						}
						if len(tags) > 2 {
							ui.Text(c, fmt.Sprintf("+%d", len(tags)-2)).FontSize(fs(10)).TextColor(ColorMuted).NoWrap().Shrink(0)
						}
					}
				})
			})
		})
	})
}

func (a *AppController) renderEmptyCanvas(c *ui.Context) {
	hasSearch := strings.TrimSpace(a.view.SearchQuery) != ""
	isCollectionsView := a.view.SidebarFilter.Kind == model.FilterCollections
	isHub := a.store != nil && a.store.IsHubMode()
	defaultKind := model.FilterMaterials
	if isHub {
		defaultKind = model.FilterAssets
	}
	isFilteredEmpty := a.view.TotalCount(a.store) > 0 && (hasSearch || a.view.HasActiveSecondaryFilters() || a.view.SidebarFilter.Kind != defaultKind)

	ui.Column(c).Fill().Center().Gap(12).Padding(32).Children(func() {
		switch {
		case hasSearch:
			ui.Text(c, fmt.Sprintf("没有找到匹配「%s」的内容", a.view.SearchQuery)).FontSize(fs(15)).Bold().TextColor(ColorTextPrimary)
			ui.Text(c, "可搜标题、备注、标签、网址和图中文字").FontSize(fs(12.5)).TextColor(ColorTextMuted)
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				if target, label, cnt := a.view.CrossSectionSearchHint(a.store); cnt > 0 {
					crossBtn := ui.Box(c.Key("cross-section-hint")).Padding(7, 14).Radius(8).
						Background(ColorAccent).Cursor(ui.CursorPointer)
					if crossBtn.Clicked() {
						a.view.SidebarFilter = target
					}
					crossBtn.Children(func() {
						ui.Text(c, fmt.Sprintf("在「%s」找到 %d 条结果 · 去查看", label, cnt)).
							FontSize(fs(12)).Bold().TextColor(ColorSurface).NoWrap()
					})
				}
				btn := ui.Box(c.Key("clear-filter")).Padding(7, 14).Radius(8).
					Background(ColorInputBg).Border(1, ColorInputBorder).Cursor(ui.CursorPointer)
				if btn.Clicked() {
					a.view.ClearSearchFilters()
					a.view.SetSidebarFilter(a.view.DefaultHomeFilter(a.store))
					a.view.SyncSelectionAfterReload(a.store)
				}
				btn.Children(func() {
					ui.Text(c, "清空筛选").FontSize(fs(12)).Bold().TextColor(ColorTextPrimary).NoWrap()
				})
			})

		case isCollectionsView:
			title := "收藏夹里还没有帖子"
			if p := strings.TrimSpace(a.view.SidebarFilter.Platform); p != "" {
				if spec, ok := model.PlatformInfo(p); ok && spec.DisplayName != "" {
					title = fmt.Sprintf("「%s」下还没有收藏帖子", spec.DisplayName)
				}
			}
			ui.Text(c, title).FontSize(fs(15.5)).Bold().TextColor(ColorTextPrimary)
			ui.Text(c, "用浏览器扩展同步 X 书签，或剪藏 X、抖音、B站、YouTube、知乎的帖子链接，就会自动收进这里。").
				FontSize(fs(12.5)).LineHeight(1.45).Wrap().MaxWidth(420).TextAlign(ui.Center).TextColor(ColorTextMuted)
			ui.Row(c).Gap(10).Children(func() {
				bridgeBtn := ui.Box(c.Key("empty-open-bridge")).Padding(8, 14).Radius(8).
					Background(ColorAccent).Cursor(ui.CursorPointer)
				if bridgeBtn.Clicked() {
					a.openSettingsWindow(SettingsSectionGeneral)
				}
				bridgeBtn.Children(func() {
					ui.Text(c, "查看扩展桥接设置").FontSize(fs(12)).Bold().TextColor(ColorAccentText).NoWrap()
				})

				backMat := ui.Box(c.Key("empty-back-materials")).Padding(8, 14).Radius(8).
					Background(ColorWhite).Border(1, ColorInputBorder).Cursor(ui.CursorPointer)
				if backMat.Clicked() {
					a.view.ClearSearchFilters()
					a.view.SetSidebarFilter(a.view.DefaultHomeFilter(a.store))
					a.view.SyncSelectionAfterReload(a.store)
				}
				backMat.Children(func() {
					backLbl := "回到素材库"
					if a.store.IsHubMode() {
						backLbl = "回到资产"
					}
					ui.Text(c, backLbl).FontSize(fs(12)).TextColor(ColorTextPrimary).NoWrap()
				})
			})

		case isFilteredEmpty:
			ui.Text(c, "当前分类下还没有内容").FontSize(fs(15)).Bold().TextColor(ColorTextPrimary)
			ui.Text(c, "可切换其他分类，或清空筛选回到默认视图").FontSize(fs(12.5)).TextColor(ColorTextMuted)
			btn := ui.Box(c.Key("clear-filter")).Padding(7, 14).Radius(8).
				Background(ColorInputBg).Border(1, ColorInputBorder).Cursor(ui.CursorPointer)
			if btn.Clicked() {
				a.view.ClearSearchFilters()
				a.view.SetSidebarFilter(a.view.DefaultHomeFilter(a.store))
				a.view.SyncSelectionAfterReload(a.store)
			}
			btn.Children(func() {
				ui.Text(c, "清空筛选").FontSize(fs(12)).Bold().TextColor(ColorTextPrimary)
			})

		default:
			if isHub && a.view.SidebarFilter.Kind == model.FilterAssets && a.view.TotalCount(a.store) > 0 {
				ui.Text(c, "还没有精选资产").FontSize(fs(15.5)).Bold().TextColor(ColorTextPrimary)
				ui.Text(c, fmt.Sprintf("库里已有 %d 项内容，选中任意条目打开「✦ 标为资产（精选）」即可在此快速汇总。", a.view.TotalCount(a.store))).
					FontSize(fs(12.5)).Wrap().MaxWidth(400).TextAlign(ui.Center).TextColor(ColorTextMuted)
				ui.Row(c).Gap(10).Children(func() {
					goAll := ui.Box(c.Key("empty-go-all")).Padding(8, 14).Radius(8).Background(ColorAccent).Cursor(ui.CursorPointer)
					if goAll.Clicked() {
						a.view.SetSidebarFilter(model.SidebarFilter{Kind: model.FilterAll})
						a.view.SyncSelectionAfterReload(a.store)
					}
					goAll.Children(func() {
						ui.Text(c, "查看全部内容").FontSize(fs(12)).Bold().TextColor(ColorAccentText)
					})
					addDir := ui.Box(c.Key("empty-add-mount")).Padding(8, 14).Radius(8).Background(ColorWhite).Border(1, ColorInputBorder).Cursor(ui.CursorPointer)
					if addDir.Clicked() {
						a.openAddMountModal("")
					}
					addDir.Children(func() {
						ui.Text(c, "＋ 添加文件夹").FontSize(fs(12)).TextColor(ColorTextPrimary)
					})
				})
				return
			}
			ui.Text(c, "这里还是空的").FontSize(fs(15.5)).Bold().TextColor(ColorTextPrimary)
			emptySub := "拖入图片、文件，或按 ⌘V 直接粘贴"
			if isHub {
				emptySub = "点击「＋ 添加文件夹」挂载本地目录，或直接拖入文件、按 ⌘V 粘贴"
			}
			ui.Text(c, emptySub).
				FontSize(fs(12.5)).Wrap().MaxWidth(380).TextAlign(ui.Center).TextColor(ColorTextMuted)
			ui.Row(c).Gap(10).Children(func() {
				if isHub {
					addDir := ui.Box(c.Key("empty-add-mount")).Padding(8, 14).Radius(8).Background(ColorAccent).Cursor(ui.CursorPointer)
					if addDir.Clicked() {
						a.openAddMountModal("")
					}
					addDir.Children(func() {
						ui.Text(c, "＋ 添加文件夹").FontSize(fs(12)).Bold().TextColor(ColorAccentText)
					})
				}
				imp := ui.Box(c.Key("empty-import")).Padding(8, 14).Radius(8).Background(ColorTeal).Cursor(ui.CursorPointer)
				if imp.Clicked() {
					a.importFilesAsync(false)
				}
				imp.Children(func() {
					ui.Text(c, "导入文件").FontSize(fs(12)).Bold().TextColor(ColorWhite)
				})

				note := ui.Box(c.Key("empty-quick-note")).Padding(8, 14).Radius(8).Background(ColorWhite).Border(1, ColorInputBorder).Cursor(ui.CursorPointer)
				if note.Clicked() {
					a.quickNoteModalDraft = ""
					a.isQuickNoteModalOpen = true
				}
				note.Children(func() {
					ui.Text(c, "记一条文字 / 链接").FontSize(fs(12)).TextColor(ColorTextPrimary)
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
				ui.Text(c, "外接盘已拔出，当前库离线只读").FontSize(fs(12)).Bold().TextColor(ColorWarnAccent)
				if p := a.disconnectedLibraryPath(); p != "" {
					ui.Text(c, fmt.Sprintf("目录「%s」暂不可达，已保留原有记录且不写入；插回后可点击重新检测。", p)).
						FontSize(fs(11)).Wrap().TextColor(ColorTextSecondary)
				}
			})
			retry := ui.Box(c.Key("offline-banner-rescan")).Shrink(0).Padding(5, 10).Radius(7).
				Background(ColorWhite).Border(1, ColorWarnBorder).Cursor(ui.CursorPointer)
			if retry.Clicked() {
				a.rescanLibrary()
			}
			retry.Children(func() {
				ui.Text(c, "重新检测").FontSize(fs(11)).Bold().TextColor(ColorWarnAccent).NoWrap()
			})
		})
		ui.Box(c).FillWidth().Height(1).Background(ColorWarnBorder)
	})
}

func (a *AppController) renderDisconnectedFallback(c *ui.Context) {
	ui.Column(c).Fill().Center().Gap(12).Padding(32).Children(func() {
		ui.Text(c, "当前资产库路径已失联").FontSize(fs(17)).Bold().TextColor(ColorTextPrimary)
		ui.Text(c, fmt.Sprintf("找不到「%s」。这通常发生在移动硬盘已拔出或文件夹被改名时。为保护原有数据，assetry 绝不会静默另建空库或覆写原目录。", a.disconnectedLibraryPath())).
			FontSize(fs(13)).LineHeight(1.45).Wrap().MaxWidth(440).TextAlign(ui.Center).TextColor(ColorTextMuted)

		ui.Row(c).Gap(10).Children(func() {
			reloc := ui.Box(c.Key("disc-reloc")).Padding(8, 14).Radius(8).Background(ColorTeal).Cursor(ui.CursorPointer)
			if reloc.Clicked() {
				a.openOnboardingWindow()
			}
			reloc.Children(func() {
				ui.Text(c, "重新定位 / 切换其他库").FontSize(fs(12)).Bold().TextColor(ColorWhite)
			})

			if a.store.IsLibraryDisconnected {
				retryScan := ui.Box(c.Key("disc-rescan")).Padding(8, 14).Radius(8).Background(ColorWarnBg).Border(1, ColorWarnBorder).Cursor(ui.CursorPointer)
				if retryScan.Clicked() {
					a.rescanLibrary()
				}
				retryScan.Children(func() {
					ui.Text(c, "重试扫描").FontSize(fs(12)).Bold().TextColor(ColorWarnAccent)
				})
			}

			if a.view.AnomalyMode == AnomalyDisconnectedLibrary {
				rec := ui.Box(c.Key("disc-recover")).Padding(8, 14).Radius(8).Background(ColorWhite).Border(1, ColorInputBorder).Cursor(ui.CursorPointer)
				if rec.Clicked() {
					a.view.ApplyAnomalyMode(a.store, AnomalyNone)
				}
				rec.Children(func() {
					ui.Text(c, "退出失联演示并恢复").FontSize(fs(12)).TextColor(ColorTextPrimary)
				})
			}
		})
	})
}

func (a *AppController) renderBannerToast(c *ui.Context) {
	ui.Box(c).Absolute().Bottom(14).Left(16).Right(16).AlignItems(ui.Center).Children(func() {
		ui.Column(c).MaxWidthPercent(100).Gap(8).AlignItems(ui.Center).Children(func() {
			if a.view.IngestBusy {
				ui.Row(c.Key("ingest-busy-pill")).MaxWidthPercent(100).Padding(8, 14).Gap(10).AlignItems(ui.Center).
					Radius(18).Background(ColorToastBg).Children(func() {
					ui.Box(c).Size(7, 7).Radius(3.5).Shrink(0).Background(ColorNotchAccent)
					ui.Text(c, "收纳中...").FontSize(fs(12)).TextColor(ColorNotchWhite).NoWrap()
					if !a.view.IngestCancelRequested {
						cancel := ui.Box(c.Key("ingest-busy-cancel")).Padding(2, 8).Radius(10).Shrink(0).
							Background(ColorNotchWhite.Alpha(0.14)).Cursor(ui.CursorPointer)
						if cancel.Clicked() {
							a.cancelActiveIngests()
						}
						cancel.Children(func() {
							ui.Text(c, "取消").FontSize(fs(11.5)).Bold().TextColor(ColorNotchAccent).NoWrap()
						})
					} else {
						ui.Text(c, "正在取消...").FontSize(fs(11.5)).TextColor(ColorNotchMuted).Shrink(0).NoWrap()
					}
				})
			}
			if a.view.MainBannerToast != "" {
				ui.Row(c.Key("toast-pill")).MaxWidthPercent(100).Padding(8, 14).Gap(10).AlignItems(ui.Center).
					Radius(18).Background(ColorToastBg).Children(func() {
					ui.Text(c, a.view.MainBannerToast).FontSize(fs(12)).TextColor(ColorNotchWhite).Shrink(1).MinWidth(0)
					if a.view.CanUndoFromBanner(a.store) {
						undo := ui.Box(c.Key("toast-undo")).Shrink(0).Cursor(ui.CursorPointer)
						if undo.Clicked() {
							a.undoDeleteAndRefresh()
						}
						undo.Children(func() {
							ui.Text(c, "撤回").FontSize(fs(12)).Bold().TextColor(ColorNotchAccent).NoWrap()
						})
					}
					dismiss := ui.Box(c.Key("toast-x")).Shrink(0).Cursor(ui.CursorPointer)
					if dismiss.Clicked() {
						a.dismissBanner()
					}
					dismiss.Children(func() {
						ui.Text(c, "✕").FontSize(fs(10.5)).TextColor(ColorNotchWhite.Alpha(0.65)).NoWrap()
					})
				})
			}
		})
	})
}

// MARK: - 右侧悬浮轻检查器（296 pt，#F5F3EE 悬浮卡片）

// computeInspectorPreviewHeight 按真实宽高比计算详情页图片预览框高度，钳制到 [110, 420] pt；
// aspectRatio <= 0（未知比例）时回退到 1.38 的默认值。
func computeInspectorPreviewHeight(previewW float32, aspectRatio float32) float32 {
	if aspectRatio <= 0 {
		aspectRatio = 1.38
	}
	h := previewW / aspectRatio
	return min(max(h, 110), 420)
}

func (a *AppController) renderInspector(c *ui.Context) {
	group := a.view.SelectedGroup(a.store)
	a.syncInspectorGroupDrafts(group)

	ui.Box(c).Width(InspectorWidth+10).Shrink(0).FillHeight().Padding(8, 10, 10, 0).Background(ColorWhite).Children(func() {
		panel := ui.Box(c).Fill().Radius(12).Background(ColorSidebarSurface).Border(1, ColorInspectorBdr).Clip()
		panel.Children(func() {
			if group == nil || len(group.Members) == 0 {
				a.inspNoteFocused = false
				ui.Column(c).Fill().Center().Gap(8).Padding(20).Children(func() {
					ui.Text(c, "未选中内容").FontSize(fs(13.5)).Bold().TextColor(ColorTextPrimary)
					ui.Text(c, "点选左侧卡片查看和编辑详情").
						FontSize(fs(11.5)).Wrap().TextAlign(ui.Center).TextColor(ColorTextMuted)
				})
				return
			}

			cover := group.Cover
			activeIdx := a.inspGroupMemberIdx
			if activeIdx < 0 || activeIdx >= len(group.Members) {
				activeIdx = 0
				a.inspGroupMemberIdx = 0
			}
			activeMember := group.Members[activeIdx]
			isMulti := len(group.Members) > 1
			tags := groupTags(*group)
			// 真实宽高比优先级：位图真实尺寸 > 像素宽高 > 记录的 AspectRatio；无图 X 帖子改为紧凑头卡，不占用假图大框。
			// 非图片且非 X 帖子（普通文件/链接/代码截图等类型图标）保持旧有固定 152pt，避免自适应比例回退默认值把布局撑高。
			activeBmp := resolveArtworkBitmap(a.bitmaps, activeMember)
			noImagePost := model.IsXPostGroup(*group) && activeMember.Kind != model.AssetKindImage && activeBmp == nil
			hasImagePreview := activeBmp != nil || activeMember.Kind == model.AssetKindImage
			previewH := float32(152)
			if hasImagePreview {
				previewAR := float32(0)
				if activeBmp != nil {
					if bw, bh := activeBmp.Size(); bh > 0 {
						previewAR = float32(bw) / float32(bh)
					}
				}
				if previewAR <= 0 && activeMember.PixelHeight > 0 {
					previewAR = float32(activeMember.PixelWidth) / float32(activeMember.PixelHeight)
				}
				if previewAR <= 0 {
					previewAR = float32(activeMember.AspectRatio)
				}
				previewH = computeInspectorPreviewHeight(InspectorWidth-28, previewAR)
			}

			ui.Column(c).Fill().Children(func() {
				ui.Scroll(c.Key("insp-scroll")).Grow(1).MinHeight(0).FillWidth().Scrollbars(false).Children(func() {
					ui.Column(c).FillWidth().Padding(14).Gap(13).Children(func() {
						// 预览区：无图 X 帖子改为紧凑「帖子来源头卡」，不占用假图大框；其余图片自适应真实宽高比完整无裁切
						if noImagePost {
							post := model.ParseGroupPost(*group)
							handleLabel := "x.com"
							if h := strings.TrimSpace(post.AuthorHandle); h != "" {
								handleLabel = "@" + h
							}
							authorName := strings.TrimSpace(post.AuthorName)
							ui.Row(c).FillWidth().Padding(10, 12).Gap(8).AlignItems(ui.Center).Radius(9).Background(ColorWhite).Border(1, ColorInputBorder).Children(func() {
								ui.Box(c).Size(9, 9).Radius(5).Shrink(0).Background(ui.Hex("#1D9BF0"))
								ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
									ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
										if authorName != "" {
											ui.Text(c, authorName).FontSize(fs(12)).Bold().TextColor(ColorTextPrimary).SingleLine().Ellipsis("…")
										}
										ui.Text(c, handleLabel).FontSize(fs(11)).TextColor(ColorTextMuted).NoWrap()
									})
									if group.HasVideo {
										ui.Box(c).Padding(1, 6).Radius(8).Background(ColorAccentSoft).Shrink(0).Children(func() {
											ui.Text(c, "视频").FontSize(fs(9.5)).Bold().TextColor(ColorAccent).NoWrap()
										})
									}
								})
								if cover.SourceURL != "" && (strings.HasPrefix(cover.SourceURL, "http://") || strings.HasPrefix(cover.SourceURL, "https://")) {
									openPost := ui.Box(c.Key("insp-post-open")).Shrink(0).Padding(5, 10).Radius(8).Background(ColorAccentSoft).Cursor(ui.CursorPointer)
									if openPost.Clicked() {
										_ = mygo.Shell.OpenExternal(cover.SourceURL)
									}
									openPost.Children(func() {
										ui.Text(c, "打开原帖 ↗").FontSize(fs(10.5)).Bold().TextColor(ColorAccent).NoWrap()
									})
								}
							})
						} else {
							ui.Box(c).FillWidth().Height(previewH).Radius(9).Clip().Background(ColorPaper).Border(1, ColorTextPrimary.Alpha(0.06)).Cursor(ui.CursorPointer).Children(func() {
								art := drawAssetArtworkFitted(c, a.bitmaps, activeMember, InspectorWidth-28, previewH, false, false)
								if art.Clicked() {
									a.openQuickLookForGroup(*group, activeIdx)
								}
								if isMulti || group.HasVideo {
									ui.Row(c).Absolute().Top(8).Right(8).Gap(4).Children(func() {
										if group.HasVideo {
											ui.Box(c).Padding(2, 7).Radius(10).Background(ColorNotchBlack.Alpha(0.76)).Children(func() {
												ui.Text(c, "视频").FontSize(fs(9.5)).Bold().TextColor(ColorNotchWhite).NoWrap()
											})
										}
										if isMulti {
											ui.Box(c).Padding(2, 7).Radius(10).Background(ColorNotchBlack.Alpha(0.76)).Children(func() {
												ui.Text(c, fmt.Sprintf("%d/%d", activeIdx+1, len(group.Members))).FontSize(fs(9.5)).Bold().TextColor(ColorNotchWhite).NoWrap()
											})
										}
									})
								}
								qlBtn := ui.Box(c.Key("insp-ql")).Absolute().Bottom(8).Right(8).Padding(4, 9).Radius(10).
									Background(ui.RGBA(0, 0, 0, 0.68)).Cursor(ui.CursorPointer)
								if qlBtn.Clicked() {
									a.openQuickLookForGroup(*group, activeIdx)
								}
								qlBtn.Children(func() {
									ui.Text(c, "预览").FontSize(fs(10.5)).Bold().TextColor(ColorNotchWhite)
								})
							})
						}

						// 多图组横排缩略图切换条
						if isMulti {
							ui.ScrollHorizontal(c.Key("insp-thumbs-" + group.Key)).FillWidth().Height(40).Scrollbars(false).Children(func() {
								ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
									for i, member := range group.Members {
										i := i
										member := member
										bdrW := float32(1)
										bdrC := ColorLine
										if i == activeIdx {
											bdrW = 2
											bdrC = ColorAccent
										}
										thumb := ui.Box(c.Key(fmt.Sprintf("insp-thumb-%s-%d", group.Key, i))).
											Size(46, 36).Shrink(0).Radius(6).Clip().
											Border(bdrW, bdrC).Cursor(ui.CursorPointer).
											Tooltip(fmt.Sprintf("第 %d 项", i+1))
										if thumb.Clicked() {
											a.inspGroupMemberIdx = i
										}
										thumb.Children(func() {
											drawAssetArtworkFitted(c, a.bitmaps, member, 46, 36, true, true)
										})
									}
								})
							})
						}

						// 原文件缺失容灾告警条
						if activeMember.FileHealth.Missing {
							ui.Column(c).FillWidth().Padding(10).Gap(6).Radius(9).Background(ColorDangerBg).Border(1, ColorDangerBorder).Children(func() {
								ui.Text(c, "原文件已找不到").FontSize(fs(11.5)).Bold().TextColor(ColorDangerText)
								ui.Text(c, fmt.Sprintf("原位置：%s，备注与图中文字已保留。", activeMember.FileHealth.ExpectedRelativePath)).
									FontSize(fs(11)).Wrap().TextColor(ColorDangerAccent)
								relink := ui.Box(c.Key("insp-relink")).FillWidth().Padding(6, 10).Radius(7).Background(ColorDangerAccent).Center().Cursor(ui.CursorPointer)
								if relink.Clicked() {
									a.relinkMissingFileAsync(activeMember.ID)
								}
								relink.Children(func() {
									ui.Text(c, "重新定位文件").FontSize(fs(11.5)).Bold().TextColor(ColorWhite)
								})
							})
						}

						// 标题（多图组同步写入全组成员）
						ui.Column(c).FillWidth().Gap(4).Children(func() {
							ui.Text(c, "标题").FontSize(fs(11)).Bold().TextColor(ColorTextMuted)
							tIn := ui.TextInput(c.Key("insp-title-"+group.Key), &a.inspTitleDraft).
								FontSize(fs(12.5)).Bold().FillWidth()
							a.inspTitleFocused = tIn.Focused()
							if tIn.Changed() {
								a.store.UpdateGroupTitle(cover.ID, a.inspTitleDraft)
							}
						})

						// 014：原地标为资产/原始资料一键切换 + 双向血缘跳转 + 工作台操作 + 收藏转存为资产
						a.renderInspectorTierAndRelationsCard(c, *group)
						a.renderInspectorWorkbenchActions(c, *group)
						a.renderInspectorSaveToAssetCard(c, *group)

						// 收藏夹条目或已有 AI 概要/状态的条目，在标题下方直接突出展示 AI 概要与规则产出；
						// 普通本地素材尚未生成过概要时放在「图中文字」下方，保持小窗口首屏紧凑。
						aiSumTop := groupAISummary(*group) != "" || func() bool {
							st, _, _ := groupAIStatusInfo(*group)
							return st != ""
						}() || model.IsCollectionGroup(*group)
						if aiSumTop {
							a.renderInspectorAISummaryCard(c, *group)
						}
						a.renderInspectorAIRuleOutputsCard(c, *group)

						// 帖子内容（X 帖子专属，已拍板 N1）/ 备注（非 X 帖子，多图组同步写入全组成员）
						if model.IsXPostGroup(*group) {
							post := model.ParseGroupPost(*group)
							ui.Column(c).FillWidth().Gap(4).Children(func() {
								ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
									ui.Text(c, "帖子内容").FontSize(fs(11)).Bold().TextColor(ColorTextMuted).Grow(1)
									copyText := strings.TrimSpace(post.Text)
									if copyText == "" {
										copyText = strings.TrimSpace(post.QuotedText)
									}
									if copyText == "" {
										copyText = a.inspNoteDraft
									}
									a.renderCopySmallBtn(c, "insp-post", copyText, "复制")
									editLbl := "编辑"
									if a.inspEditingPostNote {
										editLbl = "完成"
									}
									editBtn := ui.Box(c.Key("insp-post-edit")).Padding(3, 8).Radius(7).Background(ColorInputBg).Cursor(ui.CursorPointer)
									if editBtn.Clicked() {
										a.inspEditingPostNote = !a.inspEditingPostNote
									}
									editBtn.Children(func() {
										ui.Text(c, editLbl).FontSize(fs(10.5)).Bold().TextColor(ColorTextPrimary).NoWrap()
									})
								})
								if a.inspEditingPostNote {
									nIn := ui.TextArea(c.Key("insp-note-"+group.Key), &a.inspNoteDraft).
										Placeholder("为这条帖子补充备注…").FontSize(fs(12)).FillWidth().Height(120)
									a.inspNoteFocused = nIn.Focused()
									if nIn.Changed() {
										a.store.UpdateGroupNote(cover.ID, a.inspNoteDraft)
									}
								} else {
									a.inspNoteFocused = false
									userNote := model.ExtractGroupUserNote(*group)
									ui.Column(c).FillWidth().Padding(12).Gap(8).Radius(9).Background(ColorWhite).Border(1, ColorInputBorder).Children(func() {
										authorName := strings.TrimSpace(post.AuthorName)
										handleLabel := "x.com"
										if h := strings.TrimSpace(post.AuthorHandle); h != "" {
											handleLabel = "@" + h
										}
										ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
											if authorName != "" {
												ui.Text(c, authorName).FontSize(fs(12)).Bold().TextColor(ColorTextPrimary).NoWrap()
											}
											ui.Text(c, handleLabel).FontSize(fs(11)).TextColor(ColorTextMuted).NoWrap()
											if pa := strings.TrimSpace(post.PublishedAt); pa != "" {
												ui.Text(c, pa).FontSize(fs(10.5)).TextColor(ColorTextLight).NoWrap()
											}
										})
										bodyText := strings.TrimSpace(post.Text)
										quotedText := strings.TrimSpace(post.QuotedText)
										quotedAuthor := strings.TrimSpace(post.QuotedAuthor)
										if bodyText == "" && quotedText == "" && quotedAuthor == "" && userNote == "" {
											ui.Text(c, "暂无帖子正文").FontSize(fs(12)).TextColor(ColorTextLight)
										} else if bodyText != "" {
											ui.Text(c, bodyText).FontSize(fs(12)).LineHeight(1.45).Wrap().Selectable().TextColor(ColorTextPrimary)
										}
										if quotedText != "" || quotedAuthor != "" {
											ui.Row(c).FillWidth().Gap(8).Children(func() {
												ui.Box(c).Width(3).Shrink(0).Radius(1.5).Background(ColorAccent.Alpha(0.5))
												ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
													if quotedAuthor != "" {
														ui.Text(c, quotedAuthor).FontSize(fs(11)).Bold().TextColor(ColorTextSecondary).NoWrap()
													}
													if quotedText != "" {
														ui.Text(c, quotedText).FontSize(fs(11.5)).LineHeight(1.4).Wrap().TextColor(ColorTextSecondary)
													}
													if post.QuotedURL != "" && (strings.HasPrefix(post.QuotedURL, "http://") || strings.HasPrefix(post.QuotedURL, "https://")) {
														qLink := ui.Box(c.Key("insp-quoted-open")).Cursor(ui.CursorPointer)
														if qLink.Clicked() {
															_ = mygo.Shell.OpenExternal(post.QuotedURL)
														}
														qLink.Children(func() {
															ui.Text(c, "打开引用 ↗").FontSize(fs(10)).Bold().TextColor(ColorAccent).NoWrap()
														})
													}
												})
											})
										}
										if userNote != "" {
											ui.Box(c).FillWidth().Height(1).Background(ColorSidebarDivider)
											ui.Column(c).FillWidth().Gap(3).Children(func() {
												ui.Text(c, "备注").FontSize(fs(10.5)).Bold().TextColor(ColorTextMuted)
												ui.Text(c, userNote).FontSize(fs(11.5)).LineHeight(1.4).Wrap().Selectable().TextColor(ColorTextSecondary)
											})
										}
									})
								}
							})
						} else {
							ui.Column(c).FillWidth().Gap(4).Children(func() {
								ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
									ui.Text(c, "备注").FontSize(fs(11)).Bold().TextColor(ColorTextMuted).Grow(1)
									a.renderCopySmallBtn(c, "insp-note", a.inspNoteDraft, "复制")
								})
								nIn := ui.TextArea(c.Key("insp-note-"+group.Key), &a.inspNoteDraft).
									FontSize(fs(12)).FillWidth().Height(96)
								a.inspNoteFocused = nIn.Focused()
								if nIn.Changed() {
									a.store.UpdateGroupNote(cover.ID, a.inspNoteDraft)
								}
							})
						}

						// 标签增删（多图组同步写入全组成员）
						ui.Column(c).FillWidth().Gap(6).Children(func() {
							ui.Text(c, "标签").FontSize(fs(11)).Bold().TextColor(ColorTextMuted)
							if len(tags) > 0 {
								ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
									for _, tag := range tags {
										tag := tag
										ui.Row(c.Key("itag-"+group.Key+"-"+tag)).Padding(4, 8).Gap(4).AlignItems(ui.Center).
											Radius(11).Background(ColorTeal.Alpha(0.12)).Children(func() {
											ui.Text(c, "#"+tag).FontSize(fs(11)).Bold().TextColor(ColorTeal)
											rm := ui.Box(c.Key("itag-rm-" + group.Key + "-" + tag)).Cursor(ui.CursorPointer)
											if rm.Clicked() {
												a.store.RemoveTagFromGroup(cover.ID, tag)
												a.view.AfterRemoveTag(a.store, tag)
											}
											rm.Children(func() {
												ui.Text(c, "✕").FontSize(fs(9)).Bold().TextColor(ColorTeal.Alpha(0.75))
											})
										})
									}
								})
							}
							ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
								tagIn := ui.TextInput(c.Key("insp-newtag-"+group.Key), &a.inspTagDraft).
									Placeholder("添加标签后回车…").FontSize(fs(11.5)).Grow(1)
								if tagIn.Submitted() {
									a.store.AddTagToGroup(cover.ID, a.inspTagDraft)
									a.inspTagDraft = ""
								}
								addBtn := ui.Box(c.Key("insp-tag-add")).Padding(6, 10).Radius(7).Background(ColorWhite).
									Border(1, ColorInputBorder).Cursor(ui.CursorPointer)
								if addBtn.Clicked() {
									a.store.AddTagToGroup(cover.ID, a.inspTagDraft)
									a.inspTagDraft = ""
								}
								addBtn.Children(func() {
									ui.Text(c, "添加").FontSize(fs(11)).TextColor(ColorTextPrimary)
								})
							})
						})

						// 来源链接
						ui.Column(c).FillWidth().Gap(4).Children(func() {
							ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
								ui.Text(c, "来源链接").FontSize(fs(11)).Bold().TextColor(ColorTextMuted).Grow(1)
								if cover.SourceURL != "" {
									a.renderCopySmallBtn(c, "insp-url", cover.SourceURL, "复制")
									if strings.HasPrefix(cover.SourceURL, "http://") || strings.HasPrefix(cover.SourceURL, "https://") {
										openLink := ui.Box(c.Key("insp-open-url")).Cursor(ui.CursorPointer)
										if openLink.Clicked() {
											_ = mygo.Shell.OpenExternal(cover.SourceURL)
										}
										openLink.Children(func() {
											ui.Text(c, "打开 ↗").FontSize(fs(10.5)).Bold().TextColor(ColorTeal)
										})
									}
								}
							})
							uIn := ui.TextInput(c.Key("insp-url-"+group.Key), &a.inspURLDraft).
								Placeholder("可选，贴入来源网址…").FontSize(fs(11)).FillWidth()
							if uIn.Changed() {
								a.store.UpdateSourceURL(cover.ID, a.inspURLDraft)
							}
						})

						// 图中文字区块（单图照旧；多图组按「图 1 / 图 2…」分段展示全组识字结果）
						a.renderInspectorImageTextSection(c, *group)

						// 015 M1：生图 Prompt 元数据只读卡片（PNG 元数据或同名 .md）
						a.renderInspectorPromptCard(c, activeMember)

						if !aiSumTop {
							a.renderInspectorAISummaryCard(c, *group)
						}

						// 基本信息
						ui.Column(c).FillWidth().Gap(5).Children(func() {
							ui.Text(c, "信息").FontSize(fs(11)).Bold().TextColor(ColorTextMuted)
							ui.Column(c).FillWidth().Padding(10).Gap(5).Radius(8).Background(ColorWhite).Border(1, ColorInputBorder).Children(func() {
								renderMetaRow(c, "类型", cover.Kind.DisplayName())
								dimText := cardDimensionsText(activeMember)
								if isMulti {
									allImages := true
									for _, m := range group.Members {
										if m.Kind != model.AssetKindImage {
											allImages = false
											break
										}
									}
									if allImages {
										dimText = fmt.Sprintf("%d 张图 · %s", len(group.Members), dimText)
									} else {
										dimText = fmt.Sprintf("共 %d 项 · %s", len(group.Members), dimText)
									}
								}
								renderMetaRow(c, "尺寸", dimText)
								renderMetaRow(c, "大小", cardFileSizeText(activeMember))
								renderMetaRow(c, "保存时间", cover.CreatedAt.Format("01-02 15:04"))
							})
						})
					})
				})

				// 固定在检查器底部的操作区 / in_place 删除确认卡（与侧栏底栏一致），
				// 避免在 720 pt 默认窗高或 560 pt 最小窗高下被滚动区裁切。
				ui.Box(c).FillWidth().Height(1).Shrink(0).Background(ColorSidebarDivider)
				ui.Box(c).FillWidth().Padding(10, 14, 12, 14).Shrink(0).Children(func() {
					if pending := a.store.PendingInPlaceDelete; pendingMatchesGroup(pending, *group) {
						// in_place 删除的是用户自己的库内文件：先给明确提示，再让用户拍板
						ui.Column(c.Key("insp-del-confirm-card")).FillWidth().Gap(7).Padding(9).Radius(8).Background(ColorDangerBg).Border(1, ColorDangerBorder).Children(func() {
							confirmTitle := fmt.Sprintf("「%s」是库内原文件（%s）。", pending.Title, pending.RelPath)
							if len(pending.MemberIDs) > 1 {
								confirmTitle = fmt.Sprintf("这组内容含库内原文件「%s」（%s），共 %d 项。", pending.Title, pending.RelPath, len(pending.MemberIDs))
							}
							ui.Text(c, confirmTitle).FontSize(fs(11)).Bold().Wrap().TextColor(ColorDangerAccent)
							ui.Text(c, "确认后会移入废纸篓，可按 ⌘Z 撤回；取消则原文件不动。").
								FontSize(fs(10.5)).Wrap().TextColor(ColorTextMuted)
							ui.Row(c).FillWidth().Gap(8).Children(func() {
								confirm := ui.Box(c.Key("insp-del-confirm")).Grow(1).Padding(7, 8).Radius(7).Background(ColorDangerAccent).Center().Cursor(ui.CursorPointer)
								if confirm.Clicked() {
									a.confirmPendingInPlaceDelete()
								}
								confirm.Children(func() {
									ui.Text(c, "确认移入废纸篓").FontSize(fs(11)).Bold().TextColor(ColorWhite).NoWrap()
								})
								cancel := ui.Box(c.Key("insp-del-cancel")).Grow(1).Padding(7, 8).Radius(7).Background(ColorWhite).
									Border(1, ColorInputBorder).Center().Cursor(ui.CursorPointer)
								if cancel.Clicked() {
									a.store.CancelPendingInPlaceDelete()
									a.invalidateAll()
								}
								cancel.Children(func() {
									ui.Text(c, "取消").FontSize(fs(11)).TextColor(ColorTextPrimary).NoWrap()
								})
							})
						})
					} else {
						activePath := a.resolveItemFilePath(activeMember)
						hasPath := activePath != ""
						hasFileOnDisk := false
						if hasPath {
							if _, err := os.Stat(activePath); err == nil {
								hasFileOnDisk = true
							}
						}
						hasRef := hasPath || strings.TrimSpace(activeMember.SourceURL) != "" || strings.TrimSpace(activeMember.Title) != ""

						ui.Column(c).FillWidth().Gap(7).Children(func() {
							if hasPath || hasRef {
								ui.Row(c).FillWidth().Gap(6).Children(func() {
									if hasPath {
										pathCopied := a.copiedTag == "path-"+activeMember.ID && time.Now().Before(a.copiedUntil)
										pathLbl := "复制路径"
										pathFg := ColorTextPrimary
										if pathCopied {
											pathLbl = "✓ 已复制路径"
											pathFg = ColorTeal
										}
										cpPath := ui.Box(c.Key("insp-copy-path")).Grow(1).Padding(6, 7).Radius(7).Background(ColorWhite).
											Border(1, ColorInputBorder).Center().Cursor(ui.CursorPointer)
										if cpPath.Clicked() {
											a.copyItemFilePath(activeMember)
										}
										cpPath.Children(func() {
											ui.Text(c, pathLbl).FontSize(fs(10.5)).TextColor(pathFg).NoWrap()
										})
									}
									if hasRef {
										mdCopied := a.copiedTag == "md-"+activeMember.ID && time.Now().Before(a.copiedUntil)
										mdLbl := "复制 MD 链接"
										mdFg := ColorTextPrimary
										if mdCopied {
											mdLbl = "✓ 已复制 MD"
											mdFg = ColorTeal
										}
										cpMD := ui.Box(c.Key("insp-copy-md")).Grow(1).Padding(6, 7).Radius(7).Background(ColorWhite).
											Border(1, ColorInputBorder).Center().Cursor(ui.CursorPointer)
										if cpMD.Clicked() {
											a.copyItemMarkdownLink(activeMember)
										}
										cpMD.Children(func() {
											ui.Text(c, mdLbl).FontSize(fs(10.5)).TextColor(mdFg).NoWrap()
										})
									}
								})
							}
							ui.Row(c).FillWidth().Gap(8).Children(func() {
								if hasFileOnDisk {
									rev := ui.Box(c.Key("insp-reveal")).Grow(1).Padding(7, 8).Radius(7).Background(ColorWhite).
										Border(1, ColorInputBorder).Center().Cursor(ui.CursorPointer)
									if rev.Clicked() {
										a.revealItemInFinder(activeMember)
									}
									rev.Children(func() {
										ui.Text(c, "在访达显示").FontSize(fs(11)).TextColor(ColorTextPrimary).NoWrap()
									})
								}
								del := ui.Box(c.Key("insp-del")).Grow(1).Padding(7, 8).Radius(7).Background(ColorDangerBg).
									Border(1, ColorDangerBorder).Center().Cursor(ui.CursorPointer)
								if del.Clicked() {
									a.deleteSingleGroup(*group)
								}
								del.Children(func() {
									ui.Text(c, "删除").FontSize(fs(11)).Bold().TextColor(ColorDangerAccent).NoWrap()
								})
							})
						})
					}
				})
			})
		})
	})
}

func pendingMatchesGroup(pending *core.PendingInPlaceDelete, group model.ItemGroup) bool {
	if pending == nil {
		return false
	}
	if groupContainsItem(group, pending.ItemID) {
		return true
	}
	return slices.Contains(pending.MemberIDs, group.Cover.ID)
}

func (a *AppController) renderInspectorImageTextSection(c *ui.Context, group model.ItemGroup) {
	if len(group.Members) <= 1 {
		item := group.Cover
		if item.Kind != model.AssetKindImage {
			return
		}
		ui.Column(c).FillWidth().Gap(5).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Text(c, "图中文字").FontSize(fs(11)).Bold().TextColor(ColorTextMuted).Grow(1)
				if txt := item.OCR.ExtractedText(); txt != "" {
					a.renderCopySmallBtn(c, "insp-ocr", txt, "复制")
				}
			})
			switch item.OCR.Kind {
			case model.OCRStatusPending:
				ui.Box(c).FillWidth().Padding(9).Radius(8).Background(ColorWhite).Border(1, ColorInputBorder).Children(func() {
					ui.Text(c, "等待识别图中文字…").FontSize(fs(11.5)).Wrap().TextColor(ColorTextMuted)
				})
			case model.OCRStatusReady:
				ui.Box(c).FillWidth().Padding(9).Radius(8).Background(ColorWhite).Border(1, ColorInputBorder).Children(func() {
					ui.Text(c, item.OCR.Text).FontSize(fs(11.5)).LineHeight(1.4).Wrap().Selectable().TextColor(ColorTextSecondary)
				})
			case model.OCRStatusProcessing:
				ui.Box(c).FillWidth().Padding(9).Radius(8).Background(ColorWhite).Border(1, ColorInputBorder).Children(func() {
					ui.Text(c, "正在识别图中文字…").FontSize(fs(11.5)).Wrap().TextColor(ColorTextMuted)
				})
			case model.OCRStatusNoText:
				ui.Box(c).FillWidth().Padding(9).Radius(8).Background(ColorWhite.Alpha(0.75)).Children(func() {
					ui.Text(c, "图中未检测到文字").FontSize(fs(11.5)).Wrap().TextColor(ColorTextMuted)
				})
			case model.OCRStatusFailed:
				ui.Column(c).FillWidth().Padding(9).Gap(6).Radius(8).Background(ColorDangerBg).Border(1, ColorDangerBorder).Children(func() {
					errMsg := strings.TrimSpace(item.OCR.Error)
					if errMsg == "" {
						errMsg = "未知错误"
					}
					ui.Text(c, "识别失败："+errMsg).FontSize(fs(11.5)).Wrap().TextColor(ColorDangerAccent)
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, fmt.Sprintf("已尝试 %d 次，可点击重试。", max(1, item.OCR.Attempts))).
							FontSize(fs(10.5)).Wrap().TextColor(ColorTextMuted).Grow(1).MinWidth(0)
						retryBtn := ui.Box(c.Key("insp-ocr-retry")).Shrink(0).Padding(4, 10).Radius(6).
							Background(ColorWhite).Border(1, ColorDangerBorder).Center().Cursor(ui.CursorPointer)
						if retryBtn.Clicked() {
							a.retryItemOCR(item.ID)
						}
						retryBtn.Children(func() {
							ui.Text(c, "重试").FontSize(fs(10.5)).Bold().TextColor(ColorDangerAccent).NoWrap()
						})
					})
				})
			}
		})
		return
	}

	// 多图组：汇总全部图片成员的识字结果与失败项
	type imgEntry struct {
		num    int
		member model.AssetItem
	}
	var imgEntries []imgEntry
	var combinedParts []string
	hasProcessing := false
	hasPending := false
	hasFailed := false
	for _, m := range group.Members {
		if m.Kind != model.AssetKindImage {
			continue
		}
		num := len(imgEntries) + 1
		imgEntries = append(imgEntries, imgEntry{num: num, member: m})
		if txt := m.OCR.ExtractedText(); txt != "" {
			combinedParts = append(combinedParts, fmt.Sprintf("图 %d\n%s", num, txt))
		}
		switch m.OCR.Kind {
		case model.OCRStatusProcessing:
			hasProcessing = true
		case model.OCRStatusPending:
			hasPending = true
		case model.OCRStatusFailed:
			hasFailed = true
		}
	}
	if len(imgEntries) == 0 {
		return
	}
	combinedText := strings.Join(combinedParts, "\n\n")

	ui.Column(c).FillWidth().Gap(5).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Text(c, "图中文字").FontSize(fs(11)).Bold().TextColor(ColorTextMuted).Grow(1)
			if combinedText != "" {
				a.renderCopySmallBtn(c, "insp-ocr", combinedText, "复制")
			}
		})

		if len(combinedParts) == 0 && !hasFailed {
			msg := "图中未检测到文字"
			bg := ColorWhite.Alpha(0.75)
			hasBorder := false
			if hasProcessing {
				msg = "正在识别图中文字…"
				bg = ColorWhite
				hasBorder = true
			} else if hasPending {
				msg = "等待识别图中文字…"
				bg = ColorWhite
				hasBorder = true
			}
			box := ui.Box(c).FillWidth().Padding(9).Radius(8).Background(bg)
			if hasBorder {
				box.Border(1, ColorInputBorder)
			}
			box.Children(func() {
				ui.Text(c, msg).FontSize(fs(11.5)).Wrap().TextColor(ColorTextMuted)
			})
			return
		}

		for _, entry := range imgEntries {
			entry := entry
			if txt := entry.member.OCR.ExtractedText(); txt != "" {
				ui.Column(c.Key(fmt.Sprintf("insp-ocr-seg-%s", entry.member.ID))).FillWidth().Padding(9).Gap(4).Radius(8).
					Background(ColorWhite).Border(1, ColorInputBorder).Children(func() {
					ui.Text(c, fmt.Sprintf("图 %d", entry.num)).FontSize(fs(10.5)).Bold().TextColor(ColorTextMuted)
					ui.Text(c, txt).FontSize(fs(11.5)).LineHeight(1.4).Wrap().Selectable().TextColor(ColorTextSecondary)
				})
			} else if entry.member.OCR.Kind == model.OCRStatusFailed {
				ui.Column(c.Key(fmt.Sprintf("insp-ocr-fail-%s", entry.member.ID))).FillWidth().Padding(9).Gap(6).Radius(8).
					Background(ColorDangerBg).Border(1, ColorDangerBorder).Children(func() {
					errMsg := strings.TrimSpace(entry.member.OCR.Error)
					if errMsg == "" {
						errMsg = "未知错误"
					}
					ui.Text(c, fmt.Sprintf("图 %d 识别失败：%s", entry.num, errMsg)).FontSize(fs(11.5)).Wrap().TextColor(ColorDangerAccent)
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, fmt.Sprintf("已尝试 %d 次，可点击重试。", max(1, entry.member.OCR.Attempts))).
							FontSize(fs(10.5)).Wrap().TextColor(ColorTextMuted).Grow(1).MinWidth(0)
						retryBtn := ui.Box(c.Key("insp-ocr-retry-"+entry.member.ID)).Shrink(0).Padding(4, 10).Radius(6).
							Background(ColorWhite).Border(1, ColorDangerBorder).Center().Cursor(ui.CursorPointer)
						if retryBtn.Clicked() {
							a.retryItemOCR(entry.member.ID)
						}
						retryBtn.Children(func() {
							ui.Text(c, "重试").FontSize(fs(10.5)).Bold().TextColor(ColorDangerAccent).NoWrap()
						})
					})
				})
			}
		}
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
			ui.Text(c, "浏览器扩展请求连接 assetry").FontSize(fs(15)).Bold().TextColor(ColorTextPrimary)
			ui.Text(c, fmt.Sprintf("%s · %s", prompt.clientName, prompt.extensionID)).
				FontSize(fs(11)).NoWrap().TextColor(ColorTextMuted)
			ui.Text(c, "允许后可保存网页内容与同步书签，可随时在菜单「断开浏览器扩展连接」里关闭。").
				FontSize(fs(12)).LineHeight(1.45).Wrap().TextColor(ColorTextMuted)
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				allow := ui.Box(c.Key("bridge-pair-allow")).Grow(1).Padding(8, 10).Radius(8).
					Background(ColorTeal).Center().Cursor(ui.CursorPointer)
				if allow.Clicked() {
					a.resolveBridgePairing(true)
				}
				allow.Children(func() {
					ui.Text(c, "允许连接").FontSize(fs(12)).Bold().TextColor(ColorWhite).NoWrap()
				})
				deny := ui.Box(c.Key("bridge-pair-deny")).Grow(1).Padding(8, 10).Radius(8).
					Background(ColorWhite).Border(1, ColorInputBorder).Center().Cursor(ui.CursorPointer)
				if deny.Clicked() {
					a.resolveBridgePairing(false)
				}
				deny.Children(func() {
					ui.Text(c, "拒绝").FontSize(fs(12)).TextColor(ColorTextPrimary).NoWrap()
				})
			})
		})
	})
}

// renderInspectorAISummaryCard 在右侧检查器展示「AI 概要」：
// 仅保留紧凑图标按钮（悬停显示精简功能提示），无冗余引导文案；有概要或失败信息时直接呈现正文。
func (a *AppController) renderInspectorAISummaryCard(c *ui.Context, group model.ItemGroup) {
	cover := group.Cover
	aiSummary := groupAISummary(group)
	aiStatus, _, aiErr := groupAIStatusInfo(group)
	busy := aiStatus == "processing" || aiStatus == "pending"

	tip := "生成 AI 概要"
	if aiSummary != "" || aiStatus == "ready" || aiStatus == "failed" {
		tip = "重新生成 AI 概要"
	}
	if busy {
		tip = "正在生成 AI 概要"
	}

	ui.Column(c.Key("insp-aisum-card-" + group.Key)).FillWidth().Gap(5).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "AI 概要").FontSize(fs(11)).Bold().TextColor(ColorTextMuted).Grow(1)
			if aiSummary != "" {
				a.renderCopySmallBtn(c, "insp-aisum-"+group.Key, aiSummary, "复制")
			}
			iconFg := ColorTextPrimary
			if busy {
				iconFg = ColorAccent
			}
			regenBtn := ui.Box(c.Key("insp-aisum-regen-"+group.Key)).Size(24, 22).Radius(6).
				Background(ColorInputBg).Center().Shrink(0).Cursor(ui.CursorPointer).Tooltip(tip)
			if !busy && regenBtn.Clicked() {
				a.triggerGroupAISummary(cover.ID)
			}
			regenBtn.Children(func() {
				ui.Text(c, "↻").FontSize(fs(12)).Bold().TextColor(iconFg).NoWrap()
			})
		})

		if aiSummary != "" || (aiStatus == "failed" && aiErr != "") {
			ui.Column(c).FillWidth().Padding(10, 12).Gap(6).Radius(9).Background(ColorWhite).Border(1, ColorInputBorder).Children(func() {
				if aiSummary != "" {
					ui.Text(c, aiSummary).FontSize(fs(12)).LineHeight(1.48).Wrap().Selectable().TextColor(ColorTextPrimary)
				}
				if aiStatus == "failed" && aiErr != "" {
					ui.Text(c, aiErr).FontSize(fs(11)).Wrap().TextColor(ColorDangerText)
				}
			})
		}
	})
}

// renderInspectorAIRuleOutputsCard 在右侧检查器展示组卡中由自定义 AI 规则写回的持久化产出。
func (a *AppController) renderInspectorAIRuleOutputsCard(c *ui.Context, group model.ItemGroup) {
	outputs := groupAIOutputs(group)
	if len(outputs) == 0 {
		return
	}
	cover := group.Cover
	ui.Column(c.Key("insp-aioutputs-" + group.Key)).FillWidth().Gap(6).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "AI 规则产出").FontSize(fs(11)).Bold().TextColor(ColorTextMuted)
			ui.Box(c).Padding(1, 6).Radius(7).Background(ColorSoft).Shrink(0).Children(func() {
				ui.Text(c, fmt.Sprintf("%d 条", len(outputs))).FontSize(fs(9.5)).Bold().TextColor(ColorTextSecondary).NoWrap()
			})
		})
		for _, rec := range outputs {
			rec := rec
			name := strings.TrimSpace(rec.RuleName)
			if name == "" {
				name = rec.RuleID
			}
			ui.Column(c.Key("insp-ruleout-"+group.Key+"-"+rec.RuleID)).FillWidth().Padding(10, 12).Gap(6).
				Radius(9).Background(ColorWhite).Border(1, ColorInputBorder).Children(func() {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, name).FontSize(fs(11.5)).Bold().TextColor(ColorTextPrimary).SingleLine().Ellipsis("…")
					if strings.TrimSpace(rec.Model) != "" {
						ui.Box(c).Padding(1, 5).Radius(6).Background(ColorAccentSoft).Shrink(0).Children(func() {
							ui.Text(c, rec.Model).FontSize(fs(9.5)).TextColor(ColorAccent).SingleLine().Ellipsis("…")
						})
					}
					ui.Box(c).Grow(1).MinWidth(0)
					a.renderCopySmallBtn(c, "insp-ruleout-cp-"+rec.RuleID, rec.Text, "复制")
					delBtn := ui.Box(c.Key("insp-ruleout-del-"+group.Key+"-"+rec.RuleID)).Padding(2, 6).Radius(6).
						Background(ColorDangerBg).Shrink(0).Cursor(ui.CursorPointer)
					if delBtn.Clicked() {
						a.deleteGroupRuleOutput(cover.ID, rec.RuleID)
					}
					delBtn.Children(func() {
						ui.Text(c, "删除").FontSize(fs(10)).Bold().TextColor(ColorDangerText).NoWrap()
					})
				})
				ui.Text(c, rec.Text).FontSize(fs(12)).LineHeight(1.45).Wrap().Selectable().TextColor(ColorTextPrimary)
			})
		}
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
		ui.Text(c, lbl).FontSize(fs(10.5)).Bold().TextColor(fg)
	})
}

func renderMetaRow(c *ui.Context, label, value string) {
	ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(fs(11)).TextColor(ColorTextMuted).Grow(1)
		ui.Text(c, value).FontSize(fs(11)).Bold().TextColor(ColorTextPrimary)
	})
}

// MARK: - Quick Look 悬浮大图覆层 & 快捷记文字弹窗

func (a *AppController) renderQuickLookOverlay(c *ui.Context, group model.ItemGroup) {
	if len(group.Members) == 0 {
		return
	}
	if a.qlGroupKey != group.Key {
		a.qlGroupKey = group.Key
		a.qlGroupMemberIdx = 0
		for i, m := range group.Members {
			if m.ID == a.view.QuickLookItemID {
				a.qlGroupMemberIdx = i
				break
			}
		}
	}
	if a.qlGroupMemberIdx < 0 || a.qlGroupMemberIdx >= len(group.Members) {
		a.qlGroupMemberIdx = 0
	}

	groups := a.view.FilteredGroups(a.store)
	if len(groups) == 0 {
		groups = model.GroupItems(a.view.Items(a.store))
	}
	curGroupIdx := -1
	for i, g := range groups {
		if g.Key == group.Key {
			curGroupIdx = i
			break
		}
	}

	canPrev := a.qlGroupMemberIdx > 0 || curGroupIdx > 0
	canNext := a.qlGroupMemberIdx+1 < len(group.Members) || (curGroupIdx >= 0 && curGroupIdx+1 < len(groups))

	goPrev := func() {
		if a.qlGroupMemberIdx > 0 {
			a.qlGroupMemberIdx--
			return
		}
		if curGroupIdx > 0 {
			prev := groups[curGroupIdx-1]
			a.view.SelectedItemID = prev.Cover.ID
			a.view.QuickLookItemID = prev.Cover.ID
			a.qlGroupKey = prev.Key
			a.qlGroupMemberIdx = max(0, len(prev.Members)-1)
		}
	}
	goNext := func() {
		if a.qlGroupMemberIdx+1 < len(group.Members) {
			a.qlGroupMemberIdx++
			return
		}
		if curGroupIdx >= 0 && curGroupIdx+1 < len(groups) {
			next := groups[curGroupIdx+1]
			a.view.SelectedItemID = next.Cover.ID
			a.view.QuickLookItemID = next.Cover.ID
			a.qlGroupKey = next.Key
			a.qlGroupMemberIdx = 0
		}
	}

	if c.Shortcut(0, ui.KeyLeft) && canPrev {
		goPrev()
	}
	if c.Shortcut(0, ui.KeyRight) && canNext {
		goNext()
	}

	// 翻页后重新钳制，确保本帧展示的成员与索引一致
	if a.qlGroupKey != group.Key {
		if updated := a.view.QuickLookGroup(a.store); updated != nil && len(updated.Members) > 0 {
			group = *updated
		}
	}
	if a.qlGroupMemberIdx < 0 || a.qlGroupMemberIdx >= len(group.Members) {
		a.qlGroupMemberIdx = 0
	}
	item := group.Members[a.qlGroupMemberIdx]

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
				ui.Text(c, model.DisplayTitleForGroup(group)).FontSize(fs(14)).Bold().TextColor(ColorNotchWhite).Grow(1).NoWrap()
				if len(group.Members) > 1 {
					ui.Box(c).Padding(3, 8).Radius(10).Background(ColorNotchWhite.Alpha(0.14)).Shrink(0).Children(func() {
						ui.Text(c, fmt.Sprintf("%d/%d", a.qlGroupMemberIdx+1, len(group.Members))).
							FontSize(fs(11)).Bold().TextColor(ColorNotchWhite).NoWrap()
					})
				}
				ui.Text(c, fmt.Sprintf("%s · %s", cardDimensionsText(item), cardFileSizeText(item))).FontSize(fs(11)).TextColor(ColorNotchWhite.Alpha(0.6))

				cp := ui.Box(c.Key("ql-copy")).Padding(5, 10).Radius(12).Background(ColorNotchWhite.Alpha(0.14)).Cursor(ui.CursorPointer)
				if cp.Clicked() {
					a.copyPrimaryContent(item, "ql-"+item.ID)
				}
				cp.Children(func() {
					ui.Text(c, "复制内容").FontSize(fs(11.5)).Bold().TextColor(ColorNotchWhite)
				})

				cls := ui.Box(c.Key("ql-close")).Size(28, 28).Radius(14).Background(ColorNotchWhite.Alpha(0.14)).Center().Cursor(ui.CursorPointer)
				if cls.Clicked() {
					a.view.QuickLookItemID = ""
				}
				cls.Children(func() {
					ui.Text(c, "✕").FontSize(fs(12)).Bold().TextColor(ColorNotchWhite)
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

				if canPrev {
					prevBtn := ui.Box(c.Key("ql-prev")).Absolute().Left(14).Size(34, 34).Radius(17).
						Background(ui.RGBA(0, 0, 0, 0.55)).Center().Cursor(ui.CursorPointer)
					if prevBtn.Clicked() {
						goPrev()
					}
					prevBtn.Children(func() { ui.Text(c, "‹").FontSize(fs(18)).Bold().TextColor(ColorNotchWhite) })
				}
				if canNext {
					nextBtn := ui.Box(c.Key("ql-next")).Absolute().Right(14).Size(34, 34).Radius(17).
						Background(ui.RGBA(0, 0, 0, 0.55)).Center().Cursor(ui.CursorPointer)
					if nextBtn.Clicked() {
						goNext()
					}
					nextBtn.Children(func() { ui.Text(c, "›").FontSize(fs(18)).Bold().TextColor(ColorNotchWhite) })
				}
			})

			// 底部备注与图中文字摘要
			noteText := item.Note
			if noteText == "" {
				noteText = group.Cover.Note
			}
			if noteText != "" || item.OCR.ExtractedText() != "" {
				ui.Column(c).FillWidth().Padding(12, 18).Gap(5).Background(ColorQuickLookBg).Children(func() {
					if noteText != "" {
						ui.Text(c, noteText).FontSize(fs(12)).Wrap().MaxLines(3).TextColor(ColorNotchWhite.Alpha(0.9))
					}
					if ocr := item.OCR.ExtractedText(); ocr != "" {
						ui.Text(c, "图中文字："+ocr).FontSize(fs(11)).Wrap().MaxLines(2).TextColor(ColorNotchAccent)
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
			ui.Text(c, "记一条笔记或链接").FontSize(fs(15)).Bold().TextColor(ColorTextPrimary)
			ui.Text(c, "输入网址会自动存为链接，其他文字存为笔记。").
				FontSize(fs(12)).Wrap().TextColor(ColorTextMuted)

			ui.TextArea(c.Key("qn-area"), &a.quickNoteModalDraft).
				Placeholder("输入文字、摘录或网址…").FontSize(fs(12.5)).FillWidth().Height(140).AutoFocus()

			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				cancel := ui.Box(c.Key("qn-cancel")).Padding(7, 14).Radius(8).Background(ColorInputBg).Border(1, ColorInputBorder).Cursor(ui.CursorPointer)
				if cancel.Clicked() {
					a.isQuickNoteModalOpen = false
				}
				cancel.Children(func() { ui.Text(c, "取消").FontSize(fs(12)).TextColor(ColorTextPrimary) })

				save := ui.Box(c.Key("qn-save")).Padding(7, 14).Radius(8).Background(ColorTeal).Cursor(ui.CursorPointer)
				if save.Clicked() {
					if created := a.store.IngestTextOrURL(a.quickNoteModalDraft, false); created != nil {
						a.afterIngest(created, false)
						a.isQuickNoteModalOpen = false
						a.quickNoteModalDraft = ""
						a.invalidateAll()
						a.pumpAISummary()
					}
				}
				save.Children(func() { ui.Text(c, "保存").FontSize(fs(12)).Bold().TextColor(ColorWhite) })
			})
		})
	})
}
