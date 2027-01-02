package schema

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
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

// TestHistoricalMigrationV1ToV6SchemaFrozen 锁定已落盘 V1–V6 历史迁移产出的完整 sqlite_master
// 表/索引/触发器定义（与 migration_v3_test.go 的 V1/V2 原文锁定互补），防止后续修改任一已发布历史迁移。
func TestHistoricalMigrationV1ToV6SchemaFrozen(t *testing.T) {
	if DatabaseUserVersion != 7 {
		t.Fatalf("当前数据库版本应为 7，实际 %d", DatabaseUserVersion)
	}
	ctx := context.Background()
	db, err := sqlite.Open(ctx, ":memory:", sqlite.OpenOptions{BusyTimeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	defer db.Close()
	if err := ApplyConnectionPragmas(ctx, db); err != nil {
		t.Fatalf("设置 Pragma 失败: %v", err)
	}
	if _, err := db.Transaction(ctx, v1MigrationStatements); err != nil {
		t.Fatalf("执行 V1 失败: %v", err)
	}
	if _, err := db.Execute(ctx, "PRAGMA user_version = 1"); err != nil {
		t.Fatalf("写 V1 版本失败: %v", err)
	}
	v2Stmts, err := pendingV2Statements(ctx, db)
	if err != nil {
		t.Fatalf("准备 V2 失败: %v", err)
	}
	if err := commitVersion(ctx, db, v2Stmts, 2); err != nil {
		t.Fatalf("执行 V2 失败: %v", err)
	}
	if err := migrateToV3(ctx, db, MigrateOptions{}); err != nil {
		t.Fatalf("执行 V3 失败: %v", err)
	}
	if err := migrateToV4(ctx, db); err != nil {
		t.Fatalf("执行 V4 失败: %v", err)
	}
	if err := migrateToV5(ctx, db); err != nil {
		t.Fatalf("执行 V5 失败: %v", err)
	}
	if err := migrateToV6(ctx, db); err != nil {
		t.Fatalf("执行 V6 失败: %v", err)
	}
	if got := readUserVersion(t, db); got != 6 {
		t.Fatalf("V1→V6 完成后版本号应为 6，实际 %d", got)
	}

	rows, err := db.Query(ctx, `SELECT type, name, tbl_name, sql FROM sqlite_master WHERE sql IS NOT NULL AND name NOT LIKE 'sqlite_%' AND name NOT LIKE 'items_fts_%' ORDER BY type, name`)
	if err != nil {
		t.Fatalf("查询 sqlite_master 失败: %v", err)
	}
	lines := make([]string, 0, len(rows.Values)+len(v6MigrationStatements))
	for _, r := range rows.Values {
		lines = append(lines, fmt.Sprintf("%v|%v|%v|%v", r[0], r[1], r[2], r[3]))
	}
	for _, s := range v6MigrationStatements {
		lines = append(lines, "V6SQL|"+s.SQL)
	}
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	got := hex.EncodeToString(sum[:])
	const wantSHA256 = "18e47962d0e0df23c3241c309f3a4b3374837725c76d1dd8d936d72d8bf2a140"
	if got != wantSHA256 {
		t.Fatalf("V1–V6 历史迁移冻结 DDL 摘要变化（已落盘历史迁移严禁修改）:\ngot  %s\nwant %s\nobjects=%d", got, wantSHA256, len(rows.Values))
	}

	// 负版本号报错应列出包含 V6 在内的当前支持版本范围。
	if _, err := db.Execute(ctx, "PRAGMA user_version = -1"); err != nil {
		t.Fatal(err)
	}
	err = MigrateDatabase(ctx, db, MigrateOptions{})
	if err == nil || !strings.Contains(err.Error(), "5、6 与 7") {
		t.Fatalf("负版本号错误应列出全部支持版本（含 6 与 7），实际 err=%v", err)
	}
}
