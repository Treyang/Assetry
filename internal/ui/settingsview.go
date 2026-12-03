package appui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"assetry/internal/core"
	"github.com/egoist/mygo/ui"
)

// settingsSectionDef 描述设置页左侧目录中的一个可扩展分区。
// 未来新增 MCP、蒸馏规则、外部挂载等模块时，只需在 allSettingsSections 中追加一项，无需改页面骨架。
type settingsSectionDef struct {
	Kind     SettingsSectionKind
	Icon     string
	Title    string
	Subtitle string
	Render   func(a *AppController, c *ui.Context)
}

// allSettingsSections 返回设置页有序分区列表（首期内置 3 个分区）。
func allSettingsSections() []settingsSectionDef {
	return []settingsSectionDef{
		{
			Kind:     SettingsSectionAI,
			Icon:     "✦",
			Title:    "AI 标题摘要",
			Subtitle: "OpenAI 兼容接口",
			Render:   (*AppController).renderSettingsAISection,
		},
		{
			Kind:     SettingsSectionBridge,
			Icon:     "⇄",
			Title:    "浏览器扩展桥接",
			Subtitle: "本机监听与配对",
			Render:   (*AppController).renderSettingsBridgeSection,
		},
		{
			Kind:     SettingsSectionLibrary,
			Icon:     "◫",
			Title:    "资产库与数据",
			Subtitle: "路径、状态与备份",
			Render:   (*AppController).renderSettingsLibrarySection,
		},
	}
}

// openSettingsView 打开设置页并按需加载当前配置草稿（默认落回 AI 标题摘要分区）。
func (a *AppController) openSettingsView(section SettingsSectionKind) {
	if section != "" {
		a.view.SettingsSection = section
	} else if a.view.SettingsSection == "" {
		a.view.SettingsSection = SettingsSectionAI
	}
	a.view.IsSettingsOpen = true
	a.syncSettingsAIDrafts(false)
}

// syncSettingsAIDrafts 从 store 加载 AI 配置草稿；强制重置明文展开态以保护 API Key 不外露。
// 当 force 为 false 且当前存在未保存草稿或正在编辑 Key 时，绝不静默覆盖用户输入。
func (a *AppController) syncSettingsAIDrafts(force bool) {
	if !force && a.settingsAIDraftLoaded && (a.settingsAIDirty || a.settingsAIEditingKey || a.isSettingsAIDraftModified()) {
		return
	}
	cfg := core.DefaultAIConfig()
	if a.store != nil {
		cfg = a.store.AIConfig()
	}
	a.settingsAILoadedSnap = cfg
	a.settingsAIEnabled = cfg.Enabled
	a.settingsAIBaseURL = cfg.BaseURL
	a.settingsAIModel = cfg.Model
	a.settingsAIAPIKey = cfg.APIKey
	timeoutSec := cfg.TimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = 20
	}
	a.settingsAITimeoutText = strconv.Itoa(timeoutSec)
	a.settingsAIShowKey = false
	a.settingsAIEditingKey = false
	a.settingsAIDirty = false
	a.settingsAIDraftLoaded = true
}

// isSettingsAIDraftModified 判断当前设置页表单草稿是否偏离上次加载的已保存配置快照。
func (a *AppController) isSettingsAIDraftModified() bool {
	if !a.settingsAIDraftLoaded {
		return false
	}
	snapTimeout := a.settingsAILoadedSnap.TimeoutSec
	if snapTimeout <= 0 {
		snapTimeout = 20
	}
	return a.settingsAIEnabled != a.settingsAILoadedSnap.Enabled ||
		a.settingsAIBaseURL != a.settingsAILoadedSnap.BaseURL ||
		a.settingsAIModel != a.settingsAILoadedSnap.Model ||
		a.settingsAIAPIKey != a.settingsAILoadedSnap.APIKey ||
		a.settingsAITimeoutText != strconv.Itoa(snapTimeout)
}

// isSettingsAIConfigExternallyChanged 判断底层已保存的 AI 配置是否已在外部发生变化。
func (a *AppController) isSettingsAIConfigExternallyChanged() bool {
	if !a.settingsAIDraftLoaded || a.store == nil {
		return false
	}
	return a.store.AIConfig() != a.settingsAILoadedSnap
}

// buildDraftAIConfig 把当前设置页表单草稿组装成 core.AIConfig。
func (a *AppController) buildDraftAIConfig() core.AIConfig {
	timeoutSec := 20
	if n, err := strconv.Atoi(strings.TrimSpace(a.settingsAITimeoutText)); err == nil && n > 0 {
		timeoutSec = n
	}
	return core.AIConfig{
		Enabled:    a.settingsAIEnabled,
		BaseURL:    strings.TrimSpace(a.settingsAIBaseURL),
		Model:      strings.TrimSpace(a.settingsAIModel),
		APIKey:     strings.TrimSpace(a.settingsAIAPIKey),
		TimeoutSec: timeoutSec,
	}
}

// sanitizeSettingsSecret 兜底脱敏任意面向界面或日志的错误文案，确保明文 API Key 绝不泄露。
func sanitizeSettingsSecret(text string, secrets ...string) string {
	out := strings.TrimSpace(text)
	for _, secret := range secrets {
		trimmed := strings.TrimSpace(secret)
		if trimmed == "" {
			continue
		}
		out = strings.ReplaceAll(out, trimmed, core.MaskAPIKey(trimmed))
	}
	return out
}

// renderSettingsView 渲染可扩展「设置」详情页：左侧分类目录 + 右侧分组卡片内容区。
func (a *AppController) renderSettingsView(c *ui.Context) {
	if !a.settingsAIDraftLoaded {
		a.syncSettingsAIDrafts(false)
	}
	sections := allSettingsSections()
	active := sections[0]
	for _, sec := range sections {
		if sec.Kind == a.view.SettingsSection {
			active = sec
			break
		}
	}

	ui.Row(c.Key("settings-root")).Fill().Background(ColorSurface).Children(func() {
		// 左侧分类目录
		ui.Column(c.Key("settings-nav")).Width(188).Shrink(0).FillHeight().
			Background(ColorPaper).Padding(16, 10).Gap(4).Children(func() {
			ui.Text(c, "设置分区").FontSize(10.5).Bold().TextColor(ColorTextMuted).Padding(0, 8, 6, 8)
			for _, sec := range sections {
				sec := sec
				isCur := sec.Kind == active.Kind
				bg := ui.Transparent
				titleC := ColorTextSecondary
				subC := ColorTextLight
				iconC := ColorMuted
				if isCur {
					bg = ColorActiveRow
					titleC = ColorInk
					subC = ColorMuted
					iconC = ColorAccent
				}
				row := ui.Row(c.Key("settings-nav-"+string(sec.Kind))).FillWidth().Padding(8, 10).Gap(8).
					AlignItems(ui.Center).Radius(8).Background(bg).Cursor(ui.CursorPointer)
				if !isCur && row.Hovered() {
					row.Background(ColorSoft)
				}
				if row.Clicked() {
					a.view.SettingsSection = sec.Kind
					if sec.Kind == SettingsSectionAI {
						a.syncSettingsAIDrafts(false)
					}
				}
				row.Children(func() {
					ui.Text(c, sec.Icon).FontSize(12).Bold().TextColor(iconC).Width(16)
					ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
						t := ui.Text(c, sec.Title).FontSize(12.5).TextColor(titleC).NoWrap()
						if isCur {
							t.Bold()
						}
						ui.Text(c, sec.Subtitle).FontSize(10).TextColor(subC).SingleLine().Ellipsis("…")
					})
				})
			}
		})

		ui.Box(c).Width(1).Shrink(0).FillHeight().Background(ColorLine)

		// 右侧分组卡片内容区
		ui.Scroll(c.Key("settings-scroll")).Grow(1).MinWidth(0).FillHeight().TrackScroll(&a.settingsScroll).Children(func() {
			ui.Column(c).FillWidth().Padding(14, 22).AlignItems(ui.Start).Children(func() {
				ui.Column(c).FillWidth().MaxWidth(640).Gap(12).Children(func() {
					active.Render(a, c)
				})
			})
		})
	})
}

// MARK: - 分区 1：AI 标题摘要

func (a *AppController) renderSettingsAISection(c *ui.Context) {
	ui.Column(c).FillWidth().Gap(3).Children(func() {
		ui.Text(c, "AI 标题摘要").FontSize(16).Bold().TextColor(ColorInk)
		ui.Text(c, "支持 Ollama、LM Studio 等本地模型与 DeepSeek 等云端 OpenAI 兼容接口，仅后台生成收藏夹帖子标题。").
			FontSize(12).Wrap().LineHeight(1.45).TextColor(ColorTextMuted)
	})

	if (a.settingsAIDirty || a.settingsAIEditingKey || a.isSettingsAIDraftModified()) && a.isSettingsAIConfigExternallyChanged() {
		ui.Column(c.Key("settings-ai-external-change")).FillWidth().Padding(10, 12).Gap(8).Radius(10).
			Background(ColorWarnBg).Border(1, ColorWarnBorder).AlignItems(ui.Start).Children(func() {
			ui.Text(c, "检测到已保存的 AI 配置在外部发生变更，当前保留你的未保存编辑。").
				FontSize(11.5).Wrap().LineHeight(1.4).TextColor(ColorWarnAccent)
			reloadBtn := ui.Box(c.Key("settings-ai-reload-saved")).Padding(6, 12).Radius(7).
				Background(ColorSurface).Border(1, ColorWarnBorder).Cursor(ui.CursorPointer)
			if reloadBtn.Clicked() {
				a.syncSettingsAIDrafts(true)
				a.settingsAIStatusText = "已重新加载最新保存的 AI 配置"
				a.settingsAIStatusIsErr = false
			}
			reloadBtn.Children(func() {
				ui.Text(c, "重新加载已保存配置").FontSize(11.5).Bold().TextColor(ColorInk).NoWrap()
			})
		})
	}

	// 卡片 1：接口与模型配置
	ui.Column(c.Key("settings-ai-card")).FillWidth().Padding(13, 15).Gap(10).Radius(12).
		Background(ColorPaper).Border(1, ColorLine).Children(func() {
		// 启用开关
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, "启用 AI 标题摘要").FontSize(13).Bold().TextColor(ColorInk)
				ui.Text(c, "开启后按并发 2 在后台总结 12~20 字干货标题，手动改过的标题永远不会被覆盖。").
					FontSize(11.5).Wrap().TextColor(ColorTextMuted)
			})
			toggleBg := ColorSoft
			toggleFg := ColorTextSecondary
			toggleLabel := "已关闭"
			if a.settingsAIEnabled {
				toggleBg = ColorAccent
				toggleFg = ColorSurface
				toggleLabel = "已开启"
			}
			toggle := ui.Box(c.Key("settings-ai-toggle")).Shrink(0).Padding(6, 14).Radius(14).
				Background(toggleBg).Cursor(ui.CursorPointer)
			if toggle.Clicked() {
				a.settingsAIEnabled = !a.settingsAIEnabled
				a.settingsAIDirty = true
			}
			toggle.Children(func() {
				ui.Text(c, toggleLabel).FontSize(11.5).Bold().TextColor(toggleFg).NoWrap()
			})
		})

		ui.Box(c).FillWidth().Height(1).Background(ColorLine)

		// BaseURL
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Text(c, "接口地址（BaseURL）").FontSize(11.5).Bold().TextColor(ColorTextSecondary)
			ui.Box(c).FillWidth().Padding(5, 10).Radius(8).Background(ColorSurface).Border(1, ColorLine).Children(func() {
				baseInput := ui.TextInput(c.Key("settings-ai-baseurl"), &a.settingsAIBaseURL).
					Placeholder("https://api.deepseek.com/v1 或 http://127.0.0.1:11434/v1").
					FontSize(12).FillWidth()
				if baseInput.Changed() {
					a.settingsAIDirty = true
				}
			})
		})

		// Model
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Text(c, "模型名称（Model）").FontSize(11.5).Bold().TextColor(ColorTextSecondary)
			ui.Box(c).FillWidth().Padding(5, 10).Radius(8).Background(ColorSurface).Border(1, ColorLine).Children(func() {
				modelInput := ui.TextInput(c.Key("settings-ai-model"), &a.settingsAIModel).
					Placeholder("deepseek-chat / qwen2.5:7b").
					FontSize(12).FillWidth()
				if modelInput.Changed() {
					a.settingsAIDirty = true
				}
			})
		})

		// API Key（默认严格掩码，绝不把明文写进界面树）
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, "API Key").FontSize(11.5).Bold().TextColor(ColorTextSecondary).Grow(1)
				if !a.settingsAIShowKey && !a.settingsAIEditingKey {
					editBtn := ui.Box(c.Key("settings-ai-key-edit")).Shrink(0).Padding(3, 8).Radius(6).
						Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
					if editBtn.Clicked() {
						a.settingsAIEditingKey = true
					}
					editBtn.Children(func() {
						ui.Text(c, "修改").FontSize(10.5).TextColor(ColorTextPrimary).NoWrap()
					})
				}
				visLabel := "显示明文"
				if a.settingsAIShowKey {
					visLabel = "隐藏"
				}
				visBtn := ui.Box(c.Key("settings-ai-key-toggle")).Shrink(0).Padding(3, 8).Radius(6).
					Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
				if visBtn.Clicked() {
					if a.settingsAIShowKey {
						a.settingsAIShowKey = false
						a.settingsAIEditingKey = false
					} else {
						a.settingsAIShowKey = true
						a.settingsAIEditingKey = true
					}
				}
				visBtn.Children(func() {
					ui.Text(c, visLabel).FontSize(10.5).Bold().TextColor(ColorAccent).NoWrap()
				})
			})

			if !a.settingsAIShowKey && !a.settingsAIEditingKey {
				masked := core.MaskAPIKey(a.settingsAIAPIKey)
				maskedColor := ColorInk
				if masked == "" {
					masked = "未填写（本地 Ollama / LM Studio 可留空）"
					maskedColor = ColorTextLight
				}
				maskBox := ui.Row(c.Key("settings-ai-key-masked")).FillWidth().Padding(8, 10).Radius(8).
					Background(ColorSurface).Border(1, ColorLine).AlignItems(ui.Center).Cursor(ui.CursorPointer)
				if maskBox.Clicked() {
					a.settingsAIEditingKey = true
				}
				maskBox.Children(func() {
					ui.Text(c, masked).FontSize(12).TextColor(maskedColor).Grow(1).SingleLine().Ellipsis("…")
				})
			} else {
				ui.Box(c).FillWidth().Padding(6, 10).Radius(8).Background(ColorSurface).Border(1, ColorLine).Children(func() {
					in := ui.TextInput(c.Key("settings-ai-apikey"), &a.settingsAIAPIKey).
						Placeholder("sk-...（本地模型可留空）").
						FontSize(12).FillWidth()
					if !a.settingsAIShowKey {
						in.Password()
					}
					if in.Changed() {
						a.settingsAIDirty = true
					}
				})
			}
		})

		// 超时时间
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, "单条超时（秒）").FontSize(11.5).Bold().TextColor(ColorTextSecondary)
				ui.Text(c, "默认 20 秒，允许范围 1~120 秒。").FontSize(10.5).TextColor(ColorTextMuted)
			})
			ui.Box(c).Width(92).Shrink(0).Padding(6, 10).Radius(8).Background(ColorSurface).Border(1, ColorLine).Children(func() {
				timeoutInput := ui.TextInput(c.Key("settings-ai-timeout"), &a.settingsAITimeoutText).
					Placeholder("20").FontSize(12).FillWidth()
				if timeoutInput.Changed() {
					a.settingsAIDirty = true
				}
			})
		})

		// 操作按钮行：保存配置 + 测试连接
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			saveBtn := ui.Box(c.Key("settings-ai-save")).Padding(8, 16).Radius(8).
				Background(ColorAccent).Cursor(ui.CursorPointer)
			if saveBtn.Clicked() {
				a.saveSettingsAIConfig()
			}
			saveBtn.Children(func() {
				ui.Text(c, "保存配置").FontSize(12).Bold().TextColor(ColorSurface).NoWrap()
			})

			testLabel := "测试连接"
			testBg := ColorSurface
			testFg := ColorInk
			if a.settingsAITesting {
				testLabel = "测试中…"
				testBg = ColorSoft
				testFg = ColorTextMuted
			}
			testBtn := ui.Box(c.Key("settings-ai-test")).Padding(8, 16).Radius(8).
				Background(testBg).Border(1, ColorLine).Cursor(ui.CursorPointer)
			if testBtn.Clicked() && !a.settingsAITesting {
				a.testSettingsAIConnection()
			}
			testBtn.Children(func() {
				ui.Text(c, testLabel).FontSize(12).Bold().TextColor(testFg).NoWrap()
			})
		})

		if a.settingsAIStatusText != "" {
			a.renderSettingsFeedbackBox(c, "settings-ai-status", a.settingsAIStatusText, a.settingsAIStatusIsErr)
		}
		if a.settingsAITestText != "" {
			a.renderSettingsFeedbackBox(c, "settings-ai-test-res", a.settingsAITestText, a.settingsAITestIsErr)
		}
	})

	// 卡片 2：已有帖子批量补生成
	prog := a.store.AISummaryProgress()
	ui.Column(c.Key("settings-ai-backfill-card")).FillWidth().Padding(13, 15).Gap(10).Radius(12).
		Background(ColorPaper).Border(1, ColorLine).Children(func() {
		ui.Column(c).FillWidth().Gap(3).Children(func() {
			ui.Text(c, "已有帖子批量补生成").FontSize(13.5).Bold().TextColor(ColorInk)
			ui.Text(c, "只处理收藏夹中尚未生成 AI 标题且未被手动锁定标题的帖子，随时可点停止。").
				FontSize(11.5).Wrap().LineHeight(1.45).TextColor(ColorTextMuted)
		})

		if prog.Running {
			processed := prog.Done + prog.Failed
			progressLine := fmt.Sprintf("已完成 %d / 总计 %d", processed, prog.Total)
			if prog.Failed > 0 {
				progressLine += fmt.Sprintf("（失败 %d）", prog.Failed)
			}
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, progressLine).FontSize(12).Bold().TextColor(ColorInk).Grow(1)
				stopBtn := ui.Box(c.Key("settings-ai-backfill-stop")).Shrink(0).Padding(6, 14).Radius(8).
					Background(ColorDangerBg).Border(1, ColorDangerBorder).Cursor(ui.CursorPointer)
				if stopBtn.Clicked() {
					a.stopSettingsAIBackfill()
				}
				stopBtn.Children(func() {
					ui.Text(c, "停止").FontSize(11.5).Bold().TextColor(ColorDanger).NoWrap()
				})
			})
			// 轻量进度条
			ratio := float32(0)
			if prog.Total > 0 {
				ratio = float32(processed) / float32(prog.Total)
				if ratio > 1 {
					ratio = 1
				}
			}
			ui.Box(c).FillWidth().Height(6).Radius(3).Background(ColorSoft).Clip().Children(func() {
				ui.Box(c).WidthPercent(ratio * 100).FillHeight().Radius(3).Background(ColorAccent)
			})
		} else {
			if prog.Total > 0 {
				summaryLine := fmt.Sprintf("已完成 %d / 总计 %d", prog.Done, prog.Total)
				if prog.Failed > 0 {
					summaryLine += fmt.Sprintf("（失败 %d）", prog.Failed)
				}
				ui.Text(c, summaryLine).FontSize(12).TextColor(ColorTextSecondary)
			}
			startBtn := ui.Box(c.Key("settings-ai-backfill-start")).Padding(8, 16).Radius(8).
				Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
			if startBtn.Clicked() {
				a.startSettingsAIBackfill()
			}
			startBtn.Children(func() {
				ui.Text(c, "为已有帖子补生成摘要").FontSize(12).Bold().TextColor(ColorInk).NoWrap()
			})
		}

		if lastErr := strings.TrimSpace(prog.LastError); lastErr != "" {
			safeErr := sanitizeSettingsSecret(lastErr, a.settingsAIAPIKey, a.store.AIConfig().APIKey)
			a.renderSettingsFeedbackBox(c, "settings-ai-backfill-err", "最近失败原因："+safeErr, true)
		}
	})
}

func (a *AppController) renderSettingsFeedbackBox(c *ui.Context, key, text string, isErr bool) {
	bg := ColorSurface
	bdr := ColorLine
	fg := ColorTextSecondary
	if isErr {
		bg = ColorDangerBg
		bdr = ColorDangerBorder
		fg = ColorDangerText
	}
	ui.Box(c.Key(key)).FillWidth().Padding(9, 12).Radius(8).Background(bg).Border(1, bdr).Children(func() {
		ui.Text(c, text).FontSize(11.5).Wrap().LineHeight(1.4).TextColor(fg)
	})
}

// saveSettingsAIConfig 校验并原子落盘 AI 配置，成功后刷新队列代号并立即拉动后台队列。
func (a *AppController) saveSettingsAIConfig() {
	if a.store == nil {
		return
	}
	cfg := a.buildDraftAIConfig()
	if err := a.store.UpdateAIConfig(cfg); err != nil {
		a.settingsAIStatusText = "保存失败：" + sanitizeSettingsSecret(err.Error(), cfg.APIKey, a.store.AIConfig().APIKey)
		a.settingsAIStatusIsErr = true
		a.invalidateAll()
		return
	}
	a.syncSettingsAIDrafts(true)
	a.settingsAIStatusText = "AI 配置已保存（仅保存在本机 0600 配置文件，不会写进资产库）"
	a.settingsAIStatusIsErr = false
	a.aiSummaryGeneration++
	a.invalidateAll()
	a.pumpAISummary()
}

// testSettingsAIConnection 异步验证当前表单中的 AI 接口地址、模型与密钥是否连通。
func (a *AppController) testSettingsAIConnection() {
	if a.store == nil || a.quitting {
		return
	}
	cfg := a.buildDraftAIConfig()
	a.settingsAITestGen++
	gen := a.settingsAITestGen
	a.settingsAITesting = true
	a.settingsAITestText = "正在测试连接…"
	a.settingsAITestIsErr = false
	a.invalidateAll()

	dispatch := a.aiSummaryDispatch
	win := a.ocrDispatchWindow()
	timeout := time.Duration(cfg.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	store := a.store

	go func() {
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		reply, err := store.TestAIConnection(ctx, cfg)
		elapsed := time.Since(start)

		finish := func() {
			if a.quitting || gen != a.settingsAITestGen {
				return
			}
			a.settingsAITesting = false
			if err != nil {
				safeErr := sanitizeSettingsSecret(err.Error(), cfg.APIKey, a.settingsAIAPIKey, a.store.AIConfig().APIKey)
				a.settingsAITestText = fmt.Sprintf("连接失败（%dms）：%s", elapsed.Milliseconds(), safeErr)
				a.settingsAITestIsErr = true
			} else {
				msg := strings.TrimSpace(reply)
				if msg == "" {
					msg = "接口响应正常"
				}
				a.settingsAITestText = fmt.Sprintf("连接成功（%dms）：%s", elapsed.Milliseconds(), msg)
				a.settingsAITestIsErr = false
			}
			a.invalidateAll()
		}

		if dispatch != nil {
			dispatch(finish)
		} else if win != nil {
			win.Update(finish)
		}
	}()
}

// startSettingsAIBackfill 为当前库中尚未生成 AI 标题的收藏夹帖子排队并启动后台队列。
func (a *AppController) startSettingsAIBackfill() {
	if a.store == nil {
		return
	}
	prog, err := a.store.StartAISummaryBackfill()
	if err != nil {
		a.settingsAIStatusText = "启动批量补生成失败：" + sanitizeSettingsSecret(err.Error(), a.settingsAIAPIKey, a.store.AIConfig().APIKey)
		a.settingsAIStatusIsErr = true
		a.invalidateAll()
		return
	}
	if prog.Total == 0 {
		a.settingsAIStatusText = "当前收藏夹里没有需要补生成的帖子"
		a.settingsAIStatusIsErr = false
		a.invalidateAll()
		return
	}
	a.settingsAIStatusText = fmt.Sprintf("已为 %d 条收藏夹帖子排队补生成摘要", prog.Total)
	a.settingsAIStatusIsErr = false
	a.invalidateAll()
	a.pumpAISummary()
}

// stopSettingsAIBackfill 立即停止正在进行的批量补生成并递增代号丢弃在飞结果。
func (a *AppController) stopSettingsAIBackfill() {
	if a.store == nil {
		return
	}
	a.store.StopAISummaryBackfill()
	a.aiSummaryGeneration++
	a.settingsAIStatusText = "已停止 AI 标题补生成"
	a.settingsAIStatusIsErr = false
	a.invalidateAll()
}

// MARK: - 分区 2：浏览器扩展桥接

func (a *AppController) renderSettingsBridgeSection(c *ui.Context) {
	ui.Column(c).FillWidth().Gap(3).Children(func() {
		ui.Text(c, "浏览器扩展桥接").FontSize(16).Bold().TextColor(ColorInk)
		ui.Text(c, "查看桌面端本地桥接服务的实时监听端口与扩展配对状态。").
			FontSize(12).Wrap().LineHeight(1.45).TextColor(ColorTextMuted)
	})

	running := a.bridge.server != nil
	statusText := "未启动"
	statusColor := ColorTextMuted
	addrText := "未监听"
	pairCountText := "0 个"
	if running {
		statusText = "运行中"
		statusColor = ColorOnline
		addrText = a.bridge.server.Addr()
		pairCountText = fmt.Sprintf("%d 个", a.bridge.server.PairingCount())
	}

	// 卡片 1：实时状态
	ui.Column(c.Key("settings-bridge-status")).FillWidth().Padding(16).Gap(10).Radius(12).
		Background(ColorPaper).Border(1, ColorLine).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Text(c, "监听状态").FontSize(12).TextColor(ColorTextMuted).Grow(1)
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(8, 8).Radius(4).Background(statusColor)
				ui.Text(c, statusText).FontSize(12).Bold().TextColor(ColorInk)
			})
		})
		renderSettingsKVRow(c, "监听地址与端口", addrText)
		renderSettingsKVRow(c, "已配对扩展数", pairCountText)
	})

	// 卡片 2：安全说明与断开重配
	ui.Column(c.Key("settings-bridge-security")).FillWidth().Padding(16).Gap(12).Radius(12).
		Background(ColorPaper).Border(1, ColorLine).Children(func() {
		ui.Text(c, "配对与安全说明").FontSize(13).Bold().TextColor(ColorInk)
		ui.Text(c, "本地桥接服务只监听本机 127.0.0.1，拒绝任意跨站通配访问；配对令牌仅以摘要形式保存在系统应用支持目录，绝不写入资产库。若更换浏览器或需要重新授权，可点击下方一键断开。").
			FontSize(11.5).Wrap().LineHeight(1.5).TextColor(ColorTextMuted)

		disconnectBtn := ui.Box(c.Key("settings-bridge-disconnect")).Padding(8, 16).Radius(8).
			Background(ColorDangerBg).Border(1, ColorDangerBorder).Cursor(ui.CursorPointer)
		if disconnectBtn.Clicked() {
			a.disconnectBrowserExtensions()
		}
		disconnectBtn.Children(func() {
			ui.Text(c, "断开全部扩展连接").FontSize(12).Bold().TextColor(ColorDanger).NoWrap()
		})
	})
}

// MARK: - 分区 3：资产库与数据

func (a *AppController) renderSettingsLibrarySection(c *ui.Context) {
	ui.Column(c).FillWidth().Gap(3).Children(func() {
		ui.Text(c, "资产库与数据").FontSize(16).Bold().TextColor(ColorInk)
		ui.Text(c, "所有文件都保存在你自己选定的本地文件夹里，单文件夹解耦存储，随时可整体迁移。").
			FontSize(12).Wrap().LineHeight(1.45).TextColor(ColorTextMuted)
	})

	libName := "未绑定资产库"
	libPath := "尚未选择本地文件夹"
	mountState := "未绑定"
	if a.store != nil {
		libName = a.store.LibraryDisplayName()
		if a.store.CurrentLocation != nil {
			libPath = a.store.CurrentLocation.RootPath
		} else if p := a.disconnectedLibraryPath(); p != "" {
			libPath = p
		}
		switch {
		case !a.store.HasActiveLibrary():
			mountState = "未绑定"
		case a.store.IsLibraryDisconnected:
			mountState = "离线只读"
		case a.store.IsLibraryReadOnly:
			mountState = "只读保护"
		default:
			mountState = "正常"
		}
	}

	// 卡片 1：当前库信息与备份说明
	ui.Column(c.Key("settings-lib-info")).FillWidth().Padding(16).Gap(10).Radius(12).
		Background(ColorPaper).Border(1, ColorLine).Children(func() {
		renderSettingsKVRow(c, "当前资产库", libName)
		renderSettingsKVRow(c, "挂载状态", mountState)
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Text(c, "目录路径").FontSize(12).TextColor(ColorTextMuted)
			ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Background(ColorSurface).Border(1, ColorLine).Children(func() {
				ui.Text(c, libPath).FontSize(11.5).Wrap().Selectable().TextColor(ColorTextPrimary)
			})
		})
		ui.Box(c).FillWidth().Height(1).Background(ColorLine)
		ui.Text(c, "每日自动备份：每天首次可写打开资产库时，自动将数据库快照备份至库内 .assetry/backups/ 并保留最近 7 份。").
			FontSize(11.5).Wrap().LineHeight(1.45).TextColor(ColorTextMuted)
	})

	// 卡片 2：快捷操作
	ui.Column(c.Key("settings-lib-actions")).FillWidth().Padding(16).Gap(10).Radius(12).
		Background(ColorPaper).Border(1, ColorLine).Children(func() {
		ui.Text(c, "常用操作").FontSize(13).Bold().TextColor(ColorInk)
		ui.Row(c).FillWidth().Gap(10).Wrap().Children(func() {
			finderBtn := ui.Box(c.Key("settings-lib-finder")).Padding(8, 14).Radius(8).
				Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
			if finderBtn.Clicked() {
				a.revealCurrentLibraryInFinder()
			}
			finderBtn.Children(func() {
				ui.Text(c, "在访达中打开").FontSize(12).Bold().TextColor(ColorInk).NoWrap()
			})

			switchBtn := ui.Box(c.Key("settings-lib-switch")).Padding(8, 14).Radius(8).
				Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer)
			if switchBtn.Clicked() {
				a.openOnboardingWindow()
			}
			switchBtn.Children(func() {
				ui.Text(c, "切换或新建库").FontSize(12).Bold().TextColor(ColorInk).NoWrap()
			})

			rescanBtn := ui.Box(c.Key("settings-lib-rescan")).Padding(8, 14).Radius(8).
				Background(ColorAccent).Cursor(ui.CursorPointer)
			if rescanBtn.Clicked() {
				a.rescanLibrary()
			}
			rescanBtn.Children(func() {
				ui.Text(c, "重新扫描").FontSize(12).Bold().TextColor(ColorSurface).NoWrap()
			})
		})
	})
}

func renderSettingsKVRow(c *ui.Context, label, value string) {
	ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(12).TextColor(ColorTextMuted).Grow(1)
		ui.Text(c, value).FontSize(12).Bold().TextColor(ColorInk).NoWrap()
	})
}
