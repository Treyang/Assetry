package appui

import (
	"assetry/internal/core"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/facade"
	"assetry/internal/plugin"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const maxRetainedLineDragCopies = 20

type lineRecentEntry struct {
	UID, ID       string
	CreatedAtNano int64
}
type lineCardAnim struct {
	firstSeenAt, nudgeAt time.Time
	nudgeDeg             float64
}
type lineFallingCard struct {
	startedAt time.Time
	placement TilePlacement
	item      model.AssetItem
	pinned    bool
}
type miniAnchor struct{ X, Y, W, H float32 }

func (a *AppController) linePrefs() NotchLinePrefs {
	a.ensurePrefs()
	return normalizeNotchLinePrefs(a.prefs.Notch.Line)
}
func (a *AppController) saveLinePrefs(mut func(*NotchLinePrefs)) {
	a.ensurePrefs()
	line := normalizeNotchLinePrefs(a.prefs.Notch.Line)
	mut(&line)
	a.prefs.Notch.Line = normalizeNotchLinePrefs(line)
	a.schedulePreferencesSave()
	a.syncNotchWindowBounds()
	a.invalidateNotch()
}
func (a *AppController) availableNotchEntries() []plugin.NotchEntryDescriptor {
	seen, out := map[string]bool{}, []plugin.NotchEntryDescriptor(nil)
	add := func(list []plugin.NotchEntryDescriptor) {
		for _, d := range list {
			if d.Key != "" && !seen[d.Key] {
				seen[d.Key], out = true, append(out, d)
			}
		}
	}
	add(builtinNotchEntries())
	when(a.currentPluginManager() != nil, func() { add(a.currentPluginManager().NotchEntryDescriptors()) })
	return out
}
func (a *AppController) orderedEnabledEntries() []plugin.NotchEntryDescriptor {
	line := a.linePrefs()
	type ranked struct {
		desc plugin.NotchEntryDescriptor
		idx  int
	}
	var list []ranked
	for i, d := range a.availableNotchEntries() {
		when(line.EntryEnabled(d.Key), func() { list = append(list, ranked{d, i}) })
	}
	sort.SliceStable(list, func(i, j int) bool {
		oi, oj := line.EntryOrder(list[i].desc.Key), line.EntryOrder(list[j].desc.Key)
		return pick(oi != oj, oi < oj, list[i].idx < list[j].idx)
	})
	out := make([]plugin.NotchEntryDescriptor, len(list))
	for i, r := range list {
		out[i] = r.desc
	}
	return out
}
func (a *AppController) screenshotsMountID() int64 {
	if a != nil && a.store != nil {
		if m, ok := a.store.ScreenshotsMount(); ok {
			return m.ID
		}
	}
	return 0
}
func isLineScreenshotItem(item model.AssetItem, screenshotsMountID int64) bool {
	if item.Kind != model.AssetKindImage && item.Kind != model.AssetKindVideo {
		return false
	}
	if screenshotsMountID > 0 && item.MountID == screenshotsMountID {
		return true
	}
	for _, tag := range item.Tags {
		if c := strings.TrimPrefix(strings.TrimSpace(tag), "#"); c == "截图" || strings.EqualFold(c, "screenshot") {
			return true
		}
	}
	return false
}
func (a *AppController) lineRecentEntries() []lineRecentEntry {
	if a.store == nil || a.view == nil {
		return nil
	}
	rev := a.store.ReadRevision()
	if a.view.lineRecentRev == rev && a.view.lineRecent != nil {
		return a.view.lineRecent
	}
	shotID, items := a.screenshotsMountID(), a.store.ReadItemsView()
	sorted := make([]model.AssetItem, 0, len(items))
	for _, it := range items {
		when(isLineScreenshotItem(it, shotID), func() { sorted = append(sorted, it) })
	}
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].CreatedAt.After(sorted[j].CreatedAt) })
	n := min(120, len(sorted))
	out := make([]lineRecentEntry, n)
	for i, it := range sorted[:n] {
		out[i] = lineRecentEntry{it.UID, it.ID, it.CreatedAt.UnixNano()}
	}
	a.view.lineRecentRev, a.view.lineRecent = rev, out
	return out
}
func (a *AppController) lineItemDimensions(item model.AssetItem) (float32, float32, bool) {
	isNote := isLineNoteItem(item)
	if item.PixelWidth > 0 && item.PixelHeight > 0 {
		return float32(item.PixelWidth), float32(item.PixelHeight), isNote
	}
	if a.bitmaps != nil {
		if bw, bh := a.bitmaps.cachedSize(strings.TrimSpace(item.ThumbPath)); bw > 0 && bh > 0 {
			return bw, bh, isNote
		}
		if item.Kind == model.AssetKindImage {
			if bw, bh := a.bitmaps.cachedSize(strings.TrimSpace(item.LocalFilePath)); bw > 0 && bh > 0 {
				return bw, bh, isNote
			}
		}
	}
	return 0, 0, isNote
}
func isLineNoteItem(item model.AssetItem) bool {
	return item.Kind == model.AssetKindNote || item.Kind == model.AssetKindLink || item.Kind == model.AssetKindText || item.Kind == model.AssetKindCode
}
func (a *AppController) buildLineLayout(screenW float32) LineLayoutResult {
	line := a.linePrefs()
	dismissed, shotID := line.DismissedSet(), a.screenshotsMountID()
	var (
		entries      []LineEntryInput
		pins, recent []LineItemInput
	)
	for _, d := range a.orderedEnabledEntries() {
		entries = append(entries, LineEntryInput{d.Key, line.EntryStyle(d.Key, pluginTileStyle(d.DefaultStyle))})
	}
	if a.store != nil {
		for _, uid := range line.Pins {
			falling := a.lineGapUIDs[uid]
			if !falling && dismissed[uid] {
				continue
			}
			if item, ok := a.store.ItemByUID(uid); ok && isLineScreenshotItem(item, shotID) {
				iw, ih, isNote := a.lineItemDimensions(item)
				pins = append(pins, LineItemInput{uid, line.ItemStyle(uid), item.CreatedAt.UnixNano(), iw, ih, isNote, falling})
			}
		}
	}
	for _, r := range a.lineRecentEntries() {
		var iw, ih float32
		var isNote bool
		if item, ok := a.lineItemByUID(r.UID); ok {
			iw, ih, isNote = a.lineItemDimensions(item)
		}
		recent = append(recent, LineItemInput{r.UID, line.ItemStyle(r.UID), r.CreatedAtNano, iw, ih, isNote, a.lineGapUIDs[r.UID]})
	}
	res := LayoutNotchLine(LineLayoutInput{ScreenW: screenW, Entries: entries, Pins: pins, Recent: recent, ClearedAtNano: line.ClearedAt, Dismissed: dismissed, ScrollX: a.lineScroll.X, FlowSides: a.lineFlowSides})
	a.lineFlowSides = res.AssignedFlowSides
	return res
}
func (a *AppController) hasLineVisibleContent() bool {
	if len(a.orderedEnabledEntries()) > 0 {
		return true
	}
	for _, pl := range a.buildLineLayout(max(float32(1440), a.lineScreenW)).Placements {
		if !pl.Falling {
			return true
		}
	}
	return false
}
func (a *AppController) lineExpandedWindowSize(screenW float32) (int, int, LineLayoutResult) {
	screenW = posOr(screenW, float32(1440))
	layout := a.buildLineLayout(screenW)
	h := int(layout.WindowHeight)
	when(a.view != nil && a.view.NotchState.Kind == NotchOrganizeToast, func() { h += int(NotchOrganizeHeight) + 28 + pick(a.organizeEditor != organizeEditorNone, 44, 0) })
	when(a.view != nil && a.view.NotchState.Kind == NotchDropTarget, func() { h = max(h, int(NotchDropHeight)+56) })
	return int(screenW), max(210, h), layout
}
func (a *AppController) ensureLineAnimMaps() {
	when(a.lineCardMotion == nil, func() { a.lineCardMotion = make(map[string]*lineCardAnim) })
	when(a.lineFalling == nil, func() { a.lineFalling = make(map[string]*lineFallingCard) })
	when(a.lineGapUIDs == nil, func() { a.lineGapUIDs = make(map[string]bool) })
}
func (a *AppController) nudgeLineCard(key string, deg float64, now time.Time) {
	a.ensureLineAnimMaps()
	st, ok := a.lineCardMotion[key]
	if !ok {
		st = &lineCardAnim{firstSeenAt: now.Add(-10 * time.Second)}
		a.lineCardMotion[key] = st
	}
	st.nudgeAt, st.nudgeDeg = now, deg
}
func (a *AppController) closeLineGaps() {
	if len(a.lineGapUIDs) == 0 && len(a.lineFalling) == 0 {
		return
	}
	now, changed := time.Now(), false
	for uid, fc := range a.lineFalling {
		when(now.Sub(fc.startedAt) >= lineFallDuration, func() { delete(a.lineFalling, uid); delete(a.lineGapUIDs, uid); changed = true })
	}
	when(len(a.lineFalling) == 0 && len(a.lineGapUIDs) > 0, func() { clear(a.lineGapUIDs); changed = true })
	when(changed, a.invalidateNotch)
}
func (a *AppController) lineItemByUID(uid string) (model.AssetItem, bool) {
	if a.store == nil {
		return model.AssetItem{}, false
	}
	return a.store.ItemByUID(strings.TrimSpace(uid))
}
func (a *AppController) setLineHint(text string) {
	when(a.view != nil, func() { a.view.NotchStatusHint = text })
}
func (a *AppController) dismissFromLineWithAnim(pl TilePlacement, item model.AssetItem) bool {
	if !notchReduceMotion() && pl.UID != "" {
		a.ensureLineAnimMaps()
		a.lineGapUIDs[pl.UID] = true
		if a.appReady {
			a.startCaptureFall(pl, item)
		} else {
			a.lineFalling[pl.UID] = &lineFallingCard{time.Now(), pl, item, pl.Kind == LineTilePin}
		}
	}
	return a.dismissFromLine(pl.UID)
}
func (a *AppController) dismissFromLine(uid string) bool {
	if uid = strings.TrimSpace(uid); uid == "" {
		return false
	}
	a.saveLinePrefs(func(l *NotchLinePrefs) { l.Dismissed = append(l.Dismissed, uid); l.Pins = removeString(l.Pins, uid) })
	when(a.linePendingDeleteUID == uid, func() { a.linePendingDeleteUID = "" })
	return true
}
func removeString(in []string, v string) []string {
	out := in[:0:0]
	for _, s := range in {
		when(s != v, func() { out = append(out, s) })
	}
	return out
}
func (a *AppController) togglePinFromLine(uid string) bool {
	if uid = strings.TrimSpace(uid); uid == "" {
		return false
	}
	line := a.linePrefs()
	if line.IsPinned(uid) {
		a.saveLinePrefs(func(l *NotchLinePrefs) { l.Pins = removeString(l.Pins, uid) })
		a.setLineHint("已取消固定")
		return true
	}
	if len(line.Pins) >= maxLinePins {
		a.setLineHint(fmt.Sprintf("挂线固定项已满（%d），请先取消一个再固定", maxLinePins))
		a.invalidateNotch()
		return false
	}
	a.saveLinePrefs(func(l *NotchLinePrefs) { l.Pins = append(l.Pins, uid) })
	a.setLineHint("已固定到挂线左区")
	return true
}
func (a *AppController) clearDismissedFromLine() {
	a.saveLinePrefs(func(l *NotchLinePrefs) { l.Dismissed = nil })
	a.setLineHint("已重置已隐藏的挂线项")
}
func (a *AppController) clearFlowFromLine() {
	a.saveLinePrefs(func(l *NotchLinePrefs) { l.ClearedAt = time.Now().UnixNano() })
	a.setLineHint("最近截图已清空，新截屏会重新挂上")
}
func (a *AppController) toggleFeaturedFromLine(item model.AssetItem) {
	if a.store == nil {
		return
	}
	if item.Space == model.ItemSpaceCollection {
		inbox, ok := a.store.InboxMount()
		if !ok {
			a.setLineHint("内置收件箱不可用，暂时无法转存")
			a.invalidateNotch()
			return
		}
		if _, err := a.store.SaveCollectionGroupToAsset(item.ID, inbox.UID); err != nil {
			a.setLineHint("转存为资产失败：" + err.Error())
			a.invalidateNotch()
			return
		}
		a.dismissFromLine(item.UID)
		a.setLineHint("已转存为资产")
		a.notifyVueStateChanged("line:save-collection")
		a.invalidateAll()
		return
	}
	target := pick(item.AssetTier == model.AssetTierAsset, model.AssetTierSource, model.AssetTierAsset)
	if err := a.store.SetItemsAssetTier([]string{item.ID}, target); err != nil {
		a.setLineHint("切换精选状态失败：" + err.Error())
		a.invalidateNotch()
		return
	}
	a.setLineHint(pick(target == model.AssetTierAsset, "已标为精选资产", "已放回原始资料"))
	a.notifyVueStateChanged("line:tier")
	a.invalidateAll()
}
func (a *AppController) deleteItemFromLine(item model.AssetItem) {
	if a.store == nil {
		return
	}
	var fallPl *TilePlacement
	if a.appReady && !notchReduceMotion() {
		layout := a.buildLineLayout(posOr(a.lineScreenW, float32(1440)))
		for i := range layout.Placements {
			if layout.Placements[i].UID == item.UID && !layout.Placements[i].Falling {
				pl := layout.Placements[i]
				fallPl = &pl
				break
			}
		}
	}
	finish := func() {
		when(fallPl != nil, func() { a.startCaptureFall(*fallPl, item) })
		a.linePendingDeleteUID = ""
		a.saveLinePrefs(func(l *NotchLinePrefs) { l.Pins = removeString(l.Pins, item.UID) })
		a.setLineHint("已移入废纸篓，可按 Cmd+Z 撤回")
		a.notifyVueStateChanged("line:delete")
		a.invalidateAll()
	}
	if a.linePendingDeleteUID == item.UID {
		if a.store.ConfirmPendingInPlaceDelete() == core.DeletePerformed {
			finish()
			return
		}
		a.linePendingDeleteUID = ""
		a.setLineHint("删除未执行：废纸篓不可用或索引写入失败，现场已保留")
		a.invalidateNotch()
		return
	}
	switch a.store.DeleteItemGroup(item.ID) {
	case core.DeletePerformed:
		finish()
	case core.DeleteNeedsInPlaceConfirm:
		a.linePendingDeleteUID = item.UID
		a.setLineHint(fmt.Sprintf("「%s」含库内原文件，再点一次移入废纸篓确认", firstNonEmpty(item.Title, "该条目")))
		a.invalidateNotch()
	default:
		a.setLineHint("删除未执行：文件夹离线或只读保护，现场已保留")
		a.invalidateNotch()
	}
}
func (a *AppController) undoLineDelete() {
	if a.store == nil || !a.store.HasUndoableDelete() {
		return
	}
	a.setLineHint(pick(a.store.UndoLastDelete() != nil, "已撤回删除", "撤回失败：原文件位置可能已被占用"))
	a.notifyVueStateChanged("line:undo-delete")
	a.invalidateAll()
}
func (a *AppController) copyItemFromLine(item model.AssetItem, tileKey string) {
	copied := false
	if item.Kind != model.AssetKindLink && item.LocalFilePath != "" {
		if _, err := os.Stat(item.LocalFilePath); err == nil {
			if d, err := transfer.FileData(item.LocalFilePath); err == nil {
				copied = mygo.Clipboard.Write(d) == nil
			}
		}
	}
	if !copied {
		func() {
			defer func() { _ = recover() }()
			mygo.Clipboard.WriteText(firstNonEmpty(primaryCopyText(item), item.LocalFilePath))
			copied = true
		}()
	}
	if copied {
		now := time.Now()
		a.lineCopiedKey, a.lineCopiedUntil = tileKey, now.Add(lineCopiedFlashDur)
		when(!notchReduceMotion() && tileKey != "", func() { a.nudgeLineCard(tileKey, 3.0, now) })
		a.setLineHint("已复制到剪贴板")
	} else {
		a.setLineHint("复制失败，请稍后再试")
	}
	a.invalidateNotch()
}
func (a *AppController) makeLineTransferData(item model.AssetItem) transfer.Data {
	if item.Kind == model.AssetKindLink {
		if item.SourceURL != "" {
			if d, err := transfer.URLData(item.SourceURL); err == nil {
				return d
			}
		}
		return transfer.TextData(primaryCopyText(item))
	}
	if fp, _ := a.prepareLineDragFile(item); fp != "" {
		if d, err := transfer.FileData(fp); err == nil {
			return d
		}
	}
	return transfer.TextData(primaryCopyText(item))
}
func (a *AppController) isManagedLineFile(item model.AssetItem) bool {
	if strings.Contains(strings.ToLower(item.Storage), "managed") {
		return true
	}
	if a.store == nil || a.store.HubDataDir() == "" || item.LocalFilePath == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(a.store.HubDataDir()), filepath.Clean(item.LocalFilePath))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
func (a *AppController) prepareLineDragFile(item model.AssetItem) (filePath, previewPath string) {
	if item.LocalFilePath != "" {
		if _, err := os.Stat(item.LocalFilePath); err == nil {
			filePath = item.LocalFilePath
			if a.isManagedLineFile(item) {
				if tmpPath, err := a.stageLineDragCopy(item.LocalFilePath); err == nil && tmpPath != "" {
					filePath = tmpPath
				}
			}
		}
	}
	if tp := strings.TrimSpace(item.ThumbPath); tp != "" {
		if _, err := os.Stat(tp); err == nil {
			previewPath = tp
		}
	}
	when(previewPath == "" && item.Kind == model.AssetKindImage, func() { previewPath = filePath })
	return filePath, previewPath
}
func (a *AppController) startLineNativeDrag(pl TilePlacement, item model.AssetItem) bool {
	filePath, previewPath := a.prepareLineDragFile(item)
	if filePath == "" {
		return false
	}
	a.lineDragActive, a.lineDraggingUID = true, pl.UID
	if !beginTendederoFileDrag(a.notchWin, filePath, previewPath, pl.PhotoW, pl.PhotoH, func(uint) { a.lineDragActive, a.lineDraggingUID = false, ""; a.invalidateNotch() }) {
		a.lineDragActive, a.lineDraggingUID = false, ""
		return false
	}
	when(winAlive(a.notchWin), func() { a.notchWin.SetIgnoreMouseEvents(true) })
	a.invalidateNotch()
	return true
}
func (a *AppController) stageLineDragCopy(src string) (string, error) {
	if a.lineDragTempDir == "" {
		dir, err := os.MkdirTemp("", "assetry-line-drag-*")
		if err != nil {
			return "", err
		}
		a.lineDragTempDir = dir
	}
	a.lineDragSeq++
	sub := filepath.Join(a.lineDragTempDir, fmt.Sprintf("%d", a.lineDragSeq))
	if err := os.MkdirAll(sub, 0o700); err != nil {
		return "", err
	}
	dst := filepath.Join(sub, filepath.Base(src))
	if _, err := libfs.CloneOrCopyFile(src, dst); err != nil {
		_ = os.RemoveAll(sub)
		return "", err
	}
	a.lineDragDirs = append(a.lineDragDirs, sub)
	for len(a.lineDragDirs) > maxRetainedLineDragCopies {
		_ = os.RemoveAll(a.lineDragDirs[0])
		a.lineDragDirs = a.lineDragDirs[1:]
	}
	return dst, nil
}
func (a *AppController) cleanupLineDragTemp() {
	when(a.lineDragTempDir != "", func() { _ = os.RemoveAll(a.lineDragTempDir); a.lineDragTempDir = "" })
	a.lineDragDirs = nil
}
func (a *AppController) activateNotchEntry(desc plugin.NotchEntryDescriptor, anchor miniAnchor) {
	switch desc.Action.Type {
	case "mini":
		if desc.Source == "builtin" {
			a.openTrustedMini(firstNonEmpty(desc.Action.Page, desc.EntryID), desc.Key, anchor)
		} else {
			a.openPluginMini(desc, anchor)
		}
	case "main":
		if desc.PluginID != "" {
			(&pluginHostBackend{ctrl: a}).OpenSidebarPage(desc.PluginID, desc.EntryID)
			return
		}
		a.showVueMainWindow()
	default:
		a.showVueMainWindow()
	}
}
func (a *AppController) openVueLineFilter(filter string) {
	a.showVueMainWindow()
	a.emitVueEvent(vueLineFilterEvent, map[string]string{"filter": filter})
}
func tileStyleToDTO(st TileStyle) facade.TileStyleDTO {
	return facade.TileStyleDTO{Size: string(st.Size), Skin: string(st.Skin), Accent: st.Accent}
}
func tileStyleFromDTO(dto facade.TileStyleDTO) TileStyle {
	return TileStyle{TileSize(strings.TrimSpace(dto.Size)), TileSkin(strings.TrimSpace(dto.Skin)), strings.TrimSpace(dto.Accent)}
}
func notchLineToDTO(p NotchLinePrefs) facade.NotchLinePrefsDTO {
	p = normalizeNotchLinePrefs(p)
	entries, overrides := make([]facade.NotchLineEntryPrefDTO, len(p.Entries)), make(map[string]facade.TileStyleDTO, len(p.StyleOverrides))
	for i, e := range p.Entries {
		entries[i] = facade.NotchLineEntryPrefDTO{Key: e.Key, Enabled: e.Enabled, Order: e.Order}
	}
	for k, v := range p.StyleOverrides {
		overrides[k] = tileStyleToDTO(v)
	}
	return facade.NotchLinePrefsDTO{Entries: entries, StyleOverrides: overrides, DefaultItemSize: string(p.DefaultItemSize), DefaultItemSkin: string(p.DefaultItemSkin), Pins: append([]string{}, p.Pins...), Dismissed: append([]string{}, p.Dismissed...), ClearedAt: p.ClearedAt}
}
func notchLineFromDTO(dto facade.NotchLinePrefsDTO) NotchLinePrefs {
	p := NotchLinePrefs{DefaultItemSize: TileSize(strings.TrimSpace(dto.DefaultItemSize)), DefaultItemSkin: TileSkin(strings.TrimSpace(dto.DefaultItemSkin)), Pins: append([]string(nil), dto.Pins...), Dismissed: append([]string(nil), dto.Dismissed...), ClearedAt: dto.ClearedAt}
	for _, e := range dto.Entries {
		p.Entries = append(p.Entries, NotchLineEntryPref{e.Key, e.Enabled, e.Order})
	}
	if len(dto.StyleOverrides) > 0 {
		p.StyleOverrides = make(map[string]TileStyle, len(dto.StyleOverrides))
		for k, v := range dto.StyleOverrides {
			p.StyleOverrides[k] = tileStyleFromDTO(v)
		}
	}
	return normalizeNotchLinePrefs(p)
}
func notchLineDTOIsZero(dto facade.NotchLinePrefsDTO) bool {
	return dto.ClearedAt == 0 && strings.TrimSpace(dto.DefaultItemSize) == "" && strings.TrimSpace(dto.DefaultItemSkin) == "" && len(dto.Entries) == 0 && len(dto.StyleOverrides) == 0 && len(dto.Pins) == 0 && len(dto.Dismissed) == 0
}
func (a *AppController) availableNotchEntryDTOs() []facade.NotchEntryDescriptorDTO {
	descs, mgr := a.availableNotchEntries(), a.currentPluginManager()
	out := make([]facade.NotchEntryDescriptorDTO, 0, len(descs))
	for _, d := range descs {
		dto := facade.NotchEntryDescriptorDTO{Key: d.Key, Source: d.Source, PluginID: d.PluginID, EntryID: d.EntryID, Title: d.Title, IconName: d.IconName, Action: facade.PluginEntryActionDTO{Type: d.Action.Type, Page: d.Action.Page, Route: d.Action.Route, Width: d.Action.Width, Height: d.Action.Height}, DefaultStyle: tileStyleToDTO(pluginTileStyle(d.DefaultStyle)), BadgeEnabled: d.BadgeEnabled}
		if mgr != nil {
			if st, ok := mgr.EntryRuntimeState(d.Key); ok {
				dto.Summary = st.Summary
				when(st.Badge != nil, func() { v := *st.Badge; dto.Badge = &v })
				when(st.Progress != nil, func() { v := *st.Progress; dto.Progress = &v })
			}
		}
		out = append(out, dto)
	}
	return out
}
