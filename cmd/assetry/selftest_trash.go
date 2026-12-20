//go:build assetry_selftest

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"

	"assetry/internal/core/libfs"
	"github.com/egoist/mygo"
)

var trashSelfTestPath string

func init() {
	flag.StringVar(&trashSelfTestPath, "trash-selftest", "", "把指定文件移入系统废纸篓并输出 JSON 结果（仅测试专用构建可用，需 ASSETRY_TRASH_SELFTEST=1）")
	selfTestHook = func() bool {
		if trashSelfTestPath == "" {
			return false
		}
		if err := runTrashSelfTest(trashSelfTestPath); err != nil {
			log.Fatalf("废纸篓自检失败：%v", err)
		}
		return true
	}
}
func runTrashSelfTest(path string) error {
	if os.Getenv("ASSETRY_TRASH_SELFTEST") != "1" {
		return fmt.Errorf("需要显式设置 ASSETRY_TRASH_SELFTEST=1 才允许真实写入系统废纸篓")
	}
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("待移入废纸篓的文件不可读: %w", err)
	}
	var trashPath string
	var trashErr error
	mygo.App.WhenReady(func() { trashPath, trashErr = libfs.MoveToSystemTrash(path); mygo.App.Quit() })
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
