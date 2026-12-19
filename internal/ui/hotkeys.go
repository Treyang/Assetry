package appui

import (
	"errors"
	"fmt"
	"log"
	"strings"

	"assetry/internal/facade"
	"github.com/egoist/mygo"
)

// 023：全局快捷键与 macOS 开机登录项管理（纯 UI/系统壳层，零核心依赖、零 SQLite 改动）。

const (
	HotkeyActionQuickSearch = "quick_search"
	HotkeyActionQuickNote   = "quick_note"
	HotkeyActionToggleNotch = "toggle_notch"

	DefaultHotkeyQuickSearch = "CmdOrCtrl+Shift+K"
	DefaultHotkeyQuickNote   = "CmdOrCtrl+Shift+N"
	DefaultHotkeyToggleNotch = "CmdOrCtrl+Shift+L"
)

// HotkeyBinding 持久化单条全局快捷键偏好（落盘 preferences.json）。
type HotkeyBinding struct {
	Enabled     bool   `json:"enabled"`
	Accelerator string `json:"accelerator"`
}

// HotkeysPrefs 持久化三项高频全局快捷键偏好。
type HotkeysPrefs struct {
	QuickSearch HotkeyBinding `json:"quick_search"`
	QuickNote   HotkeyBinding `json:"quick_note"`
	ToggleNotch HotkeyBinding `json:"toggle_notch"`
}

// DefaultHotkeysPrefs 返回 023 拍板默认快捷键（⌘⇧K 快搜 / ⌘⇧N 快记 / ⌘⇧L 顶部挂线）。
func DefaultHotkeysPrefs() HotkeysPrefs {
	return HotkeysPrefs{
		QuickSearch: HotkeyBinding{Enabled: true, Accelerator: DefaultHotkeyQuickSearch},
		QuickNote:   HotkeyBinding{Enabled: true, Accelerator: DefaultHotkeyQuickNote},
		ToggleNotch: HotkeyBinding{Enabled: true, Accelerator: DefaultHotkeyToggleNotch},
	}
}

type hotkeyRegistrar interface {
	Register(acc string, fn func()) error
	Unregister(acc string)
	UnregisterAll()
}

type mygoHotkeyRegistrar struct{}

func (mygoHotkeyRegistrar) Register(acc string, fn func()) error {
	return mygo.GlobalShortcut.Register(acc, fn)
}
func (mygoHotkeyRegistrar) Unregister(acc string) { mygo.GlobalShortcut.Unregister(acc) }
func (mygoHotkeyRegistrar) UnregisterAll()        { mygo.GlobalShortcut.UnregisterAll() }

type loginItemBackend interface {
	IsPackaged() bool
	OpenAtLogin() bool
	SetOpenAtLogin(open bool) error
	WasOpenedAtLogin() bool
}

type mygoLoginItemBackend struct{}

func (mygoLoginItemBackend) IsPackaged() bool               { return mygo.App.IsPackaged() }
func (mygoLoginItemBackend) OpenAtLogin() bool              { return mygo.App.OpenAtLogin() }
func (mygoLoginItemBackend) SetOpenAtLogin(open bool) error { return mygo.App.SetOpenAtLogin(open) }
func (mygoLoginItemBackend) WasOpenedAtLogin() bool         { return mygo.App.WasOpenedAtLogin() }

var validHotkeyKeys = map[string]string{
	"space": "Space", "tab": "Tab", "enter": "Enter", "return": "Enter",
	"escape": "Escape", "esc": "Escape", "backspace": "Backspace", "delete": "Delete",
	"up": "Up", "down": "Down", "left": "Left", "right": "Right",
	"home": "Home", "end": "End", "pageup": "PageUp", "pagedown": "PageDown",
	"minus": "-", "-": "-", "equal": "=", "=": "=", "plus": "=",
	"[": "[", "]": "]", "\\": "\\", ";": ";", "'": "'", ",": ",", ".": ".", "/": "/", "`": "`",
}

// NormalizeAccelerator 规范化并校验全局快捷键（必须含 CmdOrCtrl/Ctrl/Alt 之一 + 合法主键，防止仅 Shift+字母劫持正常打字）。
func NormalizeAccelerator(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("快捷键不能为空")
	}
	parts := strings.Split(trimmed, "+")
	var hasCmd, hasCtrl, hasAlt, hasShift bool
	var key string
	for _, p := range parts {
		token := strings.TrimSpace(p)
		if token == "" {
			return "", fmt.Errorf("快捷键格式无效：%q", raw)
		}
		lower := strings.ToLower(token)
		switch lower {
		case "cmdorctrl", "commandorcontrol", "cmd", "command", "meta", "super":
			hasCmd = true
		case "ctrl", "control":
			hasCtrl = true
		case "alt", "option", "opt":
			hasAlt = true
		case "shift":
			hasShift = true
		default:
			if key != "" {
				return "", fmt.Errorf("快捷键只能包含一个主键：%q", raw)
			}
			normKey, ok := normalizeHotkeyKey(token)
			if !ok {
				return "", fmt.Errorf("不支持的快捷键按键：%q", token)
			}
			key = normKey
		}
	}
	if key == "" {
		return "", fmt.Errorf("快捷键缺少主键：%q", raw)
	}
	if !hasCmd && !hasCtrl && !hasAlt {
		return "", errors.New("全局快捷键至少需包含 ⌘ / ⌃ / ⌥ 修饰键之一，避免影响正常输入")
	}
	mods := make([]string, 0, 5)
	if hasCmd {
		mods = append(mods, "CmdOrCtrl")
	}
	if hasCtrl {
		mods = append(mods, "Ctrl")
	}
	if hasAlt {
		mods = append(mods, "Alt")
	}
	if hasShift {
		mods = append(mods, "Shift")
	}
	mods = append(mods, key)
	return strings.Join(mods, "+"), nil
}

func normalizeHotkeyKey(token string) (string, bool) {
	if len(token) == 1 {
		ch := token[0]
		if ch >= 'a' && ch <= 'z' {
			return string(ch - 'a' + 'A'), true
		}
		if (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') {
			return token, true
		}
	}
	lower := strings.ToLower(token)
	if mapped, ok := validHotkeyKeys[lower]; ok {
		return mapped, true
	}
	if strings.HasPrefix(lower, "f") && len(lower) >= 2 && len(lower) <= 3 {
		num := 0
		validDigits := true
		for i := 1; i < len(lower); i++ {
			if lower[i] < '0' || lower[i] > '9' {
				validDigits = false
				break
			}
			num = num*10 + int(lower[i]-'0')
		}
		if validDigits && num >= 1 && num <= 20 {
			return fmt.Sprintf("F%d", num), true
		}
	}
	return "", false
}

// normalizeHotkeysPrefs 宽容归一化落盘偏好（坏键自动回落默认键，保留 Enabled 开关状态）。
func normalizeHotkeysPrefs(in HotkeysPrefs) HotkeysPrefs {
	def := DefaultHotkeysPrefs()
	normBinding := func(b HotkeyBinding, fallback string) HotkeyBinding {
		acc, err := NormalizeAccelerator(b.Accelerator)
		if err != nil {
			acc = fallback
		}
		return HotkeyBinding{Enabled: b.Enabled, Accelerator: acc}
	}
	return HotkeysPrefs{
		QuickSearch: normBinding(in.QuickSearch, def.QuickSearch.Accelerator),
		QuickNote:   normBinding(in.QuickNote, def.QuickNote.Accelerator),
		ToggleNotch: normBinding(in.ToggleNotch, def.ToggleNotch.Accelerator),
	}
}

// validateHotkeysPrefsStrict 保存前严格校验：已启用快捷键必须合法且彼此不冲突。
func validateHotkeysPrefsStrict(in HotkeysPrefs) (HotkeysPrefs, error) {
	def := DefaultHotkeysPrefs()
	type item struct {
		label    string
		binding  HotkeyBinding
		fallback string
		out      *HotkeyBinding
	}
	var out HotkeysPrefs
	items := []item{
		{label: "迷你快搜", binding: in.QuickSearch, fallback: def.QuickSearch.Accelerator, out: &out.QuickSearch},
		{label: "快速记录", binding: in.QuickNote, fallback: def.QuickNote.Accelerator, out: &out.QuickNote},
		{label: "展开 / 收起顶部挂线", binding: in.ToggleNotch, fallback: def.ToggleNotch.Accelerator, out: &out.ToggleNotch},
	}
	used := make(map[string]string, 3)
	for _, it := range items {
		raw := strings.TrimSpace(it.binding.Accelerator)
		if raw == "" && !it.binding.Enabled {
			*it.out = HotkeyBinding{Enabled: false, Accelerator: it.fallback}
			continue
		}
		acc, err := NormalizeAccelerator(raw)
		if err != nil {
			if !it.binding.Enabled {
				*it.out = HotkeyBinding{Enabled: false, Accelerator: it.fallback}
				continue
			}
			return HotkeysPrefs{}, fmt.Errorf("「%s」%v", it.label, err)
		}
		if it.binding.Enabled {
			if prev, exists := used[acc]; exists {
				return HotkeysPrefs{}, fmt.Errorf("快捷键 %s 同时绑定了「%s」与「%s」，请更换其中一个", acc, prev, it.label)
			}
			used[acc] = it.label
		}
		*it.out = HotkeyBinding{Enabled: it.binding.Enabled, Accelerator: acc}
	}
	return out, nil
}

func hotkeysToFacadeDTO(h HotkeysPrefs) *facade.HotkeysPrefsDTO {
	h = normalizeHotkeysPrefs(h)
	return &facade.HotkeysPrefsDTO{
		QuickSearch: facade.HotkeyBindingDTO{Enabled: h.QuickSearch.Enabled, Accelerator: h.QuickSearch.Accelerator},
		QuickNote:   facade.HotkeyBindingDTO{Enabled: h.QuickNote.Enabled, Accelerator: h.QuickNote.Accelerator},
		ToggleNotch: facade.HotkeyBindingDTO{Enabled: h.ToggleNotch.Enabled, Accelerator: h.ToggleNotch.Accelerator},
	}
}

func hotkeysFromFacadeDTO(dto *facade.HotkeysPrefsDTO) HotkeysPrefs {
	if dto == nil {
		return DefaultHotkeysPrefs()
	}
	return HotkeysPrefs{
		QuickSearch: HotkeyBinding{Enabled: dto.QuickSearch.Enabled, Accelerator: dto.QuickSearch.Accelerator},
		QuickNote:   HotkeyBinding{Enabled: dto.QuickNote.Enabled, Accelerator: dto.QuickNote.Accelerator},
		ToggleNotch: HotkeyBinding{Enabled: dto.ToggleNotch.Enabled, Accelerator: dto.ToggleNotch.Accelerator},
	}
}

func (a *AppController) hotkeyBackend() hotkeyRegistrar {
	if a.hotkeyRegistrarOverride != nil {
		return a.hotkeyRegistrarOverride
	}
	if !a.hotkeysWiringEnabled {
		return nil
	}
	return mygoHotkeyRegistrar{}
}

func (a *AppController) loginBackend() loginItemBackend {
	if a.loginItemOverride != nil {
		return a.loginItemOverride
	}
	if !a.hotkeysWiringEnabled {
		return nil
	}
	return mygoLoginItemBackend{}
}

// syncGlobalHotkeysFromPrefs 按当前偏好增量重建全局快捷键注册表，并记录逐项真实注册状态。
func (a *AppController) syncGlobalHotkeysFromPrefs() {
	a.ensurePrefs()
	h := normalizeHotkeysPrefs(a.prefs.Hotkeys)
	reg := a.hotkeyBackend()

	a.hotkeyMu.Lock()
	prev := append([]string(nil), a.registeredHotkeys...)
	a.registeredHotkeys = nil
	a.hotkeyMu.Unlock()

	if reg != nil {
		for _, acc := range prev {
			reg.Unregister(acc)
		}
	}

	type spec struct {
		action  string
		label   string
		binding HotkeyBinding
	}
	specs := []spec{
		{action: HotkeyActionQuickSearch, label: "迷你快搜", binding: h.QuickSearch},
		{action: HotkeyActionQuickNote, label: "快速记录", binding: h.QuickNote},
		{action: HotkeyActionToggleNotch, label: "展开 / 收起顶部挂线", binding: h.ToggleNotch},
	}
	statuses := make([]facade.HotkeyActionStatusDTO, 0, len(specs))
	registered := make([]string, 0, len(specs))
	for _, sp := range specs {
		st := facade.HotkeyActionStatusDTO{
			Action:      sp.action,
			Label:       sp.label,
			Accelerator: sp.binding.Accelerator,
			Enabled:     sp.binding.Enabled,
		}
		if sp.binding.Enabled && reg != nil {
			act := sp.action
			if err := reg.Register(sp.binding.Accelerator, func() {
				a.triggerGlobalHotkeyAction(act)
			}); err != nil {
				st.ErrorText = fmt.Sprintf("注册失败（可能被其他应用占用）：%v", err)
				log.Printf("assetry/hotkeys: 注册 %s (%s) 失败: %v", sp.action, sp.binding.Accelerator, err)
			} else {
				st.Registered = true
				registered = append(registered, sp.binding.Accelerator)
			}
		}
		statuses = append(statuses, st)
	}

	a.hotkeyMu.Lock()
	a.registeredHotkeys = registered
	a.hotkeyStatuses = statuses
	a.hotkeyMu.Unlock()
}

func (a *AppController) unregisterAllGlobalHotkeys() {
	reg := a.hotkeyBackend()
	a.hotkeyMu.Lock()
	a.registeredHotkeys = nil
	a.hotkeyMu.Unlock()
	if reg != nil {
		reg.UnregisterAll()
	}
}

// triggerGlobalHotkeyAction 在主线程执行全局快捷键对应动作（可经测试钩子断言）。
func (a *AppController) triggerGlobalHotkeyAction(action string) {
	if a.quittingAtomic.Load() {
		return
	}
	if a.hotkeyTriggerOverride != nil {
		a.hotkeyTriggerOverride(action)
		return
	}
	switch action {
	case HotkeyActionQuickSearch:
		a.openTrustedMiniFromHotkey("search", BuiltinEntrySearch)
	case HotkeyActionQuickNote:
		a.openTrustedMiniFromHotkey("quicknote", BuiltinEntryQuickNote)
	case HotkeyActionToggleNotch:
		a.ensurePrefs()
		if !a.prefs.Notch.Enabled {
			return
		}
		a.toggleNotchPreview()
	}
}

func (a *AppController) openTrustedMiniFromHotkey(entry, descKey string) {
	kind := NotchCollapsed
	if a.view != nil {
		kind = a.view.NotchState.Kind
	}
	nb := a.notchWindowBoundsWithPrefs(kind)
	y := nb.Y
	h := nb.Height
	if kind == NotchCollapsed || !a.lineRevealed {
		// 挂线收起态直接热键呼出迷你浮窗：紧贴菜单栏下沿居中弹出，不悬空留白。
		h = 12
	} else if h < 28 {
		y = 28
		h = 24
	}
	anchor := miniAnchor{X: float32(nb.X), Y: float32(y), W: float32(max(nb.Width, 84)), H: float32(h)}
	a.openTrustedMini(entry, descKey, anchor)
	if a.miniSlotVisible(miniSlotTrusted) {
		a.miniMu.Lock()
		win := a.trustedMiniWin
		a.miniMu.Unlock()
		if win != nil && !win.IsDestroyed() {
			if a.hotkeysWiringEnabled {
				mygo.App.Focus()
			}
			win.Show()
			win.Focus()
		}
	}
}

// handleSecondInstance 在单实例锁拦截到二次启动时于主线程唤醒已有窗口。
func (a *AppController) handleSecondInstance(args []string) {
	if a.quittingAtomic.Load() {
		return
	}
	for _, arg := range args {
		if arg == "--expand-notch" || arg == "-expand-notch" {
			a.ensurePrefs()
			if a.prefs.Notch.Enabled {
				if a.view != nil && a.view.NotchState.Kind == NotchCollapsed {
					a.toggleNotchPreview()
				}
			}
			return
		}
	}
	a.openPrimarySurface()
}

func (a *AppController) facadeGetDesktopIntegrationStatus() facade.DesktopIntegrationStatusDTO {
	a.ensurePrefs()
	a.hotkeyMu.Lock()
	hotkeys := append([]facade.HotkeyActionStatusDTO(nil), a.hotkeyStatuses...)
	a.hotkeyMu.Unlock()
	if len(hotkeys) == 0 {
		h := normalizeHotkeysPrefs(a.prefs.Hotkeys)
		hotkeys = []facade.HotkeyActionStatusDTO{
			{Action: HotkeyActionQuickSearch, Label: "迷你快搜", Accelerator: h.QuickSearch.Accelerator, Enabled: h.QuickSearch.Enabled},
			{Action: HotkeyActionQuickNote, Label: "快速记录", Accelerator: h.QuickNote.Accelerator, Enabled: h.QuickNote.Enabled},
			{Action: HotkeyActionToggleNotch, Label: "展开 / 收起顶部挂线", Accelerator: h.ToggleNotch.Accelerator, Enabled: h.ToggleNotch.Enabled},
		}
	}
	status := facade.DesktopIntegrationStatusDTO{Hotkeys: hotkeys}
	if lb := a.loginBackend(); lb != nil {
		status.Packaged = lb.IsPackaged()
		if status.Packaged {
			status.OpenAtLogin = lb.OpenAtLogin()
		} else {
			status.LoginError = "当前从命令行二进制运行，请从 Assetry.app 启动后再开启开机自动启动"
		}
	} else {
		status.LoginError = "当前运行环境不支持开机登录项管理"
	}
	return status
}

func (a *AppController) facadeSetOpenAtLogin(enabled bool) (facade.DesktopIntegrationStatusDTO, error) {
	lb := a.loginBackend()
	if lb == nil {
		return a.facadeGetDesktopIntegrationStatus(), errors.New("当前运行环境不支持开机登录项管理")
	}
	if !lb.IsPackaged() {
		return a.facadeGetDesktopIntegrationStatus(), errors.New("需从 Assetry.app 启动后才能注册为 macOS 登录项")
	}
	if err := lb.SetOpenAtLogin(enabled); err != nil {
		return a.facadeGetDesktopIntegrationStatus(), fmt.Errorf("更新开机自动启动失败：%w", err)
	}
	return a.facadeGetDesktopIntegrationStatus(), nil
}
