package model

import (
	"strings"
	"time"
)

type AssetKind string

const (
	AssetKindImage   AssetKind = "image"
	AssetKindVideo   AssetKind = "video"
	AssetKindAudio   AssetKind = "audio"
	AssetKindPDF     AssetKind = "pdf"
	AssetKindDoc     AssetKind = "doc"
	AssetKindCode    AssetKind = "code"
	AssetKindText    AssetKind = "text"
	AssetKindWeb     AssetKind = "web"
	AssetKindArchive AssetKind = "archive"
	AssetKindLink    AssetKind = "link"
	AssetKindNote    AssetKind = "note"
	AssetKindOther   AssetKind = "other"
)

func AllAssetKinds() []AssetKind {
	return []AssetKind{AssetKindImage, AssetKindText, AssetKindLink, AssetKindNote, AssetKindVideo, AssetKindAudio, AssetKindPDF, AssetKindDoc, AssetKindCode, AssetKindWeb, AssetKindArchive, AssetKindOther}
}

var assetKindNames = map[AssetKind]string{
	AssetKindImage: "图片", AssetKindVideo: "视频", AssetKindAudio: "音频", AssetKindPDF: "PDF",
	AssetKindDoc: "文档", AssetKindCode: "代码", AssetKindText: "文本", AssetKindWeb: "网页",
	AssetKindArchive: "压缩包", AssetKindLink: "链接", AssetKindNote: "笔记",
}

func (k AssetKind) DisplayName() string {
	if name, ok := assetKindNames[k]; ok {
		return name
	}
	return "其他"
}

func (k AssetKind) ShortLabel() string {
	if name, ok := assetKindNames[k]; ok {
		return name
	}
	return "素材"
}

func AssetKindFromFileExt(ext string) AssetKind {
	switch strings.ToLower(ext) {
	// 覆盖面对齐 Pond 特殊格式矩阵（Eagle 详情格式族）：浏览器/Quick Look 可预览者归入对应类型，
	// 设计源文件（psd/ai/sketch 等）与字体/3D 模型保持 Other，缩略图仍由 Quick Look 生成或退系统图标。
	case ".png", ".jpg", ".jpeg", ".jpe", ".jfif", ".webp", ".heic", ".heif", ".tiff", ".tif", ".gif", ".bmp", ".avif", ".svg", ".tga", ".ico", ".icns", ".jxl", ".exr", ".hdr", ".hif":
		return AssetKindImage
	case ".arw", ".cr2", ".cr3", ".crw", ".dng", ".erf", ".mrw", ".nef", ".nrw", ".orf", ".pef", ".raf", ".raw", ".rw2", ".sr2", ".srw", ".x3f", ".3fr":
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
	OCRStatusPending       OCRStatusKind = "pending"
	OCRStatusProcessing    OCRStatusKind = "processing"
	OCRStatusReady         OCRStatusKind = "ready"
	OCRStatusNoText        OCRStatusKind = "no_text"
	OCRStatusFailed        OCRStatusKind = "failed"
	OCRStatusNotApplicable OCRStatusKind = "not_applicable"
)

type OCRStatus struct {
	Kind     OCRStatusKind
	Text     string
	Error    string
	Attempts int
}

func (o OCRStatus) ExtractedText() string {
	if o.Kind == OCRStatusReady {
		return o.Text
	}
	return ""
}

type FileHealth struct {
	Missing              bool
	ExpectedRelativePath string
}

// AssetItem 资产库单条素材核心实体（纯事实数据，不含 UI 展示状态）。
type AssetItem struct {
	ID                   string
	UID                  string
	Title                string
	Kind                 AssetKind
	Note                 string
	Tags                 []string
	SourceURL            string
	OCR                  OCRStatus
	FileHealth           FileHealth
	AspectRatio          float64
	LocalFilePath        string
	CreatedAt            time.Time
	UpdatedAt            time.Time
	Storage              string
	RelativePath         string
	Sha256               string
	ThumbStatus          OCRStatusKind
	ThumbPath            string
	SizeBytes            int64
	Ext                  string
	PixelWidth           int
	PixelHeight          int
	BodyRuneCount        int
	BodyBytes            int
	ExternalSource       string
	ExternalID           string
	MediaIndex           int
	HasExternalVideo     bool
	ExternalAuthorName   string
	ExternalAuthorHandle string
	ExternalPostText     string
	ExternalQuotedAuthor string
	ExternalQuotedText   string
	ExternalQuotedURL    string
	ExternalPublishedAt  string
	ExternalAltText      string
	ExternalPosterURL    string
	TitleLocked          bool
	AITitleStatus        string
	AITitleModel         string
	AITitleError         string
	MountID              int64
	MountUID             string
	Space                ItemSpace
	AssetTier            AssetTier
	TierLocked           bool
	AISummary            string
	AIOutputs            []AIRuleOutputRecord
	// BlurHash 与 DominantColors 为派生只读事实（018 M2）：由缩略图计算后写入 item_visual 派生表，
	// 开库时随条目一并载入内存（ReadItemsView 零回表）；无视觉数据的条目为空。
	BlurHash       string
	DominantColors []string
}

type AIRuleOutputRecord struct {
	RuleID    string
	RuleName  string
	Text      string
	Model     string
	Format    string
	UpdatedAt string
}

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

type SidebarFilter struct {
	Kind      SidebarFilterKind
	AssetKind AssetKind
	Tag       string
	Platform  string
	MountUID  string
}

type ItemQuery struct {
	Text         string
	Filter       SidebarFilter
	UntaggedOnly bool
	Space        ItemSpace
	AssetTier    AssetTier
	MountUIDs    []string
	KindGroup    KindGroup
	Exts         []string
	Tags         []string
	// Colors 为主色近邻筛选（十六进制色值列表，018 M2）；空表示不过滤。
	Colors []string
	// SortBy 排序键：newest（默认）/ oldest / name_asc / name_desc / size_desc。
	SortBy string
}

type TagCount struct {
	Tag   string
	Count int
}
