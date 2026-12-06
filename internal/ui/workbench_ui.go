package appui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// isDocumentOrMarkdownMount 判断目录是否为文档/Markdown 目录（内容推断为 docs 或含 .md 文件）。
func (a *AppController) isDocumentOrMarkdownMount(m model.Mount) bool {
	if a.store == nil {
		return false
	}
	items := a.store.Items()
	if core.InferMountViewMode(m, items) == "docs" {
		return true
	}
	for _, it := range items {
		if !strings.EqualFold(it.MountUID, m.UID) {
			continue
		}
		ext := model.NormalizeExt(it.Ext)
		if ext == ".md" || ext == ".markdown" {
			return true
		}
	}
	return false
}

// MARK: - 工作台头部栏（按权限门控写入口，去除模板/默认归属冗余胶囊）

func (a *AppController) renderMountWorkbenchBar(c *ui.Context) {
	if a.store == nil || !a.store.IsHubMode() || a.view.SidebarFilter.Kind != model.FilterByMount {
		return
	}
	m, ok := a.store.MountByUID(a.view.SidebarFilter.MountUID)
	if !ok || m.State == model.MountStateRemoved {
		return
	}
	canWrite := m.State == model.MountStateOnline && m.Capability.CanWrite() && !a.store.IsLibraryReadOnly

	ui.Column(c.Key("mount-workbench-bar")).FillWidth().Background(ColorPaper).Children(func() {
		ui.Row(c).FillWidth().Padding(8, 16).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			capBg, capFg := ColorSurface, ColorTextMuted
			if !m.Capability.CanWrite() {
				capBg, capFg = ColorWarnBg, ColorWarnAccent
			}
			ui.Box(c).Padding(3, 8).Radius(10).Background(capBg).Border(1, ColorLine).Children(func() {
				ui.Text(c, mountCapabilityLabel(m.Capability)).FontSize(fs(10.5)).Bold().TextColor(capFg).NoWrap()
			})

			ui.Box(c).Grow(1).MinWidth(0)

			// 仅可写且在线挂载展示写操作入口；read_only / managed_trash / 离线绝对零写入口
			if canWrite {
				// 015 减法：「今天日记」按钮对所有在线可写的文档/Markdown 目录可用
				if a.isDocumentOrMarkdownMount(m) {
					todayBtn := ui.Box(c.Key("wb-journal-today")).Padding(5, 12).Radius(8).
						Background(ColorAccent).Cursor(ui.CursorPointer)
					if todayBtn.Clicked() {
						a.openOrCreateTodayJournal(m.UID)
					}
					todayBtn.Children(func() {
						ui.Text(c, "今天日记").FontSize(fs(11.5)).Bold().TextColor(ColorAccentText).NoWrap()
					})
				}

				newMdBtn := ui.Box(c.Key("wb-new-md")).Padding(5, 11).Radius(8).
					Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
				if newMdBtn.Clicked() {
					a.openNewMarkdownModal(m.UID, "")
				}
				newMdBtn.Children(func() {
					ui.Text(c, "＋ 新建笔记").FontSize(fs(11.5)).Bold().TextColor(ColorInk).NoWrap()
				})

				newDirBtn := ui.Box(c.Key("wb-new-subdir")).Padding(5, 11).Radius(8).
					Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
				if newDirBtn.Clicked() {
					a.openNewSubdirModal(m.UID)
				}
				newDirBtn.Children(func() {
					ui.Text(c, "＋ 建子目录").FontSize(fs(11.5)).TextColor(ColorTextSecondary).NoWrap()
				})
			}

			cfgBtn := ui.Box(c.Key("wb-mount-cfg")).Padding(5, 10).Radius(8).
				Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
			if cfgBtn.Clicked() {
				a.openManageMountModal(m)
			}
			cfgBtn.Children(func() {
				ui.Text(c, "文件夹设置").FontSize(fs(11.5)).TextColor(ColorTextSecondary).NoWrap()
			})
		})
		ui.Box(c).FillWidth().Height(1).Background(ColorSidebarDivider)
	})
}

// shouldRenderDocumentWorkbench 按内容自动推断当前挂载是否渲染文档列表工作台（调用 core.InferMountViewMode）。
func (a *AppController) shouldRenderDocumentWorkbench() bool {
	if a.store == nil || !a.store.IsHubMode() || a.view.SidebarFilter.Kind != model.FilterByMount {
		return false
	}
	if a.view.IsFullLibrarySearchActive(a.store) {
		return false
	}
	m, ok := a.store.MountByUID(a.view.SidebarFilter.MountUID)
	if !ok {
		return false
	}
	return core.InferMountViewMode(m, a.store.Items()) == "docs"
}

// renderDocumentWorkbenchView 渲染 docs / journal 模板专用的清爽列表 + 内嵌原生编辑器双栏工作台。
func (a *AppController) renderDocumentWorkbenchView(c *ui.Context) {
	groups := a.view.FilteredGroups(a.store)
	if len(groups) == 0 && a.editorItemID == "" {
		a.renderEmptyCanvas(c)
		return
	}

	ui.Row(c.Key("doc-workbench-split")).Fill().Children(func() {
		// 左侧文档列表（当编辑器打开时保持紧凑 256pt 栏宽，未开编辑器时居中展开铺满）
		listCol := ui.Column(c).FillHeight().Background(ColorSurface)
		if a.editorItemID != "" {
			listCol.Width(256).Shrink(0)
		} else {
			listCol.Grow(1).MinWidth(0)
		}
		listCol.Children(func() {
			ui.Scroll(c.Key("doc-wb-list")).Fill().Children(func() {
				orderedIDs := make([]string, 0, len(groups))
				for _, g := range groups {
					orderedIDs = append(orderedIDs, g.Cover.ID)
				}
				ui.Column(c).FillWidth().Padding(12, 14).Gap(6).Children(func() {
					for _, g := range groups {
						g := g
						it := g.Cover
						sel := a.view.IsGroupSelected(g)
						isMultiSel := a.view.SelectedCount() > 1 && sel
						editing := a.editorItemID == it.ID
						bg := ColorWhite
						bdr := ColorLine
						if editing || sel {
							bg = ColorAccentSoft.Alpha(0.55)
							bdr = ColorAccent
						}
						row := ui.Row(c.Key("wb-row-"+it.ID)).FillWidth().Padding(9, 12).Gap(8).AlignItems(ui.Center).
							Radius(9).Background(bg).Border(1, bdr).Cursor(ui.CursorPointer).
							DragDataFrom(func() transfer.Data {
								return a.makeTransferDataForDrag(g)
							}, transfer.DragOptions{Operations: transfer.Copy})
						a.attachItemContextMenu(row, g)
						if row.Clicks() >= 2 {
							a.view.SelectSingleItem(it.ID)
							a.openItemWithDefaultApp(it)
						} else if row.Clicked() {
							mods := row.ClickModifiers()
							if mods&(ui.Cmd|ui.Shift) != 0 {
								a.handleCardClick(orderedIDs, g, mods)
							} else {
								a.view.SelectSingleItem(it.ID)
								if a.isTextItemReadable(it) {
									a.openWorkbenchEditor(it.ID)
								}
							}
						}
						row.Children(func() {
							if isMultiSel {
								ui.Box(c).Size(16, 16).Radius(8).Background(ColorAccent).Center().Shrink(0).Children(func() {
									ui.Text(c, "✓").FontSize(fs(9.5)).Bold().TextColor(ColorAccentText)
								})
							}
							ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
								ui.Text(c, it.Title).FontSize(fs(12.5)).Bold().TextColor(ColorInk).SingleLine().Ellipsis("…")
								sub := it.RelativePath
								if sub == "" {
									sub = it.Kind.DisplayName()
								}
								ui.Text(c, sub).FontSize(fs(10.5)).TextColor(ColorTextMuted).SingleLine().Ellipsis("…")
							})
							if it.AssetTier == model.AssetTierAsset {
								ui.Box(c).Padding(2, 6).Radius(6).Background(ColorAccentSoft).Shrink(0).Children(func() {
									ui.Text(c, "✦ 精选").FontSize(fs(9.5)).Bold().TextColor(ColorAccent).NoWrap()
								})
							}
						})
					}
				})
			})
		})

		if a.editorItemID != "" {
			ui.Box(c).Width(1).Shrink(0).FillHeight().Background(ColorSidebarDivider)
			ui.Box(c).Grow(1).MinWidth(0).FillHeight().Children(func() {
				a.renderWorkbenchEditorPane(c, false)
			})
		}
	})
}

// MARK: - 原生 mygo/ui/editor 文本编辑器（单文件 WatchFiles + 三元组防覆盖冲突卡）

func (a *AppController) isTextItemReadable(item model.AssetItem) bool {
	if item.Space == model.ItemSpaceCollection || item.RelativePath == "" || item.FileHealth.Missing {
		return false
	}
	if item.SizeBytes > libfs.MaxEditableTextBytes {
		return false
	}
	if a.store != nil && a.store.CanEditItemText(item) {
		return true
	}
	// 只读挂载上的文本文件允许以只读模式打开查看
	return model.IsSearchableTextKind(item.Kind) || item.Kind == model.AssetKindCode
}

func (a *AppController) openWorkbenchEditor(itemID string) bool {
	if a.store == nil || itemID == "" {
		return false
	}
	item, ok := a.store.ItemByID(itemID)
	if !ok {
		a.view.MainBannerToast = "找不到要打开的文件条目"
		a.invalidateAll()
		return false
	}
	snap, err := a.store.ReadEditableTextItem(itemID)
	if err != nil {
		a.view.MainBannerToast = "无法打开编辑：" + err.Error()
		a.invalidateAll()
		return false
	}

	a.stopWorkbenchFileWatch()
	canWrite := a.store.CanEditItemText(item)
	buf := editor.NewBuffer(snap.Content)
	if lang := editor.LanguageFor(filepath.Base(item.RelativePath)); lang != nil {
		buf.SetLanguage(lang)
	}
	buf.MarkSaved()

	a.editorItemID = item.ID
	a.editorBaseline = snap
	a.editorReadOnly = !canWrite
	a.editorExternalChanged = false
	a.editorConflictActive = false
	a.editorStatusText = ""
	a.editorState = &editor.State{
		Buffer:   buf,
		SoftWrap: true,
		ReadOnly: !canWrite,
	}

	if absPath := a.store.ItemAbsPath(item); absPath != "" {
		a.startWorkbenchFileWatch(item.ID, absPath)
	}
	a.invalidateAll()
	return true
}

func (a *AppController) closeWorkbenchEditor() {
	a.stopWorkbenchFileWatch()
	a.editorItemID = ""
	a.editorState = nil
	a.editorBaseline = libfs.TextFileSnapshot{}
	a.editorReadOnly = false
	a.editorExternalChanged = false
	a.editorConflictActive = false
	a.editorStatusText = ""
	a.invalidateAll()
}

func (a *AppController) startWorkbenchFileWatch(itemID, absPath string) {
	a.stopWorkbenchFileWatch()
	win := a.ocrDispatchWindow()
	if win == nil && a.editorWatchDispatch == nil {
		// 无窗口的单测默认不拉起真实 FSEvents 监听，避免测试泄漏
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	watcher, err := mygo.WatchFiles(ctx, absPath, mygo.FileWatchOptions{})
	if err != nil {
		cancel()
		return
	}
	a.editorWatchGen++
	gen := a.editorWatchGen
	a.editorWatchCancel = func() {
		cancel()
		_ = watcher.Close()
	}
	dispatch := a.editorWatchDispatch
	go func() {
		defer watcher.Close()
		for {
			events, nErr := watcher.Next(ctx)
			if nErr != nil {
				return
			}
			if len(events) == 0 {
				continue
			}
			notify := func() {
				if a.quitting || gen != a.editorWatchGen || a.editorItemID != itemID {
					return
				}
				// 复核是否真的被外部改动（排除自身刚保存引发的事件）
				cur, rErr := a.store.ReadEditableTextItem(itemID)
				if rErr != nil || cur.Sha256 != a.editorBaseline.Sha256 {
					a.editorExternalChanged = true
					a.invalidateAll()
				}
			}
			if dispatch != nil {
				dispatch(notify)
			} else if win != nil {
				win.Update(notify)
			}
		}
	}()
}

func (a *AppController) stopWorkbenchFileWatch() {
	a.editorWatchGen++
	if a.editorWatchCancel != nil {
		a.editorWatchCancel()
		a.editorWatchCancel = nil
	}
}

func (a *AppController) saveWorkbenchEditor() bool {
	if a.store == nil || a.editorItemID == "" || a.editorState == nil || a.editorState.Buffer == nil {
		return false
	}
	if a.editorReadOnly {
		a.editorStatusText = "当前文件夹处于只读保护，已阻止保存"
		a.invalidateAll()
		return false
	}
	content := a.editorState.Buffer.String()
	_, newSnap, err := a.store.SaveEditableTextItem(a.editorItemID, content, a.editorBaseline)
	if err != nil {
		if errors.Is(err, libfs.ErrExternalConflict) {
			a.editorConflictActive = true
			a.editorExternalChanged = true
			a.editorStatusText = "文件已被外部程序修改，已阻止覆盖：请选择「重新载入」或「另存为副本」"
			a.invalidateAll()
			return false
		}
		a.editorStatusText = "保存失败：" + err.Error()
		a.invalidateAll()
		return false
	}
	a.editorBaseline = newSnap
	a.editorState.Buffer.MarkSaved()
	a.editorExternalChanged = false
	a.editorConflictActive = false
	a.editorStatusText = "已保存并更新全文检索"
	a.view.MainBannerToast = "已保存更改"
	a.invalidateAll()
	return true
}

func (a *AppController) reloadWorkbenchEditor() bool {
	if a.editorItemID == "" {
		return false
	}
	ok := a.openWorkbenchEditor(a.editorItemID)
	if ok {
		a.editorStatusText = "已重新载入磁盘最新内容"
		a.invalidateAll()
	}
	return ok
}

func (a *AppController) saveWorkbenchEditorAsCopy() bool {
	if a.store == nil || a.editorItemID == "" || a.editorState == nil || a.editorState.Buffer == nil {
		return false
	}
	content := a.editorState.Buffer.String()
	copied, _, err := a.store.SaveEditableTextItemAsCopy(a.editorItemID, content)
	if err != nil {
		a.editorStatusText = "另存为副本失败：" + err.Error()
		a.invalidateAll()
		return false
	}
	a.view.SelectedItemID = copied.ID
	a.view.MainBannerToast = fmt.Sprintf("已另存为副本「%s」（原文件未被覆盖）", copied.Title)
	return a.openWorkbenchEditor(copied.ID)
}

func (a *AppController) renderWorkbenchEditorPane(c *ui.Context, asOverlay bool) {
	if a.editorItemID == "" || a.editorState == nil {
		return
	}
	item, ok := a.store.ItemByID(a.editorItemID)
	if !ok {
		a.closeWorkbenchEditor()
		return
	}
	// ⌘S 保存快捷键
	if !a.editorReadOnly && c.Shortcut(ui.Cmd, ui.KeyS) {
		a.saveWorkbenchEditor()
	}

	dirty := a.editorState.Buffer != nil && a.editorState.Buffer.Modified()

	renderBody := func() {
		ui.Column(c.Key("wb-editor-root")).Fill().Background(ColorSurface).Children(func() {
			// 编辑器顶栏
			ui.Row(c).FillWidth().Padding(10, 14).Gap(8).AlignItems(ui.Center).Background(ColorPaper).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					titleText := item.Title
					if dirty {
						titleText += " · 未保存"
					}
					ui.Text(c, titleText).FontSize(fs(13)).Bold().TextColor(ColorInk).SingleLine().Ellipsis("…")
					ui.Text(c, item.RelativePath).FontSize(fs(10.5)).TextColor(ColorTextMuted).SingleLine().Ellipsis("…")
				})

				if a.editorReadOnly {
					ui.Box(c).Padding(4, 9).Radius(7).Background(ColorWarnBg).Border(1, ColorWarnBorder).Shrink(0).Children(func() {
						ui.Text(c, "只读查看").FontSize(fs(11)).Bold().TextColor(ColorWarnAccent).NoWrap()
					})
				} else {
					saveBtn := ui.Box(c.Key("wb-editor-save")).Padding(5, 13).Radius(7).
						Background(ColorAccent).Shrink(0).Cursor(ui.CursorPointer)
					if saveBtn.Clicked() {
						a.saveWorkbenchEditor()
					}
					saveBtn.Children(func() {
						ui.Text(c, "保存 (⌘S)").FontSize(fs(11.5)).Bold().TextColor(ColorAccentText).NoWrap()
					})
				}

				closeBtn := ui.Box(c.Key("wb-editor-close")).Padding(5, 10).Radius(7).
					Background(ColorSurface).Border(1, ColorLine).Shrink(0).Cursor(ui.CursorPointer)
				if closeBtn.Clicked() {
					a.closeWorkbenchEditor()
				}
				closeBtn.Children(func() {
					ui.Text(c, "关闭").FontSize(fs(11.5)).TextColor(ColorTextSecondary).NoWrap()
				})
			})
			ui.Box(c).FillWidth().Height(1).Background(ColorSidebarDivider)
			// 同帧点击「关闭」已将 editorState 置 nil，必须立刻结束渲染，防止继续向 editor.View 传入 nil 导致崩溃
			if a.editorState == nil || a.editorItemID == "" {
				return
			}

			// 外部修改冲突卡：仅提供「重新载入」与「另存为副本」，绝不静默覆盖
			if a.editorConflictActive || a.editorExternalChanged {
				bg, bdr, fg := ColorWarnBg, ColorWarnBorder, ColorWarnAccent
				msg := "检测到该文件在外部被修改。为防丢失外部改动，保存前会拦截覆盖。"
				if a.editorConflictActive {
					bg, bdr, fg = ColorDangerBg, ColorDangerBorder, ColorDangerText
					msg = "保存已拦截：文件已被外部程序修改。请选择「重新载入」放弃当前草稿，或「另存为副本」保留双方内容。"
				}
				ui.Row(c.Key("wb-editor-conflict-card")).FillWidth().Padding(9, 14).Gap(8).AlignItems(ui.Center).
					Background(bg).Border(1, bdr).Children(func() {
					ui.Text(c, msg).FontSize(fs(11.5)).Bold().Wrap().TextColor(fg).Grow(1).MinWidth(0)
					reloadBtn := ui.Box(c.Key("wb-conflict-reload")).Shrink(0).Padding(5, 11).Radius(7).
						Background(ColorWhite).Border(1, ColorLine).Cursor(ui.CursorPointer)
					if reloadBtn.Clicked() {
						a.reloadWorkbenchEditor()
					}
					reloadBtn.Children(func() {
						ui.Text(c, "重新载入").FontSize(fs(11)).Bold().TextColor(ColorInk).NoWrap()
					})
					if !a.editorReadOnly {
						copyBtn := ui.Box(c.Key("wb-conflict-copy")).Shrink(0).Padding(5, 11).Radius(7).
							Background(ColorAccent).Cursor(ui.CursorPointer)
						if copyBtn.Clicked() {
							a.saveWorkbenchEditorAsCopy()
						}
						copyBtn.Children(func() {
							ui.Text(c, "另存为副本").FontSize(fs(11)).Bold().TextColor(ColorAccentText).NoWrap()
						})
					}
				})
			}

			if a.editorStatusText != "" && !a.editorConflictActive {
				ui.Box(c).FillWidth().Padding(5, 14).Background(ColorPaper).Children(func() {
					ui.Text(c, a.editorStatusText).FontSize(fs(11)).TextColor(ColorTextMuted)
				})
			}

			// 原生 mygo/ui/editor 编辑区
			if a.editorState == nil || a.editorState.Buffer == nil {
				return
			}
			ui.Box(c).Grow(1).MinHeight(0).FillWidth().Padding(8, 12).Children(func() {
				editor.View(c.Key("wb-editor-view-"+a.editorItemID), a.editorState).Fill()
			})
		})
	}

	if !asOverlay {
		renderBody()
		return
	}
	ui.Column(c.Key("wb-editor-overlay")).Fill().Center().Padding(28).Background(ui.RGBA(0, 0, 0, 0.34)).Children(func() {
		ui.Box(c).Width(760).Height(560).Radius(14).Clip().Background(ColorSurface).Border(1, ColorLine).Children(renderBody)
	})
}

// MARK: - 检查器工作台动作（编辑原文 / 基于此新建笔记 / 重命名文件）

func (a *AppController) renderInspectorWorkbenchActions(c *ui.Context, group model.ItemGroup) {
	if a.store == nil || !a.store.IsHubMode() {
		return
	}
	cover := group.Cover
	if cover.Space == model.ItemSpaceCollection || model.IsCollectionGroup(group) {
		return
	}
	m, hasMount := a.store.MountForItem(cover)
	canWrite := hasMount && m.State == model.MountStateOnline && m.Capability.CanWrite() && !a.store.IsLibraryReadOnly
	canReadText := a.isTextItemReadable(cover)

	ui.Column(c.Key("insp-wb-actions")).FillWidth().Gap(6).Children(func() {
		ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
			if canReadText {
				editLbl := "编辑原文"
				if !canWrite {
					editLbl = "只读查看原文"
				}
				editBtn := ui.Box(c.Key("insp-wb-edit")).Grow(1).Padding(6, 10).Radius(8).
					Background(ColorAccent).Center().Cursor(ui.CursorPointer)
				if editBtn.Clicked() {
					a.openWorkbenchEditor(cover.ID)
				}
				editBtn.Children(func() {
					ui.Text(c, editLbl).FontSize(fs(11.5)).Bold().TextColor(ColorAccentText).NoWrap()
				})
			}

			// 基于此资料新建笔记（若当前挂载可写则直接就地或选目录；哪怕当前资料在只读目录，也能衍生笔记到其他可写文件夹！）
			if cover.UID != "" {
				deriveBtn := ui.Box(c.Key("insp-wb-derive-note")).Grow(1).Padding(6, 10).Radius(8).
					Background(ColorSurface).Border(1, ColorLine).Center().Cursor(ui.CursorPointer)
				if deriveBtn.Clicked() {
					defaultTarget := ""
					if canWrite {
						defaultTarget = m.UID
					} else {
						for _, cand := range a.store.VisibleMounts() {
							if cand.State == model.MountStateOnline && cand.Capability.CanWrite() {
								defaultTarget = cand.UID
								break
							}
						}
					}
					a.openNewMarkdownModal(defaultTarget, cover.ID)
				}
				deriveBtn.Children(func() {
					ui.Text(c, "基于此新建笔记").FontSize(fs(11.5)).Bold().TextColor(ColorInk).NoWrap()
				})
			}
		})

		// 仅可写挂载展示重命名入口（read_only / managed_trash 绝不展示写入口）
		if canWrite && cover.RelativePath != "" {
			if a.inspRenameItemID == cover.ID {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					rnIn := ui.TextInput(c.Key("insp-rename-in"), &a.inspRenameDraft).
						Placeholder("输入新文件名（含扩展名）").FontSize(fs(11.5)).Grow(1).MinWidth(0)
					if rnIn.Submitted() {
						a.confirmRenameMountItem(cover.ID)
					}
					okBtn := ui.Box(c.Key("insp-rename-ok")).Padding(5, 9).Radius(7).Background(ColorAccent).Cursor(ui.CursorPointer)
					if okBtn.Clicked() {
						a.confirmRenameMountItem(cover.ID)
					}
					okBtn.Children(func() {
						ui.Text(c, "确定").FontSize(fs(11)).Bold().TextColor(ColorAccentText).NoWrap()
					})
					cancelBtn := ui.Box(c.Key("insp-rename-cancel")).Padding(5, 8).Radius(7).Background(ColorSoft).Cursor(ui.CursorPointer)
					if cancelBtn.Clicked() {
						a.inspRenameItemID = ""
						a.inspRenameDraft = ""
					}
					cancelBtn.Children(func() {
						ui.Text(c, "取消").FontSize(fs(11)).TextColor(ColorTextMuted).NoWrap()
					})
				})
			} else {
				rnBtn := ui.Box(c.Key("insp-wb-rename")).FillWidth().Padding(5, 10).Radius(7).
					Background(ColorSurface).Border(1, ColorLine).Center().Cursor(ui.CursorPointer)
				if rnBtn.Clicked() {
					a.inspRenameItemID = cover.ID
					a.inspRenameDraft = filepath.Base(cover.RelativePath)
				}
				rnBtn.Children(func() {
					ui.Text(c, "重命名文件").FontSize(fs(11)).TextColor(ColorTextSecondary).NoWrap()
				})
			}
		}
	})
}

func (a *AppController) confirmRenameMountItem(itemID string) {
	if a.store == nil {
		return
	}
	renamed, err := a.store.RenameMountItem(itemID, strings.TrimSpace(a.inspRenameDraft))
	if err != nil {
		a.view.MainBannerToast = "重命名失败：" + err.Error()
		a.invalidateAll()
		return
	}
	a.inspRenameItemID = ""
	a.inspRenameDraft = ""
	a.inspGroupKey = ""
	a.view.SelectedItemID = renamed.ID
	a.view.MainBannerToast = fmt.Sprintf("已重命名为「%s」（资产 UID 保持不变）", filepath.Base(renamed.RelativePath))
	if a.editorItemID == itemID {
		a.openWorkbenchEditor(renamed.ID)
	}
	a.invalidateAll()
}

// MARK: - 日记「今天」/ 新建 Markdown 弹窗 / 建子目录弹窗

func (a *AppController) openOrCreateTodayJournal(mountUID string) {
	if a.store == nil {
		return
	}
	item, created, err := a.store.OpenOrCreateJournalToday(mountUID, time.Now())
	if err != nil {
		a.view.MainBannerToast = "打开今天日记失败：" + err.Error()
		a.invalidateAll()
		return
	}
	a.view.SelectedItemID = item.ID
	if created {
		a.view.MainBannerToast = fmt.Sprintf("已创建今日日记 %s", item.RelativePath)
	} else {
		a.view.MainBannerToast = fmt.Sprintf("已打开今日日记 %s", item.RelativePath)
	}
	a.openWorkbenchEditor(item.ID)
}

func (a *AppController) openNewMarkdownModal(mountUID, sourceItemID string) {
	a.isNewMdModalOpen = true
	a.newMdMountUID = mountUID
	a.newMdSourceItemID = sourceItemID
	a.newMdTitleDraft = ""
	a.newMdErrText = ""
	if sourceItemID != "" && a.store != nil {
		if src, ok := a.store.ItemByID(sourceItemID); ok {
			a.newMdTitleDraft = "笔记 - " + src.Title
		}
	}
	a.invalidateAll()
}

func (a *AppController) renderNewMarkdownModal(c *ui.Context) {
	if !a.isNewMdModalOpen {
		return
	}
	modalTitle := "新建 Markdown 笔记"
	if a.newMdSourceItemID != "" {
		modalTitle = "基于此资料新建笔记（自动写双向血缘）"
	}
	ui.Column(c.Key("new-md-overlay")).Fill().Center().Padding(24).Background(ui.RGBA(0, 0, 0, 0.30)).Children(func() {
		ui.Column(c.Key("new-md-card")).Width(450).Padding(20).Gap(12).Radius(14).
			Background(ColorWhite).Border(1, ColorInputBorder).Children(func() {
			ui.Text(c, modalTitle).FontSize(fs(14.5)).Bold().TextColor(ColorInk)

			// 目标可写文件夹选择
			var writable []model.Mount
			for _, m := range a.store.VisibleMounts() {
				if m.State == model.MountStateOnline && m.Capability.CanWrite() {
					writable = append(writable, m)
				}
			}
			if a.newMdMountUID == "" && len(writable) > 0 {
				a.newMdMountUID = writable[0].UID
			}
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Text(c, "目标可写文件夹").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary)
				ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
					for _, m := range writable {
						m := m
						sel := strings.EqualFold(a.newMdMountUID, m.UID)
						bg, bdr, fg := ColorSurface, ColorLine, ColorTextSecondary
						if sel {
							bg, bdr, fg = ColorAccentSoft, ColorAccent, ColorAccent
						}
						btn := ui.Box(c.Key("new-md-mount-"+m.UID)).Padding(5, 10).Radius(8).
							Background(bg).Border(1, bdr).Cursor(ui.CursorPointer)
						if btn.Clicked() {
							a.newMdMountUID = m.UID
						}
						btn.Children(func() {
							ui.Text(c, m.DisplayName).FontSize(fs(11.5)).Bold().TextColor(fg).NoWrap()
						})
					}
				})
			})

			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, "笔记标题").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary)
				in := ui.TextInput(c.Key("new-md-title-in"), &a.newMdTitleDraft).
					Placeholder("输入标题（自动保存为 .md）…").FontSize(fs(12)).FillWidth()
				if in.Submitted() {
					a.confirmCreateMarkdown()
				}
			})

			if a.newMdErrText != "" {
				ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Background(ColorDangerBg).Border(1, ColorDangerBorder).Children(func() {
					ui.Text(c, a.newMdErrText).FontSize(fs(11.5)).Wrap().TextColor(ColorDangerAccent)
				})
			}

			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				cancelBtn := ui.Box(c.Key("new-md-cancel")).Padding(7, 14).Radius(8).
					Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
				if cancelBtn.Clicked() {
					a.isNewMdModalOpen = false
				}
				cancelBtn.Children(func() {
					ui.Text(c, "取消").FontSize(fs(12)).TextColor(ColorTextPrimary)
				})
				okBtn := ui.Box(c.Key("new-md-confirm")).Padding(7, 16).Radius(8).
					Background(ColorAccent).Cursor(ui.CursorPointer)
				if okBtn.Clicked() {
					a.confirmCreateMarkdown()
				}
				okBtn.Children(func() {
					ui.Text(c, "创建并编辑").FontSize(fs(12)).Bold().TextColor(ColorAccentText)
				})
			})
		})
	})
}

func (a *AppController) confirmCreateMarkdown() {
	if a.store == nil {
		return
	}
	title := strings.TrimSpace(a.newMdTitleDraft)
	if title == "" {
		a.newMdErrText = "请输入笔记标题"
		return
	}
	var (
		created model.AssetItem
		err     error
	)
	if a.newMdSourceItemID != "" {
		created, err = a.store.CreateNoteFromSource(a.newMdSourceItemID, a.newMdMountUID, title, "")
	} else {
		created, err = a.store.CreateMountMarkdown(a.newMdMountUID, "", title, "", nil)
	}
	if err != nil {
		a.newMdErrText = err.Error()
		return
	}
	a.isNewMdModalOpen = false
	a.newMdErrText = ""
	a.view.SelectedItemID = created.ID
	a.view.MainBannerToast = fmt.Sprintf("已新建笔记「%s」", created.Title)
	a.openWorkbenchEditor(created.ID)
}

func (a *AppController) openNewSubdirModal(mountUID string) {
	a.isNewSubdirModalOpen = true
	a.newSubdirMountUID = mountUID
	a.newSubdirNameDraft = ""
	a.newSubdirErrText = ""
	a.invalidateAll()
}

func (a *AppController) renderNewSubdirModal(c *ui.Context) {
	if !a.isNewSubdirModalOpen {
		return
	}
	ui.Column(c.Key("new-subdir-overlay")).Fill().Center().Padding(24).Background(ui.RGBA(0, 0, 0, 0.30)).Children(func() {
		ui.Column(c.Key("new-subdir-card")).Width(400).Padding(20).Gap(12).Radius(14).
			Background(ColorWhite).Border(1, ColorInputBorder).Children(func() {
			ui.Text(c, "新建子目录").FontSize(fs(14.5)).Bold().TextColor(ColorInk)
			in := ui.TextInput(c.Key("new-subdir-in"), &a.newSubdirNameDraft).
				Placeholder("输入子目录名称…").FontSize(fs(12)).FillWidth()
			if in.Submitted() {
				a.confirmCreateSubdir()
			}
			if a.newSubdirErrText != "" {
				ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Background(ColorDangerBg).Border(1, ColorDangerBorder).Children(func() {
					ui.Text(c, a.newSubdirErrText).FontSize(fs(11.5)).Wrap().TextColor(ColorDangerAccent)
				})
			}
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				cancelBtn := ui.Box(c.Key("new-subdir-cancel")).Padding(7, 14).Radius(8).
					Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
				if cancelBtn.Clicked() {
					a.isNewSubdirModalOpen = false
				}
				cancelBtn.Children(func() {
					ui.Text(c, "取消").FontSize(fs(12)).TextColor(ColorTextPrimary)
				})
				okBtn := ui.Box(c.Key("new-subdir-confirm")).Padding(7, 16).Radius(8).
					Background(ColorAccent).Cursor(ui.CursorPointer)
				if okBtn.Clicked() {
					a.confirmCreateSubdir()
				}
				okBtn.Children(func() {
					ui.Text(c, "创建目录").FontSize(fs(12)).Bold().TextColor(ColorAccentText)
				})
			})
		})
	})
}

func (a *AppController) confirmCreateSubdir() {
	if a.store == nil {
		return
	}
	rel, err := a.store.CreateMountSubdir(a.newSubdirMountUID, "", strings.TrimSpace(a.newSubdirNameDraft))
	if err != nil {
		a.newSubdirErrText = err.Error()
		return
	}
	a.isNewSubdirModalOpen = false
	a.newSubdirErrText = ""
	a.view.MainBannerToast = fmt.Sprintf("已创建子目录「%s」", rel)
	a.invalidateAll()
}
