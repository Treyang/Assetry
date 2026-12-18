// 022 从 App.vue 抽离的布局壳体与堆叠 Toast Composable：
// 承载三栏收展/拖拽宽度钳位、过渡期重排冻结、四视图密度偏好与堆叠式通知。

import { ref } from 'vue'
import type { GridViewMode, PreferencesDTO } from '../types/ipc.ts'

export interface ToastEntry {
  id: number
  message: string
  showUndo?: boolean
}

export interface LayoutStateOptions {
  initialPrefs?: Partial<Pick<PreferencesDTO, 'gridView' | 'gridDensity' | 'showCardTitles'>>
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

  const sidebarOpen = ref(true)
  const sidebarWidth = ref(220)
  const inspectorWidth = ref(300)
  const layoutFrozen = ref(false)
  const stageDirection = ref<'forward' | 'back'>('forward')

  const gridView = ref<GridViewMode>(options.initialPrefs?.gridView ?? 'masonry')
  const gridDensity = ref(options.initialPrefs?.gridDensity ?? 0.5)
  const showCardTitles = ref(options.initialPrefs?.showCardTitles ?? true)

  const toastStack = ref<ToastEntry[]>([])
  let toastSeq = 0
  const toastTimers = new Map<number, ReturnType<typeof setTimeout>>()
  let freezeTimer: ReturnType<typeof setTimeout> | undefined

  function freezeLayoutForTransition() {
    layoutFrozen.value = true
    clearTimer(freezeTimer)
    // transitionend 正常结束于 onPaneTransitionEnd；此处兜底防 reduced-motion 下事件缺失。
    freezeTimer = setTimer(() => { layoutFrozen.value = false }, 320)
  }

  function onPaneTransitionEnd(event: TransitionEvent) {
    if (event.propertyName === '--window-left-width' || event.propertyName === '--window-right-width') {
      clearTimer(freezeTimer)
      layoutFrozen.value = false
    }
  }

  function toggleSidebar() {
    sidebarOpen.value = !sidebarOpen.value
  }

  /** 三栏拖拽分割线：pointer capture 拖动；侧栏 180–360px，检查器 180–560px；拖动期间冻结瀑布流重排。 */
  function startEdgeDrag(edge: 'left' | 'right', event: PointerEvent) {
    event.preventDefault()
    const handle = event.currentTarget as HTMLElement
    handle.setPointerCapture(event.pointerId)
    const startX = event.clientX
    const startWidth = edge === 'left' ? sidebarWidth.value : inspectorWidth.value
    layoutFrozen.value = true
    const onMove = (move: PointerEvent) => {
      const delta = move.clientX - startX
      const next = edge === 'left' ? startWidth + delta : startWidth - delta
      const clamped = clampPaneWidth(edge, next)
      if (edge === 'left') sidebarWidth.value = clamped
      else inspectorWidth.value = clamped
    }
    const onUp = () => {
      handle.removeEventListener('pointermove', onMove)
      handle.removeEventListener('pointerup', onUp)
      handle.removeEventListener('pointercancel', onUp)
      clearTimer(freezeTimer)
      freezeTimer = setTimer(() => { layoutFrozen.value = false }, 60)
    }
    handle.addEventListener('pointermove', onMove)
    handle.addEventListener('pointerup', onUp)
    handle.addEventListener('pointercancel', onUp)
  }

  function dismissToast(id: number) {
    clearTimer(toastTimers.get(id))
    toastTimers.delete(id)
    toastStack.value = toastStack.value.filter((entry) => entry.id !== id)
  }

  function showToast(message: string, opts?: { showUndo?: boolean; durationMs?: number }) {
    const id = ++toastSeq
    toastStack.value = [...toastStack.value.slice(-3), { id, message, showUndo: opts?.showUndo }]
    toastTimers.set(id, setTimer(() => dismissToast(id), opts?.durationMs ?? 3600))
    return id
  }

  function syncLayoutFromPreferences(next: Partial<PreferencesDTO>) {
    if (next.gridView) gridView.value = next.gridView
    if (typeof next.gridDensity === 'number') gridDensity.value = next.gridDensity
    if (typeof next.showCardTitles === 'boolean') showCardTitles.value = next.showCardTitles
  }

  function disposeLayoutTimers() {
    clearTimer(freezeTimer)
    for (const timer of toastTimers.values()) clearTimer(timer)
    toastTimers.clear()
  }

  return {
    sidebarOpen,
    sidebarWidth,
    inspectorWidth,
    layoutFrozen,
    stageDirection,
    gridView,
    gridDensity,
    showCardTitles,
    toastStack,
    freezeLayoutForTransition,
    onPaneTransitionEnd,
    toggleSidebar,
    startEdgeDrag,
    dismissToast,
    showToast,
    syncLayoutFromPreferences,
    disposeLayoutTimers,
  }
}
