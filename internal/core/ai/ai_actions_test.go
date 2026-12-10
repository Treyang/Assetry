package ai

import (
	"context"
	"strings"
	"testing"
)

type fakeActionCompleter struct {
	calls   []fakeActionCall
	replies []string
	idx     int
}

type fakeActionCall struct {
	cfg          AIConfig
	systemPrompt string
	userPrompt   string
	maxTokens    int
}

func (f *fakeActionCompleter) CompleteChat(_ context.Context, cfg AIConfig, systemPrompt, userPrompt string, maxTokens int) (string, error) {
	f.calls = append(f.calls, fakeActionCall{cfg: cfg, systemPrompt: systemPrompt, userPrompt: userPrompt, maxTokens: maxTokens})
	if f.idx < len(f.replies) {
		r := f.replies[f.idx]
		f.idx++
		return r, nil
	}
	return "产出正文", nil
}

func TestAIProviderPresets(t *testing.T) {
	presets := AIProviderPresets()
	if len(presets) != 3 {
		t.Fatalf("应有 3 套预设, got %d", len(presets))
	}
	byID := map[string]AIProviderPreset{}
	for _, p := range presets {
		byID[p.ID] = p
		if p.BaseURL != "" {
			if _, err := ValidateAIBaseURL(p.BaseURL); err != nil {
				t.Fatalf("预设 %s 的地址应通过安全校验: %v", p.ID, err)
			}
		}
	}
	if byID["ollama"].BaseURL != "http://127.0.0.1:11434/v1" || byID["ollama"].RequiresAPIKey {
		t.Fatalf("ollama 预设不符: %+v", byID["ollama"])
	}
	if byID["lm_studio"].BaseURL != "http://127.0.0.1:1234/v1" || byID["lm_studio"].RequiresAPIKey {
		t.Fatalf("lm_studio 预设不符: %+v", byID["lm_studio"])
	}
	if _, ok := byID["openai_compat"]; !ok {
		t.Fatalf("缺自定义 OpenAI 兼容预设: %+v", presets)
	}
	if !IsLoopbackBaseURL("http://127.0.0.1:11434/v1") || !IsLoopbackBaseURL("http://localhost:1234/v1") {
		t.Fatal("环回地址应判定为本机")
	}
	if IsLoopbackBaseURL("https://api.openai.com/v1") || IsLoopbackBaseURL("::bad") {
		t.Fatal("公网/非法地址不应判定为本机环回")
	}
}

func TestStripThinkTags(t *testing.T) {
	cases := []struct{ in, want string }{
		{"<think>想一想</think>最终答案", "最终答案"},
		{"<THINK>推理</THINK>正文", "正文"},
		{"前言<think>推理</think>后文", "前言后文"},
		{"<think>第一段</think>中间<think>第二段</think>尾巴", "中间尾巴"},
		{"<think>没写完的思考\n全部丢弃", ""},
		{"</think>截断开头的残余", "截断开头的残余"},
		{"没有思考标签的普通正文", "没有思考标签的普通正文"},
		{"  <think>\n多行\n推理\n</think>\n\n真正正文  ", "真正正文"},
		{"正文<think>未闭合", "正文"},
	}
	for _, tc := range cases {
		if got := StripThinkTags(tc.in); got != tc.want {
			t.Fatalf("StripThinkTags(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func testActionConfig() AIConfig {
	return AIConfig{
		Enabled: true, BaseURL: "http://127.0.0.1:11434/v1", Model: "test-model",
		TimeoutSec: 10, ContextWindow: AIModelDefaultContext, ReasoningEffort: AIReasoningOff,
	}
}

func TestRunAIActionSummarizeAndKeyPoints(t *testing.T) {
	fake := &fakeActionCompleter{replies: []string{"<think>心里想想</think>这是总结正文"}}
	res, err := RunAIAction(context.Background(), fake, testActionConfig(), AIActionRequest{Action: AIFeatureSummarize, Input: "长文正文"})
	if err != nil {
		t.Fatalf("summarize 失败: %v", err)
	}
	if res.Output != "这是总结正文" || res.Model != "test-model" || res.Action != AIFeatureSummarize {
		t.Fatalf("summarize 结果不符: %+v", res)
	}
	if len(fake.calls) != 1 || fake.calls[0].cfg.ReasoningEffort != "" {
		t.Fatalf("推理强度 off 时不应把冲突参数传给客户端: %+v", fake.calls)
	}
	if !strings.Contains(fake.calls[0].systemPrompt, "总结") {
		t.Fatalf("summarize 系统提示应要求总结: %s", fake.calls[0].systemPrompt)
	}

	fake2 := &fakeActionCompleter{replies: []string{"- 要点一\n- 要点二"}}
	res, err = RunAIAction(context.Background(), fake2, testActionConfig(), AIActionRequest{Action: AIFeatureKeyPoints, Input: "另一篇长文"})
	if err != nil || !strings.HasPrefix(res.Output, "- 要点一") {
		t.Fatalf("key_points 结果不符: %+v err=%v", res, err)
	}
	if !strings.Contains(fake2.calls[0].systemPrompt, "要点") {
		t.Fatalf("key_points 系统提示应要求结构化要点: %s", fake2.calls[0].systemPrompt)
	}
}

func TestRunAIActionTranslateAutoAndExplicit(t *testing.T) {
	fake := &fakeActionCompleter{}
	if _, err := RunAIAction(context.Background(), fake, testActionConfig(), AIActionRequest{Action: AIFeatureTranslate, Input: "这是一段中文文本"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fake.calls[0].systemPrompt, "英文") {
		t.Fatalf("中文原文应自动译为英文: %s", fake.calls[0].systemPrompt)
	}
	fake2 := &fakeActionCompleter{}
	if _, err := RunAIAction(context.Background(), fake2, testActionConfig(), AIActionRequest{Action: AIFeatureTranslate, Input: "This is an English text"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fake2.calls[0].systemPrompt, "简体中文") {
		t.Fatalf("英文原文应自动译为简体中文: %s", fake2.calls[0].systemPrompt)
	}
	fake3 := &fakeActionCompleter{}
	if _, err := RunAIAction(context.Background(), fake3, testActionConfig(), AIActionRequest{Action: AIFeatureTranslate, Input: "中文文本", TargetLang: "ja"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fake3.calls[0].systemPrompt, "日文") {
		t.Fatalf("显式 ja 应译为日文: %s", fake3.calls[0].systemPrompt)
	}
	if _, err := RunAIAction(context.Background(), fake, testActionConfig(), AIActionRequest{Action: AIFeatureTranslate, Input: "文本", TargetLang: "xx"}); err == nil {
		t.Fatal("非法目标语种应在请求前被拒绝")
	}
}

func TestRunAIActionLongTextMapReduce(t *testing.T) {
	cfg := testActionConfig()
	cfg.ContextWindow = 1024 // 预算钳到下限 3000 码点
	budget := PromptRuneBudget(cfg.ContextWindow)
	para := strings.Repeat("这是第一段正文，包含关键数字四十二。", 80)
	input := strings.Join([]string{para, para, para}, "\n\n") // 约 4000+ 码点，必分块
	if len([]rune(input)) <= budget {
		t.Fatalf("测试输入须超过预算: runes=%d budget=%d", len([]rune(input)), budget)
	}
	fake := &fakeActionCompleter{replies: []string{"分段摘要一", "分段摘要二", "最终完整总结"}}
	res, err := RunAIAction(context.Background(), fake, cfg, AIActionRequest{Action: AIFeatureSummarize, Input: input})
	if err != nil {
		t.Fatalf("长文总结失败: %v", err)
	}
	if res.Output != "最终完整总结" {
		t.Fatalf("应走 reduce 汇总, got %q", res.Output)
	}
	if len(fake.calls) < 3 {
		t.Fatalf("长文应分块多次调用, calls=%d", len(fake.calls))
	}
	if !strings.Contains(fake.calls[len(fake.calls)-1].systemPrompt, "合并") {
		t.Fatalf("最后一次调用应为 reduce: %s", fake.calls[len(fake.calls)-1].systemPrompt)
	}
	// 每块 user 输入不得超过预算（reduce 输入允许拼接，由第二次校验兜底）。
	for i, c := range fake.calls[:len(fake.calls)-1] {
		if len([]rune(c.userPrompt)) > budget {
			t.Fatalf("第 %d 块超过预算: %d > %d", i, len([]rune(c.userPrompt)), budget)
		}
	}
	// ctx 取消应立刻中止，不再发后续请求。
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	before := len(fake.calls)
	if _, err := RunAIAction(ctx, fake, cfg, AIActionRequest{Action: AIFeatureSummarize, Input: input}); err == nil {
		t.Fatal("已取消的 ctx 应报错")
	}
	if len(fake.calls) != before {
		t.Fatal("取消后不应再发网络请求")
	}
	// 翻译长文逐块拼接不做汇总改写。
	fakeT := &fakeActionCompleter{replies: []string{"译文一", "译文二"}}
	resT, err := RunAIAction(context.Background(), fakeT, cfg, AIActionRequest{Action: AIFeatureTranslate, Input: input, TargetLang: "en"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(resT.Output, "译文一") || !strings.Contains(resT.Output, "译文二") {
		t.Fatalf("翻译长文应按块拼接: %q", resT.Output)
	}
}

func TestRunAIActionValidation(t *testing.T) {
	fake := &fakeActionCompleter{}
	if _, err := RunAIAction(context.Background(), fake, testActionConfig(), AIActionRequest{Action: "chat", Input: "文本"}); err == nil {
		t.Fatal("未知动作应拒绝")
	}
	if _, err := RunAIAction(context.Background(), fake, testActionConfig(), AIActionRequest{Action: AIFeatureSummarize, Input: "  "}); err == nil {
		t.Fatal("空输入应拒绝")
	}
	cfg := testActionConfig()
	cfg.Model = ""
	if _, err := RunAIAction(context.Background(), fake, cfg, AIActionRequest{Action: AIFeatureSummarize, Input: "文本"}); err == nil {
		t.Fatal("空模型名应拒绝")
	}
	if len(fake.calls) != 0 {
		t.Fatal("校验失败不应发出任何请求")
	}
}

func TestResolveActionConfigFallbackChain(t *testing.T) {
	provider := AIProvider{ID: "p1", Name: "本机 Ollama", Kind: AIProviderKindOpenAICompat, BaseURL: "http://127.0.0.1:11434/v1",
		EnabledModels: []AIEnabledModel{{ID: "m-title"}, {ID: "m-action"}}}
	provider2 := AIProvider{ID: "p2", Name: "LM Studio", Kind: AIProviderKindOpenAICompat, BaseURL: "http://127.0.0.1:1234/v1",
		EnabledModels: []AIEnabledModel{{ID: "m-other"}}}
	settings := AISettings{
		Version:   AISettingsVersion,
		Providers: []AIProvider{provider, provider2},
		Features: map[string]AIFeatureBinding{
			AIFeatureTitleSummary: {Enabled: true, ProviderID: "p1", Model: "m-title"},
			AIFeatureSummarize:    {Enabled: true, ProviderID: "p1", Model: "m-action"},
		},
	}
	cfg, err := settings.ResolveActionConfig(AIFeatureSummarize)
	if err != nil || cfg.Model != "m-action" || !cfg.Enabled {
		t.Fatalf("动作自身绑定优先: cfg=%+v err=%v", cfg, err)
	}
	cfg, err = settings.ResolveActionConfig(AIFeatureTranslate)
	if err != nil || cfg.Model != "m-title" {
		t.Fatalf("未绑定动作应回落 title_summary: cfg=%+v err=%v", cfg, err)
	}
	// 删掉全部绑定回落到首个带启用模型的提供方。
	settings.Features = map[string]AIFeatureBinding{}
	cfg, err = settings.ResolveActionConfig(AIFeatureKeyPoints)
	if err != nil || cfg.Model != "m-title" {
		t.Fatalf("无绑定应回落首个启用模型: cfg=%+v err=%v", cfg, err)
	}
	if _, err := (AISettings{Providers: []AIProvider{}}).ResolveActionConfig(AIFeatureSummarize); err == nil {
		t.Fatal("完全未配置时应明确报错")
	}
	if _, err := settings.ResolveActionConfig("bogus"); err == nil {
		t.Fatal("未知动作应报错")
	}
}

func TestValidateDeterministicGuards(t *testing.T) {
	forbidden := []string{"ai_summary", "ai_title_status", "ocr_status", "blurhash", "dominant_colors", "embedding", "caption", "transcript", "items.ai_summary", "AI_SUMMARY"}
	for _, f := range forbidden {
		if !IsDeterministicFieldForbidden(f) {
			t.Fatalf("%s 应被判定为禁止字段", f)
		}
		if err := ValidateDeterministicFields([]string{f}); err == nil {
			t.Fatalf("%s 应被拒绝", f)
		}
	}
	for _, ok := range []string{"title", "tag", "kind", "created_at", "ai", "color"} {
		if IsDeterministicFieldForbidden(ok) {
			t.Fatalf("%s 不应被误伤", ok)
		}
	}
	if err := ValidateDeterministicFilter("标题包含周报 且 blurhash 为空"); err == nil {
		t.Fatal("表达式内引用 blurhash 应拒绝")
	}
	if err := ValidateDeterministicFilter("sql like '%ai_summary%'"); err == nil {
		t.Fatal("表达式内引用 ai_summary 应拒绝")
	}
	if err := ValidateDeterministicFilter("周报 标题 标签"); err != nil {
		t.Fatalf("普通关键词不应误伤: %v", err)
	}
	rule := validTestRule()
	rule.Scope.Tags = []string{"ai_summary"}
	if err := ValidateAIRule(rule); err == nil || !strings.Contains(err.Error(), "异步衍生字段") {
		t.Fatalf("规则引用衍生字段应被拒绝: %v", err)
	}
	rule = validTestRule()
	if err := ValidateAIRule(rule); err != nil {
		t.Fatalf("合法规则不应误伤: %v", err)
	}
}
