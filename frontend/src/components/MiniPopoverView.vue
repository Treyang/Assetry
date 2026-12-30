<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { assetryClient } from '../api/client'
import type { ItemGroupDTO } from '../types/ipc'
import { applyPreferencesTheme } from '../utils/theme'
import CopyMorphButton from './CopyMorphButton.vue'

const props = defineProps<{ entry: string }>()
const title = computed(() => ({ journal: '今日日记', quicknote: '快捷记录', search: '搜索' }[props.entry] ?? '迷你浮窗'))
const draft = ref(''), journalMountUid = ref(''), busy = ref(false), status = ref(''), query = ref(''), results = ref<ItemGroupDTO[]>([]), searching = ref(false)
let searchTimer = 0, restoredEntry = ''
const draftKey = (e: string) => `assetry-mini-draft-${e}`
const saveDraftLocal = (e: string, v: string) => { try { localStorage.setItem(draftKey(e), v) } catch {} }

watch(draft, (v) => saveDraftLocal(props.entry, v))
watch(() => props.entry, (entry) => {
  query.value = ''; results.value = []; status.value = ''
  if (entry === restoredEntry) return
  restoredEntry = entry
  try { draft.value = localStorage.getItem(draftKey(entry)) ?? '' } catch { draft.value = '' }
}, { immediate: true })

async function loadContext() {
  try {
    const [bs, prefs] = await Promise.all([assetryClient.getBootstrap(), assetryClient.getPreferences().catch(() => null)])
    if (prefs) applyPreferencesTheme(prefs)
    journalMountUid.value = bs.mounts.find((m) => m.viewMode === 'docs' && m.state === 'online' && m.capability === 'read_write')?.uid ?? ''
  } catch { journalMountUid.value = '' }
}
async function saveText() {
  const text = draft.value.trim(); if (!text || busy.value) return
  busy.value = true; status.value = ''
  try {
    if (props.entry === 'journal') { await assetryClient.createNote({ mountUid: journalMountUid.value || undefined, title: '', body: text, journalToday: true }); status.value = '已追加到今日日记' }
    else { const first = text.split('\n').find((l) => l.trim())?.trim() ?? '快捷记录'; await assetryClient.createNote({ title: first.slice(0, 40), body: text, journalToday: false }); status.value = '已保存到收藏夹' }
    draft.value = ''; try { localStorage.removeItem(draftKey(props.entry)) } catch {}
  } catch (err) { status.value = err instanceof Error ? err.message : '保存失败，请重试' }
  finally { busy.value = false }
}
function onKeydown(ev: KeyboardEvent) {
  if ((ev.metaKey || ev.ctrlKey) && ev.key === 'Enter') return void saveText()
  if (ev.key === 'Enter' && props.entry === 'journal' && !ev.shiftKey) { ev.preventDefault(); void saveText() }
}
async function runSearch() {
  const q = query.value.trim(); if (!q) { results.value = []; return }
  searching.value = true
  try { const resp = await assetryClient.search({ query: q, scope: 'all', limit: 12 }); results.value = resp.groups; if (!resp.groups.length) status.value = `没有找到「${q}」相关条目` }
  catch { results.value = []; status.value = '搜索失败，请稍后再试' }
  finally { searching.value = false }
}
watch(query, () => { window.clearTimeout(searchTimer); searchTimer = window.setTimeout(() => void runSearch(), 180) })
const openResult = async (g: ItemGroupDTO) => { try { await assetryClient.openItem({ itemId: g.cover.id, action: 'default' }) } catch {} }
const copyResult = async (g: ItemGroupDTO) => { try { await assetryClient.copyRef({ itemId: g.cover.id, kind: 'markdown' }); return true } catch { status.value = '复制失败，请稍后再试'; return false } }
const onMiniVisibility = (ev: Event) => { if ((ev as CustomEvent<{ visible?: boolean }>).detail?.visible === false) saveDraftLocal(props.entry, draft.value) }
onMounted(() => { window.addEventListener('assetry:mini-visibility', onMiniVisibility as EventListener); void loadContext() })
onBeforeUnmount(() => { window.removeEventListener('assetry:mini-visibility', onMiniVisibility as EventListener); window.clearTimeout(searchTimer) })
</script>
<template>
  <main class="mini-shell">
    <header class="mini-head"><h1>{{ title }}</h1><span class="mini-hint">⌘↵ 保存 · Esc 关闭</span></header>
    <template v-if="entry === 'search'">
      <input v-model="query" class="mini-search" type="search" placeholder="搜索标题、标签或图中文字…" autofocus />
      <p v-if="searching" class="mini-status">搜索中…</p>
      <ol v-else-if="results.length" class="mini-results">
        <li v-for="g in results" :key="g.cover.id">
          <img v-if="g.cover.thumbUrl" :src="g.cover.thumbUrl" :alt="g.displayTitle || g.cover.title" draggable="false" /><span v-else class="mini-thumb-fallback">{{ (g.cover.ext || g.cover.kind || 'FILE').replace('.', '').toUpperCase() }}</span>
          <button type="button" class="mini-result-main" @click="openResult(g)"><strong>{{ g.displayTitle || g.cover.title }}</strong><small>{{ g.cover.kind }}<template v-if="g.memberCount > 1"> · {{ g.memberCount }} 项</template></small></button>
          <CopyMorphButton label="复制引用" icon="copy" button-class="mini-copy" :action="() => copyResult(g)" />
        </li>
      </ol>
      <p v-else-if="status" class="mini-status">{{ status }}</p>
    </template>
    <template v-else>
      <textarea v-model="draft" class="mini-draft" :placeholder="entry === 'journal' ? '写一行就保存到今日日记…' : '随手记一条，保存到收藏夹…'" autofocus @keydown="onKeydown" />
      <div class="mini-actions"><span v-if="status" class="mini-status-inline">{{ status }}</span><button type="button" class="mini-save" :disabled="busy || !draft.trim()" @click="saveText">{{ busy ? '保存中…' : entry === 'journal' ? '追加到日记' : '保存快记' }}</button></div>
    </template>
  </main>
</template>
<style scoped>
.mini-shell { display: flex; flex-direction: column; gap: 16px; height: 100%; padding: 24px; background: var(--ds-background-primary); color: var(--ds-foreground-primary); box-sizing: border-box; }
.mini-head { display: flex; align-items: baseline; justify-content: space-between; gap: var(--ds-space-lg); }
.mini-head h1 { margin: 0; font-size: var(--ds-text-title); font-weight: var(--ds-weight-bold); letter-spacing: -.02em; } .mini-hint { color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); white-space: nowrap; }
.mini-draft { flex: 1; min-height: 120px; resize: none; border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-xl); background: var(--ds-background-elevated); color: var(--ds-foreground-primary); padding: var(--ds-space-lg); font: inherit; font-size: var(--ds-text-body); line-height: 1.6; }
.mini-draft:focus, .mini-search:focus { outline: var(--ds-focus-width) solid var(--ds-accent); outline-offset: var(--ds-focus-offset); }
.mini-actions { display: flex; align-items: center; justify-content: flex-end; gap: var(--ds-space-lg); } .mini-status-inline, .mini-status { color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); margin: var(--ds-space-xs) 0 0; }
.mini-save { border: var(--ds-border-width) solid var(--ds-accent); border-radius: var(--ds-radius-md); background: var(--ds-accent); color: var(--ds-accent-contrast); padding: var(--ds-space-md) var(--ds-space-xl); font-size: var(--ds-text-small); font-weight: var(--ds-weight-strong); cursor: pointer; }
.mini-save:disabled { opacity: var(--ds-opacity-disabled); cursor: default; }
.mini-search { width: 100%; min-height: 36px; border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-lg); background: var(--ds-background-elevated); color: var(--ds-foreground-primary); padding: var(--ds-space-md) var(--ds-space-lg); font: inherit; font-size: var(--ds-text-body); box-sizing: border-box; }
.mini-results { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; gap: var(--ds-space-sm); overflow-y: auto; }
.mini-results li { display: flex; align-items: center; gap: 12px; padding: 8px; border-radius: var(--ds-radius-xl); background: var(--ds-surface-primary); }
.mini-results img, .mini-thumb-fallback { width: 44px; height: 44px; flex-shrink: 0; border-radius: var(--ds-radius-md); object-fit: cover; background: var(--ds-surface-secondary); }
.mini-thumb-fallback { display: grid; place-items: center; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); font-weight: var(--ds-weight-bold); }
.mini-result-main { flex: 1; min-width: 0; display: flex; flex-direction: column; align-items: flex-start; gap: var(--ds-space-xs); border: 0; background: transparent; color: var(--ds-foreground-primary); cursor: pointer; text-align: left; padding: 0; font: inherit; }
.mini-result-main strong { max-width: 100%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--ds-text-body); } .mini-result-main small { color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); }
.mini-copy { flex-shrink: 0; border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-md); background: var(--ds-background-elevated); color: var(--ds-foreground-secondary); padding: var(--ds-space-xs) var(--ds-space-md); font-size: var(--ds-text-mini); cursor: pointer; opacity: 0; transition: opacity var(--ds-duration-fast), color var(--ds-duration-fast), background-color var(--ds-duration-fast); }
.mini-results li:hover .mini-copy, .mini-results li:focus-within .mini-copy { opacity: 1; }
@media (hover: none) { .mini-copy { opacity: 1; } }
.mini-copy:hover { color: var(--ds-accent-foreground); background: var(--ds-accent-tint); }
</style>
