package core

import (
	"assetry/internal/core/ai"
	"context"
	"fmt"
	"os"
	"strings"
)

func (s *LibraryStore) invalidateAISettingsCache() {
	if s == nil {
		return
	}
	s.aiSettingsCacheMu.Lock()
	s.aiSettingsCacheValid = false
	s.aiSettingsCacheMu.Unlock()
}

// loadAISettingsCached 按路径 + 文件 ModTime + Size 缓存 ai-config.json，避免后台队列每次领取任务重复读盘与反序列化。
func (s *LibraryStore) loadAISettingsCached() (ai.AISettings, error) {
	if s == nil || strings.TrimSpace(s.aiConfigPath) == "" {
		return ai.DefaultAISettings(), errAIConfigPathUnset
	}
	path := strings.TrimSpace(s.aiConfigPath)
	if st, statErr := os.Stat(path); statErr == nil {
		s.aiSettingsCacheMu.Lock()
		if s.aiSettingsCacheValid && s.aiSettingsCachePath == path && s.aiSettingsCacheMod.Equal(st.ModTime()) && s.aiSettingsCacheSize == st.Size() {
			val := s.aiSettingsCacheVal
			s.aiSettingsCacheMu.Unlock()
			return val, nil
		}
		s.aiSettingsCacheMu.Unlock()
	}
	settings, err := ai.LoadAISettings(path)
	if err != nil {
		s.invalidateAISettingsCache()
		return ai.DefaultAISettings(), err
	}
	if st, statErr := os.Stat(path); statErr == nil {
		s.aiSettingsCacheMu.Lock()
		s.aiSettingsCachePath = path
		s.aiSettingsCacheMod = st.ModTime()
		s.aiSettingsCacheSize = st.Size()
		s.aiSettingsCacheVal = settings
		s.aiSettingsCacheValid = true
		s.aiSettingsCacheMu.Unlock()
	}
	return settings, nil
}

func (s *LibraryStore) AISettings() ai.AISettings {
	if s != nil && strings.TrimSpace(s.aiConfigPath) != "" {
		if settings, err := s.loadAISettingsCached(); err == nil {
			return settings
		}
	}
	return ai.DefaultAISettings()
}
func (s *LibraryStore) AISettingsLoadError() error {
	if s == nil || strings.TrimSpace(s.aiConfigPath) == "" {
		return nil
	}
	_, err := s.loadAISettingsCached()
	return err
}
func (s *LibraryStore) TestAIProvider(ctx context.Context, provider ai.AIProvider, modelName string) (string, error) {
	return s.TestAIConnection(ctx, ai.AIConfig{Enabled: true, BaseURL: provider.BaseURL, Model: modelName, APIKey: provider.APIKey, TimeoutSec: provider.TimeoutSec})
}
func (s *LibraryStore) FetchAIModels(ctx context.Context, provider ai.AIProvider) ([]string, error) {
	if _, err := ai.BuildModelsURL(provider.BaseURL); err != nil {
		return nil, err
	}
	lister, ok := s.aiClientOrDefault().(ai.AIModelLister)
	if !ok {
		return nil, fmt.Errorf("当前 AI 客户端不支持拉取模型列表")
	}
	models, err := lister.ListModels(ctx, ai.NormalizeAIConfig(ai.AIConfig{Enabled: true, BaseURL: provider.BaseURL, APIKey: provider.APIKey, TimeoutSec: provider.TimeoutSec}))
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(s.aiConfigPath) != "" && strings.TrimSpace(provider.ID) != "" {
		s.aiConfigMu.Lock()
		defer s.aiConfigMu.Unlock()
		if err := ai.UpdateProviderModelCache(s.aiConfigPath, provider.ID, provider.BaseURL, models, s.nowFn().Unix()); err != nil {
			return nil, err
		}
		s.invalidateAISettingsCache()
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
	s.invalidateAISettingsCache()
	if err != nil {
		return err
	}
	return s.afterSaveAIConfig()
}
