package appui

import "github.com/egoist/mygo/ui"

// 对齐 docs/references/refto-spec.md 第 2.5 节实测尺寸与配色 Token。
const (
	PillWidth  float32 = 60
	PillHeight float32 = 5

	NotchExpandedWidth  float32 = 680
	NotchExpandedHeight float32 = 252
	NotchEarRadius      float32 = 6
	NotchBottomRadius   float32 = 26
	NotchCanvasWidth            = 760
	NotchCanvasHeight           = 340
	NotchCollapsedW             = 160
	NotchCollapsedH             = 18

	NotchDropWidth      float32 = 612
	NotchDropHeight     float32 = 186
	NotchOrganizeWidth  float32 = 560
	NotchOrganizeHeight float32 = 74

	MainWindowWidth  = 1100
	MainWindowHeight = 720
	MainWindowMinW   = 860
	MainWindowMinH   = 560

	SidebarWidth   float32 = 200
	ToolbarHeight  float32 = 52
	InspectorWidth float32 = 296
)

var (
	// 顶部刘海配色
	ColorPill         = ui.RGBA(70, 70, 70, 140.0/255.0)
	ColorNotchBlack   = ui.RGB(0, 0, 0)
	ColorNotchCard    = ui.Hex("#141414")
	ColorNotchCardHov = ui.Hex("#1E1E1E")
	ColorNotchTeal    = ui.Hex("#2BB3A3")
	ColorNotchGreen   = ui.Hex("#34D399")
	ColorNotchAmber   = ui.Hex("#F59E0B")
	ColorNotchWhite   = ui.RGB(255, 255, 255)

	// 浅色极简主窗口配色
	ColorWhite          = ui.RGB(255, 255, 255)
	ColorSidebarSurface = ui.Hex("#F7F7F7")
	ColorSidebarDivider = ui.Hex("#EEEEEE")
	ColorInspectorBdr   = ui.Hex("#F0F0F0")
	ColorCardBorder     = ui.Hex("#EAEAEA")
	ColorInputBg        = ui.Hex("#F5F5F5")
	ColorInputBorder    = ui.Hex("#E5E7EB")
	ColorTeal           = ui.Hex("#0D9384")
	ColorTextPrimary    = ui.Hex("#111827")
	ColorTextSecondary  = ui.Hex("#374151")
	ColorTextMuted      = ui.Hex("#6B7280")
	ColorTextLight      = ui.Hex("#9CA3AF")
	ColorDangerBg       = ui.Hex("#FEF2F2")
	ColorDangerBorder   = ui.Hex("#FECACA")
	ColorDangerText     = ui.Hex("#991B1B")
	ColorDangerAccent   = ui.Hex("#DC2626")
	ColorWarnBg         = ui.Hex("#FFFBEB")
	ColorWarnBorder     = ui.Hex("#FDE68A")
	ColorWarnAccent     = ui.Hex("#D97706")
)
