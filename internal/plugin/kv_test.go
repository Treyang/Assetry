package plugin

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func openTestKV(t *testing.T, hub, id string) *KVStore {
	t.Helper()
	s, err := OpenKV(id, hub, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestKVBasicOpsAndRevision(t *testing.T) {
	hub := t.TempDir()
	s := openTestKV(t, hub, "dev.test.hello")
	rev, err := s.Set("a", json.RawMessage(`{"v":1}`))
	if err != nil || rev != 1 {
		t.Fatalf("首次 Set rev=%d err=%v", rev, err)
	}
	v, found, rev2, err := s.Get("a")
	if err != nil || !found || string(v) != `{"v":1}` || rev2 != 1 {
		t.Fatalf("Get 异常 v=%s found=%v rev=%d err=%v", v, found, rev2, err)
	}
	if _, err := s.Set("ab", json.RawMessage(`2`)); err != nil {
		t.Fatal(err)
	}
	entries, _, err := s.List("a")
	if err != nil || len(entries) != 2 {
		t.Fatalf("List 前缀应有 2 条，得到 %v err=%v", entries, err)
	}
	if _, err := s.Delete("a"); err != nil {
		t.Fatal(err)
	}
	if _, found, _, _ := s.Get("a"); found {
		t.Fatal("Delete 后不应存在")
	}
	// 落盘后重开应保留数据与 revision。
	s2 := openTestKV(t, hub, "dev.test.hello")
	if _, found, rev3, _ := s2.Get("ab"); !found || rev3 != 3 {
		t.Fatalf("重开后数据/revision 丢失 found=%v rev=%d", found, rev3)
	}
	if _, err := os.Stat(KVPath(hub, "dev.test.hello")); err != nil {
		t.Fatalf("kv.json 应位于插件私有目录: %v", err)
	}
	if !strings.Contains(KVPath(hub, "dev.test.hello"), filepath.Join(".assetry", "plugin-data", "dev.test.hello")) {
		t.Fatalf("KV 路径不符合随库迁移约定: %s", KVPath(hub, "dev.test.hello"))
	}
}

func TestKVTransactCASAndAtomicity(t *testing.T) {
	hub := t.TempDir()
	s := openTestKV(t, hub, "dev.test.hello")
	if _, err := s.Set("x", json.RawMessage(`1`)); err != nil {
		t.Fatal(err)
	}
	// CAS 成功。
	rev := int64(1)
	if _, err := s.Transact([]KVOp{{Op: "set", Key: "y", Value: json.RawMessage(`2`)}}, &rev); err != nil {
		t.Fatalf("CAS 事务应成功: %v", err)
	}
	// CAS 冲突：全批不落盘。
	stale := int64(1)
	_, err := s.Transact([]KVOp{
		{Op: "set", Key: "z", Value: json.RawMessage(`3`)},
		{Op: "delete", Key: "x"},
	}, &stale)
	if !errors.Is(err, ErrKVConflict) {
		t.Fatalf("过期 revision 应 conflict，得到 %v", err)
	}
	if _, found, _, _ := s.Get("z"); found {
		t.Fatal("冲突事务不应部分落盘（z 已写入）")
	}
	if _, found, _, _ := s.Get("x"); !found {
		t.Fatal("冲突事务不应部分落盘（x 被删）")
	}
	// 参数非法整批拒绝。
	if _, err := s.Transact([]KVOp{
		{Op: "set", Key: "ok", Value: json.RawMessage(`1`)},
		{Op: "set", Key: "", Value: json.RawMessage(`1`)},
	}, nil); err == nil {
		t.Fatal("含非法 key 的事务应整批拒绝")
	}
	if _, found, _, _ := s.Get("ok"); found {
		t.Fatal("非法事务不应部分落盘")
	}
}

func TestKVQuotas(t *testing.T) {
	hub := t.TempDir()
	s := openTestKV(t, hub, "dev.test.hello")
	// 单 value 超 64 KiB。
	big := json.RawMessage(`"` + strings.Repeat("a", 70*1024) + `"`)
	if _, err := s.Set("big", big); !errors.Is(err, ErrKVQuotaExceeded) {
		t.Fatalf("超大 value 应 quota_exceeded，得到 %v", err)
	}
	// key 超 128 B。
	if _, err := s.Set(strings.Repeat("k", 129), json.RawMessage(`1`)); err == nil {
		t.Fatal("超长 key 应拒绝")
	}
	// 总键数超 1000。
	for i := 0; i < 1000; i++ {
		if _, err := s.Set("k"+strings.Repeat("0", 4)+string(rune('a'+i%26))+itoa(i), json.RawMessage(`1`)); err != nil {
			t.Fatalf("填充第 %d 键失败: %v", i, err)
		}
	}
	if _, err := s.Set("overflow-key", json.RawMessage(`1`)); !errors.Is(err, ErrKVQuotaExceeded) {
		t.Fatalf("第 1001 键应 quota_exceeded，得到 %v", err)
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	out := ""
	for i > 0 {
		out = string(rune('0'+i%10)) + out
		i /= 10
	}
	return out
}

func TestKVTotalBytesQuota(t *testing.T) {
	hub := t.TempDir()
	s := openTestKV(t, hub, "dev.test.hello")
	chunk := json.RawMessage(`"` + strings.Repeat("b", 60*1024) + `"`)
	for i := 0; i < 18; i++ {
		_, err := s.Set("chunk"+itoa(i), chunk)
		if i < 17 && err != nil {
			t.Fatalf("第 %d 块应成功: %v", i, err)
		}
		if i == 17 && !errors.Is(err, ErrKVQuotaExceeded) {
			t.Fatalf("总量超 1 MiB 应 quota_exceeded，得到 %v", err)
		}
	}
}

func TestKVCorruptQuarantine(t *testing.T) {
	hub := t.TempDir()
	path := KVPath(hub, "dev.test.hello")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{坏掉的json"), 0o644); err != nil {
		t.Fatal(err)
	}
	var corruptFor string
	s, err := OpenKV("dev.test.hello", hub, func(id, backup string) { corruptFor = id + "@" + backup })
	if err != nil {
		t.Fatal(err)
	}
	if corruptFor == "" || !strings.HasPrefix(corruptFor, "dev.test.hello@") {
		t.Fatalf("损坏应回调通知，得到 %q", corruptFor)
	}
	backupPath := strings.TrimPrefix(corruptFor, "dev.test.hello@")
	if _, err := os.Stat(backupPath); err != nil {
		t.Fatalf("corrupt 备份应保留现场: %v", err)
	}
	if !strings.Contains(backupPath, ".corrupt-") {
		t.Fatalf("备份名应含 .corrupt-<unix>: %s", backupPath)
	}
	if _, found, _, _ := s.Get("anything"); found {
		t.Fatal("损坏后应返回空 KV")
	}
	// 空 KV 可继续写入。
	if _, err := s.Set("fresh", json.RawMessage(`1`)); err != nil {
		t.Fatalf("损坏恢复后应可写入: %v", err)
	}
}

func TestKVInvalidValue(t *testing.T) {
	s := openTestKV(t, t.TempDir(), "dev.test.hello")
	if _, err := s.Set("k", json.RawMessage(`{invalid`)); err == nil {
		t.Fatal("非法 JSON value 应拒绝")
	}
}
