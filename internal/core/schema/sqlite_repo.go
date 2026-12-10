package schema

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"assetry/internal/core/identity"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"github.com/egoist/mygo/plugins/sqlite"
)

var sqliteMagicHeader = []byte("SQLite format 3\x00")

// PreflightExistingSQLiteHeader 在调用 sqlite.Open 前预检已有主库文件头（100 字节），
// 防止损坏成非 WAL 头或截断文件时 sqlite3_open/close 自动误删旁边的 -wal 故障现场。
func PreflightExistingSQLiteHeader(dbPath string) error {
	f, err := os.Open(dbPath)
	if err != nil {
		return err
	}
	defer f.Close()

	var hdr [100]byte
	n, err := io.ReadFull(f, hdr[:])
	if err != nil || n < 100 || !bytes.Equal(hdr[:16], sqliteMagicHeader) {
		return NewCorruptError("数据库文件头已损坏或不是有效的 SQLite 3 文件")
	}
	if walInfo, walErr := os.Stat(dbPath + "-wal"); walErr == nil && !walInfo.IsDir() && walInfo.Size() > 0 {
		if hdr[18] != 2 || hdr[19] != 2 {
			return NewCorruptError("数据库文件头日志模式与现有 WAL 文件不匹配")
		}
	}
	return nil
}

// DatabaseUserVersion 当前库结构版本；历史迁移脚本一旦落盘严禁修改。
const DatabaseUserVersion = 6

// MigrateOptions 配置库结构迁移所需的外部上下文。
type MigrateOptions struct {
	// LibraryUID 是库身份 26 位 ULID；当 V3 首次迁移且 meta 表尚无 library_uid 时使用。
	// 留空或格式非法时由迁移流程自动生成新的 ULID。
	LibraryUID string
}

// v1MigrationStatements 按执行顺序逐条列出 V1 建表与建索引语句（每条 Statement 只放单条 SQL）。
var v1MigrationStatements = []sqlite.Statement{
	{SQL: `CREATE TABLE items (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    kind          TEXT NOT NULL,
    storage       TEXT CHECK (storage IN ('managed','in_place','linked')),
    rel_path      TEXT,
    name          TEXT NOT NULL,
    ext           TEXT,
    size          INTEGER NOT NULL DEFAULT 0,
    mtime         INTEGER,
    inode         INTEGER,
    sha256        TEXT,
    source_path   TEXT,
    url           TEXT,
    body          TEXT,
    note          TEXT,
    created_at    INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL,
    deleted_at    INTEGER,
    trash_path    TEXT,
    missing       INTEGER NOT NULL DEFAULT 0,
    ocr_status    TEXT NOT NULL DEFAULT 'pending',
    ocr_error     TEXT,
    ocr_attempts  INTEGER NOT NULL DEFAULT 0,
    thumb_status  TEXT NOT NULL DEFAULT 'pending'
)`},
	{SQL: `CREATE TABLE tags (
    id    INTEGER PRIMARY KEY,
    name  TEXT NOT NULL COLLATE NOCASE UNIQUE
)`},
	{SQL: `CREATE TABLE item_tags (
    item_id INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
    tag_id  INTEGER NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
    PRIMARY KEY (item_id, tag_id)
)`},
	{SQL: `CREATE TABLE ocr_text (
    item_id INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
    text    TEXT NOT NULL
)`},
	{SQL: `CREATE TABLE meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
)`},
	{SQL: `CREATE VIRTUAL TABLE items_fts USING fts5(body)`},
	{SQL: `CREATE INDEX idx_items_kind ON items(kind)`},
	{SQL: `CREATE INDEX idx_items_name ON items(name)`},
	{SQL: `CREATE INDEX idx_items_missing ON items(missing)`},
	{SQL: `CREATE INDEX idx_items_deleted ON items(deleted_at)`},
	{SQL: `CREATE INDEX idx_items_ocr_status ON items(ocr_status)`},
	{SQL: `CREATE INDEX idx_items_thumb_status ON items(thumb_status)`},
	{SQL: `CREATE INDEX idx_item_tags_tag ON item_tags(tag_id)`},
	{SQL: `CREATE UNIQUE INDEX idx_items_rel_path ON items(rel_path) WHERE rel_path IS NOT NULL AND deleted_at IS NULL`},
}

// v2MigrationStatements V2 增量迁移：为浏览器扩展桥接与 X 书签同步增加外部来源列与幂等唯一索引。
// 与 V1 相同，每条 Statement 只放单条 SQL；历史 V1 脚本不得改动。
var v2MigrationStatements = []sqlite.Statement{
	{SQL: `ALTER TABLE items ADD COLUMN external_source TEXT`},
	{SQL: `ALTER TABLE items ADD COLUMN external_id TEXT`},
	{SQL: `ALTER TABLE items ADD COLUMN external_meta TEXT`},
	{SQL: `CREATE UNIQUE INDEX idx_items_external_ref ON items(external_source, external_id) WHERE external_source IS NOT NULL AND external_id IS NOT NULL AND deleted_at IS NULL`},
}

// v6MigrationStatements V6 增量迁移（018 冻结 DDL，落盘即冻结）：
// 3 张独立派生表 item_visual / item_triage / item_embeddings 与 2 个索引，
// 不 ALTER 宽化 items 主表；全部 IF NOT EXISTS，崩溃重入可幂等续跑。
var v6MigrationStatements = []sqlite.Statement{
	{SQL: `CREATE TABLE IF NOT EXISTS item_visual (
    item_id         INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
    blurhash        TEXT NOT NULL DEFAULT '',
    dominant_colors TEXT NOT NULL DEFAULT '[]',
    color_buckets   TEXT NOT NULL DEFAULT '[]',
    src_mtime       INTEGER NOT NULL DEFAULT 0,
    updated_at      INTEGER NOT NULL DEFAULT 0
)`},
	{SQL: `CREATE TABLE IF NOT EXISTS item_triage (
    item_id         INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
    snooze_until    INTEGER NOT NULL DEFAULT 0,
    rediscovered_at INTEGER NOT NULL DEFAULT 0,
    updated_at      INTEGER NOT NULL DEFAULT 0
)`},
	{SQL: `CREATE INDEX IF NOT EXISTS idx_item_triage_snooze ON item_triage(snooze_until) WHERE snooze_until > 0`},
	{SQL: `CREATE TABLE IF NOT EXISTS item_embeddings (
    item_id    INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
    space      TEXT NOT NULL CHECK (space IN ('text', 'image')),
    model_key  TEXT NOT NULL,
    dim        INTEGER NOT NULL,
    scale      REAL NOT NULL,
    vec        BLOB NOT NULL,
    src_hash   TEXT NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (item_id, space, model_key)
) WITHOUT ROWID`},
	{SQL: `CREATE INDEX IF NOT EXISTS idx_item_embeddings_model ON item_embeddings(space, model_key)`},
}

// SelfCheck 无头健康自检：真实加载 mygo/plugins/sqlite，在 :memory: 跑通 V1→V6 迁移并执行 quick_check。
func SelfCheck() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db, err := sqlite.Open(ctx, ":memory:", sqlite.OpenOptions{BusyTimeout: 5 * time.Second})
	if err != nil {
		return fmt.Errorf("加载 SQLite 原生库失败: %w", err)
	}
	defer db.Close()

	if err := ApplyConnectionPragmas(ctx, db); err != nil {
		return err
	}
	if err := MigrateDatabase(ctx, db, MigrateOptions{}); err != nil {
		return err
	}
	rows, err := db.Query(ctx, "PRAGMA quick_check")
	if err != nil {
		return fmt.Errorf("自检库完整性检查执行失败: %w", err)
	}
	if len(rows.Values) == 0 || len(rows.Values[0]) == 0 || fmt.Sprint(rows.Values[0][0]) != "ok" {
		return fmt.Errorf("自检库完整性检查未通过: %v", rows.Values)
	}
	return nil
}

// ApplyConnectionPragmas 在可写连接上统一设置 WAL、同步与外键约束。
func ApplyConnectionPragmas(ctx context.Context, db *sqlite.DB) error {
	if _, err := db.Query(ctx, "PRAGMA journal_mode = WAL"); err != nil {
		return fmt.Errorf("设置 WAL 日志模式失败: %w", err)
	}
	if _, err := db.Query(ctx, "PRAGMA synchronous = NORMAL"); err != nil {
		return fmt.Errorf("设置 NORMAL 同步模式失败: %w", err)
	}
	if _, err := db.Query(ctx, "PRAGMA foreign_keys = ON"); err != nil {
		return fmt.Errorf("开启外键约束失败: %w", err)
	}
	return nil
}

// MigrateDatabase 按 user_version 执行尚未应用的迁移；版本号用字面量语句写入（PRAGMA 不支持占位符）。
// 路径：0 → V1 → V2 → V3 → V4 → V5 → V6；高于当前程序支持的版本明确报错，绝不静默放行。
func MigrateDatabase(ctx context.Context, db *sqlite.DB, opts MigrateOptions) error {
	version, err := readDatabaseUserVersion(ctx, db)
	if err != nil {
		return fmt.Errorf("读取库结构版本失败: %w", err)
	}
	if version > DatabaseUserVersion {
		return fmt.Errorf("库结构版本 %d 高于当前程序支持的 %d：请升级 assetry 后再打开该库（程序不会降级或改写更高版本的库）", version, DatabaseUserVersion)
	}
	if version == DatabaseUserVersion {
		return nil
	}

	startVersion := version
	switch version {
	case 0:
		// 迁移整体放一个事务，保证 V1 建表原子性
		if _, err := db.Transaction(ctx, v1MigrationStatements); err != nil {
			return fmt.Errorf("V1 建表迁移失败: %w", err)
		}
		if _, err := db.Execute(ctx, "PRAGMA user_version = 1"); err != nil {
			return fmt.Errorf("写入 V1 库结构版本失败: %w", err)
		}
		version = 1
	case 1, 2, 3, 4, 5:
	default:
		return fmt.Errorf("不支持的库结构版本: %d（当前程序支持 0、1、2、3、4、5 与 %d）", version, DatabaseUserVersion)
	}

	if version == 1 {
		// 已有 V1 数据：必须先拿到迁移前副本，拿不到就拒绝改表
		if startVersion == 1 {
			if err := ensurePreMigrationBackup(ctx, db, time.Now(), "pre-v2"); err != nil {
				return err
			}
		}
		// V2：DDL 与版本号写入放在同一个事务里。若历史尝试留下了部分列（DDL 已提交、版本号未写入），
		// 先查 PRAGMA table_info / sqlite_master 跳过已有对象，绝不在 duplicate column 上卡死。
		stmts, err := pendingV2Statements(ctx, db)
		if err != nil {
			return err
		}
		stmts = append(stmts, sqlite.Statement{SQL: "PRAGMA user_version = 2"})
		if _, err := db.Transaction(ctx, stmts); err != nil {
			return fmt.Errorf("V2 增量迁移失败: %w", err)
		}
		version = 2
	}

	if version == 2 {
		if startVersion > 0 {
			if err := ensurePreMigrationBackup(ctx, db, time.Now(), "pre-v3"); err != nil {
				return err
			}
		}
		if err := migrateToV3(ctx, db, opts); err != nil {
			return err
		}
		version = 3
	}

	if version == 3 {
		if startVersion > 0 {
			if err := ensureDedicatedPreMigrationBackup(ctx, db, time.Now(), "pre-v4"); err != nil {
				return err
			}
		}
		if err := migrateToV4(ctx, db); err != nil {
			return err
		}
		version = 4
	}

	if version == 4 {
		if startVersion > 0 {
			if err := ensureDedicatedPreMigrationBackup(ctx, db, time.Now(), "pre-v5"); err != nil {
				return err
			}
		}
		if err := migrateToV5(ctx, db); err != nil {
			return err
		}
		version = 5
	}

	if version == 5 {
		// 018 V6：已有 V5 数据必须先拿到独立不轮转的迁移前副本，拿不到就拒绝建派生表。
		if startVersion > 0 {
			if err := ensureDedicatedPreMigrationBackup(ctx, db, time.Now(), "pre-v6"); err != nil {
				return err
			}
		}
		if err := migrateToV6(ctx, db); err != nil {
			return err
		}
	}
	return nil
}

// ReadLibraryUID 从 meta 表读取 library_uid；缺省返回空串，格式非法时明确返回错误。
func ReadLibraryUID(ctx context.Context, db *sqlite.DB) (string, error) {
	rows, err := db.Query(ctx, `SELECT value FROM meta WHERE key = 'library_uid' LIMIT 1`)
	if err != nil {
		return "", fmt.Errorf("读取 library_uid 失败: %w", err)
	}
	if len(rows.Values) == 0 || len(rows.Values[0]) == 0 || rows.Values[0][0] == nil {
		return "", nil
	}
	raw := strings.TrimSpace(fmt.Sprint(rows.Values[0][0]))
	if raw == "" {
		return "", nil
	}
	norm, ok := identity.ParseULID(raw)
	if !ok {
		return "", fmt.Errorf("数据库 meta.library_uid 格式非法: %q", raw)
	}
	return norm, nil
}

// resolveV3LibraryUID 在 V3 迁移前执行三方身份对账：
//  1. meta['library_uid'] 已存在时以数据库为准；
//  2. meta 缺失且磁盘 .assetry/library-id 存在并合法时直接采用文件身份（与传入冲突时报错拒绝覆写）；
//     磁盘文件存在但损坏/不可读时明确拒绝迁移；
//  3. 仅当数据库 meta 与磁盘副本均缺失时，采纳传入合法 ULID 或新生成 ULID。
func resolveV3LibraryUID(ctx context.Context, db *sqlite.DB, opts MigrateOptions) (string, error) {
	metaUID, err := ReadLibraryUID(ctx, db)
	if err != nil {
		return "", fmt.Errorf("V3 增量迁移失败: %w", err)
	}
	if metaUID != "" {
		return metaUID, nil
	}

	dbPath, err := mainDatabaseFilePath(ctx, db)
	if err != nil {
		return "", fmt.Errorf("V3 增量迁移失败: 读取主库路径失败: %w", err)
	}
	if dbPath != "" {
		fileUID, exists, fErr := readDiskLibraryIDFile(dbPath)
		if exists {
			if fErr != nil {
				return "", fmt.Errorf("V3 增量迁移失败: %w（绝不静默生成或覆盖新库身份）", fErr)
			}
			if strings.TrimSpace(opts.LibraryUID) != "" {
				normOpt, ok := identity.ParseULID(opts.LibraryUID)
				if !ok || normOpt != fileUID {
					return "", fmt.Errorf("V3 增量迁移失败: 传入 library_uid (%q) 与磁盘 %s (%q) 不一致（绝不静默覆写）", opts.LibraryUID, libfs.LibraryIDFileName, fileUID)
				}
			}
			return fileUID, nil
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

func readDiskLibraryIDFile(dbPath string) (uid string, exists bool, err error) {
	idPath := filepath.Join(filepath.Dir(dbPath), libfs.LibraryIDFileName)
	data, readErr := os.ReadFile(idPath)
	if readErr != nil {
		if os.IsNotExist(readErr) {
			return "", false, nil
		}
		return "", true, fmt.Errorf("读取 %s 失败: %w", libfs.LibraryIDFileName, readErr)
	}
	raw := strings.TrimSpace(string(data))
	norm, ok := identity.ParseULID(raw)
	if !ok {
		return "", true, fmt.Errorf("%s 内容不是规范 ULID: %q", libfs.LibraryIDFileName, raw)
	}
	return norm, true, nil
}

type v3BackfillTarget struct {
	id          int64
	createdAtMs int64
}

// migrateToV3 单事务原子执行 V3 增量迁移：新增 uid 列、校验已有 uid 规范性并确定性回填缺失行、
// 建唯一索引与非空/不可变触发器、写入 meta.library_uid，最后置 PRAGMA user_version = 3。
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
	hasUIDCol := columns["uid"]
	if !hasUIDCol {
		stmts = append(stmts, sqlite.Statement{SQL: `ALTER TABLE items ADD COLUMN uid TEXT`})
	}

	querySQL := `SELECT id, created_at FROM items ORDER BY id ASC`
	if hasUIDCol {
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
		id, ok := row[0].(int64)
		if !ok {
			return fmt.Errorf("V3 增量迁移失败: 条目 id 类型异常 %T", row[0])
		}
		createdAt, ok := row[1].(int64)
		if !ok {
			return fmt.Errorf("V3 增量迁移失败: 条目 id=%d 的 created_at 类型异常 %T", id, row[1])
		}
		if createdAt < 0 {
			createdAt = 0
		}
		if hasUIDCol {
			rawUID := row[2]
			if rawUID != nil && rawUID != "" {
				uidStr, ok := rawUID.(string)
				if !ok || !identity.IsCanonicalULID(uidStr) {
					return fmt.Errorf("V3 增量迁移失败: 条目 id=%d 已有非规范 uid %#v（已中止迁移）", id, rawUID)
				}
				continue
			}
		}
		targets = append(targets, v3BackfillTarget{id: id, createdAtMs: createdAt})
	}

	updateStart := len(stmts)
	stmts, planned, err := appendV3BackfillStatements(stmts, libraryUID, targets)
	if err != nil {
		return err
	}
	updateEnd := len(stmts)
	if planned != len(targets) {
		return fmt.Errorf("V3 增量迁移失败: 回填条数核验不符 (planned=%d want=%d)", planned, len(targets))
	}

	hasIdxUID, err := sqliteObjectExists(ctx, db, "index", "idx_items_uid")
	if err != nil {
		return fmt.Errorf("读取 uid 索引结构失败: %w", err)
	}
	if !hasIdxUID {
		stmts = append(stmts, sqlite.Statement{SQL: `CREATE UNIQUE INDEX idx_items_uid ON items(uid)`})
	}

	hasTrgRequired, err := sqliteObjectExists(ctx, db, "trigger", "trg_items_uid_required")
	if err != nil {
		return fmt.Errorf("读取 uid 必填触发器失败: %w", err)
	}
	if !hasTrgRequired {
		stmts = append(stmts, sqlite.Statement{SQL: `CREATE TRIGGER trg_items_uid_required
BEFORE INSERT ON items
WHEN NEW.uid IS NULL OR length(NEW.uid) <> 26 OR NEW.uid GLOB '*[^0-9A-HJ-KM-NP-TV-Z]*'
BEGIN
    SELECT RAISE(ABORT, 'items.uid 缺失或格式错误');
END`})
	}

	hasTrgImmutable, err := sqliteObjectExists(ctx, db, "trigger", "trg_items_uid_immutable")
	if err != nil {
		return fmt.Errorf("读取 uid 不可变触发器失败: %w", err)
	}
	if !hasTrgImmutable {
		stmts = append(stmts, sqlite.Statement{SQL: `CREATE TRIGGER trg_items_uid_immutable
BEFORE UPDATE OF uid ON items
WHEN OLD.uid IS NOT NULL AND NEW.uid IS NOT OLD.uid
BEGIN
    SELECT RAISE(ABORT, 'items.uid 不可修改');
END`})
	}

	stmts = append(stmts,
		sqlite.Statement{
			SQL:  `INSERT OR IGNORE INTO meta(key, value) VALUES ('library_uid', ?)`,
			Args: []any{libraryUID},
		},
		sqlite.Statement{SQL: "PRAGMA user_version = 3"},
	)

	results, err := db.Transaction(ctx, stmts)
	if err != nil {
		return fmt.Errorf("V3 增量迁移失败: %w", err)
	}
	if len(results) != len(stmts) {
		return fmt.Errorf("V3 增量迁移失败: 事务返回语句数异常 (got=%d want=%d)", len(results), len(stmts))
	}
	var actualUpdated int64
	for i := updateStart; i < updateEnd; i++ {
		actualUpdated += results[i].Changes
	}
	if actualUpdated != int64(len(targets)) {
		return fmt.Errorf("V3 增量迁移失败: 实际回填受影响行数不符 (updated=%d want=%d)", actualUpdated, len(targets))
	}
	return nil
}

// migrateToV4 单事务原子执行 V4 增量迁移（014 多文件夹挂载 + 资产/原始资料双层解耦 + 双向血缘表）：
// 建 mounts 与 item_relations 表，为 items 追加 mount_id/space/asset_tier/tier_locked 四列，
// 将旧单列唯一索引 idx_items_rel_path 升维为 (mount_id, rel_path)，最后置 PRAGMA user_version = 4。
// 若先前中断留下部分对象，按 PRAGMA table_info / sqlite_master 幂等跳过。
func migrateToV4(ctx context.Context, db *sqlite.DB) error {
	var stmts []sqlite.Statement

	hasMounts, err := sqliteObjectExists(ctx, db, "table", "mounts")
	if err != nil {
		return fmt.Errorf("检查 mounts 表失败: %w", err)
	}
	if !hasMounts {
		stmts = append(stmts, sqlite.Statement{SQL: `CREATE TABLE mounts (
    id                 INTEGER PRIMARY KEY AUTOINCREMENT,
    uid                TEXT NOT NULL UNIQUE,
    kind               TEXT NOT NULL CHECK (kind IN ('user','system_inbox','system_collections','legacy_library')),
    default_tier       TEXT NOT NULL DEFAULT 'asset' CHECK (default_tier IN ('asset','source','mixed')),
    template           TEXT NOT NULL DEFAULT 'gallery' CHECK (template IN ('gallery','journal','docs')),
    capability         TEXT NOT NULL DEFAULT 'read_write' CHECK (capability IN ('read_only','managed_trash','read_write')),
    display_name       TEXT NOT NULL,
    root_path          TEXT NOT NULL,
    volume_uuid        TEXT,
    root_dev           INTEGER,
    root_inode         INTEGER,
    legacy_library_uid TEXT,
    exclude_rules      TEXT,
    state              TEXT NOT NULL DEFAULT 'online' CHECK (state IN ('online','offline','removed')),
    sort_order         INTEGER NOT NULL DEFAULT 0,
    created_at         INTEGER NOT NULL,
    updated_at         INTEGER NOT NULL,
    last_scan_at       INTEGER
)`})
	}

	hasRelations, err := sqliteObjectExists(ctx, db, "table", "item_relations")
	if err != nil {
		return fmt.Errorf("检查 item_relations 表失败: %w", err)
	}
	if !hasRelations {
		stmts = append(stmts, sqlite.Statement{SQL: `CREATE TABLE item_relations (
    from_uid   TEXT NOT NULL,
    to_uid     TEXT NOT NULL,
    kind       TEXT NOT NULL CHECK (kind IN ('derived_from','promoted_from','saved_from')),
    created_at INTEGER NOT NULL,
    PRIMARY KEY (from_uid, to_uid, kind)
)`})
	}

	columns, err := TableColumns(ctx, db, "items")
	if err != nil {
		return fmt.Errorf("读取 items 表结构失败: %w", err)
	}
	colAdditions := []struct {
		name string
		sql  string
	}{
		{"mount_id", `ALTER TABLE items ADD COLUMN mount_id INTEGER REFERENCES mounts(id)`},
		{"space", `ALTER TABLE items ADD COLUMN space TEXT`},
		{"asset_tier", `ALTER TABLE items ADD COLUMN asset_tier TEXT CHECK (asset_tier IN ('asset','source'))`},
		{"tier_locked", `ALTER TABLE items ADD COLUMN tier_locked INTEGER NOT NULL DEFAULT 0`},
	}
	for _, col := range colAdditions {
		if !columns[col.name] {
			stmts = append(stmts, sqlite.Statement{SQL: col.sql})
		}
	}

	hasLegacyRelIdx, err := sqliteObjectExists(ctx, db, "index", "idx_items_rel_path")
	if err != nil {
		return fmt.Errorf("检查旧路径唯一索引失败: %w", err)
	}
	if hasLegacyRelIdx {
		stmts = append(stmts, sqlite.Statement{SQL: `DROP INDEX idx_items_rel_path`})
	}

	indexes := []struct {
		name string
		sql  string
	}{
		{"idx_mounts_root", `CREATE UNIQUE INDEX idx_mounts_root ON mounts(root_path) WHERE state != 'removed'`},
		{"idx_mounts_legacy", `CREATE UNIQUE INDEX idx_mounts_legacy ON mounts(legacy_library_uid) WHERE legacy_library_uid IS NOT NULL`},
		{"idx_item_relations_to", `CREATE INDEX idx_item_relations_to ON item_relations(to_uid)`},
		{"idx_items_mount_rel_path", `CREATE UNIQUE INDEX idx_items_mount_rel_path ON items(COALESCE(mount_id, 0), rel_path) WHERE rel_path IS NOT NULL AND deleted_at IS NULL`},
		{"idx_items_mount", `CREATE INDEX idx_items_mount ON items(mount_id)`},
		{"idx_items_space", `CREATE INDEX idx_items_space ON items(space)`},
		{"idx_items_tier", `CREATE INDEX idx_items_tier ON items(asset_tier)`},
		{"idx_items_ext", `CREATE INDEX idx_items_ext ON items(ext)`},
	}
	for _, idx := range indexes {
		exists, idxErr := sqliteObjectExists(ctx, db, "index", idx.name)
		if idxErr != nil {
			return fmt.Errorf("检查索引 %s 失败: %w", idx.name, idxErr)
		}
		if !exists {
			stmts = append(stmts, sqlite.Statement{SQL: idx.sql})
		}
	}

	stmts = append(stmts, sqlite.Statement{SQL: "PRAGMA user_version = 4"})
	if _, err := db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("V4 增量迁移失败: %w", err)
	}
	return nil
}

// migrateToV5 执行 V4→V5 幂等增量迁移：为 items 增加 pixel_w/pixel_h 持久化像素尺寸列与活跃列表排序复合索引，
// 消除每次开库/搜索在主线程逐张打开磁盘图片读宽高的 O(N) 磁盘 I/O。
func migrateToV5(ctx context.Context, db *sqlite.DB) error {
	columns, err := TableColumns(ctx, db, "items")
	if err != nil {
		return fmt.Errorf("V5 迁移检查 items 列失败: %w", err)
	}
	stmts := make([]sqlite.Statement, 0, 4)
	if !columns["pixel_w"] {
		stmts = append(stmts, sqlite.Statement{SQL: `ALTER TABLE items ADD COLUMN pixel_w INTEGER NOT NULL DEFAULT 0`})
	}
	if !columns["pixel_h"] {
		stmts = append(stmts, sqlite.Statement{SQL: `ALTER TABLE items ADD COLUMN pixel_h INTEGER NOT NULL DEFAULT 0`})
	}
	hasActiveIdx, err := sqliteObjectExists(ctx, db, "index", "idx_items_active_created")
	if err != nil {
		return fmt.Errorf("检查索引 idx_items_active_created 失败: %w", err)
	}
	if !hasActiveIdx {
		stmts = append(stmts, sqlite.Statement{SQL: `CREATE INDEX idx_items_active_created ON items(deleted_at, created_at DESC, id DESC)`})
	}
	stmts = append(stmts, sqlite.Statement{SQL: "PRAGMA user_version = 5"})
	if _, err := db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("V5 增量迁移失败: %w", err)
	}
	return nil
}

// migrateToV6 执行 V5→V6 幂等增量迁移（018 冻结契约）：单事务建 item_visual / item_triage /
// item_embeddings 三张独立派生表与两个索引，最后置 PRAGMA user_version = 6。
// 全部语句自带 IF NOT EXISTS：上次尝试若已部分落盘（或崩溃在提交前），重入只补缺失对象不报错。
func migrateToV6(ctx context.Context, db *sqlite.DB) error {
	stmts := make([]sqlite.Statement, 0, len(v6MigrationStatements)+1)
	stmts = append(stmts, v6MigrationStatements...)
	stmts = append(stmts, sqlite.Statement{SQL: "PRAGMA user_version = 6"})
	if _, err := db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("V6 增量迁移失败: %w", err)
	}
	return nil
}

const v3BackfillChunkSize = 250

func appendV3BackfillStatements(stmts []sqlite.Statement, libraryUID string, targets []v3BackfillTarget) ([]sqlite.Statement, int, error) {
	planned := 0
	for start := 0; start < len(targets); start += v3BackfillChunkSize {
		end := start + v3BackfillChunkSize
		if end > len(targets) {
			end = len(targets)
		}
		chunk := targets[start:end]

		var sqlBuf strings.Builder
		sqlBuf.WriteString("UPDATE items SET uid = CASE id ")
		caseArgs := make([]any, 0, len(chunk)*2)
		inArgs := make([]any, 0, len(chunk))
		for _, target := range chunk {
			uid := identity.DeterministicULID(libraryUID, target.createdAtMs, fmt.Sprintf("assetry-uid-v3|%d|%d", target.id, target.createdAtMs))
			sqlBuf.WriteString("WHEN ? THEN ? ")
			caseArgs = append(caseArgs, target.id, uid)
			inArgs = append(inArgs, target.id)
			planned++
		}
		sqlBuf.WriteString("END WHERE id IN (")
		for i := range inArgs {
			if i > 0 {
				sqlBuf.WriteByte(',')
			}
			sqlBuf.WriteByte('?')
		}
		sqlBuf.WriteByte(')')

		args := make([]any, 0, len(caseArgs)+len(inArgs))
		args = append(args, caseArgs...)
		args = append(args, inArgs...)
		stmts = append(stmts, sqlite.Statement{SQL: sqlBuf.String(), Args: args})
	}
	return stmts, planned, nil
}

// historicalV1V2SQLStrings 返回 V1 与 V2 的冻结迁移 SQL 列表，供冻结测试校验历史语句未被意外改写。
func historicalV1V2SQLStrings() []string {
	out := make([]string, 0, len(v1MigrationStatements)+1+len(v2MigrationStatements)+1)
	for _, s := range v1MigrationStatements {
		out = append(out, s.SQL)
	}
	out = append(out, "PRAGMA user_version = 1")
	for _, s := range v2MigrationStatements {
		out = append(out, s.SQL)
	}
	out = append(out, "PRAGMA user_version = 2")
	return out
}

// readDatabaseUserVersion 读取 PRAGMA user_version（缺省视为 0）。
func readDatabaseUserVersion(ctx context.Context, db *sqlite.DB) (int, error) {
	rows, err := db.Query(ctx, "PRAGMA user_version")
	if err != nil {
		return 0, err
	}
	if len(rows.Values) > 0 && len(rows.Values[0]) > 0 {
		if v, ok := rows.Values[0][0].(int64); ok {
			return int(v), nil
		}
	}
	return 0, nil
}

// pendingV2Statements 返回当前库真正还缺的 V2 语句：已存在的列与索引直接跳过。
// 这样即便上次迁移在「DDL 已提交、版本号未写入」处崩溃，重开也能补齐而不是报 duplicate column。
func pendingV2Statements(ctx context.Context, db *sqlite.DB) ([]sqlite.Statement, error) {
	columns, err := TableColumns(ctx, db, "items")
	if err != nil {
		return nil, fmt.Errorf("读取 items 表结构失败: %w", err)
	}
	stmts := make([]sqlite.Statement, 0, len(v2MigrationStatements))
	for _, column := range []string{"external_source", "external_id", "external_meta"} {
		if !columns[column] {
			stmts = append(stmts, sqlite.Statement{SQL: fmt.Sprintf("ALTER TABLE items ADD COLUMN %s TEXT", column)})
		}
	}
	exists, err := sqliteObjectExists(ctx, db, "index", "idx_items_external_ref")
	if err != nil {
		return nil, fmt.Errorf("读取索引结构失败: %w", err)
	}
	if !exists {
		stmts = append(stmts, sqlite.Statement{SQL: `CREATE UNIQUE INDEX idx_items_external_ref ON items(external_source, external_id) WHERE external_source IS NOT NULL AND external_id IS NOT NULL AND deleted_at IS NULL`})
	}
	return stmts, nil
}

// TableColumns 返回表当前已存在的列名集合（PRAGMA table_info）。
func TableColumns(ctx context.Context, db *sqlite.DB, table string) (map[string]bool, error) {
	rows, err := db.Query(ctx, fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return nil, err
	}
	index := -1
	for i, column := range rows.Columns {
		if column == "name" {
			index = i
			break
		}
	}
	if index < 0 {
		return nil, fmt.Errorf("PRAGMA table_info(%s) 未返回 name 列", table)
	}
	columns := make(map[string]bool, len(rows.Values))
	for _, row := range rows.Values {
		if index >= len(row) {
			continue
		}
		if name, ok := row[index].(string); ok {
			columns[name] = true
		}
	}
	return columns, nil
}

// sqliteObjectExists 判断 sqlite_master 里是否存在指定类型与名字的对象。
func sqliteObjectExists(ctx context.Context, db *sqlite.DB, kind, name string) (bool, error) {
	rows, err := db.Query(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = ? AND name = ?`, kind, name)
	if err != nil {
		return false, err
	}
	if len(rows.Values) == 0 || len(rows.Values[0]) == 0 {
		return false, nil
	}
	count, ok := rows.Values[0][0].(int64)
	return ok && count > 0, nil
}

// ensurePreMigrationBackup 保证在修改库结构前已有一份可用副本：
// 当日每日备份已成功则直接复用；否则在 .assetry/backups/ 独占生成 <prefix>-<YYYYMMDD-HHMMSS>.db。
// 该命名既不会被 7 份轮转当成每日备份误删，也不会被 LatestBackup 选中。
func ensurePreMigrationBackup(ctx context.Context, db *sqlite.DB, now time.Time, prefix string) error {
	return createPreMigrationBackup(ctx, db, now, prefix, true)
}

// ensureDedicatedPreMigrationBackup 强制生成一份独立的不可轮转迁移前副本（绝不复用当日日备），
// 防止当日打开后已有新写入导致日备不能代表迁移前真实状态。
func ensureDedicatedPreMigrationBackup(ctx context.Context, db *sqlite.DB, now time.Time, prefix string) error {
	return createPreMigrationBackup(ctx, db, now, prefix, false)
}

func createPreMigrationBackup(ctx context.Context, db *sqlite.DB, now time.Time, prefix string, allowReuseDaily bool) error {
	dbPath, err := mainDatabaseFilePath(ctx, db)
	if err != nil {
		return fmt.Errorf("读取主库文件位置失败: %w", err)
	}
	if dbPath == "" {
		// 内存库（健康自检）没有磁盘数据可保护
		return nil
	}
	backupsDir := filepath.Join(filepath.Dir(dbPath), "backups")
	if allowReuseDaily {
		dailyPath := filepath.Join(backupsDir, now.Format("20060102")+".db")
		if info, statErr := os.Stat(dailyPath); statErr == nil {
			if verifyDailyBackupReusable(dailyPath, info) {
				return nil
			}
		} else if !os.IsNotExist(statErr) {
			return fmt.Errorf("检查当日备份失败，已拒绝迁移: %w", statErr)
		}
	}

	if err := os.MkdirAll(backupsDir, 0o755); err != nil {
		return fmt.Errorf("创建迁移前副本目录失败，已拒绝迁移: %w", err)
	}
	// 副本要代表「迁移前」的真实状态：先把 WAL 里已提交的事务归并进主库文件。
	if _, err := db.Query(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		return fmt.Errorf("迁移前检查点失败，无法生成可信的迁移前副本，已拒绝迁移: %w", err)
	}

	dst, err := nextPreMigrationBackupPath(backupsDir, now, prefix)
	if err != nil {
		return err
	}
	tmpPath := dst + ".tmp"
	if err := libfs.StageFileToTemp(dbPath, tmpPath); err != nil {
		return fmt.Errorf("生成迁移前副本失败，已拒绝迁移: %w", err)
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return libfs.RemoveResidual(tmpPath, fmt.Errorf("提交迁移前副本失败，已拒绝迁移: %w", err))
	}
	libfs.SyncDirBestEffort(backupsDir)
	if err := VerifyAndCheckpointStagedDB(dst); err != nil {
		return fmt.Errorf("迁移前副本校验失败，已拒绝迁移（库结构未改动）: %w", err)
	}
	return nil
}

// nextPreMigrationBackupPath 返回一个尚未被占用的迁移前副本路径（同一秒多次尝试时追加序号）。
func nextPreMigrationBackupPath(backupsDir string, now time.Time, prefix string) (string, error) {
	stamp := now.Format("20060102-150405")
	for n := 0; ; n++ {
		name := prefix + "-" + stamp + ".db"
		if n > 0 {
			name = fmt.Sprintf("%s-%s-%d.db", prefix, stamp, n+1)
		}
		candidate := filepath.Join(backupsDir, name)
		if _, err := os.Lstat(candidate); err == nil {
			if n >= 100 {
				return "", fmt.Errorf("生成迁移前副本失败：同一秒内同名副本过多")
			}
			continue
		} else if !os.IsNotExist(err) {
			return "", fmt.Errorf("检查迁移前副本路径失败: %w", err)
		}
		return candidate, nil
	}
}

// verifyDailyBackupReusable 在隔离临时目录重放 WAL 并执行 quick_check，确认当日备份确实完整可用后才允许复用。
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
	if err := libfs.StageFileToTemp(dailyPath, stagedDB); err != nil {
		return false
	}
	if walInfo, err := os.Stat(dailyPath + "-wal"); err == nil && !walInfo.IsDir() && walInfo.Size() > 0 {
		if err := libfs.StageFileToTemp(dailyPath+"-wal", stagedDB+"-wal"); err != nil {
			return false
		}
	}
	return VerifyAndCheckpointStagedDB(stagedDB) == nil
}

// mainDatabaseFilePath 通过 PRAGMA database_list 取主库文件的绝对路径；内存库返回空串。
func mainDatabaseFilePath(ctx context.Context, db *sqlite.DB) (string, error) {
	rows, err := db.Query(ctx, "PRAGMA database_list")
	if err != nil {
		return "", err
	}
	seqIndex, fileIndex := -1, -1
	for i, column := range rows.Columns {
		switch column {
		case "seq":
			seqIndex = i
		case "file":
			fileIndex = i
		}
	}
	if seqIndex < 0 || fileIndex < 0 {
		return "", fmt.Errorf("PRAGMA database_list 未返回 seq/file 列")
	}
	for _, row := range rows.Values {
		if seqIndex >= len(row) || fileIndex >= len(row) {
			continue
		}
		seq, ok := row[seqIndex].(int64)
		if !ok || seq != 0 {
			continue
		}
		file, _ := row[fileIndex].(string)
		return file, nil
	}
	return "", nil
}

// QuickCheck 在指定连接上执行 PRAGMA quick_check，返回 (是否通过, 首条信息)。
func QuickCheck(ctx context.Context, db *sqlite.DB) (bool, string) {
	rows, err := db.Query(ctx, "PRAGMA quick_check")
	if err != nil {
		return false, fmt.Sprintf("完整性检查执行失败: %v", err)
	}
	if len(rows.Values) == 0 || len(rows.Values[0]) == 0 {
		return false, "完整性检查无返回结果"
	}
	msg := fmt.Sprint(rows.Values[0][0])
	return msg == "ok", msg
}

// CheckDatabaseFile 对库文件执行完整性与可打开性检查（不长期占用连接）。
func CheckDatabaseFile(path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	db, err := sqlite.Open(ctx, path, sqlite.OpenOptions{ReadOnly: true, BusyTimeout: 5 * time.Second})
	if err != nil {
		return fmt.Errorf("打开数据库失败: %w", err)
	}
	defer db.Close()
	if ok, msg := QuickCheck(ctx, db); !ok {
		return fmt.Errorf("数据库完整性检查未通过: %s", msg)
	}
	return nil
}

// BuildItemFTSBody 拼接条目全文并按中文单字预分词（供 items_fts 正文使用）。
func BuildItemFTSBody(item model.AssetItem, extraBody string) string {
	parts := []string{
		item.Title,
		strings.Join(item.Tags, " "),
		item.Note,
		item.SourceURL,
		OCRFTSText(item),
	}
	if summary := strings.TrimSpace(item.AISummary); summary != "" {
		parts = append(parts, summary)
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

// OCRFTSText 返回进入 FTS 正文的 OCR 文本：仅 ready 的真实正文。
// failed 的 ocr_error 是诊断信息（含路径、错误码、"超时"等），不属于用户内容，
// 进入索引会让搜「超时」「timeout」误命中没有任何相关文字的图片，故一律不进 FTS。
func OCRFTSText(item model.AssetItem) string {
	if item.OCR.Kind == model.OCRStatusReady {
		return item.OCR.Text
	}
	return ""
}

// TokenizeForFTS 把中文按单字切开、其他词保留原词，用空格连接成 FTS5 友好正文。
func TokenizeForFTS(s string) string {
	var b strings.Builder
	var word strings.Builder
	flushWord := func() {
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
			flushWord()
			if r == '　' { // 全角空格视为分隔
				continue
			}
			if b.Len() > 0 {
				b.WriteByte(' ')
			}
			b.WriteRune(r)
			continue
		}
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			flushWord()
			continue
		}
		word.WriteRune(r)
	}
	flushWord()
	return b.String()
}

// VerifyAndCheckpointStagedDB 在隔离目录打开备份副本，重放 WAL、执行 quick_check 并 checkpoint 成单文件。
func VerifyAndCheckpointStagedDB(stagedDB string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	db, err := sqlite.Open(ctx, stagedDB, sqlite.OpenOptions{BusyTimeout: 5 * time.Second})
	if err != nil {
		return fmt.Errorf("打开备份副本失败: %w", err)
	}
	ok, msg := QuickCheck(ctx, db)
	if !ok {
		_ = db.Close()
		return fmt.Errorf("完整性检查未通过: %s", msg)
	}
	if _, err := db.Query(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		_ = db.Close()
		return fmt.Errorf("归并备份 WAL 失败: %w", err)
	}
	if err := db.Close(); err != nil {
		return fmt.Errorf("关闭备份验证连接失败: %w", err)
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
