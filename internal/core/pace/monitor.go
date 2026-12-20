package pace

import (
	"cmp"
	"sync"
	"time"
)

type Sampler func() Sample
type Monitor struct {
	sampler                              Sampler
	interval                             time.Duration
	nowFn                                func() time.Time
	mu                                   sync.Mutex
	focused, hidden, everPolled, started bool
	reliefAt                             *time.Time
	thermal                              ThermalState
	last                                 Decision
	subs                                 map[uint64]func(Decision)
	nextSubID                            uint64
	done                                 chan struct{}
	wg                                   sync.WaitGroup
}

func NewMonitor(sampler Sampler, interval time.Duration) *Monitor {
	if sampler == nil {
		sampler = SampleSystem
	}
	if interval <= 0 {
		interval = DefaultPollInterval
	}
	return &Monitor{sampler: sampler, interval: interval, nowFn: time.Now, focused: true, subs: make(map[uint64]func(Decision))}
}
func (m *Monitor) Start() {
	m.mu.Lock()
	if m.started || m.done != nil {
		m.mu.Unlock()
		return
	}
	done := make(chan struct{})
	m.started, m.done = true, done
	m.mu.Unlock()
	m.PollNow()
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		t := time.NewTicker(m.interval)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				m.PollNow()
			}
		}
	}()
}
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
func (m *Monitor) Decision() Decision {
	m.mu.Lock()
	defer m.mu.Unlock()
	return pick(m.everPolled, m.last, NormalDecision())
}
func (m *Monitor) SetFocused(focused bool) {
	m.mu.Lock()
	m.focused = focused
	m.mu.Unlock()
	m.PollNow()
}
func (m *Monitor) SetHidden(hidden bool) { m.mu.Lock(); m.hidden = hidden; m.mu.Unlock(); m.PollNow() }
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
		_, ok := m.subs[id]
		delete(m.subs, id)
		return ok
	}
}
func (m *Monitor) PollNow() Decision {
	raw, now := m.safeSample(), m.nowFn()
	m.mu.Lock()
	raw.Focused, raw.Hidden = m.focused, m.hidden
	raw.ReliefAt = NextReliefAt(m.reliefAt, m.thermal, raw.Thermal, now)
	m.reliefAt, m.thermal = raw.ReliefAt, raw.Thermal
	dec := Decide(raw, now)
	changed := !m.everPolled || dec != m.last
	m.last, m.everPolled = dec, true
	var subs []func(Decision)
	if changed {
		for _, fn := range m.subs {
			subs = append(subs, fn)
		}
	}
	m.mu.Unlock()
	for _, fn := range subs {
		func() { defer func() { _ = recover() }(); fn(dec) }()
	}
	return dec
}
func (m *Monitor) safeSample() (s Sample) {
	defer func() {
		if recover() != nil {
			s = Sample{Thermal: ThermalUnknown, MemoryPressure: MemoryNormal, Focused: true}
		}
	}()
	s = m.sampler()
	s.Thermal, s.MemoryPressure = cmp.Or(s.Thermal, ThermalUnknown), cmp.Or(s.MemoryPressure, MemoryNormal)
	return s
}
