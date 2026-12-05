package model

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

// AssetItem 表示资产库中的单条灵感素材实体；只承载事实数据，展示文字与配色由界面计算。
type AssetItem struct {
	ID string
	// UID 是条目全局永久不变的 26 位 ULID 标识（V3 落库列 uid）。
	UID         string
	Title       string
	Kind        AssetKind
	Note        string
	Tags        []string
	SourceURL   string
	OCR         OCRStatus
	FileHealth  FileHealth
	AspectRatio float64
	// LocalFilePath 为文件类条目的绝对路径；link/note 为空。
	LocalFilePath string
	CreatedAt     time.Time
	UpdatedAt     time.Time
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

	// SizeBytes 为文件字节数（落库列 size）；link/note 为 0。
	SizeBytes int64
	// Ext 为文件扩展名（含点，保留原始大小写）；link/note 为空。
	Ext string
	// PixelWidth / PixelHeight 为图片像素尺寸；非图片或无法解码时为 0。
	PixelWidth  int
	PixelHeight int
	// BodyRuneCount / BodyBytes 为 note 正文的字符数与字节数（外部笔记正文可能不在 Note 字段）。
	BodyRuneCount int
	BodyBytes     int
	// ExternalSource 为外部来源标识（落库列 external_source），普通本地条目为空。
	ExternalSource string
	// ExternalID 为外部来源的幂等标识（落库列 external_id，如 X 推文的 <tid>#<n>），本地条目为空。
	ExternalID string
	// MediaIndex 为外部条目的媒体序号：从 external_id 的 <tid>#<n> 或 external_meta.media_index 解析；
	// 未指定序号时为 -1。
	MediaIndex int
	// HasExternalVideo 表示 external_meta 记录过视频 / 动图媒体（media_type 为 video / animated_gif，
	// 或 media_items 非空）；组卡据此展示视频角标。
	HasExternalVideo bool

	// 以下为从 external_meta 解析出的 X 帖子结构化只读事实字段（零结构变更，纯内存派生）：
	// 普通本地条目与非 X 外部条目这些字段均为空串。
	ExternalAuthorName   string
	ExternalAuthorHandle string
	ExternalPostText     string
	ExternalQuotedAuthor string
	ExternalQuotedText   string
	ExternalQuotedURL    string
	ExternalPublishedAt  string
	ExternalAltText      string

	// 以下为 external_meta 派生的收藏夹只读事实字段（同样零结构变更、纯内存派生）：
	// ExternalPosterURL 是视频帖 / 动图帖的轻封面图地址（顶层 poster_url 或 media_items[0].poster_url）。
	ExternalPosterURL string
	// TitleLocked 表示用户手改过标题：置位后 AI 标题摘要永不覆盖，重开库依然有效。
	TitleLocked bool
	// AITitleStatus 是 AI 标题摘要状态（空 / pending / processing / ready / failed）。
	AITitleStatus string
	// AITitleModel 是成功生成该标题时使用的模型名。
	AITitleModel string
	// AITitleError 是最近一次 AI 标题摘要失败的中文原因（绝不含明文 api_key）。
	AITitleError string
	// 以下为 014 多文件夹挂载与资产/原始资料双层解耦的只读事实字段：
	// MountID / MountUID 标识条目归属的挂载点（纯收藏夹条目可能为内置收藏挂载或 0）。
	MountID  int64
	MountUID string
	// Space 标识逻辑空间（mount 挂载空间 / collection 独立收藏夹空间）；历史数据空串按 mount 解释。
	Space ItemSpace
	// AssetTier 表示内容生命周期阶段（asset 正式资产 / source 原始资料）；收藏夹条目可为空。
	AssetTier AssetTier
	// TierLocked 表示用户已手动锁定 AssetTier，重扫或修改文件夹默认归属均不覆盖。
	TierLocked bool

	// AISummary 是 AI 标题与概要队列生成的完整概要正文（落 external_meta.ai_summary，并进入 FTS5）。
	AISummary string
	// AIOutputs 是内容蒸馏与自定义规则写入 external_meta.ai_outputs 的只读事实列表（按规则名/ID 稳定排序）。
	AIOutputs []AIRuleOutputRecord
}

// AIRuleOutputRecord 是条目上已落库的一条 AI 规则（如内容蒸馏或自定义规则）产出事实。
type AIRuleOutputRecord struct {
	RuleID    string
	RuleName  string
	Text      string
	Model     string
	Format    string
	UpdatedAt string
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
	// FilterMaterials 只筛选素材库（本机文件、普通网页剪藏），即不属于任何外部平台的条目。
	FilterMaterials
	// FilterCollections 只筛选收藏夹（外部内容平台帖子）；Platform 非空时再按平台收敛。
	FilterCollections
	// FilterAssets 只筛选资产层（014 主页默认视图：space=mount 且 asset_tier=asset）。
	FilterAssets
	// FilterSources 只筛选原始资料层（014：space=mount 且 asset_tier=source）。
	FilterSources
	// FilterByMount 只筛选指定挂载文件夹下的条目（配合 MountUID）。
	FilterByMount
)

// SidebarFilter 表示一次查询使用的筛选条件。
type SidebarFilter struct {
	Kind      SidebarFilterKind
	AssetKind AssetKind
	Tag       string
	// Platform 只在 FilterCollections 下生效：非空表示只看该平台（如 "x"），空串表示全部平台。
	Platform string
	// MountUID 只在 FilterByMount 下生效：指定要查看的挂载点 ULID。
	MountUID string
}

// ItemQuery 是一次条目查询的显式参数；搜索词、筛选与未打标开关由界面保存后传入。
type ItemQuery struct {
	Text         string
	Filter       SidebarFilter
	UntaggedOnly bool
	// Space / AssetTier / MountUIDs / KindGroup / Exts / Tags 为 014 显式组合检索参数，均由界面按需传入。
	Space     ItemSpace
	AssetTier AssetTier
	MountUIDs []string
	KindGroup KindGroup
	Exts      []string
	Tags      []string
}

// TagCount 表示侧栏标签及其出现频次。
type TagCount struct {
	Tag   string
	Count int
}
