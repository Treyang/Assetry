package capture

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// fakePrefsBackend 是隔离测试后端：仅内存字典，零触碰宿主机真实系统偏好。
type fakePrefsBackend struct {
	domain     map[string]KeySnapshot
	writes     []string
	deletes    []string
	refreshes  int
	writeErr   error
	refreshErr error
}

func newFakeBackend(initial map[string]string) *fakePrefsBackend {
	f := &fakePrefsBackend{domain: map[string]KeySnapshot{}}
	for k, v := range initial {
		f.domain[k] = KeySnapshot{Present: true, Type: "string", Value: v}
	}
	return f
}

func (f *fakePrefsBackend) ReadDomain() (map[string]KeySnapshot, error) {
	out := make(map[string]KeySnapshot, len(f.domain))
	for k, v := range f.domain {
		out[k] = v
	}
	return out, nil
}

func (f *fakePrefsBackend) WriteString(key, val string) error {
	if f.writeErr != nil {
		return f.writeErr
	}
	f.writes = append(f.writes, key+"="+val)
	f.domain[key] = KeySnapshot{Present: true, Type: "string", Value: val}
	return nil
}

func (f *fakePrefsBackend) WriteBool(key string, val bool) error {
	if f.writeErr != nil {
		return f.writeErr
	}
	v := "false"
	if val {
		v = "true"
	}
	f.writes = append(f.writes, key+"="+v)
	f.domain[key] = KeySnapshot{Present: true, Type: "bool", Value: v}
	return nil
}

func (f *fakePrefsBackend) DeleteKey(key string) error {
	f.deletes = append(f.deletes, key)
	delete(f.domain, key)
	return nil
}

func (f *fakePrefsBackend) RefreshSystemCapture() error {
	f.refreshes++
	return f.refreshErr
}

func (f *fakePrefsBackend) value(key string) (string, bool) {
	snap, ok := f.domain[key]
	if !ok || !snap.Present {
		return "", false
	}
	return snap.Value, true
}

type fakeChecker struct{ running bool }

func (c fakeChecker) IsTendederoRunning() (bool, error) { return c.running, nil }

func newTestManager(t *testing.T, backend *fakePrefsBackend, checker ProcessChecker, pid int, alive func(int) bool, ours string) (*Manager, string) {
	t.Helper()
	lockPath := filepath.Join(t.TempDir(), "screencapture-takeover.json")
	mgr, err := NewManager(ManagerOptions{
		Backend: backend, Checker: checker, LockPath: lockPath, PID: pid,
		PIDAlive: alive, OursPath: ours, AppVersion: "test-1.0",
		Now: func() time.Time { return time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("NewManager 失败: %v", err)
	}
	return mgr, lockPath
}

func deadPIDs(_ int) bool  { return false }
func alivePIDs(_ int) bool { return true }

func TestTakeoverAndRestoreWithAbsentKeys(t *testing.T) {
	ours := filepath.Join(t.TempDir(), "screenshots")
	origDesktop := DefaultDesktopPath()
	backend := newFakeBackend(map[string]string{KeyLocation: origDesktop})
	mgr, lockPath := newTestManager(t, backend, fakeChecker{false}, 1001, deadPIDs, ours)

	res, err := mgr.Takeover(false)
	if err != nil {
		t.Fatalf("Takeover 失败: %v", err)
	}
	if res.Outcome != TakeoverOutcomeTookOver {
		t.Fatalf("接管结果应为 took_over，实际 %s（%+v）", res.Outcome, res)
	}
	for _, key := range ManagedKeys {
		if got, ok := backend.value(key); !ok || got != ours {
			t.Fatalf("接管后 %s 应为 ours 路径，实际 %q present=%v", key, got, ok)
		}
	}
	lock, exists, err := LoadLockFile(lockPath)
	if err != nil || !exists {
		t.Fatalf("锁文件应存在: exists=%v err=%v", exists, err)
	}
	if !lock.Original[KeyLocation].Present || lock.Original[KeyLocation].Value != origDesktop {
		t.Fatalf("锁内 location 原值应保留桌面路径: %+v", lock.Original[KeyLocation])
	}
	if lock.Original[KeyLocationScreenshot].Present {
		t.Fatalf("原本不存在的 location-screenshot 必须如实记为不存在: %+v", lock.Original[KeyLocationScreenshot])
	}

	restore, err := mgr.Restore()
	if err != nil {
		t.Fatalf("Restore 失败: %v", err)
	}
	if restore.Outcome != RestoreOutcomeRestored {
		t.Fatalf("还原结果应为 restored，实际 %+v", restore)
	}
	if got, _ := backend.value(KeyLocation); got != origDesktop {
		t.Fatalf("还原后 location 应回到原桌面路径，实际 %q", got)
	}
	if _, ok := backend.value(KeyLocationScreenshot); ok {
		t.Fatalf("原本不存在的键还原时必须删除，实际仍存在")
	}
	if !strings.Contains(strings.Join(backend.deletes, ","), KeyLocationScreenshot) {
		t.Fatalf("还原缺失键应走 DeleteKey，deletes=%v", backend.deletes)
	}
	if _, exists, _ := LoadLockFile(lockPath); exists {
		t.Fatalf("还原后锁文件应删除")
	}
}

func TestTakeoverDisablesAndRestoresShowThumbnail(t *testing.T) {
	ours := filepath.Join(t.TempDir(), "screenshots")

	// 场景 1：默认无 show-thumbnail 键 → 接管写 false（取消右下角 5 秒等待），退出时删键恢复默认。
	b1 := newFakeBackend(map[string]string{KeyLocation: DefaultDesktopPath()})
	m1, _ := newTestManager(t, b1, fakeChecker{false}, 1001, deadPIDs, ours)
	if _, err := m1.Takeover(false); err != nil {
		t.Fatalf("Takeover 失败: %v", err)
	}
	if v, ok := b1.value(KeyShowThumbnail); !ok || v != "false" {
		t.Fatalf("接管后 show-thumbnail 应为 false，实际 (%q, %v)", v, ok)
	}
	if _, err := m1.Restore(); err != nil {
		t.Fatalf("Restore 失败: %v", err)
	}
	if _, ok := b1.value(KeyShowThumbnail); ok {
		t.Fatalf("原本不存在的 show-thumbnail 退出时应删除恢复系统默认")
	}

	// 场景 2：用户原本显式设了 show-thumbnail = true → 接管写 false，退出还原回 true。
	b2 := newFakeBackend(map[string]string{KeyLocation: DefaultDesktopPath()})
	b2.domain[KeyShowThumbnail] = KeySnapshot{Present: true, Type: "bool", Value: "true"}
	m2, _ := newTestManager(t, b2, fakeChecker{false}, 1002, deadPIDs, ours)
	if _, err := m2.Takeover(false); err != nil {
		t.Fatalf("Takeover 失败: %v", err)
	}
	if v, _ := b2.value(KeyShowThumbnail); v != "false" {
		t.Fatalf("接管后应关闭 show-thumbnail，实际 %q", v)
	}
	if _, err := m2.Restore(); err != nil {
		t.Fatalf("Restore 失败: %v", err)
	}
	if v, ok := b2.value(KeyShowThumbnail); !ok || v != "true" {
		t.Fatalf("退出后应还原用户原设的 show-thumbnail=true，实际 (%q, %v)", v, ok)
	}

	// 场景 3：接管期间用户手动改回 show-thumbnail = true → 退出尊重用户不覆写。
	b3 := newFakeBackend(map[string]string{KeyLocation: DefaultDesktopPath()})
	m3, _ := newTestManager(t, b3, fakeChecker{false}, 1003, deadPIDs, ours)
	if _, err := m3.Takeover(false); err != nil {
		t.Fatalf("Takeover 失败: %v", err)
	}
	b3.domain[KeyShowThumbnail] = KeySnapshot{Present: true, Type: "bool", Value: "true"}
	if _, err := m3.Restore(); err != nil {
		t.Fatalf("Restore 失败: %v", err)
	}
	if v, ok := b3.value(KeyShowThumbnail); !ok || v != "true" {
		t.Fatalf("用户中途改回的 show-thumbnail=true 绝不能被覆写，实际 (%q, %v)", v, ok)
	}
}

func TestRestoreRespectsUserChangedValue(t *testing.T) {
	ours := filepath.Join(t.TempDir(), "screenshots")
	backend := newFakeBackend(map[string]string{KeyLocation: DefaultDesktopPath()})
	mgr, _ := newTestManager(t, backend, fakeChecker{false}, 1001, deadPIDs, ours)
	if _, err := mgr.Takeover(false); err != nil {
		t.Fatal(err)
	}
	// 用户中途把主位置改到自己的目录。
	userPath := filepath.Join(t.TempDir(), "mine")
	backend.domain[KeyLocation] = KeySnapshot{Present: true, Type: "string", Value: userPath}

	res, err := mgr.Restore()
	if err != nil {
		t.Fatalf("Restore 失败: %v", err)
	}
	if got, _ := backend.value(KeyLocation); got != userPath {
		t.Fatalf("用户中途改的值绝不能覆写，实际 %q 期望 %q", got, userPath)
	}
	if len(res.RestoredKeys) == 0 || len(res.SkippedKeys) == 0 {
		t.Fatalf("应为部分还原（其余键还原、主位置跳过）: %+v", res)
	}
	if res.Outcome != RestoreOutcomePartial {
		t.Fatalf("结果类型应为 partial，实际 %+v", res)
	}
}

func TestCrashRecoveryReusesLockOriginal(t *testing.T) {
	ours := filepath.Join(t.TempDir(), "screenshots")
	desktop := DefaultDesktopPath()
	backend := newFakeBackend(map[string]string{KeyLocation: desktop})
	lockPath := filepath.Join(t.TempDir(), "screencapture-takeover.json")
	mk := func(pid int) *Manager {
		mgr, err := NewManager(ManagerOptions{
			Backend: backend, Checker: fakeChecker{false}, LockPath: lockPath, PID: pid,
			PIDAlive: func(p int) bool { return p != 1001 }, OursPath: ours, AppVersion: "test",
		})
		if err != nil {
			t.Fatal(err)
		}
		return mgr
	}
	if _, err := mk(1001).Takeover(false); err != nil {
		t.Fatal(err)
	}
	// 模拟 kill -9 崩溃后新进程启动：旧 pid 已死，锁与 ours 路径仍在。
	res, err := mk(2002).Takeover(false)
	if err != nil {
		t.Fatalf("崩溃恢复接管失败: %v", err)
	}
	if res.Outcome != TakeoverOutcomeRecovered {
		t.Fatalf("应为 recovered，实际 %+v", res)
	}
	lock, exists, _ := LoadLockFile(lockPath)
	if !exists || lock.PID != 2002 {
		t.Fatalf("恢复后锁应刷新为新 pid: %+v exists=%v", lock, exists)
	}
	if got := lock.Original[KeyLocation].Value; got != desktop {
		t.Fatalf("崩溃自愈必须沿用锁内原始桌面路径（绝不把 ours 当原值），实际 %q", got)
	}
	// 恢复后退出应还原到桌面，而非停留在 ours。
	mgr2 := mk(2002)
	if _, err := mgr2.Restore(); err != nil {
		// 新 Manager 未 Takeover，靠锁文件还原。
		if _, err2 := RestoreFromLock(lockPath, backend); err2 != nil {
			t.Fatalf("还原失败: %v / %v", err, err2)
		}
	}
	if got, _ := backend.value(KeyLocation); got != desktop {
		t.Fatalf("崩溃恢复后退出应还原桌面，实际 %q", got)
	}
}

func TestCrashRecoveryRespectsManualChangeAfterCrash(t *testing.T) {
	ours := filepath.Join(t.TempDir(), "screenshots")
	backend := newFakeBackend(map[string]string{KeyLocation: DefaultDesktopPath()})
	lockPath := filepath.Join(t.TempDir(), "screencapture-takeover.json")
	mk := func(pid int) *Manager {
		mgr, err := NewManager(ManagerOptions{
			Backend: backend, Checker: fakeChecker{false}, LockPath: lockPath, PID: pid,
			PIDAlive: func(p int) bool { return p != 1001 }, OursPath: ours, AppVersion: "test",
		})
		if err != nil {
			t.Fatal(err)
		}
		return mgr
	}
	if _, err := mk(1001).Takeover(false); err != nil {
		t.Fatal(err)
	}
	userPath := filepath.Join(t.TempDir(), "user-after-crash")
	backend.domain[KeyLocation] = KeySnapshot{Present: true, Type: "string", Value: userPath}

	res, err := mk(2002).Takeover(false)
	if err != nil {
		t.Fatalf("崩溃后手改分支接管调用失败: %v", err)
	}
	if res.Outcome != TakeoverOutcomeExternalRespected {
		t.Fatalf("应尊重用户新设置，实际 %+v", res)
	}
	if got, _ := backend.value(KeyLocation); got != userPath {
		t.Fatalf("用户新路径必须保留，实际 %q", got)
	}
	if _, exists, _ := LoadLockFile(lockPath); exists {
		t.Fatalf("尊重手改分支应清锁")
	}
}

func TestSamePIDLockReactivates(t *testing.T) {
	ours := filepath.Join(t.TempDir(), "screenshots")
	desktop := DefaultDesktopPath()
	backend := newFakeBackend(map[string]string{KeyLocation: desktop})
	mgr, lockPath := newTestManager(t, backend, fakeChecker{false}, 4242, alivePIDs, ours)
	if _, err := mgr.Takeover(false); err != nil {
		t.Fatal(err)
	}
	res, err := mgr.Takeover(false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != TakeoverOutcomeAlreadyActive {
		t.Fatalf("同 pid 重入应为 already_active，实际 %+v", res)
	}
	lock, _, _ := LoadLockFile(lockPath)
	if lock.Original[KeyLocation].Value != desktop {
		t.Fatalf("同 pid 重入绝不能把 ours 快照成原值: %+v", lock.Original)
	}
}

func TestOwnedByOtherAlivePID(t *testing.T) {
	ours := filepath.Join(t.TempDir(), "screenshots")
	backend := newFakeBackend(map[string]string{KeyLocation: DefaultDesktopPath()})
	// 先以 3003 号进程的锁存在（直接构造另一管理器落锁）。
	other, lockPath := newTestManager(t, backend, fakeChecker{false}, 3003, alivePIDs, ours)
	if _, err := other.Takeover(false); err != nil {
		t.Fatal(err)
	}
	mgr, err := NewManager(ManagerOptions{
		Backend: backend, Checker: fakeChecker{false}, LockPath: lockPath, PID: 2002,
		PIDAlive: alivePIDs, OursPath: ours, AppVersion: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := mgr.Takeover(false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != TakeoverOutcomeOwnedByOther {
		t.Fatalf("另一存活进程占锁应拒绝重复接管，实际 %+v", res)
	}
}

func TestTendederoRunningRejectsTakeover(t *testing.T) {
	ours := filepath.Join(t.TempDir(), "screenshots")
	backend := newFakeBackend(map[string]string{KeyLocation: DefaultDesktopPath()})
	mgr, lockPath := newTestManager(t, backend, fakeChecker{true}, 1001, deadPIDs, ours)
	res, err := mgr.Takeover(false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != TakeoverOutcomeConflictTendedero {
		t.Fatalf("Tendedero 运行中应拒绝接管，实际 %+v", res)
	}
	if got, _ := backend.value(KeyLocation); got != DefaultDesktopPath() {
		t.Fatalf("冲突时绝不能改写系统值，实际 %q", got)
	}
	if _, exists, _ := LoadLockFile(lockPath); exists {
		t.Fatalf("冲突拒绝时不应落锁")
	}
}

func TestCustomLocationConfirmFlow(t *testing.T) {
	ours := filepath.Join(t.TempDir(), "screenshots")
	custom := filepath.Join(t.TempDir(), "custom-shots")
	backend := newFakeBackend(map[string]string{KeyLocation: custom, KeyLocationScreenshot: custom})
	mgr, _ := newTestManager(t, backend, fakeChecker{false}, 1001, deadPIDs, ours)

	conflict, err := mgr.DetectConflict()
	if err != nil {
		t.Fatal(err)
	}
	if conflict.Kind != ConflictCustomLocation || conflict.CurrentPath != custom {
		t.Fatalf("应检出自定义位置冲突: %+v", conflict)
	}
	res, err := mgr.Takeover(false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != TakeoverOutcomeConflictCustom {
		t.Fatalf("未确认时应拒绝接管自定义位置，实际 %+v", res)
	}
	if got, _ := backend.value(KeyLocation); got != custom {
		t.Fatalf("未确认前不应改写自定义路径，实际 %q", got)
	}
	res, err = mgr.Takeover(true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != TakeoverOutcomeTookOver {
		t.Fatalf("确认后应接管成功，实际 %+v", res)
	}
	if _, err := mgr.Restore(); err != nil {
		t.Fatal(err)
	}
	if got, _ := backend.value(KeyLocation); got != custom {
		t.Fatalf("退出时必须原样还原自定义路径，实际 %q", got)
	}
}

func TestDesktopDefaultNoConflict(t *testing.T) {
	ours := filepath.Join(t.TempDir(), "screenshots")
	for name, initial := range map[string]map[string]string{
		"absent":  {},
		"desktop": {KeyLocation: DefaultDesktopPath()},
		"tilde":   {KeyLocation: "~/Desktop"},
	} {
		backend := newFakeBackend(initial)
		mgr, _ := newTestManager(t, backend, fakeChecker{false}, 1001, deadPIDs, ours)
		conflict, err := mgr.DetectConflict()
		if err != nil {
			t.Fatalf("%s 探测失败: %v", name, err)
		}
		if conflict.Kind != ConflictNone {
			t.Fatalf("%s 不应判为自定义冲突: %+v", name, conflict)
		}
	}
}

func TestCheckExternalOverride(t *testing.T) {
	ours := filepath.Join(t.TempDir(), "screenshots")
	backend := newFakeBackend(map[string]string{KeyLocation: DefaultDesktopPath()})
	mgr, lockPath := newTestManager(t, backend, fakeChecker{false}, 1001, deadPIDs, ours)
	if _, err := mgr.Takeover(false); err != nil {
		t.Fatal(err)
	}
	overridden, _, err := mgr.CheckExternalOverride()
	if err != nil || overridden {
		t.Fatalf("正常接管中不应误报外部篡改: overridden=%v err=%v", overridden, err)
	}
	userPath := filepath.Join(t.TempDir(), "elsewhere")
	backend.domain[KeyLocation] = KeySnapshot{Present: true, Type: "string", Value: userPath}
	overridden, msg, err := mgr.CheckExternalOverride()
	if err != nil || !overridden || msg == "" {
		t.Fatalf("外部改动应检出并给出提醒: overridden=%v msg=%q err=%v", overridden, msg, err)
	}
	if _, exists, _ := LoadLockFile(lockPath); exists {
		t.Fatalf("外部篡改后应清锁放弃接管")
	}
	if got, _ := backend.value(KeyLocation); got != userPath {
		t.Fatalf("外部篡改分支绝不能覆写用户新路径，实际 %q", got)
	}
}

func TestRestoreFromLockWithoutManager(t *testing.T) {
	ours := filepath.Join(t.TempDir(), "screenshots")
	desktop := DefaultDesktopPath()
	backend := newFakeBackend(map[string]string{KeyLocation: desktop})
	mgr, lockPath := newTestManager(t, backend, fakeChecker{false}, 1001, deadPIDs, ours)
	if _, err := mgr.Takeover(false); err != nil {
		t.Fatal(err)
	}
	res, err := RestoreFromLock(lockPath, backend)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != RestoreOutcomeRestored {
		t.Fatalf("急救还原应完成: %+v", res)
	}
	res2, err := RestoreFromLock(lockPath, backend)
	if err != nil {
		t.Fatal(err)
	}
	if res2.Outcome != RestoreOutcomeNoTakeover {
		t.Fatalf("无锁时应为 no_takeover: %+v", res2)
	}
}

func TestParsePlistDict(t *testing.T) {
	sample := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>location</key><string>/Users/test/Desktop</string>
<key>show-thumbnail</key><integer>0</integer>
<key>location-screenshot</key><string>/tmp/shots</string>
</dict></plist>`)
	domain, err := ParsePlistDict(sample)
	if err != nil {
		t.Fatal(err)
	}
	if domain[KeyLocation].Value != "/Users/test/Desktop" || domain[KeyLocation].Type != "string" {
		t.Fatalf("location 解析错误: %+v", domain[KeyLocation])
	}
	if domain["show-thumbnail"].Value != "0" || domain["show-thumbnail"].Type != "integer" {
		t.Fatalf("integer 解析错误: %+v", domain["show-thumbnail"])
	}
	if domain[KeyLocationScreenshot].Value != "/tmp/shots" {
		t.Fatalf("location-screenshot 解析错误: %+v", domain[KeyLocationScreenshot])
	}
}

// ---- 尾字节完整性 ----

func writeTemp(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func isoBox(boxType string, payloadLen int, large bool) []byte {
	if large {
		out := make([]byte, 16)
		binary.BigEndian.PutUint32(out[0:4], 1)
		copy(out[4:8], boxType)
		binary.BigEndian.PutUint64(out[8:16], uint64(16+payloadLen))
		return append(out, make([]byte, payloadLen)...)
	}
	out := make([]byte, 8)
	binary.BigEndian.PutUint32(out[0:4], uint32(8+payloadLen))
	copy(out[4:8], boxType)
	return append(out, make([]byte, payloadLen)...)
}

func TestVerifyFileCompleteSixFormats(t *testing.T) {
	pngOK := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n'}, pngIENDTrailer...)
	webpPayload := "WEBP" + "VP8 "
	webpHead := make([]byte, 12)
	copy(webpHead[0:4], "RIFF")
	copy(webpHead[8:12], "WEBP")
	binary.LittleEndian.PutUint32(webpHead[4:8], uint32(4+len(webpPayload)-4+4)) // RIFF size = file-8
	// 构造：RIFF(4)+size(4)+WEBP(4)+4 字节负载块头已含在 payload 中，声明长度须等于总字节-8。
	webpFile := append([]byte{}, webpHead...)
	webpFile = append(webpFile, []byte("VP8L")...)
	binary.LittleEndian.PutUint32(webpFile[4:8], uint32(len(webpFile)-8))

	heicOK := append(isoBox("ftyp", 8, false), isoBox("meta", 4, false)...)
	movOK := append(isoBox("ftyp", 8, false), isoBox("moov", 8, true)...)
	movNoMoov := isoBox("ftyp", 8, false)

	cases := []struct {
		name string
		file string
		data []byte
		want bool
	}{
		{"png ok", "a.png", pngOK, true},
		{"png truncated", "b.png", pngOK[:len(pngOK)-5], false},
		{"jpeg ok", "a.jpg", []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x01, 0xFF, 0xD9}, true},
		{"jpeg truncated", "b.jpg", []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x01}, false},
		{"gif ok", "a.gif", []byte{'G', 'I', 'F', '8', '9', 'a', 0x01, 0x3B}, true},
		{"gif truncated", "b.gif", []byte{'G', 'I', 'F', '8', '9', 'a', 0x01}, false},
		{"webp ok", "a.webp", webpFile, true},
		{"webp bad len", "b.webp", append(append([]byte{}, webpFile...), 0x00), false},
		{"heic ok", "a.heic", heicOK, true},
		{"heic truncated", "b.heic", heicOK[:len(heicOK)-2], false},
		{"mov ok largesize", "a.mov", movOK, true},
		{"mov no moov", "b.mov", movNoMoov, false},
		{"mp4 no moov", "b.mp4", movNoMoov, false},
		{"empty", "a.txt", []byte{}, false},
		{"other nonempty", "a.txt", []byte("hello"), true},
	}
	for _, tc := range cases {
		path := writeTemp(t, tc.file, tc.data)
		got, format, err := VerifyFileComplete(path)
		if err != nil {
			t.Fatalf("%s 校验报错: %v", tc.name, err)
		}
		if got != tc.want {
			t.Errorf("%s: complete=%v 期望 %v (format=%s)", tc.name, got, tc.want, format)
		}
	}
}

func TestWaitFileStableCompletesWhenTailArrives(t *testing.T) {
	oldDeadline, oldBackoffs := waitStableDeadline, waitStableBackoffs
	waitStableDeadline = 3 * time.Second
	waitStableBackoffs = []time.Duration{20 * time.Millisecond, 40 * time.Millisecond, 80 * time.Millisecond}
	t.Cleanup(func() { waitStableDeadline, waitStableBackoffs = oldDeadline, oldBackoffs })

	pngOK := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n'}, pngIENDTrailer...)
	path := writeTemp(t, "growing.png", pngOK[:8])
	go func() {
		time.Sleep(60 * time.Millisecond)
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return
		}
		defer f.Close()
		_, _ = f.Write(pngIENDTrailer)
	}()
	complete, format, err := WaitFileStable(context.Background(), path, 10*time.Millisecond)
	if err != nil {
		t.Fatalf("WaitFileStable 失败: %v", err)
	}
	if !complete || format != "png" {
		t.Fatalf("尾巴到达后应判定完整: complete=%v format=%s", complete, format)
	}
}

func TestWaitFileStableTimesOutIncomplete(t *testing.T) {
	oldDeadline, oldBackoffs := waitStableDeadline, waitStableBackoffs
	waitStableDeadline = 150 * time.Millisecond
	waitStableBackoffs = []time.Duration{20 * time.Millisecond, 40 * time.Millisecond}
	t.Cleanup(func() { waitStableDeadline, waitStableBackoffs = oldDeadline, oldBackoffs })

	path := writeTemp(t, "truncated.png", []byte{0x89, 'P', 'N', 'G', 9, 9, 9})
	complete, format, err := WaitFileStable(context.Background(), path, 10*time.Millisecond)
	if err != nil {
		t.Fatalf("超时应返回未完整标志而非错误: %v", err)
	}
	if complete || format != "png" {
		t.Fatalf("残缺文件超时应为未完整: complete=%v format=%s", complete, format)
	}
}

func TestWaitFileStableMissingFileErrors(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope.png")
	if _, _, err := WaitFileStable(context.Background(), missing, time.Millisecond); err == nil {
		t.Fatalf("不存在文件应返回错误，不静默")
	}
}

func TestShouldSkipPasteboard(t *testing.T) {
	cases := []struct {
		name       string
		types      []string
		secure     bool
		wantSkip   bool
		wantReason string
	}{
		{"concealed", []string{"public.utf8-plain-text", PasteboardConcealedType}, false, true, SkipReasonConcealed},
		{"transient", []string{PasteboardTransientType}, false, true, SkipReasonTransient},
		{"auto generated", []string{PasteboardAutoGeneratedType, "public.png"}, false, true, SkipReasonAutoGenerated},
		{"secure input", []string{"public.utf8-plain-text"}, true, true, SkipReasonSecureInput},
		{"normal text", []string{"public.utf8-plain-text"}, false, false, ""},
		{"normal image", []string{"public.png", "NSFilenamesPboardType"}, false, false, ""},
		{"empty", nil, false, false, ""},
	}
	for _, tc := range cases {
		skip, reason := ShouldSkipPasteboard(tc.types, tc.secure)
		if skip != tc.wantSkip || reason != tc.wantReason {
			t.Errorf("%s: skip=%v reason=%q 期望 %v/%q", tc.name, skip, reason, tc.wantSkip, tc.wantReason)
		}
		if tc.wantSkip && PrivacySkipMessage(reason) == "" {
			t.Errorf("%s: 跳过时应给出友好提示文案", tc.name)
		}
	}
	// 原因集合稳定（排序后比对便于升级时显式改动）。
	reasons := []string{SkipReasonSecureInput, SkipReasonConcealed, SkipReasonTransient, SkipReasonAutoGenerated}
	sort.Strings(reasons)
	if strings.Join(reasons, ",") != "auto_generated_type,concealed_type,secure_input,transient_type" {
		t.Fatalf("跳过原因集合变化: %v", reasons)
	}
}

// ---- P1-1 先落锁后写偏好 & P2-6 持锁还原守卫回归 ----

func TestTakeoverSavesLockBeforeWritingPrefs(t *testing.T) {
	ours := filepath.Join(t.TempDir(), "screenshots")
	desktop := DefaultDesktopPath()
	backend := newFakeBackend(map[string]string{KeyLocation: desktop})
	backend.writeErr = errors.New("写偏好注入失败")
	mgr, lockPath := newTestManager(t, backend, fakeChecker{false}, 1001, deadPIDs, ours)

	if _, err := mgr.Takeover(false); err == nil {
		t.Fatal("写偏好失败时 Takeover 应返回错误")
	}
	lock, exists, err := LoadLockFile(lockPath)
	if err != nil || !exists {
		t.Fatalf("写偏好失败时锁必须已落盘保留原始设置: exists=%v err=%v", exists, err)
	}
	if lock.Original[KeyLocation].Value != desktop {
		t.Fatalf("锁内原始位置应为桌面路径: %+v", lock.Original[KeyLocation])
	}
	if lock.OursPath != ours {
		t.Fatalf("锁内目标应为 ours: %q", lock.OursPath)
	}
	if got, _ := backend.value(KeyLocation); got != desktop {
		t.Fatalf("注入写失败时系统值不应被改动，实际 %q", got)
	}
}

func TestTakeoverRefreshFailureKeepsLock(t *testing.T) {
	ours := filepath.Join(t.TempDir(), "screenshots")
	desktop := DefaultDesktopPath()
	backend := newFakeBackend(map[string]string{KeyLocation: desktop})
	backend.refreshErr = errors.New("刷新注入失败")
	mgr, lockPath := newTestManager(t, backend, fakeChecker{false}, 1001, deadPIDs, ours)

	if _, err := mgr.Takeover(false); err == nil {
		t.Fatal("刷新失败时 Takeover 应返回错误")
	}
	lock, exists, _ := LoadLockFile(lockPath)
	if !exists {
		t.Fatal("刷新失败时锁必须保留（原始设置不丢）")
	}
	if lock.Original[KeyLocation].Value != desktop {
		t.Fatalf("锁内原始位置应为桌面路径: %+v", lock.Original[KeyLocation])
	}
}

func TestRetargetSavesLockBeforeWritingPrefs(t *testing.T) {
	ours := filepath.Join(t.TempDir(), "screenshots")
	newOurs := filepath.Join(t.TempDir(), "screenshots-new")
	desktop := DefaultDesktopPath()
	backend := newFakeBackend(map[string]string{KeyLocation: desktop})
	mgr, lockPath := newTestManager(t, backend, fakeChecker{false}, 1001, deadPIDs, ours)
	if _, err := mgr.Takeover(false); err != nil {
		t.Fatal(err)
	}
	backend.writeErr = errors.New("Retarget 写偏好注入失败")
	if err := mgr.Retarget(newOurs); err == nil {
		t.Fatal("Retarget 写偏好失败应返回错误")
	}
	lock, exists, _ := LoadLockFile(lockPath)
	if !exists {
		t.Fatal("Retarget 失败时锁必须保留")
	}
	if lock.OursPath != newOurs {
		t.Fatalf("Retarget 应先把新目标落锁，实际锁内 %q", lock.OursPath)
	}
	if lock.Original[KeyLocation].Value != desktop {
		t.Fatalf("Retarget 失败绝不能改动 original: %+v", lock.Original[KeyLocation])
	}
	backend.writeErr = nil
	if err := mgr.Retarget(newOurs); err != nil {
		t.Fatalf("清除注入后 Retarget 应成功: %v", err)
	}
	if got, _ := backend.value(KeyLocation); got != newOurs {
		t.Fatalf("Retarget 成功后系统值应为新目标，实际 %q", got)
	}
	if _, err := mgr.Restore(); err != nil {
		t.Fatal(err)
	}
	if got, _ := backend.value(KeyLocation); got != desktop {
		t.Fatalf("还原应回到桌面，实际 %q", got)
	}
}

func TestFreshSnapshotNeverRecordsOursAsOriginal(t *testing.T) {
	ours := filepath.Join(t.TempDir(), "screenshots")
	backend := newFakeBackend(map[string]string{KeyLocation: ours})
	mgr, lockPath := newTestManager(t, backend, fakeChecker{false}, 1001, deadPIDs, ours)
	if _, err := mgr.Takeover(false); err != nil {
		t.Fatalf("无锁且值已等于 ours 时应可接管（残留值不作冲突）: %v", err)
	}
	lock, exists, _ := LoadLockFile(lockPath)
	if !exists {
		t.Fatal("接管后锁应存在")
	}
	if lock.Original[KeyLocation].Present {
		t.Fatalf("绝不把本方目录记成 original: %+v", lock.Original[KeyLocation])
	}
}

func TestRestoreRefusedWhileOtherProcessHoldsLock(t *testing.T) {
	ours := filepath.Join(t.TempDir(), "screenshots")
	desktop := DefaultDesktopPath()
	backend := newFakeBackend(map[string]string{KeyLocation: desktop})
	lockPath := filepath.Join(t.TempDir(), "screencapture-takeover.json")
	holder, err := NewManager(ManagerOptions{
		Backend: backend, Checker: fakeChecker{false}, LockPath: lockPath, PID: 3003,
		PIDAlive: alivePIDs, OursPath: ours, AppVersion: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := holder.Takeover(false); err != nil {
		t.Fatal(err)
	}
	other, err := NewManager(ManagerOptions{
		Backend: backend, Checker: fakeChecker{false}, LockPath: lockPath, PID: 2002,
		PIDAlive: alivePIDs, OursPath: ours, AppVersion: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Restore(); err == nil {
		t.Fatal("另一存活进程持锁时本进程退出绝不能还原其设置")
	}
	if _, exists, _ := LoadLockFile(lockPath); !exists {
		t.Fatal("被拒还原后锁必须保留")
	}
	if got, _ := backend.value(KeyLocation); got != ours {
		t.Fatalf("被拒还原不应改动系统值，实际 %q", got)
	}
	// CLI 急救显式强制路径可还原。
	if _, err := other.RestoreForced(); err != nil {
		t.Fatalf("强制还原应成功: %v", err)
	}
	if got, _ := backend.value(KeyLocation); got != desktop {
		t.Fatalf("强制还原后应回到桌面，实际 %q", got)
	}
}

func TestParsePlistDictOnlyTopLevel(t *testing.T) {
	sample := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>location</key><string>/Users/test/Desktop</string>
<key>nested</key><dict><key>location</key><string>/evil/nested</string><key>inner</key><string>deep</string></dict>
<key>arr</key><array><dict><key>location</key><string>/evil/array</string></dict></array>
<key>show-thumbnail</key><integer>0</integer>
<key>flag</key><true/>
</dict></plist>`)
	domain, err := ParsePlistDict(sample)
	if err != nil {
		t.Fatal(err)
	}
	if domain[KeyLocation].Value != "/Users/test/Desktop" {
		t.Fatalf("顶层 location 绝不能被嵌套同名键覆盖: %+v", domain[KeyLocation])
	}
	if domain["nested"].Type != "dict" || !domain["nested"].Present {
		t.Fatalf("嵌套 dict 值只应记类型: %+v", domain["nested"])
	}
	if domain["arr"].Type != "array" || !domain["arr"].Present {
		t.Fatalf("嵌套 array 值只应记类型: %+v", domain["arr"])
	}
	if _, ok := domain["inner"]; ok {
		t.Fatalf("嵌套内部键绝不能冒充顶层键: %+v", domain["inner"])
	}
	if domain["show-thumbnail"].Value != "0" || domain["flag"].Value != "true" {
		t.Fatalf("顶层标量应在嵌套跳过后继续解析: %+v / %+v", domain["show-thumbnail"], domain["flag"])
	}
}
