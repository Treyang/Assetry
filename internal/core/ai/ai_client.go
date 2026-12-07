package ai

import (
	"assetry/internal/core/model"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// AIClient 是 AI 标题摘要的最小能力接口：连接校验 + 生成标题。
// 生产实现是纯 Go net/http 的 OpenAICompatClient，单测可注入替身。
type AIClient interface {
	TestConnection(ctx context.Context, cfg AIConfig) (string, error)
	SummarizeTitle(ctx context.Context, cfg AIConfig, in AISummaryInput) (string, error)
}

// AISummaryOutput 是一次「AI 标题与概要」生成的结构化双产出（精炼标题 + 完整概要正文）。
type AISummaryOutput struct {
	Title   string
	Summary string
}

// AITitleSummaryClient 是一次调用同时生成标题与完整概要的可选扩展能力；
// 未实现该接口的测试替身会自动退回 AIClient.SummarizeTitle，保证旧测试零破坏。
type AITitleSummaryClient interface {
	SummarizeTitleAndSummary(ctx context.Context, cfg AIConfig, in AISummaryInput) (AISummaryOutput, error)
}

// AIChatCompleter 是规则试跑等通用对话场景的可选能力。
type AIChatCompleter interface {
	CompleteChat(ctx context.Context, cfg AIConfig, systemPrompt, userPrompt string, maxTokens int) (string, error)
}

// OpenAICompatClient 实现 OpenAI 兼容的 /chat/completions 客户端：
// 填 Ollama / LM Studio 地址即走本地模型，填云端网关即走云端 API，零新增第三方依赖。
// 绝不打印明文 api_key：错误信息里出现的密钥一律替换成掩码。
type OpenAICompatClient struct {
	// HTTPClient 可注入自定义 HTTP 客户端（单测/代理场景）；nil 时按配置超时构造带 SSRF 防护的客户端。
	HTTPClient *http.Client
	// lookupHost 可注入域名解析（单测模拟 DNS 重绑定）；nil 时使用系统解析器。
	lookupHost func(ctx context.Context, host string) ([]net.IP, error)
}

// aiMaxRedirects 是 AI 接口允许跟随的最大重定向跳数：超过即中止，绝不无限跟随。
const aiMaxRedirects = 3

// aiProxyFromEnvironment 读取系统代理配置（做成变量便于单测模拟「走了代理」这条分支）。
var aiProxyFromEnvironment = http.ProxyFromEnvironment

// aiMaxResponseBytes 是单次 AI 响应的读取上限（1 MB）：标题场景足够，防异常巨型响应。
const aiMaxResponseBytes = 1 << 20

// aiPromptTextMaxRunes 是拼进 prompt 的单个文本字段上限（防止超长推文把上下文撑爆）。
const aiPromptTextMaxRunes = 1200

// AI 标题长度兜底边界：prompt 要求中文 12~20 字 / 英文 6~10 词，
// 这里给出更宽松的硬上限，只用于兜住模型偶尔的超长输出。
const (
	aiTitleMaxCJKRunes = 24
	aiTitleMaxWords    = 14
)

// aiChatMessage 是 chat/completions 的一条消息。
type aiChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// aiChatRequest 是发往 /chat/completions 的请求体（兼容 OpenAI / Magpie / DeepSeek / Ollama）。
type aiChatRequest struct {
	Model           string          `json:"model"`
	Messages        []aiChatMessage `json:"messages"`
	Temperature     *float64        `json:"temperature,omitempty"`
	Stream          bool            `json:"stream"`
	MaxTokens       int             `json:"max_tokens,omitempty"`
	ReasoningEffort string          `json:"reasoning_effort,omitempty"`
}

// aiChatResponse 只解析我们需要的字段：choices[0].message.content（兼容少数返回 text 的实现）。
type aiChatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		Text string `json:"text"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error"`
}

// aiTitleSystemPrompt 是生成标题的系统提示词：明确单行、长度与「不带引号/序号/废话」。
const aiTitleSystemPrompt = `你是资深内容编辑，专门为收藏下来的社交媒体帖子拟一个信息量高的标题。
要求：
1. 只输出标题本身：一行文字，不要解释、不要前缀后缀、不要 Markdown、不要用引号包裹；
2. 中文标题 12~20 个字；原文是纯英文时用 6~10 个英文单词；
3. 写清这条帖子具体在讲什么（对象 + 关键结论或方法），不要出现「分享」「关于」「一条帖子」这类空话；
4. 不要使用序号、书名号、表情符号或句末标点。`

// aiTitleAndSummarySystemPrompt 是一次生成「精炼标题 + 完整概要」的系统提示词。
const aiTitleAndSummarySystemPrompt = `你是资深内容编辑与知识研究员，专门为收藏下来的社交媒体帖子与本地素材提炼高信息密度标题和完整概要。
请严格只输出一个合法的 JSON 对象，不要包含 Markdown 代码块、额外寒暄或前后说明，字段如下：
{
  "title": "15~30字的精炼中文标题（原文为纯英文时用 8~14 个英文词），写清核心对象与关键结论，不要引号、序号、表情符号或句末标点",
  "summary": "100~300字的完整中文概要（原文为纯英文时可用英文），讲清背景/主题、核心观点或方法、关键事实/数据与可执行启发；内容较多时用 2~4 条简洁要点分段输出，不要只重复标题"
}
注意：如果提供了图片 OCR 识字内容或引用内容，务必综合吸收进概要，不要遗漏核心信息。`

// aiTestConnectionPrompt 是「测试连接」发给模型的最小提示词。
const aiTestConnectionPrompt = "这是一次连通性测试，请只回复四个字：连接正常。"

// TestConnection 发一次最小请求验证「地址 + 模型 + 密钥」是否可用，返回可直接展示的中文结果。
func (c OpenAICompatClient) TestConnection(ctx context.Context, cfg AIConfig) (string, error) {
	cfg = NormalizeAIConfig(cfg)
	if strings.TrimSpace(cfg.Model) == "" {
		return "", fmt.Errorf("模型名称为空：请填写模型名，例如 qwen2.5:7b 或 gpt-4o-mini")
	}
	content, err := c.chat(ctx, cfg, []aiChatMessage{{Role: "user", Content: aiTestConnectionPrompt}}, 64, false, false)
	if err != nil {
		return "", err
	}
	if content == "" {
		return fmt.Sprintf("连接成功：模型 %s 已响应（未返回正文）", cfg.Model), nil
	}
	return fmt.Sprintf("连接成功：模型 %s 回复「%s」", cfg.Model, model.TruncateRunes(content, 40)), nil
}

// SummarizeTitle 用标准 chat/completions 生成一句 12~20 字（或 6~10 词）的干货标题；
// 返回值已经过清洗与长度兜底，绝不包含引号、序号、换行或解释废话。
func (c OpenAICompatClient) SummarizeTitle(ctx context.Context, cfg AIConfig, in AISummaryInput) (string, error) {
	cfg = NormalizeAIConfig(cfg)
	if strings.TrimSpace(cfg.Model) == "" {
		return "", fmt.Errorf("模型名称为空：请填写模型名后再生成标题")
	}
	content, err := c.chat(ctx, cfg, []aiChatMessage{
		{Role: "system", Content: aiTitleSystemPrompt},
		{Role: "user", Content: buildAITitleUserPrompt(in)},
	}, 200, true, false)
	if err != nil {
		return "", err
	}
	title := sanitizeAITitle(content)
	if title == "" {
		return "", fmt.Errorf("AI 返回了空标题，已保留原规则标题")
	}
	return title, nil
}

// SummarizeTitleAndSummary 一次调用同时生成精炼标题与完整概要（含图片 OCR 与按上下文动态放宽的输入预算）。
func (c OpenAICompatClient) SummarizeTitleAndSummary(ctx context.Context, cfg AIConfig, in AISummaryInput) (AISummaryOutput, error) {
	cfg = NormalizeAIConfig(cfg)
	if strings.TrimSpace(cfg.Model) == "" {
		return AISummaryOutput{}, fmt.Errorf("模型名称为空：请先选择或填写模型名后再生成标题与概要")
	}
	budget := PromptRuneBudget(cfg.ContextWindow)
	content, err := c.chat(ctx, cfg, []aiChatMessage{
		{Role: "system", Content: aiTitleAndSummarySystemPrompt},
		{Role: "user", Content: BuildAISummaryUserPrompt(in, budget)},
	}, AIModelDefaultMaxOutput, true, true)
	if err != nil {
		return AISummaryOutput{}, err
	}
	out := ParseAISummaryOutput(content)
	if out.Title == "" && out.Summary == "" {
		return AISummaryOutput{}, fmt.Errorf("AI 未返回有效的标题或概要，已保留原内容")
	}
	return out, nil
}

// CompleteChat 执行一次通用对话，供单条规则试跑复用相同的网络守卫与模型参数透传。
func (c OpenAICompatClient) CompleteChat(ctx context.Context, cfg AIConfig, systemPrompt, userPrompt string, maxTokens int) (string, error) {
	cfg = NormalizeAIConfig(cfg)
	if strings.TrimSpace(cfg.Model) == "" {
		return "", fmt.Errorf("模型名称为空：请先为规则选择或填写模型名称")
	}
	return c.chat(ctx, cfg, []aiChatMessage{{Role: "system", Content: systemPrompt}, {Role: "user", Content: userPrompt}}, maxTokens, false, true)
}

// chat 发一次 chat/completions 请求并返回首条回复正文；所有错误信息都经过密钥脱敏。
func (c OpenAICompatClient) chat(ctx context.Context, cfg AIConfig, messages []aiChatMessage, maxTokens int, creative bool, useModelParams bool) (string, error) {
	endpoint, err := BuildChatCompletionsURL(cfg.BaseURL)
	if err != nil {
		return "", err
	}
	timeout := time.Duration(cfg.TimeoutSec) * time.Second
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	effectiveMaxTokens := maxTokens
	if useModelParams && cfg.MaxOutputTokens > 0 {
		effectiveMaxTokens = cfg.MaxOutputTokens
		if effectiveMaxTokens < maxTokens && maxTokens <= AIModelDefaultMaxOutput {
			effectiveMaxTokens = maxTokens
		}
	}
	payload := aiChatRequest{Model: cfg.Model, Messages: messages, Stream: false, MaxTokens: effectiveMaxTokens}
	if useModelParams && cfg.Temperature != nil {
		t := *cfg.Temperature
		payload.Temperature = &t
	} else if creative {
		t := 0.3
		payload.Temperature = &t
	}
	if useModelParams {
		switch strings.ToLower(strings.TrimSpace(cfg.ReasoningEffort)) {
		case AIReasoningLow, AIReasoningMedium, AIReasoningHigh, AIReasoningXHigh:
			payload.ReasoningEffort = strings.ToLower(strings.TrimSpace(cfg.ReasoningEffort))
		}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("生成 AI 请求体失败: %w", err)
	}
	data, err := c.doGuardedRequest(ctx, cfg, http.MethodPost, endpoint, body)
	if err != nil {
		return "", err
	}

	var parsed aiChatResponse
	if err := json.Unmarshal(data, &parsed); err != nil {
		excerpt := model.TruncateRunes(strings.TrimSpace(RedactAPIKey(string(data), cfg.APIKey)), 160)
		return "", fmt.Errorf("AI 接口返回的不是合法 JSON：%s", excerpt)
	}
	if parsed.Error != nil && strings.TrimSpace(parsed.Error.Message) != "" {
		return "", fmt.Errorf("AI 接口返回错误：%s", RedactAPIKey(strings.TrimSpace(parsed.Error.Message), cfg.APIKey))
	}
	if len(parsed.Choices) == 0 {
		return "", fmt.Errorf("AI 接口未返回任何结果：请确认 BaseURL 是 OpenAI 兼容接口（需支持 /chat/completions）")
	}
	content := strings.TrimSpace(parsed.Choices[0].Message.Content)
	if content == "" {
		content = strings.TrimSpace(parsed.Choices[0].Text)
	}
	return content, nil
}

// doGuardedRequest 是所有 AI 网络请求的唯一出口：请求构造、拨号、代理、重定向、响应上限与脱敏完全共用。
func (c OpenAICompatClient) doGuardedRequest(ctx context.Context, cfg AIConfig, method, endpoint string, body []byte) ([]byte, error) {
	timeout := time.Duration(NormalizeAIConfig(cfg).TimeoutSec) * time.Second
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("AI 接口地址不合法: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	if cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	}
	client := c.HTTPClient
	if client == nil {
		guarded, guardErr := c.newGuardedHTTPClient(endpoint, timeout)
		if guardErr != nil {
			return nil, guardErr
		}
		defer guarded.CloseIdleConnections()
		client = guarded
		if proxyErr := c.checkAIProxyTarget(ctx, endpoint); proxyErr != nil {
			return nil, proxyErr
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			return nil, fmt.Errorf("AI 接口请求已取消")
		}
		if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("AI 接口请求超时（%s）：检查接口地址是否正确、本机模型是否在运行", timeout)
		}
		return nil, fmt.Errorf("AI 接口请求失败：%s", RedactAPIKey(err.Error(), cfg.APIKey))
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, aiMaxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("读取 AI 响应失败：%s", RedactAPIKey(err.Error(), cfg.APIKey))
	}
	if len(data) > aiMaxResponseBytes {
		return nil, fmt.Errorf("AI 响应超过 %d 字节上限，已放弃本次结果", aiMaxResponseBytes)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		excerpt := model.TruncateRunes(strings.TrimSpace(RedactAPIKey(string(data), cfg.APIKey)), 200)
		if excerpt == "" {
			excerpt = http.StatusText(resp.StatusCode)
		}
		return nil, fmt.Errorf("AI 接口返回 HTTP %d：%s%s（密钥已隐藏）", resp.StatusCode, excerpt, aiStatusHint(resp.StatusCode))
	}
	return data, nil
}

// isAILoopbackHost 判断主机名是否为显式允许的本机环回地址（127.0.0.0/8、::1、localhost）。
// 只有这类地址才允许用 http:// 访问，且重定向时不做「禁止回到本机」的限制。
func isAILoopbackHost(host string) bool {
	trimmed := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	trimmed = strings.Trim(trimmed, "[]")
	if trimmed == "" {
		return false
	}
	if trimmed == "localhost" {
		return true
	}
	ip := net.ParseIP(trimmed)
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		return v4[0] == 127
	}
	return ip.Equal(net.IPv6loopback)
}

// resolveHostIPs 解析主机名到 IP 列表：主机本身是 IP 字面量时直接返回，不查 DNS。
func (c OpenAICompatClient) resolveHostIPs(ctx context.Context, host string) ([]net.IP, error) {
	if ip := net.ParseIP(strings.Trim(strings.TrimSpace(host), "[]")); ip != nil {
		return []net.IP{ip}, nil
	}
	if c.lookupHost != nil {
		return c.lookupHost(ctx, host)
	}
	return net.DefaultResolver.LookupIP(ctx, "ip", host)
}

// newGuardedHTTPClient 构造带 SSRF 防护的 AI 请求客户端：
//   - 本机环回目标（Ollama / LM Studio 等本机模型）：按原样放行；
//   - 其它目标：每次 TCP 连接前解析真实 IP，命中内网/本机保留网段即拒绝（防 DNS 重绑定）；
//   - 重定向：最多 3 跳、逐跳重新校验地址、禁止 https→http 降级、禁止从公网跳回本机/内网、
//     跨 Host 重定向一律剥离 Authorization（绝不把 API Key 转发给第三方）。
func (c OpenAICompatClient) newGuardedHTTPClient(endpoint string, timeout time.Duration) (*http.Client, error) {
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Host == "" {
		return nil, fmt.Errorf("AI 接口地址不合法：%s", endpoint)
	}
	initialLoopback := isAILoopbackHost(parsed.Hostname())
	checkRedirect := c.aiRedirectGuard(initialLoopback)
	// 用户配置的代理（如本机 Clash / Surge）本身就是连接目标：它必须被放行，
	// 真实目标域名已在 checkAIProxyTarget 里单独校验过。
	proxyAddr := aiProxyAddress(parsed)
	allowedProxyIPs := c.proxyDialTargets(context.Background(), proxyAddr)

	dialer := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
	// Control 在 TCP 连接建立前拿到「真正要连的 ip:port」，再兜一层内网判定。
	// 本机模型场景下 DialContext 已只放行显式环回地址，这里对应地放行环回 IP。
	dialer.Control = func(network, address string, _ syscall.RawConn) error {
		host, port, splitErr := net.SplitHostPort(address)
		if splitErr != nil {
			return fmt.Errorf("AI 接口实际连接地址无法解析（%s）：已拒绝本次请求", address)
		}
		ip := net.ParseIP(strings.Trim(host, "[]"))
		if ip == nil {
			return fmt.Errorf("AI 接口实际连接地址不是合法 IP（%s）：已拒绝本次请求", address)
		}
		if allowedProxyIPs[net.JoinHostPort(ip.String(), port)] {
			return nil
		}
		if isDeniedAIIP(ip) && !(initialLoopback && ip.IsLoopback()) {
			return fmt.Errorf("AI 接口实际连接地址落在内网/本机保留网段（%s）：已拒绝本次请求", ip)
		}
		return nil
	}
	transport := &http.Transport{
		Proxy:                 aiProxyFromEnvironment,
		DialContext:           c.guardedDialContext(dialer, initialLoopback, proxyAddr),
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          4,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   min(timeout, 10*time.Second),
		ExpectContinueTimeout: time.Second,
	}
	return &http.Client{Timeout: timeout, Transport: transport, CheckRedirect: checkRedirect}, nil
}

// aiProxyAddress 返回当前系统代理的 host:port（未配置代理时为空串）。
func aiProxyAddress(target *url.URL) string {
	proxyURL, err := aiProxyFromEnvironment(&http.Request{URL: target})
	if err != nil || proxyURL == nil {
		return ""
	}
	host := proxyURL.Hostname()
	if host == "" {
		return ""
	}
	port := proxyURL.Port()
	if port == "" {
		if strings.EqualFold(proxyURL.Scheme, "https") {
			port = "443"
		} else {
			port = "80"
		}
	}
	return net.JoinHostPort(host, port)
}

// proxyDialTargets 解析代理地址到可放行的 ip:port 集合（解析失败时返回空集合，不影响主流程）。
func (c OpenAICompatClient) proxyDialTargets(ctx context.Context, proxyAddr string) map[string]bool {
	allowed := make(map[string]bool)
	if proxyAddr == "" {
		return allowed
	}
	host, port, err := net.SplitHostPort(proxyAddr)
	if err != nil {
		return allowed
	}
	// 代理是用户自己配的可信端点：本机/内网代理同样放行，只要连的就是它
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
		allowed[net.JoinHostPort(ip.String(), port)] = true
		return allowed
	}
	resolveCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ips, err := c.resolveHostIPs(resolveCtx, host)
	if err != nil {
		return allowed
	}
	for _, ip := range ips {
		allowed[net.JoinHostPort(ip.String(), port)] = true
	}
	return allowed
}

// guardedDialContext 返回「先本地解析、逐 IP 判内网、再连具体 IP」的拨号函数：
// 连接目标是判定过的 IP 而不是原始域名，彻底断掉「校验时解析到公网、连接时解析到内网」的重绑定窗口。
// allowExplicitLoopback 为 true 时只放行「地址本身就是显式本机环回」的连接（本机模型），
// 域名解析到环回仍会被拒绝——这堵住了「本机服务端重定向到公网域名、域名解析回本机」的绕过。
// proxyAddr 非空且本次连接目标正是它时直接放行：连的是用户配置的代理本身，目标域名已单独校验。
func (c OpenAICompatClient) guardedDialContext(dialer *net.Dialer, allowExplicitLoopback bool, proxyAddr string) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		if proxyAddr != "" && strings.EqualFold(address, proxyAddr) {
			return dialer.DialContext(ctx, network, address)
		}
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, fmt.Errorf("AI 接口连接地址不合法：%s", address)
		}
		ips, err := c.resolveHostIPs(ctx, host)
		if err != nil {
			return nil, fmt.Errorf("AI 接口域名解析失败（%s）：%w", host, err)
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("AI 接口域名解析结果为空（%s）", host)
		}
		literalLoopback := allowExplicitLoopback && isAILoopbackHost(host)
		var lastErr error
		for _, ip := range ips {
			if isDeniedAIIP(ip) && !(literalLoopback && ip.IsLoopback()) {
				return nil, fmt.Errorf("AI 接口域名 %s 解析到内网/本机保留网段（%s）：已拒绝本次请求", host, ip)
			}
			conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		return nil, lastErr
	}
}

// checkAIProxyTarget 在走系统代理时先本地解析目标域名：
// 代理模式下真实连接由代理发起，DialContext 只能看到代理地址，因此必须在这里拦截内网目标。
func (c OpenAICompatClient) checkAIProxyTarget(ctx context.Context, endpoint string) error {
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Host == "" {
		return nil
	}
	host := parsed.Hostname()
	if isAILoopbackHost(host) {
		return nil
	}
	proxyURL, err := aiProxyFromEnvironment(&http.Request{URL: parsed})
	if err != nil {
		return fmt.Errorf("读取系统代理配置失败：%v", err)
	}
	if proxyURL == nil {
		return nil
	}
	ips, err := c.resolveHostIPs(ctx, host)
	if err != nil {
		return fmt.Errorf("AI 接口域名解析失败（%s）：%w", host, err)
	}
	for _, ip := range ips {
		if isDeniedAIIP(ip) {
			return fmt.Errorf("AI 接口经代理访问时域名 %s 解析到内网/本机保留网段（%s）：已拒绝本次请求", host, ip)
		}
	}
	return nil
}

// aiRedirectGuard 生成重定向守卫：每一跳都必须重新校验地址与代理本地 DNS 预检，且绝不向跨 Host 目标转发 API Key。
func (c OpenAICompatClient) aiRedirectGuard(initialLoopback bool) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) > aiMaxRedirects {
			return fmt.Errorf("AI 接口重定向超过 %d 跳，已中止本次请求", aiMaxRedirects)
		}
		if len(via) == 0 {
			return nil
		}
		prev := via[len(via)-1]
		if strings.EqualFold(prev.URL.Scheme, "https") && strings.EqualFold(req.URL.Scheme, "http") {
			return fmt.Errorf("AI 接口重定向试图从 https 降级到 http（%s）：已中止本次请求", req.URL.Host)
		}
		if _, err := ValidateAIBaseURL(req.URL.String()); err != nil {
			return fmt.Errorf("AI 接口重定向地址不合法：%v", err)
		}
		if !initialLoopback && isAILoopbackHost(req.URL.Hostname()) {
			return fmt.Errorf("AI 接口重定向指向本机环回地址（%s）：已中止本次请求", req.URL.Host)
		}
		if err := c.checkAIProxyTarget(req.Context(), req.URL.String()); err != nil {
			return err
		}
		if !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
			// 跨 Host 重定向：API Key 绝不跟着跳转走，避免泄露给第三方或重定向目标
			req.Header.Del("Authorization")
		}
		return nil
	}
}

// aiStatusHint 根据状态码补充一句白话排查建议（错误前缀已由调用方拼好）。
func aiStatusHint(status int) string {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return "：密钥无效或没有该模型的权限"
	case status == http.StatusNotFound:
		return "：接口路径不对，BaseURL 一般填到 /v1 这一级"
	case status == http.StatusTooManyRequests:
		return "：请求过于频繁或额度已用尽"
	case status >= 500:
		return "：模型服务端出错，可稍后重试"
	default:
		return ""
	}
}

// PromptRuneBudget 按模型上下文窗口动态决定单个正文输入字段的字符预算（不再硬砍 1200 字）。
func PromptRuneBudget(contextWindow int) int {
	if contextWindow <= 0 {
		contextWindow = AIModelDefaultContext
	}
	budget := contextWindow / 4
	if budget < 3000 {
		budget = 3000
	}
	if budget > 32000 {
		budget = 32000
	}
	return budget
}

// BuildAISummaryUserPrompt 按动态字符预算把帖子/素材事实（含图片 OCR）拼成完整 user 消息。
func BuildAISummaryUserPrompt(in AISummaryInput, maxFieldRunes int) string {
	if maxFieldRunes <= 0 {
		maxFieldRunes = PromptRuneBudget(AIModelDefaultContext)
	}
	limit := func(raw string) string {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return ""
		}
		return model.TruncateRunes(trimmed, maxFieldRunes)
	}
	var b strings.Builder
	platformName := "本地素材"
	if spec, ok := model.PlatformInfo(in.Platform); ok {
		platformName = spec.DisplayName
	} else if strings.TrimSpace(in.Platform) != "" {
		platformName = strings.TrimSpace(in.Platform)
	}
	b.WriteString("来源：" + platformName + "\n")

	author := strings.TrimSpace(in.AuthorName)
	handle := strings.TrimSpace(in.AuthorHandle)
	switch {
	case author != "" && handle != "":
		b.WriteString(fmt.Sprintf("作者：%s（@%s）\n", author, handle))
	case author != "":
		b.WriteString("作者：" + author + "\n")
	case handle != "":
		b.WriteString("作者：@" + handle + "\n")
	}

	if text := limit(in.Text); text != "" {
		b.WriteString("原帖/正文内容：\n" + text + "\n")
	}
	if quoted := limit(in.QuotedText); quoted != "" {
		quotedAuthor := strings.TrimSpace(in.QuotedAuthor)
		if quotedAuthor != "" {
			b.WriteString("引用内容（来自 " + quotedAuthor + "）：\n" + quoted + "\n")
		} else {
			b.WriteString("引用内容：\n" + quoted + "\n")
		}
	}
	if ocr := limit(in.OCRText); ocr != "" {
		b.WriteString("图片 OCR 识别文字：\n" + ocr + "\n")
	}
	if note := limit(in.Note); note != "" {
		b.WriteString("用户备注：\n" + note + "\n")
	}
	if title := strings.TrimSpace(in.CurrentTitle); title != "" {
		b.WriteString("现有标题（仅供参考）：" + model.TruncateRunes(title, 120) + "\n")
	}
	if len(in.Tags) > 0 {
		b.WriteString("标签：" + strings.Join(in.Tags, "、") + "\n")
	}
	b.WriteString("请按 JSON 格式输出 title 与完整的 summary。")
	return b.String()
}

// buildAITitleUserPrompt 把一条帖子的只读事实拼成 user 消息（超长正文按字截断）。
func buildAITitleUserPrompt(in AISummaryInput) string {
	var b strings.Builder
	platformName := "社交媒体"
	if spec, ok := model.PlatformInfo(in.Platform); ok {
		platformName = spec.DisplayName
	}
	b.WriteString("平台：" + platformName + "\n")

	author := strings.TrimSpace(in.AuthorName)
	handle := strings.TrimSpace(in.AuthorHandle)
	switch {
	case author != "" && handle != "":
		b.WriteString(fmt.Sprintf("作者：%s（@%s）\n", author, handle))
	case author != "":
		b.WriteString("作者：" + author + "\n")
	case handle != "":
		b.WriteString("作者：@" + handle + "\n")
	}

	if text := limitAIPromptText(in.Text); text != "" {
		b.WriteString("原帖正文：\n" + text + "\n")
	}
	if quoted := limitAIPromptText(in.QuotedText); quoted != "" {
		quotedAuthor := strings.TrimSpace(in.QuotedAuthor)
		if quotedAuthor != "" {
			b.WriteString("引用内容（来自 " + quotedAuthor + "）：\n" + quoted + "\n")
		} else {
			b.WriteString("引用内容：\n" + quoted + "\n")
		}
	}
	if note := limitAIPromptText(in.Note); note != "" {
		b.WriteString("我的备注：\n" + note + "\n")
	}
	if title := strings.TrimSpace(in.CurrentTitle); title != "" {
		b.WriteString("现有标题（仅供参考，信息量不足就忽略）：" + model.TruncateRunes(title, 120) + "\n")
	}
	if len(in.Tags) > 0 {
		b.WriteString("标签：" + strings.Join(in.Tags, "、") + "\n")
	}
	b.WriteString("请按要求只输出这一条帖子的标题。")
	return b.String()
}

// limitAIPromptText 压缩空白后按字截断单个 prompt 字段，避免把超长正文整段塞给模型。
func limitAIPromptText(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	return model.TruncateRunes(trimmed, aiPromptTextMaxRunes)
}

// aiTitlePrefixPattern 匹配模型偶尔加上的「标题：」「Title:」前缀。
var aiTitlePrefixPattern = regexp.MustCompile(`(?i)^(?:标题|题目|title)\s*[：:]\s*`)

// aiTitleNumberPattern 匹配模型偶尔加上的序号或项目符号前缀（「1. 」「2、」「- 」）。
var aiTitleNumberPattern = regexp.MustCompile(`^(?:\d{1,2}[.、)）]\s*|[-*•·]\s+)`)

// aiTitleDecorations 是标题首尾需要剥掉的引号、书名号与 Markdown 加粗符号。
const aiTitleDecorations = "\"'“”‘’「」『』《》〈〉*`"

// sanitizeAITitle 清洗模型输出：只保留第一行正文、剥掉引号/序号/前后缀、去掉句末标点，
// 并按中英文长度兜底截断。清洗后为空时返回空串，由调用方保留原规则标题。
func sanitizeAITitle(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	// 模型偶尔输出多行或附加解释：只取第一行有内容的文字
	for _, line := range strings.Split(trimmed, "\n") {
		if candidate := strings.TrimSpace(line); candidate != "" {
			trimmed = candidate
			break
		}
	}
	title := strings.TrimSpace(strings.Trim(trimmed, aiTitleDecorations))
	title = aiTitlePrefixPattern.ReplaceAllString(title, "")
	title = aiTitleNumberPattern.ReplaceAllString(title, "")
	title = strings.TrimSpace(strings.Trim(title, aiTitleDecorations))
	title = strings.TrimRight(title, "。.，,；;：:！!？?、…~～ ")
	title = strings.Join(strings.Fields(title), " ")
	if title == "" {
		return ""
	}
	if model.ContainsCJK(title) {
		if runes := []rune(title); len(runes) > aiTitleMaxCJKRunes {
			title = strings.TrimRight(string(runes[:aiTitleMaxCJKRunes]), " ,，。；;") + "…"
		}
		return title
	}
	if words := strings.Fields(title); len(words) > aiTitleMaxWords {
		title = strings.Join(words[:aiTitleMaxWords], " ") + "…"
	}
	return title
}

// sanitizeAISummaryTitle 清洗双产出模式下的精炼标题（放宽到 32 中文字 / 18 英文词，避免被生硬截断）。
func sanitizeAISummaryTitle(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	for _, line := range strings.Split(trimmed, "\n") {
		if candidate := strings.TrimSpace(line); candidate != "" {
			trimmed = candidate
			break
		}
	}
	title := strings.TrimSpace(strings.Trim(trimmed, aiTitleDecorations))
	title = aiTitlePrefixPattern.ReplaceAllString(title, "")
	title = aiTitleNumberPattern.ReplaceAllString(title, "")
	title = strings.TrimSpace(strings.Trim(title, aiTitleDecorations))
	title = strings.TrimRight(title, "。.，,；;：:！!？?、…~～ ")
	title = strings.Join(strings.Fields(title), " ")
	if title == "" {
		return ""
	}
	if model.ContainsCJK(title) {
		if runes := []rune(title); len(runes) > 32 {
			title = strings.TrimRight(string(runes[:32]), " ,，。；;") + "…"
		}
		return title
	}
	if words := strings.Fields(title); len(words) > 18 {
		title = strings.Join(words[:18], " ") + "…"
	}
	return title
}

// ParseAISummaryOutput 解析模型返回的「标题 + 完整概要」：
//  1. 优先剥离 Markdown 代码块并解 JSON（支持 title/summary 与中文键 标题/概要）；
//  2. 若模型未严格按 JSON 返回，则退化为首行作标题、余下非空段落作完整概要，绝不把概要丢掉。
func ParseAISummaryOutput(raw string) AISummaryOutput {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return AISummaryOutput{}
	}
	jsonCandidate := stripMarkdownCodeFence(cleaned)
	if start := strings.Index(jsonCandidate, "{"); start >= 0 {
		if end := strings.LastIndex(jsonCandidate, "}"); end > start {
			var parsed struct {
				Title     string `json:"title"`
				Summary   string `json:"summary"`
				TitleCN   string `json:"标题"`
				SummaryCN string `json:"概要"`
				Abstract  string `json:"摘要"`
			}
			if err := json.Unmarshal([]byte(jsonCandidate[start:end+1]), &parsed); err == nil {
				t := strings.TrimSpace(parsed.Title)
				if t == "" {
					t = strings.TrimSpace(parsed.TitleCN)
				}
				s := strings.TrimSpace(parsed.Summary)
				if s == "" {
					s = strings.TrimSpace(parsed.SummaryCN)
				}
				if s == "" {
					s = strings.TrimSpace(parsed.Abstract)
				}
				if t != "" || s != "" {
					return AISummaryOutput{
						Title:   sanitizeAISummaryTitle(t),
						Summary: sanitizeAISummaryBody(s),
					}
				}
			}
		}
	}

	// 非 JSON 兜底：首行作标题，剩余所有行合并为完整概要
	lines := strings.Split(cleaned, "\n")
	var firstLine string
	var rest []string
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" {
			if len(rest) > 0 && rest[len(rest)-1] != "" {
				rest = append(rest, "")
			}
			continue
		}
		if firstLine == "" {
			firstLine = t
			continue
		}
		rest = append(rest, t)
	}
	summary := strings.TrimSpace(strings.Join(rest, "\n"))
	summary = strings.TrimPrefix(summary, "概要：")
	summary = strings.TrimPrefix(summary, "概要:")
	summary = strings.TrimPrefix(summary, "摘要：")
	summary = strings.TrimPrefix(summary, "摘要:")
	return AISummaryOutput{
		Title:   sanitizeAISummaryTitle(firstLine),
		Summary: sanitizeAISummaryBody(summary),
	}
}

func stripMarkdownCodeFence(s string) string {
	trimmed := strings.TrimSpace(s)
	if !strings.HasPrefix(trimmed, "```") {
		return trimmed
	}
	if nl := strings.Index(trimmed, "\n"); nl >= 0 {
		trimmed = trimmed[nl+1:]
	}
	trimmed = strings.TrimSpace(trimmed)
	trimmed = strings.TrimSuffix(trimmed, "```")
	return strings.TrimSpace(trimmed)
}

func sanitizeAISummaryBody(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	return model.TruncateRunes(trimmed, 1200)
}
