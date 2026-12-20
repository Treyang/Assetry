package pace

import (
	"cmp"
	"time"
)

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
	return Decision{
		Level: pick(pauseBg, LevelPaused, pick(mult > 1, LevelReduced, LevelNormal)), IntervalMultiplier: mult,
		PauseBackground: pauseBg, MotionPaused: motionPaused,
		Thermal: cmp.Or(s.Thermal, ThermalUnknown), MemoryPressure: cmp.Or(s.MemoryPressure, MemoryNormal), OnBattery: s.OnBattery,
	}
}
func NormalDecision() Decision {
	return Decision{Level: LevelNormal, IntervalMultiplier: 1, Thermal: ThermalUnknown, MemoryPressure: MemoryNormal}
}
