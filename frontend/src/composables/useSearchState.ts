// 022 从 App.vue 抽离的检索、两段式混合搜索与真分页状态 Composable：
// 保持 groups 为 shallowRef 不可变快照 + reuseUnchanged 结构共享，支持纯 Node 单测。

import { computed, nextTick, ref, shallowRef } from 'vue'
import type {
  ExtCountDTO, ItemGroupDTO, KindGroup, ScopeType, SearchReq, SearchResp, SearchSortBy, TagCountDTO,
} from '../types/ipc.ts'
import { appendDedup, groupKey, hasNextPage, PAGE_SIZE, refreshPageSizes } from '../utils/pager.ts'
import { reuseUnchanged } from '../utils/refreshPolicy.ts'
import {
  cancelHybridSearch, createHybridSearchState, flushHybridSearch, isCurrentHybridResponse,
  tickHybridSearch, updateHybridSearch, type HybridSearchState, type SearchDispatch,
} from '../utils/hybridSearch.ts'

export type SearchMode = 'reset' | 'refresh'

export interface SearchAnchorSnapshot {
  anchorUid: string
  offsetInViewport: number
}

export interface SearchStateOptions {
  search: (req: SearchReq) => Promise<SearchResp>
  isScrolling?: () => boolean
  captureAnchor?: () => SearchAnchorSnapshot | null
  restoreAnchor?: (anchor: SearchAnchorSnapshot | null) => void
  resetActiveScroll?: () => void
  onSelectionSync?: () => void
  onError?: (error: unknown, fallback: string) => void
  now?: () => number
  setTimeoutFn?: (fn: () => void, ms: number) => ReturnType<typeof setTimeout>
  clearTimeoutFn?: (id: ReturnType<typeof setTimeout> | undefined) => void
}

export function useSearchState(options: SearchStateOptions) {
  const nowFn = options.now ?? (() => performance.now())
  const setTimer = options.setTimeoutFn ?? ((fn, ms) => globalThis.setTimeout(fn, ms))
  const clearTimer = options.clearTimeoutFn ?? ((id) => { if (id !== undefined) globalThis.clearTimeout(id) })

  const activeScope = ref<ScopeType>('assets')
  const activeMountUid = ref('')
  const activeSubPath = ref('')
  const activePlatform = ref('')
  const assetsOnly = ref(false)
  const query = ref('')
  const semanticEnabled = ref(true)
  const kindGroup = ref<KindGroup>('')
  const selectedExts = ref<string[]>([])
  const selectedTags = ref<string[]>([])
  const selectedColors = ref<string[]>([])
  const sortBy = ref<SearchSortBy>('newest')
  const scopePinned = ref(false)

  const loading = ref(false)
  /** 021 阶段 C：浅响应式不可变快照数组（严禁原地改写元素字段），配合 reuseUnchanged 复用旧对象引用。 */
  const groups = shallowRef<ItemGroupDTO[]>([])
  const total = ref(0)
  /** 真分页状态（017 M1-A3）：revision 数据版本、nextOffset 下一页起点（-1 无下一页）。 */
  const revision = ref('')
  const nextOffset = ref(-1)
  const loadingMore = ref(false)
  const availableExts = ref<ExtCountDTO[]>([])
  const topTags = ref<TagCountDTO[]>([])

  const isTriageView = computed(() => activeScope.value === 'triage')
  const isCrossLibrarySearch = computed(() => !scopePinned.value && Boolean(query.value.trim() || kindGroup.value || selectedExts.value.length || selectedTags.value.length))
  const hasActiveFilters = computed(() => Boolean(query.value.trim() || kindGroup.value || selectedExts.value.length || selectedTags.value.length || selectedColors.value.length || assetsOnly.value))

  let activeQueryKey = ''
  let searchTimer: ReturnType<typeof setTimeout> | undefined
  let hybridSearchState: HybridSearchState = createHybridSearchState()
  let searchSeq = 0
  let searchVersion = 0
  let searchRunning = false
  let searchQueued = false
  let queuedSilent = false
  let queuedMode: SearchMode = 'reset'
  let queuedDispatch: SearchDispatch | undefined

  function buildSearchReq(
    offset = 0,
    limit = PAGE_SIZE,
    searchMode: SearchReq['searchMode'] = query.value.trim() && semanticEnabled.value ? 'hybrid' : 'keyword',
  ): SearchReq {
    const hasFilters = Boolean(query.value.trim() || kindGroup.value || selectedExts.value.length || selectedTags.value.length)
    const scope = isTriageView.value ? 'all' : activeScope.value
    const req: SearchReq = {
      query: query.value.trim(),
      scope,
      scopePinned: scopePinned.value,
      limit,
      offset,
      assetsOnly: activeScope.value === 'assets' || assetsOnly.value,
    }
    req.sortBy = sortBy.value
    req.searchMode = searchMode
    if (selectedColors.value.length) req.colors = [...selectedColors.value]
    if (activeScope.value === 'mount') {
      req.mountUid = activeMountUid.value
      if (activeSubPath.value) req.relPath = activeSubPath.value
    }
    if (activeScope.value === 'collections' && activePlatform.value) req.platform = activePlatform.value
    if (kindGroup.value) req.kindGroup = kindGroup.value
    if (selectedExts.value.length) req.exts = [...selectedExts.value]
    if (selectedTags.value.length) req.tags = [...selectedTags.value]
    if (hasFilters && !scopePinned.value) {
      req.scope = assetsOnly.value ? 'assets' : 'all'
      delete req.mountUid
      delete req.relPath
      delete req.platform
    }
    return req
  }

  /** 查询键剥离 limit/offset：revision 刷新与查询变更判断共用。 */
  function currentQueryKey(): string {
    const { limit: _limit, offset: _offset, ...rest } = buildSearchReq()
    return JSON.stringify(rest)
  }

  function acceptPageMeta(response: SearchResp) {
    total.value = response.total
    availableExts.value = response.availableExts
    topTags.value = response.topTags
    nextOffset.value = response.nextOffset
  }

  function invalidateSearch() {
    searchVersion++
  }

  async function runSearch(
    silent = false,
    mode: SearchMode = 'reset',
    searchMode: SearchReq['searchMode'] = 'keyword',
    dispatch?: SearchDispatch,
  ) {
    const seq = ++searchSeq
    const version = searchVersion
    const request = buildSearchReq(0, PAGE_SIZE, searchMode)
    const { limit: _limit, offset: _offset, ...queryWithoutPaging } = request
    const queryKey = JSON.stringify(queryWithoutPaging)
    // 查询键变化或首屏无 revision 时强制走 reset（回顶）；同查询后台变更走 refresh（锚点保位）。
    const reset = mode === 'reset' || queryKey !== activeQueryKey || !revision.value
    if (!silent) loading.value = true
    const anchor = reset ? null : (options.captureAnchor?.() ?? null)
    const previousRevision = revision.value
    let superseded = false
    const acceptDispatch = () => !dispatch || isCurrentHybridResponse(hybridSearchState, { ...dispatch, mode: searchMode === 'hybrid' ? 'hybrid' : 'keyword' })
    try {
      if (reset) {
        const response = await options.search(buildSearchReq(0, PAGE_SIZE, searchMode))
        if (seq !== searchSeq || version !== searchVersion || !acceptDispatch()) { superseded = true; return }
        groups.value = response.groups
        revision.value = response.revision
        acceptPageMeta(response)
        activeQueryKey = queryKey
        options.onSelectionSync?.()
        await nextTick()
        options.resetActiveScroll?.()
      } else {
        // 同查询刷新：按当前已载条数补拉窗口（超 1000 自动分页补拉至已载页数），revision 未变则不替换 groups 免抖动。
        const pageSizes = refreshPageSizes(groups.value.length)
        let merged: ItemGroupDTO[] = []
        let last: SearchResp | null = null
        let offset = 0
        for (const size of pageSizes) {
          const response = await options.search(buildSearchReq(offset, size, searchMode))
          if (seq !== searchSeq || version !== searchVersion || !acceptDispatch()) { superseded = true; return }
          last = response
          merged = appendDedup(merged, response.groups, groupKey)
          offset += size
          if (response.nextOffset < 0) break
        }
        if (!last) return
        acceptPageMeta(last)
        activeQueryKey = queryKey
        if (last.revision === previousRevision && merged.length === groups.value.length) return
        const reused = reuseUnchanged(groups.value, merged)
        revision.value = last.revision
        if (reused !== groups.value) {
          groups.value = reused
          options.onSelectionSync?.()
          await nextTick()
          if (!options.isScrolling?.()) options.restoreAnchor?.(anchor)
        }
      }
    } catch (error) {
      if (!superseded && seq === searchSeq && version === searchVersion && acceptDispatch()) {
        options.onError?.(error, '检索条目失败')
      }
    } finally {
      if (seq === searchSeq) loading.value = false
    }
  }

  async function requestSearch(silent = false, mode: SearchMode = 'reset', dispatch?: SearchDispatch) {
    if (searchRunning) {
      queuedSilent = silent
      queuedMode = mode
      queuedDispatch = dispatch
      searchQueued = true
      searchSeq++
      loading.value = true
      return
    }
    searchRunning = true
    try {
      let jobSilent = silent
      let jobMode = mode
      let jobDispatch = dispatch
      do {
        searchQueued = false
        const version = searchVersion
        const jobSearchMode = jobDispatch?.mode ?? (query.value.trim() && semanticEnabled.value ? 'hybrid' : 'keyword')
        await runSearch(jobSilent, jobMode, jobSearchMode, jobDispatch)
        if (searchQueued) {
          jobSilent = queuedSilent
          jobMode = queuedMode
          jobDispatch = queuedDispatch
        } else if (version !== searchVersion) {
          searchQueued = true
          jobSilent = silent
          jobMode = 'reset'
          jobDispatch = dispatch
        }
      } while (searchQueued)
    } finally {
      searchRunning = false
    }
  }

  function hybridFilterKey(): string {
    const request = buildSearchReq()
    const { query: _query, searchMode: _searchMode, limit: _limit, offset: _offset, ...filters } = request
    return JSON.stringify(filters)
  }

  function dispatchHybridTick(flush = false) {
    clearTimer(searchTimer)
    const tick = flush ? flushHybridSearch(hybridSearchState) : tickHybridSearch(hybridSearchState, nowFn())
    hybridSearchState = tick.state
    if (!tick.dispatches.length) {
      if (hybridSearchState.pending) {
        const delay = Math.max(0, Math.min(hybridSearchState.keywordReadyAt, hybridSearchState.hybridReadyAt) - nowFn())
        searchTimer = setTimer(() => dispatchHybridTick(), delay)
      }
      return
    }
    invalidateSearch()
    for (const dispatch of tick.dispatches) void requestSearch(false, 'reset', dispatch)
  }

  function scheduleSearch(immediate = false) {
    hybridSearchState = updateHybridSearch(hybridSearchState, {
      query: query.value,
      semanticEnabled: semanticEnabled.value,
      filterKey: hybridFilterKey(),
      immediate,
    }, nowFn())
    dispatchHybridTick()
  }

  function submitHybridSearch() {
    dispatchHybridTick(true)
  }

  function cancelPendingHybridSearch() {
    hybridSearchState = cancelHybridSearch(hybridSearchState)
    clearTimer(searchTimer)
  }

  function primeImmediateHybridSearch() {
    hybridSearchState = updateHybridSearch(hybridSearchState, {
      query: query.value,
      semanticEnabled: semanticEnabled.value,
      filterKey: hybridFilterKey(),
      immediate: true,
    }, nowFn())
  }

  function searchNow(silent = false, mode: SearchMode = 'reset') {
    cancelPendingHybridSearch()
    primeImmediateHybridSearch()
    return requestSearch(silent, mode)
  }

  function refreshSearch() {
    invalidateSearch()
    void searchNow(true, 'refresh')
  }

  /** 滚动距底部续载：Gallery/CollectionsFeed 在距底 <= 2 视口高时触发，沿用最终检索模式。 */
  async function loadMore() {
    if (loadingMore.value || searchRunning) return
    if (!hasNextPage({ nextOffset: nextOffset.value, loadingMore: loadingMore.value, loadedCount: groups.value.length })) return
    const seq = searchSeq
    const version = searchVersion
    const queryKey = activeQueryKey
    const offset = nextOffset.value
    loadingMore.value = true
    try {
      const response = await options.search(buildSearchReq(offset, PAGE_SIZE))
      if (seq !== searchSeq || version !== searchVersion || queryKey !== currentQueryKey()) return
      if (response.revision !== revision.value) { refreshSearch(); return }
      groups.value = appendDedup(groups.value, response.groups, groupKey)
      acceptPageMeta(response)
    } catch (error) {
      options.onError?.(error, '加载更多条目失败')
    } finally {
      loadingMore.value = false
    }
  }

  function toggleColor(color: string) {
    if (!color) { selectedColors.value = []; return }
    selectedColors.value = selectedColors.value.includes(color)
      ? selectedColors.value.filter((item) => item !== color)
      : [...selectedColors.value, color]
  }

  function toggleAssetsOnly() {
    if (activeScope.value === 'assets') { activeScope.value = 'all'; assetsOnly.value = false }
    else if (activeScope.value === 'all') { activeScope.value = 'assets'; assetsOnly.value = false }
    else assetsOnly.value = !assetsOnly.value
    void searchNow()
  }

  function toggleExt(ext: string) {
    selectedExts.value = selectedExts.value.includes(ext)
      ? selectedExts.value.filter((item) => item !== ext)
      : [...selectedExts.value, ext]
    void searchNow()
  }

  function toggleTag(tag: string) {
    selectedTags.value = selectedTags.value.includes(tag)
      ? selectedTags.value.filter((item) => item !== tag)
      : [...selectedTags.value, tag]
    void searchNow()
  }

  function clearFilters() {
    query.value = ''
    kindGroup.value = ''
    selectedExts.value = []
    selectedTags.value = []
    selectedColors.value = []
    assetsOnly.value = false
    activeSubPath.value = ''
    void searchNow()
  }

  function disposeSearchTimers() {
    cancelPendingHybridSearch()
  }

  return {
    activeScope,
    activeMountUid,
    activeSubPath,
    activePlatform,
    assetsOnly,
    query,
    semanticEnabled,
    kindGroup,
    selectedExts,
    selectedTags,
    selectedColors,
    sortBy,
    scopePinned,
    loading,
    groups,
    total,
    revision,
    nextOffset,
    loadingMore,
    availableExts,
    topTags,
    isTriageView,
    isCrossLibrarySearch,
    hasActiveFilters,
    buildSearchReq,
    currentQueryKey,
    invalidateSearch,
    runSearch,
    requestSearch,
    scheduleSearch,
    submitHybridSearch,
    cancelPendingHybridSearch,
    searchNow,
    refreshSearch,
    loadMore,
    toggleColor,
    toggleAssetsOnly,
    toggleExt,
    toggleTag,
    clearFilters,
    disposeSearchTimers,
  }
}
