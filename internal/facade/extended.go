package facade

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/ai"
)

func (s *Service) PickDirectory(ctx context.Context, title string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if strings.TrimSpace(title) == "" {
		title = "选择文件夹"
	}
	return s.pickDirectory(title)
}

func (s *Service) SaveTextFileCopy(ctx context.Context, req SaveTextRequest) (EditableTextDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (EditableTextDTO, error) {
		created, snap, err := st.SaveEditableTextItemAsCopy(strings.TrimSpace(req.ItemID), req.Content)
		if err != nil {
			return EditableTextDTO{}, err
		}
		s.notifyChanged("text:copy")
		return editableTextDTO(created.ID, snap), nil
	})
}

func (s *Service) RenameItem(ctx context.Context, req RenameItemRequest) (ItemDetailDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (ItemDetailDTO, error) {
		updated, err := st.RenameMountItem(strings.TrimSpace(req.ItemID), strings.TrimSpace(req.NewName))
		if err != nil {
			return ItemDetailDTO{}, err
		}
		s.notifyChanged("rename")
		return s.buildDetail(st, updated)
	})
}

func (s *Service) RetryOCR(ctx context.Context, itemID string) error {
	return s.withStore(ctx, func(st *core.LibraryStore) error {
		if err := st.RetryOCR(strings.TrimSpace(itemID)); err != nil {
			return err
		}
		if s.triggerOCR != nil {
			s.triggerOCR()
		}
		s.notifyChanged("ocr:retry")
		return nil
	})
}

func (s *Service) RelinkMissingFile(ctx context.Context, itemID string) (ItemDetailDTO, error) {
	picked, err := s.pickFile("选择要重新关联的原文件")
	if err != nil || strings.TrimSpace(picked) == "" {
		return ItemDetailDTO{}, err
	}
	return callStore(s, ctx, func(st *core.LibraryStore) (ItemDetailDTO, error) {
		id := strings.TrimSpace(itemID)
		if !st.RelinkMissingFile(id, picked) {
			return ItemDetailDTO{}, errors.New("重连原文件失败，请检查所选文件是否有效且未被同目录其他条目占用")
		}
		stored, ok := st.ItemByID(id)
		if !ok {
			return ItemDetailDTO{}, fmt.Errorf("找不到条目: %s", id)
		}
		s.notifyChanged("relink")
		return s.buildDetail(st, stored)
	})
}

func (s *Service) SaveCollectionToAsset(ctx context.Context, req SaveCollectionRequest) (BatchResultDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (BatchResultDTO, error) {
		res, err := st.SaveCollectionGroupToAsset(strings.TrimSpace(req.ItemID), strings.TrimSpace(req.TargetMountUID))
		if err != nil {
			return BatchResultDTO{}, err
		}
		n := len(res.CreatedItems)
		s.notifyChanged("collection:save")
		return BatchResultDTO{Affected: n, Updated: n, Message: fmt.Sprintf("已转存 %d 项到「%s」", n, res.TargetMount.DisplayName)}, nil
	})
}

func (s *Service) ExportCollectionsMarkdown(ctx context.Context) (ExportResultDTO, error) {
	dest, err := s.saveDialog("导出收藏夹为 Markdown", "assetry-collections.md")
	if err != nil || strings.TrimSpace(dest) == "" {
		return ExportResultDTO{Canceled: err == nil}, err
	}
	return callStore(s, ctx, func(st *core.LibraryStore) (ExportResultDTO, error) {
		res, err := st.ExportCollectionsMarkdown(dest)
		if err != nil {
			return ExportResultDTO{}, err
		}
		return ExportResultDTO{OutputPath: res.OutputPath, ItemCount: res.ItemCount, GroupCount: res.GroupCount, BytesWritten: res.BytesWritten}, nil
	})
}

func (s *Service) ExportMetadataJSON(ctx context.Context) (ExportResultDTO, error) {
	dest, err := s.saveDialog("导出 assetry 元数据 JSON", "assetry-metadata.json")
	if err != nil || strings.TrimSpace(dest) == "" {
		return ExportResultDTO{Canceled: err == nil}, err
	}
	return callStore(s, ctx, func(st *core.LibraryStore) (ExportResultDTO, error) {
		res, err := st.ExportLibraryMetadataJSON(dest)
		if err != nil {
			return ExportResultDTO{}, err
		}
		return ExportResultDTO{OutputPath: res.OutputPath, ItemCount: res.ItemCount, BytesWritten: res.BytesWritten}, nil
	})
}

func (s *Service) RelocateMount(ctx context.Context, req RelocateMountRequest) (MountDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (MountDTO, error) {
		m, err := st.RelocateMount(strings.TrimSpace(req.MountUID), strings.TrimSpace(req.NewPath))
		if err != nil {
			return MountDTO{}, err
		}
		s.notifyChanged("mount:relocate")
		return s.buildMountDTO(st, m), nil
	})
}

func (s *Service) MigrateHubDataDir(ctx context.Context, newDir string) (string, error) {
	target := strings.TrimSpace(newDir)
	if target == "" {
		picked, err := s.pickDirectory("选择新的 assetry 数据目录（须为空目录）")
		if err != nil || strings.TrimSpace(picked) == "" {
			return "", err
		}
		target = picked
	}
	return callStore(s, ctx, func(st *core.LibraryStore) (string, error) {
		if err := st.MigrateHubDataDir(target); err != nil {
			return "", err
		}
		s.notifyChanged("hub:migrate")
		return st.HubDataDir(), nil
	})
}

func (s *Service) GetCorruptState(ctx context.Context) (CorruptStateDTO, error) {
	return callMain(s, ctx, func() (CorruptStateDTO, error) {
		if s.store == nil {
			return CorruptStateDTO{}, errNoStore
		}
		return CorruptStateDTO{
			IsActive: s.store.CorruptState.IsActive, ErrorText: s.store.CorruptState.ErrorText,
			LatestBackupPath: s.store.CorruptState.LatestBackupPath, ReadOnlyMode: s.store.IsLibraryReadOnly,
		}, nil
	})
}

func (s *Service) RecoverFromBackup(ctx context.Context) error {
	return s.dispatchMain(ctx, func() error {
		if s.store == nil {
			return errNoStore
		}
		if !s.store.RestoreFromLatestBackup() {
			if s.store.CorruptState.ErrorText != "" {
				return errors.New(s.store.CorruptState.ErrorText)
			}
			return errors.New("从备份恢复失败")
		}
		s.notifyChanged("corrupt:recover")
		return nil
	})
}

func (s *Service) OpenCorruptReadOnly(ctx context.Context) error {
	return s.dispatchMain(ctx, func() error {
		if s.store == nil {
			return errNoStore
		}
		if !s.store.OpenInReadOnlyProtection() {
			return errors.New("进入只读保护模式失败")
		}
		s.notifyChanged("corrupt:readonly")
		return nil
	})
}

func (s *Service) GetBridgeStatus(ctx context.Context) (BridgeStatusDTO, error) {
	return callMain(s, ctx, func() (BridgeStatusDTO, error) {
		if s.getBridgeStatus != nil {
			return s.getBridgeStatus(), nil
		}
		return BridgeStatusDTO{}, nil
	})
}

func (s *Service) ResolvePairing(ctx context.Context, req ResolvePairingRequest) error {
	return s.dispatchMain(ctx, func() error {
		if s.resolvePairing == nil {
			return errors.New("本地桥接配对处理尚未接线")
		}
		if err := s.resolvePairing(req.Approve); err != nil {
			return err
		}
		s.notifyChanged("bridge:pairing")
		return nil
	})
}

func (s *Service) RevokeAllPairings(ctx context.Context) error {
	return s.dispatchMain(ctx, func() error {
		if s.revokePairings == nil {
			return errors.New("本地桥接服务尚未接线")
		}
		if err := s.revokePairings(); err != nil {
			return err
		}
		s.notifyChanged("bridge:revoke")
		return nil
	})
}

func (s *Service) GetPreferences(ctx context.Context) (PreferencesDTO, error) {
	return callMain(s, ctx, func() (PreferencesDTO, error) {
		if s.getPreferences != nil {
			return s.getPreferences(), nil
		}
		return PreferencesDTO{}, nil
	})
}

func (s *Service) SavePreferences(ctx context.Context, req PreferencesDTO) (PreferencesDTO, error) {
	return callMain(s, ctx, func() (PreferencesDTO, error) {
		if s.savePreferences == nil {
			return PreferencesDTO{}, errors.New("界面偏好保存尚未接线")
		}
		saved, err := s.savePreferences(req)
		if err != nil {
			return PreferencesDTO{}, err
		}
		s.notifyChanged("prefs:save")
		return saved, nil
	})
}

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
		if s.triggerAISummary != nil {
			s.triggerAISummary()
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
		if s.triggerAISummary != nil {
			s.triggerAISummary()
		}
		s.notifyChanged("ai:backfill")
		return BatchResultDTO{
			Affected: prog.Total, Updated: prog.Total,
			Message: fmt.Sprintf("已排队 %d 组收藏等待生成 AI 标题与概要", prog.Total),
		}, nil
	})
}
