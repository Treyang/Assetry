package appui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/model"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// uiTestModelListerClient 同时实现 core.AIClient 与 core.AIModelLister，用于真实测试 store.FetchAIModels。
type uiTestModelListerClient struct {
	models []string
	err    error
	calls  int
}

func (c *uiTestModelListerClient) SummarizeTitle(_ context.Context, _ core.AIConfig, _ core.AISummaryInput) (string, error) {
	return "测试摘要", nil
}

func (c *uiTestModelListerClient) TestConnection(_ context.Context, _ core.AIConfig) (string, error) {
	return "ok", nil
}

func (c *uiTestModelListerClient) ListModels(_ context.Context, _ core.AIConfig) ([]string, error) {
	c.calls++
	if c.err != nil {
		return nil, c.err
	}
	return append([]string(nil), c.models...), nil
}

// uiTestTrialBackend 代理真实 LibraryStore，仅补全 Day 0 骨架中尚未合流的规则三段式试跑，
// 以验证 UI 层的 Prepare → Run（不写库）→ 预览 → Apply（含备注脏草稿拦截）/ Discard 完整闭环。
type uiTestTrialBackend struct {
	*core.LibraryStore
	mu           sync.Mutex
	prepareCalls int
	runCalls     int
	applyCalls   int
	appliedRes   []core.AIRuleTrialResult
	inScope      bool
	runOutput    string
}

func (b *uiTestTrialBackend) PrepareAIRuleTrial(input core.AIRuleTrialInput) (core.AIRuleTrialJob, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.prepareCalls++
	return core.AIRuleTrialJob{
		Rule:    input.Rule,
		ItemID:  input.ItemID,
		Model:   input.Rule.Model,
		InScope: b.inScope,
	}, nil
}

func (b *uiTestTrialBackend) RunAIRuleTrial(_ context.Context, job core.AIRuleTrialJob) (core.AIRuleTrialResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.runCalls++
	return core.AIRuleTrialResult{
		RuleID:   job.Rule.ID,
		RuleName: job.Rule.Name,
		ItemID:   job.ItemID,
		Model:    job.Model,
		Output:   b.runOutput,
		Target:   job.Rule.Output.Target,
		Format:   job.Rule.Output.Format,
		InScope:  job.InScope,
	}, nil
}

func (b *uiTestTrialBackend) ApplyAIRuleTrial(res core.AIRuleTrialResult) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.applyCalls++
	b.appliedRes = append(b.appliedRes, res)
	if res.Target == core.AIRuleOutputTargetNoteAppend {
		if it, ok := b.LibraryStore.ItemByID(res.ItemID); ok {
			b.LibraryStore.UpdateGroupNote(it.ID, strings.TrimSpace(it.Note+"\n"+res.Output))
		}
	}
	return nil
}

// TestSidebarAccountMenuSoftwareUpdateAndProfileSync 验证：
//  1. 侧栏底部原有 3 排按钮已移除，改为一行「本地账户卡片 + 最右侧软件更新图标」；
//  2. 点击账户卡片向上弹出圆角菜单（高于触发卡片、不被侧栏滚动区裁剪），包含账户头、设置（⌘,）、重新扫描、切换资产库…；
//  3. 库只读/离线时菜单内「重新扫描」置灰且说明不可用，Esc 收起菜单；
//  4. 点击最右侧软件更新图标或设置页「检查更新」，走 UnconfiguredUpdateService 如实提示未接入与当前版本；
//  5. 在设置窗「通用」修改本地账户档案后，主窗左下角卡片即时同步。
func TestSidebarAccountMenuSoftwareUpdateAndProfileSync(t *testing.T) {
	t.Cleanup(func() { _ = applyAppearance(DefaultAppearancePrefs()) })

	ctrl, _ := newUITestController(t)
	ctrl.ensurePrefs()
	ctrl.prefs.Account = AccountProfile{
		DisplayName: "秋老师",
		Initials:    "秋",
		AvatarTone:  "terracotta",
		Role:        "灵感策展",
		Email:       "qiu@local.dev",
	}
	ctrl.updateSvc = core.UnconfiguredUpdateService{Version: "v0.2.0-test"}

	mainTester := ui.NewTester(ctrl.renderMainWindowView, MainWindowWidth, MainWindowHeight)
	mainTester.Frame()

	// 旧 3 排按钮中的「顶部快捷栏」不应再出现在侧栏
	if _, ok := mainTester.Find("顶部快捷栏"); ok {
		t.Fatal("侧栏底部旧「顶部快捷栏」按钮应已移除")
	}

	triggerRect, ok := mainTester.Find("秋老师")
	if !ok {
		t.Fatal("侧栏底部应展示本地账户卡片「秋老师」")
	}

	// 1. 点击账户卡片弹出向上浮层菜单
	if err := mainTester.Click("秋老师"); err != nil {
		t.Fatalf("点击侧栏账户卡片失败: %v", err)
	}
	mainTester.Frame()
	if !ctrl.isAccountMenuOpen {
		t.Fatal("点击账户卡片后 isAccountMenuOpen 应为 true")
	}
	for _, want := range []string{"设置", "⌘,", "重新扫描", "切换资产库…"} {
		r, found := mainTester.Find(want)
		if !found {
			t.Fatalf("账户上弹菜单缺少 %q", want)
		}
		if r.Y+r.H > triggerRect.Y+4 {
			t.Errorf("账户上弹菜单项 %q 应向上弹出在触发卡片上方: item=%+v trigger=%+v", want, r, triggerRect)
		}
	}

	// 按 Esc 关闭菜单
	mainTester.Key(0, ui.KeyEscape)
	mainTester.Frame()
	if ctrl.isAccountMenuOpen {
		t.Fatal("按 Esc 后账户上弹菜单应收起")
	}

	// 2. 库只读时「重新扫描」置灰说明且不触发对账
	reconcileCalls := 0
	ctrl.reconcileOverride = func() (core.ReconcileResult, error) {
		reconcileCalls++
		return core.ReconcileResult{}, nil
	}
	ctrl.store.IsLibraryReadOnly = true
	if err := mainTester.Click("秋老师"); err != nil {
		t.Fatalf("再次点击账户卡片失败: %v", err)
	}
	mainTester.Frame()
	if _, ok := mainTester.Find("只读不可扫描"); !ok {
		t.Fatal("库只读时账户菜单「重新扫描」应给出「只读不可扫描」置灰说明")
	}
	_ = mainTester.Click("重新扫描")
	mainTester.Frame()
	if reconcileCalls != 0 {
		t.Fatalf("库只读时点击置灰的「重新扫描」不应触发对账: calls=%d", reconcileCalls)
	}
	ctrl.store.IsLibraryReadOnly = false
	ctrl.isAccountMenuOpen = false
	mainTester.Frame()

	// 3. 点击侧栏最右侧软件更新图标按钮：走 UnconfiguredUpdateService 如实反馈未接入与当前版本
	if err := mainTester.Click("↑"); err != nil {
		t.Fatalf("点击侧栏底部「软件更新」图标按钮失败: %v", err)
	}
	mainTester.Frame()
	if ctrl.updatePhase != core.UpdatePhaseUnconfigured {
		t.Fatalf("未接入更新服务时阶段应为 unconfigured: got=%s", ctrl.updatePhase)
	}
	if !strings.Contains(ctrl.view.MainBannerToast, "软件更新服务尚未接入") || !strings.Contains(ctrl.view.MainBannerToast, "v0.2.0-test") {
		t.Fatalf("主窗横幅应如实反馈未接入与当前版本: got=%q", ctrl.view.MainBannerToast)
	}
	if strings.Contains(ctrl.view.MainBannerToast, "已是最新") {
		t.Fatalf("未接入更新服务绝不能伪造「已是最新」: got=%q", ctrl.view.MainBannerToast)
	}

	// 4. 在独立设置窗「通用」编辑账户档案，主窗左下角卡片即时同步
	ctrl.openSettingsWindow(SettingsSectionGeneral)
	setTester := ui.NewTester(ctrl.renderSettingsWindowView, SettingsWindowWidth, SettingsWindowHeight)
	setTester.Frame()

	// 设置页同样显示当前版本与未接入状态
	if _, ok := setTester.Find("当前版本 v0.2.0-test"); !ok {
		t.Fatal("设置窗通用页应显示当前版本")
	}
	if _, ok := setTester.Find(ctrl.updateStatusText); !ok {
		t.Fatalf("设置窗通用页应同步展示软件更新状态文案 %q", ctrl.updateStatusText)
	}

	nameInput, ok := findInputByPlaceholder(setTester, "输入本地显示名称")
	if !ok {
		t.Fatal("设置窗通用页未找到本地显示名称输入框")
	}
	setTester.ClickAt(nameInput.Bounds.X+nameInput.Bounds.W/2, nameInput.Bounds.Y+nameInput.Bounds.H/2)
	setTester.Frame()
	setTester.Type("·设计室")
	setTester.Frame()

	mainTester.Frame()
	if _, ok := mainTester.Find("秋老师·设计室"); !ok {
		t.Fatalf("在设置窗修改本地账户名后主窗左下角卡片应即时同步: current=%q", ctrl.prefs.Account.DisplayName)
	}
}

// TestSettingsWindowFourSectionsAndNotchPrefsDriveNotchView 验证独立设置窗 4 分区切换，
// 以及「快捷栏」偏好开关真实驱动 notch.go 的悬停延迟、快记入口、最近收容架与整理小条行为。
func TestSettingsWindowFourSectionsAndNotchPrefsDriveNotchView(t *testing.T) {
	t.Cleanup(func() { _ = applyAppearance(DefaultAppearancePrefs()) })

	ctrl, _ := newUITestController(t)
	ctrl.ensurePrefs()
	ctrl.openSettingsWindow(SettingsSectionGeneral)

	setTester := ui.NewTester(ctrl.renderSettingsWindowView, SettingsWindowWidth, SettingsWindowHeight)
	setTester.Frame()

	for _, sec := range []struct {
		nav   string
		kind  SettingsSectionKind
		check string
	}{
		{"通用", SettingsSectionGeneral, "本地账户档案"},
		{"外观", SettingsSectionAppearance, "字号大小"},
		{"快捷栏", SettingsSectionNotch, "刘海视觉样式"},
		{"模型设置", SettingsSectionModels, "内容蒸馏与自定义规则"},
	} {
		if err := setTester.Click(sec.nav); err != nil {
			t.Fatalf("点击设置窗左侧导航 %q 失败: %v", sec.nav, err)
		}
		setTester.Frame()
		if ctrl.view.SettingsSection != sec.kind {
			t.Fatalf("点击 %q 后分区应为 %s: got=%s", sec.nav, sec.kind, ctrl.view.SettingsSection)
		}
		if _, ok := setTester.Find(sec.check); !ok {
			t.Fatalf("设置窗 %q 分区缺少预期内容 %q", sec.nav, sec.check)
		}
	}

	// 切回「快捷栏」分区：验证样式「暖炭经典」可用、「即将推出」标注，以及模块开关真实驱动 notch.go
	if err := setTester.Click("快捷栏"); err != nil {
		t.Fatalf("切回「快捷栏」失败: %v", err)
	}
	setTester.Frame()
	setTester.Scroll(480, 320, 0, 420)
	setTester.Frame()
	if _, ok := setTester.Find("暖炭经典"); !ok {
		t.Fatal("快捷栏设置应展示可用的「暖炭经典」样式")
	}
	if _, ok := setTester.Find("即将推出"); !ok {
		t.Fatal("快捷栏规划中的扩展样式应明确标注「即将推出」")
	}

	// 关闭「显示快记文字入口」「显示最近收容架」「收容后显示整理小条」并验证 notch.go 真实响应
	ctrl.prefs.Notch.ShowQuickText = false
	ctrl.prefs.Notch.ShowRecentShelf = false
	ctrl.prefs.Notch.ShowOrganizeHint = false
	ctrl.view.ExpandNotch(ctrl.store)

	notchTester := ui.NewTester(ctrl.renderNotchView, NotchCanvasWidth, NotchCanvasHeight)
	notchTester.Frame()
	if _, ok := notchTester.Find("记笔记"); ok {
		t.Fatal("关闭 ShowQuickText 后顶部刘海不应再渲染「记笔记」入口")
	}
	if _, ok := notchTester.Find("这里还没有素材，拖张截图进来或点上方「粘贴剪贴板」试试"); ok {
		t.Fatal("关闭 ShowRecentShelf 后顶部刘海不应再渲染最近收容架")
	}
	// 关闭 ShowOrganizeHint 后，从刘海入库不切到 NotchOrganizeToast
	item := ctrl.store.IngestTextOrURL("测试关闭整理小条", true)
	ctrl.afterIngest(item, true)
	if ctrl.view.NotchState.Kind == NotchOrganizeToast {
		t.Fatalf("关闭 ShowOrganizeHint 后收容不应弹出整理小条: state=%+v", ctrl.view.NotchState)
	}

	// 关闭 HoverExpand：悬停药丸超过 500ms 也不自动展开
	ctrl.prefs.Notch.HoverExpand = false
	ctrl.view.ForceCollapseNotch()
	notchTester.Frame()
	notchTester.Move(NotchCanvasWidth/2, 4)
	notchTester.Advance(500 * time.Millisecond)
	notchTester.Frame()
	if ctrl.view.NotchState.Kind != NotchCollapsed {
		t.Fatalf("关闭 HoverExpand 后悬停药丸不应自动展开: state=%+v", ctrl.view.NotchState)
	}
}

// TestModelSettingsFetchModelsCustomRulesAndThreeStageTrial 验证：
//  1. 注入实现 core.AIModelLister 的测试客户端，点击「拉取模型」异步拉回模型列表、支持搜索过滤、点选绑定与手动输入兜底，
//     且 BaseURL 变更后展示重新拉取提示；
//  2. 内置「内容蒸馏」不可删除；「+ 新建自定义规则」支持新增、编辑作用域/产出位置/样式与删除；
//  3. 单条三段式试跑（Prepare → Run 不写库 → 预览结果与作用域提示 → 写入到条目 / 丢弃）；
//  4. 备注脏草稿拦截：产出为 note_append 且主窗检查器正聚焦编辑该条目备注时，阻止写入并明确提示，退出编辑后写入成功。
func TestModelSettingsFetchModelsCustomRulesAndThreeStageTrial(t *testing.T) {
	t.Cleanup(func() { _ = applyAppearance(DefaultAppearancePrefs()) })

	ctrl, _ := newUITestController(t)
	ctrl.store.SetAIConfigPath(t.TempDir() + "/ai-config.json")

	lister := &uiTestModelListerClient{
		models: []string{"deepseek-chat", "deepseek-reasoner", "qwen2.5:14b"},
	}
	ctrl.store.SetAIClient(lister)

	trialBackend := &uiTestTrialBackend{
		LibraryStore: ctrl.store,
		inScope:      false,
		runOutput:    "- 核心结论：本地优先与解耦存储\n- 下一步：确认后追加到备注",
	}
	ctrl.aiBackendOverride = trialBackend

	// 入库 1 条本地素材并选中，作为默认试跑目标
	sample := ctrl.store.IngestTextOrURL("原始条目笔记内容", false)
	if sample == nil {
		t.Fatal("入库试跑样本失败")
	}
	ctrl.view.SelectedItemID = sample.ID
	if grp, ok := ctrl.store.GroupForItem(sample.ID); ok {
		ctrl.syncInspectorGroupDrafts(&grp)
	}

	mainCh := make(chan func(), 16)
	ctrl.aiSummaryDispatch = func(fn func()) { mainCh <- fn }

	ctrl.openSettingsWindow(SettingsSectionModels)
	tester := ui.NewTester(ctrl.renderSettingsWindowView, SettingsWindowWidth, SettingsWindowHeight)
	tester.Frame()

	// 1. 新增提供方并配置 BaseURL，点击「拉取模型」
	if err := tester.Click("+ 新增提供方"); err != nil {
		t.Fatalf("点击「+ 新增提供方」失败: %v", err)
	}
	tester.Frame()
	ctrl.settingsModelDraft.Providers[0].Name = "Magpie 中转"
	ctrl.settingsModelDraft.Providers[0].BaseURL = "http://127.0.0.1:41630/v1"
	tester.Frame()

	if err := tester.Click("拉取模型"); err != nil {
		t.Fatalf("点击「拉取模型」失败: %v", err)
	}
	select {
	case fn := <-mainCh:
		fn()
	case <-time.After(3 * time.Second):
		t.Fatal("等待「拉取模型」异步回调超时")
	}
	tester.Frame()

	if lister.calls != 1 {
		t.Fatalf("应真实调用 1 次 AIModelLister.ListModels: got=%d", lister.calls)
	}
	if _, ok := tester.Find("已拉取 3 个可用模型"); !ok {
		t.Fatalf("拉取模型后应提示数量: status=%q", ctrl.settingsModelFetchText)
	}

	// 关键词搜索过滤 + 点击选择模型
	searchIn, ok := findInputByPlaceholder(tester, "搜索模型名称…")
	if !ok {
		t.Fatal("未找到模型搜索过滤输入框")
	}
	tester.ClickAt(searchIn.Bounds.X+searchIn.Bounds.W/2, searchIn.Bounds.Y+searchIn.Bounds.H/2)
	tester.Frame()
	tester.Type("reasoner")
	tester.Frame()
	if _, ok := tester.Find("deepseek-reasoner"); !ok {
		t.Fatal("搜索过滤后应展示匹配的 deepseek-reasoner")
	}
	if _, ok := tester.Find("qwen2.5:14b"); ok {
		t.Fatal("搜索过滤后不应展示不匹配的 qwen2.5:14b")
	}
	if err := tester.Click("deepseek-reasoner"); err != nil {
		t.Fatalf("点击选择 deepseek-reasoner 失败: %v", err)
	}
	tester.Frame()
	if got := ctrl.settingsModelDraft.Features[core.AIFeatureTitleSummary].Model; got != "deepseek-reasoner" {
		t.Fatalf("点击拉取的模型后应绑定到标题总结: got=%q", got)
	}

	// BaseURL 与缓存不一致时应提示重新拉取
	ctrl.settingsModelDraft.Providers[0].BaseURL = "http://127.0.0.1:11434/v1"
	tester.Frame()
	if _, ok := tester.Find("当前接口地址与上次拉取模型时的地址不一致，建议重新点击「拉取模型」。"); !ok {
		t.Fatal("BaseURL 与模型缓存不一致时应提示重新拉取")
	}

	// 手动输入模型名兜底
	tester.Scroll(480, 320, 0, 420)
	tester.Frame()
	manualIn, ok := findInputByPlaceholder(tester, "deepseek-chat / qwen2.5:7b")
	if !ok {
		t.Fatal("未找到标题总结手动输入模型名兜底框")
	}
	tester.ClickAt(manualIn.Bounds.X+manualIn.Bounds.W/2, manualIn.Bounds.Y+manualIn.Bounds.H/2)
	tester.Frame()
	tester.Type("-manual")
	tester.Frame()
	if got := ctrl.settingsModelDraft.Features[core.AIFeatureTitleSummary].Model; got != "deepseek-reasoner-manual" {
		t.Fatalf("手动输入模型名兜底未生效: got=%q", got)
	}

	// 2. 内置「内容蒸馏」不可删除；新建自定义规则并配置为 note_append
	tester.Scroll(480, 320, 0, 520)
	tester.Frame()
	if _, ok := tester.Find("内容蒸馏 · 内置"); !ok {
		t.Fatal("规则列表应包含内置「内容蒸馏」")
	}
	if _, ok := tester.Find("删除规则"); ok {
		t.Fatal("选中内置「内容蒸馏」时绝不能显示「删除规则」按钮")
	}

	if err := tester.Click("+ 新建自定义规则"); err != nil {
		t.Fatalf("点击「+ 新建自定义规则」失败: %v", err)
	}
	tester.Frame()
	if len(ctrl.settingsModelDraft.Rules) != 2 {
		t.Fatalf("新建自定义规则后应共有 2 条规则: got=%d", len(ctrl.settingsModelDraft.Rules))
	}
	if _, ok := tester.Find("删除规则"); !ok {
		t.Fatal("选中自定义规则时应展示「删除规则」按钮")
	}

	// 将自定义规则产出位置切换为「追加到备注」并校验字段生效
	tester.Scroll(480, 320, 0, 480)
	tester.Frame()
	if err := tester.Click("追加到备注"); err != nil {
		t.Fatalf("点击「追加到备注」失败: %v", err)
	}
	tester.Frame()
	customRule := ctrl.settingsModelDraft.Rules[1]
	if customRule.Output.Target != core.AIRuleOutputTargetNoteAppend {
		t.Fatalf("自定义规则产出位置应切换为 note_append: got=%q", customRule.Output.Target)
	}

	// 3. 三段式试跑：Prepare → Run（不写库）→ 预览卡片（含不在作用域提醒）
	tester.Scroll(480, 320, 0, 320)
	tester.Frame()
	if err := tester.Click("单条试跑"); err != nil {
		t.Fatalf("点击「单条试跑」失败: %v", err)
	}
	select {
	case fn := <-mainCh:
		fn()
	case <-time.After(3 * time.Second):
		t.Fatal("等待单条试跑 RunAIRuleTrial 回调超时")
	}
	tester.Frame()

	if trialBackend.prepareCalls != 1 || trialBackend.runCalls != 1 || trialBackend.applyCalls != 0 {
		t.Fatalf("试跑预览阶段必须只调用 Prepare 与 Run 且绝不写库: prepare=%d run=%d apply=%d",
			trialBackend.prepareCalls, trialBackend.runCalls, trialBackend.applyCalls)
	}
	tester.Scroll(480, 320, 0, 260)
	tester.Frame()
	if _, ok := tester.Find("试跑结果预览"); !ok {
		t.Fatal("试跑完成后应展示「试跑结果预览」面板")
	}
	if _, ok := tester.Find("提示：该条目不在当前规则的作用域范围内，请确认后再决定是否写入。"); !ok {
		t.Fatal("条目标记为不在作用域内时应在预览卡展示作用域提示")
	}

	// 4. 备注脏草稿拦截：检查器正聚焦编辑该条目备注时，点「写入到条目」必须拦截并提示，不调用 ApplyAIRuleTrial
	ctrl.inspNoteFocused = true
	if err := tester.Click("写入到条目"); err != nil {
		t.Fatalf("点击「写入到条目」失败: %v", err)
	}
	tester.Frame()
	if trialBackend.applyCalls != 0 {
		t.Fatalf("检查器正在编辑备注时绝不能覆盖写入: applyCalls=%d", trialBackend.applyCalls)
	}
	if !ctrl.settingsTrialStatusErr || !strings.Contains(ctrl.settingsTrialStatusText, "正在编辑该条目的备注草稿") {
		t.Fatalf("备注冲突拦截应给出明确中文提示: err=%v text=%q", ctrl.settingsTrialStatusErr, ctrl.settingsTrialStatusText)
	}

	// 退出检查器备注聚焦后再点「写入到条目」：真正落库成功并清空预览
	ctrl.inspNoteFocused = false
	if err := tester.Click("写入到条目"); err != nil {
		t.Fatalf("退出备注编辑后点击「写入到条目」失败: %v", err)
	}
	tester.Frame()
	if trialBackend.applyCalls != 1 {
		t.Fatalf("确认写入后应调用 1 次 ApplyAIRuleTrial: got=%d", trialBackend.applyCalls)
	}
	if ctrl.settingsTrialResult != nil {
		t.Fatal("写入成功后应清空试跑预览状态")
	}
	updated, ok := ctrl.store.ItemByID(sample.ID)
	if !ok || !strings.Contains(updated.Note, "本地优先与解耦存储") {
		t.Fatalf("写入后条目备注应包含试跑产出: got=%q", updated.Note)
	}

	// 5. 再试跑一次并点「丢弃」，验证不写库且清空预览
	if err := tester.Click("单条试跑"); err != nil {
		t.Fatalf("二次点击「单条试跑」失败: %v", err)
	}
	select {
	case fn := <-mainCh:
		fn()
	case <-time.After(3 * time.Second):
		t.Fatal("等待二次试跑回调超时")
	}
	tester.Frame()
	if ctrl.settingsTrialResult == nil {
		t.Fatal("二次试跑后应产生预览结果")
	}
	tester.Scroll(480, 320, 0, 260)
	tester.Frame()
	if err := tester.Click("丢弃"); err != nil {
		t.Fatalf("点击「丢弃」失败: %v", err)
	}
	tester.Frame()
	if ctrl.settingsTrialResult != nil || trialBackend.applyCalls != 1 {
		t.Fatalf("点击「丢弃」后应清空预览且不触发写入: res=%v applyCalls=%d", ctrl.settingsTrialResult, trialBackend.applyCalls)
	}

	// 6. 向上滚回规则编辑头部并删除刚才新建的自定义规则，仅保留内置内容蒸馏
	for i := 0; i < 8; i++ {
		if r, ok := tester.Find("删除规则"); ok && r.Y >= 20 && r.Y+r.H <= float32(SettingsWindowHeight)-10 {
			break
		}
		tester.Scroll(480, 320, 0, -240)
		tester.Frame()
	}
	if err := tester.Click("删除规则"); err != nil {
		t.Fatalf("点击「删除规则」失败: %v", err)
	}
	tester.Frame()
	if len(ctrl.settingsModelDraft.Rules) != 1 || ctrl.settingsModelDraft.Rules[0].Kind != core.AIRuleKindDistill {
		t.Fatalf("删除自定义规则后应仅剩内置内容蒸馏规则: got=%+v", ctrl.settingsModelDraft.Rules)
	}
}

// TestResolveTrialTargetItemCachedAndNotchBoundsAndReviewRegressions 覆盖审查 B3 与高价值建议项：
//  1. B3：大库下 resolveTrialTargetItem 不做 O(N²) 重复分组，且连续帧命中缓存；
//  2. 建议 1：切换提供方时失效旧测试/拉取请求并复位进行中状态，不把 A 的状态挂到 B 下；
//  3. 建议 2：已保存提供方拉取模型写回缓存后同步修订号，绝不误报「检测到外部变更」；
//  4. 建议 3：离开模型设置分区或隐藏窗口时复位明文 Key 展开态；
//  5. 建议 6：隐藏「最近收容架」后，展开态刘海窗口高度同步收窄 102pt。
func TestResolveTrialTargetItemCachedAndNotchBoundsAndReviewRegressions(t *testing.T) {
	ctrl, _ := newUITestController(t)
	aiConfigPath := filepath.Join(t.TempDir(), "assetry", "ai-config.json")
	ctrl.store.SetAIConfigPath(aiConfigPath)

	// 1. 建议 6：隐藏最近收容架时刘海窗口高度同步收窄 102pt
	display := mygo.Display{Bounds: mygo.Rectangle{X: 0, Y: 0, Width: 1440, Height: 900}}
	withShelf := notchWindowBoundsForDisplayAndPrefs(NotchExpanded, display, false, true)
	withoutShelf := notchWindowBoundsForDisplayAndPrefs(NotchExpanded, display, false, false)
	if withShelf.Height-withoutShelf.Height != 102 {
		t.Fatalf("隐藏最近收容架后刘海窗口高度应同步收窄 102pt: with=%d without=%d", withShelf.Height, withoutShelf.Height)
	}

	// 2. B3：批量写入 120 条素材 + 1 条收藏夹帖子，连续 25 次调用 resolveTrialTargetItem 应快速命中缓存并精准命中收藏夹帖
	for i := 0; i < 120; i++ {
		if it := ctrl.store.IngestTextOrURL(fmt.Sprintf("大库测试素材条目-%d", i), false); it == nil {
			t.Fatalf("入库第 %d 条素材失败", i)
		}
	}
	if _, err := ctrl.store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark,
		Items: []model.ExternalSyncItem{{
			ExternalID:   "77701",
			TweetID:      "77701",
			Kind:         "note",
			Name:         "X-perf-77701",
			Text:         "大库末尾的收藏夹目标帖",
			URL:          "https://x.com/u/status/77701",
			AuthorHandle: "u",
		}},
	}); err != nil {
		t.Fatalf("同步大库测试帖子失败: %v", err)
	}
	ctrl.view.SelectedItemID = ""
	ctrl.settingsTrialTargetID = ""
	distillRule := core.DefaultDistillRule()
	start := time.Now()
	for i := 0; i < 25; i++ {
		got, inScope := ctrl.resolveTrialTargetItem(distillRule)
		if got == nil || !inScope || got.ExternalID != "77701" {
			t.Fatalf("第 %d 次解析应命中收藏夹目标帖: got=%+v inScope=%v", i, got, inScope)
		}
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("25 次连续解析试跑目标耗时过长（疑似仍存在 O(N²) 退化）: %v", elapsed)
	}

	// 3. 建议 1/2/3：多提供方切换隔离、已保存提供方拉取模型不误报外部变更、切分区复位明文 Key
	saved := core.DefaultAISettings()
	saved.Providers = []core.AIProvider{
		{ID: "p_alpha", Name: "Alpha", Kind: core.AIProviderKindOpenAICompat, BaseURL: "https://alpha.example.com/v1", APIKey: "sk-alpha-123456", TimeoutSec: 10},
		{ID: "p_beta", Name: "Beta", Kind: core.AIProviderKindOpenAICompat, BaseURL: "https://beta.example.com/v1", APIKey: "sk-beta-654321", TimeoutSec: 10},
	}
	if err := ctrl.store.UpdateAISettings(saved); err != nil {
		t.Fatalf("保存测试 AI 设置失败: %v", err)
	}
	lister := &uiTestModelListerClient{models: []string{"alpha-fast", "alpha-pro"}}
	ctrl.store.SetAIClient(lister)

	mainCh := make(chan func(), 8)
	ctrl.aiSummaryDispatch = func(fn func()) { mainCh <- fn }
	ctrl.openSettingsWindow(SettingsSectionModels)
	ctrl.selectProviderByID("p_alpha")
	ctrl.settingsAIShowKey = true
	ctrl.settingsAIEditingKey = true

	// 触发拉取模型并在完成前切换到 Beta：旧请求回调应作废，Beta 的状态应保持干净
	ctrl.fetchSelectedProviderModels()
	ctrl.selectProviderByID("p_beta")
	if ctrl.settingsModelFetching || ctrl.settingsAITesting {
		t.Fatal("切换提供方后应立即复位 fetching/testing 进行中状态")
	}
	select {
	case fn := <-mainCh:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("等待 Alpha 拉取模型回调超时")
	}
	if ctrl.settingsModelFetchText != "" {
		t.Fatalf("旧提供方 Alpha 的拉取文案绝不能显示在 Beta 下: got=%q", ctrl.settingsModelFetchText)
	}

	// 切回 Alpha 正常拉取一次：缓存写盘后不应误报「检测到外部变更」
	ctrl.selectProviderByID("p_alpha")
	ctrl.fetchSelectedProviderModels()
	select {
	case fn := <-mainCh:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("等待 Alpha 正常拉取回调超时")
	}
	if ctrl.isSettingsModelExternallyChanged() {
		t.Fatal("拉取已保存提供方模型写回缓存后，不应误报「检测到外部变更」")
	}
	if ctrl.settingsModelDirty {
		t.Fatal("干净态拉取已保存提供方模型后不应把表单错误置脏")
	}

	// 建议 3：离开模型分区时立即收起明文 Key，隐藏设置窗（干净态）时同步复位编辑态
	ctrl.settingsAIShowKey = true
	ctrl.settingsAIEditingKey = true
	ctrl.resetSensitiveSettingsState(false)
	if ctrl.settingsAIShowKey || !ctrl.settingsAIEditingKey {
		t.Fatal("切换分区时必须收起明文 Key，同时保留密码框编辑态")
	}
	ctrl.settingsAIShowKey = true
	ctrl.resetSensitiveSettingsState(true)
	if ctrl.settingsAIShowKey || ctrl.settingsAIEditingKey {
		t.Fatal("隐藏设置窗（干净态）后必须复位明文 Key 与编辑态")
	}
}
