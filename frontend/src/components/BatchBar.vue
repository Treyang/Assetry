<script setup lang="ts">
import { computed, ref } from 'vue'
import type { MountDTO } from '../types/ipc'
import { isMountWritable } from '../utils/format'
import IconSvg from './IconSvg.vue'

const props = defineProps<{
  selectedCount: number
  mounts: MountDTO[]
  canUndoDelete: boolean
}>()

const emit = defineEmits<{
  (e: 'batch-add-tag', tag: string): void
  (e: 'batch-set-tier', tier: 'asset' | 'source'): void
  (e: 'batch-move', targetMountUid: string): void
  (e: 'batch-delete'): void
  (e: 'undo-delete'): void
  (e: 'clear-selection'): void
}>()

const tagInputOpen = ref(false)
const tagDraft = ref('')
const moveTargetUid = ref('')

const writableMounts = computed(() =>
  props.mounts.filter((m) => m.kind !== 'system_collections' && isMountWritable(m)),
)

function submitTag() {
  const cleaned = tagDraft.value.trim().replace(/^#/, '')
  if (!cleaned) return
  emit('batch-add-tag', cleaned)
  tagDraft.value = ''
  tagInputOpen.value = false
}

function handleMoveChange(ev: Event) {
  const uid = (ev.target as HTMLSelectElement).value
  if (!uid) return
  emit('batch-move', uid)
  moveTargetUid.value = ''
}
</script>

<template>
  <div class="batch-bar" role="toolbar" aria-label="批量操作">
    <div class="batch-count">
      <IconSvg name="check" :size="13" />
      <span>已选 {{ selectedCount }} 项</span>
    </div>

    <div class="batch-actions">
      <div v-if="tagInputOpen" class="tag-inline-form">
        <input
          v-model="tagDraft"
          type="text"
          class="tag-inline-input"
          placeholder="输入标签名回车"
          autofocus
          @keydown.enter.prevent="submitTag"
          @keydown.esc.stop="tagInputOpen = false"
        />
        <button type="button" class="batch-btn is-accent" @click="submitTag">确定</button>
      </div>
      <button v-else type="button" class="batch-btn" @click="tagInputOpen = true">
        <IconSvg name="tag" :size="13" />
        <span>批量打标</span>
      </button>

      <button type="button" class="batch-btn" @click="emit('batch-set-tier', 'asset')">
        <IconSvg name="spark" :size="13" />
        <span>标精选</span>
      </button>

      <button type="button" class="batch-btn" @click="emit('batch-set-tier', 'source')">
        <span>取消精选</span>
      </button>

      <div v-if="writableMounts.length > 0" class="move-select-wrap">
        <IconSvg name="move" :size="13" />
        <select
          v-model="moveTargetUid"
          class="move-select"
          aria-label="移动到文件夹"
          @change="handleMoveChange"
        >
          <option value="">移动到…</option>
          <option v-for="m in writableMounts" :key="m.uid" :value="m.uid">
            {{ m.name }}
          </option>
        </select>
      </div>

      <button type="button" class="batch-btn is-danger" @click="emit('batch-delete')">
        <IconSvg name="trash" :size="13" />
        <span>移入废纸篓</span>
      </button>

      <button
        v-if="canUndoDelete"
        type="button"
        class="batch-btn"
        title="撤回最近一次删除 (⌘Z)"
        @click="emit('undo-delete')"
      >
        <IconSvg name="undo" :size="13" />
        <span>撤回</span>
      </button>
    </div>

    <button
      type="button"
      class="batch-clear"
      title="取消选择 (Esc)"
      @click="emit('clear-selection')"
    >
      取消选择
    </button>
  </div>
</template>

<style scoped>
.batch-bar {
  flex-shrink: 0;
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 7px 16px;
  background: var(--ink);
  color: var(--toast-fg);
  border-bottom: 1px solid rgba(255, 255, 255, 0.08);
  flex-wrap: wrap;
}

.batch-count {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-size: 12.5px;
  font-weight: 560;
  color: #f3c4ae;
  flex-shrink: 0;
}

.batch-actions {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
  flex: 1;
}

.batch-btn {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 26px;
  padding: 0 9px;
  border-radius: 6px;
  background: rgba(255, 255, 255, 0.1);
  color: var(--toast-fg);
  font-size: 12px;
  transition: background-color 120ms;
}

.batch-btn:hover {
  background: rgba(255, 255, 255, 0.18);
}

.batch-btn.is-accent {
  background: var(--accent);
}

.batch-btn.is-danger {
  background: rgba(196, 78, 61, 0.32);
  color: #ffd5ce;
}

.batch-btn.is-danger:hover {
  background: rgba(196, 78, 61, 0.5);
}

.tag-inline-form {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.tag-inline-input {
  height: 26px;
  width: 132px;
  padding: 0 8px;
  border-radius: 6px;
  border: 1px solid rgba(255, 255, 255, 0.25);
  background: rgba(255, 255, 255, 0.12);
  color: var(--toast-fg);
  font-size: 12px;
}

.tag-inline-input::placeholder {
  color: rgba(248, 245, 237, 0.55);
}

.move-select-wrap {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 26px;
  padding: 0 8px;
  border-radius: 6px;
  background: rgba(255, 255, 255, 0.1);
  font-size: 12px;
}

.move-select {
  border: 0;
  background: transparent;
  color: var(--toast-fg);
  font-size: 12px;
  cursor: pointer;
  outline: none;
}

.move-select option {
  color: var(--ink);
  background: var(--surface);
}

.batch-clear {
  margin-left: auto;
  font-size: 12px;
  color: rgba(248, 245, 237, 0.72);
  padding: 4px 8px;
  border-radius: 5px;
}

.batch-clear:hover {
  background: rgba(255, 255, 255, 0.12);
  color: var(--toast-fg);
}
</style>
