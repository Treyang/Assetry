//go:build assetry_selftest

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"

	"assetry/internal/core/libfs"
	appui "assetry/internal/ui"
	"github.com/egoist/mygo"
)

// 本文件只在 `go build -tags assetry_selftest` 的测试专用构建里编译：
// 正式产物既没有 --trash-selftest / --onboarding-size-check 参数，
// 也没有任何执行真实废纸篓自测或引导窗尺寸自检的入口。
var (
	trashSelfTestPath   string
	onboardingSizeCheck bool
)

func init() {
	flag.StringVar(&trashSelfTestPath, "trash-selftest", "", "把指定文件移入系统废纸篓并输出 JSON 结果（仅测试专用构建可用，需 ASSETRY_TRASH_SELFTEST=1）")
	flag.BoolVar(&onboardingSizeCheck, "onboarding-size-check", false, "引导窗尺寸自测：先缩到 93×97 再走生产显示路径恢复 560×410")
	selfTestHook = func() bool {
		if onboardingSizeCheck {
			if err := appui.RunOnboardingSizeSelfTest(); err != nil {
				log.Fatalf("%v", err)
			}
			fmt.Println("引导窗尺寸自检通过：93×97 → showOnboardingWindow → 560×410")
			return true
		}
		if trashSelfTestPath == "" {
			return false
		}
		if err := runTrashSelfTest(trashSelfTestPath); err != nil {
			log.Fatalf("废纸篓自检失败：%v", err)
		}
		return true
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
		trashPath, trashErr = libfs.MoveToSystemTrash(path)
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
