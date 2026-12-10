package ai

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
		state.kind, state.detail = aiConfigFileCorrupt, "不是合法的 JSON 对象"
		if err != nil {
			state.detail = err.Error()
		}
		return state, nil
	}
	rawVersion, hasVersion := envelope["version"]
	if !hasVersion {
		var cfg AIConfig
		if err := json.Unmarshal(data, &cfg); err != nil {
			state.kind, state.detail = aiConfigFileCorrupt, err.Error()
			return state, nil
		}
		state.kind = aiConfigFileV1
		return state, nil
	}
	if err := json.Unmarshal(rawVersion, &state.version); err != nil {
		state.kind, state.detail = aiConfigFileCorrupt, "version 字段必须是整数"
		return state, nil
	}
	switch {
	case state.version > AISettingsVersion:
		state.kind = aiConfigFileFuture
	case state.version == AISettingsVersion:
		state.kind = aiConfigFileV2
		if _, err := decodeAISettings(data); err != nil {
			state.kind, state.detail = aiConfigFileCorrupt, err.Error()
		}
	case state.version == 0 || state.version == 1:
		state.kind = aiConfigFileV1
	default:
		state.kind, state.detail = aiConfigFileCorrupt, fmt.Sprintf("不支持的配置版本 %d", state.version)
	}
	return state, nil
}

// LoadAISettings 只读加载 v2 配置（v1 仅在内存迁移，绝不写盘）。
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
			p := AIProvider{ID: "p_default_v1", Name: "默认接口", Kind: AIProviderKindOpenAICompat, BaseURL: cfg.BaseURL, APIKey: cfg.APIKey, TimeoutSec: cfg.TimeoutSec}
			settings.Providers = []AIProvider{p}
			settings.Features[AIFeatureTitleSummary] = AIFeatureBinding{Enabled: cfg.Enabled, ProviderID: p.ID, Model: cfg.Model}
		}
		return normalizeAISettings(settings)
	case aiConfigFileV2:
		return decodeAISettings(state.data)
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

func normalizeAISettings(settings AISettings) (AISettings, error) {
	settings.Version = AISettingsVersion
	if settings.Providers == nil {
		settings.Providers = []AIProvider{}
	}
	if settings.Features == nil {
		settings.Features = make(map[string]AIFeatureBinding)
	}
	for _, fid := range []string{AIFeatureTitleSummary, AIFeatureDistill, AIFeatureSummarize, AIFeatureTranslate, AIFeatureKeyPoints, AIFeatureEmbedding} {
		if _, ok := settings.Features[fid]; !ok {
			settings.Features[fid] = AIFeatureBinding{}
		}
	}
	providerIDs := make(map[string]bool)
	for i := range settings.Providers {
		p := &settings.Providers[i]
		p.ID = firstNonEmpty(p.ID, NewAIProviderID())
		if providerIDs[p.ID] {
			return DefaultAISettings(), fmt.Errorf("模型提供方 ID 重复：%s", p.ID)
		}
		providerIDs[p.ID] = true
		p.Name = strings.TrimSpace(p.Name)
		p.Kind = firstNonEmpty(p.Kind, AIProviderKindOpenAICompat)
		p.BaseURL = strings.TrimSpace(p.BaseURL)
		if p.BaseURL != "" {
			if normalized, err := ValidateAIBaseURL(p.BaseURL); err == nil {
				p.BaseURL = normalized
			}
		}
		p.APIKey = strings.TrimSpace(p.APIKey)
		p.TimeoutSec = NormalizeAIConfig(AIConfig{TimeoutSec: p.TimeoutSec}).TimeoutSec
		if p.Models.IDs == nil {
			p.Models.IDs = []string{}
		}
		if len(p.EnabledModels) > 0 {
			seen := make(map[string]bool, len(p.EnabledModels))
			cleaned := make([]AIEnabledModel, 0, len(p.EnabledModels))
			for _, m := range p.EnabledModels {
				if nm := NormalizeAIEnabledModel(m); nm.ID != "" && !seen[nm.ID] {
					seen[nm.ID] = true
					cleaned = append(cleaned, nm)
				}
			}
			p.EnabledModels = cleaned
		}
	}
	for i := range settings.Providers {
		p := &settings.Providers[i]
		if len(p.EnabledModels) > 0 {
			continue
		}
		seen := make(map[string]bool)
		addCompat := func(pid, mid string) {
			if mid = strings.TrimSpace(mid); strings.TrimSpace(pid) == p.ID && mid != "" && !seen[mid] {
				seen[mid] = true
				p.EnabledModels = append(p.EnabledModels, NormalizeAIEnabledModel(AIEnabledModel{ID: mid}))
			}
		}
		for _, b := range settings.Features {
			addCompat(b.ProviderID, b.Model)
		}
		for _, r := range settings.Rules {
			addCompat(r.ProviderID, r.Model)
		}
	}
	ruleIDs := make(map[string]bool)
	hasBuiltinDistill := false
	for i := range settings.Rules {
		r := &settings.Rules[i]
		r.ID = firstNonEmpty(r.ID, NewAIRuleID())
		if ruleIDs[r.ID] {
			return DefaultAISettings(), fmt.Errorf("AI 规则 ID 重复：%s", r.ID)
		}
		ruleIDs[r.ID] = true
		NormalizeAIRule(r)
		if r.ID == "r_builtin_distill" && r.Kind == AIRuleKindDistill {
			hasBuiltinDistill = true
		}
	}
	if !hasBuiltinDistill {
		settings.Rules = append([]AIFeatureRule{DefaultDistillRule()}, settings.Rules...)
	}
	return settings, nil
}

// SaveAISettings 校验并原子保存 AI 配置（覆盖 v1/损坏前先 0600 备份，高版本拒写）。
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
	for _, p := range settings.Providers {
		if p.BaseURL == "" {
			continue
		}
		if _, err := ValidateAIBaseURL(p.BaseURL); err != nil {
			for fid, b := range settings.Features {
				if b.Enabled && b.ProviderID == p.ID {
					return fmt.Errorf("功能 %s 绑定的提供方 %s 地址无效: %w", fid, p.Name, err)
				}
			}
			for _, r := range settings.Rules {
				if r.Enabled && r.ProviderID == p.ID {
					return fmt.Errorf("规则 %s 绑定的提供方地址无效: %w", r.Name, err)
				}
			}
		}
	}
	for fid, b := range settings.Features {
		if !b.Enabled {
			continue
		}
		p, ok := settings.ResolveProvider(b.ProviderID)
		if !ok {
			return fmt.Errorf("功能 %s 已开启，但绑定的模型提供方不存在", fid)
		}
		if _, err := ValidateAIBaseURL(p.BaseURL); err != nil {
			return err
		}
	}
	for _, r := range settings.Rules {
		if err := ValidateAIRule(r); err != nil {
			return fmt.Errorf("规则 %s 校验失败: %w", r.Name, err)
		}
	}
	return nil
}

var ErrAIRuleOutputTooLarge = errors.New("AI 产出写入后会超过 16KB 元信息上限，请调小字数上限")
