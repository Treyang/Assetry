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
	itemSelectColumns          = `id, kind, storage, rel_path, name, ext, size, source_path, url, body, note, created_at, updated_at, missing, ocr_status, ocr_error, ocr_attempts, sha256, inode, thumb_status, external_source, uid, mount_id, space, asset_tier, tier_locked, pixel_w, pixel_h`
	itemLikeSearchWhere        = `deleted_at IS NULL AND (name LIKE ? ESCAPE '\' OR IFNULL(note, '') LIKE ? ESCAPE '\' OR IFNULL(url, '') LIKE ? ESCAPE '\' OR IFNULL(body, '') LIKE ? ESCAPE '\' OR id IN (SELECT item_id FROM ocr_text WHERE text LIKE ? ESCAPE '\') OR id IN (SELECT it.item_id FROM item_tags it JOIN tags t ON t.id = it.tag_id WHERE t.name LIKE ? ESCAPE '\'))`
	SoftDeleteRetention        = 30 * 24 * time.Hour
	metaKeyFTSFailedOCRCleaned = "fts_failed_ocr_cleaned"
)

type (
	dbStore struct {
		db        *sqlite.DB
		mounts    map[int64]model.Mount
		itemsCols map[string]bool
	}
	softDeletedFileRow struct {
		id        int64
		trashPath string
	}
)

var optionalItemSelectCols = []struct{ name, fallback string }{
	{"external_source", "'' AS external_source"}, {"uid", "'' AS uid"}, {"mount_id", "0 AS mount_id"},
	{"space", "'mount' AS space"}, {"asset_tier", "'' AS asset_tier"}, {"tier_locked", "0 AS tier_locked"},
	{"pixel_w", "0 AS pixel_w"}, {"pixel_h", "0 AS pixel_h"},
}

func (d *dbStore) itemsTableColumns(ctx context.Context) (map[string]bool, error) {
	if d.itemsCols != nil {
		return d.itemsCols, nil
	}
	cols, err := schema.TableColumns(ctx, d.db, "items")
	if err == nil {
		d.itemsCols = cols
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
func dbCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 15*time.Second)
}
func appendFTSReplace(stmts []sqlite.Statement, id int64, body string) []sqlite.Statement {
	return append(stmts,
		sqlite.Statement{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{id}},
		sqlite.Statement{SQL: `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, Args: []any{id, body}},
	)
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
func normalizeInsertV4Fields(item model.AssetItem) (uid string, mountIDArg any, space model.ItemSpace, tierArg any, tierLocked int) {
	if norm, ok := identity.ParseULID(item.UID); ok {
		uid = norm
	} else {
		uid = identity.NewULID(item.CreatedAt)
	}
	if item.MountID > 0 {
		mountIDArg = item.MountID
	}
	if space = item.Space; space == "" {
		space = model.ItemSpaceMount
	}
	if item.AssetTier == model.AssetTierAsset || item.AssetTier == model.AssetTierSource {
		tierArg = string(item.AssetTier)
	}
	if item.TierLocked {
		tierLocked = 1
	}
	return
}
func appendInsertPostStmts(stmts []sqlite.Statement, rec ingest.ItemRecord) []sqlite.Statement {
	tags := slices.Clone(rec.Item.Tags)
	slices.Sort(tags)
	for _, tag := range tags {
		stmts = append(stmts, sqlite.Statement{SQL: `INSERT OR IGNORE INTO tags(name) VALUES (?)`, Args: []any{tag}}, sqlite.Statement{SQL: `INSERT OR IGNORE INTO item_tags(item_id, tag_id) SELECT (SELECT MAX(id) FROM items), (SELECT id FROM tags WHERE name = ?)`, Args: []any{tag}})
	}
	if rec.Item.OCR.Kind == model.OCRStatusReady && rec.OCRText != "" {
		stmts = append(stmts, sqlite.Statement{SQL: `INSERT OR REPLACE INTO ocr_text(item_id, text) VALUES ((SELECT MAX(id) FROM items), ?)`, Args: []any{rec.OCRText}})
	}
	return append(stmts, sqlite.Statement{SQL: `INSERT INTO items_fts(rowid, body) VALUES ((SELECT MAX(id) FROM items), ?)`, Args: []any{schema.BuildItemFTSBody(rec.Item, rec.Body)}})
}
func (d *dbStore) insertItem(ctx context.Context, rec ingest.ItemRecord) (model.AssetItem, error) {
	uid, mountIDArg, space, tierArg, tierLocked := normalizeInsertV4Fields(rec.Item)
	stmts := []sqlite.Statement{{SQL: `INSERT INTO items (kind, storage, rel_path, name, ext, size, mtime, sha256, source_path, url, body, note, created_at, updated_at, ocr_status, ocr_error, ocr_attempts, thumb_status, uid, mount_id, space, asset_tier, tier_locked, pixel_w, pixel_h) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'pending', ?, ?, ?, ?, ?, ?, ?)`, Args: []any{string(rec.Item.Kind), schema.NullableString(rec.Storage), schema.NullableString(rec.RelPath), rec.Name, schema.NullableString(rec.Ext), rec.Size, rec.Mtime, schema.NullableString(rec.Sha256), schema.NullableString(rec.SourcePath), schema.NullableString(rec.URL), schema.NullableString(rec.Body), schema.NullableString(rec.Item.Note), rec.Item.CreatedAt.UnixMilli(), rec.Item.UpdatedAt.UnixMilli(), string(rec.Item.OCR.Kind), schema.NullableString(rec.Item.OCR.Error), rec.Item.OCR.Attempts, uid, mountIDArg, string(space), tierArg, tierLocked, rec.Item.PixelWidth, rec.Item.PixelHeight}}}
	results, err := d.db.Transaction(ctx, appendInsertPostStmts(stmts, rec))
	if err != nil {
		return model.AssetItem{}, fmt.Errorf("写入条目与索引失败: %w", err)
	}
	rec.Item.ID, rec.Item.UID, rec.Item.Storage, rec.Item.RelativePath, rec.Item.Sha256 = dbItemID(results[0].LastInsertID), uid, rec.Storage, rec.RelPath, rec.Sha256
	return rec.Item, nil
}
func (d *dbStore) updateItemMutable(ctx context.Context, item model.AssetItem) error {
	id := itemDBID(item)
	if id <= 0 {
		return fmt.Errorf("条目尚未落库，无法更新: %s", item.ID)
	}
	existingBody, err := d.queryItemBody(ctx, id)
	if err != nil {
		return err
	}
	updatedAtMs := item.UpdatedAt.UnixMilli()
	if updatedAtMs <= 0 {
		updatedAtMs = time.Now().UnixMilli()
	}
	var stmts []sqlite.Statement
	if item.Kind == model.AssetKindNote && !model.IsXPostItem(item) {
		existingBody = item.Note
		stmts = append(stmts, sqlite.Statement{SQL: `UPDATE items SET name = ?, note = ?, body = ?, url = ?, updated_at = ? WHERE id = ?`, Args: []any{item.Title, schema.NullableString(item.Note), schema.NullableString(item.Note), schema.NullableString(item.SourceURL), updatedAtMs, id}})
	} else {
		stmts = append(stmts, sqlite.Statement{SQL: `UPDATE items SET name = ?, note = ?, url = ?, updated_at = ? WHERE id = ?`, Args: []any{item.Title, schema.NullableString(item.Note), schema.NullableString(item.SourceURL), updatedAtMs, id}})
	}
	if mergedMeta, changed, metaErr := d.buildItemMetaUpdates(ctx, id, item); metaErr != nil {
		return fmt.Errorf("合并外部元信息失败: %w", metaErr)
	} else if changed {
		stmts = append(stmts, sqlite.Statement{SQL: `UPDATE items SET external_meta = ? WHERE id = ?`, Args: []any{mergedMeta, id}})
	}
	ftsItem := item
	if ftsItem.OCR.Kind == model.OCRStatusReady && ftsItem.OCR.Text == "" {
		if ocrTxt, ocrErr := d.queryItemOCRText(ctx, id); ocrErr == nil {
			ftsItem.OCR.Text = ocrTxt
		}
	}
	stmts = append(stmts, sqlite.Statement{SQL: `DELETE FROM item_tags WHERE item_id = ?`, Args: []any{id}}, sqlite.Statement{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{id}})
	stmts = append(itemTagIDs(stmts, item), sqlite.Statement{SQL: `DELETE FROM tags WHERE id NOT IN (SELECT DISTINCT tag_id FROM item_tags)`}, sqlite.Statement{SQL: `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, Args: []any{id, schema.BuildItemFTSBody(ftsItem, existingBody)}})
	if _, err := d.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("更新条目失败: %w", err)
	}
	return nil
}
func (d *dbStore) queryItemBody(ctx context.Context, id int64) (string, error) {
	rows, err := d.db.Query(ctx, `SELECT body FROM items WHERE id = ?`, id)
	if err != nil {
		return "", fmt.Errorf("读取条目正文失败: %w", err)
	}
	if len(rows.Values) > 0 {
		return rowStr(rows.Values[0], 0), nil
	}
	return "", nil
}
func (d *dbStore) queryItemOCRText(ctx context.Context, id int64) (string, error) {
	rows, err := d.db.Query(ctx, `SELECT text FROM ocr_text WHERE item_id = ?`, id)
	if err != nil {
		return "", fmt.Errorf("读取条目 OCR 正文失败: %w", err)
	}
	if len(rows.Values) > 0 {
		return rowStr(rows.Values[0], 0), nil
	}
	return "", nil
}
func decodeExistingExternalMeta(rawMeta string) (map[string]any, error) {
	trimmed := strings.TrimSpace(rawMeta)
	if trimmed == "" {
		return map[string]any{}, nil
	}
	var decoded any
	if err := json.Unmarshal([]byte(trimmed), &decoded); err != nil {
		return nil, fmt.Errorf("已有外部元信息不是合法 JSON（已中止写入，未做任何改动）: %w", err)
	}
	meta, ok := decoded.(map[string]any)
	if !ok || meta == nil {
		return nil, fmt.Errorf("已有外部元信息不是 JSON 对象（已中止写入，未做任何改动）")
	}
	return meta, nil
}
func setIfMissing(m map[string]any, k, v string) {
	if v != "" {
		if _, exists := m[k]; !exists {
			m[k] = v
		}
	}
}
func (d *dbStore) buildItemMetaUpdates(ctx context.Context, id int64, item model.AssetItem) (string, bool, error) {
	needLock, needLegacy := item.TitleLocked && (model.IsCollectionItem(item) || model.IsXPostItem(item)), model.IsXPostItem(item) && strings.TrimSpace(item.ExternalPostText) != ""
	if !needLock && !needLegacy {
		return "", false, nil
	}
	rows, err := d.db.Query(ctx, `SELECT COALESCE(external_meta, '') FROM items WHERE id = ?`, id)
	if err != nil {
		return "", false, err
	}
	rawMeta := ""
	if len(rows.Values) > 0 {
		rawMeta = rowStr(rows.Values[0], 0)
	}
	meta, err := decodeExistingExternalMeta(rawMeta)
	if err != nil {
		return "", false, fmt.Errorf("条目 %s 的 %w", dbItemID(id), err)
	}
	changed := false
	if needLegacy {
		if existingText, _ := meta["text"].(string); strings.TrimSpace(existingText) == "" {
			meta["text"] = model.TruncateUTF8Bytes([]byte(strings.TrimSpace(item.ExternalPostText)), 8000)
			setIfMissing(meta, "author_name", item.ExternalAuthorName)
			setIfMissing(meta, "author_handle", item.ExternalAuthorHandle)
			if item.ExternalQuotedText != "" || item.ExternalQuotedAuthor != "" || item.ExternalQuotedURL != "" {
				q, _ := meta["quoted_tweet"].(map[string]any)
				if q == nil {
					q = map[string]any{}
				}
				if existingQT, _ := q["text"].(string); strings.TrimSpace(existingQT) == "" && item.ExternalQuotedText != "" {
					q["text"] = model.TruncateUTF8Bytes([]byte(strings.TrimSpace(item.ExternalQuotedText)), 2000)
				}
				setIfMissing(q, "author_name", item.ExternalQuotedAuthor)
				setIfMissing(q, "url", item.ExternalQuotedURL)
				meta["quoted_tweet"] = q
			}
			changed = true
		}
	}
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
func (d *dbStore) setItemOCR(ctx context.Context, item model.AssetItem) error {
	id := itemDBID(item)
	if id <= 0 {
		return fmt.Errorf("条目尚未落库，无法写入 OCR 状态: %s", item.ID)
	}
	existingBody, err := d.queryItemBody(ctx, id)
	if err != nil {
		return err
	}
	updatedAtMs := item.UpdatedAt.UnixMilli()
	if updatedAtMs <= 0 {
		updatedAtMs = time.Now().UnixMilli()
	}
	stmts := []sqlite.Statement{{SQL: `UPDATE items SET ocr_status = ?, ocr_error = ?, ocr_attempts = ?, updated_at = ? WHERE id = ?`, Args: []any{string(item.OCR.Kind), schema.NullableString(item.OCR.Error), item.OCR.Attempts, updatedAtMs, id}}, {SQL: `DELETE FROM ocr_text WHERE item_id = ?`, Args: []any{id}}}
	if item.OCR.Kind == model.OCRStatusReady && item.OCR.Text != "" {
		stmts = append(stmts, sqlite.Statement{SQL: `INSERT INTO ocr_text(item_id, text) VALUES (?, ?)`, Args: []any{id, item.OCR.Text}})
	}
	stmts = append(stmts, sqlite.Statement{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{id}}, sqlite.Statement{SQL: `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, Args: []any{id, schema.BuildItemFTSBody(item, existingBody)}})
	if _, err := d.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("写入 OCR 状态失败: %w", err)
	}
	return nil
}
func (d *dbStore) softDeleteItem(ctx context.Context, id, trashPath string, deletedAtMs int64) error {
	dbID := parseDBID(id)
	if dbID <= 0 || deletedAtMs <= 0 {
		return fmt.Errorf("条目尚未落库或删除时间戳无效，无法删除: %s", id)
	}
	if _, err := d.db.Transaction(ctx, []sqlite.Statement{{SQL: `UPDATE items SET deleted_at = ?, trash_path = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`, Args: []any{deletedAtMs, schema.NullableString(trashPath), deletedAtMs, dbID}}, {SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{dbID}}}); err != nil {
		return fmt.Errorf("删除条目失败: %w", err)
	}
	return nil
}
func (d *dbStore) updateTrashPath(ctx context.Context, id, trashPath string) error {
	dbID := parseDBID(id)
	if dbID <= 0 {
		return fmt.Errorf("条目尚未落库，无法更新废纸篓路径: %s", id)
	}
	if _, err := d.db.Transaction(ctx, []sqlite.Statement{{SQL: `UPDATE items SET trash_path = ? WHERE id = ? AND deleted_at IS NOT NULL`, Args: []any{schema.NullableString(trashPath), dbID}}}); err != nil {
		return fmt.Errorf("更新废纸篓路径失败: %w", err)
	}
	return nil
}
func (d *dbStore) restoreItem(ctx context.Context, item model.AssetItem, relPath string, restoredAtMs int64) error {
	dbID := itemDBID(item)
	if dbID <= 0 || restoredAtMs <= 0 {
		return fmt.Errorf("条目尚未落库或撤回时间戳无效，无法撤回: %s", item.ID)
	}
	existingBody, err := d.queryItemBody(ctx, dbID)
	if err != nil {
		return err
	}
	if _, err := d.db.Transaction(ctx, []sqlite.Statement{{SQL: `UPDATE items SET deleted_at = NULL, trash_path = NULL, rel_path = ?, updated_at = ? WHERE id = ?`, Args: []any{schema.NullableString(relPath), restoredAtMs, dbID}}, {SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{dbID}}, {SQL: `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, Args: []any{dbID, schema.BuildItemFTSBody(item, existingBody)}}}); err != nil {
		return fmt.Errorf("撤回条目失败: %w", err)
	}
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
			parts[i] = c.name
		} else {
			parts[i], allPresent = c.fallback, false
		}
	}
	if allPresent {
		return itemSelectColumns, nil
	}
	return "id, kind, storage, rel_path, name, ext, size, source_path, url, body, note, created_at, updated_at, missing, ocr_status, ocr_error, ocr_attempts, sha256, inode, thumb_status, " + strings.Join(parts, ", "), nil
}
func (d *dbStore) loadAllItems(ctx context.Context, loc libfs.LibraryLocation) ([]model.AssetItem, error) {
	selectCols, err := d.itemSelectColumnsFor(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := d.db.Query(ctx, `SELECT `+selectCols+` FROM items WHERE deleted_at IS NULL ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, fmt.Errorf("读取条目列表失败: %w", err)
	}
	items := scanItemRows(rows, loc, d.mounts)
	// 仅加载标签，不把全部 OCR 长文本常驻 baseItems 内存；OCR 正文在详情/单项读取时按需加载。
	if err := d.attachTags(ctx, items, nil); err != nil {
		return nil, err
	}
	return items, d.attachVisualFacts(ctx, items)
}
func scanItemRows(rows sqlite.Rows, loc libfs.LibraryLocation, mounts map[int64]model.Mount) []model.AssetItem {
	items := make([]model.AssetItem, len(rows.Values))
	for i, row := range rows.Values {
		items[i] = assetItemFromRow(row)
		fillItemFilePath(&items[i], row, loc, mounts)
	}
	return items
}
func assetItemFromRow(row []any) model.AssetItem {
	created, updated := time.UnixMilli(rowInt(row, 11)), time.UnixMilli(rowInt(row, 12))
	if updated.IsZero() || updated.UnixMilli() <= 0 {
		updated = created
	}
	kind, note, space := model.AssetKind(rowStr(row, 1)), rowStr(row, 10), model.ItemSpace(rowStr(row, 23))
	if kind == model.AssetKindNote && note == "" {
		note = rowStr(row, 9)
	}
	if space == "" {
		space = model.ItemSpaceMount
	}
	item := model.AssetItem{ID: dbItemID(rowInt(row, 0)), UID: rowStr(row, 21), MountID: rowInt(row, 22), Space: space, AssetTier: model.AssetTier(rowStr(row, 24)), TierLocked: rowInt(row, 25) != 0, Kind: kind, Title: rowStr(row, 4), Note: note, SourceURL: rowStr(row, 8), CreatedAt: created, UpdatedAt: updated, Storage: rowStr(row, 2), Sha256: rowStr(row, 17), ThumbStatus: model.OCRStatusKind(rowStr(row, 19)), Ext: rowStr(row, 5), SizeBytes: rowInt(row, 6), ExternalSource: rowStr(row, 20), OCR: model.OCRStatus{Kind: model.OCRStatusKind(rowStr(row, 14)), Error: rowStr(row, 15), Attempts: int(rowInt(row, 16))}}
	switch kind {
	case model.AssetKindLink:
		item.AspectRatio = 1.38
	case model.AssetKindNote:
		item.BodyRuneCount, item.BodyBytes, item.AspectRatio = utf8.RuneCountInString(note), len(note), 1.18
	case model.AssetKindImage:
		if pw, ph := int(rowInt(row, 26)), int(rowInt(row, 27)); pw > 0 && ph > 0 {
			item.PixelWidth, item.PixelHeight, item.AspectRatio = pw, ph, max(0.52, min(2.2, float64(pw)/float64(ph)))
		} else {
			item.AspectRatio = 1.28
		}
	}
	return item
}
func fillItemFilePath(item *model.AssetItem, row []any, loc libfs.LibraryLocation, mounts map[int64]model.Mount) {
	relPath := rowStr(row, 3)
	if item.Title == "" {
		item.Title = rowStr(row, 4)
	}
	if item.Ext == "" {
		item.Ext = rowStr(row, 5)
	}
	fileRoot, mountOffline := loc.RootPath, false
	if item.MountID > 0 && mounts != nil {
		if m, ok := mounts[item.MountID]; ok {
			item.MountUID, mountOffline = m.UID, m.State == model.MountStateOffline
			if m.RootPath != "" {
				fileRoot = m.RootPath
			}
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
	if dbSize := rowInt(row, 6); dbSize > 0 && item.SizeBytes <= 0 {
		item.SizeBytes = dbSize
	}
	if fileRoot == "" {
		return
	}
	item.LocalFilePath = filepath.Join(fileRoot, filepath.FromSlash(relPath))
	if loc.RootPath != "" {
		item.ThumbPath = thumbDisplayPath(&loc, *item, item.ThumbStatus)
	}
	if mountOffline {
		return
	}
	if rowInt(row, 13) != 0 {
		item.FileHealth = model.FileHealth{Missing: true, ExpectedRelativePath: relPath}
	} else if item.Kind == model.AssetKindImage && item.AspectRatio <= 0 {
		item.AspectRatio = 1.28
	}
}
func (d *dbStore) attachTags(ctx context.Context, items []model.AssetItem, scope []int64) error {
	if len(items) == 0 {
		return nil
	}
	filter, args := "", []any(nil)
	if len(scope) > 0 {
		ph, inArgs := inPlaceholdersArgs(scope)
		filter, args = " WHERE item_id IN ("+ph+")", inArgs
	}
	tagRows, err := d.db.Query(ctx, `SELECT it.item_id, t.name FROM item_tags it JOIN tags t ON t.id = it.tag_id`+filter+` ORDER BY t.name`, args...)
	if err != nil {
		return fmt.Errorf("读取标签关联失败: %w", err)
	}
	if len(tagRows.Values) == 0 {
		return nil
	}
	tagMap := make(map[int64][]string, len(tagRows.Values))
	for _, row := range tagRows.Values {
		if len(row) == 2 {
			id := rowInt(row, 0)
			tagMap[id] = append(tagMap[id], rowStr(row, 1))
		}
	}
	for i := range items {
		if tags, ok := tagMap[parseDBID(items[i].ID)]; ok {
			items[i].Tags = tags
		}
	}
	return nil
}
func (d *dbStore) attachOCR(ctx context.Context, items []model.AssetItem, scope []int64) error {
	if len(items) == 0 {
		return nil
	}
	filter, args := "", []any(nil)
	if len(scope) > 0 {
		ph, inArgs := inPlaceholdersArgs(scope)
		filter, args = " WHERE item_id IN ("+ph+")", inArgs
	}
	ocrRows, err := d.db.Query(ctx, `SELECT item_id, text FROM ocr_text`+filter, args...)
	if err != nil {
		return fmt.Errorf("读取 OCR 正文失败: %w", err)
	}
	if len(ocrRows.Values) == 0 {
		return nil
	}
	ocrMap := make(map[int64]string, len(ocrRows.Values))
	for _, row := range ocrRows.Values {
		if len(row) == 2 {
			ocrMap[rowInt(row, 0)] = rowStr(row, 1)
		}
	}
	for i := range items {
		if text, ok := ocrMap[parseDBID(items[i].ID)]; ok {
			items[i].OCR.Text = text
		}
	}
	return nil
}
func (d *dbStore) attachTagsAndOCR(ctx context.Context, items []model.AssetItem, scope []int64) error {
	if err := d.attachTags(ctx, items, scope); err != nil {
		return err
	}
	return d.attachOCR(ctx, items, scope)
}
func (s *LibraryStore) hydrateOCRText(item *model.AssetItem) {
	if s == nil || item == nil || item.OCR.Kind != model.OCRStatusReady || item.OCR.Text != "" || s.db == nil || s.IsLibraryDisconnected {
		return
	}
	dbID := parseDBID(item.ID)
	if dbID <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if txt, err := (&dbStore{db: s.db}).queryItemOCRText(ctx, dbID); err == nil {
		item.OCR.Text = txt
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
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ocrMap := make(map[int64]string, len(needIDs))
	for start := 0; start < len(needIDs); start += 500 {
		chunk := needIDs[start:min(start+500, len(needIDs))]
		ph, args := inPlaceholdersArgs(chunk)
		rows, err := s.db.Query(ctx, `SELECT item_id, text FROM ocr_text WHERE item_id IN (`+ph+`)`, args...)
		if err != nil {
			return
		}
		for _, row := range rows.Values {
			if len(row) == 2 {
				ocrMap[rowInt(row, 0)] = rowStr(row, 1)
			}
		}
	}
	if len(ocrMap) == 0 {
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

// LoadItemDetailExtras fetches relations (sources + derived) and optional OCR text in one SQLite round-trip.
func (s *LibraryStore) LoadItemDetailExtras(id, uid string, needOCR bool) (ocrText string, sources, derived []model.ItemRelation, err error) {
	if s == nil || s.db == nil || s.IsLibraryDisconnected {
		return "", nil, nil, nil
	}
	normUID, hasUID := "", false
	if strings.TrimSpace(uid) != "" {
		normUID, hasUID = identity.ParseULID(uid)
		if !hasUID {
			return "", nil, nil, fmt.Errorf("uid 格式非法: %q", uid)
		}
	}
	dbID := parseDBID(id)
	if !hasUID && (!needOCR || dbID <= 0) {
		return "", nil, nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var parts []string
	var args []any
	if hasUID {
		parts = append(parts,
			`SELECT 0 AS grp, from_uid, to_uid, kind, created_at, '' AS txt FROM item_relations WHERE from_uid = ?`,
			`SELECT 1 AS grp, from_uid, to_uid, kind, created_at, '' AS txt FROM item_relations WHERE to_uid = ?`,
		)
		args = append(args, normUID, normUID)
	}
	if needOCR && dbID > 0 {
		parts = append(parts, `SELECT 2 AS grp, '' AS from_uid, '' AS to_uid, '' AS kind, 0 AS created_at, text AS txt FROM ocr_text WHERE item_id = ?`)
		args = append(args, dbID)
	}
	query := `SELECT grp, from_uid, to_uid, kind, created_at, txt FROM (` + strings.Join(parts, ` UNION ALL `) + `) ORDER BY grp ASC, created_at DESC`
	rows, qerr := s.db.Query(ctx, query, args...)
	if qerr != nil {
		return "", nil, nil, fmt.Errorf("查询条目详情关联数据失败: %w", qerr)
	}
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
		dbID := parseDBID(strings.TrimSpace(id))
		if dbID <= 0 {
			continue
		}
		if _, dup := seen[dbID]; dup {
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
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for start := 0; start < len(dbIDs); start += 500 {
		chunk := dbIDs[start:min(start+500, len(dbIDs))]
		ph, args := inPlaceholdersArgs(chunk)
		rows, err := s.db.Query(ctx, `SELECT id, substr(body, 1, 4096) FROM items WHERE deleted_at IS NULL AND id IN (`+ph+`)`, args...)
		if err != nil {
			s.notifyMain(model.NoticeError, fmt.Sprintf("读取文本卡正文节选失败：%v", err))
			return out
		}
		for _, id := range chunk {
			s.excerptCache[id] = ""
		}
		for _, row := range rows.Values {
			if dbID, body := rowInt(row, 0), rowStr(row, 1); dbID > 0 && strings.TrimSpace(body) != "" {
				s.excerptCache[dbID], out[dbItemID(dbID)] = body, body
			}
		}
	}
	return out
}
func itemThumbStatusForInsert(item model.AssetItem) model.OCRStatusKind {
	if item.ThumbStatus == "" {
		return model.OCRStatusNotApplicable
	}
	return item.ThumbStatus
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
func likePatternArgs(single string) []any {
	p := "%" + schema.EscapeLikePattern(single) + "%"
	return []any{p, p, p, p, p, p}
}
func (d *dbStore) ftsQueryRows(ctx context.Context, cols string, keywords []string) (sqlite.Rows, bool, error) {
	expr, ok := schema.BuildFTSMatchQuery(keywords)
	if !ok {
		return sqlite.Rows{}, false, nil
	}
	rows, err := d.db.Query(ctx, `SELECT `+cols+` FROM items WHERE deleted_at IS NULL AND id IN (SELECT rowid FROM items_fts WHERE items_fts MATCH ?) ORDER BY created_at DESC, id DESC`, expr)
	if err != nil {
		single, isSingle := schema.SingleRuneKeyword(keywords)
		if !isSingle {
			return sqlite.Rows{}, false, fmt.Errorf("搜索执行失败: %w", err)
		}
		likeRows, likeErr := d.db.Query(ctx, `SELECT `+cols+` FROM items WHERE `+itemLikeSearchWhere+` ORDER BY created_at DESC, id DESC`, likePatternArgs(single)...)
		if likeErr != nil {
			return sqlite.Rows{}, false, fmt.Errorf("搜索执行失败: %v（单字 LIKE 兜底同样失败: %w）", err, likeErr)
		}
		rows = likeRows
	}
	return rows, true, nil
}
func (d *dbStore) ftsSearchItemDBIDs(ctx context.Context, keywords []string) ([]int64, error) {
	if len(keywords) == 0 {
		return nil, nil
	}
	expr, ok := schema.BuildFTSMatchQuery(keywords)
	if !ok {
		return nil, nil
	}
	rows, err := d.db.Query(ctx, `SELECT rowid FROM items_fts WHERE items_fts MATCH ?`, expr)
	if err != nil {
		single, isSingle := schema.SingleRuneKeyword(keywords)
		if !isSingle {
			return nil, fmt.Errorf("搜索执行失败: %w", err)
		}
		likeRows, likeErr := d.db.Query(ctx, `SELECT id FROM items WHERE `+itemLikeSearchWhere+` ORDER BY created_at DESC, id DESC`, likePatternArgs(single)...)
		if likeErr != nil {
			return nil, fmt.Errorf("搜索执行失败: %v（单字 LIKE 兜底同样失败: %w）", err, likeErr)
		}
		rows = likeRows
	}
	ids := make([]int64, 0, len(rows.Values))
	for _, row := range rows.Values {
		if id := rowInt(row, 0); id > 0 {
			ids = append(ids, id)
		}
	}
	return ids, nil
}
func (d *dbStore) ftsSearchItems(ctx context.Context, keywords []string, loc libfs.LibraryLocation) ([]model.AssetItem, error) {
	if len(keywords) == 0 {
		return d.loadAllItems(ctx, loc)
	}
	selectCols, err := d.itemSelectColumnsFor(ctx)
	if err != nil {
		return nil, err
	}
	rows, ok, err := d.ftsQueryRows(ctx, selectCols, keywords)
	if err != nil || !ok {
		return nil, err
	}
	items := scanItemRows(rows, loc, d.mounts)
	if err := d.attachTagsAndOCR(ctx, items, itemDBIDs(items)); err != nil {
		return nil, err
	}
	return items, d.attachVisualFacts(ctx, items)
}
func (d *dbStore) cleanLegacyFailedOCRFTSOnce(ctx context.Context, items []model.AssetItem) (int, error) {
	rows, err := d.db.Query(ctx, `SELECT value FROM meta WHERE key = ?`, metaKeyFTSFailedOCRCleaned)
	if err != nil {
		return 0, fmt.Errorf("读取 FTS 历史清理标记失败: %w", err)
	}
	if len(rows.Values) > 0 && rowStr(rows.Values[0], 0) == "1" {
		return 0, nil
	}
	var failedItems []model.AssetItem
	for _, it := range items {
		if it.OCR.Kind == model.OCRStatusFailed && itemDBID(it) > 0 {
			failedItems = append(failedItems, it)
		}
	}
	stmts := make([]sqlite.Statement, 0, len(failedItems)*2+2)
	stmts = append(stmts, sqlite.Statement{SQL: `DELETE FROM ocr_text WHERE item_id IN (SELECT id FROM items WHERE ocr_status = ?)`, Args: []any{string(model.OCRStatusFailed)}})
	for _, it := range failedItems {
		dbID := itemDBID(it)
		existingBody, err := d.queryItemBody(ctx, dbID)
		if err != nil {
			return 0, err
		}
		cleanItem := it
		cleanItem.OCR.Text = ""
		stmts = append(stmts, sqlite.Statement{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{dbID}}, sqlite.Statement{SQL: `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, Args: []any{dbID, schema.BuildItemFTSBody(cleanItem, existingBody)}})
	}
	stmts = append(stmts, sqlite.Statement{SQL: `INSERT OR REPLACE INTO meta(key, value) VALUES (?, '1')`, Args: []any{metaKeyFTSFailedOCRCleaned}})
	if _, err := d.db.Transaction(ctx, stmts); err != nil {
		return 0, fmt.Errorf("清理历史 failed OCR FTS 诊断失败: %w", err)
	}
	return len(failedItems), nil
}
func (d *dbStore) rebuildAllFTS(ctx context.Context, items []model.AssetItem) error {
	bodyRows, err := d.db.Query(ctx, `SELECT id, IFNULL(body, '') FROM items WHERE deleted_at IS NULL`)
	if err != nil {
		return fmt.Errorf("读取条目正文用于重建 FTS 失败: %w", err)
	}
	bodies := make(map[int64]string, len(bodyRows.Values))
	for _, raw := range bodyRows.Values {
		if id := rowInt(raw, 0); id > 0 {
			bodies[id] = rowStr(raw, 1)
		}
	}
	ocrRows, ocrErr := d.db.Query(ctx, `SELECT item_id, text FROM ocr_text`)
	if ocrErr != nil {
		return fmt.Errorf("读取条目 OCR 正文用于重建 FTS 失败: %w", ocrErr)
	}
	ocrTexts := make(map[int64]string, len(ocrRows.Values))
	for _, raw := range ocrRows.Values {
		if id := rowInt(raw, 0); id > 0 {
			ocrTexts[id] = rowStr(raw, 1)
		}
	}
	stmts := make([]sqlite.Statement, 0, len(items)+3)
	stmts = append(stmts, sqlite.Statement{SQL: `DELETE FROM ocr_text WHERE item_id IN (SELECT id FROM items WHERE ocr_status <> ?)`, Args: []any{string(model.OCRStatusReady)}}, sqlite.Statement{SQL: `DELETE FROM items_fts`})
	for _, it := range items {
		if dbID := itemDBID(it); dbID > 0 {
			if it.OCR.Kind == model.OCRStatusReady && it.OCR.Text == "" {
				it.OCR.Text = ocrTexts[dbID]
			}
			stmts = append(stmts, sqlite.Statement{SQL: `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, Args: []any{dbID, schema.BuildItemFTSBody(it, bodies[dbID])}})
		}
	}
	stmts = append(stmts, sqlite.Statement{SQL: `INSERT OR REPLACE INTO meta(key, value) VALUES (?, '1')`, Args: []any{metaKeyFTSFailedOCRCleaned}})
	if _, err := d.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("重建全文检索索引失败: %w", err)
	}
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
	query, args := `SELECT id, trash_path FROM items WHERE deleted_at IS NOT NULL AND kind NOT IN (?, ?) AND trash_path IS NOT NULL AND TRIM(trash_path) <> '' AND (COALESCE(TRIM(external_source), '') = '' OR COALESCE(TRIM(external_id), '') = '')`, []any{string(model.AssetKindNote), string(model.AssetKindLink)}
	if mountID != nil {
		query += ` AND mount_id = ?`
		args = append(args, *mountID)
	}
	rows, err := d.db.Query(ctx, query+` ORDER BY id ASC`, args...)
	if err != nil {
		return nil, fmt.Errorf("查询待核验废纸篓的软删除条目失败: %w", err)
	}
	out := make([]softDeletedFileRow, 0, len(rows.Values))
	for _, raw := range rows.Values {
		if id, tp := rowInt(raw, 0), rowStr(raw, 1); id > 0 && strings.TrimSpace(tp) != "" {
			out = append(out, softDeletedFileRow{id: id, trashPath: tp})
		}
	}
	return out, nil
}
func (d *dbStore) hardDeleteItemsByIDs(ctx context.Context, dbIDs []int64) error {
	stmts := make([]sqlite.Statement, 0, len(dbIDs)*3+1)
	for _, id := range dbIDs {
		if id > 0 {
			stmts = append(stmts, sqlite.Statement{SQL: `DELETE FROM item_relations WHERE from_uid IN (SELECT uid FROM items WHERE id = ?) OR to_uid IN (SELECT uid FROM items WHERE id = ?)`, Args: []any{id, id}}, sqlite.Statement{SQL: `DELETE FROM items WHERE id = ?`, Args: []any{id}}, sqlite.Statement{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{id}})
		}
	}
	if len(stmts) == 0 {
		return nil
	}
	stmts = append(stmts, sqlite.Statement{SQL: `DELETE FROM tags WHERE id NOT IN (SELECT DISTINCT tag_id FROM item_tags)`})
	if _, err := d.db.Transaction(ctx, stmts); err != nil {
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

const smallDBIDCacheSize = 4096

var smallDBIDs = func() [smallDBIDCacheSize]string {
	var t [smallDBIDCacheSize]string
	for i := range t {
		t[i] = "a-" + strconv.Itoa(i)
	}
	return t
}()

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
		stmts = append(stmts, sqlite.Statement{SQL: `INSERT OR IGNORE INTO tags(name) VALUES (?)`, Args: []any{tag}})
	}
	for _, tag := range tags {
		stmts = append(stmts, sqlite.Statement{SQL: `INSERT OR IGNORE INTO item_tags(item_id, tag_id) SELECT ?, (SELECT id FROM tags WHERE name = ?)`, Args: []any{dbID, tag}})
	}
	return stmts
}
func (d *dbStore) attachExternalFacts(ctx context.Context, items []model.AssetItem) error {
	if len(items) == 0 {
		return nil
	}
	for i := range items {
		items[i].MediaIndex = -1
	}
	cols, err := d.itemsTableColumns(ctx)
	if err != nil {
		return fmt.Errorf("检查外部列失败: %w", err)
	}
	if !cols["external_id"] || !cols["external_meta"] {
		return nil
	}
	rows, err := d.db.Query(ctx, `SELECT id, COALESCE(external_id, ''), COALESCE(external_meta, '') FROM items WHERE external_id IS NOT NULL OR external_meta IS NOT NULL`)
	if err != nil {
		return fmt.Errorf("读取外部条目标识失败: %w", err)
	}
	if len(rows.Values) == 0 {
		return nil
	}
	index := make(map[int64]int, len(items))
	for i := range items {
		if id := itemDBID(items[i]); id > 0 {
			index[id] = i
		}
	}
	for _, row := range rows.Values {
		if len(row) >= 3 {
			if dbID, ok := row[0].(int64); ok {
				if target, exists := index[dbID]; exists {
					extID, metaJSON := rowStr(row, 1), rowStr(row, 2)
					items[target].ExternalID = extID
					items[target].MediaIndex, items[target].HasExternalVideo = model.ExternalMediaFacts(extID, metaJSON)
					model.AttachExternalMetaFacts(&items[target], metaJSON)
				}
			}
		}
	}
	return nil
}
