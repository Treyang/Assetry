package appui

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/facade"
	"assetry/internal/plugin"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
)

// 挂线行状态与操作（024 Tendedero 形态重做）：
// 所有展示态只写 preferences.json 的 notch.line；
// 点「×」严格只写 UI dismissed（同时触发 Tendedero 下坠动画与空位保稳），绝不触碰 core 删除/移动接口与磁盘。

// lineRecentEntry 最新流缓存行（按修订号惰性刷新，避免每帧全库排序）。
type lineRecentEntry struct {
	UID           string
	ID            string
	CreatedAtNano int64
}

// lineCardAnim 单卡物理动效时间戳状态（纯 UI 展示态）。
type lineCardAnim struct {
	firstSeenAt time.Time
	nudgeAt     time.Time
	nudgeDeg    float64
}

// lineFallingCard 刚点 × 正在下坠的卡片快照（供 550ms 下坠动画绘制）。
type lineFallingCard struct {
	startedAt time.Time
	placement TilePlacement
	item      model.AssetItem
	pinned    bool
}

func (a *AppController) linePrefs() NotchLinePrefs {
	a.ensurePrefs()
	return normalizeNotchLinePrefs(a.prefs.Notch.Line)
}

// saveLinePrefs 在主线程修改挂线偏好并去抖落盘 + 即时刷新挂线窗口尺寸/绘制。
func (a *AppController) saveLinePrefs(mut func(*NotchLinePrefs)) {
	a.ensurePrefs()
	line := normalizeNotchLinePrefs(a.prefs.Notch.Line)
	mut(&line)
	a.prefs.Notch.Line = normalizeNotchLinePrefs(line)
	a.schedulePreferencesSave()
	a.syncNotchWindowBounds()
	a.invalidateNotch()
}

// availableNotchEntries 合并内置常驻入口与已启用插件入口（同一描述符，按 Key 去重）。
func (a *AppController) availableNotchEntries() []plugin.NotchEntryDescriptor {
	seen := map[string]bool{}
	var out []plugin.NotchEntryDescriptor
	add := func(list []plugin.NotchEntryDescriptor) {
		for _, d := range list {
			if d.Key == "" || seen[d.Key] {
				continue
			}
			seen[d.Key] = true
			out = append(out, d)
		}
	}
	add(builtinNotchEntries())
	if mgr := a.currentPluginManager(); mgr != nil {
		add(mgr.NotchEntryDescriptors())
	}
	return out
}

// orderedEnabledEntries 按偏好 Order 排序并过滤已启用居中入口（布局层再截断 6 个）。
func (a *AppController) orderedEnabledEntries() []plugin.NotchEntryDescriptor {
	line := a.linePrefs()
	descs := a.availableNotchEntries()
	type ranked struct {
		desc plugin.NotchEntryDescriptor
		idx  int
	}
	var list []ranked
	for i, d := range descs {
		if !line.EntryEnabled(d.Key) {
			continue
		}
		list = append(list, ranked{d, i})
	}
	sort.SliceStable(list, func(i, j int) bool {
		oi, oj := line.EntryOrder(list[i].desc.Key), line.EntryOrder(list[j].desc.Key)
		if oi != oj {
			return oi < oj
		}
		return list[i].idx < list[j].idx
	})
	out := make([]plugin.NotchEntryDescriptor, 0, len(list))
	for _, r := range list {
		out = append(out, r.desc)
	}
	return out
}

// screenshotsMountID 返回内置截屏挂载 ID（未找到返回 0）。
func (a *AppController) screenshotsMountID() int64 {
	if a == nil || a.store == nil {
		return 0
	}
	if m, ok := a.store.ScreenshotsMount(); ok {
		return m.ID
	}
	return 0
}

// isLineScreenshotItem 判断条目是否属于可挂在挂线左右区的截图/录屏。
// 仅放行图片与录屏视频中来自内置 screenshots/ 挂载或带「截图」标签的条目，排除无关文档/笔记/书签/资产。
func isLineScreenshotItem(item model.AssetItem, screenshotsMountID int64) bool {
	if item.Kind != model.AssetKindImage && item.Kind != model.AssetKindVideo {
		return false
	}
	if screenshotsMountID > 0 && item.MountID == screenshotsMountID {
		return true
	}
	for _, tag := range item.Tags {
		clean := strings.TrimPrefix(strings.TrimSpace(tag), "#")
		if clean == "截图" || strings.EqualFold(clean, "screenshot") {
			return true
		}
	}
	return false
}

// lineRecentEntries 返回按创建时间倒序的最近截图缓存（仅保留截图/录屏，上限 120 条，布局层再过滤截断 30）。
func (a *AppController) lineRecentEntries() []lineRecentEntry {
	if a.store == nil || a.view == nil {
		return nil
	}
	rev := a.store.ReadRevision()
	if a.view.lineRecentRev == rev && a.view.lineRecent != nil {
		return a.view.lineRecent
	}
	shotMountID := a.screenshotsMountID()
	items := a.store.ReadItemsView()
	sorted := make([]model.AssetItem, 0, len(items))
	for _, it := range items {
		if isLineScreenshotItem(it, shotMountID) {
			sorted = append(sorted, it)
		}
	}
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].CreatedAt.After(sorted[j].CreatedAt) })
	out := make([]lineRecentEntry, 0, min(120, len(sorted)))
	for _, it := range sorted {
		if len(out) >= 120 {
			break
		}
		out = append(out, lineRecentEntry{UID: it.UID, ID: it.ID, CreatedAtNano: it.CreatedAt.UnixNano()})
	}
	a.view.lineRecentRev = rev
	a.view.lineRecent = out
	return out
}

// lineItemDimensions 读取条目真实像素比例（优先 SQLite 元信息，其次已缓存位图尺寸，零额外磁盘 IO）。
func (a *AppController) lineItemDimensions(item model.AssetItem) (w, h float32, isNote bool) {
	isNote = isLineNoteItem(item)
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
	switch item.Kind {
	case model.AssetKindNote, model.AssetKindLink, model.AssetKindText, model.AssetKindCode:
		return true
	}
	return false
}

// buildLineLayout 按当前偏好/条目装配 Tendedero 顺绳三区布局输入并执行纯布局。
func (a *AppController) buildLineLayout(screenW float32) LineLayoutResult {
	line := a.linePrefs()
	dismissed := line.DismissedSet()
	var entries []LineEntryInput
	for _, d := range a.orderedEnabledEntries() {
		entries = append(entries, LineEntryInput{Key: d.Key, Style: line.EntryStyle(d.Key, pluginTileStyle(d.DefaultStyle))})
	}
	var pins []LineItemInput
	shotMountID := a.screenshotsMountID()
	if a.store != nil {
		for _, uid := range line.Pins {
			falling := a.lineGapUIDs[uid]
			if !falling && dismissed[uid] {
				continue
			}
			if item, ok := a.store.ItemByUID(uid); ok {
				if !isLineScreenshotItem(item, shotMountID) {
					continue
				}
				iw, ih, isNote := a.lineItemDimensions(item)
				pins = append(pins, LineItemInput{
					UID: uid, Style: line.ItemStyle(uid), CreatedAtNano: item.CreatedAt.UnixNano(),
					ImgW: iw, ImgH: ih, IsNote: isNote, Falling: falling,
				})
			}
		}
	}
	var recent []LineItemInput
	for _, r := range a.lineRecentEntries() {
		falling := a.lineGapUIDs[r.UID]
		var iw, ih float32
		var isNote bool
		if item, ok := a.lineItemByUID(r.UID); ok {
			iw, ih, isNote = a.lineItemDimensions(item)
		}
		recent = append(recent, LineItemInput{
			UID: r.UID, CreatedAtNano: r.CreatedAtNano, Style: line.ItemStyle(r.UID),
			ImgW: iw, ImgH: ih, IsNote: isNote, Falling: falling,
		})
	}
	return LayoutNotchLine(LineLayoutInput{
		ScreenW: screenW, Entries: entries, Pins: pins, Recent: recent,
		ClearedAtNano: line.ClearedAt, Dismissed: dismissed, ScrollX: a.lineScroll.X,
	})
}

// hasLineVisibleContent 判断挂线当前是否有可展示内容（常驻入口或未隐藏的素材）。
func (a *AppController) hasLineVisibleContent() bool {
	if len(a.orderedEnabledEntries()) > 0 {
		return true
	}
	layout := a.buildLineLayout(max(float32(1440), a.lineScreenW))
	for _, pl := range layout.Placements {
		if !pl.Falling {
			return true
		}
	}
	return false
}

// lineExpandedWindowSize 返回 Tendedero 全屏宽透明挂线面板尺寸（宽 = 屏幕可见宽，高含摆动、复制胶囊与整理浮条余量）。
func (a *AppController) lineExpandedWindowSize(screenW float32) (width, height int, layout LineLayoutResult) {
	if screenW <= 0 {
		screenW = 1440
	}
	layout = a.buildLineLayout(screenW)
	width = int(screenW)
	height = int(layout.WindowHeight)
	// 若整理浮条打开，下方多预留轻量磨砂浮条高度（输入展开态再加 44pt）。
	if a.view != nil && a.view.NotchState.Kind == NotchOrganizeToast {
		toastExtra := int(NotchOrganizeHeight) + 28
		if a.organizeEditor != organizeEditorNone {
			toastExtra += 44
		}
		height += toastExtra
	}
	if a.view != nil && a.view.NotchState.Kind == NotchDropTarget && height < int(NotchDropHeight)+56 {
		height = int(NotchDropHeight) + 56
	}
	if height < 210 {
		height = 210
	}
	return width, height, layout
}

// ---- 动效状态辅助 ----

func (a *AppController) ensureLineAnimMaps() {
	if a.lineCardMotion == nil {
		a.lineCardMotion = make(map[string]*lineCardAnim)
	}
	if a.lineFalling == nil {
		a.lineFalling = make(map[string]*lineFallingCard)
	}
	if a.lineGapUIDs == nil {
		a.lineGapUIDs = make(map[string]bool)
	}
}

func (a *AppController) nudgeLineCard(key string, deg float64, now time.Time) {
	a.ensureLineAnimMaps()
	st, ok := a.lineCardMotion[key]
	if !ok {
		st = &lineCardAnim{firstSeenAt: now.Add(-10 * time.Second)}
		a.lineCardMotion[key] = st
	}
	st.nudgeAt = now
	st.nudgeDeg = deg
}

func (a *AppController) closeLineGaps() {
	if len(a.lineGapUIDs) == 0 && len(a.lineFalling) == 0 {
		return
	}
	now := time.Now()
	changed := false
	for uid, fc := range a.lineFalling {
		if now.Sub(fc.startedAt) >= lineFallDuration {
			delete(a.lineFalling, uid)
			delete(a.lineGapUIDs, uid)
			changed = true
		}
	}
	// 无动画中的下坠项时清掉空位，其余卡片平滑合拢。
	if len(a.lineFalling) == 0 && len(a.lineGapUIDs) > 0 {
		clear(a.lineGapUIDs)
		changed = true
	}
	if changed {
		a.invalidateNotch()
	}
}

// ---- 条目操作（主线程） ----

func (a *AppController) lineItemByUID(uid string) (model.AssetItem, bool) {
	if a.store == nil {
		return model.AssetItem{}, false
	}
	return a.store.ItemByUID(strings.TrimSpace(uid))
}

func (a *AppController) setLineHint(text string) {
	if a.view != nil {
		a.view.NotchStatusHint = text
	}
}

// dismissFromLineWithAnim 带下坠动画与空位保稳的移出挂线（核心逻辑与 dismissFromLine 同源：严禁触碰 core 删除）。
// 生产态交由全屏透明飞行覆盖窗绘制 520pt 完整下坠（对齐 Tendedero CaptureFlight.fall，绝不被挂线面板裁切）。
func (a *AppController) dismissFromLineWithAnim(pl TilePlacement, item model.AssetItem) bool {
	if !notchReduceMotion() && pl.UID != "" {
		a.ensureLineAnimMaps()
		a.lineGapUIDs[pl.UID] = true
		if a.appReady {
			a.startCaptureFall(pl, item)
		} else {
			a.lineFalling[pl.UID] = &lineFallingCard{
				startedAt: time.Now(),
				placement: pl,
				item:      item,
				pinned:    pl.Kind == LineTilePin,
			}
		}
	}
	return a.dismissFromLine(pl.UID)
}

// dismissFromLine 点「×」：严格只写 UI dismissed（Pin 同步移除），绝不调用任何 core 写接口。
func (a *AppController) dismissFromLine(uid string) bool {
	uid = strings.TrimSpace(uid)
	if uid == "" {
		return false
	}
	a.saveLinePrefs(func(line *NotchLinePrefs) {
		line.Dismissed = append(line.Dismissed, uid) // normalize 时 FIFO 去重 + 上限修剪
		line.Pins = removeString(line.Pins, uid)
	})
	if a.linePendingDeleteUID == uid {
		a.linePendingDeleteUID = ""
	}
	return true
}

func removeString(in []string, v string) []string {
	out := in[:0:0]
	for _, s := range in {
		if s != v {
			out = append(out, s)
		}
	}
	return out
}

// togglePinFromLine Pin / 取消 Pin（上限 24，满时拒绝并提示）。
func (a *AppController) togglePinFromLine(uid string) bool {
	uid = strings.TrimSpace(uid)
	if uid == "" {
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

// clearDismissedFromLine 重置已隐藏的挂线项（设置页按钮）。
func (a *AppController) clearDismissedFromLine() {
	a.saveLinePrefs(func(l *NotchLinePrefs) { l.Dismissed = nil })
	a.setLineHint("已重置已隐藏的挂线项")
}

// clearFlowFromLine 一键清空挂线右区（写入 ClearedAt，此后新条目重新上挂）。
func (a *AppController) clearFlowFromLine() {
	a.saveLinePrefs(func(l *NotchLinePrefs) { l.ClearedAt = lineNowNano() })
	a.setLineHint("右区已清空，新收容会重新挂上")
}

func lineNowNano() int64 { return time.Now().UnixNano() }

// toggleFeaturedFromLine 标精选 / 入藏：普通条目切换 asset/source；收藏夹条目转存为资产。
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
	target := model.AssetTierAsset
	if item.AssetTier == model.AssetTierAsset {
		target = model.AssetTierSource
	}
	if err := a.store.SetItemsAssetTier([]string{item.ID}, target); err != nil {
		a.setLineHint("切换精选状态失败：" + err.Error())
		a.invalidateNotch()
		return
	}
	if target == model.AssetTierAsset {
		a.setLineHint("已标为精选资产")
	} else {
		a.setLineHint("已放回原始资料")
	}
	a.notifyVueStateChanged("line:tier")
	a.invalidateAll()
}

// deleteItemFromLine 右键「移入废纸篓」：原地文件需二次确认（同条目再点一次确认）。
func (a *AppController) deleteItemFromLine(item model.AssetItem) {
	if a.store == nil {
		return
	}
	finishPerformed := func() {
		a.linePendingDeleteUID = ""
		a.saveLinePrefs(func(l *NotchLinePrefs) { l.Pins = removeString(l.Pins, item.UID) })
		a.setLineHint("已移入废纸篓，可按 Cmd+Z 撤回")
		a.notifyVueStateChanged("line:delete")
		a.invalidateAll()
	}
	if a.linePendingDeleteUID == item.UID {
		if a.store.ConfirmPendingInPlaceDelete() == core.DeletePerformed {
			finishPerformed()
			return
		}
		a.linePendingDeleteUID = ""
		a.setLineHint("删除未执行：废纸篓不可用或索引写入失败，现场已保留")
		a.invalidateNotch()
		return
	}
	switch a.store.DeleteItemGroup(item.ID) {
	case core.DeletePerformed:
		finishPerformed()
	case core.DeleteNeedsInPlaceConfirm:
		a.linePendingDeleteUID = item.UID
		title := item.Title
		if title == "" {
			title = "该条目"
		}
		a.setLineHint(fmt.Sprintf("「%s」含库内原文件，再点一次移入废纸篓确认", title))
		a.invalidateNotch()
	default:
		a.setLineHint("删除未执行：文件夹离线或只读保护，现场已保留")
		a.invalidateNotch()
	}
}

// undoLineDelete Cmd+Z 撤回最近一次挂线删除。
func (a *AppController) undoLineDelete() {
	if a.store == nil || !a.store.HasUndoableDelete() {
		return
	}
	if a.store.UndoLastDelete() != nil {
		a.setLineHint("已撤回删除")
	} else {
		a.setLineHint("撤回失败：原文件位置可能已被占用")
	}
	a.notifyVueStateChanged("line:undo-delete")
	a.invalidateAll()
}

// copyItemFromLine 单击卡片：复制图片/路径/文本到剪贴板，轻晃 3° 并展示 1.2s「✓ 已复制」磨砂胶囊。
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
		text := primaryCopyText(item)
		if text == "" && item.LocalFilePath != "" {
			text = item.LocalFilePath
		}
		func() {
			defer func() { _ = recover() }()
			mygo.Clipboard.WriteText(text)
			copied = true
		}()
	}
	if copied {
		now := time.Now()
		a.lineCopiedKey = tileKey
		a.lineCopiedUntil = now.Add(lineCopiedFlashDur)
		if !notchReduceMotion() && tileKey != "" {
			a.nudgeLineCard(tileKey, 3.0, now)
		}
		a.setLineHint("已复制到剪贴板")
	} else {
		a.setLineHint("复制失败，请稍后再试")
	}
	a.invalidateNotch()
}

// makeLineTransferData 安全拖出数据：强制 Copy 语义由 DragOptions 限定；
// 库内托管文件先克隆到临时副本再拖出，绝不拖走原件；链接项拖 URL 文本；无本地文件拖文本。
func (a *AppController) makeLineTransferData(item model.AssetItem) transfer.Data {
	if item.Kind == model.AssetKindLink {
		if item.SourceURL != "" {
			if d, err := transfer.URLData(item.SourceURL); err == nil {
				return d
			}
		}
		return transfer.TextData(primaryCopyText(item))
	}
	if item.LocalFilePath != "" {
		if _, err := os.Stat(item.LocalFilePath); err == nil {
			if a.isManagedLineFile(item) {
				if tmpPath, err := a.stageLineDragCopy(item.LocalFilePath); err == nil && tmpPath != "" {
					if d, err := transfer.FileData(tmpPath); err == nil {
						return d
					}
				}
			}
			if d, err := transfer.FileData(item.LocalFilePath); err == nil {
				return d
			}
		}
	}
	return transfer.TextData(primaryCopyText(item))
}

func (a *AppController) isManagedLineFile(item model.AssetItem) bool {
	if strings.Contains(strings.ToLower(item.Storage), "managed") {
		return true
	}
	hub := ""
	if a.store != nil {
		hub = a.store.HubDataDir()
	}
	if hub == "" || item.LocalFilePath == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(hub), filepath.Clean(item.LocalFilePath))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// prepareLineDragFile 为挂线拖出准备磁盘文件路径（托管文件优先 APFS clonefile 生成保名临时副本，绝不移走原件）与预览图路径。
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
	if strings.TrimSpace(item.ThumbPath) != "" {
		if _, err := os.Stat(item.ThumbPath); err == nil {
			previewPath = item.ThumbPath
		}
	}
	if previewPath == "" && item.Kind == model.AssetKindImage {
		previewPath = filePath
	}
	return filePath, previewPath
}

// startLineNativeDrag 启动 Tendedero 同款原生 macOS NSURL 文件拖拽，返回 true 表示原生会话已接管。
func (a *AppController) startLineNativeDrag(pl TilePlacement, item model.AssetItem) bool {
	filePath, previewPath := a.prepareLineDragFile(item)
	if filePath == "" {
		return false
	}
	a.lineDragActive = true
	a.lineDraggingUID = pl.UID
	started := beginTendederoFileDrag(a.notchWin, filePath, previewPath, pl.PhotoW, pl.PhotoH, func(_ uint) {
		a.lineDragActive = false
		a.lineDraggingUID = ""
		a.invalidateNotch()
	})
	if !started {
		a.lineDragActive = false
		a.lineDraggingUID = ""
		return false
	}
	if a.notchWin != nil && !a.notchWin.IsDestroyed() {
		// 原生会话成功拉起后立刻设为穿透鼠标，确保挂线正下方的输入框也能流畅接收拖入。
		a.notchWin.SetIgnoreMouseEvents(true)
	}
	a.invalidateNotch()
	return true
}

const maxRetainedLineDragCopies = 20

// stageLineDragCopy 使用进程级临时根 + 递增子目录保留原文件名克隆拖出副本，
// 连拖多张到外部输入框时保留最近 20 份不被互相删除，退出时统一清理。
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
		old := a.lineDragDirs[0]
		a.lineDragDirs = a.lineDragDirs[1:]
		_ = os.RemoveAll(old)
	}
	return dst, nil
}

func (a *AppController) cleanupLineDragTemp() {
	if a.lineDragTempDir != "" {
		_ = os.RemoveAll(a.lineDragTempDir)
		a.lineDragTempDir = ""
	}
	a.lineDragDirs = nil
}

// ---- 入口激活 ----

type miniAnchor struct {
	X, Y, W, H float32
}

func (a *AppController) activateNotchEntry(desc plugin.NotchEntryDescriptor, anchor miniAnchor) {
	switch desc.Action.Type {
	case "mini":
		if desc.Source == "builtin" {
			seg := strings.TrimSpace(desc.Action.Page)
			if seg == "" {
				seg = desc.EntryID
			}
			a.openTrustedMini(seg, desc.Key, anchor)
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

// ---- facade DTO 转换 ----

func tileStyleToDTO(st TileStyle) facade.TileStyleDTO {
	return facade.TileStyleDTO{Size: string(st.Size), Skin: string(st.Skin), Accent: st.Accent}
}

func tileStyleFromDTO(dto facade.TileStyleDTO) TileStyle {
	return TileStyle{Size: TileSize(strings.TrimSpace(dto.Size)), Skin: TileSkin(strings.TrimSpace(dto.Skin)), Accent: strings.TrimSpace(dto.Accent)}
}

func notchLineToDTO(p NotchLinePrefs) facade.NotchLinePrefsDTO {
	p = normalizeNotchLinePrefs(p)
	entries := make([]facade.NotchLineEntryPrefDTO, 0, len(p.Entries))
	for _, e := range p.Entries {
		entries = append(entries, facade.NotchLineEntryPrefDTO{Key: e.Key, Enabled: e.Enabled, Order: e.Order})
	}
	overrides := make(map[string]facade.TileStyleDTO, len(p.StyleOverrides))
	for k, v := range p.StyleOverrides {
		overrides[k] = tileStyleToDTO(v)
	}
	pins := append([]string{}, p.Pins...)
	dismissed := append([]string{}, p.Dismissed...)
	return facade.NotchLinePrefsDTO{
		Entries: entries, StyleOverrides: overrides,
		DefaultItemSize: string(p.DefaultItemSize), DefaultItemSkin: string(p.DefaultItemSkin),
		Pins: pins, Dismissed: dismissed, ClearedAt: p.ClearedAt,
	}
}

func notchLineFromDTO(dto facade.NotchLinePrefsDTO) NotchLinePrefs {
	p := NotchLinePrefs{
		DefaultItemSize: TileSize(strings.TrimSpace(dto.DefaultItemSize)),
		DefaultItemSkin: TileSkin(strings.TrimSpace(dto.DefaultItemSkin)),
		Pins:            append([]string(nil), dto.Pins...),
		Dismissed:       append([]string(nil), dto.Dismissed...),
		ClearedAt:       dto.ClearedAt,
	}
	for _, e := range dto.Entries {
		p.Entries = append(p.Entries, NotchLineEntryPref{Key: e.Key, Enabled: e.Enabled, Order: e.Order})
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
	return dto.ClearedAt == 0 && strings.TrimSpace(dto.DefaultItemSize) == "" && strings.TrimSpace(dto.DefaultItemSkin) == "" &&
		len(dto.Entries) == 0 && len(dto.StyleOverrides) == 0 && len(dto.Pins) == 0 && len(dto.Dismissed) == 0
}

func (a *AppController) availableNotchEntryDTOs() []facade.NotchEntryDescriptorDTO {
	descs := a.availableNotchEntries()
	out := make([]facade.NotchEntryDescriptorDTO, 0, len(descs))
	mgr := a.currentPluginManager()
	for _, d := range descs {
		dto := facade.NotchEntryDescriptorDTO{
			Key: d.Key, Source: d.Source, PluginID: d.PluginID, EntryID: d.EntryID,
			Title: d.Title, IconName: d.IconName,
			Action: facade.PluginEntryActionDTO{
				Type: d.Action.Type, Page: d.Action.Page, Route: d.Action.Route,
				Width: d.Action.Width, Height: d.Action.Height,
			},
			DefaultStyle: tileStyleToDTO(pluginTileStyle(d.DefaultStyle)),
			BadgeEnabled: d.BadgeEnabled,
		}
		if mgr != nil {
			if st, ok := mgr.EntryRuntimeState(d.Key); ok {
				if st.Badge != nil {
					v := *st.Badge
					dto.Badge = &v
				}
				dto.Summary = st.Summary
				if st.Progress != nil {
					v := *st.Progress
					dto.Progress = &v
				}
			}
		}
		out = append(out, dto)
	}
	return out
}
