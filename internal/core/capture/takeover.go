package capture

import (
	"assetry/internal/core/appconfig"
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	ConflictNone                     = "none"
	ConflictTendederoRunning         = "tendedero_running"
	ConflictCustomLocation           = "custom_location"
	TakeoverOutcomeTookOver          = "took_over"
	TakeoverOutcomeRecovered         = "recovered"
	TakeoverOutcomeAlreadyActive     = "already_active"
	TakeoverOutcomeConflictTendedero = "conflict_tendedero_running"
	TakeoverOutcomeConflictCustom    = "conflict_custom_location"
	TakeoverOutcomeExternalRespected = "external_override_respected"
	TakeoverOutcomeOwnedByOther      = "owned_by_other"
	RestoreOutcomeRestored           = "restored"
	RestoreOutcomePartial            = "partial"
	RestoreOutcomeSkippedUserChanged = "skipped_user_changed"
	RestoreOutcomeNoTakeover         = "no_takeover"
)

type Conflict struct {
	Kind        string `json:"kind"`
	CurrentPath string `json:"currentPath,omitempty"`
	Message     string `json:"message,omitempty"`
}
type TakeoverResult struct {
	Outcome          string   `json:"outcome"`
	Conflict         Conflict `json:"conflict"`
	Message          string   `json:"message"`
	OursPath         string   `json:"oursPath"`
	OriginalLocation string   `json:"originalLocation,omitempty"`
}
type RestoreResult struct {
	Outcome      string   `json:"outcome"`
	RestoredKeys []string `json:"restoredKeys"`
	SkippedKeys  []string `json:"skippedKeys"`
	Message      string   `json:"message"`
}
type Status struct {
	Active           bool   `json:"active"`
	OursPath         string `json:"oursPath"`
	HasLock          bool   `json:"hasLock"`
	LockPID          int    `json:"lockPid,omitempty"`
	OriginalLocation string `json:"originalLocation,omitempty"`
}
type LockFile struct {
	PID        int                    `json:"pid"`
	StartedAt  string                 `json:"started_at"`
	AppVersion string                 `json:"app_version"`
	Exe        string                 `json:"exe,omitempty"`
	OursPath   string                 `json:"ours_path"`
	Original   map[string]KeySnapshot `json:"original"`
}
type ProcessChecker interface{ IsTendederoRunning() (bool, error) }
type OSProcessChecker struct{}

func (OSProcessChecker) IsTendederoRunning() (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/pgrep", "-x", "Tendedero").Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
			return false, nil
		}
		return false, fmt.Errorf("探测 Tendedero 运行状态失败: %w", err)
	}
	self := os.Getpid()
	for _, f := range strings.Fields(string(out)) {
		if pid, err := strconv.Atoi(f); err == nil && pid != self && pid > 0 {
			return true, nil
		}
	}
	return false, nil
}
func OSPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
func DefaultLockPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("读取用户配置目录失败: %w", err)
	}
	return filepath.Join(dir, "assetry", "screencapture-takeover.json"), nil
}
func LoadLockFile(path string) (LockFile, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return LockFile{}, false, nil
		}
		return LockFile{}, false, fmt.Errorf("读取截屏接管锁失败: %w", err)
	}
	var lock LockFile
	if err := json.Unmarshal(data, &lock); err != nil {
		return LockFile{}, false, fmt.Errorf("截屏接管锁文件损坏（已保留原文件供排查）: %w", err)
	}
	if lock.Original == nil {
		lock.Original = map[string]KeySnapshot{}
	}
	return lock, true, nil
}

type ManagerOptions struct {
	Backend                             PrefsBackend
	Checker                             ProcessChecker
	LockPath, Exe, OursPath, AppVersion string
	PID                                 int
	PIDAlive                            func(int) bool
	Now                                 func() time.Time
}
type Manager struct {
	mu                               sync.Mutex
	backend                          PrefsBackend
	checker                          ProcessChecker
	lockPath, exe, oursPath, version string
	pid                              int
	pidAlive                         func(int) bool
	nowFn                            func() time.Time
	active                           bool
	original                         map[string]KeySnapshot
}

func NewManager(opts ManagerOptions) (*Manager, error) {
	if opts.Backend == nil {
		return nil, fmt.Errorf("截屏接管缺少偏好后端")
	}
	if strings.TrimSpace(opts.LockPath) == "" {
		return nil, fmt.Errorf("截屏接管锁路径为空")
	}
	exe := strings.TrimSpace(opts.Exe)
	if exe == "" {
		exe, _ = os.Executable()
	}
	pid := opts.PID
	if pid <= 0 {
		pid = os.Getpid()
	}
	pidAlive := opts.PIDAlive
	if pidAlive == nil {
		pidAlive = OSPIDAlive
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Manager{backend: opts.Backend, checker: opts.Checker, lockPath: opts.LockPath, pid: pid, pidAlive: pidAlive, exe: exe, oursPath: strings.TrimSpace(opts.OursPath), version: strings.TrimSpace(opts.AppVersion), nowFn: nowFn}, nil
}
func NewProductionManager(oursPath, appVersion string) (*Manager, error) {
	lockPath, err := DefaultLockPath()
	if err != nil {
		return nil, err
	}
	return NewManager(ManagerOptions{Backend: NewMacDefaultsBackend(), Checker: OSProcessChecker{}, LockPath: lockPath, PID: os.Getpid(), PIDAlive: OSPIDAlive, OursPath: oursPath, AppVersion: appVersion})
}
func (m *Manager) OursPath() string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.oursPath
}
func (m *Manager) IsActive() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.active
}
func (m *Manager) Status() (Status, error) {
	if m == nil {
		return Status{}, fmt.Errorf("截屏接管管理器为空")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := Status{Active: m.active, OursPath: m.oursPath}
	lock, exists, err := LoadLockFile(m.lockPath)
	if err != nil {
		return st, err
	}
	if st.HasLock = exists; exists {
		st.LockPID, st.OursPath = lock.PID, cmp.Or(st.OursPath, lock.OursPath)
		st.OriginalLocation = originalLocationOf(lock.Original)
	}
	if m.active {
		st.OriginalLocation = cmp.Or(originalLocationOf(m.original), st.OriginalLocation)
	}
	return st, nil
}
func (m *Manager) DetectConflict() (Conflict, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.detectConflictLocked()
}
func (m *Manager) detectConflictLocked() (Conflict, error) {
	if m.checker != nil {
		running, err := m.checker.IsTendederoRunning()
		if err != nil {
			return Conflict{}, fmt.Errorf("探测 Tendedero 运行状态失败: %w", err)
		}
		if running {
			return Conflict{Kind: ConflictTendederoRunning, Message: "Tendedero 正在运行，截图接管暂停。退出后点「立即接棒」即可接管。"}, nil
		}
	}
	domain, err := m.backend.ReadDomain()
	if err != nil {
		return Conflict{}, err
	}
	desktop := DefaultDesktopPath()
	for _, key := range []string{KeyLocation, KeyLocationScreenshot} {
		snap, ok := domain[key]
		if cur := NormalizeLocationPath(snap.Value); !ok || !snap.Present || cur == "" || (m.oursPath != "" && EqualLocationPath(cur, m.oursPath)) || EqualLocationPath(cur, desktop) {
			continue
		}
		return Conflict{Kind: ConflictCustomLocation, CurrentPath: snap.Value, Message: fmt.Sprintf("当前系统截图保存到「%s」，不是默认桌面位置。确认接管后，退出 assetry 时会把这里原样还原；中途手动改过的新路径也会被尊重、不覆写。", snap.Value)}, nil
	}
	return Conflict{Kind: ConflictNone}, nil
}

// commitTakeoverLocked 顺序铁律：先落锁再写偏好并刷新，保证失败时不丢原设置。
func (m *Manager) commitTakeoverLocked(startedAt string, activate bool) error {
	if err := m.saveLockLocked(startedAt); err != nil {
		return err
	}
	if err := m.writeOursLocked(); err != nil {
		return err
	}
	if err := m.backend.RefreshSystemCapture(); err != nil {
		return fmt.Errorf("刷新系统截屏偏好失败（接管值已写入，可稍后重试刷新）: %w", err)
	}
	if activate {
		m.active = true
	}
	return nil
}
func (m *Manager) Takeover(confirmCustom bool) (TakeoverResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if strings.TrimSpace(m.oursPath) == "" {
		return TakeoverResult{}, fmt.Errorf("截屏接管目标路径为空，无法接管")
	}
	ours := NormalizeLocationPath(m.oursPath)
	m.oursPath = ours
	lock, exists, err := LoadLockFile(m.lockPath)
	if err != nil {
		return TakeoverResult{}, err
	}
	if exists {
		if lock.PID == m.pid {
			m.original = snapshotFresh(lock.Original, ours)
			if err := m.commitTakeoverLocked(lock.StartedAt, true); err != nil {
				return TakeoverResult{}, err
			}
			return TakeoverResult{Outcome: TakeoverOutcomeAlreadyActive, OursPath: ours, Message: "截屏接管已在进行中，目标路径已确认。", OriginalLocation: originalLocationOf(m.original)}, nil
		}
		if m.lockHeldByAliveOtherLocked(lock) {
			return TakeoverResult{Outcome: TakeoverOutcomeOwnedByOther, OursPath: ours, Message: fmt.Sprintf("另一 assetry 进程（%d）正在接管系统截图，本次未重复接管。", lock.PID)}, nil
		}
		domain, derr := m.backend.ReadDomain()
		if derr != nil {
			return TakeoverResult{}, derr
		}
		if cur, ok := domain[KeyLocation]; ok && cur.Present && NormalizeLocationPath(cur.Value) != "" && !EqualLocationPath(cur.Value, lock.OursPath) {
			if err := m.removeLockLocked(); err != nil {
				return TakeoverResult{}, err
			}
			m.active, m.original = false, nil
			return TakeoverResult{Outcome: TakeoverOutcomeExternalRespected, OursPath: ours, Message: fmt.Sprintf("assetry 上次异常退出后，系统截图位置已被改到「%s」。已尊重该新设置并清理接管记录，未强行覆盖；下次启动可重新接管。", cur.Value)}, nil
		}
		m.original = snapshotFresh(lock.Original, ours)
		if err := m.commitTakeoverLocked(lock.StartedAt, true); err != nil {
			return TakeoverResult{}, err
		}
		return TakeoverResult{Outcome: TakeoverOutcomeRecovered, OursPath: ours, Message: "已恢复上次异常退出前的截屏接管，原始截图位置保持不变，退出时将原样还原。", OriginalLocation: originalLocationOf(m.original)}, nil
	}
	conflict, err := m.detectConflictLocked()
	if err != nil {
		return TakeoverResult{}, err
	}
	if conflict.Kind == ConflictTendederoRunning {
		return TakeoverResult{Outcome: TakeoverOutcomeConflictTendedero, Conflict: conflict, Message: conflict.Message, OursPath: ours}, nil
	}
	if conflict.Kind == ConflictCustomLocation && !confirmCustom {
		return TakeoverResult{Outcome: TakeoverOutcomeConflictCustom, Conflict: conflict, Message: conflict.Message, OursPath: ours}, nil
	}
	domain, err := m.backend.ReadDomain()
	if err != nil {
		return TakeoverResult{}, err
	}
	m.original = snapshotFresh(domain, ours)
	if err := m.commitTakeoverLocked("", true); err != nil {
		if _, hasLock, _ := LoadLockFile(m.lockPath); !hasLock {
			m.original = nil
		}
		return TakeoverResult{}, err
	}
	return TakeoverResult{Outcome: TakeoverOutcomeTookOver, OursPath: ours, Message: "系统截图已接管到 assetry 截屏目录，退出时将原样还原。", OriginalLocation: originalLocationOf(m.original)}, nil
}
func (m *Manager) Retarget(newOursPath string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	target := NormalizeLocationPath(newOursPath)
	if target == "" {
		return fmt.Errorf("截屏接管新目标路径为空")
	}
	m.oursPath = target
	lock, exists, err := LoadLockFile(m.lockPath)
	if err != nil || (!exists && !m.active) {
		return err
	}
	startedAt := ""
	if exists {
		m.original, startedAt = snapshotFresh(lock.Original, cmp.Or(strings.TrimSpace(lock.OursPath), target)), lock.StartedAt
	}
	return m.commitTakeoverLocked(startedAt, false)
}
func (m *Manager) Restore() (RestoreResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.restoreLocked(false)
}
func (m *Manager) RestoreForced() (RestoreResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.restoreLocked(true)
}
func (m *Manager) restoreLocked(force bool) (RestoreResult, error) {
	lock, exists, err := LoadLockFile(m.lockPath)
	if err != nil {
		return RestoreResult{}, err
	}
	if !exists && !m.active {
		return RestoreResult{Outcome: RestoreOutcomeNoTakeover, RestoredKeys: []string{}, SkippedKeys: []string{}, Message: "当前没有生效的截屏接管记录，系统截图位置无需还原。"}, nil
	}
	if exists && !force && m.lockHeldByAliveOtherLocked(lock) {
		return RestoreResult{}, fmt.Errorf("另一 assetry 进程（%d）正在接管系统截图，本进程退出不还原其设置（接管锁已保留）", lock.PID)
	}
	original, ours := m.original, m.oursPath
	if exists {
		original, ours = snapshotManaged(lock.Original), cmp.Or(lock.OursPath, ours)
	}
	if original == nil {
		original = snapshotManaged(nil)
	}
	if strings.TrimSpace(ours) == "" {
		return RestoreResult{}, fmt.Errorf("截屏接管目标路径缺失，无法比较还原（锁文件已保留，可用急救命令重试）")
	}
	domain, err := m.backend.ReadDomain()
	if err != nil {
		return RestoreResult{}, err
	}
	restored, skipped := []string{}, []string{}
	var errs []error
	for _, key := range ManagedKeys {
		if cur, ok := domain[key]; ok && cur.Present && EqualLocationPath(cur.Value, ours) {
			var werr error
			if snap := original[key]; snap.Present {
				werr = m.backend.WriteString(key, snap.Value)
			} else {
				werr = m.backend.DeleteKey(key)
			}
			if werr != nil {
				errs = append(errs, werr)
			} else {
				restored = append(restored, key)
			}
		} else {
			skipped = append(skipped, key)
		}
	}
	if cur, ok := domain[KeyShowThumbnail]; ok && cur.Present {
		if isBoolVal(cur, "false", "0", "no") {
			var werr error
			if orig := original[KeyShowThumbnail]; orig.Present {
				werr = m.backend.WriteBool(KeyShowThumbnail, isBoolVal(orig, "true", "1", "yes"))
			} else {
				werr = m.backend.DeleteKey(KeyShowThumbnail)
			}
			if werr != nil {
				errs = append(errs, werr)
			} else {
				restored = append(restored, KeyShowThumbnail)
			}
		} else {
			skipped = append(skipped, KeyShowThumbnail)
		}
	}
	if len(restored) > 0 {
		if rerr := m.backend.RefreshSystemCapture(); rerr != nil {
			errs = append(errs, fmt.Errorf("刷新系统截屏偏好失败（接管值已写入，可稍后重试刷新）: %w", rerr))
		}
	}
	if len(errs) > 0 {
		return RestoreResult{Outcome: RestoreOutcomePartial, RestoredKeys: restored, SkippedKeys: skipped, Message: "截图位置还原未完全成功，记录已保留，可再点「立即还原」重试。"}, errors.Join(errs...)
	}
	if err := m.removeLockLocked(); err != nil {
		return RestoreResult{}, err
	}
	m.active, m.original = false, nil
	if len(restored) > 0 && len(skipped) == 0 {
		return RestoreResult{Outcome: RestoreOutcomeRestored, RestoredKeys: restored, SkippedKeys: skipped, Message: "系统截图位置已原样还原到接管前状态。"}, nil
	}
	if len(restored) > 0 {
		return RestoreResult{Outcome: RestoreOutcomePartial, RestoredKeys: restored, SkippedKeys: skipped, Message: "系统截图位置已部分还原；中途手动改过的新位置已保留，未被覆写。"}, nil
	}
	return RestoreResult{Outcome: RestoreOutcomeSkippedUserChanged, RestoredKeys: restored, SkippedKeys: skipped, Message: "系统截图位置已被手动更改，assetry 已尊重新位置并清理接管记录，未覆写任何设置。"}, nil
}
func (m *Manager) CheckExternalOverride() (bool, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	lock, exists, err := LoadLockFile(m.lockPath)
	if err != nil || (!exists && !m.active) {
		return false, "", err
	}
	ours := m.oursPath
	if exists && lock.OursPath != "" {
		ours = lock.OursPath
	}
	if strings.TrimSpace(ours) == "" {
		return false, "", fmt.Errorf("截屏接管目标路径缺失，无法检测外部篡改")
	}
	domain, err := m.backend.ReadDomain()
	if err != nil {
		return false, "", err
	}
	cur, ok := domain[KeyLocation]
	if ok && cur.Present && EqualLocationPath(cur.Value, ours) {
		return false, "", nil
	}
	if err := m.removeLockLocked(); err != nil {
		return false, "", err
	}
	m.active, m.original = false, nil
	curText := "（已删除该设置）"
	if ok && cur.Present && strings.TrimSpace(cur.Value) != "" {
		curText = cur.Value
	}
	return true, fmt.Sprintf("检测到系统截图位置已从 assetry 截屏目录改为「%s」，assetry 已放弃接管并清理记录，不会覆写该新位置。", curText), nil
}
func RestoreFromLock(lockPath string, backend PrefsBackend) (RestoreResult, error) {
	mgr, err := NewManager(ManagerOptions{Backend: backend, LockPath: lockPath, PID: os.Getpid(), PIDAlive: OSPIDAlive})
	if err != nil {
		return RestoreResult{}, err
	}
	return mgr.RestoreForced()
}
func (m *Manager) removeLockLocked() error {
	if err := os.Remove(m.lockPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("删除截屏接管锁失败: %w", err)
	}
	return nil
}
func (m *Manager) saveLockLocked(startedAt string) error {
	if strings.TrimSpace(startedAt) == "" {
		startedAt = m.nowFn().Format(time.RFC3339)
	}
	data, err := json.MarshalIndent(LockFile{PID: m.pid, StartedAt: startedAt, AppVersion: m.version, Exe: m.exe, OursPath: NormalizeLocationPath(m.oursPath), Original: snapshotManaged(m.original)}, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化截屏接管锁失败: %w", err)
	}
	if err := appconfig.WriteConfigFileAtomic(m.lockPath, data); err != nil {
		return fmt.Errorf("写入截屏接管锁失败: %w", err)
	}
	return nil
}
func (m *Manager) writeOursLocked() error {
	target := NormalizeLocationPath(m.oursPath)
	if target == "" {
		return fmt.Errorf("截屏接管目标路径为空")
	}
	var errs []error
	for _, key := range ManagedKeys {
		if err := m.backend.WriteString(key, target); err != nil {
			errs = append(errs, err)
		}
	}
	if err := m.backend.WriteBool(KeyShowThumbnail, false); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}
func snapshotManaged(domain map[string]KeySnapshot) map[string]KeySnapshot {
	out := make(map[string]KeySnapshot, len(ManagedKeys)+1)
	for _, k := range append(append([]string(nil), ManagedKeys...), KeyShowThumbnail) {
		out[k] = domain[k]
	}
	return out
}
func snapshotFresh(domain map[string]KeySnapshot, ours string) map[string]KeySnapshot {
	out := snapshotManaged(domain)
	if strings.TrimSpace(ours) != "" {
		for _, k := range ManagedKeys {
			if s := out[k]; s.Present && EqualLocationPath(s.Value, ours) {
				out[k] = KeySnapshot{}
			}
		}
	}
	return out
}
func isBoolVal(snap KeySnapshot, vals ...string) bool {
	if !snap.Present {
		return false
	}
	v := strings.ToLower(strings.TrimSpace(snap.Value))
	for _, want := range vals {
		if v == want {
			return true
		}
	}
	return false
}
func (m *Manager) lockHeldByAliveOtherLocked(lock LockFile) bool {
	if lock.PID <= 0 || lock.PID == m.pid || !m.pidAlive(lock.PID) {
		return false
	}
	return strings.TrimSpace(lock.Exe) == "" || strings.TrimSpace(m.exe) == "" || lock.Exe == m.exe
}
func originalLocationOf(original map[string]KeySnapshot) string {
	if s := original[KeyLocation]; s.Present {
		return s.Value
	}
	return ""
}

var (
	pngIENDTrailer     = []byte{0x00, 0x00, 0x00, 0x00, 'I', 'E', 'N', 'D', 0xAE, 0x42, 0x60, 0x82}
	waitStableDeadline = 30 * time.Second
	waitStableBackoffs = []time.Duration{300 * time.Millisecond, 600 * time.Millisecond, 1200 * time.Millisecond, 2400 * time.Millisecond, 5 * time.Second}
)

func VerifyFileComplete(path string) (bool, string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return false, "", fmt.Errorf("读取文件状态失败: %w", err)
	}
	ext, size := strings.ToLower(filepath.Ext(path)), info.Size()
	switch ext {
	case ".png":
		return verifyTail(path, size, pngIENDTrailer), "png", nil
	case ".jpg", ".jpeg":
		return verifyTail(path, size, []byte{0xFF, 0xD9}), "jpeg", nil
	case ".gif":
		return verifyTail(path, size, []byte{0x3B}), "gif", nil
	case ".webp":
		return verifyWebP(path, size), "webp", nil
	case ".heic", ".heif":
		return verifyISOBoxFile(path, size, false), "heic", nil
	case ".mov":
		return verifyISOBoxFile(path, size, true), "mov", nil
	case ".mp4", ".m4v":
		return verifyISOBoxFile(path, size, true), "mp4", nil
	default:
		return size > 0, cmp.Or(strings.TrimPrefix(ext, "."), "other"), nil
	}
}
func verifyTail(path string, size int64, trailer []byte) bool {
	if size < int64(len(trailer)) {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, len(trailer))
	_, err = f.ReadAt(buf, size-int64(len(trailer)))
	return err == nil && bytes.Equal(buf, trailer)
}
func verifyWebP(path string, size int64) bool {
	if size < 12 {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var hdr [12]byte
	_, err = io.ReadFull(f, hdr[:])
	return err == nil && string(hdr[:4]) == "RIFF" && string(hdr[8:12]) == "WEBP" && int64(binary.LittleEndian.Uint32(hdr[4:8]))+8 == size
}
func verifyISOBoxFile(path string, size int64, requireMoov bool) bool {
	if size <= 0 {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var offset int64
	var hdr [8]byte
	hasMoov := false
	for offset < size {
		if _, err := f.ReadAt(hdr[:], offset); err != nil {
			return false
		}
		boxLen, boxType := int64(binary.BigEndian.Uint32(hdr[:4])), string(hdr[4:8])
		if boxLen == 1 {
			var large [8]byte
			if size-offset < 16 || func() error { _, e := f.ReadAt(large[:], offset+8); return e }() != nil {
				return false
			}
			boxLen = int64(binary.BigEndian.Uint64(large[:]))
			if boxLen < 16 {
				return false
			}
		} else if boxLen == 0 {
			boxLen = size - offset
		}
		if boxLen < 8 || offset+boxLen > size {
			return false
		}
		hasMoov = hasMoov || boxType == "moov"
		offset += boxLen
	}
	return offset == size && (!requireMoov || hasMoov)
}
func WaitFileStable(ctx context.Context, path string, stableWindow time.Duration) (bool, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if stableWindow <= 0 {
		stableWindow = 300 * time.Millisecond
	}
	deadline, idx, lastFmt := time.Now().Add(waitStableDeadline), 0, ""
	for {
		complete, format, err := checkStableOnce(ctx, path, stableWindow)
		if format != "" {
			lastFmt = format
		}
		if err != nil || complete {
			return complete, lastFmt, err
		}
		delay := min(waitStableBackoffs[min(idx, len(waitStableBackoffs)-1)], time.Until(deadline))
		idx++
		if delay <= 0 {
			return false, lastFmt, nil
		}
		select {
		case <-ctx.Done():
			return false, lastFmt, ctx.Err()
		case <-time.After(delay):
		}
	}
}
func checkStableOnce(ctx context.Context, path string, stableWindow time.Duration) (bool, string, error) {
	first, err := os.Stat(path)
	if err != nil {
		return false, "", fmt.Errorf("等待文件稳定时读取状态失败: %w", err)
	}
	select {
	case <-ctx.Done():
		return false, "", ctx.Err()
	case <-time.After(stableWindow):
	}
	second, err := os.Stat(path)
	if err != nil {
		return false, "", fmt.Errorf("等待文件稳定时读取状态失败: %w", err)
	}
	complete, format, verr := VerifyFileComplete(path)
	return complete && first.Size() == second.Size() && first.ModTime().Equal(second.ModTime()), format, verr
}
