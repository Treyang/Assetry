package main

import (
	"flag"
	"fmt"
	"log"
	"time"

	"astudio/internal/core"
	appui "astudio/internal/ui"
)

func main() {
	check := flag.Bool("check", false, "执行无头健康自检后立即退出")
	demo := flag.Bool("demo", false, "直接进入内置示例体验库")
	expandNotch := flag.Bool("expand-notch", false, "启动后立即展开并钉住顶部刘海面板")
	onboarding := flag.Bool("onboarding", false, "强制弹出首次目录路径引导窗")
	flag.Parse()

	if *check {
		sampleCount := len(core.SampleItems(time.Now()))
		fmt.Printf("%s %s (mygo) UI 原型健康自检通过（内置示例资产 %d 条）\n", core.AppName, core.AppVersion, sampleCount)
		return
	}

	opts := appui.LaunchOptions{
		StartWithDemo:       *demo,
		ExpandNotchOnLaunch: *expandNotch,
		ForceOnboarding:     *onboarding,
	}
	if err := appui.Run(opts); err != nil {
		log.Fatal(err)
	}
}
