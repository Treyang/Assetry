package ai

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const defaultAITimeoutSec, maxAITimeoutSec = 20, 120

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

func DefaultAIConfig() AIConfig { return AIConfig{TimeoutSec: defaultAITimeoutSec} }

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
		settings.Providers = []AIProvider{p}
		settings.Features[AIFeatureTitleSummary] = AIFeatureBinding{Enabled: cfg.Enabled, ProviderID: p.ID, Model: cfg.Model}
	}
	return SaveAISettings(path, settings)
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
		if ip == nil && isLocalAIHostname(host) {
			return "", fmt.Errorf("接口地址指向本机或局域网域名：%s（本机模型请用 http://127.0.0.1:端口）", host)
		}
	}
	return strings.TrimRight(trimmed, "/"), nil
}

func BuildChatCompletionsURL(baseURL string) (string, error) {
	n, err := ValidateAIBaseURL(baseURL)
	if err != nil || strings.HasSuffix(n, "/chat/completions") {
		return n, err
	}
	return n + "/chat/completions", nil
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

var (
	aiDeniedNetworkV4 = parseAIDeniedCIDRs("0.0.0.0/8", "127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16", "100.64.0.0/10", "255.255.255.255/32")
	aiDeniedNetworkV6 = parseAIDeniedCIDRs("::/128", "::1/128", "fc00::/7", "fe80::/10")
)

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

func isLocalAIHostname(host string) bool {
	l := strings.ToLower(strings.TrimSuffix(host, "."))
	return l == "localhost" || strings.HasSuffix(l, ".localhost") || strings.HasSuffix(l, ".local")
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
