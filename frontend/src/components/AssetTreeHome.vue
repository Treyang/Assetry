<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { assetryClient, isDesktopConnected } from '../api/client'
import type { AssetTreeNodeDTO } from '../types/ipc'
import { useItemDragOut } from '../composables/useItemDragOut'
import { branchAssets, treeItem, treeSeason, type TreeItem } from '../utils/assetTree'
import AssetTreeCanvas from './AssetTreeCanvas.vue'
import IconSvg from './IconSvg.vue'

const props = defineProps<{ refreshKey?: string | number; selectedItemId?: string | null; libraryReadOnly?: boolean }>()
const emit = defineEmits<{ 'select-asset': [itemId: string]; 'open-asset': [itemId: string]; 'quick-look': [itemId: string]; 'show-all': []; 'clear-selection': []; toast: [message: string] }>()
const rawNodes = ref<AssetTreeNodeDTO[]>([]), loading = ref(false), editing = ref(false), branchDraft = ref(''), branchFormOpen = ref(false)
const persistedOpened = new Set<string>(), opened = ref<Set<string>>(new Set(persistedOpened)), selectedNodeId = ref(''), season = ref(treeSeason(new Date()))
const treeRows = computed<TreeItem[]>(() => rawNodes.value.map(treeItem))
const gallery = ref<string | null>(null)
const cards = computed(() => gallery.value === null ? [] : branchAssets(rawNodes.value, gallery.value))
const back = ref<HTMLButtonElement>()
const canvas = ref<InstanceType<typeof AssetTreeCanvas>>()
const { onDragPointerDown } = useItemDragOut({ displayed: () => true, onError: message => emit('toast', message) })
let camera: ReturnType<InstanceType<typeof AssetTreeCanvas>['snapshot']> | undefined
async function showGallery(parent: string) {
  camera = canvas.value?.snapshot()
  gallery.value = parent
  await nextTick()
  back.value?.focus()
}
async function closeGallery() {
  const id = '~' + gallery.value
  gallery.value = null
  await nextTick()
  canvas.value?.$el.querySelector('[data-id="' + CSS.escape(id) + '"]')?.focus({ preventScroll: true })
  if (camera) canvas.value?.restore(camera)
}
function quickLook(item: TreeItem) {
  const id = rawNodes.value.find(n => n.id === item.id)?.itemId
  if (id) emit('quick-look', id)
}
function onDragAsset(event: PointerEvent, item: TreeItem) {
  const id = rawNodes.value.find(n => n.id === item.id)?.itemId
  if (id) onDragPointerDown(event, { itemId: id, allowButton: true })
}
const hasCuratedAssets = computed(() => rawNodes.value.some((n) => n.nodeKind === 'asset' && (n.versions?.length ?? 0) > 0))
const syncSelected = (id?: string | null) => { selectedNodeId.value = (id ? rawNodes.value.find((n) => n.itemId === id)?.id : '') ?? '' }
let request = 0
async function loadTree() {
  const seq = ++request
  if (!isDesktopConnected()) { rawNodes.value = []; return }
  loading.value = true
  try {
    const result = await assetryClient.getAssetTree()
    if (seq !== request) return
    rawNodes.value = result.nodes ?? []
    syncSelected(props.selectedItemId)
    if (props.selectedItemId && !selectedNodeId.value) emit('clear-selection')
    if (gallery.value !== null && !cards.value.length) await closeGallery()
  } catch (e) {
    if (seq === request) emit('toast', e instanceof Error ? e.message : '读取资产树失败')
  } finally {
    if (seq === request) loading.value = false
  }
}
onMounted(() => { void loadTree() })
watch(() => props.refreshKey, () => { void loadTree() })
watch(() => props.selectedItemId, syncSelected)
function onToggle(id: string) { const next = new Set(opened.value); if (next.has(id)) { next.delete(id); persistedOpened.delete(id) } else { next.add(id); persistedOpened.add(id) }; opened.value = next }
const onPick = (item: TreeItem) => { selectedNodeId.value = item.id; const id = rawNodes.value.find((n) => n.id === item.id)?.itemId; if (id) emit('select-asset', id) }
const onPreview = (item: TreeItem) => { const id = rawNodes.value.find((n) => n.id === item.id)?.itemId; if (id) emit('open-asset', id) }
async function onMove(id: string, parent: string, before: string) {
  if (props.libraryReadOnly) return
  try { await assetryClient.moveTreeNode({ id, targetParentId: parent, beforeId: before }); await loadTree() }
  catch (e) { emit('toast', e instanceof Error ? e.message : '调整顺序失败') }
}
async function createBranch() {
  const name = branchDraft.value.trim(); if (!name || props.libraryReadOnly) return
  try { await assetryClient.createTreeBranch({ parentId: '', name }); branchDraft.value = ''; branchFormOpen.value = false; editing.value = true; emit('toast', `已新建分支「${name}」，可拖入资产`); await loadTree() }
  catch (e) { emit('toast', e instanceof Error ? e.message : '新建分支失败') }
}
</script>
<template>
  <section class="tree-home" aria-label="个人资产树">
    <div v-if="hasCuratedAssets && gallery === null" class="tree-home-tools">
      <span class="season-pill">{{ season.name }}季</span>
      <button v-if="!libraryReadOnly" type="button" class="btn btn-subtle tool-btn" @click="branchFormOpen = !branchFormOpen"><IconSvg name="plus" :size="14" />分支</button>
      <button v-if="!libraryReadOnly" type="button" class="btn btn-subtle tool-btn" :class="{ 'is-active': editing }" :aria-pressed="editing" @click="editing = !editing">{{ editing ? '完成编排' : '编排' }}</button>
      <form v-if="branchFormOpen && !libraryReadOnly" class="branch-popover" @submit.prevent="createBranch">
        <input v-model="branchDraft" class="branch-input" placeholder="新分支名称" aria-label="新分支名称" autofocus />
        <button type="submit" class="btn btn-primary tool-btn" :disabled="!branchDraft.trim()">创建</button>
      </form>
    </div>
    <AssetTreeCanvas ref="canvas" :class="{ concealed: gallery !== null }" :inert="gallery !== null" v-if="hasCuratedAssets" :season="season" :rows="treeRows" :editing="editing" :selected="selectedNodeId" :opened="opened" @pick="onPick" @preview="onPreview" @toggle="onToggle" @gallery="showGallery" @quick-look="quickLook" @drag-asset="onDragAsset" @move="onMove" @blank="selectedNodeId = ''" />
    <div v-else class="tree-empty"><div class="tree-empty-card">
      <IconSvg name="tree" :size="28" /><h2>还没有精选资产</h2>
      <p>{{ loading ? '正在读取资产树…' : '挂载和扫描不会自动上树。去资料里选中想反复使用的内容，点「标为精选」就会长到这里。' }}</p>
      <div class="tree-empty-actions"><button type="button" class="btn btn-primary" @click="emit('show-all')">去资料中选择</button></div>
    </div></div>
    <section v-if="gallery !== null" class="branch-gallery" aria-label="分支画廊" @keydown.esc.stop.prevent="closeGallery">
      <button ref="back" class="btn btn-subtle tool-btn" @click="closeGallery"><IconSvg name="tree" :size="16" />返回资产树</button>
      <div class="branch-cards scroller">
        <button v-for="card in cards" :key="card.id" class="branch-card" :aria-label="card.name" :aria-pressed="selectedNodeId === card.id"
          @click="emit('select-asset', card.itemId)" @dblclick="emit('open-asset', card.itemId)"
          @keydown.enter.stop.prevent="!$event.repeat && emit('open-asset', card.itemId)"
          @keydown.space.stop.prevent="!$event.repeat && emit('quick-look', card.itemId)"
          @dragstart.prevent @pointerdown="onDragPointerDown($event, { itemId: card.itemId, allowButton: true })">
          <img v-if="card.version?.mediaUrl" :key="card.version.snapshotSha" :src="card.version.mediaUrl" draggable="false" loading="lazy" :alt="card.name + ' · 无法预览此快照'" />
          <span v-else>{{ card.name }}<br>{{ card.version ? 'V' + card.version.versionNum : '展示版缺失' }}</span>
        </button>
      </div>
    </section>
  </section>
</template>
<style scoped>
.concealed { visibility: hidden; }
.branch-gallery { position: absolute; inset: 0; display: flex; flex-direction: column; gap: 12px; padding: 16px; }
.branch-gallery > button { align-self: flex-start; }
.branch-cards { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(160px, 100%), 1fr)); grid-auto-rows: 160px; min-height: 0; gap: 8px; overflow-y: auto; align-content: start; }
.branch-card { border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-lg); overflow: hidden; background: var(--ds-background-elevated); width: 100%; height: 100%; min-width: 0; color: var(--ds-foreground-primary); }
.branch-card[aria-pressed="true"] { border-color: var(--ds-accent); }
.branch-card img { width: 100%; height: 100%; object-fit: cover; }
.branch-card span { display: block; padding: 12px; overflow-wrap: anywhere; }
.tree-home { --tree-page-offset: 40px; position: relative; flex: 1; min-width: 0; min-height: 0; width: 100%; height: 100%; display: flex; flex-direction: column; background: var(--ds-background-primary); overflow: hidden; }
.tree-home:has(.branch-popover) { --tree-page-offset: 88px; }
.tree-home-tools { position: absolute; top: 14px; right: 14px; z-index: 6; display: flex; align-items: center; gap: 6px; }
.season-pill { font-size: var(--ds-text-micro); color: var(--ds-foreground-secondary); padding: 4px 8px; border-radius: var(--ds-radius-full); border: var(--ds-border-width) solid var(--ds-border-subtle); background: color-mix(in srgb, var(--ds-background-elevated) 90%, transparent); }
.tool-btn { min-height: 28px; height: 28px; padding: 0 10px; font-size: var(--ds-text-mini); gap: 4px; } .tool-btn.is-active { border-color: var(--ds-accent); color: var(--ds-accent-foreground); background: var(--ds-accent-tint); }
.branch-popover { position: absolute; top: calc(100% + 6px); right: 0; display: flex; align-items: center; gap: 6px; padding: 6px; border-radius: var(--ds-radius-lg); background: var(--ds-background-elevated); border: var(--ds-border-width) solid var(--ds-border-subtle); box-shadow: var(--ds-shadow-menu); }
.branch-input { width: 148px; height: 28px; padding: 0 8px; border-radius: var(--ds-radius-md); border: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-background-primary); color: var(--ds-foreground-primary); font-size: var(--ds-text-mini); }
.tree-empty { flex: 1; display: grid; place-items: center; padding: 32px; } .tree-empty-card { max-width: 360px; display: flex; flex-direction: column; align-items: center; text-align: center; gap: 10px; color: var(--ds-foreground-secondary); }
.tree-empty-card h2 { margin: 4px 0 0; font-size: 16px; font-weight: var(--ds-weight-semibold); color: var(--ds-foreground-primary); } .tree-empty-card p { margin: 0; font-size: var(--ds-text-small); line-height: 1.65; color: var(--ds-foreground-secondary); } .tree-empty-actions { margin-top: 6px; }
</style>
