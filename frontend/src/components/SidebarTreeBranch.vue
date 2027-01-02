<script setup lang="ts">
import { computed } from 'vue'
import type { TreeNodeDTO } from '../types/ipc'
import { treeNodeExpandedStyle } from '../utils/drawerTree'
import IconSvg from './IconSvg.vue'

defineOptions({ name: 'SidebarTreeBranch' })
const props = defineProps<{
  mountUid: string
  node: TreeNodeDTO
  depth: number
  activeMountUid: string
  activeSubPath: string
  isExpanded: (mountUid: string, node: TreeNodeDTO) => boolean
  onNodeClick: (mountUid: string, node: TreeNodeDTO, ev?: MouseEvent | KeyboardEvent) => void
  onNodeKeydown: (ev: KeyboardEvent, mountUid: string, node: TreeNodeDTO) => void
}>()

const children = computed(() => Array.isArray(props.node.children) ? props.node.children : [])
const expanded = computed(() => children.value.length > 0 && props.isExpanded(props.mountUid, props.node))
const isActive = computed(() => props.activeMountUid === props.mountUid && props.activeSubPath === props.node.path)
</script>

<template>
  <div class="folder-branch">
    <button
      type="button"
      class="nav-row sub-row"
      :class="{ 'is-third': depth >= 2, 'is-active': isActive }"
      :title="node.path"
      :aria-expanded="children.length ? expanded : undefined"
      @click="onNodeClick(mountUid, node, $event)"
      @keydown="onNodeKeydown($event, mountUid, node)"
    >
      <IconSvg :name="expanded ? 'folder-open' : 'folder'" :size="16" />
      <span class="row-label">{{ node.name }}</span><span class="row-count">{{ node.totalCount }}</span>
    </button>
    <div v-if="expanded" class="subtree" :class="{ 'is-compact': treeNodeExpandedStyle(depth, expanded) }">
      <SidebarTreeBranch
        v-for="child in children"
        :key="child.path"
        :mount-uid="mountUid"
        :node="child"
        :depth="depth + 1"
        :active-mount-uid="activeMountUid"
        :active-sub-path="activeSubPath"
        :is-expanded="isExpanded"
        :on-node-click="onNodeClick"
        :on-node-keydown="onNodeKeydown"
      />
    </div>
  </div>
</template>

<style scoped>
/* 子组件内元素必须在本文件 scoped 样式中完整声明（父组件 scoped 规则不会作用于子组件内部元素） */
.folder-branch { position: relative; padding-left: var(--indent, 20px); }
.subtree { --indent: 20px; --axis: calc(var(--ds-space-sm) + var(--ds-size-xs) / 2); }
.subtree.is-compact { --indent: 12px; --axis: calc(var(--indent) * 0.9); }
.folder-branch:not(:last-child)::before, .sub-row::after {
  content: ''; position: absolute; top: 0; pointer-events: none;
  border-left: 1px solid var(--directory-line);
}
.folder-branch:not(:last-child)::before { left: var(--axis); bottom: 0; }
.sub-row::after {
  left: calc(var(--axis) - var(--indent)); height: 50%; width: var(--ds-space-md);
  border-bottom: 1px solid var(--directory-line); border-bottom-left-radius: var(--ds-radius-xs);
}
.folder-branch:not(:last-child) > .sub-row::after { height: var(--ds-space-md); top: calc(50% - var(--ds-space-md)); }
.is-compact > .folder-branch:not(:last-child) > .sub-row::after { width: calc(var(--indent) - var(--axis) + var(--ds-space-sm)); }
.nav-row { --sidebar-fill: transparent; position: relative; isolation: isolate; width: 100%; min-height: var(--ds-size-sm); padding: 0 var(--ds-space-sm); border-radius: var(--ds-radius-md); display: flex; align-items: center; justify-content: flex-start; gap: var(--ds-space-sm); text-align: left; color: var(--ds-foreground-secondary); transition: color var(--ds-duration-fast) var(--ds-easing-standard), transform var(--ds-duration-release) var(--ds-easing-spring-ui); }
.nav-row::before { content: ''; position: absolute; inset: 0; z-index: -1; border-radius: inherit; background: var(--sidebar-fill); transition: background-color var(--ds-duration-fast) var(--ds-easing-standard); }
.nav-row:hover { --sidebar-fill: var(--ds-surface-primary); color: var(--ds-foreground-primary); }
.nav-row.is-active { --sidebar-fill: var(--ds-nav-selected); color: var(--ds-foreground-primary); font-weight: var(--ds-weight-medium); }
.nav-row > :deep(.icon-svg) { color: var(--ds-foreground-tertiary); }
.nav-row.is-active > :deep(.icon-svg) { color: var(--ds-foreground-primary); }
.sub-row { min-width: 0; overflow: hidden; }
.row-label { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-body); line-height: var(--ds-leading-small); }
.row-count { flex: none; min-width: 20px; margin-left: auto; padding-left: var(--ds-space-xs); text-align: right; font-size: var(--ds-text-mini); font-weight: var(--ds-weight-regular); font-variant-numeric: tabular-nums; color: var(--ds-foreground-tertiary); }
.sub-row:not(:hover, .is-active) { color: var(--directory-child); }
.sub-row.is-third:not(:hover, .is-active) { color: var(--directory-leaf); }
.sub-row.is-active .row-count { color: var(--ds-foreground-primary); }
.sub-row.is-active { font-weight: var(--ds-weight-semibold); }
</style>
