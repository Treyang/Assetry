package appui

import (
	"fmt"
	"strings"
	"time"

	"assetry/internal/core"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

const (
	feedThumbW    float32 = 112
	feedThumbH    float32 = 100
	feedMaxWidth  float32 = 820
	feedThumbRad  float32 = 10
	feedExcerptMx         = 150
)

// renderFeedView 渲染「收藏夹」固定采用的统一横向帖子流视图：
// 有图帖、有视频封面帖、无图纯文字帖全部走统一两栏横向卡片，居中留出舒适阅读宽度。
func (a *AppController) renderFeedView(c *ui.Context) {
	a.withModuleAppearance(AppearanceModuleFeed, func(m resolvedModuleStyle) {
		groups := a.view.FilteredGroups(a.store)
		if len(groups) == 0 {
			a.renderEmptyCanvas(c)
			return
		}

		renderScroll := func() {
			ui.Scroll(c.Key("feed-scroll")).Fill().TrackScroll(&a.feedScroll).Children(func() {
				ui.Column(c).FillWidth().AlignItems(ui.Center).Padding(16, 20).Children(func() {
					ui.Column(c).FillWidth().MaxWidth(feedMaxWidth).Gap(10).Children(func() {
						for _, group := range groups {
							a.renderFeedCard(c, group)
						}
					})
				})
			})
		}
		if m.HasOverride {
			ui.Themed(c, m.Theme).Fill().Background(ColorPaper).Children(renderScroll)
		} else {
			renderScroll()
		}
	})
}

// renderFeedCard 渲染单条横向帖子流卡片：左侧元信息/标题/正文摘录/引用/底行，右侧按需放固定圆角方图。
func (a *AppController) renderFeedCard(c *ui.Context, group core.ItemGroup) {
	cover := group.Cover
	isSel := groupContainsItem(group, a.view.SelectedItemID)
	tags := groupTags(group)
	post := core.ParseGroupPost(group)
	title := core.DisplayTitleForGroup(group)
	aiSummary := groupAISummary(group)
	aiStatus, aiModel, _ := groupAIStatusInfo(group)
	excerpt := feedPostExcerpt(group, post, title)
	platformLabel := feedPlatformDisplayName(group)

	authorName := strings.TrimSpace(post.AuthorName)
	if authorName == "" {
		authorName = strings.TrimSpace(cover.ExternalAuthorName)
	}
	authorHandle := strings.TrimSpace(post.AuthorHandle)
	if authorHandle == "" {
		authorHandle = strings.TrimSpace(cover.ExternalAuthorHandle)
	}
	publishedAt := strings.TrimSpace(post.PublishedAt)
	if publishedAt == "" {
		publishedAt = strings.TrimSpace(cover.ExternalPublishedAt)
	}

	bmp := resolveArtworkBitmap(a.bitmaps, cover)
	showRightThumb := bmp != nil || cover.Kind == core.AssetKindImage || group.HasVideo

	bdrW := float32(1)
	bdrC := ColorCardBorder
	bg := ColorSurface
	if isSel {
		bdrW = 2
		bdrC = ColorAccent
	}

	card := ui.Box(c.Key("feed-card-"+cover.ID)).FillWidth().Padding(14, 16).Radius(12).
		Background(bg).Border(bdrW, bdrC).Cursor(ui.CursorPointer).
		DragDataFrom(func() transfer.Data {
			return makeTransferDataForGroup(group)
		}, transfer.DragOptions{Operations: transfer.Copy})

	hovered := card.Hovered()
	if hovered && !isSel {
		card.Background(ColorPaper.Alpha(0.55))
	}
	if card.Clicks() >= 2 {
		a.view.SelectedItemID = cover.ID
		a.openQuickLookForGroup(group, 0)
	} else if card.Clicked() {
		a.view.SelectedItemID = cover.ID
	}

	card.Children(func() {
		ui.Row(c).FillWidth().Gap(14).AlignItems(ui.Start).Children(func() {
			// 左侧主内容区：无图无视频纯文字帖时右侧不占位，本列自动铺满整行
			ui.Column(c).Grow(1).MinWidth(0).Gap(6).Children(func() {
				// 顶行：平台徽标 + 作者名 / @handle + 发布时间 + 多图/视频轻量徽标
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Padding(2, 7).Radius(9).Background(ColorAccentSoft).Shrink(0).Children(func() {
						ui.Text(c, platformLabel).FontSize(fs(10)).Bold().TextColor(ColorAccent).NoWrap()
					})
					if authorName != "" {
						ui.Text(c, authorName).FontSize(fs(11.5)).Bold().TextColor(ColorTextPrimary).SingleLine().Ellipsis("…")
					}
					if authorHandle != "" {
						ui.Text(c, "@"+authorHandle).FontSize(fs(11)).TextColor(ColorTextMuted).SingleLine().Ellipsis("…")
					}
					if publishedAt != "" {
						ui.Text(c, "· "+publishedAt).FontSize(fs(10.5)).TextColor(ColorTextLight).NoWrap().Shrink(0)
					}
					ui.Box(c).Grow(1).MinWidth(0)
					if badgeText, badgeBg, badgeFg := feedAIBadge(aiStatus, aiModel, aiSummary); badgeText != "" {
						ui.Box(c).Padding(2, 6).Radius(8).Background(badgeBg).Shrink(0).Children(func() {
							ui.Text(c, badgeText).FontSize(fs(9.5)).Bold().TextColor(badgeFg).NoWrap()
						})
					}
					if group.HasVideo {
						ui.Box(c).Padding(2, 6).Radius(8).Background(ColorSoft).Shrink(0).Children(func() {
							ui.Text(c, "视频").FontSize(fs(9.5)).Bold().TextColor(ColorTextSecondary).NoWrap()
						})
					}
					if len(group.Members) > 1 {
						ui.Box(c).Padding(2, 6).Radius(8).Background(ColorSoft).Shrink(0).Children(func() {
							ui.Text(c, fmt.Sprintf("1/%d", len(group.Members))).FontSize(fs(9.5)).Bold().TextColor(ColorTextSecondary).NoWrap()
						})
					}
				})

				// 标题（AI 摘要标题或规则/手改标题）
				ui.Text(c, title).FontSize(fs(14.5)).Bold().LineHeight(1.32).Wrap().MaxLines(2).TextColor(ColorInk)

				// AI 概要优先展示；尚未生成概要时回退显示原帖正文摘录
				if aiSummary != "" {
					ui.Row(c).FillWidth().Padding(6, 9).Gap(7).Radius(8).Background(ColorAccentSoft.Alpha(0.55)).AlignItems(ui.Start).Children(func() {
						ui.Box(c).Width(2.5).Height(16).Shrink(0).Radius(1.5).Background(ColorAccent)
						ui.Text(c, aiSummary).FontSize(fs(12)).LineHeight(1.45).Wrap().MaxLines(3).TextColor(ColorTextPrimary).Grow(1).MinWidth(0)
					})
				} else if excerpt != "" {
					ui.Text(c, excerpt).FontSize(fs(12.5)).LineHeight(1.45).Wrap().MaxLines(3).TextColor(ColorTextSecondary)
				}

				// 轻量引用预告行
				quotedText := strings.TrimSpace(post.QuotedText)
				quotedAuthor := strings.TrimSpace(post.QuotedAuthor)
				if quotedText != "" || quotedAuthor != "" {
					quotePreview := feedQuotePreview(quotedAuthor, quotedText)
					ui.Row(c).FillWidth().Padding(5, 8).Gap(7).Radius(7).Background(ColorPaper).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Width(2.5).Height(14).Shrink(0).Radius(1.5).Background(ColorAccent.Alpha(0.55))
						ui.Text(c, quotePreview).FontSize(fs(11.5)).TextColor(ColorTextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					})
				}

				// 底行：标签胶囊 + 悬停快捷「复制」「预览」按钮
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Row(c).Grow(1).MinWidth(0).Gap(5).AlignItems(ui.Center).Clip().Children(func() {
						if len(tags) == 0 {
							ui.Text(c, "未打标").FontSize(fs(10.5)).TextColor(ColorTextLight).NoWrap()
						} else {
							limit := min(4, len(tags))
							for _, tag := range tags[:limit] {
								ui.Box(c).Padding(2, 7).Radius(9).Background(ColorAccentSoft).Shrink(0).Children(func() {
									ui.Text(c, "#"+tag).FontSize(fs(10)).Bold().TextColor(ColorAccent).NoWrap()
								})
							}
							if len(tags) > limit {
								ui.Text(c, fmt.Sprintf("+%d", len(tags)-limit)).FontSize(fs(10)).TextColor(ColorMuted).NoWrap().Shrink(0)
							}
						}
					})

					if hovered {
						copied := a.copiedTag == "feed-"+cover.ID && time.Now().Before(a.copiedUntil)
						copyBg := ColorSoft
						copyFg := ColorInk
						copyLbl := "复制"
						if copied {
							copyBg = ColorAccent
							copyFg = ColorAccentText
							copyLbl = "已复制"
						}
						cpBtn := ui.Box(c.Key("feed-cp-"+cover.ID)).Shrink(0).Padding(3, 9).Radius(8).
							Background(copyBg).Cursor(ui.CursorPointer)
						if cpBtn.Clicked() {
							a.copyPrimaryContent(cover, "feed-"+cover.ID)
						}
						cpBtn.Children(func() {
							ui.Text(c, copyLbl).FontSize(fs(10.5)).Bold().TextColor(copyFg).NoWrap()
						})

						qlBtn := ui.Box(c.Key("feed-ql-"+cover.ID)).Shrink(0).Padding(3, 9).Radius(8).
							Background(ColorSoft).Cursor(ui.CursorPointer)
						if qlBtn.Clicked() {
							a.view.SelectedItemID = cover.ID
							a.openQuickLookForGroup(group, 0)
						}
						qlBtn.Children(func() {
							ui.Text(c, "预览").FontSize(fs(10.5)).Bold().TextColor(ColorInk).NoWrap()
						})
					}
				})
			})

			// 右侧固定圆角方图区（仅在有位图、图片条目或视频帖时出现）
			if showRightThumb {
				a.renderFeedCardThumb(c, group, bmp, platformLabel, authorHandle)
			}
		})
	})
}

// renderFeedCardThumb 渲染帖子流卡片右侧固定圆角方图区（112×100 pt）：
//   - 有位图（含已下载的视频 poster_url 缩略图）：Cover 满幅渲染（竖长图偏上锚定 0.08），按需叠加播放标 / 1/N；
//   - 无位图且为视频帖：复用深炭暖灰播放方卡视觉风格；
//   - 无位图且为图片条目：回退统一缺失/占位绘制。
func (a *AppController) renderFeedCardThumb(c *ui.Context, group core.ItemGroup, bmp *ui.Bitmap, platformLabel, authorHandle string) {
	cover := group.Cover
	thumb := ui.Box(c.Key("feed-thumb-"+cover.ID)).Size(feedThumbW, feedThumbH).Shrink(0).
		Radius(feedThumbRad).Clip().Background(ColorPaper).Border(1, ColorLine)

	if bmp != nil {
		posY := float32(0.5)
		if bw, bh := bmp.Size(); bh > 0 && float32(bw)/float32(bh) < 0.72 {
			posY = 0.08
		}
		thumb.Children(func() {
			ui.Image(c, bmp).Size(feedThumbW, feedThumbH).Fit(ui.Cover).ObjectPosition(0.5, posY)
			if len(group.Members) > 1 {
				ui.Box(c).Absolute().Bottom(5).Right(5).Padding(1, 6).Radius(8).
					Background(ColorNotchBlack.Alpha(0.78)).Children(func() {
					ui.Text(c, fmt.Sprintf("1/%d", len(group.Members))).FontSize(fs(9)).Bold().TextColor(ColorNotchWhite).NoWrap()
				})
			}
		})
		if group.HasVideo {
			thumb.DrawOver(func(p *ui.Painter, r ui.Rect) {
				drawFeedPlayOverlay(p, r)
			})
		}
		return
	}

	if group.HasVideo {
		badgeLabel := platformLabel
		if authorHandle != "" {
			badgeLabel = "@" + authorHandle
		}
		thumb.Draw(func(p *ui.Painter, r ui.Rect) {
			p.Clip(r, 0, func() {
				drawXPostVideoCover(p, r, badgeLabel, true)
			})
		})
		return
	}

	// 图片条目但位图尚未解码或原文件缺失
	thumb.Children(func() {
		drawAssetArtworkFitted(c, a.bitmaps, cover, feedThumbW, feedThumbH, true, true)
	})
}

// drawFeedPlayOverlay 在已下载视频封面的缩略图上叠加轻量居中播放三角徽标。
func drawFeedPlayOverlay(p *ui.Painter, r ui.Rect) {
	badge := float32(30)
	cx, cy := r.X+r.W/2, r.Y+r.H/2
	p.Fill(ui.Rect{X: cx - badge/2, Y: cy - badge/2, W: badge, H: badge}, ColorNotchBlack.Alpha(0.62), badge/2)
	s := badge * 0.32
	tri := &ui.Path{}
	tri.MoveTo(cx-s*0.42, cy-s*0.58)
	tri.LineTo(cx-s*0.42, cy+s*0.58)
	tri.LineTo(cx+s*0.64, cy)
	tri.Close()
	p.FillPath(tri, ColorNotchWhite)
}

// feedPlatformDisplayName 返回组卡对应的外部平台展示名（兜底「收藏」）。
func feedPlatformDisplayName(group core.ItemGroup) string {
	pid := core.PlatformForGroup(group)
	if spec, ok := core.PlatformInfo(pid); ok && spec.DisplayName != "" {
		return spec.DisplayName
	}
	return "收藏"
}

// feedPostExcerpt 提取帖子流正文精炼摘录：去裸链接与连续空白，避免与标题完全重复，超长截断。
func feedPostExcerpt(group core.ItemGroup, post core.ExternalPostContent, title string) string {
	raw := strings.TrimSpace(post.Text)
	if raw == "" {
		raw = strings.TrimSpace(group.Cover.ExternalPostText)
	}
	if raw == "" && !core.IsXPostGroup(group) {
		raw = strings.TrimSpace(group.Cover.Note)
	}
	if raw == "" {
		return ""
	}
	cleaned := stripURLsAndCollapseWhitespace(raw)
	if cleaned == "" || cleaned == strings.TrimSpace(title) {
		return ""
	}
	runes := []rune(cleaned)
	if len(runes) <= feedExcerptMx {
		return cleaned
	}
	return strings.TrimSpace(string(runes[:feedExcerptMx-1])) + "…"
}

// feedQuotePreview 拼接轻量引用预告行文本。
func feedQuotePreview(author, text string) string {
	cleaned := stripURLsAndCollapseWhitespace(text)
	switch {
	case author != "" && cleaned != "":
		return fmt.Sprintf("引用 %s：%s", author, cleaned)
	case cleaned != "":
		return "引用：" + cleaned
	default:
		return "引用 " + author
	}
}

// stripURLsAndCollapseWhitespace 去掉正文里的裸 http/https 链接并折叠连续空白。
func stripURLsAndCollapseWhitespace(raw string) string {
	fields := strings.Fields(strings.TrimSpace(raw))
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if strings.HasPrefix(f, "http://") || strings.HasPrefix(f, "https://") {
			continue
		}
		out = append(out, f)
	}
	return strings.TrimSpace(strings.Join(out, " "))
}

// groupAISummary 提取组卡的 AI 完整概要（封面优先，兜底组内其余成员）。
func groupAISummary(group core.ItemGroup) string {
	if s := strings.TrimSpace(group.Cover.AISummary); s != "" {
		return s
	}
	for _, m := range group.Members {
		if s := strings.TrimSpace(m.AISummary); s != "" {
			return s
		}
	}
	return ""
}

// groupAIStatusInfo 汇总组卡的 AI 摘要状态、使用模型与失败提示。
func groupAIStatusInfo(group core.ItemGroup) (status, model, errMsg string) {
	status = strings.ToLower(strings.TrimSpace(group.Cover.AITitleStatus))
	model = strings.TrimSpace(group.Cover.AITitleModel)
	errMsg = strings.TrimSpace(group.Cover.AITitleError)
	for _, m := range group.Members {
		st := strings.ToLower(strings.TrimSpace(m.AITitleStatus))
		if status == "" || st == "processing" || (st == "pending" && status != "processing") {
			status = st
		}
		if model == "" {
			model = strings.TrimSpace(m.AITitleModel)
		}
		if errMsg == "" {
			errMsg = strings.TrimSpace(m.AITitleError)
		}
	}
	return status, model, errMsg
}

// groupAIOutputs 返回组卡下持久化在 external_meta.ai_outputs 中的全部 AI 规则产出。
func groupAIOutputs(group core.ItemGroup) []core.AIRuleOutputRecord {
	if len(group.Cover.AIOutputs) > 0 {
		return group.Cover.AIOutputs
	}
	for _, m := range group.Members {
		if len(m.AIOutputs) > 0 {
			return m.AIOutputs
		}
	}
	return nil
}

// feedAIBadge 计算帖子流顶行右侧的轻量 AI 状态/模型徽标文案与配色。
func feedAIBadge(status, model, summary string) (string, ui.Color, ui.Color) {
	switch status {
	case "processing", "pending":
		return "AI 摘要中…", ColorAccentSoft, ColorAccent
	case "failed":
		return "AI 失败", ColorDangerBg, ColorDangerText
	}
	if summary != "" || model != "" {
		if model != "" {
			runes := []rune(model)
			if len(runes) > 16 {
				model = string(runes[:15]) + "…"
			}
			return "AI · " + model, ColorAccentSoft, ColorAccent
		}
		return "AI", ColorAccentSoft, ColorAccent
	}
	return "", ui.Color{}, ui.Color{}
}
