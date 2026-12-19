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

// macOS 菜单栏状态图标（024 A3 拍板）：
// 原创纯 Go 绘制 32×32（16pt @2x）单色模板 PNG（微弯挂绳 + 居中衣夹与小卡轮廓），
// IconIsTemplate: true 自动跟随系统浅/暗菜单栏；仅在生产 WhenReady 时创建，无头单测绝不触碰宿主机菜单栏。

func buildTrayIconPNG() []byte {
	const size = 32
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	blend := func(x, y int, alpha uint8) {
		if x < 0 || x >= size || y < 0 || y >= size || alpha == 0 {
			return
		}
		cur := img.NRGBAAt(x, y)
		a := uint16(cur.A) + uint16(alpha) - (uint16(cur.A)*uint16(alpha))/255
		if a > 255 {
			a = 255
		}
		img.SetNRGBA(x, y, color.NRGBA{R: 0, G: 0, B: 0, A: uint8(a)})
	}
	// 抗锯齿点绘制工具。
	plotAA := func(fx, fy, radius float64) {
		minX := int(math.Floor(fx - radius - 1))
		maxX := int(math.Ceil(fx + radius + 1))
		minY := int(math.Floor(fy - radius - 1))
		maxY := int(math.Ceil(fy + radius + 1))
		for y := minY; y <= maxY; y++ {
			for x := minX; x <= maxX; x++ {
				d := math.Hypot(float64(x)+0.5-fx, float64(y)+0.5-fy)
				if d <= radius+0.75 {
					cov := math.Max(0, math.Min(1, radius+0.5-d))
					blend(x, y, uint8(math.Round(cov*255)))
				}
			}
		}
	}

	// 1. 顶部微弯抛物线挂绳（x: 2..30, y: 7.5 端点向下弯至 10.5）。
	for step := 0; step <= 80; step++ {
		t := float64(step) / 80.0
		fx := 2.0 + t*28.0
		fy := 7.5 + 4.0*3.0*t*(1.0-t)
		plotAA(fx, fy, 1.05)
	}

	// 2. 顶部小衣夹（居中 16, y: 7..14）。
	for y := 7; y <= 14; y++ {
		for x := 14; x <= 17; x++ {
			blend(x, y, 255)
		}
	}

	// 3. 挂在衣夹下的圆角卡片描边轮廓（x: 8..24, y: 12..25, 2px 线宽），带微小自然倾斜感。
	const (
		cx, cy = 16.0, 18.5
		hw, hh = 7.5, 6.2
		rad    = 2.6
		stroke = 1.9
	)
	rot := -0.06 // 轻微约 -3.4° 倾斜，一眼识别晾衣绳卡片意象
	cosR, sinR := math.Cos(rot), math.Sin(rot)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			dx := float64(x) + 0.5 - cx
			dy := float64(y) + 0.5 - cy
			lx := dx*cosR - dy*sinR
			ly := dx*sinR + dy*cosR
			qx := math.Abs(lx) - (hw - rad)
			qy := math.Abs(ly) - (hh - rad)
			sdf := math.Hypot(math.Max(qx, 0), math.Max(qy, 0)) + math.Min(math.Max(qx, qy), 0) - rad
			// 仅描边卡片外圈，内部留空通透。
			dist := math.Abs(sdf + stroke/2)
			if dist <= stroke/2+0.65 {
				cov := math.Max(0, math.Min(1, stroke/2+0.35-dist))
				blend(x, y, uint8(math.Round(cov*255)))
			}
		}
	}

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

// setupTray 创建 macOS 菜单栏常驻图标（仅生产运行态调用）。
func (a *AppController) setupTray() {
	if a == nil || !a.appReady || a.quitting || a.tray != nil {
		return
	}
	t, err := mygo.NewTray(mygo.TrayOptions{
		ID:             "assetry-clothesline",
		Icon:           buildTrayIconPNG(),
		IconIsTemplate: true,
		ToolTip:        "assetry 顶部挂线",
		Menu:           a.buildTrayMenu(),
	})
	if err != nil {
		log.Printf("assetry/tray: 创建菜单栏状态图标失败: %v", err)
		return
	}
	a.tray = t
}

func (a *AppController) buildTrayMenu() *mygo.Menu {
	toggleLabel := "展开挂线"
	if a.view != nil && a.view.NotchState.Kind != NotchCollapsed {
		toggleLabel = "收起挂线"
	}
	return mygo.NewMenu([]*mygo.MenuItem{
		{Label: toggleLabel, Click: func(*mygo.MenuItem, *mygo.Window) { a.toggleNotchPreview() }},
		{Label: "打开 assetry 主窗口", Click: func(*mygo.MenuItem, *mygo.Window) { a.openPrimarySurface() }},
		mygo.Separator(),
		{Label: "粘贴剪贴板到素材库", Click: func(*mygo.MenuItem, *mygo.Window) { a.pasteClipboardIntoLibrary(true) }},
		{Label: "清空挂线右区", Click: func(*mygo.MenuItem, *mygo.Window) { a.clearFlowFromLine() }},
		mygo.Separator(),
		{Label: "偏好设置…", Click: func(*mygo.MenuItem, *mygo.Window) { a.openVueSettings() }},
		mygo.Separator(),
		{Label: "退出 assetry", Click: func(*mygo.MenuItem, *mygo.Window) { a.triggerAppQuit() }},
	})
}

func (a *AppController) refreshTrayMenu() {
	if a == nil || a.tray == nil || a.quitting {
		return
	}
	a.tray.SetMenu(a.buildTrayMenu())
}

func (a *AppController) cleanupTray() {
	if a == nil || a.tray == nil {
		return
	}
	a.tray.Destroy()
	a.tray = nil
}
