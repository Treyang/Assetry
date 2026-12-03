package core

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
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

func TestFetchAIModelsMergesOnlySavedProvider(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"model-b"},{"id":"model-a"}]}`))
	}))
	defer server.Close()
	store := newTestLibraryStore(t)
	path := filepath.Join(t.TempDir(), "ai-config.json")
	store.SetAIConfigPath(path)
	settings := DefaultAISettings()
	settings.Providers = []AIProvider{{ID: "p_saved", Name: "原名称", BaseURL: server.URL, TimeoutSec: 10}, {ID: "p_other", Name: "保留我", BaseURL: "https://other.example.com/v1"}}
	if err := SaveAISettings(path, settings); err != nil {
		t.Fatal(err)
	}
	provider := settings.Providers[0]
	provider.Name = "未保存草稿名"
	models, err := store.FetchAIModels(context.Background(), provider)
	if err != nil || len(models) != 2 {
		t.Fatalf("拉取失败: %v err=%v", models, err)
	}
	after, err := LoadAISettings(path)
	if err != nil || after.Providers[0].Name != "原名称" || after.Providers[0].Models.FetchedAt == 0 || len(after.Providers[0].Models.IDs) != 2 || after.Providers[1].Name != "保留我" {
		t.Fatalf("缓存合并不符: %+v err=%v", after, err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("配置权限应为 0600: %04o", info.Mode().Perm())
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
