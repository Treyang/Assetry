package appui

import (
	"math"
	"time"
)

// Tendedero 形态挂线呼出、自动收起、鼠标穿透与物理摆动纯逻辑引擎（024 重做）。
// 零 OS 调用与 IO，100% 可由无头单元测试精确断言。

const (
	// 对齐 Tendedero RevealArea & AppDelegate 交互参数。
	lineRevealStillnessPt float32 = 6.0                     // 指针静止容差 6pt（划过菜单栏不误触发）
	lineRetractDelay              = 500 * time.Millisecond  // 指针离开挂线带 0.5s 后自动收起
	linePeekDuration              = 2500 * time.Millisecond // 新截图/新素材入库预览 2.5s
	lineHitExpandPt       float32 = 4.0                     // 卡片点击穿透外扩容差 4pt
	lineCopiedFlashDur            = 1200 * time.Millisecond // 「✓ 已复制」胶囊展示 1.2s
	lineFallDuration              = 550 * time.Millisecond  // 卡片弃置坠落 0.55s easeIn
	lineFallDistancePt    float32 = 520.0                   // 下坠总距离 520pt

	// Tendedero 物理阻尼钟摆参数（PeggedView.swift）：
	// 到达下落：interpolatingSpring(stiffness: 46, damping: 2.6) from 16°
	// 微风/复制轻晃：nudge -> 0.3s easeOut 至峰角，再 interpolatingSpring(stiffness: 38, damping: 2.4) 归零
	lineArriveSwingDeg  float64 = 16.0
	lineArriveStiffness float64 = 46.0
	lineArriveDamping   float64 = 2.6
	lineNudgeRampSec    float64 = 0.30
	lineNudgeStiffness  float64 = 38.0
	lineNudgeDamping    float64 = 2.4
)

// ScreenMetrics 当前指针所在屏幕的顶左坐标系几何信息（单位 DIP/pt）。
type ScreenMetrics struct {
	Bounds       LineRect  // 整块显示器区域
	VisibleFrame LineRect  // 去除菜单栏与 Dock 后的可见区
	MenuBar      LineRect  // 顶部系统菜单栏带
	Notch        *LineRect // 物理刘海相机区域（无刘海屏为 nil）
}

// MenuBarRevealRects 返回菜单栏中段 1/3 的悬停触发区，自动扣除物理刘海（对齐 Tendedero RevealArea.middle）。
func MenuBarRevealRects(menuBar LineRect, notch *LineRect, leaveOutNotch bool) []LineRect {
	if menuBar.W <= 0 || menuBar.H <= 0 {
		return nil
	}
	w := menuBar.W / 3.0
	mid := LineRect{X: menuBar.X + (menuBar.W-w)/2.0, Y: menuBar.Y, W: w, H: menuBar.H}
	if !leaveOutNotch || notch == nil || notch.W <= 0 {
		return []LineRect{mid}
	}
	return cutNotchFromRect(mid, *notch)
}

func cutNotchFromRect(r, notch LineRect) []LineRect {
	if notch.Right() <= r.X || notch.X >= r.Right() {
		return []LineRect{r}
	}
	var out []LineRect
	if notch.X > r.X {
		out = append(out, LineRect{X: r.X, Y: r.Y, W: notch.X - r.X, H: r.H})
	}
	if notch.Right() < r.Right() {
		out = append(out, LineRect{X: notch.Right(), Y: r.Y, W: r.Right() - notch.Right(), H: r.H})
	}
	return out
}

// ShouldIgnoreMouseEvents 判断当前鼠标（面板局部坐标）是否应穿透挂线窗口（对齐 Tendedero updateMousePassThrough）。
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

// DampedPendulumAngle 计算 Tendedero 物理阻尼钟摆在经过 elapsedSec 后的倾角（度）及是否仍在摆动。
// 精确解析解：θ(t) = A * e^(-ζ ω₀ t) * (cos(ω_d t) + (ζ / sqrt(1-ζ²)) * sin(ω_d t))（初始速度 0）。
func DampedPendulumAngle(initialDeg, stiffness, damping, elapsedSec float64) (angle float64, active bool) {
	if elapsedSec < 0 || math.Abs(initialDeg) < 0.01 {
		return 0, false
	}
	if elapsedSec == 0 {
		return initialDeg, true
	}
	if stiffness <= 0 {
		return 0, false
	}
	w0 := math.Sqrt(stiffness)
	zeta := damping / (2 * w0)
	if zeta >= 1 {
		// 临界/过阻尼退化
		v := initialDeg * math.Exp(-w0*elapsedSec) * (1 + w0*elapsedSec)
		return v, math.Abs(v) > 0.04
	}
	wd := w0 * math.Sqrt(1-zeta*zeta)
	decay := math.Exp(-zeta * w0 * elapsedSec)
	if decay*math.Abs(initialDeg) < 0.04 {
		return 0, false
	}
	theta := initialDeg * decay * (math.Cos(wd*elapsedSec) + (zeta/math.Sqrt(1-zeta*zeta))*math.Sin(wd*elapsedSec))
	return theta, true
}

// NudgeSwingAngle 计算 Tendedero nudge(_ degrees:) 曲线：先 0.3s easeOut 摆至 peakDeg，再阻尼回摆归零。
func NudgeSwingAngle(peakDeg, elapsedSec float64) (angle float64, active bool) {
	if elapsedSec < 0 || math.Abs(peakDeg) < 0.01 {
		return 0, false
	}
	if elapsedSec < lineNudgeRampSec {
		t := elapsedSec / lineNudgeRampSec
		ease := 1 - (1-t)*(1-t) // easeOut quad
		return peakDeg * ease, true
	}
	return DampedPendulumAngle(peakDeg, lineNudgeStiffness, lineNudgeDamping, elapsedSec-lineNudgeRampSec)
}

// FallMotionParams 计算卡片弃置下坠动画（0.55s easeIn 立方加速，对齐 Tendedero CaptureFlight.updateFall）。
func FallMotionParams(baseTilt float32, elapsed time.Duration) (dropY, rotDeg, opacity float32, done bool) {
	if elapsed <= 0 {
		return 0, baseTilt, 1, false
	}
	raw := float64(elapsed) / float64(lineFallDuration)
	if raw >= 1 {
		return lineFallDistancePt, baseTilt + (baseTilt*7 + 20), 0, true
	}
	e := float32(raw * raw * raw)
	return lineFallDistancePt * e, baseTilt + (baseTilt*7+20)*e, 1 - e, false
}

// RevealTickInput 为 30Hz 挂线显隐状态机的单帧输入快照。
type RevealTickInput struct {
	Now                 time.Time
	MouseX, MouseY      float32
	Buttons             uint64 // 位 0=左键按下，位 1=右键按下
	DragPasteboardCount int64  // NSPasteboard(drag).changeCount（用于区分真实文件拖放 vs 普通窗口拖动）
	Metrics             ScreenMetrics
	PanelRect           LineRect
	HitRects            []LineRect // 面板局部坐标的可交互热区
	HoverExpandEnabled  bool
	HoverDelay          time.Duration
	HasVisibleContent   bool // 有素材或启用了居中入口
	BlockedBySystem     bool // 全屏空间或 Mission Control
	BusyExternal        bool // 迷你浮窗打开 / 整理编辑态 / 正在拖出 / 右键菜单开启
	CurrentlyRevealed   bool
	CurrentlyDropTarget bool
	LineDraggingOut     bool // 正从挂线向外拖出截图：禁止自吞变 DropTarget 且让挂线穿透鼠标以落入下方目标窗口
}

// RevealTickAction 状态机输出给控制器的动作指令。
type RevealTickAction struct {
	Reveal        bool
	Retract       bool
	EnterDrop     bool
	LeaveDrop     bool
	CloseGaps     bool
	IgnoreMouse   bool
	PointerInside bool
}

// LineRevealMachine 纯状态机：管理悬停停留、点击菜单栏抑制、离开延迟收起、拖入顶边唤醒与点击穿透。
type LineRevealMachine struct {
	Pinned            bool
	OpenedOnPurpose   bool
	PeekUntil         time.Time
	MenuBarSuppressed bool
	HotZoneSince      time.Time
	HotZoneAnchorX    float32
	HotZoneAnchorY    float32
	AwaySince         time.Time
	LastButtons       uint64
	DragBaseCount     int64
	DragActive        bool
}

// MarkPeek 标记新截图/新素材入库的短暂预览（默认 2.5s）。
func (m *LineRevealMachine) MarkPeek(now time.Time, d time.Duration) {
	if d <= 0 {
		d = linePeekDuration
	}
	if until := now.Add(d); until.After(m.PeekUntil) {
		m.PeekUntil = until
	}
	m.AwaySince = time.Time{}
}

// MarkOpenedOnPurpose 快捷键或菜单栏图标主动打开：钉住直至指针进出或再次关闭。
func (m *LineRevealMachine) MarkOpenedOnPurpose() {
	m.Pinned = true
	m.OpenedOnPurpose = true
	m.AwaySince = time.Time{}
}

// ResetRetracted 挂线收起后清空临时锁态。
func (m *LineRevealMachine) ResetRetracted() {
	m.Pinned = false
	m.OpenedOnPurpose = false
	m.PeekUntil = time.Time{}
	m.AwaySince = time.Time{}
	m.HotZoneSince = time.Time{}
}

// Tick 单帧推进状态机。
func (m *LineRevealMachine) Tick(in RevealTickInput) RevealTickAction {
	var act RevealTickAction
	leftDown := in.Buttons&1 != 0
	rightDown := in.Buttons&2 != 0
	wasLeftDown := m.LastButtons&1 != 0
	wasRightDown := m.LastButtons&2 != 0
	justClicked := (leftDown && !wasLeftDown) || (rightDown && !wasRightDown)

	// 检测真实系统拖放：左键按下期间 NSDragPboard.changeCount 变化即视为正在拖动文件/文本/图片。
	if !wasLeftDown && leftDown {
		m.DragBaseCount = in.DragPasteboardCount
		m.DragActive = false
	} else if leftDown && in.DragPasteboardCount != m.DragBaseCount {
		m.DragActive = true
	} else if !leftDown {
		m.DragActive = false
	}
	m.LastButtons = in.Buttons

	inMenuBar := in.Metrics.MenuBar.Contains(in.MouseX, in.MouseY)
	if !inMenuBar {
		m.MenuBarSuppressed = false
	}
	// 在菜单栏按下鼠标：立刻收起并抑制直到离开菜单栏（对齐 Tendedero watchMenuBarClicks）。
	if justClicked && inMenuBar {
		m.MenuBarSuppressed = true
		m.HotZoneSince = time.Time{}
		if in.CurrentlyRevealed || in.CurrentlyDropTarget {
			m.ResetRetracted()
			act.Retract = true
			act.IgnoreMouse = true
			return act
		}
	}

	// 拖着文件/内容靠近顶部菜单栏带：立刻拉起轻量磨砂玻璃接收浮条（自身向外拖出时严禁自吞）。
	topDropBand := LineRect{
		X: in.Metrics.Bounds.X, Y: in.Metrics.Bounds.Y,
		W: in.Metrics.Bounds.W, H: max(float32(44), in.Metrics.MenuBar.H+16),
	}
	if !in.LineDraggingOut && !in.BusyExternal && m.DragActive && topDropBand.Contains(in.MouseX, in.MouseY) && !in.BlockedBySystem {
		if !in.CurrentlyDropTarget {
			act.EnterDrop = true
		}
		act.IgnoreMouse = false
		return act
	}
	if in.CurrentlyDropTarget && !leftDown {
		act.LeaveDrop = true
	}

	if !in.CurrentlyRevealed {
		act.IgnoreMouse = true
		act.CloseGaps = true
		if !in.HoverExpandEnabled || !in.HasVisibleContent || m.MenuBarSuppressed || in.BlockedBySystem {
			m.HotZoneSince = time.Time{}
			return act
		}
		rects := MenuBarRevealRects(in.Metrics.MenuBar, in.Metrics.Notch, true)
		inReveal := false
		for _, r := range rects {
			if r.Contains(in.MouseX, in.MouseY) {
				inReveal = true
				break
			}
		}
		if !inReveal {
			m.HotZoneSince = time.Time{}
			return act
		}
		if !m.HotZoneSince.IsZero() {
			dx := in.MouseX - m.HotZoneAnchorX
			dy := in.MouseY - m.HotZoneAnchorY
			if float32(math.Hypot(float64(dx), float64(dy))) > lineRevealStillnessPt {
				m.HotZoneSince = time.Time{}
			}
		}
		if m.HotZoneSince.IsZero() {
			m.HotZoneSince = in.Now
			m.HotZoneAnchorX = in.MouseX
			m.HotZoneAnchorY = in.MouseY
		}
		delay := max(time.Duration(0), in.HoverDelay)
		if in.Now.Sub(m.HotZoneSince) >= delay {
			m.HotZoneSince = time.Time{}
			m.AwaySince = time.Time{}
			act.Reveal = true
		}
		return act
	}

	// 已展开态：全屏/Mission Control 避让（主动打开除外）。
	if in.BlockedBySystem && !m.OpenedOnPurpose {
		m.ResetRetracted()
		act.Retract = true
		act.IgnoreMouse = true
		return act
	}

	// 计算点击穿透（面板局部坐标）：自身向外拖出时完全穿透，保证目标输入窗口即便在挂线正下方也能接收拖放。
	localX := in.MouseX - in.PanelRect.X
	localY := in.MouseY - in.PanelRect.Y
	if in.LineDraggingOut {
		act.IgnoreMouse = true
	} else {
		act.IgnoreMouse = ShouldIgnoreMouseEvents(localX, localY, in.HitRects, m.DragActive || in.CurrentlyDropTarget)
	}

	// 挂线保活区：从面板底沿向上直到屏幕最顶边（含菜单栏），向上滑不会误收起。
	zoneTop := in.Metrics.Bounds.Y
	zoneBottom := in.PanelRect.Bottom()
	zone := LineRect{X: in.PanelRect.X, Y: zoneTop, W: in.PanelRect.W, H: max(0, zoneBottom-zoneTop)}
	inside := zone.Contains(in.MouseX, in.MouseY)
	act.PointerInside = inside

	if inside && m.Pinned {
		// 对齐 Tendedero：主动打开的挂线，一旦指针访问过它，离开时就可以自动收起。
		m.Pinned = false
	}
	if !inside {
		act.CloseGaps = true
	}

	busy := m.Pinned || in.BusyExternal || in.CurrentlyDropTarget || in.Now.Before(m.PeekUntil)
	if inside || busy {
		m.AwaySince = time.Time{}
		return act
	}
	if m.AwaySince.IsZero() {
		m.AwaySince = in.Now
		return act
	}
	if in.Now.Sub(m.AwaySince) >= lineRetractDelay {
		m.ResetRetracted()
		act.Retract = true
		act.IgnoreMouse = true
	}
	return act
}
