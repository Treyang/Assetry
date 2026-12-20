package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"

	"assetry/internal/core/model"
)

type EmbeddingClient interface {
	CreateEmbedding(ctx context.Context, cfg AIConfig, input string) ([]float32, error)
}

const aiMaxEmbeddingResponseBytes = 4 << 20

type aiEmbeddingRequest struct {
	Model string `json:"model"`
	Input string `json:"input"`
}
type aiEmbeddingResponse struct {
	Data []struct {
		Embedding []float32 `json:"embedding"`
		Index     int       `json:"index"`
	} `json:"data"`
	Model string `json:"model"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error"`
}

func BuildEmbeddingsURL(baseURL string) (string, error) {
	n, err := ValidateAIBaseURL(baseURL)
	if err != nil {
		return "", err
	}
	n = strings.TrimRight(strings.TrimSuffix(n, "/chat/completions"), "/")
	if strings.HasSuffix(n, "/embeddings") {
		return n, nil
	}
	return n + "/embeddings", nil
}

func (c OpenAICompatClient) CreateEmbedding(ctx context.Context, cfg AIConfig, input string) ([]float32, error) {
	cfg = NormalizeAIConfig(cfg)
	if cfg.Model == "" {
		return nil, fmt.Errorf("嵌入模型名称为空：请先在设置里为「语义嵌入」选择或填写模型名（如 bge-m3 或 qwen3-embedding）")
	}
	text := strings.TrimSpace(input)
	if text == "" {
		return nil, fmt.Errorf("没有可嵌入的文本：内容为空，已跳过本次嵌入")
	}
	endpoint, err := BuildEmbeddingsURL(cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(aiEmbeddingRequest{Model: cfg.Model, Input: text})
	if err != nil {
		return nil, fmt.Errorf("生成嵌入请求体失败: %w", err)
	}
	data, err := c.doGuardedRequestWithLimit(ctx, cfg, http.MethodPost, endpoint, body, aiMaxEmbeddingResponseBytes)
	if err != nil {
		return nil, err
	}
	var parsed aiEmbeddingResponse
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, fmt.Errorf("嵌入接口返回的不是合法 JSON：%s", model.TruncateRunes(strings.TrimSpace(RedactAPIKey(string(data), cfg.APIKey)), 160))
	}
	if parsed.Error != nil && strings.TrimSpace(parsed.Error.Message) != "" {
		return nil, fmt.Errorf("嵌入接口返回错误：%s", RedactAPIKey(strings.TrimSpace(parsed.Error.Message), cfg.APIKey))
	}
	if len(parsed.Data) == 0 {
		return nil, fmt.Errorf("嵌入接口未返回任何向量：请确认 BaseURL 是 OpenAI 兼容接口（需支持 /v1/embeddings）且模型是嵌入模型")
	}
	sort.SliceStable(parsed.Data, func(i, j int) bool { return parsed.Data[i].Index < parsed.Data[j].Index })
	if len(parsed.Data[0].Embedding) == 0 {
		return nil, fmt.Errorf("嵌入接口返回了空向量，已放弃本次结果")
	}
	if normalized, ok := normalizeEmbeddingVector(parsed.Data[0].Embedding); ok {
		return normalized, nil
	}
	return nil, fmt.Errorf("嵌入接口返回了零向量或非有限数值，已放弃本次结果")
}

func normalizeEmbeddingVector(vec []float32) ([]float32, bool) {
	var sumSq float64
	for _, v := range vec {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return nil, false
		}
		sumSq += float64(v) * float64(v)
	}
	if sumSq <= 0 {
		return nil, false
	}
	scale, out := float32(1.0/math.Sqrt(sumSq)), make([]float32, len(vec))
	for i, v := range vec {
		out[i] = v * scale
	}
	return out, true
}
