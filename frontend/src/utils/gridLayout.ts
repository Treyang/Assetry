import type { GridViewMode } from '../types/ipc'

export interface LayoutInputItem { id: string; aspectRatio: number; hasMedia: boolean }
export interface LayoutOptions { mode: GridViewMode; viewportWidth: number; density: number; cardSize?: number; showCardTitles: boolean; prevColumnCount?: number }
export interface PositionedItem<T extends LayoutInputItem = LayoutInputItem> { item: T; id: string; x: number; y: number; width: number; height: number; column: number }
export interface GalleryLayout<T extends LayoutInputItem = LayoutInputItem> { items: PositionedItem<T>[]; columns: PositionedItem<T>[][]; columnCount: number; minCardHeight: number; canvasHeight: number }

export const GALLERY_PAD = 16, GALLERY_GAP = 6, CARD_TITLE_HEIGHT = 48, MIN_COLUMN_WIDTH = 168, MAX_COLUMN_WIDTH = 264, COLUMN_HYSTERESIS_PX = 24, FEED_TWO_COL_WIDTH = 1060, LIST_ROW_HEIGHT = 72
export const clampDensity = (v: number) => Number.isFinite(v) ? (v < 0 ? 0 : v > 1 ? 1 : v) : 0.5
export const clampCardSize = (v?: number) => typeof v === 'number' && Number.isFinite(v) ? (v < 0 ? 0 : v > 1 ? 1 : v) : 0.5
// 0 → 0.5x，0.5（默认）→ 1.0x，1 → 1.5x；缩小与放大均严格保持原始宽高比并触发自适应重排。
export const cardSizeScale = (v?: number) => 0.5 + clampCardSize(v)
export const targetColumnWidth = (density: number, cardSize?: number) => Math.max(72, (MIN_COLUMN_WIDTH + (MAX_COLUMN_WIDTH - MIN_COLUMN_WIDTH) * clampDensity(density)) * cardSizeScale(cardSize))
export const columnCountForWidth = (width: number, density: number, cardSize?: number) => { const n = Math.floor((Math.max(0, width - GALLERY_PAD * 2) + GALLERY_GAP) / targetColumnWidth(density, cardSize)); return n < 1 ? 1 : n > 12 ? 12 : n }
export const titleBlockHeight = (o: Pick<LayoutOptions, 'showCardTitles' | 'mode'>) => o.mode === 'list' ? 0 : o.showCardTitles ? CARD_TITLE_HEIGHT : 0

export function columnCountForWidthStable(width: number, density: number, prev: number, cardSize?: number): number {
  const raw = columnCountForWidth(width, density, cardSize), previous = Math.floor(prev)
  if (!Number.isFinite(previous) || previous < 1 || raw === previous) return raw
  const usable = Math.max(0, width - GALLERY_PAD * 2), target = targetColumnWidth(density, cardSize)
  return raw > previous ? (usable >= raw * target - GALLERY_GAP + COLUMN_HYSTERESIS_PX ? raw : previous) : (usable < previous * target - GALLERY_GAP - COLUMN_HYSTERESIS_PX ? raw : previous)
}
export function feedColumnCountStable(width: number, prev: number): number {
  const w = Math.floor(width); if (prev !== 1 && prev !== 2) return w >= FEED_TWO_COL_WIDTH ? 2 : 1
  return prev === 1 ? (w >= FEED_TWO_COL_WIDTH + COLUMN_HYSTERESIS_PX ? 2 : 1) : (w < FEED_TWO_COL_WIDTH - COLUMN_HYSTERESIS_PX ? 1 : 2)
}
const safeRatio = (item: LayoutInputItem) => { const r = item.aspectRatio; return !Number.isFinite(r) || r <= 0 ? 4 / 3 : r < 0.5 ? 0.5 : r > 2.4 ? 2.4 : r }
export const layoutGallery = <T extends LayoutInputItem>(items: readonly T[], options: LayoutOptions): GalleryLayout<T> =>
  options.mode === 'list' ? layoutList(items, options) : options.mode === 'justified' ? layoutJustified(items, options) : layoutColumns(items, options)

function layoutColumns<T extends LayoutInputItem>(items: readonly T[], options: LayoutOptions): GalleryLayout<T> {
  const width = Math.max(120, Math.floor(options.viewportWidth)), gap = GALLERY_GAP, pad = GALLERY_PAD, scale = cardSizeScale(options.cardSize)
  const columnCount = options.prevColumnCount && options.prevColumnCount >= 1 ? columnCountForWidthStable(width, options.density, options.prevColumnCount, options.cardSize) : columnCountForWidth(width, options.density, options.cardSize)
  const cardWidth = Math.max(1, Math.floor((width - pad * 2 - gap * (columnCount - 1)) / columnCount)), titleHeight = titleBlockHeight(options), refCardWidth = targetColumnWidth(options.density, options.cardSize), placeholderH = Math.round(132 * scale)
  const bottoms = new Float64Array(columnCount), colWeights = new Float64Array(columnCount), colXs = new Int32Array(columnCount), columns: PositionedItem<T>[][] = new Array(columnCount)
  for (let c = 0; c < columnCount; c++) { columns[c] = []; colXs[c] = pad + c * (cardWidth + gap) }
  const len = items.length, out = new Array<PositionedItem<T>>(len), isGrid = options.mode === 'grid'; let minCardHeight = Infinity
  for (let i = 0; i < len; i++) {
    const item = items[i], ratio = safeRatio(item), height = (isGrid ? cardWidth : Math.round(item.hasMedia ? cardWidth / ratio : placeholderH)) + titleHeight
    let column = 0
    if (isGrid) column = i % columnCount
    else { let minW = colWeights[0]; for (let c = 1; c < columnCount; c++) if (colWeights[c] < minW) { minW = colWeights[c]; column = c }; colWeights[column] += (item.hasMedia ? refCardWidth / ratio : placeholderH) + titleHeight + gap }
    const pos: PositionedItem<T> = { item, id: item.id, x: colXs[column], y: bottoms[column], width: cardWidth, height, column }
    bottoms[column] += height + gap; columns[column].push(pos); out[i] = pos; if (height < minCardHeight) minCardHeight = height
  }
  let maxBottom = 0; for (let c = 0; c < columnCount; c++) if (bottoms[c] > maxBottom) maxBottom = bottoms[c]
  return { items: out, columns, columnCount, minCardHeight: minCardHeight < Infinity ? minCardHeight : 160, canvasHeight: maxBottom + GALLERY_PAD }
}
function layoutJustified<T extends LayoutInputItem>(items: readonly T[], options: LayoutOptions): GalleryLayout<T> {
  const width = Math.max(120, Math.floor(options.viewportWidth)), pad = GALLERY_PAD, gap = GALLERY_GAP, titleHeight = titleBlockHeight(options), usable = width - pad * 2, scale = cardSizeScale(options.cardSize)
  const targetRowHeight = Math.max(60, (220 - clampDensity(options.density) * 80) * scale), minRowHeight = Math.max(48, Math.round(80 * Math.min(1, scale)))
  const len = items.length, out = new Array<PositionedItem<T>>(len), rowRatios = new Float64Array(64)
  let minCardHeight = Infinity, y = 0, rowStart = 0, rowLen = 0, rowRatioSum = 0, outIdx = 0
  const flushRow = (isLast: boolean) => {
    if (!rowLen) return
    const gapTotal = gap * (rowLen - 1); let idealH = (usable - gapTotal) / rowRatioSum
    if (isLast && idealH > targetRowHeight * 1.2) idealH = targetRowHeight * 1.2
    const rowHeight = idealH < minRowHeight ? minRowHeight : Math.floor(idealH), height = rowHeight + titleHeight, rowScale = isLast ? rowHeight : (usable - gapTotal) / rowRatioSum
    let cursor = 0, roundedCursor = 0
    for (let j = 0; j < rowLen; j++) {
      const item = items[rowStart + j]; cursor += rowScale * (j < 64 ? rowRatios[j] : safeRatio(item))
      const nextRounded = Math.round(cursor), cardWidth = nextRounded - roundedCursor > 1 ? nextRounded - roundedCursor : 1
      out[outIdx++] = { item, id: item.id, x: pad + roundedCursor + gap * j, y, width: cardWidth, height, column: 0 }; roundedCursor = nextRounded
    }
    if (height < minCardHeight) minCardHeight = height; y += height + gap; rowStart += rowLen; rowLen = 0; rowRatioSum = 0
  }
  for (let i = 0; i < len; i++) { const r = safeRatio(items[i]); if (rowLen < 64) rowRatios[rowLen] = r; rowLen++; rowRatioSum += r; if ((usable - gap * (rowLen - 1)) / rowRatioSum <= targetRowHeight) flushRow(false) }
  flushRow(true)
  return { items: out, columns: [out], columnCount: 1, minCardHeight: minCardHeight < Infinity ? minCardHeight : 160, canvasHeight: y + GALLERY_PAD }
}
function layoutList<T extends LayoutInputItem>(items: readonly T[], options: LayoutOptions): GalleryLayout<T> {
  const width = Math.max(120, Math.floor(options.viewportWidth)), rowWidth = width - GALLERY_PAD * 2, len = items.length
  const rowHeight = Math.max(48, Math.min(128, Math.round(LIST_ROW_HEIGHT * cardSizeScale(options.cardSize)))), step = rowHeight + 8
  const out = new Array<PositionedItem<T>>(len)
  for (let i = 0; i < len; i++) out[i] = { item: items[i], id: items[i].id, x: GALLERY_PAD, y: i * step, width: rowWidth, height: rowHeight, column: 0 }
  return { items: out, columns: [out], columnCount: 1, minCardHeight: rowHeight, canvasHeight: len ? out[len - 1].y + rowHeight + GALLERY_PAD : 0 }
}
