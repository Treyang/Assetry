package facade

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestFacadeAIProviderPresets(t *testing.T) {
	f := newFixture(t)
	presets, err := f.svc.GetAIProviderPresets(context.Background())
	if err != nil || len(presets) != 3 {
		t.Fatalf("预设不符: %+v err=%v", presets, err)
	}
}

func TestSaveSmartViewsRejectsDerivedFields(t *testing.T) {
	f := newFixture(t)
	views := []SmartViewPresetDTO{{
		ID: "v1", Name: "坏视图", Query: "blurhash 不为空", KindGroup: "", Exts: []string{}, Tags: []string{},
	}}
	if _, err := f.svc.SaveSmartViews(context.Background(), views); err == nil || !strings.Contains(err.Error(), "异步衍生字段") {
		t.Fatalf("引用 blurhash 的智能视图应被拒绝: %v", err)
	}
	views[0].Query = "周报"
	if _, err := f.svc.SaveSmartViews(context.Background(), views); err != nil {
		if strings.Contains(err.Error(), "异步衍生字段") {
			t.Fatalf("普通查询不应触发铁律拒绝: %v", err)
		}
	}
}

func TestGetAISettingsProgressJSONFields(t *testing.T) {
	f := newFixture(t)
	resp, err := f.svc.GetAISettings(context.Background())
	if err != nil {
		t.Fatalf("GetAISettings: %v", err)
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	s := string(raw)
	for _, want := range []string{`"running":false`, `"done":0`, `"total":0`, `"failed":0`, `"lastError":""`} {
		if !strings.Contains(s, want) {
			t.Fatalf("AISummaryProgress JSON 缺少小写字段 %s: %s", want, s)
		}
	}
}
