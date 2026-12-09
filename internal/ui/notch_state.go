package appui

import (
	"os"
	"strings"

	"assetry/internal/core"
	"assetry/internal/core/model"
	"github.com/egoist/mygo/ui"
)

type NotchStateKind int

const (
	NotchCollapsed NotchStateKind = iota
	NotchExpanded
	NotchDropTarget
	NotchOrganizeToast
)

type NotchPresentationState struct {
	Kind           NotchStateKind
	OrganizeItemID string
}

// ViewState 持有顶部刘海交互态、在途收容提示与桥接横幅文案（主窗状态收口至 Vue 3）。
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

	cachedRev      int64
	cachedQuery    string
	cachedUntagged bool
	cachedGroups   []model.ItemGroup

	// 挂线最新流缓存（017 M3）：按 ReadRevision 惰性刷新（见 line_state.go）。
	lineRecentRev int64
	lineRecent    []lineRecentEntry
}

func NewViewState() *ViewState { return &ViewState{} }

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
	if n.Channel == model.NoticeChannelNotch {
		v.NotchStatusHint = n.Text
		return
	}
	if n.Kind == model.NoticeClear {
		v.MainBannerToast = ""
	} else {
		v.MainBannerToast = n.Text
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

func (v *ViewState) idleNotchState() NotchPresentationState {
	if v.IsNotchPinned {
		return NotchPresentationState{Kind: NotchExpanded}
	}
	return NotchPresentationState{Kind: NotchCollapsed}
}

func (v *ViewState) ExitNotchDropTarget() {
	if v.NotchState.Kind == NotchDropTarget {
		v.NotchState = v.idleNotchState()
	}
}

func (v *ViewState) EnterOrganizeToast(itemID string) {
	v.NotchState = NotchPresentationState{Kind: NotchOrganizeToast, OrganizeItemID: itemID}
}

func (v *ViewState) DismissOrganizeToast() { v.NotchState = v.idleNotchState() }

func (v *ViewState) CollapseNotchIfUnpinned() {
	if v.IsNotchPinned {
		return
	}
	v.IsNotchQuickTextOpen, v.IsNotchSearchExpanded, v.NotchSearchQuery = false, false, ""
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
	if item, ok := st.ItemByID(v.NotchState.OrganizeItemID); ok {
		return &item
	}
	return nil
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
	rev, q := st.ReadRevision(), strings.TrimSpace(v.NotchSearchQuery)
	if v.cachedRev == rev && v.cachedQuery == q && v.cachedUntagged == v.NotchFilterUntagged && v.cachedGroups != nil {
		return v.cachedGroups
	}
	items := st.FilterItemsView(model.ItemQuery{
		Text: q, UntaggedOnly: v.NotchFilterUntagged, Filter: model.SidebarFilter{Kind: model.FilterAll},
	})
	v.cachedRev, v.cachedQuery, v.cachedUntagged, v.cachedGroups = rev, q, v.NotchFilterUntagged, model.GroupItems(items)
	return v.cachedGroups
}

func groupContainsItem(g model.ItemGroup, id string) bool {
	for _, m := range g.Members {
		if id != "" && m.ID == id {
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
		delete(c.entries, c.order[0])
		c.order = c.order[1:]
	}
	c.entries[thumbPath] = bmp
	c.order = append(c.order, thumbPath)
	return bmp
}

func (c *notchThumbCache) evict(path string) {
	if c != nil && path != "" {
		delete(c.entries, path)
	}
}
func (c *notchThumbCache) clear() {
	if c != nil {
		clear(c.entries)
		c.order = c.order[:0]
	}
}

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
	bg, fg := ui.Hex("#3B3A32"), ColorNotchAccent
	if model.IsXPostItem(item) {
		bg, fg, label = ui.Hex("#1E2C3A"), ui.Hex("#58B4F5"), "X"
	}
	box := ui.Box(c).Size(w, h).Background(bg).Center().Clip()
	box.Children(func() { ui.Text(c, label).FontSize(10).Bold().TextColor(fg).NoWrap() })
	return box
}
