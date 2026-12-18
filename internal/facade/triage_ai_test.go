package facade

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"assetry/internal/core/ai"
)

// newLoopbackAIConfigServer 起一个假 OpenAI 兼容服务端（环回），返回其配置与请求计数。
func newLoopbackAIConfigServer(t *testing.T, reply string, hits *int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*hits++
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": reply}}},
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestFacadeTriageQueueSnoozeUnsnooze(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// 副书架默认层级为 source：扫描入库文件应进待整理队列；主书架为 asset 不进。
	groups, err := f.svc.GetTriageQueue(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) == 0 {
		t.Fatal("副书架 source 条目应出现在待整理队列")
	}
	for _, g := range groups {
		if g.Cover.Space == "collection" || g.Cover.AssetTier != "source" {
			t.Fatalf("队列混入非 source 条目: %+v", g.Cover)
		}
	}
	firstID := groups[0].Cover.ID
	resp, err := f.svc.SnoozeItems(ctx, SnoozeItemsRequest{ItemIDs: []string{firstID}, Days: 3})
	if err != nil || resp.Affected != 1 {
		t.Fatalf("延后失败: resp=%+v err=%v", resp, err)
	}
	after, err := f.svc.GetTriageQueue(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range after {
		if g.Cover.ID == firstID {
			t.Fatal("已延后条目不应再出现在队列")
		}
	}
	resp, err = f.svc.UnsnoozeItems(ctx, UnsnoozeItemsRequest{ItemIDs: []string{firstID}})
	if err != nil || resp.Affected != 1 {
		t.Fatalf("整批撤回失败: resp=%+v err=%v", resp, err)
	}
	back, err := f.svc.GetTriageQueue(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, g := range back {
		if g.Cover.ID == firstID {
			found = true
		}
	}
	if !found {
		t.Fatal("撤回延后后条目应回到队列")
	}
	if _, err := f.svc.SnoozeItems(ctx, SnoozeItemsRequest{ItemIDs: []string{firstID}, Days: 999}); err == nil {
		t.Fatal("非法延后天数应拒绝")
	}
}

func TestFacadeRediscoverAndDismiss(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	groups, err := f.svc.GetRediscover(ctx, 3)
	if err != nil {
		t.Fatal(err)
	}
	// 刚扫描入库的条目都不足 30 天：应空而不报错。
	if len(groups) != 0 {
		t.Fatalf("新条目不应出现在重温展示, got %d", len(groups))
	}
	if err := f.svc.DismissRediscover(ctx, "a-999999"); err == nil {
		t.Fatal("关闭不存在条目应报错")
	}
}

func TestFacadeAIProviderPresets(t *testing.T) {
	f := newFixture(t)
	presets, err := f.svc.GetAIProviderPresets(context.Background())
	if err != nil || len(presets) != 3 {
		t.Fatalf("预设不符: %+v err=%v", presets, err)
	}
}

func TestFacadeRunAIActionLoopbackGateAndApplyNote(t *testing.T) {
	f := newFixture(t)
	var hits int
	var beginCount, endCount int
	srv := newLoopbackAIConfigServer(t, "<think>推理中</think>这是 AI 总结正文", &hits)
	f.svc.bg.BeginAIActionLocal = func() { beginCount++ }
	f.svc.bg.EndAIActionLocal = func() { endCount++ }

	// 经真实 settings 文件把 title_summary 指向假环回服务端（动作回落该绑定）。
	settings := ai.DefaultAISettings()
	provider := ai.AIProvider{
		ID: "p_loop", Name: "本机假模型", Kind: ai.AIProviderKindOpenAICompat,
		BaseURL: srv.URL + "/v1", TimeoutSec: 10,
		EnabledModels: []ai.AIEnabledModel{{ID: "fake-model"}},
	}
	settings.Providers = []ai.AIProvider{provider}
	settings.Features[ai.AIFeatureTitleSummary] = ai.AIFeatureBinding{Enabled: true, ProviderID: "p_loop", Model: "fake-model"}
	f.store.SetAIConfigPath(filepath.Join(t.TempDir(), "assetry", "ai-config.json"))
	if err := f.store.UpdateAISettings(settings); err != nil {
		t.Fatalf("写入测试 AI 配置失败: %v", err)
	}

	item := f.itemByRel(f.shelfUID, "note.md")
	ctx := context.Background()
	resp, err := f.svc.RunAIAction(ctx, RunAIActionRequest{ItemID: item.ID, Action: "summarize"})
	if err != nil {
		t.Fatalf("RunAIAction 失败: %v", err)
	}
	if resp.Output != "这是 AI 总结正文" || resp.Model != "fake-model" {
		t.Fatalf("应剥离 think 并返回正文: %+v", resp)
	}
	if hits != 1 || beginCount != 1 || endCount != 1 {
		t.Fatalf("环回应触发一次门控 begin/end: hits=%d begin=%d end=%d", hits, beginCount, endCount)
	}
	detail, err := f.svc.ApplyAIActionNote(ctx, ApplyAIActionNoteRequest{ItemID: item.ID, Content: resp.Output, ExpectedNote: resp.CurrentNote})
	if err != nil {
		t.Fatalf("CAS 追加备注失败: %v", err)
	}
	if !strings.Contains(detail.Note, "这是 AI 总结正文") {
		t.Fatalf("备注应含 AI 产出: %q", detail.Note)
	}
	// 过期基线再写应被 CAS 拒绝。
	if _, err := f.svc.ApplyAIActionNote(ctx, ApplyAIActionNoteRequest{ItemID: item.ID, Content: "不应写入", ExpectedNote: resp.CurrentNote}); err == nil {
		t.Fatal("过期 expectedNote 应触发 CAS 冲突")
	}
	_ = time.Now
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
		// saveSmartViews 回调未在测试夹具接线时允许「尚未接线」错误，但不能是铁律拒绝。
		if strings.Contains(err.Error(), "异步衍生字段") {
			t.Fatalf("普通查询不应触发铁律拒绝: %v", err)
		}
	}
}
