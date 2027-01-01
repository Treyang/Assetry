package facade

import (
	"assetry/internal/core"
	"assetry/internal/core/ai"
)

type (
	CountsDTO struct {
		All         int `json:"all"`
		Assets      int `json:"assets"`
		Collections int `json:"collections"`
		Untagged    int `json:"untagged"`
	}
	MountDTO struct {
		UID        string `json:"uid"`
		Name       string `json:"name"`
		RootPath   string `json:"rootPath"`
		Kind       string `json:"kind"`
		Capability string `json:"capability"`
		State      string `json:"state"`
		ItemCount  int    `json:"itemCount"`
		ViewMode   string `json:"viewMode"`
		IsSystem   bool   `json:"isSystem"`
		// Hidden 标记不在资产库「文件夹」列表渲染的内置目录（「全部」的 system_inbox 与 system_screenshots），
		// 前端靠它把截屏与「全部」从文件夹列表移出，同时保留挂载信息用于截屏隔离判断。
		Hidden bool `json:"hidden,omitempty"`
	}
	TagCountDTO struct {
		Tag   string `json:"tag"`
		Count int    `json:"count"`
	}
	ExtCountDTO struct {
		Ext   string `json:"ext"`
		Label string `json:"label"`
		Count int    `json:"count"`
	}
	ItemSummaryDTO struct {
		ID             string   `json:"id"`
		UID            string   `json:"uid"`
		Title          string   `json:"title"`
		Kind           string   `json:"kind"`
		Ext            string   `json:"ext"`
		SizeBytes      int64    `json:"sizeBytes"`
		PixelWidth     int      `json:"pixelWidth"`
		PixelHeight    int      `json:"pixelHeight"`
		AspectRatio    float64  `json:"aspectRatio"`
		MountUID       string   `json:"mountUid"`
		Space          string   `json:"space"`
		AssetTier      string   `json:"assetTier"`
		TierLocked     bool     `json:"tierLocked"`
		SourceURL      string   `json:"sourceUrl"`
		CreatedAt      string   `json:"createdAt"`
		UpdatedAt      string   `json:"updatedAt"`
		MediaURL       string   `json:"mediaUrl"`
		ThumbURL       string   `json:"thumbUrl"`
		OCRStatus      string   `json:"ocrStatus"`
		Missing        bool     `json:"missing"`
		BlurHash       string   `json:"blurhash,omitempty"`
		DominantColors []string `json:"dominantColors,omitempty"`
		PreviewText    string   `json:"previewText,omitempty"`
		MotionUID      string   `json:"motionUid,omitempty"`
		HoverHTMLURL   string   `json:"hoverHtmlUrl,omitempty"`
	}
	ItemGroupDTO struct {
		Key           string         `json:"key"`
		Cover         ItemSummaryDTO `json:"cover"`
		MemberCount   int            `json:"memberCount"`
		HasVideo      bool           `json:"hasVideo"`
		HoverVideoURL string         `json:"hoverVideoUrl,omitempty"`
		Tags          []string       `json:"tags"`
		DisplayTitle  string         `json:"displayTitle"`
	}
	BootstrapResponse struct {
		Catalog          core.TagCatalog `json:"catalog"`
		HubDataDir       string          `json:"hubDataDir"`
		IsReadOnly       bool            `json:"isReadOnly"`
		Counts           CountsDTO       `json:"counts"`
		UntaggedPreviews []string        `json:"untaggedPreviews,omitempty"`
		Mounts           []MountDTO      `json:"mounts"`
		Tags             []TagCountDTO   `json:"tags"`
		CanUndoDelete    bool            `json:"canUndoDelete"`
		BannerToast      string          `json:"bannerToast,omitempty"`
	}
	SearchRequest struct {
		RelatedTag  string   `json:"relatedTag,omitempty"`
		Query       string   `json:"query"`
		Scope       string   `json:"scope"`
		MountUID    string   `json:"mountUid"`
		RelPath     string   `json:"relPath"`
		Platform    string   `json:"platform"`
		KindGroup   string   `json:"kindGroup"`
		Exts        []string `json:"exts"`
		Tags        []string `json:"tags"`
		TagsAny     []string `json:"tagsAny,omitempty"`
		TagsNot     []string `json:"tagsNot,omitempty"`
		ScopePinned bool     `json:"scopePinned"`
		AssetsOnly  bool     `json:"assetsOnly,omitempty"`
		Limit       int      `json:"limit"`
		Offset      int      `json:"offset,omitempty"`
		Colors      []string `json:"colors,omitempty"`
		SortBy      string   `json:"sortBy,omitempty"`
		SearchMode  string   `json:"searchMode,omitempty"`
		// CreatedAfter / CreatedBefore 是截屏时间范围筛选的上下界（Unix 毫秒，0 表示不限），
		// 用于「全部截屏 / 今天 / 本周 / 清理档位」；判定基准是条目 created_at。
		CreatedAfter  int64 `json:"createdAfter,omitempty"`
		CreatedBefore int64 `json:"createdBefore,omitempty"`
	}
	ScreenshotCleanupRuleDTO struct {
		ID    string `json:"id"`
		Label string `json:"label"`
		Value int    `json:"value"`
		Unit  string `json:"unit"`
	}
	CreateTagRequest struct {
		Name string `json:"name"`
	}
	RenameTagRequest struct {
		OldName string `json:"oldName"`
		NewName string `json:"newName"`
	}
	DeleteTagRequest struct {
		Name string `json:"name"`
	}
	TagMutationResultDTO struct {
		Tag      string `json:"tag"`
		Affected int    `json:"affected"`
	}
	ScreenshotItemDTO struct {
		ID        string `json:"id"`
		UID       string `json:"uid"`
		Title     string `json:"title"`
		Ext       string `json:"ext"`
		SizeBytes int64  `json:"sizeBytes"`
		CreatedAt string `json:"createdAt"`
	}
	ScreenshotCleanupPreviewRequest struct {
		MonthsAgo int   `json:"monthsAgo"`
		CutoffMs  int64 `json:"cutoffMs,omitempty"`
	}
	ScreenshotCleanupPreviewDTO struct {
		MonthsAgo  int                 `json:"monthsAgo"`
		Cutoff     string              `json:"cutoff"`
		Count      int                 `json:"count"`
		Skipped    int                 `json:"skipped"`
		SizeBytes  int64               `json:"sizeBytes"`
		Items      []ScreenshotItemDTO `json:"items"`
		CanCleanup bool                `json:"canCleanup"`
	}
	ScreenshotCleanupResultDTO struct {
		Deleted   int    `json:"deleted"`
		Skipped   int    `json:"skipped"`
		SizeBytes int64  `json:"sizeBytes"`
		CanUndo   bool   `json:"canUndo"`
		Message   string `json:"message"`
	}
	MoveScreenshotsRequest struct {
		ItemIDs []string `json:"itemIds"`
	}
	MoveScreenshotsResultDTO struct {
		Moved   int    `json:"moved"`
		Message string `json:"message"`
	}
	// 031 精确去重：范围仅资产库普通条目，收藏夹与截屏永远不进入。
	DuplicateItemDTO struct {
		ID              string `json:"id"`
		UID             string `json:"uid"`
		Title           string `json:"title"`
		Ext             string `json:"ext"`
		Storage         string `json:"storage"`
		MountUID        string `json:"mountUid"`
		MountName       string `json:"mountName"`
		RelPath         string `json:"relPath"`
		SizeBytes       int64  `json:"sizeBytes"`
		CreatedAt       string `json:"createdAt"`
		InPlace         bool   `json:"inPlace"`
		Protected       bool   `json:"protected"`
		ProtectedReason string `json:"protectedReason,omitempty"`
		TreePinned      bool   `json:"treePinned"`
		HasRelations    bool   `json:"hasRelations"`
		TagCount        int    `json:"tagCount"`
		HasNote         bool   `json:"hasNote"`
		OCRReady        bool   `json:"ocrReady"`
		// NeedsInPlaceConfirm 表示移除该项会把用户库内原文件移入系统废纸篓，必须二次确认。
		NeedsInPlaceConfirm bool   `json:"needsInPlaceConfirm"`
		ThumbURL            string `json:"thumbUrl,omitempty"`
		MediaURL            string `json:"mediaUrl,omitempty"`
	}
	DuplicateGroupDTO struct {
		SHA256             string             `json:"sha256"`
		SizeBytes          int64              `json:"sizeBytes"`
		Items              []DuplicateItemDTO `json:"items"`
		RecommendedKeepUID string             `json:"recommendedKeepUid"`
		KeepLockedUID      string             `json:"keepLockedUid,omitempty"`
		ProtectedOnly      bool               `json:"protectedOnly"`
		SafeToBulkMerge    bool               `json:"safeToBulkMerge"`
		RemovableCount     int                `json:"removableCount"`
		RemovableBytes     int64              `json:"removableBytes"`
	}
	DuplicateScanDTO struct {
		Groups         []DuplicateGroupDTO `json:"groups"`
		GroupCount     int                 `json:"groupCount"`
		RemovableCount int                 `json:"removableCount"`
		RemovableBytes int64               `json:"removableBytes"`
		SafeGroupCount int                 `json:"safeGroupCount"`
		Scanned        int                 `json:"scanned"`
		Hashed         int                 `json:"hashed"`
		Skipped        int                 `json:"skipped"`
		CanScan        bool                `json:"canScan"`
	}
	DuplicateBadgeDTO struct {
		Groups int `json:"groups"`
	}
	DuplicateMergePreviewRequest struct {
		KeepID    string   `json:"keepId"`
		RemoveIDs []string `json:"removeIds"`
	}
	DuplicateMergePreviewDTO struct {
		KeepID                 string   `json:"keepId"`
		KeepUID                string   `json:"keepUid"`
		KeepTitle              string   `json:"keepTitle"`
		RemoveIDs              []string `json:"removeIds"`
		RemoveCount            int      `json:"removeCount"`
		RemoveBytes            int64    `json:"removeBytes"`
		MergedTags             []string `json:"mergedTags"`
		AddedTags              []string `json:"addedTags"`
		MergedNote             string   `json:"mergedNote"`
		NoteChanged            bool     `json:"noteChanged"`
		AppendedSources        []string `json:"appendedSources"`
		Relations              int      `json:"relations"`
		RequiresInPlaceConfirm bool     `json:"requiresInPlaceConfirm"`
		CanMerge               bool     `json:"canMerge"`
		Problem                string   `json:"problem,omitempty"`
	}
	DuplicateMergeRequest struct {
		KeepID         string   `json:"keepId"`
		RemoveIDs      []string `json:"removeIds"`
		ConfirmInPlace bool     `json:"confirmInPlace"`
		NoteOverride   string   `json:"noteOverride"`
	}
	DuplicateMergeResultDTO struct {
		Status     string   `json:"status"`
		Message    string   `json:"message"`
		KeepID     string   `json:"keepId"`
		Removed    int      `json:"removed"`
		CanUndo    bool     `json:"canUndo"`
		MergedTags []string `json:"mergedTags"`
		MergedNote string   `json:"mergedNote"`
	}
	BatchMergeDuplicatesResultDTO struct {
		Groups  int    `json:"groups"`
		Removed int    `json:"removed"`
		Bytes   int64  `json:"bytes"`
		Skipped int    `json:"skipped"`
		CanUndo bool   `json:"canUndo"`
		Message string `json:"message"`
	}
	DuplicateAINoteRequest struct {
		KeepID    string   `json:"keepId"`
		RemoveIDs []string `json:"removeIds"`
	}
	DuplicateAINoteDTO struct {
		Note  string `json:"note"`
		Model string `json:"model"`
	}
	// 032 视觉相似图去重与 3D 建模弱提示（M2）。
	VisualDuplicateItemDTO struct {
		ID                  string  `json:"id"`
		UID                 string  `json:"uid"`
		Title               string  `json:"title"`
		Ext                 string  `json:"ext"`
		Storage             string  `json:"storage"`
		MountUID            string  `json:"mountUid"`
		MountName           string  `json:"mountName"`
		RelPath             string  `json:"relPath"`
		SizeBytes           int64   `json:"sizeBytes"`
		CreatedAt           string  `json:"createdAt"`
		PixelWidth          int     `json:"pixelWidth"`
		PixelHeight         int     `json:"pixelHeight"`
		ThumbURL            string  `json:"thumbUrl,omitempty"`
		MediaURL            string  `json:"mediaUrl,omitempty"`
		InPlace             bool    `json:"inPlace"`
		Protected           bool    `json:"protected"`
		ProtectedReason     string  `json:"protectedReason,omitempty"`
		TreePinned          bool    `json:"treePinned"`
		HasRelations        bool    `json:"hasRelations"`
		TagCount            int     `json:"tagCount"`
		HasNote             bool    `json:"hasNote"`
		OCRReady            bool    `json:"ocrReady"`
		NeedsInPlaceConfirm bool    `json:"needsInPlaceConfirm"`
		Similarity          float64 `json:"similarity"`
	}
	VisualDuplicateGroupDTO struct {
		Key                string                   `json:"key"`
		Items              []VisualDuplicateItemDTO `json:"items"`
		RecommendedKeepUID string                   `json:"recommendedKeepUid"`
		KeepLockedUID      string                   `json:"keepLockedUid,omitempty"`
		ProtectedOnly      bool                     `json:"protectedOnly"`
		MinSimilarity      float64                  `json:"minSimilarity"`
	}
	VisualDuplicateScanRequest struct {
		Threshold float64 `json:"threshold"`
	}
	VisualDuplicateScanDTO struct {
		ImageGroups []VisualDuplicateGroupDTO `json:"imageGroups"`
		ModelGroups []VisualDuplicateGroupDTO `json:"modelGroups"`
		Indexed     int                       `json:"indexed"`
		Total       int                       `json:"total"`
		Threshold   float64                   `json:"threshold"`
		Running     bool                      `json:"running"`
		CanIndex    bool                      `json:"canIndex"`
	}
	VisualPairRequest struct {
		UIDA string `json:"uidA"`
		UIDB string `json:"uidB"`
	}
	VisualPairResultDTO struct {
		Status  string `json:"status"`
		Message string `json:"message"`
		FromUID string `json:"fromUid,omitempty"`
		ToUID   string `json:"toUid,omitempty"`
		Ignored bool   `json:"ignored"`
	}
	VisualPairLinkRequest struct {
		KeepID  string `json:"keepId"`
		OtherID string `json:"otherId"`
	}
	IgnoredDuplicatePairDTO struct {
		Key     string `json:"key"`
		AUID    string `json:"aUid"`
		BUID    string `json:"bUid"`
		ATitle  string `json:"aTitle"`
		BTitle  string `json:"bTitle"`
		AExists bool   `json:"aExists"`
		BExists bool   `json:"bExists"`
	}
	IgnoredDuplicatePairsDTO struct {
		Pairs []IgnoredDuplicatePairDTO `json:"pairs"`
		Count int                       `json:"count"`
	}
	VisualIndexTriggerDTO struct {
		Pending int    `json:"pending"`
		Message string `json:"message"`
	}
	SearchResponse struct {
		Groups        []ItemGroupDTO `json:"groups"`
		Total         int            `json:"total"`
		AvailableExts []ExtCountDTO  `json:"availableExts"`
		TopTags       []TagCountDTO  `json:"topTags"`
		Revision      string         `json:"revision"`
		NextOffset    int            `json:"nextOffset"`
	}
	RelationLinkDTO struct {
		UID     string `json:"uid"`
		Title   string `json:"title"`
		Kind    string `json:"kind"`
		Missing bool   `json:"missing,omitempty"`
	}
	ItemDetailDTO struct {
		SuggestedTags []string `json:"suggestedTags,omitempty"`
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
	EditableTextDTO struct {
		ItemID  string `json:"itemId"`
		Content string `json:"content"`
		Size    int64  `json:"size"`
		MtimeNs string `json:"mtimeNs"`
		Sha256  string `json:"sha256"`
	}
	TextBaselineDTO struct {
		Size    int64  `json:"size"`
		MtimeNs string `json:"mtimeNs"`
		Sha256  string `json:"sha256"`
	}
	SaveTextRequest struct {
		ItemID      string          `json:"itemId"`
		Content     string          `json:"content"`
		Expected    TextBaselineDTO `json:"expected"`
		BaseSize    int64           `json:"baseSize,omitempty"`
		BaseMtimeNs string          `json:"baseMtimeNs,omitempty"`
		BaseSha256  string          `json:"baseSha256,omitempty"`
	}
	CreateNoteRequest struct {
		MountUID     string   `json:"mountUid"`
		Title        string   `json:"title"`
		Body         string   `json:"body"`
		Tags         []string `json:"tags"`
		JournalToday bool     `json:"journalToday"`
	}
	UpdateItemMetaRequest struct {
		ItemID string  `json:"itemId"`
		Title  *string `json:"title"`
		Note   *string `json:"note"`
	}
	BatchTagRequest struct {
		ItemIDs []string `json:"itemIds"`
		Tag     string   `json:"tag"`
	}
	RemoveTagRequest struct {
		ItemID string `json:"itemId"`
		Tag    string `json:"tag"`
	}
	SetTierRequest struct {
		ItemIDs []string `json:"itemIds"`
		Tier    string   `json:"tier"`
		Unlock  bool     `json:"unlock,omitempty"`
	}
	MoveToMountRequest struct {
		ItemIDs        []string `json:"itemIds"`
		TargetMountUID string   `json:"targetMountUid"`
	}
	BatchResultDTO struct {
		Affected int    `json:"affected"`
		Updated  int    `json:"updated"`
		Message  string `json:"message,omitempty"`
	}
	BatchMutationResponse = BatchResultDTO
	DeleteItemsRequest    struct {
		ItemIDs   []string `json:"itemIds"`
		Confirmed bool     `json:"confirmed"`
	}
	DeleteResultDTO struct {
		Outcome      string `json:"outcome"`
		Message      string `json:"message"`
		PendingTitle string `json:"pendingTitle"`
		PendingCount int    `json:"pendingCount"`
		CanUndo      bool   `json:"canUndo"`
	}
	UndoResultDTO struct {
		Restored bool   `json:"restored"`
		ItemID   string `json:"itemId"`
		Title    string `json:"title"`
		Message  string `json:"message"`
		CanUndo  bool   `json:"canUndo"`
	}
	OpenItemRequest struct {
		Displayed bool   `json:"displayed,omitempty"`
		ItemID    string `json:"itemId"`
		Action    string `json:"action"`
	}
	StartItemDragRequest struct {
		Displayed bool     `json:"displayed,omitempty"`
		ItemIDs   []string `json:"itemIds"`
		Width     float32  `json:"width,omitempty"`
		Height    float32  `json:"height,omitempty"`
	}
	StartItemDragResponse struct {
		Started bool `json:"started"`
	}
	CopyRefRequest struct {
		Displayed bool   `json:"displayed,omitempty"`
		ItemID    string `json:"itemId"`
		Kind      string `json:"kind"`
	}
	CopyRefResponse struct {
		Text string `json:"text"`
	}
	AddMountRequest struct {
		Path        string `json:"path"`
		DisplayName string `json:"displayName"`
		Name        string `json:"name,omitempty"`
		DefaultTier string `json:"defaultTier"`
		Template    string `json:"template"`
		Capability  string `json:"capability"`
	}
	CreateWorkspaceRequest struct {
		Name        string `json:"name"`
		ParentDir   string `json:"parentDir"`
		DisplayName string `json:"displayName"`
		DefaultTier string `json:"defaultTier"`
		Template    string `json:"template"`
		Capability  string `json:"capability"`
	}
	DropFilesRequest struct {
		Paths          []string `json:"paths"`
		TargetMountUID string   `json:"targetMountUid"`
	}
	TreeNodeDTO struct {
		Path       string        `json:"path"`
		Name       string        `json:"name"`
		Depth      int           `json:"depth"`
		FileCount  int           `json:"fileCount"`
		TotalCount int           `json:"totalCount"`
		Children   []TreeNodeDTO `json:"children"`
	}
	RenameMountRequest struct {
		MountUID string `json:"mountUid"`
		Name     string `json:"name"`
	}
	UpdateMountPropsRequest struct {
		MountUID   string `json:"mountUid"`
		Name       string `json:"name,omitempty"`
		Capability string `json:"capability,omitempty"`
		Template   string `json:"template,omitempty"`
	}
	DissolveMountRequest struct {
		MountUID    string `json:"mountUid"`
		RemoveItems bool   `json:"removeItems"`
	}
	DissolveMountResponse struct {
		Moved       int    `json:"moved"`
		RemoveItems bool   `json:"removeItems"`
		Message     string `json:"message"`
	}
	RenameItemRequest struct {
		ItemID  string `json:"itemId"`
		NewName string `json:"newName"`
	}
	SaveCollectionRequest struct {
		ItemID         string `json:"itemId"`
		TargetMountUID string `json:"targetMountUid"`
	}
	ExportResultDTO struct {
		Canceled     bool   `json:"canceled"`
		OutputPath   string `json:"outputPath"`
		ItemCount    int    `json:"itemCount"`
		GroupCount   int    `json:"groupCount"`
		BytesWritten int64  `json:"bytesWritten"`
	}
	RelocateMountRequest struct {
		MountUID string `json:"mountUid"`
		NewPath  string `json:"newPath"`
	}
	CorruptStateDTO struct {
		IsActive         bool   `json:"isActive"`
		ErrorText        string `json:"errorText"`
		LatestBackupPath string `json:"latestBackupPath"`
		ReadOnlyMode     bool   `json:"readOnlyMode"`
	}
	PendingPairDTO struct {
		ExtensionID   string `json:"extensionId"`
		ExtensionName string `json:"extensionName"`
		Origin        string `json:"origin"`
	}
	BridgeStatusDTO struct {
		Running     bool            `json:"running"`
		Port        int             `json:"port"`
		PairedCount int             `json:"pairedCount"`
		ErrorText   string          `json:"errorText,omitempty"`
		PendingPair *PendingPairDTO `json:"pendingPair,omitempty"`
	}
	ResolvePairingRequest struct {
		Approve bool `json:"approve"`
	}
	CapturePrefsDTO struct {
		AutoTakeover        bool `json:"autoTakeover"`
		AllowOverrideCustom bool `json:"allowOverrideCustom"`
	}
	HotkeyBindingDTO struct {
		Enabled     bool   `json:"enabled"`
		Accelerator string `json:"accelerator"`
	}
	HotkeysPrefsDTO struct {
		QuickSearch HotkeyBindingDTO `json:"quickSearch"`
		QuickNote   HotkeyBindingDTO `json:"quickNote"`
		ToggleNotch HotkeyBindingDTO `json:"toggleNotch"`
	}
	HotkeyActionStatusDTO struct {
		Action      string `json:"action"`
		Label       string `json:"label"`
		Accelerator string `json:"accelerator"`
		Enabled     bool   `json:"enabled"`
		Registered  bool   `json:"registered"`
		ErrorText   string `json:"errorText,omitempty"`
	}
	DesktopIntegrationStatusDTO struct {
		Packaged    bool                    `json:"packaged"`
		OpenAtLogin bool                    `json:"openAtLogin"`
		LoginError  string                  `json:"loginError,omitempty"`
		Hotkeys     []HotkeyActionStatusDTO `json:"hotkeys"`
	}
	SetOpenAtLoginRequest struct {
		Enabled bool `json:"enabled"`
	}
	CollectionPlatformDTO struct {
		ID          string   `json:"id"`
		Label       string   `json:"label"`
		Hosts       []string `json:"hosts"`
		BookmarkURL string   `json:"bookmarkUrl,omitempty"`
		Enabled     bool     `json:"enabled"`
		Builtin     bool     `json:"builtin"`
	}
	ImportBookmarksRequest struct {
		PlatformID string   `json:"platformId,omitempty"`
		ExtraTags  []string `json:"extraTags,omitempty"`
	}
	ImportBookmarksContentRequest struct {
		Content    string   `json:"content"`
		FormatHint string   `json:"formatHint,omitempty"`
		PlatformID string   `json:"platformId,omitempty"`
		ExtraTags  []string `json:"extraTags,omitempty"`
	}
	ImportBookmarksResultDTO struct {
		Canceled bool   `json:"canceled"`
		Source   string `json:"source,omitempty"`
		Total    int    `json:"total"`
		Imported int    `json:"imported"`
		Skipped  int    `json:"skipped"`
		Failed   int    `json:"failed"`
		Message  string `json:"message"`
	}
	PreferencesDTO struct {
		DisplayName            string                     `json:"displayName"`
		Initials               string                     `json:"initials"`
		AvatarTone             string                     `json:"avatarTone"`
		Email                  string                     `json:"email"`
		Role                   string                     `json:"role"`
		Bio                    string                     `json:"bio"`
		ThemePreset            string                     `json:"themePreset"`
		PrimaryHex             string                     `json:"primaryHex"`
		SurfaceHex             string                     `json:"surfaceHex"`
		FontFamily             string                     `json:"fontFamily"`
		FontSizePx             int                        `json:"fontSizePx"`
		NotchEnabled           bool                       `json:"notchEnabled"`
		NotchHoverExpand       bool                       `json:"notchHoverExpand"`
		NotchHoverDelayMs      int                        `json:"notchHoverDelayMs"`
		NotchShowRecent        bool                       `json:"notchShowRecent"`
		NotchShowQuickText     bool                       `json:"notchShowQuickText"`
		NotchShowOrganize      bool                       `json:"notchShowOrganize"`
		DefaultDropMountUID    string                     `json:"defaultDropMountUid"`
		LastWorkspaceDir       string                     `json:"lastWorkspaceDir"`
		AppVersion             string                     `json:"appVersion"`
		FontScale              float32                    `json:"fontScale,omitempty"`
		SmartViews             []SmartViewPresetDTO       `json:"smartViews"`
		CollectionPlatforms    []CollectionPlatformDTO    `json:"collectionPlatforms,omitempty"`
		ScreenshotCleanupRules []ScreenshotCleanupRuleDTO `json:"screenshotCleanupRules"`
		NotchLine              NotchLinePrefsDTO          `json:"notchLine"`
		AvailableNotchEntries  []NotchEntryDescriptorDTO  `json:"availableNotchEntries"`
		Capture                *CapturePrefsDTO           `json:"capture,omitempty"`
		Hotkeys                *HotkeysPrefsDTO           `json:"hotkeys,omitempty"`
		ThemeMode              string                     `json:"themeMode,omitempty"`
		AccentTone             string                     `json:"accentTone,omitempty"`
		AccentHex              string                     `json:"accentHex,omitempty"`
		GridView               string                     `json:"gridView,omitempty"`
		GridDensity            *float64                   `json:"gridDensity,omitempty"`
		GridSize               *float64                   `json:"gridSize,omitempty"`
		ShowCardTitles         *bool                      `json:"showCardTitles,omitempty"`
	}
	CaptureStatusDTO struct {
		Enabled          bool   `json:"enabled"`
		Active           bool   `json:"active"`
		TargetDir        string `json:"targetDir"`
		ConflictKind     string `json:"conflictKind"`
		ConflictMessage  string `json:"conflictMessage,omitempty"`
		OriginalLocation string `json:"originalLocation,omitempty"`
		HasBackupLock    bool   `json:"hasBackupLock"`
	}
	SetCaptureTakeoverRequest struct {
		Enabled               bool `json:"enabled"`
		ConfirmCustomOverride bool `json:"confirmCustomOverride,omitempty"`
	}
	TileStyleDTO struct {
		Size   string `json:"size"`
		Skin   string `json:"skin"`
		Accent string `json:"accent,omitempty"`
	}
	NotchLineEntryPrefDTO struct {
		Key     string `json:"key"`
		Enabled bool   `json:"enabled"`
		Order   int    `json:"order"`
	}
	NotchLinePrefsDTO struct {
		Entries         []NotchLineEntryPrefDTO `json:"entries"`
		StyleOverrides  map[string]TileStyleDTO `json:"styleOverrides"`
		DefaultItemSize string                  `json:"defaultItemSize"`
		DefaultItemSkin string                  `json:"defaultItemSkin"`
		Pins            []string                `json:"pins"`
		Dismissed       []string                `json:"dismissed"`
		ClearedAt       int64                   `json:"clearedAt"`
	}
	NotchEntryDescriptorDTO struct {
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
	SmartViewPresetDTO struct {
		Colors      []string `json:"colors,omitempty"`
		SortBy      string   `json:"sortBy,omitempty"`
		KeywordOnly bool     `json:"keywordOnly,omitempty"`
		ID          string   `json:"id"`
		Name        string   `json:"name"`
		Query       string   `json:"query"`
		Scope       string   `json:"scope"`
		MountUID    string   `json:"mountUid,omitempty"`
		Platform    string   `json:"platform,omitempty"`
		KindGroup   string   `json:"kindGroup"`
		Exts        []string `json:"exts"`
		Tags        []string `json:"tags"`
		TagsAny     []string `json:"tagsAny,omitempty"`
		TagsNot     []string `json:"tagsNot,omitempty"`
		ScopePinned bool     `json:"scopePinned"`
		AssetsOnly  bool     `json:"assetsOnly,omitempty"`
		RelPath     string   `json:"relPath,omitempty"`
		CreatedAt   string   `json:"createdAt"`
	}
	AISettingsResponse struct {
		Settings    ai.AISettings          `json:"settings"`
		LoadWarning string                 `json:"loadWarning,omitempty"`
		Progress    core.AISummaryProgress `json:"progress"`
	}
	TestAIProviderRequest struct {
		Provider ai.AIProvider `json:"provider"`
		Model    string        `json:"model"`
	}
	AIRuleTrialRequest struct {
		Rule   ai.AIFeatureRule `json:"rule"`
		ItemID string           `json:"itemId"`
	}
	PluginAssetsWriteDTO struct {
		Targets []string `json:"targets"`
		Kinds   []string `json:"kinds"`
	}
	PluginSidebarPageDTO struct {
		ID    string `json:"id"`
		Title string `json:"title"`
		Page  string `json:"page"`
		Icon  string `json:"icon,omitempty"`
	}
	PluginMountMatchDTO struct {
		Templates []string `json:"templates,omitempty"`
		Kinds     []string `json:"kinds,omitempty"`
	}
	PluginMountViewDTO struct {
		ID    string              `json:"id"`
		Title string              `json:"title"`
		Page  string              `json:"page"`
		Match PluginMountMatchDTO `json:"match,omitempty"`
	}
	PluginInspectorMatchDTO struct {
		Kinds []string `json:"kinds,omitempty"`
		Exts  []string `json:"exts,omitempty"`
	}
	PluginInspectorHeightDTO struct {
		Min int `json:"min,omitempty"`
		Max int `json:"max,omitempty"`
	}
	PluginInspectorSectionDTO struct {
		ID     string                   `json:"id"`
		Title  string                   `json:"title"`
		Page   string                   `json:"page"`
		Match  PluginInspectorMatchDTO  `json:"match,omitempty"`
		Height PluginInspectorHeightDTO `json:"height,omitempty"`
	}
	PluginEntryActionDTO struct {
		Type   string `json:"type"`
		Page   string `json:"page,omitempty"`
		Route  string `json:"route,omitempty"`
		Width  int    `json:"width,omitempty"`
		Height int    `json:"height,omitempty"`
	}
	PluginNotchEntryDTO struct {
		ID     string               `json:"id"`
		Title  string               `json:"title"`
		Icon   string               `json:"icon,omitempty"`
		Action PluginEntryActionDTO `json:"action"`
		Badge  bool                 `json:"badge,omitempty"`
	}
	PluginInfoDTO struct {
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
	EnablePluginRequest struct {
		PluginID    string   `json:"pluginId"`
		Permissions []string `json:"permissions,omitempty"`
	}
	UninstallPluginRequest struct {
		PluginID   string `json:"pluginId"`
		RemoveData bool   `json:"removeData"`
	}
	SetMountPluginViewRequest struct {
		MountUID string `json:"mountUid"`
		ViewKey  string `json:"viewKey"`
	}
	OverlayToastDTO struct {
		ID       int64  `json:"id"`
		Message  string `json:"message"`
		ShowUndo bool   `json:"showUndo,omitempty"`
	}
	OverlayTooltipDTO struct {
		Visible bool    `json:"visible"`
		Text    string  `json:"text,omitempty"`
		X       float64 `json:"x,omitempty"`
		Y       float64 `json:"y,omitempty"`
	}
	PluginSlotRequest struct {
		PluginID string     `json:"pluginId"`
		PageID   string     `json:"pageId"`
		Page     string     `json:"page"`
		ItemID   string     `json:"itemId,omitempty"`
		MountUID string     `json:"mountUid,omitempty"`
		X        float64    `json:"x"`
		Y        float64    `json:"y"`
		Width    float64    `json:"width"`
		Height   float64    `json:"height"`
		Radii    [4]float64 `json:"radii,omitempty"`
		Visible  bool       `json:"visible"`
	}
	SetThumbPriorityRequest struct {
		ItemIDs []string `json:"itemIds"`
	}
	AIProviderPresetDTO struct {
		ID             string `json:"id"`
		Name           string `json:"name"`
		Kind           string `json:"kind"`
		BaseURL        string `json:"baseUrl"`
		Description    string `json:"description"`
		RequiresAPIKey bool   `json:"requiresApiKey"`
	}
	RunAIActionRequest struct {
		ItemID     string `json:"itemId"`
		Action     string `json:"action"`
		TargetLang string `json:"targetLang,omitempty"`
		Selection  string `json:"selection,omitempty"`
		RequestID  string `json:"requestId,omitempty"`
	}
	RunAIActionResponse struct {
		Output      string `json:"output"`
		Model       string `json:"model"`
		Action      string `json:"action"`
		CurrentNote string `json:"currentNote"`
	}
	ApplyAIActionNoteRequest struct {
		ItemID       string `json:"itemId"`
		Content      string `json:"content"`
		ExpectedNote string `json:"expectedNote"`
	}
	SaveAIActionMarkdownRequest struct {
		ItemID         string `json:"itemId"`
		Title          string `json:"title,omitempty"`
		Content        string `json:"content"`
		TargetMountUID string `json:"targetMountUid,omitempty"`
	}
	SimilarItemsRequest struct {
		ItemID string `json:"itemId"`
		Space  string `json:"space,omitempty"`
		Limit  int    `json:"limit,omitempty"`
	}
	EmbeddingStatusDTO struct {
		TextModel  string `json:"textModel"`
		ImageModel string `json:"imageModel"`
		Indexed    int    `json:"indexed"`
		Total      int    `json:"total"`
		Running    bool   `json:"running"`
		LastError  string `json:"lastError,omitempty"`
	}
)
