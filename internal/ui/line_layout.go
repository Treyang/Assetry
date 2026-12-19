package appui

import (
	"hash/fnv"
	"math"
)

// Tendedero 形态三区中轴锚定纯布局引擎（024 重做）：
// [ ← 左区 Pin 固定项（深空灰夹，靠近中轴优先） ] · 绳结 · [ 中轴常驻入口（居中固定，最多 6 个） ] · [ 右区最新流（银夹，最新靠近中轴） → ]
// 当所有中轴入口关闭时，自动收敛为纯 Tendedero「左 Pin · 绳结 · 右最新流」排布。
// 所有坐标均为屏幕相对坐标（X 以屏幕左沿为原点，Y 以挂线面板顶沿即菜单栏下沿为原点），零 IO 供无头单测覆盖。

const (
	// Tendedero 几何常量（严格对齐 references/tendedero/Sources/Tendedero/LineView.swift & PeggedView.swift）。
	LineRopeTop            float32 = 10  // Layout.ropeTop
	LinePinAbove           float32 = 9.5 // Layout.pinAbove（衣夹顶沿高出绳索 9.5pt）
	LineClipW              float32 = 9   // Clothespin 宽 9pt
	LineClipH              float32 = 26  // Clothespin 高 26pt
	LineClipOverlap        float32 = 12  // VStack(spacing: -12)：衣夹向下压盖卡片上沿 12pt
	LineCardOffsetBelowTop float32 = 14  // PeggedView.cardOffsetBelowTop = 26 - 12
	LineFrameRadius        float32 = 16  // Frame.radius
	LineFrameInset         float32 = 4   // Frame.inset（内图同心圆角 = 16 - 4 = 12pt）
	LineGap                float32 = 20  // 同区卡片间距（留出微倾与悬停放大空间，贴近 Tendedero 24pt 槽距）
	LineDividerGap         float32 = 30  // 分区呼吸间距（含绳结空间）
	LineBottomMargin       float32 = 56  // 底部留白（摆动 + 「✓ 已复制」胶囊 + 投影不裁切）
	LineScreenMargin       float32 = 48  // 屏幕左右安全边距
	LineMaxCenterEntries           = 6   // 中轴常驻入口上限
	LineMaxFlowItems               = 30  // 右区最新流上限
	LineOverflowTileW      float32 = 52  // 左右外侧 +N 磨砂胶囊宽
	LineOverflowTileH      float32 = 34  // 左右外侧 +N 磨砂胶囊高
	LineMinWindowWidth     float32 = 240 // 全空挂线保底内容宽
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

// LineRopeSag 返回屏幕宽 w 下的挂绳中点下垂量（min(30, w*0.018)，与 Tendedero Layout.sag 一致）。
func LineRopeSag(width float32) float32 {
	if width <= 0 {
		return 0
	}
	return min(float32(30), width*0.018)
}

// LineRopeY 返回挂绳在屏幕横坐标 x 处的面板相对 Y（与 Tendedero Layout.ropeY 一致）。
func LineRopeY(x, width float32) float32 {
	if width <= 0 {
		return LineRopeTop
	}
	f := x / width
	return LineRopeTop + 4*LineRopeSag(width)*f*(1-f)
}

// FitPhotoCardSize 按 Tendedero PeggedView.photoSize / cardSize 逻辑等比缩放图片与磨砂玻璃卡框。
// 无原始宽高时按典型 4:3 比例回退，保证竖图瘦、横图宽且玻璃白边紧贴画面。
func FitPhotoCardSize(imgW, imgH float32, size TileSize) (cardW, cardH, photoW, photoH float32) {
	maxW := size.SlotWidth() - 14
	maxH := size.PhotoMaxHeight()
	if imgW <= 0 || imgH <= 0 {
		// 未知像素尺寸（文本/普通文件）采用舒适的横向卡面（贴近 Tendedero NoteSheet 136×94 比例）。
		photoW = maxW
		photoH = float32(math.Round(float64(maxH) * 0.90))
	} else {
		scale := min(maxW/imgW, maxH/imgH)
		photoW = float32(math.Round(float64(imgW * scale)))
		photoH = float32(math.Round(float64(imgH * scale)))
		// 防止极端细长图窄到无法点击或角标溢出。
		minSide := float32(math.Round(float64(42 * size.Scale())))
		if photoW < minSide {
			photoW = minSide
		}
		if photoH < minSide {
			photoH = minSide
		}
	}
	cardW = photoW + LineFrameInset*2
	cardH = photoH + LineFrameInset*2
	return cardW, cardH, photoW, photoH
}

// DeterministicCardTilt 基于卡片键稳定生成 [-2.5, +2.5] 度自然微倾角（对齐 Tendedero Pegged.tilt）。
// 确定性哈希避免每帧重绘抖动，同时让相邻卡片各具微小的真实晾衣绳倾斜角度。
func DeterministicCardTilt(key string) float32 {
	if key == "" {
		return 0
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	v := h.Sum32()
	// 映射到 [-2.5, +2.5]，避开极近 0 的死板感。
	unit := float64(v%10001) / 10000.0 // [0, 1]
	deg := (unit*2.0 - 1.0) * 2.5
	if math.Abs(deg) < 0.35 {
		if deg < 0 {
			deg = -0.55
		} else {
			deg = 0.55
		}
	}
	return float32(math.Round(deg*100) / 100)
}

// LineEntryInput 中轴入口输入（已按偏好排序/过滤显隐，样式已解析）。
type LineEntryInput struct {
	Key   string
	Style TileStyle
}

// LineItemInput Pin / 最新流条目输入（样式已解析；ImgW/ImgH 为原始素材像素宽高，未知传 0）。
type LineItemInput struct {
	UID           string
	Style         TileStyle
	CreatedAtNano int64
	ImgW          float32
	ImgH          float32
	IsNote        bool // 笔记/链接/文本走 NoteSheet 比例
	Falling       bool // 刚点 × 正在下坠的占位空槽：鼠标停留挂线上时保位，离开后合拢
}

type LineLayoutInput struct {
	ScreenW float32
	Entries []LineEntryInput
	Pins    []LineItemInput
	// Recent 为最新流原始序列（调用方按时间倒序传入），引擎按 ClearedAt/Dismissed/PinSet 过滤并截断 30 条。
	Recent        []LineItemInput
	ClearedAtNano int64
	Dismissed     map[string]bool
	// ScrollX 为水平滚动偏移（0 为默认居中态；>0 向右看更早溢出项，<0 向左看溢出 Pin）。
	ScrollX float32
}

// TilePlacement 单卡最终落位（所有坐标为屏幕相对坐标，Y 以面板顶沿为 0）。
type TilePlacement struct {
	Key           string // entry 时为入口键，pin/flow 时为 "pin:<uid>" / "flow:<uid>"，overflow 为 "overflow-left"/"overflow-right"
	Zone          LineZone
	Kind          LineTileKind
	EntryKey      string
	UID           string
	Rect          LineRect // 卡片玻璃外框在面板内的位置（Y 已贴合 ropeY(centerX)）
	ClipX         float32  // 顶部衣夹左上 X
	ClipY         float32  // 顶部衣夹左上 Y（= ropeY(centerX) - LinePinAbove）
	PhotoW        float32  // 内部画面区宽（= Rect.W - 2*LineFrameInset）
	PhotoH        float32  // 内部画面区高（= Rect.H - 2*LineFrameInset）
	TiltDeg       float32  // 固定自然微倾角（度）
	Falling       bool     // 正在下坠的占位槽（保留间距但不再响应点击）
	Style         TileStyle
	OverflowCount int // 仅 overflow 卡：未放下张数
}

type LineRect struct {
	X, Y, W, H float32
}

func (r LineRect) Right() float32  { return r.X + r.W }
func (r LineRect) Bottom() float32 { return r.Y + r.H }
func (r LineRect) CenterX() float32 {
	return r.X + r.W/2
}
func (r LineRect) Contains(x, y float32) bool {
	return x >= r.X && x <= r.X+r.W && y >= r.Y && y <= r.Y+r.H
}
func (r LineRect) Inset(dx, dy float32) LineRect {
	return LineRect{X: r.X + dx, Y: r.Y + dy, W: max(0, r.W-2*dx), H: max(0, r.H-2*dy)}
}
func (r LineRect) Expand(pad float32) LineRect {
	return LineRect{X: r.X - pad, Y: r.Y - pad, W: r.W + 2*pad, H: r.H + 2*pad}
}

type LineLayoutResult struct {
	Placements        []TilePlacement
	CenterWidth       float32
	SideWidth         float32 // 单侧可用宽（左右对称）
	LeftOverflow      int
	RightOverflow     int
	HasKnot           bool
	KnotX             float32
	KnotY             float32
	WindowWidth       float32 // 内容包围盒宽
	WindowHeight      float32 // 面板总高（保证挂绳弧垂 + 最高卡 + 底部复制胶囊不裁切）
	WindowX           float32 // 内容包围盒左沿（屏幕相对）
	MaxLineWidth      float32
	OverflowScrollMax float32 // 可横向滚动的最大距离（无溢出时为 0）
}

type measuredSideItem struct {
	key     string
	uid     string
	style   TileStyle
	cardW   float32
	cardH   float32
	photoW  float32
	photoH  float32
	falling bool
}

func measureSideItem(it LineItemInput, keyPrefix string) measuredSideItem {
	imgW, imgH := it.ImgW, it.ImgH
	if it.IsNote && (imgW <= 0 || imgH <= 0) {
		// Tendedero NoteSheet 典型宽高比（136 × 96）。
		imgW, imgH = 136, 96
	}
	cw, ch, pw, ph := FitPhotoCardSize(imgW, imgH, it.Style.Size)
	return measuredSideItem{
		key: keyPrefix + it.UID, uid: it.UID, style: it.Style,
		cardW: cw, cardH: ch, photoW: pw, photoH: ph, falling: it.Falling,
	}
}

// LayoutNotchLine Tendedero 形态三区中轴锚定纯布局。
func LayoutNotchLine(in LineLayoutInput) LineLayoutResult {
	screenW := in.ScreenW
	if screenW <= 0 {
		screenW = 1440
	}
	maxLineW := screenW - LineScreenMargin
	if maxLineW < 200 {
		maxLineW = 200
	}

	// --- 中轴区：最多 6 个；极窄屏按序收进 maxLineW（至少保留第一个） ---
	entries := in.Entries
	if len(entries) > LineMaxCenterEntries {
		entries = entries[:LineMaxCenterEntries]
	}
	type centerTile struct {
		key   string
		style TileStyle
		w, h  float32
	}
	var centers []centerTile
	centerW := float32(0)
	for _, e := range entries {
		w, h := e.Style.Size.EntryWidth(), e.Style.Size.EntryHeight()
		need := w
		if len(centers) > 0 {
			need += LineGap
		}
		if len(centers) > 0 && centerW+need > maxLineW {
			break
		}
		centers = append(centers, centerTile{key: e.Key, style: e.Style, w: w, h: h})
		centerW += need
	}
	centerX := (screenW - centerW) / 2
	centerRight := centerX + centerW

	// 中轴为空时，左右两区以屏幕中点对称展开（纯 Tendedero 排布）。
	var sideW float32
	if len(centers) == 0 {
		sideW = (maxLineW - LineDividerGap) / 2
	} else {
		sideW = (maxLineW - centerW - LineDividerGap*2) / 2
	}
	if sideW < LineOverflowTileW {
		sideW = 0
	}

	// --- 左区 Pin（顺序即偏好顺序，首项最靠近中轴，向左排） ---
	pinSet := make(map[string]bool, len(in.Pins))
	var pinItems []measuredSideItem
	for _, p := range in.Pins {
		if p.UID == "" || (!p.Falling && in.Dismissed[p.UID]) || pinSet[p.UID] {
			continue
		}
		pinSet[p.UID] = true
		pinItems = append(pinItems, measureSideItem(p, "pin:"))
	}
	leftPlaced, leftOverflow := fitSideItems(pinItems, sideW)

	// --- 右区最新流：过滤已清空/已移出/已 Pin，截断 30 ---
	var flowItems []measuredSideItem
	for _, r := range in.Recent {
		if len(flowItems) >= LineMaxFlowItems {
			break
		}
		if r.UID == "" || (!r.Falling && in.Dismissed[r.UID]) || pinSet[r.UID] {
			continue
		}
		if !r.Falling && in.ClearedAtNano > 0 && r.CreatedAtNano <= in.ClearedAtNano {
			continue
		}
		flowItems = append(flowItems, measureSideItem(r, "flow:"))
	}
	rightPlaced, rightOverflow := fitSideItems(flowItems, sideW)

	// --- 按顺绳弧度落位 ---
	var placements []TilePlacement
	maxBottom := float32(0)

	placeOnRope := func(pl TilePlacement) {
		cx := pl.Rect.X + pl.Rect.W/2
		ry := LineRopeY(cx, screenW)
		if pl.Kind == LineTileOverflow {
			pl.ClipX = cx - LineClipW/2
			pl.ClipY = ry - LinePinAbove
			pl.Rect.Y = ry + 10
		} else {
			pl.ClipX = cx - LineClipW/2
			pl.ClipY = ry - LinePinAbove
			pl.Rect.Y = pl.ClipY + LineCardOffsetBelowTop
			pl.TiltDeg = DeterministicCardTilt(pl.Key)
		}
		placements = append(placements, pl)
		if b := pl.Rect.Bottom(); b > maxBottom {
			maxBottom = b
		}
	}

	// 左区（Pin）
	leftAnchor := centerX - LineDividerGap
	if len(centers) == 0 {
		leftAnchor = screenW/2 - LineDividerGap/2
	}
	cursor := leftAnchor
	for _, it := range leftPlaced {
		x := cursor - it.cardW
		placeOnRope(TilePlacement{
			Key: it.key, Zone: LineZonePin, Kind: LineTilePin, UID: it.uid,
			Rect:   LineRect{X: x, W: it.cardW, H: it.cardH},
			PhotoW: it.photoW, PhotoH: it.photoH, Falling: it.falling, Style: it.style,
		})
		cursor = x - LineGap
	}
	if leftOverflow > 0 && sideW > 0 {
		x := cursor - LineOverflowTileW
		placeOnRope(TilePlacement{
			Key: "overflow-left", Zone: LineZoneOverflow, Kind: LineTileOverflow, OverflowCount: leftOverflow,
			Rect:  LineRect{X: x, W: LineOverflowTileW, H: LineOverflowTileH},
			Style: TileStyle{Size: TileSizeS, Skin: TileSkinCapsule},
		})
	}

	// 中轴区（常驻入口）
	x := centerX
	for _, ct := range centers {
		placeOnRope(TilePlacement{
			Key: ct.key, Zone: LineZoneCenter, Kind: LineTileEntry, EntryKey: ct.key,
			Rect:   LineRect{X: x, W: ct.w, H: ct.h},
			PhotoW: ct.w - LineFrameInset*2, PhotoH: ct.h - LineFrameInset*2,
			Style: ct.style,
		})
		x += ct.w + LineGap
	}

	// 右区（最新流）：支持横向滚动偏移（仅在有溢出且传入 ScrollX 时滑动，确保默认 0 时严格对称）。
	rightAnchor := centerRight + LineDividerGap
	if len(centers) == 0 {
		rightAnchor = screenW/2 + LineDividerGap/2
	}
	// 当所有中轴入口关闭且无 Pin 时，右区卡片按 Tendedero 方式水平居中整条线！
	scrollMax := float32(0)
	if len(centers) == 0 && len(pinItems) == 0 && len(flowItems) > 0 {
		totalW := totalSideWidth(flowItems)
		if totalW <= maxLineW {
			rightPlaced = flowItems
			rightOverflow = 0
			rightAnchor = (screenW - totalW) / 2
		} else {
			// 纯右区满屏模式：展开全部卡片并计算横滚范围，最新卡居中靠右对齐。
			rightPlaced, rightOverflow = fitSideItems(flowItems, maxLineW)
			rightAnchor = (screenW - sideWidthOf(rightPlaced, rightOverflow)) / 2
			scrollMax = max(0, totalW-maxLineW)
		}
	} else if rightOverflow > 0 {
		scrollMax = max(0, totalSideWidth(flowItems)-sideW)
	}

	cursor = rightAnchor - max(0, min(scrollMax, in.ScrollX))
	for _, it := range rightPlaced {
		placeOnRope(TilePlacement{
			Key: it.key, Zone: LineZoneFlow, Kind: LineTileFlow, UID: it.uid,
			Rect:   LineRect{X: cursor, W: it.cardW, H: it.cardH},
			PhotoW: it.photoW, PhotoH: it.photoH, Falling: it.falling, Style: it.style,
		})
		cursor += it.cardW + LineGap
	}
	if rightOverflow > 0 && sideW > 0 {
		placeOnRope(TilePlacement{
			Key: "overflow-right", Zone: LineZoneOverflow, Kind: LineTileOverflow, OverflowCount: rightOverflow,
			Rect:  LineRect{X: cursor, W: LineOverflowTileW, H: LineOverflowTileH},
			Style: TileStyle{Size: TileSizeS, Skin: TileSkinCapsule},
		})
	}

	// 绳结（对齐 Tendedero LineView.knotX）：只要有固定项，就在左区 Pin 内侧与中轴/右区交界处系结。
	hasKnot := len(leftPlaced) > 0
	knotX := leftAnchor + LineDividerGap/2
	if len(centers) == 0 {
		knotX = screenW / 2
	}
	knotY := LineRopeY(knotX, screenW) + 0.5

	// --- 内容包围盒与面板总高 ---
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
		windowW = LineMinWindowWidth
		windowX = max(0, screenW/2-windowW/2)
	}
	if windowW > maxLineW {
		windowW = maxLineW
		if windowX < 0 {
			windowX = 0
		}
	}
	minPanelH := TileSizeM.PanelHeight() // 210pt（对齐 Tendedero medium panelHeight）
	windowH := max(minPanelH, maxBottom+LineBottomMargin)

	return LineLayoutResult{
		Placements: placements, CenterWidth: centerW, SideWidth: sideW,
		LeftOverflow: leftOverflow, RightOverflow: rightOverflow,
		HasKnot: hasKnot, KnotX: knotX, KnotY: knotY,
		WindowWidth: windowW, WindowHeight: windowH, WindowX: windowX,
		MaxLineWidth: maxLineW, OverflowScrollMax: scrollMax,
	}
}

func totalSideWidth(items []measuredSideItem) float32 {
	var w float32
	for i, it := range items {
		if i > 0 {
			w += LineGap
		}
		w += it.cardW
	}
	return w
}

func sideWidthOf(placed []measuredSideItem, overflow int) float32 {
	w := totalSideWidth(placed)
	if overflow > 0 {
		if len(placed) > 0 {
			w += LineGap
		}
		w += LineOverflowTileW
	}
	return w
}

// fitSideItems 按“从中轴向外”顺序计算放进 sideW 的张数与溢出数（含溢出卡预留位）。
func fitSideItems(items []measuredSideItem, sideW float32) ([]measuredSideItem, int) {
	if len(items) == 0 || sideW <= 0 {
		return nil, len(items)
	}
	var placed []measuredSideItem
	for _, it := range items {
		candidate := append(append([]measuredSideItem{}, placed...), it)
		if totalSideWidth(candidate) <= sideW {
			placed = candidate
			continue
		}
		break
	}
	overflow := len(items) - len(placed)
	if overflow == 0 {
		return placed, 0
	}
	for len(placed) > 0 && totalSideWidth(placed)+LineGap+LineOverflowTileW > sideW {
		placed = placed[:len(placed)-1]
		overflow++
	}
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
