package facade

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
)

func (s *Service) AddMount(ctx context.Context, req AddMountRequest) (MountDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (MountDTO, error) {
		if strings.TrimSpace(req.DisplayName) == "" && strings.TrimSpace(req.Name) != "" {
			req.DisplayName = req.Name
		}
		opts, err := addMountOptions(req)
		if err != nil {
			return MountDTO{}, err
		}
		m, err := st.AddMount(req.Path, opts)
		if err != nil {
			return MountDTO{}, err
		}
		s.invalidateBootstrapCache()
		s.notifyChanged("mount:add")
		s.triggerInitialMountScan(st, m.UID)
		return s.buildMountDTO(st, m), nil
	})
}

func (s *Service) CreateWorkspaceMount(ctx context.Context, req CreateWorkspaceRequest) (MountDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) (MountDTO, error) {
		dir, err := libfs.CreateWorkspaceDirectory(st.HubDataDir(), req.ParentDir, req.Name)
		if err != nil {
			return MountDTO{}, err
		}
		opts, err := addMountOptions(AddMountRequest{
			Path: dir, DisplayName: req.DisplayName, DefaultTier: req.DefaultTier,
			Template: req.Template, Capability: req.Capability,
		})
		if err != nil {
			return MountDTO{}, err
		}
		if strings.TrimSpace(opts.DisplayName) == "" {
			opts.DisplayName = strings.TrimSpace(req.Name)
		}
		if opts.Template == "" {
			opts.Template = model.MountTemplateDocs
		}
		m, err := st.AddMount(dir, opts)
		if err != nil {
			return MountDTO{}, err
		}
		s.invalidateBootstrapCache()
		s.notifyChanged("mount:add")
		s.triggerInitialMountScan(st, m.UID)
		return s.buildMountDTO(st, m), nil
	})
}

// triggerInitialMountScan 登记挂载后立即触发首次扫描：只起文件监听不扫存量时，
// 已有文件要等下次窗口聚焦或文件变更才进库（GUI 实测新挂载长时间 0 条）。
// 异步钩子在位时走它（后台全量扫描），否则同步对账兜底；扫描失败不回滚登记，
// 后续聚焦扫描与监听事件会重试。
func (s *Service) triggerInitialMountScan(st *core.LibraryStore, uid string) {
	if s.sys.RescanMount != nil {
		_ = s.sys.RescanMount(uid)
		return
	}
	_, _ = st.ReconcileMount(uid)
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
		accepted, err := s.sys.DropIngest(paths, strings.TrimSpace(req.TargetMountUID))
		if err != nil {
			return BatchResultDTO{}, err
		}
		s.notifyChanged("ingest")
		s.triggerEmbeddingsNow()
		return BatchResultDTO{Affected: accepted, Updated: accepted}, nil
	})
}

func makeMountDTO(m model.Mount, count int, items []model.AssetItem) MountDTO {
	return MountDTO{
		UID: m.UID, Name: m.DisplayName, RootPath: m.RootPath, Kind: string(m.Kind),
		Capability: string(m.Capability), State: string(m.State), ItemCount: count,
		ViewMode: core.InferMountViewMode(m, items), IsSystem: m.Kind != model.MountKindUser,
	}
}

func (s *Service) buildMountDTO(st *core.LibraryStore, m model.Mount) MountDTO {
	items := st.ReadItemsView()
	count := 0
	for _, g := range st.ReadGroupsView() {
		if g.Cover.MountUID == m.UID && !isCollectionGroup(g) {
			count++
		}
	}
	return makeMountDTO(m, count, items)
}

func addMountOptions(req AddMountRequest) (core.AddMountOptions, error) {
	opts := core.AddMountOptions{
		DisplayName: strings.TrimSpace(req.DisplayName),
		DefaultTier: model.MountDefaultTier(strings.TrimSpace(req.DefaultTier)),
		Template:    model.MountTemplate(strings.TrimSpace(req.Template)),
	}
	if opts.DefaultTier != "" && !opts.DefaultTier.Valid() {
		return core.AddMountOptions{}, fmt.Errorf("无效的文件夹默认归属: %q", req.DefaultTier)
	}
	if opts.Template != "" && !opts.Template.Valid() {
		return core.AddMountOptions{}, fmt.Errorf("无效的工作台模板: %q", req.Template)
	}
	capVal, err := parseCapability(req.Capability)
	if err != nil {
		return core.AddMountOptions{}, err
	}
	opts.Capability = capVal
	return opts, nil
}

func parseCapability(raw string) (model.MountCapability, error) {
	switch c := model.MountCapability(strings.TrimSpace(raw)); c {
	case "", model.MountCapabilityReadWrite, model.MountCapabilityReadOnly:
		return c, nil
	default:
		return "", fmt.Errorf("无效的挂载权限: %q（只允许 read_write / read_only）", raw)
	}
}

// ListTreeNodes 基于已索引条目的相对路径在内存中构建最多 3 级目录树（零磁盘遍历）。
func (s *Service) ListTreeNodes(ctx context.Context, mountUID string) ([]TreeNodeDTO, error) {
	return callStore(s, ctx, func(st *core.LibraryStore) ([]TreeNodeDTO, error) {
		return buildTreeNodes(st.ReadItemsView(), strings.TrimSpace(mountUID)), nil
	})
}

type treeNode struct {
	path, name   string
	depth, files int
	total        int
	children     []*treeNode
}

func buildTreeNodes(items []model.AssetItem, mountUID string) []TreeNodeDTO {
	if mountUID == "" {
		return []TreeNodeDTO{}
	}
	roots := make([]*treeNode, 0)
	index := make(map[string]*treeNode)
	for _, item := range items {
		if !strings.EqualFold(item.MountUID, mountUID) || item.Space == model.ItemSpaceCollection || item.RelativePath == "" {
			continue
		}
		parts := strings.Split(strings.Trim(item.RelativePath, "/"), "/")
		if len(parts) < 2 {
			continue
		}
		depth := min(len(parts)-1, maxTreeDepth)
		var parent *treeNode
		for level := 1; level <= depth; level++ {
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
	out := make([]TreeNodeDTO, len(roots))
	for i, r := range roots {
		out[i] = treeNodeToDTO(r)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func treeNodeToDTO(n *treeNode) TreeNodeDTO {
	dto := TreeNodeDTO{Path: n.path, Name: n.name, Depth: n.depth, FileCount: n.files, TotalCount: n.total}
	if len(n.children) == 0 {
		return dto
	}
	dto.Children = make([]TreeNodeDTO, len(n.children))
	for i, c := range n.children {
		dto.Children[i] = treeNodeToDTO(c)
	}
	sort.SliceStable(dto.Children, func(i, j int) bool { return dto.Children[i].Name < dto.Children[j].Name })
	return dto
}

func findItem(st *core.LibraryStore, idOrUID string) (model.AssetItem, bool) {
	key := strings.TrimSpace(idOrUID)
	if key == "" {
		return model.AssetItem{}, false
	}
	if item, ok := st.ItemByID(key); ok {
		return item, true
	}
	return st.ItemByUID(key)
}

func itemAbsPath(st *core.LibraryStore, item model.AssetItem) string {
	if abs := strings.TrimSpace(st.ItemAbsPath(item)); abs != "" {
		return abs
	}
	return strings.TrimSpace(item.LocalFilePath)
}

func isCollectionGroup(group model.ItemGroup) bool {
	return group.Cover.Space == model.ItemSpaceCollection
}

func groupTagsOrEmpty(group model.ItemGroup) []string {
	if tags := groupTagList(group); tags != nil {
		return tags
	}
	return []string{}
}

func groupTagList(group model.ItemGroup) []string {
	var tags []string
	seen := make(map[string]bool)
	for _, m := range group.Members {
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
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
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
