package main

import (
	"assetry/internal/core"
	"assetry/internal/core/capture"
	"assetry/internal/core/schema"
	appui "assetry/internal/ui"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
)

var selfTestHook func() (handled bool) // 仅 -tags assetry_selftest 注册
func main() {
	check := flag.Bool("check", false, "执行无头健康自检（真实加载 SQLite 并跑通建表迁移）后立即退出")
	expandNotch := flag.Bool("expand-notch", false, "启动后立即展开并钉住顶部刘海面板")
	startHidden := flag.Bool("start-hidden", false, "启动后仅静默驻留顶部刘海，不自动弹出主窗口")
	restoreSC := flag.Bool("restore-screencapture", false, "还原系统截屏位置到接管前状态（比较后无损还原，不拉起界面，崩溃急救用）")
	flag.Parse()
	if *restoreSC {
		os.Exit(runRestoreScreencaptureMain())
	}
	if *check {
		if err := schema.SelfCheck(); err != nil {
			log.Fatalf("健康自检未通过：%v", err)
		}
		fmt.Printf("%s %s (mygo) 健康自检通过（SQLite 原生库加载 + V1→V2→V3→V4→V5→V6→V7 迁移 + quick_check 全部成功）\n", core.AppName, core.AppVersion)
		return
	}
	if selfTestHook != nil && selfTestHook() {
		return
	}
	if err := appui.Run(appui.LaunchOptions{ExpandNotchOnLaunch: *expandNotch, StartHidden: *startHidden, AllowMultiInstance: strings.TrimSpace(os.Getenv("ASSETRY_ALLOW_MULTI_INSTANCE")) == "1"}); err != nil {
		log.Fatal(err)
	}
}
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
func runRestoreScreencaptureCmd(lockPath string, backend capture.PrefsBackend) (capture.RestoreResult, error) {
	return capture.RestoreFromLock(lockPath, backend)
}
func printRestoreResult(res capture.RestoreResult, err error) {
	if err != nil {
		fmt.Printf("还原系统截图位置未完全成功：%v\n", err)
	}
	if res.Message != "" || err == nil {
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
