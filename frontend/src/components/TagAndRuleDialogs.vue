<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import type { SmartView, TagMode, TagCountDTO, ScreenshotCleanupRuleDTO } from '../types/ipc'
import { assetryClient } from '../api/client'
import { useNativeDialog } from '../utils/dialog'
import { formatCleanupRuleLabel } from '../utils/screenshotCleanup'
import IconSvg from './IconSvg.vue'

type RuleSlot = 'all' | 'any' | 'not'

const props = defineProps<{
  tagMode: '' | TagMode
  tags?: TagCountDTO[]
  aliases?: string[]
  tagInitial: string
  smartViewEdit?: SmartView | null
  ruleMode: '' | 'create' | 'edit'
  ruleInitial: ScreenshotCleanupRuleDTO | null
  libraryReadOnly: boolean
}>()

const emit = defineEmits<{
  'close-tag': []
  'submit-tag': [payload: { mode: TagMode; oldName: string; name: string }]
  'close-smart-view': []
  'save-smart-view': [payload: { id?: string; name: string; tags: string[]; tagsAny: string[]; tagsNot: string[] }]
  'close-rule': []
  'submit-rule': [rule: ScreenshotCleanupRuleDTO]
}>()

const tagDlg = useNativeDialog(() => props.tagMode !== '' || Boolean(props.smartViewEdit))
const ruleDlg = useNativeDialog(() => props.ruleMode !== '')
const tagName = ref(''), createTab = ref<'tag' | 'group'>('tag')
const groupName = ref(''), tagsAll = ref<string[]>([]), tagsAny = ref<string[]>([]), tagsNot = ref<string[]>([])
const previewCount = ref<number | null>(null), previewLoading = ref(false)
let previewTimer = 0, previewSeq = 0
const isGroupView = computed(() => Boolean(props.smartViewEdit) || (props.tagMode === 'create' && createTab.value === 'group'))
const hasRuleCondition = computed(() => tagsAll.value.length > 0 || tagsAny.value.length > 0 || tagsNot.value.length > 0)
const titles = { create: '新建', rename: '重命名标签', merge: '合并标签', aliases: '编辑别名', delete: '删除标签', save: '保存搜索' }
const dialogTitle = computed(() => props.smartViewEdit ? '编辑规则组' : (props.tagMode ? titles[props.tagMode] : ''))
const canSubmit = computed(() => {
  if (props.libraryReadOnly && props.tagMode !== 'save' && !isGroupView.value) return false
  if (isGroupView.value) return Boolean(groupName.value.trim()) && hasRuleCondition.value
  return props.tagMode === 'delete' || props.tagMode === 'aliases' || Boolean(tagName.value.trim())
})
const ruleSlots: { key: RuleSlot; label: string }[] = [
  { key: 'all', label: '必须包含（ALL）' },
  { key: 'any', label: '包含任一（ANY）' },
  { key: 'not', label: '排除（NOT）' },
]
const slotList = (slot: RuleSlot) => slot === 'all' ? tagsAll.value : slot === 'any' ? tagsAny.value : tagsNot.value
function toggleRuleTag(slot: RuleSlot, tag: string) {
  const remove = (arr: string[]) => arr.filter(t => t !== tag)
  const had = slotList(slot).includes(tag)
  tagsAll.value = remove(tagsAll.value)
  tagsAny.value = remove(tagsAny.value)
  tagsNot.value = remove(tagsNot.value)
  if (!had) {
    if (slot === 'all') tagsAll.value = [...tagsAll.value, tag]
    else if (slot === 'any') tagsAny.value = [...tagsAny.value, tag]
    else tagsNot.value = [...tagsNot.value, tag]
  }
}
function schedulePreview() {
  if (typeof window !== 'undefined') window.clearTimeout(previewTimer)
  if (!isGroupView.value || !hasRuleCondition.value) { previewCount.value = null; previewLoading.value = false; return }
  const seq = ++previewSeq
  previewLoading.value = true
  const run = async () => {
    try {
      const resp = await assetryClient.search({ query: '', scope: 'all', tags: tagsAll.value, tagsAny: tagsAny.value, tagsNot: tagsNot.value, limit: 1, offset: 0 })
      if (seq === previewSeq) previewCount.value = resp.total
    } catch {
      if (seq === previewSeq) previewCount.value = null
    } finally {
      if (seq === previewSeq) previewLoading.value = false
    }
  }
  if (typeof window !== 'undefined') previewTimer = window.setTimeout(() => void run(), 120)
}
watch([isGroupView, tagsAll, tagsAny, tagsNot], schedulePreview, { deep: true })
onBeforeUnmount(() => { if (typeof window !== 'undefined') window.clearTimeout(previewTimer) })

const ruleValue = ref(3), ruleUnit = ref<'month' | 'day'>('month')
const normalizedRuleValue = computed(() => Math.max(1, Math.min(ruleUnit.value === 'day' ? 3650 : 120, Math.round(Number(ruleValue.value) || 1))))
const computedRuleLabel = computed(() => formatCleanupRuleLabel(normalizedRuleValue.value, ruleUnit.value))

watch(() => [props.tagMode, props.tagInitial, props.smartViewEdit] as const, ([mode, init, sv]) => {
  if (sv) {
    createTab.value = 'group'
    groupName.value = sv.name
    tagsAll.value = [...(sv.tags ?? [])]
    tagsAny.value = [...(sv.tagsAny ?? [])]
    tagsNot.value = [...(sv.tagsNot ?? [])]
    return
  }
  if (mode) {
    createTab.value = 'tag'
    tagName.value = mode === 'rename' ? init : mode === 'aliases' ? (props.aliases ?? []).join('，') : ''
    groupName.value = ''
    tagsAll.value = []; tagsAny.value = []; tagsNot.value = []
    previewCount.value = null
  }
}, { immediate: true })

function closeTagDialog() {
  if (props.smartViewEdit) emit('close-smart-view')
  else emit('close-tag')
}

watch(() => [props.ruleMode, props.ruleInitial] as const, ([mode, init]) => {
  if (!mode) return
  if (mode === 'edit' && init) {
    ruleValue.value = init.value; ruleUnit.value = init.unit
  } else {
    ruleValue.value = 30; ruleUnit.value = 'day'
  }
}, { immediate: true })

function submitTag() {
  if (!canSubmit.value) return
  if (isGroupView.value) {
    emit('save-smart-view', { id: props.smartViewEdit?.id, name: groupName.value.trim(), tags: [...tagsAll.value], tagsAny: [...tagsAny.value], tagsNot: [...tagsNot.value] })
    return
  }
  if (!props.tagMode) return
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
  <dialog :ref="tagDlg.dialogRef" class="assetry-dialog compact-dlg" :class="{ 'is-wide': isGroupView }" aria-labelledby="tag-dlg-title" closedby="any" @close="closeTagDialog" @pointerdown="tagDlg.outsideDown" @pointerup="tagDlg.outsideUp">
    <header class="dlg-head">
      <h1 id="tag-dlg-title">{{ dialogTitle }}</h1>
      <button type="button" class="icon-btn" aria-label="关闭" data-tooltip="关闭" @click="closeTagDialog"><IconSvg name="close" /></button>
    </header>
    <form class="dlg-body" @submit.prevent="submitTag">
      <div v-if="tagMode === 'create' && !smartViewEdit" class="dlg-tabs" role="tablist" aria-label="新建类型">
        <button type="button" role="tab" :class="{ 'is-active': createTab === 'tag' }" :aria-selected="createTab === 'tag'" @click="createTab = 'tag'">新建标签</button>
        <button type="button" role="tab" :class="{ 'is-active': createTab === 'group' }" :aria-selected="createTab === 'group'" @click="createTab = 'group'">新建规则组</button>
      </div>
      <template v-if="isGroupView">
        <label>规则组名称<input v-model="groupName" autofocus required maxlength="40" placeholder="例如：AI 大头照" /></label>
        <template v-if="tags?.length">
          <div v-for="slot in ruleSlots" :key="slot.key" class="rule-slot-block">
            <span class="rule-slot-label">{{ slot.label }}</span>
            <div class="rule-tag-grid" role="group" :aria-label="slot.label">
              <button v-for="t in tags" :key="`${slot.key}:${t.tag}`" type="button" class="rule-tag-pill" :class="{ 'is-selected': slotList(slot.key).includes(t.tag), [`is-${slot.key}`]: slotList(slot.key).includes(t.tag) }" :aria-pressed="slotList(slot.key).includes(t.tag)" @click="toggleRuleTag(slot.key, t.tag)">#{{ t.tag }}</button>
            </div>
          </div>
        </template>
        <p v-else class="rule-empty-hint">暂无可选标签，请先创建标签后再配置规则。</p>
        <div class="rule-hit-preview" aria-live="polite">{{ !hasRuleCondition ? '至少选择 1 个标签条件' : previewLoading ? '正在统计命中…' : previewCount !== null ? `当前命中 ${previewCount} 项` : '保存后按最新索引执行' }}</div>
      </template>
      <p v-else-if="tagMode === 'delete'">从 {{ tags?.find(t => t.tag === tagInitial)?.count ?? 0 }} 项素材移除「{{ tagInitial }}」？保留原文件，可撤回最近一次删除。</p>
      <label v-else-if="tagMode === 'merge'">将「{{ tagInitial }}」合并到
        <select v-model="tagName" required autofocus><option disabled value="">选择已有标签</option><option v-for="t in tags?.filter(t => t.tag !== tagInitial)" :key="t.tag" :value="t.tag">{{ t.tag }}</option></select>
      </label>
      <label v-else-if="tagMode === 'aliases'">「{{ tagInitial }}」的别名<input v-model="tagName" autofocus placeholder="用逗号分隔，留空清除" /></label>
      <label v-else>名称<input v-model="tagName" autofocus required :maxlength="tagMode === 'save' ? 40 : 32" /></label>
      <footer class="dlg-foot">
        <button type="button" class="btn btn-subtle" @click="closeTagDialog">取消</button>
        <button type="submit" class="btn btn-primary" :disabled="!canSubmit">{{ isGroupView ? (smartViewEdit ? '保存' : '创建') : tagMode === 'delete' ? '确认删除' : tagMode === 'merge' ? '确认合并' : tagMode === 'create' ? '创建' : '保存' }}</button>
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
.compact-dlg.is-wide { width: min(440px, calc(100vw - 32px)); }
.dlg-tabs { display: grid; grid-template-columns: 1fr 1fr; gap: 4px; padding: 3px; border-radius: var(--ds-radius-lg); background: var(--ds-surface-primary); }
.dlg-tabs button { height: 28px; border-radius: var(--ds-radius-md); font-size: var(--ds-text-small); color: var(--ds-foreground-tertiary); transition: background-color var(--ds-duration-fast), color var(--ds-duration-fast); }
.dlg-tabs button.is-active { background: var(--ds-background-primary); color: var(--ds-foreground-primary); font-weight: var(--ds-weight-medium); box-shadow: var(--ds-shadow-border), var(--ds-shadow-low); }
.rule-slot-block { display: flex; flex-direction: column; gap: 6px; }
.rule-slot-label { font-size: var(--ds-text-mini); font-weight: var(--ds-weight-medium); color: var(--ds-foreground-secondary); }
.rule-tag-grid { display: flex; flex-wrap: wrap; gap: 6px; max-height: 92px; overflow-y: auto; padding: 2px 0; }
.rule-tag-pill { min-height: 24px; padding: 2px 10px; border-radius: var(--ds-radius-full); border: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-background-primary); color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); transition: background-color var(--ds-duration-fast), border-color var(--ds-duration-fast), color var(--ds-duration-fast); }
.rule-tag-pill:hover { border-color: var(--ds-border-strong); color: var(--ds-foreground-primary); }
.rule-tag-pill.is-selected { background: var(--ds-accent-tint); border-color: var(--ds-accent); color: var(--ds-accent-foreground); font-weight: var(--ds-weight-medium); }
.rule-tag-pill.is-not { background: var(--ds-danger-tint); border-color: var(--ds-danger-foreground); color: var(--ds-danger-foreground); }
.rule-empty-hint { margin: 0; font-size: var(--ds-text-mini); color: var(--ds-foreground-tertiary); }
.rule-hit-preview { font-size: var(--ds-text-mini); color: var(--ds-foreground-secondary); padding: 6px 10px; border-radius: var(--ds-radius-md); background: var(--ds-surface-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); font-variant-numeric: tabular-nums; }
.dlg-head { display: flex; justify-content: space-between; align-items: center; padding: 20px 24px 12px; }
.dlg-head h1 { margin: 0; font-size: var(--ds-text-title); font-weight: var(--ds-weight-semibold); }
.dlg-body { padding: 8px 24px 24px; display: flex; flex-direction: column; gap: 12px; }
.dlg-body label { display: flex; flex-direction: column; gap: 6px; font-size: var(--ds-text-mini); color: var(--ds-foreground-secondary); }
.dlg-body input, .dlg-body select { height: 34px; padding: 0 10px; border-radius: var(--ds-radius-md); border: var(--ds-border-width) solid var(--ds-border-strong); background: var(--ds-background-primary); color: var(--ds-foreground-primary); font-size: var(--ds-text-small); }
.rule-row { display: grid; grid-template-columns: 1fr 1fr; gap: 8px; }
.rule-preview { font-size: var(--ds-text-small); color: var(--ds-foreground-secondary); padding: 6px 10px; border-radius: var(--ds-radius-md); background: var(--ds-surface-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); font-variant-numeric: tabular-nums; }
.dlg-foot { display: flex; justify-content: flex-end; gap: 8px; padding-top: 4px; }
</style>
