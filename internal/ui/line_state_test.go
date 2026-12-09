package appui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"assetry/internal/plugin"
)

// 点「×」只写 UI 偏好：条目/修订号/磁盘文件全不动（等价于断言 core 写调用为 0）。
func TestDismissFromLineLeavesCoreUntouched(t *testing.T) {
	ctrl, _ := newUITestController(t)
	inbox, ok := ctrl.store.InboxMount()
	if !ok {
		t.Fatal("内置收件箱应可用")
	}
	item, err := ctrl.store.CreateMountMarkdown(inbox.UID, "", "挂线测试条目", "正文", nil)
	if err != nil {
		t.Fatalf("创建测试条目失败：%v", err)
	}
	if item.UID == "" {
		t.Fatal("新条目应有稳定 UID")
	}
	fileBytes, err := os.ReadFile(item.LocalFilePath)
	if err != nil {
		t.Fatalf("读取条目文件失败：%v", err)
	}
	revBefore := ctrl.store.ReadRevision()

	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	ctrl.setPreferencesPath(prefsPath)
	ctrl.prefs.Notch.Line.Pins = []string{item.UID}
	ctrl.prefs = normalizePreferences(ctrl.prefs)

	if !ctrl.dismissFromLine(item.UID) {
		t.Fatal("dismissFromLine 应成功")
	}
	line := ctrl.linePrefs()
	if !line.IsDismissed(item.UID) {
		t.Fatalf("点×后 UID 应进 dismissed：%+v", line.Dismissed)
	}
	if line.IsPinned(item.UID) {
		t.Fatalf("点×应同时移除 Pin：%+v", line.Pins)
	}
	if got := ctrl.store.ReadRevision(); got != revBefore {
		t.Fatalf("点×绝不能触碰 core：revision %d → %d", revBefore, got)
	}
	stored, ok := ctrl.store.ItemByUID(item.UID)
	if !ok || stored.ID != item.ID {
		t.Fatalf("点×后条目应仍在核心库中：ok=%v", ok)
	}
	afterBytes, err := os.ReadFile(item.LocalFilePath)
	if err != nil {
		t.Fatalf("点×后文件应仍存在：%v", err)
	}
	if string(afterBytes) != string(fileBytes) {
		t.Fatal("点×不得改动磁盘文件内容")
	}
	ctrl.flushPreferences()
	reloaded, err := LoadPreferences(prefsPath)
	if err != nil {
		t.Fatalf("重载偏好失败：%v", err)
	}
	if !reloaded.Notch.Line.IsDismissed(item.UID) {
		t.Fatalf("dismissed 应已落盘恢复：%+v", reloaded.Notch.Line)
	}
}

// 偏好迁移：旧版 preferences.json（无 notch.line）无损补默认；超限 Pins/Dismissed 按上限与 FIFO 修剪。
func TestNotchLinePrefsMigrationAndCaps(t *testing.T) {
	dir := t.TempDir()
	legacy := filepath.Join(dir, "legacy.json")
	legacyJSON := `{"version":1,"account":{"display_name":"秋老师","avatar_tone":"terracotta"},"notch":{"enabled":true,"hover_expand":true,"hover_delay_ms":200,"style":"classic"}}`
	if err := os.WriteFile(legacy, []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	prefs, err := LoadPreferences(legacy)
	if err != nil {
		t.Fatalf("旧偏好应无损加载：%v", err)
	}
	if prefs.Notch.Line.DefaultItemSize != TileSizeM || prefs.Notch.Line.DefaultItemSkin != TileSkinClipTag {
		t.Fatalf("旧偏好挂线默认应为 M/clip-tag：%+v", prefs.Notch.Line)
	}

	var pins, dismissed []string
	for i := 0; i < 30; i++ {
		pins = append(pins, "pin-"+strings.Repeat("x", 1)+intStr(i))
	}
	for i := 0; i < 600; i++ {
		dismissed = append(dismissed, "uid-"+intStr(i))
	}
	full := UIPreferences{
		Version: 1, Account: DefaultAccountProfile(), Appearance: DefaultAppearancePrefs(), Notch: DefaultNotchPrefs(),
	}
	full.Notch.Line = NotchLinePrefs{
		DefaultItemSize: "XL", DefaultItemSkin: "neon",
		Pins: pins, Dismissed: dismissed,
		StyleOverrides: map[string]TileStyle{
			"entry:builtin:main": {Size: TileSizeL, Skin: TileSkinCharcoal, Accent: "#A1B2C3"},
			"bogus:key":          {Size: TileSizeS, Skin: TileSkinMinimal},
			"pin:uid-1":          {Size: "XL", Skin: "neon", Accent: "red"},
		},
	}
	normalized := normalizePreferences(full).Notch.Line
	if normalized.DefaultItemSize != TileSizeM || normalized.DefaultItemSkin != TileSkinClipTag {
		t.Fatalf("非法默认尺寸/皮肤应回退 M/clip-tag：%+v", normalized)
	}
	if len(normalized.Pins) != maxLinePins {
		t.Fatalf("Pins 应截断 %d，得到 %d", maxLinePins, len(normalized.Pins))
	}
	if len(normalized.Dismissed) != maxLineDismissed {
		t.Fatalf("Dismissed 应截断 %d，得到 %d", maxLineDismissed, len(normalized.Dismissed))
	}
	if normalized.Dismissed[0] != "uid-100" {
		t.Fatalf("Dismissed 应 FIFO 丢最旧：首项应为 uid-100，得到 %q", normalized.Dismissed[0])
	}
	if _, bad := normalized.StyleOverrides["bogus:key"]; bad {
		t.Fatal("非 entry/pin 前缀的覆写键应被丢弃")
	}
	accent := normalized.StyleOverrides["entry:builtin:main"]
	if accent.Size != TileSizeL || accent.Skin != TileSkinCharcoal || accent.Accent != "#A1B2C3" {
		t.Fatalf("合法逐项覆写应保留：%+v", accent)
	}
	badStyle := normalized.StyleOverrides["pin:uid-1"]
	if badStyle.Size != "" || badStyle.Skin != "" || badStyle.Accent != "" {
		t.Fatalf("非法覆写字段应清洗为空（继承）：%+v", badStyle)
	}
	// 样式解析：覆写逐字段生效，无覆写走默认。
	resolved := normalized.EntryStyle("builtin:main", TileStyle{Size: TileSizeS, Skin: TileSkinMinimal})
	if resolved.Size != TileSizeL || resolved.Skin != TileSkinCharcoal || resolved.Accent != "#A1B2C3" {
		t.Fatalf("入口样式解析异常：%+v", resolved)
	}
	plain := normalized.ItemStyle("uid-unknown")
	if plain.Size != TileSizeM || plain.Skin != TileSkinClipTag {
		t.Fatalf("流动项默认样式应为 M/clip-tag：%+v", plain)
	}
}

// Pin 开关与上限、重置已隐藏项。
func TestTogglePinAndResetDismissed(t *testing.T) {
	ctrl, _ := newUITestController(t)
	ctrl.setPreferencesPath(filepath.Join(t.TempDir(), "preferences.json"))
	for i := 0; i < maxLinePins; i++ {
		ctrl.prefs.Notch.Line.Pins = append(ctrl.prefs.Notch.Line.Pins, "uid-"+intStr(i))
	}
	ctrl.prefs = normalizePreferences(ctrl.prefs)
	if ctrl.togglePinFromLine("uid-extra") {
		t.Fatal("Pin 已满时应拒绝新固定")
	}
	if ctrl.togglePinFromLine("uid-0") != true {
		t.Fatal("取消已固定项应成功")
	}
	if ctrl.linePrefs().IsPinned("uid-0") {
		t.Fatal("取消后不应再处于固定状态")
	}
	ctrl.prefs.Notch.Line.Dismissed = []string{"uid-gone"}
	ctrl.prefs = normalizePreferences(ctrl.prefs)
	ctrl.clearDismissedFromLine()
	if len(ctrl.linePrefs().Dismissed) != 0 {
		t.Fatalf("重置后 dismissed 应为空：%+v", ctrl.linePrefs().Dismissed)
	}
}

// 双槽隔离与回收：受信/插件槽互斥打开、后开者隐藏先开者；30s/5min 回收纯函数正确；同入口再点即收起。
func TestMiniPopoverSlotsIsolationAndRecycle(t *testing.T) {
	fakeNow := time.Date(2026, 12, 10, 10, 0, 0, 0, time.Local)
	ctrl := &AppController{view: NewViewState(), prefs: DefaultPreferences(), prefsInitialized: true}
	ctrl.pluginNowFn = func() time.Time { return fakeNow }
	ctrl.pluginAfterFunc = func(time.Duration, func()) func() { return func() {} }

	builtins := builtinNotchEntries()
	var journalDesc plugin.NotchEntryDescriptor
	for _, d := range builtins {
		if d.Key == BuiltinEntryJournal {
			journalDesc = d
		}
	}
	if journalDesc.Key == "" {
		t.Fatal("应有内置日记入口")
	}
	if got := miniSlotKindFor(journalDesc); got != miniSlotTrusted {
		t.Fatalf("内置入口应走受信槽，得到 %q", got)
	}
	pluginDesc := plugin.NotchEntryDescriptor{
		Key: "dev.assetry.quicknote:compose", Source: "plugin",
		PluginID: "dev.assetry.quicknote", EntryID: "compose", Title: "快捷便签",
		Action: plugin.EntryAction{Type: "mini", Page: "mini.html", Width: 360, Height: 420},
	}
	if got := miniSlotKindFor(pluginDesc); got != miniSlotPlugin {
		t.Fatalf("插件 mini 入口应走 Untrusted 槽，得到 %q", got)
	}
	anchor := miniAnchor{X: 600, Y: 90, W: 88, H: 64}
	ctrl.openTrustedMini("journal", journalDesc.Key, anchor)
	if ctrl.miniActiveSlot != miniSlotTrusted || !ctrl.trustedMiniVisible {
		t.Fatalf("受信槽应已打开：active=%q visible=%v", ctrl.miniActiveSlot, ctrl.trustedMiniVisible)
	}
	ctrl.openPluginMini(pluginDesc, anchor)
	if ctrl.miniActiveSlot != miniSlotPlugin || !ctrl.pluginMiniVisible {
		t.Fatalf("插件槽应已打开：active=%q visible=%v", ctrl.miniActiveSlot, ctrl.pluginMiniVisible)
	}
	if ctrl.trustedMiniVisible {
		t.Fatal("打开插件槽时受信槽必须隐藏（双槽绝不混用/同显）")
	}
	if ctrl.trustedMiniHiddenSince != fakeNow {
		t.Fatalf("受信槽隐藏时刻应记录：%v", ctrl.trustedMiniHiddenSince)
	}
	if ctrl.trustedMiniEntry != "journal" || ctrl.pluginMiniPluginID != "dev.assetry.quicknote" {
		t.Fatalf("双槽身份应各自保留：trusted=%q plugin=%q", ctrl.trustedMiniEntry, ctrl.pluginMiniPluginID)
	}
	// 同入口再点即收起。
	ctrl.openPluginMini(pluginDesc, anchor)
	if ctrl.miniActiveSlot != "" || ctrl.pluginMiniVisible {
		t.Fatalf("再次点击同一入口应收起浮窗：active=%q visible=%v", ctrl.miniActiveSlot, ctrl.pluginMiniVisible)
	}
	// 回收纯函数：29s 不回收、31s blank、5min+ destroy；可见中永不回收。
	if blank, destroy := miniRecycleDue(false, fakeNow, fakeNow.Add(29*time.Second)); blank || destroy {
		t.Fatalf("29s 不应回收：blank=%v destroy=%v", blank, destroy)
	}
	if blank, destroy := miniRecycleDue(false, fakeNow, fakeNow.Add(31*time.Second)); !blank || destroy {
		t.Fatalf("31s 应 blank 不 destroy：blank=%v destroy=%v", blank, destroy)
	}
	if blank, destroy := miniRecycleDue(false, fakeNow, fakeNow.Add(6*time.Minute)); !blank || !destroy {
		t.Fatalf("6min 应 blank+destroy：blank=%v destroy=%v", blank, destroy)
	}
	if blank, destroy := miniRecycleDue(true, fakeNow, fakeNow.Add(6*time.Minute)); blank || destroy {
		t.Fatal("可见中绝不回收")
	}
}

// 浮窗锚定钳制：正下方居中、贴屏边时夹住 12pt 边距。
func TestMiniPopoverFrameClamp(t *testing.T) {
	x, y := miniPopoverFrame(miniAnchor{X: 676, Y: 90, W: 88, H: 64}, 360, 420, 1440, 900)
	if x != 720-180 || y != 90+64+8 {
		t.Fatalf("居中正下方应为 (540,162)，得到 (%v,%v)", x, y)
	}
	x2, _ := miniPopoverFrame(miniAnchor{X: 1350, Y: 90, W: 88, H: 64}, 360, 420, 1440, 900)
	if x2 != 1440-360-12 {
		t.Fatalf("贴右屏边应钳到 %v，得到 %v", 1440-360-12, x2)
	}
	_, y3 := miniPopoverFrame(miniAnchor{X: 600, Y: 800, W: 88, H: 64}, 360, 420, 1440, 900)
	if y3 != 900-420-12 {
		t.Fatalf("贴底屏边应钳到 %v，得到 %v", 900-420-12, y3)
	}
}

func intStr(i int) string {
	if i == 0 {
		return "0"
	}
	neg := i < 0
	if neg {
		i = -i
	}
	var digits []byte
	for i > 0 {
		digits = append([]byte{byte('0' + i%10)}, digits...)
		i /= 10
	}
	if neg {
		return "-" + string(digits)
	}
	return string(digits)
}

// 双槽回收定时器独立：打开一槽绝不取消另一槽 pending 的 blank/destroy 计时，
// 且关一槽只停并重排该槽自身计时。
func TestMiniSlotTimersAreIndependent(t *testing.T) {
	fakeNow := time.Date(2026, 12, 10, 10, 0, 0, 0, time.Local)
	ctrl := &AppController{view: NewViewState(), prefs: DefaultPreferences(), prefsInitialized: true}
	ctrl.pluginNowFn = func() time.Time { return fakeNow }
	nextID := 0
	stopped := map[int]bool{}
	ctrl.pluginAfterFunc = func(_ time.Duration, _ func()) func() {
		nextID++
		id := nextID
		return func() { stopped[id] = true }
	}
	pluginDesc := plugin.NotchEntryDescriptor{
		Key: "dev.assetry.quicknote:compose", Source: "plugin",
		PluginID: "dev.assetry.quicknote", EntryID: "compose", Title: "快捷便签",
		Action: plugin.EntryAction{Type: "mini", Page: "mini.html", Width: 360, Height: 420},
	}
	anchor := miniAnchor{X: 600, Y: 90, W: 88, H: 64}

	ctrl.openTrustedMini("journal", BuiltinEntryJournal, anchor)
	// 打开受信槽内部先收插件槽，排插件槽 timers 1,2（该槽从未打开，属既有收起路径）。
	ctrl.openPluginMini(pluginDesc, anchor) // 收受信槽排 3,4；推进插件槽代次停其自身 1,2
	ctrl.closeMiniPopover(miniSlotPlugin)   // 排插件槽 timers 5,6
	if len(stopped) != 2 || !stopped[1] || !stopped[2] {
		t.Fatalf("此刻仅插件槽自身旧计时 1,2 应停（受信 3,4 与插件新排 5,6 待发）: stops=%v", stopped)
	}
	// 再次打开受信槽：内部先收插件槽（停 5,6 并排 7,8），再推进受信槽代次（停 3,4）。
	// 插件槽新排的 7,8 绝不能被受信槽的推进误停（旧共享代次实现的回归点）。
	ctrl.openTrustedMini("journal", BuiltinEntryJournal, anchor)
	if !stopped[3] || !stopped[4] {
		t.Fatalf("受信槽自身旧计时 3,4 应被停: stops=%v", stopped)
	}
	if stopped[7] || stopped[8] {
		t.Fatalf("插件槽 pending 计时 7,8 绝不能被打开受信槽误停: stops=%v", stopped)
	}
	// 受信槽当前可见（无 pending 回收，停柄已清空）；插件槽 7,8 仍 pending 在册。
	if ctrl.trustedMiniBlankStop != nil || ctrl.pluginMiniBlankStop == nil {
		t.Fatalf("停柄状态应为 trusted=nil（可见中）plugin=pending: trusted=%v plugin=%v", ctrl.trustedMiniBlankStop != nil, ctrl.pluginMiniBlankStop != nil)
	}
}
