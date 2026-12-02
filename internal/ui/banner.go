package appui

import "time"

const deleteBannerDismissDelay = 3 * time.Second

// deleteBannerTimer 安排延迟回调；单测替换它直接驱动回调，避免真实等待三秒。
var deleteBannerTimer = func(d time.Duration, fn func()) { time.AfterFunc(d, fn) }

// scheduleDeleteBannerDismiss 仅在删除成功提示出现时安排三秒自动关闭。
// 令牌递增：新删除生成新令牌，旧定时器到期时令牌不匹配就不误关新提示。
// 删除成功以外的提示（错误、待确认、恢复结果）不调用本方法，因此不会自动消失。
func (a *AppController) scheduleDeleteBannerDismiss() {
	token := a.bannerDismissGeneration.Add(1)
	banner := a.view.MainBannerToast
	if banner == "" {
		return
	}
	deleteBannerTimer(deleteBannerDismissDelay, func() {
		apply := func() {
			if a.bannerDismissGeneration.Load() == token && a.view.MainBannerToast == banner {
				a.view.MainBannerToast = ""
				a.invalidateAll()
			}
		}
		if a.mainWin != nil {
			a.mainWin.Update(apply)
		} else {
			apply()
		}
	})
}

// dismissBanner 用户手动关闭提示条：清文案并递增令牌，使已有自动关闭定时器失效。
func (a *AppController) dismissBanner() {
	a.bannerDismissGeneration.Add(1)
	a.view.MainBannerToast = ""
	a.invalidateAll()
}

// undoDeleteAndRefresh 统一 Cmd+Z 与提示条「撤回」按钮的撤回路径。
// 撤回结果提示（已恢复/撤回未完成）属于结果类信息，不安排自动消失。
func (a *AppController) undoDeleteAndRefresh() {
	if restored := a.store.UndoLastDelete(); restored != nil {
		a.view.AfterUndo(*restored)
	}
	a.invalidateAll()
	a.pumpOCR()
	a.pumpThumb()
}
