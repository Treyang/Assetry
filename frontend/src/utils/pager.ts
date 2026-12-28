import type { ItemGroupDTO } from '../types/ipc'

export const PAGE_SIZE = 300, MAX_PAGE_SIZE = 1000
export const groupKey = (group: ItemGroupDTO) => group.cover.id
export const refreshWindowSize = (loadedCount: number) => Math.min(MAX_PAGE_SIZE, Math.max(PAGE_SIZE, Math.floor(loadedCount) || 0))

export function refreshPageSizes(loadedCount: number): number[] {
  const loaded = Math.max(0, Math.floor(loadedCount) || 0)
  if (loaded <= MAX_PAGE_SIZE) return [refreshWindowSize(loaded)]
  const sizes: number[] = []
  for (let rem = loaded; rem > 0;) { const s = Math.min(MAX_PAGE_SIZE, rem); sizes.push(s); rem -= s }
  return sizes
}

/** 计算当前可视锚点附近的单页刷新窗口（用于后台缩略图就绪时的局部刷新，避免重拉全量分页）。 */
export function visibleRefreshWindow(loadedCount: number, anchorIndex: number, windowSize = PAGE_SIZE): { offset: number; limit: number } {
  const loaded = Math.max(0, Math.floor(loadedCount) || 0)
  if (loaded === 0) return { offset: 0, limit: PAGE_SIZE }
  const size = Math.min(MAX_PAGE_SIZE, Math.max(1, Math.floor(windowSize) || PAGE_SIZE))
  if (loaded <= size) return { offset: 0, limit: loaded }
  const idx = Math.max(0, Math.min(loaded - 1, Math.floor(anchorIndex) || 0))
  return { offset: Math.max(0, Math.min(loaded - size, idx - (size >> 2))), limit: size }
}

export function appendDedup<T>(existing: readonly T[], incoming: readonly T[], keyOf: (item: T) => string): T[] {
  const seen = new Set<string>(), out: T[] = []
  for (let i = 0; i < existing.length; i++) { const it = existing[i], k = keyOf(it); if (!seen.has(k)) { seen.add(k); out.push(it) } }
  for (let i = 0; i < incoming.length; i++) { const it = incoming[i], k = keyOf(it); if (!seen.has(k)) { seen.add(k); out.push(it) } }
  return out
}
export const hasNextPage = (s: { nextOffset: number; loadingMore: boolean; loadedCount: number }) => s.nextOffset >= 0 && !s.loadingMore && s.loadedCount > 0
export function isNearBottom(s: { scrollTop: number; scrollHeight: number; clientHeight: number }): boolean {
  const vh = Math.max(0, s.clientHeight || 0)
  return vh > 0 && Math.max(0, s.scrollHeight - s.scrollTop - vh) <= 2 * vh
}
