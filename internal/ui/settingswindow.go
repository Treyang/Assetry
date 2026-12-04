package appui

import (
	"github.com/egoist/mygo/ui"
)

// settingsSectionDef 描述独立设置窗口左侧导航中的一个可扩展分区。
// 后续新增外部挂载、快捷键、插件等模块时，只需在 allSettingsSections 中追加一项。
type settingsSectionDef struct {
	Kind     SettingsSectionKind
	Icon     string
	Title    string
	Subtitle string
	Render   func(a *AppController, c *ui.Context)
}

// allSettingsSections 返回独立设置窗口的 4 大可扩展分区。
func allSettingsSections() []settingsSectionDef {
	return []settingsSectionDef{
		{
			Kind:     SettingsSectionGeneral,
			Icon:     "◉",
			Title:    "通用",
			Subtitle: "本地账户、更新与资产库",
			Render:   (*AppController).renderSettingsGeneralSection,
		},
		{
			Kind:     SettingsSectionAppearance,
			Icon:     "◐",
			Title:    "外观",
			Subtitle: "主题配色、字体与字号",
			Render:   (*AppController).renderSettingsAppearanceSection,
		},
		{
			Kind:     SettingsSectionNotch,
			Icon:     "▬",
			Title:    "快捷栏",
			Subtitle: "顶部刘海行为与模块",
			Render:   (*AppController).renderSettingsNotchSection,
		},
		{
			Kind:     SettingsSectionModels,
			Icon:     "✦",
			Title:    "模型设置",
			Subtitle: "提供方、模型与规则",
			Render:   (*AppController).renderSettingsModelsSection,
		},
	}
}

// openSettingsWindow 打开并聚焦独立原生设置窗口，可选定位到指定分区（空值保留上次分区）。
func (a *AppController) openSettingsWindow(section SettingsSectionKind) {
	a.ensurePrefs()
	if section != "" {
		a.view.SettingsSection = section
	} else if a.view.SettingsSection == "" {
		a.view.SettingsSection = SettingsSectionGeneral
	}
	a.isSettingsWinOpen = true
	a.isAccountMenuOpen = false
	if a.view.SettingsSection == SettingsSectionModels {
		a.refreshSettingsModelDiskSnapshot()
		a.syncSettingsModelDrafts(false)
		a.settingsTrialCacheBump++
	}
	if a.view.SettingsSection == SettingsSectionAppearance {
		a.syncAppearanceDrafts()
		a.prefetchSystemFonts()
	}
	if a.settingsWin != nil {
		a.settingsWin.Show()
		a.settingsWin.Focus()
		a.settingsWin.Invalidate()
	}
	a.invalidateAll()
}

// resetSensitiveSettingsState 在隐藏设置窗或离开模型设置分区时立即收起明文 Key 展开态；
// 若窗口关闭且当前无未保存修改，同时退出 Key 编辑态（保留切换分区时的密码框编辑态以免打断用户输入）。
func (a *AppController) resetSensitiveSettingsState(windowHidden bool) {
	a.settingsAIShowKey = false
	if windowHidden && !a.settingsModelDirty && !a.isSettingsModelDraftModified() {
		a.settingsAIEditingKey = false
	}
}

// renderSettingsWindowView 渲染独立原生设置窗口（880×620 默认、760×500 最小，左栏 4 分区 + 右栏滚动详情）。
func (a *AppController) renderSettingsWindowView(c *ui.Context) {
	a.ensurePrefs()
	a.withModuleAppearance(AppearanceModuleSettings, func(m resolvedModuleStyle) {
		c.SetTheme(m.Theme)

		if c.Shortcut(0, ui.KeyEscape) && !c.FocusTakesText() {
			a.isSettingsWinOpen = false
			a.resetSensitiveSettingsState(true)
			if a.settingsWin != nil {
				a.settingsWin.Hide()
			}
		}

		sections := allSettingsSections()
		active := sections[0]
		for _, sec := range sections {
			if sec.Kind == a.view.SettingsSection {
				active = sec
				break
			}
		}

		tb := c.TitleBar()
		topPad := max(float32(34), tb.Height+8)

		ui.Row(c.Key("settings-win-root")).Fill().Background(ColorSurface).Children(func() {
			// 左侧可扩展分类导航栏
			ui.Column(c.Key("settings-nav")).Width(196).Shrink(0).FillHeight().
				Background(ColorPaper).Padding(topPad, 10, 14, 10).Gap(4).Children(func() {
				ui.Row(c).FillWidth().Padding(0, 8, 8, 8).AlignItems(ui.Center).DragWindow().Children(func() {
					ui.Text(c, "设置").FontSize(fs(14)).Bold().TextColor(ColorInk).Grow(1).NoWrap()
					ui.Text(c, "⌘,").FontSize(fs(10.5)).TextColor(ColorTextLight).NoWrap()
				})

				for _, sec := range sections {
					sec := sec
					isCur := sec.Kind == active.Kind
					bg := ui.Transparent
					titleC := ColorTextSecondary
					subC := ColorTextLight
					iconC := ColorMuted
					if isCur {
						bg = ColorActiveRow
						titleC = ColorInk
						subC = ColorMuted
						iconC = ColorAccent
					}
					row := ui.Row(c.Key("settings-nav-"+string(sec.Kind))).FillWidth().Padding(8, 10).Gap(8).
						AlignItems(ui.Center).Radius(8).Background(bg).Cursor(ui.CursorPointer)
					if !isCur && row.Hovered() {
						row.Background(ColorSoft)
					}
					if row.Clicked() {
						prevSec := a.view.SettingsSection
						a.view.SettingsSection = sec.Kind
						if prevSec == SettingsSectionModels && sec.Kind != SettingsSectionModels {
							a.resetSensitiveSettingsState(false)
						}
						if sec.Kind == SettingsSectionModels {
							a.refreshSettingsModelDiskSnapshot()
							a.syncSettingsModelDrafts(false)
							a.settingsTrialCacheBump++
						} else if sec.Kind == SettingsSectionAppearance {
							a.syncAppearanceDrafts()
							a.prefetchSystemFonts()
						}
					}
					row.Children(func() {
						ui.Text(c, sec.Icon).FontSize(fs(12)).Bold().TextColor(iconC).Width(16)
						ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
							t := ui.Text(c, sec.Title).FontSize(fs(12.5)).TextColor(titleC).NoWrap()
							if isCur {
								t.Bold()
							}
							ui.Text(c, sec.Subtitle).FontSize(fs(10)).TextColor(subC).SingleLine().Ellipsis("…")
						})
					})
				}

				ui.Box(c).Grow(1)
				ui.Text(c, "assetry "+a.currentAppVersion()).FontSize(fs(10.5)).TextColor(ColorTextLight).Padding(0, 8)
			})

			ui.Box(c).Width(1).Shrink(0).FillHeight().Background(ColorLine)

			// 右侧内容区（顶部留出透明拖拽条 + 滚动详情）
			ui.Column(c).Grow(1).MinWidth(0).FillHeight().Background(ColorSurface).Children(func() {
				ui.Box(c).FillWidth().Height(max(float32(18), tb.Height)).Shrink(0).DragWindow()
				ui.Scroll(c.Key("settings-scroll-" + string(active.Kind))).Grow(1).MinWidth(0).FillWidth().Children(func() {
					ui.Column(c).FillWidth().Padding(6, 24, 24, 24).AlignItems(ui.Start).Children(func() {
						ui.Column(c).FillWidth().MaxWidth(640).Gap(14).Children(func() {
							if loadErr := a.preferencesLoadError(); loadErr != "" {
								a.renderSettingsWarnBox(c, "settings-prefs-corrupt-warn", loadErr)
							}
							active.Render(a, c)
						})
					})
				})
			})
		})
	})
}

// --- 共享设置窗基础视觉积木（全部统一使用 fs() 字号） ---

func renderSettingsSectionHeader(c *ui.Context, title, desc string) {
	ui.Column(c).FillWidth().Gap(3).Children(func() {
		ui.Text(c, title).FontSize(fs(16)).Bold().TextColor(ColorInk)
		ui.Text(c, desc).FontSize(fs(12)).Wrap().LineHeight(1.45).TextColor(ColorTextMuted)
	})
}

func renderSettingsKVRow(c *ui.Context, label, value string) {
	ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(fs(12)).TextColor(ColorTextMuted).Grow(1)
		ui.Text(c, value).FontSize(fs(12)).Bold().TextColor(ColorInk).NoWrap()
	})
}

func renderSettingsTogglePill(c *ui.Context, key string, enabled bool, onToggle func()) {
	bg := ColorSoft
	fg := ColorTextSecondary
	lbl := "已关闭"
	if enabled {
		bg = ColorAccent
		fg = ColorAccentText
		lbl = "已开启"
	}
	btn := ui.Box(c.Key(key)).Shrink(0).Padding(5, 13).Radius(14).Background(bg).Cursor(ui.CursorPointer)
	if btn.Clicked() {
		onToggle()
	}
	btn.Children(func() {
		ui.Text(c, lbl).FontSize(fs(11.5)).Bold().TextColor(fg).NoWrap()
	})
}

func (a *AppController) renderSettingsFeedbackBox(c *ui.Context, key, text string, isErr bool) {
	bg := ColorSurface
	bdr := ColorLine
	fg := ColorTextSecondary
	if isErr {
		bg = ColorDangerBg
		bdr = ColorDangerBorder
		fg = ColorDangerText
	}
	ui.Box(c.Key(key)).FillWidth().Padding(9, 12).Radius(8).Background(bg).Border(1, bdr).Children(func() {
		ui.Text(c, text).FontSize(fs(11.5)).Wrap().LineHeight(1.4).TextColor(fg)
	})
}

func (a *AppController) renderSettingsWarnBox(c *ui.Context, key, text string) {
	ui.Box(c.Key(key)).FillWidth().Padding(9, 12).Radius(8).Background(ColorWarnBg).Border(1, ColorWarnBorder).Children(func() {
		ui.Text(c, text).FontSize(fs(11.5)).Wrap().LineHeight(1.4).TextColor(ColorWarnAccent)
	})
}
