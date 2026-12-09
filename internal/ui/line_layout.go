package appui

// 三区中轴锚定纯布局引擎（017 M3）：
// [ ← 左区 Pin 固定项（靠近中轴优先） ] │ [ 中轴常驻入口（居中固定，最多 6 个） ] │ [ 右区最新流（最新靠近中轴） → ]
// 纯函数、无 IO：坐标为屏幕相对坐标（X 以屏幕左为原点），渲染层按 Result.WindowX 换算到窗内坐标。

const (
	// LineGap 卡片间距（区内与溢出卡之间统一）。
	LineGap float32 = 8
	// LineDividerGap 中轴区与两侧区之间的分隔间隙。
	LineDividerGap float32 = 14
	// LineRopeHeight 顶部绳索区高度（挂绳 + 衣夹上沿）。
	LineRopeHeight float32 = 14
	// LineBottomMargin 底部摆动余量。
	LineBottomMargin float32 = 16
	// LineScreenMargin 窗口左右最小边距：展开宽度不超过 screenW-48。
	LineScreenMargin float32 = 48
	// LineMaxCenterEntries 中轴常驻入口上限（超出部分截断，不生成溢出卡）。
	LineMaxCenterEntries = 6
	// LineMaxFlowItems 右区最新流来源上限（过滤后、排布前）。
	LineMaxFlowItems = 30
	// LineOverflowTileW / H 左右外侧 +N 溢出卡尺寸。
	LineOverflowTileW float32 = 44
	LineOverflowTileH float32 = 32
	// LineMinWindowWidth 空挂线（无任何入口/条目）时的保底窗口宽。
	LineMinWindowWidth float32 = 200
)

type LineZone string

const (
	LineZonePin      LineZone = "pin"
	LineZoneCenter   LineZone = "center"
	LineZoneFlow     LineZone = "flow"
	LineZoneOverflow LineZone = "overflow"
)

type LineTileKind string

const (
	LineTileEntry    LineTileKind = "entry"
	LineTilePin      LineTileKind = "pin"
	LineTileFlow     LineTileKind = "flow"
	LineTileOverflow LineTileKind = "overflow"
)

// LineEntryInput 中轴入口输入（已按偏好排序/过滤显隐，样式已解析）。
type LineEntryInput struct {
	Key   string
	Style TileStyle
}

// LineItemInput Pin / 最新流条目输入（样式已解析；CreatedAtNano 仅最新流过滤用，为 Unix 纳秒）。
type LineItemInput struct {
	UID           string
	Style         TileStyle
	CreatedAtNano int64
}

type LineLayoutInput struct {
	ScreenW float32
	Entries []LineEntryInput
	Pins    []LineItemInput
	// Recent 为最新流原始序列（调用方按时间倒序传入），引擎按 ClearedAt/Dismissed/PinSet 过滤并截断 30 条。
	Recent        []LineItemInput
	ClearedAtNano int64
	Dismissed     map[string]bool
}

// TilePlacement 单卡最终落位（Rect 为屏幕相对坐标）。
type TilePlacement struct {
	Key           string // entry 时为入口键，pin/flow 时为 "pin:<uid>" / "flow:<uid>"，overflow 为 "overflow-left"/"overflow-right"
	Zone          LineZone
	Kind          LineTileKind
	EntryKey      string
	UID           string
	Rect          LineRect
	Style         TileStyle
	OverflowCount int // 仅 overflow 卡：未放下张数
}

type LineRect struct {
	X, Y, W, H float32
}

func (r LineRect) Right() float32  { return r.X + r.W }
func (r LineRect) Bottom() float32 { return r.Y + r.H }

type LineLayoutResult struct {
	Placements    []TilePlacement
	CenterWidth   float32
	SideWidth     float32 // 单侧可用宽（左右对称）
	LeftOverflow  int
	RightOverflow int
	WindowWidth   float32
	WindowHeight  float32
	WindowX       float32 // 内容包围盒左沿（屏幕相对）
	MaxLineWidth  float32
}

type sideItem struct {
	key   string
	uid   string
	style TileStyle
}

// LayoutNotchLine 三区中轴锚定布局（纯函数）。
func LayoutNotchLine(in LineLayoutInput) LineLayoutResult {
	screenW := in.ScreenW
	if screenW <= 0 {
		screenW = 1440
	}
	maxLineW := screenW - LineScreenMargin
	if maxLineW < 160 {
		maxLineW = 160
	}

	// --- 中轴区：最多 6 个；极窄屏时按序收进 maxLineW（至少保留第一个） ---
	entries := in.Entries
	if len(entries) > LineMaxCenterEntries {
		entries = entries[:LineMaxCenterEntries]
	}
	type centerTile struct {
		key   string
		style TileStyle
	}
	var centers []centerTile
	centerW := float32(0)
	for _, e := range entries {
		w := e.Style.Size.Width()
		need := w
		if len(centers) > 0 {
			need += LineGap
		}
		if len(centers) > 0 && centerW+need > maxLineW {
			break // 极窄屏保底：其余中轴入口本轮不展示（设置页仍可管理）
		}
		centers = append(centers, centerTile{key: e.Key, style: e.Style})
		centerW += need
	}
	centerX := (screenW - centerW) / 2 // 中轴区左沿（屏幕相对）
	centerRight := centerX + centerW

	sideW := (maxLineW - centerW - LineDividerGap*2) / 2
	if sideW < LineOverflowTileW {
		sideW = 0 // 连最窄溢出卡都放不下时侧区归零保底（极窄屏）
	}

	// --- 左区 Pin（顺序即偏好顺序，首项最靠近中轴，向左排） ---
	pinSet := make(map[string]bool, len(in.Pins))
	var pinItems []sideItem
	for _, p := range in.Pins {
		if p.UID == "" || in.Dismissed[p.UID] || pinSet[p.UID] {
			continue
		}
		pinSet[p.UID] = true
		pinItems = append(pinItems, sideItem{key: "pin:" + p.UID, uid: p.UID, style: p.Style})
	}
	leftPlaced, leftOverflow := fitSideItems(pinItems, sideW)
	// --- 右区最新流：过滤已清空/已移出/已 Pin，再截断 30 ---
	var flowItems []sideItem
	for _, r := range in.Recent {
		if len(flowItems) >= LineMaxFlowItems {
			break
		}
		if r.UID == "" || in.Dismissed[r.UID] || pinSet[r.UID] {
			continue
		}
		if in.ClearedAtNano > 0 && r.CreatedAtNano <= in.ClearedAtNano {
			continue
		}
		flowItems = append(flowItems, sideItem{key: "flow:" + r.UID, uid: r.UID, style: r.Style})
	}
	rightPlaced, rightOverflow := fitSideItems(flowItems, sideW)

	// --- 按中轴向外侧落位 ---
	var placements []TilePlacement
	maxTileH := float32(0)
	add := func(pl TilePlacement) {
		placements = append(placements, pl)
		if pl.Rect.H > maxTileH {
			maxTileH = pl.Rect.H
		}
	}
	// 左区：placed[0] 为最靠近中轴项，逐张向左排；溢出卡在最后外侧。
	cursor := centerX - LineDividerGap
	for _, it := range leftPlaced {
		w, h := it.style.Size.Width(), it.style.Size.Height()
		x := cursor - w
		add(TilePlacement{Key: it.key, Zone: LineZonePin, Kind: LineTilePin, UID: it.uid,
			Rect: LineRect{X: x, Y: LineRopeHeight, W: w, H: h}, Style: it.style})
		cursor = x - LineGap
	}
	if leftOverflow > 0 && sideW > 0 {
		x := cursor - LineOverflowTileW
		add(TilePlacement{Key: "overflow-left", Zone: LineZoneOverflow, Kind: LineTileOverflow, OverflowCount: leftOverflow,
			Rect:  LineRect{X: x, Y: LineRopeHeight, W: LineOverflowTileW, H: LineOverflowTileH},
			Style: TileStyle{Size: TileSizeS, Skin: TileSkinCapsule}})
	}
	// 中轴区。
	x := centerX
	for _, ct := range centers {
		w, h := ct.style.Size.Width(), ct.style.Size.Height()
		add(TilePlacement{Key: ct.key, Zone: LineZoneCenter, Kind: LineTileEntry, EntryKey: ct.key,
			Rect: LineRect{X: x, Y: LineRopeHeight, W: w, H: h}, Style: ct.style})
		x += w + LineGap
	}
	// 右区：首项（最新）最靠近中轴；中轴为空时以屏幕中点为锚。
	cursor = centerRight + LineDividerGap
	if len(centers) == 0 {
		cursor = centerX + LineDividerGap
	}
	for _, it := range rightPlaced {
		w, h := it.style.Size.Width(), it.style.Size.Height()
		add(TilePlacement{Key: it.key, Zone: LineZoneFlow, Kind: LineTileFlow, UID: it.uid,
			Rect: LineRect{X: cursor, Y: LineRopeHeight, W: w, H: h}, Style: it.style})
		cursor += w + LineGap
	}
	if rightOverflow > 0 && sideW > 0 {
		add(TilePlacement{Key: "overflow-right", Zone: LineZoneOverflow, Kind: LineTileOverflow, OverflowCount: rightOverflow,
			Rect:  LineRect{X: cursor, Y: LineRopeHeight, W: LineOverflowTileW, H: LineOverflowTileH},
			Style: TileStyle{Size: TileSizeS, Skin: TileSkinCapsule}})
	}
	// 左区 cursor 计算需与 fitSideItems 的宽度模型一致（见 fitSideItems 注释）。

	// --- 包围盒 ---
	windowW := centerW
	windowX := centerX
	if len(placements) > 0 {
		left, right := placements[0].Rect.X, placements[0].Rect.Right()
		for _, pl := range placements[1:] {
			if pl.Rect.X < left {
				left = pl.Rect.X
			}
			if pl.Rect.Right() > right {
				right = pl.Rect.Right()
			}
		}
		windowX, windowW = left, right-left
	}
	if len(placements) == 0 && windowW < LineMinWindowWidth {
		// 完全空挂时保底宽度（渲染提示语需要落脚点）；有内容时包围盒贴合内容不注水。
		windowW = LineMinWindowWidth
		windowX = screenW/2 - windowW/2
		if windowX < 0 {
			windowX = 0
		}
	}
	if windowW > maxLineW {
		windowW = maxLineW
		if windowX < 0 {
			windowX = 0
		}
	}
	windowH := LineRopeHeight + maxTileH + LineBottomMargin
	if maxTileH == 0 {
		windowH = LineRopeHeight + LineOverflowTileH + LineBottomMargin
	}
	return LineLayoutResult{
		Placements: placements, CenterWidth: centerW, SideWidth: sideW,
		LeftOverflow: leftOverflow, RightOverflow: rightOverflow,
		WindowWidth: windowW, WindowHeight: windowH, WindowX: windowX, MaxLineWidth: maxLineW,
	}
}

// fitSideItems 按“从中轴向外”顺序计算放进 sideW 的张数与溢出数（含溢出卡预留位）。
// items[0] 为最靠近中轴项；返回已放项（保序）与未放张数。
// 宽度模型：已放项总宽 = Σw + gap×(n-1)；存在溢出时另需 gap+溢出卡宽；总量不得超过 sideW。
func fitSideItems(items []sideItem, sideW float32) ([]sideItem, int) {
	if len(items) == 0 || sideW <= 0 {
		return nil, len(items)
	}
	widthOf := func(list []sideItem) float32 {
		var w float32
		for i, it := range list {
			if i > 0 {
				w += LineGap
			}
			w += it.style.Size.Width()
		}
		return w
	}
	var placed []sideItem
	for _, it := range items {
		candidate := append(append([]sideItem{}, placed...), it)
		if widthOf(candidate) <= sideW {
			placed = candidate
			continue
		}
		break
	}
	overflow := len(items) - len(placed)
	if overflow == 0 {
		return placed, 0
	}
	// 预留溢出卡位；放不下则从最外侧（末尾）逐张退回溢出计数，直到腾出位置。
	for len(placed) > 0 && widthOf(placed)+LineGap+LineOverflowTileW > sideW {
		placed = placed[:len(placed)-1]
		overflow++
	}
	// 溢出卡自身比单侧可用宽还宽时：不放已放项，溢出卡仍生成（保底可见）。
	return placed, overflow
}

// SideUsedWidth 返回一侧已放宽度（含溢出卡时含其宽度与间距），供单测与渲染核算。
func SideUsedWidth(placed []TilePlacement, overflow int) float32 {
	var w float32
	n := 0
	for _, pl := range placed {
		if pl.Zone != LineZonePin && pl.Zone != LineZoneFlow {
			continue
		}
		if n > 0 {
			w += LineGap
		}
		w += pl.Rect.W
		n++
	}
	if overflow > 0 {
		if n > 0 {
			w += LineGap
		}
		w += LineOverflowTileW
	}
	return w
}
