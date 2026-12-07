<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { assetryClient } from '../api/client'
import type { ItemDetailDTO, ItemGroupDTO, MountDTO, TextFileDTO } from '../types/ipc'
import { formatTimeShort, isMountWritable, kindDisplayLabel, previewImageUrl } from '../utils/format'
import { useNativeDialog } from '../utils/dialog'
import IconSvg from './IconSvg.vue'
const props = defineProps<{
  groups: ItemGroupDTO[]; selectedIds: Set<string>; primarySelectedId: string | null
  activeDetail: ItemDetailDTO | null; activeMount: MountDTO | null; loading: boolean
  libraryReadOnly: boolean
}>()
const emit = defineEmits<{
  'select-item': [itemId: string, event: MouseEvent | KeyboardEvent]; 'open-item': [itemId: string]
  'context-menu': [payload: { itemId: string; x: number; y: number }]; 'create-journal-today': []
  'open-create-note': []; toast: [message: string]; saved: []; 'navigate-item': [itemId: string]
}>()
const listRef = ref<HTMLElement | null>(null)
const loadingText = ref(false)
const saving = ref(false)
const textMeta = ref<TextFileDTO | null>(null)
const draft = ref('')
const readError = ref('')
const conflict = ref('')
let loadSeq = 0
let dirtyResolve: ((ok: boolean) => void) | null = null
let dirtyDiscard: boolean = false
const { dialogRef: dirtyDialogRef, outsideDown: dirtyOutsideDown, outsideUp: dirtyOutsideUp } = useNativeDialog(() => dirtyResolve !== null)
const canWrite = computed(() => !props.libraryReadOnly && (!props.activeMount || isMountWritable(props.activeMount)))
const canEdit = computed(() => canWrite.value && props.activeDetail?.canEditText === true)
const isDirty = computed(() => textMeta.value !== null && draft.value !== textMeta.value.content)
const TEXT_EXT_RE = /\.(md|markdown|txt|log|json|ya?ml|toml|xml|csv|css|scss|less|ini|cfg|conf|env|vue|svelte|graphql|proto)$/i
const isTextCandidate = computed(() => Boolean(props.activeDetail?.relativePath && (['text', 'code', 'web', 'note'].includes(props.activeDetail.kind) || TEXT_EXT_RE.test(props.activeDetail.ext || props.activeDetail.relativePath))))

function clearDocument() { ++loadSeq; dirtyDiscard = false; textMeta.value = null; draft.value = ''; readError.value = ''; conflict.value = '' }
async function loadDocument(id: string) {
  const seq = ++loadSeq
  loadingText.value = true; readError.value = ''; conflict.value = ''
  try { const file = await assetryClient.readTextFile(id); if (seq === loadSeq) { dirtyDiscard = false; textMeta.value = file; draft.value = file.content } }
  catch (error) { if (seq === loadSeq) { textMeta.value = null; draft.value = ''; readError.value = error instanceof Error ? error.message : '读取正文失败' } }
  finally { if (seq === loadSeq) loadingText.value = false }
}
function resolveDirtyChoice(ok: boolean) { if (ok) dirtyDiscard = true; dirtyResolve?.(ok); dirtyResolve = null }
async function saveDocument(): Promise<boolean> {
  if (!textMeta.value || !canEdit.value || saving.value || !isDirty.value) return true
  saving.value = true; conflict.value = ''
  try {
    const savedContent = draft.value
    textMeta.value = await assetryClient.saveTextFile({ itemId: textMeta.value.itemId, content: savedContent, expected: { size: textMeta.value.size, mtimeNs: textMeta.value.mtimeNs, sha256: textMeta.value.sha256 } })
    if (draft.value === savedContent) draft.value = textMeta.value.content
    emit('toast', '文档已保存'); emit('saved'); return true
  } catch (error) {
    const message = error instanceof Error ? error.message : '保存失败'
    conflict.value = /conflict|冲突|modified|changed|外部/i.test(message) ? `文件已被外部修改：${message}` : message
    return false
  } finally { saving.value = false }
}
watch(() => props.activeDetail?.id, async (id, previousId) => {
  if (id === previousId) return
  if (isDirty.value && !dirtyDiscard && !dirtyResolve) {
    const ok = await new Promise<boolean>((resolve) => { dirtyResolve = resolve })
    if (!ok) { emit('navigate-item', previousId ?? ''); return }
  }
  if (id !== props.activeDetail?.id) return
  if (!id || !isTextCandidate.value) clearDocument()
  else void loadDocument(id)
}, { immediate: true })
async function reload() { if (props.activeDetail) await loadDocument(props.activeDetail.id); emit('toast', '已载入磁盘最新版本') }
async function saveCopy() {
  if (!textMeta.value || !canEdit.value || saving.value) return
  saving.value = true
  try { await assetryClient.saveTextFileCopy({ itemId: textMeta.value.itemId, content: draft.value, expected: { size: textMeta.value.size, mtimeNs: textMeta.value.mtimeNs, sha256: textMeta.value.sha256 } }); emit('toast', '草稿已另存为不覆盖原文件的副本'); emit('saved'); await reload() }
  catch (error) { conflict.value = error instanceof Error ? error.message : '另存副本失败' }
  finally { saving.value = false }
}
function listKeydown(event: KeyboardEvent, index: number) {
  if (!['ArrowUp', 'ArrowDown', 'ArrowLeft', 'ArrowRight'].includes(event.key)) return
  const step = event.key === 'ArrowUp' || event.key === 'ArrowLeft' ? -1 : 1
  const target = props.groups[index + step]
  if (target) { event.preventDefault(); emit('navigate-item', target.cover.id); void focusItem(target.cover.id) }
}
async function focusItem(id: string) { listRef.value?.querySelector<HTMLElement>(`[data-item-id="${CSS.escape(id)}"]`)?.focus(); listRef.value?.querySelector<HTMLElement>(`[data-item-id="${CSS.escape(id)}"]`)?.scrollIntoView({ block: 'nearest' }) }
defineExpose({ getContainerEl: () => listRef.value, focusItem, saveIfDirty: saveDocument })
</script>

<template>
  <div class="workbench">
    <section class="doc-list-pane" aria-label="文档列表"><div class="doc-list-head"><button type="button" class="btn btn-subtle" :disabled="!canWrite" @click="emit('create-journal-today')"><IconSvg name="calendar" />今天日记</button><button type="button" class="btn btn-primary" :disabled="!canWrite" @click="emit('open-create-note')"><IconSvg name="plus" />新建笔记</button></div>
      <div ref="listRef" class="doc-list scroller" role="listbox" aria-label="文档条目"><div v-if="loading && !groups.length" class="doc-empty">读取文档列表…</div><div v-else-if="!groups.length" class="doc-empty">当前文件夹暂无文档。</div><button v-for="(group, index) in groups" :key="group.key || group.cover.id" type="button" class="doc-row" :class="{ 'is-selected': selectedIds.has(group.cover.id) }" :data-item-id="group.cover.id" :tabindex="primarySelectedId === group.cover.id || (!primarySelectedId && index === 0) ? 0 : -1" role="option" :aria-selected="selectedIds.has(group.cover.id)" @click="emit('select-item', group.cover.id, $event)" @keydown="listKeydown($event, index)" @dblclick="emit('open-item', group.cover.id)" @contextmenu.prevent="emit('context-menu', { itemId: group.cover.id, x: $event.clientX, y: $event.clientY })"><span class="doc-row-title">{{ group.displayTitle || group.cover.title || '未命名文档' }}</span><span class="doc-row-meta">{{ kindDisplayLabel(group.cover.kind, group.cover.ext) }} · {{ formatTimeShort(group.cover.updatedAt || group.cover.createdAt) }}<template v-if="group.tags.length"> · #{{ group.tags[0] }}</template></span></button></div>
    </section>
    <section class="editor-pane" aria-label="Markdown 工作台"><div v-if="!activeDetail" class="editor-empty"><IconSvg name="note" :size="28" /><p>选择一篇文档开始阅读。</p></div><template v-else><header class="editor-head"><div><h2>{{ activeDetail.title }}</h2><span>{{ activeDetail.relativePath }}</span></div><div class="editor-actions"><span v-if="isDirty" class="dirty-pill">未保存</span><span v-if="!canWrite" class="readonly-pill">只读目录</span><button v-if="canEdit" type="button" class="btn btn-primary" :disabled="!isDirty || saving" @click="saveDocument"><IconSvg name="save" />{{ saving ? '保存中…' : '保存 ⌘S' }}</button><button type="button" class="btn btn-subtle" @click="emit('open-item', activeDetail.id)"><IconSvg name="external" />外部打开</button></div></header>
      <div v-if="conflict" class="conflict-banner" role="alert"><IconSvg name="alert" /><span>{{ conflict }}</span><button type="button" class="btn btn-subtle" @click="reload">重新载入</button><button type="button" class="btn btn-subtle" @click="saveCopy">另存副本</button></div>
      <div v-if="loadingText" class="editor-empty">正在读取 Markdown 正文…</div><div v-else-if="readError" class="editor-empty is-error">{{ readError }}</div><textarea v-else-if="textMeta" v-model="draft" class="md-editor scroller" :readonly="!canEdit" spellcheck="false" aria-label="Markdown 正文" @keydown.meta.s.prevent="saveDocument" @keydown.ctrl.s.prevent="saveDocument" />
      <div v-else class="readonly-preview scroller"><img v-if="previewImageUrl(activeDetail)" :src="previewImageUrl(activeDetail)" :alt="activeDetail.title" decoding="async" /><pre v-else-if="activeDetail.postText || activeDetail.note || activeDetail.ocrText"><code>{{ activeDetail.postText || activeDetail.note || activeDetail.ocrText }}</code></pre><p v-else class="preview-hint">此文件格式暂不支持内嵌文本阅读，可在外部 App 中打开。</p></div>
    </template></section>
    <dialog :ref="(el) => { dirtyDialogRef = el as HTMLDialogElement | null }" class="assetry-dialog dirty-dialog" aria-labelledby="dirty-title" closedby="any" @close="resolveDirtyChoice(false)" @pointerdown="dirtyOutsideDown" @pointerup="dirtyOutsideUp"><h1 id="dirty-title">保存未保存的草稿？</h1><p>切换文档前，请先处理当前编辑内容。</p><div class="dlg-foot"><button type="button" class="btn btn-subtle" autofocus @click="resolveDirtyChoice(true)">保留本次不保存</button><button type="button" class="btn btn-subtle" @click="resolveDirtyChoice(false)">继续编辑</button><button type="button" class="btn btn-primary" @click="saveDocument().then((ok) => { if (ok) resolveDirtyChoice(true) })">保存并切换</button></div></dialog>
  </div>
</template>

<style scoped>
.workbench { flex: 1; min-height: 0; display: grid; grid-template-columns: 260px minmax(0, 1fr); background: var(--surface); }.doc-list-pane { border-right: 1px solid var(--line); background: var(--paper); display: flex; flex-direction: column; min-height: 0; }.doc-list-head { display: flex; gap: 4px; padding: 12px; border-bottom: 1px solid var(--line-subtle); }.doc-list-head .btn { flex: 1; font-size: 11px; padding: 0 8px; }.doc-list { flex: 1; overflow-y: auto; padding: 8px; display: flex; flex-direction: column; gap: 4px; }.doc-row { display: flex; flex-direction: column; gap: 4px; text-align: left; padding: 12px; border-radius: 8px; border: 1px solid transparent; }.doc-row:hover { background: var(--soft); }.doc-row.is-selected { background: var(--surface); border-color: var(--accent); }.doc-row-title { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: 12px; font-weight: 550; }.doc-row-meta { color: var(--muted); font-size: 10px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-variant-numeric: tabular-nums; }.doc-empty { color: var(--muted); padding: 20px; text-align: center; font-size: 12px; }.editor-pane { display: flex; flex-direction: column; min-width: 0; min-height: 0; }.editor-head { padding: 12px 20px; border-bottom: 1px solid var(--line-subtle); display: flex; align-items: center; justify-content: space-between; gap: 12px; }.editor-head > div:first-child { min-width: 0; }.editor-head h2 { margin: 0; font-size: 14px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; text-wrap: balance; }.editor-head span { display: block; color: var(--muted); font-size: 10px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }.editor-actions { display: flex; align-items: center; gap: 4px; flex-shrink: 0; }.editor-actions .btn { font-size: 11px; }.dirty-pill { color: var(--accent); }.readonly-pill { padding: 4px 8px; background: var(--soft); border-radius: 9999px; }.conflict-banner { display: flex; align-items: center; gap: 8px; padding: 8px 20px; background: var(--warn-bg); color: var(--warn); border-bottom: 1px solid var(--warn-border); font-size: 11px; }.conflict-banner > span { flex: 1; min-width: 0; }.conflict-banner .btn { font-size: 10px; }.md-editor { flex: 1; width: 100%; min-height: 0; resize: none; padding: 24px 32px 48px; border: 0; background: var(--surface); color: var(--ink); font-family: ui-monospace, "SF Mono", Menlo, "PingFang SC", monospace; font-size: 13px; line-height: 1.8; outline-offset: -4px; }.md-editor[readonly] { color: var(--ink-secondary); }.editor-empty { flex: 1; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 12px; color: var(--muted); }.is-error { color: var(--danger); }.readonly-preview { flex: 1; overflow-y: auto; padding: 24px; }.readonly-preview img { max-width: 100%; border-radius: 12px; }.readonly-preview pre { white-space: pre-wrap; text-wrap: pretty; font-family: inherit; line-height: 1.7; }.dirty-dialog { width: min(420px, calc(100vw - 32px)); padding: 20px; }.dirty-dialog h1 { font-size: 16px; margin: 0; }.dirty-dialog p { color: var(--muted); font-size: 12px; }.dlg-foot { display: flex; justify-content: flex-end; gap: 8px; }.dlg-foot .btn { font-size: 11px; }
</style>
