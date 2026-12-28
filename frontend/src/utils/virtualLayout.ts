export interface VirtualItem { id: string; x: number; y: number; width: number; height: number }
export interface ScrollAnchor { id: string; deltaY: number }
export type NavDirection = 'ArrowUp' | 'ArrowDown' | 'ArrowLeft' | 'ArrowRight'
export const VIRTUAL_BUFFER_PX = 600, SCROLL_BAND_STEP_PX = 150
/** 画廊与信息流收紧后的虚拟渲染缓冲区与 DOM 上限，控制 WebKit 离屏解码位图内存。 */
export const GALLERY_VIRTUAL_BUFFER_PX = 400, GALLERY_MAX_RENDERED_NODES = 160

export const clamp = (v: number, min: number, max: number) => (v < min ? min : v > max ? max : v)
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
  const start = firstIndexWithEndAtLeast(items, from), end = firstIndexWithStartAfter(items, to)
  return { start, end: end < start ? start : end > items.length ? items.length : end }
}

let mergeCursors = new Int32Array(16), mergeEnds = new Int32Array(16)

/** 多列有序 k-way 归并：每列本身按 y 递增，直接截断到 maxNodes，零全量排序开销。 */
export function collectVisible<T extends VirtualItem>(columns: readonly (readonly T[])[], from: number, to: number, maxNodes: number): T[] {
  const colCount = columns.length
  if (colCount === 0) return []
  const limit = maxNodes > 0 ? Math.floor(maxNodes) : 0
  if (colCount === 1) {
    const col = columns[0], start = firstIndexWithEndAtLeast(col, from)
    let end = firstIndexWithStartAfter(col, to)
    if (end <= start) return []
    if (limit > 0 && end - start > limit) end = start + limit
    return col.slice(start, end)
  }
  if (colCount > mergeCursors.length) { mergeCursors = new Int32Array(colCount); mergeEnds = new Int32Array(colCount) }
  let total = 0
  for (let c = 0; c < colCount; c++) {
    const col = columns[c], s = firstIndexWithEndAtLeast(col, from), e = firstIndexWithStartAfter(col, to)
    mergeCursors[c] = s; mergeEnds[c] = e > s ? e : s
    if (e > s) total += e - s
  }
  if (total === 0) return []
  const outLen = limit > 0 && total > limit ? limit : total, out = new Array<T>(outLen)
  for (let k = 0; k < outLen; k++) {
    let bestCol = -1, bestY = Infinity, bestX = Infinity
    for (let c = 0; c < colCount; c++) {
      const idx = mergeCursors[c]
      if (idx >= mergeEnds[c]) continue
      const item = columns[c][idx]
      if (item.y < bestY || (item.y === bestY && item.x < bestX)) { bestY = item.y; bestX = item.x; bestCol = c }
    }
    const idx = mergeCursors[bestCol]
    out[k] = columns[bestCol][idx]; mergeCursors[bestCol] = idx + 1
  }
  return out
}

export function groupByColumn<T extends VirtualItem>(items: readonly T[], colOf: (item: T) => number, columnCount: number): T[][] {
  const n = Math.max(1, columnCount), cols: T[][] = new Array(n)
  for (let c = 0; c < n; c++) cols[c] = []
  for (let i = 0; i < items.length; i++) cols[clamp(Math.floor(colOf(items[i])), 0, n - 1)].push(items[i])
  return cols
}

/** 按列二分定位顶部锚点：O(C * log(N/C))，10,000 张卡片下微秒级完成。 */
export function findTopAnchorInColumns(columns: readonly (readonly VirtualItem[])[], scrollTop: number): ScrollAnchor | null {
  let best: VirtualItem | null = null
  for (let c = 0; c < columns.length; c++) {
    const col = columns[c]; if (!col.length) continue
    const idx = firstIndexWithEndGreaterThan(col, scrollTop)
    if (idx < col.length) { const item = col[idx]; if (!best || item.y < best.y || (item.y === best.y && item.x < best.x)) best = item }
  }
  return best ? { id: best.id, deltaY: best.y - scrollTop } : null
}
export function findTopAnchor(items: readonly VirtualItem[], scrollTop: number, columns?: readonly (readonly VirtualItem[])[]): ScrollAnchor | null {
  if (columns?.length) return findTopAnchorInColumns(columns, scrollTop)
  let best: VirtualItem | null = null
  for (let i = 0; i < items.length; i++) {
    const item = items[i]
    if (item.y + item.height > scrollTop && (!best || item.y < best.y || (item.y === best.y && item.x < best.x))) best = item
  }
  return best ? { id: best.id, deltaY: best.y - scrollTop } : null
}
export function anchorScrollTop(items: readonly VirtualItem[], anchor: ScrollAnchor, byId?: ReadonlyMap<string, VirtualItem>): number | null {
  let item = byId?.get(anchor.id)
  if (!item) { for (let i = 0; i < items.length; i++) if (items[i].id === anchor.id) { item = items[i]; break } }
  return item ? Math.max(0, item.y - anchor.deltaY) : null
}
/** 基于按列有序布局的 O(C * log(N/C)) 空间方向键导航。 */
export function findNextInColumns(columns: readonly (readonly VirtualItem[])[], current: VirtualItem | null, dir: NavDirection): string | null {
  if (!columns.length) return null
  if (!current) {
    let first: VirtualItem | null = null
    for (let c = 0; c < columns.length; c++) {
      const col = columns[c]
      if (col.length && (!first || col[0].y < first.y || (col[0].y === first.y && col[0].x < first.x))) first = col[0]
    }
    return first?.id ?? null
  }
  const curR = current.x + current.width, curB = current.y + current.height, curCx = current.x + current.width / 2, curCy = current.y + current.height / 2
  let bestAlignedId: string | null = null, bestAlignedGap = Infinity, bestAlignedOffset = Infinity, bestAnyId: string | null = null, bestAnyScore = Infinity
  const consider = (it: VirtualItem) => {
    if (it.id === current.id) return
    const r = it.x + it.width, b = it.y + it.height
    let gap = -1, aligned = false, offset = 0
    if (dir === 'ArrowRight' && it.x >= curR - 1) { gap = it.x - curR; aligned = b > current.y && it.y < curB; offset = Math.abs(it.y + it.height / 2 - curCy) }
    else if (dir === 'ArrowLeft' && r <= current.x + 1) { gap = current.x - r; aligned = b > current.y && it.y < curB; offset = Math.abs(it.y + it.height / 2 - curCy) }
    else if (dir === 'ArrowDown' && it.y >= curB - 1) { gap = it.y - curB; aligned = r > current.x && it.x < curR; offset = Math.abs(it.x + it.width / 2 - curCx) }
    else if (dir === 'ArrowUp' && b <= current.y + 1) { gap = current.y - b; aligned = r > current.x && it.x < curR; offset = Math.abs(it.x + it.width / 2 - curCx) }
    if (gap < 0) return
    if (aligned) { if (gap < bestAlignedGap || (gap === bestAlignedGap && offset < bestAlignedOffset)) { bestAlignedId = it.id; bestAlignedGap = gap; bestAlignedOffset = offset } }
    else { const score = gap + 2.4 * offset; if (score < bestAnyScore) { bestAnyId = it.id; bestAnyScore = score } }
  }
  for (let c = 0; c < columns.length; c++) {
    const col = columns[c], len = col.length; if (!len) continue
    if (dir === 'ArrowDown') {
      const idx = firstIndexWithStartAtLeast(col, curB - 1)
      if (idx < len) { const rowY = col[idx].y; for (let i = idx; i < len && col[i].y === rowY; i++) consider(col[i]) }
    } else if (dir === 'ArrowUp') {
      const idx = lastIndexWithEndAtMost(col, current.y + 1)
      if (idx >= 0) { const rowY = col[idx].y; for (let i = idx; i >= 0 && col[i].y === rowY; i--) consider(col[i]) }
    } else {
      const { start, end } = visibleRangeInColumn(col, current.y, curB)
      let from = Math.max(0, start - 1); if (from > 0) { const prevY = col[from].y; while (from > 0 && col[from - 1].y === prevY) from-- }
      let to = Math.min(len, end + 1); if (to > end && to < len) { const nextY = col[to - 1].y; while (to < len && col[to].y === nextY) to++ }
      for (let i = from; i < to; i++) consider(col[i])
    }
  }
  return bestAlignedId ?? bestAnyId
}
