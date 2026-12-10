<script setup lang="ts">
import { computed, ref } from 'vue'
import type { MountDTO } from '../types/ipc'
import { isMountWritable } from '../utils/format'
import IconSvg from './IconSvg.vue'
const props = defineProps<{ selectedCount: number; mounts: MountDTO[]; canUndoDelete: boolean; readOnly: boolean; canSetTier: boolean }>()
const emit = defineEmits<{
  'batch-add-tag': [tag: string]; 'batch-set-tier': [tier: 'asset' | 'source']
  'batch-move': [targetMountUid: string]; 'batch-delete': []; 'undo-delete': []; 'clear-selection': []
}>()
const tagOpen = ref(false)
const tag = ref('')
const target = ref('')
const writableMounts = computed(() => props.mounts.filter((mount) => mount.kind !== 'system_collections' && isMountWritable(mount)))
function submitTag() { if (tag.value.trim() && !props.readOnly) { emit('batch-add-tag', tag.value.trim().replace(/^#/, '')); tag.value = ''; tagOpen.value = false } }
</script>

<template>
  <div class="batch-bar" role="toolbar" aria-label="批量操作"><span class="batch-count"><IconSvg name="check" />已选 {{ selectedCount }} 项</span><div class="batch-actions"><form v-if="tagOpen" class="tag-form" @submit.prevent="submitTag"><input v-model="tag" aria-label="批量添加标签" placeholder="标签名" autofocus /><button type="submit" class="btn">确定</button></form><button v-else type="button" :disabled="readOnly" @click="tagOpen = true"><IconSvg name="tag" />批量打标</button><button v-if="canSetTier" type="button" :disabled="readOnly" @click="emit('batch-set-tier', 'asset')"><IconSvg name="spark" />标精选</button><button v-if="canSetTier" type="button" :disabled="readOnly" @click="emit('batch-set-tier', 'source')">取消精选</button><select v-if="canSetTier && writableMounts.length" v-model="target" :disabled="readOnly" aria-label="移动到文件夹" @change="if (target) { emit('batch-move', target); target = '' }"><option value="">移动到…</option><option v-for="mount in writableMounts" :key="mount.uid" :value="mount.uid">{{ mount.name }}</option></select><button type="button" class="is-danger" :disabled="readOnly" @click="emit('batch-delete')"><IconSvg name="trash" />移入废纸篓</button><button v-if="canUndoDelete" type="button" @click="emit('undo-delete')"><IconSvg name="undo" />撤回</button></div><button type="button" class="batch-clear" @click="emit('clear-selection')">取消选择</button></div>
</template>

<style scoped>
.batch-bar { display: flex; align-items: center; gap: 12px; padding: 8px 16px; background: var(--ds-background-inverse); color: var(--ds-foreground-inverse); flex-shrink: 0; flex-wrap: wrap; border-bottom: var(--ds-border-width) solid var(--ds-border-subtle); }.batch-count { display: flex; align-items: center; gap: 4px; font-size: var(--ds-text-small); white-space: nowrap; font-variant-numeric: tabular-nums; }.batch-actions { display: flex; align-items: center; gap: 4px; flex-wrap: wrap; flex: 1; min-width: 0; }.batch-bar button, .batch-bar select { display: inline-flex; align-items: center; gap: 4px; min-height: var(--ds-size-sm); padding: 4px 8px; border: var(--ds-border-width) solid #ffffff1a; border-radius: var(--ds-radius-md); color: inherit; background: #ffffff0d; font-size: var(--ds-text-mini); white-space: nowrap; transition: background-color var(--ds-duration-fast) var(--ds-easing-standard); }.batch-bar button:hover:not(:disabled) { background: #ffffff1c; }.batch-bar .is-danger { color: #ffd5ce; }.batch-bar select option { background: var(--ds-background-elevated); color: var(--ds-foreground-primary); }.tag-form { display: flex; gap: 4px; }.tag-form input { width: 120px; padding: 4px 8px; border: var(--ds-border-width) solid #ffffff33; border-radius: var(--ds-radius-md); background: #ffffff0d; color: inherit; font-size: var(--ds-text-mini); }.batch-clear { margin-left: auto; }
</style>
