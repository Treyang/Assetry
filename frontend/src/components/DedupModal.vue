<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { assetryClient } from '../api/client'
import type { AISettings, DuplicateGroupDTO, DuplicateItemDTO, DuplicateMergePreviewDTO, DuplicateScanDTO } from '../types/ipc'
import { formatBytes } from '../utils/format'
import { useNativeDialog } from '../utils/dialog'
import {
  dedupAIConfigured, dedupCanAskAI, dedupDefaultKeepUid, dedupDiffLines, dedupGroupSummary,
  dedupKeepSelectable, dedupNeedsInPlaceConfirm, dedupProtectedLabel, dedupRemoveCandidates,
  dedupScanSummary, dedupSpaceText,
} from '../utils/dedup'
import IconSvg from './IconSvg.vue'

const props = defineProps<{ open: boolean; libraryReadOnly: boolean }>()
const emit = defineEmits<{ close: []; toast: [message: string]; changed: [] }>()

const dlg = useNativeDialog(() => props.open)
const scan = ref<DuplicateScanDTO | null>(null)
const loading = ref(false), running = ref(false), batchRunning = ref(false), errorText = ref('')
const expandedSHA = ref('')
const keepByGroup = ref<Record<string, string>>({})
const previewByGroup = ref<Record<string, DuplicateMergePreviewDTO | null>>({})
const previewLoading = ref('')
const confirmInPlaceByGroup = ref<Record<string, boolean>>({})
const aiNoteByGroup = ref<Record<string, { note: string; model: string } | null>>({})
const aiLoading = ref('')
const noteOverrideByGroup = ref<Record<string, string>>({})
const aiConfigured = ref(false)
let scanSeq = 0, previewSeq = 0

const summary = computed(() => dedupScanSummary(scan.value))
const groups = computed(() => scan.value?.groups ?? [])
const canBatch = computed(() => Boolean(scan.value && scan.value.safeGroupCount > 0 && !props.libraryReadOnly && !running.value && !batchRunning.value && !loading.value))

function keepUid(group: DuplicateGroupDTO): string {
  return keepByGroup.value[group.sha256] || dedupDefaultKeepUid(group)
}
function removeIds(group: DuplicateGroupDTO): string[] {
  return dedupRemoveCandidates(group, keepUid(group)).map((item) => item.id)
}
function needsInPlace(group: DuplicateGroupDTO): boolean {
  return dedupNeedsInPlaceConfirm(group, keepUid(group))
}
function previewOf(group: DuplicateGroupDTO): DuplicateMergePreviewDTO | null {
  return previewByGroup.value[group.sha256] ?? null
}
function finalNote(group: DuplicateGroupDTO): string {
  return noteOverrideByGroup.value[group.sha256] ?? previewOf(group)?.mergedNote ?? ''
}
function canMerge(group: DuplicateGroupDTO): boolean {
  const preview = previewOf(group)
  if (!preview || !preview.canMerge || props.libraryReadOnly || running.value || !removeIds(group).length) return false
  return !preview.requiresInPlaceConfirm || Boolean(confirmInPlaceByGroup.value[group.sha256])
}
function canAskAI(group: DuplicateGroupDTO): boolean {
  const preview = previewOf(group)
  return dedupCanAskAI(aiConfigured.value, Boolean(preview?.noteChanged)) && !aiLoading.value && !running.value
}
function aiDiff(group: DuplicateGroupDTO) {
  const note = aiNoteByGroup.value[group.sha256]
  return note ? dedupDiffLines(previewOf(group)?.mergedNote ?? '', note.note) : []
}

async function loadScan() {
  const mine = ++scanSeq
  loading.value = true; errorText.value = ''
  try {
    const next = await assetryClient.scanDuplicates()
    if (mine !== scanSeq) return
    scan.value = next
    const keeps: Record<string, string> = {}
    for (const group of next.groups ?? []) keeps[group.sha256] = dedupDefaultKeepUid(group)
    keepByGroup.value = keeps
    previewByGroup.value = {}; confirmInPlaceByGroup.value = {}; aiNoteByGroup.value = {}; noteOverrideByGroup.value = {}
    if (expandedSHA.value && !next.groups.some((g) => g.sha256 === expandedSHA.value)) expandedSHA.value = ''
  } catch (err) {
    if (mine === scanSeq) { scan.value = null; errorText.value = err instanceof Error && err.message ? err.message : '扫描重复文件失败' }
  } finally {
    if (mine === scanSeq) loading.value = false
  }
}

async function loadAIConfig() {
  try {
    const resp = await assetryClient.getAISettings()
    aiConfigured.value = dedupAIConfigured((resp as { settings?: AISettings }).settings?.features)
  } catch { aiConfigured.value = false }
}

async function ensurePreview(group: DuplicateGroupDTO) {
  if (!removeIds(group).length) return
  const mine = ++previewSeq
  previewLoading.value = group.sha256
  try {
    const preview = await assetryClient.previewDuplicateMerge(keepUid(group), removeIds(group))
    if (mine === previewSeq) previewByGroup.value = { ...previewByGroup.value, [group.sha256]: preview }
  } catch (err) {
    errorText.value = err instanceof Error && err.message ? err.message : '预览合并结果失败'
  } finally {
    if (mine === previewSeq) previewLoading.value = ''
  }
}

function toggleGroup(group: DuplicateGroupDTO) {
  if (expandedSHA.value === group.sha256) { expandedSHA.value = ''; return }
  expandedSHA.value = group.sha256
  aiNoteByGroup.value = { ...aiNoteByGroup.value, [group.sha256]: null }
  noteOverrideByGroup.value = { ...noteOverrideByGroup.value, [group.sha256]: '' }
  void ensurePreview(group)
}
function pickKeep(group: DuplicateGroupDTO, item: DuplicateItemDTO) {
  if (!dedupKeepSelectable(group, item)) return
  if (keepUid(group) === item.uid) return
  keepByGroup.value = { ...keepByGroup.value, [group.sha256]: item.uid }
  confirmInPlaceByGroup.value = { ...confirmInPlaceByGroup.value, [group.sha256]: false }
  aiNoteByGroup.value = { ...aiNoteByGroup.value, [group.sha256]: null }
  noteOverrideByGroup.value = { ...noteOverrideByGroup.value, [group.sha256]: '' }
  void ensurePreview(group)
}
function setConfirmInPlace(group: DuplicateGroupDTO, value: boolean) {
  confirmInPlaceByGroup.value = { ...confirmInPlaceByGroup.value, [group.sha256]: value }
}

async function mergeGroup(group: DuplicateGroupDTO) {
  if (!canMerge(group)) return
  running.value = true; errorText.value = ''
  try {
    const result = await assetryClient.mergeDuplicateGroup({
      keepId: keepUid(group), removeIds: removeIds(group),
      confirmInPlace: needsInPlace(group), noteOverride: noteOverrideByGroup.value[group.sha256] || '',
    })
    if (result.status === 'performed') {
      emit('toast', result.message || `已移除 ${result.removed} 个副本（⌘Z 可撤回）`)
      emit('changed')
      expandedSHA.value = ''
      await loadScan()
      return
    }
    if (result.status === 'needs_confirm') { errorText.value = result.message; return }
    errorText.value = result.message || '合并未执行'
  } catch (err) {
    errorText.value = err instanceof Error && err.message ? err.message : '合并重复项失败'
  } finally { running.value = false }
}

async function batchMerge() {
  if (!canBatch.value) return
  batchRunning.value = true; errorText.value = ''
  try {
    const result = await assetryClient.batchMergeSafeDuplicates()
    emit('toast', result.message || '一键去重已完成')
    emit('changed')
    expandedSHA.value = ''
    await loadScan()
  } catch (err) {
    errorText.value = err instanceof Error && err.message ? err.message : '一键去重失败'
  } finally { batchRunning.value = false }
}

async function askAI(group: DuplicateGroupDTO) {
  if (!canAskAI(group)) return
  aiLoading.value = group.sha256; errorText.value = ''
  try {
    const result = await assetryClient.aiMergeDuplicateNotes(keepUid(group), removeIds(group))
    aiNoteByGroup.value = { ...aiNoteByGroup.value, [group.sha256]: result }
  } catch (err) {
    errorText.value = err instanceof Error && err.message ? err.message : 'AI 整理失败'
  } finally { aiLoading.value = '' }
}
function adoptAI(group: DuplicateGroupDTO) {
  const note = aiNoteByGroup.value[group.sha256]
  if (!note) return
  noteOverrideByGroup.value = { ...noteOverrideByGroup.value, [group.sha256]: note.note }
  emit('toast', '已采用 AI 整理结果，合并时写入备注')
}
function discardAI(group: DuplicateGroupDTO) {
  aiNoteByGroup.value = { ...aiNoteByGroup.value, [group.sha256]: null }
  noteOverrideByGroup.value = { ...noteOverrideByGroup.value, [group.sha256]: '' }
}

watch(() => props.open, (open) => {
  if (!open) { expandedSHA.value = ''; errorText.value = ''; return }
  void loadScan()
  void loadAIConfig()
}, { immediate: true })
</script>

<template>
  <dialog :ref="dlg.dialogRef" class="assetry-dialog dedup-modal" aria-labelledby="dedup-title" closedby="any" @close="emit('close')" @pointerdown="dlg.outsideDown" @pointerup="dlg.outsideUp">
    <header class="dlg-head">
      <h1 id="dedup-title">去重</h1>
      <button type="button" class="icon-btn" aria-label="关闭" data-tooltip="关闭" @click="emit('close')"><IconSvg name="close" /></button>
    </header>
    <div class="dlg-body scroller">
      <p class="dedup-desc">只比较资产库里的普通文件（按字节 sha256 精确比对），收藏夹与截屏不参与。</p>
      <p v-if="errorText" class="dedup-error" role="alert">{{ errorText }}</p>
      <section class="dedup-summary" aria-live="polite">
        <strong>{{ loading ? '正在扫描重复文件…' : summary }}</strong>
        <span v-if="scan && scan.hashed > 0" class="dedup-meta">本次补算 {{ scan.hashed }} 个文件的指纹</span>
        <span v-if="scan && scan.skipped > 0" class="dedup-meta">已跳过 {{ scan.skipped }} 个离线或不可读文件</span>
      </section>
      <div class="dedup-actions">
        <button type="button" class="btn btn-primary" :disabled="!canBatch" data-tooltip="只处理无受保护项、且不含库内原文件的重复组" @click="batchMerge">{{ batchRunning ? '正在去重…' : `一键去重（安全项 ${scan?.safeGroupCount ?? 0} 组）` }}</button>
        <button type="button" class="btn btn-subtle" :disabled="loading || running" @click="loadScan">重新扫描</button>
      </div>
      <p v-if="scan && scan.removableCount > 0" class="dedup-honest">{{ dedupSpaceText(scan.removableCount, scan.removableBytes) }}</p>
      <ul class="dedup-groups">
        <li v-for="group in groups" :key="group.sha256" class="dedup-group">
          <div class="dedup-group-head">
            <button type="button" class="dedup-group-toggle" :aria-expanded="expandedSHA === group.sha256" @click="toggleGroup(group)">
              <IconSvg name="copy" :size="15" disable-motion />
              <span class="dedup-group-title">{{ dedupGroupSummary(group) }}</span>
              <span v-if="group.protectedOnly" class="dedup-tag is-protected">受保护，仅展示</span>
              <span v-else-if="group.safeToBulkMerge" class="dedup-tag">安全项</span>
            </button>
            <span class="dedup-group-bytes">{{ formatBytes(group.sizeBytes) }} / 个</span>
          </div>
          <ul class="dedup-items">
            <li v-for="item in group.items" :key="item.id" class="dedup-item" :class="{ 'is-protected': item.protected, 'is-keep': keepUid(group) === item.uid }">
              <label class="dedup-keep">
                <input
                  type="radio" :name="`dedup-keep-${group.sha256}`" :value="item.uid" :checked="keepUid(group) === item.uid"
                  :disabled="!dedupKeepSelectable(group, item)"
                  :aria-label="`保留 ${item.title}`"
                  @change="pickKeep(group, item)"
                />
              </label>
              <span class="dedup-item-main">
                <span class="dedup-item-title">{{ item.title || item.relPath || item.uid }}</span>
                <span class="dedup-item-meta">
                  <span>{{ item.mountName || '库内' }}</span>
                  <span v-if="item.relPath" class="dedup-path">{{ item.relPath }}</span>
                  <span v-if="item.inPlace" class="dedup-tag is-warn">库内原文件</span>
                  <span v-if="item.treePinned" class="dedup-tag">资产树精选</span>
                  <span v-if="item.protected && !item.treePinned" class="dedup-tag is-protected">{{ dedupProtectedLabel(item) }}</span>
                  <span v-if="item.tagCount" class="dedup-tag">{{ item.tagCount }} 标签</span>
                  <span v-if="item.hasRelations" class="dedup-tag">有血缘</span>
                </span>
              </span>
            </li>
          </ul>
          <div v-if="expandedSHA === group.sha256" class="dedup-panel">
            <p v-if="previewLoading === group.sha256" class="dedup-meta">正在预览合并结果…</p>
            <template v-else-if="previewOf(group)">
              <p v-if="!previewOf(group)!.canMerge" class="dedup-error">{{ previewOf(group)!.problem }}</p>
              <div class="dedup-preview-block">
                <span class="dedup-preview-label">合并后标签</span>
                <p class="dedup-preview-text">{{ (previewOf(group)!.mergedTags ?? []).join(' · ') || '无' }}</p>
              </div>
              <div class="dedup-preview-block">
                <span class="dedup-preview-label">合并后备注{{ noteOverrideByGroup[group.sha256] ? '（已采用 AI 整理）' : '（离线增量合并）' }}</span>
                <pre class="dedup-note">{{ finalNote(group) || '无' }}</pre>
              </div>
              <p v-if="previewOf(group)!.appendedSources.length" class="dedup-meta">补充出处已记入备注：{{ previewOf(group)!.appendedSources.length }} 条</p>
              <p v-if="previewOf(group)!.relations > 0" class="dedup-meta">{{ previewOf(group)!.relations }} 条血缘引用将改挂到保留项</p>
              <div v-if="aiNoteByGroup[group.sha256]" class="dedup-ai-preview">
                <span class="dedup-preview-label">AI 整理预览（{{ aiNoteByGroup[group.sha256]!.model || '模型' }}）</span>
                <ul class="dedup-diff">
                  <li v-for="(line, idx) in aiDiff(group)" :key="idx" :class="`is-${line.kind}`">{{ line.kind === 'added' ? '＋' : '＝' }} {{ line.text }}</li>
                </ul>
                <div class="dedup-panel-actions">
                  <button type="button" class="btn btn-subtle" @click="discardAI(group)">不用</button>
                  <button type="button" class="btn btn-primary" @click="adoptAI(group)">采用</button>
                </div>
              </div>
              <div v-else-if="canAskAI(group)" class="dedup-panel-actions">
                <button type="button" class="btn btn-subtle" :disabled="aiLoading === group.sha256" @click="askAI(group)">{{ aiLoading === group.sha256 ? 'AI 正在整理…' : 'AI 整理重复意思' }}</button>
              </div>
              <label v-if="needsInPlace(group)" class="dedup-confirm">
                <input type="checkbox" :checked="Boolean(confirmInPlaceByGroup[group.sha256])" @change="setConfirmInPlace(group, ($event.target as HTMLInputElement).checked)" />
                <span>我确认把库内原文件移入系统废纸篓（⌘Z 可撤回）</span>
              </label>
              <p class="dedup-honest">{{ dedupSpaceText(removeIds(group).length, removeIds(group).length * group.sizeBytes) }}</p>
              <div class="dedup-panel-actions">
                <button type="button" class="btn btn-subtle" @click="expandedSHA = ''">取消</button>
                <button type="button" class="btn btn-primary" :disabled="!canMerge(group)" @click="mergeGroup(group)">{{ running ? '正在合并…' : `合并并移除 ${removeIds(group).length} 个副本` }}</button>
              </div>
            </template>
          </div>
        </li>
      </ul>
      <p v-if="!loading && !groups.length" class="dedup-empty">没有发现字节完全相同的重复文件。</p>
      <footer class="dlg-foot">
        <button type="button" class="btn btn-subtle" @click="emit('close')">关闭</button>
      </footer>
    </div>
  </dialog>
</template>

<style scoped>
.dedup-modal { width: min(680px, calc(100vw - 32px)); }
.dlg-head { display: flex; justify-content: space-between; align-items: center; padding: 20px 24px 12px; }
.dlg-head h1 { margin: 0; font-size: var(--ds-text-title); font-weight: var(--ds-weight-semibold); }
.dlg-body { padding: 8px 24px 24px; display: flex; flex-direction: column; gap: 12px; overflow-y: auto; min-height: 0; }
.dedup-desc, .dedup-honest, .dedup-meta { margin: 0; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); line-height: 1.6; }
.dedup-error { margin: 0; color: var(--ds-danger-foreground); font-size: var(--ds-text-mini); }
.dedup-summary { display: flex; flex-direction: column; gap: 4px; padding: 12px 16px; border-radius: var(--ds-radius-lg); background: var(--ds-surface-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); }
.dedup-summary strong { font-size: var(--ds-text-body); font-weight: var(--ds-weight-medium); color: var(--ds-foreground-primary); }
.dedup-actions, .dedup-panel-actions { display: flex; justify-content: flex-end; gap: 8px; flex-wrap: wrap; }
.dedup-groups { margin: 0; padding: 0; list-style: none; display: flex; flex-direction: column; gap: 8px; }
.dedup-group { border-radius: var(--ds-radius-lg); border: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-background-elevated); overflow: hidden; }
.dedup-group-head { display: flex; align-items: center; gap: 8px; padding: 8px 12px 8px 4px; }
.dedup-group-toggle { flex: 1; min-width: 0; display: flex; align-items: center; gap: 8px; padding: 4px 8px; border-radius: var(--ds-radius-md); text-align: left; color: var(--ds-foreground-primary); }
.dedup-group-toggle:hover { background: var(--ds-surface-primary); }
.dedup-group-title { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--ds-text-small); }
.dedup-group-bytes { flex: none; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); font-variant-numeric: tabular-nums; }
.dedup-items { margin: 0; padding: 0 12px 10px; list-style: none; display: flex; flex-direction: column; gap: 2px; }
.dedup-item { display: flex; align-items: flex-start; gap: 8px; padding: 6px 8px; border-radius: var(--ds-radius-md); }
.dedup-item.is-keep { background: var(--ds-accent-tint); }
.dedup-item.is-protected { opacity: .86; }
.dedup-keep { display: inline-flex; align-items: center; padding-top: 2px; }
.dedup-item-main { min-width: 0; display: flex; flex-direction: column; gap: 2px; }
.dedup-item-title { font-size: var(--ds-text-small); color: var(--ds-foreground-primary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.dedup-item-meta { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); }
.dedup-path { max-width: 260px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.dedup-tag { padding: 0 6px; border-radius: var(--ds-radius-sm); background: var(--ds-surface-secondary); color: var(--ds-foreground-secondary); font-size: var(--ds-text-micro); line-height: 1.6; }
.dedup-tag.is-protected { background: var(--ds-gold-tint); color: var(--ds-gold-foreground); }
.dedup-tag.is-warn { background: var(--ds-accent-tint); color: var(--ds-accent-foreground); }
.dedup-panel { padding: 10px 12px 12px; border-top: var(--ds-border-width) solid var(--ds-border-subtle); display: flex; flex-direction: column; gap: 8px; }
.dedup-preview-block { display: flex; flex-direction: column; gap: 4px; }
.dedup-preview-label { color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); }
.dedup-preview-text { margin: 0; font-size: var(--ds-text-mini); color: var(--ds-foreground-secondary); }
.dedup-note { margin: 0; max-height: 148px; overflow: auto; padding: 8px 10px; border-radius: var(--ds-radius-md); background: var(--ds-surface-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); font-family: var(--ds-font-mono, ui-monospace, monospace); font-size: var(--ds-text-mini); line-height: 1.6; white-space: pre-wrap; overflow-wrap: anywhere; user-select: text; }
.dedup-ai-preview { display: flex; flex-direction: column; gap: 6px; padding: 8px 10px; border-radius: var(--ds-radius-md); background: var(--ds-surface-secondary); }
.dedup-diff { margin: 0; padding: 0; list-style: none; display: flex; flex-direction: column; gap: 2px; max-height: 132px; overflow-y: auto; font-size: var(--ds-text-mini); color: var(--ds-foreground-secondary); }
.dedup-diff li.is-added { color: var(--ds-accent-foreground); }
.dedup-confirm { display: flex; align-items: center; gap: 8px; font-size: var(--ds-text-mini); color: var(--ds-foreground-secondary); }
.dedup-empty { margin: 0; padding: 16px 0; text-align: center; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-small); }
.dlg-foot { display: flex; justify-content: flex-end; padding-top: 4px; }
</style>
