package appui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/appconfig"
	"assetry/internal/core/libfs"
)

// newLaunchTestController 创建只含 store/view 的控制器，不依赖真实窗口。
func newLaunchTestController(t *testing.T, pointerPath string) *AppController {
	t.Helper()
	store := core.NewLibraryStore()
	store.SetLibraryPointerPath(pointerPath)
	t.Cleanup(func() { store.Close() })
	ctrl := &AppController{
		store:   store,
		view:    NewViewState(),
		bitmaps: newBitmapCache(),
	}
	store.SetNotifier(ctrl)
	return ctrl
}

// writeLaunchPointer 用正式落盘函数写入上次库指针。
func writeLaunchPointer(t *testing.T, path, root string) {
	t.Helper()
	if err := appconfig.SaveLibraryPointer(path, root, time.UnixMilli(1764700000000)); err != nil {
		t.Fatalf("写入测试指针失败: %v", err)
	}
}

// TestRestoreLastLibraryOnLaunchMounted 验证启动恢复成功时直接进主窗。
func TestRestoreLastLibraryOnLaunchMounted(t *testing.T) {
	root := filepath.Join(t.TempDir(), "lib")
	if err := libfs.PrepareLibraryStructure(libfs.NewLibraryLocation(root)); err != nil {
		t.Fatal(err)
	}
	pointer := filepath.Join(t.TempDir(), "config", "assetry", "last-library.json")
	writeLaunchPointer(t, pointer, root)
	ctrl := newLaunchTestController(t, pointer)

	if !ctrl.restoreLastLibraryOnLaunch() {
		t.Fatal("已挂载上次库时恢复流程应接管首屏")
	}
	if !ctrl.store.HasActiveLibrary() || !ctrl.store.IsDatabaseOpen() {
		t.Fatalf("应已挂库: active=%v db=%v", ctrl.store.HasActiveLibrary(), ctrl.store.IsDatabaseOpen())
	}
	if ctrl.store.ShowOnboardingWindow {
		t.Fatal("恢复成功不应再展示引导窗")
	}
}

// TestRestoreLastLibraryOnLaunchNoneKeepsOnboarding 验证没有指针时保持引导窗。
func TestRestoreLastLibraryOnLaunchNoneKeepsOnboarding(t *testing.T) {
	ctrl := newLaunchTestController(t, filepath.Join(t.TempDir(), "config", "assetry", "last-library.json"))
	if ctrl.restoreLastLibraryOnLaunch() {
		t.Fatal("无指针时不应接管首屏")
	}
	if !ctrl.store.ShowOnboardingWindow || ctrl.store.HasActiveLibrary() {
		t.Fatal("无指针应保持引导窗且未挂库")
	}
}

// TestRestoreLastLibraryOnLaunchNotLibraryKeepsOnboarding 验证目录还在但无索引时回引导窗、零建库。
func TestRestoreLastLibraryOnLaunchNotLibraryKeepsOnboarding(t *testing.T) {
	root := filepath.Join(t.TempDir(), "empty")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	pointer := filepath.Join(t.TempDir(), "config", "assetry", "last-library.json")
	writeLaunchPointer(t, pointer, root)
	ctrl := newLaunchTestController(t, pointer)

	if !ctrl.restoreLastLibraryOnLaunch() {
		t.Fatal("无索引目录也应由恢复流程接管首屏（回引导窗）")
	}
	if !ctrl.store.ShowOnboardingWindow {
		t.Fatal("应回引导窗")
	}
	if !strings.Contains(ctrl.store.OnboardingErrorMessage, "未找到 assetry 索引") {
		t.Fatalf("应提示未找到索引: got %q", ctrl.store.OnboardingErrorMessage)
	}
	if _, err := os.Stat(filepath.Join(root, libfs.MetaDirName)); !os.IsNotExist(err) {
		t.Fatalf("绝不自动建库: %v", err)
	}
}

// TestRescanLibraryReconnectsAfterOfflineLaunch 验证启动失联后插回磁盘点「重新检测」能真正挂载恢复。
func TestRescanLibraryReconnectsAfterOfflineLaunch(t *testing.T) {
	root := filepath.Join(t.TempDir(), "unplugged", "vault")
	pointer := filepath.Join(t.TempDir(), "config", "assetry", "last-library.json")
	writeLaunchPointer(t, pointer, root)
	ctrl := newLaunchTestController(t, pointer)

	if !ctrl.restoreLastLibraryOnLaunch() {
		t.Fatal("失联库应由恢复流程接管首屏")
	}
	if !ctrl.store.IsLibraryDisconnected || ctrl.store.IsDatabaseOpen() {
		t.Fatalf("启动失联应进离线只读态: disconnected=%v db=%v",
			ctrl.store.IsLibraryDisconnected, ctrl.store.IsDatabaseOpen())
	}
	if ctrl.disconnectedLibraryPath() != filepath.Clean(root) {
		t.Fatalf("离线路径应可回填: got %q", ctrl.disconnectedLibraryPath())
	}

	// 1) 外接盘还没插回：重新检测必须停留在离线态并给出白话提示，不 panic。
	ctrl.rescanLibrary()
	if !ctrl.store.IsLibraryDisconnected || !strings.Contains(ctrl.view.MainBannerToast, "重新连接资产库失败") {
		t.Fatalf("盘未插回时应保持离线并提示失败: disconnected=%v toast=%q",
			ctrl.store.IsLibraryDisconnected, ctrl.view.MainBannerToast)
	}

	// 2) 插回外接盘（库结构还在）：重新检测应重新挂载并恢复在线。
	if err := libfs.PrepareLibraryStructure(libfs.NewLibraryLocation(root)); err != nil {
		t.Fatalf("模拟插回磁盘失败: %v", err)
	}
	ctrl.rescanLibrary()
	if ctrl.store.IsLibraryDisconnected {
		t.Fatalf("插回后应清除离线标志: %q", ctrl.view.MainBannerToast)
	}
	if !ctrl.store.IsDatabaseOpen() || !ctrl.store.HasActiveLibrary() {
		t.Fatalf("插回后应真正挂载并打开数据库: db=%v active=%v",
			ctrl.store.IsDatabaseOpen(), ctrl.store.HasActiveLibrary())
	}
	if ctrl.store.ShowOnboardingWindow {
		t.Fatal("恢复挂载后必须留在主窗")
	}
	if !strings.Contains(ctrl.view.MainBannerToast, "重新扫描完成") {
		t.Fatalf("重新挂载后应继续对账并汇总: got %q", ctrl.view.MainBannerToast)
	}
}

// TestForceOnboardingSkipsRestoreAndPreservesPointer 验证 --onboarding 跳过恢复且不删除指针文件。
func TestForceOnboardingSkipsRestoreAndPreservesPointer(t *testing.T) {
	root := filepath.Join(t.TempDir(), "lib")
	if err := libfs.PrepareLibraryStructure(libfs.NewLibraryLocation(root)); err != nil {
		t.Fatal(err)
	}
	pointer := filepath.Join(t.TempDir(), "config", "assetry", "last-library.json")
	writeLaunchPointer(t, pointer, root)
	before, err := os.ReadFile(pointer)
	if err != nil {
		t.Fatalf("读取指针原文失败: %v", err)
	}

	ctrl := newLaunchTestController(t, pointer)
	ctrl.opts.ForceOnboarding = true
	if ctrl.restoreLastLibraryOnLaunch() {
		t.Fatal("ForceOnboarding=true 时应跳过启动恢复")
	}
	if ctrl.store.HasActiveLibrary() || !ctrl.store.ShowOnboardingWindow {
		t.Fatalf("ForceOnboarding=true 应保持引导窗且未挂库: active=%v onboarding=%v",
			ctrl.store.HasActiveLibrary(), ctrl.store.ShowOnboardingWindow)
	}
	after, err := os.ReadFile(pointer)
	if err != nil {
		t.Fatalf("指针文件不应被删除: %v", err)
	}
	if string(after) != string(before) {
		t.Fatalf("指针文件内容不应被改动:\ngot:  %s\nwant: %s", after, before)
	}
}
