export interface MagneticRangeOptions { min: number; max: number; step?: number; defaultValue?: number }
export const COPY_MORPH_HOLD_MS = 1800
export const clampRangeValue = (v: number, min: number, max: number) => Number.isFinite(v) ? Math.min(max, Math.max(min, v)) : min
export const percentForValue = (v: number, min: number, max: number) => max <= min ? 0 : Math.round(((clampRangeValue(v, min, max) - min) / (max - min)) * 1000) / 10

export function snapToDefaultValue(value: number, options: MagneticRangeOptions): number {
  const { min, max, defaultValue } = options, clamped = clampRangeValue(value, min, max)
  if (defaultValue === undefined || !Number.isFinite(defaultValue) || max <= min) return clamped
  const target = clampRangeValue(defaultValue, min, max)
  return Math.abs(clamped - target) <= (max - min) * 0.03 ? target : clamped
}
export function valueFromPointerX(clientX: number, trackLeft: number, trackWidth: number, options: MagneticRangeOptions): number {
  const { min, max, step } = options
  if (!Number.isFinite(trackWidth) || trackWidth <= 0 || max <= min) return clampRangeValue(min, min, max)
  const raw = min + Math.min(1, Math.max(0, (clientX - trackLeft) / trackWidth)) * (max - min)
  const snapped = snapToDefaultValue(raw, options)
  const rounded = step && Number.isFinite(step) && step > 0 ? min + Math.round((snapped - min) / step) * step : snapped
  return clampRangeValue(rounded, min, max)
}
export function stepSliderValue(value: number, direction: -1 | 1, options: MagneticRangeOptions): number {
  const { min, max } = options, step = options.step && options.step > 0 ? options.step : (max - min) / 100
  return snapToDefaultValue(clampRangeValue(value, min, max) + direction * step, options)
}
export function isAtDefaultValue(value: number, options: MagneticRangeOptions): boolean {
  const { min, max, defaultValue } = options
  if (defaultValue === undefined || !Number.isFinite(defaultValue) || max <= min) return false
  const eps = Math.max(1e-6, (options.step && options.step > 0 ? options.step : (max - min) / 1000) * 0.25)
  return Math.abs(clampRangeValue(value, min, max) - clampRangeValue(defaultValue, min, max)) <= eps
}
