package appui

import (
	"assetry/internal/core/model"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
	"math"
	"os"
	"slices"
	"strings"
	"time"
)

const (
	linePreviewWindowLevel, linePreviewMaxPixels, linePreviewToolbarHeight, linePreviewToolbarGap = 5, 2400, 36, 14
	linePreviewMaxFileBytes                                                                       = 16 * 1024 * 1024
	linePreviewCopiedFlashDur                                                                     = 1200 * time.Millisecond
)

type linePreviewState struct {
	win                         *mygo.Window
	open                        bool
	uid, bmpPath                string
	uids                        []string
	openedAt, copiedUntil       time.Time
	bmp                         *ui.Bitmap
	screenBounds, visibleBounds LineRect
}

func ComputePreviewCardSize(imgW, imgH, availW, availH float32) (cardW, cardH, photoW, photoH float32) {
	aw, ah := posOr(availW, float32(1440)), posOr(availH, float32(875))
	maxW := max(float32(240), min(aw*0.80, float32(1280))-LineFrameInset*2)
	if maxH := max(float32(180), min(ah*0.78, float32(860))-LineFrameInset*2-linePreviewToolbarHeight-linePreviewToolbarGap); imgW <= 0 || imgH <= 0 {
		photoW, photoH = min(maxW, float32(720)), min(maxH, float32(480))
	} else {
		scale := min(float32(2.0), min(maxW/imgW, maxH/imgH))
		photoW, photoH = max(float32(120), float32(math.Round(float64(imgW*scale)))), max(float32(90), float32(math.Round(float64(imgH*scale))))
	}
	return photoW + LineFrameInset*2, photoH + LineFrameInset*2, photoW, photoH
}
func (a *AppController) collectLinePreviewUIDs() []string {
	layout := a.buildLineLayout(posOr(a.lineScreenW, float32(1440)))
	type itemPl struct {
		uid string
		x   float32
	}
	items, seen := make([]itemPl, 0, len(layout.Placements)), make(map[string]bool, len(layout.Placements))
	for _, pl := range layout.Placements {
		if !pl.Falling && pl.UID != "" && !seen[pl.UID] && (pl.Kind == LineTilePin || pl.Kind == LineTileFlow) {
			seen[pl.UID] = true
			items = append(items, itemPl{uid: pl.UID, x: pl.Rect.X})
		}
	}
	slices.SortStableFunc(items, func(a, b itemPl) int {
		if a.x < b.x {
			return -1
		}
		if a.x > b.x {
			return 1
		}
		return 0
	})
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.uid
	}
	return out
}
func (a *AppController) openLinePreview(uid string) bool {
	if uid = strings.TrimSpace(uid); uid == "" {
		return false
	}
	item, ok := a.lineItemByUID(uid)
	if !ok {
		return false
	}
	uids := a.collectLinePreviewUIDs()
	when(!slices.Contains(uids, uid), func() { uids = append([]string{uid}, uids...) })
	metrics := a.currentScreenMetrics()
	a.linePreview.open, a.linePreview.uid, a.linePreview.uids, a.linePreview.openedAt, a.linePreview.copiedUntil = true, uid, uids, time.Now(), time.Time{}
	a.linePreview.screenBounds, a.linePreview.visibleBounds = metrics.Bounds, metrics.VisibleFrame
	a.loadLinePreviewBitmap(item)
	if !a.appReady {
		return true
	}
	if !winAlive(a.linePreview.win) {
		w := newOverlayWindow("assetry-line-preview", metrics.Bounds, a.renderLinePreviewView)
		w.OnClose(func(e *mygo.CloseEvent) { when(!a.quitting, func() { e.PreventDefault(); a.closeLinePreview() }) })
		a.linePreview.win = w
	}
	when(winAlive(a.linePreview.win), func() {
		applyOverlayWindowLevel(a.linePreview.win, linePreviewWindowLevel, rectFromLine(metrics.Bounds))
		a.linePreview.win.SetIgnoreMouseEvents(false)
		a.linePreview.win.ShowInactive()
		orderFrontNonActivatingKey(a.linePreview.win)
		a.linePreview.win.Invalidate()
	})
	return true
}
func (a *AppController) loadLinePreviewBitmap(item model.AssetItem) {
	p := strings.TrimSpace(pick(item.Kind == model.AssetKindImage && strings.TrimSpace(item.LocalFilePath) != "", item.LocalFilePath, item.ThumbPath))
	if p == "" {
		a.linePreview.bmpPath, a.linePreview.bmp = "", nil
		return
	}
	if a.linePreview.bmpPath == p && a.linePreview.bmp != nil {
		return
	}
	a.linePreview.bmpPath, a.linePreview.bmp = p, decodeScaledBitmapFile(p, linePreviewMaxPixels, linePreviewMaxFileBytes)
	when(a.linePreview.bmp == nil && a.bitmaps != nil, func() { a.linePreview.bmp = a.bitmaps.getForItem(item) })
}
func decodeScaledBitmapFile(p string, maxPixels int, maxBytes int64) *ui.Bitmap {
	if p == "" {
		return nil
	}
	if info, err := os.Stat(p); err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > maxBytes {
		return nil
	}
	raw, err := os.ReadFile(p)
	if err != nil || len(raw) == 0 {
		return nil
	}
	bmp, _ := ui.DecodeBitmapScaled(raw, maxPixels)
	return bmp
}
func (a *AppController) stepLinePreview(step int) bool {
	if !a.linePreview.open || len(a.linePreview.uids) <= 1 {
		return false
	}
	idx := slices.Index(a.linePreview.uids, a.linePreview.uid)
	next := idx + step
	if idx < 0 || next < 0 || next >= len(a.linePreview.uids) {
		return false
	}
	nextUID := a.linePreview.uids[next]
	item, ok := a.lineItemByUID(nextUID)
	if !ok {
		return false
	}
	a.linePreview.uid, a.linePreview.copiedUntil = nextUID, time.Time{}
	a.loadLinePreviewBitmap(item)
	when(winAlive(a.linePreview.win), func() { a.linePreview.win.Invalidate() })
	return true
}
func (a *AppController) closeLinePreview() {
	if !a.linePreview.open && !winAlive(a.linePreview.win) {
		return
	}
	a.linePreview.open, a.linePreview.uid, a.linePreview.bmp, a.linePreview.bmpPath = false, "", nil, ""
	when(winAlive(a.linePreview.win), func() { a.linePreview.win.Hide() })
}
func (a *AppController) cleanupLinePreview() {
	a.closeLinePreview()
	when(winAlive(a.linePreview.win), func() { a.linePreview.win.Destroy() })
	a.linePreview.win = nil
}
func (a *AppController) renderLinePreviewView(c *ui.Context) {
	if !a.linePreview.open {
		return
	}
	dark := systemIsDarkAppearance()
	c.SetTheme(pick(dark, darkTheme, lightTheme)())
	c.Root().Background(ui.Transparent)
	if c.Shortcut(0, ui.KeyEscape) || c.Shortcut(0, ui.KeySpace) {
		a.closeLinePreview()
		return
	}
	when(c.Shortcut(0, ui.KeyLeft), func() { a.stepLinePreview(-1) })
	when(c.Shortcut(0, ui.KeyRight), func() { a.stepLinePreview(1) })
	item, ok := a.lineItemByUID(a.linePreview.uid)
	if !ok {
		a.closeLinePreview()
		return
	}
	when(c.Shortcut(ui.Cmd, ui.KeyC), func() {
		a.copyItemFromLine(item, "")
		a.linePreview.copiedUntil = time.Now().Add(linePreviewCopiedFlashDur)
	})
	now := c.Now()
	showCopied := !a.linePreview.copiedUntil.IsZero() && now.Before(a.linePreview.copiedUntil)
	when(showCopied, func() { c.After(a.linePreview.copiedUntil.Sub(now)) })
	scr := pick(a.linePreview.screenBounds.W > 0, a.linePreview.screenBounds, LineRect{W: 1440, H: 900})
	vis := pick(a.linePreview.visibleBounds.W > 0, a.linePreview.visibleBounds, scr)
	var imgW, imgH float32
	if a.linePreview.bmp != nil {
		bw, bh := a.linePreview.bmp.Size()
		imgW, imgH = float32(bw), float32(bh)
	} else if item.PixelWidth > 0 && item.PixelHeight > 0 {
		imgW, imgH = float32(item.PixelWidth), float32(item.PixelHeight)
	}
	cardW, cardH, photoW, photoH := ComputePreviewCardSize(imgW, imgH, vis.W, vis.H)
	vlx, vly := vis.X-scr.X, vis.Y-scr.Y
	cardX, cardY := vlx+(vis.W-cardW)/2, max(vly+24, vly+(vis.H-(cardH+linePreviewToolbarGap+linePreviewToolbarHeight))/2)
	scale, alpha := float32(1), float32(1)
	if !notchReduceMotion() {
		t := c.Root().Spring("line-preview-in-"+a.linePreview.uid, 1.0, ui.SpringOptions{Duration: 260 * time.Millisecond, Bounce: 0.14})
		scale, alpha = 0.92+0.08*t, clampOrd(t, 0, 1)
	}
	var cardHit, toolbarHit bool
	backdrop := ui.Box(c.Key("line-preview-backdrop")).Fill().Background(ui.RGBA(0, 0, 0, 0.36*alpha))
	backdrop.Children(func() {
		frame := ui.Box(c.Key("line-preview-card")).Absolute().Left(cardX).Top(cardY).Size(cardW, cardH).Radius(LineFrameRadius).Background(cardGlassFill(dark)).BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).Shadow(0, 14, 34, 0, ui.RGBA(0, 0, 0, 0.34)).TransformOrigin(0.5, 0.5).Scale(scale, scale).Opacity(alpha)
		frame.Children(func() {
			innerR := LineFrameRadius - LineFrameInset
			ui.Box(c.Key("line-preview-inner")).Absolute().Left(LineFrameInset).Top(LineFrameInset).Size(photoW, photoH).Radius(innerR).Clip().DrawOver(func(p *ui.Painter, r ui.Rect) { p.Stroke(r, ui.RGBA(255, 255, 255, 0.18), innerR, 0.5) }).Children(func() {
				if a.linePreview.bmp != nil {
					ui.Image(c, a.linePreview.bmp).Size(photoW, photoH).Fit(ui.Contain).Clip()
				} else {
					fg, _ := glassTextColors(dark)
					ui.Box(c).Fill().Center().Children(func() { ui.Text(c, "无法加载截图预览").FontSize(13).TextColor(fg) })
				}
			})
			closeBtn := ui.Box(c.Key("line-preview-close-x")).Absolute().Top(10).Right(10).Size(24, 24).Radius(12).Center().Background(cardGlassFill(dark)).BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).Shadow(0, 2, 6, 0, ui.RGBA(0, 0, 0, 0.26)).Cursor(ui.CursorPointer).Tooltip("关闭预览（Esc）").Draw(func(p *ui.Painter, r ui.Rect) { drawCornerGlyph(p, r, false, dark) })
			when(closeBtn.Clicked(), func() { cardHit = true; a.closeLinePreview() })
		})
		if frame.DoubleClicked() {
			cardHit = true
			a.closeLinePreview()
		} else if frame.Clicked() {
			cardHit = true
		}
		idx, total := max(0, slices.Index(a.linePreview.uids, a.linePreview.uid)), len(a.linePreview.uids)
		_, sub := glassTextColors(dark)
		barW := pick(total > 1, float32(360), float32(300))
		bar := ui.Row(c.Key("line-preview-bar")).Absolute().Left(vlx+(vis.W-barW)/2).Top(cardY+cardH+linePreviewToolbarGap).Size(barW, linePreviewToolbarHeight).Padding(0, 12).Gap(8).AlignItems(ui.Center).Radius(18).Material(glass.Glass{Native: true}).BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).Shadow(0, 8, 20, 0, ui.RGBA(0, 0, 0, 0.24)).Opacity(alpha)
		bar.Children(func() {
			when(total > 1, func() {
				when(a.renderPreviewPillBtn(c, "prev", "←", idx > 0, dark).Clicked(), func() { toolbarHit = true; a.stepLinePreview(-1) })
				ui.Text(c, fmt.Sprintf("%d / %d", idx+1, total)).FontSize(11).TextColor(sub).NoWrap()
				when(a.renderPreviewPillBtn(c, "next", "→", idx < total-1, dark).Clicked(), func() { toolbarHit = true; a.stepLinePreview(1) })
			})
			dim := pick(item.PixelWidth > 0 && item.PixelHeight > 0, fmt.Sprintf("%d × %d", item.PixelWidth, item.PixelHeight), strings.TrimSpace(item.Title))
			ui.Text(c, dim).FontSize(11).TextColor(sub).Grow(1).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
			when(a.renderPreviewPillBtn(c, "copy", pick(showCopied, "✓ 已复制", "复制"), true, dark).Clicked(), func() {
				toolbarHit = true
				a.copyItemFromLine(item, "")
				a.linePreview.copiedUntil = time.Now().Add(linePreviewCopiedFlashDur)
			})
			when(item.Kind == model.AssetKindVideo && strings.TrimSpace(item.LocalFilePath) != "", func() {
				when(a.renderPreviewPillBtn(c, "play", "播放", true, dark).Clicked(), func() { toolbarHit = true; _ = mygo.Shell.OpenPath(item.LocalFilePath); a.closeLinePreview() })
			})
			when(a.renderPreviewPillBtn(c, "close", "关闭", true, dark).Clicked(), func() { toolbarHit = true; a.closeLinePreview() })
		})
		when(bar.Clicked(), func() { toolbarHit = true })
	})
	when(backdrop.Clicked() && !cardHit && !toolbarHit, a.closeLinePreview)
}
func (a *AppController) renderPreviewPillBtn(c *ui.Context, key, label string, enabled, dark bool) ui.Element {
	bg, fg := pick(dark, ui.RGBA(255, 255, 255, 0.14), ui.RGBA(0, 0, 0, 0.08)), pick(dark, ui.Hex("#F5F5F7"), ui.Hex("#1D1D1F"))
	when(!enabled, func() { fg = fg.Alpha(0.35) })
	btn := ui.Box(c.Key("prev-btn-"+key)).Height(24).Padding(0, 9).Radius(12).Background(bg).Center()
	when(enabled, func() { btn.Cursor(ui.CursorPointer) })
	btn.Children(func() { ui.Text(c, label).FontSize(11).FontWeight(600).TextColor(fg).NoWrap() })
	return btn
}
