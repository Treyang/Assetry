package appui

import (
	"fmt"
	"strings"

	"assetry/internal/core"
	"github.com/egoist/mygo/ui"
)

// renderSettingsGeneralSection 渲染独立设置窗口「通用」分区：
// 1. 本地账户档案编辑（即时同步主窗左下角账户卡片）；
// 2. 软件更新状态卡（如实反馈版本与检查结果）；
// 3. 浏览器扩展桥接状态与断开重配；
// 4. 资产库路径、状态与快捷操作。
func (a *AppController) renderSettingsGeneralSection(c *ui.Context) {
	a.ensurePrefs()
	renderSettingsSectionHeader(c, "通用", "管理本地账户档案、软件更新状态、浏览器扩展桥接与当前本地资产库。")

	// 卡片 1：本地账户档案
	acc := &a.prefs.Account
	ui.Column(c.Key("settings-general-account")).FillWidth().Padding(15).Gap(12).Radius(12).
		Background(ColorPaper).Border(1, ColorLine).Children(func() {
		// 实时预览头
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(44, 44).Shrink(0).Radius(22).
				Background(accountAvatarColor(acc.AvatarTone)).Center().Children(func() {
				ui.Text(c, accountDisplayInitials(*acc)).FontSize(fs(16)).Bold().TextColor(ColorNotchWhite).NoWrap()
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, "本地账户档案").FontSize(fs(13.5)).Bold().TextColor(ColorInk)
				ui.Text(c, "仅保存在本机偏好文件，用于侧栏卡片展示，不登录也不上传云端。").
					FontSize(fs(11)).Wrap().TextColor(ColorTextMuted)
			})
		})

		// 头像色板
		ui.Column(c).FillWidth().Gap(5).Children(func() {
			ui.Text(c, "头像配色").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary)
			ui.Row(c).FillWidth().Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
				for _, tone := range avatarTonePresets {
					tone := tone
					selected := acc.AvatarTone == tone.Key
					bdrC := ColorLine
					bdrW := float32(1)
					if selected {
						bdrC = ColorInk
						bdrW = 2
					}
					chip := ui.Row(c.Key("acct-tone-"+tone.Key)).Padding(4, 9).Gap(6).AlignItems(ui.Center).
						Radius(14).Background(ColorSurface).Border(bdrW, bdrC).Cursor(ui.CursorPointer)
					if chip.Clicked() {
						acc.AvatarTone = tone.Key
						a.schedulePreferencesSave()
						a.invalidateAll()
					}
					chip.Children(func() {
						ui.Box(c).Size(12, 12).Radius(6).Background(ui.Hex(tone.Hex))
						ui.Text(c, tone.Label).FontSize(fs(11)).TextColor(ColorInk).NoWrap()
					})
				}
			})
		})

		// 显示名 + 首字缩写
		ui.Row(c).FillWidth().Gap(10).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				ui.Text(c, "显示名称").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary)
				in := ui.TextInput(c.Key("acct-display-name"), &acc.DisplayName).
					Placeholder("输入本地显示名称").FontSize(fs(12)).FillWidth()
				if in.Changed() {
					a.schedulePreferencesSave()
					a.invalidateAll()
				}
			})
			ui.Column(c).Width(120).Shrink(0).Gap(4).Children(func() {
				ui.Text(c, "首字缩写（可选）").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary)
				in := ui.TextInput(c.Key("acct-initials"), &acc.Initials).
					Placeholder("留空取首字").FontSize(fs(12)).FillWidth()
				if in.Changed() {
					acc.Initials = truncateRunes(acc.Initials, 2)
					a.schedulePreferencesSave()
					a.invalidateAll()
				}
			})
		})

		// 身份/副标题 + 本地邮箱
		ui.Row(c).FillWidth().Gap(10).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				ui.Text(c, "身份 / 副标题").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary)
				in := ui.TextInput(c.Key("acct-role"), &acc.Role).
					Placeholder("如：产品设计 / 独立研究者").FontSize(fs(12)).FillWidth()
				if in.Changed() {
					a.schedulePreferencesSave()
					a.invalidateAll()
				}
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				ui.Text(c, "本地邮箱（可选）").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary)
				in := ui.TextInput(c.Key("acct-email"), &acc.Email).
					Placeholder("name@example.com").FontSize(fs(12)).FillWidth()
				if in.Changed() {
					a.schedulePreferencesSave()
					a.invalidateAll()
				}
			})
		})

		// 简介（≤200 字）
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Text(c, "个人简介").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary).Grow(1)
				ui.Text(c, fmt.Sprintf("%d / %d", len([]rune(acc.Bio)), accountBioMaxRunes)).
					FontSize(fs(10.5)).TextColor(ColorTextLight).NoWrap()
			})
			bioIn := ui.TextArea(c.Key("acct-bio"), &acc.Bio).
				Placeholder("记录一点个人偏好或工作流备注（最多 200 字）…").FontSize(fs(12)).FillWidth().Height(68)
			if bioIn.Changed() {
				acc.Bio = truncateRunes(acc.Bio, accountBioMaxRunes)
				a.schedulePreferencesSave()
				a.invalidateAll()
			}
		})
	})

	// 卡片 2：软件更新状态
	ui.Column(c.Key("settings-general-update")).FillWidth().Padding(15).Gap(10).Radius(12).
		Background(ColorPaper).Border(1, ColorLine).Children(func() {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, "软件更新").FontSize(fs(13.5)).Bold().TextColor(ColorInk)
				ui.Text(c, "当前版本 "+a.currentAppVersion()).FontSize(fs(11.5)).TextColor(ColorTextMuted)
			})
			btnLbl := "检查更新"
			btnBg := ColorSurface
			btnFg := ColorInk
			if a.updateInFlight {
				btnLbl = "检查中…"
				btnBg = ColorSoft
				btnFg = ColorTextMuted
			}
			chkBtn := ui.Box(c.Key("settings-update-check")).Shrink(0).Padding(7, 14).Radius(8).
				Background(btnBg).Border(1, ColorLine).Cursor(ui.CursorPointer)
			if chkBtn.Clicked() && !a.updateInFlight {
				a.checkForUpdates()
			}
			chkBtn.Children(func() {
				ui.Text(c, btnLbl).FontSize(fs(12)).Bold().TextColor(btnFg).NoWrap()
			})
		})

		statusLine := strings.TrimSpace(a.updateStatusText)
		if statusLine == "" {
			statusLine = fmt.Sprintf("尚未检查更新（当前版本 %s）。点击右侧「检查更新」确认服务状态。", a.currentAppVersion())
		}
		isWarn := a.updatePhase == core.UpdatePhaseUnconfigured || a.updatePhase == core.UpdatePhaseFailed
		if isWarn {
			a.renderSettingsWarnBox(c, "settings-update-status", statusLine)
		} else {
			a.renderSettingsFeedbackBox(c, "settings-update-status", statusLine, false)
		}
	})

	// 卡片 3：浏览器扩展桥接（沿用 010）
	a.renderSettingsBridgeCard(c)

	// 卡片 4：资产库与数据（沿用 010）
	a.renderSettingsLibraryCard(c)
}

func (a *AppController) renderSettingsBridgeCard(c *ui.Context) {
	running := a.bridge.server != nil
	statusText := "未启动"
	statusColor := ColorTextMuted
	addrText := "未监听"
	pairCountText := "0 个"
	if running {
		statusText = "运行中"
		statusColor = ColorOnline
		addrText = a.bridge.server.Addr()
		pairCountText = fmt.Sprintf("%d 个", a.bridge.server.PairingCount())
	}

	ui.Column(c.Key("settings-bridge-status")).FillWidth().Padding(15).Gap(10).Radius(12).
		Background(ColorPaper).Border(1, ColorLine).Children(func() {
		ui.Text(c, "浏览器扩展桥接").FontSize(fs(13.5)).Bold().TextColor(ColorInk)
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Text(c, "监听状态").FontSize(fs(12)).TextColor(ColorTextMuted).Grow(1)
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(8, 8).Radius(4).Background(statusColor)
				ui.Text(c, statusText).FontSize(fs(12)).Bold().TextColor(ColorInk)
			})
		})
		renderSettingsKVRow(c, "监听地址与端口", addrText)
		renderSettingsKVRow(c, "已配对扩展数", pairCountText)
		ui.Box(c).FillWidth().Height(1).Background(ColorLine)
		ui.Text(c, "本地桥接服务只监听本机 127.0.0.1，拒绝任意跨站通配访问；配对令牌仅以摘要形式保存在系统应用支持目录，绝不写入资产库。").
			FontSize(fs(11.5)).Wrap().LineHeight(1.45).TextColor(ColorTextMuted)

		ui.Row(c).FillWidth().Children(func() {
			disconnectBtn := ui.Box(c.Key("settings-bridge-disconnect")).Padding(7, 14).Radius(8).
				Background(ColorDangerBg).Border(1, ColorDangerBorder).Cursor(ui.CursorPointer)
			if disconnectBtn.Clicked() {
				a.disconnectBrowserExtensions()
			}
			disconnectBtn.Children(func() {
				ui.Text(c, "断开全部扩展连接").FontSize(fs(12)).Bold().TextColor(ColorDanger).NoWrap()
			})
		})
	})
}

func (a *AppController) renderSettingsLibraryCard(c *ui.Context) {
	isHub := a.store != nil && a.store.IsHubMode()
	libName := "未绑定资产库"
	libPath := "尚未选择本地文件夹"
	mountState := "未绑定"
	if a.store != nil {
		libName = a.store.LibraryDisplayName()
		if isHub {
			libName = fmt.Sprintf("统一数据目录（%d 个已挂文件夹）", len(a.store.VisibleMounts()))
		}
		if a.store.CurrentLocation != nil {
			libPath = a.store.CurrentLocation.RootPath
		} else if p := a.disconnectedLibraryPath(); p != "" {
			libPath = p
		}
		switch {
		case a.store.CorruptState.IsActive:
			mountState = "索引损坏待恢复"
		case !a.store.HasActiveLibrary():
			mountState = "未绑定"
		case a.store.IsLibraryDisconnected:
			mountState = "离线只读"
		case a.store.IsLibraryReadOnly:
			mountState = "只读保护"
		default:
			mountState = "正常"
		}
	}

	ui.Column(c.Key("settings-lib-info")).FillWidth().Padding(15).Gap(10).Radius(12).
		Background(ColorPaper).Border(1, ColorLine).Children(func() {
		cardTitle := "资产库与数据"
		if isHub {
			cardTitle = "数据目录与文件夹"
		}
		ui.Text(c, cardTitle).FontSize(fs(13.5)).Bold().TextColor(ColorInk)
		renderSettingsKVRow(c, "当前状态", libName)
		renderSettingsKVRow(c, "挂载状态", mountState)
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Text(c, "数据目录路径").FontSize(fs(12)).TextColor(ColorTextMuted)
			ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Background(ColorSurface).Border(1, ColorLine).Children(func() {
				ui.Text(c, libPath).FontSize(fs(11.5)).Wrap().Selectable().TextColor(ColorTextPrimary)
			})
		})
		ui.Box(c).FillWidth().Height(1).Background(ColorLine)
		ui.Text(c, "每日自动备份：每天首次可写打开时，自动将索引数据库备份至 .assetry/backups/ 并保留最近 7 份；绝不向您的自定义文件夹内写入 .assetry。").
			FontSize(fs(11.5)).Wrap().LineHeight(1.45).TextColor(ColorTextMuted)

		ui.Row(c).FillWidth().Gap(10).Wrap().Children(func() {
			finderBtn := ui.Box(c.Key("settings-lib-finder")).Padding(7, 14).Radius(8).
				Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
			if finderBtn.Clicked() {
				a.revealCurrentLibraryInFinder()
			}
			finderBtn.Children(func() {
				ui.Text(c, "在访达中打开").FontSize(fs(12)).Bold().TextColor(ColorInk).NoWrap()
			})

			if isHub {
				moveBtn := ui.Box(c.Key("settings-hub-migrate")).Padding(7, 14).Radius(8).
					Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
				if moveBtn.Clicked() {
					a.pickMigrateHubDataDirAsync()
				}
				moveBtn.Children(func() {
					ui.Text(c, "移动数据目录…").FontSize(fs(12)).Bold().TextColor(ColorInk).NoWrap()
				})

				legacyBtn := ui.Box(c.Key("settings-hub-legacy")).Padding(7, 14).Radius(8).
					Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
				if legacyBtn.Clicked() {
					a.pickLegacyLibraryToImportAsync()
				}
				legacyBtn.Children(func() {
					ui.Text(c, "导入旧版资产库…").FontSize(fs(12)).Bold().TextColor(ColorInk).NoWrap()
				})

				expMdBtn := ui.Box(c.Key("settings-hub-export-md")).Padding(7, 14).Radius(8).
					Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
				if expMdBtn.Clicked() {
					a.exportCollectionsMarkdownAsync()
				}
				expMdBtn.Children(func() {
					ui.Text(c, "导出收藏夹 Markdown…").FontSize(fs(12)).TextColor(ColorInk).NoWrap()
				})

				expJsonBtn := ui.Box(c.Key("settings-hub-export-json")).Padding(7, 14).Radius(8).
					Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
				if expJsonBtn.Clicked() {
					a.exportLibraryMetadataJSONAsync()
				}
				expJsonBtn.Children(func() {
					ui.Text(c, "导出元数据 JSON…").FontSize(fs(12)).TextColor(ColorInk).NoWrap()
				})
			} else {
				switchBtn := ui.Box(c.Key("settings-lib-switch")).Padding(7, 14).Radius(8).
					Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
				if switchBtn.Clicked() {
					a.openOnboardingWindow()
				}
				switchBtn.Children(func() {
					ui.Text(c, "切换或新建库").FontSize(fs(12)).Bold().TextColor(ColorInk).NoWrap()
				})
			}

			rescanBtn := ui.Box(c.Key("settings-lib-rescan")).Padding(7, 14).Radius(8).
				Background(ColorAccent).Cursor(ui.CursorPointer)
			if rescanBtn.Clicked() {
				a.rescanLibrary()
			}
			rescanBtn.Children(func() {
				rescanLbl := "重新扫描"
				if isHub {
					rescanLbl = "重新扫描全部文件夹"
				}
				ui.Text(c, rescanLbl).FontSize(fs(12)).Bold().TextColor(ColorAccentText).NoWrap()
			})
		})
	})

	// 卡片 5（Hub 模式）：S2 实验性 Vue 3 主窗双窗并行开关
	if isHub {
		ui.Column(c.Key("settings-general-vue-shell")).FillWidth().Padding(15).Gap(10).Radius(12).
			Background(ColorPaper).Border(1, ColorLine).Children(func() {
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, "实验性 Vue 3 主窗（双窗并行）").FontSize(fs(13.5)).Bold().TextColor(ColorInk)
					ui.Text(c, "与原生主窗和顶部刘海同进程共存，支持三区文件夹树与全部 M1 日常操作；默认仍保留原生主窗。").
						FontSize(fs(11)).Wrap().TextColor(ColorTextMuted)
				})
				sw := ui.Switch(c.Key("settings-vue-shell-switch"), &a.prefs.ExperimentalVueShell)
				if sw.Changed() {
					a.schedulePreferencesSave()
					if a.prefs.ExperimentalVueShell {
						a.showVueMainWindow()
					}
				}
			})
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				openVueBtn := ui.Box(c.Key("settings-open-vue-win")).Padding(7, 14).Radius(8).
					Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
				if openVueBtn.Clicked() {
					a.showVueMainWindow()
				}
				openVueBtn.Children(func() {
					ui.Text(c, "立即打开 Vue 3 主窗").FontSize(fs(12)).Bold().TextColor(ColorInk).NoWrap()
				})
			})
		})

		a.renderSettingsPluginsAndMCPCards(c)
	}
}
