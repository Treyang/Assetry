package facade

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/ai"
	"assetry/internal/core/model"
)

// MARK: - 原生对话框、文本副本、重命名、OCR 重试与重连

// PickDirectory 打开系统原生目录选择器；用户取消时返回空串且 error 为 nil。
func (s *Service) PickDirectory(ctx context.Context, title string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if strings.TrimSpace(title) == "" {
		title = "选择文件夹"
	}
	return s.pickDirectory(title)
}

// SaveTextFileCopy 在命中外部修改冲突时把当前编辑内容另存为同目录不冲突副本。
func (s *Service) SaveTextFileCopy(ctx context.Context, req SaveTextRequest) (EditableTextDTO, error) {
	var out EditableTextDTO
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		created, snap, err := st.SaveEditableTextItemAsCopy(strings.TrimSpace(req.ItemID), req.Content)
		if err != nil {
			return err
		}
		out = editableTextDTO(created.ID, snap)
		s.notifyChanged("text:copy")
		return nil
	})
	return out, err
}

// RenameItem 在可写挂载内独占重命名文件（保持 uid/标签/备注/血缘不变）。
func (s *Service) RenameItem(ctx context.Context, req RenameItemRequest) (ItemDetailDTO, error) {
	var out ItemDetailDTO
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		updated, err := st.RenameMountItem(strings.TrimSpace(req.ItemID), strings.TrimSpace(req.NewName))
		if err != nil {
			return err
		}
		s.notifyChanged("rename")
		detail, err := s.buildDetail(st, updated)
		if err != nil {
			return err
		}
		out = detail
		return nil
	})
	return out, err
}

// RetryOCR 为识别失败或无字的图片重新排队 Apple Vision OCR。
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

// RelinkMissingFile 弹窗选择替代本地文件并持久化重连缺失条目。
func (s *Service) RelinkMissingFile(ctx context.Context, itemID string) (ItemDetailDTO, error) {
	var out ItemDetailDTO
	picked, err := s.pickFile("选择要重新关联的原文件")
	if err != nil {
		return out, err
	}
	if strings.TrimSpace(picked) == "" {
		return out, nil
	}
	err = s.withStore(ctx, func(st *core.LibraryStore) error {
		id := strings.TrimSpace(itemID)
		if !st.RelinkMissingFile(id, picked) {
			return errors.New("重连原文件失败，请检查所选文件是否有效且未被同目录其他条目占用")
		}
		stored, ok := st.ItemByID(id)
		if !ok {
			return fmt.Errorf("找不到条目: %s", id)
		}
		s.notifyChanged("relink")
		detail, err := s.buildDetail(st, stored)
		if err != nil {
			return err
		}
		out = detail
		return nil
	})
	return out, err
}

// MARK: - 收藏夹转存与导出

// SaveCollectionToAsset 将收藏夹单条或 X 多图整组转存为目标可写文件夹中的正式资产。
func (s *Service) SaveCollectionToAsset(ctx context.Context, req SaveCollectionRequest) (BatchResultDTO, error) {
	var out BatchResultDTO
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		res, err := st.SaveCollectionGroupToAsset(strings.TrimSpace(req.ItemID), strings.TrimSpace(req.TargetMountUID))
		if err != nil {
			return err
		}
		n := len(res.CreatedItems)
		out = BatchResultDTO{
			Affected: n,
			Updated:  n,
			Message:  fmt.Sprintf("已转存 %d 项到「%s」", n, res.TargetMount.DisplayName),
		}
		s.notifyChanged("collection:save")
		return nil
	})
	return out, err
}

// ExportCollectionsMarkdown 弹窗选择输出路径并将收藏夹导出为 Markdown。
func (s *Service) ExportCollectionsMarkdown(ctx context.Context) (ExportResultDTO, error) {
	dest, err := s.saveDialog("导出收藏夹为 Markdown", "assetry-collections.md")
	if err != nil {
		return ExportResultDTO{}, err
	}
	if strings.TrimSpace(dest) == "" {
		return ExportResultDTO{Canceled: true}, nil
	}
	var out ExportResultDTO
	err = s.withStore(ctx, func(st *core.LibraryStore) error {
		res, err := st.ExportCollectionsMarkdown(dest)
		if err != nil {
			return err
		}
		out = ExportResultDTO{
			OutputPath:   res.OutputPath,
			ItemCount:    res.ItemCount,
			GroupCount:   res.GroupCount,
			BytesWritten: res.BytesWritten,
		}
		return nil
	})
	return out, err
}

// ExportMetadataJSON 弹窗选择输出路径并将库元数据导出为无密钥 JSON。
func (s *Service) ExportMetadataJSON(ctx context.Context) (ExportResultDTO, error) {
	dest, err := s.saveDialog("导出 assetry 元数据 JSON", "assetry-metadata.json")
	if err != nil {
		return ExportResultDTO{}, err
	}
	if strings.TrimSpace(dest) == "" {
		return ExportResultDTO{Canceled: true}, nil
	}
	var out ExportResultDTO
	err = s.withStore(ctx, func(st *core.LibraryStore) error {
		res, err := st.ExportLibraryMetadataJSON(dest)
		if err != nil {
			return err
		}
		out = ExportResultDTO{
			OutputPath:   res.OutputPath,
			ItemCount:    res.ItemCount,
			BytesWritten: res.BytesWritten,
		}
		return nil
	})
	return out, err
}

// MARK: - 挂载重定位、权限切换、Hub 迁移与数据库损坏恢复

// RelocateMount 为离线或搬家的文件夹重新指定磁盘路径。
func (s *Service) RelocateMount(ctx context.Context, req RelocateMountRequest) (MountDTO, error) {
	var out MountDTO
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		m, err := st.RelocateMount(strings.TrimSpace(req.MountUID), strings.TrimSpace(req.NewPath))
		if err != nil {
			return err
		}
		out = mountDTOFromModel(m, st.ReadItemsView())
		s.notifyChanged("mount:relocate")
		return nil
	})
	return out, err
}

// MigrateHubDataDir 迁移统一数据目录（保留旧目录副本，复制并逐文件校验）。
func (s *Service) MigrateHubDataDir(ctx context.Context, newDir string) (string, error) {
	target := strings.TrimSpace(newDir)
	if target == "" {
		picked, err := s.pickDirectory("选择新的 assetry 数据目录（须为空目录）")
		if err != nil || strings.TrimSpace(picked) == "" {
			return "", err
		}
		target = picked
	}
	var out string
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		if err := st.MigrateHubDataDir(target); err != nil {
			return err
		}
		out = st.HubDataDir()
		s.notifyChanged("hub:migrate")
		return nil
	})
	return out, err
}

// GetCorruptState 返回数据库损坏恢复状态（供主窗内嵌恢复卡渲染）。
func (s *Service) GetCorruptState(ctx context.Context) (CorruptStateDTO, error) {
	var out CorruptStateDTO
	err := s.dispatchMain(ctx, func() error {
		if s.store == nil {
			return errNoStore
		}
		out = CorruptStateDTO{
			IsActive:         s.store.CorruptState.IsActive,
			ErrorText:        s.store.CorruptState.ErrorText,
			LatestBackupPath: s.store.CorruptState.LatestBackupPath,
			ReadOnlyMode:     s.store.IsLibraryReadOnly,
		}
		return nil
	})
	return out, err
}

// RecoverFromBackup 从最近每日备份恢复损坏数据库。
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

// OpenCorruptReadOnly 以只读保护模式打开损坏数据库。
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

// MARK: - 本地桥接配对与界面偏好 / AI 设置

// GetBridgeStatus 返回本地浏览器扩展桥接状态与待审批配对请求。
func (s *Service) GetBridgeStatus(ctx context.Context) (BridgeStatusDTO, error) {
	var out BridgeStatusDTO
	err := s.dispatchMain(ctx, func() error {
		if s.getBridgeStatus != nil {
			out = s.getBridgeStatus()
		}
		return nil
	})
	return out, err
}

// ResolvePairing 批准或拒绝当前挂起的浏览器扩展配对请求。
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

// RevokeAllPairings 撤销所有已配对扩展令牌以便重新配对。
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

// GetPreferences 读取本地界面偏好（账户/主题/字号/刘海快捷栏）。
func (s *Service) GetPreferences(ctx context.Context) (PreferencesDTO, error) {
	var out PreferencesDTO
	err := s.dispatchMain(ctx, func() error {
		if s.getPreferences != nil {
			out = s.getPreferences()
		}
		return nil
	})
	return out, err
}

// SavePreferences 校验并持久化界面偏好，立即同步到顶部刘海与主窗外观。
func (s *Service) SavePreferences(ctx context.Context, req PreferencesDTO) (PreferencesDTO, error) {
	var out PreferencesDTO
	err := s.dispatchMain(ctx, func() error {
		if s.savePreferences == nil {
			return errors.New("界面偏好保存尚未接线")
		}
		saved, err := s.savePreferences(req)
		if err != nil {
			return err
		}
		out = saved
		s.notifyChanged("prefs:save")
		return nil
	})
	return out, err
}

// GetAISettings 读取当前 v2 多提供方 AI 配置（API Key 按脱敏态或原值交由前端表单管理）。
func (s *Service) GetAISettings(ctx context.Context) (AISettingsResponse, error) {
	var out AISettingsResponse
	err := s.dispatchMain(ctx, func() error {
		if s.store == nil {
			return errNoStore
		}
		out.Settings = s.store.AISettings()
		if loadErr := s.store.AISettingsLoadError(); loadErr != nil {
			out.LoadWarning = loadErr.Error()
		}
		out.Progress = s.store.AISummaryProgress()
		return nil
	})
	return out, err
}

// SaveAISettings 保存 v2 多提供方 AI 配置并刷新摘要队列。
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

// TestAIProvider 测试指定提供方与模型的连通性（网络请求在非主线程执行，绝不阻塞 UI）。
func (s *Service) TestAIProvider(ctx context.Context, req TestAIProviderRequest) (string, error) {
	if s.store == nil {
		return "", errNoStore
	}
	netCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return s.store.TestAIProvider(netCtx, req.Provider, strings.TrimSpace(req.Model))
}

// FetchAIModels 从提供方 /models 端点拉取可用模型列表（网络请求在非主线程执行）。
func (s *Service) FetchAIModels(ctx context.Context, provider ai.AIProvider) ([]string, error) {
	if s.store == nil {
		return nil, errNoStore
	}
	netCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return s.store.FetchAIModels(netCtx, provider)
}

// RunAIRuleTrial 三段式试跑 AI 规则：主线程抓快照 → 后台协程调模型 → 返回预览结果不自动写库。
func (s *Service) RunAIRuleTrial(ctx context.Context, req AIRuleTrialRequest) (ai.AIRuleTrialResult, error) {
	var job ai.AIRuleTrialJob
	if err := s.withStore(ctx, func(st *core.LibraryStore) error {
		prepared, err := st.PrepareAIRuleTrial(ai.AIRuleTrialInput{
			Rule:   req.Rule,
			ItemID: strings.TrimSpace(req.ItemID),
		})
		if err != nil {
			return err
		}
		job = prepared
		return nil
	}); err != nil {
		return ai.AIRuleTrialResult{}, err
	}
	netCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	return s.store.RunAIRuleTrial(netCtx, job)
}

// ApplyAIRuleTrial 将用户确认后的规则试跑产出 CAS 原子落库。
func (s *Service) ApplyAIRuleTrial(ctx context.Context, result ai.AIRuleTrialResult) error {
	return s.withStore(ctx, func(st *core.LibraryStore) error {
		if err := st.ApplyAIRuleTrial(result); err != nil {
			return err
		}
		s.notifyChanged("ai:rule_apply")
		return nil
	})
}

// StartAISummaryBackfill 为收藏夹存量内容批量补生成 AI 标题与概要。
func (s *Service) StartAISummaryBackfill(ctx context.Context) (BatchResultDTO, error) {
	var out BatchResultDTO
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		prog, err := st.StartAISummaryBackfill()
		if err != nil {
			return err
		}
		if s.triggerAISummary != nil {
			s.triggerAISummary()
		}
		out = BatchResultDTO{
			Affected: prog.Total,
			Updated:  prog.Total,
			Message:  fmt.Sprintf("已排队 %d 组收藏等待生成 AI 标题与概要", prog.Total),
		}
		s.notifyChanged("ai:backfill")
		return nil
	})
	return out, err
}

func mountDTOFromModel(m model.Mount, items []model.AssetItem) MountDTO {
	count := 0
	for _, it := range items {
		if it.MountUID == m.UID && it.Space != model.ItemSpaceCollection {
			count++
		}
	}
	return MountDTO{
		UID:        m.UID,
		Name:       m.DisplayName,
		RootPath:   m.RootPath,
		Kind:       string(m.Kind),
		Capability: string(m.Capability),
		State:      string(m.State),
		ItemCount:  count,
		ViewMode:   core.InferMountViewMode(m, items),
		IsSystem:   m.Kind != model.MountKindUser,
	}
}
