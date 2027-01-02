package model

import (
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

type AssetKind string

const (
	AssetKindImage, AssetKindVideo, AssetKindAudio, AssetKindPDF   AssetKind = "image", "video", "audio", "pdf"
	AssetKindDoc, AssetKindCode, AssetKindText, AssetKindWeb       AssetKind = "doc", "code", "text", "web"
	AssetKindArchive, AssetKindLink, AssetKindNote, AssetKindOther AssetKind = "archive", "link", "note", "other"
)

func AllAssetKinds() []AssetKind {
	return []AssetKind{AssetKindImage, AssetKindText, AssetKindLink, AssetKindNote, AssetKindVideo, AssetKindAudio, AssetKindPDF, AssetKindDoc, AssetKindCode, AssetKindWeb, AssetKindArchive, AssetKindOther}
}

var assetKindNames = map[AssetKind]string{AssetKindImage: "图片", AssetKindVideo: "视频", AssetKindAudio: "音频", AssetKindPDF: "PDF", AssetKindDoc: "文档", AssetKindCode: "代码", AssetKindText: "文本", AssetKindWeb: "网页", AssetKindArchive: "压缩包", AssetKindLink: "链接", AssetKindNote: "笔记"}

func (k AssetKind) DisplayName() string { return mapOr(assetKindNames, k, "其他") }
func (k AssetKind) ShortLabel() string  { return mapOr(assetKindNames, k, "素材") }
func AssetKindFromFileExt(ext string) AssetKind {
	switch strings.ToLower(ext) {
	case ".png", ".jpg", ".jpeg", ".jpe", ".jfif", ".webp", ".heic", ".heif", ".tiff", ".tif", ".gif", ".bmp", ".avif", ".svg", ".tga", ".ico", ".icns", ".jxl", ".exr", ".hdr", ".hif", ".arw", ".cr2", ".cr3", ".crw", ".dng", ".erf", ".mrw", ".nef", ".nrw", ".orf", ".pef", ".raf", ".raw", ".rw2", ".sr2", ".srw", ".x3f", ".3fr":
		return AssetKindImage
	case ".mp4", ".mov", ".m4v", ".mkv", ".webm", ".avi", ".mpg", ".mpeg", ".mts", ".m2ts", ".wmv", ".flv", ".3gp", ".f4v":
		return AssetKindVideo
	case ".mp3", ".wav", ".m4a", ".aac", ".flac", ".ogg", ".opus", ".aif", ".aiff":
		return AssetKindAudio
	case ".pdf":
		return AssetKindPDF
	case ".doc", ".docx", ".pages", ".rtf", ".ppt", ".pptx", ".key", ".xls", ".xlsx", ".numbers", ".odt", ".ods", ".odp", ".potx", ".epub":
		return AssetKindDoc
	case ".go", ".py", ".js", ".ts", ".tsx", ".jsx", ".rs", ".java", ".kt", ".c", ".cpp", ".h", ".hpp", ".swift", ".sh", ".rb", ".php", ".sql", ".css", ".json", ".xml", ".yaml", ".yml":
		return AssetKindCode
	case ".txt", ".md", ".markdown", ".log", ".csv", ".ics":
		return AssetKindText
	case ".html", ".htm", ".mhtml", ".mht":
		return AssetKindWeb
	case ".zip", ".7z", ".rar", ".tar", ".gz", ".tgz", ".bz2", ".xz":
		return AssetKindArchive
	default:
		return AssetKindOther
	}
}

type OCRStatusKind string

const (
	OCRStatusPending, OCRStatusProcessing, OCRStatusReady    OCRStatusKind = "pending", "processing", "ready"
	OCRStatusNoText, OCRStatusFailed, OCRStatusNotApplicable OCRStatusKind = "no_text", "failed", "not_applicable"
)

type OCRStatus struct {
	Kind        OCRStatusKind
	Text, Error string
	Attempts    int
}

func (o OCRStatus) ExtractedText() string {
	if o.Kind == OCRStatusReady {
		return o.Text
	}
	return ""
}

type (
	FileHealth struct {
		Missing              bool
		ExpectedRelativePath string
	}
	AssetItem struct {
		ID, UID, Title, Note, SourceURL, LocalFilePath, Storage, RelativePath, Sha256, ThumbPath, Ext string
		Kind                                                                                          AssetKind
		Tags                                                                                          []string
		OCR                                                                                           OCRStatus
		FileHealth                                                                                    FileHealth
		AspectRatio                                                                                   float64
		CreatedAt, UpdatedAt                                                                          time.Time
		ThumbStatus                                                                                   OCRStatusKind
		SizeBytes                                                                                     int64
		FactsReady                                                                                    bool
		DurationSeconds                                                                               float64
		ImageLabels                                                                                   string
		PixelWidth, PixelHeight, BodyRuneCount, BodyBytes, MediaIndex                                 int
		ExternalSource, ExternalID                                                                    string
		HasExternalVideo, TitleLocked, TierLocked                                                     bool
		ExternalAuthorName, ExternalAuthorHandle, ExternalPostText, ExternalQuotedAuthor              string
		ExternalQuotedText, ExternalQuotedURL, ExternalPublishedAt, ExternalAltText                   string
		ExternalPosterURL, AITitleStatus, AITitleModel, AITitleError, MountUID, AISummary, BlurHash   string
		MountID                                                                                       int64
		Space                                                                                         ItemSpace
		AssetTier                                                                                     AssetTier
		AIOutputs                                                                                     []AIRuleOutputRecord
		DominantColors                                                                                []string
	}
	AIRuleOutputRecord struct{ RuleID, RuleName, Text, Model, Format, UpdatedAt string }
)

func (a AssetItem) IsUntagged() bool { return len(a.Tags) == 0 }

type SidebarFilterKind int

const (
	FilterAll SidebarFilterKind = iota
	FilterUntagged
	FilterByKind
	FilterByTag
	FilterMaterials
	FilterCollections
	FilterAssets
	FilterSources
	FilterByMount
)

type (
	SidebarFilter struct {
		Kind                    SidebarFilterKind
		AssetKind               AssetKind
		Tag, Platform, MountUID string
	}
	ItemQuery struct {
		Text                          string
		Filter                        SidebarFilter
		UntaggedOnly                  bool
		Space                         ItemSpace
		AssetTier                     AssetTier
		MountUIDs, Exts, Tags, Colors []string
		KindGroup                     KindGroup
		SortBy                        string
	}
	TagCount struct {
		Tag   string
		Count int
	}
	NoticeChannel int
	NoticeKind    int
)

const (
	NoticeChannelMain NoticeChannel = iota
	NoticeChannelNotch
)
const (
	NoticeInfo NoticeKind = iota
	NoticeInfoClearingUndo
	NoticeInfoIfEmpty
	NoticeError
	NoticeErrorClearingUndo
	NoticeDeleteSucceeded
	NoticeUndoFailed
	NoticeUndoDone
	NoticeClear
	NoticeClearUndoBinding
	NoticeOnboardingRequired
)

type (
	Notice struct {
		Channel NoticeChannel
		Kind    NoticeKind
		Text    string
	}
	Notifier     interface{ Notice(Notice) }
	NoopNotifier struct{}
)

func (NoopNotifier) Notice(Notice) {
}
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
func mapOr[K comparable, V any](m map[K]V, k K, def V) V {
	if v, ok := m[k]; ok {
		return v
	}
	return def
}
func TruncateUTF8Bytes(b []byte, maxLen int) string {
	if len(b) <= maxLen {
		return string(b)
	}
	cut := b[:maxLen]
	for len(cut) > 0 && !utf8.Valid(cut) {
		cut = cut[:len(cut)-1]
	}
	return string(cut)
}
func IsSearchableTextKind(kind AssetKind) bool {
	return kind == AssetKindText || kind == AssetKindCode || kind == AssetKindWeb
}
func StripHTMLTags(s string) string {
	var b strings.Builder
	depth := 0
	for _, r := range s {
		if r == '<' {
			depth++
		} else if r == '>' && depth > 0 {
			depth--
		} else if depth == 0 {
			b.WriteRune(r)
		}
	}
	return b.String()
}
func ParseHTTPURL(raw string) (*url.URL, bool) {
	if lower := strings.ToLower(raw); (!strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://")) || strings.ContainsAny(raw, " \t\r\n") {
		return nil, false
	}
	u, err := url.Parse(raw)
	return u, err == nil && u.Host != ""
}

type (
	TreeBranch struct {
		ID, ParentID, Name   string
		SortOrder            int
		CreatedAt, UpdatedAt time.Time
	}
	AssetVersion struct {
		ItemUID                  string
		VersionNum               int
		SnapshotSHA, ContentKind string
		ByteSize                 int64
		Note, MimeType, Ext      string
		CreatedAt                time.Time
	}
	TreePlacement struct {
		ItemUID, BranchID string
		SortOrder         int
		UsageHint         string
		PinnedVersion     int
		Retired           bool
		UpdatedAt         time.Time
	}
	AssetTreeNode struct {
		ID, ParentID, NodeKind, Name, AssetKind, ItemID string
		ItemUID                                         string
		SortOrder                                       int
		UsageHint                                       string
		PinnedVersion, LatestVersion                    int
		Offline                                         bool
		SourceLabel                                     string
		Versions                                        []AssetVersion // 0 表示跟随最新版本；>=1 表示固定展示该版本
	}
	AssetTreeState struct {
		Branches []TreeBranch
		Nodes    []AssetTreeNode
	}
)
