// Package pace 提供三维系统负载节流策略（018 M2）：
// 内核内存压力、电池/电源态、热状态（含退出高温后的 20 秒冷却缓冲）与窗口聚焦状态，
// 统一调节 OCR、缩略图、AI 等后台队列的领取速率，并向前端派发动效暂停信号。
//
// 本包为叶子子包：生产代码仅允许依赖 Go 标准库与 github.com/ebitengine/purego，
// 禁止反向依赖 internal/core 根包，禁止依赖 mygo/ui（受 scripts/verify.sh 守卫）。
// 策略函数为纯函数（给定样本与当前时刻必得同一结论），系统采样经可注入采样器完成，
// 便于表驱动单测；界面展示状态（如动效开关）不在本包回流，决策只以值形式向外传递。
package pace

import "time"

// ThermalState 是系统热状态（macOS NSProcessInfoThermalState 的 Go 镜像）。
type ThermalState string

const (
	ThermalUnknown  ThermalState = "unknown"
	ThermalNominal  ThermalState = "nominal"
	ThermalFair     ThermalState = "fair"
	ThermalSerious  ThermalState = "serious"
	ThermalCritical ThermalState = "critical"
)

// Hot 报告热状态是否已进入高温区（serious / critical）。
func (t ThermalState) Hot() bool {
	return t == ThermalSerious || t == ThermalCritical
}

// MemoryPressure 是系统内存压力等级（kern.memorystatus_vm_pressure_level 的 Go 镜像）。
type MemoryPressure string

const (
	MemoryNormal   MemoryPressure = "normal"
	MemoryWarning  MemoryPressure = "warning"
	MemoryCritical MemoryPressure = "critical"
)

// PressureHigh 报告内存压力是否已进入 warning / critical（需暂停后台任务）。
func (p MemoryPressure) PressureHigh() bool {
	return p == MemoryWarning || p == MemoryCritical
}

// Level 是节流决策等级：normal 正常速率、reduced 降速领取、paused 停止领取新后台任务。
type Level string

const (
	LevelNormal  Level = "normal"
	LevelReduced Level = "reduced"
	LevelPaused  Level = "paused"
)

// Sample 是某一时刻的三维负载快照（由采样器产生，聚焦/隐藏状态由 Monitor 注入）。
type Sample struct {
	Thermal        ThermalState
	MemoryPressure MemoryPressure
	// OnBattery 为 true 表示当前使用电池供电（非外接电源）。
	OnBattery bool
	// LowPowerMode 为系统低电量模式；仅供展示与诊断，策略乘数与 Pond 参考实现一致（不单独计入倍率）。
	LowPowerMode bool
	// Focused 为主窗口是否处于聚焦态；隐藏时通常同时为失焦。
	Focused bool
	// Hidden 为主窗口是否处于隐藏态（窗口关闭到后台 / 显存不可见）。
	Hidden bool
	// ReliefAt 为退出高温区的时刻（nil 表示当前不在高温冷却缓冲内），由 Monitor 按热迁移维护。
	ReliefAt *time.Time
}

// Decision 是策略对单个样本的结论（纯值，无回调与副作用）。
type Decision struct {
	Level              Level
	IntervalMultiplier float64
	PauseBackground    bool
	MotionPaused       bool
	// 以下为事件透传字段（assetry:pace-changed），供界面层展示，不参与队列领取判断本身。
	Thermal        ThermalState
	MemoryPressure MemoryPressure
	OnBattery      bool
}

const (
	// ThermalCooldown 是退出高温区后的冷却缓冲时长：缓冲期内仍按高温对待（与 Pond 参考一致）。
	ThermalCooldown = 20 * time.Second
	// MaxIntervalMultiplier 是可选倍率上限（4x）。
	MaxIntervalMultiplier = 4.0
	// DefaultPollInterval 是默认采样轮询间隔。
	DefaultPollInterval = 5 * time.Second

	batteryMultiplier   = 2.5
	unfocusedMultiplier = 2.5
	fairMultiplier      = 2.0
)

// InThermalCooldown 报告样本是否处在退出高温后的 20 秒冷却缓冲内。
func (s Sample) InThermalCooldown(now time.Time) bool {
	if s.ReliefAt == nil {
		return false
	}
	return now.Sub(*s.ReliefAt) < ThermalCooldown
}

// HotPaused 报告样本是否应按高温处理：当前 serious/critical，或处于高温冷却缓冲内。
func (s Sample) HotPaused(now time.Time) bool {
	return s.Thermal.Hot() || s.InThermalCooldown(now)
}

// NextReliefAt 按热状态迁移推导新的冷却起点（与 Pond 参考实现一致）：
// 进入高温区清空冷却起点；退出高温区以当前时刻为新起点；已在冷却期内保持原起点；
// 冷却过期后返回 nil。
func NextReliefAt(prevRelief *time.Time, prevThermal, curThermal ThermalState, now time.Time) *time.Time {
	if curThermal.Hot() {
		return nil
	}
	if prevThermal.Hot() {
		t := now
		return &t
	}
	if prevRelief != nil && now.Sub(*prevRelief) < ThermalCooldown {
		return prevRelief
	}
	return nil
}

// Decide 把单个负载样本换算为节流决策（纯函数）：
//
//   - 高温（serious/critical 或 20 秒冷却缓冲内）：暂停后台任务并暂停动效；
//   - 内存压力 warning/critical：暂停后台任务；
//   - 窗口隐藏：暂停后台任务并暂停动效；失焦：暂停动效并计入 2.5x 倍率（不暂停后台，保刘海收容链路）；
//   - fair 热态：暂停动效并计入 2x 倍率（不单独暂停后台）；
//   - 倍率：电池供电 ×2.5、失焦 ×2.5、fair ×2，封顶 4x；
//   - 等级：PauseBackground 时为 paused；倍率 >1 时为 reduced；其余为 normal。
func Decide(s Sample, now time.Time) Decision {
	hot := s.HotPaused(now)
	motionPaused := s.Hidden || !s.Focused || s.Thermal == ThermalFair || hot
	pauseBackground := s.Hidden || hot || s.MemoryPressure.PressureHigh()

	multiplier := 1.0
	if s.OnBattery {
		multiplier *= batteryMultiplier
	}
	if !s.Focused {
		multiplier *= unfocusedMultiplier
	}
	if s.Thermal == ThermalFair {
		multiplier *= fairMultiplier
	}
	if multiplier > MaxIntervalMultiplier {
		multiplier = MaxIntervalMultiplier
	}

	level := LevelNormal
	switch {
	case pauseBackground:
		level = LevelPaused
	case multiplier > 1:
		level = LevelReduced
	}

	thermal := s.Thermal
	if thermal == "" {
		thermal = ThermalUnknown
	}
	memory := s.MemoryPressure
	if memory == "" {
		memory = MemoryNormal
	}
	return Decision{
		Level: level, IntervalMultiplier: multiplier,
		PauseBackground: pauseBackground, MotionPaused: motionPaused,
		Thermal: thermal, MemoryPressure: memory, OnBattery: s.OnBattery,
	}
}

// NormalDecision 是无样本信息时的安全决策（正常速率、不暂停），供未启动 Monitor 的路径兜底。
func NormalDecision() Decision {
	return Decision{
		Level: LevelNormal, IntervalMultiplier: 1,
		Thermal: ThermalUnknown, MemoryPressure: MemoryNormal,
	}
}
