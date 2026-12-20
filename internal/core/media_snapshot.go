package core

import (
	"path/filepath"
	"strings"

	"assetry/internal/core/identity"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
)

type (
	MediaEntry struct {
		UID, Storage, LocalFilePath, ThumbPath, MountRoot, MountRealRoot string
		Kind                                                             model.AssetKind
		Version                                                          int64
	}
	MediaSnapshot struct {
		HubMode                                       bool
		HubDataDir, HubRealDir, ThumbsDir, ThumbsReal string
		ByUID                                         map[string]MediaEntry
		ReadRevision                                  int64
	}
)

func (s *LibraryStore) MediaSnapshot() *MediaSnapshot {
	if s == nil {
		return nil
	}
	return s.mediaSnapshot.Load()
}
func (s *LibraryStore) ReadRevision() int64 {
	if s == nil {
		return 0
	}
	return s.searchRevision
}
func (s *LibraryStore) ReadItemsView() []model.AssetItem {
	if s == nil {
		return nil
	}
	return s.baseItems
}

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

func (s *LibraryStore) ensureItemIndexes() {
	if s == nil {
		return
	}
	n := len(s.baseItems)
	if s.indexBuiltRev == s.searchRevision && s.indexBuiltLen == n && s.itemIndexByID != nil &&
		(n == 0 || (s.itemIndexByID[s.baseItems[0].ID] == 0 && s.itemIndexByID[s.baseItems[n-1].ID] == n-1)) {
		return
	}
	byID, byUID := make(map[string]int, n), make(map[string]int, n)
	for i := range s.baseItems {
		if id := s.baseItems[i].ID; id != "" {
			byID[id] = i
		}
		if uid := s.baseItems[i].UID; uid != "" {
			byUID[uid] = i
		}
	}
	s.itemIndexByID, s.itemIndexByUID, s.indexBuiltRev, s.indexBuiltLen = byID, byUID, s.searchRevision, n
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

func (s *LibraryStore) publishMediaSnapshot() {
	if s == nil {
		return
	}
	if !s.hubMode || s.CurrentLocation == nil {
		s.mediaSnapshot.Store(&MediaSnapshot{ReadRevision: s.searchRevision})
		return
	}
	hubDir, thumbsDir, thumbsReal := strings.TrimSpace(s.CurrentLocation.RootPath), "", ""
	if hubDir != "" {
		thumbsDir = filepath.Join(hubDir, libfs.MetaDirName, "thumbs")
		thumbsReal = resolveRealDir(thumbsDir)
	}
	mountRootByID, mountRealByID := make(map[int64]string, len(s.mounts)), make(map[int64]string, len(s.mounts))
	for _, m := range s.mounts {
		if root := strings.TrimSpace(m.RootPath); root != "" {
			mountRootByID[m.ID], mountRealByID[m.ID] = root, resolveRealDir(root)
		}
	}
	byUID := make(map[string]MediaEntry, len(s.baseItems))
	for i := range s.baseItems {
		item := &s.baseItems[i]
		uid, ok := identity.ParseULID(item.UID)
		if !ok {
			continue
		}
		mountRoot, absPath := mountRootByID[item.MountID], strings.TrimSpace(item.LocalFilePath)
		if absPath == "" && mountRoot != "" && item.RelativePath != "" {
			absPath = filepath.Join(mountRoot, filepath.FromSlash(item.RelativePath))
		}
		byUID[uid] = MediaEntry{UID: uid, Kind: item.Kind, Storage: item.Storage, LocalFilePath: absPath, ThumbPath: strings.TrimSpace(item.ThumbPath), MountRoot: mountRoot, MountRealRoot: mountRealByID[item.MountID], Version: s.ItemMediaVersion(*item)}
	}
	s.mediaSnapshot.Store(&MediaSnapshot{HubMode: true, HubDataDir: hubDir, HubRealDir: resolveRealDir(hubDir), ThumbsDir: thumbsDir, ThumbsReal: thumbsReal, ByUID: byUID, ReadRevision: s.searchRevision})
}

func resolveRealDir(dir string) string {
	if dir = strings.TrimSpace(dir); dir == "" {
		return ""
	}
	if realPath, err := filepath.EvalSymlinks(dir); err == nil {
		return filepath.Clean(realPath)
	}
	return filepath.Clean(dir)
}
