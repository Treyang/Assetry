package core

import (
	"context"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/plugins/sqlite"
)

type deletedSnapshot struct {
	item        AssetItem
	index       int
	relPath     string
	trashPath   string
	libraryRoot string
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
type PendingInPlaceDelete struct {
	ItemID    string
	Title     string
	RelPath   string
	fromNotch bool
}

// itemRecord 汇总一条 items 行的全部落库列值（AssetItem 之外的字段）。
type itemRecord struct {
	item       AssetItem
	storage    string // 'managed' | 'in_place' | ''（link/note）
	relPath    string
	name       string
	ext        string
	size       int64
	mtime      int64
	sha256     string
	sourcePath string
	url        string
	body       string
	ocrText    string
}

// DatabaseCorruptState 描述数据库损坏待处理状态与可用的恢复手段。
type DatabaseCorruptState struct {
	IsActive         bool
	ErrorText        string
	LatestBackupPath string
	ReadOnlyMode     bool
}

// LibraryStore 驱动真实本地库全链路：路径引导、SQLite 持久化、刘海状态机、瀑布流检索与检查器编辑。
type LibraryStore struct {
	// 库路径与引导状态
	CurrentLocation            *LibraryLocation
	RecentLocations            []LibraryLocation
	IsLibraryReadOnly          bool
	IsLibraryDisconnected      bool
	DisconnectedPathText       string
	PendingNonEmptyConfirmPath string
	PendingNonEmptyItemCount   int
	OnboardingErrorMessage     string
	ShowOnboardingWindow       bool
	CorruptState               DatabaseCorruptState

	// 资产与筛选状态
	baseItems            []AssetItem
	relinkedInAnomalyIDs map[string]bool
	SidebarFilter        SidebarFilter
	SearchQuery          string
	NotchSearchQuery     string
	NotchFilterUntagged  bool
	SelectedItemID       string
	IsInspectorVisible   bool
	IsSidebarCollapsed   bool
	QuickLookItemID      string
	AnomalyMode          PrototypeAnomalyMode

	// 顶部刘海状态机
	NotchState            NotchPresentationState
	IsNotchPinned         bool
	IsNotchSearchExpanded bool
	IsNotchQuickTextOpen  bool
	NotchStatusHint       string
	MainBannerToast       string
	bannerUndoToast       string
	deleteUndoStack       []*deletedSnapshot
	// PendingInPlaceDelete 为等待用户确认的库内原文件删除（非 nil 时界面需展示确认提示）。
	PendingInPlaceDelete *PendingInPlaceDelete

	// SQLite 连接、废纸篓适配器与可注入时钟
	db                      *sqlite.DB
	nowFn                   func() time.Time
	trash                   TrashService
	lastManagedCopyStrategy string

	// S3 搜索缓存：key 为 query+filter+revision，任何写路径通过 invalidateSearchCache 失效
	searchCache    map[string][]AssetItem
	searchRevision int64

	// S4 OCR 调度：client 可注入替身，timeout 默认 30s
	ocrClient  OCRClient
	ocrTimeout time.Duration

	// S5 缩略图调度：client 可注入替身，timeout 默认 30s（复用 OCRClient 接口与 Helper 协议）
	thumbClient  OCRClient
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
}

// NewLibraryStore 初始化状态仓库（不再有示例体验库入口）。
func NewLibraryStore() *LibraryStore {
	return &LibraryStore{
		relinkedInAnomalyIDs: make(map[string]bool),
		SidebarFilter:        SidebarFilter{Kind: FilterAll},
		IsInspectorVisible:   true,
		AnomalyMode:          AnomalyNone,
		NotchState:           NotchPresentationState{Kind: NotchCollapsed},
		nowFn:                time.Now,
		ShowOnboardingWindow: true,
		trash:                systemTrashService{},
		ocrTimeout:           30 * time.Second,
		itemRevisions:        make(map[string]int64),
		thumbInflight:        make(map[string]int64),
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
func (s *LibraryStore) invalidateSearchCache() {
	s.searchRevision++
	s.searchCache = nil
}

// SetTrashService 替换废纸篓实现（单测注入临时目录实现，保证不碰真实系统废纸篓）；nil 恢复系统实现。
func (s *LibraryStore) SetTrashService(trash TrashService) {
	if trash == nil {
		s.trash = systemTrashService{}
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

// clearDeleteUndoState 清除仅属于当前库会话的撤回与待确认删除状态。
func (s *LibraryStore) clearDeleteUndoState() {
	s.deleteUndoStack = nil
	s.bannerUndoToast = ""
	s.PendingInPlaceDelete = nil
}

// lastDeleted 返回后进先出撤回栈顶的快照；没有删除记录时返回 nil。
func (s *LibraryStore) lastDeleted() *deletedSnapshot {
	if len(s.deleteUndoStack) == 0 {
		return nil
	}
	return s.deleteUndoStack[len(s.deleteUndoStack)-1]
}

// CanUndoFromBanner 表示主窗口底部提示条当前是否应显示「撤回」按钮：
// 仅当存在可撤回的最近删除、未处于 in_place 删除待确认态，且当前提示条文案就是该次删除/撤回流程所产生时才返回 true。
func (s *LibraryStore) CanUndoFromBanner() bool {
	return s.lastDeleted() != nil &&
		s.PendingInPlaceDelete == nil &&
		s.MainBannerToast != "" &&
		s.MainBannerToast == s.bannerUndoToast
}

// Items 根据当前异常演练开关投影出可见资产列表（不破坏底层 baseItems）。
func (s *LibraryStore) Items() []AssetItem {
	switch s.AnomalyMode {
	case AnomalyEmptyLibrary:
		return nil
	case AnomalyMissingFiles:
		out := make([]AssetItem, len(s.baseItems))
		remaining := 2
		for i, item := range s.baseItems {
			cp := cloneItem(item)
			if cp.Kind == AssetKindImage && remaining > 0 && !s.relinkedInAnomalyIDs[cp.ID] {
				remaining--
				expectedRel := "files/" + cp.Title + ".png"
				if s.CurrentLocation != nil && cp.LocalFilePath != "" {
					expectedRel = relPathFromRoot(*s.CurrentLocation, cp.LocalFilePath)
				}
				cp.FileHealth = FileHealth{
					Missing:              true,
					ExpectedRelativePath: expectedRel,
				}
			}
			out[i] = cp
		}
		return out
	case AnomalyOCRProcessing:
		out := make([]AssetItem, len(s.baseItems))
		remaining := 2
		for i, item := range s.baseItems {
			cp := cloneItem(item)
			if cp.Kind == AssetKindImage && remaining > 0 {
				remaining--
				cp.OCR = OCRStatus{Kind: OCRStatusProcessing}
			}
			out[i] = cp
		}
		return out
	default:
		out := make([]AssetItem, len(s.baseItems))
		for i, item := range s.baseItems {
			out[i] = cloneItem(item)
		}
		return out
	}
}

// FilteredItems 返回主窗口经过侧边栏和搜索框过滤后的结果（有关键词时走 SQLite FTS5）。
func (s *LibraryStore) FilteredItems() []AssetItem {
	return s.filterItems(s.SearchQuery, s.SidebarFilter, false)
}

// NotchFilteredItems 返回刘海操作盘展示的最近或筛选结果（有关键词时走 SQLite FTS5）。
func (s *LibraryStore) NotchFilteredItems() []AssetItem {
	return s.filterItems(s.NotchSearchQuery, SidebarFilter{Kind: FilterAll}, s.NotchFilterUntagged)
}

// filterItems 组合「搜索词 + 侧栏筛选 + 未打标开关」过滤：
// 有关键词时用 FTS5 命中集合（已按 created_at DESC, id DESC 排好），空关键词保持内存投影顺序。
func (s *LibraryStore) filterItems(query string, filter SidebarFilter, untaggedOnly bool) []AssetItem {
	keywords := strings.Fields(strings.TrimSpace(query))
	source := s.Items()
	if len(keywords) > 0 {
		source = s.searchMatches(keywords)
	}
	out := make([]AssetItem, 0, len(source))
	for _, item := range source {
		if untaggedOnly && !item.IsUntagged() {
			continue
		}
		if s.matchesSidebarFilter(item, filter) {
			out = append(out, cloneItem(item))
		}
	}
	return out
}

// searchMatches 返回命中关键词的条目；异常演练态下沿用 Items() 的展示投影（缺失文件/OCR 处理中等）。
func (s *LibraryStore) searchMatches(keywords []string) []AssetItem {
	hits := s.searchHits(keywords)
	if s.AnomalyMode == AnomalyNone {
		return hits
	}
	projected := make(map[string]AssetItem, len(hits))
	for _, item := range s.Items() {
		projected[item.ID] = item
	}
	out := make([]AssetItem, 0, len(hits))
	for _, hit := range hits {
		if shown, ok := projected[hit.ID]; ok {
			out = append(out, shown)
		}
	}
	return out
}

// searchHits 返回 FTS5 命中条目（按 created_at DESC, id DESC），按查询词缓存到下次写库失效。
func (s *LibraryStore) searchHits(keywords []string) []AssetItem {
	key := s.searchCacheKey(strings.Join(keywords, " "))
	if items, ok := s.searchCache[key]; ok {
		return items
	}
	items := s.runSearch(keywords, key)
	if s.searchCache == nil {
		s.searchCache = make(map[string][]AssetItem)
	}
	s.searchCache[key] = items
	return items
}

// searchCacheKey 生成搜索缓存键：写库修订号 + 查询词（写库后 revision 前进，旧键自然失效）。
func (s *LibraryStore) searchCacheKey(query string) string {
	return fmt.Sprintf("%d\x00%s", s.searchRevision, query)
}

// runSearch 执行一次真实检索：有数据库时走 FTS5，否则或 FTS 异常时退回内存 MatchesQuery。
func (s *LibraryStore) runSearch(keywords []string, cacheKey string) []AssetItem {
	if s.db == nil || s.CurrentLocation == nil {
		return s.memorySearch(keywords)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ds := &dbStore{db: s.db}
	items, err := ds.ftsSearchItems(ctx, keywords, *s.CurrentLocation)
	if err != nil {
		s.reportSearchError(err, cacheKey)
		return s.memorySearch(keywords)
	}
	for i := range items {
		s.decorateLoadedItem(&items[i])
	}
	return items
}

// memorySearch 是无可用数据库或 FTS 异常时的内存兜底检索（语义与 MatchesQuery 一致）。
func (s *LibraryStore) memorySearch(keywords []string) []AssetItem {
	query := strings.Join(keywords, " ")
	out := make([]AssetItem, 0, len(s.baseItems))
	for _, item := range s.Items() {
		if MatchesQuery(item, query) {
			out = append(out, item)
		}
	}
	return out
}

// reportSearchError 告知用户本次检索没走全文索引，同一查询词在同一写库修订内只提示一次（避免每帧重绘反复刷屏）。
func (s *LibraryStore) reportSearchError(err error, cacheKey string) {
	marker := "error\x00" + cacheKey
	if s.searchCache == nil {
		s.searchCache = make(map[string][]AssetItem)
	}
	if _, reported := s.searchCache[marker]; reported {
		return
	}
	s.searchCache[marker] = []AssetItem{}
	s.MainBannerToast = fmt.Sprintf("全文索引检索失败：%v（本次退回逐条匹配，结果可能更慢）", err)
}

// SelectedItem 返回当前选中条目；无选中或不在视图池中返回 nil。
func (s *LibraryStore) SelectedItem() *AssetItem {
	if s.SelectedItemID == "" {
		return nil
	}
	for _, item := range s.Items() {
		if item.ID == s.SelectedItemID {
			cp := item
			return &cp
		}
	}
	return nil
}

// QuickLookItem 返回 Quick Look 悬浮大图对应的条目。
func (s *LibraryStore) QuickLookItem() *AssetItem {
	if s.QuickLookItemID == "" {
		return nil
	}
	for _, item := range s.Items() {
		if item.ID == s.QuickLookItemID {
			cp := item
			return &cp
		}
	}
	return nil
}

// ActiveOrganizeItem 返回整理小条对应的刚收容条目。
func (s *LibraryStore) ActiveOrganizeItem() *AssetItem {
	if s.NotchState.Kind != NotchOrganizeToast || s.NotchState.OrganizeItemID == "" {
		return nil
	}
	for _, item := range s.Items() {
		if item.ID == s.NotchState.OrganizeItemID {
			cp := item
			return &cp
		}
	}
	return nil
}

// AllTagsWithCounts 返回按频次降序、名称升序排列的标签统计。
func (s *LibraryStore) AllTagsWithCounts() []TagCount {
	counts := make(map[string]int)
	for _, item := range s.Items() {
		for _, tag := range item.Tags {
			counts[tag]++
		}
	}
	out := make([]TagCount, 0, len(counts))
	for tag, cnt := range counts {
		out = append(out, TagCount{Tag: tag, Count: cnt})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return strings.ToLower(out[i].Tag) < strings.ToLower(out[j].Tag)
	})
	return out
}

// TotalCount 返回当前视图池总条数。
func (s *LibraryStore) TotalCount() int {
	return len(s.Items())
}

// UntaggedCount 返回当前未打标条目数。
func (s *LibraryStore) UntaggedCount() int {
	cnt := 0
	for _, item := range s.Items() {
		if item.IsUntagged() {
			cnt++
		}
	}
	return cnt
}

// CountForKind 返回指定类型的资产数量。
func (s *LibraryStore) CountForKind(kind AssetKind) int {
	cnt := 0
	for _, item := range s.Items() {
		if item.Kind == kind {
			cnt++
		}
	}
	return cnt
}

// MatchesQuery 执行多关键词 AND 检索（覆盖标题、备注、标签、来源链接与 OCR 正文）。
func MatchesQuery(item AssetItem, query string) bool {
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

func (s *LibraryStore) matchesSidebarFilter(item AssetItem, filter SidebarFilter) bool {
	switch filter.Kind {
	case FilterAll:
		return true
	case FilterUntagged:
		return item.IsUntagged()
	case FilterByKind:
		return item.Kind == filter.AssetKind
	case FilterByTag:
		return slices.Contains(item.Tags, filter.Tag)
	default:
		return true
	}
}

// MARK: - 目录引导与切库

// SelectDirectory 校验并绑定指定本地文件夹；非空非库目录在未二次确认前暂停并弹出提示。
func (s *LibraryStore) SelectDirectory(rawPath string, allowNonEmptyDirectly bool) bool {
	res := ValidateDirectory(rawPath)
	s.OnboardingErrorMessage = ""

	switch res.Kind {
	case DirectoryExistingLibrary:
		return s.mountLocation(res.Location)

	case DirectoryEmpty:
		if err := PrepareLibraryStructure(res.Location); err != nil {
			s.OnboardingErrorMessage = fmt.Sprintf("创建目录结构失败：%v", err)
			return false
		}
		return s.mountLocation(res.Location)

	case DirectoryNonEmptyNonLibrary:
		if allowNonEmptyDirectly {
			if err := PrepareLibraryStructure(res.Location); err != nil {
				s.OnboardingErrorMessage = fmt.Sprintf("初始化库目录失败：%v", err)
				return false
			}
			return s.mountLocation(res.Location)
		}
		s.PendingNonEmptyConfirmPath = res.Location.RootPath
		s.PendingNonEmptyItemCount = res.ItemCount
		return false

	case DirectoryUnreadableOrUnwritable:
		s.OnboardingErrorMessage = fmt.Sprintf("目录「%s」为只读或无写入权限，无法读写 assetry.sqlite，请重新选择或授予可写权限。", filepath.Base(res.RawPath))
		return false

	case DirectoryMissing:
		s.OnboardingErrorMessage = fmt.Sprintf("找不到目录「%s」，请确认硬盘已连接或重新选择文件夹。", res.RawPath)
		return false

	case DirectoryNotADirectory:
		s.OnboardingErrorMessage = fmt.Sprintf("「%s」是单个文件而不是文件夹，请选择文件夹。", filepath.Base(res.RawPath))
		return false

	default:
		return false
	}
}

// mountLocation 挂载库：打开（或新建）数据库、迁移、备份并载入条目。
func (s *LibraryStore) mountLocation(loc LibraryLocation) bool {
	// 无论新库能否打开，都不能让旧库撤回快照或待确认删除跟随 CurrentLocation 进入新库。
	s.clearDeleteUndoState()
	s.AnomalyMode = AnomalyNone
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

	filtered := make([]LibraryLocation, 0, len(s.RecentLocations)+1)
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
	s.SelectedItemID = ""
	if items, err := s.loadItems(); err != nil {
		s.MainBannerToast = fmt.Sprintf("读取库内条目失败：%v", err)
	} else {
		s.baseItems = items
		if len(items) > 0 {
			s.SelectedItemID = items[0].ID
		}
	}
	if s.MainBannerToast == "" {
		s.MainBannerToast = fmt.Sprintf("已挂载资产库：%s", loc.DisplayName())
	}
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
	loc := *s.CurrentLocation
	if err := PrepareLibraryStructure(loc); err != nil {
		return err
	}
	dbPath := loc.DatabasePath()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	_, statErr := os.Stat(dbPath)
	isNew := statErr != nil && os.IsNotExist(statErr)
	if !isNew {
		if err := preflightExistingSQLiteHeader(dbPath); err != nil {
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
		if ok, msg := quickCheck(ctx, db); !ok {
			db.Close()
			s.db = nil
			return &corruptError{detail: msg}
		}
		if _, _, err := BackupDatabaseOnOpen(loc, s.nowFn()); err != nil {
			// 备份失败不阻断使用，但必须如实提示
			s.MainBannerToast = fmt.Sprintf("今日备份未完成：%v", err)
		} else if err := PruneBackups(loc); err != nil {
			s.MainBannerToast = fmt.Sprintf("清理旧备份未完成：%v", err)
		}
	}

	if err := applyConnectionPragmas(ctx, db); err != nil {
		db.Close()
		s.db = nil
		return err
	}
	if err := MigrateDatabase(ctx, db); err != nil {
		db.Close()
		s.db = nil
		return err
	}

	// 可写打开：每次启动清空 tmp 残留（只碰 .assetry/tmp/）
	if err := CleanTmpDir(loc); err != nil {
		db.Close()
		s.db = nil
		return err
	}
	// 可写打开成功：上次进程遗留的 processing 任务放回 pending（队列以 SQLite 为准，失败时方法自带横幅提示）
	s.ResetInterruptedOCR()
	s.ResetInterruptedThumb()
	return nil
}

// corruptError 标记数据库损坏（区别于权限/加载失败等普通错误）。
type corruptError struct {
	detail string
}

func (e *corruptError) Error() string {
	return fmt.Sprintf("数据库损坏: %s", e.detail)
}

// handleDatabaseOpenFailure 数据库打开失败时的统一处置：暴露损坏待处理状态。
func (s *LibraryStore) handleDatabaseOpenFailure(loc LibraryLocation, err error) {
	s.CorruptState = DatabaseCorruptState{
		IsActive:         true,
		ErrorText:        err.Error(),
		LatestBackupPath: LatestBackup(loc),
		ReadOnlyMode:     false,
	}
	s.baseItems = nil
	s.SelectedItemID = ""
	s.invalidateSearchCache()
	s.MainBannerToast = ""
	s.ShowOnboardingWindow = true
}

// RestoreFromLatestBackup 从最近备份恢复主库（坏文件先改名留存），随后重新挂载校验。
func (s *LibraryStore) RestoreFromLatestBackup() bool {
	if s.CurrentLocation == nil {
		return false
	}
	loc := *s.CurrentLocation
	if err := RestoreFromBackup(loc, s.nowFn()); err != nil {
		s.CorruptState.ErrorText = fmt.Sprintf("从备份恢复失败：%v", err)
		return false
	}
	// 恢复后重新挂载
	s.CorruptState = DatabaseCorruptState{}
	s.invalidateSearchCache()
	if err := s.openDatabase(); err != nil {
		s.handleDatabaseOpenFailure(loc, err)
		return false
	}
	s.baseItems = nil
	if items, err := s.loadItems(); err != nil {
		s.MainBannerToast = fmt.Sprintf("恢复后读取条目失败：%v", err)
	} else {
		s.baseItems = items
		if len(items) > 0 {
			s.SelectedItemID = items[0].ID
		}
	}
	s.ShowOnboardingWindow = false
	s.MainBannerToast = "已从最近每日备份恢复资产库"
	return true
}

// OpenInReadOnlyProtection 以只读保护模式尽力打开损坏库（所有写操作将被拦截）。
func (s *LibraryStore) OpenInReadOnlyProtection() bool {
	if s.CurrentLocation == nil {
		return false
	}
	loc := *s.CurrentLocation
	s.invalidateSearchCache()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	db, err := sqlite.Open(ctx, loc.DatabasePath(), sqlite.OpenOptions{ReadOnly: true, BusyTimeout: 5 * time.Second})
	if err == nil {
		ok, chkMsg := quickCheck(ctx, db)
		if ok {
			s.db = db
			s.IsLibraryReadOnly = true
			s.CorruptState = DatabaseCorruptState{}
			if items, lErr := s.loadItems(); lErr == nil {
				s.baseItems = items
				if len(items) > 0 {
					s.SelectedItemID = items[0].ID
				}
			}
			s.ShowOnboardingWindow = false
			s.MainBannerToast = "已进入只读保护模式：数据只可查看，全部写入暂被拦截"
			return true
		}
		s.CorruptState.ErrorText = fmt.Sprintf("只读校验仍未通过：%s", chkMsg)
		db.Close()
	} else {
		s.CorruptState.ErrorText = fmt.Sprintf("只读打开失败：%v", err)
	}

	// 完全打不开：空列表只读展示
	s.db = nil
	s.IsLibraryReadOnly = true
	s.CorruptState.IsActive = false
	s.baseItems = nil
	s.SelectedItemID = ""
	s.ShowOnboardingWindow = false
	s.MainBannerToast = "已进入只读保护模式：数据库暂不可读，仅可查看空列表"
	return true
}

// Close 关闭库：执行 WAL checkpoint、关闭连接并清空本次会话的撤回状态。
func (s *LibraryStore) Close() {
	s.clearDeleteUndoState()
	s.closeDatabaseQuietly()
}

// closeDatabaseQuietly 关闭数据库连接；退出前尽力 checkpoint，失败时如实返回错误信息到横幅。
func (s *LibraryStore) closeDatabaseQuietly() {
	if s.db == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if !s.IsLibraryReadOnly {
		if _, err := s.db.Query(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
			s.MainBannerToast = fmt.Sprintf("关闭前 WAL checkpoint 未完成：%v", err)
		}
	}
	if err := s.db.Close(); err != nil {
		s.MainBannerToast = fmt.Sprintf("关闭数据库连接失败：%v", err)
	}
	s.db = nil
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
	sub := RecommendedSubfolderPath(parentPath)
	loc := NewLibraryLocation(sub)
	if err := PrepareLibraryStructure(loc); err != nil {
		s.OnboardingErrorMessage = fmt.Sprintf("无法在「%s」下创建 %s：%v", filepath.Base(parentPath), RecommendedSubfolderName, err)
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
func (s *LibraryStore) loadItems() ([]AssetItem, error) {
	if s.db == nil {
		return nil, fmt.Errorf("数据库连接未建立")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ds := &dbStore{db: s.db}
	items, err := ds.loadAllItems(ctx, *s.CurrentLocation)
	if err != nil {
		return nil, err
	}
	// 重新加载即视为数据整体刷新：清空搜索缓存，避免旧库/旧数据的命中残留
	s.invalidateSearchCache()
	for i := range items {
		s.decorateLoadedItem(&items[i])
	}
	return items, nil
}

// MARK: - 原型异常演练模式

// ApplyAnomalyMode 切换异常演练态，始终保护底层 baseItems 不被破坏。
func (s *LibraryStore) ApplyAnomalyMode(mode PrototypeAnomalyMode) {
	s.AnomalyMode = mode
	clear(s.relinkedInAnomalyIDs)

	switch mode {
	case AnomalyNone:
		s.IsLibraryDisconnected = false
		s.DisconnectedPathText = ""
		s.OnboardingErrorMessage = ""
		s.MainBannerToast = "已恢复正常视图状态"

	case AnomalyEmptyLibrary:
		s.IsLibraryDisconnected = false
		s.OnboardingErrorMessage = ""
		s.SelectedItemID = ""
		s.QuickLookItemID = ""
		s.MainBannerToast = "正在演练「空库空态」：切回正常状态即可还原"

	case AnomalyDisconnectedLibrary:
		s.IsLibraryDisconnected = true
		if s.CurrentLocation != nil {
			s.DisconnectedPathText = s.CurrentLocation.RootPath
		} else {
			s.DisconnectedPathText = "/Volumes/Samsung-T7/assetry-vault"
		}
		s.MainBannerToast = "正在演练「外接盘失联」：绝不静默覆盖或另建空库"

	case AnomalyPermissionDenied:
		s.IsLibraryDisconnected = false
		s.OnboardingErrorMessage = "模拟异常：所选目录「/System/Library/ReadOnly」为只读权限，无法写入 assetry.sqlite，请重新选择或授权可写目录。"
		s.ShowOnboardingWindow = true

	case AnomalyMissingFiles:
		s.IsLibraryDisconnected = false
		s.OnboardingErrorMessage = ""
		for _, item := range s.Items() {
			if item.FileHealth.Missing {
				s.SelectedItemID = item.ID
				break
			}
		}
		s.MainBannerToast = "正在演练「原文件缺失」：已保留备注与 OCR 文字，可在右侧检查器点重连"

	case AnomalyOCRProcessing:
		s.IsLibraryDisconnected = false
		s.OnboardingErrorMessage = ""
		for _, item := range s.Items() {
			if item.OCR.Kind == OCRStatusProcessing {
				s.SelectedItemID = item.ID
				break
			}
		}
		s.MainBannerToast = "正在演练「OCR 识别中」：顶部卡片显示后台识别徽标"
	}
}

// MARK: - 收容输入（文件 / 文本与链接 / 剪贴板）

// IngestFiles 收容本机文件；自动跳过目录、缺失路径与 0 字节文件。
// 库外文件复制进 files/（临时目录 → fsync → 原子改名，冲突生成「名 (2).ext」）；库内文件原地索引。
func (s *LibraryStore) IngestFiles(paths []string, fromNotch bool) []AssetItem {
	if !s.ensureLibraryReady(fromNotch) {
		return nil
	}

	var created []AssetItem
	skipped := 0
	for _, p := range paths {
		item, ok, err := s.ingestOneFile(p)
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
		if s.MainBannerToast == "" && s.NotchStatusHint == "" {
			if fromNotch {
				s.NotchStatusHint = skipMsg
				if s.NotchState.Kind == NotchDropTarget {
					s.NotchState = NotchPresentationState{Kind: NotchExpanded}
				}
			} else {
				s.MainBannerToast = skipMsg
			}
		} else if fromNotch && s.NotchStatusHint == "" {
			s.NotchStatusHint = skipMsg
		} else if !fromNotch && s.MainBannerToast == "" {
			s.MainBannerToast = skipMsg
		}
		return nil
	}

	if s.AnomalyMode == AnomalyEmptyLibrary {
		s.AnomalyMode = AnomalyNone
	}

	latest := created[0]
	s.SelectedItemID = latest.ID
	s.SidebarFilter = SidebarFilter{Kind: FilterAll}

	msg := fmt.Sprintf("已收容：%s", latest.Title)
	if len(created) > 1 {
		msg = fmt.Sprintf("已批量收容 %d 项素材", len(created))
	}
	if skipped > 0 {
		msg = fmt.Sprintf("已收容 %d 项，自动跳过 %d 个无效项", len(created), skipped)
	}
	if fromNotch {
		s.NotchStatusHint = ""
		s.IsNotchQuickTextOpen = false
		s.NotchState = NotchPresentationState{Kind: NotchOrganizeToast, OrganizeItemID: latest.ID}
	} else {
		s.MainBannerToast = msg
	}
	return created
}

// ingestOneFile 收容单个文件；返回 (条目, 是否有效, 错误)。
func (s *LibraryStore) ingestOneFile(rawPath string) (AssetItem, bool, error) {
	absPath, err := filepath.Abs(rawPath)
	if err != nil {
		return AssetItem{}, false, nil
	}
	info, err := os.Stat(absPath)
	if err != nil || info.IsDir() || info.Size() <= 0 {
		return AssetItem{}, false, nil
	}
	if s.IsLibraryReadOnly {
		return AssetItem{}, false, fmt.Errorf("当前库处于只读保护模式，无法收容新文件（可先从备份恢复或重新选择库）")
	}

	loc := *s.CurrentLocation
	ext := strings.ToLower(filepath.Ext(absPath))
	base := filepath.Base(absPath)
	title := strings.TrimSuffix(base, filepath.Ext(base))
	if title == "" {
		title = base
	}

	kind := AssetKindFromFileExt(ext)

	// 库内文件：in_place 原地索引，不复制、不改动用户原文件。
	// 是否在库内按解析符号链接后的真实路径判断：链接指向库外的文件按库外文件托管复制。
	within, withinErr := RealPathWithinLibrary(loc, absPath)
	if withinErr != nil {
		return AssetItem{}, false, fmt.Errorf("校验文件真实位置失败: %w", withinErr)
	}
	if within {
		item, err := s.buildFileItemForDB(absPath, base, ext, kind, title, info)
		if err != nil {
			return AssetItem{}, false, err
		}
		sum, err := sha256File(absPath)
		if err != nil {
			return AssetItem{}, false, fmt.Errorf("计算原地索引文件 sha256 失败: %w", err)
		}
		rec := itemRecordFor(item, "in_place", relPathFromRoot(loc, absPath), title, ext, info, absPath, "", extractBodyForKind(kind, absPath, info))
		rec.sha256 = sum
		saved, err := s.insertItemRecord(rec)
		if err != nil {
			return AssetItem{}, false, err
		}
		return saved, true, nil
	}

	// 库外文件：tmp -> fsync -> 独占落位到 files/<目标名>。
	// 同名判定以文件系统自己为准（大小写、NFC/NFD 规范化形式都由内核按卷规则比较）：
	// 目标已存在就失败并换下一个「名 (N).ext」后缀，绝不覆盖已有文件。
	stagedPath := filepath.Join(loc.TmpDirPath(), fmt.Sprintf("ingest-%d.tmp", s.nowFn().UnixNano()))
	strategy, err := cloneOrCopyFile(absPath, stagedPath)
	if err != nil {
		return AssetItem{}, false, fmt.Errorf("复制文件入库失败: %w", err)
	}
	targetName, err := placeStagedFile(loc, stagedPath, base)
	if err != nil {
		return AssetItem{}, false, removeResidual(stagedPath, err)
	}
	targetPath := filepath.Join(loc.FilesDirPath(), targetName)
	s.lastManagedCopyStrategy = strategy

	sum, err := sha256File(targetPath)
	if err != nil {
		return AssetItem{}, false, removeResidual(targetPath, fmt.Errorf("计算入库文件 sha256 失败: %w", err))
	}
	item, err := s.buildFileItemForDB(targetPath, targetName, ext, kind, title, info)
	if err != nil {
		// 数据库侧构造失败：清理刚复制进 files/ 的新副本，不留孤儿文件
		return AssetItem{}, false, removeResidual(targetPath, err)
	}
	rec := itemRecordFor(item, "managed", filepath.ToSlash(filepath.Join("files", targetName)), title, ext, info, absPath, "", extractBodyForKind(kind, absPath, info))
	rec.sha256 = sum
	saved, err := s.insertItemRecord(rec)
	if err != nil {
		// 数据库写入失败：清理刚复制进 files/ 的新副本，绝不改删库外原文件
		return AssetItem{}, false, removeResidual(targetPath, err)
	}
	return saved, true, nil
}

// insertItemRecord 把 itemRecord 落库并同步进内存视图。
func (s *LibraryStore) insertItemRecord(rec itemRecord) (AssetItem, error) {
	if s.db == nil {
		return AssetItem{}, fmt.Errorf("数据库连接未建立，无法入库")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ds := &dbStore{db: s.db}
	saved, err := ds.insertItem(ctx, rec)
	if err != nil {
		return AssetItem{}, err
	}
	// 新条目分配版本号：后续对账识别到内容变化时会拿到严格更大的值
	s.bumpItemRevision(saved.ID)
	s.baseItems = append([]AssetItem{saved}, s.baseItems...)
	s.invalidateSearchCache()
	return saved, nil
}

// itemRecordFor 组装 itemRecord；info 为 nil（纯文本/链接条目）时 size 与 mtime 归零。
func itemRecordFor(item AssetItem, storage, relPath, name, ext string, info os.FileInfo, sourcePath, url, body string) itemRecord {
	var size int64
	var mtime int64
	if info != nil {
		size = info.Size()
		mtime = info.ModTime().UnixMilli()
	}
	return itemRecord{
		item:       item,
		storage:    storage,
		relPath:    relPath,
		name:       name,
		ext:        ext,
		size:       size,
		mtime:      mtime,
		sourcePath: sourcePath,
		url:        url,
		body:       body,
	}
}

// resolveManagedTargetName 在 files/ 下为外部文件解析目标名：大小写不敏感判重，冲突生成「名 (2).ext」。
func resolveManagedTargetName(loc LibraryLocation, originalName string) (string, error) {
	full, err := resolveAvailablePath(loc.FilesDirPath(), originalName)
	if err != nil {
		return "", err
	}
	return filepath.Base(full), nil
}

// relPathFromRoot 计算库内路径相对库根的 POSIX 风格相对路径。
func relPathFromRoot(loc LibraryLocation, path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	rel, err := filepath.Rel(loc.RootPath, abs)
	if err != nil {
		return path
	}
	return filepath.ToSlash(rel)
}

// extractBodyForKind 为文本类资产抽取正文（收容/重连等「新建条目」路径使用）。
// 读取失败时退化为空串：这些路径本来就没有旧正文可掉，且调用方另有入库错误上报；
// 对账这种「要用新正文覆盖旧索引」的场景必须改用 readBodyForKind，绝不能悄悄写空正文。
func extractBodyForKind(kind AssetKind, path string, info os.FileInfo) string {
	body, _ := readBodyForKind(kind, path)
	return body
}

// readBodyForKind 为文本类资产抽取正文：读取前 256 KB（按 UTF-8 边界截断），HTML 先去标签再截断。
// 非文本类返回空正文与 nil 错误（确实没有正文）；文本类读取失败必须返回错误，
// 由调用方决定中止（对账）而不是拿空串当「这个文件没内容」。
func readBodyForKind(kind AssetKind, path string) (string, error) {
	if !isSearchableTextKind(kind) {
		return "", nil
	}
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("打开文件失败: %w", err)
	}
	defer f.Close()
	const maxBodyBytes = 256 * 1024
	if kind == AssetKindWeb {
		// HTML 必须先从完整原文去标签，再截断可见正文；否则原始 256 KB
		// 之后的正文不会入索引，截断在标签内部时还会丢弃截入的可见文字。
		b, err := io.ReadAll(f)
		if err != nil {
			return "", fmt.Errorf("读取文件失败: %w", err)
		}
		text := stripHTMLTags(string(b))
		return truncateUTF8Bytes([]byte(text), maxBodyBytes), nil
	}
	// 普通文本和代码只读取前 256 KB，多留 4 字节余量避免切断 UTF-8 字符。
	b, err := io.ReadAll(io.LimitReader(f, maxBodyBytes+4))
	if err != nil {
		return "", fmt.Errorf("读取文件失败: %w", err)
	}
	return truncateUTF8Bytes(b, maxBodyBytes), nil
}

// truncateUTF8Bytes 把字节串截断到不超过 max，且不切断末尾的 UTF-8 多字节字符。
func truncateUTF8Bytes(b []byte, max int) string {
	if len(b) <= max {
		return string(b)
	}
	cut := b[:max]
	// 回退到合法 UTF-8 边界（最多回退 3 字节）
	for len(cut) > 0 && !utf8.Valid(cut) {
		cut = cut[:len(cut)-1]
	}
	return string(cut)
}

// isSearchableTextKind 判定哪些类型的正文会进入搜索。
func isSearchableTextKind(kind AssetKind) bool {
	switch kind {
	case AssetKindText, AssetKindCode, AssetKindWeb:
		return true
	default:
		return false
	}
}

// stripHTMLTags 粗粒度去除 HTML 标签（仅用于搜索正文，不追求 DOM 级正确）。
func stripHTMLTags(s string) string {
	var b strings.Builder
	depth := 0
	for _, r := range s {
		if r == '<' {
			depth++
			continue
		}
		if r == '>' && depth > 0 {
			depth--
			continue
		}
		if depth == 0 {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// buildFileItemForDB 为落库构造文件类 AssetItem 展示字段。
func (s *LibraryStore) buildFileItemForDB(path, base, ext string, kind AssetKind, title string, info os.FileInfo) (AssetItem, error) {
	sizeText := formatByteCount(info.Size())
	now := s.nowFn()

	item := AssetItem{
		Title:          title,
		Kind:           kind,
		AspectRatio:    1.24,
		DimensionsText: strings.ToUpper(strings.TrimPrefix(ext, ".")),
		FileSizeText:   sizeText,
		LocalFilePath:  path,
		AccentHex:      accentForKind(kind),
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	switch kind {
	case AssetKindImage:
		aspect, dims := readImageDimensions(path)
		if aspect <= 0 {
			aspect = 1.28
		}
		if dims == "" {
			dims = "本地图片"
		}
		item.AspectRatio = aspect
		item.DimensionsText = dims
		item.MockVisualStyle = StyleWarmPhotography
		// S1 真实落库：新入库图片一律 pending，等 Swift Vision Helper 识别
		item.OCR = OCRStatus{Kind: OCRStatusPending}
		item.ThumbStatus = OCRStatusPending
	default:
		if item.DimensionsText == "" {
			item.DimensionsText = "本地文件"
		}
		item.MockVisualStyle = StyleCodeSnippetShot
		item.OCR = OCRStatus{Kind: OCRStatusNotApplicable}
		item.ThumbStatus = OCRStatusNotApplicable
	}
	return item, nil
}

// accentForKind 按类型挑选卡片强调色。
func accentForKind(kind AssetKind) string {
	switch kind {
	case AssetKindImage:
		return "#0D9384"
	case AssetKindVideo:
		return "#7C3AED"
	case AssetKindAudio:
		return "#DB2777"
	case AssetKindPDF:
		return "#DC2626"
	case AssetKindDoc:
		return "#2563EB"
	case AssetKindCode:
		return "#059669"
	case AssetKindWeb:
		return "#0284C7"
	case AssetKindArchive:
		return "#D97706"
	default:
		return "#475569"
	}
}

// decorateLoadedItem 为从库中读出的条目回填展示字段。
func (s *LibraryStore) decorateLoadedItem(item *AssetItem) {
	if item.LocalFilePath == "" || item.DimensionsText != "" || item.FileSizeText != "" {
		// 已有展示信息（重开恢复时尺寸等字段从 DB 重建）
	}
	if item.MockVisualStyle == "" {
		item.MockVisualStyle = styleForKind(item.Kind)
	}
	if item.AccentHex == "" {
		item.AccentHex = accentForKind(item.Kind)
	}
	if item.AspectRatio <= 0 {
		item.AspectRatio = 1.24
	}
	if item.OCR.Kind == "" {
		item.OCR.Kind = OCRStatusNotApplicable
	}
}

// styleForKind 按类型挑选视觉样式。
func styleForKind(kind AssetKind) MockVisualStyle {
	switch kind {
	case AssetKindImage:
		return StyleWarmPhotography
	case AssetKindText, AssetKindNote:
		return StyleTypographicQuote
	case AssetKindLink, AssetKindWeb:
		return StyleUIWireframe
	default:
		return StyleCodeSnippetShot
	}
}

// IngestTextOrURL 收容纯文本、Prompt 或 http/https 网页链接；空白直接拒绝。
// 文本片段写 kind = 'note'（内容落 body 与 note）；链接写 kind = 'link'（URL 落 url）。
func (s *LibraryStore) IngestTextOrURL(rawText string, fromNotch bool) *AssetItem {
	if !s.ensureLibraryReady(fromNotch) {
		return nil
	}

	trimmed := strings.TrimSpace(rawText)
	if trimmed == "" {
		msg := "输入内容为空，未创建空白卡片"
		if fromNotch {
			s.NotchStatusHint = msg
		} else {
			s.MainBannerToast = msg
		}
		return nil
	}
	if s.IsLibraryReadOnly {
		s.reportStoreError(fmt.Errorf("当前库处于只读保护模式，无法收容新内容（可先从备份恢复或重新选择库）"), fromNotch)
		return nil
	}

	if s.AnomalyMode == AnomalyEmptyLibrary {
		s.AnomalyMode = AnomalyNone
	}

	now := s.nowFn()
	var item AssetItem
	var rec itemRecord
	if parsed, ok := parseHTTPURL(trimmed); ok {
		host := parsed.Host
		if host == "" {
			host = "网页链接"
		}
		tail := filepath.Base(parsed.Path)
		title := host
		if tail != "" && tail != "/" && tail != "." {
			title = host + " · " + tail
		}
		item = AssetItem{
			Title:           truncateRunes(title, 48),
			Kind:            AssetKindLink,
			Note:            trimmed,
			SourceURL:       parsed.String(),
			OCR:             OCRStatus{Kind: OCRStatusNotApplicable},
			AspectRatio:     1.38,
			DimensionsText:  "网页书签",
			FileSizeText:    "—",
			MockVisualStyle: StyleUIWireframe,
			AccentHex:       "#0284C7",
			CreatedAt:       now,
			UpdatedAt:       now,
		}
		rec = itemRecordFor(item, "", "", item.Title, "", nil, "", parsed.String(), "")
	} else {
		firstLine := trimmed
		if idx := strings.IndexAny(trimmed, "\r\n"); idx >= 0 {
			firstLine = strings.TrimSpace(trimmed[:idx])
		}
		title := truncateRunes(firstLine, 28)
		kb := max(1, len(trimmed)/1024)
		item = AssetItem{
			Title:           title,
			Kind:            AssetKindNote,
			Note:            trimmed,
			OCR:             OCRStatus{Kind: OCRStatusNotApplicable},
			AspectRatio:     1.18,
			DimensionsText:  fmt.Sprintf("%d 字", utf8.RuneCountInString(trimmed)),
			FileSizeText:    fmt.Sprintf("%d KB", kb),
			MockVisualStyle: StyleTypographicQuote,
			AccentHex:       "#0D9384",
			CreatedAt:       now,
			UpdatedAt:       now,
		}
		// 文本片段：storage 与 rel_path 为 NULL，内容同时落 body 与 note
		rec = itemRecordFor(item, "", "", item.Title, "", nil, "", "", trimmed)
	}

	saved, err := s.insertItemRecord(rec)
	if err != nil {
		s.reportStoreError(err, fromNotch)
		return nil
	}

	s.SelectedItemID = saved.ID
	s.SidebarFilter = SidebarFilter{Kind: FilterAll}

	if fromNotch {
		s.IsNotchQuickTextOpen = false
		s.NotchStatusHint = ""
		s.NotchState = NotchPresentationState{Kind: NotchOrganizeToast, OrganizeItemID: saved.ID}
	} else {
		s.MainBannerToast = "已收容：" + saved.Title
	}
	return &saved
}

// IngestClipboardContent 处理系统剪贴板读取结果（优先文件/截图路径，其次文本/链接；空则温和提示）。
func (s *LibraryStore) IngestClipboardContent(text string, filePaths []string, fromNotch bool) *AssetItem {
	return s.IngestClipboard(ClipboardPayload{Text: text, FilePaths: filePaths}, fromNotch)
}

func (s *LibraryStore) ensureLibraryReady(fromNotch bool) bool {
	if !s.HasActiveLibrary() {
		s.ShowOnboardingWindow = true
		msg := "请先选定一个文件夹作为资产库，再开始收集内容"
		if fromNotch {
			s.NotchStatusHint = msg
			s.NotchState = NotchPresentationState{Kind: NotchCollapsed}
		} else {
			s.OnboardingErrorMessage = msg
		}
		return false
	}
	if s.IsLibraryDisconnected {
		msg := "当前资产库路径已失联，请先重新定位目录或切换库"
		if fromNotch {
			s.NotchStatusHint = msg
		} else {
			s.MainBannerToast = msg
		}
		return false
	}
	return true
}

// reportStoreError 数据库写入报错绝不静默吞错：通过横幅/刘海状态给出中文提示。
func (s *LibraryStore) reportStoreError(err error, fromNotch bool) {
	msg := fmt.Sprintf("写入数据库失败：%v（本地数据未保存成功）", err)
	if fromNotch {
		s.NotchStatusHint = msg
		if s.NotchState.Kind == NotchDropTarget {
			s.NotchState = NotchPresentationState{Kind: NotchExpanded}
		}
	} else {
		s.MainBannerToast = msg
	}
}

// MARK: - 编辑、重连、删除与撤回

// UpdateTitle 更新标题并同步落库（含 FTS 索引重建）。
func (s *LibraryStore) UpdateTitle(id, title string) {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return
	}
	s.mutateItem(id, func(item *AssetItem) {
		item.Title = trimmed
	})
}

// UpdateNote 更新备注并同步落库（笔记类型同步刷新字数与大小规格展示）。
func (s *LibraryStore) UpdateNote(id, note string) {
	s.mutateItem(id, func(item *AssetItem) {
		item.Note = note
		if item.Kind == AssetKindNote {
			item.DimensionsText = fmt.Sprintf("%d 字", utf8.RuneCountInString(note))
			item.FileSizeText = fmt.Sprintf("%d KB", max(1, len(note)/1024))
		}
	})
}

// UpdateSourceURL 更新来源 URL 并同步落库。
func (s *LibraryStore) UpdateSourceURL(id, rawURL string) {
	s.mutateItem(id, func(item *AssetItem) {
		item.SourceURL = strings.TrimSpace(rawURL)
	})
}

// AddTag 为条目追加标签并同步落库（大小写不敏感去重）。
func (s *LibraryStore) AddTag(id, rawTag string) {
	clean := strings.TrimSpace(strings.TrimPrefix(rawTag, "#"))
	if clean == "" {
		return
	}
	s.mutateItem(id, func(item *AssetItem) {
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
	s.mutateItem(id, func(item *AssetItem) {
		item.Tags = slices.DeleteFunc(item.Tags, func(v string) bool { return v == tag })
	})
	if s.SidebarFilter.Kind == FilterByTag {
		stillExists := false
		for _, item := range s.Items() {
			if slices.Contains(item.Tags, s.SidebarFilter.Tag) {
				stillExists = true
				break
			}
		}
		if !stillExists {
			s.SidebarFilter = SidebarFilter{Kind: FilterAll}
		}
	}
}

// SetItemOCR 写入条目 OCR 状态、错误、尝试次数与正文（含 FTS 索引重建），供 OCR 队列/重试调用。
func (s *LibraryStore) SetItemOCR(id string, ocr OCRStatus) error {
	if s.IsLibraryReadOnly {
		s.MainBannerToast = "当前库处于只读保护模式，OCR 状态写入已被拦截"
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

// RelinkMissingFile 为原文件缺失条目重新关联本地文件。
func (s *LibraryStore) RelinkMissingFile(id, newPath string) bool {
	info, err := os.Stat(newPath)
	if err != nil || info.IsDir() {
		s.MainBannerToast = "所选文件不存在或是一个文件夹，无法重连"
		return false
	}
	s.relinkedInAnomalyIDs[id] = true
	aspect, dims := readImageDimensions(newPath)
	sizeText := formatByteCount(info.Size())

	s.mutateItem(id, func(item *AssetItem) {
		item.LocalFilePath = newPath
		item.FileHealth = FileHealth{}
		if aspect > 0 {
			item.AspectRatio = aspect
		}
		if dims != "" {
			item.DimensionsText = dims
		}
		item.FileSizeText = sizeText
	})
	// 重连换了条目指向的文件：在飞的缩略图结果必须作废
	s.bumpItemRevision(id)
	s.MainBannerToast = "已重新关联原文件：" + filepath.Base(newPath)
	return true
}

// DeleteItem 请求删除指定条目：
//   - managed 文件：把库内副本移入系统废纸篓，写 deleted_at / trash_path，删 FTS 行，保留一步撤回；
//   - in_place 文件：删掉的是用户自己的文件，先返回 DeleteNeedsInPlaceConfirm，确认后再执行；
//   - link / note：只做软删除，不落文件。
func (s *LibraryStore) DeleteItem(id string) DeleteOutcome {
	idx := slices.IndexFunc(s.baseItems, func(a AssetItem) bool { return a.ID == id })
	if idx < 0 {
		return DeleteFailed
	}
	item := s.baseItems[idx]

	if s.IsLibraryReadOnly {
		s.bannerUndoToast = ""
		s.MainBannerToast = "当前库处于只读保护模式，删除操作已被拦截（可先从备份恢复或重新选择库）"
		return DeleteFailed
	}

	// in_place 条目删除的是用户自己的文件：必须二次确认，绝不静默处理；
	// 待确认期间清空横幅撤回绑定，避免提示条把上一次别的删除的「撤回」挂在本次确认文案旁边。
	if item.Storage == "in_place" && item.RelativePath != "" {
		s.PendingInPlaceDelete = &PendingInPlaceDelete{ItemID: item.ID, Title: item.Title, RelPath: item.RelativePath}
		s.bannerUndoToast = ""
		s.MainBannerToast = fmt.Sprintf("「%s」是库内原文件：确认后会把该文件移入系统废纸篓（稍后可撤回）", item.Title)
		return DeleteNeedsInPlaceConfirm
	}
	s.PendingInPlaceDelete = nil
	return s.deleteItemNow(idx, false)
}

// ConfirmPendingInPlaceDelete 用户确认后执行 in_place 删除；无待确认项时返回 DeleteFailed。
func (s *LibraryStore) ConfirmPendingInPlaceDelete() DeleteOutcome {
	pending := s.PendingInPlaceDelete
	if pending == nil {
		return DeleteFailed
	}
	s.PendingInPlaceDelete = nil
	idx := slices.IndexFunc(s.baseItems, func(a AssetItem) bool { return a.ID == pending.ItemID })
	if idx < 0 {
		s.bannerUndoToast = ""
		s.MainBannerToast = fmt.Sprintf("找不到待删除的条目「%s」，已取消", pending.Title)
		return DeleteFailed
	}
	outcome := s.deleteItemNow(idx, false, !pending.fromNotch)
	if outcome == DeletePerformed && pending.fromNotch {
		// 刘海整理撤回不进入连续撤回栈，也不能把横幅按钮绑定到更早的删除。
		s.bannerUndoToast = ""
	}
	return outcome
}

// CancelPendingInPlaceDelete 取消待确认的 in_place 删除，用户文件零改动。
func (s *LibraryStore) CancelPendingInPlaceDelete() {
	if s.PendingInPlaceDelete == nil {
		return
	}
	s.PendingInPlaceDelete = nil
	s.bannerUndoToast = ""
	s.MainBannerToast = "已取消删除，库内原文件未被改动"
}

// deleteItemNow 真正执行删除：先把文件移入废纸篓，再软删除数据库记录；任一步失败都保留现场。
func (s *LibraryStore) deleteItemNow(idx int, fromNotch bool, recordUndo ...bool) DeleteOutcome {
	item := s.baseItems[idx]
	nowMs := s.nowFn().UnixMilli()
	trashPath := ""
	var trashedAbsPath string
	fileMoved := false
	fileWasMissing := false

	if item.RelativePath != "" {
		if s.CurrentLocation == nil {
			s.reportDeleteFailure(fmt.Errorf("库位置未知，无法定位文件"), true, fromNotch)
			return DeleteFailed
		}
		absPath := filepath.Join(s.CurrentLocation.RootPath, filepath.FromSlash(item.RelativePath))
		// 安全边界：只允许把库内文件移入废纸篓。按真实路径（解析符号链接后）重新校验，
		// 链接指向库外的文件一律拒绝。
		within, withinErr := RealPathWithinLibrary(*s.CurrentLocation, absPath)
		if withinErr != nil {
			s.reportDeleteFailure(fmt.Errorf("无法确认文件真实位置，已拒绝删除: %w", withinErr), true, fromNotch)
			return DeleteFailed
		}
		if !within {
			s.reportDeleteFailure(fmt.Errorf("文件真实路径在库外（可能是符号链接），已拒绝删除: %s", absPath), true, fromNotch)
			return DeleteFailed
		}
		if _, statErr := os.Stat(absPath); statErr == nil {
			path, trashErr := s.trash.MoveToTrash(absPath)
			if trashErr != nil {
				// 结果以系统调用返回为准：调用报错时不推断「文件已移动」，状态不明就中止
				if _, stillThereErr := os.Stat(absPath); stillThereErr == nil {
					s.reportDeleteFailure(fmt.Errorf("移入系统废纸篓失败: %w", trashErr), true, fromNotch)
				} else if os.IsNotExist(stillThereErr) {
					s.reportDeleteFailure(fmt.Errorf("移入系统废纸篓结果不明（系统报错: %v），原路径文件已消失，已中止删除且未做软删除，请到废纸篓确认文件位置", trashErr), false, fromNotch)
				} else {
					s.reportDeleteFailure(fmt.Errorf("移入系统废纸篓失败，且无法确认原文件状态: %v（检查错误: %v）", trashErr, stillThereErr), false, fromNotch)
				}
				return DeleteFailed
			}
			fileMoved = true
			if path == "" {
				// 系统调用成功但未返回废纸篓路径：如实提示，撤回只能恢复条目信息
				s.MainBannerToast = "文件已移入废纸篓，但系统未返回废纸篓路径，撤回将只能恢复条目信息"
			} else {
				trashPath = path
				trashedAbsPath = absPath
			}
		} else if os.IsNotExist(statErr) {
			// 文件本就不在原位（已缺失）：只做软删除，由对账处理
			fileWasMissing = true
		} else {
			s.reportDeleteFailure(fmt.Errorf("检查待删除文件失败: %w", statErr), true, fromNotch)
			return DeleteFailed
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
					s.reportDeleteFailure(fmt.Errorf("写入数据库失败: %w；文件回滚也失败: %v（文件仍在废纸篓: %s）", err, putErr, trashPath), false, fromNotch)
					return DeleteFailed
				}
				s.reportDeleteFailure(err, true, fromNotch)
			} else if fileMoved {
				s.reportDeleteFailure(fmt.Errorf("写入数据库失败: %w；文件已移入废纸篓但系统未返回路径，当前位置不明", err), false, fromNotch)
			} else if fileWasMissing {
				s.reportDeleteFailure(fmt.Errorf("写入数据库失败: %w（文件删除前就已缺失）", err), false, fromNotch)
			} else {
				s.reportDeleteFailure(err, true, fromNotch)
			}
			return DeleteFailed
		}
	}

	s.baseItems = slices.Delete(s.baseItems, idx, idx+1)
	if len(recordUndo) == 0 || recordUndo[0] {
		libraryRoot := ""
		if s.CurrentLocation != nil {
			libraryRoot = s.CurrentLocation.RootPath
		}
		s.deleteUndoStack = append(s.deleteUndoStack, &deletedSnapshot{
			item: item, index: idx, relPath: item.RelativePath, trashPath: trashPath, libraryRoot: libraryRoot,
		})
	}
	s.invalidateSearchCache()

	if s.SelectedItemID == item.ID {
		if len(s.baseItems) == 0 {
			s.SelectedItemID = ""
		} else {
			nextIdx := min(idx, len(s.baseItems)-1)
			s.SelectedItemID = s.baseItems[nextIdx].ID
		}
	}
	if s.QuickLookItemID == item.ID {
		s.QuickLookItemID = ""
	}
	if s.NotchState.Kind == NotchOrganizeToast && s.NotchState.OrganizeItemID == item.ID {
		s.NotchState = NotchPresentationState{Kind: NotchExpanded}
	}
	if s.PendingInPlaceDelete != nil && s.PendingInPlaceDelete.ItemID == item.ID {
		s.PendingInPlaceDelete = nil
	}

	msg := fmt.Sprintf("已移除「%s」", item.Title)
	if trashPath != "" {
		msg = fmt.Sprintf("已移除「%s」，文件已进系统废纸篓", item.Title)
	} else if fileMoved {
		msg = fmt.Sprintf("已移除「%s」；文件已移入废纸篓但系统未返回路径，撤回只能恢复条目信息", item.Title)
	}
	if fromNotch {
		s.NotchStatusHint = msg
	} else {
		s.MainBannerToast = msg
		s.bannerUndoToast = msg
	}
	return DeletePerformed
}

// reportDeleteFailure 把删除失败原因显式告诉用户（绝不静默吞错）。
// preserved 表示文件与条目是否都还在原位；文件回滚失败或位置不明时不得声称「均已保留」。
func (s *LibraryStore) reportDeleteFailure(err error, preserved bool, fromNotch bool) {
	msg := fmt.Sprintf("删除未完成：%v", err)
	if preserved {
		msg = fmt.Sprintf("删除未完成：%v（文件与条目均已保留）", err)
	}
	if fromNotch {
		s.NotchStatusHint = msg
		return
	}
	s.bannerUndoToast = ""
	s.MainBannerToast = msg
}

// UndoLastDelete 原样撤回最近一次删除：按后进先出逐条弹出本次启动内的删除记录，
// 文件放回原相对路径（冲突加后缀），同 id、标签、备注、OCR 全部保留并重建 FTS 行。
func (s *LibraryStore) UndoLastDelete() *AssetItem {
	snap := s.lastDeleted()
	if snap == nil {
		return nil
	}

	if s.IsLibraryReadOnly {
		s.bannerUndoToast = ""
		s.MainBannerToast = "当前库处于只读保护模式，撤回操作已被拦截（可先从备份恢复或重新选择库）"
		return nil
	}
	if s.CurrentLocation == nil || s.db == nil {
		s.MainBannerToast = "撤回未完成：当前库位置或数据库不可用，请重新打开资产库后重试"
		s.bannerUndoToast = s.MainBannerToast
		return nil
	}
	if snap.libraryRoot != s.CurrentLocation.RootPath {
		s.MainBannerToast = "撤回未完成：删除记录不属于当前资产库，已中止文件恢复"
		s.bannerUndoToast = s.MainBannerToast
		return nil
	}

	restored := cloneItem(snap.item)
	restoredAtMs := s.nowFn().UnixMilli()

	// 1. 文件先回原位（放回前校验父目录真实路径在库内；原路径被占时自动加后缀）
	if snap.trashPath != "" && snap.relPath != "" && s.CurrentLocation != nil {
		desired := filepath.Join(s.CurrentLocation.RootPath, filepath.FromSlash(snap.relPath))
		finalPath, err := restoreFileFromTrash(s.trash, *s.CurrentLocation, snap.trashPath, desired)
		if err != nil {
			s.MainBannerToast = fmt.Sprintf("撤回未完成：无法把文件从废纸篓放回（%v），条目仍为已删除", err)
			s.bannerUndoToast = s.MainBannerToast
			return nil
		}
		restored.LocalFilePath = finalPath
		restored.RelativePath = relPathFromRoot(*s.CurrentLocation, finalPath)
		restored.FileHealth = FileHealth{}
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
			s.MainBannerToast = fmt.Sprintf("撤回未完成：%v%s", err, rollbackMsg)
			s.bannerUndoToast = s.MainBannerToast
			return nil
		}
	}

	s.deleteUndoStack = s.deleteUndoStack[:len(s.deleteUndoStack)-1]
	s.bannerUndoToast = ""
	targetIdx := min(snap.index, len(s.baseItems))
	s.baseItems = slices.Insert(s.baseItems, targetIdx, restored)
	s.SelectedItemID = restored.ID
	s.invalidateSearchCache()
	s.MainBannerToast = fmt.Sprintf("已恢复「%s」", restored.Title)
	cp := restored
	return &cp
}

// rollbackRestoredFile 把撤回时已放回库内的文件重新移入废纸篓，并同步更新撤回快照与
// 数据库里的 trash_path（系统可能给文件改名）。返回给用户的中文补充说明。
func (s *LibraryStore) rollbackRestoredFile(ds *dbStore, snap *deletedSnapshot, restored AssetItem) string {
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

// UndoJustCapturedItem 在刘海整理小条点击「撤回」时立刻撤除刚收容条目：
// 文件条目同样完整撤回（库内副本或原文件进废纸篓），随后清空一步撤回快照。
func (s *LibraryStore) UndoJustCapturedItem(id string) {
	idx := slices.IndexFunc(s.baseItems, func(a AssetItem) bool { return a.ID == id })
	if idx < 0 {
		return
	}
	item := s.baseItems[idx]

	if s.IsLibraryReadOnly {
		s.NotchStatusHint = "当前库处于只读保护模式，撤回操作已被拦截"
		return
	}
	if item.Storage == "in_place" && item.RelativePath != "" {
		s.PendingInPlaceDelete = &PendingInPlaceDelete{ItemID: item.ID, Title: item.Title, RelPath: item.RelativePath, fromNotch: true}
		s.NotchStatusHint = fmt.Sprintf("「%s」是库内原文件，确认后才会移入系统废纸篓", item.Title)
		s.NotchState = NotchPresentationState{Kind: NotchExpanded}
		return
	}

	if outcome := s.deleteItemNow(idx, true, false); outcome != DeletePerformed {
		return
	}
	s.bannerUndoToast = ""
	s.NotchState = NotchPresentationState{Kind: NotchExpanded}
	s.NotchStatusHint = fmt.Sprintf("已撤回刚收容的「%s」", item.Title)
}

// MARK: - 刘海状态机控制

func (s *LibraryStore) ExpandNotch() {
	if !s.HasActiveLibrary() {
		s.ShowOnboardingWindow = true
		s.NotchStatusHint = "请先选择一个资产库"
		return
	}
	if s.NotchState.Kind == NotchOrganizeToast {
		return
	}
	s.NotchState = NotchPresentationState{Kind: NotchExpanded}
}

func (s *LibraryStore) CollapseNotchIfUnpinned() {
	if s.IsNotchPinned {
		return
	}
	s.IsNotchSearchExpanded = false
	s.IsNotchQuickTextOpen = false
	s.NotchStatusHint = ""
	s.NotchState = NotchPresentationState{Kind: NotchCollapsed}
}

func (s *LibraryStore) ForceCollapseNotch() {
	s.IsNotchPinned = false
	s.IsNotchSearchExpanded = false
	s.IsNotchQuickTextOpen = false
	s.NotchStatusHint = ""
	s.NotchState = NotchPresentationState{Kind: NotchCollapsed}
}

func (s *LibraryStore) EnterNotchDropTarget() {
	if !s.HasActiveLibrary() {
		s.ShowOnboardingWindow = true
		return
	}
	s.NotchState = NotchPresentationState{Kind: NotchDropTarget}
}

func (s *LibraryStore) ExitNotchDropTarget() {
	if s.NotchState.Kind != NotchDropTarget {
		return
	}
	if s.IsNotchPinned {
		s.NotchState = NotchPresentationState{Kind: NotchExpanded}
	} else {
		s.NotchState = NotchPresentationState{Kind: NotchCollapsed}
	}
}

func (s *LibraryStore) ToggleNotchPin() {
	s.IsNotchPinned = !s.IsNotchPinned
	if s.IsNotchPinned && s.NotchState.Kind == NotchCollapsed {
		s.NotchState = NotchPresentationState{Kind: NotchExpanded}
	}
}

func (s *LibraryStore) DismissOrganizeToast() {
	if s.NotchState.Kind == NotchOrganizeToast {
		s.NotchState = NotchPresentationState{Kind: NotchExpanded}
	}
}

// MARK: - 内部辅助函数

// mutateItem 修改内存条目并同步写库（只读保护模式下拦截写入；写库失败时回滚内存副本绝不伪装成功）。
func (s *LibraryStore) mutateItem(id string, update func(*AssetItem)) {
	for i := range s.baseItems {
		if s.baseItems[i].ID == id {
			if s.IsLibraryReadOnly {
				s.MainBannerToast = "当前库处于只读保护模式，编辑操作已被拦截（可先从备份恢复或重新选择库）"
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

func readImageDimensions(path string) (float64, string) {
	f, err := os.Open(path)
	if err != nil {
		return 0, ""
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return 0, ""
	}
	ratio := float64(cfg.Width) / float64(cfg.Height)
	ratio = min(max(ratio, 0.55), 2.1)
	return ratio, fmt.Sprintf("%d × %d", cfg.Width, cfg.Height)
}

func parseHTTPURL(raw string) (*url.URL, bool) {
	lower := strings.ToLower(raw)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return nil, false
	}
	if strings.ContainsAny(raw, " \t\r\n") {
		return nil, false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, false
	}
	return u, true
}

func formatByteCount(b int64) string {
	if b < 1024 {
		return fmt.Sprintf("%d B", b)
	}
	kb := float64(b) / 1024.0
	if kb < 1024 {
		return fmt.Sprintf("%.0f KB", kb)
	}
	return fmt.Sprintf("%.1f MB", kb/1024.0)
}

func truncateRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	return string(r[:maxRunes]) + "…"
}

func cloneItem(a AssetItem) AssetItem {
	cp := a
	if len(a.Tags) > 0 {
		cp.Tags = slices.Clone(a.Tags)
	}
	return cp
}
