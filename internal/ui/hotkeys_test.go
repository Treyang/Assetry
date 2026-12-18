package appui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"assetry/internal/core"
	"assetry/internal/facade"
)

type fakeHotkeyRegistrar struct {
	registered map[string]func()
	failFor    map[string]error
	unregCalls []string
	unregAll   int
}

func newFakeHotkeyRegistrar() *fakeHotkeyRegistrar {
	return &fakeHotkeyRegistrar{
		registered: make(map[string]func()),
		failFor:    make(map[string]error),
	}
}

func (f *fakeHotkeyRegistrar) Register(acc string, fn func()) error {
	if err, ok := f.failFor[acc]; ok {
		return err
	}
	if _, dup := f.registered[acc]; dup {
		return errors.New("already registered")
	}
	f.registered[acc] = fn
	return nil
}

func (f *fakeHotkeyRegistrar) Unregister(acc string) {
	f.unregCalls = append(f.unregCalls, acc)
	delete(f.registered, acc)
}

func (f *fakeHotkeyRegistrar) UnregisterAll() {
	f.unregAll++
	f.registered = make(map[string]func())
}

type fakeLoginBackend struct {
	packaged     bool
	openAtLogin  bool
	wasAtLogin   bool
	setErr       error
	setCallCount int
}

func (f *fakeLoginBackend) IsPackaged() bool       { return f.packaged }
func (f *fakeLoginBackend) OpenAtLogin() bool      { return f.openAtLogin }
func (f *fakeLoginBackend) WasOpenedAtLogin() bool { return f.wasAtLogin }
func (f *fakeLoginBackend) SetOpenAtLogin(open bool) error {
	f.setCallCount++
	if f.setErr != nil {
		return f.setErr
	}
	f.openAtLogin = open
	return nil
}

func TestNormalizeAcceleratorAndStrictValidation(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"cmd+shift+k", "CmdOrCtrl+Shift+K", false},
		{"Option+Shift+Space", "Alt+Shift+Space", false},
		{"Ctrl+Alt+f12", "Ctrl+Alt+F12", false},
		{"Shift+K", "", true}, // 仅 Shift+字母禁止，防劫持正常输入
		{"K", "", true},       // 缺修饰键
		{"Cmd+Shift+", "", true},
		{"", "", true},
		{"Cmd+A+B", "", true},
	}
	for _, tc := range cases {
		got, err := NormalizeAccelerator(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("NormalizeAccelerator(%q) 应报错，实际返回 %q", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("NormalizeAccelerator(%q) 意外报错: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("NormalizeAccelerator(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// 同键冲突拦截
	dup := DefaultHotkeysPrefs()
	dup.QuickNote.Accelerator = dup.QuickSearch.Accelerator
	if _, err := validateHotkeysPrefsStrict(dup); err == nil || !strings.Contains(err.Error(), "同时绑定") {
		t.Fatalf("重复启用键位应报冲突错误，实际=%v", err)
	}

	// 关闭态允许与其他项同串且不报冲突
	dup.QuickNote.Enabled = false
	validated, err := validateHotkeysPrefsStrict(dup)
	if err != nil {
		t.Fatalf("停用项不应触发重复键位冲突: %v", err)
	}
	if validated.QuickNote.Enabled {
		t.Fatalf("停用态应保留 Enabled=false")
	}
}

func TestHotkeysPrefsBackwardCompatAndRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "preferences.json")

	// 旧版偏好文件无 hotkeys 字段 → 自动回填默认 3 键且全启用
	legacyJSON := `{"version":1,"account":{"display_name":"秋老师","avatar_tone":"terracotta"}}`
	if err := os.WriteFile(path, []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadPreferences(path)
	if err != nil {
		t.Fatalf("加载旧版偏好失败: %v", err)
	}
	if !loaded.Hotkeys.QuickSearch.Enabled || loaded.Hotkeys.QuickSearch.Accelerator != DefaultHotkeyQuickSearch {
		t.Fatalf("旧版偏好未回填默认快搜热键: %+v", loaded.Hotkeys)
	}

	// 用户显式关闭全部热键并改键 → 持久化后再读回必须忠实保留关闭态
	loaded.Hotkeys.QuickSearch = HotkeyBinding{Enabled: false, Accelerator: "Alt+Shift+F"}
	loaded.Hotkeys.QuickNote = HotkeyBinding{Enabled: false, Accelerator: DefaultHotkeyQuickNote}
	loaded.Hotkeys.ToggleNotch = HotkeyBinding{Enabled: true, Accelerator: "Alt+Space"}
	if err := SavePreferences(path, loaded); err != nil {
		t.Fatalf("保存偏好失败: %v", err)
	}
	reloaded, err := LoadPreferences(path)
	if err != nil {
		t.Fatalf("重读偏好失败: %v", err)
	}
	if reloaded.Hotkeys.QuickSearch.Enabled || reloaded.Hotkeys.QuickSearch.Accelerator != "Alt+Shift+F" {
		t.Fatalf("关闭态与改键未保留: %+v", reloaded.Hotkeys.QuickSearch)
	}
	if !reloaded.Hotkeys.ToggleNotch.Enabled || reloaded.Hotkeys.ToggleNotch.Accelerator != "Alt+Space" {
		t.Fatalf("启用态与自定义键未保留: %+v", reloaded.Hotkeys.ToggleNotch)
	}
}

func TestGlobalHotkeysSyncConflictTriggerAndQuitCleanup(t *testing.T) {
	reg := newFakeHotkeyRegistrar()
	reg.failFor[DefaultHotkeyQuickNote] = errors.New("occupied by another app")
	login := &fakeLoginBackend{packaged: true, openAtLogin: false}

	var triggered []string
	ctrl := &AppController{
		store:                   core.NewLibraryStore(),
		view:                    NewViewState(),
		prefs:                   DefaultPreferences(),
		prefsInitialized:        true,
		hotkeyRegistrarOverride: reg,
		loginItemOverride:       login,
		hotkeyTriggerOverride:   func(action string) { triggered = append(triggered, action) },
	}
	ctrl.syncGlobalHotkeysFromPrefs()

	st := ctrl.facadeGetDesktopIntegrationStatus()
	if !st.Packaged || st.OpenAtLogin {
		t.Fatalf("登录项状态不符: %+v", st)
	}
	if len(st.Hotkeys) != 3 {
		t.Fatalf("热键状态条数 = %d, want 3", len(st.Hotkeys))
	}
	if !st.Hotkeys[0].Registered || st.Hotkeys[0].ErrorText != "" {
		t.Fatalf("快搜应注册成功: %+v", st.Hotkeys[0])
	}
	if st.Hotkeys[1].Registered || !strings.Contains(st.Hotkeys[1].ErrorText, "占用") {
		t.Fatalf("快记冲突应如实回报错误: %+v", st.Hotkeys[1])
	}
	if !st.Hotkeys[2].Registered {
		t.Fatalf("顶部挂线热键不受快记冲突影响应正常注册: %+v", st.Hotkeys[2])
	}

	// 触发已注册的快搜热键
	fn, ok := reg.registered[DefaultHotkeyQuickSearch]
	if !ok {
		t.Fatalf("未找到已注册回调 %s", DefaultHotkeyQuickSearch)
	}
	fn()
	if len(triggered) != 1 || triggered[0] != HotkeyActionQuickSearch {
		t.Fatalf("热键回调未路由至 quick_search: %v", triggered)
	}

	// 改键后应先注销旧键再注册新键
	dto := ctrl.preferencesToFacadeDTO()
	dto.Hotkeys.QuickNote.Accelerator = "Alt+Shift+N"
	if _, err := ctrl.applyFacadePreferencesDTOValidated(dto); err != nil {
		t.Fatalf("更新合法热键不应报错: %v", err)
	}
	if _, ok := reg.registered["Alt+Shift+N"]; !ok {
		t.Fatalf("新热键 Alt+Shift+N 未注册")
	}

	// 退出清理必须统一注销全部热键
	ctrl.finalizeQuit(false)
	if reg.unregAll != 1 || len(reg.registered) != 0 {
		t.Fatalf("finalizeQuit 未清理全局热键: unregAll=%d remaining=%d", reg.unregAll, len(reg.registered))
	}
}

func TestLoginItemHonestDegradationAndFacadeIPC(t *testing.T) {
	login := &fakeLoginBackend{packaged: false}
	ctrl := &AppController{
		store:             core.NewLibraryStore(),
		view:              NewViewState(),
		prefs:             DefaultPreferences(),
		prefsInitialized:  true,
		loginItemOverride: login,
	}
	svc := facade.NewService(facade.Options{
		Store:     ctrl.store,
		RunOnMain: func(fn func()) { fn() },
		System: facade.SystemHooks{
			GetDesktopIntegrationStatus: ctrl.facadeGetDesktopIntegrationStatus,
			SetOpenAtLogin:              ctrl.facadeSetOpenAtLogin,
		},
	})
	ctx := context.Background()

	// 非 .app 打包态：如实拒绝注册，不伪装成功
	if _, err := svc.SetOpenAtLogin(ctx, facade.SetOpenAtLoginRequest{Enabled: true}); err == nil || !strings.Contains(err.Error(), "Assetry.app") {
		t.Fatalf("非打包态开启登录项应诚实报错，实际=%v", err)
	}
	if login.setCallCount != 0 {
		t.Fatalf("非打包态不应调用底层 SetOpenAtLogin")
	}

	// 切为 .app 打包态：正常开启与关闭
	login.packaged = true
	st, err := svc.SetOpenAtLogin(ctx, facade.SetOpenAtLoginRequest{Enabled: true})
	if err != nil {
		t.Fatalf("打包态开启登录项失败: %v", err)
	}
	if !st.OpenAtLogin || !login.openAtLogin {
		t.Fatalf("打包态开启后 OpenAtLogin 应为 true: %+v", st)
	}
}

func TestSilentLaunchSkipsInitialMainWindowShowOnce(t *testing.T) {
	ctrl := &AppController{
		store:               core.NewLibraryStore(),
		view:                NewViewState(),
		prefs:               DefaultPreferences(),
		prefsInitialized:    true,
		startSilentOnLaunch: true,
	}
	// 无头单测中 vueWin 为 nil，仅验证 startSilentOnLaunch 在首次 onLibraryBound 消费归零
	ctrl.onLibraryBound()
	if ctrl.startSilentOnLaunch {
		t.Fatalf("首次库绑定后 startSilentOnLaunch 应复位为 false")
	}
}
