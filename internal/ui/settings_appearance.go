package appui

import (
	"fmt"
	"math"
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
	a.syncSelectedModuleAppearanceDrafts()
}

func (a *AppController) selectedAppearanceModuleKey() string {
	if isValidAppearanceModuleKey(a.appearanceModuleSelected) {
		return a.appearanceModuleSelected
	}
	return AppearanceModuleSidebar
}

func (a *AppController) syncSelectedModuleAppearanceDrafts() {
	a.ensurePrefs()
	key := a.selectedAppearanceModuleKey()
	a.appearanceModuleSelected = key
	var ov ModuleAppearancePrefs
	if a.prefs.Appearance.Modules != nil {
		ov = a.prefs.Appearance.Modules[key]
	}
	a.appearanceModuleFontDraft = ov.FontFamily
	a.appearanceModuleBgDraft = ov.BgHex
	a.appearanceModuleSurfDraft = ov.SurfaceHex
	a.appearanceModuleTextDraft = ov.TextHex
	a.appearanceModuleAccDraft = ov.AccentHex
	a.appearanceModuleBgErr = ""
	a.appearanceModuleSurfErr = ""
	a.appearanceModuleTextErr = ""
	a.appearanceModuleAccErr = ""
}

// renderSettingsAppearanceSection 渲染独立设置窗口「外观」分区：
//   - 4 套预设主题色卡（含墨玉暗夜）；
//   - 主色/背景色预设色板 + #RRGGBB 自定义输入（非法值红框提示且绝不应用）；
//   - 系统字体后台拉取筛选 + 手填兜底；
//   - 三档全局字号缩放（紧凑 0.9x / 标准 1.0x / 舒展 1.1x）；
//   - 恢复默认按钮（修改实时刷新主窗与设置窗，顶部刘海配色与字号保持独立）。
func (a *AppController) renderSettingsAppearanceSection(c *ui.Context) {
	a.ensurePrefs()
	if !a.appearanceDraftSynced {
		a.syncAppearanceDrafts()
	}
	a.prefetchSystemFonts()

	renderSettingsSectionHeader(c, "外观", "实时定制主窗口与设置窗口的主题配色、字体与字号比例；顶部刘海快捷栏保持独立深炭外观。")

	// 卡片 1：4 套预设主题色卡
	ui.Column(c.Key("settings-appearance-presets")).FillWidth().Padding(15).Gap(10).Radius(12).
		Background(ColorPaper).Border(1, ColorLine).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Text(c, "主题预设").FontSize(fs(13.5)).Bold().TextColor(ColorInk).Grow(1)
			resetBtn := ui.Box(c.Key("appearance-reset-default")).Padding(5, 11).Radius(7).
				Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
			if resetBtn.Clicked() {
				a.prefs.Appearance = DefaultAppearancePrefs()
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

	// 卡片 2：自定义主色与背景色（预设色板 + #RRGGBB 输入）
	ui.Column(c.Key("settings-appearance-colors")).FillWidth().Padding(15).Gap(12).Radius(12).
		Background(ColorPaper).Border(1, ColorLine).Children(func() {
		ui.Text(c, "自定义主色与背景色").FontSize(fs(13.5)).Bold().TextColor(ColorInk)

		// 主色
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, "强调主色（#RRGGBB，留空跟随预设）").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary).Grow(1)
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
			pIn := ui.TextInput(c.Key("appearance-primary-hex"), &a.appearancePrimaryDraft).
				Placeholder("#C66142（留空跟随预设）").FontSize(fs(12)).FillWidth()
			if a.appearancePrimaryErr != "" {
				pIn.Border(1.5, ColorDanger)
			}
			if pIn.Changed() {
				a.applyCustomPrimaryHex(a.appearancePrimaryDraft)
			}
			if a.appearancePrimaryErr != "" {
				ui.Text(c, a.appearancePrimaryErr).FontSize(fs(11)).Wrap().TextColor(ColorDangerText)
			}
		})

		ui.Box(c).FillWidth().Height(1).Background(ColorLine)

		// 背景色
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, "窗口背景色（#RRGGBB，留空跟随预设）").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary).Grow(1)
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
			sIn := ui.TextInput(c.Key("appearance-surface-hex"), &a.appearanceSurfaceDraft).
				Placeholder("#F5F3EE（留空跟随预设）").FontSize(fs(12)).FillWidth()
			if a.appearanceSurfaceErr != "" {
				sIn.Border(1.5, ColorDanger)
			}
			if sIn.Changed() {
				a.applyCustomSurfaceHex(a.appearanceSurfaceDraft)
			}
			if a.appearanceSurfaceErr != "" {
				ui.Text(c, a.appearanceSurfaceErr).FontSize(fs(11)).Wrap().TextColor(ColorDangerText)
			}
		})
	})

	// 卡片 3：字号三档切换（紧凑 0.9x / 标准 1.0x / 舒展 1.1x）
	ui.Column(c.Key("settings-appearance-scale")).FillWidth().Padding(15).Gap(10).Radius(12).
		Background(ColorPaper).Border(1, ColorLine).Children(func() {
		ui.Column(c).FillWidth().Gap(2).Children(func() {
			ui.Text(c, "全局字号比例").FontSize(fs(13.5)).Bold().TextColor(ColorInk)
			ui.Text(c, "同步缩放主窗口、帖子流与设置窗口全部文字，顶部刘海保持固定紧凑排版。").
				FontSize(fs(11.5)).Wrap().TextColor(ColorTextMuted)
		})

		scaleOpts := []struct {
			Key   string
			Label string
			Scale float32
		}{
			{Key: "compact", Label: "紧凑 (0.9x)", Scale: fontScaleCompact},
			{Key: "standard", Label: "标准 (1.0x)", Scale: fontScaleStandard},
			{Key: "roomy", Label: "舒展 (1.1x)", Scale: fontScaleRoomy},
		}
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			for _, opt := range scaleOpts {
				opt := opt
				selected := math.Abs(float64(clampFontScale(a.prefs.Appearance.FontScale)-opt.Scale)) < 0.02
				bg := ColorSurface
				fg := ColorInk
				bdr := ColorLine
				if selected {
					bg = ColorAccent
					fg = ColorAccentText
					bdr = ColorAccent
				}
				btn := ui.Box(c.Key("font-scale-"+opt.Key)).Grow(1).Padding(8, 10).Radius(8).
					Background(bg).Border(1, bdr).Center().Cursor(ui.CursorPointer)
				if btn.Clicked() {
					a.prefs.Appearance.FontScale = opt.Scale
					_ = a.applyCurrentAppearance()
					a.schedulePreferencesSave()
				}
				btn.Children(func() {
					ui.Text(c, opt.Label).FontSize(fs(12)).Bold().TextColor(fg).NoWrap()
				})
			}
		})
		ui.Box(c).FillWidth().Padding(10, 12).Radius(8).Background(ColorSurface).Border(1, ColorLine).Children(func() {
			ui.Text(c, fmt.Sprintf("预览效果：当前正文按 %.1fx 显示（基础 12pt → %.1fpt）", clampFontScale(a.prefs.Appearance.FontScale), fs(12))).
				FontSize(fs(12)).TextColor(ColorTextPrimary).Wrap()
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

	// 卡片 5：分模块自定义（7 个区域独立配置字体、字号比例与 4 项配色，留空跟随全局）
	a.renderSettingsModuleAppearanceCard(c)
}

// renderSettingsModuleAppearanceCard 渲染 7 个模块的独立外观自定义卡片。
func (a *AppController) renderSettingsModuleAppearanceCard(c *ui.Context) {
	key := a.selectedAppearanceModuleKey()
	modDef := findAppearanceModuleDef(key)
	var ov ModuleAppearancePrefs
	if a.prefs.Appearance.Modules != nil {
		ov = a.prefs.Appearance.Modules[key]
	}
	hasOv := !isModuleAppearanceEmpty(ov)
	resolved := a.resolveModuleStyle(key)

	ui.Column(c.Key("settings-appearance-modules")).FillWidth().Padding(15).Gap(10).Radius(12).
		Background(ColorPaper).Border(1, ColorLine).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, "分模块自定义").FontSize(fs(13.5)).Bold().TextColor(ColorInk)
				ui.Text(c, "为 7 个界面区域分别指定字体、字号与颜色；留空字段自动跟随全局外观（刘海留空保持深炭样式）。").
					FontSize(fs(11)).Wrap().TextColor(ColorTextMuted)
			})
			if hasOv {
				rstBtn := ui.Box(c.Key("appearance-mod-reset-"+key)).Shrink(0).Padding(5, 10).Radius(7).
					Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
				if rstBtn.Clicked() {
					a.resetModuleAppearance(key)
				}
				rstBtn.Children(func() {
					ui.Text(c, "恢复跟随全局").FontSize(fs(11)).Bold().TextColor(ColorInk).NoWrap()
				})
			}
		})

		// 7 模块切换胶囊
		ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			for _, def := range appearanceModuleDefs {
				def := def
				isCur := def.Key == key
				modCustom := a.prefs.Appearance.Modules != nil && !isModuleAppearanceEmpty(a.prefs.Appearance.Modules[def.Key])
				bg := ColorSurface
				fg := ColorTextSecondary
				bdr := ColorLine
				if isCur {
					bg = ColorAccentSoft
					fg = ColorAccent
					bdr = ColorAccent
				}
				lbl := def.Title
				if modCustom {
					lbl += " •"
				}
				tab := ui.Box(c.Key("appearance-mod-tab-"+def.Key)).Padding(4, 10).Radius(12).
					Background(bg).Border(1, bdr).Cursor(ui.CursorPointer)
				if tab.Clicked() {
					a.appearanceModuleSelected = def.Key
					a.syncSelectedModuleAppearanceDrafts()
				}
				tab.Children(func() {
					ui.Text(c, lbl).FontSize(fs(11)).Bold().TextColor(fg).NoWrap()
				})
			}
		})

		// 当前模块配置详情卡
		ui.Column(c.Key("appearance-mod-editor-"+key)).FillWidth().Padding(11).Gap(9).Radius(9).
			Background(ColorSurface).Border(1, ColorLine).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, modDef.Title).FontSize(fs(12.5)).Bold().TextColor(ColorInk)
					ui.Text(c, modDef.Subtitle).FontSize(fs(10.5)).TextColor(ColorTextMuted)
				})
				// 实时迷你预览徽标
				ui.Row(c).Padding(4, 9).Gap(5).Radius(8).Background(resolved.Bg).Border(1, resolved.Line).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Box(c).Size(10, 10).Radius(5).Background(resolved.Accent)
					ui.Text(c, "预览").FontSize(11 * resolved.FontScale).Bold().TextColor(resolved.Text).NoWrap()
				})
			})

			// 模块字体
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "模块字体").FontSize(fs(11)).TextColor(ColorTextMuted).Width(60)
				fIn := ui.TextInput(c.Key("mod-font-"+key), &a.appearanceModuleFontDraft).
					Placeholder("留空跟随全局（如 Menlo / PingFang SC）").FontSize(fs(11.5)).Grow(1).MinWidth(0)
				if fIn.Submitted() {
					a.updateModuleAppearance(key, func(m *ModuleAppearancePrefs) {
						m.FontFamily = strings.TrimSpace(a.appearanceModuleFontDraft)
					})
				}
				apBtn := ui.Box(c.Key("mod-font-apply-"+key)).Shrink(0).Padding(5, 10).Radius(7).
					Background(ColorPaper).Border(1, ColorLine).Cursor(ui.CursorPointer)
				if apBtn.Clicked() {
					a.updateModuleAppearance(key, func(m *ModuleAppearancePrefs) {
						m.FontFamily = strings.TrimSpace(a.appearanceModuleFontDraft)
					})
				}
				apBtn.Children(func() {
					ui.Text(c, "应用").FontSize(fs(11)).Bold().TextColor(ColorInk).NoWrap()
				})
			})

			// 模块字号比例
			ui.Row(c).FillWidth().Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
				ui.Text(c, "模块字号").FontSize(fs(11)).TextColor(ColorTextMuted).Width(60)
				for _, opt := range []struct {
					label string
					val   float32
				}{
					{"跟随全局", 0},
					{"0.85x", 0.85},
					{"0.9x", 0.9},
					{"1.0x", 1.0},
					{"1.1x", 1.1},
					{"1.2x", 1.2},
				} {
					opt := opt
					selected := (opt.val == 0 && ov.FontScale <= 0) || (opt.val > 0 && math.Abs(float64(ov.FontScale-opt.val)) < 0.02)
					renderChoiceChip(c, "mod-scale-"+key+"-"+opt.label, opt.label, selected, func() {
						a.updateModuleAppearance(key, func(m *ModuleAppearancePrefs) {
							m.FontScale = opt.val
						})
					})
				}
			})

			// 4 项独立配色（2×2 网格）
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				a.renderModuleHexField(c, key, "bg", "背景色", "#RRGGBB 留空跟随全局", &a.appearanceModuleBgDraft, &a.appearanceModuleBgErr, func(norm string) {
					a.updateModuleAppearance(key, func(m *ModuleAppearancePrefs) { m.BgHex = norm })
				})
				a.renderModuleHexField(c, key, "surface", "表面/卡片色", "#RRGGBB 留空跟随全局", &a.appearanceModuleSurfDraft, &a.appearanceModuleSurfErr, func(norm string) {
					a.updateModuleAppearance(key, func(m *ModuleAppearancePrefs) { m.SurfaceHex = norm })
				})
			})
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				a.renderModuleHexField(c, key, "text", "文字色", "#RRGGBB 留空跟随全局", &a.appearanceModuleTextDraft, &a.appearanceModuleTextErr, func(norm string) {
					a.updateModuleAppearance(key, func(m *ModuleAppearancePrefs) { m.TextHex = norm })
				})
				a.renderModuleHexField(c, key, "accent", "强调色", "#RRGGBB 留空跟随全局", &a.appearanceModuleAccDraft, &a.appearanceModuleAccErr, func(norm string) {
					a.updateModuleAppearance(key, func(m *ModuleAppearancePrefs) { m.AccentHex = norm })
				})
			})
		})
	})
}

func (a *AppController) renderModuleHexField(c *ui.Context, modKey, fieldKey, label, placeholder string, draft *string, errText *string, onValid func(norm string)) {
	ui.Column(c.Key("mod-hex-col-" + modKey + "-" + fieldKey)).Grow(1).MinWidth(0).Gap(3).Children(func() {
		ui.Text(c, label).FontSize(fs(10.5)).Bold().TextColor(ColorTextMuted)
		in := ui.TextInput(c.Key("mod-hex-"+modKey+"-"+fieldKey), draft).
			Placeholder(placeholder).FontSize(fs(11.5)).FillWidth()
		if *errText != "" {
			in.Border(1.5, ColorDanger)
		}
		if in.Changed() {
			trimmed := strings.TrimSpace(*draft)
			if trimmed == "" {
				*errText = ""
				onValid("")
			} else if _, norm, err := parseHexColor(trimmed); err != nil {
				*errText = err.Error()
				a.invalidateAll()
			} else {
				*errText = ""
				*draft = norm
				onValid(norm)
			}
		}
		if *errText != "" {
			ui.Text(c, *errText).FontSize(fs(10)).Wrap().TextColor(ColorDangerText)
		}
	})
}

func (a *AppController) updateModuleAppearance(key string, mutate func(*ModuleAppearancePrefs)) {
	if !isValidAppearanceModuleKey(key) {
		return
	}
	a.ensurePrefs()
	if a.prefs.Appearance.Modules == nil {
		a.prefs.Appearance.Modules = make(map[string]ModuleAppearancePrefs)
	}
	cur := a.prefs.Appearance.Modules[key]
	mutate(&cur)
	cur = normalizeModuleAppearance(cur)
	if isModuleAppearanceEmpty(cur) {
		delete(a.prefs.Appearance.Modules, key)
		if len(a.prefs.Appearance.Modules) == 0 {
			a.prefs.Appearance.Modules = nil
		}
	} else {
		a.prefs.Appearance.Modules[key] = cur
	}
	_ = a.applyCurrentAppearance()
	a.schedulePreferencesSave()
}

func (a *AppController) resetModuleAppearance(key string) {
	a.ensurePrefs()
	if a.prefs.Appearance.Modules != nil {
		delete(a.prefs.Appearance.Modules, key)
		if len(a.prefs.Appearance.Modules) == 0 {
			a.prefs.Appearance.Modules = nil
		}
	}
	a.syncSelectedModuleAppearanceDrafts()
	_ = a.applyCurrentAppearance()
	a.schedulePreferencesSave()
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
