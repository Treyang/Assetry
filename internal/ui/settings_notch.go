package appui

import (
	"fmt"
	"strconv"
	"strings"

	"assetry/internal/core/model"
	"github.com/egoist/mygo/ui"
)

// applyNotchEnabledState 按偏好中的 Enabled 立即显隐顶部刘海悬浮窗。
func (a *AppController) applyNotchEnabledState() {
	a.ensurePrefs()
	if !a.prefs.Notch.Enabled {
		a.organizeEditor = organizeEditorNone
		if a.view != nil {
			a.view.ForceCollapseNotch()
		}
		if a.notchWin != nil {
			a.notchWin.Hide()
		}
		a.invalidateAll()
		return
	}
	if a.notchWin != nil {
		a.notchWin.ShowInactive()
		a.syncNotchWindowBounds()
	}
	a.invalidateAll()
}

// renderSettingsNotchSection 渲染独立设置窗口「快捷栏」分区：
// 接管顶部刘海悬浮操作盘总开关、悬停展开与延迟、最近收容架/快记文字/整理小条开关、样式选择与预览。
func (a *AppController) renderSettingsNotchSection(c *ui.Context) {
	a.ensurePrefs()
	np := &a.prefs.Notch
	if !a.notchDelayDraftSynced {
		a.notchDelayDraft = strconv.Itoa(np.HoverDelayMs)
		a.notchDelayDraftSynced = true
	}

	renderSettingsSectionHeader(c, "快捷栏", "控制屏幕顶部刘海悬浮操作盘的显示、悬停展开手感与面板内快捷模块。")

	// 卡片 1：总开关与悬停展开
	ui.Column(c.Key("settings-notch-main")).FillWidth().Padding(15).Gap(12).Radius(12).
		Background(ColorPaper).Border(1, ColorLine).Children(func() {
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, "显示顶部快捷栏").FontSize(fs(13)).Bold().TextColor(ColorInk)
				ui.Text(c, "关闭后立即隐藏屏幕顶部药丸与悬浮面板，不影响主窗口使用。").
					FontSize(fs(11.5)).Wrap().TextColor(ColorTextMuted)
			})
			renderSettingsTogglePill(c, "notch-pref-enabled", np.Enabled, func() {
				np.Enabled = !np.Enabled
				a.applyNotchEnabledState()
				a.schedulePreferencesSave()
			})
		})

		ui.Box(c).FillWidth().Height(1).Background(ColorLine)

		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, "鼠标悬停自动展开").FontSize(fs(12.5)).Bold().TextColor(ColorInk)
				ui.Text(c, "关闭后仅在点击顶部药丸、拖入文件或按 ⌘K 时展开。").
					FontSize(fs(11.5)).Wrap().TextColor(ColorTextMuted)
			})
			renderSettingsTogglePill(c, "notch-pref-hover", np.HoverExpand, func() {
				np.HoverExpand = !np.HoverExpand
				a.schedulePreferencesSave()
				a.invalidateAll()
			})
		})

		// 悬停延迟调节（0..800ms）
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, "悬停展开延迟（毫秒）").FontSize(fs(12)).Bold().TextColor(ColorTextSecondary)
					ui.Text(c, fmt.Sprintf("当前 %d ms（允许范围 0~800 ms，默认 200 ms）。", np.HoverDelayMs)).
						FontSize(fs(11)).TextColor(ColorTextMuted)
				})
				delayIn := ui.TextInput(c.Key("notch-pref-delay-input"), &a.notchDelayDraft).
					Placeholder("200").FontSize(fs(12)).Width(84).Shrink(0)
				if delayIn.Changed() {
					if v, err := strconv.Atoi(strings.TrimSpace(a.notchDelayDraft)); err == nil {
						if v < notchHoverDelayMinMs {
							v = notchHoverDelayMinMs
						}
						if v > notchHoverDelayMaxMs {
							v = notchHoverDelayMaxMs
						}
						np.HoverDelayMs = v
						a.schedulePreferencesSave()
						a.invalidateAll()
					}
				}
			})
			ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
				for _, ms := range []int{0, 150, 200, 400, 600} {
					ms := ms
					sel := np.HoverDelayMs == ms
					bg := ColorSurface
					fg := ColorTextSecondary
					bdr := ColorLine
					if sel {
						bg = ColorAccentSoft
						fg = ColorAccent
						bdr = ColorAccent
					}
					chip := ui.Box(c.Key(fmt.Sprintf("notch-delay-%d", ms))).Padding(4, 10).Radius(12).
						Background(bg).Border(1, bdr).Cursor(ui.CursorPointer)
					if chip.Clicked() {
						np.HoverDelayMs = ms
						a.notchDelayDraft = strconv.Itoa(ms)
						a.schedulePreferencesSave()
						a.invalidateAll()
					}
					chip.Children(func() {
						ui.Text(c, fmt.Sprintf("%d ms", ms)).FontSize(fs(11)).Bold().TextColor(fg).NoWrap()
					})
				}
			})
		})

		ui.Box(c).FillWidth().Height(1).Background(ColorLine)

		// 立即展开预览按钮
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			previewLbl := "立即展开预览"
			if a.view.NotchState.Kind != NotchCollapsed {
				previewLbl = "收起顶部快捷栏"
			}
			previewBtn := ui.Box(c.Key("notch-preview-btn")).Padding(7, 14).Radius(8).
				Background(ColorSurface).Border(1, ColorLine).Disabled(!np.Enabled)
			if np.Enabled {
				previewBtn.Cursor(ui.CursorPointer)
				if previewBtn.Clicked() {
					a.toggleNotchPreview()
				}
			}
			previewBtn.Children(func() {
				ui.Text(c, previewLbl).FontSize(fs(12)).Bold().TextColor(ColorInk).NoWrap()
			})
			if !np.Enabled {
				ui.Text(c, "开启顶部快捷栏后可预览").FontSize(fs(11)).TextColor(ColorTextLight)
			}
		})
	})

	// 卡片 2：面板内容模块开关
	ui.Column(c.Key("settings-notch-modules")).FillWidth().Padding(15).Gap(10).Radius(12).
		Background(ColorPaper).Border(1, ColorLine).Children(func() {
		ui.Text(c, "面板内容模块").FontSize(fs(13.5)).Bold().TextColor(ColorInk)

		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, "显示最近收容架").FontSize(fs(12.5)).Bold().TextColor(ColorInk)
				ui.Text(c, "在展开面板底部展示最近收集的横向缩略图卡片，支持直接拖出复用。").
					FontSize(fs(11)).Wrap().TextColor(ColorTextMuted)
			})
			renderSettingsTogglePill(c, "notch-pref-shelf", np.ShowRecentShelf, func() {
				np.ShowRecentShelf = !np.ShowRecentShelf
				a.schedulePreferencesSave()
				a.invalidateAll()
			})
		})

		ui.Box(c).FillWidth().Height(1).Background(ColorLine)

		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, "显示快记文字入口").FontSize(fs(12.5)).Bold().TextColor(ColorInk)
				ui.Text(c, "在顶部操作区显示「记笔记」快捷卡片，随手输入文字或链接。").
					FontSize(fs(11)).Wrap().TextColor(ColorTextMuted)
			})
			renderSettingsTogglePill(c, "notch-pref-quicktext", np.ShowQuickText, func() {
				np.ShowQuickText = !np.ShowQuickText
				if !np.ShowQuickText {
					a.view.IsNotchQuickTextOpen = false
				}
				a.schedulePreferencesSave()
				a.invalidateAll()
			})
		})

		ui.Box(c).FillWidth().Height(1).Background(ColorLine)

		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, "收容后显示整理小条").FontSize(fs(12.5)).Bold().TextColor(ColorInk)
				ui.Text(c, "从顶部刘海收容完成后弹出紧致整理小条，支持顺手加标签、备注或撤回。").
					FontSize(fs(11)).Wrap().TextColor(ColorTextMuted)
			})
			renderSettingsTogglePill(c, "notch-pref-organize", np.ShowOrganizeHint, func() {
				np.ShowOrganizeHint = !np.ShowOrganizeHint
				a.schedulePreferencesSave()
				a.invalidateAll()
			})
		})
	})

	// 卡片 3：刘海默认拖入落点（014 M5：默认内置收件箱，可切换至任一在线可写文件夹）
	if a.store != nil && a.store.IsHubMode() {
		ui.Column(c.Key("settings-notch-drop-target")).FillWidth().Padding(15).Gap(10).Radius(12).
			Background(ColorPaper).Border(1, ColorLine).Children(func() {
			ui.Text(c, "拖入文件默认落点").FontSize(fs(13.5)).Bold().TextColor(ColorInk)
			ui.Text(c, "向顶部刘海拖入文件或粘贴图片时保存到的目标文件夹（粘贴纯文本与链接固定落入收藏夹）。").
				FontSize(fs(11.5)).Wrap().TextColor(ColorTextMuted)
			ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
				// 选项 0：内置收件箱（默认）
				inboxSelected := strings.TrimSpace(np.DefaultDropMountUID) == ""
				inboxBg, inboxBdr, inboxFg := ColorSurface, ColorLine, ColorTextSecondary
				if inboxSelected {
					inboxBg, inboxBdr, inboxFg = ColorAccentSoft, ColorAccent, ColorAccent
				}
				inboxBtn := ui.Box(c.Key("notch-drop-inbox")).Padding(6, 12).Radius(8).
					Background(inboxBg).Border(1, inboxBdr).Cursor(ui.CursorPointer)
				if inboxBtn.Clicked() {
					np.DefaultDropMountUID = ""
					a.schedulePreferencesSave()
					a.invalidateAll()
				}
				inboxBtn.Children(func() {
					ui.Text(c, "收件箱（默认）").FontSize(fs(11.5)).Bold().TextColor(inboxFg).NoWrap()
				})

				for _, m := range a.store.VisibleMounts() {
					if m.Kind == model.MountKindSystemInbox || m.State != model.MountStateOnline || !m.Capability.CanWrite() {
						continue
					}
					m := m
					sel := strings.EqualFold(np.DefaultDropMountUID, m.UID)
					bg, bdr, fg := ColorSurface, ColorLine, ColorTextSecondary
					if sel {
						bg, bdr, fg = ColorAccentSoft, ColorAccent, ColorAccent
					}
					btn := ui.Box(c.Key("notch-drop-"+m.UID)).Padding(6, 12).Radius(8).
						Background(bg).Border(1, bdr).Cursor(ui.CursorPointer)
					if btn.Clicked() {
						np.DefaultDropMountUID = m.UID
						a.schedulePreferencesSave()
						a.invalidateAll()
					}
					btn.Children(func() {
						ui.Text(c, m.DisplayName).FontSize(fs(11.5)).Bold().TextColor(fg).NoWrap()
					})
				}
			})
		})
	}

	// 卡片 4：刘海样式选择（预留扩展结构，规划样式明确标注「即将推出」）
	ui.Column(c.Key("settings-notch-styles")).FillWidth().Padding(15).Gap(10).Radius(12).
		Background(ColorPaper).Border(1, ColorLine).Children(func() {
		ui.Text(c, "刘海视觉样式").FontSize(fs(13.5)).Bold().TextColor(ColorInk)
		ui.Row(c).FillWidth().Gap(10).Wrap().Children(func() {
			for _, st := range notchStyleOptions {
				st := st
				selected := np.Style == st.Key
				bdrC := ColorLine
				bdrW := float32(1)
				if selected && st.Available {
					bdrC = ColorAccent
					bdrW = 2
				}
				card := ui.Column(c.Key("notch-style-"+st.Key)).Width(190).Padding(10, 12).Gap(4).
					Radius(10).Background(ColorSurface).Border(bdrW, bdrC).Disabled(!st.Available)
				if st.Available {
					card.Cursor(ui.CursorPointer)
					if card.Clicked() {
						np.Style = st.Key
						a.schedulePreferencesSave()
						a.invalidateAll()
					}
				}
				card.Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
						ui.Text(c, st.Title).FontSize(fs(12)).Bold().TextColor(ColorInk).Grow(1).NoWrap()
						if st.ComingSoon {
							ui.Box(c).Padding(2, 6).Radius(8).Background(ColorSoft).Shrink(0).Children(func() {
								ui.Text(c, "即将推出").FontSize(fs(9.5)).TextColor(ColorTextMuted).NoWrap()
							})
						} else if selected {
							ui.Text(c, "已启用").FontSize(fs(10)).Bold().TextColor(ColorAccent).NoWrap()
						}
					})
					ui.Text(c, st.Subtitle).FontSize(fs(10.5)).Wrap().LineHeight(1.35).TextColor(ColorTextMuted)
				})
			}
		})
	})
}
