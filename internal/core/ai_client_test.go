package core

import (
	"assetry/internal/core/model"
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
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
		Platform:     model.PlatformX,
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

// aiRebindingClient 构造一个把任意域名解析到指定 IP 的客户端（模拟 DNS 重绑定攻击）。
func aiRebindingClient(ips ...net.IP) OpenAICompatClient {
	return OpenAICompatClient{lookupHost: func(ctx context.Context, host string) ([]net.IP, error) {
		return ips, nil
	}}
}

// TestOpenAICompatClientBlocksDNSRebinding 覆盖 B1：域名解析到本机 / 内网地址时必须在建连前拦截。
// 端点用真实域名（不是 IP 字面量），确保校验走的是「解析后判内网」这条路径。
func TestOpenAICompatClientBlocksDNSRebinding(t *testing.T) {
	cases := []struct {
		name string
		ip   net.IP
	}{
		{name: "解析到本机环回", ip: net.ParseIP("127.0.0.1")},
		{name: "解析到内网 A 段", ip: net.ParseIP("10.0.0.1")},
		{name: "解析到内网 C 段", ip: net.ParseIP("192.168.1.20")},
		{name: "解析到链路本地", ip: net.ParseIP("169.254.169.254")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := AIConfig{
				Enabled:    true,
				BaseURL:    "https://ai-rebinding.example.com/v1",
				Model:      "test-model",
				APIKey:     testAIAPIKey,
				TimeoutSec: 5,
			}
			client := aiRebindingClient(tc.ip)
			_, err := client.TestConnection(context.Background(), cfg)
			if err == nil {
				t.Fatalf("解析到 %s 时必须拦截，实际放行了", tc.ip)
			}
			if !strings.Contains(err.Error(), "内网") && !strings.Contains(err.Error(), "保留网段") {
				t.Fatalf("拦截错误应说明内网/保留网段: %v", err)
			}
			if strings.Contains(err.Error(), testAIAPIKey) {
				t.Fatalf("错误信息绝不能出现明文密钥: %v", err)
			}
		})
	}

	// 解析到公网地址不因内网判定被拦（连不通属于网络问题，不是被守卫拒绝）
	_, err := aiRebindingClient(net.ParseIP("93.184.216.34")).TestConnection(context.Background(), AIConfig{
		Enabled: true, BaseURL: "https://ai-rebinding.example.com/v1", Model: "test-model", TimeoutSec: 2,
	})
	if err != nil && (strings.Contains(err.Error(), "内网") || strings.Contains(err.Error(), "保留网段")) {
		t.Fatalf("公网解析结果不应被内网守卫拒绝: %v", err)
	}
}

// TestOpenAICompatClientBlocksDeniedTargetViaProxy 覆盖 B1：走系统代理时先本地解析目标并拦截内网地址。
func TestOpenAICompatClientBlocksDeniedTargetViaProxy(t *testing.T) {
	original := aiProxyFromEnvironment
	aiProxyFromEnvironment = func(*http.Request) (*url.URL, error) {
		return url.Parse("http://127.0.0.1:7890")
	}
	t.Cleanup(func() { aiProxyFromEnvironment = original })

	cfg := AIConfig{
		Enabled:    true,
		BaseURL:    "https://ai-proxy-target.example.com/v1",
		Model:      "test-model",
		TimeoutSec: 3,
	}
	_, err := aiRebindingClient(net.ParseIP("127.0.0.1")).TestConnection(context.Background(), cfg)
	if err == nil {
		t.Fatalf("经代理访问时目标解析到本机地址必须拦截")
	}
	if !strings.Contains(err.Error(), "代理") || !strings.Contains(err.Error(), "保留网段") {
		t.Fatalf("代理场景拦截文案不符: %v", err)
	}
}

// TestOpenAICompatClientBlocksRedirectToLoopback 覆盖 B1：服务端 302 到本机环回地址必须被拦截。
// 初始目标不是本机环回（守卫按「公网」口径构造），因此任何回到 127.0.0.1 的跳转都要拒绝。
func TestOpenAICompatClientBlocksRedirectToLoopback(t *testing.T) {
	var hitLoopback bool
	loopback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitLoopback = true
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"被绕过的标题"}}]}`)
	}))
	defer loopback.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, loopback.URL+"/v1/chat/completions", http.StatusFound)
	}))
	defer redirector.Close()

	// 用真实 302 走一遍完整重定向流程：客户端只挂重定向守卫（不挂拨号守卫，才能真的连到本机服务端）
	client := OpenAICompatClient{HTTPClient: &http.Client{
		Transport:     &http.Transport{},
		CheckRedirect: (OpenAICompatClient{}).aiRedirectGuard(false),
	}}
	cfg := AIConfig{Enabled: true, BaseURL: redirector.URL + "/v1", Model: "test-model", TimeoutSec: 5}
	_, err := client.TestConnection(context.Background(), cfg)
	if err == nil {
		t.Fatalf("重定向到本机环回地址必须被拦截")
	}
	if !strings.Contains(err.Error(), "本机环回") {
		t.Fatalf("拦截文案不符: %v", err)
	}
	if hitLoopback {
		t.Fatalf("被拦截的重定向目标绝不能真的收到请求")
	}
}

// TestOpenAICompatClientStripsAuthOnCrossHostRedirect 覆盖 B1：跨 Host 重定向必须剥离 Authorization。
func TestOpenAICompatClientStripsAuthOnCrossHostRedirect(t *testing.T) {
	var gotAuth string
	var gotHits int
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHits++
		gotAuth = r.Header.Get("Authorization")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"跨域后的标题"}}]}`)
	}))
	defer target.Close()

	// localhost 与 127.0.0.1 指向同一台机器但 Host 不同，构成真实的跨 Host 重定向
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/v1/chat/completions", http.StatusFound)
	}))
	defer source.Close()

	client := OpenAICompatClient{HTTPClient: &http.Client{
		Transport:     &http.Transport{},
		CheckRedirect: (OpenAICompatClient{}).aiRedirectGuard(true),
	}}
	cfg := AIConfig{
		Enabled:    true,
		BaseURL:    strings.Replace(source.URL, "127.0.0.1", "localhost", 1) + "/v1",
		Model:      "test-model",
		APIKey:     testAIAPIKey,
		TimeoutSec: 5,
	}
	title, err := client.SummarizeTitle(context.Background(), cfg, AISummaryInput{Text: "跨域重定向测试正文"})
	if err != nil {
		t.Fatalf("跨 Host 重定向应被允许但剥离密钥: %v", err)
	}
	if title != "跨域后的标题" {
		t.Fatalf("重定向后的标题不符: %q", title)
	}
	if gotHits == 0 {
		t.Fatalf("重定向目标应真的收到请求")
	}
	if gotAuth != "" {
		t.Fatalf("跨 Host 重定向绝不能转发 Authorization，实际收到 %q", gotAuth)
	}
}

// TestOpenAICompatClientBlocksHTTPSDowngrade 覆盖 B1：https → http 降级重定向必须被拒绝。
func TestOpenAICompatClientBlocksHTTPSDowngrade(t *testing.T) {
	via := []*http.Request{}
	first, err := http.NewRequest(http.MethodPost, "https://api.example.com/v1/chat/completions", nil)
	if err != nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	via = append(via, first)
	next, err := http.NewRequest(http.MethodPost, "http://api.example.com/v1/chat/completions", nil)
	if err != nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	if err := (OpenAICompatClient{}).aiRedirectGuard(false)(next, via); err == nil || !strings.Contains(err.Error(), "降级") {
		t.Fatalf("https→http 降级重定向必须被拒绝: %v", err)
	}

	// 逐跳重新校验地址：重定向到公网 http 同样不合法
	third, err := http.NewRequest(http.MethodPost, "http://other.example.com/v1/chat/completions", nil)
	if err != nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	if err := (OpenAICompatClient{}).aiRedirectGuard(true)(third, via); err == nil {
		t.Fatalf("重定向到公网 http 地址必须被 ValidateAIBaseURL 拒绝")
	}

	// 跳数上限：超过 3 跳即中止
	var chain []*http.Request
	for i := 0; i < aiMaxRedirects+2; i++ {
		req, reqErr := http.NewRequest(http.MethodPost, "https://api.example.com/v1", nil)
		if reqErr != nil {
			t.Fatalf("构造请求失败: %v", reqErr)
		}
		chain = append(chain, req)
	}
	if err := (OpenAICompatClient{}).aiRedirectGuard(false)(chain[len(chain)-1], chain[:len(chain)-1]); err == nil || !strings.Contains(err.Error(), "重定向超过") {
		t.Fatalf("超过 %d 跳必须中止: %v", aiMaxRedirects, err)
	}
}

// TestOpenAICompatClientLoopbackStillWorks 覆盖 B1：正常本机 http://127.0.0.1:port 仍可用。
func TestOpenAICompatClientLoopbackStillWorks(t *testing.T) {
	harness := newAIChatTestServer(t, "本机模型正常")
	title, err := (OpenAICompatClient{}).SummarizeTitle(context.Background(), harness.config(), AISummaryInput{Text: "本机模型连通性测试"})
	if err != nil {
		t.Fatalf("本机环回地址必须可用: %v", err)
	}
	if title != "本机模型正常" {
		t.Fatalf("本机模型标题不符: %q", title)
	}
	if len(harness.paths) != 1 || harness.paths[0] != "/v1/chat/completions" {
		t.Fatalf("本机模型请求路径不符: %v", harness.paths)
	}

	// localhost 写法同样可用
	localhostCfg := harness.config()
	localhostCfg.BaseURL = strings.Replace(harness.config().BaseURL, "127.0.0.1", "localhost", 1)
	if _, err := (OpenAICompatClient{}).TestConnection(context.Background(), localhostCfg); err != nil {
		t.Fatalf("localhost 写法必须可用: %v", err)
	}
}

// TestOpenAICompatClientLoopbackDialBlocksResolvedDeniedIP 覆盖 B1 的最后一层：
// 即使初始目标是本机环回，域名解析到内网/环回地址的连接仍必须被拨号守卫拒绝
// （堵住「本机服务端重定向到公网域名、该域名解析回本机」的绕过路径）。
func TestOpenAICompatClientLoopbackDialBlocksResolvedDeniedIP(t *testing.T) {
	guard := aiRebindingClient(net.ParseIP("127.0.0.1")).guardedDialContext(&net.Dialer{Timeout: time.Second}, true, "")
	if _, err := guard(context.Background(), "tcp", "rebind.example.com:443"); err == nil {
		t.Fatalf("域名解析到环回地址时必须被拨号守卫拒绝")
	} else if !strings.Contains(err.Error(), "保留网段") {
		t.Fatalf("拨号守卫错误文案不符: %v", err)
	}

	// 地址本身就是显式环回时放行（本机模型必须可用）
	direct := aiRebindingClient(net.ParseIP("127.0.0.1")).guardedDialContext(&net.Dialer{Timeout: 200 * time.Millisecond}, true, "")
	if _, err := direct(context.Background(), "tcp", "127.0.0.1:1"); err == nil {
		t.Fatalf("测试前提不成立：127.0.0.1:1 不应有人监听")
	} else if strings.Contains(err.Error(), "保留网段") {
		t.Fatalf("显式本机环回地址不应被内网守卫拒绝: %v", err)
	}

	// 非本机初始目标：域名解析到内网一律拒绝
	strict := aiRebindingClient(net.ParseIP("10.0.0.1")).guardedDialContext(&net.Dialer{Timeout: time.Second}, false, "")
	if _, err := strict(context.Background(), "tcp", "api.example.com:443"); err == nil {
		t.Fatalf("公网初始目标解析到内网必须拒绝")
	}
}

// TestOpenAICompatClientAllowsLocalProxy 覆盖 B1 的可用性底线：
// 用户在本机跑 Clash / Surge 这类代理时，连代理本身必须放行（不能把正常代理当 SSRF 拦掉），
// 同时真实目标域名仍要单独判内网。
func TestOpenAICompatClientAllowsLocalProxy(t *testing.T) {
	// 本机代理端点：用真实监听的端口，验证拨号守卫对「用户自己配的代理」放行
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"经本机代理返回的标题"}}]}`)
	}))
	defer proxy.Close()

	original := aiProxyFromEnvironment
	aiProxyFromEnvironment = func(*http.Request) (*url.URL, error) {
		return url.Parse(proxy.URL)
	}
	t.Cleanup(func() { aiProxyFromEnvironment = original })

	parsed, err := url.Parse(proxy.URL)
	if err != nil {
		t.Fatalf("解析代理地址失败: %v", err)
	}
	addr := net.JoinHostPort(parsed.Hostname(), parsed.Port())
	if got := aiProxyAddress(&url.URL{Scheme: "https", Host: "ai-via-proxy.example.com"}); got != addr {
		t.Fatalf("代理地址解析不符: got %q want %q", got, addr)
	}

	client := OpenAICompatClient{lookupHost: func(ctx context.Context, host string) ([]net.IP, error) {
		return net.DefaultResolver.LookupIP(ctx, "ip", host)
	}}
	if allowed := client.proxyDialTargets(context.Background(), addr); !allowed[addr] {
		t.Fatalf("本机代理端点必须被放行: %v", allowed)
	}
	// 连接代理本身时拨号守卫必须放行（非本机初始目标也一样）
	guard := client.guardedDialContext(&net.Dialer{Timeout: 2 * time.Second}, false, addr)
	conn, dialErr := guard(context.Background(), "tcp", addr)
	if dialErr != nil {
		t.Fatalf("连接用户配置的本机代理必须放行: %v", dialErr)
	}
	_ = conn.Close()

	// 真实目标仍是公网域名：不得被内网守卫误拦
	if err := client.checkAIProxyTarget(context.Background(), "https://ai-via-proxy.example.com/v1/chat/completions"); err != nil {
		t.Fatalf("公网目标经代理不应被内网守卫拒绝: %v", err)
	}
	// 目标解析到内网：必须拦
	blocked := OpenAICompatClient{lookupHost: func(ctx context.Context, host string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("10.0.0.1")}, nil
	}}
	if err := blocked.checkAIProxyTarget(context.Background(), "https://ai-via-proxy.example.com/v1"); err == nil {
		t.Fatalf("经代理访问内网目标必须被拒绝")
	}
}

// TestOpenAICompatClientProxyRedirectBlocksDeniedDNS 覆盖 B1 完整代理重定向链路：
// 真实 guarded client 走本机代理成功访问 hop1（公网域名），收到 302 到 hop2（本地 DNS 解析到内网 IP）时，
// aiRedirectGuard 在建连/发包给代理前必须通过 checkAIProxyTarget 拦下 hop2，代理侧绝不能收到对 hop2 的 CONNECT。
func TestOpenAICompatClientProxyRedirectBlocksDeniedDNS(t *testing.T) {
	dummyTLS := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer dummyTLS.Close()

	var mu sync.Mutex
	var connectHosts []string
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "only CONNECT supported", http.StatusMethodNotAllowed)
			return
		}
		mu.Lock()
		connectHosts = append(connectHosts, r.Host)
		mu.Unlock()

		hj, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "hijack unsupported", http.StatusInternalServerError)
			return
		}
		conn, _, err := hj.Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return
		}
		tlsConn := tls.Server(conn, &tls.Config{Certificates: dummyTLS.TLS.Certificates})
		defer tlsConn.Close()
		req, err := http.ReadRequest(bufio.NewReader(tlsConn))
		if err != nil {
			return
		}
		_, _ = io.Copy(io.Discard, req.Body)
		_ = req.Body.Close()
		_, _ = io.WriteString(tlsConn, "HTTP/1.1 302 Found\r\nLocation: https://evil-internal.example.com/v1/chat/completions\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
	}))
	defer proxySrv.Close()

	proxyURL, err := url.Parse(proxySrv.URL)
	if err != nil {
		t.Fatalf("解析测试代理地址失败: %v", err)
	}
	originalProxy := aiProxyFromEnvironment
	aiProxyFromEnvironment = func(*http.Request) (*url.URL, error) {
		return proxyURL, nil
	}
	t.Cleanup(func() { aiProxyFromEnvironment = originalProxy })

	client := OpenAICompatClient{
		lookupHost: func(_ context.Context, host string) ([]net.IP, error) {
			switch host {
			case "hop1.example.com":
				return []net.IP{net.ParseIP("93.184.216.34")}, nil
			case "evil-internal.example.com":
				return []net.IP{net.ParseIP("10.0.0.1")}, nil
			default:
				return nil, net.UnknownNetworkError("unexpected host: " + host)
			}
		},
	}

	guarded, err := client.newGuardedHTTPClient("https://hop1.example.com/v1/chat/completions", 5*time.Second)
	if err != nil {
		t.Fatalf("构造真实守卫客户端失败: %v", err)
	}
	// 仅注入测试证书校验豁免，其余 Proxy/DialContext/CheckRedirect 均保持真实守卫链
	guarded.Transport.(*http.Transport).TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // 仅测试用自签证书
	client.HTTPClient = guarded

	cfg := AIConfig{
		Enabled:    true,
		BaseURL:    "https://hop1.example.com/v1",
		Model:      "test-model",
		APIKey:     testAIAPIKey,
		TimeoutSec: 5,
	}
	_, err = client.TestConnection(context.Background(), cfg)
	if err == nil {
		t.Fatalf("经代理 302 跳转到解析为内网的域名时必须拦截")
	}
	if !strings.Contains(err.Error(), "代理") || !strings.Contains(err.Error(), "保留网段") {
		t.Fatalf("拦截错误信息应包含代理与保留网段说明: %v", err)
	}
	if strings.Contains(err.Error(), testAIAPIKey) {
		t.Fatalf("拦截错误信息绝不能泄露明文 API Key: %v", err)
	}

	mu.Lock()
	hosts := append([]string(nil), connectHosts...)
	mu.Unlock()
	if len(hosts) != 1 || hosts[0] != "hop1.example.com:443" {
		t.Fatalf("代理仅应收到首跳 hop1.example.com:443 的 CONNECT，绝不能向跳板目标发起连接: got=%v", hosts)
	}
}
