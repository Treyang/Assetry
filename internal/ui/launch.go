package appui

import (
	"log"

	"assetry/internal/core"
)

// restoreLastLibraryOnLaunch 在应用就绪后尝试恢复上次资产库，并按结果决定首屏。
// 返回值表示恢复流程是否已接管首屏展示（false 时按既有 ShowOnboardingWindow 逻辑走）。
// ForceOnboarding 由调用方跳过本函数，但仍需保证「不删除指针」。
func (a *AppController) restoreLastLibraryOnLaunch() bool {
	if a.store == nil {
		return false
	}
	outcome := a.store.RestoreLastLibrary()
	switch outcome {
	case core.RestoreMounted:
		a.onLibraryBound()
		return true

	case core.RestoreOffline:
		// 目录不可达：主窗离线只读态，绝不建库；不做选中项同步之外的任何写操作。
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
