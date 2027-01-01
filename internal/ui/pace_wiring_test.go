package appui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"assetry/internal/core"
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

// TestPaceReducedTimerActuallyClaimsJob 验证 reduced 档延后定时器触发后能真正放行并完成任务（防 B1 死循环）。
func TestPaceReducedTimerActuallyClaimsJob(t *testing.T) {
	q := &fakeEmbeddingQueue{
		jobs: []core.EmbeddingJob{{ItemID: "a-1", DBID: 1, Space: core.EmbeddingSpaceText, ModelKey: core.SwiftTextEmbeddingModelKey}},
		done: make(chan core.EmbeddingJob, 4),
	}
	ctrl, runMain := newEmbeddingWiringCtrl(t, q)
	monitor := pace.NewMonitor(func() pace.Sample {
		return pace.Sample{Thermal: pace.ThermalNominal, MemoryPressure: pace.MemoryNormal, OnBattery: true, Focused: true}
	}, time.Hour)
	monitor.PollNow()
	runMain(func() {
		ctrl.paceOverride = monitor
		ctrl.paceDelayUnit = 10 * time.Millisecond
	})
	t.Cleanup(func() { monitor.Close() })

	// 首次泵送应先安排定时器而不立即领取。
	runMain(ctrl.pumpEmbeddings)
	if got := q.claims(); got != 0 {
		t.Fatalf("reduced 首次泵送应延后领取而非立即领取，实际 claims=%d", got)
	}
	// 定时器触发后（~25ms）必须放行并实际完成任务。
	select {
	case job := <-q.done:
		if job.ItemID != "a-1" {
			t.Fatalf("延后触发完成的任务不符: %+v", job)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("reduced 延后定时器触发后仍未领取任务（claims=%d），疑似 B1 死循环", q.claims())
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
	if dto.ThemeMode != "system" || dto.GridView != "justified" || dto.GridDensity == nil || *dto.GridDensity != 0.5 ||
		dto.ShowCardTitles == nil || *dto.ShowCardTitles {
		t.Fatalf("默认 DTO 应带 Pond 安全回落值, got theme=%q grid=%q density=%v titles=%v",
			dto.ThemeMode, dto.GridView, dto.GridDensity, dto.ShowCardTitles)
	}

	off := false
	zeroDensity := 0.0
	saved := ctrl.applyFacadePreferencesDTO(facade.PreferencesDTO{
		DisplayName: "秋老师", ThemePreset: "warm_paper",
		ThemeMode: "dark", AccentTone: "pond-blue", AccentHex: "#2b6cb0",
		GridView: "justified", GridDensity: &zeroDensity, ShowCardTitles: &off,
	})
	if saved.ThemeMode != "dark" || saved.GridView != "justified" || saved.GridDensity == nil || *saved.GridDensity != 0 ||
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
		reloaded.Appearance.GridDensity == nil || *reloaded.Appearance.GridDensity != 0 || reloaded.Appearance.ShowCardTitles == nil ||
		*reloaded.Appearance.ShowCardTitles {
		t.Fatalf("重读后的 Pond 偏好异常（含 0 密度应持久化）: %+v", reloaded.Appearance)
	}

	// 旧客户端零值 DTO（GridDensity=nil）不得清空现行 Pond 设置。
	ctrl.applyFacadePreferencesDTO(facade.PreferencesDTO{DisplayName: "秋老师", ThemePreset: "sage"})
	if ctrl.prefs.Appearance.ThemeMode != "dark" || ctrl.prefs.Appearance.GridView != "justified" ||
		ctrl.prefs.Appearance.GridDensity == nil || *ctrl.prefs.Appearance.GridDensity != 0 {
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
	if prefs.Appearance.ThemeMode != "system" || prefs.Appearance.GridView != "justified" ||
		prefs.Appearance.ShowCardTitles == nil || *prefs.Appearance.ShowCardTitles {
		t.Fatalf("旧文件缺 Pond 字段应安全回落默认, got %+v", prefs.Appearance)
	}
}

func TestSmartViewTagRulesRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "preferences.json")
	ctrl := &AppController{prefs: DefaultPreferences(), prefsInitialized: true}
	ctrl.setPreferencesPath(path)

	saved, err := ctrl.saveSmartViewsNow([]facade.SmartViewPresetDTO{
		{
			ID:      "rule-ai-portrait",
			Name:    "AI 大头照",
			Scope:   "all",
			Tags:    []string{"大头照", " 大头照 "},
			TagsAny: []string{"DeepSeek", "千问", "DeepSeek", "  "},
			TagsNot: []string{"废稿", "废稿"},
		},
	})
	if err != nil {
		t.Fatalf("保存智能规则组失败: %v", err)
	}
	if len(saved) != 1 || len(saved[0].Tags) != 1 || len(saved[0].TagsAny) != 2 || len(saved[0].TagsNot) != 1 {
		t.Fatalf("归一化去重异常: %+v", saved)
	}
	reloaded, err := LoadPreferences(path)
	if err != nil {
		t.Fatalf("重读偏好失败: %v", err)
	}
	if len(reloaded.SmartViews) != 1 {
		t.Fatalf("重读智能视图数量不符: %+v", reloaded.SmartViews)
	}
	sv := reloaded.SmartViews[0]
	if len(sv.TagsAny) != 2 || sv.TagsAny[0] != "DeepSeek" || sv.TagsAny[1] != "千问" || len(sv.TagsNot) != 1 || sv.TagsNot[0] != "废稿" {
		t.Fatalf("TagsAny/TagsNot 往返持久化异常: %+v", sv)
	}

	// 旧 JSON 缺 tags_any / tags_not 时应兼容读为空切片。
	legacyPath := filepath.Join(dir, "legacy.json")
	legacy := []byte(`{"version":1,"smart_views":[{"id":"old-1","name":"竖版参考","query":"9:16","scope":"all","tags":["UI"]}]}`)
	if err := os.WriteFile(legacyPath, legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	legacyPrefs, err := LoadPreferences(legacyPath)
	if err != nil {
		t.Fatalf("读取旧 smart_views 失败: %v", err)
	}
	if len(legacyPrefs.SmartViews) != 1 || len(legacyPrefs.SmartViews[0].Tags) != 1 || len(legacyPrefs.SmartViews[0].TagsAny) != 0 || len(legacyPrefs.SmartViews[0].TagsNot) != 0 {
		t.Fatalf("旧 smart_views 兼容读取异常: %+v", legacyPrefs.SmartViews)
	}
}
