<script lang="ts">
const HOST_SELECTOR = 'button, a, [role="menuitem"], [role="tab"], [role="option"]'
</script>
<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { resolveIconWeight } from '../icons/data'
import { attach, type MotionHandle } from '../icons/motion'

// 按 kubai-line 24×24 网格、圆角描边、三档线宽与宿主悬停动效规范绘制的「未整理」图标：
// 错落待整理卡片叠层 + 右上角圆点（区别于「全部」的 2×2 四格），悬停时后页轻抬、圆点微弹。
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
    { t: 'keys', on: ['back'], y: [-1.2, 0.2], ms: 320 },
    { t: 'bounce', on: ['dot'], o: [18.5, 5.5], amp: 0.9 },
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
        <g data-l="back">
          <path d="M6.5 8V6C6.5 4.62 7.62 3.5 9 3.5H12.5" stroke="currentColor" :stroke-width="strokeW" stroke-linecap="round" stroke-linejoin="round" pathLength="1" />
        </g>
        <g data-l="front">
          <rect x="3.5" y="8" width="14.5" height="12.5" rx="2.75" stroke="currentColor" :stroke-width="strokeW" stroke-linecap="round" stroke-linejoin="round" pathLength="1" />
          <path d="M7.5 12.75H12.5M7.5 16H11" stroke="currentColor" :stroke-width="strokeW" stroke-linecap="round" stroke-linejoin="round" pathLength="1" />
        </g>
        <g data-l="dot">
          <circle cx="18.75" cy="5.25" r="2.5" fill="currentColor" stroke="none" />
        </g>
      </g>
    </svg>
  </span>
</template>
<style scoped>
.icon-frame { flex: 0 0 auto; display: inline-flex; align-items: center; justify-content: center; }
.icon-glyph { flex: 0 0 auto; display: block; overflow: visible; }
</style>
