package main

import (
	"flag"
	"fmt"
	"log"
	"os"

	"assetry/internal/core"
	"assetry/internal/core/schema"
	appui "assetry/internal/ui"
)

// selfTestHook 由测试专用构建（`go build -tags assetry_selftest`）在 init 中注册；
// 值为 nil 表示本构建不带任何自测入口。钩子返回 true 表示已经处理完本次运行。
var selfTestHook func() (handled bool)

func main() {
	check := flag.Bool("check", false, "执行无头健康自检（真实加载 SQLite 并跑通建表迁移）后立即退出")
	expandNotch := flag.Bool("expand-notch", false, "启动后立即展开并钉住顶部刘海面板")
	onboarding := flag.Bool("onboarding", false, "强制弹出首次目录路径引导窗")
	vueShell := flag.Bool("vue-shell", false, "启用 S2 实验性 Vue 3 主窗（与原生顶部刘海共存）")
	mcpMode := flag.Bool("mcp", false, "启动本地无头 MCP stdio 服务（L0/L1 直通，L2 入审批箱）")
	hubDir := flag.String("hub-dir", "", "可选：指定无头 MCP 使用的数据目录（留空沿用默认配置）")
	flag.Parse()

	if *check {
		if err := schema.SelfCheck(); err != nil {
			log.Fatalf("健康自检未通过：%v", err)
		}
		fmt.Printf("%s %s (mygo) 健康自检通过（SQLite 原生库加载 + V1→V2→V3→V4 迁移 + quick_check 全部成功）\n", core.AppName, core.AppVersion)
		return
	}

	if *mcpMode {
		log.SetOutput(os.Stderr)
		if err := runHeadlessMCPCLI(*hubDir); err != nil {
			log.Fatalf("本地 MCP 服务异常退出：%v", err)
		}
		return
	}

	// 测试专用构建（-tags assetry_selftest）在 init 里注册自测入口；
	// 默认构建恒为 nil，正式产物里没有参数，也没有任何执行自测的路径。
	if selfTestHook != nil && selfTestHook() {
		return
	}

	opts := appui.LaunchOptions{
		ExpandNotchOnLaunch:  *expandNotch,
		ForceOnboarding:      *onboarding,
		ExperimentalVueShell: *vueShell,
	}
	if err := appui.Run(opts); err != nil {
		log.Fatal(err)
	}
}
