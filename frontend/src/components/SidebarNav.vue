<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import type { CollectionPlatformDTO, CountsDTO, MountCapability, MountDTO, ScopeType, TagCountDTO, TreeNodeDTO } from '../types/ipc'
import type { PluginSidebarEntry } from '../utils/pluginSlot'
import { buildPlatformNavOptions } from '../utils/format'
import type { RailSection } from './PrimaryRail.vue'
import IconSvg from './IconSvg.vue'
import SidebarTreeBranch from './SidebarTreeBranch.vue'
import { ancestorPathsOf, findTreeNodeByPath } from '../utils/drawerTree'

const props = defineProps<{
  activeSection: RailSection; counts: CountsDTO; mounts: MountDTO[]; tags: TagCountDTO[]; platforms?: CollectionPlatformDTO[]
  activeScope: ScopeType; activeMountUid: string; activeSubPath: string; activePlatform: string; activeTags: string[]
  treeByMount: Record<string, TreeNodeDTO[]>; loadingTreeMounts: Record<string, boolean>
  connected: boolean; libraryReadOnly: boolean; pluginPages?: PluginSidebarEntry[]; activePluginKey?: string
}>()
const emit = defineEmits<{
  'select-scope': [scope: ScopeType]; 'select-platform': [platform: string]; 'select-mount': [mountUid: string, subPath?: string]
  'expand-mount': [mountUid: string]; 'open-add-mount': []; 'toggle-mount-capability': [mountUid: string, next: MountCapability]
  'rescan-mount': [mountUid: string]; 'remove-mount': [mountUid: string]; 'relocate-mount': [mountUid: string]
  'toggle-global-tag': [tag: string]; 'clear-tags': []; 'open-plugin-page': [entry: PluginSidebarEntry]
  'export-collections': []; 'open-platform-manager': []
}>()

const expanded = reactive<Record<string, boolean>>({}), expandedPaths = reactive<Record<string, boolean>>({})
const menuUid = ref(''), bodyRef = ref<HTMLElement | null>(null), fadeActive = ref(false), fadeStart = ref('0px'), fadeEnd = ref('0px')
const visibleMounts = computed(() => props.mounts.filter((m) => m.kind !== 'system_collections'))
const platformNavOptions = computed(() => buildPlatformNavOptions(props.platforms))
const panelTitle = computed(() => ({ library: '资产库', collections: '收藏夹', extensions: '扩展' }[props.activeSection]))

function onMountRowClick(uid: string) {
  if (props.activeScope === 'mount' && props.activeMountUid === uid && !props.activeSubPath) {
    expanded[uid] = !expanded[uid]; if (expanded[uid]) emit('expand-mount', uid)
    void nextTick(updateScrollFade); return
  }
  expanded[uid] = true; emit('expand-mount', uid); emit('select-mount', uid)
  void nextTick(updateScrollFade)
}
function isNodeExpanded(mountUid: string, node: TreeNodeDTO) {
  return Boolean(expandedPaths[`${mountUid}:${node.path}`])
}
function revealVertically(target: HTMLElement | null) {
  const scroller = bodyRef.value
  if (!scroller || !target) return
  const r = target.getBoundingClientRect(), b = scroller.getBoundingClientRect()
  let top = scroller.scrollTop
  if (r.bottom > b.bottom - 20) top += r.bottom - (b.bottom - 20)
  else if (r.top < b.top + 20) top -= (b.top + 20) - r.top
  if (top !== scroller.scrollTop) {
    const smooth = window.matchMedia('(prefers-reduced-motion: reduce)').matches || document.documentElement.dataset.motionPaused === 'true'
    scroller.scrollTo({ top, behavior: smooth ? 'auto' : 'smooth' })
  }
  void nextTick(updateScrollFade)
}
function onSubNodeClick(mountUid: string, node: TreeNodeDTO, ev?: MouseEvent | KeyboardEvent) {
  const key = `${mountUid}:${node.path}`, isCurrent = props.activeScope === 'mount' && props.activeMountUid === mountUid && props.activeSubPath === node.path
  if (node.children.length) expandedPaths[key] = isCurrent ? !expandedPaths[key] : true
  emit('select-mount', mountUid, node.path)
  const row = ev?.currentTarget instanceof HTMLElement ? ev.currentTarget : null
  if (row) void nextTick(() => revealVertically(row))
}
function visibleDirectoryRows(): HTMLElement[] {
  if (!bodyRef.value) return []
  return [...bodyRef.value.querySelectorAll<HTMLElement>('.section-body .row-main, .section-body .sub-row')].filter(el => el.getClientRects().length > 0)
}
function focusTreeRow(el: HTMLElement | null | undefined) {
  if (!el) return
  el.focus({ preventScroll: true })
  revealVertically(el)
}
function onTreeKeydown(ev: KeyboardEvent, mountUid: string, node: TreeNodeDTO) {
  if (ev.isComposing || ev.keyCode === 229 || ev.metaKey || ev.ctrlKey || ev.altKey) return
  if (ev.key !== 'ArrowDown' && ev.key !== 'ArrowUp' && ev.key !== 'ArrowLeft' && ev.key !== 'ArrowRight') return
  const row = ev.currentTarget instanceof HTMLElement ? ev.currentTarget : null
  if (!row || !bodyRef.value) return
  ev.preventDefault()
  const key = `${mountUid}:${node.path}`, hasChildren = node.children.length > 0
  if (ev.key === 'ArrowRight') {
    if (hasChildren && !expandedPaths[key]) { expandedPaths[key] = true; void nextTick(updateScrollFade); return }
    if (hasChildren) {
      const rows = visibleDirectoryRows(), next = rows[rows.indexOf(row) + 1]
      if (next?.classList.contains('sub-row')) focusTreeRow(next)
    }
    return
  }
  if (ev.key === 'ArrowLeft') {
    if (hasChildren && expandedPaths[key]) { expandedPaths[key] = false; void nextTick(updateScrollFade); return }
    const parentPath = node.path.includes('/') ? node.path.slice(0, node.path.lastIndexOf('/')) : ''
    const prev = parentPath
      ? [...bodyRef.value.querySelectorAll<HTMLElement>('.section-body .sub-row')].find(el => (el.getAttribute('title') || '') === parentPath)
      : row.closest('.mount-wrap')?.querySelector<HTMLElement>(':scope > .mount-row .row-main')
    focusTreeRow(prev)
    return
  }
  const rows = visibleDirectoryRows(), i = rows.indexOf(row)
  const target = rows[ev.key === 'ArrowDown' ? Math.min(rows.length - 1, i + 1) : Math.max(0, i - 1)]
  focusTreeRow(target)
}
// 外部路由/前进后退/搜索跳转选中深层目录时，自动展开该挂载与祖先链，并补齐尚未加载的目录树。
function ensureActiveSubtreeVisible(mountUid: string, subPath: string) {
  if (!mountUid) return
  expanded[mountUid] = true
  if (!props.treeByMount[mountUid]) {
    if (!props.loadingTreeMounts[mountUid]) emit('expand-mount', mountUid)
    return
  }
  for (const anc of ancestorPathsOf(subPath)) {
    if (findTreeNodeByPath(props.treeByMount[mountUid], anc)) expandedPaths[`${mountUid}:${anc}`] = true
  }
  void nextTick(updateScrollFade)
}
watch(() => [props.activeSection, props.activeScope, props.activeMountUid, props.activeSubPath] as const, () => {
  if (props.activeSection === 'library' && props.activeScope === 'mount' && props.activeMountUid) {
    ensureActiveSubtreeVisible(props.activeMountUid, props.activeSubPath)
  }
}, { immediate: true })
watch(() => props.activeMountUid ? props.treeByMount[props.activeMountUid] : undefined, (nodes) => {
  if (nodes && props.activeScope === 'mount' && props.activeMountUid) ensureActiveSubtreeVisible(props.activeMountUid, props.activeSubPath)
})
function updateScrollFade() {
  const el = bodyRef.value; if (!el) return
  fadeActive.value = el.scrollHeight > el.clientHeight + 1
  fadeStart.value = el.scrollTop > 8 ? '20px' : '0px'
  fadeEnd.value = el.scrollHeight - el.scrollTop - el.clientHeight > 8 ? '20px' : '0px'
}
let fadeObserver: ResizeObserver | null = null
onMounted(() => { fadeObserver = new ResizeObserver(updateScrollFade); if (bodyRef.value) fadeObserver.observe(bodyRef.value); void nextTick(updateScrollFade) })
onBeforeUnmount(() => fadeObserver?.disconnect())
</script>
<template>
  <aside class="sidebar" :aria-label="`${panelTitle}次级导航`">
    <div class="panel-head">
      <span class="panel-title">{{ panelTitle }}</span>
      <div class="panel-head-actions">
        <template v-if="activeSection === 'collections'">
          <button type="button" class="section-add-btn" aria-label="平台与收藏导入" data-tooltip="平台与收藏导入" @click="emit('open-platform-manager')"><IconSvg name="sliders" :size="15" /></button>
          <button type="button" class="section-add-btn" aria-label="导出 Markdown" data-tooltip="导出 Markdown" @click="emit('export-collections')"><IconSvg name="download" :size="15" /></button>
        </template>
      </div>
    </div>
    <div ref="bodyRef" class="sidebar-body scroller" data-scroll-fade :data-fade-active="fadeActive ? 'on' : 'off'" :style="{ '--sf-start': fadeStart, '--sf-end': fadeEnd }" @scroll.passive="updateScrollFade">
      <template v-if="activeSection === 'library'">
        <nav class="nav-group" aria-label="空间">
          <button type="button" class="nav-row" :class="{ 'is-active': activeScope === 'all' && !activeTags.length }" @click="emit('select-scope', 'all')">
            <IconSvg name="all" :size="16" /><span class="row-label">全部</span><span class="row-count">{{ counts.all }}</span>
          </button>
        </nav>
        <section class="nav-section" aria-label="文件夹">
          <div class="section-head">
            <span class="section-label">文件夹</span>
            <button type="button" class="section-add-btn" aria-label="添加文件夹" data-tooltip="添加文件夹" :disabled="libraryReadOnly" @click="emit('open-add-mount')"><IconSvg name="plus" :size="14" /></button>
          </div>
          <div class="section-body">
            <div v-if="!visibleMounts.length" class="section-empty">{{ connected ? '暂无文件夹' : '未连接桌面端' }}</div>
            <div v-for="m in visibleMounts" :key="m.uid" class="mount-wrap">
              <div class="nav-row mount-row" :class="{ 'is-active': activeScope === 'mount' && activeMountUid === m.uid && !activeSubPath, 'is-offline': m.state !== 'online' }">
                <button type="button" class="row-main" :title="m.rootPath" :aria-expanded="Boolean(expanded[m.uid] && treeByMount[m.uid]?.length)" @click="onMountRowClick(m.uid)">
                  <IconSvg :name="m.kind === 'system_inbox' ? 'inbox' : (expanded[m.uid] && treeByMount[m.uid]?.length) ? 'folder-open' : 'folder'" :size="16" />
                  <span class="row-label">{{ m.name }}</span>
                </button>
                <span v-if="m.capability === 'read_only'" class="cap-badge">只读</span>
                <span v-if="m.state !== 'online'" class="cap-badge is-offline">离线</span>
                <button type="button" class="row-action" :aria-label="`管理 ${m.name}`" :aria-expanded="menuUid === m.uid" data-tooltip="管理" @click="menuUid = menuUid === m.uid ? '' : m.uid"><IconSvg name="more" :size="14" /></button>
                <span class="row-count">{{ m.itemCount }}</span>
              </div>
              <div v-if="menuUid === m.uid" class="mount-actions">
                <button v-if="m.state !== 'online'" type="button" @click="emit('relocate-mount', m.uid); menuUid = ''"><IconSvg name="relink" :size="14" />重新指定位置</button>
                <button type="button" :disabled="libraryReadOnly" @click="emit('toggle-mount-capability', m.uid, m.capability === 'read_only' ? 'read_write' : 'read_only'); menuUid = ''"><IconSvg :name="m.capability === 'read_only' ? 'unlock' : 'lock'" :size="14" />{{ m.capability === 'read_only' ? '设为可写' : '设为只读' }}</button>
                <button type="button" @click="emit('rescan-mount', m.uid); menuUid = ''"><IconSvg name="refresh" :size="14" />重新扫描</button>
                <button v-if="!m.isSystem" type="button" class="is-danger" @click="emit('remove-mount', m.uid); menuUid = ''"><IconSvg name="close" :size="14" />移除</button>
              </div>
              <div v-if="expanded[m.uid] && (loadingTreeMounts[m.uid] || treeByMount[m.uid]?.length)" class="subtree">
                <span v-if="loadingTreeMounts[m.uid]" class="subtree-hint">读取子目录…</span>
                <template v-else>
                  <SidebarTreeBranch
                    v-for="node in treeByMount[m.uid]"
                    :key="node.path"
                    :mount-uid="m.uid"
                    :node="node"
                    :depth="1"
                    :active-mount-uid="activeMountUid"
                    :active-sub-path="activeScope === 'mount' ? activeSubPath : ''"
                    :is-expanded="isNodeExpanded"
                    :on-node-click="onSubNodeClick"
                    :on-node-keydown="onTreeKeydown"
                  />
                </template>
              </div>
            </div>
          </div>
        </section>
        <section class="nav-section" aria-label="标签">
          <div class="section-head">
            <span class="section-label">标签</span>
            <button v-if="activeTags.length || activeScope === 'untagged'" type="button" class="head-clear-btn" @click="emit('clear-tags')">清空</button>
          </div>
          <div class="section-body">
            <button type="button" class="nav-row" :class="{ 'is-active': activeScope === 'untagged' }" @click="emit('select-scope', 'untagged')">
              <IconSvg name="untagged" :size="16" /><span class="row-label">无标签</span><span class="row-count">{{ counts.untagged }}</span>
            </button>
            <button v-for="item in tags" :key="item.tag" type="button" class="nav-row" :class="{ 'is-active': activeTags.includes(item.tag) }" @click="emit('toggle-global-tag', item.tag)">
              <IconSvg name="tag" :size="16" /><span class="row-label">{{ item.tag }}</span><span class="row-count">{{ item.count }}</span>
            </button>
          </div>
        </section>
      </template>
      <template v-else-if="activeSection === 'collections'">
        <nav class="nav-group" aria-label="收藏夹平台">
          <button v-for="opt in platformNavOptions" :key="opt.value || 'all'" type="button" class="nav-row" :class="{ 'is-active': activeScope === 'collections' && activePlatform === opt.value }" @click="emit('select-platform', opt.value)">
            <IconSvg :name="opt.value ? 'globe' : 'bookmark'" :size="16" /><span class="row-label">{{ opt.label }}</span><span v-if="!opt.value" class="row-count">{{ counts.collections }}</span>
          </button>
        </nav>
      </template>
      <template v-else-if="activeSection === 'extensions'">
        <div class="section-body">
          <div v-if="!pluginPages?.length" class="section-empty">暂无扩展页面</div>
          <button v-for="entry in pluginPages" :key="entry.key" type="button" class="nav-row" :class="{ 'is-active': activePluginKey === entry.key }" :title="`${entry.pluginName} · ${entry.title}`" @click="emit('open-plugin-page', entry)">
            <IconSvg name="note" :size="16" /><span class="row-label">{{ entry.title }}</span>
          </button>
        </div>
      </template>
    </div>
  </aside>
</template>
<style scoped>
.sidebar {
  --directory-child: color-mix(in srgb, var(--ds-foreground-primary) 54%, var(--ds-foreground-secondary));
  --directory-leaf: var(--ds-foreground-secondary);
  --directory-line: color-mix(in srgb, var(--ds-foreground-secondary) 26%, transparent);
  width: 100%; height: 100%; min-width: 0; display: flex; flex-direction: column; background: var(--ds-background-primary); user-select: none; }
.panel-head { position: relative; height: var(--window-header-height, 40px); padding: 0 var(--ds-space-md) 0 var(--ds-space-lg); display: flex; align-items: center; justify-content: space-between; gap: var(--ds-space-xs); flex-shrink: 0; background: var(--ds-background-primary); border-bottom: var(--ds-border-width) solid var(--ds-border-subtle); }
.panel-title { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-body); font-weight: var(--ds-weight-semibold); color: var(--ds-foreground-primary); }
.panel-head-actions { display: flex; align-items: center; gap: 2px; flex-shrink: 0; }
.head-clear-btn { padding: 0 var(--ds-space-sm); height: var(--ds-size-xs); border-radius: var(--ds-radius-md); font-size: var(--ds-text-mini); color: var(--ds-accent); } .head-clear-btn:hover { background: var(--ds-accent-tint); }
.sidebar-body { flex: 1; min-height: 0; overflow-y: auto; padding: var(--ds-space-md) var(--ds-space-md) var(--ds-space-xl); display: flex; flex-direction: column; gap: var(--ds-space-lg); }
.nav-group, .nav-section, .section-body { display: flex; flex-direction: column; gap: var(--ds-space-2xs); } .nav-section { gap: var(--ds-space-xs); }
.nav-row { --sidebar-fill: transparent; position: relative; isolation: isolate; width: 100%; min-height: var(--ds-size-sm); padding: 0 var(--ds-space-sm); border-radius: var(--ds-radius-md); display: flex; align-items: center; justify-content: flex-start; gap: var(--ds-space-sm); text-align: left; color: var(--ds-foreground-secondary); transition: color var(--ds-duration-fast) var(--ds-easing-standard), transform var(--ds-duration-release) var(--ds-easing-spring-ui); }
.nav-row::before { content: ''; position: absolute; inset: 0; z-index: -1; border-radius: inherit; background: var(--sidebar-fill); transition: background-color var(--ds-duration-fast) var(--ds-easing-standard); }
.nav-row:hover { --sidebar-fill: var(--ds-surface-primary); color: var(--ds-foreground-primary); }
.nav-row.is-active { --sidebar-fill: var(--ds-surface-secondary); color: var(--ds-foreground-primary); font-weight: var(--ds-weight-medium); }
.nav-row > :deep(.icon-svg), .row-main > :deep(.icon-svg) { color: var(--ds-foreground-tertiary); }
.nav-row.is-active > :deep(.icon-svg), .nav-row.is-active .row-main > :deep(.icon-svg) { color: var(--ds-foreground-primary); }
.row-label { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-body); line-height: var(--ds-leading-small); }
.row-count { flex: none; min-width: 20px; margin-left: auto; padding-left: var(--ds-space-xs); text-align: right; font-size: var(--ds-text-mini); font-weight: var(--ds-weight-regular); font-variant-numeric: tabular-nums; color: var(--ds-foreground-tertiary); }
.section-head { display: flex; align-items: center; justify-content: space-between; gap: var(--ds-space-xs); height: var(--ds-size-xs); padding: 0 0 0 var(--ds-space-sm); }
.section-label { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-mini); font-weight: var(--ds-weight-medium); color: var(--ds-foreground-tertiary); }
.section-add-btn { width: var(--ds-size-xs); height: var(--ds-size-xs); border-radius: var(--ds-radius-md); display: inline-flex; align-items: center; justify-content: center; flex-shrink: 0; color: var(--ds-foreground-tertiary); transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), color var(--ds-duration-fast) var(--ds-easing-standard); }
.section-add-btn:hover:not(:disabled) { background: var(--ds-surface-primary); color: var(--ds-foreground-primary); }
.section-empty, .subtree-hint { color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); padding: var(--ds-space-xs) var(--ds-space-sm); }
.mount-row { gap: var(--ds-space-xs); } .mount-row.is-offline { opacity: .65; }
.row-main { flex: 1; min-width: 0; height: var(--ds-size-sm); display: flex; align-items: center; justify-content: flex-start; gap: var(--ds-space-sm); text-align: left; color: inherit; }
.row-action { width: 22px; height: 22px; flex-shrink: 0; border-radius: var(--ds-radius-md); display: inline-flex; align-items: center; justify-content: center; color: var(--ds-foreground-tertiary); opacity: 0; transition: opacity var(--ds-duration-fast), background-color var(--ds-duration-fast); }
.nav-row:hover .row-action, .nav-row:focus-within .row-action { opacity: 1; } .row-action:hover { background: var(--ds-surface-tertiary); color: var(--ds-foreground-primary); }
.cap-badge { color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); white-space: nowrap; } .cap-badge.is-offline { color: var(--ds-gold-foreground); }
.mount-actions { display: flex; flex-wrap: wrap; gap: var(--ds-space-xs); margin: var(--ds-space-xs) 0 var(--ds-space-xs) var(--ds-space-lg); padding: var(--ds-space-sm); border-radius: var(--ds-radius-lg); background: var(--ds-surface-primary); }
.mount-actions button { display: inline-flex; align-items: center; gap: var(--ds-space-xs); padding: var(--ds-space-xs) var(--ds-space-sm); font-size: var(--ds-text-mini); border-radius: var(--ds-radius-md); color: var(--ds-foreground-secondary); }
.mount-actions button:hover:not(:disabled) { background: var(--ds-surface-secondary); color: var(--ds-foreground-primary); } .mount-actions .is-danger { color: var(--ds-danger-foreground); }
/* 线干落在父级图标中心，最后一项只画到本行中线；递归子项内部样式在 SidebarTreeBranch.vue 自包含声明。 */
.mount-row:not(.is-offline) .row-label, .nav-group .row-label { color: var(--ds-foreground-primary); font-weight: var(--ds-weight-medium); }
.subtree { --indent: 20px; --axis: calc(var(--ds-space-sm) + var(--ds-size-xs) / 2); }
.subtree-hint { padding-left: var(--indent); }
</style>
