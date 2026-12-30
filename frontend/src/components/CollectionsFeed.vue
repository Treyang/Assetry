<script setup lang="ts">
import { useCardMotion } from '../composables/useCardMotion'
import MediaDuration from './MediaDuration.vue'
import { extension } from '../utils/preview'
import { computed, defineComponent, h, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { ItemGroupDTO, ItemSummaryDTO, OpenAction } from '../types/ipc'
import { cardFallbackImageUrl, cardThumbnailUrl } from '../utils/format'
import { anchorScrollTop, collectVisible, computeMaxNodes, findNextInColumns, findTopAnchorInColumns, GALLERY_MAX_RENDERED_NODES, GALLERY_VIRTUAL_BUFFER_PX, scrollBand, type NavDirection, type ScrollAnchor } from '../utils/virtualLayout'
import { feedColumnCountStable } from '../utils/gridLayout'
import { blurHashToDataUrl, isValidBlurHash } from '../utils/blurhash'
import { useHeldImage } from '../composables/useHeldImage'
import { useItemDragOut } from '../composables/useItemDragOut'
import IconSvg from './IconSvg.vue'

const PAD_X = 20, GAP = 6
const PAD_Y = 16
const HeldThumb = defineComponent({
  name: 'HeldThumb', props: { cover: { type: Object as () => ItemSummaryDTO, required: true } },
  setup(p) {
    const { displayedSrc, failed, handleLoad, handleError, imgRef } = useHeldImage(computed(() => cardThumbnailUrl(p.cover)), { fallback: computed(() => cardFallbackImageUrl(p.cover)) })
    return () => failed.value ? null : h('img', { ref: imgRef, src: displayedSrc.value || undefined, alt: p.cover.title, class: 'thumb-img', decoding: 'async', draggable: false, width: p.cover.pixelWidth || undefined, height: p.cover.pixelHeight || undefined, onLoad: handleLoad, onError: handleError })
  },
})

const props = defineProps<{ groups: ItemGroupDTO[]; selectedIds: Set<string>; primarySelectedId: string | null; loading: boolean; libraryReadOnly: boolean; loadingMore?: boolean; layoutFrozen?: boolean }>()
const emit = defineEmits<{ 'select-item': [itemId: string, event: MouseEvent | KeyboardEvent]; 'open-item': [payload: { itemId: string; action: OpenAction }]; 'context-menu': [payload: { itemId: string; x: number; y: number }]; 'create-note': []; 'navigate-item': [itemId: string]; 'near-bottom': [] }>()
const scroller = ref<HTMLElement | null>(null), scrollBandTop = ref(0), height = ref(600), width = ref(920), columnCount = ref(1)
let currentScrollTop = 0, observer: ResizeObserver | null = null, frame = 0, frozenResize: { width: number; height: number } | null = null
let byIdSource: FeedCardLayout[] | null = null, byIdCache = new Map<string, FeedCardLayout>()
watch(width, (w) => { columnCount.value = feedColumnCountStable(w, columnCount.value) }, { immediate: true, flush: 'sync' })

interface FeedCardLayout { group: ItemGroupDTO; id: string; col: number; x: number; y: number; width: number; height: number; excerpt: string; showMedia: boolean; entry: FeedCardEntry }
interface FeedCardEntry { group: ItemGroupDTO; id: string; excerpt: string; showMedia: boolean; height: number; thumbUrl: string; readonly blurUrl: string }
const feedEntryCache = new WeakMap<ItemGroupDTO, FeedCardEntry>()
function getFeedEntry(group: ItemGroupDTO): FeedCardEntry {
  const cached = feedEntryCache.get(group); if (cached) return cached
  const raw = (group.cover.previewText || '').trim(), title = (group.displayTitle || group.cover.title || '').trim()
  const excerpt = raw && (!title || raw !== title) ? raw : ''
  const thumbUrl = cardThumbnailUrl(group.cover), hash = group.cover.blurhash?.trim() || ''
  const showMedia = Boolean(thumbUrl) || Boolean(hash && isValidBlurHash(hash)) || group.cover.kind === 'image' || group.hasVideo
  const hgt = showMedia ? 148 : excerpt ? 132 : 100
  let blurCached: string | null = null
  const entry: FeedCardEntry = {
    group, id: group.cover.id, excerpt, showMedia, height: hgt, thumbUrl,
    get blurUrl() { if (blurCached === null) { blurCached = hash && isValidBlurHash(hash) ? (() => { try { return blurHashToDataUrl(hash) } catch { return '' } })() : '' } return blurCached },
  }
  feedEntryCache.set(group, entry); return entry
}
const feedCardEntries = computed(() => { const list = props.groups, out = new Array<FeedCardEntry>(list.length); for (let i = 0; i < list.length; i++) out[i] = getFeedEntry(list[i]); return out })
const layoutState = computed(() => {
  const cols = columnCount.value, availW = Math.max(260, width.value - PAD_X * 2), colW = cols === 1 ? availW : Math.floor((availW - GAP * (cols - 1)) / cols)
  const colBottoms = Array.from({ length: cols }, () => PAD_Y), entries = feedCardEntries.value
  const items = new Array<FeedCardLayout>(entries.length), colsArr: FeedCardLayout[][] = Array.from({ length: cols }, () => [])
  for (let i = 0; i < entries.length; i++) {
    const entry = entries[i]; let targetCol = 0
    for (let c = 1; c < cols; c++) if (colBottoms[c] < colBottoms[targetCol]) targetCol = c
    const x = PAD_X + targetCol * (colW + GAP), y = colBottoms[targetCol]; colBottoms[targetCol] = y + entry.height + GAP
    const card: FeedCardLayout = { group: entry.group, id: entry.id, col: targetCol, x, y, width: colW, height: entry.height, excerpt: entry.excerpt, showMedia: entry.showMedia, entry }
    items[i] = card; colsArr[targetCol].push(card)
  }
  return { items, columns: colsArr, cols, canvasHeight: Math.max(0, items.length ? Math.max(...colBottoms) - GAP + PAD_Y : 0) }
})
const layouts = computed(() => layoutState.value.items), columns = computed(() => layoutState.value.columns)
function getLayoutByIdMap() {
  const cur = layouts.value
  if (byIdSource !== cur) { byIdSource = cur; const m = new Map<string, FeedCardLayout>(); for (let i = 0; i < cur.length; i++) m.set(cur[i].id, cur[i]); byIdCache = m }
  return byIdCache
}
const visible = computed(() => collectVisible(columns.value, scrollBandTop.value - GALLERY_VIRTUAL_BUFFER_PX, scrollBandTop.value + height.value + GALLERY_VIRTUAL_BUFFER_PX, Math.min(computeMaxNodes({ viewportH: height.value, minCardH: 118, columns: layoutState.value.cols, buffer: GALLERY_VIRTUAL_BUFFER_PX }), GALLERY_MAX_RENDERED_NODES)))
const focusableId = computed(() => { const list = visible.value; return !list.length ? '' : props.primarySelectedId && list.some((e) => e.id === props.primarySelectedId) ? props.primarySelectedId : list[0].id })
const syncScrollPosition = (top: number) => { currentScrollTop = top; const b = scrollBand(top); if (b !== scrollBandTop.value) scrollBandTop.value = b }
function emitNearBottomIfNeeded() { const el = scroller.value; if (!el) return; const vh = height.value || el.clientHeight, sh = layoutState.value.canvasHeight || el.scrollHeight; if (vh > 0 && Math.max(0, sh - currentScrollTop - vh) <= 2 * vh) emit('near-bottom') }
const onScroll = () => { stopVideo(); if (!frame) frame = requestAnimationFrame(() => { frame = 0; syncScrollPosition(scroller.value?.scrollTop ?? 0); emitNearBottomIfNeeded() }) }
const resetScroll = () => { if (scroller.value) scroller.value.scrollTop = 0; syncScrollPosition(0) }
const getTopAnchor = (): ScrollAnchor | null => findTopAnchorInColumns(columns.value, scroller.value?.scrollTop ?? currentScrollTop)
function restoreAnchor(anchor: ScrollAnchor): boolean {
  const top = anchorScrollTop(layouts.value, anchor, getLayoutByIdMap()); if (top === null || !scroller.value) return false
  scroller.value.scrollTop = top; syncScrollPosition(scroller.value.scrollTop); return true
}
function applySize(w: number, hgt: number) {
  const nextW = Math.floor(w), nextH = Math.floor(hgt); if (nextW === width.value && nextH === height.value) return
  const anchor = scroller.value && currentScrollTop > 0 && nextW !== width.value ? findTopAnchorInColumns(columns.value, currentScrollTop) : null
  height.value = nextH; width.value = nextW
  if (anchor) void nextTick(() => { restoreAnchor(anchor); emitNearBottomIfNeeded() })
  else { syncScrollPosition(currentScrollTop); emitNearBottomIfNeeded() }
}
onMounted(() => {
  observer = new ResizeObserver(([e]) => { const sz = { width: Math.floor(e.contentRect.width), height: Math.floor(e.contentRect.height) }; if (props.layoutFrozen) { frozenResize = sz; return }; applySize(sz.width, sz.height) })
  if (scroller.value) observer.observe(scroller.value); void nextTick(emitNearBottomIfNeeded)
})
watch(() => props.layoutFrozen, (frozen) => { if (frozen || !scroller.value) return; const t = frozenResize ?? { width: scroller.value.clientWidth, height: scroller.value.clientHeight }; frozenResize = null; applySize(t.width, t.height) })
useCardMotion(scroller, () => props.groups)
onBeforeUnmount(() => { observer?.disconnect(); if (frame) cancelAnimationFrame(frame);  })
async function focusItem(id: string) {
  const t = getLayoutByIdMap().get(id); if (!t || !scroller.value) return
  scroller.value.scrollTop = Math.max(0, Math.min(t.y - PAD_Y, t.y + t.height + PAD_Y - scroller.value.clientHeight)); syncScrollPosition(scroller.value.scrollTop)
  await nextTick(); scroller.value.querySelector<HTMLElement>(`[data-item-id="${CSS.escape(id)}"]`)?.focus({ preventScroll: true })
}
function keydown(ev: KeyboardEvent, id: string) {
  if (!['ArrowUp', 'ArrowDown', 'ArrowLeft', 'ArrowRight'].includes(ev.key)) return
  const next = findNextInColumns(columns.value, getLayoutByIdMap().get(id) ?? null, ev.key as NavDirection)
  if (next) { ev.preventDefault(); ev.stopPropagation(); emit('navigate-item', next); void focusItem(next) }
}
const { onDragPointerDown } = useItemDragOut()
const onCardPointerDown = (e: PointerEvent, row: FeedCardLayout) => { onDragPointerDown(e, { itemId: row.id, selectedIds: props.selectedIds, width: 124, height: row.height - 32 }) }
defineExpose({ getContainerEl: () => scroller.value, focusItem, getVisibleCount: () => visible.value.length, getTopAnchor, restoreAnchor, resetScroll })
const playing = ref('')
let intent: number
function stopVideo() { clearTimeout(intent); playing.value = '' }
function enterVideo(id: string) {
  stopVideo()
  if (matchMedia('(prefers-reduced-motion: reduce)').matches || document.documentElement.dataset.motionPaused === 'true') return
  intent = window.setTimeout(() => { if (!document.hidden && !Array.from(document.querySelectorAll<HTMLMediaElement>('.inspector video,.inspector audio')).some(m=>!m.paused)) playing.value = id },140)
}
watch(() => props.primarySelectedId, stopVideo)
function onPlay(e: Event) { if ((e.target as HTMLElement).closest('.inspector')) stopVideo() }
onMounted(() => {
  document.addEventListener('visibilitychange',stopVideo)
  window.addEventListener('blur',stopVideo)
  document.addEventListener('play',onPlay,true)
})
onBeforeUnmount(() => { stopVideo(); document.removeEventListener('visibilitychange',stopVideo)
  window.removeEventListener('blur',stopVideo)
  document.removeEventListener('play',onPlay,true) })
</script>
<template>
  <section class="feed-wrap">
    <div ref="scroller" class="feed-scroller scroller" role="listbox" aria-label="收藏夹帖子流" :aria-rowcount="groups.length" @scroll.passive="onScroll">
      <div v-if="loading && !groups.length" class="feed-empty">正在读取收藏夹…</div>
      <div v-else-if="!groups.length" class="feed-empty"><IconSvg name="bookmark" :size="28" /><h2>收藏夹暂无内容</h2><button type="button" class="btn btn-primary" :disabled="libraryReadOnly" @click="emit('create-note')">记下第一条</button></div>
      <div v-else class="feed-canvas" :style="{ height: `${layoutState.canvasHeight}px` }">
        <article v-for="row in visible" :key="row.group.key || row.id" class="post-card" :class="{ 'is-selected': selectedIds.has(row.id) }" :style="{ transform: `translate(${row.x}px, ${row.y}px)`, width: `${row.width}px`, height: `${row.height}px` }" :data-item-id="row.id" :tabindex="focusableId === row.id ? 0 : -1" role="option" :aria-selected="selectedIds.has(row.id)" :aria-label="row.group.displayTitle || row.group.cover.title" @pointerdown="onCardPointerDown($event, row)" @dragstart.prevent @click="emit('select-item', row.id, $event)" @dblclick="emit('open-item', { itemId: row.id, action: 'source' })" @keydown="keydown($event, row.id)" @contextmenu.prevent="emit('context-menu', { itemId: row.id, x: $event.clientX, y: $event.clientY })">
          <div class="post-main">
            <h2 v-if="!row.excerpt" class="post-title">{{ row.group.displayTitle || row.group.cover.title || '未命名收藏' }}</h2>
            <p v-if="row.excerpt" class="post-excerpt">{{ row.excerpt }}</p>
          </div>
          <div v-if="row.entry.thumbUrl || row.entry.blurUrl || row.group.hoverVideoUrl" class="post-thumb" @pointerenter="enterVideo(row.id)" @pointerleave="stopVideo" :style="{ backgroundColor: row.group.cover.dominantColors?.[0] || undefined }">
            <img v-if="row.entry.blurUrl" :src="row.entry.blurUrl" alt="" aria-hidden="true" class="thumb-blurhash" draggable="false" />
            <video v-if="playing === row.id && row.group.hoverVideoUrl" :src="row.group.hoverVideoUrl" autoplay muted playsinline loop />
            <MediaDuration v-if="row.group.hoverVideoUrl" :url="row.group.hoverVideoUrl" :key="row.group.hoverVideoUrl" />
            <span v-if="row.group.cover.mediaUrl && row.group.cover.ext" class="post-format">{{ extension(row.group.cover.ext).toUpperCase() }}</span>
            <HeldThumb v-if="row.entry.thumbUrl" :cover="row.group.cover" />
          </div>
          <div v-else-if="row.group.hasVideo" class="post-thumb is-file"><IconSvg name="video" :size="24" /></div>
        </article>
      </div>
      <div v-if="loadingMore && groups.length" class="load-more-hint" role="status">正在加载更多…</div>
    </div>
  </section>
</template>
<style scoped>
.feed-wrap { flex: 1; min-height: 0; display: flex; flex-direction: column; background: var(--ds-background-primary); }
.feed-scroller { flex: 1; min-height: 0; overflow-y: auto; position: relative; } .feed-canvas { position: relative; width: 100%; contain: layout; }
.post-card { position: absolute; inset: 0 auto auto 0; contain: layout style; display: flex; gap: 16px; padding: 16px; background: var(--ds-background-elevated); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-3xl); cursor: default; user-select: none; outline-offset: 2px; transition: border-color var(--ds-duration-fast) var(--ds-easing-standard), background-color var(--ds-duration-fast) var(--ds-easing-standard); }
.post-card:hover:not(.is-selected) { border-color: var(--ds-border-strong); } .post-card.is-selected { border-color: var(--ds-accent); box-shadow: inset 0 0 0 1px var(--ds-accent); background: var(--ds-surface-primary); }
.post-main { flex: 1; min-width: 0; display: flex; flex-direction: column; justify-content: center; gap: 6px; overflow: hidden; } .post-main > * { flex-shrink: 0; }
.post-title { margin: 0; font-size: var(--ds-text-body); font-weight: var(--ds-weight-semibold); line-height: 1.45; text-wrap: pretty; display: -webkit-box; -webkit-line-clamp: 1; -webkit-box-orient: vertical; overflow: hidden; }
.post-excerpt { margin: 0; color: var(--ds-foreground-secondary); font-size: var(--ds-text-small); line-height: 1.55; display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; word-break: break-word; max-height: calc(1.55em * 2); }
.post-thumb { flex: 0 0 124px; width: 124px; height: 100%; border-radius: var(--ds-radius-md); overflow: hidden; background: var(--ds-surface-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); position: relative; }
.thumb-blurhash { position: absolute; inset: 0; width: 100%; height: 100%; object-fit: cover; filter: blur(10px); transform: scale(1.15); }
.post-thumb .thumb-img { position: relative; z-index: 1; } .post-thumb img { width: 100%; height: 100%; object-fit: cover; display: block; } .post-thumb.is-file { display: grid; place-items: center; color: var(--ds-accent); }
.feed-empty { min-height: 320px; height: 100%; display: flex; flex-direction: column; justify-content: center; align-items: center; gap: 16px; color: var(--ds-foreground-secondary); }
.feed-empty h2 { margin: 0; color: var(--ds-foreground-primary); font-size: var(--ds-text-title); line-height: var(--ds-leading-title); letter-spacing: -0.02em; font-weight: var(--ds-weight-semibold); text-wrap: balance; }
.load-more-hint { padding: 16px; text-align: center; color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); }
@media (max-width: 860px) { .post-card { gap: 12px; padding: 12px 16px; } .post-thumb { flex-basis: 96px; width: 96px; } }
.post-thumb video { position: absolute; inset: 0; object-fit: cover; height: 100%; width: 100%; z-index: 2; }
.post-format { position: absolute; top: 6px; right: 6px; background: rgb(0 0 0 / 52%); padding: 2px 5px; color: white; font-size: var(--ds-text-micro); border-radius: var(--ds-radius-sm); z-index: 3; }
</style>
