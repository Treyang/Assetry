// 真分页纯逻辑（017 M1-A3）：页大小规划、按 cover.id 去重追加、距底续载判定。
// 纯函数无 Vue/DOM 依赖，可用 node --test 直测；类型仅用 import type，运行时零解析成本。

import type { ItemGroupDTO } from '../types/ipc'

export const PAGE_SIZE = 300
export const MAX_PAGE_SIZE = 1000

export function groupKey(group: ItemGroupDTO): string {
  return group.cover.id
}

/** revision 变化后刷新窗口大小：至少保持首屏 300 组，最多一次拉满后端单页上限 1000。 */
export function refreshWindowSize(loadedCount: number): number {
  return Math.min(MAX_PAGE_SIZE, Math.max(PAGE_SIZE, Math.floor(loadedCount) || 0))
}

/**
 * 已载条数超过单页上限时，刷新需补拉多页：返回每页 limit 列表（自 offset 0 依次累加）。
 * loaded=2500 -> [1000, 1000, 500]；loaded<=1000 -> 单页 refreshWindowSize。
 */
export function refreshPageSizes(loadedCount: number): number[] {
  const loaded = Math.max(0, Math.floor(loadedCount) || 0)
  if (loaded <= MAX_PAGE_SIZE) return [refreshWindowSize(loaded)]
  const sizes: number[] = []
  let remaining = loaded
  while (remaining > 0) {
    const size = Math.min(MAX_PAGE_SIZE, remaining)
    sizes.push(size)
    remaining -= size
  }
  return sizes
}

/**
 * 翻页追加并按 key 去重：保留既有顺序，后来页重复项（revision 漂移/重叠）直接丢弃。
 * 返回新数组，不修改入参。
 */
export function appendDedup<T>(
  existing: readonly T[],
  incoming: readonly T[],
  keyOf: (item: T) => string,
): T[] {
  const seen = new Set<string>()
  const out: T[] = []
  for (const item of existing) {
    const key = keyOf(item)
    if (seen.has(key)) continue
    seen.add(key)
    out.push(item)
  }
  for (const item of incoming) {
    const key = keyOf(item)
    if (seen.has(key)) continue
    seen.add(key)
    out.push(item)
  }
  return out
}

/** 是否有下一页可拉：nextOffset >= 0 且未在拉取中、且已持有至少一组（防首屏前空转）。 */
export function hasNextPage(state: {
  nextOffset: number
  loadingMore: boolean
  loadedCount: number
}): boolean {
  return state.nextOffset >= 0 && !state.loadingMore && state.loadedCount > 0
}

/**
 * 距底部续载判定：剩余可滚距离 <= 2 * 视口高时触发下一页。
 * 内容尚未铺满（scrollHeight <= clientHeight）时距离为 0，同样触发补拉直至铺满或无下一页。
 */
export function isNearBottom(state: {
  scrollTop: number
  scrollHeight: number
  clientHeight: number
}): boolean {
  const viewportH = Math.max(0, state.clientHeight || 0)
  if (viewportH <= 0) return false
  const distanceToBottom = Math.max(0, state.scrollHeight - state.scrollTop - viewportH)
  return distanceToBottom <= 2 * viewportH
}
