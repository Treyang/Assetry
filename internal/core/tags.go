package core

import (
	"assetry/internal/core/schema"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/egoist/mygo/plugins/sqlite"
)

// UserTagsMetaKey 记录用户主动创建、允许为空的标签名列表（JSON 数组），
// 与自动清理的孤立标签以及收藏专属标签严格隔离，不改动 SQLite V1–V7 迁移。
const UserTagsMetaKey = "user_tags_v1"

func normalizeTagName(raw string) string {
	return trim(strings.TrimPrefix(trim(raw), "#"))
}

func (s *LibraryStore) loadUserTags() ([]string, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	rows, err := s.dbQuery(`SELECT value FROM meta WHERE key = ?`, UserTagsMetaKey)
	if err != nil {
		return nil, fmt.Errorf("读取自定义标签失败: %w", err)
	}
	if len(rows.Values) == 0 || len(rows.Values[0]) == 0 {
		return nil, nil
	}
	raw := trim(rowStr(rows.Values[0], 0))
	if raw == "" {
		return nil, nil
	}
	var list []string
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return nil, fmt.Errorf("自定义标签列表 JSON 已损坏（meta[%s]）: %w", UserTagsMetaKey, err)
	}
	return dedupTagList(list), nil
}

func dedupTagList(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, raw := range in {
		clean := normalizeTagName(raw)
		if clean == "" {
			continue
		}
		key := strings.ToLower(clean)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, clean)
	}
	sort.Slice(out, func(i, j int) bool { return compareFoldASCII(out[i], out[j]) < 0 })
	return out
}

func saveUserTagsStmt(tags []string) (sqlite.Statement, error) {
	data, err := json.Marshal(dedupTagList(tags))
	if err != nil {
		return sqlite.Statement{}, fmt.Errorf("序列化自定义标签列表失败: %w", err)
	}
	return stmt(`INSERT OR REPLACE INTO meta(key, value) VALUES (?, ?)`, UserTagsMetaKey, string(data)), nil
}

// UserTags 返回用户显式创建、可保留为空的标签列表。
func (s *LibraryStore) UserTags() []string {
	tags, err := s.loadUserTags()
	if err != nil {
		return nil
	}
	return tags
}

// CreateTag 创建空标签并持久化，允许 0 条目长期留在侧栏标签列表中。
func (s *LibraryStore) CreateTag(rawName string) (created string, err error) {
	defer catchErr(&err)
	check(s.requireDBWritable("新建标签"))
	clean := normalizeTagName(rawName)
	guardf(clean == "", "标签名称不能为空")
	list, lerr := s.loadUserTags()
	check(lerr)
	for _, existing := range list {
		if strings.EqualFold(existing, clean) {
			return existing, nil
		}
	}
	list = append(list, clean)
	metaStmt, serr := saveUserTagsStmt(list)
	check(serr)
	stmts := []sqlite.Statement{
		stmt(`INSERT OR IGNORE INTO tags(name) VALUES (?)`, clean),
		metaStmt,
	}
	_, txErr := s.dbTx(stmts)
	check(txErr)
	s.invalidateSearchCache()
	return clean, nil
}

// RenameTag 把指定标签重命名为 newName，同步更新 tags 表、user_tags_v1、内存条目与 FTS5。
func (s *LibraryStore) RenameTag(oldRaw, newRaw string) (affected int, err error) {
	defer catchErr(&err)
	check(s.requireDBWritable("重命名标签"))
	oldName, newName := normalizeTagName(oldRaw), normalizeTagName(newRaw)
	guardf(oldName == "", "原标签名不能为空")
	guardf(newName == "", "新标签名不能为空")
	if oldName == newName {
		return 0, nil
	}
	ctx, cancel := dbCtx()
	defer cancel()
	list, lerr := s.loadUserTags()
	check(lerr)
	oldIdx := slices.IndexFunc(list, func(t string) bool { return strings.EqualFold(t, oldName) })
	sameFold := strings.EqualFold(oldName, newName)
	if !sameFold {
		clashRows, qErr := s.db.Query(ctx, `SELECT id FROM tags WHERE name = ? COLLATE NOCASE LIMIT 1`, newName)
		checkf(qErr, "检查目标标签重名失败")
		guardf(len(clashRows.Values) > 0, "标签「%s」已存在", newName)
		guardf(slices.ContainsFunc(list, func(t string) bool { return strings.EqualFold(t, newName) }), "标签「%s」已存在", newName)
	}
	var stmts []sqlite.Statement
	oldRows, qErr := s.db.Query(ctx, `SELECT id FROM tags WHERE name = ? COLLATE NOCASE LIMIT 1`, oldName)
	checkf(qErr, "查询原标签失败")
	if len(oldRows.Values) > 0 {
		stmts = append(stmts, stmt(`UPDATE tags SET name = ? WHERE id = ?`, newName, rowInt(oldRows.Values[0], 0)))
	} else {
		stmts = append(stmts, stmt(`INSERT OR IGNORE INTO tags(name) VALUES (?)`, newName))
	}
	if oldIdx >= 0 {
		list[oldIdx] = newName
	} else {
		list = append(list, newName)
	}
	metaStmt, serr := saveUserTagsStmt(list)
	check(serr)
	stmts = append(stmts, metaStmt)
	nowMs := s.nowFn().UnixMilli()
	ds := &dbStore{db: s.db}
	var updatedIdxs []int
	for idx := range s.baseItems {
		item := s.baseItems[idx]
		ti := slices.IndexFunc(item.Tags, func(t string) bool { return strings.EqualFold(t, oldName) })
		if ti < 0 {
			continue
		}
		updated := cloneItem(item)
		updated.Tags[ti] = newName
		updated.UpdatedAt = s.nowFn()
		dbID := itemDBID(updated)
		if dbID > 0 {
			body, _ := ds.queryStr(ctx, "读取正文", `SELECT body FROM items WHERE id = ?`, dbID)
			ftsItem := updated
			if ftsItem.OCR.Text == "" {
				if ocrTxt, oErr := ds.queryStr(ctx, "读取 OCR", `SELECT text FROM ocr_text WHERE item_id = ?`, dbID); oErr == nil {
					ftsItem.OCR.Text = ocrTxt
				}
			}
			stmts = append(stmts, stmt(`UPDATE items SET updated_at = ? WHERE id = ?`, nowMs, dbID))
			stmts = appendFTSReplace(stmts, dbID, schema.BuildItemFTSBody(ftsItem, body))
		}
		updatedIdxs = append(updatedIdxs, idx)
	}
	_, txErr := s.db.Transaction(ctx, stmts)
	check(txErr)
	for _, idx := range updatedIdxs {
		ti := slices.IndexFunc(s.baseItems[idx].Tags, func(t string) bool { return strings.EqualFold(t, oldName) })
		if ti >= 0 {
			tags := slices.Clone(s.baseItems[idx].Tags)
			tags[ti] = newName
			s.baseItems[idx].Tags = tags
			s.baseItems[idx].UpdatedAt = s.nowFn()
			s.bumpItemRevision(s.baseItems[idx].ID)
			affected++
		}
	}
	s.invalidateSearchCache()
	return affected, nil
}

// DeleteTag 删除标签定义并从所有条目上移除该标签，绝不删除任何图片或文件。
func (s *LibraryStore) DeleteTag(rawName string) (affected int, err error) {
	defer catchErr(&err)
	check(s.requireDBWritable("删除标签"))
	clean := normalizeTagName(rawName)
	guardf(clean == "", "标签名称不能为空")
	ctx, cancel := dbCtx()
	defer cancel()
	list, lerr := s.loadUserTags()
	check(lerr)
	nextList := make([]string, 0, len(list))
	for _, t := range list {
		if !strings.EqualFold(t, clean) {
			nextList = append(nextList, t)
		}
	}
	metaStmt, serr := saveUserTagsStmt(nextList)
	check(serr)
	stmts := []sqlite.Statement{
		stmt(`DELETE FROM item_tags WHERE tag_id IN (SELECT id FROM tags WHERE name = ? COLLATE NOCASE)`, clean),
		stmt(`DELETE FROM tags WHERE name = ? COLLATE NOCASE`, clean),
		metaStmt,
	}
	nowMs := s.nowFn().UnixMilli()
	ds := &dbStore{db: s.db}
	var updatedIdxs []int
	for idx := range s.baseItems {
		item := s.baseItems[idx]
		if !slices.ContainsFunc(item.Tags, func(t string) bool { return strings.EqualFold(t, clean) }) {
			continue
		}
		updated := cloneItem(item)
		updated.Tags = slices.DeleteFunc(slices.Clone(updated.Tags), func(t string) bool { return strings.EqualFold(t, clean) })
		dbID := itemDBID(updated)
		if dbID > 0 {
			body, _ := ds.queryStr(ctx, "读取正文", `SELECT body FROM items WHERE id = ?`, dbID)
			ftsItem := updated
			if ftsItem.OCR.Text == "" {
				if ocrTxt, oErr := ds.queryStr(ctx, "读取 OCR", `SELECT text FROM ocr_text WHERE item_id = ?`, dbID); oErr == nil {
					ftsItem.OCR.Text = ocrTxt
				}
			}
			stmts = append(stmts, stmt(`UPDATE items SET updated_at = ? WHERE id = ?`, nowMs, dbID))
			stmts = appendFTSReplace(stmts, dbID, schema.BuildItemFTSBody(ftsItem, body))
		}
		updatedIdxs = append(updatedIdxs, idx)
	}
	_, txErr := s.db.Transaction(ctx, stmts)
	check(txErr)
	for _, idx := range updatedIdxs {
		tags := slices.DeleteFunc(slices.Clone(s.baseItems[idx].Tags), func(t string) bool { return strings.EqualFold(t, clean) })
		if len(tags) == 0 {
			tags = nil
		}
		s.baseItems[idx].Tags = tags
		s.baseItems[idx].UpdatedAt = s.nowFn()
		s.bumpItemRevision(s.baseItems[idx].ID)
		affected++
	}
	s.invalidateSearchCache()
	return affected, nil
}
