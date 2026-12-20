<script setup lang="ts">
import { computed, ref } from 'vue'
import { isAtDefaultValue, percentForValue, stepSliderValue, valueFromPointerX } from '../utils/magneticSlider'

const props = withDefaults(defineProps<{ modelValue: number; min: number; max: number; step?: number; defaultValue?: number; label: string; valueLabel?: string; showReadout?: boolean; disabled?: boolean }>(), { step: undefined, defaultValue: undefined, valueLabel: '', showReadout: false, disabled: false })
const emit = defineEmits<{ 'update:modelValue': [value: number] }>()
const trackRef = ref<HTMLElement | null>(null), dragging = ref(false)
let capturedPointerId = -1
const options = computed(() => ({ min: props.min, max: props.max, step: props.step, defaultValue: props.defaultValue }))
const fillPercent = computed(() => percentForValue(props.modelValue, props.min, props.max))
const tickPercent = computed(() => props.defaultValue === undefined ? null : percentForValue(props.defaultValue, props.min, props.max))
const atDefault = computed(() => isAtDefaultValue(props.modelValue, options.value))
const readoutText = computed(() => props.valueLabel || String(props.modelValue))
const commit = (v: number) => { if (!props.disabled && v !== props.modelValue) emit('update:modelValue', v) }
const resetToDefault = () => { if (props.defaultValue !== undefined) commit(props.defaultValue) }
const valueAt = (clientX: number) => { const r = trackRef.value?.getBoundingClientRect(); return r ? valueFromPointerX(clientX, r.left, r.width, options.value) : null }

function onPointerDown(ev: PointerEvent) {
  if (props.disabled || ev.button !== 0 || !trackRef.value) return
  capturedPointerId = ev.pointerId; dragging.value = true; trackRef.value.setPointerCapture(ev.pointerId); trackRef.value.focus({ preventScroll: true })
  const v = valueAt(ev.clientX); if (v !== null) commit(v)
}
function onPointerMove(ev: PointerEvent) { if (dragging.value && ev.pointerId === capturedPointerId && !props.disabled) { const v = valueAt(ev.clientX); if (v !== null) commit(v) } }
function endDrag(ev: PointerEvent) {
  if (ev.pointerId !== capturedPointerId) return
  dragging.value = false; capturedPointerId = -1
  if (trackRef.value?.hasPointerCapture(ev.pointerId)) trackRef.value.releasePointerCapture(ev.pointerId)
}
function onKeydown(ev: KeyboardEvent) {
  if (props.disabled) return
  if (ev.key === 'ArrowRight' || ev.key === 'ArrowUp') commit(stepSliderValue(props.modelValue, 1, options.value))
  else if (ev.key === 'ArrowLeft' || ev.key === 'ArrowDown') commit(stepSliderValue(props.modelValue, -1, options.value))
  else if (ev.key === 'Home') commit(props.min)
  else if (ev.key === 'End') commit(props.max)
  else return
  ev.preventDefault()
}
</script>
<template>
  <span class="magnetic-slider-wrap" :class="{ 'is-disabled': disabled, 'is-dragging': dragging, 'is-at-default': atDefault }">
    <span ref="trackRef" class="magnetic-slider" role="slider" tabindex="0" :aria-label="label" :aria-valuemin="min" :aria-valuemax="max" :aria-valuenow="modelValue" :aria-valuetext="readoutText" :aria-disabled="disabled || undefined" :title="defaultValue !== undefined ? '双击恢复默认值' : undefined" :style="{ '--ds-magnetic-fill': `${fillPercent}%` }" @pointerdown="onPointerDown" @pointermove="onPointerMove" @pointerup="endDrag" @pointercancel="endDrag" @dblclick="resetToDefault" @keydown="onKeydown">
      <span class="magnetic-track" aria-hidden="true" /><span class="magnetic-fill" aria-hidden="true" />
      <span v-if="tickPercent !== null" class="magnetic-default-tick" aria-hidden="true" :style="{ left: `${tickPercent}%` }" />
      <span class="magnetic-thumb" aria-hidden="true" :style="{ left: `${fillPercent}%` }" />
    </span>
    <output v-if="showReadout" class="magnetic-readout">{{ readoutText }}</output>
  </span>
</template>
<style scoped>
.magnetic-slider-wrap { display: inline-flex; align-items: center; gap: 8px; min-width: 0; flex: 1; }
.magnetic-slider-wrap.is-disabled { opacity: var(--ds-opacity-disabled); pointer-events: none; }
.magnetic-slider { position: relative; flex: 1; min-width: 0; height: 20px; margin-inline: 8px; display: block; touch-action: none; cursor: grab; border-radius: var(--ds-radius-full); outline-offset: 2px; }
.magnetic-slider-wrap.is-dragging .magnetic-slider { cursor: grabbing; } .magnetic-slider:focus-visible { outline: 1px solid var(--ds-accent); outline-offset: 2px; }
.magnetic-track { position: absolute; left: 0; right: 0; top: 50%; height: 4px; translate: 0 -50%; border-radius: var(--ds-radius-full); background: var(--ds-border-strong); }
.magnetic-fill { position: absolute; left: 0; top: 50%; height: 4px; translate: 0 -50%; width: var(--ds-magnetic-fill, 0%); border-radius: var(--ds-radius-full); background: var(--ds-accent); transition: width var(--ds-duration-release) var(--ds-easing-spring-ui); }
.magnetic-default-tick { position: absolute; top: 50%; width: 2px; height: 12px; translate: -50% -50%; border-radius: var(--ds-radius-full); background: var(--ds-foreground-secondary); transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), height var(--ds-duration-fast) var(--ds-easing-standard); }
.magnetic-slider-wrap.is-at-default .magnetic-default-tick { background: var(--ds-accent); height: 14px; }
.magnetic-thumb { position: absolute; top: 50%; width: 16px; height: 16px; translate: -50% -50%; border-radius: var(--ds-radius-full); background: #ffffff; border: 1px solid rgba(24, 24, 24, .18); box-shadow: 0 1px 3px rgba(0, 0, 0, .2); transition: left var(--ds-duration-release) var(--ds-easing-spring-ui), transform var(--ds-duration-release) var(--ds-easing-spring-ui), border-color var(--ds-duration-fast) var(--ds-easing-standard); }
.magnetic-slider:hover .magnetic-thumb { transform: scale(1.08); }
[data-theme='dark'] .magnetic-track { background: rgba(255, 255, 255, .2); }
[data-theme='dark'] .magnetic-thumb { border-color: rgba(255, 255, 255, .28); box-shadow: 0 1px 3px rgba(0, 0, 0, .45); }
.magnetic-slider-wrap.is-dragging .magnetic-fill { transition: none; }
.magnetic-slider-wrap.is-dragging .magnetic-thumb { transform: scale(1.14); border-color: var(--ds-accent); transition: transform var(--ds-duration-press) ease-out, border-color var(--ds-duration-fast) var(--ds-easing-standard); }
@media (prefers-reduced-motion: reduce) { .magnetic-fill, .magnetic-thumb, .magnetic-slider:hover .magnetic-thumb, .magnetic-slider-wrap.is-dragging .magnetic-thumb { transform: none; transition: border-color var(--ds-duration-fast); } }
html[data-motion-paused='true'] :is(.magnetic-fill, .magnetic-thumb, .magnetic-slider:hover .magnetic-thumb, .magnetic-slider-wrap.is-dragging .magnetic-thumb) { transform: none; transition: border-color var(--ds-duration-fast); }
.magnetic-readout { flex-shrink: 0; font-variant-numeric: tabular-nums; font-size: var(--ds-text-micro); color: var(--ds-foreground-secondary); text-align: right; }
</style>
