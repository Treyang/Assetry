package facade

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"assetry/internal/core"
	"assetry/internal/core/ai"
	"assetry/internal/core/model"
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
		s.invalidateBootstrapCache()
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

const (
	maxSmartViews         = 100
	maxSmartViewNameRunes = 40
)

// SaveSmartViews 全量替换智能视图并即时原子落盘 preferences.json（017 M1-B3）。
// 校验：名称非空且 ≤40 码点、总数 ≤100、id 非空且不重复；任一不合规整批拒绝不落盘。
func (s *Service) SaveSmartViews(ctx context.Context, views []SmartViewPresetDTO) ([]SmartViewPresetDTO, error) {
	return callMain(s, ctx, func() ([]SmartViewPresetDTO, error) {
		if err := validateSmartViews(views); err != nil {
			return nil, err
		}
		if s.saveSmartViews == nil {
			return nil, errors.New("智能视图保存尚未接线")
		}
		saved, err := s.saveSmartViews(views)
		if err != nil {
			return nil, err
		}
		s.notifyChanged("smartviews:save")
		return normalizeSmartViewDTOs(saved), nil
	})
}

func validateSmartViews(views []SmartViewPresetDTO) error {
	if len(views) > maxSmartViews {
		return fmt.Errorf("智能视图最多保存 %d 条，当前 %d 条，请先删除部分视图再保存", maxSmartViews, len(views))
	}
	seen := make(map[string]bool, len(views))
	for i, view := range views {
		id := strings.TrimSpace(view.ID)
		if id == "" {
			return fmt.Errorf("第 %d 个智能视图缺少 id，无法保存", i+1)
		}
		if seen[id] {
			return fmt.Errorf("智能视图 id 重复：%q，请去重后再保存", id)
		}
		seen[id] = true
		name := strings.TrimSpace(view.Name)
		if name == "" {
			return fmt.Errorf("第 %d 个智能视图名称不能为空", i+1)
		}
		if utf8.RuneCountInString(name) > maxSmartViewNameRunes {
			return fmt.Errorf("智能视图名称「%s」超过 %d 字，请缩短后再保存", name, maxSmartViewNameRunes)
		}
		// 018 M3 确定性规则铁律：智能视图过滤条件禁止引用异步衍生字段（查询串、平台、大类、扩展名、标签逐项校验）。
		if err := ai.ValidateDeterministicFilter(view.Query); err != nil {
			return fmt.Errorf("智能视图「%s」：%w", name, err)
		}
		if err := ai.ValidateDeterministicFields([]string{view.Platform, view.KindGroup}); err != nil {
			return fmt.Errorf("智能视图「%s」：%w", name, err)
		}
		if err := ai.ValidateDeterministicFields(view.Exts); err != nil {
			return fmt.Errorf("智能视图「%s」：%w", name, err)
		}
		if err := ai.ValidateDeterministicFields(view.Tags); err != nil {
			return fmt.Errorf("智能视图「%s」：%w", name, err)
		}
	}
	return nil
}

func normalizeSmartViewDTOs(views []SmartViewPresetDTO) []SmartViewPresetDTO {
	out := make([]SmartViewPresetDTO, 0, len(views))
	for _, view := range views {
		view.ID = strings.TrimSpace(view.ID)
		view.Name = strings.TrimSpace(view.Name)
		view.Query = strings.TrimSpace(view.Query)
		view.Scope = strings.TrimSpace(view.Scope)
		view.MountUID = strings.TrimSpace(view.MountUID)
		view.Platform = strings.TrimSpace(view.Platform)
		view.RelPath = strings.Trim(strings.TrimSpace(view.RelPath), "/")
		view.CreatedAt = strings.TrimSpace(view.CreatedAt)
		if view.Exts == nil {
			view.Exts = []string{}
		}
		if view.Tags == nil {
			view.Tags = []string{}
		}
		out = append(out, view)
	}
	return out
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

// WatchDocument 为文档工作台当前编辑的单文件启停监听（itemID 为空表示停止监听）。
// 实际 mygo.WatchFiles 与 500ms 自写回声抑制在 AppController 经 WatchDocument 回调实现。
func (s *Service) WatchDocument(ctx context.Context, itemID string) error {
	id := strings.TrimSpace(itemID)
	if id == "" {
		return s.dispatchMain(ctx, func() error {
			if s.watchDocument != nil {
				s.watchDocument("", "")
			}
			return nil
		})
	}
	return s.withStore(ctx, func(st *core.LibraryStore) error {
		item, ok := findItem(st, id)
		if !ok {
			return fmt.Errorf("找不到条目: %s", itemID)
		}
		absPath := itemAbsPath(st, item)
		if absPath == "" {
			return errors.New("该条目没有本地文件，无法监听文档变化")
		}
		if s.watchDocument == nil {
			return errors.New("文档监听尚未接线")
		}
		s.watchDocument(item.ID, absPath)
		return nil
	})
}

// ---- 017 M2-B 插件管理与插件槽 IPC（全部经主线程回调注入，facade 不依赖 mygo/ui） ----

func normalizePluginDTOs(in []PluginInfoDTO) []PluginInfoDTO {
	if in == nil {
		return []PluginInfoDTO{}
	}
	for i := range in {
		if in[i].Permissions == nil {
			in[i].Permissions = []string{}
		}
		if in[i].GrantedPermissions == nil {
			in[i].GrantedPermissions = []string{}
		}
		if in[i].Warnings == nil {
			in[i].Warnings = []string{}
		}
		if in[i].SidebarPages == nil {
			in[i].SidebarPages = []PluginSidebarPageDTO{}
		}
		if in[i].MountViews == nil {
			in[i].MountViews = []PluginMountViewDTO{}
		}
		if in[i].InspectorSections == nil {
			in[i].InspectorSections = []PluginInspectorSectionDTO{}
		}
		if in[i].NotchEntries == nil {
			in[i].NotchEntries = []PluginNotchEntryDTO{}
		}
	}
	return in
}

func (s *Service) ListPlugins(ctx context.Context) ([]PluginInfoDTO, error) {
	return callMain(s, ctx, func() ([]PluginInfoDTO, error) {
		if s.listPlugins == nil {
			return []PluginInfoDTO{}, nil
		}
		list, err := s.listPlugins()
		return normalizePluginDTOs(list), err
	})
}

func (s *Service) RescanPlugins(ctx context.Context) ([]PluginInfoDTO, error) {
	return callMain(s, ctx, func() ([]PluginInfoDTO, error) {
		if s.rescanPlugins == nil {
			return nil, errors.New("插件重新扫描尚未接线")
		}
		list, err := s.rescanPlugins()
		if err != nil {
			return nil, err
		}
		s.notifyChanged("plugin:rescan")
		return normalizePluginDTOs(list), nil
	})
}

func (s *Service) EnablePlugin(ctx context.Context, req EnablePluginRequest) (PluginInfoDTO, error) {
	return callMain(s, ctx, func() (PluginInfoDTO, error) {
		if s.enablePlugin == nil {
			return PluginInfoDTO{}, errors.New("插件启用尚未接线")
		}
		id := strings.TrimSpace(req.PluginID)
		if id == "" {
			return PluginInfoDTO{}, errors.New("启用请求缺少 pluginId")
		}
		info, err := s.enablePlugin(id, req.Permissions)
		if err != nil {
			return PluginInfoDTO{}, err
		}
		s.notifyChanged("plugin:enable")
		return info, nil
	})
}

func (s *Service) DisablePlugin(ctx context.Context, pluginID string) (PluginInfoDTO, error) {
	return callMain(s, ctx, func() (PluginInfoDTO, error) {
		if s.disablePlugin == nil {
			return PluginInfoDTO{}, errors.New("插件停用尚未接线")
		}
		id := strings.TrimSpace(pluginID)
		if id == "" {
			return PluginInfoDTO{}, errors.New("停用请求缺少 pluginId")
		}
		info, err := s.disablePlugin(id)
		if err != nil {
			return PluginInfoDTO{}, err
		}
		s.notifyChanged("plugin:disable")
		return info, nil
	})
}

func (s *Service) UninstallPlugin(ctx context.Context, req UninstallPluginRequest) error {
	return s.dispatchMain(ctx, func() error {
		if s.uninstallPlugin == nil {
			return errors.New("插件卸载尚未接线")
		}
		id := strings.TrimSpace(req.PluginID)
		if id == "" {
			return errors.New("卸载请求缺少 pluginId")
		}
		if err := s.uninstallPlugin(id, req.RemoveData); err != nil {
			return err
		}
		s.notifyChanged("plugin:uninstall")
		return nil
	})
}

func (s *Service) SetMountPluginView(ctx context.Context, req SetMountPluginViewRequest) error {
	return s.dispatchMain(ctx, func() error {
		if s.setMountPluginView == nil {
			return errors.New("挂载视图绑定尚未接线")
		}
		mountUID := strings.TrimSpace(req.MountUID)
		if mountUID == "" {
			return errors.New("绑定请求缺少 mountUid")
		}
		return s.setMountPluginView(mountUID, strings.TrimSpace(req.ViewKey))
	})
}

func (s *Service) GetMountPluginView(ctx context.Context, mountUID string) (string, error) {
	return callMain(s, ctx, func() (string, error) {
		if s.getMountPluginView == nil {
			return "", nil
		}
		return s.getMountPluginView(strings.TrimSpace(mountUID))
	})
}

// SetPluginSlot 接收 Vue 占位宿主上报的插件槽矩形并交原生层贴位摆放 Untrusted WebView。
// 高频调用（滚动/缩放），不触发 OnStateChanged 全量刷新，避免与前端上报形成回环。
func (s *Service) SetPluginSlot(ctx context.Context, req PluginSlotRequest) error {
	return s.dispatchMain(ctx, func() error {
		if s.setPluginSlot == nil {
			return nil
		}
		return s.setPluginSlot(req)
	})
}

// ---- 017 M4 零 TCC 截屏接管 IPC（经主线程回调注入，facade 不直接触碰系统偏好） ----

// GetCaptureStatus 返回当前接管状态（未接线时返回空状态安全降级）。
func (s *Service) GetCaptureStatus(ctx context.Context) (CaptureStatusDTO, error) {
	return callMain(s, ctx, func() (CaptureStatusDTO, error) {
		if s.getCaptureStatus == nil {
			return CaptureStatusDTO{}, nil
		}
		return s.getCaptureStatus()
	})
}

// SetCaptureTakeover 启停接管（confirmCustomOverride 表示用户已确认覆盖自定义截图位置）。
func (s *Service) SetCaptureTakeover(ctx context.Context, req SetCaptureTakeoverRequest) (CaptureStatusDTO, error) {
	return callMain(s, ctx, func() (CaptureStatusDTO, error) {
		if s.setCaptureTakeover == nil {
			return CaptureStatusDTO{}, errors.New("截屏接管尚未接线")
		}
		status, err := s.setCaptureTakeover(req)
		if err != nil {
			return CaptureStatusDTO{}, err
		}
		s.notifyChanged("capture:set")
		return status, nil
	})
}

// RestoreScreencaptureNow 立即按比较后规则还原系统截图位置并清理接管记录。
func (s *Service) RestoreScreencaptureNow(ctx context.Context) (CaptureStatusDTO, error) {
	return callMain(s, ctx, func() (CaptureStatusDTO, error) {
		if s.restoreScreencaptureNow == nil {
			return CaptureStatusDTO{}, errors.New("截屏还原尚未接线")
		}
		status, err := s.restoreScreencaptureNow()
		if err != nil {
			return CaptureStatusDTO{}, err
		}
		s.notifyChanged("capture:restore")
		return status, nil
	})
}

// ---- 018 M3 待整理分诊 / Rediscover IPC（读写经主线程；组卡按 group key 去重保持队列顺序） ----

// ---- 018 M3 待整理分诊 / Rediscover IPC（读写经主线程；组卡按 group key 去重保持队列顺序） ----

func (s *Service) buildGroupsForItems(st *core.LibraryStore, items []model.AssetItem) []ItemGroupDTO {
	out := make([]ItemGroupDTO, 0, len(items))
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		group, ok := st.GroupForItem(item.ID)
		if !ok || len(group.Members) == 0 {
			group = model.ItemGroup{Key: item.ID, Cover: item, Members: []model.AssetItem{item}}
		}
		if seen[group.Key] {
			continue
		}
		seen[group.Key] = true
		out = append(out, s.buildGroupDTO(st, group))
	}
	fillTextPreviewText(st, out)
	return out
}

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

// SetThumbPriority 登记前端可见区条目优先顺序（019），仅影响后台领取排序。
func (s *Service) SetThumbPriority(ctx context.Context, req SetThumbPriorityRequest) error {
	return s.withStore(ctx, func(st *core.LibraryStore) error {
		st.SetThumbPriority(req.ItemIDs)
		return nil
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
	if ai.IsLoopbackBaseURL(snap.cfg.BaseURL) && s.beginAIActionLocal != nil {
		s.beginAIActionLocal()
		if s.endAIActionLocal != nil {
			defer s.endAIActionLocal()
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
	if s.triggerEmbeddings != nil {
		s.triggerEmbeddings()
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
