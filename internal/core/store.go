package core

import (
	"assetry/internal/core/ai"
	"assetry/internal/core/appconfig"
	"assetry/internal/core/identity"
	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/ocrhelper"
	"assetry/internal/core/schema"
	"context"
	"errors"
	"fmt"
	"github.com/egoist/mygo/plugins/sqlite"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type (
	deletedSnapshot struct {
		item                                                 model.AssetItem
		index                                                int
		relPath, trashPath, libraryRoot, mountUID, mountRoot string
	}
	deleteUndoEntry      struct{ items []*deletedSnapshot }
	DeleteOutcome        int
	LaunchRestoreOutcome int
	PendingInPlaceDelete struct {
		ItemID, Title, RelPath string
		MemberIDs              []string
		fromNotch              bool
	}
	DatabaseCorruptState struct {
		IsActive, ReadOnlyMode      bool
		ErrorText, LatestBackupPath string
	}
	LibraryStore struct {
		CurrentLocation                                         *libfs.LibraryLocation
		RecentLocations                                         []libfs.LibraryLocation
		IsLibraryReadOnly, IsLibraryDisconnected                bool
		ShowOnboardingWindow                                    bool
		DisconnectedPathText, PendingNonEmptyConfirmPath        string
		OnboardingErrorMessage                                  string
		PendingNonEmptyItemCount                                int
		CorruptState                                            DatabaseCorruptState
		baseItems                                               []model.AssetItem
		deleteUndoStack                                         []deleteUndoEntry
		PendingInPlaceDelete                                    *PendingInPlaceDelete
		notifier                                                model.Notifier
		db                                                      *sqlite.DB
		libraryUID, lastManagedCopyStrategy, libraryPointerPath string
		nowFn                                                   func() time.Time
		trash                                                   libfs.TrashService
		ingestGen                                               uint64
		ingestRuntime                                           *ingest.IngestRuntime
		ingestGate                                              *ingest.IngestGate
		ingestHooks                                             *ingest.IngestIOHooks
		hubMode                                                 bool
		hubPointerPath                                          string
		mounts                                                  []model.Mount
		mountsByID                                              map[int64]*model.Mount
		mountsByUID                                             map[string]*model.Mount
		searchCache, filterViewCache                            map[string][]model.AssetItem
		searchIdxCache                                          map[string][]int
		tagCacheMu                                              sync.RWMutex
		tagCatalogCache                                         TagCatalog
		tagCatalogRev                                           int64
		tagCatalogValid                                         bool
		tagCountsCache                                          []model.TagCount
		extCountsCache                                          []ExtCount
		tagCountsRev, extCountsRev, statsRev, memSearchRev      int64
		memSearchWords                                          []string
		memSearchPostings                                       [][]int
		memSearchWordMap                                        map[string]int
		itemsColsCache                                          map[string]bool
		itemsColsDB                                             *sqlite.DB
		untaggedCountCache                                      int
		kindCountsCache                                         map[model.AssetKind]int
		searchRevision, excerptCacheRev                         int64
		excerptCache                                            map[int64]string
		movieByStem                                             map[motionKey]int
		itemIndexByID, itemIndexByUID                           map[string]int
		itemIndexByDBID                                         map[int64]int
		itemIdxByDBIDSlice                                      []int32
		dbIDIndexRev, invIndexRev, indexBuiltRev, groupIndexRev int64
		indexBuiltLen                                           int
		tagIndex, extIndex                                      map[string][]int
		groupKeyByID                                            map[string]string
		groupMembersIdx                                         map[string][]int
		groupIndexByKey                                         map[string]int
		groupedCache                                            []model.ItemGroup
		mediaSnapshot                                           atomic.Pointer[MediaSnapshot]
		mediaMu                                                 sync.Mutex
		mediaDirty                                              atomic.Bool
		mediaPending                                            map[string]MediaEntry
		mediaMountRoots, mediaMountReals                        map[int64]string
		visualTableExists                                       bool
		visualTableDB                                           *sqlite.DB
		ocrClient, thumbClient                                  ocrhelper.OCRClient
		ocrTimeout, thumbTimeout                                time.Duration
		thumbAttemptsByID                                       map[string]int
		revisionCounter                                         atomic.Int64
		itemRevisions, thumbInflight                            map[string]int64
		thumbPriority                                           []string
		mediaFactsCursor                                        int
		visualInflight                                          map[string]bool
		posterFetcher                                           PosterFetchFunc
		aiConfigPath                                            string
		aiClient                                                ai.AIClient
		aiConfigMu, aiSettingsCacheMu, aiMu, embedMu            sync.Mutex
		aiSettingsCachePath                                     string
		aiSettingsCacheMod                                      time.Time
		aiSettingsCacheSize                                     int64
		aiSettingsCacheValid                                    bool
		aiSettingsCacheVal                                      ai.AISettings
		aiGeneration, embedGeneration                           int64
		aiScanCursor                                            int
		aiEmptyScanRev                                          int64
		aiEmptyScanValid                                        bool
		aiBatchKeys, aiManualKeys, embedInflight, embedFailed   map[string]bool
		aiProgress                                              AISummaryProgress
		moveBeforeRemoveHook, moveAfterQuarantineHook           func(srcAbs string)
		embeddingSnapshot                                       atomic.Pointer[EmbeddingIndexSnapshot]
		embedRows                                               map[embeddingRowKey]embeddingRow
		embedTextCache                                          map[string]embeddingTextCacheEntry
		embedActiveTextKey, embedLastError                      string
		embeddingClient                                         ai.EmbeddingClient
	}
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
	UpdateInfo struct {
		Version     string    `json:"version"`
		Notes       string    `json:"notes"`
		DownloadURL string    `json:"download_url"`
		SHA256      string    `json:"sha256"`
		SizeBytes   int64     `json:"size_bytes"`
		PublishedAt time.Time `json:"published_at"`
	}
	UpdatePhase   string
	UpdateService interface {
		CurrentVersion() string
		Check(ctx context.Context) (UpdateInfo, bool, error)
		Download(ctx context.Context, info UpdateInfo, progress func(done, total int64)) (string, error)
		Install(localPath string) error
	}
	UnconfiguredUpdateService struct{ Version string }
)

const (
	AppName, AppVersion                                                                              = "AsseTry", "0.1.0-alpha"
	UpdatePhaseIdle, UpdatePhaseChecking, UpdatePhaseUpToDate, UpdatePhaseAvailable      UpdatePhase = "idle", "checking", "up_to_date", "available"
	UpdatePhaseDownloading, UpdatePhaseReady, UpdatePhaseFailed, UpdatePhaseUnconfigured UpdatePhase = "downloading", "ready", "failed", "unconfigured"
)
const (
	DeletePerformed DeleteOutcome = iota
	DeleteNeedsInPlaceConfirm
	DeleteFailed
)
const (
	RestoreNone LaunchRestoreOutcome = iota
	RestoreMounted
	RestoreOffline
	RestoreNotLibrary
	RestoreFailed
)

var ErrUpdateFeedNotConfigured = errors.New("软件更新服务尚未接入，当前版本无法在线检查更新")

func (u UnconfiguredUpdateService) CurrentVersion() string {
	return firstNonEmpty(trim(u.Version), AppVersion)
}
func (u UnconfiguredUpdateService) Check(context.Context) (UpdateInfo, bool, error) {
	return UpdateInfo{}, false, ErrUpdateFeedNotConfigured
}
func (u UnconfiguredUpdateService) Download(context.Context, UpdateInfo, func(int64, int64)) (string, error) {
	return "", ErrUpdateFeedNotConfigured
}
func (u UnconfiguredUpdateService) Install(string) error { return ErrUpdateFeedNotConfigured }
func resetMap[K comparable, V any](m map[K]V, hint int) map[K]V {
	if m == nil {
		return make(map[K]V, hint)
	}
	clear(m)
	return m
}
func NewLibraryStore() *LibraryStore {
	return &LibraryStore{notifier: model.NoopNotifier{}, nowFn: time.Now, ShowOnboardingWindow: true, trash: libfs.SystemTrashService{}, ocrTimeout: 30 * time.Second, itemRevisions: map[string]int64{}, thumbInflight: map[string]int64{}, visualInflight: map[string]bool{}, ingestGen: 1, ingestRuntime: ingest.NewIngestRuntime(), aiGeneration: 1, groupIndexRev: -1, tagCountsRev: -1, extCountsRev: -1, statsRev: -1, memSearchRev: -1, dbIDIndexRev: -1, invIndexRev: -1, embedGeneration: 1, embedInflight: map[string]bool{}, embedFailed: map[string]bool{}, embedRows: map[embeddingRowKey]embeddingRow{}}
}
func (s *LibraryStore) bumpItemRevision(id string) int64 {
	rev := s.revisionCounter.Add(1)
	if id != "" {
		s.itemRevisions = nonNilMap(s.itemRevisions)
		s.itemRevisions[id] = rev
	}
	return rev
}
func (s *LibraryStore) itemRevision(id string) int64 { return s.itemRevisions[id] }
func (s *LibraryStore) invalidateSearchCache() {
	s.searchRevision++
	s.searchCache, s.searchIdxCache, s.filterViewCache, s.excerptCache, s.indexBuiltRev, s.dbIDIndexRev, s.groupIndexRev, s.tagCountsRev, s.extCountsRev, s.statsRev, s.memSearchRev, s.invIndexRev = nil, nil, nil, nil, -1, -1, -1, -1, -1, -1, -1, -1
	s.invalidateTagCatalogCache()
	s.aiScanCursor, s.aiEmptyScanValid = 0, false
	s.publishMediaSnapshot()
}
func (s *LibraryStore) invalidateAIMetaInMemory(idxs []int, searchChanged bool) {
	if s == nil {
		return
	}
	prev := s.searchRevision
	for _, idx := range idxs {
		s.syncGroupedCacheItem(idx)
	}
	s.searchRevision++
	for _, p := range []*int64{&s.indexBuiltRev, &s.dbIDIndexRev, &s.invIndexRev, &s.groupIndexRev, &s.excerptCacheRev, &s.tagCountsRev, &s.extCountsRev, &s.statsRev} {
		if *p == prev {
			*p = s.searchRevision
		}
	}
	if searchChanged {
		s.memSearchRev = -1
	} else if s.memSearchRev == prev {
		s.memSearchRev = s.searchRevision
	}
	if searchChanged || len(s.searchCache) > 0 || len(s.searchIdxCache) > 0 {
		s.searchCache, s.searchIdxCache = nil, nil
	}
	s.filterViewCache, s.aiEmptyScanValid = nil, false
}
func (s *LibraryStore) SetTrashService(trash libfs.TrashService) {
	s.trash = pick[libfs.TrashService](trash != nil, trash, libfs.SystemTrashService{})
}
func (s *LibraryStore) SetClock(now func() time.Time) { s.nowFn = pick(now != nil, now, time.Now) }
func (s *LibraryStore) SetLibraryPointerPath(p string) {
	if s != nil {
		s.libraryPointerPath = trim(p)
	}
}
func (s *LibraryStore) IsDatabaseOpen() bool { return s != nil && s.db != nil }
func (s *LibraryStore) HasActiveLibrary() bool {
	return s.CurrentLocation != nil && !s.CorruptState.IsActive
}
func (s *LibraryStore) HasUndoableDelete() bool { return len(s.deleteUndoStack) > 0 }
func (s *LibraryStore) LibraryUID() string      { return s.libraryUID }
func (s *LibraryStore) LibraryDisplayName() string {
	if s.CurrentLocation != nil {
		return s.CurrentLocation.DisplayName()
	}
	return "未选择资产库"
}
func (s *LibraryStore) LibraryPathSubtitle() string {
	if s.CurrentLocation != nil {
		return s.CurrentLocation.RootPath
	}
	return "尚未绑定文件夹"
}
func (s *LibraryStore) clearDeleteUndoState() {
	s.deleteUndoStack, s.PendingInPlaceDelete = nil, nil
	s.notifyMain(model.NoticeClearUndoBinding, "")
}
func (s *LibraryStore) lastUndoEntry() *deleteUndoEntry {
	if len(s.deleteUndoStack) == 0 {
		return nil
	}
	return &s.deleteUndoStack[len(s.deleteUndoStack)-1]
}
func (s *LibraryStore) lastDeleted() *deletedSnapshot {
	if e := s.lastUndoEntry(); e != nil && len(e.items) > 0 {
		return e.items[len(e.items)-1]
	}
	return nil
}
func (s *LibraryStore) pushUndoEntry(snaps ...*deletedSnapshot) {
	if len(snaps) > 0 {
		s.deleteUndoStack = append(s.deleteUndoStack, deleteUndoEntry{items: snaps})
	}
}
func (s *LibraryStore) removeFromDeleteUndoStack(purgedIDs []string) {
	if len(purgedIDs) == 0 || len(s.deleteUndoStack) == 0 {
		return
	}
	purged := make(map[string]bool, len(purgedIDs))
	for _, id := range purgedIDs {
		purged[id] = true
	}
	kept := make([]deleteUndoEntry, 0, len(s.deleteUndoStack))
	for _, entry := range s.deleteUndoStack {
		var items []*deletedSnapshot
		for _, snap := range entry.items {
			if snap != nil && !purged[snap.item.ID] {
				items = append(items, snap)
			}
		}
		if len(items) > 0 {
			kept = append(kept, deleteUndoEntry{items: items})
		}
	}
	s.deleteUndoStack = kept
	if len(s.deleteUndoStack) == 0 {
		s.notifyMain(model.NoticeClearUndoBinding, "")
	}
}
func (s *LibraryStore) RebuildFTS() (err error) {
	defer catchErr(&err)
	check(s.requireDBWritable("重建检索索引"))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	check((&dbStore{db: s.db}).rebuildAllFTS(ctx, s.baseItems))
	s.invalidateSearchCache()
	return nil
}
func (s *LibraryStore) maintainOnWritableOpen() {
	if s.db == nil || s.IsLibraryReadOnly || s.IsLibraryDisconnected {
		return
	}
	_ = s.withDB(func(ctx context.Context) error {
		ds := &dbStore{db: s.db}
		if cleaned, err := ds.cleanLegacyFailedOCRFTSOnce(ctx, s.baseItems); err == nil && cleaned > 0 {
			s.invalidateSearchCache()
		}
		if purgedIDs, err := ds.purgeExpiredSoftDeletedNotesAndLinks(ctx, s.nowFn().Add(-SoftDeleteRetention).UnixMilli()); err == nil && len(purgedIDs) > 0 {
			s.removeFromDeleteUndoStack(purgedIDs)
		}
		return nil
	})
	_, _ = s.cleanLegacyScreenshotAutoTagsOnce()
}
func (s *LibraryStore) Items() []model.AssetItem {
	out := make([]model.AssetItem, len(s.baseItems))
	for i, item := range s.baseItems {
		out[i] = cloneItem(item)
	}
	s.hydrateOCRTexts(out)
	return out
}
func (s *LibraryStore) ItemCount() int {
	if s == nil {
		return 0
	}
	return len(s.baseItems)
}
func (s *LibraryStore) ItemViewByID(id string) (model.AssetItem, bool) {
	if idx := s.findItemIndex(id); idx >= 0 {
		return s.baseItems[idx], true
	}
	return model.AssetItem{}, false
}
func (s *LibraryStore) ItemViewByUID(uid string) (model.AssetItem, bool) {
	canonical, ok := identity.ParseULID(uid)
	if !ok || len(s.baseItems) == 0 {
		return model.AssetItem{}, false
	}
	s.ensureItemIndexes()
	if idx, ok := s.itemIndexByUID[canonical]; ok && idx >= 0 && idx < len(s.baseItems) && s.baseItems[idx].UID == canonical {
		return s.baseItems[idx], true
	}
	return model.AssetItem{}, false
}
func (s *LibraryStore) cloneHydrated(it model.AssetItem, ok bool) (model.AssetItem, bool) {
	if !ok {
		return model.AssetItem{}, false
	}
	cp := cloneItem(it)
	s.hydrateOCRText(&cp)
	return cp, true
}
func (s *LibraryStore) ItemByID(id string) (model.AssetItem, bool) {
	return s.cloneHydrated(s.ItemViewByID(id))
}
func (s *LibraryStore) ItemByUID(uid string) (model.AssetItem, bool) {
	return s.cloneHydrated(s.ItemViewByUID(uid))
}
func (s *LibraryStore) syncGroupedCacheItem(idx int) {
	if s == nil || idx < 0 || idx >= len(s.baseItems) || s.groupIndexRev != s.searchRevision || s.groupKeyByID == nil {
		return
	}
	item := s.baseItems[idx]
	gi, ok := s.groupIndexByKey[s.groupKeyByID[item.ID]]
	if !ok || gi < 0 || gi >= len(s.groupedCache) {
		return
	}
	g, changed := &s.groupedCache[gi], false
	for j := range g.Members {
		if g.Members[j].ID == item.ID {
			g.Members[j], changed = item, true
		}
	}
	if changed {
		model.FinishGroup(g)
	}
}
func (s *LibraryStore) mutateItem(id string, update func(*model.AssetItem)) {
	idx := s.findItemIndex(id)
	if idx < 0 {
		return
	}
	switch {
	case s.IsLibraryReadOnly:
		s.notifyMain(model.NoticeError, "当前库处于只读保护模式，编辑操作已被拦截（可先从备份恢复或重新选择库）")
		return
	case s.IsLibraryDisconnected || s.db == nil:
		s.notifyMain(model.NoticeError, "当前库路径已失联，编辑未保存；插回磁盘并点击「重新检测」后再试")
		return
	}
	if err := s.checkItemMetadataWritable(s.baseItems[idx]); err != nil {
		s.notifyMain(model.NoticeError, err.Error())
		return
	}
	candidate := cloneItem(s.baseItems[idx])
	update(&candidate)
	candidate.UpdatedAt = s.nowFn()
	if err := s.withDB(func(ctx context.Context) error { return (&dbStore{db: s.db}).updateItemMutable(ctx, candidate) }); err != nil {
		s.reportStoreError(err, false)
		return
	}
	s.baseItems[idx] = candidate
	s.invalidateSearchCache()
}
func cloneItem(a model.AssetItem) model.AssetItem {
	a.Tags, a.AIOutputs, a.DominantColors = slices.Clone(a.Tags), slices.Clone(a.AIOutputs), slices.Clone(a.DominantColors)
	return a
}
func (s *LibraryStore) SetNotifier(n model.Notifier) {
	if s != nil {
		s.notifier = pick[model.Notifier](n != nil, n, model.NoopNotifier{})
	}
}
func (s *LibraryStore) notify(ch model.NoticeChannel, kind model.NoticeKind, text string) {
	if s != nil && s.notifier != nil {
		s.notifier.Notice(model.Notice{Channel: ch, Kind: kind, Text: text})
	}
}
func (s *LibraryStore) notifyMain(kind model.NoticeKind, text string) {
	s.notify(model.NoticeChannelMain, kind, text)
}
func (s *LibraryStore) notifyNotch(kind model.NoticeKind, text string) {
	s.notify(model.NoticeChannelNotch, kind, text)
}
func (s *LibraryStore) buildMediaEntry(uid string, item model.AssetItem, mountRoot, mountReal string) MediaEntry {
	absPath := trim(item.LocalFilePath)
	if absPath == "" && mountRoot != "" && item.RelativePath != "" {
		absPath = filepath.Join(mountRoot, filepath.FromSlash(item.RelativePath))
	}
	return MediaEntry{UID: uid, Kind: item.Kind, Storage: item.Storage, LocalFilePath: absPath, ThumbPath: trim(item.ThumbPath), MountRoot: mountRoot, MountRealRoot: mountReal, Version: s.ItemMediaVersion(item)}
}
func (s *LibraryStore) MediaSnapshot() *MediaSnapshot {
	if s == nil {
		return nil
	}
	if !s.mediaDirty.Load() {
		return s.mediaSnapshot.Load()
	}
	return withLock(&s.mediaMu, func() *MediaSnapshot {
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
		maps.Copy(byUID, s.mediaPending)
		clear(s.mediaPending)
		next := &MediaSnapshot{HubMode: cur.HubMode, HubDataDir: cur.HubDataDir, HubRealDir: cur.HubRealDir, ThumbsDir: cur.ThumbsDir, ThumbsReal: cur.ThumbsReal, ByUID: byUID, ReadRevision: cur.ReadRevision}
		s.mediaSnapshot.Store(next)
		s.mediaDirty.Store(false)
		return next
	})
}
func (s *LibraryStore) patchMediaEntry(item model.AssetItem) {
	if s == nil || !s.hubMode || s.CurrentLocation == nil {
		return
	}
	if uid, ok := identity.ParseULID(item.UID); ok {
		doLock(&s.mediaMu, func() {
			s.mediaPending = nonNilMap(s.mediaPending)
			s.mediaPending[uid] = s.buildMediaEntry(uid, item, s.mediaMountRoots[item.MountID], s.mediaMountReals[item.MountID])
			s.mediaDirty.Store(true)
		})
	}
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
	if s == nil || (s.dbIDIndexRev == s.searchRevision && (s.itemIdxByDBIDSlice != nil || s.itemIndexByDBID != nil)) {
		return
	}
	n, maxSlice := len(s.baseItems), int64(max(len(s.baseItems)*4, 4096))
	sl := s.itemIdxByDBIDSlice
	if cap(sl) < n+1 {
		sl = make([]int32, n+1)
	} else {
		sl = sl[:cap(sl)]
		clear(sl)
	}
	byDBID := s.itemIndexByDBID
	if len(byDBID) > 0 {
		clear(byDBID)
	}
	for i := range s.baseItems {
		if dbID := parseDBID(s.baseItems[i].ID); dbID > 0 {
			if dbID <= maxSlice {
				if int(dbID) >= len(sl) {
					grown := make([]int32, max(int(dbID)+1, len(sl)*2))
					copy(grown, sl)
					sl = grown
				}
				sl[dbID] = int32(i + 1)
			} else {
				if byDBID == nil {
					byDBID = make(map[int64]int, 32)
				}
				byDBID[dbID] = i
			}
		}
	}
	s.itemIdxByDBIDSlice, s.itemIndexByDBID, s.dbIDIndexRev = sl, byDBID, s.searchRevision
}
func (s *LibraryStore) lookupItemIdxByDBID(dbID int64) (int, bool) {
	if dbID > 0 && dbID < int64(len(s.itemIdxByDBIDSlice)) {
		if v := s.itemIdxByDBIDSlice[dbID]; v > 0 {
			return int(v - 1), true
		}
		return 0, false
	}
	idx, ok := s.itemIndexByDBID[dbID]
	return idx, ok
}
func (s *LibraryStore) ensureItemIndexes() {
	if s == nil {
		return
	}
	n := len(s.baseItems)
	if s.indexBuiltRev == s.searchRevision && s.indexBuiltLen == n && s.itemIndexByID != nil && (n == 0 || (s.itemIndexByID[s.baseItems[0].ID] == 0 && s.itemIndexByID[s.baseItems[n-1].ID] == n-1)) {
		return
	}
	byID, byUID := resetMap(s.itemIndexByID, n), resetMap(s.itemIndexByUID, n)
	s.movieByStem = resetMap(s.movieByStem, 0)
	for i := range s.baseItems {
		if it := &s.baseItems[i]; it.Kind == model.AssetKindVideo && strings.EqualFold(it.Ext, ".mov") && it.RelativePath != "" {
			s.movieByStem[motionStem(it)] = i
		}
		if id := s.baseItems[i].ID; id != "" {
			byID[id] = i
		}
		if uid := s.baseItems[i].UID; uid != "" {
			byUID[uid] = i
		}
	}
	s.itemIndexByID, s.itemIndexByUID, s.indexBuiltRev, s.indexBuiltLen = byID, byUID, s.searchRevision, n
}

type motionKey struct {
	mount int64
	stem  string
}

func motionStem(item *model.AssetItem) motionKey {
	return motionKey{item.MountID, strings.TrimSuffix(item.RelativePath, filepath.Ext(item.RelativePath))}
}
func (s *LibraryStore) MotionCandidate(item model.AssetItem) string {
	if item.Kind != model.AssetKindImage || item.RelativePath == "" || item.FileHealth.Missing || s.IsCollectionBoundItem(item) {
		return ""
	}
	s.ensureItemIndexes()
	idx, ok := s.movieByStem[motionStem(&item)]
	if !ok {
		return ""
	}
	m := s.baseItems[idx]
	if m.FileHealth.Missing || s.IsCollectionBoundItem(m) || m.MountUID != item.MountUID {
		return ""
	}
	return m.UID
}
func (s *LibraryStore) findItemIndex(id string) int {
	if s == nil || id == "" {
		return -1
	}
	if dbID := parseDBID(id); dbID > 0 {
		s.ensureItemDBIDIndex()
		if idx, ok := s.lookupItemIdxByDBID(dbID); ok && idx >= 0 && idx < len(s.baseItems) && s.baseItems[idx].ID == id {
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
	doLock(&s.mediaMu, func() {
		clear(s.mediaPending)
		s.mediaDirty.Store(false)
		if !s.hubMode || s.CurrentLocation == nil {
			s.mediaMountRoots, s.mediaMountReals = nil, nil
			s.mediaSnapshot.Store(&MediaSnapshot{ReadRevision: s.searchRevision})
			return
		}
		hubDir, thumbsDir, thumbsReal := trim(s.CurrentLocation.RootPath), "", ""
		if hubDir != "" {
			thumbsDir = filepath.Join(hubDir, libfs.MetaDirName, "thumbs")
			thumbsReal = resolveRealDir(thumbsDir)
		}
		roots, reals := make(map[int64]string, len(s.mounts)), make(map[int64]string, len(s.mounts))
		for _, m := range s.mounts {
			if root := trim(m.RootPath); root != "" {
				roots[m.ID], reals[m.ID] = root, resolveRealDir(root)
			}
		}
		s.mediaMountRoots, s.mediaMountReals = roots, reals
		byUID := make(map[string]MediaEntry, len(s.baseItems))
		for i := range s.baseItems {
			if uid, ok := identity.ParseULID(s.baseItems[i].UID); ok {
				byUID[uid] = s.buildMediaEntry(uid, s.baseItems[i], roots[s.baseItems[i].MountID], reals[s.baseItems[i].MountID])
			}
		}
		s.mediaSnapshot.Store(&MediaSnapshot{HubMode: true, HubDataDir: hubDir, HubRealDir: resolveRealDir(hubDir), ThumbsDir: thumbsDir, ThumbsReal: thumbsReal, ByUID: byUID, ReadRevision: s.searchRevision})
	})
}
func resolveRealDir(dir string) string {
	if dir = trim(dir); dir == "" {
		return ""
	}
	if realPath, err := filepath.EvalSymlinks(dir); err == nil {
		return filepath.Clean(realPath)
	}
	return filepath.Clean(dir)
}
func (s *LibraryStore) rememberCurrentLibrary() {
	if s != nil && s.libraryPointerPath != "" && s.CurrentLocation != nil {
		if err := appconfig.SaveLibraryPointer(s.libraryPointerPath, s.CurrentLocation.RootPath, s.nowFn()); err != nil {
			s.notifyMain(model.NoticeError, fmt.Sprintf("记录上次资产库失败：%v（下次启动将回到引导窗）", err))
		}
	}
}
func (s *LibraryStore) RestoreLastLibrary() LaunchRestoreOutcome {
	if s == nil || s.libraryPointerPath == "" {
		return RestoreNone
	}
	root, ok, err := appconfig.LoadLibraryPointer(s.libraryPointerPath)
	if err != nil {
		s.OnboardingErrorMessage, s.ShowOnboardingWindow = fmt.Sprintf("读取上次资产库记录失败：%v（可重新选择文件夹）", err), true
		return RestoreNone
	}
	if !ok {
		return RestoreNone
	}
	res := libfs.ValidateDirectory(root)
	switch res.Kind {
	case libfs.DirectoryExistingLibrary:
		return pick(s.mountLocation(res.Location), RestoreMounted, RestoreFailed)
	case libfs.DirectoryMissing:
		s.enterDisconnectedState(res.Location)
		return RestoreOffline
	case libfs.DirectoryEmpty, libfs.DirectoryNonEmptyNonLibrary:
		s.OnboardingErrorMessage, s.ShowOnboardingWindow = fmt.Sprintf("上次的资产库「%s」中未找到 AsseTry 索引，请重新选择", res.Location.DisplayName()), true
		return RestoreNotLibrary
	case libfs.DirectoryUnreadableOrUnwritable:
		s.OnboardingErrorMessage = fmt.Sprintf("上次的资产库「%s」当前不可读写，请检查权限或重新选择文件夹", res.Location.DisplayName())
	case libfs.DirectoryNotADirectory:
		s.OnboardingErrorMessage = fmt.Sprintf("上次的资产库路径「%s」已不是文件夹，请重新选择", res.Location.RootPath)
	default:
		s.OnboardingErrorMessage = fmt.Sprintf("上次的资产库「%s」无法识别，请重新选择文件夹", res.Location.DisplayName())
	}
	s.ShowOnboardingWindow = true
	return RestoreFailed
}
func (s *LibraryStore) enterDisconnectedState(loc libfs.LibraryLocation) {
	s.clearDeleteUndoState()
	s.closeDatabaseQuietly()
	s.invalidateAISummaryGeneration()
	s.baseItems = nil
	s.invalidateSearchCache()
	cp := loc
	s.CorruptState, s.CurrentLocation = DatabaseCorruptState{}, &cp
	s.IsLibraryReadOnly, s.PendingNonEmptyConfirmPath, s.PendingNonEmptyItemCount, s.OnboardingErrorMessage = false, "", 0, ""
	s.IsLibraryDisconnected, s.DisconnectedPathText, s.ShowOnboardingWindow = true, loc.RootPath, false
}
func (s *LibraryStore) SelectDirectory(rawPath string, allowNonEmptyDirectly bool) bool {
	res := libfs.ValidateDirectory(rawPath)
	s.OnboardingErrorMessage = ""
	prepareAndMount := func(prefix string) bool {
		if err := libfs.PrepareLibraryStructure(res.Location); err != nil {
			s.OnboardingErrorMessage = fmt.Sprintf("%s：%v", prefix, err)
			return false
		}
		return s.mountLocation(res.Location)
	}
	switch res.Kind {
	case libfs.DirectoryExistingLibrary:
		return s.mountLocation(res.Location)
	case libfs.DirectoryEmpty:
		return prepareAndMount("创建目录结构失败")
	case libfs.DirectoryNonEmptyNonLibrary:
		if allowNonEmptyDirectly {
			return prepareAndMount("初始化库目录失败")
		}
		s.PendingNonEmptyConfirmPath, s.PendingNonEmptyItemCount = res.Location.RootPath, res.ItemCount
	case libfs.DirectoryUnreadableOrUnwritable:
		s.OnboardingErrorMessage = fmt.Sprintf("目录「%s」为只读或无写入权限，无法读写 assetry.sqlite，请重新选择或授予可写权限。", filepath.Base(res.RawPath))
	case libfs.DirectoryMissing:
		s.OnboardingErrorMessage = fmt.Sprintf("找不到目录「%s」，请确认硬盘已连接或重新选择文件夹。", res.RawPath)
	case libfs.DirectoryNotADirectory:
		s.OnboardingErrorMessage = fmt.Sprintf("「%s」是单个文件而不是文件夹，请选择文件夹。", filepath.Base(res.RawPath))
	}
	return false
}
func (s *LibraryStore) loadItemsIntoBase(errPrefix string) {
	s.baseItems = nil
	if items, err := s.loadItems(); err != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("%s：%v", errPrefix, err))
	} else {
		s.baseItems = items
		s.maintainOnWritableOpen()
	}
}
func (s *LibraryStore) mountLocation(loc libfs.LibraryLocation) bool {
	s.clearDeleteUndoState()
	s.IsLibraryDisconnected, s.DisconnectedPathText, s.PendingNonEmptyConfirmPath, s.PendingNonEmptyItemCount, s.OnboardingErrorMessage = false, "", "", 0, ""
	s.CorruptState = DatabaseCorruptState{}
	s.closeDatabaseQuietly()
	cp := loc
	s.CurrentLocation, s.IsLibraryReadOnly, s.ShowOnboardingWindow = &cp, false, false
	filtered := append([]libfs.LibraryLocation{loc}, slices.DeleteFunc(slices.Clone(s.RecentLocations), func(e libfs.LibraryLocation) bool { return e.RootPath == loc.RootPath })...)
	s.RecentLocations = filtered[:min(len(filtered), 5)]
	if err := s.openDatabase(); err != nil {
		s.handleDatabaseOpenFailure(loc, err)
		return false
	}
	s.loadItemsIntoBase("读取库内条目失败")
	s.rememberCurrentLibrary()
	s.notifyMain(model.NoticeInfoIfEmpty, fmt.Sprintf("已挂载资产库：%s", loc.DisplayName()))
	if s.db != nil && len(s.baseItems) > 0 {
		_, _ = s.Reconcile()
	}
	return true
}
func (s *LibraryStore) openDatabase() error {
	s.rotateIngestRuntime()
	loc := *s.CurrentLocation
	if err := libfs.PrepareLibraryStructure(loc); err != nil {
		return err
	}
	return s.openSQLiteFile(loc, loc.DatabasePath(), "打开 SQLite 数据库失败")
}
func (s *LibraryStore) openSQLiteFile(loc libfs.LibraryLocation, dbPath, openErrPrefix string) (err error) {
	defer catchErr(&err)
	ctx, cancel := dbCtx()
	defer cancel()
	_, statErr := os.Stat(dbPath)
	isNew := statErr != nil && os.IsNotExist(statErr)
	if !isNew {
		if e := schema.PreflightExistingSQLiteHeader(dbPath); e != nil {
			s.db = nil
			return e
		}
	}
	db, e := sqlite.Open(ctx, dbPath, sqlite.OpenOptions{BusyTimeout: 5 * time.Second})
	if e != nil {
		s.db = nil
		checkf(e, "%s", openErrPrefix)
	}
	s.db = db
	defer func() {
		if r := recover(); r != nil {
			db.Close()
			s.db = nil
			panic(r)
		}
	}()
	if !isNew {
		if ok, msg := schema.QuickCheck(ctx, db); !ok {
			check(schema.NewCorruptError(msg))
		}
		if _, _, e := libfs.BackupDatabaseFileOnOpen(loc, dbPath, s.nowFn()); e != nil {
			s.notifyMain(model.NoticeError, fmt.Sprintf("今日备份未完成：%v", e))
		} else if e := libfs.PruneBackups(loc); e != nil {
			s.notifyMain(model.NoticeError, fmt.Sprintf("清理旧备份未完成：%v", e))
		}
	}
	check(schema.ApplyConnectionPragmas(ctx, db))
	var migOpts schema.MigrateOptions
	if _, e := os.Stat(loc.LibraryIDPath()); e != nil {
		migOpts.LibraryUID = identity.NewULID(s.nowFn())
	}
	check(schema.MigrateDatabase(ctx, db, migOpts))
	s.reconcileLibraryUIDOnOpen(ctx, db, loc, false)
	check(libfs.CleanTmpDir(loc))
	s.ResetInterruptedOCR()
	s.ResetInterruptedThumb()
	_, _ = s.RepairMissingThumbs()
	if e := s.ResetInterruptedAISummary(); e != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("%v（AI 标题摘要队列可能停滞）", e))
	}
	return nil
}
func (s *LibraryStore) reconcileLibraryUIDOnOpen(ctx context.Context, db *sqlite.DB, loc libfs.LibraryLocation, readOnly bool) {
	metaUID, err := schema.ReadLibraryUID(ctx, db)
	if err != nil {
		s.libraryUID = ""
		s.notifyMain(model.NoticeError, err.Error())
		return
	}
	if s.libraryUID = metaUID; metaUID == "" {
		return
	}
	if data, err := os.ReadFile(loc.LibraryIDPath()); err == nil {
		if fileUID, ok := identity.ParseULID(trim(string(data))); !ok || fileUID != metaUID {
			s.notifyMain(model.NoticeError, fmt.Sprintf("检测到库身份标识副本与数据库不一致（以数据库 %s 为准，%s 未覆写）", metaUID, libfs.LibraryIDFileName))
		}
	} else if !os.IsNotExist(err) {
		s.notifyMain(model.NoticeError, fmt.Sprintf("读取库身份标识副本失败（以数据库为准）：%v", err))
	} else if !readOnly {
		if err := writeLibraryIDAtomically(loc, metaUID); err != nil {
			s.notifyMain(model.NoticeError, fmt.Sprintf("写入库身份标识副本失败：%v", err))
		}
	}
}
func writeLibraryIDAtomically(loc libfs.LibraryLocation, libraryUID string) error {
	_, _, err := writeExportFileAtomic(loc.LibraryIDPath(), []byte(libraryUID+"\n"))
	return err
}
func (s *LibraryStore) handleDatabaseOpenFailure(loc libfs.LibraryLocation, err error) {
	s.CorruptState = DatabaseCorruptState{IsActive: true, ErrorText: err.Error(), LatestBackupPath: libfs.LatestBackup(loc)}
	s.baseItems, s.ShowOnboardingWindow = nil, true
	s.resetEmbeddingState()
	s.invalidateSearchCache()
	s.notifyMain(model.NoticeClear, "")
}
func (s *LibraryStore) dbPathFor(loc libfs.LibraryLocation) string {
	return pick(s.hubMode, loc.HubDatabasePath(), loc.DatabasePath())
}
func (s *LibraryStore) RestoreFromLatestBackup() bool {
	if s.CurrentLocation == nil {
		return false
	}
	loc := *s.CurrentLocation
	s.closeDatabaseQuietly()
	if err := libfs.RestoreDatabaseFileFromBackup(loc, s.dbPathFor(loc), s.nowFn(), schema.VerifyAndCheckpointStagedDB); err != nil {
		s.CorruptState.ErrorText = fmt.Sprintf("从备份恢复失败：%v", err)
		return false
	}
	s.CorruptState = DatabaseCorruptState{}
	s.invalidateSearchCache()
	if s.hubMode {
		return s.reopenHubAfterRecovery(loc)
	}
	if err := s.openDatabase(); err != nil {
		s.handleDatabaseOpenFailure(loc, err)
		return false
	}
	s.loadItemsIntoBase("恢复后读取条目失败")
	s.ShowOnboardingWindow = false
	s.rememberCurrentLibrary()
	s.notifyMain(model.NoticeInfo, "已从最近每日备份恢复资产库")
	return true
}
func (s *LibraryStore) reopenHubAfterRecovery(loc libfs.LibraryLocation) bool {
	s.IsLibraryReadOnly, s.IsLibraryDisconnected, s.DisconnectedPathText = false, false, ""
	s.baseItems, s.mounts, s.mountsByID, s.mountsByUID = nil, nil, nil, nil
	fail := func(err error) bool { s.handleDatabaseOpenFailure(loc, err); return false }
	if err := s.openHubDatabase(loc); err != nil {
		return fail(err)
	}
	if err := s.withDB(func(ctx context.Context) error {
		if err := s.ensureSystemMounts(ctx, loc, s.migrateLegacyInboxDir(ctx, loc)); err != nil {
			return err
		}
		return s.reloadMountsFromDB(ctx)
	}); err != nil {
		return fail(err)
	}
	s.RefreshMountOnlineStates()
	if err := s.reloadItemsFromDB(); err != nil {
		return fail(fmt.Errorf("恢复后读取条目失败：%w", err))
	}
	s.maintainOnWritableOpen()
	s.ShowOnboardingWindow = false
	s.notifyMain(model.NoticeInfo, "已从最近每日备份恢复数据目录索引")
	return true
}
func (s *LibraryStore) OpenInReadOnlyProtection() bool {
	if s.CurrentLocation == nil {
		return false
	}
	s.rotateIngestRuntime()
	loc := *s.CurrentLocation
	s.invalidateSearchCache()
	s.invalidateAISummaryGeneration()
	ctx, cancel := dbCtx()
	defer cancel()
	if db, err := sqlite.Open(ctx, s.dbPathFor(loc), sqlite.OpenOptions{ReadOnly: true, BusyTimeout: 5 * time.Second}); err == nil {
		if ok, chkMsg := schema.QuickCheck(ctx, db); ok {
			s.db, s.IsLibraryReadOnly, s.IsLibraryDisconnected, s.DisconnectedPathText, s.CorruptState = db, true, false, "", DatabaseCorruptState{}
			s.reconcileLibraryUIDOnOpen(ctx, db, loc, true)
			if s.hubMode {
				if mErr := s.reloadMountsFromDB(ctx); mErr != nil {
					s.baseItems, s.mounts, s.mountsByID, s.mountsByUID, s.ShowOnboardingWindow = nil, nil, nil, nil, false
					s.notifyMain(model.NoticeError, fmt.Sprintf("只读保护模式读取挂载列表失败：%v", mErr))
					return true
				}
				s.RefreshMountOnlineStates()
			}
			items, lErr := s.loadItems()
			s.ShowOnboardingWindow = false
			if !s.hubMode {
				s.rememberCurrentLibrary()
			}
			if lErr != nil {
				s.baseItems = nil
				s.notifyMain(model.NoticeError, fmt.Sprintf("只读保护模式读取条目失败：%v", lErr))
				return true
			}
			s.baseItems = items
			s.notifyMain(model.NoticeInfo, "已进入只读保护模式：数据只可查看，全部写入暂被拦截")
			return true
		} else {
			s.CorruptState.ErrorText = fmt.Sprintf("只读校验仍未通过：%s", chkMsg)
			db.Close()
		}
	} else {
		s.CorruptState.ErrorText = fmt.Sprintf("只读打开失败：%v", err)
	}
	s.db, s.libraryUID, s.IsLibraryReadOnly, s.CorruptState.IsActive, s.ShowOnboardingWindow = nil, "", true, false, false
	s.baseItems, s.mounts, s.mountsByID, s.mountsByUID = nil, nil, nil, nil
	s.notifyMain(model.NoticeInfo, "已进入只读保护模式：数据库暂不可读，仅可查看空列表")
	return true
}
func (s *LibraryStore) Close() {
	s.clearDeleteUndoState()
	s.invalidateAISummaryGeneration()
	s.closeDatabaseQuietly()
}
func (s *LibraryStore) closeDatabaseQuietly() {
	s.rotateIngestRuntime()
	s.invalidateAISummaryGeneration()
	s.resetEmbeddingState()
	if s.db == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if !s.IsLibraryReadOnly {
		if _, err := s.db.Query(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
			s.notifyMain(model.NoticeError, fmt.Sprintf("关闭前 WAL checkpoint 未完成：%v", err))
		}
	}
	if err := s.db.Close(); err != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("关闭数据库连接失败：%v", err))
	}
	s.db, s.libraryUID, s.IsLibraryReadOnly = nil, "", false
	clear(s.itemRevisions)
	clear(s.thumbInflight)
	clear(s.visualInflight)
	s.invalidateSearchCache()
}
func (s *LibraryStore) CancelPendingNonEmptyConfirmation() {
	s.PendingNonEmptyConfirmPath, s.PendingNonEmptyItemCount = "", 0
}
func (s *LibraryStore) CreateRecommendedSubfolderAndBind(parentPath string) bool {
	sub := libfs.RecommendedSubfolderPath(parentPath)
	if err := libfs.PrepareLibraryStructure(libfs.NewLibraryLocation(sub)); err != nil {
		s.OnboardingErrorMessage = fmt.Sprintf("无法在「%s」下创建 %s：%v", filepath.Base(parentPath), libfs.RecommendedSubfolderName, err)
		return false
	}
	return s.SelectDirectory(sub, true)
}
func (s *LibraryStore) ResetToOnboarding() {
	s.OnboardingErrorMessage, s.PendingNonEmptyConfirmPath, s.PendingNonEmptyItemCount, s.ShowOnboardingWindow = "", "", 0, true
}
func (s *LibraryStore) loadItems() (items []model.AssetItem, err error) {
	defer catchErr(&err)
	guard(s.db == nil, "数据库连接未建立")
	check(s.withDB(func(ctx context.Context) error {
		ds := s.newDBStore()
		var e error
		if items, e = ds.loadAllItems(ctx, *s.CurrentLocation); e != nil {
			return e
		}
		return ds.attachExternalFacts(ctx, items)
	}))
	s.invalidateSearchCache()
	for i := range items {
		s.decorateLoadedItem(&items[i])
	}
	s.loadEmbeddingRows()
	return items, nil
}
