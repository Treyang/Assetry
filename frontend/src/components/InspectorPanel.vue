<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { CopyRefKind, ItemDetailDTO, OpenAction } from '../types/ipc'
import {
  copyToClipboard,
  extractDomain,
  formatBytes,
  formatDateTime,
  kindDisplayLabel,
} from '../utils/format'
import IconSvg from './IconSvg.vue'

const props = defineProps<{
  item: ItemDetailDTO
  tags: string[]
  isReadOnly: boolean
  loading: boolean
}>()

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'update-meta', payload: { itemId: number; title?: string; note?: string }): void
  (e: 'toggle-tier', payload: { itemId: number; tier: 'asset' | 'source' }): void
  (e: 'add-tag', payload: { itemId: number; tag: string }): void
  (e: 'remove-tag', payload: { itemId: number; tag: string }): void
  (e: 'open-item', payload: { itemId: number; action: OpenAction }): void
  (e: 'copy-ref', payload: { itemId: number; kind: CopyRefKind }): void
  (e: 'delete-item', itemId: number): void
  (e: 'jump-to-source', uid: string): void
  (e: 'toast', message: string): void
}>()

const titleDraft = ref('')
const noteDraft = ref('')
const newTagDraft = ref('')
const showOcr = ref(false)

watch(
  () => props.item,
  (val) => {
    titleDraft.value = val.title || ''
    noteDraft.value = val.note || ''
    newTagDraft.value = ''
    showOcr.value = false
  },
  { immediate: true },
)

const isAssetTier = computed(() => props.item.assetTier === 'asset')
const canSetTier = computed(() => !props.isReadOnly && props.item.space !== 'collection')
const previewUrl = computed(() => props.item.mediaUrl || props.item.thumbUrl || '')
const isImagePreview = computed(
  () => Boolean(previewUrl.value) && (props.item.kind === 'image' || props.item.thumbUrl !== ''),
)

function commitTitle() {
  if (props.isReadOnly) return
  const next = titleDraft.value.trim()
  if (next === (props.item.title || '').trim()) return
  emit('update-meta', { itemId: props.item.id, title: next })
}

function commitNote() {
  if (props.isReadOnly) return
  if (noteDraft.value === (props.item.note || '')) return
  emit('update-meta', { itemId: props.item.id, note: noteDraft.value })
}

function submitTag() {
  if (props.isReadOnly) return
  const tag = newTagDraft.value.trim().replace(/^#/, '')
  if (!tag) return
  emit('add-tag', { itemId: props.item.id, tag })
  newTagDraft.value = ''
}

function handleToggleTier() {
  if (!canSetTier.value) return
  emit('toggle-tier', {
    itemId: props.item.id,
    tier: isAssetTier.value ? 'source' : 'asset',
  })
}

async function copyPromptText() {
  const pm = props.item.promptMeta
  if (!pm?.prompt) return
  const parts = [pm.prompt]
  if (pm.negativePrompt) parts.push(`Negative prompt: ${pm.negativePrompt}`)
  if (pm.parameters) parts.push(pm.parameters)
  const ok = await copyToClipboard(parts.join('\n\n'))
  emit('toast', ok ? '已复制生图 Prompt' : '复制失败，请手动选中复制')
}
</script>

<template>
  <aside class="inspector" aria-label="条目检查器">
    <div class="inspector-head">
      <h2 class="inspector-title">检查器</h2>
      <div class="head-tools">
        <button
          type="button"
          class="icon-btn"
          title="Quick Look 预览 (Space)"
          aria-label="Quick Look 预览"
          @click="emit('open-item', { itemId: item.id, action: 'quicklook' })"
        >
          <IconSvg name="eye" :size="14" />
        </button>
        <button
          type="button"
          class="icon-btn"
          title="关闭检查器 (I)"
          aria-label="关闭检查器"
          @click="emit('close')"
        >
          <IconSvg name="close" :size="14" />
        </button>
      </div>
    </div>

    <div class="inspector-body scroller">
      <!-- 封面预览 -->
      <button
        type="button"
        class="preview-box"
        title="点击触发 Quick Look 预览"
        @click="emit('open-item', { itemId: item.id, action: 'quicklook' })"
      >
        <img
          v-if="isImagePreview"
          :src="previewUrl"
          :alt="item.title"
          class="preview-img"
        />
        <div v-else class="preview-fallback">
          <IconSvg name="file-text" :size="24" />
          <span class="preview-kind">{{ kindDisplayLabel(item.kind, item.ext) }}</span>
          <span v-if="item.relativePath" class="preview-rel">{{ item.relativePath }}</span>
        </div>
        <span class="preview-ql-hint">Space 预览</span>
      </button>

      <!-- 极简「✦ 标为资产（精选）」开关 -->
      <div v-if="item.space !== 'collection'" class="tier-row">
        <button
          type="button"
          class="tier-switch"
          :class="{ 'is-active': isAssetTier }"
          :disabled="!canSetTier"
          role="switch"
          :aria-checked="isAssetTier"
          @click="handleToggleTier"
        >
          <span class="tier-left">
            <IconSvg name="spark" :size="14" />
            <span>标为资产（精选）</span>
          </span>
          <span class="switch-track" aria-hidden="true">
            <span class="switch-thumb" />
          </span>
        </button>
      </div>

      <!-- 标题与备注即时编辑 -->
      <div class="field-group">
        <label class="field-label" :for="`insp-title-${item.id}`">标题</label>
        <input
          :id="`insp-title-${item.id}`"
          v-model="titleDraft"
          type="text"
          class="field-input"
          :readonly="isReadOnly"
          placeholder="输入标题…"
          @blur="commitTitle"
          @keydown.enter.prevent="($event.target as HTMLInputElement).blur()"
        />
      </div>

      <div class="field-group">
        <label class="field-label" :for="`insp-note-${item.id}`">备注</label>
        <textarea
          :id="`insp-note-${item.id}`"
          v-model="noteDraft"
          rows="3"
          class="field-textarea scroller"
          :readonly="isReadOnly"
          placeholder="记下想法、用途或出处…"
          @blur="commitNote"
          @keydown.meta.enter.prevent="commitNote"
          @keydown.ctrl.enter.prevent="commitNote"
        />
      </div>

      <!-- 标签增删 -->
      <div class="field-group">
        <span class="field-label">标签</span>
        <div class="tag-list">
          <span v-for="t in tags" :key="t" class="tag-chip">
            <span>#{{ t }}</span>
            <button
              v-if="!isReadOnly"
              type="button"
              class="tag-del"
              :aria-label="`移除标签 ${t}`"
              @click="emit('remove-tag', { itemId: item.id, tag: t })"
            >
              <IconSvg name="close" :size="10" />
            </button>
          </span>
          <span v-if="tags.length === 0" class="muted-hint">未打标</span>
        </div>
        <form v-if="!isReadOnly" class="add-tag-form" @submit.prevent="submitTag">
          <input
            v-model="newTagDraft"
            type="text"
            class="tag-input"
            placeholder="添加标签，回车确认…"
            aria-label="添加新标签"
          />
          <button type="submit" class="btn btn-subtle add-tag-btn" :disabled="!newTagDraft.trim()">
            添加
          </button>
        </form>
      </div>

      <!-- 生图 Prompt 卡片 -->
      <section v-if="item.promptMeta && item.promptMeta.prompt" class="prompt-card" aria-label="生图 Prompt">
        <div class="prompt-head">
          <div class="prompt-head-left">
            <IconSvg name="spark" :size="13" class="prompt-icon" />
            <span class="prompt-title">生图 Prompt</span>
            <span v-if="item.promptMeta.source" class="prompt-source">{{ item.promptMeta.source }}</span>
          </div>
          <button type="button" class="copy-prompt-btn" @click="copyPromptText">
            <IconSvg name="copy" :size="12" />
            <span>复制</span>
          </button>
        </div>
        <p class="prompt-body scroller">{{ item.promptMeta.prompt }}</p>
        <p v-if="item.promptMeta.negativePrompt" class="prompt-neg">
          <strong>反向：</strong>{{ item.promptMeta.negativePrompt }}
        </p>
        <p v-if="item.promptMeta.parameters" class="prompt-params">
          {{ item.promptMeta.parameters }}
        </p>
      </section>

      <!-- 简洁「来源」链接（直跳源条目） -->
      <section v-if="item.sourceLinks && item.sourceLinks.length > 0" class="field-group">
        <span class="field-label">来源</span>
        <div class="source-links">
          <button
            v-for="src in item.sourceLinks"
            :key="src.uid"
            type="button"
            class="source-link-btn"
            :title="`跳转到来源条目：${src.title}`"
            @click="emit('jump-to-source', src.uid)"
          >
            <IconSvg name="link" :size="12" />
            <span class="source-link-title">{{ src.title || src.uid }}</span>
            <span class="source-link-kind">{{ kindDisplayLabel(src.kind) }}</span>
          </button>
        </div>
      </section>

      <!-- 帖子正文 / 摘要 / OCR 文本 -->
      <section v-if="item.postText" class="field-group">
        <span class="field-label">
          帖子正文<template v-if="item.postAuthor"> · {{ item.postAuthor }}</template>
        </span>
        <p class="excerpt-box scroller">{{ item.postText }}</p>
      </section>

      <section v-if="item.aiSummary" class="field-group">
        <span class="field-label">摘要</span>
        <p class="excerpt-box scroller">{{ item.aiSummary }}</p>
      </section>

      <section v-if="item.ocrText" class="field-group">
        <button type="button" class="collapse-btn" @click="showOcr = !showOcr">
          <IconSvg :name="showOcr ? 'chevron-down' : 'chevron-right'" :size="12" />
          <span>识别文字（OCR）</span>
        </button>
        <p v-if="showOcr" class="excerpt-box scroller">{{ item.ocrText }}</p>
      </section>

      <!-- 简洁元信息 -->
      <dl class="meta-grid">
        <template v-if="item.mountName">
          <dt>文件夹</dt>
          <dd>{{ item.mountName }}</dd>
        </template>
        <template v-if="item.sizeBytes > 0">
          <dt>大小</dt>
          <dd>{{ formatBytes(item.sizeBytes) }}</dd>
        </template>
        <template v-if="item.pixelWidth > 0 && item.pixelHeight > 0">
          <dt>尺寸</dt>
          <dd>{{ item.pixelWidth }} × {{ item.pixelHeight }}</dd>
        </template>
        <template v-if="item.sourceUrl">
          <dt>出处</dt>
          <dd class="dd-truncate" :title="item.sourceUrl">{{ extractDomain(item.sourceUrl) }}</dd>
        </template>
        <template v-if="item.updatedAt || item.createdAt">
          <dt>更新</dt>
          <dd>{{ formatDateTime(item.updatedAt || item.createdAt) }}</dd>
        </template>
      </dl>

      <!-- 快捷操作区 -->
      <div class="action-grid">
        <button
          type="button"
          class="btn btn-subtle action-btn"
          @click="emit('open-item', { itemId: item.id, action: 'default' })"
        >
          <IconSvg name="external" :size="13" />
          <span>打开原文件</span>
        </button>
        <button
          type="button"
          class="btn btn-subtle action-btn"
          @click="emit('open-item', { itemId: item.id, action: 'reveal' })"
        >
          <IconSvg name="finder" :size="13" />
          <span>访达显示</span>
        </button>
        <button
          type="button"
          class="btn btn-subtle action-btn"
          @click="emit('copy-ref', { itemId: item.id, kind: 'path' })"
        >
          <IconSvg name="copy" :size="13" />
          <span>复制路径</span>
        </button>
        <button
          type="button"
          class="btn btn-subtle action-btn"
          @click="emit('copy-ref', { itemId: item.id, kind: 'markdown' })"
        >
          <IconSvg name="link" :size="13" />
          <span>复制 MD 链接</span>
        </button>
      </div>

      <button
        type="button"
        class="trash-full-btn"
        :disabled="isReadOnly"
        @click="emit('delete-item', item.id)"
      >
        <IconSvg name="trash" :size="13" />
        <span>移入废纸篓</span>
      </button>

      <div v-if="loading" class="loading-tip">正在同步最新详情…</div>
    </div>
  </aside>
</template>

<style scoped>
.inspector {
  width: var(--inspector-w);
  flex: 0 0 var(--inspector-w);
  height: 100%;
  background: var(--sidebar-bg);
  border-left: 1px solid var(--line);
  display: flex;
  flex-direction: column;
  min-height: 0;
}

.inspector-head {
  height: var(--topbar-h);
  padding: 0 12px 0 16px;
  border-bottom: 1px solid var(--line-subtle);
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-shrink: 0;
}

.inspector-title {
  margin: 0;
  font-size: 13px;
  font-weight: 600;
  color: var(--ink-secondary);
}

.head-tools {
  display: flex;
  align-items: center;
  gap: 2px;
}

.inspector-body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 14px 16px 28px;
  display: flex;
  flex-direction: column;
  gap: 15px;
}

.preview-box {
  position: relative;
  width: 100%;
  min-height: 136px;
  max-height: 210px;
  border-radius: 10px;
  overflow: hidden;
  border: 1px solid var(--line);
  background: var(--soft);
  display: flex;
  align-items: center;
  justify-content: center;
}

.preview-img {
  width: 100%;
  height: 100%;
  max-height: 210px;
  object-fit: contain;
  background: var(--surface);
}

.preview-fallback {
  padding: 20px 14px;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 6px;
  color: var(--muted);
  text-align: center;
}

.preview-kind {
  font-size: 12px;
  font-weight: 560;
  color: var(--ink-secondary);
}

.preview-rel {
  font-size: 11px;
  color: var(--light-muted);
  word-break: break-all;
}

.preview-ql-hint {
  position: absolute;
  right: 8px;
  bottom: 8px;
  font-size: 10.5px;
  padding: 2px 7px;
  border-radius: 5px;
  background: rgba(41, 41, 35, 0.72);
  color: #f8f5ed;
  opacity: 0;
  transition: opacity 150ms;
}

.preview-box:hover .preview-ql-hint {
  opacity: 1;
}

.tier-switch {
  width: 100%;
  height: 36px;
  padding: 0 11px;
  border-radius: var(--radius-md);
  border: 1px solid var(--line);
  background: var(--surface);
  display: flex;
  align-items: center;
  justify-content: space-between;
  color: var(--ink-secondary);
  font-size: 12.5px;
  font-weight: 520;
  transition: border-color 140ms, background-color 140ms, color 140ms;
}

.tier-switch.is-active {
  background: var(--accent-soft);
  border-color: var(--accent);
  color: var(--accent);
}

.tier-left {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.switch-track {
  width: 30px;
  height: 17px;
  border-radius: 999px;
  background: var(--line);
  padding: 2px;
  display: inline-flex;
  align-items: center;
  transition: background-color 140ms;
}

.tier-switch.is-active .switch-track {
  background: var(--accent);
}

.switch-thumb {
  width: 13px;
  height: 13px;
  border-radius: 50%;
  background: var(--surface);
  transform: translateX(0);
  transition: transform 160ms var(--ease);
}

.tier-switch.is-active .switch-thumb {
  transform: translateX(13px);
}

.field-group {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.field-label {
  font-size: 11.5px;
  font-weight: 550;
  color: var(--muted);
}

.field-input,
.field-textarea {
  width: 100%;
  border: 1px solid var(--line);
  border-radius: var(--radius-sm);
  background: var(--surface);
  padding: 7px 9px;
  font-size: 12.5px;
  color: var(--ink);
  transition: border-color 140ms;
}

.field-input:focus,
.field-textarea:focus {
  border-color: var(--accent);
  outline: none;
}

.field-textarea {
  resize: vertical;
  min-height: 66px;
  line-height: 1.55;
}

.tag-list {
  display: flex;
  flex-wrap: wrap;
  gap: 5px;
}

.tag-chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 2px 7px;
  border-radius: 999px;
  background: var(--surface);
  border: 1px solid var(--line);
  font-size: 11.5px;
  color: var(--ink-secondary);
}

.tag-del {
  width: 15px;
  height: 15px;
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--light-muted);
}

.tag-del:hover {
  background: var(--soft);
  color: var(--danger);
}

.muted-hint {
  font-size: 11.5px;
  color: var(--light-muted);
}

.add-tag-form {
  display: flex;
  gap: 6px;
}

.tag-input {
  flex: 1;
  min-width: 0;
  height: 28px;
  padding: 0 8px;
  border-radius: var(--radius-sm);
  border: 1px solid var(--line);
  background: var(--surface);
  font-size: 12px;
}

.add-tag-btn {
  height: 28px;
  padding: 0 9px;
  font-size: 11.5px;
}

.prompt-card {
  padding: 11px 12px;
  border-radius: var(--radius-md);
  background: var(--surface);
  border: 1px solid rgba(200, 90, 50, 0.35);
  display: flex;
  flex-direction: column;
  gap: 7px;
}

.prompt-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
}

.prompt-head-left {
  display: flex;
  align-items: center;
  gap: 5px;
  min-width: 0;
}

.prompt-icon {
  color: var(--accent);
}

.prompt-title {
  font-size: 12px;
  font-weight: 600;
  color: var(--ink);
}

.prompt-source {
  font-size: 10.5px;
  color: var(--accent);
  background: var(--accent-soft);
  padding: 0 6px;
  border-radius: 4px;
  line-height: 17px;
}

.copy-prompt-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 24px;
  padding: 0 8px;
  border-radius: 5px;
  background: var(--accent);
  color: var(--surface);
  font-size: 11px;
  font-weight: 540;
}

.copy-prompt-btn:hover {
  background: var(--accent-hover);
}

.prompt-body {
  margin: 0;
  max-height: 140px;
  overflow-y: auto;
  font-size: 12px;
  line-height: 1.55;
  color: var(--ink);
  white-space: pre-wrap;
  word-break: break-word;
}

.prompt-neg,
.prompt-params {
  margin: 0;
  font-size: 11px;
  line-height: 1.5;
  color: var(--muted);
  word-break: break-word;
}

.source-links {
  display: flex;
  flex-direction: column;
  gap: 5px;
}

.source-link-btn {
  width: 100%;
  padding: 7px 9px;
  border-radius: var(--radius-sm);
  border: 1px solid var(--line);
  background: var(--surface);
  display: flex;
  align-items: center;
  gap: 6px;
  text-align: left;
  color: var(--ink);
  font-size: 12px;
}

.source-link-btn:hover {
  border-color: var(--accent);
  color: var(--accent);
}

.source-link-title {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.source-link-kind {
  font-size: 10.5px;
  color: var(--light-muted);
  flex-shrink: 0;
}

.collapse-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: 11.5px;
  font-weight: 550;
  color: var(--muted);
}

.excerpt-box {
  margin: 0;
  max-height: 120px;
  overflow-y: auto;
  padding: 8px 9px;
  border-radius: var(--radius-sm);
  background: var(--surface);
  border: 1px solid var(--line-subtle);
  font-size: 11.5px;
  line-height: 1.55;
  color: var(--ink-secondary);
  white-space: pre-wrap;
  word-break: break-word;
}

.meta-grid {
  margin: 0;
  display: grid;
  grid-template-columns: 54px minmax(0, 1fr);
  gap: 5px 8px;
  font-size: 11.5px;
  padding-top: 8px;
  border-top: 1px solid var(--line-subtle);
}

.meta-grid dt {
  color: var(--light-muted);
}

.meta-grid dd {
  margin: 0;
  color: var(--ink-secondary);
}

.dd-truncate {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.action-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 6px;
}

.action-btn {
  width: 100%;
  font-size: 11.5px;
  height: 30px;
  padding: 0 8px;
}

.trash-full-btn {
  width: 100%;
  height: 32px;
  border-radius: var(--radius-sm);
  border: 1px solid var(--danger-border);
  background: var(--danger-bg);
  color: var(--danger);
  font-size: 12px;
  font-weight: 540;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
}

.trash-full-btn:hover:not(:disabled) {
  background: #f4dcd5;
}

.loading-tip {
  font-size: 11px;
  color: var(--light-muted);
  text-align: center;
}
</style>
