package appui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/model"
	"github.com/egoist/mygo/ui"
)

const (
	maxVisibleExtChips = 6
	maxVisibleTagChips = 6
)

// renderSearchKindGroupTrigger 渲染搜索框最左侧固定的 6 大类型下拉触发按钮（纯收藏夹未走全库检索时隐藏）。
func (a *AppController) renderSearchKindGroupTrigger(c *ui.Context) {
	if a.store == nil || !a.store.IsHubMode() {
		return
	}
	if a.view.SidebarFilter.Kind == model.FilterCollections && !a.view.IsFullLibrarySearchActive(a.store) {
		return
	}
	label := "类型"
	active := a.view.SearchKindGroup != model.KindGroupAll
	if active {
		label = a.view.SearchKindGroup.DisplayName()
	}
	bg := ColorSoft
	fg := ColorTextSecondary
	if active {
		bg = ColorAccentSoft
		fg = ColorAccent
	}
	btn := ui.Row(c.Key("search-kind-trigger")).Padding(2, 6).Gap(2).AlignItems(ui.Center).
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
	ui.Popover(c.Key("search-kind-popover"), btn, &a.isKindGroupMenuOpen, func() {
		a.renderKindGroupDropdownMenu(c)
	})
}

// currentScopeCapsuleLabel 返回当前局部范围在搜索胶囊里展示的短名称。
func (a *AppController) currentScopeCapsuleLabel() string {
	switch a.view.SidebarFilter.Kind {
	case model.FilterByMount:
		if a.store != nil {
			if m, ok := a.store.MountByUID(a.view.SidebarFilter.MountUID); ok && strings.TrimSpace(m.DisplayName) != "" {
				return truncateRunes(m.DisplayName, 10)
			}
		}
		return "当前目录"
	case model.FilterCollections:
		if p := strings.TrimSpace(a.view.SidebarFilter.Platform); p != "" {
			if spec, ok := model.PlatformInfo(p); ok && spec.DisplayName != "" {
				return spec.DisplayName
			}
		}
		return "收藏夹"
	case model.FilterAssets:
		return "仅看精选"
	case model.FilterUntagged:
		return "未打标"
	case model.FilterByTag:
		return "#" + truncateRunes(a.view.SidebarFilter.Tag, 10)
	default:
		return "当前范围"
	}
}

// renderSearchScopeToggle 在局部范围浏览并搜索时，于搜索框右侧渲染可一键切换/点删的范围胶囊：
//   - 默认 SearchScopePinned=false（输入关键词自动全库检索含收藏夹），显示轻按钮「仅限当前」；
//   - 锁定 SearchScopePinned=true 时，显示可点击删除的胶囊「仅限:<范围> ×」，点 × 立即解除回到全库检索。
func (a *AppController) renderSearchScopeToggle(c *ui.Context) {
	if a.store == nil || !a.store.IsHubMode() || !a.view.IsLocalScope(a.store) {
		return
	}
	hasQueryOrTags := strings.TrimSpace(a.view.SearchQuery) != "" || len(a.view.SearchTags) > 0
	if !hasQueryOrTags && !a.view.SearchScopePinned {
		return
	}
	scopeLabel := a.currentScopeCapsuleLabel()
	if a.view.SearchScopePinned {
		pill := ui.Row(c.Key("search-scope-pill")).Padding(2, 6).Gap(4).AlignItems(ui.Center).
			Radius(6).Background(ColorAccentSoft).Shrink(0).Cursor(ui.CursorPointer).
			Tooltip("当前仅限「" + scopeLabel + "」内搜索，点击 × 切回全库检索")
		if pill.Clicked() {
			a.view.SearchScopePinned = false
			a.view.SyncSelectionAfterReload(a.store)
		}
		pill.Children(func() {
			ui.Text(c, "仅限:"+scopeLabel).FontSize(fs(10)).Bold().TextColor(ColorAccent).NoWrap()
			rm := ui.Box(c.Key("search-scope-unpin")).Padding(0, 2).Cursor(ui.CursorPointer)
			if rm.Clicked() {
				a.view.SearchScopePinned = false
				a.view.SyncSelectionAfterReload(a.store)
			}
			rm.Children(func() {
				ui.Text(c, "×").FontSize(fs(10.5)).Bold().TextColor(ColorAccent).NoWrap()
			})
		})
		return
	}

	pinBtn := ui.Box(c.Key("search-scope-pin")).Padding(2, 6).Radius(5).Background(ColorSoft).Shrink(0).
		Cursor(ui.CursorPointer).Tooltip("当前默认全库检索（含收藏夹），点击限定在「" + scopeLabel + "」内")
	if pinBtn.Clicked() {
		a.view.SearchScopePinned = true
		a.view.SyncSelectionAfterReload(a.store)
	}
	pinBtn.Children(func() {
		ui.Text(c, "仅限当前").FontSize(fs(10)).TextColor(ColorTextSecondary).NoWrap()
	})
}

// renderKindGroupDropdownMenu 渲染锚定在「类型 ⌄」按钮正下方的 6 大类型下拉菜单（点击任一项即切换并关闭菜单）。
func (a *AppController) renderKindGroupDropdownMenu(c *ui.Context) {
	ui.Column(c.Key("kind-menu-card")).
		Width(148).Padding(6).Gap(2).Radius(10).Background(ColorWhite).Border(1, ColorLine).Children(func() {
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
				a.view.SetSearchKindGroup(g)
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
	// 双保险：确保任何已选但未在当前聚合列表出现的格式依然可见且可点击取消，杜绝隐形过滤
	for _, selExt := range a.view.SearchExts {
		found := false
		for _, ec := range exts {
			if ec.Ext == selExt {
				found = true
				break
			}
		}
		if !found {
			exts = append([]core.ExtCount{{Ext: selExt, Label: strings.ToUpper(strings.TrimPrefix(selExt, ".")), Count: 0}}, exts...)
		}
	}
	tags := a.view.TopTagsForScope(a.store, maxVisibleTagChips)
	for _, selTag := range a.view.SearchTags {
		found := false
		for _, tc := range tags {
			if tc.Tag == selTag {
				found = true
				break
			}
		}
		if !found {
			tags = append([]model.TagCount{{Tag: selTag, Count: 0}}, tags...)
		}
	}

	ui.Column(c.Key("secondary-filter-bar")).FillWidth().Background(ColorPaper).Children(func() {
		ui.Row(c).FillWidth().Padding(7, 16).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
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

			if a.view.CanSaveAsSmartView() {
				svBtn := ui.Box(c.Key("secondary-save-smart-view")).Padding(3, 9).Radius(8).
					Background(ColorAccentSoft).Border(1, ColorAccent.Alpha(0.35)).Cursor(ui.CursorPointer).Shrink(0)
				if svBtn.Clicked() {
					a.openSaveSmartViewModal()
				}
				svBtn.Children(func() {
					ui.Text(c, "存为智能视图").FontSize(fs(10.5)).Bold().TextColor(ColorAccent).NoWrap()
				})
			}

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

// MARK: - 智能视图（保存查询预设 / 侧栏还原 / 删除持久化）

func (a *AppController) defaultSmartViewName() string {
	parts := make([]string, 0, 3)
	if q := strings.TrimSpace(a.view.SearchQuery); q != "" {
		parts = append(parts, truncateRunes(q, 12))
	}
	if a.view.SearchKindGroup != model.KindGroupAll {
		parts = append(parts, a.view.SearchKindGroup.DisplayName())
	}
	if a.view.SidebarFilter.Kind == model.FilterByTag && a.view.SidebarFilter.Tag != "" {
		parts = append(parts, "#"+a.view.SidebarFilter.Tag)
	}
	for _, t := range a.view.SearchTags {
		parts = append(parts, "#"+t)
		if len(parts) >= 3 {
			break
		}
	}
	if len(parts) == 0 && a.view.SidebarFilter.Kind == model.FilterAssets {
		return "精选资产"
	}
	if len(parts) == 0 {
		return "智能视图"
	}
	return truncateRunes(strings.Join(parts, " · "), 28)
}

func (a *AppController) openSaveSmartViewModal() {
	a.isSmartViewModalOpen = true
	a.smartViewNameDraft = a.defaultSmartViewName()
	a.smartViewErrText = ""
	a.invalidateAll()
}

// saveCurrentAsSmartView 把当前搜索与筛选条件保存为一条智能视图并去抖写入 preferences.json。
func (a *AppController) saveCurrentAsSmartView(rawName string) (SmartViewPreset, error) {
	a.ensurePrefs()
	name := strings.TrimSpace(rawName)
	if name == "" {
		return SmartViewPreset{}, fmt.Errorf("请输入智能视图名称")
	}
	tags := append([]string(nil), a.view.SearchTags...)
	if a.view.SidebarFilter.Kind == model.FilterByTag && strings.TrimSpace(a.view.SidebarFilter.Tag) != "" {
		if !slices.Contains(tags, a.view.SidebarFilter.Tag) {
			tags = append([]string{a.view.SidebarFilter.Tag}, tags...)
		}
	}
	preset := SmartViewPreset{
		ID:         fmt.Sprintf("sv-%d", time.Now().UnixNano()),
		Name:       truncateRunes(name, 48),
		Query:      strings.TrimSpace(a.view.SearchQuery),
		KindGroup:  a.view.SearchKindGroup,
		Exts:       append([]string(nil), a.view.SearchExts...),
		Tags:       tags,
		AssetsOnly: a.view.SidebarFilter.Kind == model.FilterAssets,
	}
	if a.view.SidebarFilter.Kind == model.FilterByMount && (a.view.SearchScopePinned || strings.TrimSpace(a.view.SearchQuery) == "") {
		preset.MountUID = a.view.SidebarFilter.MountUID
	}
	a.prefs.SmartViews = append(a.prefs.SmartViews, preset)
	a.view.ActiveSmartViewID = preset.ID
	a.isSmartViewModalOpen = false
	a.smartViewErrText = ""
	a.schedulePreferencesSave()
	a.view.MainBannerToast = fmt.Sprintf("已保存智能视图「%s」", preset.Name)
	a.invalidateAll()
	return preset, nil
}

// applySmartView 还原指定智能视图预设对应的全部查询与筛选条件。
func (a *AppController) applySmartView(preset SmartViewPreset) {
	if a.view == nil {
		return
	}
	if strings.TrimSpace(preset.MountUID) != "" {
		a.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterByMount, MountUID: preset.MountUID}
		a.view.SearchScopePinned = strings.TrimSpace(preset.Query) != "" || len(preset.Tags) > 0
	} else if preset.AssetsOnly {
		a.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterAssets}
		a.view.SearchScopePinned = strings.TrimSpace(preset.Query) != "" || len(preset.Tags) > 0
	} else {
		a.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterAll}
		a.view.SearchScopePinned = false
	}
	a.view.SearchQuery = preset.Query
	a.view.SearchKindGroup = preset.KindGroup
	a.view.SearchExts = append([]string(nil), preset.Exts...)
	a.view.SearchTags = append([]string(nil), preset.Tags...)
	a.view.SearchShowMoreExts = false
	a.view.ActiveSmartViewID = preset.ID
	a.view.SyncSelectionAfterReload(a.store)
	a.syncActiveMountWatch()
	a.invalidateAll()
}

// deleteSmartView 从偏好中删除指定智能视图并去抖保存 preferences.json。
func (a *AppController) deleteSmartView(id string) {
	a.ensurePrefs()
	idx := -1
	for i, sv := range a.prefs.SmartViews {
		if sv.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	removedName := a.prefs.SmartViews[idx].Name
	a.prefs.SmartViews = slices.Delete(a.prefs.SmartViews, idx, idx+1)
	if a.view.ActiveSmartViewID == id {
		a.view.ActiveSmartViewID = ""
	}
	a.schedulePreferencesSave()
	a.view.MainBannerToast = fmt.Sprintf("已删除智能视图「%s」", removedName)
	a.invalidateAll()
}

// renderSidebarSmartViewsSection 渲染侧栏的「智能视图」区块（点击还原查询，悬停 × 删除）。
func (a *AppController) renderSidebarSmartViewsSection(c *ui.Context) {
	a.ensurePrefs()
	if len(a.prefs.SmartViews) == 0 {
		return
	}
	ui.Column(c.Key("sidebar-smartviews-sec")).FillWidth().Gap(3).Children(func() {
		ui.Text(c, fmt.Sprintf("智能视图 (%d)", len(a.prefs.SmartViews))).
			FontSize(fs(10.5)).Bold().TextColor(ColorTextMuted).Padding(0, 8)
		for _, sv := range a.prefs.SmartViews {
			sv := sv
			active := a.view.ActiveSmartViewID == sv.ID
			bg := ui.Transparent
			textC := ColorTextSecondary
			iconC := ColorMuted
			if active {
				bg = ColorActiveRow
				textC = ColorInk
				iconC = ColorAccent
			}
			row := ui.Row(c.Key("srow-sv-"+sv.ID)).FillWidth().Height(27).Padding(0, 4, 0, 8).Gap(4).AlignItems(ui.Center).
				Radius(7).Background(bg)
			hovered := row.Hovered()
			if !active && hovered {
				row.Background(ColorSoft)
			}
			row.Children(func() {
				mainBtn := ui.Row(c.Key("srow-sv-open-" + sv.ID)).Grow(1).MinWidth(0).FillHeight().Gap(6).
					AlignItems(ui.Center).Cursor(ui.CursorPointer)
				if mainBtn.Clicked() {
					a.applySmartView(sv)
				}
				mainBtn.Children(func() {
					ui.Text(c, "◎").FontSize(fs(11)).TextColor(iconC).Width(13)
					t := ui.Text(c, sv.Name).FontSize(fs(12.5)).TextColor(textC).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					if active {
						t.Bold()
					}
				})
				if hovered || active {
					delBtn := ui.Box(c.Key("srow-sv-del-"+sv.ID)).Padding(1, 5).Radius(4).Shrink(0).Cursor(ui.CursorPointer).
						Tooltip("删除智能视图")
					if delBtn.Hovered() {
						delBtn.Background(ColorLine.Alpha(0.5))
					}
					if delBtn.Clicked() {
						a.deleteSmartView(sv.ID)
					}
					delBtn.Children(func() {
						ui.Text(c, "×").FontSize(fs(11)).TextColor(ColorMuted)
					})
				}
			})
		}
	})
}

// renderSmartViewModal 渲染「存为智能视图」命名确认弹窗。
func (a *AppController) renderSmartViewModal(c *ui.Context) {
	if !a.isSmartViewModalOpen {
		return
	}
	backdrop := ui.Box(c.Key("sv-modal-backdrop")).Fill().Background(ui.RGBA(0, 0, 0, 0.30)).Center()
	if backdrop.Clicked() {
		a.isSmartViewModalOpen = false
	}
	backdrop.Children(func() {
		panel := ui.Column(c.Key("sv-modal-card")).Width(400).Padding(20).Gap(12).Radius(14).
			Background(ColorWhite).Border(1, ColorInputBorder)
		_ = panel.Clicked()
		panel.Children(func() {
			ui.Text(c, "存为智能视图").FontSize(fs(14.5)).Bold().TextColor(ColorInk)
			ui.Text(c, "保存当前搜索关键词与筛选组合，随时在左侧栏一键还原。").
				FontSize(fs(11.5)).Wrap().TextColor(ColorTextMuted)
			in := ui.TextInput(c.Key("sv-modal-name-in"), &a.smartViewNameDraft).
				Placeholder("例如：设计参考 · PNG / 核心笔记").FontSize(fs(12)).FillWidth().AutoFocus()
			if in.Submitted() {
				if _, err := a.saveCurrentAsSmartView(a.smartViewNameDraft); err != nil {
					a.smartViewErrText = err.Error()
				}
			}
			if a.smartViewErrText != "" {
				ui.Box(c).FillWidth().Padding(7, 10).Radius(8).Background(ColorDangerBg).Border(1, ColorDangerBorder).Children(func() {
					ui.Text(c, a.smartViewErrText).FontSize(fs(11)).Wrap().TextColor(ColorDangerAccent)
				})
			}
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				cancelBtn := ui.Box(c.Key("sv-modal-cancel")).Padding(7, 14).Radius(8).
					Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
				if cancelBtn.Clicked() {
					a.isSmartViewModalOpen = false
				}
				cancelBtn.Children(func() {
					ui.Text(c, "取消").FontSize(fs(12)).TextColor(ColorTextPrimary)
				})
				saveBtn := ui.Box(c.Key("sv-modal-confirm")).Padding(7, 16).Radius(8).
					Background(ColorAccent).Cursor(ui.CursorPointer)
				if saveBtn.Clicked() {
					if _, err := a.saveCurrentAsSmartView(a.smartViewNameDraft); err != nil {
						a.smartViewErrText = err.Error()
					}
				}
				saveBtn.Children(func() {
					ui.Text(c, "保存视图").FontSize(fs(12)).Bold().TextColor(ColorAccentText)
				})
			})
		})
	})
}
