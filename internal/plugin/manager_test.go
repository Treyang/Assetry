package plugin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuiltinQuickNoteLoadsEnabled(t *testing.T) {
	hub := t.TempDir()
	mgr := newTestManager(t, hub, newFakeBackend())
	info, ok := mgr.Get(BuiltinQuickNoteID)
	if !ok {
		t.Fatal("内置样板插件应加载")
	}
	if info.LoadError != "" {
		t.Fatalf("内置插件加载失败: %s", info.LoadError)
	}
	if !info.Enabled || info.Source != SourceBuiltin {
		t.Fatalf("内置插件应默认启用: %+v", info)
	}
	manifest := mgr.ManifestOf(BuiltinQuickNoteID)
	if manifest == nil {
		t.Fatal("清单不应为空")
	}
	for _, p := range []string{PermKVOwn, PermAssetsWrite, PermNotchBadge} {
		if !manifest.HasPermission(p) || !info.Enabled {
			t.Fatalf("应声明并授予 %s", p)
		}
	}
	if !manifest.AllowsWriteTarget("inbox") || !manifest.AllowsWriteKind("text") {
		t.Fatal("assetsWrite 应允许 inbox/text")
	}
	descriptors := mgr.NotchEntryDescriptors()
	found := false
	for _, d := range descriptors {
		if d.PluginID == BuiltinQuickNoteID && d.EntryID == "compose" {
			found = true
			if d.Key != "dev.assetry.quicknote:compose" || d.Source != "plugin" {
				t.Fatalf("描述符键/来源异常: %+v", d)
			}
			if d.DefaultStyle.Size != "M" || d.DefaultStyle.Skin != "clip-tag" || d.DefaultStyle.Accent != "#E8B04B" {
				t.Fatalf("默认皮肤异常: %+v", d.DefaultStyle)
			}
			if !d.BadgeEnabled || d.Action.Type != "mini" || d.Action.Page != "mini.html" {
				t.Fatalf("动作/角标异常: %+v", d)
			}
		}
	}
	if !found {
		t.Fatal("应有 compose 挂线描述符")
	}
	// 内置插件不可卸载。
	if err := mgr.Uninstall(BuiltinQuickNoteID, false, func(string) error { return nil }); err == nil {
		t.Fatal("内置插件卸载应拒绝")
	}
}

func TestExternalPluginDefaultDisabledThenEnable(t *testing.T) {
	hub := t.TempDir()
	writeExternalPlugin(t, hub, "dev.test.hello", baseManifestMap("dev.test.hello"), nil)
	mgr := newTestManager(t, hub, newFakeBackend())
	info, ok := mgr.Get("dev.test.hello")
	if !ok || info.LoadError != "" {
		t.Fatalf("外部插件应加载成功: %+v ok=%v", info, ok)
	}
	if info.Enabled {
		t.Fatal("外部插件新发现应默认停用")
	}
	if len(mgr.NotchEntryDescriptors()) == 0 {
		t.Fatal("未启用插件不应产出描述符")
	}
	for _, d := range mgr.NotchEntryDescriptors() {
		if d.PluginID == "dev.test.hello" {
			t.Fatal("未启用插件描述符不应出现")
		}
	}
	if err := mgr.Enable("dev.test.hello", nil); err != nil {
		t.Fatal(err)
	}
	if !mgr.IsEnabled("dev.test.hello") {
		t.Fatal("Enable 后应启用")
	}
	// 重扫后授权快照保持启用。
	mgr2 := newTestManager(t, hub, newFakeBackend())
	if !mgr2.IsEnabled("dev.test.hello") {
		t.Fatal("重启后应保持启用（grant.json 持久化）")
	}
	if err := mgr2.Disable("dev.test.hello"); err != nil {
		t.Fatal(err)
	}
	if mgr2.IsEnabled("dev.test.hello") {
		t.Fatal("Disable 后应停用")
	}
}

func TestPermissionExpansionNeedsReapproval(t *testing.T) {
	hub := t.TempDir()
	writeExternalPlugin(t, hub, "dev.test.hello", baseManifestMap("dev.test.hello"), nil)
	mgr := newTestManager(t, hub, newFakeBackend())
	if err := mgr.Enable("dev.test.hello", nil); err != nil {
		t.Fatal(err)
	}
	// 升级扩权：新增 assets:read。
	upgraded := baseManifestMap("dev.test.hello")
	upgraded["version"] = "1.1.0"
	upgraded["permissions"] = []string{"kv:own", "assets:read"}
	writeExternalPlugin(t, hub, "dev.test.hello", upgraded, nil)
	mgr2 := newTestManager(t, hub, newFakeBackend())
	info, _ := mgr2.Get("dev.test.hello")
	if !info.NeedsReapproval {
		t.Fatalf("扩权后应标记 needsReapproval: %+v", info)
	}
	if info.Enabled || mgr2.IsEnabled("dev.test.hello") {
		t.Fatal("扩权后应暂停启用")
	}
	// 只批准旧权限不足以启用。
	if err := mgr2.Enable("dev.test.hello", []Permission{PermKVOwn}); err == nil {
		t.Fatal("未完整批准应拒绝启用")
	}
	if err := mgr2.Enable("dev.test.hello", nil); err != nil {
		t.Fatal(err)
	}
	if !mgr2.IsEnabled("dev.test.hello") {
		t.Fatal("重新确认后应启用")
	}
	info, _ = mgr2.Get("dev.test.hello")
	if info.NeedsReapproval {
		t.Fatal("重新确认后 needsReapproval 应清除")
	}
}

func TestExternalRejectsBadManifests(t *testing.T) {
	t.Run("目录名与ID不一致", func(t *testing.T) {
		hub := t.TempDir()
		writeExternalPlugin(t, hub, "wrong.dir", baseManifestMap("dev.test.hello"), nil)
		mgr := newTestManager(t, hub, newFakeBackend())
		info, _ := mgr.Get("wrong.dir")
		if info.LoadError == "" {
			t.Fatal("目录名≠manifest.id 应加载失败留证")
		}
	})
	t.Run("缺失页面文件", func(t *testing.T) {
		hub := t.TempDir()
		dir := writeExternalPlugin(t, hub, "dev.test.hello", baseManifestMap("dev.test.hello"), nil)
		if err := os.Remove(filepath.Join(dir, "board.html")); err != nil {
			t.Fatal(err)
		}
		mgr := newTestManager(t, hub, newFakeBackend())
		info, _ := mgr.Get("dev.test.hello")
		if !strings.Contains(info.LoadError, "board.html") {
			t.Fatalf("应指出缺失页面: %q", info.LoadError)
		}
	})
	t.Run("宿主版本过低", func(t *testing.T) {
		hub := t.TempDir()
		m := baseManifestMap("dev.test.hello")
		m["minHostVersion"] = "9.0.0"
		writeExternalPlugin(t, hub, "dev.test.hello", m, nil)
		mgr := newTestManager(t, hub, newFakeBackend())
		info, _ := mgr.Get("dev.test.hello")
		if !strings.Contains(info.LoadError, "宿主版本") {
			t.Fatalf("应拒绝过高 minHostVersion: %q", info.LoadError)
		}
	})
	t.Run("恶意SVG图标", func(t *testing.T) {
		hub := t.TempDir()
		writeExternalPlugin(t, hub, "dev.test.hello", baseManifestMap("dev.test.hello"), map[string]string{
			"icon.svg": `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`,
		})
		mgr := newTestManager(t, hub, newFakeBackend())
		info, _ := mgr.Get("dev.test.hello")
		if info.LoadError == "" {
			t.Fatal("含 <script> 的 SVG 应拒绝加载")
		}
	})
}

func TestExternalRejectsSymlinks(t *testing.T) {
	t.Run("插件目录是符号链接", func(t *testing.T) {
		hub := t.TempDir()
		real := writeExternalPlugin(t, hub, "dev.test.hello", baseManifestMap("dev.test.hello"), nil)
		linkParent := filepath.Join(hub, ".assetry", "plugins")
		_ = real
		linkPath := filepath.Join(linkParent, "dev.test.evil")
		if err := os.Symlink(real, linkPath); err != nil {
			t.Fatal(err)
		}
		mgr := newTestManager(t, hub, newFakeBackend())
		info, _ := mgr.Get("dev.test.evil")
		if !strings.Contains(info.LoadError, "符号链接") {
			t.Fatalf("符号链接目录应拒绝: %+v", info)
		}
	})
	t.Run("目录内文件是符号链接", func(t *testing.T) {
		hub := t.TempDir()
		dir := writeExternalPlugin(t, hub, "dev.test.hello", baseManifestMap("dev.test.hello"), nil)
		outside := filepath.Join(t.TempDir(), "secret.html")
		if err := os.WriteFile(outside, []byte("secret"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(dir, "board.html")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(dir, "board.html")); err != nil {
			t.Fatal(err)
		}
		mgr := newTestManager(t, hub, newFakeBackend())
		info, _ := mgr.Get("dev.test.hello")
		if !strings.Contains(info.LoadError, "符号链接") {
			t.Fatalf("目录内符号链接应拒绝: %+v", info)
		}
	})
}

func TestExternalRejectsOversize(t *testing.T) {
	hub := t.TempDir()
	dir := writeExternalPlugin(t, hub, "dev.test.hello", baseManifestMap("dev.test.hello"), nil)
	big := make([]byte, (20<<20)+1024)
	if err := os.WriteFile(filepath.Join(dir, "big.bin"), big, 0o644); err != nil {
		t.Fatal(err)
	}
	mgr := newTestManager(t, hub, newFakeBackend())
	info, _ := mgr.Get("dev.test.hello")
	if !strings.Contains(info.LoadError, "20") {
		t.Fatalf("超 20MiB 应拒绝: %+v", info)
	}
}

func TestUninstallExternalUsesTrash(t *testing.T) {
	hub := t.TempDir()
	dir := writeExternalPlugin(t, hub, "dev.test.hello", baseManifestMap("dev.test.hello"), nil)
	mgr := newTestManager(t, hub, newFakeBackend())
	var trashed []string
	trashFn := func(p string) error { trashed = append(trashed, p); return nil }
	if err := mgr.Uninstall("dev.test.hello", true, trashFn); err != nil {
		t.Fatal(err)
	}
	if len(trashed) != 2 || trashed[0] != dir {
		t.Fatalf("应移入废纸篓插件目录+数据目录: %v", trashed)
	}
	if _, ok := mgr.Get("dev.test.hello"); ok {
		t.Fatal("卸载后不应在列表中")
	}
}

func TestMountViewBindingManager(t *testing.T) {
	hub := t.TempDir()
	writeExternalPlugin(t, hub, "dev.test.hello", baseManifestMap("dev.test.hello"), nil)
	mgr := newTestManager(t, hub, newFakeBackend())
	if err := mgr.SetMountViewBinding("mount-1", "dev.test.hello/gallery"); err != nil {
		t.Fatal(err)
	}
	if got := mgr.GetMountViewBinding("mount-1"); got != "dev.test.hello/gallery" {
		t.Fatalf("绑定读取异常: %q", got)
	}
	if err := mgr.SetMountViewBinding("mount-1", "dev.test.hello/nope"); err == nil {
		t.Fatal("不存在视图应拒绝绑定")
	}
	if err := mgr.SetMountViewBinding("mount-1", "badformat"); err == nil {
		t.Fatal("格式非法应拒绝")
	}
	if err := mgr.SetMountViewBinding("mount-1", ""); err != nil {
		t.Fatal(err)
	}
	if got := mgr.GetMountViewBinding("mount-1"); got != "" {
		t.Fatal("解绑后应为空")
	}
}

func TestEntryRuntimeState(t *testing.T) {
	hub := t.TempDir()
	backend := newFakeBackend()
	mgr := newTestManager(t, hub, backend)
	key := "dev.assetry.quicknote:compose"
	count := 3
	mgr.SetEntryBadge(key, &count)
	st, ok := mgr.EntryRuntimeState(key)
	if !ok || st.Badge == nil || *st.Badge != 3 {
		t.Fatalf("角标状态异常: %+v ok=%v", st, ok)
	}
	if len(backend.badgeNotified) == 0 {
		t.Fatal("应通知宿主刷新挂线")
	}
	progress := 0.5
	mgr.SetEntrySummary(key, "同步中", &progress)
	st, _ = mgr.EntryRuntimeState(key)
	if st.Summary != "同步中" || st.Progress == nil || *st.Progress != 0.5 {
		t.Fatalf("摘要状态异常: %+v", st)
	}
	mgr.SetEntryBadge(key, nil)
	st, _ = mgr.EntryRuntimeState(key)
	if st.Badge != nil {
		t.Fatal("nil 角标应清除")
	}
}
