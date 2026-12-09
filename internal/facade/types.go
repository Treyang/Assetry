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
}

type ItemGroupDTO struct {
	Key          string         `json:"key"`
	Cover        ItemSummaryDTO `json:"cover"`
	MemberCount  int            `json:"memberCount"`
	HasVideo     bool           `json:"hasVideo"`
	Tags         []string       `json:"tags"`
	DisplayTitle string         `json:"displayTitle"`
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

type PreferencesDTO struct {
	DisplayName         string               `json:"displayName"`
	Initials            string               `json:"initials"`
	AvatarTone          string               `json:"avatarTone"`
	Email               string               `json:"email"`
	Role                string               `json:"role"`
	Bio                 string               `json:"bio"`
	ThemePreset         string               `json:"themePreset"`
	PrimaryHex          string               `json:"primaryHex"`
	SurfaceHex          string               `json:"surfaceHex"`
	FontFamily          string               `json:"fontFamily"`
	FontSizePx          int                  `json:"fontSizePx"`
	NotchEnabled        bool                 `json:"notchEnabled"`
	NotchHoverExpand    bool                 `json:"notchHoverExpand"`
	NotchHoverDelayMs   int                  `json:"notchHoverDelayMs"`
	NotchShowRecent     bool                 `json:"notchShowRecent"`
	NotchShowQuickText  bool                 `json:"notchShowQuickText"`
	NotchShowOrganize   bool                 `json:"notchShowOrganize"`
	DefaultDropMountUID string               `json:"defaultDropMountUid"`
	LastWorkspaceDir    string               `json:"lastWorkspaceDir"`
	AppVersion          string               `json:"appVersion"`
	FontScale           float32              `json:"fontScale,omitempty"`
	SmartViews          []SmartViewPresetDTO `json:"smartViews"`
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
