package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"assetry/internal/core/ai"
	"assetry/internal/core/appconfig"
	"assetry/internal/core/identity"
	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/core/ocrhelper"
	"assetry/internal/core/schema"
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

	searchCache    map[string][]model.AssetItem
	searchRevision int64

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

func (s *LibraryStore) rememberCurrentLibrary() {
	if s == nil || s.libraryPointerPath == "" || s.CurrentLocation == nil {
		return
	}
	if err := appconfig.SaveLibraryPointer(s.libraryPointerPath, s.CurrentLocation.RootPath, s.nowFn()); err != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("记录上次资产库失败：%v（下次启动将回到引导窗）", err))
	}
}

// RestoreLastLibrary 在启动时按指针恢复上次资产库，绝不静默建新库。
func (s *LibraryStore) RestoreLastLibrary() LaunchRestoreOutcome {
	if s == nil || s.libraryPointerPath == "" {
		return RestoreNone
	}
	root, ok, err := appconfig.LoadLibraryPointer(s.libraryPointerPath)
	if err != nil {
		s.OnboardingErrorMessage = fmt.Sprintf("读取上次资产库记录失败：%v（可重新选择文件夹）", err)
		s.ShowOnboardingWindow = true
		return RestoreNone
	}
	if !ok {
		return RestoreNone
	}
	res := libfs.ValidateDirectory(root)
	switch res.Kind {
	case libfs.DirectoryExistingLibrary:
		if s.mountLocation(res.Location) {
			return RestoreMounted
		}
		return RestoreFailed
	case libfs.DirectoryMissing:
		s.enterDisconnectedState(res.Location)
		return RestoreOffline
	case libfs.DirectoryEmpty, libfs.DirectoryNonEmptyNonLibrary:
		s.OnboardingErrorMessage = fmt.Sprintf("上次的资产库「%s」中未找到 assetry 索引，请重新选择", res.Location.DisplayName())
		s.ShowOnboardingWindow = true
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
	s.CorruptState = DatabaseCorruptState{}
	s.IsLibraryReadOnly, s.PendingNonEmptyConfirmPath, s.PendingNonEmptyItemCount, s.OnboardingErrorMessage = false, "", 0, ""
	cp := loc
	s.CurrentLocation = &cp
	s.IsLibraryDisconnected, s.DisconnectedPathText, s.ShowOnboardingWindow = true, loc.RootPath, false
}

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

func (s *LibraryStore) FilterItems(q model.ItemQuery) []model.AssetItem {
	return s.filterItemsInternal(q, true)
}

func (s *LibraryStore) FilterItemsView(q model.ItemQuery) []model.AssetItem {
	return s.filterItemsInternal(q, false)
}

func (s *LibraryStore) filterItemsInternal(q model.ItemQuery, cloneResult bool) []model.AssetItem {
	keywords := strings.Fields(strings.TrimSpace(q.Text))
	source := s.baseItems
	if len(keywords) > 0 {
		source = s.searchHits(keywords)
	}
	var extSet, mountSet map[string]bool
	if len(q.Exts) > 0 {
		extSet = make(map[string]bool, len(q.Exts))
		for _, e := range q.Exts {
			if norm := model.NormalizeExt(e); norm != "" {
				extSet[norm] = true
			}
		}
	}
	if len(q.MountUIDs) > 0 {
		mountSet = make(map[string]bool, len(q.MountUIDs))
		for _, u := range q.MountUIDs {
			if norm, ok := identity.ParseULID(u); ok {
				mountSet[norm] = true
			} else if trimmed := strings.TrimSpace(u); trimmed != "" {
				mountSet[trimmed] = true
			}
		}
	}
	out := make([]model.AssetItem, 0, len(source))
	for _, item := range source {
		if q.UntaggedOnly && !item.IsUntagged() {
			continue
		}
		if q.Space != "" {
			sp := item.Space
			if sp == "" {
				sp = model.ItemSpaceMount
			}
			if sp != q.Space {
				continue
			}
		}
		if (q.AssetTier != "" && item.AssetTier != q.AssetTier) ||
			(len(mountSet) > 0 && !mountSet[item.MountUID]) ||
			(q.KindGroup != "" && model.KindGroupOf(item.Kind) != q.KindGroup) ||
			(len(extSet) > 0 && !extSet[model.NormalizeExt(item.Ext)]) {
			continue
		}
		if len(q.Tags) > 0 {
			ok := true
			for _, reqTag := range q.Tags {
				if reqTag != "" && !slices.Contains(item.Tags, reqTag) {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
		}
		if len(q.Colors) > 0 && !ColorMatches(item.DominantColors, q.Colors) {
			continue
		}
		if s.matchesSidebarFilter(item, q.Filter) {
			if cloneResult {
				out = append(out, cloneItem(item))
			} else {
				out = append(out, item)
			}
		}
	}
	sortItemsBy(out, q.SortBy)
	return out
}

// sortItemsBy 按 SortBy 对过滤结果排序（018 M2）：
// newest（默认，创建时间倒序）、oldest、name_asc、name_desc、size_desc；
// 未知键回落 newest。默认顺序保持稳定（同创建时间靠后插入的条目优先），不破坏既有列表观感。
func sortItemsBy(items []model.AssetItem, sortBy string) {
	byNewest := func(i, j int) bool {
		if !items[i].CreatedAt.Equal(items[j].CreatedAt) {
			return items[i].CreatedAt.After(items[j].CreatedAt)
		}
		return parseDBID(items[i].ID) > parseDBID(items[j].ID)
	}
	switch strings.TrimSpace(sortBy) {
	case "oldest":
		sort.SliceStable(items, func(i, j int) bool {
			if !items[i].CreatedAt.Equal(items[j].CreatedAt) {
				return items[i].CreatedAt.Before(items[j].CreatedAt)
			}
			return parseDBID(items[i].ID) < parseDBID(items[j].ID)
		})
	case "name_asc":
		sort.SliceStable(items, func(i, j int) bool {
			a, b := strings.ToLower(items[i].Title), strings.ToLower(items[j].Title)
			if a != b {
				return a < b
			}
			return byNewest(i, j)
		})
	case "name_desc":
		sort.SliceStable(items, func(i, j int) bool {
			a, b := strings.ToLower(items[i].Title), strings.ToLower(items[j].Title)
			if a != b {
				return a > b
			}
			return byNewest(i, j)
		})
	case "size_desc":
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].SizeBytes != items[j].SizeBytes {
				return items[i].SizeBytes > items[j].SizeBytes
			}
			return byNewest(i, j)
		})
	default: // newest 与未知键
		sort.SliceStable(items, byNewest)
	}
}

func (s *LibraryStore) searchHits(keywords []string) []model.AssetItem {
	key := fmt.Sprintf("%d\x00%s", s.searchRevision, strings.Join(keywords, " "))
	if items, ok := s.searchCache[key]; ok {
		return items
	}
	items := s.runSearch(keywords, key)
	if s.searchCache == nil {
		s.searchCache = make(map[string][]model.AssetItem)
	}
	s.searchCache[key] = items
	return items
}

func (s *LibraryStore) runSearch(keywords []string, cacheKey string) []model.AssetItem {
	if s.db == nil || s.CurrentLocation == nil {
		return s.memorySearch(keywords)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ds := s.newDBStore()
	hitIDs, err := ds.ftsSearchItemIDs(ctx, keywords)
	if err != nil {
		s.reportSearchError(err, cacheKey)
		return s.memorySearch(keywords)
	}
	if len(hitIDs) == 0 {
		return nil
	}
	s.ensureItemIndexes()
	out := make([]model.AssetItem, 0, len(hitIDs))
	allFoundInMem := true
	for _, id := range hitIDs {
		if idx := s.findItemIndex(id); idx >= 0 {
			out = append(out, s.baseItems[idx])
		} else {
			allFoundInMem = false
			break
		}
	}
	if allFoundInMem {
		return out
	}
	items, err := ds.ftsSearchItems(ctx, keywords, *s.CurrentLocation)
	if err != nil {
		s.reportSearchError(err, cacheKey)
		return s.memorySearch(keywords)
	}
	if factsErr := ds.attachExternalFacts(ctx, items); factsErr != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("读取外部条目标识失败：%v（本次搜索结果可能按单条展示）", factsErr))
	}
	for i := range items {
		s.decorateLoadedItem(&items[i])
	}
	return items
}

func (s *LibraryStore) memorySearch(keywords []string) []model.AssetItem {
	query := strings.Join(keywords, " ")
	out := make([]model.AssetItem, 0, len(s.baseItems))
	for _, item := range s.baseItems {
		if MatchesQuery(item, query) {
			out = append(out, cloneItem(item))
		}
	}
	return out
}

func (s *LibraryStore) reportSearchError(err error, cacheKey string) {
	marker := "error\x00" + cacheKey
	if s.searchCache == nil {
		s.searchCache = make(map[string][]model.AssetItem)
	}
	if _, reported := s.searchCache[marker]; reported {
		return
	}
	s.searchCache[marker] = []model.AssetItem{}
	s.notifyMain(model.NoticeError, fmt.Sprintf("全文索引检索失败：%v（本次退回逐条匹配，结果可能更慢）", err))
}

func (s *LibraryStore) AllTagsWithCounts() []model.TagCount { return TagCounts(s.baseItems) }
func (s *LibraryStore) TotalCount() int                     { return len(s.baseItems) }
func (s *LibraryStore) UntaggedCount() int                  { return CountUntagged(s.baseItems) }
func (s *LibraryStore) CountForKind(kind model.AssetKind) int {
	return CountKind(s.baseItems, kind)
}

func TagCounts(items []model.AssetItem) []model.TagCount {
	counts := make(map[string]int)
	for _, item := range items {
		for _, tag := range item.Tags {
			counts[tag]++
		}
	}
	out := make([]model.TagCount, 0, len(counts))
	for tag, cnt := range counts {
		out = append(out, model.TagCount{Tag: tag, Count: cnt})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return strings.ToLower(out[i].Tag) < strings.ToLower(out[j].Tag)
	})
	return out
}

func CountUntagged(items []model.AssetItem) int {
	cnt := 0
	for _, item := range items {
		if item.IsUntagged() {
			cnt++
		}
	}
	return cnt
}

func CountKind(items []model.AssetItem, kind model.AssetKind) int {
	cnt := 0
	for _, item := range items {
		if item.Kind == kind {
			cnt++
		}
	}
	return cnt
}

// MatchesQuery 执行多关键词 AND 检索。
func MatchesQuery(item model.AssetItem, query string) bool {
	tokens := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	if len(tokens) == 0 {
		return true
	}
	searchable := strings.ToLower(strings.Join([]string{
		item.Title, item.Note, strings.Join(item.Tags, " "), item.SourceURL, item.OCR.ExtractedText(),
	}, "\n"))
	for _, tok := range tokens {
		if !strings.Contains(searchable, tok) {
			return false
		}
	}
	return true
}

func (s *LibraryStore) matchesSidebarFilter(item model.AssetItem, filter model.SidebarFilter) bool {
	switch filter.Kind {
	case model.FilterAll:
		return true
	case model.FilterUntagged:
		return item.IsUntagged()
	case model.FilterByKind:
		return !model.IsCollectionItem(item) && item.Kind == filter.AssetKind
	case model.FilterByTag:
		return slices.Contains(item.Tags, filter.Tag)
	case model.FilterMaterials:
		return item.Space != model.ItemSpaceCollection && (s.hubMode || !model.IsCollectionItem(item))
	case model.FilterCollections:
		inColl := item.Space == model.ItemSpaceCollection || (!s.hubMode && model.IsCollectionItem(item))
		if !inColl {
			return false
		}
		platform := strings.TrimSpace(filter.Platform)
		return platform == "" || model.PlatformForItem(item) == platform
	case model.FilterAssets:
		return item.Space != model.ItemSpaceCollection && item.AssetTier == model.AssetTierAsset
	case model.FilterSources:
		return item.Space != model.ItemSpaceCollection && item.AssetTier == model.AssetTierSource
	case model.FilterByMount:
		return filter.MountUID != "" && strings.EqualFold(item.MountUID, filter.MountUID)
	default:
		return true
	}
}

// SelectDirectory 校验并绑定指定本地文件夹。
func (s *LibraryStore) SelectDirectory(rawPath string, allowNonEmptyDirectly bool) bool {
	res := libfs.ValidateDirectory(rawPath)
	s.OnboardingErrorMessage = ""
	switch res.Kind {
	case libfs.DirectoryExistingLibrary:
		return s.mountLocation(res.Location)
	case libfs.DirectoryEmpty:
		if err := libfs.PrepareLibraryStructure(res.Location); err != nil {
			s.OnboardingErrorMessage = fmt.Sprintf("创建目录结构失败：%v", err)
			return false
		}
		return s.mountLocation(res.Location)
	case libfs.DirectoryNonEmptyNonLibrary:
		if allowNonEmptyDirectly {
			if err := libfs.PrepareLibraryStructure(res.Location); err != nil {
				s.OnboardingErrorMessage = fmt.Sprintf("初始化库目录失败：%v", err)
				return false
			}
			return s.mountLocation(res.Location)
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

func (s *LibraryStore) mountLocation(loc libfs.LibraryLocation) bool {
	s.clearDeleteUndoState()
	s.IsLibraryDisconnected, s.DisconnectedPathText = false, ""
	s.PendingNonEmptyConfirmPath, s.PendingNonEmptyItemCount, s.OnboardingErrorMessage = "", 0, ""
	s.CorruptState = DatabaseCorruptState{}
	s.closeDatabaseQuietly()

	cp := loc
	s.CurrentLocation, s.IsLibraryReadOnly, s.ShowOnboardingWindow = &cp, false, false

	filtered := append([]libfs.LibraryLocation{loc}, slices.DeleteFunc(slices.Clone(s.RecentLocations), func(e libfs.LibraryLocation) bool {
		return e.RootPath == loc.RootPath
	})...)
	if len(filtered) > 5 {
		filtered = filtered[:5]
	}
	s.RecentLocations = filtered

	if err := s.openDatabase(); err != nil {
		s.handleDatabaseOpenFailure(loc, err)
		return false
	}
	s.baseItems = nil
	if items, err := s.loadItems(); err != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("读取库内条目失败：%v", err))
	} else {
		s.baseItems = items
		s.maintainOnWritableOpen()
	}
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
	dbPath := loc.DatabasePath()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	_, statErr := os.Stat(dbPath)
	isNew := statErr != nil && os.IsNotExist(statErr)
	if !isNew {
		if err := schema.PreflightExistingSQLiteHeader(dbPath); err != nil {
			s.db = nil
			return err
		}
	}
	db, err := sqlite.Open(ctx, dbPath, sqlite.OpenOptions{BusyTimeout: 5 * time.Second})
	if err != nil {
		s.db = nil
		return fmt.Errorf("打开 SQLite 数据库失败: %w", err)
	}
	closeErr := func(e error) error { db.Close(); s.db = nil; return e }
	s.db = db

	if !isNew {
		if ok, msg := schema.QuickCheck(ctx, db); !ok {
			return closeErr(schema.NewCorruptError(msg))
		}
		if _, _, err := libfs.BackupDatabaseOnOpen(loc, s.nowFn()); err != nil {
			s.notifyMain(model.NoticeError, fmt.Sprintf("今日备份未完成：%v", err))
		} else if err := libfs.PruneBackups(loc); err != nil {
			s.notifyMain(model.NoticeError, fmt.Sprintf("清理旧备份未完成：%v", err))
		}
	}
	if err := schema.ApplyConnectionPragmas(ctx, db); err != nil {
		return closeErr(err)
	}
	if err := schema.MigrateDatabase(ctx, db, s.prepareMigrateOptions(loc)); err != nil {
		return closeErr(err)
	}
	s.reconcileLibraryUIDOnOpen(ctx, db, loc, false)
	if err := libfs.CleanTmpDir(loc); err != nil {
		return closeErr(err)
	}
	s.ResetInterruptedOCR()
	s.ResetInterruptedThumb()
	_, _ = s.RepairMissingThumbs() // 019：幽灵 ready（旧库导入未搬 thumbs 文件）自愈回退 pending
	if err := s.ResetInterruptedAISummary(); err != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("%v（AI 标题摘要队列可能停滞）", err))
	}
	return nil
}

func (s *LibraryStore) prepareMigrateOptions(loc libfs.LibraryLocation) schema.MigrateOptions {
	if _, err := os.Stat(loc.LibraryIDPath()); err == nil {
		return schema.MigrateOptions{}
	}
	return schema.MigrateOptions{LibraryUID: identity.NewULID(s.nowFn())}
}

func (s *LibraryStore) reconcileLibraryUIDOnOpen(ctx context.Context, db *sqlite.DB, loc libfs.LibraryLocation, readOnly bool) {
	metaUID, err := schema.ReadLibraryUID(ctx, db)
	if err != nil {
		s.libraryUID = ""
		s.notifyMain(model.NoticeError, err.Error())
		return
	}
	s.libraryUID = metaUID
	if metaUID == "" {
		return
	}
	data, readErr := os.ReadFile(loc.LibraryIDPath())
	if readErr == nil {
		if fileUID, ok := identity.ParseULID(strings.TrimSpace(string(data))); !ok || fileUID != metaUID {
			s.notifyMain(model.NoticeError, fmt.Sprintf("检测到库身份标识副本与数据库不一致（以数据库 %s 为准，%s 未覆写）", metaUID, libfs.LibraryIDFileName))
		}
		return
	}
	if !os.IsNotExist(readErr) {
		s.notifyMain(model.NoticeError, fmt.Sprintf("读取库身份标识副本失败（以数据库为准）：%v", readErr))
		return
	}
	if !readOnly {
		if err := writeLibraryIDAtomically(loc, metaUID); err != nil {
			s.notifyMain(model.NoticeError, fmt.Sprintf("写入库身份标识副本失败：%v", err))
		}
	}
}

func writeLibraryIDAtomically(loc libfs.LibraryLocation, libraryUID string) error {
	metaDir := loc.MetaDirPath()
	tmpFile, err := os.CreateTemp(metaDir, "library-id-*.tmp")
	if err != nil {
		return err
	}
	tmpPath, cleanup := tmpFile.Name(), true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmpFile.WriteString(libraryUID + "\n"); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Chmod(0o644); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, loc.LibraryIDPath()); err != nil {
		return err
	}
	cleanup = false
	libfs.SyncDirBestEffort(metaDir)
	return nil
}

func (s *LibraryStore) handleDatabaseOpenFailure(loc libfs.LibraryLocation, err error) {
	s.CorruptState = DatabaseCorruptState{
		IsActive: true, ErrorText: err.Error(), LatestBackupPath: libfs.LatestBackup(loc),
	}
	s.baseItems = nil
	s.resetEmbeddingState()
	s.invalidateSearchCache()
	s.notifyMain(model.NoticeClear, "")
	s.ShowOnboardingWindow = true
}

// RestoreFromLatestBackup 从最近备份恢复主库，随后重新挂载校验。
func (s *LibraryStore) RestoreFromLatestBackup() bool {
	if s.CurrentLocation == nil {
		return false
	}
	loc := *s.CurrentLocation
	dbPath := loc.DatabasePath()
	if s.hubMode {
		dbPath = loc.HubDatabasePath()
	}
	s.closeDatabaseQuietly()
	if err := libfs.RestoreDatabaseFileFromBackup(loc, dbPath, s.nowFn(), schema.VerifyAndCheckpointStagedDB); err != nil {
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
	s.baseItems = nil
	if items, err := s.loadItems(); err != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("恢复后读取条目失败：%v", err))
	} else {
		s.baseItems = items
		s.maintainOnWritableOpen()
	}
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
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := s.ensureSystemMounts(ctx, loc); err != nil {
		return fail(err)
	}
	if err := s.reloadMountsFromDB(ctx); err != nil {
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

// OpenInReadOnlyProtection 以只读保护模式尽力打开损坏库。
func (s *LibraryStore) OpenInReadOnlyProtection() bool {
	if s.CurrentLocation == nil {
		return false
	}
	s.rotateIngestRuntime()
	loc := *s.CurrentLocation
	s.invalidateSearchCache()
	s.invalidateAISummaryGeneration()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	dbPath := loc.DatabasePath()
	if s.hubMode {
		dbPath = loc.HubDatabasePath()
	}
	db, err := sqlite.Open(ctx, dbPath, sqlite.OpenOptions{ReadOnly: true, BusyTimeout: 5 * time.Second})
	if err == nil {
		if ok, chkMsg := schema.QuickCheck(ctx, db); ok {
			s.db, s.IsLibraryReadOnly, s.IsLibraryDisconnected, s.DisconnectedPathText = db, true, false, ""
			s.CorruptState = DatabaseCorruptState{}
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

func (s *LibraryStore) loadItems() ([]model.AssetItem, error) {
	if s.db == nil {
		return nil, fmt.Errorf("数据库连接未建立")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ds := s.newDBStore()
	items, err := ds.loadAllItems(ctx, *s.CurrentLocation)
	if err != nil {
		return nil, err
	}
	if err := ds.attachExternalFacts(ctx, items); err != nil {
		return nil, err
	}
	s.invalidateSearchCache()
	for i := range items {
		s.decorateLoadedItem(&items[i])
	}
	// 018 M5：开库载入向量行表并发布只读快照（无表安全跳过）。
	s.loadEmbeddingRows()
	return items, nil
}

func (s *LibraryStore) notifyChannel(fromNotch bool, kind model.NoticeKind, msg string) {
	if fromNotch {
		s.notifyNotch(kind, msg)
	} else {
		s.notifyMain(kind, msg)
	}
}

// IngestFiles 同步兼容入口：按顺序执行三段式收容。
func (s *LibraryStore) IngestFiles(paths []string, fromNotch bool) []model.AssetItem {
	if !s.ensureLibraryReady(fromNotch) {
		return nil
	}
	_, jobs, err := s.BeginFileIngest(paths, fromNotch)
	if err != nil {
		s.reportStoreError(err, fromNotch)
		return nil
	}
	var created []model.AssetItem
	skipped := 0
	for _, job := range jobs {
		item, ok, jErr := s.runIngestJobSync(job)
		if jErr != nil {
			s.reportStoreError(jErr, fromNotch)
		} else if ok {
			created = append(created, item)
		} else {
			skipped++
		}
	}
	if len(created) == 0 {
		s.notifyChannel(fromNotch, model.NoticeInfoIfEmpty, "未发现有效文件（已跳过文件夹、失效路径或 0 字节空文件），未创建空卡片")
		return nil
	}
	msg := fmt.Sprintf("已收容：%s", created[0].Title)
	if len(created) > 1 {
		msg = fmt.Sprintf("已批量收容 %d 项素材", len(created))
	}
	if skipped > 0 {
		msg = fmt.Sprintf("已收容 %d 项，自动跳过 %d 个无效项", len(created), skipped)
	}
	if fromNotch {
		s.notifyNotch(model.NoticeClear, "")
	} else {
		s.notifyMain(model.NoticeInfo, msg)
	}
	return created
}

func (s *LibraryStore) runIngestJobSync(job *ingest.IngestJob) (model.AssetItem, bool, error) {
	prepared, err := ingest.RunIngestJob(job)
	if err != nil {
		return model.AssetItem{}, false, err
	}
	if prepared == nil {
		return model.AssetItem{}, false, errors.New("收容准备结果为空")
	}
	if prepared.Skipped {
		_ = ingest.DiscardPreparedIngest(prepared)
		return model.AssetItem{}, false, nil
	}
	item, outcome, err := s.CommitIngest(context.Background(), prepared)
	if err != nil || outcome != ingest.CommitInserted {
		_ = ingest.DiscardPreparedIngest(prepared)
		return model.AssetItem{}, false, err
	}
	return item, true, nil
}

func (s *LibraryStore) insertItemRecord(rec ingest.ItemRecord) (model.AssetItem, error) {
	ctx, cancel := context.WithTimeout(context.Background(), ingestCommitTimeout)
	defer cancel()
	return s.insertItemRecordContext(ctx, rec)
}

func (s *LibraryStore) insertItemRecordContext(ctx context.Context, rec ingest.ItemRecord) (model.AssetItem, error) {
	if s.db == nil {
		return model.AssetItem{}, fmt.Errorf("数据库连接未建立，无法入库")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if rec.Item.ExternalSource == "" {
		rec.Item.MediaIndex = -1
	}
	saved, err := (&dbStore{db: s.db}).insertItem(ctx, rec)
	if err != nil {
		return model.AssetItem{}, err
	}
	s.bumpItemRevision(saved.ID)
	s.baseItems = append([]model.AssetItem{saved}, s.baseItems...)
	s.invalidateSearchCache()
	if model.IsCollectionItem(saved) {
		s.EnqueueNewCollectionAISummary([]string{saved.ID})
	}
	return saved, nil
}

func (s *LibraryStore) buildFileItemForDB(path, base, ext string, kind model.AssetKind, title string, info os.FileInfo) (model.AssetItem, error) {
	return ingest.BuildFileItemForKind(path, ext, kind, title, info.Size(), s.nowFn()), nil
}

func (s *LibraryStore) decorateLoadedItem(item *model.AssetItem) {
	if item.AspectRatio <= 0 {
		item.AspectRatio = 1.24
	}
	if item.OCR.Kind == "" {
		item.OCR.Kind = model.OCRStatusNotApplicable
	}
	if item.Kind != model.AssetKindLink {
		return
	}
	if strings.TrimSpace(item.ExternalPosterURL) == "" {
		item.ThumbStatus, item.ThumbPath = model.OCRStatusNotApplicable, ""
		return
	}
	item.ThumbPath = thumbDisplayPath(s.CurrentLocation, *item, item.ThumbStatus)
}

// IngestTextOrURL 收容纯文本、Prompt 或 http/https 网页链接。
func (s *LibraryStore) IngestTextOrURL(rawText string, fromNotch bool) *model.AssetItem {
	if !s.ensureLibraryReady(fromNotch) {
		return nil
	}
	trimmed := strings.TrimSpace(rawText)
	if trimmed == "" {
		s.notifyChannel(fromNotch, model.NoticeInfo, "输入内容为空，未创建空白卡片")
		return nil
	}
	if s.IsLibraryReadOnly {
		s.reportStoreError(fmt.Errorf("当前库处于只读保护模式，无法收容新内容（可先从备份恢复或重新选择库）"), fromNotch)
		return nil
	}
	now := s.nowFn()
	var rec ingest.ItemRecord
	if parsed, ok := model.ParseHTTPURL(trimmed); ok {
		host := firstNonEmpty(parsed.Host, "网页链接")
		title := host
		if tail := filepath.Base(parsed.Path); tail != "" && tail != "/" && tail != "." {
			title = host + " · " + tail
		}
		item := model.AssetItem{
			Title: model.TruncateRunes(title, 48), Kind: model.AssetKindLink, Note: trimmed, SourceURL: parsed.String(),
			OCR: model.OCRStatus{Kind: model.OCRStatusNotApplicable}, AspectRatio: 1.38, CreatedAt: now, UpdatedAt: now,
		}
		rec = ingest.ItemRecordFor(item, "", "", item.Title, "", nil, "", parsed.String(), "")
	} else {
		firstLine := trimmed
		if idx := strings.IndexAny(trimmed, "\r\n"); idx >= 0 {
			firstLine = strings.TrimSpace(trimmed[:idx])
		}
		item := model.AssetItem{
			Title: model.TruncateRunes(firstLine, 28), Kind: model.AssetKindNote, Note: trimmed,
			OCR: model.OCRStatus{Kind: model.OCRStatusNotApplicable}, AspectRatio: 1.18,
			BodyRuneCount: utf8.RuneCountInString(trimmed), BodyBytes: len(trimmed), CreatedAt: now, UpdatedAt: now,
		}
		rec = ingest.ItemRecordFor(item, "", "", item.Title, "", nil, "", "", trimmed)
	}
	if s.hubMode {
		rec.Item.Space = model.ItemSpaceCollection
	}
	saved, err := s.insertItemRecord(rec)
	if err != nil {
		s.reportStoreError(err, fromNotch)
		return nil
	}
	if fromNotch {
		s.notifyNotch(model.NoticeClear, "")
	} else {
		s.notifyMain(model.NoticeInfo, "已收容："+saved.Title)
	}
	return &saved
}

func (s *LibraryStore) IngestClipboardContent(text string, filePaths []string, fromNotch bool) *model.AssetItem {
	return s.IngestClipboard(ClipboardPayload{Text: text, FilePaths: filePaths}, fromNotch)
}

func (s *LibraryStore) ensureLibraryReady(fromNotch bool) bool {
	if !s.HasActiveLibrary() {
		s.ShowOnboardingWindow = true
		msg := "请先选定一个文件夹作为资产库，再开始收集内容"
		if fromNotch {
			s.notifyNotch(model.NoticeOnboardingRequired, msg)
		} else {
			s.OnboardingErrorMessage = msg
		}
		return false
	}
	if s.IsLibraryDisconnected {
		s.notifyChannel(fromNotch, model.NoticeInfo, "当前资产库路径已失联，请先重新定位目录或切换库")
		return false
	}
	return true
}

func (s *LibraryStore) reportStoreError(err error, fromNotch bool) {
	s.notifyChannel(fromNotch, model.NoticeError, fmt.Sprintf("写入数据库失败：%v（本地数据未保存成功）", err))
}

func (s *LibraryStore) UpdateTitle(id, title string) {
	if trimmed := strings.TrimSpace(title); trimmed != "" {
		s.mutateItem(id, func(item *model.AssetItem) {
			item.Title = trimmed
			if model.IsCollectionItem(*item) || model.IsXPostItem(*item) {
				item.TitleLocked = true
			}
		})
	}
}

func (s *LibraryStore) UpdateNote(id, note string) {
	s.mutateItem(id, func(item *model.AssetItem) {
		if model.IsXPostItem(*item) && strings.TrimSpace(item.ExternalPostText) == "" && strings.TrimSpace(item.Note) != "" {
			legacy := model.ParseExternalPost(*item)
			item.ExternalPostText = firstNonEmpty(item.ExternalPostText, legacy.Text)
			item.ExternalAuthorName = firstNonEmpty(item.ExternalAuthorName, legacy.AuthorName)
			item.ExternalAuthorHandle = firstNonEmpty(item.ExternalAuthorHandle, legacy.AuthorHandle)
			item.ExternalQuotedAuthor = firstNonEmpty(item.ExternalQuotedAuthor, legacy.QuotedAuthor)
			item.ExternalQuotedText = firstNonEmpty(item.ExternalQuotedText, legacy.QuotedText)
			item.ExternalQuotedURL = firstNonEmpty(item.ExternalQuotedURL, legacy.QuotedURL)
		}
		item.Note = note
		if item.Kind == model.AssetKindNote && !model.IsXPostItem(*item) {
			item.BodyRuneCount, item.BodyBytes = utf8.RuneCountInString(note), len(note)
		}
	})
}

func (s *LibraryStore) UpdateSourceURL(id, rawURL string) {
	trimmed := strings.TrimSpace(rawURL)
	s.mutateItem(id, func(item *model.AssetItem) { item.SourceURL = trimmed })
	if current, ok := s.itemByID(id); ok && strings.TrimSpace(current.SourceURL) == trimmed {
		s.bumpItemRevision(id)
	}
}

func (s *LibraryStore) itemByID(id string) (model.AssetItem, bool) {
	if idx := s.findItemIndex(id); idx >= 0 {
		return s.baseItems[idx], true
	}
	return model.AssetItem{}, false
}

func (s *LibraryStore) AddTag(id, rawTag string) {
	if clean := strings.TrimSpace(strings.TrimPrefix(rawTag, "#")); clean != "" {
		s.mutateItem(id, func(item *model.AssetItem) {
			if !hasTagFold(item.Tags, clean) {
				item.Tags = append(item.Tags, clean)
			}
		})
	}
}

func (s *LibraryStore) RemoveTag(id, tag string) {
	s.mutateItem(id, func(item *model.AssetItem) {
		item.Tags = slices.DeleteFunc(item.Tags, func(v string) bool { return v == tag })
	})
}

func (s *LibraryStore) AddTagToGroup(itemID, tag string) {
	for _, id := range s.GroupMemberIDs(itemID) {
		s.AddTag(id, tag)
	}
}

func (s *LibraryStore) RemoveTagFromGroup(itemID, tag string) {
	for _, id := range s.GroupMemberIDs(itemID) {
		s.RemoveTag(id, tag)
	}
}

func (s *LibraryStore) UpdateGroupNote(itemID, note string) {
	for _, id := range s.GroupMemberIDs(itemID) {
		s.UpdateNote(id, note)
	}
}

func (s *LibraryStore) UpdateGroupTitle(itemID, title string) {
	for _, id := range s.GroupMemberIDs(itemID) {
		s.UpdateTitle(id, title)
	}
}

func (s *LibraryStore) SetItemOCR(id string, ocr model.OCRStatus) error {
	if s.IsLibraryReadOnly {
		s.notifyMain(model.NoticeError, "当前库处于只读保护模式，OCR 状态写入已被拦截")
		return fmt.Errorf("当前库处于只读保护模式，无法写入 OCR 状态")
	}
	idx := s.findItemIndex(id)
	if idx < 0 {
		return fmt.Errorf("找不到条目: %s", id)
	}
	if s.db == nil {
		return fmt.Errorf("数据库连接未建立，OCR 状态未持久化")
	}
	candidate := cloneItem(s.baseItems[idx])
	candidate.OCR, candidate.UpdatedAt = ocr, s.nowFn()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := (&dbStore{db: s.db}).setItemOCR(ctx, candidate); err != nil {
		s.reportStoreError(err, false)
		return err
	}
	s.baseItems[idx] = candidate
	s.invalidateSearchCache()
	return nil
}

// RelinkMissingFile 为原文件缺失条目重新关联本地文件，并持久化新路径与 stat/尺寸基线。
func (s *LibraryStore) RelinkMissingFile(id, newPath string) bool {
	if s.IsLibraryReadOnly {
		s.notifyMain(model.NoticeError, "当前库处于只读保护模式，无法重连文件")
		return false
	}
	if s.IsLibraryDisconnected || s.db == nil {
		s.notifyMain(model.NoticeError, "当前库路径已失联，无法重连文件；插回磁盘并点击「重新检测」后再试")
		return false
	}
	existing, found := s.ItemByID(id)
	if !found {
		s.notifyMain(model.NoticeError, "找不到要重连的条目")
		return false
	}
	dbID := itemDBID(existing)
	if dbID <= 0 {
		s.notifyMain(model.NoticeError, "条目尚未落库，无法重连文件")
		return false
	}
	info, err := os.Stat(newPath)
	if err != nil || info.IsDir() {
		s.notifyMain(model.NoticeError, "所选文件不存在或是一个文件夹，无法重连")
		return false
	}
	aspect, width, height := ingest.ReadImageDimensions(newPath)
	relPath := existing.RelativePath
	if root, ok := s.MountRootForItem(existing); ok {
		relPath = firstNonEmpty(libfs.RelPathFromRoot(libfs.NewLibraryLocation(root), newPath), relPath)
	} else if s.CurrentLocation != nil {
		relPath = firstNonEmpty(libfs.RelPathFromRoot(*s.CurrentLocation, newPath), relPath)
	}
	var inode int64
	if _, ino, inoErr := libfs.StatDirIdentity(newPath); inoErr == nil && ino != 0 {
		inode = int64(ino)
	}
	now := s.nowFn()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, dbErr := s.db.Execute(ctx,
		`UPDATE items SET rel_path = ?, size = ?, mtime = ?, inode = ?, missing = 0, pixel_w = ?, pixel_h = ?, updated_at = ? WHERE id = ?`,
		schema.NullableString(relPath), info.Size(), info.ModTime().UnixMilli(), inode, width, height, now.UnixMilli(), dbID,
	); dbErr != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("持久化重连文件失败：%v", dbErr))
		return false
	}
	if idx := s.findItemIndex(id); idx >= 0 {
		item := &s.baseItems[idx]
		item.RelativePath, item.LocalFilePath, item.FileHealth, item.SizeBytes, item.UpdatedAt = relPath, newPath, model.FileHealth{}, info.Size(), now
		if aspect > 0 {
			item.AspectRatio = aspect
		}
		if width > 0 && height > 0 {
			item.PixelWidth, item.PixelHeight = width, height
		}
	}
	s.bumpItemRevision(id)
	s.invalidateSearchCache()
	s.notifyMain(model.NoticeInfo, "已重新关联原文件："+filepath.Base(newPath))
	return true
}

func (s *LibraryStore) checkDeletePreconditions() bool {
	if s.IsLibraryReadOnly {
		s.notifyMain(model.NoticeErrorClearingUndo, "当前库处于只读保护模式，删除操作已被拦截（可先从备份恢复或重新选择库）")
		return false
	}
	if s.IsLibraryDisconnected || s.db == nil {
		s.notifyMain(model.NoticeErrorClearingUndo, "当前库路径已失联，删除未执行；插回磁盘并点击「重新检测」后再试")
		return false
	}
	return true
}

func (s *LibraryStore) DeleteItem(id string) DeleteOutcome {
	idx := s.findItemIndex(id)
	if idx < 0 || !s.checkDeletePreconditions() {
		return DeleteFailed
	}
	item := s.baseItems[idx]
	if err := s.checkItemDeletable(item); err != nil {
		s.notifyMain(model.NoticeErrorClearingUndo, err.Error())
		return DeleteFailed
	}
	if s.requiresInPlaceDeleteConfirm(item) {
		s.PendingInPlaceDelete = &PendingInPlaceDelete{ItemID: item.ID, Title: item.Title, RelPath: item.RelativePath}
		s.notifyMain(model.NoticeInfoClearingUndo, fmt.Sprintf("「%s」是库内原文件：确认后会把该文件移入系统废纸篓（稍后可撤回）", item.Title))
		return DeleteNeedsInPlaceConfirm
	}
	s.PendingInPlaceDelete = nil
	return s.deleteItemNow(idx, false)
}

func (s *LibraryStore) DeleteItemGroup(itemID string) DeleteOutcome {
	members := s.GroupMemberIDs(itemID)
	if len(members) == 0 {
		return DeleteFailed
	}
	if len(members) == 1 {
		return s.DeleteItem(itemID)
	}
	if !s.checkDeletePreconditions() {
		return DeleteFailed
	}
	for _, id := range members {
		if item, ok := s.itemByID(id); ok {
			if err := s.checkItemDeletable(item); err != nil {
				s.notifyMain(model.NoticeErrorClearingUndo, err.Error())
				return DeleteFailed
			}
		}
	}
	for _, id := range members {
		if item, ok := s.itemByID(id); ok && s.requiresInPlaceDeleteConfirm(item) {
			s.PendingInPlaceDelete = &PendingInPlaceDelete{ItemID: item.ID, Title: item.Title, RelPath: item.RelativePath, MemberIDs: members}
			s.notifyMain(model.NoticeInfoClearingUndo, fmt.Sprintf("这组素材含库内原文件「%s」：确认后会把整组 %d 项移入系统废纸篓（稍后可撤回）", item.Title, len(members)))
			return DeleteNeedsInPlaceConfirm
		}
	}
	s.PendingInPlaceDelete = nil
	return s.deleteGroupNow(members, false, true)
}

func (s *LibraryStore) requiresInPlaceDeleteConfirm(item model.AssetItem) bool {
	if item.RelativePath == "" {
		return false
	}
	if item.Storage == "in_place" {
		return true
	}
	if s.hubMode {
		if m, ok := s.MountForItem(item); ok && (m.Kind == model.MountKindUser || m.Kind == model.MountKindLegacyLibrary) {
			return true
		}
	}
	return false
}

func (s *LibraryStore) ConfirmPendingInPlaceDelete() DeleteOutcome {
	pending := s.PendingInPlaceDelete
	if pending == nil {
		return DeleteFailed
	}
	if s.IsLibraryDisconnected || s.db == nil {
		s.notifyMain(model.NoticeErrorClearingUndo, "当前库路径已失联，删除未执行；插回磁盘并点击「重新检测」后再试")
		return DeleteFailed
	}
	s.PendingInPlaceDelete = nil
	var outcome DeleteOutcome
	if len(pending.MemberIDs) > 1 {
		outcome = s.deleteGroupNow(pending.MemberIDs, false, !pending.fromNotch)
	} else {
		idx := s.findItemIndex(pending.ItemID)
		if idx < 0 {
			s.notifyMain(model.NoticeInfoClearingUndo, fmt.Sprintf("找不到待删除的条目「%s」，已取消", pending.Title))
			return DeleteFailed
		}
		outcome = s.deleteItemNow(idx, false, !pending.fromNotch)
	}
	if outcome == DeletePerformed && pending.fromNotch {
		s.notifyMain(model.NoticeClearUndoBinding, "")
	}
	return outcome
}

func (s *LibraryStore) CancelPendingInPlaceDelete() {
	if s.PendingInPlaceDelete != nil {
		s.PendingInPlaceDelete = nil
		s.notifyMain(model.NoticeInfoClearingUndo, "已取消删除，库内原文件未被改动")
	}
}

type deleteRequest struct {
	fromNotch, recordUndo, quiet bool
}

type deleteResult struct {
	snapshot *deletedSnapshot
	outcome  DeleteOutcome
	problem  string
}

func (s *LibraryStore) deleteItemNow(idx int, fromNotch bool, recordUndo ...bool) DeleteOutcome {
	return s.deleteItemAt(idx, deleteRequest{fromNotch: fromNotch, recordUndo: len(recordUndo) == 0 || recordUndo[0]}).outcome
}

func (s *LibraryStore) deleteItemAt(idx int, req deleteRequest) deleteResult {
	fail := func(err error, preserved bool) deleteResult {
		problem := deleteFailureText(err, preserved)
		if !req.quiet {
			s.notifyDeleteFailureText(problem, req.fromNotch)
		}
		return deleteResult{outcome: DeleteFailed, problem: problem}
	}
	if s.IsLibraryDisconnected || s.db == nil {
		return fail(fmt.Errorf("当前库路径已失联"), true)
	}
	item := s.baseItems[idx]
	if err := s.checkItemDeletable(item); err != nil {
		return fail(err, true)
	}
	nowMs := s.nowFn().UnixMilli()
	var trashPath, trashedAbsPath, mountUID, mountRoot string
	var fileMoved, fileWasMissing bool
	if m, hasMount := s.MountForItem(item); hasMount {
		mountUID, mountRoot = m.UID, m.RootPath
	}

	if item.RelativePath != "" {
		targetRoot, ok := s.MountRootForItem(item)
		if !ok {
			return fail(fmt.Errorf("库位置未知，无法定位文件"), true)
		}
		mountRoot = targetRoot
		absPath := filepath.Join(targetRoot, filepath.FromSlash(item.RelativePath))
		within, withinErr := libfs.RealPathWithin(targetRoot, absPath)
		if withinErr != nil {
			return fail(fmt.Errorf("无法确认文件真实位置，已拒绝删除: %w", withinErr), true)
		}
		if !within {
			return fail(fmt.Errorf("文件真实路径在库外（可能是符号链接），已拒绝删除: %s", absPath), true)
		}
		if _, statErr := os.Stat(absPath); statErr == nil {
			path, trashErr := s.trash.MoveToTrash(absPath)
			if trashErr != nil {
				if _, stillErr := os.Stat(absPath); stillErr == nil {
					return fail(fmt.Errorf("移入系统废纸篓失败: %w", trashErr), true)
				} else if os.IsNotExist(stillErr) {
					return fail(fmt.Errorf("移入系统废纸篓结果不明（系统报错: %v），原路径文件已消失，已中止删除且未做软删除，请到废纸篓确认文件位置", trashErr), false)
				} else {
					return fail(fmt.Errorf("移入系统废纸篓失败，且无法确认原文件状态: %v（检查错误: %v）", trashErr, stillErr), false)
				}
			}
			fileMoved = true
			if path == "" {
				s.notifyMain(model.NoticeInfo, "文件已移入废纸篓，但系统未返回废纸篓路径，撤回将只能恢复条目信息")
			} else {
				trashPath, trashedAbsPath = path, absPath
			}
		} else if os.IsNotExist(statErr) {
			fileWasMissing = true
		} else {
			return fail(fmt.Errorf("检查待删除文件失败: %w", statErr), true)
		}
	}

	if s.db != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := (&dbStore{db: s.db}).softDeleteItem(ctx, item.ID, trashPath, nowMs); err != nil {
			if trashPath != "" && trashedAbsPath != "" {
				if putErr := s.trash.PutBack(trashPath, trashedAbsPath); putErr != nil {
					return fail(fmt.Errorf("写入数据库失败: %w；文件回滚也失败: %v（文件仍在废纸篓: %s）", err, putErr, trashPath), false)
				}
				return fail(err, true)
			}
			if fileMoved {
				return fail(fmt.Errorf("写入数据库失败: %w；文件已移入废纸篓但系统未返回路径，当前位置不明", err), false)
			}
			if fileWasMissing {
				return fail(fmt.Errorf("写入数据库失败: %w（文件删除前就已缺失）", err), false)
			}
			return fail(err, true)
		}
	}

	libraryRoot := ""
	if s.CurrentLocation != nil {
		libraryRoot = s.CurrentLocation.RootPath
	}
	snap := &deletedSnapshot{
		item: item, index: idx, relPath: item.RelativePath, trashPath: trashPath,
		libraryRoot: libraryRoot, mountUID: mountUID, mountRoot: mountRoot,
	}
	s.baseItems = slices.Delete(s.baseItems, idx, idx+1)
	if req.recordUndo {
		s.pushUndoEntry(snap)
	}
	s.invalidateSearchCache()
	if s.PendingInPlaceDelete != nil && s.PendingInPlaceDelete.ItemID == item.ID {
		s.PendingInPlaceDelete = nil
	}
	if !req.quiet {
		msg := fmt.Sprintf("已移除「%s」", item.Title)
		if trashPath != "" {
			msg = fmt.Sprintf("已移除「%s」，文件已进系统废纸篓", item.Title)
		} else if fileMoved {
			msg = fmt.Sprintf("已移除「%s」；文件已移入废纸篓但系统未返回路径，撤回只能恢复条目信息", item.Title)
		}
		if req.fromNotch {
			s.notifyNotch(model.NoticeInfo, msg)
		} else {
			s.notifyMain(model.NoticeDeleteSucceeded, msg)
		}
	}
	return deleteResult{snapshot: snap, outcome: DeletePerformed}
}

func (s *LibraryStore) deleteGroupNow(memberIDs []string, fromNotch, recordUndo bool) DeleteOutcome {
	order := dedupNonEmpty(memberIDs)
	snaps := make([]*deletedSnapshot, 0, len(order))
	var problems []string
	for _, id := range order {
		idx := s.findItemIndex(id)
		if idx < 0 {
			problems = append(problems, fmt.Sprintf("删除未完成：找不到条目「%s」", id))
			continue
		}
		res := s.deleteItemAt(idx, deleteRequest{fromNotch: fromNotch, quiet: true})
		if res.outcome != DeletePerformed {
			problems = append(problems, firstNonEmpty(res.problem, "删除未完成：原因不明"))
			continue
		}
		if res.snapshot != nil {
			snaps = append(snaps, res.snapshot)
		}
	}
	if len(snaps) == 0 {
		s.notifyDeleteFailureText(strings.Join(problems, "；"), fromNotch)
		return DeleteFailed
	}
	if recordUndo {
		s.pushUndoEntry(snaps...)
	}
	msg := fmt.Sprintf("已移除 %d 项，可一次撤回", len(snaps))
	if len(problems) > 0 {
		msg = fmt.Sprintf("已移除 %d 项，%d 项未删除（%s）；已删项仍可撤回", len(snaps), len(problems), strings.Join(problems, "；"))
	}
	if fromNotch {
		s.notifyNotch(model.NoticeInfo, msg)
	} else {
		s.notifyMain(model.NoticeDeleteSucceeded, msg)
	}
	return DeletePerformed
}

func deleteFailureText(err error, preserved bool) string {
	if preserved {
		return fmt.Sprintf("删除未完成：%v（文件与条目均已保留）", err)
	}
	return fmt.Sprintf("删除未完成：%v", err)
}

func (s *LibraryStore) notifyDeleteFailureText(text string, fromNotch bool) {
	if fromNotch {
		s.notifyNotch(model.NoticeInfo, text)
	} else {
		s.notifyMain(model.NoticeErrorClearingUndo, text)
	}
}

// UndoLastDelete 原样撤回最近一次删除批次。
func (s *LibraryStore) UndoLastDelete() *model.AssetItem {
	entry := s.lastUndoEntry()
	if entry == nil || len(entry.items) == 0 {
		return nil
	}
	batch := entry.items
	if s.IsLibraryReadOnly {
		s.notifyMain(model.NoticeErrorClearingUndo, "当前库处于只读保护模式，撤回操作已被拦截（可先从备份恢复或重新选择库）")
		return nil
	}
	if s.IsLibraryDisconnected {
		s.notifyMain(model.NoticeUndoFailed, "撤回未完成：当前库路径已失联，请插回磁盘并重新检测后再试")
		return nil
	}
	if s.CurrentLocation == nil || s.db == nil {
		s.notifyMain(model.NoticeUndoFailed, "撤回未完成：当前库位置或数据库不可用，请重新打开资产库后重试")
		return nil
	}

	var primary *model.AssetItem
	var failures []string
	failed := make(map[*deletedSnapshot]bool, len(batch))
	for i := len(batch) - 1; i >= 0; i-- {
		snap := batch[i]
		if restored, problem := s.restoreDeletedSnapshot(snap); problem != "" {
			failed[snap] = true
			failures = append(failures, problem)
		} else {
			primary = restored
		}
	}
	remaining := make([]*deletedSnapshot, 0, len(failed))
	for _, snap := range batch {
		if failed[snap] {
			remaining = append(remaining, snap)
		}
	}
	switch {
	case len(remaining) == 0:
		s.deleteUndoStack = s.deleteUndoStack[:len(s.deleteUndoStack)-1]
	case len(remaining) < len(batch):
		s.deleteUndoStack[len(s.deleteUndoStack)-1] = deleteUndoEntry{items: remaining}
	}
	if len(failures) > 0 {
		if len(batch) == 1 {
			s.notifyMain(model.NoticeUndoFailed, "撤回未完成："+failures[0])
			return nil
		}
		s.notifyMain(model.NoticeUndoFailed, fmt.Sprintf("撤回未完成：已恢复 %d 项、%d 项未恢复（%s），未恢复项仍可再撤回", len(batch)-len(failures), len(failures), failures[0]))
		return primary
	}
	if len(batch) == 1 && primary != nil {
		s.notifyMain(model.NoticeUndoDone, fmt.Sprintf("已恢复「%s」", primary.Title))
	} else {
		s.notifyMain(model.NoticeUndoDone, fmt.Sprintf("已恢复 %d 项", len(batch)))
	}
	return primary
}

func (s *LibraryStore) resolveUndoMount(snap *deletedSnapshot) (model.Mount, bool) {
	if snap.mountUID != "" {
		return s.MountByUID(snap.mountUID)
	}
	return s.MountForItem(snap.item)
}

func (s *LibraryStore) restoreDeletedSnapshot(snap *deletedSnapshot) (*model.AssetItem, string) {
	if snap.libraryRoot != s.CurrentLocation.RootPath {
		return nil, "删除记录不属于当前资产库，已中止文件恢复"
	}
	restored := cloneItem(snap.item)
	restoredAtMs := s.nowFn().UnixMilli()

	// 0. 即使没有磁盘文件（如无 trashPath 的笔记/链接），也须确认归属挂载未被移除
	if snap.mountUID != "" || (s.hubMode && (snap.item.MountID > 0 || snap.item.MountUID != "")) {
		if m, ok := s.resolveUndoMount(snap); !ok || m.State == model.MountStateRemoved {
			return nil, "目标文件夹已被移除，无法撤回该条目"
		}
	}
	// 1. 文件先回原位（Hub 模式失败关闭，绝不回退到 Hub 根）
	if snap.trashPath != "" && snap.relPath != "" {
		var targetRoot string
		if snap.mountUID != "" || s.hubMode {
			m, ok := s.resolveUndoMount(snap)
			if !ok || m.State != model.MountStateOnline {
				if snap.mountUID != "" {
					return nil, "目标文件夹已离线或已移除，无法放回文件"
				}
				return nil, "删除快照缺少有效的在线归属文件夹，已拒绝放回文件"
			}
			if !m.Capability.CanTrash() {
				return nil, fmt.Sprintf("目标文件夹「%s」已设为只读保护，无法放回文件", m.DisplayName)
			}
			targetRoot = m.RootPath
		} else {
			targetRoot = firstNonEmpty(snap.mountRoot, s.CurrentLocation.RootPath)
		}
		targetLoc := libfs.NewLibraryLocation(targetRoot)
		desired := filepath.Join(targetLoc.RootPath, filepath.FromSlash(snap.relPath))
		finalPath, err := libfs.RestoreFileFromTrash(s.trash, targetLoc, snap.trashPath, desired)
		if err != nil {
			return nil, fmt.Sprintf("无法把文件从废纸篓放回（%v），条目仍为已删除", err)
		}
		restored.LocalFilePath = finalPath
		restored.RelativePath = libfs.RelPathFromRoot(targetLoc, finalPath)
		restored.FileHealth = model.FileHealth{}
	}
	restored.UpdatedAt = time.UnixMilli(restoredAtMs)

	// 2. 再恢复数据库记录
	if s.db != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		ds := &dbStore{db: s.db}
		if err := ds.restoreItem(ctx, restored, restored.RelativePath, restoredAtMs); err != nil {
			return nil, fmt.Sprintf("%v%s", err, s.rollbackRestoredFile(ds, snap, restored))
		}
	}
	s.baseItems = slices.Insert(s.baseItems, min(snap.index, len(s.baseItems)), restored)
	s.invalidateSearchCache()
	cp := restored
	return &cp, ""
}

func (s *LibraryStore) rollbackRestoredFile(ds *dbStore, snap *deletedSnapshot, restored model.AssetItem) string {
	if restored.LocalFilePath == "" {
		return ""
	}
	newTrashPath, moveErr := s.trash.MoveToTrash(restored.LocalFilePath)
	if moveErr != nil {
		return fmt.Sprintf("；文件回滚也失败: %v（文件当前在: %s）", moveErr, restored.LocalFilePath)
	}
	snap.trashPath = newTrashPath
	updateCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	dbErr := ds.updateTrashPath(updateCtx, snap.item.ID, newTrashPath)
	if newTrashPath == "" {
		if dbErr != nil {
			return fmt.Sprintf("；文件已回到废纸篓但系统未返回路径（数据库路径清理失败: %v），再次撤回只能恢复条目信息", dbErr)
		}
		return "；文件已回到废纸篓但系统未返回路径，再次撤回只能恢复条目信息"
	}
	if dbErr != nil {
		return fmt.Sprintf("；文件已回到废纸篓: %s，但废纸篓路径未能写入数据库（%v），撤回快照已更新", newTrashPath, dbErr)
	}
	return fmt.Sprintf("；文件已回到废纸篓: %s", newTrashPath)
}

// JustCapturedUndoOutcome 描述「撤回刚收容条目」的处理结果。
type JustCapturedUndoOutcome int

const (
	JustCapturedUndoIgnored JustCapturedUndoOutcome = iota
	JustCapturedUndoPerformed
	JustCapturedUndoNeedsConfirm
	JustCapturedUndoFailed
)

func (s *LibraryStore) UndoJustCapturedItem(id string) JustCapturedUndoOutcome {
	idx := s.findItemIndex(id)
	if idx < 0 {
		return JustCapturedUndoIgnored
	}
	item := s.baseItems[idx]
	if s.IsLibraryReadOnly {
		s.notifyNotch(model.NoticeInfo, "当前库处于只读保护模式，撤回操作已被拦截")
		return JustCapturedUndoFailed
	}
	if s.IsLibraryDisconnected || s.db == nil {
		s.notifyNotch(model.NoticeInfo, "当前库路径已失联，撤回未执行")
		return JustCapturedUndoFailed
	}
	if err := s.checkItemDeletable(item); err != nil {
		s.notifyNotch(model.NoticeInfo, err.Error())
		return JustCapturedUndoFailed
	}
	if item.Storage == "in_place" && item.RelativePath != "" {
		s.PendingInPlaceDelete = &PendingInPlaceDelete{ItemID: item.ID, Title: item.Title, RelPath: item.RelativePath, fromNotch: true}
		s.notifyNotch(model.NoticeInfo, fmt.Sprintf("「%s」是库内原文件，确认后才会移入系统废纸篓", item.Title))
		return JustCapturedUndoNeedsConfirm
	}
	if s.deleteItemNow(idx, true, false) != DeletePerformed {
		return JustCapturedUndoFailed
	}
	s.notifyMain(model.NoticeClearUndoBinding, "")
	s.notifyNotch(model.NoticeInfo, fmt.Sprintf("已撤回刚收容的「%s」", item.Title))
	return JustCapturedUndoPerformed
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
