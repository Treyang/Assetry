package facade

import (
	"assetry/internal/core"
	"context"
)

// CreateTag 新建空标签（0 条目也会保留在侧栏标签列表中）。
func (s *Service) CreateTag(ctx context.Context, req CreateTagRequest) (TagMutationResultDTO, error) {
	return mutateStoreVal(s, ctx, "tag:create", func(st *core.LibraryStore) (TagMutationResultDTO, error) {
		name, err := st.CreateTag(req.Name)
		if err != nil {
			return TagMutationResultDTO{}, err
		}
		s.invalidateBootstrapCache()
		return TagMutationResultDTO{Tag: name, Affected: 0}, nil
	})
}

// RenameTag 重命名标签，同步更新所有携带该标签的条目与 FTS5。
func (s *Service) RenameTag(ctx context.Context, req RenameTagRequest) (TagMutationResultDTO, error) {
	return mutateStoreVal(s, ctx, "tag:rename", func(st *core.LibraryStore) (TagMutationResultDTO, error) {
		n, err := st.EditTag("rename", req.OldName, req.NewName)
		if err != nil {
			return TagMutationResultDTO{}, err
		}
		s.invalidateBootstrapCache()
		return TagMutationResultDTO{Tag: req.NewName, Affected: n}, nil
	})
}

// DeleteTag 删除标签定义并从所有条目上移除（绝不删除图片/文件）。
func (s *Service) DeleteTag(ctx context.Context, req DeleteTagRequest) (TagMutationResultDTO, error) {
	return mutateStoreVal(s, ctx, "tag:delete", func(st *core.LibraryStore) (TagMutationResultDTO, error) {
		n, err := st.EditTag("delete", req.Name, "")
		if err != nil {
			return TagMutationResultDTO{}, err
		}
		s.invalidateBootstrapCache()
		return TagMutationResultDTO{Tag: req.Name, Affected: n}, nil
	})
}

type TagEditRequest struct {
	Action string `json:"action"`
	Name   string `json:"name"`
	Value  string `json:"value"`
}

func (s *Service) EditTag(ctx context.Context, req TagEditRequest) (TagMutationResultDTO, error) {
	return mutateStoreVal(s, ctx, "tag:edit", func(st *core.LibraryStore) (TagMutationResultDTO, error) {
		n, err := st.EditTag(req.Action, req.Name, req.Value)
		if err == nil {
			s.invalidateBootstrapCache()
		}
		return TagMutationResultDTO{Tag: req.Name, Affected: n}, err
	})
}
