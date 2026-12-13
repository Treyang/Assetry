<script setup lang="ts">
import { computed, defineComponent, h, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { GridViewMode, ItemGroupDTO, ItemSummaryDTO } from '../types/ipc'
import { formatTimeShort, isEpubExt, isFontExt, kindDisplayLabel, kindPlaceholderIcon, previewImageUrl } from '../utils/format'
import { findNextInLayout, type SpatialDirection } from '../utils/spatialNav'
import { anchorScrollTop, collectVisible, computeMaxNodes, findTopAnchor, scrollBand, VIRTUAL_BUFFER_PX, type ScrollAnchor } from '../utils/virtualLayout'
import { layoutGallery, titleBlockHeight, type PositionedItem } from '../utils/gridLayout'
import { blurHashToDataUrl, isValidBlurHash } from '../utils/blurhash'
import { useHeldImage } from '../composables/useHeldImage'
import { decodeAudioPeaks } from '../utils/waveform'
import IconSvg from './IconSvg.vue'

/** 卡片媒体：双层暂留防闪 + BlurHash 底图加载完即卸载（单组件自管理 loaded，零父组件重渲染）。 */
const HeldCardImage = defineComponent({
  name: 'HeldCardImage',
  props: {
    cover: { type: Object as () => ItemSummaryDTO, required: true },
    alt: { type: String, default: '' },
    blurUrl: { type: String, default: '' },
  },
  emits: { broken: (_src: string) => true, loaded: () => true },
  setup(props, { emit }) {
    const mediaUrl = computed(() => previewImageUrl(props.cover))
    const fallback = computed(() => props.cover.kind === 'image' ? props.cover.mediaUrl : '')
    const { displayedSrc, failed, handleError } = useHeldImage(mediaUrl, { fallback })
    const loadedSrc = ref('')
    watch(displayedSrc, (next) => {
      if (!next) loadedSrc.value = ''
    })
    watch(failed, (f) => { if (f) emit('broken', mediaUrl.value) })
    const onLoad = (event: Event) => {
      const target = event.currentTarget as HTMLImageElement | null
      const srcAttr = target?.getAttribute('src') || ''
      if (!srcAttr || srcAttr !== displayedSrc.value) return
      if (loadedSrc.value !== srcAttr) {
        loadedSrc.value = srcAttr
        emit('loaded')
      }
    }
    return () => {
      if (failed.value) return null
      const nodes = []
      const currentSrc = displayedSrc.value
      if (props.blurUrl && (!currentSrc || loadedSrc.value !== currentSrc)) {
        nodes.push(h('img', {
          src: props.blurUrl,
          alt: '',
          'aria-hidden': 'true',
          class: 'media-blurhash',
        }))
      }
      nodes.push(h('img', {
        style: props.cover.kind === 'image'
          ? { objectFit: 'cover', objectPosition: 'center' }
          : { objectFit: 'contain', objectPosition: 'center' },
        src: currentSrc || undefined,
        alt: props.alt,
        class: 'media-img',
        decoding: 'async',
        width: props.cover.pixelWidth || undefined,
        height: props.cover.pixelHeight || undefined,
        onLoad,
        onError: handleError,
      }))
      return nodes
    }
  },
})

/** 字体字样卡（020，借 Pond FontCardPreview）：用 FontFace 实载字体文件渲染字样；失败回落系统字体，卸载删字体。 */
const FontSpecimen = defineComponent({
  name: 'FontSpecimen',
  props: { cover: { type: Object as () => ItemSummaryDTO, required: true } },
  setup(props) {
    const family = computed(() => `assetry-card-${(props.cover.uid || props.cover.id).replace(/[^a-zA-Z0-9_-]/g, '')}`)
    const loaded = ref(false)
    let face: FontFace | null = null
    onMounted(async () => {
      if (!props.cover.mediaUrl || typeof FontFace === 'undefined') return
      try {
        face = new FontFace(family.value, `url("${props.cover.mediaUrl}")`)
        await face.load()
        document.fonts.add(face)
        loaded.value = true
      } catch { loaded.value = false }
    })
    onBeforeUnmount(() => { if (face) document.fonts.delete(face) })
    return () => h('div', { class: 'font-placeholder', 'aria-hidden': 'true', style: loaded.value ? { fontFamily: family.value } : undefined }, [
      h('span', 'ABCDEFG'), h('span', 'abcdefg'), h('span', '0123456'),
    ])
  },
})

const props = withDefaults(defineProps<{
  groups: ItemGroupDTO[]; selectedIds: Set<string>; primarySelectedId: string | null
  loading: boolean; connected: boolean; hasActiveFilters: boolean
  isAssetsHome?: boolean; totalLibraryCount?: number; loadingMore?: boolean
  gridView?: GridViewMode; gridDensity?: number; showCardTitles?: boolean
  /** 侧栏/检查器收展动画期间冻结重排（由 App 在 transitionend 后解除并一次性重排）。 */
  layoutFrozen?: boolean
}>(), { gridView: 'masonry', gridDensity: 0.5, showCardTitles: true, layoutFrozen: false })
const emit = defineEmits<{
  'select-item': [itemId: string, ev: MouseEvent | KeyboardEvent]
  'open-item': [itemId: string]
  'context-menu': [payload: { itemId: string; x: number; y: number }]
  'clear-filters': []; 'view-all': []; 'open-create-note': []
  'navigate-item': [itemId: string]; 'near-bottom': []; 'thumb-priority': [ids: string[]]
  'scroll-activity': []
}>()

/** 021 阶段 B：单卡预计算视图模型（经 WeakMap 按 ItemGroupDTO 引用缓存，兼作布局输入项零额外映射）。 */
interface CardVM {
  id: string
  key: string
  aspectRatio: number
  hasMedia: boolean
  group: ItemGroupDTO
  thumbUrl: string
  blurUrl: string
  title: string
  displayTitle: string
  foot: string
  listMeta: string
  timeLabel: string
  baseColor: string
  hoverVideoUrl: string
  isFont: boolean
  isEpub: boolean
  placeholderIcon: ReturnType<typeof kindPlaceholderIcon>
  docChip: string
  kindLabel: string
  needsThumb: boolean
}

type CardLayout = PositionedItem<CardVM>

const cardVmCache = new WeakMap<ItemGroupDTO, CardVM>()

function getCardVM(group: ItemGroupDTO): CardVM {
  const cached = cardVmCache.get(group)
  if (cached) return cached
  const cover = group.cover
  const isFont = isFontExt(cover.ext)
  const isEpub = isEpubExt(cover.ext)
  const isTextPreview = (cover.kind === 'text' || cover.kind === 'code') && Boolean(cover.previewText)
  const rawPreview = previewImageUrl(cover)
  // 019 乙 / 020：text/code 正文节选与字体/EPUB/压缩包改走专用可视化卡面。
  const thumbUrl = isTextPreview || isFont || isEpub || cover.kind === 'archive' ? '' : rawPreview
  let blurUrl = ''
  const hash = cover.blurhash?.trim()
  if (hash && isValidBlurHash(hash)) {
    try { blurUrl = blurHashToDataUrl(hash) } catch { blurUrl = '' }
  }
  const title = group.displayTitle || cover.title || ''
  const displayTitle = title || '未命名条目'
  const kindLabel = kindDisplayLabel(cover.kind, cover.ext)
  const tagsLabel = group.tags.length ? group.tags.slice(0, 2).map((tag) => `#${tag}`).join(' ') : ''
  const aspectRatio = isTextPreview ? 1
    : cover.aspectRatio > 0 ? cover.aspectRatio
    : cover.pixelWidth > 0 && cover.pixelHeight > 0 ? cover.pixelWidth / cover.pixelHeight : 4 / 3
  const needsThumb = !cover.missing && !isTextPreview && cover.kind !== 'note' && !isFont && !isEpub && cover.kind !== 'archive'
    && (!cover.thumbUrl || (cover.kind === 'image' && !hash))
  const vm: CardVM = {
    id: cover.id,
    key: group.key || cover.id,
    aspectRatio,
    hasMedia: Boolean(rawPreview),
    group,
    thumbUrl,
    blurUrl,
    title,
    displayTitle,
    foot: tagsLabel || kindLabel,
    listMeta: `${kindLabel} · ${tagsLabel}`,
    timeLabel: formatTimeShort(cover.updatedAt || cover.createdAt),
    baseColor: cover.dominantColors?.[0] || '',
    hoverVideoUrl: group.hoverVideoUrl || (cover.kind === 'video' ? cover.mediaUrl : ''),
    isFont,
    isEpub,
    placeholderIcon: kindPlaceholderIcon(cover.kind, cover.ext),
    docChip: (cover.ext || kindLabel).toUpperCase(),
    kindLabel,
    needsThumb,
  }
  cardVmCache.set(group, vm)
  return vm
}

const scroller = ref<HTMLElement | null>(null)
const viewportWidth = ref(800)
const viewportHeight = ref(600)
/** 精确滚动偏移（非响应式，供锚点捕获/恢复与触底检查，避免每帧触发 Vue 依赖更新）。 */
let currentScrollTop = 0
/** 量化分档后的滚动偏移（每 150px 变化一次，驱动 visible 重算）。 */
const scrollBandTop = ref(0)
/** 上一帧列数（020 迟滞 / 021 改非响应式在 computed 内直写，打破列数变动二次重算）。 */
let prevColumnCount = 0
const initialReveal = ref(false)
let observer: ResizeObserver | null = null
let frame = 0
let resizeFrame = 0
let pendingResize: { width: number; height: number } | null = null
let revealTimer = 0
let hasRevealed = false

const layoutData = computed(() => {
  const len = props.groups.length
  const input = new Array<CardVM>(len)
  for (let i = 0; i < len; i++) input[i] = getCardVM(props.groups[i])
  const data = layoutGallery(input, {
    mode: props.gridView,
    viewportWidth: viewportWidth.value,
    density: props.gridDensity,
    showCardTitles: props.showCardTitles,
    prevColumnCount,
  })
  prevColumnCount = data.columnCount
  return data
})
const layouts = computed<CardLayout[]>(() => layoutData.value.items)
const canvasHeight = computed(() => layoutData.value.canvasHeight)
const cardTitleHeight = computed(() => titleBlockHeight({ mode: props.gridView, showCardTitles: props.showCardTitles }))
const maxNodes = computed(() => computeMaxNodes({
  viewportH: viewportHeight.value,
  minCardH: layoutData.value.minCardHeight,
  columns: layoutData.value.columnCount,
  buffer: VIRTUAL_BUFFER_PX,
}))
const visible = computed(() => {
  const from = scrollBandTop.value - VIRTUAL_BUFFER_PX
  const to = scrollBandTop.value + viewportHeight.value + VIRTUAL_BUFFER_PX
  return collectVisible(layoutData.value.columns, from, to, maxNodes.value)
})
/** 021 阶段 B：独立 computed 计算当前可获焦卡片 id，消除模板内每卡线性查找的 O(V²) 开销。 */
const focusableId = computed(() => {
  const list = visible.value
  if (!list.length) return ''
  const primary = props.primarySelectedId
  if (primary) {
    for (let i = 0; i < list.length; i++) {
      if (list[i].id === primary) return primary
    }
  }
  return list[0].id
})

function mediaHeight(item: CardLayout): number {
  if (props.gridView === 'list') return item.height
  return item.height - cardTitleHeight.value
}
function mediaStyle(item: CardLayout) {
  return { height: `${mediaHeight(item)}px`, backgroundColor: item.item.baseColor || undefined }
}

/** 019 / 021：按档位 + 首尾 id 轻签名防抖上报，仅发送尚未就绪或缺失缩略图的可见卡。 */
let thumbPrioTimer = 0
let thumbPrioWindowSig = ''
let thumbPrioLastPayload = ''
watch(() => {
  const list = visible.value
  return list.length ? `${scrollBandTop.value}:${list.length}:${list[0].id}:${list[list.length - 1].id}` : ''
}, (sig) => {
  if (!sig || sig === thumbPrioWindowSig) return
  thumbPrioWindowSig = sig
  window.clearTimeout(thumbPrioTimer)
  thumbPrioTimer = window.setTimeout(() => {
    const list = visible.value
    const pending: string[] = []
    for (let i = 0; i < list.length; i++) {
      if (list[i].item.needsThumb) pending.push(list[i].id)
    }
    if (!pending.length) return
    const payload = pending.join(',')
    if (payload === thumbPrioLastPayload) return
    thumbPrioLastPayload = payload
    emit('thumb-priority', pending)
  }, 250)
})

function syncScrollPosition(top: number) {
  currentScrollTop = top
  const band = scrollBand(top)
  if (band !== scrollBandTop.value) scrollBandTop.value = band
}
function emitNearBottomIfNeeded() {
  const el = scroller.value
  if (!el) return
  const viewportH = el.clientHeight || viewportHeight.value
  if (viewportH <= 0) return
  if (Math.max(0, el.scrollHeight - el.scrollTop - viewportH) <= 2 * viewportH) emit('near-bottom')
}
function scheduleVisible() {
  if (frame) return
  frame = requestAnimationFrame(() => {
    frame = 0
    syncScrollPosition(scroller.value?.scrollTop ?? 0)
    emitNearBottomIfNeeded()
  })
}
function onScroll() {
  emit('scroll-activity')
  scheduleVisible()
}
function resetScroll() {
  if (scroller.value) scroller.value.scrollTop = 0
  syncScrollPosition(0)
}
function getTopAnchor(): ScrollAnchor | null {
  const top = scroller.value?.scrollTop ?? currentScrollTop
  return findTopAnchor(layouts.value, top)
}
function restoreAnchor(anchor: ScrollAnchor): boolean {
  const top = anchorScrollTop(layouts.value, anchor)
  if (top === null || !scroller.value) return false
  if (Math.abs(scroller.value.scrollTop - top) >= 1) {
    scroller.value.scrollTop = top
  }
  syncScrollPosition(scroller.value.scrollTop)
  return true
}

/** 冻结期间的尺寸变化缓存：动画结束一次性应用，并在新布局下还原锚点。 */
let frozenResize: { width: number; height: number } | null = null
function applySize(width: number, height: number) {
  const anchor = findTopAnchor(layouts.value, scroller.value?.scrollTop ?? currentScrollTop)
  viewportWidth.value = width
  viewportHeight.value = height
  void nextTick(() => {
    if (anchor) {
      const top = anchorScrollTop(layouts.value, anchor)
      if (top !== null && scroller.value) {
        if (Math.abs(scroller.value.scrollTop - top) >= 1) scroller.value.scrollTop = top
        syncScrollPosition(scroller.value.scrollTop)
      }
    }
    emitNearBottomIfNeeded()
  })
}
watch(() => props.layoutFrozen, (frozen) => {
  if (frozen) return
  // 解冻：一次性布局并恢复锚点（不再逐帧抖动重排）。
  const el = scroller.value
  const target = frozenResize ?? (el ? { width: el.clientWidth, height: el.clientHeight } : null)
  frozenResize = null
  if (target) applySize(target.width, target.height)
})
onMounted(() => {
  observer = new ResizeObserver(([entry]) => {
    const { width, height } = entry.contentRect
    if (props.layoutFrozen) {
      frozenResize = { width, height }
      pendingResize = null
      if (resizeFrame) { cancelAnimationFrame(resizeFrame); resizeFrame = 0 }
      return
    }
    pendingResize = { width, height }
    if (resizeFrame) return
    resizeFrame = requestAnimationFrame(() => {
      resizeFrame = 0
      const next = pendingResize
      pendingResize = null
      if (!next) return
      if (props.layoutFrozen) { frozenResize = next; return }
      if (next.width !== viewportWidth.value) viewportWidth.value = next.width
      if (next.height !== viewportHeight.value) viewportHeight.value = next.height
      scheduleVisible()
    })
  })
  if (scroller.value) observer.observe(scroller.value)
  void nextTick(() => emitNearBottomIfNeeded())
})
watch(() => props.groups.length, (count) => {
  if (count > 0 && !hasRevealed) {
    hasRevealed = true
    initialReveal.value = true
    window.clearTimeout(revealTimer)
    revealTimer = window.setTimeout(() => { initialReveal.value = false }, 700)
  }
}, { immediate: true })
onBeforeUnmount(() => {
  observer?.disconnect()
  if (frame) cancelAnimationFrame(frame)
  if (resizeFrame) cancelAnimationFrame(resizeFrame)
  window.clearTimeout(revealTimer)
  window.clearTimeout(hoverIntentTimer)
  window.clearTimeout(thumbPrioTimer)
})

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
  syncScrollPosition(el.scrollTop)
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
/** 019 C：已确认加载失败（含原图回退也失败）的 media URL 集合，命中即切文档占位（Pond onBroken 模式） */
const brokenSrcs = ref<Record<string, true>>({})
function markBrokenSrc(src: string) {
  if (!src || brokenSrcs.value[src]) return
  brokenSrcs.value = { ...brokenSrcs.value, [src]: true }
}
/** 019 悬停播：hoverVideoId 记录当前悬停卡，失败地址只禁本次悬停不换卡面（hoverOnly 语义）。 */
const hoverVideoId = ref('')
const hoverFailedSrc = ref('')
/** 020：网页悬停实时预览与音频波形状态（与视频悬停同一手势，互斥由条目类型天然保证）。 */
const hoverWebId = ref('')
const hoverAudioId = ref('')
const audioPeaks = ref<Record<string, number[]>>({})

/** 汇总单卡悬停渲染签名，供 v-memo 精准感知视频/HTML/音频波形变化。 */
function cardHoverState(item: CardLayout): string {
  const id = item.id
  if (hoverVideoId.value === id) {
    const url = item.item.hoverVideoUrl
    return url && hoverFailedSrc.value !== url ? 'v:1' : 'v:0'
  }
  if (hoverWebId.value === id) return 'w:1'
  if (hoverAudioId.value === id) {
    const peaks = audioPeaks.value[id]
    return peaks ? `a:${peaks.length}` : 'a:0'
  }
  return ''
}
function canHoverPlay(): boolean {
  if (window.matchMedia('(hover: none)').matches) return false
  if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) return false
  if (document.documentElement.dataset.motionPaused === 'true') return false
  return true
}
/** 悬停意图延时（140ms）：快速划过卡片不误触发视频/HTML 预览或音频解码，停留才启动。 */
const HOVER_INTENT_DELAY_MS = 140
let hoverIntentTimer = 0
function onCardMediaEnter(item: CardLayout) {
  if (!canHoverPlay()) return
  window.clearTimeout(hoverIntentTimer)
  hoverIntentTimer = window.setTimeout(() => {
    const url = item.item.hoverVideoUrl
    if (url && url !== hoverFailedSrc.value) hoverVideoId.value = item.id
    // 020 网页悬停：沙箱 iframe 实时渲染 HTML 动画（列表视图不启用，尺寸太小无意义）。
    if (props.gridView !== 'list' && item.item.group.cover.hoverHtmlUrl) hoverWebId.value = item.id
    // 020 音频悬停：解码真实音频波形（失败保持占位图标，不伪造波形）。
    if (item.item.group.cover.kind === 'audio' && item.item.group.cover.mediaUrl) {
      hoverAudioId.value = item.id
      void decodeAudioPeaks(item.item.group.cover.mediaUrl, 40).then((peaks) => {
        if (peaks.length) audioPeaks.value = { ...audioPeaks.value, [item.id]: peaks }
      })
    }
  }, HOVER_INTENT_DELAY_MS)
}
function onCardMediaLeave(item: CardLayout) {
  window.clearTimeout(hoverIntentTimer)
  hoverIntentTimer = 0
  if (hoverVideoId.value === item.id) hoverVideoId.value = ''
  if (hoverWebId.value === item.id) hoverWebId.value = ''
  if (hoverAudioId.value === item.id) hoverAudioId.value = ''
}
/** 网页悬停框：与卡面媒体区同尺寸全幅呈现（020）。曾试 960px 虚拟宽缩放，
 * 但超大离屏 iframe 会被 WebKit 暂停 CSS 动画；同尺寸 iframe 动画可见，桌面排版的页面会裁切。 */
function webFrameStyle(item: CardLayout) {
  return { width: `${Math.max(1, Math.round(item.width))}px`, height: `${Math.max(1, Math.round(mediaHeight(item)))}px` }
}
function playHoverVideo(event: Event) {
  const v = event.currentTarget as HTMLVideoElement
  void v.play().catch(() => {})
}
function onHoverVideoError(item: CardLayout) {
  hoverFailedSrc.value = item.item.hoverVideoUrl
}

defineExpose({ getContainerEl: () => scroller.value, focusItem, getVisibleCount: () => visible.value.length, getTopAnchor, restoreAnchor, resetScroll })
</script>

<template>
  <div ref="scroller" class="gallery-scroller scroller" :data-view="gridView" role="grid" aria-label="资产画廊" :aria-rowcount="groups.length" @scroll.passive="onScroll">
    <div v-if="loading && groups.length === 0" class="state-box" role="status">正在读取资产…</div>
    <div v-else-if="groups.length === 0" class="state-box">
      <div class="state-orbit"><IconSvg :name="connected ? isAssetsHome ? 'spark' : 'all' : 'alert'" :size="24" /></div>
      <h2 class="state-title">{{ !connected ? '请在桌面窗口中打开' : hasActiveFilters ? '未找到匹配条目' : isAssetsHome && (totalLibraryCount ?? 0) > 0 ? '还没有精选资产' : '当前视图暂无条目' }}</h2>
      <button v-if="hasActiveFilters" type="button" class="btn btn-subtle" @click="emit('clear-filters')">清空筛选</button>
      <div v-else-if="connected" class="state-actions">
        <button v-if="isAssetsHome && (totalLibraryCount ?? 0) > 0" type="button" class="btn btn-primary" @click="emit('view-all')">查看全部内容</button>
        <button type="button" class="btn btn-subtle" @click="emit('open-create-note')"><IconSvg name="plus" />记一条灵感</button>
      </div>
    </div>
    <div v-else class="gallery-canvas" :class="{ 'ds-stagger': initialReveal }" :style="{ height: `${canvasHeight}px` }">
      <article v-for="item in visible" :key="item.item.key"
        v-memo="[item.item.group, item.x, item.y, item.width, item.height, selectedIds.has(item.id), focusableId === item.id, cardHoverState(item), Boolean(item.item.thumbUrl && brokenSrcs[item.item.thumbUrl]), gridView, showCardTitles]"
        class="asset-card"
        :class="{ 'is-selected': selectedIds.has(item.id), 'is-missing': item.item.group.cover.missing, 'is-list': gridView === 'list' }"
        :style="{ transform: `translate(${item.x}px, ${item.y}px)`, width: `${item.width}px`, height: `${item.height}px` }"
        :data-item-id="item.id" :tabindex="focusableId === item.id ? 0 : -1" role="gridcell"
        :aria-selected="selectedIds.has(item.id)" :aria-label="item.item.title"
        @click="emit('select-item', item.id, $event)" @dblclick="emit('open-item', item.id)"
        @keydown="handleKeydown($event, item)" @contextmenu="contextMenu(item.item.group, $event)">
        <div class="card-media" :style="mediaStyle(item)" @pointerenter="onCardMediaEnter(item)" @pointerleave="onCardMediaLeave(item)">
          <HeldCardImage v-if="item.item.thumbUrl && !brokenSrcs[item.item.thumbUrl]" :cover="item.item.group.cover" :alt="item.item.title" :blur-url="item.item.blurUrl" @broken="markBrokenSrc" />
          <div v-else-if="item.item.group.cover.previewText" class="text-placeholder"><p>{{ item.item.group.cover.previewText }}</p></div>
          <FontSpecimen v-else-if="item.item.isFont" :cover="item.item.group.cover" />
          <div v-else-if="item.item.isEpub" class="epub-cover"><IconSvg name="book" :size="30" class="doc-icon" /><span class="epub-title">{{ item.item.title }}</span><span class="doc-chip">EPUB</span></div>
          <div v-else class="doc-placeholder"><IconSvg :name="item.item.placeholderIcon" :size="34" class="doc-icon" /><span class="doc-chip">{{ item.item.docChip }}</span><span class="doc-kind">{{ item.item.kindLabel }}</span></div>
          <video v-if="hoverVideoId === item.id && item.item.hoverVideoUrl && hoverFailedSrc !== item.item.hoverVideoUrl" class="media-video" :src="item.item.hoverVideoUrl" muted loop playsinline preload="auto" :aria-label="item.item.title" @loadedmetadata="playHoverVideo" @error="onHoverVideoError(item)" />
          <iframe v-if="gridView !== 'list' && hoverWebId === item.id && item.item.group.cover.hoverHtmlUrl" class="media-html" :style="webFrameStyle(item)" :src="item.item.group.cover.hoverHtmlUrl" sandbox="allow-scripts" loading="lazy" referrerpolicy="no-referrer" tabindex="-1" aria-hidden="true" />
          <div v-if="hoverAudioId === item.id && audioPeaks[item.id]" class="media-waveform" aria-hidden="true"><span v-for="(peak, peakIndex) in audioPeaks[item.id]" :key="peakIndex" :style="{ height: `${Math.max(8, Math.round(peak * 100))}%` }" /></div>
          <span v-if="selectedIds.has(item.id)" class="select-check"><IconSvg name="check" /></span>
          <div class="media-badges"><span v-if="item.item.group.cover.missing" class="badge is-warn">缺失</span><span v-else-if="item.item.group.cover.assetTier === 'asset'" class="badge is-asset">精选</span></div>
          <button type="button" class="card-menu-btn" :aria-label="`更多操作：${item.item.title}`" @click.stop="menuButton(item.item.group, $event)"><IconSvg name="more" /></button>
        </div>
        <div v-if="gridView !== 'list' && showCardTitles" class="card-body"><span class="card-title" :title="item.item.title">{{ item.item.displayTitle }}</span><div class="card-foot"><span>{{ item.item.foot }}</span><time>{{ item.item.timeLabel }}</time></div></div>
        <div v-if="gridView === 'list'" class="list-body"><span class="card-title">{{ item.item.displayTitle }}</span><span class="list-meta">{{ item.item.listMeta }}</span><time>{{ item.item.timeLabel }}</time></div>
      </article>
    </div>
    <div v-if="loadingMore && groups.length" class="load-more-hint" role="status">正在加载更多…</div>
  </div>
</template>

<style scoped>
.gallery-scroller { flex: 1; min-height: 0; overflow-y: auto; padding-top: 16px; background: var(--ds-background-primary); position: relative; }
.gallery-canvas { position: relative; min-width: 0; contain: layout; }
.asset-card { position: absolute; inset: 0 auto auto 0; cursor: default; user-select: none; outline-offset: 4px; contain: layout style; }
.card-media { position: relative; overflow: hidden; contain: layout style paint; border-radius: var(--ds-radius-xl); background: var(--ds-background-elevated); border: var(--ds-border-width) solid var(--ds-border-subtle); transition: border-color var(--ds-duration-fast) var(--ds-easing-standard); }
.card-media :deep(.media-img) { display: block; width: 100%; height: 100%; object-fit: cover; border-radius: inherit; position: relative; z-index: 1; }
.card-media :deep(.media-blurhash) { position: absolute; inset: 0; width: 100%; height: 100%; object-fit: cover; z-index: 0; }
.media-video { position: absolute; inset: 0; width: 100%; height: 100%; object-fit: cover; z-index: 1; background: #000; }
.media-html { position: absolute; inset: 0; border: 0; pointer-events: none; z-index: 1; background: transparent; }
.media-waveform { position: absolute; inset: 0; z-index: 1; display: flex; align-items: center; gap: 4px; padding: 16px; background: var(--ds-media-background); opacity: .92; }
.media-waveform span { flex: 1; min-height: 8%; border-radius: var(--ds-radius-full); background: var(--ds-accent); }
.font-placeholder { height: 100%; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 4px; position: relative; z-index: 1; background: var(--ds-background-secondary); color: var(--ds-foreground-primary); font-size: 22px; line-height: 1.3; letter-spacing: .02em; }
.epub-cover { height: 100%; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 8px; padding: 16px; position: relative; z-index: 1; background: var(--ds-background-secondary); text-align: center; }
.epub-title { font-family: Georgia, 'Songti SC', 'STSong', serif; font-size: 16px; line-height: 1.45; color: var(--ds-foreground-primary); display: -webkit-box; -webkit-line-clamp: 3; -webkit-box-orient: vertical; overflow: hidden; }
.asset-card.is-selected .card-media { border-color: var(--ds-accent); box-shadow: inset 0 0 0 1px var(--ds-accent); }
.doc-placeholder { height: 100%; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 8px; position: relative; z-index: 1; background: var(--ds-background-secondary); }
.doc-icon { color: var(--ds-foreground-tertiary); }
.doc-kind { color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); }
.doc-chip { background: var(--ds-background-primary); color: var(--ds-foreground-secondary); border-radius: var(--ds-radius-md); border: var(--ds-border-width) solid var(--ds-border-subtle); padding: 8px 16px; font-size: var(--ds-text-mini); font-weight: var(--ds-weight-bold); letter-spacing: .06em; }
.text-placeholder { height: 100%; padding: 36px 52px 40px var(--ds-space-lg); background: var(--ds-background-elevated); position: relative; z-index: 1; overflow: hidden; }
.text-placeholder p { margin: 0; color: var(--ds-foreground-primary); font-size: var(--ds-text-body); line-height: 1.5; display: -webkit-box; -webkit-line-clamp: 8; -webkit-box-orient: vertical; overflow: hidden; white-space: pre-wrap; word-break: break-word; text-align: left; -webkit-mask-image: linear-gradient(to bottom, #000 calc(100% - 36px), transparent); mask-image: linear-gradient(to bottom, #000 calc(100% - 36px), transparent); }
.select-check { position: absolute; top: 8px; right: 8px; width: 24px; height: 24px; border-radius: var(--ds-radius-full); background: var(--ds-accent); color: var(--ds-accent-contrast); display: grid; place-items: center; z-index: 2; }
.media-badges { position: absolute; top: 8px; left: 8px; display: flex; gap: 4px; pointer-events: none; z-index: 2; }
.badge { min-height: 24px; padding: 4px 8px; border-radius: var(--ds-radius-md); background: var(--ds-media-background); color: var(--ds-media-foreground-primary); font-size: var(--ds-text-micro); }
.badge.is-asset { background: var(--ds-accent); color: var(--ds-accent-contrast); }
.badge.is-warn { background: var(--ds-danger); color: #fff; }
.card-menu-btn { position: absolute; right: 8px; bottom: 8px; width: var(--ds-size-sm); height: var(--ds-size-sm); border-radius: var(--ds-radius-md); background: var(--ds-background-elevated); border: var(--ds-border-width) solid var(--ds-border-subtle); display: grid; place-items: center; color: var(--ds-foreground-primary); opacity: 0; transition: opacity var(--ds-duration-fast) var(--ds-easing-standard), background-color var(--ds-duration-fast) var(--ds-easing-standard), transform var(--ds-duration-release) var(--ds-easing-spring-ui); z-index: 2; }
.card-menu-btn:hover { background: var(--ds-surface-primary); }
.asset-card:hover .card-menu-btn, .asset-card:focus-within .card-menu-btn { opacity: 1; }
@media (hover: none) { .card-menu-btn { opacity: 1; } }
.card-body { padding: 8px 8px 0; }
.card-title { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--ds-text-body); font-weight: var(--ds-weight-semibold); color: var(--ds-foreground-primary); }
.card-foot { display: flex; justify-content: space-between; gap: 8px; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); margin-top: 4px; min-width: 0; }
.card-foot > * { overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.card-foot time { font-variant-numeric: tabular-nums; flex-shrink: 0; }
.asset-card.is-list { display: flex; align-items: center; gap: 16px; padding: 8px; border-radius: var(--ds-radius-xl); border: var(--ds-border-width) solid transparent; transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), border-color var(--ds-duration-fast) var(--ds-easing-standard); }
.asset-card.is-list:hover { background: var(--ds-surface-primary); }
.asset-card.is-list .card-media { flex: 0 0 56px; width: 56px; border-radius: var(--ds-radius-md); }
.asset-card.is-list.is-selected { background: var(--ds-surface-primary); border-color: var(--ds-border-subtle); }
.list-body { flex: 1; min-width: 0; display: flex; align-items: center; gap: 12px; }
.list-body .card-title { flex: 1; min-width: 0; }
.list-meta { color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; max-width: 40%; }
.list-body time { color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); font-variant-numeric: tabular-nums; }
.state-box { min-height: 100%; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 16px; text-align: center; padding: 48px; color: var(--ds-foreground-secondary); }
.state-orbit { width: 56px; height: 56px; border-radius: var(--ds-radius-full); border: var(--ds-border-width) solid var(--ds-border-strong); background: var(--ds-background-elevated); color: var(--ds-accent); display: grid; place-items: center; }
.state-title { margin: 0; font-size: var(--ds-text-title); line-height: var(--ds-leading-title); letter-spacing: -0.02em; font-weight: var(--ds-weight-semibold); color: var(--ds-foreground-primary); text-wrap: balance; }
.state-actions { display: flex; gap: 8px; }
.load-more-hint { padding: 16px; text-align: center; color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); }
@media (prefers-reduced-motion: no-preference) {
  html:not([data-motion-paused='true']) .asset-card:hover .card-media { border-color: var(--ds-border-strong); }
  html:not([data-motion-paused='true']) .select-check { animation: check-in 120ms var(--ds-easing-snap); }
  @keyframes check-in { from { opacity: 0; transform: scale(.92); } }
}
</style>
