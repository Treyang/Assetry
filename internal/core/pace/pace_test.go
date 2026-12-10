package pace

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func timePtr(t time.Time) *time.Time { return &t }

func TestDecideTable(t *testing.T) {
	base := time.UnixMilli(1_800_000_000_000)
	cases := []struct {
		name       string
		sample     Sample
		now        time.Time
		wantLevel  Level
		wantMult   float64
		wantPause  bool
		wantMotion bool
	}{
		{name: "正常：聚焦非电池", sample: Sample{Thermal: ThermalNominal, MemoryPressure: MemoryNormal, Focused: true}, now: base, wantLevel: LevelNormal, wantMult: 1, wantPause: false, wantMotion: false},
		{name: "电池降速2.5", sample: Sample{Thermal: ThermalNominal, MemoryPressure: MemoryNormal, OnBattery: true, Focused: true}, now: base, wantLevel: LevelReduced, wantMult: 2.5, wantPause: false, wantMotion: false},
		{name: "失焦降速2.5并停动效（不暂停后台，保刘海收容链路）", sample: Sample{Thermal: ThermalNominal, Focused: false}, now: base, wantLevel: LevelReduced, wantMult: 2.5, wantPause: false, wantMotion: true},
		{name: "fair暂停动效且2倍（不暂停后台）", sample: Sample{Thermal: ThermalFair, Focused: true}, now: base, wantLevel: LevelReduced, wantMult: 2, wantPause: false, wantMotion: true},
		{name: "电池加fair倍率封顶4（仅降速不停后台）", sample: Sample{Thermal: ThermalFair, OnBattery: true, Focused: true}, now: base, wantLevel: LevelReduced, wantMult: 4, wantPause: false, wantMotion: true},
		{name: "严重热态暂停后台与动效", sample: Sample{Thermal: ThermalSerious, Focused: true}, now: base, wantLevel: LevelPaused, wantMult: 1, wantPause: true, wantMotion: true},
		{name: "严重热态加电池倍率封顶（2.5不变）", sample: Sample{Thermal: ThermalCritical, OnBattery: true, Focused: true}, now: base, wantLevel: LevelPaused, wantMult: 2.5, wantPause: true, wantMotion: true},
		{name: "高温冷却缓冲内（10秒前退出）仍暂停", sample: Sample{Thermal: ThermalNominal, Focused: true, ReliefAt: timePtr(base.Add(-10 * time.Second))}, now: base, wantLevel: LevelPaused, wantMult: 1, wantPause: true, wantMotion: true},
		{name: "高温冷却缓冲外（21秒前退出）恢复正常", sample: Sample{Thermal: ThermalNominal, Focused: true, ReliefAt: timePtr(base.Add(-21 * time.Second))}, now: base, wantLevel: LevelNormal, wantMult: 1, wantPause: false, wantMotion: false},
		{name: "内存warning暂停后台不动效", sample: Sample{Thermal: ThermalNominal, MemoryPressure: MemoryWarning, Focused: true}, now: base, wantLevel: LevelPaused, wantMult: 1, wantPause: true, wantMotion: false},
		{name: "内存critical暂停后台不动效", sample: Sample{Thermal: ThermalNominal, MemoryPressure: MemoryCritical, Focused: true}, now: base, wantLevel: LevelPaused, wantMult: 1, wantPause: true, wantMotion: false},
		{name: "隐藏暂停后台与动效", sample: Sample{Thermal: ThermalNominal, Focused: false, Hidden: true}, now: base, wantLevel: LevelPaused, wantMult: 2.5, wantPause: true, wantMotion: true},
		{name: "电池失焦fair全叠加封顶4（仅降速不停后台）", sample: Sample{Thermal: ThermalFair, OnBattery: true, Focused: false}, now: base, wantLevel: LevelReduced, wantMult: 4, wantPause: false, wantMotion: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Decide(tc.sample, tc.now)
			if got.Level != tc.wantLevel || got.IntervalMultiplier != tc.wantMult ||
				got.PauseBackground != tc.wantPause || got.MotionPaused != tc.wantMotion {
				t.Fatalf("Decide(%+v) = %+v, want level=%s mult=%v pause=%v motion=%v",
					tc.sample, got, tc.wantLevel, tc.wantMult, tc.wantPause, tc.wantMotion)
			}
		})
	}
}

func TestDecideCooldownBoundary(t *testing.T) {
	base := time.UnixMilli(1_800_000_000_000)
	s := Sample{Thermal: ThermalNominal, Focused: true, ReliefAt: timePtr(base)}
	if got := Decide(s, base.Add(ThermalCooldown-time.Millisecond)); !got.PauseBackground {
		t.Fatalf("冷却期内应暂停后台, got %+v", got)
	}
	if got := Decide(s, base.Add(ThermalCooldown)); got.PauseBackground {
		t.Fatalf("冷却到期时刻应恢复, got %+v", got)
	}
}

func TestNextReliefAtTransitions(t *testing.T) {
	base := time.UnixMilli(1_800_000_000_000)
	// 进入高温：起点清空。
	if got := NextReliefAt(nil, ThermalNominal, ThermalSerious, base); got != nil {
		t.Fatalf("进入高温应清空冷却起点, got %v", got)
	}
	// 退出高温：以当前时刻为起点。
	got := NextReliefAt(nil, ThermalSerious, ThermalNominal, base)
	if got == nil || !got.Equal(base) {
		t.Fatalf("退出高温应以当前时刻为起点, got %v", got)
	}
	// 冷却期内保持原起点。
	again := NextReliefAt(got, ThermalNominal, ThermalNominal, base.Add(5*time.Second))
	if again == nil || !again.Equal(base) {
		t.Fatalf("冷却期内应保持原起点, got %v", again)
	}
	// 冷却过期后清空。
	if got := NextReliefAt(got, ThermalNominal, ThermalNominal, base.Add(ThermalCooldown+time.Second)); got != nil {
		t.Fatalf("冷却过期后应清空, got %v", got)
	}
}

// scriptSampler 按脚本依次返回样本（越界后重复最后一个）。
type scriptSampler struct {
	mu     sync.Mutex
	script []Sample
	idx    atomic.Int32
}

func (s *scriptSampler) next() Sample {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := int(s.idx.Load())
	s.idx.Add(1)
	if i >= len(s.script) {
		i = len(s.script) - 1
	}
	return s.script[i]
}

func TestMonitorPollAndCooldown(t *testing.T) {
	base := time.UnixMilli(1_800_000_000_000)
	now := base
	sampler := &scriptSampler{script: []Sample{
		{Thermal: ThermalSerious, Focused: true},
		{Thermal: ThermalNominal, Focused: true},
		{Thermal: ThermalNominal, Focused: true},
		{Thermal: ThermalNominal, Focused: true},
	}}
	m := NewMonitor(sampler.next, time.Hour)
	m.nowFn = func() time.Time { return now }

	if got := m.PollNow(); !got.PauseBackground || got.Level != LevelPaused {
		t.Fatalf("高温首次采样应暂停, got %+v", got)
	}
	now = base.Add(10 * time.Second)
	if got := m.PollNow(); !got.PauseBackground {
		t.Fatalf("退出高温10秒（冷却内）应仍暂停, got %+v", got)
	}
	// 冷却起点为退出高温时刻（base+10s），20 秒缓冲在 base+30s 到期。
	now = base.Add(29 * time.Second)
	if got := m.PollNow(); !got.PauseBackground {
		t.Fatalf("冷却期内应仍暂停, got %+v", got)
	}
	now = base.Add(30 * time.Second)
	if got := m.PollNow(); got.PauseBackground {
		t.Fatalf("冷却到期应恢复, got %+v", got)
	}
	if got := m.Decision(); got.Level != LevelNormal {
		t.Fatalf("最终决策应为normal, got %+v", got)
	}
}

func TestMonitorSubscriptionAndSetFocused(t *testing.T) {
	m := NewMonitor(func() Sample {
		return Sample{Thermal: ThermalNominal, MemoryPressure: MemoryNormal, Focused: true}
	}, time.Hour)

	var calls atomic.Int32
	var lastMu sync.Mutex
	var last Decision
	unsub := m.Subscribe(func(d Decision) {
		calls.Add(1)
		lastMu.Lock()
		last = d
		lastMu.Unlock()
	})

	m.PollNow()
	if calls.Load() != 1 {
		t.Fatalf("首次采样应通知1次, got %d", calls.Load())
	}
	m.PollNow() // 无变化不重复通知
	if calls.Load() != 1 {
		t.Fatalf("决策无变化不应重复通知, got %d", calls.Load())
	}
	m.SetFocused(false)
	if calls.Load() != 2 {
		t.Fatalf("失焦应触发通知, got %d", calls.Load())
	}
	lastMu.Lock()
	if last.PauseBackground || last.Level != LevelReduced || !last.MotionPaused || last.IntervalMultiplier != 2.5 {
		t.Fatalf("失焦决策应为 reduced（仅降速+停动效、不暂停后台）: %+v", last)
	}
	lastMu.Unlock()

	if !unsub() {
		t.Fatal("首次注销应返回 true")
	}
	if unsub() {
		t.Fatal("重复注销应返回 false")
	}
	m.SetFocused(true)
	if calls.Load() != 2 {
		t.Fatalf("注销后不应再通知, got %d", calls.Load())
	}
}

func TestMonitorStartCloseNoLeak(t *testing.T) {
	m := NewMonitor(func() Sample {
		return Sample{Thermal: ThermalNominal, Focused: true}
	}, 5*time.Millisecond)
	m.Start()
	m.Start() // 重复启动无副作用
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if m.Decision().Level == LevelNormal {
			break
		}
		time.Sleep(time.Millisecond)
	}
	m.Close()
	m.Close() // 幂等
}

func TestMonitorSamplerPanicDegrades(t *testing.T) {
	m := NewMonitor(func() Sample { panic("boom") }, time.Hour)
	got := m.PollNow()
	if got.Level != LevelNormal || got.IntervalMultiplier != 1 || got.PauseBackground {
		t.Fatalf("采样panic应降级为正常决策, got %+v", got)
	}
}

func TestSampleSystemSafeDefaults(t *testing.T) {
	s := SampleSystem()
	if s.Thermal == "" || s.MemoryPressure == "" {
		t.Fatalf("系统采样应返回非空热状态与内存压力, got %+v", s)
	}
}
