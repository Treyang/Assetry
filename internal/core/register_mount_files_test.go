package core

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
)

func writeTestPNG(t *testing.T, path string, w, h int) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 200, G: 80, B: 40, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestScreenshotsBuiltinMountAndRegisterMountFiles(t *testing.T) {
	hubDir := filepath.Join(t.TempDir(), "hub")
	store := NewLibraryStore()
	if err := store.OpenHub(hubDir); err != nil {
		t.Fatalf("OpenHub 失败: %v", err)
	}
	defer store.Close()

	mount, ok := store.ScreenshotsMount()
	if !ok {
		t.Fatalf("OpenHub 后必须自动登记内置截屏挂载，实际挂载: %+v", store.Mounts())
	}
	if mount.Kind != model.MountKindSystemScreenshots {
		t.Fatalf("截屏挂载内存标识应归一为 system_screenshots，实际 %s（根路径 %s）", mount.Kind, mount.RootPath)
	}
	if mount.DefaultTier != model.MountDefaultTierSource || mount.Template != model.MountTemplateGallery || mount.Capability != model.MountCapabilityReadWrite {
		t.Fatalf("截屏挂载默认档位不符: %+v", mount)
	}
	if filepath.Base(mount.RootPath) != libfs.ScreenshotsDirName {
		t.Fatalf("截屏挂载根目录应为数据目录下 screenshots/: %s", mount.RootPath)
	}
	if info, err := os.Stat(mount.RootPath); err != nil || !info.IsDir() {
		t.Fatalf("截屏目录应已创建: err=%v", err)
	}
	if realShots, err := libfs.EvalRealPath(filepath.Join(hubDir, libfs.ScreenshotsDirName)); err == nil && mount.RootPath != realShots {
		t.Fatalf("截屏挂载根路径未对齐真实路径: got=%s want=%s", mount.RootPath, realShots)
	}

	// 新截屏落盘：目标目录内写一张真实 PNG，走窄口原地入库并附 #截图 标签。
	name := "截屏 2026-12-10 10.00.00.png"
	absPath := filepath.Join(mount.RootPath, name)
	writeTestPNG(t, absPath, 7, 5)

	revBefore := store.ReadRevision()
	items, err := store.RegisterMountFiles(mount.UID, []string{name}, []string{"#截图"})
	if err != nil {
		t.Fatalf("RegisterMountFiles 失败: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("应登记恰好 1 条，实际 %d (%+v)", len(items), items)
	}
	item := items[0]
	if item.PixelWidth != 7 || item.PixelHeight != 5 {
		t.Fatalf("像素尺寸应落库 7x5，实际 %dx%d", item.PixelWidth, item.PixelHeight)
	}
	if item.RelativePath != name || item.Storage != "in_place" || item.MountUID != mount.UID {
		t.Fatalf("原地索引字段不符: rel=%s storage=%s mountUID=%s", item.RelativePath, item.Storage, item.MountUID)
	}
	foundTag := false
	for _, tag := range item.Tags {
		if tag == "截图" {
			foundTag = true
		}
	}
	if !foundTag {
		t.Fatalf("应写入截图标签（库内规整为无 # 前缀口径），实际 tags=%v", item.Tags)
	}
	if _, err := os.Stat(absPath); err != nil {
		t.Fatalf("原地登记绝不能移动原文件: %v", err)
	}
	if store.ReadRevision() <= revBefore {
		t.Fatalf("登记后应推进 readRevision: before=%d after=%d", revBefore, store.ReadRevision())
	}

	// 重复登记幂等：同一文件只建一条卡。
	again, err := store.RegisterMountFiles(mount.UID, []string{name}, []string{"截图"})
	if err != nil {
		t.Fatalf("重复登记失败: %v", err)
	}
	if len(again) != 1 || again[0].UID != item.UID {
		t.Fatalf("重复登记应返回同一条目: %+v vs %+v", again, items)
	}
	countForMount := 0
	for _, it := range store.Items() {
		if it.MountUID == mount.UID && it.RelativePath == name {
			countForMount++
		}
	}
	if countForMount != 1 {
		t.Fatalf("同一截屏文件应只索引一条，实际 %d", countForMount)
	}

	// 越界与点文件拒绝。
	if _, err := store.RegisterMountFiles(mount.UID, []string{"../escape.png"}, nil); err == nil {
		t.Fatalf("越界相对路径必须拒绝")
	}
	writeTestPNG(t, filepath.Join(mount.RootPath, ".hidden.png"), 2, 2)
	if _, err := store.RegisterMountFiles(mount.UID, []string{".hidden.png"}, nil); err == nil {
		t.Fatalf("点开头临时文件必须拒绝登记")
	}

	// 内置截屏目录不可移除。
	if err := store.RemoveMount(mount.UID); err == nil || !strings.Contains(err.Error(), "不可移除") {
		t.Fatalf("移除内置截屏目录应被拒绝，实际 err=%v", err)
	}
}
