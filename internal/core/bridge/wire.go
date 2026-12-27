package bridge

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultPortStart          = 41627
	DefaultPortEnd            = 41646
	DefaultPort               = DefaultPortStart
	PortEnvVar                = "ASSETRY_BRIDGE_PORT"
	ProtocolVersion           = "v1"
	AppName                   = "assetry"
	DefaultMaxJSONBytes       = int64(4 << 20)
	DefaultMaxImageBytes      = int64(50 << 20)
	DefaultMultipartSlack     = int64(1 << 20)
	MaxCheckTweetIDs          = 500
	MaxSyncItems              = 200
	MaxPairings               = 8
	MaxClientNameRunes        = 64
	MaxExternalIDRunes        = 100
	DefaultPairTimeout        = 60 * time.Second
	DefaultCallTimeout        = 30 * time.Second
	DefaultStorageDeadline    = 30 * time.Second
	DefaultRateLimitWindow    = time.Minute
	DefaultRateLimitFailures  = 10
	DefaultSyncDownloadBudget = 20 * time.Second
	DefaultSyncDeadline       = 50 * time.Second
	SyncDownloadReserve       = 8 * time.Second
)

type Error struct {
	Status        int
	Code, Message string
}

func (e *Error) Error() string { return e.Message }
func Errorf(status int, code, format string, args ...any) *Error {
	return &Error{Status: status, Code: code, Message: fmt.Sprintf(format, args...)}
}

type PairingRequest struct{ ClientName, ExtensionID string }
type ClipRequest struct {
	Kind, URL, SourceURL, Title, Note, Body, FileName string
	ImageBytes                                        []byte
	Ctx                                               context.Context
}
type PlatformEntry struct {
	ID          string   `json:"id"`
	Label       string   `json:"label"`
	Hosts       []string `json:"hosts"`
	BookmarkURL string   `json:"bookmark_url,omitempty"`
}
type StatusPayload struct {
	LibraryStatus string          `json:"library_status"`
	LibraryName   string          `json:"library_name"`
	Platforms     []PlatformEntry `json:"platforms,omitempty"`
}
type QuotedTweet struct {
	URL          string `json:"url"`
	AuthorHandle string `json:"author_handle"`
	AuthorName   string `json:"author_name"`
	Text         string `json:"text"`
}
type MediaItem struct {
	Type       string `json:"type"`
	PosterURL  string `json:"poster_url"`
	VideoURL   string `json:"video_url"`
	DurationMs int64  `json:"duration_ms"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
}
type SyncImage struct {
	URL           string `json:"url"`
	FallbackURL   string `json:"fallback_url"`
	MIMEType      string `json:"mime_type"`
	Filename      string `json:"filename"`
	Size          int64  `json:"size"`
	Width         int    `json:"width"`
	Height        int    `json:"height"`
	AltText       string `json:"alt_text"`
	DataBase64    string `json:"data_base64"`
	InlineOmitted bool   `json:"inline_omitted"`
}
type SyncItem struct {
	ExternalSource string       `json:"external_source"`
	ExternalID     string       `json:"external_id"`
	TweetID        string       `json:"tweet_id"`
	Kind           string       `json:"kind"`
	Name           string       `json:"name"`
	Text           string       `json:"text"`
	Note           string       `json:"note"`
	URL            string       `json:"url"`
	AuthorHandle   string       `json:"author_handle"`
	AuthorName     string       `json:"author_name"`
	CreatedAt      string       `json:"created_at"`
	CreatedAtMs    int64        `json:"created_at_ms"`
	QuotedTweet    *QuotedTweet `json:"quoted_tweet"`
	FolderName     string       `json:"folder_name"`
	Tags           []string     `json:"tags"`
	MediaIndex     *int         `json:"media_index"`
	MediaTotal     int          `json:"media_total"`
	MediaType      string       `json:"media_type"`
	PosterURL      string       `json:"poster_url"`
	VideoURL       string       `json:"video_url"`
	MediaItems     []MediaItem  `json:"media_items"`
	Image          *SyncImage   `json:"image"`
	ImageBytes     []byte       `json:"-"`
	PrepareError   string       `json:"-"`
}
type SyncBatch struct {
	Source, FolderName string
	Tags               []string
	Items              []SyncItem
	Ctx                context.Context
}
type ItemError struct {
	ExternalID string `json:"external_id"`
	Message    string `json:"message"`
}
type SyncResult struct {
	Inserted int         `json:"inserted"`
	Updated  int         `json:"updated"`
	Skipped  int         `json:"skipped"`
	Failed   int         `json:"failed"`
	Errors   []ItemError `json:"errors"`
}
type Backend interface {
	LibraryStatus(call *Call) (StatusPayload, error)
	Clip(call *Call, req ClipRequest) (string, error)
	ExistingTweetIDs(call *Call, tweetIDs []string) ([]string, error)
	ExistingExternalIDs(call *Call, source string, externalIDs []string) ([]string, error)
	SyncBookmarks(call *Call, batch SyncBatch) (SyncResult, error)
}
type PairApprover interface {
	ApprovePairing(req PairingRequest, timeout time.Duration) bool
}

func PortFromEnv() (int, error) {
	port, explicit, err := ResolvePortFromEnv()
	if err != nil || !explicit {
		return DefaultPort, err
	}
	return port, nil
}
func ResolvePortFromEnv() (int, bool, error) {
	raw := strings.TrimSpace(os.Getenv(PortEnvVar))
	if raw == "" {
		return 0, false, nil
	}
	port, err := strconv.Atoi(raw)
	if err != nil || port < 1024 || port > 65535 {
		return 0, false, fmt.Errorf("%s=%q 不是 1024~65535 之间的端口号", PortEnvVar, raw)
	}
	return port, true, nil
}

var httpStatusTexts = map[int]string{http.StatusBadRequest: "参数错误", http.StatusUnauthorized: "未授权", http.StatusForbidden: "请求被拒绝", http.StatusConflict: "资源状态冲突", http.StatusUnprocessableEntity: "校验失败", http.StatusLocked: "资源只读", http.StatusTooManyRequests: "请求过于频繁", http.StatusServiceUnavailable: "服务不可用"}

func statusText(status int) string {
	if t, ok := httpStatusTexts[status]; ok {
		return t
	}
	return "内部错误"
}
