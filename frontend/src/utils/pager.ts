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
export function appendDedup<T>(existing: readonly T[], incoming: readonly T[], keyOf: (item: T) => string): T[] {
  const seen = new Set<string>(), out: T[] = []
  for (const list of [existing, incoming]) {
    for (const item of list) { const k = keyOf(item); if (!seen.has(k)) { seen.add(k); out.push(item) } }
  }
  return out
}
export const hasNextPage = (s: { nextOffset: number; loadingMore: boolean; loadedCount: number }) => s.nextOffset >= 0 && !s.loadingMore && s.loadedCount > 0
export function isNearBottom(s: { scrollTop: number; scrollHeight: number; clientHeight: number }): boolean {
  const vh = Math.max(0, s.clientHeight || 0)
  return vh > 0 && Math.max(0, s.scrollHeight - s.scrollTop - vh) <= 2 * vh
}
