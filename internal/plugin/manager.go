package plugin

import (
	"context"
	"embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	MaxExternalPluginBytes = 20 << 20
	MaxExternalPluginFiles = 500
	SourceBuiltin          = "builtin"
	SourceExternal         = "external"
	SourcePluginKind       = "plugin"
	BuiltinQuickNoteID     = "dev.assetry.quicknote"
)

//go:embed builtin/quicknote builtin/diary builtin/pond.js
var builtinFS embed.FS

type (
	PluginInfo struct {
		ID                 string       `json:"id"`
		Name               string       `json:"name"`
		Version            string       `json:"version"`
		Description        string       `json:"description,omitempty"`
		Author             *Author      `json:"author,omitempty"`
		Icon               string       `json:"icon,omitempty"`
		Permissions        []Permission `json:"permissions"`
		Source             string       `json:"source"`
		Enabled            bool         `json:"enabled"`
		NeedsReapproval    bool         `json:"needsReapproval"`
		GrantedPermissions []Permission `json:"grantedPermissions"`
		LoadError          string       `json:"loadError,omitempty"`
		Warnings           []string     `json:"warnings,omitempty"`
	}
	EntryRuntimeState struct {
		Key           string   `json:"key"`
		Badge         *int     `json:"badge,omitempty"`
		Summary       string   `json:"summary,omitempty"`
		Progress      *float64 `json:"progress,omitempty"`
		SummarySilent bool     `json:"summarySilent,omitempty"`
	}
	HostInfo struct {
		HostVersion string  `json:"hostVersion"`
		Theme       string  `json:"theme,omitempty"`
		ThemeMode   string  `json:"themeMode,omitempty"`
		AccentTone  string  `json:"accentTone,omitempty"`
		AccentHex   string  `json:"accentHex,omitempty"`
		Locale      string  `json:"locale,omitempty"`
		FontFamily  string  `json:"fontFamily,omitempty"`
		FontSizePx  int     `json:"fontSizePx,omitempty"`
		FontScale   float32 `json:"fontScale,omitempty"`
	}
	AssetSearchRequest struct {
		Query  string `json:"query,omitempty"`
		Limit  int    `json:"limit,omitempty"`
		Offset int    `json:"offset,omitempty"`
		Kind   string `json:"kind,omitempty"`
	}
	AssetSummary struct {
		UID          string `json:"uid"`
		Title        string `json:"title"`
		Kind         string `json:"kind"`
		Ext          string `json:"ext,omitempty"`
		RelativePath string `json:"relativePath,omitempty"`
		MountUID     string `json:"mountUid,omitempty"`
		SizeBytes    int64  `json:"sizeBytes,omitempty"`
		UpdatedAt    string `json:"updatedAt,omitempty"`
	}
	AssetSearchResult struct {
		Items []AssetSummary `json:"items"`
		Total int            `json:"total"`
	}
	AssetDetail struct {
		UID          string   `json:"uid"`
		Title        string   `json:"title"`
		Kind         string   `json:"kind"`
		Ext          string   `json:"ext,omitempty"`
		RelativePath string   `json:"relativePath,omitempty"`
		MountUID     string   `json:"mountUid,omitempty"`
		Note         string   `json:"note,omitempty"`
		Tags         []string `json:"tags,omitempty"`
		SizeBytes    int64    `json:"sizeBytes,omitempty"`
		CreatedAt    string   `json:"createdAt,omitempty"`
		UpdatedAt    string   `json:"updatedAt,omitempty"`
	}
	AssetTextResult struct {
		UID       string `json:"uid"`
		Content   string `json:"content"`
		SizeBytes int64  `json:"sizeBytes"`
		Sha256    string `json:"sha256,omitempty"`
		MtimeNs   string `json:"mtimeNs,omitempty"`
	}
	TextBaseline struct {
		Size    int64  `json:"size"`
		MtimeNs string `json:"mtimeNs"`
		Sha256  string `json:"sha256"`
	}
	CreateTextAssetRequest struct {
		PluginID string `json:"-"`
		Target   string `json:"target"`
		Name     string `json:"name"`
		Content  string `json:"content"`
		Kind     string `json:"kind,omitempty"`
	}
	CreatedAssetResult struct {
		UID          string `json:"uid"`
		Title        string `json:"title,omitempty"`
		RelativePath string `json:"relativePath,omitempty"`
	}
	UpdateTextAssetRequest struct {
		UID      string       `json:"uid"`
		Content  string       `json:"content"`
		Expected TextBaseline `json:"expected"`
	}
	UpdatedAssetResult struct {
		UID       string `json:"uid"`
		SizeBytes int64  `json:"sizeBytes,omitempty"`
		Sha256    string `json:"sha256,omitempty"`
	}
	HostBackend interface {
		HostInfo() HostInfo
		SearchAssets(ctx context.Context, req AssetSearchRequest) (AssetSearchResult, error)
		GetAsset(ctx context.Context, uid string) (AssetDetail, error)
		ReadAssetText(ctx context.Context, uid string) (AssetTextResult, error)
		ResolveMediaFile(route, uid string) (string, error)
		CreateTextAsset(ctx context.Context, req CreateTextAssetRequest) (CreatedAssetResult, error)
		UpdateTextAsset(ctx context.Context, req UpdateTextAssetRequest) (UpdatedAssetResult, error)
		ShowToast(text string)
		OpenItem(uid string)
		OpenSidebarPage(pluginID, pageID string)
		NotifyNotchBadgeChanged(key string)
		NotifyPluginPageClose(pluginID string)
		NotifyPluginPageResize(pluginID string, height int)
	}
	pluginRecord struct {
		info     PluginInfo
		manifest *Manifest
		dir      string
		grant    *Grant
		kv       *KVStore
		owned    *OwnedStore
	}
	Manager struct {
		mu                      sync.RWMutex
		hubDataDir, hostVersion string
		backend                 HostBackend
		plugins                 map[string]*pluginRecord
		order                   []string
		bindings                *MountViewBindings
		runtime                 map[string]*EntryRuntimeState
		builtinEntries          []NotchEntryDescriptor
		diary                   *diaryService
		onKVCorrupt             func(pluginID, backupPath string)
		now                     func() time.Time
	}
)

func NewManager(hubDataDir, hostVersion string, backend HostBackend) (*Manager, error) {
	bindings, err := OpenMountViewBindings(BindingsPath(hubDataDir))
	if err != nil {
		return nil, err
	}
	return &Manager{hubDataDir: hubDataDir, hostVersion: hostVersion, backend: backend, plugins: map[string]*pluginRecord{}, bindings: bindings, runtime: map[string]*EntryRuntimeState{}, diary: newDiaryService(""), now: time.Now}, nil
}
func (m *Manager) DiaryService() *diaryService {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.diary
}
func (m *Manager) SaveDiaryAssetFile(absPath string) (string, int, error) {
	svc := m.DiaryService()
	if svc == nil {
		return "", 0, fmt.Errorf("host_unavailable: 日记服务尚未初始化")
	}
	return svc.SaveAssetFile(absPath)
}
func (m *Manager) SetDiaryDir(dir string) {
	m.mu.Lock()
	if m.diary == nil {
		m.diary = newDiaryService(dir)
	} else {
		m.diary.SetDir(dir)
	}
	m.mu.Unlock()
}
func (m *Manager) SetBackend(b HostBackend) { m.mu.Lock(); m.backend = b; m.mu.Unlock() }
func (m *Manager) Backend() HostBackend     { m.mu.RLock(); defer m.mu.RUnlock(); return m.backend }
func (m *Manager) SetKVCorruptHandler(fn func(string, string)) {
	m.mu.Lock()
	m.onKVCorrupt = fn
	m.mu.Unlock()
}
func (m *Manager) HubDataDir() string                         { return m.hubDataDir }
func (m *Manager) HostVersion() string                        { return m.hostVersion }
func (m *Manager) PluginsRoot() string                        { return filepath.Join(m.hubDataDir, ".assetry", "plugins") }
func (m *Manager) GetMountViewBinding(mountUID string) string { return m.bindings.Get(mountUID) }
func (m *Manager) RegisterBuiltinDescriptors(d []NotchEntryDescriptor) {
	m.mu.Lock()
	m.builtinEntries = slices.Clone(d)
	m.mu.Unlock()
}
func PluginPageURL(pluginID, rel string) string {
	return "assetry-plugin://" + pluginID + "/" + strings.TrimPrefix(rel, "/")
}
func fromRec[T any](m *Manager, id string, fn func(*pluginRecord) T) (z T) {
	m.mu.RLock()
	r := m.plugins[id]
	m.mu.RUnlock()
	if r != nil {
		return fn(r)
	}
	return z
}
func (m *Manager) ManifestOf(id string) *Manifest {
	return fromRec(m, id, func(r *pluginRecord) *Manifest { return r.manifest })
}
func (m *Manager) PluginDir(id string) string {
	return fromRec(m, id, func(r *pluginRecord) string { return r.dir })
}
func (m *Manager) KVFor(id string) *KVStore {
	return fromRec(m, id, func(r *pluginRecord) *KVStore { return r.kv })
}
func (m *Manager) OwnedFor(id string) *OwnedStore {
	return fromRec(m, id, func(r *pluginRecord) *OwnedStore { return r.owned })
}
func (m *Manager) Owns(pluginID, uid string) bool {
	o := m.OwnedFor(pluginID)
	return o != nil && o.Contains(uid)
}
func (m *Manager) IsEnabled(id string) bool {
	return fromRec(m, id, func(r *pluginRecord) bool { return r.manifest != nil && r.info.LoadError == "" && r.info.Enabled })
}
func (m *Manager) HasGrantedPermission(id, p string) bool {
	return fromRec(m, id, func(r *pluginRecord) bool { return r.grant != nil && r.grant.Covers([]Permission{Permission(p)}) })
}
func (m *Manager) Get(id string) (PluginInfo, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if rec, ok := m.plugins[id]; ok {
		return rec.info, true
	}
	return PluginInfo{}, false
}
func (m *Manager) List() []PluginInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]PluginInfo, 0, len(m.order))
	for _, id := range m.order {
		if rec, ok := m.plugins[id]; ok {
			out = append(out, rec.info)
		}
	}
	return out
}
func (m *Manager) RecordOwned(pluginID, uid string) error {
	if owned := m.OwnedFor(pluginID); owned != nil {
		return owned.Add(uid)
	}
	return fmt.Errorf("host_unavailable: 插件 %q 归属登记不可用", pluginID)
}
func (m *Manager) scanBuiltinLocked(base string) error {
	data, err := fs.ReadFile(builtinFS, base+"/manifest.json")
	if err != nil {
		return fmt.Errorf("扫描内置插件 %s 失败: %w", base, err)
	}
	if mf, err := ParseManifest(data); err != nil {
		var probe struct{ ID string }
		_ = json.Unmarshal(data, &probe)
		m.addErrorRecord(probe.ID, SourceBuiltin, "", err)
	} else if err := m.finishLoadLocked(mf, "",
		func(rel string) bool { info, e := fs.Stat(builtinFS, base+"/"+rel); return e == nil && !info.IsDir() },
		func(rel string) ([]byte, error) { return fs.ReadFile(builtinFS, base+"/"+rel) }, true); err != nil {
		m.addErrorRecord(mf.ID, SourceBuiltin, "", err)
	}
	return nil
}
func (m *Manager) Scan() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.plugins, m.order = map[string]*pluginRecord{}, nil
	for _, base := range []string{"builtin/quicknote", "builtin/diary"} {
		if err := m.scanBuiltinLocked(base); err != nil {
			return err
		}
	}
	if err := m.scanExternalLocked(); err != nil {
		return err
	}
	m.pruneRuntimeToDeclaredLocked()
	return nil
}
func (m *Manager) scanExternalLocked() error {
	root := m.PluginsRoot()
	info, err := os.Lstat(root)
	if err != nil {
		return pick(os.IsNotExist(err), nil, fmt.Errorf("读取外部插件根目录失败: %w", err))
	}
	if err := checkRules([]rule{{info.Mode()&os.ModeSymlink != 0, fmt.Sprintf("外部插件根目录 %s 是符号链接，已拒绝扫描", root)}, {!info.IsDir(), fmt.Sprintf("外部插件根目录 %s 不是目录", root)}}); err != nil {
		return err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return fmt.Errorf("读取外部插件根目录失败: %w", err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, entry := range entries {
		dirName, dirPath := entry.Name(), filepath.Join(root, entry.Name())
		st, err := os.Lstat(dirPath)
		if err != nil || (st.Mode()&os.ModeSymlink == 0 && !st.IsDir()) {
			continue
		}
		if err := m.loadExternalDirLocked(dirName, dirPath, st); err != nil {
			m.addErrorRecord(dirName, SourceExternal, dirPath, err)
		}
	}
	return nil
}
func (m *Manager) loadExternalDirLocked(dirName, dirPath string, st os.FileInfo) error {
	if st.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("插件目录是符号链接，已拒绝加载")
	}
	if err := checkExternalTree(dirPath); err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(dirPath, "manifest.json"))
	if err != nil {
		return fmt.Errorf("读取 manifest.json 失败: %w", err)
	}
	mf, err := ParseManifest(data)
	if err != nil {
		return err
	}
	if mf.ID != dirName {
		return fmt.Errorf("插件目录名 %q 必须严格等于 manifest.id %q", dirName, mf.ID)
	}
	return m.finishLoadLocked(mf, dirPath,
		func(rel string) bool {
			s, e := os.Lstat(filepath.Join(dirPath, filepath.FromSlash(rel)))
			return e == nil && s.Mode().IsRegular()
		},
		func(rel string) ([]byte, error) { return os.ReadFile(filepath.Join(dirPath, filepath.FromSlash(rel))) }, false)
}
func (m *Manager) finishLoadLocked(mf *Manifest, dir string, exists func(string) bool, readFile func(string) ([]byte, error), autoEnable bool) error {
	if err := firstErr(checkRules([]rule{{CompareSemVer(mf.MinHostVersion, m.hostVersion) > 0, fmt.Sprintf("插件要求宿主版本 ≥ %s，当前 %s", mf.MinHostVersion, m.hostVersion)}}), validatePluginFiles(mf, exists, readFile)); err != nil {
		return err
	}
	grantPath, grant := GrantPath(m.hubDataDir, mf.ID), &Grant{GrantedPermissions: []Permission{}}
	existed, err := readJSONFile(grantPath, "授权快照", grant)
	if err != nil {
		return err
	}
	if grant.GrantedPermissions == nil {
		grant.GrantedPermissions = []Permission{}
	}
	if !existed && autoEnable {
		grant = &Grant{Enabled: true, GrantedVersion: mf.Version, GrantedPermissions: slices.Clone(mf.Permissions)}
		if err := SaveGrant(grantPath, grant, m.now()); err != nil {
			return err
		}
	} else if existed && !grant.Covers(mf.Permissions) {
		grant.NeedsReapproval, grant.Enabled = true, false
	}
	rec := &pluginRecord{manifest: mf, dir: dir, grant: grant}
	rec.kv, _ = OpenKV(mf.ID, m.hubDataDir, func(pid, backup string) {
		m.mu.RLock()
		cb := m.onKVCorrupt
		m.mu.RUnlock()
		if cb != nil {
			cb(pid, backup)
		}
	})
	rec.owned, _ = OpenOwned(OwnedPath(m.hubDataDir, mf.ID))
	rec.info = buildPluginInfo(rec)
	m.plugins[mf.ID] = rec
	m.order = append(m.order, mf.ID)
	return nil
}
func validatePluginFiles(mf *Manifest, exists func(string) bool, readFile func(string) ([]byte, error)) error {
	refs := [][2]string{{mf.Icon, "icon"}}
	for i, e := range mf.Contributes.NotchEntries {
		refs = append(refs, [2]string{e.Icon, fmt.Sprintf("contributes.notchEntries[%d].icon", i)}, [2]string{e.Action.Page, fmt.Sprintf("contributes.notchEntries[%d].action.page", i)})
	}
	for i, p := range mf.Contributes.SidebarPages {
		refs = append(refs, [2]string{p.Icon, fmt.Sprintf("contributes.sidebarPages[%d].icon", i)}, [2]string{p.Page, fmt.Sprintf("contributes.sidebarPages[%d].page", i)})
	}
	for i, v := range mf.Contributes.MountViews {
		refs = append(refs, [2]string{v.Page, fmt.Sprintf("contributes.mountViews[%d].page", i)})
	}
	for i, s := range mf.Contributes.InspectorSections {
		refs = append(refs, [2]string{s.Page, fmt.Sprintf("contributes.inspectorSections[%d].page", i)})
	}
	for _, ref := range refs {
		rel, field := ref[0], ref[1]
		if rel == "" {
			continue
		}
		if !exists(rel) {
			return fmt.Errorf("manifest.%s: 插件内文件 %q 不存在", field, rel)
		}
		if strings.HasSuffix(strings.ToLower(rel), ".svg") && readFile != nil {
			data, err := readFile(rel)
			if err != nil {
				return fmt.Errorf("读取图标 %q 失败: %w", rel, err)
			}
			clean, err := SanitizeSVG(data)
			if err != nil {
				return fmt.Errorf("manifest.%s: %w", field, err)
			}
			if len(clean) <= 64<<10 {
				for i := range mf.Contributes.SidebarPages {
					page := &mf.Contributes.SidebarPages[i]
					if page.Icon == rel || (page.Icon == "" && mf.Icon == rel) {
						page.IconData = "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(clean)
					}
				}
			}
		}
	}
	return nil
}
func checkExternalTree(root string) error {
	var totalSize int64
	fileCount := 0
	return filepath.WalkDir(root, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("遍历插件目录失败: %w", err)
		}
		info, err := os.Lstat(p)
		if err != nil {
			return fmt.Errorf("检查插件文件失败: %w", err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("插件目录内存在符号链接 %s，已拒绝加载", p)
		}
		if info.IsDir() {
			return nil
		}
		fileCount++
		totalSize += info.Size()
		return checkRules([]rule{{!info.Mode().IsRegular(), fmt.Sprintf("插件目录内存在非普通文件 %s，已拒绝加载", p)}, {fileCount > MaxExternalPluginFiles, fmt.Sprintf("插件文件数超过上限 %d", MaxExternalPluginFiles)}, {totalSize > MaxExternalPluginBytes, fmt.Sprintf("插件总大小超过上限 %d MiB", MaxExternalPluginBytes>>20)}})
	})
}
func buildPluginInfo(rec *pluginRecord) PluginInfo {
	mf, g := rec.manifest, rec.grant
	info := PluginInfo{ID: mf.ID, Name: mf.Name, Version: mf.Version, Description: mf.Description, Author: mf.Author, Icon: mf.Icon, Permissions: slices.Clone(mf.Permissions), Source: pick(rec.dir == "", SourceBuiltin, SourceExternal), Warnings: slices.Clone(mf.Warnings)}
	if g != nil {
		info.Enabled, info.NeedsReapproval, info.GrantedPermissions = g.Enabled && !g.NeedsReapproval, g.NeedsReapproval, slices.Clone(g.GrantedPermissions)
	}
	return info
}
func (m *Manager) addErrorRecord(id, source, dir string, cause error) {
	id = pick(id == "", "(unknown)", id)
	if _, exists := m.plugins[id]; !exists {
		m.plugins[id] = &pluginRecord{dir: dir, info: PluginInfo{ID: id, Source: source, LoadError: cause.Error()}}
		m.order = append(m.order, id)
	}
}
func (m *Manager) updateGrant(id string, mutate func(*pluginRecord) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.plugins[id]
	if rec == nil || rec.manifest == nil {
		return fmt.Errorf("not_found: 插件 %q 不存在或未加载", id)
	}
	if rec.grant == nil {
		rec.grant = &Grant{}
	}
	if err := mutate(rec); err != nil {
		return err
	}
	if err := SaveGrant(GrantPath(m.hubDataDir, id), rec.grant, m.now()); err != nil {
		return err
	}
	rec.info = buildPluginInfo(rec)
	return nil
}
func (m *Manager) Enable(id string, approvedPerms []Permission) error {
	return m.updateGrant(id, func(rec *pluginRecord) error {
		if rec.info.LoadError != "" {
			return fmt.Errorf("插件 %q 加载失败：%s", id, rec.info.LoadError)
		}
		gp := approvedPerms
		if gp == nil {
			gp = slices.Clone(rec.manifest.Permissions)
		} else {
			for _, p := range gp {
				if !slices.Contains(rec.manifest.Permissions, p) {
					return fmt.Errorf("批准了清单未声明的权限 %q", string(p))
				}
			}
			if !(&Grant{GrantedPermissions: gp}).Covers(rec.manifest.Permissions) {
				return fmt.Errorf("批准权限未覆盖清单声明，仍缺少权限")
			}
		}
		rec.grant.Enabled, rec.grant.NeedsReapproval, rec.grant.GrantedVersion, rec.grant.GrantedPermissions = true, false, rec.manifest.Version, slices.Clone(gp)
		return nil
	})
}
func (m *Manager) Disable(id string) error {
	return m.updateGrant(id, func(rec *pluginRecord) error { rec.grant.Enabled = false; return nil })
}
func (m *Manager) Uninstall(id string, removeData bool, trashFn func(path string) error) error {
	if trashFn == nil {
		return fmt.Errorf("trashFn 为空，无法卸载")
	}
	m.mu.Lock()
	rec := m.plugins[id]
	if err := checkRules([]rule{{rec == nil, fmt.Sprintf("not_found: 插件 %q 不存在", id)}, {rec != nil && rec.manifest == nil, fmt.Sprintf("插件 %q 未加载，无法卸载", id)}, {rec != nil && rec.dir == "", "内置插件不可卸载"}}); err != nil {
		m.mu.Unlock()
		return err
	}
	dir := rec.dir
	delete(m.plugins, id)
	m.order = slices.DeleteFunc(m.order, func(oid string) bool { return oid == id })
	m.pruneRuntimeToDeclaredLocked()
	m.mu.Unlock()
	if err := trashFn(dir); err != nil {
		return fmt.Errorf("移入废纸篓失败: %w", err)
	}
	if removeData {
		if err := trashFn(PluginDataDir(m.hubDataDir, id)); err != nil {
			return fmt.Errorf("移入废纸篓插件数据失败: %w", err)
		}
	}
	return nil
}
func (m *Manager) SetMountViewBinding(mountUID, viewKey string) error {
	if strings.TrimSpace(mountUID) == "" {
		return errEmptyMountUID
	}
	if strings.TrimSpace(viewKey) != "" {
		pluginID, viewID, ok := strings.Cut(viewKey, "/")
		if !ok || pluginID == "" || viewID == "" || strings.Contains(viewID, "/") {
			return fmt.Errorf("invalid_params: viewKey 格式须为 pluginId/viewId，得到 %q", viewKey)
		}
		mf := m.ManifestOf(pluginID)
		if err := checkRules([]rule{{mf == nil, fmt.Sprintf("not_found: 插件 %q 不存在或未加载", pluginID)}, {mf != nil && !slices.ContainsFunc(mf.Contributes.MountViews, func(v MountViewContrib) bool { return v.ID == viewID }), fmt.Sprintf("not_found: 插件 %q 无挂载视图 %q", pluginID, viewID)}}); err != nil {
			return err
		}
	}
	return m.bindings.Set(mountUID, viewKey)
}
func (m *Manager) NotchEntryDescriptors() []NotchEntryDescriptor {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := slices.Clone(m.builtinEntries)
	for _, id := range m.order {
		if rec := m.plugins[id]; rec != nil && rec.manifest != nil && rec.info.LoadError == "" && rec.info.Enabled {
			for _, e := range rec.manifest.Contributes.NotchEntries {
				ip := pick(e.Icon != "", e.Icon, rec.manifest.Icon)
				st := TileStyle{Size: pick(e.DefaultStyle.Size != "", e.DefaultStyle.Size, "M"), Skin: pick(e.DefaultStyle.Skin != "", e.DefaultStyle.Skin, "minimal"), Accent: e.DefaultStyle.Accent}
				out = append(out, NotchEntryDescriptor{Key: EntryKey(SourcePluginKind, rec.manifest.ID, e.ID), Source: SourcePluginKind, PluginID: rec.manifest.ID, EntryID: e.ID, Title: e.Title, IconPath: ip, IconName: path.Base(ip), Action: e.Action, DefaultStyle: st, BadgeEnabled: e.Badge})
			}
		}
	}
	return out
}
func (m *Manager) declaredEntryKeysLocked() map[string]bool {
	keys := make(map[string]bool)
	for _, d := range m.builtinEntries {
		if d.Key != "" {
			keys[d.Key] = true
		}
	}
	for _, id := range m.order {
		if rec := m.plugins[id]; rec != nil && rec.manifest != nil && rec.info.LoadError == "" {
			for _, e := range rec.manifest.Contributes.NotchEntries {
				keys[EntryKey(SourcePluginKind, rec.manifest.ID, e.ID)] = true
			}
		}
	}
	return keys
}
func (m *Manager) pruneRuntimeToDeclaredLocked() {
	if len(m.runtime) > 0 {
		declared := m.declaredEntryKeysLocked()
		for k := range m.runtime {
			if !declared[k] {
				delete(m.runtime, k)
			}
		}
	}
}
func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
func (m *Manager) updateRuntime(key string, fn func(*EntryRuntimeState)) {
	m.mu.Lock()
	if !m.declaredEntryKeysLocked()[key] {
		m.mu.Unlock()
		return
	}
	st, ok := m.runtime[key]
	if !ok {
		st = &EntryRuntimeState{Key: key}
		m.runtime[key] = st
	}
	fn(st)
	backend := m.backend
	m.mu.Unlock()
	if backend != nil {
		backend.NotifyNotchBadgeChanged(key)
	}
}
func (m *Manager) SetEntryBadge(key string, badge *int) {
	m.updateRuntime(key, func(st *EntryRuntimeState) { st.Badge = clonePtr(badge) })
}
func (m *Manager) SetEntrySummary(key, summary string, progress *float64) {
	m.updateRuntime(key, func(st *EntryRuntimeState) { st.Summary, st.Progress = summary, clonePtr(progress) })
}
func (m *Manager) EntryRuntimeState(key string) (EntryRuntimeState, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	st, ok := m.runtime[key]
	if !ok {
		return EntryRuntimeState{}, false
	}
	cp := *st
	cp.Badge, cp.Progress = clonePtr(st.Badge), clonePtr(st.Progress)
	return cp, true
}
