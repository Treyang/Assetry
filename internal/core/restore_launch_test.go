package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"assetry/internal/core/appconfig"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
)

// newPreparedLibrary 创建一个已初始化的空资产库目录（含 .assetry 与 files）。
func newPreparedLibrary(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "lib")
	if err := libfs.PrepareLibraryStructure(libfs.NewLibraryLocation(root)); err != nil {
		t.Fatalf("初始化测试库失败: %v", err)
	}
	return root
}

// newPointerStore 创建只写临时指针文件的仓库，保证单测不碰真实用户 HOME。
func newPointerStore(t *testing.T) (*LibraryStore, string) {
	t.Helper()
	pointer := filepath.Join(t.TempDir(), "config", "assetry", "last-library.json")
	store := NewLibraryStore()
	store.SetLibraryPointerPath(pointer)
	t.Cleanup(func() { store.Close() })
	return store, pointer
}

// writePointer 用正式落盘函数写一条指针，避免测试自己造格式。
func writePointer(t *testing.T, path, root string) {
	t.Helper()
	if err := appconfig.SaveLibraryPointer(path, root, time.UnixMilli(1764700000000)); err != nil {
		t.Fatalf("写入测试指针失败: %v", err)
	}
}

// TestRestoreLastLibraryNoneWhenPointerMissing 验证没有指针时保持引导窗。
func TestRestoreLastLibraryNoneWhenPointerMissing(t *testing.T) {
	store, _ := newPointerStore(t)
	if got := store.RestoreLastLibrary(); got != RestoreNone {
		t.Fatalf("无指针应返回 RestoreNone: got %v", got)
	}
	if !store.ShowOnboardingWindow || store.HasActiveLibrary() || store.IsDatabaseOpen() {
		t.Fatalf("无指针应保持引导窗且未挂库: onboarding=%v active=%v db=%v",
			store.ShowOnboardingWindow, store.HasActiveLibrary(), store.IsDatabaseOpen())
	}
}

// TestRestoreLastLibraryMountedAndRemembers 验证上次库可挂载时直接回主窗，并写入可复用的指针。
func TestRestoreLastLibraryMountedAndRemembers(t *testing.T) {
	root := newPreparedLibrary(t)
	store, pointer := newPointerStore(t)
	writePointer(t, pointer, root)

	if got := store.RestoreLastLibrary(); got != RestoreMounted {
		t.Fatalf("已有库应返回 RestoreMounted: got %v (%s)", got, store.OnboardingErrorMessage)
	}
	if !store.HasActiveLibrary() || !store.IsDatabaseOpen() {
		t.Fatalf("恢复后应已挂库并打开数据库: active=%v db=%v", store.HasActiveLibrary(), store.IsDatabaseOpen())
	}
	if store.ShowOnboardingWindow || store.IsLibraryDisconnected {
		t.Fatalf("恢复后应关闭引导窗且非离线: onboarding=%v disconnected=%v", store.ShowOnboardingWindow, store.IsLibraryDisconnected)
	}
	if store.CurrentLocation == nil || store.CurrentLocation.RootPath != filepath.Clean(root) {
		t.Fatalf("恢复后的库路径不符: %+v", store.CurrentLocation)
	}

	// 挂载成功会回写指针：路径仍是同一个库，文件可继续被下次启动读取。
	loaded, ok, err := appconfig.LoadLibraryPointer(pointer)
	if err != nil || !ok || loaded != filepath.Clean(root) {
		t.Fatalf("挂载成功后指针未正确回写: root=%q ok=%v err=%v", loaded, ok, err)
	}
}

// TestRestoreLastLibraryOfflineNeverCreatesDirectory 验证目录失联进主窗离线只读态，且一个目录都不创建。
func TestRestoreLastLibraryOfflineNeverCreatesDirectory(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "unplugged-drive")
	root := filepath.Join(parent, "assetry-vault")
	store, pointer := newPointerStore(t)
	writePointer(t, pointer, root)

	if got := store.RestoreLastLibrary(); got != RestoreOffline {
		t.Fatalf("目录失联应返回 RestoreOffline: got %v", got)
	}
	if !store.IsLibraryDisconnected || store.IsDatabaseOpen() {
		t.Fatalf("离线态应断开数据库: disconnected=%v db=%v", store.IsLibraryDisconnected, store.IsDatabaseOpen())
	}
	if store.ShowOnboardingWindow {
		t.Fatal("离线态应进主窗，不应回引导窗")
	}
	if store.DisconnectedPathText != filepath.Clean(root) {
		t.Fatalf("离线路径记录不符: got %q", store.DisconnectedPathText)
	}
	if store.CurrentLocation == nil || store.CurrentLocation.RootPath != filepath.Clean(root) {
		t.Fatalf("离线态应记住原库路径: %+v", store.CurrentLocation)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("离线恢复绝不能创建目录: stat err=%v", err)
	}
	if _, err := os.Stat(parent); !os.IsNotExist(err) {
		t.Fatalf("离线恢复绝不能创建父目录: stat err=%v", err)
	}
	if len(store.baseItems) != 0 {
		t.Fatalf("离线恢复不应加载任何条目: %d", len(store.baseItems))
	}
}

// TestRestoreLastLibraryEmptyDirectoryDoesNotCreateLibrary 验证目录存在但无索引时回引导窗且绝不自动建库。
func TestRestoreLastLibraryEmptyDirectoryDoesNotCreateLibrary(t *testing.T) {
	root := filepath.Join(t.TempDir(), "empty-folder")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	store, pointer := newPointerStore(t)
	writePointer(t, pointer, root)

	if got := store.RestoreLastLibrary(); got != RestoreNotLibrary {
		t.Fatalf("空目录应返回 RestoreNotLibrary: got %v", got)
	}
	if !store.ShowOnboardingWindow {
		t.Fatal("空目录应回引导窗")
	}
	if !strings.Contains(store.OnboardingErrorMessage, "未找到 assetry 索引") {
		t.Fatalf("应提示未找到索引: got %q", store.OnboardingErrorMessage)
	}
	if _, err := os.Stat(filepath.Join(root, libfs.MetaDirName)); !os.IsNotExist(err) {
		t.Fatalf("绝不自动创建 .assetry: stat err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, libfs.FilesDirName)); !os.IsNotExist(err) {
		t.Fatalf("绝不自动创建 files: stat err=%v", err)
	}
	if store.HasActiveLibrary() || store.IsDatabaseOpen() {
		t.Fatal("未找到索引时不得挂库")
	}
}

// TestRestoreLastLibraryNonEmptyNonLibraryKeepsUserFiles 验证非空非库目录：不建库、不改用户文件。
func TestRestoreLastLibraryNonEmptyNonLibraryKeepsUserFiles(t *testing.T) {
	root := filepath.Join(t.TempDir(), "desktop-folder")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	userFile := filepath.Join(root, "灵感.txt")
	if err := os.WriteFile(userFile, []byte("不要动我"), 0o644); err != nil {
		t.Fatal(err)
	}
	store, pointer := newPointerStore(t)
	writePointer(t, pointer, root)

	if got := store.RestoreLastLibrary(); got != RestoreNotLibrary {
		t.Fatalf("非空非库目录应返回 RestoreNotLibrary: got %v", got)
	}
	if _, err := os.Stat(filepath.Join(root, libfs.MetaDirName)); !os.IsNotExist(err) {
		t.Fatalf("绝不自动创建 .assetry: stat err=%v", err)
	}
	if data, err := os.ReadFile(userFile); err != nil || string(data) != "不要动我" {
		t.Fatalf("用户文件不得被改动: data=%q err=%v", data, err)
	}
}

// TestRestoreLastLibraryFailedForFileOrCorruptDatabase 验证路径已不是文件夹、数据库损坏时回引导窗报错。
func TestRestoreLastLibraryFailedForFileOrCorruptDatabase(t *testing.T) {
	t.Run("路径是单个文件", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "note.txt")
		if err := os.WriteFile(root, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		store, pointer := newPointerStore(t)
		writePointer(t, pointer, root)
		if got := store.RestoreLastLibrary(); got != RestoreFailed {
			t.Fatalf("单个文件应返回 RestoreFailed: got %v", got)
		}
		if store.OnboardingErrorMessage == "" || !store.ShowOnboardingWindow {
			t.Fatal("应回引导窗并给出白话错误")
		}
	})

	t.Run("数据库损坏", func(t *testing.T) {
		root := newPreparedLibrary(t)
		dbPath := libfs.NewLibraryLocation(root).DatabasePath()
		if err := os.WriteFile(dbPath, []byte("这不是一个 SQLite 数据库"), 0o644); err != nil {
			t.Fatal(err)
		}
		store, pointer := newPointerStore(t)
		writePointer(t, pointer, root)
		if got := store.RestoreLastLibrary(); got != RestoreFailed {
			t.Fatalf("损坏数据库应返回 RestoreFailed: got %v", got)
		}
		if !store.CorruptState.IsActive || !store.ShowOnboardingWindow {
			t.Fatalf("应进入既有损坏恢复卡片: %+v onboarding=%v", store.CorruptState, store.ShowOnboardingWindow)
		}
		if store.IsDatabaseOpen() {
			t.Fatal("损坏数据库不得留下连接")
		}
	})
}

// TestRestoreLastLibraryCorruptPointerKeepsFile 验证指针损坏只提示、不删除文件、不阻断启动。
func TestRestoreLastLibraryCorruptPointerKeepsFile(t *testing.T) {
	pointer := filepath.Join(t.TempDir(), "assetry", "last-library.json")
	if err := os.MkdirAll(filepath.Dir(pointer), 0o700); err != nil {
		t.Fatal(err)
	}
	broken := []byte("{broken")
	if err := os.WriteFile(pointer, broken, 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewLibraryStore()
	store.SetLibraryPointerPath(pointer)
	t.Cleanup(func() { store.Close() })

	if got := store.RestoreLastLibrary(); got != RestoreNone {
		t.Fatalf("损坏指针应返回 RestoreNone: got %v", got)
	}
	if !store.ShowOnboardingWindow || store.OnboardingErrorMessage == "" {
		t.Fatal("损坏指针应回引导窗并提示重新选择")
	}
	after, err := os.ReadFile(pointer)
	if err != nil || string(after) != string(broken) {
		t.Fatalf("损坏指针文件不得被删除或改写: data=%q err=%v", after, err)
	}
}

// TestMountLocationRemembersPointer 验证成功挂载后自动写入指针；默认空路径不写任何用户目录。
func TestMountLocationRemembersPointer(t *testing.T) {
	root := filepath.Join(t.TempDir(), "fresh-library")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	store, pointer := newPointerStore(t)
	if !store.SelectDirectory(root, false) {
		t.Fatalf("挂载新库失败: %s", store.OnboardingErrorMessage)
	}
	loaded, ok, err := appconfig.LoadLibraryPointer(pointer)
	if err != nil || !ok {
		t.Fatalf("挂载后未写入指针: ok=%v err=%v", ok, err)
	}
	if loaded != filepath.Clean(root) {
		t.Fatalf("指针路径不符: got %q want %q", loaded, filepath.Clean(root))
	}

	t.Run("默认空指针路径完全关闭", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		plain := NewLibraryStore()
		t.Cleanup(func() { plain.Close() })
		plainRoot := filepath.Join(t.TempDir(), "plain-library")
		if err := os.MkdirAll(plainRoot, 0o755); err != nil {
			t.Fatal(err)
		}
		if !plain.SelectDirectory(plainRoot, false) {
			t.Fatalf("挂载失败: %s", plain.OnboardingErrorMessage)
		}
		entries, err := os.ReadDir(home)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("默认配置不应写用户 HOME: %v", entries)
		}
	})
}

// TestOpenInReadOnlyProtectionRemembersPointer 验证只读保护模式打开成功后也会记住当前库。
func TestOpenInReadOnlyProtectionRemembersPointer(t *testing.T) {
	root := newPreparedLibrary(t)
	store, firstPointer := newPointerStore(t)
	if !store.SelectDirectory(root, false) {
		t.Fatalf("挂载测试库失败: %s", store.OnboardingErrorMessage)
	}
	store.Close()

	secondPointer := filepath.Join(t.TempDir(), "config2", "assetry", "last-library.json")
	store.SetLibraryPointerPath(secondPointer)
	if !store.OpenInReadOnlyProtection() {
		t.Fatalf("健康库应能进入只读保护模式: %+v", store.CorruptState)
	}
	if !store.IsLibraryReadOnly {
		t.Fatal("应标记只读保护")
	}
	loaded, ok, err := appconfig.LoadLibraryPointer(secondPointer)
	if err != nil || !ok || loaded != filepath.Clean(root) {
		t.Fatalf("只读打开后未记住当前库: root=%q ok=%v err=%v", loaded, ok, err)
	}
	// 旧指针保持不变（本次只更新当前注入的指针文件）
	if old, ok, err := appconfig.LoadLibraryPointer(firstPointer); err != nil || !ok || old != filepath.Clean(root) {
		t.Fatalf("旧指针不应被意外破坏: root=%q ok=%v err=%v", old, ok, err)
	}
}

// TestOfflineStateCoreAPIsNeverPanic 覆盖 db==nil 离线态下全部读写入口：不 panic、返回明确状态/错误。
func TestOfflineStateCoreAPIsNeverPanic(t *testing.T) {
	root := filepath.Join(t.TempDir(), "unplugged", "vault")
	store, pointer := newPointerStore(t)
	writePointer(t, pointer, root)
	if got := store.RestoreLastLibrary(); got != RestoreOffline {
		t.Fatalf("前置离线恢复失败: got %v", got)
	}
	store.baseItems = []model.AssetItem{{
		ID:          "a-1",
		Title:       "离线卡片",
		Kind:        model.AssetKindNote,
		Note:        "内容",
		Tags:        []string{"离线"},
		AspectRatio: 1,
	}}
	store.invalidateSearchCache()

	if items := store.FilterItems(model.ItemQuery{}); len(items) != 1 || items[0].ID != "a-1" {
		t.Fatalf("离线态空查询应返回内存条目: %+v", items)
	}
	if items := store.FilterItems(model.ItemQuery{Text: "离线"}); len(items) != 1 {
		t.Fatalf("离线态关键词检索应退回内存匹配: %+v", items)
	}
	if items := store.FilterItems(model.ItemQuery{UntaggedOnly: true}); len(items) != 0 {
		t.Fatalf("离线态未打标过滤应可用: %+v", items)
	}

	// 关键守卫：外接盘插回（库根可达）但数据库仍未打开时，对账不得提前清除离线标志。
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Reconcile(); err == nil {
		t.Fatal("db==nil 时对账应返回错误")
	}
	if !store.IsLibraryDisconnected || store.DisconnectedPathText != filepath.Clean(root) {
		t.Fatalf("db==nil 时不得提前清除离线标志: disconnected=%v path=%q",
			store.IsLibraryDisconnected, store.DisconnectedPathText)
	}

	if _, ok, err := store.NextOCRJob(); err == nil || ok {
		t.Fatalf("离线态不得领取 OCR 任务: ok=%v err=%v", ok, err)
	}
	if _, ok, err := store.NextThumbJob(); err == nil || ok {
		t.Fatalf("离线态不得领取缩略图任务: ok=%v err=%v", ok, err)
	}
	if err := store.RetryOCR("a-1"); err == nil {
		t.Fatal("离线态 OCR 重试应返回错误")
	}
	if err := store.RetryThumb("a-1"); err == nil {
		t.Fatal("离线态缩略图重试应返回错误")
	}
	if err := store.SetItemOCR("a-1", model.OCRStatus{Kind: model.OCRStatusReady, Text: "x"}); err == nil {
		t.Fatal("离线态写 OCR 应返回错误")
	}

	store.UpdateTitle("a-1", "改名")
	store.UpdateNote("a-1", "改备注")
	store.AddTag("a-1", "新标签")
	store.RemoveTag("a-1", "离线")
	if store.baseItems[0].Title != "离线卡片" || store.baseItems[0].Note != "内容" {
		t.Fatalf("离线态编辑必须零改动: %+v", store.baseItems[0])
	}

	if got := store.DeleteItem("a-1"); got != DeleteFailed {
		t.Fatalf("离线态删除应返回 DeleteFailed: got %v", got)
	}
	store.PendingInPlaceDelete = &PendingInPlaceDelete{ItemID: "a-1", Title: "离线卡片"}
	if got := store.ConfirmPendingInPlaceDelete(); got != DeleteFailed {
		t.Fatalf("离线态确认删除应返回 DeleteFailed: got %v", got)
	}
	store.PendingInPlaceDelete = nil
	if got := store.UndoJustCapturedItem("a-1"); got != JustCapturedUndoFailed {
		t.Fatalf("离线态撤回刚收容应返回失败: got %v", got)
	}
	if item := store.UndoLastDelete(); item != nil {
		t.Fatalf("离线态撤回删除应返回 nil: %+v", item)
	}
	if store.RelinkMissingFile("a-1", filepath.Join(t.TempDir(), "x.png")) {
		t.Fatal("离线态重连文件应返回 false")
	}

	if status, _ := store.BridgeStatus(); status != model.BridgeLibraryDisconnected {
		t.Fatalf("桥接状态应为 disconnected: got %q", status)
	}
	if store.IngestFiles([]string{filepath.Join(t.TempDir(), "a.png")}, false) != nil {
		t.Fatal("离线态收容文件应被拦截")
	}
	if item := store.IngestTextOrURL("https://example.com", false); item != nil {
		t.Fatal("离线态收容文本应被拦截")
	}
	store.Close()
	if store.IsDatabaseOpen() {
		t.Fatal("Close 后不得残留连接")
	}
}
