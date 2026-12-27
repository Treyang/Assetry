<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, ref } from 'vue'

type TooltipPos = 'right' | 'bottom' | 'top' | 'left'

const text = ref('')
const visible = ref(false)
const pos = ref<TooltipPos>('top')
const coords = ref({ left: 0, top: 0 })
const tipRef = ref<HTMLElement | null>(null)
let activeEl: HTMLElement | null = null

function inferPos(el: HTMLElement): TooltipPos {
  const declared = el.dataset.tooltipPos
  if (declared === 'right' || declared === 'bottom' || declared === 'top' || declared === 'left') return declared
  if (el.closest('.primary-rail')) return 'right'
  if (el.closest('.topbar, .inspector-head, .dlg-head, .panel-head')) return 'bottom'
  return 'top'
}

function clamp(v: number, min: number, max: number): number {
  return Math.max(min, Math.min(max, v))
}

function place(el: HTMLElement, tipEl: HTMLElement, preferred: TooltipPos) {
  const r = el.getBoundingClientRect()
  const tw = tipEl.offsetWidth || 48
  const th = tipEl.offsetHeight || 26
  const vw = window.innerWidth
  const vh = window.innerHeight
  const gap = 8
  const pad = 8

  let chosen: TooltipPos = preferred
  if (preferred === 'right' && r.right + gap + tw > vw - pad) chosen = 'left'
  else if (preferred === 'left' && r.left - gap - tw < pad) chosen = 'right'
  else if (preferred === 'bottom' && r.bottom + gap + th > vh - pad) chosen = 'top'
  else if (preferred === 'top' && r.top - gap - th < pad) chosen = 'bottom'

  let left = 0
  let top = 0
  if (chosen === 'right') {
    left = r.right + gap + 2
    top = r.top + (r.height - th) / 2
  } else if (chosen === 'left') {
    left = r.left - gap - 2 - tw
    top = r.top + (r.height - th) / 2
  } else if (chosen === 'bottom') {
    left = r.left + (r.width - tw) / 2
    top = r.bottom + gap
  } else {
    left = r.left + (r.width - tw) / 2
    top = r.top - gap - th
  }
  pos.value = chosen
  coords.value = {
    left: Math.round(clamp(left, pad, Math.max(pad, vw - tw - pad))),
    top: Math.round(clamp(top, pad, Math.max(pad, vh - th - pad))),
  }
}

async function showFor(el: HTMLElement) {
  const label = el.dataset.tooltip?.trim()
  if (!label) { hide(); return }
  activeEl = el
  text.value = label
  const preferred = inferPos(el)
  pos.value = preferred
  visible.value = true
  try { tipRef.value?.showPopover?.() } catch {}
  await nextTick()
  if (activeEl !== el || !tipRef.value) return
  place(el, tipRef.value, preferred)
}

function hide() {
  activeEl = null
  visible.value = false
  try { tipRef.value?.hidePopover?.() } catch {}
}

function findTarget(node: EventTarget | null): HTMLElement | null {
  return node instanceof Element ? node.closest<HTMLElement>('[data-tooltip]') : null
}

function onPointerOver(e: PointerEvent) {
  const el = findTarget(e.target)
  if (!el) { hide(); return }
  if (el !== activeEl) void showFor(el)
}

function onPointerOut(e: PointerEvent) {
  if (!activeEl) return
  const next = findTarget(e.relatedTarget)
  if (next === activeEl) return
  hide()
}

function onFocusIn(e: FocusEvent) {
  const el = findTarget(e.target)
  if (el && el.matches(':focus-visible')) void showFor(el)
}

function onKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape') hide()
}

let mo: MutationObserver | null = null
onMounted(() => {
  document.addEventListener('pointerover', onPointerOver, true)
  document.addEventListener('pointerout', onPointerOut, true)
  document.addEventListener('pointerdown', hide, true)
  document.addEventListener('focusin', onFocusIn, true)
  document.addEventListener('focusout', hide, true)
  document.addEventListener('scroll', hide, true)
  document.addEventListener('keydown', onKeydown, true)
  // 当活跃元素文案动态变化（如复制按钮变为「已复制」）时实时同步气泡文案
  mo = new MutationObserver(() => {
    if (!activeEl || !visible.value) return
    const next = activeEl.dataset.tooltip?.trim() || ''
    if (!next) hide()
    else if (next !== text.value) {
      text.value = next
      void nextTick(() => { if (activeEl && tipRef.value) place(activeEl, tipRef.value, inferPos(activeEl)) })
    }
  })
  mo.observe(document.body, { subtree: true, attributes: true, attributeFilter: ['data-tooltip'] })
})

onBeforeUnmount(() => {
  mo?.disconnect()
  document.removeEventListener('pointerover', onPointerOver, true)
  document.removeEventListener('pointerout', onPointerOut, true)
  document.removeEventListener('pointerdown', hide, true)
  document.removeEventListener('focusin', onFocusIn, true)
  document.removeEventListener('focusout', hide, true)
  document.removeEventListener('scroll', hide, true)
  document.removeEventListener('keydown', onKeydown, true)
})
</script>
<template>
  <Teleport to="body">
    <div
      ref="tipRef"
      popover="manual"
      class="ds-icon-tooltip"
      :class="[`is-${pos}`, { 'is-open': visible }]"
      :style="{ left: `${coords.left}px`, top: `${coords.top}px` }"
      role="tooltip"
      aria-hidden="true"
    >{{ text }}</div>
  </Teleport>
</template>
<style scoped>
.ds-icon-tooltip {
  position: fixed;
  inset: auto;
  margin: 0;
  border: 0;
  z-index: 260;
  padding: var(--ds-space-xs) var(--ds-space-md);
  border-radius: var(--ds-radius-md);
  background: var(--ds-background-elevated);
  color: var(--ds-foreground-primary);
  box-shadow: var(--ds-shadow-menu);
  font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif;
  font-size: var(--ds-text-small);
  font-weight: var(--ds-weight-medium);
  line-height: var(--ds-leading-small);
  white-space: nowrap;
  opacity: 0;
  pointer-events: none;
  transform: scale(0.96);
  transition: opacity var(--ds-duration-snap) var(--ds-easing-decelerate), transform var(--ds-duration-snap) var(--ds-easing-decelerate);
}
.ds-icon-tooltip.is-right { transform: translateX(-3px) scale(0.96); }
.ds-icon-tooltip.is-left { transform: translateX(3px) scale(0.96); }
.ds-icon-tooltip.is-bottom { transform: translateY(-3px) scale(0.96); }
.ds-icon-tooltip.is-top { transform: translateY(3px) scale(0.96); }
.ds-icon-tooltip.is-open {
  opacity: 1;
  transform: translate(0, 0) scale(1);
}
@media (prefers-reduced-motion: reduce) {
  .ds-icon-tooltip { transition: opacity var(--ds-duration-snap); transform: none; }
}
html[data-motion-paused='true'] .ds-icon-tooltip { transition: opacity var(--ds-duration-snap); transform: none; }
</style>
