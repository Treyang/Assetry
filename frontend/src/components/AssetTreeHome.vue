<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { assetryClient, isDesktopConnected } from '../api/client'
import type { AssetTreeNodeDTO } from '../types/ipc'
import { treeSeason, type TreeItem } from '../utils/assetTree'
import AssetTreeCanvas from './AssetTreeCanvas.vue'
import IconSvg from './IconSvg.vue'

const props = defineProps<{ refreshKey?: string | number; selectedItemId?: string | null; libraryReadOnly?: boolean }>()
const emit = defineEmits<{
  'select-asset': [itemId: string]
  'open-asset': [itemId: string]
  'show-all': []
  toast: [message: string]
}>()

const rawNodes = ref<AssetTreeNodeDTO[]>([])
const loading = ref(false)
const editing = ref(false)
const branchDraft = ref('')
const branchFormOpen = ref(false)
const persistedOpened = new Set<string>()
const opened = ref<Set<string>>(new Set(persistedOpened))
const selectedNodeId = ref('')
const season = ref(treeSeason(new Date()))

const treeRows = computed<TreeItem[]>(() => rawNodes.value.map((n) => ({
  id: n.id,
  parent: n.parentId,
  name: n.name,
  kind: n.nodeKind === 'branch' ? 'branch' : (n.assetKind === 'image' ? 'image' : n.assetKind === 'code' ? 'code' : 'note'),
  usage: n.usageHint,
  pin: n.pinnedVersion && n.pinnedVersion > 0 ? n.pinnedVersion : undefined,
  offline: n.offline,
  source: n.sourceLabel,
  versions: (n.versions ?? []).map((v) => ({
    body: v.mediaUrl || v.note || `V${v.versionNum}`,
    note: v.note,
    date: v.createdAt,
  })),
})))

const hasCuratedAssets = computed(() => rawNodes.value.some((n) => n.nodeKind === 'asset' && (n.versions?.length ?? 0) > 0))

async function loadTree() {
  if (!isDesktopConnected()) { rawNodes.value = []; return }
  loading.value = true
  try {
    const resp = await assetryClient.getAssetTree()
    rawNodes.value = resp.nodes ?? []
    if (props.selectedItemId) {
      const hit = rawNodes.value.find((n) => n.itemId === props.selectedItemId)
      selectedNodeId.value = hit?.id ?? ''
    }
  } catch (e) {
    emit('toast', e instanceof Error ? e.message : '读取资产树失败')
  } finally {
    loading.value = false
  }
}

onMounted(() => { void loadTree() })
watch(() => props.refreshKey, () => { void loadTree() })
watch(() => props.selectedItemId, (id) => {
  const hit = id ? rawNodes.value.find((n) => n.itemId === id) : undefined
  selectedNodeId.value = hit?.id ?? ''
})

function onToggle(id: string) {
  const next = new Set(opened.value)
  if (next.has(id)) { next.delete(id); persistedOpened.delete(id) }
  else { next.add(id); persistedOpened.add(id) }
  opened.value = next
}

function onPick(item: TreeItem) {
  selectedNodeId.value = item.id
  const dto = rawNodes.value.find((n) => n.id === item.id)
  if (dto?.itemId) emit('select-asset', dto.itemId)
}

function onPreview(item: TreeItem) {
  const dto = rawNodes.value.find((n) => n.id === item.id)
  if (dto?.itemId) emit('open-asset', dto.itemId)
}

async function onMove(id: string, parent: string, before: string) {
  if (props.libraryReadOnly) return
  try {
    await assetryClient.moveTreeNode({ id, targetParentId: parent, beforeId: before })
    await loadTree()
  } catch (e) {
    emit('toast', e instanceof Error ? e.message : '调整顺序失败')
  }
}

async function createBranch() {
  const name = branchDraft.value.trim()
  if (!name || props.libraryReadOnly) return
  try {
    await assetryClient.createTreeBranch({ parentId: '', name })
    branchDraft.value = ''
    branchFormOpen.value = false
    emit('toast', `已新建分支「${name}」`)
    await loadTree()
  } catch (e) {
    emit('toast', e instanceof Error ? e.message : '新建分支失败')
  }
}
</script>

<template>
  <section class="tree-home" aria-label="个人资产树">
    <div v-if="hasCuratedAssets" class="tree-home-tools">
      <span class="season-pill">{{ season.name }}季</span>
      <button v-if="!libraryReadOnly" type="button" class="btn btn-subtle tool-btn" @click="branchFormOpen = !branchFormOpen">
        <IconSvg name="plus" :size="14" />分支
      </button>
      <button v-if="!libraryReadOnly" type="button" class="btn btn-subtle tool-btn" :class="{ 'is-active': editing }" :aria-pressed="editing" @click="editing = !editing">
        {{ editing ? '完成编排' : '编排' }}
      </button>
      <form v-if="branchFormOpen && !libraryReadOnly" class="branch-popover" @submit.prevent="createBranch">
        <input v-model="branchDraft" class="branch-input" placeholder="新分支名称" aria-label="新分支名称" autofocus />
        <button type="submit" class="btn btn-primary tool-btn" :disabled="!branchDraft.trim()">创建</button>
      </form>
    </div>

    <AssetTreeCanvas
      v-if="hasCuratedAssets"
      :season="season"
      :rows="treeRows"
      :editing="editing"
      :selected="selectedNodeId"
      :opened="opened"
      @pick="onPick"
      @preview="onPreview"
      @toggle="onToggle"
      @gallery="emit('show-all')"
      @move="onMove"
      @blank="selectedNodeId = ''"
    />

    <div v-else class="tree-empty">
      <div class="tree-empty-card">
        <IconSvg name="tree" :size="28" />
        <h2>还没有精选资产</h2>
        <p>{{ loading ? '正在读取资产树…' : '挂载和扫描不会自动上树。去资料里选中想反复使用的内容，点「标为精选」就会长到这里。' }}</p>
        <div class="tree-empty-actions">
          <button type="button" class="btn btn-primary" @click="emit('show-all')">去资料中选择</button>
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
.tree-home { position: relative; flex: 1; min-width: 0; min-height: 0; width: 100%; height: 100%; display: flex; flex-direction: column; background: var(--ds-background-primary); overflow: hidden; }
.tree-home-tools { position: absolute; top: 14px; right: 14px; z-index: 6; display: flex; align-items: center; gap: 6px; }
.season-pill { font-size: var(--ds-text-micro); color: var(--ds-foreground-secondary); padding: 4px 8px; border-radius: var(--ds-radius-full); border: var(--ds-border-width) solid var(--ds-border-subtle); background: color-mix(in srgb, var(--ds-background-elevated) 90%, transparent); }
.tool-btn { min-height: 28px; height: 28px; padding: 0 10px; font-size: var(--ds-text-mini); gap: 4px; }
.tool-btn.is-active { border-color: var(--ds-accent); color: var(--ds-accent-foreground); background: var(--ds-accent-tint); }
.branch-popover { position: absolute; top: calc(100% + 6px); right: 0; display: flex; align-items: center; gap: 6px; padding: 6px; border-radius: var(--ds-radius-lg); background: var(--ds-background-elevated); border: var(--ds-border-width) solid var(--ds-border-subtle); box-shadow: var(--ds-shadow-menu); }
.branch-input { width: 148px; height: 28px; padding: 0 8px; border-radius: var(--ds-radius-md); border: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-background-primary); color: var(--ds-foreground-primary); font-size: var(--ds-text-mini); }
.tree-empty { flex: 1; display: grid; place-items: center; padding: 32px; }
.tree-empty-card { max-width: 360px; display: flex; flex-direction: column; align-items: center; text-align: center; gap: 10px; color: var(--ds-foreground-secondary); }
.tree-empty-card h2 { margin: 4px 0 0; font-size: 16px; font-weight: var(--ds-weight-semibold); color: var(--ds-foreground-primary); }
.tree-empty-card p { margin: 0; font-size: var(--ds-text-small); line-height: 1.65; color: var(--ds-foreground-secondary); }
.tree-empty-actions { margin-top: 6px; }
</style>
