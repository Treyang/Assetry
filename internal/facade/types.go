package facade

import (
	"assetry/internal/core"
	"assetry/internal/core/ai"
)

type CountsDTO struct {
	All         int `json:"all"`
	Assets      int `json:"assets"`
	Collections int `json:"collections"`
	Untagged    int `json:"untagged"`
}

type MountDTO struct {
	UID        string `json:"uid"`
	Name       string `json:"name"`
	RootPath   string `json:"rootPath"`
	Kind       string `json:"kind"`
	Capability string `json:"capability"`
	State      string `json:"state"`
	ItemCount  int    `json:"itemCount"`
	ViewMode   string `json:"viewMode"`
	IsSystem   bool   `json:"isSystem"`
}

type TagCountDTO struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
}

type ExtCountDTO struct {
	Ext   string `json:"ext"`
	Label string `json:"label"`
	Count int    `json:"count"`
}

type ItemSummaryDTO struct {
	ID          string  `json:"id"`
	UID         string  `json:"uid"`
	Title       string  `json:"title"`
	Kind        string  `json:"kind"`
	Ext         string  `json:"ext"`
	SizeBytes   int64   `json:"sizeBytes"`
	PixelWidth  int     `json:"pixelWidth"`
	PixelHeight int     `json:"pixelHeight"`
	AspectRatio float64 `json:"aspectRatio"`
	MountUID    string  `json:"mountUid"`
	Space       string  `json:"space"`
	AssetTier   string  `json:"assetTier"`
	TierLocked  bool    `json:"tierLocked"`
	SourceURL   string  `json:"sourceUrl"`
	CreatedAt   string  `json:"createdAt"`
	UpdatedAt   string  `json:"updatedAt"`
	MediaURL    string  `json:"mediaUrl"`
	ThumbURL    string  `json:"thumbUrl"`
	OCRStatus   string  `json:"ocrStatus"`
	Missing     bool    `json:"missing"`
	// BlurHash 与 DominantColors 为 018 M2 视觉派生只读字段（无数据时省略，前端安全回落）。
	BlurHash       string   `json:"blurhash,omitempty"`
	DominantColors []string `json:"dominantColors,omitempty"`
	// PreviewText 为笔记类正文节选（019 富占位），仅 note 类填充、无数据时省略。
	PreviewText string `json:"previewText,omitempty"`
	// HoverHTMLURL 为本地 HTML 条目的沙箱网页预览地址（web 路由），仅 .html/.htm 填充；
	// 经内容安全策略禁网，只能在沙箱 iframe 中渲染动画，不能访问主窗口。
	HoverHTMLURL string `json:"hoverHtmlUrl,omitempty"`
}

type ItemGroupDTO struct {
	Key           string         `json:"key"`
	Cover         ItemSummaryDTO `json:"cover"`
	MemberCount   int            `json:"memberCount"`
	HasVideo      bool           `json:"hasVideo"`
	HoverVideoURL string         `json:"hoverVideoUrl,omitempty"` // 首个视频成员的媒体地址（019 悬停播），无视频省略
	Tags          []string       `json:"tags"`
	DisplayTitle  string         `json:"displayTitle"`
}

type BootstrapResponse struct {
	HubDataDir    string        `json:"hubDataDir"`
	IsReadOnly    bool          `json:"isReadOnly"`
	Counts        CountsDTO     `json:"counts"`
	Mounts        []MountDTO    `json:"mounts"`
	Tags          []TagCountDTO `json:"tags"`
	CanUndoDelete bool          `json:"canUndoDelete"`
	BannerToast   string        `json:"bannerToast,omitempty"`
}

type SearchRequest struct {
	Query       string   `json:"query"`
	Scope       string   `json:"scope"`
	MountUID    string   `json:"mountUid"`
	RelPath     string   `json:"relPath"`
	Platform    string   `json:"platform"`
	KindGroup   string   `json:"kindGroup"`
	Exts        []string `json:"exts"`
	Tags        []string `json:"tags"`
	ScopePinned bool     `json:"scopePinned"`
	AssetsOnly  bool     `json:"assetsOnly,omitempty"`
	Limit       int      `json:"limit"`
	Offset      int      `json:"offset,omitempty"`
	// Colors 主色近邻筛选（018 M2，十六进制色值）；SortBy 排序键；SearchMode 检索模式。
	Colors     []string `json:"colors,omitempty"`
	SortBy     string   `json:"sortBy,omitempty"`
	SearchMode string   `json:"searchMode,omitempty"`
}

type SearchResponse struct {
	Groups        []ItemGroupDTO `json:"groups"`
	Total         int            `json:"total"`
	AvailableExts []ExtCountDTO  `json:"availableExts"`
	TopTags       []TagCountDTO  `json:"topTags"`
	Revision      string         `json:"revision"`
	NextOffset    int            `json:"nextOffset"`
}

type RelationLinkDTO struct {
	UID     string `json:"uid"`
	Title   string `json:"title"`
	Kind    string `json:"kind"`
	Missing bool   `json:"missing,omitempty"`
}

type ItemDetailDTO struct {
	ItemSummaryDTO
	Tags          []string          `json:"tags"`
	Note          string            `json:"note"`
	LocalFilePath string            `json:"localFilePath"`
	RelativePath  string            `json:"relativePath"`
	MountName     string            `json:"mountName"`
	OCRText       string            `json:"ocrText"`
	AISummary     string            `json:"aiSummary"`
	PostText      string            `json:"postText"`
	PostAuthor    string            `json:"postAuthor"`
	SourceLinks   []RelationLinkDTO `json:"sourceLinks"`
	DerivedLinks  []RelationLinkDTO `json:"derivedLinks"`
	Members       []ItemSummaryDTO  `json:"members"`
	CanEditText   bool              `json:"canEditText"`
}

type EditableTextDTO struct {
	ItemID  string `json:"itemId"`
	Content string `json:"content"`
	Size    int64  `json:"size"`
	MtimeNs string `json:"mtimeNs"`
	Sha256  string `json:"sha256"`
}

type TextBaselineDTO struct {
	Size    int64  `json:"size"`
	MtimeNs string `json:"mtimeNs"`
	Sha256  string `json:"sha256"`
}

type SaveTextRequest struct {
	ItemID      string          `json:"itemId"`
	Content     string          `json:"content"`
	Expected    TextBaselineDTO `json:"expected"`
	BaseSize    int64           `json:"baseSize,omitempty"`
	BaseMtimeNs string          `json:"baseMtimeNs,omitempty"`
	BaseSha256  string          `json:"baseSha256,omitempty"`
}

type CreateNoteRequest struct {
	MountUID     string   `json:"mountUid"`
	Title        string   `json:"title"`
	Body         string   `json:"body"`
	Tags         []string `json:"tags"`
	JournalToday bool     `json:"journalToday"`
}

type UpdateItemMetaRequest struct {
	ItemID string  `json:"itemId"`
	Title  *string `json:"title"`
	Note   *string `json:"note"`
}

type BatchTagRequest struct {
	ItemIDs []string `json:"itemIds"`
	Tag     string   `json:"tag"`
}

type RemoveTagRequest struct {
	ItemID string `json:"itemId"`
	Tag    string `json:"tag"`
}

type SetTierRequest struct {
	ItemIDs []string `json:"itemIds"`
	Tier    string   `json:"tier"`
	Unlock  bool     `json:"unlock,omitempty"`
}

type MoveToMountRequest struct {
	ItemIDs        []string `json:"itemIds"`
	TargetMountUID string   `json:"targetMountUid"`
}

type BatchResultDTO struct {
	Affected int    `json:"affected"`
	Updated  int    `json:"updated"`
	Message  string `json:"message,omitempty"`
}

type DeleteItemsRequest struct {
	ItemIDs   []string `json:"itemIds"`
	Confirmed bool     `json:"confirmed"`
}

type DeleteResultDTO struct {
	Outcome      string `json:"outcome"`
	Message      string `json:"message"`
	PendingTitle string `json:"pendingTitle"`
	PendingCount int    `json:"pendingCount"`
	CanUndo      bool   `json:"canUndo"`
}

type UndoResultDTO struct {
	Restored bool   `json:"restored"`
	ItemID   string `json:"itemId"`
	Title    string `json:"title"`
	Message  string `json:"message"`
	CanUndo  bool   `json:"canUndo"`
}

type OpenItemRequest struct {
	ItemID string `json:"itemId"`
	Action string `json:"action"`
}

type CopyRefRequest struct {
	ItemID string `json:"itemId"`
	Kind   string `json:"kind"`
}

type CopyRefResponse struct {
	Text string `json:"text"`
}

type AddMountRequest struct {
	Path        string `json:"path"`
	DisplayName string `json:"displayName"`
	Name        string `json:"name,omitempty"`
	DefaultTier string `json:"defaultTier"`
	Template    string `json:"template"`
	Capability  string `json:"capability"`
}

type CreateWorkspaceRequest struct {
	Name        string `json:"name"`
	ParentDir   string `json:"parentDir"`
	DisplayName string `json:"displayName"`
	DefaultTier string `json:"defaultTier"`
	Template    string `json:"template"`
	Capability  string `json:"capability"`
}

type DropFilesRequest struct {
	Paths          []string `json:"paths"`
	TargetMountUID string   `json:"targetMountUid"`
}

type TreeNodeDTO struct {
	Path       string        `json:"path"`
	Name       string        `json:"name"`
	Depth      int           `json:"depth"`
	FileCount  int           `json:"fileCount"`
	TotalCount int           `json:"totalCount"`
	Children   []TreeNodeDTO `json:"children"`
}

type RenameItemRequest struct {
	ItemID  string `json:"itemId"`
	NewName string `json:"newName"`
}

type SaveCollectionRequest struct {
	ItemID         string `json:"itemId"`
	TargetMountUID string `json:"targetMountUid"`
}

type ExportResultDTO struct {
	Canceled     bool   `json:"canceled"`
	OutputPath   string `json:"outputPath"`
	ItemCount    int    `json:"itemCount"`
	GroupCount   int    `json:"groupCount"`
	BytesWritten int64  `json:"bytesWritten"`
}

type RelocateMountRequest struct {
	MountUID string `json:"mountUid"`
	NewPath  string `json:"newPath"`
}

type UpdateMountCapabilityRequest struct {
	MountUID   string `json:"mountUid"`
	Capability string `json:"capability"`
}

type CorruptStateDTO struct {
	IsActive         bool   `json:"isActive"`
	ErrorText        string `json:"errorText"`
	LatestBackupPath string `json:"latestBackupPath"`
	ReadOnlyMode     bool   `json:"readOnlyMode"`
}

type PendingPairDTO struct {
	ExtensionID   string `json:"extensionId"`
	ExtensionName string `json:"extensionName"`
	Origin        string `json:"origin"`
}

type BridgeStatusDTO struct {
	Running     bool            `json:"running"`
	Port        int             `json:"port"`
	PairedCount int             `json:"pairedCount"`
	ErrorText   string          `json:"errorText,omitempty"`
	PendingPair *PendingPairDTO `json:"pendingPair,omitempty"`
}

type ResolvePairingRequest struct {
	Approve bool `json:"approve"`
}

// CapturePrefsDTO 零 TCC 截屏接管偏好（AutoTakeover 默认开启，见 UI 层 DefaultPreferences）。
type CapturePrefsDTO struct {
	AutoTakeover        bool `json:"autoTakeover"`
	AllowOverrideCustom bool `json:"allowOverrideCustom"`
}

// HotkeyBindingDTO 单条全局快捷键偏好 DTO（023）。
type HotkeyBindingDTO struct {
	Enabled     bool   `json:"enabled"`
	Accelerator string `json:"accelerator"`
}

// HotkeysPrefsDTO 三项高频全局快捷键偏好 DTO（023）。
type HotkeysPrefsDTO struct {
	QuickSearch HotkeyBindingDTO `json:"quickSearch"`
	QuickNote   HotkeyBindingDTO `json:"quickNote"`
	ToggleNotch HotkeyBindingDTO `json:"toggleNotch"`
}

// HotkeyActionStatusDTO 单项全局快捷键实时注册状态（供设置页展示生效/冲突态）。
type HotkeyActionStatusDTO struct {
	Action      string `json:"action"`
	Label       string `json:"label"`
	Accelerator string `json:"accelerator"`
	Enabled     bool   `json:"enabled"`
	Registered  bool   `json:"registered"`
	ErrorText   string `json:"errorText,omitempty"`
}

// DesktopIntegrationStatusDTO 桌面打包形态、开机登录项与全局快捷键实时状态（023）。
type DesktopIntegrationStatusDTO struct {
	Packaged    bool                    `json:"packaged"`
	OpenAtLogin bool                    `json:"openAtLogin"`
	LoginError  string                  `json:"loginError,omitempty"`
	Hotkeys     []HotkeyActionStatusDTO `json:"hotkeys"`
}

// SetOpenAtLoginRequest 启停 macOS 开机自动启动请求（023）。
type SetOpenAtLoginRequest struct {
	Enabled bool `json:"enabled"`
}

type PreferencesDTO struct {
	DisplayName           string                    `json:"displayName"`
	Initials              string                    `json:"initials"`
	AvatarTone            string                    `json:"avatarTone"`
	Email                 string                    `json:"email"`
	Role                  string                    `json:"role"`
	Bio                   string                    `json:"bio"`
	ThemePreset           string                    `json:"themePreset"`
	PrimaryHex            string                    `json:"primaryHex"`
	SurfaceHex            string                    `json:"surfaceHex"`
	FontFamily            string                    `json:"fontFamily"`
	FontSizePx            int                       `json:"fontSizePx"`
	NotchEnabled          bool                      `json:"notchEnabled"`
	NotchHoverExpand      bool                      `json:"notchHoverExpand"`
	NotchHoverDelayMs     int                       `json:"notchHoverDelayMs"`
	NotchShowRecent       bool                      `json:"notchShowRecent"`
	NotchShowQuickText    bool                      `json:"notchShowQuickText"`
	NotchShowOrganize     bool                      `json:"notchShowOrganize"`
	DefaultDropMountUID   string                    `json:"defaultDropMountUid"`
	LastWorkspaceDir      string                    `json:"lastWorkspaceDir"`
	AppVersion            string                    `json:"appVersion"`
	FontScale             float32                   `json:"fontScale,omitempty"`
	SmartViews            []SmartViewPresetDTO      `json:"smartViews"`
	NotchLine             NotchLinePrefsDTO         `json:"notchLine"`
	AvailableNotchEntries []NotchEntryDescriptorDTO `json:"availableNotchEntries"`
	// Capture 截屏接管偏好；指针为 nil 表示旧客户端未携带该字段，UI 层保留现行设置不清空。
	Capture *CapturePrefsDTO `json:"capture,omitempty"`
	// Hotkeys 全局快捷键偏好（023）；指针为 nil 表示旧客户端未携带该字段，保留现行设置不清空。
	Hotkeys *HotkeysPrefsDTO `json:"hotkeys,omitempty"`
	// 018 Pond 主题与画廊偏好；旧 themePreset 继续向后兼容读取。
	ThemeMode      string   `json:"themeMode,omitempty"`
	AccentTone     string   `json:"accentTone,omitempty"`
	AccentHex      string   `json:"accentHex,omitempty"`
	GridView       string   `json:"gridView,omitempty"`
	GridDensity    *float64 `json:"gridDensity,omitempty"`
	ShowCardTitles *bool    `json:"showCardTitles,omitempty"`
}

// CaptureStatusDTO 截屏接管当前状态（供设置页状态卡片与主窗冲突条消费）。
type CaptureStatusDTO struct {
	Enabled          bool   `json:"enabled"`
	Active           bool   `json:"active"`
	TargetDir        string `json:"targetDir"`
	ConflictKind     string `json:"conflictKind"`
	ConflictMessage  string `json:"conflictMessage,omitempty"`
	OriginalLocation string `json:"originalLocation,omitempty"`
	HasBackupLock    bool   `json:"hasBackupLock"`
}

// SetCaptureTakeoverRequest 启停接管请求；ConfirmCustomOverride 为用户对自定义位置的明确确认。
type SetCaptureTakeoverRequest struct {
	Enabled               bool `json:"enabled"`
	ConfirmCustomOverride bool `json:"confirmCustomOverride,omitempty"`
}

// TileStyleDTO 挂线单卡外观（size: S/M/L；skin: minimal/capsule/clip-tag/charcoal；accent 合法 #RRGGBB 或空）。
type TileStyleDTO struct {
	Size   string `json:"size"`
	Skin   string `json:"skin"`
	Accent string `json:"accent,omitempty"`
}

// NotchLineEntryPrefDTO 居中常驻入口显隐与排序偏好。
type NotchLineEntryPrefDTO struct {
	Key     string `json:"key"`
	Enabled bool   `json:"enabled"`
	Order   int    `json:"order"`
}

// NotchLinePrefsDTO 挂线展示配置（pins ≤24、dismissed ≤500 由 UI 层规范化）。
type NotchLinePrefsDTO struct {
	Entries         []NotchLineEntryPrefDTO `json:"entries"`
	StyleOverrides  map[string]TileStyleDTO `json:"styleOverrides"`
	DefaultItemSize string                  `json:"defaultItemSize"`
	DefaultItemSkin string                  `json:"defaultItemSkin"`
	Pins            []string                `json:"pins"`
	Dismissed       []string                `json:"dismissed"`
	ClearedAt       int64                   `json:"clearedAt"`
}

// NotchEntryDescriptorDTO 全部可用居中入口描述符（内置 + 已启用插件），供设置页勾选/排序/逐项覆写。
type NotchEntryDescriptorDTO struct {
	Key          string               `json:"key"`
	Source       string               `json:"source"`
	PluginID     string               `json:"pluginId,omitempty"`
	EntryID      string               `json:"entryId"`
	Title        string               `json:"title"`
	IconName     string               `json:"iconName,omitempty"`
	Action       PluginEntryActionDTO `json:"action"`
	DefaultStyle TileStyleDTO         `json:"defaultStyle"`
	BadgeEnabled bool                 `json:"badgeEnabled"`
	Badge        *int                 `json:"badge,omitempty"`
	Summary      string               `json:"summary,omitempty"`
	Progress     *float64             `json:"progress,omitempty"`
}

// SmartViewPresetDTO 与前端 SmartViewPreset 一一对应（另含 relPath 子路径范围）。
type SmartViewPresetDTO struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Query       string   `json:"query"`
	Scope       string   `json:"scope"`
	MountUID    string   `json:"mountUid,omitempty"`
	Platform    string   `json:"platform,omitempty"`
	KindGroup   string   `json:"kindGroup"`
	Exts        []string `json:"exts"`
	Tags        []string `json:"tags"`
	ScopePinned bool     `json:"scopePinned"`
	AssetsOnly  bool     `json:"assetsOnly,omitempty"`
	RelPath     string   `json:"relPath,omitempty"`
	CreatedAt   string   `json:"createdAt"`
}

type AISettingsResponse struct {
	Settings    ai.AISettings          `json:"settings"`
	LoadWarning string                 `json:"loadWarning,omitempty"`
	Progress    core.AISummaryProgress `json:"progress"`
}

type TestAIProviderRequest struct {
	Provider ai.AIProvider `json:"provider"`
	Model    string        `json:"model"`
}

type AIRuleTrialRequest struct {
	Rule   ai.AIFeatureRule `json:"rule"`
	ItemID string           `json:"itemId"`
}

// ---- 017 M2-B 插件管理与插件槽 IPC（DTO 与 plugin.PluginInfo 一一对应；facade 不直接依赖 plugin 包） ----

type PluginAssetsWriteDTO struct {
	Targets []string `json:"targets"`
	Kinds   []string `json:"kinds"`
}

type PluginSidebarPageDTO struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Page  string `json:"page"`
	Icon  string `json:"icon,omitempty"`
}

type PluginMountMatchDTO struct {
	Templates []string `json:"templates,omitempty"`
	Kinds     []string `json:"kinds,omitempty"`
}

type PluginMountViewDTO struct {
	ID    string              `json:"id"`
	Title string              `json:"title"`
	Page  string              `json:"page"`
	Match PluginMountMatchDTO `json:"match,omitempty"`
}

type PluginInspectorMatchDTO struct {
	Kinds []string `json:"kinds,omitempty"`
	Exts  []string `json:"exts,omitempty"`
}

type PluginInspectorHeightDTO struct {
	Min int `json:"min,omitempty"`
	Max int `json:"max,omitempty"`
}

type PluginInspectorSectionDTO struct {
	ID     string                   `json:"id"`
	Title  string                   `json:"title"`
	Page   string                   `json:"page"`
	Match  PluginInspectorMatchDTO  `json:"match,omitempty"`
	Height PluginInspectorHeightDTO `json:"height,omitempty"`
}

type PluginEntryActionDTO struct {
	Type   string `json:"type"`
	Page   string `json:"page,omitempty"`
	Route  string `json:"route,omitempty"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
}

type PluginNotchEntryDTO struct {
	ID     string               `json:"id"`
	Title  string               `json:"title"`
	Icon   string               `json:"icon,omitempty"`
	Action PluginEntryActionDTO `json:"action"`
	Badge  bool                 `json:"badge,omitempty"`
}

type PluginInfoDTO struct {
	ID                 string                      `json:"id"`
	Name               string                      `json:"name"`
	Version            string                      `json:"version"`
	Description        string                      `json:"description,omitempty"`
	Source             string                      `json:"source"`
	Enabled            bool                        `json:"enabled"`
	NeedsReapproval    bool                        `json:"needsReapproval"`
	Permissions        []string                    `json:"permissions"`
	GrantedPermissions []string                    `json:"grantedPermissions"`
	LoadError          string                      `json:"loadError,omitempty"`
	Warnings           []string                    `json:"warnings,omitempty"`
	AssetsWrite        *PluginAssetsWriteDTO       `json:"assetsWrite,omitempty"`
	SidebarPages       []PluginSidebarPageDTO      `json:"sidebarPages"`
	MountViews         []PluginMountViewDTO        `json:"mountViews"`
	InspectorSections  []PluginInspectorSectionDTO `json:"inspectorSections"`
	NotchEntries       []PluginNotchEntryDTO       `json:"notchEntries"`
}

type EnablePluginRequest struct {
	PluginID    string   `json:"pluginId"`
	Permissions []string `json:"permissions,omitempty"`
}

type UninstallPluginRequest struct {
	PluginID   string `json:"pluginId"`
	RemoveData bool   `json:"removeData"`
}

type SetMountPluginViewRequest struct {
	MountUID string `json:"mountUid"`
	ViewKey  string `json:"viewKey"`
}

// PluginSlotRequest Vue 占位宿主上报的原生插件槽矩形（窗口内容坐标，逻辑像素）。
// Visible=false 或宽高≤0 表示暂时收起原生 WebView（如弹窗遮挡期间）。
type PluginSlotRequest struct {
	PluginID string  `json:"pluginId"`
	PageID   string  `json:"pageId"`
	Page     string  `json:"page"`
	ItemID   string  `json:"itemId,omitempty"`
	MountUID string  `json:"mountUid,omitempty"`
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
	Width    float64 `json:"width"`
	Height   float64 `json:"height"`
	Visible  bool    `json:"visible"`
}

// ---- 018 M3 待整理分诊 / Rediscover 与 M4 基础 AI 动作 IPC ----

// SnoozeItemsRequest 延后请求：itemIds 为条目 ID 列表（组卡封面 ID 会展开到全组），days 缺省 3。
// SetThumbPriorityRequest 前端可见区条目优先顺序（019）。
type SetThumbPriorityRequest struct {
	ItemIDs []string `json:"itemIds"`
}

type SnoozeItemsRequest struct {
	ItemIDs []string `json:"itemIds"`
	Days    int      `json:"days,omitempty"`
}

// UnsnoozeItemsRequest 撤销延后请求（整批单步撤回）。
type UnsnoozeItemsRequest struct {
	ItemIDs []string `json:"itemIds"`
}

// BatchMutationResponse 批量写操作回执：Affected 为实际写入条目数。
type BatchMutationResponse struct {
	Affected int    `json:"affected"`
	Updated  int    `json:"updated"`
	Message  string `json:"message,omitempty"`
}

// AIProviderPresetDTO 提供方一键预设（与 ai.AIProviderPreset 一一对应）。
type AIProviderPresetDTO struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Kind           string `json:"kind"`
	BaseURL        string `json:"baseUrl"`
	Description    string `json:"description"`
	RequiresAPIKey bool   `json:"requiresApiKey"`
}

// RunAIActionRequest 基础 AI 动作请求：action 为 summarize/translate/key_points，
// targetLang 为可选目标语言代码（zh/en/ja/ko/fr/de/es 等），selection 为可选划选文本（优先于条目正文）。
type RunAIActionRequest struct {
	ItemID     string `json:"itemId"`
	Action     string `json:"action"`
	TargetLang string `json:"targetLang,omitempty"`
	Selection  string `json:"selection,omitempty"`
}

// RunAIActionResponse 基础 AI 动作结果：Output 为产出正文，CurrentNote 为当前备注基线（供前端 Diff 对比 / CAS 写回）。
type RunAIActionResponse struct {
	Output      string `json:"output"`
	Model       string `json:"model"`
	Action      string `json:"action"`
	CurrentNote string `json:"currentNote"`
}

// ApplyAIActionNoteRequest 把 AI 产出追加到备注：expectedNote 为前端看到的备注基线（CAS 校验）。
type ApplyAIActionNoteRequest struct {
	ItemID       string `json:"itemId"`
	Content      string `json:"content"`
	ExpectedNote string `json:"expectedNote"`
}

// SaveAIActionMarkdownRequest 另存派生 Markdown：targetMountUid 为空时存到来源条目所在挂载。
type SaveAIActionMarkdownRequest struct {
	ItemID         string `json:"itemId"`
	Title          string `json:"title,omitempty"`
	Content        string `json:"content"`
	TargetMountUID string `json:"targetMountUid,omitempty"`
}

// ---- 018 M5 语义检索与相似素材 IPC ----

// SimilarItemsRequest 相似素材请求：space=auto 时图片优先用 image 特征、无则退回 text；其余用 text。limit 缺省 12。
type SimilarItemsRequest struct {
	ItemID string `json:"itemId"`
	Space  string `json:"space,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// EmbeddingStatusDTO 语义嵌入状态：当前激活文本/图片模型、已索引条数、总条目数、运行态与最近错误。
type EmbeddingStatusDTO struct {
	TextModel  string `json:"textModel"`
	ImageModel string `json:"imageModel"`
	Indexed    int    `json:"indexed"`
	Total      int    `json:"total"`
	Running    bool   `json:"running"`
	LastError  string `json:"lastError,omitempty"`
}
