package core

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

// 011 多提供方 AI 配置、模型拉取与自定义规则契约常量。
const (
	AISettingsVersion = 2

	AIProviderKindOpenAICompat = "openai_compat"

	AIFeatureTitleSummary = "title_summary"
	AIFeatureDistill      = "distill"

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
)

// AISettings 是 v2 版 ai-config.json 的落盘结构（权限 0600，仅落用户配置目录）。
// 兼容 010 v1 扁平结构：加载时在内存自动升级，首次保存前自动备份 ai-config.v1.bak.json。
type AISettings struct {
	Version   int                         `json:"version"`
	Providers []AIProvider                `json:"providers"`
	Features  map[string]AIFeatureBinding `json:"features"`
	Rules     []AIFeatureRule             `json:"rules"`
}

// AIProvider 描述一个云端模型或本机中转模型提供方（如 DeepSeek、Magpie、Ollama）。
type AIProvider struct {
	ID         string       `json:"id"`
	Name       string       `json:"name"`
	Kind       string       `json:"kind"`
	BaseURL    string       `json:"base_url"`
	APIKey     string       `json:"api_key"`
	TimeoutSec int          `json:"timeout_sec"`
	Models     AIModelCache `json:"models"`
}

// AIModelCache 保存某提供方最近一次从 /models 拉取到的模型列表缓存。
type AIModelCache struct {
	FetchedAt int64    `json:"fetched_at"`
	IDs       []string `json:"ids"`
	BaseURL   string   `json:"base_url"`
}

// AIFeatureBinding 描述内置 AI 功能（title_summary / distill）的开关与绑定模型。
type AIFeatureBinding struct {
	Enabled    bool   `json:"enabled"`
	ProviderID string `json:"provider_id"`
	Model      string `json:"model"`
}

// AIFeatureRule 描述内置「内容蒸馏」或用户自定义 AI 功能规则。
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

// AIRuleScope 定义规则作用的工作区范围（资产库根路径可选 + 分区 + 平台/类型/标签）。
type AIRuleScope struct {
	LibraryRoot string   `json:"library_root"`
	Area        string   `json:"area"`
	Platforms   []string `json:"platforms"`
	Kinds       []string `json:"kinds"`
	Tags        []string `json:"tags"`
}

// AIRuleOutput 定义规则的产出位置与格式样式。
type AIRuleOutput struct {
	Target   string `json:"target"`
	Format   string `json:"format"`
	MaxChars int    `json:"max_chars"`
}

// AIRuleTrialInput 是发起一次规则单条试跑的输入（Rule 允许是未保存草稿）。
type AIRuleTrialInput struct {
	Rule   AIFeatureRule
	ItemID string
}

// AIRuleTrialJob 是主线程抓取的只读试跑快照，交给后台 worker 联网执行。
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
}

// AIRuleTrialResult 是后台试跑产出的预览结果，仅在用户确认「写入」后交给 ApplyAIRuleTrial 落库。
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
}

// AIModelLister 独立定义拉取模型列表的能力，避免扩展 AIClient 破坏既有单测替身。
type AIModelLister interface {
	ListModels(ctx context.Context, cfg AIConfig) ([]string, error)
}

// DefaultDistillRule 返回内置「内容蒸馏」种子规则（可修改提示词与模型，不可删除）。
func DefaultDistillRule() AIFeatureRule {
	return AIFeatureRule{
		ID:      "r_builtin_distill",
		Name:    "内容蒸馏",
		Kind:    AIRuleKindDistill,
		Enabled: false,
		Scope: AIRuleScope{
			Area: AIRuleAreaCollections,
		},
		Prompt: "请提炼这条内容的核心观点、关键事实与可执行启发，避免空泛套话，直接输出精炼要点。",
		Output: AIRuleOutput{
			Target:   AIRuleOutputTargetMeta,
			Format:   AIRuleOutputFormatBullets,
			MaxChars: AIRuleOutputDefaultMax,
		},
	}
}

// DefaultAISettings 返回 v2 默认配置：空提供方、标题总结与内容蒸馏默认关闭、带 1 条内置内容蒸馏种子规则。
func DefaultAISettings() AISettings {
	return AISettings{
		Version:   AISettingsVersion,
		Providers: []AIProvider{},
		Features: map[string]AIFeatureBinding{
			AIFeatureTitleSummary: {Enabled: false},
			AIFeatureDistill:      {Enabled: false},
		},
		Rules: []AIFeatureRule{DefaultDistillRule()},
	}
}

// NewAIProviderID 生成 "p_" 前缀的 8 位随机十六进制提供方 ID。
func NewAIProviderID() string {
	return newRandomHexID("p_")
}

// NewAIRuleID 生成 "r_" 前缀的 8 位随机十六进制规则 ID。
func NewAIRuleID() string {
	return newRandomHexID("r_")
}

func newRandomHexID(prefix string) string {
	var buf [4]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return prefix + "00000001"
	}
	return prefix + hex.EncodeToString(buf[:])
}

// AISettingsRevision 计算规范化配置的非敏感内容指纹（SHA-256 前 16 位），供 UI 判定外部文件变更。
func AISettingsRevision(s AISettings) string {
	data, err := json.Marshal(s)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}

// ResolveProvider 按 ID 查找提供方。
func (s AISettings) ResolveProvider(providerID string) (AIProvider, bool) {
	id := strings.TrimSpace(providerID)
	if id == "" {
		return AIProvider{}, false
	}
	for _, p := range s.Providers {
		if p.ID == id {
			return p, true
		}
	}
	return AIProvider{}, false
}

// ResolveFeature 把某个内置功能的绑定解析为单次调用的 AIConfig。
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
		return AIConfig{Enabled: false, Model: strings.TrimSpace(binding.Model), TimeoutSec: defaultAITimeoutSec}, fmt.Errorf("功能 %s 绑定的模型提供方不存在，请重新选择", featureID)
	}
	return normalizeAIConfig(AIConfig{
		Enabled:    binding.Enabled,
		BaseURL:    provider.BaseURL,
		Model:      binding.Model,
		APIKey:     provider.APIKey,
		TimeoutSec: provider.TimeoutSec,
	}), nil
}

// ResolveRuleConfig 解析规则执行用的单次 AIConfig（规则未单独指定提供方/模型时回落到 distill 功能绑定）。
func (s AISettings) ResolveRuleConfig(rule AIFeatureRule) (AIConfig, string, error) {
	providerID := strings.TrimSpace(rule.ProviderID)
	model := strings.TrimSpace(rule.Model)
	if providerID == "" {
		if distill, ok := s.Features[AIFeatureDistill]; ok {
			providerID = strings.TrimSpace(distill.ProviderID)
			if model == "" {
				model = strings.TrimSpace(distill.Model)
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
	if model == "" {
		return DefaultAIConfig(), provider.ID, errors.New("请先为该规则选择或填写模型名称")
	}
	return normalizeAIConfig(AIConfig{
		Enabled:    true,
		BaseURL:    provider.BaseURL,
		Model:      model,
		APIKey:     provider.APIKey,
		TimeoutSec: provider.TimeoutSec,
	}), provider.ID, nil
}

// --- 以下为 Day 0 契约占位签名，由后端 worktree 在对应文件中完整实现 ---

// BuildModelsURL 规范化拼接 OpenAI 兼容的 /models 地址。
func BuildModelsURL(baseURL string) (string, error) {
	normalized, err := ValidateAIBaseURL(baseURL)
	if err != nil {
		return "", err
	}
	normalized = strings.TrimSuffix(normalized, "/chat/completions")
	normalized = strings.TrimRight(normalized, "/")
	if strings.HasSuffix(normalized, "/models") {
		return normalized, nil
	}
	return normalized + "/models", nil
}

// LoadAISettings 读取 ai-config.json（支持 v1 内存升级、v2 原样加载、未知高版本/损坏保护）。
func LoadAISettings(path string) (AISettings, error) {
	cfg, err := LoadAIConfig(path)
	if err != nil {
		return DefaultAISettings(), err
	}
	settings := DefaultAISettings()
	if cfg.BaseURL != "" || cfg.Model != "" || cfg.APIKey != "" || cfg.Enabled {
		p := AIProvider{
			ID:         "p_default_v1",
			Name:       "默认接口",
			Kind:       AIProviderKindOpenAICompat,
			BaseURL:    cfg.BaseURL,
			APIKey:     cfg.APIKey,
			TimeoutSec: cfg.TimeoutSec,
		}
		settings.Providers = []AIProvider{p}
		settings.Features[AIFeatureTitleSummary] = AIFeatureBinding{
			Enabled:    cfg.Enabled,
			ProviderID: p.ID,
			Model:      cfg.Model,
		}
	}
	return settings, nil
}

// SaveAISettings 校验并原子保存 v2 配置（后端 worktree 完善 v1 备份、损坏备份与字段校验）。
func SaveAISettings(path string, settings AISettings) error {
	settings.Version = AISettingsVersion
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化 AI 设置失败: %w", err)
	}
	return WriteConfigFileAtomic(path, data)
}

// ValidateAIRule 校验规则名称、提示词、作用域与输出参数。
func ValidateAIRule(rule AIFeatureRule) error {
	if strings.TrimSpace(rule.Name) == "" {
		return errors.New("规则名称不能为空")
	}
	if strings.TrimSpace(rule.Prompt) == "" {
		return errors.New("作用规则提示词不能为空")
	}
	return nil
}

// MatchAIRule 判断给定组卡是否命中规则的作用域（后端 worktree 完整实现）。
func MatchAIRule(rule AIFeatureRule, group ItemGroup, libraryRoot string) bool {
	if root := strings.TrimSpace(rule.Scope.LibraryRoot); root != "" && root != strings.TrimSpace(libraryRoot) {
		return false
	}
	switch rule.Scope.Area {
	case AIRuleAreaMaterials:
		return !IsCollectionGroup(group)
	case AIRuleAreaCollections:
		return IsCollectionGroup(group)
	default:
		return true
	}
}

// AISettings 返回当前库绑定的 v2 AI 设置；读取失败时返回安全默认值。
func (s *LibraryStore) AISettings() AISettings {
	if s == nil || strings.TrimSpace(s.aiConfigPath) == "" {
		return DefaultAISettings()
	}
	settings, err := LoadAISettings(s.aiConfigPath)
	if err != nil {
		return DefaultAISettings()
	}
	return settings
}

// AISettingsLoadError 返回读取 ai-config.json 时的原始错误（供设置窗展示损坏/版本警告）。
func (s *LibraryStore) AISettingsLoadError() error {
	if s == nil || strings.TrimSpace(s.aiConfigPath) == "" {
		return nil
	}
	_, err := LoadAISettings(s.aiConfigPath)
	return err
}

// UpdateAISettings 保存 v2 AI 设置并重置在飞代号（后端 worktree 完善）。
func (s *LibraryStore) UpdateAISettings(settings AISettings) error {
	if s == nil || strings.TrimSpace(s.aiConfigPath) == "" {
		return errAIConfigPathUnset
	}
	if err := SaveAISettings(s.aiConfigPath, settings); err != nil {
		return err
	}
	s.invalidateAISummaryGeneration()
	return nil
}

// TestAIProvider 用指定提供方与模型测试连通性。
func (s *LibraryStore) TestAIProvider(ctx context.Context, provider AIProvider, model string) (string, error) {
	return s.TestAIConnection(ctx, AIConfig{
		Enabled:    true,
		BaseURL:    provider.BaseURL,
		Model:      model,
		APIKey:     provider.APIKey,
		TimeoutSec: provider.TimeoutSec,
	})
}

// FetchAIModels 调用注入客户端（若实现 AIModelLister）拉取提供方的 /models 列表。
func (s *LibraryStore) FetchAIModels(ctx context.Context, provider AIProvider) ([]string, error) {
	lister, ok := s.aiClientOrDefault().(AIModelLister)
	if !ok {
		return nil, errors.New("当前 AI 客户端不支持拉取模型列表")
	}
	return lister.ListModels(ctx, normalizeAIConfig(AIConfig{
		Enabled:    true,
		BaseURL:    provider.BaseURL,
		APIKey:     provider.APIKey,
		TimeoutSec: provider.TimeoutSec,
	}))
}

// PrepareAIRuleTrial 在主线程为单条规则试跑抓取只读快照（后端 worktree 完整实现）。
func (s *LibraryStore) PrepareAIRuleTrial(_ AIRuleTrialInput) (AIRuleTrialJob, error) {
	return AIRuleTrialJob{}, errors.New("规则试跑尚未实现")
}

// RunAIRuleTrial 在 worker 线程仅联网执行规则试跑，不写库（后端 worktree 完整实现）。
func (s *LibraryStore) RunAIRuleTrial(_ context.Context, _ AIRuleTrialJob) (AIRuleTrialResult, error) {
	return AIRuleTrialResult{}, errors.New("规则试跑尚未实现")
}

// ApplyAIRuleTrial 在主线程把用户确认的试跑结果安全写入条目（后端 worktree 完整实现）。
func (s *LibraryStore) ApplyAIRuleTrial(_ AIRuleTrialResult) error {
	return errors.New("规则试跑写入尚未实现")
}

// RuleOutputForItem 读取某条目已保存的指定规则产出（供检查器或预览展示）。
func (s *LibraryStore) RuleOutputForItem(_, _ string) (text, model string, ok bool) {
	return "", "", false
}
