<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { assetryClient } from '../api/client'
import type { ItemDetailDTO, ItemGroupDTO, MarkdownASTDTO, MountDTO, TextFileDTO } from '../types/ipc'
import { formatTimeShort, isMountWritable, kindDisplayLabel, previewImageUrl } from '../utils/format'
import { useNativeDialog } from '../utils/dialog'
import IconSvg from './IconSvg.vue'
import MarkdownPreview from './MarkdownPreview'
import AIActionPanel from './AIActionPanel.vue'
const props = defineProps<{
  groups: ItemGroupDTO[]; selectedIds: Set<string>; primarySelectedId: string | null
  activeDetail: ItemDetailDTO | null; activeMount: MountDTO | null; loading: boolean
  libraryReadOnly: boolean
  mounts: MountDTO[]
}>()
const emit = defineEmits<{
  'select-item': [itemId: string, event: MouseEvent | KeyboardEvent]; 'open-item': [itemId: string]
  'context-menu': [payload: { itemId: string; x: number; y: number }]; 'create-journal-today': []
  'open-create-note': []; toast: [message: string]; saved: []; 'navigate-item': [itemId: string]
  'item-updated': [item: ItemDetailDTO]; 'derived-created': [item: ItemDetailDTO]
}>()
const listRef = ref<HTMLElement | null>(null)
const editorRef = ref<HTMLTextAreaElement | null>(null)
const aiToolbarOpen = ref(false)
const aiSelection = ref('')
const aiSelectionStart = ref(0)
const aiSelectionEnd = ref(0)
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
const isMarkdown = computed(() => {
  const rel = props.activeDetail?.relativePath ?? ''
  const ext = props.activeDetail?.ext ?? ''
  return /\.(md|markdown)$/i.test(rel) || /^\.?(md|markdown)$/i.test(ext)
})

// 编辑 / 分屏 / 预览三态（017 M1-B2）：只读目录默认预览；可写目录记住上次模式。
type DocViewMode = 'edit' | 'split' | 'preview'
const DOC_MODE_STORAGE_KEY = 'assetry.docs.viewMode'
const docMode = ref<DocViewMode>('edit')
const initialReveal = ref(false)
let revealTimer = 0
let hasRevealed = false
const previewAst = ref<MarkdownASTDTO | null>(null)
const previewError = ref('')
const previewLoading = ref(false)
let previewSeq = 0
let previewTimer = 0
let fileChangedUnsub: (() => void) | null = null
const draftBytes = computed(() => {
  try { return new TextEncoder().encode(draft.value).length } catch { return draft.value.length }
})
const isLargeText = computed(() => draftBytes.value > 256 * 1024)
const showPreview = computed(() => Boolean(textMeta.value && isMarkdown.value && (docMode.value === 'split' || docMode.value === 'preview')))

function storedDocMode(): DocViewMode | '' {
  try {
    const raw = window.localStorage.getItem(DOC_MODE_STORAGE_KEY)
    return raw === 'edit' || raw === 'split' || raw === 'preview' ? raw : ''
  } catch { return '' }
}
function persistDocMode(mode: DocViewMode) {
  if (!canWrite.value) return
  try { window.localStorage.setItem(DOC_MODE_STORAGE_KEY, mode) } catch { /* 忽略配额异常 */ }
}
function initDocMode() {
  if (!isMarkdown.value) { docMode.value = 'edit'; return }
  if (!canWrite.value) docMode.value = 'preview'
  else docMode.value = storedDocMode() || 'edit'
}
const viewModeRef = ref<HTMLElement | null>(null)
const viewModePillStyle = ref<Record<string, string> | null>(null)
async function measureViewModePill() {
  const container = viewModeRef.value
  if (!container) { viewModePillStyle.value = null; return }
  await nextTick()
  const active = container.querySelector<HTMLElement>('button[aria-selected="true"]')
  if (!active || active.offsetWidth <= 0) { viewModePillStyle.value = null; return }
  viewModePillStyle.value = {
    width: `${active.offsetWidth}px`,
    height: `${active.offsetHeight}px`,
    transform: `translateX(${active.offsetLeft}px)`,
    top: `${active.offsetTop}px`,
  }
}
watch(docMode, () => void measureViewModePill())
watch(() => [isMarkdown.value, Boolean(textMeta.value)] as const, () => void measureViewModePill())
function setDocMode(mode: DocViewMode) {
  docMode.value = mode
  persistDocMode(mode)
  if ((mode === 'split' || mode === 'preview') && textMeta.value) void renderPreviewNow()
}
function onViewModeKeydown(event: KeyboardEvent) {
  if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return
  const modes: DocViewMode[] = ['edit', 'split', 'preview']
  const index = modes.indexOf(docMode.value)
  if (index < 0) return
  event.preventDefault()
  const next = modes[(index + (event.key === 'ArrowRight' ? 1 : -1) + modes.length) % modes.length]
  setDocMode(next)
  void nextTick(() => viewModeRef.value?.querySelector<HTMLButtonElement>('button[aria-selected="true"]')?.focus())
}
async function renderPreviewNow() {
  if (!textMeta.value) return
  const seq = ++previewSeq
  previewLoading.value = true
  previewError.value = ''
  try {
    const ast = await assetryClient.renderMarkdown({ itemId: textMeta.value.itemId, content: draft.value })
    if (seq === previewSeq) previewAst.value = ast
  } catch (error) {
    if (seq === previewSeq) previewError.value = error instanceof Error ? error.message : '预览渲染失败'
  } finally {
    if (seq === previewSeq) previewLoading.value = false
  }
}
function schedulePreview() {
  window.clearTimeout(previewTimer)
  previewTimer = window.setTimeout(() => void renderPreviewNow(), 150)
}
function onPreviewNavigate(itemId: string) { emit('navigate-item', itemId) }
function toggleAIActions() {
  aiToolbarOpen.value = !aiToolbarOpen.value
  if (!aiToolbarOpen.value) return
  const editor = editorRef.value
  const start = editor?.selectionStart ?? draft.value.length
  const end = editor?.selectionEnd ?? start
  aiSelectionStart.value = start
  aiSelectionEnd.value = end
  aiSelection.value = draft.value.slice(start, end) || draft.value
}
function insertAIResult(payload: { output: string; placement: 'selection' | 'end' }) {
  if (!canEdit.value) { emit('toast', '当前文档为只读，无法插入 AI 产出；可复制或另存派生 Markdown'); return }
  const editor = editorRef.value
  const start = payload.placement === 'selection' ? (editor?.selectionStart ?? aiSelectionStart.value) : draft.value.length
  const end = payload.placement === 'selection' ? (editor?.selectionEnd ?? aiSelectionEnd.value) : start
  draft.value = `${draft.value.slice(0, start)}${payload.output}${draft.value.slice(end)}`
  aiToolbarOpen.value = false
  void nextTick(() => {
    const caret = start + payload.output.length
    editorRef.value?.focus()
    editorRef.value?.setSelectionRange(caret, caret)
  })
  emit('toast', '已插入当前草稿，保存后才会写入文件')
}
function onPreviewOpenExternal(url: string) {
  // 桌面端 mygo 默认新窗口策略会把 http(s) 在系统浏览器打开，WebView 本页不跳转；浏览器预览开新标签页。
  window.open(url, '_blank', 'noopener')
}

function clearDocument() { ++loadSeq; ++previewSeq; dirtyDiscard = false; textMeta.value = null; draft.value = ''; readError.value = ''; conflict.value = ''; previewAst.value = null; previewError.value = ''; aiToolbarOpen.value = false; aiSelection.value = ''; aiSelectionStart.value = 0; aiSelectionEnd.value = 0 }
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
watch(() => props.activeDetail?.id, () => { initDocMode() }, { immediate: true })
watch(() => textMeta.value?.itemId, (itemId) => {
  if (itemId && showPreview.value) void renderPreviewNow()
})
watch(draft, () => {
  // 分屏/预览实时同步（防抖 150ms）；大文档 >256 KB 禁用同步，仅手动刷新渲染一次。
  if (!isLargeText.value && showPreview.value) schedulePreview()
})
// 单文件实时监听（017 M1-B1）：跟随实际载入的文档，切换/清空即停（空串）；失败安静忽略防弹窗刷屏。
const watchTargetId = computed(() => (isTextCandidate.value && textMeta.value ? textMeta.value.itemId : ''))
watch(watchTargetId, (id) => { void assetryClient.watchDocument(id).catch(() => {}) }, { flush: 'post' })
onMounted(() => {
  fileChangedUnsub = assetryClient.onFileChanged((event) => {
    if (!textMeta.value || event.itemId !== textMeta.value.itemId) return
    if (isDirty.value) {
      conflict.value = '文件已在外部更新：当前草稿尚未保存，重新载入将丢弃草稿，另存副本可保留两版。'
    } else {
      void loadDocument(event.itemId).then(() => emit('toast', '文件已在外部更新，已自动刷新'))
    }
  })
})
onBeforeUnmount(() => {
  fileChangedUnsub?.()
  window.clearTimeout(previewTimer)
  window.clearTimeout(revealTimer)
  void assetryClient.watchDocument('').catch(() => {})
})
watch(() => props.groups.length, (count) => {
  if (count > 0 && !hasRevealed) {
    hasRevealed = true
    initialReveal.value = true
    window.clearTimeout(revealTimer)
    revealTimer = window.setTimeout(() => { initialReveal.value = false }, 700)
  }
}, { immediate: true })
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
      <div ref="listRef" class="doc-list scroller" :class="{ 'ds-stagger': initialReveal }" role="listbox" aria-label="文档条目"><div v-if="loading && !groups.length" class="doc-empty">读取文档列表…</div><div v-else-if="!groups.length" class="doc-empty">暂无文档</div><button v-for="(group, index) in groups" :key="group.key || group.cover.id" type="button" class="doc-row" :class="{ 'is-selected': selectedIds.has(group.cover.id) }" :data-item-id="group.cover.id" :tabindex="primarySelectedId === group.cover.id || (!primarySelectedId && index === 0) ? 0 : -1" role="option" :aria-selected="selectedIds.has(group.cover.id)" @click="emit('select-item', group.cover.id, $event)" @keydown="listKeydown($event, index)" @dblclick="emit('open-item', group.cover.id)" @contextmenu.prevent="emit('context-menu', { itemId: group.cover.id, x: $event.clientX, y: $event.clientY })"><span class="doc-row-title">{{ group.displayTitle || group.cover.title || '未命名文档' }}</span><span class="doc-row-meta">{{ kindDisplayLabel(group.cover.kind, group.cover.ext) }} · {{ formatTimeShort(group.cover.updatedAt || group.cover.createdAt) }}<template v-if="group.tags.length"> · #{{ group.tags[0] }}</template></span></button></div>
    </section>
    <section class="editor-pane" aria-label="Markdown 工作台"><div v-if="!activeDetail" class="editor-empty"><IconSvg name="note" :size="28" /><p>选择一篇文档</p></div><template v-else><header class="editor-head"><div :title="activeDetail.relativePath"><h2>{{ activeDetail.title }}</h2></div><div class="editor-actions"><button type="button" class="btn btn-subtle" :class="{ 'is-active': aiToolbarOpen }" :aria-expanded="aiToolbarOpen" @click="toggleAIActions"><IconSvg name="spark" />AI 动作</button><div v-if="isMarkdown && textMeta" ref="viewModeRef" class="view-mode-switch ds-segments" role="tablist" aria-label="文档视图模式" @keydown="onViewModeKeydown"><span v-if="viewModePillStyle" class="ds-segment-pill" aria-hidden="true" :style="viewModePillStyle" /><button type="button" role="tab" :aria-selected="docMode === 'edit'" :class="{ 'is-active': docMode === 'edit' }" @click="setDocMode('edit')">编辑</button><button type="button" role="tab" :aria-selected="docMode === 'split'" :class="{ 'is-active': docMode === 'split' }" @click="setDocMode('split')">分屏</button><button type="button" role="tab" :aria-selected="docMode === 'preview'" :class="{ 'is-active': docMode === 'preview' }" @click="setDocMode('preview')">预览</button></div><span v-if="isDirty" class="dirty-pill">未保存</span><span v-if="!canWrite" class="readonly-pill">只读目录</span><button v-if="canEdit" type="button" class="btn btn-primary" :disabled="!isDirty || saving" @click="saveDocument"><IconSvg name="save" />{{ saving ? '保存中…' : '保存 ⌘S' }}</button><button type="button" class="btn btn-subtle" @click="emit('open-item', activeDetail.id)"><IconSvg name="external" />外部打开</button></div></header>
      <section v-if="aiToolbarOpen" class="editor-ai-panel"><AIActionPanel :item="activeDetail" :mounts="mounts" :library-read-only="libraryReadOnly" :read-only="!canEdit" :selection-text="aiSelection" :selection-start="aiSelectionStart" :selection-end="aiSelectionEnd" :allow-note-append="false" :allow-insert="true" compact @toast="emit('toast', $event)" @item-updated="emit('item-updated', $event)" @derived-created="emit('derived-created', $event)" @insert-output="insertAIResult" /></section>
      <div v-if="conflict" class="conflict-banner" role="alert"><IconSvg name="alert" /><span>{{ conflict }}</span><button type="button" class="btn btn-subtle" @click="reload">重新载入</button><button type="button" class="btn btn-subtle" @click="saveCopy">另存副本</button></div>
      <div v-if="loadingText" class="editor-empty">正在读取 Markdown 正文…</div><div v-else-if="readError" class="editor-empty is-error">{{ readError }}</div><template v-else-if="textMeta"><div v-if="showPreview && docMode === 'split'" class="editor-split"><textarea ref="editorRef" v-model="draft" class="md-editor scroller" :readonly="!canEdit" spellcheck="false" aria-label="Markdown 正文" @keydown.meta.s.prevent="saveDocument" @keydown.ctrl.s.prevent="saveDocument" /><div class="preview-pane"><div v-if="isLargeText" class="preview-stale-bar"><span>文档较大，已暂停实时预览</span><button type="button" class="btn btn-subtle" @click="renderPreviewNow">刷新预览</button></div><MarkdownPreview class="preview-scroll scroller" :ast="previewAst" :loading="previewLoading" :error="previewError" @navigate-item="onPreviewNavigate" @open-external="onPreviewOpenExternal" /></div></div><div v-else-if="showPreview" class="preview-pane is-full"><div v-if="isLargeText" class="preview-stale-bar"><span>文档较大，已暂停实时预览</span><button type="button" class="btn btn-subtle" @click="renderPreviewNow">刷新预览</button></div><MarkdownPreview class="preview-scroll scroller" :ast="previewAst" :loading="previewLoading" :error="previewError" @navigate-item="onPreviewNavigate" @open-external="onPreviewOpenExternal" /></div><textarea v-else ref="editorRef" v-model="draft" class="md-editor scroller" :readonly="!canEdit" spellcheck="false" aria-label="Markdown 正文" @keydown.meta.s.prevent="saveDocument" @keydown.ctrl.s.prevent="saveDocument" /></template>
      <div v-else class="readonly-preview scroller"><img v-if="previewImageUrl(activeDetail)" :src="previewImageUrl(activeDetail)" :alt="activeDetail.title" decoding="async" /><pre v-else-if="activeDetail.postText || activeDetail.note || activeDetail.ocrText"><code>{{ activeDetail.postText || activeDetail.note || activeDetail.ocrText }}</code></pre><p v-else class="preview-hint">此格式暂不支持内嵌预览</p></div>
    </template></section>
    <dialog :ref="(el) => { dirtyDialogRef = el as HTMLDialogElement | null }" class="assetry-dialog dirty-dialog" aria-labelledby="dirty-title" closedby="any" @close="resolveDirtyChoice(false)" @pointerdown="dirtyOutsideDown" @pointerup="dirtyOutsideUp"><h1 id="dirty-title">保存未保存的草稿？</h1><div class="dlg-foot"><button type="button" class="btn btn-subtle" autofocus @click="resolveDirtyChoice(true)">暂不保存</button><button type="button" class="btn btn-subtle" @click="resolveDirtyChoice(false)">继续编辑</button><button type="button" class="btn btn-primary" @click="saveDocument().then((ok) => { if (ok) resolveDirtyChoice(true) })">保存并切换</button></div></dialog>
  </div>
</template>

<style scoped>
.workbench { flex: 1; min-height: 0; display: grid; grid-template-columns: 248px minmax(0, 1fr); background: var(--ds-background-primary); }
.doc-list-pane { border-right: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-background-secondary); display: flex; flex-direction: column; min-height: 0; }
.editor-ai-panel { flex-shrink: 0; max-height: min(480px, 55vh); overflow-y: auto; padding: var(--ds-space-lg) var(--ds-space-xl); border-bottom: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-background-secondary); }
.editor-actions .btn.is-active { color: var(--ds-accent-foreground); background: var(--ds-accent-tint); }
.doc-list-head { display: flex; gap: var(--ds-space-sm); padding: var(--ds-space-lg); border-bottom: var(--ds-border-width) solid var(--ds-border-subtle); }
.doc-list-head .btn { flex: 1; font-size: var(--ds-text-mini); padding-inline: var(--ds-space-sm); }
.doc-list { flex: 1; overflow-y: auto; padding: var(--ds-space-sm); display: flex; flex-direction: column; gap: var(--ds-space-xs); }
.doc-row { display: flex; flex-direction: column; align-items: stretch; justify-content: flex-start; gap: var(--ds-space-xs); text-align: left; padding: var(--ds-space-sm) var(--ds-space-md); border-radius: var(--ds-radius-md); border: var(--ds-border-width) solid transparent; transition: background-color var(--ds-duration-fast), border-color var(--ds-duration-fast), transform var(--ds-duration-release) var(--ds-easing-spring-ui); }
.doc-row:hover { background: var(--ds-surface-primary); }
.doc-row.is-selected { background: var(--ds-background-elevated); border-color: var(--ds-border-subtle); }
.doc-row-title { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--ds-text-body); font-weight: var(--ds-weight-medium); }
.doc-row-meta { color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-variant-numeric: tabular-nums; }
.doc-empty { color: var(--ds-foreground-tertiary); padding: var(--ds-space-xl); text-align: center; font-size: var(--ds-text-body); }
.editor-pane { display: flex; flex-direction: column; min-width: 0; min-height: 0; }
.editor-head { min-height: 56px; padding: var(--ds-space-md) var(--ds-space-xl); border-bottom: var(--ds-border-width) solid var(--ds-border-subtle); display: flex; align-items: center; justify-content: space-between; gap: var(--ds-space-lg); }
.editor-head > div:first-child { min-width: 0; }
.editor-head h2 { margin: 0; font-size: var(--ds-text-heading); font-weight: var(--ds-weight-semibold); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; text-wrap: balance; }
.editor-actions { display: flex; align-items: center; gap: var(--ds-space-sm); flex-shrink: 0; }
.editor-actions .btn { font-size: var(--ds-text-mini); }
.dirty-pill { display: inline-flex; align-items: center; gap: 6px; color: var(--ds-accent-foreground); font-size: var(--ds-text-mini); }
.dirty-pill::before { content: ''; width: 6px; height: 6px; border-radius: var(--ds-radius-full); background: var(--ds-accent); flex-shrink: 0; }
.readonly-pill { padding: var(--ds-space-xs) var(--ds-space-md); background: var(--ds-surface-secondary); color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); border-radius: var(--ds-radius-full); }
.conflict-banner { display: flex; align-items: center; gap: var(--ds-space-md); padding: var(--ds-space-sm) var(--ds-space-xl); background: var(--ds-gold-tint); color: var(--ds-gold-foreground); border-bottom: var(--ds-border-width) solid var(--ds-gold-border); font-size: var(--ds-text-mini); }
.conflict-banner > span:not(.icon-svg) { flex: 1; min-width: 0; }
.conflict-banner .btn { font-size: var(--ds-text-mini); }
.md-editor { flex: 1; width: 100%; min-height: 0; resize: none; padding: var(--ds-space-xl) 32px 48px; border: 0; background: var(--ds-background-primary); color: var(--ds-foreground-primary); font-family: var(--ds-code-font-family); font-size: var(--ds-text-body); line-height: 1.8; outline-offset: calc(var(--ds-focus-offset) * -2); }
.md-editor[readonly] { color: var(--ds-foreground-secondary); }
.view-mode-switch { display: flex; padding: var(--ds-space-xs); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-lg); background: var(--ds-surface-primary); gap: var(--ds-space-xs); }
.view-mode-switch button { padding: var(--ds-space-xs) var(--ds-space-md); border-radius: var(--ds-radius-md); font-size: var(--ds-text-mini); color: var(--ds-foreground-tertiary); transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), color var(--ds-duration-fast) var(--ds-easing-standard); }
.view-mode-switch button.is-active { background: transparent; color: var(--ds-foreground-primary); }
.view-mode-switch .ds-segment-pill { top: 4px; height: 24px; border-radius: var(--ds-radius-md); }
.editor-split { flex: 1; min-height: 0; display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); }
.editor-split .md-editor { min-width: 0; border-right: var(--ds-border-width) solid var(--ds-border-subtle); }
.preview-pane { flex: 1; min-height: 0; min-width: 0; display: flex; flex-direction: column; background: var(--ds-background-primary); }
.preview-pane.is-full { flex: 1; }
.preview-scroll { flex: 1; min-height: 0; overflow-y: auto; padding: var(--ds-space-xl) 32px 48px; }
.preview-stale-bar { display: flex; align-items: center; gap: var(--ds-space-md); padding: var(--ds-space-sm) var(--ds-space-lg); border-bottom: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-background-secondary); color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); flex-shrink: 0; }
.preview-stale-bar .btn { font-size: var(--ds-text-mini); min-height: var(--ds-size-xs); margin-left: auto; }
:deep(.md-body) { max-width: 760px; margin: 0 auto; font-size: 14px; line-height: 1.72; color: var(--ds-foreground-primary); text-wrap: pretty; }
:deep(.md-body h1), :deep(.md-body h2), :deep(.md-body h3), :deep(.md-body h4), :deep(.md-body h5), :deep(.md-body h6) { margin: 28px 0 12px; line-height: 1.4; font-weight: var(--ds-weight-semibold); text-wrap: balance; }
:deep(.md-h1) { font-size: 24px; letter-spacing: -0.02em; line-height: 1.25; } :deep(.md-h2) { font-size: 18px; } :deep(.md-h3) { font-size: 16px; } :deep(.md-h4), :deep(.md-h5), :deep(.md-h6) { font-size: 14px; }
:deep(.md-body p) { margin: 0 0 16px; }
:deep(.md-body ul), :deep(.md-body ol) { margin: 0 0 16px; padding-left: 24px; }
:deep(.md-body li) { margin: 4px 0; }
:deep(.md-task-item) { list-style: none; display: flex; align-items: baseline; gap: 8px; }
:deep(.md-task) { margin: 0; flex-shrink: 0; vertical-align: -2px; }
:deep(.md-body blockquote) { margin: 0 0 16px; padding: 4px 16px; border-left: 3px solid var(--ds-border-strong); color: var(--ds-foreground-secondary); }
:deep(.md-alert) { margin: 0 0 16px; padding: 12px 16px; border: 1px solid var(--ds-border-strong); border-left: 3px solid var(--ds-accent); border-radius: var(--ds-radius-md); background: var(--ds-surface-primary); }
:deep(.md-alert.is-tip) { border-left-color: var(--ds-green); }
:deep(.md-alert.is-warning) { border-left-color: var(--ds-gold-foreground); }
:deep(.md-alert.is-caution) { border-left-color: var(--ds-danger-foreground); }
:deep(.md-alert-title) { font-size: 14px; font-weight: 600; margin-bottom: 4px; }
:deep(.md-alert.is-tip .md-alert-title) { color: var(--ds-green); }
:deep(.md-alert.is-warning .md-alert-title) { color: var(--ds-gold-foreground); }
:deep(.md-alert.is-caution .md-alert-title) { color: var(--ds-danger-foreground); }
:deep(.md-codeblock) { position: relative; margin: 0 0 16px; border: 1px solid var(--ds-border-strong); border-radius: var(--ds-radius-lg); background: var(--ds-surface-primary); overflow: hidden; }
:deep(.md-code-lang) { position: absolute; top: 8px; right: 12px; font-size: 12px; color: var(--ds-foreground-secondary); font-variant-numeric: tabular-nums; }
:deep(.md-codeblock pre) { margin: 0; padding: 16px; overflow-x: auto; font-family: var(--ds-code-font-family); font-size: 14px; line-height: 1.7; }
:deep(.md-inline-code) { padding: 0 4px; border-radius: var(--ds-radius-md); background: var(--ds-surface-primary); font-family: var(--ds-code-font-family); font-size: 0.92em; }
:deep(.md-table-wrap) { overflow-x: auto; margin: 0 0 16px; }
:deep(.md-table) { border-collapse: collapse; font-size: 14px; font-variant-numeric: tabular-nums; }
:deep(.md-table th), :deep(.md-table td) { border: 1px solid var(--ds-border-strong); padding: 8px 12px; text-align: left; white-space: nowrap; min-width: 2em; }
:deep(.md-table th) { background: var(--ds-surface-primary); font-weight: 600; }
:deep(.md-hr) { border: 0; border-top: 1px solid var(--ds-border-strong); margin: 24px 0; }
:deep(.md-link) { color: var(--ds-accent); text-decoration: underline; text-underline-offset: 2px; cursor: pointer; }
:deep(.md-link:hover) { color: var(--ds-accent-hover); }
:deep(.md-img) { display: block; max-width: 100%; height: auto; border-radius: var(--ds-radius-xl); margin: 0 0 16px; }
:deep(.md-img-blocked), :deep(.md-img-unresolved) { margin: 0 0 16px; padding: 16px; border: 1px dashed var(--ds-border-strong); border-radius: var(--ds-radius-md); color: var(--ds-foreground-secondary); font-size: 14px; display: flex; flex-direction: column; gap: 4px; }
:deep(.md-state) { color: var(--ds-foreground-secondary); font-size: 14px; padding: 8px 0; }
:deep(.md-state.is-error) { color: var(--ds-danger-foreground); }
@media (prefers-reduced-motion: no-preference) { .view-mode-switch button { transition-property: background-color, color; } }
.editor-empty { flex: 1; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 16px; color: var(--ds-foreground-secondary); }
.is-error { color: var(--ds-danger-foreground); }
.readonly-preview { flex: 1; overflow-y: auto; padding: 24px; }
.readonly-preview img { max-width: 100%; border-radius: 12px; }
.readonly-preview pre { white-space: pre-wrap; text-wrap: pretty; font-family: inherit; line-height: 1.7; }
.dirty-dialog { width: min(420px, calc(100vw - 32px)); padding: 24px; gap: 24px; }
.dirty-dialog h1 { font-size: var(--ds-text-title); font-weight: var(--ds-weight-semibold); margin: 0; }
.dlg-foot { display: flex; justify-content: flex-end; gap: 8px; }
.dlg-foot .btn { font-size: var(--ds-text-small); }
</style>
