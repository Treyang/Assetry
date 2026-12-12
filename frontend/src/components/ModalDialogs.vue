<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { assetryClient } from '../api/client'
import type { MountCapability, MountDTO } from '../types/ipc'
import { isMountWritable } from '../utils/format'
import { useNativeDialog } from '../utils/dialog'
import IconSvg from './IconSvg.vue'
export interface PendingDeleteConfirm { itemIds: string[]; pendingTitle?: string; pendingCount?: number; message?: string }
const props = defineProps<{
  addMountOpen: boolean; createNoteOpen: boolean; saveSmartViewOpen: boolean
  deleteConfirm: PendingDeleteConfirm | null; mounts: MountDTO[]; defaultMountUid: string
  smartViewSummary: string; libraryReadOnly: boolean; initialJournal?: boolean
}>()
const emit = defineEmits<{
  'close-add-mount': []; 'submit-create-workspace': [payload: { name: string; parentDir?: string; capability: MountCapability }]
  'submit-add-mount': [payload: { path: string; name?: string; capability: MountCapability }]
  'close-create-note': []; 'submit-create-note': [payload: { mountUid?: string; title: string; body: string; tags: string[]; journalToday: boolean }]
  'close-save-smart-view': []; 'submit-save-smart-view': [name: string]
  'close-delete-confirm': []; 'confirm-delete': [itemIds: string[]]; toast: [message: string]
}>()
const mountDialog = useNativeDialog(() => props.addMountOpen)
const noteDialog = useNativeDialog(() => props.createNoteOpen)
const smartDialog = useNativeDialog(() => props.saveSmartViewOpen)
const deleteDialog = useNativeDialog(() => props.deleteConfirm !== null)
const mountTab = ref<'create' | 'attach'>('create')
const workspaceName = ref('')
const workspaceParent = ref('')
const attachPath = ref('')
const attachName = ref('')
const capability = ref<MountCapability>('read_write')
const title = ref('')
const body = ref('')
const tags = ref('')
const noteMount = ref('')
const journalToday = ref(false)
const smartViewName = ref('')
const writableMounts = computed(() => props.mounts.filter((mount) => mount.kind !== 'system_collections' && isMountWritable(mount)))
const dlgTabsRef = ref<HTMLElement | null>(null)
const dlgTabsPillStyle = ref<Record<string, string> | null>(null)
async function measureDlgTabsPill() {
  const container = dlgTabsRef.value
  if (!container || !props.addMountOpen) { dlgTabsPillStyle.value = null; return }
  await nextTick()
  const active = container.querySelector<HTMLElement>('button[aria-pressed="true"]')
  if (!active || active.offsetWidth <= 0) { dlgTabsPillStyle.value = null; return }
  dlgTabsPillStyle.value = {
    width: `${active.offsetWidth}px`,
    height: `${active.offsetHeight}px`,
    transform: `translateX(${active.offsetLeft}px)`,
    top: `${active.offsetTop}px`,
  }
}
watch(mountTab, () => void measureDlgTabsPill())
watch(() => props.addMountOpen, (open) => { if (open) void measureDlgTabsPill() })
onMounted(() => void measureDlgTabsPill())
watch(() => props.addMountOpen, (open) => { if (open) { mountTab.value = 'create'; workspaceName.value = ''; workspaceParent.value = ''; attachPath.value = ''; attachName.value = ''; capability.value = 'read_write' } })
watch(() => props.createNoteOpen, (open) => { if (open) { title.value = ''; body.value = ''; tags.value = ''; journalToday.value = Boolean(props.initialJournal); noteMount.value = writableMounts.value.some((mount) => mount.uid === props.defaultMountUid) ? props.defaultMountUid : writableMounts.value[0]?.uid ?? '' } })
watch(() => props.saveSmartViewOpen, (open) => { if (open) smartViewName.value = '' })
async function pick(target: 'workspace' | 'attach') {
  try { const path = await assetryClient.pickDirectory(target === 'attach' ? '选择要挂载的文件夹' : '选择工作区父目录'); if (path) { if (target === 'attach') attachPath.value = path; else workspaceParent.value = path } }
  catch (error) { emit('toast', error instanceof Error ? error.message : '选择目录失败') }
}
function submitMount() {
  if (mountTab.value === 'create' && workspaceName.value.trim()) emit('submit-create-workspace', { name: workspaceName.value.trim(), parentDir: workspaceParent.value.trim() || undefined, capability: capability.value })
  else if (mountTab.value === 'attach' && attachPath.value.trim()) emit('submit-add-mount', { path: attachPath.value.trim(), name: attachName.value.trim() || undefined, capability: capability.value })
}
function onMountTabKeydown(event: KeyboardEvent) {
  if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return
  event.preventDefault()
  mountTab.value = mountTab.value === 'create' ? 'attach' : 'create'
  void nextTick(() => dlgTabsRef.value?.querySelector<HTMLButtonElement>('button[aria-pressed="true"]')?.focus())
}
function submitNote() {
  if (!journalToday.value && !title.value.trim() && !body.value.trim()) return
  emit('submit-create-note', { mountUid: noteMount.value || undefined, title: title.value.trim(), body: body.value, tags: tags.value.split(/[,，\s]+/).map((tag) => tag.trim().replace(/^#/, '')).filter(Boolean), journalToday: journalToday.value })
}
</script>

<template>
  <dialog :ref="mountDialog.dialogRef" class="assetry-dialog" aria-labelledby="mount-title" closedby="any" @close="emit('close-add-mount')" @pointerdown="mountDialog.outsideDown" @pointerup="mountDialog.outsideUp"><header class="dlg-head"><h1 id="mount-title">添加文件夹</h1><button type="button" class="icon-btn" aria-label="关闭" @click="emit('close-add-mount')"><IconSvg name="close" /></button></header><div ref="dlgTabsRef" class="dlg-tabs ds-segments" role="group" aria-label="文件夹添加方式" @keydown="onMountTabKeydown"><span v-if="dlgTabsPillStyle" class="ds-segment-pill" aria-hidden="true" :style="dlgTabsPillStyle" /><button type="button" :class="{ 'is-active': mountTab === 'create' }" :aria-pressed="mountTab === 'create'" @click="mountTab = 'create'">新建工作区</button><button type="button" :class="{ 'is-active': mountTab === 'attach' }" :aria-pressed="mountTab === 'attach'" @click="mountTab = 'attach'">挂载已有目录</button></div><form class="dlg-body" @submit.prevent="submitMount"><template v-if="mountTab === 'create'"><label>工作区名称<input v-model="workspaceName" autofocus required /></label><label>父目录（可选）<div class="path-input"><input v-model="workspaceParent" placeholder="默认 workspaces" /><button type="button" class="btn btn-subtle" @click="pick('workspace')">选择文件夹</button></div></label></template><template v-else><label>本地目录<div class="path-input"><input v-model="attachPath" autofocus required /><button type="button" class="btn btn-subtle" @click="pick('attach')">选择文件夹</button></div></label><label>显示名称（可选）<input v-model="attachName" /></label></template><fieldset><legend>目录权限</legend><div class="cap-grid"><label :class="{ 'is-active': capability === 'read_write' }"><input v-model="capability" type="radio" value="read_write" class="sr-only" /><strong>可写</strong></label><label :class="{ 'is-active': capability === 'read_only' }"><input v-model="capability" type="radio" value="read_only" class="sr-only" /><strong>只读</strong></label></div></fieldset><footer class="dlg-foot"><button type="button" class="btn btn-subtle" @click="emit('close-add-mount')">取消</button><button type="submit" class="btn btn-primary" :disabled="libraryReadOnly">{{ mountTab === 'create' ? '创建并挂载' : '挂载目录' }}</button></footer></form></dialog>

  <dialog :ref="noteDialog.dialogRef" class="assetry-dialog" aria-labelledby="note-title" closedby="any" @close="emit('close-create-note')" @pointerdown="noteDialog.outsideDown" @pointerup="noteDialog.outsideUp"><header class="dlg-head"><h1 id="note-title">记一条</h1><button type="button" class="icon-btn" aria-label="关闭" @click="emit('close-create-note')"><IconSvg name="close" /></button></header><form class="dlg-body" @submit.prevent="submitNote"><label>标题<input v-model="title" autofocus /></label><label>正文<textarea v-model="body" rows="6" /></label><div class="form-grid"><label>文件夹<select v-model="noteMount"><option value="">默认收件箱</option><option v-for="mount in writableMounts" :key="mount.uid" :value="mount.uid">{{ mount.name }}</option></select></label><label>标签<input v-model="tags" /></label></div><label class="checkbox-row"><input v-model="journalToday" type="checkbox" />写入今日日记</label><footer class="dlg-foot"><button type="button" class="btn btn-subtle" @click="emit('close-create-note')">取消</button><button type="submit" class="btn btn-primary" :disabled="libraryReadOnly">{{ journalToday ? '写入今日日记' : '保存笔记' }}</button></footer></form></dialog>

  <dialog :ref="smartDialog.dialogRef" class="assetry-dialog" aria-labelledby="smart-title" closedby="any" @close="emit('close-save-smart-view')" @pointerdown="smartDialog.outsideDown" @pointerup="smartDialog.outsideUp"><header class="dlg-head"><h1 id="smart-title">保存智能视图</h1><button type="button" class="icon-btn" aria-label="关闭" @click="emit('close-save-smart-view')"><IconSvg name="close" /></button></header><form class="dlg-body" @submit.prevent="smartViewName.trim() && emit('submit-save-smart-view', smartViewName.trim())"><p class="summary-pill">{{ smartViewSummary }}</p><label>视图名称<input v-model="smartViewName" autofocus required /></label><footer class="dlg-foot"><button type="button" class="btn btn-subtle" @click="emit('close-save-smart-view')">取消</button><button type="submit" class="btn btn-primary">保存视图</button></footer></form></dialog>

  <dialog :ref="deleteDialog.dialogRef" class="assetry-dialog" aria-labelledby="delete-title" closedby="closerequest" @close="emit('close-delete-confirm')"><header class="dlg-head"><h1 id="delete-title">确认移入废纸篓</h1><button type="button" class="icon-btn" aria-label="关闭" @click="emit('close-delete-confirm')"><IconSvg name="close" /></button></header><div class="dlg-body"><p>{{ deleteConfirm?.message || `确认将「${deleteConfirm?.pendingTitle || '当前条目'}」移入废纸篓？` }}</p><footer class="dlg-foot"><button type="button" class="btn btn-subtle" autofocus @click="emit('close-delete-confirm')">取消</button><button type="button" class="btn btn-danger" @click="deleteConfirm && emit('confirm-delete', deleteConfirm.itemIds)">确认移入废纸篓</button></footer></div></dialog>
</template>

<style scoped>
.dlg-head { display: flex; justify-content: space-between; align-items: center; padding: 20px 24px 16px; }
.dlg-head h1 { margin: 0; font-size: var(--ds-text-title); font-weight: var(--ds-weight-semibold); text-wrap: balance; }
.dlg-tabs { position: relative; padding: 8px 24px 0; display: flex; gap: 4px; }
.dlg-tabs .ds-segment-pill { top: 8px; height: 36px; border-radius: var(--ds-radius-md); background: var(--ds-foreground-primary); }
.dlg-tabs button { flex: 1; min-height: 36px; padding: 8px; border-radius: var(--ds-radius-md); color: var(--ds-foreground-secondary); }
.dlg-tabs button.is-active { color: var(--ds-background-elevated); }
.dlg-body { padding: 24px; display: flex; flex-direction: column; gap: 20px; overflow-y: auto; }
.dlg-body > label, .form-grid label { display: flex; flex-direction: column; gap: 8px; color: var(--ds-foreground-secondary); font-size: var(--ds-text-small); }
.dlg-body input:not([type='radio'], [type='checkbox']), .dlg-body textarea, .dlg-body select { background: var(--ds-background-primary); border: var(--ds-border-width) solid var(--ds-border-strong); border-radius: var(--ds-radius-md); padding: 8px 12px; min-width: 0; width: 100%; color: var(--ds-foreground-primary); font-size: var(--ds-text-body); }
.dlg-body .btn { border-radius: var(--ds-radius-md); }
.dlg-body textarea { resize: vertical; line-height: 1.6; }
.path-input { display: flex; gap: 8px; }
.path-input .btn { font-size: var(--ds-text-mini); flex-shrink: 0; }
.form-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; }
.dlg-body fieldset { border: 0; padding: 0; margin: 0; }
.dlg-body legend { font-size: var(--ds-text-small); color: var(--ds-foreground-secondary); margin-bottom: 8px; }
.cap-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 8px; }
.cap-grid label { display: flex; align-items: center; justify-content: center; padding: 12px; border: var(--ds-border-width) solid var(--ds-border-strong); border-radius: var(--ds-radius-md); cursor: pointer; }
.cap-grid label.is-active { background: var(--ds-accent-tint); border-color: var(--ds-accent); color: var(--ds-accent-foreground); }
.cap-grid strong { font-size: var(--ds-text-body); font-weight: var(--ds-weight-medium); }
.dlg-foot { display: flex; justify-content: flex-end; gap: 8px; padding-top: 4px; }
.checkbox-row { flex-direction: row !important; align-items: center; gap: 8px; line-height: 1.6; color: var(--ds-foreground-primary) !important; }
.summary-pill { padding: 8px 12px; border-radius: var(--ds-radius-md); background: var(--ds-surface-primary); color: var(--ds-foreground-secondary); margin: 0; font-size: var(--ds-text-mini); text-wrap: pretty; }
.dlg-body p { margin: 0; line-height: 1.6; }
</style>
