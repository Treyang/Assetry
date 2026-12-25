package facade

import (
	"assetry/internal/core/ai"
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	maxSmartViews         = 100
	maxSmartViewNameRunes = 40
)

func (s *Service) callHookNotify(ctx context.Context, reason, missing string, hasHook bool, fn func() error) error {
	return s.dispatchMain(ctx, func() error {
		if !hasHook {
			return errors.New(missing)
		}
		if err := fn(); err != nil {
			return err
		}
		if reason != "" {
			s.notifyChanged(reason)
		}
		return nil
	})
}
func callHookVal[T any](s *Service, ctx context.Context, reason, missing string, hasHook bool, fn func() (T, error)) (T, error) {
	return callMain(s, ctx, func() (T, error) {
		var zero T
		if !hasHook {
			return zero, errors.New(missing)
		}
		v, err := fn()
		if err == nil && reason != "" {
			s.notifyChanged(reason)
		}
		return v, err
	})
}
func (s *Service) GetBridgeStatus(ctx context.Context) (BridgeStatusDTO, error) {
	return callMain(s, ctx, func() (BridgeStatusDTO, error) {
		if s.bridge.GetBridgeStatus != nil {
			return s.bridge.GetBridgeStatus(), nil
		}
		return BridgeStatusDTO{}, nil
	})
}
func (s *Service) ResolvePairing(ctx context.Context, req ResolvePairingRequest) error {
	return s.callHookNotify(ctx, "bridge:pairing", "本地桥接配对处理尚未接线", s.bridge.ResolvePairing != nil, func() error { return s.bridge.ResolvePairing(req.Approve) })
}
func (s *Service) RevokeAllPairings(ctx context.Context) error {
	return s.callHookNotify(ctx, "bridge:revoke", "本地桥接服务尚未接线", s.bridge.RevokePairings != nil, func() error { return s.bridge.RevokePairings() })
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
	return callHookVal(s, ctx, "prefs:save", "界面偏好保存尚未接线", s.prefs.SavePreferences != nil, func() (PreferencesDTO, error) { return s.prefs.SavePreferences(req) })
}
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
	for i, v := range views {
		id, name := strings.TrimSpace(v.ID), strings.TrimSpace(v.Name)
		if id == "" {
			return fmt.Errorf("第 %d 个智能视图缺少 id，无法保存", i+1)
		}
		if seen[id] {
			return fmt.Errorf("智能视图 id 重复：%q，请去重后再保存", id)
		}
		seen[id] = true
		if name == "" {
			return fmt.Errorf("第 %d 个智能视图名称不能为空", i+1)
		}
		if utf8.RuneCountInString(name) > maxSmartViewNameRunes {
			return fmt.Errorf("智能视图名称「%s」超过 %d 字，请缩短后再保存", name, maxSmartViewNameRunes)
		}
		if err := ai.ValidateDeterministicFilter(v.Query); err != nil {
			return fmt.Errorf("智能视图「%s」：%w", name, err)
		}
		for _, fields := range [][]string{{v.Platform, v.KindGroup}, v.Exts, v.Tags} {
			if err := ai.ValidateDeterministicFields(fields); err != nil {
				return fmt.Errorf("智能视图「%s」：%w", name, err)
			}
		}
	}
	return nil
}
func normalizeSmartViewDTOs(views []SmartViewPresetDTO) []SmartViewPresetDTO {
	out := make([]SmartViewPresetDTO, len(views))
	for i, v := range views {
		v.ID, v.Name, v.Query, v.Scope = strings.TrimSpace(v.ID), strings.TrimSpace(v.Name), strings.TrimSpace(v.Query), strings.TrimSpace(v.Scope)
		v.MountUID, v.Platform, v.RelPath, v.CreatedAt = strings.TrimSpace(v.MountUID), strings.TrimSpace(v.Platform), strings.Trim(strings.TrimSpace(v.RelPath), "/"), strings.TrimSpace(v.CreatedAt)
		v.Exts, v.Tags = nonNilSlice(v.Exts), nonNilSlice(v.Tags)
		out[i] = v
	}
	return out
}
func normalizePluginDTOs(in []PluginInfoDTO) []PluginInfoDTO {
	if in == nil {
		return []PluginInfoDTO{}
	}
	for i := range in {
		in[i].Permissions, in[i].GrantedPermissions, in[i].Warnings = nonNilSlice(in[i].Permissions), nonNilSlice(in[i].GrantedPermissions), nonNilSlice(in[i].Warnings)
		in[i].SidebarPages, in[i].MountViews, in[i].InspectorSections, in[i].NotchEntries = nonNilSlice(in[i].SidebarPages), nonNilSlice(in[i].MountViews), nonNilSlice(in[i].InspectorSections), nonNilSlice(in[i].NotchEntries)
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
	return callHookVal(s, ctx, "plugin:rescan", "插件重新扫描尚未接线", s.plugins.RescanPlugins != nil, func() ([]PluginInfoDTO, error) {
		list, err := s.plugins.RescanPlugins()
		return normalizePluginDTOs(list), err
	})
}
func (s *Service) EnablePlugin(ctx context.Context, req EnablePluginRequest) (PluginInfoDTO, error) {
	return callHookVal(s, ctx, "plugin:enable", "插件启用尚未接线", s.plugins.EnablePlugin != nil, func() (PluginInfoDTO, error) {
		if id := strings.TrimSpace(req.PluginID); id == "" {
			return PluginInfoDTO{}, errors.New("启用请求缺少 pluginId")
		} else {
			return s.plugins.EnablePlugin(id, req.Permissions)
		}
	})
}
func (s *Service) DisablePlugin(ctx context.Context, pluginID string) (PluginInfoDTO, error) {
	return callHookVal(s, ctx, "plugin:disable", "插件停用尚未接线", s.plugins.DisablePlugin != nil, func() (PluginInfoDTO, error) {
		if id := strings.TrimSpace(pluginID); id == "" {
			return PluginInfoDTO{}, errors.New("停用请求缺少 pluginId")
		} else {
			return s.plugins.DisablePlugin(id)
		}
	})
}
func (s *Service) UninstallPlugin(ctx context.Context, req UninstallPluginRequest) error {
	return s.callHookNotify(ctx, "plugin:uninstall", "插件卸载尚未接线", s.plugins.UninstallPlugin != nil, func() error {
		if id := strings.TrimSpace(req.PluginID); id == "" {
			return errors.New("卸载请求缺少 pluginId")
		} else {
			return s.plugins.UninstallPlugin(id, req.RemoveData)
		}
	})
}
func (s *Service) SetMountPluginView(ctx context.Context, req SetMountPluginViewRequest) error {
	return s.callHookNotify(ctx, "", "挂载视图绑定尚未接线", s.plugins.SetMountPluginView != nil, func() error {
		if uid := strings.TrimSpace(req.MountUID); uid == "" {
			return errors.New("绑定请求缺少 mountUid")
		} else {
			return s.plugins.SetMountPluginView(uid, strings.TrimSpace(req.ViewKey))
		}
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
func (s *Service) SetPluginSlot(ctx context.Context, req PluginSlotRequest) error {
	return s.dispatchMain(ctx, func() error {
		if s.plugins.SetPluginSlot == nil {
			return nil
		}
		return s.plugins.SetPluginSlot(req)
	})
}
func (s *Service) SetOverlayToasts(ctx context.Context, toasts []OverlayToastDTO) error {
	return s.dispatchMain(ctx, func() error {
		if s.plugins.SetOverlayToasts == nil {
			return nil
		}
		return s.plugins.SetOverlayToasts(toasts)
	})
}
func (s *Service) GetCaptureStatus(ctx context.Context) (CaptureStatusDTO, error) {
	return callMain(s, ctx, func() (CaptureStatusDTO, error) {
		if s.capture.GetCaptureStatus == nil {
			return CaptureStatusDTO{}, nil
		}
		return s.capture.GetCaptureStatus()
	})
}
func (s *Service) SetCaptureTakeover(ctx context.Context, req SetCaptureTakeoverRequest) (CaptureStatusDTO, error) {
	return callHookVal(s, ctx, "capture:set", "截屏接管尚未接线", s.capture.SetCaptureTakeover != nil, func() (CaptureStatusDTO, error) { return s.capture.SetCaptureTakeover(req) })
}
func (s *Service) RestoreScreencaptureNow(ctx context.Context) (CaptureStatusDTO, error) {
	return callHookVal(s, ctx, "capture:restore", "截屏还原尚未接线", s.capture.RestoreScreencaptureNow != nil, func() (CaptureStatusDTO, error) { return s.capture.RestoreScreencaptureNow() })
}
func (s *Service) GetDesktopIntegrationStatus(ctx context.Context) (DesktopIntegrationStatusDTO, error) {
	return callMain(s, ctx, func() (DesktopIntegrationStatusDTO, error) {
		if s.sys.GetDesktopIntegrationStatus == nil {
			return DesktopIntegrationStatusDTO{Hotkeys: []HotkeyActionStatusDTO{}}, nil
		}
		st := s.sys.GetDesktopIntegrationStatus()
		st.Hotkeys = nonNilSlice(st.Hotkeys)
		return st, nil
	})
}
func (s *Service) SetOpenAtLogin(ctx context.Context, req SetOpenAtLoginRequest) (DesktopIntegrationStatusDTO, error) {
	return callMain(s, ctx, func() (DesktopIntegrationStatusDTO, error) {
		if s.sys.SetOpenAtLogin == nil {
			return DesktopIntegrationStatusDTO{Hotkeys: []HotkeyActionStatusDTO{}}, errors.New("开机自动启动尚未接线")
		}
		st, err := s.sys.SetOpenAtLogin(req.Enabled)
		st.Hotkeys = nonNilSlice(st.Hotkeys)
		if err == nil {
			s.notifyChanged("desktop:login-item")
		}
		return st, err
	})
}
