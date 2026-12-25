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
import PrimaryRail, { type RailSection } from './components/PrimaryRail.vue'
import RediscoverStrip from './components/RediscoverStrip.vue'
import MiniPopoverView from './components/MiniPopoverView.vue'
import ModalDialogs, { type PendingDeleteConfirm } from './components/ModalDialogs.vue'
import PluginSlotHost from './components/PluginSlotHost.vue'
import SettingsModal from './components/SettingsModal.vue'
import SidebarNav from './components/SidebarNav.vue'
import TopToolbar from './components/TopToolbar.vue'
import { useDesktopEvents } from './composables/useDesktopEvents'
import { useLayoutState } from './composables/useLayoutState'
import { useNavHistory, type NavHistoryEntry } from './composables/useNavHistory'
import { useSearchState } from './composables/useSearchState'
import type { BootstrapDTO, BridgeStatusDTO, CaptureStatusDTO, CopyRefKind, CorruptStateDTO, ItemDetailDTO, MountCapability, OpenAction, OpenPluginPageEvent, PluginInfoDTO, PreferencesDTO, ScopeType, SmartViewPreset, TreeNodeDTO } from './types/ipc'
import { enabledSidebarPages, matchInspectorSections, matchMountViews, type PluginSidebarEntry } from './utils/pluginSlot'
import { copyToClipboard, isEditableElement, isMountWritable, itemIsReadOnly, kindGroupLabel, clearStoredSmartViews, loadSmartViews, markSmartViewsMigrated, saveSmartViews, smartViewsMigrationDone } from './utils/format'
import { applyPreferencesTheme, resolveTheme } from './utils/theme'
const connected = ref(isDesktopConnected()), miniHash = ref(window.location.hash)
const miniEntry = computed(() => miniHash.value.match(/^#\/mini\/([a-z0-9-]+)$/)?.[1] ?? ''), isMini = computed(() => miniEntry.value !== '')
const onHashChange = () => { miniHash.value = window.location.hash }
let systemTheme: MediaQueryList | null = null, mountViewSeq = 0, bridgeTimer = 0, detailSeq = 0, viewPrefTimer = 0
const onSystemThemeChange = () => { if (resolveTheme(preferences.value).mode === 'system') applyPreferencesTheme(preferences.value) }
const bootstrap = ref<BootstrapDTO>(structuredClone(EMPTY_BOOTSTRAP)), preferences = ref<PreferencesDTO>({ ...EMPTY_PREFERENCES })
const bridge = ref<BridgeStatusDTO>({ running: false, port: 0, pairedCount: 0 }), corrupt = ref<CorruptStateDTO>({ isActive: false, errorText: '', latestBackupPath: '', readOnlyMode: false })
const captureConflict = ref<CaptureStatusDTO | null>(null), captureConflictDismissed = ref(false)
const activeRail = ref<RailSection>('library'), homeMode = ref(true), showAllExts = ref(false)
const toolbarRef = ref<InstanceType<typeof TopToolbar> | null>(null)
const galleryRef = ref<InstanceType<typeof GalleryView> | null>(null), docsRef = ref<InstanceType<typeof DocsWorkbench> | null>(null), feedRef = ref<InstanceType<typeof CollectionsFeed> | null>(null)
const treeByMount = reactive<Record<string, TreeNodeDTO[]>>({}), treeLoading = reactive<Record<string, boolean>>({})
const selectedIds = ref<Set<string>>(new Set()), primarySelectedId = ref<string | null>(null), lastAnchorId = ref<string | null>(null)
const inspectorEnabled = ref(true), activeDetail = ref<ItemDetailDTO | null>(null), loadingDetail = ref(false), smartViews = ref<SmartViewPreset[]>(loadSmartViews())
const addMountOpen = ref(false), createNoteOpen = ref(false), noteJournalInitial = ref(false), saveSmartViewOpen = ref(false), settingsOpen = ref(false), settingsSection = ref('general')
const deleteConfirm = ref<PendingDeleteConfirm | null>(null), ctxMenu = reactive({ open: false, itemId: '', x: 0, y: 0 })
const plugins = ref<PluginInfoDTO[]>([]), activePluginPage = ref<OpenPluginPageEvent | null>(null), mountViewKey = ref('')
const mountViewBindings = reactive<Record<string, string>>({}), pluginHeightsByPlugin = reactive<Record<string, number>>({})
const viewOptionsOpen = ref(false), kindMenuOpen = ref(false), inspectorPluginSectionOpen = ref(false), isEditingKeyFocus = ref(false)
const { sidebarOpen, sidebarWidth, inspectorWidth, layoutFrozen, stageDirection, gridView, gridDensity, showCardTitles, toastStack, freezeLayoutForTransition, onPaneTransitionEnd, toggleSidebar, startEdgeDrag, dismissToast, showToast, syncLayoutFromPreferences, disposeLayoutTimers } = useLayoutState({ initialPrefs: preferences.value })
const handleError = (e: unknown, fallback = '操作失败') => showToast(e instanceof Error && e.message ? e.message : fallback)
const activeScrollView = () => viewMode.value === 'gallery' ? galleryRef.value : viewMode.value === 'collections' ? feedRef.value : null
const captureAnchor = () => { const a = activeScrollView()?.getTopAnchor() ?? null; return a ? { anchorUid: a.id, offsetInViewport: -a.deltaY } : null }
const restoreAnchor = (a: { anchorUid: string; offsetInViewport: number } | null) => { if (a) activeScrollView()?.restoreAnchor({ id: a.anchorUid, deltaY: -a.offsetInViewport }) }
const { activeScope, activeMountUid, activeSubPath, activePlatform, assetsOnly, query, semanticEnabled, kindGroup, selectedExts, selectedTags, selectedColors, sortBy, scopePinned, loading, groups, total, revision, nextOffset, loadingMore, availableExts, topTags, isCrossLibrarySearch, hasActiveFilters, invalidateSearch, requestSearch, scheduleSearch, submitHybridSearch, searchNow, refreshSearch, loadMore, toggleColor, toggleAssetsOnly, toggleExt, toggleTag, clearFilters, disposeSearchTimers } = useSearchState({
  search: (req) => assetryClient.search(req), isScrolling: () => refreshScheduler.isScrolling(), captureAnchor, restoreAnchor,
  resetActiveScroll: () => activeScrollView()?.resetScroll(), onSelectionSync: () => syncSelection(), onError: (e, fb) => handleError(e, fb),
})
const currentNavSnapshot = (): NavHistoryEntry => ({
  rail: activeRail.value, scope: activeScope.value, mountUid: activeMountUid.value, subPath: activeSubPath.value,
  platform: activePlatform.value, scopePinned: scopePinned.value, assetsOnly: assetsOnly.value,
  homeMode: homeMode.value,
  settingsOpen: settingsOpen.value, settingsSection: settingsSection.value,
  pluginPage: activePluginPage.value ? { ...activePluginPage.value } : null,
})
const navHistory = useNavHistory(currentNavSnapshot())
let restoringHistory = false
const recordNavHistory = () => { if (!restoringHistory) navHistory.push(currentNavSnapshot()) }
function applyNavSnapshot(entry: NavHistoryEntry) {
  restoringHistory = true
  try {
    activeRail.value = entry.rail
    homeMode.value = Boolean(entry.homeMode)
    settingsOpen.value = entry.settingsOpen
    settingsSection.value = entry.settingsSection
    if (entry.homeMode) sidebarOpen.value = false
    activePluginPage.value = entry.pluginPage ? { ...entry.pluginPage } : null
    activeScope.value = entry.scope
    activeMountUid.value = entry.mountUid
    activeSubPath.value = entry.subPath
    activePlatform.value = entry.platform
    scopePinned.value = entry.scopePinned
    assetsOnly.value = entry.assetsOnly
    void syncMountViewBinding()
    void searchNow()
  } finally { restoringHistory = false }
}
const navBack = () => { const prev = navHistory.back(); if (prev) { stageDirection.value = 'back'; applyNavSnapshot(prev) } }
const navForward = () => { const next = navHistory.forward(); if (next) { stageDirection.value = 'forward'; applyNavSnapshot(next) } }
const handleSidebarToggle = () => {
  if (settingsOpen.value) closeSettings()
  else if (homeMode.value) { homeMode.value = false; sidebarOpen.value = true; recordNavHistory() }
  else toggleSidebar()
}
const closeSettings = () => { if (!settingsOpen.value) return; const prev = navHistory.back(); if (prev && !prev.settingsOpen) { stageDirection.value = 'back'; applyNavSnapshot(prev) } else { settingsOpen.value = false; recordNavHistory() } }
const { refreshScheduler, localWrite, subscribe: subscribeDesktopEvents, dispose: disposeDesktopEvents } = useDesktopEvents({
  source: assetryClient,
  onRefresh: (a) => { invalidateSearch(); if (a.searchOnly) void searchNow(true, 'refresh'); else void Promise.all([refreshBootstrap(), searchNow(true, 'refresh'), refreshBridge(), refreshPlugins()]) },
  onOpenSettings: (sec) => openSettings(sec), onSelectItem: (id) => void jumpToItem(id), onNotice: (msg) => showToast(msg, { durationMs: 4800 }),
  onOpenPluginPage: (e) => openPluginPage(e), onPluginPageClose: (e) => { if (activePluginPage.value?.pluginId === e.pluginId) activePluginPage.value = null },
  onPluginPageResize: (e) => { pluginHeightsByPlugin[e.pluginId] = e.height },
  onLineFilter: (e) => { selectScope('all'); if (e.filter === 'pins') showToast('已置顶条目显示在顶部小窗，文件在「全部」中') },
  onPaceChanged: (e) => { document.documentElement.dataset.motionPaused = e.motionPaused ? 'true' : 'false' },
  onToastAction: (e) => { if (e.action === 'undo') void undoDelete(); dismissToast(e.id) },
})
const activeMount = computed(() => activeScope.value === 'mount' ? bootstrap.value.mounts.find((m) => m.uid === activeMountUid.value) ?? null : null)
const viewMode = computed(() => !isCrossLibrarySearch.value && activeScope.value === 'collections' ? 'collections' : !isCrossLibrarySearch.value && activeMount.value?.viewMode === 'docs' ? 'docs' : 'gallery')
const scopeTitle = computed(() => activeMount.value?.name ?? ({ assets: '资产', all: assetsOnly.value ? '全部 · 精选' : '全部', collections: '收藏夹', untagged: '无标签', mount: '文件夹' }[activeScope.value]))
const scopePillLabel = computed(() => scopePinned.value ? scopeTitle.value : '')
const showRediscover = computed(() => activeScope.value === 'all' && viewMode.value === 'gallery' && !hasActiveFilters.value && !pluginStageActive.value)
const showSecondaryChips = computed(() => Boolean(kindGroup.value || selectedExts.value.length || selectedTags.value.length || selectedColors.value.length || (query.value.trim() && (availableExts.value.length || topTags.value.length))))
const visibleExts = computed(() => showAllExts.value ? availableExts.value : availableExts.value.slice(0, 6))
const showInspector = computed(() => inspectorEnabled.value && selectedIds.value.size === 1 && activeDetail.value !== null && viewMode.value !== 'docs' && !pluginStageActive.value)
const activeDetailReadOnly = computed(() => itemIsReadOnly(activeDetail.value, bootstrap.value.mounts, bootstrap.value.isReadOnly))
const selectedReadOnly = computed(() => bootstrap.value.isReadOnly || !connected.value || groups.value.some((g) => selectedIds.value.has(g.cover.id) && itemIsReadOnly(g.cover, bootstrap.value.mounts, bootstrap.value.isReadOnly)))
const ctxMenuItem = computed(() => groups.value.find((g) => g.cover.id === ctxMenu.itemId)?.cover ?? null)
const ctxMenuReadOnly = computed(() => itemIsReadOnly(ctxMenuItem.value, bootstrap.value.mounts, bootstrap.value.isReadOnly))
const defaultWritableMountUid = computed(() => (activeMount.value && isMountWritable(activeMount.value) ? activeMount.value.uid : bootstrap.value.mounts.find((m) => m.kind === 'system_inbox' && isMountWritable(m))?.uid ?? bootstrap.value.mounts.find((m) => isMountWritable(m) && m.kind !== 'system_collections')?.uid ?? ''))
const smartViewSummary = computed(() => [scopePinned.value ? `范围：${scopePillLabel.value}` : '范围：全库', query.value.trim() && `关键词：「${query.value.trim()}」`, kindGroup.value && `类型：${kindGroupLabel(kindGroup.value)}`, selectedExts.value.length && `格式：${selectedExts.value.join(' ')}`, selectedTags.value.length && `标签：${selectedTags.value.map((t) => `#${t}`).join(' ')}`].filter(Boolean).join(' · '))
const canSetTier = computed(() => groups.value.some((g) => selectedIds.value.has(g.cover.id) && g.cover.space !== 'collection'))
const sidebarPluginEntries = computed(() => enabledSidebarPages(plugins.value))
const activePluginKey = computed(() => activePluginPage.value ? `${activePluginPage.value.pluginId}/${activePluginPage.value.pageId}` : '')
const activePluginEntry = computed(() => sidebarPluginEntries.value.find((e) => e.key === activePluginKey.value) ?? null)
const currentMountViews = computed(() => matchMountViews(plugins.value, activeMount.value, [...new Set(groups.value.map((g) => g.cover.kind))]))
const effectiveMountViewKey = computed(() => currentMountViews.value.some((v) => v.key === mountViewKey.value) ? mountViewKey.value : '')
const activeMountView = computed(() => currentMountViews.value.find((v) => v.key === effectiveMountViewKey.value) ?? null)
const pluginStageActive = computed(() => Boolean(activeMountView.value || activePluginPage.value))
const inspectorPluginSections = computed(() => matchInspectorSections(plugins.value, activeDetail.value))
const inspectorResizeHeights = computed(() => Object.fromEntries(inspectorPluginSections.value.flatMap((s) => pluginHeightsByPlugin[s.pluginId] ? [[s.key, pluginHeightsByPlugin[s.pluginId]]] : [])))
const pluginSlotSuppressed = computed(() => settingsOpen.value || addMountOpen.value || createNoteOpen.value || saveSmartViewOpen.value || Boolean(deleteConfirm.value) || ctxMenu.open || viewOptionsOpen.value || kindMenuOpen.value)
const hasActivePluginSlot = computed(() => !pluginSlotSuppressed.value && (pluginStageActive.value || (showInspector.value && inspectorPluginSectionOpen.value && inspectorPluginSections.value.length > 0)))
let lastOverlayToastSent = false
watch([toastStack, hasActivePluginSlot], ([stack, active]) => {
  if (active && stack.length > 0) {
    lastOverlayToastSent = true
    void assetryClient.setOverlayToasts(stack.map((t) => ({ id: t.id, message: t.message, showUndo: Boolean(t.showUndo) })))
  } else if (lastOverlayToastSent) {
    lastOverlayToastSent = false
    void assetryClient.setOverlayToasts([])
  }
}, { deep: true })
const toggleInspector = () => { if (!inspectorEnabled.value && selectedIds.value.size === 1 && primarySelectedId.value) void loadDetail(primarySelectedId.value); inspectorEnabled.value = !inspectorEnabled.value }
const persistViewPreferences = (patch: Partial<PreferencesDTO>) => { window.clearTimeout(viewPrefTimer); viewPrefTimer = window.setTimeout(() => void assetryClient.savePreferences({ ...preferences.value, ...patch }).then((p) => { preferences.value = p }, (e) => handleError(e, '保存视图偏好失败')), 240) }
const syncEditingFocus = (e?: FocusEvent) => { const t = e?.target ?? document.activeElement; isEditingKeyFocus.value = isEditableElement(t) || (t instanceof HTMLElement && Boolean(t.closest('[contenteditable]:not([contenteditable="false"])'))) }
const selectScopeDirectional = (s: ScopeType) => { stageDirection.value = 'forward'; selectScope(s) }
const selectMountDirectional = (uid: string, path = '') => { stageDirection.value = 'forward'; selectMount(uid, path) }
const closePluginStage = () => { stageDirection.value = 'back'; if (activeMountView.value) void setMountView(''); activePluginPage.value = null }
function syncSelection() {
  const vis = new Set(groups.value.map((g) => g.cover.id)), next = new Set([...selectedIds.value].filter((id) => vis.has(id)))
  selectedIds.value = next; if (primarySelectedId.value && !next.has(primarySelectedId.value)) primarySelectedId.value = null
  if (!primarySelectedId.value && next.size) primarySelectedId.value = [...next][0]
  if (!next.size && viewMode.value === 'docs' && groups.value.length) { primarySelectedId.value = groups.value[0].cover.id; selectedIds.value = new Set([primarySelectedId.value]); lastAnchorId.value = primarySelectedId.value; void loadDetail(primarySelectedId.value) }
  else if (!next.size || next.size > 1) activeDetail.value = null
  else if (primarySelectedId.value && activeDetail.value?.id !== primarySelectedId.value) void loadDetail(primarySelectedId.value)
}
async function refreshCaptureConflict() { if (!connected.value) return; try { const s = await assetryClient.getCaptureStatus(); captureConflict.value = s.conflictKind ? s : null } catch { captureConflict.value = null } }
async function refreshBootstrap() { connected.value = isDesktopConnected(); try { bootstrap.value = await assetryClient.getBootstrap() } catch (e) { handleError(e, '加载工作区状态失败') } }
const reportThumbPriority = (ids: string[]) => { void assetryClient.setThumbPriority({ itemIds: ids }).catch(() => {}) }
async function loadDetail(id: string) {
  if (!id || !isDesktopConnected()) return
  const seq = ++detailSeq; loadingDetail.value = true
  try { const d = await assetryClient.getItem(id); if (seq === detailSeq) activeDetail.value = d } catch (e) { if (seq === detailSeq) handleError(e, '读取条目详情失败') } finally { if (seq === detailSeq) loadingDetail.value = false }
}
async function refreshAll(silent = true) { invalidateSearch(); await Promise.all([refreshBootstrap(), searchNow(silent, 'refresh')]); if (selectedIds.value.size === 1 && primarySelectedId.value) void loadDetail(primarySelectedId.value) }
const refreshBridge = async () => { if (connected.value) try { bridge.value = await assetryClient.getBridgeStatus() } catch {} }
const refreshPlugins = async () => { if (connected.value) try { plugins.value = await assetryClient.listPlugins() } catch {} }
const refreshCorrupt = async () => { if (connected.value) try { corrupt.value = await assetryClient.getCorruptState() } catch (e) { handleError(e, '读取恢复状态失败') } }
const openPluginPage = (e: OpenPluginPageEvent) => { const entry = sidebarPluginEntries.value.find((i) => i.pluginId === e.pluginId && i.pageId === e.pageId); settingsOpen.value = false; activePluginPage.value = { pluginId: e.pluginId, pageId: e.pageId, page: entry?.page || e.page }; recordNavHistory() }
const openPluginPageFromSidebar = (e: PluginSidebarEntry) => { stageDirection.value = 'forward'; openPluginPage({ pluginId: e.pluginId, pageId: e.pageId, page: e.page }) }
async function syncMountViewBinding() {
  const seq = ++mountViewSeq, uid = activeScope.value === 'mount' ? activeMountUid.value : ''
  if (!uid) { mountViewKey.value = ''; return }
  if (mountViewBindings[uid] !== undefined) { mountViewKey.value = mountViewBindings[uid]; return }
  mountViewKey.value = ''; try { const b = await assetryClient.getMountPluginView(uid); if (seq === mountViewSeq && activeMountUid.value === uid) { mountViewBindings[uid] = b; mountViewKey.value = b } } catch {}
}
async function setMountView(viewKey: string) {
  mountViewKey.value = viewKey; activePluginPage.value = null
  const uid = activeScope.value === 'mount' ? activeMountUid.value : ''; if (!uid) return
  mountViewBindings[uid] = viewKey; try { await assetryClient.setMountPluginView({ mountUid: uid, viewKey }) } catch (e) { handleError(e, '切换文件夹插件视图失败') }
}
function selectRailSection(section: RailSection) {
  homeMode.value = false
  settingsOpen.value = false
  activeRail.value = section
  sidebarOpen.value = true
  if (section === 'collections') { stageDirection.value = 'forward'; selectScope('collections') }
  else if (section === 'library' && (activeScope.value === 'collections' || activeScope.value === 'assets')) { stageDirection.value = 'forward'; selectScope('all') }
  else recordNavHistory()
}
function goHomeFromRail() {
  homeMode.value = true
  settingsOpen.value = false
  activePluginPage.value = null
  activeRail.value = 'library'
  sidebarOpen.value = false
  activeScope.value = 'assets'
  activeMountUid.value = ''
  activeSubPath.value = ''
  activePlatform.value = ''
  scopePinned.value = false
  assetsOnly.value = false
  clearSelection()
  stageDirection.value = 'back'
  recordNavHistory()
  void searchNow()
}
function selectPlatformFromSidebar(platform: string) { homeMode.value = false; settingsOpen.value = false; stageDirection.value = 'forward'; activePluginPage.value = null; activeScope.value = 'collections'; activeMountUid.value = ''; activeSubPath.value = ''; activePlatform.value = platform; scopePinned.value = true; assetsOnly.value = false; recordNavHistory(); void searchNow() }
function selectScope(s: ScopeType) { homeMode.value = false; settingsOpen.value = false; activePluginPage.value = null; activeScope.value = s; activeMountUid.value = ''; activeSubPath.value = ''; activePlatform.value = ''; scopePinned.value = !['all', 'assets'].includes(s); assetsOnly.value = false; recordNavHistory(); void syncMountViewBinding(); void searchNow() }
function selectMount(uid: string, path = '') { homeMode.value = false; settingsOpen.value = false; activePluginPage.value = null; activeScope.value = 'mount'; activeMountUid.value = uid; activeSubPath.value = path; activePlatform.value = ''; scopePinned.value = true; recordNavHistory(); void syncMountViewBinding(); void searchNow() }
watch(query, () => scheduleSearch())
watch([kindGroup, activePlatform, sortBy, selectedColors], () => { invalidateSearch(); void searchNow() })
watch([sidebarOpen, inspectorEnabled, showInspector], ([nl, , nr], [pl, , pr]) => { if (nl !== pl || nr !== pr) freezeLayoutForTransition() })
watch(gridView, (n) => { if (connected.value) persistViewPreferences({ gridView: n }) })
watch(gridDensity, (n) => { if (connected.value) persistViewPreferences({ gridDensity: n }) })
watch(showCardTitles, (n) => { if (connected.value) persistViewPreferences({ showCardTitles: n }) })
async function expandMount(uid: string) { if (treeLoading[uid]) return; treeLoading[uid] = true; try { treeByMount[uid] = await assetryClient.listTreeNodes(uid) } catch (e) { handleError(e, '读取子目录失败') } finally { treeLoading[uid] = false } }
function selectItem(id: string, e: MouseEvent | KeyboardEvent) {
  ctxMenu.open = false; const range = e.shiftKey, toggle = e.metaKey || e.ctrlKey
  if (range && lastAnchorId.value) {
    const ids = groups.value.map((g) => g.cover.id), s = ids.indexOf(lastAnchorId.value), end = ids.indexOf(id)
    if (s >= 0 && end >= 0) { const next = toggle ? new Set(selectedIds.value) : new Set<string>(); for (const i of ids.slice(Math.min(s, end), Math.max(s, end) + 1)) next.add(i); selectedIds.value = next; primarySelectedId.value = id; activeDetail.value = null; if (next.size === 1) void loadDetail(id); return }
  }
  if (toggle) {
    const next = new Set(selectedIds.value); if (next.has(id)) next.delete(id); else next.add(id); selectedIds.value = next; lastAnchorId.value = id; primarySelectedId.value = id
    if (next.size === 1) void loadDetail([...next][0]); else activeDetail.value = null; return
  }
  selectedIds.value = new Set([id]); primarySelectedId.value = id; lastAnchorId.value = id; void loadDetail(id)
}
const navigateItem = (id: string) => { if (!id) return; if (!groups.value.some((g) => g.cover.id === id)) { void jumpToItem(id); return }; selectedIds.value = new Set([id]); primarySelectedId.value = id; lastAnchorId.value = id; void loadDetail(id) }
const clearSelection = () => { selectedIds.value = new Set(); primarySelectedId.value = null; lastAnchorId.value = null; activeDetail.value = null }
const openItem = async (p: { itemId: string; action: OpenAction }) => { try { await assetryClient.openItem(p) } catch (e) { handleError(e, '打开条目失败') } }
const copyRef = async (p: { itemId: string; kind: CopyRefKind }) => { try { const r = await assetryClient.copyRef(p); if (!isDesktopConnected() && r.text && !await copyToClipboard(r.text)) throw new Error('剪贴板写入失败'); return true } catch (e) { handleError(e, '复制引用失败'); return false } }
async function runAction<T>(fn: () => Promise<T>, msg: (r: T) => string, fallback: string, refresh = true) {
  try { const r = await localWrite(fn); const text = msg(r); if (text) showToast(text); if (refresh) await refreshAll(); return r } catch (e) { handleError(e, fallback); return undefined }
}
const updateMeta = async (p: { itemId: string; title?: string; note?: string }) => { try { activeDetail.value = await localWrite(() => assetryClient.updateItemMeta(p)); invalidateSearch(); await requestSearch(true, 'refresh'); showToast('已保存修改') } catch (e) { handleError(e, '保存元信息失败') } }
const addTag = (ids: string[], tag: string) => runAction(() => assetryClient.addTag({ itemIds: ids, tag }), () => `已添加标签 #${tag}`, '添加标签失败')
const removeTag = (p: { itemId: string; tag: string }) => runAction(() => assetryClient.removeTag(p), () => `已移除标签 #${p.tag}`, '移除标签失败')
const setTier = (ids: string[], tier: 'asset' | 'source') => runAction(() => assetryClient.setTier({ itemIds: ids, tier }), (r) => r.message || (tier === 'asset' ? '已标为精选资产' : '已标为原始资料'), '切换精选状态失败')
const moveToMount = (ids: string[], targetMountUid: string) => runAction(() => assetryClient.moveToMount({ itemIds: ids, targetMountUid }), (r) => r.message || `已移动 ${r.updated} 项`, '移动失败')
const saveToAsset = (p: { itemId: string; targetMountUid: string }) => bootstrap.value.isReadOnly ? undefined : runAction(() => assetryClient.saveCollectionToAsset(p), (r) => r.message || `已转存 ${r.affected} 项`, '转存失败')
async function deleteItems(ids: string[], confirmed = false) {
  if (!ids.length || selectedReadOnly.value) return
  try {
    const r = await localWrite(() => assetryClient.deleteItems({ itemIds: ids, confirmed })); bootstrap.value.canUndoDelete = r.canUndo
    if (r.outcome === 'needs_confirm') { deleteConfirm.value = { itemIds: ids, pendingTitle: r.pendingTitle, pendingCount: r.pendingCount, message: r.message }; return }
    deleteConfirm.value = null; if (r.outcome === 'failed') { showToast(r.message || '删除未执行'); return }
    showToast(r.message || '已移入废纸篓', { showUndo: r.canUndo, durationMs: 4800 }); await refreshAll()
  } catch (e) { deleteConfirm.value = null; handleError(e, '移入废纸篓失败') }
}
const undoDelete = async () => { try { const r = await localWrite(() => assetryClient.undoDelete()); bootstrap.value.canUndoDelete = r.canUndo; showToast(r.message || '已恢复'); if (r.restored) await refreshAll() } catch (e) { handleError(e, '撤回失败') } }
const openNote = (journal = false) => { noteJournalInitial.value = journal; createNoteOpen.value = true }
async function createNote(p: { mountUid?: string; title: string; body: string; tags: string[]; journalToday: boolean }) {
  try { const c = await localWrite(() => assetryClient.createNote(p)); createNoteOpen.value = false; showToast(p.journalToday ? '已写入今日日记' : `已创建「${c.title || '新笔记'}」`); await refreshAll(); selectedIds.value = new Set([c.id]); primarySelectedId.value = c.id; activeDetail.value = c; await nextTick(); if (c.mountUid) selectMount(c.mountUid) } catch (e) { handleError(e, '创建笔记失败') }
}
async function jumpToItem(uid: string) {
  try {
    const d = await assetryClient.getItem(uid)
    if (d.space === 'collection') selectScope('collections'); else if (d.mountUid) selectMount(d.mountUid); else selectScope('all')
    query.value = ''; selectedExts.value = []; selectedTags.value = []; kindGroup.value = ''; scopePinned.value = true
    await searchNow(true); selectedIds.value = new Set([d.id]); primarySelectedId.value = d.id; activeDetail.value = d; inspectorEnabled.value = true
    for (let i = 0; !groups.value.some((g) => g.cover.id === d.id) && nextOffset.value >= 0 && i < 10; i++) await loadMore()
    await nextTick(); if (viewMode.value === 'gallery') await galleryRef.value?.focusItem(d.id); else if (viewMode.value === 'collections') await feedRef.value?.focusItem(d.id)
  } catch (e) { handleError(e, '跳转条目失败') }
}
const itemUpdated = async (d: ItemDetailDTO) => { activeDetail.value = d; await refreshAll() }
const addMount = async (p: { path: string; name?: string; capability: MountCapability }) => { const m = await runAction(() => assetryClient.addMount({ ...p, displayName: p.name }), (x) => `已挂载「${x.name}」`, '挂载文件夹失败', false); if (m) { addMountOpen.value = false; await refreshBootstrap(); selectMount(m.uid) } }
const createWorkspace = async (p: { name: string; parentDir?: string; capability: MountCapability }) => { const m = await runAction(() => assetryClient.createWorkspaceMount(p), (x) => `已创建「${x.name}」`, '创建工作区失败', false); if (m) { addMountOpen.value = false; await refreshBootstrap(); selectMount(m.uid) } }
const updateCapability = (uid: string, cap: MountCapability) => runAction(() => assetryClient.updateMountCapability(uid, cap), (m) => `「${m.name}」已设为${cap === 'read_only' ? '只读' : '可写'}`, '修改权限失败')
const rescanMount = async (uid: string) => { try { await assetryClient.rescanMount(uid); showToast('已触发目录重扫'); delete treeByMount[uid] } catch (e) { handleError(e, '重扫失败') } }
const removeMount = (uid: string) => runAction(() => assetryClient.removeMount(uid), () => { if (activeMountUid.value === uid) selectScope('all'); return '已移除挂载，磁盘文件未改动' }, '移除挂载失败')
async function relocateMount(uid: string) { try { const path = await assetryClient.pickDirectory('重新指定文件夹位置'); if (path) await runAction(() => assetryClient.relocateMount({ mountUid: uid, newPath: path }), (m) => `已重新连接「${m.name}」`, '重定位失败') } catch (e) { handleError(e, '重定位失败') } }
async function migrateSmartViews(prefs: PreferencesDTO) {
  const byId = new Map<string, SmartViewPreset>(normalizeSmartViews(prefs.smartViews).map((v) => [v.id, v])), local = loadSmartViews()
  let hasUnmigrated = false
  for (const l of local) if (!byId.has(l.id)) { byId.set(l.id, { ...l, exts: l.exts ?? [], tags: l.tags ?? [] }); hasUnmigrated = true }
  const merged = [...byId.values()].sort((a, b) => String(a.createdAt ?? '').localeCompare(String(b.createdAt ?? '')))
  smartViews.value = merged; if (smartViewsMigrationDone()) return
  if (!hasUnmigrated) { if (local.length) clearStoredSmartViews(); markSmartViewsMigrated(); return }
  try { smartViews.value = await assetryClient.saveSmartViews(merged); clearStoredSmartViews(); markSmartViewsMigrated() } catch { showToast('智能视图迁移未完成，已保留本地备份，稍后将自动重试') }
}
async function persistSmartViews(next: SmartViewPreset[]) {
  const prev = smartViews.value; smartViews.value = next; if (!connected.value) { saveSmartViews(next); return }
  try { smartViews.value = await assetryClient.saveSmartViews(next) } catch (e) { smartViews.value = prev; handleError(e, '保存智能视图失败') }
}
async function saveSmartView(name: string) {
  const preset: SmartViewPreset = { id: `sv-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`, name, query: query.value.trim(), scope: activeScope.value, mountUid: activeScope.value === 'mount' ? activeMountUid.value : undefined, platform: activePlatform.value, kindGroup: kindGroup.value, exts: [...selectedExts.value], tags: [...selectedTags.value], scopePinned: scopePinned.value, assetsOnly: assetsOnly.value, relPath: activeScope.value === 'mount' && activeSubPath.value ? activeSubPath.value : undefined, createdAt: new Date().toISOString() }
  saveSmartViewOpen.value = false; await persistSmartViews([preset, ...smartViews.value]); showToast(`已保存「${name}」`)
}
const deleteSmartView = (id: string) => void persistSmartViews(smartViews.value.filter((v) => v.id !== id))
const applySmartView = (p: SmartViewPreset) => { activeScope.value = p.scope; activeMountUid.value = p.mountUid ?? ''; activeSubPath.value = p.relPath ?? ''; activePlatform.value = p.platform ?? ''; query.value = p.query ?? ''; kindGroup.value = p.kindGroup ?? ''; selectedExts.value = [...p.exts]; selectedTags.value = [...p.tags]; scopePinned.value = p.scopePinned; assetsOnly.value = Boolean(p.assetsOnly); void searchNow(); showToast(`已切换至「${p.name}」`) }
const openContextMenu = (p: { itemId: string; x: number; y: number }) => { if (!selectedIds.value.has(p.itemId)) selectItem(p.itemId, new MouseEvent('click')); Object.assign(ctxMenu, { ...p, open: true }) }
const openSettings = (sec = 'general') => { settingsSection.value = sec || 'general'; settingsOpen.value = true; recordNavHistory() }
const preferencesSaved = (next: PreferencesDTO) => { preferences.value = { ...EMPTY_PREFERENCES, ...next }; applyPreferencesTheme(preferences.value); syncLayoutFromPreferences(next) }
const resolvePairing = async (ok: boolean) => { try { await assetryClient.resolvePairing(ok); showToast(ok ? '已允许扩展配对' : '已拒绝本次配对'); await refreshBridge() } catch (e) { handleError(e, '处理配对失败') } }
const recover = async (m: 'backup' | 'readonly') => { try { await (m === 'backup' ? assetryClient.recoverFromBackup() : assetryClient.openCorruptReadOnly()); showToast(m === 'backup' ? '已从最近备份恢复' : '已以只读保护模式打开'); await Promise.all([refreshAll(), refreshCorrupt()]) } catch (e) { handleError(e, '恢复失败'); await refreshCorrupt() } }
const exportCollections = async () => { try { const r = await assetryClient.exportCollectionsMarkdown(); if (!r.canceled) showToast(`已导出 ${r.groupCount} 组收藏到 ${r.outputPath}`) } catch (e) { handleError(e, '导出失败') } }
const hasOpenModal = () => addMountOpen.value || createNoteOpen.value || saveSmartViewOpen.value || Boolean(deleteConfirm.value) || Boolean(document.querySelector('dialog[open]'))
function onMouseHistoryButton(e: MouseEvent) {
  if (e.button === 3) { e.preventDefault(); navBack() }
  else if (e.button === 4) { e.preventDefault(); navForward() }
}
function globalKeydown(e: KeyboardEvent) {
  const mod = e.metaKey || e.ctrlKey, k = e.key.toLowerCase()
  if (mod && e.key === ',') { e.preventDefault(); openSettings(); return }
  if (mod && e.key === '[') { e.preventDefault(); navBack(); return }
  if (mod && e.key === ']') { e.preventDefault(); navForward(); return }
  if (mod && k === 'f') { e.preventDefault(); if (!settingsOpen.value) toolbarRef.value?.focusSearch(); return }
  if (e.key === 'Escape') { if (ctxMenu.open) ctxMenu.open = false; else if (settingsOpen.value && !document.querySelector('dialog[open]') && !isEditingKeyFocus.value) closeSettings(); else if (!hasOpenModal() && isEditingKeyFocus.value) (document.activeElement as HTMLElement)?.blur(); else if (!hasOpenModal() && !settingsOpen.value) clearSelection(); return }
  if (hasOpenModal() || settingsOpen.value || isEditingKeyFocus.value || e.isComposing || e.keyCode === 229) return
  if (mod && !e.shiftKey && k === 'z' && bootstrap.value.canUndoDelete) { e.preventDefault(); void undoDelete(); return }
  if (mod && k === 'a') { e.preventDefault(); selectedIds.value = new Set(groups.value.map((g) => g.cover.id)); primarySelectedId.value = groups.value[0]?.cover.id ?? null; activeDetail.value = null; return }
  if (mod && e.key === 'Backspace' && selectedIds.value.size) { e.preventDefault(); void deleteItems([...selectedIds.value]); return }
  if (!mod && !e.altKey && k === 'i') { e.preventDefault(); inspectorEnabled.value = !inspectorEnabled.value; return }
  if (!mod && !e.altKey && (e.key === 'Enter' || e.key === ' ') && primarySelectedId.value) { e.preventDefault(); void openItem({ itemId: primarySelectedId.value, action: e.key === 'Enter' ? 'default' : 'quicklook' }) }
}
onMounted(async () => {
  window.addEventListener('hashchange', onHashChange); if (isMini.value) return
  applyPreferencesTheme(preferences.value); systemTheme = window.matchMedia('(prefers-color-scheme: dark)'); systemTheme.addEventListener('change', onSystemThemeChange)
  window.addEventListener('keydown', globalKeydown); window.addEventListener('mouseup', onMouseHistoryButton); window.addEventListener('focusin', syncEditingFocus); window.addEventListener('focusout', syncEditingFocus); syncEditingFocus(); subscribeDesktopEvents()
  await Promise.all([refreshAll(false), refreshBridge(), refreshCorrupt(), refreshPlugins()])
  if (bootstrap.value.bannerToast) showToast(bootstrap.value.bannerToast, { durationMs: 5200 })
  if (connected.value) {
    try { preferencesSaved(await assetryClient.getPreferences()); await migrateSmartViews(preferences.value) } catch (e) { handleError(e, '读取外观偏好失败') }
    void refreshCaptureConflict(); bridgeTimer = window.setInterval(() => void refreshBridge(), 3000)
  }
})
onBeforeUnmount(() => { disposeDesktopEvents(); disposeSearchTimers(); disposeLayoutTimers(); window.removeEventListener('keydown', globalKeydown); window.removeEventListener('mouseup', onMouseHistoryButton); window.removeEventListener('focusin', syncEditingFocus); window.removeEventListener('focusout', syncEditingFocus); window.removeEventListener('hashchange', onHashChange); systemTheme?.removeEventListener('change', onSystemThemeChange); window.clearInterval(bridgeTimer); window.clearTimeout(viewPrefTimer) })
</script>
<template>
  <MiniPopoverView v-if="isMini" :entry="miniEntry" />
  <div v-else class="app-shell" :data-left-open="sidebarOpen || undefined" :data-right-open="showInspector || undefined" :style="{ '--window-left-track': `${sidebarWidth}px`, '--window-right-track': `${inspectorWidth}px` }">
    <TopToolbar ref="toolbarRef" :scope-title="scopeTitle" :total="total" :scope="activeScope" :assets-only="activeScope === 'assets' || assetsOnly" :query="query" :kind-group="kindGroup" :scope-pinned="scopePinned" :scope-pill-label="scopePillLabel" :active-sub-path="activeSubPath" :active-mount="activeMount" :selected-exts="selectedExts" :selected-tags="selectedTags" :inspector-open="showInspector" :loading="loading" :read-only="bootstrap.isReadOnly || !connected" :mount-views="currentMountViews" :active-mount-view-key="effectiveMountViewKey" :sidebar-open="sidebarOpen" :grid-view="gridView" :grid-density="gridDensity" :show-card-titles="showCardTitles" :sort-by="sortBy" :selected-colors="selectedColors" :semantic-enabled="semanticEnabled" :can-nav-back="navHistory.canBack.value" :can-nav-forward="navHistory.canForward.value" :settings-open="settingsOpen" @update:query="query = $event" @update:kind-group="kindGroup = $event" @update:semantic-enabled="semanticEnabled = $event" @search-submit="submitHybridSearch" @toggle-assets-only="toggleAssetsOnly" @clear-scope-pin="scopePinned = false; activeSubPath = ''; searchNow()" @clear-sub-path="activeSubPath = ''; searchNow()" @open-save-smart-view="saveSmartViewOpen = true" @open-create-note="openNote()" @refresh="refreshAll(false)" @toggle-inspector="toggleInspector" @set-mount-view="setMountView" @toggle-sidebar="handleSidebarToggle" @nav-back="navBack" @nav-forward="navForward" @update:grid-view="gridView = $event" @update:grid-density="gridDensity = $event" @update:show-card-titles="showCardTitles = $event" @update:sort-by="sortBy = $event" @toggle-color="toggleColor" @view-options-open="viewOptionsOpen = $event" @kind-menu-open="kindMenuOpen = $event" />
    <PrimaryRail class="shell-rail" :active-section="activeRail" :home-active="homeMode && !isCrossLibrarySearch" :settings-open="settingsOpen" :has-plugins="sidebarPluginEntries.length > 0" :loading="loading" :has-notice-dot="!connected || Boolean(bridge.pendingPair) || Boolean(captureConflict && !captureConflictDismissed)" @select-section="selectRailSection" @go-home="goHomeFromRail" @refresh="refreshAll(false)" @open-settings="openSettings()" />
    <div class="island-panes" :class="{ 'is-settings': settingsOpen, 'is-home': homeMode && !settingsOpen && !isCrossLibrarySearch }" @transitionend="onPaneTransitionEnd">
      <SettingsModal v-if="settingsOpen" :open="settingsOpen" :initial-section="settingsSection" :mounts="bootstrap.mounts" :hub-data-dir="bootstrap.hubDataDir" :library-read-only="bootstrap.isReadOnly" :groups="groups" @close="closeSettings" @toast="showToast($event)" @changed="refreshAll()" @preferences-saved="preferencesSaved" />
      <AssetTreeStage v-else-if="homeMode && !isCrossLibrarySearch" class="home-tree-stage" :mounts="bootstrap.mounts" :asset-count="bootstrap.counts.assets" @select-mount="selectMount" @show-all="selectScopeDirectional('all')" />
      <template v-else>
      <aside v-if="sidebarOpen" class="pane-left"><SidebarNav :active-section="activeRail" :counts="bootstrap.counts" :mounts="bootstrap.mounts" :tags="bootstrap.tags" :smart-views="smartViews" :active-scope="activeScope" :active-mount-uid="activeMountUid" :active-sub-path="activeSubPath" :active-platform="activePlatform" :active-tags="selectedTags" :tree-by-mount="treeByMount" :loading-tree-mounts="treeLoading" :connected="connected" :library-read-only="bootstrap.isReadOnly" :plugin-pages="sidebarPluginEntries" :active-plugin-key="activePluginKey" @select-scope="selectScopeDirectional" @select-platform="selectPlatformFromSidebar" @select-mount="selectMountDirectional" @expand-mount="expandMount" @open-add-mount="addMountOpen = true" @open-save-smart-view="saveSmartViewOpen = true" @open-create-note="openNote()" @toggle-mount-capability="updateCapability" @rescan-mount="rescanMount" @remove-mount="removeMount" @relocate-mount="relocateMount" @apply-smart-view="applySmartView" @delete-smart-view="deleteSmartView" @toggle-global-tag="(tag) => { scopePinned = false; toggleTag(tag) }" @clear-tags="selectedTags = []; searchNow()" @open-settings="openSettings()" @open-plugin-page="openPluginPageFromSidebar" /></aside>
      <div v-if="sidebarOpen" class="edge-handle" data-edge="left" role="separator" aria-label="拖动调整侧栏宽度" aria-orientation="vertical" tabindex="0" @pointerdown="startEdgeDrag('left', $event)" @keydown.arrow-left="sidebarWidth = Math.max(180, sidebarWidth - 8)" @keydown.arrow-right="sidebarWidth = Math.min(360, sidebarWidth + 8)" />
    <main class="main-stage"><div v-if="!connected" class="status-banner is-warning"><IconSvg name="alert" /><span>未连接桌面端</span></div>
      <div v-if="captureConflict && !captureConflictDismissed" class="status-banner" role="alert"><IconSvg name="alert" /><span>{{ captureConflict.conflictMessage || '截屏接管遇到冲突，请到设置中处理' }}</span><button type="button" class="btn btn-primary" @click="openSettings('notch')">去处理</button><button type="button" class="btn btn-subtle" @click="captureConflictDismissed = true">关闭</button></div>
      <section v-if="corrupt.isActive" class="recovery-card" aria-labelledby="recovery-title"><div><IconSvg name="alert" /><span><h1 id="recovery-title">索引数据库需要恢复</h1><p v-if="corrupt.errorText">{{ corrupt.errorText }}</p><code v-if="corrupt.latestBackupPath">{{ corrupt.latestBackupPath }}</code></span></div><div><button type="button" class="btn btn-primary" :disabled="!corrupt.latestBackupPath" @click="recover('backup')">从最近备份恢复</button><button type="button" class="btn btn-subtle" @click="recover('readonly')">只读保护打开</button><button type="button" class="btn btn-subtle" @click="openSettings()">改选迁移目录</button></div></section>
      <div v-if="bridge.pendingPair" class="status-banner pairing-banner" role="alert"><IconSvg name="link" /><span><strong>{{ bridge.pendingPair.extensionName || '浏览器扩展' }}</strong> 请求连接 assetry<small>{{ bridge.pendingPair.origin || bridge.pendingPair.extensionId }}</small></span><button type="button" class="btn btn-primary" @click="resolvePairing(true)">允许配对</button><button type="button" class="btn btn-subtle" @click="resolvePairing(false)">拒绝</button></div>
      <div v-if="showSecondaryChips && !pluginStageActive" class="secondary-bar"><div class="chip-group"><template v-if="availableExts.length"><span class="chip-label">格式</span><button v-for="item in visibleExts" :key="item.ext" type="button" :class="{ 'is-active': selectedExts.includes(item.ext) }" @click="toggleExt(item.ext)">{{ item.label || item.ext }}<span>{{ item.count }}</span></button><button v-if="availableExts.length > 6" type="button" @click="showAllExts = !showAllExts">{{ showAllExts ? '收起' : `更多 +${availableExts.length - 6}` }}</button></template><template v-if="topTags.length"><span class="chip-label">标签</span><button v-for="item in topTags.slice(0, 8)" :key="item.tag" type="button" :class="{ 'is-active': selectedTags.includes(item.tag) }" @click="toggleTag(item.tag)">#{{ item.tag }}<span>{{ item.count }}</span></button></template><template v-if="selectedColors.length"><span class="chip-label">主色</span><button v-for="c in selectedColors" :key="c" type="button" class="color-chip is-active" @click="toggleColor(c)"><i :style="{ backgroundColor: c }" />{{ c }}<IconSvg name="close" /></button></template></div><button v-if="hasActiveFilters" type="button" class="clear-all" @click="clearFilters">清空筛选</button></div>
      <Transition name="batch-bar"><BatchBar v-if="selectedIds.size > 1 && !pluginStageActive" :selected-count="selectedIds.size" :mounts="bootstrap.mounts" :can-undo-delete="bootstrap.canUndoDelete" :read-only="selectedReadOnly" :can-set-tier="canSetTier" @batch-add-tag="addTag([...selectedIds], $event)" @batch-set-tier="setTier([...selectedIds], $event)" @batch-move="moveToMount([...selectedIds], $event)" @batch-delete="deleteItems([...selectedIds])" @undo-delete="undoDelete" @clear-selection="clearSelection" /></Transition>
      <div class="main-stage-body" :data-direction="stageDirection">
      <section v-if="pluginStageActive" class="plugin-page-stage"><div class="plugin-page-head"><strong>{{ activeMountView?.title ?? activePluginEntry?.title ?? activePluginPage?.pageId }}</strong><span>{{ activeMountView?.pluginName ?? activePluginEntry?.pluginName ?? activePluginPage?.pluginId }}</span><button type="button" class="btn btn-subtle" @click="closePluginStage">返回默认视图</button></div><PluginSlotHost v-if="activeMountView" :plugin-id="activeMountView.pluginId" :page-id="activeMountView.viewId" :page="activeMountView.page" :mount-uid="activeMountUid" :suppressed="pluginSlotSuppressed" flush class="plugin-page-host" /><PluginSlotHost v-else-if="activePluginPage" :plugin-id="activePluginPage.pluginId" :page-id="activePluginPage.pageId" :page="activePluginPage.page" :suppressed="pluginSlotSuppressed" flush class="plugin-page-host" /></section>
      <AssetTreeStage v-else-if="activeScope === 'assets' && viewMode === 'gallery' && !isCrossLibrarySearch" :mounts="bootstrap.mounts" :asset-count="bootstrap.counts.assets" @select-mount="selectMount" @show-all="selectScopeDirectional('all')" />
      <DocsWorkbench v-else-if="viewMode === 'docs'" ref="docsRef" :groups="groups" :selected-ids="selectedIds" :primary-selected-id="primarySelectedId" :active-detail="activeDetail" :active-mount="activeMount" :loading="loading" :library-read-only="bootstrap.isReadOnly" :mounts="bootstrap.mounts" @select-item="selectItem" @open-item="openItem({ itemId: $event, action: 'default' })" @context-menu="openContextMenu" @create-journal-today="openNote(true)" @open-create-note="openNote()" @toast="showToast($event)" @saved="refreshSearch" @navigate-item="navigateItem" @item-updated="itemUpdated" @derived-created="jumpToItem($event.uid)" />
      <CollectionsFeed v-else-if="viewMode === 'collections'" ref="feedRef" :groups="groups" :selected-ids="selectedIds" :primary-selected-id="primarySelectedId" :active-platform="activePlatform" :loading="loading" :loading-more="loadingMore" :mounts="bootstrap.mounts" :library-read-only="bootstrap.isReadOnly" :layout-frozen="layoutFrozen" @update:platform="activePlatform = $event" @select-item="selectItem" @open-item="openItem({ itemId: $event, action: 'default' })" @context-menu="openContextMenu" @create-note="openNote()" @export-markdown="exportCollections" @save-to-asset="saveToAsset" @navigate-item="navigateItem" @near-bottom="loadMore" />
      <div v-else class="gallery-stage"><RediscoverStrip :visible="showRediscover" :refresh-key="revision" @select="jumpToItem($event)" @toast="showToast($event)" /><GalleryView ref="galleryRef" :groups="groups" :selected-ids="selectedIds" :primary-selected-id="primarySelectedId" :loading="loading" :loading-more="loadingMore" :connected="connected" :has-active-filters="hasActiveFilters" :is-assets-home="activeScope === 'assets'" :total-library-count="bootstrap.counts.all" :grid-view="gridView" :grid-density="gridDensity" :show-card-titles="showCardTitles" :layout-frozen="layoutFrozen" @select-item="selectItem" @open-item="openItem({ itemId: $event, action: 'default' })" @context-menu="openContextMenu" @clear-filters="clearFilters" @view-all="selectScope('all')" @open-create-note="openNote()" @navigate-item="navigateItem" @near-bottom="loadMore" @thumb-priority="reportThumbPriority" @scroll-activity="refreshScheduler.markScroll()" /></div>
      </div>
      <div v-if="showInspector" class="edge-handle" data-edge="right" role="separator" aria-label="拖动调整检查器宽度" aria-orientation="vertical" tabindex="0" @pointerdown="startEdgeDrag('right', $event)" @keydown.arrow-left="inspectorWidth = Math.min(560, inspectorWidth + 8)" @keydown.arrow-right="inspectorWidth = Math.max(180, inspectorWidth - 8)" />
    </main>
    <InspectorPanel v-if="showInspector && activeDetail" :item="activeDetail" :tags="activeDetail.tags" :is-read-only="activeDetailReadOnly" :loading="loadingDetail" :mounts="bootstrap.mounts" :library-read-only="bootstrap.isReadOnly" :plugin-sections="inspectorPluginSections" :suppressed="pluginSlotSuppressed" :plugin-resize-heights="inspectorResizeHeights" class="pane-right" @close="inspectorEnabled = false" @update-meta="updateMeta" @toggle-tier="setTier([$event.itemId], $event.tier)" @add-tag="addTag([$event.itemId], $event.tag)" @remove-tag="removeTag" @open-item="openItem" @copy-ref="copyRef" @delete-item="deleteItems([$event])" @jump-to-item="jumpToItem" @item-updated="itemUpdated" @toast="showToast($event)" @save-to-asset="saveToAsset" @plugin-section-open="inspectorPluginSectionOpen = $event" />
      </template>
    </div>
    <ContextMenu :open="ctxMenu.open" :x="ctxMenu.x" :y="ctxMenu.y" :item="ctxMenuItem" :mounts="bootstrap.mounts" :read-only="ctxMenuReadOnly" :library-read-only="bootstrap.isReadOnly" @close="ctxMenu.open = false" @open-item="openItem" @copy-ref="copyRef" @toggle-tier="setTier([$event.itemId], $event.tier)" @move-to-mount="moveToMount([$event.itemId], $event.targetMountUid)" @delete-item="deleteItems([$event])" @save-to-asset="saveToAsset" />
    <ModalDialogs :add-mount-open="addMountOpen" :create-note-open="createNoteOpen" :save-smart-view-open="saveSmartViewOpen" :delete-confirm="deleteConfirm" :mounts="bootstrap.mounts" :default-mount-uid="defaultWritableMountUid" :smart-view-summary="smartViewSummary" :library-read-only="bootstrap.isReadOnly" :initial-journal="noteJournalInitial" @close-add-mount="addMountOpen = false" @submit-create-workspace="createWorkspace" @submit-add-mount="addMount" @close-create-note="createNoteOpen = false" @submit-create-note="createNote" @close-save-smart-view="saveSmartViewOpen = false" @submit-save-smart-view="saveSmartView" @close-delete-confirm="deleteConfirm = null" @confirm-delete="deleteItems($event, true)" @toast="showToast($event)" />
    <div v-if="!hasActivePluginSlot" class="toast-stack" aria-live="polite"><TransitionGroup name="toast"><div v-for="entry in toastStack" :key="entry.id" class="toast-bar" role="status"><span>{{ entry.message }}</span><button v-if="entry.showUndo && bootstrap.canUndoDelete" type="button" @click="undoDelete(); dismissToast(entry.id)">撤回 ⌘Z</button><button type="button" aria-label="关闭提示" @click="dismissToast(entry.id)"><IconSvg name="close" /></button></div></TransitionGroup></div>
  </div>
</template>
<style scoped>
.app-shell { --window-bar-height: 51px; --window-header-height: 40px; --window-rail-width: 44px; --window-edge-duration: var(--ds-duration-medium); --window-edge-easing: var(--ds-easing-decelerate); width: 100%; height: 100%; min-width: 0; min-height: 0; padding: 0 12px 12px 0; display: grid; grid-template-rows: auto minmax(0, 1fr); grid-template-columns: var(--window-rail-width) minmax(0, 1fr); background: var(--ds-background-secondary); overflow: hidden; }
.shell-rail { grid-row: 2; grid-column: 1; min-width: 0; min-height: 0; }
.island-panes { --window-left-width: 0px; --window-right-width: 0px; grid-row: 2; grid-column: 2; display: grid; grid-template-columns: var(--window-left-width) minmax(0, 1fr) var(--window-right-width); width: 100%; height: 100%; min-width: 0; min-height: 0; background: var(--ds-background-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: 14px; overflow: hidden; position: relative; transition: --window-left-width var(--window-edge-duration) var(--window-edge-easing), --window-right-width var(--window-edge-duration) var(--window-edge-easing); }
.island-panes.is-settings, .island-panes.is-home { grid-template-columns: minmax(0, 1fr); }
.home-tree-stage { grid-column: 1 / -1; min-width: 0; min-height: 0; }
.secondary-bar { display: flex; gap: 12px; padding: var(--ds-space-sm) var(--ds-space-lg); background: var(--ds-background-primary); border-bottom: var(--ds-border-width) solid var(--ds-border-subtle); flex-shrink: 0; }
.chip-group { display: flex; gap: 4px; flex-wrap: wrap; flex: 1; min-width: 0; align-items: center; }
.chip-group button { display: flex; align-items: center; gap: 4px; padding: 4px 8px; border-radius: var(--ds-radius-full); border: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-background-elevated); color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), border-color var(--ds-duration-fast) var(--ds-easing-standard), color var(--ds-duration-fast) var(--ds-easing-standard); }
.chip-group button:hover:not(.is-active):not(:disabled) { background: var(--ds-surface-primary); color: var(--ds-foreground-primary); } .chip-group button.is-active { color: var(--ds-accent); border-color: var(--ds-accent); background: var(--ds-accent-tint); }
.chip-group button span { font-size: var(--ds-text-micro); font-variant-numeric: tabular-nums; } .chip-label { font-size: var(--ds-text-micro); color: var(--ds-foreground-tertiary); margin-right: 4px; }
.color-chip i { width: 12px; height: 12px; border-radius: var(--ds-radius-full); } .clear-all { color: var(--ds-accent); font-size: var(--ds-text-mini); white-space: nowrap; }
.app-shell[data-left-open] .island-panes { --window-left-width: var(--window-left-track); } .app-shell[data-right-open] .island-panes { --window-right-width: var(--window-right-track); }
.pane-left { grid-column: 1; min-width: 0; min-height: 0; overflow: hidden; border-right: var(--ds-border-width) solid var(--ds-border-subtle); }
.pane-right { grid-column: 3; min-width: 0; min-height: 0; overflow: hidden auto; border-left: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-background-primary); }
.main-stage { grid-column: 2; min-width: 0; min-height: 0; display: flex; flex-direction: column; background: var(--ds-background-primary); position: relative; }
.main-stage-body { flex: 1; min-height: 0; display: flex; flex-direction: column; position: relative; } .gallery-stage { flex: 1; min-height: 0; display: flex; flex-direction: column; }
.main-stage-body[data-direction='forward'] > * { animation: ds-enter-forward var(--ds-duration-medium) var(--ds-easing-snap); }
.main-stage-body[data-direction='back'] > * { animation: ds-enter-back var(--ds-duration-medium) var(--ds-easing-snap); }
@media (prefers-reduced-motion: reduce) { .island-panes { transition: none; } .main-stage-body[data-direction] > * { animation: none; } .edge-handle::after { transition: opacity var(--ds-duration-fast); scale: 1 1; } .batch-bar-enter-active, .batch-bar-leave-active { transition: opacity var(--ds-duration-fast); } .batch-bar-enter-from, .batch-bar-leave-to, .toast-enter-from { transform: none; } .toast-enter-active { transition: opacity var(--ds-duration-snap); } }
html[data-motion-paused='true'] .island-panes { transition: none; } html[data-motion-paused='true'] .main-stage-body[data-direction] > * { animation: none; }
.edge-handle { --handle-hit: 8px; --pill-height: 32px; position: absolute; top: var(--window-header-height); bottom: 0; width: var(--handle-hit); z-index: 30; touch-action: none; cursor: col-resize; -webkit-app-region: no-drag; }
.edge-handle[data-edge='left'] { left: calc(var(--window-left-width) - var(--handle-hit) / 2); } .edge-handle[data-edge='right'] { right: -4px; }
.edge-handle::after { content: ''; position: absolute; left: 50%; top: clamp(calc(var(--pill-height) / 2 + 8px), var(--window-handle-y, 50%), calc(100% - var(--pill-height) / 2 - 8px)); translate: -50% -50%; width: 4px; height: var(--pill-height); background: var(--ds-surface-tertiary); border-radius: var(--ds-radius-full); opacity: 0; scale: 1 .6; transition: opacity var(--ds-duration-fast) var(--ds-easing-standard), scale var(--ds-duration-fast) var(--ds-easing-standard), background var(--ds-duration-fast) var(--ds-easing-standard); pointer-events: none; }
.edge-handle:hover::after, .edge-handle:focus-visible::after, .edge-handle:active::after { opacity: 1; scale: 1 1; background: var(--ds-accent); }
.status-banner { display: flex; align-items: center; gap: 8px; padding: 8px 16px; background: var(--ds-gold-tint); border-bottom: var(--ds-border-width) solid var(--ds-gold-border); color: var(--ds-foreground-primary); font-size: var(--ds-text-mini); flex-shrink: 0; }
.status-banner > :deep(.icon-svg) { color: var(--ds-gold); flex-shrink: 0; } .status-banner > span:not(.icon-svg) { flex: 1; min-width: 0; }
.status-banner small { display: block; font-size: var(--ds-text-micro); opacity: .8; margin-top: 4px; }
.pairing-banner { background: var(--ds-accent-tint); border-color: var(--ds-accent-border); color: var(--ds-foreground-primary); }
.pairing-banner > :deep(.icon-svg) { color: var(--ds-accent); } .pairing-banner .btn { font-size: var(--ds-text-mini); }
.recovery-card { margin: 16px 16px 0; padding: 24px; background: var(--ds-gold-tint); border: var(--ds-border-width) solid var(--ds-gold-border); border-radius: var(--ds-radius-xl); display: flex; flex-direction: column; gap: 16px; }
.recovery-card > div { display: flex; align-items: center; gap: 12px; } .recovery-card > div > :deep(.icon-svg) { color: var(--ds-gold); }
.recovery-card h1 { margin: 0; font-size: var(--ds-text-heading); font-weight: var(--ds-weight-bold); color: var(--ds-foreground-primary); }
.recovery-card p { margin: 4px 0; font-size: var(--ds-text-body); color: var(--ds-foreground-secondary); } .recovery-card code { display: block; font-size: var(--ds-text-mini); color: var(--ds-foreground-secondary); overflow-wrap: break-word; }
.recovery-card > div:last-child { flex-wrap: wrap; gap: 8px; } .recovery-card .btn { font-size: var(--ds-text-small); }
.toast-stack { position: fixed; right: 24px; bottom: 24px; z-index: 200; display: flex; flex-direction: column; align-items: flex-end; gap: 8px; max-width: calc(100vw - 48px); }
.toast-bar { display: flex; align-items: center; gap: 12px; padding: 8px 12px 8px 16px; border-radius: var(--ds-radius-full); border: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-background-inverse); color: var(--ds-foreground-inverse); font-size: var(--ds-text-small); font-variant-numeric: tabular-nums; box-shadow: var(--ds-shadow-menu); max-width: 100%; }
.toast-bar > span { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.toast-bar button { color: var(--ds-foreground-inverse); background: color-mix(in srgb, var(--ds-foreground-inverse) 12%, transparent); border-radius: var(--ds-radius-full); padding: var(--ds-space-xs) var(--ds-space-sm); white-space: nowrap; transition: background-color var(--ds-duration-fast) var(--ds-easing-standard); }
.toast-bar button:hover { background: color-mix(in srgb, var(--ds-foreground-inverse) 22%, transparent); }
.batch-bar-enter-active { transition: opacity var(--ds-duration-modal-in) var(--ds-easing-modal-in), transform var(--ds-duration-modal-in) var(--ds-easing-modal-in); }
.batch-bar-leave-active { transition: opacity var(--ds-duration-modal-out) var(--ds-easing-modal-out), transform var(--ds-duration-modal-out) var(--ds-easing-modal-out); }
.batch-bar-enter-from, .batch-bar-leave-to { opacity: 0; transform: translateY(-6px); }
.toast-enter-active { transition: transform var(--ds-duration-modal-in) var(--ds-easing-spring-ui), opacity var(--ds-duration-modal-in) var(--ds-easing-modal-in); }
.toast-leave-active { transition: opacity var(--ds-duration-modal-out) var(--ds-easing-modal-out), transform var(--ds-duration-modal-out) var(--ds-easing-modal-out); }
.toast-enter-from { opacity: 0; transform: translateY(8px) scale(.96); } .toast-leave-to { opacity: 0; transform: translateY(4px) scale(.97); }
html[data-motion-paused='true'] .batch-bar-enter-active, html[data-motion-paused='true'] .batch-bar-leave-active { transition: opacity var(--ds-duration-fast); }
html[data-motion-paused='true'] .batch-bar-enter-from, html[data-motion-paused='true'] .batch-bar-leave-to, html[data-motion-paused='true'] .toast-enter-from { transform: none; }
html[data-motion-paused='true'] .toast-enter-active { transition: opacity var(--ds-duration-snap); }
.plugin-page-stage { flex: 1; min-height: 0; display: flex; flex-direction: column; overflow: hidden; }
.plugin-page-head { display: flex; align-items: center; gap: 10px; flex-shrink: 0; padding: 8px 16px; border-bottom: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-background-primary); }
.plugin-page-head strong { font-size: var(--ds-text-heading); font-weight: var(--ds-weight-bold); color: var(--ds-foreground-primary); }
.plugin-page-head span { color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); } .plugin-page-head .btn { margin-left: auto; font-size: var(--ds-text-mini); }
.plugin-page-host { flex: 1; min-height: 0; }
@media (max-width: 900px) { .recovery-card { margin: 8px; } }
</style>
