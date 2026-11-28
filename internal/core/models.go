package core

import (
	"strings"
	"time"
)

// AssetKind 表示灵感资产的载体类型；按扩展名判定，未知扩展名归 other。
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

// AllAssetKinds 返回侧栏固定展示顺序的全部资产类型。
func AllAssetKinds() []AssetKind {
	return []AssetKind{AssetKindImage, AssetKindText, AssetKindLink, AssetKindNote, AssetKindVideo, AssetKindAudio, AssetKindPDF, AssetKindDoc, AssetKindCode, AssetKindWeb, AssetKindArchive, AssetKindOther}
}

// DisplayName 返回中文完整类型名。
func (k AssetKind) DisplayName() string {
	switch k {
	case AssetKindImage:
		return "图片与截图"
	case AssetKindVideo:
		return "视频"
	case AssetKindAudio:
		return "音频"
	case AssetKindPDF:
		return "PDF"
	case AssetKindDoc:
		return "文档"
	case AssetKindCode:
		return "代码"
	case AssetKindText:
		return "文本 / Prompt"
	case AssetKindWeb:
		return "网页"
	case AssetKindArchive:
		return "压缩包"
	case AssetKindLink:
		return "网页链接"
	case AssetKindNote:
		return "笔记片段"
	default:
		return "其他"
	}
}

// ShortLabel 返回卡片角标与整理小条使用的短名称。
func (k AssetKind) ShortLabel() string {
	switch k {
	case AssetKindImage:
		return "图片"
	case AssetKindVideo:
		return "视频"
	case AssetKindAudio:
		return "音频"
	case AssetKindPDF:
		return "PDF"
	case AssetKindDoc:
		return "文档"
	case AssetKindCode:
		return "代码"
	case AssetKindText:
		return "文本"
	case AssetKindWeb:
		return "网页"
	case AssetKindArchive:
		return "压缩包"
	case AssetKindLink:
		return "链接"
	case AssetKindNote:
		return "笔记"
	default:
		return "素材"
	}
}

// AssetKindFromFileExt 按扩展名判定资产类型（未知扩展名归 other）。
func AssetKindFromFileExt(ext string) AssetKind {
	switch strings.ToLower(ext) {
	case ".png", ".jpg", ".jpeg", ".webp", ".heic", ".heif", ".tiff", ".tif", ".gif", ".bmp":
		return AssetKindImage
	case ".mp4", ".mov", ".m4v", ".mkv", ".webm", ".avi":
		return AssetKindVideo
	case ".mp3", ".wav", ".m4a", ".aac", ".flac", ".ogg":
		return AssetKindAudio
	case ".pdf":
		return AssetKindPDF
	case ".doc", ".docx", ".pages", ".rtf", ".ppt", ".pptx", ".key", ".xls", ".xlsx", ".numbers":
		return AssetKindDoc
	case ".go", ".py", ".js", ".ts", ".tsx", ".jsx", ".rs", ".java", ".kt", ".c", ".cpp", ".h", ".hpp", ".swift", ".sh", ".rb", ".php", ".sql":
		return AssetKindCode
	case ".txt", ".md", ".markdown", ".log":
		return AssetKindText
	case ".html", ".htm", ".mhtml":
		return AssetKindWeb
	case ".zip", ".7z", ".rar", ".tar", ".gz", ".bz2", ".xz":
		return AssetKindArchive
	default:
		return AssetKindOther
	}
}

// OCRStatusKind 表示图片在 Apple Vision Swift Helper 里的识字状态。
type OCRStatusKind string

const (
	OCRStatusPending       OCRStatusKind = "pending"
	OCRStatusProcessing    OCRStatusKind = "processing"
	OCRStatusReady         OCRStatusKind = "ready"
	OCRStatusNoText        OCRStatusKind = "no_text"
	OCRStatusFailed        OCRStatusKind = "failed"
	OCRStatusNotApplicable OCRStatusKind = "not_applicable"
)

// OCRStatus 封装识字状态、识别正文与失败信息。
type OCRStatus struct {
	Kind     OCRStatusKind
	Text     string
	Error    string
	Attempts int
}

// ExtractedText 仅在 OCR 就绪且有正文时返回可读文本。
func (o OCRStatus) ExtractedText() string {
	if o.Kind == OCRStatusReady {
		return o.Text
	}
	return ""
}

// FileHealth 表示磁盘原文件的健康状态。
type FileHealth struct {
	Missing              bool
	ExpectedRelativePath string
}

// MockVisualStyle 定义 UI 先行阶段 8 种参考视觉卡样式。
type MockVisualStyle string

const (
	StyleDarkNotchMock       MockVisualStyle = "darkNotchMock"
	StyleArchitectureDiagram MockVisualStyle = "architectureDiagram"
	StyleDataChart           MockVisualStyle = "dataChart"
	StyleWarmPhotography     MockVisualStyle = "warmPhotography"
	StyleTypographicQuote    MockVisualStyle = "typographicQuote"
	StyleEditorialPoster     MockVisualStyle = "editorialPoster"
	StyleCodeSnippetShot     MockVisualStyle = "codeSnippetShot"
	StyleUIWireframe         MockVisualStyle = "uiWireframe"
)

// AssetItem 表示资产库中的单条灵感素材实体。
type AssetItem struct {
	ID              string
	Title           string
	Kind            AssetKind
	Note            string
	Tags            []string
	SourceURL       string
	OCR             OCRStatus
	FileHealth      FileHealth
	AspectRatio     float64
	DimensionsText  string
	FileSizeText    string
	LocalFilePath   string
	MockVisualStyle MockVisualStyle
	AccentHex       string
	CreatedAt       time.Time
	UpdatedAt       time.Time
	// Storage 记录存储语义：managed（复制进库）/ in_place（库内原地索引）/ 空（link 与 note 不落文件）。
	Storage string
	// RelativePath 为库内相对路径（POSIX 分隔）；link/note 为空。
	RelativePath string
	// Sha256 为导入时计算的文件内容哈希，用于重复提示。
	Sha256 string
	// ThumbStatus 为 S5 缩略图状态（落库列 thumb_status）。
	ThumbStatus OCRStatusKind
	// ThumbPath 为缩略图展示路径，仅内存字段不落库；只有 thumb_status=ready 且条目适用时才非空。
	ThumbPath string
}

// IsUntagged 判断条目是否尚未归类任何标签。
func (a AssetItem) IsUntagged() bool {
	return len(a.Tags) == 0
}

// SidebarFilterKind 描述主窗口左侧边栏的筛选类型。
type SidebarFilterKind int

const (
	FilterAll SidebarFilterKind = iota
	FilterUntagged
	FilterByKind
	FilterByTag
)

// SidebarFilter 表示当前激活的左侧边栏筛选条件。
type SidebarFilter struct {
	Kind      SidebarFilterKind
	AssetKind AssetKind
	Tag       string
}

// NotchStateKind 表示屏幕顶部刘海悬浮操作盘的状态机阶段。
type NotchStateKind int

const (
	NotchCollapsed NotchStateKind = iota
	NotchExpanded
	NotchDropTarget
	NotchOrganizeToast
)

// NotchPresentationState 保存刘海当前状态与整理小条关联的资产 ID。
type NotchPresentationState struct {
	Kind           NotchStateKind
	OrganizeItemID string
}

// PrototypeAnomalyMode 是原型期专用的异常边界演练开关。
type PrototypeAnomalyMode string

const (
	AnomalyNone                PrototypeAnomalyMode = "none"
	AnomalyEmptyLibrary        PrototypeAnomalyMode = "empty_library"
	AnomalyDisconnectedLibrary PrototypeAnomalyMode = "disconnected_library"
	AnomalyPermissionDenied    PrototypeAnomalyMode = "permission_denied"
	AnomalyMissingFiles        PrototypeAnomalyMode = "missing_files"
	AnomalyOCRProcessing       PrototypeAnomalyMode = "ocr_processing"
)

// AllAnomalyModes 返回全部演练模式的有序列表。
func AllAnomalyModes() []PrototypeAnomalyMode {
	return []PrototypeAnomalyMode{
		AnomalyNone,
		AnomalyEmptyLibrary,
		AnomalyDisconnectedLibrary,
		AnomalyPermissionDenied,
		AnomalyMissingFiles,
		AnomalyOCRProcessing,
	}
}

// DisplayName 返回中文展示名称。
func (m PrototypeAnomalyMode) DisplayName() string {
	switch m {
	case AnomalyNone:
		return "正常状态"
	case AnomalyEmptyLibrary:
		return "空库空态"
	case AnomalyDisconnectedLibrary:
		return "外接盘失联"
	case AnomalyPermissionDenied:
		return "目录只读拒写"
	case AnomalyMissingFiles:
		return "原文件缺失"
	case AnomalyOCRProcessing:
		return "OCR 识别中"
	default:
		return "正常状态"
	}
}

// TagCount 表示侧边栏标签及其出现频次。
type TagCount struct {
	Tag   string
	Count int
}
