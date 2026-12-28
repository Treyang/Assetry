package facade

import (
	"assetry/internal/core"
	"assetry/internal/core/model"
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
	if strings.EqualFold(strings.TrimSpace(req.SearchMode), "hybrid") && s.store != nil {
		if query := strings.TrimSpace(req.Query); query != "" {
			if ctx == nil {
				ctx = context.Background()
			}
			qctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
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
	if s.searchFastCache != nil {
		clear(s.searchFastCache)
		s.searchFastKeys = s.searchFastKeys[:0]
	}
	if s.searchCache != nil {
		clear(s.searchCache)
		s.searchCacheKeys = s.searchCacheKeys[:0]
	}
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
	if s.searchCacheRev != rev {
		s.resetSearchCaches(rev)
	}
	if *m == nil {
		*m = make(map[K]*searchCacheEntry, 8)
	}
	if _, exists := (*m)[k]; !exists {
		for len(*keys) >= maxSearchCacheEntries {
			delete(*m, (*keys)[0])
			*keys = (*keys)[1:]
		}
		*keys = append(*keys, k)
	}
	(*m)[k] = entry
	return entry, nil
}
func (s *Service) getOrComputeSearchEntry(st *core.LibraryStore, rev int64, req SearchRequest) (*searchCacheEntry, error) {
	if len(req.Exts) == 0 && len(req.Tags) == 0 && len(req.Colors) == 0 {
		fk := searchFastKey{req.Scope, req.MountUID, req.RelPath, req.Platform, req.Query, req.KindGroup, req.SortBy, req.ScopePinned, req.AssetsOnly}
		return getOrPutSearchCache(s, st, rev, req, &s.searchFastCache, &s.searchFastKeys, fk)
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
		e.MatchIDs = ids
		e.matchIDsReady = true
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
		allowed := filterByTags(filterByExts(filterBaseItems(st, q, req, st.FilterItemsView(q)), q.Exts), q.Tags)
		byID := make(map[int64]model.AssetItem, len(allowed))
		for i := range allowed {
			if dbID := hybridDBID(allowed[i]); dbID > 0 {
				byID[dbID] = allowed[i]
			}
		}
		var vectorIDs []int64
		if snap, topK := st.EmbeddingSnapshot(), min(hybridVectorTopK, len(byID)); snap != nil && topK > 0 {
			for _, h := range snap.SearchSimilar(core.EmbeddingSpaceText, queryModelKey, queryVec, topK, 0) {
				if _, ok := byID[h.ItemID]; ok {
					vectorIDs = append(vectorIDs, h.ItemID)
				}
			}
		}
		fused := core.FuseRRF(entry.getMatchIDs(), vectorIDs, core.DefaultRRFK)
		fusedItems := make([]model.AssetItem, 0, len(fused))
		for _, dbID := range fused {
			if item, ok := byID[dbID]; ok {
				fusedItems = append(fusedItems, item)
			}
		}
		return s.paginateGroups(st, rev, req, model.GroupItems(fusedItems), entry.AvailableExts, entry.TopTags), nil
	})
}

// filterBaseItems 在单次扫描中合并相对路径前缀过滤与收藏夹隔离，避免重复分配整表切片。
func filterBaseItems(st *core.LibraryStore, q model.ItemQuery, req SearchRequest, items []model.AssetItem) []model.AssetItem {
	excludeColl := q.Filter.Kind != model.FilterCollections && q.Space != model.ItemSpaceCollection
	relPrefix := strings.Trim(strings.TrimSpace(req.RelPath), "/")
	filterRel := relPrefix != "" && (strings.TrimSpace(req.Query) == "" || req.ScopePinned)
	if !excludeColl && !filterRel {
		return items
	}
	slashPrefix := relPrefix + "/"
	out := make([]model.AssetItem, 0, len(items))
	for i := range items {
		it := &items[i]
		if excludeColl && st.IsCollectionBoundItem(*it) {
			continue
		}
		if filterRel {
			if norm := strings.Trim(filepath.ToSlash(strings.TrimSpace(it.RelativePath)), "/"); norm != relPrefix && !strings.HasPrefix(norm, slashPrefix) {
				continue
			}
		}
		out = append(out, *it)
	}
	return out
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
	out := make([]model.AssetItem, 0, len(items))
	for i := range items {
		if set[model.NormalizeExt(items[i].Ext)] {
			out = append(out, items[i])
		}
	}
	return out
}
func filterByTags(items []model.AssetItem, tags []string) []model.AssetItem {
	if len(tags) == 0 {
		return items
	}
	out := make([]model.AssetItem, 0, len(items))
	for i := range items {
		ok := true
		for _, rt := range tags {
			if rt != "" && !slices.Contains(items[i].Tags, rt) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, items[i])
		}
	}
	return out
}
func hybridDBID(item model.AssetItem) int64 {
	id := strings.TrimSpace(item.ID)
	if len(id) < 3 || id[0] != 'a' || id[1] != '-' {
		return 0
	}
	var n int64
	for i := 2; i < len(id); i++ {
		if id[i] < '0' || id[i] > '9' {
			return 0
		}
		n = n*10 + int64(id[i]-'0')
	}
	return n
}
func normalizePageBounds(offset, limit int) (int, int) {
	if limit <= 0 {
		limit = defaultSearchLimit
	}
	return max(0, offset), min(limit, maxSearchLimit)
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
	if entry.Pages == nil {
		entry.Pages = make(map[searchPageKey]SearchResponse, 4)
	}
	if len(entry.Pages) < 16 {
		entry.Pages[pk] = resp
	}
	return resp
}
func (s *Service) paginateGroups(st *core.LibraryStore, rev int64, req SearchRequest, groups []model.ItemGroup, availableExts []ExtCountDTO, topTags []TagCountDTO) SearchResponse {
	total, revision := len(groups), strconv.FormatInt(rev, 10)
	offset, limit := normalizePageBounds(req.Offset, req.Limit)
	if offset >= total {
		return SearchResponse{Groups: []ItemGroupDTO{}, Total: total, AvailableExts: availableExts, TopTags: topTags, Revision: revision, NextOffset: -1}
	}
	end := min(offset+limit, total)
	groupDTOs := make([]ItemGroupDTO, end-offset)
	for i := offset; i < end; i++ {
		groupDTOs[i-offset] = s.buildGroupDTO(st, groups[i])
	}
	fillTextPreviewText(st, groupDTOs)
	nextOffset := -1
	if end < total {
		nextOffset = end
	}
	return SearchResponse{Groups: groupDTOs, Total: total, AvailableExts: availableExts, TopTags: topTags, Revision: revision, NextOffset: nextOffset}
}
func (s *Service) computeSearchEntry(st *core.LibraryStore, req SearchRequest) (*searchCacheEntry, error) {
	query, err := buildItemQuery(req)
	if err != nil {
		return nil, err
	}
	baseQuery := query
	baseQuery.Exts, baseQuery.Tags = nil, nil
	baseItems := filterBaseItems(st, baseQuery, req, st.FilterItemsView(baseQuery))
	ecs := core.ExtCounts(baseItems)
	extDTOs := make([]ExtCountDTO, len(ecs))
	for i, ec := range ecs {
		extDTOs[i] = ExtCountDTO{Ext: ec.Ext, Label: ec.Label, Count: ec.Count}
	}
	extItems := filterByExts(baseItems, query.Exts)
	topTags := core.TagCounts(extItems)
	topTags = topTags[:min(len(topTags), topTagLimit)]
	matches := filterByTags(extItems, query.Tags)
	return &searchCacheEntry{Groups: model.GroupItems(matches), AvailableExts: extDTOs, TopTags: toTagCountDTOs(topTags)}, nil
}
func toTagCountDTOs(tags []model.TagCount) []TagCountDTO {
	out := make([]TagCountDTO, len(tags))
	for i, t := range tags {
		out[i] = TagCountDTO{Tag: t.Tag, Count: t.Count}
	}
	return out
}
func searchReqCacheKey(req SearchRequest) string {
	var b strings.Builder
	b.Grow(64)
	w := func(s string) { b.WriteString(s); b.WriteByte(0) }
	ws := func(vs []string) {
		for i, v := range vs {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(v)
		}
		b.WriteByte(0)
	}
	w(req.Scope)
	w(req.MountUID)
	w(req.RelPath)
	w(req.Platform)
	w(req.Query)
	w(req.KindGroup)
	w(req.SortBy)
	if req.ScopePinned {
		b.WriteByte('1')
	}
	b.WriteByte(0)
	if req.AssetsOnly {
		b.WriteByte('1')
	}
	b.WriteByte(0)
	ws(req.Exts)
	ws(req.Tags)
	ws(req.Colors)
	return b.String()
}
func buildItemQuery(req SearchRequest) (model.ItemQuery, error) {
	query, scope := strings.TrimSpace(req.Query), nonEmpty(strings.ToLower(strings.TrimSpace(req.Scope)), "all")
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
	// 收藏夹范围即使未锁定，搜索时也保持在收藏夹内，不会扩散到资产库
	fullLibrary := query != "" && !req.ScopePinned && filter.Kind != model.FilterAll && filter.Kind != model.FilterCollections
	if fullLibrary {
		filter, untaggedOnly = model.SidebarFilter{Kind: model.FilterAll}, false
	}
	exts := append([]string(nil), req.Exts...)
	if !fullLibrary && filter.Kind == model.FilterCollections {
		kindGroup, exts = model.KindGroupAll, nil
	}
	var assetTier model.AssetTier
	if req.AssetsOnly && filter.Kind != model.FilterCollections {
		assetTier = model.AssetTierAsset
	}
	sortBy := strings.TrimSpace(req.SortBy)
	switch sortBy {
	case "", "newest", "oldest", "name_asc", "name_desc", "size_desc":
	default:
		return model.ItemQuery{}, fmt.Errorf("无效的排序方式: %q（只允许 newest / oldest / name_asc / name_desc / size_desc）", req.SortBy)
	}
	switch strings.TrimSpace(req.SearchMode) {
	case "", "keyword", "hybrid":
	default:
		return model.ItemQuery{}, fmt.Errorf("无效的检索模式: %q（只允许 keyword / hybrid）", req.SearchMode)
	}
	return model.ItemQuery{Text: query, Filter: filter, UntaggedOnly: untaggedOnly, AssetTier: assetTier, KindGroup: kindGroup, Exts: exts, Tags: normalizeTags(req.Tags), Colors: normalizeTags(req.Colors), SortBy: sortBy}, nil
}
func (s *Service) buildGroupDTO(st *core.LibraryStore, group model.ItemGroup) ItemGroupDTO {
	dto := ItemGroupDTO{Key: group.Key, Cover: s.buildSummary(st, group.Cover), MemberCount: len(group.Members), HasVideo: group.HasVideo, Tags: groupTagsOrEmpty(group), DisplayTitle: model.DisplayTitleForGroup(group)}
	for i := range group.Members {
		m := &group.Members[i]
		if m.Kind == model.AssetKindVideo {
			if itemAbsPath(st, *m) != "" {
				dto.HoverVideoURL = mediaScheme + "://item/" + m.UID + "?v=" + strconv.FormatInt(st.ItemMediaVersion(*m), 10)
			}
			break
		}
	}
	if dto.HoverVideoURL == "" && group.Cover.Kind == model.AssetKindVideo {
		dto.HoverVideoURL = dto.Cover.MediaURL
	}
	return dto
}
func (s *Service) buildSummary(st *core.LibraryStore, item model.AssetItem) ItemSummaryDTO {
	absPath, space := itemAbsPath(st, item), item.Space
	if space == "" {
		space = model.ItemSpaceMount
	}
	dto := ItemSummaryDTO{ID: item.ID, UID: item.UID, Title: item.Title, Kind: string(item.Kind), Ext: item.Ext, SizeBytes: item.SizeBytes, PixelWidth: item.PixelWidth, PixelHeight: item.PixelHeight, AspectRatio: item.AspectRatio, MountUID: item.MountUID, Space: string(space), AssetTier: string(item.AssetTier), TierLocked: item.TierLocked, SourceURL: item.SourceURL, CreatedAt: formatTime(item.CreatedAt), UpdatedAt: formatTime(item.UpdatedAt), OCRStatus: string(item.OCR.Kind), Missing: item.FileHealth.Missing, BlurHash: item.BlurHash}
	if len(item.DominantColors) > 0 {
		dto.DominantColors = append([]string(nil), item.DominantColors...)
	}
	if item.Kind == model.AssetKindNote {
		dto.PreviewText = truncatePreviewText(item.Note, 300)
	} else if excerpt := nonEmpty(strings.TrimSpace(item.ExternalPostText), strings.TrimSpace(item.Note), strings.TrimSpace(item.AISummary)); excerpt != "" {
		dto.PreviewText = truncatePreviewText(excerpt, 280)
	}
	needThumb := item.ThumbPath != "" || (item.Kind == model.AssetKindImage && absPath != "")
	if absPath != "" || needThumb {
		ver := "?v=" + strconv.FormatInt(st.ItemMediaVersion(item), 10)
		if absPath != "" {
			dto.MediaURL = mediaScheme + "://item/" + item.UID + ver
			if item.Kind == model.AssetKindWeb {
				if ext := strings.TrimPrefix(strings.ToLower(item.Ext), "."); ext == "html" || ext == "htm" {
					dto.HoverHTMLURL = mediaScheme + "://web/" + item.UID + ver
				}
			}
		}
		if needThumb {
			dto.ThumbURL = mediaScheme + "://thumb/" + item.UID + ver
		}
	}
	return dto
}
func fillTextPreviewText(st *core.LibraryStore, groups []ItemGroupDTO) {
	var ids []string
	for i := range groups {
		if k := groups[i].Cover.Kind; k == string(model.AssetKindText) || k == string(model.AssetKindCode) {
			ids = append(ids, groups[i].Cover.ID)
		}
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
	if maxRunes <= 0 {
		return ""
	}
	if len(s) <= maxRunes {
		return s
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
	for i := range items {
		item := items[i]
		group, ok := st.GroupForItem(item.ID)
		if !ok || len(group.Members) == 0 {
			group = model.ItemGroup{Key: item.ID, Cover: item, Members: []model.AssetItem{item}}
		}
		if !seen[group.Key] {
			seen[group.Key] = true
			out = append(out, s.buildGroupDTO(st, group))
		}
	}
	fillTextPreviewText(st, out)
	return out
}
