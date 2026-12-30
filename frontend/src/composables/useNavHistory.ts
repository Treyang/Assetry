import { computed, ref } from 'vue'
import type { ScopeType } from '../types/ipc.ts'
import type { RailSection } from '../components/PrimaryRail.vue'

export interface NavHistoryEntry {
  rail: RailSection; scope: ScopeType; mountUid: string; subPath: string; platform: string; scopePinned: boolean; assetsOnly: boolean
  homeMode?: boolean; sidebarOpen?: boolean; settingsOpen: boolean; settingsSection: string; pluginPage: { pluginId: string; pageId: string; page: string } | null
}
export const NAV_HISTORY_LIMIT = 50
export const sameNavEntry = (a: NavHistoryEntry, b: NavHistoryEntry) =>
  a.rail === b.rail && a.scope === b.scope && a.mountUid === b.mountUid && a.subPath === b.subPath && a.platform === b.platform
  && a.scopePinned === b.scopePinned && a.assetsOnly === b.assetsOnly && Boolean(a.homeMode) === Boolean(b.homeMode)
  && a.settingsOpen === b.settingsOpen && a.settingsSection === b.settingsSection
  && (a.pluginPage?.pluginId ?? '') === (b.pluginPage?.pluginId ?? '') && (a.pluginPage?.pageId ?? '') === (b.pluginPage?.pageId ?? '')
const cloneEntry = (e: NavHistoryEntry): NavHistoryEntry => ({ ...e, pluginPage: e.pluginPage ? { ...e.pluginPage } : null })

export function useNavHistory(initial: NavHistoryEntry) {
  const stack = ref<NavHistoryEntry[]>([cloneEntry(initial)]), index = ref(0)
  const canBack = computed(() => index.value > 0), canForward = computed(() => index.value < stack.value.length - 1), current = computed(() => stack.value[index.value])
  function push(entry: NavHistoryEntry) {
    const cur = stack.value[index.value]; if (cur && sameNavEntry(cur, entry)) return
    const next = stack.value.slice(0, index.value + 1); next.push(cloneEntry(entry))
    if (next.length > NAV_HISTORY_LIMIT) next.shift()
    stack.value = next; index.value = next.length - 1
  }
  const back = () => canBack.value ? cloneEntry(stack.value[--index.value]) : null
  const forward = () => canForward.value ? cloneEntry(stack.value[++index.value]) : null
  return { stack, index, canBack, canForward, current, push, back, forward }
}
