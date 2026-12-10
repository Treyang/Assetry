package schema

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"assetry/internal/core/libfs"
	"github.com/egoist/mygo/plugins/sqlite"
)

// newV5SampleDatabase 在 V4 样本之上只跑 V5 增量（不动版本号之外的结构），供 V6 测试造起点。
func newV5SampleDatabase(t *testing.T, root string) (string, string) {
	t.Helper()
	dbPath, libUID := newV4SampleDatabase(t, root)
	ctx := context.Background()
	db, err := sqlite.Open(ctx, dbPath, sqlite.OpenOptions{BusyTimeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("打开 V4 样本库失败: %v", err)
	}
	defer db.Close()
	if err := ApplyConnectionPragmas(ctx, db); err != nil {
		t.Fatalf("设置 Pragma 失败: %v", err)
	}
	if err := migrateToV5(ctx, db); err != nil {
		t.Fatalf("升级到 V5 样本库失败: %v", err)
	}
	if _, err := db.Query(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatalf("V5 样本检查点失败: %v", err)
	}
	return dbPath, libUID
}

func assertV6Objects(t *testing.T, db *sqlite.DB) {
	t.Helper()
	ctx := context.Background()
	for _, obj := range []struct{ kind, name string }{
		{"table", "item_visual"},
		{"table", "item_triage"},
		{"table", "item_embeddings"},
		{"index", "idx_item_triage_snooze"},
		{"index", "idx_item_embeddings_model"},
	} {
		exists, err := sqliteObjectExists(ctx, db, obj.kind, obj.name)
		if err != nil || !exists {
			t.Fatalf("V6 后缺少 %s %s (exists=%v err=%v)", obj.kind, obj.name, exists, err)
		}
	}
}

func TestMigrateFreshToV6(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	db, err := sqlite.Open(ctx, ":memory:", sqlite.OpenOptions{BusyTimeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	defer db.Close()
	if err := ApplyConnectionPragmas(ctx, db); err != nil {
		t.Fatalf("设置 Pragma 失败: %v", err)
	}
	if err := MigrateDatabase(ctx, db, MigrateOptions{}); err != nil {
		t.Fatalf("0→V6 迁移失败: %v", err)
	}
	if got := readUserVersion(t, db); got != DatabaseUserVersion {
		t.Fatalf("迁移后版本号应为 %d，实际 %d", DatabaseUserVersion, got)
	}
	assertV6Objects(t, db)
	if err := MigrateDatabase(ctx, db, MigrateOptions{}); err != nil {
		t.Fatalf("V6 幂等重跑失败: %v", err)
	}
}

func TestMigrateV5ToV6PreservesDataAndBacksUp(t *testing.T) {
	root := t.TempDir()
	dbPath, libUID := newV5SampleDatabase(t, root)
	db := openMigrationDB(t, dbPath)
	ctx := context.Background()

	if got := readUserVersion(t, db); got != 5 {
		t.Fatalf("升级前版本号应为 5，实际 %d", got)
	}
	if err := MigrateDatabase(ctx, db, MigrateOptions{LibraryUID: libUID}); err != nil {
		t.Fatalf("V5→V6 迁移失败: %v", err)
	}
	if got := readUserVersion(t, db); got != DatabaseUserVersion {
		t.Fatalf("迁移后版本号应为 %d，实际 %d", DatabaseUserVersion, got)
	}
	assertV6Objects(t, db)

	backupsDir := filepath.Join(root, libfs.MetaDirName, "backups")
	preV6 := countPrefixFiles(t, backupsDir, "pre-v6-")
	if len(preV6) != 1 {
		t.Fatalf("V5→V6 必须生成 1 份 pre-v6 备份，实际 %v", preV6)
	}
	preDB := openMigrationDB(t, filepath.Join(backupsDir, preV6[0]))
	if got := readUserVersion(t, preDB); got != 5 {
		t.Fatalf("pre-v6 备份版本号应为 5，实际 %d", got)
	}

	rows, err := db.Query(ctx, `SELECT COUNT(*) FROM items`)
	if err != nil {
		t.Fatal(err)
	}
	if rows.Values[0][0].(int64) != 4 {
		t.Fatalf("V6 迁移后历史条数异常: %v", rows.Values[0])
	}

	// 幂等重跑：不再重复生成 pre-v6 备份。
	if err := MigrateDatabase(ctx, db, MigrateOptions{LibraryUID: libUID}); err != nil {
		t.Fatalf("V6 幂等重跑失败: %v", err)
	}
	if got := countPrefixFiles(t, backupsDir, "pre-v6-"); len(got) != 1 {
		t.Fatalf("幂等重跑不应重复生成 pre-v6 备份，实际 %v", got)
	}
}

func TestMigrateV6CrashReentry(t *testing.T) {
	root := t.TempDir()
	dbPath, libUID := newV5SampleDatabase(t, root)
	ctx := context.Background()

	// 模拟上次尝试已落下一张派生表、却未推进版本号的崩溃现场。
	db := openMigrationDB(t, dbPath)
	if _, err := db.Execute(ctx, `CREATE TABLE IF NOT EXISTS item_visual (
		item_id INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
		blurhash TEXT NOT NULL DEFAULT '', dominant_colors TEXT NOT NULL DEFAULT '[]',
		color_buckets TEXT NOT NULL DEFAULT '[]', src_mtime INTEGER NOT NULL DEFAULT 0,
		updated_at INTEGER NOT NULL DEFAULT 0)`); err != nil {
		t.Fatalf("预置半成品派生表失败: %v", err)
	}
	if _, err := db.Query(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatalf("检查点失败: %v", err)
	}
	db.Close()

	db = openMigrationDB(t, dbPath)
	if err := MigrateDatabase(ctx, db, MigrateOptions{LibraryUID: libUID}); err != nil {
		t.Fatalf("崩溃重入续跑失败: %v", err)
	}
	if got := readUserVersion(t, db); got != DatabaseUserVersion {
		t.Fatalf("续跑后版本号应为 %d，实际 %d", DatabaseUserVersion, got)
	}
	assertV6Objects(t, db)
}

func TestMigrateRejectsNewerThanV6(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	db, err := sqlite.Open(ctx, ":memory:", sqlite.OpenOptions{BusyTimeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	defer db.Close()
	if err := ApplyConnectionPragmas(ctx, db); err != nil {
		t.Fatalf("设置 Pragma 失败: %v", err)
	}
	if err := MigrateDatabase(ctx, db, MigrateOptions{}); err != nil {
		t.Fatalf("建库到 V6 失败: %v", err)
	}
	if _, err := db.Execute(ctx, "PRAGMA user_version = 99"); err != nil {
		t.Fatalf("预置未来版本号失败: %v", err)
	}
	err = MigrateDatabase(ctx, db, MigrateOptions{})
	if err == nil || !strings.Contains(err.Error(), "高于当前程序支持") {
		t.Fatalf(">V6 库应被明确拒开，实际 err=%v", err)
	}
}
