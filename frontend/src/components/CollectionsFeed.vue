<script setup lang="ts">
import { computed, defineComponent, h, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { ItemGroupDTO, ItemSummaryDTO } from '../types/ipc'
import { extractDomain, formatTimeShort, PLATFORM_OPTIONS, previewImageUrl } from '../utils/format'
import { findNextInLayout, type SpatialDirection } from '../utils/spatialNav'
import { anchorScrollTop, computeMaxNodes, findTopAnchor, visibleRangeInColumn, VIRTUAL_BUFFER_PX, type ScrollAnchor } from '../utils/virtualLayout'
import { blurHashToDataUrl, isValidBlurHash } from '../utils/blurhash'
import { useHeldImage } from '../composables/useHeldImage'
import IconSvg from './IconSvg.vue'

/** 收藏流缩略图：双层暂留防闪（旧图垫底直到新图 decode 完成或 250ms 超时）。 */
const HeldThumb = defineComponent({
  name: 'HeldThumb',
  props: { cover: { type: Object as () => ItemSummaryDTO, required: true } },
  setup(props) {
    const mediaUrl = computed(() => previewImageUrl(props.cover))
    const fallback = computed(() => props.cover.kind === 'image' ? props.cover.mediaUrl : '')
    const { displayedSrc, failed, handleError } = useHeldImage(mediaUrl, { fallback })
    return () => failed.value ? null : h('img', {
      src: displayedSrc.value || undefined,
      alt: props.cover.title,
      class: 'thumb-img',
      loading: 'lazy', decoding: 'async',
      width: props.cover.pixelWidth || undefined,
      height: props.cover.pixelHeight || undefined,
      onError: handleError,
    })
  },
})
const props = defineProps<{
  groups: ItemGroupDTO[]; selectedIds: Set<string>; primarySelectedId: string | null
  activePlatform: string; loading: boolean; mounts: import('../types/ipc').MountDTO[]
  libraryReadOnly: boolean; loadingMore?: boolean
  /** 018 M1a：侧栏/检查器收展动画期冻结重排。 */
  layoutFrozen?: boolean
}>()
const emit = defineEmits<{
  'update:platform': [value: string]; 'select-item': [itemId: string, event: MouseEvent | KeyboardEvent]
  'open-item': [itemId: string]; 'context-menu': [payload: { itemId: string; x: number; y: number }]
  'create-note': []; 'export-markdown': []
  'save-to-asset': [payload: { itemId: string; targetMountUid: string }]
  'navigate-item': [itemId: string]; 'near-bottom': []
}>()
const scroller = ref<HTMLElement | null>(null)
const saveTargetId = ref('')
const savingId = ref('')
const scrollTop = ref(0)
const initialReveal = ref(false)
const height = ref(600)
const width = ref(760)
let observer: ResizeObserver | null = null
let frame = 0
let revealTimer = 0
let hasRevealed = false
const writableMounts = computed(() => props.mounts.filter((mount) => mount.state === 'online' && mount.capability === 'read_write' && mount.kind !== 'system_collections'))
const layouts = computed(() => {
  const rowWidth = Math.min(760, Math.max(280, width.value - 48))
  const rowHeight = 192
  const x = Math.max(24, (width.value - rowWidth) / 2)
  return props.groups.map((group, index) => ({ group, id: group.cover.id, x, y: index * (rowHeight + 16), width: rowWidth, height: rowHeight }))
})
const visible = computed(() => {
  // 单列二分查找 + 自适应上限，替代旧 filter + .slice(0, 40) 硬顶。
  const maxNodes = computeMaxNodes({ viewportH: height.value, minCardH: 192, columns: 1, buffer: VIRTUAL_BUFFER_PX })
  const { start, end } = visibleRangeInColumn(layouts.value, scrollTop.value - VIRTUAL_BUFFER_PX, scrollTop.value + height.value + VIRTUAL_BUFFER_PX)
  return layouts.value.slice(start, Math.min(end, start + maxNodes))
})
function emitNearBottomIfNeeded() {
  const el = scroller.value
  if (!el) return
  const viewportH = el.clientHeight || height.value
  if (viewportH <= 0) return
  if (Math.max(0, el.scrollHeight - el.scrollTop - viewportH) <= 2 * viewportH) emit('near-bottom')
}
function onScroll() {
  if (frame) return
  frame = requestAnimationFrame(() => { frame = 0; scrollTop.value = scroller.value?.scrollTop ?? 0; emitNearBottomIfNeeded() })
}
// 滚动重置只由父组件在「切筛选/切空间」时显式调用；翻页与保位刷新绝不回顶。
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
    if (props.layoutFrozen) return // 动画期冻结：尺寸等 transitionend 后一次性应用
    height.value = entry.contentRect.height; width.value = entry.contentRect.width; onScroll()
  })
  if (scroller.value) observer.observe(scroller.value)
  void nextTick(() => emitNearBottomIfNeeded())
})
watch(() => props.layoutFrozen, (frozen) => {
  if (frozen) return
  const el = scroller.value
  if (!el) return
  const anchor = findTopAnchor(layouts.value, scrollTop.value)
  height.value = el.clientHeight; width.value = el.clientWidth
  void nextTick(() => {
    if (anchor) {
      const top = anchorScrollTop(layouts.value, anchor)
      if (top !== null && scroller.value) { scroller.value.scrollTop = top; scrollTop.value = scroller.value.scrollTop }
    }
  })
})
watch(() => props.groups.length, (count) => {
  if (count > 0 && !hasRevealed) {
    hasRevealed = true
    initialReveal.value = true
    window.clearTimeout(revealTimer)
    revealTimer = window.setTimeout(() => { initialReveal.value = false }, 700)
  }
}, { immediate: true })
onBeforeUnmount(() => { observer?.disconnect(); if (frame) cancelAnimationFrame(frame); window.clearTimeout(revealTimer) })
async function focusItem(id: string) {
  const target = layouts.value.find((row) => row.id === id)
  if (!target || !scroller.value) return
  scroller.value.scrollTop = Math.max(0, Math.min(target.y - 16, target.y + target.height + 16 - scroller.value.clientHeight))
  scrollTop.value = scroller.value.scrollTop
  await nextTick()
  scroller.value.querySelector<HTMLElement>(`[data-item-id="${CSS.escape(id)}"]`)?.focus({ preventScroll: true })
}
function keydown(event: KeyboardEvent, id: string) {
  if (!['ArrowUp', 'ArrowDown', 'ArrowLeft', 'ArrowRight'].includes(event.key)) return
  const next = findNextInLayout(layouts.value, id, event.key as SpatialDirection)
  if (next) { event.preventDefault(); event.stopPropagation(); emit('navigate-item', next); void focusItem(next) }
}
function menu(group: ItemGroupDTO, event: MouseEvent) {
  const rect = (event.currentTarget as HTMLElement).getBoundingClientRect()
  emit('context-menu', { itemId: group.cover.id, x: rect.left, y: rect.bottom + 4 })
}
function save(group: ItemGroupDTO) {
  if (savingId.value || props.libraryReadOnly || !writableMounts.value.length) return
  if (!saveTargetId.value) saveTargetId.value = writableMounts.value[0].uid
  savingId.value = group.cover.id
  emit('save-to-asset', { itemId: group.cover.id, targetMountUid: saveTargetId.value })
}
watch(() => props.groups, () => { savingId.value = '' })
defineExpose({ getContainerEl: () => scroller.value, focusItem, getVisibleCount: () => visible.value.length, getTopAnchor, restoreAnchor, resetScroll })
</script>

<template>
  <section class="feed-wrap">
    <div class="feed-tools"><div class="platform-bar" role="group" aria-label="按平台筛选"><button v-for="option in PLATFORM_OPTIONS" :key="option.value || 'all'" type="button" class="platform-pill" :class="{ 'is-active': activePlatform === option.value }" :aria-pressed="activePlatform === option.value" @click="emit('update:platform', option.value)">{{ option.label }}</button></div><div class="feed-actions"><button type="button" class="btn btn-subtle" @click="emit('export-markdown')"><IconSvg name="download" />导出 Markdown</button><button type="button" class="btn btn-primary" :disabled="libraryReadOnly" @click="emit('create-note')"><IconSvg name="plus" />记一条</button></div></div>
    <div ref="scroller" class="feed-scroller scroller" role="listbox" aria-label="收藏夹帖子流" :aria-rowcount="groups.length" @scroll.passive="onScroll">
      <div v-if="loading && !groups.length" class="feed-empty">正在读取收藏夹…</div>
      <div v-else-if="!groups.length" class="feed-empty"><IconSvg name="bookmark" :size="28" /><h2>收藏夹暂无内容</h2><button type="button" class="btn btn-primary" :disabled="libraryReadOnly" @click="emit('create-note')">记下第一条</button></div>
      <div v-else class="feed-canvas" :class="{ 'ds-stagger': initialReveal }" :style="{ height: `${layouts.length ? layouts[layouts.length - 1].y + 192 + 24 : 0}px` }">
        <article v-for="(row, visibleIndex) in visible" :key="row.group.key || row.id" class="post-card" :class="{ 'is-selected': selectedIds.has(row.id) }" :style="{ transform: `translate(${row.x}px, ${row.y}px)`, width: `${row.width}px`, height: `${row.height}px` }" :data-item-id="row.id" :tabindex="visible.some((entry) => entry.id === primarySelectedId) ? primarySelectedId === row.id ? 0 : -1 : visibleIndex === 0 ? 0 : -1" role="option" :aria-selected="selectedIds.has(row.id)" :aria-label="row.group.displayTitle || row.group.cover.title" @click="emit('select-item', row.id, $event)" @dblclick="emit('open-item', row.id)" @keydown="keydown($event, row.id)" @contextmenu.prevent="emit('context-menu', { itemId: row.id, x: $event.clientX, y: $event.clientY })">
          <div class="post-main"><div class="post-meta"><span v-if="row.group.cover.sourceUrl" class="post-domain"><IconSvg name="link" />{{ extractDomain(row.group.cover.sourceUrl) }}</span><time>{{ formatTimeShort(row.group.cover.createdAt) }}</time><span v-if="row.group.memberCount > 1">{{ row.group.memberCount }} 媒体</span></div><h2 class="post-title">{{ row.group.displayTitle || row.group.cover.title || '未命名收藏' }}</h2><div class="post-foot"><div class="post-tags"><span v-for="tag in row.group.tags.slice(0, 3)" :key="tag">#{{ tag }}</span></div><div class="save-target"><select v-model="saveTargetId" aria-label="转存目标文件夹" :disabled="libraryReadOnly" @click.stop><option value="" disabled>选择可写文件夹</option><option v-for="mount in writableMounts" :key="mount.uid" :value="mount.uid">{{ mount.name }}</option></select><button type="button" class="btn btn-subtle" :disabled="libraryReadOnly || !writableMounts.length || savingId === row.id" @click.stop="save(row.group)">转存为资产</button><button type="button" class="icon-btn" :aria-label="`更多操作：${row.group.displayTitle}`" @click.stop="menu(row.group, $event)"><IconSvg name="more" /></button></div></div></div>
          <div v-if="previewImageUrl(row.group.cover)" class="post-thumb" :style="{ backgroundColor: row.group.cover.dominantColors?.[0] || undefined }"><img v-if="row.group.cover.blurhash && isValidBlurHash(row.group.cover.blurhash)" :src="blurHashToDataUrl(row.group.cover.blurhash)" alt="" aria-hidden="true" class="thumb-blurhash" /><HeldThumb :cover="row.group.cover" /></div><div v-else class="post-thumb is-file"><IconSvg :name="row.group.hasVideo ? 'video' : 'bookmark'" :size="24" /></div>
        </article>
      </div>
      <div v-if="loadingMore && groups.length" class="load-more-hint" role="status">正在加载更多…</div>
    </div>
  </section>
</template>

<style scoped>
.feed-wrap { flex: 1; min-height: 0; display: flex; flex-direction: column; }
.feed-tools { display: flex; align-items: center; gap: 16px; justify-content: space-between; padding: var(--ds-space-lg) var(--ds-space-xl); border-bottom: var(--ds-border-width) solid var(--ds-border-subtle); flex-wrap: wrap; }
.platform-bar, .feed-actions { display: flex; gap: 4px; align-items: center; flex-wrap: wrap; }
.platform-pill { min-height: var(--ds-size-sm); padding: 4px 12px; border-radius: var(--ds-radius-full); color: var(--ds-foreground-tertiary); font-size: var(--ds-text-small); transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), color var(--ds-duration-fast) var(--ds-easing-standard), transform var(--ds-duration-release) var(--ds-easing-spring-ui); }
.platform-pill.is-active { background: var(--ds-surface-secondary); color: var(--ds-foreground-primary); }
.feed-scroller { flex: 1; min-height: 0; overflow-y: auto; position: relative; }
.feed-canvas { position: relative; }
.post-card { position: absolute; inset: 0 auto auto 0; display: flex; gap: 16px; padding: 16px; background: var(--ds-background-elevated); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-3xl); cursor: default; outline-offset: 4px; transition: border-color var(--ds-duration-fast) var(--ds-easing-standard); }
.post-card.is-selected { border-color: var(--ds-accent); outline: 1px solid var(--ds-accent); }
.post-main { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 8px; }
.post-meta { display: flex; align-items: center; gap: 12px; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); font-variant-numeric: tabular-nums; }
.post-domain { display: flex; gap: 4px; align-items: center; min-width: 0; }
.post-title { margin: 0; font-size: var(--ds-text-body); font-weight: var(--ds-weight-semibold); line-height: 1.5; text-wrap: pretty; display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; }
.post-foot { display: flex; align-items: center; justify-content: space-between; gap: 8px; margin-top: auto; }
.post-tags { display: flex; gap: 8px; min-width: 0; overflow: hidden; font-size: var(--ds-text-mini); color: var(--ds-foreground-secondary); }
.save-target { display: flex; align-items: center; gap: 8px; min-width: 0; opacity: 0; pointer-events: none; transition: opacity var(--ds-duration-fast) var(--ds-easing-standard); }
.post-card:hover .save-target, .post-card:focus-within .save-target, .post-card.is-selected .save-target { opacity: 1; pointer-events: auto; }
@media (hover: none) { .save-target { opacity: 1; pointer-events: auto; } }
.save-target select { max-width: 112px; height: 32px; background: var(--ds-background-primary); border: var(--ds-border-width) solid var(--ds-border-strong); border-radius: var(--ds-radius-md); padding: 0 8px; font-size: var(--ds-text-mini); color: var(--ds-foreground-secondary); }
.save-target .btn { height: 32px; min-height: 32px; font-size: var(--ds-text-mini); padding: 0 12px; }
.post-thumb { flex: 0 0 132px; width: 132px; height: 100%; border-radius: var(--ds-radius-md); overflow: hidden; background: var(--ds-surface-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); position: relative; }
.thumb-blurhash { position: absolute; inset: 0; width: 100%; height: 100%; object-fit: cover; filter: blur(10px); transform: scale(1.15); }
.post-thumb .thumb-img { position: relative; z-index: 1; }
.post-thumb img { width: 100%; height: 100%; object-fit: cover; display: block; }
.post-thumb.is-file { display: grid; place-items: center; color: var(--ds-accent); }
.feed-empty { min-height: 320px; height: 100%; display: flex; flex-direction: column; justify-content: center; align-items: center; gap: 16px; color: var(--ds-foreground-secondary); }
.feed-empty h2 { margin: 0; color: var(--ds-foreground-primary); font-size: var(--ds-text-title); line-height: var(--ds-leading-title); letter-spacing: -0.02em; font-weight: var(--ds-weight-semibold); text-wrap: balance; }
.load-more-hint { padding: 16px; text-align: center; color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); }
@media (max-width: 980px) { .save-target select { display: none; }.post-card { gap: 12px; padding: 12px; border-radius: var(--ds-radius-2xl); }.post-thumb { flex-basis: 96px; width: 96px; } }
</style>
