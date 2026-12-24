<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import type { CountsDTO, MountCapability, MountDTO, ScopeType, SmartViewPreset, TagCountDTO, TreeNodeDTO } from '../types/ipc'
import type { PluginSidebarEntry } from '../utils/pluginSlot'
import { PLATFORM_OPTIONS } from '../utils/format'
import type { RailSection } from './PrimaryRail.vue'
import IconSvg from './IconSvg.vue'

const props = defineProps<{
  activeSection: RailSection
  counts: CountsDTO
  mounts: MountDTO[]
  tags: TagCountDTO[]
  smartViews: SmartViewPreset[]
  activeScope: ScopeType
  activeMountUid: string
  activeSubPath: string
  activePlatform: string
  activeTags: string[]
  treeByMount: Record<string, TreeNodeDTO[]>
  loadingTreeMounts: Record<string, boolean>
  connected: boolean
  libraryReadOnly: boolean
  pluginPages?: PluginSidebarEntry[]
  activePluginKey?: string
}>()

const emit = defineEmits<{
  'select-scope': [scope: ScopeType]
  'select-platform': [platform: string]
  'select-mount': [mountUid: string, subPath?: string]
  'expand-mount': [mountUid: string]
  'open-add-mount': []
  'open-save-smart-view': []
  'open-create-note': []
  'toggle-mount-capability': [mountUid: string, next: MountCapability]
  'rescan-mount': [mountUid: string]
  'remove-mount': [mountUid: string]
  'relocate-mount': [mountUid: string]
  'apply-smart-view': [preset: SmartViewPreset]
  'delete-smart-view': [id: string]
  'toggle-global-tag': [tag: string]
  'clear-tags': []
  'open-settings': []
  'open-plugin-page': [entry: PluginSidebarEntry]
}>()

const expanded = reactive<Record<string, boolean>>({})
const expandedPaths = reactive<Record<string, boolean>>({})
const menuUid = ref('')
const headMenuOpen = ref(false)
const bodyRef = ref<HTMLElement | null>(null)
const fadeActive = ref(false), fadeStart = ref('0px'), fadeEnd = ref('0px')

const visibleMounts = computed(() => props.mounts.filter((m) => m.kind !== 'system_collections'))
const panelTitle = computed(() => ({
  library: '资产库',
  collections: '收藏夹',
  folders: '文件夹',
  tags: '标签',
  extensions: '扩展',
}[props.activeSection]))

const toggleMount = (uid: string) => {
  expanded[uid] = !expanded[uid]
  if (expanded[uid]) emit('expand-mount', uid)
}

function updateScrollFade() {
  const el = bodyRef.value
  if (!el) return
  fadeActive.value = el.scrollHeight > el.clientHeight + 1
  fadeStart.value = el.scrollTop > 8 ? '20px' : '0px'
  fadeEnd.value = el.scrollHeight - el.scrollTop - el.clientHeight > 8 ? '20px' : '0px'
}

let fadeObserver: ResizeObserver | null = null
onMounted(() => {
  fadeObserver = new ResizeObserver(updateScrollFade)
  if (bodyRef.value) fadeObserver.observe(bodyRef.value)
  void nextTick(updateScrollFade)
})
onBeforeUnmount(() => fadeObserver?.disconnect())
</script>
<template>
  <aside class="sidebar" :aria-label="`${panelTitle}次级导航`">
    <div class="panel-head">
      <span class="panel-title">{{ panelTitle }}</span>
      <div class="panel-head-actions">
        <button
          v-if="activeSection === 'library'"
          type="button"
          class="head-icon-btn"
          aria-label="更多操作"
          :aria-expanded="headMenuOpen"
          title="更多操作"
          @click="headMenuOpen = !headMenuOpen"
        >
          <IconSvg name="more" :size="16" />
        </button>
        <button
          v-else-if="activeSection === 'collections'"
          type="button"
          class="head-icon-btn"
          aria-label="记一条"
          title="记一条"
          :disabled="libraryReadOnly"
          @click="emit('open-create-note')"
        >
          <IconSvg name="plus" :size="16" />
        </button>
        <button
          v-else-if="activeSection === 'folders'"
          type="button"
          class="head-icon-btn"
          aria-label="添加 / 新建文件夹"
          title="添加 / 新建文件夹"
          :disabled="libraryReadOnly"
          @click="emit('open-add-mount')"
        >
          <IconSvg name="plus" :size="16" />
        </button>
        <button
          v-else-if="activeSection === 'tags' && activeTags.length"
          type="button"
          class="head-clear-btn"
          @click="emit('clear-tags')"
        >
          清空
        </button>
      </div>
      <div v-if="headMenuOpen && activeSection === 'library'" class="head-menu" role="menu">
        <button type="button" role="menuitem" :disabled="libraryReadOnly" @click="emit('open-add-mount'); headMenuOpen = false">
          <IconSvg name="folder-plus" :size="16" />
          <span>添加文件夹</span>
        </button>
        <button type="button" role="menuitem" @click="emit('open-save-smart-view'); headMenuOpen = false">
          <IconSvg name="filter" :size="16" />
          <span>新建智能视图</span>
        </button>
        <button type="button" role="menuitem" :disabled="libraryReadOnly" @click="emit('open-create-note'); headMenuOpen = false">
          <IconSvg name="plus" :size="16" />
          <span>记一条</span>
        </button>
        <button type="button" role="menuitem" @click="emit('open-settings'); headMenuOpen = false">
          <IconSvg name="settings" :size="16" />
          <span>设置</span>
        </button>
      </div>
    </div>

    <div
      ref="bodyRef"
      class="sidebar-body scroller"
      data-scroll-fade
      :data-fade-active="fadeActive ? 'on' : 'off'"
      :style="{ '--sf-start': fadeStart, '--sf-end': fadeEnd }"
      @scroll.passive="updateScrollFade"
    >
      <!-- 次一级：资产库 -->
      <template v-if="activeSection === 'library'">
        <nav class="nav-group" aria-label="空间">
          <button
            type="button"
            class="nav-row"
            :class="{ 'is-active': activeScope === 'all' }"
            @click="emit('select-scope', 'all')"
          >
            <IconSvg name="all" :size="16" />
            <span class="row-label">全部</span>
            <span class="row-count">{{ counts.all }}</span>
          </button>
          <button
            type="button"
            class="nav-row"
            :class="{ 'is-active': activeScope === 'collections' }"
            @click="emit('select-scope', 'collections')"
          >
            <IconSvg name="bookmark" :size="16" />
            <span class="row-label">收藏夹</span>
            <span class="row-count">{{ counts.collections }}</span>
          </button>
          <button
            type="button"
            class="nav-row"
            :class="{ 'is-active': activeScope === 'untagged' }"
            @click="emit('select-scope', 'untagged')"
          >
            <IconSvg name="untagged" :size="16" />
            <span class="row-label">无标签</span>
            <span class="row-count">{{ counts.untagged }}</span>
          </button>
        </nav>

        <section class="nav-section" aria-label="智能视图">
          <div class="section-head">
            <span class="section-label">智能视图</span>
            <button
              type="button"
              class="section-add-btn"
              aria-label="新建智能视图"
              title="新建智能视图"
              @click="emit('open-save-smart-view')"
            >
              <IconSvg name="plus" :size="16" />
            </button>
          </div>
          <div class="section-body">
            <div v-for="preset in smartViews" :key="preset.id" class="nav-row">
              <button type="button" class="row-main" @click="emit('apply-smart-view', preset)">
                <IconSvg name="filter" :size="16" />
                <span class="row-label">{{ preset.name }}</span>
              </button>
              <button
                type="button"
                class="row-action"
                :aria-label="`删除智能视图 ${preset.name}`"
                @click="emit('delete-smart-view', preset.id)"
              >
                <IconSvg name="close" :size="14" />
              </button>
            </div>
            <button type="button" class="nav-row nav-add-row" @click="emit('open-save-smart-view')">
              <IconSvg name="plus" :size="16" />
              <span class="row-label">新建智能视图</span>
            </button>
          </div>
        </section>

        <section class="nav-section" aria-label="文件夹">
          <div class="section-head">
            <span class="section-label">文件夹</span>
            <button
              type="button"
              class="section-add-btn"
              aria-label="添加 / 新建文件夹"
              title="添加 / 新建文件夹"
              :disabled="libraryReadOnly"
              @click="emit('open-add-mount')"
            >
              <IconSvg name="plus" :size="16" />
            </button>
          </div>
          <div class="section-body">
            <div v-if="!visibleMounts.length" class="section-empty">{{ connected ? '暂无文件夹' : '未连接桌面端' }}</div>
            <div v-for="m in visibleMounts" :key="m.uid" class="mount-wrap">
              <div
                class="nav-row mount-row"
                :class="{
                  'is-active': activeScope === 'mount' && activeMountUid === m.uid && !activeSubPath,
                  'is-offline': m.state !== 'online',
                }"
              >
                <button
                  type="button"
                  class="tree-toggle"
                  :aria-label="`${expanded[m.uid] ? '收起' : '展开'}${m.name}子目录`"
                  :aria-expanded="Boolean(expanded[m.uid])"
                  @click="toggleMount(m.uid)"
                >
                  <IconSvg :name="expanded[m.uid] ? 'chevron-down' : 'chevron-right'" :size="14" />
                </button>
                <button type="button" class="row-main" :title="m.rootPath" @click="emit('select-mount', m.uid)">
                  <IconSvg :name="m.kind === 'system_inbox' ? 'inbox' : expanded[m.uid] ? 'folder-open' : 'folder'" :size="16" />
                  <span class="row-label">{{ m.name }}</span>
                </button>
                <span v-if="m.capability === 'read_only'" class="cap-badge">只读</span>
                <span v-if="m.state !== 'online'" class="cap-badge is-offline">离线</span>
                <button
                  type="button"
                  class="row-action"
                  :aria-label="`管理 ${m.name}`"
                  :aria-expanded="menuUid === m.uid"
                  @click="menuUid = menuUid === m.uid ? '' : m.uid"
                >
                  <IconSvg name="more" :size="14" />
                </button>
                <span class="row-count">{{ m.itemCount }}</span>
              </div>
              <div v-if="menuUid === m.uid" class="mount-actions">
                <button v-if="m.state !== 'online'" type="button" @click="emit('relocate-mount', m.uid); menuUid = ''">
                  <IconSvg name="relink" :size="14" />重新指定位置
                </button>
                <button
                  type="button"
                  :disabled="libraryReadOnly"
                  @click="emit('toggle-mount-capability', m.uid, m.capability === 'read_only' ? 'read_write' : 'read_only'); menuUid = ''"
                >
                  <IconSvg :name="m.capability === 'read_only' ? 'unlock' : 'lock'" :size="14" />
                  {{ m.capability === 'read_only' ? '设为可写' : '设为只读' }}
                </button>
                <button type="button" @click="emit('rescan-mount', m.uid); menuUid = ''">
                  <IconSvg name="refresh" :size="14" />重新扫描
                </button>
                <button v-if="!m.isSystem" type="button" class="is-danger" @click="emit('remove-mount', m.uid); menuUid = ''">
                  <IconSvg name="close" :size="14" />移除
                </button>
              </div>
              <div v-if="expanded[m.uid]" class="subtree">
                <span v-if="loadingTreeMounts[m.uid]" class="subtree-hint">读取子目录…</span>
                <span v-else-if="!treeByMount[m.uid]?.length" class="subtree-hint">无已索引子目录</span>
                <template v-else>
                  <div v-for="node in treeByMount[m.uid]" :key="node.path">
                    <div
                      class="nav-row sub-row"
                      :class="{ 'is-active': activeScope === 'mount' && activeMountUid === m.uid && activeSubPath === node.path }"
                    >
                      <button
                        v-if="node.children.length"
                        type="button"
                        class="tree-toggle"
                        :aria-label="`${expandedPaths[`${m.uid}:${node.path}`] ? '收起' : '展开'}${node.name}`"
                        @click="expandedPaths[`${m.uid}:${node.path}`] = !expandedPaths[`${m.uid}:${node.path}`]"
                      >
                        <IconSvg :name="expandedPaths[`${m.uid}:${node.path}`] ? 'chevron-down' : 'chevron-right'" :size="14" />
                      </button>
                      <span v-else class="tree-leaf-spacer" aria-hidden="true" />
                      <button type="button" class="row-main" :title="node.path" @click="emit('select-mount', m.uid, node.path)">
                        <IconSvg name="folder" :size="16" />
                        <span class="row-label">{{ node.name }}</span>
                      </button>
                      <span class="row-count">{{ node.totalCount }}</span>
                    </div>
                    <button
                      v-for="child in expandedPaths[`${m.uid}:${node.path}`] ? node.children : []"
                      :key="child.path"
                      type="button"
                      class="nav-row sub-row is-third"
                      :class="{ 'is-active': activeScope === 'mount' && activeMountUid === m.uid && activeSubPath === child.path }"
                      :title="child.path"
                      @click="emit('select-mount', m.uid, child.path)"
                    >
                      <IconSvg name="folder" :size="16" />
                      <span class="row-label">{{ child.name }}</span>
                      <span class="row-count">{{ child.totalCount }}</span>
                    </button>
                  </div>
                </template>
              </div>
            </div>
            <button type="button" class="nav-row nav-add-row" :disabled="libraryReadOnly" @click="emit('open-add-mount')">
              <IconSvg name="plus" :size="16" />
              <span class="row-label">添加文件夹</span>
            </button>
          </div>
        </section>
      </template>

      <!-- 次一级：收藏夹 -->
      <template v-else-if="activeSection === 'collections'">
        <nav class="nav-group" aria-label="收藏夹平台">
          <button
            v-for="opt in PLATFORM_OPTIONS"
            :key="opt.value || 'all'"
            type="button"
            class="nav-row"
            :class="{ 'is-active': activeScope === 'collections' && activePlatform === opt.value }"
            @click="emit('select-platform', opt.value)"
          >
            <IconSvg :name="opt.value ? 'globe' : 'bookmark'" :size="16" />
            <span class="row-label">{{ opt.label }}</span>
            <span v-if="!opt.value" class="row-count">{{ counts.collections }}</span>
          </button>
        </nav>
      </template>

      <!-- 次一级：文件夹 -->
      <template v-else-if="activeSection === 'folders'">
        <div class="section-body">
          <div v-if="!visibleMounts.length" class="section-empty">{{ connected ? '暂无文件夹' : '未连接桌面端' }}</div>
          <div v-for="m in visibleMounts" :key="m.uid" class="mount-wrap">
            <div
              class="nav-row mount-row"
              :class="{
                'is-active': activeScope === 'mount' && activeMountUid === m.uid && !activeSubPath,
                'is-offline': m.state !== 'online',
              }"
            >
              <button
                type="button"
                class="tree-toggle"
                :aria-label="`${expanded[m.uid] ? '收起' : '展开'}${m.name}子目录`"
                :aria-expanded="Boolean(expanded[m.uid])"
                @click="toggleMount(m.uid)"
              >
                <IconSvg :name="expanded[m.uid] ? 'chevron-down' : 'chevron-right'" :size="14" />
              </button>
              <button type="button" class="row-main" :title="m.rootPath" @click="emit('select-mount', m.uid)">
                <IconSvg :name="m.kind === 'system_inbox' ? 'inbox' : expanded[m.uid] ? 'folder-open' : 'folder'" :size="16" />
                <span class="row-label">{{ m.name }}</span>
              </button>
              <span v-if="m.capability === 'read_only'" class="cap-badge">只读</span>
              <span v-if="m.state !== 'online'" class="cap-badge is-offline">离线</span>
              <button
                type="button"
                class="row-action"
                :aria-label="`管理 ${m.name}`"
                :aria-expanded="menuUid === m.uid"
                @click="menuUid = menuUid === m.uid ? '' : m.uid"
              >
                <IconSvg name="more" :size="14" />
              </button>
              <span class="row-count">{{ m.itemCount }}</span>
            </div>
            <div v-if="menuUid === m.uid" class="mount-actions">
              <button v-if="m.state !== 'online'" type="button" @click="emit('relocate-mount', m.uid); menuUid = ''">
                <IconSvg name="relink" :size="14" />重新指定位置
              </button>
              <button
                type="button"
                :disabled="libraryReadOnly"
                @click="emit('toggle-mount-capability', m.uid, m.capability === 'read_only' ? 'read_write' : 'read_only'); menuUid = ''"
              >
                <IconSvg :name="m.capability === 'read_only' ? 'unlock' : 'lock'" :size="14" />
                {{ m.capability === 'read_only' ? '设为可写' : '设为只读' }}
              </button>
              <button type="button" @click="emit('rescan-mount', m.uid); menuUid = ''">
                <IconSvg name="refresh" :size="14" />重新扫描
              </button>
              <button v-if="!m.isSystem" type="button" class="is-danger" @click="emit('remove-mount', m.uid); menuUid = ''">
                <IconSvg name="close" :size="14" />移除
              </button>
            </div>
            <div v-if="expanded[m.uid]" class="subtree">
              <span v-if="loadingTreeMounts[m.uid]" class="subtree-hint">读取子目录…</span>
              <span v-else-if="!treeByMount[m.uid]?.length" class="subtree-hint">无已索引子目录</span>
              <template v-else>
                <div v-for="node in treeByMount[m.uid]" :key="node.path">
                  <div
                    class="nav-row sub-row"
                    :class="{ 'is-active': activeScope === 'mount' && activeMountUid === m.uid && activeSubPath === node.path }"
                  >
                    <button
                      v-if="node.children.length"
                      type="button"
                      class="tree-toggle"
                      :aria-label="`${expandedPaths[`${m.uid}:${node.path}`] ? '收起' : '展开'}${node.name}`"
                      @click="expandedPaths[`${m.uid}:${node.path}`] = !expandedPaths[`${m.uid}:${node.path}`]"
                    >
                      <IconSvg :name="expandedPaths[`${m.uid}:${node.path}`] ? 'chevron-down' : 'chevron-right'" :size="14" />
                    </button>
                    <span v-else class="tree-leaf-spacer" aria-hidden="true" />
                    <button type="button" class="row-main" :title="node.path" @click="emit('select-mount', m.uid, node.path)">
                      <IconSvg name="folder" :size="16" />
                      <span class="row-label">{{ node.name }}</span>
                    </button>
                    <span class="row-count">{{ node.totalCount }}</span>
                  </div>
                  <button
                    v-for="child in expandedPaths[`${m.uid}:${node.path}`] ? node.children : []"
                    :key="child.path"
                    type="button"
                    class="nav-row sub-row is-third"
                    :class="{ 'is-active': activeScope === 'mount' && activeMountUid === m.uid && activeSubPath === child.path }"
                    :title="child.path"
                    @click="emit('select-mount', m.uid, child.path)"
                  >
                    <IconSvg name="folder" :size="16" />
                    <span class="row-label">{{ child.name }}</span>
                    <span class="row-count">{{ child.totalCount }}</span>
                  </button>
                </div>
              </template>
            </div>
          </div>
          <button type="button" class="nav-row nav-add-row" :disabled="libraryReadOnly" @click="emit('open-add-mount')">
            <IconSvg name="plus" :size="16" />
            <span class="row-label">添加文件夹</span>
          </button>
        </div>
      </template>

      <!-- 次一级：标签 -->
      <template v-else-if="activeSection === 'tags'">
        <div class="section-body">
          <div v-if="!tags.length" class="section-empty">暂无标签</div>
          <button
            v-for="item in tags"
            :key="item.tag"
            type="button"
            class="nav-row"
            :class="{ 'is-active': activeTags.includes(item.tag) }"
            @click="emit('toggle-global-tag', item.tag)"
          >
            <IconSvg name="tag" :size="16" />
            <span class="row-label">{{ item.tag }}</span>
            <span class="row-count">{{ item.count }}</span>
          </button>
        </div>
      </template>

      <!-- 次一级：扩展 -->
      <template v-else-if="activeSection === 'extensions'">
        <div class="section-body">
          <div v-if="!pluginPages?.length" class="section-empty">暂无扩展页面</div>
          <button
            v-for="entry in pluginPages"
            :key="entry.key"
            type="button"
            class="nav-row"
            :class="{ 'is-active': activePluginKey === entry.key }"
            :title="`${entry.pluginName} · ${entry.title}`"
            @click="emit('open-plugin-page', entry)"
          >
            <IconSvg name="note" :size="16" />
            <span class="row-label">{{ entry.title }}</span>
          </button>
        </div>
      </template>
    </div>
  </aside>
</template>
<style scoped>
.sidebar {
  width: 100%;
  height: 100%;
  min-width: 0;
  display: flex;
  flex-direction: column;
  background: var(--ds-background-primary);
  user-select: none;
}
.panel-head {
  position: relative;
  height: var(--window-header-height, 40px);
  padding: 0 var(--ds-space-md) 0 var(--ds-space-lg);
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--ds-space-xs);
  flex-shrink: 0;
  background: var(--ds-background-primary);
  border-bottom: var(--ds-border-width) solid var(--ds-border-subtle);
}
.panel-title {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif;
  font-size: var(--ds-text-body);
  font-weight: var(--ds-weight-semibold);
  color: var(--ds-foreground-primary);
}
.panel-head-actions {
  display: flex;
  align-items: center;
  gap: var(--ds-space-xs);
  flex-shrink: 0;
}
.head-icon-btn {
  width: var(--ds-size-xs);
  height: var(--ds-size-xs);
  border-radius: var(--ds-radius-md);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--ds-foreground-tertiary);
  transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), color var(--ds-duration-fast) var(--ds-easing-standard);
}
.head-icon-btn:hover:not(:disabled) {
  background: var(--ds-surface-primary);
  color: var(--ds-foreground-primary);
}
.head-clear-btn {
  padding: 0 var(--ds-space-sm);
  height: var(--ds-size-xs);
  border-radius: var(--ds-radius-md);
  font-size: var(--ds-text-mini);
  color: var(--ds-accent);
}
.head-clear-btn:hover { background: var(--ds-accent-tint); }
.head-menu {
  position: absolute;
  top: calc(100% - 4px);
  right: var(--ds-space-sm);
  z-index: 40;
  min-width: 164px;
  padding: var(--ds-space-xs);
  display: flex;
  flex-direction: column;
  gap: 2px;
  background: var(--ds-background-elevated);
  border: var(--ds-border-width) solid var(--ds-border-subtle);
  border-radius: var(--ds-radius-lg);
  box-shadow: var(--ds-shadow-menu);
}
.head-menu button {
  width: 100%;
  min-height: var(--ds-size-sm);
  padding: 0 var(--ds-space-sm);
  border-radius: var(--ds-radius-md);
  display: flex;
  align-items: center;
  justify-content: flex-start;
  gap: var(--ds-space-sm);
  color: var(--ds-foreground-secondary);
  font-size: var(--ds-text-small);
}
.head-menu button:hover:not(:disabled) {
  background: var(--ds-surface-primary);
  color: var(--ds-foreground-primary);
}
.sidebar-body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: var(--ds-space-md) var(--ds-space-md) var(--ds-space-xl);
  display: flex;
  flex-direction: column;
  gap: var(--ds-space-lg);
}
.nav-group,
.nav-section,
.section-body {
  display: flex;
  flex-direction: column;
  gap: var(--ds-space-2xs);
}
.nav-section { gap: var(--ds-space-xs); }
.nav-row {
  --sidebar-fill: transparent;
  position: relative;
  isolation: isolate;
  width: 100%;
  min-height: var(--ds-size-sm);
  padding: 0 var(--ds-space-sm);
  border-radius: var(--ds-radius-md);
  display: flex;
  align-items: center;
  justify-content: flex-start;
  gap: var(--ds-space-sm);
  text-align: left;
  color: var(--ds-foreground-secondary);
  transition:
    color var(--ds-duration-fast) var(--ds-easing-standard),
    transform var(--ds-duration-release) var(--ds-easing-spring-ui);
}
.nav-row::before {
  content: '';
  position: absolute;
  inset: 0;
  z-index: -1;
  border-radius: inherit;
  background: var(--sidebar-fill);
  transition: background-color var(--ds-duration-fast) var(--ds-easing-standard);
}
.nav-row:hover {
  --sidebar-fill: var(--ds-surface-primary);
  color: var(--ds-foreground-primary);
}
.nav-row.is-active {
  --sidebar-fill: var(--ds-surface-secondary);
  color: var(--ds-foreground-primary);
  font-weight: var(--ds-weight-medium);
}
.nav-row > :deep(.icon-svg),
.row-main > :deep(.icon-svg) {
  color: var(--ds-foreground-tertiary);
}
.nav-row.is-active > :deep(.icon-svg),
.nav-row.is-active .row-main > :deep(.icon-svg) {
  color: var(--ds-foreground-primary);
}
.nav-add-row {
  color: var(--ds-foreground-tertiary);
}
.nav-add-row:hover:not(:disabled) {
  color: var(--ds-foreground-primary);
}
.row-label {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif;
  font-size: var(--ds-text-body);
  line-height: var(--ds-leading-small);
}
.row-count {
  flex: none;
  min-width: 20px;
  margin-left: auto;
  padding-left: var(--ds-space-xs);
  text-align: right;
  font-size: var(--ds-text-mini);
  font-weight: var(--ds-weight-regular);
  font-variant-numeric: tabular-nums;
  color: var(--ds-foreground-tertiary);
}
.section-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--ds-space-xs);
  height: var(--ds-size-xs);
  padding: 0 0 0 var(--ds-space-sm);
}
.section-label {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif;
  font-size: var(--ds-text-mini);
  font-weight: var(--ds-weight-medium);
  color: var(--ds-foreground-tertiary);
}
.section-add-btn {
  width: var(--ds-size-xs);
  height: var(--ds-size-xs);
  border-radius: var(--ds-radius-md);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  color: var(--ds-foreground-tertiary);
  transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), color var(--ds-duration-fast) var(--ds-easing-standard);
}
.section-add-btn:hover:not(:disabled) {
  background: var(--ds-surface-primary);
  color: var(--ds-foreground-primary);
}
.section-empty,
.subtree-hint {
  color: var(--ds-foreground-tertiary);
  font-size: var(--ds-text-mini);
  padding: var(--ds-space-xs) var(--ds-space-sm);
}
.mount-row {
  padding-left: 0;
  gap: 0;
}
.mount-row.is-offline { opacity: .65; }
.tree-toggle,
.tree-leaf-spacer {
  width: 16px;
  height: 24px;
  margin-right: 0;
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--ds-foreground-tertiary);
}
.mount-row .tree-toggle :deep(.icon-frame) { width: 16px !important; }
.row-main {
  flex: 1;
  min-width: 0;
  height: var(--ds-size-sm);
  display: flex;
  align-items: center;
  justify-content: flex-start;
  gap: var(--ds-space-sm);
  text-align: left;
  color: inherit;
}
.row-action {
  width: 22px;
  height: 22px;
  flex-shrink: 0;
  border-radius: var(--ds-radius-md);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--ds-foreground-tertiary);
  opacity: 0;
  transition: opacity var(--ds-duration-fast), background-color var(--ds-duration-fast);
}
.nav-row:hover .row-action,
.nav-row:focus-within .row-action { opacity: 1; }
.row-action:hover { background: var(--ds-surface-tertiary); color: var(--ds-foreground-primary); }
.cap-badge {
  color: var(--ds-foreground-tertiary);
  font-size: var(--ds-text-micro);
  white-space: nowrap;
}
.cap-badge.is-offline { color: var(--ds-gold-foreground); }
.mount-actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--ds-space-xs);
  margin: var(--ds-space-xs) 0 var(--ds-space-xs) var(--ds-space-xl);
  padding: var(--ds-space-sm);
  border-radius: var(--ds-radius-lg);
  background: var(--ds-surface-primary);
}
.mount-actions button {
  display: inline-flex;
  align-items: center;
  gap: var(--ds-space-xs);
  padding: var(--ds-space-xs) var(--ds-space-sm);
  font-size: var(--ds-text-mini);
  border-radius: var(--ds-radius-md);
  color: var(--ds-foreground-secondary);
}
.mount-actions button:hover:not(:disabled) {
  background: var(--ds-surface-secondary);
  color: var(--ds-foreground-primary);
}
.mount-actions .is-danger { color: var(--ds-danger-foreground); }
.subtree {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding-left: var(--ds-space-md);
}
.sub-row {
  padding-left: var(--ds-space-xs);
  gap: var(--ds-space-xs);
}
.sub-row.is-third {
  padding-left: var(--ds-space-xl);
  gap: var(--ds-space-sm);
}
</style>
