package facade

// 本文件定义能力门面（015 M2）对外的全部 DTO 与请求结构。
// 约定：所有 JSON 字段统一 camelCase（Vue 3 前端直接消费），Go 侧字段名保持习惯缩写。
// 门面只暴露主窗与插件当下真实需要的字段，不提前塞入 M4 审批/审计/三方权限位。

import (
	"assetry/internal/core"
	"assetry/internal/core/ai"
)

// CountsDTO 是首屏统计：All 为全部条目数（与侧栏「全部」口径一致），
// Assets / Collections / Untagged 均按组卡去重后统计。
type CountsDTO struct {
	All         int `json:"all"`
	Assets      int `json:"assets"`
	Collections int `json:"collections"`
	Untagged    int `json:"untagged"`
}

// MountDTO 是一个文件夹挂载点的界面投影。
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

// TagCountDTO 是标签及其出现频次。
type TagCountDTO struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
}

// ExtCountDTO 是文件扩展名及其在当前结果集中的出现次数。
type ExtCountDTO struct {
	Ext   string `json:"ext"`
	Label string `json:"label"`
	Count int    `json:"count"`
}

// ItemSummaryDTO 是列表/画廊卡片的条目投影（不含正文与 Prompt 等重字段）。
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

// ItemGroupDTO 是画廊上的一张组卡（同一 X 推文的多张图等聚合成一组）。
type ItemGroupDTO struct {
	Key          string         `json:"key"`
	Cover        ItemSummaryDTO `json:"cover"`
	MemberCount  int            `json:"memberCount"`
	HasVideo     bool           `json:"hasVideo"`
	Tags         []string       `json:"tags"`
	DisplayTitle string         `json:"displayTitle"`
}

// BootstrapResponse 是首屏一次性拉取的启动数据。
type BootstrapResponse struct {
	HubDataDir    string        `json:"hubDataDir"`
	IsReadOnly    bool          `json:"isReadOnly"`
	Counts        CountsDTO     `json:"counts"`
	Mounts        []MountDTO    `json:"mounts"`
	Tags          []TagCountDTO `json:"tags"`
	CanUndoDelete bool          `json:"canUndoDelete"`
}

// SearchRequest 是一次检索请求；Scope 取 "all"|"assets"|"collections"|"untagged"|"mount"。
// 遵循 015 M1 直觉语义：有 Query 且 ScopePinned=false 时默认全库检索（含收藏夹）。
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
}

// SearchResponse 是一次检索的结果：组卡列表 + 全量总数 + 动态格式/标签候选。
type SearchResponse struct {
	Groups        []ItemGroupDTO `json:"groups"`
	Total         int            `json:"total"`
	AvailableExts []ExtCountDTO  `json:"availableExts"`
	TopTags       []TagCountDTO  `json:"topTags"`
}

// RelationLinkDTO 是一条来源链接（血缘里的原始资料/收藏）。
type RelationLinkDTO struct {
	UID   string `json:"uid"`
	Title string `json:"title"`
	Kind  string `json:"kind"`
}

// ItemDetailDTO 是检查器需要的条目详情：内嵌全部列表字段，另加正文与来源事实。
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
	Members       []ItemSummaryDTO  `json:"members"`
	CanEditText   bool              `json:"canEditText"`
}

// EditableTextDTO 是文本文件的编辑基线（内容 + 三元组；MtimeNs 用十进制字符串防 JS Number 53 位精度截断）。
type EditableTextDTO struct {
	ItemID  string `json:"itemId"`
	Content string `json:"content"`
	Size    int64  `json:"size"`
	MtimeNs string `json:"mtimeNs"`
	Sha256  string `json:"sha256"`
}

// TextBaselineDTO 是保存前复验的三元组基线（大小 + 十进制字符串纳秒 mtime + 内容哈希）。
type TextBaselineDTO struct {
	Size    int64  `json:"size"`
	MtimeNs string `json:"mtimeNs"`
	Sha256  string `json:"sha256"`
}

// SaveTextRequest 是一次文本保存请求（同时兼容 expected 嵌套基线与扁平 baseSize/baseMtimeNs/baseSha256）。
type SaveTextRequest struct {
	ItemID      string          `json:"itemId"`
	Content     string          `json:"content"`
	Expected    TextBaselineDTO `json:"expected"`
	BaseSize    int64           `json:"baseSize,omitempty"`
	BaseMtimeNs string          `json:"baseMtimeNs,omitempty"`
	BaseSha256  string          `json:"baseSha256,omitempty"`
}

// CreateNoteRequest 是一次新建笔记请求：MountUID 为空时新建独立收藏夹笔记。
// JournalToday 为 true 且 MountUID 非空时，先确保当天日记文件存在（不含正文写入）。
type CreateNoteRequest struct {
	MountUID     string   `json:"mountUid"`
	Title        string   `json:"title"`
	Body         string   `json:"body"`
	Tags         []string `json:"tags"`
	JournalToday bool     `json:"journalToday"`
}

// UpdateItemMetaRequest 是标题/备注更新请求：字段为 nil 表示不更新。
type UpdateItemMetaRequest struct {
	ItemID string  `json:"itemId"`
	Title  *string `json:"title"`
	Note   *string `json:"note"`
}

// BatchTagRequest 是批量打标请求。
type BatchTagRequest struct {
	ItemIDs []string `json:"itemIds"`
	Tag     string   `json:"tag"`
}

// RemoveTagRequest 是移除标签请求（按组整组移除）。
type RemoveTagRequest struct {
	ItemID string `json:"itemId"`
	Tag    string `json:"tag"`
}

// SetTierRequest 是批量切换资产/原始资料阶段请求（Tier 取 "asset"|"source"）。
type SetTierRequest struct {
	ItemIDs []string `json:"itemIds"`
	Tier    string   `json:"tier"`
}

// MoveToMountRequest 是批量移动到另一个可写文件夹的请求。
type MoveToMountRequest struct {
	ItemIDs        []string `json:"itemIds"`
	TargetMountUID string   `json:"targetMountUid"`
}

// BatchResultDTO 是批量操作的结果（Affected / Updated 同步输出，方便前后端调用方读取）。
type BatchResultDTO struct {
	Affected int    `json:"affected"`
	Updated  int    `json:"updated"`
	Message  string `json:"message,omitempty"`
}

// DeleteItemsRequest 是一次删除请求；Confirmed 为 true 时确认执行库内原文件删除。
type DeleteItemsRequest struct {
	ItemIDs   []string `json:"itemIds"`
	Confirmed bool     `json:"confirmed"`
}

// DeleteResultDTO 是删除请求的结果：Outcome 取 "performed"|"needs_confirm"|"failed"。
type DeleteResultDTO struct {
	Outcome      string `json:"outcome"`
	Message      string `json:"message"`
	PendingTitle string `json:"pendingTitle"`
	PendingCount int    `json:"pendingCount"`
	CanUndo      bool   `json:"canUndo"`
}

// UndoResultDTO 是撤回删除的结果。
type UndoResultDTO struct {
	Restored bool   `json:"restored"`
	ItemID   string `json:"itemId"`
	Title    string `json:"title"`
	Message  string `json:"message"`
	CanUndo  bool   `json:"canUndo"`
}

// OpenItemRequest 是打开条目请求（Action 取 "default"|"reveal"|"external"|"quicklook"）。
type OpenItemRequest struct {
	ItemID string `json:"itemId"`
	Action string `json:"action"`
}

// CopyRefRequest 是复制引用请求（Kind 取 "path"|"markdown"）。
type CopyRefRequest struct {
	ItemID string `json:"itemId"`
	Kind   string `json:"kind"`
}

// CopyRefResponse 返回真正写入剪贴板的文本，便于前端展示与自测。
type CopyRefResponse struct {
	Text string `json:"text"`
}

// AddMountRequest 是登记已有文件夹为挂载点的请求。
type AddMountRequest struct {
	Path        string `json:"path"`
	DisplayName string `json:"displayName"`
	Name        string `json:"name,omitempty"`
	DefaultTier string `json:"defaultTier"`
	Template    string `json:"template"`
	Capability  string `json:"capability"`
}

// CreateWorkspaceRequest 是新建工作区文件夹并立即挂载的请求：
// ParentDir 为空时默认落在 <数据目录>/workspaces/ 下。
type CreateWorkspaceRequest struct {
	Name        string `json:"name"`
	ParentDir   string `json:"parentDir"`
	DisplayName string `json:"displayName"`
	DefaultTier string `json:"defaultTier"`
	Template    string `json:"template"`
	Capability  string `json:"capability"`
}

// DropFilesRequest 是拖入文件的异步收容请求。
type DropFilesRequest struct {
	Paths          []string `json:"paths"`
	TargetMountUID string   `json:"targetMountUid"`
}

// TreeNodeDTO 是左栏文件夹树的单个目录节点：
// Path 为挂载内相对路径（POSIX 分隔），FileCount 为直接归属该层的已索引文件数，
// TotalCount 为整棵子树的文件合计（均来自已索引条目，零额外磁盘遍历）。
type TreeNodeDTO struct {
	Path       string        `json:"path"`
	Name       string        `json:"name"`
	Depth      int           `json:"depth"`
	FileCount  int           `json:"fileCount"`
	TotalCount int           `json:"totalCount"`
	Children   []TreeNodeDTO `json:"children"`
}

// RenameItemRequest 是文件独占重命名请求。
type RenameItemRequest struct {
	ItemID  string `json:"itemId"`
	NewName string `json:"newName"`
}

// SaveCollectionRequest 是收藏夹整组转存到可写挂载文件夹的请求。
type SaveCollectionRequest struct {
	ItemID         string `json:"itemId"`
	TargetMountUID string `json:"targetMountUid"`
}

// ExportResultDTO 是 Markdown / 元数据 JSON 导出结果。
type ExportResultDTO struct {
	Canceled     bool   `json:"canceled"`
	OutputPath   string `json:"outputPath"`
	ItemCount    int    `json:"itemCount"`
	GroupCount   int    `json:"groupCount"`
	BytesWritten int64  `json:"bytesWritten"`
}

// RelocateMountRequest 是离线文件夹重定位请求。
type RelocateMountRequest struct {
	MountUID string `json:"mountUid"`
	NewPath  string `json:"newPath"`
}

// UpdateMountCapabilityRequest 是挂载可写/只读两档切换请求。
type UpdateMountCapabilityRequest struct {
	MountUID   string `json:"mountUid"`
	Capability string `json:"capability"`
}

// CorruptStateDTO 是数据库损坏待恢复状态投影。
type CorruptStateDTO struct {
	IsActive         bool   `json:"isActive"`
	ErrorText        string `json:"errorText"`
	LatestBackupPath string `json:"latestBackupPath"`
	ReadOnlyMode     bool   `json:"readOnlyMode"`
}

// PendingPairDTO 描述一条等待用户审批的浏览器扩展配对请求。
type PendingPairDTO struct {
	ExtensionID   string `json:"extensionId"`
	ExtensionName string `json:"extensionName"`
	Origin        string `json:"origin"`
}

// BridgeStatusDTO 描述本地浏览器扩展桥接服务状态。
type BridgeStatusDTO struct {
	Running     bool            `json:"running"`
	Port        int             `json:"port"`
	PairedCount int             `json:"pairedCount"`
	ErrorText   string          `json:"errorText,omitempty"`
	PendingPair *PendingPairDTO `json:"pendingPair,omitempty"`
}

// ResolvePairingRequest 是用户审批扩展配对的指令。
type ResolvePairingRequest struct {
	Approve bool `json:"approve"`
}

// PreferencesDTO 是纯本地界面偏好（账户/外观主题与字号/顶部刘海快捷栏）。
type PreferencesDTO struct {
	DisplayName         string  `json:"displayName"`
	Initials            string  `json:"initials"`
	AvatarTone          string  `json:"avatarTone"`
	Email               string  `json:"email"`
	Role                string  `json:"role"`
	Bio                 string  `json:"bio"`
	ThemePreset         string  `json:"themePreset"`
	PrimaryHex          string  `json:"primaryHex"`
	SurfaceHex          string  `json:"surfaceHex"`
	FontFamily          string  `json:"fontFamily"`
	FontSizePx          int     `json:"fontSizePx"`
	NotchEnabled        bool    `json:"notchEnabled"`
	NotchHoverExpand    bool    `json:"notchHoverExpand"`
	NotchHoverDelayMs   int     `json:"notchHoverDelayMs"`
	NotchShowRecent     bool    `json:"notchShowRecent"`
	NotchShowQuickText  bool    `json:"notchShowQuickText"`
	NotchShowOrganize   bool    `json:"notchShowOrganize"`
	DefaultDropMountUID string  `json:"defaultDropMountUid"`
	LastWorkspaceDir    string  `json:"lastWorkspaceDir"`
	AppVersion          string  `json:"appVersion"`
	FontScale           float32 `json:"fontScale,omitempty"`
}

// AISettingsResponse 汇总 v2 AI 配置、加载告警与摘要补生成队列进度。
type AISettingsResponse struct {
	Settings    ai.AISettings          `json:"settings"`
	LoadWarning string                 `json:"loadWarning,omitempty"`
	Progress    core.AISummaryProgress `json:"progress"`
}

// TestAIProviderRequest 是测试单个 AI 提供方连通性的请求。
type TestAIProviderRequest struct {
	Provider ai.AIProvider `json:"provider"`
	Model    string        `json:"model"`
}

// AIRuleTrialRequest 是三段式试跑单条 AI 规则的请求。
type AIRuleTrialRequest struct {
	Rule   ai.AIFeatureRule `json:"rule"`
	ItemID string           `json:"itemId"`
}
