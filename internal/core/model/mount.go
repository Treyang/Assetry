package model

import (
	"strings"
	"time"
)

type (
	MountKind        string
	AssetTier        string
	MountDefaultTier string
	MountTemplate    string
	MountCapability  string
	MountState       string
	ItemSpace        string
	RelationKind     string
	KindGroup        string
)

const (
	MountKindUser, MountKindSystemInbox, MountKindSystemCollections                MountKind        = "user", "system_inbox", "system_collections"
	MountKindLegacyLibrary, MountKindSystemScreenshots                             MountKind        = "legacy_library", "system_screenshots"
	AssetTierAsset, AssetTierSource                                                AssetTier        = "asset", "source"
	MountDefaultTierAsset, MountDefaultTierSource, MountDefaultTierMixed           MountDefaultTier = "asset", "source", "mixed"
	MountTemplateGallery, MountTemplateJournal, MountTemplateDocs                  MountTemplate    = "gallery", "journal", "docs"
	MountCapabilityReadOnly, MountCapabilityManagedTrash, MountCapabilityReadWrite MountCapability  = "read_only", "managed_trash", "read_write"
	MountStateOnline, MountStateOffline, MountStateRemoved                         MountState       = "online", "offline", "removed"
	ItemSpaceMount, ItemSpaceCollection                                            ItemSpace        = "mount", "collection"
	RelationDerivedFrom, RelationPromotedFrom, RelationSavedFrom                   RelationKind     = "derived_from", "promoted_from", "saved_from"
	KindGroupAll, KindGroupImage, KindGroupVideo, KindGroupAudio                   KindGroup        = "", "image", "video", "audio"
	KindGroupDocument, KindGroupCode, KindGroupOther                               KindGroup        = "document", "code", "other"
)

func (t MountDefaultTier) Valid() bool {
	return t == MountDefaultTierAsset || t == MountDefaultTierSource || t == MountDefaultTierMixed
}
func (t MountDefaultTier) DisplayName() string {
	return mapOr(map[MountDefaultTier]string{MountDefaultTierSource: "原始资料", MountDefaultTierMixed: "混合"}, t, "资产")
}

// 025 规格：挂载扫描与新建内容均默认进入原始资料，不再自动赋予资产身份。
func (t MountDefaultTier) DefaultTierForScannedFile() AssetTier {
	return AssetTierSource
}
func (t MountDefaultTier) DefaultTierForAuthoredFile() AssetTier {
	return AssetTierSource
}
func (t MountTemplate) Valid() bool {
	return t == MountTemplateGallery || t == MountTemplateJournal || t == MountTemplateDocs
}
func (t MountTemplate) DisplayName() string {
	return mapOr(map[MountTemplate]string{MountTemplateJournal: "日记", MountTemplateDocs: "文档"}, t, "画廊")
}
func (c MountCapability) Valid() bool {
	return c == MountCapabilityReadOnly || c == MountCapabilityManagedTrash || c == MountCapabilityReadWrite
}
func (c MountCapability) CanWrite() bool { return c == MountCapabilityReadWrite }
func (c MountCapability) CanTrash() bool {
	return c == MountCapabilityReadWrite || c == MountCapabilityManagedTrash
}
func (k RelationKind) Valid() bool {
	return k == RelationDerivedFrom || k == RelationPromotedFrom || k == RelationSavedFrom
}

type Mount struct {
	ID, RootDev, RootInode                                   int64
	UID, DisplayName, RootPath, VolumeUUID, LegacyLibraryUID string
	Kind                                                     MountKind
	DefaultTier                                              MountDefaultTier
	Template                                                 MountTemplate
	Capability                                               MountCapability
	ExcludeRules                                             []string
	State                                                    MountState
	SortOrder                                                int
	CreatedAt, UpdatedAt, LastScanAt                         time.Time
}

func (m Mount) IsSystemHidden() bool { return m.Kind == MountKindSystemCollections }

type ItemRelation struct {
	FromUID, ToUID string
	Kind           RelationKind
	CreatedAt      time.Time
}

func AllKindGroups() []KindGroup {
	return []KindGroup{KindGroupImage, KindGroupVideo, KindGroupAudio, KindGroupDocument, KindGroupCode, KindGroupOther}
}

var kindGroupNames = map[KindGroup]string{KindGroupImage: "图片", KindGroupVideo: "视频", KindGroupAudio: "音频", KindGroupDocument: "文档", KindGroupCode: "代码", KindGroupOther: "其他"}

func (g KindGroup) DisplayName() string { return mapOr(kindGroupNames, g, "全部类型") }

var assetKindToGroup = map[AssetKind]KindGroup{AssetKindImage: KindGroupImage, AssetKindVideo: KindGroupVideo, AssetKindAudio: KindGroupAudio, AssetKindPDF: KindGroupDocument, AssetKindDoc: KindGroupDocument, AssetKindText: KindGroupDocument, AssetKindWeb: KindGroupDocument, AssetKindCode: KindGroupCode, AssetKindLink: "", AssetKindNote: ""}

func KindGroupOf(kind AssetKind) KindGroup { return mapOr(assetKindToGroup, kind, KindGroupOther) }
func NormalizeExt(ext string) string {
	if len(ext) >= 2 && ext[0] == '.' {
		clean := true
		for i := 1; i < len(ext); i++ {
			c := ext[i]
			if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')) {
				clean = false
				break
			}
		}
		if clean {
			return ext
		}
	}
	s := strings.ToLower(strings.TrimSpace(ext))
	if s == "" || strings.HasPrefix(s, ".") {
		return s
	}
	return "." + s
}
