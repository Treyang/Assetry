package core

import (
	"assetry/internal/core/identity"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"maps"
	"path/filepath"
	"strings"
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
	if !s.mediaDirty.Load() {
		return s.mediaSnapshot.Load()
	}
	s.mediaMu.Lock()
	defer s.mediaMu.Unlock()
	if !s.mediaDirty.Load() {
		return s.mediaSnapshot.Load()
	}
	cur := s.mediaSnapshot.Load()
	if cur == nil || !cur.HubMode || len(s.mediaPending) == 0 {
		s.mediaPending = nil
		s.mediaDirty.Store(false)
		return cur
	}
	byUID := maps.Clone(cur.ByUID)
	if byUID == nil {
		byUID = make(map[string]MediaEntry, len(s.mediaPending))
	}
	for uid, entry := range s.mediaPending {
		byUID[uid] = entry
	}
	clear(s.mediaPending)
	next := &MediaSnapshot{
		HubMode:      cur.HubMode,
		HubDataDir:   cur.HubDataDir,
		HubRealDir:   cur.HubRealDir,
		ThumbsDir:    cur.ThumbsDir,
		ThumbsReal:   cur.ThumbsReal,
		ByUID:        byUID,
		ReadRevision: cur.ReadRevision,
	}
	s.mediaSnapshot.Store(next)
	s.mediaDirty.Store(false)
	return next
}

// patchMediaEntry queues an O(1) incremental MediaEntry update without rebuilding the full snapshot.
func (s *LibraryStore) patchMediaEntry(item model.AssetItem) {
	if s == nil || !s.hubMode || s.CurrentLocation == nil {
		return
	}
	uid, ok := identity.ParseULID(item.UID)
	if !ok {
		return
	}
	ver := s.ItemMediaVersion(item)
	s.mediaMu.Lock()
	mountRoot := s.mediaMountRoots[item.MountID]
	mountReal := s.mediaMountReals[item.MountID]
	absPath := strings.TrimSpace(item.LocalFilePath)
	if absPath == "" && mountRoot != "" && item.RelativePath != "" {
		absPath = filepath.Join(mountRoot, filepath.FromSlash(item.RelativePath))
	}
	if s.mediaPending == nil {
		s.mediaPending = make(map[string]MediaEntry, 16)
	}
	s.mediaPending[uid] = MediaEntry{
		UID:           uid,
		Kind:          item.Kind,
		Storage:       item.Storage,
		LocalFilePath: absPath,
		ThumbPath:     strings.TrimSpace(item.ThumbPath),
		MountRoot:     mountRoot,
		MountRealRoot: mountReal,
		Version:       ver,
	}
	s.mediaDirty.Store(true)
	s.mediaMu.Unlock()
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
func (s *LibraryStore) ensureItemDBIDIndex() {
	if s == nil {
		return
	}
	n := len(s.baseItems)
	if s.dbIDIndexRev == s.searchRevision && s.itemIndexByDBID != nil && len(s.itemIndexByDBID) >= n {
		return
	}
	byDBID := resetMap(s.itemIndexByDBID, n)
	for i := range s.baseItems {
		if dbID := parseDBID(s.baseItems[i].ID); dbID > 0 {
			byDBID[dbID] = i
		}
	}
	s.itemIndexByDBID, s.dbIDIndexRev = byDBID, s.searchRevision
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
	byID, byUID := resetMap(s.itemIndexByID, n), resetMap(s.itemIndexByUID, n)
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
	if dbID := parseDBID(id); dbID > 0 {
		s.ensureItemDBIDIndex()
		if idx, ok := s.itemIndexByDBID[dbID]; ok && idx >= 0 && idx < len(s.baseItems) && s.baseItems[idx].ID == id {
			return idx
		}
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
	s.mediaMu.Lock()
	defer s.mediaMu.Unlock()
	clear(s.mediaPending)
	s.mediaDirty.Store(false)
	if !s.hubMode || s.CurrentLocation == nil {
		s.mediaMountRoots, s.mediaMountReals = nil, nil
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
	s.mediaMountRoots, s.mediaMountReals = mountRootByID, mountRealByID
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
