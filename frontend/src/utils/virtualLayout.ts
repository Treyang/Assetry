// 自适应虚拟挂载与按列二分查找（017 M1-A3）：纯函数，无 Vue/DOM 依赖，可用 node --test 直测。
// 约束：每列卡片按 y 单调递增且同列下一卡 y >= 上一卡 y + height（gap >= 0），
// 因此同列的 y 与 y+height 均单调，二分查找成立。

export interface VirtualItem {
  id: string
  x: number
  y: number
  width: number
  height: number
}

export interface ScrollAnchor {
  id: string
  /** 锚点卡片顶边相对当前滚动顶的偏移（item.y - scrollTop，通常 <= 0）。 */
  deltaY: number
}

export const VIRTUAL_BUFFER_PX = 600
export const SCROLL_BAND_STEP_PX = 150

/**
 * 将连续滚动偏移按固定步长量化分档（默认 150px < VIRTUAL_BUFFER_PX=600）：
 * 同档内不触发可见区重算，且任意 scrollTop 相对上下缓冲区仍留出 >= (buffer - step) = 450px 防露白。
 */
export function scrollBand(scrollTop: number, step = SCROLL_BAND_STEP_PX): number {
  if (!Number.isFinite(scrollTop) || scrollTop <= 0) return 0
  const safeStep = Number.isFinite(step) && step > 0 ? step : SCROLL_BAND_STEP_PX
  return Math.floor(scrollTop / safeStep) * safeStep
}

export function clamp(value: number, min: number, max: number): number {
  return Math.min(max, Math.max(min, value))
}

/**
 * 自适应挂载上限：maxNodes = clamp(ceil((viewportH + 2*buffer) / minCardH) * columns * 1.5, 40, 400)。
 * 4K 宽屏多列时按列数与卡片高度同步放大，最高封顶 400 防 DOM 爆炸。
 */
export function computeMaxNodes(options: {
  viewportH: number
  minCardH: number
  columns: number
  buffer?: number
}): number {
  const buffer = options.buffer ?? VIRTUAL_BUFFER_PX
  const viewportH = Math.max(0, options.viewportH || 0)
  const minCardH = Math.max(1, options.minCardH || 1)
  const columns = Math.max(1, Math.floor(options.columns || 1))
  const rowsInView = Math.ceil((viewportH + 2 * buffer) / minCardH)
  return clamp(Math.ceil(rowsInView * columns * 1.5), 40, 400)
}

/** 首个满足 y + height >= from 的下标（该列 end 单调递增，故二分成立）。 */
export function firstIndexWithEndAtLeast(items: readonly VirtualItem[], from: number): number {
  let lo = 0
  let hi = items.length
  while (lo < hi) {
    const mid = (lo + hi) >> 1
    if (items[mid].y + items[mid].height >= from) hi = mid
    else lo = mid + 1
  }
  return lo
}

/** 首个满足 y > to 的下标（该列 y 单调递增）。 */
export function firstIndexWithStartAfter(items: readonly VirtualItem[], to: number): number {
  let lo = 0
  let hi = items.length
  while (lo < hi) {
    const mid = (lo + hi) >> 1
    if (items[mid].y <= to) lo = mid + 1
    else hi = mid
  }
  return lo
}

/** 单列可见区间 [start, end)：end 为排他下标。与暴力过滤 (y+height >= from && y <= to) 等价。 */
export function visibleRangeInColumn(
  items: readonly VirtualItem[],
  from: number,
  to: number,
): { start: number; end: number } {
  const start = firstIndexWithEndAtLeast(items, from)
  const end = Math.max(start, firstIndexWithStartAfter(items, to))
  return { start, end: Math.min(end, items.length) }
}

/**
 * 多列合并可见区：逐列二分定位后合并，按 (y, x) 排序截断至 maxNodes。
 * 复杂度 O(columns * log N + V log V)，V 为可见候选数。
 */
export function collectVisible<T extends VirtualItem>(
  columns: readonly (readonly T[])[],
  from: number,
  to: number,
  maxNodes: number,
): T[] {
  const merged: T[] = []
  for (const column of columns) {
    const { start, end } = visibleRangeInColumn(column, from, to)
    for (let i = start; i < end; i++) merged.push(column[i])
  }
  merged.sort((a, b) => a.y - b.y || a.x - b.x)
  const limit = Math.max(0, Math.floor(maxNodes))
  return limit > 0 && merged.length > limit ? merged.slice(0, limit) : merged
}

/** 按列分组：colOf 给出每项列号；组内保持入参顺序（即 y 递增序）。 */
export function groupByColumn<T extends VirtualItem>(
  items: readonly T[],
  colOf: (item: T) => number,
  columnCount: number,
): T[][] {
  const columns: T[][] = Array.from({ length: Math.max(1, columnCount) }, () => [])
  for (const item of items) {
    const col = clamp(Math.floor(colOf(item)), 0, columns.length - 1)
    columns[col].push(item)
  }
  return columns
}

/** 当前滚动顶第一个（y 最小）仍部分可见的卡片锚点；无则 null。 */
export function findTopAnchor(items: readonly VirtualItem[], scrollTop: number): ScrollAnchor | null {
  let best: VirtualItem | null = null
  for (const item of items) {
    if (item.y + item.height <= scrollTop) continue
    if (!best || item.y < best.y || (item.y === best.y && item.x < best.x)) best = item
  }
  return best ? { id: best.id, deltaY: best.y - scrollTop } : null
}

/** 锚点还原后的目标 scrollTop；锚点已不存在时返回 null（调用方应保持原滚动位置）。 */
export function anchorScrollTop(items: readonly VirtualItem[], anchor: ScrollAnchor): number | null {
  const item = items.find((entry) => entry.id === anchor.id)
  if (!item) return null
  return Math.max(0, item.y - anchor.deltaY)
}
