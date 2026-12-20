<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { ExtCountDTO, GridViewMode, KindGroup, MountDTO, ScopeType, SearchSortBy, TagCountDTO } from '../types/ipc'
import type { MountViewOption } from '../utils/pluginSlot'
import { KIND_GROUP_OPTIONS, kindGroupLabel } from '../utils/format'
import IconSvg from './IconSvg.vue'
import MagneticSlider from './MagneticSlider.vue'
const props = withDefaults(defineProps<{
  scopeTitle: string; total: number; scope: ScopeType; assetsOnly: boolean; query: string; kindGroup: KindGroup
  scopePinned: boolean; scopePillLabel: string; activeSubPath: string; activeMount?: MountDTO | null
  selectedExts: string[]; selectedTags: string[]; availableExts: ExtCountDTO[]; topTags: TagCountDTO[]
  inspectorOpen: boolean; loading: boolean; readOnly: boolean; mountViews?: MountViewOption[]; activeMountViewKey?: string
  sidebarOpen?: boolean; gridView?: GridViewMode; gridDensity?: number; showCardTitles?: boolean; sortBy?: SearchSortBy
  selectedColors?: string[]; semanticEnabled?: boolean
}>(), { sidebarOpen: true, gridView: 'masonry', gridDensity: 0.5, showCardTitles: true, sortBy: 'newest', selectedColors: () => [], semanticEnabled: true })
const emit = defineEmits<{
  'update:query': [value: string]; 'update:kindGroup': [value: KindGroup]; 'toggle-assets-only': []; 'clear-scope-pin': []
  'clear-sub-path': []; 'toggle-ext': [ext: string]; 'toggle-tag': [tag: string]; 'clear-filters': []
  'open-save-smart-view': []; 'open-create-note': []; refresh: []; 'toggle-inspector': []; 'set-mount-view': [viewKey: string]
  'toggle-sidebar': []; 'update:gridView': [value: GridViewMode]; 'update:gridDensity': [value: number]
  'update:showCardTitles': [value: boolean]; 'update:sortBy': [value: SearchSortBy]; 'toggle-color': [color: string]
  'update:semanticEnabled': [value: boolean]; 'search-submit': []; 'view-options-open': [open: boolean]
}>()
const searchInput = ref<HTMLInputElement | null>(null), showAllExts = ref(false), viewOptionsOpen = ref(false)
const viewOptionsRef = ref<HTMLElement | null>(null), viewOptionsTrigger = ref<HTMLButtonElement | null>(null)
const hasFilters = computed(() => Boolean(props.query.trim() || props.kindGroup || props.selectedExts.length || props.selectedTags.length || props.selectedColors.length))
const visibleExts = computed(() => showAllExts.value ? props.availableExts : props.availableExts.slice(0, 6))
const showSecondary = computed(() => Boolean(props.kindGroup || props.selectedExts.length || props.selectedTags.length || props.selectedColors.length || (props.query.trim() && (props.availableExts.length || props.topTags.length))))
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
onMounted(() => { void measureMountPill(); if (typeof ResizeObserver !== 'undefined') { ro = new ResizeObserver(() => void measureMountPill()); if (mountSegmentsRef.value) ro.observe(mountSegmentsRef.value) } })
onBeforeUnmount(() => { ro?.disconnect(); viewOptionsOpen.value = false; emit('view-options-open', false) })
defineExpose({ focusSearch: () => { searchInput.value?.focus(); searchInput.value?.select() }, closeViewOptions: () => { document.getElementById('pond-view-options')?.hidePopover() } })
</script>
<template>
  <header class="top-wrap"><div class="topbar" :class="{ 'is-sidebar-collapsed': !sidebarOpen }">
    <div class="bar-left"><button v-if="!sidebarOpen" type="button" class="icon-btn sidebar-toggle" :aria-pressed="sidebarOpen" aria-label="切换左侧导航栏" @click="emit('toggle-sidebar')"><IconSvg name="panel-left" /></button><h1>{{ scopeTitle }}</h1><span class="scope-total">{{ total }}</span><button v-if="scope !== 'collections' && scope !== 'assets'" type="button" class="assets-pill" title="仅看精选" :class="{ 'is-active': assetsOnly }" :aria-pressed="assetsOnly" @click="emit('toggle-assets-only')"><IconSvg name="spark" /><span class="pill-label">仅看精选</span></button><div v-if="mountViews?.length" ref="mountSegmentsRef" class="home-segments ds-segments mount-view-segments" role="group" aria-label="文件夹插件视图" @keydown="onSegmentKeydown"><span v-if="mountPillStyle" class="ds-segment-pill" aria-hidden="true" :style="mountPillStyle" /><button type="button" :class="{ 'is-active': !activeMountViewKey }" :aria-pressed="!activeMountViewKey" @click="emit('set-mount-view', '')">默认视图</button><button v-for="v in mountViews" :key="v.key" type="button" :class="{ 'is-active': activeMountViewKey === v.key }" :aria-pressed="activeMountViewKey === v.key" :title="`${v.pluginName} · ${v.title}`" @click="emit('set-mount-view', v.key)">{{ v.title }}</button></div></div>
    <search class="search-shell"><label class="kind-select-wrap"><span class="sr-only">按类型筛选</span><select :value="kindGroup" @change="emit('update:kindGroup', ($event.target as HTMLSelectElement).value as KindGroup)"><option v-for="o in KIND_GROUP_OPTIONS" :key="o.value" :value="o.value">{{ o.label }}</option></select><span aria-hidden="true"><IconSvg name="filter" class="kind-icon" /><span class="kind-label">{{ kindGroupLabel(kindGroup) }}</span><IconSvg name="chevron-down" /></span></label><IconSvg name="search" class="search-icon" /><input ref="searchInput" type="search" :value="query" aria-label="搜索资产" @input="emit('update:query', ($event.target as HTMLInputElement).value)" @keydown.enter="submitSearch" @keydown.escape="onSearchEscape" /><button v-if="scope !== 'triage'" type="button" class="semantic-toggle" :class="{ 'is-active': semanticEnabled }" :aria-pressed="semanticEnabled" aria-label="语义混合检索" title="关键词即时返回，停顿后按语义重排" @click="emit('update:semanticEnabled', !semanticEnabled)">语义</button><button v-if="query" type="button" class="clear-query" aria-label="清空搜索" @click="emit('update:query', '')"><IconSvg name="close" /></button><button v-if="hasFilters" type="button" class="save-view" @click="emit('open-save-smart-view')">存视图</button><kbd v-else>⌘F</kbd></search>
    <div class="bar-right">
      <button type="button" class="icon-btn color-btn" :class="{ 'is-active': selectedColors.length }" aria-label="按主色筛选" title="按主色筛选" @click="emit('toggle-color', selectedColors.length ? '' : colorSwatches[9])"><IconSvg name="swatch" /></button>
      <div ref="viewOptionsRef" class="view-options-wrap" @keydown="closeOnEscape">
        <button ref="viewOptionsTrigger" type="button" class="icon-btn" :class="{ 'is-active': viewOptionsOpen }" :aria-expanded="viewOptionsOpen" aria-haspopup="dialog" aria-label="视图调节" title="视图调节：瀑布流 / 等格 / 等高 / 列表" popovertarget="pond-view-options" @click="positionViewOptions"><IconSvg name="sliders" /></button>
        <div id="pond-view-options" popover class="view-options ds-pop" role="dialog" aria-label="视图调节面板" :style="viewOptionsPosition" @toggle="onViewOptionsNativeToggle">
          <div class="vo-section"><span class="vo-label">视图</span><div class="vo-grid"><button v-for="o in viewOptions" :key="o.value" type="button" :class="{ 'is-active': gridView === o.value }" :aria-pressed="gridView === o.value" @click="emit('update:gridView', o.value)"><IconSvg :name="o.icon" /><span>{{ o.label }}</span></button></div></div>
          <div class="vo-section"><span class="vo-label" id="vo-density-label">卡片密度</span><div class="vo-density"><span>紧凑</span><MagneticSlider :model-value="gridDensity" :min="0" :max="1" :step="0.01" :default-value="0.5" label="卡片密度" @update:model-value="emit('update:gridDensity', $event)" /><span>宽松</span></div></div>
          <div class="vo-section"><label class="vo-label" for="vo-sort">排序</label><select id="vo-sort" :value="sortBy" @change="emit('update:sortBy', ($event.target as HTMLSelectElement).value as SearchSortBy)"><option v-for="o in sortOptions" :key="o.value" :value="o.value">{{ o.label }}</option></select></div>
          <div class="vo-section vo-row"><span class="vo-label">显示卡片标题</span><button type="button" role="switch" :aria-checked="showCardTitles" class="vo-switch" :class="{ 'is-on': showCardTitles }" @click="emit('update:showCardTitles', !showCardTitles)"><span /></button></div>
          <div class="vo-section"><span class="vo-label">主色筛选</span><div class="vo-colors"><button v-for="c in colorSwatches" :key="c" type="button" :style="{ backgroundColor: c }" :class="{ 'is-active': selectedColors.includes(c) }" :aria-label="`按主色 ${c} 筛选`" :aria-pressed="selectedColors.includes(c)" @click="emit('toggle-color', c)" /></div></div>
        </div>
      </div>
      <button type="button" class="btn btn-primary" title="记一条" aria-label="记一条" :disabled="readOnly" @click="emit('open-create-note')"><IconSvg name="plus" /><span class="create-label">记一条</span></button>
      <button type="button" class="icon-btn" :class="{ 'is-spinning': loading }" aria-label="刷新当前视图" @click="emit('refresh')"><IconSvg name="refresh" class="ds-refresh" /></button>
      <button type="button" class="icon-btn" :class="{ 'is-active': inspectorOpen }" :aria-pressed="inspectorOpen" aria-label="切换右侧检查器" @click="emit('toggle-inspector')"><IconSvg name="panel-right" /></button>
    </div>
  </div>
  <div v-if="showSecondary" class="secondary-bar"><div class="chip-group"><template v-if="availableExts.length"><span class="chip-label">格式</span><button v-for="item in visibleExts" :key="item.ext" type="button" :class="{ 'is-active': selectedExts.includes(item.ext) }" @click="emit('toggle-ext', item.ext)">{{ item.label || item.ext }}<span>{{ item.count }}</span></button><button v-if="availableExts.length > 6" type="button" @click="showAllExts = !showAllExts">{{ showAllExts ? '收起' : `更多 +${availableExts.length - 6}` }}</button></template><template v-if="topTags.length"><span class="chip-label">标签</span><button v-for="item in topTags.slice(0, 8)" :key="item.tag" type="button" :class="{ 'is-active': selectedTags.includes(item.tag) }" @click="emit('toggle-tag', item.tag)">#{{ item.tag }}<span>{{ item.count }}</span></button></template><template v-if="selectedColors.length"><span class="chip-label">主色</span><button v-for="c in selectedColors" :key="c" type="button" class="color-chip is-active" @click="emit('toggle-color', c)"><i :style="{ backgroundColor: c }" />{{ c }}<IconSvg name="close" /></button></template></div><button v-if="hasFilters" type="button" class="clear-all" @click="emit('clear-filters')">清空筛选</button></div>
  </header>
</template>
<style scoped>
.top-wrap { container-type: inline-size; flex-shrink: 0; background: var(--ds-background-elevated); border-bottom: var(--ds-border-width) solid var(--ds-border-subtle); user-select: none; -webkit-app-region: drag; }
.topbar { height: var(--window-header-height, 40px); padding: 0 var(--ds-space-lg); display: flex; align-items: center; gap: var(--ds-space-md); }
.topbar.is-sidebar-collapsed { padding-left: 76px; } .topbar :is(button, input, select, .search-shell, .view-options-wrap) { -webkit-app-region: no-drag; }
.bar-left { display: flex; align-items: center; gap: var(--ds-space-sm); min-width: 0; flex: 0 1 auto; overflow: hidden; } .bar-left .sidebar-toggle, .scope-total, .search-icon, .clear-query, .search-shell kbd, .save-view, .semantic-toggle, .bar-right { flex-shrink: 0; }
.bar-left h1 { margin: 0; min-width: 0; overflow: hidden; text-overflow: ellipsis; font-size: var(--ds-text-heading); font-weight: var(--ds-weight-bold); letter-spacing: -.02em; white-space: nowrap; }
.scope-total { color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); font-variant-numeric: tabular-nums; }
.assets-pill { display: flex; align-items: center; gap: 4px; flex-shrink: 0; height: var(--ds-size-sm); padding: 0 8px; border-radius: var(--ds-radius-full); color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); white-space: nowrap; transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), color var(--ds-duration-fast) var(--ds-easing-standard); }
.assets-pill:hover:not(:disabled) { background: var(--ds-surface-primary); color: var(--ds-foreground-primary); } .assets-pill.is-active { color: var(--ds-accent); background: var(--ds-accent-tint); }
.home-segments { display: flex; align-items: center; height: var(--ds-size-sm); padding: 4px; border-radius: var(--ds-radius-lg); background: var(--ds-surface-primary); gap: 4px; flex-shrink: 1; min-width: 0; overflow: hidden; }
.home-segments button { display: flex; align-items: center; gap: 4px; height: 24px; padding: 0 8px; border-radius: var(--ds-radius-md); font-size: var(--ds-text-mini); color: var(--ds-foreground-tertiary); white-space: nowrap; transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), color var(--ds-duration-fast) var(--ds-easing-standard); }
.home-segments button.is-active { background: transparent; color: var(--ds-foreground-primary); }
.search-shell { flex: 1 1 220px; max-width: 520px; min-width: 180px; margin-inline: auto; height: var(--ds-size-sm); display: flex; align-items: center; gap: var(--ds-space-sm); padding: 0 8px 0 4px; overflow: hidden; background: var(--ds-surface-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-lg); transition: border-color var(--ds-duration-fast) var(--ds-easing-standard); }
.search-shell:focus-within { border-color: var(--ds-accent); box-shadow: inset 0 0 0 1px var(--ds-accent); }
.kind-select-wrap { position: relative; flex-shrink: 0; display: flex; align-items: center; }
.kind-select-wrap::after { content: ''; width: 1px; height: 14px; background: var(--ds-border-subtle); margin-left: 4px; flex-shrink: 0; }
.kind-select-wrap select { position: absolute; inset: 0; width: 100%; opacity: 0; cursor: pointer; }
.kind-select-wrap > span:last-child { display: flex; gap: 4px; align-items: center; font-size: var(--ds-text-mini); padding: 4px 8px; white-space: nowrap; color: var(--ds-foreground-secondary); }
.kind-icon { display: none; } .search-icon { color: var(--ds-foreground-tertiary); }
.search-shell input { flex: 1; min-width: 0; background: transparent; border: 0; outline: 0; color: var(--ds-foreground-primary); font-size: var(--ds-text-body); }
.search-shell input::placeholder { color: var(--ds-foreground-tertiary); } .search-shell input::-webkit-search-cancel-button { -webkit-appearance: none; }
.clear-query { width: 24px; height: 24px; display: grid; place-items: center; color: var(--ds-foreground-tertiary); }
.search-shell kbd { border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-md); padding: 0 4px; font-size: var(--ds-text-micro); color: var(--ds-foreground-tertiary); font-family: inherit; }
.save-view { color: var(--ds-accent); font-size: var(--ds-text-micro); white-space: nowrap; }
.semantic-toggle { min-width: 36px; min-height: 24px; padding: 0 var(--ds-space-sm); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-md); background: transparent; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); transition: background-color var(--ds-duration-fast), color var(--ds-duration-fast), border-color var(--ds-duration-fast); }
.semantic-toggle.is-active { border-color: var(--ds-border-strong); background: var(--ds-background-elevated); color: var(--ds-foreground-primary); }
.bar-right { display: flex; align-items: center; gap: var(--ds-space-xs); } .bar-right .btn { height: var(--ds-size-sm); min-height: var(--ds-size-sm); padding: 0 12px; font-size: var(--ds-text-small); }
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
.secondary-bar { display: flex; gap: 12px; padding: var(--ds-space-sm) var(--ds-space-lg); background: var(--ds-background-primary); border-top: var(--ds-border-width) solid var(--ds-border-subtle); }
.chip-group { display: flex; gap: 4px; flex-wrap: wrap; flex: 1; min-width: 0; align-items: center; }
.chip-group button { display: flex; align-items: center; gap: 4px; padding: 4px 8px; border-radius: var(--ds-radius-full); border: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-background-elevated); color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), border-color var(--ds-duration-fast) var(--ds-easing-standard), color var(--ds-duration-fast) var(--ds-easing-standard); }
.chip-group button:hover:not(.is-active):not(:disabled) { background: var(--ds-surface-primary); color: var(--ds-foreground-primary); } .chip-group button.is-active { color: var(--ds-accent); border-color: var(--ds-accent); background: var(--ds-accent-tint); }
.chip-group button span { font-size: var(--ds-text-micro); font-variant-numeric: tabular-nums; } .chip-label { font-size: var(--ds-text-micro); color: var(--ds-foreground-tertiary); margin-right: 4px; }
.color-chip i { width: 12px; height: 12px; border-radius: var(--ds-radius-full); } .clear-all { color: var(--ds-accent); font-size: var(--ds-text-mini); white-space: nowrap; }
@media (prefers-reduced-motion: no-preference) { html:not([data-motion-paused='true']) .is-spinning :deep(.ds-refresh) { animation: ds-rotate .8s linear infinite; } }
@media (prefers-reduced-motion: reduce) { .vo-colors button, .vo-colors button:hover, .vo-colors button:active { transform: none; transition: opacity var(--ds-duration-fast); } }
html[data-motion-paused='true'] .vo-colors button, html[data-motion-paused='true'] .vo-colors button:hover, html[data-motion-paused='true'] .vo-colors button:active { transform: none; transition: opacity var(--ds-duration-fast); }
@container (max-width: 960px) { .pill-label, .seg-label { display: none; } .assets-pill { width: var(--ds-size-sm); height: var(--ds-size-sm); padding: 0; border-radius: var(--ds-radius-md); } }
@container (max-width: 820px) { .topbar { gap: var(--ds-space-sm); } .create-label, .kind-label, .search-shell kbd { display: none; } .kind-icon { display: inline-flex; } .bar-right .btn { width: var(--ds-size-sm); padding: 0; } .search-shell { min-width: 120px; flex-basis: 140px; } .kind-select-wrap > span:last-child { padding: 4px; gap: 0; } }
@container (max-width: 700px) { .semantic-toggle, .color-btn, .scope-total { display: none; } .search-shell { min-width: 96px; flex-basis: 112px; } .bar-left h1 { max-width: 120px; } .mount-view-segments button { max-width: 76px; overflow: hidden; text-overflow: ellipsis; } }
@media (max-width: 1060px) { .topbar { flex-wrap: wrap; height: auto; padding: 8px 12px; gap: 8px; } .topbar.is-sidebar-collapsed { padding-left: 76px; } .bar-left { flex: 1; } .search-shell { order: 3; flex-basis: 100%; max-width: none; margin-inline: 0; } }
</style>
