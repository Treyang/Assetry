package capture

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"assetry/internal/core/appconfig"
)

// 接管冲突类型（稳定字符串，供上层 DTO / 前端状态卡片分支使用）。
const (
	ConflictNone             = "none"
	ConflictTendederoRunning = "tendedero_running"
	ConflictCustomLocation   = "custom_location"
)

// 接管结果类型。
const (
	TakeoverOutcomeTookOver          = "took_over"
	TakeoverOutcomeRecovered         = "recovered"
	TakeoverOutcomeAlreadyActive     = "already_active"
	TakeoverOutcomeConflictTendedero = "conflict_tendedero_running"
	TakeoverOutcomeConflictCustom    = "conflict_custom_location"
	TakeoverOutcomeExternalRespected = "external_override_respected"
	TakeoverOutcomeOwnedByOther      = "owned_by_other"
)

// 还原结果类型。
const (
	RestoreOutcomeRestored           = "restored"
	RestoreOutcomePartial            = "partial"
	RestoreOutcomeSkippedUserChanged = "skipped_user_changed"
	RestoreOutcomeNoTakeover         = "no_takeover"
)

// Conflict 描述接管前的冲突探测结论（无冲突时 Kind 为 none）。
type Conflict struct {
	Kind        string `json:"kind"`
	CurrentPath string `json:"currentPath,omitempty"`
	Message     string `json:"message,omitempty"`
}

// TakeoverResult 是 Takeover 的结果（冲突是正常拒绝分支，不视为错误）。
type TakeoverResult struct {
	Outcome          string   `json:"outcome"`
	Conflict         Conflict `json:"conflict"`
	Message          string   `json:"message"`
	OursPath         string   `json:"oursPath"`
	OriginalLocation string   `json:"originalLocation,omitempty"`
}

// RestoreResult 是比较后还原的结果（用户中途改过的值保留不覆写，计入 SkippedKeys）。
type RestoreResult struct {
	Outcome      string   `json:"outcome"`
	RestoredKeys []string `json:"restoredKeys"`
	SkippedKeys  []string `json:"skippedKeys"`
	Message      string   `json:"message"`
}

// Status 是管理器当前状态快照（不读系统偏好真值，仅用内存激活态与锁文件）。
type Status struct {
	Active           bool   `json:"active"`
	OursPath         string `json:"oursPath"`
	HasLock          bool   `json:"hasLock"`
	LockPID          int    `json:"lockPid,omitempty"`
	OriginalLocation string `json:"originalLocation,omitempty"`
}

// LockFile 落盘于用户配置目录的接管锁（0700 目录 + 0600 原子写，见 appconfig）。
// Exe 记录持锁进程可执行路径：PID 被系统复用时据此区分「原进程已死」与「另一实例正持锁」。
type LockFile struct {
	PID        int                    `json:"pid"`
	StartedAt  string                 `json:"started_at"`
	AppVersion string                 `json:"app_version"`
	Exe        string                 `json:"exe,omitempty"`
	OursPath   string                 `json:"ours_path"`
	Original   map[string]KeySnapshot `json:"original"`
}

// ProcessChecker 抽象竞品运行探测（Tendedero），测试注入假探测，生产轻量 pgrep。
type ProcessChecker interface {
	IsTendederoRunning() (bool, error)
}

// OSProcessChecker 生产探测：pgrep -x Tendedero（精确进程名匹配，排除自身进程号）。
// 不用 -i -f 全命令行模糊匹配，避免误伤命令行里恰含 tendedero 字样的编辑器/git 等无关进程。
type OSProcessChecker struct{}

func (OSProcessChecker) IsTendederoRunning() (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/pgrep", "-x", "Tendedero").Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
			return false, nil // 无匹配即未运行
		}
		return false, fmt.Errorf("探测 Tendedero 运行状态失败: %w", err)
	}
	self := os.Getpid()
	for _, line := range strings.Fields(string(out)) {
		if pid, perr := strconv.Atoi(line); perr == nil && pid != self && pid > 0 {
			return true, nil
		}
	}
	return false, nil
}

// OSPIDAlive 判断进程号是否存活（kill(pid, 0)，EPERM 表示存在但无权限）。
func OSPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	if err == nil {
		return true
	}
	return errors.Is(err, syscall.EPERM)
}

// DefaultLockPath 返回接管锁文件默认路径（用户配置目录下 assetry 子目录）。
func DefaultLockPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("读取用户配置目录失败: %w", err)
	}
	return filepath.Join(dir, "assetry", "screencapture-takeover.json"), nil
}

// LoadLockFile 读取接管锁文件；不存在返回 exists=false。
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

// ManagerOptions 构造接管管理器的可注入依赖与目标路径。
type ManagerOptions struct {
	Backend    PrefsBackend
	Checker    ProcessChecker
	LockPath   string
	PID        int
	PIDAlive   func(int) bool
	Exe        string // 持锁进程可执行路径（空则取 os.Executable），供 PID 复用甄别
	OursPath   string
	AppVersion string
	Now        func() time.Time
}

// Manager 是零 TCC 截屏接管状态机：快照 → 写偏好 → 落锁 → 比较后还原，崩溃残留直接沿用锁内原值。
type Manager struct {
	mu       sync.Mutex
	backend  PrefsBackend
	checker  ProcessChecker
	lockPath string
	pid      int
	pidAlive func(int) bool
	exe      string
	oursPath string
	version  string
	nowFn    func() time.Time
	active   bool
	original map[string]KeySnapshot
}

func NewManager(opts ManagerOptions) (*Manager, error) {
	if opts.Backend == nil {
		return nil, fmt.Errorf("截屏接管缺少偏好后端")
	}
	if strings.TrimSpace(opts.LockPath) == "" {
		return nil, fmt.Errorf("截屏接管锁路径为空")
	}
	m := &Manager{
		backend: opts.Backend, checker: opts.Checker, lockPath: opts.LockPath,
		pid: opts.PID, pidAlive: opts.PIDAlive, oursPath: strings.TrimSpace(opts.OursPath),
		version: strings.TrimSpace(opts.AppVersion), nowFn: opts.Now,
	}
	if m.pid <= 0 {
		m.pid = os.Getpid()
	}
	m.exe = strings.TrimSpace(opts.Exe)
	if m.exe == "" {
		if exePath, exeErr := os.Executable(); exeErr == nil {
			m.exe = exePath
		}
	}
	if m.pidAlive == nil {
		m.pidAlive = OSPIDAlive
	}
	if m.nowFn == nil {
		m.nowFn = time.Now
	}
	return m, nil
}

// NewProductionManager 以系统默认后端与进程探测组装生产管理器（调用方传入应用版本）。
func NewProductionManager(oursPath, appVersion string) (*Manager, error) {
	lockPath, err := DefaultLockPath()
	if err != nil {
		return nil, err
	}
	return NewManager(ManagerOptions{
		Backend: NewMacDefaultsBackend(), Checker: OSProcessChecker{},
		LockPath: lockPath, PID: os.Getpid(), PIDAlive: OSPIDAlive,
		OursPath: oursPath, AppVersion: appVersion,
	})
}

// OursPath 返回当前接管目标路径（可能为空表示仅还原模式）。
func (m *Manager) OursPath() string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.oursPath
}

// IsActive 返回内存激活态。
func (m *Manager) IsActive() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.active
}

// Status 返回当前状态快照（锁文件读取失败时如实带回错误文本到 OriginalLocation 之外由调用方日志处理）。
func (m *Manager) Status() (Status, error) {
	if m == nil {
		return Status{}, fmt.Errorf("截屏接管管理器为空")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := Status{Active: m.active, OursPath: m.oursPath}
	lock, exists, err := m.loadLockLocked()
	if err != nil {
		return st, err
	}
	st.HasLock = exists
	if exists {
		st.LockPID = lock.PID
		if st.OursPath == "" {
			st.OursPath = lock.OursPath
		}
		if snap, ok := lock.Original[KeyLocation]; ok && snap.Present {
			st.OriginalLocation = snap.Value
		}
	}
	if m.active {
		if snap, ok := m.original[KeyLocation]; ok && snap.Present {
			st.OriginalLocation = snap.Value
		}
	}
	return st, nil
}

// DetectConflict 探测接管冲突：① Tendedero 运行中拒绝；② 当前位置既非缺省桌面也非本方接管目录视为自定义。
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
			return Conflict{
				Kind:    ConflictTendederoRunning,
				Message: "Tendedero 正在运行，截图接管暂停。退出后点「立即接棒」即可接管。",
			}, nil
		}
	}
	domain, err := m.backend.ReadDomain()
	if err != nil {
		return Conflict{}, err
	}
	desktop := DefaultDesktopPath()
	for _, key := range []string{KeyLocation, KeyLocationScreenshot} {
		snap, ok := domain[key]
		if !ok || !snap.Present {
			continue
		}
		cur := NormalizeLocationPath(snap.Value)
		if cur == "" {
			continue
		}
		if m.oursPath != "" && EqualLocationPath(cur, m.oursPath) {
			continue // 本方上次接管残留，非第三方自定义
		}
		if EqualLocationPath(cur, desktop) {
			continue // 系统默认桌面不拦截
		}
		return Conflict{
			Kind:        ConflictCustomLocation,
			CurrentPath: snap.Value,
			Message:     fmt.Sprintf("当前系统截图保存到「%s」，不是默认桌面位置。确认接管后，退出 assetry 时会把这里原样还原；中途手动改过的新路径也会被尊重、不覆写。", snap.Value),
		}, nil
	}
	return Conflict{Kind: ConflictNone}, nil
}

// Takeover 执行接管：锁文件优先处理崩溃自愈，其次冲突探测，最后快照并写偏好落锁。
func (m *Manager) Takeover(confirmCustom bool) (TakeoverResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if strings.TrimSpace(m.oursPath) == "" {
		return TakeoverResult{}, fmt.Errorf("截屏接管目标路径为空，无法接管")
	}
	ours := NormalizeLocationPath(m.oursPath)
	m.oursPath = ours

	// 锁文件分支：崩溃自愈铁律——旧进程已死时直接沿用锁内 original，绝不重快照当前系统值。
	lock, exists, err := m.loadLockLocked()
	if err != nil {
		return TakeoverResult{}, err
	}
	if exists {
		if lock.PID == m.pid {
			// 本进程已接管：按既有 original 幂等重申（目标路径可能已迁移更新）。
			if err := m.reactivateLocked(lock); err != nil {
				return TakeoverResult{}, err
			}
			return TakeoverResult{Outcome: TakeoverOutcomeAlreadyActive, OursPath: ours, Message: "截屏接管已在进行中，目标路径已确认。", OriginalLocation: originalLocationOf(m.original)}, nil
		}
		if !m.lockHeldByAliveOtherLocked(lock) {
			// 崩溃残留：先看当前系统值是否还是锁内的 ours_path。
			domain, derr := m.backend.ReadDomain()
			if derr != nil {
				return TakeoverResult{}, derr
			}
			cur, hasCur := domain[KeyLocation]
			if hasCur && cur.Present && NormalizeLocationPath(cur.Value) != "" && !EqualLocationPath(cur.Value, lock.OursPath) {
				// 崩溃后用户已手动改到其他路径：尊重新设置、清锁、不强行覆盖。
				if rerr := m.removeLockLocked(); rerr != nil {
					return TakeoverResult{}, rerr
				}
				m.active = false
				m.original = nil
				return TakeoverResult{
					Outcome: TakeoverOutcomeExternalRespected, OursPath: ours,
					Message: fmt.Sprintf("assetry 上次异常退出后，系统截图位置已被改到「%s」。已尊重该新设置并清理接管记录，未强行覆盖；下次启动可重新接管。", cur.Value),
				}, nil
			}
			// 沿用锁内 original 作为用户原始设置：先落锁（刷新 pid/ours）再写偏好，
			// 写偏好或刷新失败时锁文件保留，用户原始设置不丢。
			m.original = snapshotFresh(lock.Original, ours)
			if err := m.saveLockLocked(lock.StartedAt); err != nil {
				return TakeoverResult{}, err
			}
			if err := m.writeOursLocked(); err != nil {
				return TakeoverResult{}, err
			}
			if err := m.refreshLocked(); err != nil {
				return TakeoverResult{}, err
			}
			m.active = true
			return TakeoverResult{Outcome: TakeoverOutcomeRecovered, OursPath: ours, Message: "已恢复上次异常退出前的截屏接管，原始截图位置保持不变，退出时将原样还原。", OriginalLocation: originalLocationOf(m.original)}, nil
		}
		return TakeoverResult{
			Outcome: TakeoverOutcomeOwnedByOther, OursPath: ours,
			Message: fmt.Sprintf("另一 assetry 进程（%d）正在接管系统截图，本次未重复接管。", lock.PID),
		}, nil
	}

	// 无锁新鲜接管：先冲突探测（Tendedero 拒绝、自定义需确认）。
	conflict, err := m.detectConflictLocked()
	if err != nil {
		return TakeoverResult{}, err
	}
	switch conflict.Kind {
	case ConflictTendederoRunning:
		return TakeoverResult{Outcome: TakeoverOutcomeConflictTendedero, Conflict: conflict, Message: conflict.Message, OursPath: ours}, nil
	case ConflictCustomLocation:
		if !confirmCustom {
			return TakeoverResult{Outcome: TakeoverOutcomeConflictCustom, Conflict: conflict, Message: conflict.Message, OursPath: ours}, nil
		}
	}
	domain, err := m.backend.ReadDomain()
	if err != nil {
		return TakeoverResult{}, err
	}
	// 新鲜快照（无锁）：值已等于本方目录的键绝不把本方目录当成 original。
	// 先落锁再写偏好：写偏好/刷新失败时锁已在盘上，用户原始设置不丢（下次启动沿用锁恢复）。
	m.original = snapshotFresh(domain, ours)
	if err := m.saveLockLocked(""); err != nil {
		m.original = nil
		return TakeoverResult{}, err
	}
	if err := m.writeOursLocked(); err != nil {
		return TakeoverResult{}, err
	}
	if err := m.refreshLocked(); err != nil {
		return TakeoverResult{}, err
	}
	m.active = true
	return TakeoverResult{Outcome: TakeoverOutcomeTookOver, OursPath: ours, Message: "系统截图已接管到 assetry 截屏目录，退出时将原样还原。", OriginalLocation: originalLocationOf(m.original)}, nil
}

func (m *Manager) reactivateLocked(lock LockFile) error {
	m.original = snapshotFresh(lock.Original, NormalizeLocationPath(m.oursPath))
	if err := m.saveLockLocked(lock.StartedAt); err != nil {
		return err
	}
	if err := m.writeOursLocked(); err != nil {
		return err
	}
	if err := m.refreshLocked(); err != nil {
		return err
	}
	m.active = true
	return nil
}

// Retarget 在数据目录迁移后更新接管目标：偏好写新路径，锁内 original 与 pid 保持不变。
func (m *Manager) Retarget(newOursPath string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	target := NormalizeLocationPath(newOursPath)
	if target == "" {
		return fmt.Errorf("截屏接管新目标路径为空")
	}
	m.oursPath = target
	lock, exists, err := m.loadLockLocked()
	if err != nil {
		return err
	}
	original := m.original
	startedAt := ""
	if exists {
		scrubAgainst := lock.OursPath
		if strings.TrimSpace(scrubAgainst) == "" {
			scrubAgainst = target
		}
		original = snapshotFresh(lock.Original, scrubAgainst)
		startedAt = lock.StartedAt
	}
	if !exists && !m.active {
		return nil // 仅更新内存目标，尚未接管无需写系统
	}
	// 先落新目标锁再写偏好：中途失败时锁内已是新目标且 original 不变，下次可自愈对齐。
	m.original = original
	if err := m.saveLockLocked(startedAt); err != nil {
		return err
	}
	if err := m.writeOursLocked(); err != nil {
		return err
	}
	if err := m.refreshLocked(); err != nil {
		return err
	}
	return nil
}

// Restore 比较后无损还原：仅当前值仍等于本方目标时按快照写回（缺失键删除），用户新值绝不覆写。
// 锁由另一存活进程持有时拒绝还原（防多实例退出互相还原对方设置）；CLI 急救走 RestoreForced。
func (m *Manager) Restore() (RestoreResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.restoreLocked(false)
}

// RestoreForced 显式强制还原（仅 CLI 急救 --restore-screencapture 使用）：
// 即使锁由另一进程持有也按锁内 original 比较还原，绝不无条件覆写用户中途改过的值。
func (m *Manager) RestoreForced() (RestoreResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.restoreLocked(true)
}

func (m *Manager) restoreLocked(force bool) (RestoreResult, error) {
	lock, exists, err := m.loadLockLocked()
	if err != nil {
		return RestoreResult{}, err
	}
	if !exists && !m.active {
		return RestoreResult{
			Outcome: RestoreOutcomeNoTakeover, RestoredKeys: []string{}, SkippedKeys: []string{},
			Message: "当前没有生效的截屏接管记录，系统截图位置无需还原。",
		}, nil
	}
	if exists && !force && m.lockHeldByAliveOtherLocked(lock) {
		return RestoreResult{}, fmt.Errorf("另一 assetry 进程（%d）正在接管系统截图，本进程退出不还原其设置（接管锁已保留）", lock.PID)
	}
	original := m.original
	ours := m.oursPath
	if exists {
		original = snapshotManaged(lock.Original)
		if lock.OursPath != "" {
			ours = lock.OursPath
		}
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
	restored := []string{}
	skipped := []string{}
	var errs []error
	for _, key := range ManagedKeys {
		snap := original[key]
		cur, ok := domain[key]
		if ok && cur.Present && EqualLocationPath(cur.Value, ours) {
			var werr error
			if snap.Present {
				werr = m.backend.WriteString(key, snap.Value)
			} else {
				werr = m.backend.DeleteKey(key)
			}
			if werr != nil {
				errs = append(errs, werr)
				continue
			}
			restored = append(restored, key)
		} else {
			skipped = append(skipped, key) // 用户中途改动或键已不在本方值上：保留原样
		}
	}
	// 比较后还原 show-thumbnail：仅当前值仍为本方写入的 false 时按接管前原值还原（用户中途手动改回 true 则尊重跳过）。
	if curThumb, ok := domain[KeyShowThumbnail]; ok && curThumb.Present && isFalseBoolSnapshot(curThumb) {
		origThumb := original[KeyShowThumbnail]
		var werr error
		if origThumb.Present {
			werr = m.backend.WriteBool(KeyShowThumbnail, parseBoolSnapshot(origThumb))
		} else {
			werr = m.backend.DeleteKey(KeyShowThumbnail)
		}
		if werr != nil {
			errs = append(errs, werr)
		} else {
			restored = append(restored, KeyShowThumbnail)
		}
	} else if curThumb, ok := domain[KeyShowThumbnail]; ok && curThumb.Present {
		skipped = append(skipped, KeyShowThumbnail)
	}
	if len(restored) > 0 {
		if rerr := m.refreshLocked(); rerr != nil {
			errs = append(errs, rerr)
		}
	}
	if len(errs) > 0 {
		// 写回失败保留锁文件供急救重试，内存激活态保持以便再次调用。
		return RestoreResult{Outcome: RestoreOutcomePartial, RestoredKeys: restored, SkippedKeys: skipped, Message: "截图位置还原未完全成功，记录已保留，可再点「立即还原」重试。"}, errors.Join(errs...)
	}
	if err := m.removeLockLocked(); err != nil {
		return RestoreResult{}, err
	}
	m.active = false
	m.original = nil
	switch {
	case len(restored) > 0 && len(skipped) == 0:
		return RestoreResult{Outcome: RestoreOutcomeRestored, RestoredKeys: restored, SkippedKeys: skipped, Message: "系统截图位置已原样还原到接管前状态。"}, nil
	case len(restored) > 0:
		return RestoreResult{Outcome: RestoreOutcomePartial, RestoredKeys: restored, SkippedKeys: skipped, Message: "系统截图位置已部分还原；中途手动改过的新位置已保留，未被覆写。"}, nil
	default:
		return RestoreResult{Outcome: RestoreOutcomeSkippedUserChanged, RestoredKeys: restored, SkippedKeys: skipped, Message: "系统截图位置已被手动更改，assetry 已尊重新位置并清理接管记录，未覆写任何设置。"}, nil
	}
}

// CheckExternalOverride 检测运行期外部篡改：当前值不再等于本方目标时放弃接管清锁并给出提醒文案。
func (m *Manager) CheckExternalOverride() (overridden bool, message string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	lock, exists, lerr := m.loadLockLocked()
	if lerr != nil {
		return false, "", lerr
	}
	if !exists && !m.active {
		return false, "", nil
	}
	ours := m.oursPath
	if exists && lock.OursPath != "" {
		ours = lock.OursPath
	}
	if strings.TrimSpace(ours) == "" {
		return false, "", fmt.Errorf("截屏接管目标路径缺失，无法检测外部篡改")
	}
	domain, rerr := m.backend.ReadDomain()
	if rerr != nil {
		return false, "", rerr
	}
	cur, ok := domain[KeyLocation]
	if ok && cur.Present && EqualLocationPath(cur.Value, ours) {
		return false, "", nil
	}
	if rerr := m.removeLockLocked(); rerr != nil {
		return false, "", rerr
	}
	m.active = false
	m.original = nil
	currentText := "（已删除该设置）"
	if ok && cur.Present && strings.TrimSpace(cur.Value) != "" {
		currentText = cur.Value
	}
	return true, fmt.Sprintf("检测到系统截图位置已从 assetry 截屏目录改为「%s」，assetry 已放弃接管并清理记录，不会覆写该新位置。", currentText), nil
}

// RestoreFromLock 供 CLI 急救：仅凭锁文件与给定后端执行比较后还原（不拉起界面、不探测竞品进程）。
// 它是调用方显式强制的还原入口，故绕过「另一进程持锁拒绝还原」守卫（仍逐键比较、尊重用户新值）。
func RestoreFromLock(lockPath string, backend PrefsBackend) (RestoreResult, error) {
	mgr, err := NewManager(ManagerOptions{Backend: backend, LockPath: lockPath, PID: os.Getpid(), PIDAlive: OSPIDAlive})
	if err != nil {
		return RestoreResult{}, err
	}
	return mgr.RestoreForced()
}

// ---- 内部工具 ----

func (m *Manager) loadLockLocked() (LockFile, bool, error) {
	return LoadLockFile(m.lockPath)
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
	lock := LockFile{
		PID: m.pid, StartedAt: startedAt, AppVersion: m.version, Exe: m.exe,
		OursPath: NormalizeLocationPath(m.oursPath), Original: snapshotManaged(m.original),
	}
	data, err := json.MarshalIndent(lock, "", "  ")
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
	// 对齐 Tendedero：关闭 macOS 右下角 5 秒浮动缩略图等待，截完图立刻写盘并飞挂到挂线上。
	if err := m.backend.WriteBool(KeyShowThumbnail, false); err != nil {
		errs = append(errs, err)
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return nil
}

func (m *Manager) refreshLocked() error {
	if err := m.backend.RefreshSystemCapture(); err != nil {
		return fmt.Errorf("刷新系统截屏偏好失败（接管值已写入，可稍后重试刷新）: %w", err)
	}
	return nil
}

// snapshotManaged 把域快照补齐为受管键全量记录（路径三键 + show-thumbnail，缺失键如实记为不存在）。
func snapshotManaged(domain map[string]KeySnapshot) map[string]KeySnapshot {
	out := make(map[string]KeySnapshot, len(ManagedKeys)+1)
	for _, key := range ManagedKeys {
		if snap, ok := domain[key]; ok {
			out[key] = snap
		} else {
			out[key] = KeySnapshot{Present: false}
		}
	}
	if snap, ok := domain[KeyShowThumbnail]; ok {
		out[KeyShowThumbnail] = snap
	} else {
		out[KeyShowThumbnail] = KeySnapshot{Present: false}
	}
	return out
}

func isFalseBoolSnapshot(snap KeySnapshot) bool {
	if !snap.Present {
		return false
	}
	v := strings.ToLower(strings.TrimSpace(snap.Value))
	return v == "false" || v == "0" || v == "no"
}

func parseBoolSnapshot(snap KeySnapshot) bool {
	if !snap.Present {
		return false
	}
	v := strings.ToLower(strings.TrimSpace(snap.Value))
	return v == "true" || v == "1" || v == "yes"
}

// snapshotFresh 在 snapshotManaged 基础上再做防自记：值已等于本方接管目录的键
// （无锁残留旧值或被污染的锁快照）一律记为不存在，绝不把本方目录当用户原始设置。
func snapshotFresh(domain map[string]KeySnapshot, ours string) map[string]KeySnapshot {
	out := snapshotManaged(domain)
	if strings.TrimSpace(ours) == "" {
		return out
	}
	for _, key := range ManagedKeys {
		if snap, ok := out[key]; ok && snap.Present && EqualLocationPath(snap.Value, ours) {
			out[key] = KeySnapshot{Present: false}
		}
	}
	return out
}

// lockHeldByAliveOtherLocked 判断锁是否由另一存活进程持有：PID 不同、进程存活，
// 且可执行文件与本程序一致（不一致多半是 PID 被无关进程复用，原持锁进程已死）。
func (m *Manager) lockHeldByAliveOtherLocked(lock LockFile) bool {
	if lock.PID <= 0 || lock.PID == m.pid {
		return false
	}
	if !m.pidAlive(lock.PID) {
		return false
	}
	if strings.TrimSpace(lock.Exe) != "" && strings.TrimSpace(m.exe) != "" && lock.Exe != m.exe {
		return false
	}
	return true
}

func originalLocationOf(original map[string]KeySnapshot) string {
	if snap, ok := original[KeyLocation]; ok && snap.Present {
		return snap.Value
	}
	return ""
}
