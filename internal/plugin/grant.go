package plugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"assetry/internal/core/appconfig"
)

type (
	Grant struct {
		Enabled            bool         `json:"enabled"`
		GrantedVersion     string       `json:"grantedVersion,omitempty"`
		GrantedPermissions []Permission `json:"grantedPermissions"`
		NeedsReapproval    bool         `json:"needsReapproval,omitempty"`
		UpdatedAt          string       `json:"updatedAt,omitempty"`
	}
	OwnedStore struct {
		mu       sync.Mutex
		path     string
		uids     map[string]bool
		revision int64
	}
	ownedFile struct {
		Revision int64    `json:"revision"`
		UIDs     []string `json:"uids"`
	}
	MountViewBindings struct {
		mu   sync.Mutex
		path string
		m    map[string]string
	}
)

var errEmptyMountUID = errors.New("mountUID 为空")

func PluginDataDir(hub, id string) string { return filepath.Join(hub, ".assetry", "plugin-data", id) }
func GrantPath(hub, id string) string     { return filepath.Join(PluginDataDir(hub, id), "grant.json") }
func OwnedPath(hub, id string) string     { return filepath.Join(PluginDataDir(hub, id), "owned.json") }
func BindingsPath(hub string) string      { return filepath.Join(hub, ".assetry", "plugin-bindings.json") }
func (g *Grant) Covers(req []Permission) bool {
	return !slices.ContainsFunc(req, func(p Permission) bool { return !slices.Contains(g.GrantedPermissions, p) })
}
func writeJSONAtomic(p, label string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化%s失败: %w", label, err)
	}
	return appconfig.WriteConfigFileAtomic(p, append(data, '\n'))
}
func readJSONFile(p, label string, dst any) (bool, error) {
	data, exists, err := appconfig.ReadConfigFile(p)
	if err != nil || !exists {
		return exists, err
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return true, fmt.Errorf("解析%s失败: %w", label, err)
	}
	return true, nil
}
func LoadGrant(p string) (*Grant, error) {
	g := &Grant{GrantedPermissions: []Permission{}}
	if _, err := readJSONFile(p, "授权快照", g); err != nil {
		return nil, err
	}
	if g.GrantedPermissions == nil {
		g.GrantedPermissions = []Permission{}
	}
	return g, nil
}
func SaveGrant(p string, g *Grant, now time.Time) error {
	sorted := append([]Permission{}, g.GrantedPermissions...)
	slices.Sort(sorted)
	g.GrantedPermissions, g.UpdatedAt = sorted, now.UTC().Format(time.RFC3339)
	return writeJSONAtomic(p, "授权快照", g)
}
func OpenOwned(p string) (*OwnedStore, error) {
	s, f := &OwnedStore{path: p, uids: map[string]bool{}}, ownedFile{}
	if exists, err := readJSONFile(p, "归属登记", &f); err != nil {
		return nil, err
	} else if exists {
		s.revision = f.Revision
		for _, uid := range f.UIDs {
			s.uids[uid] = true
		}
	}
	return s, nil
}
func (s *OwnedStore) Contains(uid string) bool { s.mu.Lock(); defer s.mu.Unlock(); return s.uids[uid] }
func (s *OwnedStore) List() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Sorted(maps.Keys(s.uids))
}
func (s *OwnedStore) Add(uid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.uids[uid] {
		return nil
	}
	next := maps.Clone(s.uids)
	next[uid] = true
	if err := writeJSONAtomic(s.path, "归属登记", ownedFile{Revision: s.revision + 1, UIDs: slices.Sorted(maps.Keys(next))}); err != nil {
		return err
	}
	s.uids, s.revision = next, s.revision+1
	return nil
}
func OpenMountViewBindings(p string) (*MountViewBindings, error) {
	b := &MountViewBindings{path: p, m: map[string]string{}}
	var raw map[string]string
	if exists, err := readJSONFile(p, "挂载视图绑定", &raw); err != nil {
		return nil, err
	} else if exists && raw != nil {
		b.m = raw
	}
	return b, nil
}
func (b *MountViewBindings) Get(uid string) string { b.mu.Lock(); defer b.mu.Unlock(); return b.m[uid] }
func (b *MountViewBindings) Set(mountUID, viewKey string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	next := maps.Clone(b.m)
	if strings.TrimSpace(viewKey) == "" {
		delete(next, mountUID)
	} else {
		next[mountUID] = viewKey
	}
	if err := writeJSONAtomic(b.path, "挂载视图绑定", next); err != nil {
		return err
	}
	b.m = next
	return nil
}
