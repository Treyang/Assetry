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

// storageOrNull 把空 storage 归为 NULL（link/note 不落文件；linked 属 v0.2+，S1 不写入）。
func storageOrNull(storage string) any {
	if storage == "" {
		return nil
	}
	return storage
}

// insertItem 在单个事务里写入 items、标签、items_fts；返回带数字 ID 的落库条目。
func (d *dbStore) insertItem(ctx context.Context, rec itemRecord) (AssetItem, error) {
	stmts := []sqlite.Statement{
		{SQL: `INSERT INTO items (kind, storage, rel_path, name, ext, size, mtime, source_path, url, body, note, created_at, updated_at, ocr_status, ocr_error, ocr_attempts, thumb_status)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'pending')`,
			Args: []any{
				string(rec.item.Kind), storageOrNull(rec.storage), rec.relPath, rec.name, rec.ext,
				rec.size, rec.mtime, rec.sourcePath, rec.url, rec.body, rec.item.Note,
				rec.item.CreatedAt.UnixMilli(), rec.item.UpdatedAt.UnixMilli(),
				string(rec.item.OCR.Kind), rec.item.OCR.Error, rec.item.OCR.Attempts,
			}},
	}

	// 拿新插入的 items.id：直接读该连接刚生成的 last_insert_rowid 不可靠（后续语句会覆盖），
	// 用 (SELECT MAX(id) FROM items) 在 BEGIN IMMEDIATE 独占写锁下绝对唯一。
	// 这里先单独执行插入并通过结果捕获，再拼装后续语句。
	results, err := d.db.Transaction(ctx, stmts)
	if err != nil {
		return AssetItem{}, fmt.Errorf("写入条目失败: %w", err)
	}
	newID := results[0].LastInsertID

	rec.item.ID = dbItemID(newID)

	// 标签 + OCR 正文 + FTS 行：同一事务内完成，保证索引一致。
	stmts2 := []sqlite.Statement{}
	if rec.item.OCR.Kind != OCRStatusNotApplicable || rec.ocrText != "" {
		stmts2 = append(stmts2, sqlite.Statement{
			SQL:  `INSERT OR REPLACE INTO ocr_text(item_id, text) VALUES (?, ?)`,
			Args: []any{newID, rec.ocrText},
		})
	}
	stmts2 = itemTagIDs(stmts2, rec.item)
	stmts2 = append(stmts2, sqlite.Statement{
		SQL:  `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`,
		Args: []any{newID, buildItemFTSBody(rec.item)},
	})
	if _, err := d.db.Transaction(ctx, stmts2); err != nil {
		return AssetItem{}, fmt.Errorf("写入条目标签与索引失败: %w", err)
	}
	return rec.item, nil
}

// updateItemMutable 在单个事务里更新标题/备注/URL/标签与 FTS 行。
func (d *dbStore) updateItemMutable(ctx context.Context, item AssetItem) error {
	id := itemDBID(item)
	if id <= 0 {
		return fmt.Errorf("条目尚未落库，无法更新: %s", item.ID)
	}
	stmts := []sqlite.Statement{
		{SQL: `UPDATE items SET name = ?, note = ?, url = ?, updated_at = ? WHERE id = ?`,
			Args: []any{item.Title, item.Note, item.SourceURL, time.Now().UnixMilli(), id}},
		{SQL: `DELETE FROM item_tags WHERE item_id = ?`, Args: []any{id}},
		{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{id}},
	}
	stmts = itemTagIDs(stmts, item)
	stmts = append(stmts, sqlite.Statement{
		SQL:  `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`,
		Args: []any{id, buildItemFTSBody(item)},
	})
	if _, err := d.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("更新条目失败: %w", err)
	}
	return nil
}

// setItemOCR 在单个事务里更新 OCR 状态/错误/尝试次数、ocr_text 与 FTS 行。
func (d *dbStore) setItemOCR(ctx context.Context, item AssetItem) error {
	id := itemDBID(item)
	if id <= 0 {
		return fmt.Errorf("条目尚未落库，无法写入 OCR 状态: %s", item.ID)
	}
	ocrText := ""
	if item.OCR.Kind == OCRStatusReady {
		ocrText = item.OCR.Text
	}
	stmts := []sqlite.Statement{
		{SQL: `UPDATE items SET ocr_status = ?, ocr_error = ?, ocr_attempts = ?, updated_at = ? WHERE id = ?`,
			Args: []any{string(item.OCR.Kind), item.OCR.Error, item.OCR.Attempts, time.Now().UnixMilli(), id}},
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
		Args: []any{id, buildItemFTSBody(item)},
	})
	if _, err := d.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("写入 OCR 状态失败: %w", err)
	}
	return nil
}

// softDeleteItem 软删除条目（写 deleted_at）并同步删除 FTS 行。
func (d *dbStore) softDeleteItem(ctx context.Context, id string, trashPath string) error {
	dbID := parseDBID(id)
	if dbID <= 0 {
		return fmt.Errorf("条目尚未落库，无法删除: %s", id)
	}
	stmts := []sqlite.Statement{
		{SQL: `UPDATE items SET deleted_at = ?, trash_path = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
			Args: []any{time.Now().UnixMilli(), trashPath, time.Now().UnixMilli(), dbID}},
		{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{dbID}},
	}
	if _, err := d.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("删除条目失败: %w", err)
	}
	return nil
}

// restoreItem 清除软删除并重建 FTS 行。
func (d *dbStore) restoreItem(ctx context.Context, item AssetItem) error {
	dbID := itemDBID(item)
	if dbID <= 0 {
		return fmt.Errorf("条目尚未落库，无法撤回: %s", item.ID)
	}
	stmts := []sqlite.Statement{
		{SQL: `UPDATE items SET deleted_at = NULL, trash_path = NULL, updated_at = ? WHERE id = ?`,
			Args: []any{time.Now().UnixMilli(), dbID}},
		{SQL: `DELETE FROM items_fts WHERE rowid = ?`, Args: []any{dbID}},
		{SQL: `INSERT INTO items_fts(rowid, body) VALUES (?, ?)`,
			Args: []any{dbID, buildItemFTSBody(item)}},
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
	}
	if _, err := d.db.Transaction(ctx, stmts); err != nil {
		return fmt.Errorf("彻底移除条目失败: %w", err)
	}
	return nil
}

// loadAllItems 读取全部未软删除条目（含标签与 OCR），按 created_at 降序（新入库在前）。
func (d *dbStore) loadAllItems(ctx context.Context, loc LibraryLocation) ([]AssetItem, error) {
	rows, err := d.db.Query(ctx, `SELECT id, kind, storage, rel_path, name, ext, size, source_path, url, body, note, created_at, updated_at, ocr_status, ocr_error, ocr_attempts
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
	return AssetItem{
		ID:        dbItemID(getInt(0)),
		Kind:      AssetKind(getStr(1)),
		Title:     getStr(4),
		Note:      getStr(10),
		SourceURL: getStr(8),
		CreatedAt: created,
		UpdatedAt: updated,
		OCR: OCRStatus{
			Kind:     OCRStatusKind(getStr(13)),
			Error:    getStr(14),
			Attempts: int(getInt(15)),
		},
	}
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
	if item.Title == "" {
		item.Title = getStr(4)
	}
	if relPath == "" {
		return // link/note：不落文件
	}
	if strings.HasPrefix(relPath, "fixture://") || strings.HasPrefix(relPath, "link://") || strings.HasPrefix(relPath, "note://") {
		return // 测试夹具与链接/笔记占位 rel_path：无真实文件
	}
	// 真实文件条目：按库根拼回绝对路径
	item.LocalFilePath = filepath.Join(loc.RootPath, filepath.FromSlash(relPath))
	if info, err := os.Stat(item.LocalFilePath); err == nil {
		if item.FileSizeText == "" {
			item.FileSizeText = formatByteCount(info.Size())
		}
		if item.DimensionsText == "" && item.Kind == AssetKindImage {
			if _, dims := readImageDimensions(item.LocalFilePath); dims != "" {
				item.DimensionsText = dims
			}
		}
	} else {
		item.FileHealth = FileHealth{Missing: true, ExpectedRelativePath: relPath}
	}
	_ = getInt(6)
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
	rows, err := d.db.Query(ctx, `SELECT id, kind, storage, rel_path, name, ext, size, source_path, url, body, note, created_at, updated_at, ocr_status, ocr_error, ocr_attempts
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
