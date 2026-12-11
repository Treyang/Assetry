<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { CopyRefKind, ItemSummaryDTO, MountDTO, OpenAction } from '../types/ipc'
import IconSvg from './IconSvg.vue'
const props = defineProps<{ open: boolean; x: number; y: number; item: ItemSummaryDTO | null; mounts: MountDTO[]; readOnly: boolean; libraryReadOnly: boolean }>()
const emit = defineEmits<{
  close: []; 'open-item': [payload: { itemId: string; action: OpenAction }]
  'copy-ref': [payload: { itemId: string; kind: CopyRefKind }]
  'toggle-tier': [payload: { itemId: string; tier: 'asset' | 'source' }]
  'move-to-mount': [payload: { itemId: string; targetMountUid: string }]
  'delete-item': [itemId: string]; 'save-to-asset': [payload: { itemId: string; targetMountUid: string }]
}>()
const showMove = ref(false)
const saveTarget = ref('')
const menuRef = ref<HTMLElement | null>(null)
const measuredStyle = ref<Record<string, string>>({})
const writableMounts = computed(() => props.mounts.filter((mount) => mount.kind !== 'system_collections' && mount.state === 'online' && mount.capability === 'read_write' && mount.uid !== props.item?.mountUid))
/** 用真实菜单尺寸夹紧视口；首帧先按保守边界定位，下一帧按实际高度修正。 */
const style = computed(() => measuredStyle.value)
function updatePosition() {
  const menu = menuRef.value
  const width = menu?.offsetWidth ?? 240
  const height = menu?.offsetHeight ?? 360
  measuredStyle.value = {
    left: `${Math.max(8, Math.min(props.x, window.innerWidth - width - 8))}px`,
    top: `${Math.max(8, Math.min(props.y, window.innerHeight - height - 8))}px`,
    '--pop-origin': `${props.x > window.innerWidth / 2 ? 'right' : 'left'} ${props.y > window.innerHeight / 2 ? 'bottom' : 'top'}`,
  }
}
watch(() => [props.open, props.x, props.y, showMove.value], async () => {
  if (!props.open) { showMove.value = false; return }
  await nextTick(); updatePosition()
  menuRef.value?.querySelector<HTMLButtonElement>('button:not(:disabled)')?.focus({ preventScroll: true })
}, { immediate: true })
function globalPointer(event: PointerEvent) { if (props.open && !(event.target as HTMLElement).closest('.ctx-menu')) emit('close') }
function keydown(event: KeyboardEvent) {
  if (!props.open) return
  if (event.key === 'Tab') { event.preventDefault(); return }
  if (event.key === 'Escape') { event.stopPropagation(); emit('close'); return }
  if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return
  const buttons = [...(menuRef.value?.querySelectorAll<HTMLButtonElement>('[role="menuitem"]:not(:disabled)') ?? [])]
  const current = buttons.indexOf(document.activeElement as HTMLButtonElement)
  const next = buttons[(current + (event.key === 'ArrowDown' ? 1 : -1) + buttons.length) % buttons.length]
  if (next) { event.preventDefault(); event.stopPropagation(); next.focus() }
}
function onWindowResize() { if (props.open) updatePosition() }
onMounted(() => { window.addEventListener('pointerdown', globalPointer); window.addEventListener('keydown', keydown, true); window.addEventListener('resize', onWindowResize) })
onBeforeUnmount(() => { window.removeEventListener('pointerdown', globalPointer); window.removeEventListener('keydown', keydown, true); window.removeEventListener('resize', onWindowResize) })
function act(callback: () => void) { if (!props.item) return; callback(); showMove.value = false; emit('close') }
</script>

<template>
  <Transition name="ctx">
  <div v-if="open && item" ref="menuRef" class="ctx-menu ds-pop" role="menu" aria-label="条目操作" :style="style" @contextmenu.prevent><button type="button" role="menuitem" @click="act(() => emit('open-item', { itemId: item!.id, action: 'default' }))"><IconSvg name="external" />默认 App 打开<kbd>↵</kbd></button><button v-if="item.mediaUrl" type="button" role="menuitem" @click="act(() => emit('open-item', { itemId: item!.id, action: 'quicklook' }))"><IconSvg name="eye" />快速预览<kbd>Space</kbd></button><button v-if="item.mediaUrl" type="button" role="menuitem" @click="act(() => emit('open-item', { itemId: item!.id, action: 'reveal' }))"><IconSvg name="finder" />在访达中显示</button><div class="ctx-sep" /><button type="button" role="menuitem" @click="act(() => emit('copy-ref', { itemId: item!.id, kind: 'path' }))"><IconSvg name="copy" />复制文件路径</button><button type="button" role="menuitem" @click="act(() => emit('copy-ref', { itemId: item!.id, kind: 'markdown' }))"><IconSvg name="link" />复制 Markdown 链接</button>
    <template v-if="item.space === 'collection'"><div class="ctx-sep" /><label class="save-ref">转存目标<select v-model="saveTarget" @pointerdown.stop><option value="" disabled>选择可写文件夹</option><option v-for="mount in writableMounts" :key="mount.uid" :value="mount.uid">{{ mount.name }}</option></select></label><button type="button" role="menuitem" :disabled="libraryReadOnly || !writableMounts.length" @click="act(() => { const target = saveTarget || writableMounts[0]?.uid; if (target) emit('save-to-asset', { itemId: item!.id, targetMountUid: target }) })"><IconSvg name="move" />转存为资产</button></template>
    <template v-else><div class="ctx-sep" /><button type="button" role="menuitem" :disabled="readOnly" @click="act(() => emit('toggle-tier', { itemId: item!.id, tier: item!.assetTier === 'asset' ? 'source' : 'asset' }))"><IconSvg name="spark" />{{ item.assetTier === 'asset' ? '取消精选标记' : '标为资产（精选）' }}</button><button v-if="writableMounts.length" type="button" role="menuitem" :disabled="readOnly" :aria-expanded="showMove" @click="showMove = !showMove"><IconSvg name="move" />移动到文件夹<IconSvg name="chevron-right" :size="12" /></button><button v-for="mount in showMove ? writableMounts : []" :key="mount.uid" type="button" role="menuitem" class="is-sub" @click="act(() => emit('move-to-mount', { itemId: item!.id, targetMountUid: mount.uid }))"><IconSvg name="folder" />{{ mount.name }}</button></template>
    <div class="ctx-sep" /><button type="button" role="menuitem" class="is-danger" :disabled="readOnly" @click="act(() => emit('delete-item', item!.id))"><IconSvg name="trash" />移入废纸篓<kbd>⌘⌫</kbd></button>
  </div>
  </Transition>
</template>

<style scoped>
.ctx-menu { position: fixed; z-index: 120; width: 240px; max-height: calc(100dvh - 16px); overflow-y: auto; padding: var(--ds-space-xs); border-radius: var(--ds-radius-2xl); overscroll-behavior: contain; background: var(--ds-background-elevated); border: var(--ds-border-width) solid var(--ds-border-subtle); box-shadow: var(--ds-shadow-menu); display: flex; flex-direction: column; gap: var(--ds-space-2xs); }.ctx-menu button { min-height: 28px; padding: var(--ds-space-xs) var(--ds-space-md); border-radius: var(--ds-radius-sm); display: flex; align-items: center; gap: var(--ds-space-md); font-size: var(--ds-text-small); color: var(--ds-foreground-primary); text-align: left; transition: background-color var(--ds-duration-fast), color var(--ds-duration-fast); }.ctx-menu button:hover:not(:disabled), .ctx-menu button:focus-visible { background: var(--ds-surface-secondary); }.ctx-menu button.is-sub { padding-left: 28px; color: var(--ds-foreground-secondary); }.ctx-menu kbd { margin-left: auto; font-size: var(--ds-text-micro); font-family: inherit; color: var(--ds-foreground-tertiary); }.ctx-sep { height: var(--ds-border-width); background: var(--ds-border-subtle); margin: var(--ds-space-xs); }.ctx-menu .is-danger { color: var(--ds-danger-foreground); }.save-ref { display: flex; flex-direction: column; gap: var(--ds-space-xs); padding: var(--ds-space-xs) var(--ds-space-md); font-size: var(--ds-text-micro); color: var(--ds-foreground-tertiary); }.save-ref select { min-width: 0; border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-sm); background: var(--ds-background-primary); color: var(--ds-foreground-primary); padding: var(--ds-space-xs); }
.ctx-enter-active { transition: opacity var(--ds-duration-modal-in) var(--ds-easing-modal-in), transform var(--ds-duration-modal-in) var(--ds-easing-modal-in); }
.ctx-leave-active { transition: opacity var(--ds-duration-modal-out) var(--ds-easing-modal-out), transform var(--ds-duration-modal-out) var(--ds-easing-modal-out); }
.ctx-enter-from { opacity: 0; transform: translateY(-4px) scale(.96); }
.ctx-leave-to { opacity: 0; transform: scale(.97); }
@media (prefers-reduced-motion: reduce) { .ctx-enter-active, .ctx-leave-active { transition: opacity var(--ds-duration-fast) ease-out; } .ctx-enter-from, .ctx-leave-to { transform: none; } }
html[data-motion-paused='true'] .ctx-enter-active, html[data-motion-paused='true'] .ctx-leave-active { transition: opacity var(--ds-duration-fast) ease-out; }
html[data-motion-paused='true'] .ctx-enter-from, html[data-motion-paused='true'] .ctx-leave-to { transform: none; }
</style>
