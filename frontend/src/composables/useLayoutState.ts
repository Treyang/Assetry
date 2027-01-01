import { ref } from 'vue'
import type { GridViewMode, PreferencesDTO } from '../types/ipc.ts'

// action 是细条内的可选快捷动作：目前只有「查看去重」（open-dedup），由 App 渲染对应按钮。
export type ToastAction = 'open-dedup'
export interface ToastEntry { id: number; message: string; showUndo?: boolean; action?: ToastAction }
export interface LayoutStateOptions {
  initialPrefs?: Partial<Pick<PreferencesDTO, 'gridView' | 'gridDensity' | 'gridSize' | 'showCardTitles'>>
  setTimeoutFn?: (fn: () => void, ms: number) => ReturnType<typeof setTimeout>
  clearTimeoutFn?: (id: ReturnType<typeof setTimeout> | undefined) => void
}

export function clampPaneWidth(edge: 'left' | 'right', next: number): number {
  const maxWidth = edge === 'left' ? 360 : 560
  return Math.min(maxWidth, Math.max(180, next))
}

export function useLayoutState(options: LayoutStateOptions = {}) {
  const setTimer = options.setTimeoutFn ?? ((fn, ms) => globalThis.setTimeout(fn, ms))
  const clearTimer = options.clearTimeoutFn ?? ((id) => { if (id !== undefined) globalThis.clearTimeout(id) })
  const sidebarOpen = ref(false), sidebarWidth = ref(260), inspectorWidth = ref(300), layoutFrozen = ref(false), edgeDragging = ref(false)
  const stageDirection = ref<'forward' | 'back'>('forward')
  const gridView = ref<GridViewMode>(options.initialPrefs?.gridView ?? 'justified')
  const gridDensity = ref(options.initialPrefs?.gridDensity ?? 0.5)
  const gridSize = ref(options.initialPrefs?.gridSize ?? 0.5)
  const showCardTitles = ref(options.initialPrefs?.showCardTitles ?? false)
  const toastStack = ref<ToastEntry[]>([])
  let toastSeq = 0, freezeTimer: ReturnType<typeof setTimeout> | undefined
  const toastTimers = new Map<number, ReturnType<typeof setTimeout>>()

  const freezeLayoutForTransition = () => { layoutFrozen.value = true; clearTimer(freezeTimer); freezeTimer = setTimer(() => { layoutFrozen.value = false }, 320) }
  const onPaneTransitionEnd = (e: TransitionEvent) => { if (edgeDragging.value) return; if (e.propertyName === '--window-left-width' || e.propertyName === '--window-right-width') { clearTimer(freezeTimer); layoutFrozen.value = false } }
  const toggleSidebar = () => { sidebarOpen.value = !sidebarOpen.value }

  function startEdgeDrag(edge: 'left' | 'right', event: PointerEvent) {
    if (event.button != null && event.button !== 0) return
    event.preventDefault()
    const handle = event.currentTarget as HTMLElement
    handle.setPointerCapture(event.pointerId)
    const startX = event.clientX, startW = edge === 'left' ? sidebarWidth.value : inspectorWidth.value
    clearTimer(freezeTimer); layoutFrozen.value = false; edgeDragging.value = true
    let ended = false
    const onMove = (m: PointerEvent) => {
      if (ended) return
      const clamped = clampPaneWidth(edge, edge === 'left' ? startW + (m.clientX - startX) : startW - (m.clientX - startX))
      if (edge === 'left') sidebarWidth.value = clamped; else inspectorWidth.value = clamped
    }
    const onUp = () => {
      if (ended) return
      ended = true
      for (const ev of ['pointermove', 'pointerup', 'pointercancel'] as const) handle.removeEventListener(ev, ev === 'pointermove' ? onMove : onUp)
      handle.removeEventListener('lostpointercapture', onUp)
      if (handle.hasPointerCapture?.(event.pointerId)) handle.releasePointerCapture(event.pointerId)
      edgeDragging.value = false
    }
    handle.addEventListener('pointermove', onMove)
    for (const ev of ['pointerup', 'pointercancel', 'lostpointercapture'] as const) handle.addEventListener(ev, onUp)
  }
  const dismissToast = (id: number) => { clearTimer(toastTimers.get(id)); toastTimers.delete(id); toastStack.value = toastStack.value.filter((e) => e.id !== id) }
  const showToast = (message: string, opts?: { showUndo?: boolean; durationMs?: number; action?: ToastAction }) => {
    const id = ++toastSeq
    toastStack.value = [...toastStack.value.slice(-3), { id, message, showUndo: opts?.showUndo, action: opts?.action }]
    toastTimers.set(id, setTimer(() => dismissToast(id), opts?.durationMs ?? 3600))
    return id
  }
  const syncLayoutFromPreferences = (next: Partial<PreferencesDTO>) => {
    if (next.gridView) gridView.value = next.gridView
    if (typeof next.gridDensity === 'number') gridDensity.value = next.gridDensity
    if (typeof next.gridSize === 'number') gridSize.value = next.gridSize
    if (typeof next.showCardTitles === 'boolean') showCardTitles.value = next.showCardTitles
  }
  const disposeLayoutTimers = () => { clearTimer(freezeTimer); for (const t of toastTimers.values()) clearTimer(t); toastTimers.clear() }

  return { sidebarOpen, sidebarWidth, inspectorWidth, layoutFrozen, edgeDragging, stageDirection, gridView, gridDensity, gridSize, showCardTitles, toastStack, freezeLayoutForTransition, onPaneTransitionEnd, toggleSidebar, startEdgeDrag, dismissToast, showToast, syncLayoutFromPreferences, disposeLayoutTimers }
}
