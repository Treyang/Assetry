package model

import (
	"context"
	"fmt"
)

// 外部来源标识（写入 items.external_source）。
const (
	ExternalSourceBrowserClip = "browser_clip"
	ExternalSourceXBookmark   = "x_bookmark"
)

// ExternalMetaMaxBytes 是 items.external_meta 允许的最大 JSON 字节数。
const ExternalMetaMaxBytes = 16 * 1024

// 外部条目标签约束：单个标签最多 64 字，单条最多 10 个标签。
const (
	ExternalTagMaxRunes  = 64
	ExternalTagsMaxCount = 10
)

// BridgeLibraryStatus 是桥接服务对外暴露的库状态（只给状态，不含任何路径）。
type BridgeLibraryStatus string

const (
	BridgeLibraryReady        BridgeLibraryStatus = "ready"
	BridgeLibraryUnmounted    BridgeLibraryStatus = "unmounted"
	BridgeLibraryReadOnly     BridgeLibraryStatus = "read_only"
	BridgeLibraryDisconnected BridgeLibraryStatus = "disconnected"
)

// ExternalErrorKind 描述外部入库失败的业务原因，由桥接层映射成对应 HTTP 状态码。
type ExternalErrorKind int

const (
	// ExternalErrorInvalidInput 参数不合法（400）。
	ExternalErrorInvalidInput ExternalErrorKind = iota
	// ExternalErrorUnmounted 尚未挂载资产库（409）。
	ExternalErrorUnmounted
	// ExternalErrorReadOnly 库处于只读保护（423）。
	ExternalErrorReadOnly
	// ExternalErrorDisconnected 库路径失联（503）。
	ExternalErrorDisconnected
	// ExternalErrorImageBytesRequired 图片条目没有图片字节（422）。
	ExternalErrorImageBytesRequired
	// ExternalErrorDatabase 数据库级错误（500）。
	ExternalErrorDatabase
)

// ExternalError 是外部入库路径唯一会返回的错误类型，Message 恒为可直接展示的中文说明。
type ExternalError struct {
	Kind    ExternalErrorKind
	Message string
}

func (e *ExternalError) Error() string { return e.Message }

// ExternalErrorf 构造一条带业务原因的外部入库错误。
func ExternalErrorf(kind ExternalErrorKind, format string, args ...any) *ExternalError {
	return &ExternalError{Kind: kind, Message: fmt.Sprintf(format, args...)}
}

// ExternalExistingState 描述主线程批量去重时查到的外部条目存在状态。
type ExternalExistingState struct {
	Exists      bool
	SoftDeleted bool
}

// ExternalClipInput 描述一次来自浏览器扩展的通用收集请求；图片字节由桥接层解码后传入。
type ExternalClipInput struct {
	// Kind 只能是 link / note / image。
	Kind string
	// URL 是链接地址；图片条目里是图片直链。
	URL string
	// SourceURL 是来源网页地址。
	SourceURL string
	// Title 是标题（图片条目可为空，空则用文件名主干）。
	Title string
	// Note 是备注列内容。
	Note string
	// Body 是 note 条目的正文。
	Body string
	// FileName 是图片条目提交的文件名（会被消毒，客户端无法用它指定路径）。
	FileName string
	// ImageBytes 是图片原始字节。
	ImageBytes []byte
}

// ExternalQuotedTweet 是被引用推文的精简信息。
type ExternalQuotedTweet struct {
	URL          string
	AuthorHandle string
	AuthorName   string
	// Text 是被引用推文的正文；旧版本只并入 note、不单独传，可能为空，核心层安全降级处理。
	Text string
}

// ExternalMediaItem 是视频/GIF 等多媒体的精简信息。
type ExternalMediaItem struct {
	Type       string
	PosterURL  string
	VideoURL   string
	DurationMs int64
	Width      int
	Height     int
}

// ExternalImageInput 是一条推文图片的原始数据。
type ExternalImageInput struct {
	URL         string
	FallbackURL string
	MIMEType    string
	FileName    string
	AltText     string
	Size        int64
	Width       int
	Height      int
	// Bytes 是桥接层解码后的图片字节；为空表示扩展没拿到图片（inline_omitted 或下载失败）。
	Bytes []byte
}

// ExternalSyncItem 是 X 书签同步里的单条推文卡片。
type ExternalSyncItem struct {
	ExternalID   string
	TweetID      string
	Kind         string
	Name         string
	Text         string
	Note         string
	URL          string
	AuthorHandle string
	AuthorName   string
	CreatedAt    string
	CreatedAtMs  int64
	QuotedTweet  *ExternalQuotedTweet
	FolderName   string
	Tags         []string
	MediaIndex   *int
	MediaTotal   int
	MediaType    string
	PosterURL    string
	VideoURL     string
	MediaItems   []ExternalMediaItem
	Image        *ExternalImageInput
	// PrepareError 由桥接层填写（如 base64 解码失败）：该条直接计 failed，不进库。
	PrepareError string
}

// ExternalSyncBatch 是一批 X 书签同步请求。
type ExternalSyncBatch struct {
	Source     string
	FolderName string
	Tags       []string
	Items      []ExternalSyncItem
	// Ctx 带着整批的截止时间：每开始处理一条前检查，到点就不再开始新条目；nil 表示不限时。
	Ctx context.Context
}

// ExternalSyncDeadlineMessage 是截止时间到了、还没开始处理的条目的失败原因。
// 文案与桥接层 syncDeadlineMessage 保持一致，扩展看到的提示才统一。
const ExternalSyncDeadlineMessage = "桌面端处理超时，本次未写入，下次同步会重试"

// ExternalSyncItemError 描述单条同步失败的外部 ID 与中文原因。
type ExternalSyncItemError struct {
	ExternalID string
	Message    string
}

// ExternalSyncReport 是一批同步的汇总结果。
type ExternalSyncReport struct {
	Inserted int
	Updated  int
	Skipped  int
	Failed   int
	Errors   []ExternalSyncItemError
}
