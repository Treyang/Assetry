package plugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"assetry/internal/core/appconfig"
)

// Grant 权限授权快照（grant.json）。
type Grant struct {
	Enabled            bool         `json:"enabled"`
	GrantedVersion     string       `json:"grantedVersion,omitempty"`
	GrantedPermissions []Permission `json:"grantedPermissions"`
	NeedsReapproval    bool         `json:"needsReapproval,omitempty"`
	UpdatedAt          string       `json:"updatedAt,omitempty"`
}

func (g *Grant) Covers(requested []Permission) bool {
	granted := map[string]bool{}
	for _, p := range g.GrantedPermissions {
		granted[string(p)] = true
	}
	for _, p := range requested {
		if !granted[string(p)] {
			return false
		}
	}
	return true
}

// GrantPath 返回 grant.json 路径。
func GrantPath(hubDataDir, pluginID string) string {
	return filepath.Join(hubDataDir, ".assetry", "plugin-data", pluginID, "grant.json")
}

// OwnedPath 返回 owned.json 路径。
func OwnedPath(hubDataDir, pluginID string) string {
	return filepath.Join(hubDataDir, ".assetry", "plugin-data", pluginID, "owned.json")
}

// PluginDataDir 返回插件私有数据目录。
func PluginDataDir(hubDataDir, pluginID string) string {
	return filepath.Join(hubDataDir, ".assetry", "plugin-data", pluginID)
}

// LoadGrant 读取授权快照；文件不存在返回零值快照（enabled=false）。
func LoadGrant(path string) (*Grant, error) {
	data, exists, err := appconfig.ReadConfigFile(path)
	if err != nil {
		return nil, err
	}
	if !exists {
		return &Grant{GrantedPermissions: []Permission{}}, nil
	}
	var g Grant
	if err := json.Unmarshal(data, &g); err != nil {
		return nil, fmt.Errorf("解析授权快照失败: %w", err)
	}
	if g.GrantedPermissions == nil {
		g.GrantedPermissions = []Permission{}
	}
	return &g, nil
}

// SaveGrant 原子写入授权快照（刷新 updatedAt）。
func SaveGrant(path string, g *Grant, now time.Time) error {
	if g.GrantedPermissions == nil {
		g.GrantedPermissions = []Permission{}
	}
	sorted := append([]Permission(nil), g.GrantedPermissions...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	g.GrantedPermissions = sorted
	g.UpdatedAt = now.UTC().Format(time.RFC3339)
	data, err := json.MarshalIndent(g, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化授权快照失败: %w", err)
	}
	return appconfig.WriteConfigFileAtomic(path, append(data, '\n'))
}

// OwnedStore 维护插件经 assets.createText 创建条目的 uid 集合（owned.json）。
type OwnedStore struct {
	mu       sync.Mutex
	path     string
	uids     map[string]bool
	revision int64
}

type ownedFile struct {
	Revision int64    `json:"revision"`
	UIDs     []string `json:"uids"`
}

// OpenOwned 打开归属登记；损坏时返回空登记并报错由调用方决定（不静默吞）。
func OpenOwned(path string) (*OwnedStore, error) {
	s := &OwnedStore{path: path, uids: map[string]bool{}}
	data, exists, err := appconfig.ReadConfigFile(path)
	if err != nil {
		return nil, err
	}
	if !exists {
		return s, nil
	}
	var f ownedFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("解析归属登记失败: %w", err)
	}
	s.revision = f.Revision
	for _, uid := range f.UIDs {
		s.uids[uid] = true
	}
	return s, nil
}

// Contains 判断 uid 是否在归属集合内（updateText 强校验）。
func (s *OwnedStore) Contains(uid string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.uids[uid]
}

// Add 登记新条目并原子落盘。
func (s *OwnedStore) Add(uid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.uids[uid] {
		return nil
	}
	next := make(map[string]bool, len(s.uids)+1)
	for k := range s.uids {
		next[k] = true
	}
	next[uid] = true
	return s.commitLocked(next)
}

// List 返回已登记 uid（排序后）。
func (s *OwnedStore) List() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.uids))
	for uid := range s.uids {
		out = append(out, uid)
	}
	sort.Strings(out)
	return out
}

func (s *OwnedStore) commitLocked(next map[string]bool) error {
	uids := make([]string, 0, len(next))
	for uid := range next {
		uids = append(uids, uid)
	}
	sort.Strings(uids)
	data, err := json.MarshalIndent(ownedFile{Revision: s.revision + 1, UIDs: uids}, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化归属登记失败: %w", err)
	}
	if err := appconfig.WriteConfigFileAtomic(s.path, append(data, '\n')); err != nil {
		return err
	}
	s.uids = next
	s.revision++
	return nil
}

// MountViewBindings 文件夹 1 对多挂载视图绑定（plugin-bindings.json，零污染挂载目录）。
type MountViewBindings struct {
	mu   sync.Mutex
	path string
	m    map[string]string // mountUID -> "pluginId/viewId"
}

// BindingsPath 返回绑定文件路径：<hub>/.assetry/plugin-bindings.json。
func BindingsPath(hubDataDir string) string {
	return filepath.Join(hubDataDir, ".assetry", "plugin-bindings.json")
}

// OpenMountViewBindings 打开绑定表（不存在视为空表）。
func OpenMountViewBindings(path string) (*MountViewBindings, error) {
	b := &MountViewBindings{path: path, m: map[string]string{}}
	data, exists, err := appconfig.ReadConfigFile(path)
	if err != nil {
		return nil, err
	}
	if !exists {
		return b, nil
	}
	var raw map[string]string
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("解析挂载视图绑定失败: %w", err)
	}
	if raw != nil {
		b.m = raw
	}
	return b, nil
}

// Get 查询挂载的视图绑定，无绑定返回空串。
func (b *MountViewBindings) Get(mountUID string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.m[mountUID]
}

// Set 设置绑定；viewKey 为空表示解绑。格式校验由管理器负责。
func (b *MountViewBindings) Set(mountUID, viewKey string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	next := make(map[string]string, len(b.m)+1)
	for k, v := range b.m {
		next[k] = v
	}
	if strings.TrimSpace(viewKey) == "" {
		delete(next, mountUID)
	} else {
		next[mountUID] = viewKey
	}
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化挂载视图绑定失败: %w", err)
	}
	if err := appconfig.WriteConfigFileAtomic(b.path, append(data, '\n')); err != nil {
		return err
	}
	b.m = next
	return nil
}

var errEmptyMountUID = errors.New("mountUID 为空")
