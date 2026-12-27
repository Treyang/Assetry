export interface VirtualItem { id: string; x: number; y: number; width: number; height: number }
export interface ScrollAnchor { id: string; deltaY: number }
export type NavDirection = 'ArrowUp' | 'ArrowDown' | 'ArrowLeft' | 'ArrowRight'
export const VIRTUAL_BUFFER_PX = 600, SCROLL_BAND_STEP_PX = 150
/** 画廊与信息流收紧后的虚拟渲染缓冲区与 DOM 上限，控制 WebKit 离屏解码位图内存。 */
export const GALLERY_VIRTUAL_BUFFER_PX = 400, GALLERY_MAX_RENDERED_NODES = 160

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
export function firstIndexWithEndGreaterThan(items: readonly VirtualItem[], from: number): number {
  let lo = 0, hi = items.length
  while (lo < hi) { const mid = (lo + hi) >> 1; if (items[mid].y + items[mid].height > from) hi = mid; else lo = mid + 1 }
  return lo
}
export function firstIndexWithStartAtLeast(items: readonly VirtualItem[], y: number): number {
  let lo = 0, hi = items.length
  while (lo < hi) { const mid = (lo + hi) >> 1; if (items[mid].y >= y) hi = mid; else lo = mid + 1 }
  return lo
}
export function firstIndexWithStartAfter(items: readonly VirtualItem[], to: number): number {
  let lo = 0, hi = items.length
  while (lo < hi) { const mid = (lo + hi) >> 1; if (items[mid].y <= to) lo = mid + 1; else hi = mid }
  return lo
}
export function lastIndexWithEndAtMost(items: readonly VirtualItem[], y: number): number {
  let lo = 0, hi = items.length
  while (lo < hi) { const mid = (lo + hi) >> 1; if (items[mid].y + items[mid].height <= y) lo = mid + 1; else hi = mid }
  return lo - 1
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
/** 按列二分定位顶部锚点：O(C * log(N/C))，10,000 张卡片下微秒级完成。 */
export function findTopAnchorInColumns(columns: readonly (readonly VirtualItem[])[], scrollTop: number): ScrollAnchor | null {
  let best: VirtualItem | null = null
  for (const col of columns) {
    if (!col.length) continue
    const idx = firstIndexWithEndGreaterThan(col, scrollTop)
    if (idx >= col.length) continue
    const item = col[idx]
    if (!best || item.y < best.y || (item.y === best.y && item.x < best.x)) best = item
  }
  return best ? { id: best.id, deltaY: best.y - scrollTop } : null
}
export function findTopAnchor(items: readonly VirtualItem[], scrollTop: number, columns?: readonly (readonly VirtualItem[])[]): ScrollAnchor | null {
  if (columns && columns.length) return findTopAnchorInColumns(columns, scrollTop)
  let best: VirtualItem | null = null
  for (const item of items) {
    if (item.y + item.height <= scrollTop) continue
    if (!best || item.y < best.y || (item.y === best.y && item.x < best.x)) best = item
  }
  return best ? { id: best.id, deltaY: best.y - scrollTop } : null
}
export function anchorScrollTop(items: readonly VirtualItem[], anchor: ScrollAnchor, byId?: ReadonlyMap<string, VirtualItem>): number | null {
  const item = byId ? byId.get(anchor.id) : items.find((e) => e.id === anchor.id)
  return item ? Math.max(0, item.y - anchor.deltaY) : null
}

/**
 * 基于按列有序布局的 O(C * log(N/C)) 空间方向键导航：
 * 每列仅通过二分取局部候选，避免 10,000 条目下 O(N log N) 全量扫描排序。
 */
export function findNextInColumns(columns: readonly (readonly VirtualItem[])[], current: VirtualItem | null, dir: NavDirection): string | null {
  if (!columns.length) return null
  if (!current) {
    let first: VirtualItem | null = null
    for (const col of columns) {
      if (col.length && (!first || col[0].y < first.y || (col[0].y === first.y && col[0].x < first.x))) first = col[0]
    }
    return first?.id ?? null
  }
  const curR = current.x + current.width, curB = current.y + current.height
  const curCx = current.x + current.width / 2, curCy = current.y + current.height / 2
  let bestAlignedId: string | null = null, bestAlignedGap = Number.POSITIVE_INFINITY, bestAlignedOffset = Number.POSITIVE_INFINITY
  let bestAnyId: string | null = null, bestAnyScore = Number.POSITIVE_INFINITY

  const consider = (it: VirtualItem) => {
    if (it.id === current.id) return
    const r = it.x + it.width, b = it.y + it.height
    let gap = -1, aligned = false, offset = 0
    if (dir === 'ArrowRight' && it.x >= curR - 1) { gap = it.x - curR; aligned = b > current.y && it.y < curB; offset = Math.abs(it.y + it.height / 2 - curCy) }
    else if (dir === 'ArrowLeft' && r <= current.x + 1) { gap = current.x - r; aligned = b > current.y && it.y < curB; offset = Math.abs(it.y + it.height / 2 - curCy) }
    else if (dir === 'ArrowDown' && it.y >= curB - 1) { gap = it.y - curB; aligned = r > current.x && it.x < curR; offset = Math.abs(it.x + it.width / 2 - curCx) }
    else if (dir === 'ArrowUp' && b <= current.y + 1) { gap = current.y - b; aligned = r > current.x && it.x < curR; offset = Math.abs(it.x + it.width / 2 - curCx) }
    if (gap < 0) return
    if (aligned) {
      if (gap < bestAlignedGap || (gap === bestAlignedGap && offset < bestAlignedOffset)) {
        bestAlignedId = it.id; bestAlignedGap = gap; bestAlignedOffset = offset
      }
    } else {
      const score = gap + 2.4 * offset
      if (score < bestAnyScore) { bestAnyId = it.id; bestAnyScore = score }
    }
  }

  for (const col of columns) {
    const len = col.length
    if (!len) continue
    if (dir === 'ArrowDown') {
      const idx = firstIndexWithStartAtLeast(col, curB - 1)
      if (idx < len) {
        const rowY = col[idx].y
        // 检查该列命中行（对 justified 单列多卡片行会遍历该行所有同 y 卡片）
        for (let i = idx; i < len && col[i].y === rowY; i++) consider(col[i])
      }
    } else if (dir === 'ArrowUp') {
      const idx = lastIndexWithEndAtMost(col, current.y + 1)
      if (idx >= 0) {
        const rowY = col[idx].y
        for (let i = idx; i >= 0 && col[i].y === rowY; i--) consider(col[i])
      }
    } else {
      // ArrowLeft / ArrowRight：二分取与 [cur.y, curB] 纵轴重叠区间，并向前后各扩展完整相邻行（兼容 justified 末行不足整行）
      const { start, end } = visibleRangeInColumn(col, current.y, curB)
      let from = Math.max(0, start - 1)
      if (from > 0) {
        const prevRowY = col[from].y
        while (from > 0 && col[from - 1].y === prevRowY) from--
      }
      let to = Math.min(len, end + 1)
      if (to > end && to < len) {
        const nextRowY = col[to - 1].y
        while (to < len && col[to].y === nextRowY) to++
      }
      for (let i = from; i < to; i++) consider(col[i])
    }
  }

  return bestAlignedId ?? bestAnyId
}
