package facade

import (
	"assetry/internal/core"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

func (s *Service) finishAddMount(st *core.LibraryStore, m model.Mount) MountDTO {
	s.invalidateBootstrapCache()
	s.notifyChanged("mount:add")
	if s.sys.RescanMount != nil {
		_ = s.sys.RescanMount(m.UID)
	} else {
		_, _ = st.ReconcileMount(m.UID)
	}
	return s.buildMountDTO(st, m)
}
func (s *Service) AddMount(ctx context.Context, req AddMountRequest) (MountDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (MountDTO, error) {
		req.DisplayName = nonEmpty(strings.TrimSpace(req.DisplayName), strings.TrimSpace(req.Name))
		opts, err := addMountOptions(req)
		if err != nil {
			return MountDTO{}, err
		}
		m, err := st.AddMount(req.Path, opts)
		if err != nil {
			return MountDTO{}, err
		}
		return s.finishAddMount(st, m), nil
	})
}
func (s *Service) CreateWorkspaceMount(ctx context.Context, req CreateWorkspaceRequest) (MountDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (MountDTO, error) {
		dir, err := libfs.CreateWorkspaceDirectory(st.HubDataDir(), req.ParentDir, req.Name)
		if err != nil {
			return MountDTO{}, err
		}
		opts, err := addMountOptions(AddMountRequest{Path: dir, DisplayName: nonEmpty(strings.TrimSpace(req.DisplayName), strings.TrimSpace(req.Name)), DefaultTier: req.DefaultTier, Template: nonEmpty(strings.TrimSpace(req.Template), string(model.MountTemplateDocs)), Capability: req.Capability})
		if err != nil {
			return MountDTO{}, err
		}
		m, err := st.AddMount(dir, opts)
		if err != nil {
			return MountDTO{}, err
		}
		return s.finishAddMount(st, m), nil
	})
}
func (s *Service) UpdateMountCapability(ctx context.Context, mountUID, capability string) (MountDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (MountDTO, error) {
		capVal, err := parseCapability(capability)
		if err != nil {
			return MountDTO{}, err
		}
		uid := strings.TrimSpace(mountUID)
		if err := st.UpdateMountCapability(uid, capVal); err != nil {
			return MountDTO{}, err
		}
		m, ok := st.MountByUID(uid)
		if !ok {
			return MountDTO{}, fmt.Errorf("找不到挂载文件夹: %s", mountUID)
		}
		s.invalidateBootstrapCache()
		s.notifyChanged("mount:update")
		return s.buildMountDTO(st, m), nil
	})
}
func (s *Service) RemoveMount(ctx context.Context, mountUID string) error {
	return s.withStore(ctx, func(st *core.LibraryStore) error {
		if err := st.RemoveMount(strings.TrimSpace(mountUID)); err != nil {
			return err
		}
		s.invalidateBootstrapCache()
		s.notifyChanged("mount:remove")
		return nil
	})
}
func (s *Service) RescanMount(ctx context.Context, mountUID string) error {
	return s.withStore(ctx, func(st *core.LibraryStore) error {
		uid := strings.TrimSpace(mountUID)
		if uid == "" {
			return errors.New("扫描请求缺少挂载 UID")
		}
		if s.sys.RescanMount != nil {
			return s.sys.RescanMount(uid)
		}
		if _, err := st.ReconcileMount(uid); err != nil {
			return err
		}
		s.notifyChanged("mount:rescan")
		return nil
	})
}
func (s *Service) IngestDroppedFiles(ctx context.Context, req DropFilesRequest) (BatchResultDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (BatchResultDTO, error) {
		if s.sys.DropIngest == nil {
			return BatchResultDTO{}, errDropIngestMissing
		}
		paths := normalizeTags(req.Paths)
		if len(paths) == 0 {
			return BatchResultDTO{}, errors.New("拖入请求缺少文件路径")
		}
		n, err := s.sys.DropIngest(paths, strings.TrimSpace(req.TargetMountUID))
		if err == nil {
			s.notifyChanged("ingest")
			s.triggerEmbeddingsNow()
		}
		return BatchResultDTO{Affected: n, Updated: n}, err
	})
}
func makeMountDTO(m model.Mount, count int, items []model.AssetItem) MountDTO {
	return MountDTO{UID: m.UID, Name: m.DisplayName, RootPath: m.RootPath, Kind: string(m.Kind), Capability: string(m.Capability), State: string(m.State), ItemCount: count, ViewMode: core.InferMountViewMode(m, items), IsSystem: m.Kind != model.MountKindUser}
}
func (s *Service) buildMountDTO(st *core.LibraryStore, m model.Mount) MountDTO {
	items, count := st.ReadItemsView(), 0
	for _, g := range st.ReadGroupsView() {
		if g.Cover.MountUID == m.UID && !isCollectionGroup(g) && !st.IsCollectionBoundItem(g.Cover) {
			count++
		}
	}
	return makeMountDTO(m, count, items)
}
func addMountOptions(req AddMountRequest) (core.AddMountOptions, error) {
	opts := core.AddMountOptions{DisplayName: strings.TrimSpace(req.DisplayName), DefaultTier: model.MountDefaultTier(strings.TrimSpace(req.DefaultTier)), Template: model.MountTemplate(strings.TrimSpace(req.Template))}
	if opts.DefaultTier != "" && !opts.DefaultTier.Valid() {
		return core.AddMountOptions{}, fmt.Errorf("无效的文件夹默认归属: %q", req.DefaultTier)
	}
	if opts.Template != "" && !opts.Template.Valid() {
		return core.AddMountOptions{}, fmt.Errorf("无效的工作台模板: %q", req.Template)
	}
	var err error
	opts.Capability, err = parseCapability(req.Capability)
	return opts, err
}
func parseCapability(raw string) (model.MountCapability, error) {
	switch c := model.MountCapability(strings.TrimSpace(raw)); c {
	case "", model.MountCapabilityReadWrite, model.MountCapabilityReadOnly:
		return c, nil
	default:
		return "", fmt.Errorf("无效的挂载权限: %q（只允许 read_write / read_only）", raw)
	}
}
func (s *Service) ListTreeNodes(ctx context.Context, mountUID string) ([]TreeNodeDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) ([]TreeNodeDTO, error) {
		return buildTreeNodes(st.ReadItemsView(), strings.TrimSpace(mountUID)), nil
	})
}

type treeNode struct {
	path, name          string
	depth, files, total int
	children            []*treeNode
}

func buildTreeNodes(items []model.AssetItem, mountUID string) []TreeNodeDTO {
	if mountUID == "" {
		return []TreeNodeDTO{}
	}
	var roots []*treeNode
	index := map[string]*treeNode{}
	for _, item := range items {
		if !strings.EqualFold(item.MountUID, mountUID) || item.Space == model.ItemSpaceCollection || item.RelativePath == "" {
			continue
		}
		parts := strings.Split(strings.Trim(item.RelativePath, "/"), "/")
		if len(parts) < 2 {
			continue
		}
		var parent *treeNode
		for level := 1; level <= min(len(parts)-1, maxTreeDepth); level++ {
			key := strings.Join(parts[:level], "/")
			node := index[key]
			if node == nil {
				node = &treeNode{path: key, name: parts[level-1], depth: level}
				index[key] = node
				if parent == nil {
					roots = append(roots, node)
				} else {
					parent.children = append(parent.children, node)
				}
			}
			node.total++
			parent = node
		}
		if parent != nil {
			parent.files++
		}
	}
	return treeNodesToDTO(roots)
}
func treeNodesToDTO(nodes []*treeNode) []TreeNodeDTO {
	out := make([]TreeNodeDTO, len(nodes))
	for i, n := range nodes {
		out[i] = TreeNodeDTO{Path: n.path, Name: n.name, Depth: n.depth, FileCount: n.files, TotalCount: n.total}
		if len(n.children) > 0 {
			out[i].Children = treeNodesToDTO(n.children)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
func findItem(st *core.LibraryStore, idOrUID string) (model.AssetItem, bool) {
	if key := strings.TrimSpace(idOrUID); key != "" {
		if item, ok := st.ItemByID(key); ok {
			return item, true
		}
		return st.ItemByUID(key)
	}
	return model.AssetItem{}, false
}
func itemAbsPath(st *core.LibraryStore, item model.AssetItem) string {
	return nonEmpty(strings.TrimSpace(st.ItemAbsPath(item)), strings.TrimSpace(item.LocalFilePath))
}
func isCollectionGroup(g model.ItemGroup) bool    { return g.Cover.Space == model.ItemSpaceCollection }
func groupTagsOrEmpty(g model.ItemGroup) []string { return nonNilSlice(groupTagList(g)) }
func groupTagList(g model.ItemGroup) []string {
	var tags []string
	seen := map[string]bool{}
	for _, m := range g.Members {
		for _, t := range m.Tags {
			if !seen[t] {
				seen[t] = true
				tags = append(tags, t)
			}
		}
	}
	return tags
}
func normalizeTags(raw []string) []string {
	out, seen := make([]string, 0, len(raw)), make(map[string]bool, len(raw))
	for _, tag := range raw {
		if t := strings.TrimSpace(tag); t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out
}
func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
func (s *Service) RelocateMount(ctx context.Context, req RelocateMountRequest) (MountDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (MountDTO, error) {
		m, err := st.RelocateMount(strings.TrimSpace(req.MountUID), strings.TrimSpace(req.NewPath))
		if err != nil {
			return MountDTO{}, err
		}
		s.invalidateBootstrapCache()
		s.notifyChanged("mount:relocate")
		return s.buildMountDTO(st, m), nil
	})
}
func (s *Service) MigrateHubDataDir(ctx context.Context, newDir string) (string, error) {
	target := strings.TrimSpace(newDir)
	if target == "" {
		picked, err := s.sys.PickDirectoryHandler("选择新的 assetry 数据目录（须为空目录）")
		if err != nil || strings.TrimSpace(picked) == "" {
			return "", err
		}
		target = picked
	}
	return callStore(s, ctx, func(st *core.LibraryStore) (string, error) {
		if err := st.MigrateHubDataDir(target); err != nil {
			return "", err
		}
		s.notifyChanged("hub:migrate")
		return st.HubDataDir(), nil
	})
}
