<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, shallowRef, watch } from 'vue'
import { assetryClient, EMPTY_BOOTSTRAP, EMPTY_PREFERENCES, isDesktopConnected, normalizeSmartViews } from './api/client'
import AssetTreeStage from './components/AssetTreeStage.vue'
import BatchBar from './components/BatchBar.vue'
import CollectionsFeed from './components/CollectionsFeed.vue'
import ContextMenu from './components/ContextMenu.vue'
import DocsWorkbench from './components/DocsWorkbench.vue'
import GalleryView from './components/GalleryView.vue'
import IconSvg from './components/IconSvg.vue'
import InspectorPanel from './components/InspectorPanel.vue'
import TriageDeckView from './components/TriageDeckView.vue'
import RediscoverStrip from './components/RediscoverStrip.vue'
import MiniPopoverView from './components/MiniPopoverView.vue'
import ModalDialogs, { type PendingDeleteConfirm } from './components/ModalDialogs.vue'
import PluginSlotHost from './components/PluginSlotHost.vue'
import SettingsModal from './components/SettingsModal.vue'
import SidebarNav from './components/SidebarNav.vue'
import TopToolbar from './components/TopToolbar.vue'
import type {
  BootstrapDTO, BridgeStatusDTO, CaptureStatusDTO, CopyRefKind, CorruptStateDTO, ExtCountDTO,
  GridViewMode, ItemDetailDTO, ItemGroupDTO, KindGroup, MountCapability, OpenAction, OpenPluginPageEvent,
  PluginInfoDTO, PreferencesDTO, ScopeType, SearchReq, SearchResp, SearchSortBy, SmartViewPreset, TagCountDTO, TreeNodeDTO,
} from './types/ipc'
import { enabledSidebarPages, matchInspectorSections, matchMountViews, type PluginSidebarEntry } from './utils/pluginSlot'
import { copyToClipboard, isEditableElement, isMountWritable, itemIsReadOnly, kindGroupLabel, clearStoredSmartViews, loadSmartViews, markSmartViewsMigrated, saveSmartViews, smartViewsMigrationDone } from './utils/format'
import { appendDedup, groupKey, hasNextPage, PAGE_SIZE, refreshPageSizes } from './utils/pager'
import { createRefreshScheduler, reuseUnchanged } from './utils/refreshPolicy'
import type { ScrollAnchor } from './utils/virtualLayout'
import { applyPreferencesTheme, resolveTheme } from './utils/theme'
import { cancelHybridSearch, createHybridSearchState, flushHybridSearch, isCurrentHybridResponse, tickHybridSearch, updateHybridSearch, type HybridSearchState, type SearchDispatch } from './utils/hybridSearch'

const connected = ref(isDesktopConnected())
/** 017 M3 受信迷你浮窗路由：#\/mini/<entry> 时仅渲染极简迷你面板（MiniPopoverView 自理数据）。 */
const miniHash = ref(window.location.hash)
const miniEntry = computed(() => {
  const match = miniHash.value.match(/^#\/mini\/([a-z0-9-]+)$/)
  return match ? match[1] : ''
})
const isMini = computed(() => miniEntry.value !== '')
function onHashChange() { miniHash.value = window.location.hash }
let systemTheme: MediaQueryList | null = null
function onSystemThemeChange() { if (resolveTheme(preferences.value).mode === 'system') applyPreferencesTheme(preferences.value) }
const bootstrap = ref<BootstrapDTO>(structuredClone(EMPTY_BOOTSTRAP))
const preferences = ref<PreferencesDTO>({ ...EMPTY_PREFERENCES })
const bridge = ref<BridgeStatusDTO>({ running: false, port: 0, pairedCount: 0 })
const corrupt = ref<CorruptStateDTO>({ isActive: false, errorText: '', latestBackupPath: '', readOnlyMode: false })
/** 017 M4 截屏接管冲突条：启动检测到冲突时顶部展示一次，可一键去设置处理或关闭。 */
const captureConflict = ref<CaptureStatusDTO | null>(null)
const captureConflictDismissed = ref(false)
async function refreshCaptureConflict() {
  if (!connected.value) return
  try {
    const status = await assetryClient.getCaptureStatus()
    captureConflict.value = status.conflictKind ? status : null
  } catch { captureConflict.value = null }
}
const activeScope = ref<ScopeType>('assets')
const activeMountUid = ref('')
const activeSubPath = ref('')
const activePlatform = ref('')
const assetsOnly = ref(false)
const query = ref('')
const semanticEnabled = ref(true)
const triageCount = ref(0)
const triageRef = ref<InstanceType<typeof TriageDeckView> | null>(null)
const kindGroup = ref<KindGroup>('')
const selectedExts = ref<string[]>([])
const selectedTags = ref<string[]>([])
const scopePinned = ref(false)
const loading = ref(false)
/** 021 阶段 C：浅响应式不可变快照数组（严禁原地改写元素字段），配合 reuseUnchanged 复用旧对象引用。 */
const groups = shallowRef<ItemGroupDTO[]>([])
const total = ref(0)
/** 真分页状态（017 M1-A3）：revision 数据版本、nextOffset 下一页起点（-1 无下一页）。 */
const revision = ref('')
const nextOffset = ref(-1)
const loadingMore = ref(false)
let activeQueryKey = ''
const availableExts = ref<ExtCountDTO[]>([])
const topTags = ref<TagCountDTO[]>([])
const treeByMount = reactive<Record<string, TreeNodeDTO[]>>({})
const treeLoading = reactive<Record<string, boolean>>({})
const selectedIds = ref<Set<string>>(new Set())
const primarySelectedId = ref<string | null>(null)
const lastAnchorId = ref<string | null>(null)
const inspectorEnabled = ref(true)
// ---- 018 M1a Pond Island 壳体与四视图状态（界面状态不回流 core，仅前端 + preferences.json） ----
const sidebarOpen = ref(true)
const sidebarWidth = ref(220)
const inspectorWidth = ref(300)
const layoutFrozen = ref(false)
const gridView = ref<GridViewMode>(preferences.value.gridView ?? 'masonry')
const gridDensity = ref(preferences.value.gridDensity ?? 0.5)
const showCardTitles = ref(preferences.value.showCardTitles ?? true)
const sortBy = ref<SearchSortBy>('newest')
const selectedColors = ref<string[]>([])
const stageDirection = ref<'forward' | 'back'>('forward')
let freezeTimer = 0
function freezeLayoutForTransition() {
  layoutFrozen.value = true
  window.clearTimeout(freezeTimer)
  // transitionend 正常结束于 onPaneTransitionEnd；此处兜底防 reduced-motion 下事件缺失。
  freezeTimer = window.setTimeout(() => { layoutFrozen.value = false }, 320)
}
function onPaneTransitionEnd(event: TransitionEvent) {
  if (event.propertyName === '--window-left-width' || event.propertyName === '--window-right-width') {
    window.clearTimeout(freezeTimer)
    layoutFrozen.value = false
  }
}
/** 收展检查器：保证右栏宽度变量同步变化（showInspector 也受选中态影响，选中切换不应触发动画）。 */
function toggleInspector() {
  if (!inspectorEnabled.value && selectedIds.value.size === 1 && primarySelectedId.value) void loadDetail(primarySelectedId.value)
  inspectorEnabled.value = !inspectorEnabled.value
}
let viewPrefTimer = 0
function persistViewPreferences(patch: Partial<PreferencesDTO>) {
  window.clearTimeout(viewPrefTimer)
  viewPrefTimer = window.setTimeout(() => {
    void (async () => {
      try { preferences.value = await assetryClient.savePreferences({ ...preferences.value, ...patch }) }
      catch (error) { handleError(error, '保存视图偏好失败') }
    })()
  }, 240)
}
function toggleSidebar() { sidebarOpen.value = !sidebarOpen.value }
function toggleColor(color: string) {
  if (!color) { selectedColors.value = []; return }
  selectedColors.value = selectedColors.value.includes(color)
    ? selectedColors.value.filter((item) => item !== color)
    : [...selectedColors.value, color]
}
/** 三栏拖拽分割线：pointer capture 拖动；侧栏 180–360px，检查器 180–560px（020 提高详情上限）；拖动期间冻结瀑布流重排。 */
function startEdgeDrag(edge: 'left' | 'right', event: PointerEvent) {
  event.preventDefault()
  const handle = event.currentTarget as HTMLElement
  handle.setPointerCapture(event.pointerId)
  const startX = event.clientX
  const startWidth = edge === 'left' ? sidebarWidth.value : inspectorWidth.value
  const maxWidth = edge === 'left' ? 360 : 560
  layoutFrozen.value = true
  const onMove = (move: PointerEvent) => {
    const delta = move.clientX - startX
    const next = edge === 'left' ? startWidth + delta : startWidth - delta
    const clamped = Math.min(maxWidth, Math.max(180, next))
    if (edge === 'left') sidebarWidth.value = clamped
    else inspectorWidth.value = clamped
  }
  const onUp = () => {
    handle.removeEventListener('pointermove', onMove)
    handle.removeEventListener('pointerup', onUp)
    handle.removeEventListener('pointercancel', onUp)
    window.clearTimeout(freezeTimer)
    freezeTimer = window.setTimeout(() => { layoutFrozen.value = false }, 60)
  }
  handle.addEventListener('pointermove', onMove)
  handle.addEventListener('pointerup', onUp)
  handle.addEventListener('pointercancel', onUp)
}
function selectScopeDirectional(scope: ScopeType) {
  stageDirection.value = 'forward'
  selectScope(scope)
}
function selectMountDirectional(uid: string, path = '') {
  stageDirection.value = 'forward'
  selectMount(uid, path)
}
function closePluginStage() {
  stageDirection.value = 'back'
  if (activeMountView.value) void setMountView('')
  activePluginPage.value = null
}
const activeDetail = ref<ItemDetailDTO | null>(null)
const loadingDetail = ref(false)
const smartViews = ref<SmartViewPreset[]>(loadSmartViews())
const addMountOpen = ref(false)
const createNoteOpen = ref(false)
const noteJournalInitial = ref(false)
const saveSmartViewOpen = ref(false)
const settingsOpen = ref(false)
const settingsSection = ref('general')
const deleteConfirm = ref<PendingDeleteConfirm | null>(null)
const ctxMenu = reactive({ open: false, itemId: '', x: 0, y: 0 })
/** 018 M1a 堆叠式 Toast：右下角纵向堆叠，最多 4 条，自动过期，支持撤回动作。 */
interface ToastEntry { id: number; message: string; showUndo?: boolean }
const toastStack = ref<ToastEntry[]>([])
let toastSeq = 0
const toastTimers = new Map<number, number>()
function dismissToast(id: number) {
  window.clearTimeout(toastTimers.get(id))
  toastTimers.delete(id)
  toastStack.value = toastStack.value.filter((entry) => entry.id !== id)
}
/** 017 M2-B 插件状态：插件列表、侧栏插件页、挂载视图绑定与插件自适应高度。 */
const plugins = ref<PluginInfoDTO[]>([])
const activePluginPage = ref<OpenPluginPageEvent | null>(null)
const mountViewKey = ref('')
const mountViewBindings = reactive<Record<string, string>>({})
const pluginHeightsByPlugin = reactive<Record<string, number>>({})
let mountViewSeq = 0
let searchTimer = 0
const refreshScheduler = createRefreshScheduler({
  now: () => performance.now(),
  onRefresh: (action) => {
    if (writeDepth > 0) return
    invalidateSearch()
    if (action.searchOnly) {
      void searchNow(true, 'refresh')
      return
    }
    void Promise.all([refreshBootstrap(), searchNow(true, 'refresh'), refreshBridge(), refreshPlugins()])
  },
})
let hybridSearchState: HybridSearchState = createHybridSearchState()
const isTriageView = computed(() => activeScope.value === 'triage')
const isEditingKeyFocus = ref(false)
function syncEditingFocus(event?: FocusEvent) {
  const target = event?.target ?? document.activeElement
  isEditingKeyFocus.value = isEditableElement(target)
    || (target instanceof HTMLElement && Boolean(target.closest('[contenteditable]:not([contenteditable="false"])')))
}
let bridgeTimer = 0
let searchSeq = 0
let detailSeq = 0
let writeDepth = 0
let searchVersion = 0
let searchRunning = false
let searchQueued = false
type SearchMode = 'reset' | 'refresh'
let queuedSilent = false
let queuedMode: SearchMode = 'reset'
let queuedDispatch: SearchDispatch | undefined
const toolbarRef = ref<InstanceType<typeof TopToolbar> | null>(null)
const galleryRef = ref<InstanceType<typeof GalleryView> | null>(null)
const docsRef = ref<InstanceType<typeof DocsWorkbench> | null>(null)
const feedRef = ref<InstanceType<typeof CollectionsFeed> | null>(null)
const activeMount = computed(() => activeScope.value === 'mount' ? bootstrap.value.mounts.find((mount) => mount.uid === activeMountUid.value) ?? null : null)
const isCrossLibrarySearch = computed(() => !scopePinned.value && Boolean(query.value.trim() || kindGroup.value || selectedExts.value.length || selectedTags.value.length))
const viewMode = computed(() => !isCrossLibrarySearch.value && activeScope.value === 'collections' ? 'collections' : !isCrossLibrarySearch.value && activeMount.value?.viewMode === 'docs' ? 'docs' : 'gallery')
const scopeTitle = computed(() => activeMount.value?.name ?? ({ assets: '资产', all: assetsOnly.value ? '全部 · 精选' : '全部', collections: '收藏夹', untagged: '无标签', mount: '文件夹', triage: '待整理' }[activeScope.value]))
const scopePillLabel = computed(() => scopePinned.value ? scopeTitle.value : '')
const hasActiveFilters = computed(() => Boolean(query.value.trim() || kindGroup.value || selectedExts.value.length || selectedTags.value.length || selectedColors.value.length || assetsOnly.value))
const showRediscover = computed(() => activeScope.value === 'all' && viewMode.value === 'gallery' && !hasActiveFilters.value && !pluginStageActive.value)
const showInspector = computed(() => inspectorEnabled.value && selectedIds.value.size === 1 && activeDetail.value !== null && viewMode.value !== 'docs' && !isTriageView.value)
const activeDetailReadOnly = computed(() => itemIsReadOnly(activeDetail.value, bootstrap.value.mounts, bootstrap.value.isReadOnly))
const selectedReadOnly = computed(() => {
  if (bootstrap.value.isReadOnly || !connected.value) return true
  return groups.value.some((group) => selectedIds.value.has(group.cover.id) && itemIsReadOnly(group.cover, bootstrap.value.mounts, bootstrap.value.isReadOnly))
})
const ctxMenuItem = computed(() => groups.value.find((group) => group.cover.id === ctxMenu.itemId)?.cover ?? null)
const ctxMenuReadOnly = computed(() => itemIsReadOnly(ctxMenuItem.value, bootstrap.value.mounts, bootstrap.value.isReadOnly))
const defaultWritableMountUid = computed(() => {
  if (activeMount.value && isMountWritable(activeMount.value)) return activeMount.value.uid
  return bootstrap.value.mounts.find((mount) => mount.kind === 'system_inbox' && isMountWritable(mount))?.uid ?? bootstrap.value.mounts.find((mount) => isMountWritable(mount) && mount.kind !== 'system_collections')?.uid ?? ''
})
const smartViewSummary = computed(() => [scopePinned.value ? `范围：${scopePillLabel.value}` : '范围：全库', query.value.trim() && `关键词：「${query.value.trim()}」`, kindGroup.value && `类型：${kindGroupLabel(kindGroup.value)}`, selectedExts.value.length && `格式：${selectedExts.value.join(' ')}`, selectedTags.value.length && `标签：${selectedTags.value.map((tag) => `#${tag}`).join(' ')}`].filter(Boolean).join(' · '))
const canSetTier = computed(() => groups.value.some((group) => selectedIds.value.has(group.cover.id) && group.cover.space !== 'collection'))
/** 已启用插件侧栏页（侧栏「扩展工具」分区）。 */
const sidebarPluginEntries = computed(() => enabledSidebarPages(plugins.value))
const activePluginKey = computed(() => activePluginPage.value ? `${activePluginPage.value.pluginId}/${activePluginPage.value.pageId}` : '')
const activePluginEntry = computed(() => sidebarPluginEntries.value.find((entry) => entry.key === activePluginKey.value) ?? null)
/** 当前文件夹匹配到的插件挂载视图（kinds 按当前列表条目类型比对）。 */
const currentMountViews = computed(() => matchMountViews(plugins.value, activeMount.value, [...new Set(groups.value.map((group) => group.cover.kind))]))
const effectiveMountViewKey = computed(() => currentMountViews.value.some((view) => view.key === mountViewKey.value) ? mountViewKey.value : '')
const activeMountView = computed(() => currentMountViews.value.find((view) => view.key === effectiveMountViewKey.value) ?? null)
const pluginStageActive = computed(() => Boolean(activeMountView.value || activePluginPage.value))
const inspectorPluginSections = computed(() => matchInspectorSections(plugins.value, activeDetail.value))
const inspectorResizeHeights = computed(() => {
  const out: Record<string, number> = {}
  for (const section of inspectorPluginSections.value) {
    const height = pluginHeightsByPlugin[section.pluginId]
    if (height) out[section.key] = height
  }
  return out
})
const viewOptionsOpen = ref(false)
/**
 * 插件槽模态抑制：任意弹窗/菜单/视图调节弹层打开时强制收起原生插件 WebView，防止压盖 Vue 弹窗。
 * 权限确认卡位于设置窗内，由 settingsOpen 覆盖。
 */
const pluginSlotSuppressed = computed(() => settingsOpen.value || addMountOpen.value || createNoteOpen.value || saveSmartViewOpen.value || Boolean(deleteConfirm.value) || ctxMenu.open || viewOptionsOpen.value)

function showToast(message: string, options?: { showUndo?: boolean; durationMs?: number }) {
  const id = ++toastSeq
  toastStack.value = [...toastStack.value.slice(-3), { id, message, showUndo: options?.showUndo }]
  toastTimers.set(id, window.setTimeout(() => dismissToast(id), options?.durationMs ?? 3600))
}
function errorMessage(error: unknown, fallback = '操作失败') { return error instanceof Error && error.message ? error.message : fallback }
function handleError(error: unknown, fallback?: string) { showToast(errorMessage(error, fallback)) }
async function localWrite<T>(operation: () => Promise<T>): Promise<T> {
  writeDepth++
  try { return await operation() }
  finally {
    writeDepth--
    // 各业务处理器在完成时刷新；通知只负责外部与异步变更。
    refreshScheduler.cancel()
  }
}
function buildSearchReq(offset = 0, limit = PAGE_SIZE, searchMode: SearchReq['searchMode'] = query.value.trim() && semanticEnabled.value ? 'hybrid' : 'keyword'): SearchReq {
  const hasFilters = Boolean(query.value.trim() || kindGroup.value || selectedExts.value.length || selectedTags.value.length)
  const scope = isTriageView.value ? 'all' : activeScope.value
  const req: SearchReq = { query: query.value.trim(), scope, scopePinned: scopePinned.value, limit, offset, assetsOnly: activeScope.value === 'assets' || assetsOnly.value }
  req.sortBy = sortBy.value
  req.searchMode = searchMode
  if (selectedColors.value.length) req.colors = [...selectedColors.value]
  if (activeScope.value === 'mount') { req.mountUid = activeMountUid.value; if (activeSubPath.value) req.relPath = activeSubPath.value }
  if (activeScope.value === 'collections' && activePlatform.value) req.platform = activePlatform.value
  if (kindGroup.value) req.kindGroup = kindGroup.value
  if (selectedExts.value.length) req.exts = [...selectedExts.value]
  if (selectedTags.value.length) req.tags = [...selectedTags.value]
  if (hasFilters && !scopePinned.value) { req.scope = assetsOnly.value ? 'assets' : 'all'; delete req.mountUid; delete req.relPath; delete req.platform }
  return req
}
/** 查询键剥离 limit/offset：revision 刷新与查询变更判断共用。 */
function currentQueryKey(): string {
  const { limit: _limit, offset: _offset, ...rest } = buildSearchReq()
  return JSON.stringify(rest)
}
function acceptPageMeta(response: SearchResp) {
  total.value = response.total; availableExts.value = response.availableExts; topTags.value = response.topTags; nextOffset.value = response.nextOffset
}
function activeScrollView() {
  return viewMode.value === 'gallery' ? galleryRef.value : viewMode.value === 'collections' ? feedRef.value : null
}
/** revision 变化刷新前记录当前视口顶部锚点（anchorUid + 相对视口偏移），刷新后立即还原防跳动。 */
function captureAnchor(): { anchorUid: string; offsetInViewport: number } | null {
  const anchor = activeScrollView()?.getTopAnchor() ?? null
  return anchor ? { anchorUid: anchor.id, offsetInViewport: -anchor.deltaY } : null
}
function restoreAnchor(anchor: { anchorUid: string; offsetInViewport: number } | null) {
  if (!anchor) return
  const scrollAnchor: ScrollAnchor = { id: anchor.anchorUid, deltaY: -anchor.offsetInViewport }
  activeScrollView()?.restoreAnchor(scrollAnchor)
}
/** 只有切筛选/切空间（reset 模式）才回顶；翻页追加与保位刷新不走此路径。 */
function resetActiveScroll() {
  activeScrollView()?.resetScroll()
}
function syncSelection() {
  const visibleIds = new Set(groups.value.map((group) => group.cover.id))
  const next = new Set([...selectedIds.value].filter((id) => visibleIds.has(id)))
  selectedIds.value = next
  if (primarySelectedId.value && !next.has(primarySelectedId.value)) primarySelectedId.value = null
  if (!primarySelectedId.value && next.size) primarySelectedId.value = [...next][0]
  if (!next.size && viewMode.value === 'docs' && groups.value.length) {
    primarySelectedId.value = groups.value[0].cover.id; selectedIds.value = new Set([primarySelectedId.value]); lastAnchorId.value = primarySelectedId.value
    void loadDetail(primarySelectedId.value)
  } else if (!next.size) { activeDetail.value = null }
  else if (next.size === 1 && primarySelectedId.value && activeDetail.value?.id !== primarySelectedId.value) void loadDetail(primarySelectedId.value)
  else if (next.size > 1) activeDetail.value = null
}
async function refreshBootstrap() {
  connected.value = isDesktopConnected()
  try { bootstrap.value = await assetryClient.getBootstrap() } catch (error) { handleError(error, '加载工作区状态失败') }
}
async function runSearch(silent = false, mode: SearchMode = 'reset', searchMode: SearchReq['searchMode'] = 'keyword', dispatch?: SearchDispatch) {
  const seq = ++searchSeq
  const version = searchVersion
  const request = buildSearchReq(0, PAGE_SIZE, searchMode)
  const { limit: _limit, offset: _offset, ...queryWithoutPaging } = request
  const queryKey = JSON.stringify(queryWithoutPaging)
  // 查询键变化或首屏无 revision 时强制走 reset（回顶）；同查询后台变更走 refresh（锚点保位）。
  const reset = mode === 'reset' || queryKey !== activeQueryKey || !revision.value
  if (!silent) loading.value = true
  const anchor = reset ? null : captureAnchor()
  const previousRevision = revision.value
  let superseded = false
  const acceptDispatch = () => !dispatch || isCurrentHybridResponse(hybridSearchState, { ...dispatch, mode: searchMode === 'hybrid' ? 'hybrid' : 'keyword' })
  try {
    if (reset) {
      const response = await assetryClient.search(buildSearchReq(0, PAGE_SIZE, searchMode))
      if (seq !== searchSeq || version !== searchVersion || !acceptDispatch()) { superseded = true; return }
      groups.value = response.groups; revision.value = response.revision; acceptPageMeta(response); activeQueryKey = queryKey
      syncSelection()
      await nextTick(); resetActiveScroll()
    } else {
      // 同查询刷新：按当前已载条数补拉窗口（超 1000 自动分页补拉至已载页数），revision 未变则不替换 groups 免抖动。
      const pageSizes = refreshPageSizes(groups.value.length)
      let merged: ItemGroupDTO[] = []
      let last: SearchResp | null = null
      let offset = 0
      for (const size of pageSizes) {
        const response = await assetryClient.search(buildSearchReq(offset, size, searchMode))
        if (seq !== searchSeq || version !== searchVersion || !acceptDispatch()) { superseded = true; return }
        last = response
        merged = appendDedup(merged, response.groups, groupKey)
        offset += size
        if (response.nextOffset < 0) break
      }
      if (!last) return
      acceptPageMeta(last); activeQueryKey = queryKey
      if (last.revision === previousRevision && merged.length === groups.value.length) return
      const reused = reuseUnchanged(groups.value, merged)
      revision.value = last.revision
      if (reused !== groups.value) {
        groups.value = reused
        syncSelection()
        await nextTick()
        if (!refreshScheduler.isScrolling()) restoreAnchor(anchor)
      }
    }
  } catch (error) { if (!superseded && seq === searchSeq && version === searchVersion && acceptDispatch()) handleError(error, '检索条目失败') }
  finally { if (seq === searchSeq) loading.value = false }
}
async function requestSearch(silent = false, mode: SearchMode = 'reset', dispatch?: SearchDispatch) {
  if (searchRunning) { queuedSilent = silent; queuedMode = mode; queuedDispatch = dispatch; searchQueued = true; searchSeq++; loading.value = true; return }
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
      if (searchQueued) { jobSilent = queuedSilent; jobMode = queuedMode; jobDispatch = queuedDispatch }
      else if (version !== searchVersion) { searchQueued = true; jobSilent = silent; jobMode = 'reset'; jobDispatch = dispatch }
    } while (searchQueued)
  } finally { searchRunning = false }
}
function invalidateSearch() { searchVersion++ }
function hybridFilterKey(): string {
  const request = buildSearchReq()
  const { query: _query, searchMode: _searchMode, limit: _limit, offset: _offset, ...filters } = request
  return JSON.stringify(filters)
}
function dispatchHybridTick(flush = false) {
  window.clearTimeout(searchTimer)
  const tick = flush ? flushHybridSearch(hybridSearchState) : tickHybridSearch(hybridSearchState, performance.now())
  hybridSearchState = tick.state
  if (!tick.dispatches.length) {
    if (hybridSearchState.pending) {
      const delay = Math.max(0, Math.min(hybridSearchState.keywordReadyAt, hybridSearchState.hybridReadyAt) - performance.now())
      searchTimer = window.setTimeout(() => dispatchHybridTick(), delay)
    }
    return
  }
  invalidateSearch()
  for (const dispatch of tick.dispatches) void requestSearch(false, 'reset', dispatch)
}
function scheduleSearch(immediate = false) {
  hybridSearchState = updateHybridSearch(hybridSearchState, {
    query: query.value, semanticEnabled: semanticEnabled.value,
    filterKey: hybridFilterKey(), immediate,
  }, performance.now())
  dispatchHybridTick()
}
function submitHybridSearch() { dispatchHybridTick(true) }
function cancelPendingHybridSearch() {
  hybridSearchState = cancelHybridSearch(hybridSearchState)
  window.clearTimeout(searchTimer)
}
function primeImmediateHybridSearch() {
  hybridSearchState = updateHybridSearch(hybridSearchState, {
    query: query.value, semanticEnabled: semanticEnabled.value,
    filterKey: hybridFilterKey(), immediate: true,
  }, performance.now())
}
function searchNow(silent = false, mode: SearchMode = 'reset') {
  cancelPendingHybridSearch()
  primeImmediateHybridSearch()
  return requestSearch(silent, mode)
}
function refreshSearch() { invalidateSearch(); void searchNow(true, 'refresh') }
/** 滚动距底部续载：Gallery/CollectionsFeed 在距底 <= 2 视口高时触发，沿用最终检索模式。 */
/** 019：可见区优先同步是尽力而为，失败静默（队列退回创建时间顺序）。 */
function reportThumbPriority(ids: string[]) {
  void assetryClient.setThumbPriority({ itemIds: ids }).catch(() => {})
}
async function loadMore() {
  if (loadingMore.value || searchRunning) return
  if (!hasNextPage({ nextOffset: nextOffset.value, loadingMore: loadingMore.value, loadedCount: groups.value.length })) return
  const seq = searchSeq
  const version = searchVersion
  const queryKey = activeQueryKey
  const offset = nextOffset.value
  loadingMore.value = true
  try {
    const response = await assetryClient.search(buildSearchReq(offset, PAGE_SIZE))
    if (seq !== searchSeq || version !== searchVersion || queryKey !== currentQueryKey()) return
    if (response.revision !== revision.value) { refreshSearch(); return }
    groups.value = appendDedup(groups.value, response.groups, groupKey)
    acceptPageMeta(response)
  } catch (error) { handleError(error, '加载更多条目失败') }
  finally { loadingMore.value = false }
}
async function loadDetail(id: string) {
  if (!id || !isDesktopConnected()) return
  const seq = ++detailSeq
  loadingDetail.value = true
  try { const detail = await assetryClient.getItem(id); if (seq === detailSeq) activeDetail.value = detail }
  catch (error) { if (seq === detailSeq) handleError(error, '读取条目详情失败') }
  finally { if (seq === detailSeq) loadingDetail.value = false }
}
async function refreshAll(silent = true) { invalidateSearch(); await Promise.all([refreshBootstrap(), searchNow(silent, 'refresh')]); if (selectedIds.value.size === 1 && primarySelectedId.value) void loadDetail(primarySelectedId.value) }
async function refreshBridge() { if (!connected.value) return; try { bridge.value = await assetryClient.getBridgeStatus() } catch { /* 设置窗内展示具体错误 */ } }
async function refreshPlugins() {
  if (!connected.value) return
  try { plugins.value = await assetryClient.listPlugins() } catch { /* 保持旧列表，下次变更通知重试 */ }
}
/** 侧栏点击插件页或宿主事件打开插件页：切走普通视图，中央主区挂 PluginSlotHost。 */
function openPluginPage(event: OpenPluginPageEvent) {
  const entry = sidebarPluginEntries.value.find((item) => item.pluginId === event.pluginId && item.pageId === event.pageId)
  activePluginPage.value = { pluginId: event.pluginId, pageId: event.pageId, page: entry?.page || event.page }
}
function openPluginPageFromSidebar(entry: PluginSidebarEntry) {
  stageDirection.value = 'forward'
  openPluginPage({ pluginId: entry.pluginId, pageId: entry.pageId, page: entry.page })
}
/** 同步当前文件夹的插件视图绑定（本机缓存优先，未命中再向后端取）。 */
async function syncMountViewBinding() {
  const seq = ++mountViewSeq
  const uid = activeScope.value === 'mount' ? activeMountUid.value : ''
  if (!uid) { mountViewKey.value = ''; return }
  const cached = mountViewBindings[uid]
  if (cached !== undefined) { mountViewKey.value = cached; return }
  mountViewKey.value = ''
  try {
    const binding = await assetryClient.getMountPluginView(uid)
    if (seq !== mountViewSeq || activeMountUid.value !== uid) return
    mountViewBindings[uid] = binding
    mountViewKey.value = binding
  } catch { /* 绑定读取失败时保持默认视图 */ }
}
async function setMountView(viewKey: string) {
  mountViewKey.value = viewKey
  activePluginPage.value = null
  const uid = activeScope.value === 'mount' ? activeMountUid.value : ''
  if (!uid) return
  mountViewBindings[uid] = viewKey
  try { await assetryClient.setMountPluginView({ mountUid: uid, viewKey }) }
  catch (error) { handleError(error, '切换文件夹插件视图失败') }
}
async function refreshCorrupt() { if (!connected.value) return; try { corrupt.value = await assetryClient.getCorruptState() } catch (error) { handleError(error, '读取恢复状态失败') } }

function selectScope(scope: ScopeType) { activePluginPage.value = null; activeScope.value = scope; activeMountUid.value = ''; activeSubPath.value = ''; activePlatform.value = ''; scopePinned.value = !['all', 'assets'].includes(scope); assetsOnly.value = false; if (scope === 'triage') clearSelection(); void syncMountViewBinding(); void searchNow() }
function selectMount(uid: string, path = '') { activePluginPage.value = null; activeScope.value = 'mount'; activeMountUid.value = uid; activeSubPath.value = path; activePlatform.value = ''; scopePinned.value = true; void syncMountViewBinding(); void searchNow() }
function toggleAssetsOnly() {
  if (activeScope.value === 'assets') { activeScope.value = 'all'; assetsOnly.value = false }
  else if (activeScope.value === 'all') { activeScope.value = 'assets'; assetsOnly.value = false }
  else assetsOnly.value = !assetsOnly.value
  void searchNow()
}
function toggleExt(ext: string) { selectedExts.value = selectedExts.value.includes(ext) ? selectedExts.value.filter((item) => item !== ext) : [...selectedExts.value, ext]; void searchNow() }
function toggleTag(tag: string) { selectedTags.value = selectedTags.value.includes(tag) ? selectedTags.value.filter((item) => item !== tag) : [...selectedTags.value, tag]; void searchNow() }
function clearFilters() { query.value = ''; kindGroup.value = ''; selectedExts.value = []; selectedTags.value = []; selectedColors.value = []; assetsOnly.value = false; activeSubPath.value = ''; void searchNow() }
watch(query, () => scheduleSearch())
watch(kindGroup, () => { invalidateSearch(); void searchNow() })
watch(activePlatform, () => { invalidateSearch(); void searchNow() })
// 018 M1a / 021：侧栏或检查器实际收展变化时冻结画廊重排（覆盖首卡选中展开检查器）；视图偏好防抖落盘；排序与主色变更即时重查。
watch([sidebarOpen, inspectorEnabled, showInspector], ([nextLeft, , nextRight], [prevLeft, , prevRight]) => {
  if (nextLeft !== prevLeft || nextRight !== prevRight) freezeLayoutForTransition()
})
watch(gridView, (next) => { if (connected.value) void persistViewPreferences({ gridView: next }) })
watch(gridDensity, (next) => { if (connected.value) void persistViewPreferences({ gridDensity: next }) })
watch(showCardTitles, (next) => { if (connected.value) void persistViewPreferences({ showCardTitles: next }) })
watch(sortBy, () => { invalidateSearch(); void searchNow() })
watch(selectedColors, () => { invalidateSearch(); void searchNow() })
async function expandMount(uid: string) { if (treeLoading[uid]) return; treeLoading[uid] = true; try { treeByMount[uid] = await assetryClient.listTreeNodes(uid) } catch (error) { handleError(error, '读取子目录失败') } finally { treeLoading[uid] = false } }

function selectItem(id: string, event: MouseEvent | KeyboardEvent) {
  ctxMenu.open = false
  const range = event.shiftKey
  const toggle = event.metaKey || event.ctrlKey
  if (range && lastAnchorId.value) {
    const ids = groups.value.map((group) => group.cover.id)
    const start = ids.indexOf(lastAnchorId.value); const end = ids.indexOf(id)
    if (start >= 0 && end >= 0) { const next = toggle ? new Set(selectedIds.value) : new Set<string>(); for (const item of ids.slice(Math.min(start, end), Math.max(start, end) + 1)) next.add(item); selectedIds.value = next; primarySelectedId.value = id; activeDetail.value = null; if (next.size === 1) void loadDetail(id); return }
  }
  if (toggle) {
    const next = new Set(selectedIds.value); if (next.has(id)) next.delete(id); else next.add(id); selectedIds.value = next; lastAnchorId.value = id; primarySelectedId.value = id
    if (next.size === 1) void loadDetail([...next][0]); else activeDetail.value = null; return
  }
  selectedIds.value = new Set([id]); primarySelectedId.value = id; lastAnchorId.value = id; void loadDetail(id)
}
function navigateItem(id: string) {
  if (!id) return
  // Markdown 相对链接目标不在当前已载列表时跨空间精准定位（不静默丢失选择）。
  if (!groups.value.some((group) => group.cover.id === id)) { void jumpToItem(id); return }
  selectedIds.value = new Set([id]); primarySelectedId.value = id; lastAnchorId.value = id; void loadDetail(id)
}
function clearSelection() { selectedIds.value = new Set(); primarySelectedId.value = null; lastAnchorId.value = null; activeDetail.value = null }
async function openItem(payload: { itemId: string; action: OpenAction }) { try { await assetryClient.openItem(payload) } catch (error) { handleError(error, '打开条目失败') } }
async function copyRef(payload: { itemId: string; kind: CopyRefKind }): Promise<boolean> { try { const result = await assetryClient.copyRef(payload); if (!isDesktopConnected() && result.text && !await copyToClipboard(result.text)) throw new Error('剪贴板写入失败'); return true } catch (error) { handleError(error, '复制引用失败'); return false } }
async function updateMeta(payload: { itemId: string; title?: string; note?: string }) { try { activeDetail.value = await localWrite(() => assetryClient.updateItemMeta(payload)); invalidateSearch(); await requestSearch(true, 'refresh'); showToast('已保存修改') } catch (error) { handleError(error, '保存元信息失败') } }
async function addTag(ids: string[], tag: string) { try { await localWrite(() => assetryClient.addTag({ itemIds: ids, tag })); showToast(`已添加标签 #${tag}`); await refreshAll() } catch (error) { handleError(error, '添加标签失败') } }
async function removeTag(payload: { itemId: string; tag: string }) { try { await localWrite(() => assetryClient.removeTag(payload)); showToast(`已移除标签 #${payload.tag}`); await refreshAll() } catch (error) { handleError(error, '移除标签失败') } }
async function setTier(ids: string[], tier: 'asset' | 'source') { try { const result = await localWrite(() => assetryClient.setTier({ itemIds: ids, tier })); showToast(result.message || (tier === 'asset' ? '已标为精选资产' : '已标为原始资料')); await refreshAll() } catch (error) { handleError(error, '切换精选状态失败') } }
async function moveToMount(ids: string[], targetMountUid: string) { try { const result = await localWrite(() => assetryClient.moveToMount({ itemIds: ids, targetMountUid })); showToast(result.message || `已移动 ${result.updated} 项`); await refreshAll() } catch (error) { handleError(error, '移动失败') } }
async function saveToAsset(payload: { itemId: string; targetMountUid: string }) { if (bootstrap.value.isReadOnly) return; try { const result = await localWrite(() => assetryClient.saveCollectionToAsset(payload)); showToast(result.message || `已转存 ${result.affected} 项`); await refreshAll() } catch (error) { handleError(error, '转存失败') } }
async function deleteItems(ids: string[], confirmed = false) {
  if (!ids.length || selectedReadOnly.value) return
  try {
    const result = await localWrite(() => assetryClient.deleteItems({ itemIds: ids, confirmed }))
    bootstrap.value.canUndoDelete = result.canUndo
    if (result.outcome === 'needs_confirm') { deleteConfirm.value = { itemIds: ids, pendingTitle: result.pendingTitle, pendingCount: result.pendingCount, message: result.message }; return }
    deleteConfirm.value = null
    if (result.outcome === 'failed') { showToast(result.message || '删除未执行'); return }
    showToast(result.message || '已移入废纸篓', { showUndo: result.canUndo, durationMs: 4800 }); await refreshAll()
  } catch (error) { deleteConfirm.value = null; handleError(error, '移入废纸篓失败') }
}
async function undoDelete() { try { const result = await localWrite(() => assetryClient.undoDelete()); bootstrap.value.canUndoDelete = result.canUndo; showToast(result.message || '已恢复'); if (result.restored) await refreshAll() } catch (error) { handleError(error, '撤回失败') } }
function openNote(journal = false) { noteJournalInitial.value = journal; createNoteOpen.value = true }
async function createNote(payload: { mountUid?: string; title: string; body: string; tags: string[]; journalToday: boolean }) {
  try { const created = await localWrite(() => assetryClient.createNote(payload)); createNoteOpen.value = false; showToast(payload.journalToday ? '已写入今日日记' : `已创建「${created.title || '新笔记'}」`); await refreshAll(); selectedIds.value = new Set([created.id]); primarySelectedId.value = created.id; activeDetail.value = created; await nextTick(); if (created.mountUid) selectMount(created.mountUid) }
  catch (error) { handleError(error, '创建笔记失败') }
}
/** 来源与衍生血缘共用的精准跳转：按目标真实空间切换范围后定位条目。 */
async function jumpToItem(uid: string) {
  try {
    const detail = await assetryClient.getItem(uid)
    if (detail.space === 'collection') selectScope('collections')
    else if (detail.mountUid) selectMount(detail.mountUid)
    else selectScope('all')
    query.value = ''; selectedExts.value = []; selectedTags.value = []; kindGroup.value = ''; scopePinned.value = true
    await searchNow(true); selectedIds.value = new Set([detail.id]); primarySelectedId.value = detail.id; activeDetail.value = detail; inspectorEnabled.value = true
    // 目标组不在已载首页内时逐页补拉，直到其出现或无下一页（上限 10 页防异常死循环），保证卡片精准定位可见。
    let pageGuard = 0
    while (!groups.value.some((group) => group.cover.id === detail.id) && nextOffset.value >= 0 && pageGuard++ < 10) await loadMore()
    await nextTick(); if (viewMode.value === 'gallery') await galleryRef.value?.focusItem(detail.id); else if (viewMode.value === 'collections') await feedRef.value?.focusItem(detail.id)
  } catch (error) { handleError(error, '跳转条目失败') }
}
async function itemUpdated(detail: ItemDetailDTO) { activeDetail.value = detail; await refreshAll() }
async function addMount(payload: { path: string; name?: string; capability: MountCapability }) { try { const mount = await localWrite(() => assetryClient.addMount({ ...payload, displayName: payload.name })); addMountOpen.value = false; showToast(`已挂载「${mount.name}」`); await refreshBootstrap(); selectMount(mount.uid) } catch (error) { handleError(error, '挂载文件夹失败') } }
async function createWorkspace(payload: { name: string; parentDir?: string; capability: MountCapability }) { try { const mount = await localWrite(() => assetryClient.createWorkspaceMount(payload)); addMountOpen.value = false; showToast(`已创建「${mount.name}」`); await refreshBootstrap(); selectMount(mount.uid) } catch (error) { handleError(error, '创建工作区失败') } }
async function updateCapability(uid: string, capability: MountCapability) { try { const mount = await localWrite(() => assetryClient.updateMountCapability(uid, capability)); showToast(`「${mount.name}」已设为${capability === 'read_only' ? '只读' : '可写'}`); await refreshAll() } catch (error) { handleError(error, '修改权限失败') } }
async function rescanMount(uid: string) { try { await assetryClient.rescanMount(uid); showToast('已触发目录重扫'); delete treeByMount[uid] } catch (error) { handleError(error, '重扫失败') } }
async function removeMount(uid: string) { try { await localWrite(() => assetryClient.removeMount(uid)); if (activeMountUid.value === uid) selectScope('all'); showToast('已移除挂载，磁盘文件未改动'); await refreshAll() } catch (error) { handleError(error, '移除挂载失败') } }
async function relocateMount(uid: string) { try { const path = await assetryClient.pickDirectory('重新指定文件夹位置'); if (!path) return; const mount = await localWrite(() => assetryClient.relocateMount({ mountUid: uid, newPath: path })); showToast(`已重新连接「${mount.name}」`); await refreshAll() } catch (error) { handleError(error, '重定位失败') } }
/**
 * 智能视图一次性无损合并迁移（017 M1-B3）：后端优先按 id 合并 localStorage 旧条目，
 * 仅在后端保存成功后删除旧键并落迁移标记；失败保留本地并提示，下次启动重试。
 */
async function migrateSmartViews(prefs: PreferencesDTO) {
  const backendViews = normalizeSmartViews(prefs.smartViews)
  const localViews = loadSmartViews()
  const byId = new Map<string, SmartViewPreset>(backendViews.map((view) => [view.id, view]))
  let hasUnmigrated = false
  for (const local of localViews) {
    if (!byId.has(local.id)) { byId.set(local.id, { ...local, exts: local.exts ?? [], tags: local.tags ?? [] }); hasUnmigrated = true }
  }
  const merged = [...byId.values()].sort((a, b) => String(a.createdAt ?? '').localeCompare(String(b.createdAt ?? '')))
  smartViews.value = merged
  if (smartViewsMigrationDone()) return
  if (!hasUnmigrated) {
    // 本地旧条目均已在后端（或本地为空）：直接清理旧键并落标记，不重复写后端。
    if (localViews.length) clearStoredSmartViews()
    markSmartViewsMigrated()
    return
  }
  try {
    const saved = await assetryClient.saveSmartViews(merged)
    smartViews.value = saved
    clearStoredSmartViews()
    markSmartViewsMigrated()
  } catch {
    showToast('智能视图迁移未完成，已保留本地备份，稍后将自动重试')
  }
}
/** 智能视图增删统一落盘 preferences.json；离线浏览器预览回退本地存储；失败回滚并提示。 */
async function persistSmartViews(next: SmartViewPreset[]) {
  const previous = smartViews.value
  smartViews.value = next
  if (!connected.value) { saveSmartViews(next); return }
  try {
    smartViews.value = await assetryClient.saveSmartViews(next)
  } catch (error) {
    smartViews.value = previous
    handleError(error, '保存智能视图失败')
  }
}
async function saveSmartView(name: string) {
  const preset: SmartViewPreset = { id: `sv-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`, name, query: query.value.trim(), scope: activeScope.value, mountUid: activeScope.value === 'mount' ? activeMountUid.value : undefined, platform: activePlatform.value, kindGroup: kindGroup.value, exts: [...selectedExts.value], tags: [...selectedTags.value], scopePinned: scopePinned.value, assetsOnly: assetsOnly.value, relPath: activeScope.value === 'mount' && activeSubPath.value ? activeSubPath.value : undefined, createdAt: new Date().toISOString() }
  saveSmartViewOpen.value = false
  await persistSmartViews([preset, ...smartViews.value])
  showToast(`已保存「${name}」`)
}
function deleteSmartView(id: string) { void persistSmartViews(smartViews.value.filter((view) => view.id !== id)) }
function applySmartView(preset: SmartViewPreset) { activeScope.value = preset.scope; activeMountUid.value = preset.mountUid ?? ''; activeSubPath.value = preset.relPath ?? ''; activePlatform.value = preset.platform ?? ''; query.value = preset.query ?? ''; kindGroup.value = preset.kindGroup ?? ''; selectedExts.value = [...preset.exts]; selectedTags.value = [...preset.tags]; scopePinned.value = preset.scopePinned; assetsOnly.value = Boolean(preset.assetsOnly); void searchNow(); showToast(`已切换至「${preset.name}」`) }
function openContextMenu(payload: { itemId: string; x: number; y: number }) { if (!selectedIds.value.has(payload.itemId)) selectItem(payload.itemId, new MouseEvent('click')); Object.assign(ctxMenu, { ...payload, open: true }) }
function openSettings(section = 'general') { settingsSection.value = section || 'general'; settingsOpen.value = true }
function preferencesSaved(next: PreferencesDTO) {
  preferences.value = { ...EMPTY_PREFERENCES, ...next }
  applyPreferencesTheme(preferences.value)
  if (next.gridView) gridView.value = next.gridView
  if (typeof next.gridDensity === 'number') gridDensity.value = next.gridDensity
  if (typeof next.showCardTitles === 'boolean') showCardTitles.value = next.showCardTitles
}
async function resolvePairing(approve: boolean) { try { await assetryClient.resolvePairing(approve); showToast(approve ? '已允许扩展配对' : '已拒绝本次配对'); await refreshBridge() } catch (error) { handleError(error, '处理配对失败') } }
async function recover(mode: 'backup' | 'readonly') { try { if (mode === 'backup') await assetryClient.recoverFromBackup(); else await assetryClient.openCorruptReadOnly(); showToast(mode === 'backup' ? '已从最近备份恢复' : '已以只读保护模式打开'); await Promise.all([refreshAll(), refreshCorrupt()]) } catch (error) { handleError(error, '恢复失败'); await refreshCorrupt() } }
async function exportCollections() { try { const result = await assetryClient.exportCollectionsMarkdown(); if (!result.canceled) showToast(`已导出 ${result.groupCount} 组收藏到 ${result.outputPath}`) } catch (error) { handleError(error, '导出失败') } }
function hasOpenModal() { return addMountOpen.value || createNoteOpen.value || saveSmartViewOpen.value || settingsOpen.value || Boolean(deleteConfirm.value) || Boolean(document.querySelector('dialog[open]')) }
function globalKeydown(event: KeyboardEvent) {
  const mod = event.metaKey || event.ctrlKey
  if (mod && event.key === ',') { event.preventDefault(); openSettings(); return }
  if (mod && event.key.toLowerCase() === 'f') { event.preventDefault(); if (!settingsOpen.value) toolbarRef.value?.focusSearch(); return }
  if (event.key === 'Escape') { if (ctxMenu.open) ctxMenu.open = false; else if (!hasOpenModal() && isEditingKeyFocus.value) (document.activeElement as HTMLElement)?.blur(); else if (!hasOpenModal()) clearSelection(); return }
  if (hasOpenModal() || isEditingKeyFocus.value || event.isComposing || event.keyCode === 229) return
  if (isTriageView.value) return
  if (mod && !event.shiftKey && event.key.toLowerCase() === 'z' && bootstrap.value.canUndoDelete) { event.preventDefault(); void undoDelete(); return }
  if (mod && event.key.toLowerCase() === 'a') { event.preventDefault(); const ids = new Set(groups.value.map((group) => group.cover.id)); selectedIds.value = ids; primarySelectedId.value = groups.value[0]?.cover.id ?? null; activeDetail.value = null; return }
  if (mod && event.key === 'Backspace' && selectedIds.value.size) { event.preventDefault(); void deleteItems([...selectedIds.value]); return }
  if (!mod && !event.altKey && event.key.toLowerCase() === 'i') { event.preventDefault(); inspectorEnabled.value = !inspectorEnabled.value; return }
  if (!mod && !event.altKey && event.key === 'Enter' && primarySelectedId.value) { event.preventDefault(); void openItem({ itemId: primarySelectedId.value, action: 'default' }); return }
  if (!mod && !event.altKey && event.key === ' ' && primarySelectedId.value) { event.preventDefault(); void openItem({ itemId: primarySelectedId.value, action: 'quicklook' }); return }
}
let unsubs: Array<() => void> = []
onMounted(async () => {
  window.addEventListener('hashchange', onHashChange)
  if (isMini.value) return // 迷你浮窗页只跑 MiniPopoverView，不拉主窗 bootstrap/搜索
  applyPreferencesTheme(preferences.value)
  const systemThemeQuery = window.matchMedia('(prefers-color-scheme: dark)')
  systemTheme = systemThemeQuery
  systemThemeQuery.addEventListener('change', onSystemThemeChange)
  window.addEventListener('keydown', globalKeydown)
  window.addEventListener('focusin', syncEditingFocus)
  window.addEventListener('focusout', syncEditingFocus)
  syncEditingFocus()
  unsubs = [
    assetryClient.onAssetryChanged((reason) => {
      if (writeDepth > 0) { refreshScheduler.cancel(); return }
      refreshScheduler.notify(reason)
    }),
    assetryClient.onOpenSettings((sec) => openSettings(sec)),
    assetryClient.onSelectItem((id) => void jumpToItem(id)),
    assetryClient.onNotice((msg) => showToast(msg, { durationMs: 4800 })),
    assetryClient.onOpenPluginPage((event) => openPluginPage(event)),
    assetryClient.onPluginPageClose((event) => {
      if (activePluginPage.value?.pluginId === event.pluginId) activePluginPage.value = null
    }),
    assetryClient.onPluginPageResize((event) => { pluginHeightsByPlugin[event.pluginId] = event.height }),
    // 017 M3 挂线溢出卡：跳主窗并带筛选（pins/recent 均落全部作用域，最近条目为默认排序首屏）。
    assetryClient.onLineFilter((event) => {
      selectScope('all')
      if (event.filter === 'pins') showToast('已置顶条目显示在顶部小窗，文件在「全部」中')
    }),
    // 018 M2 系统负载节流：pace 事件切 html[data-motion-paused]（分组件语义降级，不全局秒杀动效）。
    assetryClient.onPaceChanged((event) => {
      document.documentElement.dataset.motionPaused = event.motionPaused ? 'true' : 'false'
    }),
  ]
  await Promise.all([refreshAll(false), refreshBridge(), refreshCorrupt(), refreshPlugins()])
  if (bootstrap.value.bannerToast) showToast(bootstrap.value.bannerToast, { durationMs: 5200 })
  if (connected.value) {
    try {
      preferencesSaved(await assetryClient.getPreferences())
      await migrateSmartViews(preferences.value)
    } catch (error) { handleError(error, '读取外观偏好失败') }
    void refreshCaptureConflict()
    bridgeTimer = window.setInterval(() => void refreshBridge(), 3000)
  }
})
onBeforeUnmount(() => { refreshScheduler.cancel(); window.removeEventListener('keydown', globalKeydown); window.removeEventListener('focusin', syncEditingFocus); window.removeEventListener('focusout', syncEditingFocus); window.removeEventListener('hashchange', onHashChange); systemTheme?.removeEventListener('change', onSystemThemeChange); for (const fn of unsubs) fn(); for (const timer of [searchTimer, bridgeTimer, freezeTimer, viewPrefTimer]) window.clearTimeout(timer); for (const timer of toastTimers.values()) window.clearTimeout(timer) })
</script>

<template>
  <MiniPopoverView v-if="isMini" :entry="miniEntry" />
  <div v-else class="app-shell" :data-left-open="sidebarOpen || undefined" :data-right-open="showInspector || undefined" :style="{ '--window-left-track': `${sidebarWidth}px`, '--window-right-track': `${inspectorWidth}px` }">
    <div class="island-panes" @transitionend="onPaneTransitionEnd">
      <aside v-if="sidebarOpen" class="pane-left"><SidebarNav :counts="bootstrap.counts" :mounts="bootstrap.mounts" :tags="bootstrap.tags" :smart-views="smartViews" :active-scope="activeScope" :active-mount-uid="activeMountUid" :active-sub-path="activeSubPath" :active-tags="selectedTags" :tree-by-mount="treeByMount" :loading-tree-mounts="treeLoading" :connected="connected" :preferences="preferences" :library-read-only="bootstrap.isReadOnly" :triage-count="triageCount" :plugin-pages="sidebarPluginEntries" :active-plugin-key="activePluginKey" @select-scope="selectScopeDirectional" @select-mount="selectMountDirectional" @expand-mount="expandMount" @open-add-mount="addMountOpen = true" @toggle-mount-capability="updateCapability" @rescan-mount="rescanMount" @remove-mount="removeMount" @relocate-mount="relocateMount" @apply-smart-view="applySmartView" @delete-smart-view="deleteSmartView" @toggle-global-tag="(tag) => { scopePinned = false; toggleTag(tag) }" @open-settings="openSettings" @open-plugin-page="openPluginPageFromSidebar" /></aside>
      <div v-if="sidebarOpen" class="edge-handle" data-edge="left" role="separator" aria-label="拖动调整侧栏宽度" aria-orientation="vertical" tabindex="0" @pointerdown="startEdgeDrag('left', $event)" @keydown.arrow-left="sidebarWidth = Math.max(180, sidebarWidth - 8)" @keydown.arrow-right="sidebarWidth = Math.min(360, sidebarWidth + 8)" />
    <main class="main-stage"><div v-if="!connected" class="status-banner is-warning"><IconSvg name="alert" /><span>未连接桌面端</span></div>
      <div v-if="captureConflict && !captureConflictDismissed" class="status-banner" role="alert"><IconSvg name="alert" /><span>{{ captureConflict.conflictMessage || '截屏接管遇到冲突，请到设置中处理' }}</span><button type="button" class="btn btn-primary" @click="openSettings('notch')">去处理</button><button type="button" class="btn btn-subtle" @click="captureConflictDismissed = true">关闭</button></div>
      <section v-if="corrupt.isActive" class="recovery-card" aria-labelledby="recovery-title"><div><IconSvg name="alert" /><span><h1 id="recovery-title">索引数据库需要恢复</h1><p v-if="corrupt.errorText">{{ corrupt.errorText }}</p><code v-if="corrupt.latestBackupPath">{{ corrupt.latestBackupPath }}</code></span></div><div><button type="button" class="btn btn-primary" :disabled="!corrupt.latestBackupPath" @click="recover('backup')">从最近备份恢复</button><button type="button" class="btn btn-subtle" @click="recover('readonly')">只读保护打开</button><button type="button" class="btn btn-subtle" @click="openSettings()">改选迁移目录</button></div></section>
      <div v-if="bridge.pendingPair" class="status-banner pairing-banner" role="alert"><IconSvg name="link" /><span><strong>{{ bridge.pendingPair.extensionName || '浏览器扩展' }}</strong> 请求连接 assetry<small>{{ bridge.pendingPair.origin || bridge.pendingPair.extensionId }}</small></span><button type="button" class="btn btn-primary" @click="resolvePairing(true)">允许配对</button><button type="button" class="btn btn-subtle" @click="resolvePairing(false)">拒绝</button></div>
      <TopToolbar ref="toolbarRef" :scope-title="scopeTitle" :total="isTriageView ? triageCount : total" :scope="activeScope" :assets-only="activeScope === 'assets' || assetsOnly" :query="query" :kind-group="kindGroup" :scope-pinned="scopePinned" :scope-pill-label="scopePillLabel" :active-sub-path="activeSubPath" :active-mount="activeMount" :selected-exts="selectedExts" :selected-tags="selectedTags" :available-exts="availableExts" :top-tags="topTags" :inspector-open="showInspector" :loading="loading" :read-only="bootstrap.isReadOnly || !connected" :mount-views="currentMountViews" :active-mount-view-key="effectiveMountViewKey" :sidebar-open="sidebarOpen" :grid-view="gridView" :grid-density="gridDensity" :show-card-titles="showCardTitles" :sort-by="sortBy" :selected-colors="selectedColors" :semantic-enabled="semanticEnabled" @update:query="query = $event" @update:kind-group="kindGroup = $event" @update:semantic-enabled="semanticEnabled = $event" @search-submit="submitHybridSearch" @toggle-assets-only="toggleAssetsOnly" @clear-scope-pin="scopePinned = false; activeSubPath = ''; searchNow()" @clear-sub-path="activeSubPath = ''; searchNow()" @toggle-ext="toggleExt" @toggle-tag="toggleTag" @clear-filters="clearFilters" @open-save-smart-view="saveSmartViewOpen = true" @open-create-note="openNote()" @refresh="refreshAll(false)" @toggle-inspector="toggleInspector" @set-mount-view="setMountView" @toggle-sidebar="toggleSidebar" @update:grid-view="gridView = $event" @update:grid-density="gridDensity = $event" @update:show-card-titles="showCardTitles = $event" @update:sort-by="sortBy = $event" @toggle-color="toggleColor" @view-options-open="viewOptionsOpen = $event" />
      <Transition name="batch-bar"><BatchBar v-if="selectedIds.size > 1" :selected-count="selectedIds.size" :mounts="bootstrap.mounts" :can-undo-delete="bootstrap.canUndoDelete" :read-only="selectedReadOnly" :can-set-tier="canSetTier" @batch-add-tag="addTag([...selectedIds], $event)" @batch-set-tier="setTier([...selectedIds], $event)" @batch-move="moveToMount([...selectedIds], $event)" @batch-delete="deleteItems([...selectedIds])" @undo-delete="undoDelete" @clear-selection="clearSelection" /></Transition>
      <div class="main-stage-body" :data-direction="stageDirection">
      <section v-if="pluginStageActive" class="plugin-page-stage"><div class="plugin-page-head"><strong>{{ activeMountView?.title ?? activePluginEntry?.title ?? activePluginPage?.pageId }}</strong><span>{{ activeMountView?.pluginName ?? activePluginEntry?.pluginName ?? activePluginPage?.pluginId }}</span><button type="button" class="btn btn-subtle" @click="closePluginStage">返回默认视图</button></div><PluginSlotHost v-if="activeMountView" :plugin-id="activeMountView.pluginId" :page-id="activeMountView.viewId" :page="activeMountView.page" :mount-uid="activeMountUid" :suppressed="pluginSlotSuppressed" class="plugin-page-host" /><PluginSlotHost v-else-if="activePluginPage" :plugin-id="activePluginPage.pluginId" :page-id="activePluginPage.pageId" :page="activePluginPage.page" :suppressed="pluginSlotSuppressed" class="plugin-page-host" /></section>
      <TriageDeckView v-if="isTriageView" ref="triageRef" :active="isTriageView" :mounts="bootstrap.mounts" :library-read-only="bootstrap.isReadOnly || !connected" :modal-open="hasOpenModal()" :editing="isEditingKeyFocus" @toast="showToast($event)" @changed="refreshAll(); triageRef?.refreshQueue()" @queue-count="triageCount = $event" />
      <AssetTreeStage v-else-if="activeScope === 'assets' && viewMode === 'gallery' && !isCrossLibrarySearch" :mounts="bootstrap.mounts" :asset-count="bootstrap.counts.assets" @select-mount="selectMount" @show-all="selectScopeDirectional('all')" />
      <DocsWorkbench v-else-if="viewMode === 'docs'" ref="docsRef" :groups="groups" :selected-ids="selectedIds" :primary-selected-id="primarySelectedId" :active-detail="activeDetail" :active-mount="activeMount" :loading="loading" :library-read-only="bootstrap.isReadOnly" :mounts="bootstrap.mounts" @select-item="selectItem" @open-item="openItem({ itemId: $event, action: 'default' })" @context-menu="openContextMenu" @create-journal-today="openNote(true)" @open-create-note="openNote()" @toast="showToast($event)" @saved="refreshSearch" @navigate-item="navigateItem" @item-updated="itemUpdated" @derived-created="jumpToItem($event.uid)" />
      <CollectionsFeed v-else-if="viewMode === 'collections'" ref="feedRef" :groups="groups" :selected-ids="selectedIds" :primary-selected-id="primarySelectedId" :active-platform="activePlatform" :loading="loading" :loading-more="loadingMore" :mounts="bootstrap.mounts" :library-read-only="bootstrap.isReadOnly" :layout-frozen="layoutFrozen" @update:platform="activePlatform = $event" @select-item="selectItem" @open-item="openItem({ itemId: $event, action: 'default' })" @context-menu="openContextMenu" @create-note="openNote()" @export-markdown="exportCollections" @save-to-asset="saveToAsset" @navigate-item="navigateItem" @near-bottom="loadMore" />
      <div v-else class="gallery-stage"><RediscoverStrip :visible="showRediscover" :refresh-key="revision" @select="jumpToItem($event)" @toast="showToast($event)" /><GalleryView ref="galleryRef" :groups="groups" :selected-ids="selectedIds" :primary-selected-id="primarySelectedId" :loading="loading" :loading-more="loadingMore" :connected="connected" :has-active-filters="hasActiveFilters" :is-assets-home="activeScope === 'assets'" :total-library-count="bootstrap.counts.all" :grid-view="gridView" :grid-density="gridDensity" :show-card-titles="showCardTitles" :layout-frozen="layoutFrozen" @select-item="selectItem" @open-item="openItem({ itemId: $event, action: 'default' })" @context-menu="openContextMenu" @clear-filters="clearFilters" @view-all="selectScope('all')" @open-create-note="openNote()" @navigate-item="navigateItem" @near-bottom="loadMore" @thumb-priority="reportThumbPriority" @scroll-activity="refreshScheduler.markScroll()" /></div>
      </div>
      <div v-if="showInspector" class="edge-handle" data-edge="right" role="separator" aria-label="拖动调整检查器宽度" aria-orientation="vertical" tabindex="0" @pointerdown="startEdgeDrag('right', $event)" @keydown.arrow-left="inspectorWidth = Math.min(560, inspectorWidth + 8)" @keydown.arrow-right="inspectorWidth = Math.max(180, inspectorWidth - 8)" />
    </main>
    <InspectorPanel v-if="showInspector && activeDetail" :item="activeDetail" :tags="activeDetail.tags" :is-read-only="activeDetailReadOnly" :loading="loadingDetail" :mounts="bootstrap.mounts" :library-read-only="bootstrap.isReadOnly" :plugin-sections="inspectorPluginSections" :suppressed="pluginSlotSuppressed" :plugin-resize-heights="inspectorResizeHeights" class="pane-right" @close="inspectorEnabled = false" @update-meta="updateMeta" @toggle-tier="setTier([$event.itemId], $event.tier)" @add-tag="addTag([$event.itemId], $event.tag)" @remove-tag="removeTag" @open-item="openItem" @copy-ref="copyRef" @delete-item="deleteItems([$event])" @jump-to-item="jumpToItem" @item-updated="itemUpdated" @toast="showToast($event)" @save-to-asset="saveToAsset" />
    </div>
    <ContextMenu :open="ctxMenu.open" :x="ctxMenu.x" :y="ctxMenu.y" :item="ctxMenuItem" :mounts="bootstrap.mounts" :read-only="ctxMenuReadOnly" :library-read-only="bootstrap.isReadOnly" @close="ctxMenu.open = false" @open-item="openItem" @copy-ref="copyRef" @toggle-tier="setTier([$event.itemId], $event.tier)" @move-to-mount="moveToMount([$event.itemId], $event.targetMountUid)" @delete-item="deleteItems([$event])" @save-to-asset="saveToAsset" />
    <ModalDialogs :add-mount-open="addMountOpen" :create-note-open="createNoteOpen" :save-smart-view-open="saveSmartViewOpen" :delete-confirm="deleteConfirm" :mounts="bootstrap.mounts" :default-mount-uid="defaultWritableMountUid" :smart-view-summary="smartViewSummary" :library-read-only="bootstrap.isReadOnly" :initial-journal="noteJournalInitial" @close-add-mount="addMountOpen = false" @submit-create-workspace="createWorkspace" @submit-add-mount="addMount" @close-create-note="createNoteOpen = false" @submit-create-note="createNote" @close-save-smart-view="saveSmartViewOpen = false" @submit-save-smart-view="saveSmartView" @close-delete-confirm="deleteConfirm = null" @confirm-delete="deleteItems($event, true)" @toast="showToast($event)" />
    <SettingsModal :open="settingsOpen" :initial-section="settingsSection" :mounts="bootstrap.mounts" :hub-data-dir="bootstrap.hubDataDir" :library-read-only="bootstrap.isReadOnly" :groups="groups" @close="settingsOpen = false" @toast="showToast($event)" @changed="refreshAll()" @preferences-saved="preferencesSaved" />
    <div class="toast-stack" aria-live="polite"><TransitionGroup name="toast"><div v-for="entry in toastStack" :key="entry.id" class="toast-bar" role="status"><span>{{ entry.message }}</span><button v-if="entry.showUndo && bootstrap.canUndoDelete" type="button" @click="undoDelete(); dismissToast(entry.id)">撤回 ⌘Z</button><button type="button" aria-label="关闭提示" @click="dismissToast(entry.id)"><IconSvg name="close" /></button></div></TransitionGroup></div>
  </div>
</template>

<style scoped>
/* 018 M1a Pond Island 三栏悬浮壳体：--window-left/right-width 经 @property 注册平滑过渡；
   侧栏/检查器收展期间 GalleryView 冻结重排，transitionend 一次性恢复锚点。 */
.app-shell {
  --window-header-height: 48px;
  --window-edge-duration: var(--ds-duration-medium);
  --window-edge-easing: var(--ds-easing-decelerate);
  width: 100%; height: 100%; min-width: 0; min-height: 0;
  padding: var(--ds-space-sm);
  background: var(--ds-background-secondary);
  overflow: hidden;
}
.island-panes {
  --window-left-width: 0px;
  --window-right-width: 0px;
  display: grid;
  grid-template-columns: var(--window-left-width) minmax(0, 1fr) var(--window-right-width);
  width: 100%; height: 100%; min-width: 0; min-height: 0;
  background: var(--ds-background-primary);
  border: var(--ds-border-width) solid var(--ds-border-subtle);
  border-radius: var(--ds-radius-3xl);
  overflow: hidden;
  position: relative;
  transition: --window-left-width var(--window-edge-duration) var(--window-edge-easing),
    --window-right-width var(--window-edge-duration) var(--window-edge-easing);
}
.app-shell[data-left-open] .island-panes { --window-left-width: var(--window-left-track); }
.app-shell[data-right-open] .island-panes { --window-right-width: var(--window-right-track); }
.pane-left { grid-column: 1; min-width: 0; min-height: 0; overflow: hidden; border-right: var(--ds-border-width) solid var(--ds-border-subtle); }
.pane-right { grid-column: 3; min-width: 0; min-height: 0; overflow: hidden auto; border-left: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-background-primary); }
.main-stage { grid-column: 2; min-width: 0; min-height: 0; display: flex; flex-direction: column; background: var(--ds-background-primary); position: relative; }
.main-stage-body { flex: 1; min-height: 0; display: flex; flex-direction: column; position: relative; }
.gallery-stage { flex: 1; min-height: 0; display: flex; flex-direction: column; }
.main-stage-body[data-direction='forward'] > * { animation: ds-enter-forward var(--ds-duration-medium) var(--ds-easing-snap); }
.main-stage-body[data-direction='back'] > * { animation: ds-enter-back var(--ds-duration-medium) var(--ds-easing-snap); }
@media (prefers-reduced-motion: reduce) {
  .island-panes { transition: none; }
  .main-stage-body[data-direction] > * { animation: none; }
}
html[data-motion-paused='true'] .island-panes { transition: none; }
html[data-motion-paused='true'] .main-stage-body[data-direction] > * { animation: none; }
/* 可拖拽分割线柄：8px 命中区，悬停居中亮出 28px 药丸（Pond _handle 逐值对齐）。 */
.edge-handle { --handle-hit: 8px; --pill-height: 32px; position: absolute; top: var(--window-header-height); bottom: 0; width: var(--handle-hit); z-index: 30; touch-action: none; cursor: col-resize; -webkit-app-region: no-drag; }
.edge-handle[data-edge='left'] { left: calc(var(--window-left-width) - var(--handle-hit) / 2); }
.edge-handle[data-edge='right'] { right: -4px; }
.edge-handle::after { content: ''; position: absolute; left: 50%; top: clamp(calc(var(--pill-height) / 2 + 8px), var(--window-handle-y, 50%), calc(100% - var(--pill-height) / 2 - 8px)); translate: -50% -50%; width: 4px; height: var(--pill-height); background: var(--ds-surface-tertiary); border-radius: var(--ds-radius-full); opacity: 0; scale: 1 .6; transition: opacity var(--ds-duration-fast) var(--ds-easing-standard), scale var(--ds-duration-fast) var(--ds-easing-standard), background var(--ds-duration-fast) var(--ds-easing-standard); pointer-events: none; }
.edge-handle:hover::after, .edge-handle:focus-visible::after, .edge-handle:active::after { opacity: 1; scale: 1 1; background: var(--ds-accent); }
@media (prefers-reduced-motion: reduce) { .edge-handle::after { transition: opacity var(--ds-duration-fast); scale: 1 1; } }
.status-banner { display: flex; align-items: center; gap: 8px; padding: 8px 16px; background: var(--ds-gold-tint); border-bottom: var(--ds-border-width) solid var(--ds-gold-border); color: var(--ds-foreground-primary); font-size: var(--ds-text-mini); flex-shrink: 0; }
.status-banner > :deep(.icon-svg) { color: var(--ds-gold); flex-shrink: 0; }
.status-banner > span:not(.icon-svg) { flex: 1; min-width: 0; }
.status-banner small { display: block; font-size: var(--ds-text-micro); opacity: .8; margin-top: 4px; }
.pairing-banner { background: var(--ds-accent-tint); border-color: var(--ds-accent-border); color: var(--ds-foreground-primary); }
.pairing-banner > :deep(.icon-svg) { color: var(--ds-accent); }
.pairing-banner .btn { font-size: var(--ds-text-mini); }
.recovery-card { margin: 16px 16px 0; padding: 24px; background: var(--ds-gold-tint); border: var(--ds-border-width) solid var(--ds-gold-border); border-radius: var(--ds-radius-xl); display: flex; flex-direction: column; gap: 16px; }
.recovery-card > div { display: flex; align-items: center; gap: 12px; }
.recovery-card > div > :deep(.icon-svg) { color: var(--ds-gold); }
.recovery-card h1 { margin: 0; font-size: var(--ds-text-heading); font-weight: var(--ds-weight-bold); color: var(--ds-foreground-primary); }
.recovery-card p { margin: 4px 0; font-size: var(--ds-text-body); color: var(--ds-foreground-secondary); }
.recovery-card code { display: block; font-size: var(--ds-text-mini); color: var(--ds-foreground-secondary); overflow-wrap: break-word; }
.recovery-card > div:last-child { flex-wrap: wrap; gap: 8px; }
.recovery-card .btn { font-size: var(--ds-text-small); }
/* 堆叠式 Toast：右下角纵向堆叠（新消息在最下），支持撤回动作与展开。 */
.toast-stack { position: fixed; right: 24px; bottom: 24px; z-index: 200; display: flex; flex-direction: column; align-items: flex-end; gap: 8px; max-width: calc(100vw - 48px); }
.toast-bar { display: flex; align-items: center; gap: 12px; padding: 8px 12px 8px 16px; border-radius: var(--ds-radius-full); border: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-background-inverse); color: var(--ds-foreground-inverse); font-size: var(--ds-text-small); font-variant-numeric: tabular-nums; box-shadow: var(--ds-shadow-menu); max-width: 100%; }
.toast-bar > span { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.toast-bar button { color: var(--ds-foreground-inverse); background: color-mix(in srgb, var(--ds-foreground-inverse) 12%, transparent); border-radius: var(--ds-radius-full); padding: var(--ds-space-xs) var(--ds-space-sm); white-space: nowrap; transition: background-color var(--ds-duration-fast) var(--ds-easing-standard); }
.toast-bar button:hover { background: color-mix(in srgb, var(--ds-foreground-inverse) 22%, transparent); }
.batch-bar-enter-active { transition: opacity var(--ds-duration-modal-in) var(--ds-easing-modal-in), transform var(--ds-duration-modal-in) var(--ds-easing-modal-in); }
.batch-bar-leave-active { transition: opacity var(--ds-duration-modal-out) var(--ds-easing-modal-out), transform var(--ds-duration-modal-out) var(--ds-easing-modal-out); }
.batch-bar-enter-from, .batch-bar-leave-to { opacity: 0; transform: translateY(-6px); }
@media (prefers-reduced-motion: reduce) { .batch-bar-enter-active, .batch-bar-leave-active { transition: opacity var(--ds-duration-fast); } .batch-bar-enter-from, .batch-bar-leave-to { transform: none; } }
html[data-motion-paused='true'] .batch-bar-enter-active, html[data-motion-paused='true'] .batch-bar-leave-active { transition: opacity var(--ds-duration-fast); }
html[data-motion-paused='true'] .batch-bar-enter-from, html[data-motion-paused='true'] .batch-bar-leave-to { transform: none; }
.toast-enter-active { transition: transform var(--ds-duration-modal-in) var(--ds-easing-spring-ui), opacity var(--ds-duration-modal-in) var(--ds-easing-modal-in); }
.toast-leave-active { transition: opacity var(--ds-duration-modal-out) var(--ds-easing-modal-out), transform var(--ds-duration-modal-out) var(--ds-easing-modal-out); }
.toast-enter-from { opacity: 0; transform: translateY(8px) scale(.96); }
.toast-leave-to { opacity: 0; transform: translateY(4px) scale(.97); }
@media (prefers-reduced-motion: reduce) { .toast-enter-active { transition: opacity var(--ds-duration-snap); } .toast-enter-from { transform: none; } }
html[data-motion-paused='true'] .toast-enter-active { transition: opacity var(--ds-duration-snap); }
html[data-motion-paused='true'] .toast-enter-from { transform: none; }
.plugin-page-stage { flex: 1; min-height: 0; display: flex; flex-direction: column; gap: 12px; margin: 16px; }
.plugin-page-head { display: flex; align-items: center; gap: 12px; flex-shrink: 0; }
.plugin-page-head strong { font-size: var(--ds-text-heading); font-weight: var(--ds-weight-bold); color: var(--ds-foreground-primary); }
.plugin-page-head span { color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); }
.plugin-page-head .btn { margin-left: auto; font-size: var(--ds-text-mini); }
.plugin-page-host { flex: 1; min-height: 0; }
@media (max-width: 900px) { .app-shell { padding: var(--ds-space-sm); } .recovery-card { margin: 8px; } }
</style>
