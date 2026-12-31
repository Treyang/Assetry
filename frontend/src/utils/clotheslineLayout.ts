// 「未整理」挂线卡中心锚定自适应排布纯函数：
// 拖拽侧栏宽度时，第 0 张缩略图始终锚定在挂线中轴（offset = 0），
// 其余素材按 +1, -1, +2, -2 ... 向两侧对称增减，保证已呈现项绝不跳位或重排。

export interface ClotheslineSlot {
  src: string
  key: string
  offset: number
  sagPx: number
  tiltDeg: number
  gustDeg: number
  swayDurSec: number
  swayDelaySec: number
  zIndex: number
}

export interface ClotheslineOptions {
  thumbWidth?: number
  step?: number
  sidePad?: number
  maxSagPx?: number
}

const THUMB_TILTS = [-6, 5, -4, 6, -5, 4, -3, 5, -4, 6, -5, 4, -3, 5, -4]
const THUMB_GUST_DEG = [2.6, -2.2, 2.9, -2.4, 2.3, -2.7, 2.1, -2.5, 2.4, -2.8, 2.2, -2.6, 2.3, -2.4, 2.7]
const THUMB_SWAY_DURS = [6.4, 6.9, 6.2, 7.1, 6.6, 7.3, 6.5, 6.8, 7.0, 6.3, 6.7, 7.2, 6.4, 6.9, 6.6]

export const CLOTHESLINE_THUMB_WIDTH = 38
export const CLOTHESLINE_STEP = 26
export const CLOTHESLINE_SIDE_PAD = 6

/** 计算当前挂线宽度下可呈现的缩略图数量；素材充足时取奇数以保持左右严格对称。 */
export function computeClotheslineCapacity(
  stripWidth: number,
  totalAvailable: number,
  opts: ClotheslineOptions = {},
): number {
  if (totalAvailable <= 0) return 0
  const thumbWidth = opts.thumbWidth ?? CLOTHESLINE_THUMB_WIDTH
  const step = opts.step ?? CLOTHESLINE_STEP
  const sidePad = opts.sidePad ?? CLOTHESLINE_SIDE_PAD
  const usable = Math.max(0, stripWidth - sidePad * 2)
  const rawFit = Math.max(1, 1 + Math.floor(Math.max(0, usable - thumbWidth) / step))
  if (rawFit >= totalAvailable) return totalAvailable
  return rawFit > 1 && rawFit % 2 === 0 ? rawFit - 1 : rawFit
}

/** 按中心锚定序（0, +1, -1, +2, -2...）生成挂线槽位，缩放宽度时既有槽位偏移与动效参数恒定。 */
export function layoutClotheslineSlots(
  previews: string[],
  stripWidth: number,
  opts: ClotheslineOptions = {},
): ClotheslineSlot[] {
  const clean = previews.filter(Boolean)
  const count = computeClotheslineCapacity(stripWidth, clean.length, opts)
  if (count <= 0) return []
  const step = opts.step ?? CLOTHESLINE_STEP
  const maxSag = opts.maxSagPx ?? 3.5
  const safeW = Math.max(1, stripWidth)

  const slots: ClotheslineSlot[] = []
  for (let i = 0; i < count; i++) {
    const offset = i === 0 ? 0 : i % 2 === 1 ? Math.ceil(i / 2) : -Math.floor(i / 2)
    const xNorm = Math.max(0, Math.min(1, 0.5 + (offset * step) / safeW))
    const sagPx = Math.round(4 * xNorm * (1 - xNorm) * maxSag * 10) / 10
    slots.push({
      src: clean[i],
      key: clean[i],
      offset,
      sagPx,
      tiltDeg: THUMB_TILTS[i % THUMB_TILTS.length],
      gustDeg: THUMB_GUST_DEG[i % THUMB_GUST_DEG.length],
      swayDurSec: THUMB_SWAY_DURS[i % THUMB_SWAY_DURS.length],
      // 从中心向外 75ms 级微错峰，让阵风吹过更自然且缩放时既有卡不重置相位
      swayDelaySec: Math.round((0.15 + Math.abs(offset) * 0.08 + (offset < 0 ? 0.03 : 0)) * 100) / 100,
      zIndex: 20 - Math.abs(offset),
    })
  }
  return slots.sort((a, b) => a.offset - b.offset)
}
