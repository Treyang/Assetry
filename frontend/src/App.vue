<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { assetryClient, EMPTY_BOOTSTRAP, isDesktopConnected } from './api/client'
import BatchBar from './components/BatchBar.vue'
import CollectionsFeed from './components/CollectionsFeed.vue'
import ContextMenu from './components/ContextMenu.vue'
import DocsWorkbench from './components/DocsWorkbench.vue'
import GalleryView from './components/GalleryView.vue'
import IconSvg from './components/IconSvg.vue'
import InspectorPanel from './components/InspectorPanel.vue'
import ModalDialogs, { type PendingDeleteConfirm } from './components/ModalDialogs.vue'
import SidebarNav from './components/SidebarNav.vue'
import TopToolbar from './components/TopToolbar.vue'
import type {
  BootstrapDTO,
  CopyRefKind,
  ExtCountDTO,
  ItemDetailDTO,
  ItemGroupDTO,
  KindGroup,
  MountCapability,
  MountDTO,
  OpenAction,
  ScopeType,
  SearchReq,
  SmartViewPreset,
  TagCountDTO,
  TreeNodeDTO,
} from './types/ipc'
import {
  copyToClipboard,
  isEditableElement,
  isMountWritable,
  kindGroupLabel,
  loadSmartViews,
  saveSmartViews,
} from './utils/format'
import { findNextSpatialItem, type SpatialDirection } from './utils/spatialNav'

const connected = ref(isDesktopConnected())
const bootstrap = ref<BootstrapDTO>({
  ...EMPTY_BOOTSTRAP,
  counts: { ...EMPTY_BOOTSTRAP.counts },
  mounts: [],
  tags: [],
})

// 导航与查询状态（首页默认直进「资产」页）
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

// 搜索结果状态
const loadingSearch = ref(false)
const groups = ref<ItemGroupDTO[]>([])
const total = ref(0)
const availableExts = ref<ExtCountDTO[]>([])
const topTags = ref<TagCountDTO[]>([])

// 目录树缓存（懒加载）
const treeByMount = reactive<Record<string, TreeNodeDTO[]>>({})
const loadingTreeMounts = reactive<Record<string, boolean>>({})

// 多选与检查器状态
const selectedIds = ref<Set<string>>(new Set())
const primarySelectedId = ref<string | null>(null)
const lastAnchorId = ref<string | null>(null)
const inspectorEnabled = ref(true)
const activeDetail = ref<ItemDetailDTO | null>(null)
const loadingDetail = ref(false)

// 本地持久化智能视图
const smartViews = ref<SmartViewPreset[]>(loadSmartViews())

// 弹窗与右键菜单状态
const addMountOpen = ref(false)
const createNoteOpen = ref(false)
const saveSmartViewOpen = ref(false)
const deleteConfirm = ref<PendingDeleteConfirm | null>(null)
const ctxMenu = reactive<{ open: boolean; itemId: string | null; x: number; y: number }>({
  open: false,
  itemId: null,
  x: 0,
  y: 0,
})

// Toast 提示
interface ToastState {
  message: string
  showUndo?: boolean
}
const toast = ref<ToastState | null>(null)
let toastTimer: number | null = null

// 组件 Refs
const toolbarRef = ref<InstanceType<typeof TopToolbar> | null>(null)
const galleryRef = ref<InstanceType<typeof GalleryView> | null>(null)
const docsRef = ref<InstanceType<typeof DocsWorkbench> | null>(null)
const feedRef = ref<InstanceType<typeof CollectionsFeed> | null>(null)

let searchSeq = 0
let detailSeq = 0
let searchDebounceTimer: number | null = null
let changedDebounceTimer: number | null = null

const activeMount = computed<MountDTO | null>(() => {
  if (activeScope.value !== 'mount' || !activeMountUid.value) return null
  return bootstrap.value.mounts.find((m) => m.uid === activeMountUid.value) ?? null
})

const isCrossLibrarySearch = computed(
  () =>
    !scopePinned.value &&
    (query.value.trim().length > 0 ||
      kindGroup.value !== '' ||
      selectedExts.value.length > 0 ||
      selectedTags.value.length > 0),
)

const activeViewMode = computed<'gallery' | 'docs' | 'collections'>(() => {
  if (!isCrossLibrarySearch.value) {
    if (activeScope.value === 'collections') return 'collections'
    if (activeScope.value === 'mount' && activeMount.value?.viewMode === 'docs') return 'docs'
  }
  return 'gallery'
})

const effectiveAssetsOnly = computed(() => activeScope.value === 'assets' || assetsOnly.value)

const scopeTitle = computed(() => {
  if (activeScope.value === 'mount' && activeMount.value) {
    return activeMount.value.name
  }
  switch (activeScope.value) {
    case 'collections':
      return '收藏夹'
    case 'untagged':
      return '未打标'
    case 'assets':
      return '资产'
    default:
      return assetsOnly.value ? '全部 · 精选' : '全部'
  }
})

const scopePillLabel = computed(() => {
  if (!scopePinned.value) return ''
  if (activeScope.value === 'mount' && activeMount.value) return activeMount.value.name
  if (activeScope.value === 'assets') return '资产'
  if (activeScope.value === 'collections') return '收藏夹'
  if (activeScope.value === 'untagged') return '未打标'
  return ''
})

const hasActiveFilters = computed(
  () =>
    query.value.trim().length > 0 ||
    kindGroup.value !== '' ||
    selectedExts.value.length > 0 ||
    selectedTags.value.length > 0 ||
    assetsOnly.value,
)

const smartViewSummary = computed(() => {
  const parts: string[] = []
  if (scopePinned.value && scopePillLabel.value) {
    parts.push(`范围：${scopePillLabel.value}`)
  } else {
    parts.push(assetsOnly.value ? '范围：全库精选' : '范围：全库')
  }
  if (query.value.trim()) parts.push(`关键词：「${query.value.trim()}」`)
  if (kindGroup.value) parts.push(`类型：${kindGroupLabel(kindGroup.value)}`)
  if (selectedExts.value.length > 0) parts.push(`格式：${selectedExts.value.join(' ')}`)
  if (selectedTags.value.length > 0) {
    parts.push(`标签：${selectedTags.value.map((t) => `#${t}`).join(' ')}`)
  }
  return parts.join(' · ')
})

const showInspector = computed(
  () =>
    inspectorEnabled.value &&
    selectedIds.value.size === 1 &&
    activeDetail.value !== null,
)

const activeDetailTags = computed(() => {
  if (!activeDetail.value) return []
  const match = groups.value.find((g) => g.cover.id === activeDetail.value?.id)
  return match?.tags ?? []
})

const activeDetailReadOnly = computed(() => {
  if (bootstrap.value.isReadOnly) return true
  if (!activeDetail.value) return true
  const mount = bootstrap.value.mounts.find((m) => m.uid === activeDetail.value?.mountUid)
  if (mount && mount.capability === 'read_only') return true
  return false
})

const ctxMenuItem = computed(() => {
  if (ctxMenu.itemId === null) return null
  return groups.value.find((g) => g.cover.id === ctxMenu.itemId)?.cover ?? null
})

const defaultWritableMountUid = computed(() => {
  if (activeMount.value && isMountWritable(activeMount.value)) {
    return activeMount.value.uid
  }
  return ''
})

function showToast(message: string, options?: { showUndo?: boolean; durationMs?: number }) {
  if (toastTimer !== null) {
    window.clearTimeout(toastTimer)
    toastTimer = null
  }
  toast.value = { message, showUndo: options?.showUndo }
  toastTimer = window.setTimeout(() => {
    toast.value = null
    toastTimer = null
  }, options?.durationMs ?? 3200)
}

function handleError(err: unknown, fallback = '操作失败') {
  const msg = err instanceof Error ? err.message : fallback
  showToast(msg)
}

function buildSearchReq(): SearchReq {
  const q = query.value.trim()
  const hasFilters =
    q.length > 0 ||
    kindGroup.value !== '' ||
    selectedExts.value.length > 0 ||
    selectedTags.value.length > 0

  let effectiveScope: ScopeType = activeScope.value
  let mountUid: string | undefined = activeScope.value === 'mount' ? activeMountUid.value : undefined

  // 默认全库搜索（含收藏夹）；仅在 scopePinned 为 true 时锁定当前局部范围
  if (hasFilters && !scopePinned.value) {
    effectiveScope = assetsOnly.value ? 'assets' : 'all'
    mountUid = undefined
  } else if (assetsOnly.value && effectiveScope !== 'collections') {
    effectiveScope = 'assets'
  }

  const req: SearchReq = {
    query: q,
    scope: effectiveScope,
    scopePinned: scopePinned.value,
  }
  if (mountUid) req.mountUid = mountUid
  if (mountUid && activeSubPath.value) req.relPath = activeSubPath.value
  if (effectiveScope === 'collections' && activePlatform.value) {
    req.platform = activePlatform.value
  }
  if (kindGroup.value) req.kindGroup = kindGroup.value
  if (selectedExts.value.length > 0) req.exts = [...selectedExts.value]
  if (selectedTags.value.length > 0) req.tags = [...selectedTags.value]
  return req
}

async function refreshBootstrap() {
  connected.value = isDesktopConnected()
  try {
    bootstrap.value = await assetryClient.getBootstrap()
  } catch (err) {
    handleError(err, '加载工作区状态失败')
  }
}

async function runSearch(options?: { silent?: boolean }) {
  const seq = ++searchSeq
  if (!options?.silent) {
    loadingSearch.value = true
  }
  // 切换查询条件时自动取消待确认删除态，避免误删
  if (!options?.silent && deleteConfirm.value) {
    deleteConfirm.value = null
  }
  try {
    const resp = await assetryClient.search(buildSearchReq())
    if (seq !== searchSeq) return
    groups.value = resp.groups
    total.value = resp.total
    availableExts.value = resp.availableExts
    topTags.value = resp.topTags
    syncSelectionWithGroups()
  } catch (err) {
    if (seq !== searchSeq) return
    handleError(err, '检索条目失败')
  } finally {
    if (seq === searchSeq) {
      loadingSearch.value = false
    }
  }
}

function scheduleSearch(delayMs = 150) {
  if (searchDebounceTimer !== null) {
    window.clearTimeout(searchDebounceTimer)
  }
  searchDebounceTimer = window.setTimeout(() => {
    searchDebounceTimer = null
    void runSearch()
  }, delayMs)
}

function syncSelectionWithGroups() {
  const visibleIdSet = new Set(groups.value.map((g) => g.cover.id))
  const next = new Set<string>()
  for (const id of selectedIds.value) {
    if (visibleIdSet.has(id)) next.add(id)
  }

  // 文档工作台模式下若无选中项，默认选中第一篇以便即时阅读编辑
  if (activeViewMode.value === 'docs' && next.size === 0 && groups.value.length > 0) {
    const firstId = groups.value[0].cover.id
    next.add(firstId)
    primarySelectedId.value = firstId
    lastAnchorId.value = firstId
    selectedIds.value = next
    void loadItemDetail(firstId)
    return
  }

  selectedIds.value = next
  if (next.size === 0) {
    primarySelectedId.value = null
    activeDetail.value = null
  } else if (primarySelectedId.value === null || !next.has(primarySelectedId.value)) {
    const firstRemaining = Array.from(next)[0]
    primarySelectedId.value = firstRemaining
    if (next.size === 1) {
      void loadItemDetail(firstRemaining)
    } else {
      activeDetail.value = null
    }
  } else if (next.size === 1) {
    void loadItemDetail(primarySelectedId.value)
  } else {
    activeDetail.value = null
  }
}

async function loadItemDetail(idOrUid: string) {
  if (!isDesktopConnected()) return
  const seq = ++detailSeq
  loadingDetail.value = true
  try {
    const detail = await assetryClient.getItem(idOrUid)
    if (seq !== detailSeq) return
    activeDetail.value = detail
  } catch (err) {
    if (seq !== detailSeq) return
    handleError(err, '读取条目详情失败')
  } finally {
    if (seq === detailSeq) {
      loadingDetail.value = false
    }
  }
}

async function refreshAll(silent = false) {
  await Promise.all([refreshBootstrap(), runSearch({ silent })])
  if (selectedIds.value.size === 1 && primarySelectedId.value !== null) {
    void loadItemDetail(primarySelectedId.value)
  }
}

// 导航与筛选处理
function handleSelectScope(scope: ScopeType) {
  activeScope.value = scope
  activeMountUid.value = ''
  activeSubPath.value = ''
  if (scope !== 'collections') {
    activePlatform.value = ''
  }
  if (scope === 'all' || scope === 'assets') {
    assetsOnly.value = false
    scopePinned.value = false
  } else {
    scopePinned.value = true
  }
  void runSearch()
}

function handleSelectMount(mountUid: string, subPath = '') {
  activeScope.value = 'mount'
  activeMountUid.value = mountUid
  activeSubPath.value = subPath
  activePlatform.value = ''
  scopePinned.value = true
  void runSearch()
}

async function handleExpandMount(mountUid: string) {
  if (loadingTreeMounts[mountUid]) return
  loadingTreeMounts[mountUid] = true
  try {
    treeByMount[mountUid] = await assetryClient.listTreeNodes(mountUid)
  } catch (err) {
    handleError(err, '读取子目录失败')
  } finally {
    loadingTreeMounts[mountUid] = false
  }
}

function handleToggleAssetsOnly() {
  if (activeScope.value === 'assets') {
    activeScope.value = 'all'
    assetsOnly.value = false
  } else if (activeScope.value === 'all') {
    activeScope.value = 'assets'
    assetsOnly.value = false
  } else {
    assetsOnly.value = !assetsOnly.value
  }
  void runSearch()
}

function handleClearScopePin() {
  scopePinned.value = false
  activeSubPath.value = ''
  void runSearch()
}

function handleClearSubPath() {
  activeSubPath.value = ''
  void runSearch()
}

function handleToggleExt(ext: string) {
  if (selectedExts.value.includes(ext)) {
    selectedExts.value = selectedExts.value.filter((e) => e !== ext)
  } else {
    selectedExts.value = [...selectedExts.value, ext]
  }
  void runSearch()
}

function handleToggleTag(tag: string) {
  if (selectedTags.value.includes(tag)) {
    selectedTags.value = selectedTags.value.filter((t) => t !== tag)
  } else {
    selectedTags.value = [...selectedTags.value, tag]
  }
  void runSearch()
}

function handleToggleGlobalTag(tag: string) {
  // 从侧栏点击扁平标签默认走跨目录全库筛选
  scopePinned.value = false
  handleToggleTag(tag)
}

function handleClearFilters() {
  query.value = ''
  kindGroup.value = ''
  selectedExts.value = []
  selectedTags.value = []
  assetsOnly.value = false
  activeSubPath.value = ''
  void runSearch()
}

watch(query, () => scheduleSearch(160))
watch(kindGroup, () => void runSearch())
watch(activePlatform, () => void runSearch())

// 多选交互（单选 / ⌘ 切换 / ⇧ 连选）
function handleSelectItem(itemId: string, ev: MouseEvent | KeyboardEvent) {
  ctxMenu.open = false
  const isToggle = ev.metaKey || ev.ctrlKey
  const isRange = ev.shiftKey

  if (isRange && lastAnchorId.value !== null) {
    const orderedIds = groups.value.map((g) => g.cover.id)
    const start = orderedIds.indexOf(lastAnchorId.value)
    const end = orderedIds.indexOf(itemId)
    if (start !== -1 && end !== -1) {
      const [lo, hi] = start < end ? [start, end] : [end, start]
      const next = isToggle ? new Set(selectedIds.value) : new Set<string>()
      for (let i = lo; i <= hi; i += 1) {
        next.add(orderedIds[i])
      }
      selectedIds.value = next
      primarySelectedId.value = itemId
      activeDetail.value = next.size === 1 ? activeDetail.value : null
      if (next.size === 1) void loadItemDetail(itemId)
      return
    }
  }

  if (isToggle) {
    const next = new Set(selectedIds.value)
    if (next.has(itemId)) {
      next.delete(itemId)
    } else {
      next.add(itemId)
    }
    selectedIds.value = next
    lastAnchorId.value = itemId
    if (next.size === 1) {
      const only = Array.from(next)[0]
      primarySelectedId.value = only
      void loadItemDetail(only)
    } else if (next.size === 0) {
      primarySelectedId.value = null
      activeDetail.value = null
    } else {
      primarySelectedId.value = itemId
      activeDetail.value = null
    }
    return
  }

  selectedIds.value = new Set([itemId])
  primarySelectedId.value = itemId
  lastAnchorId.value = itemId
  void loadItemDetail(itemId)
}

function clearSelection() {
  selectedIds.value = new Set()
  primarySelectedId.value = null
  lastAnchorId.value = null
  activeDetail.value = null
}

function selectAllVisible() {
  if (groups.value.length === 0) return
  const next = new Set(groups.value.map((g) => g.cover.id))
  selectedIds.value = next
  primarySelectedId.value = groups.value[0].cover.id
  lastAnchorId.value = groups.value[0].cover.id
  if (next.size === 1) {
    void loadItemDetail(groups.value[0].cover.id)
  } else {
    activeDetail.value = null
  }
}

// 业务操作（调用后端锁定 IPC）
async function handleOpenItem(payload: { itemId: string; action: OpenAction }) {
  try {
    await assetryClient.openItem(payload)
  } catch (err) {
    handleError(err, '打开文件失败')
  }
}

async function handleCopyRef(payload: { itemId: string; kind: CopyRefKind }) {
  try {
    const resp = await assetryClient.copyRef(payload)
    // 桌面端 Go 侧已通过 mygo.Clipboard 原子写入，无需在 WebView 二次覆盖；仅非桌面预览时回退浏览器剪贴板
    if (!isDesktopConnected() && resp?.text) {
      const ok = await copyToClipboard(resp.text)
      if (!ok) {
        showToast('浏览器剪贴板写入失败')
        return
      }
    }
    showToast(payload.kind === 'markdown' ? '已复制 Markdown 链接' : '已复制文件路径')
  } catch (err) {
    handleError(err, '复制引用失败')
  }
}

async function handleUpdateItemMeta(payload: { itemId: string; title?: string; note?: string }) {
  try {
    const updated = await assetryClient.updateItemMeta(payload)
    activeDetail.value = updated
    await runSearch({ silent: true })
    showToast('已保存修改')
  } catch (err) {
    handleError(err, '保存元信息失败')
  }
}

async function handleAddTag(itemIds: string[], tag: string) {
  try {
    const resp = await assetryClient.addTag({ itemIds, tag })
    showToast(resp.message || `已添加标签 #${tag}`)
    await refreshAll(true)
  } catch (err) {
    handleError(err, '添加标签失败')
  }
}

async function handleRemoveTag(payload: { itemId: string; tag: string }) {
  try {
    const resp = await assetryClient.removeTag(payload)
    showToast(resp.message || `已移除标签 #${payload.tag}`)
    await refreshAll(true)
  } catch (err) {
    handleError(err, '移除标签失败')
  }
}

async function handleSetTier(itemIds: string[], tier: 'asset' | 'source') {
  try {
    const resp = await assetryClient.setTier({ itemIds, tier })
    showToast(resp.message || (tier === 'asset' ? '已标为精选资产' : '已取消精选标记'))
    await refreshAll(true)
  } catch (err) {
    handleError(err, '切换精选状态失败')
  }
}

async function handleMoveToMount(itemIds: string[], targetMountUid: string) {
  try {
    const resp = await assetryClient.moveToMount({ itemIds, targetMountUid })
    showToast(resp.message || `已移动 ${resp.updated} 项`)
    await refreshAll(true)
  } catch (err) {
    handleError(err, '移动文件失败')
  }
}

async function requestDeleteItems(itemIds: string[], confirmed = false) {
  if (itemIds.length === 0) return
  try {
    const resp = await assetryClient.deleteItems({ itemIds, confirmed })
    bootstrap.value.canUndoDelete = resp.canUndo
    if (resp.outcome === 'needs_confirm') {
      deleteConfirm.value = {
        itemIds,
        pendingTitle: resp.pendingTitle,
        pendingCount: resp.pendingCount ?? itemIds.length,
        message: resp.message,
      }
      return
    }
    deleteConfirm.value = null
    if (resp.outcome === 'failed') {
      showToast(resp.message || '移入废纸篓失败')
      return
    }
    showToast(resp.message || '已移入废纸篓', { showUndo: resp.canUndo, durationMs: 4500 })
    await refreshAll(true)
  } catch (err) {
    deleteConfirm.value = null
    handleError(err, '移入废纸篓失败')
  }
}

async function handleUndoDelete() {
  try {
    const resp = await assetryClient.undoDelete()
    bootstrap.value.canUndoDelete = resp.canUndo
    if (resp.restored) {
      showToast(resp.title ? `已撤回恢复「${resp.title}」` : '已撤回最近删除')
      await refreshAll(true)
    } else {
      showToast('当前没有可撤回的删除记录')
    }
  } catch (err) {
    handleError(err, '撤回删除失败')
  }
}

async function handleCreateNote(payload: {
  mountUid?: string
  title: string
  body: string
  tags: string[]
  journalToday: boolean
}) {
  try {
    const created = await assetryClient.createNote({
      mountUid: payload.mountUid,
      title: payload.title,
      body: payload.body,
      tags: payload.tags.length > 0 ? payload.tags : undefined,
      journalToday: payload.journalToday || undefined,
    })
    createNoteOpen.value = false
    showToast(payload.journalToday ? '已打开今日日记' : `已创建「${created.title || '新笔记'}」`)
    await refreshAll(true)
    selectedIds.value = new Set([created.id])
    primarySelectedId.value = created.id
    activeDetail.value = created
  } catch (err) {
    handleError(err, '创建笔记失败')
  }
}

async function handleCreateJournalToday() {
  await handleCreateNote({
    mountUid: defaultWritableMountUid.value || undefined,
    title: '',
    body: '',
    tags: [],
    journalToday: true,
  })
}

async function handleJumpToSource(uid: string) {
  try {
    const sourceDetail = await assetryClient.getItem(uid)
    activeDetail.value = sourceDetail
    inspectorEnabled.value = true
    selectedIds.value = new Set([sourceDetail.id])
    primarySelectedId.value = sourceDetail.id
    showToast(`已定位到来源「${sourceDetail.title || sourceDetail.uid}」`)
  } catch (err) {
    handleError(err, '跳转到来源条目失败')
  }
}

// 挂载文件夹管理
async function handleCreateWorkspaceMount(payload: {
  name: string
  parentDir?: string
  capability: MountCapability
}) {
  try {
    const created = await assetryClient.createWorkspaceMount(payload)
    addMountOpen.value = false
    showToast(`已创建并挂载「${created.name}」`)
    await refreshBootstrap()
    handleSelectMount(created.uid)
  } catch (err) {
    handleError(err, '新建工作区文件夹失败')
  }
}

async function handleAddMount(payload: {
  path: string
  name?: string
  capability: MountCapability
}) {
  try {
    const added = await assetryClient.addMount(payload)
    addMountOpen.value = false
    showToast(`已挂载「${added.name}」`)
    await refreshBootstrap()
    handleSelectMount(added.uid)
  } catch (err) {
    handleError(err, '挂载文件夹失败')
  }
}

async function handleToggleMountCapability(mountUid: string, next: MountCapability) {
  try {
    const updated = await assetryClient.updateMountCapability(mountUid, next)
    showToast(`「${updated.name}」已设为${next === 'read_only' ? '只读' : '可写'}`)
    await refreshAll(true)
  } catch (err) {
    handleError(err, '切换目录权限失败')
  }
}

async function handleRescanMount(mountUid: string) {
  try {
    await assetryClient.rescanMount(mountUid)
    showToast('已触发目录重扫')
    delete treeByMount[mountUid]
    await refreshAll(true)
  } catch (err) {
    handleError(err, '重扫目录失败')
  }
}

async function handleRemoveMount(mountUid: string) {
  try {
    await assetryClient.removeMount(mountUid)
    if (activeMountUid.value === mountUid) {
      handleSelectScope('all')
    }
    delete treeByMount[mountUid]
    showToast('已移除文件夹挂载（原磁盘文件未改动）')
    await refreshAll(true)
  } catch (err) {
    handleError(err, '移除挂载失败')
  }
}

// 智能视图管理（localStorage 持久化）
function handleSaveSmartView(name: string) {
  const preset: SmartViewPreset = {
    id: `sv-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`,
    name,
    query: query.value.trim(),
    scope: assetsOnly.value && activeScope.value === 'all' ? 'assets' : activeScope.value,
    mountUid: activeScope.value === 'mount' ? activeMountUid.value : undefined,
    platform: activeScope.value === 'collections' ? activePlatform.value : undefined,
    kindGroup: kindGroup.value,
    exts: [...selectedExts.value],
    tags: [...selectedTags.value],
    scopePinned: scopePinned.value,
    createdAt: new Date().toISOString(),
  }
  smartViews.value = [preset, ...smartViews.value]
  saveSmartViews(smartViews.value)
  saveSmartViewOpen.value = false
  showToast(`已保存智能视图「${name}」`)
}

function handleApplySmartView(preset: SmartViewPreset) {
  if (preset.scope === 'assets') {
    activeScope.value = 'assets'
    assetsOnly.value = false
  } else {
    activeScope.value = preset.scope
    assetsOnly.value = false
  }
  activeMountUid.value = preset.mountUid ?? ''
  activeSubPath.value = ''
  activePlatform.value = preset.platform ?? ''
  query.value = preset.query ?? ''
  kindGroup.value = preset.kindGroup ?? ''
  selectedExts.value = [...(preset.exts ?? [])]
  selectedTags.value = [...(preset.tags ?? [])]
  scopePinned.value = Boolean(preset.scopePinned)
  void runSearch()
  showToast(`已切换至「${preset.name}」`)
}

function handleDeleteSmartView(id: string) {
  smartViews.value = smartViews.value.filter((s) => s.id !== id)
  saveSmartViews(smartViews.value)
}

// 右键菜单触发
function handleOpenContextMenu(payload: { itemId: string; x: number; y: number }) {
  if (!selectedIds.value.has(payload.itemId)) {
    selectedIds.value = new Set([payload.itemId])
    primarySelectedId.value = payload.itemId
    lastAnchorId.value = payload.itemId
    void loadItemDetail(payload.itemId)
  }
  ctxMenu.itemId = payload.itemId
  ctxMenu.x = payload.x
  ctxMenu.y = payload.y
  ctxMenu.open = true
}

// 完整键盘流（严格判断焦点是否在 INPUT/TEXTAREA）
function getActiveSpatialContainer(): HTMLElement | null {
  if (activeViewMode.value === 'docs') return docsRef.value?.getContainerEl() ?? null
  if (activeViewMode.value === 'collections') return feedRef.value?.getContainerEl() ?? null
  return galleryRef.value?.getContainerEl() ?? null
}

function focusItemInActiveView(itemId: string) {
  if (activeViewMode.value === 'docs') docsRef.value?.focusItem(itemId)
  else if (activeViewMode.value === 'collections') feedRef.value?.focusItem(itemId)
  else galleryRef.value?.focusItem(itemId)
}

function hasOpenModal(): boolean {
  return Boolean(
    addMountOpen.value || createNoteOpen.value || saveSmartViewOpen.value || deleteConfirm.value,
  )
}

function handleGlobalKeydown(ev: KeyboardEvent) {
  const mod = ev.metaKey || ev.ctrlKey
  const key = ev.key

  // ⌘F：随时聚焦搜索框
  if (mod && key.toLowerCase() === 'f') {
    ev.preventDefault()
    toolbarRef.value?.focusSearch()
    return
  }

  // Esc：关闭菜单 / 失焦输入框 / 清空多选
  if (key === 'Escape') {
    if (ctxMenu.open) {
      ctxMenu.open = false
      return
    }
    if (hasOpenModal()) {
      return
    }
    if (isEditableElement(document.activeElement)) {
      ;(document.activeElement as HTMLElement).blur()
      return
    }
    if (selectedIds.value.size > 0) {
      clearSelection()
    }
    return
  }

  // 弹窗开启或焦点在输入控件内时，绝不拦截非 ⌘F/Esc 快捷键
  if (hasOpenModal() || isEditableElement(document.activeElement)) {
    return
  }

  // ⌘Z：撤回最近一次删除
  if (mod && !ev.shiftKey && key.toLowerCase() === 'z') {
    if (bootstrap.value.canUndoDelete) {
      ev.preventDefault()
      void handleUndoDelete()
    }
    return
  }

  // ⌘A：全选当前视图可见条目
  if (mod && key.toLowerCase() === 'a') {
    ev.preventDefault()
    selectAllVisible()
    return
  }

  // ⌘Backspace：删除当前选中项
  if (mod && key === 'Backspace') {
    if (selectedIds.value.size > 0) {
      ev.preventDefault()
      void requestDeleteItems(Array.from(selectedIds.value), false)
    }
    return
  }

  // I：切换右侧检查器
  if (!mod && !ev.altKey && key.toLowerCase() === 'i') {
    ev.preventDefault()
    inspectorEnabled.value = !inspectorEnabled.value
    return
  }

  // Enter：默认 App 打开当前主选中项
  if (!mod && !ev.altKey && key === 'Enter') {
    if (primarySelectedId.value !== null) {
      ev.preventDefault()
      void handleOpenItem({ itemId: primarySelectedId.value, action: 'default' })
    }
    return
  }

  // Space：触发 Quick Look 预览
  if (!mod && !ev.altKey && key === ' ') {
    if (primarySelectedId.value !== null) {
      ev.preventDefault()
      void handleOpenItem({ itemId: primarySelectedId.value, action: 'quicklook' })
    }
    return
  }

  // ↑↓←→：基于真实视觉几何的 2D 空间导航（边界无候选时保留原生滚动）
  if (
    !mod &&
    !ev.altKey &&
    (key === 'ArrowUp' || key === 'ArrowDown' || key === 'ArrowLeft' || key === 'ArrowRight')
  ) {
    const container = getActiveSpatialContainer()
    if (!container) return
    const nextId = findNextSpatialItem(container, primarySelectedId.value, key as SpatialDirection)
    if (nextId !== null) {
      ev.preventDefault()
      selectedIds.value = new Set([nextId])
      primarySelectedId.value = nextId
      lastAnchorId.value = nextId
      void loadItemDetail(nextId)
      void nextTick(() => focusItemInActiveView(nextId))
    }
  }
}

// 桌面事件订阅（原生 OnFileDrop 由 Go 侧 vueWin.OnFileDrop 统一收容并推 assetry:changed，前端绝不重复收容）
let unsubChanged: (() => void) | null = null

onMounted(async () => {
  window.addEventListener('keydown', handleGlobalKeydown)

  unsubChanged = assetryClient.onAssetryChanged(() => {
    if (changedDebounceTimer !== null) {
      window.clearTimeout(changedDebounceTimer)
    }
    changedDebounceTimer = window.setTimeout(() => {
      changedDebounceTimer = null
      void refreshAll(true)
    }, 180)
  })

  await refreshAll(false)
})

onBeforeUnmount(() => {
  window.removeEventListener('keydown', handleGlobalKeydown)
  unsubChanged?.()
  if (searchDebounceTimer !== null) window.clearTimeout(searchDebounceTimer)
  if (changedDebounceTimer !== null) window.clearTimeout(changedDebounceTimer)
  if (toastTimer !== null) window.clearTimeout(toastTimer)
})
</script>

<template>
  <div class="app-shell">
    <!-- 左栏 220px：单棵文件夹树 + 空间入口 + 智能视图 + 默认折叠标签 -->
    <SidebarNav
      :counts="bootstrap.counts"
      :mounts="bootstrap.mounts"
      :tags="bootstrap.tags"
      :smart-views="smartViews"
      :active-scope="activeScope"
      :active-mount-uid="activeMountUid"
      :active-sub-path="activeSubPath"
      :active-tags="selectedTags"
      :tree-by-mount="treeByMount"
      :loading-tree-mounts="loadingTreeMounts"
      :connected="connected"
      @select-scope="handleSelectScope"
      @select-mount="handleSelectMount"
      @expand-mount="handleExpandMount"
      @open-add-mount="addMountOpen = true"
      @toggle-mount-capability="handleToggleMountCapability"
      @rescan-mount="handleRescanMount"
      @remove-mount="handleRemoveMount"
      @apply-smart-view="handleApplySmartView"
      @delete-smart-view="handleDeleteSmartView"
      @toggle-global-tag="handleToggleGlobalTag"
    />

    <!-- 中央主工作区 -->
    <main class="main-stage">
      <div v-if="!connected" class="disconnected-banner" role="status">
        <IconSvg name="alert" :size="14" />
        <span>当前处于独立浏览器预览态（未检测到桌面端 IPC），仅供布局核查，写操作已安全禁用。</span>
      </div>

      <TopToolbar
        ref="toolbarRef"
        :scope-title="scopeTitle"
        :total="total"
        :scope="activeScope"
        :assets-only="effectiveAssetsOnly"
        :query="query"
        :kind-group="kindGroup"
        :scope-pinned="scopePinned"
        :scope-pill-label="scopePillLabel"
        :active-sub-path="activeSubPath"
        :active-mount="activeMount"
        :selected-exts="selectedExts"
        :selected-tags="selectedTags"
        :available-exts="availableExts"
        :top-tags="topTags"
        :inspector-open="inspectorEnabled"
        :loading="loadingSearch"
        @update:query="query = $event"
        @update:kind-group="kindGroup = $event"
        @toggle-assets-only="handleToggleAssetsOnly"
        @clear-scope-pin="handleClearScopePin"
        @clear-sub-path="handleClearSubPath"
        @toggle-ext="handleToggleExt"
        @toggle-tag="handleToggleTag"
        @clear-filters="handleClearFilters"
        @open-save-smart-view="saveSmartViewOpen = true"
        @open-create-note="createNoteOpen = true"
        @refresh="refreshAll(false)"
        @toggle-inspector="inspectorEnabled = !inspectorEnabled"
      />

      <BatchBar
        v-if="selectedIds.size > 1"
        :selected-count="selectedIds.size"
        :mounts="bootstrap.mounts"
        :can-undo-delete="bootstrap.canUndoDelete"
        @batch-add-tag="handleAddTag(Array.from(selectedIds), $event)"
        @batch-set-tier="handleSetTier(Array.from(selectedIds), $event)"
        @batch-move="handleMoveToMount(Array.from(selectedIds), $event)"
        @batch-delete="requestDeleteItems(Array.from(selectedIds), false)"
        @undo-delete="handleUndoDelete"
        @clear-selection="clearSelection"
      />

      <!-- 自适应主内容视图：文档工作台 / 收藏夹帖子流 / 瀑布流画廊 -->
      <DocsWorkbench
        v-if="activeViewMode === 'docs'"
        ref="docsRef"
        :groups="groups"
        :selected-ids="selectedIds"
        :primary-selected-id="primarySelectedId"
        :active-detail="activeDetail"
        :active-mount="activeMount"
        :loading="loadingSearch"
        @select-item="handleSelectItem"
        @open-item="handleOpenItem({ itemId: $event, action: 'default' })"
        @context-menu="handleOpenContextMenu"
        @create-journal-today="handleCreateJournalToday"
        @open-create-note="createNoteOpen = true"
        @toast="showToast($event)"
        @saved="refreshAll(true)"
      />

      <CollectionsFeed
        v-else-if="activeViewMode === 'collections'"
        ref="feedRef"
        :groups="groups"
        :selected-ids="selectedIds"
        :primary-selected-id="primarySelectedId"
        :active-platform="activePlatform"
        :loading="loadingSearch"
        @update:platform="activePlatform = $event"
        @select-item="handleSelectItem"
        @open-item="handleOpenItem({ itemId: $event, action: 'default' })"
        @context-menu="handleOpenContextMenu"
      />

      <GalleryView
        v-else
        ref="galleryRef"
        :groups="groups"
        :selected-ids="selectedIds"
        :primary-selected-id="primarySelectedId"
        :loading="loadingSearch"
        :connected="connected"
        :has-active-filters="hasActiveFilters"
        :is-assets-home="activeScope === 'assets'"
        :total-library-count="bootstrap.counts.all"
        @select-item="handleSelectItem"
        @open-item="handleOpenItem({ itemId: $event, action: 'default' })"
        @context-menu="handleOpenContextMenu"
        @clear-filters="handleClearFilters"
        @view-all="handleSelectScope('all')"
        @open-create-note="createNoteOpen = true"
      />
    </main>

    <!-- 右侧检查器 300px：仅在选中单条且用户未关闭时滑出 -->
    <InspectorPanel
      v-if="showInspector && activeDetail"
      :item="activeDetail"
      :tags="activeDetailTags"
      :is-read-only="activeDetailReadOnly"
      :loading="loadingDetail"
      @close="inspectorEnabled = false"
      @update-meta="handleUpdateItemMeta"
      @toggle-tier="handleSetTier([$event.itemId], $event.tier)"
      @add-tag="handleAddTag([$event.itemId], $event.tag)"
      @remove-tag="handleRemoveTag"
      @open-item="handleOpenItem"
      @copy-ref="handleCopyRef"
      @delete-item="requestDeleteItems([$event], false)"
      @jump-to-source="handleJumpToSource"
      @toast="showToast($event)"
    />

    <!-- 右键上下文菜单 -->
    <ContextMenu
      :open="ctxMenu.open"
      :x="ctxMenu.x"
      :y="ctxMenu.y"
      :item="ctxMenuItem"
      :mounts="bootstrap.mounts"
      @close="ctxMenu.open = false"
      @open-item="handleOpenItem"
      @copy-ref="handleCopyRef"
      @toggle-tier="handleSetTier([$event.itemId], $event.tier)"
      @move-to-mount="handleMoveToMount([$event.itemId], $event.targetMountUid)"
      @delete-item="requestDeleteItems([$event], false)"
    />

    <!-- 原生 <dialog> 弹窗组 -->
    <ModalDialogs
      :add-mount-open="addMountOpen"
      :create-note-open="createNoteOpen"
      :save-smart-view-open="saveSmartViewOpen"
      :delete-confirm="deleteConfirm"
      :mounts="bootstrap.mounts"
      :default-mount-uid="defaultWritableMountUid"
      :smart-view-summary="smartViewSummary"
      @close-add-mount="addMountOpen = false"
      @submit-create-workspace="handleCreateWorkspaceMount"
      @submit-add-mount="handleAddMount"
      @close-create-note="createNoteOpen = false"
      @submit-create-note="handleCreateNote"
      @close-save-smart-view="saveSmartViewOpen = false"
      @submit-save-smart-view="handleSaveSmartView"
      @close-delete-confirm="deleteConfirm = null"
      @confirm-delete="requestDeleteItems($event, true)"
    />

    <!-- 底部非打扰 Toast（删除后提供快捷撤回） -->
    <Transition name="toast-fade">
      <div v-if="toast" class="toast-bar" role="status" aria-live="polite">
        <span>{{ toast.message }}</span>
        <button
          v-if="toast.showUndo && bootstrap.canUndoDelete"
          type="button"
          class="toast-undo-btn"
          @click="handleUndoDelete"
        >
          撤回 ⌘Z
        </button>
      </div>
    </Transition>
  </div>
</template>

<style scoped>
.app-shell {
  width: 100%;
  height: 100%;
  display: flex;
  min-width: 0;
  min-height: 0;
  overflow: hidden;
  background: var(--paper);
}

.main-stage {
  flex: 1;
  min-width: 0;
  min-height: 0;
  display: flex;
  flex-direction: column;
  background: var(--paper);
}

.disconnected-banner {
  flex-shrink: 0;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 16px;
  background: var(--warn-bg);
  border-bottom: 1px solid var(--warn-border);
  color: var(--warn);
  font-size: 12px;
}

.toast-bar {
  position: fixed;
  left: 50%;
  bottom: 20px;
  transform: translateX(-50%);
  z-index: 200;
  display: inline-flex;
  align-items: center;
  gap: 10px;
  padding: 8px 14px;
  border-radius: 999px;
  background: var(--toast-bg);
  color: var(--toast-fg);
  font-size: 12.5px;
  box-shadow: var(--shadow-lg);
}

.toast-undo-btn {
  padding: 2px 8px;
  border-radius: 999px;
  background: rgba(255, 255, 255, 0.16);
  color: #f3c4ae;
  font-size: 11.5px;
  font-weight: 560;
}

.toast-undo-btn:hover {
  background: rgba(255, 255, 255, 0.25);
}

.toast-fade-enter-active,
.toast-fade-leave-active {
  transition: opacity 160ms var(--ease), transform 160ms var(--ease);
}

.toast-fade-enter-from,
.toast-fade-leave-to {
  opacity: 0;
  transform: translate(-50%, 8px);
}
</style>
