package ai

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// embeddingTestServer 是模拟 Ollama / OpenAI /v1/embeddings 的环回测试服务端。
type embeddingTestServer struct {
	server   *httptest.Server
	paths    []string
	auth     []string
	requests []aiEmbeddingRequest
	reply    map[string]any
}

func newEmbeddingTestServer(t *testing.T, reply map[string]any) *embeddingTestServer {
	t.Helper()
	harness := &embeddingTestServer{reply: reply}
	harness.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		harness.paths = append(harness.paths, r.URL.Path)
		harness.auth = append(harness.auth, r.Header.Get("Authorization"))
		var payload aiEmbeddingRequest
		if err := json.NewDecoder(r.Body).Decode(&payload); err == nil {
			harness.requests = append(harness.requests, payload)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(reply)
	}))
	t.Cleanup(harness.server.Close)
	return harness
}

func (h *embeddingTestServer) config() AIConfig {
	return AIConfig{
		Enabled:    true,
		BaseURL:    h.server.URL + "/v1",
		Model:      "bge-m3",
		TimeoutSec: 5,
	}
}

func TestCreateEmbeddingLoopbackOllamaSim(t *testing.T) {
	harness := newEmbeddingTestServer(t, map[string]any{
		"data":  []map[string]any{{"embedding": []float32{3, 4}, "index": 0}},
		"model": "bge-m3",
	})
	client := OpenAICompatClient{}
	vec, err := client.CreateEmbedding(context.Background(), harness.config(), "花园里的猫")
	if err != nil {
		t.Fatalf("环回嵌入请求失败: %v", err)
	}
	// [3,4] L2 归一化应为 [0.6, 0.8]，模长为 1。
	if len(vec) != 2 || math.Abs(float64(vec[0]-0.6)) > 1e-6 || math.Abs(float64(vec[1]-0.8)) > 1e-6 {
		t.Fatalf("归一化向量不符: %v", vec)
	}
	if len(harness.paths) != 1 || harness.paths[0] != "/v1/embeddings" {
		t.Fatalf("请求路径不符: %v", harness.paths)
	}
	if len(harness.requests) != 1 || harness.requests[0].Model != "bge-m3" || harness.requests[0].Input != "花园里的猫" {
		t.Fatalf("请求体不符: %+v", harness.requests)
	}
}

func TestCreateEmbeddingRejectsInvalidInputLocally(t *testing.T) {
	harness := newEmbeddingTestServer(t, map[string]any{
		"data": []map[string]any{{"embedding": []float32{1, 0}, "index": 0}},
	})
	client := OpenAICompatClient{}
	cfg := harness.config()
	if _, err := client.CreateEmbedding(context.Background(), cfg, "   "); err == nil {
		t.Fatal("空文本应本地拒绝")
	}
	cfg.Model = ""
	if _, err := client.CreateEmbedding(context.Background(), cfg, "文本"); err == nil {
		t.Fatal("空模型名应本地拒绝")
	}
	if len(harness.paths) != 0 {
		t.Fatalf("本地校验失败时不应发起任何请求，实际路径: %v", harness.paths)
	}
}

func TestCreateEmbeddingSSRFRejectsPrivateAndReserved(t *testing.T) {
	client := OpenAICompatClient{}
	badURLs := []string{
		"http://10.0.0.5:11434/v1",     // 私网 http（非环回）
		"http://192.168.1.20:11434/v1", // 私网 http
		"https://192.168.1.20/v1",      // 私网 https 字面 IP
		"https://172.16.0.9/v1",        // 私网 172.16/12
		"https://[fe80::1]/v1",         // 链路本地 IPv6
		"https://printer.local/v1",     // 局域网 .local 域名
	}
	for _, base := range badURLs {
		cfg := AIConfig{Enabled: true, BaseURL: base, Model: "bge-m3", TimeoutSec: 5}
		if _, err := client.CreateEmbedding(context.Background(), cfg, "测试文本"); err == nil {
			t.Fatalf("应拒绝内网/保留地址 %q，本次却成功", base)
		}
	}
}

func TestCreateEmbeddingErrorPayloads(t *testing.T) {
	cases := []struct {
		name  string
		reply map[string]any
	}{
		{"空 data", map[string]any{"data": []map[string]any{}}},
		{"零向量", map[string]any{"data": []map[string]any{{"embedding": []float32{0, 0}, "index": 0}}}},
		{"接口错误体", map[string]any{"error": map[string]any{"message": "model not found"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			harness := newEmbeddingTestServer(t, tc.reply)
			client := OpenAICompatClient{}
			if _, err := client.CreateEmbedding(context.Background(), harness.config(), "文本"); err == nil {
				t.Fatalf("%s 应报错", tc.name)
			}
		})
	}
}

func TestBuildEmbeddingsURL(t *testing.T) {
	cases := []struct{ base, want string }{
		{"http://127.0.0.1:11434/v1", "http://127.0.0.1:11434/v1/embeddings"},
		{"http://127.0.0.1:11434/v1/", "http://127.0.0.1:11434/v1/embeddings"},
		{"http://127.0.0.1:11434/v1/embeddings", "http://127.0.0.1:11434/v1/embeddings"},
		{"http://127.0.0.1:1234/v1/chat/completions", "http://127.0.0.1:1234/v1/embeddings"},
		{"https://api.example.com/v1", "https://api.example.com/v1/embeddings"},
	}
	for _, tc := range cases {
		got, err := BuildEmbeddingsURL(tc.base)
		if err != nil {
			t.Fatalf("BuildEmbeddingsURL(%q) 报错: %v", tc.base, err)
		}
		if got != tc.want {
			t.Fatalf("BuildEmbeddingsURL(%q) = %q, want %q", tc.base, got, tc.want)
		}
	}
	if _, err := BuildEmbeddingsURL("http://example.com/v1"); err == nil {
		t.Fatal("公网 http 应被拒绝（只有环回允许 http）")
	}
	if !strings.Contains("embedding", AIFeatureEmbedding) {
		t.Fatalf("AIFeatureEmbedding 键应为 embedding，实际 %q", AIFeatureEmbedding)
	}
	// 默认设置应含 embedding 绑定且默认未启用（零网络请求回退 Swift）。
	settings := DefaultAISettings()
	binding, ok := settings.Features[AIFeatureEmbedding]
	if !ok || binding.Enabled {
		t.Fatalf("默认 embedding 绑定应存在且未启用: %+v ok=%v", binding, ok)
	}
}
