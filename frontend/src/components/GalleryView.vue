<script setup lang="ts">
import { computed, defineComponent, h, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { GridViewMode, ItemGroupDTO, ItemSummaryDTO } from '../types/ipc'
import { cardFallbackImageUrl, cardThumbnailUrl, formatTimeShort, isEpubExt, isFontExt, kindDisplayLabel, kindPlaceholderIcon } from '../utils/format'
import { anchorScrollTop, collectVisible, computeMaxNodes, findNextInColumns, findTopAnchorInColumns, GALLERY_MAX_RENDERED_NODES, GALLERY_VIRTUAL_BUFFER_PX, scrollBand, type NavDirection, type ScrollAnchor } from '../utils/virtualLayout'
import { columnCountForWidth, columnCountForWidthStable, layoutGallery, titleBlockHeight, type PositionedItem } from '../utils/gridLayout'
import { blurHashToDataUrl, isValidBlurHash } from '../utils/blurhash'
import { useHeldImage } from '../composables/useHeldImage'
import { decodeAudioPeaks } from '../utils/waveform'
import IconSvg from './IconSvg.vue'
const HeldCardImage = defineComponent({
  name: 'HeldCardImage',
  props: { cover: { type: Object as () => ItemSummaryDTO, required: true }, alt: { type: String, default: '' }, blurUrl: { type: String, default: '' } },
  emits: { broken: (_src: string) => true, loaded: () => true },
  setup(p, { emit }) {
    const mediaUrl = computed(() => cardThumbnailUrl(p.cover))
    const { displayedSrc, failed, handleLoad, handleError, imgRef } = useHeldImage(mediaUrl, { fallback: computed(() => cardFallbackImageUrl(p.cover)) })
    const loadedSrc = ref('')
    watch(displayedSrc, (n) => { if (!n) loadedSrc.value = '' })
    watch(failed, (f) => { if (f) emit('broken', mediaUrl.value) })
    const onLoad = (e: Event) => {
      handleLoad(e)
      const target = e.currentTarget as HTMLImageElement | null, s = target?.getAttribute('src') || ''
      if (s && s === displayedSrc.value && loadedSrc.value !== s) { loadedSrc.value = s; emit('loaded') }
    }
    return () => {
      if (failed.value) return null
      const currentSrc = displayedSrc.value
      return [
        ...(p.blurUrl && (!currentSrc || loadedSrc.value !== currentSrc) ? [h('img', { src: p.blurUrl, alt: '', 'aria-hidden': 'true', class: 'media-blurhash' })] : []),
        h('img', { ref: imgRef, style: p.cover.kind === 'image' ? { objectFit: 'cover', objectPosition: 'center' } : { objectFit: 'contain', objectPosition: 'center' }, src: currentSrc || undefined, alt: p.alt, class: 'media-img', decoding: 'async', width: p.cover.pixelWidth || undefined, height: p.cover.pixelHeight || undefined, onLoad, onError: handleError }),
      ]
    }
  },
})
const FontSpecimen = defineComponent({
  name: 'FontSpecimen', props: { cover: { type: Object as () => ItemSummaryDTO, required: true } },
  setup(p) {
    const family = computed(() => `assetry-card-${(p.cover.uid || p.cover.id).replace(/[^a-zA-Z0-9_-]/g, '')}`), loaded = ref(false)
    let face: FontFace | null = null
    onMounted(async () => {
      if (!p.cover.mediaUrl || typeof FontFace === 'undefined') return
      try { face = new FontFace(family.value, `url("${p.cover.mediaUrl}")`); await face.load(); document.fonts.add(face); loaded.value = true } catch { loaded.value = false }
    })
    onBeforeUnmount(() => { if (face) document.fonts.delete(face) })
    return () => h('div', { class: 'font-placeholder', 'aria-hidden': 'true', style: loaded.value ? { fontFamily: family.value } : undefined }, [h('span', 'ABCDEFG'), h('span', 'abcdefg'), h('span', '0123456')])
  },
})
const props = withDefaults(defineProps<{
  groups: ItemGroupDTO[]; selectedIds: Set<string>; primarySelectedId: string | null; loading: boolean; connected: boolean
  hasActiveFilters: boolean; isAssetsHome?: boolean; totalLibraryCount?: number; loadingMore?: boolean
  gridView?: GridViewMode; gridDensity?: number; showCardTitles?: boolean; layoutFrozen?: boolean
}>(), { gridView: 'masonry', gridDensity: 0.5, showCardTitles: true, layoutFrozen: false })
const emit = defineEmits<{
  'select-item': [itemId: string, ev: MouseEvent | KeyboardEvent]; 'open-item': [itemId: string]
  'context-menu': [payload: { itemId: string; x: number; y: number }]; 'clear-filters': []; 'view-all': []
  'open-create-note': []; 'navigate-item': [itemId: string]; 'near-bottom': []; 'thumb-priority': [ids: string[]]; 'scroll-activity': []
}>()
interface CardVM {
  id: string; key: string; aspectRatio: number; hasMedia: boolean; group: ItemGroupDTO; thumbUrl: string; blurUrl: string
  title: string; displayTitle: string; foot: string; listMeta: string; timeLabel: string; baseColor: string; hoverVideoUrl: string
  isFont: boolean; isEpub: boolean; placeholderIcon: ReturnType<typeof kindPlaceholderIcon>; docChip: string; kindLabel: string; needsThumb: boolean
}
type CardLayout = PositionedItem<CardVM>
const cardVmCache = new WeakMap<ItemGroupDTO, CardVM>()
function getCardVM(group: ItemGroupDTO): CardVM {
  const cached = cardVmCache.get(group); if (cached) return cached
  const c = group.cover, isFont = isFontExt(c.ext), isEpub = isEpubExt(c.ext), isTextPreview = (c.kind === 'text' || c.kind === 'code') && Boolean(c.previewText), raw = cardThumbnailUrl(c)
  const thumbUrl = isTextPreview || isFont || isEpub || c.kind === 'archive' ? '' : raw
  let blurUrl = ''; const hash = c.blurhash?.trim()
  if (hash && isValidBlurHash(hash)) { try { blurUrl = blurHashToDataUrl(hash) } catch { blurUrl = '' } }
  const title = group.displayTitle || c.title || '', kindLabel = kindDisplayLabel(c.kind, c.ext)
  const tagsLabel = group.tags.length ? group.tags.slice(0, 2).map((t) => `#${t}`).join(' ') : ''
  const vm: CardVM = {
    id: c.id, key: group.key || c.id, aspectRatio: isTextPreview ? 1 : c.aspectRatio > 0 ? c.aspectRatio : c.pixelWidth > 0 && c.pixelHeight > 0 ? c.pixelWidth / c.pixelHeight : 4 / 3,
    hasMedia: Boolean(raw) || c.kind === 'image' || Boolean(blurUrl), group, thumbUrl, blurUrl, title, displayTitle: title || '未命名条目', foot: tagsLabel || kindLabel,
    listMeta: `${kindLabel} · ${tagsLabel}`, timeLabel: formatTimeShort(c.updatedAt || c.createdAt), baseColor: c.dominantColors?.[0] || '',
    hoverVideoUrl: group.hoverVideoUrl || (c.kind === 'video' ? c.mediaUrl : ''), isFont, isEpub, placeholderIcon: kindPlaceholderIcon(c.kind, c.ext),
    docChip: (c.ext || kindLabel).toUpperCase(), kindLabel,
    needsThumb: !c.missing && !isTextPreview && c.kind !== 'note' && !isFont && !isEpub && c.kind !== 'archive' && (!c.thumbUrl || (c.kind === 'image' && !hash)),
  }
  cardVmCache.set(group, vm); return vm
}
const scroller = ref<HTMLElement | null>(null), viewportWidth = ref(800), viewportHeight = ref(600), scrollBandTop = ref(0), initialReveal = ref(false), stableColumnCount = ref(0)
let currentScrollTop = 0, observer: ResizeObserver | null = null, frame = 0, resizeFrame = 0, pendingResize: { width: number; height: number } | null = null, frozenResize: { width: number; height: number } | null = null, revealTimer = 0, hasRevealed = false, thumbPrioTimer = 0, thumbPrioWindowSig = '', thumbPrioLastPayload = '', hoverIntentTimer = 0
let byIdSource: CardLayout[] | null = null, byIdCache = new Map<string, CardLayout>()
watch([viewportWidth, () => props.gridDensity, () => props.gridView], ([w, density, mode]) => {
  if (mode === 'list' || mode === 'justified') { stableColumnCount.value = 1; return }
  stableColumnCount.value = stableColumnCount.value >= 1 ? columnCountForWidthStable(w, density, stableColumnCount.value) : columnCountForWidth(w, density)
}, { immediate: true, flush: 'sync' })
const layoutData = computed(() => {
  const input = new Array<CardVM>(props.groups.length); for (let i = 0; i < props.groups.length; i++) input[i] = getCardVM(props.groups[i])
  return layoutGallery(input, { mode: props.gridView, viewportWidth: viewportWidth.value, density: props.gridDensity, showCardTitles: props.showCardTitles, prevColumnCount: stableColumnCount.value })
})
const layouts = computed<CardLayout[]>(() => layoutData.value.items), canvasHeight = computed(() => layoutData.value.canvasHeight)
function getLayoutByIdMap(): Map<string, CardLayout> {
  const cur = layouts.value
  if (byIdSource !== cur) {
    byIdSource = cur
    const m = new Map<string, CardLayout>()
    for (let i = 0; i < cur.length; i++) m.set(cur[i].id, cur[i])
    byIdCache = m
  }
  return byIdCache
}
const cardTitleHeight = computed(() => titleBlockHeight({ mode: props.gridView, showCardTitles: props.showCardTitles }))
const maxNodes = computed(() => Math.min(computeMaxNodes({ viewportH: viewportHeight.value, minCardH: layoutData.value.minCardHeight, columns: layoutData.value.columnCount, buffer: GALLERY_VIRTUAL_BUFFER_PX }), GALLERY_MAX_RENDERED_NODES))
const visible = computed(() => collectVisible(layoutData.value.columns, scrollBandTop.value - GALLERY_VIRTUAL_BUFFER_PX, scrollBandTop.value + viewportHeight.value + GALLERY_VIRTUAL_BUFFER_PX, maxNodes.value))
const focusableId = computed(() => { const list = visible.value; if (!list.length) return ''; return props.primarySelectedId && list.some((x) => x.id === props.primarySelectedId) ? props.primarySelectedId : list[0].id })
const mediaHeight = (item: CardLayout) => props.gridView === 'list' ? item.height : item.height - cardTitleHeight.value
const mediaStyle = (item: CardLayout) => ({ height: `${mediaHeight(item)}px`, backgroundColor: item.item.baseColor || undefined })
watch(() => { const l = visible.value; return l.length ? `${scrollBandTop.value}:${l.length}:${l[0].id}:${l[l.length - 1].id}` : '' }, (sig) => {
  if (!sig || sig === thumbPrioWindowSig) return; thumbPrioWindowSig = sig; window.clearTimeout(thumbPrioTimer)
  thumbPrioTimer = window.setTimeout(() => {
    const pending = visible.value.filter((x) => x.item.needsThumb).map((x) => x.id); if (!pending.length) return
    const payload = pending.join(','); if (payload !== thumbPrioLastPayload) { thumbPrioLastPayload = payload; emit('thumb-priority', pending) }
  }, 250)
})
const syncScrollPosition = (top: number) => { currentScrollTop = top; const b = scrollBand(top); if (b !== scrollBandTop.value) scrollBandTop.value = b }
function emitNearBottomIfNeeded() { const el = scroller.value; if (!el) return; const vh = el.clientHeight || viewportHeight.value; if (vh > 0 && Math.max(0, el.scrollHeight - el.scrollTop - vh) <= 2 * vh) emit('near-bottom') }
const scheduleVisible = () => { if (!frame) frame = requestAnimationFrame(() => { frame = 0; syncScrollPosition(scroller.value?.scrollTop ?? 0); emitNearBottomIfNeeded() }) }
const onScroll = () => { emit('scroll-activity'); scheduleVisible() }
const resetScroll = () => { if (scroller.value) scroller.value.scrollTop = 0; syncScrollPosition(0) }
const getTopAnchor = (): ScrollAnchor | null => findTopAnchorInColumns(layoutData.value.columns, scroller.value?.scrollTop ?? currentScrollTop)
function restoreAnchor(anchor: ScrollAnchor): boolean {
  const top = anchorScrollTop(layouts.value, anchor, getLayoutByIdMap()); if (top === null || !scroller.value) return false
  if (Math.abs(scroller.value.scrollTop - top) >= 1) scroller.value.scrollTop = top
  syncScrollPosition(scroller.value.scrollTop); return true
}
function applySize(w: number, h: number) {
  const nextW = Math.floor(w), nextH = Math.floor(h)
  if (nextW === viewportWidth.value && nextH === viewportHeight.value) return
  const anchor = getTopAnchor(); viewportWidth.value = nextW; viewportHeight.value = nextH
  void nextTick(() => { if (anchor) restoreAnchor(anchor); emitNearBottomIfNeeded() })
}
watch(() => props.layoutFrozen, (frozen) => { if (frozen) return; const el = scroller.value, t = frozenResize ?? (el ? { width: el.clientWidth, height: el.clientHeight } : null); frozenResize = null; if (t) applySize(t.width, t.height) })
onMounted(() => {
  observer = new ResizeObserver(([e]) => {
    const sz = { width: Math.floor(e.contentRect.width), height: Math.floor(e.contentRect.height) }
    if (props.layoutFrozen) { frozenResize = sz; pendingResize = null; if (resizeFrame) { cancelAnimationFrame(resizeFrame); resizeFrame = 0 }; return }
    if (sz.width === viewportWidth.value && sz.height === viewportHeight.value) { pendingResize = null; return }
    pendingResize = sz; if (resizeFrame) return
    resizeFrame = requestAnimationFrame(() => {
      resizeFrame = 0; const n = pendingResize; pendingResize = null; if (!n) return
      if (props.layoutFrozen) { frozenResize = n; return }
      const changed = n.width !== viewportWidth.value || n.height !== viewportHeight.value
      if (n.width !== viewportWidth.value) viewportWidth.value = n.width
      if (n.height !== viewportHeight.value) viewportHeight.value = n.height
      if (changed) { syncScrollPosition(scroller.value?.scrollTop ?? 0); emitNearBottomIfNeeded() }
    })
  })
  if (scroller.value) observer.observe(scroller.value); void nextTick(emitNearBottomIfNeeded)
})
watch(() => props.groups.length, (c) => { if (c > 0 && !hasRevealed) { hasRevealed = true; initialReveal.value = true; window.clearTimeout(revealTimer); revealTimer = window.setTimeout(() => { initialReveal.value = false }, 700) } }, { immediate: true })
onBeforeUnmount(() => { observer?.disconnect(); if (frame) cancelAnimationFrame(frame); if (resizeFrame) cancelAnimationFrame(resizeFrame); window.clearTimeout(revealTimer); window.clearTimeout(hoverIntentTimer); window.clearTimeout(thumbPrioTimer) })
function handleKeydown(e: KeyboardEvent, item: CardLayout) {
  if (e.key === 'Enter') { e.preventDefault(); emit('open-item', item.id); return }
  if (['ArrowUp', 'ArrowDown', 'ArrowLeft', 'ArrowRight'].includes(e.key)) {
    const next = findNextInColumns(layoutData.value.columns, item, e.key as NavDirection)
    if (next) { e.preventDefault(); e.stopPropagation(); emit('navigate-item', next); void focusItem(next) }
  }
}
async function focusItem(id: string) {
  const t = getLayoutByIdMap().get(id), el = scroller.value; if (!t || !el) return
  const top = Math.max(0, t.y - 16), bottom = t.y + t.height + 16
  if (top < el.scrollTop) el.scrollTop = top; else if (bottom > el.scrollTop + el.clientHeight) el.scrollTop = bottom - el.clientHeight
  syncScrollPosition(el.scrollTop); await nextTick(); el.querySelector<HTMLElement>(`[data-item-id="${CSS.escape(id)}"]`)?.focus({ preventScroll: true })
}
const contextMenu = (g: ItemGroupDTO, e: MouseEvent) => { e.preventDefault(); emit('context-menu', { itemId: g.cover.id, x: e.clientX, y: e.clientY }) }
const menuButton = (g: ItemGroupDTO, e: MouseEvent) => { const r = (e.currentTarget as HTMLElement).getBoundingClientRect(); emit('context-menu', { itemId: g.cover.id, x: r.left, y: r.bottom + 4 }) }
const brokenSrcs = ref<Record<string, true>>({}), hoverVideoId = ref(''), hoverFailedSrc = ref(''), hoverWebId = ref(''), hoverAudioId = ref(''), audioPeaks = ref<Record<string, number[]>>({})
const markBrokenSrc = (s: string) => { if (s && !brokenSrcs.value[s]) brokenSrcs.value = { ...brokenSrcs.value, [s]: true } }
const cardHoverState = (i: CardLayout) => hoverVideoId.value === i.id ? (i.item.hoverVideoUrl && hoverFailedSrc.value !== i.item.hoverVideoUrl ? 'v:1' : 'v:0') : hoverWebId.value === i.id ? 'w:1' : hoverAudioId.value === i.id ? `a:${audioPeaks.value[i.id]?.length ?? 0}` : ''
const canHoverPlay = () => !window.matchMedia('(hover: none)').matches && !window.matchMedia('(prefers-reduced-motion: reduce)').matches && document.documentElement.dataset.motionPaused !== 'true'
const HOVER_INTENT_DELAY_MS = 140
function onCardMediaEnter(item: CardLayout) {
  if (!canHoverPlay()) return
  window.clearTimeout(hoverIntentTimer)
  hoverIntentTimer = window.setTimeout(() => {
    const url = item.item.hoverVideoUrl; if (url && url !== hoverFailedSrc.value) hoverVideoId.value = item.id
    if (props.gridView !== 'list' && item.item.group.cover.hoverHtmlUrl) hoverWebId.value = item.id
    if (item.item.group.cover.kind === 'audio' && item.item.group.cover.mediaUrl) {
      hoverAudioId.value = item.id; void decodeAudioPeaks(item.item.group.cover.mediaUrl, 40).then((p) => { if (p.length) audioPeaks.value = { ...audioPeaks.value, [item.id]: p } })
    }
  }, HOVER_INTENT_DELAY_MS)
}
function onCardMediaLeave(item: CardLayout) { window.clearTimeout(hoverIntentTimer); hoverIntentTimer = 0; if (hoverVideoId.value === item.id) hoverVideoId.value = ''; if (hoverWebId.value === item.id) hoverWebId.value = ''; if (hoverAudioId.value === item.id) hoverAudioId.value = '' }
const webFrameStyle = (i: CardLayout) => ({ width: `${Math.max(1, Math.round(i.width))}px`, height: `${Math.max(1, Math.round(mediaHeight(i)))}px` })
const playHoverVideo = (e: Event) => { void (e.currentTarget as HTMLVideoElement).play().catch(() => {}) }
const onHoverVideoError = (i: CardLayout) => { hoverFailedSrc.value = i.item.hoverVideoUrl }
defineExpose({ getContainerEl: () => scroller.value, focusItem, getVisibleCount: () => visible.value.length, getTopAnchor, restoreAnchor, resetScroll })
</script>
<template>
  <div ref="scroller" class="gallery-scroller scroller" :data-view="gridView" role="grid" aria-label="资产画廊" :aria-rowcount="groups.length" @scroll.passive="onScroll">
    <div v-if="loading && groups.length === 0" class="state-box" role="status">正在读取资产…</div>
    <div v-else-if="groups.length === 0" class="state-box">
      <div class="state-orbit"><IconSvg :name="connected ? isAssetsHome ? 'spark' : 'all' : 'alert'" :size="24" /></div>
      <h2 class="state-title">{{ !connected ? '请在桌面窗口中打开' : hasActiveFilters ? '未找到匹配条目' : isAssetsHome && (totalLibraryCount ?? 0) > 0 ? '还没有精选资产' : '当前视图暂无条目' }}</h2>
      <button v-if="hasActiveFilters" type="button" class="btn btn-subtle" @click="emit('clear-filters')">清空筛选</button>
      <div v-else-if="connected" class="state-actions"><button v-if="isAssetsHome && (totalLibraryCount ?? 0) > 0" type="button" class="btn btn-primary" @click="emit('view-all')">查看全部内容</button><button type="button" class="btn btn-subtle" @click="emit('open-create-note')"><IconSvg name="plus" />记一条灵感</button></div>
    </div>
    <div v-else class="gallery-canvas" :class="{ 'ds-stagger': initialReveal }" :style="{ height: `${canvasHeight}px` }">
      <article v-for="item in visible" :key="item.item.key" v-memo="[item.item.group, item.x, item.y, item.width, item.height, selectedIds.has(item.id), focusableId === item.id, cardHoverState(item), Boolean(item.item.thumbUrl && brokenSrcs[item.item.thumbUrl]), gridView, showCardTitles]" class="asset-card" :class="{ 'is-selected': selectedIds.has(item.id), 'is-missing': item.item.group.cover.missing, 'is-list': gridView === 'list' }" :style="{ transform: `translate(${item.x}px, ${item.y}px)`, width: `${item.width}px`, height: `${item.height}px` }" :data-item-id="item.id" :tabindex="focusableId === item.id ? 0 : -1" role="gridcell" :aria-selected="selectedIds.has(item.id)" :aria-label="item.item.title" @click="emit('select-item', item.id, $event)" @dblclick="emit('open-item', item.id)" @keydown="handleKeydown($event, item)" @contextmenu="contextMenu(item.item.group, $event)">
        <div class="card-media" :style="mediaStyle(item)" @pointerenter="onCardMediaEnter(item)" @pointerleave="onCardMediaLeave(item)">
          <HeldCardImage v-if="item.item.thumbUrl && !brokenSrcs[item.item.thumbUrl]" :cover="item.item.group.cover" :alt="item.item.title" :blur-url="item.item.blurUrl" @broken="markBrokenSrc" />
          <img v-else-if="item.item.blurUrl" :src="item.item.blurUrl" alt="" aria-hidden="true" class="media-blurhash" />
          <div v-else-if="item.item.group.cover.previewText" class="text-placeholder"><p>{{ item.item.group.cover.previewText }}</p></div>
          <FontSpecimen v-else-if="item.item.isFont" :cover="item.item.group.cover" />
          <div v-else-if="item.item.isEpub" class="epub-cover"><IconSvg name="book" :size="30" class="doc-icon" /><span class="epub-title">{{ item.item.title }}</span><span class="doc-chip">EPUB</span></div>
          <div v-else class="doc-placeholder"><IconSvg :name="item.item.placeholderIcon" :size="34" class="doc-icon" /><span class="doc-chip">{{ item.item.docChip }}</span><span class="doc-kind">{{ item.item.kindLabel }}</span></div>
          <video v-if="hoverVideoId === item.id && item.item.hoverVideoUrl && hoverFailedSrc !== item.item.hoverVideoUrl" class="media-video" :src="item.item.hoverVideoUrl" muted loop playsinline preload="auto" :aria-label="item.item.title" @loadedmetadata="playHoverVideo" @error="onHoverVideoError(item)" />
          <iframe v-if="gridView !== 'list' && hoverWebId === item.id && item.item.group.cover.hoverHtmlUrl" class="media-html" :style="webFrameStyle(item)" :src="item.item.group.cover.hoverHtmlUrl" sandbox="allow-scripts" loading="lazy" referrerpolicy="no-referrer" tabindex="-1" aria-hidden="true" />
          <div v-if="hoverAudioId === item.id && audioPeaks[item.id]" class="media-waveform" aria-hidden="true"><span v-for="(peak, i) in audioPeaks[item.id]" :key="i" :style="{ height: `${Math.max(8, Math.round(peak * 100))}%` }" /></div>
          <span v-if="selectedIds.has(item.id)" class="select-check"><IconSvg name="check" /></span>
          <div class="media-badges"><span v-if="item.item.group.cover.missing" class="badge is-warn">缺失</span><span v-else-if="item.item.group.cover.assetTier === 'asset'" class="badge is-asset">精选</span></div>
          <button type="button" class="card-menu-btn" :aria-label="`更多操作：${item.item.title}`" data-tooltip="更多操作" @click.stop="menuButton(item.item.group, $event)"><IconSvg name="more" /></button>
        </div>
        <div v-if="gridView !== 'list' && showCardTitles" class="card-body"><span class="card-title" :title="item.item.title">{{ item.item.displayTitle }}</span><div class="card-foot"><span>{{ item.item.foot }}</span><time>{{ item.item.timeLabel }}</time></div></div>
        <div v-if="gridView === 'list'" class="list-body"><span class="card-title">{{ item.item.displayTitle }}</span><span class="list-meta">{{ item.item.listMeta }}</span><time>{{ item.item.timeLabel }}</time></div>
      </article>
    </div>
    <div v-if="loadingMore && groups.length" class="load-more-hint" role="status">正在加载更多…</div>
  </div>
</template>
<style scoped>
.gallery-scroller { flex: 1; min-height: 0; overflow-y: auto; padding-top: 16px; padding-bottom: 16px; background: var(--ds-background-primary); position: relative; }
.gallery-canvas { position: relative; min-width: 0; contain: layout; }
.asset-card { position: absolute; inset: 0 auto auto 0; cursor: default; user-select: none; outline-offset: 4px; contain: layout style; }
.card-media { position: relative; overflow: hidden; contain: layout style paint; border-radius: var(--ds-radius-xl); background: var(--ds-background-elevated); border: var(--ds-border-width) solid var(--ds-border-subtle); transition: border-color var(--ds-duration-fast) var(--ds-easing-standard); }
.card-media :deep(.media-img) { display: block; width: 100%; height: 100%; object-fit: cover; border-radius: inherit; position: relative; z-index: 1; }
.card-media :deep(.media-blurhash) { position: absolute; inset: 0; width: 100%; height: 100%; object-fit: cover; z-index: 0; }
.media-video { position: absolute; inset: 0; width: 100%; height: 100%; object-fit: cover; z-index: 1; background: #000; }
.media-html { position: absolute; inset: 0; border: 0; pointer-events: none; z-index: 1; background: transparent; }
.media-waveform { position: absolute; inset: 0; z-index: 1; display: flex; align-items: center; gap: 4px; padding: 16px; background: var(--ds-media-background); opacity: .92; } .media-waveform span { flex: 1; min-height: 8%; border-radius: var(--ds-radius-full); background: var(--ds-accent); }
.font-placeholder { height: 100%; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 4px; position: relative; z-index: 1; background: var(--ds-background-secondary); color: var(--ds-foreground-primary); font-size: 22px; line-height: 1.3; letter-spacing: .02em; }
.epub-cover { height: 100%; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 8px; padding: 16px; position: relative; z-index: 1; background: var(--ds-background-secondary); text-align: center; }
.epub-title { font-family: Georgia, 'Songti SC', 'STSong', serif; font-size: 16px; line-height: 1.45; color: var(--ds-foreground-primary); display: -webkit-box; -webkit-line-clamp: 3; -webkit-box-orient: vertical; overflow: hidden; }
.asset-card.is-selected .card-media { border-color: var(--ds-accent); box-shadow: inset 0 0 0 1px var(--ds-accent); }
.doc-placeholder { height: 100%; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 8px; position: relative; z-index: 1; background: var(--ds-background-secondary); }
.doc-icon, .doc-kind { color: var(--ds-foreground-tertiary); } .doc-kind { font-size: var(--ds-text-mini); }
.doc-chip { background: var(--ds-background-primary); color: var(--ds-foreground-secondary); border-radius: var(--ds-radius-md); border: var(--ds-border-width) solid var(--ds-border-subtle); padding: 8px 16px; font-size: var(--ds-text-mini); font-weight: var(--ds-weight-bold); letter-spacing: .06em; }
.text-placeholder { height: 100%; padding: 36px 52px 40px var(--ds-space-lg); background: var(--ds-background-elevated); position: relative; z-index: 1; overflow: hidden; }
.text-placeholder p { margin: 0; color: var(--ds-foreground-primary); font-size: var(--ds-text-body); line-height: 1.5; display: -webkit-box; -webkit-line-clamp: 8; -webkit-box-orient: vertical; overflow: hidden; white-space: pre-wrap; word-break: break-word; text-align: left; -webkit-mask-image: linear-gradient(to bottom, #000 calc(100% - 36px), transparent); mask-image: linear-gradient(to bottom, #000 calc(100% - 36px), transparent); }
.select-check { position: absolute; top: 8px; right: 8px; width: 24px; height: 24px; border-radius: var(--ds-radius-full); background: var(--ds-accent); color: var(--ds-accent-contrast); display: grid; place-items: center; z-index: 2; }
.media-badges { position: absolute; top: 8px; left: 8px; display: flex; gap: 4px; pointer-events: none; z-index: 2; }
.badge { min-height: 24px; padding: 4px 8px; border-radius: var(--ds-radius-md); background: var(--ds-media-background); color: var(--ds-media-foreground-primary); font-size: var(--ds-text-micro); }
.badge.is-asset { background: var(--ds-accent); color: var(--ds-accent-contrast); } .badge.is-warn { background: var(--ds-danger); color: #fff; }
.card-menu-btn { position: absolute; right: 8px; bottom: 8px; width: var(--ds-size-sm); height: var(--ds-size-sm); border-radius: var(--ds-radius-md); background: var(--ds-background-elevated); border: var(--ds-border-width) solid var(--ds-border-subtle); display: grid; place-items: center; color: var(--ds-foreground-primary); opacity: 0; transition: opacity var(--ds-duration-fast) var(--ds-easing-standard), background-color var(--ds-duration-fast) var(--ds-easing-standard), transform var(--ds-duration-release) var(--ds-easing-spring-ui); z-index: 2; }
.card-menu-btn:hover { background: var(--ds-surface-primary); } .asset-card:hover .card-menu-btn, .asset-card:focus-within .card-menu-btn { opacity: 1; } @media (hover: none) { .card-menu-btn { opacity: 1; } }
.card-body { padding: 8px 8px 0; } .card-title { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--ds-text-body); font-weight: var(--ds-weight-semibold); color: var(--ds-foreground-primary); }
.card-foot { display: flex; justify-content: space-between; gap: 8px; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); margin-top: 4px; min-width: 0; }
.card-foot > * { overflow: hidden; white-space: nowrap; text-overflow: ellipsis; } .card-foot time { font-variant-numeric: tabular-nums; flex-shrink: 0; }
.asset-card.is-list { display: flex; align-items: center; gap: 16px; padding: 8px; border-radius: var(--ds-radius-xl); border: var(--ds-border-width) solid transparent; transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), border-color var(--ds-duration-fast) var(--ds-easing-standard); }
.asset-card.is-list:hover { background: var(--ds-surface-primary); } .asset-card.is-list .card-media { flex: 0 0 56px; width: 56px; border-radius: var(--ds-radius-md); }
.asset-card.is-list.is-selected { background: var(--ds-surface-primary); border-color: var(--ds-border-subtle); }
.list-body { flex: 1; min-width: 0; display: flex; align-items: center; gap: 12px; } .list-body .card-title { flex: 1; min-width: 0; }
.list-meta { color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; max-width: 40%; }
.list-body time { color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); font-variant-numeric: tabular-nums; }
.state-box { min-height: 100%; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 16px; text-align: center; padding: 48px; color: var(--ds-foreground-secondary); }
.state-orbit { width: 56px; height: 56px; border-radius: var(--ds-radius-full); border: var(--ds-border-width) solid var(--ds-border-strong); background: var(--ds-background-elevated); color: var(--ds-accent); display: grid; place-items: center; }
.state-title { margin: 0; font-size: var(--ds-text-title); line-height: var(--ds-leading-title); letter-spacing: -0.02em; font-weight: var(--ds-weight-semibold); color: var(--ds-foreground-primary); text-wrap: balance; }
.state-actions { display: flex; gap: 8px; } .load-more-hint { padding: 16px; text-align: center; color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); }
@media (prefers-reduced-motion: no-preference) { html:not([data-motion-paused='true']) .asset-card:hover .card-media { border-color: var(--ds-border-strong); } html:not([data-motion-paused='true']) .select-check { animation: check-in 120ms var(--ds-easing-snap); } @keyframes check-in { from { opacity: 0; transform: scale(.92); } } }
</style>
