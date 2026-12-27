<script lang="ts">
let instanceSeq = 0
const HOST_SELECTOR = 'button, a, [role="menuitem"], [role="tab"], [role="option"], summary, label, h1, h2, h3, h4, .batch-count, .ai-progress-copy, .preview-fallback'
</script>
<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { KUBAI_ICONS, resolveIconWeight, type KubaiIconName } from '../icons/data'
import { attach, type MotionHandle, type MotionSpec } from '../icons/motion'

type IconName = 'logo' | KubaiIconName

const props = defineProps<{
  name: IconName
  size?: number
  disableMotion?: boolean
}>()

const glyphSize = computed(() => props.size ?? 18)
const frameSize = computed(() => Math.max(24, glyphSize.value))
const weight = computed(() => resolveIconWeight(glyphSize.value))
const isLogo = computed(() => props.name === 'logo')

// 实例级唯一 mask 前缀，兼容 SSR 与 node --test（不依赖浏览器 crypto）
const instanceId = `ki-${++instanceSeq}`

const entry = computed(() => (props.name === 'logo' ? null : KUBAI_ICONS[props.name]))
const markup = computed(() => {
  const e = entry.value
  if (!e) return ''
  const raw = e.s[weight.value]
  return 'hasMask' in e && e.hasMask ? raw.replaceAll('__KID__', instanceId) : raw
})

const rootRef = ref<HTMLElement | null>(null)
const svgRef = ref<SVGSVGElement | null>(null)
let handle: MotionHandle | null = null
let hostEl: Element | null = null

function disposeMotion() {
  handle?.stop()
  handle = null
}

function ensureMotion(): MotionHandle | null {
  if (props.disableMotion) return null
  if (handle) return handle
  const el = svgRef.value
  const fx = entry.value?.fx as MotionSpec | readonly MotionSpec[] | null | undefined
  if (!el || !fx) return null
  handle = attach(el, fx)
  return handle
}

function isHostDisabled(): boolean {
  if (!hostEl) return false
  if ('disabled' in hostEl && Boolean((hostEl as HTMLButtonElement).disabled)) return true
  return hostEl.getAttribute('aria-disabled') === 'true'
}

function onPointerEnter() {
  if (isLogo.value || props.disableMotion || isHostDisabled()) return
  ensureMotion()?.hover(true)
}

function onPointerLeave() {
  handle?.hover(false)
}

function unbindHost() {
  if (!hostEl) return
  hostEl.removeEventListener('pointerenter', onPointerEnter)
  hostEl.removeEventListener('pointerleave', onPointerLeave)
  hostEl = null
}

function bindHost() {
  unbindHost()
  const root = rootRef.value
  if (!root || isLogo.value || props.disableMotion) return
  hostEl = root.closest(HOST_SELECTOR) ?? root
  hostEl.addEventListener('pointerenter', onPointerEnter)
  hostEl.addEventListener('pointerleave', onPointerLeave)
}

onMounted(bindHost)

watch([() => props.name, weight, () => props.disableMotion], async () => {
  disposeMotion()
  await nextTick()
  bindHost()
})

onBeforeUnmount(() => {
  unbindHost()
  disposeMotion()
})
</script>
<template>
  <span
    ref="rootRef"
    class="icon-svg icon-frame"
    :class="`icon-${name}`"
    :style="{ width: `${frameSize}px`, height: `${frameSize}px` }"
    aria-hidden="true"
  >
    <svg
      v-if="isLogo"
      class="icon-glyph"
      :width="glyphSize"
      :height="glyphSize"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      stroke-width="1.5"
      stroke-linecap="round"
      stroke-linejoin="round"
      aria-hidden="true"
    >
      <rect x="3.75" y="3.75" width="16.5" height="16.5" rx="4.5" />
      <path d="M8.5 15.5V11a3.5 3.5 0 0 1 7 0v4.5" />
      <circle class="solid-fill" cx="12" cy="16.2" r="1.4" />
    </svg>
    <svg
      v-else
      ref="svgRef"
      class="icon-glyph"
      :width="glyphSize"
      :height="glyphSize"
      viewBox="0 0 24 24"
      fill="none"
      data-variant="outline"
      :data-icon-weight="weight"
      aria-hidden="true"
      v-html="markup"
    />
  </span>
</template>
<style scoped>
.icon-frame { flex: 0 0 auto; display: inline-flex; align-items: center; justify-content: center; }
.icon-glyph { flex: 0 0 auto; display: block; overflow: visible; }
.solid-fill { fill: currentColor; stroke: none; }
</style>
