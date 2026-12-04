package appui

import "github.com/egoist/mygo/ui"

// 对齐 docs/references/refto-spec.md 第 2.5 节实测尺寸与配色 Token。
const (
	PillWidth  float32 = 60
	PillHeight float32 = 5

	NotchExpandedWidth     float32 = 680
	NotchExpandedHeight    float32 = 252
	NotchRecentShelfHeight float32 = 102
	NotchEarRadius         float32 = 6
	NotchBottomRadius      float32 = 26
	NotchCanvasWidth               = 760
	NotchCanvasHeight              = 340
	NotchCollapsedW                = 160
	NotchCollapsedNoNotchW         = int(PillWidth) + 24
	NotchCollapsedH                = 18

	NotchDropWidth      float32 = 612
	NotchDropHeight     float32 = 186
	NotchOrganizeWidth  float32 = 560
	NotchOrganizeHeight float32 = 74

	MainWindowWidth  = 1100
	MainWindowHeight = 720
	MainWindowMinW   = 860
	MainWindowMinH   = 560

	SettingsWindowWidth  = 880
	SettingsWindowHeight = 620
	SettingsWindowMinW   = 760
	SettingsWindowMinH   = 500

	SidebarWidth   float32 = 200
	ToolbarHeight  float32 = 52
	InspectorWidth float32 = 296
)

var (
	// 顶部刘海暖炭黑配色（对齐 docs/prototypes/claude-redesign.html）
	ColorPill         = ui.RGBA(61, 59, 54, 0.88)
	ColorNotchBlack   = ui.Hex("#292923")
	ColorNotchCard    = ui.Hex("#34342D")
	ColorNotchCardHov = ui.Hex("#414037")
	ColorNotchInputBg = ui.Hex("#22221D")
	ColorNotchAccent  = ui.Hex("#DFA183")
	ColorNotchFocus   = ui.Hex("#D89470")
	ColorNotchTeal    = ColorNotchAccent // 兼容旧引用，统一指向暖陶土强调色
	ColorNotchGreen   = ui.Hex("#779079")
	ColorNotchAmber   = ui.Hex("#C98A3A")
	ColorNotchWarn    = ui.Hex("#B86E1A")
	ColorNotchWhite   = ui.Hex("#F8F5ED")
	ColorNotchMuted   = ui.Hex("#AAA69C")

	// 暖纸主窗口配色体系（对齐 docs/prototypes/claude-redesign.html）
	ColorPaper          = ui.Hex("#F5F3EE")
	ColorSurface        = ui.Hex("#FCFBF8")
	ColorSoft           = ui.Hex("#EEECE6")
	ColorActiveRow      = ui.Hex("#E8E4DB")
	ColorInk            = ui.Hex("#292822")
	ColorInkHover       = ui.Hex("#454238")
	ColorMuted          = ui.Hex("#716E65")
	ColorLine           = ui.Hex("#DEDBD3")
	ColorAccent         = ui.Hex("#C66142")
	ColorAccentHover    = ui.Hex("#AE5135")
	ColorAccentSoft     = ui.Hex("#F2E1D8")
	ColorAccentText     = ui.Hex("#FCFBF8")
	ColorDanger         = ui.Hex("#A64538")
	ColorOnline         = ui.Hex("#779079")
	ColorToastBg        = ui.Hex("#2C2C26")
	ColorQuickLookBg    = ui.Hex("#292923")
	ColorQuickLookStage = ui.Hex("#22221D")

	// 语义映射变量（统一指向暖纸色，确保全界面无残留冷白/青绿）
	ColorWhite          = ColorSurface
	ColorSidebarSurface = ColorPaper
	ColorSidebarDivider = ColorLine
	ColorInspectorBdr   = ColorLine
	ColorCardBorder     = ColorLine
	ColorInputBg        = ColorSoft
	ColorInputBorder    = ColorLine
	ColorTeal           = ColorAccent
	ColorTextPrimary    = ColorInk
	ColorTextSecondary  = ui.Hex("#4C463C")
	ColorTextMuted      = ColorMuted
	ColorTextLight      = ui.Hex("#858075")
	ColorDangerBg       = ui.Hex("#F9ECE8")
	ColorDangerBorder   = ui.Hex("#E6BEB5")
	ColorDangerText     = ui.Hex("#8A3428")
	ColorDangerAccent   = ColorDanger
	ColorWarnBg         = ui.Hex("#FBF3E4")
	ColorWarnBorder     = ui.Hex("#E7CFA2")
	ColorWarnAccent     = ui.Hex("#A96B22")
)
