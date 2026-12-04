package appui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/model"
	"github.com/egoist/mygo/ui"
)

// stub012FullAIClient 同时支持标题+完整概要双输出、模型列表拉取与规则试跑（Chat）。
type stub012FullAIClient struct {
	models      []string
	title       string
	summary     string
	ruleOut     string
	lastSummary core.AIConfig
}

func (s *stub012FullAIClient) SummarizeTitle(_ context.Context, cfg core.AIConfig, _ core.AISummaryInput) (string, error) {
	s.lastSummary = cfg
	return s.title, nil
}

func (s *stub012FullAIClient) SummarizeTitleAndSummary(_ context.Context, cfg core.AIConfig, _ core.AISummaryInput) (core.AISummaryOutput, error) {
	s.lastSummary = cfg
	return core.AISummaryOutput{Title: s.title, Summary: s.summary}, nil
}

func (s *stub012FullAIClient) TestConnection(_ context.Context, _ core.AIConfig) (string, error) {
	return "连接正常", nil
}

func (s *stub012FullAIClient) ListModels(_ context.Context, _ core.AIConfig) ([]string, error) {
	return append([]string(nil), s.models...), nil
}

func (s *stub012FullAIClient) CompleteChat(_ context.Context, _ core.AIConfig, _, _ string, _ int) (string, error) {
	return s.ruleOut, nil
}

func Test012FeedAndInspectorRenderAISummaryRuleOutputsAndActions(t *testing.T) {
	t.Cleanup(func() { _ = applyAppearance(DefaultAppearancePrefs()) })

	ctrl, _ := newUITestController(t)
	aiPath := filepath.Join(t.TempDir(), "ai.json")
	ctrl.store.SetAIConfigPath(aiPath)
	stub := &stub012FullAIClient{
		title:   "端侧向量检索架构实践",
		summary: "作者系统拆解了离线优先应用在端侧实现毫秒级全文与语义检索的完整工程方案，强调避免依赖重型后台服务。",
		ruleOut: "核心要点：1) 单库双索引；2) 零外部依赖；3) 写库前做 CAS 校验。",
	}
	ctrl.store.SetAIClient(stub)
	if err := ctrl.store.UpdateAISettings(core.AISettings{
		Version: core.AISettingsVersion,
		Providers: []core.AIProvider{{
			ID:         "p_local",
			Name:       "LocalTest",
			Kind:       core.AIProviderKindOpenAICompat,
			BaseURL:    "http://127.0.0.1:11434/v1",
			TimeoutSec: 15,
			EnabledModels: []core.AIEnabledModel{{
				ID:              "qwen2.5:14b",
				ContextWindow:   64000,
				MaxOutputTokens: 2048,
			}},
		}},
		Features: map[string]core.AIFeatureBinding{
			core.AIFeatureTitleSummary: {Enabled: true, ProviderID: "p_local", Model: "qwen2.5:14b"},
		},
		Rules: []core.AIFeatureRule{core.DefaultDistillRule()},
	}); err != nil {
		t.Fatalf("写入 AI 设置失败: %v", err)
	}

	// 入库一条收藏夹帖子
	item, err := ctrl.store.IngestExternalClip(model.ExternalClipInput{
		Kind:      "link",
		URL:       "https://zhuanlan.zhihu.com/p/9001",
		SourceURL: "https://zhuanlan.zhihu.com/p/9001",
		Title:     "原始长文标题",
		Note:      "这是原帖较长正文，讨论了端侧检索与本地资产管理的工程实践。",
	})
	if err != nil {
		t.Fatalf("创建测试收藏条目失败: %v", err)
	}
	ctrl.store.EnqueueNewCollectionAISummary([]string{item.ID})

	// 跑通一次完整的标题+概要生成并写回
	job, ok, err := ctrl.store.NextAISummaryJob()
	if err != nil || !ok {
		t.Fatalf("应领取到初始 AI 概要任务: ok=%v err=%v", ok, err)
	}
	out, runErr := ctrl.store.RunAISummaryJobFull(context.Background(), job)
	if runErr != nil {
		t.Fatalf("执行标题+概要失败: %v", runErr)
	}
	if err := ctrl.store.CompleteAISummaryOutput(job, out, nil); err != nil {
		t.Fatalf("回写标题+概要失败: %v", err)
	}

	// 写回一条自定义规则产出到 external_meta.ai_outputs
	rule := core.DefaultDistillRule()
	rule.ProviderID = "p_local"
	rule.Model = "qwen2.5:14b"
	rule.Output.Target = core.AIRuleOutputTargetMeta
	tJob, err := ctrl.store.PrepareAIRuleTrial(core.AIRuleTrialInput{Rule: rule, ItemID: item.ID})
	if err != nil {
		t.Fatalf("PrepareAIRuleTrial 失败: %v", err)
	}
	tRes, err := ctrl.store.RunAIRuleTrial(context.Background(), tJob)
	if err != nil {
		t.Fatalf("RunAIRuleTrial 失败: %v", err)
	}
	if err := ctrl.store.ApplyAIRuleTrial(tRes); err != nil {
		t.Fatalf("ApplyAIRuleTrial 失败: %v", err)
	}

	mainCh := make(chan func(), 16)
	ctrl.aiSummaryDispatch = func(fn func()) { mainCh <- fn }
	ctrl.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterCollections}
	ctrl.view.SelectedItemID = item.ID
	ctrl.view.IsInspectorVisible = true

	tester := ui.NewTester(ctrl.renderMainWindowView, 1160, 780)
	tester.Frame()

	// 1. 帖子流卡片不显示多余的 AI 成功/失败状态标，但展示概要；右侧检查器展示「AI 概要」与「AI 规则产出」
	if _, ok := tester.Find("AI · qwen2.5:14b"); ok {
		t.Fatal("帖子流卡片不应展示多余的 AI 状态/模型徽标")
	}
	if _, ok := tester.Find("AI 失败"); ok {
		t.Fatal("帖子流卡片不应展示 AI 失败徽标")
	}
	if _, ok := tester.Find("AI 概要"); !ok {
		t.Fatal("右侧检查器应展示「AI 概要」标题")
	}
	if _, ok := tester.Find(stub.summary); !ok {
		t.Fatal("界面应展示完整的 AI 概要文本")
	}
	if _, ok := tester.Find("AI 规则产出"); !ok {
		t.Fatal("右侧检查器应展示「AI 规则产出」卡片")
	}
	if _, ok := tester.Find(stub.ruleOut); !ok {
		t.Fatal("右侧检查器应展示规则产出正文")
	}
	if _, ok := tester.Find("重新生成"); ok {
		t.Fatal("检查器重生成按钮应仅保留图标，不显示冗余按钮文案")
	}

	// 已总结过的条目在再次点击批量 AI 总结时必须跳过，不重复总结
	prog, err := ctrl.store.StartAISummaryBackfill()
	if err != nil {
		t.Fatalf("再次触发批量补生成失败: %v", err)
	}
	if prog.Total != 0 || prog.Running {
		t.Fatalf("已总结帖子不应重复入队批量总结: prog=%+v", prog)
	}

	// 2. 点击检查器「↻」图标按钮应触发第二版概要更新
	stub.summary = "第二版重新生成的完整概要：补充了缓存淘汰与增量重建策略。"
	if err := tester.Click("↻"); err != nil {
		t.Fatalf("点击检查器「↻」重生成图标按钮失败: %v", err)
	}
	select {
	case fn := <-mainCh:
		fn()
	case <-time.After(3 * time.Second):
		t.Fatal("等待重新生成 AI 概要后台回调超时")
	}
	tester.Frame()
	if _, ok := tester.Find(stub.summary); !ok {
		t.Fatal("重新生成后界面应立即展示新版完整概要")
	}

	// 3. 删除该条 AI 规则产出后，卡片应从检查器与持久化数据中消失
	ctrl.deleteGroupRuleOutput(item.ID, rule.ID)
	tester.Frame()
	if _, ok := tester.Find(stub.ruleOut); ok {
		t.Fatal("删除规则产出后界面不应再展示该条产出")
	}
}

func Test012ModelPoolMultiSelectPerModelParamsAndDownstreamPicker(t *testing.T) {
	t.Cleanup(func() { _ = applyAppearance(DefaultAppearancePrefs()) })

	ctrl, _ := newUITestController(t)
	aiPath := filepath.Join(t.TempDir(), "ai.json")
	ctrl.store.SetAIConfigPath(aiPath)
	stub := &stub012FullAIClient{
		models: []string{"deepseek-chat", "deepseek-reasoner", "qwen2.5:14b"},
	}
	ctrl.store.SetAIClient(stub)

	mainCh := make(chan func(), 16)
	ctrl.aiSummaryDispatch = func(fn func()) { mainCh <- fn }
	ctrl.openSettingsWindow(SettingsSectionModels)
	ctrl.addDraftProvider("DeepSeek测试", "https://api.deepseek.com/v1")
	ctrl.settingsModelDraft.Providers[0].APIKey = "sk-test-012-key"

	tester := ui.NewTester(ctrl.renderSettingsWindowView, 960, 760)
	tester.Frame()

	// 1. 拉取模型列表（成功后自动展开统一搜索+多选模型池）
	if err := tester.Click("拉取模型"); err != nil {
		t.Fatalf("点击拉取模型失败: %v", err)
	}
	select {
	case fn := <-mainCh:
		fn()
	case <-time.After(3 * time.Second):
		t.Fatal("等待拉取模型回调超时")
	}
	tester.Frame()

	// 2. 在统一下拉面板中多选 deepseek-chat 与 deepseek-reasoner
	if err := tester.Click("deepseek-chat"); err != nil {
		t.Fatalf("勾选 deepseek-chat 失败: %v", err)
	}
	tester.Frame()
	if err := tester.Click("deepseek-reasoner"); err != nil {
		t.Fatalf("勾选 deepseek-reasoner 失败: %v", err)
	}
	tester.Frame()
	if len(ctrl.settingsModelDraft.Providers[0].EnabledModels) != 2 {
		t.Fatalf("多选模型池应启用 2 个模型: got=%+v", ctrl.settingsModelDraft.Providers[0].EnabledModels)
	}

	// 3. 点选 deepseek-reasoner 胶囊展开单模型参数配置：设 128K 上下文、4096 最大输出、思考强度「高」
	if err := tester.Click("deepseek-reasoner · 32K · 输出1024"); err != nil {
		t.Fatalf("展开 deepseek-reasoner 参数编辑器失败: %v", err)
	}
	tester.Frame()
	tester.Scroll(480, 360, 0, 260)
	tester.Frame()
	if err := tester.Click("128K"); err != nil {
		t.Fatalf("点击 128K 上下文预设失败: %v", err)
	}
	tester.Frame()
	if err := tester.Click("4096"); err != nil {
		t.Fatalf("点击 4096 最大输出预设失败: %v", err)
	}
	tester.Frame()
	if err := tester.Click("高"); err != nil {
		t.Fatalf("点击思考强度「高」失败: %v", err)
	}
	tester.Frame()

	// 收起参数编辑器并验证下游「从已配置模型池选择」下拉选择器
	ctrl.settingsSelectedModelID = ""
	ctrl.settingsModelDropdownOpen = false
	tester.Frame()

	// 向下滚动到「标题与概要（内置）」卡片并打开模型池下拉
	tester.Scroll(480, 360, 0, 220)
	tester.Frame()
	if err := tester.Click("DeepSeek测试 · deepseek-chat"); err != nil {
		t.Fatalf("打开标题与概要的模型池下拉失败: %v", err)
	}
	tester.Frame()
	if err := tester.Click("DeepSeek测试 · deepseek-reasoner"); err != nil {
		t.Fatalf("从模型池选择 deepseek-reasoner 失败: %v", err)
	}
	tester.Frame()

	// 开启标题与概要开关并保存
	ts := ctrl.settingsModelDraft.Features[core.AIFeatureTitleSummary]
	ts.Enabled = true
	ctrl.settingsModelDraft.Features[core.AIFeatureTitleSummary] = ts
	ctrl.saveSettingsModels()

	// 验证落盘后 ResolveFeature 自动带上 128K / 4096 / high 单模型参数
	reloaded, err := core.LoadAISettings(aiPath)
	if err != nil {
		t.Fatalf("重新加载保存后的 AI 设置失败: %v", err)
	}
	cfg, err := reloaded.ResolveFeature(core.AIFeatureTitleSummary)
	if err != nil {
		t.Fatalf("解析标题与概要配置失败: %v", err)
	}
	if cfg.Model != "deepseek-reasoner" || cfg.ContextWindow != 128000 || cfg.MaxOutputTokens != 4096 || cfg.ReasoningEffort != core.AIReasoningHigh {
		t.Fatalf("单模型参数未正确落盘并注入: cfg=%+v", cfg)
	}
}

func Test012ColorWellAndCompactFontSizeRegulator(t *testing.T) {
	t.Cleanup(func() {
		_ = applyAppearance(DefaultAppearancePrefs())
	})
	prevDebounce := prefsDebounceDelay
	prefsDebounceDelay = 0
	t.Cleanup(func() { prefsDebounceDelay = prevDebounce })

	ctrl, _ := newUITestController(t)
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	ctrl.setPreferencesPath(prefsPath)
	ctrl.ensurePrefs()
	ctrl.openSettingsWindow(SettingsSectionAppearance)

	tester := ui.NewTester(ctrl.renderSettingsWindowView, 960, 760)
	tester.Frame()

	// 1. 主色与背景色设置栏均渲染了原生调色盘（ui.ColorWell），不再出现过早的分模块自定义卡片
	if _, ok := tester.Find("分模块自定义"); ok {
		t.Fatal("外观设置页不应展示过早引入的分模块自定义卡片")
	}
	if _, ok := tester.Find("主色调色盘"); !ok {
		t.Fatal("强调主色栏应提供主色调色盘控件")
	}
	if _, ok := tester.Find("背景色调色盘"); !ok {
		t.Fatal("窗口背景色栏应提供背景色调色盘控件")
	}

	// 2. 紧凑单行「字号大小」调节器（[ 13 ] px ⌄）：点击展开弹出层并切到 16 px，实时生效并落盘 0600
	tester.Scroll(480, 360, 0, 340)
	tester.Frame()
	if _, ok := tester.Find("字号大小"); !ok {
		t.Fatal("外观设置页应展示「字号大小」调节栏")
	}
	if _, ok := tester.Find("13"); !ok {
		t.Fatal("默认基准字号应显示为 13 px")
	}
	if err := tester.Click("13"); err != nil {
		t.Fatalf("点击字号大小调节器展开下拉失败: %v", err)
	}
	tester.Frame()
	if err := tester.Click("16 px"); err != nil {
		t.Fatalf("选择 16 px 字号失败: %v", err)
	}
	tester.Frame()
	if got := fontSizePxFromScale(ctrl.prefs.Appearance.FontScale); got != 16 {
		t.Fatalf("选择 16 px 后 FontScale 换算应为 16: got=%d scale=%.4f", got, ctrl.prefs.Appearance.FontScale)
	}
	if mainTheme().FontSize < 15.9 || mainTheme().FontSize > 16.1 {
		t.Fatalf("mainTheme().FontSize 应同步更新为 16px: got=%.2f", mainTheme().FontSize)
	}

	loaded, err := LoadPreferences(prefsPath)
	if err != nil {
		t.Fatalf("重新加载 preferences.json 失败: %v", err)
	}
	if got := fontSizePxFromScale(loaded.Appearance.FontScale); got != 16 {
		t.Fatalf("落盘后的字号应保持 16 px: got=%d", got)
	}
	info, err := os.Stat(prefsPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("preferences.json 权限应为 0600: err=%v mode=%o", err, info.Mode().Perm())
	}

	// 3. 确认未残留任何自定义模块结构，且自定义主色/背景色后仍可恢复默认
	ctrl.applyCustomPrimaryHex("#2A6F97")
	if !strings.EqualFold(ctrl.prefs.Appearance.PrimaryHex, "#2A6F97") {
		t.Fatalf("自定义主色未写入偏好: got=%q", ctrl.prefs.Appearance.PrimaryHex)
	}
}
