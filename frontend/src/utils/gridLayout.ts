import type { GridViewMode } from '../types/ipc'

export interface LayoutInputItem { id: string; aspectRatio: number; hasMedia: boolean }
export interface LayoutOptions { mode: GridViewMode; viewportWidth: number; density: number; showCardTitles: boolean; prevColumnCount?: number }
export interface PositionedItem<T extends LayoutInputItem = LayoutInputItem> { item: T; id: string; x: number; y: number; width: number; height: number; column: number }
export interface GalleryLayout<T extends LayoutInputItem = LayoutInputItem> { items: PositionedItem<T>[]; columns: PositionedItem<T>[][]; columnCount: number; minCardHeight: number; canvasHeight: number }

export const GALLERY_PAD = 20, GALLERY_GAP = 16, CARD_TITLE_HEIGHT = 56, MIN_COLUMN_WIDTH = 168, MAX_COLUMN_WIDTH = 264, COLUMN_HYSTERESIS_PX = 24, FEED_TWO_COL_WIDTH = 1060, LIST_ROW_HEIGHT = 72
export const clampDensity = (v: number) => Number.isFinite(v) ? Math.min(1, Math.max(0, v)) : 0.5
export const targetColumnWidth = (density: number) => MIN_COLUMN_WIDTH + (MAX_COLUMN_WIDTH - MIN_COLUMN_WIDTH) * clampDensity(density)
export const columnCountForWidth = (width: number, density: number) => Math.max(1, Math.min(8, Math.floor((Math.max(0, width - GALLERY_PAD * 2) + GALLERY_GAP) / targetColumnWidth(density))))
export const titleBlockHeight = (o: Pick<LayoutOptions, 'showCardTitles' | 'mode'>) => o.mode === 'list' ? 0 : o.showCardTitles ? CARD_TITLE_HEIGHT : 0

export function columnCountForWidthStable(width: number, density: number, prev: number): number {
  const raw = columnCountForWidth(width, density), previous = Math.floor(prev)
  if (!Number.isFinite(previous) || previous < 1 || raw === previous) return raw
  const usable = Math.max(0, width - GALLERY_PAD * 2), target = targetColumnWidth(density)
  return raw > previous
    ? (usable >= raw * target - GALLERY_GAP + COLUMN_HYSTERESIS_PX ? raw : previous)
    : (usable < previous * target - GALLERY_GAP - COLUMN_HYSTERESIS_PX ? raw : previous)
}
export function feedColumnCountStable(width: number, prev: number): number {
  const w = Math.floor(width)
  if (prev !== 1 && prev !== 2) return w >= FEED_TWO_COL_WIDTH ? 2 : 1
  if (prev === 1) return w >= FEED_TWO_COL_WIDTH + COLUMN_HYSTERESIS_PX ? 2 : 1
  return w < FEED_TWO_COL_WIDTH - COLUMN_HYSTERESIS_PX ? 1 : 2
}
const safeRatio = (item: LayoutInputItem) => !Number.isFinite(item.aspectRatio) || item.aspectRatio <= 0 ? 4 / 3 : Math.min(2.4, Math.max(0.5, item.aspectRatio))

export function layoutGallery<T extends LayoutInputItem>(items: readonly T[], options: LayoutOptions): GalleryLayout<T> {
  if (options.mode === 'list') return layoutList(items, options)
  if (options.mode === 'justified') return layoutJustified(items, options)
  return layoutColumns(items, options)
}

function layoutColumns<T extends LayoutInputItem>(items: readonly T[], options: LayoutOptions): GalleryLayout<T> {
  const width = Math.max(120, Math.floor(options.viewportWidth)), gap = GALLERY_GAP, pad = GALLERY_PAD
  const columnCount = options.prevColumnCount && options.prevColumnCount >= 1
    ? columnCountForWidthStable(width, options.density, options.prevColumnCount) : columnCountForWidth(width, options.density)
  const cardWidth = Math.max(1, Math.floor((width - pad * 2 - gap * (columnCount - 1)) / columnCount))
  const titleHeight = titleBlockHeight(options), bottoms = new Array<number>(columnCount).fill(0)
  // 瀑布流列分配使用与实时 cardWidth 解耦的基准列宽（targetColumnWidth），避免列数不变时 1px 缩放导致列底交叉、卡片跳列跳闪
  const refCardWidth = targetColumnWidth(options.density), colWeights = new Array<number>(columnCount).fill(0)
  const columns: PositionedItem<T>[][] = Array.from({ length: columnCount }, () => [])
  const len = items.length, out = new Array<PositionedItem<T>>(len), isGrid = options.mode === 'grid'
  let minCardHeight = Number.POSITIVE_INFINITY
  for (let i = 0; i < len; i++) {
    const item = items[i]
    const ratio = safeRatio(item)
    const height = (isGrid ? cardWidth : Math.round(item.hasMedia ? cardWidth / ratio : 132)) + titleHeight
    let column = 0
    if (isGrid) column = i % columnCount
    else {
      let minW = colWeights[0]
      for (let c = 1; c < columnCount; c++) if (colWeights[c] < minW) { minW = colWeights[c]; column = c }
      colWeights[column] += (item.hasMedia ? refCardWidth / ratio : 132) + titleHeight + gap
    }
    const pos: PositionedItem<T> = { item, id: item.id, x: pad + column * (cardWidth + gap), y: bottoms[column], width: cardWidth, height, column }
    bottoms[column] += height + gap; columns[column].push(pos); out[i] = pos
    if (height < minCardHeight) minCardHeight = height
  }
  let maxBottom = 0
  for (let c = 0; c < columnCount; c++) if (bottoms[c] > maxBottom) maxBottom = bottoms[c]
  return { items: out, columns, columnCount, minCardHeight: Number.isFinite(minCardHeight) ? minCardHeight : 160, canvasHeight: maxBottom + GALLERY_PAD }
}

function layoutJustified<T extends LayoutInputItem>(items: readonly T[], options: LayoutOptions): GalleryLayout<T> {
  const width = Math.max(120, Math.floor(options.viewportWidth)), pad = GALLERY_PAD, gap = GALLERY_GAP
  const titleHeight = titleBlockHeight(options), usable = width - pad * 2, targetRowHeight = 220 - clampDensity(options.density) * 80
  const out: PositionedItem<T>[] = [], columns: PositionedItem<T>[][] = [[]]
  let minCardHeight = Number.POSITIVE_INFINITY, y = 0, row: T[] = [], rowRatioSum = 0
  const flushRow = (isLast: boolean) => {
    if (!row.length) return
    const gapTotal = gap * (row.length - 1)
    let idealH = (usable - gapTotal) / rowRatioSum
    if (isLast) idealH = Math.min(idealH, targetRowHeight * 1.2)
    const rowHeight = Math.max(80, Math.floor(idealH)), fillWidth = isLast ? null : usable - gapTotal
    let cursor = 0, roundedCursor = 0
    row.forEach((item, index) => {
      cursor += fillWidth !== null ? fillWidth * (safeRatio(item) / rowRatioSum) : rowHeight * safeRatio(item)
      const nextRounded = Math.round(cursor), cardWidth = Math.max(1, nextRounded - roundedCursor), height = rowHeight + titleHeight
      const pos: PositionedItem<T> = { item, id: item.id, x: pad + roundedCursor + gap * index, y, width: cardWidth, height, column: 0 }
      out.push(pos); columns[0].push(pos); if (height < minCardHeight) minCardHeight = height; roundedCursor = nextRounded
    })
    y += rowHeight + titleHeight + gap; row = []; rowRatioSum = 0
  }
  for (const item of items) {
    row.push(item); rowRatioSum += safeRatio(item)
    if ((usable - gap * (row.length - 1)) / rowRatioSum <= targetRowHeight) flushRow(false)
  }
  flushRow(true)
  return { items: out, columns, columnCount: 1, minCardHeight: Number.isFinite(minCardHeight) ? minCardHeight : 160, canvasHeight: y + GALLERY_PAD }
}

function layoutList<T extends LayoutInputItem>(items: readonly T[], options: LayoutOptions): GalleryLayout<T> {
  const width = Math.max(120, Math.floor(options.viewportWidth)), rowWidth = width - GALLERY_PAD * 2, len = items.length
  const col = new Array<PositionedItem<T>>(len), out = new Array<PositionedItem<T>>(len)
  for (let i = 0; i < len; i++) {
    const pos: PositionedItem<T> = { item: items[i], id: items[i].id, x: GALLERY_PAD, y: i * (LIST_ROW_HEIGHT + 8), width: rowWidth, height: LIST_ROW_HEIGHT, column: 0 }
    col[i] = out[i] = pos
  }
  return { items: out, columns: [col], columnCount: 1, minCardHeight: LIST_ROW_HEIGHT, canvasHeight: out.length ? out[out.length - 1].y + LIST_ROW_HEIGHT + GALLERY_PAD : 0 }
}
