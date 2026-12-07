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

// itemSelectColumns 是 items 行读取的统一列顺序：assetItemFromRow 与 fillItemFilePath 依赖该顺序。
// 末尾追加 thumb_status（19）、external_source（20）、uid（21）、014 V4 四列
// mount_id（22）、space（23）、asset_tier（24）、tier_locked（25）及 V5 pixel_w（26）、pixel_h（27）。
const itemSelectColumns = `id, kind, storage, rel_path, name, ext, size, source_path, url, body, note, created_at, updated_at, missing, ocr_status, ocr_error, ocr_attempts, sha256, inode, thumb_status, external_source, uid, mount_id, space, asset_tier, tier_locked, pixel_w, pixel_h`

// dbStore 封装单条 SQLite 连接上的条目/标签/备注/OCR 落库与读取。
type dbStore struct {
	db     *sqlite.DB
	mounts map[int64]model.Mount
}

// insertItem 在单个事务（BEGIN IMMEDIATE）里原子写入 items、标签、ocr_text 与 items_fts；返回带数字 ID 与 ULID 的落库条目。
func (d *dbStore) insertItem(ctx context.Context, rec ingest.ItemRecord) (model.AssetItem, error) {
	uid := rec.Item.UID
	if norm, ok := identity.ParseULID(uid); ok {
		uid = norm
	} else {
		uid = identity.NewULID(rec.Item.CreatedAt)
	}
	var mountIDArg any
	if rec.Item.MountID > 0 {
		mountIDArg = rec.Item.MountID
	}
	space := rec.Item.Space
	if space == "" {
		space = model.ItemSpaceMount
	}
	var tierArg any
	if rec.Item.AssetTier == model.AssetTierAsset || rec.Item.AssetTier == model.AssetTierSource {
		tierArg = string(rec.Item.AssetTier)
	}
	tierLocked := 0
	if rec.Item.TierLocked {
		tierLocked = 1
	}
	stmts := []sqlite.Statement{
		{SQL: `INSERT INTO items (kind, storage, rel_path, name, ext, size, mtime, sha256, source_path, url, body, note, created_at, updated_at, ocr_status, ocr_error, ocr_attempts, thumb_status, uid, mount_id, space, asset_tier, tier_locked, pixel_w, pixel_h)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'pending', ?, ?, ?, ?, ?, ?, ?)`,
			Args: []any{
				string(rec.Item.Kind), schema.NullableString(rec.Storage), schema.NullableString(rec.RelPath), rec.Name, schema.NullableString(rec.Ext),
				rec.Size, rec.Mtime, schema.NullableString(rec.Sha256), schema.NullableString(rec.SourcePath), schema.NullableString(rec.URL), schema.NullableString(rec.Body), schema.NullableString(rec.Item.Note),
				rec.Item.CreatedAt.UnixMilli(), rec.Item.UpdatedAt.UnixMilli(),
				string(rec.Item.OCR.Kind), schema.NullableString(rec.Item.OCR.Error), rec.Item.OCR.Attempts, uid,
				mountIDArg, string(space), tierArg, tierLocked, rec.Item.PixelWidth, rec.Item.PixelHeight,
			}},
	}

	tags := append([]string(nil), rec.Item.Tags...)
	slices.Sort(tags)
	for _, tag := range tags {
		stmts = append(stmts, sqlite.Statement{
			SQL:  `INSERT OR IGNORE INTO tags(name) VALUES (?)`,
			Args: []any{tag},
		})
	}
	for _, tag := range tags {
		stmts = append(stmts, sqlite.Statement{
			SQL: `INSERT OR IGNORE INTO item_tags(item_id, tag_id)
SELECT (SELECT MAX(id) FROM items), (SELECT id FROM tags WHERE name = ?)`,
			Args: []any{tag},
		})
	}
	if rec.Item.OCR.Kind == model.OCRStatusReady && rec.OCRText != "" {
		stmts = append(stmts, sqlite.Statement{
			SQL:  `INSERT OR REPLACE INTO ocr_text(item_id, text) VALUES ((SELECT MAX(id) FROM items), ?)`,
			Args: []any{rec.OCRText},
		})
	}
	stmts = append(stmts, sqlite.Statement{
		SQL:  `INSERT INTO items_fts(rowid, body) VALUES ((SELECT MAX(id) FROM items), ?)`,
		Args: []any{schema.BuildItemFTSBody(rec.Item, rec.Body)},
	})

	results, err := d.db.Transaction(ctx, stmts)
	if err != nil {
		return model.AssetItem{}, fmt.Errorf("写入条目与索引失败: %w", err)
	}
	rec.Item.ID = dbItemID(results[0].LastInsertID)
	rec.Item.UID = uid
	rec.Item.Storage = rec.Storage
	rec.Item.RelativePath = rec.RelPath
	rec.Item.Sha256 = rec.Sha256
	return rec.Item, nil
}

// updateItemMutable 在单个事务里更新标题/备注/URL/标签与 FTS 行。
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
	stmts := []sqlite.Statement{}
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
	// 旧库 X 帖子首次写个人备注时，把已保全的 ExternalPostText/引用回填进 external_meta（零迁移、原帖永不丢）；
	// 同时把手改标题的 title_locked 锁一并合入。两处都只改 external_meta，合并成一次读取、一条 UPDATE。
	if mergedMeta, changed, metaErr := d.buildItemMetaUpdates(ctx, id, item); metaErr != nil {
		return fmt.Errorf("合并外部元信息失败: %w", metaErr)
	} else if changed {
		stmts = append(stmts, sqlite.Statement{
			SQL:  `UPDATE items SET external_meta = ? WHERE id = ?`,
			Args: []any{mergedMeta, id},
		})
	}
	stmts = append(stmts,
		sqlite.Statement{SQL: `DELETE FROM item_tags WHERE item_id = ?`, Args: []any{id}},
		sqlite.Statement{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{id}},
	)
	stmts = itemTagIDs(stmts, item)
	stmts = append(stmts,
		sqlite.Statement{SQL: `DELETE FROM tags WHERE id NOT IN (SELECT DISTINCT tag_id FROM item_tags)`},
		sqlite.Statement{
			SQL:  `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`,
			Args: []any{id, schema.BuildItemFTSBody(item, existingBody)},
		},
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
	if len(rows.Values) > 0 && len(rows.Values[0]) > 0 {
		if s, ok := rows.Values[0][0].(string); ok {
			return s, nil
		}
	}
	return "", nil
}

// decodeExistingExternalMeta 解析数据库里已有的 external_meta，返回可安全改写的字段集合。
// 空值 / 纯空白视为「还没有元信息」（返回空 map）；非空却不是合法 JSON 对象时返回错误：
// 这类列无法安全合并，绝不能重置成空 map 后整块重写（那会把 title_locked 等已有字段抹掉）。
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

// buildItemMetaUpdates 在写条目的同一事务里准备 external_meta 的合并结果（零结构变更）：
//   - 手改标题加锁：条目属于收藏夹（含 X 帖子）时写入 title_locked = true，AI 摘要永不覆盖；
//   - 旧库 X 帖子保底：external_meta 尚未保存原帖正文时，把已从旧 Note 保全出的正文与引用回填，
//     防止写个人备注把原帖正文弄丢。
//
// 返回 (合并后的 JSON, 是否需要更新, 错误)；两处都不需要改动时返回空串与 false。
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
	if len(rows.Values) > 0 && len(rows.Values[0]) > 0 {
		rawMeta, _ = rows.Values[0][0].(string)
	}
	meta, err := decodeExistingExternalMeta(rawMeta)
	if err != nil {
		return "", false, fmt.Errorf("条目 %s 的 %w", dbItemID(id), err)
	}
	changed := false

	if needLegacy {
		existingText, _ := meta["text"].(string)
		if strings.TrimSpace(existingText) == "" {
			meta["text"] = model.TruncateUTF8Bytes([]byte(strings.TrimSpace(item.ExternalPostText)), 8000)
			if item.ExternalAuthorName != "" {
				if _, exists := meta["author_name"]; !exists {
					meta["author_name"] = item.ExternalAuthorName
				}
			}
			if item.ExternalAuthorHandle != "" {
				if _, exists := meta["author_handle"]; !exists {
					meta["author_handle"] = item.ExternalAuthorHandle
				}
			}
			if item.ExternalQuotedText != "" || item.ExternalQuotedAuthor != "" || item.ExternalQuotedURL != "" {
				q, _ := meta["quoted_tweet"].(map[string]any)
				if q == nil {
					q = map[string]any{}
				}
				if existingQT, _ := q["text"].(string); strings.TrimSpace(existingQT) == "" && item.ExternalQuotedText != "" {
					q["text"] = model.TruncateUTF8Bytes([]byte(strings.TrimSpace(item.ExternalQuotedText)), 2000)
				}
				if _, exists := q["author_name"]; !exists && item.ExternalQuotedAuthor != "" {
					q["author_name"] = item.ExternalQuotedAuthor
				}
				if _, exists := q["url"]; !exists && item.ExternalQuotedURL != "" {
					q["url"] = item.ExternalQuotedURL
				}
				meta["quoted_tweet"] = q
			}
			changed = true
		}
	}

	if needLock {
		locked, _ := meta["title_locked"].(bool)
		if !locked {
			meta["title_locked"] = true
			changed = true
		}
	}

	if !changed {
		return "", false, nil
	}
	encoded, err := model.EncodeExternalMeta(meta)
	if err != nil {
		return "", false, err
	}
	return encoded, true, nil
}

// setItemOCR 在单个事务里更新 OCR 状态/错误/尝试次数、ocr_text 与 FTS 行。
func (d *dbStore) setItemOCR(ctx context.Context, item model.AssetItem) error {
	id := itemDBID(item)
	if id <= 0 {
		return fmt.Errorf("条目尚未落库，无法写入 OCR 状态: %s", item.ID)
	}
	existingBody, err := d.queryItemBody(ctx, id)
	if err != nil {
		return err
	}
	ocrText := ""
	if item.OCR.Kind == model.OCRStatusReady {
		ocrText = item.OCR.Text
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
	if ocrText != "" {
		stmts = append(stmts, sqlite.Statement{
			SQL:  `INSERT INTO ocr_text(item_id, text) VALUES (?, ?)`,
			Args: []any{id, ocrText},
		})
	}
	// OCR 正文进入 FTS，先删后插保证索引一致
	stmts = append(stmts, sqlite.Statement{
		SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{id},
	})
	stmts = append(stmts, sqlite.Statement{
		SQL:  `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`,
		Args: []any{id, schema.BuildItemFTSBody(item, existingBody)},
	})
	if _, err := d.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("写入 OCR 状态失败: %w", err)
	}
	return nil
}

// softDeleteItem 软删除条目（写 deleted_at 毫秒时间戳与 trash_path）并同步删除 FTS 行。
func (d *dbStore) softDeleteItem(ctx context.Context, id string, trashPath string, deletedAtMs int64) error {
	dbID := parseDBID(id)
	if dbID <= 0 {
		return fmt.Errorf("条目尚未落库，无法删除: %s", id)
	}
	if deletedAtMs <= 0 {
		return fmt.Errorf("删除时间戳无效，无法删除条目: %s", id)
	}
	stmts := []sqlite.Statement{
		{SQL: `UPDATE items SET deleted_at = ?, trash_path = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
			Args: []any{deletedAtMs, schema.NullableString(trashPath), deletedAtMs, dbID}},
		{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{dbID}},
	}
	if _, err := d.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("删除条目失败: %w", err)
	}
	return nil
}

// updateTrashPath 更新软删除记录的废纸篓路径（撤回回滚后文件在废纸篓内被系统改名时必须同步）。
func (d *dbStore) updateTrashPath(ctx context.Context, id string, trashPath string) error {
	dbID := parseDBID(id)
	if dbID <= 0 {
		return fmt.Errorf("条目尚未落库，无法更新废纸篓路径: %s", id)
	}
	stmts := []sqlite.Statement{
		{SQL: `UPDATE items SET trash_path = ? WHERE id = ? AND deleted_at IS NOT NULL`,
			Args: []any{schema.NullableString(trashPath), dbID}},
	}
	if _, err := d.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("更新废纸篓路径失败: %w", err)
	}
	return nil
}

// restoreItem 清除软删除、按撤回后的真实相对路径更新 rel_path 并重建 FTS 行。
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
	stmts := []sqlite.Statement{
		{SQL: `UPDATE items SET deleted_at = NULL, trash_path = NULL, rel_path = ?, updated_at = ? WHERE id = ?`,
			Args: []any{schema.NullableString(relPath), restoredAtMs, dbID}},
		{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{dbID}},
		{SQL: `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`,
			Args: []any{dbID, schema.BuildItemFTSBody(item, existingBody)}},
	}
	if _, err := d.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("撤回条目失败: %w", err)
	}
	return nil
}

// hardDeleteItem 彻底移除单条条目行（连同标签关联、血缘、OCR 正文与 FTS 行）。
func (d *dbStore) hardDeleteItem(ctx context.Context, id string) error {
	dbID := parseDBID(id)
	if dbID <= 0 {
		return fmt.Errorf("条目尚未落库，无法彻底移除: %s", id)
	}
	return d.hardDeleteItemsByIDs(ctx, []int64{dbID})
}

// itemSelectColumnsFor 根据实际 items 表列结构返回与 assetItemFromRow 0..27 列严格对齐的 SELECT 列清单，
// 兼容未迁移到 V5/V4/V3/V2 的只读保护库。
func (d *dbStore) itemSelectColumnsFor(ctx context.Context) (string, error) {
	cols, err := schema.TableColumns(ctx, d.db, "items")
	if err != nil {
		return "", fmt.Errorf("检查 items 列结构失败: %w", err)
	}
	if cols["external_source"] && cols["uid"] && cols["mount_id"] && cols["space"] && cols["asset_tier"] && cols["tier_locked"] && cols["pixel_w"] && cols["pixel_h"] {
		return itemSelectColumns, nil
	}
	extCol := "'' AS external_source"
	if cols["external_source"] {
		extCol = "external_source"
	}
	uidCol := "'' AS uid"
	if cols["uid"] {
		uidCol = "uid"
	}
	mountCol := "0 AS mount_id"
	if cols["mount_id"] {
		mountCol = "mount_id"
	}
	spaceCol := "'mount' AS space"
	if cols["space"] {
		spaceCol = "space"
	}
	tierCol := "'' AS asset_tier"
	if cols["asset_tier"] {
		tierCol = "asset_tier"
	}
	lockedCol := "0 AS tier_locked"
	if cols["tier_locked"] {
		lockedCol = "tier_locked"
	}
	pixelWCol := "0 AS pixel_w"
	if cols["pixel_w"] {
		pixelWCol = "pixel_w"
	}
	pixelHCol := "0 AS pixel_h"
	if cols["pixel_h"] {
		pixelHCol = "pixel_h"
	}
	return "id, kind, storage, rel_path, name, ext, size, source_path, url, body, note, created_at, updated_at, missing, ocr_status, ocr_error, ocr_attempts, sha256, inode, thumb_status, " +
		extCol + ", " + uidCol + ", " + mountCol + ", " + spaceCol + ", " + tierCol + ", " + lockedCol + ", " + pixelWCol + ", " + pixelHCol, nil
}

// loadAllItems 读取全部未软删除条目（含标签与 OCR），按 created_at 降序（新入库在前）。
func (d *dbStore) loadAllItems(ctx context.Context, loc libfs.LibraryLocation) ([]model.AssetItem, error) {
	selectCols, err := d.itemSelectColumnsFor(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := d.db.Query(ctx, `SELECT `+selectCols+`
FROM items WHERE deleted_at IS NULL ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, fmt.Errorf("读取条目列表失败: %w", err)
	}

	items := scanItemRows(rows, loc, d.mounts)
	// 批量读取标签与 OCR 正文
	if err := d.attachTagsAndOCR(ctx, items, nil); err != nil {
		return nil, err
	}
	return items, nil
}

// scanItemRows 把 items 查询结果还原为条目并回填文件路径与展示字段（标签/OCR 由调用方挂载）。
func scanItemRows(rows sqlite.Rows, loc libfs.LibraryLocation, mounts map[int64]model.Mount) []model.AssetItem {
	items := make([]model.AssetItem, 0, len(rows.Values))
	for _, row := range rows.Values {
		item := assetItemFromRow(row)
		fillItemFilePath(&item, row, loc, mounts)
		items = append(items, item)
	}
	return items
}

// assetItemFromRow 把一行 items 记录还原为 AssetItem（展示字段由 store 层回填）。
func assetItemFromRow(row []any) model.AssetItem {
	getStr := func(i int) string {
		if i < len(row) && row[i] != nil {
			if s, ok := row[i].(string); ok {
				return s
			}
		}
		return ""
	}
	getInt := func(i int) int64 {
		if i < len(row) && row[i] != nil {
			if n, ok := row[i].(int64); ok {
				return n
			}
		}
		return 0
	}
	created := time.UnixMilli(getInt(11))
	updated := time.UnixMilli(getInt(12))
	if updated.IsZero() || updated.UnixMilli() <= 0 {
		updated = created
	}
	kind := model.AssetKind(getStr(1))
	body := getStr(9)
	note := getStr(10)
	if kind == model.AssetKindNote && note == "" && body != "" {
		note = body
	}
	space := model.ItemSpace(getStr(23))
	if space == "" {
		space = model.ItemSpaceMount
	}
	item := model.AssetItem{
		ID:             dbItemID(getInt(0)),
		UID:            getStr(21),
		MountID:        getInt(22),
		Space:          space,
		AssetTier:      model.AssetTier(getStr(24)),
		TierLocked:     getInt(25) != 0,
		Kind:           kind,
		Title:          getStr(4),
		Note:           note,
		SourceURL:      getStr(8),
		CreatedAt:      created,
		UpdatedAt:      updated,
		Storage:        getStr(2),
		Sha256:         getStr(17),
		ThumbStatus:    model.OCRStatusKind(getStr(19)),
		Ext:            getStr(5),
		SizeBytes:      getInt(6),
		ExternalSource: getStr(20),
		OCR: model.OCRStatus{
			Kind:     model.OCRStatusKind(getStr(14)),
			Error:    getStr(15),
			Attempts: int(getInt(16)),
		},
	}
	if kind == model.AssetKindNote {
		item.BodyRuneCount = utf8.RuneCountInString(note)
		item.BodyBytes = len(note)
	}
	switch kind {
	case model.AssetKindLink:
		item.AspectRatio = 1.38
	case model.AssetKindNote:
		item.AspectRatio = 1.18
	case model.AssetKindImage:
		pw := int(getInt(26))
		ph := int(getInt(27))
		if pw > 0 && ph > 0 {
			item.PixelWidth = pw
			item.PixelHeight = ph
			aspect := float64(pw) / float64(ph)
			if aspect < 0.52 {
				aspect = 0.52
			} else if aspect > 2.2 {
				aspect = 2.2
			}
			item.AspectRatio = aspect
		} else {
			item.AspectRatio = 1.28
		}
	}
	return item
}

// fillItemFilePath 从落库列回填文件类条目的本地路径与图片尺寸事实（支持多挂载根解析与离线保护）。
func fillItemFilePath(item *model.AssetItem, row []any, loc libfs.LibraryLocation, mounts map[int64]model.Mount) {
	getStr := func(i int) string {
		if i < len(row) && row[i] != nil {
			if s, ok := row[i].(string); ok {
				return s
			}
		}
		return ""
	}
	getInt := func(i int) int64 {
		if i < len(row) && row[i] != nil {
			if n, ok := row[i].(int64); ok {
				return n
			}
		}
		return 0
	}
	relPath := getStr(3)
	ext := getStr(5)
	dbSize := getInt(6)
	dbMissing := getInt(13)
	if item.Title == "" {
		item.Title = getStr(4)
	}
	if item.Ext == "" {
		item.Ext = ext
	}

	// 回填挂载根与挂载 UID；若对应挂载离线，条目只读保留、绝不标记缺失
	fileRoot := loc.RootPath
	mountOffline := false
	if item.MountID > 0 && mounts != nil {
		if m, ok := mounts[item.MountID]; ok {
			item.MountUID = m.UID
			if m.RootPath != "" {
				fileRoot = m.RootPath
			}
			if m.State == model.MountStateOffline {
				mountOffline = true
			}
		}
	}

	if relPath == "" {
		if item.Kind == model.AssetKindLink {
			// 链接条目只有「视频帖轻封面图」这一种缩略图：是否适用由 external_meta 的 poster_url 决定，
			// 这里只保留数据库里的真实 thumb_status，展示路径交给 decorateLoadedItem 在外部事实回填后计算。
			item.ThumbPath = ""
			return
		}
		// note/测试夹具：不落文件，也就不进缩略图队列
		item.ThumbStatus = model.OCRStatusNotApplicable
		item.ThumbPath = ""
		return
	}
	item.RelativePath = relPath
	if dbSize > 0 && item.SizeBytes <= 0 {
		item.SizeBytes = dbSize
	}
	if fileRoot == "" {
		return
	}
	// 真实文件条目：按挂载根（或历史库根）拼回绝对路径
	item.LocalFilePath = filepath.Join(fileRoot, filepath.FromSlash(relPath))
	// 缩略图统一落在数据目录 .assetry/thumbs/ 下：原图缺失或挂载离线也照样展示已有缩略图
	if loc.RootPath != "" {
		item.ThumbPath = thumbDisplayPath(&loc, *item, item.ThumbStatus)
	}
	if mountOffline {
		return
	}
	if dbMissing != 0 {
		item.FileHealth = model.FileHealth{Missing: true, ExpectedRelativePath: relPath}
		return
	}
	if item.Kind == model.AssetKindImage && item.AspectRatio <= 0 {
		item.AspectRatio = 1.28
	}
}

// attachTagsAndOCR 为条目批量挂载标签与 OCR 正文。
// scope 为空表示按全表读取（loadAllItems 用）；非空时只读这些条目，避免搜索结果连带全表正文。
func (d *dbStore) attachTagsAndOCR(ctx context.Context, items []model.AssetItem, scope []int64) error {
	if len(items) == 0 {
		return nil
	}
	filter := ""
	var args []any
	if len(scope) > 0 {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(scope)), ",")
		filter = " WHERE item_id IN (" + placeholders + ")"
		args = make([]any, 0, len(scope))
		for _, id := range scope {
			args = append(args, id)
		}
	}

	tagRows, err := d.db.Query(ctx, `SELECT it.item_id, t.name FROM item_tags it JOIN tags t ON t.id = it.tag_id`+filter+` ORDER BY t.name`, args...)
	if err != nil {
		return fmt.Errorf("读取标签关联失败: %w", err)
	}
	tagMap := make(map[string][]string)
	for _, row := range tagRows.Values {
		if len(row) != 2 {
			continue
		}
		itemID, _ := row[0].(int64)
		tag, _ := row[1].(string)
		tagMap[dbItemID(itemID)] = append(tagMap[dbItemID(itemID)], tag)
	}

	ocrRows, err := d.db.Query(ctx, `SELECT item_id, text FROM ocr_text`+filter, args...)
	if err != nil {
		return fmt.Errorf("读取 OCR 正文失败: %w", err)
	}
	ocrMap := make(map[string]string)
	for _, row := range ocrRows.Values {
		if len(row) != 2 {
			continue
		}
		itemID, _ := row[0].(int64)
		text, _ := row[1].(string)
		ocrMap[dbItemID(itemID)] = text
	}

	for i := range items {
		if tags, ok := tagMap[items[i].ID]; ok {
			items[i].Tags = tags
		}
		if text, ok := ocrMap[items[i].ID]; ok {
			items[i].OCR.Text = text
		}
	}
	return nil
}

// itemThumbStatusForInsert 决定落库时写入的 thumb_status：未显式指定时按 not_applicable 处理
// （真正适用的图片 / 视频文件在入库前已置 pending）。
func itemThumbStatusForInsert(item model.AssetItem) model.OCRStatusKind {
	if item.ThumbStatus == "" {
		return model.OCRStatusNotApplicable
	}
	return item.ThumbStatus
}

// parseDBID 从条目 ID 解析数字主键（itemDBID 的别名语义，负值表示无效）。
func parseDBID(id string) int64 {
	var n int64
	if _, err := fmt.Sscanf(id, "a-%d", &n); err != nil {
		return -1
	}
	return n
}

// ftsSearchItemIDs 仅查询 FTS5 命中的条目 ID（按 created_at DESC, id DESC），
// 供上层直接 O(1) 映射到内存 baseItems，彻底省去重复全列读取、标签/OCR 联查与磁盘 I/O。
func (d *dbStore) ftsSearchItemIDs(ctx context.Context, keywords []string) ([]string, error) {
	if len(keywords) == 0 {
		return nil, nil
	}
	expr, ok := schema.BuildFTSMatchQuery(keywords)
	if !ok {
		return nil, nil
	}
	rows, err := d.db.Query(ctx, `SELECT id
FROM items WHERE deleted_at IS NULL AND id IN (SELECT rowid FROM items_fts WHERE items_fts MATCH ?)
ORDER BY created_at DESC, id DESC`, expr)
	if err != nil {
		if single, isSingle := schema.SingleRuneKeyword(keywords); isSingle {
			pattern := "%" + schema.EscapeLikePattern(single) + "%"
			likeRows, likeErr := d.db.Query(ctx, `SELECT id
FROM items
WHERE deleted_at IS NULL AND (
	name LIKE ? ESCAPE '\'
	OR IFNULL(note, '') LIKE ? ESCAPE '\'
	OR IFNULL(url, '') LIKE ? ESCAPE '\'
	OR IFNULL(body, '') LIKE ? ESCAPE '\'
	OR id IN (SELECT item_id FROM ocr_text WHERE text LIKE ? ESCAPE '\')
	OR id IN (SELECT it.item_id FROM item_tags it JOIN tags t ON t.id = it.tag_id WHERE t.name LIKE ? ESCAPE '\')
)
ORDER BY created_at DESC, id DESC`, pattern, pattern, pattern, pattern, pattern, pattern)
			if likeErr != nil {
				return nil, fmt.Errorf("搜索执行失败: %v（单字 LIKE 兜底同样失败: %w）", err, likeErr)
			}
			rows = likeRows
		} else {
			return nil, fmt.Errorf("搜索执行失败: %w", err)
		}
	}
	ids := make([]string, 0, len(rows.Values))
	for _, row := range rows.Values {
		if len(row) == 0 {
			continue
		}
		if id, ok := row[0].(int64); ok && id > 0 {
			ids = append(ids, dbItemID(id))
		}
	}
	return ids, nil
}

// ftsSearchItems 执行 FTS5 全文检索（多关键词 AND），按 created_at DESC, id DESC 返回，
// 并回填文件路径、标签、OCR 与展示字段。keywords 为空时读取全部条目，loc 必须是真实库位置。
func (d *dbStore) ftsSearchItems(ctx context.Context, keywords []string, loc libfs.LibraryLocation) ([]model.AssetItem, error) {
	if len(keywords) == 0 {
		return d.loadAllItems(ctx, loc)
	}
	expr, ok := schema.BuildFTSMatchQuery(keywords)
	if !ok {
		// 关键词分词后没有任何可检索 token（如纯符号）：不命中任何条目，绝不退化成「返回全部」
		return nil, nil
	}
	selectCols, err := d.itemSelectColumnsFor(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := d.db.Query(ctx, `SELECT `+selectCols+`
FROM items WHERE deleted_at IS NULL AND id IN (SELECT rowid FROM items_fts WHERE items_fts MATCH ?)
ORDER BY created_at DESC, id DESC`, expr)
	if err != nil {
		// FTS 异常时仅单字查询退回 LIKE 兜底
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

// likeSearchItems 是仅单字查询才使用的 LIKE 兜底通路（FTS 索引异常时使用），
// 覆盖文件名、备注、标签、URL、正文与 OCR 正文。
func (d *dbStore) likeSearchItems(ctx context.Context, keyword string, loc libfs.LibraryLocation) ([]model.AssetItem, error) {
	selectCols, err := d.itemSelectColumnsFor(ctx)
	if err != nil {
		return nil, err
	}
	pattern := "%" + schema.EscapeLikePattern(keyword) + "%"
	rows, err := d.db.Query(ctx, `SELECT `+selectCols+`
FROM items
WHERE deleted_at IS NULL AND (
	name LIKE ? ESCAPE '\'
	OR IFNULL(note, '') LIKE ? ESCAPE '\'
	OR IFNULL(url, '') LIKE ? ESCAPE '\'
	OR IFNULL(body, '') LIKE ? ESCAPE '\'
	OR id IN (SELECT item_id FROM ocr_text WHERE text LIKE ? ESCAPE '\')
	OR id IN (SELECT it.item_id FROM item_tags it JOIN tags t ON t.id = it.tag_id WHERE t.name LIKE ? ESCAPE '\')
)
ORDER BY created_at DESC, id DESC`, pattern, pattern, pattern, pattern, pattern, pattern)
	if err != nil {
		return nil, fmt.Errorf("LIKE 检索失败: %w", err)
	}
	return d.attachAndReturn(ctx, rows, loc)
}

// attachAndReturn 把 items 结果行还原为条目并挂载标签与 OCR 正文（只读命中行）。
func (d *dbStore) attachAndReturn(ctx context.Context, rows sqlite.Rows, loc libfs.LibraryLocation) ([]model.AssetItem, error) {
	items := scanItemRows(rows, loc, d.mounts)
	if err := d.attachTagsAndOCR(ctx, items, itemDBIDs(items)); err != nil {
		return nil, err
	}
	return items, nil
}

// SoftDeleteRetention 是普通 note/link 软删除行的自动清除保留时长（架构 4.3 契约：30 天）。
// 带 external_source + external_id 的外部书签/剪藏软删除行保留作墓碑，不受此清除影响（架构 7.6）。
const SoftDeleteRetention = 30 * 24 * time.Hour

// metaKeyFTSFailedOCRCleaned 记录是否已完成历史 failed OCR 诊断的 FTS 一次性清理。
const metaKeyFTSFailedOCRCleaned = "fts_failed_ocr_cleaned"

// softDeletedFileRow 是对账阶段待核验废纸篓是否已空的软删除文件行。
type softDeletedFileRow struct {
	id        int64
	trashPath string
}

// cleanLegacyFailedOCRFTSOnce 在打开可写库时执行一次幂等清理：
// 清除早期版本可能写入 ocr_text / items_fts 的 OCR failed 诊断文本，之后写入 meta 标记不再重复扫描。
func (d *dbStore) cleanLegacyFailedOCRFTSOnce(ctx context.Context, items []model.AssetItem) (int, error) {
	rows, err := d.db.Query(ctx, `SELECT value FROM meta WHERE key = ?`, metaKeyFTSFailedOCRCleaned)
	if err != nil {
		return 0, fmt.Errorf("读取 FTS 历史清理标记失败: %w", err)
	}
	if len(rows.Values) > 0 && len(rows.Values[0]) > 0 {
		if val, ok := rows.Values[0][0].(string); ok && val == "1" {
			return 0, nil
		}
	}

	var failedItems []model.AssetItem
	for _, it := range items {
		if it.OCR.Kind == model.OCRStatusFailed && itemDBID(it) > 0 {
			failedItems = append(failedItems, it)
		}
	}

	stmts := make([]sqlite.Statement, 0, len(failedItems)*2+2)
	stmts = append(stmts, sqlite.Statement{
		SQL:  `DELETE FROM ocr_text WHERE item_id IN (SELECT id FROM items WHERE ocr_status = ?)`,
		Args: []any{string(model.OCRStatusFailed)},
	})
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
	stmts = append(stmts, sqlite.Statement{
		SQL:  `INSERT OR REPLACE INTO meta(key, value) VALUES (?, '1')`,
		Args: []any{metaKeyFTSFailedOCRCleaned},
	})
	if _, err := d.db.Transaction(ctx, stmts); err != nil {
		return 0, fmt.Errorf("清理历史 failed OCR FTS 诊断失败: %w", err)
	}
	return len(failedItems), nil
}

// rebuildAllFTS 在单事务内按全部活跃条目重建 items_fts，同时清除非 ready 条目的多余 ocr_text 行。
func (d *dbStore) rebuildAllFTS(ctx context.Context, items []model.AssetItem) error {
	bodyRows, err := d.db.Query(ctx, `SELECT id, IFNULL(body, '') FROM items WHERE deleted_at IS NULL`)
	if err != nil {
		return fmt.Errorf("读取条目正文用于重建 FTS 失败: %w", err)
	}
	bodies := make(map[int64]string, len(bodyRows.Values))
	for _, raw := range bodyRows.Values {
		if len(raw) < 2 {
			continue
		}
		id, ok := raw[0].(int64)
		if !ok || id <= 0 {
			continue
		}
		body, _ := raw[1].(string)
		bodies[id] = body
	}

	stmts := make([]sqlite.Statement, 0, len(items)+3)
	stmts = append(stmts,
		sqlite.Statement{SQL: `DELETE FROM ocr_text WHERE item_id IN (SELECT id FROM items WHERE ocr_status <> ?)`, Args: []any{string(model.OCRStatusReady)}},
		sqlite.Statement{SQL: `DELETE FROM items_fts`},
	)
	for _, it := range items {
		dbID := itemDBID(it)
		if dbID <= 0 {
			continue
		}
		stmts = append(stmts, sqlite.Statement{
			SQL:  `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`,
			Args: []any{dbID, schema.BuildItemFTSBody(it, bodies[dbID])},
		})
	}
	stmts = append(stmts, sqlite.Statement{
		SQL:  `INSERT OR REPLACE INTO meta(key, value) VALUES (?, '1')`,
		Args: []any{metaKeyFTSFailedOCRCleaned},
	})
	if _, err := d.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("重建全文检索索引失败: %w", err)
	}
	return nil
}

// purgeExpiredSoftDeletedNotesAndLinks 物理清除软删除满 30 天的普通 note/link 行；
// 带 external_source 与 external_id 的外部书签/剪藏软删除行保留作墓碑，绝不清除。
func (d *dbStore) purgeExpiredSoftDeletedNotesAndLinks(ctx context.Context, cutoffMs int64) ([]string, error) {
	rows, err := d.db.Query(ctx, `SELECT id FROM items
WHERE deleted_at IS NOT NULL
  AND deleted_at <= ?
  AND kind IN (?, ?)
  AND (COALESCE(TRIM(external_source), '') = '' OR COALESCE(TRIM(external_id), '') = '')
ORDER BY id ASC`,
		cutoffMs, string(model.AssetKindNote), string(model.AssetKindLink))
	if err != nil {
		return nil, fmt.Errorf("查询过期软删除文本/链接失败: %w", err)
	}
	var dbIDs []int64
	var itemIDs []string
	for _, raw := range rows.Values {
		if len(raw) == 0 {
			continue
		}
		id, ok := raw[0].(int64)
		if !ok || id <= 0 {
			continue
		}
		dbIDs = append(dbIDs, id)
		itemIDs = append(itemIDs, dbItemID(id))
	}
	if len(dbIDs) == 0 {
		return nil, nil
	}
	if err := d.hardDeleteItemsByIDs(ctx, dbIDs); err != nil {
		return nil, err
	}
	return itemIDs, nil
}

// softDeletedFileRows 查出带废纸篓路径的普通文件软删除行（跳过外部书签/剪藏墓碑行）。
// mountID 非 nil 时仅限定该挂载（Hub 模式按在线挂载分别核验）。
func (d *dbStore) softDeletedFileRows(ctx context.Context, mountID *int64) ([]softDeletedFileRow, error) {
	query := `SELECT id, trash_path FROM items
WHERE deleted_at IS NOT NULL
  AND kind NOT IN (?, ?)
  AND trash_path IS NOT NULL AND TRIM(trash_path) <> ''
  AND (COALESCE(TRIM(external_source), '') = '' OR COALESCE(TRIM(external_id), '') = '')`
	args := []any{string(model.AssetKindNote), string(model.AssetKindLink)}
	if mountID != nil {
		query += ` AND mount_id = ?`
		args = append(args, *mountID)
	}
	query += ` ORDER BY id ASC`

	rows, err := d.db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("查询待核验废纸篓的软删除条目失败: %w", err)
	}
	out := make([]softDeletedFileRow, 0, len(rows.Values))
	for _, raw := range rows.Values {
		if len(raw) < 2 {
			continue
		}
		id, ok := raw[0].(int64)
		trashPath, pathOK := raw[1].(string)
		if !ok || id <= 0 || !pathOK || strings.TrimSpace(trashPath) == "" {
			continue
		}
		out = append(out, softDeletedFileRow{id: id, trashPath: trashPath})
	}
	return out, nil
}

// hardDeleteItemsByIDs 在单个事务内批量物理清除指定条目、其 FTS 行、关联血缘及孤立标签。
func (d *dbStore) hardDeleteItemsByIDs(ctx context.Context, dbIDs []int64) error {
	if len(dbIDs) == 0 {
		return nil
	}
	stmts := make([]sqlite.Statement, 0, len(dbIDs)*3+1)
	for _, id := range dbIDs {
		if id <= 0 {
			continue
		}
		stmts = append(stmts,
			sqlite.Statement{SQL: `DELETE FROM item_relations WHERE from_uid IN (SELECT uid FROM items WHERE id = ?) OR to_uid IN (SELECT uid FROM items WHERE id = ?)`, Args: []any{id, id}},
			sqlite.Statement{SQL: `DELETE FROM items WHERE id = ?`, Args: []any{id}},
			sqlite.Statement{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{id}},
		)
	}
	if len(stmts) == 0 {
		return nil
	}
	stmts = append(stmts, sqlite.Statement{
		SQL: `DELETE FROM tags WHERE id NOT IN (SELECT DISTINCT tag_id FROM item_tags)`,
	})
	if _, err := d.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("批量物理清除软删除条目失败: %w", err)
	}
	return nil
}

// itemDBIDs 取出条目的数字主键（用于把标签/OCR 读取限定在结果集内）。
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
