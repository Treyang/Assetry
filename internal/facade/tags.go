package facade

import (
	"assetry/internal/core"
	"context"
)

type TagEditRequest struct {
	Action string `json:"action"`
	Name   string `json:"name"`
	Value  string `json:"value"`
}

func (s *Service) tagEdit(ctx context.Context, reason, action, name, value, outTag string) (TagMutationResultDTO, error) {
	return mutateStoreVal(s, ctx, reason, func(st *core.LibraryStore) (TagMutationResultDTO, error) {
		n, err := st.EditTag(action, name, value)
		when(err == nil, s.invalidateBootstrapCache)
		return TagMutationResultDTO{Tag: outTag, Affected: n}, err
	})
}
func (s *Service) CreateTag(ctx context.Context, req CreateTagRequest) (TagMutationResultDTO, error) {
	return mutateStoreVal(s, ctx, "tag:create", func(st *core.LibraryStore) (TagMutationResultDTO, error) {
		name, err := st.CreateTag(req.Name)
		when(err == nil, s.invalidateBootstrapCache)
		return TagMutationResultDTO{Tag: name}, err
	})
}
func (s *Service) RenameTag(ctx context.Context, req RenameTagRequest) (TagMutationResultDTO, error) {
	return s.tagEdit(ctx, "tag:rename", "rename", req.OldName, req.NewName, req.NewName)
}
func (s *Service) DeleteTag(ctx context.Context, req DeleteTagRequest) (TagMutationResultDTO, error) {
	return s.tagEdit(ctx, "tag:delete", "delete", req.Name, "", req.Name)
}
func (s *Service) EditTag(ctx context.Context, req TagEditRequest) (TagMutationResultDTO, error) {
	return s.tagEdit(ctx, "tag:edit", req.Action, req.Name, req.Value, req.Name)
}
