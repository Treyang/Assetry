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

type AIClient interface {
	TestConnection(ctx context.Context, cfg AIConfig) (string, error)
	SummarizeTitle(ctx context.Context, cfg AIConfig, in AISummaryInput) (string, error)
}

type AISummaryOutput struct {
	Title   string
	Summary string
}

type AITitleSummaryClient interface {
	SummarizeTitleAndSummary(ctx context.Context, cfg AIConfig, in AISummaryInput) (AISummaryOutput, error)
}

type AIChatCompleter interface {
	CompleteChat(ctx context.Context, cfg AIConfig, systemPrompt, userPrompt string, maxTokens int) (string, error)
}

// OpenAICompatClient 实现纯 Go OpenAI 兼容客户端，内置 SSRF 守卫与密钥脱敏。
type OpenAICompatClient struct {
	HTTPClient *http.Client
	lookupHost func(ctx context.Context, host string) ([]net.IP, error)
}

const (
	aiMaxRedirects       = 3
	aiMaxResponseBytes   = 1 << 20
	aiPromptTextMaxRunes = 1200
	aiTitleMaxCJKRunes   = 24
	aiTitleMaxWords      = 14
)

var aiProxyFromEnvironment = http.ProxyFromEnvironment

type aiChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type aiChatRequest struct {
	Model           string          `json:"model"`
	Messages        []aiChatMessage `json:"messages"`
	Temperature     *float64        `json:"temperature,omitempty"`
	Stream          bool            `json:"stream"`
	MaxTokens       int             `json:"max_tokens,omitempty"`
	ReasoningEffort string          `json:"reasoning_effort,omitempty"`
}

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

const (
	aiTitleSystemPrompt = `你是资深内容编辑，专门为收藏下来的社交媒体帖子拟一个信息量高的标题。
要求：
1. 只输出标题本身：一行文字，不要解释、不要前缀后缀、不要 Markdown、不要用引号包裹；
2. 中文标题 12~20 个字；原文是纯英文时用 6~10 个英文单词；
3. 写清这条帖子具体在讲什么（对象 + 关键结论或方法），不要出现「分享」「关于」「一条帖子」这类空话；
4. 不要使用序号、书名号、表情符号或句末标点。`

	aiTitleAndSummarySystemPrompt = `你是资深内容编辑与知识研究员，专门为收藏下来的社交媒体帖子与本地素材提炼高信息密度标题和完整概要。
请严格只输出一个合法的 JSON 对象，不要包含 Markdown 代码块、额外寒暄或前后说明，字段如下：
{
  "title": "15~30字的精炼中文标题（原文为纯英文时用 8~14 个英文词），写清核心对象与关键结论，不要引号、序号、表情符号或句末标点",
  "summary": "100~300字的完整中文概要（原文为纯英文时可用英文），讲清背景/主题、核心观点或方法、关键事实/数据与可执行启发；内容较多时用 2~4 条简洁要点分段输出，不要只重复标题"
}
注意：如果提供了图片 OCR 识字内容或引用内容，务必综合吸收进概要，不要遗漏核心信息。`

	aiTestConnectionPrompt = "这是一次连通性测试，请只回复四个字：连接正常。"
)

func (c OpenAICompatClient) TestConnection(ctx context.Context, cfg AIConfig) (string, error) {
	cfg = NormalizeAIConfig(cfg)
	if cfg.Model == "" {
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

func (c OpenAICompatClient) SummarizeTitle(ctx context.Context, cfg AIConfig, in AISummaryInput) (string, error) {
	cfg = NormalizeAIConfig(cfg)
	if cfg.Model == "" {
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

func (c OpenAICompatClient) SummarizeTitleAndSummary(ctx context.Context, cfg AIConfig, in AISummaryInput) (AISummaryOutput, error) {
	cfg = NormalizeAIConfig(cfg)
	if cfg.Model == "" {
		return AISummaryOutput{}, fmt.Errorf("模型名称为空：请先选择或填写模型名后再生成标题与概要")
	}
	content, err := c.chat(ctx, cfg, []aiChatMessage{
		{Role: "system", Content: aiTitleAndSummarySystemPrompt},
		{Role: "user", Content: BuildAISummaryUserPrompt(in, PromptRuneBudget(cfg.ContextWindow))},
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

func (c OpenAICompatClient) CompleteChat(ctx context.Context, cfg AIConfig, systemPrompt, userPrompt string, maxTokens int) (string, error) {
	cfg = NormalizeAIConfig(cfg)
	if cfg.Model == "" {
		return "", fmt.Errorf("模型名称为空：请先为规则选择或填写模型名称")
	}
	return c.chat(ctx, cfg, []aiChatMessage{{Role: "system", Content: systemPrompt}, {Role: "user", Content: userPrompt}}, maxTokens, false, true)
}

func (c OpenAICompatClient) chat(ctx context.Context, cfg AIConfig, messages []aiChatMessage, maxTokens int, creative, useModelParams bool) (string, error) {
	endpoint, err := BuildChatCompletionsURL(cfg.BaseURL)
	if err != nil {
		return "", err
	}
	effectiveMax := maxTokens
	if useModelParams && cfg.MaxOutputTokens > 0 {
		effectiveMax = cfg.MaxOutputTokens
		if effectiveMax < maxTokens && maxTokens <= AIModelDefaultMaxOutput {
			effectiveMax = maxTokens
		}
	}
	payload := aiChatRequest{Model: cfg.Model, Messages: messages, MaxTokens: effectiveMax}
	if useModelParams && cfg.Temperature != nil {
		t := *cfg.Temperature
		payload.Temperature = &t
	} else if creative {
		t := 0.3
		payload.Temperature = &t
	}
	if useModelParams {
		switch effort := strings.ToLower(strings.TrimSpace(cfg.ReasoningEffort)); effort {
		case AIReasoningLow, AIReasoningMedium, AIReasoningHigh, AIReasoningXHigh:
			payload.ReasoningEffort = effort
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
		return "", fmt.Errorf("AI 接口返回的不是合法 JSON：%s", model.TruncateRunes(strings.TrimSpace(RedactAPIKey(string(data), cfg.APIKey)), 160))
	}
	if parsed.Error != nil && strings.TrimSpace(parsed.Error.Message) != "" {
		return "", fmt.Errorf("AI 接口返回错误：%s", RedactAPIKey(strings.TrimSpace(parsed.Error.Message), cfg.APIKey))
	}
	if len(parsed.Choices) == 0 {
		return "", fmt.Errorf("AI 接口未返回任何结果：请确认 BaseURL 是 OpenAI 兼容接口（需支持 /chat/completions）")
	}
	if content := strings.TrimSpace(parsed.Choices[0].Message.Content); content != "" {
		return content, nil
	}
	return strings.TrimSpace(parsed.Choices[0].Text), nil
}

func (c OpenAICompatClient) doGuardedRequest(ctx context.Context, cfg AIConfig, method, endpoint string, body []byte) ([]byte, error) {
	return c.doGuardedRequestWithLimit(ctx, cfg, method, endpoint, body, aiMaxResponseBytes)
}

// doGuardedRequestWithLimit 是统一守卫请求：SSRF 防护、密钥脱敏与可配置的响应体积上限（嵌入向量批量响应可放宽）。
func (c OpenAICompatClient) doGuardedRequestWithLimit(ctx context.Context, cfg AIConfig, method, endpoint string, body []byte, maxBytes int) ([]byte, error) {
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
		guarded, err := c.newGuardedHTTPClient(endpoint, timeout)
		if err != nil {
			return nil, err
		}
		defer guarded.CloseIdleConnections()
		client = guarded
		if err := c.checkAIProxyTarget(ctx, endpoint); err != nil {
			return nil, err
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
	if maxBytes <= 0 {
		maxBytes = aiMaxResponseBytes
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(maxBytes)+1))
	if err != nil {
		return nil, fmt.Errorf("读取 AI 响应失败：%s", RedactAPIKey(err.Error(), cfg.APIKey))
	}
	if len(data) > maxBytes {
		return nil, fmt.Errorf("AI 响应超过 %d 字节上限，已放弃本次结果", maxBytes)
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

func isAILoopbackHost(host string) bool {
	trimmed := strings.Trim(strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), ".")), "[]")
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

func (c OpenAICompatClient) resolveHostIPs(ctx context.Context, host string) ([]net.IP, error) {
	if ip := net.ParseIP(strings.Trim(strings.TrimSpace(host), "[]")); ip != nil {
		return []net.IP{ip}, nil
	}
	if c.lookupHost != nil {
		return c.lookupHost(ctx, host)
	}
	return net.DefaultResolver.LookupIP(ctx, "ip", host)
}

func (c OpenAICompatClient) newGuardedHTTPClient(endpoint string, timeout time.Duration) (*http.Client, error) {
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Host == "" {
		return nil, fmt.Errorf("AI 接口地址不合法：%s", endpoint)
	}
	initialLoopback := isAILoopbackHost(parsed.Hostname())
	proxyAddr := aiProxyAddress(parsed)
	allowedProxyIPs := c.proxyDialTargets(context.Background(), proxyAddr)

	dialer := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
	dialer.Control = func(_, address string, _ syscall.RawConn) error {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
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
	return &http.Client{Timeout: timeout, Transport: transport, CheckRedirect: c.aiRedirectGuard(initialLoopback)}, nil
}

func aiProxyAddress(target *url.URL) string {
	proxyURL, err := aiProxyFromEnvironment(&http.Request{URL: target})
	if err != nil || proxyURL == nil || proxyURL.Hostname() == "" {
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
	return net.JoinHostPort(proxyURL.Hostname(), port)
}

func (c OpenAICompatClient) proxyDialTargets(ctx context.Context, proxyAddr string) map[string]bool {
	allowed := make(map[string]bool)
	host, port, err := net.SplitHostPort(proxyAddr)
	if proxyAddr == "" || err != nil {
		return allowed
	}
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
		allowed[net.JoinHostPort(ip.String(), port)] = true
		return allowed
	}
	resolveCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if ips, err := c.resolveHostIPs(resolveCtx, host); err == nil {
		for _, ip := range ips {
			allowed[net.JoinHostPort(ip.String(), port)] = true
		}
	}
	return allowed
}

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

func (c OpenAICompatClient) checkAIProxyTarget(ctx context.Context, endpoint string) error {
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Host == "" || isAILoopbackHost(parsed.Hostname()) {
		return nil
	}
	proxyURL, err := aiProxyFromEnvironment(&http.Request{URL: parsed})
	if err != nil {
		return fmt.Errorf("读取系统代理配置失败：%v", err)
	}
	if proxyURL == nil {
		return nil
	}
	host := parsed.Hostname()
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
			req.Header.Del("Authorization")
		}
		return nil
	}
}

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

// PromptRuneBudget 按模型上下文窗口动态决定单个正文输入字段的字符预算。
func PromptRuneBudget(contextWindow int) int {
	if contextWindow <= 0 {
		contextWindow = AIModelDefaultContext
	}
	return clampInt(contextWindow/4, 3000, 32000)
}

func writePromptFacts(b *strings.Builder, in AISummaryInput, maxRunes int, includeOCR bool, textLabel, noteLabel, titleLabel string) {
	limit := func(raw string) string {
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			return model.TruncateRunes(trimmed, maxRunes)
		}
		return ""
	}
	author, handle := strings.TrimSpace(in.AuthorName), strings.TrimSpace(in.AuthorHandle)
	switch {
	case author != "" && handle != "":
		fmt.Fprintf(b, "作者：%s（@%s）\n", author, handle)
	case author != "":
		b.WriteString("作者：" + author + "\n")
	case handle != "":
		b.WriteString("作者：@" + handle + "\n")
	}
	if text := limit(in.Text); text != "" {
		b.WriteString(textLabel + "\n" + text + "\n")
	}
	if quoted := limit(in.QuotedText); quoted != "" {
		if qa := strings.TrimSpace(in.QuotedAuthor); qa != "" {
			b.WriteString("引用内容（来自 " + qa + "）：\n" + quoted + "\n")
		} else {
			b.WriteString("引用内容：\n" + quoted + "\n")
		}
	}
	if includeOCR {
		if ocr := limit(in.OCRText); ocr != "" {
			b.WriteString("图片 OCR 识别文字：\n" + ocr + "\n")
		}
	}
	if note := limit(in.Note); note != "" {
		b.WriteString(noteLabel + "\n" + note + "\n")
	}
	if title := strings.TrimSpace(in.CurrentTitle); title != "" {
		b.WriteString(titleLabel + model.TruncateRunes(title, 120) + "\n")
	}
	if len(in.Tags) > 0 {
		b.WriteString("标签：" + strings.Join(in.Tags, "、") + "\n")
	}
}

// BuildAISummaryUserPrompt 按动态字符预算拼装「标题 + 概要」user 消息。
func BuildAISummaryUserPrompt(in AISummaryInput, maxFieldRunes int) string {
	if maxFieldRunes <= 0 {
		maxFieldRunes = PromptRuneBudget(AIModelDefaultContext)
	}
	var b strings.Builder
	platformName := "本地素材"
	if spec, ok := model.PlatformInfo(in.Platform); ok {
		platformName = spec.DisplayName
	} else if p := strings.TrimSpace(in.Platform); p != "" {
		platformName = p
	}
	b.WriteString("来源：" + platformName + "\n")
	writePromptFacts(&b, in, maxFieldRunes, true, "原帖/正文内容：", "用户备注：", "现有标题（仅供参考）：")
	b.WriteString("请按 JSON 格式输出 title 与完整的 summary。")
	return b.String()
}

func buildAITitleUserPrompt(in AISummaryInput) string {
	var b strings.Builder
	platformName := "社交媒体"
	if spec, ok := model.PlatformInfo(in.Platform); ok {
		platformName = spec.DisplayName
	}
	b.WriteString("平台：" + platformName + "\n")
	writePromptFacts(&b, in, aiPromptTextMaxRunes, false, "原帖正文：", "我的备注：", "现有标题（仅供参考，信息量不足就忽略）：")
	b.WriteString("请按要求只输出这一条帖子的标题。")
	return b.String()
}

var (
	aiTitlePrefixPattern = regexp.MustCompile(`(?i)^(?:标题|题目|title)\s*[：:]\s*`)
	aiTitleNumberPattern = regexp.MustCompile(`^(?:\d{1,2}[.、)）]\s*|[-*•·]\s+)`)
)

const aiTitleDecorations = "\"'“”‘’「」『』《》〈〉*`"

func sanitizeAITitleWithLimit(raw string, maxCJK, maxWords int) string {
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
		if runes := []rune(title); len(runes) > maxCJK {
			return strings.TrimRight(string(runes[:maxCJK]), " ,，。；;") + "…"
		}
		return title
	}
	if words := strings.Fields(title); len(words) > maxWords {
		return strings.Join(words[:maxWords], " ") + "…"
	}
	return title
}

func sanitizeAITitle(raw string) string {
	return sanitizeAITitleWithLimit(raw, aiTitleMaxCJKRunes, aiTitleMaxWords)
}

func sanitizeAISummaryTitle(raw string) string { return sanitizeAITitleWithLimit(raw, 32, 18) }

// ParseAISummaryOutput 解析模型返回的「标题 + 完整概要」（支持 JSON 与纯文本退化）。
func ParseAISummaryOutput(raw string) AISummaryOutput {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return AISummaryOutput{}
	}
	jsonCandidate := stripMarkdownCodeFence(cleaned)
	if start, end := strings.Index(jsonCandidate, "{"), strings.LastIndex(jsonCandidate, "}"); start >= 0 && end > start {
		var parsed struct {
			Title     string `json:"title"`
			Summary   string `json:"summary"`
			TitleCN   string `json:"标题"`
			SummaryCN string `json:"概要"`
			Abstract  string `json:"摘要"`
		}
		if err := json.Unmarshal([]byte(jsonCandidate[start:end+1]), &parsed); err == nil {
			t := firstNonEmpty(parsed.Title, parsed.TitleCN)
			s := firstNonEmpty(parsed.Summary, parsed.SummaryCN, parsed.Abstract)
			if t != "" || s != "" {
				return AISummaryOutput{Title: sanitizeAISummaryTitle(t), Summary: sanitizeAISummaryBody(s)}
			}
		}
	}
	var firstLine string
	var rest []string
	for _, line := range strings.Split(cleaned, "\n") {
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
	for _, pfx := range []string{"概要：", "概要:", "摘要：", "摘要:"} {
		summary = strings.TrimPrefix(summary, pfx)
	}
	return AISummaryOutput{Title: sanitizeAISummaryTitle(firstLine), Summary: sanitizeAISummaryBody(summary)}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func stripMarkdownCodeFence(s string) string {
	trimmed := strings.TrimSpace(s)
	if !strings.HasPrefix(trimmed, "```") {
		return trimmed
	}
	if nl := strings.Index(trimmed, "\n"); nl >= 0 {
		trimmed = trimmed[nl+1:]
	}
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(trimmed), "```"))
}

func sanitizeAISummaryBody(raw string) string {
	if trimmed := strings.TrimSpace(raw); trimmed != "" {
		return model.TruncateRunes(trimmed, 1200)
	}
	return ""
}
