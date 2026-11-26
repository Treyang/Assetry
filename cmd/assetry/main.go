package main

import (
	"flag"
	"fmt"
	"log"

	"assetry/internal/core"
	appui "assetry/internal/ui"
)

func main() {
	check := flag.Bool("check", false, "执行无头健康自检（真实加载 SQLite 并跑通建表迁移）后立即退出")
	expandNotch := flag.Bool("expand-notch", false, "启动后立即展开并钉住顶部刘海面板")
	onboarding := flag.Bool("onboarding", false, "强制弹出首次目录路径引导窗")
	flag.Parse()

	if *check {
		if err := core.SelfCheck(); err != nil {
			log.Fatalf("健康自检未通过：%v", err)
		}
		fmt.Printf("%s %s (mygo) 健康自检通过（SQLite 原生库加载 + V1 建表迁移 + quick_check 全部成功）\n", core.AppName, core.AppVersion)
		return
	}

	opts := appui.LaunchOptions{
		ExpandNotchOnLaunch: *expandNotch,
		ForceOnboarding:     *onboarding,
	}
	if err := appui.Run(opts); err != nil {
		log.Fatal(err)
	}
}
