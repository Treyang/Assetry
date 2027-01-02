package facade

import (
	"assetry/internal/core"
	"assetry/internal/core/model"
	"context"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type discovery struct {
	text    string
	tags    []string
	literal bool
	filters []func(model.AssetItem) bool
}

func (p discovery) matches(it model.AssetItem) bool {
	for _, f := range p.filters {
		if !f(it) {
			return false
		}
	}
	return true
}

var (
	dimensionPattern = regexp.MustCompile(`^([1-9][0-9]{0,5})([:x×*])([1-9][0-9]{0,5})$`)
	rangePattern     = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)(kb|mb|gb|秒|分钟)(以上|以内|以下)$`)
	attributePattern = regexp.MustCompile(`今天|昨天|本周|上周|上个月|上月|本月|去年|今年|竖版|竖屏|竖图|横版|横屏|横图|长图|方形|正方形|[红橙黄绿青蓝紫粉黑白灰]色|图片|视频|音频|文档`)
	rangeUnitScale   = map[string]float64{"kb": 1024, "mb": 1 << 20, "gb": 1 << 30, "秒": 1, "分钟": 60}
	attrKindMap      = map[string]model.AssetKind{"图片": model.AssetKindImage, "视频": model.AssetKindVideo, "音频": model.AssetKindAudio, "文档": model.AssetKindDoc}
	resSizeMap       = map[string]int{"4k": 2160, "1080p": 1080, "720p": 720}
)

func parseDiscovery(raw string, now time.Time) discovery {
	var p discovery
	raw = strings.TrimSpace(raw)
	if len(raw) >= 2 && (strings.HasPrefix(raw, "\"") && strings.HasSuffix(raw, "\"") || strings.HasPrefix(raw, "“") && strings.HasSuffix(raw, "”")) {
		return discovery{literal: true, text: strings.Trim(raw, "\"“”")}
	}
	add := func(f func(model.AssetItem) bool) { p.filters = append(p.filters, f) }
	var rest []string
	for _, word := range strings.Fields(raw) {
		if word == "素材" && len(p.filters) > 0 {
			continue
		}
		if strings.HasPrefix(word, "#") && len(word) > 1 {
			p.tags = append(p.tags, word[1:])
			continue
		}
		norm := strings.ToLower(strings.Map(func(r rune) rune { return pick(r >= '０' && r <= '９' || r == '：', r-0xfee0, r) }, word))
		if m := dimensionPattern.FindStringSubmatch(strings.TrimSuffix(norm, "素材")); m != nil {
			w, _ := strconv.Atoi(m[1])
			h, _ := strconv.Atoi(m[3])
			ratio := m[2] == ":"
			add(func(it model.AssetItem) bool {
				return it.PixelWidth > 0 && it.PixelHeight > 0 && pick(ratio, int64(it.PixelWidth)*int64(h) == int64(it.PixelHeight)*int64(w), it.PixelWidth == w && it.PixelHeight == h)
			})
			continue
		}
		if m := rangePattern.FindStringSubmatch(norm); m != nil {
			if n, err := strconv.ParseFloat(m[1], 64); err != nil {
				rest = append(rest, word)
			} else {
				size, isDur, isMin := rangeUnitScale[m[2]]*n, m[2] == "秒" || m[2] == "分钟", m[3] == "以上"
				add(func(it model.AssetItem) bool {
					v := pick(isDur, it.DurationSeconds, float64(it.SizeBytes))
					return v > 0 && (isMin && v >= size || !isMin && v <= size)
				})
			}
			continue
		}
		before := len(p.filters)
		tail := attributePattern.ReplaceAllStringFunc(norm, func(attr string) string {
			switch attr {
			case "今天", "昨天", "本周", "上周", "上个月", "上月", "本月", "去年", "今年":
				start, y, mo, d := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()), 0, 0, 1
				switch attr {
				case "昨天":
					start = start.AddDate(0, 0, -1)
				case "本周", "上周":
					d, start = 7, start.AddDate(0, 0, -(int(start.Weekday())+6)%7-pick(attr == "上周", 7, 0))
				case "上个月", "上月", "本月":
					mo, d, start = 1, 0, start.AddDate(0, pick(attr != "本月", -1, 0), 1-start.Day())
				case "去年", "今年":
					y, d, start = 1, 0, start.AddDate(pick(attr == "去年", -1, 0), 0, 1-start.YearDay())
				}
				end := start.AddDate(y, mo, d)
				add(func(it model.AssetItem) bool { return !it.CreatedAt.Before(start) && it.CreatedAt.Before(end) })
			case "图片", "视频", "音频", "文档":
				kind, isDoc := attrKindMap[attr], attr == "文档"
				add(func(it model.AssetItem) bool { return it.Kind == kind || isDoc && it.Kind == model.AssetKindPDF })
			case "横版", "横图", "横屏", "竖版", "竖屏", "竖图", "长图", "方形", "正方形":
				first := []rune(attr)[0]
				add(func(it model.AssetItem) bool {
					w, h := it.PixelWidth, it.PixelHeight
					return w > 0 && h > 0 && pick(first == '横', w > h, pick(first == '竖', h > w, pick(first == '长', h >= 2*w, h == w)))
				})
			default:
				add(func(it model.AssetItem) bool {
					return slices.ContainsFunc(it.DominantColors, func(hex string) bool { return colorName(hex) == attr })
				})
			}
			return " "
		})
		when(len(p.filters) > before, func() {
			tail = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(tail), "的"), "素材"))
		})
		switch tail {
		case "":
		case "4k", "1080p", "720p":
			size := resSizeMap[tail]
			add(func(it model.AssetItem) bool { return min(it.PixelWidth, it.PixelHeight) == size })
		case "png", "jpeg", "jpg", "gif", "heic", "webp", "svg", "pdf", "mp4", "mov", "mp3", "wav", "ppt", "pptx", "docx", "psd", "md", "blend":
			ext := "." + tail
			add(func(it model.AssetItem) bool { return model.NormalizeExt(it.Ext) == ext })
		default:
			rest = append(rest, pick(len(p.filters) == before, word, tail))
		}
	}
	p.text = strings.Join(rest, " ")
	return p
}
func colorName(hex string) string {
	r, g, b, ok := core.ParseHexColor(hex)
	if !ok {
		return ""
	}
	hi, lo := max(r, g, b), min(r, g, b)
	if hi < 42 {
		return "黑色"
	}
	if hi-lo < 24 {
		return pick(hi > 223, "白色", "灰色")
	}
	d := float64(hi - lo)
	h := math.Mod(pick(hi == r, float64(g-b)/d, pick(hi == g, 2+float64(b-r)/d, 4+float64(r-g)/d))*60+360, 360)
	switch {
	case h < 16 || h >= 345:
		return pick(g > 125 && b > 125, "粉色", "红色")
	case h < 43:
		return "橙色"
	case h < 68:
		return "黄色"
	case h < 165:
		return "绿色"
	case h < 194:
		return "青色"
	case h < 254:
		return "蓝色"
	case h < 311:
		return "紫色"
	default:
		return "粉色"
	}
}
func tagHas(tags []string, name string) bool {
	for i := range tags {
		if strings.EqualFold(tags[i], name) {
			return true
		}
	}
	return false
}
func hasWordTerms(text string, terms []string) bool {
	if text == "" || len(terms) == 0 {
		return false
	}
	lower := strings.ToLower(text)
	for _, term := range terms {
		if !strings.Contains(lower, term) {
			return false
		}
	}
	return true
}
func (s *Service) getTagCatalog(st *core.LibraryStore, rev int64) (core.TagCatalog, map[string]string, error) {
	if s.tagCatalogRev == rev && s.tagAliasMap != nil {
		return s.tagCatalog, s.tagAliasMap, nil
	}
	cat, err := st.TagCatalog()
	if err != nil {
		return core.TagCatalog{}, nil, err
	}
	am := make(map[string]string, len(cat.Aliases)*2)
	for k, aliases := range cat.Aliases {
		am[strings.ToLower(k)] = k
		for _, a := range aliases {
			if al := strings.ToLower(a); al != "" {
				when(am[al] == "", func() { am[al] = k })
			}
		}
	}
	s.tagCatalogRev, s.tagCatalog, s.tagAliasMap = rev, cat, am
	return cat, am, nil
}
func (s *Service) getTaggedOrLabeled(st *core.LibraryStore, rev int64) []model.AssetItem {
	if s.metaIdxRev == rev && s.taggedOrLabeled != nil {
		return s.taggedOrLabeled
	}
	view, out := st.ReadItemsView(), make([]model.AssetItem, 0, 16)
	for i := range view {
		when(len(view[i].Tags) > 0 || view[i].ImageLabels != "", func() { out = append(out, view[i]) })
	}
	s.metaIdxRev, s.taggedOrLabeled = rev, out
	return out
}
func resolveAlias(am map[string]string, name string) string {
	if name != "" && len(am) > 0 {
		if k, ok := am[strings.ToLower(name)]; ok {
			return k
		}
	}
	return name
}
func (s *Service) discover(ctx context.Context, req SearchRequest) (SearchResponse, error) {
	related, now := strings.TrimSpace(req.RelatedTag), time.Now()
	maySemantic := related != "" || strings.EqualFold(req.SearchMode, "hybrid")
	var p discovery
	var vec []float32
	var key string
	var semantic bool
	if maySemantic {
		p = parseDiscovery(req.Query, now)
		when(related != "", func() { p.text = related })
		semantic = !p.literal && p.text != ""
		if semantic && s.store != nil {
			qctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
			defer cancel()
			if v, k, err := s.store.EmbedTextForQuery(qctx, p.text); err == nil {
				vec, key = v, k
			}
		}
	}
	return callStore(s, ctx, func(st *core.LibraryStore) (SearchResponse, error) {
		rev := st.ReadRevision()
		y, m, d := now.Date()
		dayKey := int64(y*10000 + int(m)*100 + d)
		useFast := !semantic && len(req.Exts) == 0 && len(req.Tags) == 0 && len(req.TagsAny) == 0 && len(req.TagsNot) == 0 && len(req.Colors) == 0
		fk := searchFastKey{req.Scope, req.MountUID, req.RelPath, req.Platform, req.Query, req.KindGroup, req.SortBy, max(0, req.CreatedAfter), max(0, req.CreatedBefore) ^ dayKey, req.ScopePinned, req.AssetsOnly}
		var cacheKey string
		if useFast {
			if s.searchCacheRev == rev {
				if entry, ok := s.searchFastCache[fk]; ok {
					return s.searchPage(st, rev, req, entry), nil
				}
			}
		} else if !semantic {
			cacheKey = "D\x00" + searchReqCacheKey(req) + "\x00" + related + "\x00" + strconv.FormatInt(dayKey, 10)
			if s.searchCacheRev == rev {
				if entry, ok := s.searchCache[cacheKey]; ok {
					return s.searchPage(st, rev, req, entry), nil
				}
			}
		}
		when(!maySemantic, func() { p = parseDiscovery(req.Query, now) })
		q, err := buildItemQuery(req)
		if err != nil {
			return SearchResponse{}, err
		}
		cat, am, err := s.getTagCatalog(st, rev)
		if err != nil {
			return SearchResponse{}, err
		}
		resolveList := func(raw []string) []string {
			out := make([]string, 0, len(raw))
			for _, t := range raw {
				if t = strings.TrimSpace(t); t != "" {
					when(resolveAlias(am, t) != "", func() { out = append(out, resolveAlias(am, t)) })
				}
			}
			return out
		}
		reqTags, anyTags, notTags := append(resolveList(q.Tags), resolveList(p.tags)...), resolveList(req.TagsAny), resolveList(req.TagsNot)
		q.Tags = nil
		baseOK, needle := baseItemMatcher(st, q, req), resolveAlias(am, p.text)
		rejectedNeedle := cat.Rejected[needle]
		var queryTerms []string
		if p.text != "" && !p.literal {
			queryTerms = strings.Fields(strings.ToLower(p.text))
		}
		tagsMatch := func(tags []string) bool {
			return !slices.ContainsFunc(reqTags, func(t string) bool { return !tagHas(tags, t) }) &&
				(len(anyTags) == 0 || slices.ContainsFunc(anyTags, func(t string) bool { return tagHas(tags, t) })) &&
				!slices.ContainsFunc(notTags, func(t string) bool { return tagHas(tags, t) })
		}
		var direct, candidates []model.AssetItem
		var samples []int64
		var allowed map[int64]int
		fastTextOnly := p.text != "" && !semantic && related == "" && (p.literal || !slices.ContainsFunc(s.getTaggedOrLabeled(st, rev), func(it model.AssetItem) bool {
			return (needle != "" && len(it.Tags) > 0 && tagHas(it.Tags, needle)) || hasWordTerms(it.ImageLabels, queryTerms)
		}))
		if fastTextOnly {
			q.Text = p.text
			textHits := st.FilterItemsView(q)
			direct = make([]model.AssetItem, 0, len(textHits))
			for i := range textHits {
				when(baseOK(&textHits[i]) && p.matches(textHits[i]) && tagsMatch(textHits[i].Tags), func() { direct = append(direct, textHits[i]) })
			}
		} else {
			var hits map[string]struct{}
			var hitCap int
			if p.text != "" {
				q.Text = p.text
				textHits := st.FilterItemsView(q)
				if hitCap = len(textHits); hitCap > 0 {
					hits = make(map[string]struct{}, hitCap)
					for i := range textHits {
						hits[textHits[i].ID] = struct{}{}
					}
				}
			}
			q.Text = ""
			allItems := st.FilterItemsView(q)
			when(hitCap > 0, func() { direct = make([]model.AssetItem, 0, min(hitCap+16, len(allItems))) })
			for i := range allItems {
				it := &allItems[i]
				if !baseOK(it) || (related != "" && (st.IsScreenshotItem(*it) || st.IsCollectionBoundItem(*it))) {
					continue
				}
				tagged := needle != "" && len(it.Tags) > 0 && tagHas(it.Tags, needle)
				when(tagged && semantic && !it.FileHealth.Missing && it.Kind == model.AssetKindImage && len(samples) < 8, func() { samples = append(samples, hybridDBID(*it)) })
				if !p.matches(*it) || !tagsMatch(it.Tags) || (related != "" && (tagged || it.FileHealth.Missing || rejectedNeedle[it.UID])) {
					continue
				}
				if _, inHits := hits[it.ID]; p.text == "" || inHits || (!p.literal && (tagged || hasWordTerms(it.ImageLabels, queryTerms))) {
					direct = append(direct, *it)
				} else if semantic && !rejectedNeedle[it.UID] && !it.FileHealth.Missing {
					when(allowed == nil, func() { allowed = make(map[int64]int, 64) })
					allowed[hybridDBID(*it)] = len(candidates)
					candidates = append(candidates, *it)
				}
			}
		}
		if semantic && len(allowed) > 0 && st.EmbeddingSnapshot() != nil {
			snap, scores := st.EmbeddingSnapshot(), map[int64]float32{}
			allow := func(id int64) bool { _, ok := allowed[id]; return ok }
			score := func(space, modelKey string, v []float32, threshold float32) {
				for _, h := range pick(len(v) > 0, snap.SearchSimilarFiltered(space, modelKey, v, 48, 0, allow), nil) {
					when(h.Score >= threshold, func() { scores[h.ItemID] = max(scores[h.ItemID], h.Score) })
				}
			}
			score(core.EmbeddingSpaceText, key, vec, 0.65)
			for _, id := range samples {
				if v, ok := snap.VectorFor(core.EmbeddingSpaceImage, "", id); ok {
					score(core.EmbeddingSpaceImage, "", v, 0.83)
				}
			}
			ids := make([]int64, 0, len(scores))
			for id := range scores {
				ids = append(ids, id)
			}
			slices.SortFunc(ids, func(a, b int64) int {
				return pick(scores[a] == scores[b], allowed[a]-allowed[b], pick(scores[a] > scores[b], -1, 1))
			})
			for _, id := range ids[:min(len(ids), 32)] {
				direct = append(direct, candidates[allowed[id]])
			}
		}
		tags := core.TagCounts(direct)
		exts := mapSlice(core.ExtCounts(direct), func(ec core.ExtCount) ExtCountDTO { return ExtCountDTO{Ext: ec.Ext, Label: ec.Label, Count: ec.Count} })
		entry := &searchCacheEntry{Groups: model.GroupItems(direct), AvailableExts: exts, TopTags: toTagCountDTOs(tags[:min(len(tags), topTagLimit)])}
		if !semantic {
			if useFast {
				putSearchCache(s, rev, &s.searchFastCache, &s.searchFastKeys, fk, entry)
			} else {
				putSearchCache(s, rev, &s.searchCache, &s.searchCacheKeys, cacheKey, entry)
			}
			return s.searchPage(st, rev, req, entry), nil
		}
		return s.paginateGroups(st, rev, req, entry.Groups, entry.AvailableExts, entry.TopTags), nil
	})
}
func suggestedTags(st *core.LibraryStore, item model.AssetItem, ocr string) ([]string, error) {
	if st.IsScreenshotItem(item) || st.IsCollectionBoundItem(item) {
		return nil, nil
	}
	cat, err := st.TagCatalog()
	if err != nil {
		return nil, err
	}
	text := strings.ToLower(strings.Join([]string{item.Title, item.Note, ocr, item.ImageLabels, item.AISummary}, " "))
	scores, visible := map[string]int{}, map[string]bool{}
	add := func(tag string, n int) {
		when(!cat.Archived[tag] && !cat.Rejected[tag][item.UID] && !tagHas(item.Tags, tag), func() { scores[tag] += n })
	}
	for _, tag := range st.UserTags() {
		visible[tag] = true
	}
	view := st.ReadItemsView()
	for i := range view {
		if it := &view[i]; len(it.Tags) > 0 && !st.IsCollectionBoundItem(*it) && !st.IsScreenshotItem(*it) {
			for _, tag := range it.Tags {
				visible[tag] = true
			}
		}
	}
	for tag := range visible {
		when(strings.Contains(text, strings.ToLower(tag)) || slices.ContainsFunc(cat.Aliases[tag], func(a string) bool { return strings.Contains(text, strings.ToLower(a)) }), func() { add(tag, 10) })
	}
	if item.Kind == model.AssetKindImage {
		for _, match := range st.SimilarItems(item.ID, "image", 8) {
			if match.Score >= 0.83 {
				if other, ok := st.ItemByID(match.ID); ok && !st.IsCollectionBoundItem(other) && !st.IsScreenshotItem(other) {
					for _, t := range other.Tags {
						add(t, 1)
					}
				}
			}
		}
	}
	out := make([]string, 0, len(scores))
	for tag := range scores {
		out = append(out, tag)
	}
	slices.SortFunc(out, func(a, b string) int { return pick(scores[a] != scores[b], scores[b]-scores[a], strings.Compare(a, b)) })
	return out[:min(5, len(out))], nil
}
