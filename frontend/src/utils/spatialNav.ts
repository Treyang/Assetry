export type SpatialDirection = 'ArrowUp' | 'ArrowDown' | 'ArrowLeft' | 'ArrowRight'

/**
 * 基于实时视觉几何（getBoundingClientRect）计算 2D 方向键下一个聚焦候选。
 * 遵循 Modern Web Guidance spatial-navigation 准则：
 * - 边缘判定方向，不以中心点代替边缘
 * - 优先选择垂直轴存在重叠的相邻元素，次选加权距离最小元素
 * - 无合法候选时返回 null，交回浏览器执行原生滚动
 */
export function findNextSpatialItem(
  container: HTMLElement,
  currentId: number | null,
  direction: SpatialDirection,
): number | null {
  const elements = Array.from(
    container.querySelectorAll<HTMLElement>('[data-item-id]'),
  ).filter((el) => {
    if (typeof el.checkVisibility === 'function' && !el.checkVisibility()) {
      return false
    }
    const rect = el.getBoundingClientRect()
    return rect.width > 0 && rect.height > 0
  })

  if (elements.length === 0) return null

  const currentEl =
    currentId !== null
      ? elements.find((el) => Number(el.dataset.itemId) === currentId) ?? null
      : null

  if (!currentEl) {
    const firstId = Number(elements[0].dataset.itemId)
    return Number.isFinite(firstId) ? firstId : null
  }

  const cur = currentEl.getBoundingClientRect()
  const curCx = cur.left + cur.width / 2
  const curCy = cur.top + cur.height / 2
  const tolerance = 4

  interface ScoredCandidate {
    id: number
    overlaps: boolean
    primaryGap: number
    perpOffset: number
  }

  const candidates: ScoredCandidate[] = []

  for (const el of elements) {
    if (el === currentEl) continue
    const id = Number(el.dataset.itemId)
    if (!Number.isFinite(id)) continue

    const rect = el.getBoundingClientRect()
    const cx = rect.left + rect.width / 2
    const cy = rect.top + rect.height / 2

    let primaryGap = -1
    let overlaps = false
    let perpOffset = 0

    switch (direction) {
      case 'ArrowRight':
        if (rect.left >= cur.right - tolerance) {
          primaryGap = Math.max(0, rect.left - cur.right)
          overlaps = rect.bottom > cur.top && rect.top < cur.bottom
          perpOffset = Math.abs(cy - curCy)
        }
        break
      case 'ArrowLeft':
        if (rect.right <= cur.left + tolerance) {
          primaryGap = Math.max(0, cur.left - rect.right)
          overlaps = rect.bottom > cur.top && rect.top < cur.bottom
          perpOffset = Math.abs(cy - curCy)
        }
        break
      case 'ArrowDown':
        if (rect.top >= cur.bottom - tolerance) {
          primaryGap = Math.max(0, rect.top - cur.bottom)
          overlaps = rect.right > cur.left && rect.left < cur.right
          perpOffset = Math.abs(cx - curCx)
        }
        break
      case 'ArrowUp':
        if (rect.bottom <= cur.top + tolerance) {
          primaryGap = Math.max(0, cur.top - rect.bottom)
          overlaps = rect.right > cur.left && rect.left < cur.right
          perpOffset = Math.abs(cx - curCx)
        }
        break
    }

    if (primaryGap >= 0) {
      candidates.push({ id, overlaps, primaryGap, perpOffset })
    }
  }

  if (candidates.length === 0) {
    return null
  }

  const aligned = candidates.filter((c) => c.overlaps)
  if (aligned.length > 0) {
    aligned.sort((a, b) => a.primaryGap - b.primaryGap || a.perpOffset - b.perpOffset)
    return aligned[0].id
  }

  const weight = 2.4
  candidates.sort(
    (a, b) => a.primaryGap + weight * a.perpOffset - (b.primaryGap + weight * b.perpOffset),
  )
  return candidates[0].id
}
