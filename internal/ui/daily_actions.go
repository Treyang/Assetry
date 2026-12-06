package appui

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// OpenWithApp 描述可用于「打开方式…」菜单的本机应用。
type OpenWithApp struct {
	Name string
	Path string
	ID   string
}

type promptCacheKey struct {
	itemID        string
	updatedAtNano int64
	filePath      string
}

const (
	promptCacheMaxEntries     = 64
	defaultMountWatchDebounce = 500 * time.Millisecond
)

// resolveItemFilePath 返回条目的可用本地文件绝对路径（优先 LocalFilePath，退回 store.ItemAbsPath）。
func (a *AppController) resolveItemFilePath(item model.AssetItem) string {
	if p := strings.TrimSpace(item.LocalFilePath); p != "" {
		return p
	}
	if a.store != nil {
		return strings.TrimSpace(a.store.ItemAbsPath(item))
	}
	return ""
}

// openItemWithDefaultApp 使用系统默认 App 打开本地文件，或用默认浏览器打开纯链接的 SourceURL。
func (a *AppController) openItemWithDefaultApp(item model.AssetItem) bool {
	absPath := a.resolveItemFilePath(item)
	if absPath != "" {
		if _, err := os.Stat(absPath); err == nil {
			openPath := a.shellOpenPathFn
			if openPath == nil {
				openPath = mygo.Shell.OpenPath
			}
			if err := openPath(absPath); err != nil {
				a.view.MainBannerToast = "打开文件失败：" + err.Error()
				a.invalidateAll()
				return false
			}
			return true
		}
	}
	rawURL := strings.TrimSpace(item.SourceURL)
	if strings.HasPrefix(rawURL, "http://") || strings.HasPrefix(rawURL, "https://") {
		openExt := a.shellOpenExternalFn
		if openExt == nil {
			openExt = mygo.Shell.OpenExternal
		}
		if err := openExt(rawURL); err != nil {
			a.view.MainBannerToast = "打开链接失败：" + err.Error()
			a.invalidateAll()
			return false
		}
		return true
	}
	if a.isTextItemReadable(item) {
		return a.openWorkbenchEditor(item.ID)
	}
	a.view.MainBannerToast = "该条目没有可打开的本地文件或来源网址"
	a.invalidateAll()
	return false
}

// revealItemInFinder 在系统访达（Finder）中定位并选中条目对应的原文件。
func (a *AppController) revealItemInFinder(item model.AssetItem) bool {
	absPath := a.resolveItemFilePath(item)
	if absPath == "" {
		a.view.MainBannerToast = "该条目没有关联的本地文件"
		a.invalidateAll()
		return false
	}
	if _, err := os.Stat(absPath); err != nil {
		a.view.MainBannerToast = "原文件不存在，无法在 Finder 中显示"
		a.invalidateAll()
		return false
	}
	showFn := a.shellShowInFolderFn
	if showFn == nil {
		showFn = mygo.Shell.ShowItemInFolder
	}
	showFn(absPath)
	return true
}

// openItemWithApp 使用指定本机应用打开条目对应的本地文件（macOS 通过 open -a，失败安全提示）。
func (a *AppController) openItemWithApp(item model.AssetItem, app OpenWithApp) bool {
	absPath := a.resolveItemFilePath(item)
	if absPath == "" {
		a.view.MainBannerToast = "该条目没有可打开的本地文件"
		a.invalidateAll()
		return false
	}
	if _, err := os.Stat(absPath); err != nil {
		a.view.MainBannerToast = "原文件不存在，无法用指定应用打开"
		a.invalidateAll()
		return false
	}
	runner := a.openWithAppFn
	if runner == nil {
		runner = defaultOpenWithApp
	}
	if err := runner(app, absPath); err != nil {
		a.view.MainBannerToast = fmt.Sprintf("使用 %s 打开失败：%v", app.Name, err)
		a.invalidateAll()
		return false
	}
	return true
}

func defaultOpenWithApp(app OpenWithApp, absPath string) error {
	target := strings.TrimSpace(app.Path)
	if target == "" {
		target = strings.TrimSpace(app.Name)
	}
	if target == "" {
		return fmt.Errorf("未指定应用路径")
	}
	if runtime.GOOS == "darwin" {
		return exec.Command("open", "-a", target, absPath).Start()
	}
	return mygo.Shell.OpenPath(absPath)
}

// escapeMarkdownLinkText 转义 Markdown 链接方括号文本中的特殊字符，保持单行可读。
func escapeMarkdownLinkText(title string) string {
	s := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(title, "\r", " "), "\n", " "))
	if s == "" {
		return "未命名"
	}
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "[", "\\[")
	s = strings.ReplaceAll(s, "]", "\\]")
	return s
}

// fileURLForMarkdown 把本地绝对路径安全编码为 Markdown 可用的 file:// URI（空格与括号均转义）。
func fileURLForMarkdown(absPath string) string {
	cleaned := filepath.Clean(strings.TrimSpace(absPath))
	if abs, err := filepath.Abs(cleaned); err == nil {
		cleaned = abs
	}
	slash := filepath.ToSlash(cleaned)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	u := url.URL{Scheme: "file", Path: slash}
	encoded := u.String()
	// 额外转义括号，避免 Markdown 链接在含 () 的文件名处提前闭合
	encoded = strings.ReplaceAll(encoded, "(", "%28")
	encoded = strings.ReplaceAll(encoded, ")", "%29")
	return encoded
}

// formatItemMarkdownLink 生成可直接粘贴到 Obsidian 或 AI 对话的 Markdown 引用：
//   - 图片文件：![标题](file:///...)
//   - 非图片本地文件：[标题](file:///...)
//   - 纯链接（含 SourceURL）：[标题](https://...)
//   - 纯文字笔记：标题 + 摘要
func formatItemMarkdownLink(item model.AssetItem) string {
	title := strings.TrimSpace(item.Title)
	if title == "" && strings.TrimSpace(item.LocalFilePath) != "" {
		title = filepath.Base(item.LocalFilePath)
	}
	if title == "" {
		title = "未命名"
	}
	escapedTitle := escapeMarkdownLinkText(title)

	if p := strings.TrimSpace(item.LocalFilePath); p != "" {
		fileURL := fileURLForMarkdown(p)
		if item.Kind == model.AssetKindImage {
			return fmt.Sprintf("![%s](%s)", escapedTitle, fileURL)
		}
		return fmt.Sprintf("[%s](%s)", escapedTitle, fileURL)
	}

	if rawURL := strings.TrimSpace(item.SourceURL); rawURL != "" {
		safeURL := strings.ReplaceAll(strings.ReplaceAll(rawURL, "(", "%28"), ")", "%29")
		return fmt.Sprintf("[%s](%s)", escapedTitle, safeURL)
	}

	summary := strings.TrimSpace(item.AISummary)
	if summary == "" {
		summary = strings.TrimSpace(item.Note)
	}
	if summary == "" {
		summary = strings.TrimSpace(item.ExternalPostText)
	}
	summary = truncateRunes(strings.ReplaceAll(strings.ReplaceAll(summary, "\r", ""), "\n\n\n", "\n\n"), 240)
	if summary == "" || summary == title {
		return title
	}
	return fmt.Sprintf("%s\n%s", title, summary)
}

func (a *AppController) writeTextToClipboard(text string) {
	if a.clipboardWriteTextFn != nil {
		a.clipboardWriteTextFn(text)
		return
	}
	mygo.Clipboard.WriteText(text)
}

// copyItemFilePath 复制条目本地文件路径到系统剪贴板并给出即时提示。
func (a *AppController) copyItemFilePath(item model.AssetItem) bool {
	absPath := a.resolveItemFilePath(item)
	if absPath == "" {
		a.view.MainBannerToast = "该条目没有本地文件路径"
		a.invalidateAll()
		return false
	}
	a.writeTextToClipboard(absPath)
	a.markCopied("path-"+item.ID, "已复制文件路径")
	return true
}

// copyItemMarkdownLink 复制条目的 Markdown 引用链接到系统剪贴板并给出即时提示。
func (a *AppController) copyItemMarkdownLink(item model.AssetItem) bool {
	cp := item
	if strings.TrimSpace(cp.LocalFilePath) == "" {
		cp.LocalFilePath = a.resolveItemFilePath(item)
	}
	md := formatItemMarkdownLink(cp)
	if strings.TrimSpace(md) == "" {
		return false
	}
	a.writeTextToClipboard(md)
	a.markCopied("md-"+item.ID, "已复制 Markdown 链接")
	return true
}

// prefetchInstalledApps 后台预取本机已安装应用列表，避免在右键菜单首帧阻塞主线程。
func (a *AppController) prefetchInstalledApps() {
	a.installedAppsMu.Lock()
	if a.installedAppsLoaded || a.installedAppsLoading {
		a.installedAppsMu.Unlock()
		return
	}
	a.installedAppsLoading = true
	a.installedAppsMu.Unlock()

	go func() {
		apps, err := mygo.Shell.InstalledApps()
		var parsed []OpenWithApp
		if err == nil {
			parsed = make([]OpenWithApp, 0, len(apps))
			for _, app := range apps {
				if strings.TrimSpace(app.Name) == "" && strings.TrimSpace(app.Path) == "" {
					continue
				}
				parsed = append(parsed, OpenWithApp{
					Name: app.Name,
					Path: app.Path,
					ID:   app.ID,
				})
			}
		}
		a.installedAppsMu.Lock()
		a.installedApps = parsed
		a.installedAppsLoaded = true
		a.installedAppsLoading = false
		a.installedAppsMu.Unlock()
	}()
}

// candidateAppsForItem 返回适合打开该条目的本机候选应用列表（按类型优选，失败时安全降级）。
func (a *AppController) candidateAppsForItem(item model.AssetItem) []OpenWithApp {
	absPath := a.resolveItemFilePath(item)
	if absPath == "" {
		return nil
	}
	var preferredNames []string
	ext := model.NormalizeExt(item.Ext)
	if ext == "" {
		ext = model.NormalizeExt(filepath.Ext(absPath))
	}
	switch {
	case item.Kind == model.AssetKindImage:
		preferredNames = []string{"Preview", "预览", "Photos", "照片", "Adobe Photoshop", "Figma", "Pixelmator Pro", "Affinity Photo", "Google Chrome", "Safari"}
	case ext == ".pdf":
		preferredNames = []string{"Preview", "预览", "PDF Expert", "Books", "图书", "Google Chrome", "Safari"}
	case item.Kind == model.AssetKindVideo || item.Kind == model.AssetKindAudio:
		preferredNames = []string{"QuickTime Player", "IINA", "VLC", "Music", "音乐"}
	case ext == ".md" || ext == ".markdown" || item.Kind == model.AssetKindNote || item.Kind == model.AssetKindText || item.Kind == model.AssetKindCode || item.Kind == model.AssetKindDoc:
		preferredNames = []string{"Obsidian", "Visual Studio Code", "Cursor", "Zed", "Typora", "Sublime Text", "TextEdit", "文本编辑", "Xcode"}
	default:
		preferredNames = []string{"Preview", "预览", "Visual Studio Code", "Cursor", "TextEdit", "文本编辑", "Finder", "访达"}
	}

	a.installedAppsMu.Lock()
	cached := append([]OpenWithApp(nil), a.installedApps...)
	a.installedAppsMu.Unlock()

	out := make([]OpenWithApp, 0, 8)
	seen := make(map[string]bool, 8)
	addUnique := func(app OpenWithApp) {
		key := strings.ToLower(strings.TrimSpace(app.Path))
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(app.Name))
		}
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		out = append(out, app)
	}

	// 1. 优先从本机已安装应用缓存里按偏好顺序匹配
	if len(cached) > 0 {
		for _, want := range preferredNames {
			wantLow := strings.ToLower(want)
			for _, app := range cached {
				nameLow := strings.ToLower(app.Name)
				baseLow := strings.ToLower(strings.TrimSuffix(filepath.Base(app.Path), ".app"))
				if nameLow == wantLow || baseLow == wantLow || strings.Contains(nameLow, wantLow) {
					addUnique(app)
					break
				}
			}
			if len(out) >= 8 {
				return out
			}
		}
	}

	// 2. 缓存尚未就绪或环境未返回时，温和探测 macOS 常见系统应用路径（仅做轻量 Stat，失败静默跳过）
	if runtime.GOOS == "darwin" && len(out) < 4 {
		fallbackBundles := []struct {
			name string
			path string
		}{
			{"预览", "/System/Applications/Preview.app"},
			{"文本编辑", "/System/Applications/TextEdit.app"},
			{"Obsidian", "/Applications/Obsidian.app"},
			{"Visual Studio Code", "/Applications/Visual Studio Code.app"},
			{"Cursor", "/Applications/Cursor.app"},
			{"QuickTime Player", "/System/Applications/QuickTime Player.app"},
			{"Safari", "/Applications/Safari.app"},
		}
		for _, fb := range fallbackBundles {
			if _, err := os.Stat(fb.path); err == nil {
				addUnique(OpenWithApp{Name: fb.name, Path: fb.path})
			}
			if len(out) >= 6 {
				break
			}
		}
	}
	return out
}

// attachItemContextMenu 为瀑布流卡片、帖子流卡片与文档工作台列表项统一挂载原生右键菜单。
func (a *AppController) attachItemContextMenu(el ui.Element, group model.ItemGroup) {
	cover := group.Cover
	absPath := a.resolveItemFilePath(cover)
	hasFile := absPath != ""
	if hasFile {
		if _, err := os.Stat(absPath); err != nil {
			hasFile = false
		}
	}
	hasURL := strings.HasPrefix(strings.TrimSpace(cover.SourceURL), "http://") ||
		strings.HasPrefix(strings.TrimSpace(cover.SourceURL), "https://")

	isHubMountItem := a.store != nil && a.store.IsHubMode() &&
		cover.Space != model.ItemSpaceCollection && !model.IsCollectionGroup(group)
	mountReadOnly := false
	if isHubMountItem {
		if m, ok := a.store.MountForItem(cover); ok {
			mountReadOnly = !m.Capability.CanWrite() || m.State != model.MountStateOnline || a.store.IsLibraryReadOnly
		}
	}

	el.ContextMenu(func(m *ui.Menu) {
		openItem := m.Item("使用默认应用打开").Disabled(!hasFile && !hasURL && !a.isTextItemReadable(cover))
		if openItem.Chosen() {
			a.view.SelectSingleItem(cover.ID)
			a.openItemWithDefaultApp(cover)
		}

		m.Submenu("打开方式…", func(sub *ui.Menu) {
			apps := a.candidateAppsForItem(cover)
			if !hasFile || len(apps) == 0 {
				sub.Item("暂无可用其他应用").Disabled(true)
				return
			}
			for _, app := range apps {
				app := app
				if sub.Item(app.Name).Chosen() {
					a.view.SelectSingleItem(cover.ID)
					a.openItemWithApp(cover, app)
				}
			}
		})

		if m.Item("在 Finder 中显示").Disabled(!hasFile).Chosen() {
			a.revealItemInFinder(cover)
		}

		m.Separator()

		if m.Item("复制文件路径").Disabled(absPath == "").Chosen() {
			a.copyItemFilePath(cover)
		}
		if m.Item("复制 Markdown 链接").Chosen() {
			a.copyItemMarkdownLink(cover)
		}

		if isHubMountItem {
			m.Separator()
			isAsset := cover.AssetTier == model.AssetTierAsset
			tierLabel := "✦ 标为资产（精选）"
			nextTier := model.AssetTierAsset
			if isAsset {
				tierLabel = "取消精选"
				nextTier = model.AssetTierSource
			}
			if m.Item(tierLabel).Disabled(mountReadOnly).Chosen() {
				a.setGroupAssetTier(group, nextTier)
			}
		}

		m.Separator()
		delLabel := "移入废纸篓"
		isMultiTarget := a.view.SelectedCount() > 1 && a.view.IsGroupSelected(group)
		if isMultiTarget {
			delLabel = fmt.Sprintf("移入废纸篓（已选 %d 项）", a.view.SelectedCount())
		}
		if m.Item(delLabel).Danger().Chosen() {
			if isMultiTarget {
				a.deleteSelectedItems()
			} else {
				a.deleteSingleGroup(group)
			}
		}
	})
}

// makeTransferDataForDrag 生成拖出传输数据：多选态拖动任一已选卡片时打包全部已选组的文件路径批量拖出。
func (a *AppController) makeTransferDataForDrag(group model.ItemGroup) transfer.Data {
	if a.store != nil && a.view != nil && a.view.SelectedCount() > 1 && a.view.IsGroupSelected(group) {
		paths := a.selectedExistingFilePaths()
		if len(paths) > 0 {
			if d, err := transfer.FileData(paths...); err == nil {
				return d
			}
		}
	}
	return makeTransferDataForGroup(group)
}

func (a *AppController) selectedExistingFilePaths() []string {
	if a.store == nil || a.view == nil {
		return nil
	}
	ids := a.view.EffectiveSelectedIDs()
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(ids))
	paths := make([]string, 0, len(ids))
	for _, id := range ids {
		for _, memberID := range a.store.GroupMemberIDs(id) {
			it, ok := a.store.ItemByID(memberID)
			if !ok {
				continue
			}
			p := a.resolveItemFilePath(it)
			if p == "" || seen[p] {
				continue
			}
			if _, err := os.Stat(p); err == nil {
				seen[p] = true
				paths = append(paths, p)
			}
		}
	}
	return paths
}

// MARK: - 检查器生图 Prompt 缓存与只读展示卡片

// cachedImagePromptMetadata 按 (itemID, updatedAt, filePath) 缓存图片 Prompt 元数据，避免每帧重读磁盘。
func (a *AppController) cachedImagePromptMetadata(item model.AssetItem) libfs.PromptMetadata {
	if item.Kind != model.AssetKindImage {
		return libfs.PromptMetadata{}
	}
	absPath := a.resolveItemFilePath(item)
	if absPath == "" {
		return libfs.PromptMetadata{}
	}
	key := promptCacheKey{
		itemID:        item.ID,
		updatedAtNano: item.UpdatedAt.UnixNano(),
		filePath:      absPath,
	}
	if a.promptMetaCache != nil {
		if cached, ok := a.promptMetaCache[key]; ok {
			return cached
		}
	}
	meta := libfs.ReadImagePromptMetadata(absPath)
	if a.promptMetaCache == nil {
		a.promptMetaCache = make(map[promptCacheKey]libfs.PromptMetadata, 16)
	} else if len(a.promptMetaCache) >= promptCacheMaxEntries {
		clear(a.promptMetaCache)
	}
	a.promptMetaCache[key] = meta
	return meta
}

func promptSourceLabel(source string) string {
	switch source {
	case "png_meta":
		return "PNG 元数据"
	case "sibling_md":
		return "同名 .md"
	default:
		return "元数据"
	}
}

func formatPromptCopyText(meta libfs.PromptMetadata) string {
	parts := make([]string, 0, 3)
	if p := strings.TrimSpace(meta.Prompt); p != "" {
		parts = append(parts, p)
	}
	if np := strings.TrimSpace(meta.NegativePrompt); np != "" {
		parts = append(parts, "Negative prompt: "+np)
	}
	if params := strings.TrimSpace(meta.Parameters); params != "" {
		parts = append(parts, params)
	}
	return strings.Join(parts, "\n")
}

// renderInspectorPromptCard 在右侧检查器为包含生图元数据的图片条目展示「生图 Prompt」只读卡片。
func (a *AppController) renderInspectorPromptCard(c *ui.Context, item model.AssetItem) {
	if item.Kind != model.AssetKindImage {
		return
	}
	meta := a.cachedImagePromptMetadata(item)
	if strings.TrimSpace(meta.Prompt) == "" && strings.TrimSpace(meta.NegativePrompt) == "" && strings.TrimSpace(meta.Parameters) == "" {
		return
	}
	copyAll := formatPromptCopyText(meta)
	srcLabel := promptSourceLabel(meta.Source)

	ui.Column(c.Key("insp-prompt-card-" + item.ID)).FillWidth().Gap(5).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "生图 Prompt").FontSize(fs(11)).Bold().TextColor(ColorTextMuted)
			ui.Box(c).Padding(1, 6).Radius(6).Background(ColorSoft).Shrink(0).Children(func() {
				ui.Text(c, srcLabel).FontSize(fs(9.5)).TextColor(ColorTextSecondary).NoWrap()
			})
			ui.Box(c).Grow(1).MinWidth(0)
			a.renderCopySmallBtn(c, "insp-prompt-"+item.ID, copyAll, "复制")
		})
		ui.Column(c).FillWidth().Padding(10).Gap(7).Radius(8).Background(ColorWhite).Border(1, ColorInputBorder).Children(func() {
			if p := strings.TrimSpace(meta.Prompt); p != "" {
				ui.Text(c, p).FontSize(fs(11.5)).LineHeight(1.42).Wrap().Selectable().TextColor(ColorTextPrimary)
			}
			if np := strings.TrimSpace(meta.NegativePrompt); np != "" {
				ui.Column(c).FillWidth().Gap(2).Children(func() {
					ui.Text(c, "反向 Prompt").FontSize(fs(10)).Bold().TextColor(ColorTextMuted)
					ui.Text(c, np).FontSize(fs(11)).LineHeight(1.4).Wrap().Selectable().TextColor(ColorTextSecondary)
				})
			}
			if params := strings.TrimSpace(meta.Parameters); params != "" {
				ui.Column(c).FillWidth().Gap(2).Children(func() {
					ui.Text(c, "生成参数").FontSize(fs(10)).Bold().TextColor(ColorTextMuted)
					ui.Text(c, params).FontSize(fs(10.5)).LineHeight(1.38).Wrap().Selectable().TextColor(ColorTextMuted)
				})
			}
		})
	})
}

// MARK: - 小型文本目录按需递归监听（mygo.WatchFiles + 500ms 去抖）

// syncActiveMountWatch 根据当前侧栏选中的挂载按需启停递归目录监听：
//   - 仅当 Hub 模式、当前位于某个在线挂载且 core.IsSmallTextMount 为 true 时开启；
//   - 运行在无窗口单测模式且未注入测试派发器时跳过真实 FSEvents，杜绝测试泄漏；
//   - 切走挂载或不再满足小型文本目录条件时立即取消监听。
func (a *AppController) syncActiveMountWatch() {
	if a.quitting || a.store == nil || !a.store.IsHubMode() || a.view == nil {
		a.stopActiveMountWatch()
		return
	}
	if a.view.SidebarFilter.Kind != model.FilterByMount || strings.TrimSpace(a.view.SidebarFilter.MountUID) == "" {
		a.stopActiveMountWatch()
		return
	}
	m, ok := a.store.MountByUID(a.view.SidebarFilter.MountUID)
	if !ok || !core.IsSmallTextMount(m, a.store.Items()) {
		a.stopActiveMountWatch()
		return
	}
	win := a.ocrDispatchWindow()
	if win == nil && a.mountWatchDispatch == nil {
		return
	}
	if strings.EqualFold(a.mountWatchUID, m.UID) && a.mountWatchCancel != nil {
		return
	}

	a.stopActiveMountWatch()

	ctx, cancel := context.WithCancel(context.Background())
	watcher, err := mygo.WatchFiles(ctx, m.RootPath, mygo.FileWatchOptions{Recursive: true})
	if err != nil {
		cancel()
		a.mountWatchUID = ""
		a.mountWatchCancel = nil
		if !strings.EqualFold(a.mountWatchWarnedUID, m.UID) {
			a.mountWatchWarnedUID = m.UID
			a.view.MainBannerToast = fmt.Sprintf("文件夹「%s」实时监听未就绪，已降级为切窗自动刷新（%v）", m.DisplayName, err)
		}
		return
	}
	a.mountWatchWarnedUID = ""

	a.mountWatchGen++
	gen := a.mountWatchGen
	a.mountWatchUID = m.UID
	dispatch := a.mountWatchDispatch
	debounce := a.mountWatchDebounce
	if debounce <= 0 {
		debounce = defaultMountWatchDebounce
	}

	var timerMu sync.Mutex
	var debounceTimer *time.Timer
	stopTimer := func() {
		timerMu.Lock()
		if debounceTimer != nil {
			debounceTimer.Stop()
			debounceTimer = nil
		}
		timerMu.Unlock()
	}

	a.mountWatchCancel = func() {
		cancel()
		stopTimer()
		_ = watcher.Close()
	}

	go func(mountUID, mountName string, gen uint64) {
		defer watcher.Close()
		defer stopTimer()
		for {
			events, nErr := watcher.Next(ctx)
			if nErr != nil {
				if ctx.Err() == nil {
					fallback := func() {
						if a.quitting || gen != a.mountWatchGen || !strings.EqualFold(a.mountWatchUID, mountUID) {
							return
						}
						a.mountWatchUID = ""
						a.mountWatchCancel = nil
						if !strings.EqualFold(a.mountWatchWarnedUID, mountUID) {
							a.mountWatchWarnedUID = mountUID
							a.view.MainBannerToast = fmt.Sprintf("文件夹「%s」实时监听已断开，已降级为切窗自动刷新", mountName)
							a.invalidateAll()
						}
					}
					if dispatch != nil {
						dispatch(fallback)
					} else if win != nil {
						win.Update(fallback)
					}
				}
				return
			}
			if len(events) == 0 {
				continue
			}
			timerMu.Lock()
			if ctx.Err() != nil {
				timerMu.Unlock()
				return
			}
			if debounceTimer != nil {
				debounceTimer.Stop()
			}
			debounceTimer = time.AfterFunc(debounce, func() {
				if ctx.Err() != nil {
					return
				}
				trigger := func() {
					if a.quitting || gen != a.mountWatchGen || !strings.EqualFold(a.mountWatchUID, mountUID) {
						return
					}
					a.scanSingleMountAsync(mountUID)
				}
				if dispatch != nil {
					dispatch(trigger)
				} else if win != nil {
					win.Update(trigger)
				}
			})
			timerMu.Unlock()
		}
	}(m.UID, m.DisplayName, gen)
}

// stopActiveMountWatch 立即取消并清理当前活跃的目录递归监听与去抖定时器。
func (a *AppController) stopActiveMountWatch() {
	a.mountWatchGen++
	a.mountWatchUID = ""
	if a.mountWatchCancel != nil {
		a.mountWatchCancel()
		a.mountWatchCancel = nil
	}
}

// keep slices referenced even if refactored later
var _ = slices.Contains[[]string, string]
