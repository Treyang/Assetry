package model

import (
	"context"
	"fmt"
)

const (
	ExternalSourceBrowserClip = "browser_clip"
	ExternalSourceXBookmark   = "x_bookmark"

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

type ExternalExistingState struct {
	Exists      bool
	SoftDeleted bool
}

type ExternalClipInput struct {
	Kind       string
	URL        string
	SourceURL  string
	Title      string
	Note       string
	Body       string
	FileName   string
	ImageBytes []byte
}

type ExternalQuotedTweet struct {
	URL          string
	AuthorHandle string
	AuthorName   string
	Text         string
}

type ExternalMediaItem struct {
	Type       string
	PosterURL  string
	VideoURL   string
	DurationMs int64
	Width      int
	Height     int
}

type ExternalImageInput struct {
	URL         string
	FallbackURL string
	MIMEType    string
	FileName    string
	AltText     string
	Size        int64
	Width       int
	Height      int
	Bytes       []byte
}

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
	PrepareError string
}

type ExternalSyncBatch struct {
	Source     string
	FolderName string
	Tags       []string
	Items      []ExternalSyncItem
	Ctx        context.Context
}

type ExternalSyncItemError struct {
	ExternalID string
	Message    string
}

type ExternalSyncReport struct {
	Inserted int
	Updated  int
	Skipped  int
	Failed   int
	Errors   []ExternalSyncItemError
}
