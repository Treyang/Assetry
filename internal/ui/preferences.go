package appui

import (
	"assetry/internal/core"
	"assetry/internal/core/appconfig"
	"assetry/internal/core/model"
	"assetry/internal/facade"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"time"
)

const (
	AppearancePresetWarmPaper, AppearancePresetSage, AppearancePresetMistBlue, AppearancePresetGraphite          = "warm_paper", "sage", "mist_blue", "graphite"
	preferencesVersion, accountBioMaxRunes, notchHoverDelayMinMs, notchHoverDelayMaxMs, notchHoverDelayDefaultMs = 1, 200, 0, 800, 250
	fontSizeMinPx, fontSizeMaxPx, maxSmartViews                                                                  = 10, 18, 100
	fontSizeBasePx, fontScaleMin, fontScaleMax, fontScaleStandard                                                = float32(13), float32(10.0 / 13.0), float32(18.0 / 13.0), float32(1.0)
)

var (
	prefsDebounceDelay = 300 * time.Millisecond
	avatarTonePresets  = []struct{ Key, Label, Hex string }{{"terracotta", "暖陶土", "#C66142"}, {"sage", "鼠尾草", "#4D7C5D"}, {"mist", "雾海蓝", "#3B6FA0"}, {"amber", "焦糖琥珀", "#B87A2A"}, {"plum", "暖梅紫", "#7D527B"}, {"slate", "石墨灰", "#4A525A"}}
	validAvatarTones   = map[string]bool{"terracotta": true, "sage": true, "mist": true, "amber": true, "plum": true, "slate": true}
	validPresets       = map[string]bool{AppearancePresetWarmPaper: true, AppearancePresetSage: true, AppearancePresetMistBlue: true, AppearancePresetGraphite: true}
	validThemeModes    = map[string]bool{"light": true, "dark": true, "system": true}
	validGridViews     = map[string]bool{"masonry": true, "grid": true, "justified": true, "list": true}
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
type CollectionPlatformPref struct {
	ID          string   `json:"id"`
	Label       string   `json:"label"`
	Hosts       []string `json:"hosts"`
	BookmarkURL string   `json:"bookmark_url,omitempty"`
	Enabled     bool     `json:"enabled"`
	Builtin     bool     `json:"builtin"`
}
type UIPreferences struct {
	Version                int                      `json:"version"`
	Account                AccountProfile           `json:"account"`
	Appearance             AppearancePrefs          `json:"appearance"`
	Notch                  NotchPrefs               `json:"notch"`
	Capture                CapturePrefs             `json:"capture"`
	Hotkeys                HotkeysPrefs             `json:"hotkeys"`
	SmartViews             []SmartViewPreset        `json:"smart_views,omitempty"`
	CollectionPlatforms    []CollectionPlatformPref `json:"collection_platforms,omitempty"`
	LastWorkspaceParentDir string                   `json:"last_workspace_parent_dir,omitempty"`
}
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
	Preset         string   `json:"preset"`
	PrimaryHex     string   `json:"primary_hex"`
	SurfaceHex     string   `json:"surface_hex"`
	FontFamily     string   `json:"font_family"`
	FontScale      float32  `json:"font_scale"`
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
		return firstNonEmpty(u.Name, u.Username, "本地用户")
	}
	return "本地用户"
}
func boolPtr(v bool) *bool          { return &v }
func float64Ptr(v float64) *float64 { return &v }
func DefaultAccountProfile() AccountProfile {
	return AccountProfile{DisplayName: defaultAccountDisplayName(), AvatarTone: "terracotta"}
}
func DefaultAppearancePrefs() AppearancePrefs {
	return AppearancePrefs{Preset: AppearancePresetWarmPaper, FontScale: fontScaleStandard, ThemeMode: "system", GridView: "masonry", GridDensity: float64Ptr(0.5), ShowCardTitles: boolPtr(true)}
}
func DefaultNotchPrefs() NotchPrefs {
	return NotchPrefs{Enabled: true, HoverExpand: true, HoverDelayMs: notchHoverDelayDefaultMs, ShowRecentShelf: true, ShowQuickText: true, ShowOrganizeHint: true, Style: "classic", Line: defaultNotchLinePrefs()}
}
func DefaultPreferences() UIPreferences {
	return UIPreferences{Version: preferencesVersion, Account: DefaultAccountProfile(), Appearance: DefaultAppearancePrefs(), Notch: DefaultNotchPrefs(), Capture: CapturePrefs{AutoTakeover: true}, Hotkeys: DefaultHotkeysPrefs()}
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
	s = pick(strings.HasPrefix(s, "#"), s, "#"+s)
	return pick(len(s) == 7 && strings.Trim(s[1:], "0123456789abcdefABCDEF") == "", strings.ToUpper(s), "")
}
func clampFontScale(scale float32) float32 {
	return pick(scale <= 0, fontScaleStandard, clampOrd(scale, fontScaleMin, fontScaleMax))
}
func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	if r := []rune(s); len(r) > maxRunes {
		return string(r[:maxRunes])
	}
	return s
}
func normalizePreferences(p UIPreferences) UIPreferences {
	p.Version = posOr(p.Version, preferencesVersion)
	p.Account.DisplayName = firstNonEmpty(p.Account.DisplayName, defaultAccountDisplayName())
	p.Account.Initials, p.Account.Bio = truncateRunes(strings.TrimSpace(p.Account.Initials), 2), truncateRunes(strings.TrimSpace(p.Account.Bio), accountBioMaxRunes)
	p.Account.Email, p.Account.Role = strings.TrimSpace(p.Account.Email), strings.TrimSpace(p.Account.Role)
	p.Account.AvatarTone = pick(validAvatarTones[p.Account.AvatarTone], p.Account.AvatarTone, "terracotta")
	p.Appearance.Preset = pick(validPresets[p.Appearance.Preset], p.Appearance.Preset, AppearancePresetWarmPaper)
	p.Appearance.PrimaryHex, p.Appearance.SurfaceHex = normalizeHex(p.Appearance.PrimaryHex), normalizeHex(p.Appearance.SurfaceHex)
	p.Appearance.FontFamily, p.Appearance.FontScale = strings.TrimSpace(p.Appearance.FontFamily), clampFontScale(p.Appearance.FontScale)
	tm, gv := strings.ToLower(strings.TrimSpace(p.Appearance.ThemeMode)), strings.TrimSpace(p.Appearance.GridView)
	p.Appearance.ThemeMode, p.Appearance.GridView = pick(validThemeModes[tm], tm, "system"), pick(validGridViews[gv], gv, "masonry")
	at := strings.ToLower(strings.TrimSpace(p.Appearance.AccentTone))
	p.Appearance.AccentTone, p.Appearance.AccentHex = pick(len(at) <= 32, at, ""), normalizeHex(p.Appearance.AccentHex)
	gd := 0.5
	when(p.Appearance.GridDensity != nil, func() { gd = clampOrd(*p.Appearance.GridDensity, 0, 1) })
	p.Appearance.GridDensity = &gd
	when(p.Appearance.ShowCardTitles == nil, func() { p.Appearance.ShowCardTitles = boolPtr(true) })
	p.Notch.HoverDelayMs, p.Notch.Style = clampOrd(p.Notch.HoverDelayMs, notchHoverDelayMinMs, notchHoverDelayMaxMs), "classic"
	p.Notch.Line, p.Hotkeys, p.SmartViews = normalizeNotchLinePrefs(p.Notch.Line), normalizeHotkeysPrefs(p.Hotkeys), normalizeSmartViews(p.SmartViews)
	p.CollectionPlatforms = normalizeCollectionPlatforms(p.CollectionPlatforms)
	p.LastWorkspaceParentDir = strings.TrimSpace(p.LastWorkspaceParentDir)
	return p
}
func normalizeCollectionPlatforms(in []CollectionPlatformPref) []CollectionPlatformPref {
	catalog := model.BuiltinPlatformCatalog()
	builtinByID := make(map[string]model.BuiltinPlatformOption, len(catalog))
	for _, b := range catalog {
		builtinByID[b.Spec.ID] = b
	}
	out := make([]CollectionPlatformPref, 0, max(len(catalog), len(in)))
	seen := make(map[string]bool, len(catalog)+len(in))
	// 先按内置顺序保留（以用户已存开关与可补充域名/书签页为准，缺失内置项补默认）
	byInput := make(map[string]CollectionPlatformPref, len(in))
	for _, item := range in {
		id := strings.ToLower(strings.TrimSpace(item.ID))
		if id != "" {
			byInput[id] = item
		}
	}
	for _, b := range catalog {
		id := b.Spec.ID
		seen[id] = true
		if saved, ok := byInput[id]; ok {
			hosts := dedupeStrings(append(append([]string(nil), b.Spec.Hosts...), saved.Hosts...), model.NormalizePlatformHost)
			bm := firstNonEmpty(strings.TrimSpace(saved.BookmarkURL), b.Spec.BookmarkURL)
			out = append(out, CollectionPlatformPref{ID: id, Label: firstNonEmpty(truncateRunes(strings.TrimSpace(saved.Label), 32), b.Spec.DisplayName), Hosts: hosts, BookmarkURL: bm, Enabled: saved.Enabled, Builtin: true})
		} else {
			out = append(out, CollectionPlatformPref{ID: id, Label: b.Spec.DisplayName, Hosts: append([]string(nil), b.Spec.Hosts...), BookmarkURL: b.Spec.BookmarkURL, Enabled: b.DefaultEnabled, Builtin: true})
		}
	}
	// 再追加用户自定义平台（上限 40 个）
	for _, item := range in {
		id := sanitizePlatformID(item.ID)
		label := truncateRunes(strings.TrimSpace(item.Label), 32)
		if id == "" || label == "" || seen[id] {
			continue
		}
		hosts := dedupeStrings(item.Hosts, model.NormalizePlatformHost)
		if len(hosts) == 0 {
			continue
		}
		seen[id] = true
		bm := strings.TrimSpace(item.BookmarkURL)
		if bm != "" && !strings.HasPrefix(bm, "http://") && !strings.HasPrefix(bm, "https://") {
			bm = "https://" + bm
		}
		out = append(out, CollectionPlatformPref{ID: id, Label: label, Hosts: hosts, BookmarkURL: bm, Enabled: item.Enabled, Builtin: false})
		if len(out) >= len(catalog)+40 {
			break
		}
	}
	return out
}
func sanitizePlatformID(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
		if b.Len() >= 32 {
			break
		}
	}
	return strings.Trim(b.String(), "-_")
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
		out = append(out, SmartViewPreset{ID: id, Name: truncateRunes(name, 48), Query: strings.TrimSpace(sv.Query), Scope: strings.TrimSpace(sv.Scope), Platform: strings.TrimSpace(sv.Platform), ScopePinned: sv.ScopePinned, RelPath: strings.Trim(strings.TrimSpace(sv.RelPath), "/"), CreatedAt: strings.TrimSpace(sv.CreatedAt), KindGroup: sv.KindGroup, AssetsOnly: sv.AssetsOnly, MountUID: strings.TrimSpace(sv.MountUID), Exts: dedupeStrings(sv.Exts, model.NormalizeExt), Tags: dedupeStrings(sv.Tags, strings.TrimSpace)})
		if len(out) >= maxSmartViews {
			break
		}
	}
	return out
}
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
func (a *AppController) ensurePrefs() {
	when(!a.prefsInitialized, func() { a.prefs, a.prefsInitialized = DefaultPreferences(), true })
}
func (a *AppController) setPreferencesPath(p string) {
	withLock(&a.prefsMu, func() { a.prefsPath = strings.TrimSpace(p) })
}
func (a *AppController) loadPreferencesFromPath() error {
	a.ensurePrefs()
	p := lockGet(&a.prefsMu, func() string { return a.prefsPath })
	if p == "" {
		return nil
	}
	prefs, err := LoadPreferences(p)
	a.prefs, a.prefsInitialized = prefs, true
	a.syncCollectionPlatformsFromPrefs()
	withLock(&a.prefsMu, func() {
		a.prefsNeedsCorruptBackup = err != nil
		a.prefsLoadErr = pick(err != nil, func() string { return err.Error() }, func() string { return "" })()
	})
	return err
}
func (a *AppController) preferencesToFacadeDTO() facade.PreferencesDTO {
	a.ensurePrefs()
	p := normalizePreferences(a.prefs)
	px := clampOrd(int(p.Appearance.FontScale*fontSizeBasePx+0.5), fontSizeMinPx, fontSizeMaxPx)
	return facade.PreferencesDTO{DisplayName: p.Account.DisplayName, Initials: p.Account.Initials, AvatarTone: p.Account.AvatarTone, Email: p.Account.Email, Role: p.Account.Role, Bio: p.Account.Bio, ThemePreset: p.Appearance.Preset, PrimaryHex: p.Appearance.PrimaryHex, SurfaceHex: p.Appearance.SurfaceHex, FontFamily: p.Appearance.FontFamily, FontSizePx: px, FontScale: p.Appearance.FontScale, ThemeMode: p.Appearance.ThemeMode, AccentTone: p.Appearance.AccentTone, AccentHex: p.Appearance.AccentHex, GridView: p.Appearance.GridView, GridDensity: float64Ptr(*p.Appearance.GridDensity), ShowCardTitles: boolPtr(p.Appearance.ShowCardTitles != nil && *p.Appearance.ShowCardTitles), NotchEnabled: p.Notch.Enabled, NotchHoverExpand: p.Notch.HoverExpand, NotchHoverDelayMs: p.Notch.HoverDelayMs, NotchShowRecent: p.Notch.ShowRecentShelf, NotchShowQuickText: p.Notch.ShowQuickText, NotchShowOrganize: p.Notch.ShowOrganizeHint, DefaultDropMountUID: p.Notch.DefaultDropMountUID, LastWorkspaceDir: p.LastWorkspaceParentDir, AppVersion: core.AppVersion, SmartViews: smartViewsToDTO(p.SmartViews), CollectionPlatforms: collectionPlatformsToDTO(p.CollectionPlatforms), NotchLine: notchLineToDTO(p.Notch.Line), AvailableNotchEntries: a.availableNotchEntryDTOs(), Capture: &facade.CapturePrefsDTO{AutoTakeover: p.Capture.AutoTakeover, AllowOverrideCustom: p.Capture.AllowOverrideCustom}, Hotkeys: hotkeysToFacadeDTO(p.Hotkeys)}
}
func (a *AppController) applyFacadePreferencesDTO(dto facade.PreferencesDTO) facade.PreferencesDTO {
	a.ensurePrefs()
	p := a.prefs
	p.Account = AccountProfile{DisplayName: dto.DisplayName, Initials: dto.Initials, AvatarTone: dto.AvatarTone, Email: dto.Email, Role: dto.Role, Bio: dto.Bio}
	p.Appearance.Preset = pick(dto.ThemePreset != "", dto.ThemePreset, p.Appearance.Preset)
	p.Appearance.PrimaryHex, p.Appearance.SurfaceHex, p.Appearance.FontFamily = dto.PrimaryHex, dto.SurfaceHex, dto.FontFamily
	p.Appearance.ThemeMode = pick(dto.ThemeMode != "", dto.ThemeMode, p.Appearance.ThemeMode)
	p.Appearance.AccentTone = pick(dto.AccentTone != "", dto.AccentTone, p.Appearance.AccentTone)
	p.Appearance.AccentHex = pick(dto.AccentHex != "", dto.AccentHex, p.Appearance.AccentHex)
	p.Appearance.GridView = pick(dto.GridView != "", dto.GridView, p.Appearance.GridView)
	when(dto.GridDensity != nil, func() { p.Appearance.GridDensity = float64Ptr(clampOrd(*dto.GridDensity, 0, 1)) })
	when(dto.ShowCardTitles != nil, func() { p.Appearance.ShowCardTitles = boolPtr(*dto.ShowCardTitles) })
	if dto.FontSizePx >= fontSizeMinPx && dto.FontSizePx <= fontSizeMaxPx {
		p.Appearance.FontScale = float32(dto.FontSizePx) / fontSizeBasePx
	} else if dto.FontScale > 0 {
		p.Appearance.FontScale = dto.FontScale
	}
	p.Notch = NotchPrefs{Enabled: dto.NotchEnabled, HoverExpand: dto.NotchHoverExpand, HoverDelayMs: dto.NotchHoverDelayMs, ShowRecentShelf: dto.NotchShowRecent, ShowQuickText: dto.NotchShowQuickText, ShowOrganizeHint: dto.NotchShowOrganize, Style: "classic", DefaultDropMountUID: dto.DefaultDropMountUID, Line: p.Notch.Line}
	when(!notchLineDTOIsZero(dto.NotchLine), func() { p.Notch.Line = notchLineFromDTO(dto.NotchLine) })
	when(strings.TrimSpace(dto.LastWorkspaceDir) != "", func() { p.LastWorkspaceParentDir = dto.LastWorkspaceDir })
	when(dto.SmartViews != nil, func() { p.SmartViews = smartViewsFromDTO(dto.SmartViews) })
	when(dto.CollectionPlatforms != nil, func() { p.CollectionPlatforms = collectionPlatformsFromDTO(dto.CollectionPlatforms) })
	when(dto.Capture != nil, func() {
		p.Capture = CapturePrefs{AutoTakeover: dto.Capture.AutoTakeover, AllowOverrideCustom: dto.Capture.AllowOverrideCustom}
	})
	when(dto.Hotkeys != nil, func() { p.Hotkeys = hotkeysFromFacadeDTO(dto.Hotkeys) })
	a.prefs = normalizePreferences(p)
	a.syncCollectionPlatformsFromPrefs()
	a.schedulePreferencesSave()
	a.syncNotchVisibilityFromPrefs()
	a.invalidateNotch()
	a.syncCaptureTakeoverFromPrefs()
	a.syncGlobalHotkeysFromPrefs()
	a.emitPluginThemeToSlot()
	a.notifyVueStateChanged("preferences")
	return a.preferencesToFacadeDTO()
}
func (a *AppController) syncCollectionPlatformsFromPrefs() {
	list := normalizeCollectionPlatforms(a.prefs.CollectionPlatforms)
	specs := make([]model.PlatformSpec, 0, len(list))
	for _, item := range list {
		if item.Enabled {
			specs = append(specs, model.PlatformSpec{
				ID:          item.ID,
				DisplayName: item.Label,
				ShortLabel:  item.Label,
				Hosts:       append([]string(nil), item.Hosts...),
				BookmarkURL: item.BookmarkURL,
			})
		}
	}
	model.SetActivePlatforms(specs)
}
func collectionPlatformsToDTO(in []CollectionPlatformPref) []facade.CollectionPlatformDTO {
	out := make([]facade.CollectionPlatformDTO, 0, len(in))
	for _, item := range in {
		out = append(out, facade.CollectionPlatformDTO{
			ID:          item.ID,
			Label:       item.Label,
			Hosts:       append([]string(nil), item.Hosts...),
			BookmarkURL: item.BookmarkURL,
			Enabled:     item.Enabled,
			Builtin:     item.Builtin,
		})
	}
	return out
}
func collectionPlatformsFromDTO(in []facade.CollectionPlatformDTO) []CollectionPlatformPref {
	out := make([]CollectionPlatformPref, 0, len(in))
	for _, item := range in {
		out = append(out, CollectionPlatformPref{
			ID:          item.ID,
			Label:       item.Label,
			Hosts:       append([]string(nil), item.Hosts...),
			BookmarkURL: item.BookmarkURL,
			Enabled:     item.Enabled,
			Builtin:     item.Builtin,
		})
	}
	return out
}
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
func smartViewsToDTO(views []SmartViewPreset) []facade.SmartViewPresetDTO {
	out := make([]facade.SmartViewPresetDTO, 0, len(views))
	for _, sv := range views {
		out = append(out, facade.SmartViewPresetDTO{ID: sv.ID, Name: sv.Name, Query: sv.Query, Scope: sv.Scope, MountUID: sv.MountUID, Platform: sv.Platform, KindGroup: string(sv.KindGroup), Exts: append([]string{}, sv.Exts...), Tags: append([]string{}, sv.Tags...), ScopePinned: sv.ScopePinned, AssetsOnly: sv.AssetsOnly, RelPath: sv.RelPath, CreatedAt: sv.CreatedAt})
	}
	return out
}
func smartViewsFromDTO(views []facade.SmartViewPresetDTO) []SmartViewPreset {
	out := make([]SmartViewPreset, 0, len(views))
	for _, sv := range views {
		out = append(out, SmartViewPreset{ID: sv.ID, Name: sv.Name, Query: sv.Query, Scope: sv.Scope, MountUID: sv.MountUID, Platform: sv.Platform, KindGroup: model.KindGroup(sv.KindGroup), Exts: sv.Exts, Tags: sv.Tags, ScopePinned: sv.ScopePinned, AssetsOnly: sv.AssetsOnly, RelPath: sv.RelPath, CreatedAt: sv.CreatedAt})
	}
	return out
}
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
	var (
		gen   uint64
		p     string
		delay time.Duration
	)
	withLock(&a.prefsMu, func() {
		a.prefsDirty = true
		a.prefsSaveGen++
		gen, p, a.prefsPendingSnapshot = a.prefsSaveGen, strings.TrimSpace(a.prefsPath), snapshot
		when(a.prefsSaveTimer != nil, func() { a.prefsSaveTimer.Stop() })
		delay = prefsDebounceDelay
		when(p != "" && delay > 0, func() {
			a.prefsSaveTimer = time.AfterFunc(delay, func() {
				var (
					pending UIPreferences
					ok      bool
				)
				withLock(&a.prefsMu, func() {
					when(!a.prefsQuitting && gen == a.prefsSaveGen, func() { pending, ok = a.prefsPendingSnapshot, true })
				})
				when(ok, func() {
					if err := a.writePreferencesSnapshot(pending, gen); err != nil {
						log.Printf("assetry/prefs: 去抖保存界面偏好失败: %v", err)
					}
				})
			})
		})
	})
	when(p != "" && delay <= 0, func() {
		if err := a.writePreferencesSnapshot(snapshot, gen); err != nil {
			log.Printf("assetry/prefs: 保存界面偏好失败: %v", err)
		}
	})
}
func (a *AppController) writePreferencesSnapshot(snapshot UIPreferences, gen uint64) error {
	a.prefsMu.Lock()
	defer a.prefsMu.Unlock()
	p := strings.TrimSpace(a.prefsPath)
	if (gen != 0 && gen != a.prefsSaveGen) || p == "" {
		return nil
	}
	if a.prefsNeedsCorruptBackup {
		ts := time.Now().Format("20060102-150405")
		bp := filepath.Join(filepath.Dir(p), fmt.Sprintf("preferences.corrupt-%s.json", ts))
		if _, err := os.Stat(bp); err == nil {
			bp = filepath.Join(filepath.Dir(p), fmt.Sprintf("preferences.corrupt-%s-%d.json", ts, time.Now().UnixNano()%1000000))
		}
		if err := appconfig.BackupConfigFile(p, bp, true); err != nil {
			return fmt.Errorf("备份损坏的偏好文件失败: %w", err)
		}
	}
	if err := SavePreferences(p, snapshot); err != nil {
		return err
	}
	when(gen == 0 || gen == a.prefsSaveGen, func() { a.prefsDirty = false })
	a.prefsNeedsCorruptBackup, a.prefsLoadErr = false, ""
	return nil
}
func (a *AppController) savePreferencesNow() error {
	a.ensurePrefs()
	snapshot := normalizePreferences(a.prefs)
	gen := lockGet(&a.prefsMu, func() uint64 {
		when(a.prefsSaveTimer != nil, func() { a.prefsSaveTimer.Stop(); a.prefsSaveTimer = nil })
		a.prefsSaveGen++
		a.prefsPendingSnapshot = snapshot
		return a.prefsSaveGen
	})
	return a.writePreferencesSnapshot(snapshot, gen)
}
func (a *AppController) flushPreferences() {
	a.stopPaceMonitor()
	shouldSave := lockGet(&a.prefsMu, func() bool {
		a.prefsQuitting = true
		when(a.prefsSaveTimer != nil, func() { a.prefsSaveTimer.Stop(); a.prefsSaveTimer = nil })
		return a.prefsDirty && strings.TrimSpace(a.prefsPath) != ""
	})
	when(shouldSave, func() {
		if err := a.savePreferencesNow(); err != nil {
			log.Printf("assetry/prefs: 退出前同步保存偏好失败: %v", err)
		}
	})
}
