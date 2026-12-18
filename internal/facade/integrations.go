package facade

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"assetry/internal/core/ai"
)

func (s *Service) GetBridgeStatus(ctx context.Context) (BridgeStatusDTO, error) {
	return callMain(s, ctx, func() (BridgeStatusDTO, error) {
		if s.bridge.GetBridgeStatus != nil {
			return s.bridge.GetBridgeStatus(), nil
		}
		return BridgeStatusDTO{}, nil
	})
}

func (s *Service) ResolvePairing(ctx context.Context, req ResolvePairingRequest) error {
	return s.dispatchMain(ctx, func() error {
		if s.bridge.ResolvePairing == nil {
			return errors.New("本地桥接配对处理尚未接线")
		}
		if err := s.bridge.ResolvePairing(req.Approve); err != nil {
			return err
		}
		s.notifyChanged("bridge:pairing")
		return nil
	})
}

func (s *Service) RevokeAllPairings(ctx context.Context) error {
	return s.dispatchMain(ctx, func() error {
		if s.bridge.RevokePairings == nil {
			return errors.New("本地桥接服务尚未接线")
		}
		if err := s.bridge.RevokePairings(); err != nil {
			return err
		}
		s.notifyChanged("bridge:revoke")
		return nil
	})
}

func (s *Service) GetPreferences(ctx context.Context) (PreferencesDTO, error) {
	return callMain(s, ctx, func() (PreferencesDTO, error) {
		if s.prefs.GetPreferences != nil {
			return s.prefs.GetPreferences(), nil
		}
		return PreferencesDTO{}, nil
	})
}

func (s *Service) SavePreferences(ctx context.Context, req PreferencesDTO) (PreferencesDTO, error) {
	return callMain(s, ctx, func() (PreferencesDTO, error) {
		if s.prefs.SavePreferences == nil {
			return PreferencesDTO{}, errors.New("界面偏好保存尚未接线")
		}
		saved, err := s.prefs.SavePreferences(req)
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
		if s.prefs.SaveSmartViews == nil {
			return nil, errors.New("智能视图保存尚未接线")
		}
		saved, err := s.prefs.SaveSmartViews(views)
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
		if s.plugins.ListPlugins == nil {
			return []PluginInfoDTO{}, nil
		}
		list, err := s.plugins.ListPlugins()
		return normalizePluginDTOs(list), err
	})
}

func (s *Service) RescanPlugins(ctx context.Context) ([]PluginInfoDTO, error) {
	return callMain(s, ctx, func() ([]PluginInfoDTO, error) {
		if s.plugins.RescanPlugins == nil {
			return nil, errors.New("插件重新扫描尚未接线")
		}
		list, err := s.plugins.RescanPlugins()
		if err != nil {
			return nil, err
		}
		s.notifyChanged("plugin:rescan")
		return normalizePluginDTOs(list), nil
	})
}

func (s *Service) EnablePlugin(ctx context.Context, req EnablePluginRequest) (PluginInfoDTO, error) {
	return callMain(s, ctx, func() (PluginInfoDTO, error) {
		if s.plugins.EnablePlugin == nil {
			return PluginInfoDTO{}, errors.New("插件启用尚未接线")
		}
		id := strings.TrimSpace(req.PluginID)
		if id == "" {
			return PluginInfoDTO{}, errors.New("启用请求缺少 pluginId")
		}
		info, err := s.plugins.EnablePlugin(id, req.Permissions)
		if err != nil {
			return PluginInfoDTO{}, err
		}
		s.notifyChanged("plugin:enable")
		return info, nil
	})
}

func (s *Service) DisablePlugin(ctx context.Context, pluginID string) (PluginInfoDTO, error) {
	return callMain(s, ctx, func() (PluginInfoDTO, error) {
		if s.plugins.DisablePlugin == nil {
			return PluginInfoDTO{}, errors.New("插件停用尚未接线")
		}
		id := strings.TrimSpace(pluginID)
		if id == "" {
			return PluginInfoDTO{}, errors.New("停用请求缺少 pluginId")
		}
		info, err := s.plugins.DisablePlugin(id)
		if err != nil {
			return PluginInfoDTO{}, err
		}
		s.notifyChanged("plugin:disable")
		return info, nil
	})
}

func (s *Service) UninstallPlugin(ctx context.Context, req UninstallPluginRequest) error {
	return s.dispatchMain(ctx, func() error {
		if s.plugins.UninstallPlugin == nil {
			return errors.New("插件卸载尚未接线")
		}
		id := strings.TrimSpace(req.PluginID)
		if id == "" {
			return errors.New("卸载请求缺少 pluginId")
		}
		if err := s.plugins.UninstallPlugin(id, req.RemoveData); err != nil {
			return err
		}
		s.notifyChanged("plugin:uninstall")
		return nil
	})
}

func (s *Service) SetMountPluginView(ctx context.Context, req SetMountPluginViewRequest) error {
	return s.dispatchMain(ctx, func() error {
		if s.plugins.SetMountPluginView == nil {
			return errors.New("挂载视图绑定尚未接线")
		}
		mountUID := strings.TrimSpace(req.MountUID)
		if mountUID == "" {
			return errors.New("绑定请求缺少 mountUid")
		}
		return s.plugins.SetMountPluginView(mountUID, strings.TrimSpace(req.ViewKey))
	})
}

func (s *Service) GetMountPluginView(ctx context.Context, mountUID string) (string, error) {
	return callMain(s, ctx, func() (string, error) {
		if s.plugins.GetMountPluginView == nil {
			return "", nil
		}
		return s.plugins.GetMountPluginView(strings.TrimSpace(mountUID))
	})
}

// SetPluginSlot 接收 Vue 占位宿主上报的插件槽矩形并交原生层贴位摆放 Untrusted WebView。
// 高频调用（滚动/缩放），不触发 OnStateChanged 全量刷新，避免与前端上报形成回环。
func (s *Service) SetPluginSlot(ctx context.Context, req PluginSlotRequest) error {
	return s.dispatchMain(ctx, func() error {
		if s.plugins.SetPluginSlot == nil {
			return nil
		}
		return s.plugins.SetPluginSlot(req)
	})
}

// ---- 017 M4 零 TCC 截屏接管 IPC（经主线程回调注入，facade 不直接触碰系统偏好） ----

// GetCaptureStatus 返回当前接管状态（未接线时返回空状态安全降级）。
func (s *Service) GetCaptureStatus(ctx context.Context) (CaptureStatusDTO, error) {
	return callMain(s, ctx, func() (CaptureStatusDTO, error) {
		if s.capture.GetCaptureStatus == nil {
			return CaptureStatusDTO{}, nil
		}
		return s.capture.GetCaptureStatus()
	})
}

// SetCaptureTakeover 启停接管（confirmCustomOverride 表示用户已确认覆盖自定义截图位置）。
func (s *Service) SetCaptureTakeover(ctx context.Context, req SetCaptureTakeoverRequest) (CaptureStatusDTO, error) {
	return callMain(s, ctx, func() (CaptureStatusDTO, error) {
		if s.capture.SetCaptureTakeover == nil {
			return CaptureStatusDTO{}, errors.New("截屏接管尚未接线")
		}
		status, err := s.capture.SetCaptureTakeover(req)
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
		if s.capture.RestoreScreencaptureNow == nil {
			return CaptureStatusDTO{}, errors.New("截屏还原尚未接线")
		}
		status, err := s.capture.RestoreScreencaptureNow()
		if err != nil {
			return CaptureStatusDTO{}, err
		}
		s.notifyChanged("capture:restore")
		return status, nil
	})
}

// ---- 023 本地 .app 打包形态、开机自启与全局快捷键状态 IPC ----

// GetDesktopIntegrationStatus 返回当前 .app 打包状态、开机登录项与 3 项全局快捷键实时注册状态。
func (s *Service) GetDesktopIntegrationStatus(ctx context.Context) (DesktopIntegrationStatusDTO, error) {
	return callMain(s, ctx, func() (DesktopIntegrationStatusDTO, error) {
		if s.sys.GetDesktopIntegrationStatus == nil {
			return DesktopIntegrationStatusDTO{Hotkeys: []HotkeyActionStatusDTO{}}, nil
		}
		st := s.sys.GetDesktopIntegrationStatus()
		if st.Hotkeys == nil {
			st.Hotkeys = []HotkeyActionStatusDTO{}
		}
		return st, nil
	})
}

// SetOpenAtLogin 切换 macOS 开机自动启动（仅 .app 打包态生效，非打包态如实返回提示错误）。
func (s *Service) SetOpenAtLogin(ctx context.Context, req SetOpenAtLoginRequest) (DesktopIntegrationStatusDTO, error) {
	return callMain(s, ctx, func() (DesktopIntegrationStatusDTO, error) {
		if s.sys.SetOpenAtLogin == nil {
			return DesktopIntegrationStatusDTO{Hotkeys: []HotkeyActionStatusDTO{}}, errors.New("开机自动启动尚未接线")
		}
		st, err := s.sys.SetOpenAtLogin(req.Enabled)
		if st.Hotkeys == nil {
			st.Hotkeys = []HotkeyActionStatusDTO{}
		}
		if err != nil {
			return st, err
		}
		s.notifyChanged("desktop:login-item")
		return st, nil
	})
}
