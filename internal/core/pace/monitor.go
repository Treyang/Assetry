package pace

import (
	"sync"
	"time"
)

// Sampler 采样一次系统负载快照（聚焦/隐藏/冷却起点由 Monitor 覆盖，不在此重复携带）。
type Sampler func() Sample

// Monitor 以固定间隔（默认 5 秒）轮询采样器，经策略纯函数得出决策并通知订阅者。
// 订阅回调在 Monitor 的轮询 goroutine（SetFocused/SetHidden/PollNow 调用时为调用方 goroutine）
// 同步执行，回调必须非阻塞且自行做好 panic 防护（Monitor 也会 recover 单个回调）。
type Monitor struct {
	sampler  Sampler
	interval time.Duration
	nowFn    func() time.Time

	mu         sync.Mutex
	focused    bool
	hidden     bool
	reliefAt   *time.Time
	thermal    ThermalState
	last       Decision
	everPolled bool
	subs       map[uint64]func(Decision)
	nextSubID  uint64

	started bool
	done    chan struct{}
	wg      sync.WaitGroup
}

// NewMonitor 构造 Monitor：sampler 为 nil 时使用平台系统采样；interval <=0 时用默认 5 秒。
func NewMonitor(sampler Sampler, interval time.Duration) *Monitor {
	if sampler == nil {
		sampler = SampleSystem
	}
	if interval <= 0 {
		interval = DefaultPollInterval
	}
	return &Monitor{
		sampler: sampler, interval: interval, nowFn: time.Now,
		focused: true, subs: make(map[uint64]func(Decision)),
	}
}

// Start 立即采样一次并启动定时轮询（重复调用无副作用）。Close 之后不可再 Start。
func (m *Monitor) Start() {
	m.mu.Lock()
	if m.started || m.done != nil {
		m.mu.Unlock()
		return
	}
	m.started = true
	done := make(chan struct{})
	m.done = done
	m.mu.Unlock()

	m.PollNow()
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		ticker := time.NewTicker(m.interval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				m.PollNow()
			}
		}
	}()
}

// Close 停止定时轮询并等待 goroutine 退出（幂等、无泄漏）。
func (m *Monitor) Close() {
	m.mu.Lock()
	if m.done != nil {
		close(m.done)
		m.done = nil
	}
	started := m.started
	m.mu.Unlock()
	if started {
		m.wg.Wait()
	}
	m.mu.Lock()
	m.started = false
	m.mu.Unlock()
}

// Decision 返回最近一次策略结论；从未采样时返回安全默认值（正常速率）。
func (m *Monitor) Decision() Decision {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.everPolled {
		return NormalDecision()
	}
	return m.last
}

// SetFocused 更新窗口聚焦状态并立即重采样通知（决策变化时）。
func (m *Monitor) SetFocused(focused bool) {
	m.mu.Lock()
	m.focused = focused
	m.mu.Unlock()
	m.PollNow()
}

// SetHidden 更新窗口隐藏状态并立即重采样通知（决策变化时）。
func (m *Monitor) SetHidden(hidden bool) {
	m.mu.Lock()
	m.hidden = hidden
	m.mu.Unlock()
	m.PollNow()
}

// Subscribe 登记决策变化回调，返回注销函数（幂等）。
func (m *Monitor) Subscribe(fn func(Decision)) func() bool {
	if fn == nil {
		return func() bool { return false }
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextSubID++
	id := m.nextSubID
	m.subs[id] = fn
	return func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		if _, ok := m.subs[id]; !ok {
			return false
		}
		delete(m.subs, id)
		return true
	}
}

// PollNow 同步采样一次并按需通知订阅者，返回本次决策（供测试与前端聚焦事件即时刷新使用）。
func (m *Monitor) PollNow() Decision {
	raw := m.safeSample()
	now := m.nowFn()

	m.mu.Lock()
	raw.Focused = m.focused
	raw.Hidden = m.hidden
	raw.ReliefAt = NextReliefAt(m.reliefAt, m.thermal, raw.Thermal, now)
	m.reliefAt = raw.ReliefAt
	m.thermal = raw.Thermal
	dec := Decide(raw, now)
	changed := !m.everPolled || dec != m.last
	m.last, m.everPolled = dec, true
	subs := make([]func(Decision), 0, len(m.subs))
	if changed {
		for _, fn := range m.subs {
			subs = append(subs, fn)
		}
	}
	m.mu.Unlock()

	if changed {
		for _, fn := range subs {
			m.notifyOne(fn, dec)
		}
	}
	return dec
}

func (m *Monitor) notifyOne(fn func(Decision), dec Decision) {
	defer func() { _ = recover() }()
	fn(dec)
}

// safeSample 调用注入采样器并把 panic / 零值降级为安全样本（绝不向上冒泡）。
func (m *Monitor) safeSample() (s Sample) {
	defer func() {
		if recover() != nil {
			s = Sample{Thermal: ThermalUnknown, MemoryPressure: MemoryNormal, Focused: true}
		}
	}()
	s = m.sampler()
	if s.Thermal == "" {
		s.Thermal = ThermalUnknown
	}
	if s.MemoryPressure == "" {
		s.MemoryPressure = MemoryNormal
	}
	return s
}
