import type { ItemGroupDTO, ItemSummaryDTO } from '../types/ipc'

export const BACKGROUND_THROTTLE_MS = 1000, USER_DEBOUNCE_MS = 120, SCROLL_QUIET_MS = 300, DETAIL_DEBOUNCE_MS = 50, DETAIL_BURST_WINDOW_MS = 120
export const BACKGROUND_DERIVED_REASONS: ReadonlySet<string> = new Set(['thumb', 'ocr', 'visual', 'embeddings', 'ai:summary'])
const SEARCH_TEXT_REASONS: ReadonlySet<string> = new Set(['ocr', 'embeddings', 'ai:summary'])
const THUMB_VISUAL_REASONS: ReadonlySet<string> = new Set(['thumb', 'visual'])
const NON_THUMB_EXTS: ReadonlySet<string> = new Set(['.ttf', '.otf', '.woff', '.woff2', '.epub'])

export type RefreshKind = 'background' | 'user'
export interface RefreshAction { kind: RefreshKind; searchOnly: boolean }
export type BackgroundRefreshPlan = 'skip' | 'window' | 'full'
export interface BackgroundRefreshContext { hasSearchQuery: boolean; hasColorFilter: boolean; hasPendingThumbs: boolean; loadedCount: number }
export interface RefreshSchedulerOptions {
  backgroundThrottleMs?: number; userDebounceMs?: number; scrollQuietMs?: number
  now?: () => number; setTimer?: (fn: () => void, ms: number) => number; clearTimer?: (id: number) => void
  onRefresh: (action: RefreshAction, reasons?: readonly string[]) => void
}
export const classifyChangeReason = (reason: string): RefreshKind => BACKGROUND_DERIVED_REASONS.has((reason || '').trim().toLowerCase()) ? 'background' : 'user'

export function createRefreshScheduler(options: RefreshSchedulerOptions) {
  const bgMs = options.backgroundThrottleMs ?? BACKGROUND_THROTTLE_MS, userMs = options.userDebounceMs ?? USER_DEBOUNCE_MS, quietMs = options.scrollQuietMs ?? SCROLL_QUIET_MS
  const now = options.now ?? (() => Date.now()), setTimer = options.setTimer ?? ((fn, ms) => globalThis.setTimeout(fn, ms) as unknown as number), clearTimer = options.clearTimer ?? ((id) => globalThis.clearTimeout(id))
  let lastBgAt = -Infinity, lastScrollAt = -Infinity, pendingKind: RefreshKind | null = null, timerId = 0
  const pendingReasons = new Set<string>()
  const clearScheduled = () => { if (timerId) { clearTimer(timerId); timerId = 0 } }
  const waitMs = (t: number) => Math.max(0, lastBgAt + bgMs - t, lastScrollAt + quietMs - t)
  const execute = (kind: RefreshKind, t: number) => {
    const reasons = [...pendingReasons]; pendingKind = null; pendingReasons.clear(); clearScheduled()
    if (kind === 'background') { lastBgAt = t; options.onRefresh({ kind: 'background', searchOnly: true }, reasons) }
    else options.onRefresh({ kind: 'user', searchOnly: false }, reasons)
  }
  const scheduleBg = (delay: number) => {
    clearScheduled()
    timerId = setTimer(() => { timerId = 0; if (pendingKind !== 'background') return; const t = now(), w = waitMs(t); if (w > 0) scheduleBg(w); else execute('background', t) }, Math.max(0, Math.ceil(delay)))
  }
  function notify(reason: string): void {
    const t = now(), norm = (reason || '').trim().toLowerCase(), kind = classifyChangeReason(norm)
    if (norm) pendingReasons.add(norm)
    if (kind === 'user') { pendingKind = 'user'; clearScheduled(); timerId = setTimer(() => { timerId = 0; if (pendingKind === 'user') execute('user', now()) }, userMs); return }
    if (pendingKind === 'user') return
    pendingKind = 'background'; const w = waitMs(t); if (w === 0) execute('background', t); else if (!timerId) scheduleBg(w)
  }
  return { notify, markScroll: (at?: number) => { lastScrollAt = at ?? now() }, isScrolling: (at?: number) => (at ?? now()) - lastScrollAt < quietMs, cancel: () => { pendingKind = null; pendingReasons.clear(); clearScheduled() } }
}

export function groupNeedsThumb(group: ItemGroupDTO): boolean {
  const c = group.cover
  if (c.missing || c.kind === 'note' || c.kind === 'archive' || ((c.kind === 'text' || c.kind === 'code') && Boolean(c.previewText)) || (c.ext && NON_THUMB_EXTS.has(c.ext.toLowerCase()))) return false
  return !c.thumbUrl || (c.kind === 'image' && !c.blurhash?.trim())
}
export function hasPendingThumbsInWindow(groups: readonly ItemGroupDTO[], offset: number, limit: number): boolean {
  const start = Math.max(0, Math.floor(offset) || 0), end = Math.min(groups.length, start + Math.max(0, Math.floor(limit) || 0))
  for (let i = start; i < end; i++) if (groupNeedsThumb(groups[i])) return true
  return false
}
export function decideBackgroundRefresh(reasons: readonly string[] | undefined, ctx: BackgroundRefreshContext): BackgroundRefreshPlan {
  if (!reasons || !reasons.length) return ctx.loadedCount > 0 ? 'window' : 'full'
  let hasSearchReason = false, hasThumbVisual = false, hasVisual = false
  for (let i = 0; i < reasons.length; i++) {
    const r = (reasons[i] || '').trim().toLowerCase(); if (!BACKGROUND_DERIVED_REASONS.has(r)) return 'full'
    if (SEARCH_TEXT_REASONS.has(r)) hasSearchReason = true; if (THUMB_VISUAL_REASONS.has(r)) hasThumbVisual = true; if (r === 'visual') hasVisual = true
  }
  if ((ctx.hasSearchQuery && (hasSearchReason || hasVisual)) || (ctx.hasColorFilter && hasVisual)) return 'full'
  return hasThumbVisual && ctx.hasPendingThumbs && ctx.loadedCount > 0 ? 'window' : 'skip'
}

const sameStr = (x: string, y: string) => x === y
function sameArr<T>(a: readonly T[] | undefined, b: readonly T[] | undefined, eq: (x: T, y: T) => boolean): boolean {
  if (a === b) return true
  const la = a?.length ?? 0; if (la !== (b?.length ?? 0)) return false
  for (let i = 0; i < la; i++) if (!eq(a![i], b![i])) return false
  return true
}
const sameItemSummary = (a: ItemSummaryDTO, b: ItemSummaryDTO) => a === b || (
  a.id === b.id && a.uid === b.uid && a.title === b.title && a.kind === b.kind && a.ext === b.ext && a.sizeBytes === b.sizeBytes
  && a.pixelWidth === b.pixelWidth && a.pixelHeight === b.pixelHeight && a.aspectRatio === b.aspectRatio && a.mountUid === b.mountUid
  && a.space === b.space && a.assetTier === b.assetTier && a.tierLocked === b.tierLocked && a.sourceUrl === b.sourceUrl
  && a.createdAt === b.createdAt && a.updatedAt === b.updatedAt && a.mediaUrl === b.mediaUrl && a.thumbUrl === b.thumbUrl
  && a.ocrStatus === b.ocrStatus && a.missing === b.missing && (a.blurhash ?? '') === (b.blurhash ?? '')
  && (a.previewText ?? '') === (b.previewText ?? '') && (a.hoverHtmlUrl ?? '') === (b.hoverHtmlUrl ?? '') && sameArr(a.dominantColors, b.dominantColors, sameStr)
)
export const sameItemGroup = (a: ItemGroupDTO, b: ItemGroupDTO) => a === b || (
  a.key === b.key && a.displayTitle === b.displayTitle && a.memberCount === b.memberCount && a.hasVideo === b.hasVideo
  && (a.hoverVideoUrl ?? '') === (b.hoverVideoUrl ?? '') && sameArr(a.tags, b.tags, sameStr) && sameItemSummary(a.cover, b.cover) && sameArr(a.members, b.members, sameItemSummary)
)
export function reuseUnchanged(prev: readonly ItemGroupDTO[], next: readonly ItemGroupDTO[]): ItemGroupDTO[] {
  if (!prev.length && !next.length) return prev as ItemGroupDTO[]
  if (!prev.length || !next.length) return next.slice()
  const byKey = new Map<string, ItemGroupDTO>(); for (let i = 0; i < prev.length; i++) byKey.set(prev[i].cover.id || prev[i].key, prev[i])
  let allReused = prev.length === next.length
  const out = new Array<ItemGroupDTO>(next.length)
  for (let i = 0; i < next.length; i++) {
    const cand = next[i], old = byKey.get(cand.cover.id || cand.key)
    if (old && sameItemGroup(old, cand)) { out[i] = old; if (allReused && prev[i] !== old) allReused = false } else { out[i] = cand; allReused = false }
  }
  return allReused ? (prev as ItemGroupDTO[]) : out
}
export function patchGroupsWindow(prev: readonly ItemGroupDTO[], incoming: readonly ItemGroupDTO[]): ItemGroupDTO[] {
  if (!prev.length || !incoming.length) return prev as ItemGroupDTO[]
  const byId = new Map<string, ItemGroupDTO>(); for (let i = 0; i < incoming.length; i++) byId.set(incoming[i].cover.id || incoming[i].key, incoming[i])
  let out: ItemGroupDTO[] | null = null
  for (let i = 0; i < prev.length; i++) {
    const old = prev[i], cand = byId.get(old.cover.id || old.key)
    if (!cand || sameItemGroup(old, cand)) continue
    if (!out) out = prev.slice(); out[i] = cand
  }
  return out ?? (prev as ItemGroupDTO[])
}
export interface DetailLoaderOptions<T> {
  fetch: (id: string) => Promise<T>; onResolve: (id: string, detail: T) => void; onError?: (error: unknown) => void; onLoadingChange?: (loading: boolean) => void
  debounceMs?: number; burstWindowMs?: number; now?: () => number; setTimer?: (fn: () => void, ms: number) => ReturnType<typeof setTimeout>; clearTimer?: (id: ReturnType<typeof setTimeout>) => void
}
export function createDetailLoader<T>(options: DetailLoaderOptions<T>) {
  const debounceMs = options.debounceMs ?? DETAIL_DEBOUNCE_MS, burstWindowMs = options.burstWindowMs ?? DETAIL_BURST_WINDOW_MS
  const now = options.now ?? (() => performance.now()), setTimer = options.setTimer ?? ((fn, ms) => globalThis.setTimeout(fn, ms)), clearTimer = options.clearTimer ?? ((id) => globalThis.clearTimeout(id))
  let seq = 0, lastRequestAt = -Infinity, timerId: ReturnType<typeof setTimeout> | undefined
  const clearPending = () => { if (timerId !== undefined) { clearTimer(timerId); timerId = undefined } }
  const run = async (id: string, token: number) => {
    options.onLoadingChange?.(true)
    try { const detail = await options.fetch(id); if (token === seq) options.onResolve(id, detail) }
    catch (err) { if (token === seq) options.onError?.(err) }
    finally { if (token === seq) options.onLoadingChange?.(false) }
  }
  function load(id: string, immediate = false): void {
    clearPending(); const token = ++seq; if (!id) { options.onLoadingChange?.(false); return }
    const t = now(), delay = immediate ? 0 : (t - lastRequestAt < burstWindowMs) ? debounceMs : 0; lastRequestAt = t
    if (delay > 0) timerId = setTimer(() => { timerId = undefined; if (token === seq) void run(id, token) }, delay)
    else queueMicrotask(() => { if (token === seq) void run(id, token) })
  }
  return { load, cancel: () => { clearPending(); seq++; options.onLoadingChange?.(false) } }
}
