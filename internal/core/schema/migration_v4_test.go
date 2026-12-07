package schema

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"assetry/internal/core/identity"
	"assetry/internal/core/libfs"
	"github.com/egoist/mygo/plugins/sqlite"
)

// newV3SampleDatabase 构造一个真实 user_version=3 的样本库，写入带 uid、标签与 OCR 文本的历史行。
func newV3SampleDatabase(t *testing.T, root string) (string, string) {
	t.Helper()
	dbPath := newV2SampleDatabase(t, root)
	libUID := identity.NewULID(time.UnixMilli(1733400000000))
	ctx := context.Background()
	db, err := sqlite.Open(ctx, dbPath, sqlite.OpenOptions{BusyTimeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("打开 V2 样本库失败: %v", err)
	}
	defer db.Close()
	if err := ApplyConnectionPragmas(ctx, db); err != nil {
		t.Fatalf("设置 Pragma 失败: %v", err)
	}
	if err := migrateToV3(ctx, db, MigrateOptions{LibraryUID: libUID}); err != nil {
		t.Fatalf("升级到 V3 样本库失败: %v", err)
	}
	// 补充一条带 rel_path 的文件条目、标签与 OCR 正文，验证 V4 升级全部无损保留
	fileUID := identity.NewULID(time.UnixMilli(1733400000500))
	if _, err := db.Transaction(ctx, []sqlite.Statement{
		{SQL: `INSERT INTO items (uid, kind, storage, rel_path, name, ext, size, created_at, updated_at, ocr_status) VALUES (?, 'image', 'managed', 'files/demo.png', 'demo.png', '.png', 1024, 1733400000500, 1733400000500, 'ready')`, Args: []any{fileUID}},
		{SQL: `INSERT INTO tags (id, name) VALUES (1, '架构')`},
		{SQL: `INSERT INTO item_tags (item_id, tag_id) VALUES ((SELECT id FROM items WHERE uid = ?), 1)`, Args: []any{fileUID}},
		{SQL: `INSERT INTO ocr_text (item_id, text) VALUES ((SELECT id FROM items WHERE uid = ?), '端侧识字正文')`, Args: []any{fileUID}},
	}); err != nil {
		t.Fatalf("写入 V3 附加样本失败: %v", err)
	}
	if _, err := db.Query(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatalf("V3 样本检查点失败: %v", err)
	}
	return dbPath, libUID
}

func TestMigrateV3ToV4PreservesDataAndCreatesPreV4Backup(t *testing.T) {
	root := t.TempDir()
	dbPath, libUID := newV3SampleDatabase(t, root)
	db := openMigrationDB(t, dbPath)
	ctx := context.Background()

	if got := readUserVersion(t, db); got != 3 {
		t.Fatalf("升级前版本号应为 3，实际 %d", got)
	}
	if err := MigrateDatabase(ctx, db, MigrateOptions{LibraryUID: libUID}); err != nil {
		t.Fatalf("V3→V4 迁移失败: %v", err)
	}
	if got := readUserVersion(t, db); got != DatabaseUserVersion {
		t.Fatalf("迁移后版本号应为 %d，实际 %d", DatabaseUserVersion, got)
	}

	// 验证 pre-v4 不可轮转备份确实生成且仍为 V3 状态
	backupsDir := filepath.Join(root, libfs.MetaDirName, "backups")
	preV4 := countPrefixFiles(t, backupsDir, "pre-v4-")
	if len(preV4) != 1 {
		t.Fatalf("V3→V4 必须生成 1 份 pre-v4 备份，实际 %v", preV4)
	}
	preDB := openMigrationDB(t, filepath.Join(backupsDir, preV4[0]))
	if got := readUserVersion(t, preDB); got != 3 {
		t.Fatalf("pre-v4 备份版本号应为 3，实际 %d", got)
	}

	// 验证 mounts / item_relations / 新索引全部就位，旧 idx_items_rel_path 已移除
	for _, obj := range []struct{ kind, name string }{
		{"table", "mounts"},
		{"table", "item_relations"},
		{"index", "idx_mounts_root"},
		{"index", "idx_mounts_legacy"},
		{"index", "idx_item_relations_to"},
		{"index", "idx_items_mount_rel_path"},
		{"index", "idx_items_mount"},
		{"index", "idx_items_space"},
		{"index", "idx_items_tier"},
		{"index", "idx_items_ext"},
	} {
		exists, err := sqliteObjectExists(ctx, db, obj.kind, obj.name)
		if err != nil || !exists {
			t.Fatalf("V4 迁移后缺少 %s %s (err=%v)", obj.kind, obj.name, err)
		}
	}
	oldIdxExists, err := sqliteObjectExists(ctx, db, "index", "idx_items_rel_path")
	if err != nil || oldIdxExists {
		t.Fatalf("V4 迁移后旧单列唯一索引 idx_items_rel_path 应已移除 (exists=%v err=%v)", oldIdxExists, err)
	}

	// 验证原有 4 条记录的 uid、标签与 OCR 文本全部无损保留
	rows, err := db.Query(ctx, `SELECT COUNT(*), COUNT(DISTINCT uid) FROM items`)
	if err != nil {
		t.Fatal(err)
	}
	if rows.Values[0][0].(int64) != 4 || rows.Values[0][1].(int64) != 4 {
		t.Fatalf("历史条数或 uid 数量异常: %v", rows.Values[0])
	}
	ocrRows, err := db.Query(ctx, `SELECT text FROM ocr_text`)
	if err != nil || len(ocrRows.Values) != 1 || ocrRows.Values[0][0].(string) != "端侧识字正文" {
		t.Fatalf("OCR 文本未保留: %v err=%v", ocrRows.Values, err)
	}
	tagRows, err := db.Query(ctx, `SELECT t.name FROM tags t JOIN item_tags it ON it.tag_id = t.id`)
	if err != nil || len(tagRows.Values) != 1 || tagRows.Values[0][0].(string) != "架构" {
		t.Fatalf("标签未保留: %v err=%v", tagRows.Values, err)
	}
}

func TestV4MountRelPathUniquenessAndRelations(t *testing.T) {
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
		t.Fatal(err)
	}

	now := time.Now().UnixMilli()
	m1UID := identity.NewULID(time.UnixMilli(now))
	m2UID := identity.NewULID(time.UnixMilli(now + 1))
	if _, err := db.Transaction(ctx, []sqlite.Statement{
		{SQL: `INSERT INTO mounts (id, uid, kind, default_tier, template, capability, display_name, root_path, state, created_at, updated_at) VALUES (1, ?, 'user', 'asset', 'journal', 'read_write', '日记库', '/tmp/m1', 'online', ?, ?)`, Args: []any{m1UID, now, now}},
		{SQL: `INSERT INTO mounts (id, uid, kind, default_tier, template, capability, display_name, root_path, state, created_at, updated_at) VALUES (2, ?, 'user', 'mixed', 'docs', 'read_write', '科研库', '/tmp/m2', 'online', ?, ?)`, Args: []any{m2UID, now, now}},
	}); err != nil {
		t.Fatalf("写入双挂载记录失败: %v", err)
	}

	// 不同挂载允许相同 rel_path（如 README.md），同一挂载下相同 rel_path 必须被唯一索引拒绝
	u1 := identity.NewULID(time.UnixMilli(now + 2))
	u2 := identity.NewULID(time.UnixMilli(now + 3))
	u3 := identity.NewULID(time.UnixMilli(now + 4))
	if _, err := db.Execute(ctx, `INSERT INTO items (uid, mount_id, space, asset_tier, tier_locked, kind, storage, rel_path, name, created_at, updated_at) VALUES (?, 1, 'mount', 'asset', 0, 'text', 'in_place', 'README.md', 'README.md', ?, ?)`, u1, now, now); err != nil {
		t.Fatalf("挂载 1 插入 README.md 失败: %v", err)
	}
	if _, err := db.Execute(ctx, `INSERT INTO items (uid, mount_id, space, asset_tier, tier_locked, kind, storage, rel_path, name, created_at, updated_at) VALUES (?, 2, 'mount', 'source', 0, 'text', 'in_place', 'README.md', 'README.md', ?, ?)`, u2, now, now); err != nil {
		t.Fatalf("挂载 2 插入同名 README.md 应允许，实际失败: %v", err)
	}
	if _, err := db.Execute(ctx, `INSERT INTO items (uid, mount_id, space, asset_tier, tier_locked, kind, storage, rel_path, name, created_at, updated_at) VALUES (?, 1, 'mount', 'asset', 0, 'text', 'in_place', 'README.md', 'README.md', ?, ?)`, u3, now, now); err == nil {
		t.Fatalf("同一挂载下重复 rel_path 必须被 idx_items_mount_rel_path 拒绝")
	}

	// 验证 item_relations 支持 1 对多血缘与非法 kind 拦截
	if _, err := db.Execute(ctx, `INSERT INTO item_relations (from_uid, to_uid, kind, created_at) VALUES (?, ?, 'derived_from', ?)`, u1, u2, now); err != nil {
		t.Fatalf("写入合法血缘失败: %v", err)
	}
	if _, err := db.Execute(ctx, `INSERT INTO item_relations (from_uid, to_uid, kind, created_at) VALUES (?, ?, 'invalid_kind', ?)`, u1, u2, now); err == nil {
		t.Fatalf("非法血缘 kind 必须被 CHECK 约束拒绝")
	}
}

func TestMigrateV4IdempotentRecoveryFromPartialState(t *testing.T) {
	root := t.TempDir()
	dbPath, libUID := newV3SampleDatabase(t, root)
	db := openMigrationDB(t, dbPath)
	ctx := context.Background()

	// 模拟 V4 中途崩溃：已建 mounts 与部分列，但 user_version 仍停留在 3
	if _, err := db.Execute(ctx, `ALTER TABLE items ADD COLUMN space TEXT`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Execute(ctx, `CREATE TABLE item_relations (from_uid TEXT NOT NULL, to_uid TEXT NOT NULL, kind TEXT NOT NULL CHECK (kind IN ('derived_from','promoted_from','saved_from')), created_at INTEGER NOT NULL, PRIMARY KEY (from_uid, to_uid, kind))`); err != nil {
		t.Fatal(err)
	}
	if err := MigrateDatabase(ctx, db, MigrateOptions{LibraryUID: libUID}); err != nil {
		t.Fatalf("V4 崩溃中间态幂等续跑失败: %v", err)
	}
	if got := readUserVersion(t, db); got != DatabaseUserVersion {
		t.Fatalf("续跑后版本号应为 %d，实际 %d", DatabaseUserVersion, got)
	}
}

func TestMigrateV3ToV4AlwaysCreatesDedicatedPreV4EvenWhenDailyBackupExists(t *testing.T) {
	root := t.TempDir()
	dbPath, libUID := newV3SampleDatabase(t, root)
	loc := libfs.NewLibraryLocation(root)
	now := time.Now()

	// 先生成一份真实有效的当日每日备份（YYYYMMDD.db）
	created, dailyPath, err := libfs.BackupDatabaseOnOpen(loc, now)
	if err != nil || !created {
		t.Fatalf("预建当日有效日备失败: created=%v path=%s err=%v", created, dailyPath, err)
	}

	// 当日再写入一条新记录，确保日备已滞后于迁移前最新状态
	db := openMigrationDB(t, dbPath)
	ctx := context.Background()
	extraUID := identity.NewULID(now)
	if _, err := db.Execute(ctx, `INSERT INTO items (uid, kind, name, created_at, updated_at) VALUES (?, 'note', '日备后新增', ?, ?)`,
		extraUID, now.UnixMilli(), now.UnixMilli()); err != nil {
		t.Fatalf("写入日备后新记录失败: %v", err)
	}

	if err := MigrateDatabase(ctx, db, MigrateOptions{LibraryUID: libUID}); err != nil {
		t.Fatalf("V3→V4 迁移失败: %v", err)
	}

	// 即使当日有效日备存在，V3→V4 仍必须独占生成 1 份 pre-v4-* 副本，且包含日备后新增的记录
	backupsDir := loc.BackupsDirPath()
	preV4 := countPrefixFiles(t, backupsDir, "pre-v4-")
	if len(preV4) != 1 {
		t.Fatalf("已有有效日备时 V3→V4 仍必须生成 1 份独立 pre-v4 副本，实际 %v", preV4)
	}
	preDB := openMigrationDB(t, filepath.Join(backupsDir, preV4[0]))
	if got := readUserVersion(t, preDB); got != 3 {
		t.Fatalf("pre-v4 副本应保持 V3 版本，实际 %d", got)
	}
	rows, err := preDB.Query(ctx, `SELECT COUNT(*) FROM items WHERE uid = ?`, extraUID)
	if err != nil || len(rows.Values) == 0 || rows.Values[0][0].(int64) != 1 {
		t.Fatalf("pre-v4 副本必须包含迁移前最新提交的新增行，实际 %v err=%v", rows.Values, err)
	}

	// PruneBackups 绝不能删除 pre-v4-* 不可轮转副本
	if err := libfs.PruneBackups(loc); err != nil {
		t.Fatalf("PruneBackups 失败: %v", err)
	}
	if after := countPrefixFiles(t, backupsDir, "pre-v4-"); len(after) != 1 {
		t.Fatalf("pre-v4 不可轮转副本被 PruneBackups 误删: %v", after)
	}
}
