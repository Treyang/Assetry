package facade

import (
	"assetry/internal/core"
	"assetry/internal/core/model"
	"context"
	"strings"
)

type (
	AssetVersionDTO struct {
		VersionNum  int    `json:"versionNum"`
		SnapshotSHA string `json:"snapshotSha"`
		ContentKind string `json:"contentKind"`
		ByteSize    int64  `json:"byteSize"`
		Note        string `json:"note"`
		MimeType    string `json:"mimeType"`
		Ext         string `json:"ext"`
		CreatedAt   string `json:"createdAt"`
		MediaURL    string `json:"mediaUrl,omitempty"`
	}
	AssetTreeNodeDTO struct {
		ID            string            `json:"id"`
		ParentID      string            `json:"parentId"`
		NodeKind      string            `json:"nodeKind"`
		Name          string            `json:"name"`
		AssetKind     string            `json:"assetKind,omitempty"`
		ItemID        string            `json:"itemId,omitempty"`
		ItemUID       string            `json:"itemUid,omitempty"`
		SortOrder     int               `json:"sortOrder"`
		UsageHint     string            `json:"usageHint,omitempty"`
		PinnedVersion int               `json:"pinnedVersion,omitempty"`
		LatestVersion int               `json:"latestVersion,omitempty"`
		Offline       bool              `json:"offline,omitempty"`
		SourceLabel   string            `json:"sourceLabel,omitempty"`
		Versions      []AssetVersionDTO `json:"versions,omitempty"`
	}
	AssetTreeResponse struct {
		Nodes []AssetTreeNodeDTO `json:"nodes"`
	}
	AssetVersionsResponse struct {
		ItemID        string            `json:"itemId"`
		PinnedVersion int               `json:"pinnedVersion"`
		LatestVersion int               `json:"latestVersion"`
		Versions      []AssetVersionDTO `json:"versions"`
	}
	AssetVersionContentDTO struct {
		Version AssetVersionDTO `json:"version"`
		Text    string          `json:"text"`
	}
	CreateTreeBranchRequest struct {
		ParentID string `json:"parentId"`
		Name     string `json:"name"`
	}
	RenameTreeBranchRequest struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	MoveTreeNodeRequest struct {
		ID             string `json:"id"`
		TargetParentID string `json:"targetParentId"`
		BeforeID       string `json:"beforeId"`
	}
	CurateAssetRequest struct {
		ItemID    string `json:"itemId"`
		BranchID  string `json:"branchId"`
		UsageHint string `json:"usageHint"`
		Note      string `json:"note"`
	}
	CommitAssetVersionRequest struct {
		ItemID  string `json:"itemId"`
		Content string `json:"content"`
		Note    string `json:"note"`
	}
	PinAssetVersionRequest struct {
		ItemID     string `json:"itemId"`
		VersionNum int    `json:"versionNum"`
	}
	ReadAssetVersionRequest struct {
		ItemID     string `json:"itemId"`
		VersionNum int    `json:"versionNum"`
	}
)

func toAssetVersionDTO(v model.AssetVersion) AssetVersionDTO {
	mediaURL := ""
	if v.ContentKind == "image" && v.SnapshotSHA != "" {
		mediaURL = "assetry-media://snapshot/" + v.SnapshotSHA
	}
	return AssetVersionDTO{
		VersionNum:  v.VersionNum,
		SnapshotSHA: v.SnapshotSHA,
		ContentKind: v.ContentKind,
		ByteSize:    v.ByteSize,
		Note:        v.Note,
		MimeType:    v.MimeType,
		Ext:         v.Ext,
		CreatedAt:   formatTime(v.CreatedAt),
		MediaURL:    mediaURL,
	}
}

func (s *Service) GetAssetTree(ctx context.Context) (AssetTreeResponse, error) {
	out := AssetTreeResponse{Nodes: []AssetTreeNodeDTO{}}
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		state, err := st.GetAssetTree()
		if err != nil {
			return err
		}
		out.Nodes = make([]AssetTreeNodeDTO, 0, len(state.Nodes))
		for _, n := range state.Nodes {
			dto := AssetTreeNodeDTO{
				ID:            n.ID,
				ParentID:      n.ParentID,
				NodeKind:      n.NodeKind,
				Name:          n.Name,
				AssetKind:     n.AssetKind,
				ItemID:        n.ItemID,
				ItemUID:       n.ItemUID,
				SortOrder:     n.SortOrder,
				UsageHint:     n.UsageHint,
				PinnedVersion: n.PinnedVersion,
				LatestVersion: n.LatestVersion,
				Offline:       n.Offline,
				SourceLabel:   n.SourceLabel,
			}
			if len(n.Versions) > 0 {
				dto.Versions = make([]AssetVersionDTO, len(n.Versions))
				for i, v := range n.Versions {
					dto.Versions[i] = toAssetVersionDTO(v)
				}
			}
			out.Nodes = append(out.Nodes, dto)
		}
		return nil
	})
	return out, err
}

func (s *Service) CreateTreeBranch(ctx context.Context, req CreateTreeBranchRequest) (AssetTreeNodeDTO, error) {
	var dto AssetTreeNodeDTO
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		b, err := st.CreateTreeBranch(req.ParentID, req.Name)
		if err != nil {
			return err
		}
		dto = AssetTreeNodeDTO{ID: b.ID, ParentID: b.ParentID, NodeKind: "branch", Name: b.Name, SortOrder: b.SortOrder}
		s.notifyChanged("tree")
		return nil
	})
	return dto, err
}

func (s *Service) RenameTreeBranch(ctx context.Context, req RenameTreeBranchRequest) error {
	return s.withStore(ctx, func(st *core.LibraryStore) error {
		if err := st.RenameTreeBranch(req.ID, req.Name); err != nil {
			return err
		}
		s.notifyChanged("tree")
		return nil
	})
}

func (s *Service) DeleteTreeBranch(ctx context.Context, branchID string) error {
	return s.withStore(ctx, func(st *core.LibraryStore) error {
		if err := st.DeleteTreeBranch(branchID); err != nil {
			return err
		}
		s.notifyChanged("tree")
		return nil
	})
}

func (s *Service) MoveTreeNode(ctx context.Context, req MoveTreeNodeRequest) error {
	return s.withStore(ctx, func(st *core.LibraryStore) error {
		if err := st.MoveTreeNode(req.ID, req.TargetParentID, req.BeforeID); err != nil {
			return err
		}
		s.notifyChanged("tree")
		return nil
	})
}

func (s *Service) CurateAsset(ctx context.Context, req CurateAssetRequest) (AssetVersionDTO, error) {
	var dto AssetVersionDTO
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		v, err := st.CurateAsset(req.ItemID, req.BranchID, req.UsageHint, req.Note)
		if err != nil {
			return err
		}
		dto = toAssetVersionDTO(v)
		s.notifyChanged("tree")
		return nil
	})
	return dto, err
}

func (s *Service) CommitAssetVersion(ctx context.Context, req CommitAssetVersionRequest) (AssetVersionDTO, error) {
	var dto AssetVersionDTO
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		v, err := st.CommitAssetVersion(req.ItemID, req.Content, req.Note)
		if err != nil {
			return err
		}
		dto = toAssetVersionDTO(v)
		s.notifyChanged("tree")
		return nil
	})
	return dto, err
}

func (s *Service) SetAssetPinnedVersion(ctx context.Context, req PinAssetVersionRequest) error {
	return s.withStore(ctx, func(st *core.LibraryStore) error {
		if err := st.SetAssetPinnedVersion(req.ItemID, req.VersionNum); err != nil {
			return err
		}
		s.notifyChanged("tree")
		return nil
	})
}

func (s *Service) RetireTreeAsset(ctx context.Context, itemID string) error {
	return s.withStore(ctx, func(st *core.LibraryStore) error {
		if err := st.RetireTreeAsset(strings.TrimSpace(itemID)); err != nil {
			return err
		}
		s.notifyChanged("tree")
		return nil
	})
}

func (s *Service) GetAssetVersions(ctx context.Context, itemID string) (AssetVersionsResponse, error) {
	out := AssetVersionsResponse{ItemID: strings.TrimSpace(itemID), Versions: []AssetVersionDTO{}}
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		versions, pinned, err := st.GetAssetVersions(itemID)
		if err != nil {
			return err
		}
		out.PinnedVersion = pinned
		if len(versions) > 0 {
			out.LatestVersion = versions[len(versions)-1].VersionNum
			out.Versions = make([]AssetVersionDTO, len(versions))
			for i, v := range versions {
				out.Versions[i] = toAssetVersionDTO(v)
			}
		}
		return nil
	})
	return out, err
}

func (s *Service) ReadAssetVersionContent(ctx context.Context, req ReadAssetVersionRequest) (AssetVersionContentDTO, error) {
	var out AssetVersionContentDTO
	err := s.withStore(ctx, func(st *core.LibraryStore) error {
		v, text, err := st.ReadAssetVersionText(req.ItemID, req.VersionNum)
		if err != nil {
			return err
		}
		out = AssetVersionContentDTO{Version: toAssetVersionDTO(v), Text: text}
		return nil
	})
	return out, err
}
