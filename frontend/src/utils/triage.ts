export type TriageAction = { kind: 'keep'; itemId: string } | { kind: 'snooze'; itemId: string; days: 3 } | { kind: 'next' | 'previous' | 'preview' | 'undo' | 'readonly' | 'ignored' }
export interface TriageKeyEvent { key: string; metaKey?: boolean; ctrlKey?: boolean; altKey?: boolean; shiftKey?: boolean; repeat?: boolean; isComposing?: boolean; keyCode?: number }
export interface TriageKeyContext { active: boolean; readOnly: boolean; hasCurrent: boolean; currentItemId?: string; canUndo: boolean; modalOpen: boolean; editing: boolean; compositionEndedAt?: number | null; eventTimeStamp?: number }
export interface TriageUndoEntry { kind: 'asset' | 'snooze'; itemIds: string[]; prevIndex: number }

export function isTriageInputTarget(target: unknown): boolean {
  if (!target || typeof target !== 'object') return false
  const c = target as { tagName?: unknown; isContentEditable?: unknown; closest?: (sel: string) => unknown }
  if (c.isContentEditable === true) return true
  if (typeof c.closest === 'function') return Boolean(c.closest('input, textarea, select, [contenteditable]:not([contenteditable="false"])'))
  return typeof c.tagName === 'string' && ['INPUT', 'TEXTAREA', 'SELECT'].includes(c.tagName.toUpperCase())
}

export function reduceTriageKey(ev: TriageKeyEvent, ctx: TriageKeyContext): TriageAction {
  if (!ctx.active || ctx.modalOpen || ctx.editing || ev.isComposing || ev.keyCode === 229) return { kind: 'ignored' }
  if (ctx.compositionEndedAt != null && ctx.eventTimeStamp != null && Math.abs(ctx.eventTimeStamp - ctx.compositionEndedAt) < 50) return { kind: 'ignored' }
  if (ev.metaKey || ev.ctrlKey) return !ev.altKey && !ev.shiftKey && ev.key.toLowerCase() === 'z' && ctx.canUndo ? { kind: 'undo' } : { kind: 'ignored' }
  if (ev.altKey || ev.shiftKey || ev.repeat || !ctx.hasCurrent) return { kind: 'ignored' }
  switch (ev.key.toLowerCase()) {
    case 'p': return ctx.readOnly ? { kind: 'readonly' } : { kind: 'keep', itemId: ctx.currentItemId ?? '' }
    case 'h': return ctx.readOnly ? { kind: 'readonly' } : { kind: 'snooze', itemId: ctx.currentItemId ?? '', days: 3 }
    case 'j': case 'arrowright': return { kind: 'next' }
    case 'k': case 'arrowleft': return { kind: 'previous' }
    case ' ': return { kind: 'preview' }
    default: return { kind: 'ignored' }
  }
}

export const currentTriageItemId = <T extends { cover: { id: string } }>(items: readonly T[], index: number) => items[index]?.cover.id ?? ''
export const nextTriageIndex = (index: number, length: number, delta: -1 | 1) => length <= 0 ? 0 : Math.min(length - 1, Math.max(0, index + delta))
export const pushTriageUndo = (stack: readonly TriageUndoEntry[], entry: TriageUndoEntry, limit = 32): TriageUndoEntry[] =>
  entry.itemIds.length ? [...stack, { ...entry, itemIds: [...entry.itemIds], prevIndex: Math.max(0, entry.prevIndex) }].slice(-Math.max(1, limit)) : [...stack]
export const popTriageUndo = (stack: readonly TriageUndoEntry[]) =>
  stack.length ? { entry: stack[stack.length - 1], stack: stack.slice(0, -1) } : { entry: null, stack: [] as TriageUndoEntry[] }
export const groupItemIds = <T extends { cover: { id: string; mountUid: string; space: string }; members?: Array<{ id: string; mountUid: string; space: string }> }>(g: T) =>
  [...new Set([g.cover.id, ...(g.members ?? []).map((m) => m.id)])]
export const groupIsReadOnly = <T extends { cover: { mountUid: string; space: string }; members?: Array<{ mountUid: string; space: string }> }>(
  g: T, mounts: readonly { uid: string; state: string; capability: string }[], libraryReadOnly: boolean,
) => libraryReadOnly || [g.cover, ...(g.members ?? [])].some((it) => it.space !== 'collection' && !mounts.some((m) => m.uid === it.mountUid && m.state === 'online' && m.capability === 'read_write'))
