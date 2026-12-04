// Package bridge 实现浏览器扩展与本机 assetry 之间的本地回环 HTTP 桥接。
//
// 职责边界：本包只做 HTTP 协议、来源/令牌校验、限流、请求体大小限制与参数校验，
// 绝不接触 SQLite 或 core.LibraryStore；业务写入由 UI 层实现的 Backend 在主线程完成。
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

// 桥接服务对外常量。
const (
	// DefaultPortStart 是本地桥接服务动态端口探测区间的起点，也是显式锁定时的默认端口。
	DefaultPortStart = 41627
	// DefaultPortEnd 是本地桥接服务动态端口探测区间的终点（含）。
	DefaultPortEnd = 41646
	// DefaultPort 是本地桥接服务默认监听的端口，等于动态区间起点。
	DefaultPort = DefaultPortStart
	// PortEnvVar 可覆盖默认端口（只影响本机端口，不改变只监听回环地址的策略）。
	PortEnvVar = "ASSETRY_BRIDGE_PORT"
	// ProtocolVersion 是 /v1/health 返回的协议版本。
	ProtocolVersion = "v1"
	// AppName 是 /v1/health 返回的应用标识。
	AppName = "assetry"

	// DefaultMaxJSONBytes 是 JSON 请求体上限（4 MB）。
	DefaultMaxJSONBytes int64 = 4 << 20
	// DefaultMaxImageBytes 是单张图片上限（50 MB）。
	DefaultMaxImageBytes int64 = 50 << 20
	// DefaultMultipartSlack 是 multipart 相对单图上限额外允许的协议开销。
	DefaultMultipartSlack int64 = 1 << 20

	// MaxCheckTweetIDs 是 check 接口单次允许的推文 ID 数。
	MaxCheckTweetIDs = 500
	// MaxSyncItems 是 sync 接口单批条目上限。
	MaxSyncItems = 200
	// MaxPairings 是同时保留的扩展配对数量上限（Chrome / Edge 各一也够用）。
	MaxPairings = 8
	// MaxClientNameRunes 是 client_name 的字符上限。
	MaxClientNameRunes = 64
	// MaxExternalIDRunes 是 external_id 的长度上限。
	MaxExternalIDRunes = 100

	// DefaultPairTimeout 是等待用户在主机窗口人工确认配对的最长时间。
	DefaultPairTimeout = 60 * time.Second
	// DefaultCallTimeout 是等待主线程完成业务调用的最长时间（超时返回 500）。
	DefaultCallTimeout = 30 * time.Second
	// DefaultStorageDeadline 是单次收图从开始写盘到提交的绝对写盘上限；
	// JSON 代下载请求的总上限为下载 30s + 写盘 30s，仍小于扩展侧 65s 超时。
	DefaultStorageDeadline = 30 * time.Second
	// DefaultRateLimitWindow 是失败尝试的统计窗口。
	DefaultRateLimitWindow = time.Minute
	// DefaultRateLimitFailures 是窗口内允许的失败尝试数，超过后返回 429。
	DefaultRateLimitFailures = 10
	// DefaultSyncDownloadBudget 是同一批 X 书签补图下载的总预算。
	DefaultSyncDownloadBudget = 20 * time.Second
	// DefaultSyncDeadline 是 sync 请求从收到起的绝对截止时间，必须小于扩展侧 60 秒超时。
	DefaultSyncDeadline = 50 * time.Second
	// SyncDownloadReserve 是给「下载完成后的主线程写库」预留的时间。
	SyncDownloadReserve = 8 * time.Second
)

// Error 携带 HTTP 状态码与错误码，供 handler 原样回给扩展。
// Message 必须是可直接展示给用户的中文说明。
type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

// Errorf 构造一条桥接业务错误。
func Errorf(status int, code, format string, args ...any) *Error {
	return &Error{Status: status, Code: code, Message: fmt.Sprintf(format, args...)}
}

// PairingRequest 是一次等待人工确认的配对请求。
type PairingRequest struct {
	ClientName  string
	ExtensionID string
}

// ClipRequest 是 /v1/items/clip 归一化后的请求（multipart 与 JSON 两种格式都落到这里）。
type ClipRequest struct {
	Kind       string
	URL        string
	SourceURL  string
	Title      string
	Note       string
	Body       string
	FileName   string
	ImageBytes []byte
	// Ctx 携带请求上下文（含浏览器扩展断开取消与写盘阶段截止时间）；nil 表示不额外限制。
	Ctx context.Context
}

// StatusPayload 是 /v1/status 的响应体，禁止包含绝对路径。
type StatusPayload struct {
	LibraryStatus string `json:"library_status"`
	LibraryName   string `json:"library_name"`
}

// QuotedTweet 是被引用推文的精简信息。
type QuotedTweet struct {
	URL          string `json:"url"`
	AuthorHandle string `json:"author_handle"`
	AuthorName   string `json:"author_name"`
	Text         string `json:"text"`
}

// MediaItem 是视频/GIF 等多媒体的精简信息。
type MediaItem struct {
	Type       string `json:"type"`
	PosterURL  string `json:"poster_url"`
	VideoURL   string `json:"video_url"`
	DurationMs int64  `json:"duration_ms"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
}

// SyncImage 是推文图片的原始载荷。DataBase64 由 handler 解码后清空，Bytes 交给主线程。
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

// SyncItem 是 X 书签同步里的单条推文卡片（字段与扩展 background.js 的载荷一一对应）。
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

	// ImageBytes 是 handler 解码后的图片字节；PrepareError 非空表示该条在桥接层就已失败。
	ImageBytes   []byte `json:"-"`
	PrepareError string `json:"-"`
}

// SyncBatch 是一批 X 书签同步请求。
type SyncBatch struct {
	Source     string
	FolderName string
	Tags       []string
	Items      []SyncItem
	// Ctx 带着整批的绝对截止时间（handler 收到请求时建立，扩展断开连接时也会结束）。
	// 业务层每开始处理一条前检查它，到点就不再开始新条目；nil 表示不限时。
	Ctx context.Context
}

// ItemError 描述单条同步失败的外部 ID 与中文原因。
type ItemError struct {
	ExternalID string `json:"external_id"`
	Message    string `json:"message"`
}

// SyncResult 是 /v1/x/bookmarks/sync 的响应体。
type SyncResult struct {
	Inserted int         `json:"inserted"`
	Updated  int         `json:"updated"`
	Skipped  int         `json:"skipped"`
	Failed   int         `json:"failed"`
	Errors   []ItemError `json:"errors"`
}

// Backend 是桥接服务需要的业务能力集合，由 UI 层在主线程实现。
//
// 每个方法都收到一个 *Call：UI 层必须用 call.Guard 包裹投递到主线程的闭包，
// 这样 handler 等待超时后置上取消标记，尚未开始执行的闭包就什么都不做（保证没写库）。
type Backend interface {
	// LibraryStatus 返回库状态与展示名（不含路径）。
	LibraryStatus(call *Call) (StatusPayload, error)
	// Clip 收容一条浏览器剪藏，返回新建条目 ID。
	Clip(call *Call, req ClipRequest) (string, error)
	// ExistingTweetIDs 返回已完整归档的推文 ID。
	ExistingTweetIDs(call *Call, tweetIDs []string) ([]string, error)
	// ExistingExternalIDs 返回给定 external_id 中已存在的部分（含软删除行），用于下载前去重。
	ExistingExternalIDs(call *Call, source string, externalIDs []string) ([]string, error)
	// SyncBookmarks 幂等写入一批 X 书签。
	SyncBookmarks(call *Call, batch SyncBatch) (SyncResult, error)
}

// PairApprover 由 UI 层实现：弹出主窗确认卡并阻塞等待用户拍板（最长 timeout）。
// 返回 false 表示用户拒绝、超时或应用正在退出。
type PairApprover interface {
	ApprovePairing(req PairingRequest, timeout time.Duration) bool
}

// PortFromEnv 解析 ASSETRY_BRIDGE_PORT；未设置时返回默认端口，非法值返回明确错误。
func PortFromEnv() (int, error) {
	raw := strings.TrimSpace(os.Getenv(PortEnvVar))
	if raw == "" {
		return DefaultPort, nil
	}
	port, err := strconv.Atoi(raw)
	if err != nil || port < 1024 || port > 65535 {
		return 0, fmt.Errorf("%s=%q 不是 1024~65535 之间的端口号", PortEnvVar, raw)
	}
	return port, nil
}

// ResolvePortFromEnv 解析 ASSETRY_BRIDGE_PORT：
// 未设置时返回 (0, false, nil)，表示走动态端口区间探测；
// 设置了合法 1024~65535 的端口时返回 (port, true, nil)，表示显式锁定；
// 设置了非法值时返回明确错误。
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

// statusText 返回 HTTP 状态码对应的中文短语（错误体里的 message 由调用方给）。
func statusText(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "参数错误"
	case http.StatusUnauthorized:
		return "未授权"
	case http.StatusForbidden:
		return "请求被拒绝"
	case http.StatusConflict:
		return "资源状态冲突"
	case http.StatusUnprocessableEntity:
		return "校验失败"
	case http.StatusLocked:
		return "资源只读"
	case http.StatusTooManyRequests:
		return "请求过于频繁"
	case http.StatusServiceUnavailable:
		return "服务不可用"
	default:
		return "内部错误"
	}
}
