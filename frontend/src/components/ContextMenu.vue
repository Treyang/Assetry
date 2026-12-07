<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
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
const writableMounts = computed(() => props.mounts.filter((mount) => mount.kind !== 'system_collections' && mount.state === 'online' && mount.capability === 'read_write' && mount.uid !== props.item?.mountUid))
const style = computed(() => ({ left: `${Math.max(8, Math.min(props.x, window.innerWidth - 228))}px`, top: `${Math.max(8, Math.min(props.y, window.innerHeight - (showMove.value ? 480 : 360)))}px` }))
function globalPointer(event: PointerEvent) { if (props.open && !(event.target as HTMLElement).closest('.ctx-menu')) emit('close') }
function keydown(event: KeyboardEvent) { if (event.key === 'Escape' && props.open) { event.stopPropagation(); emit('close') } }
onMounted(() => { window.addEventListener('pointerdown', globalPointer); window.addEventListener('keydown', keydown, true) })
onBeforeUnmount(() => { window.removeEventListener('pointerdown', globalPointer); window.removeEventListener('keydown', keydown, true) })
function act(callback: () => void) { if (!props.item) return; callback(); showMove.value = false; emit('close') }
</script>

<template>
  <div v-if="open && item" class="ctx-menu" role="menu" aria-label="条目操作" :style="style" @contextmenu.prevent><button type="button" role="menuitem" @click="act(() => emit('open-item', { itemId: item!.id, action: 'default' }))"><IconSvg name="external" />默认 App 打开<kbd>↵</kbd></button><button v-if="item.mediaUrl" type="button" role="menuitem" @click="act(() => emit('open-item', { itemId: item!.id, action: 'quicklook' }))"><IconSvg name="eye" />Quick Look<kbd>Space</kbd></button><button v-if="item.mediaUrl" type="button" role="menuitem" @click="act(() => emit('open-item', { itemId: item!.id, action: 'reveal' }))"><IconSvg name="finder" />在访达中显示</button><div class="ctx-sep" /><button type="button" role="menuitem" @click="act(() => emit('copy-ref', { itemId: item!.id, kind: 'path' }))"><IconSvg name="copy" />复制文件路径</button><button type="button" role="menuitem" @click="act(() => emit('copy-ref', { itemId: item!.id, kind: 'markdown' }))"><IconSvg name="link" />复制 Markdown 链接</button>
    <template v-if="item.space === 'collection'"><div class="ctx-sep" /><label class="save-ref">转存目标<select v-model="saveTarget" @pointerdown.stop><option value="" disabled>选择可写文件夹</option><option v-for="mount in writableMounts" :key="mount.uid" :value="mount.uid">{{ mount.name }}</option></select></label><button type="button" role="menuitem" :disabled="libraryReadOnly || !writableMounts.length" @click="act(() => { const target = saveTarget || writableMounts[0]?.uid; if (target) emit('save-to-asset', { itemId: item!.id, targetMountUid: target }) })"><IconSvg name="move" />转存为资产</button></template>
    <template v-else><div class="ctx-sep" /><button type="button" role="menuitem" :disabled="readOnly" @click="act(() => emit('toggle-tier', { itemId: item!.id, tier: item!.assetTier === 'asset' ? 'source' : 'asset' }))"><IconSvg name="spark" />{{ item.assetTier === 'asset' ? '取消精选标记' : '标为资产（精选）' }}</button><button v-if="writableMounts.length" type="button" role="menuitem" :disabled="readOnly" :aria-expanded="showMove" @click="showMove = !showMove"><IconSvg name="move" />移动到文件夹<IconSvg name="chevron-right" :size="12" /></button><button v-for="mount in showMove ? writableMounts : []" :key="mount.uid" type="button" role="menuitem" class="is-sub" @click="act(() => emit('move-to-mount', { itemId: item!.id, targetMountUid: mount.uid }))"><IconSvg name="folder" />{{ mount.name }}</button></template>
    <div class="ctx-sep" /><button type="button" role="menuitem" class="is-danger" :disabled="readOnly" @click="act(() => emit('delete-item', item!.id))"><IconSvg name="trash" />移入废纸篓<kbd>⌘⌫</kbd></button>
  </div>
</template>

<style scoped>
.ctx-menu { position: fixed; z-index: 120; width: 220px; padding: 4px; border-radius: 12px; background: var(--surface); border: 1px solid var(--line); box-shadow: var(--shadow-lg); display: flex; flex-direction: column; gap: 2px; animation: none; }.ctx-menu button { min-height: 28px; padding: 4px 8px; border-radius: 8px; display: flex; align-items: center; gap: 8px; font-size: 11px; color: var(--ink); text-align: left; }.ctx-menu button:hover:not(:disabled) { background: var(--soft); }.ctx-menu button.is-sub { padding-left: 28px; color: var(--muted); }.ctx-menu kbd { margin-left: auto; font-size: 9px; font-family: inherit; color: var(--muted); }.ctx-sep { height: 1px; background: var(--line-subtle); margin: 4px; }.ctx-menu .is-danger { color: var(--danger); }.save-ref { display: flex; flex-direction: column; gap: 4px; padding: 4px 8px; font-size: 9px; color: var(--muted); }.save-ref select { min-width: 0; border: 1px solid var(--line); border-radius: 8px; background: var(--paper); color: var(--ink); padding: 4px; }
@media (prefers-reduced-motion: no-preference) { .ctx-menu { animation: menu-in 160ms var(--ease-out); transform-origin: top left; } @keyframes menu-in { from { opacity: 0; transform: translateY(-4px) scale(.98); } } }
</style>
