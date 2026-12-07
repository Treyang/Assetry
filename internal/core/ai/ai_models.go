package ai

import (
	"assetry/internal/core/model"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
)

func BuildModelsURL(baseURL string) (string, error) {
	normalized, err := ValidateAIBaseURL(baseURL)
	if err != nil {
		return "", err
	}
	normalized = strings.TrimRight(strings.TrimSuffix(normalized, "/chat/completions"), "/")
	if strings.HasSuffix(normalized, "/models") {
		return normalized, nil
	}
	return normalized + "/models", nil
}

func (c OpenAICompatClient) ListModels(ctx context.Context, cfg AIConfig) ([]string, error) {
	endpoint, err := BuildModelsURL(cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	data, err := c.doGuardedRequest(ctx, cfg, http.MethodGet, endpoint, nil)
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
	seen := make(map[string]bool)
	models := make([]string, 0, len(raw.Data)+len(raw.Models))
	add := func(v string) {
		id := strings.TrimSpace(v)
		if id != "" && len([]rune(id)) <= 200 && !seen[id] {
			seen[id] = true
			models = append(models, id)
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

func UpdateProviderModelCache(configPath, providerID, baseURL string, models []string, fetchedAt int64) error {
	if strings.TrimSpace(configPath) == "" || strings.TrimSpace(providerID) == "" {
		return nil
	}
	state, err := inspectAIConfigFile(configPath)
	if err != nil {
		return err
	}
	if state.exists && state.kind == aiConfigFileFuture {
		return fmt.Errorf("配置来自更新版本的 assetry，模型缓存未写回")
	}
	if !state.exists || state.kind != aiConfigFileV2 {
		return nil
	}
	settings, err := LoadAISettings(configPath)
	if err != nil {
		return err
	}
	for i := range settings.Providers {
		if settings.Providers[i].ID == providerID {
			settings.Providers[i].Models = AIModelCache{
				FetchedAt: fetchedAt,
				IDs:       append([]string(nil), models...),
				BaseURL:   strings.TrimRight(strings.TrimSpace(baseURL), "/"),
			}
			if err := SaveAISettings(configPath, settings); err != nil {
				return fmt.Errorf("模型列表已拉取，但缓存保存失败: %w", err)
			}
			break
		}
	}
	return nil
}
