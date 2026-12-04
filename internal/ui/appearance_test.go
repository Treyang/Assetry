package appui

import (
	"math"
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestAppearancePresetsAliasesNotchIsolationAndInvalidHex 验证：
//  1. 4 套预设（暖纸白 / 鼠尾草 / 雾蓝 / 墨玉暗夜）正确切换，暗夜模式同步设 Theme.Dark=true 与浅色文字；
//  2. 自定义 PrimaryHex / SurfaceHex 通过 MixOklab 推导全部主色与 tokens.go 派生别名；
//  3. 顶部刘海 ColorNotch* / ColorPill 与 darkTheme() 保持完全隔离，一像素不变；
//  4. 非法 Hex 字符串被拒绝返回错误且不破坏当前生效的任何 Token。
func TestAppearancePresetsAliasesNotchIsolationAndInvalidHex(t *testing.T) {
	t.Cleanup(func() { _ = applyAppearance(DefaultAppearancePrefs()) })

	// 记录刘海原始固定色，断言全程零变动
	origNotchBlack := ColorNotchBlack
	origNotchCard := ColorNotchCard
	origNotchCardHov := ColorNotchCardHov
	origNotchInputBg := ColorNotchInputBg
	origNotchAccent := ColorNotchAccent
	origNotchFocus := ColorNotchFocus
	origNotchWhite := ColorNotchWhite
	origNotchMuted := ColorNotchMuted
	origPill := ColorPill

	assertNotchUntouched := func(stage string) {
		t.Helper()
		if ColorNotchBlack != origNotchBlack || ColorNotchCard != origNotchCard ||
			ColorNotchCardHov != origNotchCardHov || ColorNotchInputBg != origNotchInputBg ||
			ColorNotchAccent != origNotchAccent || ColorNotchFocus != origNotchFocus ||
			ColorNotchWhite != origNotchWhite || ColorNotchMuted != origNotchMuted ||
			ColorPill != origPill {
			t.Fatalf("[%s] 顶部刘海配色被动态外观污染", stage)
		}
		dt := darkTheme()
		if !dt.Dark || dt.Background != origNotchBlack || dt.Accent != origNotchAccent {
			t.Fatalf("[%s] darkTheme() 应始终锁定刘海暗色主题: %+v", stage, dt)
		}
	}

	assertAliasesSynced := func(stage string) {
		t.Helper()
		if ColorWhite != ColorSurface ||
			ColorSidebarSurface != ColorPaper ||
			ColorSidebarDivider != ColorLine ||
			ColorInspectorBdr != ColorLine ||
			ColorCardBorder != ColorLine ||
			ColorInputBg != ColorSoft ||
			ColorInputBorder != ColorLine ||
			ColorTeal != ColorAccent ||
			ColorTextPrimary != ColorInk ||
			ColorTextMuted != ColorMuted ||
			ColorDangerAccent != ColorDanger {
			t.Fatalf("[%s] tokens.go 派生别名未与主色同步", stage)
		}
	}

	// 1. 遍历 4 套内置预设
	for _, preset := range appearancePresets {
		if err := applyAppearance(AppearancePrefs{
			Preset:    preset.Key,
			FontScale: fontScaleStandard,
		}); err != nil {
			t.Fatalf("应用预设 %s 失败: %v", preset.Key, err)
		}
		assertAliasesSynced(preset.Key)
		assertNotchUntouched(preset.Key)

		theme := mainTheme()
		if theme.Dark != preset.Dark {
			t.Fatalf("预设 %s 的 mainTheme().Dark=%v 不符预期 %v", preset.Key, theme.Dark, preset.Dark)
		}
		if preset.Key == AppearancePresetGraphite {
			if relativeLuminance(ColorPaper) >= 0.2 {
				t.Fatalf("墨玉暗夜背景亮度应为深色: paper=%+v", ColorPaper)
			}
			if relativeLuminance(ColorInk) <= 0.7 {
				t.Fatalf("墨玉暗夜正文色应切换为浅色: ink=%+v", ColorInk)
			}
			if relativeLuminance(ColorDangerBg) >= 0.2 || relativeLuminance(ColorWarnBg) >= 0.2 {
				t.Fatalf("墨玉暗夜告警底色应为深色适配: dangerBg=%+v warnBg=%+v", ColorDangerBg, ColorWarnBg)
			}
		}
	}

	// 2. 自定义主色与背景色生效且改变全部派生别名
	if err := applyAppearance(AppearancePrefs{
		Preset:     AppearancePresetWarmPaper,
		PrimaryHex: "#2E7D6B",
		SurfaceHex: "#F0F6F4",
		FontFamily: "PingFang SC",
		FontScale:  fontScaleRoomy,
	}); err != nil {
		t.Fatalf("应用自定义 Hex 外观失败: %v", err)
	}
	assertAliasesSynced("自定义Hex")
	assertNotchUntouched("自定义Hex")
	if ColorSidebarSurface != ui.Hex("#F0F6F4") {
		t.Fatalf("自定义背景色未同步到 ColorSidebarSurface: got=%+v", ColorSidebarSurface)
	}
	if ColorTeal != ColorAccent || ColorAccent != ui.Hex("#2E7D6B") {
		t.Fatalf("自定义主色未同步到 ColorAccent/ColorTeal: accent=%+v teal=%+v", ColorAccent, ColorTeal)
	}
	if mainTheme().Font != "PingFang SC" {
		t.Fatalf("mainTheme().Font 应绑定自定义字体: got=%q", mainTheme().Font)
	}

	// 3. 非法 Hex 必须被拒绝且不改写已生效 Token
	snapPaper := ColorPaper
	snapAccent := ColorAccent
	snapScale := currentFontScale
	for _, badHex := range []string{"#12345", "C66142", "#ZZZZZZ", "red", "#1234567"} {
		if err := applyAppearance(AppearancePrefs{
			Preset:     AppearancePresetSage,
			PrimaryHex: badHex,
			FontScale:  fontScaleCompact,
		}); err == nil {
			t.Fatalf("非法 PrimaryHex %q 应返回错误", badHex)
		}
		if err := applyAppearance(AppearancePrefs{
			Preset:     AppearancePresetSage,
			SurfaceHex: badHex,
			FontScale:  fontScaleCompact,
		}); err == nil {
			t.Fatalf("非法 SurfaceHex %q 应返回错误", badHex)
		}
		if ColorPaper != snapPaper || ColorAccent != snapAccent || currentFontScale != snapScale {
			t.Fatalf("非法 Hex %q 被拒后不应部分改写全局外观状态", badHex)
		}
	}
}

// TestAppearanceFontScaleAffectsMainAndSettingsNotNotch 验证：
//  1. 三档 FontScale（0.9 / 1.0 / 1.1）下 fs() 精确缩放字号，mainTheme().FontSize 跟随缩放；
//  2. 主窗口、帖子流、独立设置窗口渲染出的真实文本高度随 FontScale 单调增大；
//  3. 顶部刘海面板（notch.go）保持固定字号与固定展开尺寸，完全不受 FontScale 影响。
func TestAppearanceFontScaleAffectsMainAndSettingsNotNotch(t *testing.T) {
	t.Cleanup(func() { _ = applyAppearance(DefaultAppearancePrefs()) })

	// 数值与钳制验证（基准 13px，支持 10px~18px）
	_ = applyAppearance(AppearancePrefs{Preset: AppearancePresetWarmPaper, FontScale: 0.5})
	if math.Abs(float64(fs(13)-10.0)) > 0.05 {
		t.Fatalf("低于 10px 应钳制为 10px: fs(13)=%.3f", fs(13))
	}
	_ = applyAppearance(AppearancePrefs{Preset: AppearancePresetWarmPaper, FontScale: 1.0})
	if math.Abs(float64(fs(12)-12.0)) > 0.01 || math.Abs(float64(mainTheme().FontSize-13.0)) > 0.01 {
		t.Fatalf("1.0x 下 fs(12)=%.3f themeFontSize=%.3f", fs(12), mainTheme().FontSize)
	}
	_ = applyAppearance(AppearancePrefs{Preset: AppearancePresetWarmPaper, FontScale: 2.0})
	if math.Abs(float64(fs(13)-18.0)) > 0.05 || math.Abs(float64(mainTheme().FontSize-18.0)) > 0.05 {
		t.Fatalf("高于 18px 应钳制为 18px: fs(13)=%.3f themeFontSize=%.3f", fs(13), mainTheme().FontSize)
	}

	// 真实渲染尺寸验证：紧凑 0.9x vs 舒展 1.1x
	ctrl, _ := newUITestController(t)
	ctrl.ensurePrefs()
	ctrl.view.ExpandNotch(ctrl.store)
	ctrl.openSettingsWindow(SettingsSectionGeneral)

	measureAtScale := func(scale float32) (mainH, settingsH, notchH float32) {
		ctrl.prefs.Appearance.FontScale = scale
		if err := ctrl.applyCurrentAppearance(); err != nil {
			t.Fatalf("应用 FontScale=%.1f 失败: %v", scale, err)
		}

		mainTester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
		mainTester.Frame()
		mRect, ok := mainTester.Find("素材库")
		if !ok {
			t.Fatal("主窗口未找到「素材库」")
		}

		setTester := ui.NewTester(ctrl.renderSettingsWindowView, SettingsWindowWidth, SettingsWindowHeight)
		setTester.Frame()
		sRect, ok := setTester.Find("本地账户档案")
		if !ok {
			t.Fatal("设置窗口未找到「本地账户档案」")
		}

		notchTester := ui.NewTester(ctrl.renderNotchView, NotchCanvasWidth, NotchCanvasHeight)
		notchTester.Frame()
		nRect, ok := notchTester.Find("粘贴")
		if !ok {
			t.Fatal("顶部刘海展开态未找到「粘贴」")
		}
		return mRect.H, sRect.H, nRect.H
	}

	mainCompact, setCompact, notchCompact := measureAtScale(fontScaleCompact)
	mainRoomy, setRoomy, notchRoomy := measureAtScale(fontScaleRoomy)

	if mainRoomy <= mainCompact {
		t.Fatalf("主窗口字号应随 FontScale 从 0.9x 到 1.1x 明显增大: compact=%.2f roomy=%.2f", mainCompact, mainRoomy)
	}
	if setRoomy <= setCompact {
		t.Fatalf("独立设置窗口字号应随 FontScale 从 0.9x 到 1.1x 明显增大: compact=%.2f roomy=%.2f", setCompact, setRoomy)
	}
	if math.Abs(float64(notchRoomy-notchCompact)) > 0.05 {
		t.Fatalf("顶部刘海字号必须保持固定不受 FontScale 影响: compact=%.2f roomy=%.2f", notchCompact, notchRoomy)
	}
}
