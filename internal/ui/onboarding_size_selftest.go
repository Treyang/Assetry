//go:build assetry_selftest

package appui

import (
	"fmt"

	"assetry/internal/core"
	"github.com/egoist/mygo"
)

// RunOnboardingSizeSelfTest 仅测试专用构建调用：
// 在真实 mygo 主循环里创建引导窗，先缩成 93×97 复现故障，
// 再走生产 showOnboardingWindow 路径恢复并断言尺寸 560×410。
// 返回 nil 表示修复生效；否则报错说明失败原因。
func RunOnboardingSizeSelfTest() error {
	if err := runOnboardingSizeCheck(); err != nil {
		return fmt.Errorf("引导窗尺寸自检失败: %w", err)
	}
	return nil
}

func runOnboardingSizeCheck() error {
	var testErr error
	mygo.App.WhenReady(func() {
		ctrl := &AppController{store: core.NewLibraryStore(), view: NewViewState()}
		defer ctrl.store.Close()

		// 创建真实引导窗（隐藏）
		ctrl.onboardingWin = mygo.NewWindow(mygo.WindowOptions{
			Title:           "assetry · 选择本地资产库",
			Width:           560,
			Height:          410,
			DisableResize:   true,
			TitleBarStyle:   mygo.TitleBarHiddenInset,
			BackgroundColor: "#FFFFFF",
			Hidden:          true,
			Content:         nil, // 自测不渲染真实 UI，避免依赖完整视图
		})
		defer ctrl.onboardingWin.Destroy()

		// 步骤 1：把窗口缩成 93×97 复现故障
		ctrl.onboardingWin.SetSize(93, 97)
		w, h := ctrl.onboardingWin.Size()
		if w != 93 || h != 97 {
			testErr = fmt.Errorf("步骤1失败：期望 93x97，实际 %dx%d", w, h)
			mygo.App.Quit()
			return
		}

		// 步骤 2：调用生产 showOnboardingWindow（应强制恢复尺寸）
		ctrl.showOnboardingWindow()
		w, h = ctrl.onboardingWin.Size()
		if w != 560 || h != 410 {
			testErr = fmt.Errorf("步骤2失败：showOnboardingWindow 未恢复尺寸，期望 560x410，实际 %dx%d", w, h)
			mygo.App.Quit()
			return
		}

		// 成功
		mygo.App.Quit()
	})

	if err := mygo.App.Run(); err != nil {
		return fmt.Errorf("应用主循环启动失败: %w", err)
	}
	return testErr
}
