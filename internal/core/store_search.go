package core

import (
	"assetry/internal/core/identity"
	"assetry/internal/core/model"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
)

const maxFilterViewCacheEntries = 64

func (s *LibraryStore) FilterItems(q model.ItemQuery) []model.AssetItem {
	return s.filterItemsInternal(q, true)
}
func (s *LibraryStore) FilterItemsView(q model.ItemQuery) []model.AssetItem {
	if s == nil {
		return nil
	}
	key := filterViewCacheKey(s.searchRevision, q)
	if s.filterViewCache != nil {
		if cached, ok := s.filterViewCache[key]; ok {
			return cached
		}
	}
	out := s.filterItemsInternal(q, false)
	if s.filterViewCache == nil {
		s.filterViewCache = make(map[string][]model.AssetItem, 8)
	} else if len(s.filterViewCache) >= maxFilterViewCacheEntries {
		clear(s.filterViewCache)
	}
	s.filterViewCache[key] = out
	return out
}
func filterViewCacheKey(rev int64, q model.ItemQuery) string {
	var b strings.Builder
	b.Grow(64)
	b.WriteString(strconv.FormatInt(rev, 10))
	for _, s := range [...]string{q.Text, q.SortBy, string(q.Space), string(q.AssetTier), string(q.KindGroup), strconv.Itoa(int(q.Filter.Kind)), string(q.Filter.AssetKind), q.Filter.Tag, q.Filter.Platform, q.Filter.MountUID} {
		b.WriteByte(0)
		b.WriteString(s)
	}
	if q.UntaggedOnly {
		b.WriteByte('1')
	}
	writeSlice := func(tag byte, vals []string) {
		if len(vals) == 0 {
			return
		}
		b.WriteByte(tag)
		for _, v := range vals {
			b.WriteString(v)
			b.WriteByte(2)
		}
	}
	writeSlice(1, q.Tags)
	writeSlice(3, q.Exts)
	writeSlice(4, q.MountUIDs)
	writeSlice(5, q.Colors)
	return b.String()
}
func (s *LibraryStore) ensureInvertedIndex() {
	if s.invIndexRev == s.searchRevision && s.tagIndex != nil && s.extIndex != nil {
		return
	}
	tagIdx, extIdx := resetMap(s.tagIndex, 32), resetMap(s.extIndex, 16)
	for i := range s.baseItems {
		item := &s.baseItems[i]
		for _, tag := range item.Tags {
			tagIdx[tag] = append(tagIdx[tag], i)
		}
		if ext := model.NormalizeExt(item.Ext); ext != "" {
			extIdx[ext] = append(extIdx[ext], i)
		}
	}
	s.tagIndex, s.extIndex, s.invIndexRev = tagIdx, extIdx, s.searchRevision
}
func (s *LibraryStore) filterItemsInternal(q model.ItemQuery, cloneResult bool) []model.AssetItem {
	source, fromBase := s.baseItems, true
	var candIdxs []int
	if keywords := strings.Fields(strings.TrimSpace(q.Text)); len(keywords) > 0 {
		if idxs, fallback, useIdxs := s.searchHitIndices(keywords); useIdxs {
			if len(idxs) == 0 {
				return []model.AssetItem{}
			}
			candIdxs, fromBase = idxs, false
		} else {
			source, fromBase = fallback, false
		}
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
	if fromBase && len(source) > 256 && (len(q.Tags) > 0 || q.Filter.Kind == model.FilterByTag || len(extSet) == 1) {
		s.ensureInvertedIndex()
		var best []int
		bestSet := false
		pickBest := func(list []int) {
			if !bestSet || len(list) < len(best) {
				best, bestSet = list, true
			}
		}
		for _, reqTag := range q.Tags {
			if reqTag != "" {
				pickBest(s.tagIndex[reqTag])
			}
		}
		if q.Filter.Kind == model.FilterByTag && q.Filter.Tag != "" {
			pickBest(s.tagIndex[q.Filter.Tag])
		}
		if len(extSet) == 1 {
			for ext := range extSet {
				pickBest(s.extIndex[ext])
			}
		}
		if bestSet {
			candIdxs = best
			if len(candIdxs) == 0 {
				return []model.AssetItem{}
			}
		}
	}
	loopLen := len(source)
	if candIdxs != nil {
		loopLen = len(candIdxs)
	}
	matchIdxs := make([]int, 0, min(loopLen, 256))
	for li := 0; li < loopLen; li++ {
		i := li
		if candIdxs != nil {
			i = candIdxs[li]
		}
		item := &source[i]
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
		if (q.AssetTier != "" && item.AssetTier != q.AssetTier) || (len(mountSet) > 0 && !mountSet[item.MountUID]) || (q.KindGroup != "" && model.KindGroupOf(item.Kind) != q.KindGroup) || (len(extSet) > 0 && !extSet[item.Ext] && !extSet[model.NormalizeExt(item.Ext)]) {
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
		if (len(q.Colors) > 0 && !ColorMatches(item.DominantColors, q.Colors)) || !s.matchesSidebarFilterPtr(item, q.Filter) {
			continue
		}
		matchIdxs = append(matchIdxs, i)
	}
	sortItemIndicesBy(source, matchIdxs, q.SortBy)
	out := make([]model.AssetItem, len(matchIdxs))
	if cloneResult {
		for k, idx := range matchIdxs {
			out[k] = cloneItem(source[idx])
		}
		s.hydrateOCRTexts(out)
	} else {
		for k, idx := range matchIdxs {
			out[k] = source[idx]
		}
	}
	return out
}
func asciiLower(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + ('a' - 'A')
	}
	return c
}
func compareFoldASCII(a, b string) int {
	for i := 0; i < min(len(a), len(b)); i++ {
		ca, cb := a[i], b[i]
		if ca >= 0x80 || cb >= 0x80 {
			return strings.Compare(strings.ToLower(a[i:]), strings.ToLower(b[i:]))
		}
		if ca, cb = asciiLower(ca), asciiLower(cb); ca != cb {
			if ca < cb {
				return -1
			}
			return 1
		}
	}
	return len(a) - len(b)
}
func sortItemIndicesBy(source []model.AssetItem, idxs []int, sortBy string) {
	if len(idxs) <= 1 {
		return
	}
	byNewest := func(i, j int) bool {
		a, b := &source[idxs[i]], &source[idxs[j]]
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.After(b.CreatedAt)
		}
		return parseDBID(a.ID) > parseDBID(b.ID)
	}
	finishOrdered := func(less func(i, j int) bool) {
		sorted, rev := true, true
		for i := 1; i < len(idxs); i++ {
			if less(i, i-1) {
				sorted = false
			} else if less(i-1, i) {
				rev = false
			}
			if !sorted && !rev {
				sort.SliceStable(idxs, less)
				return
			}
		}
		if !sorted && rev {
			slices.Reverse(idxs)
		}
	}
	switch strings.TrimSpace(sortBy) {
	case "oldest":
		finishOrdered(func(i, j int) bool {
			a, b := &source[idxs[i]], &source[idxs[j]]
			if !a.CreatedAt.Equal(b.CreatedAt) {
				return a.CreatedAt.Before(b.CreatedAt)
			}
			return parseDBID(a.ID) < parseDBID(b.ID)
		})
	case "name_asc":
		sort.SliceStable(idxs, func(i, j int) bool {
			if cmp := compareFoldASCII(source[idxs[i]].Title, source[idxs[j]].Title); cmp != 0 {
				return cmp < 0
			}
			return byNewest(i, j)
		})
	case "name_desc":
		sort.SliceStable(idxs, func(i, j int) bool {
			if cmp := compareFoldASCII(source[idxs[i]].Title, source[idxs[j]].Title); cmp != 0 {
				return cmp > 0
			}
			return byNewest(i, j)
		})
	case "size_desc":
		sort.SliceStable(idxs, func(i, j int) bool {
			if source[idxs[i]].SizeBytes != source[idxs[j]].SizeBytes {
				return source[idxs[i]].SizeBytes > source[idxs[j]].SizeBytes
			}
			return byNewest(i, j)
		})
	default:
		finishOrdered(byNewest)
	}
}
func (s *LibraryStore) searchHitIndices(keywords []string) ([]int, []model.AssetItem, bool) {
	key := strconv.FormatInt(s.searchRevision, 10) + "\x00" + strings.Join(keywords, " ")
	if idxs, ok := s.searchIdxCache[key]; ok {
		return idxs, nil, true
	}
	if items, ok := s.searchCache[key]; ok {
		return nil, items, false
	}
	idxs, items, useIdxs := s.runSearch(keywords, key)
	if useIdxs {
		if s.searchIdxCache == nil {
			s.searchIdxCache = map[string][]int{}
		}
		s.searchIdxCache[key] = idxs
		if s.searchCache == nil {
			s.searchCache = map[string][]model.AssetItem{}
		}
		s.searchCache[key] = nil
		return idxs, nil, true
	}
	if s.searchCache == nil {
		s.searchCache = map[string][]model.AssetItem{}
	}
	s.searchCache[key] = items
	return nil, items, false
}
func (s *LibraryStore) runSearch(keywords []string, cacheKey string) ([]int, []model.AssetItem, bool) {
	if s.db == nil || s.CurrentLocation == nil {
		return s.memorySearchIndices(keywords), nil, true
	}
	ctx, cancel := dbCtx()
	defer cancel()
	ds := s.newDBStore()
	hitIDs, err := ds.ftsSearchItemDBIDs(ctx, keywords)
	if err != nil {
		s.reportSearchError(err, cacheKey)
		return s.memorySearchIndices(keywords), nil, true
	}
	if len(hitIDs) == 0 {
		return nil, nil, true
	}
	s.ensureItemDBIDIndex()
	idxs, allFound := make([]int, 0, len(hitIDs)), true
	for _, dbID := range hitIDs {
		if idx, ok := s.lookupItemIdxByDBID(dbID); ok && idx >= 0 && idx < len(s.baseItems) {
			idxs = append(idxs, idx)
		} else {
			allFound = false
			break
		}
	}
	if allFound {
		return idxs, nil, true
	}
	items, err := ds.ftsSearchItems(ctx, keywords, *s.CurrentLocation)
	if err != nil {
		s.reportSearchError(err, cacheKey)
		return s.memorySearchIndices(keywords), nil, true
	}
	if factsErr := ds.attachExternalFacts(ctx, items); factsErr != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("读取外部条目标识失败：%v（本次搜索结果可能按单条展示）", factsErr))
	}
	for i := range items {
		s.decorateLoadedItem(&items[i])
	}
	return nil, items, false
}
func isAlnumByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}
func isLowerAlnum(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return len(s) > 0
}
func (s *LibraryStore) ensureMemSearchIndex() {
	if s.memSearchRev == s.searchRevision && s.memSearchWordMap != nil {
		return
	}
	wordMap, words, postings := resetMap(s.memSearchWordMap, 256), s.memSearchWords[:0], s.memSearchPostings[:0]
	var buf [64]byte
	addText := func(text string, itemIdx int) {
		for i, n := 0, len(text); i < n; {
			for i < n && !isAlnumByte(text[i]) {
				i++
			}
			start := i
			for i < n && isAlnumByte(text[i]) {
				i++
			}
			wlen := i - start
			if wlen < 2 {
				continue
			}
			key := buf[:0]
			if wlen <= len(buf) {
				key = buf[:wlen]
			} else {
				key = make([]byte, wlen)
			}
			for k := 0; k < wlen; k++ {
				key[k] = asciiLower(text[start+k])
			}
			if id, ok := wordMap[string(key)]; !ok {
				w := string(key)
				wordMap[w], words, postings = len(words), append(words, w), append(postings, []int{itemIdx})
			} else if p := postings[id]; len(p) == 0 || p[len(p)-1] != itemIdx {
				postings[id] = append(p, itemIdx)
			}
		}
	}
	for i := range s.baseItems {
		it := &s.baseItems[i]
		addText(it.Title, i)
		addText(it.Note, i)
		addText(it.SourceURL, i)
		for _, tag := range it.Tags {
			addText(tag, i)
		}
		if it.OCR.Kind == model.OCRStatusReady && it.OCR.Text != "" {
			addText(it.OCR.Text, i)
		}
	}
	s.memSearchWordMap, s.memSearchWords, s.memSearchPostings, s.memSearchRev = wordMap, words, postings, s.searchRevision
}
func mergeSortedInts(a, b []int, intersect bool) []int {
	out, i, j := make([]int, 0, pick(intersect, min(len(a), len(b)), len(a)+len(b))), 0, 0
	for i < len(a) && j < len(b) {
		if a[i] == b[j] {
			out, i, j = append(out, a[i]), i+1, j+1
		} else if a[i] < b[j] {
			if !intersect {
				out = append(out, a[i])
			}
			i++
		} else {
			if !intersect {
				out = append(out, b[j])
			}
			j++
		}
	}
	if !intersect {
		out = append(append(out, a[i:]...), b[j:]...)
	}
	return out
}
func unionSortedInts(lists [][]int) []int {
	cur := lists[0]
	for _, next := range lists[1:] {
		cur = mergeSortedInts(cur, next, false)
	}
	return cur
}
func (s *LibraryStore) memorySearchIndices(keywords []string) []int {
	tokens := make([]string, 0, len(keywords))
	for _, kw := range keywords {
		tokens = append(tokens, strings.Fields(strings.ToLower(strings.TrimSpace(kw)))...)
	}
	if len(tokens) == 0 {
		out := make([]int, len(s.baseItems))
		for i := range out {
			out[i] = i
		}
		return out
	}
	if len(s.baseItems) > 64 {
		s.ensureMemSearchIndex()
		var exactLists [][]int
		var remTokens []string
		for _, tok := range tokens {
			if len(tok) < 2 || !isLowerAlnum(tok) {
				remTokens = append(remTokens, tok)
				continue
			}
			var matched [][]int
			for wi, w := range s.memSearchWords {
				if strings.Contains(w, tok) {
					matched = append(matched, s.memSearchPostings[wi])
				}
			}
			if len(matched) == 0 {
				return []int{}
			} else if len(matched) == 1 {
				exactLists = append(exactLists, matched[0])
			} else if len(matched) <= 8 {
				exactLists = append(exactLists, unionSortedInts(matched))
			} else {
				remTokens = append(remTokens, tok)
			}
		}
		if len(exactLists) > 0 {
			sort.Slice(exactLists, func(i, j int) bool { return len(exactLists[i]) < len(exactLists[j]) })
			cands := exactLists[0]
			for _, l := range exactLists[1:] {
				if cands = mergeSortedInts(cands, l, true); len(cands) == 0 {
					return []int{}
				}
			}
			if len(remTokens) == 0 {
				return append([]int(nil), cands...)
			}
			out := make([]int, 0, min(len(cands), 256))
			for _, idx := range cands {
				if matchesTokensPtr(&s.baseItems[idx], remTokens) {
					out = append(out, idx)
				}
			}
			return out
		}
	}
	out := make([]int, 0, min(len(s.baseItems), 256))
	for i := range s.baseItems {
		if matchesTokensPtr(&s.baseItems[i], tokens) {
			out = append(out, i)
		}
	}
	return out
}
func (s *LibraryStore) reportSearchError(err error, cacheKey string) {
	marker := "error\x00" + cacheKey
	if s.searchCache == nil {
		s.searchCache = map[string][]model.AssetItem{}
	}
	if _, reported := s.searchCache[marker]; reported {
		return
	}
	s.searchCache[marker] = []model.AssetItem{}
	s.notifyMain(model.NoticeError, fmt.Sprintf("全文索引检索失败：%v（本次退回逐条匹配，结果可能更慢）", err))
}
func (s *LibraryStore) ensureStatsCache() {
	if s.statsRev == s.searchRevision && s.kindCountsCache != nil {
		return
	}
	untagged := 0
	s.kindCountsCache = resetMap(s.kindCountsCache, 12)
	for i := range s.baseItems {
		item := &s.baseItems[i]
		if item.IsUntagged() {
			untagged++
		}
		s.kindCountsCache[item.Kind]++
	}
	s.untaggedCountCache = untagged
	s.statsRev = s.searchRevision
}
func (s *LibraryStore) AllTagsWithCounts() []model.TagCount {
	if s.tagCountsRev == s.searchRevision && s.tagCountsCache != nil {
		return s.tagCountsCache
	}
	s.tagCountsCache = TagCounts(s.baseItems)
	s.tagCountsRev = s.searchRevision
	return s.tagCountsCache
}
func (s *LibraryStore) TotalCount() int { return len(s.baseItems) }
func (s *LibraryStore) UntaggedCount() int {
	s.ensureStatsCache()
	return s.untaggedCountCache
}
func (s *LibraryStore) CountForKind(k model.AssetKind) int {
	s.ensureStatsCache()
	return s.kindCountsCache[k]
}

type smallStrCounter struct {
	keys     [128]string
	vals     [128]int
	used     int
	overflow map[string]int
}

func (c *smallStrCounter) inc(s string) {
	if c.overflow != nil {
		c.overflow[s]++
		return
	}
	var h uint32
	if n := len(s); n > 0 {
		h = (uint32(n)*31 ^ uint32(s[0])*17 ^ uint32(s[n-1])*13 ^ uint32(s[n>>1])*7) & 127
	}
	for {
		if c.vals[h] > 0 && c.keys[h] == s {
			c.vals[h]++
			return
		}
		if c.vals[h] == 0 {
			if c.used >= 88 {
				c.overflow = make(map[string]int, 128)
				for j := range c.keys {
					if c.vals[j] > 0 {
						c.overflow[c.keys[j]] = c.vals[j]
					}
				}
				c.overflow[s]++
				return
			}
			c.keys[h], c.vals[h], c.used = s, 1, c.used+1
			return
		}
		h = (h + 1) & 127
	}
}
func (c *smallStrCounter) each(fn func(string, int)) {
	if c.overflow != nil {
		for k, v := range c.overflow {
			fn(k, v)
		}
		return
	}
	for j := range c.keys {
		if c.vals[j] > 0 {
			fn(c.keys[j], c.vals[j])
		}
	}
}
func (c *smallStrCounter) count() int {
	return pick(c.overflow != nil, len(c.overflow), c.used)
}
func TagCounts(items []model.AssetItem) []model.TagCount {
	var c smallStrCounter
	for i := range items {
		for _, tag := range items[i].Tags {
			c.inc(tag)
		}
	}
	out := make([]model.TagCount, 0, c.count())
	c.each(func(tag string, cnt int) { out = append(out, model.TagCount{Tag: tag, Count: cnt}) })
	sort.Slice(out, func(i, j int) bool {
		return pick(out[i].Count != out[j].Count, out[i].Count > out[j].Count, compareFoldASCII(out[i].Tag, out[j].Tag) < 0)
	})
	return out
}
func CountUntagged(items []model.AssetItem) (cnt int) {
	for i := range items {
		if items[i].IsUntagged() {
			cnt++
		}
	}
	return
}
func CountKind(items []model.AssetItem, kind model.AssetKind) (cnt int) {
	for i := range items {
		if items[i].Kind == kind {
			cnt++
		}
	}
	return
}
func containsFoldLower(s, lowerNeedle string) bool {
	nl := len(lowerNeedle)
	if nl == 0 || len(s) < nl {
		return nl == 0
	}
	for i := 0; i < nl; i++ {
		if lowerNeedle[i] >= 0x80 {
			return strings.Contains(strings.ToLower(s), lowerNeedle)
		}
	}
	first := lowerNeedle[0]
	for i := 0; i <= len(s)-nl; i++ {
		if asciiLower(s[i]) != first {
			continue
		}
		j := 1
		for j < nl && asciiLower(s[i+j]) == lowerNeedle[j] {
			j++
		}
		if j == nl {
			return true
		}
	}
	return false
}
func matchesTokensPtr(item *model.AssetItem, tokens []string) bool {
	for _, tok := range tokens {
		if containsFoldLower(item.Title, tok) || containsFoldLower(item.Note, tok) || containsFoldLower(item.SourceURL, tok) {
			continue
		}
		inTag := false
		for _, tag := range item.Tags {
			if containsFoldLower(tag, tok) {
				inTag = true
				break
			}
		}
		if inTag {
			continue
		}
		if item.OCR.Kind != model.OCRStatusReady || !containsFoldLower(item.OCR.Text, tok) {
			return false
		}
	}
	return true
}
func MatchesQuery(item model.AssetItem, query string) bool {
	tokens := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	if len(tokens) == 0 {
		return true
	}
	return matchesTokensPtr(&item, tokens)
}
func (s *LibraryStore) matchesSidebarFilterPtr(item *model.AssetItem, filter model.SidebarFilter) bool {
	switch filter.Kind {
	case model.FilterUntagged:
		return item.IsUntagged()
	case model.FilterByKind:
		return !model.IsCollectionItem(*item) && item.Kind == filter.AssetKind
	case model.FilterByTag:
		return slices.Contains(item.Tags, filter.Tag)
	case model.FilterMaterials:
		return item.Space != model.ItemSpaceCollection && (s.hubMode || !model.IsCollectionItem(*item))
	case model.FilterCollections:
		if item.Space != model.ItemSpaceCollection && (s.hubMode || !model.IsCollectionItem(*item)) {
			return false
		}
		p := strings.TrimSpace(filter.Platform)
		return p == "" || model.PlatformForItem(*item) == p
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
			sort.SliceStable(idxs, func(a, b int) bool {
				return model.LessGroupMember(items[idxs[a]], items[idxs[b]])
			})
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
