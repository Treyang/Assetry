package core

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"assetry/internal/core/ai"
	"assetry/internal/core/identity"
	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/ocrhelper"
	"github.com/egoist/mygo/plugins/sqlite"
)

type deletedSnapshot struct {
	item                                                 model.AssetItem
	index                                                int
	relPath, trashPath, libraryRoot, mountUID, mountRoot string
}

type deleteUndoEntry struct {
	items []*deletedSnapshot
}

// DeleteOutcome 描述一次删除请求的处理结果。
type DeleteOutcome int

const (
	DeletePerformed DeleteOutcome = iota
	DeleteNeedsInPlaceConfirm
	DeleteFailed
)

// PendingInPlaceDelete 描述一条等待用户确认的 in_place 删除。
type PendingInPlaceDelete struct {
	ItemID, Title, RelPath string
	MemberIDs              []string
	fromNotch              bool
}

// DatabaseCorruptState 描述数据库损坏待处理状态与可用的恢复手段。
type DatabaseCorruptState struct {
	IsActive, ReadOnlyMode      bool
	ErrorText, LatestBackupPath string
}

// LaunchRestoreOutcome 描述启动时恢复上次资产库的处理结果。
type LaunchRestoreOutcome int

const (
	RestoreNone LaunchRestoreOutcome = iota
	RestoreMounted
	RestoreOffline
	RestoreNotLibrary
	RestoreFailed
)

// LibraryStore 驱动真实本地库全链路：路径引导、SQLite 持久化、瀑布流检索与检查器编辑。
type LibraryStore struct {
	CurrentLocation            *libfs.LibraryLocation
	RecentLocations            []libfs.LibraryLocation
	IsLibraryReadOnly          bool
	IsLibraryDisconnected      bool
	DisconnectedPathText       string
	PendingNonEmptyConfirmPath string
	PendingNonEmptyItemCount   int
	OnboardingErrorMessage     string
	ShowOnboardingWindow       bool
	CorruptState               DatabaseCorruptState

	baseItems            []model.AssetItem
	deleteUndoStack      []deleteUndoEntry
	PendingInPlaceDelete *PendingInPlaceDelete
	notifier             model.Notifier

	db                      *sqlite.DB
	libraryUID              string
	nowFn                   func() time.Time
	trash                   libfs.TrashService
	lastManagedCopyStrategy string

	ingestGen     uint64
	ingestRuntime *ingest.IngestRuntime
	ingestGate    *ingest.IngestGate
	ingestHooks   *ingest.IngestIOHooks

	libraryPointerPath string

	hubMode        bool
	hubPointerPath string
	mounts         []model.Mount
	mountsByID     map[int64]*model.Mount
	mountsByUID    map[string]*model.Mount

	searchCache     map[string][]model.AssetItem
	searchRevision  int64
	excerptCache    map[int64]string
	excerptCacheRev int64

	itemIndexByID  map[string]int
	itemIndexByUID map[string]int
	indexBuiltRev  int64
	indexBuiltLen  int

	// 组卡增量索引（按 searchRevision 惰性重建，见 ensureGroupIndex）。
	groupIndexRev   int64
	groupKeyByID    map[string]string
	groupMembersIdx map[string][]int
	groupIndexByKey map[string]int
	groupedCache    []model.ItemGroup

	mediaSnapshot atomic.Pointer[MediaSnapshot]

	ocrClient         ocrhelper.OCRClient
	ocrTimeout        time.Duration
	thumbClient       ocrhelper.OCRClient
	thumbTimeout      time.Duration
	thumbAttemptsByID map[string]int

	revisionCounter atomic.Int64
	itemRevisions   map[string]int64
	thumbInflight   map[string]int64
	thumbPriority   []string // 019：前端可见区条目 id 优先顺序（仅领取排序，主线程写）
	visualInflight  map[string]bool
	posterFetcher   PosterFetchFunc

	aiConfigPath string
	aiClient     ai.AIClient
	aiConfigMu   sync.Mutex
	aiMu         sync.Mutex
	aiGeneration int64
	aiBatchKeys  map[string]bool
	aiManualKeys map[string]bool
	aiProgress   AISummaryProgress

	moveBeforeRemoveHook    func(srcAbs string)
	moveAfterQuarantineHook func(srcAbs string)

	// 018 M5 语义嵌入：行表仅主线程读写，快照经 atomic.Pointer 无锁发布（见 embeddings.go）。
	embeddingSnapshot  atomic.Pointer[EmbeddingIndexSnapshot]
	embedMu            sync.Mutex
	embedGeneration    int64
	embedInflight      map[string]bool
	embedFailed        map[string]bool
	embedRows          map[embeddingRowKey]embeddingRow
	embedTextCache     map[string]embeddingTextCacheEntry
	embedActiveTextKey string
	embedLastError     string
	embeddingClient    ai.EmbeddingClient
}

// NewLibraryStore 初始化状态仓库。
func NewLibraryStore() *LibraryStore {
	return &LibraryStore{
		notifier: model.NoopNotifier{}, nowFn: time.Now, ShowOnboardingWindow: true,
		trash: libfs.SystemTrashService{}, ocrTimeout: 30 * time.Second,
		itemRevisions: make(map[string]int64), thumbInflight: make(map[string]int64),
		visualInflight: make(map[string]bool),
		ingestGen:      1, ingestRuntime: ingest.NewIngestRuntime(), aiGeneration: 1,
		groupIndexRev:   -1,
		embedGeneration: 1, embedInflight: make(map[string]bool), embedFailed: make(map[string]bool),
		embedRows: make(map[embeddingRowKey]embeddingRow),
	}
}

func (s *LibraryStore) bumpItemRevision(id string) int64 {
	rev := s.revisionCounter.Add(1)
	if id != "" {
		if s.itemRevisions == nil {
			s.itemRevisions = make(map[string]int64)
		}
		s.itemRevisions[id] = rev
	}
	return rev
}

func (s *LibraryStore) itemRevision(id string) int64 { return s.itemRevisions[id] }

func (s *LibraryStore) invalidateSearchCache() {
	s.searchRevision++
	s.searchCache = nil
	s.excerptCache = nil
	s.indexBuiltRev = -1
	s.groupIndexRev = -1 // 组卡索引随库修订惰性失效，下次组查询时按当前修订重建一次。
	s.publishMediaSnapshot()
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

func (s *LibraryStore) HasUndoableDelete() bool { return len(s.deleteUndoStack) > 0 }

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
	if entry := s.lastUndoEntry(); entry != nil && len(entry.items) > 0 {
		return entry.items[len(entry.items)-1]
	}
	return nil
}

func (s *LibraryStore) pushUndoEntry(snapshots ...*deletedSnapshot) {
	if len(snapshots) > 0 {
		s.deleteUndoStack = append(s.deleteUndoStack, deleteUndoEntry{items: snapshots})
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
	keptEntries := make([]deleteUndoEntry, 0, len(s.deleteUndoStack))
	for _, entry := range s.deleteUndoStack {
		keptItems := make([]*deletedSnapshot, 0, len(entry.items))
		for _, snap := range entry.items {
			if snap != nil {
				if _, gone := purged[snap.item.ID]; !gone {
					keptItems = append(keptItems, snap)
				}
			}
		}
		if len(keptItems) > 0 {
			keptEntries = append(keptEntries, deleteUndoEntry{items: keptItems})
		}
	}
	s.deleteUndoStack = keptEntries
	if len(s.deleteUndoStack) == 0 {
		s.notifyMain(model.NoticeClearUndoBinding, "")
	}
}

// RebuildFTS 按当前全部活跃条目重新构建全文检索索引。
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
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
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
	return out
}

func (s *LibraryStore) ItemCount() int {
	if s == nil {
		return 0
	}
	return len(s.baseItems)
}

func (s *LibraryStore) ItemByID(id string) (model.AssetItem, bool) {
	if idx := s.findItemIndex(id); idx >= 0 {
		return cloneItem(s.baseItems[idx]), true
	}
	return model.AssetItem{}, false
}

func (s *LibraryStore) LibraryUID() string { return s.libraryUID }

func (s *LibraryStore) ItemByUID(uid string) (model.AssetItem, bool) {
	canonical, ok := identity.ParseULID(uid)
	if !ok || len(s.baseItems) == 0 {
		return model.AssetItem{}, false
	}
	s.ensureItemIndexes()
	if idx, ok := s.itemIndexByUID[canonical]; ok && idx >= 0 && idx < len(s.baseItems) && s.baseItems[idx].UID == canonical {
		return cloneItem(s.baseItems[idx]), true
	}
	return model.AssetItem{}, false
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
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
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
