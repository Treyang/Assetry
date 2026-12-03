package appui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"assetry/internal/core"
	"github.com/egoist/mygo/ui"
)

// updateService 返回当前注入的软件更新服务；生产默认返回诚实的 UnconfiguredUpdateService。
func (a *AppController) updateService() core.UpdateService {
	if a.updateSvc != nil {
		return a.updateSvc
	}
	return core.UnconfiguredUpdateService{}
}

// currentAppVersion 返回当前构建版本号字符串。
func (a *AppController) currentAppVersion() string {
	v := strings.TrimSpace(a.updateService().CurrentVersion())
	if v == "" {
		return core.AppVersion
	}
	return v
}

// checkForUpdates 异步调用 UpdateService.Check，并在主窗横幅与设置页如实反馈状态。
// 对 ErrUpdateFeedNotConfigured 绝不伪造「已是最新版」或假进度条。
func (a *AppController) checkForUpdates() {
	if a.quitting || a.updateInFlight {
		return
	}
	svc := a.updateService()
	ver := a.currentAppVersion()

	a.updateGen++
	gen := a.updateGen
	a.updateInFlight = true
	a.updatePhase = core.UpdatePhaseChecking
	a.updateStatusText = fmt.Sprintf("正在检查更新（当前版本 %s）…", ver)
	if a.view != nil {
		a.view.MainBannerToast = a.updateStatusText
	}
	a.invalidateAll()

	dispatch := a.updateDispatch
	win := a.ocrDispatchWindow()

	runCheck := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		info, hasUpdate, err := svc.Check(ctx)

		finish := func() {
			if a.quitting || gen != a.updateGen {
				return
			}
			a.updateInFlight = false
			switch {
			case errors.Is(err, core.ErrUpdateFeedNotConfigured):
				a.updatePhase = core.UpdatePhaseUnconfigured
				a.updateStatusText = fmt.Sprintf("软件更新服务尚未接入（当前版本 %s），暂无法在线检查更新", ver)
			case err != nil:
				a.updatePhase = core.UpdatePhaseFailed
				a.updateStatusText = fmt.Sprintf("检查更新失败（当前版本 %s）：%s", ver, err.Error())
			case hasUpdate:
				a.updatePhase = core.UpdatePhaseAvailable
				nextVer := strings.TrimSpace(info.Version)
				if nextVer == "" {
					nextVer = "新版本"
				}
				a.updateStatusText = fmt.Sprintf("发现新版本 %s（当前版本 %s）", nextVer, ver)
			default:
				a.updatePhase = core.UpdatePhaseUpToDate
				a.updateStatusText = fmt.Sprintf("当前版本 %s 已是最新", ver)
			}
			if a.view != nil {
				a.view.MainBannerToast = a.updateStatusText
			}
			a.invalidateAll()
		}

		if dispatch != nil {
			dispatch(finish)
		} else if win != nil {
			win.Update(finish)
		} else {
			finish()
		}
	}

	if dispatch != nil || win != nil {
		go runCheck()
	} else {
		runCheck()
	}
}

// renderSidebarAccountFooter 渲染侧栏底部一行组合条（位于 sidebar-scroll 之外）：
//   - 左侧 Grow(1)：本地账户卡片，点击向上弹出圆角浮层卡片菜单；
//   - 最右侧 30×30：独立「软件更新」图标按钮。
func (a *AppController) renderSidebarAccountFooter(c *ui.Context) {
	a.ensurePrefs()
	acc := a.prefs.Account

	ui.Row(c.Key("sidebar-account-footer")).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		// 左侧本地账户卡片 + 向上弹出圆角菜单（ui.MenuBase 自动置于顶层 Overlay，不被侧栏滚动区裁剪）
		m := ui.MenuBase(c.Key("sidebar-account-menu"), &a.isAccountMenuOpen)
		m.Trigger.Grow(1).MinWidth(0).Height(38).Padding(0, 8).Radius(9).
			Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
		if m.Trigger.Hovered() || a.isAccountMenuOpen {
			m.Trigger.Background(ColorSoft)
		}
		m.Trigger.Children(func() {
			ui.Row(c).Fill().Gap(7).AlignItems(ui.Center).Children(func() {
				// 圆形首字配色头像
				ui.Box(c).Size(24, 24).Shrink(0).Radius(12).
					Background(accountAvatarColor(acc.AvatarTone)).Center().Children(func() {
					ui.Text(c, accountDisplayInitials(acc)).FontSize(fs(10.5)).Bold().TextColor(ColorNotchWhite).NoWrap()
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, acc.DisplayName).FontSize(fs(11.5)).Bold().TextColor(ColorInk).SingleLine().Ellipsis("…")
					ui.Text(c, accountSubtitle(acc)).FontSize(fs(9.5)).TextColor(ColorMuted).SingleLine().Ellipsis("…")
				})
				chevron := "⌄"
				if a.isAccountMenuOpen {
					chevron = "⌃"
				}
				ui.Text(c, chevron).FontSize(fs(10)).TextColor(ColorMuted).Shrink(0).NoWrap()
			})
		})

		m.Popup(func(panel ui.Element) {
			panel.AttachTo(m.Trigger, ui.AnchorTopLeft, ui.AnchorBottomLeft).
				Margin(0, 0, 6, 0).Width(212).Padding(6).Radius(12).
				Background(ColorSurface).Border(1, ColorLine).
				Shadow(0, 6, 18, 0, ui.RGBA(0, 0, 0, 0.14))

			// 顶部本地账户信息头（非菜单可选项）
			ui.Column(c.Key("account-menu-header")).FillWidth().Padding(6, 8, 7, 8).Gap(2).Children(func() {
				ui.Text(c, acc.DisplayName).FontSize(fs(12.5)).Bold().TextColor(ColorInk).SingleLine().Ellipsis("…")
				sub := accountSubtitle(acc)
				if strings.TrimSpace(acc.Role) != "" && strings.TrimSpace(acc.Email) != "" {
					sub = acc.Role + " · " + acc.Email
				}
				ui.Text(c, sub).FontSize(fs(10.5)).TextColor(ColorMuted).SingleLine().Ellipsis("…")
			})
			ui.Box(c).FillWidth().Height(1).Margin(1, 4, 4, 4).Background(ColorLine)

			// 菜单项 1：设置（右侧灰字 ⌘,）
			settingsItem := m.Item().FillWidth().Padding(7, 9).Radius(7).Cursor(ui.CursorPointer)
			if settingsItem.Highlighted() || settingsItem.Hovered() {
				settingsItem.Background(ColorSoft)
			}
			settingsItem.Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "⚙").FontSize(fs(11.5)).TextColor(ColorAccent).Shrink(0)
					ui.Text(c, "设置").FontSize(fs(12)).TextColor(ColorInk).Grow(1).NoWrap()
					ui.Text(c, "⌘,").FontSize(fs(10.5)).TextColor(ColorTextLight).Shrink(0).NoWrap()
				})
			})
			if settingsItem.Clicked() {
				a.openSettingsWindow("")
			}

			// 菜单项 2：重新扫描（库只读 / 离线 / 未绑定时置灰并附说明）
			rescanDisabled := false
			rescanHint := ""
			switch {
			case a.store == nil || !a.store.HasActiveLibrary():
				rescanDisabled = true
				rescanHint = "未绑定库"
			case a.store.IsLibraryDisconnected:
				rescanDisabled = true
				rescanHint = "已离线"
			case a.store.IsLibraryReadOnly:
				rescanDisabled = true
				rescanHint = "只读不可扫描"
			}
			rescanItem := m.Item().FillWidth().Padding(7, 9).Radius(7).Disabled(rescanDisabled)
			if !rescanDisabled {
				rescanItem.Cursor(ui.CursorPointer)
				if rescanItem.Highlighted() || rescanItem.Hovered() {
					rescanItem.Background(ColorSoft)
				}
			}
			rescanItem.Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					iconC := ColorAccent
					txtC := ColorInk
					if rescanDisabled {
						iconC = ColorTextLight
						txtC = ColorTextMuted
					}
					ui.Text(c, "↻").FontSize(fs(11.5)).TextColor(iconC).Shrink(0)
					ui.Text(c, "重新扫描").FontSize(fs(12)).TextColor(txtC).Grow(1).NoWrap()
					if rescanHint != "" {
						ui.Text(c, rescanHint).FontSize(fs(10)).TextColor(ColorTextLight).Shrink(0).NoWrap()
					}
				})
			})
			if !rescanDisabled && rescanItem.Clicked() {
				a.rescanLibrary()
			}

			ui.Box(c).FillWidth().Height(1).Margin(4, 4, 4, 4).Background(ColorLine)

			// 菜单项 3：切换资产库…
			switchItem := m.Item().FillWidth().Padding(7, 9).Radius(7).Cursor(ui.CursorPointer)
			if switchItem.Highlighted() || switchItem.Hovered() {
				switchItem.Background(ColorSoft)
			}
			switchItem.Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "◫").FontSize(fs(11.5)).TextColor(ColorMuted).Shrink(0)
					ui.Text(c, "切换资产库…").FontSize(fs(12)).TextColor(ColorInk).Grow(1).NoWrap()
				})
			})
			if switchItem.Clicked() {
				a.openOnboardingWindow()
			}
		})

		// 最右侧 30×30 独立「软件更新」图标按钮
		updateTip := fmt.Sprintf("检查软件更新（当前版本 %s）", a.currentAppVersion())
		if strings.TrimSpace(a.updateStatusText) != "" {
			updateTip = a.updateStatusText
		}
		updateIcon := "↑"
		iconC := ColorInk
		dotColor := ui.Transparent
		switch a.updatePhase {
		case core.UpdatePhaseChecking:
			updateIcon = "…"
			iconC = ColorAccent
		case core.UpdatePhaseAvailable:
			iconC = ColorAccent
			dotColor = ColorAccent
		case core.UpdatePhaseUnconfigured, core.UpdatePhaseFailed:
			iconC = ColorMuted
			dotColor = ColorWarnAccent
		case core.UpdatePhaseUpToDate:
			iconC = ColorOnline
		}

		updBtn := ui.Box(c.Key("sidebar-update-btn")).Size(30, 30).Shrink(0).Radius(8).
			Background(ColorSurface).Border(1, ColorLine).Center().Cursor(ui.CursorPointer).
			Tooltip(updateTip)
		if updBtn.Hovered() {
			updBtn.Background(ColorSoft)
		}
		if updBtn.Clicked() {
			a.checkForUpdates()
		}
		updBtn.Children(func() {
			ui.Text(c, updateIcon).FontSize(fs(12.5)).Bold().TextColor(iconC).NoWrap()
			if dotColor.A > 0 {
				ui.Box(c).Absolute().Top(4).Right(4).Size(5, 5).Radius(2.5).Background(dotColor)
			}
		})
	})
}
