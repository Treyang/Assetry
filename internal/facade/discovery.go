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

// 明确属性用交集约束，只有剩余文本可以参与语义召回。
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
)

func parseDiscovery(raw string, now time.Time) discovery {
	var p discovery
	raw = strings.TrimSpace(raw)
	if len(raw) >= 2 && (strings.HasPrefix(raw, "\"") && strings.HasSuffix(raw, "\"") || strings.HasPrefix(raw, "“") && strings.HasSuffix(raw, "”")) {
		p.literal = true
		p.text = strings.Trim(raw, "\"“”")
		return p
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
		norm := strings.ToLower(strings.Map(func(r rune) rune {
			if r >= '０' && r <= '９' || r == '：' {
				return r - 0xfee0
			}
			return r
		}, word))
		dim := strings.TrimSuffix(norm, "素材")
		if m := dimensionPattern.FindStringSubmatch(dim); m != nil {
			w, _ := strconv.Atoi(m[1])
			h, _ := strconv.Atoi(m[3])
			add(func(it model.AssetItem) bool {
				if it.PixelWidth <= 0 || it.PixelHeight <= 0 {
					return false
				}
				if m[2] == ":" {
					return int64(it.PixelWidth)*int64(h) == int64(it.PixelHeight)*int64(w)
				}
				return it.PixelWidth == w && it.PixelHeight == h
			})
			continue
		}
		if m := rangePattern.FindStringSubmatch(norm); m != nil {
			n, err := strconv.ParseFloat(m[1], 64)
			if err != nil {
				rest = append(rest, word)
				continue
			}
			size := map[string]float64{"kb": 1024, "mb": 1 << 20, "gb": 1 << 30, "秒": 1, "分钟": 60}[m[2]] * n
			add(func(it model.AssetItem) bool {
				v := float64(it.SizeBytes)
				if m[2] == "秒" || m[2] == "分钟" {
					v = it.DurationSeconds
				}
				return v > 0 && (m[3] == "以上" && v >= size || m[3] != "以上" && v <= size)
			})
			continue
		}
		before := len(p.filters)
		tail := attributePattern.ReplaceAllStringFunc(norm, func(attr string) string {
			switch attr {
			case "今天", "昨天", "本周", "上周", "上个月", "上月", "本月", "去年", "今年":
				start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
				y, mo, d := 0, 0, 1
				switch attr {
				case "昨天":
					start = start.AddDate(0, 0, -1)
				case "本周", "上周":
					d = 7
					start = start.AddDate(0, 0, -(int(start.Weekday())+6)%7)
					if attr == "上周" {
						start = start.AddDate(0, 0, -7)
					}
				case "上个月", "上月", "本月":
					mo, d = 1, 0
					start = start.AddDate(0, 0, 1-start.Day())
					if attr != "本月" {
						start = start.AddDate(0, -1, 0)
					}
				case "去年", "今年":
					y, d = 1, 0
					start = start.AddDate(0, 0, 1-start.YearDay())
					if attr == "去年" {
						start = start.AddDate(-1, 0, 0)
					}
				}
				end := start.AddDate(y, mo, d)
				add(func(it model.AssetItem) bool { return !it.CreatedAt.Before(start) && it.CreatedAt.Before(end) })
			case "图片", "视频", "音频", "文档":
				kind := map[string]model.AssetKind{"图片": model.AssetKindImage, "视频": model.AssetKindVideo, "音频": model.AssetKindAudio, "文档": model.AssetKindDoc}[attr]
				add(func(it model.AssetItem) bool {
					return it.Kind == kind || attr == "文档" && it.Kind == model.AssetKindPDF
				})
			case "横版", "横图", "横屏", "竖版", "竖屏", "竖图", "长图", "方形", "正方形":
				add(func(it model.AssetItem) bool {
					w, h := it.PixelWidth, it.PixelHeight
					if w <= 0 || h <= 0 {
						return false
					}
					switch []rune(attr)[0] {
					case '横':
						return w > h
					case '竖':
						return h > w
					case '长':
						return h >= 2*w
					default:
						return h == w
					}
				})
			default:
				add(func(it model.AssetItem) bool {
					return slices.ContainsFunc(it.DominantColors, func(hex string) bool { return colorName(hex) == attr })
				})
			}
			return " "
		})
		if len(p.filters) > before {
			tail = strings.TrimSpace(tail)
			tail = strings.TrimPrefix(tail, "的")
			tail = strings.TrimSuffix(tail, "素材")
			tail = strings.TrimSpace(tail)
		}
		switch tail {
		case "":
			continue
		case "4k", "1080p", "720p":
			size := map[string]int{"4k": 2160, "1080p": 1080, "720p": 720}[tail]
			add(func(it model.AssetItem) bool { return min(it.PixelWidth, it.PixelHeight) == size })
		case "png", "jpeg", "jpg", "gif", "heic", "webp", "svg", "pdf", "mp4", "mov", "mp3", "wav", "ppt", "pptx", "docx", "psd", "md", "blend":
			add(func(it model.AssetItem) bool { return model.NormalizeExt(it.Ext) == "."+tail })
		default:
			if len(p.filters) == before {
				rest = append(rest, word)
			} else {
				rest = append(rest, tail)
			}
		}
	}
	p.text = strings.Join(rest, " ")
	return p
}

// 按色相划分常用色名，低饱和度单独归入黑、白、灰。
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
		if hi > 223 {
			return "白色"
		}
		return "灰色"
	}
	var h float64
	d := float64(hi - lo)
	switch hi {
	case r:
		h = float64(g-b) / d
	case g:
		h = 2 + float64(b-r)/d
	default:
		h = 4 + float64(r-g)/d
	}
	h = math.Mod(h*60+360, 360)
	switch {
	case h < 16 || h >= 345:
		if g > 125 && b > 125 {
			return "粉色"
		}
		return "红色"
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
	return slices.ContainsFunc(tags, func(t string) bool { return strings.EqualFold(t, name) })
}
func hasWords(text, query string) bool {
	text = strings.ToLower(text)
	for _, term := range strings.Fields(strings.ToLower(query)) {
		if !strings.Contains(text, term) {
			return false
		}
	}
	return query != ""
}

// 主库直接命中优先。只有用户要求查看相关素材时才移除目标标签约束，其他条件仍然生效。
func (s *Service) discover(ctx context.Context, req SearchRequest) (SearchResponse, error) {
	p := parseDiscovery(req.Query, time.Now())
	related := strings.TrimSpace(req.RelatedTag)
	if related != "" {
		p.text = related
	}
	var vec []float32
	var key string
	semantic := !p.literal && p.text != "" && (related != "" || strings.EqualFold(req.SearchMode, "hybrid"))
	if semantic && s.store != nil {
		qctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
		defer cancel()
		var err error
		vec, key, err = s.store.EmbedTextForQuery(qctx, p.text)
		if err != nil {
			vec = nil
		} // 端侧模型不可用时继续全文、属性和样本检索。
	}
	return callStore(s, ctx, func(st *core.LibraryStore) (SearchResponse, error) {
		q, err := buildItemQuery(req)
		if err != nil {
			return SearchResponse{}, err
		}
		cat, err := st.TagCatalog()
		if err != nil {
			return SearchResponse{}, err
		}
		resolveList := func(raw []string) []string {
			var out []string
			for _, t := range nonEmptyTrimmed(raw) {
				if r := cat.Resolve(t); r != "" {
					out = append(out, r)
				}
			}
			return out
		}
		required := resolveList(append(slices.Clone(q.Tags), p.tags...))
		anyTags := resolveList(req.TagsAny)
		notTags := resolveList(req.TagsNot)
		q.Tags = nil
		q.Text = p.text
		var hits map[string]bool
		if p.text != "" {
			hits = make(map[string]bool)
			for _, it := range st.FilterItemsView(q) {
				hits[it.ID] = true
			}
		}
		q.Text = ""
		items := filterBaseItems(st, q, req, st.FilterItemsView(q))
		needle := cat.Resolve(p.text)
		var direct, candidates []model.AssetItem
		var samples []int64
		allowed := map[int64]int{}
		for _, it := range items {
			if related != "" && (st.IsScreenshotItem(it) || st.IsCollectionBoundItem(it)) {
				continue
			}
			tagged := needle != "" && tagHas(it.Tags, needle)
			if tagged && semantic && !it.FileHealth.Missing && it.Kind == model.AssetKindImage && len(samples) < 8 {
				samples = append(samples, hybridDBID(it))
			}
			if !p.matches(it) || slices.ContainsFunc(required, func(t string) bool { return !tagHas(it.Tags, t) }) {
				continue
			}
			if len(anyTags) > 0 && !slices.ContainsFunc(anyTags, func(t string) bool { return tagHas(it.Tags, t) }) {
				continue
			}
			if len(notTags) > 0 && slices.ContainsFunc(notTags, func(t string) bool { return tagHas(it.Tags, t) }) {
				continue
			}
			if related != "" && (tagged || it.FileHealth.Missing || cat.Rejected[needle][it.UID]) {
				continue
			}
			if p.text == "" || hits[it.ID] || (!p.literal && (tagged || hasWords(it.ImageLabels, p.text))) {
				direct = append(direct, it)
				continue
			}
			if semantic && !cat.Rejected[needle][it.UID] && !it.FileHealth.Missing {
				allowed[hybridDBID(it)] = len(candidates)
				candidates = append(candidates, it)
			}
		}
		if semantic && len(allowed) > 0 && st.EmbeddingSnapshot() != nil {
			snap := st.EmbeddingSnapshot()
			scores := map[int64]float32{}
			allow := func(id int64) bool { _, ok := allowed[id]; return ok }
			score := func(space, modelKey string, v []float32, threshold float32) {
				if len(v) == 0 {
					return
				}
				for _, h := range snap.SearchSimilarFiltered(space, modelKey, v, 48, 0, allow) {
					if h.Score >= threshold {
						scores[h.ItemID] = max(scores[h.ItemID], h.Score)
					}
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
				if scores[a] == scores[b] {
					return allowed[a] - allowed[b]
				}
				if scores[a] > scores[b] {
					return -1
				}
				return 1
			})
			for _, id := range ids[:min(len(ids), 32)] {
				direct = append(direct, candidates[allowed[id]])
			}
		}
		tags := core.TagCounts(direct)
		exts := mapSlice(core.ExtCounts(direct), func(ec core.ExtCount) ExtCountDTO { return ExtCountDTO{Ext: ec.Ext, Label: ec.Label, Count: ec.Count} })
		return s.paginateGroups(st, st.ReadRevision(), req, model.GroupItems(direct), exts, toTagCountDTOs(tags[:min(len(tags), topTagLimit)])), nil
	})
}

// 建议只从主库已存在的标签中选取。先找内容直接线索，再补充强相似样本的标签。
func suggestedTags(st *core.LibraryStore, item model.AssetItem, ocr string) ([]string, error) {
	if st.IsScreenshotItem(item) || st.IsCollectionBoundItem(item) {
		return nil, nil
	}
	cat, err := st.TagCatalog()
	if err != nil {
		return nil, err
	}
	text := strings.ToLower(strings.Join([]string{item.Title, item.Note, ocr, item.ImageLabels, item.AISummary}, " "))
	scores := map[string]int{}
	add := func(tag string, n int) {
		if cat.Archived[tag] || cat.Rejected[tag][item.UID] || tagHas(item.Tags, tag) {
			return
		}
		scores[tag] += n
	}
	visible := map[string]bool{}
	for _, tag := range st.UserTags() {
		visible[tag] = true
	}
	for _, it := range st.ReadItemsView() {
		if len(it.Tags) > 0 && !st.IsCollectionBoundItem(it) && !st.IsScreenshotItem(it) {
			for _, tag := range it.Tags {
				visible[tag] = true
			}
		}
	}
	for tag := range visible {
		if strings.Contains(text, strings.ToLower(tag)) || slices.ContainsFunc(cat.Aliases[tag], func(a string) bool { return strings.Contains(text, strings.ToLower(a)) }) {
			add(tag, 10)
		}
	}
	if item.Kind == model.AssetKindImage {
		for _, match := range st.SimilarItems(item.ID, "image", 8) {
			if match.Score < 0.83 {
				continue
			}
			if other, ok := st.ItemByID(match.ID); ok && !st.IsCollectionBoundItem(other) && !st.IsScreenshotItem(other) {
				for _, t := range other.Tags {
					add(t, 1)
				}
			}
		}
	}
	out := make([]string, 0, len(scores))
	for tag := range scores {
		out = append(out, tag)
	}
	slices.SortFunc(out, func(a, b string) int {
		if scores[a] != scores[b] {
			return scores[b] - scores[a]
		}
		return strings.Compare(a, b)
	})
	return out[:min(5, len(out))], nil
}
