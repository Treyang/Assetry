package appui

import (
	"log"

	"assetry/internal/core"
	"assetry/internal/core/model"
)

// launchHubOnStart 是 014/015 默认启动入口：取消前置选库引导窗，静默初始化 ~/assetry/（或已迁移的数据目录），
// 直进三栏主窗口并默认展示「资产」总览页（可一键切「全部」与默认全库检索）；若 hub.sqlite 损坏也在主窗内嵌损坏恢复卡。
func (a *AppController) launchHubOnStart(customDataDir string) bool {
	if a.store == nil || a.opts.ForceOnboarding {
		return false
	}
	err := a.store.OpenHub(customDataDir)
	// Hub 模式默认启动主页保持为「资产」页（仅显示正式资产；侧栏与顶栏均可一键切「全部」）
	a.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterAssets}
	if err != nil {
		log.Printf("assetry/hub: 打开统一数据目录失败: %v", err)
		if !a.store.CorruptState.IsActive {
			a.view.MainBannerToast = "打开数据目录失败：" + err.Error()
		}
		a.showMainWindow()
		a.syncNotchWindowBounds()
		a.invalidateAll()
		return true
	}

	// 检测是否存在待迁移的旧版 V3 单库（仅做轻量路径探测，绝不写旧库）
	if legacyDir, ok := a.store.DetectPendingLegacyLibrary(); ok {
		a.pendingLegacyDir = legacyDir
		a.legacyBannerDismissed = false
	} else {
		a.pendingLegacyDir = ""
	}

	a.onLibraryBound()
	if a.shouldLaunchVueShell() {
		a.showVueMainWindow()
	}
	a.scanAllMountsAsync()
	return true
}

// restoreLastLibraryOnLaunch 在应用就绪后尝试恢复上次资产库，并按结果决定首屏。
// 返回值表示恢复流程是否已接管首屏展示（false 时按既有 ShowOnboardingWindow 逻辑走）。
// ForceOnboarding 由调用方跳过本函数，但仍需保证「不删除指针」。
func (a *AppController) restoreLastLibraryOnLaunch() bool {
	if a.store == nil || a.opts.ForceOnboarding {
		return false
	}
	outcome := a.store.RestoreLastLibrary()
	switch outcome {
	case core.RestoreMounted:
		a.onLibraryBound()
		return true

	case core.RestoreOffline:
		// 目录不可达：主窗离线只读态，绝不建库；离线态故意不调用 pumpOCR/pumpThumb，
		// 待插回磁盘并点击重新检测挂载后由 onLibraryBound 接管后台队列。
		a.showMainWindow()
		a.view.SyncSelectionAfterReload(a.store)
		a.syncNotchWindowBounds()
		a.invalidateAll()
		return true

	case core.RestoreNotLibrary, core.RestoreFailed:
		// 目录还在但没有索引 / 不可读写 / 不是文件夹 / 数据库损坏：回引导窗展示白话错误。
		a.showOnboardingWindow()
		return true

	default:
		log.Printf("assetry/library: 未找到可恢复的上次资产库，保持引导窗")
		return false
	}
}
