package appui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"assetry/internal/core"
	"assetry/internal/core/model"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// MARK: - 侧栏「文件夹」区渲染

func mountRowIcon(m model.Mount) string {
	switch m.Kind {
	case model.MountKindSystemInbox:
		return "⬓"
	case model.MountKindLegacyLibrary:
		return "◫"
	}
	switch m.Template {
	case model.MountTemplateJournal:
		return "◷"
	case model.MountTemplateDocs:
		return "▤"
	default:
		return "◰"
	}
}

func mountCapabilityLabel(c model.MountCapability) string {
	switch c {
	case model.MountCapabilityReadOnly:
		return "只读保护"
	case model.MountCapabilityManagedTrash:
		return "仅废纸篓"
	default:
		return "可读写"
	}
}

func relationKindLabel(k model.RelationKind, asSource bool) string {
	switch k {
	case model.RelationDerivedFrom:
		if asSource {
			return "提炼自"
		}
		return "衍生笔记"
	case model.RelationPromotedFrom:
		if asSource {
			return "提升自"
		}
		return "已提升"
	case model.RelationSavedFrom:
		if asSource {
			return "转存自"
		}
		return "已转存"
	default:
		return "关联"
	}
}

// renderSidebarMountsSection 渲染 Hub 模式下侧栏的「文件夹」列表与「＋ 添加文件夹」按钮。
func (a *AppController) renderSidebarMountsSection(c *ui.Context) {
	mounts := a.store.VisibleMounts()
	ui.Column(c).FillWidth().Gap(3).Children(func() {
		ui.Row(c).FillWidth().Padding(0, 8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf("文件夹 (%d)", len(mounts))).FontSize(fs(10.5)).Bold().TextColor(ColorTextMuted).Grow(1)
			addMini := ui.Box(c.Key("srow-add-mount-mini")).Padding(1, 6).Radius(5).Cursor(ui.CursorPointer).Tooltip("添加本地文件夹")
			if addMini.Hovered() {
				addMini.Background(ColorSoft)
			}
			if addMini.Clicked() {
				a.openAddMountModal("")
			}
			addMini.Children(func() {
				ui.Text(c, "＋").FontSize(fs(11)).Bold().TextColor(ColorAccent)
			})
		})

		for _, m := range mounts {
			m := m
			a.renderSidebarMountRow(c, m)
		}

		addBtn := ui.Row(c.Key("srow-add-mount-btn")).FillWidth().Height(27).Padding(0, 8).Gap(6).AlignItems(ui.Center).
			Radius(7).Border(1, ColorLine).Background(ColorSurface).Cursor(ui.CursorPointer)
		if addBtn.Hovered() {
			addBtn.Background(ColorSoft)
		}
		if addBtn.Clicked() {
			a.openAddMountModal("")
		}
		addBtn.Children(func() {
			ui.Text(c, "＋").FontSize(fs(11.5)).Bold().TextColor(ColorAccent).Width(13)
			ui.Text(c, "添加文件夹").FontSize(fs(12)).Bold().TextColor(ColorInk).Grow(1).NoWrap()
		})
	})
}

func (a *AppController) renderSidebarMountRow(c *ui.Context, m model.Mount) {
	filter := model.SidebarFilter{Kind: model.FilterByMount, MountUID: m.UID}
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
	if m.State == model.MountStateOffline {
		textC = ColorWarnAccent
		iconC = ColorWarnAccent
	}

	row := ui.Row(c.Key("srow-mount-"+m.UID)).FillWidth().Height(27).Padding(0, 4, 0, 8).Gap(5).AlignItems(ui.Center).
		Radius(7).Background(bg).Cursor(ui.CursorPointer)
	if !selected && row.Hovered() {
		row.Background(ColorSoft)
	}
	if row.Clicked() {
		a.view.SetSidebarFilter(filter)
		a.view.SyncSelectionAfterReload(a.store)
	}
	row.Children(func() {
		ui.Text(c, mountRowIcon(m)).FontSize(fs(11)).TextColor(iconC).Width(13)
		t := ui.Text(c, m.DisplayName).FontSize(fs(12.5)).TextColor(textC).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		if selected {
			t.Bold()
		}
		if m.State == model.MountStateOffline {
			ui.Box(c).Padding(1, 4).Radius(4).Background(ColorWarnBg).Shrink(0).Children(func() {
				ui.Text(c, "离线").FontSize(fs(9)).Bold().TextColor(ColorWarnAccent).NoWrap()
			})
		} else if m.Capability == model.MountCapabilityReadOnly {
			ui.Box(c).Padding(1, 4).Radius(4).Background(ColorSoft).Shrink(0).Children(func() {
				ui.Text(c, "只读").FontSize(fs(9)).TextColor(ColorMuted).NoWrap()
			})
		} else {
			ui.Text(c, fmt.Sprintf("%d", a.view.MountItemCount(a.store, m.UID))).FontSize(fs(10.5)).TextColor(cntC).Shrink(0)
		}

		moreBtn := ui.Box(c.Key("srow-mount-cfg-"+m.UID)).Padding(2, 4).Radius(5).Shrink(0).Cursor(ui.CursorPointer).Tooltip("管理文件夹设置")
		if moreBtn.Hovered() {
			moreBtn.Background(ColorLine.Alpha(0.5))
		}
		if moreBtn.Clicked() {
			a.openManageMountModal(m)
		}
		moreBtn.Children(func() {
			ui.Text(c, "⋯").FontSize(fs(11)).TextColor(ColorMuted)
		})
	})
}

// MARK: - 顶栏「资产 / 原始资料 / 全部」分段切换条 & 单挂载离线横幅

func (a *AppController) renderHubTierScopeTabs(c *ui.Context) {
	if a.store == nil || !a.store.IsHubMode() {
		return
	}
	kind := a.view.SidebarFilter.Kind
	if kind != model.FilterAssets && kind != model.FilterSources && kind != model.FilterMaterials {
		return
	}
	tabs := []struct {
		key    string
		label  string
		filter model.SidebarFilter
	}{
		{"tier-assets", "资产", model.SidebarFilter{Kind: model.FilterAssets}},
		{"tier-sources", "原始资料", model.SidebarFilter{Kind: model.FilterSources}},
		{"tier-all", "全部", model.SidebarFilter{Kind: model.FilterMaterials}},
	}
	ui.Row(c.Key("hub-tier-tabs")).Padding(2).Gap(2).Radius(8).Background(ColorSoft).AlignItems(ui.Center).Shrink(0).Children(func() {
		for _, tab := range tabs {
			tab := tab
			active := a.view.SidebarFilter == tab.filter
			bg := ui.Transparent
			fg := ColorTextMuted
			if active {
				bg = ColorSurface
				fg = ColorInk
			}
			btn := ui.Box(c.Key(tab.key)).Padding(4, 9).Radius(6).Background(bg).Cursor(ui.CursorPointer)
			if btn.Clicked() {
				a.view.SetSidebarFilter(tab.filter)
				a.view.SyncSelectionAfterReload(a.store)
			}
			btn.Children(func() {
				txt := ui.Text(c, tab.label).FontSize(fs(11.5)).TextColor(fg).NoWrap()
				if active {
					txt.Bold()
				}
			})
		}
	})
}

// renderActiveMountOfflineBanner 当用户正在浏览某个处于 offline 状态的挂载文件夹时，在主窗顶部展示非阻塞离线提示条。
func (a *AppController) renderActiveMountOfflineBanner(c *ui.Context) {
	if a.store == nil || !a.store.IsHubMode() || a.view.SidebarFilter.Kind != model.FilterByMount {
		return
	}
	m, ok := a.store.MountByUID(a.view.SidebarFilter.MountUID)
	if !ok || m.State != model.MountStateOffline {
		return
	}
	ui.Row(c.Key("mount-offline-banner")).FillWidth().Padding(9, 16).Gap(10).AlignItems(ui.Center).
		Background(ColorWarnBg).Border(1, ColorWarnBorder).Children(func() {
		ui.Box(c).Size(8, 8).Radius(4).Shrink(0).Background(ColorWarnAccent)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, fmt.Sprintf("文件夹「%s」当前离线（其他文件夹不受影响）", m.DisplayName)).
				FontSize(fs(12)).Bold().TextColor(ColorInk).SingleLine().Ellipsis("…")
			ui.Text(c, fmt.Sprintf("路径：%s · 已索引条目以只读状态保留，绝不标缺失或清空。", m.RootPath)).
				FontSize(fs(11)).TextColor(ColorTextMuted).SingleLine().Ellipsis("…")
		})
		retryBtn := ui.Box(c.Key("mount-offline-retry")).Shrink(0).Padding(5, 11).Radius(7).
			Background(ColorWhite).Border(1, ColorLine).Cursor(ui.CursorPointer)
		if retryBtn.Clicked() {
			a.store.RefreshMountOnlineStates()
			if updated, ok := a.store.MountByUID(m.UID); ok && updated.State == model.MountStateOnline {
				a.view.MainBannerToast = fmt.Sprintf("文件夹「%s」已重新在线", updated.DisplayName)
				a.scanSingleMountAsync(updated.UID)
			} else {
				a.view.MainBannerToast = fmt.Sprintf("仍未检测到「%s」，请确认外接盘已连接或重新指定位置", m.DisplayName)
			}
			a.invalidateAll()
		}
		retryBtn.Children(func() {
			ui.Text(c, "重新检测").FontSize(fs(11)).Bold().TextColor(ColorInk).NoWrap()
		})

		relocBtn := ui.Box(c.Key("mount-offline-relocate")).Shrink(0).Padding(5, 11).Radius(7).
			Background(ColorAccent).Cursor(ui.CursorPointer)
		if relocBtn.Clicked() {
			a.pickRelocateMountFolderAsync(m.UID)
		}
		relocBtn.Children(func() {
			ui.Text(c, "重新指定位置…").FontSize(fs(11)).Bold().TextColor(ColorAccentText).NoWrap()
		})
	})
}

// MARK: - 添加文件夹弹窗 & 管理文件夹弹窗

func (a *AppController) openAddMountModal(initialPath string) {
	a.isAddMountModalOpen = true
	a.addMountPathDraft = strings.TrimSpace(initialPath)
	if a.addMountPathDraft != "" {
		a.addMountNameDraft = filepath.Base(a.addMountPathDraft)
	} else {
		a.addMountNameDraft = ""
	}
	a.addMountTierDraft = model.MountDefaultTierAsset
	a.addMountTemplateDraft = model.MountTemplateGallery
	a.addMountCapDraft = model.MountCapabilityReadWrite
	a.addMountErrText = ""
	a.invalidateAll()
}

func (a *AppController) openManageMountModal(m model.Mount) {
	a.manageMountUID = m.UID
	a.manageMountNameDraft = m.DisplayName
	a.manageMountErrText = ""
	a.invalidateAll()
}

func (a *AppController) renderAddMountModal(c *ui.Context) {
	ui.Column(c.Key("add-mount-overlay")).Fill().Center().Padding(24).Background(ui.RGBA(0, 0, 0, 0.30)).Children(func() {
		ui.Column(c.Key("add-mount-card")).Width(480).Padding(20).Gap(12).Radius(14).
			Background(ColorWhite).Border(1, ColorInputBorder).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Text(c, "添加本地文件夹").FontSize(fs(15)).Bold().TextColor(ColorInk).Grow(1)
				closeBtn := ui.Box(c.Key("add-mount-close")).Padding(4, 8).Radius(6).Cursor(ui.CursorPointer)
				if closeBtn.Clicked() {
					a.isAddMountModalOpen = false
				}
				closeBtn.Children(func() {
					ui.Text(c, "✕").FontSize(fs(12)).TextColor(ColorMuted)
				})
			})
			ui.Text(c, "直接挂载本机任意文件夹，绝不在目标目录内写入 .assetry 或额外配置文件。").
				FontSize(fs(11.5)).Wrap().TextColor(ColorTextMuted)

			// 文件夹路径选择
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, "文件夹路径").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary)
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.TextInput(c.Key("add-mount-path-in"), &a.addMountPathDraft).
						Placeholder("选择或粘贴本地文件夹路径…").FontSize(fs(12)).Grow(1).MinWidth(0)
					pickBtn := ui.Box(c.Key("add-mount-pick-dir")).Shrink(0).Padding(7, 12).Radius(8).
						Background(ColorSoft).Border(1, ColorLine).Cursor(ui.CursorPointer)
					if pickBtn.Clicked() {
						a.pickAddMountFolderAsync()
					}
					pickBtn.Children(func() {
						ui.Text(c, "选择目录…").FontSize(fs(11.5)).Bold().TextColor(ColorInk).NoWrap()
					})
				})
			})

			// 展示名
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, "侧栏显示名称（可选，留空取目录名）").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary)
				ui.TextInput(c.Key("add-mount-name-in"), &a.addMountNameDraft).
					Placeholder("如：日记库 / 科研资料 / 设计参考").FontSize(fs(12)).FillWidth()
			})

			// 默认归属
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Text(c, "默认归属（单条文件随时可原地切换）").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary)
				ui.Row(c).FillWidth().Gap(6).Children(func() {
					tiers := []struct {
						val  model.MountDefaultTier
						desc string
					}{
						{model.MountDefaultTierAsset, "资产"},
						{model.MountDefaultTierSource, "原始资料"},
						{model.MountDefaultTierMixed, "混合工作区"},
					}
					for _, t := range tiers {
						t := t
						active := a.addMountTierDraft == t.val
						bg := ColorSurface
						bdr := ColorLine
						fg := ColorTextSecondary
						if active {
							bg = ColorAccentSoft
							bdr = ColorAccent
							fg = ColorAccent
						}
						btn := ui.Box(c.Key("add-mount-tier-"+string(t.val))).Grow(1).Padding(6, 8).Radius(8).
							Background(bg).Border(1, bdr).Center().Cursor(ui.CursorPointer)
						if btn.Clicked() {
							a.addMountTierDraft = t.val
						}
						btn.Children(func() {
							ui.Text(c, t.desc).FontSize(fs(11.5)).Bold().TextColor(fg).NoWrap()
						})
					}
				})
			})

			// 工作台模板
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Text(c, "工作台模板").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary)
				ui.Row(c).FillWidth().Gap(6).Children(func() {
					tmpls := []model.MountTemplate{model.MountTemplateGallery, model.MountTemplateJournal, model.MountTemplateDocs}
					for _, tmpl := range tmpls {
						tmpl := tmpl
						active := a.addMountTemplateDraft == tmpl
						bg := ColorSurface
						bdr := ColorLine
						fg := ColorTextSecondary
						if active {
							bg = ColorAccentSoft
							bdr = ColorAccent
							fg = ColorAccent
						}
						btn := ui.Box(c.Key("add-mount-tmpl-"+string(tmpl))).Grow(1).Padding(6, 8).Radius(8).
							Background(bg).Border(1, bdr).Center().Cursor(ui.CursorPointer)
						if btn.Clicked() {
							a.addMountTemplateDraft = tmpl
						}
						btn.Children(func() {
							ui.Text(c, tmpl.DisplayName()).FontSize(fs(11.5)).Bold().TextColor(fg).NoWrap()
						})
					}
				})
			})

			// 操作权限
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Text(c, "权限保护").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary)
				ui.Row(c).FillWidth().Gap(6).Children(func() {
					caps := []model.MountCapability{model.MountCapabilityReadWrite, model.MountCapabilityManagedTrash, model.MountCapabilityReadOnly}
					for _, capOpt := range caps {
						capOpt := capOpt
						active := a.addMountCapDraft == capOpt
						bg := ColorSurface
						bdr := ColorLine
						fg := ColorTextSecondary
						if active {
							bg = ColorAccentSoft
							bdr = ColorAccent
							fg = ColorAccent
						}
						btn := ui.Box(c.Key("add-mount-cap-"+string(capOpt))).Grow(1).Padding(6, 8).Radius(8).
							Background(bg).Border(1, bdr).Center().Cursor(ui.CursorPointer)
						if btn.Clicked() {
							a.addMountCapDraft = capOpt
						}
						btn.Children(func() {
							ui.Text(c, mountCapabilityLabel(capOpt)).FontSize(fs(11.5)).Bold().TextColor(fg).NoWrap()
						})
					}
				})
			})

			if a.addMountErrText != "" {
				ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Background(ColorDangerBg).Border(1, ColorDangerBorder).Children(func() {
					ui.Text(c, a.addMountErrText).FontSize(fs(11.5)).Wrap().TextColor(ColorDangerAccent)
				})
			}

			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				cancelBtn := ui.Box(c.Key("add-mount-cancel")).Padding(7, 14).Radius(8).
					Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
				if cancelBtn.Clicked() {
					a.isAddMountModalOpen = false
				}
				cancelBtn.Children(func() {
					ui.Text(c, "取消").FontSize(fs(12)).TextColor(ColorTextPrimary).NoWrap()
				})

				okBtn := ui.Box(c.Key("add-mount-confirm")).Padding(7, 16).Radius(8).
					Background(ColorAccent).Cursor(ui.CursorPointer)
				if okBtn.Clicked() {
					a.confirmAddMount()
				}
				okBtn.Children(func() {
					ui.Text(c, "添加并扫描").FontSize(fs(12)).Bold().TextColor(ColorAccentText).NoWrap()
				})
			})
		})
	})
}

func (a *AppController) confirmAddMount() {
	if a.store == nil {
		return
	}
	rawPath := strings.TrimSpace(a.addMountPathDraft)
	if rawPath == "" {
		a.addMountErrText = "请先选择一个本地文件夹"
		return
	}
	m, err := a.store.AddMount(rawPath, core.AddMountOptions{
		DisplayName: strings.TrimSpace(a.addMountNameDraft),
		DefaultTier: a.addMountTierDraft,
		Template:    a.addMountTemplateDraft,
		Capability:  a.addMountCapDraft,
	})
	if err != nil {
		a.addMountErrText = err.Error()
		return
	}
	a.isAddMountModalOpen = false
	a.addMountErrText = ""
	a.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterByMount, MountUID: m.UID}
	a.view.MainBannerToast = fmt.Sprintf("已添加文件夹「%s」，正在后台扫描…", m.DisplayName)
	a.view.SyncSelectionAfterReload(a.store)
	a.invalidateAll()
	a.scanSingleMountAsync(m.UID)
}

func (a *AppController) renderManageMountModal(c *ui.Context) {
	if a.manageMountUID == "" || a.store == nil {
		return
	}
	m, ok := a.store.MountByUID(a.manageMountUID)
	if !ok {
		a.manageMountUID = ""
		return
	}
	isSystem := m.Kind == model.MountKindSystemInbox || m.Kind == model.MountKindSystemCollections

	ui.Column(c.Key("manage-mount-overlay")).Fill().Center().Padding(24).Background(ui.RGBA(0, 0, 0, 0.30)).Children(func() {
		ui.Column(c.Key("manage-mount-card")).Width(470).Padding(20).Gap(12).Radius(14).
			Background(ColorWhite).Border(1, ColorInputBorder).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Text(c, "文件夹设置 · "+m.DisplayName).FontSize(fs(14.5)).Bold().TextColor(ColorInk).Grow(1).SingleLine().Ellipsis("…")
				closeBtn := ui.Box(c.Key("manage-mount-close")).Padding(4, 8).Radius(6).Cursor(ui.CursorPointer)
				if closeBtn.Clicked() {
					a.manageMountUID = ""
				}
				closeBtn.Children(func() {
					ui.Text(c, "✕").FontSize(fs(12)).TextColor(ColorMuted)
				})
			})

			ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Background(ColorPaper).Border(1, ColorLine).Children(func() {
				ui.Text(c, m.RootPath).FontSize(fs(11)).Wrap().Selectable().TextColor(ColorTextMuted)
			})

			// 展示名修改
			if !isSystem {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.TextInput(c.Key("manage-mount-name-in"), &a.manageMountNameDraft).
						Placeholder("文件夹显示名").FontSize(fs(12)).Grow(1).MinWidth(0)
					saveNameBtn := ui.Box(c.Key("manage-mount-name-save")).Shrink(0).Padding(6, 12).Radius(8).
						Background(ColorSoft).Border(1, ColorLine).Cursor(ui.CursorPointer)
					if saveNameBtn.Clicked() {
						if err := a.store.RenameMount(m.UID, a.manageMountNameDraft); err != nil {
							a.manageMountErrText = err.Error()
						} else {
							a.manageMountErrText = ""
							a.view.MainBannerToast = "已更新文件夹名称"
						}
					}
					saveNameBtn.Children(func() {
						ui.Text(c, "保存名称").FontSize(fs(11.5)).Bold().TextColor(ColorInk).NoWrap()
					})
				})
			}

			// 默认归属切换
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Text(c, "默认归属（只影响未手动锁定的条目）").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary)
				ui.Row(c).FillWidth().Gap(6).Children(func() {
					for _, tier := range []model.MountDefaultTier{model.MountDefaultTierAsset, model.MountDefaultTierSource, model.MountDefaultTierMixed} {
						tier := tier
						active := m.DefaultTier == tier
						bg := ColorSurface
						bdr := ColorLine
						fg := ColorTextSecondary
						if active {
							bg = ColorAccentSoft
							bdr = ColorAccent
							fg = ColorAccent
						}
						btn := ui.Box(c.Key("manage-tier-"+string(tier))).Grow(1).Padding(6, 8).Radius(8).
							Background(bg).Border(1, bdr).Center().Cursor(ui.CursorPointer)
						if btn.Clicked() && !active {
							if err := a.store.UpdateMountDefaultTier(m.UID, tier); err != nil {
								a.manageMountErrText = err.Error()
							} else {
								a.manageMountErrText = ""
								a.view.MainBannerToast = fmt.Sprintf("「%s」默认归属已切为「%s」", m.DisplayName, tier.DisplayName())
							}
						}
						btn.Children(func() {
							ui.Text(c, tier.DisplayName()).FontSize(fs(11.5)).Bold().TextColor(fg).NoWrap()
						})
					}
				})
			})

			// 工作台模板切换
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Text(c, "工作台模板").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary)
				ui.Row(c).FillWidth().Gap(6).Children(func() {
					for _, tmpl := range []model.MountTemplate{model.MountTemplateGallery, model.MountTemplateJournal, model.MountTemplateDocs} {
						tmpl := tmpl
						active := m.Template == tmpl
						bg := ColorSurface
						bdr := ColorLine
						fg := ColorTextSecondary
						if active {
							bg = ColorAccentSoft
							bdr = ColorAccent
							fg = ColorAccent
						}
						btn := ui.Box(c.Key("manage-tmpl-"+string(tmpl))).Grow(1).Padding(6, 8).Radius(8).
							Background(bg).Border(1, bdr).Center().Cursor(ui.CursorPointer)
						if btn.Clicked() && !active {
							if err := a.store.UpdateMountTemplate(m.UID, tmpl); err != nil {
								a.manageMountErrText = err.Error()
							} else {
								a.manageMountErrText = ""
								a.view.MainBannerToast = fmt.Sprintf("「%s」模板已切为「%s」", m.DisplayName, tmpl.DisplayName())
							}
						}
						btn.Children(func() {
							ui.Text(c, tmpl.DisplayName()).FontSize(fs(11.5)).Bold().TextColor(fg).NoWrap()
						})
					}
				})
			})

			// 权限切换
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Text(c, "读写权限").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary)
				ui.Row(c).FillWidth().Gap(6).Children(func() {
					for _, capOpt := range []model.MountCapability{model.MountCapabilityReadWrite, model.MountCapabilityManagedTrash, model.MountCapabilityReadOnly} {
						capOpt := capOpt
						active := m.Capability == capOpt
						bg := ColorSurface
						bdr := ColorLine
						fg := ColorTextSecondary
						if active {
							bg = ColorAccentSoft
							bdr = ColorAccent
							fg = ColorAccent
						}
						btn := ui.Box(c.Key("manage-cap-"+string(capOpt))).Grow(1).Padding(6, 8).Radius(8).
							Background(bg).Border(1, bdr).Center().Cursor(ui.CursorPointer)
						if btn.Clicked() && !active {
							if err := a.store.UpdateMountCapability(m.UID, capOpt); err != nil {
								a.manageMountErrText = err.Error()
							} else {
								a.manageMountErrText = ""
								a.view.MainBannerToast = fmt.Sprintf("「%s」权限已切为「%s」", m.DisplayName, mountCapabilityLabel(capOpt))
							}
						}
						btn.Children(func() {
							ui.Text(c, mountCapabilityLabel(capOpt)).FontSize(fs(11.5)).Bold().TextColor(fg).NoWrap()
						})
					}
				})
			})

			if a.manageMountErrText != "" {
				ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Background(ColorDangerBg).Border(1, ColorDangerBorder).Children(func() {
					ui.Text(c, a.manageMountErrText).FontSize(fs(11.5)).Wrap().TextColor(ColorDangerAccent)
				})
			}

			ui.Box(c).FillWidth().Height(1).Background(ColorLine)
			ui.Row(c).FillWidth().Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
				rescanBtn := ui.Box(c.Key("manage-mount-rescan")).Padding(6, 11).Radius(7).
					Background(ColorSoft).Border(1, ColorLine).Cursor(ui.CursorPointer)
				if rescanBtn.Clicked() {
					a.manageMountUID = ""
					a.view.MainBannerToast = fmt.Sprintf("正在重新扫描「%s」…", m.DisplayName)
					a.scanSingleMountAsync(m.UID)
				}
				rescanBtn.Children(func() {
					ui.Text(c, "手动刷新").FontSize(fs(11.5)).Bold().TextColor(ColorInk).NoWrap()
				})

				revealBtn := ui.Box(c.Key("manage-mount-finder")).Padding(6, 11).Radius(7).
					Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
				if revealBtn.Clicked() {
					mygo.Shell.ShowItemInFolder(m.RootPath)
				}
				revealBtn.Children(func() {
					ui.Text(c, "在访达显示").FontSize(fs(11.5)).TextColor(ColorInk).NoWrap()
				})

				if !isSystem {
					relocBtn := ui.Box(c.Key("manage-mount-relocate")).Padding(6, 11).Radius(7).
						Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
					if relocBtn.Clicked() {
						uid := m.UID
						a.manageMountUID = ""
						a.pickRelocateMountFolderAsync(uid)
					}
					relocBtn.Children(func() {
						ui.Text(c, "重新指定位置…").FontSize(fs(11.5)).TextColor(ColorInk).NoWrap()
					})

					rmBtn := ui.Box(c.Key("manage-mount-remove")).Padding(6, 11).Radius(7).
						Background(ColorDangerBg).Border(1, ColorDangerBorder).Cursor(ui.CursorPointer)
					if rmBtn.Clicked() {
						if err := a.store.RemoveMount(m.UID); err != nil {
							a.manageMountErrText = err.Error()
						} else {
							a.manageMountUID = ""
							if a.view.SidebarFilter.Kind == model.FilterByMount && strings.EqualFold(a.view.SidebarFilter.MountUID, m.UID) {
								a.view.SidebarFilter = a.view.DefaultHomeFilter(a.store)
							}
							a.view.SyncSelectionAfterReload(a.store)
							a.view.MainBannerToast = fmt.Sprintf("已移除文件夹「%s」（原磁盘文件未被改动）", m.DisplayName)
							a.invalidateAll()
						}
					}
					rmBtn.Children(func() {
						ui.Text(c, "移出文件夹").FontSize(fs(11.5)).Bold().TextColor(ColorDangerAccent).NoWrap()
					})
				}
			})
		})
	})
}

// MARK: - 检查器：单条原地标为资产/原始资料 + 双向血缘卡片

func (a *AppController) renderInspectorTierAndRelationsCard(c *ui.Context, group model.ItemGroup) {
	if a.store == nil || !a.store.IsHubMode() {
		return
	}
	cover := group.Cover
	// 1. 内容阶段一键切换（仅挂载空间条目；收藏夹条目由 M5 提供「转存为资产」）
	if cover.Space != model.ItemSpaceCollection && !model.IsCollectionGroup(group) {
		mountName := ""
		mountReadOnly := false
		if m, ok := a.store.MountForItem(cover); ok {
			mountName = m.DisplayName
			mountReadOnly = !m.Capability.CanWrite() || m.State != model.MountStateOnline
		}

		ui.Column(c.Key("insp-tier-section")).FillWidth().Gap(5).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, "内容阶段").FontSize(fs(11)).Bold().TextColor(ColorTextMuted).Grow(1)
				if mountName != "" {
					ui.Text(c, mountName).FontSize(fs(10.5)).TextColor(ColorTextLight).SingleLine().Ellipsis("…")
				}
				if cover.TierLocked {
					ui.Box(c).Padding(1, 5).Radius(4).Background(ColorSoft).Shrink(0).Children(func() {
						ui.Text(c, "已锁定").FontSize(fs(9.5)).TextColor(ColorMuted).NoWrap()
					})
				}
			})

			ui.Row(c).FillWidth().Gap(6).Children(func() {
				isAsset := cover.AssetTier == model.AssetTierAsset
				assetBg, assetBdr, assetFg := ColorSurface, ColorLine, ColorTextSecondary
				if isAsset {
					assetBg, assetBdr, assetFg = ColorAccentSoft, ColorAccent, ColorAccent
				}
				assetBtn := ui.Box(c.Key("insp-set-tier-asset")).Grow(1).Padding(6, 8).Radius(8).
					Background(assetBg).Border(1, assetBdr).Center().Cursor(ui.CursorPointer)
				if assetBtn.Clicked() && !isAsset && !mountReadOnly {
					a.setGroupAssetTier(group, model.AssetTierAsset)
				}
				assetBtn.Children(func() {
					ui.Text(c, "✦ 正式资产").FontSize(fs(11.5)).Bold().TextColor(assetFg).NoWrap()
				})

				isSource := cover.AssetTier == model.AssetTierSource
				srcBg, srcBdr, srcFg := ColorSurface, ColorLine, ColorTextSecondary
				if isSource {
					srcBg, srcBdr, srcFg = ColorActiveRow, ColorInk, ColorInk
				}
				srcBtn := ui.Box(c.Key("insp-set-tier-source")).Grow(1).Padding(6, 8).Radius(8).
					Background(srcBg).Border(1, srcBdr).Center().Cursor(ui.CursorPointer)
				if srcBtn.Clicked() && !isSource && !mountReadOnly {
					a.setGroupAssetTier(group, model.AssetTierSource)
				}
				srcBtn.Children(func() {
					ui.Text(c, "◌ 原始资料").FontSize(fs(11.5)).Bold().TextColor(srcFg).NoWrap()
				})
			})
		})
	}

	// 2. 双向血缘卡片（汇总整组全部成员的来源资料 / 衍生资产，避免非封面成员的血缘被遗漏）
	sources, derived := a.groupRelations(group)
	if len(sources) == 0 && len(derived) == 0 {
		return
	}
	ui.Column(c.Key("insp-relations-section")).FillWidth().Gap(6).Children(func() {
		ui.Text(c, "血缘关联").FontSize(fs(11)).Bold().TextColor(ColorTextMuted)
		ui.Column(c).FillWidth().Padding(10).Gap(8).Radius(8).Background(ColorWhite).Border(1, ColorInputBorder).Children(func() {
			if len(sources) > 0 {
				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, fmt.Sprintf("来源资料 (%d)", len(sources))).FontSize(fs(10.5)).Bold().TextColor(ColorTextMuted)
					for _, rel := range sources {
						rel := rel
						a.renderRelationJumpRow(c, "rel-src-"+rel.ToUID+"-"+string(rel.Kind), rel.ToUID, relationKindLabel(rel.Kind, true))
					}
				})
			}
			if len(sources) > 0 && len(derived) > 0 {
				ui.Box(c).FillWidth().Height(1).Background(ColorSidebarDivider)
			}
			if len(derived) > 0 {
				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, fmt.Sprintf("已衍生资产 (%d)", len(derived))).FontSize(fs(10.5)).Bold().TextColor(ColorTextMuted)
					for _, rel := range derived {
						rel := rel
						a.renderRelationJumpRow(c, "rel-drv-"+rel.FromUID+"-"+string(rel.Kind), rel.FromUID, relationKindLabel(rel.Kind, false))
					}
				})
			}
		})
	})
}

func (a *AppController) groupRelations(group model.ItemGroup) (sources []model.ItemRelation, derived []model.ItemRelation) {
	if a.store == nil {
		return nil, nil
	}
	seenSrc := make(map[string]bool)
	seenDrv := make(map[string]bool)
	for _, m := range group.Members {
		if m.UID == "" {
			continue
		}
		srcs, drvs, err := a.store.RelationsForUID(m.UID)
		if err != nil {
			continue
		}
		for _, r := range srcs {
			key := r.FromUID + "|" + r.ToUID + "|" + string(r.Kind)
			if !seenSrc[key] {
				seenSrc[key] = true
				sources = append(sources, r)
			}
		}
		for _, r := range drvs {
			key := r.FromUID + "|" + r.ToUID + "|" + string(r.Kind)
			if !seenDrv[key] {
				seenDrv[key] = true
				derived = append(derived, r)
			}
		}
	}
	return sources, derived
}

func (a *AppController) groupSavedAssetUIDs(group model.ItemGroup) []string {
	if a.store == nil {
		return nil
	}
	var out []string
	seen := make(map[string]bool)
	for _, m := range group.Members {
		if m.UID == "" {
			continue
		}
		uids, err := a.store.SavedAssetUIDsForSource(m.UID)
		if err != nil {
			continue
		}
		for _, u := range uids {
			if !seen[u] {
				seen[u] = true
				out = append(out, u)
			}
		}
	}
	return out
}

func (a *AppController) renderRelationJumpRow(c *ui.Context, key, targetUID, kindLabel string) {
	target, found := a.store.ItemByUID(targetUID)
	title := "（条目已移除）"
	if found {
		title = target.Title
		if title == "" {
			title = target.UID
		}
	}
	row := ui.Row(c.Key(key)).FillWidth().Padding(5, 8).Gap(6).AlignItems(ui.Center).
		Radius(6).Background(ColorPaper).Cursor(ui.CursorPointer)
	if found && row.Hovered() {
		row.Background(ColorAccentSoft.Alpha(0.75))
	}
	if found && row.Clicked() {
		a.jumpToItemByUID(targetUID)
	}
	row.Children(func() {
		ui.Box(c).Padding(1, 5).Radius(4).Background(ColorSurface).Shrink(0).Children(func() {
			ui.Text(c, kindLabel).FontSize(fs(9.5)).Bold().TextColor(ColorAccent).NoWrap()
		})
		ui.Text(c, title).FontSize(fs(11.5)).TextColor(ColorInk).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		if found {
			ui.Text(c, "→").FontSize(fs(11)).TextColor(ColorMuted).Shrink(0)
		}
	})
}

func (a *AppController) setGroupAssetTier(group model.ItemGroup, tier model.AssetTier) {
	if a.store == nil {
		return
	}
	ids := groupMemberIDs(group)
	if err := a.store.SetItemsAssetTier(ids, tier); err != nil {
		a.view.MainBannerToast = "切换内容阶段失败：" + err.Error()
		a.invalidateAll()
		return
	}
	if tier == model.AssetTierAsset {
		a.view.MainBannerToast = "已原地标为正式资产（零复制，原文件位置不变）"
	} else {
		a.view.MainBannerToast = "已原地归为原始资料（零复制，原文件位置不变）"
	}
	a.view.SyncSelectionAfterReload(a.store)
	a.invalidateAll()
}

// jumpToItemByUID 根据条目 ULID 直接定位并选中条目；若不在当前筛选视图则自动切到对应空间或全部视图。
func (a *AppController) jumpToItemByUID(uid string) bool {
	if a.store == nil {
		return false
	}
	target, ok := a.store.ItemByUID(uid)
	if !ok {
		a.view.MainBannerToast = "找不到关联的目标条目"
		a.invalidateAll()
		return false
	}
	a.view.SearchQuery = ""
	if target.Space == model.ItemSpaceCollection || model.IsCollectionItem(target) {
		a.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterCollections}
	} else if target.AssetTier == model.AssetTierAsset {
		a.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterAssets}
	} else if target.AssetTier == model.AssetTierSource {
		a.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterSources}
	} else if target.MountUID != "" {
		a.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterByMount, MountUID: target.MountUID}
	} else {
		a.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterMaterials}
	}
	a.view.SelectedItemID = target.ID
	a.view.IsInspectorVisible = true
	a.invalidateAll()
	return true
}

// MARK: - 后台异步挂载扫描（零主线程磁盘遍历，仅在主线程落库）

func (a *AppController) scanAllMountsAsync() {
	if a.store == nil || !a.store.IsHubMode() || a.store.IsLibraryReadOnly || a.quitting {
		return
	}
	a.store.RefreshMountOnlineStates()
	mounts := a.store.Mounts()
	for _, m := range mounts {
		if m.Kind == model.MountKindSystemCollections || m.State == model.MountStateRemoved {
			continue
		}
		a.scanSingleMountAsync(m.UID)
	}
}

func (a *AppController) scanSingleMountAsync(mountUID string) {
	if a.store == nil || !a.store.IsHubMode() || a.store.IsLibraryReadOnly || a.quitting {
		return
	}
	m, ok := a.store.MountByUID(mountUID)
	if !ok || m.State == model.MountStateRemoved {
		return
	}
	if a.mountScanSeqByUID == nil {
		a.mountScanSeqByUID = make(map[string]uint64)
	}
	if a.mountScanActiveByUID == nil {
		a.mountScanActiveByUID = make(map[string]bool)
	}
	if a.mountScanPendingByUID == nil {
		a.mountScanPendingByUID = make(map[string]bool)
	}
	// 按挂载串行化：同一挂载正在扫描时仅登记 pending，等本轮结束后自动补跑最新一轮，杜绝并发与旧快照覆盖
	if a.mountScanActiveByUID[m.UID] {
		a.mountScanPendingByUID[m.UID] = true
		return
	}
	gen := a.mountScanGen
	a.mountScanSeqByUID[m.UID]++
	seq := a.mountScanSeqByUID[m.UID]
	dispatch := a.mountScanDispatch
	win := a.ocrDispatchWindow()
	if dispatch == nil && win == nil {
		// 纯逻辑测试无窗口时直接同步执行，避免泄漏 goroutine
		snap, err := core.ScanMountFilesAsync(context.Background(), m, core.DefaultMountScanMaxFiles)
		if err != nil {
			a.view.MainBannerToast = fmt.Sprintf("扫描「%s」失败：%v", m.DisplayName, err)
			return
		}
		if _, applyErr := a.store.ApplyMountScanSnapshot(snap); applyErr != nil {
			a.view.MainBannerToast = fmt.Sprintf("更新「%s」索引失败：%v", m.DisplayName, applyErr)
		}
		a.view.SyncSelectionAfterReload(a.store)
		return
	}

	a.mountScanActiveByUID[m.UID] = true
	go func(mount model.Mount, gen, seq uint64) {
		snap, err := core.ScanMountFilesAsync(context.Background(), mount, core.DefaultMountScanMaxFiles)
		finish := func() {
			if a.quitting || a.store == nil {
				return
			}
			if gen != a.mountScanGen || seq != a.mountScanSeqByUID[mount.UID] {
				return
			}
			delete(a.mountScanActiveByUID, mount.UID)
			pending := a.mountScanPendingByUID[mount.UID]
			delete(a.mountScanPendingByUID, mount.UID)

			if err != nil {
				a.view.MainBannerToast = fmt.Sprintf("扫描「%s」失败：%v", mount.DisplayName, err)
				a.invalidateAll()
			} else {
				res, applyErr := a.store.ApplyMountScanSnapshot(snap)
				if applyErr != nil {
					a.view.MainBannerToast = fmt.Sprintf("更新「%s」索引失败：%v", mount.DisplayName, applyErr)
					a.invalidateAll()
				} else if res.Added > 0 || res.Updated > 0 || res.Renamed > 0 || res.Missing > 0 || res.Restored > 0 {
					a.view.SyncSelectionAfterReload(a.store)
					a.pumpOCR()
					a.pumpThumb()
					a.invalidateAll()
				}
			}
			if pending {
				a.scanSingleMountAsync(mount.UID)
			}
		}
		if dispatch != nil {
			dispatch(finish)
		} else if win != nil {
			win.Update(finish)
		}
	}(m, gen, seq)
}

// MARK: - 异步目录选择对话框（添加文件夹 / 重定位离线文件夹 / 迁移数据目录 / 手动选旧库导入）

func (a *AppController) pickAddMountFolderAsync() {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:            a.mainWin,
			Title:             "选择要添加到 assetry 的文件夹",
			ButtonLabel:       "选择文件夹",
			Directory:         true,
			CreateDirectories: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		if a.mainWin != nil {
			a.mainWin.Update(func() {
				a.addMountPathDraft = paths[0]
				if strings.TrimSpace(a.addMountNameDraft) == "" {
					a.addMountNameDraft = filepath.Base(paths[0])
				}
				a.addMountErrText = ""
				a.invalidateAll()
			})
		}
	}()
}

func (a *AppController) pickRelocateMountFolderAsync(mountUID string) {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      a.mainWin,
			Title:       "为离线文件夹重新指定位置",
			ButtonLabel: "重新绑定位置",
			Directory:   true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		if a.mainWin != nil {
			a.mainWin.Update(func() {
				updated, relocErr := a.store.RelocateMount(mountUID, paths[0])
				if relocErr != nil {
					a.view.MainBannerToast = "重新指定位置失败：" + relocErr.Error()
				} else {
					a.view.MainBannerToast = fmt.Sprintf("已为「%s」重新指定位置并恢复在线", updated.DisplayName)
					a.scanSingleMountAsync(updated.UID)
				}
				a.invalidateAll()
			})
		}
	}()
}

func (a *AppController) pickMigrateHubDataDirAsync() {
	go func() {
		parent := a.settingsWin
		if parent == nil {
			parent = a.mainWin
		}
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:            parent,
			Title:             "选择新的 assetry 可见数据目录（空文件夹，避开 iCloud 文稿）",
			ButtonLabel:       "迁移到此处",
			Directory:         true,
			CreateDirectories: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		target := a.mainWin
		if target == nil {
			target = a.settingsWin
		}
		if target != nil {
			target.Update(func() {
				if migErr := a.store.MigrateHubDataDir(paths[0]); migErr != nil {
					a.view.MainBannerToast = "移动数据目录失败：" + migErr.Error()
				} else {
					a.view.MainBannerToast = "已成功将数据目录迁移至 " + paths[0]
					a.onLibraryBound()
				}
				a.invalidateAll()
			})
		}
	}()
}

func (a *AppController) pickLegacyLibraryToImportAsync() {
	go func() {
		parent := a.mainWin
		if a.isSettingsWinOpen && a.settingsWin != nil {
			parent = a.settingsWin
		}
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      parent,
			Title:       "选择旧版 assetry 单库目录（只读预演，绝不修改旧库）",
			ButtonLabel: "预演导入",
			Directory:   true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		if a.mainWin != nil {
			a.mainWin.Update(func() {
				a.showMainWindow()
				a.openLegacyImportPreview(paths[0])
			})
		}
	}()
}
