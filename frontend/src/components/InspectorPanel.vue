<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { CopyRefKind, ItemDetailDTO, ItemSummaryDTO, MountDTO, OpenAction } from '../types/ipc'
import { assetryClient } from '../api/client'
import { extractDomain, formatBytes, formatDateTime, kindDisplayLabel, previewImageUrl } from '../utils/format'
import { inspectorSectionHeight, type InspectorSectionOption } from '../utils/pluginSlot'
import IconSvg from './IconSvg.vue'
import PluginSlotHost from './PluginSlotHost.vue'
const props = defineProps<{
  item: ItemDetailDTO; tags: string[]; isReadOnly: boolean; loading: boolean; mounts: MountDTO[]; libraryReadOnly: boolean
  pluginSections?: InspectorSectionOption[]; suppressed?: boolean; pluginResizeHeights?: Record<string, number>
}>()
const emit = defineEmits<{
  close: []; 'update-meta': [payload: { itemId: string; title?: string; note?: string }]
  'toggle-tier': [payload: { itemId: string; tier: 'asset' | 'source' }]
  'add-tag': [payload: { itemId: string; tag: string }]; 'remove-tag': [payload: { itemId: string; tag: string }]
  'open-item': [payload: { itemId: string; action: OpenAction }]; 'copy-ref': [payload: { itemId: string; kind: CopyRefKind }]
  'delete-item': [itemId: string]; 'jump-to-item': [uid: string]
  'item-updated': [item: ItemDetailDTO]; toast: [message: string]
  'save-to-asset': [payload: { itemId: string; targetMountUid: string }]
}>()
const titleDraft = ref('')
const noteDraft = ref('')
const newTag = ref('')
const renameDraft = ref('')
const renameOpen = ref(false)
const busy = ref(false)
const showOcr = ref(false)
const activeMemberId = ref('')
const saveTarget = ref('')
/** 检查器插件区同时只展开一个（017 M2-B）：保存当前展开的区段 key。 */
const openSectionKey = ref('')
watch(() => props.item, (item) => { titleDraft.value = item.title; noteDraft.value = item.note; renameDraft.value = item.title; activeMemberId.value = item.id; renameOpen.value = false }, { immediate: true })
const writableMounts = computed(() => props.mounts.filter((mount) => mount.state === 'online' && mount.capability === 'read_write' && mount.kind !== 'system_collections'))
const activeMember = computed<ItemSummaryDTO>(() => props.item.members.find((member) => member.id === activeMemberId.value) ?? props.item)
const previewUrl = computed(() => previewImageUrl(activeMember.value))
function commitTitle() { if (!props.isReadOnly && titleDraft.value.trim() !== props.item.title.trim()) emit('update-meta', { itemId: props.item.id, title: titleDraft.value.trim() }) }
function commitNote() { if (!props.isReadOnly && noteDraft.value !== props.item.note) emit('update-meta', { itemId: props.item.id, note: noteDraft.value }) }
function submitTag() { const tag = newTag.value.trim().replace(/^#/, ''); if (tag && !props.isReadOnly) { emit('add-tag', { itemId: props.item.id, tag }); newTag.value = '' } }
async function rename() {
  if (!renameDraft.value.trim() || busy.value || props.isReadOnly) return
  busy.value = true
  try { emit('item-updated', await assetryClient.renameItem({ itemId: props.item.id, newName: renameDraft.value.trim() })); renameOpen.value = false; emit('toast', '文件已重命名') }
  catch (error) { emit('toast', error instanceof Error ? error.message : '重命名失败') }
  finally { busy.value = false }
}
async function retryOcr() {
  if (busy.value || props.isReadOnly) return
  busy.value = true
  try { await assetryClient.retryOCR(props.item.id); emit('toast', '已重新加入识别队列') }
  catch (error) { emit('toast', error instanceof Error ? error.message : '重试失败') }
  finally { busy.value = false }
}
async function relink() {
  if (busy.value || props.isReadOnly) return
  busy.value = true
  try { const updated = await assetryClient.relinkMissingFile(props.item.id); if (updated.id) { emit('item-updated', updated); emit('toast', '原文件已重新关联') } }
  catch (error) { emit('toast', error instanceof Error ? error.message : '重连失败') }
  finally { busy.value = false }
}
function submitSaveToAsset() {
  const target = saveTarget.value || writableMounts.value[0]?.uid
  if (target && !props.libraryReadOnly) emit('save-to-asset', { itemId: props.item.id, targetMountUid: target })
}
/** 血缘关系类型中文徽标（kind 为 derived_from / saved_from / promoted_from）。 */
function relationKindLabel(kind: string): string {
  return ({ derived_from: '衍生笔记', saved_from: '转存资产', promoted_from: '提炼资产' } as Record<string, string>)[kind] ?? '血缘'
}
</script>

<template>
  <aside class="inspector" aria-label="条目检查器">
    <header class="inspector-head"><h2>检查器</h2><div><button type="button" class="icon-btn" aria-label="Quick Look 预览" @click="emit('open-item', { itemId: item.id, action: 'quicklook' })"><IconSvg name="eye" /></button><button type="button" class="icon-btn" aria-label="关闭检查器" @click="emit('close')"><IconSvg name="close" /></button></div></header>
    <div class="inspector-body scroller">
      <button type="button" class="preview-box" aria-label="用 Quick Look 预览当前条目" @click="emit('open-item', { itemId: activeMember.id, action: 'quicklook' })"><img v-if="previewUrl" :src="previewUrl" :alt="activeMember.title" decoding="async" /><div v-else class="preview-fallback"><IconSvg :name="item.kind === 'video' ? 'video' : item.kind === 'audio' ? 'music' : 'file-text'" :size="28" /><span>{{ kindDisplayLabel(item.kind, item.ext) }}</span><small>{{ item.relativePath }}</small></div><span class="preview-hint">Quick Look</span></button>
      <div v-if="item.members.length > 1" class="member-strip" role="group" aria-label="切换组内图片"><button v-for="(member, index) in item.members" :key="member.id" type="button" :class="{ 'is-active': activeMember.id === member.id }" :aria-label="`查看第 ${index + 1} 项：${member.title}`" @click="activeMemberId = member.id"><img v-if="previewImageUrl(member)" :src="previewImageUrl(member)" :alt="member.title" decoding="async" /><IconSvg v-else name="file-text" /></button></div>
      <div v-if="item.space !== 'collection'" class="tier-row"><button type="button" class="tier-switch" :class="{ 'is-active': item.assetTier === 'asset' }" :disabled="isReadOnly" role="switch" :aria-checked="item.assetTier === 'asset'" @click="emit('toggle-tier', { itemId: item.id, tier: item.assetTier === 'asset' ? 'source' : 'asset' })"><span><IconSvg name="spark" />标为资产（精选）</span><span class="switch-track"><span /></span></button></div>
      <div v-else class="collection-save"><label for="collection-target">转存目标</label><select id="collection-target" v-model="saveTarget" :disabled="libraryReadOnly"><option value="" disabled>选择可写文件夹</option><option v-for="mount in writableMounts" :key="mount.uid" :value="mount.uid">{{ mount.name }}</option></select><button type="button" class="btn btn-subtle" :disabled="libraryReadOnly || !writableMounts.length" @click="submitSaveToAsset">转存为资产</button></div>
      <div class="field-group"><div class="field-label-row"><label :for="`title-${item.id}`">标题</label><button v-if="item.relativePath && item.space !== 'collection'" type="button" class="text-button" :disabled="isReadOnly" @click="renameOpen = !renameOpen">重命名文件</button></div><input :id="`title-${item.id}`" v-model="titleDraft" class="field-input" :readonly="isReadOnly" @blur="commitTitle" @keydown.enter.prevent="($event.target as HTMLInputElement).blur()" /><form v-if="renameOpen" class="rename-form" @submit.prevent="rename"><input v-model="renameDraft" class="field-input" aria-label="新文件名" required /><button type="submit" class="btn btn-subtle" :disabled="busy">确认</button></form></div>
      <div class="field-group"><label :for="`note-${item.id}`">备注</label><textarea :id="`note-${item.id}`" v-model="noteDraft" rows="3" class="field-input field-textarea scroller" :readonly="isReadOnly" placeholder="记下想法、用途或出处…" @blur="commitNote" @keydown.meta.enter.prevent="commitNote" @keydown.ctrl.enter.prevent="commitNote" /></div>
      <section class="field-group"><h3 class="field-label">标签</h3><div class="tag-list"><span v-for="tag in item.tags" :key="tag" class="tag-chip">#{{ tag }}<button type="button" :disabled="isReadOnly" :aria-label="`移除标签 ${tag}`" @click="emit('remove-tag', { itemId: item.id, tag })"><IconSvg name="close" :size="10" /></button></span><span v-if="!item.tags.length" class="muted-hint">未打标</span></div><form class="add-tag-form" @submit.prevent="submitTag"><input v-model="newTag" class="field-input" aria-label="添加标签" placeholder="标签，回车添加" :readonly="isReadOnly" /><button type="submit" class="btn btn-subtle" :disabled="isReadOnly || !newTag.trim()">添加</button></form></section>
      <section v-if="item.sourceLinks.length" class="field-group"><h3 class="field-label">来源</h3><button v-for="source in item.sourceLinks" :key="source.uid" type="button" class="source-link" :class="{ 'is-missing': source.missing }" :disabled="source.missing" :title="source.missing ? '目标已移入废纸篓或不可用' : undefined" @click="emit('jump-to-item', source.uid)"><IconSvg name="link" /><span class="rel-badge">{{ relationKindLabel(source.kind) }}</span><span>{{ source.title || source.uid }}</span></button></section>
      <section v-if="item.derivedLinks?.length" class="field-group"><h3 class="field-label">衍生与转存</h3><button v-for="link in item.derivedLinks" :key="link.uid" type="button" class="source-link" :class="{ 'is-missing': link.missing }" :disabled="link.missing" :title="link.missing ? '目标已移入废纸篓或不可用' : undefined" @click="emit('jump-to-item', link.uid)"><IconSvg name="link" /><span class="rel-badge">{{ relationKindLabel(link.kind) }}</span><span>{{ link.title || link.uid }}</span></button></section>
      <section v-if="item.postText" class="field-group"><h3 class="field-label">帖子正文<template v-if="item.postAuthor"> · {{ item.postAuthor }}</template></h3><p class="excerpt scroller">{{ item.postText }}</p></section>
      <section v-if="item.aiSummary" class="field-group"><h3 class="field-label">AI 概要</h3><p class="excerpt scroller">{{ item.aiSummary }}</p></section>
      <section v-if="item.kind === 'image'" class="field-group"><div class="field-label-row"><h3 class="field-label">识别文字</h3><button type="button" class="text-button" :disabled="isReadOnly || busy" @click="retryOcr">重新识别</button></div><button v-if="item.ocrText" type="button" class="collapse-btn" :aria-expanded="showOcr" @click="showOcr = !showOcr"><IconSvg :name="showOcr ? 'chevron-down' : 'chevron-right'" />{{ showOcr ? '收起' : `查看 ${item.ocrText.length} 字` }}</button><p v-if="showOcr" class="excerpt scroller">{{ item.ocrText }}</p><p v-else-if="!item.ocrText" class="muted-hint">{{ item.ocrStatus === 'failed' ? '识别失败，可重试' : item.ocrStatus === 'pending' || item.ocrStatus === 'processing' ? '正在等待识别' : '暂无识别文字' }}</p></section>
      <dl class="meta-grid"><template v-if="item.mountName"><dt>文件夹</dt><dd>{{ item.mountName }}</dd></template><dt>大小</dt><dd>{{ formatBytes(item.sizeBytes) }}</dd><template v-if="item.pixelWidth"><dt>尺寸</dt><dd>{{ item.pixelWidth }} × {{ item.pixelHeight }}</dd></template><template v-if="item.sourceUrl"><dt>出处</dt><dd :title="item.sourceUrl">{{ extractDomain(item.sourceUrl) }}</dd></template><dt>更新</dt><dd>{{ formatDateTime(item.updatedAt || item.createdAt) }}</dd></dl>
      <section v-for="section in pluginSections ?? []" :key="section.key" class="field-group plugin-section"><button type="button" class="plugin-section-head" :aria-expanded="openSectionKey === section.key" @click="openSectionKey = openSectionKey === section.key ? '' : section.key"><IconSvg :name="openSectionKey === section.key ? 'chevron-down' : 'chevron-right'" :size="12" /><span>{{ section.title }}</span><span class="plugin-section-owner">{{ section.pluginName }}</span></button><PluginSlotHost v-if="openSectionKey === section.key" :plugin-id="section.pluginId" :page-id="section.sectionId" :page="section.page" :item-id="item.id" :suppressed="suppressed" :height="inspectorSectionHeight(section, pluginResizeHeights?.[section.key])" /></section>
      <button v-if="item.missing" type="button" class="btn btn-subtle relink-btn" :disabled="isReadOnly" @click="relink"><IconSvg name="relink" />重新关联缺失文件</button>
      <div class="action-grid"><button type="button" class="btn btn-subtle" @click="emit('open-item', { itemId: item.id, action: 'default' })"><IconSvg name="external" />打开</button><button type="button" class="btn btn-subtle" :disabled="!item.localFilePath" @click="emit('open-item', { itemId: item.id, action: 'reveal' })"><IconSvg name="finder" />访达</button><button type="button" class="btn btn-subtle" @click="emit('copy-ref', { itemId: item.id, kind: 'path' })"><IconSvg name="copy" />复制路径</button><button type="button" class="btn btn-subtle" @click="emit('copy-ref', { itemId: item.id, kind: 'markdown' })"><IconSvg name="link" />复制链接</button></div>
      <button type="button" class="trash-full-btn" :disabled="isReadOnly" @click="emit('delete-item', item.id)"><IconSvg name="trash" />移入废纸篓</button>
      <span v-if="isReadOnly" class="readonly-note"><IconSvg name="lock" :size="12" />当前库或目录为只读，编辑操作已停用</span>
      <span v-if="loading" class="loading-tip">正在同步详情…</span>
    </div>
  </aside>
</template>

<style scoped>
.inspector { width: var(--inspector-w); flex: 0 0 var(--inspector-w); height: 100%; background: var(--sidebar-bg); border-left: 1px solid var(--line); display: flex; flex-direction: column; min-height: 0; }.inspector-head { height: var(--topbar-h); padding: 0 12px 0 20px; display: flex; align-items: center; justify-content: space-between; flex-shrink: 0; -webkit-app-region: drag; }.inspector-head > div { display: flex; }.inspector-head h2 { margin: 0; font-size: 13px; color: var(--muted); }.inspector-body { flex: 1; overflow-y: auto; min-height: 0; padding: 16px 16px 32px; display: flex; flex-direction: column; gap: 20px; }.preview-box { position: relative; min-height: 136px; max-height: 260px; border: 1px solid var(--line); background: var(--soft); border-radius: 12px; overflow: hidden; display: grid; place-items: center; }.preview-box img { width: 100%; max-height: 260px; object-fit: contain; }.preview-fallback { display: flex; flex-direction: column; gap: 8px; align-items: center; padding: 20px; color: var(--accent); }.preview-fallback span { font-size: 12px; color: var(--ink); }.preview-fallback small { max-width: 100%; overflow: hidden; text-overflow: ellipsis; color: var(--muted); }.preview-hint { position: absolute; bottom: 8px; right: 8px; background: #292923dd; color: white; font-size: 9px; padding: 4px 8px; border-radius: 4px; opacity: 0; }.preview-box:hover .preview-hint, .preview-box:focus-visible .preview-hint { opacity: 1; }.member-strip { display: flex; gap: 4px; flex-wrap: wrap; }.member-strip button { width: 40px; height: 40px; border-radius: 8px; overflow: hidden; border: 1px solid var(--line); background: var(--soft); display: grid; place-items: center; color: var(--accent); transition: border-color 120ms var(--ease-out); }.member-strip button:hover { border-color: var(--light-muted); }.member-strip button.is-active { border: 2px solid var(--accent); }.member-strip img { width: 100%; height: 100%; object-fit: cover; }.tier-switch { width: 100%; display: flex; align-items: center; justify-content: space-between; padding: 8px 12px; border: 1px solid var(--line); border-radius: 12px; background: var(--surface); font-size: 12px; }.tier-switch > span:first-child { display: flex; align-items: center; gap: 8px; }.tier-switch.is-active { color: var(--accent); border-color: var(--accent); background: var(--accent-soft); }.switch-track { width: 32px; height: 20px; padding: 3px; border-radius: 9999px; background: var(--line); }.switch-track span { display: block; width: 14px; height: 14px; background: var(--surface); border-radius: 50%; }.is-active .switch-track { background: var(--accent); }.is-active .switch-track span { transform: translateX(12px); }.field-group { display: flex; flex-direction: column; gap: 8px; }.field-group label, .field-label { font-size: 11px; font-weight: 550; color: var(--muted); margin: 0; }.field-label-row { display: flex; align-items: center; justify-content: space-between; gap: 8px; }.field-input { width: 100%; min-width: 0; border: 1px solid var(--line); border-radius: 8px; background: var(--surface); padding: 8px; font-size: 12px; color: var(--ink); }.field-input:focus { border-color: var(--accent); outline: 2px solid var(--accent-ring); }.field-textarea { resize: vertical; min-height: 80px; line-height: 1.6; text-wrap: pretty; }.tag-list { display: flex; flex-wrap: wrap; gap: 4px; }.tag-chip { display: inline-flex; align-items: center; gap: 4px; border: 1px solid var(--line); background: var(--surface); border-radius: 9999px; padding: 4px 8px; font-size: 10px; }.tag-chip button { width: 20px; height: 20px; display: grid; place-items: center; color: var(--muted); }.add-tag-form, .rename-form { display: flex; gap: 4px; }.text-button { color: var(--accent); font-size: 10px; padding: 4px; }.source-link { display: flex; align-items: center; gap: 8px; padding: 8px; border: 1px solid var(--line); border-radius: 8px; background: var(--surface); text-align: left; }.source-link span { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: 11px; }.source-link small { color: var(--muted); }.rel-badge { flex: none; padding: 2px 6px; border-radius: 9999px; background: var(--accent-soft); color: var(--accent); font-size: 10px; font-weight: 550; }.source-link.is-missing { opacity: .45; cursor: not-allowed; }.source-link.is-missing span:not(.rel-badge) { text-decoration: line-through; }.excerpt { margin: 0; max-height: 160px; overflow-y: auto; padding: 12px; border-radius: 8px; background: var(--surface); border: 1px solid var(--line-subtle); font-size: 12px; line-height: 1.7; white-space: pre-wrap; text-wrap: pretty; }.collapse-btn { display: flex; gap: 4px; align-items: center; font-size: 11px; color: var(--muted); }.meta-grid { display: grid; grid-template-columns: 52px minmax(0, 1fr); gap: 8px; margin: 0; padding-top: 16px; border-top: 1px solid var(--line); font-size: 11px; font-variant-numeric: tabular-nums; }.meta-grid dt { color: var(--muted); }.meta-grid dd { margin: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }.action-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 4px; }.action-grid .btn { padding: 0 8px; font-size: 11px; }.trash-full-btn { display: flex; justify-content: center; align-items: center; gap: 8px; min-height: 32px; border: 1px solid var(--danger-border); background: var(--danger-bg); color: var(--danger); border-radius: 8px; font-size: 11px; }.readonly-note { display: flex; align-items: center; justify-content: center; gap: 4px; color: var(--muted); font-size: 10px; text-align: center; }.muted-hint, .loading-tip { font-size: 10px; color: var(--muted); }.collection-save { display: grid; grid-template-columns: 1fr auto; gap: 8px; }.collection-save label { grid-column: 1 / 3; font-size: 11px; color: var(--muted); }.collection-save select { min-width: 0; background: var(--surface); border: 1px solid var(--line); border-radius: 8px; padding: 0 8px; }.collection-save .btn { font-size: 11px; }.plugin-section-head { display: flex; align-items: center; gap: 6px; width: 100%; padding: 8px; border: 1px solid var(--line); border-radius: 8px; background: var(--surface); color: var(--ink); font-size: 11px; font-weight: 550; text-align: left; }.plugin-section-head:hover { border-color: var(--accent); }.plugin-section-owner { margin-left: auto; color: var(--muted); font-size: 9px; font-weight: 400; }.relink-btn { border-color: var(--warn-border); color: var(--warn); }
@media (prefers-reduced-motion: no-preference) { .switch-track span { transition: transform 150ms var(--ease-out-strong); } }
</style>
