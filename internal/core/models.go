package core

import "time"

// AssetKind 表示灵感资产的高频载体类型（图片截图、文本/Prompt、网页链接）。
type AssetKind string

const (
	AssetKindImage AssetKind = "image"
	AssetKindText  AssetKind = "text"
	AssetKindLink  AssetKind = "link"
)

// AllAssetKinds 返回固定展示顺序的全部资产类型。
func AllAssetKinds() []AssetKind {
	return []AssetKind{AssetKindImage, AssetKindText, AssetKindLink}
}

// DisplayName 返回中文完整类型名。
func (k AssetKind) DisplayName() string {
	switch k {
	case AssetKindImage:
		return "图片与截图"
	case AssetKindText:
		return "文本 / Prompt"
	case AssetKindLink:
		return "网页链接"
	default:
		return "其他"
	}
}

// ShortLabel 返回卡片角标与整理小条使用的短名称。
func (k AssetKind) ShortLabel() string {
	switch k {
	case AssetKindImage:
		return "图片"
	case AssetKindText:
		return "文本"
	case AssetKindLink:
		return "链接"
	default:
		return "素材"
	}
}

// OCRStatusKind 表示图片在 Apple Vision Swift Helper 里的识字状态。
type OCRStatusKind string

const (
	OCRStatusReady         OCRStatusKind = "ready"
	OCRStatusProcessing    OCRStatusKind = "processing"
	OCRStatusNoText        OCRStatusKind = "no_text"
	OCRStatusNotApplicable OCRStatusKind = "not_applicable"
)

// OCRStatus 封装识字状态与识别正文。
type OCRStatus struct {
	Kind OCRStatusKind
	Text string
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
