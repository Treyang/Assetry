package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// AIClient 是 AI 标题摘要的最小能力接口：连接校验 + 生成标题。
// 生产实现是纯 Go net/http 的 OpenAICompatClient，单测可注入替身。
type AIClient interface {
	TestConnection(ctx context.Context, cfg AIConfig) (string, error)
	SummarizeTitle(ctx context.Context, cfg AIConfig, in AISummaryInput) (string, error)
}

// OpenAICompatClient 实现 OpenAI 兼容的 /chat/completions 客户端：
// 填 Ollama / LM Studio 地址即走本地模型，填云端网关即走云端 API，零新增第三方依赖。
// 绝不打印明文 api_key：错误信息里出现的密钥一律替换成掩码。
type OpenAICompatClient struct {
	// HTTPClient 可注入自定义 HTTP 客户端（单测/代理场景）；nil 时按配置超时构造。
	HTTPClient *http.Client
}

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

// aiChatRequest 是发往 /chat/completions 的请求体（只用到标准字段）。
type aiChatRequest struct {
	Model       string          `json:"model"`
	Messages    []aiChatMessage `json:"messages"`
	Temperature float64         `json:"temperature,omitempty"`
	Stream      bool            `json:"stream"`
	MaxTokens   int             `json:"max_tokens,omitempty"`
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

// aiTestConnectionPrompt 是「测试连接」发给模型的最小提示词。
const aiTestConnectionPrompt = "这是一次连通性测试，请只回复四个字：连接正常。"

// TestConnection 发一次最小请求验证「地址 + 模型 + 密钥」是否可用，返回可直接展示的中文结果。
func (c OpenAICompatClient) TestConnection(ctx context.Context, cfg AIConfig) (string, error) {
	cfg = normalizeAIConfig(cfg)
	if strings.TrimSpace(cfg.Model) == "" {
		return "", fmt.Errorf("模型名称为空：请填写模型名，例如 qwen2.5:7b 或 gpt-4o-mini")
	}
	content, err := c.chat(ctx, cfg, []aiChatMessage{{Role: "user", Content: aiTestConnectionPrompt}}, 32, false)
	if err != nil {
		return "", err
	}
	if content == "" {
		return fmt.Sprintf("连接成功：模型 %s 已响应（未返回正文）", cfg.Model), nil
	}
	return fmt.Sprintf("连接成功：模型 %s 回复「%s」", cfg.Model, truncateRunes(content, 40)), nil
}

// SummarizeTitle 用标准 chat/completions 生成一句 12~20 字（或 6~10 词）的干货标题；
// 返回值已经过清洗与长度兜底，绝不包含引号、序号、换行或解释废话。
func (c OpenAICompatClient) SummarizeTitle(ctx context.Context, cfg AIConfig, in AISummaryInput) (string, error) {
	cfg = normalizeAIConfig(cfg)
	if strings.TrimSpace(cfg.Model) == "" {
		return "", fmt.Errorf("模型名称为空：请填写模型名后再生成标题")
	}
	content, err := c.chat(ctx, cfg, []aiChatMessage{
		{Role: "system", Content: aiTitleSystemPrompt},
		{Role: "user", Content: buildAITitleUserPrompt(in)},
	}, 200, true)
	if err != nil {
		return "", err
	}
	title := sanitizeAITitle(content)
	if title == "" {
		return "", fmt.Errorf("AI 返回了空标题，已保留原规则标题")
	}
	return title, nil
}

// chat 发一次 chat/completions 请求并返回首条回复正文；所有错误信息都经过密钥脱敏。
func (c OpenAICompatClient) chat(ctx context.Context, cfg AIConfig, messages []aiChatMessage, maxTokens int, creative bool) (string, error) {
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

	payload := aiChatRequest{Model: cfg.Model, Messages: messages, Stream: false, MaxTokens: maxTokens}
	if creative {
		payload.Temperature = 0.3
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("生成 AI 请求体失败: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("AI 接口地址不合法: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	}

	client := c.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: timeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			return "", fmt.Errorf("AI 接口请求已取消")
		}
		if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
			return "", fmt.Errorf("AI 接口请求超时（%s）：检查接口地址是否正确、本机模型是否在运行", timeout)
		}
		return "", fmt.Errorf("AI 接口请求失败：%s", redactAPIKey(err.Error(), cfg.APIKey))
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, aiMaxResponseBytes+1))
	if err != nil {
		return "", fmt.Errorf("读取 AI 响应失败：%s", redactAPIKey(err.Error(), cfg.APIKey))
	}
	if int64(len(data)) > aiMaxResponseBytes {
		return "", fmt.Errorf("AI 响应超过 %d 字节上限，已放弃本次结果", aiMaxResponseBytes)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		excerpt := truncateRunes(strings.TrimSpace(redactAPIKey(string(data), cfg.APIKey)), 200)
		if excerpt == "" {
			excerpt = http.StatusText(resp.StatusCode)
		}
		return "", fmt.Errorf("AI 接口返回 HTTP %d：%s%s（密钥已隐藏）", resp.StatusCode, excerpt, aiStatusHint(resp.StatusCode))
	}

	var parsed aiChatResponse
	if err := json.Unmarshal(data, &parsed); err != nil {
		excerpt := truncateRunes(strings.TrimSpace(redactAPIKey(string(data), cfg.APIKey)), 160)
		return "", fmt.Errorf("AI 接口返回的不是合法 JSON（HTTP %d）：%s", resp.StatusCode, excerpt)
	}
	if parsed.Error != nil && strings.TrimSpace(parsed.Error.Message) != "" {
		return "", fmt.Errorf("AI 接口返回错误：%s", redactAPIKey(strings.TrimSpace(parsed.Error.Message), cfg.APIKey))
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

// buildAITitleUserPrompt 把一条帖子的只读事实拼成 user 消息（超长正文按字截断）。
func buildAITitleUserPrompt(in AISummaryInput) string {
	var b strings.Builder
	platformName := "社交媒体"
	if spec, ok := PlatformInfo(in.Platform); ok {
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
		b.WriteString("现有标题（仅供参考，信息量不足就忽略）：" + truncateRunes(title, 120) + "\n")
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
	return truncateRunes(trimmed, aiPromptTextMaxRunes)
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
	if containsCJK(title) {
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
