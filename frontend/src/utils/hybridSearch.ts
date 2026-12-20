export type HybridSearchInput = { query: string; semanticEnabled: boolean; filterKey?: string; immediate?: boolean }
export type HybridSearchState = { generation: number; pending: HybridSearchInput | null; changedAt: number; keywordReadyAt: number; hybridReadyAt: number; settledSignature: string; keywordSignature: string; hybridSignature: string }
export type SearchDispatch = { mode: 'keyword' | 'hybrid'; generation: number; signature: string }

export const HYBRID_KEYWORD_DELAY_MS = 120, HYBRID_SEMANTIC_DELAY_MS = 300
export const createHybridSearchState = (): HybridSearchState => ({ generation: 0, pending: null, changedAt: 0, keywordReadyAt: 0, hybridReadyAt: 0, settledSignature: '', keywordSignature: '', hybridSignature: '' })
const signature = (input: HybridSearchInput) => JSON.stringify([input.query.trim(), input.semanticEnabled, input.filterKey ?? ''])

export function updateHybridSearch(state: HybridSearchState, input: HybridSearchInput, now: number): HybridSearchState {
  const nextSig = signature(input)
  if (nextSig === state.settledSignature && !state.pending && !input.immediate) return state
  return {
    ...state, generation: state.generation + 1, pending: { ...input, query: input.query.trim() }, changedAt: now,
    keywordReadyAt: input.immediate ? now : now + HYBRID_KEYWORD_DELAY_MS,
    hybridReadyAt: input.immediate ? now : now + HYBRID_SEMANTIC_DELAY_MS,
    settledSignature: nextSig, keywordSignature: '', hybridSignature: '',
  }
}
export function tickHybridSearch(state: HybridSearchState, now: number): { state: HybridSearchState; dispatches: SearchDispatch[] } {
  const pending = state.pending
  if (!pending || now < state.keywordReadyAt) return { state, dispatches: [] }
  const sig = signature(pending), dispatches: SearchDispatch[] = [], next = { ...state, pending: null as HybridSearchInput | null }
  if (!state.keywordSignature) { dispatches.push({ mode: 'keyword', generation: state.generation, signature: sig }); next.keywordSignature = sig }
  if (pending.query.trim().length > 0 && pending.semanticEnabled) {
    if (now >= state.hybridReadyAt) { dispatches.push({ mode: 'hybrid', generation: state.generation, signature: sig }); next.hybridSignature = sig }
    else next.pending = pending
  }
  return { state: next, dispatches }
}
export const flushHybridSearch = (state: HybridSearchState) => state.pending ? tickHybridSearch(state, Math.max(state.keywordReadyAt, state.hybridReadyAt)) : { state, dispatches: [] }
export const cancelHybridSearch = (state: HybridSearchState): HybridSearchState => ({ ...state, generation: state.generation + 1, pending: null })
export const isCurrentHybridResponse = (state: HybridSearchState, res: SearchDispatch) =>
  res.generation === state.generation && res.signature === state.settledSignature && (res.mode === 'keyword' ? state.keywordSignature : state.hybridSignature) === res.signature
