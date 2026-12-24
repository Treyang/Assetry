package appui

import (
	"math"
	"testing"
)

func lineTestEntry(key string, size TileSize) LineEntryInput {
	return LineEntryInput{Key: key, Style: TileStyle{Size: size, Skin: TileSkinClipTag}}
}

func lineTestItem(uid string, size TileSize, nano int64) LineItemInput {
	return LineItemInput{UID: uid, Style: TileStyle{Size: size, Skin: TileSkinClipTag}, CreatedAtNano: nano}
}

func findPlacement(t *testing.T, res LineLayoutResult, key string) TilePlacement {
	t.Helper()
	for _, pl := range res.Placements {
		if pl.Key == key {
			return pl
		}
	}
	t.Fatalf("未找到落位 %q，全部 %+v", key, res.Placements)
	return TilePlacement{}
}

func hasPlacement(res LineLayoutResult, key string) bool {
	for _, pl := range res.Placements {
		if pl.Key == key {
			return true
		}
	}
	return false
}

// 抛物线顺绳落位：每张卡的衣夹顶沿必须精确贴合其中心横坐标处的 LineRopeY(cx) - LinePinAbove。
func TestLayoutParabolicRopeAttachment(t *testing.T) {
	res := LayoutNotchLine(LineLayoutInput{
		ScreenW: 1440,
		Entries: []LineEntryInput{
			lineTestEntry("builtin:main", TileSizeM),
			lineTestEntry("builtin:journal", TileSizeM),
		},
		Pins:   []LineItemInput{lineTestItem("pin-1", TileSizeM, 0)},
		Recent: []LineItemInput{lineTestItem("flow-1", TileSizeM, 100), lineTestItem("flow-2", TileSizeM, 90)},
	})
	for _, pl := range res.Placements {
		if pl.Kind == LineTileOverflow {
			continue
		}
		cx := pl.Rect.CenterX()
		wantClipY := LineRopeY(cx, 1440) - LinePinAbove
		if math.Abs(float64(pl.ClipY-wantClipY)) > 0.01 {
			t.Fatalf("卡片 %s 衣夹 Y 未贴合抛物线绳索：got=%v want=%v (cx=%v)", pl.Key, pl.ClipY, wantClipY, cx)
		}
		wantCardY := wantClipY + LineCardOffsetBelowTop
		if math.Abs(float64(pl.Rect.Y-wantCardY)) > 0.01 {
			t.Fatalf("卡片 %s 正文 Y 应滞后衣夹 %vpt：got=%v want=%v", pl.Key, LineCardOffsetBelowTop, pl.Rect.Y, wantCardY)
		}
	}
	// 中间卡应比两侧更靠下（抛物线中点下垂最大）。
	centerPl := findPlacement(t, res, "builtin:main")
	farPl := findPlacement(t, res, "flow:flow-2")
	if centerPl.ClipY <= farPl.ClipY {
		t.Fatalf("抛物线中点应低于外侧：center=%v far=%v", centerPl.ClipY, farPl.ClipY)
	}
}

// 中轴居中对称：3 个 M 入口（各宽 104，间距 20）总宽 104*3+20*2=352，1440 屏左右完全对称。
func TestLayoutCenterAnchoredSymmetric(t *testing.T) {
	res := LayoutNotchLine(LineLayoutInput{
		ScreenW: 1440,
		Entries: []LineEntryInput{
			lineTestEntry("builtin:main", TileSizeM),
			lineTestEntry("builtin:journal", TileSizeM),
			lineTestEntry("builtin:search", TileSizeM),
		},
	})
	wantCenterW := TileSizeM.EntryWidth()*3 + LineGap*2
	if res.CenterWidth != wantCenterW {
		t.Fatalf("中轴总宽应为 %v，得到 %v", wantCenterW, res.CenterWidth)
	}
	first := findPlacement(t, res, "builtin:main")
	last := findPlacement(t, res, "builtin:search")
	if math.Abs(float64(first.Rect.X-(1440-last.Rect.Right()))) > 0.01 {
		t.Fatalf("中轴未对称居中：左 %v 右 %v", first.Rect.X, 1440-last.Rect.Right())
	}
	if res.HasKnot {
		t.Fatal("无 Pin 固定项时不应绘制绳结")
	}
	if res.WindowHeight < TileSizeM.PanelHeight() {
		t.Fatalf("面板高度不应低于 Tendedero medium 基线 %v，得到 %v", TileSizeM.PanelHeight(), res.WindowHeight)
	}
}

// 真实宽高比缩放：横图宽、竖图瘦，玻璃框严格 = 内图 + 2*LineFrameInset(4)。
func TestFitPhotoCardSizePreservesAspectRatio(t *testing.T) {
	cwW, chW, pwW, phW := FitPhotoCardSize(1920, 1080, TileSizeM)
	cwT, chT, pwT, phT := FitPhotoCardSize(1080, 1920, TileSizeM)
	if pwW <= phW {
		t.Fatalf("16:9 横图应宽大于高：%vx%v", pwW, phW)
	}
	if phT <= pwT {
		t.Fatalf("9:16 竖图应高大于宽：%vx%v", pwT, phT)
	}
	if cwW != pwW+LineFrameInset*2 || chW != phW+LineFrameInset*2 {
		t.Fatalf("玻璃框应贴合内图+8pt 内边距：card=%vx%v photo=%vx%v", cwW, chW, pwW, phW)
	}
	if cwT != pwT+LineFrameInset*2 || chT != phT+LineFrameInset*2 {
		t.Fatalf("竖图玻璃框应贴合内图+8pt 内边距：card=%vx%v photo=%vx%v", cwT, chT, pwT, phT)
	}
	// S < M < L 比例单调递增。
	_, _, pwS, _ := FitPhotoCardSize(1600, 1000, TileSizeS)
	_, _, pwM, _ := FitPhotoCardSize(1600, 1000, TileSizeM)
	_, _, pwL, _ := FitPhotoCardSize(1600, 1000, TileSizeL)
	if !(pwS < pwM && pwM < pwL) {
		t.Fatalf("S/M/L 尺寸应严格递增：S=%v M=%v L=%v", pwS, pwM, pwL)
	}
}

// 混合 S/M/L 入口宽度与间距。
func TestLayoutMixedCenterWidths(t *testing.T) {
	res := LayoutNotchLine(LineLayoutInput{
		ScreenW: 1440,
		Entries: []LineEntryInput{
			lineTestEntry("a", TileSizeS),
			lineTestEntry("b", TileSizeL),
			lineTestEntry("c", TileSizeM),
		},
	})
	want := TileSizeS.EntryWidth() + LineGap + TileSizeL.EntryWidth() + LineGap + TileSizeM.EntryWidth()
	if res.CenterWidth != want {
		t.Fatalf("混合中轴总宽应为 %v，得到 %v", want, res.CenterWidth)
	}
	s := findPlacement(t, res, "a")
	l := findPlacement(t, res, "b")
	m := findPlacement(t, res, "c")
	if l.Rect.X != s.Rect.Right()+LineGap || m.Rect.X != l.Rect.Right()+LineGap {
		t.Fatalf("中轴间距应为 %v：S 左 %v，L 左 %v，M 左 %v", LineGap, s.Rect.X, l.Rect.X, m.Rect.X)
	}
}

// 左右独立 +N 溢出与绳结：左区有 Pin 时必须生成绳结且溢出卡位于最外侧。
func TestLayoutSideOverflowAndKnot(t *testing.T) {
	var pins []LineItemInput
	for i := 0; i < 10; i++ {
		pins = append(pins, lineTestItem(pinUID(i), TileSizeM, 0))
	}
	res := LayoutNotchLine(LineLayoutInput{
		ScreenW: 1000,
		Entries: []LineEntryInput{lineTestEntry("builtin:main", TileSizeM)},
		Pins:    pins,
		Recent:  []LineItemInput{lineTestItem("recent-1", TileSizeM, 100)},
	})
	if !res.HasKnot {
		t.Fatal("存在左区 Pin 时必须绘制绳结")
	}
	if res.LeftOverflow <= 0 || res.RightOverflow != 0 {
		t.Fatalf("左溢出应 >0 且右溢出=0：左=%d 右=%d", res.LeftOverflow, res.RightOverflow)
	}
	ov := findPlacement(t, res, "overflow-left")
	for _, pl := range res.Placements {
		if pl.Zone == LineZonePin && pl.Rect.X < ov.Rect.X {
			t.Fatalf("溢出卡应位于最左外侧，却有 Pin 卡 %s 更靠左", pl.Key)
		}
	}
	centerL := findPlacement(t, res, "builtin:main").Rect.X
	pin0 := findPlacement(t, res, "pin:"+pinUID(0))
	if pin0.Rect.Right() != centerL-LineDividerGap {
		t.Fatalf("首个 Pin 应最靠近中轴：期望右沿 %v，得到 %v", centerL-LineDividerGap, pin0.Rect.Right())
	}
	if res.KnotX <= pin0.Rect.Right() || res.KnotX >= centerL {
		t.Fatalf("绳结 X=%v 应位于 Pin 与中轴之间 (%v, %v)", res.KnotX, pin0.Rect.Right(), centerL)
	}
}

func pinUID(i int) string { return "pin-uid-" + string(rune('a'+i)) }

// 关闭所有中轴常驻入口且无 Pin 时，自动收敛为纯 Tendedero 水平居中排布。
func TestLayoutPureTendederoCenteredWhenNoEntries(t *testing.T) {
	res := LayoutNotchLine(LineLayoutInput{
		ScreenW: 1440,
		Recent: []LineItemInput{
			lineTestItem("r1", TileSizeM, 300),
			lineTestItem("r2", TileSizeM, 200),
		},
	})
	if res.RightOverflow != 0 || len(res.Placements) != 2 {
		t.Fatalf("纯 Tendedero 2 张卡应全部放下无溢出：%+v", res.Placements)
	}
	left := res.Placements[0].Rect.X
	rightMargin := 1440 - res.Placements[1].Rect.Right()
	if math.Abs(float64(left-rightMargin)) > 0.5 {
		t.Fatalf("关闭中轴入口后应整体水平居中：左距 %v 右距 %v", left, rightMargin)
	}
}

// 右区最新流过滤与下坠空位保稳：Falling=true 时即使已在 dismissed 中也暂留占位防连点跳位。
func TestLayoutFlowFilteringAndFallingGapPreserved(t *testing.T) {
	res := LayoutNotchLine(LineLayoutInput{
		ScreenW:       1440,
		Entries:       []LineEntryInput{lineTestEntry("builtin:main", TileSizeM)},
		Pins:          []LineItemInput{lineTestItem("uid-pin", TileSizeM, 0)},
		ClearedAtNano: 1000,
		Dismissed:     map[string]bool{"uid-gone": true, "uid-falling": true},
		Recent: []LineItemInput{
			lineTestItem("uid-new", TileSizeM, 3000),
			{UID: "uid-falling", Style: TileStyle{Size: TileSizeM}, CreatedAtNano: 2500, Falling: true},
			lineTestItem("uid-old", TileSizeM, 500),
			lineTestItem("uid-gone", TileSizeM, 4000),
			lineTestItem("uid-pin", TileSizeM, 5000),
		},
	})
	if !hasPlacement(res, "flow:uid-new") {
		t.Fatal("最新条目应进右区")
	}
	fallPl := findPlacement(t, res, "flow:uid-falling")
	if !fallPl.Falling {
		t.Fatal("刚点×的条目在指针离开前应保持 Falling 占位空槽")
	}
	for _, gone := range []string{"flow:uid-old", "flow:uid-gone", "flow:uid-pin"} {
		if hasPlacement(res, gone) {
			t.Fatalf("%s 不应出现在右区", gone)
		}
	}
}

// 极窄屏与超过 6 个入口截断保底。
func TestLayoutNarrowAndSixCapFallback(t *testing.T) {
	var entries []LineEntryInput
	for i := 0; i < 9; i++ {
		entries = append(entries, lineTestEntry(string(rune('a'+i)), TileSizeS))
	}
	res := LayoutNotchLine(LineLayoutInput{ScreenW: 2000, Entries: entries})
	n := 0
	for _, pl := range res.Placements {
		if pl.Zone == LineZoneCenter {
			n++
		}
	}
	if n != LineMaxCenterEntries {
		t.Fatalf("中轴应截断为 %d 个，得到 %d", LineMaxCenterEntries, n)
	}
	narrow := LayoutNotchLine(LineLayoutInput{ScreenW: 320, Entries: entries})
	if narrow.WindowWidth > 320-LineScreenMargin {
		t.Fatalf("极窄屏内容宽应受限：%v", narrow.WindowWidth)
	}
	empty := LayoutNotchLine(LineLayoutInput{})
	if empty.WindowWidth < LineMinWindowWidth || empty.WindowHeight <= 0 {
		t.Fatalf("空输入保底尺寸异常：%vx%v", empty.WindowWidth, empty.WindowHeight)
	}
}

// 无 Pin 时截图应在中轴左右均衡放置：4 张等宽图严格 2 左 2 右对称，且无 Pin 不画绳结、左侧流动卡保持银夹属性。
func TestLayoutBalancedFlowLeftAndRightNoPins(t *testing.T) {
	res := LayoutNotchLine(LineLayoutInput{
		ScreenW: 1440,
		Entries: []LineEntryInput{
			lineTestEntry("builtin:main", TileSizeM),
			lineTestEntry("builtin:journal", TileSizeM),
		},
		Recent: []LineItemInput{
			lineTestItem("s0", TileSizeM, 400),
			lineTestItem("s1", TileSizeM, 300),
			lineTestItem("s2", TileSizeM, 200),
			lineTestItem("s3", TileSizeM, 100),
		},
	})
	if res.HasKnot {
		t.Fatal("无 Pin 固定项时即使左侧放了流动截图也不应绘制绳结")
	}
	if res.LeftOverflow != 0 || res.RightOverflow != 0 {
		t.Fatalf("4 张卡应全部放下无溢出：左=%d 右=%d", res.LeftOverflow, res.RightOverflow)
	}
	centerL := findPlacement(t, res, "builtin:main").Rect.X
	centerR := findPlacement(t, res, "builtin:journal").Rect.Right()
	var leftFlow, rightFlow []TilePlacement
	for _, pl := range res.Placements {
		if pl.Kind != LineTileFlow {
			continue
		}
		if pl.Zone != LineZoneFlow {
			t.Fatalf("流动截图 Zone 应保持 LineZoneFlow：%s got %q", pl.Key, pl.Zone)
		}
		cx := pl.Rect.CenterX()
		wantClipY := LineRopeY(cx, 1440) - LinePinAbove
		if math.Abs(float64(pl.ClipY-wantClipY)) > 0.01 {
			t.Fatalf("卡片 %s 未贴合抛物线绳索：got=%v want=%v", pl.Key, pl.ClipY, wantClipY)
		}
		if pl.Rect.Right() <= centerL-LineDividerGap+0.01 {
			leftFlow = append(leftFlow, pl)
		} else if pl.Rect.X >= centerR+LineDividerGap-0.01 {
			rightFlow = append(rightFlow, pl)
		} else {
			t.Fatalf("流动截图 %s 位置侵入中轴区：%+v (center=[%v,%v])", pl.Key, pl.Rect, centerL, centerR)
		}
	}
	if len(leftFlow) != 2 || len(rightFlow) != 2 {
		t.Fatalf("4 张截图应左右各 2 张均衡排布，实际左=%d 右=%d", len(leftFlow), len(rightFlow))
	}
	minX := leftFlow[0].Rect.X
	for _, pl := range leftFlow[1:] {
		minX = min(minX, pl.Rect.X)
	}
	maxR := rightFlow[0].Rect.Right()
	for _, pl := range rightFlow[1:] {
		maxR = max(maxR, pl.Rect.Right())
	}
	if math.Abs(float64(minX-(1440-maxR))) > 0.5 {
		t.Fatalf("左右外沿应对称均衡：左距=%v 右距=%v", minX, 1440-maxR)
	}
}

// 异形宽高比均衡：1 张 16:9 横图 + 2 张 9:16 竖图应按已占宽度自动平衡（1 横对 2 竖），避免一侧明显更长。
func TestLayoutBalancedFlowMixedAspectWidths(t *testing.T) {
	res := LayoutNotchLine(LineLayoutInput{
		ScreenW: 1440,
		Entries: []LineEntryInput{lineTestEntry("builtin:main", TileSizeM)},
		Recent: []LineItemInput{
			{UID: "wide", Style: TileStyle{Size: TileSizeM}, CreatedAtNano: 300, ImgW: 1920, ImgH: 1080},
			{UID: "tall-1", Style: TileStyle{Size: TileSizeM}, CreatedAtNano: 200, ImgW: 1080, ImgH: 1920},
			{UID: "tall-2", Style: TileStyle{Size: TileSizeM}, CreatedAtNano: 100, ImgW: 1080, ImgH: 1920},
		},
	})
	centerX := findPlacement(t, res, "builtin:main").Rect.CenterX()
	var leftCount, rightCount int
	for _, pl := range res.Placements {
		if pl.Kind != LineTileFlow {
			continue
		}
		if pl.Rect.CenterX() < centerX {
			leftCount++
		} else {
			rightCount++
		}
	}
	if leftCount != 2 || rightCount != 1 {
		t.Fatalf("1 宽 + 2 窄应自动均衡为左 2 窄对右 1 宽，实际左=%d 右=%d", leftCount, rightCount)
	}
}

// 有 Pin 时的宽度补偿：左侧 2 张 Pin 占据宽度后，前 2 张新截图先补齐右侧，第 4 张再落到左侧 Pin 外侧并保持银夹。
func TestLayoutBalancedFlowCompensatesPins(t *testing.T) {
	res := LayoutNotchLine(LineLayoutInput{
		ScreenW: 1600,
		Entries: []LineEntryInput{lineTestEntry("builtin:main", TileSizeM)},
		Pins: []LineItemInput{
			lineTestItem("p0", TileSizeM, 0),
			lineTestItem("p1", TileSizeM, 0),
		},
		Recent: []LineItemInput{
			lineTestItem("s0", TileSizeM, 400),
			lineTestItem("s1", TileSizeM, 300),
			lineTestItem("s2", TileSizeM, 200),
			lineTestItem("s3", TileSizeM, 100),
		},
	})
	if !res.HasKnot {
		t.Fatal("存在 Pin 时应绘制绳结")
	}
	centerX := findPlacement(t, res, "builtin:main").Rect.CenterX()
	p1 := findPlacement(t, res, "pin:p1")
	s0 := findPlacement(t, res, "flow:s0")
	s1 := findPlacement(t, res, "flow:s1")
	s3 := findPlacement(t, res, "flow:s3")
	if s0.Rect.CenterX() <= centerX || s1.Rect.CenterX() <= centerX {
		t.Fatalf("前 2 张新截图应先补齐右侧平衡左区 Pin：s0=%v s1=%v center=%v", s0.Rect.CenterX(), s1.Rect.CenterX(), centerX)
	}
	if s3.Rect.Right() >= p1.Rect.X {
		t.Fatalf("第 4 张截图应均衡落至左区 Pin 外侧：s3=%+v p1=%+v", s3.Rect, p1.Rect)
	}
	if s3.Kind != LineTileFlow {
		t.Fatalf("落在左侧的流动截图仍须保持 LineTileFlow（银夹/可移出），得到 %q", s3.Kind)
	}
}

// 超出双侧容量时：左右均展示卡片，右侧出现唯一 +N 胶囊，且可见卡片严格是最新连续前缀（零断代）。
func TestLayoutBalancedFlowOverflowNoRecencyGap(t *testing.T) {
	var recent []LineItemInput
	for i := 0; i < 10; i++ {
		recent = append(recent, lineTestItem(pinUID(i), TileSizeM, int64(1000-i)))
	}
	res := LayoutNotchLine(LineLayoutInput{
		ScreenW: 1200,
		Entries: []LineEntryInput{
			lineTestEntry("builtin:main", TileSizeM),
			lineTestEntry("builtin:journal", TileSizeM),
		},
		Recent: recent,
	})
	if res.LeftOverflow != 0 || res.RightOverflow <= 0 {
		t.Fatalf("无 Pin 溢出时应仅右侧出现 +N 胶囊：左=%d 右=%d", res.LeftOverflow, res.RightOverflow)
	}
	if res.OverflowScrollMax <= 0 {
		t.Fatalf("右侧溢出时应计算正向横滚范围，得到 %v", res.OverflowScrollMax)
	}
	centerX := findPlacement(t, res, "builtin:main").Rect.CenterX()
	visible := map[string]bool{}
	var leftN, rightN int
	for _, pl := range res.Placements {
		if pl.Kind == LineTileFlow {
			visible[pl.UID] = true
			if pl.Rect.CenterX() < centerX {
				leftN++
			} else {
				rightN++
			}
		}
		if pl.Rect.X < LineScreenMargin/2-0.5 || pl.Rect.Right() > 1200-LineScreenMargin/2+0.5 {
			t.Fatalf("卡片 %s 超出屏边距范围：%+v", pl.Key, pl.Rect)
		}
	}
	if leftN == 0 || rightN == 0 {
		t.Fatalf("溢出场景下左右两侧均应有可见截图：左=%d 右=%d", leftN, rightN)
	}
	wantVisible := len(recent) - res.RightOverflow
	if len(visible) != wantVisible {
		t.Fatalf("可见数=%d 与 10-RightOverflow(%d) 不符", len(visible), wantVisible)
	}
	for i := 0; i < wantVisible; i++ {
		if !visible[pinUID(i)] {
			t.Fatalf("可见卡片出现断代：较新项 #%d (%s) 被隐藏", i, pinUID(i))
		}
	}
}

// 删除单张截图后，其余截图应保持原侧顺位对齐，绝不触发全量左右重排。
func TestLayoutDeletePreservesOtherItemSides(t *testing.T) {
	entries := []LineEntryInput{lineTestEntry("builtin:main", TileSizeM), lineTestEntry("builtin:journal", TileSizeM)}
	items := []LineItemInput{
		lineTestItem("s0", TileSizeM, 400),
		lineTestItem("s1", TileSizeM, 300),
		lineTestItem("s2", TileSizeM, 200),
		lineTestItem("s3", TileSizeM, 100),
	}
	initial := LayoutNotchLine(LineLayoutInput{ScreenW: 1440, Entries: entries, Recent: items})
	// 初始：s0/s2 在右，s1/s3 在左。
	if initial.AssignedFlowSides["s0"] != "right" || initial.AssignedFlowSides["s1"] != "left" ||
		initial.AssignedFlowSides["s2"] != "right" || initial.AssignedFlowSides["s3"] != "left" {
		t.Fatalf("初始左右分配不符合预期：%v", initial.AssignedFlowSides)
	}

	// 删除右侧最新图 s0：s2 应留在右侧补位，s1/s3 仍留在左侧原位不动。
	afterDeleteRight := LayoutNotchLine(LineLayoutInput{
		ScreenW:   1440,
		Entries:   entries,
		Recent:    items[1:],
		FlowSides: initial.AssignedFlowSides,
	})
	if afterDeleteRight.AssignedFlowSides["s1"] != "left" || afterDeleteRight.AssignedFlowSides["s2"] != "right" || afterDeleteRight.AssignedFlowSides["s3"] != "left" {
		t.Fatalf("删除右侧截图后其余截图不应跨侧重排：%v", afterDeleteRight.AssignedFlowSides)
	}
	initS1 := findPlacement(t, initial, "flow:s1")
	afterS1 := findPlacement(t, afterDeleteRight, "flow:s1")
	if math.Abs(float64(initS1.Rect.X-afterS1.Rect.X)) > 0.01 {
		t.Fatalf("删除右侧截图不应移动左侧 s1：before=%v after=%v", initS1.Rect.X, afterS1.Rect.X)
	}
	initS0 := findPlacement(t, initial, "flow:s0")
	afterS2 := findPlacement(t, afterDeleteRight, "flow:s2")
	if math.Abs(float64(afterS2.Rect.X-initS0.Rect.X)) > 0.01 {
		t.Fatalf("右侧 s2 应顺位补齐原 s0 位置：got=%v want=%v", afterS2.Rect.X, initS0.Rect.X)
	}

	// 删除左侧截图 s1：右侧 s2 保持不动，左侧 s3 顺位补齐 s1。
	afterDeleteLeft := LayoutNotchLine(LineLayoutInput{
		ScreenW:   1440,
		Entries:   entries,
		Recent:    []LineItemInput{items[2], items[3]},
		FlowSides: afterDeleteRight.AssignedFlowSides,
	})
	if afterDeleteLeft.AssignedFlowSides["s2"] != "right" || afterDeleteLeft.AssignedFlowSides["s3"] != "left" {
		t.Fatalf("删除左侧截图后其余截图不应跨侧重排：%v", afterDeleteLeft.AssignedFlowSides)
	}
	afterLeftS2 := findPlacement(t, afterDeleteLeft, "flow:s2")
	if math.Abs(float64(afterLeftS2.Rect.X-afterS2.Rect.X)) > 0.01 {
		t.Fatalf("删除左侧截图不应移动右侧 s2：before=%v after=%v", afterS2.Rect.X, afterLeftS2.Rect.X)
	}

	// 新截图 s4 加入时按当前左右宽度自动均衡落位（左 1 右 1 -> 补右），已有 s2/s3 保持原侧。
	withNew := LayoutNotchLine(LineLayoutInput{
		ScreenW:   1440,
		Entries:   entries,
		Recent:    []LineItemInput{lineTestItem("s4", TileSizeM, 500), items[2], items[3]},
		FlowSides: afterDeleteLeft.AssignedFlowSides,
	})
	if withNew.AssignedFlowSides["s2"] != "right" || withNew.AssignedFlowSides["s3"] != "left" {
		t.Fatalf("新增截图不应改变已有截图侧别：%v", withNew.AssignedFlowSides)
	}
	if withNew.AssignedFlowSides["s4"] != "right" {
		t.Fatalf("等宽时新增 s4 应优先落右侧，实际=%q", withNew.AssignedFlowSides["s4"])
	}

	// 单侧较空（左 0 右 2）时新增截图应补齐较空左侧，同时旧截图仍留在右侧不动。
	uneven := LayoutNotchLine(LineLayoutInput{
		ScreenW:   1440,
		Entries:   entries,
		Recent:    []LineItemInput{lineTestItem("s5", TileSizeM, 600), items[0], items[2]},
		FlowSides: map[string]string{"s0": "right", "s2": "right"},
	})
	if uneven.AssignedFlowSides["s0"] != "right" || uneven.AssignedFlowSides["s2"] != "right" || uneven.AssignedFlowSides["s5"] != "left" {
		t.Fatalf("左侧较空时新增 s5 应补左且旧图留右：%v", uneven.AssignedFlowSides)
	}
}
