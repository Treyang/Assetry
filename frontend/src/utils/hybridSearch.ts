/** 两段混合检索状态机：完整筛选身份 + 单调序号，拒绝所有过期响应。 */
export type HybridSearchInput = {
  query: string
  semanticEnabled: boolean
  /** 除搜索词外的全部筛选条件身份；任何改变都使旧响应失效。 */
  filterKey?: string
  /** 非搜索词筛选变化时立即完成当前所需各段，不做输入防抖。 */
  immediate?: boolean
}

export type HybridSearchState = {
  generation: number
  pending: HybridSearchInput | null
  changedAt: number
  keywordReadyAt: number
  hybridReadyAt: number
  settledSignature: string
  keywordSignature: string
  hybridSignature: string
}

export type SearchDispatch = { mode: 'keyword' | 'hybrid'; generation: number; signature: string }

export const HYBRID_KEYWORD_DELAY_MS = 120
export const HYBRID_SEMANTIC_DELAY_MS = 300

export function createHybridSearchState(): HybridSearchState {
  return {
    generation: 0, pending: null, changedAt: 0, keywordReadyAt: 0, hybridReadyAt: 0,
    settledSignature: '', keywordSignature: '', hybridSignature: '',
  }
}

function signature(input: HybridSearchInput): string {
  return JSON.stringify([input.query.trim(), input.semanticEnabled, input.filterKey ?? ''])
}

export function updateHybridSearch(state: HybridSearchState, input: HybridSearchInput, now: number): HybridSearchState {
  const nextSignature = signature(input)
  // 同一搜索词的 immediate 升级（例如修改筛选）必须重新查询；等待中的普通重复输入只更新时间。
  if (nextSignature === state.settledSignature && !state.pending && !input.immediate) return state
  const keywordReadyAt = input.immediate ? now : now + HYBRID_KEYWORD_DELAY_MS
  const hybridReadyAt = input.immediate ? now : now + HYBRID_SEMANTIC_DELAY_MS
  return {
    ...state,
    generation: state.generation + 1,
    pending: { ...input, query: input.query.trim() },
    changedAt: now,
    keywordReadyAt,
    hybridReadyAt,
    settledSignature: nextSignature,
    // 新输入的身份未变时允许沿用已发出的首段身份；响应仍需 matching generation。
    keywordSignature: '',
    hybridSignature: '',
  }
}

export function tickHybridSearch(state: HybridSearchState, now: number): { state: HybridSearchState; dispatches: SearchDispatch[] } {
  const pending = state.pending
  if (!pending || now < state.keywordReadyAt) return { state, dispatches: [] }
  const currentSignature = signature(pending)
  const hasQuery = pending.query.trim().length > 0
  const dispatches: SearchDispatch[] = []
  let next = { ...state, pending: null as HybridSearchInput | null }
  if (!state.keywordSignature) {
    dispatches.push({ mode: 'keyword', generation: state.generation, signature: currentSignature })
    next.keywordSignature = currentSignature
  }
  if (hasQuery && pending.semanticEnabled) {
    if (now >= state.hybridReadyAt) {
      dispatches.push({ mode: 'hybrid', generation: state.generation, signature: currentSignature })
      next.hybridSignature = currentSignature
    } else {
      next.pending = pending
    }
  }
  return { state: next, dispatches }
}

/** Enter 只提前当前查询的待发阶段，不重复发已发出的首段。 */
export function flushHybridSearch(state: HybridSearchState): { state: HybridSearchState; dispatches: SearchDispatch[] } {
  if (!state.pending) return { state, dispatches: [] }
  return tickHybridSearch(state, Math.max(state.keywordReadyAt, state.hybridReadyAt))
}

export function cancelHybridSearch(state: HybridSearchState): HybridSearchState {
  return { ...state, generation: state.generation + 1, pending: null }
}

export function isCurrentHybridResponse(state: HybridSearchState, response: SearchDispatch): boolean {
  if (response.generation !== state.generation || response.signature !== state.settledSignature) return false
  return response.mode === 'keyword'
    ? state.keywordSignature === response.signature
    : state.hybridSignature === response.signature
}
