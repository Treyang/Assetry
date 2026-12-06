package appui

import (
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"assetry/internal/core"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
)

// NotchStateKind 表示屏幕顶部悬浮操作盘的状态机阶段。
type NotchStateKind int

const (
	NotchCollapsed NotchStateKind = iota
	NotchExpanded
	NotchDropTarget
	NotchOrganizeToast
)

// NotchPresentationState 保存顶部面板当前状态与整理小条关联的资产 ID。
type NotchPresentationState struct {
	Kind           NotchStateKind
	OrganizeItemID string
}

// PrototypeAnomalyMode 是原型期专用的异常边界演练开关。
type PrototypeAnomalyMode string

const (
	AnomalyNone                PrototypeAnomalyMode = "none"
	AnomalyEmptyLibrary        PrototypeAnomalyMode = "empty_library"
	AnomalyDisconnectedLibrary PrototypeAnomalyMode = "disconnected_library"
	AnomalyPermissionDenied    PrototypeAnomalyMode = "permission_denied"
	AnomalyMissingFiles        PrototypeAnomalyMode = "missing_files"
	AnomalyOCRProcessing       PrototypeAnomalyMode = "ocr_processing"
)

// AllAnomalyModes 返回全部演练模式的有序列表。
func AllAnomalyModes() []PrototypeAnomalyMode {
	return []PrototypeAnomalyMode{
		AnomalyNone,
		AnomalyEmptyLibrary,
		AnomalyDisconnectedLibrary,
		AnomalyPermissionDenied,
		AnomalyMissingFiles,
		AnomalyOCRProcessing,
	}
}

// DisplayName 返回中文展示名称。
func (m PrototypeAnomalyMode) DisplayName() string {
	switch m {
	case AnomalyNone:
		return "正常状态"
	case AnomalyEmptyLibrary:
		return "空库空态"
	case AnomalyDisconnectedLibrary:
		return "外接盘失联"
	case AnomalyPermissionDenied:
		return "目录只读拒写"
	case AnomalyMissingFiles:
		return "原文件缺失"
	case AnomalyOCRProcessing:
		return "OCR 识别中"
	default:
		return "正常状态"
	}
}

// SettingsSectionKind 表示独立设置窗口左侧分类目录的可扩展分区标识。
type SettingsSectionKind string

const (
	SettingsSectionGeneral    SettingsSectionKind = "general"
	SettingsSectionAppearance SettingsSectionKind = "appearance"
	SettingsSectionNotch      SettingsSectionKind = "notch"
	SettingsSectionModels     SettingsSectionKind = "models"
)

// ViewState 持有全部界面视图状态；core 只接收查询参数并返回结果。
type ViewState struct {
	// 主窗与顶部面板的筛选、搜索与选中状态
	SearchQuery         string
	SearchKindGroup     model.KindGroup
	SearchExts          []string
	SearchTags          []string
	SearchScopePinned   bool
	SearchShowMoreExts  bool
	SidebarTagsExpanded bool
	ActiveSmartViewID   string
	NotchSearchQuery    string
	NotchFilterUntagged bool
	SidebarFilter       model.SidebarFilter
	SelectedItemID      string
	SelectedItemIDs     []string
	SelectionAnchorID   string
	QuickLookItemID     string
	IsInspectorVisible  bool
	IsSidebarCollapsed  bool

	// 独立设置窗口上次激活分区
	SettingsSection SettingsSectionKind

	// 提示文案
	MainBannerToast string
	bannerUndoToast string
	NotchStatusHint string

	// 异步收容进行中提示（超过 300ms 未完成时展示，绝不显示具体 N/M 计数）
	IngestBusy            bool
	IngestCancelRequested bool

	// 顶部面板状态机
	NotchState            NotchPresentationState
	IsNotchPinned         bool
	IsNotchSearchExpanded bool
	IsNotchQuickTextOpen  bool

	// 原型演练投影
	AnomalyMode          PrototypeAnomalyMode
	relinkedInAnomalyIDs map[string]bool
}

// NewViewState 返回与生产启动一致的默认视图状态。
func NewViewState() *ViewState {
	return &ViewState{
		SidebarFilter:        model.SidebarFilter{Kind: model.FilterMaterials},
		IsInspectorVisible:   true,
		SettingsSection:      SettingsSectionGeneral,
		NotchState:           NotchPresentationState{Kind: NotchCollapsed},
		AnomalyMode:          AnomalyNone,
		relinkedInAnomalyIDs: make(map[string]bool),
	}
}

// Items 返回界面可见条目：在 core 事实列表之上叠加原型演练投影。
func (v *ViewState) Items(store *core.LibraryStore) []model.AssetItem {
	if store == nil {
		return nil
	}
	base := store.Items()
	switch v.AnomalyMode {
	case AnomalyEmptyLibrary:
		return nil
	case AnomalyMissingFiles:
		remaining := 2
		for i := range base {
			item := &base[i]
			if item.Kind != model.AssetKindImage || remaining <= 0 || v.relinkedInAnomalyIDs[item.ID] {
				continue
			}
			remaining--
			expectedRel := "files/" + item.Title + ".png"
			if store.CurrentLocation != nil && item.LocalFilePath != "" {
				expectedRel = relPathFromLibraryRoot(*store.CurrentLocation, item.LocalFilePath)
			}
			item.FileHealth = model.FileHealth{Missing: true, ExpectedRelativePath: expectedRel}
		}
	case AnomalyOCRProcessing:
		remaining := 2
		for i := range base {
			item := &base[i]
			if item.Kind == model.AssetKindImage && remaining > 0 {
				remaining--
				item.OCR = model.OCRStatus{Kind: model.OCRStatusProcessing}
			}
		}
	}
	return base
}

// IsLocalScope 判断当前侧栏是否处于局部范围（而非「全部」）。
func (v *ViewState) IsLocalScope(store *core.LibraryStore) bool {
	if store == nil || !store.IsHubMode() {
		return false
	}
	return v.SidebarFilter.Kind != model.FilterAll
}

// IsFullLibrarySearchActive 判断当前在 Hub 模式下是否因输入关键词或跨目录标签筛选而自动走全库检索（含收藏夹）。
// 当用户未点击「仅限当前」锁定范围（SearchScopePinned=false）时，在局部目录/收藏夹内搜关键词默认走全库。
func (v *ViewState) IsFullLibrarySearchActive(store *core.LibraryStore) bool {
	if store == nil || !store.IsHubMode() || v.SearchScopePinned {
		return false
	}
	if v.SidebarFilter.Kind == model.FilterAll {
		return false
	}
	if strings.TrimSpace(v.SearchQuery) != "" {
		return true
	}
	// 在非 FilterByTag 的局部范围下点选二级标签 chip 时，默认跨全库按标签检索
	if len(v.SearchTags) > 0 && v.SidebarFilter.Kind != model.FilterByTag {
		return true
	}
	return false
}

// ActiveItemQuery 组装当前主窗口的完整显式查询：
//   - Hub 模式下输入搜索词默认走全库检索（含收藏夹），除非用户显式点击「仅限当前」置位 SearchScopePinned；
//   - 无搜索词时按当前侧栏/文件夹范围展示；
//   - 历史非 Hub 单库模式保持原有分区语义不变。
func (v *ViewState) ActiveItemQuery(store *core.LibraryStore) model.ItemQuery {
	filter := v.SidebarFilter
	fullLibSearch := v.IsFullLibrarySearchActive(store)
	if fullLibSearch {
		filter = model.SidebarFilter{Kind: model.FilterAll}
	}
	kindGroup := v.SearchKindGroup
	exts := append([]string(nil), v.SearchExts...)
	tags := append([]string(nil), v.SearchTags...)
	// 纯收藏夹视图（未走全库检索）不应用 6 大类与文件扩展名过滤
	if !fullLibSearch && filter.Kind == model.FilterCollections {
		kindGroup = model.KindGroupAll
		exts = nil
	}
	return model.ItemQuery{
		Text:      v.SearchQuery,
		Filter:    filter,
		KindGroup: kindGroup,
		Exts:      exts,
		Tags:      tags,
	}
}

// FilteredItems 返回主窗口过滤后的展示结果（搜索与筛选在 core 执行，演练投影在此叠加）。
func (v *ViewState) FilteredItems(store *core.LibraryStore) []model.AssetItem {
	if store == nil {
		return nil
	}
	results := store.FilterItems(v.ActiveItemQuery(store))
	return v.projectFiltered(store, results)
}

// ShouldShowSecondaryFilterBar 判断是否应在工具栏下方浮现动态二级筛选条。
func (v *ViewState) ShouldShowSecondaryFilterBar() bool {
	return v.SearchKindGroup != model.KindGroupAll || len(v.SearchExts) > 0 || len(v.SearchTags) > 0
}

// HasActiveSecondaryFilters 判断是否存在已激活的二级组合筛选（大类 / 格式 / 标签）。
func (v *ViewState) HasActiveSecondaryFilters() bool {
	return v.ShouldShowSecondaryFilterBar()
}

// CanSaveAsSmartView 判断当前是否存在可存为「智能视图」的搜索或筛选条件。
func (v *ViewState) CanSaveAsSmartView() bool {
	return strings.TrimSpace(v.SearchQuery) != "" ||
		v.HasActiveSecondaryFilters() ||
		v.SidebarFilter.Kind == model.FilterByTag ||
		v.SidebarFilter.Kind == model.FilterAssets
}

// SetSidebarFilter 切换侧栏/顶栏作用域；作用域变化时自动清空旧二级格式/标签条件与范围锁定，防止残留隐形过滤。
func (v *ViewState) SetSidebarFilter(filter model.SidebarFilter) {
	if v.SidebarFilter == filter {
		return
	}
	v.SidebarFilter = filter
	v.SearchExts = nil
	v.SearchTags = nil
	v.SearchShowMoreExts = false
	v.SearchScopePinned = false
	v.ActiveSmartViewID = ""
}

// SetSearchKindGroup 切换 6 大类型筛选；大类变化时清空旧格式与标签子筛选，防止残留隐形过滤。
func (v *ViewState) SetSearchKindGroup(group model.KindGroup) {
	if v.SearchKindGroup == group {
		return
	}
	v.SearchKindGroup = group
	v.SearchExts = nil
	v.SearchTags = nil
	v.SearchShowMoreExts = false
	v.ActiveSmartViewID = ""
}

// ToggleSearchExt 切换二级筛选条中的文件扩展名选中态。
func (v *ViewState) ToggleSearchExt(ext string) {
	norm := model.NormalizeExt(ext)
	if norm == "" {
		return
	}
	v.ActiveSmartViewID = ""
	if idx := slices.Index(v.SearchExts, norm); idx >= 0 {
		v.SearchExts = slices.Delete(v.SearchExts, idx, idx+1)
		return
	}
	v.SearchExts = append(v.SearchExts, norm)
}

// ToggleSearchTag 切换二级筛选条中的高频子标签选中态。
func (v *ViewState) ToggleSearchTag(tag string) {
	t := strings.TrimSpace(tag)
	if t == "" {
		return
	}
	v.ActiveSmartViewID = ""
	if idx := slices.Index(v.SearchTags, t); idx >= 0 {
		v.SearchTags = slices.Delete(v.SearchTags, idx, idx+1)
		return
	}
	v.SearchTags = append(v.SearchTags, t)
}

// ToggleSearchScopePinned 切换搜索范围锁定状态（false=默认全库检索，true=仅限当前文件夹/收藏夹）。
func (v *ViewState) ToggleSearchScopePinned() {
	v.SearchScopePinned = !v.SearchScopePinned
}

// SetSearchQuery 统一更新主窗搜索词并立即同步可见选中集，同时取消旧的待确认删除批次，防止旧结果里的不可见多选残留被误操作。
func (v *ViewState) SetSearchQuery(store *core.LibraryStore, query string) {
	v.SearchQuery = query
	if strings.TrimSpace(query) == "" {
		v.SearchScopePinned = false
	}
	if store != nil {
		if store.PendingInPlaceDelete != nil {
			store.CancelPendingInPlaceDelete()
		}
		v.SyncSelectionAfterReload(store)
	}
}

// VisibleSelectedIDs 返回当前可见结果中依然被选中的条目 ID（不自动替补无关首条），
// 供批量删除/移动/打标做二次防线，杜绝误改不可见旧选择。
func (v *ViewState) VisibleSelectedIDs(store *core.LibraryStore) []string {
	raw := v.EffectiveSelectedIDs()
	if len(raw) == 0 || store == nil {
		return nil
	}
	visible := v.FilteredGroups(store)
	if len(visible) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, id := range raw {
		for _, g := range visible {
			if groupContainsItem(g, id) {
				out = append(out, id)
				break
			}
		}
	}
	return out
}

// ClearSearchFilters 重置搜索关键词与所有二级筛选条件。
func (v *ViewState) ClearSearchFilters() {
	v.SearchQuery = ""
	v.SearchKindGroup = model.KindGroupAll
	v.SearchExts = nil
	v.SearchTags = nil
	v.SearchScopePinned = false
	v.SearchShowMoreExts = false
	v.ActiveSmartViewID = ""
}

// AvailableExtsForScope 动态统计当前作用域 + 选定大类（不含自身格式/标签选中约束）下真实存在的扩展名频次。
func (v *ViewState) AvailableExtsForScope(store *core.LibraryStore) []core.ExtCount {
	if store == nil {
		return nil
	}
	q := v.ActiveItemQuery(store)
	q.Exts = nil
	q.Tags = nil
	items := v.projectFiltered(store, store.FilterItems(q))
	return core.ExtCounts(items)
}

// TopTagsForScope 动态统计当前作用域 + 选定大类 + 已选格式下按频次降序的前 limit 个高频标签。
func (v *ViewState) TopTagsForScope(store *core.LibraryStore, limit int) []model.TagCount {
	if store == nil {
		return nil
	}
	q := v.ActiveItemQuery(store)
	q.Tags = nil
	items := v.projectFiltered(store, store.FilterItems(q))
	all := core.TagCounts(items)
	if limit > 0 && len(all) > limit {
		return all[:limit]
	}
	return all
}

// NotchFilteredItems 返回顶部面板展示的最近或筛选结果。
func (v *ViewState) NotchFilteredItems(store *core.LibraryStore) []model.AssetItem {
	if store == nil {
		return nil
	}
	results := store.FilterItems(model.ItemQuery{
		Text:         v.NotchSearchQuery,
		Filter:       model.SidebarFilter{Kind: model.FilterAll},
		UntaggedOnly: v.NotchFilterUntagged,
	})
	return v.projectFiltered(store, results)
}

// FilteredGroups 返回主窗口过滤后的组卡列表：搜中同组任一成员即还原该完整组卡。
func (v *ViewState) FilteredGroups(store *core.LibraryStore) []model.ItemGroup {
	if store == nil {
		return nil
	}
	return v.groupsForFilteredHits(store, v.FilteredItems(store))
}

// NotchFilteredGroups 返回顶部面板过滤后的组卡列表：同组只呈现 1 张卡并保留完整成员。
func (v *ViewState) NotchFilteredGroups(store *core.LibraryStore) []model.ItemGroup {
	if store == nil {
		return nil
	}
	return v.groupsForFilteredHits(store, v.NotchFilteredItems(store))
}

// groupsForFilteredHits 把命中成员列表按分组键去重，并从完整视图池还原对应完整 ItemGroup。
func (v *ViewState) groupsForFilteredHits(store *core.LibraryStore, hits []model.AssetItem) []model.ItemGroup {
	if len(hits) == 0 {
		return nil
	}
	allGroups := model.GroupItems(v.Items(store))
	byKey := make(map[string]model.ItemGroup, len(allGroups))
	for _, g := range allGroups {
		byKey[g.Key] = g
	}
	out := make([]model.ItemGroup, 0, len(hits))
	seen := make(map[string]bool, len(hits))
	for _, hit := range hits {
		key := model.GroupKeyForItem(hit)
		if key == "" {
			key = hit.ID
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		if full, ok := byKey[key]; ok {
			out = append(out, full)
			continue
		}
		if fallback := model.GroupItems([]model.AssetItem{hit}); len(fallback) > 0 {
			out = append(out, fallback[0])
		}
	}
	return out
}

// groupContainsItem 判断组卡内是否包含指定条目 ID（或组键本身）。
func groupContainsItem(group model.ItemGroup, itemID string) bool {
	if itemID == "" {
		return false
	}
	if group.Key == itemID || group.Cover.ID == itemID {
		return true
	}
	for _, member := range group.Members {
		if member.ID == itemID {
			return true
		}
	}
	return false
}

// groupMemberIDs 返回组内全部成员 ID（封面在前）。
func groupMemberIDs(group model.ItemGroup) []string {
	ids := make([]string, 0, len(group.Members))
	for _, m := range group.Members {
		ids = append(ids, m.ID)
	}
	return ids
}

// groupTags 汇总组内去重后的标签列表（按首次出现顺序）。
func groupTags(group model.ItemGroup) []string {
	var tags []string
	seen := make(map[string]bool)
	for _, m := range group.Members {
		for _, tag := range m.Tags {
			if !seen[tag] {
				seen[tag] = true
				tags = append(tags, tag)
			}
		}
	}
	return tags
}

// projectFiltered 把 core 过滤结果映射到演练投影后的条目；演练关闭时原样返回。
func (v *ViewState) projectFiltered(store *core.LibraryStore, results []model.AssetItem) []model.AssetItem {
	if v.AnomalyMode == AnomalyNone {
		return results
	}
	projected := v.Items(store)
	index := make(map[string]model.AssetItem, len(projected))
	for _, item := range projected {
		index[item.ID] = item
	}
	out := make([]model.AssetItem, 0, len(results))
	for _, hit := range results {
		if shown, ok := index[hit.ID]; ok {
			out = append(out, shown)
		}
	}
	return out
}

// SelectedItem 返回当前选中条目；无选中或不在视图池中返回 nil。
func (v *ViewState) SelectedItem(store *core.LibraryStore) *model.AssetItem {
	return firstItemByID(v.Items(store), v.SelectedItemID)
}

// SelectedGroup 返回当前选中条目所在的完整组卡；无选中或不在视图池中返回 nil。
func (v *ViewState) SelectedGroup(store *core.LibraryStore) *model.ItemGroup {
	return firstGroupByItemID(model.GroupItems(v.Items(store)), v.SelectedItemID)
}

// QuickLookItem 返回 Quick Look 悬浮大图对应的条目。
func (v *ViewState) QuickLookItem(store *core.LibraryStore) *model.AssetItem {
	return firstItemByID(v.Items(store), v.QuickLookItemID)
}

// QuickLookGroup 返回 Quick Look 悬浮大图对应的完整组卡。
func (v *ViewState) QuickLookGroup(store *core.LibraryStore) *model.ItemGroup {
	return firstGroupByItemID(model.GroupItems(v.Items(store)), v.QuickLookItemID)
}

func firstGroupByItemID(groups []model.ItemGroup, id string) *model.ItemGroup {
	if id == "" {
		return nil
	}
	for _, g := range groups {
		if groupContainsItem(g, id) {
			cp := g
			return &cp
		}
	}
	return nil
}

// ActiveOrganizeItem 返回整理小条对应的刚收容条目。
func (v *ViewState) ActiveOrganizeItem(store *core.LibraryStore) *model.AssetItem {
	if v.NotchState.Kind != NotchOrganizeToast || v.NotchState.OrganizeItemID == "" {
		return nil
	}
	return firstItemByID(v.Items(store), v.NotchState.OrganizeItemID)
}

func firstItemByID(items []model.AssetItem, id string) *model.AssetItem {
	if id == "" {
		return nil
	}
	for _, item := range items {
		if item.ID == id {
			cp := item
			return &cp
		}
	}
	return nil
}

// TotalCount 返回当前视图池按组去重后的总卡数。
func (v *ViewState) TotalCount(store *core.LibraryStore) int {
	return len(model.GroupItems(v.Items(store)))
}

// MARK: - 多选状态机（单选 / ⌘ 点选 / ⇧ 连选 / ⌘A 全选）

// SelectSingleItem 设为单选某一条目并同步主焦点与连选锚点。
func (v *ViewState) SelectSingleItem(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		v.SelectedItemID = ""
		v.SelectedItemIDs = nil
		v.SelectionAnchorID = ""
		return
	}
	v.SelectedItemID = id
	v.SelectedItemIDs = []string{id}
	v.SelectionAnchorID = id
}

// ToggleItemSelection 响应 ⌘+点击：已选中则取消，未选中则加入多选集合；保持主焦点同步。
func (v *ViewState) ToggleItemSelection(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	// 兼容直接设置 SelectedItemID 的既有路径：先把主焦点并入多选集合
	if len(v.SelectedItemIDs) == 0 && v.SelectedItemID != "" {
		v.SelectedItemIDs = []string{v.SelectedItemID}
	}
	if idx := slices.Index(v.SelectedItemIDs, id); idx >= 0 {
		v.SelectedItemIDs = slices.Delete(v.SelectedItemIDs, idx, idx+1)
		if v.SelectedItemID == id {
			if len(v.SelectedItemIDs) > 0 {
				v.SelectedItemID = v.SelectedItemIDs[len(v.SelectedItemIDs)-1]
			} else {
				v.SelectedItemID = ""
			}
		}
		if v.SelectionAnchorID == id {
			v.SelectionAnchorID = v.SelectedItemID
		}
		return
	}
	v.SelectedItemIDs = append(v.SelectedItemIDs, id)
	v.SelectedItemID = id
	v.SelectionAnchorID = id
}

// SelectItemRange 响应 ⇧+点击：从锚点到目标条目按有序可见列表做闭区间连选。
func (v *ViewState) SelectItemRange(orderedIDs []string, targetID string) {
	targetID = strings.TrimSpace(targetID)
	if targetID == "" {
		return
	}
	anchor := strings.TrimSpace(v.SelectionAnchorID)
	if anchor == "" {
		anchor = strings.TrimSpace(v.SelectedItemID)
	}
	if anchor == "" {
		v.SelectSingleItem(targetID)
		return
	}
	aIdx := slices.Index(orderedIDs, anchor)
	tIdx := slices.Index(orderedIDs, targetID)
	if aIdx < 0 || tIdx < 0 {
		v.SelectSingleItem(targetID)
		return
	}
	lo, hi := aIdx, tIdx
	if lo > hi {
		lo, hi = hi, lo
	}
	next := make([]string, 0, hi-lo+1)
	seen := make(map[string]bool, hi-lo+1)
	for _, id := range orderedIDs[lo : hi+1] {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		next = append(next, id)
	}
	v.SelectedItemIDs = next
	v.SelectedItemID = targetID
	v.SelectionAnchorID = anchor
}

// SelectAllItems 响应 ⌘A：全选当前可见列表的全部条目。
func (v *ViewState) SelectAllItems(orderedIDs []string) {
	if len(orderedIDs) == 0 {
		v.SelectSingleItem("")
		return
	}
	next := make([]string, 0, len(orderedIDs))
	seen := make(map[string]bool, len(orderedIDs))
	for _, id := range orderedIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		next = append(next, id)
	}
	if len(next) == 0 {
		v.SelectSingleItem("")
		return
	}
	v.SelectedItemIDs = next
	if v.SelectedItemID == "" || !seen[v.SelectedItemID] {
		v.SelectedItemID = next[0]
	}
	if v.SelectionAnchorID == "" || !seen[v.SelectionAnchorID] {
		v.SelectionAnchorID = v.SelectedItemID
	}
}

// IsItemSelected 判断指定条目 ID 是否处于当前选中集合中。
func (v *ViewState) IsItemSelected(id string) bool {
	if id == "" {
		return false
	}
	if v.SelectedItemID == id {
		return true
	}
	return slices.Contains(v.SelectedItemIDs, id)
}

// IsGroupSelected 判断指定组卡（封面或任一成员）是否处于当前选中集合中。
func (v *ViewState) IsGroupSelected(group model.ItemGroup) bool {
	if groupContainsItem(group, v.SelectedItemID) {
		return true
	}
	for _, id := range v.SelectedItemIDs {
		if groupContainsItem(group, id) {
			return true
		}
	}
	return false
}

// EffectiveSelectedIDs 返回去重后的当前全部选中条目 ID（兼容仅设置 SelectedItemID 的路径）。
func (v *ViewState) EffectiveSelectedIDs() []string {
	if len(v.SelectedItemIDs) == 0 {
		if v.SelectedItemID == "" {
			return nil
		}
		return []string{v.SelectedItemID}
	}
	out := make([]string, 0, len(v.SelectedItemIDs)+1)
	seen := make(map[string]bool, len(v.SelectedItemIDs)+1)
	for _, id := range v.SelectedItemIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	if v.SelectedItemID != "" && !seen[v.SelectedItemID] {
		out = append(out, v.SelectedItemID)
	}
	return out
}

// SelectedCount 返回当前多选集合中的有效条目数。
func (v *ViewState) SelectedCount() int {
	return len(v.EffectiveSelectedIDs())
}

// ClearMultiSelection 退出多选并退回到主焦点单项选中（若无主焦点则清空）。
func (v *ViewState) ClearMultiSelection() {
	if v.SelectedItemID != "" {
		v.SelectedItemIDs = []string{v.SelectedItemID}
		v.SelectionAnchorID = v.SelectedItemID
		return
	}
	v.SelectedItemIDs = nil
	v.SelectionAnchorID = ""
}

// DefaultHomeFilter 返回当前模式下的主页默认筛选：Hub 模式默认「全部（按最近排序）」，旧单库模式保持「素材库」。
func (v *ViewState) DefaultHomeFilter(store *core.LibraryStore) model.SidebarFilter {
	if store != nil && store.IsHubMode() {
		return model.SidebarFilter{Kind: model.FilterAll}
	}
	return model.SidebarFilter{Kind: model.FilterMaterials}
}

// isGroupInCollection 判断组卡是否归属于收藏夹：
//   - Hub 模式下严格以 Space='collection' 为准，绝不把携带平台 URL 的正式资产（Space='mount'）误判为收藏夹；
//   - 非 Hub 历史单库模式下回退到 model.IsCollectionGroup，保持既有单库收藏夹计数与筛选语义不变。
func isGroupInCollection(store *core.LibraryStore, g model.ItemGroup) bool {
	if store != nil && store.IsHubMode() {
		return g.Cover.Space == model.ItemSpaceCollection
	}
	return g.Cover.Space == model.ItemSpaceCollection || model.IsCollectionGroup(g)
}

// MaterialsCount 返回素材库（非收藏夹，即全部挂载文件）按组去重后的卡数。
func (v *ViewState) MaterialsCount(store *core.LibraryStore) int {
	n := 0
	for _, g := range model.GroupItems(v.Items(store)) {
		if !isGroupInCollection(store, g) {
			n++
		}
	}
	return n
}

// AssetsCount 返回正式资产层（space=mount 且 asset_tier=asset）按组去重后的卡数。
func (v *ViewState) AssetsCount(store *core.LibraryStore) int {
	n := 0
	for _, g := range model.GroupItems(v.Items(store)) {
		if !isGroupInCollection(store, g) && g.Cover.AssetTier == model.AssetTierAsset {
			n++
		}
	}
	return n
}

// SourcesCount 返回原始资料层（space=mount 且 asset_tier=source）按组去重后的卡数。
func (v *ViewState) SourcesCount(store *core.LibraryStore) int {
	n := 0
	for _, g := range model.GroupItems(v.Items(store)) {
		if !isGroupInCollection(store, g) && g.Cover.AssetTier == model.AssetTierSource {
			n++
		}
	}
	return n
}

// MountItemCount 返回指定挂载文件夹下按组去重后的条目数。
func (v *ViewState) MountItemCount(store *core.LibraryStore, mountUID string) int {
	if mountUID == "" {
		return 0
	}
	n := 0
	for _, g := range model.GroupItems(v.Items(store)) {
		if strings.EqualFold(g.Cover.MountUID, mountUID) && !isGroupInCollection(store, g) {
			n++
		}
	}
	return n
}

// CollectionsCount 返回收藏夹按组去重后的卡数。
func (v *ViewState) CollectionsCount(store *core.LibraryStore) int {
	n := 0
	for _, g := range model.GroupItems(v.Items(store)) {
		if isGroupInCollection(store, g) {
			n++
		}
	}
	return n
}

// CollectionPlatformCounts 返回收藏夹里已有数据的平台及其组卡数（跳过 0 条平台）。
func (v *ViewState) CollectionPlatformCounts(store *core.LibraryStore) []model.PlatformCount {
	return model.GroupPlatformCounts(model.GroupItems(v.Items(store)))
}

// UntaggedCount 返回当前按组去重后的未打标组数（组内任一成员有标签即视为已打标）。
func (v *ViewState) UntaggedCount(store *core.LibraryStore) int {
	n := 0
	for _, g := range model.GroupItems(v.Items(store)) {
		if len(groupTags(g)) == 0 {
			n++
		}
	}
	return n
}

// CountForKind 返回素材库中指定类型的资产组数（只统计非收藏夹组卡，与 core FilterByKind 口径一致）。
func (v *ViewState) CountForKind(store *core.LibraryStore, kind model.AssetKind) int {
	n := 0
	for _, g := range model.GroupItems(v.Items(store)) {
		if model.IsCollectionGroup(g) {
			continue
		}
		if g.Cover.Kind == kind {
			n++
		}
	}
	return n
}

// ShouldRenderFeed 判断当前中栏是否应渲染横向帖子流：
//   - 收藏夹（含单平台子类）在未走全库检索时固定走帖子流；
//   - 全库检索 / 标签 / 未打标筛选下，仅当命中结果非空且全部为收藏夹条目时走帖子流，混合结果走瀑布流画廊；
//   - 其余一律走瀑布流画廊。
func (v *ViewState) ShouldRenderFeed(store *core.LibraryStore) bool {
	fullLib := v.IsFullLibrarySearchActive(store)
	if !fullLib && v.SidebarFilter.Kind == model.FilterCollections {
		return true
	}
	if !fullLib && v.SidebarFilter.Kind != model.FilterByTag && v.SidebarFilter.Kind != model.FilterUntagged {
		return false
	}
	groups := v.FilteredGroups(store)
	if len(groups) == 0 {
		return false
	}
	for _, g := range groups {
		if !isGroupInCollection(store, g) {
			return false
		}
	}
	return true
}

// CrossSectionSearchHint 在当前分区搜无结果时试查另一分区，命中则返回跨区跳转目标、分区名与组卡数。
func (v *ViewState) CrossSectionSearchHint(store *core.LibraryStore) (target model.SidebarFilter, label string, count int) {
	if store == nil || strings.TrimSpace(v.SearchQuery) == "" {
		return model.SidebarFilter{}, "", 0
	}
	if len(v.FilteredGroups(store)) > 0 {
		return model.SidebarFilter{}, "", 0
	}
	var alt model.SidebarFilter
	switch v.SidebarFilter.Kind {
	case model.FilterMaterials, model.FilterByKind, model.FilterAssets, model.FilterSources, model.FilterByMount:
		alt = model.SidebarFilter{Kind: model.FilterCollections}
		label = "收藏夹"
	case model.FilterCollections:
		if store.IsHubMode() {
			alt = model.SidebarFilter{Kind: model.FilterMaterials}
			label = "全部文件"
		} else {
			alt = model.SidebarFilter{Kind: model.FilterMaterials}
			label = "素材库"
		}
	default:
		return model.SidebarFilter{}, "", 0
	}
	hits := store.FilterItems(model.ItemQuery{Text: v.SearchQuery, Filter: alt})
	groups := v.groupsForFilteredHits(store, v.projectFiltered(store, hits))
	if len(groups) == 0 {
		return model.SidebarFilter{}, "", 0
	}
	return alt, label, len(groups)
}

// AllTagsWithCounts 返回当前视图池按组去重后的标签统计（同组多成员共享的标签只计 1 次）。
func (v *ViewState) AllTagsWithCounts(store *core.LibraryStore) []model.TagCount {
	counts := make(map[string]int)
	for _, g := range model.GroupItems(v.Items(store)) {
		for _, tag := range groupTags(g) {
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

// CanUndoFromBanner 表示主窗口底部提示条当前是否应显示「撤回」按钮：
// 仅当存在可撤回的最近删除、未处于 in_place 删除待确认态，且当前提示条文案就是该次删除/撤回流程所产生时才返回 true。
func (v *ViewState) CanUndoFromBanner(store *core.LibraryStore) bool {
	return store != nil &&
		store.HasUndoableDelete() &&
		store.PendingInPlaceDelete == nil &&
		v.MainBannerToast != "" &&
		v.MainBannerToast == v.bannerUndoToast
}

// ClearUndoBinding 解除提示条与删除/撤回流程的绑定。
func (v *ViewState) ClearUndoBinding() {
	v.bannerUndoToast = ""
}

// SetIngestBusy 切换异步收容进行中状态；退出进行中态时自动复位取消标记。
// 不触碰 MainBannerToast 与 bannerUndoToast，与删除撤回提示互不冲突。
func (v *ViewState) SetIngestBusy(busy bool) {
	v.IngestBusy = busy
	if !busy {
		v.IngestCancelRequested = false
	}
}

// MarkIngestCancelRequested 标记用户已点击取消当前收容，等待后台清理收尾。
func (v *ViewState) MarkIngestCancelRequested() {
	if v.IngestBusy {
		v.IngestCancelRequested = true
	}
}

// ApplyNotice 把 core 通知映射为界面状态。
func (v *ViewState) ApplyNotice(n model.Notice) {
	switch n.Channel {
	case model.NoticeChannelMain:
		switch n.Kind {
		case model.NoticeInfo:
			v.MainBannerToast = n.Text
		case model.NoticeInfoClearingUndo:
			v.MainBannerToast = n.Text
			v.bannerUndoToast = ""
		case model.NoticeInfoIfEmpty:
			if v.MainBannerToast == "" {
				v.MainBannerToast = n.Text
			}
		case model.NoticeError:
			v.MainBannerToast = n.Text
		case model.NoticeErrorClearingUndo:
			v.MainBannerToast = n.Text
			v.bannerUndoToast = ""
		case model.NoticeDeleteSucceeded:
			v.MainBannerToast = n.Text
			v.bannerUndoToast = n.Text
		case model.NoticeUndoFailed:
			v.MainBannerToast = n.Text
			v.bannerUndoToast = n.Text
		case model.NoticeUndoDone:
			v.MainBannerToast = n.Text
			v.bannerUndoToast = ""
		case model.NoticeClear:
			v.MainBannerToast = ""
		case model.NoticeClearUndoBinding:
			v.bannerUndoToast = ""
		}
	case model.NoticeChannelNotch:
		switch n.Kind {
		case model.NoticeClear:
			v.NotchStatusHint = ""
		case model.NoticeOnboardingRequired:
			v.NotchStatusHint = n.Text
			v.NotchState = NotchPresentationState{Kind: NotchCollapsed}
		case model.NoticeInfoIfEmpty:
			if v.NotchStatusHint == "" {
				v.NotchStatusHint = n.Text
			}
			if v.NotchState.Kind == NotchDropTarget {
				v.NotchState = NotchPresentationState{Kind: NotchExpanded}
			}
		case model.NoticeError:
			v.NotchStatusHint = n.Text
			if v.NotchState.Kind == NotchDropTarget {
				v.NotchState = NotchPresentationState{Kind: NotchExpanded}
			}
		default:
			v.NotchStatusHint = n.Text
		}
	}
}

// ExpandNotch 展开顶部面板；未绑定资产库时呼出引导窗并给出提示。
func (v *ViewState) ExpandNotch(store *core.LibraryStore) {
	if store == nil || !store.HasActiveLibrary() {
		if store != nil {
			store.ShowOnboardingWindow = true
		}
		v.NotchStatusHint = "请先选择一个资产库"
		return
	}
	if v.NotchState.Kind == NotchOrganizeToast {
		return
	}
	v.NotchState = NotchPresentationState{Kind: NotchExpanded}
}

// CollapseNotchIfUnpinned 未钉住时收起顶部面板。
func (v *ViewState) CollapseNotchIfUnpinned() {
	if v.IsNotchPinned {
		return
	}
	v.IsNotchSearchExpanded = false
	v.IsNotchQuickTextOpen = false
	v.NotchStatusHint = ""
	v.NotchState = NotchPresentationState{Kind: NotchCollapsed}
}

// ForceCollapseNotch 解除钉住并强制收起顶部面板。
func (v *ViewState) ForceCollapseNotch() {
	v.IsNotchPinned = false
	v.IsNotchSearchExpanded = false
	v.IsNotchQuickTextOpen = false
	v.NotchStatusHint = ""
	v.NotchState = NotchPresentationState{Kind: NotchCollapsed}
}

// EnterNotchDropTarget 切入拖入目标态；未绑定资产库时只呼出引导窗。
func (v *ViewState) EnterNotchDropTarget(store *core.LibraryStore) {
	if store == nil || !store.HasActiveLibrary() {
		if store != nil {
			store.ShowOnboardingWindow = true
		}
		return
	}
	v.NotchState = NotchPresentationState{Kind: NotchDropTarget}
}

// ExitNotchDropTarget 离开拖入目标态，按是否钉住回到展开或收起。
func (v *ViewState) ExitNotchDropTarget() {
	if v.NotchState.Kind != NotchDropTarget {
		return
	}
	if v.IsNotchPinned {
		v.NotchState = NotchPresentationState{Kind: NotchExpanded}
	} else {
		v.NotchState = NotchPresentationState{Kind: NotchCollapsed}
	}
}

// ToggleNotchPin 切换钉住状态；钉住时收起态自动展开。
func (v *ViewState) ToggleNotchPin() {
	v.IsNotchPinned = !v.IsNotchPinned
	if v.IsNotchPinned && v.NotchState.Kind == NotchCollapsed {
		v.NotchState = NotchPresentationState{Kind: NotchExpanded}
	}
}

// DismissOrganizeToast 关闭整理小条并回到展开态。
func (v *ViewState) DismissOrganizeToast() {
	if v.NotchState.Kind == NotchOrganizeToast {
		v.NotchState = NotchPresentationState{Kind: NotchExpanded}
	}
}

// AfterIngest 在收容成功后同步选中项、筛选与顶部面板状态。
func (v *ViewState) AfterIngest(item model.AssetItem, fromNotch bool) {
	v.SelectSingleItem(item.ID)
	if item.Space == model.ItemSpaceCollection || model.IsCollectionItem(item) {
		if v.SidebarFilter.Kind != model.FilterAll {
			v.SidebarFilter = model.SidebarFilter{Kind: model.FilterCollections}
		}
	} else if item.MountUID != "" {
		// Hub 模式下收容的文件：若当前正在查看目标文件夹或「全部」，保持当前视图；
		// 仅看精选且收容的是资产也保持；否则切到「全部」确保立即可见
		if v.SidebarFilter.Kind == model.FilterByMount && strings.EqualFold(v.SidebarFilter.MountUID, item.MountUID) {
			// 保持当前文件夹视图
		} else if v.SidebarFilter.Kind == model.FilterAll {
			// 保持「全部」视图
		} else if v.SidebarFilter.Kind == model.FilterAssets && item.AssetTier == model.AssetTierAsset {
			// 保持「仅看精选」视图
		} else {
			v.SidebarFilter = model.SidebarFilter{Kind: model.FilterAll}
		}
	} else {
		v.SidebarFilter = model.SidebarFilter{Kind: model.FilterMaterials}
	}
	if fromNotch {
		v.IsNotchQuickTextOpen = false
		v.NotchState = NotchPresentationState{Kind: NotchOrganizeToast, OrganizeItemID: item.ID}
	}
}

// AfterItemRemoved 在单条删除成功后修正选中项、Quick Look 与整理小条。
func (v *ViewState) AfterItemRemoved(store *core.LibraryStore, id string, idxBefore int) {
	v.AfterGroupRemoved(store, []string{id}, idxBefore)
}

// AfterGroupRemoved 在整组删除成功后自动选中下一个组封面，并清理指向已删成员的 Quick Look 与整理小条。
// 若存在部分成员删除失败而仍留在库中，这些成员不被视为已删，保留其选中/预览上下文。
func (v *ViewState) AfterGroupRemoved(store *core.LibraryStore, removedIDs []string, groupIdxBefore int) {
	removed := make(map[string]bool, len(removedIDs))
	for _, id := range removedIDs {
		if id == "" {
			continue
		}
		if store != nil {
			if _, exists := store.ItemByID(id); exists {
				continue
			}
		}
		removed[id] = true
	}
	// 先从多选集合剔除已删除的条目
	if len(v.SelectedItemIDs) > 0 {
		kept := make([]string, 0, len(v.SelectedItemIDs))
		for _, id := range v.SelectedItemIDs {
			if id == "" || removed[id] {
				continue
			}
			if store != nil {
				if _, exists := store.ItemByID(id); !exists {
					continue
				}
			}
			kept = append(kept, id)
		}
		v.SelectedItemIDs = kept
	}
	if removed[v.SelectionAnchorID] {
		v.SelectionAnchorID = ""
	}
	if removed[v.SelectedItemID] {
		if len(v.SelectedItemIDs) > 0 {
			v.SelectedItemID = v.SelectedItemIDs[0]
		} else {
			groups := model.GroupItems(store.Items())
			if len(groups) == 0 {
				v.SelectedItemID = ""
			} else {
				next := groupIdxBefore
				if next < 0 {
					next = 0
				}
				if next >= len(groups) {
					next = len(groups) - 1
				}
				v.SelectSingleItem(groups[next].Cover.ID)
			}
		}
	}
	if v.SelectionAnchorID == "" && v.SelectedItemID != "" {
		v.SelectionAnchorID = v.SelectedItemID
	}
	if removed[v.QuickLookItemID] {
		v.QuickLookItemID = ""
	}
	if v.NotchState.Kind == NotchOrganizeToast && removed[v.NotchState.OrganizeItemID] {
		v.NotchState = NotchPresentationState{Kind: NotchExpanded}
	}
	// 若当前在收藏夹某个平台子类下，删空后该平台已无任何组卡，自动退回「收藏夹」全部平台视图
	if v.SidebarFilter.Kind == model.FilterCollections && strings.TrimSpace(v.SidebarFilter.Platform) != "" {
		platform := strings.TrimSpace(v.SidebarFilter.Platform)
		stillHas := false
		for _, g := range model.GroupItems(v.Items(store)) {
			if model.PlatformForGroup(g) == platform {
				stillHas = true
				break
			}
		}
		if !stillHas {
			v.SidebarFilter = model.SidebarFilter{Kind: model.FilterCollections}
		}
	}
}

// AfterUndo 在撤回成功后恢复选中项。
func (v *ViewState) AfterUndo(restored model.AssetItem) {
	v.SelectSingleItem(restored.ID)
}

// AfterRelink 记录演练期间已重新关联的条目。
func (v *ViewState) AfterRelink(id string) {
	if v.relinkedInAnomalyIDs == nil {
		v.relinkedInAnomalyIDs = make(map[string]bool)
	}
	v.relinkedInAnomalyIDs[id] = true
}

// SyncSelectionAfterReload 在库条目整体重读或切换视图后修正选中项与多选集合：
// 优先保留当前视图内仍存在的选中项；否则选当前视图第一组封面；当前视图为空时清空选中，
// 绝不把不可见（或其它分区）的条目留给右侧检查器。
func (v *ViewState) SyncSelectionAfterReload(store *core.LibraryStore) {
	visible := v.FilteredGroups(store)
	if len(visible) == 0 {
		v.SelectSingleItem("")
		return
	}
	isVisible := func(id string) bool {
		if id == "" {
			return false
		}
		for _, g := range visible {
			if groupContainsItem(g, id) {
				return true
			}
		}
		return false
	}
	if len(v.SelectedItemIDs) > 0 {
		kept := make([]string, 0, len(v.SelectedItemIDs))
		seen := make(map[string]bool, len(v.SelectedItemIDs))
		for _, id := range v.SelectedItemIDs {
			if !seen[id] && isVisible(id) {
				seen[id] = true
				kept = append(kept, id)
			}
		}
		v.SelectedItemIDs = kept
	}
	if v.SelectionAnchorID != "" && !isVisible(v.SelectionAnchorID) {
		v.SelectionAnchorID = ""
	}
	if isVisible(v.SelectedItemID) {
		if len(v.SelectedItemIDs) == 0 {
			v.SelectedItemIDs = []string{v.SelectedItemID}
		} else if !slices.Contains(v.SelectedItemIDs, v.SelectedItemID) {
			v.SelectedItemIDs = append(v.SelectedItemIDs, v.SelectedItemID)
		}
		if v.SelectionAnchorID == "" {
			v.SelectionAnchorID = v.SelectedItemID
		}
		return
	}
	if len(v.SelectedItemIDs) > 0 {
		v.SelectedItemID = v.SelectedItemIDs[0]
		if v.SelectionAnchorID == "" {
			v.SelectionAnchorID = v.SelectedItemID
		}
		return
	}
	v.SelectSingleItem(visible[0].Cover.ID)
}

// AfterRemoveTag 在移除标签后，如果当前按标签筛选的标签已不存在则回到默认主页视图。
func (v *ViewState) AfterRemoveTag(store *core.LibraryStore, tag string) {
	if v.SidebarFilter.Kind != model.FilterByTag {
		return
	}
	for _, item := range v.Items(store) {
		if slices.Contains(item.Tags, tag) {
			return
		}
	}
	v.SidebarFilter = v.DefaultHomeFilter(store)
}

// indexOfItem 返回条目在 core 事实列表中的位置；不存在时为 -1。
func indexOfItem(store *core.LibraryStore, id string) int {
	if store == nil {
		return -1
	}
	for i, item := range store.Items() {
		if item.ID == id {
			return i
		}
	}
	return -1
}

// indexOfGroup 返回条目所在组卡在 core 分组列表中的位置；不存在时为 -1。
func indexOfGroup(store *core.LibraryStore, id string) int {
	if store == nil || id == "" {
		return -1
	}
	for i, g := range model.GroupItems(store.Items()) {
		if groupContainsItem(g, id) {
			return i
		}
	}
	return -1
}

// ApplyAnomalyMode 切换原型演练态；演练只影响界面投影，不破坏 core 条目。
func (v *ViewState) ApplyAnomalyMode(store *core.LibraryStore, mode PrototypeAnomalyMode) {
	v.AnomalyMode = mode
	clear(v.relinkedInAnomalyIDs)

	switch mode {
	case AnomalyNone:
		store.IsLibraryDisconnected = false
		store.DisconnectedPathText = ""
		store.OnboardingErrorMessage = ""
		v.MainBannerToast = "已恢复正常视图状态"

	case AnomalyEmptyLibrary:
		store.IsLibraryDisconnected = false
		store.OnboardingErrorMessage = ""
		v.SelectedItemID = ""
		v.QuickLookItemID = ""
		v.MainBannerToast = "正在演练「空库空态」：切回正常状态即可还原"

	case AnomalyDisconnectedLibrary:
		store.IsLibraryDisconnected = true
		if store.CurrentLocation != nil {
			store.DisconnectedPathText = store.CurrentLocation.RootPath
		} else {
			store.DisconnectedPathText = "/Volumes/Samsung-T7/assetry-vault"
		}
		v.MainBannerToast = "正在演练「外接盘失联」：绝不静默覆盖或另建空库"

	case AnomalyPermissionDenied:
		store.IsLibraryDisconnected = false
		store.OnboardingErrorMessage = "模拟异常：所选目录「/System/Library/ReadOnly」为只读权限，无法写入 assetry.sqlite，请重新选择或授权可写目录。"
		store.ShowOnboardingWindow = true

	case AnomalyMissingFiles:
		store.IsLibraryDisconnected = false
		store.OnboardingErrorMessage = ""
		for _, item := range v.Items(store) {
			if item.FileHealth.Missing {
				v.SelectedItemID = item.ID
				break
			}
		}
		v.MainBannerToast = "正在演练「原文件缺失」：已保留备注与 OCR 文字，可在右侧检查器点重连"

	case AnomalyOCRProcessing:
		store.IsLibraryDisconnected = false
		store.OnboardingErrorMessage = ""
		for _, item := range v.Items(store) {
			if item.OCR.Kind == model.OCRStatusProcessing {
				v.SelectedItemID = item.ID
				break
			}
		}
		v.MainBannerToast = "正在演练「OCR 识别中」：顶部卡片显示后台识别徽标"
	}
}

// relPathFromLibraryRoot 计算库内路径相对库根的 POSIX 风格相对路径。
func relPathFromLibraryRoot(loc libfs.LibraryLocation, path string) string {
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
