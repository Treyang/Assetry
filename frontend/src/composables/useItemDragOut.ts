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

export const INTERNAL_DROP_MOUNT_EVENT = 'assetry:drop-items-to-mount'
export interface InternalDropMountDetail { itemIds: string[]; targetMountUid: string }

function findDropMountEl(x: number, y: number): HTMLElement | null {
  if (typeof document === 'undefined' || typeof document.elementsFromPoint !== 'function') return null
  for (const el of document.elementsFromPoint(x, y)) {
    const hit = el instanceof HTMLElement ? el.closest<HTMLElement>('[data-drop-mount-uid]') : null
    if (hit && hit.dataset.dropMountUid) return hit
  }
  return null
}

function isNearWindowEdge(x: number, y: number): boolean {
  if (typeof window === 'undefined') return false
  return x <= 4 || y <= 4 || x >= window.innerWidth - 4 || y >= window.innerHeight - 4
}

export function useItemDragOut(options?: { allowInternalDrop?: boolean; displayed?: () => boolean; onError?: (message: string) => void }) {
  const allowInternalDrop = Boolean(options?.allowInternalDrop)
  const ctrl = createItemDragController({
    startDrag: (payload) => assetryClient.startItemDrag(options?.displayed?.() ? { ...payload, displayed: true } : payload)
      .catch(e => options?.onError?.(e instanceof Error ? e.message : '拖出失败')),
  })
  let listening = false
  let internalActive: { itemIds: string[]; width?: number; height?: number; startX: number; startY: number; pointerId?: number; engaged: boolean } | null = null
  let hoveredMountEl: HTMLElement | null = null
  let ghostEl: HTMLElement | null = null

  const clearHoverMount = () => {
    if (hoveredMountEl) { hoveredMountEl.classList.remove('is-drop-target'); hoveredMountEl = null }
  }
  const removeGhost = () => {
    if (ghostEl) { ghostEl.remove(); ghostEl = null }
  }
  const updateGhost = (x: number, y: number, count: number, targetName?: string) => {
    if (typeof document === 'undefined') return
    if (!ghostEl) {
      ghostEl = document.createElement('div')
      ghostEl.className = 'assetry-drag-ghost'
      ghostEl.setAttribute('aria-hidden', 'true')
      ghostEl.style.cssText = 'position:fixed;left:0;top:0;z-index:9999;pointer-events:none;padding:4px 10px;border-radius:10px;background:var(--ds-background-elevated);color:var(--ds-foreground-primary);border:0.5px solid var(--ds-border-strong);box-shadow:0 6px 18px oklch(0% 0 0 / 0.14);font-size:12px;font-weight:500;line-height:1.4;white-space:nowrap;transform:translate(-9999px,-9999px);'
      document.body.appendChild(ghostEl)
    }
    ghostEl.textContent = targetName ? `移动到「${targetName}」· ${count} 项` : `移动 ${count} 项`
    ghostEl.style.transform = `translate(${Math.round(x + 14)}px, ${Math.round(y + 12)}px)`
  }
  const cleanupInternal = () => {
    clearHoverMount()
    removeGhost()
    internalActive = null
  }

  const handleMove = (ev: PointerEvent) => {
    if (allowInternalDrop && internalActive) {
      if (internalActive.pointerId !== undefined && ev.pointerId !== internalActive.pointerId) return
      if ((ev.buttons & 1) === 0) { cleanupInternal(); detach(); return }
      const dx = ev.clientX - internalActive.startX, dy = ev.clientY - internalActive.startY
      if (!internalActive.engaged && dx * dx + dy * dy < DEFAULT_THRESHOLD_PX * DEFAULT_THRESHOLD_PX) return
      internalActive.engaged = true
      if (isNearWindowEdge(ev.clientX, ev.clientY)) {
        const payload: DragOutPayload = { itemIds: internalActive.itemIds, width: internalActive.width, height: internalActive.height }
        cleanupInternal()
        detach()
        void Promise.resolve(assetryClient.startItemDrag(payload)).catch(() => {})
        return
      }
      const nextTarget = findDropMountEl(ev.clientX, ev.clientY)
      if (nextTarget !== hoveredMountEl) {
        clearHoverMount()
        hoveredMountEl = nextTarget
        if (hoveredMountEl) hoveredMountEl.classList.add('is-drop-target')
      }
      const targetName = hoveredMountEl?.dataset.dropMountName
      updateGhost(ev.clientX, ev.clientY, internalActive.itemIds.length, targetName)
      return
    }
    if (ctrl.onPointerMove(ev)) detach()
  }
  const handleEnd = (ev: Event) => {
    if (allowInternalDrop && internalActive) {
      if (internalActive.engaged && ev instanceof PointerEvent) {
        const target = findDropMountEl(ev.clientX, ev.clientY)
        const targetMountUid = target?.dataset.dropMountUid || ''
        if (targetMountUid && typeof window !== 'undefined') {
          window.dispatchEvent(new CustomEvent<InternalDropMountDetail>(INTERNAL_DROP_MOUNT_EVENT, {
            detail: { itemIds: internalActive.itemIds, targetMountUid },
          }))
        }
      }
      cleanupInternal()
      detach()
      return
    }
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
    if (allowInternalDrop) {
      if (ev.button !== 0 || (ev.pointerType && ev.pointerType !== 'mouse')) return
      if (!target.allowButton && ev.target instanceof Element && ev.target.closest(INTERACTIVE_SELECTOR)) return
      const itemIds = resolveDragItemIds(target.itemId, target.selectedIds)
      if (!itemIds.length) return
      cleanupInternal()
      internalActive = { itemIds, width: target.width, height: target.height, startX: ev.clientX, startY: ev.clientY, pointerId: ev.pointerId, engaged: false }
      attach()
      return
    }
    if (ctrl.onPointerDown(ev, target)) attach()
  }

  onBeforeUnmount(() => {
    cleanupInternal()
    ctrl.cancel()
    detach()
  })

  return { onDragPointerDown, suppressNativeDrag }
}
