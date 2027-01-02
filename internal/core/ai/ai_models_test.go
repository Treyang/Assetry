package ai

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestBuildModelsURL(t *testing.T) {
	cases := map[string]string{
		"http://127.0.0.1:1234/v1/":                 "http://127.0.0.1:1234/v1/models",
		"http://127.0.0.1:1234/v1/chat/completions": "http://127.0.0.1:1234/v1/models",
		"http://127.0.0.1:1234/v1/models":           "http://127.0.0.1:1234/v1/models",
	}
	for input, want := range cases {
		got, err := BuildModelsURL(input)
		if err != nil || got != want {
			t.Fatalf("BuildModelsURL(%q)=%q err=%v want=%q", input, got, err, want)
		}
	}
}

func TestListModelsFormatsAndCache(t *testing.T) {
	responses := []string{
		`{"data":[{"id":" z-model "},{"id":"a-model"},{"id":"a-model"},{"id":""},{"id":"` + strings.Repeat("x", 201) + `"}]}`,
		`{"models":[{"name":"z-model"},{"id":"a-model","name":"显示名"},{"id":"models/demo"}]}`,
	}
	for _, response := range responses {
		var method, path, auth string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			method, path, auth = r.Method, r.URL.Path, r.Header.Get("Authorization")
			_, _ = w.Write([]byte(response))
		}))
		cfg := AIConfig{BaseURL: server.URL + "/v1/chat/completions", APIKey: testAIAPIKey, TimeoutSec: 5}
		models, err := (OpenAICompatClient{}).ListModels(context.Background(), cfg)
		server.Close()
		if err != nil {
			t.Fatal(err)
		}
		if method != http.MethodGet || path != "/v1/models" || auth != "Bearer "+testAIAPIKey {
			t.Fatalf("模型请求不符: %s %s %q", method, path, auth)
		}
		if len(models) < 2 || models[0] != "a-model" {
			t.Fatalf("模型清洗排序不符: %v", models)
		}
	}
	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"data":[]}`)) }))
	defer empty.Close()
	if _, err := (OpenAICompatClient{}).ListModels(context.Background(), AIConfig{BaseURL: empty.URL}); err == nil || !strings.Contains(err.Error(), "手动输入") {
		t.Fatalf("空列表应提示手动输入: %v", err)
	}
}

func TestListModelsSharesSecurityGuards(t *testing.T) {
	client := OpenAICompatClient{lookupHost: func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP("127.0.0.1")}, nil }}
	_, err := client.ListModels(context.Background(), AIConfig{BaseURL: "https://rebind.example.com/v1", APIKey: testAIAPIKey})
	if err == nil || !strings.Contains(err.Error(), "保留网段") || strings.Contains(err.Error(), testAIAPIKey) {
		t.Fatalf("模型拉取必须复用 DNS 与脱敏守卫: %v", err)
	}
	original := aiProxyFromEnvironment
	aiProxyFromEnvironment = func(*http.Request) (*url.URL, error) { return url.Parse("http://127.0.0.1:7890") }
	t.Cleanup(func() { aiProxyFromEnvironment = original })
	_, err = client.ListModels(context.Background(), AIConfig{BaseURL: "https://proxy.example.com/v1", APIKey: testAIAPIKey})
	if err == nil || !strings.Contains(err.Error(), "代理") {
		t.Fatalf("模型拉取必须复用代理预检: %v", err)
	}
	aiProxyFromEnvironment = func(*http.Request) (*url.URL, error) { return nil, nil }
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("跨 Host 重定向泄露了密钥")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"id": "safe-model"}}})
	}))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/v1/models", http.StatusFound)
	}))
	defer source.Close()
	injected := OpenAICompatClient{HTTPClient: &http.Client{CheckRedirect: (OpenAICompatClient{}).aiRedirectGuard(true)}}
	models, err := injected.ListModels(context.Background(), AIConfig{BaseURL: strings.Replace(source.URL, "127.0.0.1", "localhost", 1), APIKey: testAIAPIKey})
	if err != nil || len(models) != 1 || models[0] != "safe-model" {
		t.Fatalf("重定向模型拉取失败: %v err=%v", models, err)
	}
}

func TestAutoDetectAnthropicAndOllamaBareURL(t *testing.T) {
	// 1) Anthropic 协议自动识别（sk-ant- 或 /messages 或 api.anthropic.com）：x-api-key + anthropic-version + /v1/models + /v1/messages
	var gotPaths, gotXKey, gotVersion, gotAuth []string
	var gotSystem string
	anthropicSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPaths = append(gotPaths, r.URL.Path)
		gotXKey = append(gotXKey, r.Header.Get("x-api-key"))
		gotVersion = append(gotVersion, r.Header.Get("anthropic-version"))
		gotAuth = append(gotAuth, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]string{{"id": "claude-sonnet-4-20250514"}, {"id": "claude-haiku-4-20250514"}},
			})
		case "/v1/messages":
			var req aiAnthropicRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			gotSystem = req.System
			_ = json.NewEncoder(w).Encode(map[string]any{
				"content": []map[string]string{{"type": "text", "text": `{"title":"自动识别测试标题","summary":"Anthropic 原生接口正文概要"}`}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer anthropicSrv.Close()

	antKey := "sk-ant-api03-test-key-9999"
	antCfg := AIConfig{BaseURL: anthropicSrv.URL, APIKey: antKey, Model: "claude-sonnet-4-20250514", TimeoutSec: 5}
	if !isAnthropicConfig(AIConfig{BaseURL: "https://api.anthropic.com", APIKey: "custom-key"}) {
		t.Fatal("https://api.anthropic.com 应自动识别为 Anthropic 协议")
	}
	models, err := (OpenAICompatClient{}).ListModels(context.Background(), antCfg)
	if err != nil {
		t.Fatalf("Anthropic 拉取模型失败: %v", err)
	}
	if len(models) != 2 || models[0] != "claude-haiku-4-20250514" || models[1] != "claude-sonnet-4-20250514" {
		t.Fatalf("Anthropic 模型列表不符: %v", models)
	}
	out, err := (OpenAICompatClient{}).SummarizeTitleAndSummary(context.Background(), antCfg, AISummaryInput{Text: "测试 Anthropic 自动摘要"})
	if err != nil {
		t.Fatalf("Anthropic 标题摘要失败: %v", err)
	}
	if out.Title != "自动识别测试标题" || !strings.Contains(out.Summary, "Anthropic") {
		t.Fatalf("Anthropic 解析结果不符: %+v", out)
	}
	if len(gotPaths) != 2 || gotPaths[0] != "/v1/models" || gotPaths[1] != "/v1/messages" {
		t.Fatalf("Anthropic 路径不符: %v", gotPaths)
	}
	if gotXKey[0] != antKey || gotXKey[1] != antKey || gotVersion[0] != aiAnthropicVersion || gotAuth[0] != "" || gotSystem == "" {
		t.Fatalf("Anthropic 请求头或 system 字段不符: xkey=%v ver=%v auth=%v sys=%q", gotXKey, gotVersion, gotAuth, gotSystem)
	}

	// 2) Ollama 裸地址（无 /v1）：/v1/models 与 /models 均 404 时自动回退 /api/tags；对话自动走 /v1/chat/completions
	var ollamaPaths []string
	ollamaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ollamaPaths = append(ollamaPaths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/tags":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]string{{"name": "qwen2.5:7b"}, {"name": "llama3.2:latest"}},
			})
		case "/v1/chat/completions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{"message": map[string]string{"content": "OK"}}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ollamaSrv.Close()

	ollamaCfg := AIConfig{BaseURL: ollamaSrv.URL, Model: "qwen2.5:7b", TimeoutSec: 5}
	oModels, err := (OpenAICompatClient{}).ListModels(context.Background(), ollamaCfg)
	if err != nil {
		t.Fatalf("Ollama 裸地址拉取模型失败: %v", err)
	}
	if len(oModels) != 2 || oModels[0] != "llama3.2:latest" || oModels[1] != "qwen2.5:7b" {
		t.Fatalf("Ollama 模型列表不符: %v", oModels)
	}
	msg, err := (OpenAICompatClient{}).TestConnection(context.Background(), ollamaCfg)
	if err != nil || !strings.Contains(msg, "连接成功") {
		t.Fatalf("Ollama 裸地址连通测试失败: %q err=%v", msg, err)
	}
	if !strings.Contains(strings.Join(ollamaPaths, ","), "/api/tags") || !strings.Contains(strings.Join(ollamaPaths, ","), "/v1/chat/completions") {
		t.Fatalf("Ollama 自动探测路径不符: %v", ollamaPaths)
	}

	// 3) Anthropic 跨 Host 重定向不得泄露 x-api-key
	antTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "" || r.Header.Get("Authorization") != "" {
			t.Error("Anthropic 跨 Host 重定向泄露了密钥")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"id": "claude-safe"}}})
	}))
	defer antTarget.Close()
	antSrc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, antTarget.URL+"/v1/models", http.StatusFound)
	}))
	defer antSrc.Close()
	antClient := OpenAICompatClient{HTTPClient: &http.Client{CheckRedirect: (OpenAICompatClient{}).aiRedirectGuard(true)}}
	antModels, err := antClient.ListModels(context.Background(), AIConfig{BaseURL: strings.Replace(antSrc.URL, "127.0.0.1", "localhost", 1), APIKey: antKey})
	if err != nil || len(antModels) != 1 || antModels[0] != "claude-safe" {
		t.Fatalf("Anthropic 重定向拉取失败: %v err=%v", antModels, err)
	}
}
