package model

import (
	"strings"
	"time"
)

type MountKind string

const (
	MountKindUser              MountKind = "user"
	MountKindSystemInbox       MountKind = "system_inbox"
	MountKindSystemCollections MountKind = "system_collections"
	MountKindLegacyLibrary     MountKind = "legacy_library"
	// MountKindSystemScreenshots 是 Go 层内置截屏挂载标识。注意：SQLite V4 mounts.kind
	// CHECK 仅允许 user/system_inbox/system_collections/legacy_library（历史迁移已冻结），
	// 故数据库内以 "user" 落盘，读取时按数据目录内 screenshots 根路径归一为此标识（见 hub.go）。
	MountKindSystemScreenshots MountKind = "system_screenshots"
)

type AssetTier string

const (
	AssetTierAsset  AssetTier = "asset"
	AssetTierSource AssetTier = "source"
)

type MountDefaultTier string

const (
	MountDefaultTierAsset  MountDefaultTier = "asset"
	MountDefaultTierSource MountDefaultTier = "source"
	MountDefaultTierMixed  MountDefaultTier = "mixed"
)

func (t MountDefaultTier) Valid() bool {
	return t == MountDefaultTierAsset || t == MountDefaultTierSource || t == MountDefaultTierMixed
}

func (t MountDefaultTier) DisplayName() string {
	switch t {
	case MountDefaultTierSource:
		return "原始资料"
	case MountDefaultTierMixed:
		return "混合"
	default:
		return "资产"
	}
}

func (t MountDefaultTier) DefaultTierForScannedFile() AssetTier {
	if t == MountDefaultTierAsset {
		return AssetTierAsset
	}
	return AssetTierSource
}

func (t MountDefaultTier) DefaultTierForAuthoredFile() AssetTier {
	if t == MountDefaultTierSource {
		return AssetTierSource
	}
	return AssetTierAsset
}

type MountTemplate string

const (
	MountTemplateGallery MountTemplate = "gallery"
	MountTemplateJournal MountTemplate = "journal"
	MountTemplateDocs    MountTemplate = "docs"
)

func (t MountTemplate) Valid() bool {
	return t == MountTemplateGallery || t == MountTemplateJournal || t == MountTemplateDocs
}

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

type MountCapability string

const (
	MountCapabilityReadOnly     MountCapability = "read_only"
	MountCapabilityManagedTrash MountCapability = "managed_trash"
	MountCapabilityReadWrite    MountCapability = "read_write"
)

func (c MountCapability) Valid() bool {
	return c == MountCapabilityReadOnly || c == MountCapabilityManagedTrash || c == MountCapabilityReadWrite
}
func (c MountCapability) CanWrite() bool { return c == MountCapabilityReadWrite }
func (c MountCapability) CanTrash() bool {
	return c == MountCapabilityReadWrite || c == MountCapabilityManagedTrash
}

type MountState string

const (
	MountStateOnline  MountState = "online"
	MountStateOffline MountState = "offline"
	MountStateRemoved MountState = "removed"
)

type ItemSpace string

const (
	ItemSpaceMount      ItemSpace = "mount"
	ItemSpaceCollection ItemSpace = "collection"
)

type RelationKind string

const (
	RelationDerivedFrom  RelationKind = "derived_from"
	RelationPromotedFrom RelationKind = "promoted_from"
	RelationSavedFrom    RelationKind = "saved_from"
)

func (k RelationKind) Valid() bool {
	return k == RelationDerivedFrom || k == RelationPromotedFrom || k == RelationSavedFrom
}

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

func (m Mount) IsSystemHidden() bool { return m.Kind == MountKindSystemCollections }

type ItemRelation struct {
	FromUID   string
	ToUID     string
	Kind      RelationKind
	CreatedAt time.Time
}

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

func AllKindGroups() []KindGroup {
	return []KindGroup{KindGroupImage, KindGroupVideo, KindGroupAudio, KindGroupDocument, KindGroupCode, KindGroupOther}
}

var kindGroupNames = map[KindGroup]string{
	KindGroupImage: "图片", KindGroupVideo: "视频", KindGroupAudio: "音频",
	KindGroupDocument: "文档", KindGroupCode: "代码", KindGroupOther: "其他",
}

func (g KindGroup) DisplayName() string {
	if name, ok := kindGroupNames[g]; ok {
		return name
	}
	return "全部类型"
}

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
	case AssetKindLink, AssetKindNote:
		return ""
	default:
		return KindGroupOther
	}
}

func NormalizeExt(ext string) string {
	s := strings.ToLower(strings.TrimSpace(ext))
	if s == "" || strings.HasPrefix(s, ".") {
		return s
	}
	return "." + s
}
