package appui

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/appconfig"
	"assetry/internal/core/model"
	"assetry/internal/facade"
)

const (
	AppearancePresetWarmPaper = "warm_paper"
	AppearancePresetSage      = "sage"
	AppearancePresetMistBlue  = "mist_blue"
	AppearancePresetGraphite  = "graphite"

	preferencesVersion       = 1
	accountBioMaxRunes       = 200
	notchHoverDelayMinMs     = 0
	notchHoverDelayMaxMs     = 800
	notchHoverDelayDefaultMs = 200
	fontSizeBasePx           = float32(13)
	fontSizeMinPx            = 10
	fontSizeMaxPx            = 18
	fontScaleMin             = float32(10.0 / 13.0)
	fontScaleMax             = float32(18.0 / 13.0)
	fontScaleStandard        = float32(1.0)
)

var (
	prefsDebounceDelay = 300 * time.Millisecond
	avatarTonePresets  = []struct{ Key, Label, Hex string }{
		{"terracotta", "暖陶土", "#C66142"}, {"sage", "鼠尾草", "#4D7C5D"},
		{"mist", "雾海蓝", "#3B6FA0"}, {"amber", "焦糖琥珀", "#B87A2A"},
		{"plum", "暖梅紫", "#7D527B"}, {"slate", "石墨灰", "#4A525A"},
	}
	validAvatarTones = map[string]bool{
		"terracotta": true, "sage": true, "mist": true, "amber": true, "plum": true, "slate": true,
	}
)

type SmartViewPreset struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Query       string          `json:"query,omitempty"`
	Scope       string          `json:"scope,omitempty"`
	KindGroup   model.KindGroup `json:"kind_group,omitempty"`
	Exts        []string        `json:"exts,omitempty"`
	Tags        []string        `json:"tags,omitempty"`
	AssetsOnly  bool            `json:"assets_only,omitempty"`
	MountUID    string          `json:"mount_uid,omitempty"`
	Platform    string          `json:"platform,omitempty"`
	ScopePinned bool            `json:"scope_pinned,omitempty"`
	RelPath     string          `json:"rel_path,omitempty"`
	CreatedAt   string          `json:"created_at,omitempty"`
}

type UIPreferences struct {
	Version                int               `json:"version"`
	Account                AccountProfile    `json:"account"`
	Appearance             AppearancePrefs   `json:"appearance"`
	Notch                  NotchPrefs        `json:"notch"`
	Capture                CapturePrefs      `json:"capture"`
	Hotkeys                HotkeysPrefs      `json:"hotkeys"`
	SmartViews             []SmartViewPreset `json:"smart_views,omitempty"`
	LastWorkspaceParentDir string            `json:"last_workspace_parent_dir,omitempty"`
}

// CapturePrefs 是零 TCC 截屏接管的本机偏好（持久化入 preferences.json）。
type CapturePrefs struct {
	AutoTakeover        bool `json:"auto_takeover"`
	AllowOverrideCustom bool `json:"allow_override_custom"`
}

type AccountProfile struct {
	DisplayName string `json:"display_name"`
	Initials    string `json:"initials"`
	AvatarTone  string `json:"avatar_tone"`
	Email       string `json:"email"`
	Role        string `json:"role"`
	Bio         string `json:"bio"`
}

type AppearancePrefs struct {
	Preset     string  `json:"preset"`
	PrimaryHex string  `json:"primary_hex"`
	SurfaceHex string  `json:"surface_hex"`
	FontFamily string  `json:"font_family"`
	FontScale  float32 `json:"font_scale"`
	// 018 Pond 主题与画廊偏好（旧 preset 继续向后兼容读取，新字段缺省安全回落）。
	ThemeMode      string   `json:"theme_mode,omitempty"`
	AccentTone     string   `json:"accent_tone,omitempty"`
	AccentHex      string   `json:"accent_hex,omitempty"`
	GridView       string   `json:"grid_view,omitempty"`
	GridDensity    *float64 `json:"grid_density,omitempty"`
	ShowCardTitles *bool    `json:"show_card_titles,omitempty"`
}

type NotchPrefs struct {
	Enabled             bool           `json:"enabled"`
	HoverExpand         bool           `json:"hover_expand"`
	HoverDelayMs        int            `json:"hover_delay_ms"`
	ShowRecentShelf     bool           `json:"show_recent_shelf"`
	ShowQuickText       bool           `json:"show_quick_text"`
	ShowOrganizeHint    bool           `json:"show_organize_hint"`
	Style               string         `json:"style"`
	DefaultDropMountUID string         `json:"default_drop_mount_uid,omitempty"`
	Line                NotchLinePrefs `json:"line"`
}

func defaultAccountDisplayName() string {
	if u, err := user.Current(); err == nil && u != nil {
		if s := strings.TrimSpace(u.Name); s != "" {
			return s
		}
		if s := strings.TrimSpace(u.Username); s != "" {
			return s
		}
	}
	return "本地用户"
}

func DefaultAccountProfile() AccountProfile {
	return AccountProfile{DisplayName: defaultAccountDisplayName(), AvatarTone: "terracotta"}
}
func boolPtr(v bool) *bool          { return &v }
func float64Ptr(v float64) *float64 { return &v }

func DefaultAppearancePrefs() AppearancePrefs {
	return AppearancePrefs{
		Preset: AppearancePresetWarmPaper, FontScale: fontScaleStandard,
		ThemeMode: "system", GridView: "masonry", GridDensity: float64Ptr(0.5),
		ShowCardTitles: boolPtr(true),
	}
}
func DefaultNotchPrefs() NotchPrefs {
	return NotchPrefs{
		Enabled: true, HoverExpand: true, HoverDelayMs: notchHoverDelayDefaultMs,
		ShowRecentShelf: true, ShowQuickText: true, ShowOrganizeHint: true, Style: "classic",
		Line: defaultNotchLinePrefs(),
	}
}
func DefaultPreferences() UIPreferences {
	return UIPreferences{
		Version: preferencesVersion, Account: DefaultAccountProfile(),
		Appearance: DefaultAppearancePrefs(), Notch: DefaultNotchPrefs(),
		// 017 M4：启动自动接棒截屏默认开启（决策 10）；冲突时状态机拒绝强行接管并提示，不静默覆盖。
		Capture: CapturePrefs{AutoTakeover: true},
		// 023：默认三项高频全局快捷键（⌘⇧K 快搜 / ⌘⇧N 快记 / ⌘⇧L 挂线），设置页可改键或关闭。
		Hotkeys: DefaultHotkeysPrefs(),
	}
}

func DefaultPreferencesPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("读取用户配置目录失败: %w", err)
	}
	return filepath.Join(dir, "assetry", "preferences.json"), nil
}

func normalizeHex(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !strings.HasPrefix(s, "#") {
		s = "#" + s
	}
	if len(s) != 7 || strings.Trim(s[1:], "0123456789abcdefABCDEF") != "" {
		return ""
	}
	return strings.ToUpper(s)
}

func clampFontScale(scale float32) float32 {
	if scale <= 0 {
		return fontScaleStandard
	}
	return max(fontScaleMin, min(fontScaleMax, scale))
}

func normalizePreferences(p UIPreferences) UIPreferences {
	if p.Version <= 0 {
		p.Version = preferencesVersion
	}
	if p.Account.DisplayName = strings.TrimSpace(p.Account.DisplayName); p.Account.DisplayName == "" {
		p.Account.DisplayName = defaultAccountDisplayName()
	}
	p.Account.Initials = truncateRunes(strings.TrimSpace(p.Account.Initials), 2)
	p.Account.Email, p.Account.Role = strings.TrimSpace(p.Account.Email), strings.TrimSpace(p.Account.Role)
	p.Account.Bio = truncateRunes(strings.TrimSpace(p.Account.Bio), accountBioMaxRunes)
	if !validAvatarTones[p.Account.AvatarTone] {
		p.Account.AvatarTone = "terracotta"
	}
	switch p.Appearance.Preset {
	case AppearancePresetWarmPaper, AppearancePresetSage, AppearancePresetMistBlue, AppearancePresetGraphite:
	default:
		p.Appearance.Preset = AppearancePresetWarmPaper
	}
	p.Appearance.PrimaryHex, p.Appearance.SurfaceHex = normalizeHex(p.Appearance.PrimaryHex), normalizeHex(p.Appearance.SurfaceHex)
	p.Appearance.FontFamily = strings.TrimSpace(p.Appearance.FontFamily)
	p.Appearance.FontScale = clampFontScale(p.Appearance.FontScale)
	// 018：主题模式 /网格视图白名单回落，强调色只做格式与长度兜底（15 色名由前端词表维护），
	// 密度钳制到合理区间，卡片标题显隐缺省为显示（旧 preferences.json 无此字段时保持现状）。
	switch strings.ToLower(strings.TrimSpace(p.Appearance.ThemeMode)) {
	case "light", "dark", "system":
		p.Appearance.ThemeMode = strings.ToLower(strings.TrimSpace(p.Appearance.ThemeMode))
	default:
		p.Appearance.ThemeMode = "system"
	}
	p.Appearance.AccentTone = strings.ToLower(strings.TrimSpace(p.Appearance.AccentTone))
	if len(p.Appearance.AccentTone) > 32 {
		p.Appearance.AccentTone = ""
	}
	p.Appearance.AccentHex = normalizeHex(p.Appearance.AccentHex)
	switch strings.TrimSpace(p.Appearance.GridView) {
	case "masonry", "grid", "justified", "list":
		p.Appearance.GridView = strings.TrimSpace(p.Appearance.GridView)
	default:
		p.Appearance.GridView = "masonry"
	}
	if p.Appearance.GridDensity == nil {
		p.Appearance.GridDensity = float64Ptr(0.5)
	} else {
		p.Appearance.GridDensity = float64Ptr(max(0, min(1, *p.Appearance.GridDensity)))
	}
	if p.Appearance.ShowCardTitles == nil {
		p.Appearance.ShowCardTitles = boolPtr(true)
	}
	p.Notch.HoverDelayMs = max(notchHoverDelayMinMs, min(notchHoverDelayMaxMs, p.Notch.HoverDelayMs))
	p.Notch.Style = "classic"
	p.Notch.Line = normalizeNotchLinePrefs(p.Notch.Line)
	p.Hotkeys = normalizeHotkeysPrefs(p.Hotkeys)
	p.SmartViews = normalizeSmartViews(p.SmartViews)
	p.LastWorkspaceParentDir = strings.TrimSpace(p.LastWorkspaceParentDir)
	return p
}

func normalizeSmartViews(in []SmartViewPreset) []SmartViewPreset {
	var out []SmartViewPreset
	seen := make(map[string]bool, len(in))
	for _, sv := range in {
		id, name := strings.TrimSpace(sv.ID), strings.TrimSpace(sv.Name)
		if id == "" || name == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, SmartViewPreset{
			ID: id, Name: truncateRunes(name, 48), Query: strings.TrimSpace(sv.Query),
			Scope: strings.TrimSpace(sv.Scope), Platform: strings.TrimSpace(sv.Platform),
			ScopePinned: sv.ScopePinned, RelPath: strings.Trim(strings.TrimSpace(sv.RelPath), "/"),
			CreatedAt: strings.TrimSpace(sv.CreatedAt),
			KindGroup: sv.KindGroup, AssetsOnly: sv.AssetsOnly, MountUID: strings.TrimSpace(sv.MountUID),
			Exts: dedupeStrings(sv.Exts, model.NormalizeExt), Tags: dedupeStrings(sv.Tags, strings.TrimSpace),
		})
		if len(out) >= maxSmartViews {
			break
		}
	}
	return out
}

const (
	maxSmartViews         = 100
	maxSmartViewNameRunes = 40
)

func dedupeStrings(in []string, norm func(string) string) []string {
	var out []string
	seen := make(map[string]bool, len(in))
	for _, s := range in {
		if v := norm(s); v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

func LoadPreferences(path string) (UIPreferences, error) {
	data, exists, err := appconfig.ReadConfigFile(path)
	if err != nil {
		return DefaultPreferences(), err
	}
	if !exists || len(strings.TrimSpace(string(data))) == 0 {
		return DefaultPreferences(), nil
	}
	prefs := DefaultPreferences()
	if err := json.Unmarshal(data, &prefs); err != nil {
		return DefaultPreferences(), fmt.Errorf("界面偏好文件损坏（已保留原文件，首次重新保存前将自动备份）: %w", err)
	}
	return normalizePreferences(prefs), nil
}

func SavePreferences(path string, prefs UIPreferences) error {
	prefs = normalizePreferences(prefs)
	prefs.Version = preferencesVersion
	data, err := json.MarshalIndent(prefs, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化界面偏好失败: %w", err)
	}
	return appconfig.WriteConfigFileAtomic(path, data)
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	if runes := []rune(s); len(runes) > maxRunes {
		return string(runes[:maxRunes])
	}
	return s
}

func (a *AppController) ensurePrefs() {
	if !a.prefsInitialized {
		a.prefs, a.prefsInitialized = DefaultPreferences(), true
	}
}

func (a *AppController) setPreferencesPath(path string) {
	a.prefsMu.Lock()
	a.prefsPath = strings.TrimSpace(path)
	a.prefsMu.Unlock()
}

func (a *AppController) loadPreferencesFromPath() error {
	a.ensurePrefs()
	a.prefsMu.Lock()
	path := a.prefsPath
	a.prefsMu.Unlock()
	if path == "" {
		return nil
	}
	prefs, err := LoadPreferences(path)
	a.prefs, a.prefsInitialized = prefs, true
	a.prefsMu.Lock()
	if err != nil {
		a.prefsLoadErr, a.prefsNeedsCorruptBackup = err.Error(), true
	} else {
		a.prefsLoadErr, a.prefsNeedsCorruptBackup = "", false
	}
	a.prefsMu.Unlock()
	return err
}

func (a *AppController) preferencesToFacadeDTO() facade.PreferencesDTO {
	a.ensurePrefs()
	p := normalizePreferences(a.prefs)
	px := max(fontSizeMinPx, min(fontSizeMaxPx, int(p.Appearance.FontScale*fontSizeBasePx+0.5)))
	return facade.PreferencesDTO{
		DisplayName: p.Account.DisplayName, Initials: p.Account.Initials, AvatarTone: p.Account.AvatarTone,
		Email: p.Account.Email, Role: p.Account.Role, Bio: p.Account.Bio,
		ThemePreset: p.Appearance.Preset, PrimaryHex: p.Appearance.PrimaryHex, SurfaceHex: p.Appearance.SurfaceHex,
		FontFamily: p.Appearance.FontFamily, FontSizePx: px, FontScale: p.Appearance.FontScale,
		ThemeMode: p.Appearance.ThemeMode, AccentTone: p.Appearance.AccentTone, AccentHex: p.Appearance.AccentHex,
		GridView: p.Appearance.GridView, GridDensity: float64Ptr(*p.Appearance.GridDensity),
		ShowCardTitles: boolPtr(p.Appearance.ShowCardTitles != nil && *p.Appearance.ShowCardTitles),
		NotchEnabled:   p.Notch.Enabled, NotchHoverExpand: p.Notch.HoverExpand, NotchHoverDelayMs: p.Notch.HoverDelayMs,
		NotchShowRecent: p.Notch.ShowRecentShelf, NotchShowQuickText: p.Notch.ShowQuickText, NotchShowOrganize: p.Notch.ShowOrganizeHint,
		DefaultDropMountUID: p.Notch.DefaultDropMountUID, LastWorkspaceDir: p.LastWorkspaceParentDir, AppVersion: core.AppVersion,
		SmartViews:            smartViewsToDTO(p.SmartViews),
		NotchLine:             notchLineToDTO(p.Notch.Line),
		AvailableNotchEntries: a.availableNotchEntryDTOs(),
		Capture:               &facade.CapturePrefsDTO{AutoTakeover: p.Capture.AutoTakeover, AllowOverrideCustom: p.Capture.AllowOverrideCustom},
		Hotkeys:               hotkeysToFacadeDTO(p.Hotkeys),
	}
}

func (a *AppController) applyFacadePreferencesDTO(dto facade.PreferencesDTO) facade.PreferencesDTO {
	a.ensurePrefs()
	p := a.prefs
	p.Account = AccountProfile{
		DisplayName: dto.DisplayName, Initials: dto.Initials, AvatarTone: dto.AvatarTone,
		Email: dto.Email, Role: dto.Role, Bio: dto.Bio,
	}
	if dto.ThemePreset != "" {
		p.Appearance.Preset = dto.ThemePreset
	}
	p.Appearance.PrimaryHex, p.Appearance.SurfaceHex, p.Appearance.FontFamily = dto.PrimaryHex, dto.SurfaceHex, dto.FontFamily
	// 018：Pond 主题与画廊偏好随 DTO 回写；旧客户端零值不覆盖现行设置（与 Capture 同一兼容口径）。
	if dto.ThemeMode != "" {
		p.Appearance.ThemeMode = dto.ThemeMode
	}
	if dto.AccentTone != "" {
		p.Appearance.AccentTone = dto.AccentTone
	}
	if dto.AccentHex != "" {
		p.Appearance.AccentHex = dto.AccentHex
	}
	if dto.GridView != "" {
		p.Appearance.GridView = dto.GridView
	}
	if dto.GridDensity != nil {
		p.Appearance.GridDensity = float64Ptr(max(0, min(1, *dto.GridDensity)))
	}
	if dto.ShowCardTitles != nil {
		p.Appearance.ShowCardTitles = boolPtr(*dto.ShowCardTitles)
	}
	if dto.FontSizePx >= fontSizeMinPx && dto.FontSizePx <= fontSizeMaxPx {
		p.Appearance.FontScale = float32(dto.FontSizePx) / fontSizeBasePx
	} else if dto.FontScale > 0 {
		p.Appearance.FontScale = dto.FontScale
	}
	p.Notch = NotchPrefs{
		Enabled: dto.NotchEnabled, HoverExpand: dto.NotchHoverExpand, HoverDelayMs: dto.NotchHoverDelayMs,
		ShowRecentShelf: dto.NotchShowRecent, ShowQuickText: dto.NotchShowQuickText, ShowOrganizeHint: dto.NotchShowOrganize,
		Style: "classic", DefaultDropMountUID: dto.DefaultDropMountUID,
		Line: p.Notch.Line,
	}
	// 017 M3：挂线配置随偏好整体回写；旧客户端未携带挂线字段时保留现行展示状态不清空。
	if !notchLineDTOIsZero(dto.NotchLine) {
		p.Notch.Line = notchLineFromDTO(dto.NotchLine)
	}
	if strings.TrimSpace(dto.LastWorkspaceDir) != "" {
		p.LastWorkspaceParentDir = dto.LastWorkspaceDir
	}
	if dto.SmartViews != nil {
		p.SmartViews = smartViewsFromDTO(dto.SmartViews)
	}
	// 017 M4：截屏偏好随 DTO 回写；旧客户端未携带 Capture（nil）时保留现行设置不清空。
	if dto.Capture != nil {
		p.Capture = CapturePrefs{AutoTakeover: dto.Capture.AutoTakeover, AllowOverrideCustom: dto.Capture.AllowOverrideCustom}
	}
	// 023：全局快捷键随 DTO 回写；旧客户端未携带 Hotkeys（nil）时保留现行设置不清空。
	if dto.Hotkeys != nil {
		p.Hotkeys = hotkeysFromFacadeDTO(dto.Hotkeys)
	}
	a.prefs = normalizePreferences(p)
	a.schedulePreferencesSave()
	a.syncNotchVisibilityFromPrefs()
	a.invalidateNotch()
	// 017 M4：接管开关变化后对齐截屏接管状态机（启动接管或比较后还原停监听）。
	a.syncCaptureTakeoverFromPrefs()
	// 023：快捷键偏好变更后立即重注册全局快捷键并刷新状态。
	a.syncGlobalHotkeysFromPrefs()
	// 017 M2-B：主题偏好变更后向活跃插件页推送 theme/context 事件跟随换肤。
	a.emitPluginThemeToSlot()
	return a.preferencesToFacadeDTO()
}

// applyFacadePreferencesDTOValidated 保存前严格校验全局快捷键冲突与合法性，再统一应用偏好。
func (a *AppController) applyFacadePreferencesDTOValidated(dto facade.PreferencesDTO) (facade.PreferencesDTO, error) {
	if dto.Hotkeys != nil {
		validated, err := validateHotkeysPrefsStrict(hotkeysFromFacadeDTO(dto.Hotkeys))
		if err != nil {
			return facade.PreferencesDTO{}, err
		}
		dto.Hotkeys = hotkeysToFacadeDTO(validated)
	}
	return a.applyFacadePreferencesDTO(dto), nil
}

// smartViewsToDTO 把持久化结构转为前端 DTO（exts/tags 恒为非空数组，无视图时返回空切片）。
func smartViewsToDTO(views []SmartViewPreset) []facade.SmartViewPresetDTO {
	out := make([]facade.SmartViewPresetDTO, 0, len(views))
	for _, sv := range views {
		exts := append([]string{}, sv.Exts...)
		tags := append([]string{}, sv.Tags...)
		out = append(out, facade.SmartViewPresetDTO{
			ID: sv.ID, Name: sv.Name, Query: sv.Query, Scope: sv.Scope,
			MountUID: sv.MountUID, Platform: sv.Platform, KindGroup: string(sv.KindGroup),
			Exts: exts, Tags: tags, ScopePinned: sv.ScopePinned, AssetsOnly: sv.AssetsOnly,
			RelPath: sv.RelPath, CreatedAt: sv.CreatedAt,
		})
	}
	return out
}

func smartViewsFromDTO(views []facade.SmartViewPresetDTO) []SmartViewPreset {
	out := make([]SmartViewPreset, 0, len(views))
	for _, sv := range views {
		out = append(out, SmartViewPreset{
			ID: sv.ID, Name: sv.Name, Query: sv.Query, Scope: sv.Scope,
			MountUID: sv.MountUID, Platform: sv.Platform, KindGroup: model.KindGroup(sv.KindGroup),
			Exts: sv.Exts, Tags: sv.Tags, ScopePinned: sv.ScopePinned, AssetsOnly: sv.AssetsOnly,
			RelPath: sv.RelPath, CreatedAt: sv.CreatedAt,
		})
	}
	return out
}

// saveSmartViewsNow 经统一偏好通道即时原子落盘智能视图并返回规范化后的 DTO 列表。
func (a *AppController) saveSmartViewsNow(views []facade.SmartViewPresetDTO) ([]facade.SmartViewPresetDTO, error) {
	a.ensurePrefs()
	a.prefs.SmartViews = smartViewsFromDTO(views)
	if err := a.savePreferencesNow(); err != nil {
		return nil, fmt.Errorf("保存智能视图失败：%w", err)
	}
	return a.preferencesToFacadeDTO().SmartViews, nil
}

func (a *AppController) schedulePreferencesSave() {
	a.ensurePrefs()
	snapshot := normalizePreferences(a.prefs)
	a.prefsMu.Lock()
	a.prefsDirty = true
	a.prefsSaveGen++
	gen, path := a.prefsSaveGen, strings.TrimSpace(a.prefsPath)
	a.prefsPendingSnapshot = snapshot
	if path == "" {
		a.prefsMu.Unlock()
		return
	}
	if a.prefsSaveTimer != nil {
		a.prefsSaveTimer.Stop()
	}
	delay := prefsDebounceDelay
	if delay <= 0 {
		a.prefsMu.Unlock()
		if err := a.writePreferencesSnapshot(snapshot, gen); err != nil {
			log.Printf("assetry/prefs: 保存界面偏好失败: %v", err)
		}
		return
	}
	a.prefsSaveTimer = time.AfterFunc(delay, func() {
		a.prefsMu.Lock()
		if a.prefsQuitting || gen != a.prefsSaveGen {
			a.prefsMu.Unlock()
			return
		}
		pending := a.prefsPendingSnapshot
		a.prefsMu.Unlock()
		if err := a.writePreferencesSnapshot(pending, gen); err != nil {
			log.Printf("assetry/prefs: 去抖保存界面偏好失败: %v", err)
		}
	})
	a.prefsMu.Unlock()
}

func (a *AppController) writePreferencesSnapshot(snapshot UIPreferences, gen uint64) error {
	a.prefsMu.Lock()
	defer a.prefsMu.Unlock()
	if (gen != 0 && gen != a.prefsSaveGen) || strings.TrimSpace(a.prefsPath) == "" {
		return nil
	}
	path := strings.TrimSpace(a.prefsPath)
	if a.prefsNeedsCorruptBackup {
		ts := time.Now().Format("20060102-150405")
		backupPath := filepath.Join(filepath.Dir(path), fmt.Sprintf("preferences.corrupt-%s.json", ts))
		if _, err := os.Stat(backupPath); err == nil {
			backupPath = filepath.Join(filepath.Dir(path), fmt.Sprintf("preferences.corrupt-%s-%d.json", ts, time.Now().UnixNano()%1000000))
		}
		if err := appconfig.BackupConfigFile(path, backupPath, true); err != nil {
			return fmt.Errorf("备份损坏的偏好文件失败: %w", err)
		}
	}
	if err := SavePreferences(path, snapshot); err != nil {
		return err
	}
	if gen == 0 || gen == a.prefsSaveGen {
		a.prefsDirty = false
	}
	a.prefsNeedsCorruptBackup, a.prefsLoadErr = false, ""
	return nil
}

func (a *AppController) savePreferencesNow() error {
	a.ensurePrefs()
	snapshot := normalizePreferences(a.prefs)
	a.prefsMu.Lock()
	if a.prefsSaveTimer != nil {
		a.prefsSaveTimer.Stop()
		a.prefsSaveTimer = nil
	}
	a.prefsSaveGen++
	gen := a.prefsSaveGen
	a.prefsPendingSnapshot = snapshot
	a.prefsMu.Unlock()
	return a.writePreferencesSnapshot(snapshot, gen)
}

func (a *AppController) flushPreferences() {
	// 018 M2：退出收尾统一经 flushPreferences 调用（finalizeQuit 顺序保证）——停 pace 定时轮询防泄漏。
	a.stopPaceMonitor()
	a.prefsMu.Lock()
	a.prefsQuitting = true
	if a.prefsSaveTimer != nil {
		a.prefsSaveTimer.Stop()
		a.prefsSaveTimer = nil
	}
	dirty, hasPath := a.prefsDirty, strings.TrimSpace(a.prefsPath) != ""
	a.prefsMu.Unlock()
	if dirty && hasPath {
		if err := a.savePreferencesNow(); err != nil {
			log.Printf("assetry/prefs: 退出前同步保存偏好失败: %v", err)
		}
	}
}
