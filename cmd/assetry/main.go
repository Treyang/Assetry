package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"strings"

	"assetry/internal/core"
	"assetry/internal/core/capture"
	"assetry/internal/core/schema"
	appui "assetry/internal/ui"
)

// selfTestHook 由测试专用构建（`go build -tags assetry_selftest`）在 init 中注册；
// 值为 nil 表示本构建不带任何自测入口。钩子返回 true 表示已经处理完本次运行。
var selfTestHook func() (handled bool)

func main() {
	check := flag.Bool("check", false, "执行无头健康自检（真实加载 SQLite 并跑通建表迁移）后立即退出")
	expandNotch := flag.Bool("expand-notch", false, "启动后立即展开并钉住顶部刘海面板")
	startHidden := flag.Bool("start-hidden", false, "启动后仅静默驻留顶部刘海，不自动弹出主窗口")
	restoreScreencapture := flag.Bool("restore-screencapture", false, "还原系统截屏位置到接管前状态（比较后无损还原，不拉起界面，崩溃急救用）")
	flag.Parse()

	if *restoreScreencapture {
		os.Exit(runRestoreScreencaptureMain())
	}

	if *check {
		if err := schema.SelfCheck(); err != nil {
			log.Fatalf("健康自检未通过：%v", err)
		}
		fmt.Printf("%s %s (mygo) 健康自检通过（SQLite 原生库加载 + V1→V2→V3→V4→V5→V6 迁移 + quick_check 全部成功）\n", core.AppName, core.AppVersion)
		return
	}

	// 测试专用构建（-tags assetry_selftest）在 init 里注册自测入口；
	// 默认构建恒为 nil，正式产物里没有参数，也没有任何执行自测的路径。
	if selfTestHook != nil && selfTestHook() {
		return
	}

	opts := appui.LaunchOptions{
		ExpandNotchOnLaunch: *expandNotch,
		StartHidden:         *startHidden,
		AllowMultiInstance:  strings.TrimSpace(os.Getenv("ASSETRY_ALLOW_MULTI_INSTANCE")) == "1",
	}
	if err := appui.Run(opts); err != nil {
		log.Fatal(err)
	}
}

// runRestoreScreencaptureMain 是 CLI 急救正式入口：仅凭锁文件执行比较后还原。
func runRestoreScreencaptureMain() int {
	lockPath, err := capture.DefaultLockPath()
	if err != nil {
		fmt.Printf("还原系统截图位置失败：%v\n", err)
		return 1
	}
	res, err := capture.RestoreFromLock(lockPath, capture.NewMacDefaultsBackend())
	printRestoreResult(res, err)
	if err != nil {
		return 1
	}
	return 0
}

// runRestoreScreencaptureCmd 可注入后端与锁路径，供隔离单测验证（绝不触碰真实系统偏好）。
func runRestoreScreencaptureCmd(lockPath string, backend capture.PrefsBackend) (capture.RestoreResult, error) {
	return capture.RestoreFromLock(lockPath, backend)
}

func printRestoreResult(res capture.RestoreResult, err error) {
	if err != nil {
		fmt.Printf("还原系统截图位置未完全成功：%v\n", err)
		if res.Message != "" {
			fmt.Printf("%s\n", res.Message)
		}
	} else {
		fmt.Printf("%s\n", res.Message)
	}
	if len(res.RestoredKeys) > 0 {
		fmt.Printf("已还原的键：%s\n", strings.Join(res.RestoredKeys, "、"))
	}
	if len(res.SkippedKeys) > 0 {
		fmt.Printf("保留不动的键（已被手动更改，尊重其新值）：%s\n", strings.Join(res.SkippedKeys, "、"))
	}
	if res.Outcome == capture.RestoreOutcomeNoTakeover {
		fmt.Printf("锁文件路径：%s\n", "（无记录，未改动任何系统设置）")
	}
}
