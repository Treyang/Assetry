<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import type {
  CountsDTO,
  MountCapability,
  MountDTO,
  ScopeType,
  SmartViewPreset,
  TagCountDTO,
  TreeNodeDTO,
} from '../types/ipc'
import IconSvg from './IconSvg.vue'

const props = defineProps<{
  counts: CountsDTO
  mounts: MountDTO[]
  tags: TagCountDTO[]
  smartViews: SmartViewPreset[]
  activeScope: ScopeType
  activeMountUid: string
  activeSubPath: string
  activeTags: string[]
  treeByMount: Record<string, TreeNodeDTO[]>
  loadingTreeMounts: Record<string, boolean>
  connected: boolean
}>()

const emit = defineEmits<{
  (e: 'select-scope', scope: ScopeType): void
  (e: 'select-mount', mountUid: string, subPath?: string): void
  (e: 'expand-mount', mountUid: string): void
  (e: 'open-add-mount'): void
  (e: 'toggle-mount-capability', mountUid: string, next: MountCapability): void
  (e: 'rescan-mount', mountUid: string): void
  (e: 'remove-mount', mountUid: string): void
  (e: 'apply-smart-view', preset: SmartViewPreset): void
  (e: 'delete-smart-view', id: string): void
  (e: 'toggle-global-tag', tag: string): void
}>()

const expandedMounts = reactive<Record<string, boolean>>({})
const expandedSubPaths = reactive<Record<string, boolean>>({})
const tagsExpanded = ref(false)
const mountMenuUid = ref<string | null>(null)

const visibleMounts = computed(() =>
  props.mounts.filter((m) => m.kind !== 'system_collections'),
)

function toggleMountExpand(mountUid: string) {
  const next = !expandedMounts[mountUid]
  expandedMounts[mountUid] = next
  if (next) {
    emit('expand-mount', mountUid)
  }
}

function subNodeKey(mountUid: string, relPath: string): string {
  return `${mountUid}::${relPath}`
}

function toggleSubNode(mountUid: string, relPath: string) {
  const key = subNodeKey(mountUid, relPath)
  expandedSubPaths[key] = !expandedSubPaths[key]
}

function toggleMountMenu(mountUid: string) {
  mountMenuUid.value = mountMenuUid.value === mountUid ? null : mountUid
}

function handleToggleCapability(mount: MountDTO) {
  const next: MountCapability = mount.capability === 'read_only' ? 'read_write' : 'read_only'
  mountMenuUid.value = null
  emit('toggle-mount-capability', mount.uid, next)
}

function handleRescan(mountUid: string) {
  mountMenuUid.value = null
  emit('rescan-mount', mountUid)
}

function handleRemove(mountUid: string) {
  mountMenuUid.value = null
  emit('remove-mount', mountUid)
}

function isTagActive(tag: string): boolean {
  return props.activeTags.includes(tag)
}
</script>

<template>
  <aside class="sidebar" aria-label="主导航">
    <div class="brand-head">
      <div class="brand-title">
        <IconSvg name="logo" :size="18" class="brand-icon" />
        <span class="brand-word">assetry</span>
      </div>
      <span class="brand-sub">多文件夹</span>
    </div>

    <div class="sidebar-body scroller">
      <!-- 空间入口（默认主页：资产） -->
      <section class="nav-section" aria-label="空间">
        <button
          type="button"
          class="nav-row"
          :class="{ 'is-active': activeScope === 'assets' }"
          @click="emit('select-scope', 'assets')"
        >
          <IconSvg name="spark" :size="15" />
          <span class="row-label">资产</span>
          <span class="row-count">{{ counts.assets }}</span>
        </button>

        <button
          type="button"
          class="nav-row"
          :class="{ 'is-active': activeScope === 'all' }"
          @click="emit('select-scope', 'all')"
        >
          <IconSvg name="all" :size="15" />
          <span class="row-label">全部</span>
          <span class="row-count">{{ counts.all }}</span>
        </button>

        <button
          type="button"
          class="nav-row"
          :class="{ 'is-active': activeScope === 'collections' }"
          @click="emit('select-scope', 'collections')"
        >
          <IconSvg name="bookmark" :size="15" />
          <span class="row-label">收藏夹</span>
          <span class="row-count">{{ counts.collections }}</span>
        </button>

        <button
          type="button"
          class="nav-row"
          :class="{ 'is-active': activeScope === 'untagged' }"
          @click="emit('select-scope', 'untagged')"
        >
          <IconSvg name="untagged" :size="15" />
          <span class="row-label">未打标</span>
          <span class="row-count">{{ counts.untagged }}</span>
        </button>
      </section>

      <!-- 单棵文件夹树（内联二、三级子目录） -->
      <section class="nav-section" aria-label="文件夹">
        <div class="section-head">
          <span class="section-title">文件夹</span>
          <span class="section-meta">{{ visibleMounts.length }}</span>
        </div>

        <div v-if="visibleMounts.length === 0" class="section-empty">
          {{ connected ? '暂无挂载文件夹' : '未连接桌面端' }}
        </div>

        <div v-else class="folder-tree" role="tree" aria-label="文件夹目录树">
          <div
            v-for="mount in visibleMounts"
            :key="mount.uid"
            class="tree-mount-wrap"
            role="treeitem"
            :aria-expanded="expandedMounts[mount.uid] ? 'true' : 'false'"
          >
            <div
              class="nav-row mount-row"
              :class="{
                'is-active': activeScope === 'mount' && activeMountUid === mount.uid && !activeSubPath,
                'is-offline': mount.state !== 'online',
              }"
            >
              <button
                type="button"
                class="tree-toggle"
                :aria-label="expandedMounts[mount.uid] ? '收起子目录' : '展开子目录'"
                @click.stop="toggleMountExpand(mount.uid)"
              >
                <IconSvg :name="expandedMounts[mount.uid] ? 'chevron-down' : 'chevron-right'" :size="12" />
              </button>

              <button
                type="button"
                class="mount-main"
                :title="mount.rootPath"
                @click="emit('select-mount', mount.uid, '')"
              >
                <IconSvg
                  :name="mount.kind === 'system_inbox' ? 'inbox' : expandedMounts[mount.uid] ? 'folder-open' : 'folder'"
                  :size="14"
                />
                <span class="row-label">{{ mount.name }}</span>
              </button>

              <span
                v-if="mount.capability === 'read_only'"
                class="cap-badge"
                title="只读目录"
              >只读</span>
              <span v-else-if="mount.state !== 'online'" class="offline-badge" title="目录离线">离线</span>

              <span class="row-count">{{ mount.itemCount }}</span>

              <button
                type="button"
                class="row-action"
                :aria-label="`管理 ${mount.name}`"
                title="目录操作"
                @click.stop="toggleMountMenu(mount.uid)"
              >
                <IconSvg name="more" :size="13" />
              </button>
            </div>

            <!-- 轻量内联目录操作栏（非叠层抽屉） -->
            <div v-if="mountMenuUid === mount.uid" class="mount-inline-actions">
              <button type="button" class="mini-op" @click="handleToggleCapability(mount)">
                <IconSvg :name="mount.capability === 'read_only' ? 'unlock' : 'lock'" :size="12" />
                <span>{{ mount.capability === 'read_only' ? '设为可写' : '设为只读' }}</span>
              </button>
              <button type="button" class="mini-op" @click="handleRescan(mount.uid)">
                <IconSvg name="refresh" :size="12" />
                <span>重扫</span>
              </button>
              <button
                v-if="!mount.isSystem"
                type="button"
                class="mini-op is-danger"
                @click="handleRemove(mount.uid)"
              >
                <IconSvg name="trash" :size="12" />
                <span>移除</span>
              </button>
            </div>

            <!-- 内联二、三级子目录 -->
            <div v-if="expandedMounts[mount.uid]" class="subtree" role="group">
              <div v-if="loadingTreeMounts[mount.uid]" class="subtree-hint">读取子目录…</div>
              <div
                v-else-if="!treeByMount[mount.uid] || treeByMount[mount.uid].length === 0"
                class="subtree-hint"
              >
                无子目录
              </div>
              <template v-else>
                <div
                  v-for="node in treeByMount[mount.uid]"
                  :key="node.relPath"
                  class="subtree-node"
                >
                  <div
                    class="nav-row sub-row level-2"
                    :class="{
                      'is-active':
                        activeScope === 'mount' &&
                        activeMountUid === mount.uid &&
                        activeSubPath === node.relPath,
                    }"
                  >
                    <button
                      v-if="node.children && node.children.length > 0"
                      type="button"
                      class="tree-toggle"
                      :aria-label="expandedSubPaths[subNodeKey(mount.uid, node.relPath)] ? '收起' : '展开'"
                      @click.stop="toggleSubNode(mount.uid, node.relPath)"
                    >
                      <IconSvg
                        :name="expandedSubPaths[subNodeKey(mount.uid, node.relPath)] ? 'chevron-down' : 'chevron-right'"
                        :size="11"
                      />
                    </button>
                    <span v-else class="tree-spacer" />

                    <button
                      type="button"
                      class="mount-main"
                      :title="node.relPath"
                      @click="emit('select-mount', mount.uid, node.relPath)"
                    >
                      <IconSvg name="folder" :size="13" />
                      <span class="row-label">{{ node.name }}</span>
                    </button>
                    <span class="row-count">{{ node.count }}</span>
                  </div>

                  <!-- 三级子目录 -->
                  <div
                    v-if="node.children && node.children.length > 0 && expandedSubPaths[subNodeKey(mount.uid, node.relPath)]"
                    class="subtree-level-3"
                  >
                    <button
                      v-for="child in node.children"
                      :key="child.relPath"
                      type="button"
                      class="nav-row sub-row level-3"
                      :class="{
                        'is-active':
                          activeScope === 'mount' &&
                          activeMountUid === mount.uid &&
                          activeSubPath === child.relPath,
                      }"
                      :title="child.relPath"
                      @click="emit('select-mount', mount.uid, child.relPath)"
                    >
                      <IconSvg name="folder" :size="12" />
                      <span class="row-label">{{ child.name }}</span>
                      <span class="row-count">{{ child.count }}</span>
                    </button>
                  </div>
                </div>
              </template>
            </div>
          </div>
        </div>

        <button
          type="button"
          class="add-mount-btn"
          @click="emit('open-add-mount')"
        >
          <IconSvg name="plus" :size="13" />
          <span>添加 / 新建文件夹</span>
        </button>
      </section>

      <!-- 智能视图（本地持久化） -->
      <section v-if="smartViews.length > 0" class="nav-section" aria-label="智能视图">
        <div class="section-head">
          <span class="section-title">智能视图</span>
          <span class="section-meta">{{ smartViews.length }}</span>
        </div>
        <div class="smart-list">
          <div v-for="sv in smartViews" :key="sv.id" class="nav-row smart-row">
            <button
              type="button"
              class="mount-main"
              :title="sv.name"
              @click="emit('apply-smart-view', sv)"
            >
              <IconSvg name="filter" :size="13" />
              <span class="row-label">{{ sv.name }}</span>
            </button>
            <button
              type="button"
              class="row-action"
              :aria-label="`删除智能视图 ${sv.name}`"
              title="删除智能视图"
              @click.stop="emit('delete-smart-view', sv.id)"
            >
              <IconSvg name="close" :size="12" />
            </button>
          </div>
        </div>
      </section>

      <!-- 扁平标签（默认折叠） -->
      <section class="nav-section" aria-label="标签">
        <button
          type="button"
          class="section-toggle"
          :aria-expanded="tagsExpanded ? 'true' : 'false'"
          @click="tagsExpanded = !tagsExpanded"
        >
          <IconSvg :name="tagsExpanded ? 'chevron-down' : 'chevron-right'" :size="12" />
          <span class="section-title">标签</span>
          <span class="section-meta">{{ tags.length }}</span>
        </button>

        <div v-if="tagsExpanded" class="tag-cloud">
          <div v-if="tags.length === 0" class="section-empty">暂无标签</div>
          <button
            v-for="item in tags"
            :key="item.tag"
            type="button"
            class="tag-pill"
            :class="{ 'is-active': isTagActive(item.tag) }"
            @click="emit('toggle-global-tag', item.tag)"
          >
            <span class="tag-name">#{{ item.tag }}</span>
            <span class="tag-cnt">{{ item.count }}</span>
          </button>
        </div>
      </section>
    </div>
  </aside>
</template>

<style scoped>
.sidebar {
  width: var(--sidebar-w);
  flex: 0 0 var(--sidebar-w);
  height: 100%;
  background: var(--sidebar-bg);
  border-right: 1px solid var(--line);
  display: flex;
  flex-direction: column;
  user-select: none;
}

.brand-head {
  /* 为 macOS TitleBarHiddenInset 红黄绿交通灯留出顶部安全区 */
  padding: 38px 14px 10px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  border-bottom: 1px solid var(--line-subtle);
  flex-shrink: 0;
}

.brand-title {
  display: flex;
  align-items: center;
  gap: 8px;
}

.brand-icon {
  color: var(--accent);
}

.brand-word {
  font-size: 16px;
  font-weight: 680;
  letter-spacing: -0.03em;
  color: var(--ink);
}

.brand-sub {
  font-size: 11px;
  color: var(--muted);
  background: var(--soft);
  border: 1px solid var(--line);
  border-radius: 999px;
  padding: 1px 7px;
}

.sidebar-body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 12px 9px 18px;
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.nav-section {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.section-head,
.section-toggle {
  display: flex;
  align-items: center;
  gap: 5px;
  padding: 4px 8px;
  color: var(--muted);
  font-size: 11.5px;
  font-weight: 560;
  width: 100%;
  text-align: left;
  border-radius: var(--radius-sm);
}

.section-toggle:hover {
  background: var(--soft);
  color: var(--ink);
}

.section-title {
  letter-spacing: 0.01em;
}

.section-meta {
  margin-left: auto;
  font-size: 11px;
  color: var(--light-muted);
  font-variant-numeric: tabular-nums;
}

.section-empty {
  padding: 6px 10px;
  font-size: 11.5px;
  color: var(--light-muted);
}

.nav-row {
  min-height: 30px;
  padding: 0 8px;
  border-radius: var(--radius-sm);
  display: flex;
  align-items: center;
  gap: 7px;
  color: var(--ink-secondary);
  width: 100%;
  text-align: left;
  transition: background-color 120ms var(--ease), color 120ms var(--ease);
}

.nav-row:hover {
  background: var(--soft);
  color: var(--ink);
}

.nav-row.is-active {
  background: var(--active-row);
  color: var(--ink);
  font-weight: 560;
}

.nav-row.is-offline {
  opacity: 0.65;
}

.mount-row {
  padding: 0 4px 0 4px;
  gap: 3px;
}

.mount-main {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 6px;
  height: 30px;
  text-align: left;
}

.row-label {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: 12.5px;
}

.row-count {
  font-size: 11px;
  color: var(--light-muted);
  font-variant-numeric: tabular-nums;
  flex-shrink: 0;
}

.tree-toggle {
  width: 18px;
  height: 22px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--light-muted);
  border-radius: 4px;
  flex-shrink: 0;
}

.tree-toggle:hover {
  background: rgba(41, 41, 35, 0.08);
  color: var(--ink);
}

.tree-spacer {
  width: 18px;
  flex-shrink: 0;
}

.cap-badge,
.offline-badge {
  font-size: 10px;
  padding: 0 5px;
  line-height: 16px;
  border-radius: 4px;
  flex-shrink: 0;
}

.cap-badge {
  color: var(--muted);
  background: rgba(41, 41, 35, 0.06);
}

.offline-badge {
  color: var(--warn);
  background: var(--warn-bg);
}

.row-action {
  width: 22px;
  height: 22px;
  border-radius: 4px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--light-muted);
  opacity: 0;
  flex-shrink: 0;
  transition: opacity 120ms, background-color 120ms, color 120ms;
}

.nav-row:hover .row-action,
.nav-row:focus-within .row-action,
.row-action:focus-visible {
  opacity: 1;
}

.row-action:hover {
  background: rgba(41, 41, 35, 0.08);
  color: var(--ink);
}

.mount-inline-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
  margin: 2px 6px 4px 22px;
  padding: 5px 6px;
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: var(--radius-sm);
}

.mini-op {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 3px 6px;
  font-size: 11px;
  color: var(--ink-secondary);
  border-radius: 4px;
}

.mini-op:hover {
  background: var(--soft);
  color: var(--ink);
}

.mini-op.is-danger {
  color: var(--danger);
}

.mini-op.is-danger:hover {
  background: var(--danger-bg);
}

.subtree {
  display: flex;
  flex-direction: column;
  gap: 1px;
  margin-left: 10px;
  padding-left: 6px;
  border-left: 1px solid var(--line);
}

.subtree-hint {
  font-size: 11px;
  color: var(--light-muted);
  padding: 4px 8px;
}

.sub-row {
  min-height: 26px;
  padding: 0 6px 0 2px;
  gap: 4px;
}

.sub-row .mount-main {
  height: 26px;
}

.sub-row.level-3 {
  margin-left: 18px;
  padding-left: 8px;
  width: calc(100% - 18px);
}

.add-mount-btn {
  margin-top: 6px;
  height: 30px;
  padding: 0 10px;
  border-radius: var(--radius-sm);
  border: 1px dashed var(--line);
  color: var(--muted);
  font-size: 12px;
  display: flex;
  align-items: center;
  gap: 6px;
  transition: background-color 120ms, color 120ms, border-color 120ms;
}

.add-mount-btn:hover {
  background: var(--surface);
  border-color: var(--accent);
  color: var(--accent);
}

.smart-list {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.smart-row {
  padding: 0 4px 0 8px;
}

.tag-cloud {
  display: flex;
  flex-wrap: wrap;
  gap: 5px;
  padding: 4px 6px 2px;
}

.tag-pill {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 2px 8px;
  border-radius: 999px;
  background: var(--soft);
  border: 1px solid var(--line);
  font-size: 11.5px;
  color: var(--ink-secondary);
  max-width: 100%;
  transition: background-color 120ms, border-color 120ms, color 120ms;
}

.tag-pill:hover {
  background: var(--active-row);
  color: var(--ink);
}

.tag-pill.is-active {
  background: var(--accent-soft);
  border-color: var(--accent);
  color: var(--accent);
  font-weight: 560;
}

.tag-name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.tag-cnt {
  font-size: 10.5px;
  color: var(--light-muted);
  font-variant-numeric: tabular-nums;
}

.tag-pill.is-active .tag-cnt {
  color: var(--accent);
}
</style>
