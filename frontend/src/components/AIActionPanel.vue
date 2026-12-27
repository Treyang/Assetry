<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { assetryClient } from '../api/client'
import type { AIAction, ItemDetailDTO, MountDTO, RunAIActionResp } from '../types/ipc'
import { AI_ACTION_LABELS, appendAIActionNote, buildAIActionNoteDiff, errorText } from '../utils/aiActions'
import { copyToClipboard, isMountWritable } from '../utils/format'
import CopyMorphButton from './CopyMorphButton.vue'
import IconSvg from './IconSvg.vue'
const props = withDefaults(defineProps<{
  item: ItemDetailDTO; mounts: MountDTO[]; libraryReadOnly: boolean; readOnly?: boolean
  getSelection?: () => string; selectionText?: string; selectionStart?: number; selectionEnd?: number
  compact?: boolean; allowNoteAppend?: boolean; allowInsert?: boolean
}>(), { readOnly: false, selectionText: '', selectionStart: 0, selectionEnd: 0, compact: false, allowNoteAppend: true, allowInsert: false })
const emit = defineEmits<{
  toast: [message: string]; 'item-updated': [item: ItemDetailDTO]; 'derived-created': [item: ItemDetailDTO]
  'insert-output': [payload: { output: string; placement: 'selection' | 'end' }]
  'selection-used': [text: string]; 'ai-running': [running: boolean]
}>()
const result = ref<RunAIActionResp | null>(null), running = ref(false), error = ref(''), diffOpen = ref(false), saveOpen = ref(false)
const targetLang = ref(''), targetMountUid = ref(''), writeBusy = ref(false)
let requestSeq = 0, disposed = false, activeRequestId = ''
function cancelActiveRequest() {
  if (!activeRequestId) return
  const rid = activeRequestId
  activeRequestId = ''
  void assetryClient.cancelAIAction(rid).catch(() => {})
}
const writableMounts = computed(() => props.mounts.filter((m) => isMountWritable(m) && m.kind !== 'system_collections'))
const canWrite = computed(() => !props.libraryReadOnly && writableMounts.value.length > 0)
const canAppend = computed(() => props.allowNoteAppend && !props.readOnly && !props.libraryReadOnly)
const previewNote = computed(() => result.value ? appendAIActionNote(result.value.currentNote, result.value.output) : '')
const diffLines = computed(() => result.value ? buildAIActionNoteDiff(result.value.currentNote, result.value.output) : [])
const currentSelection = computed(() => props.selectionText || props.getSelection?.() || '')
const languageOptions = [{ value: '', label: '自动中英' }, { value: 'zh', label: '中文' }, { value: 'en', label: '英文' }, { value: 'ja', label: '日文' }]
const defaultTargetMount = () => props.mounts.find((m) => m.uid === props.item.mountUid && isMountWritable(m) && m.kind !== 'system_collections')?.uid ?? writableMounts.value[0]?.uid ?? ''
function resetResult() {
  cancelActiveRequest()
  requestSeq++; running.value = false; result.value = null; error.value = ''; diffOpen.value = false; saveOpen.value = false; writeBusy.value = false; emit('ai-running', false)
}
watch(() => props.item.id, () => { resetResult(); targetMountUid.value = defaultTargetMount() })
watch(() => props.item.mountUid, () => { targetMountUid.value = defaultTargetMount() })
async function run(action: AIAction) {
  if (running.value) return
  const seq = ++requestSeq, itemId = props.item.id, selection = currentSelection.value
  const requestId = `ai-${Date.now()}-${seq}`
  activeRequestId = requestId
  running.value = true; error.value = ''; result.value = null; diffOpen.value = false; saveOpen.value = false
  targetMountUid.value = targetMountUid.value || defaultTargetMount(); emit('ai-running', true)
  if (selection) emit('selection-used', selection)
  try {
    const res = await assetryClient.runAIAction({ itemId, action, requestId, selection: selection || undefined, targetLang: action === 'translate' ? targetLang.value || undefined : undefined })
    if (disposed || seq !== requestSeq || props.item.id !== itemId) return
    result.value = res
  } catch (e) { if (!disposed && seq === requestSeq) error.value = errorText(e, 'AI 动作执行失败，请检查模型绑定与连接') }
  finally {
    if (activeRequestId === requestId) activeRequestId = ''
    if (!disposed && seq === requestSeq) { running.value = false; emit('ai-running', false) }
  }
}
function cancel() { cancelActiveRequest(); requestSeq++; running.value = false; error.value = ''; emit('ai-running', false); emit('toast', '已取消本次 AI 请求') }
async function copyResult(): Promise<boolean> {
  if (!result.value?.output) return false
  const ok = await copyToClipboard(result.value.output)
  if (!ok) emit('toast', '复制失败，请手动选择文本复制')
  return ok
}
async function applyNote() {
  const res = result.value; if (!res || !canAppend.value || writeBusy.value) return
  writeBusy.value = true; error.value = ''
  try {
    const updated = await assetryClient.applyAIActionNote({ itemId: props.item.id, content: res.output, expectedNote: res.currentNote })
    if (props.item.id !== updated.id) return
    result.value = { ...res, currentNote: updated.note }; diffOpen.value = false; emit('item-updated', updated); emit('toast', '已确认追加到备注')
  } catch (e) { error.value = errorText(e, '备注已变化，未覆盖任何内容') } finally { writeBusy.value = false }
}
async function saveMarkdown() {
  const res = result.value; if (!res || !canWrite.value || !targetMountUid.value || writeBusy.value) return
  writeBusy.value = true; error.value = ''
  try {
    const created = await assetryClient.saveAIActionMarkdown({ itemId: props.item.id, title: `${props.item.title || '未命名'} · ${AI_ACTION_LABELS[res.action]}`, content: res.output, targetMountUid: targetMountUid.value })
    saveOpen.value = false; emit('derived-created', created); emit('toast', `已另存派生 Markdown「${created.title}」，双向关联已建立`)
  } catch (e) { error.value = errorText(e, '另存派生 Markdown 失败') } finally { writeBusy.value = false }
}
const insert = (placement: 'selection' | 'end') => { if (result.value?.output) emit('insert-output', { output: result.value.output, placement }) }
onBeforeUnmount(() => { disposed = true; cancelActiveRequest(); requestSeq++; emit('ai-running', false) })
</script>
<template>
  <section class="ai-action-panel" aria-label="AI 动作">
    <div class="ai-action-heading"><h3><IconSvg name="spark" />AI 动作</h3><span v-if="currentSelection">划选</span></div>
    <div class="ai-action-toolbar" :class="{ 'is-compact': compact }">
      <div class="ai-action-buttons" role="group" aria-label="运行 AI 动作"><button v-for="action in (['summarize', 'translate', 'key_points'] as AIAction[])" :key="action" type="button" class="btn btn-subtle" :disabled="running || writeBusy" :aria-busy="running && result?.action !== action" @click="run(action)">{{ AI_ACTION_LABELS[action] }}</button></div>
      <label class="ai-language">目标语<select v-model="targetLang" aria-label="翻译目标语言" :disabled="running"><option v-for="o in languageOptions" :key="o.value" :value="o.value">{{ o.label }}</option></select></label>
    </div>
    <div v-if="running" class="ai-progress" role="status"><span class="ai-progress-copy"><IconSvg name="refresh" class="ds-spin" />生成中…</span><button type="button" class="btn btn-subtle" @click="cancel">取消</button></div>
    <p v-if="error" class="ai-error" role="alert">{{ error }}</p>
    <template v-if="result">
      <div class="ai-result-meta"><strong>{{ AI_ACTION_LABELS[result.action] }}</strong><span>{{ result.model || '默认模型' }}</span></div>
      <pre class="ai-result-output">{{ result.output }}</pre>
      <div class="ai-result-actions"><CopyMorphButton label="复制" icon="copy" :disabled="writeBusy" :action="copyResult" /><button v-if="allowInsert" type="button" class="btn btn-subtle" :disabled="writeBusy" @click="insert('selection')">插入光标 / 替换划选</button><button v-if="allowInsert" type="button" class="btn btn-subtle" :disabled="writeBusy" @click="insert('end')">插入文末</button><button v-if="allowNoteAppend" type="button" class="btn btn-subtle" :disabled="!canAppend || writeBusy" :title="!canAppend ? '只读' : '预览变更'" @click="diffOpen = !diffOpen; saveOpen = false">追加到备注</button><button type="button" class="btn btn-subtle" :disabled="!canWrite || !writableMounts.length || writeBusy" @click="saveOpen = !saveOpen; diffOpen = false">另存为 Markdown</button></div>
      <section v-if="diffOpen" class="ai-diff-card" aria-labelledby="ai-diff-title"><div class="ai-diff-heading"><h4 id="ai-diff-title">确认追加到备注</h4></div><div class="ai-diff-columns"><div><h5>当前备注</h5><pre>{{ result.currentNote || '（空）' }}</pre></div><div><h5>追加后</h5><pre>{{ previewNote }}</pre></div></div><div class="ai-diff-lines" aria-label="逐行变更"><div v-for="(line, index) in diffLines" :key="`${index}-${line.text}`" :class="`is-${line.kind}`"><span aria-hidden="true">{{ line.kind === 'added' ? '+' : ' ' }}</span>{{ line.text || ' ' }}</div></div><div class="ai-confirm-row"><button type="button" class="btn btn-subtle" :disabled="writeBusy" @click="diffOpen = false">返回</button><button type="button" class="btn btn-primary" :disabled="writeBusy" @click="applyNote">{{ writeBusy ? '写入中…' : '确认写入' }}</button></div></section>
      <section v-if="saveOpen" class="ai-save-card" aria-labelledby="ai-save-title"><h4 id="ai-save-title">另存为笔记</h4><label>目标文件夹<select v-model="targetMountUid" aria-label="派生 Markdown 目标文件夹" :disabled="writeBusy"><option value="" disabled>选择可写文件夹</option><option v-for="m in writableMounts" :key="m.uid" :value="m.uid">{{ m.name }}</option></select></label><div class="ai-confirm-row"><button type="button" class="btn btn-subtle" :disabled="writeBusy" @click="saveOpen = false">取消</button><button type="button" class="btn btn-primary" :disabled="!targetMountUid || writeBusy" @click="saveMarkdown">{{ writeBusy ? '创建中…' : '确认另存' }}</button></div></section>
    </template>
  </section>
</template>
<style scoped>
.ai-action-panel { display: flex; flex-direction: column; gap: var(--ds-space-md); color: var(--ds-foreground-primary); }
.ai-action-heading, .ai-result-meta, .ai-diff-heading { display: flex; align-items: center; justify-content: space-between; gap: var(--ds-space-sm); }
.ai-action-heading h3 { display: flex; align-items: center; gap: var(--ds-space-xs); margin: 0; font-size: var(--ds-text-small); font-weight: var(--ds-weight-semibold); color: var(--ds-foreground-primary); }
.ai-action-heading h3 :deep(.icon-svg), .ai-result-meta strong { color: var(--ds-accent-foreground); }
.ai-action-heading > span { padding: 2px 8px; border-radius: var(--ds-radius-full); background: var(--ds-accent-tint); color: var(--ds-accent-foreground); font-size: var(--ds-text-micro); font-weight: var(--ds-weight-medium); }
.ai-result-meta > span { font-size: var(--ds-text-micro); color: var(--ds-foreground-tertiary); } .ai-result-meta strong { font-size: var(--ds-text-small); font-weight: var(--ds-weight-semibold); }
.ai-action-toolbar { display: flex; align-items: center; flex-wrap: wrap; gap: var(--ds-space-sm); } .ai-action-buttons, .ai-result-actions { display: flex; flex-wrap: wrap; gap: var(--ds-space-sm); }
.ai-action-buttons .btn { padding-inline: var(--ds-space-md); font-size: var(--ds-text-mini); min-height: var(--ds-size-sm); } .ai-result-actions .btn { padding-inline: var(--ds-space-sm); font-size: var(--ds-text-mini); }
.ai-language { display: flex; align-items: center; gap: var(--ds-space-xs); color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); }
.ai-language select, .ai-save-card select { max-width: 112px; min-height: var(--ds-size-sm); padding: var(--ds-space-xs) var(--ds-space-sm); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-md); color: var(--ds-foreground-primary); background: var(--ds-background-primary); font-size: var(--ds-text-mini); }
.ai-progress { display: flex; align-items: center; justify-content: space-between; gap: var(--ds-space-sm); padding: var(--ds-space-sm) var(--ds-space-md); border-radius: var(--ds-radius-md); color: var(--ds-accent-foreground); background: var(--ds-accent-tint); font-size: var(--ds-text-mini); }
.ai-progress-copy { display: inline-flex; align-items: center; gap: 6px; } .ai-progress .btn { flex-shrink: 0; font-size: var(--ds-text-mini); }
.ai-error { margin: 0; padding: var(--ds-space-md); border-radius: var(--ds-radius-md); color: var(--ds-danger-foreground); background: var(--ds-danger-tint); font-size: var(--ds-text-small); line-height: 1.6; white-space: pre-wrap; overflow-wrap: anywhere; }
.ai-result-output { max-height: 280px; margin: 0; overflow: auto; padding: var(--ds-space-lg); border-radius: var(--ds-radius-lg); background: var(--ds-background-primary); font: inherit; font-size: var(--ds-text-body); line-height: 1.7; white-space: pre-wrap; overflow-wrap: anywhere; user-select: text; }
.ai-diff-card, .ai-save-card { display: flex; flex-direction: column; gap: 12px; padding: 16px; border-radius: var(--ds-radius-3xl); background: var(--ds-background-primary); }
.ai-diff-card h4, .ai-save-card h4 { margin: 0; font-size: var(--ds-text-small); font-weight: var(--ds-weight-semibold); color: var(--ds-foreground-primary); }
.ai-diff-columns { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); gap: var(--ds-space-sm); }
.ai-diff-columns h5 { margin: 0 0 var(--ds-space-xs); font-size: var(--ds-text-micro); font-weight: var(--ds-weight-medium); color: var(--ds-foreground-tertiary); }
.ai-diff-columns pre { max-height: 180px; margin: 0; overflow: auto; padding: var(--ds-space-md); border-radius: var(--ds-radius-md); background: var(--ds-surface-primary); font: inherit; font-size: var(--ds-text-mini); line-height: 1.6; white-space: pre-wrap; overflow-wrap: anywhere; }
.ai-diff-lines { max-height: 220px; overflow: auto; border-radius: var(--ds-radius-md); font-family: var(--ds-code-font-family); font-size: var(--ds-text-mini); line-height: 1.6; }
.ai-diff-lines > div { padding: 0 var(--ds-space-sm); white-space: pre-wrap; overflow-wrap: anywhere; } .ai-diff-lines > div > span { display: inline-block; width: 16px; color: var(--ds-foreground-tertiary); }
.ai-diff-lines .is-added { color: var(--ds-green-foreground); background: var(--ds-green-tint); }
.ai-confirm-row { display: flex; justify-content: flex-end; flex-wrap: wrap; gap: var(--ds-space-sm); } .ai-confirm-row .btn { font-size: var(--ds-text-mini); }
.ai-save-card label { display: flex; flex-direction: column; gap: var(--ds-space-sm); color: var(--ds-foreground-secondary); font-size: var(--ds-text-small); } .ai-save-card select { max-width: none; }
@media (max-width: 420px) { .ai-diff-columns { grid-template-columns: minmax(0, 1fr); } }
</style>
