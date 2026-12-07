package appui

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"assetry/internal/core/model"
	"assetry/internal/plugin"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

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

// renderSettingsPluginsCard 在设置 → 通用底部渲染 M3 轻 Web 插件绑定卡片。
func (a *AppController) renderSettingsPluginsCard(c *ui.Context) {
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
}
