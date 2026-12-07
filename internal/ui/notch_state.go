package appui

import (
	"os"
	"strings"

	"assetry/internal/core"
	"assetry/internal/core/model"
	"github.com/egoist/mygo/ui"
)

// NotchStateKind 描述屏幕顶部刘海悬浮面板的四态状态机。
type NotchStateKind int

const (
	NotchCollapsed NotchStateKind = iota
	NotchExpanded
	NotchDropTarget
	NotchOrganizeToast
)

// NotchPresentationState 是顶部刘海当前的展示态。
type NotchPresentationState struct {
	Kind           NotchStateKind
	OrganizeItemID string
}

// ViewState 仅持有顶部刘海交互态、在途收容提示与桥接横幅文案（主窗状态已全量收口至 Vue 3）。
type ViewState struct {
	NotchState            NotchPresentationState
	IsNotchPinned         bool
	IsNotchSearchExpanded bool
	IsNotchQuickTextOpen  bool
	NotchSearchQuery      string
	NotchFilterUntagged   bool
	NotchStatusHint       string
	MainBannerToast       string
	SelectedItemID        string

	IngestBusy            bool
	IngestCancelRequested bool
	IngestStatusText      string

	// 刘海只读分组缓存：仅在库修订号、搜索词或未打标开关变化时重建，避免悬停/滚动每帧重复分组。
	cachedRev      int64
	cachedQuery    string
	cachedUntagged bool
	cachedGroups   []model.ItemGroup
}

func NewViewState() *ViewState {
	return &ViewState{}
}

func (v *ViewState) SetIngestBusy(busy bool) {
	v.IngestBusy = busy
	if !busy {
		v.IngestCancelRequested = false
	}
}

func (v *ViewState) MarkIngestCancelRequested() {
	if v.IngestBusy {
		v.IngestCancelRequested = true
	}
}

func (v *ViewState) CanUndoFromBanner(st *core.LibraryStore) bool {
	return st != nil && st.HasUndoableDelete()
}

func (v *ViewState) ApplyNotice(n model.Notice) {
	switch n.Channel {
	case model.NoticeChannelNotch:
		v.NotchStatusHint = n.Text
	default:
		if n.Kind == model.NoticeClear {
			v.MainBannerToast = ""
		} else {
			v.MainBannerToast = n.Text
		}
	}
}

func (v *ViewState) ExpandNotch(st *core.LibraryStore) {
	v.NotchState = NotchPresentationState{Kind: NotchExpanded}
	if st != nil && st.IsLibraryDisconnected {
		v.NotchStatusHint = "数据目录暂时不可达"
	}
}

func (v *ViewState) EnterNotchDropTarget(_ *core.LibraryStore) {
	v.NotchState = NotchPresentationState{Kind: NotchDropTarget}
}

func (v *ViewState) ExitNotchDropTarget() {
	if v.NotchState.Kind == NotchDropTarget {
		if v.IsNotchPinned {
			v.NotchState = NotchPresentationState{Kind: NotchExpanded}
		} else {
			v.NotchState = NotchPresentationState{Kind: NotchCollapsed}
		}
	}
}

func (v *ViewState) EnterOrganizeToast(itemID string) {
	v.NotchState = NotchPresentationState{Kind: NotchOrganizeToast, OrganizeItemID: itemID}
}

func (v *ViewState) DismissOrganizeToast() {
	if v.IsNotchPinned {
		v.NotchState = NotchPresentationState{Kind: NotchExpanded}
		return
	}
	v.NotchState = NotchPresentationState{Kind: NotchCollapsed}
}

func (v *ViewState) CollapseNotchIfUnpinned() {
	if v.IsNotchPinned {
		return
	}
	v.IsNotchQuickTextOpen = false
	v.IsNotchSearchExpanded = false
	v.NotchSearchQuery = ""
	v.NotchState = NotchPresentationState{Kind: NotchCollapsed}
}

func (v *ViewState) ToggleNotchPin() {
	v.IsNotchPinned = !v.IsNotchPinned
	if v.IsNotchPinned && v.NotchState.Kind == NotchCollapsed {
		v.NotchState = NotchPresentationState{Kind: NotchExpanded}
	}
}

func (v *ViewState) ActiveOrganizeItem(st *core.LibraryStore) *model.AssetItem {
	if st == nil || v.NotchState.OrganizeItemID == "" {
		return nil
	}
	item, ok := st.ItemByID(v.NotchState.OrganizeItemID)
	if !ok {
		return nil
	}
	return &item
}

func (v *ViewState) AfterItemRemoved(_ *core.LibraryStore, itemID string, _ int) {
	if v.NotchState.Kind == NotchOrganizeToast && v.NotchState.OrganizeItemID == itemID {
		v.NotchState = NotchPresentationState{Kind: NotchExpanded}
	}
	if v.SelectedItemID == itemID {
		v.SelectedItemID = ""
	}
}

func (v *ViewState) TotalCount(st *core.LibraryStore) int {
	if st == nil {
		return 0
	}
	return st.ItemCount()
}

func (v *ViewState) UntaggedCount(st *core.LibraryStore) int {
	if st == nil {
		return 0
	}
	n := 0
	for _, it := range st.ReadItemsView() {
		if it.IsUntagged() {
			n++
		}
	}
	return n
}

func (v *ViewState) NotchFilteredGroups(st *core.LibraryStore) []model.ItemGroup {
	if st == nil {
		return nil
	}
	rev := st.ReadRevision()
	q := strings.TrimSpace(v.NotchSearchQuery)
	if v.cachedRev == rev && v.cachedQuery == q && v.cachedUntagged == v.NotchFilterUntagged && v.cachedGroups != nil {
		return v.cachedGroups
	}
	items := st.FilterItemsView(model.ItemQuery{
		Text:         q,
		UntaggedOnly: v.NotchFilterUntagged,
		Filter:       model.SidebarFilter{Kind: model.FilterAll},
	})
	groups := model.GroupItems(items)
	v.cachedRev = rev
	v.cachedQuery = q
	v.cachedUntagged = v.NotchFilterUntagged
	v.cachedGroups = groups
	return groups
}

func groupContainsItem(g model.ItemGroup, id string) bool {
	if id == "" {
		return false
	}
	for _, m := range g.Members {
		if m.ID == id {
			return true
		}
	}
	return false
}

func indexOfItem(st *core.LibraryStore, id string) int {
	if st == nil || id == "" {
		return -1
	}
	for i, it := range st.ReadItemsView() {
		if it.ID == id {
			return i
		}
	}
	return -1
}

// notchThumbCache 是专供顶部刘海最近 12 张小卡使用的微型位图缓存（上限 24 张，只读轻缩略图，绝不在 UI 线程解大图）。
type notchThumbCache struct {
	entries map[string]*ui.Bitmap
	order   []string
}

func newNotchThumbCache() *notchThumbCache {
	return &notchThumbCache{entries: make(map[string]*ui.Bitmap, 24)}
}

func (c *notchThumbCache) get(thumbPath string) *ui.Bitmap {
	if c == nil || thumbPath == "" {
		return nil
	}
	if bmp, ok := c.entries[thumbPath]; ok {
		return bmp
	}
	raw, err := os.ReadFile(thumbPath)
	if err != nil || len(raw) == 0 || len(raw) > 2*1024*1024 {
		return nil
	}
	bmp, err := ui.DecodeBitmapScaled(raw, 256)
	if err != nil || bmp == nil {
		return nil
	}
	if len(c.order) >= 24 {
		evict := c.order[0]
		c.order = c.order[1:]
		delete(c.entries, evict)
	}
	c.entries[thumbPath] = bmp
	c.order = append(c.order, thumbPath)
	return bmp
}

func (c *notchThumbCache) evict(path string) {
	if c == nil || path == "" {
		return
	}
	delete(c.entries, path)
}

func (c *notchThumbCache) clear() {
	if c == nil {
		return
	}
	clear(c.entries)
	c.order = c.order[:0]
}

// drawNotchThumb 为刘海小卡或整理小条绘制缩略图；无缩略图时绘制克制的暖色类型徽标。
func drawNotchThumb(c *ui.Context, cache *notchThumbCache, item model.AssetItem, w, h float32) ui.Element {
	if bmp := cache.get(strings.TrimSpace(item.ThumbPath)); bmp != nil {
		return ui.Image(c, bmp).Size(w, h).Clip()
	}
	label := strings.ToUpper(strings.TrimPrefix(item.Ext, "."))
	if label == "" {
		switch item.Kind {
		case model.AssetKindLink:
			label = "LINK"
		case model.AssetKindNote:
			label = "NOTE"
		case model.AssetKindImage:
			label = "IMG"
		default:
			label = "FILE"
		}
	}
	bg := ui.Hex("#3B3A32")
	fg := ColorNotchAccent
	if model.IsXPostItem(item) {
		bg = ui.Hex("#1E2C3A")
		fg = ui.Hex("#58B4F5")
		label = "X"
	}
	box := ui.Box(c).Size(w, h).Background(bg).Center().Clip()
	box.Children(func() {
		ui.Text(c, label).FontSize(10).Bold().TextColor(fg).NoWrap()
	})
	return box
}
