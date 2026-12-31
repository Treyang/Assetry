package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
)

// seedLegacyInboxLayout 把已建成的新版库改造成旧「收件箱」布局：
// files/ 内已登记的文件整体改名到 收件箱/，再把内置「全部」挂载指回 收件箱/，
// 并按需在新 files/ 里放一个同名冲突文件，用于验证迁移既不覆盖、也不丢内容。
func seedLegacyInboxLayout(t *testing.T, store *LibraryStore, hubDir string, conflictContent string) {
	t.Helper()
	legacyDir := filepath.Join(hubDir, libfs.InboxDirName)
	filesDir := filepath.Join(hubDir, libfs.FilesDirName)
	if err := os.Rename(filesDir, legacyDir); err != nil {
		t.Fatalf("改造成旧布局失败: %v", err)
	}
	if err := os.MkdirAll(filesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if conflictContent != "" {
		if err := os.WriteFile(filepath.Join(filesDir, "dup.md"), []byte(conflictContent), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	realLegacy, err := libfs.EvalRealPath(legacyDir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := dbCtx()
	defer cancel()
	if _, err := store.db.Execute(ctx, `UPDATE mounts SET root_path = ?, display_name = '收件箱' WHERE kind = ?`, realLegacy, string(model.MountKindSystemInbox)); err != nil {
		t.Fatalf("回写旧挂载路径失败: %v", err)
	}
	store.Close()
}

// TestLegacyInboxMigratesIntoFilesWithBackupConflictAndIdempotency 验证旧「收件箱」迁入 files/：
// 迁移前存在 hub.sqlite 备份、逐字节 SHA-256 一致、同名冲突零覆盖、mount/rel_path 正确、
// 旧空目录移除，且二次打开幂等。
func TestLegacyInboxMigratesIntoFilesWithBackupAndConflict(t *testing.T) {
	base := t.TempDir()
	hubDir := filepath.Join(base, "hub")
	store := NewLibraryStore()
	if err := store.OpenHub(hubDir); err != nil {
		t.Fatalf("OpenHub 失败: %v", err)
	}
	inbox, ok := store.InboxMount()
	if !ok {
		t.Fatal("缺少内置「全部」挂载")
	}
	samples := map[string]string{"alpha.md": "甲内容", filepath.Join("nested", "beta.txt"): "乙内容", "dup.md": "旧库同名内容"}
	for rel, content := range samples {
		abs := filepath.Join(inbox.RootPath, rel)
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.ReconcileMount(inbox.UID); err != nil {
		t.Fatalf("扫描「全部」失败: %v", err)
	}
	before := make(map[string]string)
	for _, item := range store.Items() {
		before[item.ID] = mustSHA(t, store.ItemAbsPath(item))
	}
	seedLegacyInboxLayout(t, store, hubDir, "新 files 里的同名文件")

	reopened := NewLibraryStore()
	t.Cleanup(func() { reopened.Close() })
	if err := reopened.OpenHub(hubDir); err != nil {
		t.Fatalf("重开 Hub 迁移失败: %v", err)
	}
	backups, bErr := libfs.ListBackupNames(libfs.NewLibraryLocation(hubDir))
	if bErr != nil || len(backups) == 0 {
		t.Fatalf("迁移前必须先生成 hub.sqlite 备份: names=%v err=%v", backups, bErr)
	}
	if info, statErr := os.Stat(filepath.Join(hubDir, libfs.MetaDirName, "backups", backups[len(backups)-1])); statErr != nil || info.Size() == 0 {
		t.Fatalf("备份文件不可用: %v", statErr)
	}
	if _, err := os.Stat(filepath.Join(hubDir, libfs.InboxDirName)); !os.IsNotExist(err) {
		t.Fatalf("旧「收件箱」内容全部迁走且目录为空后必须移除: %v", err)
	}
	migrated, ok := reopened.InboxMount()
	if !ok || migrated.DisplayName != "全部" {
		t.Fatalf("「全部」挂载显示名应归一化: ok=%v name=%q", ok, migrated.DisplayName)
	}
	if wantFiles := filepath.Join(mustRealPath(t, hubDir), libfs.FilesDirName); migrated.RootPath != wantFiles {
		t.Fatalf("「全部」挂载应指向 files/: got=%q want=%q", migrated.RootPath, wantFiles)
	}
	if got, want := mustRead(t, filepath.Join(migrated.RootPath, "alpha.md")), "甲内容"; got != want {
		t.Fatalf("迁移后内容不一致: got=%q want=%q", got, want)
	}
	if got, want := mustRead(t, filepath.Join(migrated.RootPath, "nested", "beta.txt")), "乙内容"; got != want {
		t.Fatalf("子目录内容与层级迁移不一致: got=%q want=%q", got, want)
	}
	if got := mustRead(t, filepath.Join(migrated.RootPath, "dup.md")); got != "新 files 里的同名文件" {
		t.Fatalf("同名冲突绝不能覆盖 files/ 已有文件: got=%q", got)
	}
	if got := mustRead(t, filepath.Join(migrated.RootPath, "dup (2).md")); got != "旧库同名内容" {
		t.Fatalf("冲突文件应以 (2) 后缀保留: got=%q", got)
	}
	// 条目 id 与 uid 保留、rel_path 指向新落点、SHA-256 与迁移前逐字节一致
	seen := make(map[string]model.AssetItem)
	for _, item := range reopened.Items() {
		seen[item.RelativePath] = item
		if item.FileHealth.Missing {
			t.Fatalf("迁移后条目不应缺失: %+v", item)
		}
		if got := mustSHA(t, reopened.ItemAbsPath(item)); got != before[item.ID] {
			t.Fatalf("条目 %s 迁移后内容哈希不一致: got=%s want=%s", item.RelativePath, got, before[item.ID])
		}
	}
	dup, ok := seen["dup (2).md"]
	if !ok {
		t.Fatalf("冲突条目的 rel_path 应更新为 dup (2).md，实际 %v", keysOf(seen))
	}
	if dup.MountID != migrated.ID || dup.MountUID != migrated.UID {
		t.Fatalf("迁移后条目归属未切换到「全部」挂载: %+v", dup)
	}

	// 二次打开必须幂等：不再移动、不再报错、内容与归属保持
	reopened.Close()
	again := NewLibraryStore()
	t.Cleanup(func() { again.Close() })
	if err := again.OpenHub(hubDir); err != nil {
		t.Fatalf("二次打开失败: %v", err)
	}
	if got := len(again.Items()); got != len(before) {
		t.Fatalf("二次打开不应改变条目数: got=%d want=%d", got, len(before))
	}
	if got := mustRead(t, filepath.Join(migrated.RootPath, "dup (2).md")); got != "旧库同名内容" {
		t.Fatalf("二次打开后冲突文件内容被改动: %q", got)
	}
	if _, err := os.Stat(filepath.Join(hubDir, libfs.InboxDirName)); !os.IsNotExist(err) {
		t.Fatalf("二次打开不应重建旧「收件箱」目录: %v", err)
	}
}

// TestLegacyInboxKeepsDirectoryWhenResidueRemains 验证旧目录里有不支持的条目（符号链接）时：
// 中止迁移、保留全部文件、旧目录不删除，绝不静默覆盖或丢失。
func TestLegacyInboxKeepsDirectoryWhenResidueRemains(t *testing.T) {
	hubDir := filepath.Join(t.TempDir(), "hub")
	store := NewLibraryStore()
	if err := store.OpenHub(hubDir); err != nil {
		t.Fatalf("OpenHub 失败: %v", err)
	}
	inbox, _ := store.InboxMount()
	if err := os.WriteFile(filepath.Join(inbox.RootPath, "keep.md"), []byte("保留内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReconcileMount(inbox.UID); err != nil {
		t.Fatal(err)
	}
	seedLegacyInboxLayout(t, store, hubDir, "")
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("库外文件"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(hubDir, libfs.InboxDirName, "escape.txt")); err != nil {
		t.Fatal(err)
	}

	reopened := NewLibraryStore()
	t.Cleanup(func() { reopened.Close() })
	if err := reopened.OpenHub(hubDir); err != nil {
		t.Fatalf("重开 Hub 不应因迁移失败而整体失败: %v", err)
	}
	legacy := filepath.Join(hubDir, libfs.InboxDirName)
	if _, err := os.Stat(legacy); err != nil {
		t.Fatalf("存在未识别残留时必须保留旧「收件箱」目录: %v", err)
	}
	if got := mustRead(t, filepath.Join(legacy, "keep.md")); got != "保留内容" {
		t.Fatalf("迁移中止后旧目录文件必须原样保留: %q", got)
	}
	if _, err := os.Stat(filepath.Join(hubDir, libfs.FilesDirName, "keep.md")); !os.IsNotExist(err) {
		t.Fatalf("迁移中止时不得把文件提前搬进 files/: %v", err)
	}
	if got := mustRead(t, outside); got != "库外文件" {
		t.Fatalf("符号链接目标绝不能被移动: %q", got)
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取 %s 失败: %v", path, err)
	}
	return string(raw)
}

func mustSHA(t *testing.T, path string) string {
	t.Helper()
	sum, err := libfs.Sha256File(path)
	if err != nil {
		t.Fatalf("计算 %s sha256 失败: %v", path, err)
	}
	return sum
}

func keysOf[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// TestHubInboxIngestLandsInFilesAndPromotesToAll 固化「全部」兜底目录：
// 新库只建 files/、内置挂载显示名归一化为「全部」、files/ 下的条目正常出现在「全部」。
func TestHubInboxIngestLandsInFilesAndPromotesToAll(t *testing.T) {
	hubDir := filepath.Join(t.TempDir(), "hub")
	store := NewLibraryStore()
	t.Cleanup(func() { store.Close() })
	if err := store.OpenHub(hubDir); err != nil {
		t.Fatalf("OpenHub 失败: %v", err)
	}
	inbox, ok := store.InboxMount()
	if !ok || inbox.DisplayName != "全部" {
		t.Fatalf("内置「全部」挂载缺失或显示名未归一化: ok=%v name=%q", ok, inbox.DisplayName)
	}
	if _, err := os.Stat(filepath.Join(hubDir, libfs.InboxDirName)); !os.IsNotExist(err) {
		t.Fatalf("新建数据目录不得再创建旧「收件箱」目录: %v", err)
	}
	if err := os.WriteFile(filepath.Join(inbox.RootPath, "memo.md"), []byte("备忘内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReconcileMount(inbox.UID); err != nil {
		t.Fatalf("扫描「全部」失败: %v", err)
	}
	items := store.FilterItems(model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterAll}})
	if len(items) != 1 || items[0].MountUID != inbox.UID || items[0].RelativePath != "memo.md" {
		t.Fatalf("「全部」应包含 files/ 下的条目: %+v", items)
	}
	if !strings.HasSuffix(store.ItemAbsPath(items[0]), filepath.Join(libfs.FilesDirName, "memo.md")) {
		t.Fatalf("条目绝对路径应落在 files/ 内: %q", store.ItemAbsPath(items[0]))
	}
}
