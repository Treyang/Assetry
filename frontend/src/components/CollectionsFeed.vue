<script setup lang="ts">
import { computed, defineComponent, h, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { ItemGroupDTO, ItemSummaryDTO, OpenAction } from '../types/ipc'
import { cardFallbackImageUrl, cardThumbnailUrl, formatTimeShort } from '../utils/format'
import { anchorScrollTop, collectVisible, computeMaxNodes, findNextInColumns, findTopAnchorInColumns, GALLERY_MAX_RENDERED_NODES, GALLERY_VIRTUAL_BUFFER_PX, scrollBand, type NavDirection, type ScrollAnchor } from '../utils/virtualLayout'
import { feedColumnCountStable } from '../utils/gridLayout'
import { blurHashToDataUrl, isValidBlurHash } from '../utils/blurhash'
import { useHeldImage } from '../composables/useHeldImage'
import IconSvg from './IconSvg.vue'

const PAD_X = 20
const PAD_Y = 16
const GAP = 16

const HeldThumb = defineComponent({
  name: 'HeldThumb',
  props: { cover: { type: Object as () => ItemSummaryDTO, required: true } },
  setup(p) {
    const { displayedSrc, failed, handleLoad, handleError, imgRef } = useHeldImage(computed(() => cardThumbnailUrl(p.cover)), { fallback: computed(() => cardFallbackImageUrl(p.cover)) })
    return () => failed.value ? null : h('img', { ref: imgRef, src: displayedSrc.value || undefined, alt: p.cover.title, class: 'thumb-img', decoding: 'async', width: p.cover.pixelWidth || undefined, height: p.cover.pixelHeight || undefined, onLoad: handleLoad, onError: handleError })
  },
})

const props = defineProps<{
  groups: ItemGroupDTO[]
  selectedIds: Set<string>
  primarySelectedId: string | null
  loading: boolean
  libraryReadOnly: boolean
  loadingMore?: boolean
  layoutFrozen?: boolean
}>()

const emit = defineEmits<{
  'select-item': [itemId: string, event: MouseEvent | KeyboardEvent]
  'open-item': [payload: { itemId: string; action: OpenAction }]
  'context-menu': [payload: { itemId: string; x: number; y: number }]
  'create-note': []
  'navigate-item': [itemId: string]
  'near-bottom': []
}>()

const scroller = ref<HTMLElement | null>(null), scrollBandTop = ref(0), initialReveal = ref(false), height = ref(600), width = ref(920), columnCount = ref(1)
let currentScrollTop = 0, observer: ResizeObserver | null = null, frame = 0, frozenResize: { width: number; height: number } | null = null, revealTimer = 0, hasRevealed = false
let byIdSource: FeedCardLayout[] | null = null, byIdCache = new Map<string, FeedCardLayout>()

watch(width, (w) => { columnCount.value = feedColumnCountStable(w, columnCount.value) }, { immediate: true, flush: 'sync' })

function cardExcerpt(g: ItemGroupDTO): string {
  const raw = (g.cover.previewText || '').trim()
  if (!raw) return ''
  const title = (g.displayTitle || g.cover.title || '').trim()
  if (title && raw === title) return ''
  return raw
}

function hasRealMedia(g: ItemGroupDTO): boolean {
  return Boolean(cardThumbnailUrl(g.cover)) || Boolean(g.cover.blurhash && isValidBlurHash(g.cover.blurhash)) || g.cover.kind === 'image' || g.hasVideo
}

interface FeedCardLayout {
  group: ItemGroupDTO
  id: string
  col: number
  x: number
  y: number
  width: number
  height: number
  excerpt: string
  showMedia: boolean
  entry: FeedCardEntry
}

interface FeedCardEntry { group: ItemGroupDTO; id: string; excerpt: string; showMedia: boolean; height: number; thumbUrl: string; readonly blurUrl: string; readonly timeLabel: string }
const feedEntryCache = new WeakMap<ItemGroupDTO, FeedCardEntry>()
function getFeedEntry(group: ItemGroupDTO): FeedCardEntry {
  const cached = feedEntryCache.get(group); if (cached) return cached
  const excerpt = cardExcerpt(group), showMedia = hasRealMedia(group), height = showMedia ? 148 : excerpt ? 132 : 100
  const thumbUrl = cardThumbnailUrl(group.cover), hash = group.cover.blurhash?.trim() || ''
  let blurCached: string | null = null, timeCached: string | null = null
  const entry: FeedCardEntry = {
    group, id: group.cover.id, excerpt, showMedia, height, thumbUrl,
    get blurUrl() { if (blurCached === null) { blurCached = hash && isValidBlurHash(hash) ? (() => { try { return blurHashToDataUrl(hash) } catch { return '' } })() : '' } return blurCached },
    get timeLabel() { if (timeCached === null) timeCached = formatTimeShort(group.cover.createdAt); return timeCached },
  }
  feedEntryCache.set(group, entry); return entry
}
const feedCardEntries = computed(() => {
  const list = props.groups, out = new Array<FeedCardEntry>(list.length)
  for (let i = 0; i < list.length; i++) out[i] = getFeedEntry(list[i])
  return out
})

const layoutState = computed(() => {
  const cols = columnCount.value
  const availW = Math.max(260, width.value - PAD_X * 2)
  const colW = cols === 1 ? availW : Math.floor((availW - GAP * (cols - 1)) / cols)
  const colBottoms = Array.from({ length: cols }, () => PAD_Y)
  const entries = feedCardEntries.value
  const items = new Array<FeedCardLayout>(entries.length)
  const colsArr: FeedCardLayout[][] = Array.from({ length: cols }, () => [])

  for (let i = 0; i < entries.length; i++) {
    const entry = entries[i]
    let targetCol = 0
    for (let c = 1; c < cols; c++) {
      if (colBottoms[c] < colBottoms[targetCol]) targetCol = c
    }
    const x = PAD_X + targetCol * (colW + GAP)
    const y = colBottoms[targetCol]
    colBottoms[targetCol] = y + entry.height + GAP
    const card: FeedCardLayout = { group: entry.group, id: entry.id, col: targetCol, x, y, width: colW, height: entry.height, excerpt: entry.excerpt, showMedia: entry.showMedia, entry }
    items[i] = card
    colsArr[targetCol].push(card)
  }

  const maxBottom = items.length ? Math.max(...colBottoms) - GAP + PAD_Y : 0
  return { items, columns: colsArr, cols, canvasHeight: Math.max(0, maxBottom) }
})

const layouts = computed(() => layoutState.value.items)
const columns = computed(() => layoutState.value.columns)
function getLayoutByIdMap(): Map<string, FeedCardLayout> {
  const cur = layouts.value
  if (byIdSource !== cur) {
    byIdSource = cur
    const m = new Map<string, FeedCardLayout>()
    for (let i = 0; i < cur.length; i++) m.set(cur[i].id, cur[i])
    byIdCache = m
  }
  return byIdCache
}

const visible = computed(() => {
  const maxNodes = Math.min(computeMaxNodes({ viewportH: height.value, minCardH: 118, columns: layoutState.value.cols, buffer: GALLERY_VIRTUAL_BUFFER_PX }), GALLERY_MAX_RENDERED_NODES)
  return collectVisible(columns.value, scrollBandTop.value - GALLERY_VIRTUAL_BUFFER_PX, scrollBandTop.value + height.value + GALLERY_VIRTUAL_BUFFER_PX, maxNodes)
})
const focusableId = computed(() => {
  const list = visible.value
  if (!list.length) return ''
  return props.primarySelectedId && list.some((e) => e.id === props.primarySelectedId) ? props.primarySelectedId : list[0].id
})

const syncScrollPosition = (top: number) => { currentScrollTop = top; const b = scrollBand(top); if (b !== scrollBandTop.value) scrollBandTop.value = b }
function emitNearBottomIfNeeded() {
  const el = scroller.value; if (!el) return
  const vh = height.value || el.clientHeight
  const sh = layoutState.value.canvasHeight || el.scrollHeight
  if (vh > 0 && Math.max(0, sh - currentScrollTop - vh) <= 2 * vh) emit('near-bottom')
}
const onScroll = () => { if (!frame) frame = requestAnimationFrame(() => { frame = 0; syncScrollPosition(scroller.value?.scrollTop ?? 0); emitNearBottomIfNeeded() }) }
const resetScroll = () => { if (scroller.value) scroller.value.scrollTop = 0; syncScrollPosition(0) }
const getTopAnchor = (): ScrollAnchor | null => findTopAnchorInColumns(columns.value, scroller.value?.scrollTop ?? currentScrollTop)
function restoreAnchor(anchor: ScrollAnchor): boolean {
  const top = anchorScrollTop(layouts.value, anchor, getLayoutByIdMap()); if (top === null || !scroller.value) return false
  scroller.value.scrollTop = top; syncScrollPosition(scroller.value.scrollTop); return true
}
function applySize(w: number, h: number) {
  const nextW = Math.floor(w), nextH = Math.floor(h)
  if (nextW === width.value && nextH === height.value) return
  const el = scroller.value
  const anchor = el && currentScrollTop > 0 && nextW !== width.value ? findTopAnchorInColumns(columns.value, currentScrollTop) : null
  height.value = nextH; width.value = nextW
  if (anchor) void nextTick(() => { restoreAnchor(anchor); emitNearBottomIfNeeded() })
  else { syncScrollPosition(currentScrollTop); emitNearBottomIfNeeded() }
}
onMounted(() => {
  // ResizeObserver 已在每帧绘制前触发一次，直接同步更新避免 rAF 延迟一帧导致骤停补跳
  observer = new ResizeObserver(([e]) => {
    const sz = { width: Math.floor(e.contentRect.width), height: Math.floor(e.contentRect.height) }
    if (props.layoutFrozen) { frozenResize = sz; return }
    applySize(sz.width, sz.height)
  })
  if (scroller.value) observer.observe(scroller.value)
  void nextTick(emitNearBottomIfNeeded)
})
watch(() => props.layoutFrozen, (frozen) => {
  if (frozen || !scroller.value) return
  const t = frozenResize ?? { width: scroller.value.clientWidth, height: scroller.value.clientHeight }
  frozenResize = null
  applySize(t.width, t.height)
})
watch(() => props.groups.length, (count) => {
  if (count > 0 && !hasRevealed) { hasRevealed = true; initialReveal.value = true; window.clearTimeout(revealTimer); revealTimer = window.setTimeout(() => { initialReveal.value = false }, 700) }
}, { immediate: true })
onBeforeUnmount(() => { observer?.disconnect(); if (frame) cancelAnimationFrame(frame); window.clearTimeout(revealTimer) })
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
defineExpose({ getContainerEl: () => scroller.value, focusItem, getVisibleCount: () => visible.value.length, getTopAnchor, restoreAnchor, resetScroll })
</script>
<template>
  <section class="feed-wrap">
    <div ref="scroller" class="feed-scroller scroller" role="listbox" aria-label="收藏夹帖子流" :aria-rowcount="groups.length" @scroll.passive="onScroll">
      <div v-if="loading && !groups.length" class="feed-empty">正在读取收藏夹…</div>
      <div v-else-if="!groups.length" class="feed-empty"><IconSvg name="bookmark" :size="28" /><h2>收藏夹暂无内容</h2><button type="button" class="btn btn-primary" :disabled="libraryReadOnly" @click="emit('create-note')">记下第一条</button></div>
      <div v-else class="feed-canvas" :class="{ 'ds-stagger': initialReveal }" :style="{ height: `${layoutState.canvasHeight}px` }">
        <article v-for="row in visible" :key="row.group.key || row.id" class="post-card" :class="{ 'is-selected': selectedIds.has(row.id) }" :style="{ transform: `translate(${row.x}px, ${row.y}px)`, width: `${row.width}px`, height: `${row.height}px` }" :data-item-id="row.id" :tabindex="focusableId === row.id ? 0 : -1" role="option" :aria-selected="selectedIds.has(row.id)" :aria-label="row.group.displayTitle || row.group.cover.title" @click="emit('select-item', row.id, $event)" @dblclick="emit('open-item', { itemId: row.id, action: 'source' })" @keydown="keydown($event, row.id)" @contextmenu.prevent="emit('context-menu', { itemId: row.id, x: $event.clientX, y: $event.clientY })">
          <div class="post-main">
            <div class="post-meta">
              <span v-if="row.group.tags.length" class="post-domain post-primary-tag">#{{ row.group.tags[0] }}</span>
              <time>{{ formatTimeShort(row.group.cover.createdAt) }}</time>
            </div>
            <h2 class="post-title">{{ row.group.displayTitle || row.group.cover.title || '未命名收藏' }}</h2>
            <p v-if="row.excerpt" class="post-excerpt">{{ row.excerpt }}</p>
          </div>
          <div v-if="row.entry.thumbUrl || row.entry.blurUrl" class="post-thumb" :style="{ backgroundColor: row.group.cover.dominantColors?.[0] || undefined }">
            <img v-if="row.entry.blurUrl" :src="row.entry.blurUrl" alt="" aria-hidden="true" class="thumb-blurhash" />
            <HeldThumb v-if="row.entry.thumbUrl" :cover="row.group.cover" />
          </div>
          <div v-else-if="row.group.hasVideo" class="post-thumb is-file">
            <IconSvg name="video" :size="24" />
          </div>
        </article>
      </div>
      <div v-if="loadingMore && groups.length" class="load-more-hint" role="status">正在加载更多…</div>
    </div>
  </section>
</template>
<style scoped>
.feed-wrap { flex: 1; min-height: 0; display: flex; flex-direction: column; background: var(--ds-background-primary); }
.feed-scroller { flex: 1; min-height: 0; overflow-y: auto; position: relative; }
.feed-canvas { position: relative; min-width: 0; }
.post-card { position: absolute; inset: 0 auto auto 0; contain: layout style; display: flex; gap: 16px; padding: 16px; background: var(--ds-background-elevated); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-3xl); cursor: default; outline-offset: 2px; transition: border-color var(--ds-duration-fast) var(--ds-easing-standard), background-color var(--ds-duration-fast) var(--ds-easing-standard); }
.post-card:hover:not(.is-selected) { border-color: var(--ds-border-strong); }
.post-card.is-selected { border-color: var(--ds-accent); box-shadow: inset 0 0 0 1px var(--ds-accent); background: var(--ds-surface-primary); }
.post-main { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 6px; }
.post-meta { display: flex; align-items: center; gap: 10px; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); font-variant-numeric: tabular-nums; }
.post-domain { display: flex; gap: 4px; align-items: center; min-width: 0; }
.post-primary-tag { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.post-title { margin: 0; font-size: var(--ds-text-body); font-weight: var(--ds-weight-semibold); line-height: 1.45; text-wrap: pretty; display: -webkit-box; -webkit-line-clamp: 1; -webkit-box-orient: vertical; overflow: hidden; }
.post-main > * { flex-shrink: 0; }
.post-excerpt { margin: 0; color: var(--ds-foreground-secondary); font-size: var(--ds-text-small); line-height: 1.55; display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; word-break: break-word; max-height: calc(1.55em * 2); }
.post-thumb { flex: 0 0 124px; width: 124px; height: 100%; border-radius: var(--ds-radius-md); overflow: hidden; background: var(--ds-surface-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); position: relative; }
.thumb-blurhash { position: absolute; inset: 0; width: 100%; height: 100%; object-fit: cover; filter: blur(10px); transform: scale(1.15); }
.post-thumb .thumb-img { position: relative; z-index: 1; }
.post-thumb img { width: 100%; height: 100%; object-fit: cover; display: block; }
.post-thumb.is-file { display: grid; place-items: center; color: var(--ds-accent); }
.feed-empty { min-height: 320px; height: 100%; display: flex; flex-direction: column; justify-content: center; align-items: center; gap: 16px; color: var(--ds-foreground-secondary); }
.feed-empty h2 { margin: 0; color: var(--ds-foreground-primary); font-size: var(--ds-text-title); line-height: var(--ds-leading-title); letter-spacing: -0.02em; font-weight: var(--ds-weight-semibold); text-wrap: balance; }
.load-more-hint { padding: 16px; text-align: center; color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); }
@media (max-width: 860px) { .post-card { gap: 12px; padding: 12px 16px; }.post-thumb { flex-basis: 96px; width: 96px; } }
</style>
