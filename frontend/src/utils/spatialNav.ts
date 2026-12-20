export type SpatialDirection = 'ArrowUp' | 'ArrowDown' | 'ArrowLeft' | 'ArrowRight'
export interface SpatialItem { id: string; x: number; y: number; width: number; height: number }

export function findNextInLayout(items: readonly SpatialItem[], currentId: string | null, dir: SpatialDirection): string | null {
  if (!items.length) return null
  const cur = items.find((i) => i.id === currentId)
  if (!cur) return items[0].id
  const curR = cur.x + cur.width, curB = cur.y + cur.height, curCx = cur.x + cur.width / 2, curCy = cur.y + cur.height / 2
  const cands: { id: string; aligned: boolean; gap: number; offset: number }[] = []
  for (const it of items) {
    if (it.id === cur.id) continue
    const r = it.x + it.width, b = it.y + it.height
    let gap = -1, aligned = false, offset = 0
    if (dir === 'ArrowRight' && it.x >= curR - 1) { gap = it.x - curR; aligned = b > cur.y && it.y < curB; offset = Math.abs(it.y + it.height / 2 - curCy) }
    else if (dir === 'ArrowLeft' && r <= cur.x + 1) { gap = cur.x - r; aligned = b > cur.y && it.y < curB; offset = Math.abs(it.y + it.height / 2 - curCy) }
    else if (dir === 'ArrowDown' && it.y >= curB - 1) { gap = it.y - curB; aligned = r > cur.x && it.x < curR; offset = Math.abs(it.x + it.width / 2 - curCx) }
    else if (dir === 'ArrowUp' && b <= cur.y + 1) { gap = cur.y - b; aligned = r > cur.x && it.x < curR; offset = Math.abs(it.x + it.width / 2 - curCx) }
    if (gap >= 0) cands.push({ id: it.id, aligned, gap, offset })
  }
  const aligned = cands.filter((c) => c.aligned).sort((a, b) => a.gap - b.gap || a.offset - b.offset)
  return aligned[0]?.id ?? cands.sort((a, b) => a.gap + 2.4 * a.offset - b.gap - 2.4 * b.offset)[0]?.id ?? null
}
