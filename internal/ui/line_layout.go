package appui

import (
	"hash/fnv"
	"math"
)

const (
	LineRopeTop, LinePinAbove, LineClipW, LineClipH, LineClipOverlap, LineCardOffsetBelowTop float32 = 10, 9.5, 9, 26, 12, 14
	LineFrameRadius, LineFrameInset, LineGap, LineDividerGap, LineBottomMargin               float32 = 16, 4, 20, 30, 56
	LineScreenMargin, LineOverflowTileW, LineOverflowTileH, LineMinWindowWidth               float32 = 48, 52, 34, 240
	LineMaxCenterEntries, LineMaxFlowItems                                                           = 6, 30
)

type LineZone string
type LineTileKind string

const (
	LineZonePin, LineZoneCenter, LineZoneFlow, LineZoneOverflow LineZone     = "pin", "center", "flow", "overflow"
	LineTileEntry, LineTilePin, LineTileFlow, LineTileOverflow  LineTileKind = "entry", "pin", "flow", "overflow"
)

type LineEntryInput struct {
	Key   string
	Style TileStyle
}
type LineItemInput struct {
	UID             string
	Style           TileStyle
	CreatedAtNano   int64
	ImgW, ImgH      float32
	IsNote, Falling bool
}
type LineLayoutInput struct {
	ScreenW, ScrollX float32
	Entries          []LineEntryInput
	Pins, Recent     []LineItemInput
	ClearedAtNano    int64
	Dismissed        map[string]bool
	// FlowSides 记录流动截图已锁定的侧别（"left" / "right"），删除单张后其余保持原侧顺位补齐。
	FlowSides map[string]string
}
type TilePlacement struct {
	Key, EntryKey, UID                    string
	Zone                                  LineZone
	Kind                                  LineTileKind
	Rect                                  LineRect
	ClipX, ClipY, PhotoW, PhotoH, TiltDeg float32
	Falling                               bool
	Style                                 TileStyle
	OverflowCount                         int
}
type LineRect struct{ X, Y, W, H float32 }
type LineLayoutResult struct {
	Placements                                                                                                []TilePlacement
	CenterWidth, SideWidth, KnotX, KnotY, WindowWidth, WindowHeight, WindowX, MaxLineWidth, OverflowScrollMax float32
	LeftOverflow, RightOverflow                                                                               int
	HasKnot                                                                                                   bool
	// AssignedFlowSides 返回本次已放置流动截图对应的侧别，供调用方留存以稳定后续删除排位。
	AssignedFlowSides map[string]string
}
type measuredSideItem struct {
	key, uid                     string
	style                        TileStyle
	cardW, cardH, photoW, photoH float32
	falling                      bool
}

func (r LineRect) Right() float32   { return r.X + r.W }
func (r LineRect) Bottom() float32  { return r.Y + r.H }
func (r LineRect) CenterX() float32 { return r.X + r.W/2 }
func (r LineRect) Contains(x, y float32) bool {
	return x >= r.X && x <= r.X+r.W && y >= r.Y && y <= r.Y+r.H
}
func (r LineRect) Inset(dx, dy float32) LineRect {
	return LineRect{r.X + dx, r.Y + dy, max(0, r.W-2*dx), max(0, r.H-2*dy)}
}
func (r LineRect) Expand(pad float32) LineRect {
	return LineRect{r.X - pad, r.Y - pad, r.W + 2*pad, r.H + 2*pad}
}
func LineRopeSag(width float32) float32 {
	return pick(width <= 0, float32(0), min(float32(30), width*0.018))
}
func LineRopeY(x, width float32) float32 {
	if width <= 0 {
		return LineRopeTop
	}
	f := x / width
	return LineRopeTop + 4*LineRopeSag(width)*f*(1-f)
}
func FitPhotoCardSize(imgW, imgH float32, size TileSize) (cardW, cardH, photoW, photoH float32) {
	if maxW, maxH := size.SlotWidth()-14, size.PhotoMaxHeight(); imgW <= 0 || imgH <= 0 {
		photoW, photoH = maxW, float32(math.Round(float64(maxH)*0.90))
	} else {
		scale, minSide := min(maxW/imgW, maxH/imgH), float32(math.Round(float64(42*size.Scale())))
		photoW, photoH = max(minSide, float32(math.Round(float64(imgW*scale)))), max(minSide, float32(math.Round(float64(imgH*scale))))
	}
	return photoW + LineFrameInset*2, photoH + LineFrameInset*2, photoW, photoH
}
func DeterministicCardTilt(key string) float32 {
	if key == "" {
		return 0
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	deg := (float64(h.Sum32()%10001)/10000.0*2.0 - 1.0) * 2.5
	when(math.Abs(deg) < 0.35, func() { deg = pick(deg < 0, -0.55, 0.55) })
	return float32(math.Round(deg*100) / 100)
}
func measureSideItem(it LineItemInput, prefix string) measuredSideItem {
	iw, ih := it.ImgW, it.ImgH
	when(it.IsNote && (iw <= 0 || ih <= 0), func() { iw, ih = 136, 96 })
	cw, ch, pw, ph := FitPhotoCardSize(iw, ih, it.Style.Size)
	return measuredSideItem{prefix + it.UID, it.UID, it.Style, cw, ch, pw, ph, it.Falling}
}
func LayoutNotchLine(in LineLayoutInput) LineLayoutResult {
	screenW := posOr(in.ScreenW, float32(1440))
	maxLineW := max(float32(200), screenW-LineScreenMargin)
	entries := in.Entries[:min(len(in.Entries), LineMaxCenterEntries)]
	type centerTile struct {
		key   string
		style TileStyle
		w, h  float32
	}
	var centers []centerTile
	var centerW float32
	for _, e := range entries {
		w, h := e.Style.Size.EntryWidth(), e.Style.Size.EntryHeight()
		need := w + pick(len(centers) > 0, LineGap, float32(0))
		if len(centers) > 0 && centerW+need > maxLineW {
			break
		}
		centers, centerW = append(centers, centerTile{e.Key, e.Style, w, h}), centerW+need
	}
	centerX, centerRight := (screenW-centerW)/2, (screenW+centerW)/2
	sideW := pick(len(centers) == 0, (maxLineW-LineDividerGap)/2, (maxLineW-centerW-LineDividerGap*2)/2)
	sideW = pick(sideW < LineOverflowTileW, float32(0), sideW)
	pinSet := make(map[string]bool, len(in.Pins))
	var pinItems, flowItems []measuredSideItem
	for _, p := range in.Pins {
		if p.UID != "" && (p.Falling || !in.Dismissed[p.UID]) && !pinSet[p.UID] {
			pinSet[p.UID] = true
			pinItems = append(pinItems, measureSideItem(p, "pin:"))
		}
	}
	leftPins, leftOverflow := fitSideItems(pinItems, sideW)
	for _, r := range in.Recent {
		if len(flowItems) >= LineMaxFlowItems {
			break
		}
		if r.UID == "" || (!r.Falling && in.Dismissed[r.UID]) || pinSet[r.UID] || (!r.Falling && in.ClearedAtNano > 0 && r.CreatedAtNano <= in.ClearedAtNano) {
			continue
		}
		flowItems = append(flowItems, measureSideItem(r, "flow:"))
	}
	var leftFlow, rightPlaced []measuredSideItem
	var rightOverflow int
	var assignedFlowSides map[string]string
	rightAnchor, scrollMax := pick(len(centers) == 0, screenW/2+LineDividerGap/2, centerRight+LineDividerGap), float32(0)
	if len(centers) == 0 && len(pinItems) == 0 && len(flowItems) > 0 {
		if totalW := totalSideWidth(flowItems); totalW <= maxLineW {
			rightPlaced, rightOverflow, rightAnchor = flowItems, 0, (screenW-totalW)/2
		} else {
			rightPlaced, rightOverflow = fitSideItems(flowItems, maxLineW)
			rightAnchor, scrollMax = (screenW-sideWidthOf(rightPlaced, rightOverflow))/2, max(0, totalW-maxLineW)
		}
		assignedFlowSides = make(map[string]string, len(rightPlaced))
		for _, it := range rightPlaced {
			assignedFlowSides[it.uid] = "right"
		}
	} else {
		leftFlow, rightPlaced, rightOverflow, assignedFlowSides = balanceFlowItems(flowItems, leftPins, leftOverflow, sideW, in.FlowSides)
		if rightOverflow > 0 {
			rightAll := append(append([]measuredSideItem{}, rightPlaced...), flowItems[len(leftFlow)+len(rightPlaced):]...)
			scrollMax = max(0, totalSideWidth(rightAll)-sideW)
		}
	}
	var (
		placements []TilePlacement
		maxBottom  float32
	)
	placeOnRope := func(pl TilePlacement) {
		cx := pl.Rect.X + pl.Rect.W/2
		ry := LineRopeY(cx, screenW)
		pl.ClipX, pl.ClipY = cx-LineClipW/2, ry-LinePinAbove
		if pl.Kind == LineTileOverflow {
			pl.Rect.Y = ry + 10
		} else {
			pl.Rect.Y, pl.TiltDeg = pl.ClipY+LineCardOffsetBelowTop, DeterministicCardTilt(pl.Key)
		}
		placements, maxBottom = append(placements, pl), max(maxBottom, pl.Rect.Bottom())
	}
	leftAnchor := pick(len(centers) == 0, screenW/2-LineDividerGap/2, centerX-LineDividerGap)
	cursor := leftAnchor
	for _, it := range leftPins {
		x := cursor - it.cardW
		placeOnRope(TilePlacement{Key: it.key, Zone: LineZonePin, Kind: LineTilePin, UID: it.uid, Rect: LineRect{X: x, W: it.cardW, H: it.cardH}, PhotoW: it.photoW, PhotoH: it.photoH, Falling: it.falling, Style: it.style})
		cursor = x - LineGap
	}
	for _, it := range leftFlow {
		x := cursor - it.cardW
		placeOnRope(TilePlacement{Key: it.key, Zone: LineZoneFlow, Kind: LineTileFlow, UID: it.uid, Rect: LineRect{X: x, W: it.cardW, H: it.cardH}, PhotoW: it.photoW, PhotoH: it.photoH, Falling: it.falling, Style: it.style})
		cursor = x - LineGap
	}
	when(leftOverflow > 0 && sideW > 0, func() {
		placeOnRope(TilePlacement{Key: "overflow-left", Zone: LineZoneOverflow, Kind: LineTileOverflow, OverflowCount: leftOverflow, Rect: LineRect{X: cursor - LineOverflowTileW, W: LineOverflowTileW, H: LineOverflowTileH}, Style: TileStyle{Size: TileSizeS, Skin: TileSkinCapsule}})
	})
	x := centerX
	for _, ct := range centers {
		placeOnRope(TilePlacement{Key: ct.key, Zone: LineZoneCenter, Kind: LineTileEntry, EntryKey: ct.key, Rect: LineRect{X: x, W: ct.w, H: ct.h}, PhotoW: ct.w - LineFrameInset*2, PhotoH: ct.h - LineFrameInset*2, Style: ct.style})
		x += ct.w + LineGap
	}
	cursor = rightAnchor - clampOrd(in.ScrollX, 0, scrollMax)
	for _, it := range rightPlaced {
		placeOnRope(TilePlacement{Key: it.key, Zone: LineZoneFlow, Kind: LineTileFlow, UID: it.uid, Rect: LineRect{X: cursor, W: it.cardW, H: it.cardH}, PhotoW: it.photoW, PhotoH: it.photoH, Falling: it.falling, Style: it.style})
		cursor += it.cardW + LineGap
	}
	when(rightOverflow > 0 && sideW > 0, func() {
		placeOnRope(TilePlacement{Key: "overflow-right", Zone: LineZoneOverflow, Kind: LineTileOverflow, OverflowCount: rightOverflow, Rect: LineRect{X: cursor, W: LineOverflowTileW, H: LineOverflowTileH}, Style: TileStyle{Size: TileSizeS, Skin: TileSkinCapsule}})
	})
	knotX := pick(len(centers) == 0, screenW/2, leftAnchor+LineDividerGap/2)
	windowX, windowW := centerX, centerW
	if len(placements) > 0 {
		l, r := placements[0].Rect.X, placements[0].Rect.Right()
		for _, pl := range placements[1:] {
			l, r = min(l, pl.Rect.X), max(r, pl.Rect.Right())
		}
		windowX, windowW = l, r-l
	} else if windowW < LineMinWindowWidth {
		windowW, windowX = LineMinWindowWidth, max(0, screenW/2-LineMinWindowWidth/2)
	}
	when(windowW > maxLineW, func() { windowW, windowX = maxLineW, max(0, windowX) })
	return LineLayoutResult{Placements: placements, CenterWidth: centerW, SideWidth: sideW, LeftOverflow: leftOverflow, RightOverflow: rightOverflow, HasKnot: len(leftPins) > 0, KnotX: knotX, KnotY: LineRopeY(knotX, screenW) + 0.5, WindowWidth: windowW, WindowHeight: max(TileSizeM.PanelHeight(), maxBottom+LineBottomMargin), WindowX: windowX, MaxLineWidth: maxLineW, OverflowScrollMax: scrollMax, AssignedFlowSides: assignedFlowSides}
}
func appendSideWidth(curW float32, hasAny bool, cardW float32) float32 {
	if hasAny {
		return curW + LineGap + cardW
	}
	return cardW
}
func distributeFlow(items []measuredSideItem, leftBaseW float32, leftBaseHas bool, leftBudget, rightBudget float32, flowSides map[string]string) (leftFlow, rightFlow []measuredSideItem, placed int, assigned map[string]string) {
	// 预累计已有侧别条目的总宽，让新截图在保持旧截图原侧的前提下自动补齐较短一侧。
	estL, estLHas := leftBaseW, leftBaseHas
	var estR float32
	estRHas := false
	for _, it := range items {
		switch flowSides[it.uid] {
		case "left":
			if next := appendSideWidth(estL, estLHas, it.cardW); leftBudget > 0 && next <= leftBudget {
				estL, estLHas = next, true
			}
		case "right":
			if next := appendSideWidth(estR, estRHas, it.cardW); rightBudget > 0 && next <= rightBudget {
				estR, estRHas = next, true
			}
		}
	}
	leftW, leftHas := leftBaseW, leftBaseHas
	var rightW float32
	rightHas := false
	assigned = make(map[string]string, len(items))
	for _, it := range items {
		nextL := appendSideWidth(leftW, leftHas, it.cardW)
		nextR := appendSideWidth(rightW, rightHas, it.cardW)
		fitL := leftBudget > 0 && nextL <= leftBudget
		fitR := rightBudget > 0 && nextR <= rightBudget
		if !fitL && !fitR {
			break
		}
		// 已有侧别记录且该侧仍可容纳时保持原侧顺位补齐；新条目或超容时按预计宽度均衡落位。
		prev := flowSides[it.uid]
		var chooseLeft bool
		isSticky := false
		switch {
		case prev == "left" && fitL:
			chooseLeft, isSticky = true, true
		case prev == "right" && fitR:
			chooseLeft, isSticky = false, true
		default:
			chooseLeft = (fitL && !fitR) || (fitL && fitR && estL < estR)
		}
		if chooseLeft {
			leftFlow = append(leftFlow, it)
			leftW, leftHas = nextL, true
			if !isSticky {
				estL, estLHas = appendSideWidth(estL, estLHas, it.cardW), true
			}
			assigned[it.uid] = "left"
		} else {
			rightFlow = append(rightFlow, it)
			rightW, rightHas = nextR, true
			if !isSticky {
				estR, estRHas = appendSideWidth(estR, estRHas, it.cardW), true
			}
			assigned[it.uid] = "right"
		}
		placed++
	}
	return leftFlow, rightFlow, placed, assigned
}
func balanceFlowItems(flowItems, leftPins []measuredSideItem, leftPinOverflow int, sideW float32, flowSides map[string]string) (leftFlow, rightFlow []measuredSideItem, rightOverflow int, assigned map[string]string) {
	if len(flowItems) == 0 || sideW <= 0 {
		return nil, nil, len(flowItems), nil
	}
	leftBaseW, leftBaseHas := totalSideWidth(leftPins), len(leftPins) > 0
	leftBudget := pick(leftPinOverflow == 0, sideW, float32(0))
	leftFlow, rightFlow, placed, assigned := distributeFlow(flowItems, leftBaseW, leftBaseHas, leftBudget, sideW, flowSides)
	if placed == len(flowItems) {
		return leftFlow, rightFlow, 0, assigned
	}
	// 超出双侧容量时为右侧 +N 胶囊预留宽度后重排，确保可见卡片严格为最新且无断代。
	rightCapBudget := max(float32(0), sideW-LineGap-LineOverflowTileW)
	leftFlow, rightFlow, placed, assigned = distributeFlow(flowItems, leftBaseW, leftBaseHas, leftBudget, rightCapBudget, flowSides)
	return leftFlow, rightFlow, len(flowItems) - placed, assigned
}
func totalSideWidth(items []measuredSideItem) (w float32) {
	for i, it := range items {
		w += it.cardW + pick(i > 0, LineGap, float32(0))
	}
	return w
}
func sideWidthOf(placed []measuredSideItem, overflow int) float32 {
	return totalSideWidth(placed) + pick(overflow > 0, pick(len(placed) > 0, LineGap, float32(0))+LineOverflowTileW, float32(0))
}
func fitSideItems(items []measuredSideItem, sideW float32) ([]measuredSideItem, int) {
	if len(items) == 0 || sideW <= 0 {
		return nil, len(items)
	}
	var placed []measuredSideItem
	for _, it := range items {
		if totalSideWidth(append(append([]measuredSideItem{}, placed...), it)) <= sideW {
			placed = append(placed, it)
		} else {
			break
		}
	}
	overflow := len(items) - len(placed)
	for overflow > 0 && len(placed) > 0 && totalSideWidth(placed)+LineGap+LineOverflowTileW > sideW {
		placed, overflow = placed[:len(placed)-1], overflow+1
	}
	return placed, overflow
}
func SideUsedWidth(placed []TilePlacement, overflow int) (w float32) {
	n := 0
	for _, pl := range placed {
		if pl.Zone == LineZonePin || pl.Zone == LineZoneFlow {
			w += pl.Rect.W + pick(n > 0, LineGap, float32(0))
			n++
		}
	}
	return w + pick(overflow > 0, pick(n > 0, LineGap, float32(0))+LineOverflowTileW, float32(0))
}
