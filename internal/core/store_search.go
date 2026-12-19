package core

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"assetry/internal/core/identity"
	"assetry/internal/core/model"
)

func (s *LibraryStore) FilterItems(q model.ItemQuery) []model.AssetItem {
	return s.filterItemsInternal(q, true)
}

func (s *LibraryStore) FilterItemsView(q model.ItemQuery) []model.AssetItem {
	return s.filterItemsInternal(q, false)
}

func (s *LibraryStore) filterItemsInternal(q model.ItemQuery, cloneResult bool) []model.AssetItem {
	keywords := strings.Fields(strings.TrimSpace(q.Text))
	source := s.baseItems
	if len(keywords) > 0 {
		source = s.searchHits(keywords)
	}
	var extSet, mountSet map[string]bool
	if len(q.Exts) > 0 {
		extSet = make(map[string]bool, len(q.Exts))
		for _, e := range q.Exts {
			if norm := model.NormalizeExt(e); norm != "" {
				extSet[norm] = true
			}
		}
	}
	if len(q.MountUIDs) > 0 {
		mountSet = make(map[string]bool, len(q.MountUIDs))
		for _, u := range q.MountUIDs {
			if norm, ok := identity.ParseULID(u); ok {
				mountSet[norm] = true
			} else if trimmed := strings.TrimSpace(u); trimmed != "" {
				mountSet[trimmed] = true
			}
		}
	}
	out := make([]model.AssetItem, 0, len(source))
	for _, item := range source {
		if q.UntaggedOnly && !item.IsUntagged() {
			continue
		}
		if q.Space != "" {
			sp := item.Space
			if sp == "" {
				sp = model.ItemSpaceMount
			}
			if sp != q.Space {
				continue
			}
		}
		if (q.AssetTier != "" && item.AssetTier != q.AssetTier) ||
			(len(mountSet) > 0 && !mountSet[item.MountUID]) ||
			(q.KindGroup != "" && model.KindGroupOf(item.Kind) != q.KindGroup) ||
			(len(extSet) > 0 && !extSet[model.NormalizeExt(item.Ext)]) {
			continue
		}
		if len(q.Tags) > 0 {
			ok := true
			for _, reqTag := range q.Tags {
				if reqTag != "" && !slices.Contains(item.Tags, reqTag) {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
		}
		if len(q.Colors) > 0 && !ColorMatches(item.DominantColors, q.Colors) {
			continue
		}
		if s.matchesSidebarFilter(item, q.Filter) {
			if cloneResult {
				out = append(out, cloneItem(item))
			} else {
				out = append(out, item)
			}
		}
	}
	sortItemsBy(out, q.SortBy)
	return out
}

// sortItemsBy 按 SortBy 对过滤结果排序（018 M2）：
// newest（默认，创建时间倒序）、oldest、name_asc、name_desc、size_desc；
// 未知键回落 newest。默认顺序保持稳定（同创建时间靠后插入的条目优先），不破坏既有列表观感。
func sortItemsBy(items []model.AssetItem, sortBy string) {
	if len(items) <= 1 {
		return
	}
	byNewest := func(i, j int) bool {
		if !items[i].CreatedAt.Equal(items[j].CreatedAt) {
			return items[i].CreatedAt.After(items[j].CreatedAt)
		}
		return parseDBID(items[i].ID) > parseDBID(items[j].ID)
	}
	switch strings.TrimSpace(sortBy) {
	case "oldest":
		sort.SliceStable(items, func(i, j int) bool {
			if !items[i].CreatedAt.Equal(items[j].CreatedAt) {
				return items[i].CreatedAt.Before(items[j].CreatedAt)
			}
			return parseDBID(items[i].ID) < parseDBID(items[j].ID)
		})
	case "name_asc":
		sort.SliceStable(items, func(i, j int) bool {
			a, b := strings.ToLower(items[i].Title), strings.ToLower(items[j].Title)
			if a != b {
				return a < b
			}
			return byNewest(i, j)
		})
	case "name_desc":
		sort.SliceStable(items, func(i, j int) bool {
			a, b := strings.ToLower(items[i].Title), strings.ToLower(items[j].Title)
			if a != b {
				return a > b
			}
			return byNewest(i, j)
		})
	case "size_desc":
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].SizeBytes != items[j].SizeBytes {
				return items[i].SizeBytes > items[j].SizeBytes
			}
			return byNewest(i, j)
		})
	default: // newest 与未知键：baseItems 与 FTS 命中默认已按倒序排列，O(N) 快速检验有序则跳过 O(N log N) 排序
		ordered := true
		for i := 1; i < len(items); i++ {
			if byNewest(i, i-1) {
				ordered = false
				break
			}
		}
		if !ordered {
			sort.SliceStable(items, byNewest)
		}
	}
}

func (s *LibraryStore) searchHits(keywords []string) []model.AssetItem {
	key := fmt.Sprintf("%d\x00%s", s.searchRevision, strings.Join(keywords, " "))
	if items, ok := s.searchCache[key]; ok {
		return items
	}
	items := s.runSearch(keywords, key)
	if s.searchCache == nil {
		s.searchCache = make(map[string][]model.AssetItem)
	}
	s.searchCache[key] = items
	return items
}

func (s *LibraryStore) runSearch(keywords []string, cacheKey string) []model.AssetItem {
	if s.db == nil || s.CurrentLocation == nil {
		return s.memorySearch(keywords)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ds := s.newDBStore()
	hitIDs, err := ds.ftsSearchItemIDs(ctx, keywords)
	if err != nil {
		s.reportSearchError(err, cacheKey)
		return s.memorySearch(keywords)
	}
	if len(hitIDs) == 0 {
		return nil
	}
	s.ensureItemIndexes()
	out := make([]model.AssetItem, 0, len(hitIDs))
	allFoundInMem := true
	for _, id := range hitIDs {
		if idx := s.findItemIndex(id); idx >= 0 {
			out = append(out, s.baseItems[idx])
		} else {
			allFoundInMem = false
			break
		}
	}
	if allFoundInMem {
		return out
	}
	items, err := ds.ftsSearchItems(ctx, keywords, *s.CurrentLocation)
	if err != nil {
		s.reportSearchError(err, cacheKey)
		return s.memorySearch(keywords)
	}
	if factsErr := ds.attachExternalFacts(ctx, items); factsErr != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("读取外部条目标识失败：%v（本次搜索结果可能按单条展示）", factsErr))
	}
	for i := range items {
		s.decorateLoadedItem(&items[i])
	}
	return items
}

func (s *LibraryStore) memorySearch(keywords []string) []model.AssetItem {
	query := strings.Join(keywords, " ")
	out := make([]model.AssetItem, 0, len(s.baseItems))
	for _, item := range s.baseItems {
		if MatchesQuery(item, query) {
			out = append(out, cloneItem(item))
		}
	}
	return out
}

func (s *LibraryStore) reportSearchError(err error, cacheKey string) {
	marker := "error\x00" + cacheKey
	if s.searchCache == nil {
		s.searchCache = make(map[string][]model.AssetItem)
	}
	if _, reported := s.searchCache[marker]; reported {
		return
	}
	s.searchCache[marker] = []model.AssetItem{}
	s.notifyMain(model.NoticeError, fmt.Sprintf("全文索引检索失败：%v（本次退回逐条匹配，结果可能更慢）", err))
}

func (s *LibraryStore) AllTagsWithCounts() []model.TagCount { return TagCounts(s.baseItems) }
func (s *LibraryStore) TotalCount() int                     { return len(s.baseItems) }
func (s *LibraryStore) UntaggedCount() int                  { return CountUntagged(s.baseItems) }
func (s *LibraryStore) CountForKind(kind model.AssetKind) int {
	return CountKind(s.baseItems, kind)
}

func TagCounts(items []model.AssetItem) []model.TagCount {
	counts := make(map[string]int)
	for _, item := range items {
		for _, tag := range item.Tags {
			counts[tag]++
		}
	}
	out := make([]model.TagCount, 0, len(counts))
	for tag, cnt := range counts {
		out = append(out, model.TagCount{Tag: tag, Count: cnt})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return strings.ToLower(out[i].Tag) < strings.ToLower(out[j].Tag)
	})
	return out
}

func CountUntagged(items []model.AssetItem) int {
	cnt := 0
	for _, item := range items {
		if item.IsUntagged() {
			cnt++
		}
	}
	return cnt
}

func CountKind(items []model.AssetItem, kind model.AssetKind) int {
	cnt := 0
	for _, item := range items {
		if item.Kind == kind {
			cnt++
		}
	}
	return cnt
}

// MatchesQuery 执行多关键词 AND 检索。
func MatchesQuery(item model.AssetItem, query string) bool {
	tokens := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	if len(tokens) == 0 {
		return true
	}
	searchable := strings.ToLower(strings.Join([]string{
		item.Title, item.Note, strings.Join(item.Tags, " "), item.SourceURL, item.OCR.ExtractedText(),
	}, "\n"))
	for _, tok := range tokens {
		if !strings.Contains(searchable, tok) {
			return false
		}
	}
	return true
}

func (s *LibraryStore) matchesSidebarFilter(item model.AssetItem, filter model.SidebarFilter) bool {
	switch filter.Kind {
	case model.FilterAll:
		return true
	case model.FilterUntagged:
		return item.IsUntagged()
	case model.FilterByKind:
		return !model.IsCollectionItem(item) && item.Kind == filter.AssetKind
	case model.FilterByTag:
		return slices.Contains(item.Tags, filter.Tag)
	case model.FilterMaterials:
		return item.Space != model.ItemSpaceCollection && (s.hubMode || !model.IsCollectionItem(item))
	case model.FilterCollections:
		inColl := item.Space == model.ItemSpaceCollection || (!s.hubMode && model.IsCollectionItem(item))
		if !inColl {
			return false
		}
		platform := strings.TrimSpace(filter.Platform)
		return platform == "" || model.PlatformForItem(item) == platform
	case model.FilterAssets:
		return item.Space != model.ItemSpaceCollection && item.AssetTier == model.AssetTierAsset
	case model.FilterSources:
		return item.Space != model.ItemSpaceCollection && item.AssetTier == model.AssetTierSource
	case model.FilterByMount:
		return filter.MountUID != "" && strings.EqualFold(item.MountUID, filter.MountUID)
	default:
		return true
	}
}
