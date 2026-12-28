package core

import (
	"assetry/internal/core/ai"
	"assetry/internal/core/identity"
	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/ocrhelper"
	"context"
	"errors"
	"fmt"
	"github.com/egoist/mygo/plugins/sqlite"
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
		searchCache                                             map[string][]model.AssetItem
		filterViewCache                                         map[string][]model.AssetItem
		tagCountsCache                                          []model.TagCount
		tagCountsRev, statsRev                                  int64
		untaggedCountCache                                      int
		kindCountsCache                                         map[model.AssetKind]int
		searchRevision, excerptCacheRev                         int64
		excerptCache                                            map[int64]string
		itemIndexByID, itemIndexByUID                           map[string]int
		itemIndexByDBID                                         map[int64]int
		dbIDIndexRev                                            int64
		tagIndex, extIndex                                      map[string][]int
		invIndexRev                                             int64
		indexBuiltRev, groupIndexRev                            int64
		indexBuiltLen                                           int
		groupKeyByID                                            map[string]string
		groupMembersIdx                                         map[string][]int
		groupIndexByKey                                         map[string]int
		groupedCache                                            []model.ItemGroup
		mediaSnapshot                                           atomic.Pointer[MediaSnapshot]
		mediaMu                                                 sync.Mutex
		mediaDirty                                              atomic.Bool
		mediaPending                                            map[string]MediaEntry
		mediaMountRoots                                         map[int64]string
		mediaMountReals                                         map[int64]string
		visualTableExists                                       bool
		visualTableDB                                           *sqlite.DB
		ocrClient, thumbClient                                  ocrhelper.OCRClient
		ocrTimeout, thumbTimeout                                time.Duration
		thumbAttemptsByID                                       map[string]int
		revisionCounter                                         atomic.Int64
		itemRevisions, thumbInflight                            map[string]int64
		thumbPriority                                           []string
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

func resetMap[K comparable, V any](m map[K]V, hint int) map[K]V {
	if m == nil {
		return make(map[K]V, hint)
	}
	clear(m)
	return m
}
func NewLibraryStore() *LibraryStore {
	return &LibraryStore{notifier: model.NoopNotifier{}, nowFn: time.Now, ShowOnboardingWindow: true, trash: libfs.SystemTrashService{}, ocrTimeout: 30 * time.Second, itemRevisions: map[string]int64{}, thumbInflight: map[string]int64{}, visualInflight: map[string]bool{}, ingestGen: 1, ingestRuntime: ingest.NewIngestRuntime(), aiGeneration: 1, groupIndexRev: -1, tagCountsRev: -1, statsRev: -1, dbIDIndexRev: -1, invIndexRev: -1, embedGeneration: 1, embedInflight: map[string]bool{}, embedFailed: map[string]bool{}, embedRows: map[embeddingRowKey]embeddingRow{}}
}
func (s *LibraryStore) bumpItemRevision(id string) int64 {
	rev := s.revisionCounter.Add(1)
	if id != "" {
		if s.itemRevisions == nil {
			s.itemRevisions = map[string]int64{}
		}
		s.itemRevisions[id] = rev
	}
	return rev
}
func (s *LibraryStore) itemRevision(id string) int64 { return s.itemRevisions[id] }
func (s *LibraryStore) invalidateSearchCache() {
	s.searchRevision++
	s.searchCache, s.filterViewCache, s.excerptCache, s.indexBuiltRev, s.dbIDIndexRev, s.groupIndexRev, s.tagCountsRev, s.statsRev, s.invIndexRev = nil, nil, nil, -1, -1, -1, -1, -1, -1
	s.aiScanCursor, s.aiEmptyScanValid = 0, false
	s.publishMediaSnapshot()
}

// invalidateAIMetaInMemory 原地同步受影响条目的分组缓存并推进 searchRevision，
// 不重建 itemIndex、groupIndex 与 MediaSnapshot（AI 标题/概要/状态变更不影响文件路径与缩略图）。
func (s *LibraryStore) invalidateAIMetaInMemory(idxs []int, searchChanged bool) {
	if s == nil {
		return
	}
	prevRev := s.searchRevision
	for _, idx := range idxs {
		s.syncGroupedCacheItem(idx)
	}
	s.searchRevision++
	if s.indexBuiltRev == prevRev {
		s.indexBuiltRev = s.searchRevision
	}
	if s.dbIDIndexRev == prevRev {
		s.dbIDIndexRev = s.searchRevision
	}
	if s.invIndexRev == prevRev {
		s.invIndexRev = s.searchRevision
	}
	if s.groupIndexRev == prevRev {
		s.groupIndexRev = s.searchRevision
	}
	if s.excerptCacheRev == prevRev {
		s.excerptCacheRev = s.searchRevision
	}
	if searchChanged || len(s.searchCache) > 0 {
		s.searchCache = nil
	}
	s.filterViewCache = nil
	if s.tagCountsRev == prevRev {
		s.tagCountsRev = s.searchRevision
	}
	if s.statsRev == prevRev {
		s.statsRev = s.searchRevision
	}
	s.aiEmptyScanValid = false
}
func (s *LibraryStore) SetTrashService(trash libfs.TrashService) {
	if trash == nil {
		s.trash = libfs.SystemTrashService{}
	} else {
		s.trash = trash
	}
}
func (s *LibraryStore) SetClock(now func() time.Time) {
	if now == nil {
		s.nowFn = time.Now
	} else {
		s.nowFn = now
	}
}
func (s *LibraryStore) SetLibraryPointerPath(p string) {
	if s != nil {
		s.libraryPointerPath = strings.TrimSpace(p)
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
	purged := make(map[string]struct{}, len(purgedIDs))
	for _, id := range purgedIDs {
		purged[id] = struct{}{}
	}
	kept := make([]deleteUndoEntry, 0, len(s.deleteUndoStack))
	for _, entry := range s.deleteUndoStack {
		var items []*deletedSnapshot
		for _, snap := range entry.items {
			if snap != nil {
				if _, gone := purged[snap.item.ID]; !gone {
					items = append(items, snap)
				}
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
func (s *LibraryStore) RebuildFTS() error {
	if s.IsLibraryDisconnected {
		return fmt.Errorf("库路径已失联，无法重建检索索引")
	}
	if s.db == nil {
		return fmt.Errorf("数据库连接未建立，无法重建检索索引")
	}
	if s.IsLibraryReadOnly {
		return fmt.Errorf("当前库处于只读保护模式，重建检索索引已被拦截")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := (&dbStore{db: s.db}).rebuildAllFTS(ctx, s.baseItems); err != nil {
		return err
	}
	s.invalidateSearchCache()
	return nil
}
func (s *LibraryStore) maintainOnWritableOpen() {
	if s.db == nil || s.IsLibraryReadOnly || s.IsLibraryDisconnected {
		return
	}
	ctx, cancel := dbCtx()
	defer cancel()
	ds := &dbStore{db: s.db}
	if cleaned, err := ds.cleanLegacyFailedOCRFTSOnce(ctx, s.baseItems); err == nil && cleaned > 0 {
		s.invalidateSearchCache()
	}
	if purgedIDs, err := ds.purgeExpiredSoftDeletedNotesAndLinks(ctx, s.nowFn().Add(-SoftDeleteRetention).UnixMilli()); err == nil && len(purgedIDs) > 0 {
		s.removeFromDeleteUndoStack(purgedIDs)
	}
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
func (s *LibraryStore) ItemByID(id string) (model.AssetItem, bool) {
	if idx := s.findItemIndex(id); idx >= 0 {
		cp := cloneItem(s.baseItems[idx])
		s.hydrateOCRText(&cp)
		return cp, true
	}
	return model.AssetItem{}, false
}
func (s *LibraryStore) ItemByUID(uid string) (model.AssetItem, bool) {
	canonical, ok := identity.ParseULID(uid)
	if !ok || len(s.baseItems) == 0 {
		return model.AssetItem{}, false
	}
	s.ensureItemIndexes()
	if idx, ok := s.itemIndexByUID[canonical]; ok && idx >= 0 && idx < len(s.baseItems) && s.baseItems[idx].UID == canonical {
		cp := cloneItem(s.baseItems[idx])
		s.hydrateOCRText(&cp)
		return cp, true
	}
	return model.AssetItem{}, false
}

// syncGroupedCacheItem updates the single cached ItemGroup containing baseItems[idx] in O(1).
func (s *LibraryStore) syncGroupedCacheItem(idx int) {
	if s == nil || idx < 0 || idx >= len(s.baseItems) || s.groupIndexRev != s.searchRevision || s.groupKeyByID == nil {
		return
	}
	item := s.baseItems[idx]
	key, ok := s.groupKeyByID[item.ID]
	if !ok {
		return
	}
	gi, ok := s.groupIndexByKey[key]
	if !ok || gi < 0 || gi >= len(s.groupedCache) {
		return
	}
	g := &s.groupedCache[gi]
	changed := false
	for j := range g.Members {
		if g.Members[j].ID == item.ID {
			g.Members[j] = item
			changed = true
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
	if s.IsLibraryReadOnly {
		s.notifyMain(model.NoticeError, "当前库处于只读保护模式，编辑操作已被拦截（可先从备份恢复或重新选择库）")
		return
	}
	if s.IsLibraryDisconnected || s.db == nil {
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
	ctx, cancel := dbCtx()
	defer cancel()
	if err := (&dbStore{db: s.db}).updateItemMutable(ctx, candidate); err != nil {
		s.reportStoreError(err, false)
		return
	}
	s.baseItems[idx] = candidate
	s.invalidateSearchCache()
}
func cloneItem(a model.AssetItem) model.AssetItem {
	cp := a
	if len(a.Tags) > 0 {
		cp.Tags = slices.Clone(a.Tags)
	}
	if len(a.AIOutputs) > 0 {
		cp.AIOutputs = slices.Clone(a.AIOutputs)
	}
	if len(a.DominantColors) > 0 {
		cp.DominantColors = slices.Clone(a.DominantColors)
	}
	return cp
}

// AppName 与 AppVersion 供界面、桥接与健康自检统一展示。
const (
	AppName    = "assetry"
	AppVersion = "0.1.0-alpha"
)

func (s *LibraryStore) SetNotifier(n model.Notifier) {
	if s == nil {
		return
	}
	if n == nil {
		s.notifier = model.NoopNotifier{}
		return
	}
	s.notifier = n
}
func (s *LibraryStore) notify(channel model.NoticeChannel, kind model.NoticeKind, text string) {
	if s != nil && s.notifier != nil {
		s.notifier.Notice(model.Notice{Channel: channel, Kind: kind, Text: text})
	}
}
func (s *LibraryStore) notifyMain(kind model.NoticeKind, text string) {
	s.notify(model.NoticeChannelMain, kind, text)
}
func (s *LibraryStore) notifyNotch(kind model.NoticeKind, text string) {
	s.notify(model.NoticeChannelNotch, kind, text)
}

type (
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
	UpdatePhaseIdle, UpdatePhaseChecking, UpdatePhaseUpToDate, UpdatePhaseAvailable      UpdatePhase = "idle", "checking", "up_to_date", "available"
	UpdatePhaseDownloading, UpdatePhaseReady, UpdatePhaseFailed, UpdatePhaseUnconfigured UpdatePhase = "downloading", "ready", "failed", "unconfigured"
)

var ErrUpdateFeedNotConfigured = errors.New("软件更新服务尚未接入，当前版本无法在线检查更新")

func (u UnconfiguredUpdateService) CurrentVersion() string {
	return firstNonEmpty(strings.TrimSpace(u.Version), AppVersion)
}
func (u UnconfiguredUpdateService) Check(context.Context) (UpdateInfo, bool, error) {
	return UpdateInfo{}, false, ErrUpdateFeedNotConfigured
}
func (u UnconfiguredUpdateService) Download(context.Context, UpdateInfo, func(int64, int64)) (string, error) {
	return "", ErrUpdateFeedNotConfigured
}
func (u UnconfiguredUpdateService) Install(string) error { return ErrUpdateFeedNotConfigured }
