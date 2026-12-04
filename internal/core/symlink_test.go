package core

import (
	"assetry/internal/core/libfs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestS2SymlinkOutsideFileTreatedAsExternal 验证经过符号链接指向库外的文件按库外文件处理
// （托管复制进 files/），不会记成 in_place，库外原件保持不动。
func TestS2SymlinkOutsideFileTreatedAsExternal(t *testing.T) {
	store := newTestLibraryStore(t)
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "重要文件.txt")
	if err := os.WriteFile(outsideFile, []byte("库外原件内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(store.CurrentLocation.RootPath, "外部链接")
	if err := os.Symlink(outsideDir, linkDir); err != nil {
		t.Fatal(err)
	}

	created := store.IngestFiles([]string{filepath.Join(linkDir, "重要文件.txt")}, false)
	if len(created) != 1 {
		t.Fatalf("经符号链接的库外文件未入库: %+v（banner=%q）", created, banner(t, store))
	}
	item := created[0]
	if item.Storage != "managed" {
		t.Fatalf("符号链接指向库外的文件应托管复制: got storage=%q", item.Storage)
	}
	if item.RelativePath != "files/重要文件.txt" {
		t.Fatalf("托管副本应落在 files/: %q", item.RelativePath)
	}
	copied, err := os.ReadFile(filepath.Join(store.CurrentLocation.FilesDirPath(), "重要文件.txt"))
	if err != nil || string(copied) != "库外原件内容" {
		t.Fatalf("托管副本内容错误: %q err=%v", copied, err)
	}
	original, err := os.ReadFile(outsideFile)
	if err != nil || string(original) != "库外原件内容" {
		t.Fatalf("库外原件被改动: %q err=%v", original, err)
	}
}

// TestS2InPlaceDeleteRefusesSymlinkEscape 验证 in_place 文件在删除前重新按真实路径校验：
// 路径被换成指向库外的符号链接时拒绝删除，库外文件保持原位。
func TestS2InPlaceDeleteRefusesSymlinkEscape(t *testing.T) {
	store := newTestLibraryStore(t)
	subDir := filepath.Join(store.CurrentLocation.RootPath, "原稿")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	originalPath := filepath.Join(subDir, "原稿.txt")
	if err := os.WriteFile(originalPath, []byte("用户原稿"), 0o644); err != nil {
		t.Fatal(err)
	}
	item := store.IngestFiles([]string{originalPath}, false)[0]
	if item.Storage != "in_place" {
		t.Fatalf("库内文件应为 in_place: %q", item.Storage)
	}

	// 把真实文件移到库外，再把库内目录换成指向库外的符号链接
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "原稿.txt")
	if err := os.Rename(originalPath, outsideFile); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(subDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideDir, subDir); err != nil {
		t.Fatal(err)
	}

	if outcome := store.DeleteItem(item.ID); outcome != DeleteNeedsInPlaceConfirm {
		t.Fatalf("in_place 删除应先要求确认: %v", outcome)
	}
	if outcome := store.ConfirmPendingInPlaceDelete(); outcome != DeleteFailed {
		t.Fatalf("真实路径在库外时必须拒绝删除: %v", outcome)
	}
	if _, err := os.Stat(outsideFile); err != nil {
		t.Fatalf("库外真实文件被移走: %v", err)
	}
	if got := queryInt(t, store, `SELECT COUNT(*) FROM items WHERE id = ? AND deleted_at IS NULL`, parseDBID(item.ID)); got != 1 {
		t.Fatal("拒绝删除后不得写软删除")
	}
	if !strings.Contains(banner(t, store), "库外") {
		t.Fatalf("拒绝原因未提示: %q", banner(t, store))
	}
}

// TestS2UndoRefusesRestoreWhenParentEscapes 验证撤回放回前校验目标父目录真实路径：
// 父目录是指向库外的符号链接时拒绝放回，文件留在废纸篓。
func TestS2UndoRefusesRestoreWhenParentEscapes(t *testing.T) {
	store := newTestLibraryStore(t)
	subDir := filepath.Join(store.CurrentLocation.RootPath, "原稿")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	originalPath := filepath.Join(subDir, "原稿.txt")
	if err := os.WriteFile(originalPath, []byte("待撤回内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	item := store.IngestFiles([]string{originalPath}, false)[0]
	if outcome := store.DeleteItem(item.ID); outcome != DeleteNeedsInPlaceConfirm {
		t.Fatalf("in_place 删除应先要求确认: %v", outcome)
	}
	if outcome := store.ConfirmPendingInPlaceDelete(); outcome != DeletePerformed {
		t.Fatalf("确认删除失败: %v", outcome)
	}
	trashPath := filepath.Join(tempTrashRoot(t, store), "原稿.txt")
	if _, err := os.Stat(trashPath); err != nil {
		t.Fatalf("删除后文件未进废纸篓: %v", err)
	}

	// 原目录改成指向库外的符号链接
	outsideDir := t.TempDir()
	if err := os.Remove(subDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideDir, subDir); err != nil {
		t.Fatal(err)
	}

	if restored := store.UndoLastDelete(); restored != nil {
		t.Fatalf("父目录真实路径在库外时必须拒绝放回: %+v", restored)
	}
	if _, err := os.Stat(trashPath); err != nil {
		t.Fatalf("拒绝放回后文件应留在废纸篓: %v", err)
	}
	if entries, err := os.ReadDir(outsideDir); err != nil || len(entries) != 0 {
		t.Fatalf("库外目录不应出现文件: %v %+v", err, entries)
	}
	if !store.HasUndoableDelete() {
		t.Fatal("拒绝放回后仍应保留可撤回快照")
	}
	if !strings.Contains(banner(t, store), "库内") && !strings.Contains(banner(t, store), "库外") {
		t.Fatalf("拒绝原因未提示: %q", banner(t, store))
	}
}

// TestS2CleanTmpDirRefusesSymlink 验证启动清空 tmp 前确认它是真实目录：
// tmp 本身或其父级是指向库外的符号链接时拒绝清理，库外文件不受影响。
func TestS2CleanTmpDirRefusesSymlink(t *testing.T) {
	t.Run("tmp 本身是符号链接", func(t *testing.T) {
		root := t.TempDir()
		loc := libfs.NewLibraryLocation(root)
		if err := libfs.PrepareLibraryStructure(loc); err != nil {
			t.Fatal(err)
		}
		outsideDir := t.TempDir()
		sentinel := filepath.Join(outsideDir, "sentinel.txt")
		if err := os.WriteFile(sentinel, []byte("不许删"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(loc.TmpDirPath()); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideDir, loc.TmpDirPath()); err != nil {
			t.Fatal(err)
		}
		if err := libfs.CleanTmpDir(loc); err == nil {
			t.Fatal("tmp 是符号链接时必须拒绝清理")
		}
		if _, err := os.Stat(sentinel); err != nil {
			t.Fatalf("库外文件被清理: %v", err)
		}
	})

	t.Run("tmp 父目录是符号链接", func(t *testing.T) {
		root := t.TempDir()
		loc := libfs.NewLibraryLocation(root)
		if err := libfs.PrepareLibraryStructure(loc); err != nil {
			t.Fatal(err)
		}
		outsideMeta := t.TempDir()
		outsideTmp := filepath.Join(outsideMeta, "tmp")
		if err := os.MkdirAll(outsideTmp, 0o755); err != nil {
			t.Fatal(err)
		}
		sentinel := filepath.Join(outsideTmp, "sentinel.txt")
		if err := os.WriteFile(sentinel, []byte("不许删"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(loc.MetaDirPath()); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideMeta, loc.MetaDirPath()); err != nil {
			t.Fatal(err)
		}
		if err := libfs.CleanTmpDir(loc); err == nil {
			t.Fatal("tmp 真实路径在库外时必须拒绝清理")
		}
		if _, err := os.Stat(sentinel); err != nil {
			t.Fatalf("库外文件被清理: %v", err)
		}
	})
}
