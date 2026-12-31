import type { ScreenshotRange } from '../types/ipc'

/** 截屏时间档位折算成 created_at 下界（Unix 毫秒，0 表示不限）；按本机日历计算今天/本周起点。 */
export function screenshotCutoffMs(range: ScreenshotRange, now: Date = new Date()): number {
  if (range === 'all') return 0
  const d = new Date(now.getTime())
  d.setHours(0, 0, 0, 0)
  if (range === 'week') d.setDate(d.getDate() - ((d.getDay() + 6) % 7))
  return d.getTime()
}

/** 「清理过期截屏」预览里的跳过说明：与后端 Skipped 计数一一对应，0 时不显示。 */
export function cleanupSkipNote(skipped: number): string {
  return skipped > 0 ? `已跳过 ${skipped} 项已标记/被引用的截屏` : ''
}
