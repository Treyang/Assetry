<script setup lang="ts">
import { computed, defineComponent, h, inject, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { CopyRefKind, ItemDetailDTO, ItemSummaryDTO, MountDTO, OpenAction, TagCatalog, TagCountDTO, TextFileDTO } from '../types/ipc'
import { assetryClient, isDesktopConnected } from '../api/client'
import { copyToClipboard, extractDomain, formatBytes, formatDateTime, isEpubExt, isFontExt, isScreenshotItem, kindDisplayLabel, kindPlaceholderIcon, parseTagInput, previewImageUrl, writableAssetMounts } from '../utils/format'
import { rankTagsForItem } from '../utils/tagRank'
import { formatOCRParagraphs } from '../utils/ocrFormat'
import MediaPlayer from './MediaPlayer.vue'
import DocumentPreview from './DocumentPreview.vue'
import TextPreview from './TextPreview.vue'
import PhotoPreview from './PhotoPreview.vue'
import { isNativeDocPreview, nativePhoto, previewFamily } from '../utils/preview'
import { defineAsyncComponent } from 'vue'
const ModelPreview = defineAsyncComponent(() => import('./ModelPreview.vue'))
import { inspectorSectionHeight, type InspectorSectionOption } from '../utils/pluginSlot'
import { blurHashToDataUrl, isValidBlurHash } from '../utils/blurhash'
import { useSnapshot } from '../composables/useSnapshot'
import { useItemDragOut } from '../composables/useItemDragOut'
import IconSvg from './IconSvg.vue'
import AssetVersionStrip from './AssetVersionStrip.vue'
import PluginSlotHost from './PluginSlotHost.vue'
import CopyMorphButton from './CopyMorphButton.vue'
import SimilarItemsSection from './SimilarItemsSection.vue'
const props = defineProps<{
  relatedTag?: string
  item: ItemDetailDTO; tags: string[]; allTags?: TagCountDTO[]; tagCatalog?: TagCatalog; isReadOnly: boolean; loading: boolean; mounts: MountDTO[]; libraryReadOnly: boolean
  displayed?: boolean; refreshKey?: number; workRevision?: number
  pluginSections?: InspectorSectionOption[]; suppressed?: boolean; pluginResizeHeights?: Record<string, number>
}>()
const emit = defineEmits<{
  work: [id: string]
  'reject-tag': [id: string]
  move: [target: string]; edit: [file: TextFileDTO]; close: []; 'update-meta': [payload: { itemId: string; title?: string; note?: string }]
  'toggle-tier': [payload: { itemId: string; tier: 'asset' | 'source' }]
  'add-tag': [payload: { itemId: string; tag: string }]; 'remove-tag': [payload: { itemId: string; tag: string }]
  'open-item': [payload: { itemId: string; action: OpenAction }]; 'copy-ref': [payload: { itemId: string; kind: CopyRefKind }]
  'delete-item': [itemId: string]; 'jump-to-item': [uid: string]; 'item-updated': [item: ItemDetailDTO]
  toast: [message: string]; 'save-to-asset': [payload: { itemId: string; targetMountUid: string }]
  'plugin-section-open': [open: boolean]
}>()
const titleDraft = ref(''), noteDraft = ref(''), newTag = ref(''), addingTag = ref(false), titleEditing = ref(false), busy = ref(false)
const showOcr = ref(false), showSummary = ref(true), activeMemberId = ref(''), saveTarget = ref(''), openSectionKey = ref('')
const tagsExpanded = ref(false), hasOverflowTags = ref(false), collapsedTagsHeight = ref(0), tagListRef = ref<HTMLElement | null>(null)
const noteHover = ref(false), noteFocused = ref(false), noteInputRef = ref<HTMLTextAreaElement | null>(null)
let noteLeaveTimer = 0
let tagResizeObserver: ResizeObserver | null = null
const copyMenuOpen = ref(false), copyMenuRef = ref<HTMLElement | null>(null), copyMenuStyle = ref<Record<string, string>>({})
const actionsRef = ref<HTMLElement | null>(null), bodyRef = ref<HTMLElement | null>(null)
const copyBtnRef = ref<InstanceType<typeof CopyMorphButton> | null>(null)
const titleInputRef = ref<HTMLInputElement | null>(null), tagInputRef = ref<HTMLInputElement | null>(null)
const rankedTags = computed(() => rankTagsForItem(props.item, props.allTags, props.tagCatalog))
const formattedOcrText = computed(() => formatOCRParagraphs(props.item.ocrText))
const hasNote = computed(() => noteDraft.value.trim().length > 0)
const noteExpanded = computed(() => noteHover.value || noteFocused.value)
const notePreviewText = computed(() => noteDraft.value.replace(/\s+/g, ' ').trim())
watch(() => Boolean(openSectionKey.value), (open) => emit('plugin-section-open', open), { immediate: true })
watch(() => props.item, (item, prev) => { titleDraft.value = item.title; noteDraft.value = item.note; if (!prev || prev.id !== item.id) { activeMemberId.value = item.id; titleEditing.value = false; addingTag.value = false; newTag.value = ''; showOcr.value = false; showSummary.value = true; copyMenuOpen.value = false; tagsExpanded.value = false; noteHover.value = false; noteFocused.value = false } }, { immediate: true })
function measureTagOverflow() {
  const el = tagListRef.value
  if (!el) { hasOverflowTags.value = false; collapsedTagsHeight.value = 0; return }
  const chips = [...el.querySelectorAll<HTMLElement>('.tag-chip')]
  if (chips.length <= 2) { hasOverflowTags.value = false; collapsedTagsHeight.value = 0; return }
  const firstTop = chips[0].offsetTop
  const rowTops: number[] = []
  let row2Bottom = 0
  for (const chip of chips) {
    const top = chip.offsetTop - firstTop
    if (!rowTops.length || Math.abs(top - rowTops[rowTops.length - 1]) > 4) rowTops.push(top)
    if (rowTops.length <= 2) row2Bottom = Math.max(row2Bottom, top + chip.offsetHeight)
  }
  hasOverflowTags.value = rowTops.length > 2
  collapsedTagsHeight.value = rowTops.length > 2 ? Math.ceil(row2Bottom) : 0
}
watch(tagListRef, (el) => {
  tagResizeObserver?.disconnect(); tagResizeObserver = null
  if (el && typeof ResizeObserver !== 'undefined') {
    tagResizeObserver = new ResizeObserver(() => measureTagOverflow())
    tagResizeObserver.observe(el)
  }
  void nextTick(measureTagOverflow)
})
watch([rankedTags, () => props.item.id, () => props.isReadOnly], () => { void nextTick(measureTagOverflow) }, { immediate: true })
function onNoteMouseEnter() { window.clearTimeout(noteLeaveTimer); noteHover.value = true }
function onNoteMouseLeave() { window.clearTimeout(noteLeaveTimer); noteLeaveTimer = window.setTimeout(() => { noteHover.value = false }, 90) }
async function focusNoteInput() {
  noteFocused.value = true
  await nextTick()
  noteInputRef.value?.focus()
}
function onNoteBlur() {
  noteFocused.value = false
  commitNote()
}
function finishNoteEdit() {
  commitNote()
  noteInputRef.value?.blur()
  noteFocused.value = false
  noteHover.value = false
}
function positionCopyMenu() {
  const btn = (copyBtnRef.value?.$el as HTMLElement | undefined) ?? actionsRef.value?.querySelector<HTMLElement>('.head-menu-wrap button')
  if (!btn || typeof window === 'undefined') return
  const r = btn.getBoundingClientRect()
  const menuEl = copyMenuRef.value
  const mw = menuEl?.offsetWidth || 104, mh = menuEl?.offsetHeight || 72, pad = 8, gap = 6
  // 默认向右弹出（左沿对齐触发按钮）；仅当越过视口右/底边时才向内钳位。
  const left = Math.round(Math.max(pad, Math.min(Math.max(pad, window.innerWidth - mw - pad), r.left)))
  const top = r.bottom + gap + mh <= window.innerHeight - pad ? Math.round(r.bottom + gap) : Math.round(Math.max(pad, r.top - gap - mh))
  copyMenuStyle.value = { left: `${left}px`, top: `${top}px` }
}
async function toggleCopyMenu() {
  if (copyMenuOpen.value) { copyMenuOpen.value = false; return }
  positionCopyMenu()
  copyMenuOpen.value = true
  await nextTick()
  positionCopyMenu()
}
async function selectCopyAction(kind: CopyRefKind) { copyMenuOpen.value = false; if (await copyRefValue(kind)) copyBtnRef.value?.showCopied() }
function onDocumentPointerDown(e: PointerEvent) {
  if (!copyMenuOpen.value) return
  const t = e.target as Node | null
  if (t && (actionsRef.value?.contains(t) || copyMenuRef.value?.contains(t))) return
  copyMenuOpen.value = false
}
function onDocumentKeyDown(e: KeyboardEvent) { if (copyMenuOpen.value && e.key === 'Escape') copyMenuOpen.value = false }
function onViewportChange() { if (copyMenuOpen.value) copyMenuOpen.value = false }
onMounted(() => { document.addEventListener('pointerdown', onDocumentPointerDown); document.addEventListener('keydown', onDocumentKeyDown); window.addEventListener('resize', onViewportChange); bodyRef.value?.addEventListener('scroll', onViewportChange, { passive: true }) })
onBeforeUnmount(() => { window.clearTimeout(noteLeaveTimer); tagResizeObserver?.disconnect(); document.removeEventListener('pointerdown', onDocumentPointerDown); document.removeEventListener('keydown', onDocumentKeyDown); window.removeEventListener('resize', onViewportChange); bodyRef.value?.removeEventListener('scroll', onViewportChange) })
const screenshot = computed(() => isScreenshotItem(props.item, props.mounts))
const writableMounts = computed(() => writableAssetMounts(props.mounts))
// 按需展示：当前条目不支持的功能入口直接不渲染，不摆放灰置不可点的按钮
const canRevealInFinder = computed(() => Boolean(props.item.localFilePath) && !props.item.missing)
const canCopyPath = computed(() => Boolean(props.item.localFilePath || props.item.sourceUrl))
const canSaveToAsset = computed(() => props.item.space === 'collection' && !props.libraryReadOnly && writableMounts.value.length > 0)
const activeMember = computed<ItemSummaryDTO>(() => props.item.members.find((m) => m.id === activeMemberId.value) ?? props.item)
const activeMemberIndex = computed(() => Math.max(0, props.item.members.findIndex((m) => m.id === activeMember.value.id)))
const previewTextExcerpt = computed(() => {
  const m = activeMember.value, text = m.previewText || (m.id === props.item.id ? (props.item.postText || props.item.note) : '')
  return (m.kind === 'text' || m.kind === 'code' || m.kind === 'note') && text ? text.trim() : ''
})
const previewUrl = computed(() => previewTextExcerpt.value || isFontExt(activeMember.value.ext) || isEpubExt(activeMember.value.ext) ? '' : previewImageUrl(activeMember.value))
const zoom = ref(1), dx = ref(0), dy = ref(0), swatch = ref('')
const family = computed(() => previewFamily(activeMember.value.ext))
const isDocNative = computed(() => isNativeDocPreview(activeMember.value.ext))
const docPreviewFailed = ref(false)
const docPreviewSrc = computed(() => {
  if (!isDocNative.value || activeMember.value.missing) return ''
  if (!docPreviewFailed.value && activeMember.value.mediaUrl) return `${activeMember.value.mediaUrl}&preview=doc`
  return activeMember.value.thumbUrl || ''
})
watch(() => activeMember.value.id, () => { docPreviewFailed.value = false })
const modelStage = inject<{inspector:string; enlarged:string} | null>('modelStage',null)
const modelURL = computed(() => family.value === 'model' && !activeMember.value.missing ? activeMember.value.mediaUrl : '')
const inQuickView = computed(() => !!modelURL.value && modelURL.value === modelStage?.enlarged)
watch(modelURL, url => { if (modelStage) modelStage.inspector = url },{immediate:true})
onBeforeUnmount(() => { if (modelStage) modelStage.inspector = '' })
const aspect = computed(() => activeMember.value.aspectRatio || (activeMember.value.pixelHeight ? activeMember.value.pixelWidth/activeMember.value.pixelHeight : 4/3))
watch(activeMember, () => { zoom.value=1; dx.value=dy.value=0; swatch.value='' })
// 视图区统一接收双击。图片和幻灯片保留各自的键盘及双击入口。
function quickLookPreview(event: MouseEvent) {
  const hit = event.target
  if (!(hit instanceof Element)) return
  if (props.displayed) {
    if (hit.closest('.displayed-preview')) quickLookDisplay()
    return
  }
  if (activeMember.value.missing) return
  if (hit.closest('.preview-box,.slide-open,.photo .surface,.member-strip,.member-switcher,.tools,.modes,a,input,select,button:not(.timeline)')) return
  event.preventDefault()
  event.stopPropagation()
  hit.closest('.player,.photo')?.querySelector<HTMLMediaElement>('audio,video')?.pause()
  emit('open-item', {itemId:activeMember.value.id, action:'quicklook'})
}
function magnify(event: WheelEvent) {
  if (activeMember.value.kind !== 'image') return
  event.preventDefault()
  zoom.value = Math.max(1,Math.min(8,zoom.value*Math.exp(-event.deltaY*.01)))
  if (zoom.value===1) dx.value=dy.value=0
}
function pan(event: PointerEvent) {
  if (zoom.value===1 || !(event.buttons & 1)) return
  const el = event.currentTarget as HTMLElement
  const limit = (n:number, size:number) => Math.sign(n)*Math.min(Math.abs(n),size*(zoom.value-1)/2)
  dx.value=limit(dx.value+event.movementX,el.clientWidth)
  dy.value=limit(dy.value+event.movementY,el.clientHeight)
}
const palette = computed(() => [...new Set((activeMember.value.dominantColors?.length ? activeMember.value.dominantColors : props.item.dominantColors ?? []).filter((c) => /^#[0-9a-f]{6}$/i.test(c)))].slice(0, 5))
const selectMember = (offset: number) => { if (props.item.members.length >= 2) activeMemberId.value = props.item.members[(activeMemberIndex.value + offset + props.item.members.length) % props.item.members.length].id }
const HeldInspectorImage = defineComponent({
  name: 'HeldInspectorImage', props: { member: { type: Object as () => ItemSummaryDTO, required: true } },
  setup(ip) {
    const broken = ref(false)
    const blurDataUrl = computed(() => {
      const hash = ip.member.blurhash?.trim()
      if (!hash || !isValidBlurHash(hash)) return ''
      try { return blurHashToDataUrl(hash) } catch { return '' }
    })
    watch(() => ip.member.id, () => { broken.value = false })
    return () => {
      const ph = blurDataUrl.value
      const src = ip.member.kind === 'image' && !broken.value ? ip.member.mediaUrl || ip.member.thumbUrl : previewImageUrl(ip.member)
      return h('div', { class: 'preview-image-stack', style: { transform: 'translate('+dx.value+'px,'+dy.value+'px) scale('+zoom.value+')' } }, [
        ...(ph ? [h('img', { class: 'preview-blurhash', src: ph, alt: '', 'aria-hidden': 'true', draggable: false })] : []),
        ...(!src || (broken.value && !ip.member.thumbUrl) ? [] : [h('img', { class: 'preview-image', src, alt: ip.member.title, decoding: 'async', draggable: false, width: ip.member.pixelWidth || undefined, height: ip.member.pixelHeight || undefined, onError: () => { broken.value = true } })]),
      ])
    }
  },
})
async function beginInlineTitleEdit() {
  if (props.isReadOnly) return
  titleDraft.value = props.item.title
  titleEditing.value = true
  await nextTick()
  titleInputRef.value?.focus()
  titleInputRef.value?.select()
}
function cancelInlineTitleEdit() {
  titleDraft.value = props.item.title
  titleEditing.value = false
}
async function submitInlineTitle() {
  if (props.isReadOnly || busy.value) return
  const next = titleDraft.value.trim()
  if (!next || next === props.item.title.trim()) { cancelInlineTitleEdit(); return }
  if (props.item.relativePath && props.item.space !== 'collection') {
    await runBusy(async () => {
      emit('item-updated', await assetryClient.renameItem({ itemId: props.item.id, newName: next }))
      titleEditing.value = false
      emit('toast', '文件已重命名')
    }, '重命名失败')
  } else {
    emit('update-meta', { itemId: props.item.id, title: next })
    titleEditing.value = false
  }
}
const commitNote = () => { if (!props.isReadOnly && noteDraft.value !== props.item.note) emit('update-meta', { itemId: props.item.id, note: noteDraft.value }) }
async function beginAddTag() {
  if (props.isReadOnly) return
  newTag.value = ''
  addingTag.value = true
  await nextTick()
  tagInputRef.value?.focus()
}
function cancelAddTag() {
  newTag.value = ''
  addingTag.value = false
}
function onTagInputBlur() {
  if (!newTag.value.trim()) addingTag.value = false
}
function toggleTag(tag: string, selected: boolean) {
  if (props.isReadOnly) return
  if (selected) emit('remove-tag', { itemId: props.item.id, tag })
  else emit('add-tag', { itemId: props.item.id, tag })
}
function onTagInputKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape') { e.preventDefault(); cancelAddTag(); return }
  if (e.key === 'Enter' && (e.isComposing || e.keyCode === 229)) e.preventDefault()
}
function submitTag() {
  if (props.isReadOnly) return
  const tags = parseTagInput(newTag.value)
  for (const tag of tags) emit('add-tag', { itemId: props.item.id, tag })
  newTag.value = ''
  addingTag.value = false
}
async function runBusy(fn: () => Promise<void>, fallback: string) {
  if (busy.value || props.isReadOnly) return
  busy.value = true; try { await fn() } catch (e) { emit('toast', e instanceof Error ? e.message : fallback) } finally { busy.value = false }
}
const retryOcr = () => runBusy(async () => { await assetryClient.retryOCR(props.item.id); emit('toast', '已重新开始识别') }, '重试失败')
const relink = () => runBusy(async () => { const u = await assetryClient.relinkMissingFile(props.item.id); if (u.id) { emit('item-updated', u); emit('toast', '已重新关联文件') } }, '关联失败')
const submitSaveToAsset = () => { const t = saveTarget.value || writableMounts.value[0]?.uid; if (t && !props.libraryReadOnly) emit('save-to-asset', { itemId: props.item.id, targetMountUid: t }) }
async function copyRefValue(kind: CopyRefKind): Promise<boolean> {
  try {
    const r = await assetryClient.copyRef({ itemId: props.item.id, kind, displayed: props.displayed })
    if (!isDesktopConnected() && r.text && !await copyToClipboard(r.text)) throw new Error('剪贴板写入失败')
    return true
  } catch (e) { emit('toast', e instanceof Error ? e.message : '复制引用失败'); return false }
}
const relationKindLabel = (k: string) => ({ derived_from: '衍生笔记', saved_from: '转存资产', promoted_from: '提炼资产' } as Record<string, string>)[k] ?? '关联'
const { snapshot, error: displayError, retry } = useSnapshot(() => props.item.id, () => props.displayed ? 0 : undefined, () => props.refreshKey)
const { onDragPointerDown } = useItemDragOut({ displayed: () => !!props.displayed, onError: message => emit('toast', message) })
const quickLookDisplay = () => emit('open-item', { itemId: props.item.id, action: 'quicklook' })
const editOriginal = () => runBusy(async () => {
  const id = props.item.id, file = await assetryClient.readTextFile(id)
  if (props.item.id === id) emit('edit', file)
}, '读取原件失败')
const onPreviewPointerDown = (e: PointerEvent) => { const el = e.currentTarget as HTMLElement | null; if (!props.displayed && zoom.value > 1) return el?.setPointerCapture(e.pointerId); onDragPointerDown(e, { itemId: props.displayed ? props.item.id : activeMember.value.id, width: el?.clientWidth || 180, height: el?.clientHeight || 172, allowButton: true }) }
const copyHexColor = async (hex: string) => { const v = hex.toUpperCase(); emit('toast', await copyToClipboard(v) ? `已复制色值 ${v}` : '复制色值失败') }
</script>
<template>
  <aside class="inspector" aria-label="条目检查器">
    <div ref="bodyRef" class="inspector-body scroller" data-scroll-fade>
      <section v-if="item.postText" class="inspector-section"><h3 class="section-title">帖子正文<template v-if="item.postAuthor"> · {{ item.postAuthor }}</template></h3><p class="excerpt scroller">{{ item.postText }}</p></section>
      <section class="preview-section" :class="{ 'has-multiple': !displayed && item.members.length > 1 }" :aria-label="displayed ? '展示版' : '条目预览'" @dblclick.capture="quickLookPreview">
        <template v-if="displayed">
          <div v-if="displayError" role="alert">{{ displayError }} <button class="btn btn-subtle" @click="retry">重试</button></div>
          <button v-else-if="snapshot" type="button" class="preview-box displayed-preview" aria-label="双击快速查看展示版"
            @pointerdown="onPreviewPointerDown" @dragstart.prevent
            @keydown.enter.stop.prevent="!$event.repeat && quickLookDisplay()" @keydown.space.stop.prevent="!$event.repeat && quickLookDisplay()">
            <img v-if="snapshot.version.mediaUrl" :key="snapshot.version.snapshotSha" :src="snapshot.version.mediaUrl" draggable="false" alt="展示版" @error="displayError = '无法预览这份图像快照'" />
            <span v-else-if="snapshot.version.contentKind === 'text'" class="displayed-text scroller">{{ snapshot.text }}</span>
            <span v-else>{{ item.title }}</span>
          </button>
          <div class="field-label-row">
            <small v-if="snapshot">展示版 V{{ snapshot.version.versionNum }} · {{ formatBytes(snapshot.version.byteSize) }}</small>
            <button v-if="!isReadOnly && !item.missing && /^\.?(md|markdown)$/i.test(item.ext)" class="text-button" @click="editOriginal">编辑原件</button>
          </div>
        </template>
        <template v-else>
          <div v-if="activeMember.missing" role="status">文件缺失或挂载已离线</div>
          <PhotoPreview v-else-if="activeMember.mediaUrl && (nativePhoto(activeMember.ext) || activeMember.motionUid)" :key="activeMember.mediaUrl" :item="activeMember" @open="emit('open-item',{itemId:activeMember.id,action:'quicklook'})" />
          <button v-else-if="isDocNative && docPreviewSrc" type="button" class="preview-box preview-doc-native" aria-label="双击快速预览文档原页面" @pointerdown="onPreviewPointerDown" @dragstart.prevent @dblclick="emit('open-item', { itemId: activeMember.id, action: 'quicklook' })" @keydown.enter.prevent="emit('open-item', { itemId: activeMember.id, action: 'quicklook' })" @keydown.space.prevent="emit('open-item', { itemId: activeMember.id, action: 'quicklook' })"><img :src="docPreviewSrc" :alt="activeMember.title" class="preview-doc-img" draggable="false" decoding="async" @error="docPreviewFailed = true" /></button>
          <template v-else-if="activeMember.mediaUrl && family">
            <template v-if="family==='model'">
              <div v-if="inQuickView" class="model-space" />
              <Teleport to="#asset-quick-view" :disabled="!inQuickView">
                <ModelPreview :key="activeMember.mediaUrl" :item="activeMember" />
              </Teleport>
            </template>
            <DocumentPreview v-else :key="activeMember.mediaUrl" :item="activeMember" @enlarge="emit('open-item',{itemId:activeMember.id,action:'quicklook'})" />
          </template>
          <MediaPlayer v-else-if="activeMember.mediaUrl && ['audio','video'].includes(activeMember.kind)" :key="activeMember.mediaUrl" :item="activeMember" />
          <TextPreview v-else-if="activeMember.mediaUrl && (isFontExt(activeMember.ext) || ['code','text'].includes(activeMember.kind))" :key="activeMember.mediaUrl" :item="activeMember" :read-only="isReadOnly" @edit="emit('edit',$event)" @navigate="emit('jump-to-item',$event)" />
          <button v-else type="button" class="preview-box" :style="{aspectRatio:String(aspect)}" @wheel="magnify" @pointermove="pan" aria-label="双击快速预览当前条目" @pointerdown="onPreviewPointerDown" @dragstart.prevent @dblclick="emit('open-item', { itemId: activeMember.id, action: 'quicklook' })" @keydown.enter.prevent="emit('open-item', { itemId: activeMember.id, action: 'quicklook' })" @keydown.space.prevent="emit('open-item', { itemId: activeMember.id, action: 'quicklook' })"><HeldInspectorImage v-if="previewUrl && !activeMember.hoverHtmlUrl" :member="activeMember" /><iframe v-else-if="activeMember.hoverHtmlUrl" class="preview-html" :src="activeMember.hoverHtmlUrl" sandbox="allow-scripts" loading="lazy" referrerpolicy="no-referrer" tabindex="-1" aria-hidden="true" /><div v-else-if="previewTextExcerpt" class="preview-text-excerpt"><p>{{ previewTextExcerpt }}</p></div><div v-else class="preview-fallback"><IconSvg :name="kindPlaceholderIcon(item.kind, item.ext)" :size="28" /><span>{{ kindDisplayLabel(item.kind, item.ext) }}</span><small>{{ item.relativePath }}</small></div></button>
          <div v-if="item.members.length > 1" class="member-switcher"><button type="button" class="icon-btn" aria-label="上一项" data-tooltip="上一项" @click="selectMember(-1)"><IconSvg name="chevron-left" /></button><span class="member-position">{{ activeMemberIndex + 1 }} / {{ item.members.length }}</span><button type="button" class="icon-btn" aria-label="下一项" data-tooltip="下一项" @click="selectMember(1)"><IconSvg name="chevron-right" /></button></div>
          <div v-if="item.members.length > 1" class="member-strip" role="group" aria-label="切换组内图片"><button v-for="(m, i) in item.members" :key="m.id" type="button" :class="{ 'is-active': activeMember.id === m.id }" :aria-label="`查看第 ${i + 1} 项：${m.title}`" :data-tooltip="`第 ${i + 1} 项`" :aria-pressed="activeMember.id === m.id" @click="activeMemberId = m.id"><img v-if="previewImageUrl(m)" :src="previewImageUrl(m)" :alt="m.title" decoding="async" draggable="false" /><IconSvg v-else name="file-text" /></button></div>
        </template>
      </section>
      <section v-if="!displayed && palette.length" class="inspector-section palette-section"><div class="field-label-row"><div class="palette-row"><button v-for="c in palette" :key="c" type="button" class="palette-swatch" :style="{ backgroundColor: c }" @pointerenter="swatch=c" :data-tooltip="`点击复制 ${c.toUpperCase()}`" :aria-label="`复制色值 ${c.toUpperCase()}`" @click="copyHexColor(c)" /></div><code>{{ (swatch || palette[0]).toUpperCase() }}</code></div></section>
      <section class="inspector-section inspector-fields">
        <div class="field-group"><div v-if="!titleEditing" class="title-display" :class="{ 'is-editable': !isReadOnly }" @dblclick="beginInlineTitleEdit">{{ item.title }}</div><form v-else class="inline-title-form" @submit.prevent="submitInlineTitle"><input ref="titleInputRef" v-model="titleDraft" class="field-input inline-title-input" :aria-label="`重命名 ${item.title}`" @keydown.escape.prevent="cancelInlineTitleEdit" /><button type="submit" class="icon-btn inline-title-confirm" :disabled="busy || !titleDraft.trim()" data-tooltip="确认重命名" aria-label="确认重命名"><IconSvg name="check" :size="14" /></button></form></div>
        <div class="asset-meta-row" aria-label="文件信息">
          <div v-if="!displayed && (activeMember.pixelWidth || activeMember.mediaUrl || activeMember.sizeBytes > 0)" class="asset-meta-line">
            <span v-if="activeMember.pixelWidth">{{ activeMember.pixelWidth }} × {{ activeMember.pixelHeight }}</span>
            <span v-if="activeMember.pixelWidth && (activeMember.mediaUrl || activeMember.sizeBytes > 0)" class="meta-sep" aria-hidden="true">·</span>
            <span v-if="activeMember.mediaUrl || activeMember.sizeBytes > 0">{{ formatBytes(activeMember.sizeBytes) }}</span>
          </div>
          <div class="asset-meta-line">
            <span>更新 {{ formatDateTime(item.updatedAt || item.createdAt) }}</span>
            <template v-if="item.sourceUrl"><span class="meta-sep" aria-hidden="true">·</span><span class="asset-meta-source" :title="item.sourceUrl">{{ extractDomain(item.sourceUrl) }}</span></template>
          </div>
        </div>
      </section>
    <header class="inspector-head">
      <div ref="actionsRef" class="inspector-head-actions" role="toolbar" aria-label="条目快捷操作">
        <button v-if="item.space !== 'collection' && !isReadOnly && !screenshot" type="button" class="icon-btn head-action" :class="{ 'is-active': item.assetTier === 'asset' }" :aria-pressed="item.assetTier === 'asset'" :data-tooltip="item.assetTier === 'asset' ? '取消精选' : '标为精选'" :aria-label="item.assetTier === 'asset' ? '取消精选' : '标为精选'" @click="emit('toggle-tier', { itemId: item.id, tier: item.assetTier === 'asset' ? 'source' : 'asset' })"><IconSvg name="spark" :size="16" /></button>
        <button v-if="canRevealInFinder" type="button" class="icon-btn head-action" data-tooltip="在访达中显示" aria-label="在访达中显示" @click="emit('open-item', { itemId: item.id, action: 'reveal' })"><IconSvg name="finder" :size="15" /></button>
        <div class="head-menu-wrap">
          <CopyMorphButton ref="copyBtnRef" label="复制" icon="copy" :icon-size="16" icon-only button-class="icon-btn head-action" :class="{ 'is-open': copyMenuOpen }" aria-haspopup="menu" :aria-expanded="copyMenuOpen" @copy="toggleCopyMenu" />
          <Teleport to="body">
            <div v-if="copyMenuOpen" class="head-popover" ref="copyMenuRef" role="menu" aria-label="复制方式" :style="copyMenuStyle">
              <button type="button" role="menuitem" @click="selectCopyAction('asset')"><IconSvg name="copy" :size="14" /><span>复制资产</span></button>
              <button v-if="canCopyPath" type="button" role="menuitem" @click="selectCopyAction('path')"><IconSvg name="link" :size="14" /><span>{{ item.localFilePath ? '复制路径' : '复制链接' }}</span></button>
            </div>
          </Teleport>
        </div>
        <button v-if="!isReadOnly" type="button" class="icon-btn head-action is-danger" data-tooltip="移入废纸篓" aria-label="移入废纸篓" @click="emit('delete-item', item.id)"><IconSvg name="trash" :size="16" /></button>
      </div>
    </header>
      <button v-if="item.missing && !isReadOnly" type="button" class="btn btn-subtle relink-btn" @click="relink"><IconSvg name="relink" />重新关联缺失文件</button>
      <section v-if="canSaveToAsset" class="inspector-section collection-save"><div class="collection-save-controls"><select v-model="saveTarget" aria-label="转存目标" :disabled="libraryReadOnly"><option value="" disabled>转存到文件夹…</option><option v-for="m in writableMounts" :key="m.uid" :value="m.uid">{{ m.name }}</option></select><button type="button" class="btn btn-subtle" :disabled="libraryReadOnly || !writableMounts.length" @click="submitSaveToAsset">转存</button></div></section>
      <section class="inspector-section tag-section">
        <div class="field-label-row tag-head-row">
          <h3 class="section-title">标签</h3>
          <template v-if="!isReadOnly">
            <form v-if="addingTag" class="inline-tag-form" @submit.prevent="submitTag">
              <input ref="tagInputRef" v-model="newTag" class="field-input inline-tag-input" aria-label="新标签" placeholder="输入后回车" @keydown="onTagInputKeydown" @blur="onTagInputBlur" />
            </form>
            <button v-else type="button" class="icon-btn tag-add-trigger" data-tooltip="新建标签" aria-label="新建标签" @click="beginAddTag"><IconSvg name="plus" :size="15" /></button>
          </template>
        </div>
        <div v-if="!isReadOnly && rankedTags.length" ref="tagListRef" class="tag-list" :class="{ 'is-collapsed': !tagsExpanded && hasOverflowTags }" :style="!tagsExpanded && hasOverflowTags && collapsedTagsHeight > 0 ? { maxHeight: `${collapsedTagsHeight}px` } : undefined" role="group" aria-label="标签列表">
          <button v-for="opt in rankedTags" :key="opt.tag" type="button" class="tag-chip tag-toggle" :class="{ 'is-selected': opt.selected }" :aria-pressed="opt.selected" @click="toggleTag(opt.tag, opt.selected)">#{{ opt.tag }}</button>
        </div>
        <div v-else-if="isReadOnly && item.tags.length" ref="tagListRef" class="tag-list" :class="{ 'is-collapsed': !tagsExpanded && hasOverflowTags }" :style="!tagsExpanded && hasOverflowTags && collapsedTagsHeight > 0 ? { maxHeight: `${collapsedTagsHeight}px` } : undefined">
          <span v-for="tag in item.tags" :key="tag" class="tag-chip is-selected">#{{ tag }}</span>
        </div>
        <button v-if="hasOverflowTags" type="button" class="tag-fold-btn" :class="{ 'is-expanded': tagsExpanded }" :aria-expanded="tagsExpanded" :aria-label="tagsExpanded ? '收起标签' : '展开全部标签'" :data-tooltip="tagsExpanded ? '收起标签' : '展开全部标签'" @click="tagsExpanded = !tagsExpanded"><IconSvg name="chevrons-triple-down" :size="14" /></button>
        <div v-if="!isReadOnly && relatedTag && !item.tags.includes(relatedTag)" class="tag-list">
          <button type="button" class="text-button" @click="emit('reject-tag', item.id)">{{ relatedTag }} 不相关</button>
        </div>
      </section>
      <section v-if="item.mountName" class="inspector-section folder-field">
        <label>文件夹
          <select v-if="!isReadOnly && item.space !== 'collection' && writableMounts.some(m=>m.uid!==item.mountUid)" :value="item.mountUid" @change="emit('move',($event.target as HTMLSelectElement).value); ($event.target as HTMLSelectElement).value=item.mountUid">
            <option :value="item.mountUid">{{ item.mountName }}</option>
            <option v-for="m in writableMounts.filter(m=>m.uid!==item.mountUid)" :key="m.uid" :value="m.uid">{{ m.name }}</option>
          </select>
          <span v-else>{{ item.mountName }}</span>
        </label>
      </section>
      <section class="inspector-section note-section" :class="{ 'is-expanded': noteExpanded, 'has-note': hasNote }" @mouseenter="onNoteMouseEnter" @mouseleave="onNoteMouseLeave">
        <div class="note-row">
          <label :for="`note-${item.id}`" class="note-label" @click.prevent="focusNoteInput">备注</label>
          <div class="note-bracket-field" :class="{ 'is-filled': hasNote, 'is-expanded': noteExpanded, 'is-readonly': isReadOnly }">
            <span class="note-bracket" aria-hidden="true">[</span>
            <button v-show="!noteExpanded" type="button" class="note-collapsed-trigger" :aria-label="hasNote ? `展开备注：${notePreviewText}` : '添加备注'" @click="focusNoteInput"><span class="note-preview-copy">{{ notePreviewText || (isReadOnly ? '无备注' : '点击输入…') }}</span></button>
            <textarea v-show="noteExpanded" :id="`note-${item.id}`" ref="noteInputRef" v-model="noteDraft" rows="3" class="field-textarea note-textarea scroller" :readonly="isReadOnly" :placeholder="isReadOnly ? '无备注' : '输入备注，⌘↩ 完成'" @focus="noteFocused = true" @blur="onNoteBlur" @keydown.meta.enter.prevent="finishNoteEdit" @keydown.ctrl.enter.prevent="finishNoteEdit" @keydown.escape.prevent="finishNoteEdit" />
            <span class="note-bracket" aria-hidden="true">]</span>
          </div>
        </div>
      </section>
      <button v-if="item.space !== 'collection' && !screenshot" type="button" class="btn btn-subtle" @click="emit('work', item.id)">作品与版本</button>
      <section v-if="item.space !== 'collection' && item.assetTier === 'asset'" class="inspector-section-wrap"><AssetVersionStrip :key="item.id + '/' + workRevision" :item="item" :is-read-only="isReadOnly" @toast="emit('toast', $event)" @changed="emit('item-updated', item)" /></section>
      <section v-if="item.sourceLinks.length || item.derivedLinks?.length" class="inspector-section lineage-section"><h3 class="section-title">关联条目</h3><button v-for="s in [...item.sourceLinks, ...(item.derivedLinks ?? [])]" :key="`${s.kind}-${s.uid}`" type="button" class="source-link" :class="{ 'is-missing': s.missing }" :disabled="s.missing" :title="s.missing ? '目标已删除或不可用' : undefined" @click="emit('jump-to-item', s.uid)"><IconSvg name="link" :size="16" /><span class="rel-badge">{{ relationKindLabel(s.kind) }}</span><span>{{ s.title || s.uid }}</span></button></section>
      <section v-if="item.aiSummary" class="inspector-section collapsible-section"><button type="button" class="collapse-btn" :aria-expanded="showSummary" @click="showSummary = !showSummary"><IconSvg :name="showSummary ? 'chevron-down' : 'chevron-right'" :size="16" /><span>AI 概要</span></button><p v-if="showSummary" class="excerpt scroller">{{ item.aiSummary }}</p></section>
      <section v-if="item.kind === 'image'" class="inspector-section collapsible-section"><div class="field-label-row"><button type="button" class="collapse-btn" :aria-expanded="showOcr" :disabled="!formattedOcrText" @click="showOcr = !showOcr"><IconSvg :name="showOcr ? 'chevron-down' : 'chevron-right'" :size="16" /><span>识别文字</span><small v-if="formattedOcrText">{{ formattedOcrText.replace(/\s+/g, '').length }} 字</small></button><button v-if="!isReadOnly" type="button" class="text-button intent-action" :disabled="busy" @click="retryOcr">重新识别</button></div><p v-if="showOcr && formattedOcrText" class="excerpt ocr-excerpt scroller">{{ formattedOcrText }}</p><p v-else-if="!formattedOcrText" class="muted-hint">{{ item.ocrStatus === 'failed' ? '识别失败' : item.ocrStatus === 'pending' || item.ocrStatus === 'processing' ? '识别中' : '暂无文字' }}</p></section>
      <section v-if="!screenshot" class="inspector-section similar-section-wrap"><SimilarItemsSection :item-id="item.id" @select="emit('jump-to-item', $event)" /></section>
      <section v-for="sec in pluginSections ?? []" :key="sec.key" class="inspector-section plugin-section"><button type="button" class="plugin-section-head" :aria-expanded="openSectionKey === sec.key" @click="openSectionKey = openSectionKey === sec.key ? '' : sec.key"><IconSvg :name="openSectionKey === sec.key ? 'chevron-down' : 'chevron-right'" :size="16" /><span>{{ sec.title }}</span><span class="plugin-section-owner">{{ sec.pluginName }}</span></button><PluginSlotHost v-if="openSectionKey === sec.key" :plugin-id="sec.pluginId" :page-id="sec.sectionId" :page="sec.page" :item-id="item.id" :suppressed="suppressed" :height="inspectorSectionHeight(sec, pluginResizeHeights?.[sec.key])" /></section>
      <span v-if="isReadOnly" class="readonly-note"><IconSvg name="lock" :size="14" />只读条目</span><span v-if="loading" class="loading-tip" role="status">加载中…</span>
    </div>
  </aside>
</template>
<style scoped>
.inspector { container-type: inline-size; width: 100%; min-width: 0; height: 100%; background: var(--ds-background-secondary); display: flex; flex-direction: column; min-height: 0; }
.inspector-head { height: var(--window-header-height, 40px); padding: 0 12px; display: flex; align-items: center; justify-content: flex-end; gap: 6px; flex-shrink: 0; border-bottom: var(--ds-border-width) solid var(--ds-border-subtle); user-select: none; }
.inspector-head-actions { display: flex; align-items: center; gap: 2px; min-width: 0; }
.head-action { width: 28px; height: 28px; min-width: 28px; min-height: 28px; border-radius: var(--ds-radius-md); color: var(--ds-foreground-secondary); flex-shrink: 0; }
.head-action.is-open { background: var(--ds-surface-secondary); color: var(--ds-foreground-primary); }
.head-action.is-danger:hover:not(:disabled) { background: var(--ds-danger-tint); color: var(--ds-danger-foreground); }
.head-menu-wrap { position: relative; display: inline-flex; }
.inspector-body { flex: 1; overflow-y: auto; min-height: 0; padding: 12px 16px 20px; display: flex; flex-direction: column; gap: 16px; }
.model-space { height: 272px; }
.displayed-preview img { width: 100%; max-height: 46vh; object-fit: contain; }
.displayed-text { padding: 12px; width: 100%; max-height: 36vh; overflow: auto; white-space: pre-wrap; text-align: left; overflow-wrap: anywhere; }
.preview-section { flex: none; display: flex; flex-direction: column; gap: var(--ds-space-xs); container-type: inline-size; }
.preview-box { position: relative; width: 100%; height: auto; min-height: 96px; max-height: 48vh; border: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-background-elevated); border-radius: var(--ds-radius-xl); overflow: hidden; display: grid; place-items: center; }
.preview-doc-native { aspect-ratio: 3 / 4; padding: 0; align-items: stretch; }
.preview-doc-img { display: block; width: 100%; height: 100%; object-fit: cover; object-position: top center; }
.preview-text-excerpt { width: 100%; height: 100%; padding: 12px 14px; text-align: left; overflow: hidden; display: flex; align-items: flex-start; }
.preview-text-excerpt p { margin: 0; width: 100%; color: var(--ds-foreground-primary); font-size: var(--ds-text-mini); line-height: 1.65; white-space: pre-wrap; word-break: break-word; display: -webkit-box; -webkit-line-clamp: 7; -webkit-box-orient: vertical; overflow: hidden; -webkit-mask-image: linear-gradient(to bottom, #000 calc(100% - 24px), transparent); mask-image: linear-gradient(to bottom, #000 calc(100% - 24px), transparent); }
.preview-image-stack { position: absolute; inset: 0; } .preview-html { position: absolute; inset: 0; width: 100%; height: 100%; border: 0; pointer-events: none; background: transparent; }
.audio-preview { display: flex; flex-direction: column; gap: var(--ds-space-sm); padding: var(--ds-space-md); border-radius: var(--ds-radius-xl); background: var(--ds-background-primary); } .audio-preview audio { width: 100%; height: 32px; }
.waveform-bars { height: 40px; display: flex; align-items: center; gap: 4px; } .waveform-bars span { flex: 1; min-height: 8%; border-radius: var(--ds-radius-full); background: var(--ds-accent); }
:deep(.preview-image), :deep(.preview-blurhash) { position: absolute; inset: 0; width: 100%; height: 100%; object-fit: contain; } :deep(.preview-image) { z-index: 1; } :deep(.preview-blurhash) { object-fit: cover; filter: blur(12px); transform: scale(1.12); }
.preview-fallback { display: flex; flex-direction: column; gap: 8px; align-items: center; padding: 16px; color: var(--ds-accent); min-width: 0; }
.preview-fallback span { font-size: var(--ds-text-small); color: var(--ds-foreground-primary); } .preview-fallback small { max-width: 100%; overflow: hidden; text-overflow: ellipsis; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); }
.member-switcher { display: flex; flex-shrink: 0; justify-content: center; align-items: center; gap: var(--ds-space-xs); }
.member-position { min-width: 40px; font-size: var(--ds-text-mini); font-variant-numeric: tabular-nums; color: var(--ds-foreground-secondary); text-align: center; }
.member-strip { display: flex; gap: var(--ds-space-xs); overflow-x: auto; padding: 4px; }
.member-strip button { width: 36px; height: 36px; flex: none; border-radius: var(--ds-radius-md); overflow: hidden; border: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-surface-primary); display: grid; place-items: center; color: var(--ds-accent); transition: border-color var(--ds-duration-fast) var(--ds-easing-standard); }
.member-strip button.is-active { border-color: var(--ds-accent); outline: 1px solid var(--ds-accent); } .member-strip img { width: 100%; height: 100%; object-fit: cover; }
.inspector-section { display: flex; flex-direction: column; gap: 6px; }
.section-title, .field-group label { margin: 0; font-size: var(--ds-text-mini); font-weight: var(--ds-weight-semibold); color: var(--ds-foreground-secondary); line-height: 16px; }
.section-count { font-size: var(--ds-text-micro); color: var(--ds-foreground-tertiary); font-variant-numeric: tabular-nums; }
.collection-save-controls { display: grid; grid-template-columns: minmax(0, 1fr) auto; gap: var(--ds-space-sm); }
.collection-save select { min-width: 0; height: 32px; background: var(--ds-background-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-md); padding: 0 var(--ds-space-sm); color: var(--ds-foreground-primary); font-size: var(--ds-text-mini); }
.collection-save .btn { min-height: 32px; height: 32px; font-size: var(--ds-text-mini); padding: 0 12px; }
.inspector-fields { gap: 10px; } .field-group { display: flex; flex-direction: column; gap: 4px; }
.field-label-row { display: flex; align-items: center; justify-content: space-between; gap: var(--ds-space-sm); min-height: 20px; }
.intent-action { opacity: 0; transition: opacity var(--ds-duration-fast) var(--ds-easing-standard); }
.field-group:hover .intent-action, .field-group:focus-within .intent-action, .collapsible-section:hover .intent-action, .collapsible-section:focus-within .intent-action { opacity: 1; }
@media (hover: none) { .intent-action { opacity: 1; } }
.field-input { width: 100%; min-width: 0; height: 32px; border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-md); background: var(--ds-background-primary); padding: 0 10px; font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-small); line-height: 30px; color: var(--ds-foreground-primary); }
.field-input:focus { border-color: var(--ds-accent); outline: var(--ds-focus-width) solid var(--ds-accent); outline-offset: var(--ds-focus-offset); }
.tag-head-row { min-height: 26px; align-items: center; }
.tag-add-trigger { width: 24px; height: 24px; min-width: 24px; min-height: 24px; margin-left: auto; border-radius: var(--ds-radius-md); color: var(--ds-foreground-secondary); }
.tag-add-trigger:hover:not(:disabled) { background: var(--ds-surface-secondary); color: var(--ds-foreground-primary); }
.inline-tag-form { flex: 1; max-width: 180px; margin-left: auto; display: flex; }
.inline-tag-input { width: 100%; height: 26px; padding: 0 8px; line-height: 24px; font-size: var(--ds-text-mini); border-color: var(--ds-border-strong); }
.tag-list { position: relative; display: flex; flex-wrap: wrap; gap: 6px; }
.tag-list.is-collapsed { overflow: hidden; }
.tag-fold-btn { width: 100%; height: 24px; min-height: 24px; border-radius: var(--ds-radius-md); color: var(--ds-foreground-tertiary); transition: background-color var(--ds-duration-fast), color var(--ds-duration-fast); }
.tag-fold-btn:hover { background: var(--ds-surface-primary); color: var(--ds-foreground-primary); }
.tag-fold-btn :deep(.icon-glyph) { transition: transform var(--ds-duration-fast) var(--ds-easing-standard); }
.tag-fold-btn.is-expanded :deep(.icon-glyph) { transform: rotate(180deg); }
@media (prefers-reduced-motion: reduce) { .tag-fold-btn :deep(.icon-glyph) { transition: none; } }
html[data-motion-paused='true'] .tag-fold-btn :deep(.icon-glyph) { transition: none; }
.tag-chip { display: inline-flex; align-items: center; justify-content: center; min-height: 24px; background: var(--ds-background-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); color: var(--ds-foreground-secondary); border-radius: var(--ds-radius-full); padding: 2px 10px; font-size: var(--ds-text-mini); line-height: 1.25; transition: background-color var(--ds-duration-fast), border-color var(--ds-duration-fast), color var(--ds-duration-fast); }
.tag-toggle { cursor: pointer; }
.tag-toggle:hover { border-color: var(--ds-border-strong); color: var(--ds-foreground-primary); }
.tag-chip.is-selected { background: var(--ds-accent-tint); border-color: var(--ds-accent); color: var(--ds-accent-foreground); font-weight: var(--ds-weight-medium); }
.text-button { color: var(--ds-accent-foreground); font-size: var(--ds-text-micro); padding: 2px 4px; } .lineage-section { gap: 4px; }
.source-link { display: flex; align-items: center; justify-content: flex-start; gap: 6px; min-height: 32px; padding: 4px 8px; border-radius: var(--ds-radius-md); background: var(--ds-background-primary); color: var(--ds-foreground-primary); text-align: left; }
.source-link > span:last-child { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--ds-text-mini); }
.rel-badge { flex: none; padding: 2px 6px; border-radius: var(--ds-radius-full); background: var(--ds-accent-tint); color: var(--ds-accent-foreground); font-size: var(--ds-text-micro); font-weight: var(--ds-weight-medium); }
.source-link.is-missing { opacity: var(--ds-opacity-disabled); cursor: not-allowed; } .source-link.is-missing span:not(.rel-badge) { text-decoration: line-through; }
.palette-row { display: flex; align-items: center; gap: 6px; }
.palette-swatch { width: 20px; height: 20px; border-radius: var(--ds-radius-full); border: var(--ds-border-width) solid var(--ds-border-strong); padding: 0; transition: transform var(--ds-duration-release) var(--ds-easing-spring-ui); }
.palette-swatch:hover { transform: scale(1.14); } .palette-swatch:active { transform: scale(.94); transition-duration: var(--ds-duration-press); }
@media (prefers-reduced-motion: reduce) { .palette-swatch, .palette-swatch:hover, .palette-swatch:active { transform: none; transition: none; } }
html[data-motion-paused='true'] .palette-swatch, html[data-motion-paused='true'] .palette-swatch:hover, html[data-motion-paused='true'] .palette-swatch:active { transform: none; transition: none; }
.excerpt { margin: 0; max-height: 180px; overflow-y: auto; padding: 10px 12px; border-radius: var(--ds-radius-lg); background: var(--ds-background-primary); font-size: var(--ds-text-mini); color: var(--ds-foreground-primary); line-height: 1.65; white-space: pre-wrap; overflow-wrap: anywhere; text-wrap: pretty; }
.ocr-excerpt { max-height: 240px; line-height: 1.75; }
.collapse-btn { display: flex; gap: 6px; align-items: center; justify-content: flex-start; min-height: 28px; font-size: var(--ds-text-mini); font-weight: var(--ds-weight-semibold); color: var(--ds-foreground-secondary); text-align: left; }
.collapse-btn > span:not(.icon-svg) { flex: 1; } .collapse-btn small { font-size: var(--ds-text-micro); font-weight: var(--ds-weight-regular); color: var(--ds-foreground-tertiary); font-variant-numeric: tabular-nums; }
.asset-meta-row { display: flex; flex-direction: column; gap: 2px; color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); line-height: 1.4; font-variant-numeric: tabular-nums; }
.asset-meta-line { display: flex; align-items: center; gap: 6px; min-width: 0; }
.asset-meta-line > span { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.meta-sep { flex: none; color: var(--ds-foreground-tertiary); }
.note-row { display: flex; align-items: flex-start; gap: 8px; min-width: 0; }
.note-label { flex: none; font-size: var(--ds-text-mini); font-weight: var(--ds-weight-semibold); color: var(--ds-foreground-secondary); line-height: 28px; cursor: pointer; user-select: none; }
.note-bracket-field { flex: 1; min-width: 0; display: flex; align-items: center; gap: 4px; min-height: 28px; padding: 0 6px; border-radius: var(--ds-radius-md); border: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-background-primary); color: var(--ds-foreground-tertiary); transition: background-color var(--ds-duration-fast), border-color var(--ds-duration-fast), color var(--ds-duration-fast); }
.note-bracket-field.is-filled:not(.is-expanded) { background: var(--ds-blue-tint); border-color: var(--ds-blue-border); color: var(--ds-blue); }
.note-bracket-field.is-expanded { align-items: stretch; padding: 4px 6px; border-color: var(--ds-border-strong); background: var(--ds-background-primary); color: var(--ds-foreground-primary); }
.note-bracket-field:focus-within { border-color: var(--ds-accent); outline: var(--ds-focus-width) solid var(--ds-accent); outline-offset: var(--ds-focus-offset); }
.note-bracket { flex: none; font-family: var(--ds-code-font-family); font-size: var(--ds-text-small); line-height: 24px; color: var(--ds-foreground-tertiary); user-select: none; }
.note-bracket-field.is-filled:not(.is-expanded) .note-bracket { color: var(--ds-blue); }
.note-collapsed-trigger { flex: 1; min-width: 0; height: 26px; padding: 0 2px; justify-content: flex-start; text-align: left; font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-mini); color: inherit; cursor: text; }
.note-preview-copy { display: block; width: 100%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.field-textarea { resize: none; }
.note-textarea { flex: 1; min-width: 0; width: 100%; min-height: 76px; max-height: 180px; padding: 2px; border: 0; outline: none; background: transparent; font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-mini); line-height: 1.55; color: var(--ds-foreground-primary); text-wrap: pretty; }
.readonly-note { display: flex; align-items: center; justify-content: center; gap: 4px; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); text-align: center; }
.muted-hint, .loading-tip { margin: 0; font-size: var(--ds-text-micro); color: var(--ds-foreground-tertiary); } .plugin-section { gap: 6px; }
.plugin-section-head { display: flex; align-items: center; justify-content: flex-start; gap: 6px; width: 100%; min-height: 32px; padding: 4px 8px; border-radius: var(--ds-radius-md); color: var(--ds-foreground-primary); font-size: var(--ds-text-mini); font-weight: var(--ds-weight-semibold); text-align: left; }
.plugin-section-head:hover { background: var(--ds-surface-primary); } .plugin-section-owner { margin-left: auto; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); font-weight: var(--ds-weight-regular); }
.relink-btn { border-color: var(--ds-gold-border); color: var(--ds-gold-foreground); font-size: var(--ds-text-mini); min-height: 32px; }
.preview-section > * { min-width: 0; }
.inspector-body > * { flex-shrink: 0; }
.inspector-fields { gap: 2px; }
.title-display { min-height: 28px; display: flex; align-items: center; font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-body); font-weight: 600; line-height: 1.4; color: var(--ds-foreground-primary); word-break: break-word; user-select: text; }
.title-display.is-editable { cursor: text; }
.inline-title-form { display: flex; align-items: center; gap: 6px; }
.inline-title-input { flex: 1; min-width: 0; height: 28px; padding: 0 8px; line-height: 26px; font-size: var(--ds-text-body); font-weight: 600; background: var(--ds-background-primary); border-color: var(--ds-border-strong); }
.inline-title-confirm { width: 28px; height: 28px; min-width: 28px; min-height: 28px; flex-shrink: 0; border-radius: var(--ds-radius-md); border: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-background-primary); color: var(--ds-accent-foreground); }
.inline-title-confirm:hover:not(:disabled) { background: var(--ds-accent-tint); border-color: var(--ds-accent); }
.inline-title-confirm:disabled { opacity: var(--ds-opacity-disabled); }
.palette-section code { color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); }
.inspector-head { justify-content: start; padding: 0; margin-top: -12px; }
.palette-row { gap: 0; }
.palette-swatch { height: 26px; width: 26px; border: 1px solid var(--ds-background-secondary); }
.palette-swatch + .palette-swatch { margin-left: -6px; }
.folder-field label { display: flex; gap: 8px; align-items: center; }
.folder-field select { min-width: 0; flex: 1; }
</style>
<style>
/* 详情栏弹出菜单：Teleport 置顶浮层、紧凑贴合内容（无宽空隙）、默认向右弹出。 */
.head-popover { position: fixed; z-index: 220; width: max-content; min-width: 0; padding: 4px; border-radius: var(--ds-radius-lg); background: var(--ds-background-elevated); border: var(--ds-border-width) solid var(--ds-border-subtle); box-shadow: var(--ds-shadow-menu); display: flex; flex-direction: column; gap: 2px; --app-region: no-drag; -webkit-app-region: no-drag; }
.head-popover button { width: 100%; height: 30px; padding: 0 10px 0 8px; border-radius: var(--ds-radius-md); display: flex; align-items: center; justify-content: flex-start; gap: 6px; font-size: var(--ds-text-small); color: var(--ds-foreground-primary); white-space: nowrap; text-align: left; transition: background-color var(--ds-duration-fast); }
.head-popover button:hover:not(:disabled), .head-popover button:focus-visible { background: var(--ds-surface-secondary); }
.head-popover button:disabled { opacity: var(--ds-opacity-disabled); }
</style>
