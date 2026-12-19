package core

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"assetry/internal/core/identity"
	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"github.com/egoist/mygo/plugins/sqlite"
)

// itemSelectColumns 是 items 行读取的统一列顺序（0..27）。
const itemSelectColumns = `id, kind, storage, rel_path, name, ext, size, source_path, url, body, note, created_at, updated_at, missing, ocr_status, ocr_error, ocr_attempts, sha256, inode, thumb_status, external_source, uid, mount_id, space, asset_tier, tier_locked, pixel_w, pixel_h`

const itemLikeSearchWhere = `deleted_at IS NULL AND (
	name LIKE ? ESCAPE '\' OR IFNULL(note, '') LIKE ? ESCAPE '\' OR IFNULL(url, '') LIKE ? ESCAPE '\' OR IFNULL(body, '') LIKE ? ESCAPE '\'
	OR id IN (SELECT item_id FROM ocr_text WHERE text LIKE ? ESCAPE '\')
	OR id IN (SELECT it.item_id FROM item_tags it JOIN tags t ON t.id = it.tag_id WHERE t.name LIKE ? ESCAPE '\')
)`

type dbStore struct {
	db        *sqlite.DB
	mounts    map[int64]model.Mount
	itemsCols map[string]bool
}

func (d *dbStore) itemsTableColumns(ctx context.Context) (map[string]bool, error) {
	if d.itemsCols != nil {
		return d.itemsCols, nil
	}
	cols, err := schema.TableColumns(ctx, d.db, "items")
	if err != nil {
		return nil, err
	}
	d.itemsCols = cols
	return cols, nil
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
	space = item.Space
	if space == "" {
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
	tags := append([]string(nil), rec.Item.Tags...)
	slices.Sort(tags)
	for _, tag := range tags {
		stmts = append(stmts,
			sqlite.Statement{SQL: `INSERT OR IGNORE INTO tags(name) VALUES (?)`, Args: []any{tag}},
			sqlite.Statement{SQL: `INSERT OR IGNORE INTO item_tags(item_id, tag_id) SELECT (SELECT MAX(id) FROM items), (SELECT id FROM tags WHERE name = ?)`, Args: []any{tag}},
		)
	}
	if rec.Item.OCR.Kind == model.OCRStatusReady && rec.OCRText != "" {
		stmts = append(stmts, sqlite.Statement{
			SQL:  `INSERT OR REPLACE INTO ocr_text(item_id, text) VALUES ((SELECT MAX(id) FROM items), ?)`,
			Args: []any{rec.OCRText},
		})
	}
	return append(stmts, sqlite.Statement{
		SQL:  `INSERT INTO items_fts(rowid, body) VALUES ((SELECT MAX(id) FROM items), ?)`,
		Args: []any{schema.BuildItemFTSBody(rec.Item, rec.Body)},
	})
}

func (d *dbStore) insertItem(ctx context.Context, rec ingest.ItemRecord) (model.AssetItem, error) {
	uid, mountIDArg, space, tierArg, tierLocked := normalizeInsertV4Fields(rec.Item)
	stmts := []sqlite.Statement{{
		SQL: `INSERT INTO items (kind, storage, rel_path, name, ext, size, mtime, sha256, source_path, url, body, note, created_at, updated_at, ocr_status, ocr_error, ocr_attempts, thumb_status, uid, mount_id, space, asset_tier, tier_locked, pixel_w, pixel_h)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'pending', ?, ?, ?, ?, ?, ?, ?)`,
		Args: []any{
			string(rec.Item.Kind), schema.NullableString(rec.Storage), schema.NullableString(rec.RelPath), rec.Name, schema.NullableString(rec.Ext),
			rec.Size, rec.Mtime, schema.NullableString(rec.Sha256), schema.NullableString(rec.SourcePath), schema.NullableString(rec.URL), schema.NullableString(rec.Body), schema.NullableString(rec.Item.Note),
			rec.Item.CreatedAt.UnixMilli(), rec.Item.UpdatedAt.UnixMilli(),
			string(rec.Item.OCR.Kind), schema.NullableString(rec.Item.OCR.Error), rec.Item.OCR.Attempts, uid,
			mountIDArg, string(space), tierArg, tierLocked, rec.Item.PixelWidth, rec.Item.PixelHeight,
		},
	}}
	results, err := d.db.Transaction(ctx, appendInsertPostStmts(stmts, rec))
	if err != nil {
		return model.AssetItem{}, fmt.Errorf("写入条目与索引失败: %w", err)
	}
	rec.Item.ID, rec.Item.UID = dbItemID(results[0].LastInsertID), uid
	rec.Item.Storage, rec.Item.RelativePath, rec.Item.Sha256 = rec.Storage, rec.RelPath, rec.Sha256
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
		stmts = append(stmts, sqlite.Statement{
			SQL:  `UPDATE items SET name = ?, note = ?, body = ?, url = ?, updated_at = ? WHERE id = ?`,
			Args: []any{item.Title, schema.NullableString(item.Note), schema.NullableString(item.Note), schema.NullableString(item.SourceURL), updatedAtMs, id},
		})
	} else {
		stmts = append(stmts, sqlite.Statement{
			SQL:  `UPDATE items SET name = ?, note = ?, url = ?, updated_at = ? WHERE id = ?`,
			Args: []any{item.Title, schema.NullableString(item.Note), schema.NullableString(item.SourceURL), updatedAtMs, id},
		})
	}
	if mergedMeta, changed, metaErr := d.buildItemMetaUpdates(ctx, id, item); metaErr != nil {
		return fmt.Errorf("合并外部元信息失败: %w", metaErr)
	} else if changed {
		stmts = append(stmts, sqlite.Statement{SQL: `UPDATE items SET external_meta = ? WHERE id = ?`, Args: []any{mergedMeta, id}})
	}
	stmts = append(stmts,
		sqlite.Statement{SQL: `DELETE FROM item_tags WHERE item_id = ?`, Args: []any{id}},
		sqlite.Statement{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{id}},
	)
	stmts = append(itemTagIDs(stmts, item),
		sqlite.Statement{SQL: `DELETE FROM tags WHERE id NOT IN (SELECT DISTINCT tag_id FROM item_tags)`},
		sqlite.Statement{SQL: `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, Args: []any{id, schema.BuildItemFTSBody(item, existingBody)}},
	)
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
	needLock := item.TitleLocked && (model.IsCollectionItem(item) || model.IsXPostItem(item))
	needLegacy := model.IsXPostItem(item) && strings.TrimSpace(item.ExternalPostText) != ""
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
			meta["title_locked"] = true
			changed = true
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
	stmts := []sqlite.Statement{
		{SQL: `UPDATE items SET ocr_status = ?, ocr_error = ?, ocr_attempts = ?, updated_at = ? WHERE id = ?`,
			Args: []any{string(item.OCR.Kind), schema.NullableString(item.OCR.Error), item.OCR.Attempts, updatedAtMs, id}},
		{SQL: `DELETE FROM ocr_text WHERE item_id = ?`, Args: []any{id}},
	}
	if item.OCR.Kind == model.OCRStatusReady && item.OCR.Text != "" {
		stmts = append(stmts, sqlite.Statement{SQL: `INSERT INTO ocr_text(item_id, text) VALUES (?, ?)`, Args: []any{id, item.OCR.Text}})
	}
	stmts = append(stmts,
		sqlite.Statement{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{id}},
		sqlite.Statement{SQL: `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, Args: []any{id, schema.BuildItemFTSBody(item, existingBody)}},
	)
	if _, err := d.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("写入 OCR 状态失败: %w", err)
	}
	return nil
}

func (d *dbStore) softDeleteItem(ctx context.Context, id, trashPath string, deletedAtMs int64) error {
	dbID := parseDBID(id)
	if dbID <= 0 {
		return fmt.Errorf("条目尚未落库，无法删除: %s", id)
	}
	if deletedAtMs <= 0 {
		return fmt.Errorf("删除时间戳无效，无法删除条目: %s", id)
	}
	if _, err := d.db.Transaction(ctx, []sqlite.Statement{
		{SQL: `UPDATE items SET deleted_at = ?, trash_path = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
			Args: []any{deletedAtMs, schema.NullableString(trashPath), deletedAtMs, dbID}},
		{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{dbID}},
	}); err != nil {
		return fmt.Errorf("删除条目失败: %w", err)
	}
	return nil
}

func (d *dbStore) updateTrashPath(ctx context.Context, id, trashPath string) error {
	dbID := parseDBID(id)
	if dbID <= 0 {
		return fmt.Errorf("条目尚未落库，无法更新废纸篓路径: %s", id)
	}
	if _, err := d.db.Transaction(ctx, []sqlite.Statement{{
		SQL:  `UPDATE items SET trash_path = ? WHERE id = ? AND deleted_at IS NOT NULL`,
		Args: []any{schema.NullableString(trashPath), dbID},
	}}); err != nil {
		return fmt.Errorf("更新废纸篓路径失败: %w", err)
	}
	return nil
}

func (d *dbStore) restoreItem(ctx context.Context, item model.AssetItem, relPath string, restoredAtMs int64) error {
	dbID := itemDBID(item)
	if dbID <= 0 {
		return fmt.Errorf("条目尚未落库，无法撤回: %s", item.ID)
	}
	if restoredAtMs <= 0 {
		return fmt.Errorf("撤回时间戳无效，无法撤回条目: %s", item.ID)
	}
	existingBody, err := d.queryItemBody(ctx, dbID)
	if err != nil {
		return err
	}
	if _, err := d.db.Transaction(ctx, []sqlite.Statement{
		{SQL: `UPDATE items SET deleted_at = NULL, trash_path = NULL, rel_path = ?, updated_at = ? WHERE id = ?`, Args: []any{schema.NullableString(relPath), restoredAtMs, dbID}},
		{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{dbID}},
		{SQL: `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, Args: []any{dbID, schema.BuildItemFTSBody(item, existingBody)}},
	}); err != nil {
		return fmt.Errorf("撤回条目失败: %w", err)
	}
	return nil
}

func (d *dbStore) hardDeleteItem(ctx context.Context, id string) error {
	dbID := parseDBID(id)
	if dbID <= 0 {
		return fmt.Errorf("条目尚未落库，无法彻底移除: %s", id)
	}
	return d.hardDeleteItemsByIDs(ctx, []int64{dbID})
}

var optionalItemSelectCols = []struct{ name, fallback string }{
	{"external_source", "'' AS external_source"},
	{"uid", "'' AS uid"},
	{"mount_id", "0 AS mount_id"},
	{"space", "'mount' AS space"},
	{"asset_tier", "'' AS asset_tier"},
	{"tier_locked", "0 AS tier_locked"},
	{"pixel_w", "0 AS pixel_w"},
	{"pixel_h", "0 AS pixel_h"},
}

func (d *dbStore) itemSelectColumnsFor(ctx context.Context) (string, error) {
	cols, err := d.itemsTableColumns(ctx)
	if err != nil {
		return "", fmt.Errorf("检查 items 列结构失败: %w", err)
	}
	allPresent := true
	parts := make([]string, len(optionalItemSelectCols))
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
	if err := d.attachTagsAndOCR(ctx, items, nil); err != nil {
		return nil, err
	}
	if err := d.attachVisualFacts(ctx, items); err != nil {
		return nil, err
	}
	return items, nil
}

func scanItemRows(rows sqlite.Rows, loc libfs.LibraryLocation, mounts map[int64]model.Mount) []model.AssetItem {
	items := make([]model.AssetItem, 0, len(rows.Values))
	for _, row := range rows.Values {
		item := assetItemFromRow(row)
		fillItemFilePath(&item, row, loc, mounts)
		items = append(items, item)
	}
	return items
}

func assetItemFromRow(row []any) model.AssetItem {
	created := time.UnixMilli(rowInt(row, 11))
	updated := time.UnixMilli(rowInt(row, 12))
	if updated.IsZero() || updated.UnixMilli() <= 0 {
		updated = created
	}
	kind := model.AssetKind(rowStr(row, 1))
	note := rowStr(row, 10)
	if kind == model.AssetKindNote && note == "" {
		note = rowStr(row, 9)
	}
	space := model.ItemSpace(rowStr(row, 23))
	if space == "" {
		space = model.ItemSpaceMount
	}
	item := model.AssetItem{
		ID: dbItemID(rowInt(row, 0)), UID: rowStr(row, 21), MountID: rowInt(row, 22),
		Space: space, AssetTier: model.AssetTier(rowStr(row, 24)), TierLocked: rowInt(row, 25) != 0,
		Kind: kind, Title: rowStr(row, 4), Note: note, SourceURL: rowStr(row, 8),
		CreatedAt: created, UpdatedAt: updated, Storage: rowStr(row, 2), Sha256: rowStr(row, 17),
		ThumbStatus: model.OCRStatusKind(rowStr(row, 19)), Ext: rowStr(row, 5), SizeBytes: rowInt(row, 6),
		ExternalSource: rowStr(row, 20),
		OCR:            model.OCRStatus{Kind: model.OCRStatusKind(rowStr(row, 14)), Error: rowStr(row, 15), Attempts: int(rowInt(row, 16))},
	}
	if kind == model.AssetKindNote {
		item.BodyRuneCount, item.BodyBytes = utf8.RuneCountInString(note), len(note)
	}
	switch kind {
	case model.AssetKindLink:
		item.AspectRatio = 1.38
	case model.AssetKindNote:
		item.AspectRatio = 1.18
	case model.AssetKindImage:
		if pw, ph := int(rowInt(row, 26)), int(rowInt(row, 27)); pw > 0 && ph > 0 {
			item.PixelWidth, item.PixelHeight = pw, ph
			item.AspectRatio = max(0.52, min(2.2, float64(pw)/float64(ph)))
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
			item.MountUID = m.UID
			if m.RootPath != "" {
				fileRoot = m.RootPath
			}
			mountOffline = m.State == model.MountStateOffline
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
		return
	}
	if item.Kind == model.AssetKindImage && item.AspectRatio <= 0 {
		item.AspectRatio = 1.28
	}
}

func (d *dbStore) attachTagsAndOCR(ctx context.Context, items []model.AssetItem, scope []int64) error {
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
	ocrRows, err := d.db.Query(ctx, `SELECT item_id, text FROM ocr_text`+filter, args...)
	if err != nil {
		return fmt.Errorf("读取 OCR 正文失败: %w", err)
	}
	if len(tagRows.Values) == 0 && len(ocrRows.Values) == 0 {
		return nil
	}
	var tagMap map[int64][]string
	if len(tagRows.Values) > 0 {
		tagMap = make(map[int64][]string, len(tagRows.Values))
		for _, row := range tagRows.Values {
			if len(row) == 2 {
				id := rowInt(row, 0)
				tagMap[id] = append(tagMap[id], rowStr(row, 1))
			}
		}
	}
	var ocrMap map[int64]string
	if len(ocrRows.Values) > 0 {
		ocrMap = make(map[int64]string, len(ocrRows.Values))
		for _, row := range ocrRows.Values {
			if len(row) == 2 {
				ocrMap[rowInt(row, 0)] = rowStr(row, 1)
			}
		}
	}
	for i := range items {
		dbID := parseDBID(items[i].ID)
		if tagMap != nil {
			if tags, ok := tagMap[dbID]; ok {
				items[i].Tags = tags
			}
		}
		if ocrMap != nil {
			if text, ok := ocrMap[dbID]; ok {
				items[i].OCR.Text = text
			}
		}
	}
	return nil
}

// TextExcerpts 按条目 id 批量读取正文前段（019 乙：文本/代码卡正文节选封面）。
// 只读查询，库未打开/失联时返回空映射；每条至多取前 4096 字节防大正文拖慢分页。
// 调用方负责按 rune 截断；无正文或已删除条目不出现在结果中。
func (s *LibraryStore) TextExcerpts(ids []string) map[string]string {
	out := make(map[string]string, len(ids))
	if s.db == nil || s.IsLibraryDisconnected || len(ids) == 0 {
		return out
	}
	if s.excerptCacheRev != s.searchRevision {
		s.excerptCache = nil
		s.excerptCacheRev = s.searchRevision
	}
	seen := make(map[int64]struct{}, len(ids))
	var dbIDs []int64
	for _, id := range ids {
		dbID := parseDBID(strings.TrimSpace(id))
		if dbID <= 0 {
			continue
		}
		if _, dup := seen[dbID]; dup {
			continue
		}
		seen[dbID] = struct{}{}
		if s.excerptCache != nil {
			if cached, ok := s.excerptCache[dbID]; ok {
				if cached != "" {
					out[dbItemID(dbID)] = cached
				}
				continue
			}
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
	const excerptChunk = 500
	for start := 0; start < len(dbIDs); start += excerptChunk {
		end := min(start+excerptChunk, len(dbIDs))
		chunk := dbIDs[start:end]
		ph, args := inPlaceholdersArgs(chunk)
		sqlText := `SELECT id, substr(body, 1, 4096) FROM items WHERE deleted_at IS NULL AND id IN (` + ph + `)`
		rows, err := s.db.Query(ctx, sqlText, args...)
		if err != nil {
			s.notifyMain(model.NoticeError, fmt.Sprintf("读取文本卡正文节选失败：%v", err))
			return out
		}
		for _, id := range chunk {
			s.excerptCache[id] = ""
		}
		for _, row := range rows.Values {
			dbID := rowInt(row, 0)
			body := rowStr(row, 1)
			if dbID > 0 && strings.TrimSpace(body) != "" {
				s.excerptCache[dbID] = body
				out[dbItemID(dbID)] = body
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
		c := id[i]
		if c < '0' || c > '9' {
			return -1
		}
		n = n*10 + int64(c-'0')
	}
	return n
}

func likePatternArgs(single string) []any {
	p := "%" + schema.EscapeLikePattern(single) + "%"
	return []any{p, p, p, p, p, p}
}

func (d *dbStore) ftsSearchItemIDs(ctx context.Context, keywords []string) ([]string, error) {
	expr, ok := schema.BuildFTSMatchQuery(keywords)
	if len(keywords) == 0 || !ok {
		return nil, nil
	}
	rows, err := d.db.Query(ctx, `SELECT id FROM items WHERE deleted_at IS NULL AND id IN (SELECT rowid FROM items_fts WHERE items_fts MATCH ?) ORDER BY created_at DESC, id DESC`, expr)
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
	ids := make([]string, 0, len(rows.Values))
	for _, row := range rows.Values {
		if id := rowInt(row, 0); id > 0 {
			ids = append(ids, dbItemID(id))
		}
	}
	return ids, nil
}

func (d *dbStore) ftsSearchItems(ctx context.Context, keywords []string, loc libfs.LibraryLocation) ([]model.AssetItem, error) {
	if len(keywords) == 0 {
		return d.loadAllItems(ctx, loc)
	}
	expr, ok := schema.BuildFTSMatchQuery(keywords)
	if !ok {
		return nil, nil
	}
	selectCols, err := d.itemSelectColumnsFor(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := d.db.Query(ctx, `SELECT `+selectCols+` FROM items WHERE deleted_at IS NULL AND id IN (SELECT rowid FROM items_fts WHERE items_fts MATCH ?) ORDER BY created_at DESC, id DESC`, expr)
	if err != nil {
		if single, isSingle := schema.SingleRuneKeyword(keywords); isSingle {
			items, likeErr := d.likeSearchItems(ctx, single, loc)
			if likeErr != nil {
				return nil, fmt.Errorf("搜索执行失败: %v（单字 LIKE 兜底同样失败: %w）", err, likeErr)
			}
			return items, nil
		}
		return nil, fmt.Errorf("搜索执行失败: %w", err)
	}
	return d.attachAndReturn(ctx, rows, loc)
}

func (d *dbStore) likeSearchItems(ctx context.Context, keyword string, loc libfs.LibraryLocation) ([]model.AssetItem, error) {
	selectCols, err := d.itemSelectColumnsFor(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := d.db.Query(ctx, `SELECT `+selectCols+` FROM items WHERE `+itemLikeSearchWhere+` ORDER BY created_at DESC, id DESC`, likePatternArgs(keyword)...)
	if err != nil {
		return nil, fmt.Errorf("LIKE 检索失败: %w", err)
	}
	return d.attachAndReturn(ctx, rows, loc)
}

func (d *dbStore) attachAndReturn(ctx context.Context, rows sqlite.Rows, loc libfs.LibraryLocation) ([]model.AssetItem, error) {
	items := scanItemRows(rows, loc, d.mounts)
	if err := d.attachTagsAndOCR(ctx, items, itemDBIDs(items)); err != nil {
		return nil, err
	}
	if err := d.attachVisualFacts(ctx, items); err != nil {
		return nil, err
	}
	return items, nil
}

// SoftDeleteRetention 是普通 note/link 软删除行的自动清除保留时长（30 天）。
const SoftDeleteRetention = 30 * 24 * time.Hour

const metaKeyFTSFailedOCRCleaned = "fts_failed_ocr_cleaned"

type softDeletedFileRow struct {
	id        int64
	trashPath string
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
		stmts = append(stmts,
			sqlite.Statement{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{dbID}},
			sqlite.Statement{SQL: `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`, Args: []any{dbID, schema.BuildItemFTSBody(cleanItem, existingBody)}},
		)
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
	stmts := make([]sqlite.Statement, 0, len(items)+3)
	stmts = append(stmts,
		sqlite.Statement{SQL: `DELETE FROM ocr_text WHERE item_id IN (SELECT id FROM items WHERE ocr_status <> ?)`, Args: []any{string(model.OCRStatusReady)}},
		sqlite.Statement{SQL: `DELETE FROM items_fts`},
	)
	for _, it := range items {
		if dbID := itemDBID(it); dbID > 0 {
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
	rows, err := d.db.Query(ctx, `SELECT id FROM items
WHERE deleted_at IS NOT NULL AND deleted_at <= ? AND kind IN (?, ?)
  AND (COALESCE(TRIM(external_source), '') = '' OR COALESCE(TRIM(external_id), '') = '')
ORDER BY id ASC`, cutoffMs, string(model.AssetKindNote), string(model.AssetKindLink))
	if err != nil {
		return nil, fmt.Errorf("查询过期软删除文本/链接失败: %w", err)
	}
	var dbIDs []int64
	var itemIDs []string
	for _, raw := range rows.Values {
		if id := rowInt(raw, 0); id > 0 {
			dbIDs = append(dbIDs, id)
			itemIDs = append(itemIDs, dbItemID(id))
		}
	}
	if len(dbIDs) == 0 {
		return nil, nil
	}
	if err := d.hardDeleteItemsByIDs(ctx, dbIDs); err != nil {
		return nil, err
	}
	return itemIDs, nil
}

func (d *dbStore) softDeletedFileRows(ctx context.Context, mountID *int64) ([]softDeletedFileRow, error) {
	query := `SELECT id, trash_path FROM items
WHERE deleted_at IS NOT NULL AND kind NOT IN (?, ?) AND trash_path IS NOT NULL AND TRIM(trash_path) <> ''
  AND (COALESCE(TRIM(external_source), '') = '' OR COALESCE(TRIM(external_id), '') = '')`
	args := []any{string(model.AssetKindNote), string(model.AssetKindLink)}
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
	if len(dbIDs) == 0 {
		return nil
	}
	stmts := make([]sqlite.Statement, 0, len(dbIDs)*3+1)
	for _, id := range dbIDs {
		if id > 0 {
			stmts = append(stmts,
				sqlite.Statement{SQL: `DELETE FROM item_relations WHERE from_uid IN (SELECT uid FROM items WHERE id = ?) OR to_uid IN (SELECT uid FROM items WHERE id = ?)`, Args: []any{id, id}},
				sqlite.Statement{SQL: `DELETE FROM items WHERE id = ?`, Args: []any{id}},
				sqlite.Statement{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{id}},
			)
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
