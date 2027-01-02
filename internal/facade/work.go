package facade

import (
	"assetry/internal/core"
	"context"
)

func (s *Service) GetWorkDesk(ctx context.Context, req core.WorkQuery) (core.WorkDesk, error) {
	d, err := callStore(s, ctx, func(st *core.LibraryStore) (core.WorkDesk, error) { return st.GetWorkDesk(req) })
	when(err == nil, func() { d.Inspect() })
	return d, err
}
func (s *Service) EditWork(ctx context.Context, req core.WorkEdit) (string, error) {
	plan, err := callStore(s, ctx, func(st *core.LibraryStore) (core.WorkPlan, error) { return st.PlanWork(req) })
	if err != nil {
		return "", err
	}
	if err = plan.Prepare(); err != nil {
		return "", err
	}
	return mutateStoreVal(s, ctx, "tree", func(st *core.LibraryStore) (string, error) { return st.ApplyWork(plan) })
}
func (s *Service) ExportWork(ctx context.Context, req core.WorkExport) (string, error) {
	dir, err := s.PickDirectory(ctx, "选择接续文件夹的存放位置")
	if err != nil || dir == "" {
		return "", err
	}
	pkg, err := callStore(s, ctx, func(st *core.LibraryStore) (core.WorkPackage, error) { return st.PlanWorkExport(req) })
	if err != nil {
		return "", err
	}
	return pkg.Write(dir)
}
