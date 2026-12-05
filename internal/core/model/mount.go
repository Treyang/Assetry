package model

import (
	"strings"
	"time"
)

// MountKind 标识挂载点的来源类别。
type MountKind string

const (
	MountKindUser              MountKind = "user"
	MountKindSystemInbox       MountKind = "system_inbox"
	MountKindSystemCollections MountKind = "system_collections"
	MountKindLegacyLibrary     MountKind = "legacy_library"
)

// AssetTier 表示内容在沉淀生命周期中的归属阶段（资产 vs 原始资料）。
type AssetTier string

const (
	AssetTierAsset  AssetTier = "asset"
	AssetTierSource AssetTier = "source"
)

// MountDefaultTier 表示文件夹级默认归属（资产区 / 原始资料区 / 混合工作区）。
type MountDefaultTier string

const (
	MountDefaultTierAsset  MountDefaultTier = "asset"
	MountDefaultTierSource MountDefaultTier = "source"
	MountDefaultTierMixed  MountDefaultTier = "mixed"
)

// Valid 判断文件夹默认归属枚举是否合法。
func (t MountDefaultTier) Valid() bool {
	return t == MountDefaultTierAsset || t == MountDefaultTierSource || t == MountDefaultTierMixed
}

// DisplayName 返回文件夹默认归属的中文展示名。
func (t MountDefaultTier) DisplayName() string {
	switch t {
	case MountDefaultTierAsset:
		return "资产"
	case MountDefaultTierSource:
		return "原始资料"
	case MountDefaultTierMixed:
		return "混合"
	default:
		return "资产"
	}
}

// DefaultTierForScannedFile 返回扫描/外部放入该文件夹时的条目默认阶段。
// 混合工作区（mixed）扫入外部文件默认归原始资料，应用内新建笔记另走 DefaultTierForAuthoredFile。
func (t MountDefaultTier) DefaultTierForScannedFile() AssetTier {
	if t == MountDefaultTierAsset {
		return AssetTierAsset
	}
	return AssetTierSource
}

// DefaultTierForAuthoredFile 返回用户在应用内直接新建文件时的条目默认阶段。
// 原始资料区新建默认归原始资料，资产区与混合工作区新建笔记默认归资产。
func (t MountDefaultTier) DefaultTierForAuthoredFile() AssetTier {
	if t == MountDefaultTierSource {
		return AssetTierSource
	}
	return AssetTierAsset
}

// MountTemplate 描述文件夹的工作台视图与新建模板（与默认归属正交）。
type MountTemplate string

const (
	MountTemplateGallery MountTemplate = "gallery"
	MountTemplateJournal MountTemplate = "journal"
	MountTemplateDocs    MountTemplate = "docs"
)

// Valid 判断工作台模板枚举是否合法。
func (t MountTemplate) Valid() bool {
	return t == MountTemplateGallery || t == MountTemplateJournal || t == MountTemplateDocs
}

// DisplayName 返回工作台模板的中文名。
func (t MountTemplate) DisplayName() string {
	switch t {
	case MountTemplateJournal:
		return "日记"
	case MountTemplateDocs:
		return "文档"
	default:
		return "画廊"
	}
}

// MountCapability 表示挂载目录允许的文件操作权限级别。
type MountCapability string

const (
	MountCapabilityReadOnly     MountCapability = "read_only"
	MountCapabilityManagedTrash MountCapability = "managed_trash"
	MountCapabilityReadWrite    MountCapability = "read_write"
)

// Valid 判断挂载权限级别是否合法。
func (c MountCapability) Valid() bool {
	return c == MountCapabilityReadOnly || c == MountCapabilityManagedTrash || c == MountCapabilityReadWrite
}

// CanWrite 返回是否允许在该挂载目录内新建、编辑、重命名或写入文件。
func (c MountCapability) CanWrite() bool {
	return c == MountCapabilityReadWrite
}

// CanTrash 返回是否允许将目录内文件移入系统废纸篓（支持撤回）。
func (c MountCapability) CanTrash() bool {
	return c == MountCapabilityReadWrite || c == MountCapabilityManagedTrash
}

// MountState 表示挂载点的在线可用状态。
type MountState string

const (
	MountStateOnline  MountState = "online"
	MountStateOffline MountState = "offline"
	MountStateRemoved MountState = "removed"
)

// ItemSpace 区分条目的顶层逻辑空间：挂载目录空间 vs 独立收藏夹空间。
type ItemSpace string

const (
	ItemSpaceMount      ItemSpace = "mount"
	ItemSpaceCollection ItemSpace = "collection"
)

// RelationKind 描述资产与原始资料/收藏之间的逻辑血缘类型。
type RelationKind string

const (
	RelationDerivedFrom  RelationKind = "derived_from"
	RelationPromotedFrom RelationKind = "promoted_from"
	RelationSavedFrom    RelationKind = "saved_from"
)

// Valid 判断血缘类型是否合法。
func (k RelationKind) Valid() bool {
	return k == RelationDerivedFrom || k == RelationPromotedFrom || k == RelationSavedFrom
}

// Mount 描述登记在全局索引库中的一个平级文件夹挂载点（只承载事实数据）。
type Mount struct {
	ID               int64
	UID              string
	Kind             MountKind
	DefaultTier      MountDefaultTier
	Template         MountTemplate
	Capability       MountCapability
	DisplayName      string
	RootPath         string
	VolumeUUID       string
	RootDev          int64
	RootInode        int64
	LegacyLibraryUID string
	ExcludeRules     []string
	State            MountState
	SortOrder        int
	CreatedAt        time.Time
	UpdatedAt        time.Time
	LastScanAt       time.Time
}

// IsSystemHidden 返回该挂载是否为内部托管目录（如收藏夹媒体目录，不在侧栏文件夹区展示）。
func (m Mount) IsSystemHidden() bool {
	return m.Kind == MountKindSystemCollections
}

// ItemRelation 记录一条跨条目有向血缘（FromUID 衍生/提升/转存自 ToUID）。
type ItemRelation struct {
	FromUID   string
	ToUID     string
	Kind      RelationKind
	CreatedAt time.Time
}

// KindGroup 表示搜索栏固定的 6 个大类型分组（纯查询映射，不改底层 AssetKind）。
type KindGroup string

const (
	KindGroupAll      KindGroup = ""
	KindGroupImage    KindGroup = "image"
	KindGroupVideo    KindGroup = "video"
	KindGroupAudio    KindGroup = "audio"
	KindGroupDocument KindGroup = "document"
	KindGroupCode     KindGroup = "code"
	KindGroupOther    KindGroup = "other"
)

// AllKindGroups 按界面展示顺序返回固定的 6 个检索大类型。
func AllKindGroups() []KindGroup {
	return []KindGroup{
		KindGroupImage,
		KindGroupVideo,
		KindGroupAudio,
		KindGroupDocument,
		KindGroupCode,
		KindGroupOther,
	}
}

// DisplayName 返回大类型的中文展示名。
func (g KindGroup) DisplayName() string {
	switch g {
	case KindGroupImage:
		return "图片"
	case KindGroupVideo:
		return "视频"
	case KindGroupAudio:
		return "音频"
	case KindGroupDocument:
		return "文档"
	case KindGroupCode:
		return "代码"
	case KindGroupOther:
		return "其他"
	default:
		return "全部类型"
	}
}

// KindGroupOf 将细粒度 AssetKind 映射到固定的 6 个大类型；link/note 专属收藏夹，返回空串。
func KindGroupOf(kind AssetKind) KindGroup {
	switch kind {
	case AssetKindImage:
		return KindGroupImage
	case AssetKindVideo:
		return KindGroupVideo
	case AssetKindAudio:
		return KindGroupAudio
	case AssetKindPDF, AssetKindDoc, AssetKindText, AssetKindWeb:
		return KindGroupDocument
	case AssetKindCode:
		return KindGroupCode
	case AssetKindArchive, AssetKindOther:
		return KindGroupOther
	case AssetKindLink, AssetKindNote:
		return ""
	default:
		return KindGroupOther
	}
}

// NormalizeExt 统一规范化文件扩展名（去空白、小写、保证以点开头；空串原样返回）。
func NormalizeExt(ext string) string {
	s := strings.ToLower(strings.TrimSpace(ext))
	if s == "" {
		return ""
	}
	if !strings.HasPrefix(s, ".") {
		s = "." + s
	}
	return s
}
