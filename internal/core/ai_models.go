package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
)

// BuildModelsURL 规范化拼接 /models，容忍误填到 /chat/completions 的地址。
func BuildModelsURL(baseURL string) (string, error) {
	normalized, err := ValidateAIBaseURL(baseURL)
	if err != nil {
		return "", err
	}
	normalized = strings.TrimSuffix(normalized, "/chat/completions")
	normalized = strings.TrimRight(normalized, "/")
	if strings.HasSuffix(normalized, "/models") {
		return normalized, nil
	}
	return normalized + "/models", nil
}

// ListModels 拉取并规范化模型 ID，兼容 OpenAI data[] 与部分本机服务 models[] 格式。
func (c OpenAICompatClient) ListModels(ctx context.Context, cfg AIConfig) ([]string, error) {
	endpoint, err := BuildModelsURL(cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	data, err := c.doGuardedRequest(ctx, cfg, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Models []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		excerpt := truncateRunes(strings.TrimSpace(redactAPIKey(string(data), cfg.APIKey)), 160)
		return nil, fmt.Errorf("模型列表接口返回的不是合法 JSON：%s", excerpt)
	}
	seen := make(map[string]bool)
	models := make([]string, 0, len(payload.Data)+len(payload.Models))
	add := func(raw string) {
		id := strings.TrimSpace(raw)
		if id == "" || len([]rune(id)) > 200 || seen[id] {
			return
		}
		seen[id] = true
		models = append(models, id)
	}
	for _, model := range payload.Data {
		add(model.ID)
	}
	for _, model := range payload.Models {
		add(model.ID)
		if model.ID == "" {
			add(model.Name)
		}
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

// FetchAIModels 拉取模型并只合并已保存提供方的缓存；草稿提供方不落盘。
func (s *LibraryStore) FetchAIModels(ctx context.Context, provider AIProvider) ([]string, error) {
	if _, err := BuildModelsURL(provider.BaseURL); err != nil {
		return nil, err
	}
	lister, ok := s.aiClientOrDefault().(AIModelLister)
	if !ok {
		return nil, fmt.Errorf("当前 AI 客户端不支持拉取模型列表")
	}
	models, err := lister.ListModels(ctx, normalizeAIConfig(AIConfig{Enabled: true, BaseURL: provider.BaseURL, APIKey: provider.APIKey, TimeoutSec: provider.TimeoutSec}))
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(s.aiConfigPath) != "" && strings.TrimSpace(provider.ID) != "" {
		s.aiConfigMu.Lock()
		defer s.aiConfigMu.Unlock()
		state, inspectErr := inspectAIConfigFile(s.aiConfigPath)
		if inspectErr != nil {
			return nil, inspectErr
		}
		if state.exists && state.kind == aiConfigFileFuture {
			return nil, fmt.Errorf("配置来自更新版本的 assetry，模型缓存未写回")
		}
		if state.exists && state.kind == aiConfigFileV2 {
			settings, decodeErr := LoadAISettings(s.aiConfigPath)
			if decodeErr != nil {
				return nil, decodeErr
			}
			for i := range settings.Providers {
				if settings.Providers[i].ID != provider.ID {
					continue
				}
				settings.Providers[i].Models = AIModelCache{FetchedAt: s.nowFn().Unix(), IDs: append([]string(nil), models...), BaseURL: strings.TrimRight(strings.TrimSpace(provider.BaseURL), "/")}
				if saveErr := SaveAISettings(s.aiConfigPath, settings); saveErr != nil {
					return nil, fmt.Errorf("模型列表已拉取，但缓存保存失败: %w", saveErr)
				}
				break
			}
		}
	}
	return models, nil
}
