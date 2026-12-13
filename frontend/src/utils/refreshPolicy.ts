// 021 阶段 C：后台刷新分流、滚动退让与结构共享纯函数模块。
// 零 Vue/DOM 运行时依赖，可用 node --test 直接测试。

import type { ItemGroupDTO, ItemSummaryDTO } from '../types/ipc'

export const BACKGROUND_THROTTLE_MS = 1000
export const USER_DEBOUNCE_MS = 120
export const SCROLL_QUIET_MS = 300

/** 后台派生队列事件：仅触发静默搜索刷新，走首尾节流与滚动退让，不拉取 bootstrap/bridge/plugins。 */
export const BACKGROUND_DERIVED_REASONS: ReadonlySet<string> = new Set([
  'thumb',
  'ocr',
  'visual',
  'embeddings',
  'ai:summary',
])

export type RefreshKind = 'background' | 'user'

export interface RefreshAction {
  kind: RefreshKind
  /** true 表示仅刷新检索结果；false 表示用户主动/外部变更，同步刷新 bootstrap/bridge/plugins。 */
  searchOnly: boolean
}

export interface RefreshSchedulerOptions {
  backgroundThrottleMs?: number
  userDebounceMs?: number
  scrollQuietMs?: number
  now?: () => number
  setTimer?: (fn: () => void, ms: number) => number
  clearTimer?: (id: number) => void
  onRefresh: (action: RefreshAction) => void
}

export function classifyChangeReason(reason: string): RefreshKind {
  const normalized = (reason || '').trim().toLowerCase()
  return BACKGROUND_DERIVED_REASONS.has(normalized) ? 'background' : 'user'
}

/**
 * 刷新门控调度器：
 * - 后台派生类（thumb/ocr/visual/embeddings/ai:summary）：1000ms 首尾节流 + 滚动窗口（300ms）内延后，
 *   停手空闲后自动补刷，且只刷新搜索结果；
 * - 用户操作/外部实体变更类：维持 120ms 防抖即时响应，且优先级高于后台派生，会立即抢占升级；
 * - 滚动通知 markScroll 仅记录时间戳，不反复重建定时器，零滚动热路径开销。
 */
export function createRefreshScheduler(options: RefreshSchedulerOptions) {
  const backgroundThrottleMs = options.backgroundThrottleMs ?? BACKGROUND_THROTTLE_MS
  const userDebounceMs = options.userDebounceMs ?? USER_DEBOUNCE_MS
  const scrollQuietMs = options.scrollQuietMs ?? SCROLL_QUIET_MS
  const now = options.now ?? (() => Date.now())
  const setTimer = options.setTimer ?? ((fn, ms) => globalThis.setTimeout(fn, ms) as unknown as number)
  const clearTimer = options.clearTimer ?? ((id) => globalThis.clearTimeout(id))

  let lastBgExecutedAt = Number.NEGATIVE_INFINITY
  let lastScrollAt = Number.NEGATIVE_INFINITY
  let pendingKind: RefreshKind | null = null
  let timerId = 0

  function clearScheduled() {
    if (timerId) {
      clearTimer(timerId)
      timerId = 0
    }
  }

  function scrollWaitMs(t: number): number {
    return Math.max(0, lastScrollAt + scrollQuietMs - t)
  }

  function bgThrottleWaitMs(t: number): number {
    return Math.max(0, lastBgExecutedAt + backgroundThrottleMs - t)
  }

  function execute(kind: RefreshKind, t: number) {
    pendingKind = null
    clearScheduled()
    if (kind === 'background') {
      lastBgExecutedAt = t
      options.onRefresh({ kind: 'background', searchOnly: true })
    } else {
      options.onRefresh({ kind: 'user', searchOnly: false })
    }
  }

  function scheduleBackgroundCheck(delay: number) {
    clearScheduled()
    timerId = setTimer(() => {
      timerId = 0
      if (pendingKind !== 'background') return
      const t = now()
      const wait = Math.max(bgThrottleWaitMs(t), scrollWaitMs(t))
      if (wait > 0) {
        scheduleBackgroundCheck(wait)
        return
      }
      execute('background', t)
    }, Math.max(0, Math.ceil(delay)))
  }

  function notify(reason: string): void {
    const t = now()
    const kind = classifyChangeReason(reason)
    if (kind === 'user') {
      pendingKind = 'user'
      clearScheduled()
      timerId = setTimer(() => {
        timerId = 0
        if (pendingKind !== 'user') return
        execute('user', now())
      }, userDebounceMs)
      return
    }
    // 已有更高优先级的用户全量刷新在排队时，不降级为后台只刷搜索。
    if (pendingKind === 'user') return
    pendingKind = 'background'
    const wait = Math.max(bgThrottleWaitMs(t), scrollWaitMs(t))
    if (wait === 0) {
      execute('background', t)
      return
    }
    if (!timerId) {
      scheduleBackgroundCheck(wait)
    }
  }

  function markScroll(at?: number): void {
    lastScrollAt = at ?? now()
  }

  function isScrolling(at?: number): boolean {
    const t = at ?? now()
    return t - lastScrollAt < scrollQuietMs
  }

  function cancel(): void {
    pendingKind = null
    clearScheduled()
  }

  return {
    notify,
    markScroll,
    isScrolling,
    cancel,
  }
}

function sameStringArray(a: readonly string[] | undefined, b: readonly string[] | undefined): boolean {
  if (a === b) return true
  const lenA = a?.length ?? 0
  const lenB = b?.length ?? 0
  if (lenA !== lenB) return false
  for (let i = 0; i < lenA; i++) {
    if (a![i] !== b![i]) return false
  }
  return true
}

function sameItemSummary(a: ItemSummaryDTO, b: ItemSummaryDTO): boolean {
  if (a === b) return true
  return a.id === b.id
    && a.uid === b.uid
    && a.title === b.title
    && a.kind === b.kind
    && a.ext === b.ext
    && a.sizeBytes === b.sizeBytes
    && a.pixelWidth === b.pixelWidth
    && a.pixelHeight === b.pixelHeight
    && a.aspectRatio === b.aspectRatio
    && a.mountUid === b.mountUid
    && a.space === b.space
    && a.assetTier === b.assetTier
    && a.tierLocked === b.tierLocked
    && a.sourceUrl === b.sourceUrl
    && a.createdAt === b.createdAt
    && a.updatedAt === b.updatedAt
    && a.mediaUrl === b.mediaUrl
    && a.thumbUrl === b.thumbUrl
    && a.ocrStatus === b.ocrStatus
    && a.missing === b.missing
    && (a.blurhash ?? '') === (b.blurhash ?? '')
    && (a.previewText ?? '') === (b.previewText ?? '')
    && (a.hoverHtmlUrl ?? '') === (b.hoverHtmlUrl ?? '')
    && sameStringArray(a.dominantColors, b.dominantColors)
}

function sameMembers(a: readonly ItemSummaryDTO[] | undefined, b: readonly ItemSummaryDTO[] | undefined): boolean {
  if (a === b) return true
  const lenA = a?.length ?? 0
  const lenB = b?.length ?? 0
  if (lenA !== lenB) return false
  for (let i = 0; i < lenA; i++) {
    if (!sameItemSummary(a![i], b![i])) return false
  }
  return true
}

/** 比较两组条目封面、成员与展示元信息是否完全一致（用于结构共享复用旧对象引用）。 */
export function sameItemGroup(a: ItemGroupDTO, b: ItemGroupDTO): boolean {
  if (a === b) return true
  return a.key === b.key
    && a.displayTitle === b.displayTitle
    && a.memberCount === b.memberCount
    && a.hasVideo === b.hasVideo
    && (a.hoverVideoUrl ?? '') === (b.hoverVideoUrl ?? '')
    && sameStringArray(a.tags, b.tags)
    && sameItemSummary(a.cover, b.cover)
    && sameMembers(a.members, b.members)
}

function groupIdentity(group: ItemGroupDTO): string {
  return group.cover.id || group.key
}

/**
 * 结构共享：按封面 ID（缺省回退 group.key）对齐新旧数组，核心展示字段全等时复用旧 ItemGroupDTO 引用；
 * 若数组长度、顺序与每一项均未变化，直接返回原 prev 数组引用，配合 shallowRef 实现零重渲染。
 */
export function reuseUnchanged(
  prev: readonly ItemGroupDTO[],
  next: readonly ItemGroupDTO[],
): ItemGroupDTO[] {
  if (prev.length === 0 && next.length === 0) return prev as ItemGroupDTO[]
  if (prev.length === 0 || next.length === 0) return next.slice()
  const byKey = new Map<string, ItemGroupDTO>()
  for (let i = 0; i < prev.length; i++) {
    const item = prev[i]
    byKey.set(groupIdentity(item), item)
  }
  let allReused = prev.length === next.length
  const out = new Array<ItemGroupDTO>(next.length)
  for (let i = 0; i < next.length; i++) {
    const candidate = next[i]
    const old = byKey.get(groupIdentity(candidate))
    if (old && sameItemGroup(old, candidate)) {
      out[i] = old
      if (allReused && prev[i] !== old) allReused = false
    } else {
      out[i] = candidate
      allReused = false
    }
  }
  return allReused ? (prev as ItemGroupDTO[]) : out
}
