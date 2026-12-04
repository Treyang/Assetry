package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"assetry/internal/core/appconfig"
)

type aiConfigFileKind int

const (
	aiConfigFileCorrupt aiConfigFileKind = iota
	aiConfigFileV1
	aiConfigFileV2
	aiConfigFileFuture
)

type aiConfigFileState struct {
	data    []byte
	exists  bool
	kind    aiConfigFileKind
	version int
	detail  string
}

// inspectAIConfigFile 只识别文件版本与完整性，不做任何磁盘改写。
func inspectAIConfigFile(path string) (aiConfigFileState, error) {
	data, exists, err := appconfig.ReadConfigFile(path)
	if err != nil {
		return aiConfigFileState{}, fmt.Errorf("读取 AI 配置失败: %w", err)
	}
	state := aiConfigFileState{data: data, exists: exists}
	if !exists || strings.TrimSpace(string(data)) == "" {
		return state, nil
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(data, &envelope); err != nil || envelope == nil {
		state.kind = aiConfigFileCorrupt
		state.detail = "不是合法的 JSON 对象"
		if err != nil {
			state.detail = err.Error()
		}
		return state, nil
	}
	rawVersion, hasVersion := envelope["version"]
	if !hasVersion {
		var cfg AIConfig
		if err := json.Unmarshal(data, &cfg); err != nil {
			state.kind = aiConfigFileCorrupt
			state.detail = err.Error()
			return state, nil
		}
		state.kind = aiConfigFileV1
		return state, nil
	}
	if err := json.Unmarshal(rawVersion, &state.version); err != nil {
		state.kind = aiConfigFileCorrupt
		state.detail = "version 字段必须是整数"
		return state, nil
	}
	switch {
	case state.version > AISettingsVersion:
		state.kind = aiConfigFileFuture
	case state.version == AISettingsVersion:
		state.kind = aiConfigFileV2
		if _, err := decodeAISettings(data); err != nil {
			state.kind = aiConfigFileCorrupt
			state.detail = err.Error()
		}
	case state.version == 0 || state.version == 1:
		state.kind = aiConfigFileV1
	default:
		state.kind = aiConfigFileCorrupt
		state.detail = fmt.Sprintf("不支持的配置版本 %d", state.version)
	}
	return state, nil
}

// LoadAISettings 读取 v2 配置；v1 仅在内存迁移，读操作绝不落盘。
func LoadAISettings(path string) (AISettings, error) {
	state, err := inspectAIConfigFile(path)
	if err != nil {
		return DefaultAISettings(), err
	}
	if !state.exists || strings.TrimSpace(string(state.data)) == "" {
		return DefaultAISettings(), nil
	}
	switch state.kind {
	case aiConfigFileV1:
		var cfg AIConfig
		if err := json.Unmarshal(state.data, &cfg); err != nil {
			return DefaultAISettings(), fmt.Errorf("AI 配置文件内容损坏（已保留原文件，未做任何改写）: %w", err)
		}
		settings := DefaultAISettings()
		if cfg.BaseURL != "" || cfg.Model != "" || cfg.APIKey != "" || cfg.Enabled {
			provider := AIProvider{ID: "p_default_v1", Name: "默认接口", Kind: AIProviderKindOpenAICompat, BaseURL: cfg.BaseURL, APIKey: cfg.APIKey, TimeoutSec: cfg.TimeoutSec}
			settings.Providers = []AIProvider{provider}
			settings.Features[AIFeatureTitleSummary] = AIFeatureBinding{Enabled: cfg.Enabled, ProviderID: provider.ID, Model: cfg.Model}
		}
		return normalizeAISettings(settings)
	case aiConfigFileV2:
		settings, err := decodeAISettings(state.data)
		if err != nil {
			return DefaultAISettings(), err
		}
		return settings, nil
	case aiConfigFileFuture:
		return DefaultAISettings(), fmt.Errorf("配置来自更新版本的 assetry（version=%d），当前版本只支持到 %d；为避免丢失配置，已拒绝读取", state.version, AISettingsVersion)
	default:
		return DefaultAISettings(), fmt.Errorf("AI 配置文件内容损坏（已保留原文件，未做任何改写）：%s", state.detail)
	}
}

func decodeAISettings(data []byte) (AISettings, error) {
	var settings AISettings
	if err := json.Unmarshal(data, &settings); err != nil {
		return DefaultAISettings(), fmt.Errorf("AI 配置文件内容损坏（已保留原文件，未做任何改写）: %w", err)
	}
	return normalizeAISettings(settings)
}

// normalizeAISettings 补齐缺省字段并生成缺失 ID；重复 ID 明确报错，避免静默覆盖。
func normalizeAISettings(settings AISettings) (AISettings, error) {
	settings.Version = AISettingsVersion
	if settings.Providers == nil {
		settings.Providers = []AIProvider{}
	}
	if settings.Features == nil {
		settings.Features = make(map[string]AIFeatureBinding)
	}
	if _, ok := settings.Features[AIFeatureTitleSummary]; !ok {
		settings.Features[AIFeatureTitleSummary] = AIFeatureBinding{}
	}
	if _, ok := settings.Features[AIFeatureDistill]; !ok {
		settings.Features[AIFeatureDistill] = AIFeatureBinding{}
	}
	providerIDs := make(map[string]bool)
	for i := range settings.Providers {
		provider := &settings.Providers[i]
		provider.ID = strings.TrimSpace(provider.ID)
		if provider.ID == "" {
			provider.ID = NewAIProviderID()
		}
		if providerIDs[provider.ID] {
			return DefaultAISettings(), fmt.Errorf("模型提供方 ID 重复：%s", provider.ID)
		}
		providerIDs[provider.ID] = true
		provider.Name = strings.TrimSpace(provider.Name)
		provider.Kind = strings.TrimSpace(provider.Kind)
		if provider.Kind == "" {
			provider.Kind = AIProviderKindOpenAICompat
		}
		provider.BaseURL = strings.TrimSpace(provider.BaseURL)
		if provider.BaseURL != "" {
			if normalized, err := ValidateAIBaseURL(provider.BaseURL); err == nil {
				provider.BaseURL = normalized
			}
		}
		provider.APIKey = strings.TrimSpace(provider.APIKey)
		provider.TimeoutSec = normalizeAIConfig(AIConfig{TimeoutSec: provider.TimeoutSec}).TimeoutSec
		if provider.Models.IDs == nil {
			provider.Models.IDs = []string{}
		}
		// 规范化已启用模型池（去重保序，清洗上下文/输出上限/思考强度/温度）
		if len(provider.EnabledModels) > 0 {
			seenModels := make(map[string]bool, len(provider.EnabledModels))
			cleaned := make([]AIEnabledModel, 0, len(provider.EnabledModels))
			for _, m := range provider.EnabledModels {
				nm := NormalizeAIEnabledModel(m)
				if nm.ID == "" || seenModels[nm.ID] {
					continue
				}
				seenModels[nm.ID] = true
				cleaned = append(cleaned, nm)
			}
			provider.EnabledModels = cleaned
		}
	}
	// 向下兼容：若某提供方尚未维护 EnabledModels，则自动把当前 Features / Rules 已绑定的模型收入模型池
	for i := range settings.Providers {
		p := &settings.Providers[i]
		if len(p.EnabledModels) > 0 {
			continue
		}
		seen := make(map[string]bool)
		addCompat := func(pid, mid string) {
			if strings.TrimSpace(pid) != p.ID {
				return
			}
			mid = strings.TrimSpace(mid)
			if mid == "" || seen[mid] {
				return
			}
			seen[mid] = true
			p.EnabledModels = append(p.EnabledModels, NormalizeAIEnabledModel(AIEnabledModel{ID: mid}))
		}
		for _, binding := range settings.Features {
			addCompat(binding.ProviderID, binding.Model)
		}
		for _, rule := range settings.Rules {
			addCompat(rule.ProviderID, rule.Model)
		}
	}
	ruleIDs := make(map[string]bool)
	hasBuiltinDistill := false
	for i := range settings.Rules {
		rule := &settings.Rules[i]
		rule.ID = strings.TrimSpace(rule.ID)
		if rule.ID == "" {
			rule.ID = NewAIRuleID()
		}
		if ruleIDs[rule.ID] {
			return DefaultAISettings(), fmt.Errorf("AI 规则 ID 重复：%s", rule.ID)
		}
		ruleIDs[rule.ID] = true
		normalizeAIRule(rule)
		if rule.ID == "r_builtin_distill" && rule.Kind == AIRuleKindDistill {
			hasBuiltinDistill = true
		}
	}
	if !hasBuiltinDistill {
		settings.Rules = append([]AIFeatureRule{DefaultDistillRule()}, settings.Rules...)
	}
	return settings, nil
}

// SaveAISettings 校验并原子保存；旧版与损坏文件先保留原始字节，高版本拒绝覆盖。
func SaveAISettings(path string, settings AISettings) error {
	state, err := inspectAIConfigFile(path)
	if err != nil {
		return err
	}
	if state.exists && state.kind == aiConfigFileFuture {
		return fmt.Errorf("配置来自更新版本的 assetry（version=%d），当前版本拒绝覆盖；请先备份文件或升级 assetry", state.version)
	}
	normalized, err := normalizeAISettings(settings)
	if err != nil {
		return err
	}
	if err := validateAISettings(normalized); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if state.exists && state.kind == aiConfigFileV1 {
		if err := appconfig.BackupConfigFile(path, filepath.Join(dir, "ai-config.v1.bak.json"), false); err != nil {
			return fmt.Errorf("备份旧版 AI 配置失败，已中止保存: %w", err)
		}
	}
	if state.exists && state.kind == aiConfigFileCorrupt {
		name := fmt.Sprintf("ai-config.corrupt-%s.json", time.Now().Format("20060102-150405.000000000"))
		if err := appconfig.BackupConfigFile(path, filepath.Join(dir, name), false); err != nil {
			return fmt.Errorf("备份损坏的 AI 配置失败，已中止保存: %w", err)
		}
	}
	data, err := json.MarshalIndent(normalized, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化 AI 设置失败: %w", err)
	}
	return appconfig.WriteConfigFileAtomic(path, data)
}

func validateAISettings(settings AISettings) error {
	for _, provider := range settings.Providers {
		if provider.BaseURL != "" {
			_, err := ValidateAIBaseURL(provider.BaseURL)
			if err == nil {
				continue
			}
			for featureID, binding := range settings.Features {
				if binding.Enabled && binding.ProviderID == provider.ID {
					return fmt.Errorf("功能 %s 绑定的提供方 %s 地址无效: %w", featureID, provider.Name, err)
				}
			}
			for _, rule := range settings.Rules {
				if rule.Enabled && rule.ProviderID == provider.ID {
					return fmt.Errorf("规则 %s 绑定的提供方地址无效: %w", rule.Name, err)
				}
			}
		}
	}
	for featureID, binding := range settings.Features {
		if !binding.Enabled {
			continue
		}
		provider, ok := settings.ResolveProvider(binding.ProviderID)
		if !ok {
			return fmt.Errorf("功能 %s 已开启，但绑定的模型提供方不存在", featureID)
		}
		if _, err := ValidateAIBaseURL(provider.BaseURL); err != nil {
			return err
		}
	}
	for _, rule := range settings.Rules {
		if err := ValidateAIRule(rule); err != nil {
			return fmt.Errorf("规则 %s 校验失败: %w", rule.Name, err)
		}
	}
	return nil
}

// UpdateAISettings 保存 v2 设置，作废旧任务并回收处理中状态。
func (s *LibraryStore) UpdateAISettings(settings AISettings) error {
	if s == nil || strings.TrimSpace(s.aiConfigPath) == "" {
		return errAIConfigPathUnset
	}
	s.aiConfigMu.Lock()
	err := SaveAISettings(s.aiConfigPath, settings)
	s.aiConfigMu.Unlock()
	if err != nil {
		return err
	}
	s.invalidateAISummaryGeneration()
	if s.db != nil && !s.IsLibraryReadOnly && !s.IsLibraryDisconnected {
		return s.updateAIStatusRows(map[string]string{aiTitleStatusProcessing: aiTitleStatusPending})
	}
	return nil
}

var errAIRuleOutputTooLarge = errors.New("AI 产出写入后会超过 16KB 元信息上限，请调小字数上限")
