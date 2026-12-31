import type { ScreenshotCleanupRuleDTO, ScreenshotRange } from '../types/ipc'

export const DEFAULT_CLEANUP_RULES: ScreenshotCleanupRuleDTO[] = [
  { id: 'preset-3m', label: '1 季度前', value: 3, unit: 'month' },
  { id: 'preset-6m', label: '6 个月前', value: 6, unit: 'month' },
  { id: 'preset-12m', label: '1 年前', value: 12, unit: 'month' },
]

/** 根据清理时长自动生成简洁易读的周期名称（例如 7 天 → 1 周前、30 天 → 1 个月前、365 天 → 1 年前、3 个月 → 1 季度前）。 */
export function formatCleanupRuleLabel(value: number, unit: 'day' | 'month'): string {
  const val = Math.max(1, Math.round(Number(value) || 1))
  if (unit === 'day') {
    if (val % 365 === 0) return `${val / 365} 年前`
    if (val % 360 === 0) return `${val / 360} 年前`
    if (val === 90) return '1 季度前'
    if (val % 30 === 0) return `${val / 30} 个月前`
    if (val % 7 === 0) return `${val / 7} 周前`
    return `${val} 天前`
  }
  if (val % 12 === 0) return `${val / 12} 年前`
  if (val === 3) return '1 季度前'
  return `${val} 个月前`
}

/** 截屏时间档位折算成 created_at 下界（Unix 毫秒，0 表示不限）；按本机日历计算今天/本周起点。 */
export function screenshotCutoffMs(range: ScreenshotRange, now: Date = new Date()): number {
  if (range === 'all') return 0
  const d = new Date(now.getTime())
  d.setHours(0, 0, 0, 0)
  if (range === 'week') d.setDate(d.getDate() - ((d.getDay() + 6) % 7))
  return d.getTime()
}

/** 清理档位标签折算成 created_at 上界（Unix 毫秒）。 */
export function cleanupRuleCutoffMs(rule: Pick<ScreenshotCleanupRuleDTO, 'value' | 'unit'>, now: Date = new Date()): number {
  const d = new Date(now.getTime())
  const val = Math.max(1, Math.round(rule.value || 1))
  if (rule.unit === 'day') d.setDate(d.getDate() - val)
  else d.setMonth(d.getMonth() - val)
  return d.getTime()
}

/** 「清理」预览里的跳过说明：与后端 Skipped 计数一一对应，0 时不显示。 */
export function cleanupSkipNote(skipped: number): string {
  return skipped > 0 ? `已跳过 ${skipped} 项已标记/被引用的截屏` : ''
}
