package facade

import (
	"assetry/internal/core"
	"assetry/internal/core/model"
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const hybridVectorTopK = 200

func (s *Service) Search(ctx context.Context, req SearchRequest) (SearchResponse, error) {
	if !strings.EqualFold(strings.TrimSpace(req.Scope), "collections") && (strings.TrimSpace(req.Query) != "" || req.RelatedTag != "" || len(req.Tags) > 0 || len(req.TagsAny) > 0 || len(req.TagsNot) > 0) {
		if ctx == nil {
			ctx = context.Background()
		}
		return s.discover(ctx, req)
	}
	if strings.EqualFold(strings.TrimSpace(req.SearchMode), "hybrid") && s.store != nil {
		if query := strings.TrimSpace(req.Query); query != "" {
			qctx, cancel := context.WithTimeout(pick(ctx == nil, context.Background(), ctx), 2500*time.Millisecond)
			vec, modelKey, err := s.store.EmbedTextForQuery(qctx, query)
			cancel()
			if err == nil && len(vec) > 0 {
				return s.searchHybrid(ctx, req, vec, modelKey)
			}
		}
	}
	return callStore(s, ctx, func(st *core.LibraryStore) (SearchResponse, error) {
		rev := st.ReadRevision()
		entry, err := s.getOrComputeSearchEntry(st, rev, req)
		if err != nil {
			return SearchResponse{}, err
		}
		return s.searchPage(st, rev, req, entry), nil
	})
}
func (s *Service) resetSearchCaches(rev int64) {
	s.searchCacheRev = rev
	when(s.searchFastCache != nil, func() { clear(s.searchFastCache); s.searchFastKeys = s.searchFastKeys[:0] })
	when(s.searchCache != nil, func() { clear(s.searchCache); s.searchCacheKeys = s.searchCacheKeys[:0] })
}
func putSearchCache[K comparable](s *Service, rev int64, m *map[K]*searchCacheEntry, keys *[]K, k K, entry *searchCacheEntry) {
	when(s.searchCacheRev != rev, func() { s.resetSearchCaches(rev) })
	when(*m == nil, func() { *m = make(map[K]*searchCacheEntry, 8) })
	if _, exists := (*m)[k]; !exists {
		for len(*keys) >= maxSearchCacheEntries {
			delete(*m, (*keys)[0])
			*keys = (*keys)[1:]
		}
		*keys = append(*keys, k)
	}
	(*m)[k] = entry
}
func getOrPutSearchCache[K comparable](s *Service, st *core.LibraryStore, rev int64, req SearchRequest, m *map[K]*searchCacheEntry, keys *[]K, k K) (*searchCacheEntry, error) {
	if s.searchCacheRev == rev {
		if entry, ok := (*m)[k]; ok {
			return entry, nil
		}
	}
	entry, err := s.computeSearchEntry(st, req)
	if err != nil {
		return nil, err
	}
	putSearchCache(s, rev, m, keys, k, entry)
	return entry, nil
}
func (s *Service) getOrComputeSearchEntry(st *core.LibraryStore, rev int64, req SearchRequest) (*searchCacheEntry, error) {
	if len(req.Exts) == 0 && len(req.Tags) == 0 && len(req.TagsAny) == 0 && len(req.TagsNot) == 0 && len(req.Colors) == 0 {
		return getOrPutSearchCache(s, st, rev, req, &s.searchFastCache, &s.searchFastKeys, searchFastKey{req.Scope, req.MountUID, req.RelPath, req.Platform, req.Query, req.KindGroup, req.SortBy, max(0, req.CreatedAfter), max(0, req.CreatedBefore), req.ScopePinned, req.AssetsOnly})
	}
	return getOrPutSearchCache(s, st, rev, req, &s.searchCache, &s.searchCacheKeys, searchReqCacheKey(req))
}
func (e *searchCacheEntry) getMatchIDs() []int64 {
	if !e.matchIDsReady {
		ids := make([]int64, 0, len(e.Groups))
		for i := range e.Groups {
			for j := range e.Groups[i].Members {
				if dbID := hybridDBID(e.Groups[i].Members[j]); dbID > 0 {
					ids = append(ids, dbID)
				}
			}
		}
		e.MatchIDs, e.matchIDsReady = ids, true
	}
	return e.MatchIDs
}
func (s *Service) searchHybrid(ctx context.Context, req SearchRequest, queryVec []float32, queryModelKey string) (SearchResponse, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (SearchResponse, error) {
		rev := st.ReadRevision()
		entry, err := s.getOrComputeSearchEntry(st, rev, req)
		if err != nil {
			return SearchResponse{}, err
		}
		q, err := buildItemQuery(req)
		if err != nil {
			return SearchResponse{}, err
		}
		q.Text = ""
		allowed := filterByTagRules(filterByExts(filterBaseItems(st, q, req, st.FilterItemsView(q)), q.Exts), q.Tags, req.TagsAny, req.TagsNot)
		byID := make(map[int64]model.AssetItem, len(allowed))
		for i := range allowed {
			if dbID := hybridDBID(allowed[i]); dbID > 0 {
				byID[dbID] = allowed[i]
			}
		}
		var vectorIDs []int64
		if snap, topK := st.EmbeddingSnapshot(), min(hybridVectorTopK, len(byID)); snap != nil && topK > 0 {
			allow := func(id int64) bool { _, ok := byID[id]; return ok }
			for _, h := range snap.SearchSimilarFiltered(core.EmbeddingSpaceText, queryModelKey, queryVec, topK, 0, allow) {
				vectorIDs = append(vectorIDs, h.ItemID)
			}
		}
		fused := core.FuseRRF(entry.getMatchIDs(), vectorIDs, core.DefaultRRFK)
		groups, seen := make([]model.ItemGroup, 0, len(fused)), make(map[string]bool, len(fused))
		for _, id := range fused {
			it, ok := byID[id]
			if !ok {
				continue
			}
			g, gok := st.GroupForItem(it.ID)
			when(!gok || len(g.Members) == 0, func() { g = model.ItemGroup{Key: it.ID, Cover: it, Members: []model.AssetItem{it}} })
			when(!seen[g.Key], func() { seen[g.Key] = true; groups = append(groups, g) })
		}
		return s.paginateGroups(st, rev, req, groups, entry.AvailableExts, entry.TopTags), nil
	})
}
func filterItems(items []model.AssetItem, keep func(*model.AssetItem) bool) []model.AssetItem {
	out := make([]model.AssetItem, 0, len(items))
	for i := range items {
		when(keep(&items[i]), func() { out = append(out, items[i]) })
	}
	return out
}
func baseItemMatcher(st *core.LibraryStore, q model.ItemQuery, req SearchRequest) func(*model.AssetItem) bool {
	excludeColl := q.Filter.Kind != model.FilterCollections && q.Space != model.ItemSpaceCollection
	relPrefix := strings.Trim(strings.TrimSpace(req.RelPath), "/")
	filterRel := relPrefix != "" && (strings.TrimSpace(req.Query) == "" || req.ScopePinned)
	createdAfter, createdBefore, slashPrefix := max(0, req.CreatedAfter), max(0, req.CreatedBefore), relPrefix+"/"
	return func(it *model.AssetItem) bool {
		if (createdAfter > 0 && it.CreatedAt.UnixMilli() < createdAfter) || (createdBefore > 0 && it.CreatedAt.UnixMilli() >= createdBefore) {
			return false
		}
		if st.IsScreenshotItem(*it) && (q.Filter.Kind != model.FilterByMount || q.Filter.MountUID != it.MountUID) {
			return false
		}
		if excludeColl && st.IsCollectionBoundItem(*it) {
			return false
		}
		if filterRel {
			norm := strings.Trim(filepath.ToSlash(strings.TrimSpace(it.RelativePath)), "/")
			return norm == relPrefix || strings.HasPrefix(norm, slashPrefix)
		}
		return true
	}
}
func filterBaseItems(st *core.LibraryStore, q model.ItemQuery, req SearchRequest, items []model.AssetItem) []model.AssetItem {
	return filterItems(items, baseItemMatcher(st, q, req))
}
func filterByExts(items []model.AssetItem, exts []string) []model.AssetItem {
	if len(exts) == 0 {
		return items
	}
	set := make(map[string]bool, len(exts))
	for _, e := range exts {
		if norm := model.NormalizeExt(e); norm != "" {
			set[norm] = true
		}
	}
	return filterItems(items, func(it *model.AssetItem) bool { return set[model.NormalizeExt(it.Ext)] })
}
func nonEmptyTrimmed(in []string) []string {
	var out []string
	for _, s := range in {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	return out
}
func filterByTagRules(items []model.AssetItem, tagsAll, tagsAny, tagsNot []string) []model.AssetItem {
	allClean := nonEmptyTrimmed(tagsAll)
	anyClean := nonEmptyTrimmed(tagsAny)
	notClean := nonEmptyTrimmed(tagsNot)
	if len(allClean) == 0 && len(anyClean) == 0 && len(notClean) == 0 {
		return items
	}
	return filterItems(items, func(it *model.AssetItem) bool {
		for _, rt := range allClean {
			if !slices.Contains(it.Tags, rt) {
				return false
			}
		}
		if len(anyClean) > 0 {
			hasAny := false
			for _, rt := range anyClean {
				if slices.Contains(it.Tags, rt) {
					hasAny = true
					break
				}
			}
			if !hasAny {
				return false
			}
		}
		for _, rt := range notClean {
			if slices.Contains(it.Tags, rt) {
				return false
			}
		}
		return true
	})
}
func hybridDBID(item model.AssetItem) int64 {
	id, ok := strings.CutPrefix(strings.TrimSpace(item.ID), "a-")
	if !ok || id == "" || id[0] < '0' || id[0] > '9' {
		return 0
	}
	n, err := strconv.ParseInt(id, 10, 64)
	return pick(err == nil && n > 0, n, int64(0))
}
func normalizePageBounds(offset, limit int) (int, int) {
	return max(0, offset), min(pick(limit <= 0, defaultSearchLimit, limit), maxSearchLimit)
}
func (s *Service) searchPage(st *core.LibraryStore, rev int64, req SearchRequest, entry *searchCacheEntry) SearchResponse {
	offset, limit := normalizePageBounds(req.Offset, req.Limit)
	pk := searchPageKey{offset, limit}
	if entry.hasFirstPage && entry.firstPageKey == pk {
		return entry.firstPageResp
	}
	if cached, ok := entry.Pages[pk]; ok {
		return cached
	}
	resp := s.paginateGroups(st, rev, req, entry.Groups, entry.AvailableExts, entry.TopTags)
	if !entry.hasFirstPage {
		entry.hasFirstPage, entry.firstPageKey, entry.firstPageResp = true, pk, resp
		return resp
	}
	when(entry.Pages == nil, func() { entry.Pages = make(map[searchPageKey]SearchResponse, 4) })
	when(len(entry.Pages) < 16, func() { entry.Pages[pk] = resp })
	return resp
}
func (s *Service) paginateGroups(st *core.LibraryStore, rev int64, req SearchRequest, groups []model.ItemGroup, availableExts []ExtCountDTO, topTags []TagCountDTO) SearchResponse {
	total, revision := len(groups), strconv.FormatInt(rev, 10)
	offset, limit := normalizePageBounds(req.Offset, req.Limit)
	if offset >= total {
		return SearchResponse{Groups: []ItemGroupDTO{}, Total: total, AvailableExts: availableExts, TopTags: topTags, Revision: revision, NextOffset: -1}
	}
	end := min(offset+limit, total)
	groupDTOs := mapSlice(groups[offset:end], func(g model.ItemGroup) ItemGroupDTO { return s.buildGroupDTO(st, g) })
	fillTextPreviewText(st, groupDTOs)
	return SearchResponse{Groups: groupDTOs, Total: total, AvailableExts: availableExts, TopTags: topTags, Revision: revision, NextOffset: pick(end < total, end, -1)}
}
func (s *Service) computeSearchEntry(st *core.LibraryStore, req SearchRequest) (*searchCacheEntry, error) {
	query, err := buildItemQuery(req)
	if err != nil {
		return nil, err
	}
	baseQuery := query
	baseQuery.Exts, baseQuery.Tags = nil, nil
	baseItems := filterBaseItems(st, baseQuery, req, st.FilterItemsView(baseQuery))
	extDTOs := mapSlice(core.ExtCounts(baseItems), func(ec core.ExtCount) ExtCountDTO { return ExtCountDTO{Ext: ec.Ext, Label: ec.Label, Count: ec.Count} })
	extItems := filterByExts(baseItems, query.Exts)
	topTags := core.TagCounts(extItems)
	topTags = topTags[:min(len(topTags), topTagLimit)]
	return &searchCacheEntry{Groups: model.GroupItems(filterByTagRules(extItems, query.Tags, req.TagsAny, req.TagsNot)), AvailableExts: extDTOs, TopTags: toTagCountDTOs(topTags)}, nil
}
func toTagCountDTOs(tags []model.TagCount) []TagCountDTO {
	return mapSlice(tags, func(t model.TagCount) TagCountDTO { return TagCountDTO{Tag: t.Tag, Count: t.Count} })
}
func sortedUniqueKey(in []string) string {
	if len(in) == 0 {
		return ""
	}
	cp := make([]string, 0, len(in))
	for _, s := range in {
		if t := strings.TrimSpace(s); t != "" {
			cp = append(cp, t)
		}
	}
	slices.Sort(cp)
	cp = slices.Compact(cp)
	return strings.Join(cp, ",")
}
func searchReqCacheKey(req SearchRequest) string {
	return strings.Join([]string{req.Scope, req.MountUID, req.RelPath, req.Platform, req.Query, req.KindGroup, req.SortBy, strconv.FormatInt(max(0, req.CreatedAfter), 10), strconv.FormatInt(max(0, req.CreatedBefore), 10), pick(req.ScopePinned, "1", ""), pick(req.AssetsOnly, "1", ""), strings.Join(req.Exts, ","), sortedUniqueKey(req.Tags), sortedUniqueKey(req.TagsAny), sortedUniqueKey(req.TagsNot), strings.Join(req.Colors, ",")}, "\x00")
}
func buildItemQuery(req SearchRequest) (model.ItemQuery, error) {
	query, scope := strings.TrimSpace(req.Query), cmp.Or(strings.ToLower(strings.TrimSpace(req.Scope)), "all")
	filter, untaggedOnly := model.SidebarFilter{Kind: model.FilterAll}, false
	switch scope {
	case "all":
	case "assets":
		filter.Kind = model.FilterAssets
	case "collections":
		filter = model.SidebarFilter{Kind: model.FilterCollections, Platform: strings.TrimSpace(req.Platform)}
	case "untagged":
		untaggedOnly = true
	case "mount":
		if mUID := strings.TrimSpace(req.MountUID); mUID != "" {
			filter = model.SidebarFilter{Kind: model.FilterByMount, MountUID: mUID}
		}
	default:
		return model.ItemQuery{}, fmt.Errorf("无效的检索范围: %q", req.Scope)
	}
	kindGroup := model.KindGroup(strings.TrimSpace(req.KindGroup))
	if kindGroup != model.KindGroupAll && !slices.Contains(model.AllKindGroups(), kindGroup) {
		return model.ItemQuery{}, fmt.Errorf("无效的大类型分组: %q", kindGroup)
	}
	fullLibrary := query != "" && !req.ScopePinned && filter.Kind != model.FilterAll && filter.Kind != model.FilterCollections
	when(fullLibrary, func() { filter, untaggedOnly = model.SidebarFilter{Kind: model.FilterAll}, false })
	exts := append([]string(nil), req.Exts...)
	when(!fullLibrary && filter.Kind == model.FilterCollections, func() { kindGroup, exts = model.KindGroupAll, nil })
	assetTier := pick(req.AssetsOnly && filter.Kind != model.FilterCollections, model.AssetTierAsset, model.AssetTier(""))
	sortBy := strings.TrimSpace(req.SortBy)
	if !slices.Contains([]string{"", "newest", "oldest", "name_asc", "name_desc", "size_desc"}, sortBy) {
		return model.ItemQuery{}, fmt.Errorf("无效的排序方式: %q（只允许 newest / oldest / name_asc / name_desc / size_desc）", req.SortBy)
	}
	if !slices.Contains([]string{"", "keyword", "hybrid"}, strings.TrimSpace(req.SearchMode)) {
		return model.ItemQuery{}, fmt.Errorf("无效的检索模式: %q（只允许 keyword / hybrid）", req.SearchMode)
	}
	return model.ItemQuery{Text: query, Filter: filter, UntaggedOnly: untaggedOnly, AssetTier: assetTier, KindGroup: kindGroup, Exts: exts, Tags: normalizeTags(req.Tags), Colors: normalizeTags(req.Colors), SortBy: sortBy}, nil
}
func (s *Service) buildGroupDTO(st *core.LibraryStore, group model.ItemGroup) ItemGroupDTO {
	dto := ItemGroupDTO{Key: group.Key, Cover: s.buildSummary(st, group.Cover), MemberCount: len(group.Members), HasVideo: group.HasVideo, Tags: groupTagsOrEmpty(group), DisplayTitle: model.DisplayTitleForGroup(group)}
	for i := range group.Members {
		if m := &group.Members[i]; m.Kind == model.AssetKindVideo {
			when(itemAbsPath(st, *m) != "", func() {
				dto.HoverVideoURL = mediaScheme + "://item/" + m.UID + "?v=" + strconv.FormatInt(st.ItemMediaVersion(*m), 10)
			})
			break
		}
	}
	when(dto.HoverVideoURL == "" && group.Cover.Kind == model.AssetKindVideo, func() { dto.HoverVideoURL = dto.Cover.MediaURL })
	return dto
}
func (s *Service) buildSummary(st *core.LibraryStore, item model.AssetItem) ItemSummaryDTO {
	absPath := itemAbsPath(st, item)
	dto := ItemSummaryDTO{ID: item.ID, UID: item.UID, Title: item.Title, Kind: string(item.Kind), Ext: item.Ext, SizeBytes: item.SizeBytes, PixelWidth: item.PixelWidth, PixelHeight: item.PixelHeight, AspectRatio: item.AspectRatio, MountUID: item.MountUID, Space: string(cmp.Or(item.Space, model.ItemSpaceMount)), AssetTier: string(item.AssetTier), TierLocked: item.TierLocked, SourceURL: item.SourceURL, CreatedAt: formatTime(item.CreatedAt), UpdatedAt: formatTime(item.UpdatedAt), OCRStatus: string(item.OCR.Kind), Missing: item.FileHealth.Missing, BlurHash: item.BlurHash}
	when(len(item.DominantColors) > 0, func() { dto.DominantColors = append([]string(nil), item.DominantColors...) })
	if item.Kind == model.AssetKindNote {
		dto.PreviewText = truncatePreviewText(item.Note, 300)
	} else if excerpt := cmp.Or(strings.TrimSpace(item.ExternalPostText), strings.TrimSpace(item.Note), strings.TrimSpace(item.AISummary)); excerpt != "" {
		dto.PreviewText = truncatePreviewText(excerpt, 280)
	}
	needThumb := item.ThumbPath != "" || (item.Kind == model.AssetKindImage && absPath != "")
	if absPath != "" || needThumb {
		ver := "?v=" + strconv.FormatInt(st.ItemMediaVersion(item), 10)
		if absPath != "" {
			dto.MediaURL = mediaScheme + "://item/" + item.UID + ver
			if item.Kind == model.AssetKindImage {
				dto.MotionUID = st.MotionCandidate(item)
			}
			if ext := strings.TrimPrefix(strings.ToLower(item.Ext), "."); item.Kind == model.AssetKindWeb && (ext == "html" || ext == "htm") {
				dto.HoverHTMLURL = mediaScheme + "://web/" + item.UID + ver
			}
		}
		when(needThumb, func() { dto.ThumbURL = mediaScheme + "://thumb/" + item.UID + ver })
	}
	return dto
}
func fillTextPreviewText(st *core.LibraryStore, groups []ItemGroupDTO) {
	var ids []string
	for i := range groups {
		when(groups[i].Cover.Kind == string(model.AssetKindText) || groups[i].Cover.Kind == string(model.AssetKindCode), func() { ids = append(ids, groups[i].Cover.ID) })
	}
	if len(ids) == 0 {
		return
	}
	if excerpts := st.TextExcerpts(ids); len(excerpts) > 0 {
		for i := range groups {
			if ex, ok := excerpts[groups[i].Cover.ID]; ok {
				groups[i].Cover.PreviewText = truncatePreviewText(ex, 600)
			}
		}
	}
}
func truncatePreviewText(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if maxRunes <= 0 || len(s) <= maxRunes {
		return pick(maxRunes <= 0, "", s)
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i] + "…"
		}
		count++
	}
	return s
}
func (s *Service) buildGroupsForItems(st *core.LibraryStore, items []model.AssetItem) []ItemGroupDTO {
	out, seen := make([]ItemGroupDTO, 0, len(items)), make(map[string]bool, len(items))
	for _, item := range items {
		group, ok := st.GroupForItem(item.ID)
		when(!ok || len(group.Members) == 0, func() { group = model.ItemGroup{Key: item.ID, Cover: item, Members: []model.AssetItem{item}} })
		when(!seen[group.Key], func() { seen[group.Key] = true; out = append(out, s.buildGroupDTO(st, group)) })
	}
	fillTextPreviewText(st, out)
	return out
}
