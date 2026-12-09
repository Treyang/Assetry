<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { assetryClient, EMPTY_BOOTSTRAP, EMPTY_PREFERENCES, isDesktopConnected, normalizeSmartViews } from './api/client'
import AssetTreeStage from './components/AssetTreeStage.vue'
import BatchBar from './components/BatchBar.vue'
import CollectionsFeed from './components/CollectionsFeed.vue'
import ContextMenu from './components/ContextMenu.vue'
import DocsWorkbench from './components/DocsWorkbench.vue'
import GalleryView from './components/GalleryView.vue'
import IconSvg from './components/IconSvg.vue'
import InspectorPanel from './components/InspectorPanel.vue'
import MiniPopoverView from './components/MiniPopoverView.vue'
import ModalDialogs, { type PendingDeleteConfirm } from './components/ModalDialogs.vue'
import PluginSlotHost from './components/PluginSlotHost.vue'
import SettingsModal from './components/SettingsModal.vue'
import SidebarNav from './components/SidebarNav.vue'
import TopToolbar from './components/TopToolbar.vue'
import type {
  BootstrapDTO, BridgeStatusDTO, CaptureStatusDTO, CopyRefKind, CorruptStateDTO, ExtCountDTO,
  ItemDetailDTO, ItemGroupDTO, KindGroup, MountCapability, OpenAction, OpenPluginPageEvent,
  PluginInfoDTO, PreferencesDTO, ScopeType, SearchReq, SearchResp, SmartViewPreset, TagCountDTO, TreeNodeDTO,
} from './types/ipc'
import { enabledSidebarPages, matchInspectorSections, matchMountViews, type PluginSidebarEntry } from './utils/pluginSlot'
import { copyToClipboard, isEditableElement, isMountWritable, itemIsReadOnly, kindGroupLabel, clearStoredSmartViews, loadSmartViews, markSmartViewsMigrated, saveSmartViews, smartViewsMigrationDone } from './utils/format'
import { appendDedup, groupKey, hasNextPage, PAGE_SIZE, refreshPageSizes } from './utils/pager'
import type { ScrollAnchor } from './utils/virtualLayout'
import { applyPreferencesTheme } from './utils/theme'

const connected = ref(isDesktopConnected())
/** 017 M3 受信迷你浮窗路由：#\/mini/<entry> 时仅渲染极简迷你面板（MiniPopoverView 自理数据）。 */
const miniHash = ref(window.location.hash)
const miniEntry = computed(() => {
  const match = miniHash.value.match(/^#\/mini\/([a-z0-9-]+)$/)
  return match ? match[1] : ''
})
const isMini = computed(() => miniEntry.value !== '')
function onHashChange() { miniHash.value = window.location.hash }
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
const kindGroup = ref<KindGroup>('')
const selectedExts = ref<string[]>([])
const selectedTags = ref<string[]>([])
const scopePinned = ref(false)
const loading = ref(false)
const groups = ref<ItemGroupDTO[]>([])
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
const homeView = ref<'gallery' | 'tree'>('gallery')
const ctxMenu = reactive({ open: false, itemId: '', x: 0, y: 0 })
const toast = ref<{ message: string; showUndo?: boolean } | null>(null)
/** 017 M2-B 插件状态：插件列表、侧栏插件页、挂载视图绑定与插件自适应高度。 */
const plugins = ref<PluginInfoDTO[]>([])
const activePluginPage = ref<OpenPluginPageEvent | null>(null)
const mountViewKey = ref('')
const mountViewBindings = reactive<Record<string, string>>({})
const pluginHeightsByPlugin = reactive<Record<string, number>>({})
let mountViewSeq = 0
let toastTimer = 0
let searchTimer = 0
let changedTimer = 0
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
const toolbarRef = ref<InstanceType<typeof TopToolbar> | null>(null)
const galleryRef = ref<InstanceType<typeof GalleryView> | null>(null)
const docsRef = ref<InstanceType<typeof DocsWorkbench> | null>(null)
const feedRef = ref<InstanceType<typeof CollectionsFeed> | null>(null)
const activeMount = computed(() => activeScope.value === 'mount' ? bootstrap.value.mounts.find((mount) => mount.uid === activeMountUid.value) ?? null : null)
const isCrossLibrarySearch = computed(() => !scopePinned.value && Boolean(query.value.trim() || kindGroup.value || selectedExts.value.length || selectedTags.value.length))
const viewMode = computed(() => !isCrossLibrarySearch.value && activeScope.value === 'collections' ? 'collections' : !isCrossLibrarySearch.value && activeMount.value?.viewMode === 'docs' ? 'docs' : 'gallery')
const scopeTitle = computed(() => activeMount.value?.name ?? ({ assets: '资产', all: assetsOnly.value ? '全部 · 精选' : '全部', collections: '收藏夹', untagged: '未打标', mount: '文件夹' }[activeScope.value]))
const scopePillLabel = computed(() => scopePinned.value ? scopeTitle.value : '')
const hasActiveFilters = computed(() => Boolean(query.value.trim() || kindGroup.value || selectedExts.value.length || selectedTags.value.length || assetsOnly.value))
const showInspector = computed(() => inspectorEnabled.value && selectedIds.value.size === 1 && activeDetail.value !== null && viewMode.value !== 'docs')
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
/**
 * 插件槽模态抑制：任意弹窗/菜单打开时强制收起原生插件 WebView，防止压盖 Vue 弹窗。
 * 权限确认卡位于设置窗内，由 settingsOpen 覆盖。
 */
const pluginSlotSuppressed = computed(() => settingsOpen.value || addMountOpen.value || createNoteOpen.value || saveSmartViewOpen.value || Boolean(deleteConfirm.value) || ctxMenu.open)

function showToast(message: string, options?: { showUndo?: boolean; durationMs?: number }) {
  window.clearTimeout(toastTimer)
  toast.value = { message, showUndo: options?.showUndo }
  toastTimer = window.setTimeout(() => { toast.value = null }, options?.durationMs ?? 3600)
}
function errorMessage(error: unknown, fallback = '操作失败') { return error instanceof Error && error.message ? error.message : fallback }
function handleError(error: unknown, fallback?: string) { showToast(errorMessage(error, fallback)) }
async function localWrite<T>(operation: () => Promise<T>): Promise<T> {
  writeDepth++
  try { return await operation() }
  finally {
    writeDepth--
    // 各业务处理器在完成时刷新；通知只负责外部与异步变更。
    window.clearTimeout(changedTimer)
  }
}
function buildSearchReq(offset = 0, limit = PAGE_SIZE): SearchReq {
  const hasFilters = Boolean(query.value.trim() || kindGroup.value || selectedExts.value.length || selectedTags.value.length)
  const req: SearchReq = { query: query.value.trim(), scope: activeScope.value, scopePinned: scopePinned.value, limit, offset, assetsOnly: activeScope.value === 'assets' || assetsOnly.value }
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
async function runSearch(silent = false, mode: SearchMode = 'reset') {
  const seq = ++searchSeq
  const version = searchVersion
  const queryKey = currentQueryKey()
  // 查询键变化或首屏无 revision 时强制走 reset（回顶）；同查询后台变更走 refresh（锚点保位）。
  const reset = mode === 'reset' || queryKey !== activeQueryKey || !revision.value
  if (!silent) loading.value = true
  const anchor = reset ? null : captureAnchor()
  const previousRevision = revision.value
  let superseded = false
  try {
    if (reset) {
      const response = await assetryClient.search(buildSearchReq(0, PAGE_SIZE))
      if (seq !== searchSeq || version !== searchVersion) { superseded = true; return }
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
        const response = await assetryClient.search(buildSearchReq(offset, size))
        if (seq !== searchSeq || version !== searchVersion) { superseded = true; return }
        last = response
        merged = appendDedup(merged, response.groups, groupKey)
        offset += size
        if (response.nextOffset < 0) break
      }
      if (!last) return
      acceptPageMeta(last); activeQueryKey = queryKey
      if (last.revision === previousRevision && merged.length === groups.value.length) return
      revision.value = last.revision
      groups.value = merged
      syncSelection()
      await nextTick(); restoreAnchor(anchor)
    }
  } catch (error) { if (!superseded && seq === searchSeq && version === searchVersion) handleError(error, '检索条目失败') }
  finally { if (seq === searchSeq) loading.value = false }
}
async function requestSearch(silent = false, mode: SearchMode = 'reset') {
  if (searchRunning) { queuedSilent = silent; queuedMode = mode; searchQueued = true; searchSeq++; loading.value = true; return }
  searchRunning = true
  try {
    let jobSilent = silent
    let jobMode = mode
    do {
      searchQueued = false
      const version = searchVersion
      await runSearch(jobSilent, jobMode)
      if (searchQueued) { jobSilent = queuedSilent; jobMode = queuedMode }
      else if (version !== searchVersion) { searchQueued = true; jobSilent = silent; jobMode = 'reset' }
    } while (searchQueued)
  } finally { searchRunning = false }
}
function refreshSearch() { invalidateSearch(); void requestSearch(true, 'refresh') }
/** 滚动距底部续载：Gallery/CollectionsFeed 在距底 <= 2 视口高时触发，内部双闸门防并发与无下一页空转。 */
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
function invalidateSearch() { searchVersion++ }
function scheduleSearch(delay = 160) { window.clearTimeout(searchTimer); invalidateSearch(); searchTimer = window.setTimeout(() => void requestSearch(), delay) }
async function loadDetail(id: string) {
  if (!id || !isDesktopConnected()) return
  const seq = ++detailSeq
  loadingDetail.value = true
  try { const detail = await assetryClient.getItem(id); if (seq === detailSeq) activeDetail.value = detail }
  catch (error) { if (seq === detailSeq) handleError(error, '读取条目详情失败') }
  finally { if (seq === detailSeq) loadingDetail.value = false }
}
async function refreshAll(silent = true) { invalidateSearch(); await Promise.all([refreshBootstrap(), requestSearch(silent, 'refresh')]); if (selectedIds.value.size === 1 && primarySelectedId.value) void loadDetail(primarySelectedId.value) }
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
  openPluginPage({ pluginId: entry.pluginId, pageId: entry.pageId, page: entry.page })
}
function closePluginStage() {
  if (activeMountView.value) void setMountView('')
  activePluginPage.value = null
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

function selectScope(scope: ScopeType) { activePluginPage.value = null; activeScope.value = scope; activeMountUid.value = ''; activeSubPath.value = ''; activePlatform.value = ''; scopePinned.value = !['all', 'assets'].includes(scope); assetsOnly.value = false; homeView.value = 'gallery'; void syncMountViewBinding(); void requestSearch() }
function selectMount(uid: string, path = '') { activePluginPage.value = null; activeScope.value = 'mount'; activeMountUid.value = uid; activeSubPath.value = path; activePlatform.value = ''; scopePinned.value = true; homeView.value = 'gallery'; void syncMountViewBinding(); void requestSearch() }
function toggleAssetsOnly() {
  if (activeScope.value === 'assets') { activeScope.value = 'all'; assetsOnly.value = false }
  else if (activeScope.value === 'all') { activeScope.value = 'assets'; assetsOnly.value = false }
  else assetsOnly.value = !assetsOnly.value
  void requestSearch()
}
function toggleExt(ext: string) { selectedExts.value = selectedExts.value.includes(ext) ? selectedExts.value.filter((item) => item !== ext) : [...selectedExts.value, ext]; void requestSearch() }
function toggleTag(tag: string) { selectedTags.value = selectedTags.value.includes(tag) ? selectedTags.value.filter((item) => item !== tag) : [...selectedTags.value, tag]; void requestSearch() }
function clearFilters() { query.value = ''; kindGroup.value = ''; selectedExts.value = []; selectedTags.value = []; assetsOnly.value = false; activeSubPath.value = ''; void requestSearch() }
watch(query, () => scheduleSearch())
watch(kindGroup, () => { invalidateSearch(); void requestSearch() })
watch(activePlatform, () => { invalidateSearch(); void requestSearch() })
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
async function copyRef(payload: { itemId: string; kind: CopyRefKind }) { try { const result = await assetryClient.copyRef(payload); if (!isDesktopConnected() && result.text && !await copyToClipboard(result.text)) throw new Error('剪贴板写入失败'); showToast(payload.kind === 'markdown' ? '已复制 Markdown 链接' : '已复制路径') } catch (error) { handleError(error, '复制引用失败') } }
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
    await requestSearch(true); selectedIds.value = new Set([detail.id]); primarySelectedId.value = detail.id; activeDetail.value = detail; inspectorEnabled.value = true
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
function applySmartView(preset: SmartViewPreset) { activeScope.value = preset.scope; activeMountUid.value = preset.mountUid ?? ''; activeSubPath.value = preset.relPath ?? ''; activePlatform.value = preset.platform ?? ''; query.value = preset.query ?? ''; kindGroup.value = preset.kindGroup ?? ''; selectedExts.value = [...preset.exts]; selectedTags.value = [...preset.tags]; scopePinned.value = preset.scopePinned; assetsOnly.value = Boolean(preset.assetsOnly); void requestSearch(); showToast(`已切换至「${preset.name}」`) }
function openContextMenu(payload: { itemId: string; x: number; y: number }) { if (!selectedIds.value.has(payload.itemId)) selectItem(payload.itemId, new MouseEvent('click')); Object.assign(ctxMenu, { ...payload, open: true }) }
function openSettings(section = 'general') { settingsSection.value = section || 'general'; settingsOpen.value = true }
function preferencesSaved(next: PreferencesDTO) { preferences.value = { ...EMPTY_PREFERENCES, ...next }; applyPreferencesTheme(preferences.value) }
async function resolvePairing(approve: boolean) { try { await assetryClient.resolvePairing(approve); showToast(approve ? '已允许扩展配对' : '已拒绝本次配对'); await refreshBridge() } catch (error) { handleError(error, '处理配对失败') } }
async function recover(mode: 'backup' | 'readonly') { try { if (mode === 'backup') await assetryClient.recoverFromBackup(); else await assetryClient.openCorruptReadOnly(); showToast(mode === 'backup' ? '已从最近备份恢复' : '已以只读保护模式打开'); await Promise.all([refreshAll(), refreshCorrupt()]) } catch (error) { handleError(error, '恢复失败'); await refreshCorrupt() } }
async function exportCollections() { try { const result = await assetryClient.exportCollectionsMarkdown(); if (!result.canceled) showToast(`已导出 ${result.groupCount} 组收藏到 ${result.outputPath}`) } catch (error) { handleError(error, '导出失败') } }
function hasOpenModal() { return addMountOpen.value || createNoteOpen.value || saveSmartViewOpen.value || settingsOpen.value || Boolean(deleteConfirm.value) || Boolean(document.querySelector('dialog[open]')) }
function globalKeydown(event: KeyboardEvent) {
  const mod = event.metaKey || event.ctrlKey
  if (mod && event.key === ',') { event.preventDefault(); openSettings(); return }
  if (mod && event.key.toLowerCase() === 'f') { event.preventDefault(); if (!settingsOpen.value) toolbarRef.value?.focusSearch(); return }
  if (event.key === 'Escape') { if (ctxMenu.open) ctxMenu.open = false; else if (!hasOpenModal() && isEditableElement(document.activeElement)) (document.activeElement as HTMLElement).blur(); else if (!hasOpenModal()) clearSelection(); return }
  if (hasOpenModal() || isEditableElement(document.activeElement)) return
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
  window.addEventListener('keydown', globalKeydown)
  unsubs = [
    assetryClient.onAssetryChanged(() => {
      if (writeDepth > 0) { window.clearTimeout(changedTimer); return }
      window.clearTimeout(changedTimer)
      changedTimer = window.setTimeout(() => { invalidateSearch(); void Promise.all([refreshBootstrap(), requestSearch(true, 'refresh'), refreshBridge(), refreshPlugins()]) }, 120)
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
      if (event.filter === 'pins') showToast('挂线固定项在顶部挂线左区，文件均在全部素材中')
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
onBeforeUnmount(() => { window.removeEventListener('keydown', globalKeydown); window.removeEventListener('hashchange', onHashChange); for (const fn of unsubs) fn(); for (const timer of [toastTimer, searchTimer, changedTimer, bridgeTimer]) window.clearTimeout(timer) })
</script>

<template>
  <MiniPopoverView v-if="isMini" :entry="miniEntry" />
  <div v-else class="app-shell"><SidebarNav :counts="bootstrap.counts" :mounts="bootstrap.mounts" :tags="bootstrap.tags" :smart-views="smartViews" :active-scope="activeScope" :active-mount-uid="activeMountUid" :active-sub-path="activeSubPath" :active-tags="selectedTags" :tree-by-mount="treeByMount" :loading-tree-mounts="treeLoading" :connected="connected" :preferences="preferences" :library-read-only="bootstrap.isReadOnly" :plugin-pages="sidebarPluginEntries" :active-plugin-key="activePluginKey" @select-scope="selectScope" @select-mount="selectMount" @expand-mount="expandMount" @open-add-mount="addMountOpen = true" @toggle-mount-capability="updateCapability" @rescan-mount="rescanMount" @remove-mount="removeMount" @relocate-mount="relocateMount" @apply-smart-view="applySmartView" @delete-smart-view="deleteSmartView" @toggle-global-tag="(tag) => { scopePinned = false; toggleTag(tag) }" @open-settings="openSettings" @open-plugin-page="openPluginPageFromSidebar" />
    <main class="main-stage"><div v-if="!connected" class="status-banner is-warning"><IconSvg name="alert" /><span>当前为浏览器预览，未连接桌面 IPC。仅展示空态，未使用模拟资产。</span></div>
      <div v-if="captureConflict && !captureConflictDismissed" class="status-banner" role="alert"><IconSvg name="alert" /><span>{{ captureConflict.conflictMessage || '截屏接管遇到冲突，请到设置中处理' }}</span><button type="button" class="btn btn-primary" @click="openSettings('notch')">去处理</button><button type="button" class="btn btn-subtle" @click="captureConflictDismissed = true">关闭</button></div>
      <section v-if="corrupt.isActive" class="recovery-card" aria-labelledby="recovery-title"><div><IconSvg name="alert" /><span><h1 id="recovery-title">索引数据库需要恢复</h1><p>{{ corrupt.errorText || '选择一个恢复方式，原文件不会受影响。' }}</p><code v-if="corrupt.latestBackupPath">{{ corrupt.latestBackupPath }}</code></span></div><div><button type="button" class="btn btn-primary" :disabled="!corrupt.latestBackupPath" @click="recover('backup')">从最近备份恢复</button><button type="button" class="btn btn-subtle" @click="recover('readonly')">只读保护打开</button><button type="button" class="btn btn-subtle" @click="openSettings()">改选迁移目录</button></div></section>
      <div v-if="bridge.pendingPair" class="status-banner pairing-banner" role="alert"><IconSvg name="link" /><span><strong>{{ bridge.pendingPair.extensionName || '浏览器扩展' }}</strong> 请求连接 assetry<small>{{ bridge.pendingPair.origin || bridge.pendingPair.extensionId }}</small></span><button type="button" class="btn btn-primary" @click="resolvePairing(true)">允许配对</button><button type="button" class="btn btn-subtle" @click="resolvePairing(false)">拒绝</button></div>
      <TopToolbar ref="toolbarRef" :scope-title="scopeTitle" :total="total" :scope="activeScope" :assets-only="activeScope === 'assets' || assetsOnly" :query="query" :kind-group="kindGroup" :scope-pinned="scopePinned" :scope-pill-label="scopePillLabel" :active-sub-path="activeSubPath" :active-mount="activeMount" :selected-exts="selectedExts" :selected-tags="selectedTags" :available-exts="availableExts" :top-tags="topTags" :inspector-open="inspectorEnabled" :loading="loading" :home-view="homeView" :read-only="bootstrap.isReadOnly || !connected" :mount-views="currentMountViews" :active-mount-view-key="effectiveMountViewKey" @update:query="query = $event" @update:kind-group="kindGroup = $event" @toggle-assets-only="toggleAssetsOnly" @clear-scope-pin="scopePinned = false; activeSubPath = ''; requestSearch()" @clear-sub-path="activeSubPath = ''; requestSearch()" @toggle-ext="toggleExt" @toggle-tag="toggleTag" @clear-filters="clearFilters" @open-save-smart-view="saveSmartViewOpen = true" @open-create-note="openNote()" @refresh="refreshAll(false)" @toggle-inspector="inspectorEnabled = !inspectorEnabled" @update:home-view="homeView = $event" @set-mount-view="setMountView" />
      <BatchBar v-if="selectedIds.size > 1" :selected-count="selectedIds.size" :mounts="bootstrap.mounts" :can-undo-delete="bootstrap.canUndoDelete" :read-only="selectedReadOnly" :can-set-tier="canSetTier" @batch-add-tag="addTag([...selectedIds], $event)" @batch-set-tier="setTier([...selectedIds], $event)" @batch-move="moveToMount([...selectedIds], $event)" @batch-delete="deleteItems([...selectedIds])" @undo-delete="undoDelete" @clear-selection="clearSelection" />
      <section v-if="pluginStageActive" class="plugin-page-stage"><div class="plugin-page-head"><strong>{{ activeMountView?.title ?? activePluginEntry?.title ?? activePluginPage?.pageId }}</strong><span>{{ activeMountView?.pluginName ?? activePluginEntry?.pluginName ?? activePluginPage?.pluginId }}</span><button type="button" class="btn btn-subtle" @click="closePluginStage">返回默认视图</button></div><PluginSlotHost v-if="activeMountView" :plugin-id="activeMountView.pluginId" :page-id="activeMountView.viewId" :page="activeMountView.page" :mount-uid="activeMountUid" :suppressed="pluginSlotSuppressed" class="plugin-page-host" /><PluginSlotHost v-else-if="activePluginPage" :plugin-id="activePluginPage.pluginId" :page-id="activePluginPage.pageId" :page="activePluginPage.page" :suppressed="pluginSlotSuppressed" class="plugin-page-host" /></section>
      <AssetTreeStage v-else-if="activeScope === 'assets' && homeView === 'tree' && viewMode === 'gallery' && !isCrossLibrarySearch" :mounts="bootstrap.mounts" :asset-count="bootstrap.counts.assets" @select-mount="selectMount" @show-gallery="homeView = 'gallery'" />
      <DocsWorkbench v-else-if="viewMode === 'docs'" ref="docsRef" :groups="groups" :selected-ids="selectedIds" :primary-selected-id="primarySelectedId" :active-detail="activeDetail" :active-mount="activeMount" :loading="loading" :library-read-only="bootstrap.isReadOnly" @select-item="selectItem" @open-item="openItem({ itemId: $event, action: 'default' })" @context-menu="openContextMenu" @create-journal-today="openNote(true)" @open-create-note="openNote()" @toast="showToast($event)" @saved="refreshSearch" @navigate-item="navigateItem" />
      <CollectionsFeed v-else-if="viewMode === 'collections'" ref="feedRef" :groups="groups" :selected-ids="selectedIds" :primary-selected-id="primarySelectedId" :active-platform="activePlatform" :loading="loading" :loading-more="loadingMore" :mounts="bootstrap.mounts" :library-read-only="bootstrap.isReadOnly" @update:platform="activePlatform = $event" @select-item="selectItem" @open-item="openItem({ itemId: $event, action: 'default' })" @context-menu="openContextMenu" @create-note="openNote()" @export-markdown="exportCollections" @save-to-asset="saveToAsset" @navigate-item="navigateItem" @near-bottom="loadMore" />
      <GalleryView v-else ref="galleryRef" :groups="groups" :selected-ids="selectedIds" :primary-selected-id="primarySelectedId" :loading="loading" :loading-more="loadingMore" :connected="connected" :has-active-filters="hasActiveFilters" :is-assets-home="activeScope === 'assets'" :total-library-count="bootstrap.counts.all" @select-item="selectItem" @open-item="openItem({ itemId: $event, action: 'default' })" @context-menu="openContextMenu" @clear-filters="clearFilters" @view-all="selectScope('all')" @open-create-note="openNote()" @navigate-item="navigateItem" @near-bottom="loadMore" />
    </main>
    <InspectorPanel v-if="showInspector && activeDetail" :item="activeDetail" :tags="activeDetail.tags" :is-read-only="activeDetailReadOnly" :loading="loadingDetail" :mounts="bootstrap.mounts" :library-read-only="bootstrap.isReadOnly" :plugin-sections="inspectorPluginSections" :suppressed="pluginSlotSuppressed" :plugin-resize-heights="inspectorResizeHeights" @close="inspectorEnabled = false" @update-meta="updateMeta" @toggle-tier="setTier([$event.itemId], $event.tier)" @add-tag="addTag([$event.itemId], $event.tag)" @remove-tag="removeTag" @open-item="openItem" @copy-ref="copyRef" @delete-item="deleteItems([$event])" @jump-to-item="jumpToItem" @item-updated="itemUpdated" @toast="showToast($event)" @save-to-asset="saveToAsset" />
    <ContextMenu :open="ctxMenu.open" :x="ctxMenu.x" :y="ctxMenu.y" :item="ctxMenuItem" :mounts="bootstrap.mounts" :read-only="ctxMenuReadOnly" :library-read-only="bootstrap.isReadOnly" @close="ctxMenu.open = false" @open-item="openItem" @copy-ref="copyRef" @toggle-tier="setTier([$event.itemId], $event.tier)" @move-to-mount="moveToMount([$event.itemId], $event.targetMountUid)" @delete-item="deleteItems([$event])" @save-to-asset="saveToAsset" />
    <ModalDialogs :add-mount-open="addMountOpen" :create-note-open="createNoteOpen" :save-smart-view-open="saveSmartViewOpen" :delete-confirm="deleteConfirm" :mounts="bootstrap.mounts" :default-mount-uid="defaultWritableMountUid" :smart-view-summary="smartViewSummary" :library-read-only="bootstrap.isReadOnly" :initial-journal="noteJournalInitial" @close-add-mount="addMountOpen = false" @submit-create-workspace="createWorkspace" @submit-add-mount="addMount" @close-create-note="createNoteOpen = false" @submit-create-note="createNote" @close-save-smart-view="saveSmartViewOpen = false" @submit-save-smart-view="saveSmartView" @close-delete-confirm="deleteConfirm = null" @confirm-delete="deleteItems($event, true)" @toast="showToast($event)" />
    <SettingsModal :open="settingsOpen" :initial-section="settingsSection" :mounts="bootstrap.mounts" :hub-data-dir="bootstrap.hubDataDir" :library-read-only="bootstrap.isReadOnly" :groups="groups" @close="settingsOpen = false" @toast="showToast($event)" @changed="refreshAll()" @preferences-saved="preferencesSaved" />
    <Transition name="toast"><div v-if="toast" class="toast-bar" role="status"><span>{{ toast.message }}</span><button v-if="toast.showUndo && bootstrap.canUndoDelete" type="button" @click="undoDelete">撤回 ⌘Z</button><button type="button" aria-label="关闭提示" @click="toast = null"><IconSvg name="close" :size="12" /></button></div></Transition>
  </div>
</template>

<style scoped>
.app-shell { width: 100%; height: 100%; display: flex; min-width: 0; min-height: 0; overflow: hidden; background: var(--paper); }.main-stage { flex: 1; min-width: 0; min-height: 0; display: flex; flex-direction: column; background: var(--paper); }.status-banner { display: flex; align-items: center; gap: 8px; padding: 8px 16px; background: var(--warn-bg); border-bottom: 1px solid var(--warn-border); color: var(--warn); font-size: 11px; flex-shrink: 0; }.status-banner > span { flex: 1; min-width: 0; }.status-banner small { display: block; font-size: 9px; opacity: .8; margin-top: 4px; }.pairing-banner { background: var(--accent-soft); border-color: var(--accent-ring); color: var(--ink); }.pairing-banner > :deep(.icon-svg) { color: var(--accent); }.pairing-banner .btn { font-size: 10px; }.recovery-card { margin: 12px 16px 0; padding: 16px; background: var(--warn-bg); border: 1px solid var(--warn-border); border-radius: 16px; display: flex; flex-direction: column; gap: 16px; }.recovery-card > div { display: flex; align-items: center; gap: 12px; }.recovery-card > div > :deep(.icon-svg) { color: var(--warn); }.recovery-card h1 { margin: 0; font-size: 13px; color: var(--ink); }.recovery-card p { margin: 4px 0; font-size: 11px; color: var(--muted); }.recovery-card code { display: block; font-size: 9px; color: var(--muted); overflow-wrap: break-word; }.recovery-card > div:last-child { flex-wrap: wrap; gap: 8px; }.recovery-card .btn { font-size: 10px; }.toast-bar { position: fixed; left: 50%; bottom: 20px; transform: translateX(-50%); z-index: 200; display: flex; align-items: center; gap: 12px; padding: 8px 12px 8px 16px; border-radius: 9999px; background: var(--toast-bg); color: var(--toast-fg); font-size: 11px; box-shadow: var(--shadow-lg); max-width: calc(100vw - 32px); }.toast-bar > span { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }.toast-bar button { color: #f3c4ae; padding: 4px; white-space: nowrap; }.toast-enter-active { transition: transform 180ms var(--ease-out), opacity 180ms var(--ease-out); }.toast-leave-active { transition: transform 135ms var(--ease-in), opacity 135ms var(--ease-in); }.toast-enter-from, .toast-leave-to { opacity: 0; transform: translate(-50%, 8px); }.plugin-page-stage { flex: 1; min-height: 0; display: flex; flex-direction: column; gap: 10px; margin: 12px 16px 16px; }.plugin-page-head { display: flex; align-items: center; gap: 10px; flex-shrink: 0; }.plugin-page-head strong { font-size: 13px; color: var(--ink); }.plugin-page-head span { color: var(--muted); font-size: 11px; }.plugin-page-head .btn { margin-left: auto; font-size: 11px; }.plugin-page-host { flex: 1; min-height: 0; }
@media (prefers-reduced-motion: reduce) { .toast-enter-active, .toast-leave-active { transition: opacity 135ms var(--ease-out); }.toast-enter-from, .toast-leave-to { transform: translateX(-50%); } }
@media (max-width: 900px) { .app-shell { --sidebar-w: 184px; }.recovery-card { margin: 8px; } }
</style>
