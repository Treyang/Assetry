package appui

import (
	_ "embed"
	"log"

	"github.com/egoist/mygo"
)

// 水平直挂绳（无弧线），32 像素 2× Retina 整像素对齐：双短夹居中悬挂两张圆角卡片。
// 预渲染为黑色透明模板，明暗着色交由 macOS 菜单栏。
//
//go:embed clothesline.png
var trayIconPNG []byte

func (a *AppController) setupTray() {
	if a == nil || !a.appReady || a.quitting || a.tray != nil {
		return
	}
	t, err := mygo.NewTray(mygo.TrayOptions{ID: "assetry-clothesline", Icon: trayIconPNG, IconIsTemplate: true, ToolTip: "assetry 顶部挂线", Menu: a.buildTrayMenu()})
	if err != nil {
		log.Printf("assetry/tray: 创建菜单栏状态图标失败: %v", err)
		return
	}
	a.tray = t
}
func (a *AppController) buildTrayMenu() *mygo.Menu {
	mi := func(label string, fn func()) *mygo.MenuItem {
		return &mygo.MenuItem{Label: label, Click: func(*mygo.MenuItem, *mygo.Window) { fn() }}
	}
	toggle := pick(a.view != nil && a.view.NotchState.Kind != NotchCollapsed, "收起挂线", "展开挂线")
	return mygo.NewMenu([]*mygo.MenuItem{
		mi(toggle, a.toggleNotchPreview), mi("打开 assetry 主窗口", a.openPrimarySurface), mygo.Separator(),
		mi("粘贴剪贴板到素材库", func() { a.pasteClipboardIntoLibrary(true) }), mi("清空最近截图", a.clearFlowFromLine), mygo.Separator(),
		mi("偏好设置…", a.openVueSettings), mygo.Separator(), mi("退出 assetry", a.triggerAppQuit),
	})
}
func (a *AppController) refreshTrayMenu() {
	when(a != nil && a.tray != nil && !a.quitting, func() { a.tray.SetMenu(a.buildTrayMenu()) })
}
func (a *AppController) cleanupTray() {
	when(a != nil && a.tray != nil, func() { a.tray.Destroy(); a.tray = nil })
}
