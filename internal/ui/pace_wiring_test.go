package appui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"assetry/internal/core/pace"
	"assetry/internal/facade"
)

func syncDispatch(fn func()) { fn() }

func TestPaceGatePausedReducedNormal(t *testing.T) {
	makeCtrl := func(sample pace.Sample) *AppController {
		m := pace.NewMonitor(func() pace.Sample { return sample }, time.Hour)
		m.PollNow()
		ctrl := &AppController{paceOverride: m, paceDispatch: syncDispatch}
		t.Cleanup(func() { ctrl.stopPaceMonitor() })
		return ctrl
	}

	paused := makeCtrl(pace.Sample{Thermal: pace.ThermalNominal, MemoryPressure: pace.MemoryCritical, Focused: true})
	if got := paused.paceDecision(); !got.PauseBackground || got.Level != pace.LevelPaused {
		t.Fatalf("critical 内存压力应为 paused 决策, got %+v", got)
	}
	if paused.paceAllowsPump() {
		t.Fatal("paused 时不应允许领取后台任务")
	}

	reduced := makeCtrl(pace.Sample{Thermal: pace.ThermalFair, MemoryPressure: pace.MemoryNormal, Focused: true})
	if got := reduced.paceDecision(); got.Level != pace.LevelReduced {
		t.Fatalf("fair 热态应为 reduced 决策, got %+v", got)
	}
	if reduced.paceAllowsPump() {
		t.Fatal("reduced 时应延后领取而非立即领取")
	}
	pausedFlag, delay := reduced.paceGate()
	if pausedFlag || delay <= 0 {
		t.Fatalf("reduced 门控应返回正延后时长, paused=%v delay=%v", pausedFlag, delay)
	}

	normal := makeCtrl(pace.Sample{Thermal: pace.ThermalNominal, MemoryPressure: pace.MemoryNormal, Focused: true})
	if !normal.paceAllowsPump() {
		t.Fatal("normal 时应允许领取后台任务")
	}
}

func TestStartStopPaceMonitorIdempotent(t *testing.T) {
	ctrl := &AppController{paceDispatch: syncDispatch}
	ctrl.startPaceMonitor()
	if ctrl.paceMon == nil {
		t.Fatal("startPaceMonitor 应创建并启动 Monitor")
	}
	ctrl.startPaceMonitor() // 重复启动无副作用
	ctrl.stopPaceMonitor()
	if ctrl.paceMon != nil {
		t.Fatal("stopPaceMonitor 后 Monitor 应清空")
	}
	ctrl.stopPaceMonitor() // 幂等
	// 无 Monitor 时决策安全回落 normal。
	if got := ctrl.paceDecision(); got.Level != pace.LevelNormal {
		t.Fatalf("无 Monitor 时应回落 normal, got %+v", got)
	}
}

func TestPreferencesPondFieldsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "preferences.json")
	ctrl := &AppController{prefs: DefaultPreferences(), prefsInitialized: true}
	ctrl.setPreferencesPath(path)

	dto := ctrl.preferencesToFacadeDTO()
	if dto.ThemeMode != "system" || dto.GridView != "masonry" || dto.GridDensity != 1 ||
		dto.ShowCardTitles == nil || !*dto.ShowCardTitles {
		t.Fatalf("默认 DTO 应带 Pond 安全回落值, got theme=%q grid=%q density=%v titles=%v",
			dto.ThemeMode, dto.GridView, dto.GridDensity, dto.ShowCardTitles)
	}

	off := false
	saved := ctrl.applyFacadePreferencesDTO(facade.PreferencesDTO{
		DisplayName: "秋老师", ThemePreset: "warm_paper",
		ThemeMode: "dark", AccentTone: "pond-blue", AccentHex: "#2b6cb0",
		GridView: "justified", GridDensity: 1.5, ShowCardTitles: &off,
	})
	if saved.ThemeMode != "dark" || saved.GridView != "justified" || saved.GridDensity != 1.5 ||
		saved.AccentTone != "pond-blue" || saved.AccentHex != "#2B6CB0" ||
		saved.ShowCardTitles == nil || *saved.ShowCardTitles {
		t.Fatalf("回写后 DTO 异常: %+v", saved)
	}
	if err := ctrl.savePreferencesNow(); err != nil {
		t.Fatalf("落盘偏好失败: %v", err)
	}
	reloaded, err := LoadPreferences(path)
	if err != nil {
		t.Fatalf("重读偏好失败: %v", err)
	}
	if reloaded.Appearance.ThemeMode != "dark" || reloaded.Appearance.GridView != "justified" ||
		reloaded.Appearance.GridDensity != 1.5 || reloaded.Appearance.ShowCardTitles == nil ||
		*reloaded.Appearance.ShowCardTitles {
		t.Fatalf("重读后的 Pond 偏好异常: %+v", reloaded.Appearance)
	}

	// 旧客户端零值 DTO 不得清空现行 Pond 设置。
	ctrl.applyFacadePreferencesDTO(facade.PreferencesDTO{DisplayName: "秋老师", ThemePreset: "sage"})
	if ctrl.prefs.Appearance.ThemeMode != "dark" || ctrl.prefs.Appearance.GridView != "justified" {
		t.Fatalf("旧 DTO 零值不应覆盖 Pond 设置: %+v", ctrl.prefs.Appearance)
	}
}

func TestPreferencesLegacyFileKeepsDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "preferences.json")
	legacy := []byte(`{"version":1,"account":{"display_name":"旧用户","avatar_tone":"sage"},"appearance":{"preset":"sage","font_scale":1},"notch":{"enabled":true,"hover_expand":true,"hover_delay_ms":200,"show_recent_shelf":true,"show_quick_text":true,"show_organize_hint":true,"style":"classic","line":{"entries":[],"style_overrides":{},"default_item_size":"M","default_item_skin":"minimal","pins":[],"dismissed":[],"cleared_at":0}},"capture":{"auto_takeover":true,"allow_override_custom":false}}`)
	if err := os.WriteFile(path, legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	prefs, err := LoadPreferences(path)
	if err != nil {
		t.Fatalf("读取旧偏好失败: %v", err)
	}
	if prefs.Appearance.Preset != "sage" {
		t.Fatalf("旧 preset 应保留, got %q", prefs.Appearance.Preset)
	}
	if prefs.Appearance.ThemeMode != "system" || prefs.Appearance.GridView != "masonry" ||
		prefs.Appearance.ShowCardTitles == nil || !*prefs.Appearance.ShowCardTitles {
		t.Fatalf("旧文件缺 Pond 字段应安全回落默认, got %+v", prefs.Appearance)
	}
}
