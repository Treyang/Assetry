import { computed, onBeforeUnmount, ref, watch, type Ref } from 'vue'

export const HELD_IMAGE_TIMEOUT_MS = 250
export interface DecodableImage { decoding: string; src: string; onload: ((...args: unknown[]) => void) | null; onerror: ((...args: unknown[]) => void) | null; decode(): Promise<void> }
export interface HeldImageState { heldSrc: string; activeSrc: string; incomingSrc: string; incomingReady: boolean; failed: boolean }
export interface HeldImageControllerOptions {
  initialSrc: string; timeoutMs?: number; getFallback?: () => string; createImage?: () => DecodableImage
  setTimer?: (fn: () => void, ms: number) => number; clearTimer?: (id: number) => void; onStateChange?: (state: HeldImageState) => void
}

export function createHeldImageController(options: HeldImageControllerOptions) {
  const timeoutMs = options.timeoutMs ?? HELD_IMAGE_TIMEOUT_MS
  const createImage = options.createImage ?? (() => new Image() as unknown as DecodableImage)
  const setTimer = options.setTimer ?? ((fn, ms) => globalThis.setTimeout(fn, ms) as unknown as number)
  const clearTimer = options.clearTimer ?? ((id) => globalThis.clearTimeout(id))
  const state: HeldImageState = { heldSrc: options.initialSrc, activeSrc: options.initialSrc, incomingSrc: '', incomingReady: false, failed: false }
  let seq = 0, timer = 0, activeImg: DecodableImage | null = null, triedFallback = false, disposed = false

  const emit = () => { if (!disposed) options.onStateChange?.({ ...state }) }
  const clearPendingTimer = () => { if (timer) { clearTimer(timer); timer = 0 } }
  const abortActiveImage = () => { if (!activeImg) return; const img = activeImg; activeImg = null; img.onload = img.onerror = null; img.src = '' }
  const resetFailed = (failed: boolean) => { Object.assign(state, { heldSrc: '', activeSrc: '', incomingSrc: '', incomingReady: false, failed }); emit() }

  async function prepare(url: string, isFallback = false): Promise<void> {
    if (disposed) return
    const mySeq = ++seq
    clearPendingTimer(); abortActiveImage()
    state.incomingSrc = url; state.incomingReady = false
    if (!isFallback) { state.failed = false; triedFallback = false }
    if (!url) return resetFailed(false)
    if (!isFallback && !state.heldSrc) { Object.assign(state, { heldSrc: url, activeSrc: url, incomingSrc: '', incomingReady: true, failed: false }); return emit() }
    emit()
    const img = createImage(); activeImg = img; img.decoding = 'async'; img.src = url
    const done = () => {
      if (disposed || mySeq !== seq) return
      clearPendingTimer(); if (activeImg === img) { img.onload = img.onerror = null; activeImg = null }
      Object.assign(state, { heldSrc: url, activeSrc: url, incomingReady: true, incomingSrc: '', ...(isFallback ? {} : { failed: false }) })
      emit()
    }
    timer = setTimer(done, timeoutMs)
    try { await img.decode(); done() }
    catch {
      if (disposed || mySeq !== seq) return
      clearPendingTimer(); if (activeImg === img) { img.onload = img.onerror = null; activeImg = null }
      const fb = options.getFallback?.() ?? ''
      if (!isFallback && fb && fb !== url) { triedFallback = true; state.heldSrc = ''; void prepare(fb, true); return }
      resetFailed(true)
    }
  }
  function updateSource(next: string): void {
    if (disposed || (next === state.activeSrc && !state.incomingSrc && !state.failed) || (next === state.incomingSrc && next !== '')) return
    void prepare(next)
  }
  function extractFailedUrl(srcOrEv?: string | Event): string {
    if (typeof srcOrEv === 'string') return srcOrEv
    if (!srcOrEv || typeof srcOrEv !== 'object') return ''
    const el = (srcOrEv.currentTarget ?? srcOrEv.target) as { getAttribute?: (name: string) => string | null; src?: string } | null
    return el ? (el.getAttribute?.('src') ?? el.src ?? '') : ''
  }
  function handleError(srcOrEv?: string | Event): void {
    if (disposed) return
    const curShown = state.incomingSrc && !state.incomingReady ? state.heldSrc : state.activeSrc
    const failedUrl = extractFailedUrl(srcOrEv)
    if (failedUrl && failedUrl !== curShown) return
    if (state.incomingSrc && !state.incomingReady) { if (failedUrl === state.heldSrc) { state.heldSrc = ''; emit() } return }
    const cur = state.activeSrc || state.incomingSrc, fb = options.getFallback?.() ?? ''
    if (cur && fb && fb !== cur && !triedFallback) { triedFallback = true; state.heldSrc = ''; void prepare(fb, true); return }
    seq++; clearPendingTimer(); abortActiveImage(); resetFailed(true)
  }
  const dispose = () => { disposed = true; seq++; clearPendingTimer(); abortActiveImage() }
  return { state, updateSource, handleError, dispose }
}

export function useHeldImage(source: Ref<string>, options?: { timeoutMs?: number; fallback?: Ref<string> }) {
  const heldSrc = ref(source.value), activeSrc = ref(source.value), incomingSrc = ref(''), incomingReady = ref(false), failed = ref(false)
  const displayedSrc = computed(() => failed.value ? '' : incomingSrc.value && !incomingReady.value ? heldSrc.value : activeSrc.value)
  const ctrl = createHeldImageController({
    initialSrc: source.value, timeoutMs: options?.timeoutMs, getFallback: () => options?.fallback?.value ?? '',
    onStateChange: (n) => { heldSrc.value = n.heldSrc; activeSrc.value = n.activeSrc; incomingSrc.value = n.incomingSrc; incomingReady.value = n.incomingReady; failed.value = n.failed },
  })
  watch(source, (next, prev) => { if (next !== prev) ctrl.updateSource(next) })
  onBeforeUnmount(() => ctrl.dispose())
  return { displayedSrc, incomingSrc, incomingReady, failed, handleError: ctrl.handleError }
}
