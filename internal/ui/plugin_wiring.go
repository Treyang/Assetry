package appui

import (
	"assetry/internal/core"
	"assetry/internal/core/identity"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/facade"
	"assetry/internal/plugin"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/egoist/mygo"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	pluginSlotBlankAfter   = 30 * time.Second
	pluginSlotDestroyAfter = 5 * time.Minute
)

var (
	errPluginMediaNotFound = fmt.Errorf("%w: 媒体不存在", plugin.ErrNotFound)
	errPluginHostUnavail   = errors.New("host_unavailable: 资产库尚未连接")
	errPluginMgrUninit     = errors.New("插件管理器尚未初始化（资产库未绑定）")
	pluginPageNotifyEvent  = mygo.NewEvent[pluginPageNotifyPayload]("assetry-plugin:event")
)

type pluginSlotState struct {
	PluginID, PageID, Page, ItemID, MountUID string
	X, Y, Width, Height                      float64
	Radii                                    [4]float64
	Visible                                  bool
	HiddenSince                              time.Time
}

func pluginSlotContains(st pluginSlotState, x, y float64) bool {
	return st.Visible && st.Width > 0 && st.Height > 0 && x >= st.X && x <= st.X+st.Width && y >= st.Y && y <= st.Y+st.Height
}

type pluginProtocolDispatcher struct{ ctrl *AppController }
type pluginHostBackend struct{ ctrl *AppController }
type pluginPageNotifyPayload struct {
	Name    string          `json:"name"`
	Payload json.RawMessage `json:"payload"`
}

var _ plugin.HostBackend = (*pluginHostBackend)(nil)

func pluginSlotRecycleDue(st pluginSlotState, now time.Time) (bool, bool) {
	if st.Visible || st.HiddenSince.IsZero() {
		return false, false
	}
	d := now.Sub(st.HiddenSince)
	return d >= pluginSlotBlankAfter, d >= pluginSlotDestroyAfter
}
func pluginNavAllowed(rawURL, pluginID string) bool {
	if rawURL == "about:blank" {
		return true
	}
	u, err := url.Parse(rawURL)
	return err == nil && u.Scheme == plugin.PluginScheme && strings.EqualFold(u.Host, pluginID)
}
func hardenPluginPage(pg *mygo.Page, pluginID string) {
	when(pg != nil, func() {
		pg.OnWillNavigate(func(e *mygo.NavigateEvent) {
			when(e != nil && !pluginNavAllowed(e.URL, pluginID), func() { e.PreventDefault() })
		})
		pg.SetWindowOpenHandler(func(mygo.WindowOpenRequest) *mygo.WindowOptions { return nil })
		pg.OnWillDownload(func(e *mygo.DownloadEvent) { when(e != nil, func() { e.PreventDefault() }) })
		pg.SetPermissionHandler(func(mygo.PermissionRequest) bool { return false })
	})
}
func (a *AppController) currentPluginManager() *plugin.Manager {
	a.pluginMgrMu.RLock()
	defer a.pluginMgrMu.RUnlock()
	return a.pluginMgr
}
func (a *AppController) setPluginManager(mgr *plugin.Manager) {
	a.pluginMgrMu.Lock()
	defer a.pluginMgrMu.Unlock()
	a.pluginMgr = mgr
}
func (a *AppController) requirePluginManager() (*plugin.Manager, error) {
	if mgr := a.currentPluginManager(); mgr != nil {
		return mgr, nil
	}
	return nil, errPluginMgrUninit
}
func (a *AppController) ensurePluginPages() *plugin.PageRegistry {
	return lockGet(&a.pluginPagesMu, func() *plugin.PageRegistry {
		when(a.pluginPages == nil, func() { a.pluginPages = plugin.NewPageRegistry() })
		return a.pluginPages
	})
}
func (a *AppController) initPluginManager() {
	if a == nil || a.store == nil {
		return
	}
	hub := strings.TrimSpace(a.store.HubDataDir())
	if hub == "" {
		return
	}
	mgr, err := plugin.NewManager(hub, core.AppVersion, &pluginHostBackend{ctrl: a})
	if err != nil {
		log.Printf("assetry/plugin: 创建插件管理器失败: %v", err)
		return
	}
	mgr.SetKVCorruptHandler(func(pid, bp string) {
		a.dispatchPlugin(func() {
			a.notifyVueNotice(fmt.Sprintf("插件 %s 的私有数据文件损坏，已保留备份片段（%s）并以空数据重开", pid, filepath.Base(bp)))
		})
	})
	if err := mgr.Scan(); err != nil {
		log.Printf("assetry/plugin: 扫描插件失败: %v", err)
	}
	mgr.RegisterBuiltinDescriptors(builtinNotchEntries())
	a.setPluginManager(mgr)
}
func (a *AppController) pluginTrashFn() func(string) error {
	if a.pluginTrashOverride != nil {
		return a.pluginTrashOverride
	}
	return func(p string) error {
		if _, err := os.Stat(p); err != nil && os.IsNotExist(err) {
			return nil
		}
		_, err := libfs.MoveToSystemTrash(p)
		return err
	}
}
func (a *AppController) pluginHandlerFor(mgr *plugin.Manager) http.Handler {
	return lockGet(&a.pluginHandlerMu, func() http.Handler {
		if a.pluginHandler == nil || a.pluginHandlerMgr != mgr {
			a.pluginHandler, a.pluginHandlerMgr = plugin.NewHandler(mgr, a.ensurePluginPages().IdentityFunc()), mgr
		}
		return a.pluginHandler
	})
}
func (d *pluginProtocolDispatcher) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if mgr := d.ctrl.currentPluginManager(); mgr != nil {
		d.ctrl.pluginHandlerFor(mgr).ServeHTTP(w, r)
		return
	}
	http.Error(w, "插件宿主尚未初始化", http.StatusServiceUnavailable)
}
func (a *AppController) dispatchPlugin(fn func()) {
	when(fn != nil, func() {
		if a.pluginDispatch != nil {
			a.pluginDispatch(fn)
		} else if !a.quittingAtomic.Load() {
			mygo.RunOnMain(fn)
		}
	})
}
func (a *AppController) facadeRunOnMain(fn func()) {
	pick(a.pluginDispatch != nil, a.pluginDispatch, mygo.RunOnMain)(fn)
}
func (a *AppController) pluginClock() time.Time {
	return pick(a.pluginNowFn != nil, a.pluginNowFn, time.Now)()
}
func (a *AppController) afterPluginFunc(d time.Duration, fn func()) func() {
	if a.pluginAfterFunc != nil {
		return a.pluginAfterFunc(d, fn)
	}
	t := time.AfterFunc(d, fn)
	return func() { t.Stop() }
}
func callPluginOnMainValue[T any](a *AppController, ctx context.Context, fn func() (T, error)) (T, error) {
	var zero T
	ctx = pick(ctx == nil, context.Background(), ctx)
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	type res struct {
		v   T
		err error
	}
	done := make(chan res, 1)
	a.dispatchPlugin(func() {
		defer func() {
			if r := recover(); r != nil {
				done <- res{zero, fmt.Errorf("主线程执行异常：%v", r)}
			}
		}()
		if err := ctx.Err(); err != nil {
			done <- res{zero, err}
			return
		}
		v, err := fn()
		done <- res{v, err}
	})
	select {
	case r := <-done:
		return r.v, r.err
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}
func callPluginStore[T any](b *pluginHostBackend, ctx context.Context, fn func(*AppController) (T, error)) (T, error) {
	var zero T
	if b.ctrl == nil || b.ctrl.store == nil {
		return zero, errPluginHostUnavail
	}
	return callPluginOnMainValue(b.ctrl, ctx, func() (T, error) { return fn(b.ctrl) })
}
func (b *pluginHostBackend) dispatch(fn func(*AppController)) {
	when(b.ctrl != nil, func() { b.ctrl.dispatchPlugin(func() { fn(b.ctrl) }) })
}
func (b *pluginHostBackend) HostInfo() plugin.HostInfo {
	if b.ctrl == nil {
		return plugin.HostInfo{HostVersion: core.AppVersion, Theme: "light", Locale: "zh-CN"}
	}
	return b.ctrl.pluginHostInfo()
}
func (a *AppController) pluginHostInfo() plugin.HostInfo {
	a.ensurePrefs()
	p := lockGet(&a.prefsMu, func() UIPreferences { return normalizePreferences(a.prefs) })
	px := clampOrd(int(p.Appearance.FontScale*fontSizeBasePx+0.5), fontSizeMinPx, fontSizeMaxPx)
	mode := p.Appearance.ThemeMode
	theme := pick(mode == "dark" || (mode != "light" && p.Appearance.Preset == AppearancePresetGraphite), "dark", "light")
	return plugin.HostInfo{HostVersion: core.AppVersion, Theme: theme, Locale: "zh-CN", FontFamily: p.Appearance.FontFamily, FontSizePx: px, FontScale: p.Appearance.FontScale}
}
func pluginItemTitle(item model.AssetItem) string {
	if t := strings.TrimSpace(item.Title); t != "" {
		return t
	}
	base := path.Base(filepath.ToSlash(item.RelativePath))
	return strings.TrimSuffix(base, path.Ext(base))
}
func formatRFC3339(t time.Time) string { return pick(t.IsZero(), "", t.UTC().Format(time.RFC3339)) }
func pluginSummaryFromItem(item model.AssetItem) plugin.AssetSummary {
	return plugin.AssetSummary{UID: item.UID, Title: pluginItemTitle(item), Kind: string(item.Kind), Ext: item.Ext, RelativePath: filepath.ToSlash(item.RelativePath), MountUID: item.MountUID, SizeBytes: item.SizeBytes, UpdatedAt: formatRFC3339(item.UpdatedAt)}
}
func pluginDetailFromItem(item model.AssetItem) plugin.AssetDetail {
	return plugin.AssetDetail{UID: item.UID, Title: pluginItemTitle(item), Kind: string(item.Kind), Ext: item.Ext, RelativePath: filepath.ToSlash(item.RelativePath), MountUID: item.MountUID, Note: item.Note, Tags: append([]string(nil), item.Tags...), SizeBytes: item.SizeBytes, CreatedAt: formatRFC3339(item.CreatedAt), UpdatedAt: formatRFC3339(item.UpdatedAt)}
}
func (b *pluginHostBackend) SearchAssets(ctx context.Context, req plugin.AssetSearchRequest) (plugin.AssetSearchResult, error) {
	return callPluginStore(b, ctx, func(a *AppController) (plugin.AssetSearchResult, error) {
		query := model.ItemQuery{Text: strings.TrimSpace(req.Query)}
		if kind := strings.TrimSpace(req.Kind); kind != "" {
			if slices.Contains(model.AllKindGroups(), model.KindGroup(kind)) {
				query.KindGroup = model.KindGroup(kind)
			} else if ext := model.NormalizeExt(kind); ext != "" {
				query.Exts = []string{ext}
			}
		}
		found := a.store.FilterItemsView(query)
		all := make([]model.AssetItem, 0, len(found))
		for _, it := range found {
			if !a.store.IsCollectionBoundItem(it) {
				all = append(all, it) // 插件资产检索不返回收藏夹帖子及其绑定媒体
			}
		}
		limit, offset := min(posOr(req.Limit, 50), 100), max(0, req.Offset)
		items := []plugin.AssetSummary{}
		if offset < len(all) {
			for _, item := range all[offset:min(len(all), offset+limit)] {
				items = append(items, pluginSummaryFromItem(item))
			}
		}
		return plugin.AssetSearchResult{Items: items, Total: len(all)}, nil
	})
}
func (a *AppController) findPluginItem(uid string) (model.AssetItem, error) {
	key := strings.TrimSpace(uid)
	if canonical, ok := identity.ParseULID(key); ok {
		key = canonical
	}
	if item, ok := a.store.ItemByUID(key); ok {
		return item, nil
	}
	return model.AssetItem{}, fmt.Errorf("%w: 条目不存在", plugin.ErrNotFound)
}
func (b *pluginHostBackend) GetAsset(ctx context.Context, uid string) (plugin.AssetDetail, error) {
	return callPluginStore(b, ctx, func(a *AppController) (plugin.AssetDetail, error) {
		item, err := a.findPluginItem(uid)
		if err != nil {
			return plugin.AssetDetail{}, err
		}
		return pluginDetailFromItem(item), nil
	})
}
func (b *pluginHostBackend) ReadAssetText(ctx context.Context, uid string) (plugin.AssetTextResult, error) {
	return callPluginStore(b, ctx, func(a *AppController) (plugin.AssetTextResult, error) {
		item, err := a.findPluginItem(uid)
		if err != nil {
			return plugin.AssetTextResult{}, err
		}
		snap, err := a.store.ReadEditableTextItem(item.ID)
		if err != nil {
			return plugin.AssetTextResult{}, err
		}
		if snap.Size > plugin.MaxAssetTextBytes || len(snap.Content) > plugin.MaxAssetTextBytes {
			return plugin.AssetTextResult{}, errors.New("host_unavailable: 文本超过 1 MiB 上限，未返回")
		}
		return plugin.AssetTextResult{UID: item.UID, Content: snap.Content, SizeBytes: snap.Size, Sha256: snap.Sha256, MtimeNs: strconv.FormatInt(snap.MtimeNs, 10)}, nil
	})
}
func (b *pluginHostBackend) CreateTextAsset(ctx context.Context, req plugin.CreateTextAssetRequest) (plugin.CreatedAssetResult, error) {
	return callPluginStore(b, ctx, func(a *AppController) (plugin.CreatedAssetResult, error) {
		mountUID := strings.TrimSpace(req.Target)
		if mountUID == "inbox" {
			inbox, ok := a.store.InboxMount()
			if !ok {
				return plugin.CreatedAssetResult{}, errors.New("host_unavailable: 内置收件箱不可用")
			}
			mountUID = inbox.UID
		} else if _, ok := a.store.MountByUID(mountUID); !ok {
			return plugin.CreatedAssetResult{}, fmt.Errorf("%w: 目标挂载不存在", plugin.ErrNotFound)
		}
		stem := firstNonEmpty(strings.TrimSuffix(req.Name, path.Ext(req.Name)), "未命名文本")
		content := pick(strings.TrimSpace(req.Content) == "", fmt.Sprintf("# %s\n", stem), req.Content)
		item, err := a.store.CreateMountMarkdown(mountUID, "", stem, content, nil)
		if err != nil {
			return plugin.CreatedAssetResult{}, err
		}
		stored, ok := a.store.ItemByID(item.ID)
		stored = pick(ok, stored, item)
		if pid := strings.TrimSpace(req.PluginID); pid != "" {
			if mgr := a.currentPluginManager(); mgr != nil {
				if err := mgr.RecordOwned(pid, stored.UID); err != nil {
					return plugin.CreatedAssetResult{}, fmt.Errorf("host_unavailable: 登记新建条目归属失败: %w", err)
				}
			}
		}
		a.notifyVueStateChanged("plugin:asset-created")
		a.pumpOCR()
		a.pumpThumb()
		return plugin.CreatedAssetResult{UID: stored.UID, Title: pluginItemTitle(stored), RelativePath: filepath.ToSlash(stored.RelativePath)}, nil
	})
}
func (b *pluginHostBackend) UpdateTextAsset(ctx context.Context, req plugin.UpdateTextAssetRequest) (plugin.UpdatedAssetResult, error) {
	return callPluginStore(b, ctx, func(a *AppController) (plugin.UpdatedAssetResult, error) {
		item, err := a.findPluginItem(req.UID)
		if err != nil {
			return plugin.UpdatedAssetResult{}, err
		}
		var mtimeNs int64
		if raw := strings.TrimSpace(req.Expected.MtimeNs); raw != "" {
			if mtimeNs, err = strconv.ParseInt(raw, 10, 64); err != nil {
				return plugin.UpdatedAssetResult{}, fmt.Errorf("invalid_params: 基线 mtimeNs 格式无效: %w", err)
			}
		}
		updated, snap, err := a.store.SaveEditableTextItem(item.ID, req.Content, libfs.TextFileSnapshot{Size: req.Expected.Size, MtimeNs: mtimeNs, Sha256: strings.TrimSpace(req.Expected.Sha256)})
		if err != nil {
			if errors.Is(err, libfs.ErrExternalConflict) {
				return plugin.UpdatedAssetResult{}, fmt.Errorf("%w: %v", plugin.ErrAssetConflict, err)
			}
			return plugin.UpdatedAssetResult{}, err
		}
		a.notifyVueStateChanged("plugin:asset-updated")
		return plugin.UpdatedAssetResult{UID: updated.UID, SizeBytes: snap.Size, Sha256: snap.Sha256}, nil
	})
}
func (b *pluginHostBackend) ResolveMediaFile(route, rawUID string) (string, error) {
	if b.ctrl == nil || b.ctrl.store == nil {
		return "", errPluginMediaNotFound
	}
	snap := b.ctrl.store.MediaSnapshot()
	canonical, ok := identity.ParseULID(rawUID)
	if snap == nil || !snap.HubMode || !ok {
		return "", errPluginMediaNotFound
	}
	entry, exists := snap.ByUID[canonical]
	if !exists {
		return "", errPluginMediaNotFound
	}
	switch route {
	case "item":
		return pluginVerifyMediaEntry(snap, entry)
	case "thumb":
		if entry.ThumbPath != "" && snap.ThumbsReal != "" && pluginRegularWithin(snap.ThumbsReal, entry.ThumbPath) {
			return entry.ThumbPath, nil
		}
		if entry.Kind != model.AssetKindImage {
			return "", errPluginMediaNotFound
		}
		return pluginVerifyMediaEntry(snap, entry)
	default:
		return "", errPluginMediaNotFound
	}
}
func pluginVerifyMediaEntry(snap *core.MediaSnapshot, entry core.MediaEntry) (string, error) {
	absPath := entry.LocalFilePath
	if info, err := os.Lstat(absPath); absPath == "" || err != nil || !info.Mode().IsRegular() {
		return "", errPluginMediaNotFound
	}
	if (entry.MountRealRoot != "" && pluginTargetWithin(entry.MountRealRoot, absPath)) || (entry.Storage == "managed" && snap.HubRealDir != "" && pluginTargetWithin(snap.HubRealDir, absPath)) {
		return absPath, nil
	}
	return "", errPluginMediaNotFound
}
func pluginRegularWithin(resolvedRoot, target string) bool {
	info, err := os.Lstat(target)
	return err == nil && info.Mode().IsRegular() && pluginTargetWithin(resolvedRoot, target)
}
func pluginTargetWithin(resolvedRoot, target string) bool {
	if resolvedRoot == "" || strings.TrimSpace(target) == "" {
		return false
	}
	realTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(resolvedRoot, filepath.Clean(realTarget))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
func (b *pluginHostBackend) ShowToast(text string) {
	b.dispatch(func(a *AppController) { a.notifyVueNotice(text) })
}
func (b *pluginHostBackend) OpenItem(uid string) {
	b.dispatch(func(a *AppController) { a.openVueItem(uid) })
}
func (b *pluginHostBackend) NotifyNotchBadgeChanged(string) {
	b.dispatch(func(a *AppController) { a.invalidateNotch() })
}
func (b *pluginHostBackend) NotifyPluginPageClose(pid string) {
	b.dispatch(func(a *AppController) {
		a.hidePluginSlotFor(pid)
		a.emitVueEvent(vuePluginPageCloseEvent, map[string]string{"pluginId": pid})
	})
}
func (b *pluginHostBackend) NotifyPluginPageResize(pid string, h int) {
	b.dispatch(func(a *AppController) {
		a.emitVueEvent(vuePluginPageResizeEvent, map[string]string{"pluginId": pid, "height": strconv.Itoa(h)})
	})
}
func (b *pluginHostBackend) OpenSidebarPage(pluginID, pageID string) {
	b.dispatch(func(a *AppController) {
		page := pageID
		if mgr := a.currentPluginManager(); mgr != nil {
			if m := mgr.ManifestOf(pluginID); m != nil {
				for _, c := range m.Contributes.SidebarPages {
					if c.ID == pageID {
						page = c.Page
						break
					}
				}
			}
		}
		a.showVueMainWindow()
		a.emitVueEvent(vueOpenPluginPageEvent, map[string]string{"pluginId": pluginID, "pageId": pageID, "page": page})
	})
}
func pluginPermissionsToStrings(in []plugin.Permission) []string {
	out := make([]string, len(in))
	for i, p := range in {
		out[i] = string(p)
	}
	return out
}
func pluginInfoToDTO(info plugin.PluginInfo, m *plugin.Manifest) facade.PluginInfoDTO {
	dto := facade.PluginInfoDTO{ID: info.ID, Name: info.Name, Version: info.Version, Description: info.Description, Source: info.Source, Enabled: info.Enabled, NeedsReapproval: info.NeedsReapproval, Permissions: pluginPermissionsToStrings(info.Permissions), GrantedPermissions: pluginPermissionsToStrings(info.GrantedPermissions), LoadError: info.LoadError, Warnings: append([]string(nil), info.Warnings...), SidebarPages: []facade.PluginSidebarPageDTO{}, MountViews: []facade.PluginMountViewDTO{}, InspectorSections: []facade.PluginInspectorSectionDTO{}, NotchEntries: []facade.PluginNotchEntryDTO{}}
	if m == nil {
		return dto
	}
	when(m.AssetsWrite != nil, func() {
		dto.AssetsWrite = &facade.PluginAssetsWriteDTO{Targets: append([]string(nil), m.AssetsWrite.Targets...), Kinds: append([]string(nil), m.AssetsWrite.Kinds...)}
	})
	for _, p := range m.Contributes.SidebarPages {
		dto.SidebarPages = append(dto.SidebarPages, facade.PluginSidebarPageDTO{ID: p.ID, Title: p.Title, Page: p.Page, Icon: p.Icon})
	}
	for _, v := range m.Contributes.MountViews {
		dto.MountViews = append(dto.MountViews, facade.PluginMountViewDTO{ID: v.ID, Title: v.Title, Page: v.Page, Match: facade.PluginMountMatchDTO{Templates: append([]string(nil), v.Match.Templates...), Kinds: append([]string(nil), v.Match.Kinds...)}})
	}
	for _, s := range m.Contributes.InspectorSections {
		dto.InspectorSections = append(dto.InspectorSections, facade.PluginInspectorSectionDTO{ID: s.ID, Title: s.Title, Page: s.Page, Match: facade.PluginInspectorMatchDTO{Kinds: append([]string(nil), s.Match.Kinds...), Exts: append([]string(nil), s.Match.Exts...)}, Height: facade.PluginInspectorHeightDTO{Min: s.Height.Min, Max: s.Height.Max}})
	}
	for _, e := range m.Contributes.NotchEntries {
		dto.NotchEntries = append(dto.NotchEntries, facade.PluginNotchEntryDTO{ID: e.ID, Title: e.Title, Icon: e.Icon, Badge: e.Badge, Action: facade.PluginEntryActionDTO{Type: e.Action.Type, Page: e.Action.Page, Route: e.Action.Route, Width: e.Action.Width, Height: e.Action.Height}})
	}
	return dto
}
func (a *AppController) pluginDTOList() []facade.PluginInfoDTO {
	mgr := a.currentPluginManager()
	if mgr == nil {
		return []facade.PluginInfoDTO{}
	}
	infos := mgr.List()
	out := make([]facade.PluginInfoDTO, 0, len(infos))
	for _, info := range infos {
		out = append(out, pluginInfoToDTO(info, mgr.ManifestOf(info.ID)))
	}
	return out
}
func (a *AppController) pluginDTOByID(mgr *plugin.Manager, id string) (facade.PluginInfoDTO, bool) {
	info, ok := mgr.Get(id)
	return pick(ok, pluginInfoToDTO(info, mgr.ManifestOf(id)), facade.PluginInfoDTO{}), ok
}
func (a *AppController) facadeListPlugins() ([]facade.PluginInfoDTO, error) {
	return a.pluginDTOList(), nil
}
func (a *AppController) facadeRescanPlugins() ([]facade.PluginInfoDTO, error) {
	mgr := a.currentPluginManager()
	if mgr == nil {
		a.initPluginManager()
		return a.pluginDTOList(), nil
	}
	if err := mgr.Scan(); err != nil {
		return nil, err
	}
	return a.pluginDTOList(), nil
}
func (a *AppController) facadeEnablePlugin(pluginID string, permissions []string) (facade.PluginInfoDTO, error) {
	mgr, err := a.requirePluginManager()
	if err != nil {
		return facade.PluginInfoDTO{}, err
	}
	var perms []plugin.Permission
	for _, p := range permissions {
		if t := strings.TrimSpace(p); t != "" {
			perms = append(perms, plugin.Permission(t))
		}
	}
	if err := mgr.Enable(pluginID, perms); err != nil {
		return facade.PluginInfoDTO{}, err
	}
	dto, _ := a.pluginDTOByID(mgr, pluginID)
	return dto, nil
}
func (a *AppController) facadeDisablePlugin(pluginID string) (facade.PluginInfoDTO, error) {
	mgr, err := a.requirePluginManager()
	if err != nil {
		return facade.PluginInfoDTO{}, err
	}
	if err := mgr.Disable(pluginID); err != nil {
		return facade.PluginInfoDTO{}, err
	}
	a.hidePluginSlotFor(pluginID)
	dto, _ := a.pluginDTOByID(mgr, pluginID)
	return dto, nil
}
func (a *AppController) facadeUninstallPlugin(pluginID string, removeData bool) error {
	mgr, err := a.requirePluginManager()
	if err != nil {
		return err
	}
	if err := mgr.Uninstall(pluginID, removeData, a.pluginTrashFn()); err != nil {
		return err
	}
	a.hidePluginSlotFor(pluginID)
	return nil
}
func (a *AppController) facadeSetMountPluginView(mountUID, viewKey string) error {
	mgr, err := a.requirePluginManager()
	if err != nil {
		return err
	}
	return mgr.SetMountViewBinding(mountUID, viewKey)
}
func (a *AppController) facadeGetMountPluginView(mountUID string) (string, error) {
	if mgr := a.currentPluginManager(); mgr != nil {
		return mgr.GetMountViewBinding(mountUID), nil
	}
	return "", nil
}
func (a *AppController) pluginSessionFor(pluginID string) *mygo.Session {
	return lockGet(&a.pluginSessionsMu, func() *mygo.Session {
		when(a.pluginSessions == nil, func() { a.pluginSessions = make(map[string]*mygo.Session) })
		if sess, ok := a.pluginSessions[pluginID]; ok {
			return sess
		}
		sess := mygo.NewSession("plugin-" + pluginID)
		a.pluginSessions[pluginID] = sess
		return sess
	})
}
func (a *AppController) compiledPluginRules() *mygo.ContentRules {
	return lockGet(&a.pluginRulesMu, func() *mygo.ContentRules {
		if !a.pluginRulesDone {
			a.pluginRulesDone = true
			if rules, err := mygo.CompileContentRules("assetry-plugin-block", plugin.BuildPluginContentRulesJSON()); err != nil {
				log.Printf("assetry/plugin: 编译内容拦截规则失败，插件槽将不带拦截规则: %v", err)
			} else {
				a.pluginRules = rules
			}
		}
		return a.pluginRules
	})
}
func (a *AppController) setPluginSlot(req facade.PluginSlotRequest) {
	now := a.pluginClock()
	var (
		prev, st pluginSlotState
		wv       *mygo.WebView
	)
	withLock(&a.pluginSlotMu, func() {
		prev = a.pluginSlot
		st = pluginSlotState{PluginID: strings.TrimSpace(req.PluginID), PageID: strings.TrimSpace(req.PageID), Page: strings.TrimSpace(req.Page), ItemID: strings.TrimSpace(req.ItemID), MountUID: strings.TrimSpace(req.MountUID), X: req.X, Y: req.Y, Width: req.Width, Height: req.Height, Radii: req.Radii}
		st.Visible = req.Visible && req.Width > 0 && req.Height > 0 && st.PluginID != "" && st.Page != ""
		st.HiddenSince = pick(st.Visible, time.Time{}, pick(prev.PluginID == st.PluginID && prev.Page == st.Page && !prev.HiddenSince.IsZero(), prev.HiddenSince, now))
		a.pluginSlot = st
		a.schedulePluginSlotTimersLocked(a.bumpPluginSlotGenLocked(), now)
		when(st.Visible && winAlive(a.vueWin) && !a.quitting, func() { wv = a.ensurePluginSlotWebViewLocked(st.PluginID, st.PageID, st.Page) })
	})
	when(winAlive(a.vueWin), func() { a.vueWin.Invalidate() })
	if st.Visible && wv != nil {
		when(prev.PluginID != st.PluginID || prev.Page != st.Page || prev.PageID != st.PageID || prev.ItemID != st.ItemID || prev.MountUID != st.MountUID || !prev.Visible, a.emitPluginContextToSlot)
	} else if !st.Visible && prev.Visible {
		a.emitToPluginSlot("visibility", map[string]any{"visible": false})
	}
}
func (a *AppController) hidePluginSlotFor(pluginID string) {
	st, _ := a.pluginSlotSnapshot()
	when(st.PluginID != "" && st.PluginID == pluginID, func() {
		a.setPluginSlot(facade.PluginSlotRequest{PluginID: st.PluginID, PageID: st.PageID, Page: st.Page, ItemID: st.ItemID, MountUID: st.MountUID, X: st.X, Y: st.Y, Width: st.Width, Height: st.Height})
	})
}
func (a *AppController) bumpPluginSlotGenLocked() uint64 {
	a.pluginSlotGen++
	for _, stop := range a.pluginSlotTimers {
		callIf(stop)
	}
	a.pluginSlotTimers = nil
	return a.pluginSlotGen
}
func (a *AppController) schedulePluginSlotTimersLocked(gen uint64, now time.Time) {
	st := a.pluginSlot
	when(!st.Visible && st.PluginID != "" && !st.HiddenSince.IsZero(), func() {
		el := now.Sub(st.HiddenSince)
		a.pluginSlotTimers = []func(){
			a.afterPluginFunc(max(0, pluginSlotBlankAfter-el), func() { a.dispatchPlugin(func() { a.pluginSlotTimerFired(gen, false) }) }),
			a.afterPluginFunc(max(0, pluginSlotDestroyAfter-el), func() { a.dispatchPlugin(func() { a.pluginSlotTimerFired(gen, true) }) }),
		}
	})
}
func (a *AppController) pluginSlotTimerFired(gen uint64, destroy bool) {
	withLock(&a.pluginSlotMu, func() {
		if gen != a.pluginSlotGen {
			return
		}
		blank, shouldDestroy := pluginSlotRecycleDue(a.pluginSlot, a.pluginClock())
		when(destroy && shouldDestroy, a.destroyPluginSlotLocked)
		when(!destroy && blank, a.blankPluginSlotLocked)
	})
}
func (a *AppController) ensurePluginSlotWebViewLocked(pluginID, pageID, pageRel string) *mygo.WebView {
	if !winAlive(a.vueWin) {
		return nil
	}
	targetURL := plugin.PluginPageURL(pluginID, pageRel)
	if wvAlive(a.pluginSlotWV) && a.pluginSlotFor == pluginID && a.pluginLoadedURL == targetURL {
		return a.pluginSlotWV
	}
	a.destroyPluginSlotLocked()
	bgColor := pick(a.pluginHostInfo().Theme == "dark", "#090A0D", "#FFFFFF")
	if pluginID == plugin.BuiltinDiaryID {
		bgColor = pick(a.pluginHostInfo().Theme == "dark", "#1A1A1A", "#FFFFFF")
	}
	opts := mygo.WebViewOptions{URL: targetURL, BackgroundColor: bgColor, Page: mygo.PageOptions{Untrusted: true, Session: a.pluginSessionFor(pluginID)}}
	if rules := a.compiledPluginRules(); rules != nil {
		opts.Page.ContentRules = []*mygo.ContentRules{rules}
	}
	wv, err := a.vueWin.NewWebView(opts)
	if err != nil {
		log.Printf("assetry/plugin: 创建插件槽 WebView 失败 (%s): %v", pluginID, err)
		return nil
	}
	if pg := wv.Page(); pg != nil {
		hardenPluginPage(pg, pluginID)
		a.ensurePluginPages().Register(pg, plugin.PageContext{PluginID: pluginID, EntryID: pageID, Page: pageRel, Route: targetURL})
	}
	a.pluginSlotWV, a.pluginSlotFor, a.pluginLoadedURL = wv, pluginID, targetURL
	return wv
}
func (a *AppController) blankPluginSlotLocked() {
	when(wvAlive(a.pluginSlotWV) && a.pluginLoadedURL != "about:blank", func() {
		when(a.pluginSlotWV.Page() != nil, func() { _ = a.pluginSlotWV.Page().LoadURL("about:blank") })
		a.pluginLoadedURL = "about:blank"
	})
}
func (a *AppController) destroyPluginSlotLocked() {
	when(a.pluginSlotWV != nil, func() {
		when(a.pluginSlotWV.Page() != nil, func() { a.ensurePluginPages().Unregister(a.pluginSlotWV.Page()) })
		a.pluginSlotWV.Destroy()
		a.pluginSlotWV = nil
	})
	a.pluginSlotFor, a.pluginLoadedURL = "", ""
}
func (a *AppController) cleanupPluginSlot() {
	withLock(&a.pluginSlotMu, func() { a.bumpPluginSlotGenLocked(); a.destroyPluginSlotLocked() })
}
func (a *AppController) clearPluginSlotOnRebind() {
	withLock(&a.pluginSlotMu, func() { a.bumpPluginSlotGenLocked(); a.pluginSlot = pluginSlotState{}; a.destroyPluginSlotLocked() })
	when(winAlive(a.vueWin), func() { a.vueWin.Invalidate() })
}
func (a *AppController) pluginSlotSnapshot() (pluginSlotState, *mygo.WebView) {
	a.pluginSlotMu.Lock()
	defer a.pluginSlotMu.Unlock()
	return a.pluginSlot, a.pluginSlotWV
}
func (a *AppController) setOverlayToasts(toasts []facade.OverlayToastDTO) {
	withLock(&a.pluginSlotMu, func() {
		if len(toasts) == 0 {
			a.overlayToasts = nil
			return
		}
		a.overlayToasts = slices.Clone(toasts)
	})
	when(winAlive(a.vueWin), func() { a.vueWin.Invalidate() })
}
func (a *AppController) overlayToastsSnapshot() []facade.OverlayToastDTO {
	a.pluginSlotMu.Lock()
	defer a.pluginSlotMu.Unlock()
	return slices.Clone(a.overlayToasts)
}
func marshalPluginNotify(payload any) json.RawMessage {
	if data, err := json.Marshal(payload); err == nil {
		return data
	}
	return json.RawMessage("null")
}
func (a *AppController) emitToPluginSlot(name string, payload any) {
	_, wv := a.pluginSlotSnapshot()
	if !wvAlive(wv) || wv.Page() == nil {
		return
	}
	pg := wv.Page()
	_ = pluginPageNotifyEvent.EmitPage(pg, pluginPageNotifyPayload{Name: name, Payload: marshalPluginNotify(payload)})
	if detail, err := json.Marshal(map[string]any{"name": name, "payload": payload}); err == nil {
		_, _ = pg.Eval("window.dispatchEvent(new CustomEvent('assetry:event',{detail:" + string(detail) + "}))")
	}
}
func (a *AppController) emitPluginContextToSlot() {
	st, _ := a.pluginSlotSnapshot()
	info := a.pluginHostInfo()
	p := map[string]any{"theme": info.Theme, "locale": info.Locale, "hostVersion": info.HostVersion, "fontFamily": info.FontFamily, "fontSizePx": info.FontSizePx, "fontScale": info.FontScale, "visible": st.Visible, "pluginId": st.PluginID, "pageId": st.PageID, "itemId": st.ItemID, "mountUid": st.MountUID}
	a.emitToPluginSlot("theme", p)
	a.emitToPluginSlot("context", p)
	a.emitToPluginSlot("visibility", map[string]any{"visible": st.Visible})
}
func (a *AppController) emitPluginThemeToSlot() { a.emitPluginContextToSlot() }
func (a *AppController) notifyPluginAssetsChanged(reason string) {
	st, wv := a.pluginSlotSnapshot()
	if wv == nil || st.PluginID == "" {
		return
	}
	if mgr := a.currentPluginManager(); mgr != nil && mgr.IsEnabled(st.PluginID) && mgr.HasGrantedPermission(st.PluginID, plugin.PermAssetsRead) {
		a.emitToPluginSlot("assets.changed", map[string]any{"reason": reason})
	}
}
func (a *AppController) handleDiaryFileDrop(paths []string, localX, localY float64) {
	if a == nil || len(paths) == 0 {
		return
	}
	mgr := a.currentPluginManager()
	if mgr == nil || !mgr.IsEnabled(plugin.BuiltinDiaryID) {
		return
	}
	go func() {
		saved := make([]string, 0, len(paths))
		errs := make([]string, 0)
		for _, p := range paths {
			rel, _, err := mgr.SaveDiaryAssetFile(p)
			if err != nil {
				msg := strings.TrimPrefix(err.Error(), "bad_request: ")
				errs = append(errs, filepath.Base(p)+"："+msg)
				continue
			}
			saved = append(saved, rel)
		}
		a.dispatchPlugin(func() {
			st, wv := a.pluginSlotSnapshot()
			if st.PluginID != plugin.BuiltinDiaryID || !st.Visible || !wvAlive(wv) {
				if len(errs) > 0 {
					a.notifyVueNotice(strings.Join(errs, "；"))
				}
				return
			}
			a.emitToPluginSlot("diary.drop-assets", map[string]any{
				"x":      localX,
				"y":      localY,
				"paths":  saved,
				"errors": errs,
			})
		})
	}()
}
