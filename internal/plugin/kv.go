package plugin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"assetry/internal/core/appconfig"
)

const (
	KVMaxTotalBytes = 1 << 20
	KVMaxKeys       = 1000
	KVMaxKeyBytes   = 128
	KVMaxValueBytes = 64 << 10
	kvFileName      = "kv.json"
)

var (
	ErrKVQuotaExceeded = errors.New("quota_exceeded")
	ErrKVConflict      = errors.New("conflict")
	ErrKVInvalidKey    = errors.New("invalid_params: KV key 不合法")
	ErrKVInvalidValue  = errors.New("invalid_params: KV value 不是合法 JSON")
)

type (
	KVOp struct {
		Op    string          `json:"op"`
		Key   string          `json:"key"`
		Value json.RawMessage `json:"value,omitempty"`
	}
	KVEntry struct {
		Key   string          `json:"key"`
		Value json.RawMessage `json:"value"`
	}
	kvFile struct {
		Revision int64                      `json:"revision"`
		Entries  map[string]json.RawMessage `json:"entries"`
	}
	KVStore struct {
		mu             sync.Mutex
		pluginID, path string
		revision       int64
		entries        map[string]json.RawMessage
		onCorrupt      func(pluginID, backupPath string)
		now            func() time.Time
	}
)

func KVPath(hub, id string) string { return filepath.Join(PluginDataDir(hub, id), kvFileName) }
func (s *KVStore) Revision() int64 { s.mu.Lock(); defer s.mu.Unlock(); return s.revision }
func (s *KVStore) Set(k string, raw json.RawMessage) (int64, error) {
	return s.SetIfRevision(k, raw, nil)
}
func (s *KVStore) SetIfRevision(k string, raw json.RawMessage, r *int64) (int64, error) {
	return s.Transact([]KVOp{{Op: "set", Key: k, Value: raw}}, r)
}
func (s *KVStore) Delete(k string) (int64, error) {
	return s.Transact([]KVOp{{Op: "delete", Key: k}}, nil)
}

func OpenKV(pluginID, hubDataDir string, onCorrupt func(pluginID, backupPath string)) (*KVStore, error) {
	if strings.TrimSpace(pluginID) == "" {
		return nil, fmt.Errorf("pluginID 为空，无法打开 KV")
	}
	p := KVPath(hubDataDir, pluginID)
	s := &KVStore{pluginID: pluginID, path: p, entries: map[string]json.RawMessage{}, onCorrupt: onCorrupt, now: time.Now}
	data, exists, err := appconfig.ReadConfigFile(p)
	if err != nil || !exists {
		return s, err
	}
	var f kvFile
	if json.Unmarshal(data, &f) != nil {
		backup := fmt.Sprintf("%s.corrupt-%d", s.path, s.now().Unix())
		_ = os.Rename(s.path, backup)
		if s.onCorrupt != nil {
			s.onCorrupt(pluginID, backup)
		}
		return s, nil
	}
	if f.Entries != nil {
		s.entries = f.Entries
	}
	s.revision = f.Revision
	return s, nil
}
func (s *KVStore) Get(key string) (json.RawMessage, bool, int64, error) {
	if err := validateKVKey(key); err != nil {
		return nil, false, 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.entries[key]
	return pick(ok, bytes.Clone(v), nil), ok, s.revision, nil
}
func (s *KVStore) List(prefix string) ([]KVEntry, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]KVEntry, 0, len(s.entries))
	for _, k := range slices.Sorted(maps.Keys(s.entries)) {
		if strings.HasPrefix(k, prefix) {
			out = append(out, KVEntry{Key: k, Value: bytes.Clone(s.entries[k])})
		}
	}
	return out, s.revision, nil
}
func (s *KVStore) Transact(ops []KVOp, ifRevision *int64) (int64, error) {
	if len(ops) == 0 {
		return s.Revision(), nil
	}
	for _, op := range ops {
		if err := validateKVOp(op); err != nil {
			return 0, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ifRevision != nil && *ifRevision != s.revision {
		return s.revision, ErrKVConflict
	}
	next := make(map[string]json.RawMessage, len(s.entries))
	for k, v := range s.entries {
		next[k] = bytes.Clone(v)
	}
	for _, op := range ops {
		if op.Op == "set" {
			next[op.Key] = bytes.Clone(op.Value)
		} else {
			delete(next, op.Key)
		}
	}
	payload, err := json.Marshal(kvFile{Revision: s.revision + 1, Entries: next})
	if len(next) > KVMaxKeys || len(payload) > KVMaxTotalBytes {
		return s.revision, ErrKVQuotaExceeded
	}
	if err != nil {
		return s.revision, fmt.Errorf("序列化 KV 失败: %w", err)
	}
	if err := appconfig.WriteConfigFileAtomic(s.path, payload); err != nil {
		return s.revision, err
	}
	s.entries, s.revision = next, s.revision+1
	return s.revision, nil
}
func validateKVOp(op KVOp) error {
	if op.Op != "set" && op.Op != "delete" {
		return fmt.Errorf("invalid_params: KVOp.op 仅允许 set/delete，得到 %q", op.Op)
	}
	return firstErr(validateKVKey(op.Key), pick(op.Op == "set", validateKVValue(op.Value), nil))
}
func validateKVKey(k string) error {
	if k == "" || len(k) > KVMaxKeyBytes || strings.ContainsAny(k, "\x00\r\n") {
		return fmt.Errorf("%w: %s", ErrKVInvalidKey, pick(k == "", "key 非空", pick(len(k) > KVMaxKeyBytes, fmt.Sprintf("key 超过 %d 字节", KVMaxKeyBytes), "key 含控制字符")))
	}
	return nil
}
func validateKVValue(raw json.RawMessage) error {
	if len(raw) > KVMaxValueBytes {
		return ErrKVQuotaExceeded
	}
	if len(raw) == 0 || !json.Valid(raw) {
		return fmt.Errorf("%w: %s", ErrKVInvalidValue, pick(len(raw) == 0, "value 为空", "value 不是合法 JSON"))
	}
	return nil
}
