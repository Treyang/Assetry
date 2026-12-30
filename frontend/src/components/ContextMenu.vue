<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { CopyRefKind, ItemSummaryDTO, MountDTO, OpenAction } from '../types/ipc'
import { computeSubmenuPosition, isMovingTowardSubmenu, SUBMENU_CLOSE_DELAY_MS, SUBMENU_OPEN_DELAY_MS, type Point } from '../utils/menuSafeTriangle'
import { isScreenshotItem } from '../utils/format'
import IconSvg from './IconSvg.vue'
type SubmenuKind = '' | 'move' | 'save'
const props = defineProps<{ open: boolean; x: number; y: number; item: ItemSummaryDTO | null; mounts: MountDTO[]; readOnly: boolean; libraryReadOnly: boolean }>()
const emit = defineEmits<{
  close: []; 'open-item': [payload: { itemId: string; action: OpenAction }]; 'copy-ref': [payload: { itemId: string; kind: CopyRefKind }]
  'toggle-tier': [payload: { itemId: string; tier: 'asset' | 'source' }]; 'move-to-mount': [payload: { itemId: string; targetMountUid: string }]
  'delete-item': [itemId: string]; 'save-to-asset': [payload: { itemId: string; targetMountUid: string }]
}>()
const activeSubmenu = ref<SubmenuKind>(''), menuRef = ref<HTMLElement | null>(null), submenuRef = ref<HTMLElement | null>(null)
const moveTriggerRef = ref<HTMLButtonElement | null>(null), saveTriggerRef = ref<HTMLButtonElement | null>(null)
const style = ref<Record<string, string>>({}), submenuStyle = ref<Record<string, string>>({}), submenuSide = ref<'right' | 'left'>('right')
let openTimer = 0, closeTimer = 0, lastPointer: Point | null = null, submenuAnchor: Point | null = null
const writableMounts = computed(() => props.mounts.filter((m) => m.kind !== 'system_collections' && m.state === 'online' && m.capability === 'read_write' && m.uid !== props.item?.mountUid))
const clearTimers = () => { window.clearTimeout(openTimer); window.clearTimeout(closeTimer); openTimer = 0; closeTimer = 0 }
function updatePosition() {
  const w = menuRef.value?.offsetWidth ?? 240, h = menuRef.value?.offsetHeight ?? 360
  style.value = { left: `${Math.max(8, Math.min(props.x, window.innerWidth - w - 8))}px`, top: `${Math.max(8, Math.min(props.y, window.innerHeight - h - 8))}px`, '--pop-origin': `${props.x > window.innerWidth / 2 ? 'right' : 'left'} ${props.y > window.innerHeight / 2 ? 'bottom' : 'top'}` }
}
async function positionSubmenu(kind: SubmenuKind) {
  if (!kind) return; await nextTick()
  const trigger = kind === 'move' ? moveTriggerRef.value : saveTriggerRef.value, panel = submenuRef.value; if (!trigger || !panel) return
  const r = trigger.getBoundingClientRect()
  const pos = computeSubmenuPosition({ left: r.left, top: r.top, right: r.right, bottom: r.bottom }, { width: panel.offsetWidth || 200, height: panel.offsetHeight || 160 }, { width: window.innerWidth, height: window.innerHeight })
  submenuSide.value = pos.side; submenuStyle.value = { left: `${pos.left}px`, top: `${pos.top}px`, '--pop-origin': `${pos.side === 'right' ? 'left' : 'right'} top` }
}
function openSubmenuNow(kind: SubmenuKind, focusFirst = false) {
  clearTimers(); activeSubmenu.value = kind
  void positionSubmenu(kind).then(() => { if (focusFirst) submenuRef.value?.querySelector<HTMLButtonElement>('[role="menuitem"]:not(:disabled)')?.focus({ preventScroll: true }) })
}
const closeSubmenuNow = () => { clearTimers(); activeSubmenu.value = ''; submenuAnchor = null }
function scheduleOpenSubmenu(kind: SubmenuKind) {
  window.clearTimeout(closeTimer); if (activeSubmenu.value === kind) return
  window.clearTimeout(openTimer); openTimer = window.setTimeout(() => openSubmenuNow(kind), SUBMENU_OPEN_DELAY_MS)
}
function scheduleCloseSubmenu() { clearTimers(); closeTimer = window.setTimeout(() => { activeSubmenu.value = ''; submenuAnchor = null }, SUBMENU_CLOSE_DELAY_MS) }
function onMenuPointerMove(e: PointerEvent) {
  const cur: Point = { x: e.clientX, y: e.clientY }
  if (activeSubmenu.value && submenuRef.value) {
    const r = submenuRef.value.getBoundingClientRect()
    if (isMovingTowardSubmenu(cur, submenuAnchor ?? lastPointer, { left: r.left, top: r.top, right: r.right, bottom: r.bottom }, submenuSide.value)) {
      window.clearTimeout(closeTimer)
      closeTimer = window.setTimeout(() => { if (!submenuRef.value?.matches(':hover') && !moveTriggerRef.value?.matches(':hover') && !saveTriggerRef.value?.matches(':hover')) { activeSubmenu.value = ''; submenuAnchor = null } }, SUBMENU_CLOSE_DELAY_MS)
    }
  }
  lastPointer = cur
}
const onPrimaryItemEnter = (e: PointerEvent) => {
  window.clearTimeout(openTimer); if (!activeSubmenu.value) return
  if (submenuRef.value) { const r = submenuRef.value.getBoundingClientRect(); isMovingTowardSubmenu({ x: e.clientX, y: e.clientY }, submenuAnchor ?? lastPointer, { left: r.left, top: r.top, right: r.right, bottom: r.bottom }, submenuSide.value) }
  scheduleCloseSubmenu()
}
const onSubmenuTriggerLeave = (e: PointerEvent) => { submenuAnchor = { x: e.clientX, y: e.clientY }; scheduleCloseSubmenu() }
const onSubmenuEnter = () => { window.clearTimeout(closeTimer) }
watch(() => [props.open, props.x, props.y], async () => {
  closeSubmenuNow(); if (!props.open) return
  await nextTick(); updatePosition(); menuRef.value?.querySelector<HTMLButtonElement>('[role="menuitem"]:not(:disabled)')?.focus({ preventScroll: true })
}, { immediate: true })
const globalPointer = (e: PointerEvent) => { const t = e.target as HTMLElement; if (props.open && !t.closest('.ctx-menu') && !t.closest('.ctx-submenu')) emit('close') }
function keydown(e: KeyboardEvent) {
  if (!props.open) return
  if (e.key === 'Tab') { e.preventDefault(); return }
  if (e.key === 'Escape' || (e.key === 'ArrowLeft' && activeSubmenu.value)) {
    if (e.key === 'Escape') e.stopPropagation(); else e.preventDefault()
    if (activeSubmenu.value) { const prev = activeSubmenu.value; closeSubmenuNow(); (prev === 'move' ? moveTriggerRef.value : saveTriggerRef.value)?.focus(); return }
    emit('close'); return
  }
  if (e.key === 'ArrowRight' && writableMounts.value.length) {
    if (document.activeElement === moveTriggerRef.value) { e.preventDefault(); openSubmenuNow('move', true); return }
    if (document.activeElement === saveTriggerRef.value) { e.preventDefault(); openSubmenuNow('save', true); return }
  }
  if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return
  const c = (document.activeElement as HTMLElement | null)?.closest('.ctx-submenu') ? submenuRef.value : menuRef.value
  const btns = [...(c?.querySelectorAll<HTMLButtonElement>('[role="menuitem"]:not(:disabled)') ?? [])]
  const next = btns[(btns.indexOf(document.activeElement as HTMLButtonElement) + (e.key === 'ArrowDown' ? 1 : -1) + btns.length) % btns.length]
  if (next) { e.preventDefault(); e.stopPropagation(); next.focus() }
}
const onWindowResize = () => { if (props.open) { updatePosition(); if (activeSubmenu.value) void positionSubmenu(activeSubmenu.value) } }
onMounted(() => { window.addEventListener('pointerdown', globalPointer); window.addEventListener('keydown', keydown, true); window.addEventListener('resize', onWindowResize) })
onBeforeUnmount(() => { clearTimers(); window.removeEventListener('pointerdown', globalPointer); window.removeEventListener('keydown', keydown, true); window.removeEventListener('resize', onWindowResize) })
const act = (cb: () => void) => { if (!props.item) return; cb(); closeSubmenuNow(); emit('close') }
</script>
<template>
  <Transition name="ctx">
    <div v-if="open && item" ref="menuRef" class="ctx-menu ds-pop" role="menu" aria-label="条目操作" :style="style" @pointermove="onMenuPointerMove" @contextmenu.prevent>
      <div class="ctx-group"><button type="button" role="menuitem" @pointerenter="onPrimaryItemEnter" @click="act(() => emit('open-item', { itemId: item!.id, action: 'default' }))"><IconSvg name="external" />默认 App 打开<kbd>↵</kbd></button><button v-if="item.mediaUrl" type="button" role="menuitem" @pointerenter="onPrimaryItemEnter" @click="act(() => emit('open-item', { itemId: item!.id, action: 'quicklook' }))"><IconSvg name="eye" />快速预览<kbd>Space</kbd></button><button v-if="item.mediaUrl" type="button" role="menuitem" @pointerenter="onPrimaryItemEnter" @click="act(() => emit('open-item', { itemId: item!.id, action: 'reveal' }))"><IconSvg name="finder" />在访达中显示</button></div>
      <div class="ctx-group"><button type="button" role="menuitem" @pointerenter="onPrimaryItemEnter" @click="act(() => emit('copy-ref', { itemId: item!.id, kind: 'path' }))"><IconSvg name="copy" />{{ item.kind === 'link' || !item.mountUid && item.kind === 'note' ? '复制链接' : '复制文件路径' }}</button><button type="button" role="menuitem" @pointerenter="onPrimaryItemEnter" @click="act(() => emit('copy-ref', { itemId: item!.id, kind: 'markdown' }))"><IconSvg name="link" />复制 Markdown 链接</button></div>
      <div v-if="item.space === 'collection'" class="ctx-group"><button ref="saveTriggerRef" type="button" role="menuitem" aria-haspopup="menu" :aria-expanded="activeSubmenu === 'save'" :disabled="libraryReadOnly || !writableMounts.length" @pointerenter="scheduleOpenSubmenu('save')" @pointerleave="onSubmenuTriggerLeave" @click="openSubmenuNow(activeSubmenu === 'save' ? '' : 'save', true)"><IconSvg name="move" />转存为资产<IconSvg class="ctx-chevron" name="chevron-right" /></button></div>
      <div v-else class="ctx-group"><button v-if="!isScreenshotItem(item, mounts)" type="button" role="menuitem" :disabled="readOnly" @pointerenter="onPrimaryItemEnter" @click="act(() => emit('toggle-tier', { itemId: item!.id, tier: item!.assetTier === 'asset' ? 'source' : 'asset' }))"><IconSvg name="spark" />{{ item.assetTier === 'asset' ? '取消精选' : '标为精选' }}</button><button v-if="writableMounts.length && item.mountUid && item.kind !== 'link' && item.kind !== 'note'" ref="moveTriggerRef" type="button" role="menuitem" aria-haspopup="menu" :aria-expanded="activeSubmenu === 'move'" :disabled="readOnly" @pointerenter="scheduleOpenSubmenu('move')" @pointerleave="onSubmenuTriggerLeave" @click="openSubmenuNow(activeSubmenu === 'move' ? '' : 'move', true)"><IconSvg name="move" />移动到文件夹<IconSvg class="ctx-chevron" name="chevron-right" /></button></div>
      <div class="ctx-group"><button type="button" role="menuitem" class="is-danger" :disabled="readOnly" @pointerenter="onPrimaryItemEnter" @click="act(() => emit('delete-item', item!.id))"><IconSvg name="trash" />移入废纸篓<kbd>⌘⌫</kbd></button></div>
    </div>
  </Transition>
  <Transition name="ctx">
    <div v-if="open && item && activeSubmenu && writableMounts.length" ref="submenuRef" class="ctx-submenu ds-pop" role="menu" :aria-label="activeSubmenu === 'move' ? '移动到文件夹' : '转存目标文件夹'" :style="submenuStyle" @pointerenter="onSubmenuEnter" @pointerleave="scheduleCloseSubmenu" @contextmenu.prevent><button v-for="m in writableMounts" :key="m.uid" type="button" role="menuitem" @click="act(() => activeSubmenu === 'move' ? emit('move-to-mount', { itemId: item!.id, targetMountUid: m.uid }) : emit('save-to-asset', { itemId: item!.id, targetMountUid: m.uid }))"><IconSvg name="folder" /><span>{{ m.name }}</span></button></div>
  </Transition>
</template>
<style scoped>
.ctx-menu, .ctx-submenu { position: fixed; z-index: 120; width: 248px; max-height: calc(100dvh - 16px); overflow-y: auto; padding: var(--ds-space-sm); border-radius: var(--ds-radius-xl); overscroll-behavior: contain; background: var(--ds-background-elevated); border: var(--ds-border-width) solid var(--ds-border-subtle); box-shadow: var(--ds-shadow-menu); display: flex; flex-direction: column; gap: var(--ds-space-sm); }
.ctx-submenu { z-index: 124; width: 224px; gap: var(--ds-space-xs); } .ctx-group { display: flex; flex-direction: column; gap: var(--ds-space-xs); }
.ctx-group + .ctx-group { padding-top: var(--ds-space-xs); border-top: var(--ds-border-width) solid var(--ds-border-subtle); }
.ctx-menu button, .ctx-submenu button { width: 100%; min-height: 36px; padding: var(--ds-space-xs) var(--ds-space-sm); border-radius: var(--ds-radius-md); display: flex; align-items: center; justify-content: flex-start; gap: var(--ds-space-sm); font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-small); color: var(--ds-foreground-primary); text-align: left; transition: background-color var(--ds-duration-fast), color var(--ds-duration-fast); }
.ctx-menu button:hover:not(:disabled), .ctx-menu button:focus-visible, .ctx-submenu button:hover:not(:disabled), .ctx-submenu button:focus-visible { background: var(--ds-surface-secondary); }
.ctx-submenu button > span:not(.icon-svg) { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.ctx-chevron { margin-left: auto; color: var(--ds-foreground-tertiary); } .ctx-menu kbd { margin-left: auto; font-size: var(--ds-text-micro); font-family: inherit; color: var(--ds-foreground-tertiary); }
.ctx-menu .is-danger { color: var(--ds-danger-foreground); } .ctx-menu .is-danger:hover:not(:disabled), .ctx-menu .is-danger:focus-visible { background: var(--ds-danger-tint); color: var(--ds-danger-foreground); }
.ctx-enter-active { transition: opacity var(--ds-duration-modal-in) var(--ds-easing-modal-in), transform var(--ds-duration-modal-in) var(--ds-easing-modal-in); }
.ctx-leave-active { transition: opacity var(--ds-duration-modal-out) var(--ds-easing-modal-out), transform var(--ds-duration-modal-out) var(--ds-easing-modal-out); }
.ctx-enter-from { opacity: 0; transform: translateY(-4px) scale(.96); } .ctx-leave-to { opacity: 0; transform: scale(.97); }
@media (prefers-reduced-motion: reduce) { .ctx-enter-active, .ctx-leave-active { transition: opacity var(--ds-duration-fast) ease-out; } .ctx-enter-from, .ctx-leave-to { transform: none; } }
html[data-motion-paused='true'] .ctx-enter-active, html[data-motion-paused='true'] .ctx-leave-active { transition: opacity var(--ds-duration-fast) ease-out; }
html[data-motion-paused='true'] .ctx-enter-from, html[data-motion-paused='true'] .ctx-leave-to { transform: none; }
</style>
