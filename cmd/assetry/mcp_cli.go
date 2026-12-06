package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"assetry/internal/core"
	"assetry/internal/core/appconfig"
	"assetry/internal/core/libfs"
	"assetry/internal/facade"
	"assetry/internal/mcp"
	"assetry/internal/plugin"
)

// pluginMCPAdapter 将 M3 插件宿主的 L0 声明工具适配为 M4 MCP 的 ExternalToolProvider。
type pluginMCPAdapter struct {
	host *plugin.Host
}

func (a pluginMCPAdapter) ListMCPTools() []mcp.ExternalToolSpec {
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
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"mountUid": map[string]any{
						"type":        "string",
						"description": "可选：限定查询指定已绑定文件夹的 ULID",
					},
				},
			},
		})
	}
	return out
}

func (a pluginMCPAdapter) CallMCPTool(ctx context.Context, name string, args map[string]any) (any, error) {
	if a.host == nil {
		return nil, fmt.Errorf("插件宿主未初始化")
	}
	return a.host.CallDeclaredTool(ctx, name, args)
}

type headlessMCPOptions struct {
	HubDir        string
	BindingsPath  string
	ApprovalsPath string
	IPCSocketPath string
}

// runHeadlessMCP 启动本地 MCP stdio 服务：
//   - 优先连入正在运行的桌面 GUI Unix 域套接字，与桌面端共享唯一 LibraryStore / 内存列表 / 撤回栈（杜绝双写脑裂）；
//   - 若桌面端未运行，则对目标 Hub 目录获取独占写者锁后启动单线程无头模式；
//   - 仅向 stdout 输出规范换行分隔 JSON-RPC 2.0 报文，绝不混入日志。
func runHeadlessMCP(ctx context.Context, opts headlessMCPOptions, r io.Reader, w io.Writer) error {
	sockPath := strings.TrimSpace(opts.IPCSocketPath)
	if sockPath == "" && strings.TrimSpace(opts.HubDir) == "" {
		if defSock, err := mcp.DefaultIPCSocketPath(); err == nil {
			sockPath = defSock
		}
	}
	if sockPath != "" {
		connected, proxyErr := mcp.ProxyStdioToUnixIPC(ctx, sockPath, r, w)
		if connected {
			return proxyErr
		}
	}

	// 独占无头模式：先解析目标 Hub 路径并加非阻塞独占写者锁，拒绝与已运行的 GUI 或另一 MCP 进程双写同一库
	targetHubDir := strings.TrimSpace(opts.HubDir)
	if targetHubDir == "" {
		if ptrPath, err := appconfig.DefaultHubPointerPath(); err == nil {
			if loaded, ok, lErr := appconfig.LoadHubPointer(ptrPath); lErr == nil && ok && strings.TrimSpace(loaded) != "" {
				targetHubDir = loaded
			}
		}
	}
	if targetHubDir == "" {
		if defHub, err := libfs.DefaultHubDataDir(); err == nil {
			targetHubDir = defHub
		}
	}
	var releaseHubLock func()
	if targetHubDir != "" {
		rel, lockErr := mcp.AcquireHubWriterLock(targetHubDir)
		if lockErr != nil {
			return lockErr
		}
		releaseHubLock = rel
		defer releaseHubLock()
	}

	store := core.NewLibraryStore()
	if pointerPath, err := appconfig.DefaultHubPointerPath(); err == nil && strings.TrimSpace(opts.HubDir) == "" {
		store.SetHubPointerPath(pointerPath)
	}
	if err := store.OpenHub(opts.HubDir); err != nil {
		return fmt.Errorf("打开 assetry 数据目录失败: %w", err)
	}

	// 单线程事件循环：语义与 mygo.RunOnMain 严格一致（同步等待闭包在单线程执行完毕；循环关闭后丢弃不阻塞）。
	type mainJob struct {
		fn   func()
		done chan struct{}
	}
	mainJobs := make(chan mainJob, 64)
	loopStop := make(chan struct{})
	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		for {
			select {
			case job := <-mainJobs:
				if job.fn != nil {
					job.fn()
				}
				close(job.done)
			case <-loopStop:
				// 排空队列中尚未结束的作业避免调用方永久挂起
				for {
					select {
					case job := <-mainJobs:
						close(job.done)
					default:
						return
					}
				}
			}
		}
	}()
	defer func() {
		close(loopStop)
		<-loopDone
		store.Close()
	}()

	runOnMain := func(fn func()) {
		job := mainJob{fn: fn, done: make(chan struct{})}
		select {
		case mainJobs <- job:
		case <-loopStop:
			return
		}
		select {
		case <-job.done:
		case <-loopDone:
		}
	}

	svc := facade.NewService(facade.Options{
		Store:     store,
		RunOnMain: runOnMain,
	})

	bindingsPath := strings.TrimSpace(opts.BindingsPath)
	if bindingsPath == "" {
		if cfgDir, err := os.UserConfigDir(); err == nil && strings.TrimSpace(cfgDir) != "" {
			bindingsPath = filepath.Join(cfgDir, "assetry", "plugins-bindings.json")
		}
	}
	pluginHost, err := plugin.NewHost(plugin.HostOptions{
		Facade:         svc,
		UserPluginsDir: filepath.Join(store.HubDataDir(), "plugins"),
		BindingsPath:   bindingsPath,
	})
	if err != nil {
		return fmt.Errorf("初始化插件宿主失败: %w", err)
	}

	approvalsPath := strings.TrimSpace(opts.ApprovalsPath)
	if approvalsPath == "" {
		cfgDir, cfgErr := os.UserConfigDir()
		if cfgErr != nil || strings.TrimSpace(cfgDir) == "" {
			return fmt.Errorf("无法解析用户配置目录以存放审批箱: %w", cfgErr)
		}
		approvalsPath = filepath.Join(cfgDir, "assetry", "mcp-approvals.json")
	}
	inbox, err := mcp.NewApprovalInbox(approvalsPath)
	if err != nil {
		return fmt.Errorf("初始化 MCP 审批箱失败: %w", err)
	}

	srv := mcp.NewServer(mcp.ServerOptions{
		Facade:        svc,
		Approvals:     inbox,
		PluginTools:   pluginMCPAdapter{host: pluginHost},
		ServerVersion: core.AppVersion,
	})
	return srv.ServeStdio(ctx, r, w)
}

func runHeadlessMCPCLI(hubDir string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runHeadlessMCP(ctx, headlessMCPOptions{HubDir: hubDir}, os.Stdin, os.Stdout)
}
