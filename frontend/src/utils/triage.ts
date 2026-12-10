/** 分诊快捷键与撤回栈：纯函数不触 DOM / IPC，便于真实边界回归。 */
export type TriageAction =
  | { kind: 'keep'; itemId: string }
  | { kind: 'snooze'; itemId: string; days: 3 }
  | { kind: 'next' | 'previous' | 'preview' | 'undo' }
  | { kind: 'readonly' }
  | { kind: 'ignored' }

export interface TriageKeyEvent {
  key: string
  metaKey?: boolean
  ctrlKey?: boolean
  altKey?: boolean
  shiftKey?: boolean
  repeat?: boolean
  isComposing?: boolean
  keyCode?: number
}

export interface TriageKeyContext {
  active: boolean
  readOnly: boolean
  hasCurrent: boolean
  currentItemId?: string
  canUndo: boolean
  modalOpen: boolean
  editing: boolean
  compositionEndedAt?: number | null
  eventTimeStamp?: number
}

export function isTriageInputTarget(target: unknown): boolean {
  if (!target || typeof target !== 'object') return false
  const candidate = target as {
    tagName?: unknown
    isContentEditable?: unknown
    closest?: (selector: string) => unknown
  }
  if (candidate.isContentEditable === true) return true
  if (typeof candidate.closest === 'function') {
    return Boolean(candidate.closest('input, textarea, select, [contenteditable]:not([contenteditable="false"])'))
  }
  return typeof candidate.tagName === 'string' && ['INPUT', 'TEXTAREA', 'SELECT'].includes(candidate.tagName.toUpperCase())
}

export function reduceTriageKey(event: TriageKeyEvent, context: TriageKeyContext): TriageAction {
  if (!context.active || context.modalOpen || context.editing || event.isComposing || event.keyCode === 229) return { kind: 'ignored' }
  // WebKit 组字结束与确认 Enter 的事件顺序可能反转，50ms 内仍屏蔽分诊键。
  if (context.compositionEndedAt != null && context.eventTimeStamp != null
    && Math.abs(context.eventTimeStamp - context.compositionEndedAt) < 50) return { kind: 'ignored' }
  const mod = Boolean(event.metaKey || event.ctrlKey)
  if (mod) {
    if (!event.altKey && !event.shiftKey && event.key.toLowerCase() === 'z') {
      return context.canUndo ? { kind: 'undo' } : { kind: 'ignored' }
    }
    return { kind: 'ignored' }
  }
  if (event.altKey || event.shiftKey || event.repeat || !context.hasCurrent) return { kind: 'ignored' }
  switch (event.key.toLowerCase()) {
    case 'p': return context.readOnly ? { kind: 'readonly' } : { kind: 'keep', itemId: context.currentItemId ?? '' }
    case 'h': return context.readOnly ? { kind: 'readonly' } : { kind: 'snooze', itemId: context.currentItemId ?? '', days: 3 }
    case 'j':
    case 'arrowright': return { kind: 'next' }
    case 'k':
    case 'arrowleft': return { kind: 'previous' }
    case ' ': return { kind: 'preview' }
    default: return { kind: 'ignored' }
  }
}

export function currentTriageItemId<T extends { cover: { id: string } }>(items: readonly T[], index: number): string {
  return items[index]?.cover.id ?? ''
}

export function nextTriageIndex(index: number, length: number, delta: -1 | 1): number {
  if (length <= 0) return 0
  return Math.min(length - 1, Math.max(0, index + delta))
}

export interface TriageUndoEntry {
  kind: 'asset' | 'snooze'
  itemIds: string[]
  prevIndex: number
}

export function pushTriageUndo(stack: readonly TriageUndoEntry[], entry: TriageUndoEntry, limit = 32): TriageUndoEntry[] {
  if (!entry.itemIds.length) return [...stack]
  return [...stack, { ...entry, itemIds: [...entry.itemIds], prevIndex: Math.max(0, entry.prevIndex) }].slice(-Math.max(1, limit))
}

export function popTriageUndo(stack: readonly TriageUndoEntry[]): { entry: TriageUndoEntry | null; stack: TriageUndoEntry[] } {
  if (!stack.length) return { entry: null, stack: [] }
  return { entry: stack[stack.length - 1], stack: stack.slice(0, -1) }
}

/** 成功撤回后才改变本地游标；组内成员也用于判定整组只读。 */
export function groupItemIds<T extends { cover: { id: string; mountUid: string; space: string }; members?: Array<{ id: string; mountUid: string; space: string }> }>(group: T): string[] {
  return [...new Set([group.cover.id, ...(group.members ?? []).map((member) => member.id)])]
}

export function groupIsReadOnly<T extends { cover: { mountUid: string; space: string }; members?: Array<{ mountUid: string; space: string }> }>(
  group: T,
  mounts: readonly { uid: string; state: string; capability: string }[],
  libraryReadOnly: boolean,
): boolean {
  if (libraryReadOnly) return true
  const items = [group.cover, ...(group.members ?? [])]
  return items.some((item) => item.space !== 'collection' && !mounts.some((mount) => mount.uid === item.mountUid && mount.state === 'online' && mount.capability === 'read_write'))
}
