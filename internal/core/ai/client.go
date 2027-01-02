package ai

import (
	"assetry/internal/core/model"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
)

type AIClient interface {
	TestConnection(ctx context.Context, cfg AIConfig) (string, error)
	SummarizeTitle(ctx context.Context, cfg AIConfig, in AISummaryInput) (string, error)
}
type AISummaryOutput struct{ Title, Summary string }
type AITitleSummaryClient interface {
	SummarizeTitleAndSummary(ctx context.Context, cfg AIConfig, in AISummaryInput) (AISummaryOutput, error)
}
type AIChatCompleter interface {
	CompleteChat(ctx context.Context, cfg AIConfig, systemPrompt, userPrompt string, maxTokens int) (string, error)
}
type OpenAICompatClient struct {
	HTTPClient *http.Client
	lookupHost func(ctx context.Context, host string) ([]net.IP, error)
}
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
type aiAPIError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
}
type aiEmbeddingRequest struct {
	Model string `json:"model"`
	Input string `json:"input"`
}
type aiAnthropicRequest struct {
	Model       string          `json:"model"`
	MaxTokens   int             `json:"max_tokens"`
	System      string          `json:"system,omitempty"`
	Messages    []aiChatMessage `json:"messages"`
	Temperature *float64        `json:"temperature,omitempty"`
}
type aiHTTPStatusError struct {
	statusCode int
	body       string
	message    string
}

func (e *aiHTTPStatusError) Error() string { return e.message }
func isHTTPFallbackStatus(err error) bool {
	var se *aiHTTPStatusError
	return errors.As(err, &se) && (se.statusCode == http.StatusNotFound || se.statusCode == http.StatusMethodNotAllowed)
}
func looksLikeAnthropicAuthError(err error) bool {
	var se *aiHTTPStatusError
	if !errors.As(err, &se) {
		return false
	}
	low := strings.ToLower(se.body)
	return strings.Contains(low, "x-api-key") || strings.Contains(low, "anthropic-version")
}

const (
	aiAnthropicVersion            = "2023-06-01"
	aiMaxRedirects                = 3
	aiMaxResponseBytes            = 1 << 20
	aiMaxEmbeddingResponseBytes   = 4 << 20
	aiPromptTextMaxRunes          = 1200
	aiTitleMaxCJKRunes            = 24
	aiTitleMaxWords               = 14
	aiTitleDecorations            = "\"'“”‘’「」『』《》〈〉*`"
	aiTitleSystemPrompt           = "你是资深内容编辑，专门为收藏下来的社交媒体帖子拟一个信息量高的标题。\n要求：\n1. 只输出标题本身：一行文字，不要解释、不要前缀后缀、不要 Markdown、不要用引号包裹；\n2. 中文标题 12~20 个字；原文是纯英文时用 6~10 个英文单词；\n3. 写清这条帖子具体在讲什么（对象 + 关键结论或方法），不要出现「分享」「关于」「一条帖子」这类空话；\n4. 不要使用序号、书名号、表情符号或句末标点。"
	aiTitleAndSummarySystemPrompt = "你是资深内容编辑，专门把用户收藏的内容提炼为高信息密度的标题与完整概要。\n请严格只输出一个 JSON 对象，不要 Markdown 代码块、不要额外说明：\n{\"title\":\"...\",\"summary\":\"...\"}\n要求：\n1. title：12~28 个中文字符（纯英文则 6~14 个词），写清核心主题与结论，不带序号、书名号、引号或句末标点；\n2. summary：完整、忠实、高信息密度的中文概要，保留关键论点、具体步骤、数据、人名/产品名与结论，不要强行压缩成一两句话，也不要照抄寒暄或无关噪音；信息丰富时可用短段落或要点呈现，最长约 800 字。"
	aiTestConnectionPrompt        = "请只回复 OK。"
)

var (
	aiProxyFromEnvironment = http.ProxyFromEnvironment
	aiTitlePrefixPattern   = regexp.MustCompile(`(?i)^(?:标题|题目|title)\s*[：:]\s*`)
	aiTitleNumberPattern   = regexp.MustCompile(`^(?:\d{1,2}[.、)）]\s*|[-*•·]\s+)`)
	aiThinkBlockPattern    = regexp.MustCompile(`(?is)<think\b[^>]*>.*?</think\b[^>]*>|<think\b[^>]*>.*$|</think\b[^>]*>`)
)

func (c OpenAICompatClient) TestConnection(ctx context.Context, cfg AIConfig) (string, error) {
	if cfg = NormalizeAIConfig(cfg); cfg.Model == "" {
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
	if cfg = NormalizeAIConfig(cfg); cfg.Model == "" {
		return "", fmt.Errorf("模型名称为空：请填写模型名后再生成标题")
	}
	content, err := c.chat(ctx, cfg, []aiChatMessage{{Role: "system", Content: aiTitleSystemPrompt}, {Role: "user", Content: buildAIPrompt(in, aiPromptTextMaxRunes, false)}}, 200, true, false)
	if err != nil {
		return "", err
	}
	if title := sanitizeAITitle(content); title != "" {
		return title, nil
	}
	return "", fmt.Errorf("AI 返回了空标题，已保留原规则标题")
}
func (c OpenAICompatClient) SummarizeTitleAndSummary(ctx context.Context, cfg AIConfig, in AISummaryInput) (AISummaryOutput, error) {
	if cfg = NormalizeAIConfig(cfg); cfg.Model == "" {
		return AISummaryOutput{}, fmt.Errorf("模型名称为空：请先选择或填写模型名后再生成标题与概要")
	}
	content, err := c.chat(ctx, cfg, []aiChatMessage{{Role: "system", Content: aiTitleAndSummarySystemPrompt}, {Role: "user", Content: BuildAISummaryUserPrompt(in, PromptRuneBudget(cfg.ContextWindow))}}, AIModelDefaultMaxOutput, true, true)
	if err != nil {
		return AISummaryOutput{}, err
	}
	if out := ParseAISummaryOutput(content); out.Title != "" || out.Summary != "" {
		return out, nil
	}
	return AISummaryOutput{}, fmt.Errorf("AI 未返回有效的标题或概要，已保留原内容")
}
func (c OpenAICompatClient) CompleteChat(ctx context.Context, cfg AIConfig, systemPrompt, userPrompt string, maxTokens int) (string, error) {
	if cfg = NormalizeAIConfig(cfg); cfg.Model == "" {
		return "", fmt.Errorf("模型名称为空：请先填写默认模型名称")
	}
	return c.chat(ctx, cfg, []aiChatMessage{{Role: "system", Content: systemPrompt}, {Role: "user", Content: userPrompt}}, maxTokens, false, true)
}
func (c OpenAICompatClient) doJSON(ctx context.Context, cfg AIConfig, method, endpoint string, reqBody any, maxBytes int, reqLabel, respLabel string, anthropic bool, dst any) error {
	var body []byte
	if reqBody != nil {
		var err error
		if body, err = json.Marshal(reqBody); err != nil {
			return fmt.Errorf("生成%s请求体失败: %w", reqLabel, err)
		}
	}
	data, err := c.doGuardedRequestWithLimit(ctx, cfg, method, endpoint, body, maxBytes, anthropic)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return fmt.Errorf("%s接口返回的不是合法 JSON：%s", respLabel, model.TruncateRunes(strings.TrimSpace(RedactAPIKey(string(data), cfg.APIKey)), 160))
	}
	return nil
}
func (c OpenAICompatClient) chat(ctx context.Context, cfg AIConfig, messages []aiChatMessage, maxTokens int, creative, useModelParams bool) (string, error) {
	effectiveMax := maxTokens
	if useModelParams && cfg.MaxOutputTokens > 0 {
		effectiveMax = cfg.MaxOutputTokens
		if effectiveMax < maxTokens && maxTokens <= AIModelDefaultMaxOutput {
			effectiveMax = maxTokens
		}
	}
	if isAnthropicConfig(cfg) {
		return c.chatAnthropic(ctx, cfg, messages, effectiveMax, creative, useModelParams)
	}
	endpoints, err := candidateChatURLs(cfg.BaseURL)
	if err != nil {
		return "", err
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
		switch e := strings.ToLower(strings.TrimSpace(cfg.ReasoningEffort)); e {
		case AIReasoningLow, AIReasoningMedium, AIReasoningHigh, AIReasoningXHigh:
			payload.ReasoningEffort = e
		}
	}
	var lastErr error
	for i, endpoint := range endpoints {
		var parsed struct {
			Choices []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
				Text string `json:"text"`
			} `json:"choices"`
			Error *aiAPIError `json:"error"`
		}
		err := c.doJSON(ctx, cfg, http.MethodPost, endpoint, payload, aiMaxResponseBytes, " AI ", "AI ", false, &parsed)
		if err != nil {
			lastErr = err
			if i+1 < len(endpoints) && isHTTPFallbackStatus(err) {
				continue
			}
			if looksLikeAnthropicAuthError(err) {
				if text, aErr := c.chatAnthropic(ctx, cfg, messages, effectiveMax, creative, useModelParams); aErr == nil {
					return text, nil
				}
			}
			return "", err
		}
		if parsed.Error != nil && strings.TrimSpace(parsed.Error.Message) != "" {
			return "", fmt.Errorf("AI 接口返回错误：%s", RedactAPIKey(strings.TrimSpace(parsed.Error.Message), cfg.APIKey))
		}
		if len(parsed.Choices) == 0 {
			return "", fmt.Errorf("AI 接口未返回任何结果：请确认 BaseURL 是兼容的对话接口")
		}
		return firstNonEmpty(parsed.Choices[0].Message.Content, parsed.Choices[0].Text), nil
	}
	return "", lastErr
}
func (c OpenAICompatClient) chatAnthropic(ctx context.Context, cfg AIConfig, messages []aiChatMessage, effectiveMax int, creative, useModelParams bool) (string, error) {
	endpoints, err := buildAnthropicEndpointURLs(cfg.BaseURL, "/messages")
	if err != nil {
		return "", err
	}
	if effectiveMax <= 0 {
		effectiveMax = AIModelDefaultMaxOutput
	}
	var sysParts []string
	convo := make([]aiChatMessage, 0, len(messages))
	for _, m := range messages {
		if strings.EqualFold(strings.TrimSpace(m.Role), "system") {
			if t := strings.TrimSpace(m.Content); t != "" {
				sysParts = append(sysParts, t)
			}
		} else {
			convo = append(convo, m)
		}
	}
	if len(convo) == 0 {
		convo = []aiChatMessage{{Role: "user", Content: aiTestConnectionPrompt}}
	}
	payload := aiAnthropicRequest{
		Model:     cfg.Model,
		MaxTokens: effectiveMax,
		System:    strings.Join(sysParts, "\n\n"),
		Messages:  convo,
	}
	if useModelParams && cfg.Temperature != nil {
		t := max(0.0, min(1.0, *cfg.Temperature))
		payload.Temperature = &t
	} else if creative {
		t := 0.3
		payload.Temperature = &t
	}
	var lastErr error
	for i, endpoint := range endpoints {
		var parsed struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			Error *aiAPIError `json:"error"`
		}
		err := c.doJSON(ctx, cfg, http.MethodPost, endpoint, payload, aiMaxResponseBytes, " AI ", "AI ", true, &parsed)
		if err != nil {
			lastErr = err
			if i+1 < len(endpoints) && isHTTPFallbackStatus(err) {
				continue
			}
			return "", err
		}
		if parsed.Error != nil && strings.TrimSpace(parsed.Error.Message) != "" {
			return "", fmt.Errorf("AI 接口返回错误：%s", RedactAPIKey(strings.TrimSpace(parsed.Error.Message), cfg.APIKey))
		}
		parts := make([]string, 0, len(parsed.Content))
		for _, block := range parsed.Content {
			if (block.Type == "" || block.Type == "text") && strings.TrimSpace(block.Text) != "" {
				parts = append(parts, block.Text)
			}
		}
		if len(parts) == 0 {
			return "", fmt.Errorf("AI 接口未返回任何文本内容：请确认 Anthropic 接口与模型名是否正确")
		}
		return strings.TrimSpace(strings.Join(parts, "\n")), nil
	}
	return "", lastErr
}
func (c OpenAICompatClient) listModelsFromEndpoints(ctx context.Context, cfg AIConfig, endpoints []string, anthropic bool) ([]string, error) {
	var lastErr error
	for i, endpoint := range endpoints {
		var raw struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
			Models []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"models"`
		}
		err := c.doJSON(ctx, cfg, http.MethodGet, endpoint, nil, aiMaxResponseBytes, "", "模型列表", anthropic, &raw)
		if err != nil {
			lastErr = err
			if i+1 < len(endpoints) && isHTTPFallbackStatus(err) {
				continue
			}
			return nil, err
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
	return nil, lastErr
}
func (c OpenAICompatClient) ListModels(ctx context.Context, cfg AIConfig) ([]string, error) {
	cfg = NormalizeAIConfig(cfg)
	if isAnthropicConfig(cfg) {
		endpoints, err := buildAnthropicEndpointURLs(cfg.BaseURL, "/models")
		if err != nil {
			return nil, err
		}
		return c.listModelsFromEndpoints(ctx, cfg, endpoints, true)
	}
	endpoints, err := candidateModelsURLs(cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	models, err := c.listModelsFromEndpoints(ctx, cfg, endpoints, false)
	if err != nil && looksLikeAnthropicAuthError(err) {
		if aEndpoints, aErr := buildAnthropicEndpointURLs(cfg.BaseURL, "/models"); aErr == nil {
			if aModels, mErr := c.listModelsFromEndpoints(ctx, cfg, aEndpoints, true); mErr == nil {
				return aModels, nil
			}
		}
	}
	return models, err
}
func (c OpenAICompatClient) CreateEmbedding(ctx context.Context, cfg AIConfig, input string) ([]float32, error) {
	if cfg = NormalizeAIConfig(cfg); cfg.Model == "" {
		return nil, fmt.Errorf("嵌入模型名称为空：请先在设置里为「语义嵌入」选择或填写模型名（如 bge-m3 或 qwen3-embedding）")
	}
	text := strings.TrimSpace(input)
	if text == "" {
		return nil, fmt.Errorf("没有可嵌入的文本：内容为空，已跳过本次嵌入")
	}
	endpoints, err := candidateEmbeddingsURLs(cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Data []struct {
			Embedding []float32 `json:"embedding"`
			Index     int       `json:"index"`
		} `json:"data"`
		Error *aiAPIError `json:"error"`
	}
	var lastErr error
	for i, endpoint := range endpoints {
		parsed.Data, parsed.Error = nil, nil
		err := c.doJSON(ctx, cfg, http.MethodPost, endpoint, aiEmbeddingRequest{Model: cfg.Model, Input: text}, aiMaxEmbeddingResponseBytes, "嵌入", "嵌入", false, &parsed)
		if err != nil {
			lastErr = err
			if i+1 < len(endpoints) && isHTTPFallbackStatus(err) {
				continue
			}
			return nil, err
		}
		lastErr = nil
		break
	}
	if lastErr != nil {
		return nil, lastErr
	}
	if parsed.Error != nil && strings.TrimSpace(parsed.Error.Message) != "" {
		return nil, fmt.Errorf("嵌入接口返回错误：%s", RedactAPIKey(strings.TrimSpace(parsed.Error.Message), cfg.APIKey))
	}
	if len(parsed.Data) == 0 {
		return nil, fmt.Errorf("嵌入接口未返回任何向量：请确认 BaseURL 是 OpenAI 兼容接口（需支持 /v1/embeddings）且模型是嵌入模型")
	}
	sort.SliceStable(parsed.Data, func(i, j int) bool { return parsed.Data[i].Index < parsed.Data[j].Index })
	vec := parsed.Data[0].Embedding
	if len(vec) == 0 {
		return nil, fmt.Errorf("嵌入接口返回了空向量，已放弃本次结果")
	}
	var sumSq float64
	for _, v := range vec {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return nil, fmt.Errorf("嵌入接口返回了零向量或非有限数值，已放弃本次结果")
		}
		sumSq += float64(v) * float64(v)
	}
	if sumSq <= 0 {
		return nil, fmt.Errorf("嵌入接口返回了零向量或非有限数值，已放弃本次结果")
	}
	scale, out := float32(1.0/math.Sqrt(sumSq)), make([]float32, len(vec))
	for i, v := range vec {
		out[i] = v * scale
	}
	return out, nil
}
func (c OpenAICompatClient) doGuardedRequestWithLimit(ctx context.Context, cfg AIConfig, method, endpoint string, body []byte, maxBytes int, anthropic bool) ([]byte, error) {
	timeout := time.Duration(NormalizeAIConfig(cfg).TimeoutSec) * time.Second
	if _, ok := ctx.Deadline(); !ok {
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
	if anthropic {
		req.Header.Set("anthropic-version", aiAnthropicVersion)
		if cfg.APIKey != "" {
			req.Header.Set("x-api-key", cfg.APIKey)
		}
	} else if cfg.APIKey != "" {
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
		excerpt := firstNonEmpty(model.TruncateRunes(strings.TrimSpace(RedactAPIKey(string(data), cfg.APIKey)), 200), http.StatusText(resp.StatusCode))
		return nil, &aiHTTPStatusError{
			statusCode: resp.StatusCode,
			body:       string(data),
			message:    fmt.Sprintf("AI 接口返回 HTTP %d：%s%s（密钥已隐藏）", resp.StatusCode, excerpt, aiStatusHint(resp.StatusCode)),
		}
	}
	return data, nil
}
func isAILoopbackHost(host string) bool {
	t := strings.Trim(strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), ".")), "[]")
	if t == "localhost" {
		return true
	}
	ip := net.ParseIP(t)
	return ip != nil && ip.IsLoopback()
}
func IsLoopbackBaseURL(raw string) bool {
	if p, err := url.Parse(strings.TrimSpace(raw)); err == nil && p.Hostname() != "" {
		return isAILoopbackHost(p.Hostname())
	}
	s := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(raw), "http://"), "https://")
	if idx := strings.IndexAny(s, "/:?#"); idx >= 0 {
		s = s[:idx]
	}
	return s != "" && isAILoopbackHost(s)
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
	initialLoopback, proxyAddr := isAILoopbackHost(parsed.Hostname()), aiProxyAddress(parsed)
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
		if !allowedProxyIPs[net.JoinHostPort(ip.String(), port)] && isDeniedAIIP(ip) && !(initialLoopback && ip.IsLoopback()) {
			return fmt.Errorf("AI 接口实际连接地址落在内网/本机保留网段（%s）：已拒绝本次请求", ip)
		}
		return nil
	}
	return &http.Client{Timeout: timeout, Transport: &http.Transport{Proxy: aiProxyFromEnvironment, DialContext: c.guardedDialContext(dialer, initialLoopback, proxyAddr), ForceAttemptHTTP2: true, MaxIdleConns: 4, IdleConnTimeout: 30 * time.Second, TLSHandshakeTimeout: min(timeout, 10*time.Second), ExpectContinueTimeout: time.Second}, CheckRedirect: c.aiRedirectGuard(initialLoopback)}, nil
}
func aiProxyAddress(target *url.URL) string {
	pu, err := aiProxyFromEnvironment(&http.Request{URL: target})
	if err != nil || pu == nil || pu.Hostname() == "" {
		return ""
	}
	port := pu.Port()
	if port == "" {
		port = "80"
		if strings.EqualFold(pu.Scheme, "https") {
			port = "443"
		}
	}
	return net.JoinHostPort(pu.Hostname(), port)
}
func (c OpenAICompatClient) proxyDialTargets(ctx context.Context, proxyAddr string) map[string]bool {
	allowed := make(map[string]bool)
	host, port, err := net.SplitHostPort(proxyAddr)
	if proxyAddr == "" || err != nil {
		return allowed
	}
	rCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if ips, err := c.resolveHostIPs(rCtx, host); err == nil {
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
			if conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port)); err == nil {
				return conn, nil
			} else {
				lastErr = err
			}
		}
		return nil, lastErr
	}
}
func (c OpenAICompatClient) checkAIProxyTarget(ctx context.Context, endpoint string) error {
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Host == "" || isAILoopbackHost(parsed.Hostname()) {
		return nil
	}
	pu, err := aiProxyFromEnvironment(&http.Request{URL: parsed})
	if err != nil {
		return fmt.Errorf("读取系统代理配置失败：%v", err)
	}
	if pu == nil {
		return nil
	}
	ips, err := c.resolveHostIPs(ctx, parsed.Hostname())
	if err != nil {
		return fmt.Errorf("AI 接口域名解析失败（%s）：%w", parsed.Hostname(), err)
	}
	for _, ip := range ips {
		if isDeniedAIIP(ip) {
			return fmt.Errorf("AI 接口经代理访问时域名 %s 解析到内网/本机保留网段（%s）：已拒绝本次请求", parsed.Hostname(), ip)
		}
	}
	return nil
}
func (c OpenAICompatClient) aiRedirectGuard(initialLoopback bool) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		switch {
		case len(via) > aiMaxRedirects:
			return fmt.Errorf("AI 接口重定向超过 %d 跳，已中止本次请求", aiMaxRedirects)
		case len(via) == 0:
			return nil
		case strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && strings.EqualFold(req.URL.Scheme, "http"):
			return fmt.Errorf("AI 接口重定向试图从 https 降级到 http（%s）：已中止本次请求", req.URL.Host)
		case !initialLoopback && isAILoopbackHost(req.URL.Hostname()):
			return fmt.Errorf("AI 接口重定向指向本机环回地址（%s）：已中止本次请求", req.URL.Host)
		}
		if _, err := ValidateAIBaseURL(req.URL.String()); err != nil {
			return fmt.Errorf("AI 接口重定向地址不合法：%v", err)
		}
		if err := c.checkAIProxyTarget(req.Context(), req.URL.String()); err != nil {
			return err
		}
		if !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
			req.Header.Del("Authorization")
			req.Header.Del("x-api-key")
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
	}
	return ""
}
func PromptRuneBudget(contextWindow int) int {
	if contextWindow <= 0 {
		contextWindow = AIModelDefaultContext
	}
	return clampInt(contextWindow/4, 3000, 32000)
}
func buildAIPrompt(in AISummaryInput, maxRunes int, summaryMode bool) string {
	if maxRunes <= 0 {
		maxRunes = PromptRuneBudget(AIModelDefaultContext)
	}
	var b strings.Builder
	pName := "社交媒体"
	if summaryMode {
		pName = firstNonEmpty(strings.TrimSpace(in.Platform), "本地素材")
	}
	if spec, ok := model.PlatformInfo(in.Platform); ok {
		pName = spec.DisplayName
	}
	limit := func(s string) string {
		if t := strings.TrimSpace(s); t != "" {
			return model.TruncateRunes(t, maxRunes)
		}
		return ""
	}
	prefix, textLbl, noteLbl, titleLbl, footer := "平台：", "原帖正文：", "我的备注：", "现有标题（仅供参考，信息量不足就忽略）：", "请按要求只输出这一条帖子的标题。"
	if summaryMode {
		prefix, textLbl, noteLbl, titleLbl, footer = "来源：", "原帖/正文内容：", "用户备注：", "现有标题（仅供参考）：", "请按 JSON 格式输出 title 与完整的 summary。"
	}
	b.WriteString(prefix + pName + "\n")
	if author, handle := strings.TrimSpace(in.AuthorName), strings.TrimSpace(in.AuthorHandle); author != "" && handle != "" {
		fmt.Fprintf(&b, "作者：%s（@%s）\n", author, handle)
	} else if author != "" {
		b.WriteString("作者：" + author + "\n")
	} else if handle != "" {
		b.WriteString("作者：@" + handle + "\n")
	}
	if t := limit(in.Text); t != "" {
		b.WriteString(textLbl + "\n" + t + "\n")
	}
	if q := limit(in.QuotedText); q != "" {
		if qa := strings.TrimSpace(in.QuotedAuthor); qa != "" {
			b.WriteString("引用内容（来自 " + qa + "）：\n" + q + "\n")
		} else {
			b.WriteString("引用内容：\n" + q + "\n")
		}
	}
	if summaryMode {
		if o := limit(in.OCRText); o != "" {
			b.WriteString("图片 OCR 识别文字：\n" + o + "\n")
		}
	}
	if n := limit(in.Note); n != "" {
		b.WriteString(noteLbl + "\n" + n + "\n")
	}
	if t := strings.TrimSpace(in.CurrentTitle); t != "" {
		b.WriteString(titleLbl + model.TruncateRunes(t, 120) + "\n")
	}
	if len(in.Tags) > 0 {
		b.WriteString("标签：" + strings.Join(in.Tags, "、") + "\n")
	}
	b.WriteString(footer)
	return b.String()
}
func BuildAISummaryUserPrompt(in AISummaryInput, maxFieldRunes int) string {
	return buildAIPrompt(in, maxFieldRunes, true)
}
func sanitizeAITitleWithLimit(raw string, maxCJK, maxWords int) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	for _, line := range strings.Split(trimmed, "\n") {
		if c := strings.TrimSpace(line); c != "" {
			trimmed = c
			break
		}
	}
	t := strings.TrimSpace(strings.Trim(trimmed, aiTitleDecorations))
	t = aiTitleNumberPattern.ReplaceAllString(aiTitlePrefixPattern.ReplaceAllString(t, ""), "")
	t = strings.Join(strings.Fields(strings.TrimRight(strings.TrimSpace(strings.Trim(t, aiTitleDecorations)), "。.，,；;：:！!？?、…~～ ")), " ")
	if t == "" {
		return ""
	}
	if model.ContainsCJK(t) {
		if r := []rune(t); len(r) > maxCJK {
			return strings.TrimRight(string(r[:maxCJK]), " ,，。；;") + "…"
		}
		return t
	}
	if w := strings.Fields(t); len(w) > maxWords {
		return strings.Join(w[:maxWords], " ") + "…"
	}
	return t
}
func sanitizeAITitle(raw string) string {
	return sanitizeAITitleWithLimit(raw, aiTitleMaxCJKRunes, aiTitleMaxWords)
}
func sanitizeAISummaryTitle(raw string) string { return sanitizeAITitleWithLimit(raw, 32, 18) }
func ParseAISummaryOutput(raw string) AISummaryOutput {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return AISummaryOutput{}
	}
	cand := cleaned
	if strings.HasPrefix(cand, "```") {
		if nl := strings.Index(cand, "\n"); nl >= 0 {
			cand = cand[nl+1:]
		}
		cand = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(cand), "```"))
	}
	if start, end := strings.Index(cand, "{"), strings.LastIndex(cand, "}"); start >= 0 && end > start {
		var p struct {
			Title     string `json:"title"`
			Summary   string `json:"summary"`
			TitleCN   string `json:"标题"`
			SummaryCN string `json:"概要"`
			Abstract  string `json:"摘要"`
		}
		if json.Unmarshal([]byte(cand[start:end+1]), &p) == nil {
			if t, s := firstNonEmpty(p.Title, p.TitleCN), firstNonEmpty(p.Summary, p.SummaryCN, p.Abstract); t != "" || s != "" {
				return AISummaryOutput{Title: sanitizeAISummaryTitle(t), Summary: model.TruncateRunes(s, 1200)}
			}
		}
	}
	var first string
	var rest []string
	for _, line := range strings.Split(cleaned, "\n") {
		if t := strings.TrimSpace(line); t == "" {
			if len(rest) > 0 && rest[len(rest)-1] != "" {
				rest = append(rest, "")
			}
		} else if first == "" {
			first = t
		} else {
			rest = append(rest, t)
		}
	}
	summary := strings.TrimSpace(strings.Join(rest, "\n"))
	for _, pfx := range []string{"概要：", "概要:", "摘要：", "摘要:"} {
		summary = strings.TrimPrefix(summary, pfx)
	}
	return AISummaryOutput{Title: sanitizeAISummaryTitle(first), Summary: model.TruncateRunes(strings.TrimSpace(summary), 1200)}
}
func StripThinkTags(text string) string {
	out := strings.TrimSpace(aiThinkBlockPattern.ReplaceAllString(text, ""))
	for strings.Contains(out, "\n\n\n") {
		out = strings.ReplaceAll(out, "\n\n\n", "\n\n")
	}
	return strings.TrimSpace(out)
}
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
