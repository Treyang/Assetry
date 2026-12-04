package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"assetry/internal/core/ai"
	"assetry/internal/core/appconfig"
	"assetry/internal/core/model"
)

// Test012SummarizeTitleAndSummaryAndModelParams 覆盖：
//  1. 一次调用同时解析精炼标题与完整概要（JSON、Markdown 代码块包裹、多行纯文本兜底）；
//  2. 模型参数透传（max_tokens、reasoning_effort、temperature）与动态上下文窗口放宽正文截断 + 喂入 OCR 文本。
func Test012SummarizeTitleAndSummaryAndModelParams(t *testing.T) {
	var lastReq struct {
		Model           string          `json:"model"`
		Messages        []aiChatMessage `json:"messages"`
		MaxTokens       int             `json:"max_tokens"`
		Temperature     *float64        `json:"temperature"`
		ReasoningEffort string          `json:"reasoning_effort"`
	}
	reply := "```json\n{\"title\":\"本地知识库向量检索召回率提升方案\",\"summary\":\"本文总结了将本地向量检索召回率从 78% 提升至 92% 的核心做法：\\n1. 中文切分改用字粒度混合召回；\\n2. 重排阶段保留原始标题与图片 OCR 文本权重；\\n3. 实测 1 万条笔记检索延迟低于 1 毫秒。\"}\n```"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&lastReq)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": reply}}},
		})
	}))
	defer srv.Close()

	temp := 0.2
	longBody := strings.Repeat("这是超过旧版1200字截断上限的深度技术正文内容。", 120) // ~2640 runes
	cfg := ai.AIConfig{
		Enabled:         true,
		BaseURL:         srv.URL + "/v1",
		Model:           "reasoner-pro",
		APIKey:          testAIAPIKey,
		TimeoutSec:      10,
		ContextWindow:   128000,
		MaxOutputTokens: 2048,
		ReasoningEffort: ai.AIReasoningHigh,
		Temperature:     &temp,
	}
	out, err := (ai.OpenAICompatClient{}).SummarizeTitleAndSummary(context.Background(), cfg, ai.AISummaryInput{
		Platform: model.PlatformX,
		Text:     longBody + "【尾部关键结论XYZ】",
		OCRText:  "截图文字：召回率从78%升至92%",
	})
	if err != nil {
		t.Fatalf("SummarizeTitleAndSummary 失败: %v", err)
	}
	if out.Title != "本地知识库向量检索召回率提升方案" {
		t.Fatalf("标题解析不符: %q", out.Title)
	}
	if !strings.Contains(out.Summary, "78%") || !strings.Contains(out.Summary, "92%") {
		t.Fatalf("概要正文应完整保留: %q", out.Summary)
	}
	if lastReq.MaxTokens != 2048 {
		t.Fatalf("max_tokens 应透传模型配置 2048: got=%d", lastReq.MaxTokens)
	}
	if lastReq.ReasoningEffort != ai.AIReasoningHigh {
		t.Fatalf("reasoning_effort 应透传 high: got=%q", lastReq.ReasoningEffort)
	}
	if lastReq.Temperature == nil || *lastReq.Temperature != 0.2 {
		t.Fatalf("temperature 应透传 0.2: got=%v", lastReq.Temperature)
	}
	if len(lastReq.Messages) < 2 {
		t.Fatalf("请求消息数不符: %+v", lastReq.Messages)
	}
	userMsg := lastReq.Messages[1].Content
	if !strings.Contains(userMsg, "【尾部关键结论XYZ】") {
		t.Fatalf("128K 上下文模型不应把 2600 字正文截断丢失尾部结论")
	}
	if !strings.Contains(userMsg, "截图文字：召回率从78%升至92%") {
		t.Fatalf("图片 OCR 识别文字必须喂给模型: %q", userMsg)
	}

	// 多行纯文本兜底解析
	fallback := ai.ParseAISummaryOutput("一篇精炼的标题\n\n第一条核心要点\n第二条核心要点")
	if fallback.Title != "一篇精炼的标题" || !strings.Contains(fallback.Summary, "第一条核心要点") || !strings.Contains(fallback.Summary, "第二条核心要点") {
		t.Fatalf("多行纯文本兜底解析不符: %+v", fallback)
	}
}

// Test012EnabledModelsPoolCompatAndResolution 覆盖：
//  1. 兼容旧 v2（无 enabled_models）：自动从已有 Features/Rules 绑定中回收到模型池；
//  2. ResolveFeature / ResolveRuleConfig 自动带出模型池中配置的上下文、输出上限、思考强度与温度。
func Test012EnabledModelsPoolCompatAndResolution(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ai-config.json")
	rawLegacyV2 := `{
  "version": 2,
  "providers": [
    {"id": "p_magpie", "name": "Magpie", "kind": "openai_compat", "base_url": "http://127.0.0.1:3425/v1", "timeout_sec": 30}
  ],
  "features": {
    "title_summary": {"enabled": true, "provider_id": "p_magpie", "model": "deepseek-chat"},
    "distill": {"enabled": false, "provider_id": "p_magpie", "model": "claude-sonnet"}
  },
  "rules": []
}`
	if err := appconfig.WriteConfigFileAtomic(path, []byte(rawLegacyV2)); err != nil {
		t.Fatal(err)
	}
	loaded, err := ai.LoadAISettings(path)
	if err != nil {
		t.Fatalf("加载旧 v2 失败: %v", err)
	}
	pool := loaded.AllEnabledModels()
	if len(pool) != 2 {
		t.Fatalf("旧 v2 绑定模型应自动进入模型池: got=%+v", pool)
	}

	// 配置详细参数并保存，再校验 ResolveFeature 与 ResolveRuleConfig 透传
	temp := 0.4
	loaded.Providers[0].EnabledModels = []ai.AIEnabledModel{
		{ID: "deepseek-chat", Alias: "深度求索", ContextWindow: 128000, MaxOutputTokens: 4096, ReasoningEffort: ai.AIReasoningMedium, Temperature: &temp, SupportsVision: true},
	}
	if err := ai.SaveAISettings(path, loaded); err != nil {
		t.Fatalf("保存含参数模型池失败: %v", err)
	}
	reloaded, err := ai.LoadAISettings(path)
	if err != nil {
		t.Fatalf("重读失败: %v", err)
	}
	cfg, err := reloaded.ResolveFeature(ai.AIFeatureTitleSummary)
	if err != nil {
		t.Fatalf("ResolveFeature 失败: %v", err)
	}
	if cfg.ContextWindow != 128000 || cfg.MaxOutputTokens != 4096 || cfg.ReasoningEffort != ai.AIReasoningMedium || cfg.Temperature == nil || *cfg.Temperature != 0.4 {
		t.Fatalf("ResolveFeature 应透传已启用模型参数: %+v", cfg)
	}
}

// Test012SummaryQueuePersistenceFTSAndLockedSummaryOnly 覆盖：
//  1. 完整队列把标题、ai_summary 概要正文写库并同步 FTS5（搜概要关键词可命中）；
//  2. 手改标题锁定后，显式点击重新生成（EnqueueGroupAISummary）只更新 ai_summary，绝不覆盖手改标题；
//  3. 规则试跑写入 meta 后立即可从 AssetItem.AIOutputs 读到且支持删除。
func Test012SummaryQueuePersistenceFTSAndLockedSummaryOnly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{
				"content": `{"title":"AI生成精炼标题","summary":"完整概要正文：核心关键词独角兽架构拆解与实操结论。"}`,
			}}},
		})
	}))
	defer srv.Close()

	store := newTestLibraryStore(t)
	store.SetAIConfigPath(filepath.Join(t.TempDir(), "ai-config.json"))
	settings := ai.DefaultAISettings()
	settings.Providers = []ai.AIProvider{{
		ID:         "p_srv",
		Name:       "本地模拟",
		Kind:       ai.AIProviderKindOpenAICompat,
		BaseURL:    srv.URL + "/v1",
		TimeoutSec: 10,
		EnabledModels: []ai.AIEnabledModel{{
			ID:              "demo-pro",
			ContextWindow:   64000,
			MaxOutputTokens: 2048,
			ReasoningEffort: ai.AIReasoningLow,
		}},
	}}
	settings.Features[ai.AIFeatureTitleSummary] = ai.AIFeatureBinding{Enabled: true, ProviderID: "p_srv", Model: "demo-pro"}
	if err := store.UpdateAISettings(settings); err != nil {
		t.Fatal(err)
	}

	item := syncNoteTweetForTest(t, store, "91201", "一条需要提炼标题与完整概要的收藏帖子")
	job, ok, err := store.NextAISummaryJob()
	if err != nil || !ok {
		t.Fatalf("应领取到标题概要任务: ok=%v err=%v", ok, err)
	}
	out, runErr := store.RunAISummaryJobFull(context.Background(), job)
	if runErr != nil {
		t.Fatalf("执行标题概要任务失败: %v", runErr)
	}
	if err := store.CompleteAISummaryOutput(job, out, nil); err != nil {
		t.Fatalf("写回标题概要失败: %v", err)
	}
	after := s4FindItem(t, store, item.ID)
	if after.Title != "AI生成精炼标题" || !strings.Contains(after.AISummary, "独角兽架构拆解") {
		t.Fatalf("标题与概要应同时落库并同步内存: title=%q summary=%q", after.Title, after.AISummary)
	}
	// 搜概要中的关键词应命中 FTS5
	hits := store.FilterItems(model.ItemQuery{Text: "独角兽架构拆解", Filter: model.SidebarFilter{Kind: model.FilterAll}})
	if len(hits) != 1 || hits[0].ID != item.ID {
		t.Fatalf("AI 概要应进入 FTS5 检索: hits=%+v", hits)
	}

	// 用户手改标题锁定后，显式重新生成只更新概要，绝不覆盖手改标题
	store.UpdateGroupTitle(item.ID, "秋老师手改的锁定标题")
	if err := store.EnqueueGroupAISummary(item.ID, true); err != nil {
		t.Fatalf("手动重新生成概要排队失败: %v", err)
	}
	job2, ok, err := store.NextAISummaryJob()
	if err != nil || !ok || !job2.SummaryOnly {
		t.Fatalf("锁定标题组卡手动重生成应以 SummaryOnly=true 领取: ok=%v err=%v job=%+v", ok, err, job2)
	}
	if err := store.CompleteAISummaryOutput(job2, ai.AISummaryOutput{Title: "绝不能覆盖的AI标题", Summary: "更新后的第二版完整概要"}, nil); err != nil {
		t.Fatalf("SummaryOnly 回写失败: %v", err)
	}
	afterLocked := s4FindItem(t, store, item.ID)
	if afterLocked.Title != "秋老师手改的锁定标题" || afterLocked.AISummary != "更新后的第二版完整概要" {
		t.Fatalf("SummaryOnly 必须保住手改标题并更新概要: title=%q summary=%q", afterLocked.Title, afterLocked.AISummary)
	}

	// 规则产出写入 meta 后立即同步到 AssetItem.AIOutputs 并支持删除
	rule := validTestRule()
	rule.ProviderID = "p_srv"
	rule.Model = "demo-pro"
	rule.Output.Target = ai.AIRuleOutputTargetMeta
	store.SetAIClient(&recordingRuleChatClient{output: "蒸馏产出：三条关键方法论"})
	tJob, err := store.PrepareAIRuleTrial(ai.AIRuleTrialInput{Rule: rule, ItemID: item.ID})
	if err != nil {
		t.Fatalf("准备试跑失败: %v", err)
	}
	tRes, err := store.RunAIRuleTrial(context.Background(), tJob)
	if err != nil {
		t.Fatalf("执行试跑失败: %v", err)
	}
	if err := store.ApplyAIRuleTrial(tRes); err != nil {
		t.Fatalf("写入规则产出失败: %v", err)
	}
	withOut := s4FindItem(t, store, item.ID)
	if len(withOut.AIOutputs) != 1 || withOut.AIOutputs[0].Text != "蒸馏产出：三条关键方法论" {
		t.Fatalf("规则产出写入后应立即可从 AssetItem.AIOutputs 读取: %+v", withOut.AIOutputs)
	}
	if err := store.DeleteRuleOutputForGroup(item.ID, rule.ID); err != nil {
		t.Fatalf("删除规则产出失败: %v", err)
	}
	if afterDel := s4FindItem(t, store, item.ID); len(afterDel.AIOutputs) != 0 {
		t.Fatalf("删除后 AIOutputs 应清空: %+v", afterDel.AIOutputs)
	}
}
