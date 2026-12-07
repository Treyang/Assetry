package schema

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"assetry/internal/core/libfs"
	"github.com/egoist/mygo/plugins/sqlite"
)

func newV4SampleDatabase(t *testing.T, root string) (string, string) {
	t.Helper()
	dbPath, libUID := newV3SampleDatabase(t, root)
	ctx := context.Background()
	db, err := sqlite.Open(ctx, dbPath, sqlite.OpenOptions{BusyTimeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("打开 V3 样本库失败: %v", err)
	}
	defer db.Close()
	if err := ApplyConnectionPragmas(ctx, db); err != nil {
		t.Fatalf("设置 Pragma 失败: %v", err)
	}
	if err := migrateToV4(ctx, db); err != nil {
		t.Fatalf("升级到 V4 样本库失败: %v", err)
	}
	if _, err := db.Query(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatalf("V4 样本检查点失败: %v", err)
	}
	return dbPath, libUID
}

func TestMigrateV4ToV5PreservesDataAndIsIdempotent(t *testing.T) {
	root := t.TempDir()
	dbPath, libUID := newV4SampleDatabase(t, root)
	db := openMigrationDB(t, dbPath)
	ctx := context.Background()

	if got := readUserVersion(t, db); got != 4 {
		t.Fatalf("升级前版本号应为 4，实际 %d", got)
	}
	if err := MigrateDatabase(ctx, db, MigrateOptions{LibraryUID: libUID}); err != nil {
		t.Fatalf("V4→V5 迁移失败: %v", err)
	}
	if got := readUserVersion(t, db); got != DatabaseUserVersion {
		t.Fatalf("迁移后版本号应为 %d，实际 %d", DatabaseUserVersion, got)
	}

	backupsDir := filepath.Join(root, libfs.MetaDirName, "backups")
	preV5 := countPrefixFiles(t, backupsDir, "pre-v5-")
	if len(preV5) != 1 {
		t.Fatalf("V4→V5 必须生成 1 份 pre-v5 备份，实际 %v", preV5)
	}
	preDB := openMigrationDB(t, filepath.Join(backupsDir, preV5[0]))
	if got := readUserVersion(t, preDB); got != 4 {
		t.Fatalf("pre-v5 备份版本号应为 4，实际 %d", got)
	}

	cols, err := TableColumns(ctx, db, "items")
	if err != nil {
		t.Fatalf("读取 items 列失败: %v", err)
	}
	if !cols["pixel_w"] || !cols["pixel_h"] {
		t.Fatalf("V5 迁移后缺少 pixel_w/pixel_h 列: %+v", cols)
	}
	hasIdx, err := sqliteObjectExists(ctx, db, "index", "idx_items_active_created")
	if err != nil || !hasIdx {
		t.Fatalf("V5 迁移后缺少索引 idx_items_active_created (exists=%v err=%v)", hasIdx, err)
	}

	rows, err := db.Query(ctx, `SELECT COUNT(*), SUM(pixel_w), SUM(pixel_h) FROM items`)
	if err != nil {
		t.Fatal(err)
	}
	if rows.Values[0][0].(int64) != 4 || rows.Values[0][1].(int64) != 0 || rows.Values[0][2].(int64) != 0 {
		t.Fatalf("V5 迁移后历史条数或默认像素尺寸异常: %v", rows.Values[0])
	}

	// 幂等重跑
	if err := MigrateDatabase(ctx, db, MigrateOptions{LibraryUID: libUID}); err != nil {
		t.Fatalf("V5 幂等重跑失败: %v", err)
	}
	if preV5After := countPrefixFiles(t, backupsDir, "pre-v5-"); len(preV5After) != 1 {
		t.Fatalf("幂等重跑不应重复生成 pre-v5 备份，实际 %v", preV5After)
	}
}
