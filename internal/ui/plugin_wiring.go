package appui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

	"assetry/internal/core"
	"assetry/internal/core/identity"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/facade"
	"assetry/internal/plugin"
	"github.com/egoist/mygo"
)

// 017 M2-B 插件宿主接线：
//   - pluginHostBackend 实现 plugin.HostBackend 窄接口（全部资产读写经主线程 LibraryStore，
//     绝不向插件泄漏本地绝对路径；ResolveMediaFile 无锁直读 MediaSnapshot）；
//   - 单一复用 Untrusted 插件槽（per-plugin Session + ContentRules + 导航/下载/权限/开窗全拒绝）；
//   - facade 插件管理 IPC 回调（List/Rescan/Enable/Disable/Uninstall/SetMountView/SetSlot）。
//
// 安全红线（与规格一致）：插件页永不进受信 Vue 页面（禁 iframe）；插件槽 WebView 必须
// Untrusted 且每插件独立 Session；本文件只在 internal/ui 落地，不污染 internal/plugin 的 R6 边界。

// pluginSlotBlankAfter 插件槽隐藏超过此时长自动导航 about:blank 回收页面内存。
const pluginSlotBlankAfter = 30 * time.Second

// pluginSlotDestroyAfter 插件槽隐藏超过此时长自动销毁 WebView 并注销登记。
const pluginSlotDestroyAfter = 5 * time.Minute

// pluginSlotState 插件槽当前逻辑状态（由 Vue 占位宿主经 SetPluginSlot 上报）。
type pluginSlotState struct {
	PluginID    string
	PageID      string
	Page        string
	ItemID      string
	MountUID    string
	X           float64
	Y           float64
	Width       float64
	Height      float64
	Visible     bool
	HiddenSince time.Time
}

// pluginSlotRecycleDue 纯函数：按隐藏时长判断应执行 blank 回收 / destroy 回收（便于无头单测）。
func pluginSlotRecycleDue(st pluginSlotState, now time.Time) (blank bool, destroy bool) {
	if st.Visible || st.HiddenSince.IsZero() {
		return false, false
	}
	elapsed := now.Sub(st.HiddenSince)
	return elapsed >= pluginSlotBlankAfter, elapsed >= pluginSlotDestroyAfter
}

// pluginNavAllowed 插件页导航白名单：仅同源 assetry-plugin://<pluginID>/... 与 about:blank。
func pluginNavAllowed(rawURL, pluginID string) bool {
	if rawURL == "about:blank" {
		return true
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	return u.Scheme == plugin.PluginScheme && strings.EqualFold(u.Host, pluginID)
}

// ---- 插件管理器生命周期 ----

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

func (a *AppController) ensurePluginPages() *plugin.PageRegistry {
	a.pluginPagesMu.Lock()
	defer a.pluginPagesMu.Unlock()
	if a.pluginPages == nil {
		a.pluginPages = plugin.NewPageRegistry()
	}
	return a.pluginPages
}

// initPluginManager 按当前 Hub 数据目录初始化/重绑插件管理器并执行 Scan（库绑定与 Hub 迁移后调用）。
func (a *AppController) initPluginManager() {
	if a == nil || a.store == nil {
		return
	}
	hub := strings.TrimSpace(a.store.HubDataDir())
	if hub == "" {
		return
	}
	backend := &pluginHostBackend{ctrl: a}
	mgr, err := plugin.NewManager(hub, core.AppVersion, backend)
	if err != nil {
		log.Printf("assetry/plugin: 创建插件管理器失败: %v", err)
		return
	}
	mgr.SetKVCorruptHandler(func(pluginID, backupPath string) {
		a.dispatchPlugin(func() {
			a.notifyVueNotice(fmt.Sprintf("插件 %s 的私有数据文件损坏，已保留备份片段（%s）并以空数据重开", pluginID, filepath.Base(backupPath)))
		})
	})
	if err := mgr.Scan(); err != nil {
		log.Printf("assetry/plugin: 扫描插件失败: %v", err)
	}
	// 017 M3：内置居中入口经同一描述符登记，挂线与插件入口统一渲染/激活。
	mgr.RegisterBuiltinDescriptors(builtinNotchEntries())
	a.setPluginManager(mgr)
}

func (a *AppController) pluginTrashFn() func(path string) error {
	if a.pluginTrashOverride != nil {
		return a.pluginTrashOverride
	}
	return func(p string) error {
		if _, err := os.Stat(p); err != nil && os.IsNotExist(err) {
			return nil // 私有数据目录从未创建（未启用过）时视为已清理
		}
		_, err := libfs.MoveToSystemTrash(p)
		return err
	}
}

// pluginHandlerFor 返回绑定当前管理器的协议处理器（管理器重绑后自动换发新处理器，限流器随之重置）。
func (a *AppController) pluginHandlerFor(mgr *plugin.Manager) http.Handler {
	a.pluginHandlerMu.Lock()
	defer a.pluginHandlerMu.Unlock()
	if a.pluginHandler != nil && a.pluginHandlerMgr == mgr {
		return a.pluginHandler
	}
	h := plugin.NewHandler(mgr, a.ensurePluginPages().IdentityFunc())
	a.pluginHandler, a.pluginHandlerMgr = h, mgr
	return h
}

// pluginProtocolDispatcher assetry-plugin:// 协议分发器：按当前管理器委托处理，
// 避免 sync.Once 注册时管理器尚未创建（启动顺序：协议注册早于开库绑定）。
type pluginProtocolDispatcher struct{ ctrl *AppController }

func (d *pluginProtocolDispatcher) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	mgr := d.ctrl.currentPluginManager()
	if mgr == nil {
		http.Error(w, "插件宿主尚未初始化", http.StatusServiceUnavailable)
		return
	}
	d.ctrl.pluginHandlerFor(mgr).ServeHTTP(w, r)
}

// ---- 主线程投递辅助（插件 RPC 在协议 goroutine 执行，资产读写必须回主线程串行） ----

func (a *AppController) dispatchPlugin(fn func()) {
	if fn == nil {
		return
	}
	if a.pluginDispatch != nil {
		a.pluginDispatch(fn)
		return
	}
	if !a.quittingAtomic.Load() {
		mygo.RunOnMain(fn)
	}
}

// facadeRunOnMain facade 主线程投递：生产走 mygo.RunOnMain；单测注入 pluginDispatch 同步执行器时随之同步，
// 让 buildFacadeService 的真实接线可在无 GUI 事件循环下验证。
func (a *AppController) facadeRunOnMain(fn func()) {
	if a.pluginDispatch != nil {
		a.pluginDispatch(fn)
		return
	}
	mygo.RunOnMain(fn)
}

func (a *AppController) pluginClock() time.Time {
	if a.pluginNowFn != nil {
		return a.pluginNowFn()
	}
	return time.Now()
}

func (a *AppController) afterPluginFunc(d time.Duration, fn func()) func() {
	if a.pluginAfterFunc != nil {
		return a.pluginAfterFunc(d, fn)
	}
	timer := time.AfterFunc(d, fn)
	return func() { timer.Stop() }
}

// callPluginOnMainValue 在主线程同步执行 fn 并取回结果（ctx 取消时放弃等待）。
func callPluginOnMainValue[T any](a *AppController, ctx context.Context, fn func() (T, error)) (T, error) {
	var zero T
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	type result struct {
		v   T
		err error
	}
	done := make(chan result, 1)
	a.dispatchPlugin(func() {
		defer func() {
			if r := recover(); r != nil {
				done <- result{zero, fmt.Errorf("主线程执行异常：%v", r)}
			}
		}()
		if err := ctx.Err(); err != nil {
			done <- result{zero, err}
			return
		}
		v, err := fn()
		done <- result{v, err}
	})
	select {
	case r := <-done:
		return r.v, r.err
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}

// ---- HostBackend 实现 ----

type pluginHostBackend struct {
	ctrl *AppController
}

var _ plugin.HostBackend = (*pluginHostBackend)(nil)

func (b *pluginHostBackend) HostInfo() plugin.HostInfo {
	if b.ctrl == nil {
		return plugin.HostInfo{HostVersion: core.AppVersion, Theme: "light", Locale: "zh-CN"}
	}
	return b.ctrl.pluginHostInfo()
}

func (a *AppController) pluginHostInfo() plugin.HostInfo {
	theme := "light"
	a.ensurePrefs()
	a.prefsMu.Lock()
	preset := a.prefs.Appearance.Preset
	a.prefsMu.Unlock()
	if preset == AppearancePresetGraphite {
		theme = "dark"
	}
	return plugin.HostInfo{HostVersion: core.AppVersion, Theme: theme, Locale: "zh-CN"}
}

func pluginItemTitle(item model.AssetItem) string {
	if t := strings.TrimSpace(item.Title); t != "" {
		return t
	}
	base := path.Base(filepath.ToSlash(item.RelativePath))
	ext := path.Ext(base)
	return strings.TrimSuffix(base, ext)
}

func pluginSummaryFromItem(item model.AssetItem) plugin.AssetSummary {
	updated := ""
	if !item.UpdatedAt.IsZero() {
		updated = item.UpdatedAt.UTC().Format(time.RFC3339)
	}
	return plugin.AssetSummary{
		UID:          item.UID,
		Title:        pluginItemTitle(item),
		Kind:         string(item.Kind),
		Ext:          item.Ext,
		RelativePath: filepath.ToSlash(item.RelativePath),
		MountUID:     item.MountUID,
		SizeBytes:    item.SizeBytes,
		UpdatedAt:    updated,
	}
}

func pluginDetailFromItem(item model.AssetItem) plugin.AssetDetail {
	created, updated := "", ""
	if !item.CreatedAt.IsZero() {
		created = item.CreatedAt.UTC().Format(time.RFC3339)
	}
	if !item.UpdatedAt.IsZero() {
		updated = item.UpdatedAt.UTC().Format(time.RFC3339)
	}
	tags := append([]string(nil), item.Tags...)
	return plugin.AssetDetail{
		UID:          item.UID,
		Title:        pluginItemTitle(item),
		Kind:         string(item.Kind),
		Ext:          item.Ext,
		RelativePath: filepath.ToSlash(item.RelativePath),
		MountUID:     item.MountUID,
		Note:         item.Note,
		Tags:         tags,
		SizeBytes:    item.SizeBytes,
		CreatedAt:    created,
		UpdatedAt:    updated,
	}
}

func (b *pluginHostBackend) SearchAssets(ctx context.Context, req plugin.AssetSearchRequest) (plugin.AssetSearchResult, error) {
	a := b.ctrl
	if a == nil || a.store == nil {
		return plugin.AssetSearchResult{}, fmt.Errorf("host_unavailable: 资产库尚未连接")
	}
	return callPluginOnMainValue(a, ctx, func() (plugin.AssetSearchResult, error) {
		query := model.ItemQuery{Text: strings.TrimSpace(req.Query)}
		kind := strings.TrimSpace(req.Kind)
		if kind != "" {
			if slices.Contains(model.AllKindGroups(), model.KindGroup(kind)) {
				query.KindGroup = model.KindGroup(kind)
			} else if ext := model.NormalizeExt(kind); ext != "" {
				query.Exts = []string{ext}
			}
		}
		all := a.store.FilterItemsView(query)
		total := len(all)
		limit := req.Limit
		if limit <= 0 {
			limit = 50
		}
		if limit > 100 {
			limit = 100
		}
		offset := req.Offset
		if offset < 0 {
			offset = 0
		}
		items := []plugin.AssetSummary{}
		if offset < total {
			end := min(total, offset+limit)
			for _, item := range all[offset:end] {
				items = append(items, pluginSummaryFromItem(item))
			}
		}
		return plugin.AssetSearchResult{Items: items, Total: total}, nil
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
	a := b.ctrl
	if a == nil || a.store == nil {
		return plugin.AssetDetail{}, fmt.Errorf("host_unavailable: 资产库尚未连接")
	}
	return callPluginOnMainValue(a, ctx, func() (plugin.AssetDetail, error) {
		item, err := a.findPluginItem(uid)
		if err != nil {
			return plugin.AssetDetail{}, err
		}
		return pluginDetailFromItem(item), nil
	})
}

func (b *pluginHostBackend) ReadAssetText(ctx context.Context, uid string) (plugin.AssetTextResult, error) {
	a := b.ctrl
	if a == nil || a.store == nil {
		return plugin.AssetTextResult{}, fmt.Errorf("host_unavailable: 资产库尚未连接")
	}
	return callPluginOnMainValue(a, ctx, func() (plugin.AssetTextResult, error) {
		item, err := a.findPluginItem(uid)
		if err != nil {
			return plugin.AssetTextResult{}, err
		}
		snap, err := a.store.ReadEditableTextItem(item.ID)
		if err != nil {
			return plugin.AssetTextResult{}, err
		}
		if snap.Size > plugin.MaxAssetTextBytes || len(snap.Content) > plugin.MaxAssetTextBytes {
			return plugin.AssetTextResult{}, fmt.Errorf("host_unavailable: 文本超过 1 MiB 上限，未返回")
		}
		return plugin.AssetTextResult{
			UID:       item.UID,
			Content:   snap.Content,
			SizeBytes: snap.Size,
			Sha256:    snap.Sha256,
			MtimeNs:   strconv.FormatInt(snap.MtimeNs, 10),
		}, nil
	})
}

// CreateTextAsset 在白名单目标（"inbox" 内置收件箱或已授权可写挂载 UID）新建文本资产并落库。
// 复用 CreateMountMarkdown 同步权威原语；.txt 名称同样落 .md 文件（标题取文件名 stem），
// 返回的 RelativePath 是库内相对路径，绝不含绝对路径。归属登记（owned.json）由 RPC 层紧随其后完成。
func (b *pluginHostBackend) CreateTextAsset(ctx context.Context, req plugin.CreateTextAssetRequest) (plugin.CreatedAssetResult, error) {
	a := b.ctrl
	if a == nil || a.store == nil {
		return plugin.CreatedAssetResult{}, fmt.Errorf("host_unavailable: 资产库尚未连接")
	}
	return callPluginOnMainValue(a, ctx, func() (plugin.CreatedAssetResult, error) {
		target := strings.TrimSpace(req.Target)
		mountUID := target
		if target == "inbox" {
			inbox, ok := a.store.InboxMount()
			if !ok {
				return plugin.CreatedAssetResult{}, fmt.Errorf("host_unavailable: 内置收件箱不可用")
			}
			mountUID = inbox.UID
		} else if _, ok := a.store.MountByUID(mountUID); !ok {
			return plugin.CreatedAssetResult{}, fmt.Errorf("%w: 目标挂载不存在", plugin.ErrNotFound)
		}
		stem := strings.TrimSuffix(req.Name, path.Ext(req.Name))
		if strings.TrimSpace(stem) == "" {
			stem = "未命名文本"
		}
		content := req.Content
		if strings.TrimSpace(content) == "" {
			content = fmt.Sprintf("# %s\n", stem)
		}
		item, err := a.store.CreateMountMarkdown(mountUID, "", stem, content, nil)
		if err != nil {
			return plugin.CreatedAssetResult{}, err
		}
		stored, ok := a.store.ItemByID(item.ID)
		if !ok {
			stored = item
		}
		// 归属登记与落库在同一主线程回调内同步完成：RPC 协程随后即便被取消，
		// 已提交资产也绝不会出现「已落库未登记归属」的孤儿窗口（Add 幂等，RPC 层再登记一次无害）。
		if pluginID := strings.TrimSpace(req.PluginID); pluginID != "" {
			if mgr := a.currentPluginManager(); mgr != nil {
				if err := mgr.RecordOwned(pluginID, stored.UID); err != nil {
					return plugin.CreatedAssetResult{}, fmt.Errorf("host_unavailable: 登记新建条目归属失败: %w", err)
				}
			}
		}
		a.notifyVueStateChanged("plugin:asset-created")
		a.pumpOCR()
		a.pumpThumb()
		return plugin.CreatedAssetResult{
			UID:          stored.UID,
			Title:        pluginItemTitle(stored),
			RelativePath: filepath.ToSlash(stored.RelativePath),
		}, nil
	})
}

// UpdateTextAsset 复用 SaveEditableTextItem 三元组基线校验；冲突映射 ErrAssetConflict，缺失映射 ErrNotFound。
// owned.json 归属校验已在 RPC 层完成（未登记条目在到达此处前即被拒绝）。
func (b *pluginHostBackend) UpdateTextAsset(ctx context.Context, req plugin.UpdateTextAssetRequest) (plugin.UpdatedAssetResult, error) {
	a := b.ctrl
	if a == nil || a.store == nil {
		return plugin.UpdatedAssetResult{}, fmt.Errorf("host_unavailable: 资产库尚未连接")
	}
	return callPluginOnMainValue(a, ctx, func() (plugin.UpdatedAssetResult, error) {
		item, err := a.findPluginItem(req.UID)
		if err != nil {
			return plugin.UpdatedAssetResult{}, err
		}
		var mtimeNs int64
		if raw := strings.TrimSpace(req.Expected.MtimeNs); raw != "" {
			parsed, perr := strconv.ParseInt(raw, 10, 64)
			if perr != nil {
				return plugin.UpdatedAssetResult{}, fmt.Errorf("invalid_params: 基线 mtimeNs 格式无效: %w", perr)
			}
			mtimeNs = parsed
		}
		expected := libfs.TextFileSnapshot{Size: req.Expected.Size, MtimeNs: mtimeNs, Sha256: strings.TrimSpace(req.Expected.Sha256)}
		updated, snap, err := a.store.SaveEditableTextItem(item.ID, req.Content, expected)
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

// ResolveMediaFile 无锁解析媒体文件（与 facade/media_handler.go 同等级校验：ULID 规范化、
// MediaSnapshot 命中、Lstat 普通文件、EvalSymlinks 落在挂载真实根/Hub 真实根内）。
func (b *pluginHostBackend) ResolveMediaFile(route, rawUID string) (string, error) {
	a := b.ctrl
	if a == nil || a.store == nil {
		return "", fmt.Errorf("%w: 媒体不存在", plugin.ErrNotFound)
	}
	snap := a.store.MediaSnapshot()
	if snap == nil || !snap.HubMode {
		return "", fmt.Errorf("%w: 媒体不存在", plugin.ErrNotFound)
	}
	canonical, ok := identity.ParseULID(rawUID)
	if !ok {
		return "", fmt.Errorf("%w: 媒体不存在", plugin.ErrNotFound)
	}
	entry, exists := snap.ByUID[canonical]
	if !exists {
		return "", fmt.Errorf("%w: 媒体不存在", plugin.ErrNotFound)
	}
	notFound := func() (string, error) { return "", fmt.Errorf("%w: 媒体不存在", plugin.ErrNotFound) }
	switch route {
	case "item":
		return pluginVerifyMediaEntry(snap, entry)
	case "thumb":
		if entry.ThumbPath != "" && snap.ThumbsReal != "" && pluginRegularWithin(snap.ThumbsReal, entry.ThumbPath) {
			return entry.ThumbPath, nil
		}
		if entry.Kind != model.AssetKindImage {
			return notFound()
		}
		return pluginVerifyMediaEntry(snap, entry)
	default:
		return notFound()
	}
}

func pluginVerifyMediaEntry(snap *core.MediaSnapshot, entry core.MediaEntry) (string, error) {
	absPath := entry.LocalFilePath
	if absPath == "" {
		return "", fmt.Errorf("%w: 媒体不存在", plugin.ErrNotFound)
	}
	if info, err := os.Lstat(absPath); err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("%w: 媒体不存在", plugin.ErrNotFound)
	}
	if (entry.MountRealRoot != "" && pluginTargetWithin(entry.MountRealRoot, absPath)) ||
		(entry.Storage == "managed" && snap.HubRealDir != "" && pluginTargetWithin(snap.HubRealDir, absPath)) {
		return absPath, nil
	}
	return "", fmt.Errorf("%w: 媒体不存在", plugin.ErrNotFound)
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
	a := b.ctrl
	if a == nil {
		return
	}
	a.dispatchPlugin(func() { a.notifyVueNotice(text) })
}

func (b *pluginHostBackend) OpenItem(uid string) {
	a := b.ctrl
	if a == nil {
		return
	}
	a.dispatchPlugin(func() { a.openVueItem(uid) })
}

// OpenSidebarPage 主线程打开主窗，推 assetry:open-plugin-page 事件让 Vue 主窗切换到该插件侧栏页。
func (b *pluginHostBackend) OpenSidebarPage(pluginID, pageID string) {
	a := b.ctrl
	if a == nil {
		return
	}
	a.dispatchPlugin(func() {
		page := pageID
		if mgr := a.currentPluginManager(); mgr != nil {
			if manifest := mgr.ManifestOf(pluginID); manifest != nil {
				for _, contrib := range manifest.Contributes.SidebarPages {
					if contrib.ID == pageID {
						page = contrib.Page
						break
					}
				}
			}
		}
		a.showVueMainWindow()
		a.emitVueEvent(vueOpenPluginPageEvent, map[string]string{
			"pluginId": pluginID, "pageId": pageID, "page": page,
		})
	})
}

func (b *pluginHostBackend) NotifyNotchBadgeChanged(key string) {
	_ = key
	a := b.ctrl
	if a == nil {
		return
	}
	// 角标实时状态已写入 Manager.EntryRuntimeState；此处只刷新原生刘海绘制（M3 挂线读取同一状态）。
	// 不走 assetry:changed 全量刷新，避免便签每键去抖都触发主窗重检索。
	a.dispatchPlugin(func() { a.invalidateNotch() })
}

func (b *pluginHostBackend) NotifyPluginPageClose(pluginID string) {
	a := b.ctrl
	if a == nil {
		return
	}
	a.dispatchPlugin(func() {
		a.hidePluginSlotFor(pluginID)
		a.emitVueEvent(vuePluginPageCloseEvent, map[string]string{"pluginId": pluginID})
	})
}

func (b *pluginHostBackend) NotifyPluginPageResize(pluginID string, height int) {
	a := b.ctrl
	if a == nil {
		return
	}
	a.dispatchPlugin(func() {
		a.emitVueEvent(vuePluginPageResizeEvent, map[string]string{
			"pluginId": pluginID, "height": strconv.Itoa(height),
		})
	})
}

// ---- facade 插件管理 IPC 回调实现（供 buildFacadeService 注入） ----

func pluginPermissionsToStrings(in []plugin.Permission) []string {
	out := make([]string, 0, len(in))
	for _, p := range in {
		out = append(out, string(p))
	}
	return out
}

func pluginInfoToDTO(info plugin.PluginInfo, manifest *plugin.Manifest) facade.PluginInfoDTO {
	dto := facade.PluginInfoDTO{
		ID:                 info.ID,
		Name:               info.Name,
		Version:            info.Version,
		Description:        info.Description,
		Source:             info.Source,
		Enabled:            info.Enabled,
		NeedsReapproval:    info.NeedsReapproval,
		Permissions:        pluginPermissionsToStrings(info.Permissions),
		GrantedPermissions: pluginPermissionsToStrings(info.GrantedPermissions),
		LoadError:          info.LoadError,
		Warnings:           append([]string(nil), info.Warnings...),
		SidebarPages:       []facade.PluginSidebarPageDTO{},
		MountViews:         []facade.PluginMountViewDTO{},
		InspectorSections:  []facade.PluginInspectorSectionDTO{},
		NotchEntries:       []facade.PluginNotchEntryDTO{},
	}
	if manifest == nil {
		return dto
	}
	if manifest.AssetsWrite != nil {
		dto.AssetsWrite = &facade.PluginAssetsWriteDTO{
			Targets: append([]string(nil), manifest.AssetsWrite.Targets...),
			Kinds:   append([]string(nil), manifest.AssetsWrite.Kinds...),
		}
	}
	for _, p := range manifest.Contributes.SidebarPages {
		dto.SidebarPages = append(dto.SidebarPages, facade.PluginSidebarPageDTO{ID: p.ID, Title: p.Title, Page: p.Page, Icon: p.Icon})
	}
	for _, v := range manifest.Contributes.MountViews {
		dto.MountViews = append(dto.MountViews, facade.PluginMountViewDTO{
			ID: v.ID, Title: v.Title, Page: v.Page,
			Match: facade.PluginMountMatchDTO{
				Templates: append([]string(nil), v.Match.Templates...),
				Kinds:     append([]string(nil), v.Match.Kinds...),
			},
		})
	}
	for _, s := range manifest.Contributes.InspectorSections {
		dto.InspectorSections = append(dto.InspectorSections, facade.PluginInspectorSectionDTO{
			ID: s.ID, Title: s.Title, Page: s.Page,
			Match: facade.PluginInspectorMatchDTO{
				Kinds: append([]string(nil), s.Match.Kinds...),
				Exts:  append([]string(nil), s.Match.Exts...),
			},
			Height: facade.PluginInspectorHeightDTO{Min: s.Height.Min, Max: s.Height.Max},
		})
	}
	for _, e := range manifest.Contributes.NotchEntries {
		dto.NotchEntries = append(dto.NotchEntries, facade.PluginNotchEntryDTO{
			ID: e.ID, Title: e.Title, Icon: e.Icon, Badge: e.Badge,
			Action: facade.PluginEntryActionDTO{Type: e.Action.Type, Page: e.Action.Page, Route: e.Action.Route, Width: e.Action.Width, Height: e.Action.Height},
		})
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
	if !ok {
		return facade.PluginInfoDTO{}, false
	}
	return pluginInfoToDTO(info, mgr.ManifestOf(id)), true
}

func (a *AppController) facadeListPlugins() ([]facade.PluginInfoDTO, error) {
	return a.pluginDTOList(), nil
}

func (a *AppController) facadeRescanPlugins() ([]facade.PluginInfoDTO, error) {
	mgr := a.currentPluginManager()
	if mgr == nil {
		a.initPluginManager()
		mgr = a.currentPluginManager()
		if mgr == nil {
			return []facade.PluginInfoDTO{}, nil
		}
		return a.pluginDTOList(), nil
	}
	if err := mgr.Scan(); err != nil {
		return nil, err
	}
	return a.pluginDTOList(), nil
}

func (a *AppController) facadeEnablePlugin(pluginID string, permissions []string) (facade.PluginInfoDTO, error) {
	mgr := a.currentPluginManager()
	if mgr == nil {
		return facade.PluginInfoDTO{}, errors.New("插件管理器尚未初始化（资产库未绑定）")
	}
	var perms []plugin.Permission
	if len(permissions) > 0 {
		perms = make([]plugin.Permission, 0, len(permissions))
		for _, p := range permissions {
			if t := strings.TrimSpace(p); t != "" {
				perms = append(perms, plugin.Permission(t))
			}
		}
		if len(perms) == 0 {
			perms = nil
		}
	}
	if err := mgr.Enable(pluginID, perms); err != nil {
		return facade.PluginInfoDTO{}, err
	}
	dto, _ := a.pluginDTOByID(mgr, pluginID)
	return dto, nil
}

func (a *AppController) facadeDisablePlugin(pluginID string) (facade.PluginInfoDTO, error) {
	mgr := a.currentPluginManager()
	if mgr == nil {
		return facade.PluginInfoDTO{}, errors.New("插件管理器尚未初始化（资产库未绑定）")
	}
	if err := mgr.Disable(pluginID); err != nil {
		return facade.PluginInfoDTO{}, err
	}
	a.hidePluginSlotFor(pluginID)
	dto, _ := a.pluginDTOByID(mgr, pluginID)
	return dto, nil
}

func (a *AppController) facadeUninstallPlugin(pluginID string, removeData bool) error {
	mgr := a.currentPluginManager()
	if mgr == nil {
		return errors.New("插件管理器尚未初始化（资产库未绑定）")
	}
	if err := mgr.Uninstall(pluginID, removeData, a.pluginTrashFn()); err != nil {
		return err
	}
	a.hidePluginSlotFor(pluginID)
	return nil
}

func (a *AppController) facadeSetMountPluginView(mountUID, viewKey string) error {
	mgr := a.currentPluginManager()
	if mgr == nil {
		return errors.New("插件管理器尚未初始化（资产库未绑定）")
	}
	return mgr.SetMountViewBinding(mountUID, viewKey)
}

func (a *AppController) facadeGetMountPluginView(mountUID string) (string, error) {
	mgr := a.currentPluginManager()
	if mgr == nil {
		return "", nil
	}
	return mgr.GetMountViewBinding(mountUID), nil
}

// ---- 单一复用 Untrusted 插件槽 ----

func (a *AppController) pluginSessionFor(pluginID string) *mygo.Session {
	a.pluginSessionsMu.Lock()
	defer a.pluginSessionsMu.Unlock()
	if a.pluginSessions == nil {
		a.pluginSessions = make(map[string]*mygo.Session)
	}
	if sess, ok := a.pluginSessions[pluginID]; ok {
		return sess
	}
	// 每插件独立命名 Session，绝不共用（红线）。
	sess := mygo.NewSession("plugin-" + pluginID)
	a.pluginSessions[pluginID] = sess
	return sess
}

func (a *AppController) compiledPluginRules() *mygo.ContentRules {
	a.pluginRulesMu.Lock()
	defer a.pluginRulesMu.Unlock()
	if a.pluginRulesDone {
		return a.pluginRules
	}
	a.pluginRulesDone = true
	rules, err := mygo.CompileContentRules("assetry-plugin-block", plugin.BuildPluginContentRulesJSON())
	if err != nil {
		log.Printf("assetry/plugin: 编译内容拦截规则失败，插件槽将不带拦截规则: %v", err)
		return nil
	}
	a.pluginRules = rules
	return rules
}

// setPluginSlot facade SetPluginSlot 回调：记录槽位状态并在几何/可见性变化时刷新渲染。
// 必须在主线程调用（facade dispatchMain 保证）；无窗口（单测）时只记状态。
func (a *AppController) setPluginSlot(req facade.PluginSlotRequest) {
	now := a.pluginClock()
	a.pluginSlotMu.Lock()
	prev := a.pluginSlot
	st := pluginSlotState{
		PluginID: strings.TrimSpace(req.PluginID),
		PageID:   strings.TrimSpace(req.PageID),
		Page:     strings.TrimSpace(req.Page),
		ItemID:   strings.TrimSpace(req.ItemID),
		MountUID: strings.TrimSpace(req.MountUID),
		X:        req.X,
		Y:        req.Y,
		Width:    req.Width,
		Height:   req.Height,
	}
	st.Visible = req.Visible && req.Width > 0 && req.Height > 0 && st.PluginID != "" && st.Page != ""
	switch {
	case st.Visible:
		st.HiddenSince = time.Time{}
	case prev.PluginID == st.PluginID && prev.Page == st.Page && !prev.HiddenSince.IsZero():
		st.HiddenSince = prev.HiddenSince
	default:
		st.HiddenSince = now
	}
	a.pluginSlot = st
	a.bumpPluginSlotGenLocked()
	gen := a.pluginSlotGen
	a.schedulePluginSlotTimersLocked(gen, now)
	var wv *mygo.WebView
	if st.Visible && a.vueWin != nil && !a.vueWin.IsDestroyed() && !a.quitting {
		wv = a.ensurePluginSlotWebViewLocked(st.PluginID, st.PageID, st.Page)
		_ = wv
	}
	a.pluginSlotMu.Unlock()
	if a.vueWin != nil && !a.vueWin.IsDestroyed() {
		a.vueWin.Invalidate()
	}
	if st.Visible && wv != nil {
		// 仅在身份/上下文变化或由隐藏转可见时推送 context，避免滚动上报刷屏 Eval。
		identityChanged := prev.PluginID != st.PluginID || prev.Page != st.Page || prev.PageID != st.PageID ||
			prev.ItemID != st.ItemID || prev.MountUID != st.MountUID || !prev.Visible
		if identityChanged {
			a.emitPluginContextToSlot()
		}
	} else if !st.Visible && prev.Visible {
		a.emitToPluginSlot("visibility", map[string]any{"visible": false})
	}
}

// hidePluginSlotFor 收起指定插件的槽位（保持矩形），供停用/卸载/插件自闭/库重绑调用（须主线程调用语义）。
func (a *AppController) hidePluginSlotFor(pluginID string) {
	a.pluginSlotMu.Lock()
	st := a.pluginSlot
	a.pluginSlotMu.Unlock()
	if st.PluginID == "" || st.PluginID != pluginID {
		return
	}
	a.setPluginSlot(facade.PluginSlotRequest{
		PluginID: st.PluginID, PageID: st.PageID, Page: st.Page,
		ItemID: st.ItemID, MountUID: st.MountUID,
		X: st.X, Y: st.Y, Width: st.Width, Height: st.Height, Visible: false,
	})
}

func (a *AppController) bumpPluginSlotGenLocked() uint64 {
	a.pluginSlotGen++
	a.stopPluginSlotTimersLocked()
	return a.pluginSlotGen
}

func (a *AppController) stopPluginSlotTimersLocked() {
	for _, stop := range a.pluginSlotTimers {
		if stop != nil {
			stop()
		}
	}
	a.pluginSlotTimers = nil
}

func (a *AppController) schedulePluginSlotTimersLocked(gen uint64, now time.Time) {
	st := a.pluginSlot
	if st.Visible || st.PluginID == "" || st.HiddenSince.IsZero() {
		return
	}
	blankDelay := pluginSlotBlankAfter - now.Sub(st.HiddenSince)
	if blankDelay < 0 {
		blankDelay = 0
	}
	destroyDelay := pluginSlotDestroyAfter - now.Sub(st.HiddenSince)
	if destroyDelay < 0 {
		destroyDelay = 0
	}
	stopBlank := a.afterPluginFunc(blankDelay, func() {
		a.dispatchPlugin(func() { a.pluginSlotTimerFired(gen, false) })
	})
	stopDestroy := a.afterPluginFunc(destroyDelay, func() {
		a.dispatchPlugin(func() { a.pluginSlotTimerFired(gen, true) })
	})
	a.pluginSlotTimers = []func(){stopBlank, stopDestroy}
}

func (a *AppController) pluginSlotTimerFired(gen uint64, destroy bool) {
	a.pluginSlotMu.Lock()
	defer a.pluginSlotMu.Unlock()
	if gen != a.pluginSlotGen {
		return // 已有新的显著状态变化，旧定时器作废
	}
	blank, shouldDestroy := pluginSlotRecycleDue(a.pluginSlot, a.pluginClock())
	if destroy {
		if shouldDestroy {
			a.destroyPluginSlotLocked()
		}
		return
	}
	if blank {
		a.blankPluginSlotLocked()
	}
}

// ensurePluginSlotWebViewLocked 创建/复用插件槽 WebView（须持 pluginSlotMu 且在主线程调用）。
// 强制 Untrusted + per-plugin Session + 编译后 ContentRules + 导航/开窗/下载/权限全拒绝回调。
func (a *AppController) ensurePluginSlotWebViewLocked(pluginID, pageID, pageRel string) *mygo.WebView {
	if a.vueWin == nil || a.vueWin.IsDestroyed() {
		return nil
	}
	targetURL := plugin.PluginPageURL(pluginID, pageRel)
	if a.pluginSlotWV != nil && !a.pluginSlotWV.IsDestroyed() && a.pluginSlotFor == pluginID && a.pluginLoadedURL == targetURL {
		return a.pluginSlotWV
	}
	if a.pluginSlotWV != nil {
		a.unregisterPluginSlotPageLocked()
		a.pluginSlotWV.Destroy()
		a.pluginSlotWV = nil
		a.pluginSlotFor = ""
		a.pluginLoadedURL = ""
	}
	opts := mygo.WebViewOptions{
		URL:             targetURL,
		BackgroundColor: "#F7F5F0",
		Page:            mygo.PageOptions{Untrusted: true, Session: a.pluginSessionFor(pluginID)},
	}
	if rules := a.compiledPluginRules(); rules != nil {
		opts.Page.ContentRules = []*mygo.ContentRules{rules}
	}
	wv, err := a.vueWin.NewWebView(opts)
	if err != nil {
		log.Printf("assetry/plugin: 创建插件槽 WebView 失败 (%s): %v", pluginID, err)
		return nil
	}
	if pg := wv.Page(); pg != nil {
		selfID := pluginID
		pg.OnWillNavigate(func(e *mygo.NavigateEvent) {
			if e != nil && !pluginNavAllowed(e.URL, selfID) {
				e.PreventDefault()
			}
		})
		pg.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions { return nil })
		pg.OnWillDownload(func(e *mygo.DownloadEvent) {
			if e != nil {
				e.PreventDefault()
			}
		})
		pg.SetPermissionHandler(func(req mygo.PermissionRequest) bool { return false })
	}
	a.pluginSlotWV = wv
	a.pluginSlotFor = pluginID
	a.pluginLoadedURL = targetURL
	if pg := wv.Page(); pg != nil {
		a.ensurePluginPages().Register(pg, plugin.PageContext{
			PluginID: pluginID, EntryID: pageID, Page: pageRel, Route: targetURL,
		})
	}
	return wv
}

func (a *AppController) unregisterPluginSlotPageLocked() {
	if a.pluginSlotWV != nil {
		if pg := a.pluginSlotWV.Page(); pg != nil {
			a.ensurePluginPages().Unregister(pg)
		}
	}
}

func (a *AppController) blankPluginSlotLocked() {
	if a.pluginSlotWV == nil || a.pluginSlotWV.IsDestroyed() || a.pluginLoadedURL == "about:blank" {
		return
	}
	if pg := a.pluginSlotWV.Page(); pg != nil {
		_ = pg.LoadURL("about:blank")
	}
	a.pluginLoadedURL = "about:blank"
}

func (a *AppController) destroyPluginSlotLocked() {
	if a.pluginSlotWV != nil {
		a.unregisterPluginSlotPageLocked()
		a.pluginSlotWV.Destroy()
		a.pluginSlotWV = nil
	}
	a.pluginSlotFor = ""
	a.pluginLoadedURL = ""
}

// cleanupPluginSlot 退出时统一回收插件槽（停定时器、注销登记、销毁 WebView），幂等。
func (a *AppController) cleanupPluginSlot() {
	a.pluginSlotMu.Lock()
	defer a.pluginSlotMu.Unlock()
	a.bumpPluginSlotGenLocked()
	a.destroyPluginSlotLocked()
}

// clearPluginSlotOnRebind 库重绑（切库/Hub 迁移）后清空槽位状态并销毁旧 WebView。
func (a *AppController) clearPluginSlotOnRebind() {
	a.pluginSlotMu.Lock()
	a.bumpPluginSlotGenLocked()
	a.pluginSlot = pluginSlotState{}
	a.destroyPluginSlotLocked()
	a.pluginSlotMu.Unlock()
	if a.vueWin != nil && !a.vueWin.IsDestroyed() {
		a.vueWin.Invalidate()
	}
}

func (a *AppController) pluginSlotSnapshot() (pluginSlotState, *mygo.WebView) {
	a.pluginSlotMu.Lock()
	defer a.pluginSlotMu.Unlock()
	return a.pluginSlot, a.pluginSlotWV
}

// ---- 宿主 → 插件页事件（对齐 internal/plugin/sdk.go 的监听契约） ----

// pluginPageNotifyPayload 经 EmitPage 送达插件页的通知信封（插件页以 mygo.on('assetry-plugin:event') 订阅）；
// 同时以 CustomEvent('assetry:event') 形式 Eval 分发给 Host SDK 的 assetry.on（双通道同源同载荷去重由 SDK 侧保证）。
type pluginPageNotifyPayload struct {
	Name    string          `json:"name"`
	Payload json.RawMessage `json:"payload"`
}

var pluginPageNotifyEvent = mygo.NewEvent[pluginPageNotifyPayload]("assetry-plugin:event")

func marshalPluginNotify(payload any) json.RawMessage {
	data, err := json.Marshal(payload)
	if err != nil {
		return json.RawMessage("null")
	}
	return data
}

func (a *AppController) emitToPluginSlot(name string, payload any) {
	a.pluginSlotMu.Lock()
	wv := a.pluginSlotWV
	a.pluginSlotMu.Unlock()
	if wv == nil || wv.IsDestroyed() {
		return
	}
	pg := wv.Page()
	if pg == nil {
		return
	}
	raw := marshalPluginNotify(payload)
	_ = pluginPageNotifyEvent.EmitPage(pg, pluginPageNotifyPayload{Name: name, Payload: raw})
	detail, err := json.Marshal(map[string]any{"name": name, "payload": payload})
	if err != nil {
		return
	}
	_, _ = pg.Eval("window.dispatchEvent(new CustomEvent('assetry:event',{detail:" + string(detail) + "}))")
}

func (a *AppController) emitPluginContextToSlot() {
	st, _ := a.pluginSlotSnapshot()
	info := a.pluginHostInfo()
	payload := map[string]any{
		"theme":       info.Theme,
		"locale":      info.Locale,
		"hostVersion": info.HostVersion,
		"visible":     st.Visible,
		"pluginId":    st.PluginID,
		"pageId":      st.PageID,
		"itemId":      st.ItemID,
		"mountUid":    st.MountUID,
	}
	a.emitToPluginSlot("theme", payload)
	a.emitToPluginSlot("context", payload)
	a.emitToPluginSlot("visibility", map[string]any{"visible": st.Visible})
}

// emitPluginThemeToSlot 主题偏好变更后向活跃插件页推 theme/context 事件。
func (a *AppController) emitPluginThemeToSlot() {
	a.emitPluginContextToSlot()
}

// notifyPluginAssetsChanged 库变更后仅向已授予 assets:read 的活跃插件页推 assets.changed。
func (a *AppController) notifyPluginAssetsChanged(reason string) {
	st, wv := a.pluginSlotSnapshot()
	if wv == nil || st.PluginID == "" {
		return
	}
	mgr := a.currentPluginManager()
	if mgr == nil || !mgr.IsEnabled(st.PluginID) || !mgr.HasGrantedPermission(st.PluginID, plugin.PermAssetsRead) {
		return
	}
	a.emitToPluginSlot("assets.changed", map[string]any{"reason": reason})
}
