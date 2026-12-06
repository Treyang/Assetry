package appui

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"assetry/internal/core"
	"assetry/internal/core/model"
	"assetry/internal/mcp"
	"assetry/internal/plugin"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type uiPluginMCPAdapter struct {
	host *plugin.Host
}

func (a uiPluginMCPAdapter) ListMCPTools() []mcp.ExternalToolSpec {
	if a.host == nil {
		return nil
	}
	declared := a.host.ListDeclaredTools()
	out := make([]mcp.ExternalToolSpec, 0, len(declared))
	for _, spec := range declared {
		out = append(out, mcp.ExternalToolSpec{
			Name:        spec.Name,
			Description: spec.Description,
			Level:       spec.Level,
		})
	}
	return out
}

func (a uiPluginMCPAdapter) CallMCPTool(ctx context.Context, name string, args map[string]any) (any, error) {
	if a.host == nil {
		return nil, fmt.Errorf("插件宿主未初始化")
	}
	return a.host.CallDeclaredTool(ctx, name, args)
}

// startLocalMCPIPCServer 在桌面端启动本地 Unix 域套接字 MCP 服务并持有 Hub 独占写锁，
// 使 --mcp 外部 Agent 直接共享当前桌面端的唯一 LibraryStore、内存列表与撤回栈。
func (a *AppController) startLocalMCPIPCServer() {
	if a.store == nil || !a.store.IsHubMode() || a.mcpIPCStop != nil {
		return
	}
	// 无真实 GUI 窗口（如无头单元测试）时不监听宿主机真实配置目录下的套接字，避免污染宿主机环境
	if a.mainWin == nil && a.vueWin == nil {
		return
	}
	if a.hubWriterLockRelease == nil {
		rel, err := mcp.AcquireHubWriterLock(a.store.HubDataDir())
		if err != nil {
			// 未拿到 Hub 独占写锁时失败关闭，绝不监听 IPC 套接字造成双写脑裂
			log.Printf("assetry/mcp: 未获取 Hub 独占写锁，已跳过本地 MCP IPC 启动: %v", err)
			return
		}
		a.hubWriterLockRelease = rel
	}
	sockPath, err := mcp.DefaultIPCSocketPath()
	if err != nil {
		return
	}
	inbox := a.ensureApprovalInbox(false)
	if inbox == nil {
		return
	}
	srv := mcp.NewServer(mcp.ServerOptions{
		Facade:        a.buildFacadeService(),
		Approvals:     inbox,
		PluginTools:   uiPluginMCPAdapter{host: a.ensurePluginHost()},
		ServerVersion: core.AppVersion,
	})
	stop, err := mcp.StartUnixIPCServer(context.Background(), sockPath, srv)
	if err != nil {
		log.Printf("assetry/mcp: 启动本地 MCP IPC 失败（不阻断桌面端）: %v", err)
		return
	}
	a.mcpIPCStop = stop
}

func (a *AppController) stopLocalMCPIPCServer() {
	if a.mcpIPCStop != nil {
		a.mcpIPCStop()
		a.mcpIPCStop = nil
	}
	if a.hubWriterLockRelease != nil {
		a.hubWriterLockRelease()
		a.hubWriterLockRelease = nil
	}
}

// ensurePluginHost 在 Hub 模式下按需初始化 M3 轻 Web 插件宿主（内置生图画廊 + 用户 plugins/ 目录）。
func (a *AppController) ensurePluginHost() *plugin.Host {
	if a.pluginHost != nil {
		return a.pluginHost
	}
	if a.store == nil || !a.store.IsHubMode() {
		return nil
	}
	svc := a.buildFacadeService()
	var bindingsPath string
	if cfgDir, err := os.UserConfigDir(); err == nil && strings.TrimSpace(cfgDir) != "" {
		bindingsPath = filepath.Join(cfgDir, "assetry", "plugins-bindings.json")
	}
	host, err := plugin.NewHost(plugin.HostOptions{
		Facade:         svc,
		UserPluginsDir: filepath.Join(a.store.HubDataDir(), "plugins"),
		BindingsPath:   bindingsPath,
	})
	if err != nil {
		log.Printf("assetry/plugin: 初始化插件宿主失败: %v", err)
		return nil
	}
	a.pluginHost = host
	return a.pluginHost
}

// ensureApprovalInbox 加载或刷新用户配置目录下的 M4 L2 人工审批箱（供桌面端实时审批 Agent 请求）。
func (a *AppController) ensureApprovalInbox(reload bool) *mcp.ApprovalInbox {
	if a.approvalInbox != nil && !reload {
		return a.approvalInbox
	}
	cfgDir, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(cfgDir) == "" {
		return nil
	}
	path := filepath.Join(cfgDir, "assetry", "mcp-approvals.json")
	inbox, err := mcp.NewApprovalInbox(path)
	if err != nil {
		log.Printf("assetry/mcp: 读取审批箱失败: %v", err)
		return nil
	}
	a.approvalInbox = inbox
	return a.approvalInbox
}

// openPluginSandboxWindow 以严格 Untrusted: true 沙箱 WebView 打开指定插件与绑定文件夹的渲染窗口。
// 插件页面无法调用任何 window.mygo 方法，仅能通过同源 assetry-plugin://<id>/_sdk/* 读写已绑定文件夹。
func (a *AppController) openPluginSandboxWindow(pluginID, mountUID string) {
	host := a.ensurePluginHost()
	if host == nil {
		return
	}
	a.ensureVueShellProtocols()
	pluginURL, err := host.PluginURL(pluginID, mountUID)
	if err != nil {
		a.view.MainBannerToast = "打开插件失败：" + err.Error()
		a.invalidateAll()
		return
	}
	key := pluginID + ":" + mountUID
	if a.pluginWins == nil {
		a.pluginWins = make(map[string]*mygo.Window)
	}
	if win, exists := a.pluginWins[key]; exists && win != nil {
		win.Show()
		win.Focus()
		return
	}
	title := "assetry 插件 · " + pluginID
	if m, ok := a.store.MountByUID(mountUID); ok {
		title = fmt.Sprintf("%s · %s", pluginID, m.DisplayName)
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:           title,
		Width:           960,
		Height:          680,
		MinWidth:        640,
		MinHeight:       460,
		BackgroundColor: "#F7F5F0",
		URL:             pluginURL,
		Page: mygo.PageOptions{
			// M3 安全铁律：插件 WebView 强制 Untrusted，零 window.mygo 权限、零跨源读取
			Untrusted: true,
		},
	})
	win.OnClose(func(*mygo.CloseEvent) {
		delete(a.pluginWins, key)
	})
	a.pluginWins[key] = win
	win.Show()
	win.Focus()
}

// renderSettingsPluginsAndMCPCards 在设置 → 通用底部渲染 M3 轻 Web 插件绑定卡片与 M4 本地 MCP 审批箱卡片。
func (a *AppController) renderSettingsPluginsAndMCPCards(c *ui.Context) {
	if a.store == nil || !a.store.IsHubMode() {
		return
	}

	// 卡片 6：M3 轻 Web 插件（文件夹 1 对多绑定 + Untrusted 沙箱打开）
	host := a.ensurePluginHost()
	mounts := a.store.VisibleMounts()
	ui.Column(c.Key("settings-general-plugins")).FillWidth().Padding(15).Gap(10).Radius(12).
		Background(ColorPaper).Border(1, ColorLine).Children(func() {
		ui.Column(c).FillWidth().Gap(2).Children(func() {
			ui.Text(c, "轻 Web 插件（M3 · 文件夹 1 对多）").FontSize(fs(13.5)).Bold().TextColor(ColorInk)
			ui.Text(c, "单档 manifest.json + index.html 跑在 Untrusted 沙箱 WebView 中，绑定只存本机配置目录，零污染挂载文件夹。").
				FontSize(fs(11)).Wrap().TextColor(ColorTextMuted)
		})
		if host == nil {
			ui.Text(c, "插件宿主暂未就绪").FontSize(fs(11.5)).TextColor(ColorTextMuted)
		} else {
			for _, pl := range host.ListPlugins() {
				pl := pl
				ui.Column(c.Key("plugin-card-"+pl.Manifest.ID)).FillWidth().Padding(10, 12).Gap(8).Radius(9).
					Background(ColorSurface).Border(1, ColorLine).Children(func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, pl.Manifest.Name).FontSize(fs(12.5)).Bold().TextColor(ColorInk)
						ui.Text(c, "v"+pl.Manifest.Version).FontSize(fs(10.5)).TextColor(ColorTextMuted)
						ui.Box(c).Grow(1)
						if pl.Builtin {
							ui.Box(c).Padding(2, 6).Radius(5).Background(ColorAccentSoft).Children(func() {
								ui.Text(c, "内置").FontSize(fs(9.5)).Bold().TextColor(ColorAccent).NoWrap()
							})
						}
					})
					if pl.Manifest.Description != "" {
						ui.Text(c, pl.Manifest.Description).FontSize(fs(11)).Wrap().TextColor(ColorTextSecondary)
					}
					ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
						for _, m := range mounts {
							m := m
							bound := slices.Contains(pl.BoundMounts, m.UID)
							bg, bdr, fg := ColorPaper, ColorLine, ColorTextSecondary
							if bound {
								bg, bdr, fg = ColorAccentSoft, ColorAccent, ColorAccent
							}
							btn := ui.Row(c.Key("pl-bind-"+pl.Manifest.ID+"-"+m.UID)).Padding(4, 9).Gap(5).AlignItems(ui.Center).
								Radius(8).Background(bg).Border(1, bdr).Cursor(ui.CursorPointer)
							if btn.Clicked() {
								var opErr error
								if bound {
									opErr = host.UnbindMount(pl.Manifest.ID, m.UID)
								} else {
									opErr = host.BindMount(pl.Manifest.ID, m.UID)
								}
								if opErr != nil {
									a.view.MainBannerToast = "更新插件绑定失败：" + opErr.Error()
								} else if bound {
									a.view.MainBannerToast = fmt.Sprintf("已解绑「%s」与文件夹「%s」（资产文件不受影响）", pl.Manifest.Name, m.DisplayName)
								} else {
									a.view.MainBannerToast = fmt.Sprintf("已为「%s」绑定插件「%s」", m.DisplayName, pl.Manifest.Name)
								}
								a.invalidateAll()
							}
							btn.Children(func() {
								prefix := "＋ "
								if bound {
									prefix = "✓ "
								}
								ui.Text(c, prefix+m.DisplayName).FontSize(fs(11)).Bold().TextColor(fg).NoWrap()
							})

							if bound && m.State == model.MountStateOnline {
								openBtn := ui.Box(c.Key("pl-open-"+pl.Manifest.ID+"-"+m.UID)).Padding(4, 9).Radius(8).
									Background(ColorAccent).Cursor(ui.CursorPointer)
								if openBtn.Clicked() {
									a.openPluginSandboxWindow(pl.Manifest.ID, m.UID)
								}
								openBtn.Children(func() {
									ui.Text(c, "打开").FontSize(fs(11)).Bold().TextColor(ColorAccentText).NoWrap()
								})
							}
						}
					})
				})
			}
		}
	})

	// 卡片 7：M4 本地 MCP 服务与 L2 人工审批箱
	inbox := a.ensureApprovalInbox(false)
	ui.Column(c.Key("settings-general-mcp")).FillWidth().Padding(15).Gap(10).Radius(12).
		Background(ColorPaper).Border(1, ColorLine).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, "本地 MCP 与 L2 人工审批箱（M4）").FontSize(fs(13.5)).Bold().TextColor(ColorInk)
				ui.Text(c, "外部 Agent 接入命令：assetry --mcp（L0/L1 直通，删除/移动/覆写等 L2 敏感变更须在此人工批准，支持撤回）。").
					FontSize(fs(11)).Wrap().TextColor(ColorTextMuted)
			})
			refreshBtn := ui.Box(c.Key("mcp-inbox-refresh")).Padding(5, 10).Radius(7).
				Background(ColorSurface).Border(1, ColorLine).Cursor(ui.CursorPointer).Shrink(0)
			if refreshBtn.Clicked() {
				a.ensureApprovalInbox(true)
				a.invalidateAll()
			}
			refreshBtn.Children(func() {
				ui.Text(c, "刷新审批箱").FontSize(fs(11)).TextColor(ColorInk).NoWrap()
			})
		})

		if inbox == nil {
			ui.Text(c, "审批箱尚未初始化").FontSize(fs(11.5)).TextColor(ColorTextMuted)
		} else {
			tickets := inbox.List()
			if len(tickets) == 0 {
				ui.Text(c, "当前暂无待审批或历史 L2 变更请求。").FontSize(fs(11.5)).TextColor(ColorTextMuted)
			} else {
				limit := min(6, len(tickets))
				for _, tk := range tickets[:limit] {
					tk := tk
					ui.Column(c.Key("mcp-tk-"+tk.ID)).FillWidth().Padding(9, 11).Gap(6).Radius(8).
						Background(ColorSurface).Border(1, ColorLine).Children(func() {
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, tk.Summary).FontSize(fs(11.5)).Bold().TextColor(ColorInk).Grow(1).Wrap()
							ui.Box(c).Padding(2, 6).Radius(5).Background(ColorSoft).Shrink(0).Children(func() {
								ui.Text(c, string(tk.Status)).FontSize(fs(9.5)).Bold().TextColor(ColorTextSecondary).NoWrap()
							})
						})
						ui.Row(c).FillWidth().Gap(6).Children(func() {
							busy := a.mcpActionBusyID == tk.ID
							if tk.Status == mcp.ApprovalPending {
								okBtn := ui.Box(c.Key("mcp-approve-"+tk.ID)).Padding(4, 10).Radius(6).
									Background(ColorAccent).Cursor(ui.CursorPointer)
								if !busy && okBtn.Clicked() {
									a.mcpActionBusyID = tk.ID
									svc := a.buildFacadeService()
									tkID, tkSummary := tk.ID, tk.Summary
									go func() {
										_, err := inbox.Approve(context.Background(), tkID, svc)
										mygo.RunOnMain(func() {
											if a.mcpActionBusyID == tkID {
												a.mcpActionBusyID = ""
											}
											if err != nil {
												a.view.MainBannerToast = "批准执行失败：" + err.Error()
											} else {
												a.view.MainBannerToast = "已批准执行 L2 请求：" + tkSummary
											}
											a.notifyVueStateChanged("mcp:approve")
											a.invalidateAll()
										})
									}()
								}
								okBtn.Children(func() {
									lbl := "批准执行"
									if busy {
										lbl = "执行中…"
									}
									ui.Text(c, lbl).FontSize(fs(11)).Bold().TextColor(ColorAccentText).NoWrap()
								})

								rejBtn := ui.Box(c.Key("mcp-reject-"+tk.ID)).Padding(4, 10).Radius(6).
									Background(ColorDangerBg).Border(1, ColorDangerBorder).Cursor(ui.CursorPointer)
								if !busy && rejBtn.Clicked() {
									if _, err := inbox.Reject(tk.ID, "用户在桌面端审批箱拒绝"); err != nil {
										a.view.MainBannerToast = "拒绝失败：" + err.Error()
									} else {
										a.view.MainBannerToast = "已拒绝 L2 请求"
									}
									a.invalidateAll()
								}
								rejBtn.Children(func() {
									ui.Text(c, "拒绝").FontSize(fs(11)).Bold().TextColor(ColorDangerAccent).NoWrap()
								})
							} else if tk.Status == mcp.ApprovalApproved && tk.CanRevert {
								revBtn := ui.Box(c.Key("mcp-revert-"+tk.ID)).Padding(4, 10).Radius(6).
									Background(ColorPaper).Border(1, ColorLine).Cursor(ui.CursorPointer)
								if !busy && revBtn.Clicked() {
									a.mcpActionBusyID = tk.ID
									svc := a.buildFacadeService()
									tkID := tk.ID
									go func() {
										_, err := inbox.Revert(context.Background(), tkID, svc)
										mygo.RunOnMain(func() {
											if a.mcpActionBusyID == tkID {
												a.mcpActionBusyID = ""
											}
											if err != nil {
												a.view.MainBannerToast = "撤回失败：" + err.Error()
											} else {
												a.view.MainBannerToast = "已撤回该次 L2 操作"
											}
											a.notifyVueStateChanged("mcp:revert")
											a.invalidateAll()
										})
									}()
								}
								revBtn.Children(func() {
									lbl := "撤回操作"
									if busy {
										lbl = "撤回中…"
									}
									ui.Text(c, lbl).FontSize(fs(11)).Bold().TextColor(ColorInk).NoWrap()
								})
							}
						})
					})
				}
			}
		}
	})
}
