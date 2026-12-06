package main

import (
	"flag"
	"fmt"
	"log"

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
	flag.Parse()

	if *check {
		if err := schema.SelfCheck(); err != nil {
			log.Fatalf("健康自检未通过：%v", err)
		}
		fmt.Printf("%s %s (mygo) 健康自检通过（SQLite 原生库加载 + V1→V2→V3→V4 迁移 + quick_check 全部成功）\n", core.AppName, core.AppVersion)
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
