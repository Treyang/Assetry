package model

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

const (
	ExternalSourceBrowserClip   = "browser_clip"
	ExternalSourceXBookmark     = "x_bookmark"
	ExternalMetaMaxBytes        = 16 * 1024
	ExternalTagMaxRunes         = 64
	ExternalTagsMaxCount        = 10
	ExternalSyncDeadlineMessage = "桌面端处理超时，本次未写入，下次同步会重试"
)

type BridgeLibraryStatus string

const (
	BridgeLibraryReady        BridgeLibraryStatus = "ready"
	BridgeLibraryUnmounted    BridgeLibraryStatus = "unmounted"
	BridgeLibraryReadOnly     BridgeLibraryStatus = "read_only"
	BridgeLibraryDisconnected BridgeLibraryStatus = "disconnected"
)

type ExternalErrorKind int

const (
	ExternalErrorInvalidInput ExternalErrorKind = iota
	ExternalErrorUnmounted
	ExternalErrorReadOnly
	ExternalErrorDisconnected
	ExternalErrorImageBytesRequired
	ExternalErrorDatabase
)

type ExternalError struct {
	Kind    ExternalErrorKind
	Message string
}

func (e *ExternalError) Error() string { return e.Message }
func ExternalErrorf(kind ExternalErrorKind, format string, args ...any) *ExternalError {
	return &ExternalError{Kind: kind, Message: fmt.Sprintf(format, args...)}
}

type ExternalExistingState struct{ Exists, SoftDeleted bool }
type ExternalClipInput struct {
	Destination                                                                         string
	Tags                                                                                []string
	Kind, URL, SourceURL, Title, Note, Body, FileName, ExternalID, PosterURL, MediaType string
	ImageBytes                                                                          []byte
}

// ValidateDestination 保留旧客户端未指定归属时的分流规则。
func (in ExternalClipInput) ValidateDestination() error {
	if in.Destination != "" {
		switch strings.ToLower(strings.TrimSpace(in.Kind)) {
		case "image":
			if u, ok := ParseHTTPURL(strings.TrimSpace(in.URL)); !ok || u.User != nil {
				return ExternalErrorf(ExternalErrorInvalidInput, "媒体缺少有效的原始地址")
			}
		case "video":
			// 收藏夹不下载视频文件，允许仅带网页原链接与封面地址作为链接卡入库。
			if in.Destination == "collection" {
				if u, ok := ParseHTTPURL(strings.TrimSpace(firstNonEmpty(in.SourceURL, in.URL))); !ok || u.User != nil {
					return ExternalErrorf(ExternalErrorInvalidInput, "视频收藏缺少有效的网页原链接")
				}
			} else if u, ok := ParseHTTPURL(strings.TrimSpace(in.URL)); !ok || u.User != nil {
				return ExternalErrorf(ExternalErrorInvalidInput, "媒体缺少有效的原始地址")
			}
		case "link":
			if in.Destination != "collection" {
				return ExternalErrorf(ExternalErrorInvalidInput, "内容收集仅支持图片、视频或正文")
			}
			if u, ok := ParseHTTPURL(strings.TrimSpace(firstNonEmpty(in.URL, in.SourceURL))); !ok || u.User != nil {
				return ExternalErrorf(ExternalErrorInvalidInput, "链接收藏缺少有效的网页原链接")
			}
		case "note":
		default:
			return ExternalErrorf(ExternalErrorInvalidInput, "内容收集仅支持图片、视频或正文")
		}
	}
	switch in.Destination {
	case "", "asset":
		return nil
	case "collection":
		if PlatformForURL(in.SourceURL) != "" {
			return nil
		}
		return ExternalErrorf(ExternalErrorInvalidInput, "当前网址未匹配已启用的收藏平台")
	default:
		return ExternalErrorf(ExternalErrorInvalidInput, "不支持的收集位置")
	}
}

type ExternalQuotedTweet struct{ URL, AuthorHandle, AuthorName, Text string }
type ExternalMediaItem struct {
	Type, PosterURL, VideoURL string
	DurationMs                int64
	Width, Height             int
}
type ExternalImageInput struct {
	URL, FallbackURL, MIMEType, FileName, AltText string
	Size                                          int64
	Width, Height                                 int
	Bytes                                         []byte
}
type ExternalSyncItem struct {
	ExternalID, TweetID, Kind, Name, Text, Note, URL, AuthorHandle, AuthorName, CreatedAt string
	CreatedAtMs                                                                           int64
	QuotedTweet                                                                           *ExternalQuotedTweet
	FolderName                                                                            string
	Tags                                                                                  []string
	MediaIndex                                                                            *int
	MediaTotal                                                                            int
	MediaType, PosterURL, VideoURL                                                        string
	MediaItems                                                                            []ExternalMediaItem
	Image                                                                                 *ExternalImageInput
	PrepareError                                                                          string
}
type ExternalSyncBatch struct {
	Source, FolderName string
	Tags               []string
	Items              []ExternalSyncItem
	Ctx                context.Context
}
type ExternalSyncItemError struct{ ExternalID, Message string }
type ExternalSyncReport struct {
	Inserted, Updated, Skipped, Failed int
	Errors                             []ExternalSyncItemError
}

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
			item.AIOutputs = append(item.AIOutputs, AIRuleOutputRecord{RuleID: strings.TrimSpace(ruleID), RuleName: name, Text: text, Model: strings.TrimSpace(e.Model), Format: strings.TrimSpace(e.Format), UpdatedAt: strings.TrimSpace(e.UpdatedAt)})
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
