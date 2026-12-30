import { onBeforeUnmount } from 'vue'
import { assetryClient } from '../api/client.ts'

export interface DragOutTarget {
  itemId: string
  selectedIds?: ReadonlySet<string>
  width?: number
  height?: number
  allowButton?: boolean
}

export interface DragOutPayload {
  itemIds: string[]
  width?: number
  height?: number
}

export interface PointerLike {
  button?: number
  buttons?: number
  clientX: number
  clientY: number
  pointerId?: number
  pointerType?: string
  target?: EventTarget | null
}

const DEFAULT_THRESHOLD_PX = 6
const INTERACTIVE_SELECTOR = 'button,a,input,textarea,select,audio,video,[contenteditable="true"]'

export function resolveDragItemIds(itemId: string, selectedIds?: ReadonlySet<string>): string[] {
  const id = itemId.trim()
  if (!id) return []
  if (selectedIds && selectedIds.has(id) && selectedIds.size > 1) {
    return [...selectedIds].map((v) => v.trim()).filter(Boolean)
  }
  return [id]
}

export function createItemDragController(opts: {
  startDrag: (payload: DragOutPayload) => unknown
  thresholdPx?: number
}) {
  const threshold = opts.thresholdPx ?? DEFAULT_THRESHOLD_PX
  let active: {
    itemIds: string[]
    startX: number
    startY: number
    pointerId?: number
    width?: number
    height?: number
    started: boolean
  } | null = null

  function isBlockedTarget(target: EventTarget | null | undefined, allowButton: boolean): boolean {
    if (allowButton || !target || typeof (target as Element).closest !== 'function') return false
    return Boolean((target as Element).closest(INTERACTIVE_SELECTOR))
  }

  function onPointerDown(ev: PointerLike, target: DragOutTarget): boolean {
    if (ev.button !== undefined && ev.button !== 0) return false
    if (ev.pointerType && ev.pointerType !== 'mouse') return false
    if (isBlockedTarget(ev.target, Boolean(target.allowButton))) return false
    const itemIds = resolveDragItemIds(target.itemId, target.selectedIds)
    if (!itemIds.length) return false
    active = {
      itemIds,
      startX: ev.clientX,
      startY: ev.clientY,
      pointerId: ev.pointerId,
      width: target.width,
      height: target.height,
      started: false,
    }
    return true
  }

  function onPointerMove(ev: PointerLike): boolean {
    if (!active || active.started) return false
    if (active.pointerId !== undefined && ev.pointerId !== undefined && ev.pointerId !== active.pointerId) return false
    if (ev.buttons !== undefined && (ev.buttons & 1) === 0) {
      active = null
      return false
    }
    const dx = ev.clientX - active.startX
    const dy = ev.clientY - active.startY
    if (dx * dx + dy * dy < threshold * threshold) return false
    active.started = true
    const payload: DragOutPayload = { itemIds: active.itemIds, width: active.width, height: active.height }
    void Promise.resolve(opts.startDrag(payload)).catch(() => {})
    return true
  }

  function reset() {
    active = null
  }

  return {
    onPointerDown,
    onPointerMove,
    onPointerUp: reset,
    cancel: reset,
    isActive: () => Boolean(active),
  }
}

export function suppressNativeDrag(ev: Event) {
  ev.preventDefault()
}

export function useItemDragOut() {
  const ctrl = createItemDragController({
    startDrag: (payload) => assetryClient.startItemDrag(payload),
  })
  let listening = false

  const handleMove = (ev: PointerEvent) => {
    if (ctrl.onPointerMove(ev)) detach()
  }
  const handleEnd = () => {
    ctrl.onPointerUp()
    detach()
  }
  function attach() {
    if (listening || typeof window === 'undefined') return
    listening = true
    window.addEventListener('pointermove', handleMove, { passive: true })
    window.addEventListener('pointerup', handleEnd, { passive: true })
    window.addEventListener('pointercancel', handleEnd, { passive: true })
    window.addEventListener('blur', handleEnd, { passive: true })
  }
  function detach() {
    if (!listening || typeof window === 'undefined') return
    listening = false
    window.removeEventListener('pointermove', handleMove)
    window.removeEventListener('pointerup', handleEnd)
    window.removeEventListener('pointercancel', handleEnd)
    window.removeEventListener('blur', handleEnd)
  }

  function onDragPointerDown(ev: PointerEvent, target: DragOutTarget) {
    if (ctrl.onPointerDown(ev, target)) attach()
  }

  onBeforeUnmount(() => {
    ctrl.cancel()
    detach()
  })

  return { onDragPointerDown, suppressNativeDrag }
}
