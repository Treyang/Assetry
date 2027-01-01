<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { TagMode, TagCountDTO, ScreenshotCleanupRuleDTO } from '../types/ipc'
import { useNativeDialog } from '../utils/dialog'
import { formatCleanupRuleLabel } from '../utils/screenshotCleanup'
import IconSvg from './IconSvg.vue'

const props = defineProps<{
  tagMode: '' | TagMode
  tags?: TagCountDTO[]
  aliases?: string[]
  tagInitial: string
  ruleMode: '' | 'create' | 'edit'
  ruleInitial: ScreenshotCleanupRuleDTO | null
  libraryReadOnly: boolean
}>()

const emit = defineEmits<{
  'close-tag': []
  'submit-tag': [payload: { mode: TagMode; oldName: string; name: string }]
  'close-rule': []
  'submit-rule': [rule: ScreenshotCleanupRuleDTO]
}>()

const tagDlg = useNativeDialog(() => props.tagMode !== '')
const ruleDlg = useNativeDialog(() => props.ruleMode !== '')
const tagName = ref('')
const titles = { create: '新建标签', rename: '重命名标签', merge: '合并标签', aliases: '编辑别名', delete: '删除标签', save: '保存搜索' }
const canSubmit = computed(() => (!props.libraryReadOnly || props.tagMode === 'save') &&
  (props.tagMode === 'delete' || props.tagMode === 'aliases' || Boolean(tagName.value.trim())))
const ruleValue = ref(3), ruleUnit = ref<'month' | 'day'>('month')
const normalizedRuleValue = computed(() => Math.max(1, Math.min(ruleUnit.value === 'day' ? 3650 : 120, Math.round(Number(ruleValue.value) || 1))))
const computedRuleLabel = computed(() => formatCleanupRuleLabel(normalizedRuleValue.value, ruleUnit.value))

watch(() => [props.tagMode, props.tagInitial] as const, ([mode, init]) => {
  if (mode) tagName.value = mode === 'rename' ? init : mode === 'aliases' ? (props.aliases ?? []).join('，') : ''
}, { immediate: true })

watch(() => [props.ruleMode, props.ruleInitial] as const, ([mode, init]) => {
  if (!mode) return
  if (mode === 'edit' && init) {
    ruleValue.value = init.value; ruleUnit.value = init.unit
  } else {
    ruleValue.value = 30; ruleUnit.value = 'day'
  }
}, { immediate: true })

function submitTag() {
  if (!props.tagMode || !canSubmit.value) return
  const clean = tagName.value.trim()
  emit('submit-tag', { mode: props.tagMode, oldName: props.tagInitial, name: clean })
}

function submitRule() {
  if (!props.ruleMode || props.libraryReadOnly) return
  const val = normalizedRuleValue.value
  const label = computedRuleLabel.value
  const id = props.ruleMode === 'edit' && props.ruleInitial?.id ? props.ruleInitial.id : `rule-${Date.now()}`
  emit('submit-rule', { id, label, value: val, unit: ruleUnit.value })
}
</script>

<template>
  <dialog :ref="tagDlg.dialogRef" class="assetry-dialog compact-dlg" aria-labelledby="tag-dlg-title" closedby="any" @close="emit('close-tag')" @pointerdown="tagDlg.outsideDown" @pointerup="tagDlg.outsideUp">
    <header class="dlg-head">
      <h1 id="tag-dlg-title">{{ tagMode && titles[tagMode] }}</h1>
      <button type="button" class="icon-btn" aria-label="关闭" data-tooltip="关闭" @click="emit('close-tag')"><IconSvg name="close" /></button>
    </header>
    <form class="dlg-body" @submit.prevent="submitTag">
      <p v-if="tagMode === 'delete'">从 {{ tags?.find(t => t.tag === tagInitial)?.count ?? 0 }} 项素材移除「{{ tagInitial }}」？保留原文件，可撤回最近一次删除。</p>
      <label v-else-if="tagMode === 'merge'">将「{{ tagInitial }}」合并到
        <select v-model="tagName" required autofocus><option disabled value="">选择已有标签</option><option v-for="t in tags?.filter(t => t.tag !== tagInitial)" :key="t.tag" :value="t.tag">{{ t.tag }}</option></select>
      </label>
      <label v-else-if="tagMode === 'aliases'">「{{ tagInitial }}」的别名<input v-model="tagName" autofocus placeholder="用逗号分隔，留空清除" /></label>
      <label v-else>名称<input v-model="tagName" autofocus required :maxlength="tagMode === 'save' ? 40 : 32" /></label>
      <footer class="dlg-foot">
        <button type="button" class="btn btn-subtle" @click="emit('close-tag')">取消</button>
        <button type="submit" class="btn btn-primary" :disabled="!canSubmit">{{ tagMode === 'delete' ? '确认删除' : tagMode === 'merge' ? '确认合并' : tagMode === 'create' ? '创建' : '保存' }}</button>
      </footer>
    </form>
  </dialog>

  <dialog :ref="ruleDlg.dialogRef" class="assetry-dialog compact-dlg" aria-labelledby="rule-dlg-title" closedby="any" @close="emit('close-rule')" @pointerdown="ruleDlg.outsideDown" @pointerup="ruleDlg.outsideUp">
    <header class="dlg-head">
      <h1 id="rule-dlg-title">{{ ruleMode === 'edit' ? '编辑清理周期' : '清理周期' }}</h1>
      <button type="button" class="icon-btn" aria-label="关闭" data-tooltip="关闭" @click="emit('close-rule')"><IconSvg name="close" /></button>
    </header>
    <form class="dlg-body" @submit.prevent="submitRule">
      <div class="rule-row">
        <label>时长<input v-model.number="ruleValue" type="number" min="1" :max="ruleUnit === 'day' ? 3650 : 120" required /></label>
        <label>单位
          <select v-model="ruleUnit">
            <option value="month">个月前</option>
            <option value="day">天前</option>
          </select>
        </label>
      </div>
      <div class="rule-preview" aria-live="polite">{{ computedRuleLabel }}</div>
      <footer class="dlg-foot">
        <button type="button" class="btn btn-subtle" @click="emit('close-rule')">取消</button>
        <button type="submit" class="btn btn-primary" :disabled="libraryReadOnly">{{ ruleMode === 'edit' ? '保存' : '创建' }}</button>
      </footer>
    </form>
  </dialog>
</template>

<style scoped>
.compact-dlg { width: min(360px, calc(100vw - 32px)); }
.dlg-head { display: flex; justify-content: space-between; align-items: center; padding: 20px 24px 12px; }
.dlg-head h1 { margin: 0; font-size: var(--ds-text-title); font-weight: var(--ds-weight-semibold); }
.dlg-body { padding: 8px 24px 24px; display: flex; flex-direction: column; gap: 12px; }
.dlg-body label { display: flex; flex-direction: column; gap: 6px; font-size: var(--ds-text-mini); color: var(--ds-foreground-secondary); }
.dlg-body input, .dlg-body select { height: 34px; padding: 0 10px; border-radius: var(--ds-radius-md); border: var(--ds-border-width) solid var(--ds-border-strong); background: var(--ds-background-primary); color: var(--ds-foreground-primary); font-size: var(--ds-text-small); }
.rule-row { display: grid; grid-template-columns: 1fr 1fr; gap: 8px; }
.rule-preview { font-size: var(--ds-text-small); color: var(--ds-foreground-secondary); padding: 6px 10px; border-radius: var(--ds-radius-md); background: var(--ds-surface-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); font-variant-numeric: tabular-nums; }
.dlg-foot { display: flex; justify-content: flex-end; gap: 8px; padding-top: 4px; }
</style>
