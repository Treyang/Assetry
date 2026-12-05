package schema

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"assetry/internal/core/identity"
	"assetry/internal/core/libfs"
	"github.com/egoist/mygo/plugins/sqlite"
)

// newV2SampleDatabase 在真实目录构造一个 user_version=2 的 V2 库，包含 3 条普通记录与 1 条软删除记录。
func newV2SampleDatabase(t *testing.T, root string) string {
	t.Helper()
	loc := libfs.NewLibraryLocation(root)
	if err := libfs.PrepareLibraryStructure(loc); err != nil {
		t.Fatalf("准备 V2 样本目录结构失败: %v", err)
	}
	dbPath := loc.DatabasePath()
	ctx := context.Background()
	db, err := sqlite.Open(ctx, dbPath, sqlite.OpenOptions{BusyTimeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("创建 V2 样本库失败: %v", err)
	}
	defer db.Close()
	if err := ApplyConnectionPragmas(ctx, db); err != nil {
		t.Fatalf("设置 Pragma 失败: %v", err)
	}
	if _, err := db.Transaction(ctx, v1MigrationStatements); err != nil {
		t.Fatalf("初始化 V1 建表失败: %v", err)
	}
	v2Stmts := append(append([]sqlite.Statement(nil), v2MigrationStatements...), sqlite.Statement{SQL: "PRAGMA user_version = 2"})
	if _, err := db.Transaction(ctx, v2Stmts); err != nil {
		t.Fatalf("升级至 V2 样本库失败: %v", err)
	}

	baseMs := int64(1733356800100)
	sampleStmts := []sqlite.Statement{
		{SQL: `INSERT INTO items (kind, name, url, created_at, updated_at) VALUES ('link', 'V2 链接样本', 'https://example.com/a', ?, ?)`, Args: []any{baseMs, baseMs}},
		{SQL: `INSERT INTO items (kind, name, body, note, created_at, updated_at, external_source, external_id, external_meta) VALUES ('note', 'V2 外部推文', '正文', '笔记', ?, ?, 'x_bookmark', 't1#0', '{"text":"hello"}')`, Args: []any{baseMs + 1, baseMs + 1}},
		{SQL: `INSERT INTO items (kind, name, created_at, updated_at, deleted_at) VALUES ('note', 'V2 已删除样本', ?, ?, ?)`, Args: []any{baseMs + 2, baseMs + 2, baseMs + 100}},
	}
	if _, err := db.Transaction(ctx, sampleStmts); err != nil {
		t.Fatalf("写入 V2 样本行失败: %v", err)
	}
	if _, err := db.Query(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatalf("V2 样本检查点失败: %v", err)
	}
	return dbPath
}

func countPrefixFiles(t *testing.T, dir, prefix string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("读取目录失败 %s: %v", dir, err)
	}
	var out []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), prefix) && strings.HasSuffix(entry.Name(), ".db") {
			out = append(out, entry.Name())
		}
	}
	return out
}

// TestHistoricalMigrationSQLFrozen 锁定 V1 与 V2 全部历史 DDL 与版本号字面量，防止后续迭代意外改坏已落盘脚本。
func TestHistoricalMigrationSQLFrozen(t *testing.T) {
	const wantSHA256 = "140b8bd94a45e6c7437336bab08f48206a5af7f398d7fdb14dfc5d6f96b645d6"
	history := historicalV1V2SQLStrings()
	if history[len(history)-1] != "PRAGMA user_version = 2" {
		t.Fatalf("V2 末尾版本语句必须是字面量 PRAGMA user_version = 2，实际 %q", history[len(history)-1])
	}
	joined := strings.Join(history, "\n;\n")
	sum := sha256.Sum256([]byte(joined))
	if got := hex.EncodeToString(sum[:]); got != wantSHA256 {
		t.Fatalf("V1/V2 历史迁移 SQL 摘要发生变化，历史脚本严禁修改:\ngot  %s\nwant %s", got, wantSHA256)
	}
}

func TestMigrateV2ToV3BackfillsAllAndCreatesPreV3Backup(t *testing.T) {
	root := t.TempDir()
	dbPath := newV2SampleDatabase(t, root)
	libUID := identity.NewULID(time.UnixMilli(1733356800000))

	db := openMigrationDB(t, dbPath)
	ctx := context.Background()
	if err := MigrateDatabase(ctx, db, MigrateOptions{LibraryUID: libUID}); err != nil {
		t.Fatalf("V2→V3 迁移失败: %v", err)
	}
	if got := readUserVersion(t, db); got != DatabaseUserVersion {
		t.Fatalf("迁移后 user_version 应为 %d，实际 %d", DatabaseUserVersion, got)
	}
	gotLibUID, err := ReadLibraryUID(ctx, db)
	if err != nil || gotLibUID != libUID {
		t.Fatalf("library_uid 不匹配: got=%q err=%v want=%q", gotLibUID, err, libUID)
	}

	rows, err := db.Query(ctx, `SELECT id, created_at, COALESCE(uid, ''), deleted_at, name FROM items ORDER BY id`)
	if err != nil {
		t.Fatalf("读取迁移后条目失败: %v", err)
	}
	if len(rows.Values) != 3 {
		t.Fatalf("行数异常: got %d want 3", len(rows.Values))
	}
	seenUID := map[string]bool{}
	for _, r := range rows.Values {
		id := r[0].(int64)
		createdAt := r[1].(int64)
		uid := r[2].(string)
		if !identity.IsCanonicalULID(uid) {
			t.Fatalf("第 %d 条 uid 格式非法: %q", id, uid)
		}
		wantUID := identity.DeterministicULID(libUID, createdAt, fmt.Sprintf("assetry-uid-v3|%d|%d", id, createdAt))
		if uid != wantUID {
			t.Fatalf("第 %d 条回填 uid 与确定性公式不符: got %q want %q", id, uid, wantUID)
		}
		if seenUID[uid] {
			t.Fatalf("出现重复 uid: %q", uid)
		}
		seenUID[uid] = true
	}

	backupsDir := filepath.Join(root, libfs.MetaDirName, "backups")
	preV3 := countPrefixFiles(t, backupsDir, "pre-v3-")
	if len(preV3) != 1 {
		t.Fatalf("应生成 1 份 pre-v3 备份，实际 %d 份: %v", len(preV3), preV3)
	}
	preDB := openMigrationDB(t, filepath.Join(backupsDir, preV3[0]))
	if got := readUserVersion(t, preDB); got != 2 {
		t.Fatalf("pre-v3 备份应保持 V2 版本，实际 %d", got)
	}

	// 验证 pre-v3 副本既不会被 LatestBackup 选中，也不会被 PruneBackups 当作 7 份日备清掉
	loc := libfs.NewLibraryLocation(root)
	if latest := libfs.LatestBackup(loc); latest != "" {
		t.Fatalf("pre-v3 副本不应被 LatestBackup 视为每日备份: %s", latest)
	}
	for i := 0; i < 8; i++ {
		day := time.Date(2026, 11, 1+i, 9, 0, 0, 0, time.UTC)
		if _, _, bErr := libfs.BackupDatabaseOnOpen(loc, day); bErr != nil {
			t.Fatalf("生成每日备份失败: %v", bErr)
		}
	}
	if err := libfs.PruneBackups(loc); err != nil {
		t.Fatalf("PruneBackups 失败: %v", err)
	}
	if afterPrune := countPrefixFiles(t, backupsDir, "pre-v3-"); len(afterPrune) != 1 {
		t.Fatalf("7 份每日备份轮转不得删除 pre-v3 副本，实际剩余 %v", afterPrune)
	}

	// 幂等重跑不应更改数据也不应再产生新备份
	reopened := openMigrationDB(t, dbPath)
	if err := MigrateDatabase(ctx, reopened, MigrateOptions{LibraryUID: libUID}); err != nil {
		t.Fatalf("V3 幂等重跑失败: %v", err)
	}
	if count := countPrefixFiles(t, backupsDir, "pre-v3-"); len(count) != 1 {
		t.Fatalf("重开幂等检查不应新增 pre-v3 副本，实际 %v", count)
	}
}

func TestMigrateV2ToV3DeterministicAcrossRestoredCopies(t *testing.T) {
	srcRoot := t.TempDir()
	srcDB := newV2SampleDatabase(t, srcRoot)
	rawBytes, err := os.ReadFile(srcDB)
	if err != nil {
		t.Fatal(err)
	}

	libUID := identity.NewULID(time.UnixMilli(1733356800555))
	collectUIDs := func(root string) map[int64]string {
		loc := libfs.NewLibraryLocation(root)
		if err := libfs.PrepareLibraryStructure(loc); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(loc.DatabasePath(), rawBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		db := openMigrationDB(t, loc.DatabasePath())
		ctx := context.Background()
		if err := MigrateDatabase(ctx, db, MigrateOptions{LibraryUID: libUID}); err != nil {
			t.Fatalf("副本迁移失败: %v", err)
		}
		rows, err := db.Query(ctx, `SELECT id, uid FROM items ORDER BY id`)
		if err != nil {
			t.Fatal(err)
		}
		out := make(map[int64]string, len(rows.Values))
		for _, r := range rows.Values {
			out[r[0].(int64)] = r[1].(string)
		}
		return out
	}

	u1 := collectUIDs(t.TempDir())
	u2 := collectUIDs(t.TempDir())
	if len(u1) != 3 || len(u1) != len(u2) {
		t.Fatalf("两份副本行数异常: %v vs %v", u1, u2)
	}
	for id, v1 := range u1 {
		if u2[id] != v1 {
			t.Fatalf("同库同 library_uid 两次升级第 %d 行 uid 不一致: %q vs %q", id, v1, u2[id])
		}
	}
}

func TestMigrateV3ReusesDailyBackupAndRefusesWithoutBackup(t *testing.T) {
	// 场景 1：已有当日备份直接复用，不额外生成 pre-v3
	root1 := t.TempDir()
	dbPath1 := newV2SampleDatabase(t, root1)
	loc1 := libfs.NewLibraryLocation(root1)
	if created, _, err := libfs.BackupDatabaseOnOpen(loc1, time.Now()); err != nil || !created {
		t.Fatalf("预置当日备份失败: created=%v err=%v", created, err)
	}
	db1 := openMigrationDB(t, dbPath1)
	if err := MigrateDatabase(context.Background(), db1, MigrateOptions{}); err != nil {
		t.Fatalf("复用当日备份迁移失败: %v", err)
	}
	if preV3 := countPrefixFiles(t, loc1.BackupsDirPath(), "pre-v3-"); len(preV3) != 0 {
		t.Fatalf("复用当日备份时不应再生成 pre-v3 副本，实际 %v", preV3)
	}

	// 场景 2：备份无法创建时拒绝升级 V3，库停留在 V2
	root2 := t.TempDir()
	dbPath2 := newV2SampleDatabase(t, root2)
	backupsDir := filepath.Join(root2, libfs.MetaDirName, "backups")
	if err := os.RemoveAll(backupsDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(backupsDir, []byte("occupied"), 0o644); err != nil {
		t.Fatal(err)
	}
	db2 := openMigrationDB(t, dbPath2)
	err := MigrateDatabase(context.Background(), db2, MigrateOptions{})
	if err == nil || !strings.Contains(err.Error(), "拒绝迁移") {
		t.Fatalf("备份失败时必须拒绝 V3 迁移，实际 %v", err)
	}
	if got := readUserVersion(t, db2); got != 2 {
		t.Fatalf("拒绝 V3 迁移时版本号应保持 2，实际 %d", got)
	}
	cols, err := TableColumns(context.Background(), db2, "items")
	if err != nil {
		t.Fatal(err)
	}
	if cols["uid"] {
		t.Fatal("拒绝 V3 迁移时绝不能新增 uid 列")
	}
}

func TestMigrateV3CrashRecoveryIdempotent(t *testing.T) {
	libUID := identity.NewULID(time.UnixMilli(1733356900000))
	presetUID := identity.NewULID(time.UnixMilli(1733356900111))

	cases := []struct {
		name string
		prep func(t *testing.T, db *sqlite.DB)
	}{
		{
			name: "仅加了uid列",
			prep: func(t *testing.T, db *sqlite.DB) {
				if _, err := db.Execute(context.Background(), `ALTER TABLE items ADD COLUMN uid TEXT`); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "uid列与部分行和library_uid已写入",
			prep: func(t *testing.T, db *sqlite.DB) {
				ctx := context.Background()
				if _, err := db.Execute(ctx, `ALTER TABLE items ADD COLUMN uid TEXT`); err != nil {
					t.Fatal(err)
				}
				if _, err := db.Execute(ctx, `UPDATE items SET uid = ? WHERE id = 1`, presetUID); err != nil {
					t.Fatal(err)
				}
				if _, err := db.Execute(ctx, `INSERT INTO meta(key, value) VALUES ('library_uid', ?)`, libUID); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "列索引触发器均已存在唯独版本号未写入",
			prep: func(t *testing.T, db *sqlite.DB) {
				ctx := context.Background()
				if _, err := db.Execute(ctx, `ALTER TABLE items ADD COLUMN uid TEXT`); err != nil {
					t.Fatal(err)
				}
				if _, err := db.Execute(ctx, `UPDATE items SET uid = ? WHERE id = 1`, presetUID); err != nil {
					t.Fatal(err)
				}
				if _, err := db.Execute(ctx, `INSERT INTO meta(key, value) VALUES ('library_uid', ?)`, libUID); err != nil {
					t.Fatal(err)
				}
				if _, err := db.Execute(ctx, `CREATE UNIQUE INDEX idx_items_uid ON items(uid)`); err != nil {
					t.Fatal(err)
				}
				if _, err := db.Execute(ctx, `CREATE TRIGGER trg_items_uid_required BEFORE INSERT ON items WHEN NEW.uid IS NULL OR length(NEW.uid) <> 26 OR NEW.uid GLOB '*[^0-9A-HJ-KM-NP-TV-Z]*' BEGIN SELECT RAISE(ABORT, 'items.uid 缺失或格式错误'); END`); err != nil {
					t.Fatal(err)
				}
				if _, err := db.Execute(ctx, `CREATE TRIGGER trg_items_uid_immutable BEFORE UPDATE OF uid ON items WHEN OLD.uid IS NOT NULL AND NEW.uid IS NOT OLD.uid BEGIN SELECT RAISE(ABORT, 'items.uid 不可修改'); END`); err != nil {
					t.Fatal(err)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dbPath := newV2SampleDatabase(t, root)
			db := openMigrationDB(t, dbPath)
			tc.prep(t, db)
			if got := readUserVersion(t, db); got != 2 {
				t.Fatalf("崩溃中间态版本号应仍为 2，实际 %d", got)
			}
			if err := MigrateDatabase(context.Background(), db, MigrateOptions{LibraryUID: libUID}); err != nil {
				t.Fatalf("V3 中间态续跑失败: %v", err)
			}
			if got := readUserVersion(t, db); got != DatabaseUserVersion {
				t.Fatalf("续跑后版本号应为 %d，实际 %d", DatabaseUserVersion, got)
			}
			rows, err := db.Query(context.Background(), `SELECT id, uid FROM items ORDER BY id`)
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range rows.Values {
				id := r[0].(int64)
				uid := r[1].(string)
				if !identity.IsCanonicalULID(uid) {
					t.Fatalf("id=%d uid 格式非法: %q", id, uid)
				}
				if tc.name != "仅加了uid列" && id == 1 && uid != presetUID {
					t.Fatalf("已填 uid 行在续跑时被改写: got %q want %q", uid, presetUID)
				}
			}
		})
	}
}

func TestV3TriggersAndUniqueIndexEnforced(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "v3-guards.sqlite")
	db := openMigrationDB(t, dbPath)
	ctx := context.Background()
	if err := MigrateDatabase(ctx, db, MigrateOptions{}); err != nil {
		t.Fatal(err)
	}

	validUID := identity.NewULID(time.Now())
	otherUID := identity.NewULID(time.Now().Add(time.Millisecond))

	badUIDs := []any{
		nil,
		"",
		"TOO_SHORT",
		"01aryz6s41tsv4rrffq69g5fav", // 小写不允许直接落库
		"01ARYZ6S41TSV4RRFFQ69G5FAO", // 非法字符 O
		"01ARYZ6S41TSV4RRFFQ69G5FA!", // 标点
	}
	for _, bad := range badUIDs {
		_, err := db.Execute(ctx, `INSERT INTO items (kind, name, created_at, updated_at, uid) VALUES ('note', 'bad', 1, 1, ?)`, bad)
		if err == nil {
			t.Fatalf("非法 uid %#v 必须被触发器拦截", bad)
		}
	}

	if _, err := db.Execute(ctx, `INSERT INTO items (kind, name, created_at, updated_at, uid) VALUES ('note', 'ok', 1, 1, ?)`, validUID); err != nil {
		t.Fatalf("合法 uid 插入失败: %v", err)
	}
	if _, err := db.Execute(ctx, `INSERT INTO items (kind, name, created_at, updated_at, uid) VALUES ('note', 'dup', 2, 2, ?)`, validUID); err == nil {
		t.Fatal("重复 uid 必须被唯一索引拦截")
	}
	if _, err := db.Execute(ctx, `UPDATE items SET uid = ? WHERE uid = ?`, otherUID, validUID); err == nil {
		t.Fatal("篡改已有 uid 必须被触发器拦截")
	}
	if _, err := db.Execute(ctx, `UPDATE items SET uid = NULL WHERE uid = ?`, validUID); err == nil {
		t.Fatal("将已有 uid 置空必须被触发器拦截")
	}
	if _, err := db.Execute(ctx, `UPDATE items SET name = 'ok-renamed' WHERE uid = ?`, validUID); err != nil {
		t.Fatalf("不改 uid 的正常字段更新应成功: %v", err)
	}
}

func TestMigrateV3Backfill100kRowsPerformance(t *testing.T) {
	root := t.TempDir()
	loc := libfs.NewLibraryLocation(root)
	if err := libfs.PrepareLibraryStructure(loc); err != nil {
		t.Fatal(err)
	}
	db := openMigrationDB(t, loc.DatabasePath())
	ctx := context.Background()
	if _, err := db.Transaction(ctx, v1MigrationStatements); err != nil {
		t.Fatal(err)
	}
	v2Stmts := append(append([]sqlite.Statement(nil), v2MigrationStatements...), sqlite.Statement{SQL: "PRAGMA user_version = 2"})
	if _, err := db.Transaction(ctx, v2Stmts); err != nil {
		t.Fatal(err)
	}

	// 快速灌入 10 万行 V2 历史记录（每条语句 250 行批量 VALUES）
	const totalRows = 100000
	const insertChunk = 250
	var seedStmts []sqlite.Statement
	for start := 0; start < totalRows; start += insertChunk {
		var sqlBuf strings.Builder
		sqlBuf.WriteString("INSERT INTO items (kind, name, created_at, updated_at) VALUES ")
		args := make([]any, 0, insertChunk*3)
		for i := 0; i < insertChunk; i++ {
			if i > 0 {
				sqlBuf.WriteByte(',')
			}
			sqlBuf.WriteString("('note', ?, ?, ?)")
			ts := int64(1733356800000 + start + i)
			args = append(args, fmt.Sprintf("item-%d", start+i), ts, ts)
		}
		seedStmts = append(seedStmts, sqlite.Statement{SQL: sqlBuf.String(), Args: args})
	}
	if _, err := db.Transaction(ctx, seedStmts); err != nil {
		t.Fatalf("准备 10 万条 V2 数据失败: %v", err)
	}
	if _, err := db.Query(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}

	libUID := identity.NewULID(time.Now())
	startTime := time.Now()
	if err := MigrateDatabase(ctx, db, MigrateOptions{LibraryUID: libUID}); err != nil {
		t.Fatalf("10 万行 V2→V3 迁移失败: %v", err)
	}
	elapsed := time.Since(startTime)
	t.Logf("10 万行 V2→V3 回填耗时（含 pre-v3 备份、索引与触发器）: %v", elapsed)

	if got := readUserVersion(t, db); got != DatabaseUserVersion {
		t.Fatalf("迁移后版本号应为 %d，实际 %d", DatabaseUserVersion, got)
	}
	cntRows, err := db.Query(ctx, `SELECT COUNT(*), COUNT(DISTINCT uid) FROM items WHERE uid IS NOT NULL AND length(uid) = 26`)
	if err != nil {
		t.Fatal(err)
	}
	if gotTotal := cntRows.Values[0][0].(int64); gotTotal != totalRows {
		t.Fatalf("已回填合法 uid 行数不符: got %d want %d", gotTotal, totalRows)
	}
	if gotDistinct := cntRows.Values[0][1].(int64); gotDistinct != totalRows {
		t.Fatalf("唯一 uid 数量不符: got %d want %d", gotDistinct, totalRows)
	}
	if elapsed > 20*time.Second {
		t.Fatalf("10 万行 V2→V3 回填耗时过长: %v (> 20s)", elapsed)
	}
}

func TestMigrateV3RejectsInvalidExistingUIDAndDuplicates(t *testing.T) {
	badCases := []struct {
		name string
		uid  string
	}{
		{name: "小写ULID", uid: "01aryz6s41tsv4rrffq69g5fav"},
		{name: "非法字符O", uid: "01ARYZ6S41TSV4RRFFQ69G5FAO"},
		{name: "首字符溢出", uid: "81ARYZ6S41TSV4RRFFQ69G5FAV"},
		{name: "长度不足", uid: "SHORT"},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dbPath := newV2SampleDatabase(t, root)
			db := openMigrationDB(t, dbPath)
			ctx := context.Background()
			if _, err := db.Execute(ctx, `ALTER TABLE items ADD COLUMN uid TEXT`); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Execute(ctx, `UPDATE items SET uid = ? WHERE id = 1`, tc.uid); err != nil {
				t.Fatal(err)
			}
			err := MigrateDatabase(ctx, db, MigrateOptions{})
			if err == nil {
				t.Fatalf("已有非规范 uid %q 必须拒绝升级到 V3", tc.uid)
			}
			if got := readUserVersion(t, db); got != 2 {
				t.Fatalf("拒绝迁移时版本号应保持 2，实际 %d", got)
			}
		})
	}

	t.Run("重复已有规范ULID触发唯一索引回滚", func(t *testing.T) {
		root := t.TempDir()
		dbPath := newV2SampleDatabase(t, root)
		db := openMigrationDB(t, dbPath)
		ctx := context.Background()
		dupUID := identity.NewULID(time.UnixMilli(1733357200000))
		if _, err := db.Execute(ctx, `ALTER TABLE items ADD COLUMN uid TEXT`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Execute(ctx, `UPDATE items SET uid = ? WHERE id IN (1, 2)`, dupUID); err != nil {
			t.Fatal(err)
		}
		err := MigrateDatabase(ctx, db, MigrateOptions{})
		if err == nil {
			t.Fatal("重复已有 uid 必须导致 V3 迁移回滚失败")
		}
		if got := readUserVersion(t, db); got != 2 {
			t.Fatalf("回滚后版本号应保持 2，实际 %d", got)
		}
	})
}

func TestMigrateV3ThreeWayLibraryUIDResolution(t *testing.T) {
	ctx := context.Background()

	t.Run("meta缺失且磁盘library-id合法时直接采用文件身份", func(t *testing.T) {
		root := t.TempDir()
		dbPath := newV2SampleDatabase(t, root)
		fileUID := identity.NewULID(time.UnixMilli(1733357300000))
		if err := os.WriteFile(filepath.Join(root, libfs.MetaDirName, libfs.LibraryIDFileName), []byte(fileUID+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		db := openMigrationDB(t, dbPath)
		if err := MigrateDatabase(ctx, db, MigrateOptions{}); err != nil {
			t.Fatalf("应直接采用合法文件身份完成迁移: %v", err)
		}
		got, err := ReadLibraryUID(ctx, db)
		if err != nil || got != fileUID {
			t.Fatalf("meta.library_uid 应等于文件身份: got=%q err=%v want=%q", got, err, fileUID)
		}
	})

	t.Run("meta缺失且磁盘library-id与传入opts冲突时拒绝覆写", func(t *testing.T) {
		root := t.TempDir()
		dbPath := newV2SampleDatabase(t, root)
		fileUID := identity.NewULID(time.UnixMilli(1733357300111))
		otherUID := identity.NewULID(time.UnixMilli(1733357300222))
		if err := os.WriteFile(filepath.Join(root, libfs.MetaDirName, libfs.LibraryIDFileName), []byte(fileUID+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		db := openMigrationDB(t, dbPath)
		if err := MigrateDatabase(ctx, db, MigrateOptions{LibraryUID: otherUID}); err == nil {
			t.Fatal("磁盘 library-id 与传入身份冲突且无 meta 时必须拒绝迁移")
		}
		if got := readUserVersion(t, db); got != 2 {
			t.Fatalf("冲突拒绝后版本号应保持 2，实际 %d", got)
		}
	})

	t.Run("meta缺失且磁盘library-id损坏时拒绝生成新身份", func(t *testing.T) {
		root := t.TempDir()
		dbPath := newV2SampleDatabase(t, root)
		if err := os.WriteFile(filepath.Join(root, libfs.MetaDirName, libfs.LibraryIDFileName), []byte("corrupt-id"), 0o644); err != nil {
			t.Fatal(err)
		}
		db := openMigrationDB(t, dbPath)
		if err := MigrateDatabase(ctx, db, MigrateOptions{}); err == nil {
			t.Fatal("损坏的磁盘 library-id 且无 meta 时必须拒绝迁移")
		}
		if got := readUserVersion(t, db); got != 2 {
			t.Fatalf("拒绝后版本号应保持 2，实际 %d", got)
		}
	})

	t.Run("meta已存在且与磁盘library-id冲突时以meta为准且不改文件", func(t *testing.T) {
		root := t.TempDir()
		dbPath := newV2SampleDatabase(t, root)
		metaUID := identity.NewULID(time.UnixMilli(1733357300333))
		fileUID := identity.NewULID(time.UnixMilli(1733357300444))
		idPath := filepath.Join(root, libfs.MetaDirName, libfs.LibraryIDFileName)
		if err := os.WriteFile(idPath, []byte(fileUID+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		db := openMigrationDB(t, dbPath)
		if _, err := db.Execute(ctx, `INSERT INTO meta(key, value) VALUES ('library_uid', ?)`, metaUID); err != nil {
			t.Fatal(err)
		}
		if err := MigrateDatabase(ctx, db, MigrateOptions{}); err != nil {
			t.Fatalf("meta 权威模式下迁移失败: %v", err)
		}
		got, err := ReadLibraryUID(ctx, db)
		if err != nil || got != metaUID {
			t.Fatalf("必须保持 meta 身份: got=%q err=%v want=%q", got, err, metaUID)
		}
		raw, err := os.ReadFile(idPath)
		if err != nil || strings.TrimSpace(string(raw)) != fileUID {
			t.Fatalf("绝不能静默覆写磁盘 library-id: got=%q err=%v", strings.TrimSpace(string(raw)), err)
		}
	})
}

func TestMigrateV3CorruptDailyBackupCreatesPreV3Backup(t *testing.T) {
	root := t.TempDir()
	dbPath := newV2SampleDatabase(t, root)
	backupsDir := filepath.Join(root, libfs.MetaDirName, "backups")
	if err := os.MkdirAll(backupsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	daily := filepath.Join(backupsDir, time.Now().Format("20060102")+".db")
	if err := os.WriteFile(daily, []byte("not-a-valid-sqlite-backup-file"), 0o644); err != nil {
		t.Fatal(err)
	}

	db := openMigrationDB(t, dbPath)
	if err := MigrateDatabase(context.Background(), db, MigrateOptions{}); err != nil {
		t.Fatalf("当日备份损坏时应自动补做 pre-v3 副本后继续迁移: %v", err)
	}
	preV3 := countPrefixFiles(t, backupsDir, "pre-v3-")
	if len(preV3) != 1 {
		t.Fatalf("当日备份损坏时必须生成 1 份真实 pre-v3 备份，实际 %v", preV3)
	}
	if got := readUserVersion(t, db); got != DatabaseUserVersion {
		t.Fatalf("迁移后版本号应为 %d，实际 %d", DatabaseUserVersion, got)
	}
}

func TestMigrateV3RejectsAbnormalCreatedAt(t *testing.T) {
	t.Run("非整数created_at拒绝迁移", func(t *testing.T) {
		root := t.TempDir()
		dbPath := newV2SampleDatabase(t, root)
		db := openMigrationDB(t, dbPath)
		ctx := context.Background()
		// 利用 SQLite 动态类型插入非整数 created_at，核查回填不会静默强转为 0
		if _, err := db.Execute(ctx, `INSERT INTO items (kind, name, created_at, updated_at) VALUES ('note', '异常时间戳', 'bad-ts', 1)`); err != nil {
			t.Fatal(err)
		}
		if err := MigrateDatabase(ctx, db, MigrateOptions{}); err == nil {
			t.Fatal("异常非整数 created_at 必须拒绝迁移")
		}
		if got := readUserVersion(t, db); got != 2 {
			t.Fatalf("拒绝迁移后版本号应保持 2，实际 %d", got)
		}
	})

	t.Run("非整数id拒绝迁移", func(t *testing.T) {
		root := t.TempDir()
		loc := libfs.NewLibraryLocation(root)
		if err := libfs.PrepareLibraryStructure(loc); err != nil {
			t.Fatal(err)
		}
		db := openMigrationDB(t, loc.DatabasePath())
		ctx := context.Background()
		if _, err := db.Transaction(ctx, []sqlite.Statement{
			{SQL: `CREATE TABLE items (id TEXT, kind TEXT, name TEXT, created_at INTEGER, updated_at INTEGER, external_source TEXT, external_id TEXT, external_meta TEXT)`},
			{SQL: `CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`},
			{SQL: `INSERT INTO items (id, kind, name, created_at, updated_at) VALUES ('not-int', 'note', '坏主键', 1000, 1000)`},
			{SQL: `PRAGMA user_version = 2`},
		}); err != nil {
			t.Fatal(err)
		}
		if err := MigrateDatabase(ctx, db, MigrateOptions{}); err == nil {
			t.Fatal("异常非整数 id 必须拒绝迁移")
		}
		if got := readUserVersion(t, db); got != 2 {
			t.Fatalf("拒绝迁移后版本号应保持 2，实际 %d", got)
		}
	})

	t.Run("负值created_at统一按0参与时间编码与HMAC", func(t *testing.T) {
		root := t.TempDir()
		dbPath := newV2SampleDatabase(t, root)
		db := openMigrationDB(t, dbPath)
		ctx := context.Background()
		res, err := db.Execute(ctx, `INSERT INTO items (kind, name, created_at, updated_at) VALUES ('note', '负时间戳样本', -12345, 1)`)
		if err != nil {
			t.Fatal(err)
		}
		negRowID := res.LastInsertID
		libUID := identity.NewULID(time.UnixMilli(1733357500000))
		if err := MigrateDatabase(ctx, db, MigrateOptions{LibraryUID: libUID}); err != nil {
			t.Fatalf("合法整数负时间戳归零迁移失败: %v", err)
		}
		rows, err := db.Query(ctx, `SELECT uid FROM items WHERE id = ?`, negRowID)
		if err != nil || len(rows.Values) != 1 {
			t.Fatalf("读取负时间戳条目失败: err=%v rows=%v", err, rows.Values)
		}
		gotUID := rows.Values[0][0].(string)
		wantUID := identity.DeterministicULID(libUID, 0, fmt.Sprintf("assetry-uid-v3|%d|0", negRowID))
		if gotUID != wantUID {
			t.Fatalf("负时间戳应使用同一个 0 参与编码与 HMAC: got %q want %q", gotUID, wantUID)
		}
	})
}
