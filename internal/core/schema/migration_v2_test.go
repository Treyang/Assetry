package schema

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"assetry/internal/core/identity"
	"assetry/internal/core/libfs"
	"github.com/egoist/mygo/plugins/sqlite"
)

// v1SampleRow 描述放入真实 V1 临时库的样本行（≤5 条，覆盖链接/笔记/图片三种类型）。
type v1SampleRow struct {
	kind string
	name string
	url  string
	body string
	note string
}

func v1SampleRows() []v1SampleRow {
	return []v1SampleRow{
		{kind: "link", name: "Local-First Software", url: "https://www.inkandswitch.com/local-first/", note: "离线优先设计原则"},
		{kind: "note", name: "晨会纪要", body: "今天把桥接服务的边界理清", note: "晨会纪要"},
		{kind: "image", name: "架构草图", note: "白板拍下来的架构图"},
		{kind: "link", name: "SQLite FTS5", url: "https://sqlite.org/fts5.html", note: "全文检索文档"},
		{kind: "note", name: "引用片段", body: "数据为王：绝不编造来源", note: "引用片段"},
	}
}

// newV1SampleDatabase 在真实临时目录里建一个 V1 库（user_version=1），写入样本行并返回库路径。
// 库放在 <root>/.assetry/assetry.sqlite，与生产库布局一致，便于断言迁移前副本的落点。
func newV1SampleDatabase(t *testing.T, root string) string {
	t.Helper()
	metaDir := filepath.Join(root, libfs.MetaDirName)
	if err := os.MkdirAll(metaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(metaDir, "assetry.sqlite")
	ctx := context.Background()
	db, err := sqlite.Open(ctx, dbPath, sqlite.OpenOptions{BusyTimeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("打开临时 V1 库失败: %v", err)
	}
	if _, err := db.Transaction(ctx, v1MigrationStatements); err != nil {
		t.Fatalf("写入 V1 建表语句失败: %v", err)
	}
	if _, err := db.Execute(ctx, "PRAGMA user_version = 1"); err != nil {
		t.Fatalf("写入 V1 版本号失败: %v", err)
	}
	now := time.Now().UnixMilli()
	for i, row := range v1SampleRows() {
		if _, err := db.Execute(ctx,
			`INSERT INTO items (kind, name, url, body, note, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			row.kind, row.name, NullableString(row.url), NullableString(row.body), NullableString(row.note), now+int64(i), now+int64(i),
		); err != nil {
			t.Fatalf("写入 V1 样本行失败: %v", err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("关闭 V1 样本库失败: %v", err)
	}
	return dbPath
}

func openMigrationDB(t *testing.T, dbPath string) *sqlite.DB {
	t.Helper()
	db, err := sqlite.Open(context.Background(), dbPath, sqlite.OpenOptions{BusyTimeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("打开库失败: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// readItemsLegacyColumns 读取迁移前后必须逐列一致的历史列。
func readItemsLegacyColumns(t *testing.T, db *sqlite.DB) [][]any {
	t.Helper()
	rows, err := db.Query(context.Background(),
		`SELECT id, kind, name, url, body, note, created_at, updated_at FROM items ORDER BY id`)
	if err != nil {
		t.Fatalf("读取 items 历史列失败: %v", err)
	}
	return rows.Values
}

func readUserVersion(t *testing.T, db *sqlite.DB) int {
	t.Helper()
	version, err := readDatabaseUserVersion(context.Background(), db)
	if err != nil {
		t.Fatalf("读取 user_version 失败: %v", err)
	}
	return version
}

// TestMigrateV1ToV2KeepsDataAndBackup 验证真实 V1 库迁移到 V2 后：
// 历史列逐列不变、新列为 NULL、版本号为 2、唯一索引存在、迁移前副本存在且仍是 V1 状态。
func TestMigrateV1ToV2KeepsDataAndBackup(t *testing.T) {
	root := t.TempDir()
	dbPath := newV1SampleDatabase(t, root)

	db := openMigrationDB(t, dbPath)
	before := readItemsLegacyColumns(t, db)
	if len(before) != len(v1SampleRows()) {
		t.Fatalf("V1 样本行数不符: %d", len(before))
	}
	if err := MigrateDatabase(context.Background(), db, MigrateOptions{}); err != nil {
		t.Fatalf("V1→V3 迁移失败: %v", err)
	}

	after := readItemsLegacyColumns(t, db)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("迁移改动了历史列数据:\nbefore=%v\nafter=%v", before, after)
	}

	if got := readUserVersion(t, db); got != DatabaseUserVersion {
		t.Fatalf("迁移后 user_version 应为 %d，实际 %d", DatabaseUserVersion, got)
	}

	columns, err := tableColumns(context.Background(), db, "items")
	if err != nil {
		t.Fatal(err)
	}
	for _, column := range []string{"external_source", "external_id", "external_meta"} {
		if !columns[column] {
			t.Fatalf("V2 迁移缺少列 %s", column)
		}
	}
	if exists, err := sqliteObjectExists(context.Background(), db, "index", "idx_items_external_ref"); err != nil {
		t.Fatal(err)
	} else if !exists {
		t.Fatal("V2 迁移缺少唯一索引 idx_items_external_ref")
	}

	// 新列对历史行必须是 NULL（不是空串占位）
	rows, err := db.Query(context.Background(), `SELECT external_source, external_id, external_meta FROM items ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	for i, row := range rows.Values {
		for j, value := range row {
			if value != nil {
				t.Fatalf("第 %d 行第 %d 个新列应为 NULL，实际 %#v", i+1, j+1, value)
			}
		}
	}

	// 迁移前副本：必须存在、命名正确，且内容仍是迁移前的 V1 状态
	backupsDir := filepath.Join(root, libfs.MetaDirName, "backups")
	entries, err := os.ReadDir(backupsDir)
	if err != nil {
		t.Fatalf("读取备份目录失败: %v", err)
	}
	var preV2 []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "pre-v2-") && strings.HasSuffix(entry.Name(), ".db") {
			preV2 = append(preV2, entry.Name())
		}
	}
	if len(preV2) != 1 {
		t.Fatalf("应生成 1 份迁移前副本，实际 %d 份: %v", len(preV2), preV2)
	}
	if _, err := time.Parse("20060102-150405", strings.TrimSuffix(strings.TrimPrefix(preV2[0], "pre-v2-"), ".db")); err != nil {
		t.Fatalf("迁移前副本命名不符合 pre-v2-<YYYYMMDD-HHMMSS>.db: %s", preV2[0])
	}
	backupDB := openMigrationDB(t, filepath.Join(backupsDir, preV2[0]))
	if got := readUserVersion(t, backupDB); got != 1 {
		t.Fatalf("迁移前副本应为 V1 状态，实际 user_version=%d", got)
	}
	if rows := readItemsLegacyColumns(t, backupDB); !reflect.DeepEqual(before, rows) {
		t.Fatalf("迁移前副本内容与迁移前不一致:\nbefore=%v\nbackup=%v", before, rows)
	}
}

// TestMigrateReopenIdempotent 验证迁移后重开再迁移不重复动表、不丢数据。
func TestMigrateReopenIdempotent(t *testing.T) {
	root := t.TempDir()
	dbPath := newV1SampleDatabase(t, root)

	db := openMigrationDB(t, dbPath)
	if err := MigrateDatabase(context.Background(), db, MigrateOptions{}); err != nil {
		t.Fatalf("首次迁移失败: %v", err)
	}
	first := readItemsLegacyColumns(t, db)
	firstBackups := countPreV2Backups(t, root)

	// 重开（模拟应用重启）后再跑一次迁移
	reopened := openMigrationDB(t, dbPath)
	if err := MigrateDatabase(context.Background(), reopened, MigrateOptions{}); err != nil {
		t.Fatalf("重开后迁移应幂等: %v", err)
	}
	if got := readUserVersion(t, reopened); got != DatabaseUserVersion {
		t.Fatalf("重开后 user_version 应为 %d，实际 %d", DatabaseUserVersion, got)
	}
	if again := readItemsLegacyColumns(t, reopened); !reflect.DeepEqual(first, again) {
		t.Fatalf("重开迁移后数据变化:\nfirst=%v\nagain=%v", first, again)
	}
	if got := countPreV2Backups(t, root); got != firstBackups {
		t.Fatalf("重开迁移不应再生成迁移前副本: before=%d after=%d", firstBackups, got)
	}
}

func countPreV2Backups(t *testing.T, root string) int {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(root, libfs.MetaDirName, "backups"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	count := 0
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "pre-v2-") {
			count++
		}
	}
	return count
}

// TestMigrateCrashStateResumes 验证「DDL 已提交但版本号未写入」的崩溃中间态可继续迁移：
// 已有的列与索引被跳过，缺的补齐，最终版本号为 2，历史数据不变。
func TestMigrateCrashStateResumes(t *testing.T) {
	cases := []struct {
		name    string
		partial []string
	}{
		{name: "三列已加索引未建", partial: []string{
			"ALTER TABLE items ADD COLUMN external_source TEXT",
			"ALTER TABLE items ADD COLUMN external_id TEXT",
			"ALTER TABLE items ADD COLUMN external_meta TEXT",
		}},
		{name: "只加了一列", partial: []string{
			"ALTER TABLE items ADD COLUMN external_source TEXT",
		}},
		{name: "列与索引都已存在", partial: []string{
			"ALTER TABLE items ADD COLUMN external_source TEXT",
			"ALTER TABLE items ADD COLUMN external_id TEXT",
			"ALTER TABLE items ADD COLUMN external_meta TEXT",
			"CREATE UNIQUE INDEX idx_items_external_ref ON items(external_source, external_id) WHERE external_source IS NOT NULL AND external_id IS NOT NULL AND deleted_at IS NULL",
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dbPath := newV1SampleDatabase(t, root)
			db := openMigrationDB(t, dbPath)
			before := readItemsLegacyColumns(t, db)

			for _, sql := range tc.partial {
				if _, err := db.Execute(context.Background(), sql); err != nil {
					t.Fatalf("构造崩溃中间态失败: %v", err)
				}
			}
			if got := readUserVersion(t, db); got != 1 {
				t.Fatalf("崩溃中间态的 user_version 应仍为 1，实际 %d", got)
			}

			if err := MigrateDatabase(context.Background(), db, MigrateOptions{}); err != nil {
				t.Fatalf("崩溃中间态迁移失败: %v", err)
			}
			if got := readUserVersion(t, db); got != DatabaseUserVersion {
				t.Fatalf("补跑后 user_version 应为 %d，实际 %d", DatabaseUserVersion, got)
			}
			columns, err := tableColumns(context.Background(), db, "items")
			if err != nil {
				t.Fatal(err)
			}
			for _, column := range []string{"external_source", "external_id", "external_meta"} {
				if !columns[column] {
					t.Fatalf("补跑后仍缺列 %s", column)
				}
			}
			if exists, err := sqliteObjectExists(context.Background(), db, "index", "idx_items_external_ref"); err != nil {
				t.Fatal(err)
			} else if !exists {
				t.Fatal("补跑后仍缺唯一索引")
			}
			if after := readItemsLegacyColumns(t, db); !reflect.DeepEqual(before, after) {
				t.Fatalf("崩溃中间态补跑改动了历史数据:\nbefore=%v\nafter=%v", before, after)
			}
		})
	}
}

// TestMigrateFutureVersionRejected 验证版本高于程序支持范围时明确报错且不动库。
func TestMigrateFutureVersionRejected(t *testing.T) {
	root := t.TempDir()
	dbPath := newV1SampleDatabase(t, root)
	db := openMigrationDB(t, dbPath)
	futureVer := DatabaseUserVersion + 1
	if _, err := db.Execute(context.Background(), fmt.Sprintf("PRAGMA user_version = %d", futureVer)); err != nil {
		t.Fatal(err)
	}
	err := MigrateDatabase(context.Background(), db, MigrateOptions{})
	if err == nil {
		t.Fatal("未来版本库必须拒绝迁移")
	}
	if !strings.Contains(err.Error(), "高于当前程序支持") {
		t.Fatalf("错误信息未说明版本过高: %v", err)
	}
	if got := readUserVersion(t, db); got != futureVer {
		t.Fatalf("拒绝迁移时不得改写版本号，实际 %d", got)
	}
	columns, cErr := tableColumns(context.Background(), db, "items")
	if cErr != nil {
		t.Fatal(cErr)
	}
	if columns["external_source"] {
		t.Fatal("拒绝迁移时不得改动表结构")
	}
}

// TestMigrateReusesDailyBackup 验证当日每日备份已成功时不再额外生成迁移前副本。
func TestMigrateReusesDailyBackup(t *testing.T) {
	root := t.TempDir()
	dbPath := newV1SampleDatabase(t, root)
	backupsDir := filepath.Join(root, libfs.MetaDirName, "backups")
	if err := os.MkdirAll(backupsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	daily := filepath.Join(backupsDir, time.Now().Format("20060102")+".db")
	data, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(daily, data, 0o644); err != nil {
		t.Fatal(err)
	}

	db := openMigrationDB(t, dbPath)
	if err := MigrateDatabase(context.Background(), db, MigrateOptions{}); err != nil {
		t.Fatalf("复用当日备份时迁移失败: %v", err)
	}
	if got := readUserVersion(t, db); got != DatabaseUserVersion {
		t.Fatalf("迁移后 user_version 应为 %d，实际 %d", DatabaseUserVersion, got)
	}
	if got := countPreV2Backups(t, root); got != 0 {
		t.Fatalf("当日备份已存在时不应再生成迁移前副本，实际 %d 份", got)
	}
}

// TestMigrateRefusesWithoutBackup 验证备份做不成时拒绝迁移、绝不在无备份时改表。
func TestMigrateRefusesWithoutBackup(t *testing.T) {
	root := t.TempDir()
	dbPath := newV1SampleDatabase(t, root)
	// 用同名文件占住 backups 目录：建目录与写副本都会失败
	backupsDir := filepath.Join(root, libfs.MetaDirName, "backups")
	if err := os.WriteFile(backupsDir, []byte("not-a-dir"), 0o644); err != nil {
		t.Fatal(err)
	}

	db := openMigrationDB(t, dbPath)
	err := MigrateDatabase(context.Background(), db, MigrateOptions{})
	if err == nil {
		t.Fatal("备份不可用时必须拒绝迁移")
	}
	if !strings.Contains(err.Error(), "拒绝迁移") {
		t.Fatalf("错误信息未说明拒绝迁移: %v", err)
	}
	if got := readUserVersion(t, db); got != 1 {
		t.Fatalf("拒绝迁移时版本号不应变化，实际 %d", got)
	}
	columns, cErr := tableColumns(context.Background(), db, "items")
	if cErr != nil {
		t.Fatal(cErr)
	}
	if columns["external_source"] {
		t.Fatal("备份失败时绝不能改表")
	}
}

// TestMigrateFreshDatabaseToV2 验证全新库按 0 → V1 → V2 → V3 一次到位。
func TestMigrateFreshDatabaseToV2(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "fresh.sqlite")
	db := openMigrationDB(t, dbPath)
	if err := MigrateDatabase(context.Background(), db, MigrateOptions{}); err != nil {
		t.Fatalf("全新库迁移失败: %v", err)
	}
	if got := readUserVersion(t, db); got != DatabaseUserVersion {
		t.Fatalf("全新库 user_version 应为 %d，实际 %d", DatabaseUserVersion, got)
	}
	columns, err := tableColumns(context.Background(), db, "items")
	if err != nil {
		t.Fatal(err)
	}
	if !columns["external_meta"] || !columns["uid"] {
		t.Fatal("全新库缺少 V2/V3 列")
	}
	// 全新库没有历史数据可保护，不应凭空生成迁移前副本
	if _, err := os.Stat(filepath.Join(filepath.Dir(dbPath), "backups")); !os.IsNotExist(err) {
		t.Fatalf("全新库不应生成备份目录: %v", err)
	}
}

// TestUniqueExternalRefAllowsReinsertAfterSoftDelete 验证唯一索引语义：
// 同一 (source,id) 未删除时重复插入失败，软删除后可再次插入。
func TestUniqueExternalRefAllowsReinsertAfterSoftDelete(t *testing.T) {
	root := t.TempDir()
	dbPath := newV1SampleDatabase(t, root)
	db := openMigrationDB(t, dbPath)
	ctx := context.Background()
	if err := MigrateDatabase(ctx, db, MigrateOptions{}); err != nil {
		t.Fatal(err)
	}

	insert := func() error {
		_, err := db.Execute(ctx,
			`INSERT INTO items (kind, name, external_source, external_id, created_at, updated_at, uid) VALUES ('note', ?, 'x_bookmark', '123#0', 1, 1, ?)`,
			"推文卡片", identity.NewULID(time.Now()))
		return err
	}
	if err := insert(); err != nil {
		t.Fatalf("首次插入外部条目失败: %v", err)
	}
	if err := insert(); err == nil {
		t.Fatal("同一 (source,id) 未删除时重复插入必须失败")
	} else if !isConstraintError(err) {
		t.Fatalf("重复插入应报唯一约束错误，实际: %v", err)
	}

	if _, err := db.Execute(ctx, `UPDATE items SET deleted_at = 1 WHERE external_source = 'x_bookmark' AND external_id = '123#0'`); err != nil {
		t.Fatal(err)
	}
	if err := insert(); err != nil {
		t.Fatalf("软删除后应允许再次插入: %v", err)
	}
}

// isConstraintError 判断错误是否为 SQLite 约束冲突（主结果码 19 = SQLITE_CONSTRAINT）。
func isConstraintError(err error) bool {
	var sqliteErr *sqlite.Error
	if !errors.As(err, &sqliteErr) {
		return false
	}
	return sqliteErr.Code == 19
}
