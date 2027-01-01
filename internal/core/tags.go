package core

import (
	"assetry/internal/core/model"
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
	cat := must(s.TagCatalog())
	guardf(!strings.EqualFold(clean, cat.Resolve(clean)), "这个名称已用作标签别名")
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

// 标签词表只保存使用者的选择，图片分类与检索候选永不写入词表。
type TagCatalog struct {
	Aliases  map[string][]string        `json:"aliases"`
	Archived map[string]bool            `json:"archived"`
	Rejected map[string]map[string]bool `json:"-"`
	Undo     string                     `json:"undo,omitempty"`
}
type tagState struct {
	TagCatalog
	Exclusions map[string]map[string]bool
	Removed    *removedTag
}
type removedTag struct {
	Name     string
	Aliases  []string
	Archived bool
	Rejected map[string]bool
	UIDs     map[string]bool
}

const tagStateKey = "personal_tags_v1"

func (s *LibraryStore) tagState() (state tagState, err error) {
	defer catchErr(&err)
	if s.db != nil {
		rows := must(s.dbQuery("SELECT value FROM meta WHERE key=?", tagStateKey))
		if len(rows.Values) > 0 {
			checkf(json.Unmarshal([]byte(rowStr(rows.Values[0], 0)), &state), "读取个人标签失败")
		}
	}
	state.Aliases = nonNilMap(state.Aliases)
	state.Archived = nonNilMap(state.Archived)
	state.Exclusions = nonNilMap(state.Exclusions)
	state.Rejected = state.Exclusions
	return state, nil
}
func (s *LibraryStore) TagCatalog() (TagCatalog, error) {
	c, err := s.tagState()
	return c.TagCatalog, err
}
func (c TagCatalog) Resolve(name string) string {
	for key, aliases := range c.Aliases {
		if strings.EqualFold(key, name) || hasTagFold(aliases, name) {
			return key
		}
	}
	return name
}
func (s *LibraryStore) personalItem(item model.AssetItem) bool {
	return !s.IsScreenshotItem(item) && !s.IsCollectionBoundItem(item)
}
func (c TagCatalog) resolveAll(names []string) []string {
	out := slices.Clone(names)
	for i, name := range out {
		out[i] = c.Resolve(normalizeTagName(name))
	}
	return dedupTagList(out)
}
func (s *LibraryStore) RenameTag(oldRaw, newRaw string) (int, error) {
	return s.editTag("rename", oldRaw, newRaw, false)
}
func (s *LibraryStore) DeleteTag(raw string) (int, error) { return s.editTag("delete", raw, "", false) }

// EditTag 在一次事务中变更可见主库关联、全文索引和词表，撤回只追加仍存在的关联。
func (s *LibraryStore) EditTag(action, raw, value string) (int, error) {
	return s.editTag(action, raw, value, true)
}
func (s *LibraryStore) editTag(action, raw, value string, libraryOnly bool) (affected int, err error) {
	defer catchErr(&err)
	check(s.requireDBWritable("管理标签"))
	state := must(s.tagState())
	list := must(s.loadUserTags())
	names := slices.Clone(list)
	for _, it := range s.baseItems {
		if len(it.Tags) > 0 && (!libraryOnly || !s.IsScreenshotItem(it) && !s.IsCollectionBoundItem(it)) {
			names = append(names, it.Tags...)
		}
	}
	names = dedupTagList(names)
	name := normalizeTagName(raw)
	target := normalizeTagName(value)
	idx := slices.IndexFunc(names, func(t string) bool { return strings.EqualFold(name, t) })
	if action != "undo" {
		guardf(idx < 0, "标签已不存在")
		name = names[idx]
	}
	free := func(v string) bool { return v != "" && !hasTagFold(names, v) && state.Resolve(v) == v }
	drop := func() {
		delete(state.Aliases, name)
		delete(state.Archived, name)
		delete(state.Exclusions, name)
		list = slices.DeleteFunc(list, func(t string) bool { return strings.EqualFold(t, name) })
	}
	restore := state.Removed
	switch action {
	case "aliases":
		aliases := dedupTagList(strings.FieldsFunc(value, func(r rune) bool { return strings.ContainsRune(",，、\n", r) }))
		for _, a := range aliases {
			guardf(hasTagFold(names, a) || (!free(a) && state.Resolve(a) != name), "「%s」已被占用", a)
		}
		state.Aliases[name] = aliases
	case "archive":
		state.Archived[name] = true
	case "restore":
		delete(state.Archived, name)
	case "reject":
		it, ok := s.ItemByID(value)
		guardf(!ok || it.UID == "" || s.IsCollectionBoundItem(it) || s.IsScreenshotItem(it) || hasTagFold(it.Tags, name), "无效的候选素材")
		state.Exclusions[name] = nonNilMap(state.Exclusions[name])
		state.Exclusions[name][it.UID] = true
	case "delete":
		state.Removed = &removedTag{name, state.Aliases[name], state.Archived[name], state.Exclusions[name], map[string]bool{}}
		state.Undo = name
		drop()
	case "undo":
		guardf(restore == nil, "没有可撤回的标签")
		name = restore.Name
		guardf(!free(name), "原标签名称已被占用")
		for _, a := range restore.Aliases {
			guardf(!free(a), "原别名「%s」已被占用", a)
		}
		state.Aliases[name], state.Archived[name], state.Exclusions[name] = restore.Aliases, restore.Archived, restore.Rejected
		state.Removed = nil
		state.Undo = ""
		list = append(list, name)
	case "rename", "merge":
		if action == "merge" {
			j := slices.IndexFunc(names, func(t string) bool { return strings.EqualFold(t, target) })
			guardf(j < 0 || j == idx, "请选择其他已有标签")
			target = names[j]
		} else {
			guardf(target == "" || !free(target) && !strings.EqualFold(target, name), "标签「%s」已存在", target)
			if target == name {
				return 0, nil
			}
		}
		aliases := slices.Clone(state.Aliases[name])
		if !strings.EqualFold(target, name) {
			aliases = append(aliases, name)
		}
		state.Aliases[target] = dedupTagList(append(state.Aliases[target], aliases...))
		if action == "rename" {
			state.Archived[target] = state.Archived[name]
		}
		state.Exclusions[target] = nonNilMap(state.Exclusions[target])
		for uid := range state.Exclusions[name] {
			state.Exclusions[target][uid] = true
		}
		drop()
		list = append(list, target)
	default:
		return 0, fmt.Errorf("不支持的标签操作")
	}
	if action == "aliases" || action == "archive" {
		list = append(list, name)
	}
	ctx, cancel := dbCtx()
	defer cancel()
	ds := &dbStore{db: s.db}
	stmts := []sqlite.Statement{must(saveUserTagsStmt(list))}
	changes := map[int][]string{}
	pending := map[*deletedSnapshot]model.AssetItem{}
	if action == "rename" || action == "merge" || action == "delete" || action == "undo" {
		edit := func(item model.AssetItem) (model.AssetItem, bool) {
			if libraryOnly && (s.IsScreenshotItem(item) || s.IsCollectionBoundItem(item)) {
				return item, false
			}
			if action == "undo" {
				if !restore.UIDs[item.UID] || hasTagFold(item.Tags, name) {
					return item, false
				}
				item.Tags = append(slices.Clone(item.Tags), name)
			} else {
				if !hasTagFold(item.Tags, name) {
					return item, false
				}
				item.Tags = slices.DeleteFunc(slices.Clone(item.Tags), func(t string) bool { return strings.EqualFold(t, name) })
				if action == "delete" {
					guardf(item.UID == "", "条目缺少可恢复标识")
					state.Removed.UIDs[item.UID] = true
				} else if !hasTagFold(item.Tags, target) {
					item.Tags = append(item.Tags, target)
				}
			}
			return item, true
		}
		// 撤回素材使用删除时快照。同步它的关联，但保留软删除状态并等恢复时再重建全文索引。
		for _, entry := range s.deleteUndoStack {
			for _, snap := range entry.items {
				if snap == nil {
					continue
				}
				if item, ok := edit(snap.item); ok {
					stmts = append(stmts, stmt("DELETE FROM item_tags WHERE item_id=?", itemDBID(item)))
					pending[snap] = item
				}
			}
		}
		for i, original := range s.baseItems {
			item, ok := edit(original)
			if !ok {
				continue
			}
			check(s.checkItemMetadataWritable(item))
			id := itemDBID(item)
			body := must(ds.queryStr(ctx, "读取正文", "SELECT body FROM items WHERE id=?", id))
			if item.OCR.Kind == model.OCRStatusReady && item.OCR.Text == "" {
				item.OCR.Text = must(ds.queryStr(ctx, "读取识别文字", "SELECT text FROM ocr_text WHERE item_id=?", id))
			}
			stmts = append(stmts, stmt("DELETE FROM item_tags WHERE item_id=?", id), stmt("UPDATE items SET updated_at=? WHERE id=?", s.nowFn().UnixMilli(), id))
			changes[i] = item.Tags
			stmts = appendFTSReplace(stmts, id, schema.BuildItemFTSBody(item, body))
		}
		stmts = append(stmts, stmt("DELETE FROM tags WHERE name=? AND NOT EXISTS (SELECT 1 FROM item_tags WHERE tag_id=tags.id)", name))
		for _, item := range pending {
			stmts = itemTagIDs(stmts, item)
		}
		for i, tags := range changes {
			it := s.baseItems[i]
			it.Tags = tags
			stmts = itemTagIDs(stmts, it)
		}
	}
	data := must(json.Marshal(state))
	stmts = append(stmts, stmt("INSERT OR REPLACE INTO meta(key,value) VALUES (?,?)", tagStateKey, string(data)))
	_, txErr := s.dbTx(stmts)
	check(txErr)
	for snap, item := range pending {
		snap.item = item
	}
	for i, tags := range changes {
		s.baseItems[i].Tags = tags
		s.baseItems[i].UpdatedAt = s.nowFn()
		s.bumpItemRevision(s.baseItems[i].ID)
	}
	s.invalidateSearchCache()
	return len(changes), nil
}
