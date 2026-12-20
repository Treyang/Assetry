<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import type { CountsDTO, MountCapability, MountDTO, PreferencesDTO, ScopeType, SmartViewPreset, TagCountDTO, TreeNodeDTO } from '../types/ipc'
import type { PluginSidebarEntry } from '../utils/pluginSlot'
import IconSvg from './IconSvg.vue'
const props = defineProps<{
  counts: CountsDTO; mounts: MountDTO[]; tags: TagCountDTO[]; smartViews: SmartViewPreset[]
  activeScope: ScopeType; activeMountUid: string; activeSubPath: string; activeTags: string[]
  treeByMount: Record<string, TreeNodeDTO[]>; loadingTreeMounts: Record<string, boolean>
  connected: boolean; preferences: PreferencesDTO; libraryReadOnly: boolean; triageCount?: number
  pluginPages?: PluginSidebarEntry[]; activePluginKey?: string
}>()
const emit = defineEmits<{
  'select-scope': [scope: ScopeType]; 'select-mount': [mountUid: string, subPath?: string]; 'expand-mount': [mountUid: string]
  'open-add-mount': []; 'toggle-mount-capability': [mountUid: string, next: MountCapability]
  'rescan-mount': [mountUid: string]; 'remove-mount': [mountUid: string]; 'relocate-mount': [mountUid: string]
  'apply-smart-view': [preset: SmartViewPreset]; 'delete-smart-view': [id: string]; 'toggle-global-tag': [tag: string]
  'open-settings': []; 'open-plugin-page': [entry: PluginSidebarEntry]; 'toggle-sidebar': []
}>()
type SidebarSectionKey = 'folders' | 'smartViews' | 'extensions' | 'tags'
const expanded = reactive<Record<string, boolean>>({}), expandedPaths = reactive<Record<string, boolean>>({})
const sectionsOpen = reactive<Record<SidebarSectionKey, boolean>>({ folders: true, smartViews: true, extensions: true, tags: false })
const menuUid = ref(''), bodyRef = ref<HTMLElement | null>(null), fadeActive = ref(false), fadeStart = ref('0px'), fadeEnd = ref('0px')
const visibleMounts = computed(() => props.mounts.filter((m) => m.kind !== 'system_collections'))
const avatarColor = computed(() => ({ terracotta: '#b9654d', sage: '#5d8069', blue: '#537797', plum: '#87657f', amber: '#9d7846' }[props.preferences.avatarTone] ?? '#b9654d'))
const initials = computed(() => props.preferences.initials || Array.from(props.preferences.displayName)[0] || 'A')
const toggleMount = (uid: string) => { expanded[uid] = !expanded[uid]; if (expanded[uid]) emit('expand-mount', uid) }
const toggleSection = (k: SidebarSectionKey) => { sectionsOpen[k] = !sectionsOpen[k]; void nextTick(updateScrollFade) }
function updateScrollFade() {
  const el = bodyRef.value; if (!el) return
  fadeActive.value = el.scrollHeight > el.clientHeight + 1
  fadeStart.value = el.scrollTop > 8 ? '24px' : '0px'
  fadeEnd.value = el.scrollHeight - el.scrollTop - el.clientHeight > 8 ? '24px' : '0px'
}
let fadeObserver: ResizeObserver | null = null
onMounted(() => { fadeObserver = new ResizeObserver(updateScrollFade); if (bodyRef.value) fadeObserver.observe(bodyRef.value); void nextTick(updateScrollFade) })
onBeforeUnmount(() => fadeObserver?.disconnect())
</script>
<template>
  <aside class="sidebar" aria-label="主导航">
    <div class="brand-head"><button type="button" class="icon-btn sidebar-toggle" aria-pressed="true" aria-label="切换左侧导航栏" @click="emit('toggle-sidebar')"><IconSvg name="panel-left" /></button><span class="brand-title">assetry</span></div>
    <div ref="bodyRef" class="sidebar-body scroller" data-scroll-fade :data-fade-active="fadeActive ? 'on' : 'off'" :style="{ '--sf-start': fadeStart, '--sf-end': fadeEnd }" @scroll.passive="updateScrollFade">
      <nav class="nav-section" aria-label="空间"><button type="button" class="nav-row" :class="{ 'is-active': activeScope === 'assets' }" @click="emit('select-scope', 'assets')"><IconSvg name="spark" /><span class="row-label">资产</span></button><button type="button" class="nav-row" :class="{ 'is-active': activeScope === 'triage' }" @click="emit('select-scope', 'triage')"><IconSvg name="triage" /><span class="row-label">待整理</span></button><button type="button" class="nav-row" :class="{ 'is-active': activeScope === 'all' }" @click="emit('select-scope', 'all')"><IconSvg name="all" /><span class="row-label">全部</span></button><button type="button" class="nav-row" :class="{ 'is-active': activeScope === 'collections' }" @click="emit('select-scope', 'collections')"><IconSvg name="bookmark" /><span class="row-label">收藏夹</span></button><button type="button" class="nav-row" :class="{ 'is-active': activeScope === 'untagged' }" @click="emit('select-scope', 'untagged')"><IconSvg name="untagged" /><span class="row-label">无标签</span></button></nav>
      <section class="nav-section">
        <div class="section-head"><button type="button" class="section-toggle" :class="{ 'is-collapsed': !sectionsOpen.folders }" :aria-expanded="sectionsOpen.folders" @click="toggleSection('folders')"><span>文件夹</span></button><button type="button" class="section-add-btn" aria-label="添加 / 新建文件夹" title="添加 / 新建文件夹" :disabled="libraryReadOnly" @click="emit('open-add-mount')"><IconSvg name="plus" :size="16" /></button></div>
        <div v-if="sectionsOpen.folders" class="section-body">
          <div v-if="!visibleMounts.length" class="section-empty">{{ connected ? '暂无文件夹' : '未连接桌面端' }}</div>
          <div v-for="m in visibleMounts" :key="m.uid" class="mount-wrap"><div class="nav-row mount-row" :class="{ 'is-active': activeScope === 'mount' && activeMountUid === m.uid && !activeSubPath, 'is-offline': m.state !== 'online' }"><button type="button" class="tree-toggle" :aria-label="`${expanded[m.uid] ? '收起' : '展开'}${m.name}子目录`" :aria-expanded="Boolean(expanded[m.uid])" @click="toggleMount(m.uid)"><IconSvg :name="expanded[m.uid] ? 'chevron-down' : 'chevron-right'" /></button><button type="button" class="mount-main" :title="m.rootPath" @click="emit('select-mount', m.uid)"><IconSvg :name="m.kind === 'system_inbox' ? 'inbox' : expanded[m.uid] ? 'folder-open' : 'folder'" /><span class="row-label">{{ m.name }}</span></button><span v-if="m.capability === 'read_only'" class="cap-badge">只读</span><span v-if="m.state !== 'online'" class="cap-badge is-offline">离线</span><button type="button" class="row-action" :aria-label="`管理 ${m.name}`" :aria-expanded="menuUid === m.uid" @click="menuUid = menuUid === m.uid ? '' : m.uid"><IconSvg name="more" /></button></div>
            <div v-if="menuUid === m.uid" class="mount-actions"><button v-if="m.state !== 'online'" type="button" @click="emit('relocate-mount', m.uid); menuUid = ''"><IconSvg name="relink" />重新指定位置</button><button type="button" :disabled="libraryReadOnly" @click="emit('toggle-mount-capability', m.uid, m.capability === 'read_only' ? 'read_write' : 'read_only'); menuUid = ''"><IconSvg :name="m.capability === 'read_only' ? 'unlock' : 'lock'" />{{ m.capability === 'read_only' ? '设为可写' : '设为只读' }}</button><button type="button" @click="emit('rescan-mount', m.uid); menuUid = ''"><IconSvg name="refresh" />重新扫描</button><button v-if="!m.isSystem" type="button" class="is-danger" @click="emit('remove-mount', m.uid); menuUid = ''"><IconSvg name="close" />移除</button></div>
            <div v-if="expanded[m.uid]" class="subtree"><span v-if="loadingTreeMounts[m.uid]" class="subtree-hint">读取子目录…</span><span v-else-if="!treeByMount[m.uid]?.length" class="subtree-hint">无已索引子目录</span><template v-else><div v-for="node in treeByMount[m.uid]" :key="node.path"><div class="nav-row sub-row" :class="{ 'is-active': activeScope === 'mount' && activeMountUid === m.uid && activeSubPath === node.path }"><button v-if="node.children.length" type="button" class="tree-toggle" :aria-label="`${expandedPaths[`${m.uid}:${node.path}`] ? '收起' : '展开'}${node.name}`" @click="expandedPaths[`${m.uid}:${node.path}`] = !expandedPaths[`${m.uid}:${node.path}`]"><IconSvg :name="expandedPaths[`${m.uid}:${node.path}`] ? 'chevron-down' : 'chevron-right'" /></button><button type="button" class="mount-main" :title="node.path" @click="emit('select-mount', m.uid, node.path)"><IconSvg name="folder" /><span class="row-label">{{ node.name }}</span></button></div><button v-for="child in expandedPaths[`${m.uid}:${node.path}`] ? node.children : []" :key="child.path" type="button" class="nav-row sub-row is-third" :class="{ 'is-active': activeScope === 'mount' && activeMountUid === m.uid && activeSubPath === child.path }" :title="child.path" @click="emit('select-mount', m.uid, child.path)"><IconSvg name="folder" /><span class="row-label">{{ child.name }}</span></button></div></template></div>
          </div>
        </div>
      </section>
      <section v-if="smartViews.length" class="nav-section"><div class="section-head"><button type="button" class="section-toggle" :class="{ 'is-collapsed': !sectionsOpen.smartViews }" :aria-expanded="sectionsOpen.smartViews" @click="toggleSection('smartViews')"><span>智能视图</span></button></div><div v-if="sectionsOpen.smartViews" class="section-body"><div v-for="preset in smartViews" :key="preset.id" class="nav-row"><button type="button" class="mount-main" @click="emit('apply-smart-view', preset)"><IconSvg name="filter" /><span class="row-label">{{ preset.name }}</span></button><button type="button" class="row-action" :aria-label="`删除智能视图 ${preset.name}`" @click="emit('delete-smart-view', preset.id)"><IconSvg name="close" /></button></div></div></section>
      <section v-if="pluginPages?.length" class="nav-section"><div class="section-head"><button type="button" class="section-toggle" :class="{ 'is-collapsed': !sectionsOpen.extensions }" :aria-expanded="sectionsOpen.extensions" @click="toggleSection('extensions')"><span>扩展</span></button></div><div v-if="sectionsOpen.extensions" class="section-body"><button v-for="entry in pluginPages" :key="entry.key" type="button" class="nav-row" :class="{ 'is-active': activePluginKey === entry.key }" :title="`${entry.pluginName} · ${entry.title}`" @click="emit('open-plugin-page', entry)"><IconSvg name="note" /><span class="row-label">{{ entry.title }}</span></button></div></section>
      <section class="nav-section"><div class="section-head"><button type="button" class="section-toggle" :class="{ 'is-collapsed': !sectionsOpen.tags }" :aria-expanded="sectionsOpen.tags" @click="toggleSection('tags')"><span>标签</span></button></div><div v-if="sectionsOpen.tags" class="tag-cloud"><span v-if="!tags.length" class="section-empty">暂无标签</span><button v-for="item in tags" :key="item.tag" type="button" :class="{ 'is-active': activeTags.includes(item.tag) }" @click="emit('toggle-global-tag', item.tag)">#{{ item.tag }}<span>{{ item.count }}</span></button></div></section>
    </div>
    <button type="button" class="account-card" aria-label="打开设置，快捷键 Command 逗号" @click="emit('open-settings')"><span class="account-avatar" :style="{ backgroundColor: avatarColor }">{{ initials }}</span><span class="account-copy"><strong>{{ preferences.displayName || '本地用户' }}</strong></span><IconSvg name="settings" /></button>
  </aside>
</template>
<style scoped>
.sidebar { width: 100%; height: 100%; background: var(--ds-background-secondary); display: flex; flex-direction: column; user-select: none; min-width: 0; }
.brand-head { height: var(--window-header-height, 40px); padding: 0 var(--ds-space-md) 0 76px; display: flex; align-items: center; gap: var(--ds-space-xs); flex-shrink: 0; -webkit-app-region: drag; }
.brand-head .sidebar-toggle { flex-shrink: 0; } .brand-title { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--ds-text-title); font-weight: 600; letter-spacing: -0.03em; line-height: 1; color: var(--ds-foreground-primary); }
.sidebar-body { flex: 1; min-height: 0; overflow-y: auto; padding: 12px 16px 24px; display: flex; flex-direction: column; gap: 24px; }
.nav-section, .section-body { display: flex; flex-direction: column; gap: var(--ds-space-xs); }
.nav-row { --sidebar-fill: transparent; position: relative; isolation: isolate; min-height: var(--ds-size-md); padding: 0 var(--ds-space-sm); border-radius: var(--ds-radius-md); display: flex; align-items: center; gap: var(--ds-space-sm); color: var(--ds-foreground-secondary); width: 100%; text-align: left; transition: transform var(--ds-duration-release) var(--ds-easing-spring-ui); }
.nav-row::before { content: ''; position: absolute; inset: 0; z-index: -1; background: var(--sidebar-fill); border-radius: inherit; transition: background var(--ds-duration-fast) var(--ds-easing-standard); }
.nav-row:hover { --sidebar-fill: var(--ds-surface-primary); color: var(--ds-foreground-primary); }
.nav-row.is-active { --sidebar-fill: var(--ds-surface-secondary); color: var(--ds-foreground-primary); font-weight: var(--ds-weight-semibold); }
.nav-row > :deep(.icon-svg) { color: var(--ds-foreground-tertiary); } .nav-row.is-active > :deep(.icon-svg) { color: var(--ds-accent); }
.row-label { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-body); line-height: 20px; }
.section-head { display: flex; align-items: center; gap: var(--ds-space-xs); height: var(--ds-size-sm); padding: 0; }
.section-toggle { flex: 1; min-width: 0; height: 100%; justify-content: flex-start; text-align: left; padding: 0 var(--ds-space-sm); border-radius: var(--ds-radius-md); color: var(--ds-foreground-primary); font-size: 16px; font-weight: var(--ds-weight-semibold); line-height: 22px; transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), color var(--ds-duration-fast) var(--ds-easing-standard), transform var(--ds-duration-release) var(--ds-easing-spring-ui); }
.section-toggle.is-collapsed { color: var(--ds-foreground-secondary); } .section-toggle:hover { background: var(--ds-surface-primary); color: var(--ds-foreground-primary); }
.section-toggle > span { font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; }
.section-add-btn { width: var(--ds-size-xs); height: var(--ds-size-xs); margin-right: var(--ds-space-sm); border-radius: var(--ds-radius-md); display: grid; place-items: center; flex-shrink: 0; color: var(--ds-foreground-tertiary); transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), color var(--ds-duration-fast) var(--ds-easing-standard), transform var(--ds-duration-release) var(--ds-easing-spring-ui); }
.section-add-btn:hover:not(:disabled) { background: var(--ds-surface-primary); color: var(--ds-accent); } .section-add-btn:disabled { opacity: var(--ds-opacity-disabled); cursor: not-allowed; }
.section-empty, .subtree-hint { color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); padding: 4px var(--ds-space-sm); }
.mount-row { padding: 0 var(--ds-space-sm) 0 var(--ds-space-xs); gap: var(--ds-space-xs); } .mount-row.is-offline { opacity: .65; }
.tree-toggle { width: 24px; height: 24px; display: grid; place-items: center; color: var(--ds-foreground-tertiary); flex-shrink: 0; }
.mount-main { flex: 1; min-width: 0; display: flex; align-items: center; gap: var(--ds-space-sm); height: var(--ds-size-md); text-align: left; color: inherit; }
.row-action { width: 24px; height: 24px; border-radius: var(--ds-radius-md); display: grid; place-items: center; color: var(--ds-foreground-tertiary); opacity: 0; transition: opacity var(--ds-duration-fast), transform var(--ds-duration-release) var(--ds-easing-spring-ui); }
.nav-row:hover .row-action, .nav-row:focus-within .row-action { opacity: 1; } .row-action:hover { background: var(--ds-surface-tertiary); }
.cap-badge { color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); white-space: nowrap; } .cap-badge.is-offline { color: var(--ds-gold-foreground); }
.mount-actions { display: flex; flex-wrap: wrap; gap: 4px; margin: 4px 0 4px 24px; padding: 8px; border-radius: var(--ds-radius-lg); background: var(--ds-surface-primary); }
.mount-actions button { display: inline-flex; align-items: center; gap: 4px; padding: 4px 8px; font-size: var(--ds-text-mini); border-radius: var(--ds-radius-md); color: var(--ds-foreground-secondary); }
.mount-actions button:hover:not(:disabled) { background: var(--ds-surface-secondary); color: var(--ds-foreground-primary); } .mount-actions .is-danger { color: var(--ds-danger-foreground); }
.subtree { display: flex; flex-direction: column; gap: var(--ds-space-xs); padding-left: var(--ds-space-md); } .sub-row .mount-main { height: var(--ds-size-md); } .sub-row.is-third { padding-left: 28px; }
.tag-cloud { display: flex; flex-wrap: wrap; gap: 4px; padding: 4px; }
.tag-cloud button { border-radius: var(--ds-radius-full); background: var(--ds-surface-primary); padding: 4px 12px; color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); }
.tag-cloud button.is-active { background: var(--ds-accent-tint); color: var(--ds-accent); } .tag-cloud button span { margin-left: 4px; font-size: var(--ds-text-micro); font-variant-numeric: tabular-nums; }
.account-card { margin: 12px 12px 4px; padding: 12px; display: flex; align-items: center; gap: 12px; border-radius: var(--ds-radius-lg); background: transparent; color: var(--ds-foreground-primary); text-align: left; flex-shrink: 0; transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), transform var(--ds-duration-release) var(--ds-easing-spring-ui); }
.account-card:hover { background: var(--ds-surface-primary); }
.account-avatar { width: var(--ds-size-sm); height: var(--ds-size-sm); display: grid; place-items: center; border-radius: var(--ds-radius-full); color: #fff; flex-shrink: 0; font-size: var(--ds-text-small); }
.account-copy { min-width: 0; flex: 1; display: flex; align-items: center; }
.account-copy strong { font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-body); font-weight: var(--ds-weight-medium); line-height: 20px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.account-card > :deep(.icon-svg) { color: var(--ds-foreground-tertiary); }
</style>
