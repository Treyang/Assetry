package core

import "assetry/internal/core/model"

// GroupMemberIDs 返回与 itemID 同组的全部成员 ID（封面在前）；非分组条目返回它自己。
// 条目不存在时返回 nil。
func (s *LibraryStore) GroupMemberIDs(itemID string) []string {
	group, ok := s.GroupForItem(itemID)
	if !ok {
		return nil
	}
	ids := make([]string, 0, len(group.Members))
	for _, member := range group.Members {
		ids = append(ids, member.ID)
	}
	return ids
}

// GroupForItem 返回 itemID 所在的完整组卡；条目不存在时返回 false。
func (s *LibraryStore) GroupForItem(itemID string) (model.ItemGroup, bool) {
	if itemID == "" {
		return model.ItemGroup{}, false
	}
	for _, group := range model.GroupItems(s.Items()) {
		if group.Key == itemID {
			return group, true
		}
		for _, member := range group.Members {
			if member.ID == itemID {
				return group, true
			}
		}
	}
	return model.ItemGroup{}, false
}
