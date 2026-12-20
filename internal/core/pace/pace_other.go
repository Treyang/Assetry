//go:build !darwin

package pace

func SampleSystem() Sample {
	return Sample{Thermal: ThermalUnknown, MemoryPressure: MemoryNormal, Focused: true}
}
