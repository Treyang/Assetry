package core

import (
	"context"
	"fmt"
	"strings"

	"assetry/internal/core/ai"
)

func (s *LibraryStore) AISettings() ai.AISettings {
	if s == nil || strings.TrimSpace(s.aiConfigPath) == "" {
		return ai.DefaultAISettings()
	}
	if settings, err := ai.LoadAISettings(s.aiConfigPath); err == nil {
		return settings
	}
	return ai.DefaultAISettings()
}

func (s *LibraryStore) AISettingsLoadError() error {
	if s == nil || strings.TrimSpace(s.aiConfigPath) == "" {
		return nil
	}
	_, err := ai.LoadAISettings(s.aiConfigPath)
	return err
}

func (s *LibraryStore) TestAIProvider(ctx context.Context, provider ai.AIProvider, modelName string) (string, error) {
	return s.TestAIConnection(ctx, ai.AIConfig{
		Enabled: true, BaseURL: provider.BaseURL, Model: modelName, APIKey: provider.APIKey, TimeoutSec: provider.TimeoutSec,
	})
}

func (s *LibraryStore) FetchAIModels(ctx context.Context, provider ai.AIProvider) ([]string, error) {
	if _, err := ai.BuildModelsURL(provider.BaseURL); err != nil {
		return nil, err
	}
	lister, ok := s.aiClientOrDefault().(ai.AIModelLister)
	if !ok {
		return nil, fmt.Errorf("当前 AI 客户端不支持拉取模型列表")
	}
	models, err := lister.ListModels(ctx, ai.NormalizeAIConfig(ai.AIConfig{
		Enabled: true, BaseURL: provider.BaseURL, APIKey: provider.APIKey, TimeoutSec: provider.TimeoutSec,
	}))
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(s.aiConfigPath) != "" && strings.TrimSpace(provider.ID) != "" {
		s.aiConfigMu.Lock()
		defer s.aiConfigMu.Unlock()
		if err := ai.UpdateProviderModelCache(s.aiConfigPath, provider.ID, provider.BaseURL, models, s.nowFn().Unix()); err != nil {
			return nil, err
		}
	}
	return models, nil
}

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
