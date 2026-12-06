<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import type { MountCapability, MountDTO } from '../types/ipc'
import { isMountWritable } from '../utils/format'
import IconSvg from './IconSvg.vue'

export interface PendingDeleteConfirm {
  itemIds: string[]
  pendingTitle?: string
  pendingCount?: number
  message?: string
}

const props = defineProps<{
  addMountOpen: boolean
  createNoteOpen: boolean
  saveSmartViewOpen: boolean
  deleteConfirm: PendingDeleteConfirm | null
  mounts: MountDTO[]
  defaultMountUid: string
  smartViewSummary: string
}>()

const emit = defineEmits<{
  (e: 'close-add-mount'): void
  (e: 'submit-create-workspace', payload: { name: string; parentDir?: string; capability: MountCapability }): void
  (e: 'submit-add-mount', payload: { path: string; name?: string; capability: MountCapability }): void
  (e: 'close-create-note'): void
  (e: 'submit-create-note', payload: { mountUid?: string; title: string; body: string; tags: string[]; journalToday: boolean }): void
  (e: 'close-save-smart-view'): void
  (e: 'submit-save-smart-view', name: string): void
  (e: 'close-delete-confirm'): void
  (e: 'confirm-delete', itemIds: string[]): void
}>()

const addMountDialogRef = ref<HTMLDialogElement | null>(null)
const createNoteDialogRef = ref<HTMLDialogElement | null>(null)
const smartViewDialogRef = ref<HTMLDialogElement | null>(null)
const deleteDialogRef = ref<HTMLDialogElement | null>(null)

// 添加 / 新建文件夹表单状态
const mountTab = ref<'create' | 'attach'>('create')
const wsName = ref('')
const wsParentDir = ref('')
const attachPath = ref('')
const attachName = ref('')
const mountCapability = ref<MountCapability>('read_write')

// 新建笔记表单状态
const noteTitle = ref('')
const noteBody = ref('')
const noteTagsRaw = ref('')
const noteMountUid = ref('')
const noteJournalToday = ref(false)

// 智能视图表单状态
const smartViewName = ref('')

const writableMounts = computed(() =>
  props.mounts.filter((m) => m.kind !== 'system_collections' && isMountWritable(m)),
)

function syncDialog(el: HTMLDialogElement | null, open: boolean) {
  if (!el) return
  if (open && !el.open) {
    el.showModal()
  } else if (!open && el.open) {
    el.close()
  }
}

watch(
  () => props.addMountOpen,
  async (open) => {
    if (open) {
      mountTab.value = 'create'
      wsName.value = ''
      wsParentDir.value = ''
      attachPath.value = ''
      attachName.value = ''
      mountCapability.value = 'read_write'
    }
    await nextTick()
    syncDialog(addMountDialogRef.value, open)
  },
)

watch(
  () => props.createNoteOpen,
  async (open) => {
    if (open) {
      noteTitle.value = ''
      noteBody.value = ''
      noteTagsRaw.value = ''
      noteJournalToday.value = false
      noteMountUid.value =
        writableMounts.value.find((m) => m.uid === props.defaultMountUid)?.uid ??
        writableMounts.value[0]?.uid ??
        ''
    }
    await nextTick()
    syncDialog(createNoteDialogRef.value, open)
  },
)

watch(
  () => props.saveSmartViewOpen,
  async (open) => {
    if (open) {
      smartViewName.value = ''
    }
    await nextTick()
    syncDialog(smartViewDialogRef.value, open)
  },
)

watch(
  () => props.deleteConfirm,
  async (val) => {
    await nextTick()
    syncDialog(deleteDialogRef.value, Boolean(val))
  },
)

/** 在不支持 closedby="any" 的 WebKit 上提供点击背景轻关闭（需按下与抬起均在框外） */
let pressedOutsideTarget: HTMLDialogElement | null = null

function isPointerOutsideDialog(ev: PointerEvent, el: HTMLDialogElement): boolean {
  const r = el.getBoundingClientRect()
  return ev.clientX < r.left || ev.clientX > r.right || ev.clientY < r.top || ev.clientY > r.bottom
}

function handleBackdropPointerDown(ev: PointerEvent, el: HTMLDialogElement | null) {
  if (!el || 'closedBy' in HTMLDialogElement.prototype) return
  pressedOutsideTarget = isPointerOutsideDialog(ev, el) ? el : null
}

function handleBackdropPointerUp(ev: PointerEvent, el: HTMLDialogElement | null, onClose: () => void) {
  if (!el || 'closedBy' in HTMLDialogElement.prototype) return
  if (pressedOutsideTarget === el && isPointerOutsideDialog(ev, el)) {
    onClose()
  }
  pressedOutsideTarget = null
}

function submitMountForm() {
  if (mountTab.value === 'create') {
    const name = wsName.value.trim()
    if (!name) return
    emit('submit-create-workspace', {
      name,
      parentDir: wsParentDir.value.trim() || undefined,
      capability: mountCapability.value,
    })
  } else {
    const path = attachPath.value.trim()
    if (!path) return
    emit('submit-add-mount', {
      path,
      name: attachName.value.trim() || undefined,
      capability: mountCapability.value,
    })
  }
}

function submitNoteForm() {
  const title = noteTitle.value.trim()
  const body = noteBody.value.trim()
  if (!noteJournalToday.value && !title && !body) return
  const tags = noteTagsRaw.value
    .split(/[,，\s]+/)
    .map((s) => s.trim().replace(/^#/, ''))
    .filter(Boolean)
  emit('submit-create-note', {
    mountUid: noteMountUid.value || undefined,
    title,
    body,
    tags,
    journalToday: noteJournalToday.value,
  })
}

function submitSmartViewForm() {
  const name = smartViewName.value.trim()
  if (!name) return
  emit('submit-save-smart-view', name)
}

function submitDeleteConfirm() {
  if (!props.deleteConfirm) return
  emit('confirm-delete', props.deleteConfirm.itemIds)
}
</script>

<template>
  <!-- 1. 添加 / 新建文件夹弹窗（仅保留可写/只读两档） -->
  <dialog
    ref="addMountDialogRef"
    class="assetry-dialog"
    aria-labelledby="dlg-mount-title"
    closedby="any"
    @close="emit('close-add-mount')"
    @pointerdown="handleBackdropPointerDown($event, addMountDialogRef)"
    @pointerup="handleBackdropPointerUp($event, addMountDialogRef, () => emit('close-add-mount'))"
  >
    <div class="dlg-head">
      <h1 id="dlg-mount-title" class="dlg-title">添加 / 新建文件夹</h1>
      <button type="button" class="icon-btn" aria-label="关闭" @click="emit('close-add-mount')">
        <IconSvg name="close" :size="15" />
      </button>
    </div>

    <div class="dlg-tabs" role="tablist">
      <button
        type="button"
        class="dlg-tab"
        :class="{ 'is-active': mountTab === 'create' }"
        role="tab"
        :aria-selected="mountTab === 'create'"
        @click="mountTab = 'create'"
      >
        新建文件夹
      </button>
      <button
        type="button"
        class="dlg-tab"
        :class="{ 'is-active': mountTab === 'attach' }"
        role="tab"
        :aria-selected="mountTab === 'attach'"
        @click="mountTab = 'attach'"
      >
        挂载已有路径
      </button>
    </div>

    <form class="dlg-body" @submit.prevent="submitMountForm">
      <template v-if="mountTab === 'create'">
        <label class="dlg-field">
          <span>文件夹名称</span>
          <input
            v-model="wsName"
            type="text"
            class="dlg-input"
            placeholder="例如：灵感参考、生图输出、项目笔记"
            autofocus
            required
          />
        </label>
        <label class="dlg-field">
          <span>父目录（可选，留空默认创建到 ~/assetry/workspaces/）</span>
          <input
            v-model="wsParentDir"
            type="text"
            class="dlg-input"
            placeholder="~/assetry/workspaces/"
          />
        </label>
      </template>

      <template v-else>
        <label class="dlg-field">
          <span>本地绝对路径</span>
          <input
            v-model="attachPath"
            type="text"
            class="dlg-input"
            placeholder="/Users/yourname/Documents/Projects"
            autofocus
            required
          />
        </label>
        <label class="dlg-field">
          <span>显示名称（可选，默认取目录名）</span>
          <input v-model="attachName" type="text" class="dlg-input" placeholder="留空自动使用目录名" />
        </label>
      </template>

      <fieldset class="cap-fieldset">
        <legend class="dlg-legend">目录权限</legend>
        <div class="cap-grid">
          <label class="cap-option" :class="{ 'is-active': mountCapability === 'read_write' }">
            <input v-model="mountCapability" type="radio" value="read_write" class="sr-only" />
            <strong>可写</strong>
            <span>允许在目录内新建、编辑与移入废纸篓</span>
          </label>
          <label class="cap-option" :class="{ 'is-active': mountCapability === 'read_only' }">
            <input v-model="mountCapability" type="radio" value="read_only" class="sr-only" />
            <strong>只读</strong>
            <span>仅做本地零污染索引与浏览，绝不改动原盘文件</span>
          </label>
        </div>
      </fieldset>

      <div class="dlg-foot">
        <button type="button" class="btn btn-subtle" @click="emit('close-add-mount')">取消</button>
        <button type="submit" class="btn btn-accent">
          {{ mountTab === 'create' ? '创建并挂载' : '挂载目录' }}
        </button>
      </div>
    </form>
  </dialog>

  <!-- 2. 「＋ 记一条」新建笔记弹窗 -->
  <dialog
    ref="createNoteDialogRef"
    class="assetry-dialog"
    aria-labelledby="dlg-note-title"
    closedby="any"
    @close="emit('close-create-note')"
    @pointerdown="handleBackdropPointerDown($event, createNoteDialogRef)"
    @pointerup="handleBackdropPointerUp($event, createNoteDialogRef, () => emit('close-create-note'))"
  >
    <div class="dlg-head">
      <h1 id="dlg-note-title" class="dlg-title">记一条笔记</h1>
      <button type="button" class="icon-btn" aria-label="关闭" @click="emit('close-create-note')">
        <IconSvg name="close" :size="15" />
      </button>
    </div>

    <form class="dlg-body" @submit.prevent="submitNoteForm">
      <label class="dlg-field">
        <span>标题</span>
        <input
          v-model="noteTitle"
          type="text"
          class="dlg-input"
          :placeholder="noteJournalToday ? '留空自动使用今日日期标题' : '输入笔记标题…'"
          autofocus
        />
      </label>

      <label class="dlg-field">
        <span>正文（支持 Markdown）</span>
        <textarea
          v-model="noteBody"
          rows="5"
          class="dlg-textarea scroller"
          placeholder="记录灵感、摘录或待办…"
        />
      </label>

      <div class="dlg-row-2">
        <label class="dlg-field">
          <span>落入文件夹</span>
          <select v-model="noteMountUid" class="dlg-input">
            <option value="">默认收件箱</option>
            <option v-for="m in writableMounts" :key="m.uid" :value="m.uid">
              {{ m.name }}
            </option>
          </select>
        </label>

        <label class="dlg-field">
          <span>标签（空格或逗号分隔）</span>
          <input v-model="noteTagsRaw" type="text" class="dlg-input" placeholder="灵感, 设计" />
        </label>
      </div>

      <label class="checkbox-row">
        <input v-model="noteJournalToday" type="checkbox" />
        <span>作为「今天日记」创建或追加</span>
      </label>

      <div class="dlg-foot">
        <button type="button" class="btn btn-subtle" @click="emit('close-create-note')">取消</button>
        <button type="submit" class="btn btn-primary">保存笔记</button>
      </div>
    </form>
  </dialog>

  <!-- 3. 保存为智能视图弹窗 -->
  <dialog
    ref="smartViewDialogRef"
    class="assetry-dialog"
    aria-labelledby="dlg-sv-title"
    closedby="any"
    @close="emit('close-save-smart-view')"
    @pointerdown="handleBackdropPointerDown($event, smartViewDialogRef)"
    @pointerup="handleBackdropPointerUp($event, smartViewDialogRef, () => emit('close-save-smart-view'))"
  >
    <div class="dlg-head">
      <h1 id="dlg-sv-title" class="dlg-title">保存为智能视图</h1>
      <button type="button" class="icon-btn" aria-label="关闭" @click="emit('close-save-smart-view')">
        <IconSvg name="close" :size="15" />
      </button>
    </div>

    <form class="dlg-body" @submit.prevent="submitSmartViewForm">
      <p class="dlg-desc">
        保存当前搜索关键词与筛选组合，随时在左侧栏一键还原。
      </p>
      <div class="summary-pill">{{ smartViewSummary }}</div>

      <label class="dlg-field">
        <span>视图名称</span>
        <input
          v-model="smartViewName"
          type="text"
          class="dlg-input"
          placeholder="例如：本周生图参考、Go 设计文档"
          autofocus
          required
        />
      </label>

      <div class="dlg-foot">
        <button type="button" class="btn btn-subtle" @click="emit('close-save-smart-view')">取消</button>
        <button type="submit" class="btn btn-accent">保存视图</button>
      </div>
    </form>
  </dialog>

  <!-- 4. 删除二次确认弹窗（安全按钮「取消」默认获得 autofocus） -->
  <dialog
    ref="deleteDialogRef"
    class="assetry-dialog"
    aria-labelledby="dlg-del-title"
    @close="emit('close-delete-confirm')"
  >
    <div class="dlg-head">
      <h1 id="dlg-del-title" class="dlg-title">确认移入废纸篓</h1>
      <button type="button" class="icon-btn" aria-label="关闭" @click="emit('close-delete-confirm')">
        <IconSvg name="close" :size="15" />
      </button>
    </div>

    <div v-if="deleteConfirm" class="dlg-body">
      <p class="dlg-desc">
        {{
          deleteConfirm.message ||
          (deleteConfirm.pendingCount && deleteConfirm.pendingCount > 1
            ? `确定将选中的 ${deleteConfirm.pendingCount} 个条目移入废纸篓？`
            : `确定将「${deleteConfirm.pendingTitle || '当前条目'}」移入废纸篓？`)
        }}
      </p>
      <p class="dlg-sub-note">移入后可按 ⌘Z 单次撤回。</p>

      <div class="dlg-foot">
        <button
          type="button"
          class="btn btn-subtle"
          autofocus
          @click="emit('close-delete-confirm')"
        >
          取消
        </button>
        <button type="button" class="btn btn-danger" @click="submitDeleteConfirm">
          确认移入废纸篓
        </button>
      </div>
    </div>
  </dialog>
</template>

<style scoped>
.dlg-head {
  padding: 14px 16px;
  border-bottom: 1px solid var(--line-subtle);
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.dlg-title {
  margin: 0;
  font-size: 15px;
  font-weight: 620;
  color: var(--ink);
}

.dlg-tabs {
  display: flex;
  gap: 6px;
  padding: 10px 16px 0;
}

.dlg-tab {
  flex: 1;
  height: 32px;
  border-radius: var(--radius-sm);
  background: var(--soft);
  color: var(--muted);
  font-size: 12.5px;
  font-weight: 540;
}

.dlg-tab.is-active {
  background: var(--ink);
  color: var(--surface);
}

.dlg-body {
  padding: 16px;
  display: flex;
  flex-direction: column;
  gap: 13px;
}

.dlg-desc {
  margin: 0;
  font-size: 13px;
  color: var(--ink-secondary);
  line-height: 1.55;
}

.dlg-sub-note {
  margin: -4px 0 0;
  font-size: 12px;
  color: var(--muted);
}

.summary-pill {
  padding: 8px 10px;
  border-radius: var(--radius-sm);
  background: var(--paper);
  border: 1px solid var(--line);
  font-size: 12px;
  color: var(--ink-secondary);
}

.dlg-field {
  display: flex;
  flex-direction: column;
  gap: 5px;
  font-size: 12px;
  color: var(--muted);
}

.dlg-input,
.dlg-textarea {
  width: 100%;
  border: 1px solid var(--line);
  border-radius: var(--radius-sm);
  background: var(--paper);
  padding: 7px 10px;
  font-size: 13px;
  color: var(--ink);
}

.dlg-input:focus,
.dlg-textarea:focus {
  background: var(--surface);
  border-color: var(--accent);
  outline: none;
}

.dlg-textarea {
  resize: vertical;
  line-height: 1.6;
}

.dlg-row-2 {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 10px;
}

.cap-fieldset {
  border: 0;
  margin: 0;
  padding: 0;
}

.dlg-legend {
  font-size: 12px;
  color: var(--muted);
  margin-bottom: 6px;
}

.cap-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
}

.cap-option {
  padding: 10px;
  border-radius: var(--radius-md);
  border: 1px solid var(--line);
  background: var(--paper);
  cursor: pointer;
  display: flex;
  flex-direction: column;
  gap: 3px;
}

.cap-option strong {
  font-size: 12.5px;
  color: var(--ink);
}

.cap-option span {
  font-size: 11px;
  color: var(--muted);
  line-height: 1.45;
}

.cap-option.is-active {
  border-color: var(--accent);
  background: var(--accent-soft);
}

.checkbox-row {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  font-size: 12.5px;
  color: var(--ink-secondary);
  cursor: pointer;
}

.dlg-foot {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 4px;
}
</style>
