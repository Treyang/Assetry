package schema

import (
	"assetry/internal/core/identity"
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
)

func openV6FixtureDB(t *testing.T, dbPath string) *sqlite.DB {
	t.Helper()
	ctx := context.Background()
	db, err := sqlite.Open(ctx, dbPath, sqlite.OpenOptions{BusyTimeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	if err := ApplyConnectionPragmas(ctx, db); err != nil {
		t.Fatalf("设置 pragma 失败: %v", err)
	}
	if _, err := db.Transaction(ctx, v1MigrationStatements); err != nil {
		t.Fatalf("执行 V1 失败: %v", err)
	}
	if _, err := db.Execute(ctx, "PRAGMA user_version = 1"); err != nil {
		t.Fatalf("写 V1 失败: %v", err)
	}
	stmts, err := pendingV2Statements(ctx, db)
	if err != nil {
		t.Fatalf("准备 V2 失败: %v", err)
	}
	if _, err := db.Transaction(ctx, append(stmts, sqlite.Statement{SQL: "PRAGMA user_version = 2"})); err != nil {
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
	return db
}

func TestMigrateFreshToV7(t *testing.T) {
	ctx := context.Background()
	db, err := sqlite.Open(ctx, ":memory:", sqlite.OpenOptions{BusyTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := ApplyConnectionPragmas(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := MigrateDatabase(ctx, db, MigrateOptions{}); err != nil {
		t.Fatalf("新建库迁移 V7 失败: %v", err)
	}
	if got := readUserVersion(t, db); got != DatabaseUserVersion {
		t.Fatalf("期望版本 %d，实际 %d", DatabaseUserVersion, got)
	}
	for _, tbl := range []string{"tree_branches", "tree_placements", "asset_versions"} {
		exists, err := sqliteObjectExists(ctx, db, "table", tbl)
		if err != nil || !exists {
			t.Fatalf("缺少 V7 表 %s (exists=%v err=%v)", tbl, exists, err)
		}
	}
}

func TestMigrateV6ToV7ResetsOldAssetIdentitiesOnceAndPreservesData(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "hub.sqlite")
	db := openV6FixtureDB(t, dbPath)
	now := time.Now()
	nowMs := now.UnixMilli()
	assetUID := identity.NewULID(now)
	colUID := identity.NewULID(now.Add(time.Millisecond))
	if _, err := db.Transaction(ctx, []sqlite.Statement{
		{SQL: `INSERT INTO items (kind, storage, rel_path, name, ext, size, note, created_at, updated_at, uid, space, asset_tier, tier_locked) VALUES ('text', 'in_place', 'notes/a.md', '笔记A', '.md', 12, '保留备注', ?, ?, ?, 'mount', 'asset', 1)`, Args: []any{nowMs, nowMs, assetUID}},
		{SQL: `INSERT INTO items (kind, storage, rel_path, name, ext, size, note, created_at, updated_at, uid, space, asset_tier, tier_locked) VALUES ('note', NULL, NULL, '收藏帖', NULL, 0, '原帖保留', ?, ?, ?, 'collection', 'asset', 1)`, Args: []any{nowMs, nowMs, colUID}},
		{SQL: `INSERT INTO tags (id, name) VALUES (1, '重要')`},
		{SQL: `INSERT INTO item_tags (item_id, tag_id) VALUES (1, 1)`},
		{SQL: `INSERT INTO item_relations (from_uid, to_uid, kind, created_at) VALUES (?, ?, 'saved_from', ?)`, Args: []any{assetUID, colUID, nowMs}},
	}); err != nil {
		t.Fatalf("写入 V6 夹具失败: %v", err)
	}
	if err := MigrateDatabase(ctx, db, MigrateOptions{}); err != nil {
		t.Fatalf("V6->V7 迁移失败: %v", err)
	}
	if got := readUserVersion(t, db); got != 7 {
		t.Fatalf("迁移后版本应为 7，实际 %d", got)
	}
	preV7 := countPrefixFiles(t, filepath.Join(dir, "backups"), "pre-v7-")
	if len(preV7) != 1 {
		t.Fatalf("V6->V7 必须生成 1 份 pre-v7 备份，实际 %v", preV7)
	}
	// 普通条目的旧资产身份应已清空，备注、路径、标签、血缘与收藏原帖完整保留。
	rows, err := db.Query(ctx, `SELECT asset_tier, tier_locked, rel_path, note FROM items WHERE uid = ?`, assetUID)
	if err != nil || len(rows.Values) != 1 {
		t.Fatalf("查询条目失败: %v", err)
	}
	if rows.Values[0][0] != "source" || rows.Values[0][1].(int64) != 0 || rows.Values[0][2] != "notes/a.md" || rows.Values[0][3] != "保留备注" {
		t.Fatalf("撤销后字段异常: %#v", rows.Values[0])
	}
	colRows, _ := db.Query(ctx, `SELECT asset_tier FROM items WHERE uid = ?`, colUID)
	if len(colRows.Values) != 1 || colRows.Values[0][0] != "asset" {
		t.Fatalf("收藏空间条目不应被撤销改写: %#v", colRows.Values)
	}
	relRows, _ := db.Query(ctx, `SELECT COUNT(*) FROM item_relations WHERE from_uid = ? AND to_uid = ?`, assetUID, colUID)
	if relRows.Values[0][0].(int64) != 1 {
		t.Fatalf("血缘关系必须完整保留")
	}
	// 再次手动精选后重跑 MigrateDatabase：不得重复清空！
	if _, err := db.Execute(ctx, `UPDATE items SET asset_tier = 'asset', tier_locked = 1 WHERE uid = ?`, assetUID); err != nil {
		t.Fatal(err)
	}
	if err := MigrateDatabase(ctx, db, MigrateOptions{}); err != nil {
		t.Fatal(err)
	}
	rows, _ = db.Query(ctx, `SELECT asset_tier, tier_locked FROM items WHERE uid = ?`, assetUID)
	if rows.Values[0][0] != "asset" || rows.Values[0][1].(int64) != 1 {
		t.Fatalf("二次启动不得重复清空新精选的资产身份: %#v", rows.Values[0])
	}
	_ = db.Close()
}
