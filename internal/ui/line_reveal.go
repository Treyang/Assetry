package appui

import (
	"math"
	"time"
)

const (
	lineRevealStillnessPt, lineHitExpandPt, lineFallDistancePt               float32 = 6.0, 4.0, 520.0
	lineRetractDelay, linePeekDuration, lineCopiedFlashDur, lineFallDuration         = 500 * time.Millisecond, 2500 * time.Millisecond, 1200 * time.Millisecond, 550 * time.Millisecond
	lineArriveSwingDeg, lineArriveStiffness, lineArriveDamping               float64 = 16.0, 46.0, 2.6
	lineNudgeRampSec, lineNudgeStiffness, lineNudgeDamping                   float64 = 0.30, 38.0, 2.4
)

type ScreenMetrics struct {
	Bounds, VisibleFrame, MenuBar LineRect
	Notch                         *LineRect
}
type RevealTickInput struct {
	Now                                                                                                                           time.Time
	MouseX, MouseY                                                                                                                float32
	Buttons                                                                                                                       uint64
	DragPasteboardCount                                                                                                           int64
	Metrics                                                                                                                       ScreenMetrics
	PanelRect                                                                                                                     LineRect
	HitRects                                                                                                                      []LineRect
	HoverDelay                                                                                                                    time.Duration
	HoverExpandEnabled, HasVisibleContent, BlockedBySystem, BusyExternal, CurrentlyRevealed, CurrentlyDropTarget, LineDraggingOut bool
}
type RevealTickAction struct {
	Reveal, Retract, EnterDrop, LeaveDrop, CloseGaps, IgnoreMouse, PointerInside bool
}
type LineRevealMachine struct {
	Pinned, OpenedOnPurpose, MenuBarSuppressed, DragActive bool
	PeekUntil, HotZoneSince, AwaySince                     time.Time
	HotZoneAnchorX, HotZoneAnchorY                         float32
	LastButtons                                            uint64
	DragBaseCount                                          int64
}

func MenuBarRevealRects(menuBar LineRect, notch *LineRect, leaveOutNotch bool) []LineRect {
	if menuBar.W <= 0 || menuBar.H <= 0 {
		return nil
	}
	w := menuBar.W / 3.0
	mid := LineRect{menuBar.X + (menuBar.W-w)/2.0, menuBar.Y, w, menuBar.H}
	if !leaveOutNotch || notch == nil || notch.W <= 0 || notch.Right() <= mid.X || notch.X >= mid.Right() {
		return []LineRect{mid}
	}
	var out []LineRect
	when(notch.X > mid.X, func() { out = append(out, LineRect{mid.X, mid.Y, notch.X - mid.X, mid.H}) })
	when(notch.Right() < mid.Right(), func() { out = append(out, LineRect{notch.Right(), mid.Y, mid.Right() - notch.Right(), mid.H}) })
	return out
}

func ShouldIgnoreMouseEvents(localX, localY float32, hitRects []LineRect, dragging bool) bool {
	if dragging {
		return false
	}
	for _, r := range hitRects {
		if r.Expand(lineHitExpandPt).Contains(localX, localY) {
			return false
		}
	}
	return true
}

func DampedPendulumAngle(initialDeg, stiffness, damping, elapsedSec float64) (float64, bool) {
	if elapsedSec < 0 || math.Abs(initialDeg) < 0.01 || stiffness <= 0 {
		return 0, false
	}
	if elapsedSec == 0 {
		return initialDeg, true
	}
	w0 := math.Sqrt(stiffness)
	zeta := damping / (2 * w0)
	if zeta >= 1 {
		v := initialDeg * math.Exp(-w0*elapsedSec) * (1 + w0*elapsedSec)
		return v, math.Abs(v) > 0.04
	}
	wd, decay := w0*math.Sqrt(1-zeta*zeta), math.Exp(-zeta*w0*elapsedSec)
	if decay*math.Abs(initialDeg) < 0.04 {
		return 0, false
	}
	return initialDeg * decay * (math.Cos(wd*elapsedSec) + (zeta/math.Sqrt(1-zeta*zeta))*math.Sin(wd*elapsedSec)), true
}

func NudgeSwingAngle(peakDeg, elapsedSec float64) (float64, bool) {
	if elapsedSec < 0 || math.Abs(peakDeg) < 0.01 {
		return 0, false
	}
	if elapsedSec < lineNudgeRampSec {
		t := elapsedSec / lineNudgeRampSec
		return peakDeg * (1 - (1-t)*(1-t)), true
	}
	return DampedPendulumAngle(peakDeg, lineNudgeStiffness, lineNudgeDamping, elapsedSec-lineNudgeRampSec)
}

func FallMotionParams(baseTilt float32, elapsed time.Duration) (float32, float32, float32, bool) {
	if elapsed <= 0 {
		return 0, baseTilt, 1, false
	}
	if raw := float64(elapsed) / float64(lineFallDuration); raw >= 1 {
		return lineFallDistancePt, baseTilt + (baseTilt*7 + 20), 0, true
	} else {
		e := float32(raw * raw * raw)
		return lineFallDistancePt * e, baseTilt + (baseTilt*7+20)*e, 1 - e, false
	}
}

func (m *LineRevealMachine) MarkPeek(now time.Time, d time.Duration) {
	if until := now.Add(posOr(d, linePeekDuration)); until.After(m.PeekUntil) {
		m.PeekUntil = until
	}
	m.AwaySince = time.Time{}
}
func (m *LineRevealMachine) MarkOpenedOnPurpose() {
	m.Pinned, m.OpenedOnPurpose, m.AwaySince = true, true, time.Time{}
}
func (m *LineRevealMachine) ResetRetracted() {
	m.Pinned, m.OpenedOnPurpose, m.PeekUntil, m.AwaySince, m.HotZoneSince = false, false, time.Time{}, time.Time{}, time.Time{}
}

func (m *LineRevealMachine) Tick(in RevealTickInput) (act RevealTickAction) {
	leftDown, rightDown := in.Buttons&1 != 0, in.Buttons&2 != 0
	wasLeft, wasRight := m.LastButtons&1 != 0, m.LastButtons&2 != 0
	justClicked := (leftDown && !wasLeft) || (rightDown && !wasRight)
	if !wasLeft && leftDown {
		m.DragBaseCount, m.DragActive = in.DragPasteboardCount, false
	} else if leftDown && in.DragPasteboardCount != m.DragBaseCount {
		m.DragActive = true
	} else if !leftDown {
		m.DragActive = false
	}
	m.LastButtons = in.Buttons

	inMenuBar := in.Metrics.MenuBar.Contains(in.MouseX, in.MouseY)
	when(!inMenuBar, func() { m.MenuBarSuppressed = false })
	if justClicked && inMenuBar {
		m.MenuBarSuppressed, m.HotZoneSince = true, time.Time{}
		if in.CurrentlyRevealed || in.CurrentlyDropTarget {
			m.ResetRetracted()
			return RevealTickAction{Retract: true, IgnoreMouse: true}
		}
	}

	topDropBand := LineRect{in.Metrics.Bounds.X, in.Metrics.Bounds.Y, in.Metrics.Bounds.W, max(float32(44), in.Metrics.MenuBar.H+16)}
	if !in.LineDraggingOut && !in.BusyExternal && m.DragActive && topDropBand.Contains(in.MouseX, in.MouseY) && !in.BlockedBySystem {
		return RevealTickAction{EnterDrop: !in.CurrentlyDropTarget}
	}
	when(in.CurrentlyDropTarget && !leftDown, func() { act.LeaveDrop = true })

	if !in.CurrentlyRevealed {
		act.IgnoreMouse, act.CloseGaps = true, true
		if !in.HoverExpandEnabled || !in.HasVisibleContent || m.MenuBarSuppressed || in.BlockedBySystem {
			m.HotZoneSince = time.Time{}
			return act
		}
		inReveal := false
		for _, r := range MenuBarRevealRects(in.Metrics.MenuBar, in.Metrics.Notch, true) {
			if r.Contains(in.MouseX, in.MouseY) {
				inReveal = true
				break
			}
		}
		if !inReveal {
			m.HotZoneSince = time.Time{}
			return act
		}
		when(!m.HotZoneSince.IsZero() && float32(math.Hypot(float64(in.MouseX-m.HotZoneAnchorX), float64(in.MouseY-m.HotZoneAnchorY))) > lineRevealStillnessPt, func() { m.HotZoneSince = time.Time{} })
		when(m.HotZoneSince.IsZero(), func() { m.HotZoneSince, m.HotZoneAnchorX, m.HotZoneAnchorY = in.Now, in.MouseX, in.MouseY })
		when(in.Now.Sub(m.HotZoneSince) >= max(time.Duration(0), in.HoverDelay), func() { m.HotZoneSince, m.AwaySince, act.Reveal = time.Time{}, time.Time{}, true })
		return act
	}

	if in.BlockedBySystem && !m.OpenedOnPurpose {
		m.ResetRetracted()
		return RevealTickAction{Retract: true, IgnoreMouse: true}
	}
	act.IgnoreMouse = in.LineDraggingOut || ShouldIgnoreMouseEvents(in.MouseX-in.PanelRect.X, in.MouseY-in.PanelRect.Y, in.HitRects, m.DragActive || in.CurrentlyDropTarget)
	zone := LineRect{in.PanelRect.X, in.Metrics.Bounds.Y, in.PanelRect.W, max(0, in.PanelRect.Bottom()-in.Metrics.Bounds.Y)}
	inside := zone.Contains(in.MouseX, in.MouseY)
	act.PointerInside = inside
	when(inside && m.Pinned, func() { m.Pinned = false })
	when(!inside, func() { act.CloseGaps = true })
	if inside || m.Pinned || in.BusyExternal || in.CurrentlyDropTarget || in.Now.Before(m.PeekUntil) {
		m.AwaySince = time.Time{}
		return act
	}
	if m.AwaySince.IsZero() {
		m.AwaySince = in.Now
		return act
	}
	when(in.Now.Sub(m.AwaySince) >= lineRetractDelay, func() { m.ResetRetracted(); act.Retract, act.IgnoreMouse = true, true })
	return act
}
