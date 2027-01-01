<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { assetryClient } from '../api/client'

type TooltipPos = 'right' | 'bottom' | 'top' | 'left'
const props = defineProps<{ overlayActive?: boolean }>()
const text = ref(''), visible = ref(false), pos = ref<TooltipPos>('top'), coords = ref({ left: 0, top: 0 }), tipRef = ref<HTMLElement | null>(null)
let activeEl: HTMLElement | null = null, mo: MutationObserver | null = null, overlaySent = false

function syncOverlay(show: boolean) {
  if (show && props.overlayActive && text.value) {
    overlaySent = true
    void assetryClient.setOverlayTooltip({ visible: true, text: text.value, x: coords.value.left, y: coords.value.top })
  } else if (overlaySent) {
    overlaySent = false
    void assetryClient.setOverlayTooltip({ visible: false })
  }
}
function inferPos(el: HTMLElement): TooltipPos {
  const d = el.dataset.tooltipPos
  if (d === 'right' || d === 'bottom' || d === 'top' || d === 'left') return d
  return el.closest('.primary-rail') ? 'right' : el.closest('.topbar, .inspector-head, .dlg-head, .panel-head') ? 'bottom' : 'top'
}
function place(el: HTMLElement, tipEl: HTMLElement, preferred: TooltipPos) {
  const r = el.getBoundingClientRect(), tw = tipEl.offsetWidth || 48, th = tipEl.offsetHeight || 26, vw = window.innerWidth, vh = window.innerHeight, gap = 8, pad = 8
  const chosen: TooltipPos = preferred === 'right' && r.right + gap + tw > vw - pad ? 'left'
    : preferred === 'left' && r.left - gap - tw < pad ? 'right'
    : preferred === 'bottom' && r.bottom + gap + th > vh - pad ? 'top'
    : preferred === 'top' && r.top - gap - th < pad ? 'bottom' : preferred
  const left = chosen === 'right' ? r.right + gap + 2 : chosen === 'left' ? r.left - gap - 2 - tw : r.left + (r.width - tw) / 2
  const top = chosen === 'bottom' ? r.bottom + gap : chosen === 'top' ? r.top - gap - th : r.top + (r.height - th) / 2
  pos.value = chosen
  coords.value = { left: Math.round(Math.max(pad, Math.min(Math.max(pad, vw - tw - pad), left))), top: Math.round(Math.max(pad, Math.min(Math.max(pad, vh - th - pad), top))) }
}
async function showFor(el: HTMLElement) {
  if (el.getAttribute('aria-expanded') === 'true') { hide(); return }
  const label = el.dataset.tooltip?.trim(); if (!label) { hide(); return }
  activeEl = el; text.value = label; const preferred = inferPos(el); pos.value = preferred; visible.value = true
  try { tipRef.value?.showPopover?.() } catch {}
  await nextTick()
  if (activeEl === el && tipRef.value) {
    place(el, tipRef.value, preferred)
    syncOverlay(true)
  }
}
function hide() { activeEl = null; visible.value = false; syncOverlay(false); try { tipRef.value?.hidePopover?.() } catch {} }
watch(() => Boolean(props.overlayActive), (active) => {
  if (!active) syncOverlay(false)
  else if (visible.value && activeEl && tipRef.value) { place(activeEl, tipRef.value, inferPos(activeEl)); syncOverlay(true) }
})
const findTarget = (node: EventTarget | null) => node instanceof Element ? node.closest<HTMLElement>('[data-tooltip]') : null
const onPointerOver = (e: PointerEvent) => { const el = findTarget(e.target); if (!el) hide(); else if (el !== activeEl) void showFor(el) }
const onPointerOut = (e: PointerEvent) => { if (activeEl && findTarget(e.relatedTarget) !== activeEl) hide() }
const onFocusIn = (e: FocusEvent) => { const el = findTarget(e.target); if (el?.matches(':focus-visible')) void showFor(el) }
const onKeydown = (e: KeyboardEvent) => { if (e.key === 'Escape') hide() }
const LISTENERS: [string, EventListener][] = [
  ['pointerover', onPointerOver as EventListener], ['pointerout', onPointerOut as EventListener], ['pointerdown', hide],
  ['focusin', onFocusIn as EventListener], ['focusout', hide], ['scroll', hide], ['keydown', onKeydown as EventListener],
]
onMounted(() => {
  for (const [ev, fn] of LISTENERS) document.addEventListener(ev, fn, true)
  mo = new MutationObserver(() => {
    if (!activeEl || !visible.value) return
    if (activeEl.getAttribute('aria-expanded') === 'true') { hide(); return }
    const next = activeEl.dataset.tooltip?.trim() || ''
    if (!next) hide()
    else if (next !== text.value) { text.value = next; void nextTick(() => { if (activeEl && tipRef.value) { place(activeEl, tipRef.value, inferPos(activeEl)); syncOverlay(true) } }) }
  })
  mo.observe(document.body, { subtree: true, attributes: true, attributeFilter: ['data-tooltip', 'aria-expanded'] })
})
onBeforeUnmount(() => { syncOverlay(false); mo?.disconnect(); for (const [ev, fn] of LISTENERS) document.removeEventListener(ev, fn, true) })
</script>
<template>
  <Teleport to="body">
    <div ref="tipRef" popover="manual" class="ds-icon-tooltip" :class="[`is-${pos}`, { 'is-open': visible && !overlayActive }]" :style="{ left: `${coords.left}px`, top: `${coords.top}px` }" role="tooltip" aria-hidden="true">{{ text }}</div>
  </Teleport>
</template>
<style scoped>
.ds-icon-tooltip { position: fixed; inset: auto; margin: 0; border: 0; z-index: 260; padding: var(--ds-space-xs) var(--ds-space-md); border-radius: var(--ds-radius-md); background: var(--ds-background-elevated); color: var(--ds-foreground-primary); box-shadow: var(--ds-shadow-menu); font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-small); font-weight: var(--ds-weight-medium); line-height: var(--ds-leading-small); white-space: nowrap; opacity: 0; pointer-events: none; transform: scale(0.96); transition: opacity var(--ds-duration-snap) var(--ds-easing-decelerate), transform var(--ds-duration-snap) var(--ds-easing-decelerate); }
.ds-icon-tooltip.is-right { transform: translateX(-3px) scale(0.96); } .ds-icon-tooltip.is-left { transform: translateX(3px) scale(0.96); }
.ds-icon-tooltip.is-bottom { transform: translateY(-3px) scale(0.96); } .ds-icon-tooltip.is-top { transform: translateY(3px) scale(0.96); }
.ds-icon-tooltip.is-open { opacity: 1; transform: translate(0, 0) scale(1); }
@media (prefers-reduced-motion: reduce) { .ds-icon-tooltip { transition: opacity var(--ds-duration-snap); transform: none; } }
html[data-motion-paused='true'] .ds-icon-tooltip { transition: opacity var(--ds-duration-snap); transform: none; }
</style>
