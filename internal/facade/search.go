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
func (s *Service) getOrComputeSearchEntry(st *core.LibraryStore, rev int64, req SearchRequest) (*searchCacheEntry, error) {
	key := searchReqCacheKey(req)
	if s.searchCache != nil && s.searchCacheRev == rev {
		if entry, ok := s.searchCache[key]; ok {
			return entry, nil
		}
	}
	entry, err := s.computeSearchEntry(st, req)
	if err != nil {
		return nil, err
	}
	if s.searchCacheRev != rev || s.searchCache == nil {
		s.searchCacheRev, s.searchCache, s.searchCacheKeys = rev, make(map[string]*searchCacheEntry, 8), s.searchCacheKeys[:0]
	}
	if _, exists := s.searchCache[key]; !exists {
		for len(s.searchCacheKeys) >= maxSearchCacheEntries {
			delete(s.searchCache, s.searchCacheKeys[0])
			s.searchCacheKeys = s.searchCacheKeys[1:]
		}
		s.searchCacheKeys = append(s.searchCacheKeys, key)
	}
	s.searchCache[key] = entry
	return entry, nil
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
		allowed := excludeCollectionsOutsideScope(st, q, filterByTags(filterByExts(filterByRelPathPrefix(st.FilterItemsView(q), req), q.Exts), q.Tags))
		byID := make(map[int64]model.AssetItem, len(allowed))
		for _, item := range allowed {
			if dbID := hybridDBID(item); dbID > 0 {
				byID[dbID] = item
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
		fused := core.FuseRRF(entry.MatchIDs, vectorIDs, core.DefaultRRFK)
		fusedItems := make([]model.AssetItem, 0, len(fused))
		for _, dbID := range fused {
			if item, ok := byID[dbID]; ok {
				fusedItems = append(fusedItems, item)
			}
		}
		return s.paginateGroups(st, rev, req, model.GroupItems(fusedItems), entry.AvailableExts, entry.TopTags), nil
	})
}

// excludeCollectionsOutsideScope 在收藏夹范围之外剔除收藏帖子及其绑定的图片/视频，保证资产库与收藏夹互不混入。
func excludeCollectionsOutsideScope(st *core.LibraryStore, q model.ItemQuery, items []model.AssetItem) []model.AssetItem {
	if q.Filter.Kind == model.FilterCollections || q.Space == model.ItemSpaceCollection {
		return items
	}
	out := make([]model.AssetItem, 0, len(items))
	for _, it := range items {
		if !st.IsCollectionBoundItem(it) {
			out = append(out, it)
		}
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
	for _, it := range items {
		if set[model.NormalizeExt(it.Ext)] {
			out = append(out, it)
		}
	}
	return out
}
func filterByTags(items []model.AssetItem, tags []string) []model.AssetItem {
	if len(tags) == 0 {
		return items
	}
	out := make([]model.AssetItem, 0, len(items))
	for _, it := range items {
		ok := true
		for _, rt := range tags {
			if rt != "" && !slices.Contains(it.Tags, rt) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, it)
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
	if cached, ok := entry.Pages[pk]; ok {
		return cached
	}
	resp := s.paginateGroups(st, rev, req, entry.Groups, entry.AvailableExts, entry.TopTags)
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
	for i, g := range groups[offset:end] {
		groupDTOs[i] = s.buildGroupDTO(st, g)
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
	baseItems := excludeCollectionsOutsideScope(st, baseQuery, filterByRelPathPrefix(st.FilterItemsView(baseQuery), req))
	ecs := core.ExtCounts(baseItems)
	extDTOs := make([]ExtCountDTO, len(ecs))
	for i, ec := range ecs {
		extDTOs[i] = ExtCountDTO{Ext: ec.Ext, Label: ec.Label, Count: ec.Count}
	}
	extItems := filterByExts(baseItems, query.Exts)
	topTags := core.TagCounts(extItems)
	topTags = topTags[:min(len(topTags), topTagLimit)]
	matches := filterByTags(extItems, query.Tags)
	matchIDs := make([]int64, 0, len(matches))
	for _, it := range matches {
		if dbID := hybridDBID(it); dbID > 0 {
			matchIDs = append(matchIDs, dbID)
		}
	}
	return &searchCacheEntry{Groups: model.GroupItems(matches), AvailableExts: extDTOs, TopTags: toTagCountDTOs(topTags), MatchIDs: matchIDs}, nil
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
	ws := func(vs []string) {
		for i, v := range vs {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(v)
		}
		b.WriteByte(0)
	}
	for _, s := range []string{req.Scope, req.MountUID, req.RelPath, req.Platform, req.Query, req.KindGroup, req.SortBy} {
		b.WriteString(s)
		b.WriteByte(0)
	}
	for _, f := range []bool{req.ScopePinned, req.AssetsOnly} {
		if f {
			b.WriteByte('1')
		}
		b.WriteByte(0)
	}
	ws(req.Exts)
	ws(req.Tags)
	ws(req.Colors)
	return b.String()
}
func filterByRelPathPrefix(items []model.AssetItem, req SearchRequest) []model.AssetItem {
	relPrefix := strings.Trim(strings.TrimSpace(req.RelPath), "/")
	if relPrefix == "" || (strings.TrimSpace(req.Query) != "" && !req.ScopePinned) {
		return items
	}
	out, slashPrefix := make([]model.AssetItem, 0, len(items)), relPrefix+"/"
	for _, it := range items {
		if norm := strings.Trim(filepath.ToSlash(strings.TrimSpace(it.RelativePath)), "/"); norm == relPrefix || strings.HasPrefix(norm, slashPrefix) {
			out = append(out, it)
		}
	}
	return out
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
	for _, m := range group.Members {
		if m.Kind == model.AssetKindVideo {
			if itemAbsPath(st, m) != "" {
				dto.HoverVideoURL = mediaScheme + "://item/" + m.UID + "?v=" + strconv.FormatInt(st.ItemMediaVersion(m), 10)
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
	ver := "?v=" + strconv.FormatInt(st.ItemMediaVersion(item), 10)
	if absPath != "" {
		dto.MediaURL = mediaScheme + "://item/" + item.UID + ver
	}
	if item.ThumbPath != "" || (item.Kind == model.AssetKindImage && absPath != "") {
		dto.ThumbURL = mediaScheme + "://thumb/" + item.UID + ver
	}
	if absPath != "" && item.Kind == model.AssetKindWeb {
		if ext := strings.TrimPrefix(strings.ToLower(item.Ext), "."); ext == "html" || ext == "htm" {
			dto.HoverHTMLURL = mediaScheme + "://web/" + item.UID + ver
		}
	}
	return dto
}
func fillTextPreviewText(st *core.LibraryStore, groups []ItemGroupDTO) {
	var ids []string
	for _, g := range groups {
		if g.Cover.Kind == string(model.AssetKindText) || g.Cover.Kind == string(model.AssetKindCode) {
			ids = append(ids, g.Cover.ID)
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
	if runes := []rune(s); len(runes) > maxRunes {
		return string(runes[:maxRunes]) + "…"
	}
	return s
}
func (s *Service) buildGroupsForItems(st *core.LibraryStore, items []model.AssetItem) []ItemGroupDTO {
	out, seen := make([]ItemGroupDTO, 0, len(items)), make(map[string]bool, len(items))
	for _, item := range items {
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
