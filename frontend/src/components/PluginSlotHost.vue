<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { assetryClient } from '../api/client'
import type { PluginSlotReq } from '../types/ipc'
import { clampSlotRect, mergeCornerRadii, shouldReportSlot, slotVisible, type SlotBounds, type SlotRadii, type SlotReportLike } from '../utils/pluginSlot'

const props = defineProps<{ pluginId: string; pageId: string; page: string; itemId?: string; mountUid?: string; suppressed?: boolean; height?: number; flush?: boolean }>()
const hostRef = ref<HTMLElement | null>(null)
const heightStyle = computed(() => props.height && props.height > 0 ? { height: `${Math.round(props.height)}px` } : undefined)
let lastReport: SlotReportLike | null = null, observer: ResizeObserver | null = null, rafId = 0, disposed = false

function readRadii(node: Element): SlotRadii {
  const cs = window.getComputedStyle(node)
  return [
    parseFloat(cs.borderTopLeftRadius) || 0,
    parseFloat(cs.borderTopRightRadius) || 0,
    parseFloat(cs.borderBottomRightRadius) || 0,
    parseFloat(cs.borderBottomLeftRadius) || 0,
  ]
}
function measureClipAndRadii(el: HTMLElement, rect: DOMRect): { clip: SlotBounds; radii: SlotRadii } {
  let clip: SlotBounds = { top: 0, left: 0, right: window.innerWidth, bottom: window.innerHeight }
  let radii = readRadii(el)
  for (let p = el.parentElement; p; p = p.parentElement) {
    const cs = window.getComputedStyle(p)
    const ox = cs.overflowX, oy = cs.overflowY
    if (ox === 'visible' && oy === 'visible') continue
    const pr = p.getBoundingClientRect()
    const bl = parseFloat(cs.borderLeftWidth) || 0, bt = parseFloat(cs.borderTopWidth) || 0
    const br = parseFloat(cs.borderRightWidth) || 0, bb = parseFloat(cs.borderBottomWidth) || 0
    const innerLeft = pr.left + bl, innerTop = pr.top + bt, innerRight = pr.right - br, innerBottom = pr.bottom - bb
    clip = {
      top: Math.max(clip.top, innerTop),
      left: Math.max(clip.left, innerLeft),
      right: Math.min(clip.right, innerRight),
      bottom: Math.min(clip.bottom, innerBottom),
    }
    const ar = readRadii(p)
    const innerAr: SlotRadii = [Math.max(0, ar[0] - Math.max(bl, bt)), Math.max(0, ar[1] - Math.max(br, bt)), Math.max(0, ar[2] - Math.max(br, bb)), Math.max(0, ar[3] - Math.max(bl, bb))]
    if (innerAr[0] || innerAr[1] || innerAr[2] || innerAr[3]) {
      const eps = 2
      const atL = rect.left <= innerLeft + eps, atT = rect.top <= innerTop + eps
      const atR = rect.right >= innerRight - eps, atB = rect.bottom >= innerBottom - eps
      radii = mergeCornerRadii(radii, innerAr, [atT && atL, atT && atR, atB && atR, atB && atL])
    }
  }
  return { clip, radii }
}
function buildReport(visibleOverride?: boolean): PluginSlotReq | null {
  const el = hostRef.value; if (!el) return null
  const r = el.getBoundingClientRect()
  const { clip, radii } = measureClipAndRadii(el, r)
  const c = clampSlotRect({ top: r.top, left: r.left, width: r.width, height: r.height }, { width: window.innerWidth, height: window.innerHeight }, clip)
  return { pluginId: props.pluginId, pageId: props.pageId, page: props.page, itemId: props.itemId || undefined, mountUid: props.mountUid || undefined, x: c.x, y: c.y, width: c.width, height: c.height, radii, visible: visibleOverride ?? slotVisible(Boolean(props.suppressed), c) }
}
function reportNow(visibleOverride?: boolean) {
  if (disposed) return
  const req = buildReport(visibleOverride)
  if (!req || !shouldReportSlot(lastReport, req)) return
  lastReport = req; void assetryClient.setPluginSlot(req)
}
function scheduleReport() { if (!disposed && !rafId) rafId = window.requestAnimationFrame(() => { rafId = 0; reportNow() }) }

watch(() => [props.pluginId, props.pageId, props.page, props.itemId ?? '', props.mountUid ?? ''], () => { lastReport = null; void nextTick(() => reportNow()) })
watch(() => Boolean(props.suppressed), (sup) => { if (sup) reportNow(false); else { lastReport = null; void nextTick(() => reportNow()) } })
watch(() => props.height ?? 0, scheduleReport)
onMounted(async () => {
  await nextTick()
  if (hostRef.value && typeof ResizeObserver !== 'undefined') { observer = new ResizeObserver(scheduleReport); observer.observe(hostRef.value) }
  window.addEventListener('resize', scheduleReport); window.addEventListener('scroll', scheduleReport, true); reportNow()
})
onBeforeUnmount(() => {
  disposed = true; if (rafId) window.cancelAnimationFrame(rafId); observer?.disconnect()
  window.removeEventListener('resize', scheduleReport); window.removeEventListener('scroll', scheduleReport, true)
  const hidden = lastReport ? { ...lastReport, visible: false } : buildReport(false)
  if (hidden) void assetryClient.setPluginSlot(hidden)
  lastReport = null
})
</script>
<template>
  <div ref="hostRef" class="plugin-slot-host" :class="{ 'is-flush': flush }" :style="heightStyle" role="region" :aria-label="`${pluginId} 插件页面区域`"><span v-if="!suppressed" class="plugin-slot-hint">插件页面加载中…</span></div>
</template>
<style scoped>
.plugin-slot-host { width: 100%; height: 100%; min-height: 120px; display: grid; place-items: center; border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-xl); background: var(--ds-background-secondary); overflow: hidden; }
.plugin-slot-host.is-flush { border: 0; border-radius: 0; background: var(--ds-background-primary); }
.plugin-slot-hint { color: var(--ds-foreground-tertiary); font-size: var(--ds-text-small); pointer-events: none; }
@media (prefers-reduced-motion: reduce) { .plugin-slot-host { transition: border-color var(--ds-duration-fast); } }
html[data-motion-paused='true'] .plugin-slot-host { transition: border-color var(--ds-duration-fast); }
</style>
