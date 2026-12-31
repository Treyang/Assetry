<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { assetryClient } from '../api/client'
import type { ScreenshotCleanupPreviewDTO, ScreenshotCleanupRuleDTO } from '../types/ipc'
import { formatBytes } from '../utils/format'
import { cleanupRuleCutoffMs, cleanupSkipNote } from '../utils/screenshotCleanup'
import { useNativeDialog } from '../utils/dialog'
import IconSvg from './IconSvg.vue'

const props = defineProps<{ open: boolean; libraryReadOnly: boolean; rule?: ScreenshotCleanupRuleDTO | null }>()
const emit = defineEmits<{ close: []; toast: [message: string]; changed: [] }>()

const dlg = useNativeDialog(() => props.open)
const preview = ref<ScreenshotCleanupPreviewDTO | null>(null), loading = ref(false), running = ref(false), listOpen = ref(false), errorText = ref('')
let seq = 0

const activeRule = computed<ScreenshotCleanupRuleDTO>(() => props.rule ?? { id: 'preset-6m', label: '6 个月前', value: 6, unit: 'month' })
const summary = computed(() => {
  const p = preview.value
  if (!p) return loading.value ? '正在统计…' : ''
  return `${p.count} 张 · ${formatBytes(p.sizeBytes)}`
})
const skipNote = computed(() => cleanupSkipNote(preview.value?.skipped ?? 0))
const canConfirm = computed(() => Boolean(preview.value && preview.value.count > 0 && !props.libraryReadOnly && !running.value && !loading.value))

async function loadPreview() {
  const mine = ++seq
  loading.value = true; errorText.value = ''
  try {
    const r = activeRule.value
    const cutoff = cleanupRuleCutoffMs(r)
    const monthsHint = r.unit === 'month' ? r.value : 0
    const next = await assetryClient.previewExpiredScreenshots(monthsHint, cutoff)
    if (mine === seq) preview.value = { ...next, items: next.items ?? [] }
  } catch (err) {
    if (mine === seq) { preview.value = null; errorText.value = err instanceof Error && err.message ? err.message : '统计失败' }
  } finally {
    if (mine === seq) loading.value = false
  }
}
async function confirmCleanup() {
  if (!canConfirm.value) return
  running.value = true
  try {
    const r = activeRule.value
    const cutoff = cleanupRuleCutoffMs(r)
    const monthsHint = r.unit === 'month' ? r.value : 0
    const result = await assetryClient.cleanupExpiredScreenshots(monthsHint, cutoff)
    emit('toast', result.message || (result.deleted > 0 ? `已清理 ${result.deleted} 张（⌘Z 可撤回）` : '没有可清理的截屏'))
    emit('changed')
    emit('close')
  } catch (err) {
    errorText.value = err instanceof Error && err.message ? err.message : '清理失败'
  } finally { running.value = false }
}

watch(() => [props.open, props.rule?.id, props.rule?.value, props.rule?.unit] as const, ([open]) => {
  if (!open) { preview.value = null; listOpen.value = false; errorText.value = ''; return }
  void loadPreview()
}, { immediate: true })
</script>
<template>
  <dialog :ref="dlg.dialogRef" class="assetry-dialog screenshot-cleanup" aria-labelledby="screenshot-cleanup-title" closedby="any" @close="emit('close')" @pointerdown="dlg.outsideDown" @pointerup="dlg.outsideUp">
    <header class="dlg-head">
      <h1 id="screenshot-cleanup-title">清理 · {{ activeRule.label }}</h1>
      <button type="button" class="icon-btn" aria-label="关闭" data-tooltip="关闭" @click="emit('close')"><IconSvg name="close" /></button>
    </header>
    <div class="dlg-body">
      <p v-if="errorText" class="cleanup-error" role="alert">{{ errorText }}</p>
      <section class="cleanup-preview" aria-live="polite">
        <strong>{{ summary }}</strong>
        <span v-if="skipNote" class="cleanup-skip">{{ skipNote }}</span>
        <button v-if="preview && preview.items.length" type="button" class="cleanup-list-toggle" :aria-expanded="listOpen" @click="listOpen = !listOpen">{{ listOpen ? '收起列表' : '查看列表' }}</button>
        <ul v-if="listOpen && preview" class="cleanup-list">
          <li v-for="item in preview.items" :key="item.id"><span class="cleanup-name">{{ item.title || item.uid }}</span><span class="cleanup-meta">{{ formatBytes(item.sizeBytes) }}</span></li>
        </ul>
      </section>
      <footer class="dlg-foot">
        <button type="button" class="btn btn-subtle" @click="emit('close')">取消</button>
        <button type="button" class="btn btn-primary" :disabled="!canConfirm" @click="confirmCleanup">{{ running ? '清理中…' : '移入系统废纸篓' }}</button>
      </footer>
    </div>
  </dialog>
</template>
<style scoped>
.screenshot-cleanup { width: min(400px, calc(100vw - 32px)); }
.dlg-head { display: flex; justify-content: space-between; align-items: center; padding: 20px 24px 12px; }
.dlg-head h1 { margin: 0; font-size: var(--ds-text-title); font-weight: var(--ds-weight-semibold); }
.dlg-body { padding: 8px 24px 24px; display: flex; flex-direction: column; gap: 16px; }
.cleanup-error { margin: 0; color: var(--ds-danger-foreground); font-size: var(--ds-text-mini); }
.cleanup-preview { display: flex; flex-direction: column; align-items: flex-start; gap: 8px; padding: 12px 16px; border-radius: var(--ds-radius-lg); background: var(--ds-surface-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); }
.cleanup-preview strong { font-size: var(--ds-text-body); font-weight: var(--ds-weight-medium); color: var(--ds-foreground-primary); }
.cleanup-skip { color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); }
.cleanup-list-toggle { height: var(--ds-size-xs); padding: 0 8px; border-radius: var(--ds-radius-md); font-size: var(--ds-text-mini); color: var(--ds-accent); }
.cleanup-list-toggle:hover { background: var(--ds-accent-tint); }
.cleanup-list { margin: 0; padding: 0; list-style: none; width: 100%; max-height: 168px; overflow-y: auto; display: flex; flex-direction: column; gap: 4px; }
.cleanup-list li { display: flex; align-items: center; justify-content: space-between; gap: 12px; font-size: var(--ds-text-mini); color: var(--ds-foreground-secondary); }
.cleanup-name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.cleanup-meta { flex: none; color: var(--ds-foreground-tertiary); font-variant-numeric: tabular-nums; }
.dlg-foot { display: flex; justify-content: flex-end; gap: 8px; padding-top: 4px; }
</style>
