package appui

import (
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	"assetry/internal/core/model"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
)

// 挂线双击直接放大预览浮窗：
// 双击挂线上的截图卡片时，在当前屏幕中央直接弹出 Tendedero 磨砂玻璃高清放大预览，
// 绝不激活主应用、绝不拉起或切换至 assetry 主窗口；按 Esc / Space / 点击背景 / 双击图片即可关闭。

const (
	linePreviewWindowLevel    = 5 // NSFloatingWindowLevel(3) + 2，高于挂线(3)与飞行层(4)
	linePreviewMaxPixels      = 2400
	linePreviewMaxFileBytes   = 16 * 1024 * 1024
	linePreviewToolbarHeight  = 36
	linePreviewToolbarGap     = 14
	linePreviewCopiedFlashDur = 1200 * time.Millisecond
)

type linePreviewState struct {
	win           *mygo.Window
	open          bool
	uid           string
	uids          []string
	openedAt      time.Time
	bmpPath       string
	bmp           *ui.Bitmap
	copiedUntil   time.Time
	screenBounds  LineRect
	visibleBounds LineRect
}

// ComputePreviewCardSize 计算放大预览玻璃卡的屏幕尺寸：
// 保持原图宽高比，最大不超过可见屏幕 80%×78%（上限 1280×860pt），
// 小图最多放大 2 倍避免糊成马赛克，外包 4pt 同心磨砂玻璃框。
func ComputePreviewCardSize(imgW, imgH, availW, availH float32) (cardW, cardH, photoW, photoH float32) {
	if availW <= 0 {
		availW = 1440
	}
	if availH <= 0 {
		availH = 875
	}
	maxW := min(availW*0.80, float32(1280)) - LineFrameInset*2
	maxH := min(availH*0.78, float32(860)) - LineFrameInset*2 - linePreviewToolbarHeight - linePreviewToolbarGap
	if maxW < 240 {
		maxW = 240
	}
	if maxH < 180 {
		maxH = 180
	}
	if imgW <= 0 || imgH <= 0 {
		photoW = min(maxW, float32(720))
		photoH = min(maxH, float32(480))
	} else {
		scale := min(maxW/imgW, maxH/imgH)
		// 避免微小截图被过度拉伸糊掉（上限 2.0 倍）
		if scale > 2.0 {
			scale = 2.0
		}
		photoW = float32(math.Round(float64(imgW * scale)))
		photoH = float32(math.Round(float64(imgH * scale)))
		if photoW < 120 {
			photoW = 120
		}
		if photoH < 90 {
			photoH = 90
		}
	}
	return photoW + LineFrameInset*2, photoH + LineFrameInset*2, photoW, photoH
}

// collectLinePreviewUIDs 收集当前挂线左右区所有可见截图 UID（按左 Pin → 右最新流顺序），供预览左右翻页。
func (a *AppController) collectLinePreviewUIDs() []string {
	screenW := a.lineScreenW
	if screenW <= 0 {
		screenW = 1440
	}
	layout := a.buildLineLayout(screenW)
	out := make([]string, 0, len(layout.Placements))
	seen := make(map[string]bool, len(layout.Placements))
	for _, pl := range layout.Placements {
		if pl.Falling || pl.UID == "" || seen[pl.UID] {
			continue
		}
		if pl.Kind != LineTilePin && pl.Kind != LineTileFlow {
			continue
		}
		seen[pl.UID] = true
		out = append(out, pl.UID)
	}
	return out
}

// openLinePreview 双击挂线截图直接打开高清放大预览（绝不跳入主应用窗口）。
func (a *AppController) openLinePreview(uid string) bool {
	uid = strings.TrimSpace(uid)
	if uid == "" {
		return false
	}
	item, ok := a.lineItemByUID(uid)
	if !ok {
		return false
	}
	uids := a.collectLinePreviewUIDs()
	found := false
	for _, u := range uids {
		if u == uid {
			found = true
			break
		}
	}
	if !found {
		uids = append([]string{uid}, uids...)
	}

	metrics := a.lineLastMetrics
	if metrics.Bounds.W <= 0 {
		if _, _, _, _, m, qok := queryPointerAndDisplay(); qok {
			metrics = m
		} else {
			metrics = a.fallbackScreenMetrics()
		}
	}

	a.linePreview.open = true
	a.linePreview.uid = uid
	a.linePreview.uids = uids
	a.linePreview.openedAt = time.Now()
	a.linePreview.copiedUntil = time.Time{}
	a.linePreview.screenBounds = metrics.Bounds
	a.linePreview.visibleBounds = metrics.VisibleFrame
	a.loadLinePreviewBitmap(item)

	if !a.appReady {
		return true
	}
	a.ensureLinePreviewWindow(metrics)
	if a.linePreview.win != nil && !a.linePreview.win.IsDestroyed() {
		bounds := mygo.Rectangle{
			X:      int(math.Round(float64(metrics.Bounds.X))),
			Y:      int(math.Round(float64(metrics.Bounds.Y))),
			Width:  int(math.Round(float64(metrics.Bounds.W))),
			Height: int(math.Round(float64(metrics.Bounds.H))),
		}
		applyOverlayWindowLevel(a.linePreview.win, linePreviewWindowLevel, bounds)
		a.linePreview.win.SetIgnoreMouseEvents(false)
		a.linePreview.win.ShowInactive()
		orderFrontNonActivatingKey(a.linePreview.win)
		a.linePreview.win.Invalidate()
	}
	return true
}

func (a *AppController) loadLinePreviewBitmap(item model.AssetItem) {
	path := ""
	if item.Kind == model.AssetKindImage && strings.TrimSpace(item.LocalFilePath) != "" {
		path = strings.TrimSpace(item.LocalFilePath)
	}
	if path == "" && strings.TrimSpace(item.ThumbPath) != "" {
		path = strings.TrimSpace(item.ThumbPath)
	}
	if path == "" {
		a.linePreview.bmpPath = ""
		a.linePreview.bmp = nil
		return
	}
	if a.linePreview.bmpPath == path && a.linePreview.bmp != nil {
		return
	}
	a.linePreview.bmpPath = path
	a.linePreview.bmp = decodeScaledBitmapFile(path, linePreviewMaxPixels, linePreviewMaxFileBytes)
	if a.linePreview.bmp == nil && a.bitmaps != nil {
		a.linePreview.bmp = a.bitmaps.getForItem(item)
	}
}

func decodeScaledBitmapFile(path string, maxPixels int, maxBytes int64) *ui.Bitmap {
	if path == "" {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > maxBytes {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return nil
	}
	bmp, err := ui.DecodeBitmapScaled(raw, maxPixels)
	if err != nil {
		return nil
	}
	return bmp
}

func (a *AppController) ensureLinePreviewWindow(metrics ScreenMetrics) {
	if a.linePreview.win != nil && !a.linePreview.win.IsDestroyed() {
		return
	}
	w := mygo.NewWindow(mygo.WindowOptions{
		Title:         "assetry-line-preview",
		X:             int(math.Round(float64(metrics.Bounds.X))),
		Y:             int(math.Round(float64(metrics.Bounds.Y))),
		Width:         max(1, int(math.Round(float64(metrics.Bounds.W)))),
		Height:        max(1, int(math.Round(float64(metrics.Bounds.H)))),
		Frameless:     true,
		Transparent:   true,
		AlwaysOnTop:   true,
		DisableResize: true,
		DisableMove:   true,
		DisableShadow: true,
		Panel:         true,
		Hidden:        true,
		Content:       ui.View(a.renderLinePreviewView),
	})
	w.SetVisibleOnAllWorkspaces(true)
	w.OnClose(func(e *mygo.CloseEvent) {
		if !a.quitting {
			e.PreventDefault()
			a.closeLinePreview()
		}
	})
	a.linePreview.win = w
}

// stepLinePreview 切换到上一张/下一张挂线截图（step = -1 / +1）。
func (a *AppController) stepLinePreview(step int) bool {
	if !a.linePreview.open || len(a.linePreview.uids) <= 1 {
		return false
	}
	idx := -1
	for i, u := range a.linePreview.uids {
		if u == a.linePreview.uid {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false
	}
	next := idx + step
	if next < 0 || next >= len(a.linePreview.uids) {
		return false
	}
	nextUID := a.linePreview.uids[next]
	item, ok := a.lineItemByUID(nextUID)
	if !ok {
		return false
	}
	a.linePreview.uid = nextUID
	a.linePreview.copiedUntil = time.Time{}
	a.loadLinePreviewBitmap(item)
	if a.linePreview.win != nil && !a.linePreview.win.IsDestroyed() {
		a.linePreview.win.Invalidate()
	}
	return true
}

func (a *AppController) closeLinePreview() {
	if !a.linePreview.open && (a.linePreview.win == nil || a.linePreview.win.IsDestroyed()) {
		return
	}
	a.linePreview.open = false
	a.linePreview.uid = ""
	a.linePreview.bmp = nil
	a.linePreview.bmpPath = ""
	if a.linePreview.win != nil && !a.linePreview.win.IsDestroyed() {
		a.linePreview.win.Hide()
	}
}

func (a *AppController) cleanupLinePreview() {
	a.closeLinePreview()
	if a.linePreview.win != nil && !a.linePreview.win.IsDestroyed() {
		a.linePreview.win.Destroy()
	}
	a.linePreview.win = nil
}

func (a *AppController) renderLinePreviewView(c *ui.Context) {
	if !a.linePreview.open {
		return
	}
	dark := systemIsDarkAppearance()
	if dark {
		c.SetTheme(darkTheme())
	} else {
		c.SetTheme(lightTheme())
	}
	c.Root().Background(ui.Transparent)

	// 键盘快捷关闭与翻页：Esc / Space 关闭，← / → 切换，Cmd+C 复制。
	if c.Shortcut(0, ui.KeyEscape) || c.Shortcut(0, ui.KeySpace) {
		a.closeLinePreview()
		return
	}
	if c.Shortcut(0, ui.KeyLeft) {
		a.stepLinePreview(-1)
	}
	if c.Shortcut(0, ui.KeyRight) {
		a.stepLinePreview(1)
	}

	item, ok := a.lineItemByUID(a.linePreview.uid)
	if !ok {
		a.closeLinePreview()
		return
	}
	if c.Shortcut(ui.Cmd, ui.KeyC) {
		a.copyItemFromLine(item, "")
		a.linePreview.copiedUntil = time.Now().Add(linePreviewCopiedFlashDur)
	}

	now := c.Now()
	showCopied := !a.linePreview.copiedUntil.IsZero() && now.Before(a.linePreview.copiedUntil)
	if showCopied {
		c.After(a.linePreview.copiedUntil.Sub(now))
	}

	scr := a.linePreview.screenBounds
	vis := a.linePreview.visibleBounds
	if scr.W <= 0 {
		scr = LineRect{W: 1440, H: 900}
	}
	if vis.W <= 0 {
		vis = scr
	}

	var imgW, imgH float32
	if a.linePreview.bmp != nil {
		bw, bh := a.linePreview.bmp.Size()
		imgW, imgH = float32(bw), float32(bh)
	} else if item.PixelWidth > 0 && item.PixelHeight > 0 {
		imgW, imgH = float32(item.PixelWidth), float32(item.PixelHeight)
	}
	cardW, cardH, photoW, photoH := ComputePreviewCardSize(imgW, imgH, vis.W, vis.H)

	// 卡片在预览窗（坐标原点 = scr.X, scr.Y）中的居中坐标（为下方操作胶囊留视觉平衡）。
	visLocalX := vis.X - scr.X
	visLocalY := vis.Y - scr.Y
	totalH := cardH + linePreviewToolbarGap + linePreviewToolbarHeight
	cardX := visLocalX + (vis.W-cardW)/2
	cardY := visLocalY + (vis.H-totalH)/2
	if cardY < visLocalY+24 {
		cardY = visLocalY + 24
	}

	// 入场弹性放大（对齐 Tendedero ZoomView.Grown：0.92 → 1.00，260ms 阻尼弹簧）。
	scale := float32(1)
	alpha := float32(1)
	if !notchReduceMotion() {
		t := c.Root().Spring("line-preview-in-"+a.linePreview.uid, 1.0, ui.SpringOptions{
			Duration: 260 * time.Millisecond,
			Bounce:   0.14,
		})
		scale = 0.92 + 0.08*t
		alpha = min(1, max(0, t))
	}

	var cardHit, toolbarHit bool

	// 柔和暗色遮罩：点击空白处立即关闭。
	backdrop := ui.Box(c.Key("line-preview-backdrop")).Fill().
		Background(ui.RGBA(0, 0, 0, 0.36*alpha))
	backdrop.Children(func() {
		// 中央放大玻璃画框（Tendedero 风格同心圆角 + 顶部亮白渐变描边 + 柔和投影）。
		frame := ui.Box(c.Key("line-preview-card")).Absolute().
			Left(cardX).Top(cardY).Size(cardW, cardH).
			Radius(LineFrameRadius).
			Background(cardGlassFill(dark)).
			BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).
			Shadow(0, 14, 34, 0, ui.RGBA(0, 0, 0, 0.34)).
			TransformOrigin(0.5, 0.5).Scale(scale, scale).Opacity(alpha)

		frame.Children(func() {
			innerR := LineFrameRadius - LineFrameInset
			inner := ui.Box(c.Key("line-preview-inner")).Absolute().
				Left(LineFrameInset).Top(LineFrameInset).Size(photoW, photoH).
				Radius(innerR).Clip().
				DrawOver(func(p *ui.Painter, r ui.Rect) {
					p.Stroke(r, ui.RGBA(255, 255, 255, 0.18), innerR, 0.5)
				})
			inner.Children(func() {
				if a.linePreview.bmp != nil {
					ui.Image(c, a.linePreview.bmp).Size(photoW, photoH).Fit(ui.Contain).Clip()
				} else {
					fg, _ := glassTextColors(dark)
					ui.Box(c).Fill().Center().Children(func() {
						ui.Text(c, "无法加载截图预览").FontSize(13).TextColor(fg)
					})
				}
			})

			// 右上角极简关闭圆钮
			closeBtn := ui.Box(c.Key("line-preview-close-x")).Absolute().
				Top(10).Right(10).Size(24, 24).Radius(12).Center().
				Background(cardGlassFill(dark)).
				BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).
				Shadow(0, 2, 6, 0, ui.RGBA(0, 0, 0, 0.26)).
				Cursor(ui.CursorPointer).Tooltip("关闭预览（Esc）").
				Draw(func(p *ui.Painter, r ui.Rect) {
					drawCornerGlyph(p, r, false, dark)
				})
			if closeBtn.Clicked() {
				cardHit = true
				a.closeLinePreview()
			}
		})

		if frame.DoubleClicked() {
			cardHit = true
			a.closeLinePreview()
		} else if frame.Clicked() {
			cardHit = true
		}

		// 下方轻量磨砂玻璃控制胶囊：页码翻页 / 尺寸信息 / 复制 / 关闭。
		idx := 0
		for i, u := range a.linePreview.uids {
			if u == a.linePreview.uid {
				idx = i
				break
			}
		}
		total := len(a.linePreview.uids)
		fg, sub := glassTextColors(dark)
		barW := float32(300)
		if total > 1 {
			barW = 360
		}
		barX := visLocalX + (vis.W-barW)/2
		barY := cardY + cardH + linePreviewToolbarGap

		bar := ui.Row(c.Key("line-preview-bar")).Absolute().
			Left(barX).Top(barY).Size(barW, linePreviewToolbarHeight).
			Padding(0, 12).Gap(8).AlignItems(ui.Center).Radius(18).
			Material(glass.Glass{Native: true}).
			BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).
			Shadow(0, 8, 20, 0, ui.RGBA(0, 0, 0, 0.24)).
			Opacity(alpha)

		bar.Children(func() {
			if total > 1 {
				prevBtn := a.renderPreviewPillBtn(c, "prev", "←", idx > 0, dark)
				if prevBtn.Clicked() {
					toolbarHit = true
					a.stepLinePreview(-1)
				}
				ui.Text(c, fmt.Sprintf("%d / %d", idx+1, total)).FontSize(11).TextColor(sub).NoWrap()
				nextBtn := a.renderPreviewPillBtn(c, "next", "→", idx < total-1, dark)
				if nextBtn.Clicked() {
					toolbarHit = true
					a.stepLinePreview(1)
				}
			}
			dimText := strings.TrimSpace(item.Title)
			if item.PixelWidth > 0 && item.PixelHeight > 0 {
				dimText = fmt.Sprintf("%d × %d", item.PixelWidth, item.PixelHeight)
			}
			ui.Text(c, dimText).FontSize(11).TextColor(sub).Grow(1).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")

			copyLabel := "复制"
			if showCopied {
				copyLabel = "✓ 已复制"
			}
			copyBtn := a.renderPreviewPillBtn(c, "copy", copyLabel, true, dark)
			if copyBtn.Clicked() {
				toolbarHit = true
				a.copyItemFromLine(item, "")
				a.linePreview.copiedUntil = time.Now().Add(linePreviewCopiedFlashDur)
			}
			if item.Kind == model.AssetKindVideo && strings.TrimSpace(item.LocalFilePath) != "" {
				playBtn := a.renderPreviewPillBtn(c, "play", "播放", true, dark)
				if playBtn.Clicked() {
					toolbarHit = true
					_ = mygo.Shell.OpenPath(item.LocalFilePath)
					a.closeLinePreview()
				}
			}
			closeTextBtn := a.renderPreviewPillBtn(c, "close", "关闭", true, dark)
			if closeTextBtn.Clicked() {
				toolbarHit = true
				a.closeLinePreview()
			}
			_ = fg
		})
		if bar.Clicked() {
			toolbarHit = true
		}
	})

	if backdrop.Clicked() && !cardHit && !toolbarHit {
		a.closeLinePreview()
	}
}

func (a *AppController) renderPreviewPillBtn(c *ui.Context, key, label string, enabled, dark bool) ui.Element {
	bg := ui.RGBA(0, 0, 0, 0.08)
	fg := ui.Hex("#1D1D1F")
	if dark {
		bg = ui.RGBA(255, 255, 255, 0.14)
		fg = ui.Hex("#F5F5F7")
	}
	if !enabled {
		fg = fg.Alpha(0.35)
	}
	btn := ui.Box(c.Key("prev-btn-"+key)).Height(24).Padding(0, 9).Radius(12).Background(bg).Center()
	if enabled {
		btn.Cursor(ui.CursorPointer)
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(11).FontWeight(600).TextColor(fg).NoWrap()
	})
	return btn
}
