package facade

import (
	"context"
	"fmt"
	"strings"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/ai"
	"assetry/internal/core/model"
)

const (
	defaultSimilarLimit = 12
	maxSimilarLimit     = 100
)

func (s *Service) GetAISettings(ctx context.Context) (AISettingsResponse, error) {
	return callMain(s, ctx, func() (AISettingsResponse, error) {
		if s.store == nil {
			return AISettingsResponse{}, errNoStore
		}
		out := AISettingsResponse{Settings: s.store.AISettings(), Progress: s.store.AISummaryProgress()}
		if loadErr := s.store.AISettingsLoadError(); loadErr != nil {
			out.LoadWarning = loadErr.Error()
		}
		return out, nil
	})
}

func (s *Service) SaveAISettings(ctx context.Context, req ai.AISettings) error {
	return s.dispatchMain(ctx, func() error {
		if s.store == nil {
			return errNoStore
		}
		if err := s.store.UpdateAISettings(req); err != nil {
			return err
		}
		if s.bg.TriggerAISummary != nil {
			s.bg.TriggerAISummary()
		}
		s.notifyChanged("ai:settings")
		return nil
	})
}

func (s *Service) TestAIProvider(ctx context.Context, req TestAIProviderRequest) (string, error) {
	if s.store == nil {
		return "", errNoStore
	}
	netCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return s.store.TestAIProvider(netCtx, req.Provider, strings.TrimSpace(req.Model))
}

func (s *Service) FetchAIModels(ctx context.Context, provider ai.AIProvider) ([]string, error) {
	if s.store == nil {
		return nil, errNoStore
	}
	netCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return s.store.FetchAIModels(netCtx, provider)
}

func (s *Service) RunAIRuleTrial(ctx context.Context, req AIRuleTrialRequest) (ai.AIRuleTrialResult, error) {
	job, err := callStore(s, ctx, func(st *core.LibraryStore) (ai.AIRuleTrialJob, error) {
		return st.PrepareAIRuleTrial(ai.AIRuleTrialInput{Rule: req.Rule, ItemID: strings.TrimSpace(req.ItemID)})
	})
	if err != nil {
		return ai.AIRuleTrialResult{}, err
	}
	netCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	return s.store.RunAIRuleTrial(netCtx, job)
}

func (s *Service) ApplyAIRuleTrial(ctx context.Context, result ai.AIRuleTrialResult) error {
	return s.withStore(ctx, func(st *core.LibraryStore) error {
		if err := st.ApplyAIRuleTrial(result); err != nil {
			return err
		}
		s.notifyChanged("ai:rule_apply")
		return nil
	})
}

func (s *Service) StartAISummaryBackfill(ctx context.Context) (BatchResultDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (BatchResultDTO, error) {
		prog, err := st.StartAISummaryBackfill()
		if err != nil {
			return BatchResultDTO{}, err
		}
		if s.bg.TriggerAISummary != nil {
			s.bg.TriggerAISummary()
		}
		s.notifyChanged("ai:backfill")
		return BatchResultDTO{Affected: prog.Total, Updated: prog.Total, Message: fmt.Sprintf("已排队 %d 组收藏等待生成 AI 标题与概要", prog.Total)}, nil
	})
}

func (s *Service) GetTriageQueue(ctx context.Context, limit int) ([]ItemGroupDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) ([]ItemGroupDTO, error) {
		return nonNilGroups(s.buildGroupsForItems(st, st.TriageQueue(time.Now(), limit))), nil
	})
}

func (s *Service) SnoozeItems(ctx context.Context, req SnoozeItemsRequest) (BatchMutationResponse, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (BatchMutationResponse, error) {
		n, err := st.SnoozeItems(req.ItemIDs, req.Days)
		if err == nil && n > 0 {
			s.notifyChanged("triage:snooze")
		}
		return BatchMutationResponse{Affected: n, Updated: n}, err
	})
}

func (s *Service) UnsnoozeItems(ctx context.Context, req UnsnoozeItemsRequest) (BatchMutationResponse, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (BatchMutationResponse, error) {
		n, err := st.UnsnoozeItems(req.ItemIDs)
		if err == nil && n > 0 {
			s.notifyChanged("triage:unsnooze")
		}
		return BatchMutationResponse{Affected: n, Updated: n}, err
	})
}

func (s *Service) GetRediscover(ctx context.Context, limit int) ([]ItemGroupDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) ([]ItemGroupDTO, error) {
		return nonNilGroups(s.buildGroupsForItems(st, st.RediscoverItems(time.Now(), limit))), nil
	})
}

func (s *Service) DismissRediscover(ctx context.Context, itemID string) error {
	return s.withStore(ctx, func(st *core.LibraryStore) error {
		if err := st.DismissRediscover(strings.TrimSpace(itemID), time.Now()); err != nil {
			return err
		}
		s.notifyChanged("triage:rediscover_dismiss")
		return nil
	})
}

func (s *Service) GetAIProviderPresets(ctx context.Context) ([]AIProviderPresetDTO, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	presets := ai.AIProviderPresets()
	out := make([]AIProviderPresetDTO, len(presets))
	for i, p := range presets {
		out[i] = AIProviderPresetDTO{ID: p.ID, Name: p.Name, Kind: p.Kind, BaseURL: p.BaseURL, Description: p.Description, RequiresAPIKey: p.RequiresAPIKey}
	}
	return out, nil
}

func (s *Service) RunAIAction(ctx context.Context, req RunAIActionRequest) (RunAIActionResponse, error) {
	action, itemID := strings.TrimSpace(req.Action), strings.TrimSpace(req.ItemID)
	if !ai.IsAIActionFeature(action) {
		return RunAIActionResponse{}, fmt.Errorf("未知的基础 AI 动作：%s（只支持 summarize、translate、key_points）", action)
	}
	if itemID == "" {
		return RunAIActionResponse{}, fmt.Errorf("执行 AI 动作缺少 itemId")
	}
	type prepared struct {
		input core.AIActionInput
		cfg   ai.AIConfig
	}
	snap, err := callStore(s, ctx, func(st *core.LibraryStore) (prepared, error) {
		input, err := st.PrepareAIActionInput(itemID, req.Selection)
		if err != nil {
			return prepared{}, err
		}
		cfg, err := st.AIActionConfig(action)
		return prepared{input: input, cfg: cfg}, err
	})
	if err != nil {
		return RunAIActionResponse{}, err
	}
	if strings.TrimSpace(snap.input.Text) == "" {
		return RunAIActionResponse{}, fmt.Errorf("该条目没有可处理的文本：标题、正文、OCR 与备注都为空，无法执行 AI 动作")
	}
	if ai.IsLoopbackBaseURL(snap.cfg.BaseURL) && s.bg.BeginAIActionLocal != nil {
		s.bg.BeginAIActionLocal()
		if s.bg.EndAIActionLocal != nil {
			defer s.bg.EndAIActionLocal()
		}
	}
	netCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	if s.store == nil {
		return RunAIActionResponse{}, errNoStore
	}
	res, err := s.store.RunAIActionWithConfig(netCtx, snap.cfg, action, snap.input.Text, strings.TrimSpace(req.TargetLang))
	if err != nil {
		return RunAIActionResponse{}, err
	}
	return RunAIActionResponse{Output: res.Output, Model: res.Model, Action: res.Action, CurrentNote: snap.input.CurrentNote}, nil
}

func (s *Service) ApplyAIActionNote(ctx context.Context, req ApplyAIActionNoteRequest) (ItemDetailDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (ItemDetailDTO, error) {
		id := strings.TrimSpace(req.ItemID)
		if err := st.ApplyAIActionNote(id, req.Content, req.ExpectedNote); err != nil {
			return ItemDetailDTO{}, err
		}
		stored, ok := findItem(st, id)
		if !ok {
			stored, ok = st.ItemByID(id)
		}
		if !ok {
			return ItemDetailDTO{}, fmt.Errorf("备注已写入，但条目索引刷新失败: %s", id)
		}
		s.notifyChanged("ai:action_note")
		return s.buildDetail(st, stored)
	})
}

func (s *Service) SaveAIActionMarkdown(ctx context.Context, req SaveAIActionMarkdownRequest) (ItemDetailDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (ItemDetailDTO, error) {
		created, err := st.SaveAIActionMarkdown(strings.TrimSpace(req.ItemID), strings.TrimSpace(req.Title), req.Content, strings.TrimSpace(req.TargetMountUID))
		if err != nil {
			return ItemDetailDTO{}, err
		}
		stored, ok := st.ItemByID(created.ID)
		if !ok {
			return ItemDetailDTO{}, fmt.Errorf("派生 Markdown 已创建，但条目索引刷新失败: %s", created.ID)
		}
		s.notifyChanged("ai:action_markdown")
		return s.buildDetail(st, stored)
	})
}

func (s *Service) triggerEmbeddingsNow() {
	if s.bg.TriggerEmbeddings != nil {
		s.bg.TriggerEmbeddings()
	}
}

func nonNilGroups(groups []ItemGroupDTO) []ItemGroupDTO {
	if groups == nil {
		return []ItemGroupDTO{}
	}
	return groups
}

func (s *Service) GetSimilarItems(ctx context.Context, req SimilarItemsRequest) ([]ItemGroupDTO, error) {
	itemID := strings.TrimSpace(req.ItemID)
	if itemID == "" {
		return nil, fmt.Errorf("相似素材请求缺少 itemId")
	}
	switch strings.ToLower(strings.TrimSpace(req.Space)) {
	case "", "auto", core.EmbeddingSpaceText, core.EmbeddingSpaceImage:
	default:
		return nil, fmt.Errorf("无效的相似空间: %q（只允许 auto / text / image）", req.Space)
	}
	return callStore(s, ctx, func(st *core.LibraryStore) ([]ItemGroupDTO, error) {
		item, ok := findItem(st, itemID)
		if !ok {
			return nil, fmt.Errorf("找不到条目: %s", req.ItemID)
		}
		limit := req.Limit
		if limit <= 0 {
			limit = defaultSimilarLimit
		} else if limit > maxSimilarLimit {
			limit = maxSimilarLimit
		}
		targetGroupKey := ""
		if g, ok := st.GroupForItem(item.ID); ok {
			targetGroupKey = g.Key
		}
		scored := st.SimilarItems(item.ID, req.Space, limit*3)
		items := make([]model.AssetItem, 0, len(scored))
		for _, hit := range scored {
			cand, ok := st.ItemByID(hit.ID)
			if !ok {
				continue
			}
			if targetGroupKey != "" {
				if g, ok := st.GroupForItem(cand.ID); ok && g.Key == targetGroupKey {
					continue
				}
			}
			items = append(items, cand)
		}
		groups := nonNilGroups(s.buildGroupsForItems(st, items))
		if len(groups) > limit {
			groups = groups[:limit]
		}
		return groups, nil
	})
}

func (s *Service) GetEmbeddingStatus(ctx context.Context) (EmbeddingStatusDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (EmbeddingStatusDTO, error) {
		st2 := st.EmbeddingStatus()
		return EmbeddingStatusDTO{TextModel: st2.TextModel, ImageModel: st2.ImageModel, Indexed: st2.Indexed, Total: st2.Total, Running: st2.Running, LastError: st2.LastError}, nil
	})
}

func (s *Service) RebuildEmbeddings(ctx context.Context) error {
	return s.withStore(ctx, func(st *core.LibraryStore) error {
		if err := st.RebuildEmbeddings(); err != nil {
			return err
		}
		s.triggerEmbeddingsNow()
		s.notifyChanged("embeddings:rebuild")
		return nil
	})
}
