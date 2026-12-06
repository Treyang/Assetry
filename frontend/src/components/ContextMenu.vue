<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import type { CopyRefKind, ItemSummaryDTO, MountDTO, OpenAction } from '../types/ipc'
import { isMountWritable } from '../utils/format'
import IconSvg from './IconSvg.vue'

const props = defineProps<{
  open: boolean
  x: number
  y: number
  item: ItemSummaryDTO | null
  mounts: MountDTO[]
}>()

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'open-item', payload: { itemId: string; action: OpenAction }): void
  (e: 'copy-ref', payload: { itemId: string; kind: CopyRefKind }): void
  (e: 'toggle-tier', payload: { itemId: string; tier: 'asset' | 'source' }): void
  (e: 'move-to-mount', payload: { itemId: string; targetMountUid: string }): void
  (e: 'delete-item', itemId: string): void
}>()

const showMoveList = ref(false)

const writableMounts = computed(() =>
  props.mounts.filter(
    (m) => m.kind !== 'system_collections' && isMountWritable(m) && m.uid !== props.item?.mountUid,
  ),
)

const menuStyle = computed(() => {
  const menuW = 204
  const menuH = showMoveList.value ? 350 : 280
  const maxX = Math.max(8, window.innerWidth - menuW - 8)
  const maxY = Math.max(8, window.innerHeight - menuH - 8)
  return {
    left: `${Math.min(Math.max(8, props.x), maxX)}px`,
    top: `${Math.min(Math.max(8, props.y), maxY)}px`,
  }
})

function handleGlobalClick() {
  if (props.open) {
    showMoveList.value = false
    emit('close')
  }
}

function handleKeydown(ev: KeyboardEvent) {
  if (ev.key === 'Escape' && props.open) {
    ev.stopPropagation()
    showMoveList.value = false
    emit('close')
  }
}

onMounted(() => {
  window.addEventListener('pointerdown', handleGlobalClick)
  window.addEventListener('keydown', handleKeydown, true)
})

onBeforeUnmount(() => {
  window.removeEventListener('pointerdown', handleGlobalClick)
  window.removeEventListener('keydown', handleKeydown, true)
})

function act(fn: () => void) {
  showMoveList.value = false
  fn()
  emit('close')
}
</script>

<template>
  <div
    v-if="open && item"
    class="ctx-menu"
    role="menu"
    aria-label="条目操作菜单"
    :style="menuStyle"
    @pointerdown.stop
    @contextmenu.prevent
  >
    <button
      type="button"
      class="ctx-item"
      role="menuitem"
      @click="act(() => emit('open-item', { itemId: item!.id, action: 'default' }))"
    >
      <IconSvg name="external" :size="13" />
      <span>默认 App 打开</span>
      <span class="ctx-kbd">↵</span>
    </button>

    <button
      type="button"
      class="ctx-item"
      role="menuitem"
      @click="act(() => emit('open-item', { itemId: item!.id, action: 'quicklook' }))"
    >
      <IconSvg name="eye" :size="13" />
      <span>Quick Look 预览</span>
      <span class="ctx-kbd">Space</span>
    </button>

    <button
      type="button"
      class="ctx-item"
      role="menuitem"
      @click="act(() => emit('open-item', { itemId: item!.id, action: 'reveal' }))"
    >
      <IconSvg name="finder" :size="13" />
      <span>在访达中显示</span>
    </button>

    <div class="ctx-sep" role="separator" />

    <button
      type="button"
      class="ctx-item"
      role="menuitem"
      @click="act(() => emit('copy-ref', { itemId: item!.id, kind: 'path' }))"
    >
      <IconSvg name="copy" :size="13" />
      <span>复制文件路径</span>
    </button>

    <button
      type="button"
      class="ctx-item"
      role="menuitem"
      @click="act(() => emit('copy-ref', { itemId: item!.id, kind: 'markdown' }))"
    >
      <IconSvg name="link" :size="13" />
      <span>复制 Markdown 链接</span>
    </button>

    <template v-if="item.space !== 'collection'">
      <div class="ctx-sep" role="separator" />

      <button
        type="button"
        class="ctx-item"
        role="menuitem"
        @click="
          act(() =>
            emit('toggle-tier', {
              itemId: item!.id,
              tier: item!.assetTier === 'asset' ? 'source' : 'asset',
            }),
          )
        "
      >
        <IconSvg name="spark" :size="13" />
        <span>{{ item.assetTier === 'asset' ? '取消精选标记' : '标为资产（精选）' }}</span>
      </button>

      <template v-if="writableMounts.length > 0">
        <button
          type="button"
          class="ctx-item"
          role="menuitem"
          @click="showMoveList = !showMoveList"
        >
          <IconSvg name="move" :size="13" />
          <span>移动到文件夹</span>
          <IconSvg :name="showMoveList ? 'chevron-down' : 'chevron-right'" :size="11" class="ctx-kbd" />
        </button>
        <div v-if="showMoveList" class="ctx-sublist">
          <button
            v-for="m in writableMounts"
            :key="m.uid"
            type="button"
            class="ctx-item is-sub"
            role="menuitem"
            @click="act(() => emit('move-to-mount', { itemId: item!.id, targetMountUid: m.uid }))"
          >
            <IconSvg name="folder" :size="12" />
            <span class="ctx-truncate">{{ m.name }}</span>
          </button>
        </div>
      </template>
    </template>

    <div class="ctx-sep" role="separator" />

    <button
      type="button"
      class="ctx-item is-danger"
      role="menuitem"
      @click="act(() => emit('delete-item', item!.id))"
    >
      <IconSvg name="trash" :size="13" />
      <span>移入废纸篓</span>
      <span class="ctx-kbd">⌘⌫</span>
    </button>
  </div>
</template>

<style scoped>
.ctx-menu {
  position: fixed;
  z-index: 120;
  width: 204px;
  padding: 5px;
  border-radius: 10px;
  background: var(--surface);
  border: 1px solid var(--line);
  box-shadow: var(--shadow-lg);
  display: flex;
  flex-direction: column;
  gap: 1px;
}

.ctx-item {
  width: 100%;
  height: 29px;
  padding: 0 8px;
  border-radius: 6px;
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 12.5px;
  color: var(--ink);
  text-align: left;
}

.ctx-item:hover {
  background: var(--soft);
}

.ctx-item.is-sub {
  padding-left: 24px;
  font-size: 12px;
  color: var(--ink-secondary);
}

.ctx-item.is-danger {
  color: var(--danger);
}

.ctx-item.is-danger:hover {
  background: var(--danger-bg);
}

.ctx-truncate {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.ctx-kbd {
  margin-left: auto;
  font-size: 10.5px;
  color: var(--light-muted);
}

.ctx-sep {
  height: 1px;
  background: var(--line-subtle);
  margin: 4px 6px;
}

.ctx-sublist {
  display: flex;
  flex-direction: column;
  gap: 1px;
  max-height: 120px;
  overflow-y: auto;
}
</style>
