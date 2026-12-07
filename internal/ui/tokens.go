package appui

import "github.com/egoist/mygo/ui"

// 顶部刘海与主窗口几何尺寸常量及刘海专属暖炭黑 Token（主窗口配色全权由 Vue 3 CSS 令牌管理）。
const (
	PillWidth  float32 = 60
	PillHeight float32 = 5

	NotchExpandedWidth     float32 = 680
	NotchExpandedHeight    float32 = 252
	NotchRecentShelfHeight float32 = 102
	NotchEarRadius         float32 = 6
	NotchBottomRadius      float32 = 26
	NotchCanvasWidth               = 760
	NotchCanvasHeight              = 280
	NotchCollapsedW                = 160
	NotchCollapsedNoNotchW         = int(PillWidth) + 24
	NotchCollapsedH                = 18

	NotchDropWidth      float32 = 612
	NotchDropHeight     float32 = 186
	NotchOrganizeWidth  float32 = 560
	NotchOrganizeHeight float32 = 74

	MainWindowWidth  = 1120
	MainWindowHeight = 740
	MainWindowMinW   = 860
	MainWindowMinH   = 560
)

var (
	ColorPill         = ui.RGBA(61, 59, 54, 0.88)
	ColorNotchBlack   = ui.Hex("#292923")
	ColorNotchCard    = ui.Hex("#34342D")
	ColorNotchCardHov = ui.Hex("#414037")
	ColorNotchInputBg = ui.Hex("#22221D")
	ColorNotchAccent  = ui.Hex("#DFA183")
	ColorNotchFocus   = ui.Hex("#D89470")
	ColorNotchTeal    = ColorNotchAccent
	ColorNotchGreen   = ui.Hex("#779079")
	ColorNotchAmber   = ui.Hex("#C98A3A")
	ColorNotchWarn    = ui.Hex("#B86E1A")
	ColorNotchWhite   = ui.Hex("#F8F5ED")
	ColorNotchMuted   = ui.Hex("#AAA69C")
)
