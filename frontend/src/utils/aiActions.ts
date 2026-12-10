import type { AIAction } from '../types/ipc'

export const AI_ACTION_LABELS: Record<AIAction, string> = {
  summarize: '总结', translate: '翻译', key_points: '提炼要点',
}

/** 与后端 appendAIActionNote 保持完全一致；CAS 基线绝不在这里更新。 */
export function appendAIActionNote(existing: string, content: string): string {
  const addition = content.trim()
  if (!existing.trim()) return addition
  return `${existing.replace(/[ \t\r\n]+$/g, '')}\n\n${addition}`
}

export interface NoteDiffLine { kind: 'same' | 'added'; text: string }
export function buildAIActionNoteDiff(existing: string, content: string): NoteDiffLine[] {
  const before = existing.replace(/[ \t\r\n]+$/g, '')
  const addition = content.trim()
  return [
    ...before.split('\n').map((text) => ({ kind: 'same' as const, text })),
    ...addition.split('\n').map((text) => ({ kind: 'added' as const, text })),
  ]
}

/** 工作台插入：有划选时替换划选，无划选时插入当前光标；由显式按钮触发。 */
export function insertAIOutput(source: string, output: string, start: number, end: number): string {
  const safeStart = Math.max(0, Math.min(source.length, Number.isFinite(start) ? start : source.length))
  const safeEnd = Math.max(safeStart, Math.min(source.length, Number.isFinite(end) ? end : safeStart))
  return `${source.slice(0, safeStart)}${output}${source.slice(safeEnd)}`
}

export function appendAIOutput(source: string, output: string): string {
  if (!source) return output
  return `${source.replace(/\s+$/g, '')}\n\n${output}`
}

export function errorText(error: unknown, fallback: string): string {
  return error instanceof Error && error.message ? error.message : fallback
}
