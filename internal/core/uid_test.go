package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"assetry/internal/core/identity"
	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"github.com/egoist/mygo/plugins/sqlite"
)

func TestV3LibraryUIDPersistenceAndConflictResolution(t *testing.T) {
	root := t.TempDir()
	rec := newRecordNotifier()
	store := NewLibraryStore()
	store.SetNotifier(rec)
	if !store.SelectDirectory(root, false) {
		t.Fatalf("挂载新库失败")
	}
	libUID := store.LibraryUID()
	if !identity.IsCanonicalULID(libUID) {
		t.Fatalf("LibraryUID 必须是规范 26 位 ULID，实际 %q", libUID)
	}

	loc := libfs.NewLibraryLocation(root)
	idPath := loc.LibraryIDPath()
	info, err := os.Stat(idPath)
	if err != nil {
		t.Fatalf("应写入 .assetry/library-id 副本: %v", err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Fatalf(".assetry/library-id 权限应为 0644，实际 %o", info.Mode().Perm())
	}
	rawFile, err := os.ReadFile(idPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(rawFile)) != libUID {
		t.Fatalf(".assetry/library-id 内容不符: got %q want %q", strings.TrimSpace(string(rawFile)), libUID)
	}

	metaUID, err := schema.ReadLibraryUID(context.Background(), store.db)
	if err != nil || metaUID != libUID {
		t.Fatalf("meta['library_uid'] 不符: got=%q err=%v want=%q", metaUID, err, libUID)
	}
	store.Close()

	// 删除 .assetry/library-id 后重开应按数据库 meta 自动补齐
	if err := os.Remove(idPath); err != nil {
		t.Fatal(err)
	}
	reopened := NewLibraryStore()
	if !reopened.SelectDirectory(root, false) {
		t.Fatal("删掉 library-id 副本后重开失败")
	}
	if reopened.LibraryUID() != libUID {
		t.Fatalf("重开后 LibraryUID 应保持不变: got %q want %q", reopened.LibraryUID(), libUID)
	}
	if rawAfter, err := os.ReadFile(idPath); err != nil || strings.TrimSpace(string(rawAfter)) != libUID {
		t.Fatalf("重开应补写相同的 .assetry/library-id: got=%q err=%v", strings.TrimSpace(string(rawAfter)), err)
	}
	reopened.Close()

	// 人为篡改 .assetry/library-id：重开必须以数据库 meta 为准、给出错误提示、绝不静默覆写文件副本
	conflictUID := identity.NewULID(time.UnixMilli(1733357000000))
	if err := os.WriteFile(idPath, []byte(conflictUID+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	conflictRec := newRecordNotifier()
	conflictStore := NewLibraryStore()
	conflictStore.SetNotifier(conflictRec)
	if !conflictStore.SelectDirectory(root, false) {
		t.Fatal("library-id 冲突时库仍应正常挂载")
	}
	if conflictStore.LibraryUID() != libUID {
		t.Fatalf("冲突时必须以数据库 meta 为准: got %q want %q", conflictStore.LibraryUID(), libUID)
	}
	stillFile, err := os.ReadFile(idPath)
	if err != nil || strings.TrimSpace(string(stillFile)) != conflictUID {
		t.Fatalf("冲突时绝不能静默覆写 .assetry/library-id: got=%q err=%v", strings.TrimSpace(string(stillFile)), err)
	}
	foundWarn := false
	for _, n := range conflictRec.notices {
		if n.Kind == model.NoticeError && strings.Contains(n.Text, "不一致") {
			foundWarn = true
			break
		}
	}
	if !foundWarn {
		t.Fatalf("冲突时必须提示用户，实际通知: %+v", conflictRec.notices)
	}
	conflictStore.Close()
}

func TestV3ItemUIDInvarianceAcrossAllOperations(t *testing.T) {
	store := newTestLibraryStore(t)
	root := store.CurrentLocation.RootPath
	libUID := store.LibraryUID()

	// 1) 文件收容 + 文本/链接收容 + 外部剪藏收容均立刻分配唯一规范 ULID
	srcFile := filepath.Join(t.TempDir(), "alpha.txt")
	if err := os.WriteFile(srcFile, []byte("第一版文件内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	store.IngestFiles([]string{srcFile}, false)
	if len(store.Items()) != 1 {
		t.Fatalf("收容文件失败: count=%d", len(store.Items()))
	}
	fileItem := store.Items()[0]
	fileUID := fileItem.UID
	if !identity.IsCanonicalULID(fileUID) {
		t.Fatalf("文件条目 uid 非法: %q", fileUID)
	}

	// 验证大小写不敏感 ItemByUID 与 assetry:// URI 往返
	if got, ok := store.ItemByUID(strings.ToLower(fileUID)); !ok || got.ID != fileItem.ID || got.UID != fileUID {
		t.Fatalf("ItemByUID 大小写不敏感查找失败: ok=%v got=%+v", ok, got)
	}
	uri, err := identity.AssetURI(libUID, fileUID)
	if err != nil {
		t.Fatalf("构造 AssetURI 失败: %v", err)
	}
	parsedLib, parsedItem, err := identity.ParseAssetURI(strings.ToLower(uri))
	if err != nil || parsedLib != libUID || parsedItem != fileUID {
		t.Fatalf("AssetURI 解析往返不匹配: (%q,%q) err=%v want (%q,%q)", parsedLib, parsedItem, err, libUID, fileUID)
	}

	// 2) 编辑标题/备注/添加标签，uid 不变
	store.UpdateTitle(fileItem.ID, "重命名后的标题")
	store.UpdateNote(fileItem.ID, "更新备注后依然是同一资产")
	store.AddTag(fileItem.ID, "V3标签")
	if got, ok := store.ItemByID(fileItem.ID); !ok || got.UID != fileUID {
		t.Fatalf("编辑元数据后 uid 发生变化: got %q want %q", got.UID, fileUID)
	}

	// 3) 物理文件原地改名 + 改内容后触发 Reconcile，uid 仍保持不变
	gotBeforeReconcile, _ := store.ItemByID(fileItem.ID)
	oldDiskPath := gotBeforeReconcile.LocalFilePath
	newDiskPath := filepath.Join(filepath.Dir(oldDiskPath), "beta-renamed.txt")
	if err := os.Rename(oldDiskPath, newDiskPath); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Reconcile(); err != nil {
		t.Fatalf("改名后对账失败: %v", err)
	}
	if got, ok := store.ItemByID(fileItem.ID); !ok || got.UID != fileUID {
		t.Fatalf("对账改名后 uid 不得改变: got %q want %q", got.UID, fileUID)
	}

	// 4) 删除 + 撤回恢复，uid 仍保持不变（newTestLibraryStore 已配置隔离的临时废纸篓）
	store.DeleteItem(fileItem.ID)
	if _, ok := store.ItemByUID(fileUID); ok {
		t.Fatal("软删除后内存 ItemByUID 不应再返回已删条目")
	}
	restored := store.UndoLastDelete()
	if restored == nil || restored.UID != fileUID {
		t.Fatalf("撤回删除后 uid 应保持不变: restored=%+v want=%q", restored, fileUID)
	}
	if got, ok := store.ItemByUID(fileUID); !ok || got.UID != fileUID {
		t.Fatalf("撤回删除后库内 ItemByUID 应找回原 uid: ok=%v got=%+v", ok, got)
	}

	// 5) 失联重连 RelinkMissingFile，uid 仍保持不变
	if err := os.Remove(newDiskPath); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Reconcile(); err != nil {
		t.Fatal(err)
	}
	relinkSrc := filepath.Join(t.TempDir(), "gamma.txt")
	if err := os.WriteFile(relinkSrc, []byte("重连目标文件"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !store.RelinkMissingFile(fileItem.ID, relinkSrc) {
		t.Fatal("RelinkMissingFile 失败")
	}
	if got, ok := store.ItemByID(fileItem.ID); !ok || got.UID != fileUID {
		t.Fatalf("失联重连后 uid 应保持不变: got %q want %q", got.UID, fileUID)
	}

	// 6) X 书签重复同步，uid 保持不变；外部剪藏链接也获得独立 uid
	syncReport, err := store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: "x_bookmark",
		Items: []model.ExternalSyncItem{
			{ExternalID: "9001", TweetID: "9001", Kind: "note", URL: "https://x.com/user/status/9001", AuthorName: "Author", AuthorHandle: "author", Text: "推文 A"},
		},
	})
	if err != nil || syncReport.Inserted != 1 {
		t.Fatalf("首次同步 X 书签失败: report=%+v err=%v", syncReport, err)
	}
	var xUID string
	for _, it := range store.Items() {
		if it.ExternalID == "9001" {
			xUID = it.UID
		}
	}
	if !identity.IsCanonicalULID(xUID) || xUID == fileUID {
		t.Fatalf("X 书签条目应分配独立规范 ULID，实际 %q", xUID)
	}
	dupReport, err := store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: "x_bookmark",
		Items: []model.ExternalSyncItem{
			{ExternalID: "9001", TweetID: "9001", Kind: "note", URL: "https://x.com/user/status/9001", AuthorName: "Author", AuthorHandle: "author", Text: "推文 A 更新"},
		},
	})
	if err != nil || dupReport.Skipped != 1 {
		t.Fatalf("重复同步 X 书签应跳过: report=%+v err=%v", dupReport, err)
	}
	if got, ok := store.ItemByUID(xUID); !ok || got.UID != xUID {
		t.Fatalf("重复同步后原 uid 不得变化: ok=%v got=%+v", ok, got)
	}

	// 7) 后台收容取消时绝不分配 uid 也不写库
	beforeCount := len(store.Items())
	cancelSrc := filepath.Join(t.TempDir(), "canceled.txt")
	if err := os.WriteFile(cancelSrc, []byte("被取消的文件"), 0o644); err != nil {
		t.Fatal(err)
	}
	batch, jobs, err := store.BeginFileIngest([]string{cancelSrc}, false)
	if err != nil {
		t.Fatalf("BeginFileIngest 失败: %v", err)
	}
	batch.Cancel()
	if _, jErr := ingest.RunIngestJob(jobs[0]); jErr == nil {
		t.Fatal("已取消的收容任务应返回取消错误")
	}
	if len(store.Items()) != beforeCount {
		t.Fatalf("已取消任务不得入库新条目: before=%d after=%d", beforeCount, len(store.Items()))
	}
	_ = root
}

func TestV3BackupRestoreAndReMigrationFromPreV3PreservesUIDs(t *testing.T) {
	root := t.TempDir()
	loc := libfs.NewLibraryLocation(root)
	if err := libfs.PrepareLibraryStructure(loc); err != nil {
		t.Fatal(err)
	}

	// 在写入 V2 库之前先模拟已有 .assetry/library-id（或从 V3 库迁出保留的副本）
	libUID := identity.NewULID(time.UnixMilli(1733357100000))
	if err := writeLibraryIDAtomically(loc, libUID); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	rawDB, err := sqlite.Open(ctx, loc.DatabasePath(), sqlite.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rawDB.Transaction(ctx, []sqlite.Statement{
		{SQL: `CREATE TABLE items (id INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT NOT NULL, storage TEXT CHECK (storage IN ('managed','in_place','linked')), rel_path TEXT, name TEXT NOT NULL, ext TEXT, size INTEGER NOT NULL DEFAULT 0, mtime INTEGER, inode INTEGER, sha256 TEXT, source_path TEXT, url TEXT, body TEXT, note TEXT, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, deleted_at INTEGER, trash_path TEXT, missing INTEGER NOT NULL DEFAULT 0, ocr_status TEXT NOT NULL DEFAULT 'pending', ocr_error TEXT, ocr_attempts INTEGER NOT NULL DEFAULT 0, thumb_status TEXT NOT NULL DEFAULT 'pending', external_source TEXT, external_id TEXT, external_meta TEXT)`},
		{SQL: `CREATE TABLE tags (id INTEGER PRIMARY KEY, name TEXT NOT NULL COLLATE NOCASE UNIQUE)`},
		{SQL: `CREATE TABLE item_tags (item_id INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE, tag_id INTEGER NOT NULL REFERENCES tags(id) ON DELETE CASCADE, PRIMARY KEY (item_id, tag_id))`},
		{SQL: `CREATE TABLE ocr_text (item_id INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE, text TEXT NOT NULL)`},
		{SQL: `CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`},
		{SQL: `CREATE VIRTUAL TABLE items_fts USING fts5(body)`},
		{SQL: `INSERT INTO items (kind, name, note, body, created_at, updated_at) VALUES ('note', '历史容灾样本 A', 'note A', 'note A', 1733357100100, 1733357100100)`},
		{SQL: `INSERT INTO items (kind, name, url, created_at, updated_at) VALUES ('link', '历史容灾样本 B', 'https://example.org', 1733357100200, 1733357100200)`},
		{SQL: `INSERT INTO items_fts (rowid, body) VALUES (1, '历 史 容 灾 样 本 A')`},
		{SQL: `INSERT INTO items_fts (rowid, body) VALUES (2, '历 史 容 灾 样 本 B')`},
		{SQL: `PRAGMA user_version = 2`},
	}); err != nil {
		t.Fatal(err)
	}
	v2Snapshot, err := os.ReadFile(loc.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	rawDB.Close()

	// 第一次挂载升级 V2→V3 并记录全部历史条目 uid
	s1 := NewLibraryStore()
	if !s1.SelectDirectory(root, false) {
		t.Fatal("第一次从 V2 挂载升级 V3 失败")
	}
	if s1.LibraryUID() != libUID {
		t.Fatalf("应复用 .assetry/library-id 作为 library_uid: got %q want %q", s1.LibraryUID(), libUID)
	}
	firstUIDs := make(map[string]string, 2)
	for _, it := range s1.Items() {
		firstUIDs[it.ID] = it.UID
	}
	s1.Close()

	// 模拟数据库丢失/回滚到 V2 备份文件（但保留 .assetry/library-id），再次挂载重迁
	if err := os.WriteFile(loc.DatabasePath(), v2Snapshot, 0o644); err != nil {
		t.Fatal(err)
	}
	s2 := NewLibraryStore()
	if !s2.SelectDirectory(root, false) {
		t.Fatal("恢复 V2 副本重开迁移失败")
	}
	for _, it := range s2.Items() {
		if it.UID != firstUIDs[it.ID] {
			t.Fatalf("从 V2 备份恢复重迁后条目 %s uid 不一致: got %q want %q", it.ID, it.UID, firstUIDs[it.ID])
		}
	}
	s2.Close()
}

func TestV3ReadOnlyFallbackLoadsPreV3V2AndV3ItemsWithoutSwallowingErrors(t *testing.T) {
	t.Run("V1数据库迁移被拒后只读回退仍可读全量历史条目", func(t *testing.T) {
		root := t.TempDir()
		loc := libfs.NewLibraryLocation(root)
		if err := libfs.PrepareLibraryStructure(loc); err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		rawDB, err := sqlite.Open(ctx, loc.DatabasePath(), sqlite.OpenOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rawDB.Transaction(ctx, []sqlite.Statement{
			{SQL: `CREATE TABLE items (id INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT NOT NULL, storage TEXT CHECK (storage IN ('managed','in_place','linked')), rel_path TEXT, name TEXT NOT NULL, ext TEXT, size INTEGER NOT NULL DEFAULT 0, mtime INTEGER, inode INTEGER, sha256 TEXT, source_path TEXT, url TEXT, body TEXT, note TEXT, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, deleted_at INTEGER, trash_path TEXT, missing INTEGER NOT NULL DEFAULT 0, ocr_status TEXT NOT NULL DEFAULT 'pending', ocr_error TEXT, ocr_attempts INTEGER NOT NULL DEFAULT 0, thumb_status TEXT NOT NULL DEFAULT 'pending')`},
			{SQL: `CREATE TABLE tags (id INTEGER PRIMARY KEY, name TEXT NOT NULL COLLATE NOCASE UNIQUE)`},
			{SQL: `CREATE TABLE item_tags (item_id INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE, tag_id INTEGER NOT NULL REFERENCES tags(id) ON DELETE CASCADE, PRIMARY KEY (item_id, tag_id))`},
			{SQL: `CREATE TABLE ocr_text (item_id INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE, text TEXT NOT NULL)`},
			{SQL: `CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`},
			{SQL: `CREATE VIRTUAL TABLE items_fts USING fts5(body)`},
			{SQL: `INSERT INTO items (kind, name, note, body, created_at, updated_at) VALUES ('note', 'V1 只读旧条', 'V1 原始关键词', 'V1 原始关键词', 1733357400000, 1733357400000)`},
			{SQL: `INSERT INTO items_fts (rowid, body) VALUES (1, 'V1 只 读 旧 条 V1 原 始 关 键 词')`},
			{SQL: `PRAGMA user_version = 1`},
		}); err != nil {
			t.Fatal(err)
		}
		rawDB.Close()

		if err := os.RemoveAll(loc.BackupsDirPath()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(loc.BackupsDirPath(), []byte("blocked"), 0o644); err != nil {
			t.Fatal(err)
		}

		store := NewLibraryStore()
		if store.SelectDirectory(root, false) {
			t.Fatal("备份被阻断时 V1 升级应失败")
		}
		if !store.OpenInReadOnlyProtection() {
			t.Fatal("V1 库只读打开失败")
		}
		defer store.Close()

		if len(store.Items()) != 1 || store.Items()[0].Title != "V1 只读旧条" {
			t.Fatalf("V1 只读回退应正常加载全部条目: items=%+v", store.Items())
		}
		hits := store.FilterItems(model.ItemQuery{Text: "原始"})
		if len(hits) != 1 {
			t.Fatalf("V1 只读回退搜索应命中 1 条: hits=%+v", hits)
		}
	})

	t.Run("V2数据库迁移被拒后只读回退仍可读全量历史条目", func(t *testing.T) {
		root := t.TempDir()
		loc := libfs.NewLibraryLocation(root)
		if err := libfs.PrepareLibraryStructure(loc); err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		rawDB, err := sqlite.Open(ctx, loc.DatabasePath(), sqlite.OpenOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rawDB.Transaction(ctx, []sqlite.Statement{
			{SQL: `CREATE TABLE items (id INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT NOT NULL, storage TEXT CHECK (storage IN ('managed','in_place','linked')), rel_path TEXT, name TEXT NOT NULL, ext TEXT, size INTEGER NOT NULL DEFAULT 0, mtime INTEGER, inode INTEGER, sha256 TEXT, source_path TEXT, url TEXT, body TEXT, note TEXT, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, deleted_at INTEGER, trash_path TEXT, missing INTEGER NOT NULL DEFAULT 0, ocr_status TEXT NOT NULL DEFAULT 'pending', ocr_error TEXT, ocr_attempts INTEGER NOT NULL DEFAULT 0, thumb_status TEXT NOT NULL DEFAULT 'pending', external_source TEXT, external_id TEXT, external_meta TEXT)`},
			{SQL: `CREATE TABLE tags (id INTEGER PRIMARY KEY, name TEXT NOT NULL COLLATE NOCASE UNIQUE)`},
			{SQL: `CREATE TABLE item_tags (item_id INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE, tag_id INTEGER NOT NULL REFERENCES tags(id) ON DELETE CASCADE, PRIMARY KEY (item_id, tag_id))`},
			{SQL: `CREATE TABLE ocr_text (item_id INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE, text TEXT NOT NULL)`},
			{SQL: `CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`},
			{SQL: `CREATE VIRTUAL TABLE items_fts USING fts5(body)`},
			{SQL: `INSERT INTO items (kind, name, note, body, created_at, updated_at) VALUES ('note', '只读旧条 A', '包含只读检索词', '包含只读检索词', 1733357400100, 1733357400100)`},
			{SQL: `INSERT INTO items (kind, name, url, created_at, updated_at) VALUES ('link', '只读旧条 B', 'https://example.net/b', 1733357400200, 1733357400200)`},
			{SQL: `INSERT INTO items_fts (rowid, body) VALUES (1, '只 读 旧 条 A 包 含 只 读 检 索 词')`},
			{SQL: `INSERT INTO items_fts (rowid, body) VALUES (2, '只 读 旧 条 B')`},
			{SQL: `PRAGMA user_version = 2`},
		}); err != nil {
			t.Fatal(err)
		}
		rawDB.Close()

		// 占住 backups 目录让 V2→V3 迁移被拒绝
		if err := os.RemoveAll(loc.BackupsDirPath()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(loc.BackupsDirPath(), []byte("blocked"), 0o644); err != nil {
			t.Fatal(err)
		}

		rec := newRecordNotifier()
		store := NewLibraryStore()
		store.SetNotifier(rec)
		if store.SelectDirectory(root, false) {
			t.Fatal("备份被阻断时 V2 升级应失败并停留在损坏/待处理态")
		}
		if !store.OpenInReadOnlyProtection() {
			t.Fatal("OpenInReadOnlyProtection 应成功以只读方式打开完整 V2 库")
		}
		defer store.Close()

		if !store.IsLibraryReadOnly {
			t.Fatal("应处于只读保护态")
		}
		if store.LibraryUID() != "" {
			t.Fatalf("未升级 V3 的 V2 只读库 LibraryUID 应为空，实际 %q", store.LibraryUID())
		}
		items := store.Items()
		if len(items) != 2 {
			t.Fatalf("V2 只读回退绝不可静默返回空列表: got %d want 2 (notices=%+v)", len(items), rec.notices)
		}
		hits := store.FilterItems(model.ItemQuery{Text: "检索"})
		if len(hits) != 1 || hits[0].Title != "只读旧条 A" {
			t.Fatalf("V2 只读回退下的搜索应正常工作: hits=%+v", hits)
		}
		if item := store.IngestTextOrURL("只读期间禁止写入", false); item != nil {
			t.Fatal("只读保护模式下写入必须被拦截")
		}
	})

	t.Run("V3只读保护回退保留LibraryUID与条目UID", func(t *testing.T) {
		store := newTestLibraryStore(t)
		root := store.CurrentLocation.RootPath
		libUID := store.LibraryUID()
		created := store.IngestTextOrURL("V3 只读测试条目", false)
		if created == nil || !identity.IsCanonicalULID(created.UID) {
			t.Fatalf("入库 V3 样本失败: %+v", created)
		}
		store.Close()

		ro := NewLibraryStore()
		ro.CurrentLocation = &libfs.LibraryLocation{RootPath: root}
		if !ro.OpenInReadOnlyProtection() {
			t.Fatal("V3 只读打开失败")
		}
		defer ro.Close()
		if ro.LibraryUID() != libUID {
			t.Fatalf("V3 只读模式 LibraryUID 不匹配: got %q want %q", ro.LibraryUID(), libUID)
		}
		got, ok := ro.ItemByUID(created.UID)
		if !ok || got.Title != created.Title {
			t.Fatalf("V3 只读模式应能按 UID 查回条目: ok=%v got=%+v", ok, got)
		}
		if ro.IngestTextOrURL("禁止写入", false) != nil {
			t.Fatal("V3 只读模式下写入必须被拦截")
		}
	})

	t.Run("只读模式下loadItems失败绝不静默吞错", func(t *testing.T) {
		root := t.TempDir()
		loc := libfs.NewLibraryLocation(root)
		if err := libfs.PrepareLibraryStructure(loc); err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		rawDB, err := sqlite.Open(ctx, loc.DatabasePath(), sqlite.OpenOptions{})
		if err != nil {
			t.Fatal(err)
		}
		// 合法 SQLite 文件（通过 quick_check）但缺少 items 表，触发 loadItems 明确失败
		if _, err := rawDB.Execute(ctx, `CREATE TABLE dummy(x INTEGER)`); err != nil {
			t.Fatal(err)
		}
		rawDB.Close()

		rec := newRecordNotifier()
		store := NewLibraryStore()
		store.SetNotifier(rec)
		store.CurrentLocation = &loc
		if !store.OpenInReadOnlyProtection() {
			t.Fatal("应进入只读状态以报告加载错误")
		}
		defer store.Close()

		foundErr := false
		for _, n := range rec.notices {
			if n.Kind == model.NoticeError && strings.Contains(n.Text, "只读保护模式读取条目失败") {
				foundErr = true
				break
			}
		}
		if !foundErr {
			t.Fatalf("loadItems 失败时必须给出明确错误提示，实际通知: %+v", rec.notices)
		}
	})
}
