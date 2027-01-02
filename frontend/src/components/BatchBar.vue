<script setup lang="ts">
import { computed, ref } from 'vue'
import type { MountDTO } from '../types/ipc'
import { isMountWritable } from '../utils/format'
import IconSvg from './IconSvg.vue'
const props = defineProps<{ selectedCount: number; mounts: MountDTO[]; canUndoDelete: boolean; readOnly: boolean; canSetTier: boolean }>()
const emit = defineEmits<{ work: []; 'batch-add-tag': [tag: string]; 'batch-set-tier': [tier: 'asset' | 'source']; 'batch-move': [targetMountUid: string]; 'batch-delete': []; 'undo-delete': []; 'clear-selection': [] }>()
const tagOpen = ref(false), tag = ref(''), target = ref(''); const writableMounts = computed(() => props.mounts.filter((m) => m.kind !== 'system_collections' && isMountWritable(m)))
const submitTag = () => { if (tag.value.trim() && !props.readOnly) { emit('batch-add-tag', tag.value.trim().replace(/^#/, '')); tag.value = ''; tagOpen.value = false } }
</script>
<template>
  <div class="batch-bar" role="toolbar" aria-label="批量操作"><span class="batch-count"><IconSvg name="check" />已选 {{ selectedCount }} 项</span><div class="batch-actions"><form v-if="tagOpen" class="tag-form" @submit.prevent="submitTag"><input v-model="tag" aria-label="批量添加标签" placeholder="标签名" autofocus @keydown.escape.stop="tagOpen = false; tag = ''" /><button type="submit" class="btn">确定</button></form><button v-else type="button" :disabled="readOnly" @click="tagOpen = true"><IconSvg name="tag" />批量打标</button><button v-if="canSetTier && !readOnly" type="button" @click="emit('work')">整理为作品</button><button v-if="canSetTier" type="button" :disabled="readOnly" @click="emit('batch-set-tier', 'asset')"><IconSvg name="spark" />标精选</button><button v-if="canSetTier" type="button" :disabled="readOnly" @click="emit('batch-set-tier', 'source')">取消精选</button><select v-if="canSetTier && writableMounts.length" v-model="target" :disabled="readOnly" aria-label="移动到文件夹" @change="if (target) { emit('batch-move', target); target = '' }"><option value="">移动到…</option><option v-for="m in writableMounts" :key="m.uid" :value="m.uid">{{ m.name }}</option></select><button type="button" class="is-danger" :disabled="readOnly" @click="emit('batch-delete')"><IconSvg name="trash" />移入废纸篓</button><button v-if="canUndoDelete" type="button" @click="emit('undo-delete')"><IconSvg name="undo" />撤回</button></div><button type="button" class="batch-clear" @click="emit('clear-selection')">取消选择</button></div>
</template>
<style scoped>
.batch-bar { display: flex; align-items: center; gap: 12px; padding: 8px 16px; background: var(--ds-background-inverse); color: var(--ds-foreground-inverse); flex-shrink: 0; flex-wrap: wrap; border-bottom: var(--ds-border-width) solid var(--ds-border-subtle); }
.batch-count { display: flex; align-items: center; gap: 4px; font-size: var(--ds-text-small); font-weight: var(--ds-weight-medium); white-space: nowrap; font-variant-numeric: tabular-nums; }
.batch-actions { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; flex: 1; min-width: 0; }
.batch-bar button, .batch-bar select { display: inline-flex; align-items: center; gap: 4px; height: var(--ds-size-sm); min-height: var(--ds-size-sm); padding: 0 10px; border: var(--ds-border-width) solid rgba(255, 255, 255, .18); border-radius: var(--ds-radius-md); color: inherit; background: rgba(255, 255, 255, .08); font-size: var(--ds-text-mini); line-height: normal; white-space: nowrap; transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), border-color var(--ds-duration-fast) var(--ds-easing-standard), transform var(--ds-duration-release) var(--ds-easing-spring-ui); }
.batch-bar select { appearance: auto; cursor: pointer; } .batch-bar button:hover:not(:disabled), .batch-bar select:hover:not(:disabled) { background: rgba(255, 255, 255, .16); }
.batch-bar .is-danger { color: #ff9c94; border-color: rgba(255, 156, 148, .28); background: rgba(230, 36, 49, .18); } .batch-bar .is-danger:hover:not(:disabled) { background: rgba(230, 36, 49, .3); }
[data-theme='dark'] .batch-bar { background: var(--ds-background-elevated); color: var(--ds-foreground-primary); border-bottom-color: var(--ds-border-strong); box-shadow: inset 0 1px 0 rgba(255, 255, 255, .08); }
[data-theme='dark'] .batch-bar button, [data-theme='dark'] .batch-bar select { background: rgba(255, 255, 255, .07); border-color: rgba(255, 255, 255, .14); color: var(--ds-foreground-primary); }
[data-theme='dark'] .batch-bar button:hover:not(:disabled), [data-theme='dark'] .batch-bar select:hover:not(:disabled) { background: rgba(255, 255, 255, .14); }
[data-theme='dark'] .batch-bar .is-danger { background: var(--ds-danger-tint); border-color: var(--ds-danger-border); color: var(--ds-danger-foreground); } [data-theme='dark'] .batch-bar .is-danger:hover:not(:disabled) { background: rgba(230, 36, 49, .28); }
.batch-bar select option { background: var(--ds-background-elevated); color: var(--ds-foreground-primary); }
.tag-form { display: flex; gap: 4px; align-items: center; } .tag-form input { width: 120px; height: var(--ds-size-sm); padding: 0 8px; border: var(--ds-border-width) solid rgba(255, 255, 255, .28); border-radius: var(--ds-radius-md); background: rgba(255, 255, 255, .08); color: inherit; font-size: var(--ds-text-mini); }
[data-theme='dark'] .tag-form input { border-color: var(--ds-border-strong); background: var(--ds-background-primary); } .batch-clear { margin-left: auto; }
</style>
