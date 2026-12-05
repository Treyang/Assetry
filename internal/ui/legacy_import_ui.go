package appui

import (
	"fmt"
	"strings"

	"assetry/internal/core"
	"assetry/internal/core/model"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// MARK: - 主窗顶部旧 V3 库非阻塞导入横幅 & ≤5 条样本预演弹窗

func (a *AppController) renderLegacyImportBanner(c *ui.Context) {
	if a.store == nil || !a.store.IsHubMode() || a.pendingLegacyDir == "" || a.legacyBannerDismissed {
		return
	}
	ui.Row(c.Key("legacy-import-banner")).FillWidth().Padding(9, 16).Gap(10).AlignItems(ui.Center).
		Background(ColorAccentSoft.Alpha(0.75)).Border(1, ColorAccent.Alpha(0.35)).Children(func() {
		ui.Box(c).Size(8, 8).Radius(4).Shrink(0).Background(ColorAccent)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, "检测到旧版资产库，可一键只读无损导入").
				FontSize(fs(12)).Bold().TextColor(ColorInk).SingleLine().Ellipsis("…")
			ui.Text(c, fmt.Sprintf("路径：%s · 仅预演并导入索引与标签，旧库磁盘零修改。", a.pendingLegacyDir)).
				FontSize(fs(11)).TextColor(ColorTextMuted).SingleLine().Ellipsis("…")
		})
		prevBtn := ui.Box(c.Key("legacy-banner-preview")).Shrink(0).Padding(5, 12).Radius(7).
			Background(ColorAccent).Cursor(ui.CursorPointer)
		if prevBtn.Clicked() {
			a.openLegacyImportPreview(a.pendingLegacyDir)
		}
		prevBtn.Children(func() {
			ui.Text(c, "预览导入").FontSize(fs(11.5)).Bold().TextColor(ColorAccentText).NoWrap()
		})

		dismissBtn := ui.Box(c.Key("legacy-banner-dismiss")).Shrink(0).Padding(5, 10).Radius(7).
			Background(ColorWhite).Border(1, ColorLine).Cursor(ui.CursorPointer)
		if dismissBtn.Clicked() {
			a.legacyBannerDismissed = true
		}
		dismissBtn.Children(func() {
			ui.Text(c, "暂不导入").FontSize(fs(11.5)).TextColor(ColorTextSecondary).NoWrap()
		})
	})
}

func (a *AppController) openLegacyImportPreview(legacyDir string) {
	if a.store == nil {
		return
	}
	preview, err := a.store.PreviewLegacyLibrary(legacyDir)
	if err != nil {
		a.view.MainBannerToast = "预演旧资产库失败：" + err.Error()
		a.invalidateAll()
		return
	}
	a.legacyImportPreview = &preview
	a.legacyImportNameDraft = preview.DisplayName
	a.legacyImportErrText = ""
	a.invalidateAll()
}

func (a *AppController) renderLegacyImportPreviewModal(c *ui.Context) {
	prev := a.legacyImportPreview
	if prev == nil {
		return
	}
	ui.Column(c.Key("legacy-preview-overlay")).Fill().Center().Padding(24).Background(ui.RGBA(0, 0, 0, 0.34)).Children(func() {
		ui.Column(c.Key("legacy-preview-card")).Width(560).Padding(20).Gap(12).Radius(14).
			Background(ColorWhite).Border(1, ColorInputBorder).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Text(c, "旧版资产库导入预演（最多 5 条样本对比）").FontSize(fs(14.5)).Bold().TextColor(ColorInk).Grow(1)
				closeBtn := ui.Box(c.Key("legacy-preview-close")).Padding(4, 8).Radius(6).Cursor(ui.CursorPointer)
				if closeBtn.Clicked() {
					a.legacyImportPreview = nil
					a.legacyImportErrText = ""
				}
				closeBtn.Children(func() {
					ui.Text(c, "✕").FontSize(fs(12)).TextColor(ColorMuted)
				})
			})

			ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Background(ColorPaper).Border(1, ColorLine).Children(func() {
				ui.Column(c).FillWidth().Gap(3).Children(func() {
					ui.Text(c, prev.LegacyDir).FontSize(fs(11)).Wrap().Selectable().TextColor(ColorTextSecondary)
					ui.Text(c, fmt.Sprintf("总计 %d 条 · 资产 %d 条 · 收藏夹 %d 条 · 标签 %d 个 · 含图中文字 %d 条",
						prev.TotalItems, prev.AssetCount, prev.CollectionCount, prev.TagCount, prev.OCRCount)).
						FontSize(fs(11.5)).Bold().TextColor(ColorInk)
				})
			})

			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "导入后文件夹名称").FontSize(fs(11.5)).Bold().TextColor(ColorTextSecondary).Shrink(0)
				ui.TextInput(c.Key("legacy-preview-name"), &a.legacyImportNameDraft).
					Placeholder("旧资产库").FontSize(fs(12)).Grow(1).MinWidth(0)
			})

			// 样本前后对比列表（≤5 条）
			ui.Column(c).FillWidth().Gap(6).Children(func() {
				ui.Text(c, fmt.Sprintf("样本前后对比（展示前 %d 条）", len(prev.Samples))).
					FontSize(fs(11)).Bold().TextColor(ColorTextMuted)
				if len(prev.Samples) == 0 {
					ui.Box(c).FillWidth().Padding(10).Radius(8).Background(ColorPaper).Children(func() {
						ui.Text(c, "旧库中没有活跃条目，确认后仍会以「旧资产库」挂载以便后续扫描。").
							FontSize(fs(11.5)).TextColor(ColorTextMuted)
					})
				} else {
					for i, sample := range prev.Samples {
						sample := sample
						destLabel := "正式资产"
						destBg := ColorAccentSoft
						destFg := ColorAccent
						if sample.NewSpace == model.ItemSpaceCollection {
							destLabel = "收藏夹"
							destBg = ColorSoft
							destFg = ColorInk
						} else if sample.NewTier == model.AssetTierSource {
							destLabel = "原始资料"
							destBg = ColorSoft
							destFg = ColorInk
						}
						oldDesc := sample.OldPath
						if oldDesc == "" {
							oldDesc = "无本地文件（" + sample.Kind.DisplayName() + "）"
						}
						var extras []string
						if len(sample.Tags) > 0 {
							extras = append(extras, fmt.Sprintf("%d 个标签", len(sample.Tags)))
						}
						if sample.HasOCR {
							extras = append(extras, "含 OCR")
						}
						if len(sample.UID) >= 8 {
							extras = append(extras, "UID …"+sample.UID[len(sample.UID)-6:])
						}

						ui.Row(c.Key(fmt.Sprintf("legacy-sample-%d", i))).FillWidth().Padding(7, 10).Gap(8).AlignItems(ui.Center).
							Radius(8).Background(ColorPaper).Border(1, ColorLine).Children(func() {
							ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
								ui.Text(c, sample.Title).FontSize(fs(12)).Bold().TextColor(ColorInk).SingleLine().Ellipsis("…")
								sub := oldDesc
								if len(extras) > 0 {
									sub += " · " + strings.Join(extras, " · ")
								}
								ui.Text(c, sub).FontSize(fs(10.5)).TextColor(ColorTextMuted).SingleLine().Ellipsis("…")
							})
							ui.Text(c, "→").FontSize(fs(11)).TextColor(ColorMuted).Shrink(0)
							ui.Box(c).Padding(3, 8).Radius(6).Background(destBg).Shrink(0).Children(func() {
								ui.Text(c, destLabel).FontSize(fs(10.5)).Bold().TextColor(destFg).NoWrap()
							})
						})
					}
				}
			})

			ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Background(ColorWarnBg).Border(1, ColorWarnBorder).Children(func() {
				ui.Text(c, "安全承诺：导入全程对旧库磁盘字节零修改，原文件不搬移、不改写旧库 SQLite，旧版 App 仍随时可打开回滚。").
					FontSize(fs(11)).Wrap().TextColor(ColorTextSecondary)
			})

			if prev.AlreadyImported {
				ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Background(ColorDangerBg).Border(1, ColorDangerBorder).Children(func() {
					ui.Text(c, "该旧资产库已经导入过，无需重复导入。").FontSize(fs(11.5)).TextColor(ColorDangerAccent)
				})
			}
			if a.legacyImportErrText != "" {
				ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Background(ColorDangerBg).Border(1, ColorDangerBorder).Children(func() {
					ui.Text(c, a.legacyImportErrText).FontSize(fs(11.5)).Wrap().TextColor(ColorDangerAccent)
				})
			}

			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				cancelBtn := ui.Box(c.Key("legacy-preview-cancel")).Padding(7, 14).Radius(8).
					Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
				if cancelBtn.Clicked() {
					a.legacyImportPreview = nil
					a.legacyImportErrText = ""
				}
				cancelBtn.Children(func() {
					ui.Text(c, "取消").FontSize(fs(12)).TextColor(ColorTextPrimary).NoWrap()
				})

				if !prev.AlreadyImported {
					okBtn := ui.Box(c.Key("legacy-preview-confirm")).Padding(7, 16).Radius(8).
						Background(ColorAccent).Cursor(ui.CursorPointer)
					if okBtn.Clicked() {
						a.confirmLegacyLibraryImport()
					}
					okBtn.Children(func() {
						ui.Text(c, "确认无损导入").FontSize(fs(12)).Bold().TextColor(ColorAccentText).NoWrap()
					})
				}
			})
		})
	})
}

func (a *AppController) confirmLegacyLibraryImport() {
	if a.store == nil || a.legacyImportPreview == nil {
		return
	}
	res, err := a.store.ImportLegacyLibrary(a.legacyImportPreview.LegacyDir, strings.TrimSpace(a.legacyImportNameDraft))
	if err != nil {
		a.legacyImportErrText = err.Error()
		a.invalidateAll()
		return
	}
	a.legacyImportPreview = nil
	a.legacyImportErrText = ""
	a.pendingLegacyDir = ""
	a.legacyBannerDismissed = true
	a.view.SidebarFilter = model.SidebarFilter{Kind: model.FilterAssets}
	a.view.SyncSelectionAfterReload(a.store)
	a.view.MainBannerToast = fmt.Sprintf("已无损导入「%s」：共 %d 条（资产 %d、收藏夹 %d）",
		res.Mount.DisplayName, res.ImportedItems, res.AssetCount, res.CollectionCount)
	a.invalidateAll()
	a.pumpOCR()
	a.pumpThumb()
}

// MARK: - 主窗内嵌数据库损坏恢复卡（取消独立引导窗后在主窗处理损坏）

func (a *AppController) renderMainWindowDatabaseCorruptFallback(c *ui.Context) {
	cs := a.store.CorruptState
	ui.Column(c.Key("main-corrupt-fallback")).Fill().Center().Padding(32).Children(func() {
		ui.Column(c).Width(500).Padding(22).Gap(12).Radius(14).Background(ColorDangerBg).Border(1, ColorDangerBorder).Children(func() {
			ui.Text(c, "本地索引数据库已损坏").FontSize(fs(15.5)).Bold().TextColor(ColorDangerText)
			ui.Text(c, fmt.Sprintf("%s。为保护数据，不会自动清空或覆盖原备份与您的文件夹原文件。", cs.ErrorText)).
				FontSize(fs(12)).LineHeight(1.45).Wrap().TextColor(ColorDangerAccent)

			if cs.LatestBackupPath != "" {
				ui.Text(c, fmt.Sprintf("检测到最近可用备份：%s", cs.LatestBackupPath)).
					FontSize(fs(11.5)).Wrap().TextColor(ColorTextSecondary)
			} else {
				ui.Text(c, "当前没有可用每日备份：可尝试只读保护模式查看，或改选新的数据目录。").
					FontSize(fs(11.5)).Wrap().TextColor(ColorTextSecondary)
			}

			ui.Row(c).FillWidth().Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
				if cs.LatestBackupPath != "" {
					restoreBtn := ui.Box(c.Key("main-corrupt-restore")).Grow(1).Padding(8, 12).Radius(8).
						Background(ColorDangerAccent).Center().Cursor(ui.CursorPointer)
					if restoreBtn.Clicked() {
						if a.store.RestoreFromLatestBackup() {
							a.onLibraryBound()
							a.scanAllMountsAsync()
						}
						a.invalidateAll()
					}
					restoreBtn.Children(func() {
						ui.Text(c, "从最近备份恢复（推荐）").FontSize(fs(12)).Bold().TextColor(ColorWhite).NoWrap()
					})
				}

				roBtn := ui.Box(c.Key("main-corrupt-readonly")).Padding(8, 12).Radius(8).
					Background(ColorWhite).Border(1, ColorInputBorder).Cursor(ui.CursorPointer)
				if roBtn.Clicked() {
					if a.store.OpenInReadOnlyProtection() {
						a.onLibraryBound()
					}
					a.invalidateAll()
				}
				roBtn.Children(func() {
					ui.Text(c, "只读保护模式打开").FontSize(fs(12)).TextColor(ColorTextPrimary).NoWrap()
				})

				switchBtn := ui.Box(c.Key("main-corrupt-switch-dir")).Padding(8, 12).Radius(8).
					Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
				if switchBtn.Clicked() {
					a.pickAlternativeHubDataDirAsync()
				}
				switchBtn.Children(func() {
					ui.Text(c, "改选数据目录…").FontSize(fs(12)).TextColor(ColorTextSecondary).NoWrap()
				})
			})
		})
	})
}

func (a *AppController) pickAlternativeHubDataDirAsync() {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:            a.mainWin,
			Title:             "选择或新建 assetry 数据目录",
			ButtonLabel:       "使用此目录",
			Directory:         true,
			CreateDirectories: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		if a.mainWin != nil {
			a.mainWin.Update(func() {
				if err := a.store.OpenHub(paths[0]); err != nil {
					if !a.store.CorruptState.IsActive {
						a.view.MainBannerToast = "打开数据目录失败：" + err.Error()
					}
				} else {
					a.store.CorruptState = core.DatabaseCorruptState{}
					a.onLibraryBound()
					a.scanAllMountsAsync()
				}
				a.invalidateAll()
			})
		}
	}()
}
