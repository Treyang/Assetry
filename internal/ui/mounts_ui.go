package appui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"assetry/internal/core"
	"assetry/internal/core/libfs"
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
		return "只读"
	case model.MountCapabilityManagedTrash:
		return "仅废纸篓"
	default:
		return "可写"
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
		a.syncActiveMountWatch()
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

// MARK: - 单挂载离线横幅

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

// defaultWorkspaceParentDir 返回新建工作区文件夹时的默认父目录：
// 优先记忆的上次父目录（preferences.json），否则回退到 <hubDataDir>/workspaces。
func (a *AppController) defaultWorkspaceParentDir() string {
	a.ensurePrefs()
	if saved := strings.TrimSpace(a.prefs.LastWorkspaceParentDir); saved != "" {
		return saved
	}
	return a.hubWorkspacesDir()
}

func (a *AppController) hubWorkspacesDir() string {
	if a.store != nil && a.store.CurrentLocation != nil && strings.TrimSpace(a.store.CurrentLocation.RootPath) != "" {
		return libfs.NewLibraryLocation(a.store.CurrentLocation.RootPath).WorkspacesDirPath()
	}
	return ""
}

func (a *AppController) openAddMountModal(initialPath string) {
	a.isAddMountModalOpen = true
	a.addMountCreateMode = false
	a.addMountPathDraft = strings.TrimSpace(initialPath)
	if a.addMountPathDraft != "" {
		a.addMountNameDraft = filepath.Base(a.addMountPathDraft)
	} else {
		a.addMountNameDraft = ""
	}
	a.addMountNewNameDraft = ""
	a.addMountParentDirDraft = a.defaultWorkspaceParentDir()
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
			ui.Text(c, "直接挂载或新建本地文件夹，按内容自动识别画廊/文档视图，绝不在目录内写入额外配置。").
				FontSize(fs(11.5)).Wrap().TextColor(ColorTextMuted)

			// 模式切换：挂载已有文件夹 / 新建文件夹
			ui.Row(c.Key("add-mount-mode-tabs")).FillWidth().Padding(3).Gap(4).Radius(9).Background(ColorSoft).Children(func() {
				modes := []struct {
					key    string
					label  string
					create bool
				}{
					{"add-mount-mode-existing", "挂载已有文件夹", false},
					{"add-mount-mode-create", "新建文件夹", true},
				}
				for _, md := range modes {
					md := md
					active := a.addMountCreateMode == md.create
					bg, fg := ui.Transparent, ColorTextMuted
					if active {
						bg, fg = ColorWhite, ColorInk
					}
					tab := ui.Box(c.Key(md.key)).Grow(1).Padding(6, 10).Radius(7).Background(bg).Center().Cursor(ui.CursorPointer)
					if tab.Clicked() && !active {
						a.addMountCreateMode = md.create
						a.addMountErrText = ""
						if md.create && strings.TrimSpace(a.addMountParentDirDraft) == "" {
							a.addMountParentDirDraft = a.defaultWorkspaceParentDir()
						}
					}
					tab.Children(func() {
						t := ui.Text(c, md.label).FontSize(fs(12)).TextColor(fg).NoWrap()
						if active {
							t.Bold()
						}
					})
				}
			})

			if a.addMountCreateMode {
				// 新建文件夹模式：名称 + 父目录（默认 <hubDataDir>/workspaces，支持自选并记忆）
				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, "新建文件夹名称").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary)
					ui.TextInput(c.Key("add-mount-new-name-in"), &a.addMountNewNameDraft).
						Placeholder("如：生图素材 / 日记 / 项目资料").FontSize(fs(12)).FillWidth()
				})
				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, "父目录位置（默认落在 workspaces/，支持自选任意目录）").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary)
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.TextInput(c.Key("add-mount-parent-in"), &a.addMountParentDirDraft).
							Placeholder(a.hubWorkspacesDir()).FontSize(fs(11.5)).Grow(1).MinWidth(0)
						pickParent := ui.Box(c.Key("add-mount-pick-parent")).Shrink(0).Padding(7, 12).Radius(8).
							Background(ColorSoft).Border(1, ColorLine).Cursor(ui.CursorPointer)
						if pickParent.Clicked() {
							a.pickWorkspaceParentDirAsync()
						}
						pickParent.Children(func() {
							ui.Text(c, "选择位置…").FontSize(fs(11.5)).Bold().TextColor(ColorInk).NoWrap()
						})
					})
				})
			} else {
				// 挂载已有文件夹模式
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

				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, "侧栏显示名称（可选，留空取目录名）").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary)
					ui.TextInput(c.Key("add-mount-name-in"), &a.addMountNameDraft).
						Placeholder("如：日记库 / 科研资料 / 设计参考").FontSize(fs(12)).FillWidth()
				})
			}

			// 015 减法：权限只保留「可写 / 只读」两档
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Text(c, "读写权限").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary)
				ui.Row(c).FillWidth().Gap(6).Children(func() {
					caps := []model.MountCapability{model.MountCapabilityReadWrite, model.MountCapabilityReadOnly}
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

				okLabel := "添加并扫描"
				if a.addMountCreateMode {
					okLabel = "创建并添加"
				}
				okBtn := ui.Box(c.Key("add-mount-confirm")).Padding(7, 16).Radius(8).
					Background(ColorAccent).Cursor(ui.CursorPointer)
				if okBtn.Clicked() {
					a.confirmAddMount()
				}
				okBtn.Children(func() {
					ui.Text(c, okLabel).FontSize(fs(12)).Bold().TextColor(ColorAccentText).NoWrap()
				})
			})
		})
	})
}

func (a *AppController) confirmAddMount() {
	if a.store == nil {
		return
	}
	var (
		rawPath     string
		displayName string
	)
	if a.addMountCreateMode {
		name := strings.TrimSpace(a.addMountNewNameDraft)
		if name == "" {
			a.addMountErrText = "请输入新建文件夹名称"
			return
		}
		hubDir := ""
		if a.store.CurrentLocation != nil {
			hubDir = a.store.CurrentLocation.RootPath
		}
		parentInput := strings.TrimSpace(a.addMountParentDirDraft)
		defaultWS := a.hubWorkspacesDir()
		parentArg := parentInput
		if parentArg != "" && defaultWS != "" && filepath.Clean(parentArg) == filepath.Clean(defaultWS) {
			// 默认 workspaces 目录传空串，交由 CreateWorkspaceDirectory 自动安全建目录
			parentArg = ""
		}
		createdPath, err := libfs.CreateWorkspaceDirectory(hubDir, parentArg, name)
		if err != nil {
			a.addMountErrText = err.Error()
			return
		}
		a.ensurePrefs()
		a.prefs.LastWorkspaceParentDir = filepath.Dir(createdPath)
		a.schedulePreferencesSave()
		rawPath = createdPath
		displayName = name
	} else {
		rawPath = strings.TrimSpace(a.addMountPathDraft)
		if rawPath == "" {
			a.addMountErrText = "请先选择一个本地文件夹"
			return
		}
		displayName = strings.TrimSpace(a.addMountNameDraft)
	}

	m, err := a.store.AddMount(rawPath, core.AddMountOptions{
		DisplayName: displayName,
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
	a.view.SetSidebarFilter(model.SidebarFilter{Kind: model.FilterByMount, MountUID: m.UID})
	a.view.MainBannerToast = fmt.Sprintf("已添加文件夹「%s」，正在后台扫描…", m.DisplayName)
	a.view.SyncSelectionAfterReload(a.store)
	a.syncActiveMountWatch()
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

			// 015 减法：权限只保留「可写 / 只读」两档（兼容历史 managed_trash 展示与一键切换）
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, "读写权限").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary).Grow(1)
					if m.Capability == model.MountCapabilityManagedTrash {
						ui.Box(c).Padding(1, 6).Radius(5).Background(ColorWarnBg).Shrink(0).Children(func() {
							ui.Text(c, "当前："+mountCapabilityLabel(m.Capability)).FontSize(fs(10)).Bold().TextColor(ColorWarnAccent).NoWrap()
						})
					}
				})
				ui.Row(c).FillWidth().Gap(6).Children(func() {
					for _, capOpt := range []model.MountCapability{model.MountCapabilityReadWrite, model.MountCapabilityReadOnly} {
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
								a.view.SetSidebarFilter(a.view.DefaultHomeFilter(a.store))
							}
							a.view.SyncSelectionAfterReload(a.store)
							a.syncActiveMountWatch()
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

// MARK: - 检查器：极简「标为资产（精选）」开关 + 简洁来源链接

func (a *AppController) renderInspectorTierAndRelationsCard(c *ui.Context, group model.ItemGroup) {
	if a.store == nil || !a.store.IsHubMode() {
		return
	}
	cover := group.Cover
	// 1. 极简一行开关：✦ 标为资产（精选）（开启即 AssetTierAsset，关闭即 AssetTierSource，零复制原地切换）
	if cover.Space != model.ItemSpaceCollection && !model.IsCollectionGroup(group) {
		mountName := ""
		mountReadOnly := false
		if m, ok := a.store.MountForItem(cover); ok {
			mountName = m.DisplayName
			mountReadOnly = !m.Capability.CanWrite() || m.State != model.MountStateOnline || a.store.IsLibraryReadOnly
		}

		isAsset := cover.AssetTier == model.AssetTierAsset
		rowBg, rowBdr, titleFg := ColorWhite, ColorInputBorder, ColorTextPrimary
		pillBg, pillFg, pillLbl := ColorSoft, ColorTextMuted, "关闭"
		if isAsset {
			rowBg, rowBdr, titleFg = ColorAccentSoft.Alpha(0.65), ColorAccent, ColorAccent
			pillBg, pillFg, pillLbl = ColorAccent, ColorAccentText, "已开启"
		}
		toggleRow := ui.Row(c.Key("insp-tier-toggle")).FillWidth().Padding(8, 10).Gap(8).AlignItems(ui.Center).
			Radius(8).Background(rowBg).Border(1, rowBdr).Cursor(ui.CursorPointer)
		if toggleRow.Clicked() && !mountReadOnly {
			nextTier := model.AssetTierAsset
			if isAsset {
				nextTier = model.AssetTierSource
			}
			a.setGroupAssetTier(group, nextTier)
		}
		toggleRow.Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Text(c, "✦ 标为资产（精选）").FontSize(fs(11.5)).Bold().TextColor(titleFg).NoWrap()
				if mountName != "" {
					ui.Text(c, "位于 "+mountName).FontSize(fs(10)).TextColor(ColorTextLight).SingleLine().Ellipsis("…")
				}
			})
			ui.Box(c).Padding(2, 8).Radius(10).Background(pillBg).Shrink(0).Children(func() {
				ui.Text(c, pillLbl).FontSize(fs(10)).Bold().TextColor(pillFg).NoWrap()
			})
		})
	}

	// 2. 简洁「来源」链接（仅在存在来源记录时展示，不做重型双向衍生面板）
	sources, _ := a.groupRelations(group)
	if len(sources) == 0 {
		return
	}
	ui.Column(c.Key("insp-relations-section")).FillWidth().Gap(5).Children(func() {
		ui.Text(c, "来源").FontSize(fs(11)).Bold().TextColor(ColorTextMuted)
		ui.Column(c).FillWidth().Padding(8).Gap(4).Radius(8).Background(ColorWhite).Border(1, ColorInputBorder).Children(func() {
			for _, rel := range sources {
				rel := rel
				a.renderRelationJumpRow(c, "rel-src-"+rel.ToUID+"-"+string(rel.Kind), rel.ToUID, relationKindLabel(rel.Kind, true))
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
	a.view.SearchScopePinned = false
	if target.Space == model.ItemSpaceCollection || model.IsCollectionItem(target) {
		a.view.SetSidebarFilter(model.SidebarFilter{Kind: model.FilterCollections})
	} else if a.store.IsHubMode() {
		a.view.SetSidebarFilter(model.SidebarFilter{Kind: model.FilterAll})
	} else {
		a.view.SetSidebarFilter(model.SidebarFilter{Kind: model.FilterMaterials})
	}
	a.view.SelectSingleItem(target.ID)
	a.view.IsInspectorVisible = true
	a.syncActiveMountWatch()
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
		a.syncActiveMountWatch()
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
					a.syncActiveMountWatch()
					a.pumpOCR()
					a.pumpThumb()
					a.notifyVueStateChanged("scan")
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

func (a *AppController) pickWorkspaceParentDirAsync() {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:            a.mainWin,
			Title:             "选择新建文件夹的父目录",
			ButtonLabel:       "选为父目录",
			Directory:         true,
			CreateDirectories: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		if a.mainWin != nil {
			a.mainWin.Update(func() {
				a.addMountParentDirDraft = paths[0]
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
