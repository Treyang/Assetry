package core

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

// newAIChatTestServer 起一个真实的 httptest 服务端：记录请求并把 reply 作为 chat/completions 响应返回。
type aiChatTestServer struct {
	server   *httptest.Server
	requests []aiChatRequest
	auth     []string
	paths    []string
}

// newAIChatTestServer 构造一个返回固定正文的 OpenAI 兼容服务端。
func newAIChatTestServer(t *testing.T, reply string) *aiChatTestServer {
	t.Helper()
	harness := &aiChatTestServer{}
	harness.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		harness.paths = append(harness.paths, r.URL.Path)
		harness.auth = append(harness.auth, r.Header.Get("Authorization"))
		var payload aiChatRequest
		if err := json.NewDecoder(r.Body).Decode(&payload); err == nil {
			harness.requests = append(harness.requests, payload)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": reply}}},
		})
	}))
	t.Cleanup(harness.server.Close)
	return harness
}

// config 返回指向该测试服务端的 AI 配置。
func (h *aiChatTestServer) config() AIConfig {
	return AIConfig{
		Enabled:    true,
		BaseURL:    h.server.URL + "/v1",
		Model:      "test-model",
		APIKey:     testAIAPIKey,
		TimeoutSec: 5,
	}
}

// TestOpenAICompatClientTestConnection 覆盖真实 HTTP 请求：路径、鉴权头、请求体与中文结果。
func TestOpenAICompatClientTestConnection(t *testing.T) {
	harness := newAIChatTestServer(t, "连接正常")
	client := OpenAICompatClient{}
	message, err := client.TestConnection(context.Background(), harness.config())
	if err != nil {
		t.Fatalf("测试连接失败: %v", err)
	}
	if !strings.Contains(message, "连接成功") || !strings.Contains(message, "连接正常") {
		t.Fatalf("连接成功文案不符: %q", message)
	}
	if len(harness.paths) != 1 || harness.paths[0] != "/v1/chat/completions" {
		t.Fatalf("请求路径不符: %v", harness.paths)
	}
	if len(harness.auth) != 1 || harness.auth[0] != "Bearer "+testAIAPIKey {
		t.Fatalf("鉴权头不符: %v", harness.auth)
	}
	if len(harness.requests) != 1 || harness.requests[0].Model != "test-model" || len(harness.requests[0].Messages) != 1 {
		t.Fatalf("请求体不符: %+v", harness.requests)
	}

	// 模型名为空：本地直接报错，不联网
	before := len(harness.paths)
	if _, err := client.TestConnection(context.Background(), AIConfig{BaseURL: harness.config().BaseURL}); err == nil {
		t.Fatalf("模型名为空应报错")
	}
	if len(harness.paths) != before {
		t.Fatalf("模型名为空时不应发起请求")
	}
}

// TestOpenAICompatClientSummarizeTitle 覆盖标题后处理：去引号/序号/多行/句末标点与长度兜底。
func TestOpenAICompatClientSummarizeTitle(t *testing.T) {
	input := AISummaryInput{
		Platform:     PlatformX,
		AuthorName:   "Foo",
		AuthorHandle: "foo",
		Text:         "把本地向量检索的召回率从 78% 提到 92% 的七个参数调整经验",
		QuotedText:   "引用正文",
		QuotedAuthor: "@bar",
		Note:         "我的备注",
		CurrentTitle: "旧标题",
		Tags:         []string{"检索", "调优"},
	}

	cases := []struct {
		name  string
		reply string
		want  string
	}{
		{name: "去引号与序号", reply: `"1. 本地向量检索调优的七个关键参数。"`, want: "本地向量检索调优的七个关键参数"},
		{name: "只取第一行并去标题前缀", reply: "标题：夜间写作效率的三个开关\n下面是解释废话", want: "夜间写作效率的三个开关"},
		{name: "中文超长兜底截断", reply: strings.Repeat("长", 40) + "。", want: strings.Repeat("长", aiTitleMaxCJKRunes) + "…"},
		{name: "英文超词兜底截断", reply: "one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen sixteen", want: "one two three four five six seven eight nine ten eleven twelve thirteen fourteen…"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			harness := newAIChatTestServer(t, tc.reply)
			client := OpenAICompatClient{}
			title, err := client.SummarizeTitle(context.Background(), harness.config(), input)
			if err != nil {
				t.Fatalf("生成标题失败: %v", err)
			}
			if title != tc.want {
				t.Fatalf("标题清洗不符: got %q want %q", title, tc.want)
			}
			if len(harness.requests) != 1 {
				t.Fatalf("应只发一次请求: %d", len(harness.requests))
			}
			messages := harness.requests[0].Messages
			if len(messages) != 2 || messages[0].Role != "system" || messages[1].Role != "user" {
				t.Fatalf("消息结构不符: %+v", messages)
			}
			if !strings.Contains(messages[0].Content, "12~20") || !strings.Contains(messages[0].Content, "6~10") {
				t.Fatalf("系统提示词未锁定长度要求: %q", messages[0].Content)
			}
			for _, must := range []string{"原帖正文", input.Text, "引用内容", "标签：检索、调优", "现有标题"} {
				if !strings.Contains(messages[1].Content, must) {
					t.Fatalf("用户提示词缺少 %q: %q", must, messages[1].Content)
				}
			}
		})
	}

	// 空正文：明确报错（由队列保留原规则标题）
	harness := newAIChatTestServer(t, "   \n  ")
	if _, err := (OpenAICompatClient{}).SummarizeTitle(context.Background(), harness.config(), input); err == nil || !strings.Contains(err.Error(), "空标题") {
		t.Fatalf("空标题应明确报错: %v", err)
	}

	// 纯英文短标题保持原样（不做中文特有清洗）
	harness = newAIChatTestServer(t, "\"Local vector search tuning checklist\"")
	title, err := (OpenAICompatClient{}).SummarizeTitle(context.Background(), harness.config(), input)
	if err != nil {
		t.Fatalf("英文标题生成失败: %v", err)
	}
	if title != "Local vector search tuning checklist" {
		t.Fatalf("英文标题清洗不符: %q", title)
	}
}

// TestOpenAICompatClientErrorsRedactAPIKey 覆盖服务端报错：状态码提示、密钥零泄露与时延取消。
func TestOpenAICompatClientErrorsRedactAPIKey(t *testing.T) {
	var gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"message":"invalid api key `+testAIAPIKey+` for model"}}`)
	}))
	defer server.Close()

	cfg := AIConfig{Enabled: true, BaseURL: server.URL + "/v1", Model: "test-model", APIKey: testAIAPIKey, TimeoutSec: 5}
	_, err := (OpenAICompatClient{}).SummarizeTitle(context.Background(), cfg, AISummaryInput{Text: "正文"})
	if err == nil {
		t.Fatalf("401 应报错")
	}
	message := err.Error()
	if gotPath != "/v1/chat/completions" {
		t.Fatalf("请求路径不符: %q", gotPath)
	}
	if strings.Contains(message, testAIAPIKey) {
		t.Fatalf("错误信息绝不能出现明文密钥: %q", message)
	}
	if !strings.Contains(message, MaskAPIKey(testAIAPIKey)) {
		t.Fatalf("错误信息应用掩码展示密钥: %q", message)
	}
	if !strings.Contains(message, "HTTP 401") || !strings.Contains(message, "密钥无效") {
		t.Fatalf("401 提示不符: %q", message)
	}

	// 404：提示 BaseURL 层级填错
	notFound := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":"not found"}`)
	}))
	defer notFound.Close()
	cfg404 := cfg
	cfg404.BaseURL = notFound.URL + "/v1"
	if _, err := (OpenAICompatClient{}).TestConnection(context.Background(), cfg404); err == nil || !strings.Contains(err.Error(), "BaseURL") {
		t.Fatalf("404 应提示 BaseURL 层级: %v", err)
	}

	// 上下文取消：不 panic，返回可读错误
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (OpenAICompatClient{}).SummarizeTitle(cancelled, cfg, AISummaryInput{Text: "正文"}); err == nil {
		t.Fatalf("已取消的请求应报错")
	}
}

// TestSanitizeAITitleEmptyAfterCleanup 覆盖清洗后只剩标点的极端输出。
func TestSanitizeAITitleEmptyAfterCleanup(t *testing.T) {
	for _, raw := range []string{"", "   ", "\"\"", "。", "1. ", "标题：", "\n\n"} {
		if got := sanitizeAITitle(raw); got != "" {
			t.Fatalf("sanitizeAITitle(%q) 应为空串, got %q", raw, got)
		}
	}
	if got := sanitizeAITitle("  **深度阅读：苏格拉底式提问**  "); got != "深度阅读：苏格拉底式提问" {
		t.Fatalf("Markdown 加粗标题清洗不符: %q", got)
	}
	if runes := utf8.RuneCountInString(sanitizeAITitle(strings.Repeat("长", 40))); runes != aiTitleMaxCJKRunes+1 {
		t.Fatalf("超长中文应截断到 %d 字加省略号: got %d", aiTitleMaxCJKRunes, runes)
	}
}
