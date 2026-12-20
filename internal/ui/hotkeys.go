package appui

import (
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"

	"assetry/internal/facade"
	"github.com/egoist/mygo"
)

const (
	HotkeyActionQuickSearch, HotkeyActionQuickNote, HotkeyActionToggleNotch    = "quick_search", "quick_note", "toggle_notch"
	DefaultHotkeyQuickSearch, DefaultHotkeyQuickNote, DefaultHotkeyToggleNotch = "CmdOrCtrl+Shift+K", "CmdOrCtrl+Shift+N", "CmdOrCtrl+Shift+L"
)

type HotkeyBinding struct {
	Enabled     bool   `json:"enabled"`
	Accelerator string `json:"accelerator"`
}
type HotkeysPrefs struct {
	QuickSearch HotkeyBinding `json:"quick_search"`
	QuickNote   HotkeyBinding `json:"quick_note"`
	ToggleNotch HotkeyBinding `json:"toggle_notch"`
}
type hotkeyRegistrar interface {
	Register(string, func()) error
	Unregister(string)
	UnregisterAll()
}
type loginItemBackend interface {
	IsPackaged() bool
	OpenAtLogin() bool
	SetOpenAtLogin(bool) error
	WasOpenedAtLogin() bool
}
type mygoHotkeyRegistrar struct{}
type mygoLoginItemBackend struct{}

func (mygoHotkeyRegistrar) Register(acc string, fn func()) error {
	return mygo.GlobalShortcut.Register(acc, fn)
}
func (mygoHotkeyRegistrar) Unregister(acc string)           { mygo.GlobalShortcut.Unregister(acc) }
func (mygoHotkeyRegistrar) UnregisterAll()                  { mygo.GlobalShortcut.UnregisterAll() }
func (mygoLoginItemBackend) IsPackaged() bool               { return mygo.App.IsPackaged() }
func (mygoLoginItemBackend) OpenAtLogin() bool              { return mygo.App.OpenAtLogin() }
func (mygoLoginItemBackend) SetOpenAtLogin(open bool) error { return mygo.App.SetOpenAtLogin(open) }
func (mygoLoginItemBackend) WasOpenedAtLogin() bool         { return mygo.App.WasOpenedAtLogin() }

func DefaultHotkeysPrefs() HotkeysPrefs {
	return HotkeysPrefs{
		QuickSearch: HotkeyBinding{Enabled: true, Accelerator: DefaultHotkeyQuickSearch},
		QuickNote:   HotkeyBinding{Enabled: true, Accelerator: DefaultHotkeyQuickNote},
		ToggleNotch: HotkeyBinding{Enabled: true, Accelerator: DefaultHotkeyToggleNotch},
	}
}

var validHotkeyKeys = map[string]string{
	"space": "Space", "tab": "Tab", "enter": "Enter", "return": "Enter", "escape": "Escape", "esc": "Escape",
	"backspace": "Backspace", "delete": "Delete", "up": "Up", "down": "Down", "left": "Left", "right": "Right",
	"home": "Home", "end": "End", "pageup": "PageUp", "pagedown": "PageDown", "minus": "-", "-": "-", "equal": "=", "=": "=", "plus": "=",
	"[": "[", "]": "]", "\\": "\\", ";": ";", "'": "'", ",": ",", ".": ".", "/": "/", "`": "`",
}

func NormalizeAccelerator(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("快捷键不能为空")
	}
	var hasCmd, hasCtrl, hasAlt, hasShift bool
	var key string
	for _, p := range strings.Split(trimmed, "+") {
		token := strings.TrimSpace(p)
		if token == "" {
			return "", fmt.Errorf("快捷键格式无效：%q", raw)
		}
		switch strings.ToLower(token) {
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
	var mods []string
	when(hasCmd, func() { mods = append(mods, "CmdOrCtrl") })
	when(hasCtrl, func() { mods = append(mods, "Ctrl") })
	when(hasAlt, func() { mods = append(mods, "Alt") })
	when(hasShift, func() { mods = append(mods, "Shift") })
	return strings.Join(append(mods, key), "+"), nil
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
		if num, err := strconv.Atoi(lower[1:]); err == nil && num >= 1 && num <= 20 {
			return fmt.Sprintf("F%d", num), true
		}
	}
	return "", false
}

func normalizeHotkeysPrefs(in HotkeysPrefs) HotkeysPrefs {
	def := DefaultHotkeysPrefs()
	norm := func(b HotkeyBinding, fb string) HotkeyBinding {
		acc, err := NormalizeAccelerator(b.Accelerator)
		return HotkeyBinding{Enabled: b.Enabled, Accelerator: pick(err == nil, acc, fb)}
	}
	return HotkeysPrefs{QuickSearch: norm(in.QuickSearch, def.QuickSearch.Accelerator), QuickNote: norm(in.QuickNote, def.QuickNote.Accelerator), ToggleNotch: norm(in.ToggleNotch, def.ToggleNotch.Accelerator)}
}

func validateHotkeysPrefsStrict(in HotkeysPrefs) (HotkeysPrefs, error) {
	def := DefaultHotkeysPrefs()
	var out HotkeysPrefs
	used := make(map[string]string, 3)
	for _, it := range []struct {
		label, fb string
		b         HotkeyBinding
		dst       *HotkeyBinding
	}{
		{"迷你快搜", def.QuickSearch.Accelerator, in.QuickSearch, &out.QuickSearch},
		{"快速记录", def.QuickNote.Accelerator, in.QuickNote, &out.QuickNote},
		{"展开 / 收起顶部挂线", def.ToggleNotch.Accelerator, in.ToggleNotch, &out.ToggleNotch},
	} {
		raw := strings.TrimSpace(it.b.Accelerator)
		acc, err := NormalizeAccelerator(raw)
		if raw == "" && !it.b.Enabled || (err != nil && !it.b.Enabled) {
			*it.dst = HotkeyBinding{Enabled: false, Accelerator: it.fb}
			continue
		}
		if err != nil {
			return HotkeysPrefs{}, fmt.Errorf("「%s」%v", it.label, err)
		}
		if it.b.Enabled {
			if prev, exists := used[acc]; exists {
				return HotkeysPrefs{}, fmt.Errorf("快捷键 %s 同时绑定了「%s」与「%s」，请更换其中一个", acc, prev, it.label)
			}
			used[acc] = it.label
		}
		*it.dst = HotkeyBinding{Enabled: it.b.Enabled, Accelerator: acc}
	}
	return out, nil
}

func hotkeysToFacadeDTO(h HotkeysPrefs) *facade.HotkeysPrefsDTO {
	h = normalizeHotkeysPrefs(h)
	return &facade.HotkeysPrefsDTO{QuickSearch: facade.HotkeyBindingDTO{Enabled: h.QuickSearch.Enabled, Accelerator: h.QuickSearch.Accelerator}, QuickNote: facade.HotkeyBindingDTO{Enabled: h.QuickNote.Enabled, Accelerator: h.QuickNote.Accelerator}, ToggleNotch: facade.HotkeyBindingDTO{Enabled: h.ToggleNotch.Enabled, Accelerator: h.ToggleNotch.Accelerator}}
}
func hotkeysFromFacadeDTO(dto *facade.HotkeysPrefsDTO) HotkeysPrefs {
	if dto == nil {
		return DefaultHotkeysPrefs()
	}
	return HotkeysPrefs{QuickSearch: HotkeyBinding{Enabled: dto.QuickSearch.Enabled, Accelerator: dto.QuickSearch.Accelerator}, QuickNote: HotkeyBinding{Enabled: dto.QuickNote.Enabled, Accelerator: dto.QuickNote.Accelerator}, ToggleNotch: HotkeyBinding{Enabled: dto.ToggleNotch.Enabled, Accelerator: dto.ToggleNotch.Accelerator}}
}
func (a *AppController) hotkeyBackend() hotkeyRegistrar {
	return pick[hotkeyRegistrar](a.hotkeyRegistrarOverride != nil, a.hotkeyRegistrarOverride, pick[hotkeyRegistrar](a.hotkeysWiringEnabled, mygoHotkeyRegistrar{}, nil))
}
func (a *AppController) loginBackend() loginItemBackend {
	return pick[loginItemBackend](a.loginItemOverride != nil, a.loginItemOverride, pick[loginItemBackend](a.hotkeysWiringEnabled, mygoLoginItemBackend{}, nil))
}

func hotkeySpecsFor(h HotkeysPrefs) []struct {
	action, label string
	b             HotkeyBinding
} {
	return []struct {
		action, label string
		b             HotkeyBinding
	}{{HotkeyActionQuickSearch, "迷你快搜", h.QuickSearch}, {HotkeyActionQuickNote, "快速记录", h.QuickNote}, {HotkeyActionToggleNotch, "展开 / 收起顶部挂线", h.ToggleNotch}}
}

func (a *AppController) syncGlobalHotkeysFromPrefs() {
	a.ensurePrefs()
	h, reg := normalizeHotkeysPrefs(a.prefs.Hotkeys), a.hotkeyBackend()
	prev := lockGet(&a.hotkeyMu, func() []string {
		p := append([]string(nil), a.registeredHotkeys...)
		a.registeredHotkeys = nil
		return p
	})
	when(reg != nil, func() {
		for _, acc := range prev {
			reg.Unregister(acc)
		}
	})
	var (
		statuses   []facade.HotkeyActionStatusDTO
		registered []string
	)
	for _, sp := range hotkeySpecsFor(h) {
		st := facade.HotkeyActionStatusDTO{Action: sp.action, Label: sp.label, Accelerator: sp.b.Accelerator, Enabled: sp.b.Enabled}
		if sp.b.Enabled && reg != nil {
			act := sp.action
			if err := reg.Register(sp.b.Accelerator, func() { a.triggerGlobalHotkeyAction(act) }); err != nil {
				st.ErrorText = fmt.Sprintf("注册失败（可能被其他应用占用）：%v", err)
				log.Printf("assetry/hotkeys: 注册 %s (%s) 失败: %v", sp.action, sp.b.Accelerator, err)
			} else {
				st.Registered = true
				registered = append(registered, sp.b.Accelerator)
			}
		}
		statuses = append(statuses, st)
	}
	withLock(&a.hotkeyMu, func() { a.registeredHotkeys, a.hotkeyStatuses = registered, statuses })
}

func (a *AppController) unregisterAllGlobalHotkeys() {
	reg := a.hotkeyBackend()
	withLock(&a.hotkeyMu, func() { a.registeredHotkeys = nil })
	when(reg != nil, func() { reg.UnregisterAll() })
}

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
		when(a.prefs.Notch.Enabled, a.toggleNotchPreview)
	}
}

func (a *AppController) openTrustedMiniFromHotkey(entry, descKey string) {
	kind := NotchCollapsed
	when(a.view != nil, func() { kind = a.view.NotchState.Kind })
	nb := a.notchWindowBoundsWithPrefs(kind)
	y, h := nb.Y, nb.Height
	if kind == NotchCollapsed || !a.lineRevealed {
		h = 12
	} else if h < 28 {
		y, h = 28, 24
	}
	a.openTrustedMini(entry, descKey, miniAnchor{X: float32(nb.X), Y: float32(y), W: float32(max(nb.Width, 84)), H: float32(h)})
	when(a.miniSlotVisible(miniSlotTrusted), func() {
		win := lockGet(&a.miniMu, func() *mygo.Window { return a.trustedMiniWin })
		when(winAlive(win), func() { when(a.hotkeysWiringEnabled, mygo.App.Focus); win.Show(); win.Focus() })
	})
}

func (a *AppController) handleSecondInstance(args []string) {
	if a.quittingAtomic.Load() {
		return
	}
	for _, arg := range args {
		if arg == "--expand-notch" || arg == "-expand-notch" {
			a.ensurePrefs()
			when(a.prefs.Notch.Enabled && a.view != nil && a.view.NotchState.Kind == NotchCollapsed, a.toggleNotchPreview)
			return
		}
	}
	a.openPrimarySurface()
}

func (a *AppController) facadeGetDesktopIntegrationStatus() facade.DesktopIntegrationStatusDTO {
	a.ensurePrefs()
	hotkeys := lockGet(&a.hotkeyMu, func() []facade.HotkeyActionStatusDTO {
		return append([]facade.HotkeyActionStatusDTO(nil), a.hotkeyStatuses...)
	})
	if len(hotkeys) == 0 {
		for _, sp := range hotkeySpecsFor(normalizeHotkeysPrefs(a.prefs.Hotkeys)) {
			hotkeys = append(hotkeys, facade.HotkeyActionStatusDTO{Action: sp.action, Label: sp.label, Accelerator: sp.b.Accelerator, Enabled: sp.b.Enabled})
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
