// 双层暂留防闪切图 + 高清异步解码队列（018 M1a 前端基础）：
// 旧图垫底，直到新图 decode() 完成或 250ms 超时再切换，杜绝闪烁与白屏。

import { computed, onBeforeUnmount, ref, watch, type Ref } from 'vue'

export const HELD_IMAGE_TIMEOUT_MS = 250
export const HD_DECODE_CONCURRENCY = 3
export const HD_DECODE_QUEUE_LIMIT = 24

// ---- 并发受限、队列有界（超限丢最旧）的纯队列逻辑，可 node --test 直测 ----
export interface DecodeQueueState {
  running: string[]
  pending: string[]
  /** 因并发上限或队列溢出被丢弃的任务 key（幂等去重用）。 */
  dropped: string[]
}

export function createDecodeQueue(): DecodeQueueState {
  return { running: [], pending: [], dropped: [] }
}

/** 入队：重复 key 忽略；running 有空位直接执行，否则进 pending；pending 超限丢最旧等待任务。 */
export function enqueueDecode(state: DecodeQueueState, key: string, concurrency = HD_DECODE_CONCURRENCY, queueLimit = HD_DECODE_QUEUE_LIMIT): DecodeQueueState {
  if (!key || state.running.includes(key) || state.pending.includes(key)) return state
  if (state.running.length < concurrency) return { ...state, running: [...state.running, key] }
  if (state.pending.length >= queueLimit) {
    // 队列满：丢最旧的等待任务，保证最新可见卡片优先升级。
    return { ...state, pending: [...state.pending.slice(1), key], dropped: [...state.dropped, state.pending[0]] }
  }
  return { ...state, pending: [...state.pending, key] }
}

/** 完成：从 running 移除，并按 FIFO 补位。 */
export function completeDecode(state: DecodeQueueState, key: string, concurrency = HD_DECODE_CONCURRENCY): DecodeQueueState {
  const running = state.running.filter((item) => item !== key)
  const next: DecodeQueueState = { ...state, running }
  while (next.running.length < concurrency && next.pending.length) {
    const [head, ...rest] = next.pending
    next.running = [...next.running, head]
    next.pending = rest
  }
  return next
}

/** 高清解码队列实例（模块级共享，画廊/收藏流复用同一全局闸门）。 */
export function createHdDecodeQueue() {
  let state = createDecodeQueue()
  const task = new Map<string, () => Promise<void>>()
  function pump() {
    while (state.running.length < HD_DECODE_CONCURRENCY && state.pending.length) {
      const key = state.pending[0]
      state = { ...state, pending: state.pending.slice(1), running: [...state.running, key] }
      const run = task.get(key)
      task.delete(key)
      if (!run) { state = completeDecode(state, key); continue }
      void run().catch(() => { /* 高清升级失败保留低清底图 */ }).finally(() => {
        state = completeDecode(state, key)
        pump()
      })
    }
  }
  return {
    schedule(key: string, run: () => Promise<void>): void {
      if (!key) return
      if (state.running.includes(key) || state.pending.includes(key) || task.has(key)) return
      task.set(key, run)
      state = enqueueDecode(state, key)
      pump()
    },
    snapshot: () => state,
  }
}
let sharedQueue: ReturnType<typeof createHdDecodeQueue> | null = null
export function hdDecodeQueue() {
  if (!sharedQueue) sharedQueue = createHdDecodeQueue()
  return sharedQueue
}

/**
 * 双层暂留：displayedSrc 始终指向「上一张已完成或超时的图」，currentSrc 指向新目标。
 * 新图加载走 decode()；完成即切；250ms 超时强制切（避免长图阻塞交互）。
 * 加载失败（019 C，Pond onBroken 模式）：先尝试 options.fallback（图片类原图），
 * 再失败则 failed=true 且 displayedSrc 清空，消费端据此切占位，绝不露破图。
 */
export function useHeldImage(source: Ref<string>, options?: { timeoutMs?: number; fallback?: Ref<string> }) {
  const timeoutMs = options?.timeoutMs ?? HELD_IMAGE_TIMEOUT_MS
  /** 底层暂留图（旧图），顶层为新图；顶层 decode 完成后底层同步替换。 */
  const heldSrc = ref(source.value)
  const activeSrc = ref(source.value)
  const incomingSrc = ref('')
  const incomingReady = ref(false)
  const failed = ref(false)
  const displayedSrc = computed(() => {
    if (failed.value) return ''
    return incomingSrc.value && !incomingReady.value ? heldSrc.value : activeSrc.value
  })
  let seq = 0
  let timer = 0

  async function prepare(url: string, isFallback = false) {
    const mySeq = ++seq
    incomingSrc.value = url
    incomingReady.value = false
    if (!isFallback) failed.value = false
    window.clearTimeout(timer)
    if (!url) { heldSrc.value = ''; activeSrc.value = ''; incomingSrc.value = ''; failed.value = false; return }
    const img = new Image()
    img.decoding = 'async'
    img.src = url
    const done = () => {
      if (mySeq !== seq) return
      window.clearTimeout(timer)
      heldSrc.value = url
      activeSrc.value = url
      incomingReady.value = true
      incomingSrc.value = ''
      if (!isFallback) failed.value = false
    }
    timer = window.setTimeout(done, timeoutMs)
    try { await img.decode(); done() } catch {
      if (mySeq !== seq) return
      const fb = options?.fallback?.value ?? ''
      if (!isFallback && fb && fb !== url) {
        heldSrc.value = ''
        void prepare(fb, true)
        return
      }
      window.clearTimeout(timer)
      heldSrc.value = ''
      activeSrc.value = ''
      incomingSrc.value = ''
      incomingReady.value = false
      failed.value = true
    }
  }

  watch(source, (next, prev) => { if (next !== prev) void prepare(next) }, { immediate: true })
  onBeforeUnmount(() => { seq++; window.clearTimeout(timer) })
  return { displayedSrc, incomingSrc, incomingReady, failed }
}
