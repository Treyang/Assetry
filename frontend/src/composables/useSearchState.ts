import { computed, nextTick, ref, shallowRef, triggerRef } from 'vue'
import type { ExtCountDTO, ItemGroupDTO, KindGroup, ScopeType, SearchReq, SearchResp, SearchSortBy, TagCountDTO } from '../types/ipc.ts'
import { appendDedup, groupKey, hasNextPage, PAGE_SIZE, refreshPageSizes, visibleRefreshWindow } from '../utils/pager.ts'
import { hasPendingThumbsInWindow, patchGroupsWindow, reuseUnchanged } from '../utils/refreshPolicy.ts'
import { cancelHybridSearch, createHybridSearchState, flushHybridSearch, isCurrentHybridResponse, tickHybridSearch, updateHybridSearch, type HybridSearchState, type SearchDispatch } from '../utils/hybridSearch.ts'

export type SearchMode = 'reset' | 'refresh'
export interface SearchAnchorSnapshot { anchorUid: string; offsetInViewport: number }
export interface SearchStateOptions {
  search: (req: SearchReq) => Promise<SearchResp>
  isScrolling?: () => boolean; captureAnchor?: () => SearchAnchorSnapshot | null; restoreAnchor?: (anchor: SearchAnchorSnapshot | null) => void
  resetActiveScroll?: () => void; onSelectionSync?: () => void; onError?: (error: unknown, fallback: string) => void
  now?: () => number; setTimeoutFn?: (fn: () => void, ms: number) => ReturnType<typeof setTimeout>; clearTimeoutFn?: (id: ReturnType<typeof setTimeout> | undefined) => void
}

export function useSearchState(options: SearchStateOptions) {
  const nowFn = options.now ?? (() => performance.now()), setTimer = options.setTimeoutFn ?? ((fn, ms) => globalThis.setTimeout(fn, ms))
  const clearTimer = options.clearTimeoutFn ?? ((id) => { if (id !== undefined) globalThis.clearTimeout(id) })
  const activeScope = ref<ScopeType>('assets'), activeMountUid = ref(''), activeSubPath = ref(''), activePlatform = ref('')
  const assetsOnly = ref(false), query = ref(''), semanticEnabled = ref(true), kindGroup = ref<KindGroup>('')
  const relatedTag = ref('')
  const selectedExts = ref<string[]>([]), selectedTags = ref<string[]>([]), selectedTagsAny = ref<string[]>([]), selectedTagsNot = ref<string[]>([]), selectedColors = ref<string[]>([])
  const sortBy = ref<SearchSortBy>('newest'), scopePinned = ref(false), loading = ref(false)
  // 截屏轻量抽屉的时间档位（今天 / 本周 / 清理档位）折算出的 created_at 上下界，0 表示不限。
  const createdAfter = ref(0), createdBefore = ref(0)
  const groups = shallowRef<ItemGroupDTO[]>([]), groupById = shallowRef<ReadonlyMap<string, ItemGroupDTO>>(new Map()), groupIndexById = shallowRef<ReadonlyMap<string, number>>(new Map())
  const total = ref(0), revision = ref(''), nextOffset = ref(-1), loadingMore = ref(false), availableExts = shallowRef<ExtCountDTO[]>([]), topTags = shallowRef<TagCountDTO[]>([])
  const isCrossLibrarySearch = computed(() => !scopePinned.value && Boolean(query.value.trim() || kindGroup.value || selectedExts.value.length || selectedTags.value.length || selectedTagsAny.value.length || selectedTagsNot.value.length))
  const hasActiveFilters = computed(() => Boolean(query.value.trim() || kindGroup.value || selectedExts.value.length || selectedTags.value.length || selectedTagsAny.value.length || selectedTagsNot.value.length || selectedColors.value.length || assetsOnly.value))

  let activeQueryKey = '', searchTimer: ReturnType<typeof setTimeout> | undefined, hybridSearchState: HybridSearchState = createHybridSearchState()
  let searchSeq = 0, searchVersion = 0, searchRunning = false, searchQueued = false, queuedSilent = false, queuedMode: SearchMode = 'reset', queuedDispatch: SearchDispatch | undefined, windowRefreshRunning = false

  function rebuildGroupIndex(list: readonly ItemGroupDTO[]) {
    const byId = new Map<string, ItemGroupDTO>(), byIdx = new Map<string, number>()
    for (let i = 0; i < list.length; i++) { const g = list[i], id = g.cover.id; byId.set(id, g); byIdx.set(id, i) }
    groupById.value = byId; groupIndexById.value = byIdx
  }
  function appendGroupIndex(list: readonly ItemGroupDTO[], prevLen: number) {
    if (list.length <= prevLen) return
    const byId = groupById.value as Map<string, ItemGroupDTO>, byIdx = groupIndexById.value as Map<string, number>
    for (let i = prevLen; i < list.length; i++) { const g = list[i], id = g.cover.id; byId.set(id, g); byIdx.set(id, i) }
    triggerRef(groupById); triggerRef(groupIndexById)
  }
  function patchGroupIndex(prev: readonly ItemGroupDTO[], next: readonly ItemGroupDTO[]) {
    const byId = groupById.value as Map<string, ItemGroupDTO>; let changed = false
    for (let i = 0; i < next.length; i++) if (next[i] !== prev[i]) { byId.set(next[i].cover.id, next[i]); changed = true }
    if (changed) triggerRef(groupById)
  }
  const defaultMode = (): SearchReq['searchMode'] => query.value.trim() && semanticEnabled.value ? 'hybrid' : 'keyword'
  function buildSearchReq(offset = 0, limit = PAGE_SIZE, searchMode: SearchReq['searchMode'] = defaultMode()): SearchReq {
    const hasFilters = Boolean(query.value.trim() || kindGroup.value || selectedExts.value.length || selectedTags.value.length || selectedTagsAny.value.length || selectedTagsNot.value.length)
    const req: SearchReq = { query: query.value.trim(), scope: activeScope.value, scopePinned: scopePinned.value, limit, offset, assetsOnly: activeScope.value === 'assets' || assetsOnly.value, sortBy: sortBy.value, searchMode }
    if (selectedColors.value.length) req.colors = [...selectedColors.value]
    if (createdAfter.value > 0) req.createdAfter = createdAfter.value
    if (createdBefore.value > 0) req.createdBefore = createdBefore.value
    if (activeScope.value === 'mount') { req.mountUid = activeMountUid.value; if (activeSubPath.value) req.relPath = activeSubPath.value }
    if (activeScope.value === 'collections' && activePlatform.value) req.platform = activePlatform.value
    if (kindGroup.value) req.kindGroup = kindGroup.value
    if (selectedExts.value.length) req.exts = [...selectedExts.value]
    if (relatedTag.value && selectedTags.value.length === 1 && selectedTags.value[0] === relatedTag.value && !req.query) req.relatedTag = relatedTag.value
    else {
      if (selectedTags.value.length) req.tags = [...selectedTags.value]
      if (selectedTagsAny.value.length) req.tagsAny = [...selectedTagsAny.value]
      if (selectedTagsNot.value.length) req.tagsNot = [...selectedTagsNot.value]
    }
    if (hasFilters && !scopePinned.value) { req.scope = assetsOnly.value ? 'assets' : 'all'; delete req.mountUid; delete req.relPath; delete req.platform }
    return req
  }
  const currentQueryKey = () => { const { limit: _l, offset: _o, ...rest } = buildSearchReq(); return JSON.stringify(rest) }
  const acceptPageMeta = (r: SearchResp) => { total.value = r.total; availableExts.value = r.availableExts; topTags.value = r.topTags; nextOffset.value = r.nextOffset }
  const invalidateSearch = () => { searchVersion++ }
  const winFor = (anchorUid?: string | null) => visibleRefreshWindow(groups.value.length, anchorUid ? (groupIndexById.value.get(anchorUid) ?? 0) : 0)
  const hasPendingThumbsNear = (anchorUid?: string | null) => { if (!groups.value.length) return false; const { offset, limit } = winFor(anchorUid); return hasPendingThumbsInWindow(groups.value, offset, limit) }

  async function refreshWindow(anchorUid?: string | null): Promise<boolean> {
    if (searchRunning || windowRefreshRunning || !groups.value.length || !revision.value) return false
    const { offset, limit } = winFor(anchorUid)
    if (!hasPendingThumbsInWindow(groups.value, offset, limit)) return false
    const version = searchVersion, qk = activeQueryKey; windowRefreshRunning = true
    try {
      const resp = await options.search(buildSearchReq(offset, limit, defaultMode()))
      if (version !== searchVersion || qk !== activeQueryKey) return false
      if (resp.total === total.value) revision.value = resp.revision
      const prev = groups.value, patched = patchGroupsWindow(prev, resp.groups)
      if (patched !== prev) { groups.value = patched; patchGroupIndex(prev, patched); return true }
      return false
    } catch { return false }
    finally { windowRefreshRunning = false }
  }

  async function runSearch(silent = false, mode: SearchMode = 'reset', searchMode: SearchReq['searchMode'] = 'keyword', dispatch?: SearchDispatch) {
    const seq = ++searchSeq, version = searchVersion, { limit: _l, offset: _o, ...noPage } = buildSearchReq(0, PAGE_SIZE, searchMode)
    const queryKey = JSON.stringify(noPage), reset = mode === 'reset' || queryKey !== activeQueryKey || !revision.value
    if (!silent) loading.value = true
    const anchor = reset ? null : (options.captureAnchor?.() ?? null), prevRev = revision.value
    let superseded = false
    const accept = () => !dispatch || isCurrentHybridResponse(hybridSearchState, { ...dispatch, mode: searchMode === 'hybrid' ? 'hybrid' : 'keyword' })
    try {
      if (reset) {
        const resp = await options.search(buildSearchReq(0, PAGE_SIZE, searchMode))
        if (seq !== searchSeq || version !== searchVersion || !accept()) { superseded = true; return }
        groups.value = resp.groups; rebuildGroupIndex(resp.groups); revision.value = resp.revision; acceptPageMeta(resp); activeQueryKey = queryKey
        options.onSelectionSync?.(); await nextTick(); options.resetActiveScroll?.()
      } else {
        const merged: ItemGroupDTO[] = [], seen = new Set<string>(); let last: SearchResp | null = null, offset = 0
        for (const size of refreshPageSizes(groups.value.length)) {
          const resp = await options.search(buildSearchReq(offset, size, searchMode))
          if (seq !== searchSeq || version !== searchVersion || !accept()) { superseded = true; return }
          last = resp
          for (let i = 0; i < resp.groups.length; i++) { const g = resp.groups[i], k = groupKey(g); if (!seen.has(k)) { seen.add(k); merged.push(g) } }
          offset += size; if (resp.nextOffset < 0) break
        }
        if (!last) return
        acceptPageMeta(last); activeQueryKey = queryKey
        if (last.revision === prevRev && merged.length === groups.value.length) return
        const reused = reuseUnchanged(groups.value, merged); revision.value = last.revision
        if (reused !== groups.value) { groups.value = reused; rebuildGroupIndex(reused); options.onSelectionSync?.(); await nextTick(); if (!options.isScrolling?.()) options.restoreAnchor?.(anchor) }
      }
    } catch (err) { if (!superseded && seq === searchSeq && version === searchVersion && accept()) options.onError?.(err, '检索条目失败') }
    finally { if (seq === searchSeq) loading.value = false }
  }

  async function requestSearch(silent = false, mode: SearchMode = 'reset', dispatch?: SearchDispatch) {
    if (searchRunning) { queuedSilent = silent; queuedMode = mode; queuedDispatch = dispatch; searchQueued = true; searchSeq++; loading.value = true; return }
    searchRunning = true
    try {
      let s = silent, m = mode, d = dispatch
      do {
        searchQueued = false; const v = searchVersion
        await runSearch(s, m, d?.mode ?? defaultMode(), d)
        if (searchQueued) { s = queuedSilent; m = queuedMode; d = queuedDispatch }
        else if (v !== searchVersion) { searchQueued = true; s = silent; m = 'reset'; d = dispatch }
      } while (searchQueued)
    } finally { searchRunning = false }
  }

  const hybridFilterKey = () => { const { query: _q, searchMode: _m, limit: _l, offset: _o, ...filters } = buildSearchReq(); return JSON.stringify(filters) }
  function dispatchHybridTick(flush = false) {
    clearTimer(searchTimer)
    const tick = flush ? flushHybridSearch(hybridSearchState) : tickHybridSearch(hybridSearchState, nowFn()); hybridSearchState = tick.state
    if (!tick.dispatches.length) {
      if (hybridSearchState.pending) searchTimer = setTimer(() => dispatchHybridTick(), Math.max(0, Math.min(hybridSearchState.keywordReadyAt, hybridSearchState.hybridReadyAt) - nowFn()))
      return
    }
    invalidateSearch(); for (const d of tick.dispatches) void requestSearch(false, 'reset', d)
  }
  const scheduleSearch = (immediate = false) => { hybridSearchState = updateHybridSearch(hybridSearchState, { query: query.value, semanticEnabled: semanticEnabled.value, filterKey: hybridFilterKey(), immediate }, nowFn()); dispatchHybridTick() }
  const submitHybridSearch = () => dispatchHybridTick(true)
  const cancelPendingHybridSearch = () => { hybridSearchState = cancelHybridSearch(hybridSearchState); clearTimer(searchTimer) }
  const searchNow = (silent = false, mode: SearchMode = 'reset') => { cancelPendingHybridSearch(); hybridSearchState = updateHybridSearch(hybridSearchState, { query: query.value, semanticEnabled: semanticEnabled.value, filterKey: hybridFilterKey(), immediate: true }, nowFn()); return requestSearch(silent, mode) }
  const refreshSearch = () => { invalidateSearch(); void searchNow(true, 'refresh') }

  async function loadMore() {
    if (loadingMore.value || searchRunning || !hasNextPage({ nextOffset: nextOffset.value, loadingMore: loadingMore.value, loadedCount: groups.value.length })) return
    const seq = searchSeq, version = searchVersion, qk = activeQueryKey, offset = nextOffset.value; loadingMore.value = true
    try {
      const resp = await options.search(buildSearchReq(offset, PAGE_SIZE))
      if (seq !== searchSeq || version !== searchVersion || qk !== currentQueryKey()) return
      if (resp.revision !== revision.value) { refreshSearch(); return }
      const prevLen = groups.value.length, next = appendDedup(groups.value, resp.groups, groupKey)
      groups.value = next; appendGroupIndex(next, prevLen); acceptPageMeta(resp)
    } catch (err) { options.onError?.(err, '加载更多条目失败') }
    finally { loadingMore.value = false }
  }
  const toggleItem = (arr: { value: string[] }, v: string) => { arr.value = arr.value.includes(v) ? arr.value.filter((x) => x !== v) : [...arr.value, v] }
  const toggleColor = (c: string) => { if (!c) selectedColors.value = []; else toggleItem(selectedColors, c) }
  const toggleExt = (ext: string) => { toggleItem(selectedExts, ext); void searchNow() }
  const toggleTag = (tag: string) => { relatedTag.value = ''; selectedTagsAny.value = []; selectedTagsNot.value = []; toggleItem(selectedTags, tag); void searchNow() }
  const clearFilters = () => { relatedTag.value = ''; query.value = ''; kindGroup.value = ''; selectedExts.value = []; selectedTags.value = []; selectedTagsAny.value = []; selectedTagsNot.value = []; selectedColors.value = []; assetsOnly.value = false; activeSubPath.value = ''; void searchNow() }

  return {
    activeScope, activeMountUid, activeSubPath, activePlatform, assetsOnly, query, semanticEnabled, kindGroup, selectedExts, selectedTags, selectedTagsAny, selectedTagsNot, selectedColors, sortBy, scopePinned, createdAfter, createdBefore,
    loading, groups, groupById, groupIndexById, total, revision, nextOffset, loadingMore, availableExts, topTags, isCrossLibrarySearch, hasActiveFilters,
    relatedTag, buildSearchReq, currentQueryKey, invalidateSearch, hasPendingThumbsNear, refreshWindow, runSearch, requestSearch, scheduleSearch, submitHybridSearch, cancelPendingHybridSearch, searchNow, refreshSearch, loadMore,
    toggleColor, toggleExt, toggleTag, clearFilters, disposeSearchTimers: cancelPendingHybridSearch,
  }
}
