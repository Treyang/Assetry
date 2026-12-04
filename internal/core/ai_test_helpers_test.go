package core

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"assetry/internal/core/ai"
)

const testAIAPIKey = "assetry-test-key-0000"

type aiChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type aiChatRequest struct {
	Model    string          `json:"model"`
	Messages []aiChatMessage `json:"messages"`
}

type aiChatTestServer struct {
	server   *httptest.Server
	requests []aiChatRequest
	auth     []string
	paths    []string
}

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

func (h *aiChatTestServer) config() ai.AIConfig {
	return ai.AIConfig{
		Enabled:    true,
		BaseURL:    h.server.URL + "/v1",
		Model:      "test-model",
		APIKey:     testAIAPIKey,
		TimeoutSec: 5,
	}
}

func validTestRule() ai.AIFeatureRule {
	return ai.AIFeatureRule{
		ID:     "r_test",
		Name:   "测试规则",
		Kind:   ai.AIRuleKindCustom,
		Prompt: "提炼核心事实",
		Scope:  ai.AIRuleScope{Area: ai.AIRuleAreaAll},
		Output: ai.AIRuleOutput{Target: ai.AIRuleOutputTargetMeta, Format: ai.AIRuleOutputFormatPlain, MaxChars: 600},
	}
}
