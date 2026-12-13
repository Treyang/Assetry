// 双层暂留防闪切图（018 M1a 基础 / 021 清理死锁高清队列与首帧双解）：
// 首帧由 DOM <img> 直接加载，不再启动重复 new Image()；仅在 source 变化时走双层暂留，
// 新图 decode() 完成或 250ms 超时再切换，并在任务覆盖或组件卸载时中止在途 Image。

import { computed, onBeforeUnmount, ref, watch, type Ref } from 'vue'

export const HELD_IMAGE_TIMEOUT_MS = 250

export interface DecodableImage {
  decoding: string
  src: string
  onload: ((...args: unknown[]) => void) | null
  onerror: ((...args: unknown[]) => void) | null
  decode(): Promise<void>
}

export interface HeldImageState {
  heldSrc: string
  activeSrc: string
  incomingSrc: string
  incomingReady: boolean
  failed: boolean
}

export interface HeldImageControllerOptions {
  initialSrc: string
  timeoutMs?: number
  getFallback?: () => string
  createImage?: () => DecodableImage
  setTimer?: (fn: () => void, ms: number) => number
  clearTimer?: (id: number) => void
  onStateChange?: (state: HeldImageState) => void
}

/**
 * 可独立单测的双层暂留状态机：
 * 1) 初始 URL 直接作为 activeSrc/heldSrc，不额外发起 new Image() 双解；
 * 2) 仅当存在旧图且 source 变更时发起异步 decode() 过渡，防切图闪烁；
 * 3) 新任务覆盖旧任务或 dispose() 卸载时立即中止在途 Image（清事件并置空 src）。
 */
export function createHeldImageController(options: HeldImageControllerOptions) {
  const timeoutMs = options.timeoutMs ?? HELD_IMAGE_TIMEOUT_MS
  const createImage = options.createImage ?? (() => new Image() as unknown as DecodableImage)
  const setTimer = options.setTimer ?? ((fn, ms) => globalThis.setTimeout(fn, ms) as unknown as number)
  const clearTimer = options.clearTimer ?? ((id) => globalThis.clearTimeout(id))

  const state: HeldImageState = {
    heldSrc: options.initialSrc,
    activeSrc: options.initialSrc,
    incomingSrc: '',
    incomingReady: false,
    failed: false,
  }

  let seq = 0
  let timer = 0
  let activeImg: DecodableImage | null = null
  let triedFallback = false
  let disposed = false

  function emit() {
    if (!disposed) options.onStateChange?.({ ...state })
  }

  function clearPendingTimer() {
    if (timer) {
      clearTimer(timer)
      timer = 0
    }
  }

  function abortActiveImage() {
    if (!activeImg) return
    const img = activeImg
    activeImg = null
    img.onload = null
    img.onerror = null
    img.src = ''
  }

  async function prepare(url: string, isFallback = false): Promise<void> {
    if (disposed) return
    const mySeq = ++seq
    clearPendingTimer()
    abortActiveImage()
    state.incomingSrc = url
    state.incomingReady = false
    if (!isFallback) {
      state.failed = false
      triedFallback = false
    }
    if (!url) {
      state.heldSrc = ''
      state.activeSrc = ''
      state.incomingSrc = ''
      state.incomingReady = false
      state.failed = false
      emit()
      return
    }
    // 无旧图可暂留且非 fallback 时直接交给 DOM <img>，避免首帧或空切有图双解。
    if (!isFallback && !state.heldSrc) {
      state.heldSrc = url
      state.activeSrc = url
      state.incomingSrc = ''
      state.incomingReady = true
      state.failed = false
      emit()
      return
    }
    emit()
    const img = createImage()
    activeImg = img
    img.decoding = 'async'
    img.src = url
    const done = () => {
      if (disposed || mySeq !== seq) return
      clearPendingTimer()
      if (activeImg === img) {
        img.onload = null
        img.onerror = null
        activeImg = null
      }
      state.heldSrc = url
      state.activeSrc = url
      state.incomingReady = true
      state.incomingSrc = ''
      if (!isFallback) state.failed = false
      emit()
    }
    timer = setTimer(done, timeoutMs)
    try {
      await img.decode()
      done()
    } catch {
      if (disposed || mySeq !== seq) return
      clearPendingTimer()
      if (activeImg === img) {
        img.onload = null
        img.onerror = null
        activeImg = null
      }
      const fb = options.getFallback?.() ?? ''
      if (!isFallback && fb && fb !== url) {
        triedFallback = true
        state.heldSrc = ''
        void prepare(fb, true)
        return
      }
      state.heldSrc = ''
      state.activeSrc = ''
      state.incomingSrc = ''
      state.incomingReady = false
      state.failed = true
      emit()
    }
  }

  function updateSource(next: string): void {
    if (disposed) return
    if (next === state.activeSrc && !state.incomingSrc && !state.failed) return
    if (next === state.incomingSrc && next !== '') return
    void prepare(next)
  }

  function extractFailedUrl(sourceOrEvent?: string | Event): string {
    if (typeof sourceOrEvent === 'string') return sourceOrEvent
    if (!sourceOrEvent || typeof sourceOrEvent !== 'object') return ''
    const el = (sourceOrEvent.currentTarget ?? sourceOrEvent.target) as {
      getAttribute?: (name: string) => string | null
      src?: string
    } | null
    if (!el) return ''
    return el.getAttribute?.('src') ?? el.src ?? ''
  }

  function handleError(sourceOrEvent?: string | Event): void {
    if (disposed) return
    const currentDisplayed = state.incomingSrc && !state.incomingReady ? state.heldSrc : state.activeSrc
    const failedUrl = extractFailedUrl(sourceOrEvent)
    if (failedUrl && failedUrl !== currentDisplayed) return
    // 新图仍在 decode 过渡中时忽略旧暂留图报错，避免回退覆盖在途新版本。
    if (state.incomingSrc && !state.incomingReady) {
      if (failedUrl === state.heldSrc) {
        state.heldSrc = ''
        emit()
      }
      return
    }
    const current = state.activeSrc || state.incomingSrc
    const fb = options.getFallback?.() ?? ''
    if (current && fb && fb !== current && !triedFallback) {
      triedFallback = true
      state.heldSrc = ''
      void prepare(fb, true)
      return
    }
    seq++
    clearPendingTimer()
    abortActiveImage()
    state.heldSrc = ''
    state.activeSrc = ''
    state.incomingSrc = ''
    state.incomingReady = false
    state.failed = true
    emit()
  }

  function dispose(): void {
    disposed = true
    seq++
    clearPendingTimer()
    abortActiveImage()
  }

  return {
    state,
    updateSource,
    handleError,
    dispose,
  }
}

/**
 * 双层暂留：displayedSrc 始终指向「上一张已完成或超时的图」；
 * 仅在 source 变化时经 decode() 平滑切换，加载失败回退 options.fallback（图片类原图），
 * 再失败则 failed=true 且 displayedSrc 清空，消费端据此切占位，绝不露破图。
 */
export function useHeldImage(source: Ref<string>, options?: { timeoutMs?: number; fallback?: Ref<string> }) {
  const heldSrc = ref(source.value)
  const activeSrc = ref(source.value)
  const incomingSrc = ref('')
  const incomingReady = ref(false)
  const failed = ref(false)
  const displayedSrc = computed(() => {
    if (failed.value) return ''
    return incomingSrc.value && !incomingReady.value ? heldSrc.value : activeSrc.value
  })

  const controller = createHeldImageController({
    initialSrc: source.value,
    timeoutMs: options?.timeoutMs,
    getFallback: () => options?.fallback?.value ?? '',
    onStateChange: (next) => {
      heldSrc.value = next.heldSrc
      activeSrc.value = next.activeSrc
      incomingSrc.value = next.incomingSrc
      incomingReady.value = next.incomingReady
      failed.value = next.failed
    },
  })

  watch(source, (next, prev) => {
    if (next !== prev) controller.updateSource(next)
  })
  onBeforeUnmount(() => { controller.dispose() })
  return { displayedSrc, incomingSrc, incomingReady, failed, handleError: controller.handleError }
}
