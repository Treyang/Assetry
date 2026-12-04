package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"assetry/internal/core/ai"
)

func TestFetchAIModelsMergesOnlySavedProvider(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"model-b"},{"id":"model-a"}]}`))
	}))
	defer server.Close()
	store := newTestLibraryStore(t)
	path := filepath.Join(t.TempDir(), "ai-config.json")
	store.SetAIConfigPath(path)
	settings := ai.DefaultAISettings()
	settings.Providers = []ai.AIProvider{
		{ID: "p_saved", Name: "原名称", BaseURL: server.URL, TimeoutSec: 10},
		{ID: "p_other", Name: "保留我", BaseURL: "https://other.example.com/v1"},
	}
	if err := ai.SaveAISettings(path, settings); err != nil {
		t.Fatal(err)
	}
	provider := settings.Providers[0]
	provider.Name = "未保存草稿名"
	models, err := store.FetchAIModels(context.Background(), provider)
	if err != nil || len(models) != 2 {
		t.Fatalf("拉取失败: %v err=%v", models, err)
	}
	after, err := ai.LoadAISettings(path)
	if err != nil || after.Providers[0].Name != "原名称" || after.Providers[0].Models.FetchedAt == 0 || len(after.Providers[0].Models.IDs) != 2 || after.Providers[1].Name != "保留我" {
		t.Fatalf("缓存合并不符: %+v err=%v", after, err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("配置权限应为 0600: %04o", info.Mode().Perm())
	}
}
