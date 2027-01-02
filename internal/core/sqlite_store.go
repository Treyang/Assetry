package core

import (
	"assetry/internal/core/identity"
	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"context"
	"encoding/json"
	"fmt"
	"github.com/egoist/mygo/plugins/sqlite"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	itemSelectCoreColumns      = `id, kind, NULLIF(storage,''), NULLIF(rel_path,''), NULLIF(name,''), NULLIF(ext,''), NULLIF(size,0), NULLIF(url,''), CASE WHEN kind='note' AND IFNULL(note,'')='' THEN body ELSE NULL END, NULLIF(note,''), created_at, updated_at, NULLIF(missing,0), NULLIF(ocr_status,''), NULLIF(ocr_error,''), NULLIF(ocr_attempts,0), NULLIF(sha256,''), NULLIF(thumb_status,'')`
	itemSelectColumns          = itemSelectCoreColumns + `, NULLIF(external_source,''), NULLIF(uid,''), NULLIF(mount_id,0), NULLIF(space,''), NULLIF(asset_tier,''), NULLIF(tier_locked,0), NULLIF(pixel_w,0), NULLIF(pixel_h,0)`
	itemLikeSearchWhere        = `deleted_at IS NULL AND (name LIKE ? ESCAPE '\' OR IFNULL(note, '') LIKE ? ESCAPE '\' OR IFNULL(url, '') LIKE ? ESCAPE '\' OR IFNULL(body, '') LIKE ? ESCAPE '\' OR id IN (SELECT item_id FROM ocr_text WHERE text LIKE ? ESCAPE '\') OR id IN (SELECT it.item_id FROM item_tags it JOIN tags t ON t.id = it.tag_id WHERE t.name LIKE ? ESCAPE '\'))`
	SoftDeleteRetention        = 30 * 24 * time.Hour
	metaKeyFTSFailedOCRCleaned = "fts_failed_ocr_cleaned"
	smallDBIDCacheSize         = 4096
)

type (
	dbStore struct {
		db        *sqlite.DB
		mounts    map[int64]model.Mount
		itemsCols map[string]bool
		store     *LibraryStore
	}
	softDeletedFileRow struct {
		id        int64
		trashPath string
	}
)

var (
	optionalItemSelectCols = []struct{ name, expr, fallback string }{{"external_source", "NULLIF(external_source,'')", "NULL AS external_source"}, {"uid", "NULLIF(uid,'')", "NULL AS uid"}, {"mount_id", "NULLIF(mount_id,0)", "NULL AS mount_id"}, {"space", "NULLIF(space,'')", "NULL AS space"}, {"asset_tier", "NULLIF(asset_tier,'')", "NULL AS asset_tier"}, {"tier_locked", "NULLIF(tier_locked,0)", "NULL AS tier_locked"}, {"pixel_w", "NULLIF(pixel_w,0)", "NULL AS pixel_w"}, {"pixel_h", "NULLIF(pixel_h,0)", "NULL AS pixel_h"}}
	smallDBIDs             = func() [smallDBIDCacheSize]string {
		var t [smallDBIDCacheSize]string
		for i := range t {
			t[i] = "a-" + strconv.Itoa(i)
		}
		return t
	}()
)

func stmt(sql string, args ...any) sqlite.Statement { return sqlite.Statement{SQL: sql, Args: args} }
func dbCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 15*time.Second)
}
func chunked[T any](xs []T, size int, fn func([]T) error) error {
	for i := 0; i < len(xs); i += size {
		if err := fn(xs[i:min(i+size, len(xs))]); err != nil {
			return err
		}
	}
	return nil
}
func (s *LibraryStore) withDB(fn func(context.Context) error) error {
	ctx, cancel := dbCtx()
	defer cancel()
	return fn(ctx)
}
func (s *LibraryStore) dbQuery(sql string, args ...any) (sqlite.Rows, error) {
	ctx, cancel := dbCtx()
	defer cancel()
	return s.db.Query(ctx, sql, args...)
}
func (s *LibraryStore) dbExec(sql string, args ...any) (sqlite.Result, error) {
	ctx, cancel := dbCtx()
	defer cancel()
	return s.db.Execute(ctx, sql, args...)
}
func (s *LibraryStore) dbTx(stmts []sqlite.Statement) ([]sqlite.Result, error) {
	ctx, cancel := dbCtx()
	defer cancel()
	return s.db.Transaction(ctx, stmts)
}
func (s *LibraryStore) itemIdx(id string) (int, error) {
	if idx := s.findItemIndex(id); idx >= 0 {
		return idx, nil
	}
	return -1, fmt.Errorf("找不到条目: %s", id)
}
func (s *LibraryStore) writableItem(action, id string) (_ int, _ model.AssetItem, err error) {
	defer catchErr(&err)
	check(s.requireDBWritable(action))
	idx := must(s.itemIdx(id))
	return idx, s.baseItems[idx], nil
}
func (d *dbStore) itemsTableColumns(ctx context.Context) (map[string]bool, error) {
	if d.itemsCols != nil {
		return d.itemsCols, nil
	}
	if d.store != nil && d.store.itemsColsDB == d.db && d.store.itemsColsCache != nil {
		d.itemsCols = d.store.itemsColsCache
		return d.itemsCols, nil
	}
	cols, err := schema.TableColumns(ctx, d.db, "items")
	if err == nil {
		d.itemsCols = cols
		if d.store != nil {
			d.store.itemsColsDB, d.store.itemsColsCache = d.db, cols
		}
	}
	return cols, err
}
func dbTableExists(ctx context.Context, db *sqlite.DB, name string) (bool, error) {
	if db == nil {
		return false, nil
	}
	rows, err := db.Query(ctx, `SELECT 1 FROM sqlite_master WHERE type='table' AND name=? LIMIT 1`, name)
	return err == nil && len(rows.Values) > 0, err
}
func appendFTSReplace(stmts []sqlite.Statement, id int64, body string) []sqlite.Statement {
	return append(stmts, stmt(`DELETE FROM items_fts WHERE rowid = ?`, id), stmt(`INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, id, body))
}
func rowStr(row []any, i int) string {
	if i >= 0 && i < len(row) {
		s, _ := row[i].(string)
		return s
	}
	return ""
}
func rowInt(row []any, i int) int64 {
	if i >= 0 && i < len(row) {
		n, _ := row[i].(int64)
		return n
	}
	return 0
}
func rowsToStrMap(rows sqlite.Rows) map[int64]string {
	m := make(map[int64]string, len(rows.Values))
	for _, r := range rows.Values {
		if id := rowInt(r, 0); len(r) >= 2 && id > 0 {
			m[id] = rowStr(r, 1)
		}
	}
	return m
}
func (d *dbStore) queryStr(ctx context.Context, label, sql string, args ...any) (string, error) {
	rows, err := d.db.Query(ctx, sql, args...)
	if err != nil {
		return "", fmt.Errorf("%s失败: %w", label, err)
	}
	if len(rows.Values) > 0 {
		return rowStr(rows.Values[0], 0), nil
	}
	return "", nil
}
func normalizeInsertV4Fields(item model.AssetItem) (uid string, mountIDArg any, space model.ItemSpace, tierArg any, tierLocked int) {
	if norm, ok := identity.ParseULID(item.UID); ok {
		uid = norm
	} else {
		uid = identity.NewULID(item.CreatedAt)
	}
	if item.MountID > 0 {
		mountIDArg = item.MountID
	}
	space = pick(item.Space != "", item.Space, model.ItemSpaceMount)
	tierArg = nullableTier(item.AssetTier)
	tierLocked = boolToInt(item.TierLocked)
	return
}
func appendInsertPostStmts(stmts []sqlite.Statement, rec ingest.ItemRecord) []sqlite.Statement {
	tags := slices.Clone(rec.Item.Tags)
	slices.Sort(tags)
	for _, tag := range tags {
		stmts = append(stmts, stmt(`INSERT OR IGNORE INTO tags(name) VALUES (?)`, tag), stmt(`INSERT OR IGNORE INTO item_tags(item_id, tag_id) SELECT (SELECT MAX(id) FROM items), (SELECT id FROM tags WHERE name = ?)`, tag))
	}
	if rec.Item.OCR.Kind == model.OCRStatusReady && rec.OCRText != "" {
		stmts = append(stmts, stmt(`INSERT OR REPLACE INTO ocr_text(item_id, text) VALUES ((SELECT MAX(id) FROM items), ?)`, rec.OCRText))
	}
	return append(stmts, stmt(`INSERT INTO items_fts(rowid, body) VALUES ((SELECT MAX(id) FROM items), ?)`, schema.BuildItemFTSBody(rec.Item, rec.Body)))
}
func (d *dbStore) insertItem(ctx context.Context, rec ingest.ItemRecord) (out model.AssetItem, err error) {
	defer catchErr(&err)
	uid, mountIDArg, space, tierArg, tierLocked := normalizeInsertV4Fields(rec.Item)
	stmts := []sqlite.Statement{stmt(`INSERT INTO items (kind, storage, rel_path, name, ext, size, mtime, sha256, source_path, url, body, note, created_at, updated_at, ocr_status, ocr_error, ocr_attempts, thumb_status, uid, mount_id, space, asset_tier, tier_locked, pixel_w, pixel_h) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'pending', ?, ?, ?, ?, ?, ?, ?)`, string(rec.Item.Kind), schema.NullableString(rec.Storage), schema.NullableString(rec.RelPath), rec.Name, schema.NullableString(rec.Ext), rec.Size, rec.Mtime, schema.NullableString(rec.Sha256), schema.NullableString(rec.SourcePath), schema.NullableString(rec.URL), schema.NullableString(rec.Body), schema.NullableString(rec.Item.Note), rec.Item.CreatedAt.UnixMilli(), rec.Item.UpdatedAt.UnixMilli(), string(rec.Item.OCR.Kind), schema.NullableString(rec.Item.OCR.Error), rec.Item.OCR.Attempts, uid, mountIDArg, string(space), tierArg, tierLocked, rec.Item.PixelWidth, rec.Item.PixelHeight)}
	results := mustWrap(d.db.Transaction(ctx, appendInsertPostStmts(stmts, rec)))("写入条目与索引失败")
	rec.Item.ID, rec.Item.UID, rec.Item.Storage, rec.Item.RelativePath, rec.Item.Sha256 = dbItemID(results[0].LastInsertID), uid, rec.Storage, rec.RelPath, rec.Sha256
	return rec.Item, nil
}
func (d *dbStore) updateItemMutable(ctx context.Context, item model.AssetItem) (err error) {
	defer catchErr(&err)
	id := itemDBID(item)
	guardf(id <= 0, "条目尚未落库，无法更新: %s", item.ID)
	existingBody, updatedAtMs := must(d.queryStr(ctx, "读取条目正文", `SELECT body FROM items WHERE id = ?`, id)), pick(item.UpdatedAt.UnixMilli() > 0, item.UpdatedAt.UnixMilli(), time.Now().UnixMilli())
	var stmts []sqlite.Statement
	if item.Kind == model.AssetKindNote && !model.IsXPostItem(item) {
		existingBody = item.Note
		stmts = append(stmts, stmt(`UPDATE items SET name = ?, note = ?, body = ?, url = ?, updated_at = ? WHERE id = ?`, item.Title, schema.NullableString(item.Note), schema.NullableString(item.Note), schema.NullableString(item.SourceURL), updatedAtMs, id))
	} else {
		stmts = append(stmts, stmt(`UPDATE items SET name = ?, note = ?, url = ?, updated_at = ? WHERE id = ?`, item.Title, schema.NullableString(item.Note), schema.NullableString(item.SourceURL), updatedAtMs, id))
	}
	mergedMeta, changed, mErr := d.buildItemMetaUpdates(ctx, id, item)
	checkf(mErr, "合并外部元信息失败")
	if changed {
		stmts = append(stmts, stmt(`UPDATE items SET external_meta = ? WHERE id = ?`, mergedMeta, id))
	}
	ftsItem := item
	if ftsItem.OCR.Kind == model.OCRStatusReady && ftsItem.OCR.Text == "" {
		if ocrTxt, oErr := d.queryStr(ctx, "读取条目 OCR 正文", `SELECT text FROM ocr_text WHERE item_id = ?`, id); oErr == nil {
			ftsItem.OCR.Text = ocrTxt
		}
	}
	stmts = append(itemTagIDs(append(stmts, stmt(`DELETE FROM item_tags WHERE item_id = ?`, id)), item), stmt(`DELETE FROM tags WHERE id NOT IN (SELECT DISTINCT tag_id FROM item_tags)`))
	mustWrap(d.db.Transaction(ctx, appendFTSReplace(stmts, id, schema.BuildItemFTSBody(ftsItem, existingBody))))("更新条目失败")
	return nil
}
func decodeExistingExternalMeta(rawMeta string) (map[string]any, error) {
	trimmed := trim(rawMeta)
	if trimmed == "" {
		return map[string]any{}, nil
	}
	var decoded any
	if err := json.Unmarshal([]byte(trimmed), &decoded); err != nil {
		return nil, fmt.Errorf("已有外部元信息不是合法 JSON（已中止写入，未做任何改动）: %w", err)
	}
	if meta, ok := decoded.(map[string]any); ok && meta != nil {
		return meta, nil
	}
	return nil, fmt.Errorf("已有外部元信息不是 JSON 对象（已中止写入，未做任何改动）")
}
func setIfMissing(m map[string]any, k, v string) {
	if v != "" {
		if _, exists := m[k]; !exists {
			m[k] = v
		}
	}
}
func applyLegacyXPostToMeta(meta map[string]any, item model.AssetItem) bool {
	if existing, _ := meta["text"].(string); trim(existing) != "" {
		return false
	}
	meta["text"] = model.TruncateUTF8Bytes([]byte(trim(item.ExternalPostText)), 8000)
	setIfMissing(meta, "author_name", item.ExternalAuthorName)
	setIfMissing(meta, "author_handle", item.ExternalAuthorHandle)
	if item.ExternalQuotedText != "" || item.ExternalQuotedAuthor != "" || item.ExternalQuotedURL != "" {
		q, _ := meta["quoted_tweet"].(map[string]any)
		q = nonNilMap(q)
		if existingQT, _ := q["text"].(string); trim(existingQT) == "" && item.ExternalQuotedText != "" {
			q["text"] = model.TruncateUTF8Bytes([]byte(trim(item.ExternalQuotedText)), 2000)
		}
		setIfMissing(q, "author_name", item.ExternalQuotedAuthor)
		setIfMissing(q, "url", item.ExternalQuotedURL)
		meta["quoted_tweet"] = q
	}
	return true
}
func (d *dbStore) buildItemMetaUpdates(ctx context.Context, id int64, item model.AssetItem) (string, bool, error) {
	needLock, needLegacy := item.TitleLocked && (model.IsCollectionItem(item) || model.IsXPostItem(item)), model.IsXPostItem(item) && trim(item.ExternalPostText) != ""
	if !needLock && !needLegacy {
		return "", false, nil
	}
	rawMeta, err := d.queryStr(ctx, "读取外部元信息", `SELECT COALESCE(external_meta, '') FROM items WHERE id = ?`, id)
	if err != nil {
		return "", false, err
	}
	meta, err := decodeExistingExternalMeta(rawMeta)
	if err != nil {
		return "", false, fmt.Errorf("条目 %s 的 %w", dbItemID(id), err)
	}
	changed := needLegacy && applyLegacyXPostToMeta(meta, item)
	if needLock {
		if locked, _ := meta["title_locked"].(bool); !locked {
			meta["title_locked"], changed = true, true
		}
	}
	if !changed {
		return "", false, nil
	}
	encoded, err := model.EncodeExternalMeta(meta)
	return encoded, err == nil, err
}
func (d *dbStore) setItemOCR(ctx context.Context, item model.AssetItem) (err error) {
	defer catchErr(&err)
	id := itemDBID(item)
	guardf(id <= 0, "条目尚未落库，无法写入 OCR 状态: %s", item.ID)
	existingBody, updatedAtMs := must(d.queryStr(ctx, "读取条目正文", `SELECT body FROM items WHERE id = ?`, id)), pick(item.UpdatedAt.UnixMilli() > 0, item.UpdatedAt.UnixMilli(), time.Now().UnixMilli())
	stmts := []sqlite.Statement{stmt(`UPDATE items SET ocr_status = ?, ocr_error = ?, ocr_attempts = ?, updated_at = ? WHERE id = ?`, string(item.OCR.Kind), schema.NullableString(item.OCR.Error), item.OCR.Attempts, updatedAtMs, id), stmt(`DELETE FROM ocr_text WHERE item_id = ?`, id)}
	if item.OCR.Kind == model.OCRStatusReady && item.OCR.Text != "" {
		stmts = append(stmts, stmt(`INSERT INTO ocr_text(item_id, text) VALUES (?, ?)`, id, item.OCR.Text))
	}
	mustWrap(d.db.Transaction(ctx, appendFTSReplace(stmts, id, schema.BuildItemFTSBody(item, existingBody))))("写入 OCR 状态失败")
	return nil
}
func (d *dbStore) softDeleteItem(ctx context.Context, id, trashPath string, deletedAtMs int64) (err error) {
	defer catchErr(&err)
	dbID := parseDBID(id)
	guardf(dbID <= 0 || deletedAtMs <= 0, "条目尚未落库或删除时间戳无效，无法删除: %s", id)
	mustWrap(d.db.Transaction(ctx, []sqlite.Statement{stmt(`UPDATE items SET deleted_at = ?, trash_path = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`, deletedAtMs, schema.NullableString(trashPath), deletedAtMs, dbID), stmt(`DELETE FROM items_fts WHERE rowid = ?`, dbID)}))("删除条目失败")
	return nil
}
func (d *dbStore) updateTrashPath(ctx context.Context, id, trashPath string) (err error) {
	defer catchErr(&err)
	dbID := parseDBID(id)
	guardf(dbID <= 0, "条目尚未落库，无法更新废纸篓路径: %s", id)
	mustWrap(d.db.Transaction(ctx, []sqlite.Statement{stmt(`UPDATE items SET trash_path = ? WHERE id = ? AND deleted_at IS NOT NULL`, schema.NullableString(trashPath), dbID)}))("更新废纸篓路径失败")
	return nil
}
func (d *dbStore) restoreItem(ctx context.Context, item model.AssetItem, relPath string, restoredAtMs int64) (err error) {
	defer catchErr(&err)
	dbID := itemDBID(item)
	guardf(dbID <= 0 || restoredAtMs <= 0, "条目尚未落库或撤回时间戳无效，无法撤回: %s", item.ID)
	existingBody := must(d.queryStr(ctx, "读取条目正文", `SELECT body FROM items WHERE id = ?`, dbID))
	mustWrap(d.db.Transaction(ctx, appendFTSReplace([]sqlite.Statement{stmt(`UPDATE items SET deleted_at = NULL, trash_path = NULL, rel_path = ?, updated_at = ? WHERE id = ?`, schema.NullableString(relPath), restoredAtMs, dbID)}, dbID, schema.BuildItemFTSBody(item, existingBody))))("撤回条目失败")
	return nil
}
func (d *dbStore) itemSelectColumnsFor(ctx context.Context) (string, error) {
	cols, err := d.itemsTableColumns(ctx)
	if err != nil {
		return "", fmt.Errorf("检查 items 列结构失败: %w", err)
	}
	allPresent, parts := true, make([]string, len(optionalItemSelectCols))
	for i, c := range optionalItemSelectCols {
		if cols[c.name] {
			parts[i] = c.expr
		} else {
			parts[i], allPresent = c.fallback, false
		}
	}
	return pick(allPresent, itemSelectColumns, itemSelectCoreColumns+", "+strings.Join(parts, ", ")), nil
}
func (d *dbStore) loadAllItems(ctx context.Context, loc libfs.LibraryLocation) (items []model.AssetItem, err error) {
	defer catchErr(&err)
	selectCols := must(d.itemSelectColumnsFor(ctx))
	rows := mustWrap(d.db.Query(ctx, `SELECT `+selectCols+` FROM items WHERE deleted_at IS NULL ORDER BY created_at DESC, id DESC`))("读取条目列表失败")
	items = scanItemRows(rows, loc, d.mounts)
	check(d.attachTags(ctx, items, nil))
	check(d.attachMediaFacts(ctx, items, nil))
	return items, d.attachVisualFacts(ctx, items)
}
func scanItemRows(rows sqlite.Rows, loc libfs.LibraryLocation, mounts map[int64]model.Mount) []model.AssetItem {
	items := make([]model.AssetItem, 0, len(rows.Values))
	for _, row := range rows.Values {
		item := assetItemFromRow(row)
		if legacyBackupConfig(mounts[item.MountID].Kind, rowStr(row, 3)) {
			continue
		}
		fillItemFilePath(&item, row, loc, mounts)
		items = append(items, item)
	}
	return items
}
func assetItemFromRow(row []any) model.AssetItem {
	createdMs, updatedMs := rowInt(row, 10), rowInt(row, 11)
	created := time.UnixMilli(createdMs)
	updated := created
	if updatedMs > 0 && updatedMs != createdMs {
		updated = time.UnixMilli(updatedMs)
	}
	kind, note, space := model.AssetKind(rowStr(row, 1)), rowStr(row, 9), model.ItemSpace(rowStr(row, 21))
	if kind == model.AssetKindNote && note == "" {
		note = rowStr(row, 8)
	}
	space = pick(space != "", space, model.ItemSpaceMount)
	item := model.AssetItem{ID: dbItemID(rowInt(row, 0)), UID: rowStr(row, 19), MountID: rowInt(row, 20), Space: space, AssetTier: model.AssetTier(rowStr(row, 22)), TierLocked: rowInt(row, 23) != 0, Kind: kind, Title: rowStr(row, 4), Note: note, SourceURL: rowStr(row, 7), CreatedAt: created, UpdatedAt: updated, Storage: rowStr(row, 2), Sha256: rowStr(row, 16), ThumbStatus: model.OCRStatusKind(rowStr(row, 17)), Ext: rowStr(row, 5), SizeBytes: rowInt(row, 6), ExternalSource: rowStr(row, 18), OCR: model.OCRStatus{Kind: model.OCRStatusKind(rowStr(row, 13)), Error: rowStr(row, 14), Attempts: int(rowInt(row, 15))}}
	switch kind {
	case model.AssetKindLink:
		item.AspectRatio = 1.38
	case model.AssetKindNote:
		item.BodyRuneCount, item.BodyBytes, item.AspectRatio = utf8.RuneCountInString(note), len(note), 1.18
	case model.AssetKindImage:
		if pw, ph := int(rowInt(row, 24)), int(rowInt(row, 25)); pw > 0 && ph > 0 {
			item.PixelWidth, item.PixelHeight, item.AspectRatio = pw, ph, max(0.52, min(2.2, float64(pw)/float64(ph)))
		} else {
			item.AspectRatio = 1.28
		}
	}
	return item
}
func fillItemFilePath(item *model.AssetItem, row []any, loc libfs.LibraryLocation, mounts map[int64]model.Mount) {
	relPath := rowStr(row, 3)
	fileRoot, mountOffline := loc.RootPath, false
	if item.MountID > 0 && mounts != nil {
		if m, ok := mounts[item.MountID]; ok {
			item.MountUID, mountOffline, fileRoot = m.UID, m.State == model.MountStateOffline, firstNonEmpty(m.RootPath, fileRoot)
		}
	}
	if relPath == "" {
		if item.Kind != model.AssetKindLink {
			item.ThumbStatus = model.OCRStatusNotApplicable
		}
		item.ThumbPath = ""
		return
	}
	item.RelativePath = relPath
	if fileRoot == "" {
		return
	}
	if filepath.Separator == '/' && relPath[0] != '/' && !strings.Contains(relPath, "..") && !strings.Contains(relPath, "//") && !strings.ContainsRune(relPath, '\\') {
		if strings.HasSuffix(fileRoot, "/") {
			item.LocalFilePath = fileRoot + relPath
		} else {
			item.LocalFilePath = fileRoot + "/" + relPath
		}
	} else {
		item.LocalFilePath = filepath.Join(fileRoot, filepath.FromSlash(relPath))
	}
	if loc.RootPath != "" {
		item.ThumbPath = thumbDisplayPath(&loc, *item, item.ThumbStatus)
	}
	if !mountOffline {
		if rowInt(row, 12) != 0 {
			item.FileHealth = model.FileHealth{Missing: true, ExpectedRelativePath: relPath}
		} else if item.Kind == model.AssetKindImage && item.AspectRatio <= 0 {
			item.AspectRatio = 1.28
		}
	}
}
func scopeWhere(col string, scope []int64) (string, []any) {
	if len(scope) == 0 {
		return "", nil
	}
	ph, args := inPlaceholdersArgs(scope)
	return " WHERE " + col + " IN (" + ph + ")", args
}
func (d *dbStore) attachTags(ctx context.Context, items []model.AssetItem, scope []int64) error {
	if len(items) == 0 {
		return nil
	}
	tagRows, err := d.db.Query(ctx, `SELECT id, name FROM tags`)
	if err != nil {
		return fmt.Errorf("读取标签关联失败: %w", err)
	}
	if len(tagRows.Values) == 0 {
		return nil
	}
	tagNames := make(map[int64]string, len(tagRows.Values))
	for _, r := range tagRows.Values {
		if id := rowInt(r, 0); id > 0 {
			tagNames[id] = rowStr(r, 1)
		}
	}
	filter, args := scopeWhere("item_id", scope)
	rows, err := d.db.Query(ctx, `SELECT item_id, GROUP_CONCAT(tag_id) FROM item_tags`+filter+` GROUP BY item_id`, args...)
	if err != nil {
		return fmt.Errorf("读取标签关联失败: %w", err)
	}
	if len(rows.Values) == 0 {
		return nil
	}
	idxByID := make(map[int64]int, len(items))
	for i := range items {
		if id := parseDBID(items[i].ID); id > 0 {
			idxByID[id] = i
		}
	}
	allTags := make([]string, 0, len(rows.Values)*2)
	for _, r := range rows.Values {
		if len(r) < 2 {
			continue
		}
		idx, ok := idxByID[rowInt(r, 0)]
		if !ok {
			continue
		}
		start := len(allTags)
		forEachCSVInt64(rowStr(r, 1), func(tid int64) {
			if name, exists := tagNames[tid]; exists {
				allTags = append(allTags, name)
			}
		})
		if n := len(allTags) - start; n > 0 {
			sl := allTags[start:len(allTags):len(allTags)]
			for i := 1; i < n; i++ {
				v := sl[i]
				j := i - 1
				for ; j >= 0 && sl[j] > v; j-- {
					sl[j+1] = sl[j]
				}
				sl[j+1] = v
			}
			items[idx].Tags = sl
		}
	}
	return nil
}
func (d *dbStore) attachOCR(ctx context.Context, items []model.AssetItem, scope []int64) error {
	if len(items) == 0 {
		return nil
	}
	filter, args := scopeWhere("item_id", scope)
	rows, err := d.db.Query(ctx, `SELECT item_id, text FROM ocr_text`+filter, args...)
	if err != nil {
		return fmt.Errorf("读取 OCR 正文失败: %w", err)
	}
	ocrMap := rowsToStrMap(rows)
	for i := range items {
		if text, ok := ocrMap[parseDBID(items[i].ID)]; ok {
			items[i].OCR.Text = text
		}
	}
	return nil
}
func (s *LibraryStore) hydrateOCRText(item *model.AssetItem) {
	if s == nil || item == nil || item.OCR.Kind != model.OCRStatusReady || item.OCR.Text != "" || s.db == nil || s.IsLibraryDisconnected {
		return
	}
	if dbID := parseDBID(item.ID); dbID > 0 {
		if rows, err := s.dbQuery(`SELECT text FROM ocr_text WHERE item_id = ?`, dbID); err == nil && len(rows.Values) > 0 {
			item.OCR.Text = rowStr(rows.Values[0], 0)
		}
	}
}
func (s *LibraryStore) hydrateOCRTexts(items []model.AssetItem) {
	if s == nil || len(items) == 0 || s.db == nil || s.IsLibraryDisconnected {
		return
	}
	var needIDs []int64
	for i := range items {
		if items[i].OCR.Kind == model.OCRStatusReady && items[i].OCR.Text == "" {
			if dbID := parseDBID(items[i].ID); dbID > 0 {
				needIDs = append(needIDs, dbID)
			}
		}
	}
	if len(needIDs) == 0 {
		return
	}
	ocrMap := make(map[int64]string, len(needIDs))
	if err := chunked(needIDs, 500, func(chunk []int64) error {
		ph, args := inPlaceholdersArgs(chunk)
		rows, err := s.dbQuery(`SELECT item_id, text FROM ocr_text WHERE item_id IN (`+ph+`)`, args...)
		if err != nil {
			return err
		}
		for _, r := range rows.Values {
			if len(r) == 2 {
				ocrMap[rowInt(r, 0)] = rowStr(r, 1)
			}
		}
		return nil
	}); err != nil || len(ocrMap) == 0 {
		return
	}
	for i := range items {
		if items[i].OCR.Kind == model.OCRStatusReady && items[i].OCR.Text == "" {
			if txt, ok := ocrMap[parseDBID(items[i].ID)]; ok {
				items[i].OCR.Text = txt
			}
		}
	}
}
func (s *LibraryStore) LoadItemDetailExtras(id, uid string, needOCR bool) (ocrText string, sources, derived []model.ItemRelation, err error) {
	defer catchErr(&err)
	if s == nil || s.db == nil || s.IsLibraryDisconnected {
		return "", nil, nil, nil
	}
	normUID, hasUID := "", false
	if trim(uid) != "" {
		normUID, hasUID = identity.ParseULID(uid)
		guardf(!hasUID, "uid 格式非法: %q", uid)
	}
	dbID := parseDBID(id)
	if !hasUID && (!needOCR || dbID <= 0) {
		return "", nil, nil, nil
	}
	var parts []string
	var args []any
	if hasUID {
		parts = append(parts, `SELECT 0 AS grp, from_uid, to_uid, kind, created_at, '' AS txt FROM item_relations WHERE from_uid = ?`, `SELECT 1 AS grp, from_uid, to_uid, kind, created_at, '' AS txt FROM item_relations WHERE to_uid = ?`)
		args = append(args, normUID, normUID)
	}
	if needOCR && dbID > 0 {
		parts, args = append(parts, `SELECT 2 AS grp, '' AS from_uid, '' AS to_uid, '' AS kind, 0 AS created_at, text AS txt FROM ocr_text WHERE item_id = ?`), append(args, dbID)
	}
	rows := mustWrap(s.dbQuery(`SELECT grp, from_uid, to_uid, kind, created_at, txt FROM (`+strings.Join(parts, ` UNION ALL `)+`) ORDER BY grp ASC, created_at DESC`, args...))("查询条目详情关联数据失败")
	for _, r := range rows.Values {
		if len(r) < 6 {
			continue
		}
		switch rowInt(r, 0) {
		case 0:
			sources = append(sources, model.ItemRelation{FromUID: rowStr(r, 1), ToUID: rowStr(r, 2), Kind: model.RelationKind(rowStr(r, 3)), CreatedAt: time.UnixMilli(rowInt(r, 4))})
		case 1:
			derived = append(derived, model.ItemRelation{FromUID: rowStr(r, 1), ToUID: rowStr(r, 2), Kind: model.RelationKind(rowStr(r, 3)), CreatedAt: time.UnixMilli(rowInt(r, 4))})
		case 2:
			ocrText = rowStr(r, 5)
		}
	}
	return ocrText, sources, derived, nil
}
func (s *LibraryStore) TextExcerpts(ids []string) map[string]string {
	out := make(map[string]string, len(ids))
	if s.db == nil || s.IsLibraryDisconnected || len(ids) == 0 {
		return out
	}
	if s.excerptCacheRev != s.searchRevision {
		s.excerptCache, s.excerptCacheRev = nil, s.searchRevision
	}
	seen, dbIDs := make(map[int64]struct{}, len(ids)), make([]int64, 0, len(ids))
	for _, id := range ids {
		dbID := parseDBID(trim(id))
		if _, dup := seen[dbID]; dbID <= 0 || dup {
			continue
		}
		seen[dbID] = struct{}{}
		if cached, ok := s.excerptCache[dbID]; ok {
			if cached != "" {
				out[dbItemID(dbID)] = cached
			}
			continue
		}
		dbIDs = append(dbIDs, dbID)
	}
	if len(dbIDs) == 0 {
		return out
	}
	if s.excerptCache == nil {
		s.excerptCache = make(map[int64]string, len(dbIDs))
	}
	_ = chunked(dbIDs, 500, func(chunk []int64) error {
		ph, args := inPlaceholdersArgs(chunk)
		rows, err := s.dbQuery(`SELECT id, substr(body, 1, 4096) FROM items WHERE deleted_at IS NULL AND id IN (`+ph+`)`, args...)
		if err != nil {
			s.notifyMain(model.NoticeError, fmt.Sprintf("读取文本卡正文节选失败：%v", err))
			return err
		}
		for _, id := range chunk {
			s.excerptCache[id] = ""
		}
		for _, r := range rows.Values {
			if dbID, body := rowInt(r, 0), rowStr(r, 1); dbID > 0 && trim(body) != "" {
				s.excerptCache[dbID], out[dbItemID(dbID)] = body, body
			}
		}
		return nil
	})
	return out
}
func itemThumbStatusForInsert(item model.AssetItem) model.OCRStatusKind {
	return pick(item.ThumbStatus != "", item.ThumbStatus, model.OCRStatusNotApplicable)
}
func parseDBID(id string) int64 {
	if len(id) < 3 || id[0] != 'a' || id[1] != '-' {
		return -1
	}
	var n int64
	for i := 2; i < len(id); i++ {
		if id[i] < '0' || id[i] > '9' {
			return -1
		}
		n = n*10 + int64(id[i]-'0')
	}
	return n
}
func (d *dbStore) ftsQueryWithLikeFallback(ctx context.Context, ftsSQL, likeCols string, keywords []string) (sqlite.Rows, bool, error) {
	expr, ok := schema.BuildFTSMatchQuery(keywords)
	if !ok {
		return sqlite.Rows{}, false, nil
	}
	rows, err := d.db.Query(ctx, ftsSQL, expr)
	if err != nil {
		single, isSingle := schema.SingleRuneKeyword(keywords)
		if !isSingle {
			return sqlite.Rows{}, false, fmt.Errorf("搜索执行失败: %w", err)
		}
		p := "%" + schema.EscapeLikePattern(single) + "%"
		if rows, err = d.db.Query(ctx, `SELECT `+likeCols+` FROM items WHERE `+itemLikeSearchWhere+` ORDER BY created_at DESC, id DESC`, p, p, p, p, p, p); err != nil {
			return sqlite.Rows{}, false, fmt.Errorf("搜索执行失败（单字 LIKE 兜底同样失败）: %w", err)
		}
	}
	return rows, true, nil
}
func (d *dbStore) ftsSearchItemDBIDs(ctx context.Context, keywords []string) ([]int64, error) {
	if len(keywords) == 0 {
		return nil, nil
	}
	rows, ok, err := d.ftsQueryWithLikeFallback(ctx, `SELECT GROUP_CONCAT(rowid) FROM items_fts WHERE items_fts MATCH ?`, "GROUP_CONCAT(id)", keywords)
	if err != nil || !ok || len(rows.Values) == 0 {
		return nil, err
	}
	csv := rowStr(rows.Values[0], 0)
	if csv == "" {
		return nil, nil
	}
	ids := make([]int64, 0, 1+strings.Count(csv, ","))
	forEachCSVInt64(csv, func(id int64) {
		if id > 0 {
			ids = append(ids, id)
		}
	})
	return ids, nil
}
func forEachCSVInt64(csv string, fn func(int64)) {
	var cur int64
	hasNum := false
	for i := 0; i <= len(csv); i++ {
		if i < len(csv) && csv[i] >= '0' && csv[i] <= '9' {
			cur, hasNum = cur*10+int64(csv[i]-'0'), true
		} else if hasNum {
			fn(cur)
			cur, hasNum = 0, false
		}
	}
}
func (d *dbStore) ftsSearchItems(ctx context.Context, keywords []string, loc libfs.LibraryLocation) (items []model.AssetItem, err error) {
	defer catchErr(&err)
	if len(keywords) == 0 {
		return d.loadAllItems(ctx, loc)
	}
	cols := must(d.itemSelectColumnsFor(ctx))
	rows, ok, qErr := d.ftsQueryWithLikeFallback(ctx, `SELECT `+cols+` FROM items WHERE deleted_at IS NULL AND id IN (SELECT rowid FROM items_fts WHERE items_fts MATCH ?) ORDER BY created_at DESC, id DESC`, cols, keywords)
	check(qErr)
	if !ok {
		return nil, nil
	}
	items = scanItemRows(rows, loc, d.mounts)
	scope := itemDBIDs(items)
	check(d.attachTags(ctx, items, scope))
	check(d.attachOCR(ctx, items, scope))
	check(d.attachMediaFacts(ctx, items, scope))
	return items, d.attachVisualFacts(ctx, items)
}
func (d *dbStore) cleanLegacyFailedOCRFTSOnce(ctx context.Context, items []model.AssetItem) (_ int, err error) {
	defer catchErr(&err)
	if must(d.queryStr(ctx, "读取 FTS 历史清理标记", `SELECT value FROM meta WHERE key = ?`, metaKeyFTSFailedOCRCleaned)) == "1" {
		return 0, nil
	}
	var failed []model.AssetItem
	for _, it := range items {
		if it.OCR.Kind == model.OCRStatusFailed && itemDBID(it) > 0 {
			failed = append(failed, it)
		}
	}
	stmts := append(make([]sqlite.Statement, 0, len(failed)*2+2), stmt(`DELETE FROM ocr_text WHERE item_id IN (SELECT id FROM items WHERE ocr_status = ?)`, string(model.OCRStatusFailed)))
	for _, it := range failed {
		dbID := itemDBID(it)
		body := must(d.queryStr(ctx, "读取条目正文", `SELECT body FROM items WHERE id = ?`, dbID))
		it.OCR.Text = ""
		stmts = appendFTSReplace(stmts, dbID, schema.BuildItemFTSBody(it, body))
	}
	mustWrap(d.db.Transaction(ctx, append(stmts, stmt(`INSERT OR REPLACE INTO meta(key, value) VALUES (?, '1')`, metaKeyFTSFailedOCRCleaned))))("清理历史 failed OCR FTS 诊断失败")
	return len(failed), nil
}
func (d *dbStore) rebuildAllFTS(ctx context.Context, items []model.AssetItem) (err error) {
	defer catchErr(&err)
	bodyRows, ocrRows := mustWrap(d.db.Query(ctx, `SELECT id, IFNULL(body, '') FROM items WHERE deleted_at IS NULL`))("读取条目正文用于重建 FTS 失败"), mustWrap(d.db.Query(ctx, `SELECT item_id, text FROM ocr_text`))("读取条目 OCR 正文用于重建 FTS 失败")
	bodies, ocrTexts, stmts := rowsToStrMap(bodyRows), rowsToStrMap(ocrRows), append(make([]sqlite.Statement, 0, len(items)+3), stmt(`DELETE FROM ocr_text WHERE item_id IN (SELECT id FROM items WHERE ocr_status <> ?)`, string(model.OCRStatusReady)), stmt(`DELETE FROM items_fts`))
	for _, it := range items {
		if dbID := itemDBID(it); dbID > 0 {
			if it.OCR.Kind == model.OCRStatusReady && it.OCR.Text == "" {
				it.OCR.Text = ocrTexts[dbID]
			}
			stmts = append(stmts, stmt(`INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, dbID, schema.BuildItemFTSBody(it, bodies[dbID])))
		}
	}
	mustWrap(d.db.Transaction(ctx, append(stmts, stmt(`INSERT OR REPLACE INTO meta(key, value) VALUES (?, '1')`, metaKeyFTSFailedOCRCleaned))))("重建全文检索索引失败")
	return nil
}
func (d *dbStore) purgeExpiredSoftDeletedNotesAndLinks(ctx context.Context, cutoffMs int64) ([]string, error) {
	rows, err := d.db.Query(ctx, `SELECT id FROM items WHERE deleted_at IS NOT NULL AND deleted_at <= ? AND kind IN (?, ?) AND (COALESCE(TRIM(external_source), '') = '' OR COALESCE(TRIM(external_id), '') = '') ORDER BY id ASC`, cutoffMs, string(model.AssetKindNote), string(model.AssetKindLink))
	if err != nil {
		return nil, fmt.Errorf("查询过期软删除文本/链接失败: %w", err)
	}
	var dbIDs []int64
	var itemIDs []string
	for _, raw := range rows.Values {
		if id := rowInt(raw, 0); id > 0 {
			dbIDs, itemIDs = append(dbIDs, id), append(itemIDs, dbItemID(id))
		}
	}
	if len(dbIDs) == 0 {
		return nil, nil
	}
	return itemIDs, d.hardDeleteItemsByIDs(ctx, dbIDs)
}
func (d *dbStore) softDeletedFileRows(ctx context.Context, mountID *int64) ([]softDeletedFileRow, error) {
	q, args := `SELECT id, trash_path FROM items WHERE deleted_at IS NOT NULL AND kind NOT IN (?, ?) AND trash_path IS NOT NULL AND TRIM(trash_path) <> '' AND (COALESCE(TRIM(external_source), '') = '' OR COALESCE(TRIM(external_id), '') = '')`, []any{string(model.AssetKindNote), string(model.AssetKindLink)}
	if mountID != nil {
		q, args = q+` AND mount_id = ?`, append(args, *mountID)
	}
	rows, err := d.db.Query(ctx, q+` ORDER BY id ASC`, args...)
	if err != nil {
		return nil, fmt.Errorf("查询待核验废纸篓的软删除条目失败: %w", err)
	}
	out := make([]softDeletedFileRow, 0, len(rows.Values))
	for _, r := range rows.Values {
		if id, tp := rowInt(r, 0), rowStr(r, 1); id > 0 && trim(tp) != "" {
			out = append(out, softDeletedFileRow{id, tp})
		}
	}
	return out, nil
}
func (d *dbStore) hardDeleteItemsByIDs(ctx context.Context, dbIDs []int64) error {
	stmts := make([]sqlite.Statement, 0, len(dbIDs)*3+1)
	for _, id := range dbIDs {
		if id > 0 {
			stmts = append(stmts, stmt(`DELETE FROM item_relations WHERE from_uid IN (SELECT uid FROM items WHERE id = ?) OR to_uid IN (SELECT uid FROM items WHERE id = ?)`, id, id), stmt(`DELETE FROM meta WHERE key=?||(SELECT uid FROM items WHERE id=?)`, factPrefix, id), stmt(`DELETE FROM items WHERE id = ?`, id), stmt(`DELETE FROM items_fts WHERE rowid = ?`, id))
		}
	}
	if len(stmts) == 0 {
		return nil
	}
	if _, err := d.db.Transaction(ctx, append(stmts, stmt(`DELETE FROM tags WHERE id NOT IN (SELECT DISTINCT tag_id FROM item_tags)`))); err != nil {
		return fmt.Errorf("批量物理清除软删除条目失败: %w", err)
	}
	return nil
}
func itemDBIDs(items []model.AssetItem) []int64 {
	if len(items) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(items))
	for _, it := range items {
		if id := itemDBID(it); id > 0 {
			ids = append(ids, id)
		}
	}
	return ids
}
func dbItemID(id int64) string {
	if id >= 0 && id < smallDBIDCacheSize {
		return smallDBIDs[id]
	}
	return "a-" + strconv.FormatInt(id, 10)
}
func itemDBID(item model.AssetItem) int64 { return parseDBID(item.ID) }
func itemTagIDs(stmts []sqlite.Statement, item model.AssetItem) []sqlite.Statement {
	tags, dbID := slices.Clone(item.Tags), itemDBID(item)
	slices.Sort(tags)
	for _, tag := range tags {
		stmts = append(stmts, stmt(`INSERT OR IGNORE INTO tags(name) VALUES (?)`, tag))
	}
	for _, tag := range tags {
		stmts = append(stmts, stmt(`INSERT OR IGNORE INTO item_tags(item_id, tag_id) SELECT ?, (SELECT id FROM tags WHERE name = ?)`, dbID, tag))
	}
	return stmts
}
func (d *dbStore) attachExternalFacts(ctx context.Context, items []model.AssetItem) (err error) {
	defer catchErr(&err)
	if len(items) == 0 {
		return nil
	}
	for i := range items {
		items[i].MediaIndex = -1
	}
	cols := mustWrap(d.itemsTableColumns(ctx))("检查外部列失败")
	if !cols["external_id"] || !cols["external_meta"] {
		return nil
	}
	rows := mustWrap(d.db.Query(ctx, `SELECT id, COALESCE(external_id, ''), COALESCE(external_meta, '') FROM items WHERE external_id IS NOT NULL OR external_meta IS NOT NULL`))("读取外部条目标识失败")
	if len(rows.Values) == 0 {
		return nil
	}
	index := make(map[int64]int, len(items))
	for i := range items {
		if id := itemDBID(items[i]); id > 0 {
			index[id] = i
		}
	}
	for _, r := range rows.Values {
		if len(r) >= 3 {
			if target, ok := index[rowInt(r, 0)]; ok {
				extID, metaJSON := rowStr(r, 1), rowStr(r, 2)
				items[target].ExternalID = extID
				items[target].MediaIndex, items[target].HasExternalVideo = model.ExternalMediaFacts(extID, metaJSON)
				model.AttachExternalMetaFacts(&items[target], metaJSON)
			}
		}
	}
	return nil
}
func (d *dbStore) queryItemBody(ctx context.Context, id int64) (string, error) {
	return d.queryStr(ctx, "读取条目正文", `SELECT body FROM items WHERE id = ?`, id)
}
