package appui

import (
	"fmt"
	"strings"

	"assetry/internal/core"
	"assetry/internal/core/model"
	"github.com/egoist/mygo/ui"
)

// visibleGroupCoverIDs 返回当前可见组卡的有序封面 ID 列表（用于 ⇧ 连选、⌘A 全选与方向键导航）。
func (a *AppController) visibleGroupCoverIDs() []string {
	if a.store == nil || a.view == nil {
		return nil
	}
	groups := a.view.FilteredGroups(a.store)
	out := make([]string, 0, len(groups))
	for _, g := range groups {
		out = append(out, g.Cover.ID)
	}
	return out
}

// handleCardClick 统一处理卡片/列表项的单击多选修饰键：⌘ 点选、⇧ 连选、普通单选。
func (a *AppController) handleCardClick(orderedIDs []string, group model.ItemGroup, mods ui.Modifiers) {
	id := group.Cover.ID
	switch {
	case mods&ui.Cmd != 0:
		a.view.ToggleItemSelection(id)
	case mods&ui.Shift != 0:
		a.view.SelectItemRange(orderedIDs, id)
	default:
		a.view.SelectSingleItem(id)
	}
}

// selectAllVisibleItems 响应 ⌘A：全选当前可见列表项。
func (a *AppController) selectAllVisibleItems() {
	ids := a.visibleGroupCoverIDs()
	if len(ids) == 0 {
		return
	}
	a.view.SelectAllItems(ids)
	a.invalidateAll()
}

// moveSelectionByKey 响应方向键在当前可见列表中移动选中项：
//   - 瀑布流画廊：左右 ±1、上下 ±a.masonryCols；
//   - 帖子流 / 文档列表：上下/左右 ±1。
func (a *AppController) moveSelectionByKey(key ui.Key) bool {
	if a.store == nil || a.view == nil {
		return false
	}
	groups := a.view.FilteredGroups(a.store)
	if len(groups) == 0 {
		return false
	}
	curIdx := -1
	for i, g := range groups {
		if groupContainsItem(g, a.view.SelectedItemID) {
			curIdx = i
			break
		}
	}
	if curIdx < 0 {
		a.view.SelectSingleItem(groups[0].Cover.ID)
		a.invalidateAll()
		return true
	}

	isLinear := a.shouldRenderDocumentWorkbench() || a.view.ShouldRenderFeed(a.store)
	step := 0
	if isLinear {
		switch key {
		case ui.KeyUp, ui.KeyLeft:
			step = -1
		case ui.KeyDown, ui.KeyRight:
			step = 1
		}
	} else {
		cols := a.masonryCols
		if cols < 1 {
			cols = 1
		}
		switch key {
		case ui.KeyLeft:
			step = -1
		case ui.KeyRight:
			step = 1
		case ui.KeyUp:
			step = -cols
		case ui.KeyDown:
			step = cols
		}
	}
	if step == 0 {
		return false
	}
	nextIdx := curIdx + step
	if nextIdx < 0 {
		nextIdx = 0
	}
	if nextIdx >= len(groups) {
		nextIdx = len(groups) - 1
	}
	if nextIdx == curIdx {
		return false
	}
	a.view.SelectSingleItem(groups[nextIdx].Cover.ID)
	a.invalidateAll()
	return true
}

// batchAddTag 为当前多选条目批量追加标签（直接调用 store.AddTagToItems）。
func (a *AppController) batchAddTag(rawTag string) (int, error) {
	if a.store == nil || a.view == nil {
		return 0, fmt.Errorf("当前库未就绪")
	}
	ids := a.view.VisibleSelectedIDs(a.store)
	if len(ids) == 0 {
		a.view.SyncSelectionAfterReload(a.store)
		return 0, fmt.Errorf("未选中任何当前可见条目")
	}
	count, err := a.store.AddTagToItems(ids, rawTag)
	if err == nil {
		a.batchTagDraft = ""
	}
	a.invalidateAll()
	return count, err
}

// batchSetAssetTier 批量切换所选挂载条目的精选/资料状态（调用 store.SetItemsAssetTier）。
func (a *AppController) batchSetAssetTier(tier model.AssetTier) error {
	if a.store == nil || a.view == nil {
		return fmt.Errorf("当前库未就绪")
	}
	ids := a.view.VisibleSelectedIDs(a.store)
	if len(ids) == 0 {
		a.view.SyncSelectionAfterReload(a.store)
		return fmt.Errorf("未选中任何当前可见条目")
	}
	memberIDs := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	skippedColl := 0
	for _, id := range ids {
		for _, mid := range a.store.GroupMemberIDs(id) {
			if mid == "" || seen[mid] {
				continue
			}
			it, ok := a.store.ItemByID(mid)
			if !ok {
				continue
			}
			if it.Space == model.ItemSpaceCollection {
				skippedColl++
				continue
			}
			seen[mid] = true
			memberIDs = append(memberIDs, mid)
		}
	}
	if len(memberIDs) == 0 {
		err := fmt.Errorf("所选条目中没有可切换精选状态的本地文件")
		a.view.MainBannerToast = err.Error()
		a.invalidateAll()
		return err
	}
	if err := a.store.SetItemsAssetTier(memberIDs, tier); err != nil {
		a.view.MainBannerToast = "批量切换精选状态失败：" + err.Error()
		a.invalidateAll()
		return err
	}
	if tier == model.AssetTierAsset {
		a.view.MainBannerToast = fmt.Sprintf("已将 %d 项标为精选资产", len(memberIDs))
	} else {
		a.view.MainBannerToast = fmt.Sprintf("已取消 %d 项的精选标记", len(memberIDs))
	}
	if skippedColl > 0 {
		a.view.MainBannerToast += fmt.Sprintf("（已跳过 %d 条收藏夹条目）", skippedColl)
	}
	a.view.SyncSelectionAfterReload(a.store)
	a.invalidateAll()
	return nil
}

// batchMoveToMount 把当前多选条目移动到目标可写挂载文件夹（直接调用 store.MoveItemsToMount）。
func (a *AppController) batchMoveToMount(targetMountUID string) (int, error) {
	if a.store == nil || a.view == nil {
		return 0, fmt.Errorf("当前库未就绪")
	}
	ids := a.view.VisibleSelectedIDs(a.store)
	if len(ids) == 0 {
		a.isBatchMoveModalOpen = false
		a.view.SyncSelectionAfterReload(a.store)
		return 0, fmt.Errorf("未选中任何当前可见条目")
	}
	moved, err := a.store.MoveItemsToMount(ids, targetMountUID)
	a.isBatchMoveModalOpen = false
	a.view.SyncSelectionAfterReload(a.store)
	a.invalidateAll()
	return moved, err
}

// deleteSingleGroup 删除单个组卡，与检查器删除和右键菜单共用。
func (a *AppController) deleteSingleGroup(group model.ItemGroup) core.DeleteOutcome {
	if a.store == nil || a.view == nil {
		return core.DeleteFailed
	}
	groupIdx := indexOfGroup(a.store, group.Cover.ID)
	removedIDs := groupMemberIDs(group)
	outcome := a.store.DeleteItemGroup(group.Cover.ID)
	if outcome == core.DeletePerformed {
		a.view.AfterGroupRemoved(a.store, removedIDs, groupIdx)
		a.scheduleDeleteBannerDismiss()
	}
	a.invalidateAll()
	return outcome
}

// deleteSelectedItems 删除当前全部可见选中项：多选走 store.DeleteItemGroups，单选走 store.DeleteItemGroup。
func (a *AppController) deleteSelectedItems() core.DeleteOutcome {
	if a.store == nil || a.view == nil {
		return core.DeleteFailed
	}
	ids := a.view.VisibleSelectedIDs(a.store)
	if len(ids) == 0 {
		a.view.SyncSelectionAfterReload(a.store)
		return core.DeleteFailed
	}
	firstIdx := indexOfGroup(a.store, ids[0])
	if len(ids) == 1 {
		if grp := a.view.SelectedGroup(a.store); grp != nil {
			return a.deleteSingleGroup(*grp)
		}
		removedIDs := a.store.GroupMemberIDs(ids[0])
		outcome := a.store.DeleteItemGroup(ids[0])
		if outcome == core.DeletePerformed {
			a.view.AfterGroupRemoved(a.store, removedIDs, firstIdx)
			a.scheduleDeleteBannerDismiss()
		}
		a.invalidateAll()
		return outcome
	}

	// 展开整批成员 ID，删除成功后同步清理多选与焦点
	removedIDs := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		for _, mid := range a.store.GroupMemberIDs(id) {
			if mid != "" && !seen[mid] {
				seen[mid] = true
				removedIDs = append(removedIDs, mid)
			}
		}
	}
	outcome := a.store.DeleteItemGroups(ids)
	if outcome == core.DeletePerformed {
		a.view.AfterGroupRemoved(a.store, removedIDs, firstIdx)
		a.scheduleDeleteBannerDismiss()
	}
	a.invalidateAll()
	return outcome
}

// confirmPendingInPlaceDelete 统一执行待确认的库内原文件（单条或整批）删除，完成后支持单次 ⌘Z 撤回。
// 确认前再次核验待确认批次成员是否全部仍在当前可见结果内，杜绝搜索/筛选变更后误删不可见旧选择。
func (a *AppController) confirmPendingInPlaceDelete() core.DeleteOutcome {
	if a.store == nil || a.store.PendingInPlaceDelete == nil {
		return core.DeleteFailed
	}
	pending := a.store.PendingInPlaceDelete
	firstID := pending.ItemID
	if firstID == "" && len(pending.MemberIDs) > 0 {
		firstID = pending.MemberIDs[0]
	}
	groupIdx := indexOfGroup(a.store, firstID)
	removedIDs := append([]string(nil), pending.MemberIDs...)
	if len(removedIDs) == 0 && firstID != "" {
		removedIDs = a.store.GroupMemberIDs(firstID)
	}
	if a.view != nil && len(removedIDs) > 0 {
		visible := a.view.FilteredGroups(a.store)
		for _, id := range removedIDs {
			found := false
			for _, g := range visible {
				if groupContainsItem(g, id) {
					found = true
					break
				}
			}
			if !found {
				a.store.CancelPendingInPlaceDelete()
				a.view.SyncSelectionAfterReload(a.store)
				a.view.MainBannerToast = "筛选结果已变化，已取消旧的待确认删除"
				a.invalidateAll()
				return core.DeleteFailed
			}
		}
	}
	outcome := a.store.ConfirmPendingInPlaceDelete()
	if outcome == core.DeletePerformed {
		a.view.AfterGroupRemoved(a.store, removedIDs, groupIdx)
		a.scheduleDeleteBannerDismiss()
	}
	a.invalidateAll()
	return outcome
}

// selectedMountItemsAllAsset 判断当前多选里的本地挂载条目是否已全部为精选资产。
func (a *AppController) selectedMountItemsAllAsset() (hasMountItem bool, allAsset bool) {
	if a.store == nil || a.view == nil {
		return false, false
	}
	allAsset = true
	for _, id := range a.view.EffectiveSelectedIDs() {
		it, ok := a.store.ItemByID(id)
		if !ok || it.Space == model.ItemSpaceCollection {
			continue
		}
		hasMountItem = true
		if it.AssetTier != model.AssetTierAsset {
			allAsset = false
		}
	}
	return hasMountItem, hasMountItem && allAsset
}

// renderBatchActionBar 在选中条目数 > 1 或存在批量删除待确认时，在主画布顶部渲染紧凑批量操作栏。
func (a *AppController) renderBatchActionBar(c *ui.Context) {
	if a.store == nil || a.view == nil {
		return
	}
	selCount := a.view.SelectedCount()
	pendingBatch := a.store.PendingInPlaceDelete != nil && len(a.store.PendingInPlaceDelete.MemberIDs) > 1
	pendingNoInspector := a.store.PendingInPlaceDelete != nil && !a.view.IsInspectorVisible
	if selCount <= 1 && !pendingBatch && !pendingNoInspector {
		return
	}

	isHub := a.store.IsHubMode()
	hasMountItem, allAsset := a.selectedMountItemsAllAsset()

	ui.Column(c.Key("batch-action-bar")).FillWidth().Background(ColorAccentSoft.Alpha(0.55)).Children(func() {
		if selCount > 1 {
			ui.Row(c).FillWidth().Padding(7, 16).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
				ui.Box(c).Padding(3, 9).Radius(10).Background(ColorAccent).Shrink(0).Children(func() {
					ui.Text(c, fmt.Sprintf("已选 %d 项", selCount)).FontSize(fs(11)).Bold().TextColor(ColorAccentText).NoWrap()
				})

				// 批量打标输入与按钮
				ui.Row(c).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
					tagIn := ui.TextInput(c.Key("batch-tag-in"), &a.batchTagDraft).
						Placeholder("输入标签…").FontSize(fs(11.5)).Width(118)
					if tagIn.Submitted() && strings.TrimSpace(a.batchTagDraft) != "" {
						_, _ = a.batchAddTag(a.batchTagDraft)
					}
					tagBtn := ui.Box(c.Key("batch-tag-btn")).Padding(4, 9).Radius(7).
						Background(ColorWhite).Border(1, ColorLine).Cursor(ui.CursorPointer)
					if tagBtn.Clicked() {
						_, _ = a.batchAddTag(a.batchTagDraft)
					}
					tagBtn.Children(func() {
						ui.Text(c, "批量打标").FontSize(fs(11)).Bold().TextColor(ColorInk).NoWrap()
					})
				})

				// 标为精选 / 取消精选
				if isHub && hasMountItem {
					tierLbl := "✦ 标为精选"
					nextTier := model.AssetTierAsset
					if allAsset {
						tierLbl = "取消精选"
						nextTier = model.AssetTierSource
					}
					tierBtn := ui.Box(c.Key("batch-tier-btn")).Padding(4, 10).Radius(7).
						Background(ColorWhite).Border(1, ColorLine).Cursor(ui.CursorPointer)
					if tierBtn.Clicked() {
						_ = a.batchSetAssetTier(nextTier)
					}
					tierBtn.Children(func() {
						ui.Text(c, tierLbl).FontSize(fs(11)).Bold().TextColor(ColorAccent).NoWrap()
					})
				}

				// 移动到文件夹…
				if isHub {
					moveBtn := ui.Box(c.Key("batch-move-btn")).Padding(4, 10).Radius(7).
						Background(ColorWhite).Border(1, ColorLine).Cursor(ui.CursorPointer)
					if moveBtn.Clicked() {
						a.isBatchMoveModalOpen = true
					}
					moveBtn.Children(func() {
						ui.Text(c, "移动到文件夹…").FontSize(fs(11)).Bold().TextColor(ColorInk).NoWrap()
					})
				}

				// 移入废纸篓
				delBtn := ui.Box(c.Key("batch-del-btn")).Padding(4, 10).Radius(7).
					Background(ColorDangerBg).Border(1, ColorDangerBorder).Cursor(ui.CursorPointer)
				if delBtn.Clicked() {
					a.deleteSelectedItems()
				}
				delBtn.Children(func() {
					ui.Text(c, "移入废纸篓").FontSize(fs(11)).Bold().TextColor(ColorDangerAccent).NoWrap()
				})

				ui.Box(c).Grow(1).MinWidth(0)

				cancelSelBtn := ui.Box(c.Key("batch-clear-sel")).Padding(4, 9).Radius(7).
					Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
				if cancelSelBtn.Clicked() {
					a.view.ClearMultiSelection()
				}
				cancelSelBtn.Children(func() {
					ui.Text(c, "取消选择").FontSize(fs(11)).TextColor(ColorTextSecondary).NoWrap()
				})
			})
		}

		// 若触发库内原文件批量删除二次确认，在批量栏下方直接呈现确认条（不依赖右侧检查器是否展开）
		if pending := a.store.PendingInPlaceDelete; pending != nil && (len(pending.MemberIDs) > 1 || !a.view.IsInspectorVisible) {
			ui.Row(c.Key("batch-del-confirm-bar")).FillWidth().Padding(8, 16).Gap(10).AlignItems(ui.Center).
				Background(ColorDangerBg).Border(1, ColorDangerBorder).Children(func() {
				msg := fmt.Sprintf("确认将「%s」（共 %d 项）移入系统废纸篓？完成后可按 ⌘Z 一次撤回。", pending.Title, max(1, len(pending.MemberIDs)))
				ui.Text(c, msg).FontSize(fs(11.5)).Bold().Wrap().TextColor(ColorDangerAccent).Grow(1).MinWidth(0)
				okBtn := ui.Box(c.Key("batch-del-confirm-ok")).Shrink(0).Padding(5, 11).Radius(7).
					Background(ColorDangerAccent).Cursor(ui.CursorPointer)
				if okBtn.Clicked() {
					a.confirmPendingInPlaceDelete()
				}
				okBtn.Children(func() {
					ui.Text(c, "确认移入废纸篓").FontSize(fs(11)).Bold().TextColor(ColorWhite).NoWrap()
				})
				cancelBtn := ui.Box(c.Key("batch-del-confirm-cancel")).Shrink(0).Padding(5, 10).Radius(7).
					Background(ColorWhite).Border(1, ColorLine).Cursor(ui.CursorPointer)
				if cancelBtn.Clicked() {
					a.store.CancelPendingInPlaceDelete()
					a.invalidateAll()
				}
				cancelBtn.Children(func() {
					ui.Text(c, "取消").FontSize(fs(11)).TextColor(ColorTextPrimary).NoWrap()
				})
			})
		}

		ui.Box(c).FillWidth().Height(1).Background(ColorSidebarDivider)
	})
}

// renderBatchMoveModal 渲染「移动到文件夹…」选择弹窗（仅列出在线可写挂载）。
func (a *AppController) renderBatchMoveModal(c *ui.Context) {
	if !a.isBatchMoveModalOpen || a.store == nil {
		return
	}
	var targets []model.Mount
	for _, m := range a.store.VisibleMounts() {
		if m.State == model.MountStateOnline && m.Capability.CanWrite() {
			targets = append(targets, m)
		}
	}

	backdrop := ui.Box(c.Key("batch-move-backdrop")).Fill().Background(ui.RGBA(0, 0, 0, 0.30)).Center()
	if backdrop.Clicked() {
		a.isBatchMoveModalOpen = false
	}
	backdrop.Children(func() {
		panel := ui.Column(c.Key("batch-move-card")).Width(420).Padding(20).Gap(12).Radius(14).
			Background(ColorWhite).Border(1, ColorInputBorder)
		_ = panel.Clicked()
		panel.Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Text(c, fmt.Sprintf("移动 %d 项到文件夹", a.view.SelectedCount())).FontSize(fs(14.5)).Bold().TextColor(ColorInk).Grow(1)
				cls := ui.Box(c.Key("batch-move-close")).Padding(4, 8).Radius(6).Cursor(ui.CursorPointer)
				if cls.Clicked() {
					a.isBatchMoveModalOpen = false
				}
				cls.Children(func() {
					ui.Text(c, "✕").FontSize(fs(12)).TextColor(ColorMuted)
				})
			})

			if len(targets) == 0 {
				ui.Text(c, "当前没有可用的在线可写文件夹").FontSize(fs(12)).TextColor(ColorTextMuted)
			} else {
				ui.Column(c).FillWidth().Gap(6).Children(func() {
					for _, m := range targets {
						m := m
						row := ui.Row(c.Key("batch-move-target-"+m.UID)).FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).
							Radius(8).Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
						if row.Hovered() {
							row.Background(ColorAccentSoft)
						}
						if row.Clicked() {
							_, _ = a.batchMoveToMount(m.UID)
						}
						row.Children(func() {
							ui.Text(c, mountRowIcon(m)).FontSize(fs(12)).TextColor(ColorAccent)
							ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
								ui.Text(c, m.DisplayName).FontSize(fs(12.5)).Bold().TextColor(ColorInk).SingleLine().Ellipsis("…")
								ui.Text(c, m.RootPath).FontSize(fs(10.5)).TextColor(ColorTextMuted).SingleLine().Ellipsis("…")
							})
							ui.Text(c, "移入 →").FontSize(fs(11)).Bold().TextColor(ColorAccent).Shrink(0)
						})
					}
				})
			}

			ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
				cancelBtn := ui.Box(c.Key("batch-move-cancel")).Padding(7, 14).Radius(8).
					Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
				if cancelBtn.Clicked() {
					a.isBatchMoveModalOpen = false
				}
				cancelBtn.Children(func() {
					ui.Text(c, "取消").FontSize(fs(12)).TextColor(ColorTextPrimary)
				})
			})
		})
	})
}
