<script setup lang="ts">
import { useCardMotion } from '../composables/useCardMotion'
import MediaDuration from './MediaDuration.vue'
import ContentFace from './ContentFace.vue'
import PhotoPreview from './PhotoPreview.vue'
import { extension, nativePhoto, previewFamily } from '../utils/preview'
import { computed, defineComponent, h, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { GridViewMode, ItemGroupDTO, ItemSummaryDTO } from '../types/ipc'
import { cardFallbackImageUrl, cardThumbnailUrl, formatTimeShort, isEpubExt, isFontExt, kindDisplayLabel, kindPlaceholderIcon } from '../utils/format'
import { anchorScrollTop, collectVisible, computeMaxNodes, findNextInColumns, findTopAnchorInColumns, GALLERY_MAX_RENDERED_NODES, GALLERY_VIRTUAL_BUFFER_PX, scrollBand, type NavDirection, type ScrollAnchor } from '../utils/virtualLayout'
import { columnCountForWidth, columnCountForWidthStable, layoutGallery, titleBlockHeight, type PositionedItem } from '../utils/gridLayout'
import { blurHashToDataUrl, isValidBlurHash } from '../utils/blurhash'
import { useHeldImage } from '../composables/useHeldImage'
import { useItemDragOut } from '../composables/useItemDragOut'
import MediaPlayer from './MediaPlayer.vue'
import DocumentPreview from './DocumentPreview.vue'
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
        ...(p.blurUrl && (!currentSrc || loadedSrc.value !== currentSrc) ? [h('img', { src: p.blurUrl, alt: '', 'aria-hidden': 'true', class: 'media-blurhash', draggable: false })] : []),
        h('img', { ref: imgRef, style: p.cover.kind === 'image' ? { objectFit: 'cover', objectPosition: 'center' } : { objectFit: 'contain', objectPosition: 'center' }, src: currentSrc || undefined, alt: p.alt, class: 'media-img', decoding: 'async', draggable: false, width: p.cover.pixelWidth || undefined, height: p.cover.pixelHeight || undefined, onLoad, onError: handleError }),
      ]
    }
  },
})
const FontSpecimen = defineComponent({
  name: 'FontSpecimen', props: { cover: { type: Object as () => ItemSummaryDTO, required: true } },
  setup(p) {
    const family = computed(() => `assetry-card-${(p.cover.uid || p.cover.id).replace(/[^a-zA-Z0-9_-]/g, '')}`), loaded = ref(false)
    let face: FontFace | null = null, disposed = false
    onMounted(async () => {
      if (!p.cover.mediaUrl || typeof FontFace === 'undefined') return
      try { face = new FontFace(family.value, `url("${p.cover.mediaUrl}")`); await face.load(); if (disposed) return; document.fonts.add(face); loaded.value = true } catch { loaded.value = false }
    })
    onBeforeUnmount(() => { disposed = true; if (face) document.fonts.delete(face) })
    return () => !loaded.value ? h(IconSvg,{name:'file-text',size:24}) : h('div', { class: 'font-placeholder', 'aria-hidden': 'true', style: loaded.value ? { fontFamily: family.value } : undefined }, [h('span', 'ABCDEFG'), h('span', 'abcdefg'), h('span', '0123456')])
  },
})
const props = withDefaults(defineProps<{
  groups: ItemGroupDTO[]; selectedIds: Set<string>; primarySelectedId: string | null; loading: boolean; connected: boolean
  hasActiveFilters: boolean; isAssetsHome?: boolean; totalLibraryCount?: number; loadingMore?: boolean
  gridView?: GridViewMode; gridDensity?: number; layoutFrozen?: boolean
}>(), { gridView: 'justified', gridDensity: 0.5, layoutFrozen: false })
const emit = defineEmits<{
  'select-item': [itemId: string, ev: MouseEvent | KeyboardEvent]; 'open-item': [itemId: string]
  'context-menu': [payload: { itemId: string; x: number; y: number }]; 'clear-filters': []; 'view-all': []
  'open-create-note': []; 'navigate-item': [itemId: string]; 'near-bottom': []; 'thumb-priority': [ids: string[]]; 'scroll-activity': []
}>()
interface CardVM {
  id: string; key: string; aspectRatio: number; hasMedia: boolean; group: ItemGroupDTO; thumbUrl: string; blurUrl: string
  title: string; displayTitle: string; listMeta: string; timeLabel: string; baseColor: string; hoverVideoUrl: string
  isFont: boolean; isEpub: boolean; placeholderIcon: ReturnType<typeof kindPlaceholderIcon>; needsThumb: boolean
}
type CardLayout = PositionedItem<CardVM>
const cardVmCache = new WeakMap<ItemGroupDTO, CardVM>()
function getCardVM(group: ItemGroupDTO): CardVM {
  const cached = cardVmCache.get(group); if (cached) return cached
  const c = group.cover, isFont = isFontExt(c.ext), isEpub = isEpubExt(c.ext), isTextPreview = (c.kind === 'text' || c.kind === 'code') && Boolean(c.previewText), raw = cardThumbnailUrl(c)
  const thumbUrl = isTextPreview || isFont || isEpub || c.kind === 'archive' ? '' : raw
  const hash = c.blurhash?.trim() || ''
  const title = group.displayTitle || c.title || '', kindLabel = kindDisplayLabel(c.kind, c.ext)
  const tagsLabel = group.tags.length ? group.tags.slice(0, 2).map((t) => '#' + t).join(' ') : ''
  let blurCached: string | null = null, timeCached: string | null = null
  const vm: CardVM = {
    id: c.id, key: group.key || c.id, aspectRatio: isTextPreview ? 1 : c.aspectRatio > 0 ? c.aspectRatio : c.pixelWidth > 0 && c.pixelHeight > 0 ? c.pixelWidth / c.pixelHeight : 4 / 3,
    hasMedia: Boolean(raw) || c.kind === 'image' || Boolean(hash), group, thumbUrl,
    get blurUrl() { if (blurCached === null) { blurCached = hash && isValidBlurHash(hash) ? (() => { try { return blurHashToDataUrl(hash) } catch { return '' } })() : '' } return blurCached },
    title, displayTitle: title || '未命名条目', listMeta: kindLabel + ' · ' + tagsLabel,
    get timeLabel() { if (timeCached === null) timeCached = formatTimeShort(c.updatedAt || c.createdAt); return timeCached },
    baseColor: c.dominantColors?.[0] || '',
    hoverVideoUrl: group.hoverVideoUrl || (c.kind === 'video' ? c.mediaUrl : ''), isFont, isEpub, placeholderIcon: kindPlaceholderIcon(c.kind, c.ext),
    needsThumb: !c.missing && !isTextPreview && c.kind !== 'note' && !isFont && !isEpub && c.kind !== 'archive' && (!c.thumbUrl || (c.kind === 'image' && !hash)),
  }
  cardVmCache.set(group, vm); return vm
}
const scroller = ref<HTMLElement | null>(null), viewportWidth = ref(800), viewportHeight = ref(600), scrollBandTop = ref(0), stableColumnCount = ref(0)
let currentScrollTop = 0, observer: ResizeObserver | null = null, frame = 0, frozenResize: { width: number; height: number } | null = null, thumbPrioTimer = 0, thumbPrioWindowSig = '', thumbPrioLastPayload = '', hoverIntentTimer = 0
let byIdSource: CardLayout[] | null = null, byIdCache = new Map<string, CardLayout>()
watch([viewportWidth, () => props.gridDensity, () => props.gridView], ([w, density, mode]) => {
  if (mode === 'list' || mode === 'justified') { stableColumnCount.value = 1; return }
  stableColumnCount.value = stableColumnCount.value >= 1 ? columnCountForWidthStable(w, density, stableColumnCount.value) : columnCountForWidth(w, density)
}, { immediate: true, flush: 'sync' })
// 卡片 VM 仅在 props.groups 变更时构建，避免窗口拖拽缩放时每像素重复分配 10k 数组
const cardVMs = computed(() => {
  const input = new Array<CardVM>(props.groups.length)
  for (let i = 0; i < props.groups.length; i++) input[i] = getCardVM(props.groups[i])
  return input
})
const layoutData = computed(() =>
  layoutGallery(cardVMs.value, { mode: props.gridView, viewportWidth: viewportWidth.value, density: props.gridDensity, showCardTitles: false, prevColumnCount: stableColumnCount.value })
)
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
const cardTitleHeight = computed(() => titleBlockHeight({ mode: props.gridView, showCardTitles: false }))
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
function emitNearBottomIfNeeded() { const el = scroller.value; if (!el) return; const vh = viewportHeight.value || el.clientHeight; const sh = canvasHeight.value || el.scrollHeight; if (vh > 0 && Math.max(0, sh - currentScrollTop - vh) <= 2 * vh) emit('near-bottom') }
const scheduleVisible = () => { if (!frame) frame = requestAnimationFrame(() => { frame = 0; syncScrollPosition(scroller.value?.scrollTop ?? 0); emitNearBottomIfNeeded() }) }
const onScroll = () => { stopPreview(); emit('scroll-activity'); scheduleVisible() }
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
  if (hoverIntentTimer) { window.clearTimeout(hoverIntentTimer); hoverIntentTimer = 0 }
  const el = scroller.value
  const anchor = el && currentScrollTop > 0 && nextW !== viewportWidth.value ? getTopAnchor() : null
  viewportWidth.value = nextW; viewportHeight.value = nextH
  if (anchor) void nextTick(() => { restoreAnchor(anchor); emitNearBottomIfNeeded() })
  else { syncScrollPosition(currentScrollTop); emitNearBottomIfNeeded() }
}
watch(() => props.layoutFrozen, (frozen) => { if (frozen) return; const el = scroller.value, t = frozenResize ?? (el ? { width: el.clientWidth, height: el.clientHeight } : null); frozenResize = null; if (t) applySize(t.width, t.height) })
onMounted(() => {
  // ResizeObserver 已在每帧绘制前触发一次，直接同步更新避免 rAF 延迟一帧导致骤停补跳
  observer = new ResizeObserver(([e]) => {
    const sz = { width: Math.floor(e.contentRect.width), height: Math.floor(e.contentRect.height) }
    if (props.layoutFrozen) { frozenResize = sz; return }
    applySize(sz.width, sz.height)
  })
  if (scroller.value) observer.observe(scroller.value); void nextTick(emitNearBottomIfNeeded)
})
useCardMotion(scroller, () => props.groups, () => props.gridView + props.gridDensity)
onBeforeUnmount(() => { observer?.disconnect(); if (frame) cancelAnimationFrame(frame); window.clearTimeout(hoverIntentTimer); window.clearTimeout(thumbPrioTimer) })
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
const brokenSrcs = ref<Record<string, true>>({}), hoverVideoId = ref(''), hoverFailedSrc = ref(''), hoverWebId = ref('')
const markBrokenSrc = (s: string) => { if (s && !brokenSrcs.value[s]) brokenSrcs.value = { ...brokenSrcs.value, [s]: true } }
const cardHoverState = (i: CardLayout) => hoverVideoId.value === i.id ? (i.item.hoverVideoUrl && hoverFailedSrc.value !== i.item.hoverVideoUrl ? 'v:1' : 'v:0') : hoverWebId.value === i.id ? 'w:1' : ''
const canHoverPlay = () => !window.matchMedia('(hover: none)').matches && !window.matchMedia('(prefers-reduced-motion: reduce)').matches && document.documentElement.dataset.motionPaused !== 'true'
const liveId = ref('')
const HOVER_INTENT_DELAY_MS = 140
function stopPreview() {
  window.clearTimeout(hoverIntentTimer)
  hoverWebId.value = hoverVideoId.value = liveId.value = ''
}
function stopIfInspector(e: Event) { if ((e.target as HTMLElement).closest('.inspector')) stopPreview() }
function scrub(e: PointerEvent) {
  const video = (e.currentTarget as HTMLElement).querySelector('video')
  if (!video || !Number.isFinite(video.duration) || !e.movementX) return
  const box = video.getBoundingClientRect()
  video.currentTime = video.duration * Math.min(.999, Math.max(0, (e.clientX-box.left)/box.width))
}
watch(() => props.primarySelectedId, stopPreview)
onMounted(() => {
  document.addEventListener('visibilitychange',stopPreview)
  window.addEventListener('blur',stopPreview)
  document.addEventListener('play',stopIfInspector,true)
})
onBeforeUnmount(() => {
  document.removeEventListener('visibilitychange',stopPreview)
  window.removeEventListener('blur',stopPreview)
  document.removeEventListener('play',stopIfInspector,true)
})
function onCardMediaEnter(item: CardLayout) {
  stopPreview()
  if (!canHoverPlay() || props.primarySelectedId === item.id && document.querySelector('.inspector')) return
  window.clearTimeout(hoverIntentTimer)
  hoverIntentTimer = window.setTimeout(() => {
    if (document.hidden || !canHoverPlay() || Array.from(document.querySelectorAll<HTMLMediaElement>('.inspector video,.inspector audio')).some(m => !m.paused)) return
    liveId.value = item.id
    const url = item.item.hoverVideoUrl; if (url && url !== hoverFailedSrc.value) hoverVideoId.value = item.id
    if (props.gridView !== 'list' && item.item.group.cover.hoverHtmlUrl) hoverWebId.value = item.id
  }, HOVER_INTENT_DELAY_MS)
}
function onCardMediaLeave() { stopPreview() }
const webFrameStyle = (i: CardLayout) => ({ width: `${Math.max(1, Math.round(i.width))}px`, height: `${Math.max(1, Math.round(mediaHeight(i)))}px` })
function playHoverVideo(e: Event) {
  const video = e.currentTarget as HTMLVideoElement
  void video.play().catch(() => { if (video.isConnected) hoverFailedSrc.value = video.src })
}
const onHoverVideoError = (i: CardLayout) => { hoverFailedSrc.value = i.item.hoverVideoUrl }
const { onDragPointerDown } = useItemDragOut()
const onCardPointerDown = (e: PointerEvent, item: CardLayout) => { onDragPointerDown(e, { itemId: item.id, selectedIds: props.selectedIds, width: item.width, height: mediaHeight(item) }) }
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
    <div v-else class="gallery-canvas" :style="{ height: `${canvasHeight}px` }">
      <article v-for="item in visible" :key="item.item.key" v-memo="[item.item.group, item.x, item.y, item.width, item.height, selectedIds.has(item.id), focusableId === item.id, cardHoverState(item), Boolean(item.item.thumbUrl && brokenSrcs[item.item.thumbUrl]), gridView, selectedIds.size > 1, liveId === item.id]" class="asset-card" :class="{ 'is-selected': selectedIds.has(item.id), 'is-missing': item.item.group.cover.missing, 'is-list': gridView === 'list' }" :style="{ transform: `translate(${item.x}px, ${item.y}px)`, width: `${item.width}px`, height: `${item.height}px` }" :data-item-id="item.id" :tabindex="focusableId === item.id ? 0 : -1" role="gridcell" :aria-selected="selectedIds.has(item.id)" :aria-label="item.item.title" @pointerdown="onCardPointerDown($event, item)" @dragstart.prevent @click="emit('select-item', item.id, $event)" @dblclick="emit('open-item', item.id)" @keydown="handleKeydown($event, item)" @contextmenu="contextMenu(item.item.group, $event)">
        <div class="card-media" :style="mediaStyle(item)" @pointerenter="onCardMediaEnter(item)" @pointerleave="onCardMediaLeave" @pointermove="scrub">
          <ContentFace v-if="item.item.group.cover.mediaUrl && previewFamily(item.item.group.cover.ext)==='model'" :key="item.item.group.cover.mediaUrl" :item="item.item.group.cover" />
          <div v-else-if="item.item.group.cover.previewText && ['text','code','note'].includes(item.item.group.cover.kind)" class="text-placeholder"><p>{{ item.item.group.cover.previewText }}</p></div>
          <HeldCardImage v-else-if="item.item.thumbUrl && !brokenSrcs[item.item.thumbUrl]" :cover="item.item.group.cover" :alt="item.item.title" :blur-url="item.item.blurUrl" @broken="markBrokenSrc" />
          <img v-else-if="item.item.blurUrl" :src="item.item.blurUrl" alt="" aria-hidden="true" class="media-blurhash" draggable="false" />
          <div v-else-if="item.item.group.cover.previewText" class="text-placeholder"><p>{{ item.item.group.cover.previewText }}</p></div>
          <FontSpecimen v-else-if="item.item.isFont" :cover="item.item.group.cover" />
          <div v-else-if="item.item.isEpub" class="epub-cover"><IconSvg name="book" :size="30" class="doc-icon" /></div>
          <div v-else class="doc-placeholder"><IconSvg :name="item.item.placeholderIcon" :size="34" class="doc-icon" /></div>
          <ContentFace v-if="item.item.group.cover.mediaUrl && item.item.group.cover.sizeBytes <= 2097152 && (previewFamily(item.item.group.cover.ext)==='document' || (!previewFamily(item.item.group.cover.ext) && !item.item.group.cover.previewText && item.item.group.cover.sizeBytes <= 524288 && ['text','code'].includes(item.item.group.cover.kind)))" :key="item.item.group.cover.mediaUrl" :item="item.item.group.cover" />
          <img v-if="liveId === item.id && !item.item.hoverVideoUrl && item.item.group.cover.mediaUrl && ['gif','webp','svg','apng'].includes(extension(item.item.group.cover.ext))" :src="item.item.group.cover.mediaUrl" draggable="false" class="animated-image" alt="" />
          <video v-if="hoverVideoId === item.id && item.item.hoverVideoUrl && hoverFailedSrc !== item.item.hoverVideoUrl" class="media-video" :src="item.item.hoverVideoUrl" muted loop playsinline preload="auto" :aria-label="item.item.title" @loadedmetadata="playHoverVideo" @error="onHoverVideoError(item)" />
          <span v-if="liveId === item.id && item.item.hoverVideoUrl && hoverFailedSrc === item.item.hoverVideoUrl" class="hover-error">无法播放，请用系统打开</span>
          <iframe v-if="gridView !== 'list' && hoverWebId === item.id && item.item.group.cover.hoverHtmlUrl" class="media-html" :style="webFrameStyle(item)" :src="item.item.group.cover.hoverHtmlUrl" sandbox="allow-scripts" loading="lazy" referrerpolicy="no-referrer" tabindex="-1" aria-hidden="true" />
          <template v-if="liveId === item.id && item.item.group.cover.mediaUrl">
            <MediaPlayer v-if="item.item.group.cover.kind === 'audio'" class="rich-face" :item="item.item.group.cover" compact />
            <PhotoPreview v-else-if="nativePhoto(item.item.group.cover.ext) || item.item.group.cover.motionUid" class="rich-face" :item="item.item.group.cover" compact />
            <DocumentPreview v-else-if="previewFamily(item.item.group.cover.ext)==='pdf' || (previewFamily(item.item.group.cover.ext)==='document' && item.item.group.cover.sizeBytes>2097152)" class="rich-face" :item="item.item.group.cover" compact />
          </template>
          <span v-if="selectedIds.size > 1 && selectedIds.has(item.id)" class="select-check"><IconSvg name="check" :size="14" /></span>
          <MediaDuration v-if="item.item.hoverVideoUrl || (item.item.group.cover.kind === 'audio' && item.item.group.cover.mediaUrl)" :key="item.item.hoverVideoUrl || item.item.group.cover.mediaUrl" :url="item.item.hoverVideoUrl || item.item.group.cover.mediaUrl" />
          <div class="media-badges"><span v-if="item.item.group.cover.missing" class="badge is-warn">缺失</span><span v-else-if="item.item.group.cover.mediaUrl && item.item.group.cover.ext" class="badge is-format">{{ extension(item.item.group.cover.ext).toUpperCase() }}</span></div>
        </div>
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
.card-media { position: relative; overflow: hidden; contain: layout style paint; container-type: inline-size; border-radius: var(--ds-radius-lg); background: var(--ds-background-elevated); border: var(--ds-border-width) solid var(--ds-border-subtle); transition: border-color var(--ds-duration-fast) var(--ds-easing-standard); }
.card-media :deep(.media-img) { display: block; width: 100%; height: 100%; object-fit: cover; border-radius: inherit; position: relative; z-index: 1; }
.card-media :deep(.media-blurhash) { position: absolute; inset: 0; width: 100%; height: 100%; object-fit: cover; z-index: 0; }
.animated-image { position: absolute; inset: 0; width: 100%; height: 100%; object-fit: cover; z-index: 1; }
.hover-error { position: absolute; inset: auto 8px 8px; padding: 4px; z-index: 3; border-radius: 8px; background: var(--ds-background-primary); font-size: var(--ds-text-small); }
.media-video { position: absolute; inset: 0; width: 100%; height: 100%; object-fit: cover; z-index: 1; background: #000; }
.media-html { position: absolute; inset: 0; border: 0; pointer-events: none; z-index: 1; background: transparent; }
.rich-face { position: absolute; inset: 0; z-index: 2; pointer-events: none; } .rich-face.player { pointer-events: auto; }
.font-placeholder { height: 100%; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 4px; position: relative; z-index: 1; background: var(--ds-background-secondary); color: var(--ds-foreground-primary); font-size: 22px; line-height: 1.3; letter-spacing: .02em; }
.epub-cover { height: 100%; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 8px; padding: 16px; position: relative; z-index: 1; background: var(--ds-background-secondary); text-align: center; }
.epub-title { font-family: Georgia, 'Songti SC', 'STSong', serif; font-size: 16px; line-height: 1.45; color: var(--ds-foreground-primary); display: -webkit-box; -webkit-line-clamp: 3; -webkit-box-orient: vertical; overflow: hidden; }
.asset-card.is-selected .card-media { outline: 2px solid var(--ds-accent); outline-offset: 2px; }
.asset-card.is-selected .card-title { color: var(--ds-accent-foreground); }
.doc-placeholder { height: 100%; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 8px; position: relative; z-index: 1; background: var(--ds-background-secondary); }
.doc-icon, .doc-kind { color: var(--ds-foreground-tertiary); } .doc-kind { font-size: var(--ds-text-mini); }
.doc-chip { background: var(--ds-background-primary); color: var(--ds-foreground-secondary); border-radius: var(--ds-radius-md); border: var(--ds-border-width) solid var(--ds-border-subtle); padding: 8px 16px; font-size: var(--ds-text-mini); font-weight: var(--ds-weight-bold); letter-spacing: .06em; }
.text-placeholder { height: 100%; padding: 28px 12px 12px; background: var(--ds-background-elevated); position: relative; z-index: 1; overflow: hidden; }
.text-placeholder p { margin: 0; color: var(--ds-foreground-primary); font-size: var(--ds-text-body); line-height: 1.5; display: -webkit-box; -webkit-line-clamp: 8; -webkit-box-orient: vertical; overflow: hidden; white-space: pre-wrap; word-break: break-word; text-align: left; -webkit-mask-image: linear-gradient(to bottom, #000 calc(100% - 36px), transparent); mask-image: linear-gradient(to bottom, #000 calc(100% - 36px), transparent); }
.select-check { position: absolute; top: 6px; left: 6px; width: 20px; height: 20px; border-radius: var(--ds-radius-md); background: var(--ds-accent); color: var(--ds-accent-contrast); display: flex; align-items: center; justify-content: center; z-index: 2; }
.badge.is-format { background: rgb(0 0 0 / 52%); color: white; padding: 2px 5px; font-size: var(--ds-text-micro); }
.media-badges { position: absolute; top: 6px; right: 6px; display: flex; gap: 4px; pointer-events: none; z-index: 2; }
.badge { min-height: 20px; padding: 2px 8px; border-radius: var(--ds-radius-md); font-size: var(--ds-text-small); line-height: var(--ds-leading-mini); white-space: nowrap; }
.badge.is-warn { background: var(--ds-danger); color: #fff; }
/* 窄缩略图将状态放在下方，避开右上角的选中勾。 */
@container (max-width: 92px) {
  .badge { padding-inline: 4px; }
}
@container (max-width: 50px) {
  .badge { padding-inline: 2px; }
}
.card-body { padding: 8px 4px 0; }
.card-title { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--ds-text-body); line-height: var(--ds-leading-body); font-weight: var(--ds-weight-semibold); color: var(--ds-foreground-primary); }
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
