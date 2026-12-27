package appui

import (
	"assetry/internal/core"
	"assetry/internal/core/model"
	"github.com/egoist/mygo/ui"
	"os"
	"strings"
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
type ViewState struct {
	NotchState                                                                                                                         NotchPresentationState
	IsNotchPinned, IsNotchSearchExpanded, IsNotchQuickTextOpen, NotchFilterUntagged, IngestBusy, IngestCancelRequested, cachedUntagged bool
	NotchSearchQuery, NotchStatusHint, MainBannerToast, SelectedItemID, IngestStatusText, cachedQuery                                  string
	cachedRev, lineRecentRev                                                                                                           int64
	cachedGroups                                                                                                                       []model.ItemGroup
	lineRecent                                                                                                                         []lineRecentEntry
}
type notchThumbCache struct {
	entries  map[string]*ui.Bitmap
	order    []string
	excerpts map[string]string
}

func NewViewState() *ViewState { return &ViewState{} }
func (v *ViewState) SetIngestBusy(busy bool) {
	v.IngestBusy = busy
	when(!busy, func() { v.IngestCancelRequested = false })
}
func (v *ViewState) MarkIngestCancelRequested() {
	when(v.IngestBusy, func() { v.IngestCancelRequested = true })
}
func (v *ViewState) CanUndoFromBanner(st *core.LibraryStore) bool {
	return st != nil && st.HasUndoableDelete()
}
func (v *ViewState) ApplyNotice(n model.Notice) {
	if n.Channel == model.NoticeChannelNotch {
		v.NotchStatusHint = n.Text
		return
	}
	v.MainBannerToast = pick(n.Kind == model.NoticeClear, "", n.Text)
}
func (v *ViewState) ExpandNotch(st *core.LibraryStore) {
	v.NotchState = NotchPresentationState{Kind: NotchExpanded}
	when(st != nil && st.IsLibraryDisconnected, func() { v.NotchStatusHint = "数据目录暂时不可达" })
}
func (v *ViewState) EnterNotchDropTarget(*core.LibraryStore) {
	v.NotchState = NotchPresentationState{Kind: NotchDropTarget}
}
func (v *ViewState) idleNotchState() NotchPresentationState {
	return NotchPresentationState{Kind: pick(v.IsNotchPinned, NotchExpanded, NotchCollapsed)}
}
func (v *ViewState) ExitNotchDropTarget() {
	when(v.NotchState.Kind == NotchDropTarget, func() { v.NotchState = v.idleNotchState() })
}
func (v *ViewState) EnterOrganizeToast(id string) {
	v.NotchState = NotchPresentationState{Kind: NotchOrganizeToast, OrganizeItemID: id}
}
func (v *ViewState) DismissOrganizeToast() { v.NotchState = v.idleNotchState() }
func (v *ViewState) CollapseNotchIfUnpinned() {
	when(!v.IsNotchPinned, func() {
		v.IsNotchQuickTextOpen, v.IsNotchSearchExpanded, v.NotchSearchQuery, v.NotchState = false, false, "", NotchPresentationState{Kind: NotchCollapsed}
	})
}
func (v *ViewState) ToggleNotchPin() {
	v.IsNotchPinned = !v.IsNotchPinned
	when(v.IsNotchPinned && v.NotchState.Kind == NotchCollapsed, func() { v.NotchState = NotchPresentationState{Kind: NotchExpanded} })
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
func (v *ViewState) AfterItemRemoved(_ *core.LibraryStore, id string, _ int) {
	when(v.NotchState.Kind == NotchOrganizeToast && v.NotchState.OrganizeItemID == id, func() { v.NotchState = NotchPresentationState{Kind: NotchExpanded} })
	when(v.SelectedItemID == id, func() { v.SelectedItemID = "" })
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
		if st.IsCollectionBoundItem(it) {
			continue
		}
		when(it.IsUntagged(), func() { n++ })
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
	items := st.FilterItemsView(model.ItemQuery{Text: q, UntaggedOnly: v.NotchFilterUntagged, Filter: model.SidebarFilter{Kind: model.FilterAll}})
	kept := make([]model.AssetItem, 0, len(items))
	for _, it := range items {
		if !st.IsCollectionBoundItem(it) {
			kept = append(kept, it) // 收藏夹帖子及其绑定媒体不混入资产列表
		}
	}
	items = kept
	v.cachedRev, v.cachedQuery, v.cachedUntagged, v.cachedGroups = rev, q, v.NotchFilterUntagged, model.GroupItems(items)
	return v.cachedGroups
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
func newNotchThumbCache() *notchThumbCache {
	return &notchThumbCache{entries: make(map[string]*ui.Bitmap, 32), excerpts: make(map[string]string, 32)}
}
func (c *notchThumbCache) get(thumbPath string) *ui.Bitmap {
	if c == nil || thumbPath == "" {
		return nil
	}
	if bmp, ok := c.entries[thumbPath]; ok {
		return bmp
	}
	raw, err := os.ReadFile(thumbPath)
	if err != nil || len(raw) == 0 || len(raw) > 4*1024*1024 {
		return nil
	}
	bmp, err := ui.DecodeBitmapScaled(raw, 420)
	if err != nil || bmp == nil {
		return nil
	}
	when(len(c.order) >= 32, func() { delete(c.entries, c.order[0]); c.order = c.order[1:] })
	c.entries[thumbPath], c.order = bmp, append(c.order, thumbPath)
	return bmp
}
func (c *notchThumbCache) cachedSize(p string) (float32, float32) {
	if c != nil && p != "" {
		if bmp := c.entries[p]; bmp != nil {
			w, h := bmp.Size()
			return float32(w), float32(h)
		}
	}
	return 0, 0
}
func (c *notchThumbCache) getForItem(item model.AssetItem) *ui.Bitmap {
	if bmp := c.get(strings.TrimSpace(item.ThumbPath)); bmp != nil {
		return bmp
	}
	if item.Kind == model.AssetKindImage {
		return c.get(strings.TrimSpace(item.LocalFilePath))
	}
	return nil
}
func (c *notchThumbCache) evict(p string) {
	when(c != nil && p != "", func() { delete(c.entries, p); delete(c.excerpts, p) })
}
func (c *notchThumbCache) clear() {
	when(c != nil, func() { clear(c.entries); clear(c.excerpts); c.order = c.order[:0] })
}
func (c *notchThumbCache) textExcerpt(p string) string {
	p = strings.TrimSpace(p)
	if c == nil || p == "" {
		return ""
	}
	if s, ok := c.excerpts[p]; ok {
		return s
	}
	f, err := os.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	buf := make([]byte, 1024)
	n, _ := f.Read(buf)
	if n <= 0 {
		return ""
	}
	when(len(c.excerpts) >= 32, func() { clear(c.excerpts) })
	c.excerpts[p] = strings.TrimSpace(string(buf[:n]))
	return c.excerpts[p]
}

var notchThumbKindLabels = map[model.AssetKind]string{model.AssetKindLink: "LINK", model.AssetKindNote: "NOTE", model.AssetKindImage: "IMG"}

func drawNotchThumb(c *ui.Context, cache *notchThumbCache, item model.AssetItem, w, h float32) ui.Element {
	if bmp := cache.getForItem(item); bmp != nil {
		return ui.Image(c, bmp).Size(w, h).Clip()
	}
	label := firstNonEmpty(strings.ToUpper(strings.TrimPrefix(item.Ext, ".")), notchThumbKindLabels[item.Kind], "FILE")
	bg, fg := ui.RGBA(64, 62, 56, 0.82), ColorNotchWhite
	when(model.IsXPostItem(item), func() { bg, fg, label = ui.Hex("#1E2C3A"), ui.Hex("#58B4F5"), "X" })
	box := ui.Box(c).Size(w, h).Background(bg).Center().Clip()
	box.Children(func() { ui.Text(c, label).FontSize(10).Bold().TextColor(fg).NoWrap() })
	return box
}
