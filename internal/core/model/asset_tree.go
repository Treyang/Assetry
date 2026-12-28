package model

import "time"

// TreeBranch 表示资产树中的逻辑分组节点，独立于磁盘目录结构。
type TreeBranch struct {
	ID        string
	ParentID  string
	Name      string
	SortOrder int
	CreatedAt time.Time
	UpdatedAt time.Time
}

// AssetVersion 表示某一份资产的单个不可变演进切片。
type AssetVersion struct {
	ItemUID     string
	VersionNum  int
	SnapshotSHA string
	ContentKind string
	ByteSize    int64
	Note        string
	MimeType    string
	Ext         string
	CreatedAt   time.Time
}

// TreePlacement 记录已精选资产在树上的逻辑挂靠位置与展示版本固定策略。
type TreePlacement struct {
	ItemUID       string
	BranchID      string
	SortOrder     int
	UsageHint     string
	PinnedVersion int // 0 表示跟随最新版本；>=1 表示固定展示该版本
	Retired       bool
	UpdatedAt     time.Time
}

// AssetTreeNode 表示前端渲染树所需的聚合节点（分支或已精选资产）。
type AssetTreeNode struct {
	ID            string
	ParentID      string
	NodeKind      string // "branch" | "asset"
	Name          string
	AssetKind     string
	ItemID        string
	ItemUID       string
	SortOrder     int
	UsageHint     string
	PinnedVersion int
	LatestVersion int
	Offline       bool
	SourceLabel   string
	Versions      []AssetVersion
}

// AssetTreeState 是资产树完整读快照（无精选内容时 Nodes 仅含空切片或未空分支）。
type AssetTreeState struct {
	Branches []TreeBranch
	Nodes    []AssetTreeNode
}
