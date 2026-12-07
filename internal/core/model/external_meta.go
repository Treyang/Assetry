package model

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// externalMetaFacts 是 external_meta 里与媒体口径、X 帖子内容、视频封面、AI 标题相关的字段子集
// （V2 列，零结构变更）。
type externalMetaFacts struct {
	MediaIndex   *int                     `json:"media_index"`
	MediaType    string                   `json:"media_type"`
	MediaItems   []json.RawMessage        `json:"media_items"`
	AuthorName   string                   `json:"author_name"`
	AuthorHandle string                   `json:"author_handle"`
	Text         string                   `json:"text"`
	CreatedAt    string                   `json:"created_at"`
	AltText      string                   `json:"alt_text"`
	QuotedTweet  *externalQuotedMetaFacts `json:"quoted_tweet"`
	// PosterURL 是视频帖 / 动图帖的轻封面图地址；旧版扩展也可能只把它放在 media_items[0]。
	PosterURL string `json:"poster_url"`
	// 以下字段承载「手改标题锁定」、AI 标题与概要及规则产出（零迁移，全部落在已有 JSON 列里）。
	TitleLocked   bool                            `json:"title_locked"`
	AITitleStatus string                          `json:"ai_title_status"`
	AITitleModel  string                          `json:"ai_title_model"`
	AITitleError  string                          `json:"ai_title_error"`
	AISummary     string                          `json:"ai_summary"`
	AIOutputs     map[string]externalAIOutputFact `json:"ai_outputs"`
}

// externalAIOutputFact 是 external_meta.ai_outputs[rule_id] 的字段子集。
type externalAIOutputFact struct {
	RuleName  string `json:"rule_name"`
	Text      string `json:"text"`
	Model     string `json:"model"`
	Format    string `json:"format"`
	UpdatedAt string `json:"updated_at"`
}

// externalMediaPoster 是 media_items 里单条媒体的封面字段子集。
type externalMediaPoster struct {
	PosterURL string `json:"poster_url"`
}

// externalQuotedMetaFacts 是 external_meta.quoted_tweet 的字段子集。
type externalQuotedMetaFacts struct {
	AuthorName   string `json:"author_name"`
	AuthorHandle string `json:"author_handle"`
	Text         string `json:"text"`
	URL          string `json:"url"`
}

// externalContentFacts 从 external_meta 解析 X 帖子结构化内容只读事实；JSON 异常或空时安全返回零值，
// 不影响条目可用性。
func externalContentFacts(metaJSON string) externalMetaFacts {
	trimmed := strings.TrimSpace(metaJSON)
	if trimmed == "" {
		return externalMetaFacts{}
	}
	var facts externalMetaFacts
	if err := json.Unmarshal([]byte(trimmed), &facts); err != nil {
		return externalMetaFacts{}
	}
	return facts
}

// AttachExternalMetaFacts 把 externalMetaFacts 解析出的字段回填到 AssetItem 的只读事实列。
func AttachExternalMetaFacts(item *AssetItem, metaJSON string) {
	facts := externalContentFacts(metaJSON)
	item.ExternalAuthorName = facts.AuthorName
	item.ExternalAuthorHandle = facts.AuthorHandle
	item.ExternalPostText = facts.Text
	item.ExternalPublishedAt = facts.CreatedAt
	item.ExternalAltText = facts.AltText
	item.ExternalPosterURL = externalPosterURL(facts)
	item.TitleLocked = facts.TitleLocked
	item.AITitleStatus = strings.TrimSpace(facts.AITitleStatus)
	item.AITitleModel = strings.TrimSpace(facts.AITitleModel)
	item.AITitleError = strings.TrimSpace(facts.AITitleError)
	item.AISummary = strings.TrimSpace(facts.AISummary)
	if len(facts.AIOutputs) > 0 {
		records := make([]AIRuleOutputRecord, 0, len(facts.AIOutputs))
		for ruleID, entry := range facts.AIOutputs {
			text := strings.TrimSpace(entry.Text)
			if text == "" {
				continue
			}
			name := strings.TrimSpace(entry.RuleName)
			if name == "" {
				name = ruleID
			}
			records = append(records, AIRuleOutputRecord{
				RuleID:    strings.TrimSpace(ruleID),
				RuleName:  name,
				Text:      text,
				Model:     strings.TrimSpace(entry.Model),
				Format:    strings.TrimSpace(entry.Format),
				UpdatedAt: strings.TrimSpace(entry.UpdatedAt),
			})
		}
		sort.Slice(records, func(i, j int) bool {
			if records[i].UpdatedAt != records[j].UpdatedAt {
				return records[i].UpdatedAt > records[j].UpdatedAt
			}
			return records[i].RuleID < records[j].RuleID
		})
		item.AIOutputs = records
	} else {
		item.AIOutputs = nil
	}
	if facts.QuotedTweet == nil {
		return
	}
	quotedAuthor := strings.TrimSpace(facts.QuotedTweet.AuthorName)
	if quotedAuthor == "" {
		quotedAuthor = strings.TrimSpace(facts.QuotedTweet.AuthorHandle)
	}
	item.ExternalQuotedAuthor = quotedAuthor
	item.ExternalQuotedText = facts.QuotedTweet.Text
	item.ExternalQuotedURL = facts.QuotedTweet.URL
}

// externalPosterURL 取视频帖 / 动图帖的轻封面图地址：优先顶层 poster_url，
// 缺失时回退 media_items 里首个带 poster_url 的媒体。
func externalPosterURL(facts externalMetaFacts) string {
	if poster := strings.TrimSpace(facts.PosterURL); poster != "" {
		return poster
	}
	for _, raw := range facts.MediaItems {
		var one externalMediaPoster
		if err := json.Unmarshal(raw, &one); err != nil {
			continue
		}
		if poster := strings.TrimSpace(one.PosterURL); poster != "" {
			return poster
		}
	}
	return ""
}

// FirstMediaPosterURL 从同步请求的媒体明细里取首个非空封面地址（视频帖 / 动图帖入库时判断是否需要排队拉封面）。
func FirstMediaPosterURL(items []ExternalMediaItem) string {
	for _, item := range items {
		if poster := strings.TrimSpace(item.PosterURL); poster != "" {
			return poster
		}
	}
	return ""
}

// ExternalMediaFacts 从 external_id 与 external_meta 解析组卡需要的媒体事实：
// MediaIndex（未指定时为 -1）与是否含视频 / 动图媒体（media_type 或 media_items）。
func ExternalMediaFacts(externalID, metaJSON string) (int, bool) {
	mediaIndex := parseExternalMediaIndex(externalID)
	trimmed := strings.TrimSpace(metaJSON)
	if trimmed == "" {
		return mediaIndex, false
	}
	var facts externalMetaFacts
	if err := json.Unmarshal([]byte(trimmed), &facts); err != nil {
		// external_meta 坏掉不影响条目可用性：只退化成「无序号、无视频信息」
		return mediaIndex, false
	}
	if mediaIndex < 0 && facts.MediaIndex != nil && *facts.MediaIndex >= 0 {
		mediaIndex = *facts.MediaIndex
	}
	mediaType := strings.ToLower(strings.TrimSpace(facts.MediaType))
	hasVideo := mediaType == "video" || mediaType == "animated_gif" || len(facts.MediaItems) > 0
	return mediaIndex, hasVideo
}

// parseExternalMediaIndex 从 <tid>#<n> 形式的 external_id 解析媒体序号；无法解析返回 -1。
func parseExternalMediaIndex(externalID string) int {
	cut := strings.LastIndex(externalID, "#")
	if cut < 0 || cut == len(externalID)-1 {
		return -1
	}
	index, err := strconv.Atoi(externalID[cut+1:])
	if err != nil || index < 0 {
		return -1
	}
	return index
}

// EncodeExternalMeta 序列化 external_meta 并守住 16 KB 上限：
// 超限时按「媒体明细 → 引用推文 → alt 文本 → 字符串截断」的顺序瘦身，瘦不下来就明确报错。
func EncodeExternalMeta(meta map[string]any) (string, error) {
	if len(meta) == 0 {
		return "", nil
	}
	data, err := json.Marshal(meta)
	if err != nil {
		return "", fmt.Errorf("生成外部元信息失败: %w", err)
	}
	if len(data) <= ExternalMetaMaxBytes {
		return string(data), nil
	}
	// 克隆副本再瘦身，绝不原地修改调用方传入的 map
	work := make(map[string]any, len(meta))
	for k, v := range meta {
		work[k] = v
	}
	for _, key := range []string{"media_items", "quoted_tweet", "alt_text"} {
		if _, ok := work[key]; !ok {
			continue
		}
		delete(work, key)
		if data, err = json.Marshal(work); err != nil {
			return "", fmt.Errorf("生成外部元信息失败: %w", err)
		}
		if len(data) <= ExternalMetaMaxBytes {
			return string(data), nil
		}
	}
	for round := 0; round < 3; round++ {
		shrunk := false
		for key, value := range work {
			text, ok := value.(string)
			if !ok || len(text) <= 64 {
				continue
			}
			// 保护 URL 字段不被截断破坏（仅截断非 URL 长文本）
			if strings.HasSuffix(key, "_url") || key == "url" || strings.HasPrefix(text, "http://") || strings.HasPrefix(text, "https://") {
				continue
			}
			work[key] = TruncateUTF8Bytes([]byte(text), 64)
			shrunk = true
		}
		if data, err = json.Marshal(work); err != nil {
			return "", fmt.Errorf("生成外部元信息失败: %w", err)
		}
		if len(data) <= ExternalMetaMaxBytes {
			return string(data), nil
		}
		if !shrunk {
			break
		}
	}
	return "", fmt.Errorf("外部元信息超过 %d 字节上限，已拒绝写入该条", ExternalMetaMaxBytes)
}
