package appui

import (
	"fmt"

	"assetry/internal/core"
	"github.com/egoist/mygo/ui"
)

// renderOnboardingView 渲染首次启动及切换库的目录路径引导窗（`560 pt` 宽，浅色极简美学）。
func (a *AppController) renderOnboardingView(c *ui.Context) {
	c.SetTheme(lightTheme())
	tb := c.TitleBar()
	topPad := max(float32(28), tb.Height+8)

	ui.Column(c).Fill().Background(ColorWhite).Padding(topPad, 28, 24, 28).Gap(18).Children(func() {
		// 标题栏可拖拽区域 + 头部品牌标识
		ui.Row(c).Gap(12).AlignItems(ui.Center).DragWindow().Children(func() {
			ui.Box(c).Size(36, 36).Radius(10).Background(ColorNotchBlack).Draw(func(p *ui.Painter, r ui.Rect) {
				p.Stroke(ui.Rect{X: r.X + 8, Y: r.Y + 10, W: 20, H: 16}, ColorNotchTeal, 4, 1.8)
				p.Fill(ui.Rect{X: r.X + 12, Y: r.Y + 10, W: 12, H: 4}, ColorNotchTeal, 2)
			})
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, "欢迎使用 assetry").FontSize(19).Bold().TextColor(ColorTextPrimary)
				ui.Text(c, "轻盈本地灵感库 · 顶部刘海秒收秒取（MyGo 原生 GPU 渲染）").FontSize(12).TextColor(ColorTextMuted)
			})
			if a.store.HasActiveLibrary() {
				btn := ui.Box(c.Key("back-main")).Padding(6, 12).Radius(8).Background(ColorInputBg).Border(1, ColorInputBorder).Cursor(ui.CursorPointer)
				if btn.Clicked() {
					a.store.ShowOnboardingWindow = false
					a.showMainWindow()
				}
				btn.Children(func() {
					ui.Text(c, "返回主窗").FontSize(12).TextColor(ColorTextPrimary)
				})
			}
		})

		ui.Text(c, "所有原图与 assetry.sqlite 索引库都只会放进选定的这一个文件夹里，不藏进系统隐蔽目录，拷走整个文件夹就能搬家。").
			FontSize(12.5).LineHeight(1.45).Wrap().TextColor(ColorTextSecondary)

		// 错误提示横幅
		if a.store.OnboardingErrorMessage != "" {
			ui.Column(c).FillWidth().Padding(12).Gap(4).Radius(10).Background(ColorDangerBg).Border(1, ColorDangerBorder).Children(func() {
				ui.Text(c, "当前目录暂不可用").FontSize(12.5).Bold().TextColor(ColorDangerText)
				ui.Text(c, a.store.OnboardingErrorMessage).FontSize(12).Wrap().TextColor(ColorDangerAccent)
			})
		}

		// 非空目录二次确认卡 OR 常规选择入口
		if a.store.PendingNonEmptyConfirmPath != "" {
			a.renderNonEmptyConfirmCard(c)
		} else {
			a.renderOnboardingMainActions(c)
		}

		// 最近切库记录
		if len(a.store.RecentLocations) > 0 {
			ui.Column(c).FillWidth().Gap(6).Children(func() {
				ui.Text(c, "最近切换过的目录").FontSize(11.5).Bold().TextColor(ColorTextMuted)
				for _, loc := range a.store.RecentLocations {
					loc := loc
					row := ui.Row(c.Key("recent-"+loc.RootPath)).FillWidth().Padding(7, 10).Gap(8).AlignItems(ui.Center).
						Radius(8).Background(ColorSidebarSurface).Cursor(ui.CursorPointer)
					if row.Hovered() {
						row.Background(ColorInputBg)
					}
					if row.Clicked() {
						if a.store.SelectDirectory(loc.RootPath, false) {
							a.onLibraryBound()
						}
					}
					row.Children(func() {
						ui.Text(c, loc.DisplayName()).FontSize(12.5).Bold().TextColor(ColorTextPrimary)
						ui.Text(c, loc.RootPath).FontSize(11).TextColor(ColorTextMuted).TruncateMiddle().Grow(1)
					})
				}
			})
		}

		ui.Box(c).Grow(1)

		ui.Text(c, "v0.1 UI 原型期：Go (mygo) 原生桌面壳 + 独立 Swift Apple Vision OCR Helper（尚未落盘 SQLite）。").
			FontSize(11).Wrap().TextColor(ColorTextMuted)
	})
}

func (a *AppController) renderNonEmptyConfirmCard(c *ui.Context) {
	path := a.store.PendingNonEmptyConfirmPath
	ui.Column(c).FillWidth().Padding(14).Gap(10).Radius(12).Background(ColorWarnBg).Border(1, ColorWarnBorder).Children(func() {
		ui.Text(c, fmt.Sprintf("这个文件夹里已有 %d 项其他文件", a.store.PendingNonEmptyItemCount)).
			FontSize(14).Bold().TextColor(ColorTextPrimary)
		ui.Text(c, fmt.Sprintf("「%s」不是空的（也不含已有 assetry 库）。为防和原有文件混在一块，建议在它里面新建子目录 %s。", path, core.RecommendedSubfolderName)).
			FontSize(12).LineHeight(1.4).Wrap().TextColor(ColorTextSecondary)

		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			recBtn := ui.Box(c.Key("rec-sub")).Grow(1).Padding(8, 12).Radius(8).Background(ColorTeal).Center().Cursor(ui.CursorPointer)
			if recBtn.Clicked() {
				if a.store.CreateRecommendedSubfolderAndBind(path) {
					a.onLibraryBound()
				}
			}
			recBtn.Children(func() {
				ui.Text(c, "新建 assetry-library 并挂载（推荐）").FontSize(12).Bold().TextColor(ColorWhite)
			})

			useBtn := ui.Box(c.Key("use-direct")).Padding(8, 12).Radius(8).Background(ColorWhite).Border(1, ColorInputBorder).Cursor(ui.CursorPointer)
			if useBtn.Clicked() {
				if a.store.SelectDirectory(path, true) {
					a.onLibraryBound()
				}
			}
			useBtn.Children(func() {
				ui.Text(c, "仍直接使用").FontSize(12).TextColor(ColorTextPrimary)
			})

			reBtn := ui.Box(c.Key("re-pick")).Padding(8, 10).Radius(8).Cursor(ui.CursorPointer)
			if reBtn.Clicked() {
				a.store.CancelPendingNonEmptyConfirmation()
				a.chooseLibraryFolderAsync()
			}
			reBtn.Children(func() {
				ui.Text(c, "重新选").FontSize(12).TextColor(ColorTextMuted)
			})
		})
	})
}

func (a *AppController) renderOnboardingMainActions(c *ui.Context) {
	ui.Column(c).FillWidth().Gap(10).Children(func() {
		// 主卡片：选择本地文件夹
		pickCard := ui.Row(c.Key("pick-folder")).FillWidth().Padding(14).Gap(14).AlignItems(ui.Center).
			Radius(12).Background(ColorSidebarSurface).Border(1.5, ColorTeal.Alpha(0.45)).Cursor(ui.CursorPointer)
		if pickCard.Hovered() {
			pickCard.Background(ColorTeal.Alpha(0.06))
		}
		if pickCard.Clicked() {
			a.chooseLibraryFolderAsync()
		}
		pickCard.Children(func() {
			ui.Box(c).Size(40, 40).Radius(9).Background(ColorTeal.Alpha(0.14)).Center().Children(func() {
				ui.Text(c, "库").FontSize(15).Bold().TextColor(ColorTeal)
			})
			ui.Column(c).Grow(1).Gap(3).Children(func() {
				ui.Text(c, "选择本地文件夹作为资产库").FontSize(14).Bold().TextColor(ColorTextPrimary)
				ui.Text(c, "可选全新空文件夹，或直接打开已迁移过来的旧库目录").FontSize(12).TextColor(ColorTextMuted)
			})
			ui.Text(c, "›").FontSize(18).TextColor(ColorTextMuted)
		})

		// 次卡片：先逛逛内置示例体验库
		demoCard := ui.Row(c.Key("open-demo")).FillWidth().Padding(14).Gap(14).AlignItems(ui.Center).
			Radius(12).Background(ColorWhite).Border(1, ColorInputBorder).Cursor(ui.CursorPointer)
		if demoCard.Hovered() {
			demoCard.Background(ColorSidebarSurface)
		}
		if demoCard.Clicked() {
			a.store.OpenDemoLibrary()
			a.onLibraryBound()
		}
		demoCard.Children(func() {
			ui.Box(c).Size(40, 40).Radius(9).Background(ColorTextPrimary.Alpha(0.06)).Center().Children(func() {
				ui.Text(c, "✦").FontSize(16).TextColor(ColorTextPrimary)
			})
			ui.Column(c).Grow(1).Gap(3).Children(func() {
				ui.Text(c, "先逛逛内置示例体验库").FontSize(14).Bold().TextColor(ColorTextPrimary)
				ui.Text(c, "无需建目录，立即载入 10 条图文/Prompt 原型灵感体验刘海与瀑布流").FontSize(12).TextColor(ColorTextMuted)
			})
			ui.Text(c, "→").FontSize(15).TextColor(ColorTextMuted)
		})
	})
}
