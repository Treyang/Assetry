package model

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

type externalMetaFacts struct {
	MediaIndex    *int                            `json:"media_index"`
	MediaType     string                          `json:"media_type"`
	MediaItems    []json.RawMessage               `json:"media_items"`
	AuthorName    string                          `json:"author_name"`
	AuthorHandle  string                          `json:"author_handle"`
	Text          string                          `json:"text"`
	CreatedAt     string                          `json:"created_at"`
	AltText       string                          `json:"alt_text"`
	QuotedTweet   *externalQuotedMetaFacts        `json:"quoted_tweet"`
	PosterURL     string                          `json:"poster_url"`
	TitleLocked   bool                            `json:"title_locked"`
	AITitleStatus string                          `json:"ai_title_status"`
	AITitleModel  string                          `json:"ai_title_model"`
	AITitleError  string                          `json:"ai_title_error"`
	AISummary     string                          `json:"ai_summary"`
	AIOutputs     map[string]externalAIOutputFact `json:"ai_outputs"`
}

type externalAIOutputFact struct {
	RuleName  string `json:"rule_name"`
	Text      string `json:"text"`
	Model     string `json:"model"`
	Format    string `json:"format"`
	UpdatedAt string `json:"updated_at"`
}

type externalQuotedMetaFacts struct {
	AuthorName   string `json:"author_name"`
	AuthorHandle string `json:"author_handle"`
	Text         string `json:"text"`
	URL          string `json:"url"`
}

func externalContentFacts(metaJSON string) externalMetaFacts {
	var facts externalMetaFacts
	if trimmed := strings.TrimSpace(metaJSON); trimmed != "" {
		_ = json.Unmarshal([]byte(trimmed), &facts)
	}
	return facts
}

// AttachExternalMetaFacts 从 external_meta 解析只读事实并回填至 AssetItem。
func AttachExternalMetaFacts(item *AssetItem, metaJSON string) {
	facts := externalContentFacts(metaJSON)
	item.ExternalAuthorName, item.ExternalAuthorHandle = facts.AuthorName, facts.AuthorHandle
	item.ExternalPostText, item.ExternalPublishedAt, item.ExternalAltText = facts.Text, facts.CreatedAt, facts.AltText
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
				RuleID: strings.TrimSpace(ruleID), RuleName: name, Text: text,
				Model: strings.TrimSpace(entry.Model), Format: strings.TrimSpace(entry.Format), UpdatedAt: strings.TrimSpace(entry.UpdatedAt),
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
	if q := facts.QuotedTweet; q != nil {
		item.ExternalQuotedAuthor = strings.TrimSpace(q.AuthorName)
		if item.ExternalQuotedAuthor == "" {
			item.ExternalQuotedAuthor = strings.TrimSpace(q.AuthorHandle)
		}
		item.ExternalQuotedText, item.ExternalQuotedURL = q.Text, q.URL
	}
}

func externalPosterURL(facts externalMetaFacts) string {
	if poster := strings.TrimSpace(facts.PosterURL); poster != "" {
		return poster
	}
	for _, raw := range facts.MediaItems {
		var one struct {
			PosterURL string `json:"poster_url"`
		}
		if json.Unmarshal(raw, &one) == nil && strings.TrimSpace(one.PosterURL) != "" {
			return strings.TrimSpace(one.PosterURL)
		}
	}
	return ""
}

func FirstMediaPosterURL(items []ExternalMediaItem) string {
	for _, item := range items {
		if poster := strings.TrimSpace(item.PosterURL); poster != "" {
			return poster
		}
	}
	return ""
}

func ExternalMediaFacts(externalID, metaJSON string) (int, bool) {
	mediaIndex := parseExternalMediaIndex(externalID)
	trimmed := strings.TrimSpace(metaJSON)
	if trimmed == "" {
		return mediaIndex, false
	}
	var facts externalMetaFacts
	if json.Unmarshal([]byte(trimmed), &facts) != nil {
		return mediaIndex, false
	}
	if mediaIndex < 0 && facts.MediaIndex != nil && *facts.MediaIndex >= 0 {
		mediaIndex = *facts.MediaIndex
	}
	mt := strings.ToLower(strings.TrimSpace(facts.MediaType))
	return mediaIndex, mt == "video" || mt == "animated_gif" || len(facts.MediaItems) > 0
}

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

// EncodeExternalMeta 序列化 external_meta 并按序瘦身至 ≤16 KB（克隆副本不改入参，保留 URL 字段）。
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
	for range 3 {
		shrunk := false
		for key, value := range work {
			text, ok := value.(string)
			if !ok || len(text) <= 64 || strings.HasSuffix(key, "_url") || key == "url" || strings.HasPrefix(text, "http://") || strings.HasPrefix(text, "https://") {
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
