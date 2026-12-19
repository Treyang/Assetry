package appui

import "github.com/egoist/mygo/ui"

// 顶部挂线与主窗口几何尺寸常量及挂线/磨砂浮条辅助色 Token（主窗口配色全权由 Vue 3 CSS 令牌管理）。
const (
	// 轻量磨砂玻璃浮条尺寸（顶边拖入接收胶囊 & 收容后整理浮条）。
	NotchDropWidth      float32 = 420
	NotchDropHeight     float32 = 104
	NotchOrganizeWidth  float32 = 520
	NotchOrganizeHeight float32 = 62

	MainWindowWidth  = 1120
	MainWindowHeight = 740
	MainWindowMinW   = 860
	MainWindowMinH   = 560
)

var (
	ColorNotchBlack   = ui.Hex("#1C1C1E")
	ColorNotchCard    = ui.Hex("#2C2C2E")
	ColorNotchCardHov = ui.Hex("#3A3A3C")
	ColorNotchInputBg = ui.Hex("#222224")
	ColorNotchAccent  = ui.Hex("#DFA183")
	ColorNotchFocus   = ui.Hex("#D89470")
	ColorNotchTeal    = ColorNotchAccent
	ColorNotchGreen   = ui.Hex("#4CA86B")
	ColorNotchAmber   = ui.Hex("#C98A3A")
	ColorNotchWarn    = ui.Hex("#B86E1A")
	ColorNotchWhite   = ui.Hex("#F8F8FA")
	ColorNotchMuted   = ui.Hex("#8E8E93")
)
