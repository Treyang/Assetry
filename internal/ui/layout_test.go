package appui

import (
	"fmt"
	"math"
	"testing"
	"time"

	"assetry/internal/core/model"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// TestM4CollapsedNotchWidth 验证 M4 修复：
// 有物理刘海屏保持 160 pt 收起宽度，无刘海屏缩至 84 pt（PillWidth+24），并保持贴顶居中。
func TestM4CollapsedNotchWidth(t *testing.T) {
	if got := collapsedNotchWidth(true); got != 160 {
		t.Fatalf("有物理刘海屏收起宽度应为 160 pt: got=%d", got)
	}
	wantNoNotch := int(PillWidth) + 24
	if wantNoNotch != 84 {
		t.Fatalf("PillWidth+24 期望为 84 pt: got=%d", wantNoNotch)
	}
	if got := collapsedNotchWidth(false); got != 84 {
		t.Fatalf("无物理刘海屏收起宽度应为 84 pt: got=%d", got)
	}

	// 1920×1080 无物理刘海屏：收起态宽度 84 pt，水平居中且 y=0 贴顶，不压状态栏图标。
	noNotchDisplay := mygo.Display{
		Bounds:   mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1080},
		WorkArea: mygo.Rectangle{X: 0, Y: 25, Width: 1920, Height: 1055},
	}
	bNoNotch := notchWindowBoundsForDisplay(NotchCollapsed, noNotchDisplay, false)
	if bNoNotch.Width != 84 || bNoNotch.Height != NotchCollapsedH || bNoNotch.Y != 0 || bNoNotch.X != (1920-84)/2 {
		t.Fatalf("1920×1080 无刘海屏收起态矩形不符: got=%+v", bNoNotch)
	}

	// 1512×982 有物理刘海屏：收起态保持 160 pt 宽度，水平居中且 y=0 贴顶。
	notchDisplay := mygo.Display{
		Bounds:   mygo.Rectangle{X: 0, Y: 0, Width: 1512, Height: 982},
		WorkArea: mygo.Rectangle{X: 0, Y: 38, Width: 1512, Height: 944},
	}
	bNotch := notchWindowBoundsForDisplay(NotchCollapsed, notchDisplay, true)
	if bNotch.Width != 160 || bNotch.Height != NotchCollapsedH || bNotch.Y != 0 || bNotch.X != (1512-160)/2 {
		t.Fatalf("1512×982 有刘海屏收起态矩形不符: got=%+v", bNotch)
	}

	// 展开态不受物理刘海宽度收缩影响，保持 NotchCanvasWidth×NotchCanvasHeight。
	bExpanded := notchWindowBoundsForDisplay(NotchExpanded, noNotchDisplay, false)
	if bExpanded.Width != NotchCanvasWidth || bExpanded.Height != NotchCanvasHeight || bExpanded.Y != 0 {
		t.Fatalf("展开态窗口矩形不符: got=%+v", bExpanded)
	}
}

// TestM6NotchLongStatusHintDoesNotOverlapTopButtons 验证 M6 修复：
// 刘海顶栏出现 60+ 字超长提示文案时，文案自动省略截断，不与右侧「钉 / 主窗 / 切库」按钮重叠，
// 且三个按钮保持单行完整留在刘海面板内。
func TestM6NotchLongStatusHintDoesNotOverlapTopButtons(t *testing.T) {
	ctrl, _ := newUITestController(t)
	ctrl.view.ExpandNotch(ctrl.store)
	longHint := "已从剪贴板收容超长截图文件名并且后台正在排队进行 Apple Vision OCR 识字以及本地索引写入请稍候片刻即可全文搜索"
	if len([]rune(longHint)) < 50 {
		t.Fatalf("测试提示文案长度不足: %d", len([]rune(longHint)))
	}
	ctrl.view.NotchStatusHint = longHint

	tester := ui.NewTester(ctrl.renderNotchView, NotchCanvasWidth, NotchCanvasHeight)
	tester.Frame()

	totalW := NotchExpandedWidth + NotchEarRadius*2
	panelLeft := (float32(NotchCanvasWidth) - totalW) / 2
	panelRight := panelLeft + totalW
	innerLeft := panelLeft + NotchEarRadius
	innerRight := panelRight - NotchEarRadius

	pinRect, ok := tester.Find("钉")
	if !ok {
		t.Fatal("展开刘海顶栏未找到「钉」按钮")
	}
	mainRect, ok := tester.Find("主窗")
	if !ok {
		t.Fatal("展开刘海顶栏未找到「主窗」按钮")
	}
	libRect, ok := tester.Find("切库")
	if !ok {
		t.Fatal("展开刘海顶栏未找到「切库」按钮")
	}

	buttons := []struct {
		name string
		rect ui.Rect
	}{
		{"钉", pinRect},
		{"主窗", mainRect},
		{"切库", libRect},
	}
	for _, b := range buttons {
		if b.rect.W <= 0 || b.rect.H <= 0 || b.rect.H > 24 {
			t.Errorf("刘海右上按钮 %q 尺寸或单行高度异常: rect=%+v", b.name, b.rect)
		}
		if b.rect.X < innerLeft || b.rect.X+b.rect.W > innerRight {
			t.Errorf("刘海右上按钮 %q 超出刘海面板内边距范围 [%.1f, %.1f]: rect=%+v", b.name, innerLeft, innerRight, b.rect)
		}
		if b.rect.Y < 0 || b.rect.Y+b.rect.H > NotchExpandedHeight {
			t.Errorf("刘海右上按钮 %q 纵向超出刘海面板: rect=%+v", b.name, b.rect)
		}
	}

	if pinRect.X+pinRect.W > mainRect.X || mainRect.X+mainRect.W > libRect.X {
		t.Errorf("刘海右上三个按钮发生横向重叠: pin=%+v main=%+v lib=%+v", pinRect, mainRect, libRect)
	}

	hintRect, ok := tester.Find(longHint)
	if !ok {
		t.Fatalf("未找到刘海状态提示文案节点: %q", longHint)
	}
	if hintRect.X+hintRect.W > pinRect.X {
		t.Errorf("超长状态提示压住「钉」按钮: hint=%+v pin=%+v", hintRect, pinRect)
	}
	t.Logf("M6 实测矩形: hint=%+v pin=%+v main=%+v lib=%+v panel=[%.1f,%.1f]",
		hintRect, pinRect, mainRect, libRect, innerLeft, innerRight)

	// 无提示文案时，右侧三按钮依然靠右留在面板内。
	ctrl.view.NotchStatusHint = ""
	tester.Frame()
	libEmptyRect, ok := tester.Find("切库")
	if !ok {
		t.Fatal("清空提示后未找到「切库」按钮")
	}
	if libEmptyRect.X+libEmptyRect.W > innerRight || libEmptyRect.X < innerRight-80 {
		t.Errorf("清空提示后「切库」按钮应仍靠右停驻在面板内: rect=%+v innerRight=%.1f", libEmptyRect, innerRight)
	}
}

func findInputByPlaceholder(tester *ui.Tester, placeholder string) (ui.AccessInfo, bool) {
	for _, info := range tester.AccessAll() {
		if info.Placeholder == placeholder {
			return info, true
		}
	}
	return ui.AccessInfo{}, false
}

func findRectByTextInXRange(tester *ui.Tester, text string, minX, maxX float32) (ui.Rect, bool) {
	for _, info := range tester.AccessAll() {
		if info.Name == text && info.Bounds.X >= minX && info.Bounds.X+info.Bounds.W <= maxX {
			return info.Bounds, true
		}
	}
	return ui.Rect{}, false
}

// TestMinWindow860x560SearchAndInspectorPlaceholdersVisible 验证最小窗口 860×560 下：
//  1. 中栏工具栏进入紧凑模式，搜索框占位文字「搜索素材或图中文字…」完整可见且不与标题/按钮重叠；
//  2. 右侧检查器标签与来源链接占位文字完整可见且不与「添加」按钮重叠。
func TestMinWindow860x560SearchAndInspectorPlaceholdersVisible(t *testing.T) {
	ctrl, libDir := newUITestController(t)
	samplePath := writeInPlaceFile(t, libDir, "notes/min-win-sample.txt", "测试最小窗口布局样本")
	created := ctrl.store.IngestFiles([]string{samplePath}, false)
	if len(created) != 1 {
		t.Fatalf("测试素材入库失败: %+v", created)
	}
	ctrl.view.SelectedItemID = created[0].ID

	tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowMinW, MainWindowMinH)
	tester.Frame()

	canvasLeft := SidebarWidth + 1
	canvasRight := float32(MainWindowMinW) - (InspectorWidth + 10)
	inspLeft := canvasRight
	inspRight := float32(MainWindowMinW) - 10

	// 1. 中栏紧凑模式：不重复显示总数，搜索框占位文字单行完整可见且位于标题与右侧按钮之间。
	if _, ok := tester.Find("找到 1 项"); ok {
		t.Error("未搜索时不应在工具栏显示匹配数量")
	}
	titleRect, ok := findRectByTextInXRange(tester, "素材库", canvasLeft, canvasRight)
	if !ok {
		t.Fatal("最小窗工具栏未找到视图标题「素材库」")
	}
	searchInput, ok := findInputByPlaceholder(tester, "搜索标题、标签或图中文字")
	if !ok {
		t.Fatal("最小窗工具栏未找到占位文字为「搜索标题、标签或图中文字」的搜索输入框")
	}
	searchPhRect := searchInput.Bounds
	pasteRect, ok := tester.Find("贴")
	if !ok {
		t.Fatal("最小窗工具栏未找到「贴」按钮")
	}
	inspToggleRect, ok := tester.Find("◨")
	if !ok {
		t.Fatal("最小窗工具栏未找到检查器切换按钮「◨」")
	}

	if titleRect.X < canvasLeft {
		t.Errorf("最小窗标题溢出到侧栏: title=%+v canvasLeft=%.1f", titleRect, canvasLeft)
	}
	// 10 个中文字符 × 11pt 约 110pt，加上 TextInput 左右内边距需 >= 115pt 才能完整显示不被裁切。
	if searchInput.Offscreen || searchPhRect.W < 115 || searchPhRect.H <= 0 {
		t.Errorf("最小窗搜索框宽度不足导致占位文字可能裁切: offscreen=%v rect=%+v", searchInput.Offscreen, searchPhRect)
	}
	if searchPhRect.X < titleRect.X+titleRect.W {
		t.Errorf("最小窗搜索框与左侧标题重叠: title=%+v search=%+v", titleRect, searchPhRect)
	}
	if searchPhRect.X+searchPhRect.W > pasteRect.X {
		t.Errorf("最小窗搜索框与右侧按钮重叠: search=%+v paste=%+v", searchPhRect, pasteRect)
	}
	if inspToggleRect.X+inspToggleRect.W > canvasRight {
		t.Errorf("最小窗工具栏最右按钮溢出中栏: inspBtn=%+v canvasRight=%.1f", inspToggleRect, canvasRight)
	}

	// 2. 右侧检查器占位文字完整可见，不越界且不与「添加」按钮重叠。
	tagInput, ok := findInputByPlaceholder(tester, "添加标签后回车…")
	if !ok {
		t.Fatal("最小窗检查器未找到标签输入框「添加标签后回车…」")
	}
	tagPhRect := tagInput.Bounds
	tagAddRect, ok := tester.Find("添加")
	if !ok {
		t.Fatal("最小窗检查器未找到「添加」按钮")
	}
	urlInput, ok := findInputByPlaceholder(tester, "可选，贴入来源网址…")
	if !ok {
		t.Fatal("最小窗检查器未找到来源链接输入框「可选，贴入来源网址…」")
	}
	urlPhRect := urlInput.Bounds

	if tagInput.Offscreen || tagPhRect.W < 120 || tagPhRect.H <= 0 {
		t.Errorf("最小窗检查器标签输入框宽度不足: offscreen=%v rect=%+v", tagInput.Offscreen, tagPhRect)
	}
	if urlInput.Offscreen || urlPhRect.W < 160 || urlPhRect.H <= 0 {
		t.Errorf("最小窗检查器来源链接输入框宽度不足: offscreen=%v rect=%+v", urlInput.Offscreen, urlPhRect)
	}
	for _, chk := range []struct {
		name string
		rect ui.Rect
	}{
		{"标签输入框", tagPhRect},
		{"添加按钮", tagAddRect},
		{"来源链接输入框", urlPhRect},
	} {
		if chk.rect.X < inspLeft || chk.rect.X+chk.rect.W > inspRight {
			t.Errorf("最小窗检查器 %q 超出检查器边界 [%.1f, %.1f]: rect=%+v", chk.name, inspLeft, inspRight, chk.rect)
		}
	}
	if tagPhRect.X+tagPhRect.W > tagAddRect.X {
		t.Errorf("最小窗检查器标签输入框与「添加」按钮重叠: tagPh=%+v add=%+v", tagPhRect, tagAddRect)
	}

	t.Logf("860×560 实测: title=%+v searchIn=%+v paste=%+v inspBtn=%+v tagIn=%+v tagAdd=%+v urlIn=%+v",
		titleRect, searchPhRect, pasteRect, inspToggleRect, tagPhRect, tagAddRect, urlPhRect)

	// 3. 常规窗口 1100×720 下：未搜索时不与左栏重复显示总数；输入搜索词后展示匹配数。
	wideTester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
	wideTester.Frame()
	if _, ok := wideTester.Find("找到 1 项"); ok {
		t.Error("未输入搜索词时工具栏不应重复显示条数")
	}
	ctrl.view.SearchQuery = "最小窗口"
	wideTester.Frame()
	if _, ok := wideTester.Find("找到 1 项"); !ok {
		t.Error("1100×720 常规窗口输入搜索词后应显示匹配数量「找到 1 项」")
	}
}

// TestMasonryLayoutSmoothTransitionNoJump 验证瀑布流连续自适应、滞回防抖、精确零重叠排布与切列平滑过渡：
//  1. 同列数内 availW 递增时 colW 严格等于 naturalW，铺满中栏且实时递增；
//  2. 全宽度扫描 [350, 2000] 列数单调不减、单卡宽稳居 [168, 260]，默认 1100 宽为 3 列，大屏扩展至 >=5 列；
//  3. 滞回防抖：在切列边界 ±1px 来回扫 20 次，列数仅切换 1 次；
//  4. layoutMasonry 产出零重叠矩形且总高严格等于最底端卡片底边；
//  5. ui.Tester.Advance 验证切列动画在首帧平滑推进，400ms 后收敛且静置不空转。
func TestMasonryLayoutSmoothTransitionNoJump(t *testing.T) {
	// 1. 默认 1100 宽三栏全开时 availW = 1100 - 201 - 306 - 36 = 557 pt，应稳为 3 列且铺满。
	defCols, defW := planMasonryColumns(557, 0)
	wantDefW := (557 - float32(defCols-1)*masonryColGap) / float32(defCols)
	if defCols != 3 || defW < masonryMinCardW || defW > masonryMaxCardW || math.Abs(float64(defW-wantDefW)) > 0.01 {
		t.Fatalf("默认 1100 宽应为 3 列且铺满 [%.0f,%.0f]: cols=%d w=%.2f want=%.2f",
			masonryMinCardW, masonryMaxCardW, defCols, defW, wantDefW)
	}

	// 同列数拖拽：availW 从 560 增至 700，保持 3 列且 colW 严格等于 naturalW 单调递增。
	prevSameW := float32(0)
	for w := 560; w <= 700; w += 10 {
		cols, colW := planMasonryColumns(float32(w), 3)
		want := (float32(w) - 2*masonryColGap) / 3
		if cols != 3 {
			t.Fatalf("同列数区间 availW=%d 不应切列: got=%d", w, cols)
		}
		if math.Abs(float64(colW-want)) > 0.01 {
			t.Fatalf("availW=%d 单卡宽应严格铺满 naturalW=%.2f: got=%.2f", w, want, colW)
		}
		if colW <= prevSameW {
			t.Fatalf("同列数增宽时单卡宽应严格递增: prev=%.2f cur=%.2f", prevSameW, colW)
		}
		prevSameW = colW
	}

	// 2. 全宽度扫描：列数单调不减，单卡宽始终落在 [168, 260]，大屏自然扩至 >=5 列。
	prevCols, _ := planMasonryColumns(350, 0)
	cutW := 0
	cutFromCols := 0
	for w := 351; w <= 2000; w++ {
		cols, cardW := planMasonryColumns(float32(w), prevCols)
		if cols < prevCols {
			t.Fatalf("availW=%d 时列数不应回退: prev=%d cur=%d", w, prevCols, cols)
		}
		if cardW < masonryMinCardW-0.01 || cardW > masonryMaxCardW+0.01 {
			t.Fatalf("availW=%d 时单卡宽应处于 [%.0f,%.0f]: got=%.2f (cols=%d)",
				w, masonryMinCardW, masonryMaxCardW, cardW, cols)
		}
		if cutW == 0 && prevCols == 3 && cols == 4 {
			cutW = w
			cutFromCols = prevCols
		}
		prevCols = cols
	}
	if wideCols, wideW := planMasonryColumns(1200, 0); wideCols < 5 || wideW < masonryMinCardW || wideW > masonryMaxCardW {
		t.Fatalf("大屏 availW=1200 应自然扩展到 >=5 列且单卡受控: cols=%d w=%.1f", wideCols, wideW)
	}

	// 3. 滞回防抖：在 3->4 切列边界 cutW 的 ±1px 来回扫 20 次，列数只切 1 次（绝不反复横跳）。
	if cutW == 0 {
		t.Fatal("未找到 3->4 切列边界")
	}
	curCols := cutFromCols
	switches := 0
	for i := 0; i < 20; i++ {
		w := float32(cutW)
		if i%2 == 1 {
			w = float32(cutW - 1)
		}
		nextCols, _ := planMasonryColumns(w, curCols)
		if nextCols != curCols {
			switches++
			curCols = nextCols
		}
	}
	if switches != 1 {
		t.Fatalf("切列边界 cutW=%d ±1px 来回扫 20 次应仅切换 1 次（滞回防抖）: got=%d", cutW, switches)
	}

	// 4. layoutMasonry 精确零重叠与总高校验。
	ratios := []float64{0.65, 1.0, 1.45, 0.8, 1.75, 1.2, 0.7, 1.33, 0.9, 1.6, 1.1, 0.75}
	groups := make([]model.ItemGroup, len(ratios))
	for i, r := range ratios {
		it := model.AssetItem{
			ID:          fmt.Sprintf("m-%d", i),
			Title:       fmt.Sprintf("卡片-%d", i),
			Kind:        model.AssetKindImage,
			AspectRatio: r,
		}
		groups[i] = model.ItemGroup{Key: it.ID, Cover: it, Members: []model.AssetItem{it}}
	}
	placements, totalH := layoutMasonry(groups, 3, defW)
	if len(placements) != len(groups) {
		t.Fatalf("layoutMasonry 产出数量不符: got=%d want=%d", len(placements), len(groups))
	}
	var maxBottom float32
	for i, a := range placements {
		if a.X < -0.01 || a.X+a.W > 557+0.5 || a.Y < 0 {
			t.Fatalf("卡片 %d 坐标越界: %+v", i, a)
		}
		if b := a.Y + a.TotalH; b > maxBottom {
			maxBottom = b
		}
		for j := i + 1; j < len(placements); j++ {
			b := placements[j]
			overlapX := a.X < b.X+b.W-0.01 && b.X < a.X+a.W-0.01
			overlapY := a.Y < b.Y+b.TotalH-0.01 && b.Y < a.Y+a.TotalH-0.01
			if overlapX && overlapY {
				t.Fatalf("卡片 %d 与 %d 发生重叠: a=%+v b=%+v", i, j, a, b)
			}
		}
	}
	if math.Abs(float64(totalH-maxBottom)) > 0.01 {
		t.Fatalf("画廊总高应等于最底端卡片底边: totalH=%.2f maxBottom=%.2f", totalH, maxBottom)
	}

	// 5. ui.Tester.Advance 验证切列动画：首帧平滑过渡，400ms 后完全收敛且静置不空转。
	ctrl, _ := newUITestController(t)
	for i := 1; i <= 6; i++ {
		ctrl.store.IngestTextOrURL(fmt.Sprintf("动画卡片-%d", i), false)
	}
	tester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
	tester.Frame()
	if ctrl.masonryCols != 3 {
		t.Fatalf("1100 宽初始应为 3 列: got=%d", ctrl.masonryCols)
	}
	beforeRect, ok := tester.Find("动画卡片-1")
	if !ok {
		t.Fatal("初始帧未找到「动画卡片-1」")
	}

	// 拉宽至 1450 pt（availW = 907 pt）触发 3 -> 4 列平滑重排
	tester.SetSize(1450, MainWindowHeight)
	tester.Frame()
	if ctrl.masonryCols < 4 {
		t.Fatalf("拉宽至 1450 pt 应切到 >=4 列: got=%d", ctrl.masonryCols)
	}
	tester.Advance(60 * time.Millisecond)
	midRect, ok := tester.Find("动画卡片-1")
	if !ok {
		t.Fatal("动画推进中间帧未找到「动画卡片-1」")
	}

	// 推进 400ms 超过 350ms 动画窗口：应收敛到位且停止续帧（零空转）
	tester.Advance(400 * time.Millisecond)
	tester.Frame()
	finalRect, ok := tester.Find("动画卡片-1")
	if !ok {
		t.Fatal("动画收敛后未找到「动画卡片-1」")
	}
	if math.Abs(float64(midRect.X-beforeRect.X)) < 0.5 || math.Abs(float64(midRect.X-finalRect.X)) < 0.5 {
		t.Fatalf("60ms 中间帧应处于平滑补间过程（介于起点与终点之间）: before=%.2f mid=%.2f final=%.2f",
			beforeRect.X, midRect.X, finalRect.X)
	}
	if tester.FramePending() {
		t.Fatal("切列动画收敛 400ms 后不应继续请求续帧（零空转）")
	}
	t.Logf("切列动画实测: cols=%d before=%+v mid=%+v final=%+v", ctrl.masonryCols, beforeRect, midRect, finalRect)
}
