package appui

import "testing"

func lineTestEntry(key string, size TileSize) LineEntryInput {
	skin := TileSkinClipTag
	if size == TileSizeS {
		skin = TileSkinMinimal
	}
	return LineEntryInput{Key: key, Style: TileStyle{Size: size, Skin: skin}}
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

// 中轴居中对称：3 个 M 入口中轴总宽 88*3+8*2=280，屏幕 1440 时左右边距相等。
func TestLayoutCenterAnchoredSymmetric(t *testing.T) {
	res := LayoutNotchLine(LineLayoutInput{
		ScreenW: 1440,
		Entries: []LineEntryInput{
			lineTestEntry("builtin:main", TileSizeM),
			lineTestEntry("builtin:journal", TileSizeM),
			lineTestEntry("builtin:search", TileSizeM),
		},
	})
	if res.CenterWidth != 280 {
		t.Fatalf("中轴总宽应为 280，得到 %v", res.CenterWidth)
	}
	first := findPlacement(t, res, "builtin:main")
	last := findPlacement(t, res, "builtin:search")
	leftMargin := first.Rect.X
	rightMargin := 1440 - last.Rect.Right()
	if leftMargin != rightMargin {
		t.Fatalf("中轴未对称居中：左 %v 右 %v", leftMargin, rightMargin)
	}
	if first.Rect.X != 580 {
		t.Fatalf("中轴左沿应为 (1440-280)/2=580，得到 %v", first.Rect.X)
	}
	if res.LeftOverflow != 0 || res.RightOverflow != 0 {
		t.Fatalf("空流时不应有溢出：左 %d 右 %d", res.LeftOverflow, res.RightOverflow)
	}
	// M 档高 64：窗口高 = 绳索区 14 + 64 + 底部 16 = 94。
	if res.WindowHeight != 94 {
		t.Fatalf("窗口高应为 94，得到 %v", res.WindowHeight)
	}
}

// 混合 S/M/L 宽度：中轴总宽按各档实际宽度与间距求和。
func TestLayoutMixedCenterWidths(t *testing.T) {
	res := LayoutNotchLine(LineLayoutInput{
		ScreenW: 1440,
		Entries: []LineEntryInput{
			lineTestEntry("a", TileSizeS), // 32
			lineTestEntry("b", TileSizeL), // 168
			lineTestEntry("c", TileSizeM), // 88
		},
	})
	want := float32(32 + 8 + 168 + 8 + 88) // 304
	if res.CenterWidth != want {
		t.Fatalf("混合中轴总宽应为 %v，得到 %v", want, res.CenterWidth)
	}
	s := findPlacement(t, res, "a")
	l := findPlacement(t, res, "b")
	m := findPlacement(t, res, "c")
	if s.Rect.W != 32 || s.Rect.H != 32 || l.Rect.W != 168 || l.Rect.H != 72 || m.Rect.W != 88 || m.Rect.H != 64 {
		t.Fatalf("各档尺寸不对：S=%vx%v L=%vx%v M=%vx%v", s.Rect.W, s.Rect.H, l.Rect.W, l.Rect.H, m.Rect.W, m.Rect.H)
	}
	if l.Rect.X != s.Rect.Right()+LineGap || m.Rect.X != l.Rect.Right()+LineGap {
		t.Fatalf("中轴间距应为 %v：S 左 %v，L 左 %v，M 左 %v", LineGap, s.Rect.X, l.Rect.X, m.Rect.X)
	}
	if res.WindowHeight != LineRopeHeight+72+LineBottomMargin {
		t.Fatalf("含 L 时窗口高应按最高卡：得到 %v", res.WindowHeight)
	}
}

// 左右独立 +N 溢出：窄侧区放不下时最外侧生成溢出卡，另一侧不受影响。
func TestLayoutSideOverflowIndependent(t *testing.T) {
	var pins []LineItemInput
	for i := 0; i < 10; i++ {
		pins = append(pins, lineTestItem(pinUID(i), TileSizeM, 0))
	}
	res := LayoutNotchLine(LineLayoutInput{
		ScreenW: 900,
		Entries: []LineEntryInput{lineTestEntry("builtin:main", TileSizeM)},
		Pins:    pins,
		Recent:  []LineItemInput{lineTestItem("recent-1", TileSizeM, 100)},
	})
	if res.LeftOverflow <= 0 {
		t.Fatalf("左区 Pin 过多应产生左溢出，得到 %d", res.LeftOverflow)
	}
	if res.RightOverflow != 0 {
		t.Fatalf("右区只有 1 条不应溢出，得到 %d", res.RightOverflow)
	}
	ov := findPlacement(t, res, "overflow-left")
	if ov.OverflowCount != res.LeftOverflow || ov.Kind != LineTileOverflow {
		t.Fatalf("左溢出卡计数不一致：%+v", ov)
	}
	// 溢出卡必须位于最外侧（最左）。
	for _, pl := range res.Placements {
		if pl.Zone == LineZonePin && pl.Rect.X < ov.Rect.X {
			t.Fatalf("溢出卡应最外侧，却有 Pin 卡 %s 更靠左", pl.Key)
		}
	}
	// 最新一条在右区且紧靠中轴分隔线。
	centerR := findPlacement(t, res, "builtin:main").Rect.Right()
	flow := findPlacement(t, res, "flow:recent-1")
	if flow.Rect.X != centerR+LineDividerGap {
		t.Fatalf("最新流应紧靠中轴：期望左沿 %v，得到 %v", centerR+LineDividerGap, flow.Rect.X)
	}
	// 左区 Pin 首项最靠近中轴：其右沿 = 中轴左沿 - 分隔间距。
	pin0 := findPlacement(t, res, "pin:"+pinUID(0))
	centerL := findPlacement(t, res, "builtin:main").Rect.X
	if pin0.Rect.Right() != centerL-LineDividerGap {
		t.Fatalf("首个 Pin 应最靠近中轴：期望右沿 %v，得到 %v", centerL-LineDividerGap, pin0.Rect.Right())
	}
	// 包围盒不超过屏宽上限（900-48）。
	if res.WindowWidth > 900-LineScreenMargin {
		t.Fatalf("窗口宽超过上限：%v", res.WindowWidth)
	}
}

func pinUID(i int) string { return "pin-uid-" + string(rune('a'+i)) }

// 右区最新流过滤：已清空时间前的条目、已点「×」、已 Pin 的条目均不进右区。
func TestLayoutFlowFiltering(t *testing.T) {
	res := LayoutNotchLine(LineLayoutInput{
		ScreenW:       1440,
		Entries:       []LineEntryInput{lineTestEntry("builtin:main", TileSizeM)},
		Pins:          []LineItemInput{lineTestItem("uid-pin", TileSizeM, 0)},
		ClearedAtNano: 1000,
		Dismissed:     map[string]bool{"uid-gone": true},
		Recent: []LineItemInput{
			lineTestItem("uid-new", TileSizeM, 3000),
			lineTestItem("uid-old", TileSizeM, 500),   // 清空时刻前 → 排除
			lineTestItem("uid-gone", TileSizeM, 4000), // 已移出挂线 → 排除
			lineTestItem("uid-pin", TileSizeM, 5000),  // 已固定 → 右区不重复
		},
	})
	if !hasPlacement(res, "flow:uid-new") {
		t.Fatalf("最新条目应进右区：%+v", res.Placements)
	}
	for _, gone := range []string{"flow:uid-old", "flow:uid-gone", "flow:uid-pin"} {
		if hasPlacement(res, gone) {
			t.Fatalf("%s 不应出现在右区", gone)
		}
	}
}

// 空流：无 Pin 无最近条目时仅中轴，窗口贴合中轴宽度。
func TestLayoutEmptyFlow(t *testing.T) {
	res := LayoutNotchLine(LineLayoutInput{
		ScreenW: 1440,
		Entries: []LineEntryInput{lineTestEntry("builtin:main", TileSizeM), lineTestEntry("builtin:search", TileSizeS)},
	})
	for _, pl := range res.Placements {
		if pl.Zone != LineZoneCenter {
			t.Fatalf("空流时不应有两侧卡片：%+v", pl)
		}
	}
	if res.WindowWidth != 88+8+32 {
		t.Fatalf("空流窗口宽应贴合中轴 128，得到 %v", res.WindowWidth)
	}
	if res.WindowX != (1440-128)/2 {
		t.Fatalf("空流窗口应居中，WindowX=%v", res.WindowX)
	}
}

// 极窄屏保底：中轴至少保留 1 个且窗口不越上限；侧区归零。
func TestLayoutNarrowScreenFallback(t *testing.T) {
	res := LayoutNotchLine(LineLayoutInput{
		ScreenW: 320,
		Entries: []LineEntryInput{
			lineTestEntry("e1", TileSizeM), lineTestEntry("e2", TileSizeM),
			lineTestEntry("e3", TileSizeM), lineTestEntry("e4", TileSizeM),
			lineTestEntry("e5", TileSizeM), lineTestEntry("e6", TileSizeM),
		},
		Pins:   []LineItemInput{lineTestItem("p1", TileSizeM, 0)},
		Recent: []LineItemInput{lineTestItem("r1", TileSizeM, 9)},
	})
	if res.WindowWidth > 320-LineScreenMargin {
		t.Fatalf("极窄屏窗口宽应收进上限 %v，得到 %v", 320-LineScreenMargin, res.WindowWidth)
	}
	centers := 0
	for _, pl := range res.Placements {
		if pl.Zone == LineZoneCenter {
			centers++
		}
	}
	if centers == 0 {
		t.Fatalf("极窄屏中轴至少保留 1 个入口")
	}
	if res.SideWidth != 0 {
		t.Fatalf("极窄屏侧区应为 0，得到 %v", res.SideWidth)
	}
}

// 超过 6 个中轴入口截断为 6（不生成溢出卡）。
func TestLayoutCenterTruncatesToSix(t *testing.T) {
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
	if res.LeftOverflow != 0 || res.RightOverflow != 0 {
		t.Fatalf("中轴截断不应产生两侧溢出：左 %d 右 %d", res.LeftOverflow, res.RightOverflow)
	}
}

// 全空输入保底：布局不崩、窗口有最小宽与合法高度。
func TestLayoutEmptyInputFallback(t *testing.T) {
	res := LayoutNotchLine(LineLayoutInput{ScreenW: 1280})
	if len(res.Placements) != 0 {
		t.Fatalf("全空不应有落位：%+v", res.Placements)
	}
	if res.WindowWidth < LineMinWindowWidth || res.WindowHeight <= 0 {
		t.Fatalf("全空保底尺寸非法：%vx%v", res.WindowWidth, res.WindowHeight)
	}
	zero := LayoutNotchLine(LineLayoutInput{})
	if zero.WindowWidth <= 0 || zero.MaxLineWidth <= 0 {
		t.Fatalf("零屏宽应按默认屏宽兜底：%+v", zero)
	}
}
