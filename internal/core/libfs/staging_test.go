package libfs

import (
	"bytes"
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

	err := PlaceFileNoReplace(src, dst)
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

	if err := PlaceFileNoReplace(src, dst); err != nil {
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

	err := WriteBytesToTemp([]byte("新的一次粘贴内容"), tmpPath)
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

	if err := StageFileToTemp(src, tmpPath); err == nil {
		t.Fatal("暂存文件已存在时必须失败，不能截断覆盖")
	}
	if got, readErr := os.ReadFile(tmpPath); readErr != nil || string(got) != string(original) {
		t.Fatalf("已存在的暂存文件内容被改动: got %q err=%v", got, readErr)
	}
}

// TestS2RestoreStageUsesUniqueNameAndKeepsSiblingFiles 验证「放回原处」的跨卷暂存文件：
// 不再用固定名字截断已有文件，也不按命名规则清理目录里的邻居文件（目录可能是用户自己的目录），
// 最终权限保持 0644。
func TestS2RestoreStageUsesUniqueNameAndKeepsSiblingFiles(t *testing.T) {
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
	// 名字长得像暂存残留的文件：目标目录可能就是用户自己的目录，同样必须原样保留
	neighbour := filepath.Join(dir, ".报告.pdf.assetry-restore-9999.tmp")
	neighbourContent := []byte("用户自己的文件，只是名字像暂存残留")
	if err := os.WriteFile(neighbour, neighbourContent, 0o644); err != nil {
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
	// 旧实现会按通配规则删掉这条「看起来像残留」的文件（B4）。目标目录可能是用户自己的目录，
	// 任何按命名规则删除邻居文件的动作都是误删，这里要求它逐字节原样保留。
	if got, readErr := os.ReadFile(neighbour); readErr != nil || !bytes.Equal(got, neighbourContent) {
		t.Fatalf("目录里原有的文件必须原样保留: got %q err=%v", got, readErr)
	}
}

// TestS2RestoreStageHandlesLongFileNames 验证放回暂存名不拼原文件名：原文件名接近文件系统
// 255 字节上限时（拼原名的实现会造出 265 字节以上的名字），暂存与放回仍能完成（A5）。
func TestS2RestoreStageHandlesLongFileNames(t *testing.T) {
	cases := []struct {
		label string
		name  string
	}{
		{"ASCII 233 字节", strings.Repeat("a", 233)},
		{"ASCII 234 字节", strings.Repeat("b", 234)},
		{"ASCII 255 字节", strings.Repeat("c", 255)},
		{"中文 84 字 252 字节", strings.Repeat("资", 84)},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			if len(tc.name) > 255 {
				t.Fatalf("测试名超过文件系统 255 字节上限: %d 字节", len(tc.name))
			}
			dir := t.TempDir()
			src := filepath.Join(t.TempDir(), "trash-长名源.pdf")
			payload := []byte("长文件名也要能跨卷放回：" + tc.label)
			if err := os.WriteFile(src, payload, 0o644); err != nil {
				t.Fatal(err)
			}
			dst := filepath.Join(dir, tc.name)

			staged, err := stageFileToSiblingTemp(src, dst)
			if err != nil {
				t.Fatalf("原文件名 %d 字节时建暂存文件失败: %v", len(tc.name), err)
			}
			// 暂存名不得拼原文件名：拼进去会随原文件名线性变长，接近文件系统上限时建不出来。
			// APFS 的上限按 255 个 UTF-16 单元计（不是字节），所以中文名要按这条结构性断言验。
			if base := filepath.Base(staged); strings.Contains(base, tc.name) {
				t.Fatalf("暂存文件名仍拼了原文件名（%d 字节）: %s", len(tc.name), base)
			}
			if err := PlaceFileNoReplace(staged, dst); err != nil {
				t.Fatalf("原文件名 %d 字节时放回失败: %v", len(tc.name), err)
			}
			if err := os.Remove(src); err != nil {
				t.Fatalf("清理废纸篓原件失败: %v", err)
			}
			if got, readErr := os.ReadFile(dst); readErr != nil || !bytes.Equal(got, payload) {
				t.Fatalf("放回内容不一致: got %q err=%v", got, readErr)
			}
		})
	}
}

// TestS2RestoreStageKeepsNeighbourUserFiles 回归 B4 触发路径 1：目标目录里的用户文件
// （旧命名规则与新暂存前缀各一个）在一次跨卷撤回的「暂存 + 放回」全程后必须逐字节不变。
// 用两个临时目录代替两块卷，直接调暂存与落位函数，不碰真实废纸篓。
func TestS2RestoreStageKeepsNeighbourUserFiles(t *testing.T) {
	targetDir := t.TempDir()
	dst := filepath.Join(targetDir, "报告.pdf")

	userFiles := []struct {
		name    string
		content []byte
	}{
		{".报告.pdf.assetry-restore-user-notes.tmp", []byte("用户自己的批注文件：匹配旧命名规则")},
		{".assetry-restore-user-notes.tmp", []byte("用户自己的批注文件：匹配新暂存前缀")},
	}
	for _, file := range userFiles {
		if err := os.WriteFile(filepath.Join(targetDir, file.name), file.content, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	trashDir := t.TempDir()
	src := filepath.Join(trashDir, "报告.pdf")
	payload := []byte("从废纸篓放回的正文内容")
	if err := os.WriteFile(src, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	// 跨卷撤回的 EXDEV 分支本体：暂存到目标同目录 → 独占落位 → 删废纸篓原件
	staged, err := stageFileToSiblingTemp(src, dst)
	if err != nil {
		t.Fatalf("暂存到目标同目录失败: %v", err)
	}
	if err := PlaceFileNoReplace(staged, dst); err != nil {
		t.Fatalf("落位放回失败: %v", err)
	}
	if err := os.Remove(src); err != nil {
		t.Fatalf("清理废纸篓原件失败: %v", err)
	}

	if got, readErr := os.ReadFile(dst); readErr != nil || !bytes.Equal(got, payload) {
		t.Fatalf("放回内容不一致: got %q err=%v", got, readErr)
	}
	for _, file := range userFiles {
		got, readErr := os.ReadFile(filepath.Join(targetDir, file.name))
		if readErr != nil {
			t.Fatalf("用户文件 %s 被删除或读不到: %v", file.name, readErr)
		}
		if !bytes.Equal(got, file.content) {
			t.Fatalf("用户文件 %s 内容被改动: got %q want %q", file.name, got, file.content)
		}
	}
	entries, err := os.ReadDir(targetDir)
	if err != nil {
		t.Fatalf("读取目标目录失败: %v", err)
	}
	known := map[string]bool{dst: true}
	for _, file := range userFiles {
		known[file.name] = true
	}
	for _, entry := range entries {
		if !known[entry.Name()] && strings.Contains(entry.Name(), restoreStagePrefix) {
			t.Fatalf("目标目录留下暂存残留: %s", entry.Name())
		}
	}
	if len(entries) != len(userFiles)+1 {
		t.Fatalf("目标目录条目数不符（应为 1 个放回文件 + %d 个用户文件）: %d", len(userFiles), len(entries))
	}
}

// TestS2RestoreStageConcurrentSameTargetKeepsBothStages 回归 B4 触发路径 2：同目录、同目标名
// 连续建两个暂存文件（模拟两次撤回交错），第二次不得删掉第一次还在写的暂存文件。
func TestS2RestoreStageConcurrentSameTargetKeepsBothStages(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "报告.pdf")
	srcDir := t.TempDir()

	firstSrc := filepath.Join(srcDir, "第一次撤回.pdf")
	firstPayload := []byte("第一次撤回的正文内容")
	if err := os.WriteFile(firstSrc, firstPayload, 0o644); err != nil {
		t.Fatal(err)
	}
	secondSrc := filepath.Join(srcDir, "第二次撤回.pdf")
	secondPayload := []byte("第二次撤回的正文内容，长度不同")
	if err := os.WriteFile(secondSrc, secondPayload, 0o644); err != nil {
		t.Fatal(err)
	}

	firstStage, err := stageFileToSiblingTemp(firstSrc, dst)
	if err != nil {
		t.Fatalf("第一次暂存失败: %v", err)
	}
	secondStage, err := stageFileToSiblingTemp(secondSrc, dst)
	if err != nil {
		t.Fatalf("第二次暂存失败: %v", err)
	}

	if firstStage == secondStage {
		t.Fatalf("两次暂存建出了同一个文件名: %s", firstStage)
	}
	if filepath.Dir(firstStage) != dir || filepath.Dir(secondStage) != dir {
		t.Fatalf("暂存文件必须落在目标同目录: %s / %s", firstStage, secondStage)
	}
	for _, staged := range []string{firstStage, secondStage} {
		if base := filepath.Base(staged); !strings.HasPrefix(base, restoreStagePrefix) {
			t.Fatalf("暂存文件名不符合命名规则: %s", base)
		}
	}

	if got, readErr := os.ReadFile(firstStage); readErr != nil || !bytes.Equal(got, firstPayload) {
		t.Fatalf("第一次暂存文件被第二次调用删掉或改写: got %q err=%v", got, readErr)
	}
	if got, readErr := os.ReadFile(secondStage); readErr != nil || !bytes.Equal(got, secondPayload) {
		t.Fatalf("第二次暂存文件内容不一致: got %q err=%v", got, readErr)
	}
}
