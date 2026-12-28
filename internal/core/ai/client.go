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
type AIActionRequest struct {
	Action     string `json:"action"`
	Input      string `json:"input"`
	TargetLang string `json:"target_lang,omitempty"`
}
type AIActionResult struct {
	Action string `json:"action"`
	Output string `json:"output"`
	Model  string `json:"model"`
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

const (
	aiMaxRedirects                = 3
	aiMaxResponseBytes            = 1 << 20
	aiMaxEmbeddingResponseBytes   = 4 << 20
	aiPromptTextMaxRunes          = 1200
	aiTitleMaxCJKRunes            = 24
	aiTitleMaxWords               = 14
	maxAIActionChunks             = 16
	aiTitleDecorations            = "\"'“”‘’「」『』《》〈〉*`"
	aiTitleSystemPrompt           = "你是资深内容编辑，专门为收藏下来的社交媒体帖子拟一个信息量高的标题。\n要求：\n1. 只输出标题本身：一行文字，不要解释、不要前缀后缀、不要 Markdown、不要用引号包裹；\n2. 中文标题 12~20 个字；原文是纯英文时用 6~10 个英文单词；\n3. 写清这条帖子具体在讲什么（对象 + 关键结论或方法），不要出现「分享」「关于」「一条帖子」这类空话；\n4. 不要使用序号、书名号、表情符号或句末标点。"
	aiTitleAndSummarySystemPrompt = "你是资深内容编辑与知识研究员，专门为收藏下来的社交媒体帖子与本地素材提炼高信息密度标题和完整概要。\n请严格只输出一个合法的 JSON 对象，不要包含 Markdown 代码块、额外寒暄或前后说明，字段如下：\n{\n  \"title\": \"15~30字的精炼中文标题（原文为纯英文时用 8~14 个英文词），写清核心对象与关键结论，不要引号、序号、表情符号或句末标点\",\n  \"summary\": \"100~300字的完整中文概要（原文为纯英文时可用英文），讲清背景/主题、核心观点或方法、关键事实/数据与可执行启发；内容较多时用 2~4 条简洁要点分段输出，不要只重复标题\"\n}\n注意：如果提供了图片 OCR 识字内容或引用内容，务必综合吸收进概要，不要遗漏核心信息。"
	aiTestConnectionPrompt        = "这是一次连通性测试，请只回复四个字：连接正常。"
	aiActionSummarizeSystem       = "你是资深编辑。请只输出总结正文，不要寒暄、不要复述原文。用简洁中文写清主题、核心观点与关键事实，保留重要数字与结论。"
	aiActionSummarizeReduce       = "你是资深编辑。下面是同一篇长文的分段摘要，请合并为一篇连贯的完整总结，去掉重复信息，只输出最终总结正文。"
	aiActionKeyPointsSystem       = "你是资深编辑。请只输出结构化要点：每条一行，以「- 」开头，写清关键事实、数字与可执行启发，不要写成段落总结，不要寒暄。"
	aiActionKeyPointsReduce       = "你是资深编辑。下面是同一篇长文的分段要点，请合并、去重并整理成最终的结构化要点列表，只输出最终要点。"
)

var (
	aiProxyFromEnvironment = http.ProxyFromEnvironment
	aiTitlePrefixPattern   = regexp.MustCompile(`(?i)^(?:标题|题目|title)\s*[：:]\s*`)
	aiTitleNumberPattern   = regexp.MustCompile(`^(?:\d{1,2}[.、)）]\s*|[-*•·]\s+)`)
	aiActionTargetLangs    = map[string]string{"zh": "简体中文", "zh-cn": "简体中文", "zh_hans": "简体中文", "chinese": "简体中文", "中文": "简体中文", "en": "英文", "english": "英文", "ja": "日文", "japanese": "日文", "ko": "韩文", "korean": "韩文", "fr": "法语", "french": "法语", "de": "德语", "german": "德语", "es": "西班牙语", "spanish": "西班牙语", "ru": "俄语", "russian": "俄语", "ar": "阿拉伯语", "arabic": "阿拉伯语"}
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
	content, err := c.chat(ctx, cfg, []aiChatMessage{{Role: "system", Content: aiTitleSystemPrompt}, {Role: "user", Content: buildAITitleUserPrompt(in)}}, 200, true, false)
	if err != nil {
		return "", err
	}
	if title := sanitizeAITitle(content); title != "" {
		return title, nil
	}
	return "", fmt.Errorf("AI 返回了空标题，已保留原规则标题")
}
func (c OpenAICompatClient) SummarizeTitleAndSummary(ctx context.Context, cfg AIConfig, in AISummaryInput) (AISummaryOutput, error) {
	cfg = NormalizeAIConfig(cfg)
	if cfg.Model == "" {
		return AISummaryOutput{}, fmt.Errorf("模型名称为空：请先选择或填写模型名后再生成标题与概要")
	}
	content, err := c.chat(ctx, cfg, []aiChatMessage{{Role: "system", Content: aiTitleAndSummarySystemPrompt}, {Role: "user", Content: BuildAISummaryUserPrompt(in, PromptRuneBudget(cfg.ContextWindow))}}, AIModelDefaultMaxOutput, true, true)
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
		switch e := strings.ToLower(strings.TrimSpace(cfg.ReasoningEffort)); e {
		case AIReasoningLow, AIReasoningMedium, AIReasoningHigh, AIReasoningXHigh:
			payload.ReasoningEffort = e
		}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("生成 AI 请求体失败: %w", err)
	}
	data, err := c.doGuardedRequestWithLimit(ctx, cfg, http.MethodPost, endpoint, body, aiMaxResponseBytes)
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
	return firstNonEmpty(parsed.Choices[0].Message.Content, parsed.Choices[0].Text), nil
}
func (c OpenAICompatClient) ListModels(ctx context.Context, cfg AIConfig) ([]string, error) {
	endpoint, err := BuildModelsURL(cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	data, err := c.doGuardedRequestWithLimit(ctx, cfg, http.MethodGet, endpoint, nil, aiMaxResponseBytes)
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
func (c OpenAICompatClient) doGuardedRequestWithLimit(ctx context.Context, cfg AIConfig, method, endpoint string, body []byte, maxBytes int) ([]byte, error) {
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
		excerpt := firstNonEmpty(model.TruncateRunes(strings.TrimSpace(RedactAPIKey(string(data), cfg.APIKey)), 200), http.StatusText(resp.StatusCode))
		return nil, fmt.Errorf("AI 接口返回 HTTP %d：%s%s（密钥已隐藏）", resp.StatusCode, excerpt, aiStatusHint(resp.StatusCode))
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
		if allowedProxyIPs[net.JoinHostPort(ip.String(), port)] {
			return nil
		}
		if isDeniedAIIP(ip) && !(initialLoopback && ip.IsLoopback()) {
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
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
		allowed[net.JoinHostPort(ip.String(), port)] = true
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
		if len(via) > aiMaxRedirects {
			return fmt.Errorf("AI 接口重定向超过 %d 跳，已中止本次请求", aiMaxRedirects)
		}
		if len(via) == 0 {
			return nil
		}
		if strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && strings.EqualFold(req.URL.Scheme, "http") {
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
	}
	return ""
}
func PromptRuneBudget(contextWindow int) int {
	if contextWindow <= 0 {
		contextWindow = AIModelDefaultContext
	}
	return clampInt(contextWindow/4, 3000, 32000)
}
func writePromptFacts(b *strings.Builder, in AISummaryInput, maxRunes int, includeOCR bool, textLabel, noteLabel, titleLabel string) {
	limit := func(s string) string {
		if t := strings.TrimSpace(s); t != "" {
			return model.TruncateRunes(t, maxRunes)
		}
		return ""
	}
	if author, handle := strings.TrimSpace(in.AuthorName), strings.TrimSpace(in.AuthorHandle); author != "" && handle != "" {
		fmt.Fprintf(b, "作者：%s（@%s）\n", author, handle)
	} else if author != "" {
		b.WriteString("作者：" + author + "\n")
	} else if handle != "" {
		b.WriteString("作者：@" + handle + "\n")
	}
	if t := limit(in.Text); t != "" {
		b.WriteString(textLabel + "\n" + t + "\n")
	}
	if q := limit(in.QuotedText); q != "" {
		if qa := strings.TrimSpace(in.QuotedAuthor); qa != "" {
			b.WriteString("引用内容（来自 " + qa + "）：\n" + q + "\n")
		} else {
			b.WriteString("引用内容：\n" + q + "\n")
		}
	}
	if includeOCR {
		if o := limit(in.OCRText); o != "" {
			b.WriteString("图片 OCR 识别文字：\n" + o + "\n")
		}
	}
	if n := limit(in.Note); n != "" {
		b.WriteString(noteLabel + "\n" + n + "\n")
	}
	if t := strings.TrimSpace(in.CurrentTitle); t != "" {
		b.WriteString(titleLabel + model.TruncateRunes(t, 120) + "\n")
	}
	if len(in.Tags) > 0 {
		b.WriteString("标签：" + strings.Join(in.Tags, "、") + "\n")
	}
}
func BuildAISummaryUserPrompt(in AISummaryInput, maxFieldRunes int) string {
	if maxFieldRunes <= 0 {
		maxFieldRunes = PromptRuneBudget(AIModelDefaultContext)
	}
	var b strings.Builder
	pName := firstNonEmpty(strings.TrimSpace(in.Platform), "本地素材")
	if spec, ok := model.PlatformInfo(in.Platform); ok {
		pName = spec.DisplayName
	}
	b.WriteString("来源：" + pName + "\n")
	writePromptFacts(&b, in, maxFieldRunes, true, "原帖/正文内容：", "用户备注：", "现有标题（仅供参考）：")
	b.WriteString("请按 JSON 格式输出 title 与完整的 summary。")
	return b.String()
}
func buildAITitleUserPrompt(in AISummaryInput) string {
	var b strings.Builder
	pName := "社交媒体"
	if spec, ok := model.PlatformInfo(in.Platform); ok {
		pName = spec.DisplayName
	}
	b.WriteString("平台：" + pName + "\n")
	writePromptFacts(&b, in, aiPromptTextMaxRunes, false, "原帖正文：", "我的备注：", "现有标题（仅供参考，信息量不足就忽略）：")
	b.WriteString("请按要求只输出这一条帖子的标题。")
	return b.String()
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
	if text == "" {
		return ""
	}
	lower, i := strings.ToLower(text), 0
	var b strings.Builder
	for i < len(text) {
		oi, ci := strings.Index(lower[i:], "<think"), strings.Index(lower[i:], "</think")
		if oi < 0 && ci < 0 {
			b.WriteString(text[i:])
			break
		}
		if ci >= 0 && (oi < 0 || ci < oi) {
			b.WriteString(text[i : i+ci])
			if gt := strings.IndexByte(lower[i+ci:], '>'); gt < 0 {
				break
			} else {
				i += ci + gt + 1
			}
			continue
		}
		b.WriteString(text[i : i+oi])
		gt := strings.IndexByte(lower[i+oi:], '>')
		if gt < 0 {
			break
		}
		bodyStart := i + oi + gt + 1
		endIdx := strings.Index(lower[bodyStart:], "</think")
		if endIdx < 0 {
			break
		}
		if gt2 := strings.IndexByte(lower[bodyStart+endIdx:], '>'); gt2 < 0 {
			break
		} else {
			i = bodyStart + endIdx + gt2 + 1
		}
	}
	out := strings.TrimSpace(b.String())
	for strings.Contains(out, "\n\n\n") {
		out = strings.ReplaceAll(out, "\n\n\n", "\n\n")
	}
	return strings.TrimSpace(out)
}
func AIActionTargetLangName(targetLang, input string) (string, error) {
	if code := strings.ToLower(strings.TrimSpace(targetLang)); code != "" {
		if name, ok := aiActionTargetLangs[code]; ok {
			return name, nil
		}
		return "", fmt.Errorf("不支持的目标语种：%s（可填 zh、en、ja、ko、fr、de、es 等）", targetLang)
	}
	if model.ContainsCJK(input) {
		return "英文", nil
	}
	return "简体中文", nil
}
func aiActionSystemPrompt(action, targetLang, input string, reduce bool) (string, error) {
	switch action {
	case AIFeatureSummarize:
		if reduce {
			return aiActionSummarizeReduce, nil
		}
		return aiActionSummarizeSystem, nil
	case AIFeatureKeyPoints:
		if reduce {
			return aiActionKeyPointsReduce, nil
		}
		return aiActionKeyPointsSystem, nil
	case AIFeatureTranslate:
		name, err := AIActionTargetLangName(targetLang, input)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("你是专业翻译。把下面的文本翻译成%s。只输出译文，不要解释、不要加引号、不要保留原文。", name), nil
	default:
		return "", fmt.Errorf("未知的基础 AI 动作：%s（只支持 summarize、translate、key_points）", action)
	}
}
func SplitAIActionChunks(text string, budget int) []string {
	if budget <= 0 {
		budget = PromptRuneBudget(AIModelDefaultContext)
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	if len([]rune(trimmed)) <= budget {
		return []string{trimmed}
	}
	var chunks []string
	var cur strings.Builder
	curRunes := 0
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			chunks = append(chunks, s)
		}
		cur.Reset()
		curRunes = 0
	}
	add := func(piece string) {
		pr := len([]rune(piece))
		if curRunes > 0 && curRunes+2+pr > budget {
			flush()
		}
		if curRunes > 0 {
			cur.WriteString("\n\n")
			curRunes += 2
		}
		cur.WriteString(piece)
		curRunes += pr
	}
	for _, p := range strings.Split(trimmed, "\n\n") {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		if len([]rune(p)) <= budget {
			add(p)
			continue
		}
		flush()
		for runes := []rune(p); len(runes) > 0; {
			if len(runes) <= budget {
				add(string(runes))
				break
			}
			cut := budget
			for i := budget - 1; i >= budget*3/4; i-- {
				if strings.ContainsRune("。！？；.!?; \n", runes[i]) && runes[i] != ' ' {
					cut = i + 1
					break
				}
			}
			add(string(runes[:cut]))
			runes = runes[cut:]
		}
	}
	flush()
	return chunks
}
func RunAIAction(ctx context.Context, client AIChatCompleter, cfg AIConfig, req AIActionRequest) (AIActionResult, error) {
	cfg, action := NormalizeAIConfig(cfg), strings.TrimSpace(req.Action)
	if !IsAIActionFeature(action) {
		return AIActionResult{}, fmt.Errorf("未知的基础 AI 动作：%s（只支持 summarize、translate、key_points）", action)
	}
	if client == nil {
		return AIActionResult{}, fmt.Errorf("AI 客户端不可用，无法执行%s", action)
	}
	if cfg.Model == "" {
		return AIActionResult{}, fmt.Errorf("模型名称为空：请先在设置里选择或填写模型名")
	}
	input := strings.TrimSpace(req.Input)
	if input == "" {
		return AIActionResult{}, fmt.Errorf("没有可处理的文本：请先选择条目正文或划选一段文字再试")
	}
	if strings.EqualFold(strings.TrimSpace(cfg.ReasoningEffort), AIReasoningOff) {
		cfg.ReasoningEffort = ""
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return AIActionResult{}, err
	}
	mapSystem, err := aiActionSystemPrompt(action, req.TargetLang, input, false)
	if err != nil {
		return AIActionResult{}, err
	}
	budget := PromptRuneBudget(cfg.ContextWindow)
	chunks := SplitAIActionChunks(input, budget)
	if len(chunks) > maxAIActionChunks {
		wider := max(budget+1, (len([]rune(input))+maxAIActionChunks-1)/maxAIActionChunks)
		chunks = SplitAIActionChunks(strings.Join(chunks, "\n\n"), wider)
		if len(chunks) > maxAIActionChunks {
			chunks = append(chunks[:maxAIActionChunks-1], strings.Join(chunks[maxAIActionChunks-1:], "\n\n"))
		}
	}
	if len(chunks) == 0 {
		return AIActionResult{}, fmt.Errorf("没有可处理的文本：请先选择条目正文或划选一段文字再试")
	}
	call := func(sys, user string) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		raw, err := client.CompleteChat(ctx, cfg, sys, user, AIModelDefaultMaxOutput)
		if err != nil {
			return "", err
		}
		if out := StripThinkTags(raw); out != "" {
			return out, nil
		}
		return "", fmt.Errorf("模型未返回有效内容（可能只返回了思考段），请换个模型或稍后重试")
	}
	parts := make([]string, 0, len(chunks))
	for _, c := range chunks {
		out, err := call(mapSystem, c)
		if err != nil {
			return AIActionResult{}, err
		}
		parts = append(parts, out)
	}
	if len(parts) == 1 || action == AIFeatureTranslate {
		return AIActionResult{Action: action, Output: strings.Join(parts, "\n\n"), Model: cfg.Model}, nil
	}
	joined := strings.Join(parts, "\n\n")
	if len([]rune(joined)) > budget {
		return AIActionResult{Action: action, Output: joined, Model: cfg.Model}, nil
	}
	reduceSystem, err := aiActionSystemPrompt(action, req.TargetLang, input, true)
	if err != nil {
		return AIActionResult{}, err
	}
	out, err := call(reduceSystem, joined)
	if err != nil {
		return AIActionResult{}, err
	}
	return AIActionResult{Action: action, Output: out, Model: cfg.Model}, nil
}
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
