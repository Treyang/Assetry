package plugin

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"assetry/internal/core/appconfig"
	"assetry/internal/core/libfs"
	"assetry/internal/facade"
)

//go:embed all:builtin
var builtinPluginFS embed.FS

// bindingsVersion 是 plugins-bindings.json 的结构版本；后续变更必须保持向后兼容读取。
const bindingsVersion = 1

var (
	// ErrPluginNotFound 表示插件 ID 不在当前注册表中。
	ErrPluginNotFound = errors.New("插件不存在")
	// ErrBuiltinPlugin 表示尝试卸载内置插件（内置插件随程序发布，不允许移除）。
	ErrBuiltinPlugin = errors.New("内置插件不允许卸载")
	// ErrMountNotBound 表示插件没有绑定到指定文件夹。
	ErrMountNotBound = errors.New("插件未绑定到该文件夹")
)

// HostOptions 是插件宿主的全部外部依赖。
type HostOptions struct {
	// Facade 必填：插件产出的资产与标签等写入一律经能力门面进入 Core。
	Facade *facade.Service
	// UserPluginsDir 可选：用户本地插件目录（每个子目录含 manifest.json + index.html）；不存在时静默跳过。
	UserPluginsDir string
	// BindingsPath 可选：绑定关系落盘路径；默认 os.UserConfigDir()/assetry/plugins-bindings.json。
	BindingsPath string
}

// pluginEntry 是注册表中的一条插件记录；manifest 与 fsys 在注册后只读。
type pluginEntry struct {
	manifest Manifest
	builtin  bool
	dirPath  string // 仅用户目录插件有值
	fsys     fs.FS
}

// Host 是单档轻 Web 插件宿主：负责注册发现、文件夹绑定与 sandbox 协议请求。
// 所有插件绑定关系只落盘到用户配置目录，绝不写入挂载目录或 SQLite。
type Host struct {
	facade       *facade.Service
	bindingsPath string
	mediaHandler http.Handler

	mu       sync.RWMutex
	plugins  map[string]*pluginEntry
	order    []string
	bindings map[string]map[string]struct{}
}

// bindingsDocument 是 plugins-bindings.json 的磁盘结构。
type bindingsDocument struct {
	Version  int                 `json:"version"`
	Bindings map[string][]string `json:"bindings"`
}

// NewHost 加载内置插件、可选扫描用户插件目录，并恢复绑定关系。
// 绑定文件损坏时返回错误且绝不覆盖原文件，避免静默丢失用户配置。
func NewHost(opts HostOptions) (*Host, error) {
	if opts.Facade == nil {
		return nil, errors.New("插件宿主缺少能力门面（HostOptions.Facade 必填）")
	}
	bindingsPath := strings.TrimSpace(opts.BindingsPath)
	if bindingsPath == "" {
		configDir, err := os.UserConfigDir()
		if err != nil {
			return nil, fmt.Errorf("无法定位用户配置目录: %w", err)
		}
		bindingsPath = filepath.Join(configDir, "assetry", "plugins-bindings.json")
	}
	host := &Host{
		facade:       opts.Facade,
		bindingsPath: bindingsPath,
		mediaHandler: facade.NewMediaHandler(opts.Facade),
		plugins:      make(map[string]*pluginEntry),
		bindings:     make(map[string]map[string]struct{}),
	}
	if err := host.loadBuiltinPlugins(); err != nil {
		return nil, err
	}
	if err := host.loadUserPlugins(opts.UserPluginsDir); err != nil {
		return nil, err
	}
	if err := host.loadBindings(); err != nil {
		return nil, err
	}
	return host, nil
}

// loadBuiltinPlugins 从 go:embed 的内置目录逐个加载插件；内置清单损坏视为程序错误。
func (h *Host) loadBuiltinPlugins() error {
	entries, err := fs.ReadDir(builtinPluginFS, "builtin")
	if err != nil {
		return fmt.Errorf("读取内置插件目录失败: %w", err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := path.Join("builtin", entry.Name())
		manifest, err := readManifestFS(builtinPluginFS, dir)
		if err != nil {
			return fmt.Errorf("内置插件 %s 清单无效: %w", entry.Name(), err)
		}
		if err := ensureFSRegularFile(builtinPluginFS, path.Join(dir, manifest.Entry)); err != nil {
			return fmt.Errorf("内置插件 %s 入口不可用: %w", manifest.ID, err)
		}
		pluginFS, err := fs.Sub(builtinPluginFS, dir)
		if err != nil {
			return fmt.Errorf("内置插件 %s 资源根无效: %w", manifest.ID, err)
		}
		if _, exists := h.plugins[manifest.ID]; exists {
			return fmt.Errorf("内置插件 ID 重复: %s", manifest.ID)
		}
		h.plugins[manifest.ID] = &pluginEntry{manifest: manifest, builtin: true, fsys: pluginFS}
		h.order = append(h.order, manifest.ID)
	}
	return nil
}

// loadUserPlugins 扫描用户插件目录的一级子目录。
// 单个用户插件清单畸形、入口越界或与内置 ID 冲突时跳过该插件，但不影响其它插件与应用启动。
func (h *Host) loadUserPlugins(rawDir string) error {
	dir := strings.TrimSpace(rawDir)
	if dir == "" {
		return nil
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("解析用户插件目录失败: %w", err)
	}
	entries, err := os.ReadDir(absDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("扫描用户插件目录失败: %w", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pluginDir := filepath.Join(absDir, entry.Name())
		manifest, err := readManifestFS(os.DirFS(pluginDir), ".")
		if err != nil {
			log.Printf("assetry/plugin: 跳过用户插件 %s：清单无效（%v）", entry.Name(), err)
			continue
		}
		entryAbs := filepath.Join(pluginDir, filepath.FromSlash(manifest.Entry))
		within, err := libfs.RealPathWithin(pluginDir, entryAbs)
		if err != nil || !within {
			log.Printf("assetry/plugin: 跳过用户插件 %s：入口越界（%v）", entry.Name(), err)
			continue
		}
		info, statErr := os.Stat(entryAbs)
		if statErr != nil || !info.Mode().IsRegular() {
			log.Printf("assetry/plugin: 跳过用户插件 %s：入口不是普通文件（%v）", entry.Name(), statErr)
			continue
		}
		if _, exists := h.plugins[manifest.ID]; exists {
			log.Printf("assetry/plugin: 跳过用户插件 %s：ID %s 与已加载插件冲突", entry.Name(), manifest.ID)
			continue
		}
		h.plugins[manifest.ID] = &pluginEntry{
			manifest: manifest,
			builtin:  false,
			dirPath:  pluginDir,
			fsys:     os.DirFS(pluginDir),
		}
		h.order = append(h.order, manifest.ID)
	}
	return nil
}

// readManifestFS 读取并校验指定目录下的 manifest.json。
func readManifestFS(fsys fs.FS, dir string) (Manifest, error) {
	data, err := fs.ReadFile(fsys, path.Join(dir, "manifest.json"))
	if err != nil {
		return Manifest{}, fmt.Errorf("读取 manifest.json 失败: %w", err)
	}
	var raw Manifest
	if err := json.Unmarshal(data, &raw); err != nil {
		return Manifest{}, fmt.Errorf("manifest.json 不是合法 JSON: %w", err)
	}
	return normalizeManifest(raw)
}

// ensureFSRegularFile 校验 fs.FS 中的入口存在且是普通文件。
func ensureFSRegularFile(fsys fs.FS, name string) error {
	info, err := fs.Stat(fsys, name)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s 不是普通文件", name)
	}
	return nil
}

// loadBindings 读取绑定关系；文件不存在按空处理，损坏时报错保留原文件。
func (h *Host) loadBindings() error {
	data, exists, err := appconfig.ReadConfigFile(h.bindingsPath)
	if err != nil {
		return fmt.Errorf("读取插件绑定配置失败: %w", err)
	}
	if !exists {
		return nil
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return fmt.Errorf("插件绑定配置为空或损坏（原文件已保留）: %s", h.bindingsPath)
	}
	var doc bindingsDocument
	if err := json.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("插件绑定配置损坏（原文件已保留）: %w", err)
	}
	if doc.Version != 0 && doc.Version != bindingsVersion {
		return fmt.Errorf("插件绑定配置版本 %d 不受支持（原文件已保留）", doc.Version)
	}
	for pluginID, mounts := range doc.Bindings {
		id := strings.TrimSpace(pluginID)
		if id == "" {
			continue
		}
		set := make(map[string]struct{}, len(mounts))
		for _, mount := range mounts {
			uid := strings.TrimSpace(mount)
			if uid != "" {
				set[uid] = struct{}{}
			}
		}
		if len(set) > 0 {
			h.bindings[id] = set
		}
	}
	return nil
}

// saveBindingsLocked 把当前绑定关系原子写入用户配置目录；调用方必须持有写锁。
func (h *Host) saveBindingsLocked() error {
	doc := bindingsDocument{Version: bindingsVersion, Bindings: make(map[string][]string, len(h.bindings))}
	for pluginID, mounts := range h.bindings {
		if len(mounts) == 0 {
			continue
		}
		doc.Bindings[pluginID] = sortedStringSet(mounts)
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化插件绑定配置失败: %w", err)
	}
	data = append(data, '\n')
	if err := appconfig.WriteConfigFileAtomic(h.bindingsPath, data); err != nil {
		return fmt.Errorf("写入插件绑定配置失败: %w", err)
	}
	return nil
}

// ListPlugins 返回全部已注册插件（内置在前、用户插件按目录名排序）。
func (h *Host) ListPlugins() []PluginInfo {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]PluginInfo, 0, len(h.order))
	for _, pluginID := range h.order {
		entry, ok := h.plugins[pluginID]
		if !ok {
			continue
		}
		out = append(out, PluginInfo{
			Manifest:    cloneManifest(entry.manifest),
			Builtin:     entry.builtin,
			DirPath:     entry.dirPath,
			BoundMounts: sortedStringSet(h.bindings[pluginID]),
		})
	}
	return out
}

// PluginsForMount 返回绑定到指定文件夹的全部插件（保持注册表顺序）。
func (h *Host) PluginsForMount(mountUID string) []PluginInfo {
	uid := strings.TrimSpace(mountUID)
	out := make([]PluginInfo, 0)
	if uid == "" {
		return out
	}
	for _, info := range h.ListPlugins() {
		for _, bound := range info.BoundMounts {
			if bound == uid {
				out = append(out, info)
				break
			}
		}
	}
	return out
}

// BindMount 建立插件到文件夹的绑定（多对多，幂等），并原子落盘。
func (h *Host) BindMount(pluginID, mountUID string) error {
	id := strings.TrimSpace(pluginID)
	uid := strings.TrimSpace(mountUID)
	if uid == "" {
		return errors.New("文件夹 UID 不能为空")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.plugins[id]; !ok {
		return fmt.Errorf("%w: %s", ErrPluginNotFound, id)
	}
	if _, bound := h.bindings[id][uid]; bound {
		return nil
	}
	next := cloneBindings(h.bindings)
	if next[id] == nil {
		next[id] = make(map[string]struct{})
	}
	next[id][uid] = struct{}{}
	if err := h.saveBindingsWith(next); err != nil {
		return err
	}
	h.bindings = next
	return nil
}

// UnbindMount 解除插件到文件夹的绑定；只改绑定关系，绝不触碰磁盘资产或 Core 条目。
func (h *Host) UnbindMount(pluginID, mountUID string) error {
	id := strings.TrimSpace(pluginID)
	uid := strings.TrimSpace(mountUID)
	if uid == "" {
		return errors.New("文件夹 UID 不能为空")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.plugins[id]; !ok {
		return fmt.Errorf("%w: %s", ErrPluginNotFound, id)
	}
	if _, bound := h.bindings[id][uid]; !bound {
		return nil
	}
	next := cloneBindings(h.bindings)
	delete(next[id], uid)
	if len(next[id]) == 0 {
		delete(next, id)
	}
	if err := h.saveBindingsWith(next); err != nil {
		return err
	}
	h.bindings = next
	return nil
}

// UninstallUserPlugin 卸载用户插件：仅清理绑定并从注册表移除，绝不删除插件目录或挂载目录资产。
// 内置插件拒绝卸载。
func (h *Host) UninstallUserPlugin(pluginID string) error {
	id := strings.TrimSpace(pluginID)
	h.mu.Lock()
	defer h.mu.Unlock()
	entry, ok := h.plugins[id]
	if !ok {
		return fmt.Errorf("%w: %s", ErrPluginNotFound, id)
	}
	if entry.builtin {
		return fmt.Errorf("%w: %s", ErrBuiltinPlugin, id)
	}
	next := cloneBindings(h.bindings)
	delete(next, id)
	if err := h.saveBindingsWith(next); err != nil {
		return err
	}
	h.bindings = next
	delete(h.plugins, id)
	for index, registered := range h.order {
		if registered == id {
			h.order = append(h.order[:index], h.order[index+1:]...)
			break
		}
	}
	return nil
}

// PluginURL 返回绑定后的插件页面地址；未绑定或插件不存在时返回错误。
func (h *Host) PluginURL(pluginID, mountUID string) (string, error) {
	id := strings.TrimSpace(pluginID)
	uid := strings.TrimSpace(mountUID)
	if uid == "" {
		return "", errors.New("文件夹 UID 不能为空")
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	entry, ok := h.plugins[id]
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrPluginNotFound, id)
	}
	if _, bound := h.bindings[id][uid]; !bound {
		return "", fmt.Errorf("%w: %s -> %s", ErrMountNotBound, id, uid)
	}
	target := url.URL{
		Scheme:   "assetry-plugin",
		Host:     id,
		Path:     "/" + entry.manifest.Entry,
		RawQuery: url.Values{"mountUid": []string{uid}}.Encode(),
	}
	return target.String(), nil
}

// plugin 按 ID 取注册表记录；插件被并发卸载时返回 nil。
func (h *Host) plugin(pluginID string) *pluginEntry {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.plugins[pluginID]
}

// isBound 判断插件是否绑定到指定文件夹。
func (h *Host) isBound(pluginID, mountUID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	_, ok := h.bindings[pluginID][mountUID]
	return ok
}

// saveBindingsWith 在不修改内存状态的前提下写入候选绑定集合；调用方必须持有写锁。
func (h *Host) saveBindingsWith(candidate map[string]map[string]struct{}) error {
	previous := h.bindings
	h.bindings = candidate
	err := h.saveBindingsLocked()
	h.bindings = previous
	return err
}

// cloneBindings 深拷贝绑定索引。
func cloneBindings(source map[string]map[string]struct{}) map[string]map[string]struct{} {
	cloned := make(map[string]map[string]struct{}, len(source))
	for pluginID, mounts := range source {
		copied := make(map[string]struct{}, len(mounts))
		for mount := range mounts {
			copied[mount] = struct{}{}
		}
		cloned[pluginID] = copied
	}
	return cloned
}

// sortedStringSet 把集合转成排序后的字符串切片，空集合返回 [] 保证 JSON 友好。
func sortedStringSet(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for value := range set {
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}
