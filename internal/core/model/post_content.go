package model

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// ExternalPostContent 是从 external_meta / 旧版 note 解析出的 X 帖子结构化内容快照；
// 仅供展示层只读消费，不落库、不改变既有 AssetItem 字段语义。
type ExternalPostContent struct {
	IsPost       bool
	AuthorName   string
	AuthorHandle string
	Text         string
	QuotedAuthor string
	QuotedText   string
	QuotedURL    string
	PublishedAt  string
	AltText      string
}

// IsXPostItem 判断条目是否属于 X 帖子（分组键为 x: 前缀或 x_bookmark 来源）。
func IsXPostItem(item AssetItem) bool {
	return strings.HasPrefix(GroupKeyForItem(item), "x:") || item.ExternalSource == ExternalSourceXBookmark
}

// IsXPostGroup 判断组卡是否属于 X 帖子（组键为 x: 前缀，或封面本身是 X 帖子条目）。
func IsXPostGroup(group ItemGroup) bool {
	return strings.HasPrefix(group.Key, "x:") || IsXPostItem(group.Cover)
}

// legacyQuotedBlockPattern 匹配旧版 formatTweetNote 拼出的引用块：「--- 引用 X ---\n正文\nURL」。
var legacyQuotedBlockPattern = regexp.MustCompile(`(?s)^--- 引用 (.+?) ---\n?(.*)$`)

// legacyAuthorLinePattern 匹配旧版 formatTweetNote 的作者行：「姓名 (@handle)」。
var legacyAuthorLinePattern = regexp.MustCompile(`^(.*)\s\(@([^)]+)\)$`)

// ParseExternalPost 从一条 AssetItem 解析 X 帖子结构化内容；非 X 帖子返回 IsPost=false 的零值。
// 优先取已回填的 External* 事实字段；旧库条目没有 ExternalPostText 但有 Note 时，
// 按旧版 formatTweetNote 拼接格式解析出作者、正文与引用三元组。
func ParseExternalPost(item AssetItem) ExternalPostContent {
	if !IsXPostItem(item) {
		return ExternalPostContent{}
	}
	content := ExternalPostContent{
		IsPost:       true,
		AuthorName:   item.ExternalAuthorName,
		AuthorHandle: item.ExternalAuthorHandle,
		Text:         item.ExternalPostText,
		QuotedAuthor: item.ExternalQuotedAuthor,
		QuotedText:   item.ExternalQuotedText,
		QuotedURL:    item.ExternalQuotedURL,
		PublishedAt:  item.ExternalPublishedAt,
		AltText:      item.ExternalAltText,
	}
	// 仅当旧库缺少 ExternalPostText 时才从 Note 解析旧版 formatTweetNote 文本；
	// 已有结构化 ExternalPostText 的新库绝不被用户事后写的个人备注覆盖正文。
	if content.Text == "" && strings.TrimSpace(item.Note) != "" {
		parsed := parseLegacyTweetNote(item.Note)
		if content.AuthorName == "" {
			content.AuthorName = parsed.AuthorName
		}
		if content.AuthorHandle == "" {
			content.AuthorHandle = parsed.AuthorHandle
		}
		content.Text = parsed.Text
		if content.QuotedAuthor == "" {
			content.QuotedAuthor = parsed.QuotedAuthor
		}
		if content.QuotedText == "" {
			content.QuotedText = parsed.QuotedText
		}
		if content.QuotedURL == "" {
			content.QuotedURL = parsed.QuotedURL
		}
	}
	return content
}

// ExtractUserPostNote 返回 X 帖子上用户手动写入的补充备注；
// 若 Note 为空、或仍是自动入库生成的 formatTweetNote 脚手架（如「作者 (@handle)\n\n正文\n\n--- 引用 ---」），
// 则返回空串，确保新入库与重启重开后的编辑草稿和展示口径完全一致。
func ExtractUserPostNote(item AssetItem, post ExternalPostContent) string {
	raw := strings.TrimSpace(item.Note)
	if raw == "" {
		return ""
	}
	if !post.IsPost {
		return raw
	}
	// 旧库无结构化 ExternalPostText 时，Note 本身承载了原帖正文（已由 ParseExternalPost 解析展示），不重复作为个人备注。
	if strings.TrimSpace(item.ExternalPostText) == "" {
		return ""
	}
	// 与纯正文完全相同（或超长正文在 external_meta 截断后的前缀一致）视为未额外备注
	if postTextMatchesSnapshot(raw, post.Text) {
		return ""
	}
	// 识别同步入库时 formatTweetNote 拼出的作者+正文+引用脚手架，绝不把脚手架当作用户备注
	parsed := parseLegacyTweetNote(raw)
	if postTextMatchesSnapshot(parsed.Text, post.Text) &&
		(parsed.AuthorHandle == "" || strings.EqualFold(parsed.AuthorHandle, strings.TrimSpace(post.AuthorHandle))) &&
		(strings.TrimSpace(parsed.QuotedText) == "" || postTextMatchesSnapshot(parsed.QuotedText, post.QuotedText)) {
		return ""
	}
	return raw
}

// postTextMatchesSnapshot 判断 Note 中的文本是否与 external_meta 快照正文同源
// （兼容超长正文/引用在 external_meta 中按字节上限截断的场景，防止把整段脚手架误判为用户备注）。
func postTextMatchesSnapshot(candidate, snapshot string) bool {
	c := strings.TrimSpace(candidate)
	s := strings.TrimSpace(snapshot)
	if c == s {
		return true
	}
	if s == "" || len(c) <= len(s) {
		return false
	}
	// 仅当快照已接近截断阈值时启用前缀匹配（正文 8000B / 引用 2000B 留出 UTF-8 边界余量）
	return len(s) >= 1900 && strings.HasPrefix(c, s)
}

// ExtractGroupUserNote 返回组卡上用户手动写入的补充备注（封面优先，缺失时向同组成员查找）。
func ExtractGroupUserNote(group ItemGroup) string {
	post := ParseGroupPost(group)
	if note := ExtractUserPostNote(group.Cover, post); note != "" {
		return note
	}
	for _, m := range group.Members {
		if m.ID == group.Cover.ID {
			continue
		}
		if note := ExtractUserPostNote(m, post); note != "" {
			return note
		}
	}
	return ""
}

// parseLegacyTweetNote 还原旧版 browser-extension formatTweetNote 拼出的 note 文本：
// 「Name (@handle)\n\n正文\n\n--- 引用 @q ---\n引用正文\nURL」。任一分段缺失都安全降级为空串。
func parseLegacyTweetNote(note string) ExternalPostContent {
	trimmed := strings.TrimSpace(note)
	if trimmed == "" {
		return ExternalPostContent{}
	}
	mainPart, quotedPart := trimmed, ""
	if idx := strings.Index(trimmed, "\n\n--- 引用 "); idx >= 0 {
		mainPart = trimmed[:idx]
		quotedPart = trimmed[idx+2:]
	}

	var authorName, authorHandle, body string
	if idx := strings.Index(mainPart, "\n\n"); idx >= 0 {
		firstLine := mainPart[:idx]
		rest := strings.TrimSpace(mainPart[idx+2:])
		if m := legacyAuthorLinePattern.FindStringSubmatch(firstLine); m != nil {
			authorName = strings.TrimSpace(m[1])
			authorHandle = strings.TrimSpace(m[2])
			body = rest
		} else {
			body = strings.TrimSpace(mainPart)
		}
	} else if m := legacyAuthorLinePattern.FindStringSubmatch(mainPart); m != nil {
		authorName = strings.TrimSpace(m[1])
		authorHandle = strings.TrimSpace(m[2])
	} else {
		body = strings.TrimSpace(mainPart)
	}

	content := ExternalPostContent{AuthorName: authorName, AuthorHandle: authorHandle, Text: body}
	if quotedPart == "" {
		return content
	}
	m := legacyQuotedBlockPattern.FindStringSubmatch(quotedPart)
	if m == nil {
		return content
	}
	content.QuotedAuthor = strings.TrimSpace(m[1])
	lines := strings.Split(m[2], "\n")
	if n := len(lines); n > 0 {
		if last := strings.TrimSpace(lines[n-1]); looksLikeHTTPURL(last) {
			content.QuotedURL = last
			lines = lines[:n-1]
		}
	}
	content.QuotedText = strings.TrimSpace(strings.Join(lines, "\n"))
	return content
}

// looksLikeHTTPURL 判断字符串是否以 http(s):// 开头（用于从引用块尾行识别链接）。
func looksLikeHTTPURL(s string) bool {
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")
}

// ParseGroupPost 解析整张组卡的 X 帖子内容：以 group.Cover 为主，
// 任一字段缺失时按成员顺序从同组其他成员补齐（图文帖常见只有封面图带正文、其余图只带序号备注）。
func ParseGroupPost(group ItemGroup) ExternalPostContent {
	if !IsXPostGroup(group) {
		return ExternalPostContent{}
	}
	content := ParseExternalPost(group.Cover)
	content.IsPost = true
	for _, member := range group.Members {
		if content.AuthorName != "" && content.AuthorHandle != "" && content.Text != "" &&
			content.QuotedAuthor != "" && content.QuotedText != "" && content.QuotedURL != "" &&
			content.PublishedAt != "" && content.AltText != "" {
			break
		}
		mc := ParseExternalPost(member)
		if content.AuthorName == "" {
			content.AuthorName = mc.AuthorName
		}
		if content.AuthorHandle == "" {
			content.AuthorHandle = mc.AuthorHandle
		}
		if content.Text == "" {
			content.Text = mc.Text
		}
		if content.QuotedAuthor == "" {
			content.QuotedAuthor = mc.QuotedAuthor
		}
		if content.QuotedText == "" {
			content.QuotedText = mc.QuotedText
		}
		if content.QuotedURL == "" {
			content.QuotedURL = mc.QuotedURL
		}
		if content.PublishedAt == "" {
			content.PublishedAt = mc.PublishedAt
		}
		if content.AltText == "" {
			content.AltText = mc.AltText
		}
	}
	return content
}

// autoGeneratedXTitlePattern 匹配旧版机器生成的无信息量 X 标题：
// 「X-<handle>-<推文ID，雪花位数>(-<序号>)?(.<ext>)?」。推文 ID 要求 >=6 位数字，
// 避免误伤测试夹具里常见的 3~4 位短数字示例（真实 X 雪花 ID 均为 15~20 位）。
var autoGeneratedXTitlePattern = regexp.MustCompile(`(?i)^X-[^-]+-\d{6,}(?:-\d+)?(?:\.[a-z0-9]+)?$`)

// IsAutoGeneratedXTitle 判断标题是否为旧版机器生成的无信息量标题（去首尾空白后匹配）。
func IsAutoGeneratedXTitle(title string) bool {
	return autoGeneratedXTitlePattern.MatchString(strings.TrimSpace(title))
}

var (
	tcoURLPattern      = regexp.MustCompile(`https?://t\.co/\S+`)
	bareURLPattern     = regexp.MustCompile(`https?://\S+`)
	multiLineBreakRe   = regexp.MustCompile(`\n{2,}`)
	sentenceBoundaryRe = regexp.MustCompile(`[。！？\n]|[.!?](?:\s|$)`)
)

// normalizeSoftLineBreaks 把「段落间隔」（连续 2+ 换行）统一成单个换行留作句子边界标记，
// 单个换行视为纯展示性软换行直接拼接去掉——推文正文常见的手动软换行不应被当成断句点。
func normalizeSoftLineBreaks(s string) string {
	s = multiLineBreakRe.ReplaceAllString(s, "\x00")
	s = strings.ReplaceAll(s, "\n", "")
	return strings.ReplaceAll(s, "\x00", "\n")
}

// isDecorativeRune 判断字符是否属于可在标题首尾安全去除的装饰性符号（emoji、变体选择符等）。
func isDecorativeRune(r rune) bool {
	switch {
	case r >= 0x1F1E6 && r <= 0x1F1FF: // 旗帜
		return true
	case r >= 0x1F300 && r <= 0x1FAFF: // 大部分 emoji 区块
		return true
	case r >= 0x2600 && r <= 0x27BF: // 杂项符号与装饰符号
		return true
	case r == 0xFE0F || r == 0x200D: // 变体选择符 / ZWJ
		return true
	default:
		return false
	}
}

// stripDecoration 去除字符串首尾连续的装饰性符号与随附空白（如开头的 🎉、结尾的 😸）。
func stripDecoration(s string) string {
	runes := []rune(s)
	start := 0
	for start < len(runes) && (isDecorativeRune(runes[start]) || runes[start] == ' ') {
		start++
	}
	end := len(runes)
	for end > start && (isDecorativeRune(runes[end-1]) || runes[end-1] == ' ') {
		end--
	}
	return string(runes[start:end])
}

// firstSentence 取文本首句语义：遇换行、中文句末标点或英文句末标点停；
// 若首句过短（< 6 rune）且后面还有内容，则连上下一句再返回。
func firstSentence(s string) string {
	loc := sentenceBoundaryRe.FindStringIndex(s)
	if loc == nil {
		return strings.TrimSpace(s)
	}
	first := strings.TrimSpace(s[:loc[0]])
	if utf8.RuneCountInString(first) >= 6 || loc[1] >= len(s) {
		if first == "" {
			return strings.TrimSpace(s[loc[1]:])
		}
		return first
	}
	rest := s[loc[1]:]
	loc2 := sentenceBoundaryRe.FindStringIndex(rest)
	var second string
	if loc2 == nil {
		second = strings.TrimSpace(rest)
	} else {
		second = strings.TrimSpace(rest[:loc2[0]])
	}
	if second == "" {
		return first
	}
	connector := s[loc[0]:loc[1]]
	if connector == "\n" {
		connector = ""
	}
	return strings.TrimSpace(first + connector + second)
}

// truncateDisplayText 按字词边界截断到可读长度上限（含中文 ≤26 rune，纯英文/拉丁 ≤42 rune），
// 不截断 UTF-8、不从英文单词中间劈断，超限时补「…」。
func truncateDisplayText(s string) string {
	runes := []rune(s)
	budget := 42
	hasCJK := ContainsCJK(s)
	if hasCJK {
		budget = 26
	}
	if len(runes) <= budget {
		return s
	}
	cut := runes[:budget-1]
	if !hasCJK {
		for i := len(cut) - 1; i > 0; i-- {
			if cut[i] == ' ' {
				cut = cut[:i]
				break
			}
		}
	}
	return strings.TrimRight(string(cut), " ") + "…"
}

// ContainsCJK 判断字符串是否含中日韩文字（复用 IsCJKRune 的既有判定口径）。
func ContainsCJK(s string) bool {
	for _, r := range s {
		if IsCJKRune(r) {
			return true
		}
	}
	return false
}

// IsCJKRune 判断是否为中日韩统一表意文字或全角符号区段（字符级切分范围）。
func IsCJKRune(r rune) bool {
	switch {
	case r >= 0x2E80 && r <= 0x2FDF: // CJK 部首补充 / 康熙部首
		return true
	case r >= 0x3000 && r <= 0x303F: // CJK 标点
		return true
	case r >= 0x3040 && r <= 0x30FF: // 日文假名
		return true
	case r >= 0x3400 && r <= 0x4DBF: // CJK 扩展 A
		return true
	case r >= 0x4E00 && r <= 0x9FFF: // CJK 基本区
		return true
	case r >= 0xF900 && r <= 0xFAFF: // CJK 兼容表意
		return true
	case r >= 0xFF00 && r <= 0xFFEF: // 全角形式
		return true
	default:
		return false
	}
}

// titleFromText 把一段候选正文清洗、断句、截断成可用标题；清洗后无有效内容时返回空串，
// 调用方据此尝试下一个回退候选。
func titleFromText(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = tcoURLPattern.ReplaceAllString(s, "")
	s = bareURLPattern.ReplaceAllString(s, "")
	s = normalizeSoftLineBreaks(s)
	s = stripDecoration(s)
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = firstSentence(s)
	s = stripDecoration(strings.TrimSpace(s))
	if s == "" {
		return ""
	}
	return truncateDisplayText(s)
}

// fallbackPostTitle 在正文、引用、alt 文本、OCR 都提炼不出标题时兜底：
// 按媒体类型区分视频帖 / 图片帖 / 普通帖，有 handle 则带上 @handle。
func fallbackPostTitle(handle string, kind AssetKind, hasVideo bool, imageCount int) string {
	handle = strings.TrimSpace(handle)
	switch {
	case hasVideo:
		if handle != "" {
			return "@" + handle + " 的视频帖"
		}
		return "X 视频帖"
	case imageCount > 0 || kind == AssetKindImage:
		if handle != "" {
			return "@" + handle + " 的图片帖"
		}
		return "X 图片帖"
	default:
		if handle != "" {
			return "@" + handle + " 的帖子"
		}
		return "X 帖子"
	}
}

// SummarizeXPostTitle 按「原帖正文 → 引用推文正文 → alt 文本 → OCR 首行 → 兜底文案」的
// 回退优先级提炼一个干净、自然断句、长度受控的可读标题。
func SummarizeXPostTitle(post ExternalPostContent, ocrFallback string, kind AssetKind, hasVideo bool, imageCount int) string {
	for _, candidate := range []string{post.Text, post.QuotedText, post.AltText, ocrFallback} {
		if title := titleFromText(candidate); title != "" {
			return title
		}
	}
	return fallbackPostTitle(post.AuthorHandle, kind, hasVideo, imageCount)
}

// groupImageCount 统计组卡内图片成员数量（供标题回退文案判断「图片帖」用）。
func groupImageCount(group ItemGroup) int {
	count := 0
	for _, member := range group.Members {
		if member.Kind == AssetKindImage {
			count++
		}
	}
	return count
}

// firstGroupOCRLine 取组内成员 OCR 识字结果的首个非空首行，用于标题生成的最后一级回退。
func firstGroupOCRLine(group ItemGroup) string {
	for _, member := range group.Members {
		text := strings.TrimSpace(member.OCR.ExtractedText())
		if text == "" {
			continue
		}
		if idx := strings.IndexAny(text, "\r\n"); idx >= 0 {
			text = strings.TrimSpace(text[:idx])
		}
		if text != "" {
			return text
		}
	}
	return ""
}

// DisplayTitleForGroup 返回组卡的展示标题：用户手改过的标题（TitleLocked）永远原样返回；
// 非 X 帖子直接用封面标题；X 帖子若封面标题非空且不是旧版机器生成的无信息量标题
// （说明已是新摘要或用户手改过），直接用它；否则调用 SummarizeXPostTitle 现算一个摘要标题。
func DisplayTitleForGroup(group ItemGroup) string {
	if group.Cover.TitleLocked {
		return group.Cover.Title
	}
	if !IsXPostGroup(group) {
		return group.Cover.Title
	}
	title := group.Cover.Title
	if strings.TrimSpace(title) != "" && !IsAutoGeneratedXTitle(title) {
		return title
	}
	return SummarizeXPostTitle(ParseGroupPost(group), firstGroupOCRLine(group), group.Cover.Kind, group.HasVideo, groupImageCount(group))
}

// postContentFromSyncItem 在新入库时（条目尚未落库、无法用 AssetItem 的 External* 字段）
// 从 ExternalSyncItem 拼一份 ExternalPostContent，供标题生成复用同一套解析/摘要逻辑。
func postContentFromSyncItem(item ExternalSyncItem, altText string) ExternalPostContent {
	content := ExternalPostContent{
		IsPost:       true,
		AuthorName:   item.AuthorName,
		AuthorHandle: item.AuthorHandle,
		Text:         item.Text,
		PublishedAt:  item.CreatedAt,
		AltText:      altText,
	}
	if content.Text == "" && strings.TrimSpace(item.Note) != "" {
		parsed := parseLegacyTweetNote(item.Note)
		if content.AuthorName == "" {
			content.AuthorName = parsed.AuthorName
		}
		if content.AuthorHandle == "" {
			content.AuthorHandle = parsed.AuthorHandle
		}
		content.Text = parsed.Text
		content.QuotedAuthor = parsed.QuotedAuthor
		content.QuotedText = parsed.QuotedText
		content.QuotedURL = parsed.QuotedURL
	}
	if item.QuotedTweet != nil {
		if content.QuotedAuthor == "" {
			qa := strings.TrimSpace(item.QuotedTweet.AuthorName)
			if qa == "" {
				qa = strings.TrimSpace(item.QuotedTweet.AuthorHandle)
			}
			content.QuotedAuthor = qa
		}
		if content.QuotedText == "" {
			content.QuotedText = item.QuotedTweet.Text
		}
		if content.QuotedURL == "" {
			content.QuotedURL = item.QuotedTweet.URL
		}
	}
	return content
}

// GeneratedXPostTitle 尝试从一条待入库的 X 帖子同步条目生成摘要标题；
// 正文、引用正文、alt 文本都为空（提炼不出任何有意义内容）时返回空串，调用方应退回既有默认命名。
func GeneratedXPostTitle(item ExternalSyncItem, altText string) string {
	content := postContentFromSyncItem(item, altText)
	if content.Text == "" && content.QuotedText == "" && content.AltText == "" {
		return ""
	}
	hasVideo := strings.EqualFold(item.MediaType, "video") || strings.EqualFold(item.MediaType, "animated_gif") || len(item.MediaItems) > 0
	kind := AssetKindNote
	switch item.Kind {
	case "image":
		kind = AssetKindImage
	case "link":
		kind = AssetKindLink
	}
	return SummarizeXPostTitle(content, "", kind, hasVideo, 0)
}

// TruncateRunes 按 Unicode 码点上限截断字符串，超出部分补省略号。
func TruncateRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	return string(r[:maxRunes]) + "…"
}
