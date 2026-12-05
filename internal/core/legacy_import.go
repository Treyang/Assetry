package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"assetry/internal/core/appconfig"
	"assetry/internal/core/identity"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"github.com/egoist/mygo/plugins/sqlite"
)

// legacyImportSampleLimit 是旧库预演的样本上限（014 拍板：≤5 条前后对比）。
const legacyImportSampleLimit = 5

// legacyImportDisplayName 是导入为挂载时的默认展示名。
const legacyImportDisplayName = "旧资产库"

// LegacyImportSample 描述一条旧库条目导入前后的对比事实（预演只用，绝不写旧库）。
type LegacyImportSample struct {
	UID      string
	Title    string
	Kind     model.AssetKind
	OldPath  string
	NewSpace model.ItemSpace
	NewTier  model.AssetTier
	Tags     []string
	HasOCR   bool
}

// LegacyImportPreview 是旧 V3 资产库的只读预演结果。
type LegacyImportPreview struct {
	LegacyDir        string
	DisplayName      string
	LegacyLibraryUID string
	TotalItems       int
	AssetCount       int
	CollectionCount  int
	TagCount         int
	OCRCount         int
	AlreadyImported  bool
	Samples          []LegacyImportSample // 最多 5 条样本前后对比
}

// LegacyImportResult 是一次旧库只读导入的落库结果。
type LegacyImportResult struct {
	Mount           model.Mount
	ImportedItems   int
	AssetCount      int
	CollectionCount int
	SkippedItems    int
}

// DetectPendingLegacyLibrary 检测启动时是否需要提示导入旧版单库资产库：
// 仅在 Hub 模式、已注入 last-library.json 指针、指针指向的旧库存在且尚未导入时返回 (真实路径, true)。
// 本方法只做文件存在性/路径关系检查，绝不打开旧库 SQLite（避免产生任何 -wal/-shm 写入）。
func (s *LibraryStore) DetectPendingLegacyLibrary() (string, bool) {
	if s == nil || !s.hubMode || s.libraryPointerPath == "" || s.CurrentLocation == nil {
		return "", false
	}
	root, ok, err := appconfig.LoadLibraryPointer(s.libraryPointerPath)
	if err != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("读取旧资产库指针失败：%v", err))
		return "", false
	}
	if !ok {
		return "", false
	}
	legacyLoc := libfs.NewLibraryLocation(root)
	if info, statErr := os.Stat(legacyLoc.RootPath); statErr != nil || !info.IsDir() {
		return "", false
	}
	dbInfo, statErr := os.Stat(legacyLoc.DatabasePath())
	if statErr != nil || dbInfo.IsDir() || dbInfo.Size() == 0 {
		return "", false
	}
	realRoot, err := libfs.EvalRealPath(legacyLoc.RootPath)
	if err != nil {
		return "", false
	}
	if s.HubDataDir() != "" {
		overlap, overlapErr := libfs.PathsOverlapOrNested(realRoot, s.HubDataDir())
		if overlapErr != nil || overlap {
			return "", false
		}
	}
	if s.legacyLibraryAlreadyImported(realRoot, s.legacyLibraryUIDHint(legacyLoc)) {
		return "", false
	}
	return realRoot, true
}

// PreviewLegacyLibrary 只读预演旧版单库资产库，返回计数与 ≤5 条样本前后对比。
//
// 绝对零写入保证：先把旧库 assetry.sqlite（以及存在的 -wal/-shm/-journal）完整复制到
// Hub 的 .assetry/tmp/legacy-read-* 临时目录，只对副本打开 SQLite，读完即删；
// 旧库目录下所有文件的字节与 mtime 从头到尾不被改动（也不会多出 -wal/-shm）。
func (s *LibraryStore) PreviewLegacyLibrary(legacyDir string) (LegacyImportPreview, error) {
	if s == nil || !s.hubMode {
		return LegacyImportPreview{}, fmt.Errorf("旧资产库预演仅在统一数据目录模式（Hub）下可用")
	}
	if s.CurrentLocation == nil {
		return LegacyImportPreview{}, fmt.Errorf("数据目录尚未打开，无法预演旧资产库")
	}
	snapshot, err := s.loadLegacyLibrarySnapshot(legacyDir)
	if err != nil {
		return LegacyImportPreview{}, err
	}
	return s.buildLegacyPreview(snapshot), nil
}

// ImportLegacyLibrary 把旧版单库资产库以 kind=legacy_library 挂载导入当前 Hub：
// 旧库文件零搬移零改动（rel_path 原样有效），单事务写入 mounts 与全部条目/标签/OCR/FTS，
// 保留原 uid、标签、备注与 OCR；link/note 与 X 帖等收藏类条目归 space=collection。
func (s *LibraryStore) ImportLegacyLibrary(legacyDir string, displayName string) (LegacyImportResult, error) {
	if s == nil || !s.hubMode {
		return LegacyImportResult{}, fmt.Errorf("旧资产库导入仅在统一数据目录模式（Hub）下可用")
	}
	if s.CurrentLocation == nil || s.db == nil {
		return LegacyImportResult{}, fmt.Errorf("数据库尚未就绪，无法导入旧资产库")
	}
	if s.IsLibraryReadOnly {
		return LegacyImportResult{}, fmt.Errorf("当前处于只读保护模式，无法导入旧资产库")
	}

	snapshot, err := s.loadLegacyLibrarySnapshot(legacyDir)
	if err != nil {
		return LegacyImportResult{}, err
	}
	preview := s.buildLegacyPreview(snapshot)
	if preview.AlreadyImported {
		return LegacyImportResult{}, fmt.Errorf("旧资产库「%s」已导入，无需重复导入", preview.DisplayName)
	}

	existingRoots := make([]string, 0, len(s.mounts))
	for _, m := range s.mounts {
		if m.State == model.MountStateRemoved {
			continue
		}
		if strings.TrimSpace(m.RootPath) != "" {
			existingRoots = append(existingRoots, m.RootPath)
		}
	}
	// 只读校验：绝不在旧库目录内创建写探测文件（014 零写入红线）
	val, err := libfs.ValidateMountCandidateReadOnly(snapshot.legacyDir, s.HubDataDir(), existingRoots)
	if err != nil {
		return LegacyImportResult{}, fmt.Errorf("旧资产库挂载校验未通过：%w", err)
	}
	if sameRealPath(val.RealRootPath, s.HubDataDir()) {
		return LegacyImportResult{}, fmt.Errorf("旧资产库目录不能与数据目录相同")
	}

	name := strings.TrimSpace(displayName)
	if name == "" {
		name = legacyImportDisplayName
	}

	now := s.nowFn()
	nowMs := now.UnixMilli()
	mountUID := identity.NewULID(now)
	sortOrder := len(s.mounts) + 1

	stmts := []sqlite.Statement{{
		SQL: `INSERT INTO mounts (uid, kind, default_tier, template, capability, display_name, root_path, root_dev, root_inode, legacy_library_uid, state, sort_order, created_at, updated_at)
VALUES (?, 'legacy_library', 'asset', 'gallery', 'read_write', ?, ?, ?, ?, ?, 'online', ?, ?, ?)`,
		Args: []any{
			mountUID, name, val.RealRootPath, val.Dev, val.Inode,
			schema.NullableString(preview.LegacyLibraryUID), sortOrder, nowMs, nowMs,
		},
	}}

	assetCount, collectionCount := 0, 0
	for _, row := range snapshot.items {
		uid := row.resolveUID(preview.LegacyLibraryUID)
		tags := append([]string(nil), snapshot.tags[row.ID]...)
		ocrText := snapshot.ocr[row.ID]
		item := row.toAssetItem(uid, tags, ocrText)
		// 旧库原文件以原路径挂载进 Hub，统一记为 in_place，删除时必走二次确认（绝不绕过确认直接扔进废纸篓）
		if item.RelativePath != "" {
			item.Storage = "in_place"
		}
		space := model.ItemSpaceMount
		var tierArg any
		if row.isCollection(item) {
			space = model.ItemSpaceCollection
			collectionCount++
		} else {
			tierArg = string(model.AssetTierAsset)
			assetCount++
		}
		stmts = append(stmts, sqlite.Statement{
			SQL: `INSERT INTO items (kind, storage, rel_path, name, ext, size, mtime, inode, sha256, source_path, url, body, note, created_at, updated_at, missing, ocr_status, ocr_error, ocr_attempts, thumb_status, external_source, external_id, external_meta, uid, mount_id, space, asset_tier, tier_locked)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, (SELECT id FROM mounts WHERE uid = ?), ?, ?, 0)`,
			Args: []any{
				string(item.Kind), schema.NullableString(item.Storage), schema.NullableString(item.RelativePath), item.Title,
				schema.NullableString(item.Ext), row.Size, legacyNullableInt64(row.Mtime), legacyNullableInt64(row.Inode),
				schema.NullableString(row.Sha256), schema.NullableString(row.SourcePath), schema.NullableString(row.URL),
				schema.NullableString(row.Body), schema.NullableString(row.Note),
				row.CreatedAt, legacyUpdatedAt(row), row.Missing,
				string(item.OCR.Kind), schema.NullableString(item.OCR.Error), item.OCR.Attempts,
				string(item.ThumbStatus), schema.NullableString(row.ExternalSource), schema.NullableString(row.ExternalID),
				schema.NullableString(row.ExternalMeta), uid, mountUID, string(space), tierArg,
			},
		})
		for _, tag := range tags {
			stmts = append(stmts,
				sqlite.Statement{SQL: `INSERT OR IGNORE INTO tags(name) VALUES (?)`, Args: []any{tag}},
				sqlite.Statement{
					SQL:  `INSERT OR IGNORE INTO item_tags(item_id, tag_id) SELECT (SELECT id FROM items WHERE uid = ?), (SELECT id FROM tags WHERE name = ?)`,
					Args: []any{uid, tag},
				},
			)
		}
		if strings.TrimSpace(ocrText) != "" {
			stmts = append(stmts, sqlite.Statement{
				SQL:  `INSERT OR REPLACE INTO ocr_text(item_id, text) VALUES ((SELECT id FROM items WHERE uid = ?), ?)`,
				Args: []any{uid, ocrText},
			})
		}
		stmts = append(stmts, sqlite.Statement{
			SQL:  `INSERT INTO items_fts(rowid, body) VALUES ((SELECT id FROM items WHERE uid = ?), ?)`,
			Args: []any{uid, schema.BuildItemFTSBody(item, row.Body)},
		})
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return LegacyImportResult{}, fmt.Errorf("导入旧资产库失败（事务已整体回滚，旧库文件未被改动）：%w", err)
	}

	if err := s.reloadMountsFromDB(ctx); err != nil {
		return LegacyImportResult{}, fmt.Errorf("导入成功但重载挂载列表失败：%w", err)
	}
	mount, ok := s.mountByLegacyLibraryUID(preview.LegacyLibraryUID)
	if !ok {
		return LegacyImportResult{}, fmt.Errorf("导入成功但找不到新建的旧资产库挂载，请重新打开数据目录后重试")
	}
	if err := s.reloadItemsFromDB(); err != nil {
		return LegacyImportResult{}, fmt.Errorf("导入成功但重载条目失败：%w", err)
	}
	s.invalidateSearchCache()
	s.notifyMain(model.NoticeInfo, fmt.Sprintf("已导入旧资产库「%s」：%d 条内容（含 %d 条收藏夹条目）", name, len(snapshot.items), collectionCount))
	return LegacyImportResult{
		Mount:           mount,
		ImportedItems:   len(snapshot.items),
		AssetCount:      assetCount,
		CollectionCount: collectionCount,
		SkippedItems:    snapshot.deletedCount,
	}, nil
}

// legacyLibrarySnapshot 是从旧库临时副本读出的全量事实（旧库本体零写入）。
type legacyLibrarySnapshot struct {
	legacyDir    string
	libraryUID   string
	items        []legacyItemRow
	tags         map[int64][]string
	ocr          map[int64]string
	deletedCount int
}

// legacyItemRow 是旧库 items 表一行的事实字段（按列名读取，天然兼容 V1/V2/V3 结构差异）。
type legacyItemRow struct {
	ID             int64
	UID            string
	Kind           string
	Storage        string
	RelPath        string
	Name           string
	Ext            string
	Size           int64
	Mtime          int64
	Inode          int64
	Sha256         string
	SourcePath     string
	URL            string
	Body           string
	Note           string
	CreatedAt      int64
	UpdatedAt      int64
	Deleted        bool
	Missing        int64
	OCRStatus      string
	OCRError       string
	OCRAttempts    int64
	ThumbStatus    string
	ExternalSource string
	ExternalID     string
	ExternalMeta   string
}

// buildLegacyPreview 依据快照计算预览事实（样本最多 5 条）。
func (s *LibraryStore) buildLegacyPreview(snapshot legacyLibrarySnapshot) LegacyImportPreview {
	preview := LegacyImportPreview{
		LegacyDir:        snapshot.legacyDir,
		DisplayName:      filepath.Base(snapshot.legacyDir),
		LegacyLibraryUID: snapshot.libraryUID,
		TotalItems:       len(snapshot.items),
		AlreadyImported:  s.legacyLibraryAlreadyImported(snapshot.legacyDir, snapshot.libraryUID),
	}
	tagSet := make(map[string]bool)
	for _, row := range snapshot.items {
		uid := row.resolveUID(snapshot.libraryUID)
		tags := snapshot.tags[row.ID]
		ocrText := snapshot.ocr[row.ID]
		item := row.toAssetItem(uid, tags, ocrText)
		collection := row.isCollection(item)
		if collection {
			preview.CollectionCount++
		} else {
			preview.AssetCount++
		}
		if strings.TrimSpace(ocrText) != "" {
			preview.OCRCount++
		}
		for _, tag := range tags {
			tagSet[tag] = true
		}
		if len(preview.Samples) >= legacyImportSampleLimit {
			continue
		}
		sample := LegacyImportSample{
			UID:      uid,
			Title:    row.Name,
			Kind:     model.AssetKind(row.Kind),
			OldPath:  row.RelPath,
			NewSpace: model.ItemSpaceMount,
			Tags:     append([]string(nil), tags...),
			HasOCR:   strings.TrimSpace(ocrText) != "",
		}
		if sample.OldPath == "" {
			sample.OldPath = row.URL
		}
		if collection {
			sample.NewSpace = model.ItemSpaceCollection
		} else {
			sample.NewTier = model.AssetTierAsset
		}
		preview.Samples = append(preview.Samples, sample)
	}
	preview.TagCount = len(tagSet)
	return preview
}

// loadLegacyLibrarySnapshot 把旧库复制到 Hub 临时目录后只读走查：读完全部事实即删除副本。
func (s *LibraryStore) loadLegacyLibrarySnapshot(legacyDir string) (legacyLibrarySnapshot, error) {
	trimmed := strings.TrimSpace(legacyDir)
	if trimmed == "" {
		return legacyLibrarySnapshot{}, fmt.Errorf("旧资产库目录为空")
	}
	info, err := os.Stat(trimmed)
	if err != nil {
		if os.IsNotExist(err) {
			return legacyLibrarySnapshot{}, fmt.Errorf("旧资产库目录不存在: %s", trimmed)
		}
		return legacyLibrarySnapshot{}, fmt.Errorf("读取旧资产库目录失败: %w", err)
	}
	if !info.IsDir() {
		return legacyLibrarySnapshot{}, fmt.Errorf("旧资产库路径不是文件夹: %s", trimmed)
	}
	realRoot, err := libfs.EvalRealPath(trimmed)
	if err != nil {
		return legacyLibrarySnapshot{}, fmt.Errorf("解析旧资产库真实路径失败: %w", err)
	}
	legacyLoc := libfs.NewLibraryLocation(realRoot)
	dbInfo, err := os.Stat(legacyLoc.DatabasePath())
	if err != nil {
		if os.IsNotExist(err) {
			return legacyLibrarySnapshot{}, fmt.Errorf("目录「%s」不是旧版资产库（缺少 %s）", filepath.Base(realRoot), filepath.Join(libfs.MetaDirName, "assetry.sqlite"))
		}
		return legacyLibrarySnapshot{}, fmt.Errorf("读取旧资产库数据库失败: %w", err)
	}
	if dbInfo.IsDir() || dbInfo.Size() == 0 {
		return legacyLibrarySnapshot{}, fmt.Errorf("旧资产库数据库文件异常（为空或不是文件）: %s", legacyLoc.DatabasePath())
	}

	stageDir, err := s.stageLegacyLibraryFiles(legacyLoc)
	if err != nil {
		return legacyLibrarySnapshot{}, err
	}
	defer func() {
		_ = os.RemoveAll(stageDir)
	}()
	stagedDB := filepath.Join(stageDir, filepath.Base(legacyLoc.DatabasePath()))
	return s.readLegacyLibrarySnapshot(stagedDB, legacyLoc, realRoot)
}

// stageLegacyLibraryFiles 把旧库主文件与附属日志完整复制到临时目录，返回临时目录。
// 复制只读取旧库文件，绝不打开旧库 SQLite，也绝不在旧库目录写入任何内容。
func (s *LibraryStore) stageLegacyLibraryFiles(legacyLoc libfs.LibraryLocation) (string, error) {
	if s.CurrentLocation == nil {
		return "", fmt.Errorf("数据目录尚未打开，无法创建旧库只读副本")
	}
	tmpRoot := s.CurrentLocation.TmpDirPath()
	if err := os.MkdirAll(tmpRoot, 0o755); err != nil {
		return "", fmt.Errorf("创建旧库只读副本目录失败: %w", err)
	}
	stageDir, err := os.MkdirTemp(tmpRoot, "legacy-read-*")
	if err != nil {
		return "", fmt.Errorf("创建旧库只读副本目录失败: %w", err)
	}
	cleanup := func(cause error) (string, error) {
		_ = os.RemoveAll(stageDir)
		return "", cause
	}
	srcDB := legacyLoc.DatabasePath()
	stagedDB := filepath.Join(stageDir, filepath.Base(srcDB))
	if err := libfs.StageFileToTemp(srcDB, stagedDB); err != nil {
		return cleanup(fmt.Errorf("复制旧资产库数据库副本失败（旧库未被改动）: %w", err))
	}
	// 一并复制未 checkpoint 的 WAL/SHM 与热日志，保证能读出最新已提交数据。
	for _, suffix := range []string{"-wal", "-journal", "-shm"} {
		srcExtra := srcDB + suffix
		extraInfo, statErr := os.Stat(srcExtra)
		if statErr != nil {
			if os.IsNotExist(statErr) {
				continue
			}
			return cleanup(fmt.Errorf("检查旧资产库附属文件失败: %w", statErr))
		}
		if extraInfo.IsDir() || extraInfo.Size() == 0 {
			continue
		}
		if err := libfs.StageFileToTemp(srcExtra, stagedDB+suffix); err != nil {
			return cleanup(fmt.Errorf("复制旧资产库附属文件失败（旧库未被改动）: %w", err))
		}
	}
	return stageDir, nil
}

// readLegacyLibrarySnapshot 只对临时副本打开 SQLite，读取条目/标签/OCR/meta 后立即关闭。
func (s *LibraryStore) readLegacyLibrarySnapshot(stagedDB string, legacyLoc libfs.LibraryLocation, realRoot string) (legacyLibrarySnapshot, error) {
	if err := schema.PreflightExistingSQLiteHeader(stagedDB); err != nil {
		return legacyLibrarySnapshot{}, fmt.Errorf("旧资产库数据库文件头已损坏: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	db, err := sqlite.Open(ctx, stagedDB, sqlite.OpenOptions{BusyTimeout: 5 * time.Second})
	if err != nil {
		return legacyLibrarySnapshot{}, fmt.Errorf("打开旧资产库副本失败: %w", err)
	}
	defer db.Close()
	if ok, msg := schema.QuickCheck(ctx, db); !ok {
		return legacyLibrarySnapshot{}, fmt.Errorf("旧资产库完整性检查未通过（旧库文件未被改动）: %s", msg)
	}
	hasItems, err := legacyTableExists(ctx, db, "items")
	if err != nil {
		return legacyLibrarySnapshot{}, err
	}
	if !hasItems {
		return legacyLibrarySnapshot{}, fmt.Errorf("所选目录不是有效的旧版资产库（缺少 items 表）")
	}

	rows, err := db.Query(ctx, `SELECT * FROM items ORDER BY id ASC`)
	if err != nil {
		return legacyLibrarySnapshot{}, fmt.Errorf("读取旧资产库条目失败: %w", err)
	}
	snapshot := legacyLibrarySnapshot{
		legacyDir: realRoot,
		tags:      make(map[int64][]string),
		ocr:       make(map[int64]string),
	}
	snapshot.items, snapshot.deletedCount = scanLegacyItemRows(rows)

	if ok, err := legacyTableExists(ctx, db, "item_tags"); err != nil {
		return legacyLibrarySnapshot{}, err
	} else if ok {
		if ok, err := legacyTableExists(ctx, db, "tags"); err != nil {
			return legacyLibrarySnapshot{}, err
		} else if ok {
			tagRows, qErr := db.Query(ctx, `SELECT it.item_id, t.name FROM item_tags it JOIN tags t ON t.id = it.tag_id ORDER BY it.item_id ASC, t.name ASC`)
			if qErr != nil {
				return legacyLibrarySnapshot{}, fmt.Errorf("读取旧资产库标签失败: %w", qErr)
			}
			for _, row := range tagRows.Values {
				if len(row) < 2 {
					continue
				}
				itemID, ok := row[0].(int64)
				name, nameOK := row[1].(string)
				if !ok || !nameOK {
					continue
				}
				if tag := strings.TrimSpace(name); tag != "" {
					snapshot.tags[itemID] = append(snapshot.tags[itemID], tag)
				}
			}
		}
	}
	if ok, err := legacyTableExists(ctx, db, "ocr_text"); err != nil {
		return legacyLibrarySnapshot{}, err
	} else if ok {
		ocrRows, qErr := db.Query(ctx, `SELECT item_id, text FROM ocr_text`)
		if qErr != nil {
			return legacyLibrarySnapshot{}, fmt.Errorf("读取旧资产库 OCR 文本失败: %w", qErr)
		}
		for _, row := range ocrRows.Values {
			if len(row) < 2 {
				continue
			}
			itemID, ok := row[0].(int64)
			text, textOK := row[1].(string)
			if !ok || !textOK {
				continue
			}
			snapshot.ocr[itemID] = text
		}
	}

	metaUID := ""
	if ok, err := legacyTableExists(ctx, db, "meta"); err != nil {
		return legacyLibrarySnapshot{}, err
	} else if ok {
		metaRows, qErr := db.Query(ctx, `SELECT value FROM meta WHERE key = 'library_uid' LIMIT 1`)
		if qErr != nil {
			return legacyLibrarySnapshot{}, fmt.Errorf("读取旧资产库库身份失败: %w", qErr)
		}
		if len(metaRows.Values) > 0 && len(metaRows.Values[0]) > 0 {
			if value, ok := metaRows.Values[0][0].(string); ok {
				metaUID = strings.TrimSpace(value)
			}
		}
	}
	libraryUID, err := resolveLegacyLibraryUID(metaUID, legacyLoc, realRoot)
	if err != nil {
		return legacyLibrarySnapshot{}, err
	}
	snapshot.libraryUID = libraryUID
	return snapshot, nil
}

// scanLegacyItemRows 按列名把 items 查询结果还原为事实行（天然兼容 V1/V2 缺少 uid / external_* 列）。
// 返回活跃行与已软删除行数；软删除行在导入时计入 SkippedItems。
func scanLegacyItemRows(rows sqlite.Rows) ([]legacyItemRow, int) {
	index := make(map[string]int, len(rows.Columns))
	for i, name := range rows.Columns {
		index[strings.ToLower(strings.TrimSpace(name))] = i
	}
	str := func(row []any, name string) string {
		i, ok := index[name]
		if !ok || i >= len(row) || row[i] == nil {
			return ""
		}
		if value, ok := row[i].(string); ok {
			return value
		}
		return fmt.Sprint(row[i])
	}
	num := func(row []any, name string) int64 {
		i, ok := index[name]
		if !ok || i >= len(row) || row[i] == nil {
			return 0
		}
		switch value := row[i].(type) {
		case int64:
			return value
		case int:
			return int64(value)
		case float64:
			return int64(value)
		case string:
			var parsed int64
			if _, err := fmt.Sscan(strings.TrimSpace(value), &parsed); err == nil {
				return parsed
			}
		}
		return 0
	}

	items := make([]legacyItemRow, 0, len(rows.Values))
	deleted := 0
	for _, row := range rows.Values {
		deletedAt := num(row, "deleted_at")
		if deletedAt > 0 {
			deleted++
			continue
		}
		items = append(items, legacyItemRow{
			ID:             num(row, "id"),
			UID:            str(row, "uid"),
			Kind:           str(row, "kind"),
			Storage:        str(row, "storage"),
			RelPath:        str(row, "rel_path"),
			Name:           str(row, "name"),
			Ext:            str(row, "ext"),
			Size:           num(row, "size"),
			Mtime:          num(row, "mtime"),
			Inode:          num(row, "inode"),
			Sha256:         str(row, "sha256"),
			SourcePath:     str(row, "source_path"),
			URL:            str(row, "url"),
			Body:           str(row, "body"),
			Note:           str(row, "note"),
			CreatedAt:      num(row, "created_at"),
			UpdatedAt:      num(row, "updated_at"),
			Missing:        num(row, "missing"),
			OCRStatus:      str(row, "ocr_status"),
			OCRError:       str(row, "ocr_error"),
			OCRAttempts:    num(row, "ocr_attempts"),
			ThumbStatus:    str(row, "thumb_status"),
			ExternalSource: str(row, "external_source"),
			ExternalID:     str(row, "external_id"),
			ExternalMeta:   str(row, "external_meta"),
		})
	}
	return items, deleted
}

// resolveLegacyLibraryUID 解析旧库身份：旧库 meta.library_uid > .assetry/library-id > 由真实路径确定性派生。
func resolveLegacyLibraryUID(metaUID string, legacyLoc libfs.LibraryLocation, realRoot string) (string, error) {
	if trimmed := strings.TrimSpace(metaUID); trimmed != "" {
		if norm, ok := identity.ParseULID(trimmed); ok {
			return norm, nil
		}
		return "", fmt.Errorf("旧资产库 meta.library_uid 格式非法（%q），已中止导入以免旧 URI 失效", trimmed)
	}
	if data, err := os.ReadFile(legacyLoc.LibraryIDPath()); err == nil {
		if norm, ok := identity.ParseULID(strings.TrimSpace(string(data))); ok {
			return norm, nil
		}
	}
	// 老 V1/V2 库没有库身份：按真实路径确定性派生稳定 UID，保证重复预演/导入结果一致。
	return identity.DeterministicULID("assetry-legacy-library", 0, "legacy-library:"+realRoot), nil
}

// legacyLibraryUIDHint 是检测阶段的轻量库身份线索：只读 .assetry/library-id 或按路径派生，绝不打开旧库。
func (s *LibraryStore) legacyLibraryUIDHint(legacyLoc libfs.LibraryLocation) string {
	if data, err := os.ReadFile(legacyLoc.LibraryIDPath()); err == nil {
		if norm, ok := identity.ParseULID(strings.TrimSpace(string(data))); ok {
			return norm
		}
	}
	realRoot, err := libfs.EvalRealPath(legacyLoc.RootPath)
	if err != nil {
		return ""
	}
	return identity.DeterministicULID("assetry-legacy-library", 0, "legacy-library:"+realRoot)
}

// legacyLibraryAlreadyImported 判断旧库是否已导入：命中同 legacy_library_uid 或同一真实目录均算已导入。
func (s *LibraryStore) legacyLibraryAlreadyImported(realRoot, legacyUID string) bool {
	for _, m := range s.mounts {
		if m.State == model.MountStateRemoved {
			continue
		}
		if legacyUID != "" && strings.EqualFold(strings.TrimSpace(m.LegacyLibraryUID), legacyUID) {
			return true
		}
		if strings.TrimSpace(m.RootPath) == "" {
			continue
		}
		if sameRealPath(m.RootPath, realRoot) {
			return true
		}
	}
	return false
}

// mountByLegacyLibraryUID 在内存挂载表中查找旧库挂载（导入后回读校验用）。
func (s *LibraryStore) mountByLegacyLibraryUID(legacyUID string) (model.Mount, bool) {
	for _, m := range s.mounts {
		if m.State == model.MountStateRemoved {
			continue
		}
		if legacyUID != "" && strings.EqualFold(strings.TrimSpace(m.LegacyLibraryUID), legacyUID) {
			return cloneMount(m), true
		}
	}
	return model.Mount{}, false
}

// sameRealPath 判断两个路径是否指向同一真实目录（兼容符号链接与 APFS 大小写不敏感）。
func sameRealPath(a, b string) bool {
	realA, errA := libfs.EvalRealPath(a)
	realB, errB := libfs.EvalRealPath(b)
	if errA == nil && errB == nil && filepath.Clean(realA) == filepath.Clean(realB) {
		return true
	}
	infoA, statA := os.Stat(a)
	infoB, statB := os.Stat(b)
	if statA == nil && statB == nil {
		return os.SameFile(infoA, infoB)
	}
	return false
}

// resolveUID 返回条目在 Hub 中的最终 uid：优先保留旧库原 uid，老库缺失/非法时按库身份 + 行号确定性派生。
func (r legacyItemRow) resolveUID(libraryUID string) string {
	if norm, ok := identity.ParseULID(strings.TrimSpace(r.UID)); ok {
		return norm
	}
	createdAt := r.CreatedAt
	if createdAt < 0 {
		createdAt = 0
	}
	return identity.DeterministicULID("assetry-legacy-import", createdAt, fmt.Sprintf("legacy-item|%s|%d", libraryUID, r.ID))
}

// toAssetItem 把旧库事实行还原为条目（供平台归属判定与 FTS 正文重建）。
func (r legacyItemRow) toAssetItem(uid string, tags []string, ocrText string) model.AssetItem {
	created := time.UnixMilli(r.CreatedAt)
	if r.CreatedAt <= 0 {
		created = time.UnixMilli(0)
	}
	updated := time.UnixMilli(r.UpdatedAt)
	if r.UpdatedAt <= 0 {
		updated = created
	}
	kind := model.AssetKind(r.Kind)
	ocrStatus := model.OCRStatusKind(r.OCRStatus)
	if ocrStatus == "" {
		ocrStatus = model.OCRStatusNotApplicable
	}
	item := model.AssetItem{
		UID:            uid,
		Title:          r.Name,
		Kind:           kind,
		Note:           r.Note,
		Tags:           append([]string(nil), tags...),
		SourceURL:      r.URL,
		OCR:            model.OCRStatus{Kind: ocrStatus, Text: ocrText, Error: r.OCRError, Attempts: int(r.OCRAttempts)},
		CreatedAt:      created,
		UpdatedAt:      updated,
		Storage:        r.Storage,
		RelativePath:   r.RelPath,
		Sha256:         r.Sha256,
		SizeBytes:      r.Size,
		Ext:            r.Ext,
		ExternalSource: r.ExternalSource,
		ExternalID:     r.ExternalID,
		ThumbStatus:    model.OCRStatusKind(r.ThumbStatus),
	}
	if kind == model.AssetKindNote {
		body := r.Body
		if body == "" {
			body = r.Note
		}
		item.BodyRuneCount = utf8.RuneCountInString(body)
		item.BodyBytes = len(body)
	}
	return item
}

// isCollection 判断条目应归入收藏夹空间：link / note，或外部平台条目（X 帖等）。
func (r legacyItemRow) isCollection(item model.AssetItem) bool {
	if item.Kind == model.AssetKindLink || item.Kind == model.AssetKindNote {
		return true
	}
	return model.IsCollectionItem(item)
}

// legacyUpdatedAt 保证 updated_at 不早于 0 且缺失时退回 created_at。
func legacyUpdatedAt(r legacyItemRow) int64 {
	if r.UpdatedAt > 0 {
		return r.UpdatedAt
	}
	if r.CreatedAt > 0 {
		return r.CreatedAt
	}
	return 0
}

// legacyNullableInt64 把旧库里的 0/NULL 统一写成 NULL（mtime/inode 缺失不伪造事实）。
func legacyNullableInt64(value int64) any {
	if value == 0 {
		return nil
	}
	return value
}

// legacyTableExists 判断旧库中是否存在指定表（兼容极老版本表结构）。
func legacyTableExists(ctx context.Context, db *sqlite.DB, table string) (bool, error) {
	rows, err := db.Query(ctx, `SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ? LIMIT 1`, table)
	if err != nil {
		return false, fmt.Errorf("检查旧资产库表结构失败: %w", err)
	}
	return len(rows.Values) > 0, nil
}
