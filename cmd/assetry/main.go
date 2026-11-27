package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"

	"assetry/internal/core"
	appui "assetry/internal/ui"
	"github.com/egoist/mygo"
)

func main() {
	check := flag.Bool("check", false, "执行无头健康自检（真实加载 SQLite 并跑通建表迁移）后立即退出")
	expandNotch := flag.Bool("expand-notch", false, "启动后立即展开并钉住顶部刘海面板")
	onboarding := flag.Bool("onboarding", false, "强制弹出首次目录路径引导窗")
	trashSelfTest := flag.String("trash-selftest", "", "把指定文件移入系统废纸篓并输出 JSON 结果（真实废纸篓集成实测专用，需 ASSETRY_TRASH_SELFTEST=1）")
	flag.Parse()

	if *check {
		if err := core.SelfCheck(); err != nil {
			log.Fatalf("健康自检未通过：%v", err)
		}
		fmt.Printf("%s %s (mygo) 健康自检通过（SQLite 原生库加载 + V1 建表迁移 + quick_check 全部成功）\n", core.AppName, core.AppVersion)
		return
	}

	if *trashSelfTest != "" {
		if err := runTrashSelfTest(*trashSelfTest); err != nil {
			log.Fatalf("废纸篓自检失败：%v", err)
		}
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

// runTrashSelfTest 在 mygo 应用主循环内把一个临时文件移入真实系统废纸篓，
// 并把废纸篓内路径以 JSON 打到标准输出，供门控集成测试核对「放回原处」记录。
// 只允许在显式设置 ASSETRY_TRASH_SELFTEST=1 时执行，避免误伤真实文件。
func runTrashSelfTest(path string) error {
	if os.Getenv("ASSETRY_TRASH_SELFTEST") != "1" {
		return fmt.Errorf("需要显式设置 ASSETRY_TRASH_SELFTEST=1 才允许真实写入系统废纸篓")
	}
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("待移入废纸篓的文件不可读: %w", err)
	}

	var trashPath string
	var trashErr error
	mygo.App.WhenReady(func() {
		trashPath, trashErr = core.MoveToSystemTrash(path)
		mygo.App.Quit()
	})
	if err := mygo.App.Run(); err != nil {
		return fmt.Errorf("应用主循环启动失败: %w", err)
	}
	if trashErr != nil {
		return fmt.Errorf("移入系统废纸篓失败: %w", trashErr)
	}
	out, err := json.Marshal(map[string]string{"trashPath": trashPath})
	if err != nil {
		return fmt.Errorf("序列化结果失败: %w", err)
	}
	fmt.Println(string(out))
	return nil
}
