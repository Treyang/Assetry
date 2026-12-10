//go:build !darwin

package pace

// 非 macOS 平台无系统采样来源：恒返回安全默认值（热状态未知、内存压力正常、非电池、聚焦可见），
// 节流决策据此保持正常速率，绝不误暂停后台任务。
func SampleSystem() Sample {
	return Sample{
		Thermal:        ThermalUnknown,
		MemoryPressure: MemoryNormal,
		Focused:        true,
	}
}
