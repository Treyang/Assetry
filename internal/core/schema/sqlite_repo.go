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
const DatabaseUserVersion = 3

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

// SelfCheck 无头健康自检：真实加载 mygo/plugins/sqlite，在 :memory: 跑通 V1→V2→V3 迁移并执行 quick_check。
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
// 路径：0 → V1 → V2 → V3、1 → V2 → V3、2 → V3、3 → 不动；高于当前程序支持的版本明确报错，绝不静默放行。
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
	case 1, 2:
	default:
		return fmt.Errorf("不支持的库结构版本: %d（当前程序支持 0、1、2 与 %d）", version, DatabaseUserVersion)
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

// migrateToV3 单事务原子执行 V3 增量迁移：新增 uid 列、按 library_uid 确定性回填历史行、
// 建唯一索引与非空/不可变触发器、写入 meta.library_uid，最后置 PRAGMA user_version = 3。
func migrateToV3(ctx context.Context, db *sqlite.DB, opts MigrateOptions) error {
	libraryUID, err := ReadLibraryUID(ctx, db)
	if err != nil {
		return fmt.Errorf("V3 增量迁移失败: %w", err)
	}
	if libraryUID == "" {
		if normOpt, ok := identity.ParseULID(opts.LibraryUID); ok {
			libraryUID = normOpt
		} else {
			libraryUID = identity.NewULID(time.Now())
		}
	}

	columns, err := tableColumns(ctx, db, "items")
	if err != nil {
		return fmt.Errorf("读取 items 表结构失败: %w", err)
	}

	var stmts []sqlite.Statement
	hasUIDCol := columns["uid"]
	if !hasUIDCol {
		stmts = append(stmts, sqlite.Statement{SQL: `ALTER TABLE items ADD COLUMN uid TEXT`})
	}

	backfillQuery := `SELECT id, created_at FROM items ORDER BY id ASC`
	if hasUIDCol {
		backfillQuery = `SELECT id, created_at FROM items WHERE uid IS NULL OR uid = '' ORDER BY id ASC`
	}
	rows, err := db.Query(ctx, backfillQuery)
	if err != nil {
		return fmt.Errorf("读取待回填历史条目失败: %w", err)
	}
	stmts = appendV3BackfillStatements(stmts, libraryUID, rows.Values)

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

	if _, err := db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("V3 增量迁移失败: %w", err)
	}
	return nil
}

const v3BackfillChunkSize = 250

func appendV3BackfillStatements(stmts []sqlite.Statement, libraryUID string, rows [][]any) []sqlite.Statement {
	for start := 0; start < len(rows); start += v3BackfillChunkSize {
		end := start + v3BackfillChunkSize
		if end > len(rows) {
			end = len(rows)
		}
		chunk := rows[start:end]

		var sqlBuf strings.Builder
		sqlBuf.WriteString("UPDATE items SET uid = CASE id ")
		caseArgs := make([]any, 0, len(chunk)*2)
		inArgs := make([]any, 0, len(chunk))
		for _, row := range chunk {
			if len(row) < 2 {
				continue
			}
			id, ok := row[0].(int64)
			if !ok {
				continue
			}
			createdAt, _ := row[1].(int64)
			uid := identity.DeterministicULID(libraryUID, createdAt, fmt.Sprintf("assetry-uid-v3|%d|%d", id, createdAt))
			sqlBuf.WriteString("WHEN ? THEN ? ")
			caseArgs = append(caseArgs, id, uid)
			inArgs = append(inArgs, id)
		}
		if len(inArgs) == 0 {
			continue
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
	return stmts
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
	columns, err := tableColumns(ctx, db, "items")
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

// tableColumns 返回表当前已存在的列名集合（PRAGMA table_info）。
func tableColumns(ctx context.Context, db *sqlite.DB, table string) (map[string]bool, error) {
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
	dbPath, err := mainDatabaseFilePath(ctx, db)
	if err != nil {
		return fmt.Errorf("读取主库文件位置失败: %w", err)
	}
	if dbPath == "" {
		// 内存库（健康自检）没有磁盘数据可保护
		return nil
	}
	backupsDir := filepath.Join(filepath.Dir(dbPath), "backups")
	dailyPath := filepath.Join(backupsDir, now.Format("20060102")+".db")
	if info, statErr := os.Stat(dailyPath); statErr == nil {
		if !info.IsDir() && info.Size() > 0 {
			return nil
		}
	} else if !os.IsNotExist(statErr) {
		return fmt.Errorf("检查当日备份失败，已拒绝迁移: %w", statErr)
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
