<script setup lang="ts">
import { computed, defineComponent, h, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { ItemGroupDTO, ItemSummaryDTO, MountDTO } from '../types/ipc'
import { cardFallbackImageUrl, cardThumbnailUrl, extractDomain, formatTimeShort, writableAssetMounts } from '../utils/format'
import { anchorScrollTop, collectVisible, computeMaxNodes, findNextInColumns, findTopAnchorInColumns, GALLERY_MAX_RENDERED_NODES, GALLERY_VIRTUAL_BUFFER_PX, groupByColumn, scrollBand, type NavDirection, type ScrollAnchor } from '../utils/virtualLayout'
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
  mounts: MountDTO[]
  libraryReadOnly: boolean
  loadingMore?: boolean
  layoutFrozen?: boolean
}>()

const emit = defineEmits<{
  'select-item': [itemId: string, event: MouseEvent | KeyboardEvent]
  'open-item': [itemId: string]
  'context-menu': [payload: { itemId: string; x: number; y: number }]
  'create-note': []
  'save-to-asset': [payload: { itemId: string; targetMountUid: string }]
  'navigate-item': [itemId: string]
  'near-bottom': []
}>()

const scroller = ref<HTMLElement | null>(null), saveTargetId = ref(''), savingId = ref(''), scrollBandTop = ref(0), initialReveal = ref(false), height = ref(600), width = ref(920), columnCount = ref(1)
let currentScrollTop = 0, observer: ResizeObserver | null = null, frame = 0, resizeFrame = 0, pendingResize: { width: number; height: number } | null = null, frozenResize: { width: number; height: number } | null = null, revealTimer = 0, hasRevealed = false
let byIdSource: FeedCardLayout[] | null = null, byIdCache = new Map<string, FeedCardLayout>()

const writableMounts = computed(() => writableAssetMounts(props.mounts))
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
}

const layoutState = computed(() => {
  const cols = columnCount.value
  const availW = Math.max(260, width.value - PAD_X * 2)
  const colW = cols === 1 ? availW : Math.floor((availW - GAP * (cols - 1)) / cols)
  const colBottoms = Array.from({ length: cols }, () => PAD_Y)
  const items: FeedCardLayout[] = []

  for (const group of props.groups) {
    const excerpt = cardExcerpt(group)
    const showMedia = hasRealMedia(group)
    const cardH = showMedia ? 156 : excerpt ? 148 : 118
    let targetCol = 0
    for (let c = 1; c < cols; c++) {
      if (colBottoms[c] < colBottoms[targetCol]) targetCol = c
    }
    const x = PAD_X + targetCol * (colW + GAP)
    const y = colBottoms[targetCol]
    colBottoms[targetCol] = y + cardH + GAP
    items.push({ group, id: group.cover.id, col: targetCol, x, y, width: colW, height: cardH, excerpt, showMedia })
  }

  const maxBottom = items.length ? Math.max(...colBottoms) - GAP + PAD_Y : 0
  return { items, cols, canvasHeight: Math.max(0, maxBottom) }
})

const layouts = computed(() => layoutState.value.items)
const columns = computed(() => groupByColumn(layouts.value, (item) => item.col, layoutState.value.cols))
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
  const vh = el.clientHeight || height.value
  if (vh > 0 && Math.max(0, el.scrollHeight - el.scrollTop - vh) <= 2 * vh) emit('near-bottom')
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
  const anchor = scroller.value ? findTopAnchorInColumns(columns.value, scroller.value.scrollTop) : null
  height.value = nextH; width.value = nextW
  void nextTick(() => { if (anchor) restoreAnchor(anchor); emitNearBottomIfNeeded() })
}
onMounted(() => {
  observer = new ResizeObserver(([e]) => {
    const sz = { width: Math.floor(e.contentRect.width), height: Math.floor(e.contentRect.height) }
    if (props.layoutFrozen) { frozenResize = sz; pendingResize = null; if (resizeFrame) { cancelAnimationFrame(resizeFrame); resizeFrame = 0 }; return }
    if (sz.width === width.value && sz.height === height.value) { pendingResize = null; return }
    pendingResize = sz; if (resizeFrame) return
    resizeFrame = requestAnimationFrame(() => {
      resizeFrame = 0; const n = pendingResize; pendingResize = null; if (!n) return
      if (props.layoutFrozen) { frozenResize = n; return }
      const changed = n.width !== width.value || n.height !== height.value
      if (n.width !== width.value) width.value = n.width
      if (n.height !== height.value) height.value = n.height
      if (changed) { syncScrollPosition(scroller.value?.scrollTop ?? 0); emitNearBottomIfNeeded() }
    })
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
onBeforeUnmount(() => { observer?.disconnect(); if (frame) cancelAnimationFrame(frame); if (resizeFrame) cancelAnimationFrame(resizeFrame); window.clearTimeout(revealTimer) })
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
const menu = (g: ItemGroupDTO, ev: MouseEvent) => { const r = (ev.currentTarget as HTMLElement).getBoundingClientRect(); emit('context-menu', { itemId: g.cover.id, x: r.left, y: r.bottom + 4 }) }
function save(g: ItemGroupDTO) {
  if (savingId.value || props.libraryReadOnly || !writableMounts.value.length) return
  if (!saveTargetId.value) saveTargetId.value = writableMounts.value[0].uid
  savingId.value = g.cover.id; emit('save-to-asset', { itemId: g.cover.id, targetMountUid: saveTargetId.value })
}
watch(() => props.groups, () => { savingId.value = '' })
defineExpose({ getContainerEl: () => scroller.value, focusItem, getVisibleCount: () => visible.value.length, getTopAnchor, restoreAnchor, resetScroll })
</script>
<template>
  <section class="feed-wrap">
    <div ref="scroller" class="feed-scroller scroller" role="listbox" aria-label="收藏夹帖子流" :aria-rowcount="groups.length" @scroll.passive="onScroll">
      <div v-if="loading && !groups.length" class="feed-empty">正在读取收藏夹…</div>
      <div v-else-if="!groups.length" class="feed-empty"><IconSvg name="bookmark" :size="28" /><h2>收藏夹暂无内容</h2><button type="button" class="btn btn-primary" :disabled="libraryReadOnly" @click="emit('create-note')">记下第一条</button></div>
      <div v-else class="feed-canvas" :class="{ 'ds-stagger': initialReveal }" :style="{ height: `${layoutState.canvasHeight}px` }">
        <article
          v-for="row in visible"
          :key="row.group.key || row.id"
          class="post-card"
          :class="{ 'is-selected': selectedIds.has(row.id) }"
          :style="{ transform: `translate(${row.x}px, ${row.y}px)`, width: `${row.width}px`, height: `${row.height}px` }"
          :data-item-id="row.id"
          :tabindex="focusableId === row.id ? 0 : -1"
          role="option"
          :aria-selected="selectedIds.has(row.id)"
          :aria-label="row.group.displayTitle || row.group.cover.title"
          @click="emit('select-item', row.id, $event)"
          @dblclick="emit('open-item', row.id)"
          @keydown="keydown($event, row.id)"
          @contextmenu.prevent="emit('context-menu', { itemId: row.id, x: $event.clientX, y: $event.clientY })"
        >
          <div class="post-main">
            <div class="post-meta">
              <span v-if="row.group.cover.sourceUrl" class="post-domain"><IconSvg name="link" :size="14" />{{ extractDomain(row.group.cover.sourceUrl) }}</span>
              <time>{{ formatTimeShort(row.group.cover.createdAt) }}</time>
              <span v-if="row.group.memberCount > 1">{{ row.group.memberCount }} 媒体</span>
            </div>
            <h2 class="post-title">{{ row.group.displayTitle || row.group.cover.title || '未命名收藏' }}</h2>
            <p v-if="row.excerpt" class="post-excerpt">{{ row.excerpt }}</p>
            <div class="post-foot">
              <div class="post-tags"><span v-for="t in row.group.tags.slice(0, 4)" :key="t">#{{ t }}</span></div>
              <div class="save-target">
                <select v-model="saveTargetId" aria-label="转存目标文件夹" :disabled="libraryReadOnly" @click.stop>
                  <option value="" disabled>选择可写文件夹</option>
                  <option v-for="m in writableMounts" :key="m.uid" :value="m.uid">{{ m.name }}</option>
                </select>
                <button type="button" class="btn btn-subtle" :disabled="libraryReadOnly || !writableMounts.length || savingId === row.id" @click.stop="save(row.group)">转存为资产</button>
                <button type="button" class="icon-btn" :aria-label="`更多操作：${row.group.displayTitle}`" data-tooltip="更多操作" @click.stop="menu(row.group, $event)"><IconSvg name="more" /></button>
              </div>
            </div>
          </div>
          <div v-if="cardThumbnailUrl(row.group.cover) || (row.group.cover.blurhash && isValidBlurHash(row.group.cover.blurhash))" class="post-thumb" :style="{ backgroundColor: row.group.cover.dominantColors?.[0] || undefined }">
            <img v-if="row.group.cover.blurhash && isValidBlurHash(row.group.cover.blurhash)" :src="blurHashToDataUrl(row.group.cover.blurhash)" alt="" aria-hidden="true" class="thumb-blurhash" />
            <HeldThumb v-if="cardThumbnailUrl(row.group.cover)" :cover="row.group.cover" />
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
.post-card {
  position: absolute;
  inset: 0 auto auto 0;
  contain: layout style;
  display: flex;
  gap: 16px;
  padding: 16px;
  background: var(--ds-background-elevated);
  border: var(--ds-border-width) solid var(--ds-border-subtle);
  border-radius: var(--ds-radius-3xl);
  cursor: default;
  outline-offset: 2px;
  transition: border-color var(--ds-duration-fast) var(--ds-easing-standard), background-color var(--ds-duration-fast) var(--ds-easing-standard);
}
.post-card:hover:not(.is-selected) { border-color: var(--ds-border-strong); }
.post-card.is-selected {
  border-color: var(--ds-accent);
  box-shadow: inset 0 0 0 1px var(--ds-accent);
  background: var(--ds-surface-primary);
}
.post-main { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 6px; }
.post-meta { display: flex; align-items: center; gap: 10px; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); font-variant-numeric: tabular-nums; }
.post-domain { display: flex; gap: 4px; align-items: center; min-width: 0; }
.post-title { margin: 0; font-size: var(--ds-text-body); font-weight: var(--ds-weight-semibold); line-height: 1.45; text-wrap: pretty; display: -webkit-box; -webkit-line-clamp: 1; -webkit-box-orient: vertical; overflow: hidden; }
.post-excerpt {
  margin: 0;
  color: var(--ds-foreground-secondary);
  font-size: var(--ds-text-small);
  line-height: 1.55;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
  word-break: break-word;
}
.post-foot { display: flex; align-items: center; justify-content: space-between; gap: 8px; margin-top: auto; min-height: 28px; }
.post-tags { display: flex; gap: 8px; min-width: 0; overflow: hidden; font-size: var(--ds-text-mini); color: var(--ds-foreground-tertiary); }
.save-target { display: flex; align-items: center; gap: 8px; min-width: 0; opacity: 0; pointer-events: none; transition: opacity var(--ds-duration-fast) var(--ds-easing-standard); }
.post-card:hover .save-target, .post-card:focus-within .save-target, .post-card.is-selected .save-target { opacity: 1; pointer-events: auto; }
@media (hover: none) { .save-target { opacity: 1; pointer-events: auto; } }
.save-target select { max-width: 120px; height: 28px; background: var(--ds-background-primary); border: var(--ds-border-width) solid var(--ds-border-strong); border-radius: var(--ds-radius-md); padding: 0 8px; font-size: var(--ds-text-mini); color: var(--ds-foreground-secondary); }
.save-target .btn { height: 28px; min-height: 28px; font-size: var(--ds-text-mini); padding: 0 10px; }
.post-thumb { flex: 0 0 124px; width: 124px; height: 100%; border-radius: var(--ds-radius-md); overflow: hidden; background: var(--ds-surface-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); position: relative; }
.thumb-blurhash { position: absolute; inset: 0; width: 100%; height: 100%; object-fit: cover; filter: blur(10px); transform: scale(1.15); }
.post-thumb .thumb-img { position: relative; z-index: 1; }
.post-thumb img { width: 100%; height: 100%; object-fit: cover; display: block; }
.post-thumb.is-file { display: grid; place-items: center; color: var(--ds-accent); }
.feed-empty { min-height: 320px; height: 100%; display: flex; flex-direction: column; justify-content: center; align-items: center; gap: 16px; color: var(--ds-foreground-secondary); }
.feed-empty h2 { margin: 0; color: var(--ds-foreground-primary); font-size: var(--ds-text-title); line-height: var(--ds-leading-title); letter-spacing: -0.02em; font-weight: var(--ds-weight-semibold); text-wrap: balance; }
.load-more-hint { padding: 16px; text-align: center; color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); }
@media (max-width: 860px) { .save-target select { display: none; } .post-card { gap: 12px; padding: 12px 16px; } .post-thumb { flex-basis: 96px; width: 96px; } }
</style>
