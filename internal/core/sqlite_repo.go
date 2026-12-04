package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
)

var sqliteMagicHeader = []byte("SQLite format 3\x00")

// preflightExistingSQLiteHeader 在调用 sqlite.Open 前预检已有主库文件头（100 字节），
// 防止损坏成非 WAL 头或截断文件时 sqlite3_open/close 自动误删旁边的 -wal 故障现场。
func preflightExistingSQLiteHeader(dbPath string) error {
	f, err := os.Open(dbPath)
	if err != nil {
		return err
	}
	defer f.Close()

	var hdr [100]byte
	n, err := io.ReadFull(f, hdr[:])
	if err != nil || n < 100 || !bytes.Equal(hdr[:16], sqliteMagicHeader) {
		return &corruptError{detail: "数据库文件头已损坏或不是有效的 SQLite 3 文件"}
	}
	if walInfo, walErr := os.Stat(dbPath + "-wal"); walErr == nil && !walInfo.IsDir() && walInfo.Size() > 0 {
		if hdr[18] != 2 || hdr[19] != 2 {
			return &corruptError{detail: "数据库文件头日志模式与现有 WAL 文件不匹配"}
		}
	}
	return nil
}

// DatabaseUserVersion 当前库结构版本；历史迁移脚本一旦落盘严禁修改。
const DatabaseUserVersion = 2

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

// SelfCheck 无头健康自检：真实加载 mygo/plugins/sqlite，在 :memory: 跑通 V1→V2 迁移并执行 quick_check。
func SelfCheck() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db, err := sqlite.Open(ctx, ":memory:", sqlite.OpenOptions{BusyTimeout: 5 * time.Second})
	if err != nil {
		return fmt.Errorf("加载 SQLite 原生库失败: %w", err)
	}
	defer db.Close()

	if err := applyConnectionPragmas(ctx, db); err != nil {
		return err
	}
	if err := MigrateDatabase(ctx, db); err != nil {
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

// applyConnectionPragmas 在可写连接上统一设置 WAL、同步与外键约束。
func applyConnectionPragmas(ctx context.Context, db *sqlite.DB) error {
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
// 路径只有三条：0 → V1 → V2、1 → V2、2 → 不动；高于当前程序支持的版本明确报错，绝不静默放行。
func MigrateDatabase(ctx context.Context, db *sqlite.DB) error {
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

	switch version {
	case 0:
		// 迁移整体放一个事务，保证 V1 建表原子性
		if _, err := db.Transaction(ctx, v1MigrationStatements); err != nil {
			return fmt.Errorf("V1 建表迁移失败: %w", err)
		}
		if _, err := db.Execute(ctx, "PRAGMA user_version = 1"); err != nil {
			return fmt.Errorf("写入 V1 库结构版本失败: %w", err)
		}
	case 1:
		// 已有 V1 数据：必须先拿到迁移前副本，拿不到就拒绝改表
		if err := ensurePreV2Backup(ctx, db, time.Now()); err != nil {
			return err
		}
	default:
		return fmt.Errorf("不支持的库结构版本: %d（当前程序支持 0、1 与 %d）", version, DatabaseUserVersion)
	}

	// V2：DDL 与版本号写入放在同一个事务里。若历史尝试留下了部分列（DDL 已提交、版本号未写入），
	// 先查 PRAGMA table_info / sqlite_master 跳过已有对象，绝不在 duplicate column 上卡死。
	stmts, err := pendingV2Statements(ctx, db)
	if err != nil {
		return err
	}
	stmts = append(stmts, sqlite.Statement{SQL: fmt.Sprintf("PRAGMA user_version = %d", DatabaseUserVersion)})
	if _, err := db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("V2 增量迁移失败: %w", err)
	}
	return nil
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

// ensurePreV2Backup 保证在修改 V1 库结构前已有一份可用副本：
// 当日每日备份已成功则直接复用；否则在 .assetry/backups/ 独占生成 pre-v2-<YYYYMMDD-HHMMSS>.db。
// 该命名既不会被 7 份轮转当成每日备份误删，也不会被 LatestBackup 选中。
func ensurePreV2Backup(ctx context.Context, db *sqlite.DB, now time.Time) error {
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

	dst, err := nextPreV2BackupPath(backupsDir, now)
	if err != nil {
		return err
	}
	tmpPath := dst + ".tmp"
	if err := stageFileToTemp(dbPath, tmpPath); err != nil {
		return fmt.Errorf("生成迁移前副本失败，已拒绝迁移: %w", err)
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return removeResidual(tmpPath, fmt.Errorf("提交迁移前副本失败，已拒绝迁移: %w", err))
	}
	syncDirBestEffort(backupsDir)
	if err := verifyAndCheckpointStagedDB(dst); err != nil {
		return fmt.Errorf("迁移前副本校验失败，已拒绝迁移（库结构未改动）: %w", err)
	}
	return nil
}

// nextPreV2BackupPath 返回一个尚未被占用的 pre-v2 副本路径（同一秒多次尝试时追加序号）。
func nextPreV2BackupPath(backupsDir string, now time.Time) (string, error) {
	stamp := now.Format("20060102-150405")
	for n := 0; ; n++ {
		name := "pre-v2-" + stamp + ".db"
		if n > 0 {
			name = fmt.Sprintf("pre-v2-%s-%d.db", stamp, n+1)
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

// quickCheck 在指定连接上执行 PRAGMA quick_check，返回 (是否通过, 首条信息)。
func quickCheck(ctx context.Context, db *sqlite.DB) (bool, string) {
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
	if ok, msg := quickCheck(ctx, db); !ok {
		return fmt.Errorf("数据库完整性检查未通过: %s", msg)
	}
	return nil
}

// buildItemFTSBody 拼接条目全文并按中文单字预分词（供 items_fts 正文使用）。
func buildItemFTSBody(item AssetItem, extraBody string) string {
	parts := []string{
		item.Title,
		strings.Join(item.Tags, " "),
		item.Note,
		item.SourceURL,
		ocrFTSText(item),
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
	return tokenizeForFTS(strings.Join(parts, "\n"))
}

// ocrFTSText 返回进入 FTS 正文的 OCR 文本：仅 ready 的真实正文。
// failed 的 ocr_error 是诊断信息（含路径、错误码、"超时"等），不属于用户内容，
// 进入索引会让搜「超时」「timeout」误命中没有任何相关文字的图片，故一律不进 FTS。
func ocrFTSText(item AssetItem) string {
	if item.OCR.Kind == OCRStatusReady {
		return item.OCR.Text
	}
	return ""
}

// tokenizeForFTS 把中文按单字切开、其他词保留原词，用空格连接成 FTS5 友好正文。
func tokenizeForFTS(s string) string {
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
		if isCJKRune(r) {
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

// isCJKRune 判断是否为中日韩统一表意文字或全角符号区段（字符级切分范围）。
func isCJKRune(r rune) bool {
	switch {
	case r >= 0x2E80 && r <= 0x2FDF: // CJK 部首补充 / 康熙部首
		return true
	case r >= 0x3000 && r <= 0x303F: // CJK 标点
		return true
	case r >= 0x3040 && r <= 0x30FF: // 日文假名
		return true
	case r >= 0x3400 && r <= 0x4DBF: // CJK 扩展 A
		return true
	case r >= 0x4E00 && r <= 0x9FFF: // CJK 基本区
		return true
	case r >= 0xF900 && r <= 0xFAFF: // CJK 兼容表意
		return true
	case r >= 0xFF00 && r <= 0xFFEF: // 全角形式
		return true
	default:
		return false
	}
}

// itemTagIDs 生成条目标签的排序去重列表（大小写不敏感语义由 tags 表 COLLATE NOCASE 保证）。
func itemTagIDs(stmts []sqlite.Statement, item AssetItem) []sqlite.Statement {
	tags := append([]string(nil), item.Tags...)
	sort.Strings(tags)
	for _, tag := range tags {
		stmts = append(stmts, sqlite.Statement{
			SQL:  `INSERT OR IGNORE INTO tags(name) VALUES (?)`,
			Args: []any{tag},
		})
	}
	for _, tag := range tags {
		stmts = append(stmts, sqlite.Statement{
			SQL: `INSERT OR IGNORE INTO item_tags(item_id, tag_id)
SELECT ?, (SELECT id FROM tags WHERE name = ?)`,
			Args: []any{itemDBID(item), tag},
		})
	}
	return stmts
}

// itemDBID 从条目 ID 解析数字主键；无法解析返回 -1（内部使用前必须已落库）。
func itemDBID(item AssetItem) int64 {
	var id int64
	if _, err := fmt.Sscanf(item.ID, "a-%d", &id); err != nil {
		return -1
	}
	return id
}

// externalMetaFacts 是 external_meta 里与媒体口径、X 帖子内容、视频封面、AI 标题相关的字段子集
// （V2 列，零结构变更）。
type externalMetaFacts struct {
	MediaIndex   *int                     `json:"media_index"`
	MediaType    string                   `json:"media_type"`
	MediaItems   []json.RawMessage        `json:"media_items"`
	AuthorName   string                   `json:"author_name"`
	AuthorHandle string                   `json:"author_handle"`
	Text         string                   `json:"text"`
	CreatedAt    string                   `json:"created_at"`
	AltText      string                   `json:"alt_text"`
	QuotedTweet  *externalQuotedMetaFacts `json:"quoted_tweet"`
	// PosterURL 是视频帖 / 动图帖的轻封面图地址；旧版扩展也可能只把它放在 media_items[0]。
	PosterURL string `json:"poster_url"`
	// 以下字段承载「手改标题锁定」、AI 标题与概要及规则产出（零迁移，全部落在已有 JSON 列里）。
	TitleLocked   bool                            `json:"title_locked"`
	AITitleStatus string                          `json:"ai_title_status"`
	AITitleModel  string                          `json:"ai_title_model"`
	AITitleError  string                          `json:"ai_title_error"`
	AISummary     string                          `json:"ai_summary"`
	AIOutputs     map[string]externalAIOutputFact `json:"ai_outputs"`
}

// externalAIOutputFact 是 external_meta.ai_outputs[rule_id] 的字段子集。
type externalAIOutputFact struct {
	RuleName  string `json:"rule_name"`
	Text      string `json:"text"`
	Model     string `json:"model"`
	Format    string `json:"format"`
	UpdatedAt string `json:"updated_at"`
}

// externalMediaPoster 是 media_items 里单条媒体的封面字段子集。
type externalMediaPoster struct {
	PosterURL string `json:"poster_url"`
}

// externalQuotedMetaFacts 是 external_meta.quoted_tweet 的字段子集。
type externalQuotedMetaFacts struct {
	AuthorName   string `json:"author_name"`
	AuthorHandle string `json:"author_handle"`
	Text         string `json:"text"`
	URL          string `json:"url"`
}

// externalContentFacts 从 external_meta 解析 X 帖子结构化内容只读事实；JSON 异常或空时安全返回零值，
// 不影响条目可用性。
func externalContentFacts(metaJSON string) externalMetaFacts {
	trimmed := strings.TrimSpace(metaJSON)
	if trimmed == "" {
		return externalMetaFacts{}
	}
	var facts externalMetaFacts
	if err := json.Unmarshal([]byte(trimmed), &facts); err != nil {
		return externalMetaFacts{}
	}
	return facts
}

// attachExternalMetaFacts 把 externalMetaFacts 解析出的字段回填到 AssetItem 的只读事实列。
func attachExternalMetaFacts(item *AssetItem, metaJSON string) {
	facts := externalContentFacts(metaJSON)
	item.ExternalAuthorName = facts.AuthorName
	item.ExternalAuthorHandle = facts.AuthorHandle
	item.ExternalPostText = facts.Text
	item.ExternalPublishedAt = facts.CreatedAt
	item.ExternalAltText = facts.AltText
	item.ExternalPosterURL = externalPosterURL(facts)
	item.TitleLocked = facts.TitleLocked
	item.AITitleStatus = strings.TrimSpace(facts.AITitleStatus)
	item.AITitleModel = strings.TrimSpace(facts.AITitleModel)
	item.AITitleError = strings.TrimSpace(facts.AITitleError)
	item.AISummary = strings.TrimSpace(facts.AISummary)
	if len(facts.AIOutputs) > 0 {
		records := make([]AIRuleOutputRecord, 0, len(facts.AIOutputs))
		for ruleID, entry := range facts.AIOutputs {
			text := strings.TrimSpace(entry.Text)
			if text == "" {
				continue
			}
			name := strings.TrimSpace(entry.RuleName)
			if name == "" {
				name = ruleID
			}
			records = append(records, AIRuleOutputRecord{
				RuleID:    strings.TrimSpace(ruleID),
				RuleName:  name,
				Text:      text,
				Model:     strings.TrimSpace(entry.Model),
				Format:    strings.TrimSpace(entry.Format),
				UpdatedAt: strings.TrimSpace(entry.UpdatedAt),
			})
		}
		sort.Slice(records, func(i, j int) bool {
			if records[i].UpdatedAt != records[j].UpdatedAt {
				return records[i].UpdatedAt > records[j].UpdatedAt
			}
			return records[i].RuleID < records[j].RuleID
		})
		item.AIOutputs = records
	} else {
		item.AIOutputs = nil
	}
	if facts.QuotedTweet == nil {
		return
	}
	quotedAuthor := strings.TrimSpace(facts.QuotedTweet.AuthorName)
	if quotedAuthor == "" {
		quotedAuthor = strings.TrimSpace(facts.QuotedTweet.AuthorHandle)
	}
	item.ExternalQuotedAuthor = quotedAuthor
	item.ExternalQuotedText = facts.QuotedTweet.Text
	item.ExternalQuotedURL = facts.QuotedTweet.URL
}

// externalPosterURL 取视频帖 / 动图帖的轻封面图地址：优先顶层 poster_url，
// 缺失时回退 media_items 里首个带 poster_url 的媒体。
func externalPosterURL(facts externalMetaFacts) string {
	if poster := strings.TrimSpace(facts.PosterURL); poster != "" {
		return poster
	}
	for _, raw := range facts.MediaItems {
		var one externalMediaPoster
		if err := json.Unmarshal(raw, &one); err != nil {
			continue
		}
		if poster := strings.TrimSpace(one.PosterURL); poster != "" {
			return poster
		}
	}
	return ""
}

// firstMediaPosterURL 从同步请求的媒体明细里取首个非空封面地址（视频帖 / 动图帖入库时判断是否需要排队拉封面）。
func firstMediaPosterURL(items []ExternalMediaItem) string {
	for _, item := range items {
		if poster := strings.TrimSpace(item.PosterURL); poster != "" {
			return poster
		}
	}
	return ""
}

// externalMediaFacts 从 external_id 与 external_meta 解析组卡需要的媒体事实：
// MediaIndex（未指定时为 -1）与是否含视频 / 动图媒体（media_type 或 media_items）。
func externalMediaFacts(externalID, metaJSON string) (int, bool) {
	mediaIndex := parseExternalMediaIndex(externalID)
	trimmed := strings.TrimSpace(metaJSON)
	if trimmed == "" {
		return mediaIndex, false
	}
	var facts externalMetaFacts
	if err := json.Unmarshal([]byte(trimmed), &facts); err != nil {
		// external_meta 坏掉不影响条目可用性：只退化成「无序号、无视频信息」
		return mediaIndex, false
	}
	if mediaIndex < 0 && facts.MediaIndex != nil && *facts.MediaIndex >= 0 {
		mediaIndex = *facts.MediaIndex
	}
	mediaType := strings.ToLower(strings.TrimSpace(facts.MediaType))
	hasVideo := mediaType == "video" || mediaType == "animated_gif" || len(facts.MediaItems) > 0
	return mediaIndex, hasVideo
}

// parseExternalMediaIndex 从 <tid>#<n> 形式的 external_id 解析媒体序号；无法解析返回 -1。
func parseExternalMediaIndex(externalID string) int {
	cut := strings.LastIndex(externalID, "#")
	if cut < 0 || cut == len(externalID)-1 {
		return -1
	}
	index, err := strconv.Atoi(externalID[cut+1:])
	if err != nil || index < 0 {
		return -1
	}
	return index
}

// attachExternalFacts 批量回填 external_id 与 external_meta 派生的事实字段
// （ExternalID / MediaIndex / HasExternalVideo）：条目加载后调用，保证内存模型与落库一致。
// 不改表结构与迁移版本：这两列从 V2 起就已存在，这里只读；未带外部序号的条目 MediaIndex = -1。
func (d *dbStore) attachExternalFacts(ctx context.Context, items []AssetItem) error {
	for i := range items {
		items[i].MediaIndex = -1
	}
	if len(items) == 0 {
		return nil
	}
	index := make(map[int64]int, len(items))
	for i := range items {
		if id := itemDBID(items[i]); id > 0 {
			index[id] = i
		}
	}
	if len(index) == 0 {
		return nil
	}
	rows, err := d.db.Query(ctx, `SELECT id, COALESCE(external_id, ''), COALESCE(external_meta, '') FROM items
WHERE external_id IS NOT NULL OR external_meta IS NOT NULL`)
	if err != nil {
		return fmt.Errorf("读取外部条目标识失败: %w", err)
	}
	for _, row := range rows.Values {
		if len(row) < 3 {
			continue
		}
		dbID, ok := row[0].(int64)
		if !ok {
			continue
		}
		target, ok := index[dbID]
		if !ok {
			continue
		}
		externalID, _ := row[1].(string)
		metaJSON, _ := row[2].(string)
		items[target].ExternalID = externalID
		items[target].MediaIndex, items[target].HasExternalVideo = externalMediaFacts(externalID, metaJSON)
		attachExternalMetaFacts(&items[target], metaJSON)
	}
	return nil
}

// dbItemID 用数字主键生成条目 ID。
func dbItemID(id int64) string {
	return fmt.Sprintf("a-%d", id)
}
