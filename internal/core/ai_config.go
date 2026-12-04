package core

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// AI 配置的默认值与边界。
const (
	// defaultAITimeoutSec 是单次 AI 请求的默认超时（秒）。
	defaultAITimeoutSec = 20
	// maxAITimeoutSec 是允许配置的单次请求超时上限（秒），避免用户误填一个几乎永不超时的值。
	maxAITimeoutSec = 120
)

// AIConfig 是设置页「AI 标题摘要」分区的全部配置；落盘位置见 DefaultAIConfigPath。
// 绝不能写进资产库目录、日志或 git：只落在用户配置目录下的 ai-config.json（0600）。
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

// DefaultAIConfig 返回默认配置：关闭、空地址、超时 20 秒。
func DefaultAIConfig() AIConfig {
	return AIConfig{TimeoutSec: defaultAITimeoutSec}
}

// normalizeAIConfig 去掉首尾空白，并把超时收敛到 [1, maxAITimeoutSec] 区间（缺省 20 秒）。
func normalizeAIConfig(cfg AIConfig) AIConfig {
	cfg.BaseURL = strings.TrimSpace(cfg.BaseURL)
	cfg.Model = strings.TrimSpace(cfg.Model)
	cfg.APIKey = strings.TrimSpace(cfg.APIKey)
	if cfg.TimeoutSec <= 0 {
		cfg.TimeoutSec = defaultAITimeoutSec
	}
	if cfg.TimeoutSec > maxAITimeoutSec {
		cfg.TimeoutSec = maxAITimeoutSec
	}
	return cfg
}

// DefaultAIConfigPath 返回 os.UserConfigDir()/assetry/ai-config.json。
// 与 last-library.json、bridge-pairing.json 同口径：只落在用户配置目录，绝不写进资产库目录。
func DefaultAIConfigPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("读取用户配置目录失败: %w", err)
	}
	return filepath.Join(dir, "assetry", "ai-config.json"), nil
}

// LoadAIConfig 读取 AI 配置：
//   - 文件不存在：返回默认配置（关闭 + 超时 20 秒）；
//   - 内容损坏：明确报错并返回默认配置，但绝不删除或覆盖原文件（交给用户确认后重存）。
func LoadAIConfig(path string) (AIConfig, error) {
	state, err := inspectAIConfigFile(path)
	if err != nil {
		return DefaultAIConfig(), err
	}
	if !state.exists || strings.TrimSpace(string(state.data)) == "" {
		return DefaultAIConfig(), nil
	}
	switch state.kind {
	case aiConfigFileV1:
		var cfg AIConfig
		if err := json.Unmarshal(state.data, &cfg); err != nil {
			return DefaultAIConfig(), fmt.Errorf("AI 配置文件内容损坏（已保留原文件，未做任何改写）: %w", err)
		}
		return normalizeAIConfig(cfg), nil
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

// SaveAIConfig 原子写入 AI 配置：目录 0700、文件 0600、同目录临时文件 + fsync + chmod + rename。
// 开启状态（Enabled=true）时必须通过 ValidateAIBaseURL 校验；关闭状态允许保存半成品配置，方便边填边存。
func SaveAIConfig(path string, cfg AIConfig) error {
	state, err := inspectAIConfigFile(path)
	if err != nil {
		return err
	}
	cfg = normalizeAIConfig(cfg)
	if state.exists && state.kind == aiConfigFileV2 {
		settings, decodeErr := decodeAISettings(state.data)
		if decodeErr != nil {
			return decodeErr
		}
		binding := settings.Features[AIFeatureTitleSummary]
		binding.Enabled = cfg.Enabled
		binding.Model = cfg.Model
		providerID := strings.TrimSpace(binding.ProviderID)
		if providerID == "" {
			providerID = "p_default_v1"
			for {
				if _, exists := settings.ResolveProvider(providerID); !exists {
					break
				}
				providerID = NewAIProviderID()
			}
			binding.ProviderID = providerID
			settings.Providers = append(settings.Providers, AIProvider{ID: providerID, Name: "默认接口", Kind: AIProviderKindOpenAICompat})
		}
		for i := range settings.Providers {
			if settings.Providers[i].ID == providerID {
				settings.Providers[i].BaseURL = cfg.BaseURL
				settings.Providers[i].APIKey = cfg.APIKey
				settings.Providers[i].TimeoutSec = cfg.TimeoutSec
				if !strings.EqualFold(strings.TrimSpace(settings.Providers[i].Models.BaseURL), strings.TrimSpace(cfg.BaseURL)) {
					settings.Providers[i].Models = AIModelCache{}
				}
				break
			}
		}
		settings.Features[AIFeatureTitleSummary] = binding
		return SaveAISettings(path, settings)
	}
	settings := DefaultAISettings()
	if cfg.BaseURL != "" || cfg.Model != "" || cfg.APIKey != "" || cfg.Enabled {
		provider := AIProvider{ID: "p_default_v1", Name: "默认接口", Kind: AIProviderKindOpenAICompat, BaseURL: cfg.BaseURL, APIKey: cfg.APIKey, TimeoutSec: cfg.TimeoutSec}
		settings.Providers = []AIProvider{provider}
		settings.Features[AIFeatureTitleSummary] = AIFeatureBinding{Enabled: cfg.Enabled, ProviderID: provider.ID, Model: cfg.Model}
	}
	return SaveAISettings(path, settings)
}

// ValidateAIBaseURL 校验并规范化 AI 接口地址（返回去掉尾斜杠的规范地址）：
//   - 只接受 http / https；
//   - 本机地址允许 http（Ollama、LM Studio、本地代理）：127.0.0.0/8、localhost、::1；
//   - 其他地址必须用 https，且不能指向内网保留网段、本机域名或非标准 IP 写法；
//   - 拒绝带账号密码、查询参数与 #片段的地址。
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
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("接口地址必须以 http:// 或 https:// 开头（AI 标题摘要只支持 OpenAI 兼容接口）")
	}
	if parsed.User != nil {
		return "", fmt.Errorf("接口地址不允许带账号密码：密钥请填在「API Key」里")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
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
	loopback := false
	if ip != nil {
		loopback = ip.IsLoopback()
	} else if host == "localhost" {
		loopback = true
	}

	if scheme == "http" {
		if !loopback {
			return "", fmt.Errorf("只有本机地址可以用 http://（例如 http://127.0.0.1:11434）：公网接口请改用 https://")
		}
	} else {
		// https：允许本机与公网，但拒绝指向内网保留网段 / 本机域名 / 非标准 IP 写法
		if !loopback {
			if ip != nil {
				if isDeniedAIIP(ip) {
					return "", fmt.Errorf("接口地址指向内网保留网段：%s（公网接口请填真实域名）", host)
				}
			} else {
				if looksLikeNonStandardAIIP(host) {
					return "", fmt.Errorf("接口地址使用了非标准 IP 写法：%s（请填正常域名或标准 IP）", host)
				}
				if isLocalAIHostname(host) {
					return "", fmt.Errorf("接口地址指向本机或局域网域名：%s（本机模型请用 http://127.0.0.1:端口）", host)
				}
			}
		}
	}

	return strings.TrimRight(trimmed, "/"), nil
}

// BuildChatCompletionsURL 规范化拼接 OpenAI 兼容的 /chat/completions 地址：
// 已以 /chat/completions 结尾时不重复拼接。
func BuildChatCompletionsURL(baseURL string) (string, error) {
	normalized, err := ValidateAIBaseURL(baseURL)
	if err != nil {
		return "", err
	}
	if strings.HasSuffix(normalized, "/chat/completions") {
		return normalized, nil
	}
	return normalized + "/chat/completions", nil
}

// MaskAPIKey 返回可安全展示的密钥掩码：只露前 4 位，其余一律用 *** 代替。
func MaskAPIKey(key string) string {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return ""
	}
	runes := []rune(trimmed)
	if len(runes) <= 4 {
		return "***"
	}
	return string(runes[:4]) + "***"
}

// redactAPIKey 把文本里可能出现的明文 api_key 全部替换成掩码形式，
// 保证错误提示、日志与返回值里永不出现明文密钥。
func redactAPIKey(text, apiKey string) string {
	key := strings.TrimSpace(apiKey)
	if key == "" {
		return text
	}
	return strings.ReplaceAll(text, key, MaskAPIKey(key))
}

// aiDeniedNetworkV4 / aiDeniedNetworkV6 是禁止 AI 接口指向的保留网段，
// 与 bridge 图片下载器的 SSRF 拦截口径保持一致（core 不能反向 import bridge，故在此维护一份）。
var aiDeniedNetworkV4 = parseAIDeniedCIDRs(
	"0.0.0.0/8",
	"127.0.0.0/8",
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"169.254.0.0/16",
	"100.64.0.0/10",
	"255.255.255.255/32",
)

// aiDeniedNetworkV6 是禁止 AI 接口指向的 IPv6 保留网段。
var aiDeniedNetworkV6 = parseAIDeniedCIDRs(
	"::/128",
	"::1/128",
	"fc00::/7",
	"fe80::/10",
)

// parseAIDeniedCIDRs 解析一组 CIDR（编译期常量，解析失败直接 panic）。
func parseAIDeniedCIDRs(raw ...string) []*net.IPNet {
	networks := make([]*net.IPNet, 0, len(raw))
	for _, one := range raw {
		_, network, err := net.ParseCIDR(one)
		if err != nil {
			panic("core: 非法的 AI 接口拒绝网段 " + one)
		}
		networks = append(networks, network)
	}
	return networks
}

// isDeniedAIIP 判断 IP 是否落在内网 / 本机保留网段（含 IPv4 映射的 IPv6 写法）。
func isDeniedAIIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		for _, network := range aiDeniedNetworkV4 {
			if network.Contains(v4) {
				return true
			}
		}
		return ip.IsMulticast()
	}
	for _, network := range aiDeniedNetworkV6 {
		if network.Contains(ip) {
			return true
		}
	}
	return ip.IsMulticast()
}

// isLocalAIHostname 判断主机名是否为本机专用名（localhost / *.localhost / *.local）。
func isLocalAIHostname(host string) bool {
	lowered := strings.ToLower(strings.TrimSuffix(host, "."))
	if lowered == "localhost" {
		return true
	}
	return strings.HasSuffix(lowered, ".localhost") || strings.HasSuffix(lowered, ".local")
}

// looksLikeNonStandardAIIP 判断主机名是否是「纯数字 / 0x 十六进制 / 0 开头八进制」这类非标准 IP 写法。
// 标准点分十进制已先被 net.ParseIP 解析，不会走到这里。
func looksLikeNonStandardAIIP(host string) bool {
	if host == "" {
		return false
	}
	for _, part := range strings.Split(host, ".") {
		if part == "" {
			return true
		}
		lowered := strings.ToLower(part)
		if strings.HasPrefix(lowered, "0x") {
			rest := lowered[2:]
			if rest == "" {
				return false
			}
			isHex := true
			for _, r := range rest {
				if !(r >= '0' && r <= '9') && !(r >= 'a' && r <= 'f') {
					isHex = false
					break
				}
			}
			if !isHex {
				return false
			}
			continue
		}
		for _, r := range part {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	return true
}
