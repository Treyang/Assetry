package appui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"assetry/internal/core/model"
	"assetry/internal/facade"
)

// TestPreferencesReadWritePermissionsAndDefaults 验证：
//  1. 原子落盘 0600 文件权限与 0700 父目录权限，完整往返读写；
//  2. 缺失字段的局部 JSON 加载时自动补全默认值（特别是 bool 默认 true 的快捷栏开关）；
//  3. Bio 超长截断（≤200 字）、HoverDelayMs 钳制（0..800）、FontScale 钳制（0.9..1.1）。
func TestPreferencesReadWritePermissionsAndDefaults(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "assetry")
	path := filepath.Join(dir, "preferences.json")

	// 1. 文件不存在时返回完整默认值且不报错
	def, err := LoadPreferences(path)
	if err != nil {
		t.Fatalf("不存在的偏好文件应返回默认值而不报错: %v", err)
	}
	if !def.Notch.Enabled || !def.Notch.HoverExpand || !def.Notch.ShowRecentShelf || !def.Notch.ShowQuickText || def.Notch.ShowOrganizeHint {
		t.Fatalf("默认快捷栏核心开关应符合预期（已保存提示框默认关闭）: %+v", def.Notch)
	}
	if def.Notch.HoverDelayMs != 250 || def.Notch.Style != "classic" {
		t.Fatalf("默认快捷栏延迟/样式不符: %+v", def.Notch)
	}
	if def.Appearance.Preset != AppearancePresetWarmPaper || def.Appearance.FontScale != 1.0 {
		t.Fatalf("默认外观偏好不符: %+v", def.Appearance)
	}
	if strings.TrimSpace(def.Account.DisplayName) == "" {
		t.Fatal("默认账户显示名不应为空")
	}

	// 2. 写入自定义偏好并校验 0700 目录权限与 0600 文件权限
	longBio := strings.Repeat("灵", 260)
	custom := UIPreferences{
		Account: AccountProfile{
			DisplayName: "秋老师",
			Initials:    "秋",
			AvatarTone:  "sage",
			Email:       "qiu@local.test",
			Role:        "视觉策展",
			Bio:         longBio,
		},
		Appearance: AppearancePrefs{
			Preset:     AppearancePresetGraphite,
			PrimaryHex: "#3b6fa0",
			SurfaceHex: "#1e2022",
			FontFamily: "PingFang SC",
			FontScale:  1.8, // 应钳制到 1.1
		},
		Notch: NotchPrefs{
			Enabled:          false,
			HoverExpand:      false,
			HoverDelayMs:     1200, // 应钳制到 800
			ShowRecentShelf:  false,
			ShowQuickText:    true,
			ShowOrganizeHint: false,
			Style:            "unknown-style", // 应回落 classic
		},
	}
	if err := SavePreferences(path, custom); err != nil {
		t.Fatalf("保存偏好文件失败: %v", err)
	}

	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("读取偏好目录状态失败: %v", err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0o700 {
		t.Fatalf("偏好目录权限应为 0700: got=%o", perm)
	}
	fileInfo, err := os.Stat(path)
	if err != nil {
		t.Fatalf("读取偏好文件状态失败: %v", err)
	}
	if perm := fileInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("偏好文件权限应为 0600: got=%o", perm)
	}

	loaded, err := LoadPreferences(path)
	if err != nil {
		t.Fatalf("重新加载偏好文件失败: %v", err)
	}
	if loaded.Account.DisplayName != "秋老师" || loaded.Account.Initials != "秋" || loaded.Account.AvatarTone != "sage" {
		t.Fatalf("账户档案往返不符: %+v", loaded.Account)
	}
	if len([]rune(loaded.Account.Bio)) != accountBioMaxRunes {
		t.Fatalf("Bio 应截断至 %d 字: got=%d", accountBioMaxRunes, len([]rune(loaded.Account.Bio)))
	}
	if loaded.Appearance.Preset != AppearancePresetGraphite || loaded.Appearance.PrimaryHex != "#3B6FA0" || loaded.Appearance.FontScale != fontScaleMax {
		t.Fatalf("外观偏好规范化与往返不符: %+v", loaded.Appearance)
	}
	if loaded.Notch.Enabled || loaded.Notch.HoverDelayMs != notchHoverDelayMaxMs || loaded.Notch.Style != "classic" {
		t.Fatalf("快捷栏偏好规范化与往返不符: %+v", loaded.Notch)
	}

	// 3. 缺字段局部 JSON 加载：未写出的 notch bool 字段应保持默认 true，未写出的外观字段应补默认
	partialPath := filepath.Join(t.TempDir(), "partial-preferences.json")
	if err := os.WriteFile(partialPath, []byte(`{"account":{"display_name":"局部用户"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	partial, err := LoadPreferences(partialPath)
	if err != nil {
		t.Fatalf("加载局部 JSON 失败: %v", err)
	}
	if partial.Account.DisplayName != "局部用户" {
		t.Fatalf("局部 JSON 显示名应保留: got=%q", partial.Account.DisplayName)
	}
	if partial.Account.AvatarTone != avatarTonePresets[0].Key {
		t.Fatalf("缺失 AvatarTone 应补默认: got=%q", partial.Account.AvatarTone)
	}
	if partial.Appearance.Preset != AppearancePresetWarmPaper || partial.Appearance.FontScale != fontScaleStandard {
		t.Fatalf("缺失外观字段应补默认: %+v", partial.Appearance)
	}
	if !partial.Notch.Enabled || !partial.Notch.HoverExpand || !partial.Notch.ShowRecentShelf || !partial.Notch.ShowQuickText || partial.Notch.ShowOrganizeHint {
		t.Fatalf("缺失 notch 字段时默认开关必须补全为 true: %+v", partial.Notch)
	}
}

// TestPreferencesCorruptProtectionAndDebounceFlush 验证：
//  1. 损坏文件加载时保留原文件不动并设置 prefsLoadErr；
//  2. 首次重新保存前自动把原损坏文件另存为 preferences.corrupt-<ts>.json（0600），随后原子写入新偏好并清除错误；
//  3. 去抖保存与 flushPreferences 退出同步刷盘不丢数据，且未注入 prefsPath 时绝不隐式写磁盘。
func TestPreferencesCorruptProtectionAndDebounceFlush(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "assetry")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	prefsPath := filepath.Join(dir, "preferences.json")
	corruptRaw := "{broken-json-must-not-be-silently-wiped"
	if err := os.WriteFile(prefsPath, []byte(corruptRaw), 0o600); err != nil {
		t.Fatal(err)
	}

	ctrl, _ := newUITestController(t)
	ctrl.setPreferencesPath(prefsPath)

	// 1. 加载损坏文件：报错、设 prefsLoadErr，但原文件字节一字未动
	if err := ctrl.loadPreferencesFromPath(); err == nil {
		t.Fatal("加载损坏的 preferences.json 应返回明确错误")
	}
	if ctrl.prefsLoadErr == "" || !ctrl.prefsNeedsCorruptBackup {
		t.Fatalf("损坏加载后应设 prefsLoadErr 与 prefsNeedsCorruptBackup: err=%q backup=%v", ctrl.prefsLoadErr, ctrl.prefsNeedsCorruptBackup)
	}
	afterLoadBytes, err := os.ReadFile(prefsPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterLoadBytes) != corruptRaw {
		t.Fatalf("加载损坏文件时绝不能覆写或删除原文件: got=%q want=%q", string(afterLoadBytes), corruptRaw)
	}

	// 2. 修改偏好后通过去抖 + flushPreferences 同步刷盘：先备份 .corrupt- 再原子写新文件
	origDelay := prefsDebounceDelay
	prefsDebounceDelay = 5 * time.Second
	t.Cleanup(func() { prefsDebounceDelay = origDelay })

	ctrl.prefs.Account.DisplayName = "修复后的秋老师"
	ctrl.schedulePreferencesSave()
	ctrl.flushPreferences()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var backupPath string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "preferences.corrupt-") && strings.HasSuffix(e.Name(), ".json") {
			backupPath = filepath.Join(dir, e.Name())
			break
		}
	}
	if backupPath == "" {
		t.Fatalf("首次重存损坏偏好文件前必须另存 preferences.corrupt-<ts>.json 备份: entries=%v", entries)
	}
	backupInfo, err := os.Stat(backupPath)
	if err != nil {
		t.Fatal(err)
	}
	if backupInfo.Mode().Perm() != 0o600 {
		t.Fatalf("损坏备份文件权限应为 0600: got=%o", backupInfo.Mode().Perm())
	}
	backupBytes, err := os.ReadFile(backupPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(backupBytes) != corruptRaw {
		t.Fatalf("备份文件内容应完整保留原始损坏字节: got=%q want=%q", string(backupBytes), corruptRaw)
	}

	reloaded, err := LoadPreferences(prefsPath)
	if err != nil {
		t.Fatalf("重存后的偏好文件应可正常解析: %v", err)
	}
	if reloaded.Account.DisplayName != "修复后的秋老师" {
		t.Fatalf("flushPreferences 应同步写入最新偏好: got=%q", reloaded.Account.DisplayName)
	}
	if ctrl.prefsLoadErr != "" || ctrl.prefsNeedsCorruptBackup || ctrl.prefsDirty {
		t.Fatalf("保存成功后应清除错误、备份标记与脏标记: err=%q backup=%v dirty=%v",
			ctrl.prefsLoadErr, ctrl.prefsNeedsCorruptBackup, ctrl.prefsDirty)
	}

	// 3. 未注入 prefsPath 的控制器调用 schedulePreferencesSave / flushPreferences 绝不报错也不触碰宿主机路径
	isolated, _ := newUITestController(t)
	isolated.ensurePrefs()
	isolated.prefs.Account.DisplayName = "内存态用户"
	isolated.schedulePreferencesSave()
	isolated.flushPreferences()
}

// TestPreferencesDebounceDoesNotOverwriteLiveInputAndIsRaceFree 覆盖审查 B1：
// 300ms 去抖落盘在后台协程只写主线程抓好的快照，绝不回写覆盖正在编辑的 a.prefs
// （末尾空格不会被吃掉、清空重输不会被系统名填回），并在 -race 下零数据竞争。
func TestPreferencesDebounceDoesNotOverwriteLiveInputAndIsRaceFree(t *testing.T) {
	oldDelay := prefsDebounceDelay
	prefsDebounceDelay = 15 * time.Millisecond
	t.Cleanup(func() { prefsDebounceDelay = oldDelay })

	prefsPath := filepath.Join(t.TempDir(), "assetry", "preferences.json")
	ctrl, _ := newUITestController(t)
	ctrl.setPreferencesPath(prefsPath)
	_ = ctrl.loadPreferencesFromPath()

	// 1. 输入末尾空格并等待去抖落盘：内存保留 "Tree "，磁盘落规范化的 "Tree"
	ctrl.prefs.Account.DisplayName = "Tree "
	ctrl.schedulePreferencesSave()
	time.Sleep(50 * time.Millisecond)

	if ctrl.prefs.Account.DisplayName != "Tree " {
		t.Fatalf("去抖保存绝不能回写吃掉正在输入的末尾空格: got=%q", ctrl.prefs.Account.DisplayName)
	}
	disk1, err := LoadPreferences(prefsPath)
	if err != nil {
		t.Fatalf("读取去抖落盘偏好失败: %v", err)
	}
	if disk1.Account.DisplayName != "Tree" {
		t.Fatalf("磁盘偏好应为规范化后的值: got=%q", disk1.Account.DisplayName)
	}

	// 2. 清空显示名准备重输并停顿超过去抖时间，期间模拟继续编辑，验证 -race 零竞争且不被回填系统名
	ctrl.prefs.Account.DisplayName = ""
	ctrl.schedulePreferencesSave()
	time.Sleep(5 * time.Millisecond)
	ctrl.prefs.Account.DisplayName = "秋"
	ctrl.schedulePreferencesSave()
	time.Sleep(50 * time.Millisecond)

	if ctrl.prefs.Account.DisplayName != "秋" {
		t.Fatalf("清空重输期间绝不能被后台保存覆盖: got=%q", ctrl.prefs.Account.DisplayName)
	}
	disk2, err := LoadPreferences(prefsPath)
	if err != nil {
		t.Fatalf("二次读取偏好失败: %v", err)
	}
	if disk2.Account.DisplayName != "秋" {
		t.Fatalf("最终磁盘偏好应保存最新输入: got=%q", disk2.Account.DisplayName)
	}
	ctrl.flushPreferences()
}

// TestSmartViewsLegacyJSONCompatAndAtomicSave 验证旧版 preferences.json 无损读取、
// 新字段往返与 saveSmartViewsNow 原子落盘重载一致（017 M1-B3）。
func TestSmartViewsLegacyJSONCompatAndAtomicSave(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "assetry")
	path := filepath.Join(dir, "preferences.json")
	oldJSON := `{"version":1,"smart_views":[{"id":"sv-old","name":"旧视图","query":"设计","kind_group":"image","exts":["png"],"tags":["甲"],"assets_only":true,"mount_uid":"MNT1"}]}`
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(oldJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadPreferences(path)
	if err != nil {
		t.Fatalf("旧版偏好加载失败: %v", err)
	}
	if len(loaded.SmartViews) != 1 {
		t.Fatalf("旧视图应无损保留 1 条: %+v", loaded.SmartViews)
	}
	legacy := loaded.SmartViews[0]
	if legacy.ID != "sv-old" || legacy.Name != "旧视图" || legacy.Query != "设计" || string(legacy.KindGroup) != "image" || !legacy.AssetsOnly || legacy.MountUID != "MNT1" {
		t.Fatalf("旧字段被破坏：%+v", legacy)
	}
	if legacy.Scope != "" || legacy.Platform != "" || legacy.ScopePinned || legacy.RelPath != "" || legacy.CreatedAt != "" {
		t.Fatalf("新字段缺省应为空零值：%+v", legacy)
	}

	ctrl := &AppController{prefs: loaded, prefsInitialized: true}
	ctrl.setPreferencesPath(path)
	views, err := ctrl.saveSmartViewsNow([]facade.SmartViewPresetDTO{
		{
			ID: "sv-1", Name: "设计参考", Query: "海报", Scope: "mount", MountUID: "MNT1",
			Platform: "x", KindGroup: "image", Exts: []string{"png"}, Tags: []string{"甲"},
			Colors: []string{"#308421"}, KeywordOnly: true, SortBy: "oldest", ScopePinned: true, RelPath: "2026/01", CreatedAt: "2026-12-10T00:00:00Z",
		},
		{
			ID: "sv-2", Name: "空扩展视图", Scope: "all", KindGroup: "", CreatedAt: "2026-12-10T01:00:00Z",
		},
	})
	if err != nil {
		t.Fatalf("智能视图落盘失败: %v", err)
	}
	if len(views) != 2 || views[0].RelPath != "2026/01" || !views[0].ScopePinned || views[0].Platform != "x" {
		t.Fatalf("落盘返回不符：%+v", views)
	}
	if views[1].Exts == nil || views[1].Tags == nil {
		t.Fatalf("空 exts/tags 应归一为非 nil 数组：%+v", views[1])
	}
	reloaded, err := LoadPreferences(path)
	if err != nil {
		t.Fatalf("重载失败: %v", err)
	}
	if len(reloaded.SmartViews) != 2 || !reloaded.SmartViews[0].KeywordOnly || reloaded.SmartViews[0].SortBy != "oldest" || len(reloaded.SmartViews[0].Colors) != 1 || reloaded.SmartViews[0].Colors[0] != "#308421" || reloaded.SmartViews[0].Name != "设计参考" || reloaded.SmartViews[0].RelPath != "2026/01" || reloaded.SmartViews[0].CreatedAt != "2026-12-10T00:00:00Z" {
		t.Fatalf("重载不一致：%+v", reloaded.SmartViews)
	}
	dto := (&AppController{prefs: reloaded, prefsInitialized: true}).preferencesToFacadeDTO()
	if len(dto.SmartViews) != 2 || dto.SmartViews[0].MountUID != "MNT1" {
		t.Fatalf("PreferencesDTO 透出智能视图不符：%+v", dto.SmartViews)
	}
}

func TestCollectionPlatformsPersistAndSyncActiveModel(t *testing.T) {
	t.Cleanup(model.ResetActivePlatforms)
	prefsPath := filepath.Join(t.TempDir(), "assetry", "preferences.json")
	ctrl, _ := newUITestController(t)
	ctrl.setPreferencesPath(prefsPath)
	_ = ctrl.loadPreferencesFromPath()

	dto := ctrl.preferencesToFacadeDTO()
	var next []facade.CollectionPlatformDTO
	for _, p := range dto.CollectionPlatforms {
		if p.ID == "douyin" {
			p.Enabled = false
		}
		if p.ID == "xiaohongshu" {
			p.Enabled = true
		}
		next = append(next, p)
	}
	next = append(next, facade.CollectionPlatformDTO{
		ID:          "custom_v2ex",
		Label:       "V2EX",
		Hosts:       []string{"https://www.V2EX.com/go/create"},
		BookmarkURL: "v2ex.com/my/topics",
		Enabled:     true,
		Builtin:     false,
	})
	saved := ctrl.applyFacadePreferencesDTO(facade.PreferencesDTO{CollectionPlatforms: next})
	ctrl.flushPreferences()

	if got := model.PlatformForURL("https://www.douyin.com/video/1"); got != "" {
		t.Fatalf("停用内置平台后不应再归入收藏夹，got=%q", got)
	}
	if got := model.PlatformForURL("https://www.xiaohongshu.com/explore/1"); got != "xiaohongshu" {
		t.Fatalf("启用内置平台小红书未生效，got=%q", got)
	}
	if got := model.PlatformForURL("https://sub.v2ex.com/t/42"); got != "custom_v2ex" {
		t.Fatalf("自定义域名平台未同步到 model，got=%q", got)
	}
	reloaded, err := LoadPreferences(prefsPath)
	if err != nil {
		t.Fatalf("重载偏好失败: %v", err)
	}
	var foundCustom bool
	for _, p := range reloaded.CollectionPlatforms {
		if p.ID == "custom_v2ex" {
			foundCustom = p.Enabled && len(p.Hosts) == 1 && p.Hosts[0] == "v2ex.com" && p.BookmarkURL == "https://v2ex.com/my/topics"
		}
	}
	if !foundCustom || len(saved.CollectionPlatforms) != len(reloaded.CollectionPlatforms) {
		t.Fatalf("自定义收藏夹平台落盘重载不符: %+v", reloaded.CollectionPlatforms)
	}
}
