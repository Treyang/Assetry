package ai

import (
	"assetry/internal/core/model"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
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
type AIModelLister interface {
	ListModels(ctx context.Context, cfg AIConfig) ([]string, error)
}

func clampInt(v, lo, hi int) int { return min(max(v, lo), hi) }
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
func (m AIEnabledModel) DisplayName() string { return firstNonEmpty(m.Alias, m.ID) }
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
func BuildModelsURL(baseURL string) (string, error) {
	n, err := ValidateAIBaseURL(baseURL)
	if err != nil {
		return "", err
	}
	n = strings.TrimRight(strings.TrimSuffix(n, "/chat/completions"), "/")
	if strings.HasSuffix(n, "/models") {
		return n, nil
	}
	return n + "/models", nil
}
func (c OpenAICompatClient) ListModels(ctx context.Context, cfg AIConfig) ([]string, error) {
	endpoint, err := BuildModelsURL(cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	data, err := c.doGuardedRequest(ctx, cfg, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	var raw struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Models []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("模型列表接口返回的不是合法 JSON：%s", model.TruncateRunes(strings.TrimSpace(RedactAPIKey(string(data), cfg.APIKey)), 160))
	}
	seen, models := make(map[string]bool), make([]string, 0, len(raw.Data)+len(raw.Models))
	add := func(v string) {
		if id := strings.TrimSpace(v); id != "" && len([]rune(id)) <= 200 && !seen[id] {
			seen[id], models = true, append(models, id)
		}
	}
	for _, m := range raw.Data {
		add(m.ID)
	}
	for _, m := range raw.Models {
		add(firstNonEmpty(m.ID, m.Name))
	}
	sort.Strings(models)
	if len(models) > AIMaxFetchedModels {
		models = models[:AIMaxFetchedModels]
	}
	if len(models) == 0 {
		return nil, fmt.Errorf("接口未返回可用模型列表，可手动输入模型名称")
	}
	return models, nil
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

type EmbeddingClient interface {
	CreateEmbedding(ctx context.Context, cfg AIConfig, input string) ([]float32, error)
}

const aiMaxEmbeddingResponseBytes = 4 << 20

type aiEmbeddingRequest struct {
	Model string `json:"model"`
	Input string `json:"input"`
}
type aiEmbeddingResponse struct {
	Data []struct {
		Embedding []float32 `json:"embedding"`
		Index     int       `json:"index"`
	} `json:"data"`
	Model string `json:"model"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error"`
}

func BuildEmbeddingsURL(baseURL string) (string, error) {
	n, err := ValidateAIBaseURL(baseURL)
	if err != nil {
		return "", err
	}
	n = strings.TrimRight(strings.TrimSuffix(n, "/chat/completions"), "/")
	if strings.HasSuffix(n, "/embeddings") {
		return n, nil
	}
	return n + "/embeddings", nil
}
func (c OpenAICompatClient) CreateEmbedding(ctx context.Context, cfg AIConfig, input string) ([]float32, error) {
	cfg = NormalizeAIConfig(cfg)
	if cfg.Model == "" {
		return nil, fmt.Errorf("嵌入模型名称为空：请先在设置里为「语义嵌入」选择或填写模型名（如 bge-m3 或 qwen3-embedding）")
	}
	text := strings.TrimSpace(input)
	if text == "" {
		return nil, fmt.Errorf("没有可嵌入的文本：内容为空，已跳过本次嵌入")
	}
	endpoint, err := BuildEmbeddingsURL(cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(aiEmbeddingRequest{Model: cfg.Model, Input: text})
	if err != nil {
		return nil, fmt.Errorf("生成嵌入请求体失败: %w", err)
	}
	data, err := c.doGuardedRequestWithLimit(ctx, cfg, http.MethodPost, endpoint, body, aiMaxEmbeddingResponseBytes)
	if err != nil {
		return nil, err
	}
	var parsed aiEmbeddingResponse
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, fmt.Errorf("嵌入接口返回的不是合法 JSON：%s", model.TruncateRunes(strings.TrimSpace(RedactAPIKey(string(data), cfg.APIKey)), 160))
	}
	if parsed.Error != nil && strings.TrimSpace(parsed.Error.Message) != "" {
		return nil, fmt.Errorf("嵌入接口返回错误：%s", RedactAPIKey(strings.TrimSpace(parsed.Error.Message), cfg.APIKey))
	}
	if len(parsed.Data) == 0 {
		return nil, fmt.Errorf("嵌入接口未返回任何向量：请确认 BaseURL 是 OpenAI 兼容接口（需支持 /v1/embeddings）且模型是嵌入模型")
	}
	sort.SliceStable(parsed.Data, func(i, j int) bool { return parsed.Data[i].Index < parsed.Data[j].Index })
	if len(parsed.Data[0].Embedding) == 0 {
		return nil, fmt.Errorf("嵌入接口返回了空向量，已放弃本次结果")
	}
	if normalized, ok := normalizeEmbeddingVector(parsed.Data[0].Embedding); ok {
		return normalized, nil
	}
	return nil, fmt.Errorf("嵌入接口返回了零向量或非有限数值，已放弃本次结果")
}
func normalizeEmbeddingVector(vec []float32) ([]float32, bool) {
	var sumSq float64
	for _, v := range vec {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return nil, false
		}
		sumSq += float64(v) * float64(v)
	}
	if sumSq <= 0 {
		return nil, false
	}
	scale, out := float32(1.0/math.Sqrt(sumSq)), make([]float32, len(vec))
	for i, v := range vec {
		out[i] = v * scale
	}
	return out, true
}
