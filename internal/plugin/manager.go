package plugin

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// 外部插件目录红线。
const (
	MaxExternalPluginBytes = 20 << 20 // 单插件总大小 ≤ 20 MiB
	MaxExternalPluginFiles = 500      // 文件数上限
)

// PluginSource 插件来源。
const (
	SourceBuiltin  = "builtin"
	SourceExternal = "external"
)

//go:embed builtin/quicknote
var builtinFS embed.FS

// BuiltinQuickNoteID 官方样板插件 ID。
const BuiltinQuickNoteID = "dev.assetry.quicknote"

// PluginInfo 管理器对外暴露的插件摘要（含加载错误现场）。
type PluginInfo struct {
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

// EntryRuntimeState 挂线入口实时状态（角标 / L 档摘要 / 进度），供 M3 挂线绘制。
type EntryRuntimeState struct {
	Key           string   `json:"key"`
	Badge         *int     `json:"badge,omitempty"`
	Summary       string   `json:"summary,omitempty"`
	Progress      *float64 `json:"progress,omitempty"`
	SummarySilent bool     `json:"summarySilent,omitempty"`
}

// HostInfo 宿主信息（host.info 返回）。
type HostInfo struct {
	HostVersion string `json:"hostVersion"`
	Theme       string `json:"theme,omitempty"` // "light" | "dark"
	Locale      string `json:"locale,omitempty"`
}

// 以下类型为 HostBackend 窄接口的请求/结果契约（不透传 facade DTO，
// 避免 plugin 依赖 facade；更严禁泄露磁盘绝对路径）。

// AssetSearchRequest assets.search 请求（limit 上限 100 由 RPC 层强制）。
type AssetSearchRequest struct {
	Query  string `json:"query,omitempty"`
	Limit  int    `json:"limit,omitempty"`
	Offset int    `json:"offset,omitempty"`
	Kind   string `json:"kind,omitempty"`
}

// AssetSummary 检索结果条目：只含 uid 与相对路径，严禁绝对路径。
type AssetSummary struct {
	UID          string `json:"uid"`
	Title        string `json:"title"`
	Kind         string `json:"kind"`
	Ext          string `json:"ext,omitempty"`
	RelativePath string `json:"relativePath,omitempty"`
	MountUID     string `json:"mountUid,omitempty"`
	SizeBytes    int64  `json:"sizeBytes,omitempty"`
	UpdatedAt    string `json:"updatedAt,omitempty"`
}

// AssetSearchResult assets.search 结果。
type AssetSearchResult struct {
	Items []AssetSummary `json:"items"`
	Total int            `json:"total"`
}

// AssetDetail assets.get 详情（仍不含绝对路径；LocalFilePath 字段不出现于此契约）。
type AssetDetail struct {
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

// AssetTextResult assets.readText 结果（上限 1 MiB 由 RPC 层强制校验）。
type AssetTextResult struct {
	UID       string `json:"uid"`
	Content   string `json:"content"`
	SizeBytes int64  `json:"sizeBytes"`
	Sha256    string `json:"sha256,omitempty"`
	MtimeNs   string `json:"mtimeNs,omitempty"`
}

// TextBaseline 文本三元组基线（防冲突校验用）。
type TextBaseline struct {
	Size    int64  `json:"size"`
	MtimeNs string `json:"mtimeNs"`
	Sha256  string `json:"sha256"`
}

// CreateTextAssetRequest assets.createText 请求。
type CreateTextAssetRequest struct {
	PluginID string `json:"-"`      // 调用方插件 ID（RPC 层注入）：宿主在主线程提交落库的同一回调内据此登记归属
	Target   string `json:"target"` // "inbox" 或挂载 UID
	Name     string `json:"name"`   // 目标文件名
	Content  string `json:"content"`
	Kind     string `json:"kind,omitempty"` // text | markdown，缺省按扩展推断
}

// CreatedAssetResult assets.createText 结果。
type CreatedAssetResult struct {
	UID          string `json:"uid"`
	Title        string `json:"title,omitempty"`
	RelativePath string `json:"relativePath,omitempty"`
}

// UpdateTextAssetRequest assets.updateText 请求（强制三元组基线）。
type UpdateTextAssetRequest struct {
	UID      string       `json:"uid"`
	Content  string       `json:"content"`
	Expected TextBaseline `json:"expected"`
}

// UpdatedAssetResult assets.updateText 结果。
type UpdatedAssetResult struct {
	UID       string `json:"uid"`
	SizeBytes int64  `json:"sizeBytes,omitempty"`
	Sha256    string `json:"sha256,omitempty"`
}

// HostBackend 宿主窄接口，由 internal/ui 接线实现（M2-B），本包不持有 LibraryStore。
type HostBackend interface {
	HostInfo() HostInfo
	SearchAssets(ctx context.Context, req AssetSearchRequest) (AssetSearchResult, error)
	GetAsset(ctx context.Context, uid string) (AssetDetail, error)
	ReadAssetText(ctx context.Context, uid string) (AssetTextResult, error)
	// ResolveMediaFile 复用无锁 MediaSnapshot 解析媒体文件绝对路径（仅供协议层流式输出，不经 RPC 回前端）。
	ResolveMediaFile(route, uid string) (string, error)
	CreateTextAsset(ctx context.Context, req CreateTextAssetRequest) (CreatedAssetResult, error)
	UpdateTextAsset(ctx context.Context, req UpdateTextAssetRequest) (UpdatedAssetResult, error)
	ShowToast(text string)
	OpenItem(uid string)
	// OpenSidebarPage 在主窗切换到该插件的侧栏页（宿主经 assetry:open-plugin-page 事件通知 Vue 主窗）。
	// pageID 为清单 contributes.sidebarPages[].id。
	OpenSidebarPage(pluginID, pageID string)
	NotifyNotchBadgeChanged(key string)
	NotifyPluginPageClose(pluginID string)
	NotifyPluginPageResize(pluginID string, height int)
}

type pluginRecord struct {
	info     PluginInfo
	manifest *Manifest
	dir      string // 外部插件目录；内置为空
	grant    *Grant
	kv       *KVStore
	owned    *OwnedStore
}

// Manager 插件管理器：目录发现、生命周期、授权快照、挂线描述符与运行时状态。
type Manager struct {
	mu          sync.RWMutex
	hubDataDir  string
	hostVersion string
	backend     HostBackend

	plugins map[string]*pluginRecord
	order   []string

	bindings *MountViewBindings

	runtime        map[string]*EntryRuntimeState
	builtinEntries []NotchEntryDescriptor
	onKVCorrupt    func(pluginID, backupPath string)
	now            func() time.Time
}

// NewManager 创建管理器；backend 可后置注入（SetBackend），探针/单测可离线扫描。
func NewManager(hubDataDir, hostVersion string, backend HostBackend) (*Manager, error) {
	bindings, err := OpenMountViewBindings(BindingsPath(hubDataDir))
	if err != nil {
		return nil, err
	}
	return &Manager{
		hubDataDir:  hubDataDir,
		hostVersion: hostVersion,
		backend:     backend,
		plugins:     map[string]*pluginRecord{},
		bindings:    bindings,
		runtime:     map[string]*EntryRuntimeState{},
		now:         time.Now,
	}, nil
}

// SetBackend 后置注入宿主窄接口实现。
func (m *Manager) SetBackend(b HostBackend) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.backend = b
}

// Backend 返回当前宿主窄接口（未注入为 nil）。
func (m *Manager) Backend() HostBackend {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.backend
}

// SetKVCorruptHandler 注入 KV 损坏通知（宿主据此发 Notice）。
func (m *Manager) SetKVCorruptHandler(fn func(pluginID, backupPath string)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onKVCorrupt = fn
}

// HubDataDir 返回库根目录。
func (m *Manager) HubDataDir() string { return m.hubDataDir }

// HostVersion 返回宿主版本号。
func (m *Manager) HostVersion() string { return m.hostVersion }

// PluginsRoot 返回外部插件根目录。
func (m *Manager) PluginsRoot() string {
	return filepath.Join(m.hubDataDir, ".assetry", "plugins")
}

// PluginPageURL 生成插件页面同源 URL：assetry-plugin://<id>/<相对路径>。
func PluginPageURL(pluginID, rel string) string {
	return "assetry-plugin://" + pluginID + "/" + strings.TrimPrefix(rel, "/")
}

// Scan 扫描内置 + 外部插件并重建注册表。单插件失败仅记录 LoadError，不中断全表。
func (m *Manager) Scan() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.plugins = map[string]*pluginRecord{}
	m.order = nil

	if err := m.scanBuiltinLocked(); err != nil {
		return fmt.Errorf("扫描内置插件失败: %w", err)
	}
	if err := m.scanExternalLocked(); err != nil {
		return err
	}
	m.pruneRuntimeToDeclaredLocked()
	return nil
}

func (m *Manager) scanBuiltinLocked() error {
	base := "builtin/quicknote"
	manifestData, err := fs.ReadFile(builtinFS, base+"/manifest.json")
	if err != nil {
		return err
	}
	manifest, err := ParseManifest(manifestData)
	if err != nil {
		m.addErrorRecord(manifestIDLoose(manifestData), SourceBuiltin, "", err)
		return nil
	}
	exists := func(rel string) bool {
		info, err := fs.Stat(builtinFS, base+"/"+rel)
		return err == nil && !info.IsDir()
	}
	readFile := func(rel string) ([]byte, error) { return fs.ReadFile(builtinFS, base+"/"+rel) }
	rec := &pluginRecord{manifest: manifest}
	if err := m.checkLoadableLocked(manifest, exists, readFile); err != nil {
		m.addErrorRecord(manifest.ID, SourceBuiltin, "", err)
		return nil
	}
	grantPath := GrantPath(m.hubDataDir, manifest.ID)
	grant, existed, err := loadGrantIfExists(grantPath)
	if err != nil {
		m.addErrorRecord(manifest.ID, SourceBuiltin, "", err)
		return nil
	}
	if !existed {
		grant = &Grant{
			Enabled:            true,
			GrantedVersion:     manifest.Version,
			GrantedPermissions: append([]Permission(nil), manifest.Permissions...),
		}
		if err := SaveGrant(grantPath, grant, m.now()); err != nil {
			m.addErrorRecord(manifest.ID, SourceBuiltin, "", err)
			return nil
		}
	} else if !grant.Covers(manifest.Permissions) {
		grant.NeedsReapproval = true
		grant.Enabled = false
	}
	rec.grant = grant
	m.attachStoresLocked(rec)
	rec.info = m.buildInfoLocked(rec)
	m.plugins[manifest.ID] = rec
	m.order = append(m.order, manifest.ID)
	return nil
}

func (m *Manager) scanExternalLocked() error {
	root := m.PluginsRoot()
	info, err := os.Lstat(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("读取外部插件根目录失败: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("外部插件根目录 %s 是符号链接，已拒绝扫描", root)
	}
	if !info.IsDir() {
		return fmt.Errorf("外部插件根目录 %s 不是目录", root)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return fmt.Errorf("读取外部插件根目录失败: %w", err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, entry := range entries {
		dirName := entry.Name()
		dirPath := filepath.Join(root, dirName)
		st, err := os.Lstat(dirPath)
		if err != nil {
			continue
		}
		if st.Mode()&os.ModeSymlink != 0 {
			m.addErrorRecord(dirName, SourceExternal, dirPath, fmt.Errorf("插件目录是符号链接，已拒绝加载"))
			continue
		}
		if !st.IsDir() {
			continue
		}
		m.scanExternalOneLocked(dirName, dirPath)
	}
	return nil
}

func (m *Manager) scanExternalOneLocked(dirName, dirPath string) {
	if err := checkExternalTree(dirPath); err != nil {
		m.addErrorRecord(dirName, SourceExternal, dirPath, err)
		return
	}
	manifestData, err := os.ReadFile(filepath.Join(dirPath, "manifest.json"))
	if err != nil {
		m.addErrorRecord(dirName, SourceExternal, dirPath, fmt.Errorf("读取 manifest.json 失败: %w", err))
		return
	}
	manifest, err := ParseManifest(manifestData)
	if err != nil {
		m.addErrorRecord(dirName, SourceExternal, dirPath, err)
		return
	}
	if manifest.ID != dirName {
		m.addErrorRecord(dirName, SourceExternal, dirPath,
			fmt.Errorf("插件目录名 %q 必须严格等于 manifest.id %q", dirName, manifest.ID))
		return
	}
	exists := func(rel string) bool {
		st, err := os.Lstat(filepath.Join(dirPath, filepath.FromSlash(rel)))
		return err == nil && st.Mode().IsRegular()
	}
	readFile := func(rel string) ([]byte, error) {
		return os.ReadFile(filepath.Join(dirPath, filepath.FromSlash(rel)))
	}
	if err := m.checkLoadableLocked(manifest, exists, readFile); err != nil {
		m.addErrorRecord(manifest.ID, SourceExternal, dirPath, err)
		return
	}
	grantPath := GrantPath(m.hubDataDir, manifest.ID)
	grant, existed, err := loadGrantIfExists(grantPath)
	if err != nil {
		m.addErrorRecord(manifest.ID, SourceExternal, dirPath, err)
		return
	}
	if !existed {
		grant = &Grant{GrantedPermissions: []Permission{}}
	}
	if existed && !grant.Covers(manifest.Permissions) {
		// 升级扩权：暂停启用，直至用户重新确认。
		grant.NeedsReapproval = true
		grant.Enabled = false
	}
	rec := &pluginRecord{manifest: manifest, dir: dirPath, grant: grant}
	m.attachStoresLocked(rec)
	rec.info = m.buildInfoLocked(rec)
	m.plugins[manifest.ID] = rec
	m.order = append(m.order, manifest.ID)
}

func (m *Manager) checkLoadableLocked(manifest *Manifest, exists func(rel string) bool, readFile func(rel string) ([]byte, error)) error {
	if CompareSemVer(manifest.MinHostVersion, m.hostVersion) > 0 {
		return fmt.Errorf("插件要求宿主版本 ≥ %s，当前 %s", manifest.MinHostVersion, m.hostVersion)
	}
	return validatePluginFiles(manifest, exists, readFile)
}

// validatePluginFiles 核查清单引用的页面/图标真实存在，SVG 图标过白名单清洗。
func validatePluginFiles(manifest *Manifest, exists func(rel string) bool, readFile func(rel string) ([]byte, error)) error {
	check := func(rel, field string) error {
		if rel == "" {
			return nil
		}
		if !exists(rel) {
			return fmt.Errorf("manifest.%s: 插件内文件 %q 不存在", field, rel)
		}
		if strings.HasSuffix(strings.ToLower(rel), ".svg") && readFile != nil {
			data, err := readFile(rel)
			if err != nil {
				return fmt.Errorf("读取图标 %q 失败: %w", rel, err)
			}
			if _, err := SanitizeSVG(data); err != nil {
				return fmt.Errorf("manifest.%s: %w", field, err)
			}
		}
		return nil
	}
	if err := check(manifest.Icon, "icon"); err != nil {
		return err
	}
	for i, e := range manifest.Contributes.NotchEntries {
		if err := check(e.Icon, fmt.Sprintf("contributes.notchEntries[%d].icon", i)); err != nil {
			return err
		}
		if err := check(e.Action.Page, fmt.Sprintf("contributes.notchEntries[%d].action.page", i)); err != nil {
			return err
		}
	}
	for i, p := range manifest.Contributes.SidebarPages {
		if err := check(p.Icon, fmt.Sprintf("contributes.sidebarPages[%d].icon", i)); err != nil {
			return err
		}
		if err := check(p.Page, fmt.Sprintf("contributes.sidebarPages[%d].page", i)); err != nil {
			return err
		}
	}
	for i, v := range manifest.Contributes.MountViews {
		if err := check(v.Page, fmt.Sprintf("contributes.mountViews[%d].page", i)); err != nil {
			return err
		}
	}
	for i, s := range manifest.Contributes.InspectorSections {
		if err := check(s.Page, fmt.Sprintf("contributes.inspectorSections[%d].page", i)); err != nil {
			return err
		}
	}
	return nil
}

func checkExternalTree(root string) error {
	var totalSize int64
	fileCount := 0
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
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
		if !info.Mode().IsRegular() {
			return fmt.Errorf("插件目录内存在非普通文件 %s，已拒绝加载", p)
		}
		fileCount++
		if fileCount > MaxExternalPluginFiles {
			return fmt.Errorf("插件文件数超过上限 %d", MaxExternalPluginFiles)
		}
		totalSize += info.Size()
		if totalSize > MaxExternalPluginBytes {
			return fmt.Errorf("插件总大小超过上限 %d MiB", MaxExternalPluginBytes>>20)
		}
		return nil
	})
}

func (m *Manager) attachStoresLocked(rec *pluginRecord) {
	id := rec.manifest.ID
	kv, err := OpenKV(id, m.hubDataDir, func(pluginID, backup string) {
		m.mu.RLock()
		cb := m.onKVCorrupt
		m.mu.RUnlock()
		if cb != nil {
			cb(pluginID, backup)
		}
	})
	if err == nil {
		rec.kv = kv
	}
	owned, err := OpenOwned(OwnedPath(m.hubDataDir, id))
	if err == nil {
		rec.owned = owned
	}
}

func (m *Manager) buildInfoLocked(rec *pluginRecord) PluginInfo {
	manifest := rec.manifest
	grant := rec.grant
	info := PluginInfo{
		ID:          manifest.ID,
		Name:        manifest.Name,
		Version:     manifest.Version,
		Description: manifest.Description,
		Author:      manifest.Author,
		Icon:        manifest.Icon,
		Permissions: append([]Permission(nil), manifest.Permissions...),
		Source:      sourceOf(rec),
		Warnings:    append([]string(nil), manifest.Warnings...),
	}
	if grant != nil {
		info.Enabled = grant.Enabled && !grant.NeedsReapproval
		info.NeedsReapproval = grant.NeedsReapproval
		info.GrantedPermissions = append([]Permission(nil), grant.GrantedPermissions...)
	}
	return info
}

func sourceOf(rec *pluginRecord) string {
	if rec.dir == "" {
		return SourceBuiltin
	}
	return SourceExternal
}

func (m *Manager) addErrorRecord(id, source, dir string, cause error) {
	if id == "" {
		id = "(unknown)"
	}
	if _, exists := m.plugins[id]; exists {
		return
	}
	rec := &pluginRecord{dir: dir}
	rec.info = PluginInfo{ID: id, Source: source, LoadError: cause.Error()}
	m.plugins[id] = rec
	m.order = append(m.order, id)
}

// List 返回全部插件摘要（扫描顺序）。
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

// Get 返回单个插件摘要。
func (m *Manager) Get(id string) (PluginInfo, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.plugins[id]
	if !ok {
		return PluginInfo{}, false
	}
	return rec.info, true
}

// ManifestOf 返回插件清单（未加载/加载失败为 nil）。
func (m *Manager) ManifestOf(id string) *Manifest {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec := m.plugins[id]
	if rec == nil {
		return nil
	}
	return rec.manifest
}

// PluginDir 返回外部插件目录（内置插件与未加载插件为空串）。
func (m *Manager) PluginDir(id string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec := m.plugins[id]
	if rec == nil {
		return ""
	}
	return rec.dir
}

// IsEnabled 判断插件是否已启用且无加载错误。
func (m *Manager) IsEnabled(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec := m.plugins[id]
	if rec == nil || rec.manifest == nil || rec.info.LoadError != "" {
		return false
	}
	return rec.info.Enabled
}

// HasGrantedPermission 判断授权快照是否覆盖某权限（启用前提由调用方组合）。
func (m *Manager) HasGrantedPermission(id, perm string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec := m.plugins[id]
	if rec == nil || rec.grant == nil {
		return false
	}
	return rec.grant.Covers([]Permission{Permission(perm)})
}

// KVFor 返回插件 KV 存储（未打开为 nil）。
func (m *Manager) KVFor(id string) *KVStore {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec := m.plugins[id]
	if rec == nil {
		return nil
	}
	return rec.kv
}

// OwnedFor 返回插件归属登记存储。
func (m *Manager) OwnedFor(id string) *OwnedStore {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec := m.plugins[id]
	if rec == nil {
		return nil
	}
	return rec.owned
}

// Enable 批准并启用插件：approvedPerms 为 nil 时授予清单全部声明权限；
// 非 nil 时必须完整覆盖清单权限且不得超出声明集。
func (m *Manager) Enable(id string, approvedPerms []Permission) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.plugins[id]
	if rec == nil || rec.manifest == nil {
		return fmt.Errorf("not_found: 插件 %q 不存在或未加载", id)
	}
	if rec.info.LoadError != "" {
		return fmt.Errorf("插件 %q 加载失败：%s", id, rec.info.LoadError)
	}
	grantPerms := approvedPerms
	if grantPerms == nil {
		grantPerms = append([]Permission(nil), rec.manifest.Permissions...)
	} else {
		declared := map[string]bool{}
		for _, p := range rec.manifest.Permissions {
			declared[string(p)] = true
		}
		for _, p := range grantPerms {
			if !declared[string(p)] {
				return fmt.Errorf("批准了清单未声明的权限 %q", string(p))
			}
		}
		covers := (&Grant{GrantedPermissions: grantPerms}).Covers(rec.manifest.Permissions)
		if !covers {
			return fmt.Errorf("批准权限未覆盖清单声明，仍缺少权限")
		}
	}
	if rec.grant == nil {
		rec.grant = &Grant{}
	}
	rec.grant.Enabled = true
	rec.grant.NeedsReapproval = false
	rec.grant.GrantedVersion = rec.manifest.Version
	rec.grant.GrantedPermissions = append([]Permission(nil), grantPerms...)
	if err := SaveGrant(GrantPath(m.hubDataDir, id), rec.grant, m.now()); err != nil {
		return err
	}
	rec.info = m.buildInfoLocked(rec)
	return nil
}

// Disable 停用插件（保留授权快照）。
func (m *Manager) Disable(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.plugins[id]
	if rec == nil || rec.manifest == nil {
		return fmt.Errorf("not_found: 插件 %q 不存在或未加载", id)
	}
	if rec.grant == nil {
		rec.grant = &Grant{}
	}
	rec.grant.Enabled = false
	if err := SaveGrant(GrantPath(m.hubDataDir, id), rec.grant, m.now()); err != nil {
		return err
	}
	rec.info = m.buildInfoLocked(rec)
	return nil
}

// Uninstall 卸载外部插件：目录走系统废纸篓（trashFn），removeData 时私有数据一并移入废纸篓。
// 用户已沉淀的正式资产文件永不触碰（不在插件目录/数据目录内）。
func (m *Manager) Uninstall(id string, removeData bool, trashFn func(path string) error) error {
	if trashFn == nil {
		return fmt.Errorf("trashFn 为空，无法卸载")
	}
	m.mu.Lock()
	rec := m.plugins[id]
	if rec == nil {
		m.mu.Unlock()
		return fmt.Errorf("not_found: 插件 %q 不存在", id)
	}
	if rec.manifest == nil {
		m.mu.Unlock()
		return fmt.Errorf("插件 %q 未加载，无法卸载", id)
	}
	if sourceOf(rec) == SourceBuiltin {
		m.mu.Unlock()
		return fmt.Errorf("内置插件不可卸载")
	}
	dir := rec.dir
	delete(m.plugins, id)
	for i, oid := range m.order {
		if oid == id {
			m.order = append(m.order[:i], m.order[i+1:]...)
			break
		}
	}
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

// GetMountViewBinding 查询文件夹挂载视图绑定（"pluginId/viewId"，无绑定为空串）。
func (m *Manager) GetMountViewBinding(mountUID string) string {
	return m.bindings.Get(mountUID)
}

// SetMountViewBinding 设置绑定；viewKey 为空解绑。非空时校验插件已加载且视图存在。
func (m *Manager) SetMountViewBinding(mountUID, viewKey string) error {
	if strings.TrimSpace(mountUID) == "" {
		return errEmptyMountUID
	}
	if strings.TrimSpace(viewKey) != "" {
		pluginID, viewID, ok := strings.Cut(viewKey, "/")
		if !ok || pluginID == "" || viewID == "" || strings.Contains(viewID, "/") {
			return fmt.Errorf("invalid_params: viewKey 格式须为 pluginId/viewId，得到 %q", viewKey)
		}
		m.mu.RLock()
		rec := m.plugins[pluginID]
		m.mu.RUnlock()
		if rec == nil || rec.manifest == nil {
			return fmt.Errorf("not_found: 插件 %q 不存在或未加载", pluginID)
		}
		found := false
		for _, v := range rec.manifest.Contributes.MountViews {
			if v.ID == viewID {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("not_found: 插件 %q 无挂载视图 %q", pluginID, viewID)
		}
	}
	return m.bindings.Set(mountUID, viewKey)
}

// RegisterBuiltinDescriptors 登记宿主内置挂线入口（M3 接线复用同一描述符）。
func (m *Manager) RegisterBuiltinDescriptors(descriptors []NotchEntryDescriptor) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.builtinEntries = append([]NotchEntryDescriptor(nil), descriptors...)
}

// NotchEntryDescriptors 返回全部已启用插件的挂线入口描述符 + 已登记内置入口。
func (m *Manager) NotchEntryDescriptors() []NotchEntryDescriptor {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := append([]NotchEntryDescriptor(nil), m.builtinEntries...)
	for _, id := range m.order {
		rec := m.plugins[id]
		if rec == nil || rec.manifest == nil || rec.info.LoadError != "" || !rec.info.Enabled {
			continue
		}
		for _, e := range rec.manifest.Contributes.NotchEntries {
			iconPath := e.Icon
			if iconPath == "" {
				iconPath = rec.manifest.Icon
			}
			style := e.DefaultStyle
			if style.Size == "" {
				style.Size = "M"
			}
			if style.Skin == "" {
				style.Skin = "minimal"
			}
			out = append(out, NotchEntryDescriptor{
				Key:          EntryKey(SourcePluginKind, rec.manifest.ID, e.ID),
				Source:       SourcePluginKind,
				PluginID:     rec.manifest.ID,
				EntryID:      e.ID,
				Title:        e.Title,
				IconPath:     iconPath,
				IconName:     path.Base(iconPath),
				Action:       e.Action,
				DefaultStyle: style,
				BadgeEnabled: e.Badge,
			})
		}
	}
	return out
}

// SourcePluginKind 描述符 Source 字段值（外部/内置插件均为 "plugin"）。
const SourcePluginKind = "plugin"

// declaredEntryKeysLocked 汇总当前已声明可写运行时状态的挂线条目键（内置登记 + 全部已加载插件声明）。
func (m *Manager) declaredEntryKeysLocked() map[string]bool {
	keys := make(map[string]bool)
	for _, d := range m.builtinEntries {
		if d.Key != "" {
			keys[d.Key] = true
		}
	}
	for _, id := range m.order {
		rec := m.plugins[id]
		if rec == nil || rec.manifest == nil || rec.info.LoadError != "" {
			continue
		}
		for _, e := range rec.manifest.Contributes.NotchEntries {
			keys[EntryKey(SourcePluginKind, rec.manifest.ID, e.ID)] = true
		}
	}
	return keys
}

// pruneRuntimeToDeclaredLocked 清掉不再被任何已加载插件/内置登记声明的运行时状态（防 runtime 无界增长）。
func (m *Manager) pruneRuntimeToDeclaredLocked() {
	if len(m.runtime) == 0 {
		return
	}
	declared := m.declaredEntryKeysLocked()
	for key := range m.runtime {
		if !declared[key] {
			delete(m.runtime, key)
		}
	}
}

// SetEntryBadge 更新入口实时角标（nil 清除角标），并通知宿主刷新挂线。
// 未声明条目键一律拒绝写入（不建运行时项，防伪造键撑爆 runtime）。
func (m *Manager) SetEntryBadge(key string, badge *int) {
	m.mu.Lock()
	if !m.declaredEntryKeysLocked()[key] {
		m.mu.Unlock()
		return
	}
	st := m.runtimeStateLocked(key)
	if badge == nil {
		st.Badge = nil
	} else {
		v := *badge
		st.Badge = &v
	}
	backend := m.backend
	m.mu.Unlock()
	if backend != nil {
		backend.NotifyNotchBadgeChanged(key)
	}
}

// SetEntrySummary 更新 L 档摘要/进度，并通知宿主刷新挂线。未声明条目键同样拒绝写入。
func (m *Manager) SetEntrySummary(key, summary string, progress *float64) {
	m.mu.Lock()
	if !m.declaredEntryKeysLocked()[key] {
		m.mu.Unlock()
		return
	}
	st := m.runtimeStateLocked(key)
	st.Summary = summary
	if progress == nil {
		st.Progress = nil
	} else {
		v := *progress
		st.Progress = &v
	}
	backend := m.backend
	m.mu.Unlock()
	if backend != nil {
		backend.NotifyNotchBadgeChanged(key)
	}
}

func (m *Manager) runtimeStateLocked(key string) *EntryRuntimeState {
	st, ok := m.runtime[key]
	if !ok {
		st = &EntryRuntimeState{Key: key}
		m.runtime[key] = st
	}
	return st
}

// EntryRuntimeState 返回入口实时状态快照。
func (m *Manager) EntryRuntimeState(key string) (EntryRuntimeState, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	st, ok := m.runtime[key]
	if !ok {
		return EntryRuntimeState{}, false
	}
	cp := *st
	if st.Badge != nil {
		v := *st.Badge
		cp.Badge = &v
	}
	if st.Progress != nil {
		v := *st.Progress
		cp.Progress = &v
	}
	return cp, true
}

// RecordOwned 登记已创建条目到 owned.json（RPC 层在 createText 成功后调用）。
func (m *Manager) RecordOwned(pluginID, uid string) error {
	owned := m.OwnedFor(pluginID)
	if owned == nil {
		return fmt.Errorf("host_unavailable: 插件 %q 归属登记不可用", pluginID)
	}
	return owned.Add(uid)
}

// Owns 判断 uid 是否在插件归属集合内。
func (m *Manager) Owns(pluginID, uid string) bool {
	owned := m.OwnedFor(pluginID)
	return owned != nil && owned.Contains(uid)
}

func loadGrantIfExists(path string) (*Grant, bool, error) {
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return &Grant{GrantedPermissions: []Permission{}}, false, nil
		}
		return nil, false, fmt.Errorf("读取授权快照失败: %w", err)
	}
	g, err := LoadGrant(path)
	if err != nil {
		return nil, false, err
	}
	return g, true, nil
}

func manifestIDLoose(data []byte) string {
	var probe struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(data, &probe); err == nil {
		return probe.ID
	}
	return ""
}

// Compile-time 断言：清单宽松探针与 JSON 契约保持同步。
