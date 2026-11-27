package core

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// withInjectedLinkError 在测试期间把硬链接实现替换成固定失败码，结束后恢复真实 os.Link。
func withInjectedLinkError(t *testing.T, err error) {
	t.Helper()
	original := linkFile
	linkFile = func(src, dst string) error {
		return &os.LinkError{Op: "link", Old: src, New: dst, Err: err}
	}
	t.Cleanup(func() { linkFile = original })
}

// TestS2PlaceFileNoReplaceTreatsEPermAsPermissionNotVolumeCapability 验证 EPERM 不再被当作
// 「卷不支持硬链接」：目标卷能建探测文件并链接成功时，独占落位直接报权限错误，
// 绝不退化到「先查后改」的竞态回退路径，源文件也不许被挪走。
func TestS2PlaceFileNoReplaceTreatsEPermAsPermissionNotVolumeCapability(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "待落位.txt")
	dst := filepath.Join(dir, "目标.txt")
	if err := os.WriteFile(src, []byte("权限被拒时这份内容必须原地不动"), 0o644); err != nil {
		t.Fatal(err)
	}
	withInjectedLinkError(t, syscall.EPERM)

	err := placeFileNoReplace(src, dst)
	if err == nil {
		t.Fatalf("EPERM 且目标卷支持硬链接时必须报错，不能悄悄回退到检查后改名")
	}
	if !strings.Contains(err.Error(), "权限拒绝") {
		t.Fatalf("错误信息应说清是权限问题而非卷能力: %v", err)
	}
	if !errors.Is(err, syscall.EPERM) {
		t.Fatalf("错误应包裹原始 EPERM 便于排障: %v", err)
	}
	if got, readErr := os.ReadFile(src); readErr != nil || string(got) != "权限被拒时这份内容必须原地不动" {
		t.Fatalf("源文件不应被移动或改动: got %q err=%v", got, readErr)
	}
	if _, statErr := os.Lstat(dst); !os.IsNotExist(statErr) {
		t.Fatalf("落位失败时目标路径不应出现文件: %v", statErr)
	}
	// 探测文件必须清理干净，不在目标目录留残留
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".assetry-link-probe-") {
			t.Fatalf("硬链接探测文件残留: %s", entry.Name())
		}
	}
}

// TestS2PlaceFileNoReplaceFallsBackWhenVolumeLacksHardLinks 验证真正的「卷不支持硬链接」
// （ENOTSUP）仍然回退到检查后改名，普通复制入库不会被误拦。
func TestS2PlaceFileNoReplaceFallsBackWhenVolumeLacksHardLinks(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "fat32源.txt")
	dst := filepath.Join(dir, "fat32目标.txt")
	if err := os.WriteFile(src, []byte("不支持硬链接的卷也要能落位"), 0o644); err != nil {
		t.Fatal(err)
	}
	withInjectedLinkError(t, syscall.ENOTSUP)

	if err := placeFileNoReplace(src, dst); err != nil {
		t.Fatalf("卷不支持硬链接时应回退到改名落位: %v", err)
	}
	if got, readErr := os.ReadFile(dst); readErr != nil || string(got) != "不支持硬链接的卷也要能落位" {
		t.Fatalf("回退落位内容不一致: got %q err=%v", got, readErr)
	}
	if _, statErr := os.Lstat(src); !os.IsNotExist(statErr) {
		t.Fatalf("落位成功后暂存文件应被移除: %v", statErr)
	}
}

// TestS2WriteBytesToTempRefusesExistingFile 验证暂存文件「已存在就失败」：
// 预先放一个同名暂存文件，它的内容必须原封不动。
func TestS2WriteBytesToTempRefusesExistingFile(t *testing.T) {
	dir := t.TempDir()
	tmpPath := filepath.Join(dir, "paste-1700000000000000000.tmp")
	original := []byte("这是别的进程或上一次崩溃留下的暂存文件")
	if err := os.WriteFile(tmpPath, original, 0o644); err != nil {
		t.Fatal(err)
	}

	err := writeBytesToTemp([]byte("新的一次粘贴内容"), tmpPath)
	if err == nil {
		t.Fatal("暂存文件已存在时必须失败，不能截断覆盖")
	}
	if !strings.Contains(err.Error(), "已存在") {
		t.Fatalf("错误信息应说明暂存文件已存在: %v", err)
	}
	if got, readErr := os.ReadFile(tmpPath); readErr != nil || string(got) != string(original) {
		t.Fatalf("已存在的暂存文件内容被改动: got %q err=%v", got, readErr)
	}
}

// TestS2StageFileToTempRefusesExistingFile 同上，覆盖 backup.go 的暂存复制路径。
func TestS2StageFileToTempRefusesExistingFile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(t.TempDir(), "源.db")
	if err := os.WriteFile(src, []byte("源数据库内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	tmpPath := filepath.Join(dir, "backup-20261127-1.tmp")
	original := []byte("上一次运行留下的备份暂存文件")
	if err := os.WriteFile(tmpPath, original, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := stageFileToTemp(src, tmpPath); err == nil {
		t.Fatal("暂存文件已存在时必须失败，不能截断覆盖")
	}
	if got, readErr := os.ReadFile(tmpPath); readErr != nil || string(got) != string(original) {
		t.Fatalf("已存在的暂存文件内容被改动: got %q err=%v", got, readErr)
	}
}

// TestS2RestoreStageUsesUniqueNameAndSweepsStaleResidue 验证「放回原处」的跨卷暂存文件：
// 不再用固定名字截断已有文件，崩溃残留能在下一次放回时被清掉，最终权限保持 0644。
func TestS2RestoreStageUsesUniqueNameAndSweepsStaleResidue(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "报告.pdf")
	payload := []byte("放回原处的正文内容")
	src := filepath.Join(t.TempDir(), "trash-源.pdf")
	if err := os.WriteFile(src, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	// 旧实现的固定名字真文件：内容必须原封不动
	legacy := filepath.Join(dir, ".报告.pdf.assetry-restore.tmp")
	legacyContent := []byte("用户或旧版本留下的同名文件")
	if err := os.WriteFile(legacy, legacyContent, 0o644); err != nil {
		t.Fatal(err)
	}
	// 上一次放回崩溃留下的唯一名残留：应被清理
	stale := filepath.Join(dir, ".报告.pdf.assetry-restore-9999.tmp")
	if err := os.WriteFile(stale, []byte("上次崩溃残留"), 0o644); err != nil {
		t.Fatal(err)
	}

	stagedPath, err := stageFileToSiblingTemp(src, dst)
	if err != nil {
		t.Fatalf("生成放回暂存文件失败: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(stagedPath) })

	if stagedPath == legacy {
		t.Fatalf("暂存文件仍是固定名字，可能与已有文件撞名: %s", stagedPath)
	}
	if filepath.Dir(stagedPath) != dir {
		t.Fatalf("暂存文件必须落在目标同目录（改名不跨卷）: %s", stagedPath)
	}
	if got, readErr := os.ReadFile(stagedPath); readErr != nil || string(got) != string(payload) {
		t.Fatalf("暂存文件内容不一致: got %q err=%v", got, readErr)
	}
	info, err := os.Stat(stagedPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o644 {
		t.Fatalf("暂存文件权限应与原实现一致（0644）: %v", perm)
	}
	if got, readErr := os.ReadFile(legacy); readErr != nil || string(got) != string(legacyContent) {
		t.Fatalf("固定名字的同名文件被改动: got %q err=%v", got, readErr)
	}
	if _, statErr := os.Stat(stale); !os.IsNotExist(statErr) {
		t.Fatalf("上次崩溃的暂存残留应被清理: %v", statErr)
	}
}
