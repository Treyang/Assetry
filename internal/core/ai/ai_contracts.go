package ai

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	AISettingsVersion = 2

	AIProviderKindOpenAICompat = "openai_compat"

	AIFeatureTitleSummary = "title_summary"
	AIFeatureDistill      = "distill"
	// 018 M4 基础 AI 动作的功能绑定键（总结 / 翻译 / 要点提炼）。
	AIFeatureSummarize = "summarize"
	AIFeatureTranslate = "translate"
	AIFeatureKeyPoints = "key_points"
	// 018 M5 语义嵌入绑定键：未启用时零网络请求，文本嵌入自动回退 Swift 端侧模型。
	AIFeatureEmbedding = "embedding"

	AIRuleKindDistill = "distill"
	AIRuleKindCustom  = "custom"

	AIRuleAreaAll         = "all"
	AIRuleAreaMaterials   = "materials"
	AIRuleAreaCollections = "collections"

	AIRuleOutputTargetMeta       = "meta"
	AIRuleOutputTargetNoteAppend = "note_append"

	AIRuleOutputFormatPlain    = "plain"
	AIRuleOutputFormatBullets  = "bullets"
	AIRuleOutputFormatMarkdown = "markdown"

	AIMaxFetchedModels     = 500
	AIRulePromptMaxRunes   = 4000
	AIRuleOutputMinChars   = 80
	AIRuleOutputMaxChars   = 2000
	AIRuleOutputDefaultMax = 600

	AIModelDefaultContext   = 32000
	AIModelMinContext       = 1024
	AIModelMaxContext       = 2000000
	AIModelDefaultMaxOutput = 1024
	AIModelMinMaxOutput     = 64
	AIModelMaxMaxOutput     = 65536

	AIReasoningDefault = ""
	AIReasoningOff     = "off"
	AIReasoningLow     = "low"
	AIReasoningMedium  = "medium"
	AIReasoningHigh    = "high"
	AIReasoningXHigh   = "xhigh"
)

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
	ProviderID   string
	ProviderName string
	Model        AIEnabledModel
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func NormalizeAIEnabledModel(m AIEnabledModel) AIEnabledModel {
	m.ID = strings.TrimSpace(m.ID)
	m.Alias = strings.TrimSpace(m.Alias)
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
	switch effort := strings.ToLower(strings.TrimSpace(m.ReasoningEffort)); effort {
	case AIReasoningOff, AIReasoningLow, AIReasoningMedium, AIReasoningHigh, AIReasoningXHigh:
		m.ReasoningEffort = effort
	default:
		m.ReasoningEffort = AIReasoningDefault
	}
	if m.Temperature != nil {
		v := max(0.0, min(2.0, *m.Temperature))
		m.Temperature = &v
	}
	return m
}

func (m AIEnabledModel) DisplayName() string {
	if a := strings.TrimSpace(m.Alias); a != "" {
		return a
	}
	return strings.TrimSpace(m.ID)
}

func (p AIProvider) FindEnabledModel(modelID string) (AIEnabledModel, bool) {
	id := strings.TrimSpace(modelID)
	if id == "" {
		return AIEnabledModel{}, false
	}
	for _, m := range p.EnabledModels {
		if strings.TrimSpace(m.ID) == id {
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
	Rule       AIFeatureRule
	ItemID     string
	GroupKey   string
	MemberIDs  []string
	MetaRaw    []string
	ProviderID string
	Model      string
	InScope    bool
	Generation int64
	Input      AISummaryInput
	OCRText    string
	NoteRaw    string
	NoteRaws   []string
}

type AIRuleTrialResult struct {
	RuleID     string
	RuleName   string
	ItemID     string
	GroupKey   string
	Model      string
	Output     string
	Target     string
	Format     string
	InScope    bool
	MemberIDs  []string
	MetaRaw    []string
	Generation int64
	NoteRaw    string
	NoteRaws   []string
}

type AISummaryInput struct {
	Platform     string
	AuthorName   string
	AuthorHandle string
	Text         string
	QuotedAuthor string
	QuotedText   string
	Note         string
	CurrentTitle string
	OCRText      string
	Tags         []string
}

type AIModelLister interface {
	ListModels(ctx context.Context, cfg AIConfig) ([]string, error)
}

func DefaultDistillRule() AIFeatureRule {
	return AIFeatureRule{
		ID:     "r_builtin_distill",
		Name:   "内容蒸馏",
		Kind:   AIRuleKindDistill,
		Scope:  AIRuleScope{Area: AIRuleAreaCollections},
		Prompt: "请提炼这条内容的核心观点、关键事实与可执行启发，避免空泛套话，直接输出精炼要点。",
		Output: AIRuleOutput{Target: AIRuleOutputTargetMeta, Format: AIRuleOutputFormatBullets, MaxChars: AIRuleOutputDefaultMax},
	}
}

func DefaultAISettings() AISettings {
	return AISettings{
		Version:   AISettingsVersion,
		Providers: []AIProvider{},
		Features: map[string]AIFeatureBinding{
			AIFeatureTitleSummary: {},
			AIFeatureDistill:      {},
			AIFeatureSummarize:    {},
			AIFeatureTranslate:    {},
			AIFeatureKeyPoints:    {},
			AIFeatureEmbedding:    {},
		},
		Rules: []AIFeatureRule{DefaultDistillRule()},
	}
}

func NewAIProviderID() string { return newRandomHexID("p_") }
func NewAIRuleID() string     { return newRandomHexID("r_") }

func newRandomHexID(prefix string) string {
	var buf [4]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return prefix + "00000001"
	}
	return prefix + hex.EncodeToString(buf[:])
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

func buildAIConfigFromProvider(provider AIProvider, modelID string, enabled bool) AIConfig {
	cfg := AIConfig{
		Enabled: enabled, BaseURL: provider.BaseURL, Model: modelID,
		APIKey: provider.APIKey, TimeoutSec: provider.TimeoutSec,
	}
	if em, ok := provider.FindEnabledModel(modelID); ok {
		cfg.ContextWindow, cfg.MaxOutputTokens = em.ContextWindow, em.MaxOutputTokens
		cfg.ReasoningEffort, cfg.Temperature = em.ReasoningEffort, em.Temperature
	}
	return NormalizeAIConfig(cfg)
}

func (s AISettings) ResolveFeature(featureID string) (AIConfig, error) {
	binding, ok := s.Features[featureID]
	if !ok {
		return DefaultAIConfig(), fmt.Errorf("未找到 AI 功能绑定：%s", featureID)
	}
	if strings.TrimSpace(binding.ProviderID) == "" {
		return AIConfig{Enabled: binding.Enabled, Model: strings.TrimSpace(binding.Model), TimeoutSec: defaultAITimeoutSec}, nil
	}
	provider, found := s.ResolveProvider(binding.ProviderID)
	if !found {
		return AIConfig{Model: strings.TrimSpace(binding.Model), TimeoutSec: defaultAITimeoutSec}, fmt.Errorf("功能 %s 绑定的模型提供方不存在，请重新选择", featureID)
	}
	return buildAIConfigFromProvider(provider, binding.Model, binding.Enabled), nil
}

func (s AISettings) ResolveRuleConfig(rule AIFeatureRule) (AIConfig, string, error) {
	providerID, modelID := strings.TrimSpace(rule.ProviderID), strings.TrimSpace(rule.Model)
	if providerID == "" {
		if distill, ok := s.Features[AIFeatureDistill]; ok {
			providerID = strings.TrimSpace(distill.ProviderID)
			if modelID == "" {
				modelID = strings.TrimSpace(distill.Model)
			}
		}
	}
	if providerID == "" {
		return DefaultAIConfig(), "", errors.New("请先为该规则或「内容蒸馏」选择一个模型提供方")
	}
	provider, ok := s.ResolveProvider(providerID)
	if !ok {
		return DefaultAIConfig(), "", errors.New("规则绑定的模型提供方不存在，请重新选择")
	}
	if modelID == "" {
		return DefaultAIConfig(), provider.ID, errors.New("请先为该规则选择或填写模型名称")
	}
	return buildAIConfigFromProvider(provider, modelID, true), provider.ID, nil
}

// IsAIActionFeature 判断是否为 018 M4 基础 AI 动作（总结 / 翻译 / 要点）。
func IsAIActionFeature(action string) bool {
	switch strings.TrimSpace(action) {
	case AIFeatureSummarize, AIFeatureTranslate, AIFeatureKeyPoints:
		return true
	default:
		return false
	}
}

// ResolveActionConfig 解析基础 AI 动作应使用的模型配置：
// 优先读该动作自己的功能绑定；未绑定（或绑定残缺）时自动回落到 title_summary 绑定；
// 再不行回落到首个带已启用模型的提供方。动作是用户显式点击的按需请求，故返回配置恒为已启用。
func (s AISettings) ResolveActionConfig(action string) (AIConfig, error) {
	act := strings.TrimSpace(action)
	if !IsAIActionFeature(act) && act != AIFeatureTitleSummary && act != AIFeatureDistill {
		return DefaultAIConfig(), fmt.Errorf("未知的基础 AI 动作：%s（只支持总结、翻译、提炼要点）", act)
	}
	tryBinding := func(featureID string) (AIConfig, bool) {
		binding, ok := s.Features[featureID]
		if !ok || strings.TrimSpace(binding.ProviderID) == "" || strings.TrimSpace(binding.Model) == "" {
			return AIConfig{}, false
		}
		provider, found := s.ResolveProvider(binding.ProviderID)
		if !found {
			return AIConfig{}, false
		}
		cfg := buildAIConfigFromProvider(provider, binding.Model, true)
		if cfg.ContextWindow <= 0 {
			cfg.ContextWindow = AIModelDefaultContext
		}
		if cfg.MaxOutputTokens <= 0 {
			cfg.MaxOutputTokens = AIModelDefaultMaxOutput
		}
		return cfg, true
	}
	for _, fid := range []string{act, AIFeatureTitleSummary, AIFeatureDistill} {
		if cfg, ok := tryBinding(fid); ok {
			return cfg, nil
		}
	}
	for _, p := range s.Providers {
		if len(p.EnabledModels) == 0 {
			continue
		}
		for _, m := range p.EnabledModels {
			if modelID := strings.TrimSpace(m.ID); modelID != "" {
				cfg := buildAIConfigFromProvider(p, modelID, true)
				if cfg.ContextWindow <= 0 {
					cfg.ContextWindow = AIModelDefaultContext
				}
				if cfg.MaxOutputTokens <= 0 {
					cfg.MaxOutputTokens = AIModelDefaultMaxOutput
				}
				return cfg, nil
			}
		}
	}
	return DefaultAIConfig(), errors.New("尚未配置可用的 AI 模型：请先在设置里添加提供方（如 Ollama 或 LM Studio）并选择或填写模型名，基础 AI 动作会自动复用已配置的模型")
}
