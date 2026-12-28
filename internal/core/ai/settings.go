package ai

import (
	"assetry/internal/core/appconfig"
	"assetry/internal/core/model"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	AISettingsVersion            = 2
	AIProviderKindOpenAICompat   = "openai_compat"
	AIFeatureTitleSummary        = "title_summary"
	AIFeatureDistill             = "distill"
	AIFeatureSummarize           = "summarize"
	AIFeatureTranslate           = "translate"
	AIFeatureKeyPoints           = "key_points"
	AIFeatureEmbedding           = "embedding"
	AIRuleKindDistill            = "distill"
	AIRuleKindCustom             = "custom"
	AIRuleAreaAll                = "all"
	AIRuleAreaMaterials          = "materials"
	AIRuleAreaCollections        = "collections"
	AIRuleOutputTargetMeta       = "meta"
	AIRuleOutputTargetNoteAppend = "note_append"
	AIRuleOutputFormatPlain      = "plain"
	AIRuleOutputFormatBullets    = "bullets"
	AIRuleOutputFormatMarkdown   = "markdown"
	AIMaxFetchedModels           = 500
	AIRulePromptMaxRunes         = 4000
	AIRuleOutputMinChars         = 80
	AIRuleOutputMaxChars         = 2000
	AIRuleOutputDefaultMax       = 600
	AIModelDefaultContext        = 32000
	AIModelMinContext            = 1024
	AIModelMaxContext            = 2000000
	AIModelDefaultMaxOutput      = 1024
	AIModelMinMaxOutput          = 64
	AIModelMaxMaxOutput          = 65536
	AIReasoningDefault           = ""
	AIReasoningOff               = "off"
	AIReasoningLow               = "low"
	AIReasoningMedium            = "medium"
	AIReasoningHigh              = "high"
	AIReasoningXHigh             = "xhigh"
	defaultAITimeoutSec          = 20
	maxAITimeoutSec              = 120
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
type AIConfig struct {
	Enabled         bool     `json:"enabled"`
	BaseURL         string   `json:"base_url"`
	Model           string   `json:"model"`
	APIKey          string   `json:"api_key"`
	TimeoutSec      int      `json:"timeout_sec"`
	ContextWindow   int      `json:"context_window,omitempty"`
	MaxOutputTokens int      `json:"max_output_tokens,omitempty"`
	ReasoningEffort string   `json:"reasoning_effort,omitempty"`
	Temperature     *float64 `json:"temperature,omitempty"`
}
type AISettings struct {
	Version   int                         `json:"version"`
	Providers []AIProvider                `json:"providers"`
	Features  map[string]AIFeatureBinding `json:"features"`
	Rules     []AIFeatureRule             `json:"rules"`
}
type AIProvider struct {
	ID            string           `json:"id"`
	Name          string           `json:"name"`
	Kind          string           `json:"kind"`
	BaseURL       string           `json:"base_url"`
	APIKey        string           `json:"api_key"`
	TimeoutSec    int              `json:"timeout_sec"`
	Models        AIModelCache     `json:"models"`
	EnabledModels []AIEnabledModel `json:"enabled_models,omitempty"`
}
type AIEnabledModel struct {
	ID              string   `json:"id"`
	Alias           string   `json:"alias,omitempty"`
	ContextWindow   int      `json:"context_window,omitempty"`
	MaxOutputTokens int      `json:"max_output_tokens,omitempty"`
	ReasoningEffort string   `json:"reasoning_effort,omitempty"`
	Temperature     *float64 `json:"temperature,omitempty"`
	SupportsVision  bool     `json:"supports_vision,omitempty"`
}
type AIModelPoolOption struct {
	ProviderID, ProviderName string
	Model                    AIEnabledModel
}
type AIModelCache struct {
	FetchedAt int64    `json:"fetched_at"`
	IDs       []string `json:"ids"`
	BaseURL   string   `json:"base_url"`
}
type AIFeatureBinding struct {
	Enabled    bool   `json:"enabled"`
	ProviderID string `json:"provider_id"`
	Model      string `json:"model"`
}
type AIFeatureRule struct {
	ID         string       `json:"id"`
	Name       string       `json:"name"`
	Kind       string       `json:"kind"`
	Enabled    bool         `json:"enabled"`
	ProviderID string       `json:"provider_id"`
	Model      string       `json:"model"`
	Scope      AIRuleScope  `json:"scope"`
	Prompt     string       `json:"prompt"`
	Output     AIRuleOutput `json:"output"`
	UpdatedAt  int64        `json:"updated_at"`
}
type AIRuleScope struct {
	LibraryRoot string   `json:"library_root"`
	Area        string   `json:"area"`
	Platforms   []string `json:"platforms"`
	Kinds       []string `json:"kinds"`
	Tags        []string `json:"tags"`
}
type AIRuleOutput struct {
	Target   string `json:"target"`
	Format   string `json:"format"`
	MaxChars int    `json:"max_chars"`
}
type AIRuleTrialInput struct {
	Rule   AIFeatureRule
	ItemID string
}
type AIRuleTrialJob struct {
	Rule                                                  AIFeatureRule
	ItemID, GroupKey, ProviderID, Model, OCRText, NoteRaw string
	MemberIDs, MetaRaw, NoteRaws                          []string
	InScope                                               bool
	Generation                                            int64
	Input                                                 AISummaryInput
}
type AIRuleTrialResult struct {
	RuleID, RuleName, ItemID, GroupKey, Model, Output, Target, Format, NoteRaw string
	InScope                                                                    bool
	MemberIDs, MetaRaw, NoteRaws                                               []string
	Generation                                                                 int64
}
type AISummaryInput struct {
	Platform, AuthorName, AuthorHandle, Text, QuotedAuthor, QuotedText, Note, CurrentTitle, OCRText string
	Tags                                                                                            []string
}
type AIProviderPreset struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Kind           string `json:"kind"`
	BaseURL        string `json:"base_url"`
	Description    string `json:"description"`
	RequiresAPIKey bool   `json:"requires_api_key"`
}
type AIModelLister interface {
	ListModels(ctx context.Context, cfg AIConfig) ([]string, error)
}
type EmbeddingClient interface {
	CreateEmbedding(ctx context.Context, cfg AIConfig, input string) ([]float32, error)
}

var (
	ErrAIRuleOutputTooLarge       = errors.New("AI 产出写入后会超过 16KB 元信息上限，请调小字数上限")
	aiDeniedNetworkV4             = parseAIDeniedCIDRs("0.0.0.0/8", "127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16", "100.64.0.0/10", "255.255.255.255/32")
	aiDeniedNetworkV6             = parseAIDeniedCIDRs("::/128", "::1/128", "fc00::/7", "fe80::/10")
	deterministicForbiddenFields  = []string{"ai_summary", "ai_summary_status", "ai_title_status", "ai_title", "ai_status", "ai_output", "ai_outputs", "ocr_status", "ocr_text", "blurhash", "dominant_colors", "dominant_color", "color_buckets", "embedding", "embeddings", "embedding_status", "caption", "transcript", "thumb_status", "summary_status"}
	deterministicForbiddenAliases = []string{"AI摘要状态", "AI摘要", "AI标题状态", "OCR状态", "主色板", "主色", "向量嵌入", "文本转写", "字幕转写", "模糊哈希"}
	deterministicForbiddenCompact = func() map[string]bool {
		m := make(map[string]bool, len(deterministicForbiddenFields))
		for _, f := range deterministicForbiddenFields {
			m[compactDeterministicField(f)] = true
		}
		return m
	}()
)

func clampInt(v, lo, hi int) int             { return min(max(v, lo), hi) }
func DefaultAIConfig() AIConfig              { return AIConfig{TimeoutSec: defaultAITimeoutSec} }
func NewAIProviderID() string                { return newRandomHexID("p_") }
func NewAIRuleID() string                    { return newRandomHexID("r_") }
func (m AIEnabledModel) DisplayName() string { return firstNonEmpty(m.Alias, m.ID) }
func DeterministicForbiddenFields() []string { return slices.Clone(deterministicForbiddenFields) }
func AIProviderPresets() []AIProviderPreset {
	return []AIProviderPreset{{ID: "openai_compat", Name: "OpenAI 兼容（自定义）", Kind: AIProviderKindOpenAICompat, BaseURL: "https://api.openai.com/v1", Description: "填写任意 OpenAI 兼容接口地址（公网须为 https，本机环回可用 http），并填入 API Key", RequiresAPIKey: true}, {ID: "ollama", Name: "Ollama（本机）", Kind: AIProviderKindOpenAICompat, BaseURL: "http://127.0.0.1:11434/v1", Description: "本机 Ollama 服务，默认端口 11434，无需 API Key"}, {ID: "lm_studio", Name: "LM Studio（本机）", Kind: AIProviderKindOpenAICompat, BaseURL: "http://127.0.0.1:1234/v1", Description: "本机 LM Studio 服务，默认端口 1234，无需 API Key"}}
}
func newRandomHexID(prefix string) string {
	var buf [4]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return prefix + "00000001"
	}
	return prefix + hex.EncodeToString(buf[:])
}
func NormalizeAIConfig(cfg AIConfig) AIConfig {
	cfg.BaseURL, cfg.Model, cfg.APIKey = strings.TrimSpace(cfg.BaseURL), strings.TrimSpace(cfg.Model), strings.TrimSpace(cfg.APIKey)
	if cfg.TimeoutSec <= 0 {
		cfg.TimeoutSec = defaultAITimeoutSec
	} else if cfg.TimeoutSec > maxAITimeoutSec {
		cfg.TimeoutSec = maxAITimeoutSec
	}
	return cfg
}
func DefaultAIConfigPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("读取用户配置目录失败: %w", err)
	}
	return filepath.Join(dir, "assetry", "ai-config.json"), nil
}
func NormalizeAIEnabledModel(m AIEnabledModel) AIEnabledModel {
	m.ID, m.Alias = strings.TrimSpace(m.ID), strings.TrimSpace(m.Alias)
	if m.ContextWindow <= 0 {
		m.ContextWindow = AIModelDefaultContext
	} else {
		m.ContextWindow = clampInt(m.ContextWindow, AIModelMinContext, AIModelMaxContext)
	}
	if m.MaxOutputTokens <= 0 {
		m.MaxOutputTokens = AIModelDefaultMaxOutput
	} else {
		m.MaxOutputTokens = clampInt(m.MaxOutputTokens, AIModelMinMaxOutput, AIModelMaxMaxOutput)
	}
	switch e := strings.ToLower(strings.TrimSpace(m.ReasoningEffort)); e {
	case AIReasoningOff, AIReasoningLow, AIReasoningMedium, AIReasoningHigh, AIReasoningXHigh:
		m.ReasoningEffort = e
	default:
		m.ReasoningEffort = AIReasoningDefault
	}
	if m.Temperature != nil {
		v := max(0.0, min(2.0, *m.Temperature))
		m.Temperature = &v
	}
	return m
}
func (p AIProvider) FindEnabledModel(modelID string) (AIEnabledModel, bool) {
	id := strings.TrimSpace(modelID)
	for _, m := range p.EnabledModels {
		if id != "" && strings.TrimSpace(m.ID) == id {
			return NormalizeAIEnabledModel(m), true
		}
	}
	return AIEnabledModel{}, false
}
func (s AISettings) AllEnabledModels() []AIModelPoolOption {
	out := make([]AIModelPoolOption, 0)
	for _, p := range s.Providers {
		pName := firstNonEmpty(p.Name, p.ID)
		for _, m := range p.EnabledModels {
			if nm := NormalizeAIEnabledModel(m); nm.ID != "" {
				out = append(out, AIModelPoolOption{ProviderID: p.ID, ProviderName: pName, Model: nm})
			}
		}
	}
	return out
}
func DefaultDistillRule() AIFeatureRule {
	return AIFeatureRule{ID: "r_builtin_distill", Name: "内容蒸馏", Kind: AIRuleKindDistill, Scope: AIRuleScope{Area: AIRuleAreaCollections}, Prompt: "请提炼这条内容的核心观点、关键事实与可执行启发，避免空泛套话，直接输出精炼要点。", Output: AIRuleOutput{Target: AIRuleOutputTargetMeta, Format: AIRuleOutputFormatBullets, MaxChars: AIRuleOutputDefaultMax}}
}
func DefaultAISettings() AISettings {
	return AISettings{Version: AISettingsVersion, Providers: []AIProvider{}, Features: map[string]AIFeatureBinding{AIFeatureTitleSummary: {}, AIFeatureDistill: {}, AIFeatureSummarize: {}, AIFeatureTranslate: {}, AIFeatureKeyPoints: {}, AIFeatureEmbedding: {}}, Rules: []AIFeatureRule{DefaultDistillRule()}}
}
func AISettingsRevision(s AISettings) string {
	data, err := json.Marshal(s)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}
func (s AISettings) ResolveProvider(providerID string) (AIProvider, bool) {
	id := strings.TrimSpace(providerID)
	for _, p := range s.Providers {
		if id != "" && p.ID == id {
			return p, true
		}
	}
	return AIProvider{}, false
}
func buildAIConfigFromProvider(p AIProvider, modelID string, enabled bool) AIConfig {
	cfg := AIConfig{Enabled: enabled, BaseURL: p.BaseURL, Model: modelID, APIKey: p.APIKey, TimeoutSec: p.TimeoutSec}
	if em, ok := p.FindEnabledModel(modelID); ok {
		cfg.ContextWindow, cfg.MaxOutputTokens, cfg.ReasoningEffort, cfg.Temperature = em.ContextWindow, em.MaxOutputTokens, em.ReasoningEffort, em.Temperature
	}
	return NormalizeAIConfig(cfg)
}
func (s AISettings) ResolveFeature(featureID string) (AIConfig, error) {
	b, ok := s.Features[featureID]
	if !ok {
		return DefaultAIConfig(), fmt.Errorf("未找到 AI 功能绑定：%s", featureID)
	}
	if strings.TrimSpace(b.ProviderID) == "" {
		return AIConfig{Enabled: b.Enabled, Model: strings.TrimSpace(b.Model), TimeoutSec: defaultAITimeoutSec}, nil
	}
	p, found := s.ResolveProvider(b.ProviderID)
	if !found {
		return AIConfig{Model: strings.TrimSpace(b.Model), TimeoutSec: defaultAITimeoutSec}, fmt.Errorf("功能 %s 绑定的模型提供方不存在，请重新选择", featureID)
	}
	return buildAIConfigFromProvider(p, b.Model, b.Enabled), nil
}
func (s AISettings) ResolveRuleConfig(rule AIFeatureRule) (AIConfig, string, error) {
	pid, mid := strings.TrimSpace(rule.ProviderID), strings.TrimSpace(rule.Model)
	if pid == "" {
		if d, ok := s.Features[AIFeatureDistill]; ok {
			pid, mid = strings.TrimSpace(d.ProviderID), firstNonEmpty(mid, d.Model)
		}
	}
	if pid == "" {
		return DefaultAIConfig(), "", errors.New("请先为该规则或「内容蒸馏」选择一个模型提供方")
	}
	p, ok := s.ResolveProvider(pid)
	if !ok {
		return DefaultAIConfig(), "", errors.New("规则绑定的模型提供方不存在，请重新选择")
	}
	if mid == "" {
		return DefaultAIConfig(), p.ID, errors.New("请先为该规则选择或填写模型名称")
	}
	return buildAIConfigFromProvider(p, mid, true), p.ID, nil
}
func IsAIActionFeature(action string) bool {
	a := strings.TrimSpace(action)
	return a == AIFeatureSummarize || a == AIFeatureTranslate || a == AIFeatureKeyPoints
}
func (s AISettings) ResolveActionConfig(action string) (AIConfig, error) {
	act := strings.TrimSpace(action)
	if !IsAIActionFeature(act) && act != AIFeatureTitleSummary && act != AIFeatureDistill {
		return DefaultAIConfig(), fmt.Errorf("未知的基础 AI 动作：%s（只支持总结、翻译、提炼要点）", act)
	}
	finish := func(p AIProvider, modelID string) AIConfig {
		cfg := buildAIConfigFromProvider(p, modelID, true)
		if cfg.ContextWindow <= 0 {
			cfg.ContextWindow = AIModelDefaultContext
		}
		if cfg.MaxOutputTokens <= 0 {
			cfg.MaxOutputTokens = AIModelDefaultMaxOutput
		}
		return cfg
	}
	for _, fid := range []string{act, AIFeatureTitleSummary, AIFeatureDistill} {
		if b, ok := s.Features[fid]; ok && strings.TrimSpace(b.ProviderID) != "" && strings.TrimSpace(b.Model) != "" {
			if p, found := s.ResolveProvider(b.ProviderID); found {
				return finish(p, b.Model), nil
			}
		}
	}
	for _, p := range s.Providers {
		for _, m := range p.EnabledModels {
			if id := strings.TrimSpace(m.ID); id != "" {
				return finish(p, id), nil
			}
		}
	}
	return DefaultAIConfig(), errors.New("尚未配置可用的 AI 模型：请先在设置里添加提供方（如 Ollama 或 LM Studio）并选择或填写模型名，基础 AI 动作会自动复用已配置的模型")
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
func LoadAIConfig(path string) (AIConfig, error) {
	state, err := inspectAIConfigFile(path)
	if err != nil || !state.exists || strings.TrimSpace(string(state.data)) == "" {
		return DefaultAIConfig(), err
	}
	switch state.kind {
	case aiConfigFileV1:
		var cfg AIConfig
		if err := json.Unmarshal(state.data, &cfg); err != nil {
			return DefaultAIConfig(), fmt.Errorf("AI 配置文件内容损坏（已保留原文件，未做任何改写）: %w", err)
		}
		return NormalizeAIConfig(cfg), nil
	case aiConfigFileV2:
		settings, err := decodeAISettings(state.data)
		if err != nil {
			return DefaultAIConfig(), err
		}
		return settings.ResolveFeature(AIFeatureTitleSummary)
	case aiConfigFileFuture:
		return DefaultAIConfig(), fmt.Errorf("AI 配置来自更新版本的 assetry（version=%d），当前版本只支持到 %d；为避免丢失配置，已拒绝读取", state.version, AISettingsVersion)
	default:
		return DefaultAIConfig(), fmt.Errorf("AI 配置文件内容损坏（已保留原文件，未做任何改写）：%s", state.detail)
	}
}
func SaveAIConfig(path string, cfg AIConfig) error {
	state, err := inspectAIConfigFile(path)
	if err != nil {
		return err
	}
	cfg = NormalizeAIConfig(cfg)
	if state.exists && state.kind == aiConfigFileV2 {
		settings, err := decodeAISettings(state.data)
		if err != nil {
			return err
		}
		b := settings.Features[AIFeatureTitleSummary]
		b.Enabled, b.Model = cfg.Enabled, cfg.Model
		pid := strings.TrimSpace(b.ProviderID)
		if pid == "" {
			pid = "p_default_v1"
			for _, ok := settings.ResolveProvider(pid); ok; _, ok = settings.ResolveProvider(pid) {
				pid = NewAIProviderID()
			}
			b.ProviderID = pid
			settings.Providers = append(settings.Providers, AIProvider{ID: pid, Name: "默认接口", Kind: AIProviderKindOpenAICompat})
		}
		for i := range settings.Providers {
			if settings.Providers[i].ID == pid {
				p := &settings.Providers[i]
				p.BaseURL, p.APIKey, p.TimeoutSec = cfg.BaseURL, cfg.APIKey, cfg.TimeoutSec
				if !strings.EqualFold(strings.TrimSpace(p.Models.BaseURL), cfg.BaseURL) {
					p.Models = AIModelCache{}
				}
				break
			}
		}
		settings.Features[AIFeatureTitleSummary] = b
		return SaveAISettings(path, settings)
	}
	settings := DefaultAISettings()
	if cfg.BaseURL != "" || cfg.Model != "" || cfg.APIKey != "" || cfg.Enabled {
		p := AIProvider{ID: "p_default_v1", Name: "默认接口", Kind: AIProviderKindOpenAICompat, BaseURL: cfg.BaseURL, APIKey: cfg.APIKey, TimeoutSec: cfg.TimeoutSec}
		settings.Providers, settings.Features[AIFeatureTitleSummary] = []AIProvider{p}, AIFeatureBinding{Enabled: cfg.Enabled, ProviderID: p.ID, Model: cfg.Model}
	}
	return SaveAISettings(path, settings)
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
	if dir := filepath.Dir(path); state.exists && (state.kind == aiConfigFileV1 || state.kind == aiConfigFileCorrupt) {
		name, label := "ai-config.v1.bak.json", "旧版"
		if state.kind == aiConfigFileCorrupt {
			name, label = fmt.Sprintf("ai-config.corrupt-%s.json", time.Now().Format("20060102-150405.000000000")), "损坏的"
		}
		if err := appconfig.BackupConfigFile(path, filepath.Join(dir, name), false); err != nil {
			return fmt.Errorf("备份%s AI 配置失败，已中止保存: %w", label, err)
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
func UpdateProviderModelCache(configPath, providerID, baseURL string, models []string, fetchedAt int64) error {
	if strings.TrimSpace(configPath) == "" || strings.TrimSpace(providerID) == "" {
		return nil
	}
	state, err := inspectAIConfigFile(configPath)
	if err != nil {
		return err
	}
	if state.exists && state.kind == aiConfigFileFuture {
		return fmt.Errorf("配置来自更新版本的 assetry，模型缓存未写回")
	}
	if !state.exists || state.kind != aiConfigFileV2 {
		return nil
	}
	settings, err := LoadAISettings(configPath)
	if err != nil {
		return err
	}
	for i := range settings.Providers {
		if settings.Providers[i].ID == providerID {
			settings.Providers[i].Models = AIModelCache{FetchedAt: fetchedAt, IDs: append([]string(nil), models...), BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/")}
			if err := SaveAISettings(configPath, settings); err != nil {
				return fmt.Errorf("模型列表已拉取，但缓存保存失败: %w", err)
			}
			break
		}
	}
	return nil
}
func ValidateAIBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("接口地址为空：本机模型填 http://127.0.0.1:11434，云端填 https://api.deepseek.com/v1")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return "", fmt.Errorf("接口地址不合法：请填写完整网址，例如 https://api.deepseek.com/v1 或 http://127.0.0.1:1234/v1")
	}
	scheme := strings.ToLower(parsed.Scheme)
	switch {
	case scheme != "http" && scheme != "https":
		return "", fmt.Errorf("接口地址必须以 http:// 或 https:// 开头（AI 标题摘要只支持 OpenAI 兼容接口）")
	case parsed.User != nil:
		return "", fmt.Errorf("接口地址不允许带账号密码：密钥请填在「API Key」里")
	case parsed.RawQuery != "" || parsed.Fragment != "":
		return "", fmt.Errorf("接口地址不要带 ? 查询参数或 # 片段：只填到 /v1 这一级即可")
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if host == "" {
		return "", fmt.Errorf("接口地址缺少主机名：请填写完整网址")
	}
	if strings.Contains(host, "%") {
		return "", fmt.Errorf("接口地址带 IPv6 区域标识，只有本机或局域网地址才会这样写：%s", host)
	}
	ip := net.ParseIP(host)
	loopback := (ip != nil && ip.IsLoopback()) || (ip == nil && host == "localhost")
	if scheme == "http" && !loopback {
		return "", fmt.Errorf("只有本机地址可以用 http://（例如 http://127.0.0.1:11434）：公网接口请改用 https://")
	}
	if !loopback {
		if ip != nil && isDeniedAIIP(ip) {
			return "", fmt.Errorf("接口地址指向内网保留网段：%s（公网接口请填真实域名）", host)
		}
		if ip == nil && looksLikeNonStandardAIIP(host) {
			return "", fmt.Errorf("接口地址使用了非标准 IP 写法：%s（请填正常域名或标准 IP）", host)
		}
		if ip == nil && (host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local")) {
			return "", fmt.Errorf("接口地址指向本机或局域网域名：%s（本机模型请用 http://127.0.0.1:端口）", host)
		}
	}
	return strings.TrimRight(trimmed, "/"), nil
}
func buildEndpointURL(baseURL, suffix string, stripChat bool) (string, error) {
	n, err := ValidateAIBaseURL(baseURL)
	if err != nil {
		return "", err
	}
	if stripChat {
		n = strings.TrimRight(strings.TrimSuffix(n, "/chat/completions"), "/")
	}
	if strings.HasSuffix(n, suffix) {
		return n, nil
	}
	return n + suffix, nil
}
func BuildChatCompletionsURL(baseURL string) (string, error) {
	return buildEndpointURL(baseURL, "/chat/completions", false)
}
func BuildModelsURL(baseURL string) (string, error) {
	return buildEndpointURL(baseURL, "/models", true)
}
func BuildEmbeddingsURL(baseURL string) (string, error) {
	return buildEndpointURL(baseURL, "/embeddings", true)
}
func MaskAPIKey(key string) string {
	t := strings.TrimSpace(key)
	if t == "" {
		return ""
	}
	if r := []rune(t); len(r) > 4 {
		return string(r[:4]) + "***"
	}
	return "***"
}
func RedactAPIKey(text, apiKey string) string {
	if k := strings.TrimSpace(apiKey); k != "" {
		return strings.ReplaceAll(text, k, MaskAPIKey(k))
	}
	return text
}
func parseAIDeniedCIDRs(raw ...string) []*net.IPNet {
	out := make([]*net.IPNet, 0, len(raw))
	for _, s := range raw {
		_, n, err := net.ParseCIDR(s)
		if err != nil {
			panic("core: 非法的 AI 接口拒绝网段 " + s)
		}
		out = append(out, n)
	}
	return out
}
func isDeniedAIIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	nets, check := aiDeniedNetworkV6, ip
	if v4 := ip.To4(); v4 != nil {
		nets, check = aiDeniedNetworkV4, v4
	}
	for _, n := range nets {
		if n.Contains(check) {
			return true
		}
	}
	return ip.IsMulticast()
}
func looksLikeNonStandardAIIP(host string) bool {
	if host == "" {
		return false
	}
	for _, p := range strings.Split(host, ".") {
		if p == "" {
			return true
		}
		if rest, ok := strings.CutPrefix(strings.ToLower(p), "0x"); ok {
			if rest == "" || strings.Trim(rest, "0123456789abcdef") != "" {
				return false
			}
		} else if strings.Trim(p, "0123456789") != "" {
			return false
		}
	}
	return true
}
func ValidateAIRule(rule AIFeatureRule) error {
	prompt := strings.TrimSpace(rule.Prompt)
	switch {
	case strings.TrimSpace(rule.Name) == "":
		return fmt.Errorf("规则名称不能为空")
	case rule.Kind != AIRuleKindDistill && rule.Kind != AIRuleKindCustom:
		return fmt.Errorf("规则类型必须是 distill 或 custom")
	case prompt == "":
		return fmt.Errorf("作用规则提示词不能为空")
	case utf8.RuneCountInString(prompt) > AIRulePromptMaxRunes:
		return fmt.Errorf("作用规则提示词不能超过 %d 字", AIRulePromptMaxRunes)
	case rule.Scope.Area != "" && rule.Scope.Area != AIRuleAreaAll && rule.Scope.Area != AIRuleAreaMaterials && rule.Scope.Area != AIRuleAreaCollections:
		return fmt.Errorf("规则作用分区不合法：%s", rule.Scope.Area)
	case rule.Output.Target != AIRuleOutputTargetMeta && rule.Output.Target != AIRuleOutputTargetNoteAppend:
		return fmt.Errorf("产出位置只支持附加元信息或追加备注，不能写标题")
	case rule.Output.Format != AIRuleOutputFormatPlain && rule.Output.Format != AIRuleOutputFormatBullets && rule.Output.Format != AIRuleOutputFormatMarkdown:
		return fmt.Errorf("产出样式必须是 plain、bullets 或 markdown")
	case rule.Output.MaxChars < AIRuleOutputMinChars || rule.Output.MaxChars > AIRuleOutputMaxChars:
		return fmt.Errorf("产出字数上限必须在 %d 到 %d 之间", AIRuleOutputMinChars, AIRuleOutputMaxChars)
	}
	return ValidateDeterministicFields(append(append(append([]string{}, rule.Scope.Kinds...), rule.Scope.Tags...), rule.Scope.Platforms...))
}
func NormalizeAIRule(rule *AIFeatureRule) {
	rule.Name, rule.ProviderID, rule.Model = strings.TrimSpace(rule.Name), strings.TrimSpace(rule.ProviderID), strings.TrimSpace(rule.Model)
	if rule.Scope.Area == "" {
		rule.Scope.Area = AIRuleAreaAll
	}
	if rule.Output.MaxChars == 0 {
		rule.Output.MaxChars = AIRuleOutputDefaultMax
	}
}
func MatchAIRule(rule AIFeatureRule, group model.ItemGroup, libraryRoot string) bool {
	if root := strings.TrimSpace(rule.Scope.LibraryRoot); root != "" && (strings.TrimSpace(libraryRoot) == "" || filepath.Clean(root) != filepath.Clean(strings.TrimSpace(libraryRoot))) {
		return false
	}
	isCol := model.IsCollectionGroup(group)
	if (rule.Scope.Area == AIRuleAreaMaterials && isCol) || (rule.Scope.Area == AIRuleAreaCollections && !isCol) {
		return false
	}
	if isCol && !matchAnyString(rule.Scope.Platforms, []string{model.PlatformForGroup(group)}, true) {
		return false
	}
	var kinds, tags []string
	for _, m := range group.Members {
		kinds, tags = append(kinds, string(m.Kind)), append(tags, m.Tags...)
	}
	return matchAnyString(rule.Scope.Kinds, kinds, false) && matchAnyString(rule.Scope.Tags, tags, true)
}
func matchAnyString(filters, values []string, foldCase bool) bool {
	if len(filters) == 0 {
		return true
	}
	for _, f := range filters {
		if f = strings.TrimSpace(f); f == "" {
			continue
		}
		for _, v := range values {
			if v = strings.TrimSpace(v); v == f || (foldCase && strings.EqualFold(v, f)) {
				return true
			}
		}
	}
	return false
}
func compactDeterministicField(s string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			return r
		}
		return -1
	}, strings.ToLower(strings.TrimSpace(s)))
}
func IsDeterministicFieldForbidden(field string) bool {
	t := strings.TrimSpace(field)
	if t == "" {
		return false
	}
	if idx := strings.LastIndex(t, "."); idx >= 0 {
		t = t[idx+1:]
	}
	return deterministicForbiddenCompact[compactDeterministicField(t)] || slices.Contains(deterministicForbiddenAliases, t)
}
func deterministicErr(name string) error {
	return fmt.Errorf("过滤条件不能引用异步衍生字段「%s」：AI 摘要、OCR 状态、主色、向量等字段由后台异步生成，确定性规则与智能视图禁止依赖它们，请改用标题、标签、类型、平台或创建时间等确定性字段", name)
}
func ValidateDeterministicFields(fields []string) error {
	for _, f := range fields {
		if IsDeterministicFieldForbidden(f) {
			return deterministicErr(strings.TrimSpace(f))
		}
	}
	return nil
}
func ValidateDeterministicFilter(expr string) error {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		return nil
	}
	lower := strings.ToLower(trimmed)
	isWord := func(b byte) bool { return b == '_' || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') }
	for _, f := range deterministicForbiddenFields {
		for idx := 0; ; {
			pos := strings.Index(lower[idx:], f)
			if pos < 0 {
				break
			}
			pos += idx
			end := pos + len(f)
			if (pos == 0 || !isWord(lower[pos-1])) && (end >= len(lower) || !isWord(lower[end])) {
				return deterministicErr(f)
			}
			idx = end
		}
	}
	for _, alias := range deterministicForbiddenAliases {
		if strings.Contains(trimmed, alias) {
			return deterministicErr(alias)
		}
	}
	return nil
}
