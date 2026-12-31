<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { assetryClient } from '../api/client'
import type {
  AISettings, DuplicateGroupDTO, DuplicateItemDTO, DuplicateMergePreviewDTO, DuplicateScanDTO,
  IgnoredDuplicatePairDTO, VisualDuplicateGroupDTO, VisualDuplicateItemDTO, VisualDuplicateScanDTO,
} from '../types/ipc'
import { formatBytes } from '../utils/format'
import { useNativeDialog } from '../utils/dialog'
import {
  DEDUP_VISUAL_DEFAULT_THRESHOLD, DEDUP_VISUAL_MODEL_HINT, DEDUP_VISUAL_THRESHOLDS,
  dedupAIConfigured, dedupCanAskAI, dedupDefaultKeepUid, dedupDiffLines, dedupGroupSummary,
  dedupKeepSelectable, dedupNeedsInPlaceConfirm, dedupProtectedLabel, dedupRemoveCandidates,
  dedupScanSummary, dedupSpaceText, dedupVisualDefaultKeepUid, dedupVisualEmptyText,
  dedupVisualGroupSummary, dedupVisualIndexText, dedupVisualKeepSelectable,
  dedupVisualNeedsInPlaceConfirm, dedupVisualPercent, dedupVisualRemoveCandidates,
  dedupVisualResolutionText, dedupVisualThresholdLabel,
} from '../utils/dedup'
import IconSvg from './IconSvg.vue'

const props = defineProps<{ open: boolean; libraryReadOnly: boolean }>()
const emit = defineEmits<{ close: []; toast: [message: string]; changed: [] }>()

const dlg = useNativeDialog(() => props.open)
const activeTab = ref<'exact' | 'visual'>('exact')
// 031 精确重复状态。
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

// 032 视觉相似图与 3D 建模弱提示状态。
const visualThresholds = DEDUP_VISUAL_THRESHOLDS
const visualThreshold = ref(DEDUP_VISUAL_DEFAULT_THRESHOLD)
const visualScan = ref<VisualDuplicateScanDTO | null>(null)
const visualLoading = ref(false), visualActionKey = ref(''), visualErrorText = ref('')
const visualIndexBusy = ref(false)
const visualExpandedKey = ref('')
const visualKeepByGroup = ref<Record<string, string>>({})
const visualPreviewByGroup = ref<Record<string, DuplicateMergePreviewDTO | null>>({})
const visualPreviewLoading = ref('')
const visualConfirmInPlaceByGroup = ref<Record<string, boolean>>({})
const modelGroupsOpen = ref(false)
const ignoredOpen = ref(false)
const ignoredPairs = ref<IgnoredDuplicatePairDTO[]>([])
const ignoredLoading = ref(false), ignoredAction = ref('')
const zoomView = ref<{ url: string; title: string } | null>(null)
let visualSeq = 0, visualPreviewSeq = 0

const summary = computed(() => dedupScanSummary(scan.value))
const groups = computed(() => scan.value?.groups ?? [])
const canBatch = computed(() => Boolean(scan.value && scan.value.safeGroupCount > 0 && !props.libraryReadOnly && !running.value && !batchRunning.value && !loading.value))
const visualImageGroups = computed(() => visualScan.value?.imageGroups ?? [])
const visualModelGroups = computed(() => visualScan.value?.modelGroups ?? [])
const visualSummary = computed(() => visualScan.value ? `发现 ${visualImageGroups.value.length} 组视觉相似图` : '尚未扫描视觉相似图')
const canVisualIndex = computed(() => Boolean(visualScan.value && visualScan.value.indexed < visualScan.value.total && !props.libraryReadOnly && !visualIndexBusy.value && !visualScan.value.running))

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

// ---- 032 视觉相似图与 3D 模型折叠区 ----

function setActiveTab(tab: 'exact' | 'visual') {
  if (activeTab.value === tab) return
  activeTab.value = tab
  errorText.value = ''; visualErrorText.value = ''
  zoomView.value = null
  if (tab === 'visual') { void loadVisualScan(); void loadIgnoredPairs() } else { void loadScan() }
}

function setVisualThreshold(value: number) {
  const allowed = DEDUP_VISUAL_THRESHOLDS.some((o) => Math.abs(o.value - value) < 0.001)
  const next = allowed ? value : DEDUP_VISUAL_DEFAULT_THRESHOLD
  if (next === visualThreshold.value) return
  visualThreshold.value = next
  visualExpandedKey.value = ''
  visualPreviewByGroup.value = {}; visualConfirmInPlaceByGroup.value = {}
  void loadVisualScan()
}

function visualKeepUid(group: VisualDuplicateGroupDTO): string {
  return visualKeepByGroup.value[group.key] || dedupVisualDefaultKeepUid(group)
}
function visualRemoveIds(group: VisualDuplicateGroupDTO): string[] {
  return dedupVisualRemoveCandidates(group, visualKeepUid(group)).map((item) => item.id)
}
function visualNeedsInPlace(group: VisualDuplicateGroupDTO): boolean {
  return dedupVisualNeedsInPlaceConfirm(group, visualKeepUid(group))
}
function visualSpaceText(group: VisualDuplicateGroupDTO): string {
  const removes = dedupVisualRemoveCandidates(group, visualKeepUid(group))
  return dedupSpaceText(removes.length, removes.reduce((sum, item) => sum + Math.max(0, item.sizeBytes || 0), 0))
}
function visualPreviewOf(group: VisualDuplicateGroupDTO): DuplicateMergePreviewDTO | null {
  return visualPreviewByGroup.value[group.key] ?? null
}
function visualCanMerge(group: VisualDuplicateGroupDTO): boolean {
  const preview = visualPreviewOf(group)
  if (!preview || !preview.canMerge || props.libraryReadOnly || Boolean(visualActionKey.value) || !visualRemoveIds(group).length) return false
  return !preview.requiresInPlaceConfirm || Boolean(visualConfirmInPlaceByGroup.value[group.key])
}
function visualMergeDisabled(group: VisualDuplicateGroupDTO): boolean {
  if (props.libraryReadOnly || Boolean(visualActionKey.value) || !visualRemoveIds(group).length || group.protectedOnly) return true
  const preview = visualPreviewOf(group)
  return preview !== null && !visualCanMerge(group)
}
function visualPairsOf(group: VisualDuplicateGroupDTO): Array<[string, string]> {
  const uids = (group.items ?? []).map((item) => item.uid)
  const pairs: Array<[string, string]> = []
  for (let i = 0; i < uids.length; i++) {
    for (let j = i + 1; j < uids.length; j++) pairs.push([uids[i], uids[j]])
  }
  return pairs
}

async function loadVisualScan() {
  const mine = ++visualSeq
  visualLoading.value = true; visualErrorText.value = ''
  try {
    const next = await assetryClient.scanVisualDuplicates(visualThreshold.value)
    if (mine !== visualSeq) return
    visualScan.value = next
    const keeps: Record<string, string> = {}
    for (const group of [...(next.imageGroups ?? []), ...(next.modelGroups ?? [])]) keeps[group.key] = dedupVisualDefaultKeepUid(group)
    visualKeepByGroup.value = keeps
    visualPreviewByGroup.value = {}; visualConfirmInPlaceByGroup.value = {}
    if (visualExpandedKey.value && ![...(next.imageGroups ?? []), ...(next.modelGroups ?? [])].some((g) => g.key === visualExpandedKey.value)) visualExpandedKey.value = ''
  } catch (err) {
    if (mine === visualSeq) { visualScan.value = null; visualErrorText.value = err instanceof Error && err.message ? err.message : '扫描视觉相似图失败' }
  } finally {
    if (mine === visualSeq) visualLoading.value = false
  }
}

async function ensureVisualPreview(group: VisualDuplicateGroupDTO) {
  if (!visualRemoveIds(group).length) return
  const mine = ++visualPreviewSeq
  visualPreviewLoading.value = group.key
  try {
    const preview = await assetryClient.previewVisualDuplicateMerge(visualKeepUid(group), visualRemoveIds(group))
    if (mine === visualPreviewSeq) visualPreviewByGroup.value = { ...visualPreviewByGroup.value, [group.key]: preview }
  } catch (err) {
    visualErrorText.value = err instanceof Error && err.message ? err.message : '预览视觉合并结果失败'
  } finally {
    if (mine === visualPreviewSeq) visualPreviewLoading.value = ''
  }
}

function toggleVisualGroup(group: VisualDuplicateGroupDTO) {
  if (visualExpandedKey.value === group.key) { visualExpandedKey.value = ''; return }
  visualExpandedKey.value = group.key
  visualConfirmInPlaceByGroup.value = { ...visualConfirmInPlaceByGroup.value, [group.key]: false }
  void ensureVisualPreview(group)
}
function pickVisualKeep(group: VisualDuplicateGroupDTO, item: VisualDuplicateItemDTO) {
  if (!dedupVisualKeepSelectable(group, item)) return
  if (visualKeepUid(group) === item.uid) return
  visualKeepByGroup.value = { ...visualKeepByGroup.value, [group.key]: item.uid }
  visualConfirmInPlaceByGroup.value = { ...visualConfirmInPlaceByGroup.value, [group.key]: false }
  visualPreviewByGroup.value = { ...visualPreviewByGroup.value, [group.key]: null }
  void ensureVisualPreview(group)
}
function setVisualConfirmInPlace(group: VisualDuplicateGroupDTO, value: boolean) {
  visualConfirmInPlaceByGroup.value = { ...visualConfirmInPlaceByGroup.value, [group.key]: value }
}
function zoomVisualItem(item: VisualDuplicateItemDTO) {
  const url = item.mediaUrl || item.thumbUrl || ''
  if (!url) return
  zoomView.value = { url, title: item.title || item.relPath || item.uid }
}

async function visualMerge(group: VisualDuplicateGroupDTO) {
  if (!visualCanMerge(group)) {
    if (!visualPreviewOf(group)) { visualExpandedKey.value = group.key; void ensureVisualPreview(group) }
    return
  }
  visualActionKey.value = group.key; visualErrorText.value = ''
  try {
    const result = await assetryClient.mergeVisualDuplicateGroup({
      keepId: visualKeepUid(group), removeIds: visualRemoveIds(group),
      confirmInPlace: visualNeedsInPlace(group), noteOverride: '',
    })
    if (result.status === 'performed') {
      emit('toast', result.message || `已合并视觉相似图并移除 ${result.removed} 个副本（⌘Z 可撤回）`)
      emit('changed')
      visualExpandedKey.value = ''
      await loadVisualScan(); await loadIgnoredPairs()
      return
    }
    if (result.status === 'needs_confirm') { visualErrorText.value = result.message; return }
    visualErrorText.value = result.message || '视觉合并未执行'
  } catch (err) {
    visualErrorText.value = err instanceof Error && err.message ? err.message : '合并视觉相似图失败'
  } finally { visualActionKey.value = '' }
}

async function ignoreVisualGroup(group: VisualDuplicateGroupDTO) {
  if (visualActionKey.value) return
  const pairs = visualPairsOf(group)
  if (!pairs.length) return
  visualActionKey.value = group.key; visualErrorText.value = ''
  try {
    for (const [uidA, uidB] of pairs) await assetryClient.ignoreVisualPair(uidA, uidB)
    emit('toast', pairs.length > 1 ? '已把这些相似对记为不是重复（永久忽略）' : '已把此对记为不是重复（永久忽略）')
    emit('changed')
    await loadVisualScan(); await loadIgnoredPairs()
  } catch (err) {
    visualErrorText.value = err instanceof Error && err.message ? err.message : '忽略视觉相似对失败'
  } finally { visualActionKey.value = '' }
}

async function linkVisualGroup(group: VisualDuplicateGroupDTO) {
  if (visualActionKey.value) return
  const keep = visualKeepUid(group)
  const others = (group.items ?? []).filter((item) => item.uid !== keep)
  if (!keep || !others.length) return
  visualActionKey.value = group.key; visualErrorText.value = ''
  try {
    for (const other of others) await assetryClient.linkVisualPairAsRelated(keep, other.uid)
    if (others.length > 1) {
      for (let i = 0; i < others.length; i++) {
        for (let j = i + 1; j < others.length; j++) await assetryClient.ignoreVisualPair(others[i].uid, others[j].uid)
      }
    }
    emit('toast', others.length > 1 ? `已保留 ${group.items.length} 份并记录改版关联（不删文件）` : '已保留两份并记录改版关联（不删文件）')
    emit('changed')
    await loadVisualScan(); await loadIgnoredPairs()
  } catch (err) {
    visualErrorText.value = err instanceof Error && err.message ? err.message : '保留两份并关联失败'
  } finally { visualActionKey.value = '' }
}

async function triggerVisualIndex() {
  if (!canVisualIndex.value) return
  visualIndexBusy.value = true; visualErrorText.value = ''
  try {
    const result = await assetryClient.triggerVisualEmbeddingIndex()
    emit('toast', result.message || '已请求后台补充视觉索引')
    await loadVisualScan()
  } catch (err) {
    visualErrorText.value = err instanceof Error && err.message ? err.message : '请求补充视觉索引失败'
  } finally { visualIndexBusy.value = false }
}

async function loadIgnoredPairs() {
  ignoredLoading.value = true
  try {
    const resp = await assetryClient.listIgnoredDuplicatePairs()
    ignoredPairs.value = resp.pairs ?? []
  } catch { ignoredPairs.value = [] } finally { ignoredLoading.value = false }
}

async function restoreIgnoredPair(pair: IgnoredDuplicatePairDTO) {
  if (ignoredAction.value) return
  ignoredAction.value = pair.key
  try {
    await assetryClient.unignoreVisualPair(pair.aUid, pair.bUid)
    emit('toast', '已撤销忽略，重新扫描会重新检出这一对')
    emit('changed')
    await loadIgnoredPairs()
    if (activeTab.value === 'visual') await loadVisualScan()
  } catch (err) {
    visualErrorText.value = err instanceof Error && err.message ? err.message : '撤销忽略相似对失败'
  } finally { ignoredAction.value = '' }
}

function toggleIgnoredSection() {
  ignoredOpen.value = !ignoredOpen.value
  if (ignoredOpen.value) void loadIgnoredPairs()
}

watch(() => props.open, (open) => {
  if (!open) { expandedSHA.value = ''; visualExpandedKey.value = ''; errorText.value = ''; visualErrorText.value = ''; zoomView.value = null; return }
  void loadScan()
  void loadAIConfig()
  void loadIgnoredPairs()
  if (activeTab.value === 'visual') void loadVisualScan()
}, { immediate: true })
</script>

<template>
  <dialog :ref="dlg.dialogRef" class="assetry-dialog dedup-modal" aria-labelledby="dedup-title" closedby="any" @close="emit('close')" @pointerdown="dlg.outsideDown" @pointerup="dlg.outsideUp">
    <header class="dlg-head">
      <h1 id="dedup-title">去重</h1>
      <button type="button" class="icon-btn" aria-label="关闭" data-tooltip="关闭" @click="emit('close')"><IconSvg name="close" /></button>
    </header>
    <div class="dlg-body scroller">
      <nav class="dedup-tabs" role="tablist" aria-label="去重类型">
        <button type="button" role="tab" class="dedup-tab" :class="{ 'is-active': activeTab === 'exact' }" :aria-selected="activeTab === 'exact'" @click="setActiveTab('exact')"><IconSvg name="copy" :size="15" disable-motion /><span>精确重复</span></button>
        <button type="button" role="tab" class="dedup-tab" :class="{ 'is-active': activeTab === 'visual' }" :aria-selected="activeTab === 'visual'" @click="setActiveTab('visual')"><IconSvg name="eye" :size="15" disable-motion /><span>视觉相似</span></button>
      </nav>

      <template v-if="activeTab === 'exact'">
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
      </template>

      <template v-else-if="activeTab === 'visual'">
        <p class="dedup-desc">复用端侧视觉向量比较外观相近的资产库图片（不传云端）；收藏夹与截屏不参与；视觉相似组绝不自动删除，也不会进入一键去重，只能逐组由人选择。</p>
        <p v-if="visualErrorText" class="dedup-error" role="alert">{{ visualErrorText }}</p>
        <section class="dedup-summary" aria-live="polite">
          <strong>{{ visualLoading ? '正在扫描视觉相似图…' : visualSummary }}</strong>
          <span class="dedup-meta">{{ dedupVisualIndexText(visualScan) }}</span>
          <span v-if="visualScan?.running" class="dedup-meta">后台视觉索引正在按节流补充…</span>
          <span v-if="visualScan && visualScan.indexed < visualScan.total" class="dedup-meta">只对已建立图片向量的资产库图片计算相似组，不伪造结果。</span>
        </section>
        <div class="dedup-actions">
          <div class="dedup-thresholds" role="group" aria-label="相似度阈值">
            <button v-for="option in visualThresholds" :key="option.value" type="button" class="btn dedup-threshold" :class="{ 'is-active': visualThreshold === option.value }" :aria-pressed="visualThreshold === option.value" :data-tooltip="`相似度阈值 ${dedupVisualThresholdLabel(option.value)}`" @click="setVisualThreshold(option.value)">{{ option.label }} {{ option.hint }}</button>
          </div>
          <button v-if="visualScan && visualScan.indexed < visualScan.total" type="button" class="btn btn-subtle" :disabled="!canVisualIndex" data-tooltip="触发既有后台嵌入队列按系统节流补充视觉索引，不阻塞主线程、不伪造结果" @click="triggerVisualIndex">{{ visualIndexBusy ? '正在请求补充…' : '补充视觉索引' }}</button>
          <button type="button" class="btn btn-subtle" :disabled="visualLoading || Boolean(visualActionKey)" @click="loadVisualScan">重新扫描</button>
        </div>
        <ul class="dedup-groups">
          <li v-for="group in visualImageGroups" :key="group.key" class="dedup-group is-visual">
            <div class="dedup-group-head">
              <button type="button" class="dedup-group-toggle" :aria-expanded="visualExpandedKey === group.key" @click="toggleVisualGroup(group)">
                <IconSvg name="eye" :size="15" disable-motion />
                <span class="dedup-group-title">{{ dedupVisualGroupSummary(group) }}</span>
                <span v-if="group.protectedOnly" class="dedup-tag is-protected">受保护，仅展示</span>
              </button>
              <span class="dedup-group-bytes">最低 {{ dedupVisualPercent(group.minSimilarity) }}</span>
            </div>
            <ul class="dedup-visual-items">
              <li v-for="item in group.items" :key="item.id" class="dedup-visual-item" :class="{ 'is-protected': item.protected, 'is-keep': visualKeepUid(group) === item.uid }">
                <label class="dedup-keep">
                  <input
                    type="radio" :name="`visual-keep-${group.key}`" :value="item.uid" :checked="visualKeepUid(group) === item.uid"
                    :disabled="!dedupVisualKeepSelectable(group, item)"
                    :aria-label="`保留 ${item.title}`"
                    @change="pickVisualKeep(group, item)"
                  />
                </label>
                <button type="button" class="dedup-visual-thumb" data-tooltip="点击放大检查细节差异" :aria-label="`放大查看 ${item.title}`" @click="zoomVisualItem(item)">
                  <img v-if="item.thumbUrl || item.mediaUrl" :src="item.thumbUrl || item.mediaUrl" :alt="item.title" loading="lazy" />
                  <span v-else class="dedup-thumb-fallback">{{ item.ext || '图' }}</span>
                </button>
                <div class="dedup-visual-main">
                  <span class="dedup-item-title">{{ item.title || item.relPath || item.uid }}</span>
                  <span class="dedup-item-meta">
                    <span>{{ dedupVisualResolutionText(item) }}</span>
                    <span>{{ item.ext || '未知格式' }}</span>
                    <span>{{ formatBytes(item.sizeBytes) }}</span>
                    <span v-if="item.uid !== visualKeepUid(group)">相似度 {{ dedupVisualPercent(item.similarity) }}</span>
                    <span v-else class="dedup-tag">推荐保留</span>
                    <span v-if="item.treePinned" class="dedup-tag">资产树精选</span>
                    <span v-if="item.inPlace" class="dedup-tag is-warn">库内原文件</span>
                    <span v-if="item.protected && !item.treePinned" class="dedup-tag is-protected">{{ dedupProtectedLabel(item) }}</span>
                    <span v-if="item.mountName">{{ item.mountName }}</span>
                  </span>
                  <span v-if="item.relPath" class="dedup-path">{{ item.relPath }}</span>
                </div>
              </li>
            </ul>
            <div class="dedup-visual-actions">
              <button type="button" class="btn btn-primary" :disabled="visualMergeDisabled(group)" data-tooltip="复用 031 合并链路：副本进系统废纸篓可 ⌘Z 撤回，含库内原文件需展开二次确认" @click="visualMerge(group)">{{ visualActionKey === group.key ? '正在处理…' : `合并去重（移除 ${visualRemoveIds(group).length} 个副本）` }}</button>
              <button type="button" class="btn btn-subtle" :disabled="Boolean(visualActionKey)" data-tooltip="把此对写入已忽略记录，下次重算不再出现；可在底部已忽略列表撤销" @click="ignoreVisualGroup(group)">不是重复（永久忽略此对）</button>
              <button type="button" class="btn btn-subtle" :disabled="Boolean(visualActionKey)" data-tooltip="不删任何文件，写 derived_from 关联并加入忽略列表，留作改版参考" @click="linkVisualGroup(group)">{{ group.items.length > 2 ? '保留全部并关联（改版参考）' : '保留两份（留作关联 / 改版参考）' }}</button>
            </div>
            <div v-if="visualExpandedKey === group.key" class="dedup-panel">
              <p v-if="visualPreviewLoading === group.key" class="dedup-meta">正在预览视觉合并结果…</p>
              <template v-else-if="visualPreviewOf(group)">
                <p v-if="!visualPreviewOf(group)!.canMerge" class="dedup-error">{{ visualPreviewOf(group)!.problem }}</p>
                <div class="dedup-preview-block">
                  <span class="dedup-preview-label">合并后标签</span>
                  <p class="dedup-preview-text">{{ (visualPreviewOf(group)!.mergedTags ?? []).join(' · ') || '无' }}</p>
                </div>
                <div class="dedup-preview-block">
                  <span class="dedup-preview-label">合并后备注（离线增量合并）</span>
                  <pre class="dedup-note">{{ visualPreviewOf(group)!.mergedNote || '无' }}</pre>
                </div>
                <p v-if="visualPreviewOf(group)!.appendedSources.length" class="dedup-meta">补充出处已记入备注：{{ visualPreviewOf(group)!.appendedSources.length }} 条</p>
                <p v-if="visualPreviewOf(group)!.relations > 0" class="dedup-meta">{{ visualPreviewOf(group)!.relations }} 条血缘引用将改挂到保留项</p>
                <label v-if="visualNeedsInPlace(group)" class="dedup-confirm">
                  <input type="checkbox" :checked="Boolean(visualConfirmInPlaceByGroup[group.key])" @change="setVisualConfirmInPlace(group, ($event.target as HTMLInputElement).checked)" />
                  <span>我确认把库内原文件移入系统废纸篓（⌘Z 可撤回）</span>
                </label>
                <p class="dedup-honest">{{ visualSpaceText(group) }}</p>
              </template>
            </div>
          </li>
        </ul>
        <p v-if="!visualLoading && !visualImageGroups.length" class="dedup-empty">{{ dedupVisualEmptyText(visualScan) }}</p>

        <section v-if="visualModelGroups.length" class="dedup-models">
          <button type="button" class="dedup-models-toggle" :aria-expanded="modelGroupsOpen" aria-controls="dedup-model-groups" @click="modelGroupsOpen = !modelGroupsOpen">
            <IconSvg name="doc" :size="15" disable-motion />
            <span>外观相近的模型（可能是不同版本）</span>
            <span class="dedup-tag">{{ visualModelGroups.length }} 组</span>
            <IconSvg :name="modelGroupsOpen ? 'chevron-down' : 'chevron-right'" :size="13" disable-motion />
          </button>
          <div v-if="modelGroupsOpen" id="dedup-model-groups" class="dedup-models-body">
            <p class="dedup-meta">{{ DEDUP_VISUAL_MODEL_HINT }}</p>
            <ul class="dedup-groups">
              <li v-for="group in visualModelGroups" :key="group.key" class="dedup-group is-model">
                <div class="dedup-group-head">
                  <span class="dedup-group-title">{{ dedupVisualGroupSummary(group) }}</span>
                  <span class="dedup-group-bytes">最低 {{ dedupVisualPercent(group.minSimilarity) }}</span>
                </div>
                <ul class="dedup-visual-items">
                  <li v-for="item in group.items" :key="item.id" class="dedup-visual-item" :class="{ 'is-keep': visualKeepUid(group) === item.uid }">
                    <label class="dedup-keep">
                      <input
                        type="radio" :name="`model-keep-${group.key}`" :value="item.uid" :checked="visualKeepUid(group) === item.uid"
                        :disabled="!dedupVisualKeepSelectable(group, item)"
                        :aria-label="`关联到 ${item.title}`"
                        @change="pickVisualKeep(group, item)"
                      />
                    </label>
                    <button type="button" class="dedup-visual-thumb" data-tooltip="点击放大检查细节差异" :aria-label="`放大查看 ${item.title}`" @click="zoomVisualItem(item)">
                      <img v-if="item.thumbUrl || item.mediaUrl" :src="item.thumbUrl || item.mediaUrl" :alt="item.title" loading="lazy" />
                      <span v-else class="dedup-thumb-fallback">{{ item.ext || '3D' }}</span>
                    </button>
                    <div class="dedup-visual-main">
                      <span class="dedup-item-title">{{ item.title || item.relPath || item.uid }}</span>
                      <span class="dedup-item-meta">
                        <span>{{ item.ext || '3D 模型' }}</span>
                        <span>{{ formatBytes(item.sizeBytes) }}</span>
                        <span>相似度 {{ dedupVisualPercent(item.similarity) }}</span>
                        <span v-if="item.treePinned" class="dedup-tag">资产树精选</span>
                        <span v-if="item.inPlace" class="dedup-tag is-warn">库内原文件</span>
                        <span v-if="item.mountName">{{ item.mountName }}</span>
                      </span>
                      <span v-if="item.relPath" class="dedup-path">{{ item.relPath }}</span>
                    </div>
                  </li>
                </ul>
                <div class="dedup-visual-actions">
                  <button type="button" class="btn btn-subtle" :disabled="Boolean(visualActionKey)" @click="linkVisualGroup(group)">保留两份并关联</button>
                  <button type="button" class="btn btn-subtle" :disabled="Boolean(visualActionKey)" @click="ignoreVisualGroup(group)">忽略</button>
                </div>
              </li>
            </ul>
          </div>
        </section>

        <section class="dedup-ignored">
          <button type="button" class="dedup-ignored-toggle" :aria-expanded="ignoredOpen" aria-controls="dedup-ignored-list" @click="toggleIgnoredSection">
            <IconSvg name="trash" :size="15" disable-motion />
            <span>已忽略（{{ ignoredPairs.length }} 对）</span>
            <IconSvg :name="ignoredOpen ? 'chevron-down' : 'chevron-right'" :size="13" disable-motion />
          </button>
          <div v-if="ignoredOpen" id="dedup-ignored-list" class="dedup-ignored-body">
            <p v-if="ignoredLoading" class="dedup-meta">正在读取已忽略相似对…</p>
            <ul v-else-if="ignoredPairs.length" class="dedup-ignored-list">
              <li v-for="pair in ignoredPairs" :key="pair.key" class="dedup-ignored-item">
                <span class="dedup-ignored-names">{{ pair.aTitle || pair.aUid }} ↔ {{ pair.bTitle || pair.bUid }}</span>
                <button type="button" class="btn btn-subtle" :disabled="ignoredAction === pair.key" @click="restoreIgnoredPair(pair)">撤销忽略</button>
              </li>
            </ul>
            <p v-else class="dedup-meta">没有被忽略的相似对。</p>
          </div>
        </section>
      </template>

      <footer class="dlg-foot">
        <button type="button" class="btn btn-subtle" @click="emit('close')">关闭</button>
      </footer>
    </div>
    <div v-if="zoomView" class="dedup-zoom" role="dialog" aria-label="放大检查细节差异" @click="zoomView = null">
      <img :src="zoomView!.url" :alt="zoomView!.title" />
      <div class="dedup-zoom-bar">
        <span>{{ zoomView!.title }}</span>
        <button type="button" class="icon-btn" aria-label="关闭放大预览" data-tooltip="关闭放大预览" @click="zoomView = null"><IconSvg name="close" :size="16" /></button>
      </div>
    </div>
  </dialog>
</template>

<style scoped>
.dedup-modal { width: min(760px, calc(100vw - 32px)); }
.dlg-head { display: flex; justify-content: space-between; align-items: center; padding: 20px 24px 12px; }
.dlg-head h1 { margin: 0; font-size: var(--ds-text-title); font-weight: var(--ds-weight-semibold); }
.dlg-body { padding: 8px 24px 24px; display: flex; flex-direction: column; gap: 12px; overflow-y: auto; min-height: 0; }
.dedup-tabs { display: flex; gap: 4px; padding: 2px; border-radius: var(--ds-radius-md); background: var(--ds-surface-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); }
.dedup-tab { flex: 1; display: flex; align-items: center; justify-content: center; gap: 6px; padding: 6px 10px; border-radius: var(--ds-radius-sm); color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); }
.dedup-tab.is-active { background: var(--ds-accent-tint); color: var(--ds-accent-foreground); font-weight: var(--ds-weight-medium); }
.dedup-desc, .dedup-honest, .dedup-meta { margin: 0; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); line-height: 1.6; }
.dedup-error { margin: 0; color: var(--ds-danger-foreground); font-size: var(--ds-text-mini); }
.dedup-summary { display: flex; flex-direction: column; gap: 4px; padding: 12px 16px; border-radius: var(--ds-radius-lg); background: var(--ds-surface-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); }
.dedup-summary strong { font-size: var(--ds-text-body); font-weight: var(--ds-weight-medium); color: var(--ds-foreground-primary); }
.dedup-actions, .dedup-panel-actions { display: flex; justify-content: flex-end; gap: 8px; flex-wrap: wrap; align-items: center; }
.dedup-thresholds { display: flex; gap: 4px; margin-right: auto; }
.dedup-threshold { padding: 4px 8px; font-size: var(--ds-text-micro); }
.dedup-threshold.is-active { background: var(--ds-accent-tint); color: var(--ds-accent-foreground); }
.dedup-groups { margin: 0; padding: 0; list-style: none; display: flex; flex-direction: column; gap: 8px; }
.dedup-group { border-radius: var(--ds-radius-lg); border: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-background-elevated); overflow: hidden; }
.dedup-group-head { display: flex; align-items: center; gap: 8px; padding: 8px 12px 8px 4px; }
.dedup-group-toggle { flex: 1; min-width: 0; display: flex; align-items: center; gap: 8px; padding: 4px 8px; border-radius: var(--ds-radius-md); text-align: left; color: var(--ds-foreground-primary); }
.dedup-group-toggle:hover { background: var(--ds-surface-primary); }
.dedup-group-title { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--ds-text-small); }
.dedup-group-bytes { flex: none; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); font-variant-numeric: tabular-nums; }
.dedup-items, .dedup-visual-items { margin: 0; padding: 0 12px 10px; list-style: none; display: flex; flex-direction: column; gap: 2px; }
.dedup-item { display: flex; align-items: flex-start; gap: 8px; padding: 6px 8px; border-radius: var(--ds-radius-md); }
.dedup-item.is-keep { background: var(--ds-accent-tint); }
.dedup-item.is-protected { opacity: .86; }
.dedup-visual-item { display: flex; align-items: flex-start; gap: 8px; padding: 6px 8px; border-radius: var(--ds-radius-md); }
.dedup-visual-item.is-keep { background: var(--ds-accent-tint); }
.dedup-visual-item.is-protected { opacity: .86; }
.dedup-keep { display: inline-flex; align-items: center; padding-top: 2px; }
.dedup-visual-thumb { flex: none; width: 56px; height: 42px; border-radius: var(--ds-radius-sm); overflow: hidden; border: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-surface-secondary); display: flex; align-items: center; justify-content: center; padding: 0; }
.dedup-visual-thumb img { width: 100%; height: 100%; object-fit: cover; display: block; }
.dedup-thumb-fallback { font-size: var(--ds-text-micro); color: var(--ds-foreground-tertiary); }
.dedup-visual-main { min-width: 0; flex: 1; display: flex; flex-direction: column; gap: 2px; }
.dedup-item-main { min-width: 0; display: flex; flex-direction: column; gap: 2px; }
.dedup-item-title { font-size: var(--ds-text-small); color: var(--ds-foreground-primary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.dedup-item-meta { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); }
.dedup-path { max-width: 260px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.dedup-tag { padding: 0 6px; border-radius: var(--ds-radius-sm); background: var(--ds-surface-secondary); color: var(--ds-foreground-secondary); font-size: var(--ds-text-micro); line-height: 1.6; }
.dedup-tag.is-protected { background: var(--ds-gold-tint); color: var(--ds-gold-foreground); }
.dedup-tag.is-warn { background: var(--ds-accent-tint); color: var(--ds-accent-foreground); }
.dedup-visual-actions { display: flex; justify-content: flex-end; gap: 8px; flex-wrap: wrap; padding: 0 12px 10px; }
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
.dedup-models, .dedup-ignored { border-radius: var(--ds-radius-lg); border: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-background-elevated); overflow: hidden; }
.dedup-models-toggle, .dedup-ignored-toggle { width: 100%; display: flex; align-items: center; gap: 8px; padding: 8px 12px; text-align: left; color: var(--ds-foreground-primary); font-size: var(--ds-text-small); }
.dedup-models-toggle:hover, .dedup-ignored-toggle:hover { background: var(--ds-surface-primary); }
.dedup-models-body, .dedup-ignored-body { padding: 4px 12px 12px; display: flex; flex-direction: column; gap: 8px; border-top: var(--ds-border-width) solid var(--ds-border-subtle); }
.dedup-ignored-list { margin: 0; padding: 0; list-style: none; display: flex; flex-direction: column; gap: 6px; }
.dedup-ignored-item { display: flex; align-items: center; justify-content: space-between; gap: 8px; padding: 6px 8px; border-radius: var(--ds-radius-md); background: var(--ds-surface-primary); }
.dedup-ignored-names { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--ds-text-mini); color: var(--ds-foreground-secondary); }
.dlg-foot { display: flex; justify-content: flex-end; padding-top: 4px; }
.dedup-zoom { position: fixed; inset: 0; z-index: 40; background: var(--ds-background-overlay, rgba(0, 0, 0, .72)); display: flex; align-items: center; justify-content: center; flex-direction: column; gap: 10px; padding: 24px; }
.dedup-zoom img { max-width: 92vw; max-height: 80vh; object-fit: contain; border-radius: var(--ds-radius-md); }
.dedup-zoom-bar { display: flex; align-items: center; gap: 12px; color: var(--ds-foreground-invert, #fff); font-size: var(--ds-text-mini); }
</style>
