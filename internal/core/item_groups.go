package core

import (
	"sort"

	"assetry/internal/core/model"
)

// ensureGroupIndex 按当前 searchRevision 惰性重建组卡索引一次：
// 直接遍历零拷贝 ReadItemsView()，组顺序与组内排序与 model.GroupItems 完全同源。
// 所有会改写分组字段的写路径都经 invalidateSearchCache() 推进修订使本缓存失效。
func (s *LibraryStore) ensureGroupIndex() {
	if s == nil {
		return
	}
	if s.groupIndexRev == s.searchRevision && s.groupKeyByID != nil && s.groupMembersIdx != nil && s.groupIndexByKey != nil {
		return
	}
	items := s.ReadItemsView()
	keyByID := make(map[string]string, len(items))
	membersByKey := make(map[string][]int, len(items))
	order := make([]string, 0, len(items))
	for idx := range items {
		item := items[idx]
		key := model.GroupKeyForItem(item)
		if key == "" {
			key = item.ID
		}
		if item.ID != "" {
			keyByID[item.ID] = key
		}
		if _, seen := membersByKey[key]; !seen {
			order = append(order, key)
		}
		membersByKey[key] = append(membersByKey[key], idx)
	}

	groups := make([]model.ItemGroup, 0, len(order))
	indexByKey := make(map[string]int, len(order))
	for _, key := range order {
		idxs := membersByKey[key]
		sort.SliceStable(idxs, func(a, b int) bool {
			return model.LessGroupMember(items[idxs[a]], items[idxs[b]])
		})
		members := make([]model.AssetItem, len(idxs))
		for i, itemIdx := range idxs {
			members[i] = items[itemIdx]
		}
		group := model.ItemGroup{Key: key, Members: members}
		model.FinishGroup(&group)
		indexByKey[key] = len(groups)
		groups = append(groups, group)
	}

	s.groupKeyByID = keyByID
	s.groupMembersIdx = membersByKey
	s.groupIndexByKey = indexByKey
	s.groupedCache = groups
	s.groupIndexRev = s.searchRevision
}

// ReadGroupsView 返回与 model.GroupItems(ReadItemsView()) 逐条一致的完整组卡视图。
// 返回的切片为缓存本体，调用方只得读取不得修改（单主线程契约）。
func (s *LibraryStore) ReadGroupsView() []model.ItemGroup {
	if s == nil {
		return nil
	}
	s.ensureGroupIndex()
	return s.groupedCache
}

// GroupMemberIDs 返回与 itemID 同组的全部成员 ID（封面在前）；非分组条目返回它自己。
// 条目不存在时返回 nil。复杂度 O(k)，k 为单组成员数。
func (s *LibraryStore) GroupMemberIDs(itemID string) []string {
	if s == nil || itemID == "" {
		return nil
	}
	s.ensureGroupIndex()
	key, ok := s.groupKeyByID[itemID]
	if !ok {
		return nil
	}
	idxs := s.groupMembersIdx[key]
	ids := make([]string, 0, len(idxs))
	for _, idx := range idxs {
		if idx >= 0 && idx < len(s.baseItems) {
			ids = append(ids, s.baseItems[idx].ID)
		}
	}
	return ids
}

// GroupForItem 返回 itemID 所在的完整组卡；条目不存在时返回 false。复杂度 O(1)。
func (s *LibraryStore) GroupForItem(itemID string) (model.ItemGroup, bool) {
	if s == nil || itemID == "" {
		return model.ItemGroup{}, false
	}
	s.ensureGroupIndex()
	key, ok := s.groupKeyByID[itemID]
	if !ok {
		return model.ItemGroup{}, false
	}
	gi, ok := s.groupIndexByKey[key]
	if !ok || gi < 0 || gi >= len(s.groupedCache) {
		return model.ItemGroup{}, false
	}
	return s.groupedCache[gi], true
}
