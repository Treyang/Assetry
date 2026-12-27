package facade

import (
	"assetry/internal/core"
	"assetry/internal/core/model"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const maxBookmarkImportBytes = 12 << 20 // 12 MB 上限防超大文件阻塞

type parsedBookmark struct {
	URL   string
	Title string
	Note  string
	Tags  []string
}

var (
	reHTMLAnchor   = regexp.MustCompile(`(?is)<a\b([^>]*)>(.*?)</a>`)
	reHTMLAttr     = regexp.MustCompile(`(?i)\b(href|tags)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)
	reHTMLTag      = regexp.MustCompile(`<[^>]+>`)
	reHTMLFolder   = regexp.MustCompile(`(?is)<h3\b[^>]*>(.*?)</h3>`)
	reHTMLDLClose  = regexp.MustCompile(`(?i)</dl>`)
	reHTMLDD       = regexp.MustCompile(`(?is)^\s*<dd\b[^>]*>([^<]*)`)
	reMarkdownLink = regexp.MustCompile(`\[([^\]]+)\]\((https?://[^\s)]+)\)`)
)

// OpenExternalURL 在系统默认浏览器中打开受控的 http/https 地址（供拉起平台书签页配合浏览器扩展同步）。
func (s *Service) OpenExternalURL(ctx context.Context, rawURL string) error {
	clean, err := sanitizeHTTPURL(rawURL)
	if err != nil {
		return err
	}
	return s.dispatchMain(ctx, func() error {
		if s.sys.OpenHandler == nil {
			return errOpenHandlerMissing
		}
		return s.sys.OpenHandler("external", clean)
	})
}

// PickAndImportBookmarks 打开系统文件选择器，导入浏览器导出的书签 HTML / JSON / URL 文本到收藏夹。
func (s *Service) PickAndImportBookmarks(ctx context.Context, req ImportBookmarksRequest) (ImportBookmarksResultDTO, error) {
	if s.sys.PickFileHandler == nil {
		return ImportBookmarksResultDTO{}, errors.New("未配置文件选择器")
	}
	picked, err := s.sys.PickFileHandler("选择要导入的书签或收藏夹文件（HTML / JSON / TXT）")
	if err != nil || strings.TrimSpace(picked) == "" {
		return ImportBookmarksResultDTO{Canceled: err == nil}, err
	}
	info, statErr := os.Stat(picked)
	if statErr != nil {
		return ImportBookmarksResultDTO{}, fmt.Errorf("读取文件信息失败: %w", statErr)
	}
	if info.Size() > maxBookmarkImportBytes {
		return ImportBookmarksResultDTO{}, fmt.Errorf("文件过大（超过 12 MB），请拆分后再导入")
	}
	raw, readErr := os.ReadFile(picked)
	if readErr != nil {
		return ImportBookmarksResultDTO{}, fmt.Errorf("读取书签文件失败: %w", readErr)
	}
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(picked)), ".")
	res, impErr := s.ImportBookmarksContent(ctx, ImportBookmarksContentRequest{
		Content:    string(raw),
		FormatHint: ext,
		PlatformID: req.PlatformID,
		ExtraTags:  req.ExtraTags,
	})
	res.Source = filepath.Base(picked)
	return res, impErr
}

// ImportBookmarksContent 解析书签 HTML / JSON / 多行 URL 内容并写入收藏夹（自动按已启用平台归类并去重）。
func (s *Service) ImportBookmarksContent(ctx context.Context, req ImportBookmarksContentRequest) (ImportBookmarksResultDTO, error) {
	if len(req.Content) > maxBookmarkImportBytes {
		return ImportBookmarksResultDTO{}, errors.New("导入内容超过 12 MB 上限")
	}
	entries := parseBookmarksAny(req.Content, req.FormatHint)
	if len(entries) == 0 {
		return ImportBookmarksResultDTO{Message: "未解析到有效的 http/https 收藏链接"}, nil
	}
	targetPlatform := strings.ToLower(strings.TrimSpace(req.PlatformID))
	extraTags := normalizeTags(req.ExtraTags)

	return callStore(s, ctx, func(st *core.LibraryStore) (ImportBookmarksResultDTO, error) {
		existingURLs := make(map[string]bool)
		for _, it := range st.FilterItemsView(model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterAll}}) {
			if u := normalizeURLKey(it.SourceURL); u != "" {
				existingURLs[u] = true
			}
		}

		res := ImportBookmarksResultDTO{Total: len(entries)}
		for _, entry := range entries {
			cleanURL, err := sanitizeHTTPURL(entry.URL)
			if err != nil {
				res.Failed++
				continue
			}
			matchedPlatform := model.PlatformForURL(cleanURL)
			if targetPlatform != "" {
				if matchedPlatform != targetPlatform {
					res.Skipped++
					continue
				}
			} else if matchedPlatform == "" {
				// 仅导入命中当前已启用收藏夹平台（内置或自定义域名）的链接，避免把无关书签塞进素材库
				res.Skipped++
				continue
			}
			urlKey := normalizeURLKey(cleanURL)
			if existingURLs[urlKey] {
				res.Skipped++
				continue
			}
			title := strings.TrimSpace(entry.Title)
			if title == "" {
				title = cleanURL
			}
			saved, ingErr := st.IngestExternalClip(model.ExternalClipInput{
				Kind:      "link",
				URL:       cleanURL,
				SourceURL: cleanURL,
				Title:     title,
				Note:      strings.TrimSpace(entry.Note),
			})
			if ingErr != nil {
				res.Failed++
				continue
			}
			existingURLs[urlKey] = true
			res.Imported++

			tags := normalizeTags(append(append([]string{matchedPlatform}, entry.Tags...), extraTags...))
			for _, tag := range tags {
				_, _ = st.AddTagToItems([]string{saved.ID}, tag)
			}
		}
		if res.Imported > 0 {
			s.invalidateBootstrapCache()
			s.searchCache = nil
			s.notifyChanged("bookmarks:import")
		}
		res.Message = fmt.Sprintf("共识别 %d 条链接：新增 %d 条，跳过 %d 条（非目标平台或已存在），失败 %d 条", res.Total, res.Imported, res.Skipped, res.Failed)
		return res, nil
	})
}

func sanitizeHTTPURL(raw string) (string, error) {
	t := strings.TrimSpace(raw)
	if t == "" {
		return "", errors.New("链接不能为空")
	}
	u, ok := model.ParseHTTPURL(t)
	if !ok {
		return "", fmt.Errorf("仅支持有效的 http/https 链接: %q", raw)
	}
	return u.String(), nil
}

func normalizeURLKey(raw string) string {
	t := strings.TrimSpace(raw)
	if t == "" {
		return ""
	}
	u, err := url.Parse(t)
	if err != nil {
		return strings.ToLower(t)
	}
	u.Fragment = ""
	if h := model.NormalizePlatformHost(u.Host); h != "" {
		u.Host = h
	} else {
		u.Host = strings.ToLower(strings.TrimPrefix(u.Host, "www."))
	}
	u.Scheme = strings.ToLower(u.Scheme)
	return strings.TrimRight(u.String(), "/")
}

func parseBookmarksAny(content, hint string) []parsedBookmark {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return nil
	}
	lowerHint := strings.ToLower(strings.TrimSpace(hint))
	if lowerHint == "json" || strings.HasPrefix(trimmed, "[") || strings.HasPrefix(trimmed, "{") {
		if list := parseBookmarksJSON(trimmed); len(list) > 0 {
			return list
		}
	}
	if lowerHint == "html" || lowerHint == "htm" || strings.Contains(strings.ToLower(trimmed), "<a ") || strings.Contains(strings.ToLower(trimmed), "netscape-bookmark") {
		if list := parseBookmarksHTML(trimmed); len(list) > 0 {
			return list
		}
	}
	return parseBookmarksLines(trimmed)
}

func parseBookmarksJSON(raw string) []parsedBookmark {
	type jsonEntry struct {
		URL       string   `json:"url"`
		Href      string   `json:"href"`
		SourceURL string   `json:"sourceUrl"`
		Title     string   `json:"title"`
		Name      string   `json:"name"`
		Note      string   `json:"note"`
		Text      string   `json:"text"`
		Tags      []string `json:"tags"`
	}
	var arr []jsonEntry
	if err := json.Unmarshal([]byte(raw), &arr); err != nil {
		var wrapper struct {
			Items     []jsonEntry `json:"items"`
			Bookmarks []jsonEntry `json:"bookmarks"`
		}
		if err2 := json.Unmarshal([]byte(raw), &wrapper); err2 != nil {
			return nil
		}
		arr = append(wrapper.Items, wrapper.Bookmarks...)
	}
	out := make([]parsedBookmark, 0, len(arr))
	for _, item := range arr {
		u := nonEmpty(strings.TrimSpace(item.URL), strings.TrimSpace(item.Href), strings.TrimSpace(item.SourceURL))
		if u == "" {
			continue
		}
		out = append(out, parsedBookmark{
			URL:   u,
			Title: nonEmpty(strings.TrimSpace(item.Title), strings.TrimSpace(item.Name)),
			Note:  nonEmpty(strings.TrimSpace(item.Note), strings.TrimSpace(item.Text)),
			Tags:  item.Tags,
		})
	}
	return out
}

func parseBookmarksHTML(raw string) []parsedBookmark {
	// 按行与标签流跟踪文件夹层级 <h3> 与 <a href>
	type token struct {
		pos  int
		kind string
		end  int
		a1   string
		a2   string
	}
	var tokens []token
	for _, idx := range reHTMLFolder.FindAllStringSubmatchIndex(raw, -1) {
		name := strings.TrimSpace(html.UnescapeString(reHTMLTag.ReplaceAllString(raw[idx[2]:idx[3]], "")))
		tokens = append(tokens, token{pos: idx[0], kind: "folder", end: idx[1], a1: name})
	}
	for _, idx := range reHTMLDLClose.FindAllStringIndex(raw, -1) {
		tokens = append(tokens, token{pos: idx[0], kind: "close", end: idx[1]})
	}
	for _, idx := range reHTMLAnchor.FindAllStringSubmatchIndex(raw, -1) {
		attrs := raw[idx[2]:idx[3]]
		label := strings.TrimSpace(html.UnescapeString(reHTMLTag.ReplaceAllString(raw[idx[4]:idx[5]], "")))
		tokens = append(tokens, token{pos: idx[0], kind: "link", end: idx[1], a1: attrs, a2: label})
	}
	slices.SortStableFunc(tokens, func(a, b token) int { return cmp.Compare(a.pos, b.pos) })

	var folderStack []string
	var out []parsedBookmark
	ignoreFolders := map[string]bool{"书签栏": true, "bookmarks bar": true, "bookmarks": true, "其他书签": true, "other bookmarks": true, "收藏夹栏": true, "favorites bar": true}

	for _, tok := range tokens {
		switch tok.kind {
		case "folder":
			if tok.a1 != "" {
				folderStack = append(folderStack, tok.a1)
			}
		case "close":
			if len(folderStack) > 0 {
				folderStack = folderStack[:len(folderStack)-1]
			}
		case "link":
			var href string
			var tags []string
			for _, m := range reHTMLAttr.FindAllStringSubmatch(tok.a1, -1) {
				key := strings.ToLower(m[1])
				val := html.UnescapeString(nonEmpty(m[2], m[3], m[4]))
				if key == "href" {
					href = strings.TrimSpace(val)
				} else if key == "tags" && val != "" {
					for _, p := range strings.FieldsFunc(val, func(r rune) bool { return r == ',' || r == ';' }) {
						if t := strings.TrimSpace(p); t != "" {
							tags = append(tags, t)
						}
					}
				}
			}
			if !strings.HasPrefix(strings.ToLower(href), "http://") && !strings.HasPrefix(strings.ToLower(href), "https://") {
				continue
			}
			for _, f := range folderStack {
				if !ignoreFolders[strings.ToLower(f)] {
					tags = append(tags, f)
				}
			}
			var note string
			rest := raw[tok.end:min(len(raw), tok.end+600)]
			if dm := reHTMLDD.FindStringSubmatch(rest); len(dm) > 1 {
				note = strings.TrimSpace(html.UnescapeString(dm[1]))
			}
			out = append(out, parsedBookmark{URL: href, Title: tok.a2, Note: note, Tags: tags})
		}
	}
	return out
}

func parseBookmarksLines(raw string) []parsedBookmark {
	lines := strings.Split(raw, "\n")
	var out []parsedBookmark
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		// 支持 Markdown 行 `- [标题](https://...)` 或纯 URL
		if m := reMarkdownLink.FindStringSubmatch(t); len(m) == 3 {
			out = append(out, parsedBookmark{URL: m[2], Title: strings.TrimSpace(m[1])})
			continue
		}
		if strings.HasPrefix(t, "http://") || strings.HasPrefix(t, "https://") {
			parts := strings.Fields(t)
			u := parts[0]
			title := strings.TrimSpace(strings.TrimPrefix(t, u))
			out = append(out, parsedBookmark{URL: u, Title: title})
		}
	}
	return out
}
