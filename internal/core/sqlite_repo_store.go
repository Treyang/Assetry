package core

import (
	"context"
	"fmt"
	"sort"

	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"github.com/egoist/mygo/plugins/sqlite"
)

// itemTagIDs 生成条目标签的排序去重列表（大小写不敏感语义由 tags 表 COLLATE NOCASE 保证）。
func itemTagIDs(stmts []sqlite.Statement, item model.AssetItem) []sqlite.Statement {
	tags := append([]string(nil), item.Tags...)
	sort.Strings(tags)
	for _, tag := range tags {
		stmts = append(stmts, sqlite.Statement{
			SQL:  `INSERT OR IGNORE INTO tags(name) VALUES (?)`,
			Args: []any{tag},
		})
	}
	for _, tag := range tags {
		stmts = append(stmts, sqlite.Statement{
			SQL: `INSERT OR IGNORE INTO item_tags(item_id, tag_id)
SELECT ?, (SELECT id FROM tags WHERE name = ?)`,
			Args: []any{itemDBID(item), tag},
		})
	}
	return stmts
}

// itemDBID 从条目 ID 解析数字主键；无法解析返回 -1（内部使用前必须已落库）。
func itemDBID(item model.AssetItem) int64 {
	var id int64
	if _, err := fmt.Sscanf(item.ID, "a-%d", &id); err != nil {
		return -1
	}
	return id
}

// attachExternalFacts 批量回填 external_id 与 external_meta 派生的事实字段
// （ExternalID / MediaIndex / HasExternalVideo）：条目加载后调用，保证内存模型与落库一致。
// 不改表结构与迁移版本：这两列从 V2 起就已存在，这里只读；未带外部序号的条目 MediaIndex = -1。
func (d *dbStore) attachExternalFacts(ctx context.Context, items []model.AssetItem) error {
	for i := range items {
		items[i].MediaIndex = -1
	}
	if len(items) == 0 {
		return nil
	}
	index := make(map[int64]int, len(items))
	for i := range items {
		if id := itemDBID(items[i]); id > 0 {
			index[id] = i
		}
	}
	if len(index) == 0 {
		return nil
	}
	cols, err := schema.TableColumns(ctx, d.db, "items")
	if err != nil {
		return fmt.Errorf("检查外部列失败: %w", err)
	}
	if !cols["external_id"] || !cols["external_meta"] {
		// V1 只读回退库尚未建外部列：跳过外部事实回填，保持正常显示历史本地条目
		return nil
	}
	rows, err := d.db.Query(ctx, `SELECT id, COALESCE(external_id, ''), COALESCE(external_meta, '') FROM items
WHERE external_id IS NOT NULL OR external_meta IS NOT NULL`)
	if err != nil {
		return fmt.Errorf("读取外部条目标识失败: %w", err)
	}
	for _, row := range rows.Values {
		if len(row) < 3 {
			continue
		}
		dbID, ok := row[0].(int64)
		if !ok {
			continue
		}
		target, ok := index[dbID]
		if !ok {
			continue
		}
		externalID, _ := row[1].(string)
		metaJSON, _ := row[2].(string)
		items[target].ExternalID = externalID
		items[target].MediaIndex, items[target].HasExternalVideo = model.ExternalMediaFacts(externalID, metaJSON)
		model.AttachExternalMetaFacts(&items[target], metaJSON)
	}
	return nil
}

// dbItemID 用数字主键生成条目 ID。
func dbItemID(id int64) string {
	return fmt.Sprintf("a-%d", id)
}
