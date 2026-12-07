package core

import (
	"path/filepath"
	"strings"

	"assetry/internal/core/identity"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
)

// MediaEntry 是媒体协议层所需的只读条目定位快照（不含可变切片，可被并发安全读取）。
type MediaEntry struct {
	UID           string
	Kind          model.AssetKind
	Storage       string
	LocalFilePath string
	ThumbPath     string
	MountRoot     string
	MountRealRoot string
	Version       int64
}

// MediaSnapshot 是主线程发布、供 assetry-media:// 处理器无锁并发读取的不可变媒体定位快照。
type MediaSnapshot struct {
	HubMode      bool
	HubDataDir   string
	HubRealDir   string
	ThumbsDir    string
	ThumbsReal   string
	ByUID        map[string]MediaEntry
	ReadRevision int64
}

// MediaSnapshot 返回最新发布的不可变媒体快照（100% 无锁原子读，绝不阻塞主线程）。
func (s *LibraryStore) MediaSnapshot() *MediaSnapshot {
	if s == nil {
		return nil
	}
	return s.mediaSnapshot.Load()
}

// ReadRevision 返回当前内存条目与挂载视图的逻辑版本号（每次写操作单调递增）。
func (s *LibraryStore) ReadRevision() int64 {
	if s == nil {
		return 0
	}
	return s.searchRevision
}

// ItemMediaVersion 返回用于媒体 URL 缓存版本参数 ?v= 的单调版本值。
func (s *LibraryStore) ItemMediaVersion(item model.AssetItem) int64 {
	if s != nil {
		if rev := s.itemRevision(item.ID); rev > 0 {
			return rev
		}
	}
	if ms := item.UpdatedAt.UnixMilli(); ms > 0 {
		return ms
	}
	return 1
}

// ReadItemsView 返回主线程只读切片视图（零深拷贝，仅限主线程只读聚合使用，严禁原地修改元素）。
func (s *LibraryStore) ReadItemsView() []model.AssetItem {
	if s == nil {
		return nil
	}
	return s.baseItems
}

// ensureItemIndexes 延迟构建 O(1) ID/UID 内存索引；兼容测试直接覆写 baseItems 的场景。
func (s *LibraryStore) ensureItemIndexes() {
	if s == nil {
		return
	}
	n := len(s.baseItems)
	if s.indexBuiltRev == s.searchRevision && s.indexBuiltLen == n && s.itemIndexByID != nil {
		if n == 0 {
			return
		}
		if idx, ok := s.itemIndexByID[s.baseItems[0].ID]; ok && idx == 0 &&
			s.itemIndexByID[s.baseItems[n-1].ID] == n-1 {
			return
		}
	}
	byID := make(map[string]int, n)
	byUID := make(map[string]int, n)
	for i := range s.baseItems {
		if id := s.baseItems[i].ID; id != "" {
			byID[id] = i
		}
		if uid := s.baseItems[i].UID; uid != "" {
			byUID[uid] = i
		}
	}
	s.itemIndexByID = byID
	s.itemIndexByUID = byUID
	s.indexBuiltRev = s.searchRevision
	s.indexBuiltLen = n
}

func (s *LibraryStore) findItemIndex(id string) int {
	if s == nil || id == "" {
		return -1
	}
	s.ensureItemIndexes()
	if idx, ok := s.itemIndexByID[id]; ok && idx >= 0 && idx < len(s.baseItems) && s.baseItems[idx].ID == id {
		return idx
	}
	return -1
}

// publishMediaSnapshot 在主线程构造并原子发布最新只读媒体快照；
// 每个挂载根与 thumbs/ 目录仅在此处做一次 EvalSymlinks，避免媒体请求逐次解析根路径。
func (s *LibraryStore) publishMediaSnapshot() {
	if s == nil {
		return
	}
	if !s.hubMode || s.CurrentLocation == nil {
		s.mediaSnapshot.Store(&MediaSnapshot{
			HubMode:      false,
			ReadRevision: s.searchRevision,
		})
		return
	}
	hubDir := strings.TrimSpace(s.CurrentLocation.RootPath)
	hubReal := resolveRealDir(hubDir)
	thumbsDir := ""
	thumbsReal := ""
	if hubDir != "" {
		thumbsDir = filepath.Join(hubDir, libfs.MetaDirName, "thumbs")
		thumbsReal = resolveRealDir(thumbsDir)
	}
	mountRealByID := make(map[int64]string, len(s.mounts))
	mountRootByID := make(map[int64]string, len(s.mounts))
	for _, m := range s.mounts {
		root := strings.TrimSpace(m.RootPath)
		if root == "" {
			continue
		}
		mountRootByID[m.ID] = root
		mountRealByID[m.ID] = resolveRealDir(root)
	}
	byUID := make(map[string]MediaEntry, len(s.baseItems))
	for i := range s.baseItems {
		item := &s.baseItems[i]
		uid, ok := identity.ParseULID(item.UID)
		if !ok {
			continue
		}
		mountRoot := mountRootByID[item.MountID]
		mountReal := mountRealByID[item.MountID]
		absPath := strings.TrimSpace(item.LocalFilePath)
		if absPath == "" && mountRoot != "" && item.RelativePath != "" {
			absPath = filepath.Join(mountRoot, filepath.FromSlash(item.RelativePath))
		}
		byUID[uid] = MediaEntry{
			UID:           uid,
			Kind:          item.Kind,
			Storage:       item.Storage,
			LocalFilePath: absPath,
			ThumbPath:     strings.TrimSpace(item.ThumbPath),
			MountRoot:     mountRoot,
			MountRealRoot: mountReal,
			Version:       s.ItemMediaVersion(*item),
		}
	}
	s.mediaSnapshot.Store(&MediaSnapshot{
		HubMode:      true,
		HubDataDir:   hubDir,
		HubRealDir:   hubReal,
		ThumbsDir:    thumbsDir,
		ThumbsReal:   thumbsReal,
		ByUID:        byUID,
		ReadRevision: s.searchRevision,
	})
}

func resolveRealDir(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ""
	}
	if realPath, err := filepath.EvalSymlinks(dir); err == nil {
		return filepath.Clean(realPath)
	}
	return filepath.Clean(dir)
}
