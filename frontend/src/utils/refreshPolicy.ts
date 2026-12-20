import type { ItemGroupDTO, ItemSummaryDTO } from '../types/ipc'

export const BACKGROUND_THROTTLE_MS = 1000, USER_DEBOUNCE_MS = 120, SCROLL_QUIET_MS = 300
export const BACKGROUND_DERIVED_REASONS: ReadonlySet<string> = new Set(['thumb', 'ocr', 'visual', 'embeddings', 'ai:summary'])
export type RefreshKind = 'background' | 'user'
export interface RefreshAction { kind: RefreshKind; searchOnly: boolean }
export interface RefreshSchedulerOptions {
  backgroundThrottleMs?: number; userDebounceMs?: number; scrollQuietMs?: number
  now?: () => number; setTimer?: (fn: () => void, ms: number) => number; clearTimer?: (id: number) => void
  onRefresh: (action: RefreshAction) => void
}

export const classifyChangeReason = (reason: string): RefreshKind => BACKGROUND_DERIVED_REASONS.has((reason || '').trim().toLowerCase()) ? 'background' : 'user'

export function createRefreshScheduler(options: RefreshSchedulerOptions) {
  const bgMs = options.backgroundThrottleMs ?? BACKGROUND_THROTTLE_MS, userMs = options.userDebounceMs ?? USER_DEBOUNCE_MS, quietMs = options.scrollQuietMs ?? SCROLL_QUIET_MS
  const now = options.now ?? (() => Date.now()), setTimer = options.setTimer ?? ((fn, ms) => globalThis.setTimeout(fn, ms) as unknown as number)
  const clearTimer = options.clearTimer ?? ((id) => globalThis.clearTimeout(id))
  let lastBgAt = Number.NEGATIVE_INFINITY, lastScrollAt = Number.NEGATIVE_INFINITY, pendingKind: RefreshKind | null = null, timerId = 0

  const clearScheduled = () => { if (timerId) { clearTimer(timerId); timerId = 0 } }
  const waitMs = (t: number) => Math.max(0, lastBgAt + bgMs - t, lastScrollAt + quietMs - t)
  const execute = (kind: RefreshKind, t: number) => {
    pendingKind = null; clearScheduled()
    if (kind === 'background') { lastBgAt = t; options.onRefresh({ kind: 'background', searchOnly: true }) }
    else options.onRefresh({ kind: 'user', searchOnly: false })
  }
  const scheduleBg = (delay: number) => {
    clearScheduled()
    timerId = setTimer(() => {
      timerId = 0; if (pendingKind !== 'background') return
      const t = now(), w = waitMs(t)
      if (w > 0) scheduleBg(w); else execute('background', t)
    }, Math.max(0, Math.ceil(delay)))
  }
  function notify(reason: string): void {
    const t = now(), kind = classifyChangeReason(reason)
    if (kind === 'user') {
      pendingKind = 'user'; clearScheduled()
      timerId = setTimer(() => { timerId = 0; if (pendingKind === 'user') execute('user', now()) }, userMs)
      return
    }
    if (pendingKind === 'user') return
    pendingKind = 'background'
    const w = waitMs(t)
    if (w === 0) execute('background', t)
    else if (!timerId) scheduleBg(w)
  }
  return {
    notify,
    markScroll: (at?: number) => { lastScrollAt = at ?? now() },
    isScrolling: (at?: number) => (at ?? now()) - lastScrollAt < quietMs,
    cancel: () => { pendingKind = null; clearScheduled() },
  }
}

function sameArr<T>(a: readonly T[] | undefined, b: readonly T[] | undefined, eq: (x: T, y: T) => boolean): boolean {
  if (a === b) return true
  const la = a?.length ?? 0, lb = b?.length ?? 0
  if (la !== lb) return false
  for (let i = 0; i < la; i++) if (!eq(a![i], b![i])) return false
  return true
}
const sameStr = (x: string, y: string) => x === y
function sameItemSummary(a: ItemSummaryDTO, b: ItemSummaryDTO): boolean {
  if (a === b) return true
  return a.id === b.id && a.uid === b.uid && a.title === b.title && a.kind === b.kind && a.ext === b.ext
    && a.sizeBytes === b.sizeBytes && a.pixelWidth === b.pixelWidth && a.pixelHeight === b.pixelHeight && a.aspectRatio === b.aspectRatio
    && a.mountUid === b.mountUid && a.space === b.space && a.assetTier === b.assetTier && a.tierLocked === b.tierLocked
    && a.sourceUrl === b.sourceUrl && a.createdAt === b.createdAt && a.updatedAt === b.updatedAt && a.mediaUrl === b.mediaUrl
    && a.thumbUrl === b.thumbUrl && a.ocrStatus === b.ocrStatus && a.missing === b.missing
    && (a.blurhash ?? '') === (b.blurhash ?? '') && (a.previewText ?? '') === (b.previewText ?? '') && (a.hoverHtmlUrl ?? '') === (b.hoverHtmlUrl ?? '')
    && sameArr(a.dominantColors, b.dominantColors, sameStr)
}
export function sameItemGroup(a: ItemGroupDTO, b: ItemGroupDTO): boolean {
  if (a === b) return true
  return a.key === b.key && a.displayTitle === b.displayTitle && a.memberCount === b.memberCount && a.hasVideo === b.hasVideo
    && (a.hoverVideoUrl ?? '') === (b.hoverVideoUrl ?? '') && sameArr(a.tags, b.tags, sameStr)
    && sameItemSummary(a.cover, b.cover) && sameArr(a.members, b.members, sameItemSummary)
}
export function reuseUnchanged(prev: readonly ItemGroupDTO[], next: readonly ItemGroupDTO[]): ItemGroupDTO[] {
  if (!prev.length && !next.length) return prev as ItemGroupDTO[]
  if (!prev.length || !next.length) return next.slice()
  const byKey = new Map<string, ItemGroupDTO>()
  for (let i = 0; i < prev.length; i++) byKey.set(prev[i].cover.id || prev[i].key, prev[i])
  let allReused = prev.length === next.length
  const out = new Array<ItemGroupDTO>(next.length)
  for (let i = 0; i < next.length; i++) {
    const cand = next[i], old = byKey.get(cand.cover.id || cand.key)
    if (old && sameItemGroup(old, cand)) { out[i] = old; if (allReused && prev[i] !== old) allReused = false }
    else { out[i] = cand; allReused = false }
  }
  return allReused ? (prev as ItemGroupDTO[]) : out
}
