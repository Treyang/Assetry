// 018 M1a 四视图画廊布局纯函数：瀑布流 / 等格 / 等高 / 列表。
// 无 Vue/DOM 依赖；输出列结构兼容 virtualLayout.collectVisible 的按列二分可见区。

import type { GridViewMode } from '../types/ipc'

export interface LayoutInputItem {
  id: string
  /** 原始宽高比（width/height）；非法值由调用方先归一。 */
  aspectRatio: number
  hasMedia: boolean
}

export interface LayoutOptions {
  mode: GridViewMode
  viewportWidth: number
  /** 密度 0–1：0 更紧凑（更多列/更矮行），1 更宽松。 */
  density: number
  showCardTitles: boolean
  /** 上一帧列数（拖拽迟滞用，020）：传入后列数变化需越过迟滞带，避免临界宽度反复跳列。 */
  prevColumnCount?: number
}

export interface PositionedItem<T extends LayoutInputItem = LayoutInputItem> {
  item: T
  id: string
  x: number
  y: number
  width: number
  height: number
  column: number
}

export interface GalleryLayout<T extends LayoutInputItem = LayoutInputItem> {
  items: PositionedItem<T>[]
  columns: PositionedItem<T>[][]
  columnCount: number
  minCardHeight: number
  canvasHeight: number
}

export const GALLERY_PAD = 20
export const GALLERY_GAP = 16
export const CARD_TITLE_HEIGHT = 56
/** 密度映射的最小列宽区间（紧凑 168px ↔ 宽松 264px）。 */
export const MIN_COLUMN_WIDTH = 168
export const MAX_COLUMN_WIDTH = 264

export function clampDensity(value: number): number {
  if (!Number.isFinite(value)) return 0.5
  return Math.min(1, Math.max(0, value))
}

/** 目标列宽：密度越大列越宽（列数越少）。 */
export function targetColumnWidth(density: number): number {
  return MIN_COLUMN_WIDTH + (MAX_COLUMN_WIDTH - MIN_COLUMN_WIDTH) * clampDensity(density)
}

export function columnCountForWidth(width: number, density: number): number {
  const usable = Math.max(0, width - GALLERY_PAD * 2)
  const target = targetColumnWidth(density)
  return Math.max(1, Math.min(8, Math.floor((usable + GALLERY_GAP) / target)))
}

/** 列数迟滞带（px）：增列或减列都要比临界宽度多走 24px 才生效，拖拽窗口时不反复跳列。 */
export const COLUMN_HYSTERESIS_PX = 24

/** 带迟滞的列数：无上一帧时同 columnCountForWidth；有上一帧时在 ±24px 带内保持旧列数。 */
export function columnCountForWidthStable(width: number, density: number, prev: number): number {
  const raw = columnCountForWidth(width, density)
  const previous = Math.floor(prev)
  if (!Number.isFinite(previous) || previous < 1 || raw === previous) return raw
  const usable = Math.max(0, width - GALLERY_PAD * 2)
  const target = targetColumnWidth(density)
  if (raw > previous) {
    // 增列临界：usable ≥ n·target − gap；迟滞要求再多走 hysteresis。
    return usable >= (raw) * target - GALLERY_GAP + COLUMN_HYSTERESIS_PX ? raw : previous
  }
  // 减列临界：usable < prev·target − gap；迟滞要求低于临界 hysteresis 才生效。
  return usable < previous * target - GALLERY_GAP - COLUMN_HYSTERESIS_PX ? raw : previous
}

/** 卡片正文（标题/元信息）高度；隐藏标题时收为 0。 */
export function titleBlockHeight(options: Pick<LayoutOptions, 'showCardTitles' | 'mode'>): number {
  if (options.mode === 'list') return 0
  return options.showCardTitles ? CARD_TITLE_HEIGHT : 0
}

function safeRatio(item: LayoutInputItem): number {
  const ratio = item.aspectRatio
  if (!Number.isFinite(ratio) || ratio <= 0) return 4 / 3
  return Math.min(2.4, Math.max(0.5, ratio))
}

/**
 * 瀑布流（masonry）：定宽不定高，逐卡放入当前最矮列。
 * 等格（grid）：定宽且媒体区正方形，所有卡同高，行优先顺序摆放。
 * 等高（justified）：按行贪心分组，行内按宽高比分配宽度，使行高一致且铺满整行。
 * 列表（list）：单列横向卡片，固定行高。
 */
export function layoutGallery<T extends LayoutInputItem>(items: readonly T[], options: LayoutOptions): GalleryLayout<T> {
  const { mode } = options
  if (mode === 'list') return layoutList(items, options)
  if (mode === 'justified') return layoutJustified(items, options)
  return layoutColumns(items, options)
}

function layoutColumns<T extends LayoutInputItem>(items: readonly T[], options: LayoutOptions): GalleryLayout<T> {
  const width = Math.max(120, Math.floor(options.viewportWidth))
  const columnCount = options.prevColumnCount && options.prevColumnCount >= 1
    ? columnCountForWidthStable(width, options.density, options.prevColumnCount)
    : columnCountForWidth(width, options.density)
  const gap = GALLERY_GAP
  const pad = GALLERY_PAD
  // 卡宽向下取整锁定整数像素（020）：分数卡宽在不同 x 偏移上会被浏览器取整成 ±1px，
  // 表现为同行卡片宽窄不一、边框发虚；取整后余量 < 列数 px，靠右自然留白不可察觉。
  const cardWidth = Math.max(1, Math.floor((width - pad * 2 - gap * (columnCount - 1)) / columnCount))
  const titleHeight = titleBlockHeight(options)
  const bottoms = new Array<number>(columnCount).fill(0)
  const columns: PositionedItem<T>[][] = Array.from({ length: columnCount }, () => [])
  const len = items.length
  const out = new Array<PositionedItem<T>>(len)
  const isGrid = options.mode === 'grid'
  let minCardHeight = Number.POSITIVE_INFINITY
  for (let index = 0; index < len; index++) {
    const item = items[index]
    const mediaHeight = isGrid
      ? cardWidth
      : Math.round(item.hasMedia ? cardWidth / safeRatio(item) : 132)
    const height = mediaHeight + titleHeight
    let column = 0
    if (isGrid) {
      column = index % columnCount
    } else {
      let minBottom = bottoms[0]
      for (let c = 1; c < columnCount; c++) {
        if (bottoms[c] < minBottom) {
          minBottom = bottoms[c]
          column = c
        }
      }
    }
    const positioned: PositionedItem<T> = {
      item, id: item.id,
      x: pad + column * (cardWidth + gap),
      y: bottoms[column],
      width: cardWidth, height, column,
    }
    bottoms[column] += height + gap
    columns[column].push(positioned)
    out[index] = positioned
    if (height < minCardHeight) minCardHeight = height
  }
  let maxBottom = 0
  for (let c = 0; c < columnCount; c++) {
    if (bottoms[c] > maxBottom) maxBottom = bottoms[c]
  }
  return {
    items: out, columns, columnCount,
    minCardHeight: Number.isFinite(minCardHeight) ? minCardHeight : 160,
    canvasHeight: maxBottom + GALLERY_PAD,
  }
}

function layoutJustified<T extends LayoutInputItem>(items: readonly T[], options: LayoutOptions): GalleryLayout<T> {
  const width = Math.max(120, Math.floor(options.viewportWidth))
  const pad = GALLERY_PAD
  const gap = GALLERY_GAP
  const titleHeight = titleBlockHeight(options)
  const usable = width - pad * 2
  const targetRowHeight = 220 - clampDensity(options.density) * 80 // 紧凑 140 ↔ 宽松 220
  const out: PositionedItem<T>[] = []
  const columns: PositionedItem<T>[][] = [[]]
  let minCardHeight = Number.POSITIVE_INFINITY
  let y = 0
  let row: T[] = []
  let rowRatioSum = 0

  const flushRow = (isLast: boolean) => {
    if (!row.length) return
    const gapTotal = gap * (row.length - 1)
    // 理想行高：按宽高比总和铺满整行；末行左对齐不拉伸。整数锁定（020）：行高与卡宽
    // 全部取整，非末行用累计取整精确铺满（每卡宽差至多 1px 属填充算法本身，不是错位）。
    let idealRowHeight = (usable - gapTotal) / rowRatioSum
    if (isLast) idealRowHeight = Math.min(idealRowHeight, targetRowHeight * 1.2)
    const rowHeight = Math.max(80, Math.floor(idealRowHeight))
    const fillWidth = isLast ? null : usable - gapTotal
    let cursor = 0 // 已分配累计理想宽度（不含间距）
    let roundedCursor = 0 // 累计取整后的实际右界，下一卡从此处接续
    row.forEach((item, index) => {
      const ideal = fillWidth !== null
        ? fillWidth * (safeRatio(item) / rowRatioSum)
        : rowHeight * safeRatio(item)
      cursor += ideal
      const nextRounded = Math.round(cursor)
      const cardWidth = Math.max(1, nextRounded - roundedCursor)
      const x = pad + roundedCursor + gap * index
      const height = rowHeight + titleHeight
      const positioned: PositionedItem<T> = { item, id: item.id, x, y, width: cardWidth, height, column: 0 }
      out.push(positioned)
      columns[0].push(positioned)
      if (height < minCardHeight) minCardHeight = height
      roundedCursor = nextRounded
    })
    y += rowHeight + titleHeight + gap
    row = []
    rowRatioSum = 0
  }

  for (const item of items) {
    const ratio = safeRatio(item)
    row.push(item)
    rowRatioSum += ratio
    if ((usable - gap * (row.length - 1)) / rowRatioSum <= targetRowHeight) flushRow(false)
  }
  flushRow(true)
  return {
    items: out, columns, columnCount: 1,
    minCardHeight: Number.isFinite(minCardHeight) ? minCardHeight : 160,
    canvasHeight: y + GALLERY_PAD,
  }
}

export const LIST_ROW_HEIGHT = 72

function layoutList<T extends LayoutInputItem>(items: readonly T[], options: LayoutOptions): GalleryLayout<T> {
  const width = Math.max(120, Math.floor(options.viewportWidth))
  const pad = GALLERY_PAD
  const rowWidth = width - pad * 2
  const len = items.length
  const col = new Array<PositionedItem<T>>(len)
  const out = new Array<PositionedItem<T>>(len)
  for (let index = 0; index < len; index++) {
    const item = items[index]
    const positioned: PositionedItem<T> = {
      item, id: item.id, x: pad, y: index * (LIST_ROW_HEIGHT + 8),
      width: rowWidth, height: LIST_ROW_HEIGHT, column: 0,
    }
    col[index] = positioned
    out[index] = positioned
  }
  const columns: PositionedItem<T>[][] = [col]
  return {
    items: out, columns, columnCount: 1,
    minCardHeight: LIST_ROW_HEIGHT,
    canvasHeight: out.length ? out[out.length - 1].y + LIST_ROW_HEIGHT + GALLERY_PAD : 0,
  }
}
