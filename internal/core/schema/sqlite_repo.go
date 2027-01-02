package schema

import (
	"assetry/internal/core/identity"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/egoist/mygo/plugins/sqlite"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	DatabaseUserVersion  = 7
	v3BackfillChunkSize  = 250
	sqliteConstraintCode = 19
)

type MigrateOptions struct{ LibraryUID string }
type CorruptError struct{ Detail string }
type v3BackfillTarget struct{ id, createdAtMs int64 }

func (e *CorruptError) Error() string     { return "数据库损坏: " + e.Detail }
func NewCorruptError(detail string) error { return &CorruptError{Detail: detail} }

var (
	sqliteMagicHeader = []byte("SQLite format 3\x00")
	likeEscaper       = strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_")
	// V1/V2 冻结迁移 SQL（SHA-256 锁定，严禁改字节）。
	v1MigrationStatements = []sqlite.Statement{{SQL: "CREATE TABLE items (\n    id            INTEGER PRIMARY KEY AUTOINCREMENT,\n    kind          TEXT NOT NULL,\n    storage       TEXT CHECK (storage IN ('managed','in_place','linked')),\n    rel_path      TEXT,\n    name          TEXT NOT NULL,\n    ext           TEXT,\n    size          INTEGER NOT NULL DEFAULT 0,\n    mtime         INTEGER,\n    inode         INTEGER,\n    sha256        TEXT,\n    source_path   TEXT,\n    url           TEXT,\n    body          TEXT,\n    note          TEXT,\n    created_at    INTEGER NOT NULL,\n    updated_at    INTEGER NOT NULL,\n    deleted_at    INTEGER,\n    trash_path    TEXT,\n    missing       INTEGER NOT NULL DEFAULT 0,\n    ocr_status    TEXT NOT NULL DEFAULT 'pending',\n    ocr_error     TEXT,\n    ocr_attempts  INTEGER NOT NULL DEFAULT 0,\n    thumb_status  TEXT NOT NULL DEFAULT 'pending'\n)"}, {SQL: "CREATE TABLE tags (\n    id    INTEGER PRIMARY KEY,\n    name  TEXT NOT NULL COLLATE NOCASE UNIQUE\n)"}, {SQL: "CREATE TABLE item_tags (\n    item_id INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,\n    tag_id  INTEGER NOT NULL REFERENCES tags(id) ON DELETE CASCADE,\n    PRIMARY KEY (item_id, tag_id)\n)"}, {SQL: "CREATE TABLE ocr_text (\n    item_id INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,\n    text    TEXT NOT NULL\n)"}, {SQL: "CREATE TABLE meta (\n    key   TEXT PRIMARY KEY,\n    value TEXT NOT NULL\n)"}, {SQL: `CREATE VIRTUAL TABLE items_fts USING fts5(body)`}, {SQL: `CREATE INDEX idx_items_kind ON items(kind)`}, {SQL: `CREATE INDEX idx_items_name ON items(name)`}, {SQL: `CREATE INDEX idx_items_missing ON items(missing)`}, {SQL: `CREATE INDEX idx_items_deleted ON items(deleted_at)`}, {SQL: `CREATE INDEX idx_items_ocr_status ON items(ocr_status)`}, {SQL: `CREATE INDEX idx_items_thumb_status ON items(thumb_status)`}, {SQL: `CREATE INDEX idx_item_tags_tag ON item_tags(tag_id)`}, {SQL: `CREATE UNIQUE INDEX idx_items_rel_path ON items(rel_path) WHERE rel_path IS NOT NULL AND deleted_at IS NULL`}}
	v2MigrationStatements = []sqlite.Statement{{SQL: `ALTER TABLE items ADD COLUMN external_source TEXT`}, {SQL: `ALTER TABLE items ADD COLUMN external_id TEXT`}, {SQL: `ALTER TABLE items ADD COLUMN external_meta TEXT`}, {SQL: `CREATE UNIQUE INDEX idx_items_external_ref ON items(external_source, external_id) WHERE external_source IS NOT NULL AND external_id IS NOT NULL AND deleted_at IS NULL`}}
	v6MigrationStatements = []sqlite.Statement{{SQL: `CREATE TABLE IF NOT EXISTS item_visual (item_id INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE, blurhash TEXT NOT NULL DEFAULT '', dominant_colors TEXT NOT NULL DEFAULT '[]', color_buckets TEXT NOT NULL DEFAULT '[]', src_mtime INTEGER NOT NULL DEFAULT 0, updated_at INTEGER NOT NULL DEFAULT 0)`}, {SQL: `CREATE TABLE IF NOT EXISTS item_triage (item_id INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE, snooze_until INTEGER NOT NULL DEFAULT 0, rediscovered_at INTEGER NOT NULL DEFAULT 0, updated_at INTEGER NOT NULL DEFAULT 0)`}, {SQL: `CREATE INDEX IF NOT EXISTS idx_item_triage_snooze ON item_triage(snooze_until) WHERE snooze_until > 0`}, {SQL: `CREATE TABLE IF NOT EXISTS item_embeddings (item_id INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE, space TEXT NOT NULL CHECK (space IN ('text', 'image')), model_key TEXT NOT NULL, dim INTEGER NOT NULL, scale REAL NOT NULL, vec BLOB NOT NULL, src_hash TEXT NOT NULL DEFAULT '', updated_at INTEGER NOT NULL DEFAULT 0, PRIMARY KEY (item_id, space, model_key)) WITHOUT ROWID`}, {SQL: `CREATE INDEX IF NOT EXISTS idx_item_embeddings_model ON item_embeddings(space, model_key)`}}
	v7MigrationStatements = []sqlite.Statement{{SQL: `CREATE TABLE IF NOT EXISTS tree_branches (id TEXT PRIMARY KEY, parent_id TEXT NOT NULL DEFAULT '', name TEXT NOT NULL, sort_order INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL)`}, {SQL: `CREATE TABLE IF NOT EXISTS tree_placements (item_uid TEXT PRIMARY KEY, branch_id TEXT NOT NULL DEFAULT '', sort_order INTEGER NOT NULL DEFAULT 0, usage_hint TEXT NOT NULL DEFAULT '', pinned_version INTEGER, retired INTEGER NOT NULL DEFAULT 0, updated_at INTEGER NOT NULL)`}, {SQL: `CREATE TABLE IF NOT EXISTS asset_versions (item_uid TEXT NOT NULL, version_num INTEGER NOT NULL, snapshot_sha TEXT NOT NULL, content_kind TEXT NOT NULL DEFAULT 'text', byte_size INTEGER NOT NULL DEFAULT 0, note TEXT NOT NULL DEFAULT '', mime_type TEXT NOT NULL DEFAULT '', ext TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL, PRIMARY KEY (item_uid, version_num)) WITHOUT ROWID`}, {SQL: `CREATE INDEX IF NOT EXISTS idx_tree_branches_parent ON tree_branches(parent_id, sort_order)`}, {SQL: `CREATE INDEX IF NOT EXISTS idx_tree_placements_branch ON tree_placements(branch_id, sort_order) WHERE retired = 0`}}
)

func queryScalar(ctx context.Context, db *sqlite.DB, sql string, args ...any) (any, error) {
	rows, err := db.Query(ctx, sql, args...)
	if err != nil || len(rows.Values) == 0 || len(rows.Values[0]) == 0 {
		return nil, err
	}
	return rows.Values[0][0], nil
}
func colIdx(cols []string, name string) int {
	for i, c := range cols {
		if c == name {
			return i
		}
	}
	return -1
}
func openAndRun(path string, readOnly bool, timeout time.Duration, openMsg string, fn func(context.Context, *sqlite.DB) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	db, err := sqlite.Open(ctx, path, sqlite.OpenOptions{ReadOnly: readOnly, BusyTimeout: 5 * time.Second})
	if err != nil {
		return fmt.Errorf("%s: %w", openMsg, err)
	}
	defer db.Close()
	return fn(ctx, db)
}
func appendSchemaDiff(ctx context.Context, db *sqlite.DB, stmts []sqlite.Statement, preObjs [][3]string, cols [][2]string, dropIdx string, postObjs [][3]string) ([]sqlite.Statement, error) {
	addObjs := func(objs [][3]string) error {
		for _, o := range objs {
			if ok, err := sqliteObjectExists(ctx, db, o[0], o[1]); err != nil {
				return fmt.Errorf("检查 %s %s 失败: %w", o[0], o[1], err)
			} else if !ok {
				stmts = append(stmts, sqlite.Statement{SQL: o[2]})
			}
		}
		return nil
	}
	if err := addObjs(preObjs); err != nil {
		return nil, err
	}
	if len(cols) > 0 {
		existing, err := TableColumns(ctx, db, "items")
		if err != nil {
			return nil, fmt.Errorf("读取 items 表结构失败: %w", err)
		}
		for _, c := range cols {
			if !existing[c[0]] {
				stmts = append(stmts, sqlite.Statement{SQL: c[1]})
			}
		}
	}
	if dropIdx != "" {
		if ok, err := sqliteObjectExists(ctx, db, "index", dropIdx); err != nil {
			return nil, fmt.Errorf("检查索引 %s 失败: %w", dropIdx, err)
		} else if ok {
			stmts = append(stmts, sqlite.Statement{SQL: "DROP INDEX " + dropIdx})
		}
	}
	return stmts, addObjs(postObjs)
}
func commitVersion(ctx context.Context, db *sqlite.DB, stmts []sqlite.Statement, ver int) error {
	if _, err := db.Transaction(ctx, append(stmts, sqlite.Statement{SQL: fmt.Sprintf("PRAGMA user_version = %d", ver)})); err != nil {
		return fmt.Errorf("V%d 增量迁移失败: %w", ver, err)
	}
	return nil
}
func PreflightExistingSQLiteHeader(dbPath string) error {
	f, err := os.Open(dbPath)
	if err != nil {
		return err
	}
	defer f.Close()
	var hdr [100]byte
	if n, err := io.ReadFull(f, hdr[:]); err != nil || n < 100 || !bytes.Equal(hdr[:16], sqliteMagicHeader) {
		return NewCorruptError("数据库文件头已损坏或不是有效的 SQLite 3 文件")
	}
	if wal, err := os.Stat(dbPath + "-wal"); err == nil && !wal.IsDir() && wal.Size() > 0 && (hdr[18] != 2 || hdr[19] != 2) {
		return NewCorruptError("数据库文件头日志模式与现有 WAL 文件不匹配")
	}
	return nil
}
func SelfCheck() error {
	return openAndRun(":memory:", false, 30*time.Second, "加载 SQLite 原生库失败", func(ctx context.Context, db *sqlite.DB) error {
		if err := ApplyConnectionPragmas(ctx, db); err != nil {
			return err
		}
		if err := MigrateDatabase(ctx, db, MigrateOptions{}); err != nil {
			return err
		}
		if ok, msg := QuickCheck(ctx, db); !ok {
			return fmt.Errorf("自检库完整性检查未通过: %s", msg)
		}
		return nil
	})
}
func ApplyConnectionPragmas(ctx context.Context, db *sqlite.DB) error {
	for _, p := range [][2]string{{"PRAGMA journal_mode = WAL", "设置 WAL 日志模式失败"}, {"PRAGMA synchronous = NORMAL", "设置 NORMAL 同步模式失败"}, {"PRAGMA foreign_keys = ON", "开启外键约束失败"}} {
		if _, err := db.Query(ctx, p[0]); err != nil {
			return fmt.Errorf("%s: %w", p[1], err)
		}
	}
	return nil
}
func MigrateDatabase(ctx context.Context, db *sqlite.DB, opts MigrateOptions) error {
	version, err := readDatabaseUserVersion(ctx, db)
	if err != nil {
		return fmt.Errorf("读取库结构版本失败: %w", err)
	}
	if version > DatabaseUserVersion {
		return fmt.Errorf("库结构版本 %d 高于当前程序支持的 %d：请升级 AsseTry 后再打开该库（程序不会降级或改写更高版本的库）", version, DatabaseUserVersion)
	}
	if version == DatabaseUserVersion {
		return nil
	}
	if version < 0 {
		return fmt.Errorf("不支持的库结构版本: %d（当前程序支持 0、1、2、3、4、5、6 与 %d）", version, DatabaseUserVersion)
	}
	startVersion := version
	if version == 0 {
		if _, err := db.Transaction(ctx, v1MigrationStatements); err != nil {
			return fmt.Errorf("V1 建表迁移失败: %w", err)
		}
		if _, err := db.Execute(ctx, "PRAGMA user_version = 1"); err != nil {
			return fmt.Errorf("写入 V1 库结构版本失败: %w", err)
		}
		version = 1
	}
	for _, s := range []struct {
		from       int
		prefix     string
		reuseDaily bool
		run        func() error
	}{
		{1, "pre-v2", true, func() error {
			stmts, err := pendingV2Statements(ctx, db)
			if err != nil {
				return err
			}
			return commitVersion(ctx, db, stmts, 2)
		}},
		{2, "pre-v3", true, func() error { return migrateToV3(ctx, db, opts) }},
		{3, "pre-v4", false, func() error { return migrateToV4(ctx, db) }},
		{4, "pre-v5", false, func() error { return migrateToV5(ctx, db) }},
		{5, "pre-v6", false, func() error { return migrateToV6(ctx, db) }},
		{6, "pre-v7", false, func() error { return migrateToV7(ctx, db) }},
	} {
		if version != s.from {
			continue
		}
		if startVersion > 0 {
			if err := createPreMigrationBackup(ctx, db, time.Now(), s.prefix, s.reuseDaily); err != nil {
				return err
			}
		}
		if err := s.run(); err != nil {
			return err
		}
		version++
	}
	return nil
}
func ReadLibraryUID(ctx context.Context, db *sqlite.DB) (string, error) {
	v, err := queryScalar(ctx, db, `SELECT value FROM meta WHERE key = 'library_uid' LIMIT 1`)
	if err != nil {
		return "", fmt.Errorf("读取 library_uid 失败: %w", err)
	}
	raw := ""
	if v != nil {
		raw = strings.TrimSpace(fmt.Sprint(v))
	}
	if raw == "" {
		return "", nil
	}
	norm, ok := identity.ParseULID(raw)
	if !ok {
		return "", fmt.Errorf("数据库 meta.library_uid 格式非法: %q", raw)
	}
	return norm, nil
}
func resolveV3LibraryUID(ctx context.Context, db *sqlite.DB, opts MigrateOptions) (string, error) {
	if metaUID, err := ReadLibraryUID(ctx, db); err != nil {
		return "", fmt.Errorf("V3 增量迁移失败: %w", err)
	} else if metaUID != "" {
		return metaUID, nil
	}
	dbPath, err := mainDatabaseFilePath(ctx, db)
	if err != nil {
		return "", fmt.Errorf("V3 增量迁移失败: 读取主库路径失败: %w", err)
	}
	if dbPath != "" {
		if data, err := os.ReadFile(filepath.Join(filepath.Dir(dbPath), libfs.LibraryIDFileName)); err == nil {
			raw := strings.TrimSpace(string(data))
			fileUID, ok := identity.ParseULID(raw)
			if !ok {
				return "", fmt.Errorf("V3 增量迁移失败: %s 内容不是规范 ULID: %q（绝不静默生成或覆盖新库身份）", libfs.LibraryIDFileName, raw)
			}
			if strings.TrimSpace(opts.LibraryUID) != "" {
				if normOpt, ok := identity.ParseULID(opts.LibraryUID); !ok || normOpt != fileUID {
					return "", fmt.Errorf("V3 增量迁移失败: 传入 library_uid (%q) 与磁盘 %s (%q) 不一致（绝不静默覆写）", opts.LibraryUID, libfs.LibraryIDFileName, fileUID)
				}
			}
			return fileUID, nil
		} else if !os.IsNotExist(err) {
			return "", fmt.Errorf("V3 增量迁移失败: 读取 %s 失败: %w（绝不静默生成或覆盖新库身份）", libfs.LibraryIDFileName, err)
		}
	}
	if strings.TrimSpace(opts.LibraryUID) != "" {
		normOpt, ok := identity.ParseULID(opts.LibraryUID)
		if !ok {
			return "", fmt.Errorf("V3 增量迁移失败: 传入 library_uid 格式非法: %q", opts.LibraryUID)
		}
		return normOpt, nil
	}
	return identity.NewULID(time.Now()), nil
}
func migrateToV3(ctx context.Context, db *sqlite.DB, opts MigrateOptions) error {
	libraryUID, err := resolveV3LibraryUID(ctx, db, opts)
	if err != nil {
		return err
	}
	columns, err := TableColumns(ctx, db, "items")
	if err != nil {
		return fmt.Errorf("读取 items 表结构失败: %w", err)
	}
	var stmts []sqlite.Statement
	hasUIDCol, querySQL := columns["uid"], `SELECT id, created_at FROM items ORDER BY id ASC`
	if !hasUIDCol {
		stmts = append(stmts, sqlite.Statement{SQL: `ALTER TABLE items ADD COLUMN uid TEXT`})
	} else {
		querySQL = `SELECT id, created_at, uid FROM items ORDER BY id ASC`
	}
	rows, err := db.Query(ctx, querySQL)
	if err != nil {
		return fmt.Errorf("读取待回填历史条目失败: %w", err)
	}
	targets := make([]v3BackfillTarget, 0, len(rows.Values))
	for _, row := range rows.Values {
		if len(row) < 2 {
			return fmt.Errorf("V3 增量迁移失败: 读取历史条目列数异常 (%d)", len(row))
		}
		id, ok1 := row[0].(int64)
		createdAt, ok2 := row[1].(int64)
		if !ok1 || !ok2 {
			return fmt.Errorf("V3 增量迁移失败: 条目列类型异常 %T/%T", row[0], row[1])
		}
		if hasUIDCol && row[2] != nil && row[2] != "" {
			if uidStr, ok := row[2].(string); !ok || !identity.IsCanonicalULID(uidStr) {
				return fmt.Errorf("V3 增量迁移失败: 条目 id=%d 已有非规范 uid %#v（已中止迁移）", id, row[2])
			}
			continue
		}
		targets = append(targets, v3BackfillTarget{id: id, createdAtMs: max(0, createdAt)})
	}
	updateStart := len(stmts)
	for start := 0; start < len(targets); start += v3BackfillChunkSize {
		chunk := targets[start:min(start+v3BackfillChunkSize, len(targets))]
		var sqlBuf strings.Builder
		sqlBuf.WriteString("UPDATE items SET uid = CASE id ")
		args, inArgs := make([]any, 0, len(chunk)*3), make([]any, 0, len(chunk))
		for _, t := range chunk {
			sqlBuf.WriteString("WHEN ? THEN ? ")
			args, inArgs = append(args, t.id, identity.DeterministicULID(libraryUID, t.createdAtMs, fmt.Sprintf("assetry-uid-v3|%d|%d", t.id, t.createdAtMs))), append(inArgs, t.id)
		}
		sqlBuf.WriteString("END WHERE id IN (" + strings.TrimSuffix(strings.Repeat("?,", len(inArgs)), ",") + ")")
		stmts = append(stmts, sqlite.Statement{SQL: sqlBuf.String(), Args: append(args, inArgs...)})
	}
	updateEnd := len(stmts)
	stmts, err = appendSchemaDiff(ctx, db, stmts, nil, nil, "", [][3]string{
		{"index", "idx_items_uid", `CREATE UNIQUE INDEX idx_items_uid ON items(uid)`},
		{"trigger", "trg_items_uid_required", "CREATE TRIGGER trg_items_uid_required\nBEFORE INSERT ON items\nWHEN NEW.uid IS NULL OR length(NEW.uid) <> 26 OR NEW.uid GLOB '*[^0-9A-HJ-KM-NP-TV-Z]*'\nBEGIN\n    SELECT RAISE(ABORT, 'items.uid 缺失或格式错误');\nEND"},
		{"trigger", "trg_items_uid_immutable", "CREATE TRIGGER trg_items_uid_immutable\nBEFORE UPDATE OF uid ON items\nWHEN OLD.uid IS NOT NULL AND NEW.uid IS NOT OLD.uid\nBEGIN\n    SELECT RAISE(ABORT, 'items.uid 不可修改');\nEND"},
	})
	if err != nil {
		return err
	}
	stmts = append(stmts, sqlite.Statement{SQL: `INSERT OR IGNORE INTO meta(key, value) VALUES ('library_uid', ?)`, Args: []any{libraryUID}}, sqlite.Statement{SQL: "PRAGMA user_version = 3"})
	results, err := db.Transaction(ctx, stmts)
	if err != nil {
		return fmt.Errorf("V3 增量迁移失败: %w", err)
	}
	if len(results) != len(stmts) {
		return fmt.Errorf("V3 增量迁移失败: 事务返回语句数异常 (got=%d want=%d)", len(results), len(stmts))
	}
	var updated int64
	for i := updateStart; i < updateEnd; i++ {
		updated += results[i].Changes
	}
	if updated != int64(len(targets)) {
		return fmt.Errorf("V3 增量迁移失败: 实际回填受影响行数不符 (updated=%d want=%d)", updated, len(targets))
	}
	return nil
}
func migrateToV4(ctx context.Context, db *sqlite.DB) error {
	stmts, err := appendSchemaDiff(ctx, db, nil,
		[][3]string{
			{"table", "mounts", `CREATE TABLE mounts (id INTEGER PRIMARY KEY AUTOINCREMENT, uid TEXT NOT NULL UNIQUE, kind TEXT NOT NULL CHECK (kind IN ('user','system_inbox','system_collections','legacy_library')), default_tier TEXT NOT NULL DEFAULT 'asset' CHECK (default_tier IN ('asset','source','mixed')), template TEXT NOT NULL DEFAULT 'gallery' CHECK (template IN ('gallery','journal','docs')), capability TEXT NOT NULL DEFAULT 'read_write' CHECK (capability IN ('read_only','managed_trash','read_write')), display_name TEXT NOT NULL, root_path TEXT NOT NULL, volume_uuid TEXT, root_dev INTEGER, root_inode INTEGER, legacy_library_uid TEXT, exclude_rules TEXT, state TEXT NOT NULL DEFAULT 'online' CHECK (state IN ('online','offline','removed')), sort_order INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, last_scan_at INTEGER)`},
			{"table", "item_relations", `CREATE TABLE item_relations (from_uid TEXT NOT NULL, to_uid TEXT NOT NULL, kind TEXT NOT NULL CHECK (kind IN ('derived_from','promoted_from','saved_from')), created_at INTEGER NOT NULL, PRIMARY KEY (from_uid, to_uid, kind))`},
		},
		[][2]string{{"mount_id", `ALTER TABLE items ADD COLUMN mount_id INTEGER REFERENCES mounts(id)`}, {"space", `ALTER TABLE items ADD COLUMN space TEXT`}, {"asset_tier", `ALTER TABLE items ADD COLUMN asset_tier TEXT CHECK (asset_tier IN ('asset','source'))`}, {"tier_locked", `ALTER TABLE items ADD COLUMN tier_locked INTEGER NOT NULL DEFAULT 0`}},
		"idx_items_rel_path",
		[][3]string{{"index", "idx_mounts_root", `CREATE UNIQUE INDEX idx_mounts_root ON mounts(root_path) WHERE state != 'removed'`}, {"index", "idx_mounts_legacy", `CREATE UNIQUE INDEX idx_mounts_legacy ON mounts(legacy_library_uid) WHERE legacy_library_uid IS NOT NULL`}, {"index", "idx_item_relations_to", `CREATE INDEX idx_item_relations_to ON item_relations(to_uid)`}, {"index", "idx_items_mount_rel_path", `CREATE UNIQUE INDEX idx_items_mount_rel_path ON items(COALESCE(mount_id, 0), rel_path) WHERE rel_path IS NOT NULL AND deleted_at IS NULL`}, {"index", "idx_items_mount", `CREATE INDEX idx_items_mount ON items(mount_id)`}, {"index", "idx_items_space", `CREATE INDEX idx_items_space ON items(space)`}, {"index", "idx_items_tier", `CREATE INDEX idx_items_tier ON items(asset_tier)`}, {"index", "idx_items_ext", `CREATE INDEX idx_items_ext ON items(ext)`}},
	)
	if err != nil {
		return err
	}
	return commitVersion(ctx, db, stmts, 4)
}
func migrateToV5(ctx context.Context, db *sqlite.DB) error {
	stmts, err := appendSchemaDiff(ctx, db, nil, nil, [][2]string{{"pixel_w", `ALTER TABLE items ADD COLUMN pixel_w INTEGER NOT NULL DEFAULT 0`}, {"pixel_h", `ALTER TABLE items ADD COLUMN pixel_h INTEGER NOT NULL DEFAULT 0`}}, "", [][3]string{{"index", "idx_items_active_created", `CREATE INDEX idx_items_active_created ON items(deleted_at, created_at DESC, id DESC)`}})
	if err != nil {
		return err
	}
	return commitVersion(ctx, db, stmts, 5)
}
func migrateToV6(ctx context.Context, db *sqlite.DB) error {
	return commitVersion(ctx, db, append([]sqlite.Statement(nil), v6MigrationStatements...), 6)
}
func migrateToV7(ctx context.Context, db *sqlite.DB) error {
	v, err := queryScalar(ctx, db, `SELECT value FROM meta WHERE key = 'asset_tree_v7_reset_done' LIMIT 1`)
	if err != nil {
		return fmt.Errorf("V7 迁移检查重置标记失败: %w", err)
	}
	stmts := append([]sqlite.Statement(nil), v7MigrationStatements...)
	if v == nil || strings.TrimSpace(fmt.Sprint(v)) != "1" {
		stmts = append(stmts, sqlite.Statement{SQL: `UPDATE items SET asset_tier = 'source', tier_locked = 0 WHERE asset_tier = 'asset' AND COALESCE(space, 'mount') != 'collection'`}, sqlite.Statement{SQL: `INSERT OR REPLACE INTO meta(key, value) VALUES ('asset_tree_v7_reset_done', '1')`})
	}
	return commitVersion(ctx, db, stmts, 7)
}
func historicalV1V2SQLStrings() []string {
	out := make([]string, 0, len(v1MigrationStatements)+len(v2MigrationStatements)+2)
	for _, s := range v1MigrationStatements {
		out = append(out, s.SQL)
	}
	out = append(out, "PRAGMA user_version = 1")
	for _, s := range v2MigrationStatements {
		out = append(out, s.SQL)
	}
	return append(out, "PRAGMA user_version = 2")
}
func readDatabaseUserVersion(ctx context.Context, db *sqlite.DB) (int, error) {
	v, err := queryScalar(ctx, db, "PRAGMA user_version")
	n, _ := v.(int64)
	return int(n), err
}
func pendingV2Statements(ctx context.Context, db *sqlite.DB) ([]sqlite.Statement, error) {
	return appendSchemaDiff(ctx, db, nil, nil, [][2]string{{"external_source", "ALTER TABLE items ADD COLUMN external_source TEXT"}, {"external_id", "ALTER TABLE items ADD COLUMN external_id TEXT"}, {"external_meta", "ALTER TABLE items ADD COLUMN external_meta TEXT"}}, "", [][3]string{{"index", "idx_items_external_ref", `CREATE UNIQUE INDEX idx_items_external_ref ON items(external_source, external_id) WHERE external_source IS NOT NULL AND external_id IS NOT NULL AND deleted_at IS NULL`}})
}
func TableColumns(ctx context.Context, db *sqlite.DB, table string) (map[string]bool, error) {
	rows, err := db.Query(ctx, fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return nil, err
	}
	idx := colIdx(rows.Columns, "name")
	if idx < 0 {
		return nil, fmt.Errorf("PRAGMA table_info(%s) 未返回 name 列", table)
	}
	cols := make(map[string]bool, len(rows.Values))
	for _, row := range rows.Values {
		if idx < len(row) {
			if name, ok := row[idx].(string); ok {
				cols[name] = true
			}
		}
	}
	return cols, nil
}
func sqliteObjectExists(ctx context.Context, db *sqlite.DB, kind, name string) (bool, error) {
	v, err := queryScalar(ctx, db, `SELECT COUNT(*) FROM sqlite_master WHERE type = ? AND name = ?`, kind, name)
	c, _ := v.(int64)
	return c > 0, err
}
func createPreMigrationBackup(ctx context.Context, db *sqlite.DB, now time.Time, prefix string, allowReuseDaily bool) error {
	dbPath, err := mainDatabaseFilePath(ctx, db)
	if err != nil {
		return fmt.Errorf("读取主库文件位置失败: %w", err)
	}
	if dbPath == "" {
		return nil
	}
	backupsDir := filepath.Join(filepath.Dir(dbPath), "backups")
	if allowReuseDaily {
		dailyPath := filepath.Join(backupsDir, now.Format("20060102")+".db")
		if info, err := os.Stat(dailyPath); err == nil {
			if verifyDailyBackupReusable(dailyPath, info) {
				return nil
			}
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("检查当日备份失败，已拒绝迁移: %w", err)
		}
	}
	if err := os.MkdirAll(backupsDir, 0o755); err != nil {
		return fmt.Errorf("创建迁移前副本目录失败，已拒绝迁移: %w", err)
	}
	if _, err := db.Query(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		return fmt.Errorf("迁移前检查点失败，无法生成可信的迁移前副本，已拒绝迁移: %w", err)
	}
	dst, err := nextPreMigrationBackupPath(backupsDir, now, prefix)
	if err != nil {
		return err
	}
	if err := libfs.StageFileToTemp(dbPath, dst+".tmp"); err != nil {
		return fmt.Errorf("生成迁移前副本失败，已拒绝迁移: %w", err)
	}
	if err := os.Rename(dst+".tmp", dst); err != nil {
		return libfs.RemoveResidual(dst+".tmp", fmt.Errorf("提交迁移前副本失败，已拒绝迁移: %w", err))
	}
	libfs.SyncDirBestEffort(backupsDir)
	if err := VerifyAndCheckpointStagedDB(dst); err != nil {
		return fmt.Errorf("迁移前副本校验失败，已拒绝迁移（库结构未改动）: %w", err)
	}
	return nil
}
func nextPreMigrationBackupPath(backupsDir string, now time.Time, prefix string) (string, error) {
	stamp := now.Format("20060102-150405")
	for n := 0; n <= 100; n++ {
		name := prefix + "-" + stamp + ".db"
		if n > 0 {
			name = fmt.Sprintf("%s-%s-%d.db", prefix, stamp, n+1)
		}
		cand := filepath.Join(backupsDir, name)
		if _, err := os.Lstat(cand); os.IsNotExist(err) {
			return cand, nil
		} else if err != nil {
			return "", fmt.Errorf("检查迁移前副本路径失败: %w", err)
		}
	}
	return "", fmt.Errorf("生成迁移前副本失败：同一秒内同名副本过多")
}
func verifyDailyBackupReusable(dailyPath string, info os.FileInfo) bool {
	if info == nil || info.IsDir() || info.Size() <= 0 {
		return false
	}
	stageDir, err := os.MkdirTemp("", "assetry-daily-verify-*")
	if err != nil {
		return false
	}
	defer os.RemoveAll(stageDir)
	stagedDB := filepath.Join(stageDir, "daily.sqlite")
	if libfs.StageFileToTemp(dailyPath, stagedDB) != nil {
		return false
	}
	if wal, err := os.Stat(dailyPath + "-wal"); err == nil && !wal.IsDir() && wal.Size() > 0 && libfs.StageFileToTemp(dailyPath+"-wal", stagedDB+"-wal") != nil {
		return false
	}
	return VerifyAndCheckpointStagedDB(stagedDB) == nil
}
func mainDatabaseFilePath(ctx context.Context, db *sqlite.DB) (string, error) {
	rows, err := db.Query(ctx, "PRAGMA database_list")
	if err != nil {
		return "", err
	}
	seqIdx, fileIdx := colIdx(rows.Columns, "seq"), colIdx(rows.Columns, "file")
	if seqIdx < 0 || fileIdx < 0 {
		return "", fmt.Errorf("PRAGMA database_list 未返回 seq/file 列")
	}
	for _, row := range rows.Values {
		if seqIdx < len(row) && fileIdx < len(row) {
			if seq, ok := row[seqIdx].(int64); ok && seq == 0 {
				file, _ := row[fileIdx].(string)
				return file, nil
			}
		}
	}
	return "", nil
}
func QuickCheck(ctx context.Context, db *sqlite.DB) (bool, string) {
	v, err := queryScalar(ctx, db, "PRAGMA quick_check")
	if err != nil {
		return false, fmt.Sprintf("完整性检查执行失败: %v", err)
	}
	if v == nil {
		return false, "完整性检查无返回结果"
	}
	msg := fmt.Sprint(v)
	return msg == "ok", msg
}
func CheckDatabaseFile(path string) error {
	return openAndRun(path, true, 15*time.Second, "打开数据库失败", func(ctx context.Context, db *sqlite.DB) error {
		if ok, msg := QuickCheck(ctx, db); !ok {
			return fmt.Errorf("数据库完整性检查未通过: %s", msg)
		}
		return nil
	})
}
func VerifyAndCheckpointStagedDB(stagedDB string) error {
	if err := openAndRun(stagedDB, false, 15*time.Second, "打开备份副本失败", func(ctx context.Context, db *sqlite.DB) error {
		if ok, msg := QuickCheck(ctx, db); !ok {
			return fmt.Errorf("完整性检查未通过: %s", msg)
		}
		if _, err := db.Query(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
			return fmt.Errorf("归并备份 WAL 失败: %w", err)
		}
		return nil
	}); err != nil {
		return err
	}
	_ = os.Remove(stagedDB + "-wal")
	_ = os.Remove(stagedDB + "-shm")
	f, err := os.OpenFile(stagedDB, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("打开归并后备份文件失败: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("fsync 恢复文件失败: %w", err)
	}
	return f.Close()
}
func BuildItemFTSBody(item model.AssetItem, extraBody string) string {
	parts := []string{item.Title, strings.Join(item.Tags, " "), item.Note, item.SourceURL, OCRFTSText(item)}
	if s := strings.TrimSpace(item.AISummary); s != "" {
		parts = append(parts, s)
	}
	for _, out := range item.AIOutputs {
		if text := strings.TrimSpace(out.Text); text != "" {
			parts = append(parts, text)
		}
	}
	if extraBody != "" && extraBody != item.Note {
		parts = append(parts, extraBody)
	}
	return TokenizeForFTS(strings.Join(parts, "\n"))
}
func OCRFTSText(item model.AssetItem) string {
	if item.OCR.Kind == model.OCRStatusReady {
		return item.OCR.Text
	}
	return ""
}
func TokenizeForFTS(s string) string {
	var b, word strings.Builder
	flush := func() {
		if word.Len() > 0 {
			if b.Len() > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(word.String())
			word.Reset()
		}
	}
	for _, r := range s {
		if model.IsCJKRune(r) {
			flush()
			if r != '　' {
				if b.Len() > 0 {
					b.WriteByte(' ')
				}
				b.WriteRune(r)
			}
		} else if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			flush()
		} else {
			word.WriteRune(r)
		}
	}
	flush()
	return b.String()
}
func IsSQLiteUniqueConstraint(err error, contains string) bool {
	if err == nil {
		return false
	}
	var sqliteErr *sqlite.Error
	if errors.As(err, &sqliteErr) && sqliteErr.Code == sqliteConstraintCode {
		return contains == "" || strings.Contains(sqliteErr.Message, contains)
	}
	return contains != "" && strings.Contains(err.Error(), "UNIQUE constraint failed: "+contains)
}
func IsSQLiteRelPathUniqueConstraint(err error) bool {
	return IsSQLiteUniqueConstraint(err, "items.rel_path") || IsSQLiteUniqueConstraint(err, "idx_items_mount_rel_path") || IsSQLiteUniqueConstraint(err, "index 'idx_items_mount_rel_path'") || (err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed") && strings.Contains(err.Error(), "idx_items_mount_rel_path"))
}
func NullableString(s string) any {
	if s == "" {
		return nil
	}
	return s
}
func BuildFTSMatchQuery(keywords []string) (string, bool) {
	exprs := make([]string, 0, len(keywords))
	for _, kw := range keywords {
		expr := BuildFTSMatchExpr(kw)
		if expr == "" {
			return "", false
		}
		exprs = append(exprs, expr)
	}
	return strings.Join(exprs, " AND "), len(exprs) > 0
}
func BuildFTSMatchExpr(kw string) string {
	var tokens []string
	for _, raw := range strings.Fields(TokenizeForFTS(kw)) {
		tokens = append(tokens, strings.Fields(strings.Map(func(r rune) rune {
			if strings.ContainsRune(`"*():^-+{}`, r) {
				return ' '
			}
			return r
		}, raw))...)
	}
	if len(tokens) == 0 {
		return ""
	}
	phrase := `"` + strings.Join(tokens, " ") + `"`
	if r := []rune(tokens[len(tokens)-1]); len(r) != 1 || !model.IsCJKRune(r[0]) {
		phrase += "*"
	}
	return phrase
}
func EscapeLikePattern(s string) string { return likeEscaper.Replace(s) }
func SingleRuneKeyword(keywords []string) (string, bool) {
	if len(keywords) == 1 {
		if kw := strings.TrimSpace(keywords[0]); utf8.RuneCountInString(kw) == 1 {
			return kw, true
		}
	}
	return "", false
}
