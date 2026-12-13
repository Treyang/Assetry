<script setup lang="ts">
import { computed, defineComponent, h, ref, watch } from 'vue'
import type { CopyRefKind, ItemDetailDTO, ItemSummaryDTO, MountDTO, OpenAction } from '../types/ipc'
import { assetryClient, isDesktopConnected } from '../api/client'
import { copyToClipboard, extractDomain, formatBytes, formatDateTime, isEpubExt, isFontExt, kindDisplayLabel, kindPlaceholderIcon, previewImageUrl } from '../utils/format'
import { decodeAudioPeaks } from '../utils/waveform'
import { inspectorSectionHeight, type InspectorSectionOption } from '../utils/pluginSlot'
import { blurHashToDataUrl, isValidBlurHash } from '../utils/blurhash'
import IconSvg from './IconSvg.vue'
import PluginSlotHost from './PluginSlotHost.vue'
import AIActionPanel from './AIActionPanel.vue'
import CopyMorphButton from './CopyMorphButton.vue'
import SimilarItemsSection from './SimilarItemsSection.vue'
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
  'derived-created': [item: ItemDetailDTO]
}>()
const titleDraft = ref('')
const noteDraft = ref('')
const newTag = ref('')
const renameDraft = ref('')
const renameOpen = ref(false)
const busy = ref(false)
const showOcr = ref(false)
const showSummary = ref(true)
const activeMemberId = ref('')
const saveTarget = ref('')
/** 检查器插件区同时只展开一个；插件原生槽继续服从模态抑制。 */
const openSectionKey = ref('')
watch(() => props.item, (item) => { titleDraft.value = item.title; noteDraft.value = item.note; renameDraft.value = item.title; activeMemberId.value = item.id; renameOpen.value = false; showOcr.value = false; showSummary.value = true }, { immediate: true })
const writableMounts = computed(() => props.mounts.filter((mount) => mount.state === 'online' && mount.capability === 'read_write' && mount.kind !== 'system_collections'))
const activeMember = computed<ItemSummaryDTO>(() => props.item.members.find((member) => member.id === activeMemberId.value) ?? props.item)
const activeMemberIndex = computed(() => Math.max(0, props.item.members.findIndex((member) => member.id === activeMember.value.id)))
const previewTextExcerpt = computed(() => {
  const m = activeMember.value
  const text = m.previewText || (m.id === props.item.id ? (props.item.postText || props.item.note) : '')
  if ((m.kind === 'text' || m.kind === 'code' || m.kind === 'note') && text) {
    return text.trim()
  }
  return ''
})
const previewUrl = computed(() => {
  // 020：字体/电子书外观缩略图只是系统图标，文本/笔记优先用原生深浅自适应文字节选卡，避免深色下刺眼白纸缩略图。
  if (previewTextExcerpt.value) return ''
  if (isFontExt(activeMember.value.ext) || isEpubExt(activeMember.value.ext)) return ''
  return previewImageUrl(activeMember.value)
})
/** 020 音频：打开条目即解码真实波形（与画廊悬停同源、按地址缓存）。 */
const audioPeaks = ref<number[]>([])
watch(() => activeMember.value, (member) => {
  audioPeaks.value = []
  if (member.kind !== 'audio' || !member.mediaUrl) return
  void decodeAudioPeaks(member.mediaUrl, 40).then((peaks) => { if (activeMember.value.id === member.id) audioPeaks.value = peaks })
}, { immediate: true })
const palette = computed(() => [...new Set((activeMember.value.dominantColors?.length ? activeMember.value.dominantColors : props.item.dominantColors ?? []).filter((color) => /^#[0-9a-f]{6}$/i.test(color)))].slice(0, 5))
function selectMember(offset: number) {
  if (props.item.members.length < 2) return
  const index = (activeMemberIndex.value + offset + props.item.members.length) % props.item.members.length
  activeMemberId.value = props.item.members[index].id
}
/** 检查器预览图：原生加载直出 + BlurHash 垫底 + 加载失败隐藏（回落空白底，不露破图）。
 * 此前复用画廊 useHeldImage 且预览栈靠网格 height:100% 撑高，在 WKWebView 下高度塌陷、图片不可见（020 已改预览栈绝对定位填满，见样式）；直出免去 decode 等待。 */
const HeldInspectorImage = defineComponent({
  name: 'HeldInspectorImage',
  props: { member: { type: Object as () => ItemSummaryDTO, required: true } },
  setup(imageProps) {
    const broken = ref(false)
    watch(() => imageProps.member.id, () => { broken.value = false })
    return () => {
      const hash = imageProps.member.blurhash?.trim()
      let placeholder = ''
      if (hash && isValidBlurHash(hash)) { try { placeholder = blurHashToDataUrl(hash) } catch { placeholder = '' } }
      const src = previewImageUrl(imageProps.member)
      return h('div', { class: 'preview-image-stack' }, [
        ...(placeholder ? [h('img', { class: 'preview-blurhash', src: placeholder, alt: '', 'aria-hidden': 'true' })] : []),
        ...(broken.value || !src ? [] : [h('img', { class: 'preview-image', src, alt: imageProps.member.title, decoding: 'async', width: imageProps.member.pixelWidth || undefined, height: imageProps.member.pixelHeight || undefined, onError: () => { broken.value = true } })]),
      ])
    }
  },
})
function commitTitle() { if (!props.isReadOnly && titleDraft.value.trim() !== props.item.title.trim()) emit('update-meta', { itemId: props.item.id, title: titleDraft.value.trim() }) }
function commitNote() { if (!props.isReadOnly && noteDraft.value !== props.item.note) emit('update-meta', { itemId: props.item.id, note: noteDraft.value }) }
function submitTag() {
  if (props.isReadOnly) return
  const tags = newTag.value.split(/[,，\s]+/).map((part) => part.trim().replace(/^#/, '')).filter(Boolean)
  if (!tags.length) return
  for (const tag of [...new Set(tags)]) emit('add-tag', { itemId: props.item.id, tag })
  newTag.value = ''
}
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
  try { await assetryClient.retryOCR(props.item.id); emit('toast', '已重新开始识别') }
  catch (error) { emit('toast', error instanceof Error ? error.message : '重试失败') }
  finally { busy.value = false }
}
async function relink() {
  if (busy.value || props.isReadOnly) return
  busy.value = true
  try { const updated = await assetryClient.relinkMissingFile(props.item.id); if (updated.id) { emit('item-updated', updated); emit('toast', '已重新关联文件') } }
  catch (error) { emit('toast', error instanceof Error ? error.message : '关联失败') }
  finally { busy.value = false }
}
function submitSaveToAsset() {
  const target = saveTarget.value || writableMounts.value[0]?.uid
  if (target && !props.libraryReadOnly) emit('save-to-asset', { itemId: props.item.id, targetMountUid: target })
}
/** 复制成功只在按钮内就地变形，不弹成功 Toast；失败才回报错误。 */
async function copyRefValue(kind: CopyRefKind): Promise<boolean> {
  try {
    const result = await assetryClient.copyRef({ itemId: props.item.id, kind })
    if (!isDesktopConnected() && result.text && !await copyToClipboard(result.text)) throw new Error('剪贴板写入失败')
    return true
  } catch (error) {
    emit('toast', error instanceof Error ? error.message : '复制引用失败')
    return false
  }
}
function relationKindLabel(kind: string): string {
  return ({ derived_from: '衍生笔记', saved_from: '转存资产', promoted_from: '提炼资产' } as Record<string, string>)[kind] ?? '关联'
}
async function copyHexColor(hex: string) {
  const value = hex.toUpperCase()
  const ok = await copyToClipboard(value)
  emit('toast', ok ? `已复制色值 ${value}` : '复制色值失败')
}
</script>

<template>
  <aside class="inspector" aria-label="条目检查器">
    <header class="inspector-head">
      <h2 class="inspector-title">详情</h2>
      <div class="inspector-head-actions" role="toolbar" aria-label="条目快捷操作">
        <button v-if="item.space !== 'collection'" type="button" class="icon-btn head-action" :class="{ 'is-active': item.assetTier === 'asset' }" :disabled="isReadOnly" :aria-pressed="item.assetTier === 'asset'" :title="item.assetTier === 'asset' ? '取消精选' : '标为精选'" :aria-label="item.assetTier === 'asset' ? '取消精选' : '标为精选'" @click="emit('toggle-tier', { itemId: item.id, tier: item.assetTier === 'asset' ? 'source' : 'asset' })"><IconSvg name="spark" :size="16" /></button>
        <button type="button" class="icon-btn head-action" title="默认 App 打开" aria-label="默认 App 打开" @click="emit('open-item', { itemId: item.id, action: 'default' })"><IconSvg name="external" :size="16" /></button>
        <button type="button" class="icon-btn head-action" title="快速预览" aria-label="快速预览" @click="emit('open-item', { itemId: activeMember.id, action: 'quicklook' })"><IconSvg name="eye" :size="16" /></button>
        <button type="button" class="icon-btn head-action" :disabled="!item.localFilePath" title="在访达中显示" aria-label="在访达中显示" @click="emit('open-item', { itemId: item.id, action: 'reveal' })"><IconSvg name="finder" :size="16" /></button>
        <CopyMorphButton label="复制路径" icon="copy" :icon-size="16" icon-only button-class="icon-btn head-action" :action="() => copyRefValue('path')" />
        <CopyMorphButton label="复制 Markdown 链接" icon="link" :icon-size="16" icon-only button-class="icon-btn head-action" :action="() => copyRefValue('markdown')" />
        <button type="button" class="icon-btn head-action is-danger" :disabled="isReadOnly" title="移入废纸篓" aria-label="移入废纸篓" @click="emit('delete-item', item.id)"><IconSvg name="trash" :size="16" /></button>
        <span class="head-divider" aria-hidden="true" />
        <button type="button" class="icon-btn head-action" title="关闭检查器" aria-label="关闭检查器" @click="emit('close')"><IconSvg name="close" :size="16" /></button>
      </div>
    </header>
    <div class="inspector-body scroller" data-scroll-fade>
      <section class="preview-section" :class="{ 'has-multiple': item.members.length > 1 }" aria-label="条目预览">
        <button type="button" class="preview-box" aria-label="快速预览当前条目" @click="emit('open-item', { itemId: activeMember.id, action: 'quicklook' })"><HeldInspectorImage v-if="previewUrl && !activeMember.hoverHtmlUrl" :member="activeMember" /><iframe v-else-if="activeMember.hoverHtmlUrl" class="preview-html" :src="activeMember.hoverHtmlUrl" sandbox="allow-scripts" loading="lazy" referrerpolicy="no-referrer" tabindex="-1" aria-hidden="true" /><div v-else-if="previewTextExcerpt" class="preview-text-excerpt"><p>{{ previewTextExcerpt }}</p></div><div v-else class="preview-fallback"><IconSvg :name="kindPlaceholderIcon(item.kind, item.ext)" :size="28" /><span>{{ kindDisplayLabel(item.kind, item.ext) }}</span><small>{{ item.relativePath }}</small></div><span class="preview-hint">快速预览</span></button>
        <div v-if="activeMember.kind === 'audio'" class="audio-preview"><div v-if="audioPeaks.length" class="waveform-bars" aria-hidden="true"><span v-for="(peak, audioPeakIndex) in audioPeaks" :key="audioPeakIndex" :style="{ height: `${Math.max(8, Math.round(peak * 100))}%` }" /></div><audio v-if="activeMember.mediaUrl" controls preload="none" :src="activeMember.mediaUrl" aria-label="音频播放器" /></div>
        <div v-if="item.members.length > 1" class="member-switcher"><button type="button" class="icon-btn" aria-label="上一项" @click="selectMember(-1)"><IconSvg name="chevron-left" /></button><span class="member-position">{{ activeMemberIndex + 1 }} / {{ item.members.length }}</span><button type="button" class="icon-btn" aria-label="下一项" @click="selectMember(1)"><IconSvg name="chevron-right" /></button></div>
        <div v-if="item.members.length > 1" class="member-strip" role="group" aria-label="切换组内图片"><button v-for="(member, index) in item.members" :key="member.id" type="button" :class="{ 'is-active': activeMember.id === member.id }" :aria-label="`查看第 ${index + 1} 项：${member.title}`" :aria-pressed="activeMember.id === member.id" @click="activeMemberId = member.id"><img v-if="previewImageUrl(member)" :src="previewImageUrl(member)" :alt="member.title" decoding="async" /><IconSvg v-else name="file-text" /></button></div>
      </section>
      <button v-if="item.missing" type="button" class="btn btn-subtle relink-btn" :disabled="isReadOnly" @click="relink"><IconSvg name="relink" />重新关联缺失文件</button>
      <section v-if="item.space === 'collection'" class="inspector-section collection-save"><div class="collection-save-controls"><select v-model="saveTarget" aria-label="转存目标" :disabled="libraryReadOnly"><option value="" disabled>转存到文件夹…</option><option v-for="mount in writableMounts" :key="mount.uid" :value="mount.uid">{{ mount.name }}</option></select><button type="button" class="btn btn-subtle" :disabled="libraryReadOnly || !writableMounts.length" @click="submitSaveToAsset">转存</button></div></section>
      <section class="inspector-section inspector-fields"><div class="field-group"><div class="field-label-row"><label :for="`title-${item.id}`">标题</label><button v-if="item.relativePath && item.space !== 'collection'" type="button" class="text-button intent-action" :disabled="isReadOnly" @click="renameOpen = !renameOpen">重命名</button></div><input :id="`title-${item.id}`" v-model="titleDraft" class="field-input" :readonly="isReadOnly" @blur="commitTitle" @keydown.enter.prevent="($event.target as HTMLInputElement).blur()" /><form v-if="renameOpen" class="rename-form" @submit.prevent="rename"><input v-model="renameDraft" class="field-input" aria-label="新文件名" required /><button type="submit" class="btn btn-subtle" :disabled="busy">确认</button></form></div><div class="field-group"><label :for="`note-${item.id}`">备注</label><textarea :id="`note-${item.id}`" v-model="noteDraft" rows="2" class="field-input field-textarea scroller" :readonly="isReadOnly" @blur="commitNote" @keydown.meta.enter.prevent="commitNote" @keydown.ctrl.enter.prevent="commitNote" /></div></section>
      <section class="inspector-section"><div class="field-label-row"><h3 class="section-title">标签</h3><span v-if="item.tags.length" class="section-count">{{ item.tags.length }}</span></div><div v-if="item.tags.length" class="tag-list"><span v-for="tag in item.tags" :key="tag" class="tag-chip">#{{ tag }}<button type="button" class="tag-remove" :disabled="isReadOnly" :aria-label="`移除标签 ${tag}`" @click="emit('remove-tag', { itemId: item.id, tag })"><IconSvg name="close" :size="14" /></button></span></div><form class="add-tag-form" @submit.prevent="submitTag"><input v-model="newTag" class="field-input" aria-label="添加标签" placeholder="输入标签，回车添加" :readonly="isReadOnly" /><button type="submit" class="icon-btn tag-add-btn" :disabled="isReadOnly || !newTag.trim()" title="添加标签" aria-label="添加标签"><IconSvg name="plus" :size="16" /></button></form></section>
      <section v-if="palette.length" class="inspector-section palette-section"><div class="field-label-row"><h3 class="section-title">主色</h3><div class="palette-row"><button v-for="color in palette" :key="color" type="button" class="palette-swatch" :style="{ backgroundColor: color }" :title="`点击复制 ${color.toUpperCase()}`" :aria-label="`复制色值 ${color.toUpperCase()}`" @click="copyHexColor(color)" /></div></div></section>
      <section v-if="item.sourceLinks.length || item.derivedLinks?.length" class="inspector-section lineage-section"><h3 class="section-title">关联条目</h3><button v-for="source in item.sourceLinks" :key="`source-${source.uid}`" type="button" class="source-link" :class="{ 'is-missing': source.missing }" :disabled="source.missing" :title="source.missing ? '目标已删除或不可用' : undefined" @click="emit('jump-to-item', source.uid)"><IconSvg name="link" :size="16" /><span class="rel-badge">{{ relationKindLabel(source.kind) }}</span><span>{{ source.title || source.uid }}</span></button><button v-for="link in item.derivedLinks ?? []" :key="`derived-${link.uid}`" type="button" class="source-link" :class="{ 'is-missing': link.missing }" :disabled="link.missing" :title="link.missing ? '目标已删除或不可用' : undefined" @click="emit('jump-to-item', link.uid)"><IconSvg name="link" :size="16" /><span class="rel-badge">{{ relationKindLabel(link.kind) }}</span><span>{{ link.title || link.uid }}</span></button></section>
      <section v-if="item.postText" class="inspector-section"><h3 class="section-title">帖子正文<template v-if="item.postAuthor"> · {{ item.postAuthor }}</template></h3><p class="excerpt scroller">{{ item.postText }}</p></section>
      <section v-if="item.aiSummary" class="inspector-section collapsible-section"><button type="button" class="collapse-btn" :aria-expanded="showSummary" @click="showSummary = !showSummary"><IconSvg :name="showSummary ? 'chevron-down' : 'chevron-right'" :size="16" /><span>AI 概要</span></button><p v-if="showSummary" class="excerpt scroller">{{ item.aiSummary }}</p></section>
      <section class="inspector-section ai-action-section"><AIActionPanel :item="item" :mounts="mounts" :library-read-only="libraryReadOnly" :read-only="isReadOnly" compact @toast="emit('toast', $event)" @item-updated="emit('item-updated', $event)" @derived-created="emit('derived-created', $event)" /></section>
      <section v-if="item.kind === 'image'" class="inspector-section collapsible-section"><div class="field-label-row"><button type="button" class="collapse-btn" :aria-expanded="showOcr" :disabled="!item.ocrText" @click="showOcr = !showOcr"><IconSvg :name="showOcr ? 'chevron-down' : 'chevron-right'" :size="16" /><span>识别文字</span><small v-if="item.ocrText">{{ item.ocrText.length }} 字</small></button><button type="button" class="text-button intent-action" :disabled="isReadOnly || busy" @click="retryOcr">重新识别</button></div><p v-if="showOcr && item.ocrText" class="excerpt scroller">{{ item.ocrText }}</p><p v-else-if="!item.ocrText" class="muted-hint">{{ item.ocrStatus === 'failed' ? '识别失败' : item.ocrStatus === 'pending' || item.ocrStatus === 'processing' ? '识别中' : '暂无文字' }}</p></section>
      <section class="inspector-section metadata-section"><h3 class="section-title">文件信息</h3><dl class="meta-grid"><template v-if="item.mountName"><dt>文件夹</dt><dd>{{ item.mountName }}</dd></template><dt>大小</dt><dd>{{ formatBytes(item.sizeBytes) }}</dd><template v-if="item.pixelWidth"><dt>尺寸</dt><dd>{{ item.pixelWidth }} × {{ item.pixelHeight }}</dd></template><template v-if="item.sourceUrl"><dt>出处</dt><dd :title="item.sourceUrl">{{ extractDomain(item.sourceUrl) }}</dd></template><dt>更新</dt><dd>{{ formatDateTime(item.updatedAt || item.createdAt) }}</dd></dl></section>
      <section class="inspector-section similar-section-wrap"><SimilarItemsSection :item-id="item.id" @select="emit('jump-to-item', $event)" /></section>
      <section v-for="section in pluginSections ?? []" :key="section.key" class="inspector-section plugin-section"><button type="button" class="plugin-section-head" :aria-expanded="openSectionKey === section.key" @click="openSectionKey = openSectionKey === section.key ? '' : section.key"><IconSvg :name="openSectionKey === section.key ? 'chevron-down' : 'chevron-right'" :size="16" /><span>{{ section.title }}</span><span class="plugin-section-owner">{{ section.pluginName }}</span></button><PluginSlotHost v-if="openSectionKey === section.key" :plugin-id="section.pluginId" :page-id="section.sectionId" :page="section.page" :item-id="item.id" :suppressed="suppressed" :height="inspectorSectionHeight(section, pluginResizeHeights?.[section.key])" /></section>
      <span v-if="isReadOnly" class="readonly-note"><IconSvg name="lock" :size="14" />只读条目</span>
      <span v-if="loading" class="loading-tip" role="status">加载中…</span>
    </div>
  </aside>
</template>

<style scoped>
.inspector { container-type: inline-size; width: 100%; min-width: 0; height: 100%; background: var(--ds-background-secondary); display: flex; flex-direction: column; min-height: 0; }
.inspector-head { height: var(--window-header-height, 48px); padding: 0 8px 0 12px; display: flex; align-items: center; gap: 6px; flex-shrink: 0; border-bottom: var(--ds-border-width) solid var(--ds-border-subtle); user-select: none; -webkit-app-region: drag; }
.inspector-title { margin: 0; font-size: var(--ds-text-small); font-weight: var(--ds-weight-semibold); color: var(--ds-foreground-secondary); white-space: nowrap; flex-shrink: 0; }
.inspector-head-actions { display: flex; align-items: center; gap: 2px; margin-left: auto; min-width: 0; }
.head-action { width: 28px; height: 28px; min-width: 28px; min-height: 28px; border-radius: var(--ds-radius-md); color: var(--ds-foreground-secondary); flex-shrink: 0; }
.head-action.is-danger:hover:not(:disabled) { background: var(--ds-danger-tint); color: var(--ds-danger-foreground); }
.head-divider { width: 1px; height: 14px; margin: 0 3px; background: var(--ds-border-subtle); flex-shrink: 0; }
@container (max-width: 286px) {
  .inspector-title { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); }
  .inspector-head-actions { width: 100%; margin-left: 0; }
  .head-divider { margin-left: auto; }
}
.inspector-body { flex: 1; overflow-y: auto; min-height: 0; padding: 12px 16px 20px; display: flex; flex-direction: column; gap: 16px; }
.preview-section { flex: none; display: flex; flex-direction: column; gap: var(--ds-space-xs); container-type: inline-size; }
.preview-box { position: relative; width: 100%; height: 172px; border: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-background-elevated); border-radius: var(--ds-radius-xl); overflow: hidden; display: grid; place-items: center; }
.preview-text-excerpt { width: 100%; height: 100%; padding: 12px 14px; text-align: left; overflow: hidden; display: flex; align-items: flex-start; }
.preview-text-excerpt p { margin: 0; width: 100%; color: var(--ds-foreground-primary); font-size: var(--ds-text-mini); line-height: 1.65; white-space: pre-wrap; word-break: break-word; display: -webkit-box; -webkit-line-clamp: 7; -webkit-box-orient: vertical; overflow: hidden; -webkit-mask-image: linear-gradient(to bottom, #000 calc(100% - 24px), transparent); mask-image: linear-gradient(to bottom, #000 calc(100% - 24px), transparent); }
.preview-image-stack { position: absolute; inset: 0; }
.preview-html { position: absolute; inset: 0; width: 100%; height: 100%; border: 0; pointer-events: none; background: transparent; }
.audio-preview { display: flex; flex-direction: column; gap: var(--ds-space-sm); padding: var(--ds-space-md); border-radius: var(--ds-radius-xl); background: var(--ds-background-primary); }
.audio-preview audio { width: 100%; height: 32px; }
.waveform-bars { height: 40px; display: flex; align-items: center; gap: 4px; }
.waveform-bars span { flex: 1; min-height: 8%; border-radius: var(--ds-radius-full); background: var(--ds-accent); }
:deep(.preview-image), :deep(.preview-blurhash) { position: absolute; inset: 0; width: 100%; height: 100%; object-fit: contain; }
:deep(.preview-image) { z-index: 1; }
:deep(.preview-blurhash) { object-fit: cover; filter: blur(12px); transform: scale(1.12); }
.preview-fallback { display: flex; flex-direction: column; gap: 8px; align-items: center; padding: 16px; color: var(--ds-accent); min-width: 0; }
.preview-fallback span { font-size: var(--ds-text-small); color: var(--ds-foreground-primary); }
.preview-fallback small { max-width: 100%; overflow: hidden; text-overflow: ellipsis; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); }
.preview-hint { position: absolute; bottom: 8px; right: 8px; z-index: 2; background: var(--ds-media-background); color: var(--ds-media-foreground-primary); font-size: var(--ds-text-micro); padding: var(--ds-space-xs) var(--ds-space-sm); border-radius: var(--ds-radius-md); opacity: 0; transition: opacity var(--ds-duration-fast); }
.preview-box:hover .preview-hint, .preview-box:focus-visible .preview-hint { opacity: 1; }
.member-switcher { display: flex; flex-shrink: 0; justify-content: center; align-items: center; gap: var(--ds-space-xs); }
.member-position { min-width: 40px; font-size: var(--ds-text-mini); font-variant-numeric: tabular-nums; color: var(--ds-foreground-secondary); text-align: center; }
.member-strip { display: flex; gap: var(--ds-space-xs); overflow-x: auto; padding: 2px; }
.member-strip button { width: 36px; height: 36px; flex: none; border-radius: var(--ds-radius-md); overflow: hidden; border: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-surface-primary); display: grid; place-items: center; color: var(--ds-accent); transition: border-color var(--ds-duration-fast) var(--ds-easing-standard); }
.member-strip button.is-active { border-color: var(--ds-accent); outline: 1px solid var(--ds-accent); }
.member-strip img { width: 100%; height: 100%; object-fit: cover; }
/* 紧凑无套框分组：组内 6px 紧贴、组间 16px 清晰呼吸，核心操作已收口至顶部并行图标条 */
.inspector-section { display: flex; flex-direction: column; gap: 6px; }
.section-title, .field-group label { margin: 0; font-size: var(--ds-text-mini); font-weight: var(--ds-weight-semibold); color: var(--ds-foreground-secondary); line-height: 16px; }
.section-count { font-size: var(--ds-text-micro); color: var(--ds-foreground-tertiary); font-variant-numeric: tabular-nums; }
.collection-save-controls { display: grid; grid-template-columns: minmax(0, 1fr) auto; gap: var(--ds-space-sm); }
.collection-save select { min-width: 0; height: 32px; background: var(--ds-background-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-md); padding: 0 var(--ds-space-sm); color: var(--ds-foreground-primary); font-size: var(--ds-text-mini); }
.collection-save .btn { min-height: 32px; height: 32px; font-size: var(--ds-text-mini); padding: 0 12px; }
.inspector-fields { gap: 10px; }
.field-group { display: flex; flex-direction: column; gap: 4px; }
.field-label-row { display: flex; align-items: center; justify-content: space-between; gap: var(--ds-space-sm); min-height: 20px; }
.intent-action { opacity: 0; transition: opacity var(--ds-duration-fast) var(--ds-easing-standard); }
.field-group:hover .intent-action, .field-group:focus-within .intent-action, .collapsible-section:hover .intent-action, .collapsible-section:focus-within .intent-action { opacity: 1; }
@media (hover: none) { .intent-action { opacity: 1; } }
.field-input { width: 100%; min-width: 0; height: 32px; border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-md); background: var(--ds-background-primary); padding: 0 10px; font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-small); line-height: 30px; color: var(--ds-foreground-primary); }
.field-textarea { height: auto; padding: 6px 10px; resize: none; min-height: 60px; line-height: 1.55; text-wrap: pretty; }
.field-input:focus { border-color: var(--ds-accent); outline: var(--ds-focus-width) solid var(--ds-accent); outline-offset: var(--ds-focus-offset); }
.tag-list { display: flex; flex-wrap: wrap; gap: 6px; }
.tag-chip { display: inline-flex; align-items: center; gap: 2px; min-height: 24px; background: var(--ds-background-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); color: var(--ds-foreground-primary); border-radius: var(--ds-radius-full); padding: 2px 4px 2px 10px; font-size: var(--ds-text-mini); }
.tag-chip .tag-remove { width: 20px; height: 20px; display: grid; place-items: center; color: var(--ds-foreground-tertiary); border-radius: var(--ds-radius-full); opacity: 0; transition: opacity var(--ds-duration-fast); }
.tag-chip:hover .tag-remove, .tag-chip:focus-within .tag-remove { opacity: 1; }
@media (hover: none) { .tag-chip .tag-remove { opacity: 1; } }
.add-tag-form, .rename-form { display: flex; gap: 6px; align-items: center; }
.tag-add-btn { width: 32px; height: 32px; min-width: 32px; min-height: 32px; flex-shrink: 0; border: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-background-primary); }
.text-button { color: var(--ds-accent-foreground); font-size: var(--ds-text-micro); padding: 2px 4px; }
.lineage-section { gap: 4px; }
.source-link { display: flex; align-items: center; justify-content: flex-start; gap: 6px; min-height: 32px; padding: 4px 8px; border-radius: var(--ds-radius-md); background: var(--ds-background-primary); color: var(--ds-foreground-primary); text-align: left; }
.source-link > span:last-child { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--ds-text-mini); }
.rel-badge { flex: none; padding: 2px 6px; border-radius: var(--ds-radius-full); background: var(--ds-accent-tint); color: var(--ds-accent-foreground); font-size: var(--ds-text-micro); font-weight: var(--ds-weight-medium); }
.source-link.is-missing { opacity: var(--ds-opacity-disabled); cursor: not-allowed; }
.source-link.is-missing span:not(.rel-badge) { text-decoration: line-through; }
.palette-row { display: flex; align-items: center; gap: 6px; }
.palette-swatch { width: 20px; height: 20px; border-radius: var(--ds-radius-full); border: var(--ds-border-width) solid var(--ds-border-strong); padding: 0; transition: transform var(--ds-duration-release) var(--ds-easing-spring-ui); }
.palette-swatch:hover { transform: scale(1.14); }
.palette-swatch:active { transform: scale(.94); transition-duration: var(--ds-duration-press); }
@media (prefers-reduced-motion: reduce) { .palette-swatch, .palette-swatch:hover, .palette-swatch:active { transform: none; transition: none; } }
html[data-motion-paused='true'] .palette-swatch, html[data-motion-paused='true'] .palette-swatch:hover, html[data-motion-paused='true'] .palette-swatch:active { transform: none; transition: none; }
.excerpt { margin: 0; max-height: 180px; overflow-y: auto; padding: 10px 12px; border-radius: var(--ds-radius-lg); background: var(--ds-background-primary); font-size: var(--ds-text-mini); color: var(--ds-foreground-primary); line-height: 1.65; white-space: pre-wrap; overflow-wrap: anywhere; text-wrap: pretty; }
.collapse-btn { display: flex; gap: 6px; align-items: center; justify-content: flex-start; min-height: 28px; font-size: var(--ds-text-mini); font-weight: var(--ds-weight-semibold); color: var(--ds-foreground-secondary); text-align: left; }
.collapse-btn > span:not(.icon-svg) { flex: 1; }
.collapse-btn small { font-size: var(--ds-text-micro); font-weight: var(--ds-weight-regular); color: var(--ds-foreground-tertiary); font-variant-numeric: tabular-nums; }
.meta-grid { display: grid; grid-template-columns: 52px minmax(0, 1fr); gap: 6px 10px; margin: 0; font-size: var(--ds-text-mini); font-variant-numeric: tabular-nums; }
.meta-grid dt { color: var(--ds-foreground-tertiary); }
.meta-grid dd { margin: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; text-align: right; color: var(--ds-foreground-primary); }
.readonly-note { display: flex; align-items: center; justify-content: center; gap: 4px; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); text-align: center; }
.muted-hint, .loading-tip { margin: 0; font-size: var(--ds-text-micro); color: var(--ds-foreground-tertiary); }
.plugin-section { gap: 6px; }
.plugin-section-head { display: flex; align-items: center; justify-content: flex-start; gap: 6px; width: 100%; min-height: 32px; padding: 4px 8px; border-radius: var(--ds-radius-md); color: var(--ds-foreground-primary); font-size: var(--ds-text-mini); font-weight: var(--ds-weight-semibold); text-align: left; }
.plugin-section-head:hover { background: var(--ds-surface-primary); }
.plugin-section-owner { margin-left: auto; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); font-weight: var(--ds-weight-regular); }
.relink-btn { border-color: var(--ds-gold-border); color: var(--ds-gold-foreground); font-size: var(--ds-text-mini); min-height: 32px; }
</style>
