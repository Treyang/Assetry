package core

import (
	"context"
	"fmt"
	"strings"

	"assetry/internal/core/ai"
)

// AISettings 返回当前库绑定的 v2 AI 设置；读取失败时返回安全默认值。
func (s *LibraryStore) AISettings() ai.AISettings {
	if s == nil || strings.TrimSpace(s.aiConfigPath) == "" {
		return ai.DefaultAISettings()
	}
	settings, err := ai.LoadAISettings(s.aiConfigPath)
	if err != nil {
		return ai.DefaultAISettings()
	}
	return settings
}

// AISettingsLoadError 返回读取 ai-config.json 时的原始错误（供设置窗展示损坏/版本警告）。
func (s *LibraryStore) AISettingsLoadError() error {
	if s == nil || strings.TrimSpace(s.aiConfigPath) == "" {
		return nil
	}
	_, err := ai.LoadAISettings(s.aiConfigPath)
	return err
}

// TestAIProvider 用指定提供方与模型测试连通性。
func (s *LibraryStore) TestAIProvider(ctx context.Context, provider ai.AIProvider, modelName string) (string, error) {
	return s.TestAIConnection(ctx, ai.AIConfig{
		Enabled:    true,
		BaseURL:    provider.BaseURL,
		Model:      modelName,
		APIKey:     provider.APIKey,
		TimeoutSec: provider.TimeoutSec,
	})
}

// FetchAIModels 拉取模型并只合并已保存提供方的缓存；草稿提供方不落盘。
func (s *LibraryStore) FetchAIModels(ctx context.Context, provider ai.AIProvider) ([]string, error) {
	if _, err := ai.BuildModelsURL(provider.BaseURL); err != nil {
		return nil, err
	}
	lister, ok := s.aiClientOrDefault().(ai.AIModelLister)
	if !ok {
		return nil, fmt.Errorf("当前 AI 客户端不支持拉取模型列表")
	}
	models, err := lister.ListModels(ctx, ai.NormalizeAIConfig(ai.AIConfig{
		Enabled:    true,
		BaseURL:    provider.BaseURL,
		APIKey:     provider.APIKey,
		TimeoutSec: provider.TimeoutSec,
	}))
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(s.aiConfigPath) != "" && strings.TrimSpace(provider.ID) != "" {
		s.aiConfigMu.Lock()
		defer s.aiConfigMu.Unlock()
		if cacheErr := ai.UpdateProviderModelCache(s.aiConfigPath, provider.ID, provider.BaseURL, models, s.nowFn().Unix()); cacheErr != nil {
			return nil, cacheErr
		}
	}
	return models, nil
}

// UpdateAISettings 保存 v2 设置，作废旧任务并回收处理中状态。
func (s *LibraryStore) UpdateAISettings(settings ai.AISettings) error {
	if s == nil || strings.TrimSpace(s.aiConfigPath) == "" {
		return errAIConfigPathUnset
	}
	s.aiConfigMu.Lock()
	err := ai.SaveAISettings(s.aiConfigPath, settings)
	s.aiConfigMu.Unlock()
	if err != nil {
		return err
	}
	s.invalidateAISummaryGeneration()
	if s.db != nil && !s.IsLibraryReadOnly && !s.IsLibraryDisconnected {
		return s.updateAIStatusRows(map[string]string{aiTitleStatusProcessing: aiTitleStatusPending})
	}
	return nil
}
