package appui

import (
	"math"
	"strings"
	"time"

	"assetry/internal/core/capture"
	"assetry/internal/core/model"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// 1:1 复刻 Tendedero CaptureFlight.swift：
// 1. 截屏飞挂（fly）：从 macOS 记录的截屏屏幕坐标起飞，沿 30pt 上拱抛物线（0.65s easeInOutCubic）
//    缩小、倾斜并渐显 16pt/12pt 同心磨砂玻璃框与 9×26pt 拉丝铝制衣夹（chrome = smooth(k, 0.35, 1.0)）；
//    落地瞬间挂线真实卡片 0.16s 淡入并触发 2.2° 轻晃（land），覆盖层同步 0.16s 交叉淡出。
// 2. 弃置下坠（fall）：在全屏透明覆盖窗上绘制 520pt 加速下坠（0.55s easeIn 立方加速 + 旋转淡出），
//    彻底避免被 210pt 挂线面板底沿裁切。

const (
	captureFlightWindowLevel   = 4 // NSFloatingWindowLevel(3) + 1，位于挂线(3)之上、菜单栏(24)之下
	captureFlightDuration      = 650 * time.Millisecond
	captureFlightArcPt         = float32(30.0)
	captureFlightFadeOutDur    = 160 * time.Millisecond
	captureFlightMaxConcurrent = 2
	captureLandNudgeDeg        = 2.2
	captureFlightMaxBitmapPx   = 1500
	captureFlightMinBitmapPx   = 400
	captureFlightMaxFileBytes  = 16 * 1024 * 1024
)

// CaptureFlightFrame 单帧截屏飞行插值几何与外观状态（全部为纯数值，100% 可单测）。
type CaptureFlightFrame struct {
	TopX          float32 // 卡片顶沿中点全局 X
	TopY          float32 // 卡片顶沿全局 Y（含 30pt 向上抛物线弧拱）
	W             float32 // 当前卡片玻璃框宽
	H             float32 // 当前卡片玻璃框高
	Radius        float32 // 外框圆角（0 → 16pt）
	Inset         float32 // 玻璃边框内边距（0 → 4pt）
	InnerRadius   float32 // 内图同心圆角（0 → 12pt）
	TiltDeg       float32 // 顺时针旋转角（0 → baseTilt）
	ChromeOpacity float32 // 磨砂玻璃框、高光边与铝制衣夹不透明度（smoothstep(k, 0.35, 1.0)）
	Progress      float64 // 缓动后进度 k ∈ [0, 1]
}

// FlightEaseInOutCubic 对齐 Tendedero CaptureFlight.easeInOutCubic。
func FlightEaseInOutCubic(raw float64) float64 {
	if raw <= 0 {
		return 0
	}
	if raw >= 1 {
		return 1
	}
	if raw < 0.5 {
		return 4 * raw * raw * raw
	}
	t := -2*raw + 2
	return 1 - (t*t*t)/2
}

// FlightSmoothStep 对齐 Tendedero CaptureFlight.smooth(x, a, b)。
func FlightSmoothStep(x, a, b float64) float64 {
	if b <= a {
		if x >= b {
			return 1
		}
		return 0
	}
	t := (x - a) / (b - a)
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	return t * t * (3 - 2*t)
}

// ComputeCaptureFlightFrame 计算截屏飞挂在 elapsed 时刻的完整几何与外观插值（对齐 CaptureFlight.update）。
func ComputeCaptureFlightFrame(from, to LineRect, baseTilt float32, elapsed time.Duration) (CaptureFlightFrame, bool) {
	raw := float64(elapsed) / float64(captureFlightDuration)
	if raw < 0 {
		raw = 0
	}
	done := raw >= 1
	if done {
		raw = 1
	}
	k := FlightEaseInOutCubic(raw)
	chrome := float32(FlightSmoothStep(k, 0.35, 1.0))
	kf := float32(k)
	lerp := func(a, b float32) float32 { return a + (b-a)*kf }

	w := lerp(from.W, to.W)
	h := lerp(from.H, to.H)
	topX := lerp(from.CenterX(), to.CenterX())
	// 顶左坐标系 Y 向下：向上拱起 30pt 即减去 sin(π*k)*30（对应 AppKit 的 +sin(π*k)*30）。
	topY := lerp(from.Y, to.Y) - float32(math.Sin(math.Pi*k))*captureFlightArcPt
	radius := lerp(0, LineFrameRadius)
	inset := LineFrameInset * kf
	innerRadius := max(float32(0), radius-inset)

	return CaptureFlightFrame{
		TopX:          topX,
		TopY:          topY,
		W:             w,
		H:             h,
		Radius:        radius,
		Inset:         inset,
		InnerRadius:   innerRadius,
		TiltDeg:       baseTilt * kf,
		ChromeOpacity: chrome,
		Progress:      k,
	}, done
}

type activeCaptureFlight struct {
	uid       string
	bmp       *ui.Bitmap
	from      LineRect // 全局顶左坐标
	to        LineRect // 全局顶左坐标
	tilt      float32
	startedAt time.Time
	landed    bool
	landedAt  time.Time
}

type activeCaptureFall struct {
	uid       string
	bmp       *ui.Bitmap
	item      model.AssetItem
	cardRect  LineRect // 全局顶左坐标
	tilt      float32
	pinned    bool
	startedAt time.Time
}

type lineFlightState struct {
	win          *mygo.Window
	screenBounds LineRect
	flights      []*activeCaptureFlight
	falls        []*activeCaptureFall
}

func (a *AppController) activeCaptureFlightCount() int {
	n := 0
	for _, f := range a.lineFlight.flights {
		if !f.landed {
			n++
		}
	}
	return n
}

func (a *AppController) isLineCardFlying(uid string) bool {
	if uid == "" || a.lineFlyingUIDs == nil {
		return false
	}
	return a.lineFlyingUIDs[uid]
}

// landFlyingCard 飞行到达落位瞬间触发：取消隐藏槽，真实卡片以 0.16s easeOut 淡入并执行 2.2° 轻晃。
func (a *AppController) landFlyingCard(uid string, now time.Time) {
	if uid == "" {
		return
	}
	if a.lineFlyingUIDs != nil {
		delete(a.lineFlyingUIDs, uid)
	}
	a.ensureLineAnimMaps()
	if a.lineLandedAt == nil {
		a.lineLandedAt = make(map[string]time.Time)
	}
	a.lineLandedAt[uid] = now
	// 飞挂到位的卡片不再触发普通 -46pt 跌落与 16° 到达钟摆，仅按 Tendedero PeggedView.land() 轻晃 2.2°。
	key := "flow:" + uid
	a.lineCardMotion[key] = &lineCardAnim{firstSeenAt: now.Add(-10 * time.Second)}
	if !notchReduceMotion() {
		a.nudgeLineCard(key, captureLandNudgeDeg, now)
	}
	a.invalidateNotch()
}

// afterScreenshotIngest 新截屏文件原地入库后的挂线动效编排（1:1 对齐 Tendedero AppDelegate.hangCapture）：
// 具备合法截屏屏幕坐标且未达并发上限时，先在截屏所在屏展开挂线、隐藏真实槽位并启动全屏飞挂动画；
// 否则自动回退为挂线预览 + 标准跌落摆动。
func (a *AppController) afterScreenshotIngest(item *model.AssetItem, from capture.CaptureRect, hasFrom bool) {
	if item == nil {
		return
	}
	a.view.SelectedItemID = item.ID

	// 决定本次是否播放 Tendedero 飞挂动画。
	canFly := a.appReady && a.prefs.Notch.Enabled && hasFrom && from.Valid() &&
		!notchReduceMotion() && a.activeCaptureFlightCount() < captureFlightMaxConcurrent &&
		isLineScreenshotItem(*item, a.screenshotsMountID())

	if !canFly {
		a.afterIngest(item, false)
		return
	}

	// 找到截屏所在显示器并先拉下挂线（停留时间 = 飞行 0.65s + 落地预览 2.5s）。
	fromLine := LineRect{X: from.X, Y: from.Y, W: from.W, H: from.H}
	metrics, ok := screenMetricsContainingPoint(fromLine.CenterX(), fromLine.Y+fromLine.H/2)
	if !ok {
		if _, _, _, _, m, qok := queryPointerAndDisplay(); qok {
			metrics = m
		} else {
			metrics = a.fallbackScreenMetrics()
		}
	}

	// 预热缩略图缓存：确保飞行着陆 0.16s 淡入瞬间内存直接命中，零闪烁。
	if a.bitmaps != nil {
		_ = a.bitmaps.getForItem(*item)
	}

	// 预占位标记 flying = true，真实卡片在布局中保留槽位但保持透明度 0 等飞行落地交接。
	if a.lineFlyingUIDs == nil {
		a.lineFlyingUIDs = make(map[string]bool)
	}
	a.lineFlyingUIDs[item.UID] = true
	a.revealClotheslineOnMetrics(metrics, false, captureFlightDuration+linePeekDuration)

	// 刷新一次布局并查出新卡的精确屏幕落位矩形 to 与自然微倾 tilt。
	screenW := a.lineScreenW
	if screenW <= 0 {
		screenW = metrics.VisibleFrame.W
	}
	layout := a.buildLineLayout(screenW)
	var targetPl *TilePlacement
	for i := range layout.Placements {
		if layout.Placements[i].UID == item.UID && !layout.Placements[i].Falling {
			targetPl = &layout.Placements[i]
			break
		}
	}
	if targetPl == nil {
		// 未落入当前可见区（如被清空或超出范围），直接落地不残留隐藏状态。
		a.landFlyingCard(item.UID, time.Now())
		a.notifyVueStateChanged("ingest")
		a.pumpOCR()
		a.pumpThumb()
		a.pumpAISummary()
		a.pumpEmbeddings()
		return
	}

	// 按 Tendedero 标准解码高清飞行图（起飞时与原截屏尺寸接近，避免用小缩略图拉糊）。
	maxDim := max(fromLine.W, fromLine.H)
	maxPx := int(math.Round(float64(maxDim * 2.0))) // 按 2x Retina 估算
	if maxPx < captureFlightMinBitmapPx {
		maxPx = captureFlightMinBitmapPx
	}
	if maxPx > captureFlightMaxBitmapPx {
		maxPx = captureFlightMaxBitmapPx
	}
	srcPath := strings.TrimSpace(item.LocalFilePath)
	if item.Kind != model.AssetKindImage {
		srcPath = strings.TrimSpace(item.ThumbPath)
	}
	bmp := decodeScaledBitmapFile(srcPath, maxPx, captureFlightMaxFileBytes)
	if bmp == nil && a.bitmaps != nil {
		bmp = a.bitmaps.getForItem(*item)
	}
	if bmp == nil {
		a.landFlyingCard(item.UID, time.Now())
		a.notifyVueStateChanged("ingest")
		a.pumpOCR()
		a.pumpThumb()
		a.pumpAISummary()
		a.pumpEmbeddings()
		return
	}

	toRect := LineRect{
		X: a.linePanelOriginX + targetPl.Rect.X,
		Y: a.linePanelOriginY + targetPl.Rect.Y,
		W: targetPl.Rect.W,
		H: targetPl.Rect.H,
	}
	a.launchCaptureFlight(item.UID, bmp, fromLine, toRect, targetPl.TiltDeg, metrics)
	a.invalidateAll()
	a.notifyVueStateChanged("ingest")
	a.pumpOCR()
	a.pumpThumb()
	a.pumpAISummary()
	a.pumpEmbeddings()
}

func (a *AppController) launchCaptureFlight(uid string, bmp *ui.Bitmap, from, to LineRect, tilt float32, metrics ScreenMetrics) {
	a.lineFlight.flights = append(a.lineFlight.flights, &activeCaptureFlight{
		uid:       uid,
		bmp:       bmp,
		from:      from,
		to:        to,
		tilt:      tilt,
		startedAt: time.Now(),
	})
	a.showFlightOverlayWindow(metrics)
}

// startCaptureFall 在全屏透明覆盖窗上播放卡片弃置 520pt 加速下坠（对齐 Tendedero CaptureFlight.fall）。
func (a *AppController) startCaptureFall(pl TilePlacement, item model.AssetItem) {
	metrics := a.lineLastMetrics
	if metrics.Bounds.W <= 0 {
		if _, _, _, _, m, ok := queryPointerAndDisplay(); ok {
			metrics = m
		} else {
			metrics = a.fallbackScreenMetrics()
		}
	}
	var bmp *ui.Bitmap
	if a.bitmaps != nil {
		bmp = a.bitmaps.getForItem(item)
	}
	cardGlobal := LineRect{
		X: a.linePanelOriginX + pl.Rect.X + a.lineScroll.X,
		Y: a.linePanelOriginY + pl.Rect.Y,
		W: pl.Rect.W,
		H: pl.Rect.H,
	}
	a.lineFlight.falls = append(a.lineFlight.falls, &activeCaptureFall{
		uid:       pl.UID,
		bmp:       bmp,
		item:      item,
		cardRect:  cardGlobal,
		tilt:      pl.TiltDeg,
		pinned:    pl.Kind == LineTilePin,
		startedAt: time.Now(),
	})
	a.showFlightOverlayWindow(metrics)
}

func (a *AppController) showFlightOverlayWindow(metrics ScreenMetrics) {
	if !a.appReady {
		return
	}
	a.lineFlight.screenBounds = metrics.Bounds
	if a.lineFlight.win == nil || a.lineFlight.win.IsDestroyed() {
		w := mygo.NewWindow(mygo.WindowOptions{
			Title:         "assetry-capture-flight",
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
			Content:       ui.View(a.renderFlightOverlayView),
		})
		w.SetVisibleOnAllWorkspaces(true)
		w.SetIgnoreMouseEvents(true)
		a.lineFlight.win = w
	}
	bounds := mygo.Rectangle{
		X:      int(math.Round(float64(metrics.Bounds.X))),
		Y:      int(math.Round(float64(metrics.Bounds.Y))),
		Width:  max(1, int(math.Round(float64(metrics.Bounds.W)))),
		Height: max(1, int(math.Round(float64(metrics.Bounds.H)))),
	}
	applyOverlayWindowLevel(a.lineFlight.win, captureFlightWindowLevel, bounds)
	a.lineFlight.win.SetIgnoreMouseEvents(true)
	a.lineFlight.win.ShowInactive()
	orderFrontClothesline(a.lineFlight.win)
	a.lineFlight.win.Invalidate()
}

func (a *AppController) cleanupCaptureFlight() {
	a.lineFlight.flights = nil
	a.lineFlight.falls = nil
	if a.lineFlyingUIDs != nil {
		clear(a.lineFlyingUIDs)
	}
	if a.lineFlight.win != nil && !a.lineFlight.win.IsDestroyed() {
		a.lineFlight.win.Hide()
		a.lineFlight.win.Destroy()
	}
	a.lineFlight.win = nil
}

func (a *AppController) renderFlightOverlayView(c *ui.Context) {
	c.Root().Background(ui.Transparent)
	if len(a.lineFlight.flights) == 0 && len(a.lineFlight.falls) == 0 {
		if a.lineFlight.win != nil && !a.lineFlight.win.IsDestroyed() {
			a.lineFlight.win.Hide()
		}
		return
	}

	dark := systemIsDarkAppearance()
	now := c.Now()
	originX := a.lineFlight.screenBounds.X
	originY := a.lineFlight.screenBounds.Y

	// 1. 渲染截屏飞挂动画（起飞 → 30pt 上拱弧线变形 → 0.16s 交叉淡出落地）。
	keptFlights := a.lineFlight.flights[:0]
	for _, fl := range a.lineFlight.flights {
		frame, done := ComputeCaptureFlightFrame(fl.from, fl.to, fl.tilt, now.Sub(fl.startedAt))
		if done && !fl.landed {
			fl.landed = true
			fl.landedAt = now
			a.landFlyingCard(fl.uid, now)
		}
		fade := float32(1)
		if fl.landed {
			elapsedFade := now.Sub(fl.landedAt)
			if elapsedFade >= captureFlightFadeOutDur {
				continue
			}
			fade = 1 - float32(elapsedFade)/float32(captureFlightFadeOutDur)
		}
		keptFlights = append(keptFlights, fl)

		totalH := LineCardOffsetBelowTop + frame.H
		left := frame.TopX - frame.W/2 - originX
		top := frame.TopY - LineCardOffsetBelowTop - originY

		hanger := ui.Box(c.Key("flight-hanger-"+fl.uid)).Absolute().
			Left(left).Top(top).Size(frame.W, totalH).
			TransformOrigin(0.5, 0).
			Rotate(frame.TiltDeg).
			Opacity(fade)

		hanger.Children(func() {
			// 卡片玻璃外框与阴影容器
			card := ui.Box(c.Key("flight-card-"+fl.uid)).Absolute().
				Left(0).Top(LineCardOffsetBelowTop).Size(frame.W, frame.H).
				Radius(frame.Radius).
				Shadow(0, 5, 10, 0, ui.RGBA(0, 0, 0, 0.24))

			card.Children(func() {
				// 底层磨砂玻璃面（chrome: 0 → 1 平滑浮现）
				if frame.ChromeOpacity > 0.01 {
					ui.Box(c.Key("flight-glass-" + fl.uid)).Fill().
						Radius(frame.Radius).
						Background(cardGlassFill(dark)).
						Opacity(frame.ChromeOpacity)
				}
				// 内图（圆角 0→12pt，内边距 0→4pt）
				innerW := max(float32(1), frame.W-frame.Inset*2)
				innerH := max(float32(1), frame.H-frame.Inset*2)
				inner := ui.Box(c.Key("flight-photo-"+fl.uid)).Absolute().
					Left(frame.Inset).Top(frame.Inset).Size(innerW, innerH).
					Radius(frame.InnerRadius).Clip()
				inner.Children(func() {
					if fl.bmp != nil {
						ui.Image(c, fl.bmp).Size(innerW, innerH).Fit(ui.Cover).Clip()
					}
				})
				// 顶部亮白渐变高光边（chrome: 0 → 1 平滑浮现）
				if frame.ChromeOpacity > 0.01 {
					ui.Box(c.Key("flight-edge-" + fl.uid)).Fill().
						Radius(frame.Radius).
						BorderWidth(1.0).BorderLinearGradient(glassRimGradient(dark)).
						Opacity(frame.ChromeOpacity)
				}
			})

			// 顶部 9×26pt 拉丝铝制衣夹（chrome: 0 → 1 平滑浮现，复用 GPU SDF 精修模型）
			if frame.ChromeOpacity > 0.01 {
				clipWrap := ui.Box(c.Key("flight-clip-wrap-"+fl.uid)).Absolute().
					Left(frame.W/2-LineClipW/2).Top(0).Size(LineClipW, LineClipH).
					Opacity(frame.ChromeOpacity)
				clipWrap.Children(func() {
					renderTendederoClothespin(c, "flight-clip-"+fl.uid, 0, 0, false)
				})
			}
		})
	}
	a.lineFlight.flights = keptFlights

	// 2. 渲染全屏弃置下坠动画（520pt 加速旋转淡出，不受挂线面板 210pt 底沿裁切）。
	keptFalls := a.lineFlight.falls[:0]
	for _, fa := range a.lineFlight.falls {
		dropY, rotDeg, opacity, done := FallMotionParams(fa.tilt, now.Sub(fa.startedAt))
		if done {
			if a.lineGapUIDs != nil {
				delete(a.lineGapUIDs, fa.uid)
			}
			continue
		}
		keptFalls = append(keptFalls, fa)

		totalH := LineCardOffsetBelowTop + fa.cardRect.H
		left := fa.cardRect.X - originX
		top := fa.cardRect.Y - LineCardOffsetBelowTop - originY

		wrap := ui.Box(c.Key("flight-fall-"+fa.uid)).Absolute().
			Left(left).Top(top).Size(fa.cardRect.W, totalH).
			TransformOrigin(0.5, 0).
			Translate(0, dropY).Rotate(rotDeg).Opacity(opacity)

		wrap.Children(func() {
			cardBox := ui.Box(c.Key("flight-fall-card-"+fa.uid)).Absolute().
				Left(0).Top(LineCardOffsetBelowTop).Size(fa.cardRect.W, fa.cardRect.H).
				Radius(LineFrameRadius).
				Background(cardGlassFill(dark)).
				BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).
				Shadow(0, 5, 10, 0, ui.RGBA(0, 0, 0, 0.22))
			cardBox.Children(func() {
				innerR := LineFrameRadius - LineFrameInset
				innerW := max(float32(1), fa.cardRect.W-LineFrameInset*2)
				innerH := max(float32(1), fa.cardRect.H-LineFrameInset*2)
				inner := ui.Box(c.Key("flight-fall-inner-"+fa.uid)).Absolute().
					Left(LineFrameInset).Top(LineFrameInset).Size(innerW, innerH).
					Radius(innerR).Clip()
				inner.Children(func() {
					if fa.bmp != nil {
						ui.Image(c, fa.bmp).Size(innerW, innerH).Fit(ui.Cover).Clip()
					} else {
						renderFallbackFileSheet(c, fa.item, innerW, innerH, dark)
					}
				})
			})
			renderTendederoClothespin(c, "flight-fall-clip-"+fa.uid, fa.cardRect.W/2-LineClipW/2, 0, fa.pinned)
		})
	}
	a.lineFlight.falls = keptFalls

	if len(a.lineFlight.flights) > 0 || len(a.lineFlight.falls) > 0 {
		c.AnimationFrame()
	} else {
		if a.lineFlight.win != nil && !a.lineFlight.win.IsDestroyed() {
			a.lineFlight.win.Hide()
		}
		a.invalidateNotch()
	}
}
