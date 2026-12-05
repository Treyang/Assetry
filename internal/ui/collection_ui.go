package appui

import (
	"fmt"
	"strings"

	"assetry/internal/core/model"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// MARK: - 收藏夹顶部操作栏（「＋ 记一条」记事本快记 + 导出 Markdown）

func (a *AppController) renderCollectionActionBar(c *ui.Context) {
	if a.store == nil || !a.store.IsHubMode() || a.view.SidebarFilter.Kind != model.FilterCollections {
		return
	}
	ui.Column(c.Key("collection-action-bar")).FillWidth().Background(ColorPaper).Children(func() {
		ui.Row(c).FillWidth().Padding(8, 16).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "收藏夹独立存放书签、网页剪藏与随手记事，不污染资产页；有价值时可一键转存为正式资产。").
				FontSize(fs(11)).TextColor(ColorTextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")

			noteBtn := ui.Box(c.Key("coll-quick-note-btn")).Shrink(0).Padding(5, 12).Radius(8).
				Background(ColorAccent).Cursor(ui.CursorPointer)
			if noteBtn.Clicked() {
				a.openCollectionNoteModal()
			}
			noteBtn.Children(func() {
				ui.Text(c, "＋ 记一条").FontSize(fs(11.5)).Bold().TextColor(ColorAccentText).NoWrap()
			})

			expBtn := ui.Box(c.Key("coll-export-md-btn")).Shrink(0).Padding(5, 11).Radius(8).
				Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
			if expBtn.Clicked() {
				a.exportCollectionsMarkdownAsync()
			}
			expBtn.Children(func() {
				ui.Text(c, "导出 Markdown…").FontSize(fs(11.5)).TextColor(ColorInk).NoWrap()
			})
		})
		ui.Box(c).FillWidth().Height(1).Background(ColorSidebarDivider)
	})
}

// MARK: - 收藏夹「＋ 记一条」弹窗

func (a *AppController) openCollectionNoteModal() {
	a.isCollNoteModalOpen = true
	a.collNoteTitleDraft = ""
	a.collNoteBodyDraft = ""
	a.collNoteURLDraft = ""
	a.collNoteTagsDraft = ""
	a.collNoteErrText = ""
	a.invalidateAll()
}

func (a *AppController) renderCollectionNoteModal(c *ui.Context) {
	if !a.isCollNoteModalOpen {
		return
	}
	ui.Column(c.Key("coll-note-overlay")).Fill().Center().Padding(24).Background(ui.RGBA(0, 0, 0, 0.30)).Children(func() {
		ui.Column(c.Key("coll-note-card")).Width(480).Padding(20).Gap(11).Radius(14).
			Background(ColorWhite).Border(1, ColorInputBorder).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Text(c, "记一条到收藏夹").FontSize(fs(14.5)).Bold().TextColor(ColorInk).Grow(1)
				closeBtn := ui.Box(c.Key("coll-note-close")).Padding(4, 8).Radius(6).Cursor(ui.CursorPointer)
				if closeBtn.Clicked() {
					a.isCollNoteModalOpen = false
				}
				closeBtn.Children(func() {
					ui.Text(c, "✕").FontSize(fs(12)).TextColor(ColorMuted)
				})
			})

			ui.TextInput(c.Key("coll-note-title"), &a.collNoteTitleDraft).
				Placeholder("标题（可选，留空自动提取首行）").FontSize(fs(12)).FillWidth()
			ui.TextArea(c.Key("coll-note-body"), &a.collNoteBodyDraft).
				Placeholder("记下随手想法、摘录或备忘…").FontSize(fs(12)).FillWidth().Height(110)
			ui.TextInput(c.Key("coll-note-url"), &a.collNoteURLDraft).
				Placeholder("来源链接（可选，如 https://...）").FontSize(fs(11.5)).FillWidth()
			ui.TextInput(c.Key("coll-note-tags"), &a.collNoteTagsDraft).
				Placeholder("标签（可选，逗号或空格分隔）").FontSize(fs(11.5)).FillWidth()

			if a.collNoteErrText != "" {
				ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Background(ColorDangerBg).Border(1, ColorDangerBorder).Children(func() {
					ui.Text(c, a.collNoteErrText).FontSize(fs(11.5)).Wrap().TextColor(ColorDangerAccent)
				})
			}

			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				cancelBtn := ui.Box(c.Key("coll-note-cancel")).Padding(7, 14).Radius(8).
					Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
				if cancelBtn.Clicked() {
					a.isCollNoteModalOpen = false
				}
				cancelBtn.Children(func() {
					ui.Text(c, "取消").FontSize(fs(12)).TextColor(ColorTextPrimary)
				})
				okBtn := ui.Box(c.Key("coll-note-save")).Padding(7, 16).Radius(8).
					Background(ColorAccent).Cursor(ui.CursorPointer)
				if okBtn.Clicked() {
					a.confirmCreateCollectionNote()
				}
				okBtn.Children(func() {
					ui.Text(c, "存入收藏夹").FontSize(fs(12)).Bold().TextColor(ColorAccentText)
				})
			})
		})
	})
}

func (a *AppController) confirmCreateCollectionNote() {
	if a.store == nil {
		return
	}
	var tags []string
	rawTags := strings.ReplaceAll(a.collNoteTagsDraft, "，", ",")
	for _, part := range strings.FieldsFunc(rawTags, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
		if t := strings.TrimSpace(strings.TrimPrefix(part, "#")); t != "" {
			tags = append(tags, t)
		}
	}
	item, err := a.store.CreateCollectionNote(a.collNoteTitleDraft, a.collNoteBodyDraft, a.collNoteURLDraft, tags)
	if err != nil {
		a.collNoteErrText = err.Error()
		return
	}
	a.isCollNoteModalOpen = false
	a.collNoteErrText = ""
	a.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterCollections}
	a.view.SelectedItemID = item.ID
	a.view.MainBannerToast = fmt.Sprintf("已记入收藏夹「%s」", item.Title)
	a.invalidateAll()
}

// MARK: - 检查器：收藏夹「转存为资产」入口与目标挂载选择弹窗

func (a *AppController) renderInspectorSaveToAssetCard(c *ui.Context, group model.ItemGroup) {
	if a.store == nil || !a.store.IsHubMode() {
		return
	}
	if !isGroupInCollection(group) {
		return
	}
	cover := group.Cover
	savedUIDs, _ := a.store.SavedAssetUIDsForSource(cover.UID)
	isSaved := len(savedUIDs) > 0

	ui.Row(c.Key("insp-save-asset-bar")).FillWidth().Padding(8, 10).Gap(8).AlignItems(ui.Center).
		Radius(9).Background(ColorWhite).Border(1, ColorInputBorder).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			lbl := "收藏夹暂存条目"
			if isSaved {
				lbl = fmt.Sprintf("已转存为资产（%d 项）", len(savedUIDs))
			}
			ui.Text(c, lbl).FontSize(fs(11.5)).Bold().TextColor(ColorInk)
			ui.Text(c, "转存将落真实文件并记录双向血缘，原收藏保留不动。").FontSize(fs(10.5)).Wrap().TextColor(ColorTextMuted)
		})
		btn := ui.Box(c.Key("insp-save-to-asset")).Shrink(0).Padding(6, 12).Radius(8).
			Background(ColorAccent).Cursor(ui.CursorPointer)
		if btn.Clicked() {
			a.openSaveToAssetModal(cover.ID)
		}
		btn.Children(func() {
			btnLbl := "转存为资产"
			if isSaved {
				btnLbl = "再次转存"
			}
			ui.Text(c, btnLbl).FontSize(fs(11.5)).Bold().TextColor(ColorAccentText).NoWrap()
		})
	})
}

func (a *AppController) openSaveToAssetModal(itemID string) {
	a.saveToAssetItemID = itemID
	a.saveToAssetMountUID = ""
	a.saveToAssetErrText = ""
	if a.store != nil {
		// 优先预选第一个用户资产/混合可写文件夹，其次回落收件箱
		for _, m := range a.store.VisibleMounts() {
			if m.State == model.MountStateOnline && m.Capability.CanWrite() && m.Kind != model.MountKindSystemInbox {
				a.saveToAssetMountUID = m.UID
				break
			}
		}
		if a.saveToAssetMountUID == "" {
			if inbox, ok := a.store.InboxMount(); ok && inbox.State == model.MountStateOnline && inbox.Capability.CanWrite() {
				a.saveToAssetMountUID = inbox.UID
			}
		}
	}
	a.invalidateAll()
}

func (a *AppController) renderSaveToAssetModal(c *ui.Context) {
	if a.saveToAssetItemID == "" {
		return
	}
	var writable []model.Mount
	for _, m := range a.store.VisibleMounts() {
		if m.State == model.MountStateOnline && m.Capability.CanWrite() {
			writable = append(writable, m)
		}
	}

	ui.Column(c.Key("save-asset-overlay")).Fill().Center().Padding(24).Background(ui.RGBA(0, 0, 0, 0.30)).Children(func() {
		ui.Column(c.Key("save-asset-card")).Width(450).Padding(20).Gap(12).Radius(14).
			Background(ColorWhite).Border(1, ColorInputBorder).Children(func() {
			ui.Text(c, "转存为正式资产").FontSize(fs(14.5)).Bold().TextColor(ColorInk)
			ui.Text(c, "图片将同卷零拷贝复制到目标文件夹，纯文字/链接帖渲染为 Markdown，并自动写入双向血缘；原收藏保留并标「已转存」。").
				FontSize(fs(11.5)).Wrap().TextColor(ColorTextMuted)

			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Text(c, "选择目标可写文件夹").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary)
				if len(writable) == 0 {
					ui.Text(c, "暂无在线可写文件夹，请先在侧栏添加或开启可写权限。").FontSize(fs(11.5)).TextColor(ColorDangerAccent)
				} else {
					ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
						for _, m := range writable {
							m := m
							sel := strings.EqualFold(a.saveToAssetMountUID, m.UID)
							bg, bdr, fg := ColorSurface, ColorLine, ColorTextSecondary
							if sel {
								bg, bdr, fg = ColorAccentSoft, ColorAccent, ColorAccent
							}
							btn := ui.Box(c.Key("save-asset-mount-"+m.UID)).Padding(6, 11).Radius(8).
								Background(bg).Border(1, bdr).Cursor(ui.CursorPointer)
							if btn.Clicked() {
								a.saveToAssetMountUID = m.UID
							}
							btn.Children(func() {
								ui.Text(c, m.DisplayName).FontSize(fs(11.5)).Bold().TextColor(fg).NoWrap()
							})
						}
					})
				}
			})

			if a.saveToAssetErrText != "" {
				ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Background(ColorDangerBg).Border(1, ColorDangerBorder).Children(func() {
					ui.Text(c, a.saveToAssetErrText).FontSize(fs(11.5)).Wrap().TextColor(ColorDangerAccent)
				})
			}

			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				cancelBtn := ui.Box(c.Key("save-asset-cancel")).Padding(7, 14).Radius(8).
					Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
				if cancelBtn.Clicked() {
					a.saveToAssetItemID = ""
				}
				cancelBtn.Children(func() {
					ui.Text(c, "取消").FontSize(fs(12)).TextColor(ColorTextPrimary)
				})
				if len(writable) > 0 {
					okBtn := ui.Box(c.Key("save-asset-confirm")).Padding(7, 16).Radius(8).
						Background(ColorAccent).Cursor(ui.CursorPointer)
					if okBtn.Clicked() {
						a.confirmSaveToAsset()
					}
					okBtn.Children(func() {
						ui.Text(c, "确认转存").FontSize(fs(12)).Bold().TextColor(ColorAccentText)
					})
				}
			})
		})
	})
}

func (a *AppController) confirmSaveToAsset() {
	if a.store == nil || a.saveToAssetItemID == "" {
		return
	}
	res, err := a.store.SaveCollectionGroupToAsset(a.saveToAssetItemID, a.saveToAssetMountUID)
	if err != nil {
		a.saveToAssetErrText = err.Error()
		return
	}
	a.saveToAssetItemID = ""
	a.saveToAssetErrText = ""
	a.view.MainBannerToast = fmt.Sprintf("已转存 %d 项到「%s」（已建双向血缘，原收藏已标「已转存」）",
		len(res.CreatedItems), res.TargetMount.DisplayName)
	a.invalidateAll()
}

// MARK: - 导出收藏夹 Markdown & 导出元数据 JSON 对话框

func (a *AppController) exportCollectionsMarkdownAsync() {
	go func() {
		parent := a.mainWin
		if a.isSettingsWinOpen && a.settingsWin != nil {
			parent = a.settingsWin
		}
		dest, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      parent,
			Title:       "导出收藏夹为 Markdown",
			ButtonLabel: "导出",
			DefaultPath: "assetry-collections.md",
		})
		if err != nil || strings.TrimSpace(dest) == "" {
			return
		}
		target := a.mainWin
		if target == nil {
			target = a.settingsWin
		}
		if target != nil {
			target.Update(func() {
				res, expErr := a.store.ExportCollectionsMarkdown(dest)
				if expErr != nil {
					a.view.MainBannerToast = "导出收藏夹 Markdown 失败：" + expErr.Error()
				} else {
					a.view.MainBannerToast = fmt.Sprintf("已导出 %d 组收藏到 %s", res.GroupCount, res.OutputPath)
				}
				a.invalidateAll()
			})
		}
	}()
}

func (a *AppController) exportLibraryMetadataJSONAsync() {
	go func() {
		parent := a.settingsWin
		if parent == nil {
			parent = a.mainWin
		}
		dest, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      parent,
			Title:       "导出 assetry 元数据 JSON",
			ButtonLabel: "导出",
			DefaultPath: "assetry-metadata.json",
		})
		if err != nil || strings.TrimSpace(dest) == "" {
			return
		}
		target := a.mainWin
		if target == nil {
			target = a.settingsWin
		}
		if target != nil {
			target.Update(func() {
				res, expErr := a.store.ExportLibraryMetadataJSON(dest)
				if expErr != nil {
					a.view.MainBannerToast = "导出元数据 JSON 失败：" + expErr.Error()
				} else {
					a.view.MainBannerToast = fmt.Sprintf("已导出 %d 条元数据与 %d 条血缘到 %s", res.ItemCount, res.RelationCount, res.OutputPath)
				}
				a.invalidateAll()
			})
		}
	}()
}
