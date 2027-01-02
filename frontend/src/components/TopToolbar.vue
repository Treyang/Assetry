<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { GridViewMode, KindGroup, SearchSortBy } from '../types/ipc'
import type { MountViewOption } from '../utils/pluginSlot'
import { KIND_GROUP_OPTIONS, kindGroupLabel } from '../utils/format'
import IconSvg from './IconSvg.vue'
import MagneticSlider from './MagneticSlider.vue'
const props = withDefaults(defineProps<{
  allowSave?: boolean
  query: string; kindGroup: KindGroup; inspectorOpen: boolean
  mountViews?: MountViewOption[]; activeMountViewKey?: string
  sidebarOpen?: boolean; gridView?: GridViewMode; gridDensity?: number; gridSize?: number; sortBy?: SearchSortBy
  selectedColors?: string[]; semanticEnabled?: boolean
  settingsOpen?: boolean; showViewOptions?: boolean
}>(), { sidebarOpen: true, showViewOptions: true, gridView: 'justified', gridDensity: 0.5, gridSize: 0.5, sortBy: 'newest', selectedColors: () => [], semanticEnabled: true, settingsOpen: false })
const emit = defineEmits<{
  'save-search': []
  'update:query': [value: string]; 'update:kindGroup': [value: KindGroup]
  'toggle-inspector': []; 'set-mount-view': [viewKey: string]
  'toggle-sidebar': []; 'update:gridView': [value: GridViewMode]; 'update:gridDensity': [value: number]; 'update:gridSize': [value: number]
  'update:sortBy': [value: SearchSortBy]; 'toggle-color': [color: string]
  'update:semanticEnabled': [value: boolean]; 'search-submit': []; 'view-options-open': [open: boolean]; 'kind-menu-open': [open: boolean]
}>()
// 借鉴 Pond sidebar-toggle/index.tsx：圆角框内竖线在展开（5.75..12.25）与收起（7.5..10.5）间以 180ms cubic-bezier(0.25, 0.1, 0.25, 1) 平滑伸缩，保留完美圆头描边。
const toggleTargetInset = () => (props.sidebarOpen && !props.settingsOpen ? 5.75 : 7.5)
const sidebarBarInset = ref(toggleTargetInset())
let sidebarBarRaf = 0
function bezierEase(t: number) {
  // cubic-bezier(0.25, 0.1, 0.25, 1) 的牛顿迭代近似
  const cx = 3 * 0.25, bx = 3 * (0.25 - 0.25) - cx, ax = 1 - cx - bx
  const cy = 3 * 0.1, by = 3 * (1 - 0.1) - cy, ay = 1 - cy - by
  let u = t
  for (let i = 0; i < 6; i++) {
    const x = ((ax * u + bx) * u + cx) * u - t
    const dx = (3 * ax * u + 2 * bx) * u + cx
    if (Math.abs(dx) < 1e-6) break
    u = Math.max(0, Math.min(1, u - x / dx))
  }
  return ((ay * u + by) * u + cy) * u
}
watch(() => props.sidebarOpen && !props.settingsOpen, () => {
  const to = toggleTargetInset()
  if (sidebarBarRaf) { cancelAnimationFrame(sidebarBarRaf); sidebarBarRaf = 0 }
  const reduce = typeof window !== 'undefined' && (window.matchMedia?.('(prefers-reduced-motion: reduce)').matches || document.documentElement?.dataset?.motionPaused === 'true')
  if (typeof requestAnimationFrame === 'undefined' || reduce) { sidebarBarInset.value = to; return }
  const from = sidebarBarInset.value
  const start = performance.now()
  const tick = (now: number) => {
    const p = Math.min(1, (now - start) / 180)
    sidebarBarInset.value = from + (to - from) * bezierEase(p)
    if (p < 1) sidebarBarRaf = requestAnimationFrame(tick)
    else sidebarBarRaf = 0
  }
  sidebarBarRaf = requestAnimationFrame(tick)
})
const searchInput = ref<HTMLInputElement | null>(null), viewOptionsOpen = ref(false)
const viewOptionsPanel = ref<HTMLElement | null>(null), viewOptionsTrigger = ref<HTMLButtonElement | null>(null)
const kindMenuOpen = ref(false), kindTriggerRef = ref<HTMLButtonElement | null>(null), kindMenuRef = ref<HTMLElement | null>(null)
const kindMenuStyle = ref<Record<string, string>>({}), kindHeadHeight = ref(26)
function positionKindMenu() {
  const trigger = kindTriggerRef.value
  const wrap = trigger?.closest('.kind-select-wrap') as HTMLElement | null
  const shell = trigger?.closest('.search-shell') as HTMLElement | null
  if (!trigger || !wrap || !shell) return
  const sr = shell.getBoundingClientRect()
  const wr = wrap.getBoundingClientRect()
  const width = Math.max(88, Math.round(wr.right - sr.left))
  kindHeadHeight.value = Math.max(24, Math.round(sr.height - 2))
  kindMenuStyle.value = { left: `${sr.left}px`, top: `${sr.top}px`, width: `${width}px`, '--kind-head-h': `${kindHeadHeight.value}px` }
}
const closeKindMenu = (restoreFocus = false) => {
  if (!kindMenuOpen.value) return
  kindMenuOpen.value = false
  emit('kind-menu-open', false)
  if (restoreFocus) kindTriggerRef.value?.focus({ preventScroll: true })
}
const toggleKindMenu = async () => {
  if (kindMenuOpen.value) { closeKindMenu(); return }
  positionKindMenu(); kindMenuOpen.value = true; emit('kind-menu-open', true)
  await nextTick()
  const active = kindMenuRef.value?.querySelector<HTMLButtonElement>('button[aria-selected="true"]') ?? kindMenuRef.value?.querySelector<HTMLButtonElement>('button')
  active?.focus({ preventScroll: true })
}
const selectKindOption = (value: KindGroup) => { emit('update:kindGroup', value); closeKindMenu(true) }
function onKindMenuKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); closeKindMenu(true); return }
  if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(e.key)) return
  const btns = [...(kindMenuRef.value?.querySelectorAll<HTMLButtonElement>('button[role="option"]') ?? [])]
  if (!btns.length) return
  e.preventDefault()
  const idx = btns.indexOf(document.activeElement as HTMLButtonElement)
  const next = e.key === 'Home' ? 0 : e.key === 'End' ? btns.length - 1 : e.key === 'ArrowDown' ? (idx + 1) % btns.length : (idx - 1 + btns.length) % btns.length
  btns[next]?.focus({ preventScroll: true })
}
const onKindOutsideDown = (e: PointerEvent) => {
  if (!kindMenuOpen.value) return
  const t = e.target as Node | null
  if (t && (kindTriggerRef.value?.contains(t) || kindMenuRef.value?.contains(t))) return
  closeKindMenu()
}
const onWindowResize = () => { if (kindMenuOpen.value) positionKindMenu(); if (viewOptionsOpen.value) positionViewOptions() }
const viewOptions: { value: GridViewMode; label: string; icon: 'view-masonry' | 'view-grid' | 'view-justified' | 'view-list' }[] = [
  { value: 'masonry', label: '瀑布流', icon: 'view-masonry' }, { value: 'grid', label: '等格', icon: 'view-grid' },
  { value: 'justified', label: '等高', icon: 'view-justified' }, { value: 'list', label: '列表', icon: 'view-list' },
]
const sortOptions: { value: SearchSortBy; label: string }[] = [
  { value: 'newest', label: '最新优先' }, { value: 'oldest', label: '最早优先' },
  { value: 'name_asc', label: '名称 A→Z' }, { value: 'name_desc', label: '名称 Z→A' }, { value: 'size_desc', label: '体积从大到小' },
]
const colorSwatches = ['#e62431', '#fb812e', '#fcb952', '#fadf2d', '#aaed2b', '#24c460', '#24c094', '#24bdae', '#26c3d9', '#1b92f4', '#5d68ec', '#8559ee', '#ad3eeb', '#d100d3', '#fb23a8']
const viewOptionsPosition = ref<Record<string, string>>({})
function positionViewOptions() {
  const rect = viewOptionsTrigger.value?.getBoundingClientRect(); if (!rect) return
  viewOptionsPosition.value = { left: `${Math.max(8, Math.min(window.innerWidth - 272, rect.right - 264))}px`, top: `${Math.min(rect.bottom + 6, Math.max(8, window.innerHeight - 540))}px` }
}
// 视图调节面板：改用 Vue v-if + Teleport 自管浮层（与「全部类型」菜单同一套开关方式），
// 规避原生 popover 叠加 CSS Anchor Positioning（position-area）后把 JS 计算的 left/top 当作相对锚点的偏移、导致面板被推到视口右侧之外的问题。
const closeViewOptions = (restoreFocus = false) => {
  if (!viewOptionsOpen.value) return
  viewOptionsOpen.value = false
  emit('view-options-open', false)
  if (restoreFocus) viewOptionsTrigger.value?.focus({ preventScroll: true })
}
const toggleViewOptions = async () => {
  if (viewOptionsOpen.value) { closeViewOptions(); return }
  positionViewOptions()
  viewOptionsOpen.value = true
  emit('view-options-open', true)
  await nextTick()
  viewOptionsPanel.value?.querySelector<HTMLElement>('button, select, input')?.focus({ preventScroll: true })
}
const onViewOptionsOutsideDown = (e: PointerEvent) => {
  if (!viewOptionsOpen.value) return
  const t = e.target as Node | null
  if (t && (viewOptionsTrigger.value?.contains(t) || viewOptionsPanel.value?.contains(t))) return
  closeViewOptions()
}
const onViewOptionsEscape = (e: KeyboardEvent) => { if (e.key === 'Escape' && viewOptionsOpen.value) { e.stopPropagation(); closeViewOptions(true) } }
watch(() => props.showViewOptions && !props.settingsOpen, (visible) => { if (!visible) closeViewOptions() })
const submitSearch = (e: KeyboardEvent) => { if (!e.isComposing && e.keyCode !== 229) { e.preventDefault(); emit('search-submit') } }
const onSearchEscape = (e: KeyboardEvent) => { if (props.query) { e.preventDefault(); e.stopPropagation(); emit('update:query', '') } }
function onSegmentKeydown(e: KeyboardEvent) {
  if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return
  const btns = [...((e.currentTarget as HTMLElement | null)?.querySelectorAll<HTMLButtonElement>('button:not(:disabled)') ?? [])]
  const i = btns.indexOf(document.activeElement as HTMLButtonElement); if (btns.length < 2 || i < 0) return
  e.preventDefault(); const next = btns[(i + (e.key === 'ArrowRight' ? 1 : -1) + btns.length) % btns.length]; next.focus(); next.click()
}
const mountSegmentsRef = ref<HTMLElement | null>(null), mountPillStyle = ref<Record<string, string> | null>(null)
async function measureMountPill() {
  const c = mountSegmentsRef.value; if (!c) { mountPillStyle.value = null; return }
  await nextTick()
  const a = c.querySelector<HTMLElement>('button[aria-pressed="true"]')
  mountPillStyle.value = a && a.offsetWidth > 0 ? { width: `${a.offsetWidth}px`, height: `${a.offsetHeight}px`, transform: `translateX(${a.offsetLeft}px)`, top: `${a.offsetTop}px` } : null
}
let ro: ResizeObserver | null = null
watch(() => [props.settingsOpen, props.activeMountViewKey, props.mountViews?.length], () => void measureMountPill())
onMounted(() => { void measureMountPill(); window.addEventListener('pointerdown', onKindOutsideDown); window.addEventListener('pointerdown', onViewOptionsOutsideDown); window.addEventListener('keydown', onViewOptionsEscape); window.addEventListener('resize', onWindowResize); if (typeof ResizeObserver !== 'undefined') { ro = new ResizeObserver(() => void measureMountPill()); if (mountSegmentsRef.value) ro.observe(mountSegmentsRef.value) } })
onBeforeUnmount(() => { if (sidebarBarRaf) { cancelAnimationFrame(sidebarBarRaf); sidebarBarRaf = 0 } ro?.disconnect(); window.removeEventListener('pointerdown', onKindOutsideDown); window.removeEventListener('pointerdown', onViewOptionsOutsideDown); window.removeEventListener('keydown', onViewOptionsEscape); window.removeEventListener('resize', onWindowResize); kindMenuOpen.value = false; emit('kind-menu-open', false); viewOptionsOpen.value = false; emit('view-options-open', false) })
defineExpose({ focusSearch: () => { searchInput.value?.focus(); searchInput.value?.select() }, closeViewOptions: () => closeViewOptions() })
</script>
<template>
  <header class="top-wrap"><div class="topbar">
    <div class="bar-left">
      <div class="drawer-nav" :class="{ 'is-docked': sidebarOpen && !settingsOpen }">
        <div class="title-cluster"><h1>AsseTry</h1></div>
        <button type="button" class="icon-btn sidebar-toggle" :class="{ 'is-active': sidebarOpen && !settingsOpen }" :aria-pressed="sidebarOpen && !settingsOpen" :aria-label="settingsOpen ? '返回工作区' : '切换次级导航栏'" :data-tooltip="settingsOpen ? '返回工作区' : (sidebarOpen ? '收起侧栏' : '展开侧栏')" @click="emit('toggle-sidebar')"><svg class="sidebar-toggle-glyph" xmlns="http://www.w3.org/2000/svg" viewBox="0 0 18 18" width="18" height="18" fill="none" aria-hidden="true"><rect x="1.75" y="2.75" width="14.5" height="12.5" rx="2" ry="2" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" /><line x1="4.75" x2="4.75" :y1="sidebarBarInset" :y2="18 - sidebarBarInset" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" /></svg></button>
      </div>
      <div v-if="!settingsOpen && mountViews?.length" ref="mountSegmentsRef" class="home-segments ds-segments mount-view-segments" role="group" aria-label="文件夹插件视图" @keydown="onSegmentKeydown"><span v-if="mountPillStyle" class="ds-segment-pill" aria-hidden="true" :style="mountPillStyle" /><button type="button" :class="{ 'is-active': !activeMountViewKey }" :aria-pressed="!activeMountViewKey" @click="emit('set-mount-view', '')">默认视图</button><button v-for="v in mountViews" :key="v.key" type="button" :class="{ 'is-active': activeMountViewKey === v.key }" :aria-pressed="activeMountViewKey === v.key" :title="`${v.pluginName} · ${v.title}`" @click="emit('set-mount-view', v.key)">{{ v.title }}</button></div>
    </div>
    <div v-if="!settingsOpen" class="search-shell" role="search"><div class="kind-select-wrap"><button ref="kindTriggerRef" type="button" class="kind-trigger" :class="{ 'is-open': kindMenuOpen }" aria-haspopup="listbox" :aria-expanded="kindMenuOpen" aria-label="按类型筛选" @click="toggleKindMenu"><IconSvg name="filter" class="kind-icon" :size="14" /><span class="kind-label">{{ kindGroupLabel(kindGroup) }}</span><IconSvg name="chevron-down" class="kind-chevron" :size="13" /></button><Teleport to="body"><Transition name="kind-drawer" :duration="{ enter: 400, leave: 220 }"><div v-if="kindMenuOpen" ref="kindMenuRef" class="kind-accordion" :style="kindMenuStyle" @keydown="onKindMenuKeydown"><button type="button" class="kind-accordion-head" :aria-label="`收起${kindGroupLabel(kindGroup)}菜单`" @click="closeKindMenu(true)"><span class="kind-accordion-label">{{ kindGroupLabel(kindGroup) }}</span><IconSvg name="chevron-down" class="kind-accordion-chevron" :size="13" /></button><div class="kind-accordion-body"><div class="kind-accordion-inner" role="listbox" aria-label="类型筛选"><button v-for="o in KIND_GROUP_OPTIONS" :key="o.value" type="button" role="option" class="kind-option" :class="{ 'is-active': kindGroup === o.value }" :aria-selected="kindGroup === o.value" @click="selectKindOption(o.value)"><span>{{ o.label }}</span><IconSvg v-if="kindGroup === o.value" name="check" :size="12" class="kind-check" /></button></div></div></div></Transition></Teleport></div><IconSvg name="search" class="search-icon" :size="14" /><input ref="searchInput" type="search" :value="query" aria-label="搜索资产" @input="emit('update:query', ($event.target as HTMLInputElement).value)" @keydown.enter="submitSearch" @keydown.escape="onSearchEscape" /><button type="button" class="semantic-toggle" :class="{ 'is-active': semanticEnabled }" :aria-pressed="semanticEnabled" aria-label="语义混合检索" title="关键词即时返回，停顿后按语义重排" @click="emit('update:semanticEnabled', !semanticEnabled)">语义</button><button v-if="allowSave" type="button" class="icon-btn" data-tooltip="保存搜索" aria-label="保存搜索" @click="emit('save-search')"><IconSvg name="bookmark" :size="14" /></button><button v-if="query" type="button" class="clear-query" aria-label="清空搜索" data-tooltip="清空搜索" @click="emit('update:query', '')"><IconSvg name="close" :size="14" /></button><kbd v-else>⌘F</kbd></div>
    <div v-if="!settingsOpen" class="bar-right">
      <div v-if="showViewOptions" class="view-options-wrap">
        <button ref="viewOptionsTrigger" type="button" class="icon-btn" :class="{ 'is-active': viewOptionsOpen }" :aria-expanded="viewOptionsOpen" aria-haspopup="dialog" aria-label="视图调节" data-tooltip="视图调节" @click="toggleViewOptions"><IconSvg name="sliders" :size="16" /></button>
        <Teleport to="body"><div v-if="viewOptionsOpen" id="pond-view-options" ref="viewOptionsPanel" class="view-options ds-pop pop-open" role="dialog" aria-label="视图调节面板" :style="viewOptionsPosition" @keydown.escape.stop.prevent="closeViewOptions(true)">
          <div class="vo-section"><span class="vo-label">视图</span><div class="vo-grid"><button v-for="o in viewOptions" :key="o.value" type="button" :class="{ 'is-active': gridView === o.value }" :aria-pressed="gridView === o.value" @click="emit('update:gridView', o.value)"><IconSvg :name="o.icon" /><span>{{ o.label }}</span></button></div></div>
          <div class="vo-section"><span class="vo-label" id="vo-density-label">卡片密度</span><div class="vo-density"><span>紧凑</span><MagneticSlider :model-value="gridDensity" :min="0" :max="1" :step="0.01" :default-value="0.5" label="卡片密度" @update:model-value="emit('update:gridDensity', $event)" /><span>宽松</span></div></div>
          <div class="vo-section"><span class="vo-label" id="vo-size-label">卡片大小</span><div class="vo-density"><span>小</span><MagneticSlider :model-value="gridSize" :min="0" :max="1" :step="0.01" :default-value="0.5" label="卡片大小" @update:model-value="emit('update:gridSize', $event)" /><span>大</span></div></div>
          <div class="vo-section"><label class="vo-label" for="vo-sort">排序</label><select id="vo-sort" :value="sortBy" @change="emit('update:sortBy', ($event.target as HTMLSelectElement).value as SearchSortBy)"><option v-for="o in sortOptions" :key="o.value" :value="o.value">{{ o.label }}</option></select></div>
          <div class="vo-section"><span class="vo-label">主色筛选</span><div class="vo-colors"><button v-for="c in colorSwatches" :key="c" type="button" :style="{ backgroundColor: c }" :class="{ 'is-active': selectedColors.includes(c) }" :aria-label="`按主色 ${c} 筛选`" :aria-pressed="selectedColors.includes(c)" @click="emit('toggle-color', c)"></button></div></div>
        </div></Teleport>
      </div>
      <button type="button" class="icon-btn" :class="{ 'is-active': inspectorOpen }" :aria-pressed="inspectorOpen" aria-label="切换右侧检查器" :data-tooltip="inspectorOpen ? '收起详情' : '展开详情'" @click="emit('toggle-inspector')"><IconSvg name="panel-right" :size="16" /></button>
    </div>
  </div>
  </header>
</template>
<style scoped>
.top-wrap { position: relative; container-type: inline-size; grid-row: 1; grid-column: 1 / -1; flex-shrink: 0; background: transparent; user-select: none; --app-region: drag; -webkit-app-region: drag; }
.topbar { --traffic-inset: 141px; height: var(--window-bar-height, 48px); padding: 0 var(--ds-space-lg) 0 var(--traffic-inset); display: flex; flex-wrap: nowrap; align-items: center; gap: var(--ds-space-lg); --app-region: drag; -webkit-app-region: drag; }
.topbar :is(button, input, select, .search-shell, .view-options-wrap, .mount-view-segments) { --app-region: no-drag; -webkit-app-region: no-drag; }
.topbar .sidebar-toggle { min-width: var(--ds-size-xs); min-height: var(--ds-size-xs); width: var(--ds-size-xs); height: var(--ds-size-xs); color: var(--ds-foreground-secondary); background: transparent; }
.topbar .sidebar-toggle:hover:not(:disabled) { background: var(--ds-surface-secondary); color: var(--ds-foreground-primary); }
.topbar .sidebar-toggle.is-active { background: transparent; color: var(--ds-foreground-secondary); }
.topbar .sidebar-toggle.is-active:hover:not(:disabled) { background: var(--ds-surface-secondary); color: var(--ds-foreground-primary); }
.bar-left { display: flex; align-items: center; gap: var(--ds-space-md); min-width: 0; flex: 0 1 auto; overflow: hidden; }.bar-left .sidebar-toggle, .search-icon, .clear-query, .search-shell kbd, .semantic-toggle, .bar-right { flex-shrink: 0; }
.drawer-nav { display: flex; flex: none; align-items: center; gap: var(--ds-space-md); }
/* 18px Pond 收起边栏图标的外框右外沿（含描边半宽）距中心 (1.75 + 14.5 + 0.75 - 9) = 8px。
   外框与抽屉各有一道细边，以分隔线中心为锚点，保证图标右边线与下面侧边栏右边线对齐。 */
.drawer-nav.is-docked {
  --toggle-right-edge-offset: 8px;
  --drawer-border: var(--ds-border-width);
  --drawer-edge: calc(var(--window-rail-width) + var(--window-left-track) + var(--drawer-border) / 2);
  width: calc(var(--drawer-edge) - var(--traffic-inset) + var(--ds-size-xs) / 2 - var(--toggle-right-edge-offset));
}
/* 普通屏会把半像素细边绘制成一个物理像素。 */
@media (resolution < 2dppx) { .drawer-nav.is-docked { --drawer-border: 1px; } }
.drawer-nav.is-docked .sidebar-toggle { margin-left: auto; transform-origin: calc(50% + var(--toggle-right-edge-offset, 0px)) center; }
.sidebar-toggle-glyph { display: block; flex-shrink: 0; }
.title-cluster { display: inline-flex; align-items: center; min-width: 0; line-height: 1; }
.bar-left h1 { margin: 0; min-width: 0; overflow: hidden; text-overflow: ellipsis; font-family: Georgia, "Times New Roman", serif; font-size: var(--ds-text-title); font-weight: var(--ds-weight-regular); line-height: 1.25; letter-spacing: -.025em; color: var(--ds-foreground-primary); white-space: nowrap; }
.home-segments { display: flex; align-items: center; height: var(--ds-size-sm); padding: 2px; border-radius: var(--ds-radius-lg); background: var(--ds-surface-primary); gap: 2px; flex-shrink: 1; min-width: 0; overflow: hidden; }
.home-segments button { display: flex; align-items: center; gap: 4px; height: 24px; padding: 0 8px; border-radius: var(--ds-radius-md); font-size: var(--ds-text-mini); color: var(--ds-foreground-tertiary); white-space: nowrap; transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), color var(--ds-duration-fast) var(--ds-easing-standard); }
.home-segments button.is-active { background: transparent; color: var(--ds-foreground-primary); }
.search-shell { flex: 1 1 160px; max-width: 520px; min-width: 120px; margin-inline: auto; height: var(--ds-size-sm); display: flex; align-items: center; gap: var(--ds-space-sm); padding: 0 8px 0 4px; overflow: hidden; background: var(--ds-background-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-lg); transition: border-color var(--ds-duration-fast) var(--ds-easing-standard); }
.search-shell:focus-within { border-color: var(--ds-accent); box-shadow: inset 0 0 0 1px var(--ds-accent); }
.kind-select-wrap { position: relative; flex-shrink: 0; display: flex; align-items: center; }
.kind-select-wrap::after { content: ''; width: 1px; height: 14px; background: var(--ds-border-subtle); margin-left: 4px; flex-shrink: 0; }
.kind-trigger { display: inline-flex; gap: 4px; align-items: center; justify-content: center; height: 22px; padding: 0 6px; border-radius: var(--ds-radius-md); font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-mini); font-weight: var(--ds-weight-regular); color: var(--ds-foreground-secondary); white-space: nowrap; transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), color var(--ds-duration-fast) var(--ds-easing-standard); }
.kind-trigger:hover { background: var(--ds-surface-primary); color: var(--ds-foreground-primary); }
.kind-trigger.is-open { opacity: 0; }
.kind-chevron { transition: transform var(--ds-duration-modal-in) var(--ds-easing-modal-in); }
.kind-trigger.is-open .kind-chevron { transform: rotate(180deg); }
.kind-icon { display: none; }.search-icon { color: var(--ds-foreground-tertiary); }
.search-shell input { flex: 1; min-width: 0; background: transparent; border: 0; outline: 0; color: var(--ds-foreground-primary); font-size: var(--ds-text-body); }
.search-shell input::placeholder { color: var(--ds-foreground-tertiary); }.search-shell input::-webkit-search-cancel-button { -webkit-appearance: none; }
.clear-query { width: 24px; height: 24px; display: grid; place-items: center; color: var(--ds-foreground-tertiary); }
.search-shell kbd { border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-md); padding: 0 4px; font-size: var(--ds-text-micro); color: var(--ds-foreground-tertiary); font-family: inherit; }
.semantic-toggle { min-width: 36px; min-height: 24px; padding: 0 var(--ds-space-sm); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-md); background: transparent; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); transition: background-color var(--ds-duration-fast), color var(--ds-duration-fast), border-color var(--ds-duration-fast); }
.semantic-toggle.is-active { border-color: var(--ds-border-strong); background: var(--ds-background-elevated); color: var(--ds-foreground-primary); }
.bar-right { display: flex; align-items: center; gap: var(--ds-space-xs); }.bar-right .btn { height: var(--ds-size-sm); min-height: var(--ds-size-sm); padding: 0 10px; font-size: var(--ds-text-small); gap: 4px; }
.view-options-wrap { position: relative; }
.view-options { position: fixed; z-index: 170; display: flex; width: 280px; max-height: min(520px, calc(100dvh - 24px)); overflow-y: auto; padding: 16px; background: var(--ds-background-elevated); color: var(--ds-foreground-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-3xl); box-shadow: var(--ds-shadow-menu); flex-direction: column; gap: var(--ds-space-lg); overscroll-behavior: contain; transition: opacity var(--ds-duration-modal-out) var(--ds-easing-modal-out), transform var(--ds-duration-modal-out) var(--ds-easing-modal-out); }
.view-options.pop-open { opacity: 1; transition: opacity var(--ds-duration-modal-in) var(--ds-easing-modal-in), transform var(--ds-duration-modal-in) var(--ds-easing-modal-in); }
@starting-style { .view-options.pop-open { opacity: 0; transform: scale(.96); } }
.vo-section { display: flex; flex-direction: column; gap: var(--ds-space-sm); }.vo-label { font-size: var(--ds-text-small); font-weight: var(--ds-weight-medium); color: var(--ds-foreground-tertiary); }
.vo-grid { display: grid; grid-template-columns: repeat(4, 1fr); gap: var(--ds-space-xs); }
.vo-grid button { display: flex; flex-direction: column; align-items: center; gap: 4px; padding: 8px 4px; border-radius: var(--ds-radius-md); border: var(--ds-border-width) solid transparent; color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), color var(--ds-duration-fast) var(--ds-easing-standard); }
.vo-grid button:hover { background: var(--ds-surface-primary); }.vo-grid button.is-active { background: var(--ds-accent-tint); color: var(--ds-accent); border-color: var(--ds-accent); }
.vo-density { display: flex; align-items: center; gap: var(--ds-space-sm); color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); }.vo-density .magnetic-slider-wrap { flex: 1; }
.vo-section select { height: var(--ds-size-sm); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-md); background: var(--ds-background-elevated); color: var(--ds-foreground-primary); font-size: var(--ds-text-small); padding: 0 8px; }
.vo-row { flex-direction: row; align-items: center; justify-content: space-between; }
.vo-colors { display: grid; grid-template-columns: repeat(8, 1fr); gap: var(--ds-space-xs); }
.vo-colors button { width: 24px; height: 24px; border-radius: var(--ds-radius-md); border: var(--ds-border-width) solid var(--ds-border-strong); opacity: .88; transition: transform var(--ds-duration-release) var(--ds-easing-spring-ui), opacity var(--ds-duration-fast) var(--ds-easing-standard); }
.vo-colors button:hover { opacity: 1; transform: scale(1.1); }.vo-colors button:active { transform: scale(.94); transition-duration: var(--ds-duration-press); }
.vo-colors button.is-active { opacity: 1; box-shadow: inset 0 0 0 2px #fff, 0 0 0 1px var(--ds-accent); }
@media (prefers-reduced-motion: reduce) { .vo-colors button, .vo-colors button:hover, .vo-colors button:active { transform: none; transition: opacity var(--ds-duration-fast); } }
html[data-motion-paused='true'] .vo-colors button, html[data-motion-paused='true'] .vo-colors button:hover, html[data-motion-paused='true'] .vo-colors button:active { transform: none; transition: opacity var(--ds-duration-fast); }
@container (max-width: 760px) { .topbar { gap: var(--ds-space-sm); padding-right: var(--ds-space-md); }.kind-label, .search-shell kbd { display: none; }.kind-icon { display: inline-flex; }.search-shell { min-width: 112px; flex-basis: 132px; gap: var(--ds-space-xs); }.kind-trigger { padding: 0 4px; gap: 0; } }
@container (max-width: 640px) { .topbar { gap: var(--ds-space-xs); --traffic-inset: 138px; padding-right: var(--ds-space-sm); }.semantic-toggle { display: none; }.search-shell { min-width: 88px; flex-basis: 104px; }.bar-left h1 { max-width: 104px; }.mount-view-segments button { max-width: 72px; overflow: hidden; text-overflow: ellipsis; } }
</style>
<style>
/* 「全部类型」一体化弹簧展开卡片：左右边缘与搜索框左沿、短竖线严格齐平，原地向下弹开。 */
.kind-accordion { position: fixed; z-index: 160; display: flex; flex-direction: column; background: var(--ds-background-elevated); border: var(--ds-border-width) solid var(--ds-border-strong); border-radius: var(--ds-radius-lg); box-shadow: var(--ds-shadow-menu); overflow: hidden; transform-origin: top center; user-select: none; --app-region: no-drag; -webkit-app-region: no-drag; }
.kind-accordion-head { width: 100%; height: var(--kind-head-h, 26px); padding: 0 11px 0 10px; display: flex; align-items: center; justify-content: space-between; gap: 4px; font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-mini); font-weight: var(--ds-weight-medium); line-height: 1; color: var(--ds-foreground-primary); white-space: nowrap; flex-shrink: 0; }
.kind-accordion-label { flex: 1; text-align: left; }
.kind-accordion-chevron { transform: rotate(180deg); color: var(--ds-foreground-secondary); transition: transform 320ms cubic-bezier(0.22, 1.18, 0.36, 1); }
.kind-accordion-body { display: grid; grid-template-rows: 1fr; border-top: var(--ds-border-width) solid var(--ds-border-subtle); }
.kind-accordion-inner { min-height: 0; overflow: hidden; display: flex; flex-direction: column; gap: 2px; padding: var(--ds-space-xs); }
.kind-option { width: 100%; height: 26px; padding: 0 var(--ds-space-sm); border-radius: var(--ds-radius-md); display: flex; align-items: center; justify-content: space-between; gap: var(--ds-space-xs); font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-mini); font-weight: var(--ds-weight-regular); line-height: 1; color: var(--ds-foreground-secondary); text-align: left; white-space: nowrap; transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), color var(--ds-duration-fast) var(--ds-easing-standard); }
.kind-option:hover, .kind-option:focus-visible { background: var(--ds-surface-primary); color: var(--ds-foreground-primary); outline-offset: var(--ds-focus-inset); }
.kind-option.is-active { background: var(--ds-surface-secondary); color: var(--ds-foreground-primary); font-weight: var(--ds-weight-medium); }
.kind-check { color: var(--ds-accent); flex-shrink: 0; }
.kind-drawer-enter-active { transition: box-shadow 260ms var(--ds-easing-standard), border-color 220ms var(--ds-easing-standard); }
.kind-drawer-enter-active .kind-accordion-body { transition: grid-template-rows 380ms cubic-bezier(0.22, 1.22, 0.36, 1), opacity 180ms var(--ds-easing-decelerate); }
.kind-drawer-leave-active { transition: box-shadow 180ms var(--ds-easing-standard), opacity 160ms ease-in; }
.kind-drawer-leave-active .kind-accordion-body { transition: grid-template-rows 200ms cubic-bezier(0.4, 0, 1, 1), opacity 140ms ease-in; }
.kind-drawer-enter-from .kind-accordion-body,
.kind-drawer-leave-to .kind-accordion-body { grid-template-rows: 0fr; opacity: 0; }
.kind-drawer-enter-from,
.kind-drawer-leave-to { box-shadow: 0 0 0 0 transparent; }
.kind-drawer-enter-from .kind-accordion-chevron,
.kind-drawer-leave-to .kind-accordion-chevron { transform: rotate(0deg); }
@media (prefers-reduced-motion: reduce) { .kind-drawer-enter-active, .kind-drawer-leave-active, .kind-drawer-enter-active .kind-accordion-body, .kind-drawer-leave-active .kind-accordion-body, .kind-accordion-chevron, .kind-chevron { transition-duration: var(--ds-duration-fast); transition-timing-function: ease-out; }.kind-drawer-enter-from .kind-accordion-body, .kind-drawer-leave-to .kind-accordion-body { grid-template-rows: 1fr; } }
html[data-motion-paused='true'] .kind-drawer-enter-active .kind-accordion-body,
html[data-motion-paused='true'] .kind-drawer-leave-active .kind-accordion-body { transition-duration: var(--ds-duration-fast); transition-timing-function: ease-out; }
html[data-motion-paused='true'] .kind-drawer-enter-from .kind-accordion-body,
html[data-motion-paused='true'] .kind-drawer-leave-to .kind-accordion-body { grid-template-rows: 1fr; }
html[data-motion-paused='true'] .kind-chevron,
html[data-motion-paused='true'] .kind-accordion-chevron { transition: none; }
</style>
