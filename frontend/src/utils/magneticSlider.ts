// 磁吸滑杆纯逻辑（规格 020）：默认档附近 ±3% 行程吸附、指针位置换算、键盘步进；无 DOM 依赖可单测。

export interface MagneticRangeOptions {
  min: number
  max: number
  step?: number
  defaultValue?: number
}

export function clampRangeValue(value: number, min: number, max: number): number {
  if (!Number.isFinite(value)) return min
  return Math.min(max, Math.max(min, value))
}

/** 默认值定位百分比（刻度标记与填充条共用）。 */
export function percentForValue(value: number, min: number, max: number): number {
  if (max <= min) return 0
  return Math.round(((clampRangeValue(value, min, max) - min) / (max - min)) * 1000) / 10
}

/**
 * 磁吸吸附：值落入默认档 ±3% 行程（按量程计）时返回默认档本身。
 * 未配置默认档或量程非法时原样夹紧返回；吸附判定先于步进取整，避免步进把值推离吸附区。
 */
export function snapToDefaultValue(value: number, options: MagneticRangeOptions): number {
  const { min, max, defaultValue } = options
  const clamped = clampRangeValue(value, min, max)
  if (defaultValue === undefined || !Number.isFinite(defaultValue) || max <= min) return clamped
  const target = clampRangeValue(defaultValue, min, max)
  const tolerance = (max - min) * 0.03
  return Math.abs(clamped - target) <= tolerance ? target : clamped
}

function roundToStep(value: number, min: number, step: number): number {
  if (!Number.isFinite(step) || step <= 0) return value
  return min + Math.round((value - min) / step) * step
}

/** 指针横坐标换值：先按轨道比例换算，再吸附默认档，最后按步进取整并夹紧。 */
export function valueFromPointerX(
  clientX: number,
  trackLeft: number,
  trackWidth: number,
  options: MagneticRangeOptions,
): number {
  const { min, max, step } = options
  if (!Number.isFinite(trackWidth) || trackWidth <= 0 || max <= min) return clampRangeValue(min, min, max)
  const ratio = Math.min(1, Math.max(0, (clientX - trackLeft) / trackWidth))
  const raw = min + ratio * (max - min)
  const snapped = snapToDefaultValue(raw, options)
  return clampRangeValue(roundToStep(snapped, min, step ?? 0), min, max)
}

/** 键盘步进：方向 ±1，吸附在步进后判定，贴边不再越界。 */
export function stepSliderValue(value: number, direction: -1 | 1, options: MagneticRangeOptions): number {
  const { min, max } = options
  const step = options.step && options.step > 0 ? options.step : (max - min) / 100
  const next = clampRangeValue(value, min, max) + direction * step
  return snapToDefaultValue(next, options)
}

/** 判定当前值是否已精准卡稳在默认磁吸档位（供滑块刻度视觉高亮使用）。 */
export function isAtDefaultValue(value: number, options: MagneticRangeOptions): boolean {
  const { min, max, defaultValue } = options
  if (defaultValue === undefined || !Number.isFinite(defaultValue) || max <= min) return false
  const target = clampRangeValue(defaultValue, min, max)
  const eps = Math.max(1e-6, (options.step && options.step > 0 ? options.step : (max - min) / 1000) * 0.25)
  return Math.abs(clampRangeValue(value, min, max) - target) <= eps
}

/** 复制变形按钮保持时长（毫秒）：成功后短暂回显「已复制」再回位。 */
export const COPY_MORPH_HOLD_MS = 1800
