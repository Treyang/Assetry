package plugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"assetry/internal/core/appconfig"
)

// KV 配额红线（017 M2 双层数据契约）。
const (
	KVMaxTotalBytes = 1 << 20  // 单插件总序列化字节 ≤ 1 MiB
	KVMaxKeys       = 1000     // 总键数上限
	KVMaxKeyBytes   = 128      // 单 key 字节上限
	KVMaxValueBytes = 64 << 10 // 单 value JSON ≤ 64 KiB
	kvFileName      = "kv.json"
)

// KV 错误码（与 RPC 错误码集对齐）。
var (
	ErrKVQuotaExceeded = errors.New("quota_exceeded")
	ErrKVConflict      = errors.New("conflict")
	ErrKVInvalidKey    = errors.New("invalid_params: KV key 不合法")
	ErrKVInvalidValue  = errors.New("invalid_params: KV value 不是合法 JSON")
)

// KVOp 单次事务操作：Op 为 "set" 或 "delete"。
type KVOp struct {
	Op    string          `json:"op"`
	Key   string          `json:"key"`
	Value json.RawMessage `json:"value,omitempty"`
}

// KVEntry List 返回的单条键值。
type KVEntry struct {
	Key   string          `json:"key"`
	Value json.RawMessage `json:"value"`
}

type kvFile struct {
	Revision int64                      `json:"revision"`
	Entries  map[string]json.RawMessage `json:"entries"`
}

// KVStore 单插件私有 KV 存储：进程内独立互斥锁 + revision CAS + 原子落盘。
type KVStore struct {
	mu        sync.Mutex
	pluginID  string
	path      string
	revision  int64
	entries   map[string]json.RawMessage
	onCorrupt func(pluginID, backupPath string)
	now       func() time.Time
}

// OpenKV 打开（或新建空）某插件 KV 文件。文件损坏时重命名保留现场并回调通知。
func OpenKV(pluginID, hubDataDir string, onCorrupt func(pluginID, backupPath string)) (*KVStore, error) {
	if strings.TrimSpace(pluginID) == "" {
		return nil, fmt.Errorf("pluginID 为空，无法打开 KV")
	}
	path := KVPath(hubDataDir, pluginID)
	s := &KVStore{
		pluginID:  pluginID,
		path:      path,
		entries:   map[string]json.RawMessage{},
		onCorrupt: onCorrupt,
		now:       time.Now,
	}
	data, exists, err := appconfig.ReadConfigFile(path)
	if err != nil {
		return nil, err
	}
	if !exists {
		return s, nil
	}
	var f kvFile
	if err := json.Unmarshal(data, &f); err != nil {
		backup := s.quarantineCorrupt()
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

// KVPath 返回插件私有 KV 文件路径：<hub>/.assetry/plugin-data/<id>/kv.json（随库迁移）。
func KVPath(hubDataDir, pluginID string) string {
	return filepath.Join(hubDataDir, ".assetry", "plugin-data", pluginID, kvFileName)
}

func (s *KVStore) quarantineCorrupt() string {
	backup := fmt.Sprintf("%s.corrupt-%d", s.path, s.now().Unix())
	_ = os.Rename(s.path, backup)
	return backup
}

// Revision 返回当前修订号。
func (s *KVStore) Revision() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.revision
}

// Get 读取单个键，返回原始 JSON 与当前 revision。
func (s *KVStore) Get(key string) (json.RawMessage, bool, int64, error) {
	if err := validateKVKey(key); err != nil {
		return nil, false, 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.entries[key]
	if !ok {
		return nil, false, s.revision, nil
	}
	cp := make(json.RawMessage, len(v))
	copy(cp, v)
	return cp, true, s.revision, nil
}

// List 按前缀列出全部键值（键序确定）。
func (s *KVStore) List(prefix string) ([]KVEntry, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := make([]string, 0, len(s.entries))
	for k := range s.entries {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	out := make([]KVEntry, 0, len(keys))
	for _, k := range keys {
		v := s.entries[k]
		cp := make(json.RawMessage, len(v))
		copy(cp, v)
		out = append(out, KVEntry{Key: k, Value: cp})
	}
	return out, s.revision, nil
}

// Set 写入单个键并递增 revision，返回新 revision。
func (s *KVStore) Set(key string, raw json.RawMessage) (int64, error) {
	return s.SetIfRevision(key, raw, nil)
}

// SetIfRevision 带 CAS 的单键写入：ifRevision 非 nil 且与当前不一致时返回 conflict。
func (s *KVStore) SetIfRevision(key string, raw json.RawMessage, ifRevision *int64) (int64, error) {
	if err := validateKVKey(key); err != nil {
		return 0, err
	}
	if err := validateKVValue(raw); err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ifRevision != nil && *ifRevision != s.revision {
		return s.revision, ErrKVConflict
	}
	next := cloneEntries(s.entries)
	cp := make(json.RawMessage, len(raw))
	copy(cp, raw)
	next[key] = cp
	return s.commitLocked(next)
}

// Delete 删除单个键（不存在亦视为成功，幂等）。
func (s *KVStore) Delete(key string) (int64, error) {
	return s.Transact([]KVOp{{Op: "delete", Key: key}}, nil)
}

// Transact 全有或全无事务：先全量校验，任一失败整批不落盘。
// ifRevision 非 nil 且与当前不一致时返回 conflict。
func (s *KVStore) Transact(ops []KVOp, ifRevision *int64) (int64, error) {
	if len(ops) == 0 {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.revision, nil
	}
	for _, op := range ops {
		if op.Op != "set" && op.Op != "delete" {
			return 0, fmt.Errorf("invalid_params: KVOp.op 仅允许 set/delete，得到 %q", op.Op)
		}
		if err := validateKVKey(op.Key); err != nil {
			return 0, err
		}
		if op.Op == "set" {
			if err := validateKVValue(op.Value); err != nil {
				return 0, err
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ifRevision != nil && *ifRevision != s.revision {
		return s.revision, ErrKVConflict
	}
	next := cloneEntries(s.entries)
	for _, op := range ops {
		if op.Op == "set" {
			cp := make(json.RawMessage, len(op.Value))
			copy(cp, op.Value)
			next[op.Key] = cp
		} else {
			delete(next, op.Key)
		}
	}
	return s.commitLocked(next)
}

// commitLocked 在已持有锁时校验配额并原子落盘；成功后替换内存状态并递增 revision。
func (s *KVStore) commitLocked(next map[string]json.RawMessage) (int64, error) {
	if len(next) > KVMaxKeys {
		return s.revision, ErrKVQuotaExceeded
	}
	payload, err := marshalKVFile(s.revision+1, next)
	if err != nil {
		return s.revision, fmt.Errorf("序列化 KV 失败: %w", err)
	}
	if len(payload) > KVMaxTotalBytes {
		return s.revision, ErrKVQuotaExceeded
	}
	if err := appconfig.WriteConfigFileAtomic(s.path, payload); err != nil {
		return s.revision, err
	}
	s.entries = next
	s.revision++
	return s.revision, nil
}

func marshalKVFile(revision int64, entries map[string]json.RawMessage) ([]byte, error) {
	if entries == nil {
		entries = map[string]json.RawMessage{}
	}
	return json.Marshal(kvFile{Revision: revision, Entries: entries})
}

func cloneEntries(in map[string]json.RawMessage) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(in))
	for k, v := range in {
		cp := make(json.RawMessage, len(v))
		copy(cp, v)
		out[k] = cp
	}
	return out
}

func validateKVKey(key string) error {
	if key == "" {
		return fmt.Errorf("%w: key 非空", ErrKVInvalidKey)
	}
	if len(key) > KVMaxKeyBytes {
		return fmt.Errorf("%w: key 超过 %d 字节", ErrKVInvalidKey, KVMaxKeyBytes)
	}
	if strings.ContainsAny(key, "\x00\r\n") {
		return fmt.Errorf("%w: key 含控制字符", ErrKVInvalidKey)
	}
	return nil
}

func validateKVValue(raw json.RawMessage) error {
	if len(raw) == 0 {
		return fmt.Errorf("%w: value 为空", ErrKVInvalidValue)
	}
	if len(raw) > KVMaxValueBytes {
		return ErrKVQuotaExceeded
	}
	if !json.Valid(raw) {
		return fmt.Errorf("%w: %s", ErrKVInvalidValue, "value 不是合法 JSON")
	}
	return nil
}
