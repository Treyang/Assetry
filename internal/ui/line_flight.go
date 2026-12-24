package appui

import (
	"assetry/internal/core/capture"
	"assetry/internal/core/model"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"math"
	"strings"
	"time"
)

const (
	captureFlightWindowLevel, captureFlightMaxConcurrent, captureFlightMaxBitmapPx, captureFlightMinBitmapPx         = 4, 2, 1500, 400
	captureFlightDuration, captureFlightFadeOutDur                                                                   = 650 * time.Millisecond, 160 * time.Millisecond
	captureFlightArcPt                                                                                       float32 = 30.0
	captureLandNudgeDeg                                                                                      float64 = 2.2
	captureFlightMaxFileBytes                                                                                        = 16 * 1024 * 1024
)

type CaptureFlightFrame struct {
	TopX, TopY, W, H, Radius, Inset, InnerRadius, TiltDeg, ChromeOpacity float32
	Progress                                                             float64
}
type activeCaptureFlight struct {
	uid                 string
	bmp                 *ui.Bitmap
	from, to            LineRect
	tilt                float32
	startedAt, landedAt time.Time
	landed              bool
}
type activeCaptureFall struct {
	uid       string
	bmp       *ui.Bitmap
	item      model.AssetItem
	cardRect  LineRect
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

func FlightEaseInOutCubic(raw float64) float64 {
	raw = clampOrd(raw, 0, 1)
	if raw < 0.5 {
		return 4 * raw * raw * raw
	}
	t := -2*raw + 2
	return 1 - (t*t*t)/2
}
func FlightSmoothStep(x, a, b float64) float64 {
	if b <= a {
		return pick(x >= b, 1.0, 0.0)
	}
	t := clampOrd((x-a)/(b-a), 0, 1)
	return t * t * (3 - 2*t)
}
func ComputeCaptureFlightFrame(from, to LineRect, baseTilt float32, elapsed time.Duration) (CaptureFlightFrame, bool) {
	raw := max(0.0, float64(elapsed)/float64(captureFlightDuration))
	done := raw >= 1
	k := FlightEaseInOutCubic(min(1.0, raw))
	kf := float32(k)
	lerp := func(a, b float32) float32 { return a + (b-a)*kf }
	radius, inset := lerp(0, LineFrameRadius), LineFrameInset*kf
	return CaptureFlightFrame{TopX: lerp(from.CenterX(), to.CenterX()), TopY: lerp(from.Y, to.Y) - float32(math.Sin(math.Pi*k))*captureFlightArcPt, W: lerp(from.W, to.W), H: lerp(from.H, to.H), Radius: radius, Inset: inset, InnerRadius: max(float32(0), radius-inset), TiltDeg: baseTilt * kf, ChromeOpacity: float32(FlightSmoothStep(k, 0.35, 1.0)), Progress: k}, done
}
func (a *AppController) activeCaptureFlightCount() (n int) {
	for _, f := range a.lineFlight.flights {
		when(!f.landed, func() { n++ })
	}
	return n
}
func (a *AppController) isLineCardFlying(uid string) bool { return uid != "" && a.lineFlyingUIDs[uid] }
func (a *AppController) landFlyingCard(uid string, now time.Time) {
	if uid == "" {
		return
	}
	delete(a.lineFlyingUIDs, uid)
	a.ensureLineAnimMaps()
	when(a.lineLandedAt == nil, func() { a.lineLandedAt = make(map[string]time.Time) })
	a.lineLandedAt[uid] = now
	key := "flow:" + uid
	a.lineCardMotion[key] = &lineCardAnim{firstSeenAt: now.Add(-10 * time.Second)}
	when(!notchReduceMotion(), func() { a.nudgeLineCard(key, captureLandNudgeDeg, now) })
	a.invalidateNotch()
}
func (a *AppController) afterScreenshotIngest(item *model.AssetItem, from capture.CaptureRect, hasFrom bool) {
	if item == nil {
		return
	}
	a.view.SelectedItemID = item.ID
	if !(a.appReady && a.prefs.Notch.Enabled && hasFrom && from.Valid() && !notchReduceMotion() && a.activeCaptureFlightCount() < captureFlightMaxConcurrent && isLineScreenshotItem(*item, a.screenshotsMountID())) {
		a.afterIngest(item, false)
		return
	}
	fromLine := LineRect{from.X, from.Y, from.W, from.H}
	metrics, ok := screenMetricsContainingPoint(fromLine.CenterX(), fromLine.Y+fromLine.H/2)
	when(!ok, func() { metrics = a.currentScreenMetrics() })
	when(a.bitmaps != nil, func() { _ = a.bitmaps.getForItem(*item) })
	when(a.lineFlyingUIDs == nil, func() { a.lineFlyingUIDs = make(map[string]bool) })
	a.lineFlyingUIDs[item.UID] = true
	a.revealClotheslineOnMetrics(metrics, false, captureFlightDuration+linePeekDuration)
	layout := a.buildLineLayout(posOr(a.lineScreenW, metrics.VisibleFrame.W))
	var targetPl *TilePlacement
	for i := range layout.Placements {
		if layout.Placements[i].UID == item.UID && !layout.Placements[i].Falling {
			targetPl = &layout.Placements[i]
			break
		}
	}
	finishQueues := func() {
		a.notifyVueStateChanged("ingest")
		a.pumpOCR()
		a.pumpThumb()
		a.pumpAISummary()
		a.pumpEmbeddings()
	}
	if targetPl == nil {
		a.landFlyingCard(item.UID, time.Now())
		finishQueues()
		return
	}
	maxPx := clampOrd(int(math.Round(float64(max(fromLine.W, fromLine.H)*2.0))), captureFlightMinBitmapPx, captureFlightMaxBitmapPx)
	srcPath := strings.TrimSpace(pick(item.Kind == model.AssetKindImage, item.LocalFilePath, item.ThumbPath))
	bmp := decodeScaledBitmapFile(srcPath, maxPx, captureFlightMaxFileBytes)
	when(bmp == nil && a.bitmaps != nil, func() { bmp = a.bitmaps.getForItem(*item) })
	if bmp == nil {
		a.landFlyingCard(item.UID, time.Now())
		finishQueues()
		return
	}
	toRect := LineRect{a.linePanelOriginX + targetPl.Rect.X, a.linePanelOriginY + targetPl.Rect.Y, targetPl.Rect.W, targetPl.Rect.H}
	a.lineFlight.flights = append(a.lineFlight.flights, &activeCaptureFlight{uid: item.UID, bmp: bmp, from: fromLine, to: toRect, tilt: targetPl.TiltDeg, startedAt: time.Now()})
	a.showFlightOverlayWindow(metrics)
	a.invalidateAll()
	finishQueues()
}
func (a *AppController) startCaptureFall(pl TilePlacement, item model.AssetItem) {
	var bmp *ui.Bitmap
	when(a.bitmaps != nil, func() { bmp = a.bitmaps.getForItem(item) })
	cardGlobal := LineRect{a.linePanelOriginX + pl.Rect.X + a.lineScroll.X, a.linePanelOriginY + pl.Rect.Y, pl.Rect.W, pl.Rect.H}
	a.lineFlight.falls = append(a.lineFlight.falls, &activeCaptureFall{pl.UID, bmp, item, cardGlobal, pl.TiltDeg, pl.Kind == LineTilePin, time.Now()})
	a.showFlightOverlayWindow(a.currentScreenMetrics())
}
func (a *AppController) showFlightOverlayWindow(metrics ScreenMetrics) {
	if !a.appReady {
		return
	}
	a.lineFlight.screenBounds = metrics.Bounds
	if !winAlive(a.lineFlight.win) {
		a.lineFlight.win = newOverlayWindow("assetry-capture-flight", metrics.Bounds, a.renderFlightOverlayView)
		a.lineFlight.win.SetIgnoreMouseEvents(true)
	}
	applyOverlayWindowLevel(a.lineFlight.win, captureFlightWindowLevel, rectFromLine(metrics.Bounds))
	a.lineFlight.win.SetIgnoreMouseEvents(true)
	a.lineFlight.win.ShowInactive()
	orderFrontClothesline(a.lineFlight.win)
	a.lineFlight.win.Invalidate()
}
func (a *AppController) cleanupCaptureFlight() {
	a.lineFlight.flights, a.lineFlight.falls = nil, nil
	clear(a.lineFlyingUIDs)
	when(winAlive(a.lineFlight.win), func() { a.lineFlight.win.Hide(); a.lineFlight.win.Destroy() })
	a.lineFlight.win = nil
}
func (a *AppController) renderFlightOverlayView(c *ui.Context) {
	c.Root().Background(ui.Transparent)
	if len(a.lineFlight.flights) == 0 && len(a.lineFlight.falls) == 0 {
		when(winAlive(a.lineFlight.win), func() { a.lineFlight.win.Hide() })
		return
	}
	dark, now, ox, oy := systemIsDarkAppearance(), c.Now(), a.lineFlight.screenBounds.X, a.lineFlight.screenBounds.Y
	keptFlights := a.lineFlight.flights[:0]
	for _, fl := range a.lineFlight.flights {
		frame, done := ComputeCaptureFlightFrame(fl.from, fl.to, fl.tilt, now.Sub(fl.startedAt))
		when(done && !fl.landed, func() { fl.landed, fl.landedAt = true, now; a.landFlyingCard(fl.uid, now) })
		fade := float32(1)
		if fl.landed {
			el := now.Sub(fl.landedAt)
			if el >= captureFlightFadeOutDur {
				continue
			}
			fade = 1 - float32(el)/float32(captureFlightFadeOutDur)
		}
		keptFlights = append(keptFlights, fl)
		ui.Box(c.Key("flight-hanger-"+fl.uid)).Absolute().Left(frame.TopX-frame.W/2-ox).Top(frame.TopY-LineCardOffsetBelowTop-oy).Size(frame.W, LineCardOffsetBelowTop+frame.H).TransformOrigin(0.5, 0).Rotate(frame.TiltDeg).Opacity(fade).Children(func() {
			ui.Box(c.Key("flight-card-"+fl.uid)).Absolute().Left(0).Top(LineCardOffsetBelowTop).Size(frame.W, frame.H).Radius(frame.Radius).Shadow(0, 5, 10, 0, ui.RGBA(0, 0, 0, 0.24)).Children(func() {
				when(frame.ChromeOpacity > 0.01, func() {
					ui.Box(c.Key("flight-glass-" + fl.uid)).Fill().Radius(frame.Radius).Background(cardGlassFill(dark)).Opacity(frame.ChromeOpacity)
				})
				iw, ih := max(float32(1), frame.W-frame.Inset*2), max(float32(1), frame.H-frame.Inset*2)
				ui.Box(c.Key("flight-photo-"+fl.uid)).Absolute().Left(frame.Inset).Top(frame.Inset).Size(iw, ih).Radius(frame.InnerRadius).Clip().Children(func() {
					when(fl.bmp != nil, func() { ui.Image(c, fl.bmp).Size(iw, ih).Fit(ui.Cover).Clip() })
				})
				when(frame.ChromeOpacity > 0.01, func() {
					ui.Box(c.Key("flight-edge-" + fl.uid)).Fill().Radius(frame.Radius).BorderWidth(1.0).BorderLinearGradient(glassRimGradient(dark)).Opacity(frame.ChromeOpacity)
				})
			})
			when(frame.ChromeOpacity > 0.01, func() {
				ui.Box(c.Key("flight-clip-wrap-"+fl.uid)).Absolute().Left(frame.W/2-LineClipW/2).Top(0).Size(LineClipW, LineClipH).Opacity(frame.ChromeOpacity).Children(func() { renderTendederoClothespin(c, "flight-clip-"+fl.uid, 0, 0, false) })
			})
		})
	}
	a.lineFlight.flights = keptFlights
	keptFalls := a.lineFlight.falls[:0]
	fallClosed := false
	for _, fa := range a.lineFlight.falls {
		dropY, rotDeg, opacity, done := FallMotionParams(fa.tilt, now.Sub(fa.startedAt))
		if done {
			delete(a.lineGapUIDs, fa.uid)
			fallClosed = true
			continue
		}
		keptFalls = append(keptFalls, fa)
		ui.Box(c.Key("flight-fall-"+fa.uid)).Absolute().Left(fa.cardRect.X-ox).Top(fa.cardRect.Y-LineCardOffsetBelowTop-oy).Size(fa.cardRect.W, LineCardOffsetBelowTop+fa.cardRect.H).TransformOrigin(0.5, 0).Translate(0, dropY).Rotate(rotDeg).Opacity(opacity).Children(func() {
			ui.Box(c.Key("flight-fall-card-"+fa.uid)).Absolute().Left(0).Top(LineCardOffsetBelowTop).Size(fa.cardRect.W, fa.cardRect.H).Radius(LineFrameRadius).Background(cardGlassFill(dark)).BorderWidth(0.75).BorderLinearGradient(glassRimGradient(dark)).Shadow(0, 5, 10, 0, ui.RGBA(0, 0, 0, 0.22)).Children(func() {
				iw, ih := max(float32(1), fa.cardRect.W-LineFrameInset*2), max(float32(1), fa.cardRect.H-LineFrameInset*2)
				ui.Box(c.Key("flight-fall-inner-"+fa.uid)).Absolute().Left(LineFrameInset).Top(LineFrameInset).Size(iw, ih).Radius(LineFrameRadius - LineFrameInset).Clip().Children(func() {
					if fa.bmp != nil {
						ui.Image(c, fa.bmp).Size(iw, ih).Fit(ui.Cover).Clip()
					} else {
						renderFallbackFileSheet(c, fa.item, iw, ih, dark)
					}
				})
			})
			renderTendederoClothespin(c, "flight-fall-clip-"+fa.uid, fa.cardRect.W/2-LineClipW/2, 0, fa.pinned)
		})
	}
	a.lineFlight.falls = keptFalls
	when(fallClosed, a.invalidateNotch)
	if len(a.lineFlight.flights) > 0 || len(a.lineFlight.falls) > 0 {
		c.AnimationFrame()
	} else {
		when(winAlive(a.lineFlight.win), func() { a.lineFlight.win.Hide() })
		a.invalidateNotch()
	}
}
