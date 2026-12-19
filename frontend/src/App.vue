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
import TriageDeckView from './components/TriageDeckView.vue'
import RediscoverStrip from './components/RediscoverStrip.vue'
import MiniPopoverView from './components/MiniPopoverView.vue'
import ModalDialogs, { type PendingDeleteConfirm } from './components/ModalDialogs.vue'
import PluginSlotHost from './components/PluginSlotHost.vue'
import SettingsModal from './components/SettingsModal.vue'
import SidebarNav from './components/SidebarNav.vue'
import TopToolbar from './components/TopToolbar.vue'
import { useDesktopEvents } from './composables/useDesktopEvents'
import { useLayoutState } from './composables/useLayoutState'
import { useSearchState } from './composables/useSearchState'
import type {
  BootstrapDTO, BridgeStatusDTO, CaptureStatusDTO, CopyRefKind, CorruptStateDTO,
  ItemDetailDTO, MountCapability, OpenAction, OpenPluginPageEvent,
  PluginInfoDTO, PreferencesDTO, ScopeType, SmartViewPreset, TreeNodeDTO,
} from './types/ipc'
import { enabledSidebarPages, matchInspectorSections, matchMountViews, type PluginSidebarEntry } from './utils/pluginSlot'
import { copyToClipboard, isEditableElement, isMountWritable, itemIsReadOnly, kindGroupLabel, clearStoredSmartViews, loadSmartViews, markSmartViewsMigrated, saveSmartViews, smartViewsMigrationDone } from './utils/format'
import type { ScrollAnchor } from './utils/virtualLayout'
import { applyPreferencesTheme, resolveTheme } from './utils/theme'

const connected = ref(isDesktopConnected())
/** 017 M3 受信迷你浮窗路由：#/mini/<entry> 时仅渲染极简迷你面板（MiniPopoverView 自理数据）。 */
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
const captureConflict = ref<CaptureStatusDTO | null>(null)
const captureConflictDismissed = ref(false)
async function refreshCaptureConflict() {
  if (!connected.value) return
  try {
    const status = await assetryClient.getCaptureStatus()
    captureConflict.value = status.conflictKind ? status : null
  } catch { captureConflict.value = null }
}

const triageCount = ref(0)
const triageRef = ref<InstanceType<typeof TriageDeckView> | null>(null)
const toolbarRef = ref<InstanceType<typeof TopToolbar> | null>(null)
const galleryRef = ref<InstanceType<typeof GalleryView> | null>(null)
const docsRef = ref<InstanceType<typeof DocsWorkbench> | null>(null)
const feedRef = ref<InstanceType<typeof CollectionsFeed> | null>(null)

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
const ctxMenu = reactive({ open: false, itemId: '', x: 0, y: 0 })
const plugins = ref<PluginInfoDTO[]>([])
const activePluginPage = ref<OpenPluginPageEvent | null>(null)
const mountViewKey = ref('')
const mountViewBindings = reactive<Record<string, string>>({})
const pluginHeightsByPlugin = reactive<Record<string, number>>({})
const viewOptionsOpen = ref(false)
const isEditingKeyFocus = ref(false)

let mountViewSeq = 0
let bridgeTimer = 0
let detailSeq = 0
let viewPrefTimer = 0

const {
  sidebarOpen, sidebarWidth, inspectorWidth, layoutFrozen, stageDirection,
  gridView, gridDensity, showCardTitles, toastStack,
  freezeLayoutForTransition, onPaneTransitionEnd, toggleSidebar, startEdgeDrag,
  dismissToast, showToast, syncLayoutFromPreferences, disposeLayoutTimers,
} = useLayoutState({ initialPrefs: preferences.value })

function errorMessage(error: unknown, fallback = '操作失败') { return error instanceof Error && error.message ? error.message : fallback }
function handleError(error: unknown, fallback?: string) { showToast(errorMessage(error, fallback)) }

function activeScrollView() {
  return viewMode.value === 'gallery' ? galleryRef.value : viewMode.value === 'collections' ? feedRef.value : null
}
function captureAnchor() {
  const anchor = activeScrollView()?.getTopAnchor() ?? null
  return anchor ? { anchorUid: anchor.id, offsetInViewport: -anchor.deltaY } : null
}
function restoreAnchor(anchor: { anchorUid: string; offsetInViewport: number } | null) {
  if (!anchor) return
  const scrollAnchor: ScrollAnchor = { id: anchor.anchorUid, deltaY: -anchor.offsetInViewport }
  activeScrollView()?.restoreAnchor(scrollAnchor)
}
function resetActiveScroll() { activeScrollView()?.resetScroll() }

const {
  activeScope, activeMountUid, activeSubPath, activePlatform, assetsOnly,
  query, semanticEnabled, kindGroup, selectedExts, selectedTags, selectedColors, sortBy, scopePinned,
  loading, groups, total, revision, nextOffset, loadingMore, availableExts, topTags,
  isTriageView, isCrossLibrarySearch, hasActiveFilters,
  invalidateSearch, requestSearch, scheduleSearch, submitHybridSearch, searchNow, refreshSearch, loadMore,
  toggleColor, toggleAssetsOnly, toggleExt, toggleTag, clearFilters, disposeSearchTimers,
} = useSearchState({
  search: (req) => assetryClient.search(req),
  isScrolling: () => refreshScheduler.isScrolling(),
  captureAnchor,
  restoreAnchor,
  resetActiveScroll,
  onSelectionSync: () => syncSelection(),
  onError: (error, fallback) => handleError(error, fallback),
})

const { refreshScheduler, localWrite, subscribe: subscribeDesktopEvents, dispose: disposeDesktopEvents } = useDesktopEvents({
  source: assetryClient,
  onRefresh: (action) => {
    invalidateSearch()
    if (action.searchOnly) { void searchNow(true, 'refresh'); return }
    void Promise.all([refreshBootstrap(), searchNow(true, 'refresh'), refreshBridge(), refreshPlugins()])
  },
  onOpenSettings: (sec) => openSettings(sec),
  onSelectItem: (id) => void jumpToItem(id),
  onNotice: (msg) => showToast(msg, { durationMs: 4800 }),
  onOpenPluginPage: (event) => openPluginPage(event),
  onPluginPageClose: (event) => { if (activePluginPage.value?.pluginId === event.pluginId) activePluginPage.value = null },
  onPluginPageResize: (event) => { pluginHeightsByPlugin[event.pluginId] = event.height },
  onLineFilter: (event) => {
    selectScope('all')
    if (event.filter === 'pins') showToast('已置顶条目显示在顶部小窗，文件在「全部」中')
  },
  onPaceChanged: (event) => { document.documentElement.dataset.motionPaused = event.motionPaused ? 'true' : 'false' },
})

const activeMount = computed(() => activeScope.value === 'mount' ? bootstrap.value.mounts.find((mount) => mount.uid === activeMountUid.value) ?? null : null)
const viewMode = computed(() => !isCrossLibrarySearch.value && activeScope.value === 'collections' ? 'collections' : !isCrossLibrarySearch.value && activeMount.value?.viewMode === 'docs' ? 'docs' : 'gallery')
const scopeTitle = computed(() => activeMount.value?.name ?? ({ assets: '资产', all: assetsOnly.value ? '全部 · 精选' : '全部', collections: '收藏夹', untagged: '无标签', mount: '文件夹', triage: '待整理' }[activeScope.value]))
const scopePillLabel = computed(() => scopePinned.value ? scopeTitle.value : '')
const showRediscover = computed(() => activeScope.value === 'all' && viewMode.value === 'gallery' && !hasActiveFilters.value && !pluginStageActive.value)
const showInspector = computed(() => inspectorEnabled.value && selectedIds.value.size === 1 && activeDetail.value !== null && viewMode.value !== 'docs' && !isTriageView.value)
const activeDetailReadOnly = computed(() => itemIsReadOnly(activeDetail.value, bootstrap.value.mounts, bootstrap.value.isReadOnly))
const selectedReadOnly = computed(() => bootstrap.value.isReadOnly || !connected.value || groups.value.some((group) => selectedIds.value.has(group.cover.id) && itemIsReadOnly(group.cover, bootstrap.value.mounts, bootstrap.value.isReadOnly)))
const ctxMenuItem = computed(() => groups.value.find((group) => group.cover.id === ctxMenu.itemId)?.cover ?? null)
const ctxMenuReadOnly = computed(() => itemIsReadOnly(ctxMenuItem.value, bootstrap.value.mounts, bootstrap.value.isReadOnly))
const defaultWritableMountUid = computed(() => {
  if (activeMount.value && isMountWritable(activeMount.value)) return activeMount.value.uid
  return bootstrap.value.mounts.find((mount) => mount.kind === 'system_inbox' && isMountWritable(mount))?.uid ?? bootstrap.value.mounts.find((mount) => isMountWritable(mount) && mount.kind !== 'system_collections')?.uid ?? ''
})
const smartViewSummary = computed(() => [scopePinned.value ? `范围：${scopePillLabel.value}` : '范围：全库', query.value.trim() && `关键词：「${query.value.trim()}」`, kindGroup.value && `类型：${kindGroupLabel(kindGroup.value)}`, selectedExts.value.length && `格式：${selectedExts.value.join(' ')}`, selectedTags.value.length && `标签：${selectedTags.value.map((tag) => `#${tag}`).join(' ')}`].filter(Boolean).join(' · '))
const canSetTier = computed(() => groups.value.some((group) => selectedIds.value.has(group.cover.id) && group.cover.space !== 'collection'))
const sidebarPluginEntries = computed(() => enabledSidebarPages(plugins.value))
const activePluginKey = computed(() => activePluginPage.value ? `${activePluginPage.value.pluginId}/${activePluginPage.value.pageId}` : '')
const activePluginEntry = computed(() => sidebarPluginEntries.value.find((entry) => entry.key === activePluginKey.value) ?? null)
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
/** 插件槽模态抑制：任意弹窗/菜单/视图调节弹层打开时强制收起原生插件 WebView，防止压盖 Vue 弹窗。 */
const pluginSlotSuppressed = computed(() => settingsOpen.value || addMountOpen.value || createNoteOpen.value || saveSmartViewOpen.value || Boolean(deleteConfirm.value) || ctxMenu.open || viewOptionsOpen.value)

function toggleInspector() {
  if (!inspectorEnabled.value && selectedIds.value.size === 1 && primarySelectedId.value) void loadDetail(primarySelectedId.value)
  inspectorEnabled.value = !inspectorEnabled.value
}
function persistViewPreferences(patch: Partial<PreferencesDTO>) {
  window.clearTimeout(viewPrefTimer)
  viewPrefTimer = window.setTimeout(() => {
    void (async () => {
      try { preferences.value = await assetryClient.savePreferences({ ...preferences.value, ...patch }) }
      catch (error) { handleError(error, '保存视图偏好失败') }
    })()
  }, 240)
}
function syncEditingFocus(event?: FocusEvent) {
  const target = event?.target ?? document.activeElement
  isEditingKeyFocus.value = isEditableElement(target)
    || (target instanceof HTMLElement && Boolean(target.closest('[contenteditable]:not([contenteditable="false"])')))
}
function selectScopeDirectional(scope: ScopeType) { stageDirection.value = 'forward'; selectScope(scope) }
function selectMountDirectional(uid: string, path = '') { stageDirection.value = 'forward'; selectMount(uid, path) }
function closePluginStage() { stageDirection.value = 'back'; if (activeMountView.value) void setMountView(''); activePluginPage.value = null }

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
function reportThumbPriority(ids: string[]) { void assetryClient.setThumbPriority({ itemIds: ids }).catch(() => {}) }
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
async function refreshPlugins() { if (!connected.value) return; try { plugins.value = await assetryClient.listPlugins() } catch { /* 保持旧列表，下次变更通知重试 */ } }
function openPluginPage(event: OpenPluginPageEvent) {
  const entry = sidebarPluginEntries.value.find((item) => item.pluginId === event.pluginId && item.pageId === event.pageId)
  activePluginPage.value = { pluginId: event.pluginId, pageId: event.pageId, page: entry?.page || event.page }
}
function openPluginPageFromSidebar(entry: PluginSidebarEntry) { stageDirection.value = 'forward'; openPluginPage({ pluginId: entry.pluginId, pageId: entry.pageId, page: entry.page }) }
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

watch(query, () => scheduleSearch())
watch(kindGroup, () => { invalidateSearch(); void searchNow() })
watch(activePlatform, () => { invalidateSearch(); void searchNow() })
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
async function jumpToItem(uid: string) {
  try {
    const detail = await assetryClient.getItem(uid)
    if (detail.space === 'collection') selectScope('collections')
    else if (detail.mountUid) selectMount(detail.mountUid)
    else selectScope('all')
    query.value = ''; selectedExts.value = []; selectedTags.value = []; kindGroup.value = ''; scopePinned.value = true
    await searchNow(true); selectedIds.value = new Set([detail.id]); primarySelectedId.value = detail.id; activeDetail.value = detail; inspectorEnabled.value = true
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
    if (localViews.length) clearStoredSmartViews()
    markSmartViewsMigrated()
    return
  }
  try {
    const saved = await assetryClient.saveSmartViews(merged)
    smartViews.value = saved
    clearStoredSmartViews()
    markSmartViewsMigrated()
  } catch { showToast('智能视图迁移未完成，已保留本地备份，稍后将自动重试') }
}
async function persistSmartViews(next: SmartViewPreset[]) {
  const previous = smartViews.value
  smartViews.value = next
  if (!connected.value) { saveSmartViews(next); return }
  try { smartViews.value = await assetryClient.saveSmartViews(next) }
  catch (error) { smartViews.value = previous; handleError(error, '保存智能视图失败') }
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
  syncLayoutFromPreferences(next)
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

onMounted(async () => {
  window.addEventListener('hashchange', onHashChange)
  if (isMini.value) return
  applyPreferencesTheme(preferences.value)
  const systemThemeQuery = window.matchMedia('(prefers-color-scheme: dark)')
  systemTheme = systemThemeQuery
  systemThemeQuery.addEventListener('change', onSystemThemeChange)
  window.addEventListener('keydown', globalKeydown)
  window.addEventListener('focusin', syncEditingFocus)
  window.addEventListener('focusout', syncEditingFocus)
  syncEditingFocus()
  subscribeDesktopEvents()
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
onBeforeUnmount(() => {
  disposeDesktopEvents()
  disposeSearchTimers()
  disposeLayoutTimers()
  window.removeEventListener('keydown', globalKeydown)
  window.removeEventListener('focusin', syncEditingFocus)
  window.removeEventListener('focusout', syncEditingFocus)
  window.removeEventListener('hashchange', onHashChange)
  systemTheme?.removeEventListener('change', onSystemThemeChange)
  window.clearInterval(bridgeTimer)
  window.clearTimeout(viewPrefTimer)
})
</script>

<template>
  <MiniPopoverView v-if="isMini" :entry="miniEntry" />
  <div v-else class="app-shell" :data-left-open="sidebarOpen || undefined" :data-right-open="showInspector || undefined" :style="{ '--window-left-track': `${sidebarWidth}px`, '--window-right-track': `${inspectorWidth}px` }">
    <div class="island-panes" @transitionend="onPaneTransitionEnd">
      <aside v-if="sidebarOpen" class="pane-left"><SidebarNav :counts="bootstrap.counts" :mounts="bootstrap.mounts" :tags="bootstrap.tags" :smart-views="smartViews" :active-scope="activeScope" :active-mount-uid="activeMountUid" :active-sub-path="activeSubPath" :active-tags="selectedTags" :tree-by-mount="treeByMount" :loading-tree-mounts="treeLoading" :connected="connected" :preferences="preferences" :library-read-only="bootstrap.isReadOnly" :triage-count="triageCount" :plugin-pages="sidebarPluginEntries" :active-plugin-key="activePluginKey" @select-scope="selectScopeDirectional" @select-mount="selectMountDirectional" @expand-mount="expandMount" @open-add-mount="addMountOpen = true" @toggle-mount-capability="updateCapability" @rescan-mount="rescanMount" @remove-mount="removeMount" @relocate-mount="relocateMount" @apply-smart-view="applySmartView" @delete-smart-view="deleteSmartView" @toggle-global-tag="(tag) => { scopePinned = false; toggleTag(tag) }" @open-settings="openSettings" @open-plugin-page="openPluginPageFromSidebar" @toggle-sidebar="toggleSidebar" /></aside>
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
  --window-header-height: 40px;
  --window-edge-duration: var(--ds-duration-medium);
  --window-edge-easing: var(--ds-easing-decelerate);
  width: 100%; height: 100%; min-width: 0; min-height: 0;
  padding: var(--ds-space-xs) var(--ds-space-sm) var(--ds-space-sm);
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
