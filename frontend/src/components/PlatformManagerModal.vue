<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { assetryClient } from '../api/client'
import { useNativeDialog } from '../utils/dialog'
import type { CollectionPlatformDTO, PreferencesDTO } from '../types/ipc'
import { normalizeCollectionPlatforms, normalizePlatformHostInput, parseTagInput } from '../utils/format'
import IconSvg from './IconSvg.vue'

const props = defineProps<{ open: boolean; platforms: CollectionPlatformDTO[]; libraryReadOnly: boolean }>()
const emit = defineEmits<{ close: []; 'platforms-saved': [platforms: CollectionPlatformDTO[]]; imported: []; toast: [message: string] }>()
const dlg = useNativeDialog(() => props.open)
const localPlatforms = ref<CollectionPlatformDTO[]>([]), saving = ref(false), importing = ref(false)
const customLabel = ref(''), customHosts = ref(''), customBookmarkUrl = ref(''), customError = ref('')
const importPlatformId = ref(''), importExtraTags = ref(''), pasteOpen = ref(false), pasteContent = ref(''), importStatus = ref('')

watch(() => [props.open, props.platforms] as const, ([isOpen]) => {
  if (!isOpen) return
  localPlatforms.value = normalizeCollectionPlatforms(props.platforms); customError.value = ''; importStatus.value = ''
}, { immediate: true })

const platformGroups = computed(() => [
  { key: 'builtin', title: '内置平台', items: localPlatforms.value.filter((p) => p.builtin), removable: false },
  { key: 'custom', title: '自定义域名平台', items: localPlatforms.value.filter((p) => !p.builtin), removable: true },
])
const enabledList = computed(() => localPlatforms.value.filter((p) => p.enabled))

async function persistPlatforms(next: CollectionPlatformDTO[], toastMsg?: string) {
  const normalized = normalizeCollectionPlatforms(next)
  localPlatforms.value = normalized; saving.value = true
  try {
    let base: PreferencesDTO
    try { base = await assetryClient.getPreferences() }
    catch { emit('platforms-saved', normalized); if (toastMsg) emit('toast', toastMsg); return }
    const saved = await assetryClient.savePreferences({ ...base, collectionPlatforms: normalized })
    const finalList = normalizeCollectionPlatforms(saved.collectionPlatforms ?? normalized)
    localPlatforms.value = finalList; emit('platforms-saved', finalList); if (toastMsg) emit('toast', toastMsg)
  } catch (e) { emit('toast', e instanceof Error ? e.message : '保存平台设置失败') }
  finally { saving.value = false }
}
const togglePlatform = (id: string, enabled: boolean) => { void persistPlatforms(localPlatforms.value.map((p) => (p.id === id ? { ...p, enabled } : p))) }
async function addCustomPlatform() {
  customError.value = ''
  const label = customLabel.value.trim(), hosts = [...new Set(customHosts.value.split(/[,，\s]+/).map(normalizePlatformHostInput).filter(Boolean))]
  if (!label) { customError.value = '请填写平台名称'; return }
  if (!hosts.length) { customError.value = '请填写至少一个有效域名（例如 xiaohongshu.com 或 v2ex.com）'; return }
  const slugBase = hosts[0].split('.')[0].replace(/[^a-z0-9_-]/g, '') || 'site'
  let id = `custom_${slugBase}`, seq = 2
  while (localPlatforms.value.some((p) => p.id === id)) id = `custom_${slugBase}_${seq++}`
  let bm = customBookmarkUrl.value.trim(); if (bm && !/^https?:\/\//i.test(bm)) bm = `https://${bm}`
  customLabel.value = ''; customHosts.value = ''; customBookmarkUrl.value = ''
  await persistPlatforms([...localPlatforms.value, { id, label, hosts, bookmarkUrl: bm || `https://${hosts[0]}`, enabled: true, builtin: false }], `已添加并启用平台「${label}」`)
}
function removeCustomPlatform(item: CollectionPlatformDTO) {
  if (importPlatformId.value === item.id) importPlatformId.value = ''
  void persistPlatforms(localPlatforms.value.filter((p) => p.id !== item.id), `已移除自定义平台「${item.label}」`)
}
async function openPlatformBookmarks(item: CollectionPlatformDTO) {
  const target = item.bookmarkUrl || (item.hosts[0] ? `https://${item.hosts[0]}` : ''); if (!target) return
  try {
    await assetryClient.openExternalUrl(target)
    emit('toast', item.id === 'x' ? '已打开 X 书签页，配合浏览器扩展可自动被动同步' : `已打开 ${item.label}，可使用浏览器扩展快捷键 ⌘⇧A 收集或导出书签文件导入`)
  } catch (e) { emit('toast', e instanceof Error ? e.message : '打开浏览器失败') }
}
async function runImport(fromPaste: boolean) {
  const text = fromPaste ? pasteContent.value.trim() : ''
  if (importing.value || props.libraryReadOnly || (fromPaste && !text)) return
  importing.value = true; importStatus.value = ''
  try {
    const req = { platformId: importPlatformId.value || undefined, extraTags: parseTagInput(importExtraTags.value) }
    const res = fromPaste ? await assetryClient.importBookmarksContent({ ...req, content: text }) : await assetryClient.pickAndImportBookmarks(req)
    if (!fromPaste && res.canceled) return
    importStatus.value = res.message
    if (res.imported > 0) { if (fromPaste) pasteContent.value = ''; emit('imported') }
    emit('toast', res.message)
  } catch (e) { const msg = e instanceof Error ? e.message : (fromPaste ? '导入收藏链接失败' : '导入收藏夹文件失败'); importStatus.value = msg; emit('toast', msg) }
  finally { importing.value = false }
}
</script>
<template>
  <dialog :ref="dlg.dialogRef" class="assetry-dialog platform-dialog" aria-labelledby="platform-dlg-title" closedby="any" @close="emit('close')" @pointerdown="dlg.outsideDown" @pointerup="dlg.outsideUp">
    <div class="pm-body scroller">
      <section v-for="grp in platformGroups" :key="grp.key" class="pm-section">
        <div v-if="!grp.removable" class="pm-head">
          <div><h1 id="platform-dlg-title">平台与收藏导入</h1><p class="pm-sub">启用的平台会自动同步给浏览器扩展：使用扩展剪藏或导入书签文件时，按域名自动归入对应平台收藏夹。</p></div>
        </div>
        <h2 class="pm-group-title">{{ grp.title }}</h2>
        <div v-if="grp.items.length" class="pm-grid">
          <div v-for="item in grp.items" :key="item.id" class="pm-card" :class="{ 'is-enabled': item.enabled }">
            <div class="pm-card-main"><strong>{{ item.label }}</strong><small>{{ item.hosts.join(' · ') }}</small></div>
            <div class="pm-card-actions">
              <button v-if="item.bookmarkUrl" type="button" class="icon-btn pm-mini-btn" :aria-label="`打开 ${item.label}${grp.removable ? '' : ' 收藏页'}`" :data-tooltip="`打开 ${item.label}${grp.removable ? '' : ' 收藏页'}`" @click="openPlatformBookmarks(item)"><IconSvg name="external" :size="14" /></button>
              <input type="checkbox" role="switch" :aria-label="`启用 ${item.label}`" :checked="item.enabled" :disabled="saving" @change="togglePlatform(item.id, ($event.target as HTMLInputElement).checked)" />
              <button v-if="grp.removable" type="button" class="icon-btn pm-mini-btn is-danger" :aria-label="`移除 ${item.label}`" data-tooltip="移除" :disabled="saving" @click="removeCustomPlatform(item)"><IconSvg name="close" :size="14" /></button>
            </div>
          </div>
        </div>
        <template v-if="grp.removable">
          <form class="pm-add-form" @submit.prevent="addCustomPlatform">
            <input v-model="customLabel" placeholder="平台名（如 小红书）" aria-label="自定义平台名称" />
            <input v-model="customHosts" placeholder="域名（逗号分隔，如 xiaohongshu.com）" aria-label="自定义平台域名" />
            <input v-model="customBookmarkUrl" placeholder="收藏页网址（可选）" aria-label="自定义平台收藏页网址" />
            <button type="submit" class="btn btn-subtle" :disabled="saving"><IconSvg name="plus" :size="14" />添加</button>
          </form>
          <p v-if="customError" class="pm-error">{{ customError }}</p>
        </template>
      </section>
      <section class="pm-section pm-import-box">
        <h2 class="pm-group-title">导入浏览器书签 / 收藏夹</h2>
        <div class="pm-import-controls">
          <label>目标平台<select v-model="importPlatformId" aria-label="导入目标平台"><option value="">全部已启用平台（按域名自动分流）</option><option v-for="p in enabledList" :key="p.id" :value="p.id">仅导入 {{ p.label }} ({{ p.hosts[0] }})</option></select></label>
          <label>附加标签（可选）<input v-model="importExtraTags" placeholder="例如 书签导入, 灵感" aria-label="导入附加标签" /></label>
        </div>
        <div class="pm-import-actions">
          <button type="button" class="btn btn-primary" :disabled="libraryReadOnly || importing" @click="runImport(false)"><IconSvg name="folder-open" :size="15" />{{ importing ? '导入中…' : '选择书签文件（HTML / JSON / TXT）' }}</button>
          <button type="button" class="btn btn-subtle" :disabled="libraryReadOnly || importing" @click="pasteOpen = !pasteOpen"><IconSvg name="note" :size="15" />{{ pasteOpen ? '收起粘贴框' : '粘贴链接或 JSON' }}</button>
        </div>
        <div v-if="pasteOpen" class="pm-paste-area">
          <textarea v-model="pasteContent" rows="4" placeholder="支持粘贴多行 https:// 链接、Markdown 链接 [标题](链接)、浏览器书签 HTML 片段或 JSON 数组…" aria-label="粘贴收藏链接或 JSON" />
          <div class="pm-paste-foot"><button type="button" class="btn btn-primary" :disabled="libraryReadOnly || importing || !pasteContent.trim()" @click="runImport(true)">立即导入粘贴内容</button></div>
        </div>
        <p v-if="importStatus" class="pm-status" role="status">{{ importStatus }}</p>
      </section>
    </div>
    <footer class="pm-foot"><button type="button" class="btn btn-subtle" @click="emit('close')">完成</button></footer>
  </dialog>
</template>
<style scoped>
.platform-dialog { width: min(640px, calc(100vw - 32px)); max-height: min(760px, calc(100dvh - 48px)); }
.pm-body { flex: 1; min-height: 0; overflow-y: auto; padding: 20px 24px; display: flex; flex-direction: column; gap: 20px; }
.pm-section { display: flex; flex-direction: column; gap: 12px; }
.pm-head h1 { margin: 0; font-size: var(--ds-text-title); font-weight: var(--ds-weight-semibold); }
.pm-sub { margin: 4px 0 0; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); line-height: 1.5; }
.pm-group-title { margin: 0; font-size: var(--ds-text-small); font-weight: var(--ds-weight-semibold); color: var(--ds-foreground-secondary); }
.pm-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 8px; }
.pm-card { display: flex; align-items: center; justify-content: space-between; gap: 8px; padding: 8px 12px; border-radius: var(--ds-radius-xl); background: var(--ds-surface-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); }
.pm-card.is-enabled { border-color: var(--ds-border-strong); background: var(--ds-background-elevated); }
.pm-card-main { min-width: 0; display: flex; flex-direction: column; gap: 2px; }
.pm-card-main strong { font-size: var(--ds-text-body); font-weight: var(--ds-weight-medium); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.pm-card-main small { color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.pm-card-actions { display: flex; align-items: center; gap: 8px; flex-shrink: 0; }
.pm-mini-btn { width: 28px; height: 28px; min-width: 28px; min-height: 28px; } .pm-mini-btn.is-danger:hover:not(:disabled) { background: var(--ds-danger-tint); color: var(--ds-danger-foreground); }
.pm-add-form { display: grid; grid-template-columns: minmax(110px, 1fr) minmax(150px, 1.4fr) minmax(130px, 1.1fr) auto; gap: 8px; align-items: center; }
.pm-add-form input, .pm-import-controls input, .pm-import-controls select { width: 100%; min-width: 0; height: 32px; padding: 0 12px; border: var(--ds-border-width) solid var(--ds-border-strong); border-radius: var(--ds-radius-md); background: var(--ds-background-primary); color: var(--ds-foreground-primary); font-size: var(--ds-text-mini); }
.pm-import-box { padding: 16px; border-radius: var(--ds-radius-2xl); background: var(--ds-surface-primary); }
.pm-import-controls { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; } .pm-import-controls label { display: flex; flex-direction: column; gap: 4px; font-size: var(--ds-text-mini); color: var(--ds-foreground-secondary); }
.pm-import-actions { display: flex; flex-wrap: wrap; gap: 8px; } .pm-paste-area { display: flex; flex-direction: column; gap: 8px; }
.pm-paste-area textarea { width: 100%; padding: 8px 12px; border: var(--ds-border-width) solid var(--ds-border-strong); border-radius: var(--ds-radius-md); background: var(--ds-background-primary); color: var(--ds-foreground-primary); font-size: var(--ds-text-mini); line-height: 1.5; resize: vertical; }
.pm-paste-foot, .pm-foot { display: flex; justify-content: flex-end; } .pm-foot { padding: 12px 24px 16px; border-top: var(--ds-border-width) solid var(--ds-border-subtle); }
.pm-error { margin: 0; color: var(--ds-danger-foreground); font-size: var(--ds-text-mini); } .pm-status { margin: 0; color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); }
@media (max-width: 600px) { .pm-grid, .pm-add-form, .pm-import-controls { grid-template-columns: 1fr; } }
</style>
