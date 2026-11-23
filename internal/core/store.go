package core

import (
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

type deletedSnapshot struct {
	item  AssetItem
	index int
}

// LibraryStore 驱动 UI 原型全链路：路径引导、刘海状态机、瀑布流检索、检查器编辑与异常态演练。
type LibraryStore struct {
	// 库路径与引导状态
	CurrentLocation              *LibraryLocation
	IsDemoLibrary                bool
	RecentLocations              []LibraryLocation
	IsLibraryDisconnected        bool
	DisconnectedPathText         string
	PendingNonEmptyConfirmPath   string
	PendingNonEmptyItemCount     int
	OnboardingErrorMessage       string
	ShowOnboardingWindow         bool

	// 资产与筛选状态
	baseItems             []AssetItem
	relinkedInAnomalyIDs  map[string]bool
	SidebarFilter         SidebarFilter
	SearchQuery           string
	NotchSearchQuery      string
	NotchFilterUntagged   bool
	SelectedItemID        string
	IsInspectorVisible    bool
	IsSidebarCollapsed    bool
	QuickLookItemID       string
	AnomalyMode           PrototypeAnomalyMode

	// 顶部刘海状态机
	NotchState              NotchPresentationState
	IsNotchPinned           bool
	IsNotchSearchExpanded   bool
	IsNotchQuickTextOpen    bool
	NotchStatusHint         string
	MainBannerToast         string
	lastDeleted             *deletedSnapshot

	nextID int
}

// NewLibraryStore 初始化状态仓库；startWithDemo 为 true 时直接加载示例体验库。
func NewLibraryStore(startWithDemo bool) *LibraryStore {
	s := &LibraryStore{
		relinkedInAnomalyIDs: make(map[string]bool),
		SidebarFilter:        SidebarFilter{Kind: FilterAll},
		IsInspectorVisible:   true,
		AnomalyMode:          AnomalyNone,
		NotchState:           NotchPresentationState{Kind: NotchCollapsed},
		nextID:               100,
	}
	if startWithDemo {
		items := SampleItems(time.Now())
		s.baseItems = items
		s.IsDemoLibrary = true
		s.ShowOnboardingWindow = false
		if len(items) > 0 {
			s.SelectedItemID = items[0].ID
		}
	} else {
		s.ShowOnboardingWindow = true
	}
	return s
}

// HasActiveLibrary 表示是否已绑定本地文件夹或进入示例体验库。
func (s *LibraryStore) HasActiveLibrary() bool {
	return s.IsDemoLibrary || s.CurrentLocation != nil
}

// LibraryDisplayName 返回界面展示的库名称。
func (s *LibraryStore) LibraryDisplayName() string {
	if s.IsDemoLibrary {
		return "示例体验库"
	}
	if s.CurrentLocation != nil {
		return s.CurrentLocation.DisplayName()
	}
	return "未选择资产库"
}

// LibraryPathSubtitle 返回界面展示的路径副标题。
func (s *LibraryStore) LibraryPathSubtitle() string {
	if s.IsDemoLibrary {
		return "内存示例模式（未写入本地磁盘）"
	}
	if s.CurrentLocation != nil {
		return s.CurrentLocation.RootPath
	}
	return "尚未绑定文件夹"
}

// HasUndoableDelete 表示是否可撤回最近一次删除操作。
func (s *LibraryStore) HasUndoableDelete() bool {
	return s.lastDeleted != nil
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
				cp.FileHealth = FileHealth{
					Missing:              true,
					ExpectedRelativePath: fmt.Sprintf("files/2026-11/%s.png", cp.Title),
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

// FilteredItems 返回主窗口经过侧边栏和搜索框过滤后的结果。
func (s *LibraryStore) FilteredItems() []AssetItem {
	all := s.Items()
	out := make([]AssetItem, 0, len(all))
	for _, item := range all {
		if s.matchesSidebarFilter(item) && MatchesQuery(item, s.SearchQuery) {
			out = append(out, item)
		}
	}
	return out
}

// NotchFilteredItems 返回刘海操作盘展示的最近或筛选结果。
func (s *LibraryStore) NotchFilteredItems() []AssetItem {
	all := s.Items()
	out := make([]AssetItem, 0, len(all))
	for _, item := range all {
		if s.NotchFilterUntagged && !item.IsUntagged() {
			continue
		}
		if MatchesQuery(item, s.NotchSearchQuery) {
			out = append(out, item)
		}
	}
	return out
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

// MatchesQuery 执行多关键词 AND 检索（覆盖标题、备注、标签、来源链接与图片 OCR 正文）。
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

func (s *LibraryStore) matchesSidebarFilter(item AssetItem) bool {
	switch s.SidebarFilter.Kind {
	case FilterAll:
		return true
	case FilterUntagged:
		return item.IsUntagged()
	case FilterByKind:
		return item.Kind == s.SidebarFilter.AssetKind
	case FilterByTag:
		return slices.Contains(item.Tags, s.SidebarFilter.Tag)
	default:
		return true
	}
}

// MARK: - 目录引导与切库

// OpenDemoLibrary 切入内置 10 条示例灵感体验库。
func (s *LibraryStore) OpenDemoLibrary() {
	s.AnomalyMode = AnomalyNone
	s.IsLibraryDisconnected = false
	s.DisconnectedPathText = ""
	s.PendingNonEmptyConfirmPath = ""
	s.PendingNonEmptyItemCount = 0
	s.OnboardingErrorMessage = ""
	s.CurrentLocation = nil
	s.IsDemoLibrary = true
	s.baseItems = SampleItems(time.Now())
	s.SidebarFilter = SidebarFilter{Kind: FilterAll}
	s.SearchQuery = ""
	if len(s.baseItems) > 0 {
		s.SelectedItemID = s.baseItems[0].ID
	}
	s.ShowOnboardingWindow = false
	s.MainBannerToast = "已进入示例体验库：可随时拖入本机图片或点击左上角切回本地文件夹"
}

// SelectDirectory 校验并绑定指定本地文件夹；非空非库目录在未二次确认前暂停并弹出提示。
func (s *LibraryStore) SelectDirectory(rawPath string, allowNonEmptyDirectly bool) bool {
	res := ValidateDirectory(rawPath)
	s.OnboardingErrorMessage = ""

	switch res.Kind {
	case DirectoryExistingLibrary:
		s.bindLocation(res.Location, false)
		return true

	case DirectoryEmpty:
		if err := PrepareLibraryStructure(res.Location); err != nil {
			s.OnboardingErrorMessage = fmt.Sprintf("创建目录结构失败：%v", err)
			return false
		}
		s.bindLocation(res.Location, true)
		return true

	case DirectoryNonEmptyNonLibrary:
		if allowNonEmptyDirectly {
			if err := PrepareLibraryStructure(res.Location); err != nil {
				s.OnboardingErrorMessage = fmt.Sprintf("初始化库目录失败：%v", err)
				return false
			}
			s.bindLocation(res.Location, false)
			return true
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

// LoadSampleItemsIntoCurrentLibrary 向当前空库灌入 10 条示例灵感素材。
func (s *LibraryStore) LoadSampleItemsIntoCurrentLibrary() {
	s.AnomalyMode = AnomalyNone
	s.baseItems = SampleItems(time.Now())
	if len(s.baseItems) > 0 {
		s.SelectedItemID = s.baseItems[0].ID
	}
	s.SidebarFilter = SidebarFilter{Kind: FilterAll}
	s.MainBannerToast = "已填充 10 条示例灵感资产"
}

func (s *LibraryStore) bindLocation(loc LibraryLocation, isBrandNewEmpty bool) {
	s.AnomalyMode = AnomalyNone
	s.IsLibraryDisconnected = false
	s.DisconnectedPathText = ""
	s.PendingNonEmptyConfirmPath = ""
	s.PendingNonEmptyItemCount = 0
	s.OnboardingErrorMessage = ""

	cp := loc
	s.CurrentLocation = &cp
	s.IsDemoLibrary = false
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

	if isBrandNewEmpty {
		s.baseItems = nil
		s.SelectedItemID = ""
		s.MainBannerToast = fmt.Sprintf("已挂载全新空库：%s（可拖入文件或点空态按钮先体验示例）", loc.DisplayName())
	} else {
		discovered := s.scanExistingImages(loc)
		if len(discovered) == 0 {
			s.baseItems = SampleItems(time.Now())
		} else {
			s.baseItems = discovered
		}
		if len(s.baseItems) > 0 {
			s.SelectedItemID = s.baseItems[0].ID
		}
		s.MainBannerToast = fmt.Sprintf("已挂载资产库：%s", loc.DisplayName())
	}
}

func (s *LibraryStore) scanExistingImages(loc LibraryLocation) []AssetItem {
	var collected []AssetItem
	_ = filepath.WalkDir(loc.FilesDirPath(), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		if !isSupportedImageExt(filepath.Ext(path)) {
			return nil
		}
		if item, ok := s.makeFileAssetItem(path); ok {
			collected = append(collected, item)
		}
		if len(collected) >= 24 {
			return filepath.SkipAll
		}
		return nil
	})
	return collected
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
func (s *LibraryStore) IngestFiles(paths []string, fromNotch bool) []AssetItem {
	if !s.ensureLibraryReady(fromNotch) {
		return nil
	}

	var created []AssetItem
	skipped := 0
	for _, p := range paths {
		if item, ok := s.makeFileAssetItem(p); ok {
			created = append(created, item)
		} else {
			skipped++
		}
	}

	if len(created) == 0 {
		msg := "未发现有效文件（已跳过文件夹、失效路径或 0 字节空文件），未创建空卡片"
		if fromNotch {
			s.NotchStatusHint = msg
			if s.NotchState.Kind == NotchDropTarget {
				s.NotchState = NotchPresentationState{Kind: NotchExpanded}
			}
		} else {
			s.MainBannerToast = msg
		}
		return nil
	}

	if s.AnomalyMode == AnomalyEmptyLibrary {
		s.AnomalyMode = AnomalyNone
	}

	// 新收容项排在最前
	s.baseItems = append(created, s.baseItems...)
	latest := created[0]
	s.SelectedItemID = latest.ID
	s.SidebarFilter = SidebarFilter{Kind: FilterAll}

	if skipped > 0 {
		msg := fmt.Sprintf("已收容 %d 项，自动跳过 %d 个无效项", len(created), skipped)
		if fromNotch {
			s.NotchStatusHint = msg
		} else {
			s.MainBannerToast = msg
		}
	} else {
		msg := fmt.Sprintf("已收容：%s", latest.Title)
		if len(created) > 1 {
			msg = fmt.Sprintf("已批量收容 %d 项素材", len(created))
		}
		if fromNotch {
			s.NotchStatusHint = ""
		} else {
			s.MainBannerToast = msg
		}
	}

	if fromNotch {
		s.IsNotchQuickTextOpen = false
		s.NotchState = NotchPresentationState{Kind: NotchOrganizeToast, OrganizeItemID: latest.ID}
	}
	return created
}

// IngestTextOrURL 收容纯文本、Prompt 或 http/https 网页链接；空白直接拒绝。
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

	if s.AnomalyMode == AnomalyEmptyLibrary {
		s.AnomalyMode = AnomalyNone
	}

	now := time.Now()
	var item AssetItem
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
			ID:              s.genID(),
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
	} else {
		firstLine := trimmed
		if idx := strings.IndexAny(trimmed, "\r\n"); idx >= 0 {
			firstLine = strings.TrimSpace(trimmed[:idx])
		}
		title := truncateRunes(firstLine, 28)
		kb := max(1, len(trimmed)/1024)
		item = AssetItem{
			ID:              s.genID(),
			Title:           title,
			Kind:            AssetKindText,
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
	}

	s.baseItems = append([]AssetItem{item}, s.baseItems...)
	s.SelectedItemID = item.ID
	s.SidebarFilter = SidebarFilter{Kind: FilterAll}

	if fromNotch {
		s.IsNotchQuickTextOpen = false
		s.NotchStatusHint = ""
		s.NotchState = NotchPresentationState{Kind: NotchOrganizeToast, OrganizeItemID: item.ID}
	} else {
		s.MainBannerToast = "已收容：" + item.Title
	}
	return &item
}

// IngestClipboardContent 处理系统剪贴板读取结果（优先文件/截图路径，其次文本/链接；空则温和提示）。
func (s *LibraryStore) IngestClipboardContent(text string, filePaths []string, fromNotch bool) *AssetItem {
	if !s.ensureLibraryReady(fromNotch) {
		return nil
	}

	if len(filePaths) > 0 {
		if created := s.IngestFiles(filePaths, fromNotch); len(created) > 0 {
			cp := created[0]
			return &cp
		}
	}

	if strings.TrimSpace(text) != "" {
		return s.IngestTextOrURL(text, fromNotch)
	}

	msg := "剪贴板里现在没有可收容的图片、文字或链接"
	if fromNotch {
		s.NotchStatusHint = msg
	} else {
		s.MainBannerToast = msg
	}
	return nil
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

// MARK: - 编辑、重连、删除与撤回

func (s *LibraryStore) UpdateTitle(id, title string) {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return
	}
	s.mutateItem(id, func(item *AssetItem) {
		item.Title = trimmed
	})
}

func (s *LibraryStore) UpdateNote(id, note string) {
	s.mutateItem(id, func(item *AssetItem) {
		item.Note = note
	})
}

func (s *LibraryStore) UpdateSourceURL(id, rawURL string) {
	s.mutateItem(id, func(item *AssetItem) {
		item.SourceURL = strings.TrimSpace(rawURL)
	})
}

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
	s.MainBannerToast = "已重新关联原文件：" + filepath.Base(newPath)
	return true
}

// DeleteItem 删除指定条目并保留一步撤回快照。
func (s *LibraryStore) DeleteItem(id string) {
	idx := slices.IndexFunc(s.baseItems, func(a AssetItem) bool { return a.ID == id })
	if idx < 0 {
		return
	}
	removed := s.baseItems[idx]
	s.baseItems = slices.Delete(s.baseItems, idx, idx+1)
	s.lastDeleted = &deletedSnapshot{item: removed, index: idx}

	if s.SelectedItemID == id {
		if len(s.baseItems) == 0 {
			s.SelectedItemID = ""
		} else {
			nextIdx := min(idx, len(s.baseItems)-1)
			s.SelectedItemID = s.baseItems[nextIdx].ID
		}
	}
	if s.QuickLookItemID == id {
		s.QuickLookItemID = ""
	}
	if s.NotchState.Kind == NotchOrganizeToast && s.NotchState.OrganizeItemID == id {
		s.NotchState = NotchPresentationState{Kind: NotchExpanded}
	}
	s.MainBannerToast = fmt.Sprintf("已移除「%s」", removed.Title)
}

// UndoLastDelete 撤回上一次删除操作。
func (s *LibraryStore) UndoLastDelete() *AssetItem {
	if s.lastDeleted == nil {
		return nil
	}
	snap := s.lastDeleted
	s.lastDeleted = nil

	targetIdx := min(snap.index, len(s.baseItems))
	s.baseItems = slices.Insert(s.baseItems, targetIdx, snap.item)
	s.SelectedItemID = snap.item.ID
	s.MainBannerToast = fmt.Sprintf("已恢复「%s」", snap.item.Title)
	cp := snap.item
	return &cp
}

// UndoJustCapturedItem 在刘海整理小条点击「撤回」时立刻撤除刚收容条目。
func (s *LibraryStore) UndoJustCapturedItem(id string) {
	idx := slices.IndexFunc(s.baseItems, func(a AssetItem) bool { return a.ID == id })
	if idx < 0 {
		return
	}
	removed := s.baseItems[idx]
	s.baseItems = slices.Delete(s.baseItems, idx, idx+1)
	s.lastDeleted = nil
	if s.SelectedItemID == id {
		if len(s.baseItems) > 0 {
			s.SelectedItemID = s.baseItems[0].ID
		} else {
			s.SelectedItemID = ""
		}
	}
	s.NotchState = NotchPresentationState{Kind: NotchExpanded}
	s.NotchStatusHint = fmt.Sprintf("已撤回刚收容的「%s」", removed.Title)
}

// MARK: - 刘海状态机控制

func (s *LibraryStore) ExpandNotch() {
	if !s.HasActiveLibrary() {
		s.ShowOnboardingWindow = true
		s.NotchStatusHint = "请先选择或体验一个资产库"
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

func (s *LibraryStore) genID() string {
	s.nextID++
	return fmt.Sprintf("A-%d-%d", time.Now().UnixNano(), s.nextID)
}

func (s *LibraryStore) mutateItem(id string, update func(*AssetItem)) {
	for i := range s.baseItems {
		if s.baseItems[i].ID == id {
			update(&s.baseItems[i])
			s.baseItems[i].UpdatedAt = time.Now()
			return
		}
	}
}

func (s *LibraryStore) makeFileAssetItem(rawPath string) (AssetItem, bool) {
	info, err := os.Stat(rawPath)
	if err != nil || info.IsDir() || info.Size() <= 0 {
		return AssetItem{}, false
	}

	ext := strings.ToLower(filepath.Ext(rawPath))
	base := filepath.Base(rawPath)
	title := strings.TrimSuffix(base, filepath.Ext(base))
	if title == "" {
		title = base
	}
	sizeText := formatByteCount(info.Size())
	now := time.Now()

	if isSupportedImageExt(ext) {
		aspect, dims := readImageDimensions(rawPath)
		if aspect <= 0 {
			aspect = 1.28
		}
		if dims == "" {
			dims = "本地图片"
		}
		return AssetItem{
			ID:              s.genID(),
			Title:           title,
			Kind:            AssetKindImage,
			Note:            "本机拖入图片：" + base,
			OCR:             OCRStatus{Kind: OCRStatusReady, Text: fmt.Sprintf("待 Swift Vision Helper 识字（原型态：%s）", base)},
			AspectRatio:     aspect,
			DimensionsText:  dims,
			FileSizeText:    sizeText,
			LocalFilePath:   rawPath,
			MockVisualStyle: StyleWarmPhotography,
			AccentHex:       "#0D9384",
			CreatedAt:       now,
			UpdatedAt:       now,
		}, true
	}

	noteText := "本机文件：" + rawPath
	if isReadableTextExt(ext) && info.Size() <= 512*1024 {
		if b, err := os.ReadFile(rawPath); err == nil {
			noteText = truncateRunes(string(b), 600)
		}
	}

	extLabel := strings.ToUpper(strings.TrimPrefix(ext, "."))
	if extLabel == "" {
		extLabel = "本地文档"
	}
	return AssetItem{
		ID:              s.genID(),
		Title:           base,
		Kind:            AssetKindText,
		Note:            noteText,
		SourceURL:       rawPath,
		OCR:             OCRStatus{Kind: OCRStatusNotApplicable},
		AspectRatio:     1.24,
		DimensionsText:  extLabel,
		FileSizeText:    sizeText,
		LocalFilePath:   rawPath,
		MockVisualStyle: StyleCodeSnippetShot,
		AccentHex:       "#059669",
		CreatedAt:       now,
		UpdatedAt:       now,
	}, true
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

func isSupportedImageExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".png", ".jpg", ".jpeg", ".webp", ".heic", ".heif", ".tiff", ".tif", ".gif", ".bmp":
		return true
	default:
		return false
	}
}

func isReadableTextExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".txt", ".md", ".markdown", ".json", ".swift", ".go", ".py", ".ts", ".js", ".csv":
		return true
	default:
		return false
	}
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
