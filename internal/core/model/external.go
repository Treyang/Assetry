package model

import (
	"context"
	"fmt"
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
	Kind, URL, SourceURL, Title, Note, Body, FileName string
	ImageBytes                                        []byte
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
