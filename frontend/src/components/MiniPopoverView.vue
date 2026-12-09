<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { assetryClient } from '../api/client'
import type { ItemGroupDTO } from '../types/ipc'

/**
 * 受信迷你浮窗页面（017 M3）：路由 #/mini/<entry>，极简无侧栏面板。
 * journal 极速追加今日日记一行、quicknote 一键建收藏快记、search 全库极速搜索（点击打开 / 复制引用）。
 * 草稿实时落 localStorage；宿主收起前经 assetry:mini-visibility 事件通知 visibility:false 立即保存草稿。
 */
const props = defineProps<{ entry: string }>()
const ENTRY_TITLES: Record<string, string> = { journal: '今日日记', quicknote: '快捷记录', search: '搜索' }
const title = computed(() => ENTRY_TITLES[props.entry] ?? '迷你浮窗')

const draft = ref('')
const journalMountUid = ref('')
const busy = ref(false)
const status = ref('')
const query = ref('')
const results = ref<ItemGroupDTO[]>([])
const searching = ref(false)
let searchTimer = 0
let restoredEntry = ''

function draftKey(entry: string) { return `assetry-mini-draft-${entry}` }

function restoreDraft(entry: string) {
  if (entry === restoredEntry) return
  restoredEntry = entry
  draft.value = ''
  try { draft.value = localStorage.getItem(draftKey(entry)) ?? '' } catch { draft.value = '' }
}
watch(draft, (value) => {
  try { localStorage.setItem(draftKey(props.entry), value) } catch { /* 隐私模式下草稿仅内存 */ }
})
watch(() => props.entry, (entry) => { query.value = ''; results.value = []; status.value = ''; restoreDraft(entry) }, { immediate: true })

async function loadContext() {
  try {
    const bootstrap = await assetryClient.getBootstrap()
    const docsMount = bootstrap.mounts.find((mount) => mount.viewMode === 'docs' && mount.state === 'online' && mount.capability === 'read_write')
    journalMountUid.value = docsMount?.uid ?? ''
  } catch { journalMountUid.value = '' }
}

async function saveText() {
  const text = draft.value.trim()
  if (!text || busy.value) return
  busy.value = true
  status.value = ''
  try {
    if (props.entry === 'journal') {
      await assetryClient.createNote({ mountUid: journalMountUid.value || undefined, title: '', body: text, journalToday: true })
      status.value = '已追加到今日日记'
    } else {
      const firstLine = text.split('\n').find((line) => line.trim())?.trim() ?? '快捷记录'
      await assetryClient.createNote({ title: firstLine.slice(0, 40), body: text, journalToday: false })
      status.value = '已保存到收藏夹'
    }
    draft.value = ''
    try { localStorage.removeItem(draftKey(props.entry)) } catch { /* 同上 */ }
  } catch (error) {
    status.value = error instanceof Error ? error.message : '保存失败，请重试'
  } finally { busy.value = false }
}

function onKeydown(event: KeyboardEvent) {
  if ((event.metaKey || event.ctrlKey) && event.key === 'Enter') { void saveText(); return }
  if (event.key === 'Enter' && props.entry === 'journal' && !event.shiftKey) { event.preventDefault(); void saveText() }
}

async function runSearch() {
  const q = query.value.trim()
  if (!q) { results.value = []; return }
  searching.value = true
  try {
    const resp = await assetryClient.search({ query: q, scope: 'all', limit: 12 })
    results.value = resp.groups
    if (!resp.groups.length) status.value = `没有找到「${q}」相关条目`
  } catch {
    results.value = []
    status.value = '搜索失败，请稍后再试'
  } finally { searching.value = false }
}
watch(query, () => {
  window.clearTimeout(searchTimer)
  searchTimer = window.setTimeout(() => void runSearch(), 180)
})

async function openResult(group: ItemGroupDTO) {
  try { await assetryClient.openItem({ itemId: group.cover.id, action: 'default' }) } catch { /* 桌面端会经状态变更刷新主窗 */ }
}
async function copyResult(group: ItemGroupDTO) {
  try {
    await assetryClient.copyRef({ itemId: group.cover.id, kind: 'markdown' })
    status.value = `已复制引用：${group.displayTitle || group.cover.title}`
  } catch { status.value = '复制失败，请稍后再试' }
}

function onMiniVisibility(event: Event) {
  const detail = (event as CustomEvent<{ visible?: boolean }>).detail
  if (detail?.visible === false) {
    try { localStorage.setItem(draftKey(props.entry), draft.value) } catch { /* 草稿仅内存 */ }
  }
}

onMounted(() => {
  window.addEventListener('assetry:mini-visibility', onMiniVisibility as EventListener)
  void loadContext()
})
onBeforeUnmount(() => {
  window.removeEventListener('assetry:mini-visibility', onMiniVisibility as EventListener)
  window.clearTimeout(searchTimer)
})
</script>

<template>
  <main class="mini-shell">
    <header class="mini-head">
      <h1>{{ title }}</h1>
      <span class="mini-hint">⌘↵ 保存 · Esc 关闭</span>
    </header>

    <template v-if="entry === 'search'">
      <input v-model="query" class="mini-search" type="search" placeholder="搜索标题、标签或图中文字…" autofocus />
      <p v-if="searching" class="mini-status">搜索中…</p>
      <ol v-else-if="results.length" class="mini-results">
        <li v-for="group in results" :key="group.cover.id">
          <img v-if="group.cover.thumbUrl" :src="group.cover.thumbUrl" :alt="group.displayTitle || group.cover.title" />
          <span v-else class="mini-thumb-fallback">{{ (group.cover.ext || group.cover.kind || 'FILE').replace('.', '').toUpperCase() }}</span>
          <button type="button" class="mini-result-main" @click="openResult(group)">
            <strong>{{ group.displayTitle || group.cover.title }}</strong>
            <small>{{ group.cover.kind }}<template v-if="group.memberCount > 1"> · {{ group.memberCount }} 项</template></small>
          </button>
          <button type="button" class="mini-copy" @click="copyResult(group)">复制引用</button>
        </li>
      </ol>
      <p v-else-if="status" class="mini-status">{{ status }}</p>
    </template>

    <template v-else>
      <textarea
        v-model="draft"
        class="mini-draft"
        :placeholder="entry === 'journal' ? '写一行就保存到今日日记…' : '随手记一条，保存到收藏夹…'"
        autofocus
        @keydown="onKeydown"
      />
      <div class="mini-actions">
        <span v-if="status" class="mini-status-inline">{{ status }}</span>
        <button type="button" class="mini-save" :disabled="busy || !draft.trim()" @click="saveText">
          {{ busy ? '保存中…' : entry === 'journal' ? '追加到日记' : '保存快记' }}
        </button>
      </div>
    </template>
  </main>
</template>

<style scoped>
.mini-shell { display: flex; flex-direction: column; gap: 12px; height: 100%; padding: 16px; background: var(--paper); color: var(--ink); box-sizing: border-box; }
.mini-head { display: flex; align-items: baseline; justify-content: space-between; gap: 12px; }
.mini-head h1 { margin: 0; font-size: 15px; font-weight: 600; }
.mini-hint { color: var(--muted); font-size: 10px; white-space: nowrap; }
.mini-draft { flex: 1; min-height: 120px; resize: none; border: 1px solid var(--line); border-radius: 12px; background: var(--surface); color: var(--ink); padding: 12px; font: inherit; font-size: 13px; line-height: 1.6; }
.mini-draft:focus, .mini-search:focus { outline: 2px solid var(--accent-ring); outline-offset: 1px; }
.mini-actions { display: flex; align-items: center; justify-content: flex-end; gap: 12px; }
.mini-status-inline, .mini-status { color: var(--muted); font-size: 11px; margin: 4px 0 0; }
.mini-save { border: 0; border-radius: 10px; background: var(--accent); color: #fff; padding: 9px 18px; font-size: 12px; font-weight: 600; cursor: pointer; }
.mini-save:disabled { opacity: .45; cursor: default; }
.mini-search { width: 100%; min-height: 38px; border: 1px solid var(--line); border-radius: 10px; background: var(--surface); color: var(--ink); padding: 8px 12px; font: inherit; font-size: 13px; box-sizing: border-box; }
.mini-results { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; gap: 6px; overflow-y: auto; }
.mini-results li { display: flex; align-items: center; gap: 10px; padding: 8px; border: 1px solid var(--line-subtle); border-radius: 10px; background: var(--surface); }
.mini-results img, .mini-thumb-fallback { width: 44px; height: 44px; flex-shrink: 0; border-radius: 8px; object-fit: cover; background: var(--soft); }
.mini-thumb-fallback { display: grid; place-items: center; color: var(--muted); font-size: 9px; font-weight: 700; }
.mini-result-main { flex: 1; min-width: 0; display: flex; flex-direction: column; align-items: flex-start; gap: 2px; border: 0; background: transparent; color: var(--ink); cursor: pointer; text-align: left; padding: 0; font: inherit; }
.mini-result-main strong { max-width: 100%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: 12px; }
.mini-result-main small { color: var(--muted); font-size: 10px; }
.mini-copy { flex-shrink: 0; border: 1px solid var(--line); border-radius: 8px; background: var(--paper); color: var(--ink-secondary); padding: 6px 10px; font-size: 11px; cursor: pointer; }
</style>
