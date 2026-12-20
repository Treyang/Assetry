export interface VirtualItem { id: string; x: number; y: number; width: number; height: number }
export interface ScrollAnchor { id: string; deltaY: number }
export const VIRTUAL_BUFFER_PX = 600, SCROLL_BAND_STEP_PX = 150

export const clamp = (v: number, min: number, max: number) => Math.min(max, Math.max(min, v))
export function scrollBand(scrollTop: number, step = SCROLL_BAND_STEP_PX): number {
  if (!Number.isFinite(scrollTop) || scrollTop <= 0) return 0
  const s = Number.isFinite(step) && step > 0 ? step : SCROLL_BAND_STEP_PX
  return Math.floor(scrollTop / s) * s
}
export function computeMaxNodes(opts: { viewportH: number; minCardH: number; columns: number; buffer?: number }): number {
  const rows = Math.ceil((Math.max(0, opts.viewportH || 0) + 2 * (opts.buffer ?? VIRTUAL_BUFFER_PX)) / Math.max(1, opts.minCardH || 1))
  return clamp(Math.ceil(rows * Math.max(1, Math.floor(opts.columns || 1)) * 1.5), 40, 400)
}
export function firstIndexWithEndAtLeast(items: readonly VirtualItem[], from: number): number {
  let lo = 0, hi = items.length
  while (lo < hi) { const mid = (lo + hi) >> 1; if (items[mid].y + items[mid].height >= from) hi = mid; else lo = mid + 1 }
  return lo
}
export function firstIndexWithStartAfter(items: readonly VirtualItem[], to: number): number {
  let lo = 0, hi = items.length
  while (lo < hi) { const mid = (lo + hi) >> 1; if (items[mid].y <= to) lo = mid + 1; else hi = mid }
  return lo
}
export function visibleRangeInColumn(items: readonly VirtualItem[], from: number, to: number) {
  const start = firstIndexWithEndAtLeast(items, from)
  return { start, end: Math.min(Math.max(start, firstIndexWithStartAfter(items, to)), items.length) }
}
export function collectVisible<T extends VirtualItem>(columns: readonly (readonly T[])[], from: number, to: number, maxNodes: number): T[] {
  const merged: T[] = []
  for (const col of columns) { const { start, end } = visibleRangeInColumn(col, from, to); for (let i = start; i < end; i++) merged.push(col[i]) }
  merged.sort((a, b) => a.y - b.y || a.x - b.x)
  const limit = Math.max(0, Math.floor(maxNodes))
  return limit > 0 && merged.length > limit ? merged.slice(0, limit) : merged
}
export function groupByColumn<T extends VirtualItem>(items: readonly T[], colOf: (item: T) => number, columnCount: number): T[][] {
  const cols: T[][] = Array.from({ length: Math.max(1, columnCount) }, () => [])
  for (const item of items) cols[clamp(Math.floor(colOf(item)), 0, cols.length - 1)].push(item)
  return cols
}
export function findTopAnchor(items: readonly VirtualItem[], scrollTop: number): ScrollAnchor | null {
  let best: VirtualItem | null = null
  for (const item of items) {
    if (item.y + item.height <= scrollTop) continue
    if (!best || item.y < best.y || (item.y === best.y && item.x < best.x)) best = item
  }
  return best ? { id: best.id, deltaY: best.y - scrollTop } : null
}
export const anchorScrollTop = (items: readonly VirtualItem[], anchor: ScrollAnchor): number | null => {
  const item = items.find((e) => e.id === anchor.id)
  return item ? Math.max(0, item.y - anchor.deltaY) : null
}
