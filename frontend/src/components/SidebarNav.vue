<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import type { TagCatalog, SmartView, CollectionPlatformDTO, CountsDTO, MountCapability, MountDTO, ScreenshotCleanupRuleDTO, ScreenshotRange, ScopeType, TagCountDTO, TreeNodeDTO } from '../types/ipc'
import { buildPlatformNavOptions } from '../utils/format'
import type { RailSection } from './PrimaryRail.vue'
import IconSvg from './IconSvg.vue'
import UnorganizedIcon from './UnorganizedIcon.vue'
import SidebarTreeBranch from './SidebarTreeBranch.vue'
import { ancestorPathsOf, findTreeNodeByPath } from '../utils/drawerTree'
import { CLOTHESLINE_STEP, layoutClotheslineSlots } from '../utils/clotheslineLayout'

const props = defineProps<{
  saved?: SmartView[]
  catalog?: TagCatalog
  relatedTag?: string
  canExplore?: boolean
  activeSection: RailSection; counts: CountsDTO; untaggedPreviews?: string[]; mounts: MountDTO[]; tags: TagCountDTO[]; platforms?: CollectionPlatformDTO[]
  activeScope: ScopeType; activeMountUid: string; activeSubPath: string; activePlatform: string; activeTags: string[]
  treeByMount: Record<string, TreeNodeDTO[]>; loadingTreeMounts: Record<string, boolean>
  connected: boolean; libraryReadOnly: boolean; screenshotRange?: ScreenshotRange
  // duplicateGroups 为精确 + 视觉重复总组数；0 时置灰不可点击。
  duplicateGroups?: number; dedupActive?: boolean
  cleanupRules?: ScreenshotCleanupRuleDTO[]; activeCleanupRuleId?: string; selectedCleanupRuleId?: string
}>()
const emit = defineEmits<{
  'edit-tag': [mode: 'aliases' | 'merge' | 'archive' | 'restore' | 'undo', tag: string]
  'explore': [tag: string]
  'open-search': [view: SmartView]
  'edit-search': [view: SmartView]
  'remove-search': [id: string]
  'select-scope': [scope: ScopeType]; 'select-platform': [platform: string]; 'select-mount': [mountUid: string, subPath?: string]
  'expand-mount': [mountUid: string]; 'open-add-mount': []; 'toggle-mount-capability': [mountUid: string, next: MountCapability]
  'rescan-mount': [mountUid: string]; 'remove-mount': [mountUid: string]; 'relocate-mount': [mountUid: string]
  'rename-mount': [mount: MountDTO]; 'edit-mount-props': [mount: MountDTO]; 'dissolve-mount': [mount: MountDTO]
  'toggle-global-tag': [tag: string]; 'open-create-tag': []; 'rename-tag': [tag: string]; 'delete-tag': [tag: string]
  'export-collections': []; 'open-platform-manager': []
  'select-screenshot-range': [range: ScreenshotRange]; 'open-screenshot-cleanup': []
  'select-cleanup-rule': [rule: ScreenshotCleanupRuleDTO]; 'toggle-cleanup-rule-dot': [ruleId: string]
  'open-create-cleanup-rule': []; 'edit-cleanup-rule': [rule: ScreenshotCleanupRuleDTO]; 'delete-cleanup-rule': [rule: ScreenshotCleanupRuleDTO]
  'open-dedup': []
}>()

const expanded = reactive<Record<string, boolean>>({}), expandedPaths = reactive<Record<string, boolean>>({})
const menuUid = ref(''), menuTag = ref(''), menuRuleId = ref(''), menuPos = ref<Record<string, string>>({}), menuRef = ref<HTMLElement | null>(null)
const bodyRef = ref<HTMLElement | null>(null), fadeActive = ref(false), fadeStart = ref('0px'), fadeEnd = ref('0px')
const unorgStripRef = ref<HTMLElement | null>(null), unorgStripWidth = ref(236)
const archiveOpen = ref(false), tagsOpen = ref(true)
const visibleTags = computed(() => props.tags.filter(t => !props.catalog?.archived[t.tag]))
const archivedTags = computed(() => props.tags.filter(t => props.catalog?.archived[t.tag]))
const ruleSummary = (v: SmartView) => {
  const parts: string[] = []
  if (v.tags?.length) parts.push(`含 ${v.tags.map(t => '#' + t).join(' ')}`)
  if (v.tagsAny?.length) parts.push(`任一 ${v.tagsAny.map(t => '#' + t).join('/')}`)
  if (v.tagsNot?.length) parts.push(`排除 ${v.tagsNot.map(t => '#' + t).join(' ')}`)
  return parts.join(' · ')
}
const visibleMounts = computed(() => props.mounts.filter((m) => m.kind !== 'system_collections' && !m.hidden))
const screenshotRanges: { value: ScreenshotRange; label: string; icon: 'camera' | 'calendar' }[] = [
  { value: 'all', label: '全部截屏', icon: 'camera' },
  { value: 'today', label: '今天', icon: 'calendar' },
  { value: 'week', label: '本周', icon: 'calendar' },
]
const cleanupRulesList = computed(() => props.cleanupRules ?? [])
const hasDuplicates = computed(() => (props.duplicateGroups ?? 0) > 0)
const activeMenuMount = computed(() => menuUid.value ? visibleMounts.value.find((m) => m.uid === menuUid.value) ?? null : null)
const activeMenuRule = computed(() => menuRuleId.value ? cleanupRulesList.value.find((r) => r.id === menuRuleId.value) ?? null : null)
const unorganizedSlots = computed(() => layoutClotheslineSlots(props.untaggedPreviews ?? [], unorgStripWidth.value))
const unorganizedCountLabel = computed(() => (props.counts.untagged ?? 0).toLocaleString('en-US'))
const thumbStyle = (slot: ReturnType<typeof layoutClotheslineSlots>[number]) => ({
  '--offset': slot.offset,
  '--step': `${CLOTHESLINE_STEP}px`,
  '--tilt': `${slot.tiltDeg}deg`,
  '--gust': `${slot.gustDeg}deg`,
  '--hang-y': `${slot.sagPx}px`,
  '--sway-dur': `${slot.swayDurSec}s`,
  '--sway-delay': `${slot.swayDelaySec}s`,
  zIndex: slot.zIndex,
})
function placeMenu(ev: MouseEvent, menuH = 120) {
  const btn = ev.currentTarget as HTMLElement | null
  const r = btn?.getBoundingClientRect()
  if (r) {
    const menuW = 136
    const leftRight = r.right + 6
    const left = leftRight + menuW <= window.innerWidth - 8 ? leftRight : Math.max(8, r.left - menuW - 6)
    const top = Math.min(window.innerHeight - menuH, Math.max(8, r.top - 4))
    menuPos.value = { top: `${Math.round(top)}px`, left: `${Math.round(left)}px` }
  }
}
const closeAllMenus = () => { menuUid.value = ''; menuTag.value = ''; menuRuleId.value = '' }
function openMountMenu(m: MountDTO, ev: MouseEvent) {
  if (menuUid.value === m.uid) { closeAllMenus(); return }
  closeAllMenus(); placeMenu(ev, 164); menuUid.value = m.uid
}
function openTagMenu(tag: string, ev: MouseEvent) {
  if (menuTag.value === tag) { closeAllMenus(); return }
  closeAllMenus(); placeMenu(ev, 208); menuTag.value = tag
}
function openRuleMenu(rule: ScreenshotCleanupRuleDTO, ev: MouseEvent) {
  if (menuRuleId.value === rule.id) { closeAllMenus(); return }
  closeAllMenus(); placeMenu(ev, 96); menuRuleId.value = rule.id
}
const closeMountMenu = closeAllMenus
const onMenuOutsideDown = (e: PointerEvent) => {
  if (!menuUid.value && !menuTag.value && !menuRuleId.value) return
  const t = e.target as Node | null
  if (t && menuRef.value?.contains(t)) return
  if (t instanceof Element && t.closest('.row-action')) return
  closeAllMenus()
}
const onMenuKeydown = (e: KeyboardEvent) => { if ((menuUid.value || menuTag.value || menuRuleId.value) && e.key === 'Escape') { e.stopPropagation(); closeAllMenus() } }
const platformNavOptions = computed(() => buildPlatformNavOptions(props.platforms))
const panelTitle = computed(() => ({ library: '资产库', collections: '收藏夹', screenshots: '截屏', extensions: '扩展' }[props.activeSection]))

function onMountRowClick(uid: string) {
  if (props.activeScope === 'mount' && props.activeMountUid === uid && !props.activeSubPath) {
    expanded[uid] = !expanded[uid]; if (expanded[uid]) emit('expand-mount', uid)
    void nextTick(updateScrollFade); return
  }
  expanded[uid] = true; emit('expand-mount', uid); emit('select-mount', uid)
  void nextTick(updateScrollFade)
}
function isNodeExpanded(mountUid: string, node: TreeNodeDTO) {
  return Boolean(expandedPaths[`${mountUid}:${node.path}`])
}
function revealVertically(target: HTMLElement | null) {
  const scroller = bodyRef.value
  if (!scroller || !target) return
  const r = target.getBoundingClientRect(), b = scroller.getBoundingClientRect()
  let top = scroller.scrollTop
  if (r.bottom > b.bottom - 20) top += r.bottom - (b.bottom - 20)
  else if (r.top < b.top + 20) top -= (b.top + 20) - r.top
  if (top !== scroller.scrollTop) {
    const smooth = window.matchMedia('(prefers-reduced-motion: reduce)').matches || document.documentElement.dataset.motionPaused === 'true'
    scroller.scrollTo({ top, behavior: smooth ? 'auto' : 'smooth' })
  }
  void nextTick(updateScrollFade)
}
function onSubNodeClick(mountUid: string, node: TreeNodeDTO, ev?: MouseEvent | KeyboardEvent) {
  const key = `${mountUid}:${node.path}`, isCurrent = props.activeScope === 'mount' && props.activeMountUid === mountUid && props.activeSubPath === node.path
  if (node.children.length) expandedPaths[key] = isCurrent ? !expandedPaths[key] : true
  emit('select-mount', mountUid, node.path)
  const row = ev?.currentTarget instanceof HTMLElement ? ev.currentTarget : null
  if (row) void nextTick(() => revealVertically(row))
}
function visibleDirectoryRows(): HTMLElement[] {
  if (!bodyRef.value) return []
  return [...bodyRef.value.querySelectorAll<HTMLElement>('.section-body .row-main, .section-body .sub-row')].filter(el => el.getClientRects().length > 0)
}
function focusTreeRow(el: HTMLElement | null | undefined) {
  if (!el) return
  el.focus({ preventScroll: true })
  revealVertically(el)
}
function onTreeKeydown(ev: KeyboardEvent, mountUid: string, node: TreeNodeDTO) {
  if (ev.isComposing || ev.keyCode === 229 || ev.metaKey || ev.ctrlKey || ev.altKey) return
  if (ev.key !== 'ArrowDown' && ev.key !== 'ArrowUp' && ev.key !== 'ArrowLeft' && ev.key !== 'ArrowRight') return
  const row = ev.currentTarget instanceof HTMLElement ? ev.currentTarget : null
  if (!row || !bodyRef.value) return
  ev.preventDefault()
  const key = `${mountUid}:${node.path}`, hasChildren = node.children.length > 0
  if (ev.key === 'ArrowRight') {
    if (hasChildren && !expandedPaths[key]) { expandedPaths[key] = true; void nextTick(updateScrollFade); return }
    if (hasChildren) {
      const rows = visibleDirectoryRows(), next = rows[rows.indexOf(row) + 1]
      if (next?.classList.contains('sub-row')) focusTreeRow(next)
    }
    return
  }
  if (ev.key === 'ArrowLeft') {
    if (hasChildren && expandedPaths[key]) { expandedPaths[key] = false; void nextTick(updateScrollFade); return }
    const parentPath = node.path.includes('/') ? node.path.slice(0, node.path.lastIndexOf('/')) : ''
    const prev = parentPath
      ? [...bodyRef.value.querySelectorAll<HTMLElement>('.section-body .sub-row')].find(el => (el.getAttribute('title') || '') === parentPath)
      : row.closest('.mount-wrap')?.querySelector<HTMLElement>(':scope > .mount-row .row-main')
    focusTreeRow(prev)
    return
  }
  const rows = visibleDirectoryRows(), i = rows.indexOf(row)
  const target = rows[ev.key === 'ArrowDown' ? Math.min(rows.length - 1, i + 1) : Math.max(0, i - 1)]
  focusTreeRow(target)
}
// 外部路由/前进后退/搜索跳转选中深层目录时，自动展开该挂载与祖先链，并补齐尚未加载的目录树。
function ensureActiveSubtreeVisible(mountUid: string, subPath: string) {
  if (!mountUid) return
  expanded[mountUid] = true
  if (!props.treeByMount[mountUid]) {
    if (!props.loadingTreeMounts[mountUid]) emit('expand-mount', mountUid)
    return
  }
  for (const anc of ancestorPathsOf(subPath)) {
    if (findTreeNodeByPath(props.treeByMount[mountUid], anc)) expandedPaths[`${mountUid}:${anc}`] = true
  }
  void nextTick(updateScrollFade)
}
watch(() => [props.activeSection, props.activeScope, props.activeMountUid, props.activeSubPath] as const, () => {
  if (props.activeSection === 'library' && props.activeScope === 'mount' && props.activeMountUid) {
    ensureActiveSubtreeVisible(props.activeMountUid, props.activeSubPath)
  }
}, { immediate: true })
watch(() => props.activeMountUid ? props.treeByMount[props.activeMountUid] : undefined, (nodes) => {
  if (nodes && props.activeScope === 'mount' && props.activeMountUid) ensureActiveSubtreeVisible(props.activeMountUid, props.activeSubPath)
})
function updateScrollFade() {
  const el = bodyRef.value; if (!el) return
  fadeActive.value = el.scrollHeight > el.clientHeight + 1
  fadeStart.value = el.scrollTop > 8 ? '20px' : '0px'
  fadeEnd.value = el.scrollHeight - el.scrollTop - el.clientHeight > 8 ? '20px' : '0px'
}
let fadeObserver: ResizeObserver | null = null
let stripObserver: ResizeObserver | null = null
function syncStripWidth() {
  const w = unorgStripRef.value?.clientWidth ?? 0
  if (w > 0) unorgStripWidth.value = w
}
watch(unorgStripRef, (el) => {
  stripObserver?.disconnect()
  if (el && typeof ResizeObserver !== 'undefined') {
    stripObserver = new ResizeObserver(syncStripWidth)
    stripObserver.observe(el)
    syncStripWidth()
  }
})
onMounted(() => {
  fadeObserver = new ResizeObserver(updateScrollFade)
  if (bodyRef.value) fadeObserver.observe(bodyRef.value)
  syncStripWidth()
  void nextTick(updateScrollFade)
  window.addEventListener('pointerdown', onMenuOutsideDown, true)
  window.addEventListener('keydown', onMenuKeydown, true)
})
onBeforeUnmount(() => {
  fadeObserver?.disconnect()
  stripObserver?.disconnect()
  window.removeEventListener('pointerdown', onMenuOutsideDown, true)
  window.removeEventListener('keydown', onMenuKeydown, true)
})
</script>
<template>
  <aside v-if="activeSection !== 'extensions'" class="sidebar" :aria-label="`${panelTitle}次级导航`">
    <div class="panel-head">
      <span class="panel-title">{{ panelTitle }}</span>
      <div class="panel-head-actions">
        <template v-if="activeSection === 'collections'">
          <button type="button" class="section-add-btn" aria-label="平台与收藏导入" data-tooltip="平台与收藏导入" @click="emit('open-platform-manager')"><IconSvg name="sliders" :size="15" /></button>
          <button type="button" class="section-add-btn" aria-label="导出 Markdown" data-tooltip="导出 Markdown" @click="emit('export-collections')"><IconSvg name="download" :size="15" /></button>
        </template>
      </div>
    </div>
    <div ref="bodyRef" class="sidebar-body scroller" data-scroll-fade :data-fade-active="fadeActive ? 'on' : 'off'" :style="{ '--sf-start': fadeStart, '--sf-end': fadeEnd }" @scroll.passive="updateScrollFade">
      <template v-if="activeSection === 'library'">
        <nav class="nav-group" aria-label="空间">
          <button type="button" class="nav-row" :class="{ 'is-active': activeScope === 'all' && !activeTags.length }" @click="emit('select-scope', 'all')">
            <IconSvg name="all" :size="16" /><span class="row-label">全部</span><span class="row-count">{{ counts.all }}</span>
          </button>
          <button type="button" class="unorganized-card" :class="{ 'is-active': activeScope === 'untagged' }" @click="emit('select-scope', 'untagged')">
            <div class="unorg-head">
              <UnorganizedIcon :size="16" class="unorg-icon" />
              <span class="unorg-label">未整理</span>
              <span class="unorg-count">{{ unorganizedCountLabel }}</span>
            </div>
            <div v-if="unorganizedSlots.length" ref="unorgStripRef" class="unorg-strip" aria-hidden="true">
              <svg class="unorg-cord" viewBox="0 0 220 20" preserveAspectRatio="none">
                <defs>
                  <linearGradient id="unorg-cord-silver" x1="0" y1="0" x2="1" y2="0">
                    <stop offset="0%" stop-color="#c3c8d1" />
                    <stop offset="28%" stop-color="#dde1e8" />
                    <stop offset="50%" stop-color="#eef1f6" />
                    <stop offset="72%" stop-color="#d5dae2" />
                    <stop offset="100%" stop-color="#bcc2cc" />
                  </linearGradient>
                </defs>
                <path class="cord-shadow" d="M0 5.1 Q110 12.1 220 5.1" />
                <path class="cord-base" d="M0 4.5 Q110 11.5 220 4.5" stroke="url(#unorg-cord-silver)" />
                <path class="cord-sheen" d="M0 4.05 Q110 11.05 220 4.05" />
              </svg>
              <span v-for="(slot, idx) in unorganizedSlots" :key="slot.key" class="unorg-hang" :style="thumbStyle(slot)">
                <svg class="unorg-clip" viewBox="0 0 18 28" aria-hidden="true">
                  <defs>
                    <linearGradient :id="`wood-front-${idx}`" x1="0" y1="0" x2="1" y2="0">
                      <stop offset="0%" stop-color="#ddb689" />
                      <stop offset="48%" stop-color="#cea476" />
                      <stop offset="84%" stop-color="#b88c5c" />
                      <stop offset="100%" stop-color="#9b7247" />
                    </linearGradient>
                    <linearGradient :id="`wood-top-${idx}`" x1="0" y1="0" x2="1" y2="1">
                      <stop offset="0%" stop-color="#e3c198" />
                      <stop offset="100%" stop-color="#cea476" />
                    </linearGradient>
                    <linearGradient :id="`wood-back-${idx}`" x1="0" y1="0" x2="1" y2="1">
                      <stop offset="0%" stop-color="#b38859" />
                      <stop offset="100%" stop-color="#89623a" />
                    </linearGradient>
                    <linearGradient :id="`brass-coil-${idx}`" x1="0" y1="0" x2="0" y2="1">
                      <stop offset="0%" stop-color="#fae4a2" />
                      <stop offset="42%" stop-color="#c09142" />
                      <stop offset="78%" stop-color="#69461a" />
                      <stop offset="100%" stop-color="#8c6327" />
                    </linearGradient>
                  </defs>
                  <!-- 后片深木色颌面：拉开前后层次与真实厚度 -->
                  <path d="M4.2 2.4 L7.6 1.2 L9.0 10.6 L8.4 15.8 L9.4 24.4 L6.4 25.4 L4.6 15.8 L5.0 10.6 Z" :fill="`url(#wood-back-${idx})`" />
                  <!-- 弹簧下方内凹暗影，突出金属圈与木夹的立体咬合 -->
                  <ellipse cx="8.6" cy="14.2" rx="4.2" ry="1.8" fill="#5c3f21" opacity="0.46" />
                  <!-- 前片参考木色夹身（基准 #cea476）：顶沿斜切、中段收腰、下端紧夹相片 -->
                  <path d="M6.8 1.5 L12.9 2.3 L12.2 11.2 L12.8 15.9 L12.3 25.4 L7.6 26.2 L6.7 16.0 L7.3 11.2 Z" :fill="`url(#wood-front-${idx})`" stroke="#8a633b" stroke-width="0.6" stroke-linejoin="round" />
                  <!-- 顶沿受光斜切面 -->
                  <path d="M6.8 1.5 L12.9 2.3 L12.1 4.2 L7.2 3.5 Z" :fill="`url(#wood-top-${idx})`" opacity="0.92" />
                  <!-- 右侧暗棱与细密木纹 -->
                  <path d="M11.5 2.2 L12.9 2.3 L12.2 11.2 L12.8 15.9 L12.3 25.4 L10.7 25.7 L11.1 15.9 L10.8 11.2 Z" fill="#89623a" opacity="0.38" />
                  <path d="M8.3 4.0 L8.1 10.5 M9.6 4.4 L9.4 10.4 M8.8 17.0 L8.6 24.4 M10.0 17.2 L9.8 24.2" stroke="#8f673e" stroke-width="0.5" opacity="0.36" stroke-linecap="round" />
                  <!-- 左侧高光木棱 -->
                  <path d="M7.5 3.6 L7.8 10.8 M7.3 16.4 L8.1 25.2" stroke="#eed1ad" stroke-width="0.55" opacity="0.52" stroke-linecap="round" />
                  <!-- 中段斜槽与黄铜双圈螺旋弹簧 -->
                  <path d="M7.4 15.3 L12.1 13.7" stroke="#5c3f21" stroke-width="0.95" stroke-linecap="round" opacity="0.72" />
                  <ellipse cx="8.0" cy="12.0" rx="4.0" ry="1.85" fill="none" :stroke="`url(#brass-coil-${idx})`" stroke-width="1.5" />
                  <ellipse cx="8.1" cy="13.5" rx="4.0" ry="1.7" fill="none" :stroke="`url(#brass-coil-${idx})`" stroke-width="1.35" />
                  <!-- 向上抱住前片木身的黄铜压臂高光与背影 -->
                  <path d="M9.6 11.6 C9.7 8.8 9.5 7.1 9.0 5.4" fill="none" stroke="#5c3f21" stroke-width="1.55" stroke-linecap="round" opacity="0.45" transform="translate(0.5, 0.5)" />
                  <path d="M9.6 11.6 C9.7 8.8 9.5 7.1 9.0 5.4" fill="none" stroke="#f8df9c" stroke-width="1.25" stroke-linecap="round" />
                </svg>
                <img :src="slot.src" alt="" class="unorg-thumb" draggable="false" decoding="async" />
              </span>
            </div>
          </button>
          <button type="button" class="nav-row dedup-row" :class="{ 'is-active': dedupActive, 'is-ready': hasDuplicates, 'is-empty': !hasDuplicates }" :disabled="!hasDuplicates && !dedupActive" @click="hasDuplicates && emit('open-dedup')">
            <IconSvg name="copy" :size="16" /><span class="row-label">去重</span>
            <span v-if="hasDuplicates" class="row-count dedup-count">{{ duplicateGroups }}</span>
          </button>
        </nav>
        <section class="nav-section" aria-label="文件夹">
          <div class="section-head">
            <span class="section-label">文件夹</span>
            <button type="button" class="section-add-btn" aria-label="添加文件夹" data-tooltip="添加文件夹" :disabled="libraryReadOnly" @click="emit('open-add-mount')"><IconSvg name="plus" :size="14" /></button>
          </div>
          <div class="section-body">
            <div v-if="!visibleMounts.length" class="section-empty">{{ connected ? '暂无文件夹' : '未连接桌面端' }}</div>
            <div v-for="m in visibleMounts" :key="m.uid" class="mount-wrap">
              <div class="nav-row mount-row" :class="{ 'is-active': activeScope === 'mount' && activeMountUid === m.uid && !activeSubPath, 'is-offline': m.state !== 'online' }" :data-drop-mount-uid="!libraryReadOnly && m.state === 'online' && m.capability === 'read_write' ? m.uid : undefined" :data-drop-mount-name="m.name">
                <button type="button" class="row-main" :title="m.rootPath" :aria-expanded="Boolean(expanded[m.uid] && treeByMount[m.uid]?.length)" @click="onMountRowClick(m.uid)">
                  <IconSvg :name="(expanded[m.uid] && treeByMount[m.uid]?.length) ? 'folder-open' : 'folder'" :size="16" />
                  <span class="row-label">{{ m.name }}</span>
                </button>
                <span v-if="m.capability === 'read_only'" class="cap-badge">只读</span>
                <span v-if="m.state !== 'online'" class="cap-badge is-offline">离线</span>
                <button type="button" class="row-action is-vertical" :class="{ 'is-open': menuUid === m.uid }" :aria-label="`管理 ${m.name}`" aria-haspopup="menu" :aria-expanded="menuUid === m.uid" data-tooltip="管理" @click.stop="openMountMenu(m, $event)"><IconSvg name="more" :size="14" disable-motion /></button>
                <span class="row-count">{{ m.itemCount }}</span>
              </div>
              <div v-if="expanded[m.uid] && (loadingTreeMounts[m.uid] || treeByMount[m.uid]?.length)" class="subtree">
                <span v-if="loadingTreeMounts[m.uid]" class="subtree-hint">读取子目录…</span>
                <template v-else>
                  <SidebarTreeBranch
                    v-for="node in treeByMount[m.uid]"
                    :key="node.path"
                    :mount-uid="m.uid"
                    :node="node"
                    :depth="1"
                    :active-mount-uid="activeMountUid"
                    :active-sub-path="activeScope === 'mount' ? activeSubPath : ''"
                    :is-expanded="isNodeExpanded"
                    :on-node-click="onSubNodeClick"
                    :on-node-keydown="onTreeKeydown"
                  />
                </template>
              </div>
            </div>
          </div>
        </section>
        <section v-if="saved?.length" class="nav-section" aria-label="已保存的搜索">
          <div class="section-head"><span class="section-label">规则组 / 搜索</span></div>
          <div class="section-body">
            <div v-for="view in saved" :key="view.id" class="nav-row tag-row">
              <button class="row-main" type="button" :title="ruleSummary(view) || undefined" @click="emit('open-search', view)"><IconSvg name="bookmark" :size="16" /><span class="row-label">{{ view.name }}</span></button>
              <button v-if="!libraryReadOnly && (view.tags?.length || view.tagsAny?.length || view.tagsNot?.length)" type="button" class="row-action" :aria-label="`编辑规则组 ${view.name}`" data-tooltip="编辑规则" @click.stop="emit('edit-search', view)"><IconSvg name="sliders" :size="13" disable-motion /></button>
              <button class="row-action" type="button" :aria-label="`移除搜索 ${view.name}`" data-tooltip="移除" @click="emit('remove-search', view.id)"><IconSvg name="close" :size="14" /></button>
            </div>
          </div>
        </section>
        <section class="nav-section" aria-label="标签">
          <div class="section-head">
            <button type="button" class="section-toggle" :aria-expanded="tagsOpen" @click="tagsOpen = !tagsOpen">
              <span class="section-label">标签</span>
              <IconSvg :name="tagsOpen ? 'chevron-down' : 'chevron-right'" :size="12" class="section-chevron" disable-motion />
            </button>
            <button v-if="!libraryReadOnly" type="button" class="section-add-btn" aria-label="新建标签" data-tooltip="新建标签或规则组" @click="emit('open-create-tag')"><IconSvg name="plus" :size="14" /></button>
          </div>
          <div v-if="tagsOpen" class="section-body">
            <template v-for="item in visibleTags" :key="item.tag">
            <div class="nav-row tag-row" :class="{ 'is-active': !relatedTag && activeTags.includes(item.tag) }">
              <button type="button" class="row-main" @click="emit('toggle-global-tag', item.tag)">
                <IconSvg name="tag" :size="16" /><span class="row-label">{{ item.tag }}</span>
              </button>
              <button v-if="!libraryReadOnly" type="button" class="row-action is-vertical" :class="{ 'is-open': menuTag === item.tag }" :aria-label="`管理标签 ${item.tag}`" aria-haspopup="menu" :aria-expanded="menuTag === item.tag" data-tooltip="管理" @click.stop="openTagMenu(item.tag, $event)"><IconSvg name="more" :size="14" disable-motion /></button>
              <span class="row-count">{{ item.count }}</span>
            </div>
            <button v-if="canExplore && activeTags.length === 1 && activeTags[0] === item.tag" class="nav-row" type="button" :class="{ 'is-active': relatedTag }" @click="emit('explore', relatedTag ? '' : item.tag)">
              <IconSvg name="search" :size="14" /><span class="row-label">{{ relatedTag ? '返回已标记' : '查看相关素材' }}</span>
            </button>
            </template>
            <template v-if="archivedTags.length && !libraryReadOnly">
              <button type="button" class="nav-row" :aria-expanded="archiveOpen" @click="archiveOpen = !archiveOpen"><IconSvg name="archive" :size="16" />已归档（{{ archivedTags.length }}）</button>
              <template v-if="archiveOpen">
              <button v-for="t in archivedTags" :key="t.tag" class="nav-row" type="button" @click="emit('edit-tag', 'restore', t.tag)"><span class="row-label">{{ t.tag }}</span>恢复</button>
              </template>
            </template>
            <button v-if="catalog?.undo && !libraryReadOnly" class="nav-row" type="button" @click="emit('edit-tag', 'undo', catalog.undo)"><span class="row-label">撤回删除「{{ catalog.undo }}」</span></button>
          </div>
        </section>
      </template>
      <template v-else-if="activeSection === 'collections'">
        <nav class="nav-group" aria-label="收藏夹平台">
          <button v-for="opt in platformNavOptions" :key="opt.value || 'all'" type="button" class="nav-row" :class="{ 'is-active': activeScope === 'collections' && activePlatform === opt.value }" @click="emit('select-platform', opt.value)">
            <IconSvg :name="opt.value ? 'globe' : 'bookmark'" :size="16" /><span class="row-label">{{ opt.label }}</span><span v-if="!opt.value" class="row-count">{{ counts.collections }}</span>
          </button>
        </nav>
      </template>
      <template v-else-if="activeSection === 'screenshots'">
        <nav class="nav-group" aria-label="截屏时间范围">
          <button v-for="opt in screenshotRanges" :key="opt.value" type="button" class="nav-row" :class="{ 'is-active': !activeCleanupRuleId && (screenshotRange ?? 'all') === opt.value }" :aria-pressed="!activeCleanupRuleId && (screenshotRange ?? 'all') === opt.value" @click="emit('select-screenshot-range', opt.value)">
            <IconSvg :name="opt.icon" :size="16" /><span class="row-label">{{ opt.label }}</span>
          </button>
        </nav>
        <section v-if="!libraryReadOnly" class="nav-section" aria-label="清理">
          <div class="nav-row cleanup-head-row">
            <button type="button" class="row-main" aria-label="清理" :disabled="!selectedCleanupRuleId" @click="selectedCleanupRuleId && emit('open-screenshot-cleanup')">
              <IconSvg name="trash" :size="16" /><span class="row-label">清理</span>
            </button>
            <button type="button" class="section-add-btn" aria-label="清理周期" data-tooltip="清理周期" @click.stop="emit('open-create-cleanup-rule')"><IconSvg name="plus" :size="14" /></button>
          </div>
          <div class="section-body">
            <div v-for="rule in cleanupRulesList" :key="rule.id" class="nav-row cleanup-rule-row" :class="{ 'is-active': activeCleanupRuleId === rule.id }">
              <button type="button" class="rule-dot-btn" :class="{ 'is-checked': selectedCleanupRuleId === rule.id }" :aria-label="`选择 ${rule.label}`" :aria-pressed="selectedCleanupRuleId === rule.id" @click.stop="emit('toggle-cleanup-rule-dot', rule.id)">
                <span class="rule-dot" aria-hidden="true" />
              </button>
              <button type="button" class="row-main" @click="emit('select-cleanup-rule', rule)">
                <span class="row-label">{{ rule.label }}</span>
              </button>
              <button type="button" class="row-action is-vertical" :class="{ 'is-open': menuRuleId === rule.id }" :aria-label="`管理 ${rule.label}`" aria-haspopup="menu" :aria-expanded="menuRuleId === rule.id" data-tooltip="管理" @click.stop="openRuleMenu(rule, $event)"><IconSvg name="more" :size="14" disable-motion /></button>
            </div>
          </div>
        </section>
      </template>
    </div>
    <Teleport to="body">
      <div v-if="activeMenuMount" ref="menuRef" class="mount-menu-card" role="menu" :aria-label="`${activeMenuMount.name} 菜单`" :style="menuPos">
        <button v-if="!activeMenuMount.isSystem" type="button" role="menuitem" :disabled="libraryReadOnly" @click="emit('rename-mount', activeMenuMount); closeMountMenu()">
          <span class="menu-ico" aria-hidden="true"><svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><path d="M12 20h9" /><path d="M16.5 3.5a2.121 2.121 0 1 1 3 3L7 19l-4 1 1-4Z" /></svg></span>
          <span>重命名</span>
        </button>
        <button type="button" role="menuitem" :disabled="libraryReadOnly" @click="emit('edit-mount-props', activeMenuMount); closeMountMenu()">
          <IconSvg name="sliders" :size="14" disable-motion /><span>属性编辑</span>
        </button>
        <button type="button" role="menuitem" @click="emit('rescan-mount', activeMenuMount.uid); closeMountMenu()">
          <IconSvg name="refresh" :size="14" disable-motion /><span>同步</span>
        </button>
        <button v-if="activeMenuMount.state !== 'online'" type="button" role="menuitem" @click="emit('relocate-mount', activeMenuMount.uid); closeMountMenu()">
          <IconSvg name="relink" :size="14" disable-motion /><span>重新指定位置</span>
        </button>
        <template v-if="!activeMenuMount.isSystem">
          <hr class="menu-sep" aria-hidden="true" />
          <button type="button" role="menuitem" class="is-danger" :disabled="libraryReadOnly" @click="emit('dissolve-mount', activeMenuMount); closeMountMenu()">
            <IconSvg name="trash" :size="14" disable-motion /><span>解散分组</span>
          </button>
        </template>
      </div>
      <div v-else-if="menuTag" ref="menuRef" class="mount-menu-card" role="menu" :aria-label="`${menuTag} 菜单`" :style="menuPos">
        <button type="button" role="menuitem" :disabled="libraryReadOnly" @click="emit('rename-tag', menuTag); closeAllMenus()">
          <span class="menu-ico" aria-hidden="true"><svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><path d="M12 20h9" /><path d="M16.5 3.5a2.121 2.121 0 1 1 3 3L7 19l-4 1 1-4Z" /></svg></span>
          <span>重命名</span>
        </button>
        <button type="button" role="menuitem" @click="emit('edit-tag', 'aliases', menuTag); closeAllMenus()"><IconSvg name="tag" :size="14" /><span>编辑别名</span></button>
        <button v-if="visibleTags.length > 1" type="button" role="menuitem" @click="emit('edit-tag', 'merge', menuTag); closeAllMenus()"><IconSvg name="link" :size="14" /><span>合并到…</span></button>
        <button type="button" role="menuitem" @click="emit('edit-tag', 'archive', menuTag); closeAllMenus()"><IconSvg name="archive" :size="14" /><span>归档</span></button>
        <hr class="menu-sep" aria-hidden="true" />
        <button type="button" role="menuitem" class="is-danger" :disabled="libraryReadOnly" @click="emit('delete-tag', menuTag); closeAllMenus()">
          <IconSvg name="trash" :size="14" disable-motion /><span>删除</span>
        </button>
      </div>
      <div v-else-if="activeMenuRule" ref="menuRef" class="mount-menu-card" role="menu" :aria-label="`${activeMenuRule.label} 菜单`" :style="menuPos">
        <button type="button" role="menuitem" :disabled="libraryReadOnly" @click="emit('edit-cleanup-rule', activeMenuRule); closeAllMenus()">
          <span class="menu-ico" aria-hidden="true"><svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><path d="M12 20h9" /><path d="M16.5 3.5a2.121 2.121 0 1 1 3 3L7 19l-4 1 1-4Z" /></svg></span>
          <span>编辑</span>
        </button>
        <hr class="menu-sep" aria-hidden="true" />
        <button type="button" role="menuitem" class="is-danger" :disabled="libraryReadOnly" @click="emit('delete-cleanup-rule', activeMenuRule); closeAllMenus()">
          <IconSvg name="trash" :size="14" disable-motion /><span>删除</span>
        </button>
      </div>
    </Teleport>
    <slot />
  </aside>
</template>
<style scoped>
.sidebar {
  --directory-child: color-mix(in srgb, var(--ds-foreground-primary) 54%, var(--ds-foreground-secondary));
  --directory-leaf: var(--ds-foreground-secondary);
  --directory-line: color-mix(in srgb, var(--ds-foreground-secondary) 26%, transparent);
  width: 100%; height: 100%; min-width: 0; display: flex; flex-direction: column; background: var(--ds-background-primary); user-select: none; }
.panel-head { position: relative; height: var(--window-header-height, 40px); padding: 0 var(--ds-space-md) 0 var(--ds-space-lg); display: flex; align-items: center; justify-content: space-between; gap: var(--ds-space-xs); flex-shrink: 0; background: var(--ds-background-primary); border-bottom: var(--ds-border-width) solid var(--ds-border-subtle); }
.panel-title { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-body); font-weight: var(--ds-weight-semibold); color: var(--ds-foreground-primary); }
.panel-head-actions { display: flex; align-items: center; gap: 2px; flex-shrink: 0; }
.sidebar-body { flex: 1; min-height: 0; overflow-y: auto; padding: var(--ds-space-md) var(--ds-space-md) var(--ds-space-xl); display: flex; flex-direction: column; gap: var(--ds-space-lg); }
.nav-group, .nav-section, .section-body { display: flex; flex-direction: column; gap: var(--ds-space-2xs); } .nav-section { gap: var(--ds-space-xs); }
.nav-row { --sidebar-fill: transparent; position: relative; isolation: isolate; width: 100%; min-height: var(--ds-size-sm); padding: 0 var(--ds-space-sm); border-radius: var(--ds-radius-md); display: flex; align-items: center; justify-content: flex-start; gap: var(--ds-space-sm); text-align: left; color: var(--ds-foreground-secondary); transition: color var(--ds-duration-fast) var(--ds-easing-standard), transform var(--ds-duration-release) var(--ds-easing-spring-ui); }
.nav-row::before { content: ''; position: absolute; inset: 0; z-index: -1; border-radius: inherit; background: var(--sidebar-fill); transition: background-color var(--ds-duration-fast) var(--ds-easing-standard); }
.nav-row:hover { --sidebar-fill: var(--ds-surface-primary); color: var(--ds-foreground-primary); }
.nav-row.is-active { --sidebar-fill: var(--ds-nav-selected); color: var(--ds-foreground-primary); font-weight: var(--ds-weight-medium); }
.nav-row > :deep(.icon-svg), .row-main > :deep(.icon-svg) { color: var(--ds-foreground-tertiary); }
.nav-row.is-active .row-count:not(.dedup-count), .unorganized-card.is-active .unorg-count { color: var(--ds-foreground-primary); }
.nav-row.is-active > :deep(.icon-svg), .nav-row.is-active .row-main > :deep(.icon-svg) { color: var(--ds-foreground-primary); }
.row-label { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-body); line-height: var(--ds-leading-small); }
.row-count { flex: none; min-width: 20px; margin-left: auto; padding-left: var(--ds-space-xs); text-align: right; font-size: var(--ds-text-mini); font-weight: var(--ds-weight-regular); font-variant-numeric: tabular-nums; color: var(--ds-foreground-tertiary); }
.section-head { display: flex; align-items: center; justify-content: space-between; gap: var(--ds-space-xs); height: var(--ds-size-xs); padding: 0 0 0 var(--ds-space-sm); }
.section-toggle { display: inline-flex; align-items: center; gap: 2px; min-width: 0; padding: 2px 4px 2px 0; border-radius: var(--ds-radius-md); color: var(--ds-foreground-tertiary); transition: color var(--ds-duration-fast); }
.section-toggle:hover { color: var(--ds-foreground-primary); }
.section-chevron { flex: none; opacity: .75; }
.section-label { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-mini); font-weight: var(--ds-weight-medium); color: var(--ds-foreground-tertiary); }
.cleanup-head-row { gap: var(--ds-space-xs); }
.cleanup-head-row .row-main:disabled { color: var(--ds-foreground-tertiary); cursor: default; }
.cleanup-head-row .row-main:disabled > :deep(.icon-svg) { color: var(--ds-foreground-tertiary); }
.section-add-btn { width: var(--ds-size-xs); height: var(--ds-size-xs); border-radius: var(--ds-radius-md); display: inline-flex; align-items: center; justify-content: center; flex-shrink: 0; color: var(--ds-foreground-tertiary); transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), color var(--ds-duration-fast) var(--ds-easing-standard); }
.section-add-btn:hover:not(:disabled) { background: var(--ds-surface-primary); color: var(--ds-foreground-primary); }
.section-add-btn:disabled { opacity: .4; cursor: default; }
.dedup-row.is-ready { color: var(--ds-foreground-primary); }
.dedup-row.is-ready > :deep(.icon-svg) { color: var(--ds-foreground-primary); }
.dedup-row.is-empty { color: var(--ds-foreground-tertiary); cursor: default; }
.dedup-row.is-empty:hover { --sidebar-fill: transparent; color: var(--ds-foreground-tertiary); }
.tag-row, .cleanup-rule-row { gap: var(--ds-space-xs); }
.rule-dot-btn { width: 20px; height: 20px; flex-shrink: 0; border-radius: 50%; display: inline-flex; align-items: center; justify-content: center; padding: 0; }
.rule-dot { width: 10px; height: 10px; border-radius: 50%; box-shadow: inset 0 0 0 1.4px var(--ds-foreground-tertiary); background: transparent; transition: background-color var(--ds-duration-fast), box-shadow var(--ds-duration-fast); }
.rule-dot-btn:hover .rule-dot { box-shadow: inset 0 0 0 1.4px var(--ds-foreground-primary); }
.rule-dot-btn.is-checked .rule-dot { background: var(--ds-foreground-primary); box-shadow: inset 0 0 0 1.4px var(--ds-foreground-primary); }
.section-empty, .subtree-hint { color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); padding: var(--ds-space-xs) var(--ds-space-sm); }
.mount-row { gap: var(--ds-space-xs); }
.mount-row.is-drop-target { --sidebar-fill: var(--ds-accent-tint); box-shadow: inset 0 0 0 1px var(--ds-accent); color: var(--ds-accent-foreground); }
.row-main { flex: 1; min-width: 0; height: var(--ds-size-sm); display: flex; align-items: center; justify-content: flex-start; gap: var(--ds-space-sm); text-align: left; color: inherit; }
.row-action { width: 22px; height: 22px; flex-shrink: 0; border-radius: var(--ds-radius-md); display: inline-flex; align-items: center; justify-content: center; color: var(--ds-foreground-tertiary); opacity: 0; transition: opacity var(--ds-duration-fast), background-color var(--ds-duration-fast); }
.row-action.is-vertical :deep(.icon-glyph) { transform: rotate(90deg); }
.nav-row:hover .row-action, .nav-row:focus-within .row-action, .row-action.is-open { opacity: 1; } .row-action:hover, .row-action.is-open { background: var(--ds-surface-tertiary); color: var(--ds-foreground-primary); }
.cap-badge { color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); white-space: nowrap; } .cap-badge.is-offline { color: var(--ds-gold-foreground); }
/* 图8 复刻：「未整理」卡片（零 border 占位确保与「全部」0px 误差共线 + 小号桃木夹挂线阵风微晃） */
.unorganized-card { width: 100%; margin-top: var(--ds-space-xs); padding: 8px var(--ds-space-sm) 10px; border: 0; border-radius: var(--ds-radius-xl); background: var(--ds-background-elevated); box-shadow: inset 0 0 0 var(--ds-border-width) var(--ds-border-subtle); display: flex; flex-direction: column; align-items: stretch; gap: 6px; text-align: left; color: var(--ds-foreground-primary); overflow: hidden; transition: background-color var(--ds-duration-fast), box-shadow var(--ds-duration-fast); }
.unorganized-card:hover { box-shadow: inset 0 0 0 var(--ds-border-width) var(--ds-border-strong); }
.unorganized-card.is-active { background: var(--ds-nav-selected); box-shadow: inset 0 0 0 var(--ds-border-width) var(--ds-border-strong); }
.unorg-head { display: flex; align-items: center; gap: var(--ds-space-sm); min-width: 0; min-height: 24px; }
.unorg-icon { color: var(--ds-foreground-tertiary); }
.unorganized-card.is-active .unorg-icon { color: var(--ds-foreground-primary); }
.unorg-label { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-body); font-weight: var(--ds-weight-medium); color: var(--ds-foreground-primary); }
.unorg-count { flex: none; min-width: 20px; padding-left: var(--ds-space-xs); text-align: right; font-size: var(--ds-text-mini); font-weight: var(--ds-weight-regular); font-variant-numeric: tabular-nums; color: var(--ds-foreground-tertiary); }
.dedup-row { margin-top: var(--ds-space-xs); }
.dedup-count { min-width: 18px; height: 16px; padding: 0 5px; border-radius: var(--ds-radius-full); display: inline-flex; align-items: center; justify-content: center; background: var(--ds-accent-tint); color: var(--ds-accent-foreground); font-variant-numeric: tabular-nums; }
.unorg-strip { position: relative; margin: 0 calc(var(--ds-space-sm) * -1) -2px; height: 50px; overflow: visible; }
.unorg-cord { position: absolute; left: 0; right: 0; top: 2px; width: 100%; height: 20px; pointer-events: none; z-index: 1; }
.unorg-cord .cord-shadow { fill: none; stroke: rgb(110 118 130 / 0.22); stroke-width: 1.5; vector-effect: non-scaling-stroke; stroke-linecap: round; }
.unorg-cord .cord-base { fill: none; stroke-width: 1.7; vector-effect: non-scaling-stroke; stroke-linecap: round; }
.unorg-cord .cord-sheen { fill: none; stroke: rgb(255 255 255 / 0.72); stroke-width: 0.65; vector-effect: non-scaling-stroke; stroke-linecap: round; }
.unorg-hang { position: absolute; top: 6px; left: 50%; margin-left: -19px; padding-top: 4px; transform-origin: center 1px; transform: translate(calc(var(--offset, 0) * var(--step, 26px)), var(--hang-y, 0px)) rotate(var(--tilt, 0deg)); animation: unorg-sway var(--sway-dur, 6.5s) ease-in-out var(--sway-delay, 0s) infinite; will-change: transform; }
/* 立体棕黄色双片木夹：厚木明暗层次 + 内凹暗影 + 黄铜螺旋弹簧与抱臂 */
.unorg-clip { position: absolute; top: -1.5px; left: 50%; z-index: 3; width: 7px; height: 11px; margin-left: -3.5px; pointer-events: none; overflow: visible; filter: drop-shadow(0 1.2px 1.6px rgb(48 26 8 / 0.36)); }
.unorg-thumb { display: block; width: 38px; height: 32px; object-fit: cover; object-position: top center; border-radius: var(--ds-radius-xs); border: 2px solid var(--ds-background-elevated); background: var(--ds-surface-secondary); box-shadow: 0 2px 5px oklch(0% 0 0 / 0.18); transition: box-shadow var(--ds-duration-fast) var(--ds-easing-standard); }
.unorganized-card:hover .unorg-thumb { box-shadow: 0 4px 8px oklch(0% 0 0 / 0.22); }
/* 参照挂线刘海 DampedPendulumAngle(stiffness=38, damping=2.4) + 0.30s 阵风推起 + 静息等待自然回落 */
@keyframes unorg-sway {
  0% { transform: translate(calc(var(--offset, 0) * var(--step, 26px)), var(--hang-y, 0px)) rotate(var(--tilt, 0deg)); }
  4.6% { transform: translate(calc(var(--offset, 0) * var(--step, 26px)), var(--hang-y, 0px)) rotate(calc(var(--tilt, 0deg) + var(--gust, 2.6deg))); }
  12.6% { transform: translate(calc(var(--offset, 0) * var(--step, 26px)), var(--hang-y, 0px)) rotate(calc(var(--tilt, 0deg) - var(--gust, 2.6deg) * 0.54)); }
  20.6% { transform: translate(calc(var(--offset, 0) * var(--step, 26px)), var(--hang-y, 0px)) rotate(calc(var(--tilt, 0deg) + var(--gust, 2.6deg) * 0.29)); }
  28.6% { transform: translate(calc(var(--offset, 0) * var(--step, 26px)), var(--hang-y, 0px)) rotate(calc(var(--tilt, 0deg) - var(--gust, 2.6deg) * 0.16)); }
  36.6% { transform: translate(calc(var(--offset, 0) * var(--step, 26px)), var(--hang-y, 0px)) rotate(calc(var(--tilt, 0deg) + var(--gust, 2.6deg) * 0.08)); }
  44.6% { transform: translate(calc(var(--offset, 0) * var(--step, 26px)), var(--hang-y, 0px)) rotate(calc(var(--tilt, 0deg) - var(--gust, 2.6deg) * 0.04)); }
  53.8%, 100% { transform: translate(calc(var(--offset, 0) * var(--step, 26px)), var(--hang-y, 0px)) rotate(var(--tilt, 0deg)); }
}
@media (prefers-reduced-motion: reduce) { .unorg-hang { animation: none; } }
html[data-motion-paused='true'] .unorg-hang { animation: none; }
/* 图4 复刻：竖向三点功能卡片（紧凑宽度，从按钮右侧弹出） */
.mount-menu-card { position: fixed; z-index: 260; min-width: 132px; padding: 4px; border-radius: var(--ds-radius-lg); background: var(--ds-background-elevated); border: var(--ds-border-width) solid var(--ds-border-strong); box-shadow: 0 10px 28px oklch(0% 0 0 / 0.12), 0 1px 3px oklch(0% 0 0 / 0.06); display: flex; flex-direction: column; gap: 1px; }
.mount-menu-card button { width: 100%; height: 30px; padding: 0 8px; border-radius: var(--ds-radius-md); display: flex; align-items: center; justify-content: flex-start; gap: 8px; font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-small); font-weight: var(--ds-weight-regular); color: var(--ds-foreground-primary); text-align: left; white-space: nowrap; transition: background-color var(--ds-duration-fast); }
.mount-menu-card button:hover:not(:disabled), .mount-menu-card button:focus-visible { background: var(--ds-surface-secondary); }
.mount-menu-card button:disabled { opacity: var(--ds-opacity-disabled); }
.mount-menu-card button.is-danger { color: var(--ds-danger-foreground); }
.mount-menu-card button.is-danger:hover:not(:disabled) { background: var(--ds-danger-tint); }
.mount-menu-card .menu-ico { flex: none; width: 24px; height: 24px; display: inline-flex; align-items: center; justify-content: center; }
.mount-menu-card .menu-sep { border: 0; border-top: var(--ds-border-width) solid var(--ds-border-subtle); margin: 4px 6px; }
/* 线干落在父级图标中心，最后一项只画到本行中线；递归子项内部样式在 SidebarTreeBranch.vue 自包含声明。 */
.mount-row:not(.is-offline) .row-label, .nav-group .row-label { color: var(--ds-foreground-primary); font-weight: var(--ds-weight-medium); }
.subtree { --indent: 20px; --axis: calc(var(--ds-space-sm) + var(--ds-size-xs) / 2); }
.subtree-hint { padding-left: var(--indent); }
</style>
