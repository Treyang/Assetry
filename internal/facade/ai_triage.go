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
		return BatchResultDTO{
			Affected: prog.Total, Updated: prog.Total,
			Message: fmt.Sprintf("已排队 %d 组收藏等待生成 AI 标题与概要", prog.Total),
		}, nil
	})
}

// WatchDocument 为文档工作台当前编辑的单文件启停监听（itemID 为空表示停止监听）。

// GetTriageQueue 返回待整理分诊队列（组卡视图）。
func (s *Service) GetTriageQueue(ctx context.Context, limit int) ([]ItemGroupDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) ([]ItemGroupDTO, error) {
		items := st.TriageQueue(time.Now(), limit)
		groups := s.buildGroupsForItems(st, items)
		if groups == nil {
			groups = []ItemGroupDTO{}
		}
		return groups, nil
	})
}

// SnoozeItems 批量延后（单事务整批写入，前端 Cmd+Z 可整批撤回）。
func (s *Service) SnoozeItems(ctx context.Context, req SnoozeItemsRequest) (BatchMutationResponse, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (BatchMutationResponse, error) {
		n, err := st.SnoozeItems(req.ItemIDs, req.Days)
		if err != nil {
			return BatchMutationResponse{}, err
		}
		if n > 0 {
			s.notifyChanged("triage:snooze")
		}
		return BatchMutationResponse{Affected: n, Updated: n}, nil
	})
}

// UnsnoozeItems 整批撤销延后（供 Cmd+Z 单步撤回）。
func (s *Service) UnsnoozeItems(ctx context.Context, req UnsnoozeItemsRequest) (BatchMutationResponse, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (BatchMutationResponse, error) {
		n, err := st.UnsnoozeItems(req.ItemIDs)
		if err != nil {
			return BatchMutationResponse{}, err
		}
		if n > 0 {
			s.notifyChanged("triage:unsnooze")
		}
		return BatchMutationResponse{Affected: n, Updated: n}, nil
	})
}

// GetRediscover 返回今日确定性重温条目（组卡视图）。
func (s *Service) GetRediscover(ctx context.Context, limit int) ([]ItemGroupDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) ([]ItemGroupDTO, error) {
		items := st.RediscoverItems(time.Now(), limit)
		groups := s.buildGroupsForItems(st, items)
		if groups == nil {
			groups = []ItemGroupDTO{}
		}
		return groups, nil
	})
}

// DismissRediscover 记录一次重温关闭，避免该条目短期内重复出现。
func (s *Service) DismissRediscover(ctx context.Context, itemID string) error {
	return s.withStore(ctx, func(st *core.LibraryStore) error {
		if err := st.DismissRediscover(strings.TrimSpace(itemID), time.Now()); err != nil {
			return err
		}
		s.notifyChanged("triage:rediscover_dismiss")
		return nil
	})
}

// GetAIProviderPresets 返回 OpenAI 兼容 / Ollama / LM Studio 一键预设。
func (s *Service) GetAIProviderPresets(ctx context.Context) ([]AIProviderPresetDTO, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	presets := ai.AIProviderPresets()
	out := make([]AIProviderPresetDTO, 0, len(presets))
	for _, p := range presets {
		out = append(out, AIProviderPresetDTO{
			ID: p.ID, Name: p.Name, Kind: p.Kind, BaseURL: p.BaseURL,
			Description: p.Description, RequiresAPIKey: p.RequiresAPIKey,
		})
	}
	return out, nil
}

// RunAIAction 执行一次基础 AI 动作：主线程只做输入快照，网络请求在当前协程（非主线程）执行；
// 目标为本机环回时经回调暂停后台摘要队列（计数门控），结束自动恢复并补泵。
func (s *Service) RunAIAction(ctx context.Context, req RunAIActionRequest) (RunAIActionResponse, error) {
	action := strings.TrimSpace(req.Action)
	if !ai.IsAIActionFeature(action) {
		return RunAIActionResponse{}, fmt.Errorf("未知的基础 AI 动作：%s（只支持 summarize、translate、key_points）", action)
	}
	itemID := strings.TrimSpace(req.ItemID)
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
		if err != nil {
			return prepared{}, err
		}
		return prepared{input: input, cfg: cfg}, nil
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
	result, err := s.store.RunAIActionWithConfig(netCtx, snap.cfg, action, snap.input.Text, strings.TrimSpace(req.TargetLang))
	if err != nil {
		return RunAIActionResponse{}, err
	}
	return RunAIActionResponse{
		Output: result.Output, Model: result.Model, Action: result.Action,
		CurrentNote: snap.input.CurrentNote,
	}, nil
}

// ApplyAIActionNote 把 AI 产出以 CAS 方式追加到备注（基线不一致绝不覆盖）。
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

// SaveAIActionMarkdown 把 AI 产出另存为带双向血缘的派生 Markdown。
func (s *Service) SaveAIActionMarkdown(ctx context.Context, req SaveAIActionMarkdownRequest) (ItemDetailDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (ItemDetailDTO, error) {
		created, err := st.SaveAIActionMarkdown(
			strings.TrimSpace(req.ItemID), strings.TrimSpace(req.Title), req.Content, strings.TrimSpace(req.TargetMountUID))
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

// ---- 018 M5 语义检索与相似素材 IPC ----

// triggerEmbeddingsNow 触发后台嵌入队列补泵（未接线时静默跳过，与 TriggerOCR 同口径）。
func (s *Service) triggerEmbeddingsNow() {
	if s.bg.TriggerEmbeddings != nil {
		s.bg.TriggerEmbeddings()
	}
}

const (
	defaultSimilarLimit = 12
	maxSimilarLimit     = 100
)

// GetSimilarItems 返回与指定条目最相似的素材组卡：排除自身（含同组其它成员），
// space=auto 时图片优先用 image 特征、无向量退回 text。
func (s *Service) GetSimilarItems(ctx context.Context, req SimilarItemsRequest) ([]ItemGroupDTO, error) {
	itemID := strings.TrimSpace(req.ItemID)
	if itemID == "" {
		return nil, fmt.Errorf("相似素材请求缺少 itemId")
	}
	switch space := strings.ToLower(strings.TrimSpace(req.Space)); space {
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
		groups := s.buildGroupsForItems(st, items)
		if len(groups) > limit {
			groups = groups[:limit]
		}
		if groups == nil {
			groups = []ItemGroupDTO{}
		}
		return groups, nil
	})
}

// GetEmbeddingStatus 返回语义嵌入状态（激活模型、已索引/总条目数、运行态与最近错误）。
func (s *Service) GetEmbeddingStatus(ctx context.Context) (EmbeddingStatusDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (EmbeddingStatusDTO, error) {
		status := st.EmbeddingStatus()
		return EmbeddingStatusDTO{
			TextModel: status.TextModel, ImageModel: status.ImageModel,
			Indexed: status.Indexed, Total: status.Total,
			Running: status.Running, LastError: status.LastError,
		}, nil
	})
}

// RebuildEmbeddings 清空旧向量并重新排队生成（主线程写库后触发后台队列补泵）。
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
