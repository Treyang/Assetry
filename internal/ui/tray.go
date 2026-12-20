package appui

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"log"
	"math"

	"github.com/egoist/mygo"
)

func buildTrayIconPNG() []byte {
	const size = 32
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	blend := func(x, y int, alpha uint8) {
		if x < 0 || x >= size || y < 0 || y >= size || alpha == 0 {
			return
		}
		cur := img.NRGBAAt(x, y)
		a := min(uint16(255), uint16(cur.A)+uint16(alpha)-(uint16(cur.A)*uint16(alpha))/255)
		img.SetNRGBA(x, y, color.NRGBA{A: uint8(a)})
	}
	for step := 0; step <= 80; step++ {
		t := float64(step) / 80.0
		fx, fy, r := 2.0+t*28.0, 7.5+12.0*t*(1.0-t), 1.05
		for y := int(math.Floor(fy - r - 1)); y <= int(math.Ceil(fy+r+1)); y++ {
			for x := int(math.Floor(fx - r - 1)); x <= int(math.Ceil(fx+r+1)); x++ {
				if d := math.Hypot(float64(x)+0.5-fx, float64(y)+0.5-fy); d <= r+0.75 {
					blend(x, y, uint8(math.Round(clampOrd(r+0.5-d, 0, 1)*255)))
				}
			}
		}
	}
	for y := 7; y <= 14; y++ {
		for x := 14; x <= 17; x++ {
			blend(x, y, 255)
		}
	}
	const cx, cy, hw, hh, rad, stroke, rot = 16.0, 18.5, 7.5, 6.2, 2.6, 1.9, -0.06
	cosR, sinR := math.Cos(rot), math.Sin(rot)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			dx, dy := float64(x)+0.5-cx, float64(y)+0.5-cy
			qx, qy := math.Abs(dx*cosR-dy*sinR)-(hw-rad), math.Abs(dx*sinR+dy*cosR)-(hh-rad)
			sdf := math.Hypot(math.Max(qx, 0), math.Max(qy, 0)) + math.Min(math.Max(qx, qy), 0) - rad
			if dist := math.Abs(sdf + stroke/2); dist <= stroke/2+0.65 {
				blend(x, y, uint8(math.Round(clampOrd(stroke/2+0.35-dist, 0, 1)*255)))
			}
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func (a *AppController) setupTray() {
	if a == nil || !a.appReady || a.quitting || a.tray != nil {
		return
	}
	t, err := mygo.NewTray(mygo.TrayOptions{ID: "assetry-clothesline", Icon: buildTrayIconPNG(), IconIsTemplate: true, ToolTip: "assetry 顶部挂线", Menu: a.buildTrayMenu()})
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
		mi("粘贴剪贴板到素材库", func() { a.pasteClipboardIntoLibrary(true) }), mi("清空挂线右区", a.clearFlowFromLine), mygo.Separator(),
		mi("偏好设置…", a.openVueSettings), mygo.Separator(), mi("退出 assetry", a.triggerAppQuit),
	})
}
func (a *AppController) refreshTrayMenu() {
	when(a != nil && a.tray != nil && !a.quitting, func() { a.tray.SetMenu(a.buildTrayMenu()) })
}
func (a *AppController) cleanupTray() {
	when(a != nil && a.tray != nil, func() { a.tray.Destroy(); a.tray = nil })
}
