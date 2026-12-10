<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { assetryClient } from '../api/client'
import type { PluginSlotReq } from '../types/ipc'
import { clampSlotRect, shouldReportSlot, slotVisible, type SlotReportLike } from '../utils/pluginSlot'

/**
 * 插件槽占位宿主（017 M2-B 方案 A）：渲染一块干净占位区域，并把它的视口矩形
 * 经 SetPluginSlot 去抖上报给原生层，由原生 Untrusted WebView 精确贴位覆盖。
 * 任意弹窗/菜单打开时（suppressed=true）立即上报 visible:false 收起原生视图，
 * 严防原生 WebView 压盖 Vue 弹窗；关闭后自动恢复上报。
 */
const props = defineProps<{
  pluginId: string
  pageId: string
  page: string
  itemId?: string
  mountUid?: string
  /** 弹窗/菜单打开期间为 true：强制收起原生插件槽。 */
  suppressed?: boolean
  /** 插件 ui.resize 请求的高度（px）；缺省时填满父容器。 */
  height?: number
}>()

const hostRef = ref<HTMLElement | null>(null)
const heightStyle = computed(() => props.height && props.height > 0 ? { height: `${Math.round(props.height)}px` } : undefined)
let lastReport: SlotReportLike | null = null
let observer: ResizeObserver | null = null
let rafId = 0
let disposed = false

function buildReport(visibleOverride?: boolean): PluginSlotReq | null {
  const el = hostRef.value
  if (!el) return null
  const rect = el.getBoundingClientRect()
  const clamped = clampSlotRect(
    { top: rect.top, left: rect.left, width: rect.width, height: rect.height },
    { width: window.innerWidth, height: window.innerHeight },
  )
  const visible = visibleOverride ?? slotVisible(Boolean(props.suppressed), clamped)
  return {
    pluginId: props.pluginId,
    pageId: props.pageId,
    page: props.page,
    itemId: props.itemId || undefined,
    mountUid: props.mountUid || undefined,
    x: clamped.x,
    y: clamped.y,
    width: clamped.width,
    height: clamped.height,
    visible,
  }
}

function reportNow(visibleOverride?: boolean) {
  if (disposed) return
  const req = buildReport(visibleOverride)
  if (!req) return
  if (!shouldReportSlot(lastReport, req)) return
  lastReport = req
  void assetryClient.setPluginSlot(req)
}

/** rAF 合帧：滚动/缩放一帧内多次布局变化只上报一次终值。 */
function scheduleReport() {
  if (disposed || rafId) return
  rafId = window.requestAnimationFrame(() => {
    rafId = 0
    reportNow()
  })
}

function onWindowGeomChange() {
  scheduleReport()
}

watch(
  () => [props.pluginId, props.pageId, props.page, props.itemId ?? '', props.mountUid ?? ''],
  () => { lastReport = null; void nextTick(() => reportNow()) },
)
watch(
  () => Boolean(props.suppressed),
  (suppressed) => {
    // 模态打开立刻收起（不等待 rAF 合帧），关闭后恢复上报由下一次布局周期触发。
    if (suppressed) reportNow(false)
    else { lastReport = null; void nextTick(() => reportNow()) }
  },
)
watch(
  () => props.height ?? 0,
  () => scheduleReport(),
)

onMounted(async () => {
  await nextTick()
  if (hostRef.value && typeof ResizeObserver !== 'undefined') {
    observer = new ResizeObserver(() => scheduleReport())
    observer.observe(hostRef.value)
  }
  window.addEventListener('resize', onWindowGeomChange)
  window.addEventListener('scroll', onWindowGeomChange, true)
  reportNow()
})

onBeforeUnmount(() => {
  disposed = true
  if (rafId) window.cancelAnimationFrame(rafId)
  observer?.disconnect()
  window.removeEventListener('resize', onWindowGeomChange)
  window.removeEventListener('scroll', onWindowGeomChange, true)
  const hidden = lastReport ? { ...lastReport, visible: false } : buildReport(false)
  if (hidden) void assetryClient.setPluginSlot(hidden)
  lastReport = null
})
</script>

<template>
  <div ref="hostRef" class="plugin-slot-host" :style="heightStyle" role="region" :aria-label="`${pluginId} 插件页面区域`">
    <span class="plugin-slot-hint">插件页面加载中…</span>
  </div>
</template>

<style scoped>
.plugin-slot-host {
  width: 100%;
  height: 100%;
  min-height: 120px;
  display: grid;
  place-items: center;
  border: var(--ds-border-width) solid var(--ds-border-subtle);
  border-radius: var(--ds-radius-xl);
  background: var(--ds-background-secondary);
  box-shadow: var(--ds-shadow-raised);
  overflow: hidden;
}
.plugin-slot-hint {
  color: var(--ds-foreground-tertiary);
  font-size: var(--ds-text-small);
  pointer-events: none;
}
@media (prefers-reduced-motion: reduce) { .plugin-slot-host { transition: border-color var(--ds-duration-fast); } }
html[data-motion-paused='true'] .plugin-slot-host { transition: border-color var(--ds-duration-fast); }
</style>
