<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import type { ItemGroupDTO } from '../types/ipc'
import { formatTimeShort, kindDisplayLabel, previewImageUrl } from '../utils/format'
import { findNextInLayout, type SpatialDirection } from '../utils/spatialNav'
import { anchorScrollTop, collectVisible, computeMaxNodes, findTopAnchor, VIRTUAL_BUFFER_PX, type ScrollAnchor } from '../utils/virtualLayout'
import IconSvg from './IconSvg.vue'

const props = defineProps<{
  groups: ItemGroupDTO[]; selectedIds: Set<string>; primarySelectedId: string | null
  loading: boolean; connected: boolean; hasActiveFilters: boolean
  isAssetsHome?: boolean; totalLibraryCount?: number; loadingMore?: boolean
}>()
const emit = defineEmits<{
  'select-item': [itemId: string, ev: MouseEvent | KeyboardEvent]
  'open-item': [itemId: string]
  'context-menu': [payload: { itemId: string; x: number; y: number }]
  'clear-filters': []; 'view-all': []; 'open-create-note': []
  'navigate-item': [itemId: string]; 'near-bottom': []
}>()
interface CardLayout { group: ItemGroupDTO; id: string; x: number; y: number; width: number; height: number; column: number }
const scroller = ref<HTMLElement | null>(null)
const viewportWidth = ref(800)
const viewportHeight = ref(600)
const scrollTop = ref(0)
let observer: ResizeObserver | null = null
let frame = 0

const layoutData = computed(() => {
  const width = viewportWidth.value
  const pad = 20
  const gap = 16
  const columns = Math.max(1, Math.min(6, Math.floor((width - pad * 2 + gap) / 220)))
  const cardWidth = (width - pad * 2 - gap * (columns - 1)) / columns
  const columnBottoms = Array.from({ length: columns }, () => 0)
  const byColumn: CardLayout[][] = Array.from({ length: columns }, () => [])
  const items: CardLayout[] = []
  let minCardHeight = Number.POSITIVE_INFINITY
  for (const group of props.groups) {
    const cover = group.cover
    let ratio = cover.aspectRatio
    if (!Number.isFinite(ratio) || ratio <= 0) ratio = cover.pixelWidth > 0 && cover.pixelHeight > 0 ? cover.pixelWidth / cover.pixelHeight : 4 / 3
    ratio = Math.min(2.4, Math.max(0.5, ratio))
    const mediaHeight = previewImageUrl(cover) ? cardWidth / ratio : 132
    const height = mediaHeight + 56
    let col = 0
    for (let i = 1; i < columns; i++) if (columnBottoms[i] < columnBottoms[col]) col = i
    const layout: CardLayout = { group, id: cover.id, x: pad + col * (cardWidth + gap), y: columnBottoms[col], width: cardWidth, height, column: col }
    columnBottoms[col] += height + gap
    byColumn[col].push(layout)
    items.push(layout)
    if (height < minCardHeight) minCardHeight = height
  }
  return {
    items,
    columns: byColumn,
    columnCount: columns,
    minCardHeight: Number.isFinite(minCardHeight) ? minCardHeight : 160,
    canvasHeight: Math.max(0, ...columnBottoms) + 24,
  }
})
const layouts = computed<CardLayout[]>(() => layoutData.value.items)
const canvasHeight = computed(() => layoutData.value.canvasHeight)
const maxNodes = computed(() => computeMaxNodes({
  viewportH: viewportHeight.value,
  minCardH: layoutData.value.minCardHeight,
  columns: layoutData.value.columnCount,
  buffer: VIRTUAL_BUFFER_PX,
}))
const visible = computed(() => {
  const from = scrollTop.value - VIRTUAL_BUFFER_PX
  const to = scrollTop.value + viewportHeight.value + VIRTUAL_BUFFER_PX
  // 按列二分查找可见区（O(columns * log N)），合并截断至自适应上限，替代旧 .slice(0, 40) 硬顶。
  return collectVisible(layoutData.value.columns, from, to, maxNodes.value)
})
function emitNearBottomIfNeeded() {
  const el = scroller.value
  if (!el) return
  const viewportH = el.clientHeight || viewportHeight.value
  if (viewportH <= 0) return
  if (Math.max(0, el.scrollHeight - el.scrollTop - viewportH) <= 2 * viewportH) emit('near-bottom')
}
function scheduleVisible() {
  if (frame) return
  frame = requestAnimationFrame(() => { frame = 0; scrollTop.value = scroller.value?.scrollTop ?? 0; emitNearBottomIfNeeded() })
}
// 滚动重置只由父组件在「切筛选/切空间」时显式调用；翻页追加与 revision 保位刷新绝不回顶。
function resetScroll() {
  if (scroller.value) scroller.value.scrollTop = 0
  scrollTop.value = 0
}
function getTopAnchor(): ScrollAnchor | null {
  return findTopAnchor(layouts.value, scrollTop.value)
}
function restoreAnchor(anchor: ScrollAnchor): boolean {
  const top = anchorScrollTop(layouts.value, anchor)
  if (top === null || !scroller.value) return false
  scroller.value.scrollTop = top
  scrollTop.value = scroller.value.scrollTop
  return true
}
onMounted(() => {
  observer = new ResizeObserver(([entry]) => {
    viewportWidth.value = entry.contentRect.width
    viewportHeight.value = entry.contentRect.height
    scheduleVisible()
  })
  if (scroller.value) observer.observe(scroller.value)
  void nextTick(() => emitNearBottomIfNeeded())
})
onBeforeUnmount(() => { observer?.disconnect(); if (frame) cancelAnimationFrame(frame) })

function handleKeydown(event: KeyboardEvent, item: CardLayout) {
  if (event.key === 'Enter') { event.preventDefault(); emit('open-item', item.id); return }
  if (['ArrowUp', 'ArrowDown', 'ArrowLeft', 'ArrowRight'].includes(event.key)) {
    const next = findNextInLayout(layouts.value, item.id, event.key as SpatialDirection)
    if (next) { event.preventDefault(); event.stopPropagation(); emit('navigate-item', next); void focusItem(next) }
  }
}
async function focusItem(id: string) {
  const target = layouts.value.find((item) => item.id === id)
  const el = scroller.value
  if (!target || !el) return
  const top = Math.max(0, target.y - 16)
  const bottom = target.y + target.height + 16
  if (top < el.scrollTop) el.scrollTop = top
  else if (bottom > el.scrollTop + el.clientHeight) el.scrollTop = bottom - el.clientHeight
  scrollTop.value = el.scrollTop
  await nextTick()
  el.querySelector<HTMLElement>(`[data-item-id="${CSS.escape(id)}"]`)?.focus({ preventScroll: true })
}
function contextMenu(group: ItemGroupDTO, event: MouseEvent) {
  event.preventDefault(); emit('context-menu', { itemId: group.cover.id, x: event.clientX, y: event.clientY })
}
function menuButton(group: ItemGroupDTO, event: MouseEvent) {
  const rect = (event.currentTarget as HTMLElement).getBoundingClientRect()
  emit('context-menu', { itemId: group.cover.id, x: rect.left, y: rect.bottom + 4 })
}
function iconFor(kind: string) {
  return ({ video: 'video', audio: 'music', code: 'code', link: 'link', web: 'link', note: 'note' } as const)[kind as 'video'] ?? 'file-text'
}
defineExpose({ getContainerEl: () => scroller.value, focusItem, getVisibleCount: () => visible.value.length, getTopAnchor, restoreAnchor, resetScroll })
</script>

<template>
  <div ref="scroller" class="gallery-scroller scroller" role="grid" aria-label="资产画廊" :aria-rowcount="groups.length" @scroll.passive="scheduleVisible">
    <div v-if="loading && groups.length === 0" class="state-box" role="status">正在读取资产…</div>
    <div v-else-if="groups.length === 0" class="state-box">
      <div class="state-orbit"><IconSvg :name="connected ? isAssetsHome ? 'spark' : 'all' : 'alert'" :size="24" /></div>
      <h2 class="state-title">{{ !connected ? '请在桌面窗口中打开' : !hasActiveFilters && isAssetsHome && (totalLibraryCount ?? 0) > 0 ? '还没有精选资产' : '当前视图暂无条目' }}</h2>
      <p class="state-desc">{{ connected ? hasActiveFilters ? '没有匹配当前筛选条件的内容。' : '把文件拖入窗口，或记一条灵感开始整理。' : '浏览器预览未连接本地库，写操作已禁用。' }}</p>
      <button v-if="hasActiveFilters" type="button" class="btn btn-subtle" @click="emit('clear-filters')">清空筛选</button>
      <div v-else-if="connected" class="state-actions">
        <button v-if="isAssetsHome && (totalLibraryCount ?? 0) > 0" type="button" class="btn btn-primary" @click="emit('view-all')">查看全部内容</button>
        <button type="button" class="btn btn-subtle" @click="emit('open-create-note')"><IconSvg name="plus" />记一条灵感</button>
      </div>
    </div>
    <div v-else class="gallery-canvas" :style="{ height: `${canvasHeight}px` }">
      <article v-for="(item, visibleIndex) in visible" :key="item.group.key || item.id" class="asset-card"
        :class="{ 'is-selected': selectedIds.has(item.id), 'is-missing': item.group.cover.missing }"
        :style="{ transform: `translate(${item.x}px, ${item.y}px)`, width: `${item.width}px`, height: `${item.height}px` }"
        :data-item-id="item.id" :tabindex="visible.some((entry) => entry.id === primarySelectedId) ? primarySelectedId === item.id ? 0 : -1 : visibleIndex === 0 ? 0 : -1" role="gridcell"
        :aria-selected="selectedIds.has(item.id)" :aria-label="item.group.displayTitle || item.group.cover.title"
        @click="emit('select-item', item.id, $event)" @dblclick="emit('open-item', item.id)"
        @keydown="handleKeydown($event, item)" @contextmenu="contextMenu(item.group, $event)">
        <div class="card-media" :style="{ height: `${item.height - 56}px` }">
          <img v-if="previewImageUrl(item.group.cover)" :src="previewImageUrl(item.group.cover)" :alt="item.group.displayTitle || item.group.cover.title" :width="item.group.cover.pixelWidth || undefined" :height="item.group.cover.pixelHeight || undefined" class="media-img" loading="lazy" decoding="async" />
          <div v-else class="doc-placeholder"><IconSvg :name="iconFor(item.group.cover.kind)" :size="22" /><span>{{ (item.group.cover.ext || kindDisplayLabel(item.group.cover.kind)).toUpperCase() }}</span><p>{{ item.group.displayTitle || item.group.cover.title }}</p></div>
          <span v-if="selectedIds.has(item.id)" class="select-check"><IconSvg name="check" :size="12" /></span>
          <div class="media-badges"><span v-if="item.group.cover.assetTier === 'asset'" class="badge is-asset">精选</span><span v-if="item.group.memberCount > 1" class="badge">{{ item.group.memberCount }} 项</span><span v-if="item.group.hasVideo || item.group.cover.kind === 'video'" class="badge">视频</span><span v-if="item.group.cover.missing" class="badge is-warn">缺失</span></div>
          <button type="button" class="card-menu-btn" :aria-label="`更多操作：${item.group.displayTitle || item.group.cover.title}`" @click.stop="menuButton(item.group, $event)"><IconSvg name="more" /></button>
        </div>
        <div class="card-body"><span class="card-title" :title="item.group.displayTitle || item.group.cover.title">{{ item.group.displayTitle || item.group.cover.title || '未命名条目' }}</span><div class="card-foot"><span>{{ item.group.tags.slice(0, 2).map((tag) => `#${tag}`).join(' ') || kindDisplayLabel(item.group.cover.kind, item.group.cover.ext) }}</span><time>{{ formatTimeShort(item.group.cover.updatedAt || item.group.cover.createdAt) }}</time></div></div>
      </article>
    </div>
    <div v-if="loadingMore && groups.length" class="load-more-hint" role="status">正在加载更多…</div>
  </div>
</template>

<style scoped>
.gallery-scroller { flex: 1; min-height: 0; overflow-y: auto; background: var(--paper); position: relative; }
.gallery-canvas { position: relative; min-width: 0; contain: layout; }
.asset-card { position: absolute; inset: 0 auto auto 0; cursor: default; user-select: none; outline-offset: 4px; }
.card-media { position: relative; overflow: hidden; border-radius: var(--radius-lg); background: var(--soft); border: 1px solid var(--line-subtle); transition: box-shadow 160ms var(--ease-out-strong), border-color 120ms var(--ease-out); }
.media-img { display: block; width: 100%; height: 100%; object-fit: cover; }
.asset-card.is-selected .card-media { border-color: var(--accent); box-shadow: 0 0 0 2px var(--accent-ring); }
.doc-placeholder { height: 100%; padding: 16px; display: flex; flex-direction: column; gap: 12px; color: var(--accent); background: var(--surface); }
.doc-placeholder > span { font-size: 11px; color: var(--muted); font-weight: 600; }
.doc-placeholder p { margin: auto 0 0; color: var(--ink); font-size: 13px; line-height: 1.5; display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; }
.select-check { position: absolute; top: 8px; right: 8px; width: 24px; height: 24px; border-radius: 50%; background: var(--accent); color: white; display: grid; place-items: center; }
.media-badges { position: absolute; top: 8px; left: 8px; display: flex; gap: 4px; pointer-events: none; }
.badge { min-height: 20px; padding: 2px 6px; border-radius: 4px; background: #292923dd; color: #f8f5ed; font-size: 10px; }
.badge.is-asset { background: var(--accent); }.badge.is-warn { background: var(--danger); }
.card-menu-btn { position: absolute; right: 8px; bottom: 8px; width: 28px; height: 28px; border-radius: 8px; background: var(--surface); border: 1px solid var(--line); display: grid; place-items: center; color: var(--ink); opacity: 0; transition: opacity 120ms var(--ease-out), background-color 120ms var(--ease-out); }
.card-menu-btn:hover { background: var(--soft); }
.asset-card:hover .card-menu-btn, .asset-card:focus-within .card-menu-btn { opacity: 1; }
@media (hover: none) { .card-menu-btn { opacity: 1; } }
.card-body { padding: 8px 4px 0; }.card-title { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: 12px; font-weight: 550; color: var(--ink); }
.card-foot { display: flex; justify-content: space-between; gap: 8px; color: var(--light-muted); font-size: 10px; margin-top: 4px; min-width: 0; }.card-foot > * { overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }.card-foot time { font-variant-numeric: tabular-nums; flex-shrink: 0; }
.state-box { min-height: 100%; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 12px; text-align: center; padding: 32px; color: var(--muted); }
.state-orbit { width: 56px; height: 56px; border-radius: 50%; border: 1px solid var(--line); background: var(--surface); color: var(--accent); display: grid; place-items: center; }
.state-title { margin: 0; font-size: 16px; color: var(--ink); text-wrap: balance; }.state-desc { margin: 0; max-width: 360px; text-wrap: pretty; line-height: 1.7; }.state-actions { display: flex; gap: 8px; }
.load-more-hint { padding: 12px; text-align: center; color: var(--muted); font-size: 11px; }
@media (prefers-reduced-motion: no-preference) {
  .asset-card:hover .card-media { box-shadow: var(--shadow-md); }
  .select-check { animation: check-in 120ms var(--ease-out); }
  @keyframes check-in { from { opacity: 0; transform: scale(.92); } }
}
</style>
