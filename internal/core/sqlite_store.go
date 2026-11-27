package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
)

// dbStore 封装单条 SQLite 连接上的条目/标签/备注/OCR 落库与读取。
type dbStore struct {
	db *sqlite.DB
}

// nullableString 把空字符串转为 SQL NULL（如 link/note 的 storage 与 rel_path）。
func nullableString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// insertItem 在单个事务（BEGIN IMMEDIATE）里原子写入 items、标签、ocr_text 与 items_fts；返回带数字 ID 的落库条目。
func (d *dbStore) insertItem(ctx context.Context, rec itemRecord) (AssetItem, error) {
	stmts := []sqlite.Statement{
		{SQL: `INSERT INTO items (kind, storage, rel_path, name, ext, size, mtime, sha256, source_path, url, body, note, created_at, updated_at, ocr_status, ocr_error, ocr_attempts, thumb_status)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'pending')`,
			Args: []any{
				string(rec.item.Kind), nullableString(rec.storage), nullableString(rec.relPath), rec.name, nullableString(rec.ext),
				rec.size, rec.mtime, nullableString(rec.sha256), nullableString(rec.sourcePath), nullableString(rec.url), nullableString(rec.body), nullableString(rec.item.Note),
				rec.item.CreatedAt.UnixMilli(), rec.item.UpdatedAt.UnixMilli(),
				string(rec.item.OCR.Kind), nullableString(rec.item.OCR.Error), rec.item.OCR.Attempts,
			}},
	}

	tags := append([]string(nil), rec.item.Tags...)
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
	if rec.item.OCR.Kind == OCRStatusReady && rec.ocrText != "" {
		stmts = append(stmts, sqlite.Statement{
			SQL:  `INSERT OR REPLACE INTO ocr_text(item_id, text) VALUES ((SELECT MAX(id) FROM items), ?)`,
			Args: []any{rec.ocrText},
		})
	}
	stmts = append(stmts, sqlite.Statement{
		SQL:  `INSERT INTO items_fts(rowid, body) VALUES ((SELECT MAX(id) FROM items), ?)`,
		Args: []any{buildItemFTSBody(rec.item, rec.body)},
	})

	results, err := d.db.Transaction(ctx, stmts)
	if err != nil {
		return AssetItem{}, fmt.Errorf("写入条目与索引失败: %w", err)
	}
	rec.item.ID = dbItemID(results[0].LastInsertID)
	rec.item.Storage = rec.storage
	rec.item.RelativePath = rec.relPath
	rec.item.Sha256 = rec.sha256
	return rec.item, nil
}

// updateItemMutable 在单个事务里更新标题/备注/URL/标签与 FTS 行。
func (d *dbStore) updateItemMutable(ctx context.Context, item AssetItem) error {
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
	if item.Kind == AssetKindNote {
		existingBody = item.Note
		stmts = append(stmts, sqlite.Statement{
			SQL:  `UPDATE items SET name = ?, note = ?, body = ?, url = ?, updated_at = ? WHERE id = ?`,
			Args: []any{item.Title, nullableString(item.Note), nullableString(item.Note), nullableString(item.SourceURL), updatedAtMs, id},
		})
	} else {
		stmts = append(stmts, sqlite.Statement{
			SQL:  `UPDATE items SET name = ?, note = ?, url = ?, updated_at = ? WHERE id = ?`,
			Args: []any{item.Title, nullableString(item.Note), nullableString(item.SourceURL), updatedAtMs, id},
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
			Args: []any{id, buildItemFTSBody(item, existingBody)},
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

// setItemOCR 在单个事务里更新 OCR 状态/错误/尝试次数、ocr_text 与 FTS 行。
func (d *dbStore) setItemOCR(ctx context.Context, item AssetItem) error {
	id := itemDBID(item)
	if id <= 0 {
		return fmt.Errorf("条目尚未落库，无法写入 OCR 状态: %s", item.ID)
	}
	existingBody, err := d.queryItemBody(ctx, id)
	if err != nil {
		return err
	}
	ocrText := ""
	if item.OCR.Kind == OCRStatusReady {
		ocrText = item.OCR.Text
	}
	updatedAtMs := item.UpdatedAt.UnixMilli()
	if updatedAtMs <= 0 {
		updatedAtMs = time.Now().UnixMilli()
	}
	stmts := []sqlite.Statement{
		{SQL: `UPDATE items SET ocr_status = ?, ocr_error = ?, ocr_attempts = ?, updated_at = ? WHERE id = ?`,
			Args: []any{string(item.OCR.Kind), nullableString(item.OCR.Error), item.OCR.Attempts, updatedAtMs, id}},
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
		Args: []any{id, buildItemFTSBody(item, existingBody)},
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
			Args: []any{deletedAtMs, nullableString(trashPath), deletedAtMs, dbID}},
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
			Args: []any{nullableString(trashPath), dbID}},
	}
	if _, err := d.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("更新废纸篓路径失败: %w", err)
	}
	return nil
}

// restoreItem 清除软删除、按撤回后的真实相对路径更新 rel_path 并重建 FTS 行。
func (d *dbStore) restoreItem(ctx context.Context, item AssetItem, relPath string, restoredAtMs int64) error {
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
			Args: []any{nullableString(relPath), restoredAtMs, dbID}},
		{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{dbID}},
		{SQL: `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`,
			Args: []any{dbID, buildItemFTSBody(item, existingBody)}},
	}
	if _, err := d.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("撤回条目失败: %w", err)
	}
	return nil
}

// hardDeleteItem 彻底移除条目行（连同标签关联、OCR 正文与 FTS 行，外键级联处理关联表）。
func (d *dbStore) hardDeleteItem(ctx context.Context, id string) error {
	dbID := parseDBID(id)
	if dbID <= 0 {
		return fmt.Errorf("条目尚未落库，无法彻底移除: %s", id)
	}
	stmts := []sqlite.Statement{
		{SQL: `DELETE FROM items WHERE id = ?`, Args: []any{dbID}},
		{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{dbID}},
		{SQL: `DELETE FROM tags WHERE id NOT IN (SELECT DISTINCT tag_id FROM item_tags)`},
	}
	if _, err := d.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("彻底移除条目失败: %w", err)
	}
	return nil
}

// loadAllItems 读取全部未软删除条目（含标签与 OCR），按 created_at 降序（新入库在前）。
func (d *dbStore) loadAllItems(ctx context.Context, loc LibraryLocation) ([]AssetItem, error) {
	rows, err := d.db.Query(ctx, `SELECT id, kind, storage, rel_path, name, ext, size, source_path, url, body, note, created_at, updated_at, missing, ocr_status, ocr_error, ocr_attempts, sha256
FROM items WHERE deleted_at IS NULL ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, fmt.Errorf("读取条目列表失败: %w", err)
	}

	items := make([]AssetItem, 0, len(rows.Values))
	for _, row := range rows.Values {
		item := assetItemFromRow(row)
		fillItemFilePath(&item, row, loc)
		items = append(items, item)
	}

	// 批量读取标签与 OCR 正文
	if err := d.attachTagsAndOCR(ctx, items); err != nil {
		return nil, err
	}
	return items, nil
}

// assetItemFromRow 把一行 items 记录还原为 AssetItem（展示字段由 store 层回填）。
func assetItemFromRow(row []any) AssetItem {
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
	kind := AssetKind(getStr(1))
	body := getStr(9)
	note := getStr(10)
	if kind == AssetKindNote && note == "" && body != "" {
		note = body
	}
	item := AssetItem{
		ID:        dbItemID(getInt(0)),
		Kind:      kind,
		Title:     getStr(4),
		Note:      note,
		SourceURL: getStr(8),
		CreatedAt: created,
		UpdatedAt: updated,
		Storage:   getStr(2),
		Sha256:    getStr(17),
		OCR: OCRStatus{
			Kind:     OCRStatusKind(getStr(14)),
			Error:    getStr(15),
			Attempts: int(getInt(16)),
		},
	}
	switch kind {
	case AssetKindLink:
		item.AspectRatio = 1.38
		item.DimensionsText = "网页书签"
		item.FileSizeText = "—"
	case AssetKindNote:
		item.AspectRatio = 1.18
		item.DimensionsText = fmt.Sprintf("%d 字", len([]rune(note)))
		item.FileSizeText = fmt.Sprintf("%d KB", max(1, len(note)/1024))
	}
	return item
}

// fillItemFilePath 从落库列回填文件类条目的本地路径与展示字段（重开恢复用）。
func fillItemFilePath(item *AssetItem, row []any, loc LibraryLocation) {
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
	if relPath == "" {
		return // link/note/测试夹具：不落文件
	}
	item.RelativePath = relPath
	if dbSize > 0 && item.FileSizeText == "" {
		item.FileSizeText = formatByteCount(dbSize)
	}
	if item.DimensionsText == "" {
		extLabel := strings.ToUpper(strings.TrimPrefix(ext, "."))
		if extLabel != "" {
			item.DimensionsText = extLabel
		} else if item.Kind == AssetKindImage {
			item.DimensionsText = "本地图片"
		} else {
			item.DimensionsText = "本地文件"
		}
	}
	if loc.RootPath == "" {
		return
	}
	// 真实文件条目：按库根拼回绝对路径
	item.LocalFilePath = filepath.Join(loc.RootPath, filepath.FromSlash(relPath))
	if dbMissing != 0 {
		item.FileHealth = FileHealth{Missing: true, ExpectedRelativePath: relPath}
		return
	}
	if info, err := os.Stat(item.LocalFilePath); err == nil {
		if item.FileSizeText == "" {
			item.FileSizeText = formatByteCount(info.Size())
		}
		if item.Kind == AssetKindImage {
			if aspect, dims := readImageDimensions(item.LocalFilePath); dims != "" {
				item.AspectRatio = aspect
				item.DimensionsText = dims
			} else if item.AspectRatio <= 0 {
				item.AspectRatio = 1.28
			}
		}
	} else {
		item.FileHealth = FileHealth{Missing: true, ExpectedRelativePath: relPath}
	}
}

// attachTagsAndOCR 为条目批量挂载标签与 OCR 正文。
func (d *dbStore) attachTagsAndOCR(ctx context.Context, items []AssetItem) error {
	if len(items) == 0 {
		return nil
	}
	ids := make([]string, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.ID)
	}

	tagRows, err := d.db.Query(ctx, `SELECT it.item_id, t.name FROM item_tags it JOIN tags t ON t.id = it.tag_id ORDER BY t.name`)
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

	ocrRows, err := d.db.Query(ctx, `SELECT item_id, text FROM ocr_text`)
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

// parseDBID 从条目 ID 解析数字主键（itemDBID 的别名语义，负值表示无效）。
func parseDBID(id string) int64 {
	var n int64
	if _, err := fmt.Sscanf(id, "a-%d", &n); err != nil {
		return -1
	}
	return n
}

// ftsSearchItems 按多关键词 AND 语义执行 FTS 短语/前缀查询，返回按创建时间降序的条目。
func (d *dbStore) ftsSearchItems(ctx context.Context, keywords []string) ([]AssetItem, error) {
	if len(keywords) == 0 {
		return d.loadAllItems(ctx, LibraryLocation{})
	}
	matches := make(map[int64]bool)
	for _, kw := range keywords {
		expr := buildFTSMatchExpr(kw)
		if expr == "" {
			continue
		}
		rows, err := d.db.Query(ctx, `SELECT rowid FROM items_fts WHERE items_fts MATCH ?`, expr)
		if err != nil {
			// FTS 异常时 1 字查询退回 LIKE 兜底
			if len([]rune(kw)) <= 1 {
				likeRows, lErr := d.db.Query(ctx, `SELECT id FROM items WHERE deleted_at IS NULL AND (name LIKE ? OR note LIKE ? OR url LIKE ?)`,
					"%"+kw+"%", "%"+kw+"%", "%"+kw+"%")
				if lErr != nil {
					return nil, fmt.Errorf("搜索执行失败: %w", err)
				}
				for _, row := range likeRows.Values {
					if id, ok := row[0].(int64); ok {
						matches[id] = true
					}
				}
				continue
			}
			return nil, fmt.Errorf("搜索执行失败: %w", err)
		}
		kwSet := make(map[int64]bool)
		for _, row := range rows.Values {
			if id, ok := row[0].(int64); ok {
				kwSet[id] = true
			}
		}
		// AND 语义：只保留同时命中全部关键词的条目
		if len(matches) == 0 && len(kwSet) > 0 {
			for id := range kwSet {
				matches[id] = true
			}
		} else {
			for id := range matches {
				if !kwSet[id] {
					delete(matches, id)
				}
			}
		}
	}

	if len(matches) == 0 {
		return nil, nil
	}
	ids := make([]int64, 0, len(matches))
	for id := range matches {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, 0, len(ids))
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := d.db.Query(ctx, `SELECT id, kind, storage, rel_path, name, ext, size, source_path, url, body, note, created_at, updated_at, missing, ocr_status, ocr_error, ocr_attempts, sha256
FROM items WHERE deleted_at IS NULL AND id IN (`+placeholders+`) ORDER BY created_at DESC, id DESC`, args...)
	if err != nil {
		return nil, fmt.Errorf("读取搜索结果失败: %w", err)
	}
	items := make([]AssetItem, 0, len(rows.Values))
	for _, row := range rows.Values {
		items = append(items, assetItemFromRow(row))
	}
	if err := d.attachTagsAndOCR(ctx, items); err != nil {
		return nil, err
	}
	return items, nil
}

// buildFTSMatchExpr 把单个用户关键词转成转义后的 FTS5 短语（中文按字展开）或前缀表达式。
func buildFTSMatchExpr(kw string) string {
	trimmed := strings.TrimSpace(kw)
	if trimmed == "" {
		return ""
	}
	runes := []rune(trimmed)
	allCJK := true
	for _, r := range runes {
		if !isCJKRune(r) {
			allCJK = false
			break
		}
	}
	if allCJK && len(runes) > 1 {
		// 中文短语：字与字之间空格分隔（FTS5 默认空格即连续 token = 短语）
		escaped := make([]string, 0, len(runes))
		for _, r := range runes {
			escaped = append(escaped, escapeFTSToken(string(r)))
		}
		return `"` + strings.Join(escaped, " ") + `"`
	}
	if allCJK && len(runes) == 1 {
		// 单个中文字符：直接转义为带引号 token
		return `"` + escapeFTSToken(trimmed) + `"`
	}
	// 非中文：转义后加前缀匹配
	return `"` + escapeFTSToken(trimmed) + `"*`
}

// escapeFTSToken 转义 FTS5 token 内的特殊字符，防止语法注入。
func escapeFTSToken(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '"', '*', '(', ')', ':', '^', '-', '+', '{', '}':
			// 直接剔除 FTS 语法字符（对用户输入而言剔除比转义更安全直观）
			continue
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
