export type SpatialDirection = 'ArrowUp' | 'ArrowDown' | 'ArrowLeft' | 'ArrowRight'
export interface SpatialItem {
  id: string
  x: number
  y: number
  width: number
  height: number
}

/** 从完整虚拟布局选下一个卡片，不依赖当前挂载的少量 DOM。 */
export function findNextInLayout(
  items: readonly SpatialItem[],
  currentId: string | null,
  direction: SpatialDirection,
): string | null {
  if (items.length === 0) return null
  const current = items.find((item) => item.id === currentId)
  if (!current) return items[0].id
  const cur = { right: current.x + current.width, bottom: current.y + current.height }
  const curCx = current.x + current.width / 2
  const curCy = current.y + current.height / 2
  const candidates: { id: string; aligned: boolean; gap: number; offset: number }[] = []
  for (const item of items) {
    if (item.id === current.id) continue
    const right = item.x + item.width
    const bottom = item.y + item.height
    let gap = -1
    let aligned = false
    let offset = 0
    if (direction === 'ArrowRight' && item.x >= cur.right - 1) {
      gap = item.x - cur.right
      aligned = bottom > current.y && item.y < cur.bottom
      offset = Math.abs(item.y + item.height / 2 - curCy)
    } else if (direction === 'ArrowLeft' && right <= current.x + 1) {
      gap = current.x - right
      aligned = bottom > current.y && item.y < cur.bottom
      offset = Math.abs(item.y + item.height / 2 - curCy)
    } else if (direction === 'ArrowDown' && item.y >= cur.bottom - 1) {
      gap = item.y - cur.bottom
      aligned = right > current.x && item.x < cur.right
      offset = Math.abs(item.x + item.width / 2 - curCx)
    } else if (direction === 'ArrowUp' && bottom <= current.y + 1) {
      gap = current.y - bottom
      aligned = right > current.x && item.x < cur.right
      offset = Math.abs(item.x + item.width / 2 - curCx)
    }
    if (gap >= 0) candidates.push({ id: item.id, aligned, gap, offset })
  }
  const aligned = candidates.filter((candidate) => candidate.aligned)
    .sort((a, b) => a.gap - b.gap || a.offset - b.offset)
  if (aligned.length) return aligned[0].id
  return candidates.sort((a, b) => a.gap + 2.4 * a.offset - b.gap - 2.4 * b.offset)[0]?.id ?? null
}
