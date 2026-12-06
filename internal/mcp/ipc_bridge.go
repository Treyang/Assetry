package mcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// DefaultIPCSocketPath 返回桌面端本地 MCP Unix 域套接字路径（位于用户配置目录，0600 仅本用户可访问）。
func DefaultIPCSocketPath() (string, error) {
	cfgDir, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(cfgDir) == "" {
		return "", fmt.Errorf("读取用户配置目录失败: %w", err)
	}
	return filepath.Join(cfgDir, "assetry", "mcp-ipc.sock"), nil
}

// StartUnixIPCServer 在桌面 GUI 进程内启动本地 Unix 域套接字 MCP 监听：
// --mcp 优先连入本套接字，使外部 Agent 与桌面端共享唯一的 LibraryStore、内存列表与删除撤回栈，彻底消除双写脑裂。
func StartUnixIPCServer(ctx context.Context, sockPath string, srv *Server) (func(), error) {
	if srv == nil {
		return nil, errors.New("MCP 服务端为空")
	}
	trimmed := strings.TrimSpace(sockPath)
	if trimmed == "" {
		return nil, errors.New("IPC 套接字路径为空")
	}
	if err := os.MkdirAll(filepath.Dir(trimmed), 0o700); err != nil {
		return nil, fmt.Errorf("创建 IPC 套接字目录失败: %w", err)
	}
	// 先探测旧套接字是否仍有活跃监听者；仅在确定为过期残骸时才清理
	if probe, dialErr := net.DialTimeout("unix", trimmed, 150*time.Millisecond); dialErr == nil {
		_ = probe.Close()
		return nil, fmt.Errorf("已有活跃的 assetry 本地 MCP IPC 服务监听于 %s", trimmed)
	}
	_ = os.Remove(trimmed)

	ln, err := net.Listen("unix", trimmed)
	if err != nil {
		return nil, fmt.Errorf("监听本地 MCP IPC 套接字失败: %w", err)
	}
	_ = os.Chmod(trimmed, 0o600)

	srvCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, accErr := ln.Accept()
			if accErr != nil {
				return
			}
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				defer c.Close()
				_ = srv.ServeStdio(srvCtx, c, c)
			}(conn)
		}
	}()

	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			cancel()
			_ = ln.Close()
			_ = os.Remove(trimmed)
			wg.Wait()
		})
	}
	return stop, nil
}

// ProxyStdioToUnixIPC 尝试把 --mcp 的 stdio 透明代理到正在运行的桌面 GUI Unix 域套接字。
// 若桌面端未运行（套接字不存在或无法连接），返回 connected=false, err=nil，调用方再回退独占无头模式。
func ProxyStdioToUnixIPC(ctx context.Context, sockPath string, stdin io.Reader, stdout io.Writer) (bool, error) {
	trimmed := strings.TrimSpace(sockPath)
	if trimmed == "" {
		return false, nil
	}
	conn, err := net.DialTimeout("unix", trimmed, 250*time.Millisecond)
	if err != nil {
		return false, nil
	}
	defer conn.Close()

	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()

	errCh := make(chan error, 2)
	go func() {
		_, cpErr := io.Copy(conn, stdin)
		if uc, ok := conn.(*net.UnixConn); ok {
			_ = uc.CloseWrite()
		}
		errCh <- cpErr
	}()
	go func() {
		_, cpErr := io.Copy(stdout, conn)
		errCh <- cpErr
	}()

	// 先等待 stdout 读完服务端全部响应（当 stdin 结束并半关闭写端后，服务端写完最后一条回包即关闭连接）
	var firstErr error
	for i := 0; i < 2; i++ {
		if e := <-errCh; e != nil && !errors.Is(e, net.ErrClosed) && !errors.Is(e, io.EOF) && ctx.Err() == nil && firstErr == nil {
			firstErr = e
		}
	}
	return true, firstErr
}
