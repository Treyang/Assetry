package facade

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/model"
)

func (s *Service) Search(ctx context.Context, req SearchRequest) (SearchResponse, error) {
	if strings.EqualFold(strings.TrimSpace(req.SearchMode), "hybrid") {
		if query := strings.TrimSpace(req.Query); query != "" && s.store != nil {
			if vec, modelKey, err := s.embedHybridQuery(ctx, query); err == nil && len(vec) > 0 {
				return s.searchHybrid(ctx, req, vec, modelKey)
			}
		}
	}
	return callStore(s, ctx, func(st *core.LibraryStore) (SearchResponse, error) {
		rev := st.ReadRevision()
		cacheKey := searchReqCacheKey(req)
		entry, hit := s.searchCacheEntry(rev, cacheKey)
		if !hit {
			computed, err := s.computeSearchEntry(st, req)
			if err != nil {
				return SearchResponse{}, err
			}
			entry = computed
			s.storeSearchCacheEntry(rev, cacheKey, entry)
		}
		return s.searchPage(st, rev, req, entry), nil
	})
}

// embedHybridQuery 在主线程外计算 hybrid 查询向量（短超时 2.5 秒）；失败由上层静默回落关键词。
func (s *Service) embedHybridQuery(ctx context.Context, query string) ([]float32, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	qctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	return s.store.EmbedTextForQuery(qctx, query)
}

const (
	// hybridVectorTopK 是向量路取回的语义候选上限（融合后按 RRF 排序，分页在分组层完成）。
	hybridVectorTopK = 200
)

// searchHybrid 执行关键词 + 向量 RRF 融合检索：关键词排名取缓存完整结果层，
// 向量候选先经与关键词路相同的非文本筛选（范围/类/扩展名/标签/主色）过滤，再按 FuseRRF(k=60) 融合。
func (s *Service) searchHybrid(ctx context.Context, req SearchRequest, queryVec []float32, queryModelKey string) (SearchResponse, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (SearchResponse, error) {
		rev := st.ReadRevision()
		cacheKey := searchReqCacheKey(req)
		entry, hit := s.searchCacheEntry(rev, cacheKey)
		if !hit {
			computed, err := s.computeSearchEntry(st, req)
			if err != nil {
				return SearchResponse{}, err
			}
			entry = computed
			s.storeSearchCacheEntry(rev, cacheKey, entry)
		}
		allowed, err := s.hybridAllowedItems(st, req)
		if err != nil {
			return SearchResponse{}, err
		}
		allowedByDBID := make(map[int64]model.AssetItem, len(allowed))
		for _, item := range allowed {
			if dbID := hybridDBID(item); dbID > 0 {
				allowedByDBID[dbID] = item
			}
		}
		topK := hybridVectorTopK
		if len(allowedByDBID) < topK {
			topK = len(allowedByDBID)
		}
		var vectorIDs []int64
		if snap := st.EmbeddingSnapshot(); snap != nil && topK > 0 {
			for _, hitItem := range snap.SearchSimilar(core.EmbeddingSpaceText, queryModelKey, queryVec, topK, 0) {
				if _, ok := allowedByDBID[hitItem.ItemID]; ok {
					vectorIDs = append(vectorIDs, hitItem.ItemID)
				}
			}
		}
		fused := core.FuseRRF(entry.MatchIDs, vectorIDs, core.DefaultRRFK)
		fusedItems := make([]model.AssetItem, 0, len(fused))
		for _, dbID := range fused {
			if item, ok := allowedByDBID[dbID]; ok {
				fusedItems = append(fusedItems, item)
			}
		}
		groups := model.GroupItems(fusedItems)
		return s.paginateGroups(st, rev, req, groups, entry.AvailableExts, entry.TopTags), nil
	})
}

// hybridAllowedItems 复算与关键词路同口径的非文本筛选集合（清空查询串、保留范围/类/扩展名/标签/主色/排序），
// 供向量候选过滤使用，避免语义命中越出当前范围或筛选。
func (s *Service) hybridAllowedItems(st *core.LibraryStore, req SearchRequest) ([]model.AssetItem, error) {
	query, err := buildItemQuery(req)
	if err != nil {
		return nil, err
	}
	query.Text = ""
	baseItems := filterByRelPathPrefix(st.FilterItemsView(query), req)
	return applyExtAndTagFilters(baseItems, query), nil
}

// applyExtAndTagFilters 按扩展名与标签筛选叠加过滤（facet 统计口径与关键词路共用）。
func applyExtAndTagFilters(items []model.AssetItem, query model.ItemQuery) []model.AssetItem {
	out := items
	if len(query.Exts) > 0 {
		extSet := make(map[string]bool, len(query.Exts))
		for _, e := range query.Exts {
			if norm := model.NormalizeExt(e); norm != "" {
				extSet[norm] = true
			}
		}
		filtered := make([]model.AssetItem, 0, len(out))
		for _, it := range out {
			if extSet[model.NormalizeExt(it.Ext)] {
				filtered = append(filtered, it)
			}
		}
		out = filtered
	}
	if len(query.Tags) > 0 {
		filtered := make([]model.AssetItem, 0, len(out))
		for _, it := range out {
			if itemHasAllTags(it.Tags, query.Tags) {
				filtered = append(filtered, it)
			}
		}
		out = filtered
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
		c := id[i]
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int64(c-'0')
	}
	return n
}

// searchCacheEntry 在修订一致时查两层缓存的完整结果层。
func (s *Service) searchCacheEntry(rev int64, key string) (*searchCacheEntry, bool) {
	if s.searchCache == nil || s.searchCacheRev != rev {
		return nil, false
	}
	entry, ok := s.searchCache[key]
	return entry, ok
}

func (s *Service) storeSearchCacheEntry(rev int64, key string, entry *searchCacheEntry) {
	if s.searchCacheRev != rev || s.searchCache == nil {
		s.searchCacheRev = rev
		s.searchCache = make(map[string]*searchCacheEntry, 8)
		s.searchCacheKeys = s.searchCacheKeys[:0]
	}
	if _, exists := s.searchCache[key]; !exists {
		for len(s.searchCacheKeys) >= maxSearchCacheEntries {
			oldest := s.searchCacheKeys[0]
			delete(s.searchCache, oldest)
			s.searchCacheKeys = s.searchCacheKeys[1:]
		}
		s.searchCacheKeys = append(s.searchCacheKeys, key)
	}
	s.searchCache[key] = entry
}

// searchPage 对完整分组按 offset/limit 切片构建当前页 DTO，并在同一修订下缓存页面结果。
func (s *Service) searchPage(st *core.LibraryStore, rev int64, req SearchRequest, entry *searchCacheEntry) SearchResponse {
	offset, limit := normalizePageBounds(req.Offset, req.Limit)
	pk := searchPageKey{offset: offset, limit: limit}
	if entry.Pages != nil {
		if cached, ok := entry.Pages[pk]; ok {
			return cached
		}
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

func normalizePageBounds(offset, limit int) (int, int) {
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = defaultSearchLimit
	} else if limit > maxSearchLimit {
		limit = maxSearchLimit
	}
	return offset, limit
}

// paginateGroups 对给定完整分组列表按 offset/limit 切片构建当前页 DTO（关键词与 hybrid 共用分页口径）。
func (s *Service) paginateGroups(st *core.LibraryStore, rev int64, req SearchRequest, groups []model.ItemGroup, availableExts []ExtCountDTO, topTags []TagCountDTO) SearchResponse {
	total := len(groups)
	revision := strconv.FormatInt(rev, 10)
	offset, limit := normalizePageBounds(req.Offset, req.Limit)
	if offset >= total {
		return SearchResponse{
			Groups: []ItemGroupDTO{}, Total: total,
			AvailableExts: availableExts, TopTags: topTags,
			Revision: revision, NextOffset: -1,
		}
	}
	end := offset + limit
	if end > total {
		end = total
	}
	groupDTOs := make([]ItemGroupDTO, 0, end-offset)
	for _, g := range groups[offset:end] {
		groupDTOs = append(groupDTOs, s.buildGroupDTO(st, g))
	}
	fillTextPreviewText(st, groupDTOs)
	nextOffset := -1
	if end < total {
		nextOffset = end
	}
	return SearchResponse{
		Groups: groupDTOs, Total: total,
		AvailableExts: availableExts, TopTags: topTags,
		Revision: revision, NextOffset: nextOffset,
	}
}

// computeSearchEntry 执行完整查询并产出不含分页的缓存层结果。
func (s *Service) computeSearchEntry(st *core.LibraryStore, req SearchRequest) (*searchCacheEntry, error) {
	query, err := buildItemQuery(req)
	if err != nil {
		return nil, err
	}
	baseQuery := query
	baseQuery.Exts, baseQuery.Tags = nil, nil
	// 主色筛选与排序属于基础集合（facet 统计同口径），扩展/标签 facet 在此之后叠加并保持排序。
	baseItems := filterByRelPathPrefix(st.FilterItemsView(baseQuery), req)

	ecs := core.ExtCounts(baseItems)
	extDTOs := make([]ExtCountDTO, len(ecs))
	for i, ec := range ecs {
		extDTOs[i] = ExtCountDTO{Ext: ec.Ext, Label: ec.Label, Count: ec.Count}
	}

	extItems := baseItems
	if len(query.Exts) > 0 {
		extSet := make(map[string]bool, len(query.Exts))
		for _, e := range query.Exts {
			if norm := model.NormalizeExt(e); norm != "" {
				extSet[norm] = true
			}
		}
		extItems = make([]model.AssetItem, 0, len(baseItems))
		for _, it := range baseItems {
			if extSet[model.NormalizeExt(it.Ext)] {
				extItems = append(extItems, it)
			}
		}
	}

	topTags := core.TagCounts(extItems)
	if len(topTags) > topTagLimit {
		topTags = topTags[:topTagLimit]
	}
	tagDTOs := toTagCountDTOs(topTags)

	matches := extItems
	if len(query.Tags) > 0 {
		matches = make([]model.AssetItem, 0, len(extItems))
		for _, it := range extItems {
			if itemHasAllTags(it.Tags, query.Tags) {
				matches = append(matches, it)
			}
		}
	}

	return &searchCacheEntry{
		Groups:        model.GroupItems(matches),
		AvailableExts: extDTOs,
		TopTags:       tagDTOs,
		MatchIDs:      matchDBIDs(matches),
	}, nil
}

// matchDBIDs 把命中条目列表转为库内数字 id（保持顺序），供 hybrid 的 RRF 关键词排名使用。
func matchDBIDs(items []model.AssetItem) []int64 {
	out := make([]int64, 0, len(items))
	for _, item := range items {
		if dbID := hybridDBID(item); dbID > 0 {
			out = append(out, dbID)
		}
	}
	return out
}

func toTagCountDTOs(tags []model.TagCount) []TagCountDTO {
	out := make([]TagCountDTO, len(tags))
	for i, t := range tags {
		out[i] = TagCountDTO{Tag: t.Tag, Count: t.Count}
	}
	return out
}

// searchReqCacheKey 是不含 Offset/Limit 的基础筛选键（两层缓存的完整结果层键面）。
func searchReqCacheKey(req SearchRequest) string {
	var b strings.Builder
	b.Grow(64)
	b.WriteString(req.Scope)
	b.WriteByte(0)
	b.WriteString(req.MountUID)
	b.WriteByte(0)
	b.WriteString(req.RelPath)
	b.WriteByte(0)
	b.WriteString(req.Platform)
	b.WriteByte(0)
	b.WriteString(req.Query)
	b.WriteByte(0)
	if req.ScopePinned {
		b.WriteByte('1')
	}
	b.WriteByte(0)
	if req.AssetsOnly {
		b.WriteByte('1')
	}
	b.WriteByte(0)
	b.WriteString(req.KindGroup)
	b.WriteByte(0)
	for i, v := range req.Exts {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(v)
	}
	b.WriteByte(0)
	for i, v := range req.Tags {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(v)
	}
	b.WriteByte(0)
	for i, v := range req.Colors {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(v)
	}
	b.WriteByte(0)
	b.WriteString(req.SortBy)
	return b.String()
}

func itemHasAllTags(itemTags, reqTags []string) bool {
	for _, rt := range reqTags {
		if rt != "" && !slices.Contains(itemTags, rt) {
			return false
		}
	}
	return true
}

func filterByRelPathPrefix(items []model.AssetItem, req SearchRequest) []model.AssetItem {
	relPrefix := strings.Trim(strings.TrimSpace(req.RelPath), "/")
	if relPrefix == "" || (strings.TrimSpace(req.Query) != "" && !req.ScopePinned) {
		return items
	}
	out := make([]model.AssetItem, 0, len(items))
	slashPrefix := relPrefix + "/"
	for _, it := range items {
		norm := strings.Trim(filepath.ToSlash(strings.TrimSpace(it.RelativePath)), "/")
		if norm == relPrefix || strings.HasPrefix(norm, slashPrefix) {
			out = append(out, it)
		}
	}
	return out
}

func buildItemQuery(req SearchRequest) (model.ItemQuery, error) {
	query := strings.TrimSpace(req.Query)
	scope := strings.ToLower(strings.TrimSpace(req.Scope))
	if scope == "" {
		scope = "all"
	}
	filter := model.SidebarFilter{Kind: model.FilterAll}
	untaggedOnly := false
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
	if err := validateKindGroup(kindGroup); err != nil {
		return model.ItemQuery{}, err
	}
	fullLibrary := query != "" && !req.ScopePinned && filter.Kind != model.FilterAll
	if fullLibrary {
		filter = model.SidebarFilter{Kind: model.FilterAll}
		untaggedOnly = false
	}
	exts := append([]string(nil), req.Exts...)
	if !fullLibrary && filter.Kind == model.FilterCollections {
		kindGroup, exts = model.KindGroupAll, nil
	}
	var assetTier model.AssetTier
	if req.AssetsOnly && filter.Kind != model.FilterCollections {
		assetTier = model.AssetTierAsset
	}
	// 018 M2：排序键校验（空 = newest 默认）；非法键明确报错，不静默乱序。
	sortBy := strings.TrimSpace(req.SortBy)
	switch sortBy {
	case "", "newest", "oldest", "name_asc", "name_desc", "size_desc":
	default:
		return model.ItemQuery{}, fmt.Errorf("无效的排序方式: %q（只允许 newest / oldest / name_asc / name_desc / size_desc）", req.SortBy)
	}
	// 018 M5：searchMode=hybrid 由 Search 入口先算查询向量再 RRF 融合；此处仅做模式合法性校验。
	switch mode := strings.TrimSpace(req.SearchMode); mode {
	case "", "keyword", "hybrid":
	default:
		return model.ItemQuery{}, fmt.Errorf("无效的检索模式: %q（只允许 keyword / hybrid）", req.SearchMode)
	}
	return model.ItemQuery{
		Text: query, Filter: filter, UntaggedOnly: untaggedOnly,
		AssetTier: assetTier, KindGroup: kindGroup, Exts: exts, Tags: normalizeTags(req.Tags),
		Colors: normalizeTags(req.Colors), SortBy: sortBy,
	}, nil
}

func validateKindGroup(group model.KindGroup) error {
	if group == model.KindGroupAll || slices.Contains(model.AllKindGroups(), group) {
		return nil
	}
	return fmt.Errorf("无效的大类型分组: %q", group)
}

func (s *Service) buildGroupDTO(st *core.LibraryStore, group model.ItemGroup) ItemGroupDTO {
	dto := ItemGroupDTO{
		Key: group.Key, Cover: s.buildSummary(st, group.Cover), MemberCount: len(group.Members),
		HasVideo: group.HasVideo, Tags: groupTagsOrEmpty(group), DisplayTitle: model.DisplayTitleForGroup(group),
	}
	// 019 悬停播：首个本地视频成员的媒体地址（封面本身为视频时即封面地址）。
	for _, m := range group.Members {
		if m.Kind != model.AssetKindVideo {
			continue
		}
		if itemAbsPath(st, m) != "" {
			dto.HoverVideoURL = mediaScheme + "://item/" + m.UID + "?v=" + strconv.FormatInt(st.ItemMediaVersion(m), 10)
		}
		break
	}
	if dto.HoverVideoURL == "" && group.Cover.Kind == model.AssetKindVideo {
		dto.HoverVideoURL = dto.Cover.MediaURL
	}
	return dto
}

func (s *Service) buildSummary(st *core.LibraryStore, item model.AssetItem) ItemSummaryDTO {
	absPath := itemAbsPath(st, item)
	space := item.Space
	if space == "" {
		space = model.ItemSpaceMount
	}
	dto := ItemSummaryDTO{
		ID: item.ID, UID: item.UID, Title: item.Title, Kind: string(item.Kind), Ext: item.Ext,
		SizeBytes: item.SizeBytes, PixelWidth: item.PixelWidth, PixelHeight: item.PixelHeight,
		AspectRatio: item.AspectRatio, MountUID: item.MountUID, Space: string(space),
		AssetTier: string(item.AssetTier), TierLocked: item.TierLocked, SourceURL: item.SourceURL,
		CreatedAt: formatTime(item.CreatedAt), UpdatedAt: formatTime(item.UpdatedAt),
		OCRStatus: string(item.OCR.Kind), Missing: item.FileHealth.Missing,
		BlurHash: item.BlurHash,
	}
	if len(item.DominantColors) > 0 {
		dto.DominantColors = append([]string(nil), item.DominantColors...)
	}
	// 019 富占位：笔记类用内存 Note 作正文节选（零额外查库）；文本文件正文不在内存条目里，不填充。
	if item.Kind == model.AssetKindNote {
		dto.PreviewText = truncatePreviewText(item.Note, 300)
	}
	verSuffix := "?v=" + strconv.FormatInt(st.ItemMediaVersion(item), 10)
	if absPath != "" {
		dto.MediaURL = mediaScheme + "://item/" + item.UID + verSuffix
	}
	if item.ThumbPath != "" || (item.Kind == model.AssetKindImage && absPath != "") {
		dto.ThumbURL = mediaScheme + "://thumb/" + item.UID + verSuffix
	}
	// 本地 HTML 悬停实时预览（020）：仅 .html/.htm 且文件在盘时给沙箱 web 路由地址，
	// 前端在卡片悬停时以沙箱 iframe 渲染；其余格式省略，前端回落静态缩略图。
	if absPath != "" && item.Kind == model.AssetKindWeb {
		switch strings.TrimPrefix(strings.ToLower(item.Ext), ".") {
		case "html", "htm":
			dto.HoverHTMLURL = mediaScheme + "://web/" + item.UID + verSuffix
		}
	}
	return dto
}

// fillTextPreviewText 为一组 DTO 中的 text/code 封面批量填正文节选（019 乙）；
// 无正文的封面保持原样，前端回落 QL 缩略图。只在内存 DTO 上赋值，不产生额外缓存副本。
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
	excerpts := st.TextExcerpts(ids)
	if len(excerpts) == 0 {
		return
	}
	for i := range groups {
		if ex, ok := excerpts[groups[i].Cover.ID]; ok {
			groups[i].Cover.PreviewText = truncatePreviewText(ex, 600)
		}
	}
}

// truncatePreviewText 按 rune 截断富占位节选，超限加省略号。
func truncatePreviewText(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "…"
}

// GetItem 按条目 ID 或 UID 返回检查器详情。

func (s *Service) buildGroupsForItems(st *core.LibraryStore, items []model.AssetItem) []ItemGroupDTO {
	out := make([]ItemGroupDTO, 0, len(items))
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		group, ok := st.GroupForItem(item.ID)
		if !ok || len(group.Members) == 0 {
			group = model.ItemGroup{Key: item.ID, Cover: item, Members: []model.AssetItem{item}}
		}
		if seen[group.Key] {
			continue
		}
		seen[group.Key] = true
		out = append(out, s.buildGroupDTO(st, group))
	}
	fillTextPreviewText(st, out)
	return out
}
