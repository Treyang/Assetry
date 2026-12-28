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

type (
	ThermalState   string
	MemoryPressure string
	Level          string
)

const (
	ThermalUnknown, ThermalNominal, ThermalFair, ThermalSerious, ThermalCritical  ThermalState   = "unknown", "nominal", "fair", "serious", "critical"
	MemoryNormal, MemoryWarning, MemoryCritical                                   MemoryPressure = "normal", "warning", "critical"
	LevelNormal, LevelReduced, LevelPaused                                        Level          = "normal", "reduced", "paused"
	ThermalCooldown, DefaultPollInterval                                                         = 20 * time.Second, 5 * time.Second
	MaxIntervalMultiplier, batteryMultiplier, unfocusedMultiplier, fairMultiplier                = 4.0, 2.5, 2.5, 2.0
)

type Sample struct {
	Thermal                                  ThermalState
	MemoryPressure                           MemoryPressure
	OnBattery, LowPowerMode, Focused, Hidden bool
	ReliefAt                                 *time.Time
}
type Decision struct {
	Level                         Level
	IntervalMultiplier            float64
	PauseBackground, MotionPaused bool
	Thermal                       ThermalState
	MemoryPressure                MemoryPressure
	OnBattery                     bool
}

func pick[T any](c bool, a, b T) T {
	if c {
		return a
	}
	return b
}
func (t ThermalState) Hot() bool            { return t == ThermalSerious || t == ThermalCritical }
func (p MemoryPressure) PressureHigh() bool { return p == MemoryWarning || p == MemoryCritical }
func (s Sample) InThermalCooldown(now time.Time) bool {
	return s.ReliefAt != nil && now.Sub(*s.ReliefAt) < ThermalCooldown
}
func (s Sample) HotPaused(now time.Time) bool { return s.Thermal.Hot() || s.InThermalCooldown(now) }
func NextReliefAt(prevRelief *time.Time, prevThermal, curThermal ThermalState, now time.Time) *time.Time {
	if curThermal.Hot() {
		return nil
	}
	if prevThermal.Hot() {
		return &now
	}
	return pick(prevRelief != nil && now.Sub(*prevRelief) < ThermalCooldown, prevRelief, nil)
}
func Decide(s Sample, now time.Time) Decision {
	hot := s.HotPaused(now)
	motionPaused, pauseBg := s.Hidden || !s.Focused || s.Thermal == ThermalFair || hot, s.Hidden || hot || s.MemoryPressure.PressureHigh()
	mult := min(MaxIntervalMultiplier, pick(s.OnBattery, batteryMultiplier, 1.0)*pick(!s.Focused, unfocusedMultiplier, 1.0)*pick(s.Thermal == ThermalFair, fairMultiplier, 1.0))
	return Decision{Level: pick(pauseBg, LevelPaused, pick(mult > 1, LevelReduced, LevelNormal)), IntervalMultiplier: mult, PauseBackground: pauseBg, MotionPaused: motionPaused, Thermal: cmp.Or(s.Thermal, ThermalUnknown), MemoryPressure: cmp.Or(s.MemoryPressure, MemoryNormal), OnBattery: s.OnBattery}
}
func NormalDecision() Decision {
	return Decision{Level: LevelNormal, IntervalMultiplier: 1, Thermal: ThermalUnknown, MemoryPressure: MemoryNormal}
}
