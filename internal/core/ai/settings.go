package ai

import (
	"assetry/internal/core/appconfig"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	AISettingsVersion          = 2
	AIProviderKindOpenAICompat = "openai_compat"
	AIFeatureTitleSummary      = "title_summary"
	AIFeatureEmbedding         = "embedding"
	AIMaxFetchedModels         = 500
	AIModelDefaultContext      = 32000
	AIModelMinContext          = 1024
	AIModelMaxContext          = 2000000
	AIModelDefaultMaxOutput    = 1024
	AIModelMinMaxOutput        = 64
	AIModelMaxMaxOutput        = 65536
	AIReasoningDefault         = ""
	AIReasoningOff             = "off"
	AIReasoningLow             = "low"
	AIReasoningMedium          = "medium"
	AIReasoningHigh            = "high"
	AIReasoningXHigh           = "xhigh"
	defaultAITimeoutSec        = 20
	maxAITimeoutSec            = 120
)

type aiConfigFileKind int

const (
	aiConfigFileCorrupt aiConfigFileKind = iota
	aiConfigFileV1
	aiConfigFileV2
	aiConfigFileFuture
)

type (
	tryErr    struct{ err error }
	checkRule struct {
		bad bool
		msg string
	}
	aiConfigFileState struct {
		data    []byte
		exists  bool
		kind    aiConfigFileKind
		version int
		detail  string
	}
	AIConfig struct {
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
	AISettings struct {
		Version   int                         `json:"version"`
		Providers []AIProvider                `json:"providers"`
		Features  map[string]AIFeatureBinding `json:"features"`
	}
	AIProvider struct {
		ID            string           `json:"id"`
		Name          string           `json:"name"`
		Kind          string           `json:"kind"`
		BaseURL       string           `json:"base_url"`
		APIKey        string           `json:"api_key"`
		TimeoutSec    int              `json:"timeout_sec"`
		DefaultModel  string           `json:"default_model,omitempty"`
		Models        AIModelCache     `json:"models"`
		EnabledModels []AIEnabledModel `json:"enabled_models,omitempty"`
	}
	AIEnabledModel struct {
		ID              string   `json:"id"`
		Alias           string   `json:"alias,omitempty"`
		ContextWindow   int      `json:"context_window,omitempty"`
		MaxOutputTokens int      `json:"max_output_tokens,omitempty"`
		ReasoningEffort string   `json:"reasoning_effort,omitempty"`
		Temperature     *float64 `json:"temperature,omitempty"`
		SupportsVision  bool     `json:"supports_vision,omitempty"`
	}
	AIModelPoolOption struct {
		ProviderID, ProviderName string
		Model                    AIEnabledModel
	}
	AIModelCache struct {
		FetchedAt int64    `json:"fetched_at"`
		IDs       []string `json:"ids"`
		BaseURL   string   `json:"base_url"`
	}
	AIFeatureBinding struct {
		Enabled    bool   `json:"enabled"`
		ProviderID string `json:"provider_id"`
		Model      string `json:"model"`
	}
	AISummaryInput struct {
		Platform, AuthorName, AuthorHandle, Text, QuotedAuthor, QuotedText, Note, CurrentTitle, OCRText string
		Tags                                                                                            []string
	}
	AIProviderPreset struct {
		ID             string `json:"id"`
		Name           string `json:"name"`
		Kind           string `json:"kind"`
		BaseURL        string `json:"base_url"`
		Description    string `json:"description"`
		RequiresAPIKey bool   `json:"requires_api_key"`
	}
	AIModelLister interface {
		ListModels(ctx context.Context, cfg AIConfig) ([]string, error)
	}
	EmbeddingClient interface {
		CreateEmbedding(ctx context.Context, cfg AIConfig, input string) ([]float32, error)
	}
)

var (
	aiAllFeatures    = []string{AIFeatureTitleSummary, AIFeatureEmbedding}
	aiDeniedPrefixes = func() []netip.Prefix {
		raw := []string{"0.0.0.0/8", "127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16", "100.64.0.0/10", "255.255.255.255/32", "::/128", "::1/128", "fc00::/7", "fe80::/10"}
		out := make([]netip.Prefix, len(raw))
		for i, s := range raw {
			out[i] = netip.MustParsePrefix(s)
		}
		return out
	}()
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

func catchErr(errp *error) {
	if r := recover(); r != nil {
		if te, ok := r.(tryErr); ok {
			*errp = te.err
			return
		}
		panic(r)
	}
}
func check(err error) {
	if err != nil {
		panic(tryErr{err})
	}
}
func must[T any](v T, err error) T { check(err); return v }
func checkRules(rules ...checkRule) error {
	for _, r := range rules {
		if r.bad {
			return errors.New(r.msg)
		}
	}
	return nil
}
func clampInt(v, lo, hi int) int { return min(max(v, lo), hi) }
func defaultOrClamp(v, def, lo, hi int) int {
	if v <= 0 {
		return def
	}
	return clampInt(v, lo, hi)
}
func DefaultAIConfig() AIConfig              { return AIConfig{TimeoutSec: defaultAITimeoutSec} }
func NewAIProviderID() string                { return newRandomHexID("p_") }
func (m AIEnabledModel) DisplayName() string { return firstNonEmpty(m.Alias, m.ID) }
func DeterministicForbiddenFields() []string { return slices.Clone(deterministicForbiddenFields) }
func BuildChatCompletionsURL(u string) (string, error) {
	return buildEndpointURL(u, "/chat/completions", false)
}
func BuildModelsURL(u string) (string, error)     { return buildEndpointURL(u, "/models", true) }
func BuildEmbeddingsURL(u string) (string, error) { return buildEndpointURL(u, "/embeddings", true) }
func isAnthropicConfig(cfg AIConfig) bool {
	parsed, err := url.Parse(strings.TrimSpace(cfg.BaseURL))
	if err != nil {
		return strings.HasPrefix(strings.TrimSpace(cfg.APIKey), "sk-ant-")
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	path := strings.ToLower(strings.TrimRight(parsed.Path, "/"))
	if host == "anthropic.com" || strings.HasSuffix(host, ".anthropic.com") {
		return true
	}
	if strings.HasSuffix(path, "/messages") {
		return true
	}
	return strings.HasPrefix(strings.TrimSpace(cfg.APIKey), "sk-ant-") && !strings.HasSuffix(path, "/chat/completions")
}
func appendUniqueURL(dst []string, raw string) []string {
	if raw == "" || slices.Contains(dst, raw) {
		return dst
	}
	return append(dst, raw)
}
func baseURLPath(normalized string) (host, path string) {
	if parsed, err := url.Parse(normalized); err == nil {
		return parsed.Hostname(), strings.TrimRight(parsed.Path, "/")
	}
	return "", ""
}
func buildAnthropicEndpointURLs(baseURL, suffix string) ([]string, error) {
	n, err := ValidateAIBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	clean := strings.TrimRight(strings.TrimSuffix(strings.TrimSuffix(n, "/chat/completions"), "/models"), "/")
	if suffix == "/models" {
		clean = strings.TrimRight(strings.TrimSuffix(clean, "/messages"), "/")
	}
	if strings.HasSuffix(clean, suffix) {
		return []string{clean}, nil
	}
	_, path := baseURLPath(clean)
	var out []string
	if path == "" {
		out = appendUniqueURL(out, clean+"/v1"+suffix)
		out = appendUniqueURL(out, clean+suffix)
		return out, nil
	}
	if strings.HasSuffix(strings.ToLower(path), "/v1") {
		return []string{clean + suffix}, nil
	}
	out = appendUniqueURL(out, clean+suffix)
	out = appendUniqueURL(out, clean+"/v1"+suffix)
	return out, nil
}
func candidateModelsURLs(baseURL string) ([]string, error) {
	n, err := ValidateAIBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	clean := strings.TrimRight(strings.TrimSuffix(strings.TrimSuffix(n, "/chat/completions"), "/messages"), "/")
	host, path := baseURLPath(clean)
	lowerPath := strings.ToLower(path)
	if strings.HasSuffix(lowerPath, "/models") || strings.HasSuffix(lowerPath, "/api/tags") {
		return []string{clean}, nil
	}
	loopback := isAILoopbackHost(host)
	var out []string
	switch {
	case path == "":
		out = appendUniqueURL(out, clean+"/v1/models")
		out = appendUniqueURL(out, clean+"/models")
		if loopback {
			out = appendUniqueURL(out, clean+"/api/tags")
		}
	case strings.HasSuffix(lowerPath, "/v1"):
		out = appendUniqueURL(out, clean+"/models")
		if loopback {
			origin := strings.TrimRight(clean[:len(clean)-len("/v1")], "/")
			if origin != "" {
				out = appendUniqueURL(out, origin+"/api/tags")
			}
		}
	default:
		out = appendUniqueURL(out, clean+"/models")
		out = appendUniqueURL(out, clean+"/v1/models")
	}
	return out, nil
}
func candidateChatURLs(baseURL string) ([]string, error) {
	primary, err := BuildChatCompletionsURL(baseURL)
	if err != nil {
		return nil, err
	}
	n, _ := ValidateAIBaseURL(baseURL)
	_, path := baseURLPath(n)
	lowerPath := strings.ToLower(path)
	if strings.HasSuffix(lowerPath, "/chat/completions") || strings.HasSuffix(lowerPath, "/v1") {
		return []string{primary}, nil
	}
	var out []string
	if path == "" {
		out = appendUniqueURL(out, n+"/v1/chat/completions")
		out = appendUniqueURL(out, primary)
		return out, nil
	}
	out = appendUniqueURL(out, primary)
	out = appendUniqueURL(out, n+"/v1/chat/completions")
	return out, nil
}
func candidateEmbeddingsURLs(baseURL string) ([]string, error) {
	primary, err := BuildEmbeddingsURL(baseURL)
	if err != nil {
		return nil, err
	}
	n, _ := ValidateAIBaseURL(baseURL)
	clean := strings.TrimRight(strings.TrimSuffix(n, "/chat/completions"), "/")
	_, path := baseURLPath(clean)
	lowerPath := strings.ToLower(path)
	if strings.HasSuffix(lowerPath, "/embeddings") || strings.HasSuffix(lowerPath, "/v1") {
		return []string{primary}, nil
	}
	var out []string
	if path == "" {
		out = appendUniqueURL(out, clean+"/v1/embeddings")
		out = appendUniqueURL(out, primary)
		return out, nil
	}
	out = appendUniqueURL(out, primary)
	out = appendUniqueURL(out, clean+"/v1/embeddings")
	return out, nil
}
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
	cfg.BaseURL, cfg.Model, cfg.APIKey, cfg.TimeoutSec = strings.TrimSpace(cfg.BaseURL), strings.TrimSpace(cfg.Model), strings.TrimSpace(cfg.APIKey), defaultOrClamp(cfg.TimeoutSec, defaultAITimeoutSec, 1, maxAITimeoutSec)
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
	m.ContextWindow = defaultOrClamp(m.ContextWindow, AIModelDefaultContext, AIModelMinContext, AIModelMaxContext)
	m.MaxOutputTokens = defaultOrClamp(m.MaxOutputTokens, AIModelDefaultMaxOutput, AIModelMinMaxOutput, AIModelMaxMaxOutput)
	if e := strings.ToLower(strings.TrimSpace(m.ReasoningEffort)); slices.Contains([]string{AIReasoningOff, AIReasoningLow, AIReasoningMedium, AIReasoningHigh, AIReasoningXHigh}, e) {
		m.ReasoningEffort = e
	} else {
		m.ReasoningEffort = AIReasoningDefault
	}
	if m.Temperature != nil {
		v := max(0.0, min(2.0, *m.Temperature))
		m.Temperature = &v
	}
	return m
}
func (p AIProvider) FindEnabledModel(modelID string) (AIEnabledModel, bool) {
	if id := strings.TrimSpace(modelID); id != "" {
		if i := slices.IndexFunc(p.EnabledModels, func(m AIEnabledModel) bool { return strings.TrimSpace(m.ID) == id }); i >= 0 {
			return NormalizeAIEnabledModel(p.EnabledModels[i]), true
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
func DefaultAISettings() AISettings {
	f := make(map[string]AIFeatureBinding, len(aiAllFeatures))
	for _, id := range aiAllFeatures {
		f[id] = AIFeatureBinding{}
	}
	return AISettings{Version: AISettingsVersion, Providers: []AIProvider{}, Features: f}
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
	if id := strings.TrimSpace(providerID); id != "" {
		if i := slices.IndexFunc(s.Providers, func(p AIProvider) bool { return p.ID == id }); i >= 0 {
			return s.Providers[i], true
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
	if p, found := s.ResolveProvider(b.ProviderID); found {
		return buildAIConfigFromProvider(p, b.Model, b.Enabled), nil
	}
	return AIConfig{Model: strings.TrimSpace(b.Model), TimeoutSec: defaultAITimeoutSec}, fmt.Errorf("功能 %s 绑定的模型提供方不存在，请重新选择", featureID)
}
func (s AISettings) ResolveDefaultChatConfig() (AIConfig, error) {
	finish := func(p AIProvider, modelID string) AIConfig {
		cfg := buildAIConfigFromProvider(p, modelID, true)
		cfg.ContextWindow = defaultOrClamp(cfg.ContextWindow, AIModelDefaultContext, AIModelMinContext, AIModelMaxContext)
		cfg.MaxOutputTokens = defaultOrClamp(cfg.MaxOutputTokens, AIModelDefaultMaxOutput, AIModelMinMaxOutput, AIModelMaxMaxOutput)
		return cfg
	}
	if b := s.Features[AIFeatureTitleSummary]; strings.TrimSpace(b.ProviderID) != "" {
		if p, found := s.ResolveProvider(b.ProviderID); found {
			if mid := firstNonEmpty(b.Model, p.DefaultModel); mid != "" {
				return finish(p, mid), nil
			}
		}
	}
	for _, p := range s.Providers {
		if mid := firstNonEmpty(p.DefaultModel); mid != "" {
			return finish(p, mid), nil
		}
		for _, m := range p.EnabledModels {
			if id := strings.TrimSpace(m.ID); id != "" {
				return finish(p, id), nil
			}
		}
	}
	return DefaultAIConfig(), errors.New("尚未配置可用的 AI 模型：请先在设置页填写 Base URL、API Key（如需）与默认模型")
}
func inspectAIConfigFile(path string) (aiConfigFileState, error) {
	data, exists, err := appconfig.ReadConfigFile(path)
	if err != nil {
		return aiConfigFileState{}, fmt.Errorf("读取 AI 配置失败: %w", err)
	}
	st := aiConfigFileState{data: data, exists: exists}
	if !exists || strings.TrimSpace(string(data)) == "" {
		return st, nil
	}
	var env map[string]json.RawMessage
	if err := json.Unmarshal(data, &env); err != nil || env == nil {
		st.detail = "不是合法的 JSON 对象"
		if err != nil {
			st.detail = err.Error()
		}
		return st, nil
	}
	rawVer, hasVer := env["version"]
	if !hasVer {
		var cfg AIConfig
		if err := json.Unmarshal(data, &cfg); err != nil {
			st.detail = err.Error()
			return st, nil
		}
		st.kind = aiConfigFileV1
		return st, nil
	}
	if err := json.Unmarshal(rawVer, &st.version); err != nil {
		st.detail = "version 字段必须是整数"
		return st, nil
	}
	switch {
	case st.version > AISettingsVersion:
		st.kind = aiConfigFileFuture
	case st.version == AISettingsVersion:
		st.kind = aiConfigFileV2
		if _, err := decodeAISettings(data); err != nil {
			st.kind, st.detail = aiConfigFileCorrupt, err.Error()
		}
	case st.version == 0 || st.version == 1:
		st.kind = aiConfigFileV1
	default:
		st.detail = fmt.Sprintf("不支持的配置版本 %d", st.version)
	}
	return st, nil
}
func settingsFromV1(cfg AIConfig) AISettings {
	s := DefaultAISettings()
	if cfg.BaseURL != "" || cfg.Model != "" || cfg.APIKey != "" || cfg.Enabled {
		p := AIProvider{ID: "p_default_v1", Name: "默认接口", Kind: AIProviderKindOpenAICompat, BaseURL: cfg.BaseURL, APIKey: cfg.APIKey, TimeoutSec: cfg.TimeoutSec, DefaultModel: cfg.Model}
		s.Providers, s.Features[AIFeatureTitleSummary] = []AIProvider{p}, AIFeatureBinding{Enabled: cfg.Enabled, ProviderID: p.ID, Model: cfg.Model}
	}
	return s
}
func LoadAIConfig(path string) (cfg AIConfig, err error) {
	defer catchErr(&err)
	cfg = DefaultAIConfig()
	return must(LoadAISettings(path)).ResolveFeature(AIFeatureTitleSummary)
}
func SaveAIConfig(path string, cfg AIConfig) (err error) {
	defer catchErr(&err)
	state := must(inspectAIConfigFile(path))
	cfg = NormalizeAIConfig(cfg)
	if !state.exists || state.kind != aiConfigFileV2 {
		return SaveAISettings(path, settingsFromV1(cfg))
	}
	settings := must(decodeAISettings(state.data))
	b := settings.Features[AIFeatureTitleSummary]
	b.Enabled, b.Model = cfg.Enabled, cfg.Model
	pid := strings.TrimSpace(b.ProviderID)
	if pid == "" {
		pid = "p_default_v1"
		for _, ok := settings.ResolveProvider(pid); ok; _, ok = settings.ResolveProvider(pid) {
			pid = NewAIProviderID()
		}
		b.ProviderID, settings.Providers = pid, append(settings.Providers, AIProvider{ID: pid, Name: "默认接口", Kind: AIProviderKindOpenAICompat})
	}
	if i := slices.IndexFunc(settings.Providers, func(p AIProvider) bool { return p.ID == pid }); i >= 0 {
		p := &settings.Providers[i]
		p.BaseURL, p.APIKey, p.TimeoutSec, p.DefaultModel = cfg.BaseURL, cfg.APIKey, cfg.TimeoutSec, firstNonEmpty(cfg.Model, p.DefaultModel)
		if !strings.EqualFold(strings.TrimSpace(p.Models.BaseURL), cfg.BaseURL) {
			p.Models = AIModelCache{}
		}
	}
	settings.Features[AIFeatureTitleSummary] = b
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
		return normalizeAISettings(settingsFromV1(cfg))
	case aiConfigFileV2:
		return decodeAISettings(state.data)
	case aiConfigFileFuture:
		return DefaultAISettings(), fmt.Errorf("AI 配置来自更新版本的 AsseTry（version=%d），当前版本只支持到 %d；为避免丢失配置，已拒绝读取", state.version, AISettingsVersion)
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
	for _, fid := range aiAllFeatures {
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
		pIDs[p.ID], p.Name, p.Kind, p.BaseURL, p.APIKey, p.TimeoutSec, p.DefaultModel = true, strings.TrimSpace(p.Name), firstNonEmpty(p.Kind, AIProviderKindOpenAICompat), strings.TrimSpace(p.BaseURL), strings.TrimSpace(p.APIKey), defaultOrClamp(p.TimeoutSec, defaultAITimeoutSec, 1, maxAITimeoutSec), strings.TrimSpace(p.DefaultModel)
		if p.BaseURL != "" {
			if n, err := ValidateAIBaseURL(p.BaseURL); err == nil {
				p.BaseURL = n
			}
		}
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
		if len(p.EnabledModels) == 0 {
			seen := make(map[string]bool)
			add := func(pid, mid string) {
				if mid = strings.TrimSpace(mid); strings.TrimSpace(pid) == p.ID && mid != "" && !seen[mid] {
					seen[mid], p.EnabledModels = true, append(p.EnabledModels, NormalizeAIEnabledModel(AIEnabledModel{ID: mid}))
				}
			}
			add(p.ID, p.DefaultModel)
			for _, b := range s.Features {
				add(b.ProviderID, b.Model)
			}
		}
		if p.DefaultModel == "" {
			if b := s.Features[AIFeatureTitleSummary]; strings.TrimSpace(b.ProviderID) == p.ID && strings.TrimSpace(b.Model) != "" {
				p.DefaultModel = strings.TrimSpace(b.Model)
			} else if len(p.EnabledModels) > 0 {
				p.DefaultModel = p.EnabledModels[0].ID
			}
		}
	}
	return s, nil
}
func SaveAISettings(path string, settings AISettings) (err error) {
	defer catchErr(&err)
	state := must(inspectAIConfigFile(path))
	if state.exists && state.kind == aiConfigFileFuture {
		return fmt.Errorf("配置来自更新版本的 AsseTry（version=%d），当前版本拒绝覆盖；请先备份文件或升级 AsseTry", state.version)
	}
	normalized := must(normalizeAISettings(settings))
	check(validateAISettings(normalized))
	if state.exists && (state.kind == aiConfigFileV1 || state.kind == aiConfigFileCorrupt) {
		name, label := "ai-config.v1.bak.json", "旧版"
		if state.kind == aiConfigFileCorrupt {
			name, label = fmt.Sprintf("ai-config.corrupt-%s.json", time.Now().Format("20060102-150405.000000000")), "损坏的"
		}
		checkf(appconfig.BackupConfigFile(path, filepath.Join(filepath.Dir(path), name), false), "备份%s AI 配置失败，已中止保存", label)
	}
	data, err := json.MarshalIndent(normalized, "", "  ")
	checkf(err, "序列化 AI 设置失败")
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
	return nil
}
func UpdateProviderModelCache(configPath, providerID, baseURL string, models []string, fetchedAt int64) (err error) {
	defer catchErr(&err)
	if strings.TrimSpace(configPath) == "" || strings.TrimSpace(providerID) == "" {
		return nil
	}
	state := must(inspectAIConfigFile(configPath))
	if state.exists && state.kind == aiConfigFileFuture {
		return fmt.Errorf("配置来自更新版本的 AsseTry，模型缓存未写回")
	}
	if !state.exists || state.kind != aiConfigFileV2 {
		return nil
	}
	settings := must(LoadAISettings(configPath))
	if i := slices.IndexFunc(settings.Providers, func(p AIProvider) bool { return p.ID == providerID }); i >= 0 {
		settings.Providers[i].Models = AIModelCache{FetchedAt: fetchedAt, IDs: slices.Clone(models), BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/")}
		checkf(SaveAISettings(configPath, settings), "模型列表已拉取，但缓存保存失败")
	}
	return nil
}
func ValidateAIBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("接口地址为空：本机模型填 http://127.0.0.1:11434，云端填 https://api.deepseek.com/v1")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return "", errors.New("接口地址不合法：请填写完整网址，例如 https://api.deepseek.com/v1 或 http://127.0.0.1:1234/v1")
	}
	scheme, host := strings.ToLower(parsed.Scheme), strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	ip := net.ParseIP(host)
	loopback := (ip != nil && ip.IsLoopback()) || (ip == nil && host == "localhost")
	if err := checkRules(
		checkRule{scheme != "http" && scheme != "https", "接口地址必须以 http:// 或 https:// 开头（AI 标题摘要只支持 OpenAI 兼容接口）"},
		checkRule{parsed.User != nil, "接口地址不允许带账号密码：密钥请填在「API Key」里"},
		checkRule{parsed.RawQuery != "" || parsed.Fragment != "", "接口地址不要带 ? 查询参数或 # 片段：只填到 /v1 这一级即可"},
		checkRule{host == "", "接口地址缺少主机名：请填写完整网址"},
		checkRule{strings.Contains(host, "%"), "接口地址带 IPv6 区域标识，只有本机或局域网地址才会这样写：" + host},
		checkRule{scheme == "http" && !loopback, "只有本机地址可以用 http://（例如 http://127.0.0.1:11434）：公网接口请改用 https://"},
		checkRule{!loopback && ip != nil && isDeniedAIIP(ip), "接口地址指向内网保留网段：" + host + "（公网接口请填真实域名）"},
		checkRule{!loopback && ip == nil && looksLikeNonStandardAIIP(host), "接口地址使用了非标准 IP 写法：" + host + "（请填正常域名或标准 IP）"},
		checkRule{!loopback && ip == nil && (host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local")), "接口地址指向本机或局域网域名：" + host + "（本机模型请用 http://127.0.0.1:端口）"},
	); err != nil {
		return "", err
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
func isDeniedAIIP(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	return addr.IsMulticast() || slices.ContainsFunc(aiDeniedPrefixes, func(p netip.Prefix) bool { return p.Contains(addr) })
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
	lower, isWord := strings.ToLower(trimmed), func(b byte) bool { return b == '_' || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') }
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

func checkf(err error, format string, args ...any) {
	if err != nil {
		panic(tryErr{fmt.Errorf(format+": %w", append(args, err)...)})
	}
}
