package appui

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
)

// 4 套内置外观预设键名。
const (
	AppearancePresetWarmPaper = "warm-paper"
	AppearancePresetSage      = "sage"
	AppearancePresetMistBlue  = "mist-blue"
	AppearancePresetGraphite  = "graphite"
)

// appearancePresetDef 定义一套预设主题的语义色板与明暗属性。
type appearancePresetDef struct {
	Key        string
	Title      string
	Subtitle   string
	PaperHex   string
	SurfaceHex string
	AccentHex  string
	Dark       bool
}

var appearancePresets = []appearancePresetDef{
	{
		Key:        AppearancePresetWarmPaper,
		Title:      "暖纸白",
		Subtitle:   "温和羊皮纸与暖陶土",
		PaperHex:   "#F5F3EE",
		SurfaceHex: "#FCFBF8",
		AccentHex:  "#C66142",
		Dark:       false,
	},
	{
		Key:        AppearancePresetSage,
		Title:      "鼠尾草",
		Subtitle:   "柔和林雾灰绿与松叶青",
		PaperHex:   "#EFF3EE",
		SurfaceHex: "#F9FBF8",
		AccentHex:  "#4D7C5D",
		Dark:       false,
	},
	{
		Key:        AppearancePresetMistBlue,
		Title:      "雾蓝",
		Subtitle:   "清透冷雾纸感与海盐蓝",
		PaperHex:   "#EEF2F7",
		SurfaceHex: "#F9FBFD",
		AccentHex:  "#3B6FA0",
		Dark:       false,
	},
	{
		Key:        AppearancePresetGraphite,
		Title:      "墨玉暗夜",
		Subtitle:   "低眩光墨灰暗底与暖陶高亮",
		PaperHex:   "#1E2022",
		SurfaceHex: "#272A2E",
		AccentHex:  "#E08A68",
		Dark:       true,
	},
}

// primaryColorSwatches 是外观页自定义主色的推荐色板。
var primaryColorSwatches = []struct {
	Label string
	Hex   string
}{
	{Label: "暖陶土", Hex: "#C66142"},
	{Label: "松叶绿", Hex: "#4D7C5D"},
	{Label: "海盐蓝", Hex: "#3B6FA0"},
	{Label: "琥珀棕", Hex: "#B87A2A"},
	{Label: "暗梅紫", Hex: "#845585"},
	{Label: "暖珊瑚", Hex: "#E08A68"},
}

// surfaceColorSwatches 是外观页自定义背景色的推荐色板。
var surfaceColorSwatches = []struct {
	Label string
	Hex   string
}{
	{Label: "暖纸白", Hex: "#F5F3EE"},
	{Label: "鼠尾草", Hex: "#EFF3EE"},
	{Label: "雾海纸", Hex: "#EEF2F7"},
	{Label: "象牙白", Hex: "#FAF8F3"},
	{Label: "墨玉暗", Hex: "#1E2022"},
	{Label: "深暖炭", Hex: "#252420"},
}

// 全局主界面动态外观状态（顶部刘海与引导页的字号及刘海配色完全独立，绝不受以下状态污染）。
var (
	currentFontScale      float32 = fontScaleStandard
	currentFontFamily             = ""
	currentAppearanceDark         = false
	currentPaperHex               = "#F5F3EE"
)

// clampFontScale 将字号缩放系数钳制在 [0.9, 1.1] 区间；非正数或 NaN 退回标准 1.0。
func clampFontScale(scale float32) float32 {
	if scale <= 0 || math.IsNaN(float64(scale)) || math.IsInf(float64(scale), 0) {
		return fontScaleStandard
	}
	if scale < fontScaleCompact {
		return fontScaleCompact
	}
	if scale > fontScaleRoomy {
		return fontScaleRoomy
	}
	return scale
}

// fs 返回按当前全局 FontScale 缩放后的主界面/设置窗字号。
// 顶部刘海面板（notch.go）与首次启动引导页（onboarding.go）故意不调用 fs，以保持固定紧凑排版。
func fs(base float32) float32 {
	return base * clampFontScale(currentFontScale)
}

func isValidAppearancePreset(key string) bool {
	for _, p := range appearancePresets {
		if p.Key == key {
			return true
		}
	}
	return false
}

func findAppearancePreset(key string) appearancePresetDef {
	for _, p := range appearancePresets {
		if p.Key == key {
			return p
		}
	}
	return appearancePresets[0]
}

// parseHexColor 严格校验 #RRGGBB 六位十六进制色值，返回解析后的 ui.Color 与大写规范串。
func parseHexColor(raw string) (ui.Color, string, error) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) != 7 || trimmed[0] != '#' {
		return ui.Color{}, "", fmt.Errorf("颜色格式无效「%s」：请使用 #RRGGBB 六位十六进制，例如 #C66142", trimmed)
	}
	for i := 1; i < 7; i++ {
		ch := trimmed[i]
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			return ui.Color{}, "", fmt.Errorf("颜色格式无效「%s」：仅支持 0-9 与 A-F 十六进制字符", trimmed)
		}
	}
	r, err := strconv.ParseUint(trimmed[1:3], 16, 8)
	if err != nil {
		return ui.Color{}, "", fmt.Errorf("解析颜色失败: %w", err)
	}
	g, err := strconv.ParseUint(trimmed[3:5], 16, 8)
	if err != nil {
		return ui.Color{}, "", fmt.Errorf("解析颜色失败: %w", err)
	}
	b, err := strconv.ParseUint(trimmed[5:7], 16, 8)
	if err != nil {
		return ui.Color{}, "", fmt.Errorf("解析颜色失败: %w", err)
	}
	norm := strings.ToUpper(trimmed)
	return ui.RGB(uint8(r), uint8(g), uint8(b)), norm, nil
}

func formatHexColor(c ui.Color) string {
	return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B)
}

// relativeLuminance 按 WCAG 2.1 计算 sRGB 颜色相对亮度 [0, 1]。
func relativeLuminance(c ui.Color) float64 {
	linearize := func(v uint8) float64 {
		s := float64(v) / 255.0
		if s <= 0.03928 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*linearize(c.R) + 0.7152*linearize(c.G) + 0.0722*linearize(c.B)
}

// contrastRatio 计算两个 sRGB 颜色的 WCAG 对比度 [1, 21]。
func contrastRatio(a, b ui.Color) float64 {
	la := relativeLuminance(a)
	lb := relativeLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// guardAccentContrast 在主色与背景表面对比度过低（<3.0）时，借助 MixOklab 向文字方向微调，避免浅色按钮看不清。
func guardAccentContrast(accent, surface, target ui.Color) ui.Color {
	cur := accent
	for step := 1; step <= 6 && contrastRatio(cur, surface) < 3.0; step++ {
		cur = accent.MixOklab(target, float32(step)*0.12)
	}
	return cur
}

// bestContrastText 为强调色按钮挑选对比度更高的前景色（浅白或深墨）。
func bestContrastText(bg ui.Color) ui.Color {
	light := ui.Hex("#FCFBF8")
	dark := ui.Hex("#1E2022")
	if contrastRatio(bg, light) >= contrastRatio(bg, dark) {
		return light
	}
	return dark
}

// applyAppearance 根据外观偏好重算主窗口与设置窗口的全部语义配色、派生别名、字号缩放与字体名。
// 严格遵循：
//   - 非法 #RRGGBB 直接报错返回，绝不半途改写全局 Token；
//   - 同步刷新 tokens.go 全部包级派生别名；
//   - 顶部刘海 ColorNotch* / ColorPill 与 darkTheme() 完全隔离，绝不随外观偏好变动。
func applyAppearance(p AppearancePrefs) error {
	preset := findAppearancePreset(p.Preset)

	var customPrimary ui.Color
	hasCustomPrimary := false
	if strings.TrimSpace(p.PrimaryHex) != "" {
		c, _, err := parseHexColor(p.PrimaryHex)
		if err != nil {
			return err
		}
		customPrimary = c
		hasCustomPrimary = true
	}

	var customSurface ui.Color
	hasCustomSurface := false
	if strings.TrimSpace(p.SurfaceHex) != "" {
		c, _, err := parseHexColor(p.SurfaceHex)
		if err != nil {
			return err
		}
		customSurface = c
		hasCustomSurface = true
	}

	paper := ui.Hex(preset.PaperHex)
	surface := ui.Hex(preset.SurfaceHex)
	accent := ui.Hex(preset.AccentHex)
	isDark := preset.Dark

	if hasCustomSurface {
		paper = customSurface
		lum := relativeLuminance(paper)
		isDark = lum < 0.22
		if isDark {
			surface = paper.MixOklab(ui.Hex("#FFFFFF"), 0.06)
		} else {
			surface = paper.MixOklab(ui.Hex("#FFFFFF"), 0.58)
		}
	}
	if hasCustomPrimary {
		accent = customPrimary
	}

	var ink, inkHover, muted, textSecondary, textLight ui.Color
	var soft, activeRow, line ui.Color
	var accentHover, accentSoft ui.Color
	var danger, dangerBg, dangerBorder, dangerText ui.Color
	var warnBg, warnBorder, warnAccent ui.Color
	var online ui.Color

	if isDark {
		ink = ui.Hex("#F1EFE9")
		inkHover = ui.Hex("#FFFFFF")
		muted = ui.Hex("#A39F97")
		textSecondary = ui.Hex("#CCC8BF")
		textLight = ui.Hex("#7E7B74")

		accent = guardAccentContrast(accent, surface, ink)
		accentHover = accent.MixOklab(ui.Hex("#FFFFFF"), 0.14)
		accentSoft = surface.MixOklab(accent, 0.22)
		soft = surface.MixOklab(ink, 0.07)
		activeRow = surface.MixOklab(ink, 0.13)
		line = surface.MixOklab(ink, 0.17)

		danger = ui.Hex("#E57A6E")
		dangerBg = ui.Hex("#3A2320")
		dangerBorder = ui.Hex("#6C3B35")
		dangerText = ui.Hex("#F7B3AA")

		warnBg = ui.Hex("#382D1D")
		warnBorder = ui.Hex("#6B532B")
		warnAccent = ui.Hex("#E8B767")
		online = ui.Hex("#7FA884")
	} else {
		ink = ui.Hex("#292822")
		inkHover = ui.Hex("#454238")
		muted = ui.Hex("#716E65")
		textSecondary = ui.Hex("#4C463C")
		textLight = ui.Hex("#858075")

		accent = guardAccentContrast(accent, surface, ink)
		accentHover = accent.MixOklab(ui.Hex("#1A1815"), 0.16)
		accentSoft = surface.MixOklab(accent, 0.16)
		soft = paper.MixOklab(ink, 0.04)
		activeRow = paper.MixOklab(ink, 0.08)
		line = paper.MixOklab(ink, 0.12)

		danger = ui.Hex("#A64538")
		dangerBg = ui.Hex("#F9ECE8")
		dangerBorder = ui.Hex("#E6BEB5")
		dangerText = ui.Hex("#8A3428")

		warnBg = ui.Hex("#FBF3E4")
		warnBorder = ui.Hex("#E7CFA2")
		warnAccent = ui.Hex("#A96B22")
		online = ui.Hex("#779079")
	}

	// 主色表更新（绝不触碰 ColorNotch* 与 ColorPill）
	ColorPaper = paper
	ColorSurface = surface
	ColorSoft = soft
	ColorActiveRow = activeRow
	ColorInk = ink
	ColorInkHover = inkHover
	ColorMuted = muted
	ColorLine = line
	ColorAccent = accent
	ColorAccentHover = accentHover
	ColorAccentSoft = accentSoft
	ColorAccentText = bestContrastText(accent)
	ColorDanger = danger
	ColorOnline = online

	// 同步重算 tokens.go 中全部包级派生别名
	ColorWhite = ColorSurface
	ColorSidebarSurface = ColorPaper
	ColorSidebarDivider = ColorLine
	ColorInspectorBdr = ColorLine
	ColorCardBorder = ColorLine
	ColorInputBg = ColorSoft
	ColorInputBorder = ColorLine
	ColorTeal = ColorAccent
	ColorTextPrimary = ColorInk
	ColorTextSecondary = textSecondary
	ColorTextMuted = ColorMuted
	ColorTextLight = textLight
	ColorDangerBg = dangerBg
	ColorDangerBorder = dangerBorder
	ColorDangerText = dangerText
	ColorDangerAccent = ColorDanger
	ColorWarnBg = warnBg
	ColorWarnBorder = warnBorder
	ColorWarnAccent = warnAccent

	currentFontScale = clampFontScale(p.FontScale)
	currentFontFamily = strings.TrimSpace(p.FontFamily)
	currentAppearanceDark = isDark
	currentPaperHex = formatHexColor(ColorPaper)
	return nil
}

// mainTheme 构建主窗口与设置窗口使用的动态主题（支持墨玉暗夜、系统字体与全局字号缩放）。
func mainTheme() *ui.Theme {
	var t *ui.Theme
	if currentAppearanceDark {
		t = ui.DarkTheme()
	} else {
		t = ui.LightTheme()
	}
	t.Dark = currentAppearanceDark
	t.Background = ColorPaper
	t.Surface = ColorSurface
	t.SurfaceHover = ColorSoft
	t.Border = ColorLine
	t.Accent = ColorAccent
	t.AccentHover = ColorAccentHover
	t.AccentText = ColorAccentText
	t.Text = ColorInk
	t.TextMuted = ColorMuted
	t.Danger = ColorDanger
	t.Success = ColorOnline
	t.Focus = ColorAccent
	t.Font = currentFontFamily
	t.FontSize = fs(13)
	return t
}

// lightTheme 保留兼容导出，统一转发至 mainTheme()。
func lightTheme() *ui.Theme {
	return mainTheme()
}

// applyCurrentAppearance 应用控制器当前外观偏好，并同步更新主窗与设置窗的系统背景底色。
func (a *AppController) applyCurrentAppearance() error {
	a.ensurePrefs()
	if err := applyAppearance(a.prefs.Appearance); err != nil {
		return err
	}
	if a.mainWin != nil {
		_ = a.mainWin.SetBackgroundColor(currentPaperHex)
	}
	if a.settingsWin != nil {
		_ = a.settingsWin.SetBackgroundColor(currentPaperHex)
	}
	a.invalidateAll()
	return nil
}

// prefetchSystemFonts 在后台协程预取系统可用字体家族列表，避免阻塞首帧渲染。
func (a *AppController) prefetchSystemFonts() {
	a.systemFontsMu.Lock()
	if a.systemFontsLoaded || a.systemFontsLoading {
		a.systemFontsMu.Unlock()
		return
	}
	a.systemFontsLoading = true
	a.systemFontsMu.Unlock()

	go func() {
		fams := ui.FontFamilies()
		names := make([]string, 0, len(fams))
		seen := make(map[string]bool, len(fams))
		for _, f := range fams {
			name := strings.TrimSpace(f.Name)
			if name == "" {
				continue
			}
			lower := strings.ToLower(name)
			if seen[lower] {
				continue
			}
			seen[lower] = true
			names = append(names, name)
		}
		a.systemFontsMu.Lock()
		a.systemFonts = names
		a.systemFontsLoaded = true
		a.systemFontsLoading = false
		a.systemFontsMu.Unlock()

		if a.settingsWin != nil && !a.quitting {
			a.settingsWin.Update(func() {
				a.settingsWin.Invalidate()
			})
		}
	}()
}

// cachedSystemFonts 返回已缓存的系统字体家族列表与是否加载完成。
func (a *AppController) cachedSystemFonts() ([]string, bool) {
	a.systemFontsMu.Lock()
	defer a.systemFontsMu.Unlock()
	if len(a.systemFonts) == 0 {
		return nil, a.systemFontsLoaded
	}
	out := make([]string, len(a.systemFonts))
	copy(out, a.systemFonts)
	return out, a.systemFontsLoaded
}

// MARK: - 7 模块独立外观解析与作用域切换

// resolvedModuleStyle 是单个界面模块合并全局主题与模块级覆写后的最终渲染样式。
type resolvedModuleStyle struct {
	HasOverride bool
	Bg          ui.Color
	Surface     ui.Color
	Soft        ui.Color
	Line        ui.Color
	Text        ui.Color
	TextSec     ui.Color
	TextMuted   ui.Color
	TextLight   ui.Color
	Accent      ui.Color
	AccentSoft  ui.Color
	AccentText  ui.Color
	FontFamily  string
	FontScale   float32
	Dark        bool
	Theme       *ui.Theme
}

// resolveModuleStyle 计算指定模块的最终配色、字体、字号比例与局部 Theme。
// 未配置覆写时 HasOverride=false：主窗口 6 个模块跟随全局，notch 保持深炭黑与固定字号完全隔离。
func (a *AppController) resolveModuleStyle(moduleKey string) resolvedModuleStyle {
	a.ensurePrefs()
	isNotch := moduleKey == AppearanceModuleNotch

	var ov ModuleAppearancePrefs
	if a.prefs.Appearance.Modules != nil {
		ov = normalizeModuleAppearance(a.prefs.Appearance.Modules[moduleKey])
	}
	hasOv := !isModuleAppearanceEmpty(ov)

	if isNotch {
		baseTheme := darkTheme()
		st := resolvedModuleStyle{
			HasOverride: hasOv,
			Bg:          ColorNotchBlack,
			Surface:     ColorNotchCard,
			Soft:        ColorNotchCardHov,
			Line:        ColorNotchCardHov,
			Text:        ColorNotchWhite,
			TextSec:     ColorNotchWhite.MixOklab(ColorNotchBlack, 0.2),
			TextMuted:   ColorNotchMuted,
			TextLight:   ColorNotchMuted,
			Accent:      ColorNotchAccent,
			AccentSoft:  ColorNotchAccent.Alpha(0.22),
			AccentText:  bestContrastText(ColorNotchAccent),
			FontFamily:  "",
			FontScale:   1.0,
			Dark:        true,
			Theme:       baseTheme,
		}
		if !hasOv {
			return st
		}
		if ov.BgHex != "" {
			if c, _, err := parseHexColor(ov.BgHex); err == nil {
				st.Bg = c
				st.Dark = relativeLuminance(c) < 0.28
				if ov.SurfaceHex == "" {
					if st.Dark {
						st.Surface = c.MixOklab(ui.Hex("#FFFFFF"), 0.08)
					} else {
						st.Surface = c.MixOklab(ui.Hex("#FFFFFF"), 0.52)
					}
				}
			}
		}
		if ov.SurfaceHex != "" {
			if c, _, err := parseHexColor(ov.SurfaceHex); err == nil {
				st.Surface = c
			}
		}
		if ov.TextHex != "" {
			if c, _, err := parseHexColor(ov.TextHex); err == nil {
				st.Text = c
				st.TextSec = c.MixOklab(st.Bg, 0.22)
				st.TextMuted = c.MixOklab(st.Bg, 0.42)
				st.TextLight = c.MixOklab(st.Bg, 0.56)
			}
		}
		if ov.AccentHex != "" {
			if c, _, err := parseHexColor(ov.AccentHex); err == nil {
				st.Accent = c
				st.AccentSoft = st.Surface.MixOklab(c, 0.22)
				st.AccentText = bestContrastText(c)
			}
		}
		if ov.FontFamily != "" {
			st.FontFamily = ov.FontFamily
		}
		if ov.FontScale > 0 {
			st.FontScale = clampModuleFontScale(ov.FontScale)
		}
		t := darkTheme()
		t.Dark = st.Dark
		t.Background = st.Bg
		t.Surface = st.Surface
		t.Text = st.Text
		t.TextMuted = st.TextMuted
		t.Accent = st.Accent
		t.AccentText = st.AccentText
		t.Font = st.FontFamily
		t.FontSize = 13 * st.FontScale
		st.Theme = t
		return st
	}

	// 主窗口 6 大模块：默认完全继承全局动态外观
	baseTheme := mainTheme()
	st := resolvedModuleStyle{
		HasOverride: hasOv,
		Bg:          ColorPaper,
		Surface:     ColorSurface,
		Soft:        ColorSoft,
		Line:        ColorLine,
		Text:        ColorInk,
		TextSec:     ColorTextSecondary,
		TextMuted:   ColorMuted,
		TextLight:   ColorTextLight,
		Accent:      ColorAccent,
		AccentSoft:  ColorAccentSoft,
		AccentText:  ColorAccentText,
		FontFamily:  currentFontFamily,
		FontScale:   clampFontScale(currentFontScale),
		Dark:        currentAppearanceDark,
		Theme:       baseTheme,
	}
	if !hasOv {
		return st
	}
	if ov.BgHex != "" {
		if c, _, err := parseHexColor(ov.BgHex); err == nil {
			st.Bg = c
			st.Dark = relativeLuminance(c) < 0.22
			if ov.SurfaceHex == "" {
				if moduleKey == AppearanceModuleToolbar {
					// 工具栏主底色绘制在 ColorSurface 上：只设背景色时同步作用到工具栏条
					st.Surface = c
				} else if st.Dark {
					st.Surface = c.MixOklab(ui.Hex("#FFFFFF"), 0.06)
				} else {
					st.Surface = c.MixOklab(ui.Hex("#FFFFFF"), 0.58)
				}
			}
			if ov.TextHex == "" {
				if st.Dark {
					st.Text = ui.Hex("#F1EFE9")
					st.TextSec = ui.Hex("#CCC8BF")
					st.TextMuted = ui.Hex("#A39F97")
					st.TextLight = ui.Hex("#7E7B74")
				} else {
					st.Text = ui.Hex("#292822")
					st.TextSec = ui.Hex("#4C463C")
					st.TextMuted = ui.Hex("#716E65")
					st.TextLight = ui.Hex("#858075")
				}
			}
			st.Soft = st.Bg.MixOklab(st.Text, 0.06)
			st.Line = st.Bg.MixOklab(st.Text, 0.14)
		}
	}
	if ov.SurfaceHex != "" {
		if c, _, err := parseHexColor(ov.SurfaceHex); err == nil {
			st.Surface = c
		}
	}
	if ov.TextHex != "" {
		if c, _, err := parseHexColor(ov.TextHex); err == nil {
			st.Text = c
			st.TextSec = c.MixOklab(st.Bg, 0.24)
			st.TextMuted = c.MixOklab(st.Bg, 0.44)
			st.TextLight = c.MixOklab(st.Bg, 0.58)
		}
	}
	if ov.AccentHex != "" {
		if c, _, err := parseHexColor(ov.AccentHex); err == nil {
			st.Accent = guardAccentContrast(c, st.Surface, st.Text)
			st.AccentSoft = st.Surface.MixOklab(st.Accent, 0.18)
			st.AccentText = bestContrastText(st.Accent)
		}
	}
	if ov.FontFamily != "" {
		st.FontFamily = ov.FontFamily
	}
	if ov.FontScale > 0 {
		st.FontScale = clampModuleFontScale(ov.FontScale)
	}
	t := mainTheme()
	t.Dark = st.Dark
	t.Background = st.Bg
	t.Surface = st.Surface
	t.SurfaceHover = st.Soft
	t.Border = st.Line
	t.Text = st.Text
	t.TextMuted = st.TextMuted
	t.Accent = st.Accent
	t.AccentText = st.AccentText
	t.Focus = st.Accent
	t.Font = st.FontFamily
	t.FontSize = 13 * st.FontScale
	st.Theme = t
	return st
}

// withModuleAppearance 在主线程渲染指定模块期间临时应用该模块的独立颜色/字体/字号令牌，
// 渲染结束立即通过 defer 完整恢复全局令牌，避免任何跨模块串色或污染全局状态。
func (a *AppController) withModuleAppearance(moduleKey string, fn func(resolvedModuleStyle)) {
	m := a.resolveModuleStyle(moduleKey)
	if !m.HasOverride {
		fn(m)
		return
	}
	if moduleKey == AppearanceModuleNotch {
		prevBlack, prevCard, prevCardHov, prevInput := ColorNotchBlack, ColorNotchCard, ColorNotchCardHov, ColorNotchInputBg
		prevWhite, prevMuted, prevAccent, prevTeal, prevPill := ColorNotchWhite, ColorNotchMuted, ColorNotchAccent, ColorNotchTeal, ColorPill
		defer func() {
			ColorNotchBlack, ColorNotchCard, ColorNotchCardHov, ColorNotchInputBg = prevBlack, prevCard, prevCardHov, prevInput
			ColorNotchWhite, ColorNotchMuted, ColorNotchAccent, ColorNotchTeal, ColorPill = prevWhite, prevMuted, prevAccent, prevTeal, prevPill
		}()
		ColorNotchBlack = m.Bg
		ColorPill = m.Bg
		ColorNotchCard = m.Surface
		ColorNotchCardHov = m.Surface.MixOklab(m.Text, 0.1)
		ColorNotchInputBg = m.Bg.MixOklab(m.Surface, 0.35)
		ColorNotchWhite = m.Text
		ColorNotchMuted = m.TextMuted
		ColorNotchAccent = m.Accent
		ColorNotchTeal = m.Accent
		fn(m)
		return
	}

	prevPaper, prevSidebarSurface, prevSurface, prevWhite := ColorPaper, ColorSidebarSurface, ColorSurface, ColorWhite
	prevSoft, prevInputBg, prevLine, prevCardBdr, prevSideDiv, prevInspBdr, prevInputBdr := ColorSoft, ColorInputBg, ColorLine, ColorCardBorder, ColorSidebarDivider, ColorInspectorBdr, ColorInputBorder
	prevInk, prevTextPrimary, prevTextSec, prevMuted, prevTextMuted, prevTextLight := ColorInk, ColorTextPrimary, ColorTextSecondary, ColorMuted, ColorTextMuted, ColorTextLight
	prevAccent, prevTeal, prevAccentSoft, prevAccentText := ColorAccent, ColorTeal, ColorAccentSoft, ColorAccentText
	prevScale, prevFont := currentFontScale, currentFontFamily
	defer func() {
		ColorPaper, ColorSidebarSurface, ColorSurface, ColorWhite = prevPaper, prevSidebarSurface, prevSurface, prevWhite
		ColorSoft, ColorInputBg, ColorLine, ColorCardBorder, ColorSidebarDivider, ColorInspectorBdr, ColorInputBorder = prevSoft, prevInputBg, prevLine, prevCardBdr, prevSideDiv, prevInspBdr, prevInputBdr
		ColorInk, ColorTextPrimary, ColorTextSecondary, ColorMuted, ColorTextMuted, ColorTextLight = prevInk, prevTextPrimary, prevTextSec, prevMuted, prevTextMuted, prevTextLight
		ColorAccent, ColorTeal, ColorAccentSoft, ColorAccentText = prevAccent, prevTeal, prevAccentSoft, prevAccentText
		currentFontScale, currentFontFamily = prevScale, prevFont
	}()

	ColorPaper = m.Bg
	ColorSidebarSurface = m.Bg
	ColorSurface = m.Surface
	ColorWhite = m.Surface
	ColorSoft = m.Soft
	ColorInputBg = m.Soft
	ColorLine = m.Line
	ColorCardBorder = m.Line
	ColorSidebarDivider = m.Line
	ColorInspectorBdr = m.Line
	ColorInputBorder = m.Line
	ColorInk = m.Text
	ColorTextPrimary = m.Text
	ColorTextSecondary = m.TextSec
	ColorMuted = m.TextMuted
	ColorTextMuted = m.TextMuted
	ColorTextLight = m.TextLight
	ColorAccent = m.Accent
	ColorTeal = m.Accent
	ColorAccentSoft = m.AccentSoft
	ColorAccentText = m.AccentText
	currentFontScale = m.FontScale
	currentFontFamily = m.FontFamily
	fn(m)
}
