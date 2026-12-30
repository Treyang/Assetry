<script setup lang="ts">
import { ref, watch } from 'vue'
import type { MountCapability, MountDTO, MountViewMode } from '../types/ipc'
import { useNativeDialog } from '../utils/dialog'
import IconSvg from './IconSvg.vue'

const props = defineProps<{
  renameMount: MountDTO | null
  propsMount: MountDTO | null
  dissolveMount: MountDTO | null
  libraryReadOnly: boolean
}>()
const emit = defineEmits<{
  'close-rename': []
  'submit-rename': [payload: { mountUid: string; name: string }]
  'close-props': []
  'submit-props': [payload: { mountUid: string; name?: string; capability: MountCapability; template: MountViewMode }]
  'close-dissolve': []
  'confirm-dissolve': [payload: { mountUid: string; removeItems: boolean }]
}>()

const renameDlg = useNativeDialog(() => props.renameMount !== null)
const propsDlg = useNativeDialog(() => props.propsMount !== null)
const dissolveDlg = useNativeDialog(() => props.dissolveMount !== null)

const renameDraft = ref('')
const propName = ref('')
const propCap = ref<MountCapability>('read_write')
const propTemplate = ref<MountViewMode>('gallery')

watch(() => props.renameMount, (m) => { if (m) renameDraft.value = m.name })
watch(() => props.propsMount, (m) => {
  if (!m) return
  propName.value = m.name
  propCap.value = m.capability
  propTemplate.value = m.viewMode === 'docs' ? 'docs' : 'gallery'
})

function submitRename() {
  if (!props.renameMount || !renameDraft.value.trim()) return
  emit('submit-rename', { mountUid: props.renameMount.uid, name: renameDraft.value.trim() })
}
function submitProps() {
  if (!props.propsMount) return
  emit('submit-props', {
    mountUid: props.propsMount.uid,
    name: props.propsMount.isSystem ? undefined : (propName.value.trim() || props.propsMount.name),
    capability: propCap.value,
    template: propTemplate.value,
  })
}
</script>
<template>
  <dialog :ref="renameDlg.dialogRef" class="assetry-dialog mount-dlg" aria-labelledby="rename-mount-title" closedby="any" @close="emit('close-rename')" @pointerdown="renameDlg.outsideDown" @pointerup="renameDlg.outsideUp">
    <header class="dlg-head"><h1 id="rename-mount-title">重命名文件夹</h1><button type="button" class="icon-btn" aria-label="关闭" data-tooltip="关闭" @click="emit('close-rename')"><IconSvg name="close" /></button></header>
    <form class="dlg-body" @submit.prevent="submitRename">
      <label>显示名称<input v-model="renameDraft" autofocus required /></label>
      <footer class="dlg-foot"><button type="button" class="btn btn-subtle" @click="emit('close-rename')">取消</button><button type="submit" class="btn btn-primary" :disabled="libraryReadOnly || !renameDraft.trim()">保存</button></footer>
    </form>
  </dialog>

  <dialog :ref="propsDlg.dialogRef" class="assetry-dialog mount-dlg" aria-labelledby="props-mount-title" closedby="any" @close="emit('close-props')" @pointerdown="propsDlg.outsideDown" @pointerup="propsDlg.outsideUp">
    <header class="dlg-head"><h1 id="props-mount-title">文件夹属性</h1><button type="button" class="icon-btn" aria-label="关闭" data-tooltip="关闭" @click="emit('close-props')"><IconSvg name="close" /></button></header>
    <form class="dlg-body" @submit.prevent="submitProps">
      <label v-if="propsMount && !propsMount.isSystem">显示名称<input v-model="propName" required /></label>
      <div class="prop-path"><span class="prop-label">本地路径</span><code>{{ propsMount?.rootPath }}</code></div>
      <fieldset><legend>目录权限</legend>
        <div class="opt-grid">
          <label :class="{ 'is-active': propCap === 'read_write' }"><input v-model="propCap" type="radio" value="read_write" class="sr-only" /><strong>可写</strong></label>
          <label :class="{ 'is-active': propCap === 'read_only' }"><input v-model="propCap" type="radio" value="read_only" class="sr-only" /><strong>只读</strong></label>
        </div>
      </fieldset>
      <fieldset><legend>默认视图</legend>
        <div class="opt-grid">
          <label :class="{ 'is-active': propTemplate === 'gallery' }"><input v-model="propTemplate" type="radio" value="gallery" class="sr-only" /><strong>画廊</strong></label>
          <label :class="{ 'is-active': propTemplate === 'docs' }"><input v-model="propTemplate" type="radio" value="docs" class="sr-only" /><strong>文档</strong></label>
        </div>
      </fieldset>
      <footer class="dlg-foot"><button type="button" class="btn btn-subtle" @click="emit('close-props')">取消</button><button type="submit" class="btn btn-primary" :disabled="libraryReadOnly">保存</button></footer>
    </form>
  </dialog>

  <dialog :ref="dissolveDlg.dialogRef" class="assetry-dialog mount-dlg" aria-labelledby="dissolve-mount-title" closedby="any" @close="emit('close-dissolve')" @pointerdown="dissolveDlg.outsideDown" @pointerup="dissolveDlg.outsideUp">
    <header class="dlg-head"><h1 id="dissolve-mount-title">解散分组「{{ dissolveMount?.name }}」</h1><button type="button" class="icon-btn" aria-label="关闭" data-tooltip="关闭" @click="emit('close-dissolve')"><IconSvg name="close" /></button></header>
    <div class="dlg-body">
      <p class="dissolve-desc">请选择解散后的内容处理方式（磁盘上的原始目录不会被删除）：</p>
      <div class="dissolve-choices">
        <button type="button" class="choice-card" :disabled="libraryReadOnly" @click="dissolveMount && emit('confirm-dissolve', { mountUid: dissolveMount.uid, removeItems: false })">
          <strong>仅解散分组，保留内容在「全部」中</strong>
          <span>将分组里的内容移入默认收件箱继续保存和检索</span>
        </button>
        <button type="button" class="choice-card is-danger" :disabled="libraryReadOnly" @click="dissolveMount && emit('confirm-dissolve', { mountUid: dissolveMount.uid, removeItems: true })">
          <strong>解散分组并移除里面的内容</strong>
          <span>同时从资产库移除此分组及其中条目记录（原文件保留在磁盘）</span>
        </button>
      </div>
      <footer class="dlg-foot"><button type="button" class="btn btn-subtle" autofocus @click="emit('close-dissolve')">取消</button></footer>
    </div>
  </dialog>
</template>
<style scoped>
.mount-dlg { width: min(440px, calc(100vw - 32px)); }
.dlg-head { display: flex; justify-content: space-between; align-items: center; padding: 20px 24px 12px; }
.dlg-head h1 { margin: 0; font-size: var(--ds-text-title); font-weight: var(--ds-weight-semibold); }
.dlg-body { padding: 8px 24px 24px; display: flex; flex-direction: column; gap: 16px; }
.dlg-body > label { display: flex; flex-direction: column; gap: 8px; color: var(--ds-foreground-secondary); font-size: var(--ds-text-small); }
.dlg-body input:not([type='radio']) { background: var(--ds-background-primary); border: var(--ds-border-width) solid var(--ds-border-strong); border-radius: var(--ds-radius-md); padding: 8px 12px; width: 100%; color: var(--ds-foreground-primary); font-size: var(--ds-text-body); }
.prop-path { display: flex; flex-direction: column; gap: 4px; }
.prop-label { color: var(--ds-foreground-secondary); font-size: var(--ds-text-small); }
.prop-path code { padding: 8px 10px; border-radius: var(--ds-radius-md); background: var(--ds-surface-primary); color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); overflow-wrap: anywhere; }
.dlg-body fieldset { border: 0; padding: 0; margin: 0; }
.dlg-body legend { font-size: var(--ds-text-small); color: var(--ds-foreground-secondary); margin-bottom: 8px; }
.opt-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 8px; }
.opt-grid label { display: flex; align-items: center; justify-content: center; padding: 10px; border: var(--ds-border-width) solid var(--ds-border-strong); border-radius: var(--ds-radius-md); cursor: pointer; }
.opt-grid label.is-active { background: var(--ds-accent-tint); border-color: var(--ds-accent); color: var(--ds-accent-foreground); }
.opt-grid strong { font-size: var(--ds-text-body); font-weight: var(--ds-weight-medium); }
.dissolve-desc { margin: 0; color: var(--ds-foreground-secondary); font-size: var(--ds-text-small); line-height: 1.5; }
.dissolve-choices { display: flex; flex-direction: column; gap: 8px; }
.choice-card { width: 100%; padding: 12px 16px; border-radius: var(--ds-radius-lg); border: var(--ds-border-width) solid var(--ds-border-strong); background: var(--ds-background-primary); display: flex; flex-direction: column; align-items: flex-start; gap: 4px; text-align: left; transition: background-color var(--ds-duration-fast), border-color var(--ds-duration-fast); }
.choice-card:hover:not(:disabled) { background: var(--ds-surface-primary); border-color: var(--ds-accent); }
.choice-card strong { font-size: var(--ds-text-body); font-weight: var(--ds-weight-medium); color: var(--ds-foreground-primary); }
.choice-card span { font-size: var(--ds-text-mini); color: var(--ds-foreground-secondary); line-height: 1.4; }
.choice-card.is-danger strong { color: var(--ds-danger-foreground); }
.choice-card.is-danger:hover:not(:disabled) { background: var(--ds-danger-tint); border-color: var(--ds-danger-border); }
.dlg-foot { display: flex; justify-content: flex-end; gap: 8px; padding-top: 4px; }
</style>
