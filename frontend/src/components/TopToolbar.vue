<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { GridViewMode, KindGroup, MountDTO, ScopeType, SearchSortBy } from '../types/ipc'
import type { MountViewOption } from '../utils/pluginSlot'
import { KIND_GROUP_OPTIONS, kindGroupLabel } from '../utils/format'
import IconSvg from './IconSvg.vue'
import MagneticSlider from './MagneticSlider.vue'
const props = withDefaults(defineProps<{
  scopeTitle: string; total: number; scope: ScopeType; assetsOnly: boolean; query: string; kindGroup: KindGroup
  scopePinned: boolean; scopePillLabel: string; activeSubPath: string; activeMount?: MountDTO | null
  selectedExts: string[]; selectedTags: string[]; inspectorOpen: boolean; loading: boolean; readOnly: boolean
  mountViews?: MountViewOption[]; activeMountViewKey?: string
  sidebarOpen?: boolean; gridView?: GridViewMode; gridDensity?: number; showCardTitles?: boolean; sortBy?: SearchSortBy
  selectedColors?: string[]; semanticEnabled?: boolean
  canNavBack?: boolean; canNavForward?: boolean; settingsOpen?: boolean
}>(), { sidebarOpen: true, gridView: 'masonry', gridDensity: 0.5, showCardTitles: true, sortBy: 'newest', selectedColors: () => [], semanticEnabled: true, canNavBack: false, canNavForward: false, settingsOpen: false })
const emit = defineEmits<{
  'update:query': [value: string]; 'update:kindGroup': [value: KindGroup]; 'toggle-assets-only': []; 'clear-scope-pin': []
  'clear-sub-path': []; 'open-save-smart-view': []; 'open-create-note': []; refresh: []; 'toggle-inspector': []; 'set-mount-view': [viewKey: string]
  'toggle-sidebar': []; 'update:gridView': [value: GridViewMode]; 'update:gridDensity': [value: number]
  'update:showCardTitles': [value: boolean]; 'update:sortBy': [value: SearchSortBy]; 'toggle-color': [color: string]
  'update:semanticEnabled': [value: boolean]; 'search-submit': []; 'view-options-open': [open: boolean]; 'kind-menu-open': [open: boolean]
  'nav-back': []; 'nav-forward': []
}>()
const searchInput = ref<HTMLInputElement | null>(null), viewOptionsOpen = ref(false)
const viewOptionsRef = ref<HTMLElement | null>(null), viewOptionsTrigger = ref<HTMLButtonElement | null>(null)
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
const onWindowResize = () => { if (kindMenuOpen.value) positionKindMenu() }
const hasFilters = computed(() => Boolean(props.query.trim() || props.kindGroup || props.selectedExts.length || props.selectedTags.length || props.selectedColors.length))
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
const onViewOptionsNativeToggle = (e: Event) => { const open = (e as ToggleEvent).newState === 'open'; viewOptionsOpen.value = open; emit('view-options-open', open) }
const closeOnEscape = (e: KeyboardEvent) => { if (e.key === 'Escape') { viewOptionsOpen.value = false; emit('view-options-open', false) } }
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
watch(() => [props.scope, props.query, props.activeMountViewKey, props.mountViews?.length], () => void measureMountPill())
onMounted(() => { void measureMountPill(); window.addEventListener('pointerdown', onKindOutsideDown); window.addEventListener('resize', onWindowResize); if (typeof ResizeObserver !== 'undefined') { ro = new ResizeObserver(() => void measureMountPill()); if (mountSegmentsRef.value) ro.observe(mountSegmentsRef.value) } })
onBeforeUnmount(() => { ro?.disconnect(); window.removeEventListener('pointerdown', onKindOutsideDown); window.removeEventListener('resize', onWindowResize); kindMenuOpen.value = false; emit('kind-menu-open', false); viewOptionsOpen.value = false; emit('view-options-open', false) })
defineExpose({ focusSearch: () => { searchInput.value?.focus(); searchInput.value?.select() }, closeViewOptions: () => { document.getElementById('pond-view-options')?.hidePopover() } })
</script>
<template>
  <header class="top-wrap"><div class="topbar">
    <div class="bar-left">
      <button type="button" class="icon-btn sidebar-toggle" :class="{ 'is-active': sidebarOpen && !settingsOpen }" :aria-pressed="sidebarOpen && !settingsOpen" :aria-label="settingsOpen ? '返回工作区' : '切换次级导航栏'" @click="emit('toggle-sidebar')"><IconSvg name="panel-left" :size="16" /></button>
      <div class="title-cluster"><h1>assetry</h1></div>
      <div class="history-nav" role="group" aria-label="历史导航">
        <button type="button" class="icon-btn nav-arrow-btn" :disabled="!canNavBack" aria-label="后退" title="后退" @click="emit('nav-back')"><IconSvg name="arrow-left" :size="15" /></button>
        <button type="button" class="icon-btn nav-arrow-btn" :disabled="!canNavForward" aria-label="前进" title="前进" @click="emit('nav-forward')"><IconSvg name="arrow-right" :size="15" /></button>
      </div>
      <button v-if="!settingsOpen && scope !== 'collections' && scope !== 'assets'" type="button" class="assets-pill" title="仅看精选" :class="{ 'is-active': assetsOnly }" :aria-pressed="assetsOnly" @click="emit('toggle-assets-only')"><IconSvg name="spark" :size="14" /><span class="pill-label">仅看精选</span></button>
      <div v-if="!settingsOpen && mountViews?.length" ref="mountSegmentsRef" class="home-segments ds-segments mount-view-segments" role="group" aria-label="文件夹插件视图" @keydown="onSegmentKeydown"><span v-if="mountPillStyle" class="ds-segment-pill" aria-hidden="true" :style="mountPillStyle" /><button type="button" :class="{ 'is-active': !activeMountViewKey }" :aria-pressed="!activeMountViewKey" @click="emit('set-mount-view', '')">默认视图</button><button v-for="v in mountViews" :key="v.key" type="button" :class="{ 'is-active': activeMountViewKey === v.key }" :aria-pressed="activeMountViewKey === v.key" :title="`${v.pluginName} · ${v.title}`" @click="emit('set-mount-view', v.key)">{{ v.title }}</button></div>
    </div>
    <div v-if="!settingsOpen" class="search-shell" role="search"><div class="kind-select-wrap"><button ref="kindTriggerRef" type="button" class="kind-trigger" :class="{ 'is-open': kindMenuOpen }" aria-haspopup="listbox" :aria-expanded="kindMenuOpen" aria-label="按类型筛选" @click="toggleKindMenu"><IconSvg name="filter" class="kind-icon" :size="14" /><span class="kind-label">{{ kindGroupLabel(kindGroup) }}</span><IconSvg name="chevron-down" class="kind-chevron" :size="13" /></button><Teleport to="body"><Transition name="kind-drawer" :duration="{ enter: 400, leave: 220 }"><div v-if="kindMenuOpen" ref="kindMenuRef" class="kind-accordion" :style="kindMenuStyle" @keydown="onKindMenuKeydown"><button type="button" class="kind-accordion-head" :aria-label="`收起${kindGroupLabel(kindGroup)}菜单`" @click="closeKindMenu(true)"><span class="kind-accordion-label">{{ kindGroupLabel(kindGroup) }}</span><IconSvg name="chevron-down" class="kind-accordion-chevron" :size="13" /></button><div class="kind-accordion-body"><div class="kind-accordion-inner" role="listbox" aria-label="类型筛选"><button v-for="o in KIND_GROUP_OPTIONS" :key="o.value" type="button" role="option" class="kind-option" :class="{ 'is-active': kindGroup === o.value }" :aria-selected="kindGroup === o.value" @click="selectKindOption(o.value)"><span>{{ o.label }}</span><IconSvg v-if="kindGroup === o.value" name="check" :size="12" class="kind-check" /></button></div></div></div></Transition></Teleport></div><IconSvg name="search" class="search-icon" :size="14" /><input ref="searchInput" type="search" :value="query" aria-label="搜索资产" @input="emit('update:query', ($event.target as HTMLInputElement).value)" @keydown.enter="submitSearch" @keydown.escape="onSearchEscape" /><button type="button" class="semantic-toggle" :class="{ 'is-active': semanticEnabled }" :aria-pressed="semanticEnabled" aria-label="语义混合检索" title="关键词即时返回，停顿后按语义重排" @click="emit('update:semanticEnabled', !semanticEnabled)">语义</button><button v-if="query" type="button" class="clear-query" aria-label="清空搜索" @click="emit('update:query', '')"><IconSvg name="close" :size="14" /></button><button v-if="hasFilters" type="button" class="save-view" @click="emit('open-save-smart-view')">存视图</button><kbd v-else>⌘F</kbd></div>
    <div v-if="!settingsOpen" class="bar-right">
      <button type="button" class="icon-btn color-btn" :class="{ 'is-active': selectedColors.length }" aria-label="按主色筛选" title="按主色筛选" @click="emit('toggle-color', selectedColors.length ? '' : colorSwatches[9])"><IconSvg name="swatch" :size="16" /></button>
      <div ref="viewOptionsRef" class="view-options-wrap" @keydown="closeOnEscape">
        <button ref="viewOptionsTrigger" type="button" class="icon-btn" :class="{ 'is-active': viewOptionsOpen }" :aria-expanded="viewOptionsOpen" aria-haspopup="dialog" aria-label="视图调节" title="视图调节：瀑布流 / 等格 / 等高 / 列表" popovertarget="pond-view-options" @click="positionViewOptions"><IconSvg name="sliders" :size="16" /></button>
        <div id="pond-view-options" popover class="view-options ds-pop" role="dialog" aria-label="视图调节面板" :style="viewOptionsPosition" @toggle="onViewOptionsNativeToggle">
          <div class="vo-section"><span class="vo-label">视图</span><div class="vo-grid"><button v-for="o in viewOptions" :key="o.value" type="button" :class="{ 'is-active': gridView === o.value }" :aria-pressed="gridView === o.value" @click="emit('update:gridView', o.value)"><IconSvg :name="o.icon" /><span>{{ o.label }}</span></button></div></div>
          <div class="vo-section"><span class="vo-label" id="vo-density-label">卡片密度</span><div class="vo-density"><span>紧凑</span><MagneticSlider :model-value="gridDensity" :min="0" :max="1" :step="0.01" :default-value="0.5" label="卡片密度" @update:model-value="emit('update:gridDensity', $event)" /><span>宽松</span></div></div>
          <div class="vo-section"><label class="vo-label" for="vo-sort">排序</label><select id="vo-sort" :value="sortBy" @change="emit('update:sortBy', ($event.target as HTMLSelectElement).value as SearchSortBy)"><option v-for="o in sortOptions" :key="o.value" :value="o.value">{{ o.label }}</option></select></div>
          <div class="vo-section vo-row"><span class="vo-label">显示卡片标题</span><button type="button" role="switch" :aria-checked="showCardTitles" class="vo-switch" :class="{ 'is-on': showCardTitles }" @click="emit('update:showCardTitles', !showCardTitles)"><span /></button></div>
          <div class="vo-section"><span class="vo-label">主色筛选</span><div class="vo-colors"><button v-for="c in colorSwatches" :key="c" type="button" :style="{ backgroundColor: c }" :class="{ 'is-active': selectedColors.includes(c) }" :aria-label="`按主色 ${c} 筛选`" :aria-pressed="selectedColors.includes(c)" @click="emit('toggle-color', c)" /></div></div>
        </div>
      </div>
      <button type="button" class="btn btn-primary" title="记一条" aria-label="记一条" :disabled="readOnly" @click="emit('open-create-note')"><IconSvg name="plus" :size="15" /><span class="create-label">记一条</span></button>
      <button type="button" class="icon-btn" :class="{ 'is-spinning': loading }" aria-label="刷新当前视图" @click="emit('refresh')"><IconSvg name="refresh" :size="16" class="ds-refresh" /></button>
      <button type="button" class="icon-btn" :class="{ 'is-active': inspectorOpen }" :aria-pressed="inspectorOpen" aria-label="切换右侧检查器" @click="emit('toggle-inspector')"><IconSvg name="panel-right" :size="16" /></button>
    </div>
  </div>
  </header>
</template>
<style scoped>
.top-wrap { container-type: inline-size; grid-row: 1; grid-column: 1 / -1; flex-shrink: 0; background: transparent; user-select: none; -webkit-app-region: drag; }
.topbar { height: var(--window-bar-height, 51px); padding: 0 var(--ds-space-lg) 0 91px; display: flex; align-items: center; gap: var(--ds-space-lg); }
.topbar :is(button, input, select, .search-shell, .view-options-wrap) { -webkit-app-region: no-drag; }
.topbar .sidebar-toggle { min-width: var(--ds-size-xs); min-height: var(--ds-size-xs); width: var(--ds-size-xs); height: var(--ds-size-xs); color: var(--ds-foreground-secondary); background: transparent; }
.topbar .sidebar-toggle:hover:not(:disabled) { background: var(--ds-surface-secondary); color: var(--ds-foreground-primary); }
.topbar .sidebar-toggle.is-active { background: transparent; color: var(--ds-foreground-secondary); }
.topbar .sidebar-toggle.is-active:hover:not(:disabled) { background: var(--ds-surface-secondary); color: var(--ds-foreground-primary); }
.bar-left { display: flex; align-items: center; gap: var(--ds-space-md); min-width: 0; flex: 0 1 auto; overflow: hidden; } .bar-left .sidebar-toggle, .title-cluster, .history-nav, .search-icon, .clear-query, .search-shell kbd, .save-view, .semantic-toggle, .bar-right { flex-shrink: 0; }
.title-cluster { display: inline-flex; align-items: center; min-width: 0; line-height: 1; }
.bar-left h1 { margin: 0; min-width: 0; overflow: hidden; text-overflow: ellipsis; font-family: var(--ds-ui-font-family); font-size: var(--ds-text-heading); font-weight: var(--ds-weight-semibold); line-height: 1; letter-spacing: -.015em; color: var(--ds-foreground-primary); white-space: nowrap; }
.history-nav { display: inline-flex; align-items: center; gap: var(--ds-space-2xs); margin-left: var(--ds-space-2xs); }
.nav-arrow-btn { min-width: var(--ds-size-xs); min-height: var(--ds-size-xs); width: var(--ds-size-xs); height: var(--ds-size-xs); color: var(--ds-foreground-secondary); }
.nav-arrow-btn:disabled { opacity: .34; }
.assets-pill { display: flex; align-items: center; gap: 4px; flex-shrink: 0; height: var(--ds-size-sm); padding: 0 8px; border-radius: var(--ds-radius-full); color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); white-space: nowrap; transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), color var(--ds-duration-fast) var(--ds-easing-standard); }
.assets-pill:hover:not(:disabled) { background: var(--ds-surface-primary); color: var(--ds-foreground-primary); } .assets-pill.is-active { color: var(--ds-accent); background: var(--ds-accent-tint); }
.home-segments { display: flex; align-items: center; height: var(--ds-size-sm); padding: 2px; border-radius: var(--ds-radius-lg); background: var(--ds-surface-primary); gap: 2px; flex-shrink: 1; min-width: 0; overflow: hidden; }
.home-segments button { display: flex; align-items: center; gap: 4px; height: 24px; padding: 0 8px; border-radius: var(--ds-radius-md); font-size: var(--ds-text-mini); color: var(--ds-foreground-tertiary); white-space: nowrap; transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), color var(--ds-duration-fast) var(--ds-easing-standard); }
.home-segments button.is-active { background: transparent; color: var(--ds-foreground-primary); }
.search-shell { flex: 1 1 220px; max-width: 520px; min-width: 180px; margin-inline: auto; height: var(--ds-size-sm); display: flex; align-items: center; gap: var(--ds-space-sm); padding: 0 8px 0 4px; overflow: hidden; background: var(--ds-background-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-lg); transition: border-color var(--ds-duration-fast) var(--ds-easing-standard); }
.search-shell:focus-within { border-color: var(--ds-accent); box-shadow: inset 0 0 0 1px var(--ds-accent); }
.kind-select-wrap { position: relative; flex-shrink: 0; display: flex; align-items: center; }
.kind-select-wrap::after { content: ''; width: 1px; height: 14px; background: var(--ds-border-subtle); margin-left: 4px; flex-shrink: 0; }
.kind-trigger { display: inline-flex; gap: 4px; align-items: center; justify-content: center; height: 22px; padding: 0 6px; border-radius: var(--ds-radius-md); font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-mini); font-weight: var(--ds-weight-regular); color: var(--ds-foreground-secondary); white-space: nowrap; transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), color var(--ds-duration-fast) var(--ds-easing-standard); }
.kind-trigger:hover { background: var(--ds-surface-primary); color: var(--ds-foreground-primary); }
.kind-trigger.is-open { opacity: 0; }
.kind-chevron { transition: transform var(--ds-duration-modal-in) var(--ds-easing-modal-in); }
.kind-trigger.is-open .kind-chevron { transform: rotate(180deg); }
.kind-icon { display: none; } .search-icon { color: var(--ds-foreground-tertiary); }
.search-shell input { flex: 1; min-width: 0; background: transparent; border: 0; outline: 0; color: var(--ds-foreground-primary); font-size: var(--ds-text-body); }
.search-shell input::placeholder { color: var(--ds-foreground-tertiary); } .search-shell input::-webkit-search-cancel-button { -webkit-appearance: none; }
.clear-query { width: 24px; height: 24px; display: grid; place-items: center; color: var(--ds-foreground-tertiary); }
.search-shell kbd { border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-md); padding: 0 4px; font-size: var(--ds-text-micro); color: var(--ds-foreground-tertiary); font-family: inherit; }
.save-view { color: var(--ds-accent); font-size: var(--ds-text-micro); white-space: nowrap; }
.semantic-toggle { min-width: 36px; min-height: 24px; padding: 0 var(--ds-space-sm); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-md); background: transparent; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); transition: background-color var(--ds-duration-fast), color var(--ds-duration-fast), border-color var(--ds-duration-fast); }
.semantic-toggle.is-active { border-color: var(--ds-border-strong); background: var(--ds-background-elevated); color: var(--ds-foreground-primary); }
.bar-right { display: flex; align-items: center; gap: var(--ds-space-xs); } .bar-right .btn { height: var(--ds-size-sm); min-height: var(--ds-size-sm); padding: 0 10px; font-size: var(--ds-text-small); gap: 4px; }
.view-options-wrap { position: relative; }
.view-options { position: fixed; width: 280px; max-height: min(520px, calc(100dvh - 24px)); overflow-y: auto; padding: 16px; background: var(--ds-background-elevated); color: var(--ds-foreground-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-3xl); box-shadow: var(--ds-shadow-menu); flex-direction: column; gap: var(--ds-space-lg); overscroll-behavior: contain; transition: opacity var(--ds-duration-modal-out) var(--ds-easing-modal-out), transform var(--ds-duration-modal-out) var(--ds-easing-modal-out); }
.view-options:popover-open { display: flex; opacity: 1; transition: opacity var(--ds-duration-modal-in) var(--ds-easing-modal-in), transform var(--ds-duration-modal-in) var(--ds-easing-modal-in); }
@starting-style { .view-options:popover-open { opacity: 0; transform: scale(.96); } }
@supports (position-area: block-end) { .view-options { inset: auto; margin: 0; position-area: block-end span-inline-end; position-try-fallbacks: flip-block, flip-inline, flip-block flip-inline; } }
.vo-section { display: flex; flex-direction: column; gap: var(--ds-space-sm); } .vo-label { font-size: var(--ds-text-small); font-weight: var(--ds-weight-medium); color: var(--ds-foreground-tertiary); }
.vo-grid { display: grid; grid-template-columns: repeat(4, 1fr); gap: var(--ds-space-xs); }
.vo-grid button { display: flex; flex-direction: column; align-items: center; gap: 4px; padding: 8px 4px; border-radius: var(--ds-radius-md); border: var(--ds-border-width) solid transparent; color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), color var(--ds-duration-fast) var(--ds-easing-standard); }
.vo-grid button:hover { background: var(--ds-surface-primary); } .vo-grid button.is-active { background: var(--ds-accent-tint); color: var(--ds-accent); border-color: var(--ds-accent); }
.vo-density { display: flex; align-items: center; gap: var(--ds-space-sm); color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); } .vo-density .magnetic-slider-wrap { flex: 1; }
.vo-section select { height: var(--ds-size-sm); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-md); background: var(--ds-background-elevated); color: var(--ds-foreground-primary); font-size: var(--ds-text-small); padding: 0 8px; }
.vo-row { flex-direction: row; align-items: center; justify-content: space-between; }
.vo-switch { width: 36px; height: 24px; border-radius: var(--ds-radius-full); border: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-surface-tertiary); padding: 3px; display: flex; align-items: center; transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), border-color var(--ds-duration-fast) var(--ds-easing-standard); }
.vo-switch > span { width: 16px; height: 16px; border-radius: var(--ds-radius-full); background: #fff; box-shadow: 0 1px 2px rgba(0,0,0,.2); transition: transform var(--ds-duration-spring-ui) var(--ds-easing-spring-ui); }
[data-theme='dark'] .vo-switch { background: rgba(255,255,255,.2); border-color: rgba(255,255,255,.12); } .vo-switch.is-on, [data-theme='dark'] .vo-switch.is-on { background: var(--ds-accent); border-color: transparent; } .vo-switch.is-on > span { transform: translateX(12px); }
.vo-colors { display: grid; grid-template-columns: repeat(8, 1fr); gap: var(--ds-space-xs); }
.vo-colors button { width: 24px; height: 24px; border-radius: var(--ds-radius-md); border: var(--ds-border-width) solid var(--ds-border-strong); opacity: .88; transition: transform var(--ds-duration-release) var(--ds-easing-spring-ui), opacity var(--ds-duration-fast) var(--ds-easing-standard); }
.vo-colors button:hover { opacity: 1; transform: scale(1.1); } .vo-colors button:active { transform: scale(.94); transition-duration: var(--ds-duration-press); }
.vo-colors button.is-active { opacity: 1; box-shadow: inset 0 0 0 2px #fff, 0 0 0 1px var(--ds-accent); }
@media (prefers-reduced-motion: no-preference) { html:not([data-motion-paused='true']) .is-spinning :deep(.ds-refresh) { animation: ds-rotate .8s linear infinite; } }
@media (prefers-reduced-motion: reduce) { .vo-colors button, .vo-colors button:hover, .vo-colors button:active { transform: none; transition: opacity var(--ds-duration-fast); } }
html[data-motion-paused='true'] .vo-colors button, html[data-motion-paused='true'] .vo-colors button:hover, html[data-motion-paused='true'] .vo-colors button:active { transform: none; transition: opacity var(--ds-duration-fast); }
@container (max-width: 960px) { .pill-label, .seg-label { display: none; } .assets-pill { width: var(--ds-size-sm); height: var(--ds-size-sm); padding: 0; border-radius: var(--ds-radius-md); } }
@container (max-width: 820px) { .topbar { gap: var(--ds-space-sm); } .create-label, .kind-label, .search-shell kbd { display: none; } .kind-icon { display: inline-flex; } .bar-right .btn { width: var(--ds-size-sm); padding: 0; } .search-shell { min-width: 120px; flex-basis: 140px; } .kind-trigger { padding: 0 4px; gap: 0; } }
@container (max-width: 700px) { .semantic-toggle, .color-btn { display: none; } .search-shell { min-width: 96px; flex-basis: 112px; } .bar-left h1 { max-width: 120px; } .mount-view-segments button { max-width: 76px; overflow: hidden; text-overflow: ellipsis; } }
@media (max-width: 1060px) { .topbar { flex-wrap: wrap; height: auto; padding: 8px 12px 8px 88px; gap: 8px; } .bar-left { flex: 1; } .search-shell { order: 3; flex-basis: 100%; max-width: none; margin-inline: 0; } }
</style>
<style>
/* 「全部类型」一体化弹簧展开卡片：左右边缘与搜索框左沿、短竖线严格齐平，原地向下弹开。 */
.kind-accordion {
  position: fixed;
  z-index: 160;
  display: flex;
  flex-direction: column;
  background: var(--ds-background-elevated);
  border: var(--ds-border-width) solid var(--ds-border-strong);
  border-radius: var(--ds-radius-lg);
  box-shadow: var(--ds-shadow-menu);
  overflow: hidden;
  transform-origin: top center;
  user-select: none;
  -webkit-app-region: no-drag;
}
.kind-accordion-head {
  width: 100%;
  height: var(--kind-head-h, 26px);
  padding: 0 11px 0 10px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 4px;
  font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif;
  font-size: var(--ds-text-mini);
  font-weight: var(--ds-weight-medium);
  line-height: 1;
  color: var(--ds-foreground-primary);
  white-space: nowrap;
  flex-shrink: 0;
}
.kind-accordion-label { flex: 1; text-align: left; }
.kind-accordion-chevron { transform: rotate(180deg); color: var(--ds-foreground-secondary); transition: transform 320ms cubic-bezier(0.22, 1.18, 0.36, 1); }
.kind-accordion-body {
  display: grid;
  grid-template-rows: 1fr;
  border-top: var(--ds-border-width) solid var(--ds-border-subtle);
}
.kind-accordion-inner {
  min-height: 0;
  overflow: hidden;
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: var(--ds-space-xs);
}
.kind-option {
  width: 100%;
  height: 26px;
  padding: 0 var(--ds-space-sm);
  border-radius: var(--ds-radius-md);
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--ds-space-xs);
  font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif;
  font-size: var(--ds-text-mini);
  font-weight: var(--ds-weight-regular);
  line-height: 1;
  color: var(--ds-foreground-secondary);
  text-align: left;
  white-space: nowrap;
  transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), color var(--ds-duration-fast) var(--ds-easing-standard);
}
.kind-option:hover, .kind-option:focus-visible { background: var(--ds-surface-primary); color: var(--ds-foreground-primary); outline: none; }
.kind-option.is-active { background: var(--ds-surface-secondary); color: var(--ds-foreground-primary); font-weight: var(--ds-weight-medium); }
.kind-check { color: var(--ds-accent); flex-shrink: 0; }
.kind-drawer-enter-active {
  transition: box-shadow 260ms var(--ds-easing-standard), border-color 220ms var(--ds-easing-standard);
}
.kind-drawer-enter-active .kind-accordion-body {
  transition: grid-template-rows 380ms cubic-bezier(0.22, 1.22, 0.36, 1), opacity 180ms var(--ds-easing-decelerate);
}
.kind-drawer-leave-active {
  transition: box-shadow 180ms var(--ds-easing-standard), opacity 160ms ease-in;
}
.kind-drawer-leave-active .kind-accordion-body {
  transition: grid-template-rows 200ms cubic-bezier(0.4, 0, 1, 1), opacity 140ms ease-in;
}
.kind-drawer-enter-from .kind-accordion-body,
.kind-drawer-leave-to .kind-accordion-body {
  grid-template-rows: 0fr;
  opacity: 0;
}
.kind-drawer-enter-from,
.kind-drawer-leave-to {
  box-shadow: 0 0 0 0 transparent;
}
.kind-drawer-enter-from .kind-accordion-chevron,
.kind-drawer-leave-to .kind-accordion-chevron {
  transform: rotate(0deg);
}
@media (prefers-reduced-motion: reduce) {
  .kind-drawer-enter-active, .kind-drawer-leave-active,
  .kind-drawer-enter-active .kind-accordion-body, .kind-drawer-leave-active .kind-accordion-body,
  .kind-accordion-chevron, .kind-chevron { transition-duration: var(--ds-duration-fast); transition-timing-function: ease-out; }
  .kind-drawer-enter-from .kind-accordion-body, .kind-drawer-leave-to .kind-accordion-body { grid-template-rows: 1fr; }
}
html[data-motion-paused='true'] .kind-drawer-enter-active .kind-accordion-body,
html[data-motion-paused='true'] .kind-drawer-leave-active .kind-accordion-body { transition-duration: var(--ds-duration-fast); transition-timing-function: ease-out; }
html[data-motion-paused='true'] .kind-drawer-enter-from .kind-accordion-body,
html[data-motion-paused='true'] .kind-drawer-leave-to .kind-accordion-body { grid-template-rows: 1fr; }
html[data-motion-paused='true'] .kind-chevron,
html[data-motion-paused='true'] .kind-accordion-chevron { transition: none; }
</style>
