package libfs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// newWorkbenchMount 建一个临时挂载目录，并写入一个文本文件。
func newWorkbenchMount(t *testing.T, relPath, content string) string {
	t.Helper()
	root := t.TempDir()
	target := filepath.Join(root, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

// hasDotAssetry 检查挂载目录里是否出现 .assetry（任何层级都不允许）。
func hasDotAssetry(t *testing.T, root string) bool {
	t.Helper()
	found := false
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == MetaDirName {
			found = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("遍历挂载目录失败: %v", err)
	}
	return found
}

func TestWorkbenchReadSaveAtomicAndExternalConflict(t *testing.T) {
	root := newWorkbenchMount(t, "笔记/日记.md", "# 第一天\n\n原文")
	relPath := "笔记/日记.md"

	snap, err := ReadEditableTextFile(root, relPath)
	if err != nil {
		t.Fatalf("读取编辑基线失败: %v", err)
	}
	if snap.Content != "# 第一天\n\n原文" {
		t.Fatalf("读取内容不符: %q", snap.Content)
	}
	if snap.Size != int64(len("# 第一天\n\n原文")) {
		t.Fatalf("读取大小不符: %d", snap.Size)
	}
	if len(snap.Sha256) != 64 {
		t.Fatalf("sha256 应为 64 位十六进制串，实际 %q", snap.Sha256)
	}

	// 正常保存：内容落盘、返回新基线（sha256 与内容一致）
	newContent := "# 第一天\n\n改写后的正文"
	saved, err := SaveEditableTextFileAtomic(root, relPath, newContent, snap)
	if err != nil {
		t.Fatalf("原子保存失败: %v", err)
	}
	if saved.Sha256 != HashTextContent([]byte(newContent)) {
		t.Fatalf("保存后 sha256 不符: %s", saved.Sha256)
	}
	if saved.Size != int64(len(newContent)) {
		t.Fatalf("保存后大小不符: %d", saved.Size)
	}
	onDisk, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(relPath)))
	if err != nil {
		t.Fatal(err)
	}
	if string(onDisk) != newContent {
		t.Fatalf("磁盘内容不符: %q", string(onDisk))
	}

	// 外部程序改写文件后，用旧基线保存必须被拒绝，且外部改写内容完好保留
	external := "# 外部程序写入\n\n这段内容绝不能被覆盖"
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(relPath)), []byte(external), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveEditableTextFileAtomic(root, relPath, "我的覆盖内容", saved); !errors.Is(err, ErrExternalConflict) {
		t.Fatalf("外部修改后保存必须返回 ErrExternalConflict，实际 %v", err)
	}
	kept, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(relPath)))
	if err != nil {
		t.Fatal(err)
	}
	if string(kept) != external {
		t.Fatalf("外部修改内容被覆盖了: %q", string(kept))
	}

	// 只改 mtime（内容哈希与大小不变）也必须判为外部修改
	fresh, err := ReadEditableTextFile(root, relPath)
	if err != nil {
		t.Fatal(err)
	}
	touched := fresh.MtimeNs + int64(2*1e9)
	if err := os.Chtimes(filepath.Join(root, filepath.FromSlash(relPath)), timeFromNanos(touched), timeFromNanos(touched)); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveEditableTextFileAtomic(root, relPath, "又一段内容", fresh); !errors.Is(err, ErrExternalConflict) {
		t.Fatalf("mtime 变化后保存必须返回 ErrExternalConflict，实际 %v", err)
	}

	// 文件被删除后保存：同样按外部冲突拒绝，绝不重建
	if err := os.Remove(filepath.Join(root, filepath.FromSlash(relPath))); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveEditableTextFileAtomic(root, relPath, "重建内容", fresh); !errors.Is(err, ErrExternalConflict) {
		t.Fatalf("文件消失后保存必须返回 ErrExternalConflict，实际 %v", err)
	}
}

func TestWorkbenchReadRejectsTooLargeBinaryAndEscape(t *testing.T) {
	root := t.TempDir()
	// 超过 2 MB 的文件拒绝直接编辑
	big := make([]byte, MaxEditableTextBytes+1)
	for i := range big {
		big[i] = 'a'
	}
	if err := os.WriteFile(filepath.Join(root, "big.txt"), big, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadEditableTextFile(root, "big.txt"); !errors.Is(err, ErrFileTooLargeToEdit) {
		t.Fatalf("超 2 MB 文件必须返回 ErrFileTooLargeToEdit，实际 %v", err)
	}

	// 非法 UTF-8 二进制拒绝直接编辑
	if err := os.WriteFile(filepath.Join(root, "bin.dat"), []byte{0xff, 0xfe, 0x00, 0x41}, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadEditableTextFile(root, "bin.dat"); !errors.Is(err, ErrFileNotUTF8Text) {
		t.Fatalf("非 UTF-8 文件必须返回 ErrFileNotUTF8Text，实际 %v", err)
	}

	// 目录与越界路径拒绝
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadEditableTextFile(root, "sub"); err == nil {
		t.Fatal("目录不能作为可编辑文本文件")
	}
	for _, bad := range []string{"", ".", "..", "../outside.txt", "/etc/hosts", "a/../../b", "a//b", "a\\b"} {
		if _, err := ReadEditableTextFile(root, bad); err == nil {
			t.Fatalf("越界或非法相对路径必须被拒绝: %q", bad)
		}
	}

	// 符号链接指向挂载根外：读与保存都必须拒绝
	outsideDir := t.TempDir()
	outside := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outside, []byte("挂载根外内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadEditableTextFile(root, "escape.txt"); err == nil {
		t.Fatal("指向挂载根外的符号链接必须被拒绝读取")
	}
	stale := TextFileSnapshot{Size: int64(len("挂载根外内容")), Sha256: HashTextContent([]byte("挂载根外内容"))}
	if _, err := SaveEditableTextFileAtomic(root, "escape.txt", "更改进来", stale); err == nil {
		t.Fatal("指向挂载根外的符号链接必须被拒绝写入")
	}
	untouched, err := os.ReadFile(outside)
	if err != nil {
		t.Fatal(err)
	}
	if string(untouched) != "挂载根外内容" {
		t.Fatalf("挂载根外文件被改写了: %q", string(untouched))
	}
	// 挂载根内的符号链接同样不做原地编辑（保存会替换链接本身，语义不清）
	if err := os.Symlink(filepath.Join(root, "big.txt"), filepath.Join(root, "inner-link.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadEditableTextFile(root, "inner-link.txt"); err == nil {
		t.Fatal("符号链接不是普通文件，应当拒绝直接编辑")
	}
}

func TestWorkbenchCreateNewFileAndSubdirExclusive(t *testing.T) {
	root := t.TempDir()

	// 建子目录：合法名成功，重名与非法名拒绝
	relDir, err := CreateSubdirInMount(root, "", "2026")
	if err != nil {
		t.Fatalf("新建子目录失败: %v", err)
	}
	if relDir != "2026" {
		t.Fatalf("子目录相对路径不符: %q", relDir)
	}
	if _, err := CreateSubdirInMount(root, "", "2026"); err == nil {
		t.Fatal("同名目录必须拒绝覆盖")
	}
	for _, bad := range []string{"", ".", "..", ".assetry", "a/b", "a\\b", "带\x01控制"} {
		if _, err := CreateSubdirInMount(root, "", bad); err == nil {
			t.Fatalf("非法目录名必须被拒绝: %q", bad)
		}
	}

	// 多级目录（日记 YYYY/MM）逐段创建
	if err := EnsureSubdirsInMount(root, "2026/12"); err != nil {
		t.Fatalf("逐段创建日期目录失败: %v", err)
	}
	if info, err := os.Stat(filepath.Join(root, "2026", "12")); err != nil || !info.IsDir() {
		t.Fatalf("日期目录未创建: %v", err)
	}
	if err := EnsureSubdirsInMount(root, ".assetry/hidden"); err == nil {
		t.Fatal("隐藏目录名必须被拒绝（绝不能造出 .assetry）")
	}
	if _, err := os.Stat(filepath.Join(root, MetaDirName)); !os.IsNotExist(err) {
		t.Fatalf("挂载目录绝不能出现 .assetry: %v", err)
	}

	// 同名独占新建：第二次自动加冲突后缀，绝不覆盖
	first, firstAbs, err := CreateNewFileInMount(root, "2026/12", "2026-12-06.md", []byte("# 第一次\n"))
	if err != nil {
		t.Fatalf("新建文件失败: %v", err)
	}
	if first != "2026/12/2026-12-06.md" {
		t.Fatalf("新建相对路径不符: %q", first)
	}
	second, _, err := CreateNewFileInMount(root, "2026/12", "2026-12-06.md", []byte("# 第二次\n"))
	if err != nil {
		t.Fatalf("第二次新建失败: %v", err)
	}
	if second != "2026/12/2026-12-06 (2).md" {
		t.Fatalf("同名冲突应自动加后缀，实际 %q", second)
	}
	orig, err := os.ReadFile(firstAbs)
	if err != nil {
		t.Fatal(err)
	}
	if string(orig) != "# 第一次\n" {
		t.Fatalf("已有文件被覆盖了: %q", string(orig))
	}

	// 非法文件名与不存在的目标目录一律拒绝
	for _, bad := range []string{"", ".", "..", ".hidden.md", "a/b.md", "a\\b.md"} {
		if _, _, err := CreateNewFileInMount(root, "", bad, []byte("x")); err == nil {
			t.Fatalf("非法文件名必须被拒绝: %q", bad)
		}
	}
	if _, _, err := CreateNewFileInMount(root, "不存在的目录", "a.md", []byte("x")); err == nil {
		t.Fatal("不存在的目标目录必须被拒绝（不静默建目录）")
	}
	if hasDotAssetry(t, root) {
		t.Fatal("挂载目录出现了 .assetry 残留")
	}
}

func TestWorkbenchSaveCopyAndRenameExclusive(t *testing.T) {
	root := newWorkbenchMount(t, "素材/原文.md", "# 原文\n")
	origRel := "素材/原文.md"

	newRel, newAbs, snap, err := SaveTextFileCopyAtomic(root, origRel, "# 冲突副本内容\n")
	if err != nil {
		t.Fatalf("另存副本失败: %v", err)
	}
	if newRel != "素材/原文 (冲突副本).md" {
		t.Fatalf("副本相对路径不符: %q", newRel)
	}
	if snap.Content != "# 冲突副本内容\n" || snap.Sha256 != HashTextContent([]byte("# 冲突副本内容\n")) {
		t.Fatalf("副本快照不符: %+v", snap)
	}
	copied, err := os.ReadFile(newAbs)
	if err != nil {
		t.Fatal(err)
	}
	if string(copied) != "# 冲突副本内容\n" {
		t.Fatalf("副本内容不符: %q", string(copied))
	}
	secondRel, _, _, err := SaveTextFileCopyAtomic(root, origRel, "# 第二份副本\n")
	if err != nil {
		t.Fatalf("第二次另存副本失败: %v", err)
	}
	if secondRel != "素材/原文 (冲突副本) (2).md" {
		t.Fatalf("第二次副本应加冲突后缀，实际 %q", secondRel)
	}
	original, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(origRel)))
	if err != nil {
		t.Fatal(err)
	}
	if string(original) != "# 原文\n" {
		t.Fatalf("原文件被改动了: %q", string(original))
	}

	// 正常重命名：新名存在、旧名消失
	renamedRel, renamedAbs, err := RenameFileInMount(root, origRel, "改过的名字.md")
	if err != nil {
		t.Fatalf("重命名失败: %v", err)
	}
	if renamedRel != "素材/改过的名字.md" {
		t.Fatalf("重命名相对路径不符: %q", renamedRel)
	}
	if _, err := os.Stat(renamedAbs); err != nil {
		t.Fatalf("重命名后新文件不存在: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(origRel))); !os.IsNotExist(err) {
		t.Fatalf("重命名后旧名仍存在: %v", err)
	}

	// 目标同名已存在：拒绝覆盖，两份文件都完好
	if err := os.WriteFile(filepath.Join(root, "素材", "占位.md"), []byte("占位内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := RenameFileInMount(root, "素材/改过的名字.md", "占位.md"); err == nil {
		t.Fatal("目标已存在时必须拒绝重命名覆盖")
	}
	keptPlaceholder, err := os.ReadFile(filepath.Join(root, "素材", "占位.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(keptPlaceholder) != "占位内容" {
		t.Fatalf("目标同名文件被覆盖了: %q", string(keptPlaceholder))
	}
	if _, err := os.Stat(filepath.Join(root, "素材", "改过的名字.md")); err != nil {
		t.Fatalf("拒绝覆盖后原文件必须原样保留: %v", err)
	}

	// 非法新文件名与越界旧路径一律拒绝
	for _, bad := range []string{"", ".", "..", ".hidden.md", "a/b.md", "a\\b.md", "x\x00y.md"} {
		if _, _, err := RenameFileInMount(root, "素材/改过的名字.md", bad); err == nil {
			t.Fatalf("非法新文件名必须被拒绝: %q", bad)
		}
	}
	if _, _, err := RenameFileInMount(root, "../outside.md", "a.md"); err == nil {
		t.Fatal("越界旧路径必须被拒绝")
	}

	// 仅大小写变化（APFS 大小写不敏感卷）：改名成功且目录里就是新大小写
	if isCaseInsensitiveDir(t, root) {
		if _, _, err := RenameFileInMount(root, "素材/占位.md", "占位.MD"); err != nil {
			t.Fatalf("仅大小写变化的改名失败: %v", err)
		}
		entries, err := os.ReadDir(filepath.Join(root, "素材"))
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, entry := range entries {
			if entry.Name() == "占位.MD" {
				found = true
			}
		}
		if !found {
			t.Fatalf("仅大小写变化后目录里应出现「占位.MD」，实际 %v", entries)
		}
	}
	if hasDotAssetry(t, root) {
		t.Fatal("挂载目录出现了 .assetry 残留")
	}
}

// timeFromNanos 把纳秒时间戳还原成 time.Time（供 os.Chtimes 注入 mtime 变化）。
func timeFromNanos(ns int64) time.Time {
	return time.Unix(0, ns)
}

// isCaseInsensitiveDir 探测目录所在卷是否大小写不敏感（用于跳过仅大小写改名断言）。
func isCaseInsensitiveDir(t *testing.T, dir string) bool {
	t.Helper()
	probe := filepath.Join(dir, ".assetry-case-probe")
	if err := os.WriteFile(probe, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(probe)
	info, err := os.Stat(probe)
	if err != nil {
		return false
	}
	upper, err := os.Stat(strings.ToUpper(probe))
	if err != nil {
		return false
	}
	return os.SameFile(info, upper)
}
