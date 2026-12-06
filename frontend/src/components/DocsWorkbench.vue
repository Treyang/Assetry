<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { assetryClient } from '../api/client'
import type { ItemDetailDTO, ItemGroupDTO, MountDTO, TextFileDTO } from '../types/ipc'
import { formatTimeShort, isMountWritable, kindDisplayLabel } from '../utils/format'
import IconSvg from './IconSvg.vue'

const props = defineProps<{
  groups: ItemGroupDTO[]
  selectedIds: Set<string>
  primarySelectedId: string | null
  activeDetail: ItemDetailDTO | null
  activeMount: MountDTO | null
  loading: boolean
}>()

const emit = defineEmits<{
  (e: 'select-item', itemId: string, ev: MouseEvent | KeyboardEvent): void
  (e: 'open-item', itemId: string): void
  (e: 'context-menu', payload: { itemId: string; x: number; y: number }): void
  (e: 'create-journal-today'): void
  (e: 'open-create-note'): void
  (e: 'toast', message: string): void
  (e: 'saved'): void
}>()

const listRef = ref<HTMLElement | null>(null)
const loadingText = ref(false)
const savingText = ref(false)
const textMeta = ref<TextFileDTO | null>(null)
const draftContent = ref('')
const loadError = ref('')
const conflictMessage = ref('')

let loadSeq = 0

const canWriteMount = computed(() => !props.activeMount || isMountWritable(props.activeMount))
const isEditableDoc = computed(() => {
  if (!props.activeDetail) return false
  if (!canWriteMount.value) return false
  return Boolean(props.activeDetail.canEditText)
})

const isDirty = computed(
  () => textMeta.value !== null && draftContent.value !== textMeta.value.content,
)

async function loadDocument(itemId: string) {
  const seq = ++loadSeq
  loadingText.value = true
  loadError.value = ''
  conflictMessage.value = ''
  try {
    const file = await assetryClient.readTextFile(itemId)
    if (seq !== loadSeq) return
    textMeta.value = file
    draftContent.value = file.content
  } catch (err) {
    if (seq !== loadSeq) return
    textMeta.value = null
    draftContent.value = ''
    loadError.value = err instanceof Error ? err.message : '读取正文失败'
  } finally {
    if (seq === loadSeq) {
      loadingText.value = false
    }
  }
}

watch(
  () => [props.activeDetail?.id, props.activeDetail?.canEditText] as const,
  ([id, canEdit]) => {
    if (!id) {
      textMeta.value = null
      draftContent.value = ''
      loadError.value = ''
      conflictMessage.value = ''
      return
    }
    if (canEdit) {
      void loadDocument(id)
    } else {
      textMeta.value = null
      draftContent.value = ''
      loadError.value = ''
      conflictMessage.value = ''
    }
  },
  { immediate: true },
)

async function saveDocument() {
  if (!textMeta.value || !isEditableDoc.value || savingText.value) return
  savingText.value = true
  conflictMessage.value = ''
  try {
    const saved = await assetryClient.saveTextFile({
      itemId: textMeta.value.itemId,
      content: draftContent.value,
      baseSize: textMeta.value.size,
      baseMtimeNs: textMeta.value.mtimeNs,
      baseSha256: textMeta.value.sha256,
    })
    textMeta.value = saved
    draftContent.value = saved.content
    emit('toast', '文档已保存')
    emit('saved')
  } catch (err) {
    const msg = err instanceof Error ? err.message : '保存失败'
    if (/conflict|冲突|modified|changed|外部/i.test(msg)) {
      conflictMessage.value = `检测到文件已在外部修改：${msg}`
    } else {
      conflictMessage.value = msg
    }
  } finally {
    savingText.value = false
  }
}

async function reloadFromDisk() {
  if (!props.activeDetail) return
  await loadDocument(props.activeDetail.id)
  emit('toast', '已重新载入磁盘最新版本')
}

function handleEditorKeydown(ev: KeyboardEvent) {
  if ((ev.metaKey || ev.ctrlKey) && ev.key.toLowerCase() === 's') {
    ev.preventDefault()
    void saveDocument()
  }
}

function handleContextMenu(group: ItemGroupDTO, ev: MouseEvent) {
  ev.preventDefault()
  emit('context-menu', { itemId: group.cover.id, x: ev.clientX, y: ev.clientY })
}

defineExpose({
  getContainerEl(): HTMLElement | null {
    return listRef.value
  },
  focusItem(itemId: string) {
    const el = listRef.value?.querySelector<HTMLElement>(`[data-item-id="${itemId}"]`)
    if (el) {
      el.focus()
      el.scrollIntoView({ block: 'nearest' })
    }
  },
  saveIfDirty() {
    if (isDirty.value) {
      void saveDocument()
    }
  },
})
</script>

<template>
  <div class="workbench">
    <!-- 左栏：文档列表 + 今天日记 + 新建笔记 -->
    <section class="doc-list-pane" aria-label="文档列表">
      <div class="doc-list-head">
        <button
          type="button"
          class="btn btn-subtle head-btn"
          :disabled="!canWriteMount"
          title="打开或创建今日 Markdown 日记"
          @click="emit('create-journal-today')"
        >
          <IconSvg name="calendar" :size="13" />
          <span>今天日记</span>
        </button>
        <button
          type="button"
          class="btn btn-primary head-btn"
          :disabled="!canWriteMount"
          title="在当前目录新建笔记"
          @click="emit('open-create-note')"
        >
          <IconSvg name="plus" :size="13" />
          <span>新建笔记</span>
        </button>
      </div>

      <div ref="listRef" class="doc-list scroller" role="listbox" aria-label="文档条目">
        <div v-if="loading && groups.length === 0" class="doc-empty">读取文档列表中…</div>
        <div v-else-if="groups.length === 0" class="doc-empty">
          当前文件夹暂无文档，点击上方「今天日记」或「新建笔记」开始写作。
        </div>

        <button
          v-for="(group, idx) in groups"
          :key="group.key || group.cover.id"
          type="button"
          class="doc-row"
          :class="{
            'is-selected': selectedIds.has(group.cover.id),
            'is-primary': primarySelectedId === group.cover.id,
          }"
          :data-item-id="group.cover.id"
          :tabindex="primarySelectedId === group.cover.id || (primarySelectedId === null && idx === 0) ? 0 : -1"
          role="option"
          :aria-selected="selectedIds.has(group.cover.id)"
          @click="emit('select-item', group.cover.id, $event)"
          @dblclick="emit('open-item', group.cover.id)"
          @contextmenu="handleContextMenu(group, $event)"
        >
          <div class="doc-row-top">
            <span class="doc-row-title">{{ group.displayTitle || group.cover.title || '未命名文档' }}</span>
            <span v-if="group.cover.assetTier === 'asset'" class="asset-star" title="精选">✦</span>
          </div>
          <div class="doc-row-meta">
            <span>{{ kindDisplayLabel(group.cover.kind, group.cover.ext) }}</span>
            <span>·</span>
            <span>{{ formatTimeShort(group.cover.updatedAt || group.cover.createdAt) }}</span>
            <span v-if="group.tags.length > 0" class="doc-row-tag">#{{ group.tags[0] }}</span>
          </div>
        </button>
      </div>
    </section>

    <!-- 右栏：内嵌 Markdown 编辑器 -->
    <section class="editor-pane" aria-label="文档编辑器">
      <div v-if="!activeDetail" class="editor-empty">
        <IconSvg name="note" :size="26" />
        <p>在左侧选择一篇文档开始阅读或编辑</p>
      </div>

      <template v-else>
        <div class="editor-head">
          <div class="editor-title-wrap">
            <h2 class="editor-title" :title="activeDetail.title">{{ activeDetail.title }}</h2>
            <span v-if="activeDetail.relativePath" class="editor-path">{{ activeDetail.relativePath }}</span>
          </div>

          <div class="editor-actions">
            <span v-if="isDirty" class="dirty-pill">未保存</span>
            <span v-else-if="!canWriteMount" class="readonly-pill">只读目录</span>

            <button
              v-if="isEditableDoc"
              type="button"
              class="btn btn-accent"
              :disabled="!isDirty || savingText"
              title="保存修改 (⌘S)"
              @click="saveDocument"
            >
              <IconSvg name="save" :size="13" />
              <span>{{ savingText ? '保存中…' : '保存 ⌘S' }}</span>
            </button>

            <button
              type="button"
              class="btn btn-subtle"
              title="使用默认 App 打开"
              @click="emit('open-item', activeDetail.id)"
            >
              <IconSvg name="external" :size="13" />
              <span>外部打开</span>
            </button>
          </div>
        </div>

        <div v-if="conflictMessage" class="conflict-banner" role="alert">
          <IconSvg name="alert" :size="15" />
          <span class="conflict-text">{{ conflictMessage }}</span>
          <button type="button" class="btn btn-subtle" @click="reloadFromDisk">重新载入磁盘版</button>
        </div>

        <div v-if="loadingText" class="editor-empty">读取文档内容中…</div>
        <div v-else-if="loadError" class="editor-empty is-error">{{ loadError }}</div>

        <textarea
          v-else-if="isEditableDoc"
          v-model="draftContent"
          class="md-editor scroller"
          spellcheck="false"
          placeholder="开始输入 Markdown 正文…（⌘S 保存）"
          aria-label="Markdown 编辑器"
          @keydown="handleEditorKeydown"
        />

        <div v-else class="readonly-preview scroller">
          <img
            v-if="activeDetail.mediaUrl && activeDetail.kind === 'image'"
            :src="activeDetail.mediaUrl"
            :alt="activeDetail.title"
            class="preview-image"
          />
          <pre v-else-if="activeDetail.note || activeDetail.ocrText" class="preview-text">{{ activeDetail.note || activeDetail.ocrText }}</pre>
          <p v-else class="preview-hint">
            当前文件不支持内嵌文本编辑（或所在文件夹为只读），请点击右上角「外部打开」查看。
          </p>
        </div>
      </template>
    </section>
  </div>
</template>

<style scoped>
.workbench {
  flex: 1;
  min-height: 0;
  display: grid;
  grid-template-columns: 268px minmax(0, 1fr);
  background: var(--surface);
}

.doc-list-pane {
  border-right: 1px solid var(--line);
  background: var(--paper);
  display: flex;
  flex-direction: column;
  min-height: 0;
}

.doc-list-head {
  padding: 10px;
  border-bottom: 1px solid var(--line-subtle);
  display: flex;
  gap: 6px;
  flex-shrink: 0;
}

.head-btn {
  flex: 1;
  height: 29px;
  font-size: 12px;
}

.doc-list {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 8px;
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.doc-empty {
  padding: 20px 12px;
  font-size: 12px;
  color: var(--muted);
  text-align: center;
  line-height: 1.6;
}

.doc-row {
  width: 100%;
  text-align: left;
  padding: 9px 10px;
  border-radius: var(--radius-sm);
  border: 1px solid transparent;
  display: flex;
  flex-direction: column;
  gap: 4px;
  transition: background-color 120ms, border-color 120ms;
}

.doc-row:hover {
  background: var(--soft);
}

.doc-row.is-selected {
  background: var(--surface);
  border-color: var(--accent);
}

.doc-row-top {
  display: flex;
  align-items: center;
  gap: 6px;
}

.doc-row-title {
  flex: 1;
  min-width: 0;
  font-size: 12.5px;
  font-weight: 540;
  color: var(--ink);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.asset-star {
  color: var(--accent);
  font-size: 11px;
}

.doc-row-meta {
  display: flex;
  align-items: center;
  gap: 5px;
  font-size: 11px;
  color: var(--light-muted);
}

.doc-row-tag {
  margin-left: auto;
  color: var(--muted);
  background: var(--soft);
  padding: 0 5px;
  border-radius: 4px;
}

.editor-pane {
  display: flex;
  flex-direction: column;
  min-width: 0;
  min-height: 0;
  background: var(--surface);
}

.editor-head {
  padding: 10px 18px;
  border-bottom: 1px solid var(--line-subtle);
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-shrink: 0;
}

.editor-title-wrap {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.editor-title {
  margin: 0;
  font-size: 14px;
  font-weight: 600;
  color: var(--ink);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.editor-path {
  font-size: 11px;
  color: var(--light-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.editor-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.dirty-pill {
  font-size: 11px;
  color: var(--accent);
  background: var(--accent-soft);
  padding: 2px 7px;
  border-radius: 999px;
  font-weight: 540;
}

.readonly-pill {
  font-size: 11px;
  color: var(--muted);
  background: var(--soft);
  padding: 2px 7px;
  border-radius: 999px;
}

.conflict-banner {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 18px;
  background: var(--warn-bg);
  border-bottom: 1px solid var(--warn-border);
  color: var(--warn);
  font-size: 12px;
}

.conflict-text {
  flex: 1;
}

.md-editor {
  flex: 1;
  min-height: 0;
  width: 100%;
  border: 0;
  resize: none;
  padding: 20px 24px 48px;
  background: var(--surface);
  color: var(--ink);
  font-family: ui-monospace, "SF Mono", Menlo, Monaco, "PingFang SC", monospace;
  font-size: 13.5px;
  line-height: 1.75;
  outline: none;
}

.editor-empty {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 10px;
  color: var(--muted);
  font-size: 13px;
  padding: 24px;
}

.editor-empty.is-error {
  color: var(--danger);
}

.readonly-preview {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 22px 24px;
}

.preview-image {
  max-width: 100%;
  border-radius: var(--radius-md);
  border: 1px solid var(--line);
}

.preview-text {
  margin: 0;
  white-space: pre-wrap;
  word-break: break-word;
  font-family: inherit;
  font-size: 13.5px;
  line-height: 1.75;
  color: var(--ink-secondary);
}

.preview-hint {
  color: var(--muted);
  font-size: 13px;
}
</style>
