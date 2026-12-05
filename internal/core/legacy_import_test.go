package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"assetry/internal/core/appconfig"
	"assetry/internal/core/identity"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"github.com/egoist/mygo/plugins/sqlite"
)

// legacyV1DDL 是冻结的 V1 建表语句（测试夹具专用，副本仅用于构造真实旧库，绝不改动历史迁移脚本）。
var legacyV1DDL = []string{
	`CREATE TABLE items (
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
)`,
	`CREATE TABLE tags (
    id    INTEGER PRIMARY KEY,
    name  TEXT NOT NULL COLLATE NOCASE UNIQUE
)`,
	`CREATE TABLE item_tags (
    item_id INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
    tag_id  INTEGER NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
    PRIMARY KEY (item_id, tag_id)
)`,
	`CREATE TABLE ocr_text (
    item_id INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
    text    TEXT NOT NULL
)`,
	`CREATE TABLE meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
)`,
	`CREATE VIRTUAL TABLE items_fts USING fts5(body)`,
	`CREATE INDEX idx_items_kind ON items(kind)`,
	`CREATE INDEX idx_items_deleted ON items(deleted_at)`,
	`CREATE UNIQUE INDEX idx_items_rel_path ON items(rel_path) WHERE rel_path IS NOT NULL AND deleted_at IS NULL`,
}

// legacyV2DDL 是冻结的 V2 增量语句。
var legacyV2DDL = []string{
	`ALTER TABLE items ADD COLUMN external_source TEXT`,
	`ALTER TABLE items ADD COLUMN external_id TEXT`,
	`ALTER TABLE items ADD COLUMN external_meta TEXT`,
	`CREATE UNIQUE INDEX idx_items_external_ref ON items(external_source, external_id) WHERE external_source IS NOT NULL AND external_id IS NOT NULL AND deleted_at IS NULL`,
}

// legacyV3DDL 是冻结的 V3 增量语句（uid 列、唯一索引与两条触发器）。
var legacyV3DDL = []string{
	`ALTER TABLE items ADD COLUMN uid TEXT`,
	`CREATE UNIQUE INDEX idx_items_uid ON items(uid)`,
	`CREATE TRIGGER trg_items_uid_required
BEFORE INSERT ON items
WHEN NEW.uid IS NULL OR length(NEW.uid) <> 26 OR NEW.uid GLOB '*[^0-9A-HJ-KM-NP-TV-Z]*'
BEGIN
    SELECT RAISE(ABORT, 'items.uid 缺失或格式错误');
END`,
	`CREATE TRIGGER trg_items_uid_immutable
BEFORE UPDATE OF uid ON items
WHEN OLD.uid IS NOT NULL AND NEW.uid IS NOT OLD.uid
BEGIN
    SELECT RAISE(ABORT, 'items.uid 不可修改');
END`,
}

// legacyFixtureItem 描述一条测试旧库条目及其期望的导入结果。
type legacyFixtureItem struct {
	ID        int64
	UID       string
	Kind      model.AssetKind
	RelPath   string
	Title     string
	Note      string
	URL       string
	Body      string
	Tags      []string
	OCRText   string
	WantTier  model.AssetTier
	WantSpace model.ItemSpace
	External  bool
	Deleted   bool
}

// legacyFixture 描述一个构造好的真实旧库。
type legacyFixture struct {
	Root       string
	RealRoot   string
	DBPath     string
	LibraryUID string
	Items      []legacyFixtureItem
}

// newLegacyV3Library 构造一个真实 user_version=3 的旧库（含图片、OCR、标签、备注、link/note、X 帖与软删除行），
// 并保持连接打开：测试期间 -wal/-shm 确实存在，用来验证「只复制副本、旧库零写入」与「能读出未 checkpoint 的 WAL 数据」。
func newLegacyV3Library(t *testing.T, base string) (*sqlite.DB, legacyFixture) {
	t.Helper()
	root := filepath.Join(base, "旧资产库")
	metaDir := filepath.Join(root, libfs.MetaDirName)
	if err := os.MkdirAll(filepath.Join(root, "files"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(metaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0x0d, 'I', 'H', 'D', 'R', 1, 2, 3, 4}
	pdfBytes := []byte("%PDF-1.4\n旧论文原文 payload\n%%EOF")
	xBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 9, 9, 9, 9}
	if err := os.WriteFile(filepath.Join(root, "files", "海报.png"), pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sub", "论文.pdf"), pdfBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "files", "x-post.png"), xBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	libUID := identity.NewULID(time.UnixMilli(1733400000000))
	fx := legacyFixture{
		Root:       root,
		DBPath:     filepath.Join(metaDir, "assetry.sqlite"),
		LibraryUID: libUID,
		Items: []legacyFixtureItem{
			{ID: 1, UID: identity.NewULID(time.UnixMilli(1733400001000)), Kind: model.AssetKindImage, RelPath: "files/海报.png", Title: "海报设计稿", Note: "封面排版参考", Tags: []string{"设计", "排版"}, OCRText: "端侧识字：主标题 680pt", WantTier: model.AssetTierAsset, WantSpace: model.ItemSpaceMount},
			{ID: 2, UID: identity.NewULID(time.UnixMilli(1733400002000)), Kind: model.AssetKindPDF, RelPath: "sub/论文.pdf", Title: "论文原文", Tags: []string{"科研"}, WantTier: model.AssetTierAsset, WantSpace: model.ItemSpaceMount},
			{ID: 3, UID: identity.NewULID(time.UnixMilli(1733400003000)), Kind: model.AssetKindLink, Title: "值得一看的网页", URL: "https://example.com/post", Note: "链接备注", Tags: []string{"收藏"}, WantSpace: model.ItemSpaceCollection},
			{ID: 4, UID: identity.NewULID(time.UnixMilli(1733400004000)), Kind: model.AssetKindNote, Title: "纯文本笔记", Body: "一条纯文本笔记内容", Note: "纯文本笔记", Tags: []string{"笔记"}, WantSpace: model.ItemSpaceCollection},
			{ID: 5, UID: identity.NewULID(time.UnixMilli(1733400005000)), Kind: model.AssetKindImage, RelPath: "files/x-post.png", Title: "X 帖配图", Tags: []string{"X收藏"}, External: true, WantSpace: model.ItemSpaceCollection},
			{ID: 6, UID: identity.NewULID(time.UnixMilli(1733400006000)), Kind: model.AssetKindNote, Title: "已删除的旧笔记", Body: "已删除内容", Deleted: true, WantSpace: model.ItemSpaceCollection},
		},
	}

	ctx := context.Background()
	db, err := sqlite.Open(ctx, fx.DBPath, sqlite.OpenOptions{BusyTimeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("打开旧库夹具失败: %v", err)
	}
	cleanup := func() {
		_ = db.Close()
	}
	for _, stmt := range legacyV1DDL {
		if _, err := db.Execute(ctx, stmt); err != nil {
			cleanup()
			t.Fatalf("创建 V1 表失败 (%s): %v", stmt, err)
		}
	}
	for _, stmt := range legacyV2DDL {
		if _, err := db.Execute(ctx, stmt); err != nil {
			cleanup()
			t.Fatalf("执行 V2 增量失败 (%s): %v", stmt, err)
		}
	}
	for _, stmt := range legacyV3DDL {
		if _, err := db.Execute(ctx, stmt); err != nil {
			cleanup()
			t.Fatalf("执行 V3 增量失败 (%s): %v", stmt, err)
		}
	}
	if _, err := db.Execute(ctx, `INSERT INTO meta(key, value) VALUES ('library_uid', ?)`, libUID); err != nil {
		cleanup()
		t.Fatalf("写入旧库 library_uid 失败: %v", err)
	}
	if _, err := db.Execute(ctx, `PRAGMA user_version = 3`); err != nil {
		cleanup()
		t.Fatalf("写入旧库 user_version 失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(metaDir, libfs.LibraryIDFileName), []byte(libUID+"\n"), 0o644); err != nil {
		cleanup()
		t.Fatal(err)
	}
	if err := schema.ApplyConnectionPragmas(ctx, db); err != nil {
		cleanup()
		t.Fatalf("设置旧库 WAL 模式失败: %v", err)
	}

	stmts := make([]sqlite.Statement, 0, 32)
	for _, item := range fx.Items {
		size := int64(0)
		mtime := any(nil)
		sha := ""
		if item.RelPath != "" {
			full := filepath.Join(root, filepath.FromSlash(item.RelPath))
			info, statErr := os.Stat(full)
			if statErr != nil {
				cleanup()
				t.Fatalf("旧库夹具缺少文件 %s: %v", full, statErr)
			}
			size = info.Size()
			mtime = info.ModTime().UnixMilli()
			sha = sha256Hex(t, full)
		}
		var deletedAt any
		if item.Deleted {
			deletedAt = int64(1733400900000)
		}
		ocrStatus := "not_applicable"
		if item.Kind == model.AssetKindImage {
			ocrStatus = "ready"
		}
		extSource, extID, extMeta := any(nil), any(nil), any(nil)
		if item.External {
			extSource = model.ExternalSourceXBookmark
			extID = "1733400000000#1"
			extMeta = `{"kind":"image","text":"X 帖子正文：旧库迁移讨论","author":{"name":"秋老师","handle":"qiulaoshi"}}`
		}
		stmts = append(stmts, sqlite.Statement{
			SQL: `INSERT INTO items (uid, kind, storage, rel_path, name, ext, size, mtime, sha256, url, body, note, created_at, updated_at, deleted_at, missing, ocr_status, thumb_status, external_source, external_id, external_meta)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, 'pending', ?, ?, ?)`,
			Args: []any{
				item.UID, string(item.Kind), itemStorage(item), nullableFixture(item.RelPath), item.Title,
				nullableFixture(filepath.Ext(item.RelPath)), size, mtime, nullableFixture(sha),
				nullableFixture(item.URL), nullableFixture(item.Body), nullableFixture(item.Note),
				1733400000000 + item.ID*1000, 1733400000000 + item.ID*1000, deletedAt,
				ocrStatus, extSource, extID, extMeta,
			},
		})
		if item.Deleted {
			continue
		}
		for _, tag := range item.Tags {
			stmts = append(stmts,
				sqlite.Statement{SQL: `INSERT INTO tags(name) VALUES (?)`, Args: []any{tag}},
				sqlite.Statement{
					SQL:  `INSERT INTO item_tags(item_id, tag_id) SELECT (SELECT id FROM items WHERE uid = ?), (SELECT id FROM tags WHERE name = ?)`,
					Args: []any{item.UID, tag},
				},
			)
		}
		if item.OCRText != "" {
			stmts = append(stmts, sqlite.Statement{
				SQL:  `INSERT INTO ocr_text(item_id, text) VALUES ((SELECT id FROM items WHERE uid = ?), ?)`,
				Args: []any{item.UID, item.OCRText},
			})
		}
		stmts = append(stmts, sqlite.Statement{
			SQL:  `INSERT INTO items_fts(rowid, body) VALUES ((SELECT id FROM items WHERE uid = ?), ?)`,
			Args: []any{item.UID, schema.BuildItemFTSBody(model.AssetItem{Title: item.Title, Note: item.Note, Tags: item.Tags, OCR: model.OCRStatus{Kind: model.OCRStatusReady, Text: item.OCRText}}, item.Body)},
		})
	}
	// 先 checkpoint 成完整主库，再追加一条真实行：此时 -wal 非空，用于验证副本能读出未 checkpoint 的数据且旧库零改动。
	if _, err := db.Transaction(ctx, stmts); err != nil {
		cleanup()
		t.Fatalf("写入旧库夹具数据失败: %v", err)
	}
	if _, err := db.Query(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		cleanup()
		t.Fatalf("旧库夹具 checkpoint 失败: %v", err)
	}
	if _, err := db.Execute(ctx, `UPDATE items SET note = note || '（WAL 追加）' WHERE uid = ?`, fx.Items[0].UID); err != nil {
		cleanup()
		t.Fatalf("旧库夹具追加 WAL 写入失败: %v", err)
	}
	return db, fx
}

// newLegacyV2Library 构造一个真实 user_version=2 的老库（没有 uid 列、没有 meta.library_uid、没有 library-id 文件）。
func newLegacyV2Library(t *testing.T, base string) (*sqlite.DB, legacyFixture) {
	t.Helper()
	root := filepath.Join(base, "老V2库")
	metaDir := filepath.Join(root, libfs.MetaDirName)
	if err := os.MkdirAll(filepath.Join(root, "files"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(metaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	imgBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 7, 7, 7}
	if err := os.WriteFile(filepath.Join(root, "files", "老图片.png"), imgBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(root, "files", "老图片.png"))
	if err != nil {
		t.Fatal(err)
	}
	fx := legacyFixture{
		Root:   root,
		DBPath: filepath.Join(metaDir, "assetry.sqlite"),
		Items: []legacyFixtureItem{
			{ID: 1, Kind: model.AssetKindImage, RelPath: "files/老图片.png", Title: "老图片", Note: "V2 时代的图片备注", Tags: []string{"旧"}, OCRText: "V2 识字正文", WantTier: model.AssetTierAsset, WantSpace: model.ItemSpaceMount},
			{ID: 2, Kind: model.AssetKindLink, Title: "V2 链接", URL: "https://example.com/v2", WantSpace: model.ItemSpaceCollection},
		},
	}
	ctx := context.Background()
	db, err := sqlite.Open(ctx, fx.DBPath, sqlite.OpenOptions{BusyTimeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("打开 V2 夹具失败: %v", err)
	}
	for _, stmt := range legacyV1DDL {
		if _, err := db.Execute(ctx, stmt); err != nil {
			_ = db.Close()
			t.Fatalf("创建 V1 表失败: %v", err)
		}
	}
	for _, stmt := range legacyV2DDL {
		if _, err := db.Execute(ctx, stmt); err != nil {
			_ = db.Close()
			t.Fatalf("执行 V2 增量失败: %v", err)
		}
	}
	if _, err := db.Execute(ctx, `PRAGMA user_version = 2`); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := schema.ApplyConnectionPragmas(ctx, db); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	stmts := []sqlite.Statement{
		{SQL: `INSERT INTO items (kind, storage, rel_path, name, ext, size, mtime, sha256, note, created_at, updated_at, ocr_status, thumb_status)
VALUES ('image', 'managed', 'files/老图片.png', '老图片', '.png', ?, ?, ?, 'V2 时代的图片备注', 1733400000000, 1733400000000, 'ready', 'pending')`,
			Args: []any{info.Size(), info.ModTime().UnixMilli(), sha256Hex(t, filepath.Join(root, "files", "老图片.png"))}},
		{SQL: `INSERT INTO items (kind, name, url, created_at, updated_at, ocr_status, thumb_status)
VALUES ('link', 'V2 链接', 'https://example.com/v2', 1733400001000, 1733400001000, 'not_applicable', 'pending')`},
		{SQL: `INSERT INTO tags(name) VALUES ('旧')`},
		{SQL: `INSERT INTO item_tags(item_id, tag_id) SELECT 1, (SELECT id FROM tags WHERE name = '旧')`},
		{SQL: `INSERT INTO ocr_text(item_id, text) VALUES (1, 'V2 识字正文')`},
		{SQL: `INSERT INTO items_fts(rowid, body) VALUES (1, '老图片 V2 识字正文')`},
		{SQL: `INSERT INTO items_fts(rowid, body) VALUES (2, 'V2 链接')`},
	}
	if _, err := db.Transaction(ctx, stmts); err != nil {
		_ = db.Close()
		t.Fatalf("写入 V2 夹具数据失败: %v", err)
	}
	return db, fx
}

func itemStorage(item legacyFixtureItem) any {
	if item.RelPath == "" {
		return nil
	}
	return "managed"
}

func nullableFixture(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func sha256Hex(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// legacyFileState 记录旧库目录下每个条目（文件与目录）的字节哈希与 mtime，用于 100% 零写入断言。
type legacyFileState struct {
	IsDir bool
	SHA   string
	Size  int64
	MTime int64
	Mode  os.FileMode
}

func snapshotLegacyDir(t *testing.T, root string) map[string]legacyFileState {
	t.Helper()
	out := make(map[string]legacyFileState)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			return infoErr
		}
		state := legacyFileState{IsDir: d.IsDir(), Size: info.Size(), MTime: info.ModTime().UnixNano(), Mode: info.Mode().Perm()}
		if !d.IsDir() {
			sum, sumErr := libfs.Sha256File(path)
			if sumErr != nil {
				return sumErr
			}
			state.SHA = sum
		}
		out[rel] = state
		return nil
	})
	if err != nil {
		t.Fatalf("记录旧库目录指纹失败: %v", err)
	}
	return out
}

func assertLegacyDirUnchanged(t *testing.T, before map[string]legacyFileState, after map[string]legacyFileState, stage string) {
	t.Helper()
	if len(before) != len(after) {
		t.Fatalf("%s 后旧库目录条目数变化：before=%d after=%d（新增/删除：%v）", stage, len(before), len(after), diffKeys(before, after))
	}
	for rel, want := range before {
		got, ok := after[rel]
		if !ok {
			t.Fatalf("%s 后旧库条目消失: %s", stage, rel)
		}
		if got != want {
			t.Fatalf("%s 后旧库条目发生变化: %s\n before=%+v\n after =%+v", stage, rel, want, got)
		}
	}
	for rel := range after {
		if _, ok := before[rel]; !ok {
			t.Fatalf("%s 后旧库出现新增条目: %s", stage, rel)
		}
	}
}

func diffKeys(before, after map[string]legacyFileState) []string {
	var diff []string
	for rel := range before {
		if _, ok := after[rel]; !ok {
			diff = append(diff, "-"+rel)
		}
	}
	for rel := range after {
		if _, ok := before[rel]; !ok {
			diff = append(diff, "+"+rel)
		}
	}
	return diff
}

func TestLegacyImportV3PreviewImportZeroWriteAndURI(t *testing.T) {
	base := t.TempDir()
	legacyDB, fx := newLegacyV3Library(t, base)
	defer legacyDB.Close()

	store := NewLibraryStore()
	hubDir := filepath.Join(base, "assetry-hub")
	if err := store.OpenHub(hubDir); err != nil {
		t.Fatalf("OpenHub 失败: %v", err)
	}
	defer store.Close()

	pointerPath := filepath.Join(base, "config", "assetry", "last-library.json")
	store.SetLibraryPointerPath(pointerPath)
	if err := appconfig.SaveLibraryPointer(pointerPath, fx.Root, time.Now()); err != nil {
		t.Fatal(err)
	}
	realLegacy, err := libfs.EvalRealPath(fx.Root)
	if err != nil {
		t.Fatal(err)
	}
	detected, ok := store.DetectPendingLegacyLibrary()
	if !ok || detected != realLegacy {
		t.Fatalf("DetectPendingLegacyLibrary 未命中旧库: got=%q ok=%v want=%q", detected, ok, realLegacy)
	}

	before := snapshotLegacyDir(t, fx.Root)
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, exists := before[".assetry/assetry.sqlite"+suffix]; !exists {
			t.Fatalf("夹具前置条件不成立：旧库应存在未 checkpoint 的 %s 文件", suffix)
		}
	}

	preview, err := store.PreviewLegacyLibrary(fx.Root)
	if err != nil {
		t.Fatalf("PreviewLegacyLibrary 失败: %v", err)
	}
	if preview.LegacyLibraryUID != fx.LibraryUID {
		t.Fatalf("旧库身份解析错误: got=%s want=%s", preview.LegacyLibraryUID, fx.LibraryUID)
	}
	if preview.TotalItems != 5 || preview.AssetCount != 2 || preview.CollectionCount != 3 {
		t.Fatalf("预演计数不符: total=%d asset=%d collection=%d", preview.TotalItems, preview.AssetCount, preview.CollectionCount)
	}
	if preview.OCRCount != 1 {
		t.Fatalf("预演 OCR 计数不符: got=%d want=1", preview.OCRCount)
	}
	if preview.TagCount != 6 {
		t.Fatalf("预演标签计数不符: got=%d want=6 (%v)", preview.TagCount, preview.Samples)
	}
	if len(preview.Samples) != 5 || len(preview.Samples) > 5 {
		t.Fatalf("预演样本必须最多 5 条且恰好覆盖 5 条活跃条目: got=%d", len(preview.Samples))
	}
	if preview.AlreadyImported {
		t.Fatal("尚未导入时 AlreadyImported 必须为 false")
	}
	first := preview.Samples[0]
	if first.UID != fx.Items[0].UID || first.NewSpace != model.ItemSpaceMount || first.NewTier != model.AssetTierAsset || !first.HasOCR {
		t.Fatalf("首条样本前后对比不符: %+v", first)
	}
	if first.OldPath != "files/海报.png" || first.Title != "海报设计稿" {
		t.Fatalf("首条样本路径/标题不符: %+v", first)
	}
	linkSample := preview.Samples[2]
	if linkSample.NewSpace != model.ItemSpaceCollection || linkSample.NewTier != "" {
		t.Fatalf("link 样本必须归收藏夹且无资产阶段: %+v", linkSample)
	}

	assertLegacyDirUnchanged(t, before, snapshotLegacyDir(t, fx.Root), "PreviewLegacyLibrary")

	result, err := store.ImportLegacyLibrary(fx.Root, "旧资产库")
	if err != nil {
		t.Fatalf("ImportLegacyLibrary 失败: %v", err)
	}
	assertLegacyDirUnchanged(t, before, snapshotLegacyDir(t, fx.Root), "ImportLegacyLibrary")

	if result.ImportedItems != 5 || result.AssetCount != 2 || result.CollectionCount != 3 || result.SkippedItems != 1 {
		t.Fatalf("导入结果计数不符: %+v", result)
	}
	mount := result.Mount
	if mount.Kind != model.MountKindLegacyLibrary ||
		mount.DefaultTier != model.MountDefaultTierAsset ||
		mount.Template != model.MountTemplateGallery ||
		mount.Capability != model.MountCapabilityReadWrite ||
		mount.LegacyLibraryUID != fx.LibraryUID ||
		mount.RootPath != realLegacy {
		t.Fatalf("旧库挂载登记字段不符: %+v", mount)
	}
	if _, statErr := os.Stat(filepath.Join(fx.Root, "files", "海报.png")); statErr != nil {
		t.Fatalf("导入绝不能搬移旧库原文件: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(fx.Root, libfs.MetaDirName, "hub.sqlite")); !os.IsNotExist(statErr) {
		t.Fatalf("绝不能往旧库里写 Hub 数据库")
	}

	for _, want := range fx.Items {
		if want.Deleted {
			if _, found := store.ItemByUID(want.UID); found {
				t.Fatalf("软删除条目不应被导入: %s", want.UID)
			}
			continue
		}
		got, found := store.ItemByUID(want.UID)
		if !found {
			t.Fatalf("导入后按原 uid 找不到条目: %s", want.UID)
		}
		if got.Title != want.Title || got.Kind != want.Kind || got.Space != want.WantSpace || got.MountUID != mount.UID {
			t.Fatalf("条目基础字段不一致: got=%+v want=%+v", got, want)
		}
		if got.AssetTier != want.WantTier {
			t.Fatalf("条目资产阶段不一致: uid=%s got=%q want=%q", want.UID, got.AssetTier, want.WantTier)
		}
		if want.Note != "" {
			// 首条备注被「未 checkpoint 的 WAL 追加」过：导入必须读到 WAL 里的最新已提交数据
			wantNote := want.Note
			if want.UID == fx.Items[0].UID {
				wantNote += "（WAL 追加）"
			}
			if got.Note != wantNote {
				t.Fatalf("条目备注未保留: uid=%s got=%q want=%q", want.UID, got.Note, wantNote)
			}
		}
		if len(want.Tags) > 0 {
			gotTags := append([]string(nil), got.Tags...)
			wantTags := append([]string(nil), want.Tags...)
			sort.Strings(gotTags)
			sort.Strings(wantTags)
			if strings.Join(gotTags, ",") != strings.Join(wantTags, ",") {
				t.Fatalf("条目标签未保留: uid=%s got=%v want=%v", want.UID, gotTags, wantTags)
			}
		}
		if want.OCRText != "" {
			if got.OCR.Kind != model.OCRStatusReady || got.OCR.Text != want.OCRText {
				t.Fatalf("OCR 正文未保留: uid=%s got=%+v want=%q", want.UID, got.OCR, want.OCRText)
			}
		}
		if want.RelPath != "" {
			if got.RelativePath != want.RelPath {
				t.Fatalf("相对路径未保留: uid=%s got=%q want=%q", want.UID, got.RelativePath, want.RelPath)
			}
			wantAbs := filepath.Join(realLegacy, filepath.FromSlash(want.RelPath))
			if got.LocalFilePath != wantAbs {
				t.Fatalf("条目绝对路径未指向旧库原文件: uid=%s got=%q want=%q", want.UID, got.LocalFilePath, wantAbs)
			}
			if got.FileHealth.Missing {
				t.Fatalf("旧库原文件存在时条目不应标记缺失: %s", want.UID)
			}
		}
		if want.External {
			if got.ExternalSource != model.ExternalSourceXBookmark || got.ExternalID != "1733400000000#1" {
				t.Fatalf("X 帖外部来源字段未保留: %+v", got)
			}
			if got.ExternalPostText == "" {
				t.Fatalf("X 帖正文未从 external_meta 还原: %+v", got)
			}
		}
	}

	// 旧 URI 别名解析：assetry://<旧 library_uid>/<uid> 必须命中导入条目
	oldURI, err := identity.AssetURI(fx.LibraryUID, fx.Items[0].UID)
	if err != nil {
		t.Fatal(err)
	}
	if hit, found := store.ItemByURI(oldURI); !found || hit.UID != fx.Items[0].UID {
		t.Fatalf("旧 URI 未命中导入条目: %s", oldURI)
	}

	// 导入的笔记正文/OCR 必须进入 FTS：中文检索能命中
	hits := store.FilterItems(model.ItemQuery{Text: "端侧识字"})
	foundOCR := false
	for _, hit := range hits {
		if hit.UID == fx.Items[0].UID {
			foundOCR = true
		}
	}
	if !foundOCR {
		t.Fatalf("导入条目的 OCR 正文未进入全文检索: %+v", hits)
	}

	// 幂等：二次导入必须被拒绝，挂载与条目数量不变
	mountCount := len(store.Mounts())
	itemCount := len(store.Items())
	if _, err := store.ImportLegacyLibrary(fx.Root, ""); err == nil {
		t.Fatal("重复导入必须被拒绝")
	}
	assertLegacyDirUnchanged(t, before, snapshotLegacyDir(t, fx.Root), "重复导入被拒绝")
	if len(store.Mounts()) != mountCount || len(store.Items()) != itemCount {
		t.Fatalf("重复导入被拒绝后不得改动挂载或条目: mounts=%d items=%d", len(store.Mounts()), len(store.Items()))
	}
	if _, ok := store.DetectPendingLegacyLibrary(); ok {
		t.Fatal("导入完成后不应再提示待导入旧库")
	}
}

func TestLegacyImportV2DeterministicUIDFallback(t *testing.T) {
	base := t.TempDir()
	legacyDB, fx := newLegacyV2Library(t, base)
	defer legacyDB.Close()

	store := NewLibraryStore()
	if err := store.OpenHub(filepath.Join(base, "hub")); err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	realLegacy, err := libfs.EvalRealPath(fx.Root)
	if err != nil {
		t.Fatal(err)
	}
	wantLibUID := identity.DeterministicULID("assetry-legacy-library", 0, "legacy-library:"+realLegacy)

	before := snapshotLegacyDir(t, fx.Root)
	preview, err := store.PreviewLegacyLibrary(fx.Root)
	if err != nil {
		t.Fatalf("V2 旧库预演失败: %v", err)
	}
	if preview.LegacyLibraryUID != wantLibUID {
		t.Fatalf("V2 旧库身份应按真实路径确定性派生: got=%s want=%s", preview.LegacyLibraryUID, wantLibUID)
	}
	assertLegacyDirUnchanged(t, before, snapshotLegacyDir(t, fx.Root), "V2 PreviewLegacyLibrary")

	result, err := store.ImportLegacyLibrary(fx.Root, "老V2库")
	if err != nil {
		t.Fatalf("V2 旧库导入失败: %v", err)
	}
	assertLegacyDirUnchanged(t, before, snapshotLegacyDir(t, fx.Root), "V2 ImportLegacyLibrary")
	if result.ImportedItems != 2 || result.AssetCount != 1 || result.CollectionCount != 1 {
		t.Fatalf("V2 导入计数不符: %+v", result)
	}

	// 老库没有 uid：按库身份 + 行号确定性派生，预演与导入必须一致
	wantImageUID := identity.DeterministicULID("assetry-legacy-import", 1733400000000, fmt.Sprintf("legacy-item|%s|%d", wantLibUID, 1))
	if preview.Samples[0].UID != wantImageUID {
		t.Fatalf("V2 预演样本 uid 与导入派生不一致: got=%s want=%s", preview.Samples[0].UID, wantImageUID)
	}
	img, found := store.ItemByUID(wantImageUID)
	if !found {
		t.Fatalf("V2 导入条目未按确定性 uid 落库: %s", wantImageUID)
	}
	if img.RelativePath != "files/老图片.png" || img.OCR.Text != "V2 识字正文" || strings.Join(img.Tags, ",") != "旧" {
		t.Fatalf("V2 导入条目事实不完整: %+v", img)
	}
	uri, err := identity.AssetURI(wantLibUID, wantImageUID)
	if err != nil {
		t.Fatal(err)
	}
	if hit, ok := store.ItemByURI(uri); !ok || hit.UID != wantImageUID {
		t.Fatalf("V2 旧 URI 未命中导入条目: %s", uri)
	}
}
