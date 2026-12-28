import { computed, onBeforeUnmount, ref, watch, type Ref } from 'vue'

export const HELD_IMAGE_TIMEOUT_MS = 250
export interface DecodableImage { decoding: string; src: string; onload: ((...args: unknown[]) => void) | null; onerror: ((...args: unknown[]) => void) | null; decode(): Promise<void> }
export interface HeldImageState { heldSrc: string; activeSrc: string; incomingSrc: string; incomingReady: boolean; failed: boolean }
export interface HeldImageControllerOptions {
  initialSrc: string; timeoutMs?: number; getFallback?: () => string; createImage?: () => DecodableImage
  setTimer?: (fn: () => void, ms: number) => number; clearTimer?: (id: number) => void; onStateChange?: (state: HeldImageState) => void
}

export function releaseImageElement(el: Pick<HTMLImageElement, 'onload' | 'onerror' | 'src' | 'removeAttribute'> | null | undefined): void {
  if (!el) return
  el.onload = null; el.onerror = null; el.removeAttribute('src'); el.src = ''
}
function extractEventSrc(srcOrEv?: string | Event): string {
  if (typeof srcOrEv === 'string') return srcOrEv
  if (!srcOrEv || typeof srcOrEv !== 'object') return ''
  const el = (srcOrEv.currentTarget ?? srcOrEv.target) as { getAttribute?: (name: string) => string | null; src?: string } | null
  return el ? (el.getAttribute?.('src') ?? el.src ?? '') : ''
}

export function createHeldImageController(options: HeldImageControllerOptions) {
  const timeoutMs = options.timeoutMs ?? HELD_IMAGE_TIMEOUT_MS
  const setTimer = options.setTimer ?? ((fn, ms) => globalThis.setTimeout(fn, ms) as unknown as number)
  const clearTimer = options.clearTimer ?? ((id) => globalThis.clearTimeout(id))
  const state: HeldImageState = { heldSrc: options.initialSrc, activeSrc: options.initialSrc, incomingSrc: '', incomingReady: Boolean(options.initialSrc), failed: false }
  let seq = 0, timer = 0, triedFallback = false, disposed = false
  const emit = () => { if (!disposed) options.onStateChange?.({ ...state }) }
  const clearPendingTimer = () => { if (timer) { clearTimer(timer); timer = 0 } }
  const resetState = (failed: boolean) => { Object.assign(state, { heldSrc: '', activeSrc: '', incomingSrc: '', incomingReady: false, failed }); emit() }
  function settleIncoming(expectedSeq: number): void {
    if (disposed || expectedSeq !== seq) return
    clearPendingTimer(); if (!state.activeSrc) return
    Object.assign(state, { heldSrc: state.activeSrc, incomingSrc: '', incomingReady: true, failed: false }); emit()
  }
  function transitionTo(url: string, isFallback = false): void {
    if (disposed) return
    const mySeq = ++seq; clearPendingTimer()
    if (!isFallback) { state.failed = false; triedFallback = false }
    if (!url) return resetState(false)
    const prevActive = state.activeSrc
    if (!isFallback && prevActive && prevActive !== url) {
      Object.assign(state, { heldSrc: prevActive, activeSrc: url, incomingSrc: url, incomingReady: false, failed: false })
      timer = setTimer(() => settleIncoming(mySeq), timeoutMs); emit(); return
    }
    Object.assign(state, { heldSrc: isFallback ? '' : url, activeSrc: url, incomingSrc: isFallback ? url : '', incomingReady: !isFallback, failed: false })
    if (isFallback) timer = setTimer(() => settleIncoming(mySeq), timeoutMs)
    emit()
  }
  const updateSource = (next: string) => { if (!disposed && (next !== state.activeSrc || state.failed)) transitionTo(next, false) }
  const handleLoad = (srcOrEv?: string | Event) => { if (disposed) return; const u = extractEventSrc(srcOrEv); if (!u || u === state.activeSrc) settleIncoming(seq) }
  function handleError(srcOrEv?: string | Event): void {
    if (disposed) return; const u = extractEventSrc(srcOrEv); if (u && u !== state.activeSrc) return
    const fb = options.getFallback?.() ?? ''
    if (state.activeSrc && fb && fb !== state.activeSrc && !triedFallback) { triedFallback = true; transitionTo(fb, true); return }
    seq++; clearPendingTimer(); resetState(true)
  }
  const dispose = () => { disposed = true; seq++; clearPendingTimer(); Object.assign(state, { heldSrc: '', activeSrc: '', incomingSrc: '', incomingReady: false }) }
  return { state, updateSource, handleLoad, handleError, dispose }
}

export function useHeldImage(source: Ref<string>, options?: { timeoutMs?: number; fallback?: Ref<string> }) {
  const heldSrc = ref(source.value), activeSrc = ref(source.value), incomingSrc = ref(''), incomingReady = ref(Boolean(source.value)), failed = ref(false), imgRef = ref<HTMLImageElement | null>(null)
  const displayedSrc = computed(() => failed.value ? '' : activeSrc.value)
  const ctrl = createHeldImageController({
    initialSrc: source.value, timeoutMs: options?.timeoutMs, getFallback: () => options?.fallback?.value ?? '',
    onStateChange: (n) => { heldSrc.value = n.heldSrc; activeSrc.value = n.activeSrc; incomingSrc.value = n.incomingSrc; incomingReady.value = n.incomingReady; failed.value = n.failed },
  })
  watch(source, (next, prev) => { if (next !== prev) ctrl.updateSource(next) })
  onBeforeUnmount(() => { ctrl.dispose(); releaseImageElement(imgRef.value); imgRef.value = null })
  return { displayedSrc, heldSrc, incomingSrc, incomingReady, failed, handleLoad: ctrl.handleLoad, handleError: ctrl.handleError, imgRef }
}
