<script lang="ts">
const HOST_SELECTOR = 'button, a, [role="menuitem"], [role="tab"], [role="option"]'
</script>
<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { resolveIconWeight } from '../icons/data'
import { attach, type MotionHandle } from '../icons/motion'

// 按 kubai-line 24×24 网格、圆角描边、三档线宽与宿主悬停动效规范绘制的「未整理」图标：
// 三格圆角框与 KUBAI_ICONS.all 严格对齐，右上角换成待整理圆点，悬停时圆点轻弹并依次缩放三格。
const props = defineProps<{ size?: number; disableMotion?: boolean }>()
const glyphSize = computed(() => props.size ?? 16)
const frameSize = computed(() => Math.max(24, glyphSize.value))
const weight = computed(() => resolveIconWeight(glyphSize.value))
const strokeW = computed(() => Number(weight.value))

const rootRef = ref<HTMLElement | null>(null)
const svgRef = ref<SVGSVGElement | null>(null)
let handle: MotionHandle | null = null
let hostEl: Element | null = null

const disposeMotion = () => { handle?.stop(); handle = null }
function ensureMotion(): MotionHandle | null {
  if (props.disableMotion || handle || !svgRef.value) return handle
  handle = attach(svgRef.value, [
    { t: 'keys', on: [['t0'], ['t2'], ['t3']], by: true, stagger: 65, o: [12, 12], s: [0.88, 1.03] },
    { t: 'bounce', on: ['dot'], o: [17.5, 7], amp: 0.9 },
  ])
  return handle
}
const isHostDisabled = () => Boolean(hostEl && (('disabled' in hostEl && (hostEl as HTMLButtonElement).disabled) || hostEl.getAttribute('aria-disabled') === 'true'))
const onPointerEnter = () => { if (!props.disableMotion && !isHostDisabled()) ensureMotion()?.hover(true) }
const onPointerLeave = () => { handle?.hover(false) }
function unbindHost() {
  if (!hostEl) return
  hostEl.removeEventListener('pointerenter', onPointerEnter)
  hostEl.removeEventListener('pointerleave', onPointerLeave)
  hostEl = null
}
function bindHost() {
  unbindHost()
  const root = rootRef.value
  if (!root || props.disableMotion) return
  hostEl = root.closest(HOST_SELECTOR) ?? root
  hostEl.addEventListener('pointerenter', onPointerEnter)
  hostEl.addEventListener('pointerleave', onPointerLeave)
}
onMounted(bindHost)
watch([weight, () => props.disableMotion], async () => { disposeMotion(); await nextTick(); bindHost() })
onBeforeUnmount(() => { unbindHost(); disposeMotion() })
</script>
<template>
  <span ref="rootRef" class="icon-svg icon-frame icon-unorganized" :style="{ width: `${frameSize}px`, height: `${frameSize}px` }" aria-hidden="true">
    <svg ref="svgRef" class="icon-glyph" :width="glyphSize" :height="glyphSize" viewBox="0 0 24 24" fill="none" data-variant="outline" :data-icon-weight="weight" aria-hidden="true">
      <g data-l="all">
        <g data-l="t0">
          <rect x="3.25" y="3.25" width="7.5" height="7.5" rx="2.2" stroke="currentColor" :stroke-width="strokeW" stroke-linecap="round" stroke-linejoin="round" pathLength="1" />
        </g>
        <g data-l="dot">
          <circle cx="17.5" cy="7" r="3.25" stroke="currentColor" :stroke-width="strokeW" pathLength="1" />
        </g>
        <g data-l="t2">
          <rect x="3.25" y="13.75" width="7.5" height="7.5" rx="2.2" stroke="currentColor" :stroke-width="strokeW" stroke-linecap="round" stroke-linejoin="round" pathLength="1" />
        </g>
        <g data-l="t3">
          <rect x="13.75" y="13.75" width="7.5" height="7.5" rx="2.2" stroke="currentColor" :stroke-width="strokeW" stroke-linecap="round" stroke-linejoin="round" pathLength="1" />
        </g>
      </g>
    </svg>
  </span>
</template>
<style scoped>
.icon-frame { flex: 0 0 auto; display: inline-flex; align-items: center; justify-content: center; }
.icon-glyph { flex: 0 0 auto; display: block; overflow: visible; }
</style>
