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
	"unicode/utf8"

	"assetry/internal/core"
	"assetry/internal/core/appconfig"
	"assetry/internal/core/model"
	"assetry/internal/facade"
	"github.com/egoist/mygo/ui"
)

const (
	AppearancePresetWarmPaper = "warm_paper"
	AppearancePresetSage      = "sage"
	AppearancePresetMistBlue  = "mist_blue"
	AppearancePresetGraphite  = "graphite"
)

func clampFontScale(scale float32) float32 {
	if scale <= 0 {
		return fontScaleStandard
	}
	if scale < fontScaleMin {
		return fontScaleMin
	}
	if scale > fontScaleMax {
		return fontScaleMax
	}
	return scale
}

func isValidAppearancePreset(preset string) bool {
	switch preset {
	case AppearancePresetWarmPaper, AppearancePresetSage, AppearancePresetMistBlue, AppearancePresetGraphite:
		return true
	}
	return false
}

func parseHexColor(raw string) (ui.Color, string, error) {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "#") {
		s = "#" + s
	}
	if len(s) != 7 {
		return ui.Transparent, "", fmt.Errorf("颜色必须为 #RRGGBB 格式")
	}
	for _, r := range s[1:] {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return ui.Transparent, "", fmt.Errorf("颜色包含非法十六进制字符")
		}
	}
	norm := strings.ToUpper(s)
	return ui.Hex(norm), norm, nil
}

const (
	// preferencesVersion 是 preferences.json 的当前结构版本号。
	preferencesVersion = 1
	// accountBioMaxRunes 是本地账户个人简介的最大字符数。
	accountBioMaxRunes = 200
	// notchHoverDelayMinMs / MaxMs / DefaultMs 约束顶部快捷栏悬停展开延迟（毫秒）。
	notchHoverDelayMinMs     = 0
	notchHoverDelayMaxMs     = 800
	notchHoverDelayDefaultMs = 200
	// fontScaleMin / Max / Default 约束全局主界面字号缩放范围（基准 13px，支持 10px~18px）。
	fontSizeBasePx    float32 = 13
	fontSizeMinPx             = 10
	fontSizeMaxPx             = 18
	fontScaleMin      float32 = 10.0 / 13.0
	fontScaleMax      float32 = 18.0 / 13.0
	fontScaleCompact  float32 = 0.9
	fontScaleStandard float32 = 1.0
	fontScaleRoomy    float32 = 1.1
)

// prefsDebounceDelay 是外观、账户与快捷栏偏好自动落盘的去抖时长；单测可按需覆写。
var prefsDebounceDelay = 300 * time.Millisecond

// SmartViewPreset 保存用户自定义的查询预设（落盘在 preferences.json，绝不回流 internal/core）。
type SmartViewPreset struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Query      string          `json:"query,omitempty"`
	KindGroup  model.KindGroup `json:"kind_group,omitempty"`
	Exts       []string        `json:"exts,omitempty"`
	Tags       []string        `json:"tags,omitempty"`
	AssetsOnly bool            `json:"assets_only,omitempty"`
	MountUID   string          `json:"mount_uid,omitempty"`
}

// UIPreferences 是落盘到 os.UserConfigDir()/assetry/preferences.json 的纯界面偏好。
// 绝不写入资产库目录，也不回流到 internal/core。
type UIPreferences struct {
	Version                int               `json:"version"`
	Account                AccountProfile    `json:"account"`
	Appearance             AppearancePrefs   `json:"appearance"`
	Notch                  NotchPrefs        `json:"notch"`
	SmartViews             []SmartViewPreset `json:"smart_views,omitempty"`
	LastWorkspaceParentDir string            `json:"last_workspace_parent_dir,omitempty"`
	ExperimentalVueShell   bool              `json:"experimental_vue_shell,omitempty"`
}

// AccountProfile 保存纯本地展示的账户档案（不做云端登录与同步）。
type AccountProfile struct {
	DisplayName string `json:"display_name"`
	Initials    string `json:"initials"`
	AvatarTone  string `json:"avatar_tone"`
	Email       string `json:"email"`
	Role        string `json:"role"`
	Bio         string `json:"bio"`
}

// AppearancePrefs 保存动态外观主题、自定义颜色、字体与全局字号缩放偏好。
type AppearancePrefs struct {
	Preset     string  `json:"preset"`
	PrimaryHex string  `json:"primary_hex"`
	SurfaceHex string  `json:"surface_hex"`
	FontFamily string  `json:"font_family"`
	FontScale  float32 `json:"font_scale"`
}

// NotchPrefs 保存顶部刘海快捷栏的显隐、悬停与模块开关偏好。
type NotchPrefs struct {
	Enabled             bool   `json:"enabled"`
	HoverExpand         bool   `json:"hover_expand"`
	HoverDelayMs        int    `json:"hover_delay_ms"`
	ShowRecentShelf     bool   `json:"show_recent_shelf"`
	ShowQuickText       bool   `json:"show_quick_text"`
	ShowOrganizeHint    bool   `json:"show_organize_hint"`
	Style               string `json:"style"`
	DefaultDropMountUID string `json:"default_drop_mount_uid,omitempty"`
}

// avatarTonePreset 定义本地账户圆形头像的可选配色。
type avatarTonePreset struct {
	Key   string
	Label string
	Hex   string
}

var avatarTonePresets = []avatarTonePreset{
	{Key: "terracotta", Label: "暖陶土", Hex: "#C66142"},
	{Key: "sage", Label: "鼠尾草", Hex: "#4D7C5D"},
	{Key: "mist", Label: "雾海蓝", Hex: "#3B6FA0"},
	{Key: "amber", Label: "焦糖琥珀", Hex: "#B87A2A"},
	{Key: "plum", Label: "暖梅紫", Hex: "#7D527B"},
	{Key: "slate", Label: "石墨灰", Hex: "#4A525A"},
}

// notchStyleOption 描述顶部刘海快捷栏的可选视觉样式（预留后续扩展）。
type notchStyleOption struct {
	Key        string
	Title      string
	Subtitle   string
	Available  bool
	ComingSoon bool
}

var notchStyleOptions = []notchStyleOption{
	{
		Key:       "classic",
		Title:     "暖炭经典",
		Subtitle:  "贴顶外翻耳翼 + 深暖炭黑画布，高对比零打扰",
		Available: true,
	},
	{
		Key:        "frosted",
		Title:      "磨砂轻透",
		Subtitle:   "跟随桌面壁纸通透毛玻璃质感",
		Available:  false,
		ComingSoon: true,
	},
	{
		Key:        "compact",
		Title:      "极简微条",
		Subtitle:   "压缩高度的纯快捷入口窄条",
		Available:  false,
		ComingSoon: true,
	},
}

// defaultAccountDisplayName 优先读取当前系统用户姓名，退回用户名，最终兜底「本地用户」。
func defaultAccountDisplayName() string {
	if u, err := user.Current(); err == nil && u != nil {
		if name := strings.TrimSpace(u.Name); name != "" {
			return name
		}
		if uname := strings.TrimSpace(u.Username); uname != "" {
			return uname
		}
	}
	return "本地用户"
}

// DefaultAccountProfile 返回默认本地账户档案。
func DefaultAccountProfile() AccountProfile {
	return AccountProfile{
		DisplayName: defaultAccountDisplayName(),
		AvatarTone:  avatarTonePresets[0].Key,
	}
}

// DefaultAppearancePrefs 返回默认暖纸白外观偏好。
func DefaultAppearancePrefs() AppearancePrefs {
	return AppearancePrefs{
		Preset:    AppearancePresetWarmPaper,
		FontScale: fontScaleStandard,
	}
}

// DefaultNotchPrefs 返回默认顶部快捷栏偏好（全部核心体验默认开启）。
func DefaultNotchPrefs() NotchPrefs {
	return NotchPrefs{
		Enabled:          true,
		HoverExpand:      true,
		HoverDelayMs:     notchHoverDelayDefaultMs,
		ShowRecentShelf:  true,
		ShowQuickText:    true,
		ShowOrganizeHint: true,
		Style:            "classic",
	}
}

// DefaultPreferences 返回完整的默认界面偏好配置。
func DefaultPreferences() UIPreferences {
	return UIPreferences{
		Version:    preferencesVersion,
		Account:    DefaultAccountProfile(),
		Appearance: DefaultAppearancePrefs(),
		Notch:      DefaultNotchPrefs(),
	}
}

// DefaultPreferencesPath 返回 os.UserConfigDir()/assetry/preferences.json。
func DefaultPreferencesPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("读取用户配置目录失败: %w", err)
	}
	return filepath.Join(dir, "assetry", "preferences.json"), nil
}

// normalizePreferences 规范化并修补缺省字段与合法边界。
func normalizePreferences(p UIPreferences) UIPreferences {
	if p.Version <= 0 {
		p.Version = preferencesVersion
	}
	// 账户档案规范化
	p.Account.DisplayName = strings.TrimSpace(p.Account.DisplayName)
	if p.Account.DisplayName == "" {
		p.Account.DisplayName = defaultAccountDisplayName()
	}
	p.Account.Initials = truncateRunes(strings.TrimSpace(p.Account.Initials), 2)
	p.Account.Email = strings.TrimSpace(p.Account.Email)
	p.Account.Role = strings.TrimSpace(p.Account.Role)
	p.Account.Bio = truncateRunes(strings.TrimSpace(p.Account.Bio), accountBioMaxRunes)
	if !isValidAvatarTone(p.Account.AvatarTone) {
		p.Account.AvatarTone = avatarTonePresets[0].Key
	}

	// 外观偏好规范化
	if !isValidAppearancePreset(p.Appearance.Preset) {
		p.Appearance.Preset = AppearancePresetWarmPaper
	}
	p.Appearance.PrimaryHex = strings.TrimSpace(p.Appearance.PrimaryHex)
	if p.Appearance.PrimaryHex != "" {
		if _, norm, err := parseHexColor(p.Appearance.PrimaryHex); err == nil {
			p.Appearance.PrimaryHex = norm
		} else {
			p.Appearance.PrimaryHex = ""
		}
	}
	p.Appearance.SurfaceHex = strings.TrimSpace(p.Appearance.SurfaceHex)
	if p.Appearance.SurfaceHex != "" {
		if _, norm, err := parseHexColor(p.Appearance.SurfaceHex); err == nil {
			p.Appearance.SurfaceHex = norm
		} else {
			p.Appearance.SurfaceHex = ""
		}
	}
	p.Appearance.FontFamily = strings.TrimSpace(p.Appearance.FontFamily)
	p.Appearance.FontScale = clampFontScale(p.Appearance.FontScale)

	// 快捷栏偏好规范化
	if p.Notch.HoverDelayMs < notchHoverDelayMinMs {
		p.Notch.HoverDelayMs = notchHoverDelayMinMs
	}
	if p.Notch.HoverDelayMs > notchHoverDelayMaxMs {
		p.Notch.HoverDelayMs = notchHoverDelayMaxMs
	}
	if strings.TrimSpace(p.Notch.Style) != "classic" {
		p.Notch.Style = "classic"
	}

	// 智能视图规范化并深拷贝切片，杜绝后台写盘与主线程读写产生数据竞争
	p.SmartViews = normalizeSmartViews(p.SmartViews)
	p.LastWorkspaceParentDir = strings.TrimSpace(p.LastWorkspaceParentDir)
	return p
}

func normalizeSmartViews(in []SmartViewPreset) []SmartViewPreset {
	if len(in) == 0 {
		return nil
	}
	out := make([]SmartViewPreset, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, sv := range in {
		id := strings.TrimSpace(sv.ID)
		name := strings.TrimSpace(sv.Name)
		if id == "" || name == "" || seen[id] {
			continue
		}
		seen[id] = true
		clean := SmartViewPreset{
			ID:         id,
			Name:       truncateRunes(name, 48),
			Query:      strings.TrimSpace(sv.Query),
			KindGroup:  sv.KindGroup,
			AssetsOnly: sv.AssetsOnly,
			MountUID:   strings.TrimSpace(sv.MountUID),
		}
		if len(sv.Exts) > 0 {
			seenExt := make(map[string]bool, len(sv.Exts))
			for _, ext := range sv.Exts {
				norm := model.NormalizeExt(ext)
				if norm != "" && !seenExt[norm] {
					seenExt[norm] = true
					clean.Exts = append(clean.Exts, norm)
				}
			}
		}
		if len(sv.Tags) > 0 {
			seenTag := make(map[string]bool, len(sv.Tags))
			for _, tag := range sv.Tags {
				t := strings.TrimSpace(tag)
				if t != "" && !seenTag[t] {
					seenTag[t] = true
					clean.Tags = append(clean.Tags, t)
				}
			}
		}
		out = append(out, clean)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// LoadPreferences 读取界面偏好文件：
//   - 文件不存在或为空：返回默认值与 nil；
//   - JSON 损坏：保留原文件绝不改写，返回默认值与明确错误；
//   - 缺失字段自动以默认偏好补全。
func LoadPreferences(path string) (UIPreferences, error) {
	data, exists, err := appconfig.ReadConfigFile(path)
	if err != nil {
		return DefaultPreferences(), err
	}
	if !exists || len(strings.TrimSpace(string(data))) == 0 {
		return DefaultPreferences(), nil
	}
	// 先铺底默认值再反序列化，保证缺失的 bool 字段（如 notch.enabled）保留 true 默认值。
	prefs := DefaultPreferences()
	if err := json.Unmarshal(data, &prefs); err != nil {
		return DefaultPreferences(), fmt.Errorf("界面偏好文件损坏（已保留原文件，首次重新保存前将自动备份）: %w", err)
	}
	return normalizePreferences(prefs), nil
}

// SavePreferences 以 0600 权限原子保存界面偏好文件。
func SavePreferences(path string, prefs UIPreferences) error {
	prefs = normalizePreferences(prefs)
	prefs.Version = preferencesVersion
	data, err := json.MarshalIndent(prefs, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化界面偏好失败: %w", err)
	}
	return appconfig.WriteConfigFileAtomic(path, data)
}

func isValidAvatarTone(key string) bool {
	for _, preset := range avatarTonePresets {
		if preset.Key == key {
			return true
		}
	}
	return false
}

func accountAvatarColor(tone string) ui.Color {
	for _, preset := range avatarTonePresets {
		if preset.Key == tone {
			return ui.Hex(preset.Hex)
		}
	}
	return ui.Hex(avatarTonePresets[0].Hex)
}

// accountDisplayInitials 返回头像圆内展示的 1~2 个首字：优先 Initials，否则取 DisplayName 首字。
func accountDisplayInitials(p AccountProfile) string {
	if s := strings.TrimSpace(p.Initials); s != "" {
		return strings.ToUpper(truncateRunes(s, 2))
	}
	name := strings.TrimSpace(p.DisplayName)
	if name == "" {
		return "本"
	}
	r, _ := utf8.DecodeRuneInString(name)
	if r == utf8.RuneError {
		return "本"
	}
	return strings.ToUpper(string(r))
}

// accountSubtitle 返回侧栏卡片与菜单头部展示的副标题（优先身份/角色，次选本地邮箱，兜底「本地账户」）。
func accountSubtitle(p AccountProfile) string {
	if role := strings.TrimSpace(p.Role); role != "" {
		return role
	}
	if email := strings.TrimSpace(p.Email); email != "" {
		return email
	}
	return "本地账户"
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}

// --- AppController 偏好加载、去抖保存与退出同步刷盘 ---

// ensurePrefs 确保单测直接构造 AppController 时也能拿到完整有效的默认偏好，且绝不隐式写宿主机目录。
func (a *AppController) ensurePrefs() {
	if !a.prefsInitialized {
		a.prefs = DefaultPreferences()
		a.prefsInitialized = true
	}
}

// setPreferencesPath 显式注入偏好文件路径（测试使用临时目录；未设置时绝不隐式写宿主机真实配置目录）。
func (a *AppController) setPreferencesPath(path string) {
	a.prefsMu.Lock()
	a.prefsPath = strings.TrimSpace(path)
	a.prefsMu.Unlock()
}

// loadPreferencesFromPath 从已注入的 prefsPath 读取偏好并应用外观；损坏时保留原文件并记录告警文案。
func (a *AppController) loadPreferencesFromPath() error {
	a.ensurePrefs()
	a.prefsMu.Lock()
	path := a.prefsPath
	a.prefsMu.Unlock()
	if path == "" {
		return nil
	}
	prefs, err := LoadPreferences(path)
	a.prefs = prefs
	a.prefsInitialized = true
	a.prefsMu.Lock()
	if err != nil {
		a.prefsLoadErr = err.Error()
		a.prefsNeedsCorruptBackup = true
	} else {
		a.prefsLoadErr = ""
		a.prefsNeedsCorruptBackup = false
	}
	a.prefsMu.Unlock()
	return err
}

func (a *AppController) preferencesToFacadeDTO() facade.PreferencesDTO {
	a.ensurePrefs()
	p := normalizePreferences(a.prefs)
	fontSizePx := int(p.Appearance.FontScale*fontSizeBasePx + 0.5)
	if fontSizePx < fontSizeMinPx {
		fontSizePx = fontSizeMinPx
	}
	if fontSizePx > fontSizeMaxPx {
		fontSizePx = fontSizeMaxPx
	}
	return facade.PreferencesDTO{
		DisplayName:         p.Account.DisplayName,
		Initials:            p.Account.Initials,
		AvatarTone:          p.Account.AvatarTone,
		Email:               p.Account.Email,
		Role:                p.Account.Role,
		Bio:                 p.Account.Bio,
		ThemePreset:         p.Appearance.Preset,
		PrimaryHex:          p.Appearance.PrimaryHex,
		SurfaceHex:          p.Appearance.SurfaceHex,
		FontFamily:          p.Appearance.FontFamily,
		FontSizePx:          fontSizePx,
		FontScale:           p.Appearance.FontScale,
		NotchEnabled:        p.Notch.Enabled,
		NotchHoverExpand:    p.Notch.HoverExpand,
		NotchHoverDelayMs:   p.Notch.HoverDelayMs,
		NotchShowRecent:     p.Notch.ShowRecentShelf,
		NotchShowQuickText:  p.Notch.ShowQuickText,
		NotchShowOrganize:   p.Notch.ShowOrganizeHint,
		DefaultDropMountUID: p.Notch.DefaultDropMountUID,
		LastWorkspaceDir:    p.LastWorkspaceParentDir,
		AppVersion:          core.AppVersion,
	}
}

func (a *AppController) applyFacadePreferencesDTO(dto facade.PreferencesDTO) facade.PreferencesDTO {
	a.ensurePrefs()
	p := a.prefs
	p.Account.DisplayName = dto.DisplayName
	p.Account.Initials = dto.Initials
	p.Account.AvatarTone = dto.AvatarTone
	p.Account.Email = dto.Email
	p.Account.Role = dto.Role
	p.Account.Bio = dto.Bio
	if dto.ThemePreset != "" {
		p.Appearance.Preset = dto.ThemePreset
	}
	p.Appearance.PrimaryHex = dto.PrimaryHex
	p.Appearance.SurfaceHex = dto.SurfaceHex
	p.Appearance.FontFamily = dto.FontFamily
	if dto.FontSizePx >= fontSizeMinPx && dto.FontSizePx <= fontSizeMaxPx {
		p.Appearance.FontScale = float32(dto.FontSizePx) / fontSizeBasePx
	} else if dto.FontScale > 0 {
		p.Appearance.FontScale = dto.FontScale
	}
	p.Notch.Enabled = dto.NotchEnabled
	p.Notch.HoverExpand = dto.NotchHoverExpand
	p.Notch.HoverDelayMs = dto.NotchHoverDelayMs
	p.Notch.ShowRecentShelf = dto.NotchShowRecent
	p.Notch.ShowQuickText = dto.NotchShowQuickText
	p.Notch.ShowOrganizeHint = dto.NotchShowOrganize
	p.Notch.DefaultDropMountUID = dto.DefaultDropMountUID
	if strings.TrimSpace(dto.LastWorkspaceDir) != "" {
		p.LastWorkspaceParentDir = dto.LastWorkspaceDir
	}
	a.prefs = normalizePreferences(p)
	a.schedulePreferencesSave()
	a.syncNotchVisibilityFromPrefs()
	a.invalidateNotch()
	return a.preferencesToFacadeDTO()
}

// preferencesLoadError 线程安全读取偏好加载错误文案，供设置窗展示损坏提示。
func (a *AppController) preferencesLoadError() string {
	a.prefsMu.Lock()
	defer a.prefsMu.Unlock()
	return a.prefsLoadErr
}

// schedulePreferencesSave 启动或重置 300ms 去抖落盘定时器；未配置路径时只标脏不触碰磁盘。
// 主线程在排期当下抓取只读规范化快照交由后台落盘，后台协程绝不读写 a.prefs，
// 既消除数据竞争，也避免用户正在编辑（如末尾空格或清空重输）时输入框内容被覆盖。
func (a *AppController) schedulePreferencesSave() {
	a.ensurePrefs()
	snapshot := normalizePreferences(a.prefs)

	a.prefsMu.Lock()
	a.prefsDirty = true
	a.prefsSaveGen++
	gen := a.prefsSaveGen
	a.prefsPendingSnapshot = snapshot
	path := strings.TrimSpace(a.prefsPath)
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

// writePreferencesSnapshot 把已抓取的只读快照原子写盘（全程不触碰主线程正在编辑的 a.prefs）。
func (a *AppController) writePreferencesSnapshot(snapshot UIPreferences, gen uint64) error {
	a.prefsMu.Lock()
	defer a.prefsMu.Unlock()

	if gen != 0 && gen != a.prefsSaveGen {
		return nil
	}
	path := strings.TrimSpace(a.prefsPath)
	if path == "" {
		return nil
	}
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
	a.prefsNeedsCorruptBackup = false
	a.prefsLoadErr = ""
	return nil
}

// savePreferencesNow 在主线程立即取快照并原子保存偏好（绝不覆盖正在编辑的 a.prefs）。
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

// flushPreferences 在应用退出（OnBeforeQuit）时同步刷盘，避免最后 300ms 内的修改丢失。
func (a *AppController) flushPreferences() {
	a.prefsMu.Lock()
	a.prefsQuitting = true
	if a.prefsSaveTimer != nil {
		a.prefsSaveTimer.Stop()
		a.prefsSaveTimer = nil
	}
	dirty := a.prefsDirty
	hasPath := strings.TrimSpace(a.prefsPath) != ""
	a.prefsMu.Unlock()

	if !dirty || !hasPath {
		return
	}
	if err := a.savePreferencesNow(); err != nil {
		log.Printf("assetry/prefs: 退出前同步保存偏好失败: %v", err)
	}
}
