package main

import (
	"os"
	"path/filepath"
	"testing"

	"assetry/internal/core/capture"
)

// cliFakeBackend 与 capture 包内假后端同构的最小实现：只记内存字典，零真实系统写入。
type cliFakeBackend struct {
	domain map[string]capture.KeySnapshot
}

func (f *cliFakeBackend) ReadDomain() (map[string]capture.KeySnapshot, error) {
	out := make(map[string]capture.KeySnapshot, len(f.domain))
	for k, v := range f.domain {
		out[k] = v
	}
	return out, nil
}

func (f *cliFakeBackend) WriteString(key, val string) error {
	f.domain[key] = capture.KeySnapshot{Present: true, Type: "string", Value: val}
	return nil
}

func (f *cliFakeBackend) WriteBool(key string, val bool) error {
	v := "false"
	if val {
		v = "true"
	}
	f.domain[key] = capture.KeySnapshot{Present: true, Type: "bool", Value: v}
	return nil
}

func (f *cliFakeBackend) DeleteKey(key string) error {
	delete(f.domain, key)
	return nil
}

func (f *cliFakeBackend) RefreshSystemCapture() error { return nil }

func TestRestoreScreencaptureCmdWithFakeBackend(t *testing.T) {
	ours := filepath.Join(t.TempDir(), "assetry-screenshots")
	desktop := capture.DefaultDesktopPath()
	backend := &cliFakeBackend{domain: map[string]capture.KeySnapshot{
		capture.KeyLocation: {Present: true, Type: "string", Value: ours},
	}}
	lockPath := filepath.Join(t.TempDir(), "screencapture-takeover.json")
	mgr, err := capture.NewManager(capture.ManagerOptions{
		Backend: backend, LockPath: lockPath, PID: os.Getpid(),
		PIDAlive: func(int) bool { return false }, OursPath: ours, AppVersion: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	// 用 Manager 正规接管后再急救还原，确保锁结构真实；接管时系统侧只有主位置。
	backend.domain = map[string]capture.KeySnapshot{
		capture.KeyLocation: {Present: true, Type: "string", Value: desktop},
	}
	if _, err := mgr.Takeover(false); err != nil {
		t.Fatalf("接管失败: %v", err)
	}
	res, err := runRestoreScreencaptureCmd(lockPath, backend)
	if err != nil {
		t.Fatalf("CLI 还原失败: %v", err)
	}
	if res.Outcome != capture.RestoreOutcomeRestored {
		t.Fatalf("应完成还原: %+v", res)
	}
	if got := backend.domain[capture.KeyLocation].Value; got != desktop {
		t.Fatalf("location 应还原桌面: %q", got)
	}
	if _, exists, _ := capture.LoadLockFile(lockPath); exists {
		t.Fatalf("还原后锁应清理")
	}
	res2, err := runRestoreScreencaptureCmd(lockPath, backend)
	if err != nil || res2.Outcome != capture.RestoreOutcomeNoTakeover {
		t.Fatalf("无锁重复急救应为 no_takeover: %+v err=%v", res2, err)
	}
}
