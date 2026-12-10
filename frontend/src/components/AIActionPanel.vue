<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { assetryClient } from '../api/client'
import type { AIAction, ItemDetailDTO, MountDTO, RunAIActionResp } from '../types/ipc'
import { AI_ACTION_LABELS, appendAIActionNote, buildAIActionNoteDiff, errorText } from '../utils/aiActions'
import { copyToClipboard, isMountWritable } from '../utils/format'
import IconSvg from './IconSvg.vue'

const props = withDefaults(defineProps<{
  item: ItemDetailDTO
  mounts: MountDTO[]
  libraryReadOnly: boolean
  readOnly?: boolean
  /** 工作台在每次点击时读取 textarea 的实时划选；空串表示整篇。 */
  getSelection?: () => string
  selectionText?: string
  selectionStart?: number
  selectionEnd?: number
  compact?: boolean
  allowNoteAppend?: boolean
  allowInsert?: boolean
}>(), {
  readOnly: false, selectionText: '', selectionStart: 0, selectionEnd: 0,
  compact: false, allowNoteAppend: true, allowInsert: false,
})
const emit = defineEmits<{
  toast: [message: string]
  'item-updated': [item: ItemDetailDTO]
  'derived-created': [item: ItemDetailDTO]
  'insert-output': [payload: { output: string; placement: 'selection' | 'end' }]
  'selection-used': [text: string]
  'ai-running': [running: boolean]
}>()

const result = ref<RunAIActionResp | null>(null)
const running = ref(false)
const error = ref('')
const diffOpen = ref(false)
const saveOpen = ref(false)
const targetLang = ref('')
const targetMountUid = ref('')
const writeBusy = ref(false)
let requestSeq = 0
let disposed = false

const writableMounts = computed(() => props.mounts.filter((mount) => isMountWritable(mount) && mount.kind !== 'system_collections'))
const canWrite = computed(() => !props.libraryReadOnly && writableMounts.value.length > 0)
const canAppend = computed(() => props.allowNoteAppend && !props.readOnly && !props.libraryReadOnly)
const previewNote = computed(() => result.value ? appendAIActionNote(result.value.currentNote, result.value.output) : '')
const diffLines = computed(() => result.value ? buildAIActionNoteDiff(result.value.currentNote, result.value.output) : [])
const currentSelection = computed(() => props.selectionText || props.getSelection?.() || '')
const languageOptions = [
  { value: '', label: '自动中英' }, { value: 'zh', label: '中文' },
  { value: 'en', label: '英文' }, { value: 'ja', label: '日文' },
]

function resetResult() {
  requestSeq++
  running.value = false
  result.value = null
  error.value = ''
  diffOpen.value = false
  saveOpen.value = false
  writeBusy.value = false
  emit('ai-running', false)
}

watch(() => props.item.id, () => {
  resetResult()
  targetMountUid.value = defaultTargetMount()
})
watch(() => props.item.mountUid, () => { targetMountUid.value = defaultTargetMount() })

function defaultTargetMount(): string {
  const source = props.mounts.find((mount) => mount.uid === props.item.mountUid && isMountWritable(mount) && mount.kind !== 'system_collections')
  return source?.uid ?? writableMounts.value[0]?.uid ?? ''
}

async function run(action: AIAction) {
  if (running.value) return
  const seq = ++requestSeq
  const itemId = props.item.id
  const selection = currentSelection.value
  running.value = true
  error.value = ''
  result.value = null
  diffOpen.value = false
  saveOpen.value = false
  targetMountUid.value = targetMountUid.value || defaultTargetMount()
  emit('ai-running', true)
  if (selection) emit('selection-used', selection)
  try {
    const response = await assetryClient.runAIAction({
      itemId, action, selection: selection || undefined,
      targetLang: action === 'translate' ? targetLang.value || undefined : undefined,
    })
    if (disposed || seq !== requestSeq || props.item.id !== itemId) return
    result.value = response
  } catch (cause) {
    if (!disposed && seq === requestSeq) error.value = errorText(cause, 'AI 动作执行失败，请检查模型绑定与连接')
  } finally {
    if (!disposed && seq === requestSeq) {
      running.value = false
      emit('ai-running', false)
    }
  }
}

function cancel() {
  // 当前 mygo IPC 不暴露网络 AbortSignal：只使本次响应失效，服务端上下文仍按原超时收敛。
  requestSeq++
  running.value = false
  error.value = ''
  emit('ai-running', false)
  emit('toast', '已取消等待，返回的本次结果将被丢弃')
}

async function copyResult() {
  if (!result.value?.output) return
  const copied = await copyToClipboard(result.value.output)
  emit('toast', copied ? '已复制 AI 产出' : '复制失败，请手动选择文本复制')
}

async function applyNote() {
  const response = result.value
  if (!response || !canAppend.value || writeBusy.value) return
  writeBusy.value = true
  error.value = ''
  try {
    // content 是新增内容，后端负责 append；expectedNote 是生成时的真实备注基线。
    const updated = await assetryClient.applyAIActionNote({
      itemId: props.item.id, content: response.output, expectedNote: response.currentNote,
    })
    if (props.item.id !== updated.id) return
    result.value = { ...response, currentNote: updated.note }
    diffOpen.value = false
    emit('item-updated', updated)
    emit('toast', '已确认追加到备注')
  } catch (cause) {
    // CAS 冲突原样展示后端中文错误，绝不读取新备注后自动覆盖重试。
    error.value = errorText(cause, '备注已变化，未覆盖任何内容')
  } finally { writeBusy.value = false }
}

async function saveMarkdown() {
  const response = result.value
  if (!response || !canWrite.value || !targetMountUid.value || writeBusy.value) return
  writeBusy.value = true
  error.value = ''
  try {
    const created = await assetryClient.saveAIActionMarkdown({
      itemId: props.item.id, title: `${props.item.title || '未命名'} · ${AI_ACTION_LABELS[response.action]}`,
      content: response.output, targetMountUid: targetMountUid.value,
    })
    saveOpen.value = false
    emit('derived-created', created)
    emit('toast', `已另存派生 Markdown「${created.title}」，双向血缘已建立`)
  } catch (cause) { error.value = errorText(cause, '另存派生 Markdown 失败') }
  finally { writeBusy.value = false }
}

function insert(placement: 'selection' | 'end') {
  if (result.value?.output) emit('insert-output', { output: result.value.output, placement })
}

onBeforeUnmount(() => { disposed = true; requestSeq++; emit('ai-running', false) })
</script>

<template>
  <section class="ai-action-panel" aria-label="AI 动作">
    <div class="ai-action-heading"><h3><IconSvg name="spark" :size="14" />AI 动作</h3><span v-if="currentSelection">处理划选片段</span><span v-else>处理当前条目</span></div>
    <div class="ai-action-toolbar" :class="{ 'is-compact': compact }">
      <div class="ai-action-buttons" role="group" aria-label="运行 AI 动作">
        <button v-for="action in (['summarize', 'translate', 'key_points'] as AIAction[])" :key="action" type="button" class="btn btn-subtle" :disabled="running || writeBusy" :aria-busy="running && result?.action !== action" @click="run(action)">{{ AI_ACTION_LABELS[action] }}</button>
      </div>
      <label class="ai-language">目标语<select v-model="targetLang" aria-label="翻译目标语言" :disabled="running"><option v-for="option in languageOptions" :key="option.value" :value="option.value">{{ option.label }}</option></select></label>
    </div>
    <div v-if="running" class="ai-progress" role="status"><span>正在生成，最长等待 120 秒…</span><button type="button" class="btn btn-subtle" @click="cancel">取消</button></div>
    <p v-if="error" class="ai-error" role="alert">{{ error }}</p>
    <template v-if="result">
      <div class="ai-result-meta"><strong>{{ AI_ACTION_LABELS[result.action] }}结果</strong><span>{{ result.model || '默认模型' }}</span></div>
      <pre class="ai-result-output">{{ result.output }}</pre>
      <div class="ai-result-actions">
        <button type="button" class="btn btn-subtle" :disabled="writeBusy" @click="copyResult"><IconSvg name="copy" :size="12" />复制</button>
        <button v-if="allowInsert" type="button" class="btn btn-subtle" :disabled="writeBusy" @click="insert('selection')">插入光标 / 替换划选</button>
        <button v-if="allowInsert" type="button" class="btn btn-subtle" :disabled="writeBusy" @click="insert('end')">插入文末</button>
        <button v-if="allowNoteAppend" type="button" class="btn btn-subtle" :disabled="!canAppend || writeBusy" :title="!canAppend ? '当前条目为只读，仍可运行与复制' : '对比当前备注与追加后的内容'" @click="diffOpen = !diffOpen; saveOpen = false">追加到备注</button>
        <button type="button" class="btn btn-subtle" :disabled="!canWrite || !writableMounts.length || writeBusy" @click="saveOpen = !saveOpen; diffOpen = false">另存为派生 Markdown</button>
      </div>
      <p v-if="!canAppend && allowNoteAppend" class="ai-readonly-hint">只读条目不可追加备注，仍可运行、复制或另存到可写文件夹。</p>
      <section v-if="diffOpen" class="ai-diff-card" aria-labelledby="ai-diff-title">
        <div class="ai-diff-heading"><h4 id="ai-diff-title">确认追加到备注</h4><span>绿色为新增内容</span></div>
        <div class="ai-diff-columns"><div><h5>当前备注</h5><pre>{{ result.currentNote || '（空）' }}</pre></div><div><h5>追加后的新内容</h5><pre>{{ previewNote }}</pre></div></div>
        <div class="ai-diff-lines" aria-label="逐行变更"><div v-for="(line, index) in diffLines" :key="`${index}-${line.text}`" :class="`is-${line.kind}`"><span aria-hidden="true">{{ line.kind === 'added' ? '+' : ' ' }}</span>{{ line.text || ' ' }}</div></div>
        <p>确认时校验生成时的备注基线；如期间被修改，将保留两版并提示冲突。</p>
        <div class="ai-confirm-row"><button type="button" class="btn btn-subtle" :disabled="writeBusy" @click="diffOpen = false">返回</button><button type="button" class="btn btn-primary" :disabled="writeBusy" @click="applyNote">{{ writeBusy ? '正在校验并写入…' : '确认写入' }}</button></div>
      </section>
      <section v-if="saveOpen" class="ai-save-card" aria-labelledby="ai-save-title">
        <h4 id="ai-save-title">另存到在线可写文件夹</h4>
        <label>目标文件夹<select v-model="targetMountUid" aria-label="派生 Markdown 目标文件夹" :disabled="writeBusy"><option value="" disabled>选择可写文件夹</option><option v-for="mount in writableMounts" :key="mount.uid" :value="mount.uid">{{ mount.name }}</option></select></label>
        <p>将创建独立 Markdown，并建立来源与派生条目的双向血缘。</p>
        <div class="ai-confirm-row"><button type="button" class="btn btn-subtle" :disabled="writeBusy" @click="saveOpen = false">取消</button><button type="button" class="btn btn-primary" :disabled="!targetMountUid || writeBusy" @click="saveMarkdown">{{ writeBusy ? '正在创建…' : '确认另存' }}</button></div>
      </section>
    </template>
  </section>
</template>

<style scoped>
.ai-action-panel { display: flex; flex-direction: column; gap: var(--ds-space-lg); color: var(--ds-foreground-primary); }
.ai-action-heading, .ai-result-meta, .ai-diff-heading { display: flex; align-items: center; justify-content: space-between; gap: var(--ds-space-md); }
.ai-action-heading h3 { display: flex; align-items: center; gap: var(--ds-space-sm); margin: 0; font-size: var(--ds-text-small); font-weight: var(--ds-weight-medium); color: var(--ds-foreground-secondary); }
.ai-action-heading h3 :deep(.icon-svg), .ai-result-meta strong { color: var(--ds-accent-foreground); }
.ai-action-heading > span, .ai-result-meta > span, .ai-diff-heading > span { font-size: var(--ds-text-micro); color: var(--ds-foreground-tertiary); }
.ai-action-toolbar { display: flex; align-items: center; flex-wrap: wrap; gap: var(--ds-space-sm); }
.ai-action-buttons { display: flex; flex-wrap: wrap; gap: var(--ds-space-xs); }
.ai-action-buttons .btn { padding-inline: var(--ds-space-md); font-size: var(--ds-text-mini); min-height: var(--ds-size-sm); }
.ai-language { display: flex; align-items: center; gap: var(--ds-space-xs); color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); }
.ai-language select, .ai-save-card select { max-width: 112px; min-height: var(--ds-size-sm); padding: var(--ds-space-xs) var(--ds-space-sm); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-sm); color: var(--ds-foreground-primary); background: var(--ds-surface-primary); font-size: var(--ds-text-mini); }
.ai-progress { display: flex; align-items: center; justify-content: space-between; gap: var(--ds-space-md); padding: var(--ds-space-md); border-radius: var(--ds-radius-md); color: var(--ds-accent-foreground); background: var(--ds-accent-tint); font-size: var(--ds-text-mini); }
.ai-progress .btn { flex-shrink: 0; font-size: var(--ds-text-mini); }
.ai-error { margin: 0; padding: var(--ds-space-md); border: var(--ds-border-width) solid var(--ds-danger-border); border-radius: var(--ds-radius-md); color: var(--ds-danger-foreground); background: var(--ds-danger-tint); font-size: var(--ds-text-small); line-height: 1.6; white-space: pre-wrap; overflow-wrap: anywhere; }
.ai-result-meta strong { font-size: var(--ds-text-small); font-weight: var(--ds-weight-medium); }
.ai-result-output { max-height: 280px; margin: 0; overflow: auto; padding: var(--ds-space-lg); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-md); background: var(--ds-background-secondary); font: inherit; font-size: var(--ds-text-small); line-height: 1.7; white-space: pre-wrap; overflow-wrap: anywhere; user-select: text; }
.ai-result-actions { display: flex; flex-wrap: wrap; gap: var(--ds-space-xs); }
.ai-result-actions .btn { padding-inline: var(--ds-space-sm); font-size: var(--ds-text-micro); }
.ai-readonly-hint, .ai-diff-card > p, .ai-save-card > p { margin: 0; font-size: var(--ds-text-micro); line-height: 1.6; color: var(--ds-foreground-tertiary); }
.ai-diff-card, .ai-save-card { display: flex; flex-direction: column; gap: var(--ds-space-lg); padding: var(--ds-space-lg); border: var(--ds-border-width) solid var(--ds-accent-border); border-radius: var(--ds-radius-lg); background: var(--ds-background-secondary); }
.ai-diff-card h4, .ai-save-card h4 { margin: 0; font-size: var(--ds-text-small); font-weight: var(--ds-weight-medium); }
.ai-diff-columns { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); gap: var(--ds-space-sm); }
.ai-diff-columns h5 { margin: 0 0 var(--ds-space-xs); font-size: var(--ds-text-micro); font-weight: var(--ds-weight-medium); color: var(--ds-foreground-tertiary); }
.ai-diff-columns pre { max-height: 180px; margin: 0; overflow: auto; padding: var(--ds-space-md); border-radius: var(--ds-radius-sm); background: var(--ds-background-primary); font: inherit; font-size: var(--ds-text-mini); line-height: 1.6; white-space: pre-wrap; overflow-wrap: anywhere; }
.ai-diff-lines { max-height: 220px; overflow: auto; border-radius: var(--ds-radius-sm); font-family: var(--ds-code-font-family); font-size: var(--ds-text-mini); line-height: 1.6; }
.ai-diff-lines > div { padding: 0 var(--ds-space-sm); white-space: pre-wrap; overflow-wrap: anywhere; }
.ai-diff-lines > div > span { display: inline-block; width: 16px; color: var(--ds-foreground-tertiary); }
.ai-diff-lines .is-added { color: var(--ds-green-contrast); background: var(--ds-green-tint); }
.ai-confirm-row { display: flex; justify-content: flex-end; flex-wrap: wrap; gap: var(--ds-space-sm); }
.ai-confirm-row .btn { font-size: var(--ds-text-mini); }
.ai-save-card label { display: flex; flex-direction: column; gap: var(--ds-space-sm); color: var(--ds-foreground-secondary); font-size: var(--ds-text-small); }
.ai-save-card select { max-width: none; }
@media (max-width: 420px) { .ai-diff-columns { grid-template-columns: minmax(0, 1fr); } }
</style>
