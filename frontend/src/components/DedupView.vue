<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { assetryClient } from '../api/client'
import type { DuplicateGroupDTO, DuplicateItemDTO, DuplicateScanDTO, IgnoredDuplicatePairDTO, VisualDuplicateGroupDTO, VisualDuplicateItemDTO, VisualDuplicateScanDTO } from '../types/ipc'
import { formatBytes } from '../utils/format'
import { DEDUP_VISUAL_DEFAULT_THRESHOLD, DEDUP_VISUAL_THRESHOLDS, dedupDefaultKeepUid, dedupKeepSelectable, dedupNeedsInPlaceConfirm, dedupRemoveCandidates, dedupVisualDefaultKeepUid, dedupVisualKeepSelectable, dedupVisualNeedsInPlaceConfirm, dedupVisualPercent, dedupVisualRemoveCandidates, dedupVisualResolutionText } from '../utils/dedup'
import IconSvg from './IconSvg.vue'
const props = defineProps<{ libraryReadOnly: boolean; refreshKey?: number }>(); const emit = defineEmits<{ toast: [message: string]; changed: []; empty: [] }>()
const activeTab = ref<'exact' | 'visual'>('exact'); const scan = ref<DuplicateScanDTO | null>(null), visualScan = ref<VisualDuplicateScanDTO | null>(null)
const loading = ref(false), visualLoading = ref(false), batchRunning = ref(false), busyKey = ref(''), visualIndexBusy = ref(false); const errorText = ref(''), visualThreshold = ref<number>(DEDUP_VISUAL_DEFAULT_THRESHOLD)
const keepByExact = ref<Record<string, string>>({}), keepByVisual = ref<Record<string, string>>({})
const confirmExactKey = ref(''), confirmVisualKey = ref(''); const ignoredOpen = ref(false), ignoredPairs = ref<IgnoredDuplicatePairDTO[]>([]), ignoredAction = ref('')
const modelsOpen = ref(false), zoomView = ref<{ url: string; title: string } | null>(null)
let exactSeq = 0, visualSeq = 0; const exactGroups = computed(() => scan.value?.groups ?? []); const visualImageGroups = computed(() => visualScan.value?.imageGroups ?? [])
const visualModelGroups = computed(() => visualScan.value?.modelGroups ?? [])
const canBatch = computed(() => Boolean(scan.value && scan.value.safeGroupCount > 0 && !props.libraryReadOnly && !busyKey.value && !batchRunning.value && !loading.value))
const canVisualIndex = computed(() => Boolean(visualScan.value && visualScan.value.canIndex && !visualIndexBusy.value && !props.libraryReadOnly))
const errMsg = (err: unknown, fb: string) => err instanceof Error && err.message ? err.message : fb
const emitEmptyIfNone = () => { if (!exactGroups.value.length && !visualImageGroups.value.length && !visualModelGroups.value.length) emit('empty') }
const exactKeepUid = (g: DuplicateGroupDTO) => keepByExact.value[g.sha256] || dedupDefaultKeepUid(g); const visualKeepUid = (g: VisualDuplicateGroupDTO) => keepByVisual.value[g.key] || dedupVisualDefaultKeepUid(g)
const cardThumb = (it: { thumbUrl?: string; mediaUrl?: string }) => it.thumbUrl || it.mediaUrl || ''
const cardZoom = (it: { thumbUrl?: string; mediaUrl?: string; title?: string; relPath?: string; uid: string }) => { const url = it.mediaUrl || it.thumbUrl || ''; if (url) zoomView.value = { url, title: it.title || it.relPath || it.uid } }
const visualPairsOf = (g: VisualDuplicateGroupDTO): Array<[string, string]> => {
  const uids = (g.items ?? []).map((it) => it.uid), pairs: Array<[string, string]> = []
  for (let i = 0; i < uids.length; i++) for (let j = i + 1; j < uids.length; j++) pairs.push([uids[i], uids[j]])
  return pairs
}
async function loadExact() {
  const mine = ++exactSeq; loading.value = true; errorText.value = ''
  try {
    const next = await assetryClient.scanDuplicates(); if (mine !== exactSeq) return; scan.value = next; keepByExact.value = Object.fromEntries((next.groups ?? []).map((g) => [g.sha256, dedupDefaultKeepUid(g)])); confirmExactKey.value = ''
  } catch (err) { if (mine === exactSeq) errorText.value = errMsg(err, '扫描失败') }
  finally { if (mine === exactSeq) loading.value = false }
}
async function loadVisual() {
  const mine = ++visualSeq; visualLoading.value = true; errorText.value = ''
  try {
    const next = await assetryClient.scanVisualDuplicates(visualThreshold.value); if (mine !== visualSeq) return
    visualScan.value = next; keepByVisual.value = Object.fromEntries([...(next.imageGroups ?? []), ...(next.modelGroups ?? [])].map((g) => [g.key, dedupVisualDefaultKeepUid(g)])); confirmVisualKey.value = ''
  } catch (err) { if (mine === visualSeq) errorText.value = errMsg(err, '扫描失败') }
  finally { if (mine === visualSeq) visualLoading.value = false }
}
const loadIgnored = async () => { try { ignoredPairs.value = (await assetryClient.listIgnoredDuplicatePairs()).pairs ?? [] } catch { ignoredPairs.value = [] } }
async function reloadAll() { await Promise.all([loadExact(), loadVisual(), loadIgnored()]); if (!exactGroups.value.length && visualImageGroups.value.length && activeTab.value === 'exact') activeTab.value = 'visual' }
const switchTab = (tab: 'exact' | 'visual') => { activeTab.value = tab; errorText.value = ''; zoomView.value = null }
const pickThreshold = (val: number) => { if (visualThreshold.value !== val) { visualThreshold.value = val; void loadVisual() } }
const pickExactKeep = (g: DuplicateGroupDTO, it: DuplicateItemDTO) => { if (dedupKeepSelectable(g, it)) { keepByExact.value = { ...keepByExact.value, [g.sha256]: it.uid }; confirmExactKey.value = '' } }
const pickVisualKeep = (g: VisualDuplicateGroupDTO, it: VisualDuplicateItemDTO) => { if (dedupVisualKeepSelectable(g, it)) { keepByVisual.value = { ...keepByVisual.value, [g.key]: it.uid }; confirmVisualKey.value = '' } }
async function runMerge(key: string, removeIds: string[], protectedOnly: boolean | undefined, needsConfirm: boolean, confirmRef: typeof confirmExactKey, rpc: (confirmInPlace: boolean) => ReturnType<typeof assetryClient.mergeDuplicateGroup>) {
  if (!removeIds.length || protectedOnly || props.libraryReadOnly || busyKey.value) return
  if (needsConfirm && confirmRef.value !== key) { confirmRef.value = key; return }
  busyKey.value = key; errorText.value = ''
  try {
    const res = await rpc(needsConfirm)
    if (res.status === 'performed') { emit('toast', res.message || `已移除 ${res.removed} 个副本`); confirmRef.value = ''; emit('changed'); await reloadAll(); emitEmptyIfNone(); return }
    if (res.status === 'needs_confirm') { confirmRef.value = key; return }
    errorText.value = res.message || '合并未执行'
  } catch (err) { errorText.value = errMsg(err, '合并失败') }
  finally { busyKey.value = '' }
}
const mergeExact = (g: DuplicateGroupDTO) => { const keepId = exactKeepUid(g), removeIds = dedupRemoveCandidates(g, keepId).map((it) => it.id); return runMerge(g.sha256, removeIds, g.protectedOnly, dedupNeedsInPlaceConfirm(g, keepId), confirmExactKey, (confirmInPlace) => assetryClient.mergeDuplicateGroup({ keepId, removeIds, confirmInPlace })) }
const mergeVisual = (g: VisualDuplicateGroupDTO) => { const keepId = visualKeepUid(g), removeIds = dedupVisualRemoveCandidates(g, keepId).map((it) => it.id); return runMerge(g.key, removeIds, g.protectedOnly, dedupVisualNeedsInPlaceConfirm(g, keepId), confirmVisualKey, (confirmInPlace) => assetryClient.mergeVisualDuplicateGroup({ keepId, removeIds, confirmInPlace })) }
async function batchMerge() {
  if (!canBatch.value) return
  batchRunning.value = true; errorText.value = ''
  try {
    const res = await assetryClient.batchMergeSafeDuplicates(); emit('toast', res.message || '已完成一键去重'); emit('changed'); await reloadAll(); emitEmptyIfNone()
  } catch (err) { errorText.value = errMsg(err, '一键去重失败') }
  finally { batchRunning.value = false }
}
async function ignoreGroup(g: VisualDuplicateGroupDTO) {
  const pairs = visualPairsOf(g); if (busyKey.value || !pairs.length) return; busyKey.value = g.key; errorText.value = ''
  try {
    for (const [a, b] of pairs) await assetryClient.ignoreVisualPair(a, b)
    emit('toast', '已忽略'); emit('changed'); await Promise.all([loadVisual(), loadIgnored()])
  } catch (err) { errorText.value = errMsg(err, '忽略失败') }
  finally { busyKey.value = '' }
}
async function linkGroup(g: VisualDuplicateGroupDTO) {
  const keep = visualKeepUid(g), others = (g.items ?? []).filter((it) => it.uid !== keep)
  if (busyKey.value || !keep || !others.length) return
  busyKey.value = g.key; errorText.value = ''
  try {
    for (const other of others) await assetryClient.linkVisualPairAsRelated(keep, other.uid)
    for (let i = 0; i < others.length; i++) for (let j = i + 1; j < others.length; j++) await assetryClient.ignoreVisualPair(others[i].uid, others[j].uid)
    emit('toast', '已关联'); emit('changed'); await Promise.all([loadVisual(), loadIgnored()])
  } catch (err) { errorText.value = errMsg(err, '关联失败') }
  finally { busyKey.value = '' }
}
async function triggerVisualIndex() {
  if (!canVisualIndex.value) return
  visualIndexBusy.value = true; errorText.value = ''
  try { const res = await assetryClient.triggerVisualEmbeddingIndex(); emit('toast', res.message || '已开始补充索引'); await loadVisual() } catch (err) { errorText.value = errMsg(err, '补充索引失败') } finally { visualIndexBusy.value = false }
}
async function restoreIgnored(pair: IgnoredDuplicatePairDTO) {
  if (ignoredAction.value) return
  ignoredAction.value = pair.key
  try { await assetryClient.unignoreVisualPair(pair.aUid, pair.bUid); emit('toast', '已恢复'); emit('changed'); await Promise.all([loadIgnored(), loadVisual()]) } finally { ignoredAction.value = '' }
}
onMounted(() => void reloadAll()); watch(() => props.refreshKey, () => void reloadAll())
</script>
<template>
  <section class="dedup-page scroller" aria-label="去重">
    <div class="dedup-bar">
      <div class="dedup-tabs" role="tablist" aria-label="去重分类">
        <button type="button" role="tab" class="dedup-tab" :class="{ 'is-active': activeTab === 'exact' }" :aria-selected="activeTab === 'exact'" @click="switchTab('exact')"><span>精确重复</span><span v-if="exactGroups.length" class="tab-count">{{ exactGroups.length }}</span></button>
        <button type="button" role="tab" class="dedup-tab" :class="{ 'is-active': activeTab === 'visual' }" :aria-selected="activeTab === 'visual'" @click="switchTab('visual')"><span>视觉相似</span><span v-if="visualImageGroups.length" class="tab-count">{{ visualImageGroups.length }}</span></button>
      </div>
      <div v-if="activeTab === 'visual'" class="dedup-thresholds" role="group" aria-label="相似度">
        <button v-for="opt in DEDUP_VISUAL_THRESHOLDS" :key="opt.value" type="button" class="chip-btn" :class="{ 'is-active': visualThreshold === opt.value }" :aria-pressed="visualThreshold === opt.value" @click="pickThreshold(opt.value)">{{ opt.hint }}</button>
        <button v-if="visualScan && visualScan.indexed < visualScan.total" type="button" class="chip-btn" :disabled="!canVisualIndex" @click="triggerVisualIndex">补充索引 {{ visualScan.indexed }}/{{ visualScan.total }}</button>
      </div>
      <div class="dedup-bar-actions">
        <button v-if="activeTab === 'exact' && scan && scan.safeGroupCount > 0" type="button" class="btn btn-primary" :disabled="!canBatch" @click="batchMerge">{{ batchRunning ? '处理中…' : `一键去重 (${scan.safeGroupCount})` }}</button>
        <button type="button" class="icon-btn" aria-label="刷新" data-tooltip="刷新" :disabled="loading || visualLoading" @click="reloadAll"><IconSvg name="refresh" :size="16" /></button>
      </div>
    </div>
    <p v-if="errorText" class="dedup-error" role="alert">{{ errorText }}</p>
    <template v-if="activeTab === 'exact'">
      <p v-if="!loading && !exactGroups.length" class="dedup-empty">无精确重复</p>
      <div v-else class="dedup-strips">
        <article v-for="group in exactGroups" :key="group.sha256" class="strip-card">
          <div class="strip-assets">
            <button v-for="item in group.items" :key="item.id" type="button" class="asset-tile" :class="{ 'is-keep': exactKeepUid(group) === item.uid, 'is-protected': item.protected }" :disabled="!dedupKeepSelectable(group, item) && exactKeepUid(group) !== item.uid" @click="pickExactKeep(group, item)" @dblclick.stop="cardZoom(item)">
              <span class="tile-media">
                <img v-if="cardThumb(item)" :src="cardThumb(item)" :alt="item.title" loading="lazy" decoding="async" draggable="false" />
                <span v-else class="tile-fallback">{{ (item.ext || '').replace('.', '').toUpperCase() || 'FILE' }}</span><span v-if="exactKeepUid(group) === item.uid" class="tile-badge is-keep">留</span>
                <span v-else-if="item.protected" class="tile-badge is-lock">锁</span>
              </span>
              <span class="tile-name">{{ item.title || item.relPath || item.uid }}</span><span class="tile-meta">{{ item.mountName || '全部' }} · {{ formatBytes(item.sizeBytes) }}</span>
            </button>
          </div>
          <footer class="strip-foot">
            <span v-if="group.protectedOnly" class="strip-status">已保护</span>
            <template v-else-if="!libraryReadOnly">
              <button v-if="confirmExactKey === group.sha256" type="button" class="btn btn-subtle" @click="confirmExactKey = ''">取消</button>
              <button type="button" class="btn btn-primary" :disabled="Boolean(busyKey)" @click="mergeExact(group)">{{ busyKey === group.sha256 ? '处理中…' : confirmExactKey === group.sha256 ? '确认移入废纸篓' : '去重' }}</button>
            </template>
          </footer>
        </article>
      </div>
    </template>
    <template v-else>
      <p v-if="!visualLoading && !visualImageGroups.length" class="dedup-empty">无视觉相似</p>
      <div v-else class="dedup-strips">
        <article v-for="group in visualImageGroups" :key="group.key" class="strip-card">
          <div class="strip-assets">
            <button v-for="item in group.items" :key="item.id" type="button" class="asset-tile" :class="{ 'is-keep': visualKeepUid(group) === item.uid, 'is-protected': item.protected }" :disabled="!dedupVisualKeepSelectable(group, item) && visualKeepUid(group) !== item.uid" @click="pickVisualKeep(group, item)" @dblclick.stop="cardZoom(item)">
              <span class="tile-media">
                <img v-if="cardThumb(item)" :src="cardThumb(item)" :alt="item.title" loading="lazy" decoding="async" draggable="false" />
                <span v-else class="tile-fallback">{{ (item.ext || '').replace('.', '').toUpperCase() || 'IMG' }}</span><span v-if="visualKeepUid(group) === item.uid" class="tile-badge is-keep">留</span>
                <span v-else class="tile-badge">{{ dedupVisualPercent(item.similarity) }}</span>
              </span>
              <span class="tile-name">{{ item.title || item.relPath || item.uid }}</span><span class="tile-meta">{{ dedupVisualResolutionText(item) }} · {{ formatBytes(item.sizeBytes) }}</span>
            </button>
          </div>
          <footer class="strip-foot">
            <span v-if="group.protectedOnly" class="strip-status">已保护</span>
            <template v-else-if="!libraryReadOnly">
              <button type="button" class="btn btn-subtle" :disabled="Boolean(busyKey)" @click="ignoreGroup(group)">忽略</button>
              <button type="button" class="btn btn-subtle" :disabled="Boolean(busyKey)" @click="linkGroup(group)">关联</button>
              <button v-if="confirmVisualKey === group.key" type="button" class="btn btn-subtle" @click="confirmVisualKey = ''">取消</button>
              <button type="button" class="btn btn-primary" :disabled="Boolean(busyKey)" @click="mergeVisual(group)">{{ busyKey === group.key ? '处理中…' : confirmVisualKey === group.key ? '确认移入废纸篓' : '去重' }}</button>
            </template>
          </footer>
        </article>
      </div>
      <section v-if="visualModelGroups.length" class="dedup-fold">
        <button type="button" class="fold-head" :aria-expanded="modelsOpen" @click="modelsOpen = !modelsOpen"><span>相似模型 ({{ visualModelGroups.length }})</span><IconSvg :name="modelsOpen ? 'chevron-down' : 'chevron-right'" :size="14" disable-motion /></button>
        <div v-if="modelsOpen" class="dedup-strips">
          <article v-for="group in visualModelGroups" :key="group.key" class="strip-card">
            <div class="strip-assets">
              <button v-for="item in group.items" :key="item.id" type="button" class="asset-tile" :class="{ 'is-keep': visualKeepUid(group) === item.uid }" @click="pickVisualKeep(group, item)" @dblclick.stop="cardZoom(item)">
                <span class="tile-media">
                  <img v-if="cardThumb(item)" :src="cardThumb(item)" :alt="item.title" loading="lazy" decoding="async" draggable="false" />
                  <span v-else class="tile-fallback">{{ (item.ext || '').replace('.', '').toUpperCase() || '3D' }}</span><span v-if="visualKeepUid(group) === item.uid" class="tile-badge is-keep">主</span>
                </span>
                <span class="tile-name">{{ item.title || item.relPath || item.uid }}</span><span class="tile-meta">{{ formatBytes(item.sizeBytes) }}</span>
              </button>
            </div>
            <footer class="strip-foot"><button type="button" class="btn btn-subtle" :disabled="Boolean(busyKey)" @click="ignoreGroup(group)">忽略</button><button type="button" class="btn btn-subtle" :disabled="Boolean(busyKey)" @click="linkGroup(group)">关联</button></footer>
          </article>
        </div>
      </section>
      <section v-if="ignoredPairs.length" class="dedup-fold">
        <button type="button" class="fold-head" :aria-expanded="ignoredOpen" @click="ignoredOpen = !ignoredOpen"><span>已忽略 ({{ ignoredPairs.length }})</span><IconSvg :name="ignoredOpen ? 'chevron-down' : 'chevron-right'" :size="14" disable-motion /></button>
        <ul v-if="ignoredOpen" class="ignored-list">
          <li v-for="pair in ignoredPairs" :key="pair.key" class="ignored-row"><span class="ignored-name">{{ pair.aTitle || pair.aUid }} ↔ {{ pair.bTitle || pair.bUid }}</span><button type="button" class="btn btn-subtle" :disabled="ignoredAction === pair.key" @click="restoreIgnored(pair)">恢复</button></li>
        </ul>
      </section>
    </template>
    <div v-if="zoomView" class="dedup-zoom" role="dialog" aria-label="预览" @click="zoomView = null">
      <img :src="zoomView.url" :alt="zoomView.title" />
      <div class="zoom-bar"><span>{{ zoomView.title }}</span><button type="button" class="icon-btn" aria-label="关闭" data-tooltip="关闭" @click="zoomView = null"><IconSvg name="close" :size="16" /></button></div>
    </div>
  </section>
</template>
<style scoped>
.dedup-page { width: 100%; height: 100%; overflow-y: auto; padding: 12px 16px 24px; display: flex; flex-direction: column; gap: 12px; background: var(--ds-background-primary); }
.dedup-bar { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; min-height: 36px; }
.dedup-tabs { display: inline-flex; gap: 2px; padding: 2px; border-radius: var(--ds-radius-md); background: var(--ds-surface-primary); box-shadow: inset 0 0 0 var(--ds-border-width) var(--ds-border-subtle); }
.dedup-tab { height: 28px; padding: 0 12px; border-radius: var(--ds-radius-sm); display: inline-flex; align-items: center; gap: 6px; font-size: var(--ds-text-small); color: var(--ds-foreground-secondary); }
.dedup-tab.is-active { background: var(--ds-background-elevated); color: var(--ds-foreground-primary); font-weight: var(--ds-weight-medium); box-shadow: var(--ds-shadow-low); }
.tab-count, .strip-status { font-size: var(--ds-text-micro); color: var(--ds-foreground-tertiary); font-variant-numeric: tabular-nums; }
.dedup-thresholds { display: inline-flex; align-items: center; gap: 4px; }
.chip-btn { height: 28px; padding: 0 10px; border-radius: var(--ds-radius-md); font-size: var(--ds-text-mini); color: var(--ds-foreground-secondary); background: var(--ds-surface-primary); }
.chip-btn.is-active { background: var(--ds-accent-tint); color: var(--ds-accent-foreground); font-weight: var(--ds-weight-medium); }
.dedup-bar-actions { margin-left: auto; display: inline-flex; align-items: center; gap: 8px; }
.dedup-error { margin: 0; color: var(--ds-danger-foreground); font-size: var(--ds-text-mini); }
.dedup-empty { margin: 48px 0; text-align: center; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-small); }
.dedup-strips { display: flex; flex-direction: column; gap: 12px; }
.strip-card { display: flex; flex-direction: column; gap: 8px; padding: 12px; border-radius: var(--ds-radius-xl); background: var(--ds-background-elevated); box-shadow: inset 0 0 0 var(--ds-border-width) var(--ds-border-subtle); }
.strip-assets { display: flex; align-items: stretch; gap: 10px; overflow-x: auto; padding-bottom: 2px; }
.asset-tile { flex: none; width: 148px; display: flex; flex-direction: column; gap: 4px; padding: 4px; border-radius: var(--ds-radius-lg); text-align: left; background: transparent; color: var(--ds-foreground-primary); transition: background-color var(--ds-duration-fast), box-shadow var(--ds-duration-fast); }
.asset-tile:hover:not(:disabled) { background: var(--ds-surface-primary); }
.asset-tile.is-keep { background: var(--ds-accent-tint); box-shadow: inset 0 0 0 1px var(--ds-accent); }
.asset-tile.is-protected { opacity: .88; }
.tile-media { position: relative; width: 100%; height: 104px; border-radius: var(--ds-radius-md); overflow: hidden; background: var(--ds-surface-secondary); display: flex; align-items: center; justify-content: center; }
.tile-media img { width: 100%; height: 100%; object-fit: cover; display: block; }
.tile-fallback { font-size: var(--ds-text-micro); color: var(--ds-foreground-tertiary); font-weight: var(--ds-weight-medium); }
.tile-badge { position: absolute; top: 6px; right: 6px; padding: 0 6px; height: 18px; border-radius: var(--ds-radius-sm); background: rgb(0 0 0 / 56%); color: #fff; font-size: var(--ds-text-micro); display: inline-flex; align-items: center; font-variant-numeric: tabular-nums; }
.tile-badge.is-keep { background: var(--ds-accent); color: var(--ds-accent-contrast, #fff); }
.tile-badge.is-lock { background: var(--ds-gold-tint); color: var(--ds-gold-foreground); }
.tile-name, .tile-meta { width: 100%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.tile-name { font-size: var(--ds-text-mini); color: var(--ds-foreground-primary); }
.tile-meta { font-size: var(--ds-text-micro); color: var(--ds-foreground-tertiary); font-variant-numeric: tabular-nums; }
.strip-foot { display: flex; align-items: center; justify-content: flex-end; gap: 8px; }
.dedup-fold { display: flex; flex-direction: column; gap: 8px; padding-top: 8px; }
.fold-head { align-self: flex-start; display: inline-flex; align-items: center; gap: 6px; height: 28px; padding: 0 8px; border-radius: var(--ds-radius-md); font-size: var(--ds-text-mini); color: var(--ds-foreground-secondary); }
.fold-head:hover { background: var(--ds-surface-primary); }
.ignored-list { margin: 0; padding: 0; list-style: none; display: flex; flex-direction: column; gap: 6px; }
.ignored-row { display: flex; align-items: center; justify-content: space-between; gap: 8px; padding: 8px 12px; border-radius: var(--ds-radius-md); background: var(--ds-surface-primary); }
.ignored-name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--ds-text-mini); color: var(--ds-foreground-secondary); }
.dedup-zoom { position: fixed; inset: 0; z-index: 60; background: rgb(0 0 0 / 76%); display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 12px; padding: 24px; }
.dedup-zoom img { max-width: 92vw; max-height: 82vh; object-fit: contain; border-radius: var(--ds-radius-md); }
.zoom-bar { display: flex; align-items: center; gap: 12px; color: #fff; font-size: var(--ds-text-mini); }
</style>
