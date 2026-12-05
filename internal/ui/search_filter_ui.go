package appui

import (
	"fmt"
	"slices"
	"strings"

	"assetry/internal/core/model"
	"github.com/egoist/mygo/ui"
)

const (
	maxVisibleExtChips = 6
	maxVisibleTagChips = 6
)

// renderSearchKindGroupTrigger 渲染搜索框最左侧固定的 6 大类型下拉触发按钮（仅非纯收藏夹或开启跨空间时显示）。
func (a *AppController) renderSearchKindGroupTrigger(c *ui.Context) {
	if a.store == nil || !a.store.IsHubMode() {
		return
	}
	if a.view.SidebarFilter.Kind == model.FilterCollections && !a.view.SearchAllSpaces {
		return
	}
	label := a.view.SearchKindGroup.DisplayName()
	active := a.view.SearchKindGroup != model.KindGroupAll
	bg := ColorSoft
	fg := ColorTextSecondary
	if active {
		bg = ColorAccentSoft
		fg = ColorAccent
	}
	btn := ui.Row(c.Key("search-kind-trigger")).Padding(3, 7).Gap(3).AlignItems(ui.Center).
		Radius(6).Background(bg).Shrink(0).Cursor(ui.CursorPointer).Tooltip("按 6 大类型筛选")
	if btn.Clicked() {
		a.isKindGroupMenuOpen = !a.isKindGroupMenuOpen
	}
	btn.Children(func() {
		t := ui.Text(c, label).FontSize(fs(11)).TextColor(fg).NoWrap()
		if active {
			t.Bold()
		}
		ui.Text(c, "⌄").FontSize(fs(10)).TextColor(fg).NoWrap()
	})
}

// renderSearchScopeToggle 渲染搜索框右侧的作用域切换胶囊（当前范围 ↔ 全部空间，快捷键 ⌘⇧F）。
func (a *AppController) renderSearchScopeToggle(c *ui.Context) {
	if a.store == nil || !a.store.IsHubMode() {
		return
	}
	allSpaces := a.view.SearchAllSpaces
	label := "当前"
	bg := ColorSoft
	fg := ColorTextMuted
	if allSpaces {
		label = "全部空间"
		bg = ColorAccentSoft
		fg = ColorAccent
	}
	btn := ui.Box(c.Key("search-scope-toggle")).Padding(2, 6).Radius(5).Background(bg).Shrink(0).
		Cursor(ui.CursorPointer).Tooltip("切换检索范围：当前位置 / 全部空间 (⌘⇧F)")
	if btn.Clicked() {
		a.view.ToggleCrossSpaceSearch()
		a.view.SyncSelectionAfterReload(a.store)
	}
	btn.Children(func() {
		t := ui.Text(c, label).FontSize(fs(10)).TextColor(fg).NoWrap()
		if allSpaces {
			t.Bold()
		}
	})
}

// renderKindGroupDropdownOverlay 渲染 6 大类型下拉菜单覆层（点击任一项即切换并关闭菜单）。
func (a *AppController) renderKindGroupDropdownOverlay(c *ui.Context) {
	if !a.isKindGroupMenuOpen {
		return
	}
	backdrop := ui.Box(c.Key("kind-menu-backdrop")).Fill().Background(ui.Transparent)
	if backdrop.Clicked() {
		a.isKindGroupMenuOpen = false
	}
	backdrop.Children(func() {
		ui.Column(c.Key("kind-menu-card")).Absolute().Top(ToolbarHeight+4).Right(156).
			Width(156).Padding(6).Gap(2).Radius(10).Background(ColorWhite).Border(1, ColorLine).Children(func() {
			options := append([]model.KindGroup{model.KindGroupAll}, model.AllKindGroups()...)
			for _, g := range options {
				g := g
				selected := a.view.SearchKindGroup == g
				bg := ui.Transparent
				fg := ColorTextPrimary
				if selected {
					bg = ColorAccentSoft
					fg = ColorAccent
				}
				row := ui.Row(c.Key("kind-opt-"+string(g))).FillWidth().Padding(6, 10).Gap(6).AlignItems(ui.Center).
					Radius(7).Background(bg).Cursor(ui.CursorPointer)
				if !selected && row.Hovered() {
					row.Background(ColorSoft)
				}
				if row.Clicked() {
					if a.view.SearchKindGroup != g {
						a.view.SearchKindGroup = g
						a.view.SearchExts = nil
						a.view.SearchShowMoreExts = false
					}
					a.isKindGroupMenuOpen = false
					a.view.SyncSelectionAfterReload(a.store)
				}
				row.Children(func() {
					t := ui.Text(c, g.DisplayName()).FontSize(fs(12)).TextColor(fg).Grow(1).NoWrap()
					if selected {
						t.Bold()
					}
					if selected {
						ui.Text(c, "✓").FontSize(fs(11)).Bold().TextColor(ColorAccent)
					}
				})
			}
		})
	})
}

// renderSecondaryFilterBar 在选定大类、启用二级过滤或开启跨空间检索时，在工具栏下方动态浮现第二行筛选条：
// 仅展示当前作用域下真实存在的文件格式（超 6 个折叠「更多」）与前 6 个高频标签，点选即实时组合检索。
func (a *AppController) renderSecondaryFilterBar(c *ui.Context) {
	if a.store == nil || !a.store.IsHubMode() {
		return
	}
	if !a.view.ShouldShowSecondaryFilterBar() {
		return
	}

	exts := a.view.AvailableExtsForScope(a.store)
	tags := a.view.TopTagsForScope(a.store, maxVisibleTagChips)

	ui.Column(c.Key("secondary-filter-bar")).FillWidth().Background(ColorPaper).Children(func() {
		ui.Row(c).FillWidth().Padding(7, 16).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			if a.view.SearchAllSpaces {
				ui.Box(c).Padding(3, 8).Radius(10).Background(ColorAccent).Shrink(0).Children(func() {
					ui.Text(c, "跨空间检索 (⌘⇧F)").FontSize(fs(10.5)).Bold().TextColor(ColorAccentText).NoWrap()
				})
			}

			// 格式 chips（超 6 个折叠「更多」）
			if len(exts) > 0 {
				ui.Text(c, "格式").FontSize(fs(10.5)).Bold().TextColor(ColorTextMuted).NoWrap()
				limit := len(exts)
				if !a.view.SearchShowMoreExts && limit > maxVisibleExtChips {
					limit = maxVisibleExtChips
				}
				for _, ec := range exts[:limit] {
					ec := ec
					active := slices.Contains(a.view.SearchExts, ec.Ext)
					bg, bdr, fg := ColorSurface, ColorLine, ColorTextSecondary
					if active {
						bg, bdr, fg = ColorAccentSoft, ColorAccent, ColorAccent
					}
					chip := ui.Row(c.Key("fext-"+ec.Ext)).Padding(3, 8).Gap(4).AlignItems(ui.Center).
						Radius(11).Background(bg).Border(1, bdr).Cursor(ui.CursorPointer)
					if chip.Clicked() {
						a.view.ToggleSearchExt(ec.Ext)
						a.view.SyncSelectionAfterReload(a.store)
					}
					chip.Children(func() {
						t := ui.Text(c, ec.Label).FontSize(fs(10.5)).TextColor(fg).NoWrap()
						if active {
							t.Bold()
						}
						ui.Text(c, fmt.Sprintf("%d", ec.Count)).FontSize(fs(9.5)).TextColor(ColorTextLight).NoWrap()
					})
				}
				if len(exts) > maxVisibleExtChips {
					moreLbl := fmt.Sprintf("更多 (+%d)", len(exts)-maxVisibleExtChips)
					if a.view.SearchShowMoreExts {
						moreLbl = "收起格式"
					}
					moreBtn := ui.Box(c.Key("fext-more")).Padding(3, 8).Radius(11).
						Background(ColorSoft).Border(1, ColorLine).Cursor(ui.CursorPointer)
					if moreBtn.Clicked() {
						a.view.SearchShowMoreExts = !a.view.SearchShowMoreExts
					}
					moreBtn.Children(func() {
						ui.Text(c, moreLbl).FontSize(fs(10.5)).Bold().TextColor(ColorTextSecondary).NoWrap()
					})
				}
			}

			// 高频子标签 chips（前 6 个，AND 组合）
			if len(tags) > 0 {
				if len(exts) > 0 {
					ui.Box(c).Width(1).Height(14).Background(ColorLine).Shrink(0)
				}
				ui.Text(c, "标签").FontSize(fs(10.5)).Bold().TextColor(ColorTextMuted).NoWrap()
				for _, tc := range tags {
					tc := tc
					active := slices.Contains(a.view.SearchTags, tc.Tag)
					bg, bdr, fg := ColorSurface, ColorLine, ColorTextSecondary
					if active {
						bg, bdr, fg = ColorAccentSoft, ColorAccent, ColorAccent
					}
					chip := ui.Row(c.Key("ftag-"+tc.Tag)).Padding(3, 8).Gap(3).AlignItems(ui.Center).
						Radius(11).Background(bg).Border(1, bdr).Cursor(ui.CursorPointer)
					if chip.Clicked() {
						a.view.ToggleSearchTag(tc.Tag)
						a.view.SyncSelectionAfterReload(a.store)
					}
					chip.Children(func() {
						t := ui.Text(c, "#"+tc.Tag).FontSize(fs(10.5)).TextColor(fg).NoWrap()
						if active {
							t.Bold()
						}
						ui.Text(c, fmt.Sprintf("%d", tc.Count)).FontSize(fs(9.5)).TextColor(ColorTextLight).NoWrap()
					})
				}
			}

			if len(exts) == 0 && len(tags) == 0 && a.view.SearchKindGroup != model.KindGroupAll {
				ui.Text(c, fmt.Sprintf("当前范围下暂无「%s」文件", a.view.SearchKindGroup.DisplayName())).
					FontSize(fs(11)).TextColor(ColorTextMuted)
			}

			ui.Box(c).Grow(1).MinWidth(0)

			if a.view.HasActiveSecondaryFilters() || strings.TrimSpace(a.view.SearchQuery) != "" {
				clrBtn := ui.Box(c.Key("secondary-filter-clear")).Padding(3, 9).Radius(8).
					Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer).Shrink(0)
				if clrBtn.Clicked() {
					a.view.ClearSearchFilters()
					a.view.SyncSelectionAfterReload(a.store)
				}
				clrBtn.Children(func() {
					ui.Text(c, "清空筛选").FontSize(fs(10.5)).Bold().TextColor(ColorTextSecondary).NoWrap()
				})
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(ColorSidebarDivider)
	})
}
