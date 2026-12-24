package appui

import (
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeTestPNG(t *testing.T, path string, w, h int) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 48, G: 112, B: 204, A: 255})
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create test png: %v", err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatalf("encode test png: %v", err)
	}
}

// 验证需求 1：挂线中心标签左右两侧（左 Pin 区与右 Flow 区）只显示截图/录屏，排除无关文档与非截图资产。
func TestLineOnlyDisplaysScreenshotsOnBothSides(t *testing.T) {
	ctrl, _ := newUITestController(t)
	inbox, ok := ctrl.store.InboxMount()
	if !ok {
		t.Fatal("内置收件箱应可用")
	}
	shotsMount, ok := ctrl.store.ScreenshotsMount()
	if !ok {
		t.Fatal("内置截屏挂载应可用")
	}

	// 1. 普通文档（非截图）
	doc, err := ctrl.store.CreateMountMarkdown(inbox.UID, "", "普通笔记文档", "不应出现在挂线两侧", nil)
	if err != nil {
		t.Fatalf("create doc: %v", err)
	}
	// 2. 收件箱普通图片（无「截图」标签，非截图）
	plainImgPath := filepath.Join(inbox.RootPath, "normal-photo.png")
	writeTestPNG(t, plainImgPath, 400, 300)
	plainItems, err := ctrl.store.RegisterMountFiles(inbox.UID, []string{"normal-photo.png"}, []string{"风景"})
	if err != nil || len(plainItems) != 1 {
		t.Fatalf("register plain img: items=%d err=%v", len(plainItems), err)
	}
	plainImg := plainItems[0]

	// 3. 收件箱带 #截图 标签的图片（应放行）
	taggedImgPath := filepath.Join(inbox.RootPath, "tagged-shot.png")
	writeTestPNG(t, taggedImgPath, 600, 400)
	taggedItems, err := ctrl.store.RegisterMountFiles(inbox.UID, []string{"tagged-shot.png"}, []string{"#截图"})
	if err != nil || len(taggedItems) != 1 {
		t.Fatalf("register tagged shot: items=%d err=%v", len(taggedItems), err)
	}
	taggedShot := taggedItems[0]

	// 4. 内置 screenshots/ 挂载中的两张截图（一张放左区 Pin，一张放右区 Flow）
	shot1Path := filepath.Join(shotsMount.RootPath, "shot-pin.png")
	shot2Path := filepath.Join(shotsMount.RootPath, "shot-flow.png")
	writeTestPNG(t, shot1Path, 800, 500)
	writeTestPNG(t, shot2Path, 640, 480)
	shotItems, err := ctrl.store.RegisterMountFiles(shotsMount.UID, []string{"shot-pin.png", "shot-flow.png"}, nil)
	if err != nil || len(shotItems) != 2 {
		t.Fatalf("register screenshots: items=%d err=%v", len(shotItems), err)
	}
	shotPin, shotFlow := shotItems[0], shotItems[1]

	// 故意把普通文档、普通图片与真截图全部塞进 Pins，验证过滤生效。
	ctrl.prefs.Notch.Line.Pins = []string{doc.UID, plainImg.UID, shotPin.UID}
	ctrl.prefs = normalizePreferences(ctrl.prefs)

	layout := ctrl.buildLineLayout(1440)
	pinUIDs := map[string]bool{}
	flowUIDs := map[string]bool{}
	for _, pl := range layout.Placements {
		switch pl.Kind {
		case LineTilePin:
			pinUIDs[pl.UID] = true
		case LineTileFlow:
			flowUIDs[pl.UID] = true
		}
	}

	if !pinUIDs[shotPin.UID] || len(pinUIDs) != 1 {
		t.Fatalf("左区 Pin 应仅包含截图 shotPin，实际：%v", pinUIDs)
	}
	if !flowUIDs[shotFlow.UID] || !flowUIDs[taggedShot.UID] {
		t.Fatalf("右区 Flow 应包含内置截图与 #截图 条目，实际：%v", flowUIDs)
	}
	if flowUIDs[doc.UID] || flowUIDs[plainImg.UID] || pinUIDs[doc.UID] || pinUIDs[plainImg.UID] {
		t.Fatalf("普通文档和无截图标签的普通图片严禁出现在挂线左右区：pins=%v flow=%v", pinUIDs, flowUIDs)
	}
}

// 验证需求 2：双击截图卡片直接打开放大预览浮窗，支持左右翻页与关闭，且绝不触发主应用窗口。
func TestDoubleClickPreviewOpensLightboxWithoutMainWindow(t *testing.T) {
	ctrl, _ := newUITestController(t)
	shotsMount, ok := ctrl.store.ScreenshotsMount()
	if !ok {
		t.Fatal("内置截屏挂载应可用")
	}
	p1 := filepath.Join(shotsMount.RootPath, "preview-1.png")
	p2 := filepath.Join(shotsMount.RootPath, "preview-2.png")
	writeTestPNG(t, p1, 960, 600)
	writeTestPNG(t, p2, 720, 480)
	items, err := ctrl.store.RegisterMountFiles(shotsMount.UID, []string{"preview-1.png", "preview-2.png"}, nil)
	if err != nil || len(items) != 2 {
		t.Fatalf("register screenshots: items=%d err=%v", len(items), err)
	}

	if !ctrl.openLinePreview(items[0].UID) {
		t.Fatal("openLinePreview 应成功打开预览状态")
	}
	if !ctrl.linePreview.open || ctrl.linePreview.uid != items[0].UID {
		t.Fatalf("预览状态异常：open=%v uid=%q", ctrl.linePreview.open, ctrl.linePreview.uid)
	}
	if ctrl.vueWin != nil {
		t.Fatal("双击放大预览绝不能创建或唤起主应用 Vue 窗口")
	}
	if len(ctrl.linePreview.uids) != 2 {
		t.Fatalf("预览列表应包含 2 张挂线截图，得到 %d", len(ctrl.linePreview.uids))
	}
	// 左右翻页：根据当前下标测试切到另一张再切回
	startUID := ctrl.linePreview.uid
	if !ctrl.stepLinePreview(1) && !ctrl.stepLinePreview(-1) {
		t.Fatal("应能切换到另一张截图")
	}
	if ctrl.linePreview.uid == startUID {
		t.Fatal("切换后 uid 应变化")
	}
	ctrl.closeLinePreview()
	if ctrl.linePreview.open || ctrl.linePreview.uid != "" {
		t.Fatalf("关闭预览后状态应清空：open=%v uid=%q", ctrl.linePreview.open, ctrl.linePreview.uid)
	}

	// 再新增第 3 张截图（左右均衡分布在屏幕两侧），验证预览翻页顺序严格按视觉从左到右排列。
	p3 := filepath.Join(shotsMount.RootPath, "preview-3.png")
	writeTestPNG(t, p3, 800, 600)
	if _, err := ctrl.store.RegisterMountFiles(shotsMount.UID, []string{"preview-3.png"}, nil); err != nil {
		t.Fatalf("register preview-3: %v", err)
	}
	layout := ctrl.buildLineLayout(1440)
	xByUID := map[string]float32{}
	for _, pl := range layout.Placements {
		if pl.Kind == LineTilePin || pl.Kind == LineTileFlow {
			xByUID[pl.UID] = pl.Rect.X
		}
	}
	uids := ctrl.collectLinePreviewUIDs()
	if len(uids) != 3 {
		t.Fatalf("3 张截图应全部进入预览列表，得到 %d", len(uids))
	}
	for i := 1; i < len(uids); i++ {
		if xByUID[uids[i-1]] > xByUID[uids[i]] {
			t.Fatalf("预览翻页顺序应严格按视觉从左到右：%v (x=%v > %v)", uids, xByUID[uids[i-1]], xByUID[uids[i]])
		}
	}
}

func TestComputePreviewCardSizeAspectAndCap(t *testing.T) {
	// 超大 4K 横图：受限于屏幕 80%×78% 且保留 16:9 比例
	cw, ch, pw, ph := ComputePreviewCardSize(3840, 2160, 1440, 900)
	if cw > 1440*0.80+1 || ch > 900*0.78+1 {
		t.Fatalf("超大预览卡超出安全上限：(%v, %v)", cw, ch)
	}
	ratio := float64(pw) / float64(ph)
	if math.Abs(ratio-16.0/9.0) > 0.03 {
		t.Fatalf("宽高比偏离 16:9：got %.3f", ratio)
	}

	// 小图：最多放大 2 倍，不过度拉伸失真
	_, _, spw, sph := ComputePreviewCardSize(200, 100, 1440, 900)
	if spw != 400 || sph != 200 {
		t.Fatalf("200x100 小图应放大上限 2x 到 400x200，得到 %vx%v", spw, sph)
	}
}

// 验证需求 3：Tendedero CaptureFlight 缓动曲线、30pt 抛物线弧拱、chrome 渐显与着陆 2.2° 轻晃。
func TestFlightEaseAndSmoothStepCurves(t *testing.T) {
	if got := FlightEaseInOutCubic(0); got != 0 {
		t.Fatalf("ease(0)=%v want 0", got)
	}
	if got := FlightEaseInOutCubic(0.5); math.Abs(got-0.5) > 1e-6 {
		t.Fatalf("ease(0.5)=%v want 0.5", got)
	}
	if got := FlightEaseInOutCubic(1); got != 1 {
		t.Fatalf("ease(1)=%v want 1", got)
	}
	if got := FlightSmoothStep(0.35, 0.35, 1.0); got != 0 {
		t.Fatalf("smooth(0.35,0.35,1)=%v want 0", got)
	}
	if got := FlightSmoothStep(0.20, 0.35, 1.0); got != 0 {
		t.Fatalf("smooth(0.20,0.35,1)=%v want 0", got)
	}
	if got := FlightSmoothStep(1.0, 0.35, 1.0); got != 1 {
		t.Fatalf("smooth(1.0,0.35,1)=%v want 1", got)
	}
}

func TestComputeCaptureFlightFrameArcAndMorph(t *testing.T) {
	from := LineRect{X: 300, Y: 400, W: 600, H: 400}
	to := LineRect{X: 700, Y: 50, W: 150, H: 100}
	tilt := float32(-1.8)

	// t = 0：严格在起飞点，无玻璃圆角、无衣夹、无倾斜
	f0, done0 := ComputeCaptureFlightFrame(from, to, tilt, 0)
	if done0 {
		t.Fatal("t=0 不应结束")
	}
	if f0.W != from.W || f0.H != from.H || f0.TopX != from.CenterX() || f0.TopY != from.Y {
		t.Fatalf("t=0 几何不符：%+v", f0)
	}
	if f0.Radius != 0 || f0.Inset != 0 || f0.ChromeOpacity != 0 || f0.TiltDeg != 0 {
		t.Fatalf("t=0 外观应为原始截图态：%+v", f0)
	}

	// t = 0.325s（中点 k=0.5）：顶左坐标系向上拱起精确 30pt，chrome 开始渐显
	fMid, doneMid := ComputeCaptureFlightFrame(from, to, tilt, captureFlightDuration/2)
	if doneMid {
		t.Fatal("中点不应结束")
	}
	wantMidY := (from.Y+to.Y)/2 - captureFlightArcPt
	if math.Abs(float64(fMid.TopY-wantMidY)) > 0.1 {
		t.Fatalf("中点弧拱高度应为 %v（上拱 30pt），得到 %v", wantMidY, fMid.TopY)
	}
	if fMid.ChromeOpacity <= 0 || fMid.ChromeOpacity >= 1 {
		t.Fatalf("中点 chrome 应在 (0,1) 渐显区间，得到 %v", fMid.ChromeOpacity)
	}

	// t = 0.65s：精确落在目标挂线卡片处，玻璃圆角 16/12pt、衣夹完全显现、倾角到位
	fEnd, doneEnd := ComputeCaptureFlightFrame(from, to, tilt, captureFlightDuration)
	if !doneEnd {
		t.Fatal("t=0.65s 应结束")
	}
	if math.Abs(float64(fEnd.TopX-to.CenterX())) > 0.01 || math.Abs(float64(fEnd.TopY-to.Y)) > 0.01 ||
		math.Abs(float64(fEnd.W-to.W)) > 0.01 || math.Abs(float64(fEnd.H-to.H)) > 0.01 {
		t.Fatalf("终点几何未精确落位：got %+v want to=%+v", fEnd, to)
	}
	if fEnd.Radius != LineFrameRadius || fEnd.Inset != LineFrameInset || fEnd.InnerRadius != LineFrameRadius-LineFrameInset {
		t.Fatalf("终点圆角/内边距应精确对齐挂卡：%+v", fEnd)
	}
	if fEnd.ChromeOpacity != 1 || math.Abs(float64(fEnd.TiltDeg-tilt)) > 0.01 {
		t.Fatalf("终点外观与倾角应到位：%+v", fEnd)
	}
}

func TestLandFlyingCardTriggersGentleNudge(t *testing.T) {
	ctrl := &AppController{view: NewViewState(), prefs: DefaultPreferences(), prefsInitialized: true}
	ctrl.lineFlyingUIDs = map[string]bool{"uid-fly": true}
	now := time.Now()

	ctrl.landFlyingCard("uid-fly", now)
	if ctrl.isLineCardFlying("uid-fly") {
		t.Fatal("落地后 flying 标志应清除")
	}
	if _, ok := ctrl.lineLandedAt["uid-fly"]; !ok {
		t.Fatal("落地时刻应记录以驱动 0.16s 平滑淡入")
	}
	anim := ctrl.lineCardMotion["flow:uid-fly"]
	if anim == nil {
		t.Fatal("落地后应初始化轻晃状态")
	}
	if anim.nudgeDeg != captureLandNudgeDeg {
		t.Fatalf("落地轻晃角度应为 %v°，得到 %v°", captureLandNudgeDeg, anim.nudgeDeg)
	}
	if now.Sub(anim.firstSeenAt) < 5*time.Second {
		t.Fatal("飞挂落地卡片不得触发普通 16° 到达钟摆")
	}
}

// 验证从挂线向外拖出截图时：绝不自吞变 DropTarget，且挂线面板完全穿透鼠标，方便拖入屏幕上方输入框。
func TestLineRevealDraggingOutPassesMouseThroughAndSkipsDrop(t *testing.T) {
	var m LineRevealMachine
	now := time.Now()
	metrics := ScreenMetrics{
		Bounds:       LineRect{X: 0, Y: 0, W: 1440, H: 900},
		VisibleFrame: LineRect{X: 0, Y: 25, W: 1440, H: 875},
		MenuBar:      LineRect{X: 0, Y: 0, W: 1440, H: 25},
	}
	panel := LineRect{X: 0, Y: 25, W: 1440, H: 210}
	hit := LineRect{X: 600, Y: 20, W: 140, H: 100}

	// 模拟左键按下并在外部拖出期间 pasteboard changeCount 递增，指针划过顶部菜单栏带与卡片热区。
	_ = m.Tick(RevealTickInput{
		Now: now, MouseX: 650, MouseY: 70, Buttons: 1, DragPasteboardCount: 10,
		Metrics: metrics, PanelRect: panel, HitRects: []LineRect{hit},
		CurrentlyRevealed: true, BusyExternal: true, LineDraggingOut: true,
	})
	act := m.Tick(RevealTickInput{
		Now: now.Add(33 * time.Millisecond), MouseX: 650, MouseY: 12, Buttons: 1, DragPasteboardCount: 11,
		Metrics: metrics, PanelRect: panel, HitRects: []LineRect{hit},
		CurrentlyRevealed: true, BusyExternal: true, LineDraggingOut: true,
	})
	if act.EnterDrop {
		t.Fatal("从挂线向外拖出截图时绝不能自吞触发 EnterDrop")
	}
	if !act.IgnoreMouse {
		t.Fatal("从挂线向外拖出截图时挂线面板必须穿透鼠标，避免阻挡下方输入窗口接收拖放")
	}
	if act.Retract {
		t.Fatal("拖出过程中挂线应保持展开")
	}
}

// 验证连续拖出多张截图时副本各自保名存活、不互相删除，并在退出清理时彻底回收。
func TestStageLineDragCopyKeepsMultipleCopiesUntilCleanup(t *testing.T) {
	ctrl := &AppController{}
	srcDir := t.TempDir()
	f1 := filepath.Join(srcDir, "截屏-1.png")
	f2 := filepath.Join(srcDir, "截屏-2.png")
	writeTestPNG(t, f1, 100, 80)
	writeTestPNG(t, f2, 120, 90)

	c1, err := ctrl.stageLineDragCopy(f1)
	if err != nil {
		t.Fatalf("stage 1: %v", err)
	}
	c2, err := ctrl.stageLineDragCopy(f2)
	if err != nil {
		t.Fatalf("stage 2: %v", err)
	}
	if filepath.Base(c1) != "截屏-1.png" || filepath.Base(c2) != "截屏-2.png" {
		t.Fatalf("拖出副本应保留原文件名：c1=%q c2=%q", c1, c2)
	}
	if _, err := os.Stat(c1); err != nil {
		t.Fatalf("拖出第 2 张时第 1 张副本必须继续存活：%v", err)
	}
	if _, err := os.Stat(c2); err != nil {
		t.Fatalf("第 2 张副本应存在：%v", err)
	}
	tempRoot := ctrl.lineDragTempDir
	ctrl.cleanupLineDragTemp()
	if _, err := os.Stat(tempRoot); !os.IsNotExist(err) {
		t.Fatalf("cleanupLineDragTemp 后临时目录应彻底删除：%v", err)
	}
}
