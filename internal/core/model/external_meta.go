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

func AttachExternalMetaFacts(item *AssetItem, metaJSON string) {
	var facts externalMetaFacts
	if t := strings.TrimSpace(metaJSON); t != "" {
		_ = json.Unmarshal([]byte(t), &facts)
	}
	item.ExternalAuthorName, item.ExternalAuthorHandle = facts.AuthorName, facts.AuthorHandle
	item.ExternalPostText, item.ExternalPublishedAt, item.ExternalAltText = facts.Text, facts.CreatedAt, facts.AltText
	item.ExternalPosterURL, item.TitleLocked = externalPosterURL(facts), facts.TitleLocked
	item.AITitleStatus, item.AITitleModel, item.AITitleError, item.AISummary = strings.TrimSpace(facts.AITitleStatus), strings.TrimSpace(facts.AITitleModel), strings.TrimSpace(facts.AITitleError), strings.TrimSpace(facts.AISummary)
	item.AIOutputs = nil
	for ruleID, e := range facts.AIOutputs {
		if text := strings.TrimSpace(e.Text); text != "" {
			name := firstNonEmpty(strings.TrimSpace(e.RuleName), ruleID)
			item.AIOutputs = append(item.AIOutputs, AIRuleOutputRecord{
				RuleID: strings.TrimSpace(ruleID), RuleName: name, Text: text,
				Model: strings.TrimSpace(e.Model), Format: strings.TrimSpace(e.Format), UpdatedAt: strings.TrimSpace(e.UpdatedAt),
			})
		}
	}
	sort.Slice(item.AIOutputs, func(i, j int) bool {
		if item.AIOutputs[i].UpdatedAt != item.AIOutputs[j].UpdatedAt {
			return item.AIOutputs[i].UpdatedAt > item.AIOutputs[j].UpdatedAt
		}
		return item.AIOutputs[i].RuleID < item.AIOutputs[j].RuleID
	})
	if q := facts.QuotedTweet; q != nil {
		item.ExternalQuotedAuthor = firstNonEmpty(strings.TrimSpace(q.AuthorName), strings.TrimSpace(q.AuthorHandle))
		item.ExternalQuotedText, item.ExternalQuotedURL = q.Text, q.URL
	}
}

func externalPosterURL(facts externalMetaFacts) string {
	if p := strings.TrimSpace(facts.PosterURL); p != "" {
		return p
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
		if p := strings.TrimSpace(item.PosterURL); p != "" {
			return p
		}
	}
	return ""
}

func ExternalMediaFacts(externalID, metaJSON string) (int, bool) {
	idx := -1
	if cut := strings.LastIndex(externalID, "#"); cut >= 0 && cut < len(externalID)-1 {
		if n, err := strconv.Atoi(externalID[cut+1:]); err == nil && n >= 0 {
			idx = n
		}
	}
	var facts externalMetaFacts
	if t := strings.TrimSpace(metaJSON); t == "" || json.Unmarshal([]byte(t), &facts) != nil {
		return idx, false
	}
	if idx < 0 && facts.MediaIndex != nil && *facts.MediaIndex >= 0 {
		idx = *facts.MediaIndex
	}
	mt := strings.ToLower(strings.TrimSpace(facts.MediaType))
	return idx, mt == "video" || mt == "animated_gif" || len(facts.MediaItems) > 0
}

func EncodeExternalMeta(meta map[string]any) (string, error) {
	if len(meta) == 0 {
		return "", nil
	}
	marshal := func(m map[string]any) (string, bool, error) {
		b, err := json.Marshal(m)
		if err != nil {
			return "", false, fmt.Errorf("生成外部元信息失败: %w", err)
		}
		return string(b), len(b) <= ExternalMetaMaxBytes, nil
	}
	if s, ok, err := marshal(meta); err != nil || ok {
		return s, err
	}
	work := make(map[string]any, len(meta))
	for k, v := range meta {
		work[k] = v
	}
	for _, key := range []string{"media_items", "quoted_tweet", "alt_text"} {
		if _, has := work[key]; !has {
			continue
		}
		delete(work, key)
		if s, ok, err := marshal(work); err != nil || ok {
			return s, err
		}
	}
	for range 3 {
		shrunk := false
		for k, v := range work {
			text, ok := v.(string)
			if !ok || len(text) <= 64 || strings.HasSuffix(k, "_url") || k == "url" || strings.HasPrefix(text, "http://") || strings.HasPrefix(text, "https://") {
				continue
			}
			work[k], shrunk = TruncateUTF8Bytes([]byte(text), 64), true
		}
		if s, ok, err := marshal(work); err != nil || ok {
			return s, err
		}
		if !shrunk {
			break
		}
	}
	return "", fmt.Errorf("外部元信息超过 %d 字节上限，已拒绝写入该条", ExternalMetaMaxBytes)
}
