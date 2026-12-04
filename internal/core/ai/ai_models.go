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
		excerpt := model.TruncateRunes(strings.TrimSpace(RedactAPIKey(string(data), cfg.APIKey)), 160)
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

// UpdateProviderModelCache 将拉取到的模型列表写入指定已保存提供方的模型缓存；
// 若配置文件为未来版本则拒绝写回。调用方需自行加锁保护同一配置文件的并发写回。
func UpdateProviderModelCache(configPath, providerID, baseURL string, models []string, fetchedAt int64) error {
	if strings.TrimSpace(configPath) == "" || strings.TrimSpace(providerID) == "" {
		return nil
	}
	state, inspectErr := inspectAIConfigFile(configPath)
	if inspectErr != nil {
		return inspectErr
	}
	if state.exists && state.kind == aiConfigFileFuture {
		return fmt.Errorf("配置来自更新版本的 assetry，模型缓存未写回")
	}
	if state.exists && state.kind == aiConfigFileV2 {
		settings, decodeErr := LoadAISettings(configPath)
		if decodeErr != nil {
			return decodeErr
		}
		for i := range settings.Providers {
			if settings.Providers[i].ID != providerID {
				continue
			}
			settings.Providers[i].Models = AIModelCache{
				FetchedAt: fetchedAt,
				IDs:       append([]string(nil), models...),
				BaseURL:   strings.TrimRight(strings.TrimSpace(baseURL), "/"),
			}
			if saveErr := SaveAISettings(configPath, settings); saveErr != nil {
				return fmt.Errorf("模型列表已拉取，但缓存保存失败: %w", saveErr)
			}
			break
		}
	}
	return nil
}
