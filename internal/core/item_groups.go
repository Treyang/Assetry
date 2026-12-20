package core

import (
	"sort"

	"assetry/internal/core/model"
)

func (s *LibraryStore) ensureGroupIndex() {
	if s == nil || (s.groupIndexRev == s.searchRevision && s.groupKeyByID != nil && s.groupMembersIdx != nil && s.groupIndexByKey != nil) {
		return
	}
	items := s.ReadItemsView()
	keyByID, membersByKey, order := make(map[string]string, len(items)), make(map[string][]int, len(items)), make([]string, 0, len(items))
	for idx, item := range items {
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
	groups, indexByKey := make([]model.ItemGroup, len(order)), make(map[string]int, len(order))
	for i, key := range order {
		idxs := membersByKey[key]
		if len(idxs) > 1 {
			sort.SliceStable(idxs, func(a, b int) bool { return model.LessGroupMember(items[idxs[a]], items[idxs[b]]) })
		}
		members := make([]model.AssetItem, len(idxs))
		for j, itemIdx := range idxs {
			members[j] = items[itemIdx]
		}
		groups[i] = model.ItemGroup{Key: key, Members: members}
		model.FinishGroup(&groups[i])
		indexByKey[key] = i
	}
	s.groupKeyByID, s.groupMembersIdx, s.groupIndexByKey, s.groupedCache, s.groupIndexRev = keyByID, membersByKey, indexByKey, groups, s.searchRevision
}

func (s *LibraryStore) ReadGroupsView() []model.ItemGroup {
	if s == nil {
		return nil
	}
	s.ensureGroupIndex()
	return s.groupedCache
}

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
