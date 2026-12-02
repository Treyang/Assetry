package appui

import (
	"testing"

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

	// 1. 中栏紧凑模式：隐藏副标题，搜索框占位文字单行完整可见且位于标题与右侧按钮之间。
	if _, ok := tester.Find("1 项素材"); ok {
		t.Error("860×560 最小窗中栏紧凑模式下应隐藏「N 项素材」副标题以释放搜索框宽度")
	}
	titleRect, ok := tester.Find("全部灵感")
	if !ok {
		t.Fatal("最小窗工具栏未找到视图标题「全部灵感」")
	}
	searchInput, ok := findInputByPlaceholder(tester, "搜索素材或图中文字…")
	if !ok {
		t.Fatal("最小窗工具栏未找到占位文字为「搜索素材或图中文字…」的搜索输入框")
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

	// 3. 常规窗口 1100×720 下保持非紧凑模式，副标题正常展示。
	wideTester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
	wideTester.Frame()
	if _, ok := wideTester.Find("1 项素材"); !ok {
		t.Error("1100×720 常规窗口下应正常显示「1 项素材」副标题")
	}
}
