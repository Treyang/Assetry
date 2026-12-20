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

var ErrAIRuleOutputTooLarge = errors.New("AI 产出写入后会超过 16KB 元信息上限，请调小字数上限")

func inspectAIConfigFile(path string) (aiConfigFileState, error) {
	data, exists, err := appconfig.ReadConfigFile(path)
	if err != nil {
		return aiConfigFileState{}, fmt.Errorf("读取 AI 配置失败: %w", err)
	}
	state := aiConfigFileState{data: data, exists: exists}
	if !exists || strings.TrimSpace(string(data)) == "" {
		return state, nil
	}
	var env map[string]json.RawMessage
	if err := json.Unmarshal(data, &env); err != nil || env == nil {
		state.kind, state.detail = aiConfigFileCorrupt, "不是合法的 JSON 对象"
		if err != nil {
			state.detail = err.Error()
		}
		return state, nil
	}
	rawVer, hasVer := env["version"]
	if !hasVer {
		var cfg AIConfig
		if err := json.Unmarshal(data, &cfg); err != nil {
			state.kind, state.detail = aiConfigFileCorrupt, err.Error()
			return state, nil
		}
		state.kind = aiConfigFileV1
		return state, nil
	}
	if err := json.Unmarshal(rawVer, &state.version); err != nil {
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

func LoadAISettings(path string) (AISettings, error) {
	state, err := inspectAIConfigFile(path)
	if err != nil || !state.exists || strings.TrimSpace(string(state.data)) == "" {
		return DefaultAISettings(), err
	}
	switch state.kind {
	case aiConfigFileV1:
		var cfg AIConfig
		if err := json.Unmarshal(state.data, &cfg); err != nil {
			return DefaultAISettings(), fmt.Errorf("AI 配置文件内容损坏（已保留原文件，未做任何改写）: %w", err)
		}
		s := DefaultAISettings()
		if cfg.BaseURL != "" || cfg.Model != "" || cfg.APIKey != "" || cfg.Enabled {
			p := AIProvider{ID: "p_default_v1", Name: "默认接口", Kind: AIProviderKindOpenAICompat, BaseURL: cfg.BaseURL, APIKey: cfg.APIKey, TimeoutSec: cfg.TimeoutSec}
			s.Providers, s.Features[AIFeatureTitleSummary] = []AIProvider{p}, AIFeatureBinding{Enabled: cfg.Enabled, ProviderID: p.ID, Model: cfg.Model}
		}
		return normalizeAISettings(s)
	case aiConfigFileV2:
		return decodeAISettings(state.data)
	case aiConfigFileFuture:
		return DefaultAISettings(), fmt.Errorf("配置来自更新版本的 assetry（version=%d），当前版本只支持到 %d；为避免丢失配置，已拒绝读取", state.version, AISettingsVersion)
	default:
		return DefaultAISettings(), fmt.Errorf("AI 配置文件内容损坏（已保留原文件，未做任何改写）：%s", state.detail)
	}
}

func decodeAISettings(data []byte) (AISettings, error) {
	var s AISettings
	if err := json.Unmarshal(data, &s); err != nil {
		return DefaultAISettings(), fmt.Errorf("AI 配置文件内容损坏（已保留原文件，未做任何改写）: %w", err)
	}
	return normalizeAISettings(s)
}

func normalizeAISettings(s AISettings) (AISettings, error) {
	s.Version = AISettingsVersion
	if s.Providers == nil {
		s.Providers = []AIProvider{}
	}
	if s.Features == nil {
		s.Features = make(map[string]AIFeatureBinding)
	}
	for _, fid := range []string{AIFeatureTitleSummary, AIFeatureDistill, AIFeatureSummarize, AIFeatureTranslate, AIFeatureKeyPoints, AIFeatureEmbedding} {
		if _, ok := s.Features[fid]; !ok {
			s.Features[fid] = AIFeatureBinding{}
		}
	}
	pIDs := make(map[string]bool)
	for i := range s.Providers {
		p := &s.Providers[i]
		p.ID = firstNonEmpty(p.ID, NewAIProviderID())
		if pIDs[p.ID] {
			return DefaultAISettings(), fmt.Errorf("模型提供方 ID 重复：%s", p.ID)
		}
		pIDs[p.ID] = true
		p.Name, p.Kind, p.BaseURL, p.APIKey = strings.TrimSpace(p.Name), firstNonEmpty(p.Kind, AIProviderKindOpenAICompat), strings.TrimSpace(p.BaseURL), strings.TrimSpace(p.APIKey)
		if p.BaseURL != "" {
			if n, err := ValidateAIBaseURL(p.BaseURL); err == nil {
				p.BaseURL = n
			}
		}
		p.TimeoutSec = NormalizeAIConfig(AIConfig{TimeoutSec: p.TimeoutSec}).TimeoutSec
		if p.Models.IDs == nil {
			p.Models.IDs = []string{}
		}
		if len(p.EnabledModels) > 0 {
			seen, cleaned := make(map[string]bool, len(p.EnabledModels)), make([]AIEnabledModel, 0, len(p.EnabledModels))
			for _, m := range p.EnabledModels {
				if nm := NormalizeAIEnabledModel(m); nm.ID != "" && !seen[nm.ID] {
					seen[nm.ID], cleaned = true, append(cleaned, nm)
				}
			}
			p.EnabledModels = cleaned
		}
	}
	for i := range s.Providers {
		p := &s.Providers[i]
		if len(p.EnabledModels) > 0 {
			continue
		}
		seen := make(map[string]bool)
		addCompat := func(pid, mid string) {
			if mid = strings.TrimSpace(mid); strings.TrimSpace(pid) == p.ID && mid != "" && !seen[mid] {
				seen[mid], p.EnabledModels = true, append(p.EnabledModels, NormalizeAIEnabledModel(AIEnabledModel{ID: mid}))
			}
		}
		for _, b := range s.Features {
			addCompat(b.ProviderID, b.Model)
		}
		for _, r := range s.Rules {
			addCompat(r.ProviderID, r.Model)
		}
	}
	rIDs, hasDistill := make(map[string]bool), false
	for i := range s.Rules {
		r := &s.Rules[i]
		r.ID = firstNonEmpty(r.ID, NewAIRuleID())
		if rIDs[r.ID] {
			return DefaultAISettings(), fmt.Errorf("AI 规则 ID 重复：%s", r.ID)
		}
		rIDs[r.ID] = true
		NormalizeAIRule(r)
		hasDistill = hasDistill || (r.ID == "r_builtin_distill" && r.Kind == AIRuleKindDistill)
	}
	if !hasDistill {
		s.Rules = append([]AIFeatureRule{DefaultDistillRule()}, s.Rules...)
	}
	return s, nil
}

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
	} else if state.exists && state.kind == aiConfigFileCorrupt {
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

func validateAISettings(s AISettings) error {
	for _, p := range s.Providers {
		if p.BaseURL == "" {
			continue
		}
		if _, err := ValidateAIBaseURL(p.BaseURL); err != nil {
			for fid, b := range s.Features {
				if b.Enabled && b.ProviderID == p.ID {
					return fmt.Errorf("功能 %s 绑定的提供方 %s 地址无效: %w", fid, p.Name, err)
				}
			}
			for _, r := range s.Rules {
				if r.Enabled && r.ProviderID == p.ID {
					return fmt.Errorf("规则 %s 绑定的提供方地址无效: %w", r.Name, err)
				}
			}
		}
	}
	for fid, b := range s.Features {
		if !b.Enabled {
			continue
		}
		p, ok := s.ResolveProvider(b.ProviderID)
		if !ok {
			return fmt.Errorf("功能 %s 已开启，但绑定的模型提供方不存在", fid)
		}
		if _, err := ValidateAIBaseURL(p.BaseURL); err != nil {
			return err
		}
	}
	for _, r := range s.Rules {
		if err := ValidateAIRule(r); err != nil {
			return fmt.Errorf("规则 %s 校验失败: %w", r.Name, err)
		}
	}
	return nil
}
