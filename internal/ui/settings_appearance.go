package appui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
)

// syncAppearanceDrafts 把当前生效的外观偏好同步到外观页输入框草稿，清空旧报错。
func (a *AppController) syncAppearanceDrafts() {
	a.ensurePrefs()
	a.appearancePrimaryDraft = a.prefs.Appearance.PrimaryHex
	a.appearanceSurfaceDraft = a.prefs.Appearance.SurfaceHex
	a.appearanceFontDraft = a.prefs.Appearance.FontFamily
	a.appearancePrimaryErr = ""
	a.appearanceSurfaceErr = ""
	a.appearanceDraftSynced = true
}

// renderSettingsAppearanceSection 渲染独立设置窗口「外观」分区：
//   - 4 套预设主题色卡（含墨玉暗夜）；
//   - 主色/背景色预设色板 + 原生调色盘（ui.ColorWell）+ #RRGGBB 输入（非法值红框提示且绝不应用）；
//   - 紧凑单行「字号大小」像素调节器（[ 13 ] px ⌄ 下拉切档，支持 10~18px）；
//   - 系统字体后台拉取筛选 + 手填兜底；
//   - 恢复默认按钮（修改实时刷新主窗与设置窗，顶部刘海配色与字号保持独立）。
func (a *AppController) renderSettingsAppearanceSection(c *ui.Context) {
	a.ensurePrefs()
	if !a.appearanceDraftSynced {
		a.syncAppearanceDrafts()
	}
	a.prefetchSystemFonts()

	renderSettingsSectionHeader(c, "外观", "实时定制主窗口与设置窗口的主题配色、字体与字号大小；顶部刘海快捷栏保持独立深炭外观。")

	// 卡片 1：4 套预设主题色卡
	ui.Column(c.Key("settings-appearance-presets")).FillWidth().Padding(15).Gap(10).Radius(12).
		Background(ColorPaper).Border(1, ColorLine).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Text(c, "主题预设").FontSize(fs(13.5)).Bold().TextColor(ColorInk).Grow(1)
			resetBtn := ui.Box(c.Key("appearance-reset-default")).Padding(5, 11).Radius(7).
				Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
			if resetBtn.Clicked() {
				a.prefs.Appearance = DefaultAppearancePrefs()
				a.appearanceFontSizeMenuOpen = false
				a.syncAppearanceDrafts()
				_ = a.applyCurrentAppearance()
				a.schedulePreferencesSave()
			}
			resetBtn.Children(func() {
				ui.Text(c, "恢复默认").FontSize(fs(11.5)).Bold().TextColor(ColorInk).NoWrap()
			})
		})

		ui.Row(c).FillWidth().Gap(10).Wrap().Children(func() {
			for _, preset := range appearancePresets {
				preset := preset
				isSelected := a.prefs.Appearance.Preset == preset.Key &&
					strings.TrimSpace(a.prefs.Appearance.PrimaryHex) == "" &&
					strings.TrimSpace(a.prefs.Appearance.SurfaceHex) == ""
				bdrC := ColorLine
				bdrW := float32(1)
				if isSelected {
					bdrC = ColorAccent
					bdrW = 2
				}
				card := ui.Column(c.Key("appearance-preset-"+preset.Key)).Width(142).Padding(10).Gap(7).
					Radius(10).Background(ColorSurface).Border(bdrW, bdrC).Cursor(ui.CursorPointer)
				if card.Clicked() {
					a.prefs.Appearance.Preset = preset.Key
					a.prefs.Appearance.PrimaryHex = ""
					a.prefs.Appearance.SurfaceHex = ""
					a.appearancePrimaryDraft = ""
					a.appearanceSurfaceDraft = ""
					a.appearancePrimaryErr = ""
					a.appearanceSurfaceErr = ""
					_ = a.applyCurrentAppearance()
					a.schedulePreferencesSave()
				}
				card.Children(func() {
					// 迷你双色预览块
					ui.Row(c).FillWidth().Height(28).Radius(6).Clip().Border(1, ColorLine).Children(func() {
						ui.Box(c).Grow(1).FillHeight().Background(ui.Hex(preset.PaperHex))
						ui.Box(c).Grow(1).FillHeight().Background(ui.Hex(preset.SurfaceHex))
						ui.Box(c).Width(22).FillHeight().Background(ui.Hex(preset.AccentHex))
					})
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(4).Children(func() {
						ui.Text(c, preset.Title).FontSize(fs(12)).Bold().TextColor(ColorInk).Grow(1).NoWrap()
						if preset.Dark {
							ui.Text(c, "暗夜").FontSize(fs(9.5)).Bold().TextColor(ColorAccent).NoWrap()
						}
					})
					ui.Text(c, preset.Subtitle).FontSize(fs(10)).TextColor(ColorTextMuted).SingleLine().Ellipsis("…")
				})
			}
		})
	})

	// 卡片 2：自定义主色与背景色（预设色板 + 调色盘 + #RRGGBB 输入）
	ui.Column(c.Key("settings-appearance-colors")).FillWidth().Padding(15).Gap(12).Radius(12).
		Background(ColorPaper).Border(1, ColorLine).Children(func() {
		ui.Text(c, "自定义主色与背景色").FontSize(fs(13.5)).Bold().TextColor(ColorInk)

		// 主色
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, "强调主色（调色盘或 #RRGGBB，留空跟随预设）").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary).Grow(1)
				if strings.TrimSpace(a.appearancePrimaryDraft) != "" {
					clr := ui.Box(c.Key("appearance-primary-clear")).Padding(2, 8).Radius(6).
						Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
					if clr.Clicked() {
						a.appearancePrimaryDraft = ""
						a.appearancePrimaryErr = ""
						a.prefs.Appearance.PrimaryHex = ""
						_ = a.applyCurrentAppearance()
						a.schedulePreferencesSave()
					}
					clr.Children(func() {
						ui.Text(c, "跟随预设").FontSize(fs(10.5)).TextColor(ColorTextMuted).NoWrap()
					})
				}
			})
			ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				for _, sw := range primaryColorSwatches {
					sw := sw
					isActive := strings.EqualFold(strings.TrimSpace(a.prefs.Appearance.PrimaryHex), sw.Hex)
					bdrC := ColorLine
					bdrW := float32(1)
					if isActive {
						bdrC = ColorInk
						bdrW = 2
					}
					pill := ui.Row(c.Key("primary-sw-"+sw.Hex)).Padding(4, 8).Gap(5).AlignItems(ui.Center).
						Radius(12).Background(ColorSurface).Border(bdrW, bdrC).Cursor(ui.CursorPointer)
					if pill.Clicked() {
						a.applyCustomPrimaryHex(sw.Hex)
					}
					pill.Children(func() {
						ui.Box(c).Size(12, 12).Radius(6).Background(ui.Hex(sw.Hex))
						ui.Text(c, sw.Label).FontSize(fs(10.5)).TextColor(ColorInk).NoWrap()
					})
				}
			})
			// 调色盘 + #RRGGBB 输入同行，支持可视调色与精准输入
			primaryColor := ColorAccent
			if parsed, _, err := parseHexColor(a.prefs.Appearance.PrimaryHex); err == nil {
				primaryColor = parsed
			}
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				well := ui.ColorWell(c.Key("appearance-primary-well"), &primaryColor).
					Label("主色调色盘").Tooltip("调色盘自定义主色")
				if well.Changed() {
					a.applyCustomPrimaryHex(formatHexColor(primaryColor))
				}
				pIn := ui.TextInput(c.Key("appearance-primary-hex"), &a.appearancePrimaryDraft).
					Placeholder("#C66142（留空跟随预设）").FontSize(fs(12)).Grow(1).MinWidth(0)
				if a.appearancePrimaryErr != "" {
					pIn.Border(1.5, ColorDanger)
				}
				if pIn.Changed() {
					a.applyCustomPrimaryHex(a.appearancePrimaryDraft)
				}
			})
			if a.appearancePrimaryErr != "" {
				ui.Text(c, a.appearancePrimaryErr).FontSize(fs(11)).Wrap().TextColor(ColorDangerText)
			}
		})

		ui.Box(c).FillWidth().Height(1).Background(ColorLine)

		// 背景色
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, "窗口背景色（调色盘或 #RRGGBB，留空跟随预设）").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary).Grow(1)
				if strings.TrimSpace(a.appearanceSurfaceDraft) != "" {
					clr := ui.Box(c.Key("appearance-surface-clear")).Padding(2, 8).Radius(6).
						Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
					if clr.Clicked() {
						a.appearanceSurfaceDraft = ""
						a.appearanceSurfaceErr = ""
						a.prefs.Appearance.SurfaceHex = ""
						_ = a.applyCurrentAppearance()
						a.schedulePreferencesSave()
					}
					clr.Children(func() {
						ui.Text(c, "跟随预设").FontSize(fs(10.5)).TextColor(ColorTextMuted).NoWrap()
					})
				}
			})
			ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				for _, sw := range surfaceColorSwatches {
					sw := sw
					isActive := strings.EqualFold(strings.TrimSpace(a.prefs.Appearance.SurfaceHex), sw.Hex)
					bdrC := ColorLine
					bdrW := float32(1)
					if isActive {
						bdrC = ColorInk
						bdrW = 2
					}
					pill := ui.Row(c.Key("surface-sw-"+sw.Hex)).Padding(4, 8).Gap(5).AlignItems(ui.Center).
						Radius(12).Background(ColorSurface).Border(bdrW, bdrC).Cursor(ui.CursorPointer)
					if pill.Clicked() {
						a.applyCustomSurfaceHex(sw.Hex)
					}
					pill.Children(func() {
						ui.Box(c).Size(12, 12).Radius(6).Background(ui.Hex(sw.Hex)).Border(1, ColorLine)
						ui.Text(c, sw.Label).FontSize(fs(10.5)).TextColor(ColorInk).NoWrap()
					})
				}
			})
			// 调色盘 + #RRGGBB 输入同行，支持可视调色与精准输入
			surfaceColor := ColorPaper
			if parsed, _, err := parseHexColor(a.prefs.Appearance.SurfaceHex); err == nil {
				surfaceColor = parsed
			}
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				well := ui.ColorWell(c.Key("appearance-surface-well"), &surfaceColor).
					Label("背景色调色盘").Tooltip("调色盘自定义背景色")
				if well.Changed() {
					a.applyCustomSurfaceHex(formatHexColor(surfaceColor))
				}
				sIn := ui.TextInput(c.Key("appearance-surface-hex"), &a.appearanceSurfaceDraft).
					Placeholder("#F5F3EE（留空跟随预设）").FontSize(fs(12)).Grow(1).MinWidth(0)
				if a.appearanceSurfaceErr != "" {
					sIn.Border(1.5, ColorDanger)
				}
				if sIn.Changed() {
					a.applyCustomSurfaceHex(a.appearanceSurfaceDraft)
				}
			})
			if a.appearanceSurfaceErr != "" {
				ui.Text(c, a.appearanceSurfaceErr).FontSize(fs(11)).Wrap().TextColor(ColorDangerText)
			}
		})
	})

	// 卡片 3：字号大小（紧凑单行调节器：[ 13 ] px ⌄，点击展开常用像素档位）
	curPx := fontSizePxFromScale(a.prefs.Appearance.FontScale)
	ui.Row(c.Key("settings-appearance-scale")).FillWidth().Padding(14, 15).Gap(12).Radius(12).
		Background(ColorPaper).Border(1, ColorLine).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, "字号大小").FontSize(fs(13.5)).Bold().TextColor(ColorInk)
			ui.Text(c, "调整主界面与设置窗口基准字号").FontSize(fs(11.5)).TextColor(ColorTextMuted)
		})

		trig := ui.Row(c.Key("appearance-fontsize-trigger")).Shrink(0).Gap(6).AlignItems(ui.Center).
			Cursor(ui.CursorPointer).Tooltip("切换字号大小")
		if trig.Clicked() {
			a.appearanceFontSizeMenuOpen = !a.appearanceFontSizeMenuOpen
		}
		trig.Children(func() {
			ui.Box(c).Width(46).Height(30).Radius(8).Background(ColorSurface).Border(1, ColorLine).Center().Children(func() {
				ui.Text(c, fmt.Sprintf("%d", curPx)).FontSize(fs(12.5)).Bold().TextColor(ColorInk).NoWrap()
			})
			ui.Text(c, "px").FontSize(fs(12)).TextColor(ColorTextMuted).NoWrap()
			ui.Text(c, "⌄").FontSize(fs(12)).TextColor(ColorTextMuted).NoWrap()
		})

		ui.Popover(c.Key("appearance-fontsize-popover"), trig, &a.appearanceFontSizeMenuOpen, func() {
			ui.Column(c).Width(112).Padding(6).Gap(2).Radius(10).Background(ColorSurface).Border(1, ColorLine).Children(func() {
				for _, px := range []int{10, 11, 12, 13, 14, 15, 16, 18} {
					px := px
					isCur := px == curPx
					bg := ui.Transparent
					fg := ColorInk
					if isCur {
						bg = ColorAccentSoft
						fg = ColorAccent
					}
					item := ui.Row(c.Key(fmt.Sprintf("fontsize-opt-%d", px))).FillWidth().Padding(5, 10).Radius(7).
						Background(bg).AlignItems(ui.Center).Cursor(ui.CursorPointer)
					if item.Clicked() {
						a.prefs.Appearance.FontScale = fontScaleFromPx(px)
						a.appearanceFontSizeMenuOpen = false
						_ = a.applyCurrentAppearance()
						a.schedulePreferencesSave()
					}
					item.Children(func() {
						ui.Text(c, fmt.Sprintf("%d px", px)).FontSize(fs(12)).Bold().TextColor(fg).Grow(1).NoWrap()
						if isCur {
							ui.Text(c, "✓").FontSize(fs(11)).Bold().TextColor(fg).NoWrap()
						}
					})
				}
			})
		})
	})

	// 卡片 4：字体家族选择（后台拉取系统字体筛选 + 手填兜底）
	ui.Column(c.Key("settings-appearance-font")).FillWidth().Padding(15).Gap(10).Radius(12).
		Background(ColorPaper).Border(1, ColorLine).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, "界面字体").FontSize(fs(13.5)).Bold().TextColor(ColorInk)
				curFont := strings.TrimSpace(a.prefs.Appearance.FontFamily)
				if curFont == "" {
					curFont = "跟随系统默认"
				}
				ui.Text(c, "当前字体："+curFont).FontSize(fs(11.5)).TextColor(ColorTextMuted)
			})
			if strings.TrimSpace(a.prefs.Appearance.FontFamily) != "" {
				sysBtn := ui.Box(c.Key("appearance-font-system")).Shrink(0).Padding(5, 10).Radius(7).
					Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
				if sysBtn.Clicked() {
					a.prefs.Appearance.FontFamily = ""
					a.appearanceFontDraft = ""
					_ = a.applyCurrentAppearance()
					a.schedulePreferencesSave()
				}
				sysBtn.Children(func() {
					ui.Text(c, "恢复系统默认").FontSize(fs(11)).TextColor(ColorInk).NoWrap()
				})
			}
		})

		// 手动输入字体名兜底
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			fIn := ui.TextInput(c.Key("appearance-font-manual"), &a.appearanceFontDraft).
				Placeholder("手动输入字体名（如 PingFang SC / SF Pro），留空走系统默认").
				FontSize(fs(12)).Grow(1).MinWidth(0)
			if fIn.Submitted() {
				a.prefs.Appearance.FontFamily = strings.TrimSpace(a.appearanceFontDraft)
				_ = a.applyCurrentAppearance()
				a.schedulePreferencesSave()
			}
			applyBtn := ui.Box(c.Key("appearance-font-apply")).Shrink(0).Padding(7, 12).Radius(8).
				Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
			if applyBtn.Clicked() {
				a.prefs.Appearance.FontFamily = strings.TrimSpace(a.appearanceFontDraft)
				_ = a.applyCurrentAppearance()
				a.schedulePreferencesSave()
			}
			applyBtn.Children(func() {
				ui.Text(c, "应用字体").FontSize(fs(11.5)).Bold().TextColor(ColorInk).NoWrap()
			})
		})

		// 后台预取的系统字体列表筛选
		fonts, loaded := a.cachedSystemFonts()
		if !loaded {
			ui.Text(c, "正在后台读取本机已安装字体列表…（可先在上方手动填写字体名）").
				FontSize(fs(11)).TextColor(ColorTextLight)
		} else if len(fonts) > 0 {
			ui.TextInput(c.Key("appearance-font-search"), &a.appearanceFontSearch).
				Placeholder("筛选本机字体（如 PingFang / Noto / Menlo）…").FontSize(fs(11.5)).FillWidth()

			q := strings.ToLower(strings.TrimSpace(a.appearanceFontSearch))
			matched := make([]string, 0, 24)
			for _, name := range fonts {
				if q != "" && !strings.Contains(strings.ToLower(name), q) {
					continue
				}
				matched = append(matched, name)
				if len(matched) >= 24 {
					break
				}
			}
			if len(matched) == 0 {
				ui.Text(c, "未匹配到本机字体，可直接在上方手动输入字体名称。").FontSize(fs(11)).TextColor(ColorTextLight)
			} else {
				ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
					for _, fam := range matched {
						fam := fam
						isSel := strings.EqualFold(strings.TrimSpace(a.prefs.Appearance.FontFamily), fam)
						bg := ColorSurface
						fg := ColorTextSecondary
						bdr := ColorLine
						if isSel {
							bg = ColorAccentSoft
							fg = ColorAccent
							bdr = ColorAccent
						}
						chip := ui.Box(c.Key("sys-font-"+fam)).Padding(4, 9).Radius(12).
							Background(bg).Border(1, bdr).Cursor(ui.CursorPointer)
						if chip.Clicked() {
							a.prefs.Appearance.FontFamily = fam
							a.appearanceFontDraft = fam
							_ = a.applyCurrentAppearance()
							a.schedulePreferencesSave()
						}
						chip.Children(func() {
							ui.Text(c, fam).FontSize(fs(11)).TextColor(fg).NoWrap()
						})
					}
				})
			}
		}
	})
}

func (a *AppController) applyCustomPrimaryHex(raw string) {
	trimmed := strings.TrimSpace(raw)
	a.appearancePrimaryDraft = raw
	if trimmed == "" {
		a.appearancePrimaryErr = ""
		a.prefs.Appearance.PrimaryHex = ""
		_ = a.applyCurrentAppearance()
		a.schedulePreferencesSave()
		return
	}
	_, norm, err := parseHexColor(trimmed)
	if err != nil {
		a.appearancePrimaryErr = err.Error()
		a.invalidateAll()
		return
	}
	candidate := a.prefs.Appearance
	candidate.PrimaryHex = norm
	if err := applyAppearance(candidate); err != nil {
		a.appearancePrimaryErr = err.Error()
		a.invalidateAll()
		return
	}
	a.appearancePrimaryErr = ""
	a.appearancePrimaryDraft = norm
	a.prefs.Appearance.PrimaryHex = norm
	_ = a.applyCurrentAppearance()
	a.schedulePreferencesSave()
}

func (a *AppController) applyCustomSurfaceHex(raw string) {
	trimmed := strings.TrimSpace(raw)
	a.appearanceSurfaceDraft = raw
	if trimmed == "" {
		a.appearanceSurfaceErr = ""
		a.prefs.Appearance.SurfaceHex = ""
		_ = a.applyCurrentAppearance()
		a.schedulePreferencesSave()
		return
	}
	_, norm, err := parseHexColor(trimmed)
	if err != nil {
		a.appearanceSurfaceErr = err.Error()
		a.invalidateAll()
		return
	}
	candidate := a.prefs.Appearance
	candidate.SurfaceHex = norm
	if err := applyAppearance(candidate); err != nil {
		a.appearanceSurfaceErr = err.Error()
		a.invalidateAll()
		return
	}
	a.appearanceSurfaceErr = ""
	a.appearanceSurfaceDraft = norm
	a.prefs.Appearance.SurfaceHex = norm
	_ = a.applyCurrentAppearance()
	a.schedulePreferencesSave()
}
