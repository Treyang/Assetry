import type { AIAction } from '../types/ipc'

export const AI_ACTION_LABELS: Record<AIAction, string> = { summarize: '总结', translate: '翻译', key_points: '提炼要点' }
export interface NoteDiffLine { kind: 'same' | 'added'; text: string }

export function appendAIActionNote(existing: string, content: string): string {
  const addition = content.trim()
  return existing.trim() ? `${existing.replace(/[ \t\r\n]+$/g, '')}\n\n${addition}` : addition
}
export function buildAIActionNoteDiff(existing: string, content: string): NoteDiffLine[] {
  return [
    ...existing.replace(/[ \t\r\n]+$/g, '').split('\n').map((text) => ({ kind: 'same' as const, text })),
    ...content.trim().split('\n').map((text) => ({ kind: 'added' as const, text })),
  ]
}
export function insertAIOutput(source: string, output: string, start: number, end: number): string {
  const s = Math.max(0, Math.min(source.length, Number.isFinite(start) ? start : source.length))
  const e = Math.max(s, Math.min(source.length, Number.isFinite(end) ? end : s))
  return `${source.slice(0, s)}${output}${source.slice(e)}`
}
export const appendAIOutput = (source: string, output: string) => source ? `${source.replace(/\s+$/g, '')}\n\n${output}` : output
export const errorText = (error: unknown, fallback: string) => error instanceof Error && error.message ? error.message : fallback
