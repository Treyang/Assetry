package appui

import (
	"bytes"
	"image/png"
	"math"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// S 档入口首字符必须按 rune 整体取：中文/emoji 多字节首字绝不切出 U+FFFD。
func TestEntryInitialByRune(t *testing.T) {
	cases := map[string]string{
		"快捷记录":  "快",
		"快捷便签":  "快",
		"abc":   "a",
		"🙂日常记录": "🙂",
		"":      "?",
	}
	for in, want := range cases {
		got := entryInitial(in)
		if got != want || !utf8.ValidString(got) {
			t.Fatalf("entryInitial(%q) = %q（want %q, valid=%v）", in, got, want, utf8.ValidString(got))
		}
		if strings.ContainsRune(got, '\uFFFD') {
			t.Fatalf("entryInitial(%q) 不得产生替代字符: %q", in, got)
		}
	}
}

// 抛物线绳索几何与自然微倾角范围检验（对齐 Tendedero）。
func TestTendederoRopeAndDeterministicTilt(t *testing.T) {
	if got := LineRopeY(0, 1000); got != LineRopeTop {
		t.Fatalf("绳端 Y 应为 %v，实际 %v", LineRopeTop, got)
	}
	sag := min(float32(30), float32(1000)*0.018)
	if got := LineRopeY(500, 1000); got != LineRopeTop+sag {
		t.Fatalf("绳中点 Y 应为 %v，实际 %v", LineRopeTop+sag, got)
	}
	for _, key := range []string{"flow:01A", "flow:01B", "pin:02C", "builtin:main"} {
		tilt := DeterministicCardTilt(key)
		if tilt < -2.5 || tilt > 2.5 || tilt == 0 {
			t.Fatalf("卡片 %q 微倾角应在 [-2.5, 2.5] 且非零，得到 %v", key, tilt)
		}
		if again := DeterministicCardTilt(key); again != tilt {
			t.Fatalf("微倾角必须确定性稳定防重绘抖动：%v vs %v", tilt, again)
		}
	}
}

// 物理阻尼钟摆、微风轻晃与弃置下坠曲线校验（精确匹配 Tendedero 物理参数）。
func TestTendederoPendulumNudgeAndFallPhysics(t *testing.T) {
	a0, act0 := DampedPendulumAngle(lineArriveSwingDeg, lineArriveStiffness, lineArriveDamping, 0)
	if !act0 || math.Abs(a0-16.0) > 0.01 {
		t.Fatalf("到达初角应为 16°，得到 %v (active=%v)", a0, act0)
	}
	// 经过约半个周期应摆到负角（欠阻尼真实钟摆回荡）。
	aHalf, actHalf := DampedPendulumAngle(lineArriveSwingDeg, lineArriveStiffness, lineArriveDamping, 0.48)
	if !actHalf || aHalf >= 0 {
		t.Fatalf("欠阻尼钟摆在半周期处应摆过零点至负角，得到 %v (active=%v)", aHalf, actHalf)
	}
	// 5 秒后应衰减归稳停止驱动帧循环。
	_, actEnd := DampedPendulumAngle(lineArriveSwingDeg, lineArriveStiffness, lineArriveDamping, 6.0)
	if actEnd {
		t.Fatal("6 秒后钟摆应已稳定停止 AnimationFrame")
	}

	// 微风轻晃：0.3s 处接近峰值，之后回摆衰减。
	peak, pAct := NudgeSwingAngle(3.0, lineNudgeRampSec)
	if !pAct || math.Abs(peak-3.0) > 0.05 {
		t.Fatalf("轻晃 0.3s 应达峰 3.0°，得到 %v", peak)
	}

	// 弃置下坠：0.55s 结束，下坠 520pt 且完全透明。
	dropMid, _, opMid, doneMid := FallMotionParams(1.5, 275*time.Millisecond)
	if doneMid || dropMid <= 0 || dropMid >= lineFallDistancePt || opMid <= 0 || opMid >= 1 {
		t.Fatalf("下坠中段状态异常：drop=%v op=%v done=%v", dropMid, opMid, doneMid)
	}
	dropEnd, _, opEnd, doneEnd := FallMotionParams(1.5, lineFallDuration)
	if !doneEnd || dropEnd != lineFallDistancePt || opEnd != 0 {
		t.Fatalf("下坠终点异常：drop=%v op=%v done=%v", dropEnd, opEnd, doneEnd)
	}
}

// 菜单栏中段 1/3 悬停区自动扣除物理刘海（对齐 Tendedero RevealArea.cut）。
func TestMenuBarRevealRectsCutsPhysicalNotch(t *testing.T) {
	bar := LineRect{X: 0, Y: 0, W: 1512, H: 37}
	notch := LineRect{X: 660, Y: 0, W: 192, H: 37}
	rects := MenuBarRevealRects(bar, &notch, true)
	if len(rects) != 2 {
		t.Fatalf("扣除物理刘海后中段应分成左右两块，得到 %d: %+v", len(rects), rects)
	}
	// 刘海正中不得命中触发区。
	for _, r := range rects {
		if r.Contains(756, 18) {
			t.Fatalf("物理刘海正中不应命中触发区：%+v", r)
		}
	}
	// 刘海左右紧邻的菜单栏区域应命中。
	if !rects[0].Contains(600, 18) || !rects[1].Contains(900, 18) {
		t.Fatalf("刘海左右中段菜单栏应命中触发区：%+v", rects)
	}
}

// 显隐状态机：静止停留滑下、点击穿透空白区、离开 500ms 自动收回、点击菜单栏立刻收起、真实拖放顶边唤醒。
func TestLineRevealMachineLifecycle(t *testing.T) {
	var m LineRevealMachine
	t0 := time.Date(2026, 12, 19, 22, 0, 0, 0, time.Local)
	metrics := ScreenMetrics{
		Bounds:       LineRect{X: 0, Y: 0, W: 1440, H: 900},
		VisibleFrame: LineRect{X: 0, Y: 25, W: 1440, H: 875},
		MenuBar:      LineRect{X: 0, Y: 0, W: 1440, H: 25},
	}
	panel := LineRect{X: 0, Y: 25, W: 1440, H: 210}
	cardHit := LineRect{X: 600, Y: 20, W: 144, H: 96}

	baseIn := RevealTickInput{
		Now: t0, MouseX: 720, MouseY: 12, Metrics: metrics, PanelRect: panel,
		HitRects: []LineRect{cardHit}, HoverExpandEnabled: true,
		HoverDelay: 250 * time.Millisecond, HasVisibleContent: true,
	}

	// 1. 刚移入菜单栏中段未满 250ms 不触发。
	if act := m.Tick(baseIn); act.Reveal {
		t.Fatal("刚移入菜单栏不应立即展开")
	}
	// 2. 静止停留满 250ms 触发滑下。
	in2 := baseIn
	in2.Now = t0.Add(260 * time.Millisecond)
	if act := m.Tick(in2); !act.Reveal {
		t.Fatal("静止停留满 250ms 应触发挂线滑下")
	}

	// 3. 展开态：鼠标在空白处必须穿透（IgnoreMouse=true），在卡片上必须拦截（IgnoreMouse=false）。
	inEmpty := baseIn
	inEmpty.Now = t0.Add(300 * time.Millisecond)
	inEmpty.CurrentlyRevealed = true
	inEmpty.MouseX, inEmpty.MouseY = 100, 80
	if act := m.Tick(inEmpty); !act.IgnoreMouse || act.Retract {
		t.Fatalf("展开态空白处应点击穿透且保持展开：%+v", act)
	}
	inCard := inEmpty
	inCard.MouseX, inCard.MouseY = 650, 75 // 局部 (650, 50) 落在 cardHit 内
	if act := m.Tick(inCard); act.IgnoreMouse {
		t.Fatalf("鼠标位于卡片上时不得点击穿透：%+v", act)
	}

	// 4. 指针移离挂线带：未满 500ms 不收回，满 500ms 自动收回并恢复穿透。
	inAway1 := inEmpty
	inAway1.MouseY = 400
	inAway1.Now = t0.Add(400 * time.Millisecond)
	if act := m.Tick(inAway1); act.Retract || !act.CloseGaps {
		t.Fatalf("刚离开不应立刻收回且应请求合拢空位：%+v", act)
	}
	inAway2 := inAway1
	inAway2.Now = t0.Add(950 * time.Millisecond)
	if act := m.Tick(inAway2); !act.Retract || !act.IgnoreMouse {
		t.Fatalf("离开满 500ms 应自动收回：%+v", act)
	}

	// 5. 真实拖放文件靠近顶边（NSDragPboard.changeCount 递增）唤醒磨砂接收浮条；普通窗口拖动不误唤醒。
	var mDrag LineRevealMachine
	dragStart := baseIn
	dragStart.MouseY = 400
	dragStart.Buttons = 1
	dragStart.DragPasteboardCount = 10
	mDrag.Tick(dragStart)

	// 普通窗口拖动到顶边（changeCount 未变）：不进入接收态。
	winMove := dragStart
	winMove.MouseY = 12
	winMove.Now = t0.Add(100 * time.Millisecond)
	if act := mDrag.Tick(winMove); act.EnterDrop {
		t.Fatal("普通拖动窗口标题栏不得误唤起文件接收浮条")
	}

	// 真实文件拖动到顶边（changeCount 递增）：立刻唤醒接收浮条且关闭点击穿透。
	fileDrag := winMove
	fileDrag.DragPasteboardCount = 11
	if act := mDrag.Tick(fileDrag); !act.EnterDrop || act.IgnoreMouse {
		t.Fatalf("真实文件拖到顶边应立即唤起接收浮条并接收鼠标：%+v", act)
	}
}

// 菜单栏单色模板图标 PNG 合法性：32×32 Retina 且含非零不透明像素。
func TestBuildTrayIconPNGValid(t *testing.T) {
	raw := trayIconPNG
	if len(raw) == 0 {
		t.Fatal("菜单栏图标 PNG 不能为空")
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("解码菜单栏图标 PNG 失败：%v", err)
	}
	b := img.Bounds()
	if b.Dx() != 32 || b.Dy() != 32 {
		t.Fatalf("菜单栏图标应为 32×32 Retina 尺寸，得到 %dx%d", b.Dx(), b.Dy())
	}
	opaque := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			_, _, _, a := img.At(x, y).RGBA()
			if a > 0 {
				opaque++
			}
		}
	}
	if opaque < 40 {
		t.Fatalf("菜单栏图标有效像素过少：%d", opaque)
	}
}

// 补位弹簧曲线严格对齐 Tendedero LineView.swift（response: 0.55, dampingFraction: 0.78 -> bounce: 0.22）。
func TestTendederoGapSpringMatchesReference(t *testing.T) {
	if tendederoGapSpring.Duration != 550*time.Millisecond {
		t.Fatalf("补位弹簧时长应为 550ms（对齐 Tendedero response: 0.55），得到 %v", tendederoGapSpring.Duration)
	}
	if math.Abs(tendederoGapSpring.Bounce-0.22) > 0.001 {
		t.Fatalf("补位弹簧弹跳应为 0.22（对齐 Tendedero dampingFraction: 0.78），得到 %v", tendederoGapSpring.Bounce)
	}
	if p0 := tendederoGapSpring.Progress(0); p0 != 0 {
		t.Fatalf("t=0 进度应为 0，得到 %v", p0)
	}
	pMid := tendederoGapSpring.Progress(220 * time.Millisecond)
	if pMid <= 0.3 || pMid >= 1.15 {
		t.Fatalf("t=220ms 应处于平滑推进段，得到 %v", pMid)
	}
	if settle := tendederoGapSpring.SettleTime(); settle < 450*time.Millisecond || settle > 1500*time.Millisecond {
		t.Fatalf("补位弹簧收稳时间应在合理区间 [450ms, 1500ms]，得到 %v", settle)
	}
}

func TestTrayHangingFrame(t *testing.T) {
	img, err := png.Decode(bytes.NewReader(trayIconPNG))
	if err != nil {
		t.Fatal(err)
	}
	alpha := func(x, y int) uint32 {
		r, g, b, a := img.At(x, y).RGBA()
		if r|g|b != 0 {
			t.Fatal("模板只能有黑色和透明度")
		}
		return a
	}
	for y := 0; y < 32; y++ {
		for x := 0; x < 16; x++ {
			if alpha(x, y) != alpha(31-x, y) {
				t.Fatal("悬挂中心偏离中轴")
			}
		}
	}
	// 顶部必须是平直横线（无弧线），且双夹之间与两张卡片内部均留空。
	for x := 3; x <= 28; x++ {
		if alpha(x, 7) < 55000 || alpha(x, 8) < 55000 {
			t.Fatalf("顶部水平挂线不完整: x=%d", x)
		}
	}
	if alpha(15, 5) != 0 || alpha(16, 10) != 0 {
		t.Fatal("顶部挂线应为平直横线，中段不应有下垂弧线或凸起")
	}
	if alpha(8, 10) < 55000 || alpha(23, 10) < 55000 {
		t.Fatal("双短夹须连接水平挂线与下方卡片")
	}
	if alpha(9, 19) != 0 || alpha(22, 19) != 0 {
		t.Fatal("两张卡片内部须保持镂空")
	}
	if alpha(9, 25) < 55000 || alpha(22, 25) < 55000 {
		t.Fatal("两张卡片底边须清晰闭合")
	}
}

func TestTrayTooltipConciseBrand(t *testing.T) {
	raw, err := os.ReadFile("app.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	if !strings.Contains(src, `ToolTip: "AsseTry"`) {
		t.Fatal("菜单栏挂线图标 ToolTip 须简洁展示 AsseTry")
	}
	if strings.Contains(src, `ToolTip: "assetry 顶部挂线"`) || strings.Contains(src, `ToolTip: "AsseTry 顶部挂线"`) {
		t.Fatal("菜单栏挂线图标 ToolTip 不得残留「顶部挂线」后缀")
	}
}
