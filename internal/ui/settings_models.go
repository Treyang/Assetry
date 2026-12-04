package appui

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/model"
	"github.com/egoist/mygo/ui"
)

// cloneAISettings 深拷贝 v2 AI 设置，避免草稿编辑污染已保存快照或并发切片共享。
func cloneAISettings(src core.AISettings) core.AISettings {
	out := core.AISettings{
		Version:   src.Version,
		Providers: make([]core.AIProvider, len(src.Providers)),
		Features:  make(map[string]core.AIFeatureBinding, len(src.Features)),
		Rules:     make([]core.AIFeatureRule, len(src.Rules)),
	}
	if out.Version <= 0 {
		out.Version = core.AISettingsVersion
	}
	for i, p := range src.Providers {
		cp := p
		if len(p.Models.IDs) > 0 {
			cp.Models.IDs = append([]string(nil), p.Models.IDs...)
		}
		if len(p.EnabledModels) > 0 {
			cp.EnabledModels = make([]core.AIEnabledModel, len(p.EnabledModels))
			for j, em := range p.EnabledModels {
				cem := em
				if em.Temperature != nil {
					v := *em.Temperature
					cem.Temperature = &v
				}
				cp.EnabledModels[j] = cem
			}
		}
		out.Providers[i] = cp
	}
	for k, v := range src.Features {
		out.Features[k] = v
	}
	for i, r := range src.Rules {
		cp := r
		if len(r.Scope.Platforms) > 0 {
			cp.Scope.Platforms = append([]string(nil), r.Scope.Platforms...)
		}
		if len(r.Scope.Kinds) > 0 {
			cp.Scope.Kinds = append([]string(nil), r.Scope.Kinds...)
		}
		if len(r.Scope.Tags) > 0 {
			cp.Scope.Tags = append([]string(nil), r.Scope.Tags...)
		}
		out.Rules[i] = cp
	}
	return ensureAISettingsBaseline(out)
}

// ensureAISettingsBaseline 确保 Features 包含内置功能键且 Rules 包含内置「内容蒸馏」规则。
func ensureAISettingsBaseline(s core.AISettings) core.AISettings {
	if s.Version <= 0 {
		s.Version = core.AISettingsVersion
	}
	if s.Features == nil {
		s.Features = make(map[string]core.AIFeatureBinding)
	}
	if _, ok := s.Features[core.AIFeatureTitleSummary]; !ok {
		s.Features[core.AIFeatureTitleSummary] = core.AIFeatureBinding{Enabled: false}
	}
	if _, ok := s.Features[core.AIFeatureDistill]; !ok {
		s.Features[core.AIFeatureDistill] = core.AIFeatureBinding{Enabled: false}
	}
	hasDistill := false
	for _, r := range s.Rules {
		if r.Kind == core.AIRuleKindDistill {
			hasDistill = true
			break
		}
	}
	if !hasDistill {
		s.Rules = append([]core.AIFeatureRule{core.DefaultDistillRule()}, s.Rules...)
	}
	return s
}

// sanitizeSettingsSecret 兜底脱敏任意面向界面或日志的错误文案，确保明文 API Key 绝不泄露。
func sanitizeSettingsSecret(text string, secrets ...string) string {
	out := strings.TrimSpace(text)
	for _, secret := range secrets {
		trimmed := strings.TrimSpace(secret)
		if trimmed == "" {
			continue
		}
		out = strings.ReplaceAll(out, trimmed, core.MaskAPIKey(trimmed))
	}
	return out
}

// refreshSettingsModelDiskSnapshot 刷新已落盘 AI 配置的加载错误、内容指纹与已保存密钥缓存，
// 避免 renderSettingsModelsSection 每帧重复读盘解析 JSON 与计算 SHA-256。
func (a *AppController) refreshSettingsModelDiskSnapshot() {
	b := a.aiBackend()
	if b == nil {
		a.settingsModelDiskErr = nil
		a.settingsModelDiskRev = ""
		a.settingsModelSavedSecrets = nil
		a.settingsModelDiskChecked = true
		return
	}
	a.settingsModelDiskErr = b.AISettingsLoadError()
	saved := ensureAISettingsBaseline(b.AISettings())
	a.settingsModelDiskRev = core.AISettingsRevision(saved)
	secrets := make([]string, 0, len(saved.Providers)+1)
	for _, p := range saved.Providers {
		if k := strings.TrimSpace(p.APIKey); k != "" {
			secrets = append(secrets, k)
		}
	}
	if a.store != nil {
		if k := strings.TrimSpace(a.store.AIConfig().APIKey); k != "" {
			secrets = append(secrets, k)
		}
	}
	a.settingsModelSavedSecrets = secrets
	a.settingsModelDiskChecked = true
}

// collectAllAISecrets 汇总草稿与已缓存配置中全部提供方的 API Key，供日志与错误脱敏使用（不每帧读盘）。
func (a *AppController) collectAllAISecrets(extra ...string) []string {
	if !a.settingsModelDiskChecked {
		a.refreshSettingsModelDiskSnapshot()
	}
	out := make([]string, 0, len(a.settingsModelDraft.Providers)+len(a.settingsModelSavedSecrets)+len(extra))
	for _, p := range a.settingsModelDraft.Providers {
		if strings.TrimSpace(p.APIKey) != "" {
			out = append(out, p.APIKey)
		}
	}
	out = append(out, a.settingsModelSavedSecrets...)
	for _, e := range extra {
		if strings.TrimSpace(e) != "" {
			out = append(out, e)
		}
	}
	return out
}

// syncSettingsModelDrafts 从底层加载 v2 AI 设置到草稿；强制重置明文展开态保护 API Key 不外露。
// 当 force 为 false 且当前存在未保存草稿或正在编辑 Key 时，绝不静默覆盖用户输入。
func (a *AppController) syncSettingsModelDrafts(force bool) {
	a.refreshSettingsModelDiskSnapshot()
	if !force && a.settingsModelDraftLoaded && (a.settingsModelDirty || a.settingsAIEditingKey || a.isSettingsModelDraftModified()) {
		return
	}
	saved := core.DefaultAISettings()
	if b := a.aiBackend(); b != nil {
		saved = b.AISettings()
	}
	saved = ensureAISettingsBaseline(saved)
	a.settingsModelDraft = cloneAISettings(saved)
	a.settingsModelLoadedRev = core.AISettingsRevision(saved)
	a.settingsModelDiskRev = a.settingsModelLoadedRev
	a.settingsModelDraftRev = core.AISettingsRevision(a.settingsModelDraft)
	a.settingsModelDirty = false
	a.settingsAIShowKey = false
	a.settingsAIEditingKey = false
	a.settingsModelDraftLoaded = true
	a.ensureSelectedProviderSynced()
	a.ensureSelectedRuleSynced()
}

func (a *AppController) isSettingsModelDraftModified() bool {
	if !a.settingsModelDraftLoaded {
		return false
	}
	return core.AISettingsRevision(a.settingsModelDraft) != a.settingsModelDraftRev
}

func (a *AppController) isSettingsModelExternallyChanged() bool {
	if !a.settingsModelDraftLoaded {
		return false
	}
	if !a.settingsModelDiskChecked {
		a.refreshSettingsModelDiskSnapshot()
	}
	return a.settingsModelDiskRev != "" && a.settingsModelDiskRev != a.settingsModelLoadedRev
}

func (a *AppController) selectedProviderIndex() int {
	if len(a.settingsModelDraft.Providers) == 0 {
		return -1
	}
	for i, p := range a.settingsModelDraft.Providers {
		if p.ID == a.settingsSelectedProviderID {
			return i
		}
	}
	return 0
}

func (a *AppController) ensureSelectedProviderSynced() {
	idx := a.selectedProviderIndex()
	if idx < 0 {
		a.settingsSelectedProviderID = ""
		a.settingsProviderTimeoutTxt = "20"
		return
	}
	p := a.settingsModelDraft.Providers[idx]
	a.settingsSelectedProviderID = p.ID
	timeout := p.TimeoutSec
	if timeout <= 0 {
		timeout = 20
	}
	a.settingsProviderTimeoutTxt = strconv.Itoa(timeout)
	a.syncSelectedModelParamDrafts()
}

func (a *AppController) selectProviderByID(id string) {
	if a.settingsSelectedProviderID == id {
		return
	}
	a.settingsSelectedProviderID = id
	// 切换提供方时重置明文展开态与进行中的拉取/测试代号，防止旧提供方的异步结果串台到新提供方下
	a.settingsAIShowKey = false
	a.settingsAIEditingKey = false
	a.settingsModelDropdownOpen = false
	a.settingsModelCustomIDDraft = ""
	a.settingsSelectedModelID = ""
	a.settingsModelFetchGen++
	a.settingsAITestGen++
	a.settingsModelFetching = false
	a.settingsAITesting = false
	a.settingsModelFetchText = ""
	a.settingsModelFetchIsErr = false
	a.settingsAITestText = ""
	a.settingsAITestIsErr = false
	a.ensureSelectedProviderSynced()
}

// syncSelectedModelParamDrafts 把当前提供方选中的启用模型参数同步到数字输入框草稿。
func (a *AppController) syncSelectedModelParamDrafts() {
	idx := a.selectedProviderIndex()
	if idx < 0 {
		a.settingsSelectedModelID = ""
		a.settingsModelCtxTxt = ""
		a.settingsModelMaxOutTxt = ""
		a.settingsModelTempTxt = ""
		return
	}
	p := a.settingsModelDraft.Providers[idx]
	if len(p.EnabledModels) == 0 {
		a.settingsSelectedModelID = ""
		a.settingsModelCtxTxt = ""
		a.settingsModelMaxOutTxt = ""
		a.settingsModelTempTxt = ""
		return
	}
	selIdx := -1
	for i, em := range p.EnabledModels {
		if em.ID == a.settingsSelectedModelID {
			selIdx = i
			break
		}
	}
	if selIdx < 0 {
		a.settingsSelectedModelID = ""
		a.settingsModelCtxTxt = ""
		a.settingsModelMaxOutTxt = ""
		a.settingsModelTempTxt = ""
		return
	}
	em := core.NormalizeAIEnabledModel(p.EnabledModels[selIdx])
	a.settingsModelCtxTxt = strconv.Itoa(em.ContextWindow)
	a.settingsModelMaxOutTxt = strconv.Itoa(em.MaxOutputTokens)
	if em.Temperature != nil {
		a.settingsModelTempTxt = strconv.FormatFloat(*em.Temperature, 'f', -1, 64)
	} else {
		a.settingsModelTempTxt = ""
	}
}

// toggleProviderEnabledModel 在当前提供方的启用模型池中勾选或取消指定模型 ID。
func (a *AppController) toggleProviderEnabledModel(p *core.AIProvider, modelID string) {
	id := strings.TrimSpace(modelID)
	if p == nil || id == "" {
		return
	}
	for i, em := range p.EnabledModels {
		if em.ID == id {
			p.EnabledModels = slices.Delete(p.EnabledModels, i, i+1)
			if a.settingsSelectedModelID == id {
				a.settingsSelectedModelID = ""
			}
			a.settingsModelDirty = true
			a.syncSelectedModelParamDrafts()
			return
		}
	}
	added := core.NormalizeAIEnabledModel(core.AIEnabledModel{ID: id})
	p.EnabledModels = append(p.EnabledModels, added)
	// 若标题与概要尚未绑定模型，首次勾选模型时顺手绑定，减少一次选择
	ts := a.settingsModelDraft.Features[core.AIFeatureTitleSummary]
	if strings.TrimSpace(ts.Model) == "" {
		ts.ProviderID = p.ID
		ts.Model = id
		a.settingsModelDraft.Features[core.AIFeatureTitleSummary] = ts
	}
	a.settingsModelDirty = true
	a.syncSelectedModelParamDrafts()
}

// addCustomEnabledModel 把用户手动输入的模型 ID 加入当前提供方的启用模型池。
func (a *AppController) addCustomEnabledModel(p *core.AIProvider, rawID string) {
	id := strings.TrimSpace(rawID)
	if p == nil || id == "" {
		return
	}
	if _, exists := p.FindEnabledModel(id); !exists {
		p.EnabledModels = append(p.EnabledModels, core.NormalizeAIEnabledModel(core.AIEnabledModel{ID: id}))
	}
	a.settingsSelectedModelID = id
	a.settingsModelCustomIDDraft = ""
	a.settingsModelDirty = true
	a.syncSelectedModelParamDrafts()
}

func (a *AppController) selectedRuleIndex() int {
	if len(a.settingsModelDraft.Rules) == 0 {
		return -1
	}
	for i, r := range a.settingsModelDraft.Rules {
		if r.ID == a.settingsSelectedRuleID {
			return i
		}
	}
	return 0
}

func (a *AppController) ensureSelectedRuleSynced() {
	idx := a.selectedRuleIndex()
	if idx < 0 {
		a.settingsSelectedRuleID = ""
		a.settingsRulePlatDraft = ""
		a.settingsRuleKindDraft = ""
		a.settingsRuleTagDraft = ""
		a.settingsRuleMaxCharTxt = strconv.Itoa(core.AIRuleOutputDefaultMax)
		return
	}
	r := a.settingsModelDraft.Rules[idx]
	a.settingsSelectedRuleID = r.ID
	a.settingsRulePlatDraft = strings.Join(r.Scope.Platforms, ", ")
	a.settingsRuleKindDraft = strings.Join(r.Scope.Kinds, ", ")
	a.settingsRuleTagDraft = strings.Join(r.Scope.Tags, ", ")
	mc := r.Output.MaxChars
	if mc <= 0 {
		mc = core.AIRuleOutputDefaultMax
	}
	a.settingsRuleMaxCharTxt = strconv.Itoa(mc)
}

func (a *AppController) selectRuleByID(id string) {
	if a.settingsSelectedRuleID == id {
		return
	}
	a.settingsSelectedRuleID = id
	a.settingsTrialResult = nil
	a.settingsTrialStatusText = ""
	a.settingsTrialStatusErr = false
	a.ensureSelectedRuleSynced()
}

func (a *AppController) addDraftProvider(name, baseURL string) {
	p := core.AIProvider{
		ID:         core.NewAIProviderID(),
		Name:       name,
		Kind:       core.AIProviderKindOpenAICompat,
		BaseURL:    baseURL,
		TimeoutSec: 20,
	}
	a.settingsModelDraft.Providers = append(a.settingsModelDraft.Providers, p)
	a.settingsModelDraft = ensureAISettingsBaseline(a.settingsModelDraft)
	// 若标题总结尚未绑定提供方，顺手绑定到新建的提供方，减少一次点击
	ts := a.settingsModelDraft.Features[core.AIFeatureTitleSummary]
	if strings.TrimSpace(ts.ProviderID) == "" {
		ts.ProviderID = p.ID
		a.settingsModelDraft.Features[core.AIFeatureTitleSummary] = ts
	}
	a.settingsModelDirty = true
	a.selectProviderByID(p.ID)
}

func (a *AppController) deleteDraftProvider(id string) {
	idx := -1
	for i, p := range a.settingsModelDraft.Providers {
		if p.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	a.settingsModelDraft.Providers = slices.Delete(a.settingsModelDraft.Providers, idx, idx+1)
	// 清理失效引用
	for k, bind := range a.settingsModelDraft.Features {
		if bind.ProviderID == id {
			bind.ProviderID = ""
			a.settingsModelDraft.Features[k] = bind
		}
	}
	for i := range a.settingsModelDraft.Rules {
		if a.settingsModelDraft.Rules[i].ProviderID == id {
			a.settingsModelDraft.Rules[i].ProviderID = ""
		}
	}
	a.settingsModelDirty = true
	a.settingsAIShowKey = false
	a.settingsAIEditingKey = false
	a.ensureSelectedProviderSynced()
}

func (a *AppController) addDraftCustomRule() {
	defaultProvID := ""
	defaultModel := ""
	if len(a.settingsModelDraft.Providers) > 0 {
		p := a.settingsModelDraft.Providers[0]
		defaultProvID = p.ID
		if len(p.Models.IDs) > 0 {
			defaultModel = p.Models.IDs[0]
		}
	}
	r := core.AIFeatureRule{
		ID:         core.NewAIRuleID(),
		Name:       fmt.Sprintf("自定义规则 %d", len(a.settingsModelDraft.Rules)),
		Kind:       core.AIRuleKindCustom,
		Enabled:    true,
		ProviderID: defaultProvID,
		Model:      defaultModel,
		Scope: core.AIRuleScope{
			Area: core.AIRuleAreaAll,
		},
		Prompt: "请根据条目内容提炼关键结论与可执行要点。",
		Output: core.AIRuleOutput{
			Target:   core.AIRuleOutputTargetMeta,
			Format:   core.AIRuleOutputFormatBullets,
			MaxChars: core.AIRuleOutputDefaultMax,
		},
	}
	a.settingsModelDraft.Rules = append(a.settingsModelDraft.Rules, r)
	a.settingsModelDirty = true
	a.selectRuleByID(r.ID)
}

func (a *AppController) deleteDraftRule(id string) {
	for i, r := range a.settingsModelDraft.Rules {
		if r.ID != id {
			continue
		}
		if r.Kind == core.AIRuleKindDistill {
			// 内置内容蒸馏不可删除
			return
		}
		a.settingsModelDraft.Rules = slices.Delete(a.settingsModelDraft.Rules, i, i+1)
		a.settingsModelDirty = true
		a.settingsTrialResult = nil
		a.ensureSelectedRuleSynced()
		return
	}
}

// MARK: - 主渲染入口：模型设置

func (a *AppController) renderSettingsModelsSection(c *ui.Context) {
	if !a.settingsModelDraftLoaded {
		a.syncSettingsModelDrafts(false)
	}
	renderSettingsSectionHeader(c, "模型设置", "配置云端或本机中转提供方（如 Magpie、DeepSeek、Ollama），拉取可用模型并按功能绑定规则。")

	// 读取损坏/高版本配置告警（使用已缓存的加载状态，不每帧读盘）
	if !a.settingsModelDiskChecked {
		a.refreshSettingsModelDiskSnapshot()
	}
	if a.settingsModelDiskErr != nil {
		a.renderSettingsWarnBox(c, "settings-ai-load-err", "配置文件读取异常："+sanitizeSettingsSecret(a.settingsModelDiskErr.Error(), a.collectAllAISecrets()...))
	}

	// 外部配置变更温和提示（脏草稿或编辑 Key 时绝不静默覆盖）
	if (a.settingsModelDirty || a.settingsAIEditingKey || a.isSettingsModelDraftModified()) && a.isSettingsModelExternallyChanged() {
		ui.Column(c.Key("settings-ai-external-change")).FillWidth().Padding(10, 12).Gap(8).Radius(10).
			Background(ColorWarnBg).Border(1, ColorWarnBorder).AlignItems(ui.Start).Children(func() {
			ui.Text(c, "检测到已保存的 AI 配置在外部发生变更，当前保留你的未保存编辑。").
				FontSize(fs(11.5)).Wrap().LineHeight(1.4).TextColor(ColorWarnAccent)
			reloadBtn := ui.Box(c.Key("settings-ai-reload-saved")).Padding(6, 12).Radius(7).
				Background(ColorSurface).Border(1, ColorWarnBorder).Cursor(ui.CursorPointer)
			if reloadBtn.Clicked() {
				a.syncSettingsModelDrafts(true)
				a.settingsAIStatusText = "已重新加载最新保存的 AI 配置"
				a.settingsAIStatusIsErr = false
			}
			reloadBtn.Children(func() {
				ui.Text(c, "重新加载已保存配置").FontSize(fs(11.5)).Bold().TextColor(ColorInk).NoWrap()
			})
		})
	}

	// 上半区：提供方管理 + 拉取模型 + 测试连接 + 显式保存
	a.renderSettingsProvidersCard(c)

	// 下半区 1：内置「标题总结」与已有帖子批量补生成
	a.renderSettingsTitleSummaryCard(c)

	// 下半区 2：内置「内容蒸馏」与自定义规则 + 三段式单条试跑
	a.renderSettingsRulesCard(c)
}

// MARK: - 上半区：提供方管理与模型拉取

func (a *AppController) renderSettingsProvidersCard(c *ui.Context) {
	ui.Column(c.Key("settings-providers-card")).FillWidth().Padding(15).Gap(12).Radius(12).
		Background(ColorPaper).Border(1, ColorLine).Children(func() {
		// 标题栏 + 新增提供方
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, "模型提供方").FontSize(fs(13.5)).Bold().TextColor(ColorInk)
				ui.Text(c, "支持 OpenAI 兼容的云端接口与本机中转服务（如 Magpie、Ollama、LM Studio）。").
					FontSize(fs(11)).Wrap().TextColor(ColorTextMuted)
			})
			addBtn := ui.Box(c.Key("settings-provider-add")).Shrink(0).Padding(6, 12).Radius(8).
				Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
			if addBtn.Clicked() {
				a.addDraftProvider(fmt.Sprintf("提供方 %d", len(a.settingsModelDraft.Providers)+1), "")
			}
			addBtn.Children(func() {
				ui.Text(c, "+ 新增提供方").FontSize(fs(11.5)).Bold().TextColor(ColorInk).NoWrap()
			})
		})

		// 提供方切换条 + 快捷模板
		if len(a.settingsModelDraft.Providers) == 0 {
			ui.Column(c).FillWidth().Padding(12).Gap(8).Radius(9).Background(ColorSurface).Border(1, ColorLine).Children(func() {
				ui.Text(c, "尚未配置模型提供方，可点击「+ 新增提供方」或选择下方常用模板快速创建：").
					FontSize(fs(11.5)).Wrap().TextColor(ColorTextMuted)
				ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
					for _, tpl := range []struct {
						key, name, url string
					}{
						{"magpie", "Magpie 本机中转", "http://127.0.0.1:41630/v1"},
						{"deepseek", "DeepSeek", "https://api.deepseek.com/v1"},
						{"ollama", "Ollama 本机", "http://127.0.0.1:11434/v1"},
					} {
						tpl := tpl
						tBtn := ui.Box(c.Key("provider-tpl-"+tpl.key)).Padding(5, 10).Radius(8).
							Background(ColorPaper).Border(1, ColorLine).Cursor(ui.CursorPointer)
						if tBtn.Clicked() {
							a.addDraftProvider(tpl.name, tpl.url)
						}
						tBtn.Children(func() {
							ui.Text(c, "+ "+tpl.name).FontSize(fs(11)).Bold().TextColor(ColorInk).NoWrap()
						})
					}
				})
			})
		} else {
			ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				for _, p := range a.settingsModelDraft.Providers {
					p := p
					isSel := p.ID == a.settingsSelectedProviderID
					bg := ColorSurface
					fg := ColorTextSecondary
					bdr := ColorLine
					if isSel {
						bg = ColorAccentSoft
						fg = ColorAccent
						bdr = ColorAccent
					}
					label := strings.TrimSpace(p.Name)
					if label == "" {
						label = "未命名提供方"
					}
					chip := ui.Box(c.Key("provider-tab-"+p.ID)).Padding(5, 11).Radius(14).
						Background(bg).Border(1, bdr).Cursor(ui.CursorPointer)
					if chip.Clicked() {
						a.selectProviderByID(p.ID)
					}
					chip.Children(func() {
						ui.Text(c, label).FontSize(fs(11.5)).Bold().TextColor(fg).NoWrap()
					})
				}
			})

			idx := a.selectedProviderIndex()
			if idx >= 0 {
				p := &a.settingsModelDraft.Providers[idx]
				ui.Box(c).FillWidth().Height(1).Background(ColorLine)

				// 名称 + 删除提供方
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.End).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
						ui.Text(c, "提供方名称").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary)
						nameIn := ui.TextInput(c.Key("provider-name-"+p.ID), &p.Name).
							Placeholder("如：Magpie / DeepSeek / Ollama").FontSize(fs(12)).FillWidth()
						if nameIn.Changed() {
							a.settingsModelDirty = true
						}
					})
					delBtn := ui.Box(c.Key("provider-del-"+p.ID)).Shrink(0).Padding(7, 11).Radius(8).
						Background(ColorDangerBg).Border(1, ColorDangerBorder).Cursor(ui.CursorPointer)
					if delBtn.Clicked() {
						a.deleteDraftProvider(p.ID)
					}
					delBtn.Children(func() {
						ui.Text(c, "删除提供方").FontSize(fs(11)).Bold().TextColor(ColorDanger).NoWrap()
					})
				})

				// 若上方点击删除了提供方，立刻结束本帧该表单绘制避免越界
				if idx >= len(a.settingsModelDraft.Providers) || a.settingsModelDraft.Providers[idx].ID != a.settingsSelectedProviderID {
					return
				}

				// Base URL
				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, "接口地址（BaseURL）").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary)
					baseIn := ui.TextInput(c.Key("provider-baseurl-"+p.ID), &p.BaseURL).
						Placeholder("https://api.deepseek.com/v1 或 http://127.0.0.1:11434/v1").
						FontSize(fs(12)).FillWidth()
					if baseIn.Changed() {
						a.settingsModelDirty = true
					}
				})

				// API Key（严格掩码 + Password 编辑态，绝不向无障碍树泄露明文）
				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Text(c, "API Key").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary).Grow(1)
						if !a.settingsAIShowKey && !a.settingsAIEditingKey {
							editBtn := ui.Box(c.Key("settings-ai-key-edit")).Shrink(0).Padding(3, 8).Radius(6).
								Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
							if editBtn.Clicked() {
								a.settingsAIEditingKey = true
							}
							editBtn.Children(func() {
								ui.Text(c, "修改").FontSize(fs(10.5)).TextColor(ColorTextPrimary).NoWrap()
							})
						}
						visLabel := "显示明文"
						if a.settingsAIShowKey {
							visLabel = "隐藏"
						}
						visBtn := ui.Box(c.Key("settings-ai-key-toggle")).Shrink(0).Padding(3, 8).Radius(6).
							Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
						if visBtn.Clicked() {
							if a.settingsAIShowKey {
								a.settingsAIShowKey = false
								a.settingsAIEditingKey = false
							} else {
								a.settingsAIShowKey = true
								a.settingsAIEditingKey = true
							}
						}
						visBtn.Children(func() {
							ui.Text(c, visLabel).FontSize(fs(10.5)).Bold().TextColor(ColorAccent).NoWrap()
						})
					})

					if !a.settingsAIShowKey && !a.settingsAIEditingKey {
						masked := core.MaskAPIKey(p.APIKey)
						maskedColor := ColorInk
						if masked == "" {
							masked = "未填写（本地 Ollama / LM Studio 可留空）"
							maskedColor = ColorTextLight
						}
						maskBox := ui.Row(c.Key("settings-ai-key-masked")).FillWidth().Padding(8, 10).Radius(8).
							Background(ColorSurface).Border(1, ColorLine).AlignItems(ui.Center).Cursor(ui.CursorPointer)
						if maskBox.Clicked() {
							a.settingsAIEditingKey = true
						}
						maskBox.Children(func() {
							ui.Text(c, masked).FontSize(fs(12)).TextColor(maskedColor).Grow(1).SingleLine().Ellipsis("…")
						})
					} else {
						in := ui.TextInput(c.Key("settings-ai-apikey-"+p.ID), &p.APIKey).
							Placeholder("sk-...（本地模型可留空）").
							FontSize(fs(12)).FillWidth()
						if !a.settingsAIShowKey {
							in.Password()
						}
						if in.Changed() {
							a.settingsModelDirty = true
						}
					}
				})

				// 超时时间
				ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, "单条超时（秒）").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary)
						ui.Text(c, "默认 20 秒，允许范围 1~120 秒。").FontSize(fs(10.5)).TextColor(ColorTextMuted)
					})
					timeoutIn := ui.TextInput(c.Key("settings-ai-timeout-"+p.ID), &a.settingsProviderTimeoutTxt).
						Placeholder("20").FontSize(fs(12)).Width(88).Shrink(0)
					if timeoutIn.Changed() {
						if n, err := strconv.Atoi(strings.TrimSpace(a.settingsProviderTimeoutTxt)); err == nil && n > 0 {
							if n > 120 {
								n = 120
							}
							p.TimeoutSec = n
						}
						a.settingsModelDirty = true
					}
				})

				// 拉取模型 + 测试连接
				ui.Row(c).FillWidth().Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
					fetchLbl := "拉取模型"
					if a.settingsModelFetching {
						fetchLbl = "拉取中…"
					}
					fetchBtn := ui.Box(c.Key("settings-provider-fetch")).Padding(7, 14).Radius(8).
						Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
					if fetchBtn.Clicked() && !a.settingsModelFetching {
						a.fetchSelectedProviderModels()
					}
					fetchBtn.Children(func() {
						ui.Text(c, fetchLbl).FontSize(fs(12)).Bold().TextColor(ColorInk).NoWrap()
					})

					testLbl := "测试连接"
					if a.settingsAITesting {
						testLbl = "测试中…"
					}
					testBtn := ui.Box(c.Key("settings-ai-test")).Padding(7, 14).Radius(8).
						Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
					if testBtn.Clicked() && !a.settingsAITesting {
						a.testSelectedProviderConnection()
					}
					testBtn.Children(func() {
						ui.Text(c, testLbl).FontSize(fs(12)).Bold().TextColor(ColorInk).NoWrap()
					})
				})

				if a.settingsModelFetchText != "" {
					a.renderSettingsFeedbackBox(c, "settings-model-fetch-res", a.settingsModelFetchText, a.settingsModelFetchIsErr)
				}
				if a.settingsAITestText != "" {
					a.renderSettingsFeedbackBox(c, "settings-ai-test-res", a.settingsAITestText, a.settingsAITestIsErr)
				}

				// 已拉取的模型缓存列表（含 BaseURL 变更过期提示 + 统一下拉搜索多选模型池 + 单模型参数配置）
				cacheBase := strings.TrimRight(strings.TrimSpace(p.Models.BaseURL), "/")
				curBase := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
				if cacheBase != "" && curBase != "" && cacheBase != curBase {
					a.renderSettingsWarnBox(c, "settings-models-stale", "当前接口地址与上次拉取模型时的地址不一致，建议重新点击「拉取模型」。")
				}
				a.renderProviderModelPoolSection(c, p)
			}
		}

		// 显式「保存模型设置」按钮与反馈
		ui.Box(c).FillWidth().Height(1).Background(ColorLine)
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			saveBtn := ui.Box(c.Key("settings-models-save")).Padding(8, 16).Radius(8).
				Background(ColorAccent).Cursor(ui.CursorPointer)
			if saveBtn.Clicked() {
				a.saveSettingsModels()
			}
			saveBtn.Children(func() {
				ui.Text(c, "保存模型设置").FontSize(fs(12)).Bold().TextColor(ColorAccentText).NoWrap()
			})
			if a.settingsModelDirty || a.isSettingsModelDraftModified() {
				ui.Text(c, "有未保存修改").FontSize(fs(11)).TextColor(ColorWarnAccent).NoWrap()
			}
		})
		if a.settingsAIStatusText != "" {
			a.renderSettingsFeedbackBox(c, "settings-ai-status", a.settingsAIStatusText, a.settingsAIStatusIsErr)
		}
	})
}

// MARK: - 下半区 1：内置「标题总结」与批量补生成

func (a *AppController) renderSettingsTitleSummaryCard(c *ui.Context) {
	a.settingsModelDraft = ensureAISettingsBaseline(a.settingsModelDraft)
	ts := a.settingsModelDraft.Features[core.AIFeatureTitleSummary]

	ui.Column(c.Key("settings-feature-titlesummary")).FillWidth().Padding(15).Gap(10).Radius(12).
		Background(ColorPaper).Border(1, ColorLine).Children(func() {
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, "标题与概要（内置）").FontSize(fs(13.5)).Bold().TextColor(ColorInk)
				ui.Text(c, "后台按并发 2 自动生成精炼标题与完整概要，手动修改锁定的标题永远不会被覆盖。").
					FontSize(fs(11.5)).Wrap().TextColor(ColorTextMuted)
			})
			renderSettingsTogglePill(c, "settings-ai-toggle", ts.Enabled, func() {
				ts.Enabled = !ts.Enabled
				a.settingsModelDraft.Features[core.AIFeatureTitleSummary] = ts
				a.settingsModelDirty = true
			})
		})

		// 从已配置模型池下拉搜索选择（一步同时选定提供方与模型并自动继承单模型参数）
		a.renderEnabledModelPoolDropdown(c, "ts-pool", "从已配置模型池选择", ts.ProviderID, ts.Model, func(pid, mid string) {
			ts.ProviderID = pid
			ts.Model = mid
			a.settingsModelDraft.Features[core.AIFeatureTitleSummary] = ts
			a.settingsModelDirty = true
		})

		// 选择提供方
		a.renderProviderSelectorRow(c, "ts-prov", "绑定提供方", ts.ProviderID, func(pid string) {
			ts.ProviderID = pid
			a.settingsModelDraft.Features[core.AIFeatureTitleSummary] = ts
			a.settingsModelDirty = true
		})

		// 模型选择（点选已拉取模型 + 手动输入兜底）
		a.renderModelPickerField(c, "ts-model", "模型名称（Model）", "deepseek-chat / qwen2.5:7b", ts.ProviderID, &ts.Model, func() {
			a.settingsModelDraft.Features[core.AIFeatureTitleSummary] = ts
			a.settingsModelDirty = true
		})

		ui.Box(c).FillWidth().Height(1).Background(ColorLine)

		// 复用 010 的已有帖子批量补生成进度与「停止」按钮
		prog := core.AISummaryProgress{}
		if a.store != nil {
			prog = a.store.AISummaryProgress()
		}
		ui.Column(c.Key("settings-ai-backfill-card")).FillWidth().Gap(8).Children(func() {
			ui.Text(c, "已有帖子批量补生成").FontSize(fs(12.5)).Bold().TextColor(ColorInk)
			ui.Text(c, "只处理收藏夹中尚未生成 AI 标题且未被手动锁定标题的帖子，随时可点停止。").
				FontSize(fs(11)).Wrap().TextColor(ColorTextMuted)

			if prog.Running {
				processed := prog.Done + prog.Failed
				progressLine := fmt.Sprintf("已完成 %d / 总计 %d", processed, prog.Total)
				if prog.Failed > 0 {
					progressLine += fmt.Sprintf("（失败 %d）", prog.Failed)
				}
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Text(c, progressLine).FontSize(fs(12)).Bold().TextColor(ColorInk).Grow(1)
					stopBtn := ui.Box(c.Key("settings-ai-backfill-stop")).Shrink(0).Padding(6, 14).Radius(8).
						Background(ColorDangerBg).Border(1, ColorDangerBorder).Cursor(ui.CursorPointer)
					if stopBtn.Clicked() {
						a.stopSettingsAIBackfill()
					}
					stopBtn.Children(func() {
						ui.Text(c, "停止").FontSize(fs(11.5)).Bold().TextColor(ColorDanger).NoWrap()
					})
				})
				ratio := float32(0)
				if prog.Total > 0 {
					ratio = float32(processed) / float32(prog.Total)
					if ratio > 1 {
						ratio = 1
					}
				}
				ui.Box(c).FillWidth().Height(6).Radius(3).Background(ColorSoft).Clip().Children(func() {
					ui.Box(c).WidthPercent(ratio * 100).FillHeight().Radius(3).Background(ColorAccent)
				})
			} else {
				if prog.Total > 0 {
					summaryLine := fmt.Sprintf("已完成 %d / 总计 %d", prog.Done+prog.Failed, prog.Total)
					if prog.Failed > 0 {
						summaryLine += fmt.Sprintf("（失败 %d）", prog.Failed)
					}
					ui.Text(c, summaryLine).FontSize(fs(12)).TextColor(ColorTextSecondary)
				}
				ui.Row(c).FillWidth().Children(func() {
					startBtn := ui.Box(c.Key("settings-ai-backfill-start")).Padding(7, 14).Radius(8).
						Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
					if startBtn.Clicked() {
						a.startSettingsAIBackfill()
					}
					startBtn.Children(func() {
						ui.Text(c, "为已有帖子补生成摘要").FontSize(fs(12)).Bold().TextColor(ColorInk).NoWrap()
					})
				})
			}

			if lastErr := strings.TrimSpace(prog.LastError); lastErr != "" {
				safeErr := sanitizeSettingsSecret(lastErr, a.collectAllAISecrets()...)
				a.renderSettingsFeedbackBox(c, "settings-ai-backfill-err", "最近失败原因："+safeErr, true)
			}
		})
	})
}

// MARK: - 下半区 2：内置「内容蒸馏」与自定义规则 + 单条试跑

func (a *AppController) renderSettingsRulesCard(c *ui.Context) {
	a.settingsModelDraft = ensureAISettingsBaseline(a.settingsModelDraft)

	ui.Column(c.Key("settings-rules-card")).FillWidth().Padding(15).Gap(12).Radius(12).
		Background(ColorPaper).Border(1, ColorLine).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, "内容蒸馏与自定义规则").FontSize(fs(13.5)).Bold().TextColor(ColorInk)
				ui.Text(c, "定义按作用域执行的提示词与产出格式，支持单条真实试跑并由你拍板写入。").
					FontSize(fs(11)).Wrap().TextColor(ColorTextMuted)
			})
			addRuleBtn := ui.Box(c.Key("settings-rule-add")).Shrink(0).Padding(6, 12).Radius(8).
				Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
			if addRuleBtn.Clicked() {
				a.addDraftCustomRule()
			}
			addRuleBtn.Children(func() {
				ui.Text(c, "+ 新建自定义规则").FontSize(fs(11.5)).Bold().TextColor(ColorInk).NoWrap()
			})
		})

		// 规则列表
		ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			for _, r := range a.settingsModelDraft.Rules {
				r := r
				isSel := r.ID == a.settingsSelectedRuleID
				bg := ColorSurface
				fg := ColorTextSecondary
				bdr := ColorLine
				if isSel {
					bg = ColorAccentSoft
					fg = ColorAccent
					bdr = ColorAccent
				}
				lbl := strings.TrimSpace(r.Name)
				if lbl == "" {
					lbl = "未命名规则"
				}
				if r.Kind == core.AIRuleKindDistill {
					lbl += " · 内置"
				}
				chip := ui.Box(c.Key("rule-tab-"+r.ID)).Padding(5, 11).Radius(14).
					Background(bg).Border(1, bdr).Cursor(ui.CursorPointer)
				if chip.Clicked() {
					a.selectRuleByID(r.ID)
				}
				chip.Children(func() {
					ui.Text(c, lbl).FontSize(fs(11.5)).Bold().TextColor(fg).NoWrap()
				})
			}
		})

		idx := a.selectedRuleIndex()
		if idx < 0 {
			return
		}
		rule := &a.settingsModelDraft.Rules[idx]
		isBuiltin := rule.Kind == core.AIRuleKindDistill

		ui.Box(c).FillWidth().Height(1).Background(ColorLine)

		// 规则名称 + 启用开关 + 删除（内置不可删）
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.End).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				ui.Text(c, "规则名称").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary)
				nIn := ui.TextInput(c.Key("rule-name-"+rule.ID), &rule.Name).
					Placeholder("输入规则名称").FontSize(fs(12)).FillWidth()
				if nIn.Changed() {
					a.settingsModelDirty = true
				}
			})
			renderSettingsTogglePill(c, "rule-toggle-"+rule.ID, rule.Enabled, func() {
				rule.Enabled = !rule.Enabled
				a.settingsModelDirty = true
			})
			if !isBuiltin {
				delBtn := ui.Box(c.Key("rule-del-"+rule.ID)).Shrink(0).Padding(6, 10).Radius(8).
					Background(ColorDangerBg).Border(1, ColorDangerBorder).Cursor(ui.CursorPointer)
				if delBtn.Clicked() {
					a.deleteDraftRule(rule.ID)
				}
				delBtn.Children(func() {
					ui.Text(c, "删除规则").FontSize(fs(11)).Bold().TextColor(ColorDanger).NoWrap()
				})
			}
		})

		if idx >= len(a.settingsModelDraft.Rules) || a.settingsModelDraft.Rules[idx].ID != a.settingsSelectedRuleID {
			return
		}

		// 从已配置模型池下拉搜索选择
		a.renderEnabledModelPoolDropdown(c, "rule-pool-"+rule.ID, "从已配置模型池选择", rule.ProviderID, rule.Model, func(pid, mid string) {
			rule.ProviderID = pid
			rule.Model = mid
			a.settingsModelDirty = true
		})

		// 提供方与模型绑定
		a.renderProviderSelectorRow(c, "rule-prov-"+rule.ID, "规则提供方", rule.ProviderID, func(pid string) {
			rule.ProviderID = pid
			a.settingsModelDirty = true
		})
		a.renderModelPickerField(c, "rule-model-"+rule.ID, "规则模型", "选择或手动输入模型名…", rule.ProviderID, &rule.Model, func() {
			a.settingsModelDirty = true
		})

		// 作用域：库范围 + 分区 + 平台/类型/标签
		ui.Column(c).FillWidth().Gap(8).Padding(10).Radius(9).Background(ColorSurface).Border(1, ColorLine).Children(func() {
			ui.Text(c, "作用范围").FontSize(fs(12)).Bold().TextColor(ColorInk)

			// 当前库 / 任意库
			curLibRoot := ""
			if a.store != nil && a.store.CurrentLocation != nil {
				curLibRoot = a.store.CurrentLocation.RootPath
			}
			onlyCurrent := strings.TrimSpace(rule.Scope.LibraryRoot) != ""
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "资产库").FontSize(fs(11.5)).TextColor(ColorTextMuted).Width(56)
				renderChoiceChip(c, "scope-lib-any-"+rule.ID, "任意库", !onlyCurrent, func() {
					rule.Scope.LibraryRoot = ""
					a.settingsModelDirty = true
				})
				renderChoiceChip(c, "scope-lib-cur-"+rule.ID, "仅当前库", onlyCurrent, func() {
					if curLibRoot == "" {
						a.settingsAIStatusText = "当前尚未绑定本地资产库，请先打开一个库后再限定为「仅当前库」"
						a.settingsAIStatusIsErr = true
						return
					}
					rule.Scope.LibraryRoot = curLibRoot
					a.settingsModelDirty = true
				})
			})

			// 分区：全部 / 素材库 / 收藏夹
			area := rule.Scope.Area
			if area == "" {
				area = core.AIRuleAreaAll
			}
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "分区").FontSize(fs(11.5)).TextColor(ColorTextMuted).Width(56)
				renderChoiceChip(c, "scope-area-all-"+rule.ID, "全部", area == core.AIRuleAreaAll, func() {
					rule.Scope.Area = core.AIRuleAreaAll
					a.settingsModelDirty = true
				})
				renderChoiceChip(c, "scope-area-mat-"+rule.ID, "素材库", area == core.AIRuleAreaMaterials, func() {
					rule.Scope.Area = core.AIRuleAreaMaterials
					a.settingsModelDirty = true
				})
				renderChoiceChip(c, "scope-area-col-"+rule.ID, "收藏夹", area == core.AIRuleAreaCollections, func() {
					rule.Scope.Area = core.AIRuleAreaCollections
					a.settingsModelDirty = true
				})
			})

			// 平台 / 类型 / 标签过滤
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
					ui.Text(c, "平台（逗号分隔）").FontSize(fs(10.5)).TextColor(ColorTextMuted)
					in := ui.TextInput(c.Key("scope-plat-"+rule.ID), &a.settingsRulePlatDraft).
						Placeholder("如 x, zhihu").FontSize(fs(11.5)).FillWidth()
					if in.Changed() {
						rule.Scope.Platforms = splitCommaList(a.settingsRulePlatDraft)
						a.settingsModelDirty = true
					}
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
					ui.Text(c, "类型（逗号分隔）").FontSize(fs(10.5)).TextColor(ColorTextMuted)
					in := ui.TextInput(c.Key("scope-kind-"+rule.ID), &a.settingsRuleKindDraft).
						Placeholder("如 image, note, link").FontSize(fs(11.5)).FillWidth()
					if in.Changed() {
						rule.Scope.Kinds = splitCommaList(a.settingsRuleKindDraft)
						a.settingsModelDirty = true
					}
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
					ui.Text(c, "标签（逗号分隔）").FontSize(fs(10.5)).TextColor(ColorTextMuted)
					in := ui.TextInput(c.Key("scope-tag-"+rule.ID), &a.settingsRuleTagDraft).
						Placeholder("如 灵感, 排版").FontSize(fs(11.5)).FillWidth()
					if in.Changed() {
						rule.Scope.Tags = splitCommaList(a.settingsRuleTagDraft)
						a.settingsModelDirty = true
					}
				})
			})
		})

		// 作用规则 Prompt
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Text(c, "作用规则（Prompt）").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary).Grow(1)
				ui.Text(c, fmt.Sprintf("%d / %d", len([]rune(rule.Prompt)), core.AIRulePromptMaxRunes)).
					FontSize(fs(10.5)).TextColor(ColorTextLight).NoWrap()
			})
			pIn := ui.TextArea(c.Key("rule-prompt-"+rule.ID), &rule.Prompt).
				Placeholder("描述你想让模型如何处理条目内容…").FontSize(fs(12)).FillWidth().Height(84)
			if pIn.Changed() {
				rule.Prompt = truncateRunes(rule.Prompt, core.AIRulePromptMaxRunes)
				a.settingsModelDirty = true
			}
		})

		// 产出位置 + 产出样式 + 字数上限
		ui.Column(c).FillWidth().Gap(8).Padding(10).Radius(9).Background(ColorSurface).Border(1, ColorLine).Children(func() {
			ui.Text(c, "产出规则").FontSize(fs(12)).Bold().TextColor(ColorInk)

			target := rule.Output.Target
			if target == "" {
				target = core.AIRuleOutputTargetMeta
			}
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "产出位置").FontSize(fs(11.5)).TextColor(ColorTextMuted).Width(56)
				renderChoiceChip(c, "out-target-meta-"+rule.ID, "条目元信息", target == core.AIRuleOutputTargetMeta, func() {
					rule.Output.Target = core.AIRuleOutputTargetMeta
					a.settingsModelDirty = true
				})
				renderChoiceChip(c, "out-target-note-"+rule.ID, "追加到备注", target == core.AIRuleOutputTargetNoteAppend, func() {
					rule.Output.Target = core.AIRuleOutputTargetNoteAppend
					a.settingsModelDirty = true
				})
			})

			format := rule.Output.Format
			if format == "" {
				format = core.AIRuleOutputFormatBullets
			}
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "产出样式").FontSize(fs(11.5)).TextColor(ColorTextMuted).Width(56)
				renderChoiceChip(c, "out-fmt-plain-"+rule.ID, "纯文本", format == core.AIRuleOutputFormatPlain, func() {
					rule.Output.Format = core.AIRuleOutputFormatPlain
					a.settingsModelDirty = true
				})
				renderChoiceChip(c, "out-fmt-bullets-"+rule.ID, "要点列表", format == core.AIRuleOutputFormatBullets, func() {
					rule.Output.Format = core.AIRuleOutputFormatBullets
					a.settingsModelDirty = true
				})
				renderChoiceChip(c, "out-fmt-md-"+rule.ID, "Markdown", format == core.AIRuleOutputFormatMarkdown, func() {
					rule.Output.Format = core.AIRuleOutputFormatMarkdown
					a.settingsModelDirty = true
				})
			})

			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "字数上限").FontSize(fs(11.5)).TextColor(ColorTextMuted).Width(56)
				mcIn := ui.TextInput(c.Key("out-maxchars-"+rule.ID), &a.settingsRuleMaxCharTxt).
					Placeholder("600").FontSize(fs(11.5)).Width(84).Shrink(0)
				if mcIn.Changed() {
					if n, err := strconv.Atoi(strings.TrimSpace(a.settingsRuleMaxCharTxt)); err == nil {
						if n < core.AIRuleOutputMinChars {
							n = core.AIRuleOutputMinChars
						}
						if n > core.AIRuleOutputMaxChars {
							n = core.AIRuleOutputMaxChars
						}
						rule.Output.MaxChars = n
						a.settingsModelDirty = true
					}
				}
				ui.Text(c, fmt.Sprintf("范围 %d~%d 字", core.AIRuleOutputMinChars, core.AIRuleOutputMaxChars)).
					FontSize(fs(10.5)).TextColor(ColorTextLight)
			})
		})

		// 单条试跑面板（三段式：Prepare → Run 不写库 → 预览并确认写入/丢弃）
		a.renderRuleTrialPanel(c, *rule)
	})
}

func (a *AppController) renderRuleTrialPanel(c *ui.Context, rule core.AIFeatureRule) {
	targetItem, inScope := a.resolveTrialTargetItem(rule)

	ui.Column(c.Key("settings-rule-trial")).FillWidth().Padding(11).Gap(8).Radius(10).
		Background(ColorSurface).Border(1, ColorLine).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "试跑与预览").FontSize(fs(12.5)).Bold().TextColor(ColorInk).Grow(1)
			if a.store != nil && a.store.ItemCount() > 1 {
				nextBtn := ui.Box(c.Key("trial-cycle-item")).Padding(4, 9).Radius(7).
					Background(ColorPaper).Border(1, ColorLine).Cursor(ui.CursorPointer)
				if nextBtn.Clicked() {
					a.cycleTrialTargetItem()
				}
				nextBtn.Children(func() {
					ui.Text(c, "换一条试跑").FontSize(fs(10.5)).TextColor(ColorInk).NoWrap()
				})
			}
		})

		if targetItem == nil {
			ui.Text(c, "当前资产库暂无条目可供试跑，请先收容任意素材或帖子。").FontSize(fs(11.5)).TextColor(ColorTextMuted)
		} else {
			scopeTag := "命中作用域"
			scopeColor := ColorOnline
			if !inScope {
				scopeTag = "不在作用域内（仍可预览试跑）"
				scopeColor = ColorWarnAccent
			}
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "目标条目："+targetItem.Title).FontSize(fs(11.5)).TextColor(ColorTextPrimary).Grow(1).SingleLine().Ellipsis("…")
				ui.Text(c, scopeTag).FontSize(fs(10.5)).Bold().TextColor(scopeColor).Shrink(0).NoWrap()
			})
		}

		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			runLbl := "单条试跑"
			if a.settingsTrialRunning {
				runLbl = "试跑中…"
			}
			canRun := targetItem != nil && !a.settingsTrialRunning
			runBtn := ui.Box(c.Key("settings-rule-trial-run")).Padding(7, 14).Radius(8).
				Background(ColorAccent).Disabled(!canRun)
			if canRun {
				runBtn.Cursor(ui.CursorPointer)
				if runBtn.Clicked() {
					a.startSelectedRuleTrial(rule, targetItem.ID)
				}
			}
			runBtn.Children(func() {
				ui.Text(c, runLbl).FontSize(fs(12)).Bold().TextColor(ColorAccentText).NoWrap()
			})
		})

		if a.settingsTrialStatusText != "" {
			a.renderSettingsFeedbackBox(c, "settings-trial-status", a.settingsTrialStatusText, a.settingsTrialStatusErr)
		}

		// 试跑结果预览卡（用户确认才写入）
		if res := a.settingsTrialResult; res != nil {
			ui.Column(c.Key("settings-trial-preview")).FillWidth().Padding(10).Gap(8).Radius(9).
				Background(ColorPaper).Border(1, ColorAccent).Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "试跑结果预览").FontSize(fs(12)).Bold().TextColor(ColorInk).Grow(1)
					if strings.TrimSpace(res.Model) != "" {
						ui.Text(c, "模型："+res.Model).FontSize(fs(10.5)).TextColor(ColorTextMuted).NoWrap()
					}
				})
				if !res.InScope {
					a.renderSettingsWarnBox(c, "settings-trial-scope-warn", "提示：该条目不在当前规则的作用域范围内，请确认后再决定是否写入。")
				}
				ui.Box(c).FillWidth().Padding(9).Radius(7).Background(ColorSurface).Border(1, ColorLine).Children(func() {
					ui.Text(c, res.Output).FontSize(fs(11.5)).Wrap().Selectable().LineHeight(1.45).TextColor(ColorTextPrimary)
				})
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					applyBtn := ui.Box(c.Key("settings-trial-apply")).Padding(6, 14).Radius(8).
						Background(ColorAccent).Cursor(ui.CursorPointer)
					if applyBtn.Clicked() {
						a.applyCurrentRuleTrial()
					}
					applyBtn.Children(func() {
						ui.Text(c, "写入到条目").FontSize(fs(11.5)).Bold().TextColor(ColorAccentText).NoWrap()
					})

					discardBtn := ui.Box(c.Key("settings-trial-discard")).Padding(6, 14).Radius(8).
						Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
					if discardBtn.Clicked() {
						a.settingsTrialResult = nil
						a.settingsTrialStatusText = "已丢弃本次试跑预览"
						a.settingsTrialStatusErr = false
					}
					discardBtn.Children(func() {
						ui.Text(c, "丢弃").FontSize(fs(11.5)).TextColor(ColorInk).NoWrap()
					})
				})
			})
		}
	})
}

// MARK: - 公共模型设置控件辅助

// renderProviderModelPoolSection 渲染单个提供方下的「统一下拉搜索多选模型池 + 单模型参数配置」区域。
func (a *AppController) renderProviderModelPoolSection(c *ui.Context, p *core.AIProvider) {
	ui.Column(c.Key("settings-provider-pool-"+p.ID)).FillWidth().Padding(8, 10).Gap(6).Radius(9).
		Background(ColorSurface).Border(1, ColorLine).Children(func() {
		// 统一「下拉 + 搜索」触发条
		chevron := "▾"
		if a.settingsModelDropdownOpen {
			chevron = "▴"
		}
		summaryText := fmt.Sprintf("管理可用模型池：已启用 %d 个", len(p.EnabledModels))
		if len(p.Models.IDs) > 0 {
			summaryText += fmt.Sprintf(" / 已拉取 %d 个", len(p.Models.IDs))
		}
		trigger := ui.Row(c.Key("settings-model-pool-toggle-"+p.ID)).FillWidth().Padding(6, 10).Radius(8).
			Background(ColorPaper).Border(1, ColorLine).AlignItems(ui.Center).Cursor(ui.CursorPointer)
		if trigger.Clicked() {
			a.settingsModelDropdownOpen = !a.settingsModelDropdownOpen
		}
		trigger.Children(func() {
			ui.Text(c, summaryText).FontSize(fs(11.5)).Bold().TextColor(ColorInk).Grow(1).SingleLine().Ellipsis("…")
			ui.Text(c, chevron).FontSize(fs(11.5)).Bold().TextColor(ColorTextMuted).Shrink(0).NoWrap()
		})

		// 展开态：统一搜索框 + 多选勾选列表 + 手动添加模型 ID
		if a.settingsModelDropdownOpen {
			ui.Column(c.Key("settings-fetched-models")).FillWidth().Padding(8).Gap(6).Radius(8).
				Background(ColorPaper).Border(1, ColorLine).Children(func() {
				if len(p.Models.IDs) > 0 {
					ui.TextInput(c.Key("settings-model-search"), &a.settingsModelSearch).
						Placeholder("搜索模型名称…").FontSize(fs(11.5)).FillWidth()

					filtered := filterModelIDs(p.Models.IDs, a.settingsModelSearch, 40)
					if len(filtered) == 0 {
						ui.Text(c, "未搜到匹配模型，可在下方手动添加模型 ID。").FontSize(fs(11)).TextColor(ColorTextLight)
					} else {
						ui.Row(c).FillWidth().Gap(5).Wrap().Children(func() {
							for _, mid := range filtered {
								mid := mid
								_, checked := p.FindEnabledModel(mid)
								bg := ColorSurface
								fg := ColorInk
								bdr := ColorLine
								mark := "☐"
								if checked {
									bg = ColorAccentSoft
									fg = ColorAccent
									bdr = ColorAccent
									mark = "☑"
								}
								chip := ui.Row(c.Key("fetched-model-"+mid)).Padding(3, 8).Gap(4).Radius(11).
									Background(bg).Border(1, bdr).AlignItems(ui.Center).Cursor(ui.CursorPointer)
								if chip.Clicked() {
									a.toggleProviderEnabledModel(p, mid)
								}
								chip.Children(func() {
									ui.Text(c, mark).FontSize(fs(10.5)).Bold().TextColor(fg).NoWrap()
									ui.Text(c, mid).FontSize(fs(11)).TextColor(fg).NoWrap()
								})
							}
						})
					}
				} else {
					ui.Text(c, "尚未拉取远端模型列表，可先点击上方「拉取模型」，或直接在下方手动添加模型 ID。").
						FontSize(fs(11)).Wrap().TextColor(ColorTextMuted)
				}

				// 手动添加自定义模型 ID
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					cIn := ui.TextInput(c.Key("provider-custom-model-"+p.ID), &a.settingsModelCustomIDDraft).
						Placeholder("手动输入自定义模型 ID…").FontSize(fs(11.5)).Grow(1)
					if cIn.Submitted() {
						a.addCustomEnabledModel(p, a.settingsModelCustomIDDraft)
					}
					addBtn := ui.Box(c.Key("provider-custom-model-add-"+p.ID)).Shrink(0).Padding(5, 10).Radius(7).
						Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
					if addBtn.Clicked() {
						a.addCustomEnabledModel(p, a.settingsModelCustomIDDraft)
					}
					addBtn.Children(func() {
						ui.Text(c, "+ 加入模型池").FontSize(fs(11)).Bold().TextColor(ColorInk).NoWrap()
					})
				})
			})
		}

		// 已启用模型池列表（点击任意模型胶囊展开/收起其上下文、最大输出与思考强度参数）
		if len(p.EnabledModels) > 0 {
			ui.Row(c).FillWidth().Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
				for _, em := range p.EnabledModels {
					em := em
					isSel := em.ID == a.settingsSelectedModelID
					bg := ColorPaper
					fg := ColorTextPrimary
					bdr := ColorLine
					if isSel {
						bg = ColorAccentSoft
						fg = ColorAccent
						bdr = ColorAccent
					}
					pill := ui.Box(c.Key("enabled-model-pill-"+p.ID+"-"+em.ID)).Padding(3, 9).Radius(11).
						Background(bg).Border(1, bdr).Cursor(ui.CursorPointer)
					if pill.Clicked() {
						if a.settingsSelectedModelID == em.ID {
							a.settingsSelectedModelID = ""
						} else {
							a.settingsSelectedModelID = em.ID
						}
						a.syncSelectedModelParamDrafts()
					}
					pill.Children(func() {
						ui.Text(c, em.DisplayName()+" · "+formatModelParamsBrief(em)).
							FontSize(fs(10.5)).Bold().TextColor(fg).NoWrap()
					})
				}
			})

			// 查找当前选中的启用模型并渲染参数编辑器
			selIdx := -1
			for i := range p.EnabledModels {
				if p.EnabledModels[i].ID == a.settingsSelectedModelID {
					selIdx = i
					break
				}
			}
			if selIdx >= 0 {
				a.renderEnabledModelParamsEditor(c, p, selIdx)
			}
		}
	})
}

// renderEnabledModelParamsEditor 渲染单个启用模型的参数编辑表单（别名/上下文/最大输出/思考强度/温度/视觉）。
func (a *AppController) renderEnabledModelParamsEditor(c *ui.Context, p *core.AIProvider, idx int) {
	if idx < 0 || idx >= len(p.EnabledModels) {
		return
	}
	em := &p.EnabledModels[idx]
	keyPrefix := "em-" + p.ID + "-" + em.ID

	ui.Column(c.Key(keyPrefix+"-editor")).FillWidth().Padding(10).Gap(8).Radius(8).
		Background(ColorPaper).Border(1, ColorLine).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "模型参数："+em.ID).FontSize(fs(11.5)).Bold().TextColor(ColorInk).Grow(1).SingleLine().Ellipsis("…")
			rmBtn := ui.Box(c.Key(keyPrefix+"-remove")).Shrink(0).Padding(3, 8).Radius(6).
				Background(ColorDangerBg).Border(1, ColorDangerBorder).Cursor(ui.CursorPointer)
			if rmBtn.Clicked() {
				a.toggleProviderEnabledModel(p, em.ID)
			}
			rmBtn.Children(func() {
				ui.Text(c, "移出模型池").FontSize(fs(10)).Bold().TextColor(ColorDangerText).NoWrap()
			})
		})
		if idx >= len(p.EnabledModels) || p.EnabledModels[idx].ID != a.settingsSelectedModelID {
			return
		}

		// 别名
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "显示别名").FontSize(fs(11)).TextColor(ColorTextMuted).Width(68)
			aliasIn := ui.TextInput(c.Key(keyPrefix+"-alias"), &em.Alias).
				Placeholder("可选，如：快模型 / 深度思考").FontSize(fs(11.5)).Grow(1)
			if aliasIn.Changed() {
				a.settingsModelDirty = true
			}
		})

		// 上下文窗口
		ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Text(c, "上下文窗口").FontSize(fs(11)).TextColor(ColorTextMuted).Width(68)
			for _, preset := range []struct {
				label string
				val   int
			}{
				{"32K", 32000},
				{"64K", 64000},
				{"128K", 128000},
				{"200K", 200000},
			} {
				preset := preset
				renderChoiceChip(c, keyPrefix+"-ctx-"+preset.label, preset.label, em.ContextWindow == preset.val, func() {
					em.ContextWindow = preset.val
					a.settingsModelCtxTxt = strconv.Itoa(preset.val)
					a.settingsModelDirty = true
				})
			}
			ctxIn := ui.TextInput(c.Key(keyPrefix+"-ctx-input"), &a.settingsModelCtxTxt).
				Placeholder("32000").FontSize(fs(11)).Width(78).Shrink(0)
			if ctxIn.Changed() {
				if n, err := strconv.Atoi(strings.TrimSpace(a.settingsModelCtxTxt)); err == nil && n >= core.AIModelMinContext {
					if n > core.AIModelMaxContext {
						n = core.AIModelMaxContext
					}
					em.ContextWindow = n
					a.settingsModelDirty = true
				}
			}
		})

		// 最大输出 Tokens
		ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Text(c, "最大输出").FontSize(fs(11)).TextColor(ColorTextMuted).Width(68)
			for _, preset := range []int{1024, 2048, 4096, 8192} {
				preset := preset
				lbl := strconv.Itoa(preset)
				renderChoiceChip(c, keyPrefix+"-maxout-"+lbl, lbl, em.MaxOutputTokens == preset, func() {
					em.MaxOutputTokens = preset
					a.settingsModelMaxOutTxt = lbl
					a.settingsModelDirty = true
				})
			}
			outIn := ui.TextInput(c.Key(keyPrefix+"-maxout-input"), &a.settingsModelMaxOutTxt).
				Placeholder("1024").FontSize(fs(11)).Width(72).Shrink(0)
			if outIn.Changed() {
				if n, err := strconv.Atoi(strings.TrimSpace(a.settingsModelMaxOutTxt)); err == nil && n >= core.AIModelMinMaxOutput {
					if n > core.AIModelMaxMaxOutput {
						n = core.AIModelMaxMaxOutput
					}
					em.MaxOutputTokens = n
					a.settingsModelDirty = true
				}
			}
		})

		// 思考强度（Reasoning Effort）
		ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Text(c, "思考强度").FontSize(fs(11)).TextColor(ColorTextMuted).Width(68)
			for _, opt := range []struct {
				label, val string
			}{
				{"默认", core.AIReasoningDefault},
				{"关闭", core.AIReasoningOff},
				{"低", core.AIReasoningLow},
				{"中", core.AIReasoningMedium},
				{"高", core.AIReasoningHigh},
				{"极高", core.AIReasoningXHigh},
			} {
				opt := opt
				renderChoiceChip(c, keyPrefix+"-reason-"+opt.label, opt.label, em.ReasoningEffort == opt.val, func() {
					em.ReasoningEffort = opt.val
					a.settingsModelDirty = true
				})
			}
		})

		// 温度 + 视觉能力
		ui.Row(c).FillWidth().Gap(10).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Text(c, "温度(0~2)").FontSize(fs(11)).TextColor(ColorTextMuted).Width(68)
			tempIn := ui.TextInput(c.Key(keyPrefix+"-temp"), &a.settingsModelTempTxt).
				Placeholder("留空默认").FontSize(fs(11)).Width(78).Shrink(0)
			if tempIn.Changed() {
				raw := strings.TrimSpace(a.settingsModelTempTxt)
				if raw == "" {
					em.Temperature = nil
					a.settingsModelDirty = true
				} else if v, err := strconv.ParseFloat(raw, 64); err == nil && v >= 0 && v <= 2 {
					em.Temperature = &v
					a.settingsModelDirty = true
				}
			}
			ui.Text(c, "支持视觉").FontSize(fs(11)).TextColor(ColorTextMuted).NoWrap()
			renderSettingsTogglePill(c, keyPrefix+"-vision", em.SupportsVision, func() {
				em.SupportsVision = !em.SupportsVision
				a.settingsModelDirty = true
			})
		})
	})
}

// renderEnabledModelPoolDropdown 渲染下游功能（标题与概要 / 内容蒸馏 / 自定义规则）的统一「下拉 + 搜索」模型池选择器。
func (a *AppController) renderEnabledModelPoolDropdown(c *ui.Context, pickerKey, label, selectedProvID, selectedModel string, onPick func(providerID, modelID string)) {
	pool := a.settingsModelDraft.AllEnabledModels()
	isOpen := a.settingsPoolPickerKey == pickerKey

	// 解析当前绑定展示文案
	currentLabel := "从已配置模型池选择…"
	currentMeta := ""
	for _, opt := range pool {
		if opt.ProviderID == selectedProvID && opt.Model.ID == selectedModel {
			currentLabel = opt.ProviderName + " · " + opt.Model.DisplayName()
			currentMeta = formatModelParamsBrief(opt.Model)
			break
		}
	}
	if currentMeta == "" && strings.TrimSpace(selectedModel) != "" {
		currentLabel = strings.TrimSpace(selectedModel)
		if prov, ok := a.settingsModelDraft.ResolveProvider(selectedProvID); ok && strings.TrimSpace(prov.Name) != "" {
			currentLabel = strings.TrimSpace(prov.Name) + " · " + currentLabel
		}
	}

	ui.Column(c.Key(pickerKey + "-wrap")).FillWidth().Gap(4).Children(func() {
		chevron := "▾"
		if isOpen {
			chevron = "▴"
		}
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, label).FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary).Shrink(0).NoWrap()
			trig := ui.Row(c.Key(pickerKey+"-trigger")).Grow(1).MinWidth(0).Padding(5, 9).Gap(6).Radius(8).
				Background(ColorSurface).Border(1, ColorLine).AlignItems(ui.Center).Cursor(ui.CursorPointer)
			if trig.Clicked() {
				if isOpen {
					a.settingsPoolPickerKey = ""
				} else {
					a.settingsPoolPickerKey = pickerKey
					a.settingsPoolPickerSearch = ""
				}
			}
			trig.Children(func() {
				ui.Text(c, currentLabel).FontSize(fs(11.5)).Bold().TextColor(ColorInk).Grow(1).SingleLine().Ellipsis("…")
				if currentMeta != "" {
					ui.Box(c).Padding(1, 6).Radius(7).Background(ColorAccentSoft).Shrink(0).Children(func() {
						ui.Text(c, currentMeta).FontSize(fs(10)).Bold().TextColor(ColorAccent).NoWrap()
					})
				}
				ui.Text(c, chevron).FontSize(fs(11.5)).Bold().TextColor(ColorTextMuted).Shrink(0).NoWrap()
			})
		})

		if isOpen {
			ui.Column(c.Key(pickerKey+"-menu")).FillWidth().Padding(8).Gap(6).Radius(8).
				Background(ColorSurface).Border(1, ColorAccent.Alpha(0.5)).Children(func() {
				if len(pool) == 0 {
					ui.Text(c, "模型池为空：请先在上方「模型提供方」里勾选要启用的模型。").
						FontSize(fs(11)).Wrap().TextColor(ColorTextMuted)
					return
				}
				ui.TextInput(c.Key(pickerKey+"-search"), &a.settingsPoolPickerSearch).
					Placeholder("搜索已启用模型…").FontSize(fs(11.5)).FillWidth()

				q := strings.ToLower(strings.TrimSpace(a.settingsPoolPickerSearch))
				shown := 0
				for _, opt := range pool {
					opt := opt
					hay := strings.ToLower(opt.ProviderName + " " + opt.Model.ID + " " + opt.Model.Alias)
					if q != "" && !strings.Contains(hay, q) {
						continue
					}
					shown++
					isSel := opt.ProviderID == selectedProvID && opt.Model.ID == selectedModel
					bg := ColorPaper
					fg := ColorInk
					bdr := ColorLine
					if isSel {
						bg = ColorAccentSoft
						fg = ColorAccent
						bdr = ColorAccent
					}
					row := ui.Row(c.Key(pickerKey+"-opt-"+opt.ProviderID+"-"+opt.Model.ID)).FillWidth().
						Padding(6, 9).Gap(8).Radius(7).Background(bg).Border(1, bdr).AlignItems(ui.Center).Cursor(ui.CursorPointer)
					if row.Clicked() {
						onPick(opt.ProviderID, opt.Model.ID)
						a.settingsPoolPickerKey = ""
					}
					row.Children(func() {
						ui.Text(c, opt.ProviderName+" · "+opt.Model.DisplayName()).
							FontSize(fs(11.5)).Bold().TextColor(fg).Grow(1).SingleLine().Ellipsis("…")
						ui.Text(c, formatModelParamsBrief(opt.Model)).
							FontSize(fs(10)).TextColor(ColorTextMuted).Shrink(0).NoWrap()
					})
				}
				if shown == 0 {
					ui.Text(c, "没有匹配的已启用模型").FontSize(fs(11)).TextColor(ColorTextLight)
				}
			})
		}
	})
}

// formatModelParamsBrief 把单模型参数浓缩成简短标签（如「128K · 输出4096 · 思考:高」）。
func formatModelParamsBrief(em core.AIEnabledModel) string {
	n := core.NormalizeAIEnabledModel(em)
	ctxLabel := fmt.Sprintf("%dK", n.ContextWindow/1000)
	if n.ContextWindow < 1000 {
		ctxLabel = strconv.Itoa(n.ContextWindow)
	}
	parts := []string{ctxLabel, fmt.Sprintf("输出%d", n.MaxOutputTokens)}
	if r := reasoningEffortLabel(n.ReasoningEffort); r != "" {
		parts = append(parts, "思考:"+r)
	}
	if n.SupportsVision {
		parts = append(parts, "视觉")
	}
	return strings.Join(parts, " · ")
}

func reasoningEffortLabel(effort string) string {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case core.AIReasoningOff:
		return "关"
	case core.AIReasoningLow:
		return "低"
	case core.AIReasoningMedium:
		return "中"
	case core.AIReasoningHigh:
		return "高"
	case core.AIReasoningXHigh:
		return "极高"
	default:
		return ""
	}
}

func (a *AppController) renderProviderSelectorRow(c *ui.Context, keyPrefix, label, selectedID string, onSelect func(string)) {
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		ui.Text(c, label).FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary)
		if len(a.settingsModelDraft.Providers) == 0 {
			ui.Text(c, "请先在上方新增并配置至少一个模型提供方。").FontSize(fs(11)).TextColor(ColorTextLight)
			return
		}
		ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
			for _, p := range a.settingsModelDraft.Providers {
				p := p
				name := strings.TrimSpace(p.Name)
				if name == "" {
					name = p.ID
				}
				renderChoiceChip(c, keyPrefix+"-"+p.ID, name, selectedID == p.ID, func() {
					onSelect(p.ID)
				})
			}
		})
	})
}

func (a *AppController) renderModelPickerField(c *ui.Context, keyPrefix, label, placeholder, providerID string, modelPtr *string, onChanged func()) {
	ui.Column(c).FillWidth().Gap(5).Children(func() {
		ui.Text(c, label).FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary)
		// 若所选提供方已有拉取的模型列表，展示按搜索词过滤后的快捷点选胶囊
		if prov, ok := a.settingsModelDraft.ResolveProvider(providerID); ok && len(prov.Models.IDs) > 0 {
			picked := filterModelIDs(prov.Models.IDs, a.settingsModelSearch, 12)
			ui.Row(c).FillWidth().Gap(5).Wrap().Children(func() {
				for _, mid := range picked {
					mid := mid
					renderChoiceChip(c, keyPrefix+"-pick-"+mid, mid, strings.TrimSpace(*modelPtr) == mid, func() {
						*modelPtr = mid
						onChanged()
					})
				}
			})
		}
		// 始终提供手动输入兜底
		in := ui.TextInput(c.Key(keyPrefix+"-manual"), modelPtr).
			Placeholder(placeholder).FontSize(fs(12)).FillWidth()
		if in.Changed() {
			onChanged()
		}
	})
}

func renderChoiceChip(c *ui.Context, key, label string, selected bool, onClick func()) {
	bg := ColorSurface
	fg := ColorTextSecondary
	bdr := ColorLine
	if selected {
		bg = ColorAccentSoft
		fg = ColorAccent
		bdr = ColorAccent
	}
	chip := ui.Box(c.Key(key)).Padding(4, 10).Radius(12).Background(bg).Border(1, bdr).Cursor(ui.CursorPointer)
	if chip.Clicked() {
		onClick()
	}
	chip.Children(func() {
		ui.Text(c, label).FontSize(fs(11)).Bold().TextColor(fg).NoWrap()
	})
}

func filterModelIDs(ids []string, query string, limit int) []string {
	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]string, 0, min(limit, len(ids)))
	for _, id := range ids {
		if q != "" && !strings.Contains(strings.ToLower(id), q) {
			continue
		}
		out = append(out, id)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

func splitCommaList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	// 兼容中文逗号与英文逗号
	normalized := strings.ReplaceAll(raw, "，", ",")
	parts := strings.Split(normalized, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, p := range parts {
		s := strings.TrimSpace(p)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// MARK: - 动作实现：保存、拉取模型、测试连接、补生成与三段式试跑

// saveSettingsModels 校验并原子保存 v2 模型设置，成功后重置脏标记并拉动 AI 标题摘要队列。
func (a *AppController) saveSettingsModels() {
	b := a.aiBackend()
	if b == nil {
		return
	}
	draft := cloneAISettings(a.settingsModelDraft)
	draft.Version = core.AISettingsVersion
	for _, r := range draft.Rules {
		if err := core.ValidateAIRule(r); err != nil {
			a.settingsAIStatusText = "保存失败：" + err.Error()
			a.settingsAIStatusIsErr = true
			a.invalidateAll()
			return
		}
	}
	if err := b.UpdateAISettings(draft); err != nil {
		a.settingsAIStatusText = "保存失败：" + sanitizeSettingsSecret(err.Error(), a.collectAllAISecrets()...)
		a.settingsAIStatusIsErr = true
		a.invalidateAll()
		return
	}
	reloaded := ensureAISettingsBaseline(b.AISettings())
	a.settingsModelDraft = cloneAISettings(reloaded)
	a.refreshSettingsModelDiskSnapshot()
	a.settingsModelLoadedRev = core.AISettingsRevision(reloaded)
	a.settingsModelDiskRev = a.settingsModelLoadedRev
	a.settingsModelDraftRev = core.AISettingsRevision(a.settingsModelDraft)
	a.settingsModelDirty = false
	a.settingsAIShowKey = false
	a.settingsAIEditingKey = false
	a.ensureSelectedProviderSynced()
	a.ensureSelectedRuleSynced()

	a.settingsAIStatusText = "模型设置已保存（仅保存在本机 0600 配置文件，不会写进资产库）"
	a.settingsAIStatusIsErr = false
	a.aiSummaryGeneration++
	a.invalidateAll()
	a.pumpAISummary()
}

// fetchSelectedProviderModels 异步调用 FetchAIModels 拉取所选提供方的 /models 列表（带代号防并发串台）。
func (a *AppController) fetchSelectedProviderModels() {
	b := a.aiBackend()
	if b == nil || a.quitting {
		return
	}
	idx := a.selectedProviderIndex()
	if idx < 0 {
		return
	}
	provider := a.settingsModelDraft.Providers[idx]
	a.settingsModelFetchGen++
	gen := a.settingsModelFetchGen
	a.settingsModelFetching = true
	a.settingsModelFetchText = "正在拉取模型列表…"
	a.settingsModelFetchIsErr = false
	a.invalidateAll()

	dispatch := a.aiSummaryDispatch
	win := a.ocrDispatchWindow()
	timeout := time.Duration(provider.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 20 * time.Second
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		ids, err := b.FetchAIModels(ctx, provider)

		finish := func() {
			if a.quitting || gen != a.settingsModelFetchGen {
				return
			}
			a.settingsModelFetching = false
			if err != nil {
				if provider.ID == a.settingsSelectedProviderID {
					safeErr := sanitizeSettingsSecret(err.Error(), a.collectAllAISecrets(provider.APIKey)...)
					a.settingsModelFetchText = "拉取模型失败：" + safeErr
					a.settingsModelFetchIsErr = true
				}
			} else {
				wasClean := !a.settingsModelDirty && !a.isSettingsModelDraftModified()
				normBase := strings.TrimRight(strings.TrimSpace(provider.BaseURL), "/")
				for i := range a.settingsModelDraft.Providers {
					if a.settingsModelDraft.Providers[i].ID == provider.ID {
						a.settingsModelDraft.Providers[i].Models = core.AIModelCache{
							FetchedAt: time.Now().Unix(),
							IDs:       append([]string(nil), ids...),
							BaseURL:   normBase,
						}
						break
					}
				}
				// 后端已自动把已保存提供方的模型缓存合并写盘：同步最新磁盘指纹，避免误报「检测到外部变更」
				a.refreshSettingsModelDiskSnapshot()
				savedHasProvider := false
				if b != nil {
					if _, ok := b.AISettings().ResolveProvider(provider.ID); ok {
						savedHasProvider = true
					}
				}
				if savedHasProvider {
					a.settingsModelLoadedRev = a.settingsModelDiskRev
					if wasClean {
						a.settingsModelDraftRev = core.AISettingsRevision(a.settingsModelDraft)
						a.settingsModelDirty = false
					}
				} else {
					a.settingsModelDirty = true
				}
				if provider.ID == a.settingsSelectedProviderID {
					a.settingsModelFetchText = fmt.Sprintf("已拉取 %d 个可用模型", len(ids))
					a.settingsModelFetchIsErr = false
					a.settingsModelDropdownOpen = true
				}
			}
			a.invalidateAll()
		}

		if dispatch != nil {
			dispatch(finish)
		} else if win != nil {
			win.Update(finish)
		} else {
			finish()
		}
	}()
}

// testSelectedProviderConnection 异步验证当前提供方与选定模型是否连通。
func (a *AppController) testSelectedProviderConnection() {
	b := a.aiBackend()
	if b == nil || a.quitting {
		return
	}
	idx := a.selectedProviderIndex()
	if idx < 0 {
		return
	}
	provider := a.settingsModelDraft.Providers[idx]
	testModel := ""
	if ts, ok := a.settingsModelDraft.Features[core.AIFeatureTitleSummary]; ok && ts.ProviderID == provider.ID && strings.TrimSpace(ts.Model) != "" {
		testModel = strings.TrimSpace(ts.Model)
	}
	if testModel == "" && len(provider.EnabledModels) > 0 {
		testModel = provider.EnabledModels[0].ID
	}
	if testModel == "" && len(provider.Models.IDs) > 0 {
		testModel = provider.Models.IDs[0]
	}
	if testModel == "" {
		if ts, ok := a.settingsModelDraft.Features[core.AIFeatureTitleSummary]; ok {
			testModel = strings.TrimSpace(ts.Model)
		}
	}

	a.settingsAITestGen++
	gen := a.settingsAITestGen
	a.settingsAITesting = true
	a.settingsAITestText = "正在测试连接…"
	a.settingsAITestIsErr = false
	a.invalidateAll()

	dispatch := a.aiSummaryDispatch
	win := a.ocrDispatchWindow()
	timeout := time.Duration(provider.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 20 * time.Second
	}

	go func() {
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		reply, err := b.TestAIProvider(ctx, provider, testModel)
		elapsed := time.Since(start)

		finish := func() {
			if a.quitting || gen != a.settingsAITestGen || provider.ID != a.settingsSelectedProviderID {
				return
			}
			a.settingsAITesting = false
			if err != nil {
				safeErr := sanitizeSettingsSecret(err.Error(), a.collectAllAISecrets(provider.APIKey)...)
				a.settingsAITestText = fmt.Sprintf("连接失败（%dms）：%s", elapsed.Milliseconds(), safeErr)
				a.settingsAITestIsErr = true
			} else {
				msg := strings.TrimSpace(reply)
				if msg == "" {
					msg = "接口响应正常"
				}
				a.settingsAITestText = fmt.Sprintf("连接成功（%dms）：%s", elapsed.Milliseconds(), msg)
				a.settingsAITestIsErr = false
			}
			a.invalidateAll()
		}

		if dispatch != nil {
			dispatch(finish)
		} else if win != nil {
			win.Update(finish)
		} else {
			finish()
		}
	}()
}

// startSettingsAIBackfill 为当前库中尚未生成 AI 标题的收藏夹帖子排队并启动后台队列。
func (a *AppController) startSettingsAIBackfill() {
	if a.store == nil {
		return
	}
	prog, err := a.store.StartAISummaryBackfill()
	if err != nil {
		a.settingsAIStatusText = "启动批量补生成失败：" + sanitizeSettingsSecret(err.Error(), a.collectAllAISecrets()...)
		a.settingsAIStatusIsErr = true
		a.invalidateAll()
		return
	}
	if prog.Total == 0 {
		a.settingsAIStatusText = "当前收藏夹里没有需要补生成的帖子"
		a.settingsAIStatusIsErr = false
		a.invalidateAll()
		return
	}
	a.settingsAIStatusText = fmt.Sprintf("已为 %d 条收藏夹帖子排队补生成摘要", prog.Total)
	a.settingsAIStatusIsErr = false
	a.invalidateAll()
	a.pumpAISummary()
}

// stopSettingsAIBackfill 立即停止正在进行的批量补生成并递增代号丢弃在飞结果。
func (a *AppController) stopSettingsAIBackfill() {
	if a.store == nil {
		return
	}
	a.store.StopAISummaryBackfill()
	a.aiSummaryGeneration++
	a.settingsAIStatusText = "已停止 AI 标题补生成"
	a.settingsAIStatusIsErr = false
	a.invalidateAll()
}

// resolveTrialTargetItem 选择单条试跑目标条目：优先手动选定 -> 主窗当前选中 -> 作用域内最新 -> 库内最新。
// 通过缓存与单次 GroupItems 扫描避免每帧 O(N²) 全库克隆与重复分组。
func (a *AppController) resolveTrialTargetItem(rule core.AIFeatureRule) (*model.AssetItem, bool) {
	if a.store == nil || a.store.ItemCount() == 0 {
		a.settingsTrialCacheKey = ""
		a.settingsTrialCachedItem = nil
		a.settingsTrialCachedInScope = false
		return nil, false
	}
	libRoot := ""
	if a.store.CurrentLocation != nil {
		libRoot = a.store.CurrentLocation.RootPath
	}
	selectedID := ""
	if a.view != nil {
		selectedID = a.view.SelectedItemID
	}
	cacheKey := fmt.Sprintf("%d|%d|%s|%s|%s|%s|%s|%s|%s|%s",
		a.store.ItemCount(),
		a.settingsTrialCacheBump,
		libRoot,
		selectedID,
		a.settingsTrialTargetID,
		rule.Scope.LibraryRoot,
		rule.Scope.Area,
		strings.Join(rule.Scope.Platforms, ","),
		strings.Join(rule.Scope.Kinds, ","),
		strings.Join(rule.Scope.Tags, ","),
	)
	if a.settingsTrialCacheKey == cacheKey {
		if a.settingsTrialCachedItem == nil {
			return nil, false
		}
		cp := *a.settingsTrialCachedItem
		return &cp, a.settingsTrialCachedInScope
	}

	var resolved *model.AssetItem
	inScope := false

	// 1. 显式指定或主窗选中：最多查 1 次组卡，不扫全库
	for _, candidateID := range []string{a.settingsTrialTargetID, selectedID} {
		if candidateID == "" {
			continue
		}
		if grp, ok := a.store.GroupForItem(candidateID); ok {
			cp := grp.Cover
			resolved = &cp
			inScope = core.MatchAIRule(rule, grp, libRoot)
			break
		}
		if it, ok := a.store.ItemByID(candidateID); ok {
			cp := it
			resolved = &cp
			inScope = core.MatchAIRule(rule, model.ItemGroup{Key: it.ID, Cover: it, Members: []model.AssetItem{it}}, libRoot)
			break
		}
	}

	// 2. 未指定目标时：全库只执行一次 GroupItems，线性扫描（O(N) 而非 O(N²)）
	if resolved == nil {
		groups := model.GroupItems(a.store.Items())
		if len(groups) > 0 {
			for _, grp := range groups {
				if core.MatchAIRule(rule, grp, libRoot) {
					cp := grp.Cover
					resolved = &cp
					inScope = true
					break
				}
			}
			if resolved == nil {
				cp := groups[0].Cover
				resolved = &cp
				inScope = false
			}
		}
	}

	a.settingsTrialCacheKey = cacheKey
	if resolved != nil {
		cp := *resolved
		a.settingsTrialCachedItem = &cp
	} else {
		a.settingsTrialCachedItem = nil
	}
	a.settingsTrialCachedInScope = inScope
	return resolved, inScope
}

func (a *AppController) cycleTrialTargetItem() {
	if a.store == nil {
		return
	}
	items := a.store.Items()
	if len(items) == 0 {
		return
	}
	curID := a.settingsTrialTargetID
	if curID == "" && a.view != nil {
		curID = a.view.SelectedItemID
	}
	nextIdx := 0
	for i, it := range items {
		if it.ID == curID {
			nextIdx = (i + 1) % len(items)
			break
		}
	}
	a.settingsTrialTargetID = items[nextIdx].ID
	a.settingsTrialResult = nil
	a.settingsTrialStatusText = ""
	a.settingsTrialStatusErr = false
}

// startSelectedRuleTrial 走三段式试跑的前两段：主线程 Prepare → 后台 worker Run（绝不写库）。
func (a *AppController) startSelectedRuleTrial(rule core.AIFeatureRule, itemID string) {
	b := a.aiBackend()
	if b == nil || a.quitting {
		return
	}
	if err := core.ValidateAIRule(rule); err != nil {
		a.settingsTrialStatusText = "规则校验未通过：" + err.Error()
		a.settingsTrialStatusErr = true
		a.invalidateAll()
		return
	}
	job, err := b.PrepareAIRuleTrial(core.AIRuleTrialInput{
		Rule:   rule,
		ItemID: itemID,
	})
	if err != nil {
		a.settingsTrialStatusText = "准备试跑失败：" + sanitizeSettingsSecret(err.Error(), a.collectAllAISecrets()...)
		a.settingsTrialStatusErr = true
		a.invalidateAll()
		return
	}

	a.settingsTrialGen++
	gen := a.settingsTrialGen
	a.settingsTrialRunning = true
	a.settingsTrialResult = nil
	a.settingsTrialStatusText = "正在执行单条试跑（仅预览，不会自动写库）…"
	a.settingsTrialStatusErr = false
	a.invalidateAll()

	dispatch := a.aiSummaryDispatch
	win := a.ocrDispatchWindow()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		res, runErr := b.RunAIRuleTrial(ctx, job)

		finish := func() {
			if a.quitting || gen != a.settingsTrialGen {
				return
			}
			a.settingsTrialRunning = false
			if runErr != nil {
				a.settingsTrialStatusText = "试跑执行失败：" + sanitizeSettingsSecret(runErr.Error(), a.collectAllAISecrets()...)
				a.settingsTrialStatusErr = true
			} else {
				cp := res
				a.settingsTrialResult = &cp
				a.settingsTrialStatusText = "试跑完成：请检查预览后点击「写入到条目」或「丢弃」"
				a.settingsTrialStatusErr = false
			}
			a.invalidateAll()
		}

		if dispatch != nil {
			dispatch(finish)
		} else if win != nil {
			win.Update(finish)
		} else {
			finish()
		}
	}()
}

// applyCurrentRuleTrial 走三段式试跑的第三段：若目标为 note_append 且检查器正聚焦编辑该条目备注，先拦截提示防覆盖。
func (a *AppController) applyCurrentRuleTrial() {
	b := a.aiBackend()
	res := a.settingsTrialResult
	if b == nil || res == nil {
		return
	}
	if res.Target == core.AIRuleOutputTargetNoteAppend && a.isInspectorEditingItemNote(res.ItemID) {
		a.settingsTrialStatusText = "右侧检查器正在编辑该条目的备注草稿，请先保存或退出备注编辑后再写入，以免覆盖未保存内容"
		a.settingsTrialStatusErr = true
		a.invalidateAll()
		return
	}
	if err := b.ApplyAIRuleTrial(*res); err != nil {
		a.settingsTrialStatusText = "写入条目失败：" + sanitizeSettingsSecret(err.Error(), a.collectAllAISecrets()...)
		a.settingsTrialStatusErr = true
		a.invalidateAll()
		return
	}
	a.settingsTrialResult = nil
	a.settingsTrialStatusText = "已将试跑结果写入条目"
	a.settingsTrialStatusErr = false
	if a.view != nil {
		a.view.MainBannerToast = "规则试跑结果已写入条目"
	}
	// 若主窗检查器正展示该条目，强制重新同步草稿
	if a.store != nil && a.inspDraftItemID == res.ItemID {
		a.inspGroupKey = ""
		if grp := a.view.SelectedGroup(a.store); grp != nil {
			a.syncInspectorGroupDrafts(grp)
		}
	}
	a.invalidateAll()
}
