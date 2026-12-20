package core

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	"assetry/internal/core/model"
	"github.com/egoist/mygo/plugins/sqlite"
)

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
