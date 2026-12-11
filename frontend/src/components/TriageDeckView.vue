<script setup lang="ts">
import { computed, defineComponent, h, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { assetryClient } from '../api/client'
import type { ItemGroupDTO, ItemSummaryDTO, MountDTO } from '../types/ipc'
import { blurHashToDataUrl, isValidBlurHash } from '../utils/blurhash'
import { useHeldImage } from '../composables/useHeldImage'
import { formatDateTime, kindDisplayLabel, previewImageUrl } from '../utils/format'
import {
  currentTriageItemId, groupIsReadOnly, isTriageInputTarget, nextTriageIndex,
  popTriageUndo, pushTriageUndo, reduceTriageKey, type TriageUndoEntry,
} from '../utils/triage'
import IconSvg from './IconSvg.vue'

const props = defineProps<{
  active: boolean; mounts: MountDTO[]; libraryReadOnly: boolean; modalOpen: boolean; editing: boolean
}>()
const emit = defineEmits<{
  toast: [message: string]; changed: []; 'queue-count': [count: number]
}>()

const items = ref<ItemGroupDTO[]>([])
const cursor = ref(0)
const loading = ref(false)
const error = ref('')
const busy = ref(false)
const undoStack = ref<TriageUndoEntry[]>([])
const dragX = ref(0)
const dragging = ref(false)
let loadSeq = 0
let disposed = false
let compositionEndedAt: number | null = null

const current = computed(() => items.value[cursor.value] ?? null)
const currentReadOnly = computed(() => current.value ? groupIsReadOnly(current.value, props.mounts, props.libraryReadOnly) : props.libraryReadOnly)
const currentItemId = computed(() => currentTriageItemId(items.value, cursor.value))
const currentMount = computed(() => props.mounts.find((mount) => mount.uid === current.value?.cover.mountUid))
const visibleCards = computed(() => items.value.slice(cursor.value, cursor.value + 3).map((group, depth) => ({ group, depth })))
const mediaAspect = computed(() => {
  const cover = current.value?.cover
  if (!cover) return 4 / 3
  return Math.min(2, Math.max(.55, cover.aspectRatio || (cover.pixelWidth > 0 && cover.pixelHeight > 0 ? cover.pixelWidth / cover.pixelHeight : 4 / 3)))
})
const dragTone = computed(() => dragX.value > 48 ? 'keep' : dragX.value < -48 ? 'snooze' : '')
const cardTransform = computed(() => `translate3d(${dragX.value}px, ${Math.abs(dragX.value) * .06}px, 0) rotate(${dragX.value * .035}deg)`)

/** 019 乙：text/code 有正文节选时分诊卡面用节选，不用 QL 方图。 */
function excerptFor(cover: ItemSummaryDTO): string {
  return (cover.kind === 'text' || cover.kind === 'code') && cover.previewText ? cover.previewText : ''
}
const HeldDeckImage = defineComponent({
  name: 'HeldDeckImage',
  props: { cover: { type: Object as () => ItemSummaryDTO, required: true } },
  setup(imageProps) {
    const source = computed(() => previewImageUrl(imageProps.cover))
    const fallback = computed(() => imageProps.cover.kind === 'image' ? imageProps.cover.mediaUrl : '')
    const { displayedSrc, failed } = useHeldImage(source, { fallback })
    return () => {
      const hash = imageProps.cover.blurhash?.trim()
      let placeholder = ''
      if (hash && isValidBlurHash(hash)) { try { placeholder = blurHashToDataUrl(hash) } catch { placeholder = '' } }
      return h('div', { class: 'deck-image-stack' }, [
        ...(placeholder ? [h('img', { class: 'deck-blurhash', src: placeholder, alt: '', 'aria-hidden': 'true' })] : []),
        ...(failed.value ? [] : [h('img', { class: 'deck-image', style: imageProps.cover.kind === 'image' ? { objectFit: 'cover', objectPosition: 'center' } : { objectFit: 'contain', objectPosition: 'center top' }, src: displayedSrc.value || undefined, alt: imageProps.cover.title, draggable: false, decoding: 'async' })]),
      ])
    }
  },
})

async function loadQueue(preserveId = '') {
  const seq = ++loadSeq
  loading.value = true
  error.value = ''
  try {
    const next = await assetryClient.getTriageQueue(100)
    if (disposed || seq !== loadSeq) return
    items.value = next
    const preservedIndex = preserveId ? next.findIndex((group) => group.cover.id === preserveId) : -1
    cursor.value = preservedIndex >= 0 ? preservedIndex : Math.min(cursor.value, Math.max(0, next.length - 1))
    emit('queue-count', next.length)
  } catch (cause) {
    if (seq === loadSeq) error.value = cause instanceof Error ? cause.message : '读取待整理队列失败'
  } finally { if (seq === loadSeq) loading.value = false }
}

function move(delta: -1 | 1) {
  if (busy.value) return
  cursor.value = nextTriageIndex(cursor.value, items.value.length, delta)
  dragX.value = 0
}

async function mutate(kind: 'asset' | 'snooze') {
  const group = current.value
  if (!group || busy.value) return
  if (groupIsReadOnly(group, props.mounts, props.libraryReadOnly)) {
    emit('toast', props.libraryReadOnly ? '当前库为只读，分诊写操作已停用' : '该条目所在文件夹离线或为只读，无法整理')
    return
  }
  const prevIndex = cursor.value
  const itemIds = [group.cover.id]
  busy.value = true
  error.value = ''
  try {
    if (kind === 'asset') await assetryClient.setTier({ itemIds, tier: 'asset' })
    else await assetryClient.snoozeItems({ itemIds, days: 3 })
    if (disposed) return
    // 后端确认后才出队和记录撤回；失败保留当前卡，杜绝假成功。
    undoStack.value = pushTriageUndo(undoStack.value, { kind, itemIds, prevIndex })
    items.value.splice(prevIndex, 1)
    cursor.value = Math.min(prevIndex, Math.max(0, items.value.length - 1))
    dragX.value = 0
    emit('queue-count', items.value.length)
    emit('toast', kind === 'asset' ? '已收为正式资产并锁定归属 · ⌘Z 撤回' : '已延后 3 天 · ⌘Z 撤回')
    emit('changed')
  } catch (cause) {
    error.value = cause instanceof Error ? cause.message : '分诊操作失败，当前卡片已保留'
  } finally { busy.value = false }
}

async function undo() {
  const entry = undoStack.value[undoStack.value.length - 1]
  if (!entry || busy.value) return
  busy.value = true
  error.value = ''
  try {
    if (entry.kind === 'asset') await assetryClient.setTier({ itemIds: entry.itemIds, tier: 'source', unlock: true })
    else await assetryClient.unsnoozeItems({ itemIds: entry.itemIds })
    if (disposed) return
    // 撤回成功后恢复原队列位置；由后端真实队列重建，避免组成员和排序猜测。
    const popped = popTriageUndo(undoStack.value)
    undoStack.value = popped.stack
    cursor.value = entry.prevIndex
    await loadQueue()
    cursor.value = Math.min(entry.prevIndex, Math.max(0, items.value.length - 1))
    emit('toast', entry.kind === 'asset' ? '已撤回：条目回到待整理原始资料' : '已撤回：取消延后，条目回到待整理')
    emit('changed')
  } catch (cause) {
    // 失败不移除栈顶，修正权限或连接后可重试。
    error.value = cause instanceof Error ? cause.message : '撤回失败，已保留撤回记录'
  } finally { busy.value = false }
}

function onKeydown(event: KeyboardEvent) {
  const action = reduceTriageKey(event, {
    active: props.active, readOnly: currentReadOnly.value, hasCurrent: Boolean(current.value),
    currentItemId: currentItemId.value, canUndo: undoStack.value.length > 0,
    modalOpen: props.modalOpen, editing: props.editing || isTriageInputTarget(event.target),
    compositionEndedAt, eventTimeStamp: event.timeStamp,
  })
  if (action.kind === 'ignored') return
  event.preventDefault()
  event.stopPropagation()
  if (action.kind === 'readonly') { emit('toast', '当前条目或库为只读，P / H 写操作已停用'); return }
  if (action.kind === 'next') move(1)
  else if (action.kind === 'previous') move(-1)
  else if (action.kind === 'preview') void assetryClient.openItem({ itemId: currentItemId.value, action: 'quicklook' }).catch((cause) => { error.value = cause instanceof Error ? cause.message : '快速预览打开失败' })
  else if (action.kind === 'keep') void mutate('asset')
  else if (action.kind === 'snooze') void mutate('snooze')
  else if (action.kind === 'undo') void undo()
}

function onCompositionEnd(event: CompositionEvent) { compositionEndedAt = event.timeStamp }

let pointerId = -1
let pointerStartX = 0
let pointerStartY = 0
let horizontalDrag = false
function pointerDown(event: PointerEvent) {
  if (busy.value || event.button !== 0 || !current.value) return
  pointerId = event.pointerId
  pointerStartX = event.clientX
  pointerStartY = event.clientY
  horizontalDrag = false
  dragging.value = true
  ;(event.currentTarget as HTMLElement).setPointerCapture(event.pointerId)
}
function pointerMove(event: PointerEvent) {
  if (!dragging.value || event.pointerId !== pointerId) return
  const dx = event.clientX - pointerStartX
  const dy = event.clientY - pointerStartY
  if (!horizontalDrag && Math.abs(dx) < 6 && Math.abs(dy) < 6) return
  if (!horizontalDrag && Math.abs(dy) > Math.abs(dx)) { pointerCancel(); return }
  horizontalDrag = true
  dragX.value = Math.max(-220, Math.min(220, dx))
}
async function pointerUp(event: PointerEvent) {
  if (!dragging.value || event.pointerId !== pointerId) return
  const decision = dragTone.value
  const target = event.currentTarget as HTMLElement
  if (target.hasPointerCapture(event.pointerId)) target.releasePointerCapture(event.pointerId)
  dragging.value = false
  pointerId = -1
  dragX.value = 0
  if (decision === 'keep') await mutate('asset')
  else if (decision === 'snooze') await mutate('snooze')
}
function pointerCancel() { dragging.value = false; horizontalDrag = false; pointerId = -1; dragX.value = 0 }

watch(() => props.active, (active) => {
  if (active) void loadQueue(currentItemId.value)
  else { pointerCancel(); compositionEndedAt = null }
}, { immediate: true })

onMounted(() => {
  // App 在冒泡阶段先判定模态与编辑焦点；命中分诊键后 stopPropagation。
  window.addEventListener('keydown', onKeydown)
  window.addEventListener('compositionend', onCompositionEnd, true)
})
onBeforeUnmount(() => {
  disposed = true
  window.removeEventListener('keydown', onKeydown)
  window.removeEventListener('compositionend', onCompositionEnd, true)
})
defineExpose({ refreshQueue: () => loadQueue(currentItemId.value) })
</script>

<template>
  <section class="triage-stage" aria-labelledby="triage-stage-title">
    <header class="triage-head"><div><h2 id="triage-stage-title">待整理</h2><p>每次处理一张卡，可随时撤回。</p></div><span class="triage-count">{{ items.length }} 张待整理</span></header>
    <p v-if="error" class="triage-error" role="alert">{{ error }}</p>
    <div v-if="loading && !items.length" class="triage-empty" role="status"><IconSvg name="triage" :size="28" /><p>正在准备待整理卡片…</p></div>
    <div v-else-if="!items.length" class="triage-empty"><span class="empty-orbit"><IconSvg name="check" :size="26" /></span><h3>待整理已清空</h3><p>新收到的文件会在这里等待确认。按 P 收为资产，按 H 延后 3 天。</p><button type="button" class="btn btn-subtle" :disabled="loading" @click="loadQueue()"><IconSvg name="refresh" :size="12" />重新检查</button></div>
    <template v-else>
      <div class="triage-deck" role="group" aria-label="待整理叠堆卡片">
        <div v-for="entry in visibleCards.slice().reverse()" :key="entry.group.key || entry.group.cover.id" class="deck-slot" :style="{ '--deck-depth': entry.depth, zIndex: 10 - entry.depth }" :aria-hidden="entry.depth > 0">
          <article class="deck-card" :class="{ 'is-top': entry.depth === 0, 'is-dragging': entry.depth === 0 && dragging }" :style="entry.depth === 0 ? { transform: cardTransform, '--media-aspect': mediaAspect } : { '--media-aspect': mediaAspect }" :data-top="entry.depth === 0 || undefined" @pointerdown="entry.depth === 0 && pointerDown($event)" @pointermove="entry.depth === 0 && pointerMove($event)" @pointerup="entry.depth === 0 && pointerUp($event)" @pointercancel="entry.depth === 0 && pointerCancel()">
            <div class="deck-face">
              <div class="deck-media">
                <div v-if="excerptFor(entry.group.cover)" class="deck-text-preview"><p>{{ excerptFor(entry.group.cover) }}</p></div>
                <HeldDeckImage v-else-if="previewImageUrl(entry.group.cover)" :cover="entry.group.cover" />
                <div v-else class="deck-fallback"><IconSvg :name="entry.group.cover.kind === 'note' || entry.group.cover.kind === 'text' ? 'file-text' : 'folder'" :size="32" /><span>{{ kindDisplayLabel(entry.group.cover.kind, entry.group.cover.ext) }}</span><p>{{ entry.group.displayTitle || entry.group.cover.title }}</p></div>
                <span v-if="entry.group.memberCount > 1" class="deck-group-badge">{{ entry.group.memberCount }} 项</span>
                <span v-if="entry.depth === 0 && dragTone === 'keep'" class="deck-stamp is-keep">收为资产</span>
                <span v-if="entry.depth === 0 && dragTone === 'snooze'" class="deck-stamp is-snooze">延后 3 天</span>
              </div>
              <footer v-if="entry.depth === 0" class="deck-caption"><h3>{{ entry.group.displayTitle || entry.group.cover.title || '未命名条目' }}</h3><p><span>{{ currentMount?.name || '未挂载目录' }}</span><span> · </span><time :datetime="entry.group.cover.createdAt">{{ formatDateTime(entry.group.cover.createdAt) }}</time><span v-if="currentReadOnly"> · 只读</span></p></footer>
            </div>
          </article>
        </div>
      </div>
      <div class="triage-actions" role="group" aria-label="当前卡片操作">
        <button type="button" class="btn btn-subtle" :disabled="busy || cursor === 0" @click="move(-1)"><kbd>K</kbd>上一张</button>
        <button type="button" class="btn btn-subtle triage-snooze" :aria-disabled="currentReadOnly || busy" @click="mutate('snooze')"><kbd>H</kbd>延后 3 天</button>
        <button type="button" class="btn btn-primary" :aria-disabled="currentReadOnly || busy" @click="mutate('asset')"><kbd>P</kbd>收为资产</button>
        <button type="button" class="btn btn-subtle" :disabled="busy || cursor >= items.length - 1" @click="move(1)"><kbd>J</kbd>下一张</button>
      </div>
      <footer class="triage-shortcuts"><span><kbd>Space</kbd>快速预览</span><button type="button" :disabled="!undoStack.length || busy" @click="undo"><kbd>⌘Z</kbd>撤回上一操作</button><span>左右拖拽也可整理</span></footer>
    </template>
  </section>
</template>

<style scoped>
/* Pond _stage/_deck/_card/_stamp：居中叠堆、56px 说明区与斜印章；层间只做 transform/opacity。 */
.triage-stage { flex: 1; min-width: 0; min-height: 0; padding: var(--ds-space-xl) 32px var(--ds-space-lg); display: grid; grid-template-rows: auto auto minmax(0, 1fr) auto auto; justify-items: center; gap: var(--ds-space-xl); overflow: hidden; background: var(--ds-background-primary); }
.triage-head { grid-row: 1; width: min(720px, 100%); display: flex; align-items: center; justify-content: space-between; gap: var(--ds-space-lg); }
.triage-head h2 { margin: 0; font-size: var(--ds-text-display); line-height: 1.12; letter-spacing: -0.03em; font-weight: var(--ds-weight-semibold); }
.triage-head p { margin: var(--ds-space-xs) 0 0; font-size: var(--ds-text-mini); color: var(--ds-foreground-tertiary); }
.triage-count { flex-shrink: 0; padding: var(--ds-space-xs) var(--ds-space-md); border-radius: var(--ds-radius-full); background: var(--ds-surface-primary); color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); font-variant-numeric: tabular-nums; }
.triage-error { grid-row: 2; width: min(720px, 100%); margin: 0; padding: var(--ds-space-md) var(--ds-space-lg); border: var(--ds-border-width) solid var(--ds-danger-border); border-radius: var(--ds-radius-md); color: var(--ds-danger-foreground); background: var(--ds-danger-tint); font-size: var(--ds-text-small); }
.triage-deck { grid-row: 3; width: 100%; height: 100%; min-height: 0; padding-bottom: 16px; display: grid; place-items: center; container-type: size; }
.deck-slot { grid-area: 1 / 1; width: 100%; height: 100%; min-height: 0; display: grid; place-items: center; pointer-events: none; }
.deck-card { --card-caption-height: 56px; position: relative; width: min(560px, 88cqw); height: min(calc(100% - 16px), 620px); min-height: 220px; touch-action: pan-y; user-select: none; border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-4xl); background: var(--ds-background-elevated); transform: translateY(calc(var(--deck-depth) * 12px)) scale(calc(1 - var(--deck-depth) * .055)); transform-origin: 50% 100%; opacity: calc(1 - var(--deck-depth) * .2); overflow: hidden; transition: transform var(--ds-duration-medium) var(--ds-easing-snap), opacity var(--ds-duration-fast); }
.deck-card.is-top { pointer-events: auto; cursor: grab; opacity: 1; }
.deck-card.is-top:active { cursor: grabbing; }
.deck-card.is-dragging { transition: none; }
.deck-face { width: 100%; height: 100%; display: grid; grid-template-rows: minmax(0, 1fr) auto; gap: 8px; justify-items: center; padding: 16px; }
.deck-media { position: relative; width: min(100%, calc((100cqh - 104px) * var(--media-aspect))); height: 100%; min-height: 0; border-radius: var(--ds-radius-md); background: var(--ds-surface-primary); overflow: hidden; }
.deck-image-stack, :deep(.deck-image), :deep(.deck-blurhash) { width: 100%; height: 100%; }
.deck-image-stack { position: relative; pointer-events: none; }
:deep(.deck-image) { position: relative; z-index: 1; display: block; object-fit: cover; }
:deep(.deck-blurhash) { position: absolute; inset: 0; object-fit: cover; filter: blur(12px); transform: scale(1.12); }
.deck-text-preview { height: 100%; padding: var(--ds-space-2xl); background: var(--ds-background-primary); overflow: hidden; }
.deck-text-preview p { margin: 0; color: var(--ds-foreground-primary); font-size: var(--ds-text-small); line-height: 1.6; display: -webkit-box; -webkit-line-clamp: 10; -webkit-box-orient: vertical; overflow: hidden; white-space: pre-wrap; word-break: break-word; text-align: left; }
.deck-fallback { height: 100%; padding: var(--ds-space-2xl); display: flex; flex-direction: column; align-items: center; justify-content: center; gap: var(--ds-space-lg); color: var(--ds-accent); text-align: center; }
.deck-fallback > span { font-size: var(--ds-text-small); color: var(--ds-foreground-tertiary); }
.deck-fallback > p { margin: 0; color: var(--ds-foreground-primary); font-size: var(--ds-text-heading); line-height: 1.6; display: -webkit-box; -webkit-line-clamp: 5; -webkit-box-orient: vertical; overflow: hidden; }
.deck-caption { width: 100%; min-height: var(--card-caption-height); display: flex; flex-direction: column; align-items: center; gap: var(--ds-space-xs); text-align: center; }
.deck-caption h3 { width: 100%; margin: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--ds-text-small); font-weight: var(--ds-weight-semibold); color: var(--ds-foreground-secondary); }
.deck-caption p { max-width: 100%; margin: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--ds-text-mini); color: var(--ds-foreground-tertiary); font-variant-numeric: tabular-nums; }
.deck-stamp { position: absolute; z-index: 3; top: 16px; padding: var(--ds-space-xs) 10px; border: 2px solid currentColor; border-radius: var(--ds-radius-md); background: var(--ds-background-primary); font-size: var(--ds-text-body); font-weight: var(--ds-weight-semibold); pointer-events: none; }
.deck-stamp.is-keep { left: 16px; color: var(--ds-accent); rotate: -8deg; }
.deck-stamp.is-snooze { right: 16px; color: var(--ds-orange); rotate: 8deg; }
.deck-group-badge { position: absolute; z-index: 2; right: var(--ds-space-md); bottom: var(--ds-space-md); padding: var(--ds-space-xs) var(--ds-space-md); border-radius: var(--ds-radius-full); background: var(--ds-media-background); color: var(--ds-media-foreground-primary); font-size: var(--ds-text-mini); }
.triage-actions { grid-row: 4; display: flex; align-items: center; justify-content: center; flex-wrap: wrap; gap: var(--ds-space-md); }
.triage-actions .btn { display: flex; align-items: center; gap: var(--ds-space-sm); font-size: var(--ds-text-small); }
.triage-actions .triage-snooze { color: var(--ds-orange); }
kbd { min-width: 22px; padding: 2px var(--ds-space-xs); border: var(--ds-border-width) solid var(--ds-border-strong); border-radius: var(--ds-radius-xs); background: var(--ds-background-elevated); color: var(--ds-foreground-secondary); font-family: inherit; font-size: var(--ds-text-micro); text-align: center; }
.triage-shortcuts { grid-row: 5; display: flex; align-items: center; justify-content: center; flex-wrap: wrap; gap: var(--ds-space-xl); color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); }
.triage-shortcuts > span, .triage-shortcuts > button { display: flex; align-items: center; gap: var(--ds-space-sm); }
.triage-shortcuts > button { color: var(--ds-foreground-secondary); }
.triage-empty { grid-row: 3 / -1; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: var(--ds-space-lg); padding: var(--ds-space-2xl); text-align: center; color: var(--ds-foreground-tertiary); }
.triage-empty h3 { margin: 0; color: var(--ds-foreground-primary); font-size: var(--ds-text-display); line-height: 1.12; letter-spacing: -0.03em; font-weight: var(--ds-weight-semibold); }
.triage-empty p { max-width: 360px; margin: 0; font-size: var(--ds-text-small); line-height: 1.7; }
.empty-orbit { width: 56px; height: 56px; display: grid; place-items: center; border: var(--ds-border-width) solid var(--ds-accent-border); border-radius: var(--ds-radius-full); background: var(--ds-accent-tint); color: var(--ds-accent); }
@media (prefers-reduced-motion: no-preference) { html:not([data-motion-paused='true']) .deck-stamp { animation: stamp-in var(--ds-duration-snap) var(--ds-easing-snap); } @keyframes stamp-in { from { opacity: 0; scale: .88; } } }
@media (prefers-reduced-motion: reduce) { .deck-card { transition: opacity var(--ds-duration-fast); } }
html[data-motion-paused='true'] .deck-card { transition: opacity var(--ds-duration-fast); }
@media (max-height: 660px) { .triage-stage { padding-top: var(--ds-space-lg); gap: var(--ds-space-lg); }.triage-head p, .triage-shortcuts > span:last-child { display: none; }.deck-card { min-height: 160px; }.deck-face { padding: var(--ds-space-md); gap: var(--ds-space-md); }.deck-caption { min-height: 40px; } }
@media (max-width: 680px) { .triage-stage { padding-inline: var(--ds-space-lg); }.triage-head p { display: none; }.triage-shortcuts { gap: var(--ds-space-md); }.triage-actions { gap: var(--ds-space-xs); }.triage-actions .btn { padding-inline: var(--ds-space-sm); font-size: var(--ds-text-mini); } }
</style>
