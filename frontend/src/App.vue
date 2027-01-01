<script setup lang="ts">
import { computed, defineAsyncComponent, nextTick, onBeforeUnmount, onMounted, provide, reactive, ref, shallowRef, watch } from 'vue'
import { assetryClient, EMPTY_BOOTSTRAP, EMPTY_PREFERENCES, isDesktopConnected } from './api/client'
import AssetTreeHome from './components/AssetTreeHome.vue'
import WorkDialog from './components/WorkDialog.vue'
import BatchBar from './components/BatchBar.vue'
import CollectionsFeed from './components/CollectionsFeed.vue'
import ContextMenu from './components/ContextMenu.vue'
import DedupView from './components/DedupView.vue'
import DocumentPreview from './components/DocumentPreview.vue'
import { extension, previewFamily } from './utils/preview'
import DocsWorkbench from './components/DocsWorkbench.vue'
import GalleryView from './components/GalleryView.vue'
import IconSvg from './components/IconSvg.vue'
import IconTooltipHost from './components/IconTooltipHost.vue'
import { useNativeDialog } from './utils/dialog'
import type { TextFileDTO } from './types/ipc'
import InspectorPanel from './components/InspectorPanel.vue'
import PrimaryRail, { type RailSection } from './components/PrimaryRail.vue'
import RediscoverStrip from './components/RediscoverStrip.vue'
import MiniPopoverView from './components/MiniPopoverView.vue'
import ModalDialogs, { type PendingDeleteConfirm } from './components/ModalDialogs.vue'
import MountDialogs from './components/MountDialogs.vue'
import { INTERNAL_DROP_LIBRARY_EVENT, INTERNAL_DROP_MOUNT_EVENT, type InternalDropLibraryDetail, type InternalDropMountDetail } from './composables/useItemDragOut'
import PlatformManagerModal from './components/PlatformManagerModal.vue'
import ScreenshotCleanupModal from './components/ScreenshotCleanupModal.vue'
import TagAndRuleDialogs from './components/TagAndRuleDialogs.vue'
import PluginSlotHost from './components/PluginSlotHost.vue'
import SettingsModal from './components/SettingsModal.vue'
import SidebarNav from './components/SidebarNav.vue'
import TopToolbar from './components/TopToolbar.vue'
import { useDesktopEvents } from './composables/useDesktopEvents'
import { useLayoutState } from './composables/useLayoutState'
import { useNavHistory, type NavHistoryEntry } from './composables/useNavHistory'
import type { TagMode, SmartView } from './types/ipc'
import { useSearchState } from './composables/useSearchState'
import type { BootstrapDTO, BridgeStatusDTO, CaptureStatusDTO, CollectionPlatformDTO, CopyRefKind, CorruptStateDTO, ItemDetailDTO, ItemSummaryDTO, MountCapability, MountDTO, MountViewMode, OpenAction, OpenPluginPageEvent, PluginInfoDTO, PreferencesDTO, ScreenshotCleanupRuleDTO, ScreenshotRange, ScopeType, TreeNodeDTO } from './types/ipc'
import { enabledSidebarPages, matchInspectorSections, matchMountViews } from './utils/pluginSlot'
import { copyToClipboard, isEditableElement, isMountWritable, isScreenshotItem, itemIsReadOnly, writableAssetMounts } from './utils/format'
import { applyPreferencesTheme, resolveTheme } from './utils/theme'
import { createDetailLoader, decideBackgroundRefresh } from './utils/refreshPolicy'
import { cleanupRuleCutoffMs, DEFAULT_CLEANUP_RULES, screenshotCutoffMs } from './utils/screenshotCleanup'
import { normalizeTreeNodes } from './utils/drawerTree'
const connected = ref(isDesktopConnected()), miniHash = ref(window.location.hash)
const miniEntry = computed(() => miniHash.value.match(/^#\/mini\/([a-z0-9-]+)$/)?.[1] ?? ''), isMini = computed(() => miniEntry.value !== '')
const onHashChange = () => { miniHash.value = window.location.hash }
let systemTheme: MediaQueryList | null = null, mountViewSeq = 0, bridgeTimer = 0, viewPrefTimer = 0
const onSystemThemeChange = () => { if (resolveTheme(preferences.value).mode === 'system') applyPreferencesTheme(preferences.value) }
const bootstrap = ref<BootstrapDTO>(structuredClone(EMPTY_BOOTSTRAP)), preferences = ref<PreferencesDTO>({ ...EMPTY_PREFERENCES })
const bridge = ref<BridgeStatusDTO>({ running: false, port: 0, pairedCount: 0 }), corrupt = ref<CorruptStateDTO>({ isActive: false, errorText: '', latestBackupPath: '', readOnlyMode: false })
const captureConflict = ref<CaptureStatusDTO | null>(null), captureConflictDismissed = ref(false)
const activeRail = ref<RailSection>('library'), homeMode = ref(true)
const toolbarRef = ref<InstanceType<typeof TopToolbar> | null>(null)
const galleryRef = ref<InstanceType<typeof GalleryView> | null>(null), docsRef = ref<InstanceType<typeof DocsWorkbench> | null>(null), feedRef = ref<InstanceType<typeof CollectionsFeed> | null>(null)
const treeByMount = reactive<Record<string, TreeNodeDTO[]>>({}), treeLoading = reactive<Record<string, boolean>>({})
const selectedIds = shallowRef<Set<string>>(new Set()), primarySelectedId = ref<string | null>(null), lastAnchorId = ref<string | null>(null), lastPrimaryIndex = ref(-1)
const inspectorEnabled = ref(true), activeDetail = shallowRef<ItemDetailDTO | null>(null), loadingDetail = ref(false)
const addMountOpen = ref(false), createNoteOpen = ref(false), noteJournalInitial = ref(false), platformManagerOpen = ref(false), settingsOpen = ref(false), settingsSection = ref('general')
// 截屏轻量抽屉的时间档位与过期清理模态（清理入口只给单个 <dialog>，关闭保留 ×）
const screenshotRange = ref<ScreenshotRange>('all'), screenshotCleanupOpen = ref(false)
// 去重中心：侧栏「未整理」下方唯一入口，点击切入主内容页 DedupView；0 组时置灰不可点。
const dedupActive = ref(false), duplicateGroups = ref(0), dedupRefreshKey = ref(0)
const tagDlgMode = ref<'' | TagMode>(''), tagDlgInitial = ref(''), smartViewEdit = ref<SmartView | null>(null)
const ruleDlgMode = ref<'' | 'create' | 'edit'>(''), ruleDlgInitial = ref<ScreenshotCleanupRuleDTO | null>(null)
const activeCleanupRuleId = ref(''), selectedCleanupRuleId = ref('')
const renameMountTarget = ref<MountDTO | null>(null), propsMountTarget = ref<MountDTO | null>(null), dissolveMountTarget = ref<MountDTO | null>(null)
const deleteConfirm = ref<PendingDeleteConfirm | null>(null), ctxMenu = reactive({ open: false, itemId: '', x: 0, y: 0 })
const plugins = shallowRef<PluginInfoDTO[]>([]), activePluginPage = ref<OpenPluginPageEvent | null>(null), mountViewKey = ref('')
const mountViewBindings = reactive<Record<string, string>>({}), pluginHeightsByPlugin = reactive<Record<string, number>>({})
const viewOptionsOpen = ref(false), kindMenuOpen = ref(false), inspectorPluginSectionOpen = ref(false), isEditingKeyFocus = ref(false), treeRefreshKey = ref(0)
const { sidebarOpen, sidebarWidth, inspectorWidth, layoutFrozen, edgeDragging, stageDirection, gridView, gridDensity, gridSize, toastStack, freezeLayoutForTransition, onPaneTransitionEnd, toggleSidebar, startEdgeDrag, dismissToast, showToast, syncLayoutFromPreferences, disposeLayoutTimers } = useLayoutState({ initialPrefs: preferences.value })
const handleError = (e: unknown, fallback = '操作失败') => showToast(e instanceof Error && e.message ? e.message : fallback)
const activeScrollView = () => viewMode.value === 'gallery' ? galleryRef.value : viewMode.value === 'collections' ? feedRef.value : null
const captureAnchor = () => { const a = activeScrollView()?.getTopAnchor() ?? null; return a ? { anchorUid: a.id, offsetInViewport: -a.deltaY } : null }
const restoreAnchor = (a: { anchorUid: string; offsetInViewport: number } | null) => { if (a) activeScrollView()?.restoreAnchor({ id: a.anchorUid, deltaY: -a.offsetInViewport }) }
const { relatedTag, buildSearchReq, activeScope, activeMountUid, activeSubPath, activePlatform, assetsOnly, query, semanticEnabled, kindGroup, selectedExts, selectedTags, selectedTagsAny, selectedTagsNot, selectedColors, sortBy, scopePinned, createdAfter, createdBefore, loading, groups, groupById, groupIndexById, revision, nextOffset, loadingMore, isCrossLibrarySearch, hasActiveFilters, invalidateSearch, hasPendingThumbsNear, refreshWindow, requestSearch, scheduleSearch, submitHybridSearch, searchNow, refreshSearch, loadMore, toggleColor, toggleTag, clearFilters, disposeSearchTimers } = useSearchState({
  search: (req) => assetryClient.search(req), isScrolling: () => refreshScheduler.isScrolling(), captureAnchor, restoreAnchor,
  resetActiveScroll: () => activeScrollView()?.resetScroll(), onSelectionSync: () => syncSelection(), onError: (e, fb) => handleError(e, fb),
})
const currentNavSnapshot = (): NavHistoryEntry => ({
  rail: activeRail.value, scope: activeScope.value, mountUid: activeMountUid.value, subPath: activeSubPath.value,
  platform: activePlatform.value, scopePinned: scopePinned.value, assetsOnly: assetsOnly.value,
  homeMode: homeMode.value, sidebarOpen: sidebarOpen.value,
  settingsOpen: settingsOpen.value, settingsSection: settingsSection.value,
  pluginPage: activePluginPage.value ? { ...activePluginPage.value } : null,
})
const navHistory = useNavHistory(currentNavSnapshot())
let restoringHistory = false
const recordNavHistory = () => { if (!restoringHistory) navHistory.push(currentNavSnapshot()) }
function applyNavSnapshot(entry: NavHistoryEntry) {
  restoringHistory = true
  try {
    relatedTag.value = ''
    selectedTags.value = []; selectedTagsAny.value = []; selectedTagsNot.value = []
    activeRail.value = entry.rail === 'collections' || entry.rail === 'extensions' || entry.rail === 'screenshots' ? entry.rail : 'library'
    createdAfter.value = 0; screenshotRange.value = 'all'
    homeMode.value = Boolean(entry.homeMode); settingsOpen.value = entry.settingsOpen; settingsSection.value = entry.settingsSection
    const page = entry.pluginPage
    activePluginPage.value = page && sidebarPluginEntries.value.some(p => p.pluginId === page.pluginId && p.pageId === page.pageId) ? page : null
    if (!activePluginPage.value && activeRail.value === 'extensions') activeRail.value = entry.scope === 'collections' ? 'collections' : 'library'
    sidebarOpen.value = !entry.homeMode && !activePluginPage.value && (entry.sidebarOpen ?? true)
    activeScope.value = entry.scope; activeMountUid.value = entry.mountUid; activeSubPath.value = entry.subPath
    activePlatform.value = entry.platform; scopePinned.value = entry.scopePinned; assetsOnly.value = entry.assetsOnly
    void syncMountViewBinding(); void searchNow()
  } finally { restoringHistory = false }
}
const navBack = () => { const prev = navHistory.back(); if (prev) { stageDirection.value = 'back'; applyNavSnapshot(prev) } }
const navForward = () => { const next = navHistory.forward(); if (next) { stageDirection.value = 'forward'; applyNavSnapshot(next) } }
const handleSidebarToggle = () => {
  if (settingsOpen.value) closeSettings()
  else if (homeMode.value) { homeMode.value = false; sidebarOpen.value = true; recordNavHistory() }
  else if (activePluginPage.value) navBack()
  else toggleSidebar()
}
const closeSettings = () => { if (!settingsOpen.value) return; const prev = navHistory.back(); if (prev && !prev.settingsOpen) { stageDirection.value = 'back'; applyNavSnapshot(prev) } else { settingsOpen.value = false; recordNavHistory() } }
const { refreshScheduler, localWrite, subscribe: subscribeDesktopEvents, dispose: disposeDesktopEvents } = useDesktopEvents({
  source: assetryClient,
  onRefresh: (a, reasons) => {
    if (a.searchOnly) {
      const anchorId = activeScrollView()?.getTopAnchor()?.id ?? null
      const plan = decideBackgroundRefresh(reasons, {
        hasSearchQuery: Boolean(query.value.trim() || relatedTag.value),
        hasColorFilter: selectedColors.value.length > 0,
        hasPendingThumbs: hasPendingThumbsNear(anchorId),
        loadedCount: groups.value.length,
      })
      if (plan === 'skip') return
      if (plan === 'window') { void refreshWindow(anchorId); return }
      invalidateSearch(); void searchNow(true, 'refresh')
      return
    }
    invalidateSearch(); void Promise.all([refreshBootstrap(), searchNow(true, 'refresh'), refreshBridge(), refreshPlugins()])
  },
  onOpenSettings: (sec) => openSettings(sec), onSelectItem: (id) => void jumpToItem(id), onNotice: (msg) => showToast(msg, { durationMs: 4800 }),
  onOpenPluginPage: (e) => openPluginPage(e), onPluginPageClose: (e) => { if (activePluginPage.value?.pluginId === e.pluginId) navBack() },
  onPluginPageResize: (e) => { pluginHeightsByPlugin[e.pluginId] = e.height },
  onLineFilter: (e) => { selectScope('all'); if (e.filter === 'pins') showToast('已置顶条目显示在顶部小窗，文件在「全部」中') },
  onPaceChanged: (e) => { document.documentElement.dataset.motionPaused = e.motionPaused ? 'true' : 'false' },
  onToastAction: (e) => { if (e.action === 'undo') void undoDelete(); dismissToast(e.id) },
  onDuplicatesFound: (e) => { void refreshDedupBadge(); showToast(`发现 ${e.count} 项与库内文件完全相同`, { action: 'open-dedup', durationMs: 6400 }) },
})
const activeMount = computed(() => activeScope.value === 'mount' ? bootstrap.value.mounts.find((m) => m.uid === activeMountUid.value) ?? null : null)
// 截屏独立栏：截屏挂载是唯一入口，截屏条目永远不混入「全部 / 未整理 / 搜索 / 去重」。
const screenshotsMount = computed(() => bootstrap.value.mounts.find((m) => m.kind === 'system_screenshots') ?? null)
const screenshotStage = computed(() => activeScope.value === 'mount' && activeMount.value?.kind === 'system_screenshots')
const screenshotCutoff = (range: ScreenshotRange) => screenshotCutoffMs(range)
const viewMode = computed(() => !isCrossLibrarySearch.value && activeScope.value === 'collections' ? 'collections' : !isCrossLibrarySearch.value && activeMount.value?.viewMode === 'docs' ? 'docs' : 'gallery')
const cleanupRules = computed<ScreenshotCleanupRuleDTO[]>(() => Array.isArray(preferences.value.screenshotCleanupRules) ? preferences.value.screenshotCleanupRules : DEFAULT_CLEANUP_RULES)
const selectedCleanupRule = computed<ScreenshotCleanupRuleDTO | null>(() => cleanupRules.value.find((r) => r.id === selectedCleanupRuleId.value) ?? null)
const showRediscover = computed(() => !dedupActive.value && activeScope.value === 'all' && viewMode.value === 'gallery' && !hasActiveFilters.value && !pluginStageActive.value)
const showInspector = computed(() => !dedupActive.value && inspectorEnabled.value && selectedIds.value.size === 1 && activeDetail.value !== null && viewMode.value !== 'docs' && !pluginStageActive.value)
const mountByUid = computed(() => new Map(bootstrap.value.mounts.map((m) => [m.uid, m])))
const isItemLocked = (item: ItemSummaryDTO | null) =>
  itemIsReadOnly(item, mountByUid.value, bootstrap.value.isReadOnly || !connected.value)
const activeDetailReadOnly = computed(() => isItemLocked(activeDetail.value))
const selectedReadOnly = computed(() => {
  if (bootstrap.value.isReadOnly || !connected.value) return true
  const map = groupById.value
  for (const id of selectedIds.value) {
    const g = map.get(id)
    if (g && isItemLocked(g.cover)) return true
  }
  return false
})
const ctxMenuItem = computed(() => ctxMenu.itemId ? groupById.value.get(ctxMenu.itemId)?.cover ?? null : null)
const ctxMenuReadOnly = computed(() => isItemLocked(ctxMenuItem.value))
const defaultWritableMountUid = computed(() => (activeMount.value && isMountWritable(activeMount.value) ? activeMount.value.uid : writableAssetMounts(bootstrap.value.mounts).find((m) => m.kind === 'system_inbox')?.uid ?? writableAssetMounts(bootstrap.value.mounts)[0]?.uid ?? ''))
const canSetTier = computed(() => {
  const map = groupById.value
  for (const id of selectedIds.value) {
    const g = map.get(id)
    if (!g || g.cover.space === 'collection' || isScreenshotItem(g.cover, bootstrap.value.mounts)) return false
  }
  return selectedIds.value.size > 0
})
const sidebarPluginEntries = computed(() => enabledSidebarPages(plugins.value))
const activePluginKey = computed(() => activePluginPage.value ? `${activePluginPage.value.pluginId}/${activePluginPage.value.pageId}` : '')
const currentMountViews = computed(() => {
  if (!plugins.value.length || !activeMount.value) return []
  const kinds = new Set<string>(), list = groups.value
  for (let i = 0; i < list.length; i++) kinds.add(list[i].cover.kind)
  return matchMountViews(plugins.value, activeMount.value, [...kinds])
})
const effectiveMountViewKey = computed(() => currentMountViews.value.some((v) => v.key === mountViewKey.value) ? mountViewKey.value : '')
const activeMountView = computed(() => activePluginPage.value ? null : currentMountViews.value.find((v) => v.key === effectiveMountViewKey.value) ?? null)
// 视图调节（布局 / 密度 / 排序 / 标题 / 主色）只作用于资产画廊；收藏夹流、文档工作台、插件页、资产树主页与设置页不展示该入口
const treeActive = computed(() => !isCrossLibrarySearch.value && !settingsOpen.value &&
  (homeMode.value || (!pluginStageActive.value && activeScope.value === 'assets' && viewMode.value === 'gallery')))
const galleryStageVisible = computed(() => !settingsOpen.value && !(homeMode.value && !isCrossLibrarySearch.value) && !pluginStageActive.value && viewMode.value === 'gallery' && !(activeScope.value === 'assets' && !isCrossLibrarySearch.value))
const pluginStageActive = computed(() => Boolean(activeMountView.value || activePluginPage.value))
const inspectorPluginSections = computed(() => matchInspectorSections(plugins.value, activeDetail.value))
const inspectorResizeHeights = computed(() => Object.fromEntries(inspectorPluginSections.value.flatMap((s) => pluginHeightsByPlugin[s.pluginId] ? [[s.key, pluginHeightsByPlugin[s.pluginId]]] : [])))
const ModelPreview = defineAsyncComponent(() => import('./components/ModelPreview.vue'))
const quickView = shallowRef<ItemSummaryDTO>()
// 详情已装载时把同一画布移入大页，复用相机、材质与 GPU 资源。
const modelStage = reactive({ inspector: '', enlarged: computed(() => quickView.value?.mediaUrl || '') })
provide('modelStage',modelStage)
const previewBody = computed(() => {
  const item = quickView.value, detail = activeDetail.value
  if (!item || item.mediaUrl) return ''
  return (detail?.id === item.id && (detail.postText || detail.note)) || item.previewText || item.sourceUrl || item.title
})
provide('slidePosition', reactive({url:'', index:0}))
const slideView = ref<InstanceType<typeof DocumentPreview>>()
const { dialogRef: previewDialog } = useNativeDialog(() => !!quickView.value)
function previewKey(e: KeyboardEvent) {
  if (e.target instanceof HTMLInputElement) return
  if (['ArrowRight','ArrowDown','PageDown','ArrowLeft','ArrowUp','PageUp'].includes(e.key)) {
    e.preventDefault()
    slideView.value?.turn(['ArrowRight','ArrowDown','PageDown'].includes(e.key) ? 1 : -1)
  } else if (e.key === ' ' && !(e.target instanceof HTMLButtonElement)) {
    e.preventDefault()
    quickView.value = undefined
  }
}
const editingFile = ref<TextFileDTO>()
const draft = ref(''), savingFile = ref(false), saveError = ref('')
const { dialogRef: fileDialog } = useNativeDialog(() => !!editingFile.value)
function editFile(file: TextFileDTO) {
  if (editingFile.value) return
  editingFile.value = file
  draft.value = file.content
  saveError.value = ''
}
async function saveFile() {
  if (savingFile.value || !editingFile.value) return
  const {itemId, size, mtimeNs, sha256} = editingFile.value
  savingFile.value = true
  try {
    await assetryClient.saveTextFile({itemId,content:draft.value,expected:{size,mtimeNs,sha256}})
    editingFile.value = undefined
    await refreshAll(false)
  } catch (err) { saveError.value = String(err) }
  finally { savingFile.value = false }
}
const workIds = ref<string[]>([]), workRevision = ref(0)
const pluginSlotSuppressed = computed(() => workIds.value.length > 0 || !!quickView.value || !!editingFile.value || settingsOpen.value || addMountOpen.value || createNoteOpen.value || platformManagerOpen.value || screenshotCleanupOpen.value || dedupActive.value || Boolean(tagDlgMode.value) || Boolean(ruleDlgMode.value) || Boolean(deleteConfirm.value) || Boolean(renameMountTarget.value) || Boolean(propsMountTarget.value) || Boolean(dissolveMountTarget.value) || ctxMenu.open || viewOptionsOpen.value || kindMenuOpen.value)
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
const toggleInspector = () => {
  const opening = !inspectorEnabled.value
  inspectorEnabled.value = opening
  if (opening && selectedIds.value.size === 1 && primarySelectedId.value && activeDetail.value?.id !== primarySelectedId.value) {
    loadDetail(primarySelectedId.value, true)
  }
}
const persistViewPreferences = (patch: Partial<PreferencesDTO>) => { window.clearTimeout(viewPrefTimer); viewPrefTimer = window.setTimeout(() => void assetryClient.savePreferences({ ...preferences.value, ...patch }).then((p) => { preferences.value = p }, (e) => handleError(e, '保存视图偏好失败')), 240) }
const syncEditingFocus = (e?: FocusEvent) => { const t = e?.target ?? document.activeElement; isEditingKeyFocus.value = isEditableElement(t) || (t instanceof HTMLElement && Boolean(t.closest('[contenteditable]:not([contenteditable="false"])'))) }
const selectScopeDirectional = (s: ScopeType) => { stageDirection.value = 'forward'; selectScope(s) }
// 切换截屏时间档位：只改 created_at 上下界并重查，不离开截屏挂载范围。
function applyScreenshotRange(range: ScreenshotRange) {
  activeCleanupRuleId.value = ''
  createdBefore.value = 0
  screenshotRange.value = range
  createdAfter.value = screenshotCutoff(range)
  void searchNow()
}
function selectCleanupRule(rule: ScreenshotCleanupRuleDTO) {
  activeCleanupRuleId.value = rule.id
  createdAfter.value = 0
  createdBefore.value = cleanupRuleCutoffMs(rule)
  void searchNow()
}
function toggleCleanupRuleDot(ruleId: string) {
  selectedCleanupRuleId.value = selectedCleanupRuleId.value === ruleId ? '' : ruleId
}
function openScreenshotCleanupFromRail() {
  if (!selectedCleanupRule.value) return
  screenshotCleanupOpen.value = true
}
async function persistCleanupRules(next: ScreenshotCleanupRuleDTO[]) {
  try {
    preferences.value = await assetryClient.savePreferences({ ...preferences.value, screenshotCleanupRules: next })
  } catch (e) { handleError(e, '保存清理档位失败') }
}
async function submitCleanupRule(rule: ScreenshotCleanupRuleDTO) {
  const list = [...cleanupRules.value]
  const idx = list.findIndex((r) => r.id === rule.id)
  if (idx >= 0) list[idx] = rule
  else list.push(rule)
  ruleDlgMode.value = ''; ruleDlgInitial.value = null
  await persistCleanupRules(list)
  if (activeCleanupRuleId.value === rule.id) selectCleanupRule(rule)
}
async function deleteCleanupRule(rule: ScreenshotCleanupRuleDTO) {
  const next = cleanupRules.value.filter((r) => r.id !== rule.id)
  if (selectedCleanupRuleId.value === rule.id) selectedCleanupRuleId.value = ''
  if (activeCleanupRuleId.value === rule.id) { activeCleanupRuleId.value = ''; createdBefore.value = 0; void searchNow() }
  await persistCleanupRules(next)
}
const activeTagList = computed(() => bootstrap.value.tags.filter(t => !bootstrap.value.catalog?.archived[t.tag]))
function openTagDialog(mode: TagMode, tag = '') {
  tagDlgInitial.value = tag
  tagDlgMode.value = mode
}
function editSidebarTag(mode: 'aliases' | 'merge' | 'archive' | 'restore' | 'undo', tag: string) {
  if (mode === 'aliases' || mode === 'merge') openTagDialog(mode, tag)
  else void changeTag(mode, tag)
}
async function changeTag(mode: Exclude<TagMode, 'save'> | 'archive' | 'restore' | 'undo' | 'reject', tag: string, value = '') {
  const messages = { create: '已新建标签', rename: '已重命名', merge: '已合并标签', aliases: '已保存别名', archive: '已归档', restore: '已恢复', delete: '已删除标签', undo: '已撤回删除', reject: '不再推荐这项素材' }
  const result = await runAction(() => mode === 'create' ? assetryClient.createTag(value) : assetryClient.editTag(mode, tag, value), () => messages[mode], '更新标签失败', false)
  if (!result) return false
  if (['rename', 'merge', 'delete', 'archive'].includes(mode)) {
    const syncActive = (list: string[]) => list.includes(tag) ? [...new Set(list.map(t => t === tag ? value : t).filter(Boolean))] : list
    if (selectedTags.value.includes(tag)) relatedTag.value = ''
    selectedTags.value = syncActive(selectedTags.value)
    selectedTagsAny.value = syncActive(selectedTagsAny.value)
    selectedTagsNot.value = syncActive(selectedTagsNot.value)
  }
  if (['rename', 'merge', 'delete'].includes(mode) && preferences.value.smartViews?.length) {
    const rewrite = (list?: string[]) => list?.length ? [...new Set(list.map(t => t === tag ? (mode === 'delete' ? '' : value) : t).filter(Boolean))] : list
    const nextViews = preferences.value.smartViews.map(v => ({
      ...v,
      tags: rewrite(v.tags),
      tagsAny: rewrite(v.tagsAny),
      tagsNot: rewrite(v.tagsNot),
    }))
    if (JSON.stringify(nextViews) !== JSON.stringify(preferences.value.smartViews)) {
      await saveSearches(nextViews)
    }
  }
  await refreshAll()
  return true
}
async function saveSearches(views: SmartView[]) {
  const saved = await runAction(() => assetryClient.saveSmartViews(views), () => '已更新保存的搜索', '保存搜索失败', false)
  if (saved === undefined) return false
  preferences.value = { ...preferences.value, smartViews: saved ?? [] }
  return true
}
async function saveSmartViewRule(payload: { id?: string; name: string; tags: string[]; tagsAny: string[]; tagsNot: string[] }) {
  const cur = preferences.value.smartViews ?? []
  const next: SmartView[] = payload.id
    ? cur.map(v => v.id === payload.id ? { ...v, name: payload.name, tags: payload.tags, tagsAny: payload.tagsAny, tagsNot: payload.tagsNot } : v)
    : [...cur, { id: String(Date.now()), name: payload.name, query: '', scope: 'all', scopePinned: false, tags: payload.tags, tagsAny: payload.tagsAny, tagsNot: payload.tagsNot, createdAt: new Date().toISOString() }]
  if (await saveSearches(next)) { tagDlgMode.value = ''; smartViewEdit.value = null }
}
async function submitTagDialog({ mode, oldName, name }: { mode: TagMode; oldName: string; name: string }) {
  if (mode === 'save') {
    const { offset, limit, searchMode, ...conditions } = buildSearchReq()
    const view = { ...conditions, id: String(Date.now()), name, createdAt: new Date().toISOString(), keywordOnly: !semanticEnabled.value }
    if (await saveSearches([...(preferences.value.smartViews ?? []), view])) tagDlgMode.value = ''
  } else if (await changeTag(mode, oldName, name)) tagDlgMode.value = ''
}
function openSearch(view: SmartView) {
  if (view.scope === 'mount' && !bootstrap.value.mounts.some(m => m.uid === view.mountUid)) { showToast('这个搜索的文件夹已移除'); return }
  query.value = view.query
  const aliases = bootstrap.value.catalog?.aliases ?? {}
  const resolveAlias = (list?: string[]) => [...new Set((list ?? []).map(tag => Object.keys(aliases).find(key =>
    aliases[key]?.some(a => a.toLowerCase() === tag.toLowerCase())) ?? tag))]
  selectedTags.value = resolveAlias(view.tags)
  selectedTagsAny.value = resolveAlias(view.tagsAny)
  selectedTagsNot.value = resolveAlias(view.tagsNot)
  selectedExts.value = [...(view.exts ?? [])]
  selectedColors.value = [...(view.colors ?? [])]
  semanticEnabled.value = !view.keywordOnly
  kindGroup.value = view.kindGroup ?? ''
  sortBy.value = view.sortBy || 'newest'
  createdAfter.value = createdBefore.value = 0
  applyRoute({ scope: view.scope || (view.mountUid ? 'mount' : 'all'), mountUid: view.mountUid, subPath: view.relPath, pinned: !!view.scopePinned, saved: true, assetsOnly: view.assetsOnly })
}
function exploreTag(tag: string) {
  relatedTag.value = tag
  clearSelection()
  void searchNow()
}
function openScreenshotsSection() {
  relatedTag.value = ''
  dedupActive.value = false; activeRail.value = 'screenshots'; settingsOpen.value = false; homeMode.value = false; activePluginPage.value = null
  const shot = screenshotsMount.value
  sidebarOpen.value = true
  if (!shot) { showToast('尚未找到截屏目录，请先在设置中检查数据目录'); return }
  screenshotRange.value = 'all'; createdAfter.value = 0; createdBefore.value = 0; activeCleanupRuleId.value = ''
  stageDirection.value = 'forward'
  applyRoute({ scope: 'mount', mountUid: shot.uid, pinned: true })
}
const selectMountDirectional = (uid: string, path = '') => { stageDirection.value = 'forward'; selectMount(uid, path) }
function syncSelection() {
  // 树的选择由完整节点列表核对，不能按当前资料搜索页清掉。
  if (treeActive.value) return
  const map = groupById.value, cur = selectedIds.value
  const hadInspectorDetail = inspectorEnabled.value && activeDetail.value !== null && cur.size === 1
  let changed = false
  const next = new Set<string>()
  for (const id of cur) {
    if (map.has(id)) next.add(id)
    else changed = true
  }
  if (changed) selectedIds.value = next
  const eff = changed ? next : cur
  if (primarySelectedId.value && !eff.has(primarySelectedId.value)) primarySelectedId.value = null
  if (!primarySelectedId.value && eff.size) primarySelectedId.value = eff.values().next().value ?? null
  if (primarySelectedId.value) {
    const idx = groupIndexById.value.get(primarySelectedId.value)
    if (idx !== undefined) lastPrimaryIndex.value = idx
  }
  if (!eff.size && (viewMode.value === 'docs' || hadInspectorDetail) && groups.value.length) {
    const nextIdx = Math.min(Math.max(0, lastPrimaryIndex.value), groups.value.length - 1)
    const nextId = groups.value[nextIdx].cover.id
    primarySelectedId.value = nextId
    selectedIds.value = new Set([nextId])
    lastAnchorId.value = nextId
    lastPrimaryIndex.value = nextIdx
    loadDetail(nextId, true)
  } else if (!eff.size || eff.size > 1) {
    detailLoader.cancel(); activeDetail.value = null
  } else if (primarySelectedId.value && needsDetail() && activeDetail.value?.id !== primarySelectedId.value) {
    loadDetail(primarySelectedId.value)
  }
}
async function refreshCaptureConflict() { if (!connected.value) return; try { const s = await assetryClient.getCaptureStatus(); captureConflict.value = s.conflictKind ? s : null } catch { captureConflict.value = null } }
async function refreshBootstrap() {
  connected.value = isDesktopConnected()
  try {
    bootstrap.value = await assetryClient.getBootstrap()
    const loadedUids = Object.keys(treeByMount).filter(uid => treeByMount[uid] && !treeLoading[uid] && bootstrap.value.mounts.some(m => m.uid === uid))
    for (const uid of loadedUids) void expandMount(uid)
  } catch (e) { handleError(e, '加载工作区状态失败') }
}
const reportThumbPriority = (ids: string[]) => { void assetryClient.setThumbPriority({ itemIds: ids }).catch(() => {}) }
const detailLoader = createDetailLoader<ItemDetailDTO>({
  fetch: (id) => assetryClient.getItem(id),
  onResolve: (_id, d) => { activeDetail.value = d },
  onError: (e) => handleError(e, '读取条目详情失败'),
  onLoadingChange: (v) => { loadingDetail.value = v },
})
const needsDetail = () => viewMode.value === 'docs' || (inspectorEnabled.value && !pluginStageActive.value)
function loadDetail(id: string, immediate = false) {
  if (!id || !isDesktopConnected()) return
  detailLoader.load(id, immediate)
}
async function refreshAll(silent = true) { treeRefreshKey.value++; invalidateSearch(); await Promise.all([refreshBootstrap(), searchNow(silent, 'refresh'), refreshDedupBadge()]); if (selectedIds.value.size === 1 && primarySelectedId.value && needsDetail()) loadDetail(primarySelectedId.value, true) }
const refreshBridge = async () => { if (connected.value) try { bridge.value = await assetryClient.getBridgeStatus() } catch {} }
// 角标汇总已知精确重复组与默认阈值视觉相似图组数；0 时侧栏置灰不可点。
const refreshDedupBadge = async () => { if (!isDesktopConnected()) { duplicateGroups.value = 0; return }; try { duplicateGroups.value = (await assetryClient.duplicatesBadge()).groups } catch { duplicateGroups.value = 0 } }
const openDedup = () => {
  if (!duplicateGroups.value && !dedupActive.value) return
  homeMode.value = false; settingsOpen.value = false; activePluginPage.value = null
  activeRail.value = 'library'; sidebarOpen.value = true; clearSelection()
  dedupActive.value = true; dedupRefreshKey.value++
  void refreshDedupBadge()
}
const refreshPlugins = async () => { if (connected.value) try { plugins.value = await assetryClient.listPlugins() } catch (e) { handleError(e,'读取扩展列表失败') } }
const refreshCorrupt = async () => { if (connected.value) try { corrupt.value = await assetryClient.getCorruptState() } catch (e) { handleError(e, '读取恢复状态失败') } }
watch(sidebarPluginEntries, pages => {
  if (activePluginPage.value && !pages.some(p => p.key === activePluginKey.value)) navBack()
})
const openPluginPage = (e: OpenPluginPageEvent) => {
  const entry = sidebarPluginEntries.value.find((i) => i.pluginId === e.pluginId && i.pageId === e.pageId)
  if (!entry) return
  activePluginPage.value = { pluginId: e.pluginId, pageId: e.pageId, page: entry.page }
  stageDirection.value = 'forward'
  selectRailSection('extensions')
}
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
function applyRoute(next: { scope: ScopeType; mountUid?: string; subPath?: string; platform?: string; pinned: boolean; home?: boolean; saved?: boolean; assetsOnly?: boolean }) {
  relatedTag.value = ''
  if (!next.saved) { selectedTags.value = []; selectedTagsAny.value = []; selectedTagsNot.value = [] }
  dedupActive.value = false; homeMode.value = Boolean(next.home); settingsOpen.value = false; activePluginPage.value = null
  activeScope.value = next.scope; activeMountUid.value = next.mountUid ?? ''; activeSubPath.value = next.subPath ?? ''; activePlatform.value = next.platform ?? ''
  scopePinned.value = next.pinned; assetsOnly.value = !!next.assetsOnly
  recordNavHistory(); void syncMountViewBinding(); void searchNow()
}
function selectRailSection(section: RailSection) {
  if (section === 'screenshots') { openScreenshotsSection(); return }
  dedupActive.value = false; homeMode.value = false; settingsOpen.value = false; activeRail.value = section; sidebarOpen.value = section !== 'extensions'
  if (section !== 'extensions') activePluginPage.value = null
  if (section === 'collections') { createdAfter.value = 0; createdBefore.value = 0; activeCleanupRuleId.value = ''; stageDirection.value = 'forward'; selectScope('collections') }
  else if (section === 'library' && (activeScope.value === 'collections' || activeScope.value === 'assets' || activeScope.value === 'mount')) {
    createdAfter.value = 0; createdBefore.value = 0; activeCleanupRuleId.value = ''; stageDirection.value = 'forward'; selectScope('all')
  }
  else recordNavHistory()
}
const goHomeFromRail = () => { activeRail.value = 'library'; sidebarOpen.value = false; clearSelection(); stageDirection.value = 'back'; applyRoute({ scope: 'assets', pinned: false, home: true }) }
const selectPlatformFromSidebar = (platform: string) => { stageDirection.value = 'forward'; applyRoute({ scope: 'collections', platform, pinned: true }) }
const selectScope = (s: ScopeType) => applyRoute({ scope: s, pinned: !['all', 'assets'].includes(s) })
const selectMount = (uid: string, subPath = '') => applyRoute({ scope: 'mount', mountUid: uid, subPath, pinned: true })
// 离开截屏区就清掉时间下界，避免「今天/本周」过滤意外作用于其他视图。
watch(screenshotStage, (inScreenshots) => { if (!inScreenshots) { createdAfter.value = 0; createdBefore.value = 0; screenshotRange.value = 'all'; activeCleanupRuleId.value = '' } })
watch(query, () => { relatedTag.value = ''; scheduleSearch() })
watch([kindGroup, activePlatform, sortBy, selectedColors], () => { invalidateSearch(); void searchNow() })
watch([sidebarOpen, inspectorEnabled, showInspector], ([nl, , nr], [pl, , pr]) => { if (nl !== pl || nr !== pr) freezeLayoutForTransition() })
watch(gridView, (n) => { if (connected.value) persistViewPreferences({ gridView: n }) })
watch(gridDensity, (n) => { if (connected.value) persistViewPreferences({ gridDensity: n }) })
watch(gridSize, (n) => { if (connected.value) persistViewPreferences({ gridSize: n }) })
async function expandMount(uid: string) {
  if (treeLoading[uid]) return
  treeLoading[uid] = true
  try { treeByMount[uid] = normalizeTreeNodes(await assetryClient.listTreeNodes(uid)) } catch (e) { handleError(e, '读取子目录失败') } finally { treeLoading[uid] = false }
}
function applySelection(next: Set<string>, primary: string, updateAnchor = true) {
  selectedIds.value = next; primarySelectedId.value = primary; if (updateAnchor) lastAnchorId.value = primary
  const idx = groupIndexById.value.get(primary)
  if (idx !== undefined) lastPrimaryIndex.value = idx
  if (next.size === 1 && needsDetail()) loadDetail(next.values().next().value!)
  else { detailLoader.cancel(); activeDetail.value = null }
}
function selectItem(id: string, e: MouseEvent | KeyboardEvent) {
  ctxMenu.open = false; const range = e.shiftKey, toggle = e.metaKey || e.ctrlKey
  if (range && lastAnchorId.value) {
    const idxMap = groupIndexById.value, s = idxMap.get(lastAnchorId.value) ?? -1, end = idxMap.get(id) ?? -1
    if (s >= 0 && end >= 0) {
      const next = toggle ? new Set(selectedIds.value) : new Set<string>(), list = groups.value
      for (let i = Math.min(s, end); i <= Math.max(s, end); i++) next.add(list[i].cover.id)
      return applySelection(next, id, false)
    }
  }
  if (toggle) {
    const next = new Set(selectedIds.value); if (next.has(id)) next.delete(id); else next.add(id)
    return applySelection(next, id)
  }
  if (!pluginStageActive.value && viewMode.value !== 'docs') inspectorEnabled.value = true
  applySelection(new Set([id]), id)
}
const navigateItem = (id: string) => { if (!id) return; if (!groupById.value.has(id)) { void jumpToItem(id); return } applySelection(new Set([id]), id) }
const clearSelection = () => { detailLoader.cancel(); selectedIds.value = new Set(); primarySelectedId.value = null; lastAnchorId.value = null; activeDetail.value = null }
const openItem = async (p: { itemId: string; action: OpenAction }) => {
  if (p.action === 'quicklook' && !treeActive.value) {
    const item = activeDetail.value?.members.find(m => m.id === p.itemId) ?? groupById.value.get(p.itemId)?.cover
    if (item && !item.missing && (!item.mediaUrl || previewFamily(item.ext) === 'model' || extension(item.ext) === 'pptx')) {
      quickView.value = item
      return
    }
  }
  try { await assetryClient.openItem({ ...p, displayed: treeActive.value }) } catch (e) { handleError(e, '打开条目失败') }
}
const copyRef = async (p: { itemId: string; kind: CopyRefKind }) => { try { const r = await assetryClient.copyRef({ ...p, displayed: treeActive.value }); if (!isDesktopConnected() && r.text && !await copyToClipboard(r.text)) throw new Error('剪贴板写入失败'); return true } catch (e) { handleError(e, '复制引用失败'); return false } }
async function runAction<T>(fn: () => Promise<T>, msg: (r: T) => string, fallback: string, refresh = true) {
  try { const r = await localWrite(fn); const text = msg(r); if (text) showToast(text); if (refresh) await refreshAll(); return r } catch (e) { handleError(e, fallback); return undefined }
}
const updateMeta = async (p: { itemId: string; title?: string; note?: string }) => { try { activeDetail.value = await localWrite(() => assetryClient.updateItemMeta(p)); invalidateSearch(); await requestSearch(true, 'refresh'); showToast('已保存修改') } catch (e) { handleError(e, '保存元信息失败') } }
const addTag = (ids: string[], tag: string) => runAction(() => assetryClient.addTag({ itemIds: ids, tag }), () => '', '添加标签失败')
const removeTag = (p: { itemId: string; tag: string }) => runAction(() => assetryClient.removeTag(p), () => `已移除标签 #${p.tag}`, '移除标签失败')
const setTier = async (ids: string[], tier: 'asset' | 'source') => {
  if (!ids.length) return
  try {
    await localWrite(async () => {
      for (const id of ids) {
        if (tier === 'asset') await assetryClient.curateAsset({ itemId: id, branchId: '' })
        else await assetryClient.retireTreeAsset(id)
      }
    })
    showToast(tier === 'asset' ? `已精选 ${ids.length} 项上树` : `已取消精选 ${ids.length} 项（原文件与历史保留）`)
    await refreshAll()
  } catch (e) { handleError(e, '切换精选状态失败') }
}
const selectTreeAsset = (itemId: string) => {
  selectedIds.value = new Set([itemId]); primarySelectedId.value = itemId; lastAnchorId.value = itemId
  inspectorEnabled.value = true
  loadDetail(itemId, true)
}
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
const applyToastAction = (entry: { id: number; action?: string }) => { if (entry.action === 'open-dedup') openDedup(); dismissToast(entry.id) }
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
    for (let i = 0; !groupById.value.has(d.id) && nextOffset.value >= 0 && i < 10; i++) await loadMore()
    await nextTick(); if (viewMode.value === 'gallery') await galleryRef.value?.focusItem(d.id); else if (viewMode.value === 'collections') await feedRef.value?.focusItem(d.id)
  } catch (e) { handleError(e, '跳转条目失败') }
}
const itemUpdated = async (d: ItemDetailDTO) => { activeDetail.value = d; await refreshAll() }
const addMount = async (p: { path: string; name?: string; capability: MountCapability }) => { const m = await runAction(() => assetryClient.addMount({ ...p, displayName: p.name }), (x) => `已挂载「${x.name}」`, '挂载文件夹失败', false); if (m) { addMountOpen.value = false; await refreshBootstrap(); selectMount(m.uid) } }
const createWorkspace = async (p: { name: string; parentDir?: string; capability: MountCapability }) => { const m = await runAction(() => assetryClient.createWorkspaceMount(p), (x) => `已创建「${x.name}」`, '创建工作区失败', false); if (m) { addMountOpen.value = false; await refreshBootstrap(); selectMount(m.uid) } }
const updateCapability = (uid: string, cap: MountCapability) => runAction(() => assetryClient.updateMountCapability(uid, cap), (m) => `「${m.name}」已设为${cap === 'read_only' ? '只读' : '可写'}`, '修改权限失败')
const rescanMount = async (uid: string) => { try { await assetryClient.rescanMount(uid); showToast('已触发目录重扫'); delete treeByMount[uid] } catch (e) { handleError(e, '重扫失败') } }
const removeMount = (uid: string) => runAction(() => assetryClient.removeMount(uid), () => { if (activeMountUid.value === uid) selectScope('all'); return '已移除挂载，磁盘文件未改动' }, '移除挂载失败')
const submitRenameMount = async (p: { mountUid: string; name: string }) => {
  const m = await runAction(() => assetryClient.renameMount(p), (x) => `已重命名为「${x.name}」`, '重命名文件夹失败')
  if (m) renameMountTarget.value = null
}
const submitMountProps = async (p: { mountUid: string; name?: string; capability: MountCapability; template: MountViewMode }) => {
  const m = await runAction(() => assetryClient.updateMountProps(p), (x) => `已更新「${x.name}」属性`, '更新文件夹属性失败')
  if (m) propsMountTarget.value = null
}
const confirmDissolveMount = async (p: { mountUid: string; removeItems: boolean }) => {
  const r = await runAction(() => assetryClient.dissolveMount(p), (x) => x.message, '解散分组失败')
  if (r) {
    dissolveMountTarget.value = null
    if (activeMountUid.value === p.mountUid) selectScope('all')
  }
}
const onInternalDropToMount = (ev: Event) => {
  const detail = (ev as CustomEvent<InternalDropMountDetail>).detail
  if (!detail?.itemIds?.length || !detail.targetMountUid) return
  void moveToMount(detail.itemIds, detail.targetMountUid)
}
// 截屏拖到独立栏「资产库」图标：只接受完全属于截屏挂载的条目，桌面/其他来源一律不误触发。
function onInternalDropToLibrary(ev: Event) {
  const detail = (ev as CustomEvent<InternalDropLibraryDetail>).detail
  const ids = (detail?.itemIds ?? []).filter(Boolean)
  const shotUid = screenshotsMount.value?.uid ?? ''
  if (!ids.length || !shotUid || !ids.every((id) => groupById.value.get(id)?.cover.mountUid === shotUid)) return
  void moveScreenshotsToLibrary(ids)
}
const moveScreenshotsToLibrary = (ids: string[]) => runAction(() => assetryClient.moveScreenshotsToLibrary(ids), (r) => r.message || `已把 ${r.moved} 张截屏移入「全部」`, '把截屏移入「全部」失败')
async function relocateMount(uid: string) { try { const path = await assetryClient.pickDirectory('重新指定文件夹位置'); if (path) await runAction(() => assetryClient.relocateMount({ mountUid: uid, newPath: path }), (m) => `已重新连接「${m.name}」`, '重定位失败') } catch (e) { handleError(e, '重定位失败') } }
function onPlatformsSaved(next: CollectionPlatformDTO[]) {
  preferences.value = { ...preferences.value, collectionPlatforms: next }
  if (activeScope.value === 'collections' && activePlatform.value && !next.some((p) => p.enabled && p.id === activePlatform.value)) {
    activePlatform.value = ''
  }
  void refreshAll(false)
}
const openContextMenu = (p: { itemId: string; x: number; y: number }) => {
  // 仅左键单击打开详情页；右键仅弹出并保持菜单选项，不打开或抢占详情页。
  Object.assign(ctxMenu, { ...p, open: true })
}
const openSettings = (sec = 'general') => { settingsSection.value = sec || 'general'; settingsOpen.value = true; recordNavHistory() }
const preferencesSaved = (next: PreferencesDTO) => { preferences.value = { ...EMPTY_PREFERENCES, ...next }; applyPreferencesTheme(preferences.value); syncLayoutFromPreferences(next) }
const resolvePairing = async (ok: boolean) => { try { await assetryClient.resolvePairing(ok); showToast(ok ? '已允许扩展配对' : '已拒绝本次配对'); await refreshBridge() } catch (e) { handleError(e, '处理配对失败') } }
const recover = async (m: 'backup' | 'readonly') => { try { await (m === 'backup' ? assetryClient.recoverFromBackup() : assetryClient.openCorruptReadOnly()); showToast(m === 'backup' ? '已从最近备份恢复' : '已以只读保护模式打开'); await Promise.all([refreshAll(), refreshCorrupt()]) } catch (e) { handleError(e, '恢复失败'); await refreshCorrupt() } }
const exportCollections = async () => { try { const r = await assetryClient.exportCollectionsMarkdown(); if (!r.canceled) showToast(`已导出 ${r.groupCount} 组收藏到 ${r.outputPath}`) } catch (e) { handleError(e, '导出失败') } }
const hasOpenModal = () => addMountOpen.value || createNoteOpen.value || platformManagerOpen.value || Boolean(deleteConfirm.value) || Boolean(renameMountTarget.value) || Boolean(propsMountTarget.value) || Boolean(dissolveMountTarget.value) || Boolean(document.querySelector('dialog[open]'))
function onMouseHistoryButton(e: MouseEvent) {
  if (e.button === 3) { e.preventDefault(); navBack() }
  else if (e.button === 4) { e.preventDefault(); navForward() }
}
function globalKeydown(e: KeyboardEvent) {
  if (e.defaultPrevented) return
  const mod = e.metaKey || e.ctrlKey, k = e.key.toLowerCase()
  if (mod && e.key === ',') { e.preventDefault(); openSettings(); return }
  if (mod && e.key === '[') { e.preventDefault(); navBack(); return }
  if (mod && e.key === ']') { e.preventDefault(); navForward(); return }
  if (pluginStageActive.value && !settingsOpen.value) return
  if (mod && k === 'f') { e.preventDefault(); if (!settingsOpen.value) toolbarRef.value?.focusSearch(); return }
  if (e.key === 'Escape') { if (ctxMenu.open) ctxMenu.open = false; else if (settingsOpen.value && !document.querySelector('dialog[open]') && !isEditingKeyFocus.value) closeSettings(); else if (!hasOpenModal() && isEditingKeyFocus.value) (document.activeElement as HTMLElement)?.blur(); else if (!hasOpenModal() && !settingsOpen.value) clearSelection(); return }
  if (hasOpenModal() || settingsOpen.value || isEditingKeyFocus.value || e.isComposing || e.keyCode === 229) return
  if (mod && !e.shiftKey && k === 'z' && bootstrap.value.canUndoDelete) { e.preventDefault(); void undoDelete(); return }
  if (treeActive.value && mod && k === 'a') return
  if (treeActive.value && mod && !e.shiftKey && !e.altKey && k === 'c' && primarySelectedId.value && !window.getSelection()?.toString()) {
    e.preventDefault()
    if (!e.repeat) void copyRef({ itemId: primarySelectedId.value, kind: 'asset' }).then(ok => { if (ok) showToast('已复制展示版') })
    return
  }
  if (mod && k === 'a') { e.preventDefault(); detailLoader.cancel(); selectedIds.value = new Set(groups.value.map((g) => g.cover.id)); primarySelectedId.value = groups.value[0]?.cover.id ?? null; activeDetail.value = null; return }
  if (mod && e.key === 'Backspace' && selectedIds.value.size) { e.preventDefault(); void deleteItems([...selectedIds.value]); return }
  if (!mod && !e.altKey && k === 'i') { e.preventDefault(); toggleInspector(); return }
  if (treeActive.value && (e.repeat || (e.target instanceof Element && e.target.closest('button,a,[role="tab"]')))) return
  if (!mod && !e.altKey && (e.key === 'Enter' || e.key === ' ') && primarySelectedId.value) { e.preventDefault(); void openItem({ itemId: primarySelectedId.value, action: e.key === 'Enter' ? 'default' : 'quicklook' }) }
}
onMounted(async () => {
  window.addEventListener('hashchange', onHashChange); if (isMini.value) return
  applyPreferencesTheme(preferences.value); systemTheme = window.matchMedia('(prefers-color-scheme: dark)'); systemTheme.addEventListener('change', onSystemThemeChange)
  window.addEventListener('keydown', globalKeydown); window.addEventListener('mouseup', onMouseHistoryButton); window.addEventListener('focusin', syncEditingFocus); window.addEventListener('focusout', syncEditingFocus); window.addEventListener(INTERNAL_DROP_MOUNT_EVENT, onInternalDropToMount); window.addEventListener(INTERNAL_DROP_LIBRARY_EVENT, onInternalDropToLibrary); syncEditingFocus(); subscribeDesktopEvents()
  await Promise.all([refreshAll(false), refreshBridge(), refreshCorrupt(), refreshPlugins()])
  if (bootstrap.value.bannerToast) showToast(bootstrap.value.bannerToast, { durationMs: 5200 })
  if (connected.value) {
    try { preferencesSaved(await assetryClient.getPreferences()) } catch (e) { handleError(e, '读取外观偏好失败') }
    void refreshCaptureConflict(); bridgeTimer = window.setInterval(() => void refreshBridge(), 3000)
  }
})
onBeforeUnmount(() => { detailLoader.cancel(); disposeDesktopEvents(); disposeSearchTimers(); disposeLayoutTimers(); window.removeEventListener('keydown', globalKeydown); window.removeEventListener('mouseup', onMouseHistoryButton); window.removeEventListener('focusin', syncEditingFocus); window.removeEventListener('focusout', syncEditingFocus); window.removeEventListener(INTERNAL_DROP_MOUNT_EVENT, onInternalDropToMount); window.removeEventListener(INTERNAL_DROP_LIBRARY_EVENT, onInternalDropToLibrary); window.removeEventListener('hashchange', onHashChange); systemTheme?.removeEventListener('change', onSystemThemeChange); window.clearInterval(bridgeTimer); window.clearTimeout(viewPrefTimer) })
</script>
<template>
  <MiniPopoverView v-if="isMini" :entry="miniEntry" />
  <div v-else class="app-shell" :data-left-open="sidebarOpen || undefined" :data-right-open="showInspector || undefined" :data-edge-dragging="edgeDragging || undefined" :style="{ '--window-left-track': `${sidebarWidth}px`, '--window-right-track': `${inspectorWidth}px` }">
    <TopToolbar :allow-save="activeRail === 'library' && hasActiveFilters && !relatedTag && !dedupActive && !homeMode && !activePluginPage" @save-search="openTagDialog('save')" ref="toolbarRef" :query="query" :kind-group="kindGroup" :inspector-open="showInspector" :mount-views="currentMountViews" :active-mount-view-key="effectiveMountViewKey" :sidebar-open="sidebarOpen" :grid-view="gridView" :grid-density="gridDensity" :grid-size="gridSize" :sort-by="sortBy" :selected-colors="selectedColors" :semantic-enabled="semanticEnabled" :settings-open="settingsOpen" :show-view-options="galleryStageVisible" @update:query="query = $event" @update:kind-group="kindGroup = $event" @update:semantic-enabled="semanticEnabled = $event" @search-submit="submitHybridSearch" @toggle-inspector="toggleInspector" @set-mount-view="setMountView" @toggle-sidebar="handleSidebarToggle" @update:grid-view="gridView = $event" @update:grid-density="gridDensity = $event" @update:grid-size="gridSize = $event" @update:sort-by="sortBy = $event" @toggle-color="toggleColor" @view-options-open="viewOptionsOpen = $event" @kind-menu-open="kindMenuOpen = $event" />
    <dialog id="asset-quick-view" ref="previewDialog" class="preview-dialog" aria-label="快速查看" tabindex="-1" @close="quickView=undefined" @keydown.stop="previewKey">
      <button class="icon-btn" aria-label="关闭预览" data-tooltip="关闭" @click="quickView=undefined"><IconSvg name="close" :size="16" /></button>
      <template v-if="quickView">
        <article v-if="!quickView.mediaUrl" class="preview-body">{{ previewBody }}</article>
        <template v-else-if="previewFamily(quickView.ext)==='model'">
          <ModelPreview v-if="modelStage.inspector!==quickView.mediaUrl" :key="quickView.mediaUrl" :item="quickView" />
        </template>
        <DocumentPreview v-else ref="slideView" :key="quickView.mediaUrl" :item="quickView" enlarged />
      </template>
    </dialog>
    <dialog ref="fileDialog" class="assetry-dialog file-editor" aria-label="编辑 Markdown" @cancel.prevent @keydown.stop>
      <textarea v-model="draft" autofocus aria-label="编辑正文" :readonly="savingFile" @keydown.meta.enter.prevent="saveFile" />
      <output v-if="saveError">{{ saveError }}</output>
      <footer><button class="btn" :disabled="savingFile" @click="editingFile=undefined">{{ editingFile?.content===draft ? '取消' : '放弃修改' }}</button><button class="btn btn-primary" :disabled="savingFile" @click="saveFile">保存</button></footer>
    </dialog>
    <PrimaryRail class="shell-rail" :active-section="activeRail" :home-active="homeMode && !isCrossLibrarySearch" :settings-open="settingsOpen" :pages="sidebarPluginEntries" :active-plugin-key="activePluginKey" @open-plugin-page="openPluginPage" :loading="loading" :has-notice-dot="!connected || Boolean(bridge.pendingPair) || Boolean(captureConflict && !captureConflictDismissed)" @select-section="selectRailSection" @go-home="goHomeFromRail" @refresh="refreshAll(false)" @open-settings="openSettings()" />
    <div class="island-panes" :class="{ 'is-settings': settingsOpen, 'is-home': homeMode && !settingsOpen && !isCrossLibrarySearch }" @transitionend="onPaneTransitionEnd">
      <SettingsModal v-if="settingsOpen" :open="settingsOpen" :initial-section="settingsSection" :mounts="bootstrap.mounts" :hub-data-dir="bootstrap.hubDataDir" :library-read-only="bootstrap.isReadOnly" :groups="groups" @close="closeSettings" @toast="showToast($event)" @changed="refreshAll()" @preferences-saved="preferencesSaved" />
      <template v-else-if="homeMode && !isCrossLibrarySearch">
        <div v-if="bridge.pendingPair" class="status-banner pairing-banner home-pairing-banner" role="alert"><IconSvg name="link" /><span><strong>{{ bridge.pendingPair.extensionName || '浏览器扩展' }}</strong> 请求连接 AsseTry<small>{{ bridge.pendingPair.origin || bridge.pendingPair.extensionId }}</small></span><button type="button" class="btn btn-primary" @click="resolvePairing(true)">允许配对</button><button type="button" class="btn btn-subtle" @click="resolvePairing(false)">拒绝</button></div>
        <AssetTreeHome class="home-tree-stage" :refresh-key="treeRefreshKey" :selected-item-id="primarySelectedId" :library-read-only="bootstrap.isReadOnly" @clear-selection="clearSelection" @select-asset="selectTreeAsset" @quick-look="openItem({ itemId: $event, action: 'quicklook' })" @open-asset="openItem({ itemId: $event, action: 'default' })" @show-all="selectScopeDirectional('all')" @toast="showToast($event)" />
        <div v-if="showInspector" class="edge-handle" data-edge="right" role="separator" aria-label="拖动调整检查器宽度" aria-orientation="vertical" tabindex="0" @pointerdown="startEdgeDrag('right', $event)" @keydown.arrow-left="inspectorWidth = Math.min(560, inspectorWidth + 8)" @keydown.arrow-right="inspectorWidth = Math.max(180, inspectorWidth - 8)" />
        <InspectorPanel :work-revision="workRevision" @work="workIds = [$event]" :related-tag="relatedTag" @reject-tag="changeTag('reject', relatedTag, $event)" :displayed="treeActive" :refresh-key="treeRefreshKey" v-if="showInspector && activeDetail" :item="activeDetail" :tags="activeDetail.tags" :all-tags="bootstrap.tags" :tag-catalog="bootstrap.catalog" :is-read-only="activeDetailReadOnly" :loading="loadingDetail" :mounts="bootstrap.mounts" :library-read-only="bootstrap.isReadOnly" :plugin-sections="inspectorPluginSections" :suppressed="pluginSlotSuppressed" :plugin-resize-heights="inspectorResizeHeights" class="pane-right" @close="inspectorEnabled = false" @update-meta="updateMeta" @toggle-tier="setTier([$event.itemId], $event.tier)" @add-tag="addTag([$event.itemId], $event.tag)" @remove-tag="removeTag" @open-item="openItem" @move="moveToMount([activeDetail.id], $event)" @edit="editFile" @copy-ref="copyRef" @delete-item="deleteItems([$event])" @jump-to-item="jumpToItem" @item-updated="itemUpdated" @toast="showToast($event)" @save-to-asset="saveToAsset" @plugin-section-open="inspectorPluginSectionOpen = $event" />
      </template>
      <template v-else>
      <aside v-if="sidebarOpen" class="pane-left"><SidebarNav :saved="preferences.smartViews" :catalog="bootstrap.catalog" :related-tag="relatedTag" :can-explore="!query.trim() && !dedupActive && !homeMode && !activePluginPage" @edit-tag="editSidebarTag" @explore="exploreTag" @open-search="openSearch" @edit-search="(v) => { tagDlgMode = ''; smartViewEdit = v }" @remove-search="saveSearches((preferences.smartViews ?? []).filter(v => v.id !== $event))" :active-section="activeRail" :duplicate-groups="duplicateGroups" :dedup-active="dedupActive" :cleanup-rules="cleanupRules" :active-cleanup-rule-id="activeCleanupRuleId" :selected-cleanup-rule-id="selectedCleanupRuleId" :counts="bootstrap.counts" :untagged-previews="bootstrap.untaggedPreviews ?? []" :mounts="bootstrap.mounts" :tags="bootstrap.tags" :platforms="preferences.collectionPlatforms" :active-scope="dedupActive ? 'all' : activeScope" :active-mount-uid="activeMountUid" :active-sub-path="activeSubPath" :active-platform="activePlatform" :active-tags="selectedTags" :tree-by-mount="treeByMount" :loading-tree-mounts="treeLoading" :connected="connected" :library-read-only="bootstrap.isReadOnly" :screenshot-range="screenshotRange" @select-scope="selectScopeDirectional" @select-platform="selectPlatformFromSidebar" @select-mount="selectMountDirectional" @expand-mount="expandMount" @open-add-mount="addMountOpen = true" @toggle-mount-capability="updateCapability" @rescan-mount="rescanMount" @remove-mount="removeMount" @relocate-mount="relocateMount" @rename-mount="renameMountTarget = $event" @edit-mount-props="propsMountTarget = $event" @dissolve-mount="dissolveMountTarget = $event" @toggle-global-tag="(tag) => { dedupActive = false; scopePinned = false; homeMode = false; activePluginPage = null; activeScope = 'all'; activeMountUid = ''; activeSubPath = ''; toggleTag(tag) }" @open-create-tag="smartViewEdit = null; tagDlgMode = 'create'; tagDlgInitial = ''" @rename-tag="(tag) => { smartViewEdit = null; tagDlgMode = 'rename'; tagDlgInitial = tag }" @delete-tag="openTagDialog('delete', $event)" @export-collections="exportCollections" @open-platform-manager="platformManagerOpen = true" @select-screenshot-range="applyScreenshotRange" @select-cleanup-rule="selectCleanupRule" @toggle-cleanup-rule-dot="toggleCleanupRuleDot" @open-create-cleanup-rule="ruleDlgMode = 'create'; ruleDlgInitial = null" @edit-cleanup-rule="(r) => { ruleDlgMode = 'edit'; ruleDlgInitial = r }" @delete-cleanup-rule="deleteCleanupRule" @open-screenshot-cleanup="openScreenshotCleanupFromRail" @open-dedup="openDedup" ><RediscoverStrip :visible="showRediscover" :refresh-key="revision" @select="jumpToItem($event)" @toast="showToast($event)" /></SidebarNav></aside>
      <div v-if="sidebarOpen" class="edge-handle edge-handle-left" data-edge="left" role="separator" aria-label="拖动调整侧栏宽度" aria-orientation="vertical" :aria-valuenow="sidebarWidth" :aria-valuemin="180" :aria-valuemax="360" tabindex="0" @pointerdown="startEdgeDrag('left', $event)" @dblclick="sidebarWidth = 260" @keydown.arrow-left="sidebarWidth = Math.max(180, sidebarWidth - 8)" @keydown.arrow-right="sidebarWidth = Math.min(360, sidebarWidth + 8)" />
    <main class="main-stage"><div v-if="!connected" class="status-banner is-warning"><IconSvg name="alert" /><span>未连接桌面端</span></div>
      <div v-if="captureConflict && !captureConflictDismissed" class="status-banner" role="alert"><IconSvg name="alert" /><span>{{ captureConflict.conflictMessage || '截屏接管遇到冲突，请到设置中处理' }}</span><button type="button" class="btn btn-primary" @click="openSettings('notch')">去处理</button><button type="button" class="btn btn-subtle" @click="captureConflictDismissed = true">关闭</button></div>
      <section v-if="corrupt.isActive" class="recovery-card" aria-labelledby="recovery-title"><div><IconSvg name="alert" /><span><h1 id="recovery-title">索引数据库需要恢复</h1><p v-if="corrupt.errorText">{{ corrupt.errorText }}</p><code v-if="corrupt.latestBackupPath">{{ corrupt.latestBackupPath }}</code></span></div><div><button type="button" class="btn btn-primary" :disabled="!corrupt.latestBackupPath" @click="recover('backup')">从最近备份恢复</button><button type="button" class="btn btn-subtle" @click="recover('readonly')">只读保护打开</button><button type="button" class="btn btn-subtle" @click="openSettings()">改选迁移目录</button></div></section>
      <div v-if="bridge.pendingPair" class="status-banner pairing-banner" role="alert"><IconSvg name="link" /><span><strong>{{ bridge.pendingPair.extensionName || '浏览器扩展' }}</strong> 请求连接 AsseTry<small>{{ bridge.pendingPair.origin || bridge.pendingPair.extensionId }}</small></span><button type="button" class="btn btn-primary" @click="resolvePairing(true)">允许配对</button><button type="button" class="btn btn-subtle" @click="resolvePairing(false)">拒绝</button></div>
      <Transition name="batch-bar"><BatchBar @work="workIds = [...selectedIds]" v-if="selectedIds.size > 1 && !pluginStageActive" :selected-count="selectedIds.size" :mounts="bootstrap.mounts" :can-undo-delete="bootstrap.canUndoDelete" :read-only="selectedReadOnly" :can-set-tier="canSetTier" @batch-add-tag="addTag([...selectedIds], $event)" @batch-set-tier="setTier([...selectedIds], $event)" @batch-move="moveToMount([...selectedIds], $event)" @batch-delete="deleteItems([...selectedIds])" @undo-delete="undoDelete" @clear-selection="clearSelection" /></Transition>
      <div class="main-stage-body" :data-direction="stageDirection">
      <DedupView v-if="dedupActive" :library-read-only="bootstrap.isReadOnly" :refresh-key="dedupRefreshKey" @toast="showToast($event)" @changed="refreshAll()" @empty="dedupActive = false; selectScope('all')" />
      <section v-else-if="pluginStageActive" class="plugin-page-stage"><PluginSlotHost v-if="activeMountView" :plugin-id="activeMountView.pluginId" :page-id="activeMountView.viewId" :page="activeMountView.page" :mount-uid="activeMountUid" :suppressed="pluginSlotSuppressed" flush class="plugin-page-host" /><PluginSlotHost v-else-if="activePluginPage" :plugin-id="activePluginPage.pluginId" :page-id="activePluginPage.pageId" :page="activePluginPage.page" :suppressed="pluginSlotSuppressed" flush class="plugin-page-host" /></section>
      <AssetTreeHome v-else-if="activeScope === 'assets' && viewMode === 'gallery' && !isCrossLibrarySearch" :refresh-key="treeRefreshKey" :selected-item-id="primarySelectedId" :library-read-only="bootstrap.isReadOnly" @clear-selection="clearSelection" @select-asset="selectTreeAsset" @quick-look="openItem({ itemId: $event, action: 'quicklook' })" @open-asset="openItem({ itemId: $event, action: 'default' })" @show-all="selectScopeDirectional('all')" @toast="showToast($event)" />
      <DocsWorkbench v-else-if="viewMode === 'docs'" ref="docsRef" :groups="groups" :selected-ids="selectedIds" :primary-selected-id="primarySelectedId" :active-detail="activeDetail" :active-mount="activeMount" :loading="loading" :library-read-only="bootstrap.isReadOnly" :mounts="bootstrap.mounts" @select-item="selectItem" @open-item="openItem({ itemId: $event, action: 'default' })" @context-menu="openContextMenu" @create-journal-today="openNote(true)" @open-create-note="openNote()" @toast="showToast($event)" @saved="refreshSearch" @navigate-item="navigateItem" @item-updated="itemUpdated" @derived-created="jumpToItem($event.uid)" />
      <CollectionsFeed v-else-if="viewMode === 'collections'" ref="feedRef" :groups="groups" :selected-ids="selectedIds" :primary-selected-id="primarySelectedId" :loading="loading" :loading-more="loadingMore" :library-read-only="bootstrap.isReadOnly" :layout-frozen="layoutFrozen" @select-item="selectItem" @open-item="openItem($event)" @context-menu="openContextMenu" @create-note="openNote()" @navigate-item="navigateItem" @near-bottom="loadMore" />
      <div v-else class="gallery-stage"><GalleryView ref="galleryRef" :groups="groups" :selected-ids="selectedIds" :primary-selected-id="primarySelectedId" :loading="loading" :loading-more="loadingMore" :connected="connected" :has-active-filters="hasActiveFilters" :is-assets-home="activeScope === 'assets'" :total-library-count="bootstrap.counts.all" :grid-view="gridView" :grid-density="gridDensity" :grid-size="gridSize" :layout-frozen="layoutFrozen" :drop-to-library="screenshotStage" @select-item="selectItem" @open-item="openItem({ itemId: $event, action: 'default' })" @context-menu="openContextMenu" @clear-filters="clearFilters" @view-all="selectScope('all')" @open-create-note="openNote()" @navigate-item="navigateItem" @near-bottom="loadMore" @thumb-priority="reportThumbPriority" @scroll-activity="refreshScheduler.markScroll()" /></div>
      </div>
      <div v-if="showInspector" class="edge-handle" data-edge="right" role="separator" aria-label="拖动调整检查器宽度" aria-orientation="vertical" tabindex="0" @pointerdown="startEdgeDrag('right', $event)" @keydown.arrow-left="inspectorWidth = Math.min(560, inspectorWidth + 8)" @keydown.arrow-right="inspectorWidth = Math.max(180, inspectorWidth - 8)" />
    </main>
    <InspectorPanel :work-revision="workRevision" @work="workIds = [$event]" :related-tag="relatedTag" @reject-tag="changeTag('reject', relatedTag, $event)" :displayed="treeActive" :refresh-key="treeRefreshKey" v-if="showInspector && activeDetail" :item="activeDetail" :tags="activeDetail.tags" :all-tags="bootstrap.tags" :tag-catalog="bootstrap.catalog" :is-read-only="activeDetailReadOnly" :loading="loadingDetail" :mounts="bootstrap.mounts" :library-read-only="bootstrap.isReadOnly" :plugin-sections="inspectorPluginSections" :suppressed="pluginSlotSuppressed" :plugin-resize-heights="inspectorResizeHeights" class="pane-right" @close="inspectorEnabled = false" @update-meta="updateMeta" @toggle-tier="setTier([$event.itemId], $event.tier)" @add-tag="addTag([$event.itemId], $event.tag)" @remove-tag="removeTag" @open-item="openItem" @move="moveToMount([activeDetail.id], $event)" @edit="editFile" @copy-ref="copyRef" @delete-item="deleteItems([$event])" @jump-to-item="jumpToItem" @item-updated="itemUpdated" @toast="showToast($event)" @save-to-asset="saveToAsset" @plugin-section-open="inspectorPluginSectionOpen = $event" />
      </template>
    </div>
    <ContextMenu :open="ctxMenu.open" :x="ctxMenu.x" :y="ctxMenu.y" :item="ctxMenuItem" :mounts="bootstrap.mounts" :read-only="ctxMenuReadOnly" :library-read-only="bootstrap.isReadOnly" @close="ctxMenu.open = false" @open-item="openItem" @copy-ref="(p) => void copyRef(p).then((ok) => { if (ok) showToast(p.kind === 'asset' ? '已复制资产' : '已复制') })" @toggle-tier="setTier([$event.itemId], $event.tier)" @move-to-mount="moveToMount([$event.itemId], $event.targetMountUid)" @delete-item="deleteItems([$event])" @save-to-asset="saveToAsset" />
    <ModalDialogs :add-mount-open="addMountOpen" :create-note-open="createNoteOpen" :delete-confirm="deleteConfirm" :mounts="bootstrap.mounts" :default-mount-uid="defaultWritableMountUid" :library-read-only="bootstrap.isReadOnly" :initial-journal="noteJournalInitial" @close-add-mount="addMountOpen = false" @submit-create-workspace="createWorkspace" @submit-add-mount="addMount" @close-create-note="createNoteOpen = false" @submit-create-note="createNote" @close-delete-confirm="deleteConfirm = null" @confirm-delete="deleteItems($event, true)" @toast="showToast($event)" />
    <MountDialogs :rename-mount="renameMountTarget" :props-mount="propsMountTarget" :dissolve-mount="dissolveMountTarget" :library-read-only="bootstrap.isReadOnly" @close-rename="renameMountTarget = null" @submit-rename="submitRenameMount" @close-props="propsMountTarget = null" @submit-props="submitMountProps" @close-dissolve="dissolveMountTarget = null" @confirm-dissolve="confirmDissolveMount" />
    <WorkDialog v-if="workIds.length" :ids="workIds" :read-only="bootstrap.isReadOnly" @close="workIds = []" @changed="workRevision++; refreshAll()" />
    <ScreenshotCleanupModal :open="screenshotCleanupOpen" :library-read-only="bootstrap.isReadOnly" :rule="selectedCleanupRule" @close="screenshotCleanupOpen = false" @toast="showToast($event)" @changed="refreshAll()" />
    <TagAndRuleDialogs :tags="activeTagList" :aliases="bootstrap.catalog?.aliases[tagDlgInitial]" :tag-mode="tagDlgMode" :tag-initial="tagDlgInitial" :smart-view-edit="smartViewEdit" :rule-mode="ruleDlgMode" :rule-initial="ruleDlgInitial" :library-read-only="bootstrap.isReadOnly" @close-tag="tagDlgMode = ''" @submit-tag="submitTagDialog" @close-smart-view="smartViewEdit = null" @save-smart-view="saveSmartViewRule" @close-rule="ruleDlgMode = ''" @submit-rule="submitCleanupRule" />
    <PlatformManagerModal :open="platformManagerOpen" :platforms="preferences.collectionPlatforms ?? []" :library-read-only="bootstrap.isReadOnly || !connected" @close="platformManagerOpen = false" @platforms-saved="onPlatformsSaved" @imported="refreshAll(false)" @toast="showToast($event)" />
    <div v-if="!hasActivePluginSlot" class="toast-stack" aria-live="polite"><TransitionGroup name="toast"><div v-for="entry in toastStack" :key="entry.id" class="toast-bar" role="status"><span>{{ entry.message }}</span><button v-if="entry.showUndo && bootstrap.canUndoDelete" type="button" class="toast-undo" @click="undoDelete(); dismissToast(entry.id)">撤回 ⌘Z</button><button v-if="entry.action === 'open-dedup'" type="button" class="toast-undo" @click="applyToastAction(entry)">查看去重</button><button type="button" class="toast-close" aria-label="关闭提示" data-tooltip="关闭提示" @click="dismissToast(entry.id)"><IconSvg name="close" :size="14" disable-motion /></button></div></TransitionGroup></div>
    <IconTooltipHost :overlay-active="hasActivePluginSlot" />
  </div>
</template>
<style scoped>
.preview-dialog { width: 90vw; height: 88vh; padding: 0; border: 0; border-radius: var(--ds-radius-lg); background: var(--ds-background-primary); }
.preview-dialog :deep(.model) { height: 100%; }
.preview-body { height: 100%; overflow: auto; white-space: pre-wrap; overflow-wrap: anywhere; padding: 48px; line-height: 1.65; user-select: text; }
.preview-dialog > .icon-btn { position: absolute; top: 6px; right: 8px; z-index: 1; }
.preview-dialog :deep(.tools) { padding-right: 44px; }
.app-shell { --window-bar-height: 48px; --window-header-height: 40px; --window-rail-width: 58px; position: relative; isolation: isolate; --window-edge-duration: var(--ds-duration-medium); --window-edge-easing: var(--ds-easing-decelerate); width: 100%; height: 100%; min-width: 0; min-height: 0; padding: 0 8px 8px 0; display: grid; grid-template-rows: auto minmax(0, 1fr); grid-template-columns: var(--window-rail-width) minmax(0, 1fr); background: transparent; overflow: hidden; }
.app-shell::before { content: ""; position: absolute; inset: 0 0 0 calc(var(--window-rail-width) - 8px); background: var(--ds-background-secondary); border-radius: 12px; box-shadow: inset 0 0 0 var(--ds-border-width) var(--ds-border-subtle); z-index: -1; }
.shell-rail { grid-row: 1 / -1; grid-column: 1; min-width: 0; min-height: 0; }
.island-panes { --window-left-width: 0px; --window-right-width: 0px; grid-row: 2; grid-column: 2; display: grid; grid-template-columns: var(--window-left-width) minmax(0, 1fr) var(--window-right-width); width: 100%; height: 100%; min-width: 0; min-height: 0; background: var(--ds-background-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: 8px; overflow: hidden; position: relative; transition: --window-left-width var(--window-edge-duration) var(--window-edge-easing), --window-right-width var(--window-edge-duration) var(--window-edge-easing); }
.app-shell[data-edge-dragging] .island-panes { transition: none; }
.island-panes.is-settings { grid-template-columns: minmax(0, 1fr); }
.island-panes.is-home { grid-template-columns: 0px minmax(0, 1fr) var(--window-right-width); }
.home-tree-stage { grid-column: 1 / 3; min-width: 0; min-height: 0; }
.app-shell[data-left-open] .island-panes { --window-left-width: var(--window-left-track); } .app-shell[data-right-open] .island-panes { --window-right-width: var(--window-right-track); }
.pane-left { grid-column: 1; min-width: 0; min-height: 0; overflow: hidden; border-right: var(--ds-border-width) solid var(--ds-border-subtle); }
.pane-right { grid-column: 3; min-width: 0; min-height: 0; overflow: hidden auto; border-left: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-background-primary); }
.main-stage { grid-column: 2; min-width: 0; min-height: 0; display: flex; flex-direction: column; background: var(--ds-background-primary); position: relative; }
.main-stage-body { flex: 1; min-height: 0; display: flex; flex-direction: column; position: relative; } .gallery-stage { flex: 1; min-height: 0; display: flex; flex-direction: column; }
.main-stage-body[data-direction='forward'] > * { animation: ds-enter-forward var(--ds-duration-medium) var(--ds-easing-snap); }
.main-stage-body[data-direction='back'] > * { animation: ds-enter-back var(--ds-duration-medium) var(--ds-easing-snap); }
@media (prefers-reduced-motion: reduce) { .island-panes { transition: none; } .main-stage-body[data-direction] > * { animation: none; } .edge-handle::after { transition: opacity var(--ds-duration-fast); scale: 1 1; } .batch-bar-enter-active, .batch-bar-leave-active { transition: opacity var(--ds-duration-fast); } .batch-bar-enter-from, .batch-bar-leave-to, .toast-enter-from { transform: none; } .toast-enter-active { transition: opacity var(--ds-duration-snap); } }
html[data-motion-paused='true'] .island-panes { transition: none; } html[data-motion-paused='true'] .main-stage-body[data-direction] > * { animation: none; }
.edge-handle { --handle-hit: 8px; --pill-height: 32px; position: absolute; top: var(--window-header-height); bottom: 0; width: var(--handle-hit); z-index: 30; touch-action: none; cursor: col-resize; --app-region: no-drag; -webkit-app-region: no-drag; }
.edge-handle[data-edge='left'] { left: calc(var(--window-left-track) - var(--handle-hit) / 2); } .edge-handle[data-edge='right'] { right: -4px; }
.edge-handle-left { --handle-hit: 12px; z-index: 40; }
.app-shell[data-edge-dragging] *, .app-shell[data-edge-dragging] { cursor: col-resize !important; user-select: none !important; }
.edge-handle::after { content: ''; position: absolute; left: 50%; top: clamp(calc(var(--pill-height) / 2 + 8px), var(--window-handle-y, 50%), calc(100% - var(--pill-height) / 2 - 8px)); translate: -50% -50%; width: 4px; height: var(--pill-height); background: var(--ds-surface-tertiary); border-radius: var(--ds-radius-full); opacity: 0; scale: 1 .6; transition: opacity var(--ds-duration-fast) var(--ds-easing-standard), scale var(--ds-duration-fast) var(--ds-easing-standard), background var(--ds-duration-fast) var(--ds-easing-standard); pointer-events: none; }
.edge-handle:hover::after, .edge-handle:focus-visible::after, .edge-handle:active::after { opacity: 1; scale: 1 1; background: var(--ds-accent); }
.edge-handle.edge-handle-left::after { content: none; }
.status-banner { display: flex; align-items: center; gap: 8px; padding: 8px 16px; background: var(--ds-gold-tint); border-bottom: var(--ds-border-width) solid var(--ds-gold-border); color: var(--ds-foreground-primary); font-size: var(--ds-text-mini); flex-shrink: 0; }
.status-banner > :deep(.icon-svg) { color: var(--ds-gold); flex-shrink: 0; } .status-banner > span:not(.icon-svg) { flex: 1; min-width: 0; }
.status-banner small { display: block; font-size: var(--ds-text-micro); opacity: .8; margin-top: 4px; }
.pairing-banner { background: var(--ds-accent-tint); border-color: var(--ds-accent-border); color: var(--ds-foreground-primary); }
.home-pairing-banner { grid-column: 1 / 4; min-width: 0; }
.pairing-banner > :deep(.icon-svg) { color: var(--ds-accent); } .pairing-banner .btn { font-size: var(--ds-text-mini); }
.recovery-card { margin: 16px 16px 0; padding: 24px; background: var(--ds-gold-tint); border: var(--ds-border-width) solid var(--ds-gold-border); border-radius: var(--ds-radius-xl); display: flex; flex-direction: column; gap: 16px; }
.recovery-card > div { display: flex; align-items: center; gap: 12px; } .recovery-card > div > :deep(.icon-svg) { color: var(--ds-gold); }
.recovery-card h1 { margin: 0; font-size: var(--ds-text-heading); font-weight: var(--ds-weight-bold); color: var(--ds-foreground-primary); }
.recovery-card p { margin: 4px 0; font-size: var(--ds-text-body); color: var(--ds-foreground-secondary); } .recovery-card code { display: block; font-size: var(--ds-text-mini); color: var(--ds-foreground-secondary); overflow-wrap: break-word; }
.recovery-card > div:last-child { flex-wrap: wrap; gap: 8px; } .recovery-card .btn { font-size: var(--ds-text-small); }
.toast-stack { position: fixed; top: calc(var(--window-bar-height, 48px) + 10px); left: 50%; transform: translateX(-50%); z-index: 200; display: flex; flex-direction: column; align-items: center; gap: 6px; max-width: min(460px, calc(100vw - 48px)); pointer-events: none; }
.toast-bar { pointer-events: auto; display: flex; align-items: center; gap: 8px; min-height: 30px; padding: 4px 6px 4px 12px; border-radius: 10px; border: var(--ds-border-width) solid var(--ds-border-subtle); background: color-mix(in srgb, var(--ds-background-elevated) 90%, transparent); backdrop-filter: blur(12px); -webkit-backdrop-filter: blur(12px); color: var(--ds-foreground-primary); font-size: var(--ds-text-small); line-height: 1.4; font-variant-numeric: tabular-nums; box-shadow: 0 2px 10px oklch(0% 0 0 / 0.06), 0 0 0 var(--ds-border-width) var(--ds-border-subtle); max-width: 100%; }
.toast-bar > span { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.toast-bar .toast-undo { color: var(--ds-foreground-primary); background: var(--ds-surface-primary); border-radius: var(--ds-radius-md); padding: 2px 8px; font-size: var(--ds-text-mini); white-space: nowrap; transition: background-color var(--ds-duration-fast) var(--ds-easing-standard); }
.toast-bar .toast-undo:hover { background: var(--ds-surface-secondary); }
.toast-bar .toast-close { width: 22px; height: 22px; min-width: 22px; min-height: 22px; padding: 0; display: inline-flex; align-items: center; justify-content: center; border-radius: var(--ds-radius-sm); background: transparent; color: var(--ds-foreground-tertiary); transition: color var(--ds-duration-fast) var(--ds-easing-standard), background-color var(--ds-duration-fast) var(--ds-easing-standard); }
.toast-bar .toast-close:hover { color: var(--ds-foreground-primary); background: var(--ds-surface-primary); }
.batch-bar-enter-active { transition: opacity var(--ds-duration-modal-in) var(--ds-easing-modal-in), transform var(--ds-duration-modal-in) var(--ds-easing-modal-in); }
.batch-bar-leave-active { transition: opacity var(--ds-duration-modal-out) var(--ds-easing-modal-out), transform var(--ds-duration-modal-out) var(--ds-easing-modal-out); }
.batch-bar-enter-from, .batch-bar-leave-to { opacity: 0; transform: translateY(-6px); }
.toast-enter-active { transition: transform var(--ds-duration-modal-in) var(--ds-easing-spring-ui), opacity var(--ds-duration-modal-in) var(--ds-easing-modal-in); }
.toast-leave-active { transition: opacity var(--ds-duration-modal-out) var(--ds-easing-modal-out), transform var(--ds-duration-modal-out) var(--ds-easing-modal-out); }
.toast-enter-from { opacity: 0; transform: translateY(-6px) scale(.98); } .toast-leave-to { opacity: 0; transform: translateY(-4px) scale(.98); }
html[data-motion-paused='true'] .batch-bar-enter-active, html[data-motion-paused='true'] .batch-bar-leave-active { transition: opacity var(--ds-duration-fast); }
html[data-motion-paused='true'] .batch-bar-enter-from, html[data-motion-paused='true'] .batch-bar-leave-to, html[data-motion-paused='true'] .toast-enter-from { transform: none; }
html[data-motion-paused='true'] .toast-enter-active { transition: opacity var(--ds-duration-snap); }
.plugin-page-stage { flex: 1; min-height: 0; display: flex; flex-direction: column; overflow: hidden; }
.plugin-page-host { flex: 1; min-height: 0; }
@media (max-width: 900px) { .recovery-card { margin: 8px; } }
.main-stage-body[data-direction] > :is(.feed-wrap,.gallery-stage) { animation: none; }
.file-editor { width: min(640px,80vw); padding: 16px; }
.file-editor textarea { width: 100%; height: 48vh; line-height: 1.6; }
.file-editor footer { display: flex; justify-content: flex-end; gap: 8px; }
</style>
