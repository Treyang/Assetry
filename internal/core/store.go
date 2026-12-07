package core

import (
	"assetry/internal/core/ocrhelper"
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
	"assetry/internal/core/schema"
	"github.com/egoist/mygo/plugins/sqlite"
)

type deletedSnapshot struct {
	item        model.AssetItem
	index       int
	relPath     string
	trashPath   string
	libraryRoot string
	mountUID    string
	mountRoot   string
}

// deleteUndoEntry 是一次删除操作留下的撤回批次：
// 单条删除只打包 1 个快照，整组删除把整组快照打包成同一批次，一次撤销即可整组恢复。
type deleteUndoEntry struct {
	items []*deletedSnapshot
}

// DeleteOutcome 描述一次删除请求的处理结果。
type DeleteOutcome int

const (
	// DeletePerformed 删除已执行：文件已进系统废纸篓，数据库已软删除。
	DeletePerformed DeleteOutcome = iota
	// DeleteNeedsInPlaceConfirm 删除的是库内原文件（in_place），需用户确认后调用 ConfirmPendingInPlaceDelete。
	DeleteNeedsInPlaceConfirm
	// DeleteFailed 删除未执行（只读保护、废纸篓不可用或数据库写入失败），现场完整保留。
	DeleteFailed
)

// PendingInPlaceDelete 描述一条等待用户确认的 in_place 删除（删掉的是用户自己的文件）。
// MemberIDs 非空且多于 1 项时表示这是一次整组删除（含库内原文件成员）。
type PendingInPlaceDelete struct {
	ItemID    string
	Title     string
	RelPath   string
	MemberIDs []string
	fromNotch bool
}

// DatabaseCorruptState 描述数据库损坏待处理状态与可用的恢复手段。
type DatabaseCorruptState struct {
	IsActive         bool
	ErrorText        string
	LatestBackupPath string
	ReadOnlyMode     bool
}

// LaunchRestoreOutcome 描述启动时恢复上次资产库的处理结果，驱动首屏展示哪个窗口。
type LaunchRestoreOutcome int

const (
	// RestoreNone 没有指针或指针文件损坏：保持引导窗，不阻断启动。
	RestoreNone LaunchRestoreOutcome = iota
	// RestoreMounted 已成功挂载上次的资产库。
	RestoreMounted
	// RestoreOffline 上次库目录不可达：进主窗离线只读态，绝不创建任何目录。
	RestoreOffline
	// RestoreNotLibrary 目录存在但没有 assetry 索引：回引导窗报错，绝不自动建新库。
	RestoreNotLibrary
	// RestoreFailed 目录不可读写、已不是文件夹或数据库损坏：回引导窗展示白话错误。
	RestoreFailed
)

// LibraryStore 驱动真实本地库全链路：路径引导、SQLite 持久化、瀑布流检索与检查器编辑。
type LibraryStore struct {
	// 库路径与引导状态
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

	// 资产列表（事实数据；界面投影由调用方负责）
	baseItems []model.AssetItem

	deleteUndoStack []deleteUndoEntry
	// PendingInPlaceDelete 为等待用户确认的库内原文件删除（非 nil 时界面需展示确认提示）。
	PendingInPlaceDelete *PendingInPlaceDelete

	// 用户可见通知的接收者；未注入时为空实现。
	notifier model.Notifier

	// SQLite 连接、废纸篓适配器与可注入时钟
	db                      *sqlite.DB
	libraryUID              string
	nowFn                   func() time.Time
	trash                   libfs.TrashService
	lastManagedCopyStrategy string

	// P1 后台收容：库代号、协调器、写盘闸门与测试钩子。
	// 这些字段只在主线程读写；后台阶段只持有 IngestTicket 里拍下的不可变指针。
	ingestGen     uint64
	ingestRuntime *ingest.IngestRuntime
	ingestGate    *ingest.IngestGate
	ingestHooks   *ingest.IngestIOHooks

	// libraryPointerPath 是上次资产库指针文件的落盘路径；默认空 = 关闭持久化。
	// 关闭时所有既有单测都不会碰真实用户 HOME；生产启动由 UI 层注入 DefaultLibraryPointerPath。
	libraryPointerPath string

	// 014 多文件夹挂载 Hub 模式状态与挂载表内存索引（只在主线程读写）
	hubMode        bool
	hubPointerPath string
	mounts         []model.Mount
	mountsByID     map[int64]*model.Mount
	mountsByUID    map[string]*model.Mount

	// S3 搜索缓存：key 为 query+filter+revision，任何写路径通过 invalidateSearchCache 失效
	searchCache    map[string][]model.AssetItem
	searchRevision int64

	// O(1) 内存读索引与无锁媒体定位快照（主线程维护，媒体协议协程无锁读取）
	itemIndexByID  map[string]int
	itemIndexByUID map[string]int
	indexBuiltRev  int64
	indexBuiltLen  int
	mediaSnapshot  atomic.Pointer[MediaSnapshot]

	// S4 OCR 调度：client 可注入替身，timeout 默认 30s
	ocrClient  ocrhelper.OCRClient
	ocrTimeout time.Duration

	// S5 缩略图调度：client 可注入替身，timeout 默认 30s（复用 OCRClient 接口与 Helper 协议）
	thumbClient  ocrhelper.OCRClient
	thumbTimeout time.Duration
	// thumbAttemptsByID 记录本进程内各条目的缩略图失败次数（S5 零 DDL，无 thumb_attempts 列）
	thumbAttemptsByID map[string]int

	// S5 缩略图任务版本号：严格单调递增的计数器，不持久化。
	// 缩略图结果回传时用它判断「结果是不是基于过期内容生成的」，比 updated_at 毫秒更精确
	// （同一毫秒内的多次内容变化无法用毫秒时间戳区分）。
	revisionCounter atomic.Int64
	itemRevisions   map[string]int64
	// thumbInflight 记录当前正在生成中的缩略图任务版本，用于判定回传结果是否仍属于本次领取。
	thumbInflight map[string]int64

	// 视频帖轻封面图下载器：由 UI 层注入（复用 bridge.ImageFetcher 的安全校验），避免 core 反向依赖 bridge。
	posterFetcher PosterFetchFunc

	// AI 标题摘要：配置路径、可注入客户端、代号、当前补生成批次组键集合与补生成进度（队列状态以 external_meta 为准，零新建表）。
	aiConfigPath string
	aiClient     ai.AIClient
	aiConfigMu   sync.Mutex
	aiMu         sync.Mutex
	aiGeneration int64
	aiBatchKeys  map[string]bool
	aiManualKeys map[string]bool
	aiProgress   AISummaryProgress

	// 测试钩子：MoveItemsToMount 隔离前与隔离后触发，用于确定性模拟外部程序替换源文件。
	moveBeforeRemoveHook    func(srcAbs string)
	moveAfterQuarantineHook func(srcAbs string)
}

// NewLibraryStore 初始化状态仓库（不再有示例体验库入口）。
func NewLibraryStore() *LibraryStore {
	return &LibraryStore{
		notifier:             model.NoopNotifier{},
		nowFn:                time.Now,
		ShowOnboardingWindow: true,
		trash:                libfs.SystemTrashService{},
		ocrTimeout:           30 * time.Second,
		itemRevisions:        make(map[string]int64),
		thumbInflight:        make(map[string]int64),
		ingestGen:            1,
		ingestRuntime:        ingest.NewIngestRuntime(),
		// AI 队列代号从 1 起：0 作为「没有代号」的零值，永远不会被当成有效领取
		aiGeneration: 1,
	}
}

// bumpItemRevision 给条目分配一个新的内存版本号（全库严格单调递增）并返回它。
// 任何会改变「条目指向的文件内容/位置」的写路径都必须调用：对账识别到内容变化、改名、新增、重连文件。
// 缩略图任务用它当 Revision，结果回传时版本不等就直接丢弃。
func (s *LibraryStore) bumpItemRevision(id string) int64 {
	rev := s.revisionCounter.Add(1)
	if id == "" {
		return rev
	}
	if s.itemRevisions == nil {
		s.itemRevisions = make(map[string]int64)
	}
	s.itemRevisions[id] = rev
	return rev
}

// itemRevision 返回条目当前的内存版本号；本进程内从未分配过的条目为 0。
func (s *LibraryStore) itemRevision(id string) int64 {
	if s.itemRevisions == nil {
		return 0
	}
	return s.itemRevisions[id]
}

// invalidateSearchCache 使搜索缓存失效：任何条目/标签/备注/OCR/删除/撤回写路径都必须调用。
// 同步失效 O(1) 内存索引修订号并原子发布最新无锁媒体定位快照。
func (s *LibraryStore) invalidateSearchCache() {
	s.searchRevision++
	s.searchCache = nil
	s.indexBuiltRev = -1
	s.publishMediaSnapshot()
}

// SetTrashService 替换废纸篓实现（单测注入临时目录实现，保证不碰真实系统废纸篓）；nil 恢复系统实现。
func (s *LibraryStore) SetTrashService(trash libfs.TrashService) {
	if trash == nil {
		s.trash = libfs.SystemTrashService{}
		return
	}
	s.trash = trash
}

// SetClock 注入时钟（单测跨多天验证备份保留策略用）；nil 恢复默认 time.Now。
func (s *LibraryStore) SetClock(now func() time.Time) {
	if now == nil {
		s.nowFn = time.Now
	} else {
		s.nowFn = now
	}
}

// SetLibraryPointerPath 设置上次资产库指针文件路径；传空字符串关闭持久化（单测默认状态）。
func (s *LibraryStore) SetLibraryPointerPath(p string) {
	if s == nil {
		return
	}
	s.libraryPointerPath = strings.TrimSpace(p)
}

// IsDatabaseOpen 返回当前是否持有可用的 SQLite 连接（库离线只读态下为 false）。
func (s *LibraryStore) IsDatabaseOpen() bool {
	return s != nil && s.db != nil
}

// rememberCurrentLibrary 把当前已挂载库根原子写入指针文件；写失败显式提示用户，绝不静默吞错。
func (s *LibraryStore) rememberCurrentLibrary() {
	if s == nil || s.libraryPointerPath == "" || s.CurrentLocation == nil {
		return
	}
	if err := appconfig.SaveLibraryPointer(s.libraryPointerPath, s.CurrentLocation.RootPath, s.nowFn()); err != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("记录上次资产库失败：%v（下次启动将回到引导窗）", err))
	}
}

// RestoreLastLibrary 在启动时按指针恢复上次资产库，区分 5 种结果；绝不静默建新库或创建任何目录。
func (s *LibraryStore) RestoreLastLibrary() LaunchRestoreOutcome {
	if s == nil {
		return RestoreNone
	}
	if s.libraryPointerPath == "" {
		return RestoreNone
	}
	root, ok, err := appconfig.LoadLibraryPointer(s.libraryPointerPath)
	if err != nil {
		// 指针文件损坏不阻断启动：回引导窗并提示重新选择，原文件保留供排查。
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
		// 数据库损坏/权限失败等：mountLocation 已进入既有损坏恢复卡片并展示引导窗。
		return RestoreFailed

	case libfs.DirectoryMissing:
		s.enterDisconnectedState(res.Location)
		return RestoreOffline

	case libfs.DirectoryEmpty, libfs.DirectoryNonEmptyNonLibrary:
		// 目录还在但没有 assetry 索引：绝不调用 PrepareLibraryStructure 自动建库。
		s.OnboardingErrorMessage = fmt.Sprintf("上次的资产库「%s」中未找到 assetry 索引，请重新选择", res.Location.DisplayName())
		s.ShowOnboardingWindow = true
		return RestoreNotLibrary

	case libfs.DirectoryUnreadableOrUnwritable:
		s.OnboardingErrorMessage = fmt.Sprintf("上次的资产库「%s」当前不可读写，请检查权限或重新选择文件夹", res.Location.DisplayName())
		s.ShowOnboardingWindow = true
		return RestoreFailed

	case libfs.DirectoryNotADirectory:
		s.OnboardingErrorMessage = fmt.Sprintf("上次的资产库路径「%s」已不是文件夹，请重新选择", res.Location.RootPath)
		s.ShowOnboardingWindow = true
		return RestoreFailed

	default:
		s.OnboardingErrorMessage = fmt.Sprintf("上次的资产库「%s」无法识别，请重新选择文件夹", res.Location.DisplayName())
		s.ShowOnboardingWindow = true
		return RestoreFailed
	}
}

// enterDisconnectedState 进入主窗「库离线只读态」：只记住路径并保留界面，绝不创建目录。
func (s *LibraryStore) enterDisconnectedState(loc libfs.LibraryLocation) {
	s.clearDeleteUndoState()
	s.closeDatabaseQuietly()
	// 库失联：在飞的 AI 标题结果必须全部作废，进度立即结束，不能永久卡在「生成中」
	s.invalidateAISummaryGeneration()
	s.baseItems = nil
	s.invalidateSearchCache()
	s.CorruptState = DatabaseCorruptState{}
	s.IsLibraryReadOnly = false
	s.PendingNonEmptyConfirmPath = ""
	s.PendingNonEmptyItemCount = 0
	s.OnboardingErrorMessage = ""

	cp := loc
	s.CurrentLocation = &cp
	s.IsLibraryDisconnected = true
	s.DisconnectedPathText = loc.RootPath
	s.ShowOnboardingWindow = false
}

// HasActiveLibrary 表示是否已成功挂载可用的本地文件夹（处于损坏待决策提示时不视为已就绪）。
func (s *LibraryStore) HasActiveLibrary() bool {
	return s.CurrentLocation != nil && !s.CorruptState.IsActive
}

// LibraryDisplayName 返回界面展示的库名称。
func (s *LibraryStore) LibraryDisplayName() string {
	if s.CurrentLocation != nil {
		return s.CurrentLocation.DisplayName()
	}
	return "未选择资产库"
}

// LibraryPathSubtitle 返回界面展示的路径副标题。
func (s *LibraryStore) LibraryPathSubtitle() string {
	if s.CurrentLocation != nil {
		return s.CurrentLocation.RootPath
	}
	return "尚未绑定文件夹"
}

// HasUndoableDelete 表示本次启动内是否还有可撤回删除记录。
func (s *LibraryStore) HasUndoableDelete() bool {
	return len(s.deleteUndoStack) > 0
}

// clearDeleteUndoState 清除仅属于当前库会话的撤回与待确认删除状态，并通知界面解除提示条撤回绑定。
func (s *LibraryStore) clearDeleteUndoState() {
	s.deleteUndoStack = nil
	s.PendingInPlaceDelete = nil
	s.notifyMain(model.NoticeClearUndoBinding, "")
}

// lastDeleted 返回最近一次删除批次里最后删除的快照；栈为空时返回 nil。
// 单条删除批次只有 1 个快照，返回值与旧版「最近一条删除」完全一致。
func (s *LibraryStore) lastDeleted() *deletedSnapshot {
	entry := s.lastUndoEntry()
	if entry == nil || len(entry.items) == 0 {
		return nil
	}
	return entry.items[len(entry.items)-1]
}

// lastUndoEntry 返回栈顶撤回批次；栈为空时返回 nil。
func (s *LibraryStore) lastUndoEntry() *deleteUndoEntry {
	if len(s.deleteUndoStack) == 0 {
		return nil
	}
	return &s.deleteUndoStack[len(s.deleteUndoStack)-1]
}

// pushUndoEntry 把一个删除批次的快照压入撤回栈。
func (s *LibraryStore) pushUndoEntry(snapshots ...*deletedSnapshot) {
	if len(snapshots) == 0 {
		return
	}
	s.deleteUndoStack = append(s.deleteUndoStack, deleteUndoEntry{items: snapshots})
}

// removeFromDeleteUndoStack 将已被物理清除的软删除条目从内存撤回栈中剔除，防止撤回撞空。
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
			if snap == nil {
				continue
			}
			if _, gone := purged[snap.item.ID]; gone {
				continue
			}
			keptItems = append(keptItems, snap)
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

// RebuildFTS 按当前全部活跃条目重新构建全文检索索引，并清除非 ready 条目的多余 ocr_text 记录。
// 仅在可写且在线的库上执行；只读保护或失联状态下直接拒绝。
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
	ds := &dbStore{db: s.db}
	if err := ds.rebuildAllFTS(ctx, s.baseItems); err != nil {
		return err
	}
	s.invalidateSearchCache()
	return nil
}

// maintainOnWritableOpen 在可写库加载完活跃条目后执行幂等、轻量的后台自洁：
// 1) 一次性清除历史旧库可能残留进 FTS 的 failed OCR 诊断文本；
// 2) 物理清除软删除满 30 天的普通 note/link 行（外部书签/剪藏行保留作墓碑）。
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
	cutoffMs := s.nowFn().Add(-SoftDeleteRetention).UnixMilli()
	if purgedIDs, err := ds.purgeExpiredSoftDeletedNotesAndLinks(ctx, cutoffMs); err == nil && len(purgedIDs) > 0 {
		s.removeFromDeleteUndoStack(purgedIDs)
	}
}

// Items 返回全部未删除条目的事实数据副本；界面展示投影由调用方负责。
func (s *LibraryStore) Items() []model.AssetItem {
	out := make([]model.AssetItem, len(s.baseItems))
	for i, item := range s.baseItems {
		out[i] = cloneItem(item)
	}
	return out
}

// ItemCount 返回当前库中未删除条目的数量（零拷贝，供 UI 轻量判断）。
func (s *LibraryStore) ItemCount() int {
	if s == nil {
		return 0
	}
	return len(s.baseItems)
}

// ItemByID 按 ID O(1) 查找条目；未找到时返回 false。
func (s *LibraryStore) ItemByID(id string) (model.AssetItem, bool) {
	if id == "" || len(s.baseItems) == 0 {
		return model.AssetItem{}, false
	}
	s.ensureItemIndexes()
	if idx, ok := s.itemIndexByID[id]; ok && idx >= 0 && idx < len(s.baseItems) && s.baseItems[idx].ID == id {
		return cloneItem(s.baseItems[idx]), true
	}
	return model.AssetItem{}, false
}

// LibraryUID 返回当前已挂载资产库的 26 位 ULID 标识；未挂载或 pre-V3 只读库返回空串。
func (s *LibraryStore) LibraryUID() string {
	return s.libraryUID
}

// ItemByUID 按稳定 ULID O(1) 查找条目（大小写不敏感）；未找到或标识非法时返回 false。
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

// FilterItems 按显式查询参数返回过滤结果（有关键词时走 SQLite FTS5，零全量前置深拷贝）。
func (s *LibraryStore) FilterItems(q model.ItemQuery) []model.AssetItem {
	return s.filterItemsInternal(q, true)
}

// FilterItemsView 按显式查询参数返回只读浅视图（零 cloneItem 分配，仅限主线程只读投影如 facade.Search 使用）。
func (s *LibraryStore) FilterItemsView(q model.ItemQuery) []model.AssetItem {
	return s.filterItemsInternal(q, false)
}

func (s *LibraryStore) filterItemsInternal(q model.ItemQuery, cloneResult bool) []model.AssetItem {
	keywords := strings.Fields(strings.TrimSpace(q.Text))
	source := s.baseItems
	if len(keywords) > 0 {
		source = s.searchHits(keywords)
	}
	var extSet map[string]bool
	if len(q.Exts) > 0 {
		extSet = make(map[string]bool, len(q.Exts))
		for _, e := range q.Exts {
			if norm := model.NormalizeExt(e); norm != "" {
				extSet[norm] = true
			}
		}
	}
	var mountSet map[string]bool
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
			itemSpace := item.Space
			if itemSpace == "" {
				itemSpace = model.ItemSpaceMount
			}
			if itemSpace != q.Space {
				continue
			}
		}
		if q.AssetTier != "" && item.AssetTier != q.AssetTier {
			continue
		}
		if len(mountSet) > 0 && !mountSet[item.MountUID] {
			continue
		}
		if q.KindGroup != "" && model.KindGroupOf(item.Kind) != q.KindGroup {
			continue
		}
		if len(extSet) > 0 && !extSet[model.NormalizeExt(item.Ext)] {
			continue
		}
		if len(q.Tags) > 0 {
			matchedAll := true
			for _, reqTag := range q.Tags {
				if reqTag == "" {
					continue
				}
				if !slices.Contains(item.Tags, reqTag) {
					matchedAll = false
					break
				}
			}
			if !matchedAll {
				continue
			}
		}
		if s.matchesSidebarFilter(item, q.Filter) {
			if cloneResult {
				out = append(out, cloneItem(item))
			} else {
				out = append(out, item)
			}
		}
	}
	return out
}

// searchHits 返回 FTS5 命中条目（按 created_at DESC, id DESC），按查询词缓存到下次写库失效。
func (s *LibraryStore) searchHits(keywords []string) []model.AssetItem {
	key := s.searchCacheKey(strings.Join(keywords, " "))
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

// searchCacheKey 生成搜索缓存键：写库修订号 + 查询词（写库后 revision 前进，旧键自然失效）。
func (s *LibraryStore) searchCacheKey(query string) string {
	return fmt.Sprintf("%d\x00%s", s.searchRevision, query)
}

// runSearch 执行一次真实检索：优先通过 FTS5 仅查命中主键再 O(1) 映射内存条目（零磁盘 I/O 与重复查询），
// 仅在内存缺失命中行（如测试直写库）时回退全行加载；FTS 异常时退回内存 MatchesQuery。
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
		if idx, ok := s.itemIndexByID[id]; ok && idx >= 0 && idx < len(s.baseItems) && s.baseItems[idx].ID == id {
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

// memorySearch 是无可用数据库或 FTS 异常时的内存兜底检索（语义与 MatchesQuery 一致）。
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

// reportSearchError 告知用户本次检索没走全文索引，同一查询词在同一写库修订内只提示一次（避免每帧重绘反复刷屏）。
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

// AllTagsWithCounts 返回底层事实条目的标签频次统计（按频次降序、名称升序）；界面层含演练投影时请用 ViewState.AllTagsWithCounts。
func (s *LibraryStore) AllTagsWithCounts() []model.TagCount {
	return TagCounts(s.Items())
}

// TagCounts 统计一组条目的标签频次，按频次降序、名称升序排列。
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

// TotalCount 返回底层事实条目总数；界面层含演练投影时请用 ViewState.TotalCount。
func (s *LibraryStore) TotalCount() int {
	return len(s.Items())
}

// UntaggedCount 返回底层事实未打标条目数；界面层含演练投影时请用 ViewState.UntaggedCount。
func (s *LibraryStore) UntaggedCount() int {
	return CountUntagged(s.Items())
}

// CountUntagged 统计一组条目中未打标的数量。
func CountUntagged(items []model.AssetItem) int {
	cnt := 0
	for _, item := range items {
		if item.IsUntagged() {
			cnt++
		}
	}
	return cnt
}

// CountForKind 返回底层事实条目中指定类型的数量；界面层含演练投影时请用 ViewState.CountForKind。
func (s *LibraryStore) CountForKind(kind model.AssetKind) int {
	return CountKind(s.Items(), kind)
}

// CountKind 统计一组条目中指定类型的数量。
func CountKind(items []model.AssetItem, kind model.AssetKind) int {
	cnt := 0
	for _, item := range items {
		if item.Kind == kind {
			cnt++
		}
	}
	return cnt
}

// MatchesQuery 执行多关键词 AND 检索（覆盖标题、备注、标签、来源链接与 OCR 正文）。
func MatchesQuery(item model.AssetItem, query string) bool {
	tokens := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	if len(tokens) == 0 {
		return true
	}
	searchable := strings.ToLower(strings.Join([]string{
		item.Title,
		item.Note,
		strings.Join(item.Tags, " "),
		item.SourceURL,
		item.OCR.ExtractedText(),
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
		// 类型筛选只统计 / 筛选素材库：收藏夹帖子走统一的帖子流，不参与类型分类
		return !model.IsCollectionItem(item) && item.Kind == filter.AssetKind
	case model.FilterByTag:
		return slices.Contains(item.Tags, filter.Tag)
	case model.FilterMaterials:
		if s.hubMode {
			return item.Space != model.ItemSpaceCollection
		}
		return item.Space != model.ItemSpaceCollection && !model.IsCollectionItem(item)
	case model.FilterCollections:
		if s.hubMode {
			if item.Space != model.ItemSpaceCollection {
				return false
			}
			if platform := strings.TrimSpace(filter.Platform); platform != "" {
				return model.PlatformForItem(item) == platform
			}
			return true
		}
		if item.Space == model.ItemSpaceCollection {
			if platform := strings.TrimSpace(filter.Platform); platform != "" {
				return model.PlatformForItem(item) == platform
			}
			return true
		}
		if !model.IsCollectionItem(item) {
			return false
		}
		if platform := strings.TrimSpace(filter.Platform); platform != "" {
			return model.PlatformForItem(item) == platform
		}
		return true
	case model.FilterAssets:
		return item.Space != model.ItemSpaceCollection && item.AssetTier == model.AssetTierAsset
	case model.FilterSources:
		return item.Space != model.ItemSpaceCollection && item.AssetTier == model.AssetTierSource
	case model.FilterByMount:
		if filter.MountUID == "" {
			return false
		}
		return strings.EqualFold(item.MountUID, filter.MountUID)
	default:
		return true
	}
}

// MARK: - 目录引导与切库

// SelectDirectory 校验并绑定指定本地文件夹；非空非库目录在未二次确认前暂停并弹出提示。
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
		s.PendingNonEmptyConfirmPath = res.Location.RootPath
		s.PendingNonEmptyItemCount = res.ItemCount
		return false

	case libfs.DirectoryUnreadableOrUnwritable:
		s.OnboardingErrorMessage = fmt.Sprintf("目录「%s」为只读或无写入权限，无法读写 assetry.sqlite，请重新选择或授予可写权限。", filepath.Base(res.RawPath))
		return false

	case libfs.DirectoryMissing:
		s.OnboardingErrorMessage = fmt.Sprintf("找不到目录「%s」，请确认硬盘已连接或重新选择文件夹。", res.RawPath)
		return false

	case libfs.DirectoryNotADirectory:
		s.OnboardingErrorMessage = fmt.Sprintf("「%s」是单个文件而不是文件夹，请选择文件夹。", filepath.Base(res.RawPath))
		return false

	default:
		return false
	}
}

// mountLocation 挂载库：打开（或新建）数据库、迁移、备份并载入条目。
func (s *LibraryStore) mountLocation(loc libfs.LibraryLocation) bool {
	// 无论新库能否打开，都不能让旧库撤回快照或待确认删除跟随 CurrentLocation 进入新库。
	s.clearDeleteUndoState()
	s.IsLibraryDisconnected = false
	s.DisconnectedPathText = ""
	s.PendingNonEmptyConfirmPath = ""
	s.PendingNonEmptyItemCount = 0
	s.OnboardingErrorMessage = ""
	s.CorruptState = DatabaseCorruptState{}

	// 先关掉旧库连接（切库时旧库执行 checkpoint + close）
	s.closeDatabaseQuietly()

	cp := loc
	s.CurrentLocation = &cp
	s.IsLibraryReadOnly = false
	s.ShowOnboardingWindow = false

	filtered := make([]libfs.LibraryLocation, 0, len(s.RecentLocations)+1)
	filtered = append(filtered, loc)
	for _, existing := range s.RecentLocations {
		if existing.RootPath != loc.RootPath {
			filtered = append(filtered, existing)
		}
	}
	if len(filtered) > 5 {
		filtered = filtered[:5]
	}
	s.RecentLocations = filtered

	if err := s.openDatabase(); err != nil {
		// 打不开（损坏/权限/加载失败）：停留在引导窗展示损坏恢复卡片，绝不清空重建或静默进空主窗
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
	// S5 对账触发点：打开已有内容的库后跑一次（当前为同步占位，真正的后台调度由 UI 层接管，
	// core 层不起 goroutine）。空库（首次初始化 / 条目已清空）不对账：初始化一个非空目录时
	// 绝不自动把目录里的文件灌成条目，需要索引由用户点「重新扫描」手动触发。
	// 库根不可达时 Reconcile 会置 IsLibraryDisconnected 并如实返回错误。
	if s.db != nil && len(s.baseItems) > 0 {
		_, _ = s.Reconcile()
	}
	return true
}

// openDatabase 打开（必要时创建）库索引数据库并完成校验、每日首开备份、迁移与临时目录清理。
func (s *LibraryStore) openDatabase() error {
	// 每次可写打开都推进库代号：旧库的在途收容一律作废，绝不写进新库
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
	s.db = db

	// 已存在的库先做完整性校验：损坏则立即关连接、绝不污染备份；校验通过后先在迁移前完成当日首开备份
	if !isNew {
		if ok, msg := schema.QuickCheck(ctx, db); !ok {
			db.Close()
			s.db = nil
			return schema.NewCorruptError(msg)
		}
		if _, _, err := libfs.BackupDatabaseOnOpen(loc, s.nowFn()); err != nil {
			// 备份失败不阻断使用，但必须如实提示
			s.notifyMain(model.NoticeError, fmt.Sprintf("今日备份未完成：%v", err))
		} else if err := libfs.PruneBackups(loc); err != nil {
			s.notifyMain(model.NoticeError, fmt.Sprintf("清理旧备份未完成：%v", err))
		}
	}

	if err := schema.ApplyConnectionPragmas(ctx, db); err != nil {
		db.Close()
		s.db = nil
		return err
	}
	if err := schema.MigrateDatabase(ctx, db, s.prepareMigrateOptions(loc)); err != nil {
		db.Close()
		s.db = nil
		return err
	}
	s.reconcileLibraryUIDOnOpen(ctx, db, loc, false)

	// 可写打开：每次启动清空 tmp 残留（只碰 .assetry/tmp/）
	if err := libfs.CleanTmpDir(loc); err != nil {
		db.Close()
		s.db = nil
		return err
	}
	// 可写打开成功：上次进程遗留的 processing 任务放回 pending（队列以 SQLite 为准，失败时方法自带横幅提示）
	s.ResetInterruptedOCR()
	s.ResetInterruptedThumb()
	// AI 标题摘要队列同样以 external_meta 为准：上次进程留下的 processing 收回收待领取
	if err := s.ResetInterruptedAISummary(); err != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("%v（AI 标题摘要队列可能停滞）", err))
	}
	return nil
}

// prepareMigrateOptions 准备迁移选项：仅当磁盘上既无合法文件也无损坏文件占位时才预生成新候选 ULID；
// 若 .assetry/library-id 已存在（无论合法还是损坏）均交由 schema 迁移前的三方校验统一裁决。
func (s *LibraryStore) prepareMigrateOptions(loc libfs.LibraryLocation) schema.MigrateOptions {
	if _, err := os.Stat(loc.LibraryIDPath()); err == nil {
		return schema.MigrateOptions{}
	}
	return schema.MigrateOptions{LibraryUID: identity.NewULID(s.nowFn())}
}

// reconcileLibraryUIDOnOpen 对账 SQLite meta['library_uid'] 与 .assetry/library-id 副本：
// 数据库存在则以数据库为准；文件缺失且非只读时原子补写 0644 副本；若两者冲突则提示用户并绝不静默覆写。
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

	idPath := loc.LibraryIDPath()
	data, readErr := os.ReadFile(idPath)
	if readErr == nil {
		rawFile := strings.TrimSpace(string(data))
		fileUID, ok := identity.ParseULID(rawFile)
		if !ok || fileUID != metaUID {
			s.notifyMain(model.NoticeError, fmt.Sprintf("检测到库身份标识副本与数据库不一致（以数据库 %s 为准，%s 未覆写）", metaUID, libfs.LibraryIDFileName))
		}
		return
	}
	if !os.IsNotExist(readErr) {
		s.notifyMain(model.NoticeError, fmt.Sprintf("读取库身份标识副本失败（以数据库为准）：%v", readErr))
		return
	}
	if readOnly {
		return
	}
	if err := writeLibraryIDAtomically(loc, metaUID); err != nil {
		s.notifyMain(model.NoticeError, fmt.Sprintf("写入库身份标识副本失败：%v", err))
	}
}

// writeLibraryIDAtomically 以 0644 权限原子写入 .assetry/library-id。
func writeLibraryIDAtomically(loc libfs.LibraryLocation, libraryUID string) error {
	metaDir := loc.MetaDirPath()
	tmpFile, err := os.CreateTemp(metaDir, "library-id-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	cleanup := true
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

// handleDatabaseOpenFailure 数据库打开失败时的统一处置：暴露损坏待处理状态。
func (s *LibraryStore) handleDatabaseOpenFailure(loc libfs.LibraryLocation, err error) {
	s.CorruptState = DatabaseCorruptState{
		IsActive:         true,
		ErrorText:        err.Error(),
		LatestBackupPath: libfs.LatestBackup(loc),
		ReadOnlyMode:     false,
	}
	s.baseItems = nil
	s.invalidateSearchCache()
	s.notifyMain(model.NoticeClear, "")
	s.ShowOnboardingWindow = true
}

// RestoreFromLatestBackup 从最近备份恢复主库（坏文件先改名留存），随后重新挂载校验。
// Hub 模式下恢复的是 <数据目录>/.assetry/hub.sqlite，恢复后重载挂载表与条目。
func (s *LibraryStore) RestoreFromLatestBackup() bool {
	if s.CurrentLocation == nil {
		return false
	}
	loc := *s.CurrentLocation
	dbPath := loc.DatabasePath()
	if s.hubMode {
		dbPath = loc.HubDatabasePath()
	}
	// 恢复要先换掉磁盘上的主库文件：必须先关掉可能仍打开的连接（含 WAL checkpoint）
	s.closeDatabaseQuietly()
	if err := libfs.RestoreDatabaseFileFromBackup(loc, dbPath, s.nowFn(), schema.VerifyAndCheckpointStagedDB); err != nil {
		s.CorruptState.ErrorText = fmt.Sprintf("从备份恢复失败：%v", err)
		return false
	}
	// 恢复后重新挂载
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

// reopenHubAfterRecovery 在 Hub 模式恢复备份成功后重新打开 hub.sqlite，
// 并依次重建系统挂载、重载挂载表、刷新在线状态与条目视图。
func (s *LibraryStore) reopenHubAfterRecovery(loc libfs.LibraryLocation) bool {
	s.IsLibraryReadOnly = false
	s.IsLibraryDisconnected = false
	s.DisconnectedPathText = ""
	s.baseItems = nil
	s.mounts = nil
	s.mountsByID = nil
	s.mountsByUID = nil
	fail := func(err error) bool {
		s.handleDatabaseOpenFailure(loc, err)
		return false
	}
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

// OpenInReadOnlyProtection 以只读保护模式尽力打开损坏库（所有写操作将被拦截）。
func (s *LibraryStore) OpenInReadOnlyProtection() bool {
	if s.CurrentLocation == nil {
		return false
	}
	// 只读保护也是换库状态：推进收容代号并取消旧库在途任务，避免旧任务随后提交
	s.rotateIngestRuntime()
	loc := *s.CurrentLocation
	s.invalidateSearchCache()
	// 只读打开同样是换库状态：推进 AI 队列代号并停止补生成进度，
	// 否则写库模式下领取的 processing 任务会永久失去领取机会。
	s.invalidateAISummaryGeneration()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	readOnlyDatabasePath := loc.DatabasePath()
	if s.hubMode {
		readOnlyDatabasePath = loc.HubDatabasePath()
	}

	db, err := sqlite.Open(ctx, readOnlyDatabasePath, sqlite.OpenOptions{ReadOnly: true, BusyTimeout: 5 * time.Second})
	if err == nil {
		ok, chkMsg := schema.QuickCheck(ctx, db)
		if ok {
			s.db = db
			s.IsLibraryReadOnly = true
			s.IsLibraryDisconnected = false
			s.DisconnectedPathText = ""
			s.CorruptState = DatabaseCorruptState{}
			s.reconcileLibraryUIDOnOpen(ctx, db, loc, true)
			if s.hubMode {
				// Hub 模式只读打开：先重载挂载表（条目路径解析依赖它），再重载条目。
				if mErr := s.reloadMountsFromDB(ctx); mErr != nil {
					s.baseItems = nil
					s.mounts = nil
					s.mountsByID = nil
					s.mountsByUID = nil
					s.ShowOnboardingWindow = false
					s.notifyMain(model.NoticeError, fmt.Sprintf("只读保护模式读取挂载列表失败：%v", mErr))
					return true
				}
				s.RefreshMountOnlineStates()
			}
			items, lErr := s.loadItems()
			if lErr != nil {
				s.baseItems = nil
				s.ShowOnboardingWindow = false
				if !s.hubMode {
					s.rememberCurrentLibrary()
				}
				s.notifyMain(model.NoticeError, fmt.Sprintf("只读保护模式读取条目失败：%v", lErr))
				return true
			}
			s.baseItems = items
			s.ShowOnboardingWindow = false
			if !s.hubMode {
				// Hub 模式绝不写旧库指针 last-library.json（它是老 V3 库的导入线索）
				s.rememberCurrentLibrary()
			}
			s.notifyMain(model.NoticeInfo, "已进入只读保护模式：数据只可查看，全部写入暂被拦截")
			return true
		}
		s.CorruptState.ErrorText = fmt.Sprintf("只读校验仍未通过：%s", chkMsg)
		db.Close()
	} else {
		s.CorruptState.ErrorText = fmt.Sprintf("只读打开失败：%v", err)
	}

	// 完全打不开：空列表只读展示
	s.db = nil
	s.libraryUID = ""
	s.IsLibraryReadOnly = true
	s.CorruptState.IsActive = false
	s.baseItems = nil
	s.mounts = nil
	s.mountsByID = nil
	s.mountsByUID = nil
	s.ShowOnboardingWindow = false
	s.notifyMain(model.NoticeInfo, "已进入只读保护模式：数据库暂不可读，仅可查看空列表")
	return true
}

// Close 关闭库：执行 WAL checkpoint、关闭连接并清空本次会话的撤回状态。
func (s *LibraryStore) Close() {
	s.clearDeleteUndoState()
	// 关库要推进 AI 队列代号并结束进度：在飞结果一律作废，不把「生成中」留在界面
	s.invalidateAISummaryGeneration()
	s.closeDatabaseQuietly()
}

// closeDatabaseQuietly 关闭数据库连接；退出前尽力 checkpoint，失败时如实返回错误信息到横幅。
func (s *LibraryStore) closeDatabaseQuietly() {
	// 切库 / 关闭 / 失联都推进收容代号：旧库的在途写盘与待提交结果全部作废
	s.rotateIngestRuntime()
	// 切库 / 关闭 / 失联都要推进 AI 队列代号：上一份库的在飞结果绝不能写到下一份库
	s.invalidateAISummaryGeneration()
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
	s.db = nil
	s.libraryUID = ""
	s.IsLibraryReadOnly = false
	// 连接已关：条目版本号与在飞任务一起作废（重开库后从 0 起算，旧任务结果一律丢弃）
	clear(s.itemRevisions)
	clear(s.thumbInflight)
	// 连接已关：搜索缓存里的命中不再可信
	s.invalidateSearchCache()
}

// CancelPendingNonEmptyConfirmation 取消非空目录二次确认态。
func (s *LibraryStore) CancelPendingNonEmptyConfirmation() {
	s.PendingNonEmptyConfirmPath = ""
	s.PendingNonEmptyItemCount = 0
}

// CreateRecommendedSubfolderAndBind 在非空父目录下创建 assetry-library 并挂载。
func (s *LibraryStore) CreateRecommendedSubfolderAndBind(parentPath string) bool {
	sub := libfs.RecommendedSubfolderPath(parentPath)
	loc := libfs.NewLibraryLocation(sub)
	if err := libfs.PrepareLibraryStructure(loc); err != nil {
		s.OnboardingErrorMessage = fmt.Sprintf("无法在「%s」下创建 %s：%v", filepath.Base(parentPath), libfs.RecommendedSubfolderName, err)
		return false
	}
	return s.SelectDirectory(sub, true)
}

// ResetToOnboarding 重新呼出路径引导窗以便切换库或重定位目录。
func (s *LibraryStore) ResetToOnboarding() {
	s.OnboardingErrorMessage = ""
	s.PendingNonEmptyConfirmPath = ""
	s.PendingNonEmptyItemCount = 0
	s.ShowOnboardingWindow = true
}

// loadItems 从数据库读取全部条目。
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
	// 一并回填 external_id / external_meta 派生的媒体事实（组卡聚合与角标依赖它）
	if err := ds.attachExternalFacts(ctx, items); err != nil {
		return nil, err
	}
	// 重新加载即视为数据整体刷新：清空搜索缓存，避免旧库/旧数据的命中残留
	s.invalidateSearchCache()
	for i := range items {
		s.decorateLoadedItem(&items[i])
	}
	return items, nil
}

// MARK: - 收容输入（文件 / 文本与链接 / 剪贴板）

// IngestFiles 收容本机文件；自动跳过目录、缺失路径与 0 字节文件。
// 库外文件复制进 files/（临时目录 → fsync → 原子改名，冲突生成「名 (2).ext」）；库内文件原地索引。
// 这是「在当前协程顺序执行三段式」的兼容组合入口：生产 UI 必须改用 BeginFileIngest + RunIngestJob。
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
		item, ok, err := s.runIngestJobSync(job)
		if err != nil {
			s.reportStoreError(err, fromNotch)
			continue
		}
		if ok {
			created = append(created, item)
		} else {
			skipped++
		}
	}

	if len(created) == 0 {
		skipMsg := "未发现有效文件（已跳过文件夹、失效路径或 0 字节空文件），未创建空卡片"
		if fromNotch {
			s.notifyNotch(model.NoticeInfoIfEmpty, skipMsg)
		} else {
			s.notifyMain(model.NoticeInfoIfEmpty, skipMsg)
		}
		return nil
	}

	latest := created[0]

	msg := fmt.Sprintf("已收容：%s", latest.Title)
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

// runIngestJobSync 在当前协程顺序执行「准备 → 提交」两段，供同步兼容入口使用。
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
	if err != nil {
		_ = ingest.DiscardPreparedIngest(prepared)
		return model.AssetItem{}, false, err
	}
	if outcome != ingest.CommitInserted {
		_ = ingest.DiscardPreparedIngest(prepared)
		return model.AssetItem{}, false, nil
	}
	return item, true, nil
}

// insertItemRecord 把 itemRecord 落库并同步进内存视图。
func (s *LibraryStore) insertItemRecord(rec ingest.ItemRecord) (model.AssetItem, error) {
	ctx, cancel := context.WithTimeout(context.Background(), ingestCommitTimeout)
	defer cancel()
	return s.insertItemRecordContext(ctx, rec)
}

// insertItemRecordContext 在给定上下文与超时内落库，并同步进内存视图。
func (s *LibraryStore) insertItemRecordContext(ctx context.Context, rec ingest.ItemRecord) (model.AssetItem, error) {
	if s.db == nil {
		return model.AssetItem{}, fmt.Errorf("数据库连接未建立，无法入库")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ds := &dbStore{db: s.db}
	// 本地收容条目不携带外部媒体序号：保持「未指定序号 = -1」的统一语义
	if rec.Item.ExternalSource == "" {
		rec.Item.MediaIndex = -1
	}
	saved, err := ds.insertItem(ctx, rec)
	if err != nil {
		return model.AssetItem{}, err
	}
	// 新条目分配版本号：后续对账识别到内容变化时会拿到严格更大的值
	s.bumpItemRevision(saved.ID)
	s.baseItems = append([]model.AssetItem{saved}, s.baseItems...)
	s.invalidateSearchCache()
	// 手粘的 x.com / b23.tv 之类链接同样归收藏夹：AI 开启时一并入队（自动判别归属，普通素材库条目零操作）
	if model.IsCollectionItem(saved) {
		s.EnqueueNewCollectionAISummary([]string{saved.ID})
	}
	return saved, nil
}

// buildFileItemForDB 为落库构造文件类条目的事实字段。
func (s *LibraryStore) buildFileItemForDB(path, base, ext string, kind model.AssetKind, title string, info os.FileInfo) (model.AssetItem, error) {
	return ingest.BuildFileItemForKind(path, ext, kind, title, info.Size(), s.nowFn()), nil
}

// decorateLoadedItem 为从库中读出的条目回填必要的默认事实字段。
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
	// 链接条目只有「视频帖轻封面图」一类缩略图：没有合法封面图地址就不适用，绝不展示脏路径。
	if strings.TrimSpace(item.ExternalPosterURL) == "" {
		item.ThumbStatus = model.OCRStatusNotApplicable
		item.ThumbPath = ""
		return
	}
	item.ThumbPath = thumbDisplayPath(s.CurrentLocation, *item, item.ThumbStatus)
}

// IngestTextOrURL 收容纯文本、Prompt 或 http/https 网页链接；空白直接拒绝。
// 文本片段写 kind = 'note'（内容落 body 与 note）；链接写 kind = 'link'（URL 落 url）。
func (s *LibraryStore) IngestTextOrURL(rawText string, fromNotch bool) *model.AssetItem {
	if !s.ensureLibraryReady(fromNotch) {
		return nil
	}

	trimmed := strings.TrimSpace(rawText)
	if trimmed == "" {
		msg := "输入内容为空，未创建空白卡片"
		if fromNotch {
			s.notifyNotch(model.NoticeInfo, msg)
		} else {
			s.notifyMain(model.NoticeInfo, msg)
		}
		return nil
	}
	if s.IsLibraryReadOnly {
		s.reportStoreError(fmt.Errorf("当前库处于只读保护模式，无法收容新内容（可先从备份恢复或重新选择库）"), fromNotch)
		return nil
	}

	now := s.nowFn()
	var item model.AssetItem
	var rec ingest.ItemRecord
	if parsed, ok := model.ParseHTTPURL(trimmed); ok {
		host := parsed.Host
		if host == "" {
			host = "网页链接"
		}
		tail := filepath.Base(parsed.Path)
		title := host
		if tail != "" && tail != "/" && tail != "." {
			title = host + " · " + tail
		}
		item = model.AssetItem{
			Title:       model.TruncateRunes(title, 48),
			Kind:        model.AssetKindLink,
			Note:        trimmed,
			SourceURL:   parsed.String(),
			OCR:         model.OCRStatus{Kind: model.OCRStatusNotApplicable},
			AspectRatio: 1.38,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		rec = ingest.ItemRecordFor(item, "", "", item.Title, "", nil, "", parsed.String(), "")
	} else {
		firstLine := trimmed
		if idx := strings.IndexAny(trimmed, "\r\n"); idx >= 0 {
			firstLine = strings.TrimSpace(trimmed[:idx])
		}
		title := model.TruncateRunes(firstLine, 28)
		item = model.AssetItem{
			Title:         title,
			Kind:          model.AssetKindNote,
			Note:          trimmed,
			OCR:           model.OCRStatus{Kind: model.OCRStatusNotApplicable},
			AspectRatio:   1.18,
			BodyRuneCount: utf8.RuneCountInString(trimmed),
			BodyBytes:     len(trimmed),
			CreatedAt:     now,
			UpdatedAt:     now,
		}
		// 文本片段：storage 与 rel_path 为 NULL，内容同时落 body 与 note
		rec = ingest.ItemRecordFor(item, "", "", item.Title, "", nil, "", "", trimmed)
	}

	if s.hubMode {
		// 014 第 5 节：Hub 模式下纯文本 / 链接一律归独立收藏夹空间，不污染主页资产页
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

// IngestClipboardContent 处理系统剪贴板读取结果（优先文件/截图路径，其次文本/链接；空则温和提示）。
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
		msg := "当前资产库路径已失联，请先重新定位目录或切换库"
		if fromNotch {
			s.notifyNotch(model.NoticeInfo, msg)
		} else {
			s.notifyMain(model.NoticeInfo, msg)
		}
		return false
	}
	return true
}

// reportStoreError 数据库写入报错绝不静默吞错：通过通知给出中文提示。
func (s *LibraryStore) reportStoreError(err error, fromNotch bool) {
	msg := fmt.Sprintf("写入数据库失败：%v（本地数据未保存成功）", err)
	if fromNotch {
		s.notifyNotch(model.NoticeError, msg)
	} else {
		s.notifyMain(model.NoticeError, msg)
	}
}

// MARK: - 编辑、重连、删除与撤回

// UpdateTitle 更新标题并同步落库（含 FTS 索引重建）。
// 收藏夹 / X 帖子的手改标题同时加锁（external_meta.title_locked），AI 摘要队列此后永不覆盖它。
func (s *LibraryStore) UpdateTitle(id, title string) {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return
	}
	s.mutateItem(id, func(item *model.AssetItem) {
		item.Title = trimmed
		if model.IsCollectionItem(*item) || model.IsXPostItem(*item) {
			item.TitleLocked = true
		}
	})
}

// UpdateNote 更新备注并同步落库（笔记类型同步刷新正文字数与字节数）。
// 对旧库 X 帖子（external_meta 尚未存 text，原帖正文只存在旧 Note 中）：写新备注前先将解析出的
// 原帖结构化正文与引用保全到 External* 字段（由 updateItemMetadata 一并原子回填 external_meta），
// 确保原帖正文与摘要标题永不因写个人备注而丢失。
func (s *LibraryStore) UpdateNote(id, note string) {
	s.mutateItem(id, func(item *model.AssetItem) {
		if model.IsXPostItem(*item) && strings.TrimSpace(item.ExternalPostText) == "" && strings.TrimSpace(item.Note) != "" {
			legacy := model.ParseExternalPost(*item)
			if legacy.Text != "" {
				item.ExternalPostText = legacy.Text
			}
			if item.ExternalAuthorName == "" {
				item.ExternalAuthorName = legacy.AuthorName
			}
			if item.ExternalAuthorHandle == "" {
				item.ExternalAuthorHandle = legacy.AuthorHandle
			}
			if item.ExternalQuotedAuthor == "" {
				item.ExternalQuotedAuthor = legacy.QuotedAuthor
			}
			if item.ExternalQuotedText == "" {
				item.ExternalQuotedText = legacy.QuotedText
			}
			if item.ExternalQuotedURL == "" {
				item.ExternalQuotedURL = legacy.QuotedURL
			}
		}
		item.Note = note
		if item.Kind == model.AssetKindNote && !model.IsXPostItem(*item) {
			item.BodyRuneCount = utf8.RuneCountInString(note)
			item.BodyBytes = len(note)
		}
	})
}

// UpdateSourceURL 更新来源 URL 并同步落库。
// 来源地址是视频帖封面图任务的入参（PosterReferer）与任务判定依据：改地址必须推进条目版本，
// 让仍在途的旧地址下载结果被判定为过期快照并重新排队。
func (s *LibraryStore) UpdateSourceURL(id, rawURL string) {
	trimmed := strings.TrimSpace(rawURL)
	s.mutateItem(id, func(item *model.AssetItem) {
		item.SourceURL = trimmed
	})
	if current, ok := s.itemByID(id); ok && strings.TrimSpace(current.SourceURL) == trimmed {
		s.bumpItemRevision(id)
	}
}

// itemByID 按条目 ID 取内存条目副本。
func (s *LibraryStore) itemByID(id string) (model.AssetItem, bool) {
	for i := range s.baseItems {
		if s.baseItems[i].ID == id {
			return s.baseItems[i], true
		}
	}
	return model.AssetItem{}, false
}

// AddTag 为条目追加标签并同步落库（大小写不敏感去重）。
func (s *LibraryStore) AddTag(id, rawTag string) {
	clean := strings.TrimSpace(strings.TrimPrefix(rawTag, "#"))
	if clean == "" {
		return
	}
	s.mutateItem(id, func(item *model.AssetItem) {
		for _, existing := range item.Tags {
			if strings.EqualFold(existing, clean) {
				return
			}
		}
		item.Tags = append(item.Tags, clean)
	})
}

// RemoveTag 移除条目标签并同步落库。
func (s *LibraryStore) RemoveTag(id, tag string) {
	s.mutateItem(id, func(item *model.AssetItem) {
		item.Tags = slices.DeleteFunc(item.Tags, func(v string) bool { return v == tag })
	})
}

// AddTagToGroup 为组内全部成员追加标签（组卡编辑同步全组，逐成员走既有写库与 FTS 重建）。
func (s *LibraryStore) AddTagToGroup(itemID, tag string) {
	for _, id := range s.GroupMemberIDs(itemID) {
		s.AddTag(id, tag)
	}
}

// RemoveTagFromGroup 从组内全部成员移除标签。
func (s *LibraryStore) RemoveTagFromGroup(itemID, tag string) {
	for _, id := range s.GroupMemberIDs(itemID) {
		s.RemoveTag(id, tag)
	}
}

// UpdateGroupNote 把备注同步写到组内全部成员。
func (s *LibraryStore) UpdateGroupNote(itemID, note string) {
	for _, id := range s.GroupMemberIDs(itemID) {
		s.UpdateNote(id, note)
	}
}

// UpdateGroupTitle 把标题同步写到组内全部成员。
func (s *LibraryStore) UpdateGroupTitle(itemID, title string) {
	for _, id := range s.GroupMemberIDs(itemID) {
		s.UpdateTitle(id, title)
	}
}

// SetItemOCR 写入条目 OCR 状态、错误、尝试次数与正文（含 FTS 索引重建），供 OCR 队列/重试调用。
func (s *LibraryStore) SetItemOCR(id string, ocr model.OCRStatus) error {
	if s.IsLibraryReadOnly {
		s.notifyMain(model.NoticeError, "当前库处于只读保护模式，OCR 状态写入已被拦截")
		return fmt.Errorf("当前库处于只读保护模式，无法写入 OCR 状态")
	}
	for i := range s.baseItems {
		if s.baseItems[i].ID == id {
			if s.db == nil {
				return fmt.Errorf("数据库连接未建立，OCR 状态未持久化")
			}
			candidate := cloneItem(s.baseItems[i])
			candidate.OCR = ocr
			candidate.UpdatedAt = s.nowFn()
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			ds := &dbStore{db: s.db}
			if err := ds.setItemOCR(ctx, candidate); err != nil {
				s.reportStoreError(err, false)
				return err
			}
			s.baseItems[i] = candidate
			s.invalidateSearchCache()
			return nil
		}
	}
	return fmt.Errorf("找不到条目: %s", id)
}

// RelinkMissingFile 为原文件缺失条目重新关联本地文件，并同步持久化新路径、stat 基线与 missing=0。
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
		if rel := libfs.RelPathFromRoot(libfs.NewLibraryLocation(root), newPath); rel != "" {
			relPath = rel
		}
	} else if s.CurrentLocation != nil {
		if rel := libfs.RelPathFromRoot(*s.CurrentLocation, newPath); rel != "" {
			relPath = rel
		}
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

	s.ensureItemIndexes()
	if idx, ok := s.itemIndexByID[id]; ok && idx >= 0 && idx < len(s.baseItems) {
		item := &s.baseItems[idx]
		item.RelativePath = relPath
		item.LocalFilePath = newPath
		item.FileHealth = model.FileHealth{}
		item.SizeBytes = info.Size()
		item.UpdatedAt = now
		if aspect > 0 {
			item.AspectRatio = aspect
		}
		if width > 0 && height > 0 {
			item.PixelWidth = width
			item.PixelHeight = height
		}
	}
	s.bumpItemRevision(id)
	s.invalidateSearchCache()
	s.notifyMain(model.NoticeInfo, "已重新关联原文件："+filepath.Base(newPath))
	return true
}

// DeleteItem 请求删除指定条目：
//   - managed 文件：把库内副本移入系统废纸篓，写 deleted_at / trash_path，删 FTS 行，保留一步撤回；
//   - in_place 文件：删掉的是用户自己的文件，先返回 DeleteNeedsInPlaceConfirm，确认后再执行；
//   - link / note：只做软删除，不落文件。
func (s *LibraryStore) DeleteItem(id string) DeleteOutcome {
	idx := slices.IndexFunc(s.baseItems, func(a model.AssetItem) bool { return a.ID == id })
	if idx < 0 {
		return DeleteFailed
	}
	item := s.baseItems[idx]

	if s.IsLibraryReadOnly {
		s.notifyMain(model.NoticeErrorClearingUndo, "当前库处于只读保护模式，删除操作已被拦截（可先从备份恢复或重新选择库）")
		return DeleteFailed
	}
	if s.IsLibraryDisconnected || s.db == nil {
		s.notifyMain(model.NoticeErrorClearingUndo, "当前库路径已失联，删除未执行；插回磁盘并点击「重新检测」后再试")
		return DeleteFailed
	}

	// 多挂载能力与在线状态守卫（Hub 模式失败关闭，绝不放行缺失挂载归属的带路径条目）
	if err := s.checkItemDeletable(item); err != nil {
		s.notifyMain(model.NoticeErrorClearingUndo, err.Error())
		return DeleteFailed
	}

	// in_place 条目以及 Hub 模式下用户/旧库挂载内的所有原文件删除前必须二次确认，绝不静默处理；
	// 待确认期间清空横幅撤回绑定，避免提示条把上一次别的删除的「撤回」挂在本次确认文案旁边。
	if s.requiresInPlaceDeleteConfirm(item) {
		s.PendingInPlaceDelete = &PendingInPlaceDelete{ItemID: item.ID, Title: item.Title, RelPath: item.RelativePath}
		s.notifyMain(model.NoticeInfoClearingUndo, fmt.Sprintf("「%s」是库内原文件：确认后会把该文件移入系统废纸篓（稍后可撤回）", item.Title))
		return DeleteNeedsInPlaceConfirm
	}
	s.PendingInPlaceDelete = nil
	return s.deleteItemNow(idx, false)
}

// DeleteItemGroup 删除整组素材：
//   - 组内只有 1 个成员时直接委托 DeleteItem，单条删除的行为、文案与撤回 100% 不变；
//   - 多成员组含 in_place 成员时先挂起待确认（PendingInPlaceDelete.MemberIDs），确认后整组删除；
//   - 否则整组逐个移入系统废纸篓并软删除，成功的快照打包成同一条撤回记录，一次撤回整组恢复。
func (s *LibraryStore) DeleteItemGroup(itemID string) DeleteOutcome {
	members := s.GroupMemberIDs(itemID)
	if len(members) == 0 {
		return DeleteFailed
	}
	if len(members) == 1 {
		return s.DeleteItem(itemID)
	}

	if s.IsLibraryReadOnly {
		s.notifyMain(model.NoticeErrorClearingUndo, "当前库处于只读保护模式，删除操作已被拦截（可先从备份恢复或重新选择库）")
		return DeleteFailed
	}
	if s.IsLibraryDisconnected || s.db == nil {
		s.notifyMain(model.NoticeErrorClearingUndo, "当前库路径已失联，删除未执行；插回磁盘并点击「重新检测」后再试")
		return DeleteFailed
	}

	// 逐成员前置校验挂载归属、在线态与删除权限（Hub 模式失败关闭）
	for _, id := range members {
		if item, ok := s.ItemByID(id); ok {
			if err := s.checkItemDeletable(item); err != nil {
				s.notifyMain(model.NoticeErrorClearingUndo, err.Error())
				return DeleteFailed
			}
		}
	}

	// 组内含库内原文件或用户/旧库挂载原文件时整组一起等用户确认，绝不静默处理用户自己的文件
	for _, id := range members {
		item, ok := s.ItemByID(id)
		if !ok || !s.requiresInPlaceDeleteConfirm(item) {
			continue
		}
		s.PendingInPlaceDelete = &PendingInPlaceDelete{
			ItemID: item.ID, Title: item.Title, RelPath: item.RelativePath, MemberIDs: members,
		}
		s.notifyMain(model.NoticeInfoClearingUndo, fmt.Sprintf("这组素材含库内原文件「%s」：确认后会把整组 %d 项移入系统废纸篓（稍后可撤回）", item.Title, len(members)))
		return DeleteNeedsInPlaceConfirm
	}
	s.PendingInPlaceDelete = nil
	return s.deleteGroupNow(members, false, true)
}

// requiresInPlaceDeleteConfirm 判断删除指定条目是否必须弹二次确认卡：
// 除显式 storage='in_place' 外，Hub 模式下归属用户挂载或旧资产库挂载的所有本地原文件一律强制二次确认。
func (s *LibraryStore) requiresInPlaceDeleteConfirm(item model.AssetItem) bool {
	if item.RelativePath == "" {
		return false
	}
	if item.Storage == "in_place" {
		return true
	}
	if s.hubMode {
		if m, ok := s.MountForItem(item); ok {
			if m.Kind == model.MountKindUser || m.Kind == model.MountKindLegacyLibrary {
				return true
			}
		}
	}
	return false
}

// ConfirmPendingInPlaceDelete 用户确认后执行 in_place 删除；无待确认项时返回 DeleteFailed。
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
	// 含库内原文件成员的整组删除：确认后走同一套整组删除流程
	if len(pending.MemberIDs) > 1 {
		outcome := s.deleteGroupNow(pending.MemberIDs, false, !pending.fromNotch)
		if outcome == DeletePerformed && pending.fromNotch {
			s.notifyMain(model.NoticeClearUndoBinding, "")
		}
		return outcome
	}
	idx := slices.IndexFunc(s.baseItems, func(a model.AssetItem) bool { return a.ID == pending.ItemID })
	if idx < 0 {
		s.notifyMain(model.NoticeInfoClearingUndo, fmt.Sprintf("找不到待删除的条目「%s」，已取消", pending.Title))
		return DeleteFailed
	}
	outcome := s.deleteItemNow(idx, false, !pending.fromNotch)
	if outcome == DeletePerformed && pending.fromNotch {
		// 顶部整理撤回不进入连续撤回栈，也不能把横幅按钮绑定到更早的删除。
		s.notifyMain(model.NoticeClearUndoBinding, "")
	}
	return outcome
}

// CancelPendingInPlaceDelete 取消待确认的 in_place 删除，用户文件零改动。
func (s *LibraryStore) CancelPendingInPlaceDelete() {
	if s.PendingInPlaceDelete == nil {
		return
	}
	s.PendingInPlaceDelete = nil
	s.notifyMain(model.NoticeInfoClearingUndo, "已取消删除，库内原文件未被改动")
}

// deleteRequest 描述一次单条删除的行为开关。
type deleteRequest struct {
	fromNotch  bool
	recordUndo bool
	// quiet 为 true 时不发单条成功 / 失败提示，由调用方（整组删除）统一汇报。
	quiet bool
}

// deleteResult 是一次单条删除的结果；problem 是可直接展示的中文失败原因。
type deleteResult struct {
	snapshot *deletedSnapshot
	outcome  DeleteOutcome
	problem  string
}

// deleteItemNow 真正执行删除：先把文件移入废纸篓，再软删除数据库记录；任一步失败都保留现场。
func (s *LibraryStore) deleteItemNow(idx int, fromNotch bool, recordUndo ...bool) DeleteOutcome {
	record := len(recordUndo) == 0 || recordUndo[0]
	return s.deleteItemAt(idx, deleteRequest{fromNotch: fromNotch, recordUndo: record}).outcome
}

// deleteItemAt 是单条删除的唯一实现：单条删除与整组删除共用同一套文件 / 数据库处理；
// quiet 时不发单条提示，把失败原因交回调用方统一汇报（整组删除据此如实汇总，不吞错）。
func (s *LibraryStore) deleteItemAt(idx int, req deleteRequest) deleteResult {
	// fail 构造失败结果：现场保留语义与提示文案和既有单条删除完全一致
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
	nowMs := s.nowFn().UnixMilli()
	trashPath := ""
	var trashedAbsPath string
	fileMoved := false
	fileWasMissing := false

	var mountUID string
	var mountRoot string
	if err := s.checkItemDeletable(item); err != nil {
		return fail(err, true)
	}
	if m, hasMount := s.MountForItem(item); hasMount {
		mountUID = m.UID
		mountRoot = m.RootPath
	}

	if item.RelativePath != "" {
		targetRoot, ok := s.MountRootForItem(item)
		if !ok {
			return fail(fmt.Errorf("库位置未知，无法定位文件"), true)
		}
		mountRoot = targetRoot
		absPath := filepath.Join(targetRoot, filepath.FromSlash(item.RelativePath))
		// 安全边界：只允许把挂载根或库内文件移入废纸篓。按真实路径（解析符号链接后）重新校验，
		// 链接指向目录外的文件一律拒绝。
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
				// 结果以系统调用返回为准：调用报错时不推断「文件已移动」，状态不明就中止
				if _, stillThereErr := os.Stat(absPath); stillThereErr == nil {
					return fail(fmt.Errorf("移入系统废纸篓失败: %w", trashErr), true)
				} else if os.IsNotExist(stillThereErr) {
					return fail(fmt.Errorf("移入系统废纸篓结果不明（系统报错: %v），原路径文件已消失，已中止删除且未做软删除，请到废纸篓确认文件位置", trashErr), false)
				} else {
					return fail(fmt.Errorf("移入系统废纸篓失败，且无法确认原文件状态: %v（检查错误: %v）", trashErr, stillThereErr), false)
				}
			}
			fileMoved = true
			if path == "" {
				// 系统调用成功但未返回废纸篓路径：如实提示，撤回只能恢复条目信息
				s.notifyMain(model.NoticeInfo, "文件已移入废纸篓，但系统未返回废纸篓路径，撤回将只能恢复条目信息")
			} else {
				trashPath = path
				trashedAbsPath = absPath
			}
		} else if os.IsNotExist(statErr) {
			// 文件本就不在原位（已缺失）：只做软删除，由对账处理
			fileWasMissing = true
		} else {
			return fail(fmt.Errorf("检查待删除文件失败: %w", statErr), true)
		}
	}

	if s.db != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		ds := &dbStore{db: s.db}
		if err := ds.softDeleteItem(ctx, item.ID, trashPath, nowMs); err != nil {
			// 数据库写入失败：按文件实际状态回滚或如实报告，绝不声称现场完整
			if trashPath != "" && trashedAbsPath != "" {
				if putErr := s.trash.PutBack(trashPath, trashedAbsPath); putErr != nil {
					return fail(fmt.Errorf("写入数据库失败: %w；文件回滚也失败: %v（文件仍在废纸篓: %s）", err, putErr, trashPath), false)
				}
				return fail(err, true)
			} else if fileMoved {
				return fail(fmt.Errorf("写入数据库失败: %w；文件已移入废纸篓但系统未返回路径，当前位置不明", err), false)
			} else if fileWasMissing {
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
		item: item, index: idx, relPath: item.RelativePath, trashPath: trashPath, libraryRoot: libraryRoot,
		mountUID: mountUID, mountRoot: mountRoot,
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

// deleteGroupNow 逐个删除组内成员：每条成功删除的快照打包成同一条撤回记录，一次撤回整组恢复。
// 失败的成员如实汇总进提示，已删成员仍然可撤回（绝不吞错，也不因个别失败丢掉整批）。
func (s *LibraryStore) deleteGroupNow(memberIDs []string, fromNotch bool, recordUndo bool) DeleteOutcome {
	order := make([]string, 0, len(memberIDs))
	seen := make(map[string]bool, len(memberIDs))
	for _, id := range memberIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		order = append(order, id)
	}

	snaps := make([]*deletedSnapshot, 0, len(order))
	problems := make([]string, 0, len(order))
	for _, id := range order {
		idx := slices.IndexFunc(s.baseItems, func(a model.AssetItem) bool { return a.ID == id })
		if idx < 0 {
			problems = append(problems, fmt.Sprintf("删除未完成：找不到条目「%s」", id))
			continue
		}
		res := s.deleteItemAt(idx, deleteRequest{fromNotch: fromNotch, quiet: true})
		if res.outcome != DeletePerformed {
			problem := res.problem
			if problem == "" {
				problem = "删除未完成：原因不明"
			}
			problems = append(problems, problem)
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

// deleteFailureText 组装删除失败提示：preserved 表示文件与条目是否都还在原位；
// 文件回滚失败或位置不明时不得声称「均已保留」。
func deleteFailureText(err error, preserved bool) string {
	if preserved {
		return fmt.Sprintf("删除未完成：%v（文件与条目均已保留）", err)
	}
	return fmt.Sprintf("删除未完成：%v", err)
}

// notifyDeleteFailureText 按目标界面投放一条已组装好的删除失败提示（绝不静默吞错）。
func (s *LibraryStore) notifyDeleteFailureText(text string, fromNotch bool) {
	if fromNotch {
		s.notifyNotch(model.NoticeInfo, text)
		return
	}
	s.notifyMain(model.NoticeErrorClearingUndo, text)
}

// UndoLastDelete 原样撤回最近一次删除批次：按后进先出逐个恢复该批次全部成员，
// 文件放回原相对路径（冲突加后缀），同 id、标签、备注、OCR 全部保留并重建 FTS 行。
// 单条删除批次只有 1 个快照，返回值与既有行为完全一致；整组删除批次一次调用整组恢复。
// 若批次里某个成员恢复失败，只把未恢复的快照留在栈顶（可重试），绝不静默丢弃。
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
	failures := make([]string, 0, len(batch))
	failed := make(map[*deletedSnapshot]bool, len(batch))
	// 逆序恢复：后删除的先恢复，与连续 Cmd+Z 的既有语义一致；
	// 随迭代更新 primary，使整组恢复后优先返回最靠前（封面）成员。
	for i := len(batch) - 1; i >= 0; i-- {
		snap := batch[i]
		restored, problem := s.restoreDeletedSnapshot(snap)
		if problem != "" {
			failed[snap] = true
			failures = append(failures, problem)
			continue
		}
		primary = restored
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
	case len(remaining) == len(batch):
		// 一条都没恢复：栈顶批次原样保留（快照指针不变），修好问题后可重试同一批
	default:
		s.deleteUndoStack[len(s.deleteUndoStack)-1] = deleteUndoEntry{items: remaining}
	}

	if len(failures) > 0 {
		if len(batch) == 1 {
			s.notifyMain(model.NoticeUndoFailed, "撤回未完成："+failures[0])
			return nil
		}
		s.notifyMain(model.NoticeUndoFailed, fmt.Sprintf("撤回未完成：已恢复 %d 项、%d 项未恢复（%s），未恢复项仍可再撤回",
			len(batch)-len(failures), len(failures), failures[0]))
		return primary
	}
	if len(batch) == 1 && primary != nil {
		s.notifyMain(model.NoticeUndoDone, fmt.Sprintf("已恢复「%s」", primary.Title))
		return primary
	}
	s.notifyMain(model.NoticeUndoDone, fmt.Sprintf("已恢复 %d 项", len(batch)))
	return primary
}

// restoreDeletedSnapshot 按快照恢复单条已删除条目：文件先回原位，再恢复数据库记录；
// 数据库恢复失败时把刚放回的文件重新移入废纸篓，避免留下无记录的孤儿文件。
// 返回恢复后的条目与可直接展示的失败原因（空串表示成功）。
func (s *LibraryStore) restoreDeletedSnapshot(snap *deletedSnapshot) (*model.AssetItem, string) {
	if snap.libraryRoot != s.CurrentLocation.RootPath {
		return nil, "删除记录不属于当前资产库，已中止文件恢复"
	}

	restored := cloneItem(snap.item)
	restoredAtMs := s.nowFn().UnixMilli()

	// 0. 即使没有磁盘文件（如无 trashPath 的笔记/链接），也须确认归属挂载未被移除
	if snap.mountUID != "" {
		m, ok := s.MountByUID(snap.mountUID)
		if !ok || m.State == model.MountStateRemoved {
			return nil, "目标文件夹已被移除，无法撤回该条目"
		}
	} else if s.hubMode && (snap.item.MountID > 0 || snap.item.MountUID != "") {
		m, ok := s.MountForItem(snap.item)
		if !ok || m.State == model.MountStateRemoved {
			return nil, "目标文件夹已被移除，无法撤回该条目"
		}
	}

	// 1. 文件先回原位（Hub 模式失败关闭：必须命中在线且可删写的有效挂载，绝不回退到 Hub 根）
	if snap.trashPath != "" && snap.relPath != "" {
		var targetRoot string
		if snap.mountUID != "" {
			m, ok := s.MountByUID(snap.mountUID)
			if !ok || m.State != model.MountStateOnline {
				return nil, "目标文件夹已离线或已移除，无法放回文件"
			}
			if !m.Capability.CanTrash() {
				return nil, fmt.Sprintf("目标文件夹「%s」已设为只读保护，无法放回文件", m.DisplayName)
			}
			targetRoot = m.RootPath
		} else if s.hubMode {
			m, ok := s.MountForItem(snap.item)
			if !ok || m.State != model.MountStateOnline {
				return nil, "删除快照缺少有效的在线归属文件夹，已拒绝放回文件"
			}
			if !m.Capability.CanTrash() {
				return nil, fmt.Sprintf("目标文件夹「%s」已设为只读保护，无法放回文件", m.DisplayName)
			}
			targetRoot = m.RootPath
		} else if snap.mountRoot != "" {
			targetRoot = snap.mountRoot
		} else {
			targetRoot = s.CurrentLocation.RootPath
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

	// 2. 再恢复数据库记录（清 deleted_at/trash_path、更新 rel_path、重建 FTS 行）
	if s.db != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		ds := &dbStore{db: s.db}
		if err := ds.restoreItem(ctx, restored, restored.RelativePath, restoredAtMs); err != nil {
			// 数据库恢复失败：把刚放回的文件重新移入废纸篓，避免留下无记录的孤儿文件。
			rollbackMsg := s.rollbackRestoredFile(ds, snap, restored)
			return nil, fmt.Sprintf("%v%s", err, rollbackMsg)
		}
	}

	targetIdx := min(snap.index, len(s.baseItems))
	s.baseItems = slices.Insert(s.baseItems, targetIdx, restored)
	s.invalidateSearchCache()
	cp := restored
	return &cp, ""
}

// rollbackRestoredFile 把撤回时已放回库内的文件重新移入废纸篓，并同步更新撤回快照与
// 数据库里的 trash_path（系统可能给文件改名）。返回给用户的中文补充说明。
func (s *LibraryStore) rollbackRestoredFile(ds *dbStore, snap *deletedSnapshot, restored model.AssetItem) string {
	if restored.LocalFilePath == "" {
		return ""
	}
	newTrashPath, moveErr := s.trash.MoveToTrash(restored.LocalFilePath)
	if moveErr != nil {
		return fmt.Sprintf("；文件回滚也失败: %v（文件当前在: %s）", moveErr, restored.LocalFilePath)
	}
	// 先更新内存快照，再做数据库写入；数据库写不进去时快照仍然可用。
	// 用独立的新上下文，避免沿用恢复失败时已接近超时的 ctx。
	snap.trashPath = newTrashPath
	updateCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if newTrashPath == "" {
		if dbErr := ds.updateTrashPath(updateCtx, snap.item.ID, ""); dbErr != nil {
			return fmt.Sprintf("；文件已回到废纸篓但系统未返回路径（数据库路径清理失败: %v），再次撤回只能恢复条目信息", dbErr)
		}
		return "；文件已回到废纸篓但系统未返回路径，再次撤回只能恢复条目信息"
	}
	if dbErr := ds.updateTrashPath(updateCtx, snap.item.ID, newTrashPath); dbErr != nil {
		return fmt.Sprintf("；文件已回到废纸篓: %s，但废纸篓路径未能写入数据库（%v），撤回快照已更新", newTrashPath, dbErr)
	}
	return fmt.Sprintf("；文件已回到废纸篓: %s", newTrashPath)
}

// JustCapturedUndoOutcome 描述「撤回刚收容条目」的处理结果，界面据此决定顶部面板状态。
type JustCapturedUndoOutcome int

const (
	// JustCapturedUndoIgnored 条目不存在，未做任何处理。
	JustCapturedUndoIgnored JustCapturedUndoOutcome = iota
	// JustCapturedUndoPerformed 已撤除成功。
	JustCapturedUndoPerformed
	// JustCapturedUndoNeedsConfirm 是库内原文件，已挂起待确认删除。
	JustCapturedUndoNeedsConfirm
	// JustCapturedUndoFailed 撤回未执行（只读保护或删除流程失败）。
	JustCapturedUndoFailed
)

// UndoJustCapturedItem 在顶部整理小条点击「撤回」时立刻撤除刚收容条目：
// 文件条目同样完整撤回（库内副本或原文件进废纸篓），随后清空一步撤回快照。
func (s *LibraryStore) UndoJustCapturedItem(id string) JustCapturedUndoOutcome {
	idx := slices.IndexFunc(s.baseItems, func(a model.AssetItem) bool { return a.ID == id })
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

	if outcome := s.deleteItemNow(idx, true, false); outcome != DeletePerformed {
		return JustCapturedUndoFailed
	}
	s.notifyMain(model.NoticeClearUndoBinding, "")
	s.notifyNotch(model.NoticeInfo, fmt.Sprintf("已撤回刚收容的「%s」", item.Title))
	return JustCapturedUndoPerformed
}

// MARK: - 内部辅助函数

// mutateItem 修改内存条目并同步写库（只读/离线时拦截写入；写库失败时回滚内存副本绝不伪装成功）。
func (s *LibraryStore) mutateItem(id string, update func(*model.AssetItem)) {
	for i := range s.baseItems {
		if s.baseItems[i].ID == id {
			if s.IsLibraryReadOnly {
				s.notifyMain(model.NoticeError, "当前库处于只读保护模式，编辑操作已被拦截（可先从备份恢复或重新选择库）")
				return
			}
			if s.IsLibraryDisconnected || s.db == nil {
				s.notifyMain(model.NoticeError, "当前库路径已失联，编辑未保存；插回磁盘并点击「重新检测」后再试")
				return
			}
			if err := s.checkItemMetadataWritable(s.baseItems[i]); err != nil {
				s.notifyMain(model.NoticeError, err.Error())
				return
			}
			candidate := cloneItem(s.baseItems[i])
			update(&candidate)
			candidate.UpdatedAt = s.nowFn()
			if s.db != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				ds := &dbStore{db: s.db}
				if err := ds.updateItemMutable(ctx, candidate); err != nil {
					s.reportStoreError(err, false)
					return
				}
			}
			s.baseItems[i] = candidate
			s.invalidateSearchCache()
			return
		}
	}
}

func cloneItem(a model.AssetItem) model.AssetItem {
	cp := a
	if len(a.Tags) > 0 {
		cp.Tags = slices.Clone(a.Tags)
	}
	if len(a.AIOutputs) > 0 {
		cp.AIOutputs = slices.Clone(a.AIOutputs)
	}
	return cp
}
