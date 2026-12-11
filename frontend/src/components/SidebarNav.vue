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
  'select-scope': [scope: ScopeType]; 'select-mount': [mountUid: string, subPath?: string]
  'expand-mount': [mountUid: string]; 'open-add-mount': []
  'toggle-mount-capability': [mountUid: string, next: MountCapability]
  'rescan-mount': [mountUid: string]; 'remove-mount': [mountUid: string]
  'relocate-mount': [mountUid: string]; 'apply-smart-view': [preset: SmartViewPreset]
  'delete-smart-view': [id: string]; 'toggle-global-tag': [tag: string]; 'open-settings': []
  'open-plugin-page': [entry: PluginSidebarEntry]
}>()
const expanded = reactive<Record<string, boolean>>({})
const expandedPaths = reactive<Record<string, boolean>>({})
const tagsOpen = ref(false)
const menuUid = ref('')
const visibleMounts = computed(() => props.mounts.filter((mount) => mount.kind !== 'system_collections'))
const avatarColor = computed(() => ({ terracotta: '#b9654d', sage: '#5d8069', blue: '#537797', plum: '#87657f', amber: '#9d7846' }[props.preferences.avatarTone] ?? '#b9654d'))
const initials = computed(() => props.preferences.initials || Array.from(props.preferences.displayName)[0] || 'A')
function toggleMount(uid: string) { expanded[uid] = !expanded[uid]; if (expanded[uid]) emit('expand-mount', uid) }

/** 滚动边缘渐隐：按滚动位置切 data-fade-active 与上下渐隐长度。 */
const bodyRef = ref<HTMLElement | null>(null)
const fadeActive = ref(false)
const fadeStart = ref('0px')
const fadeEnd = ref('0px')
function updateScrollFade() {
  const el = bodyRef.value
  if (!el) return
  const canScroll = el.scrollHeight > el.clientHeight + 1
  fadeActive.value = canScroll
  fadeStart.value = el.scrollTop > 8 ? '24px' : '0px'
  fadeEnd.value = el.scrollHeight - el.scrollTop - el.clientHeight > 8 ? '24px' : '0px'
}
let fadeObserver: ResizeObserver | null = null
onMounted(() => {
  fadeObserver = new ResizeObserver(() => updateScrollFade())
  if (bodyRef.value) fadeObserver.observe(bodyRef.value)
  void nextTick(updateScrollFade)
})
onBeforeUnmount(() => fadeObserver?.disconnect())
</script>

<template>
  <aside class="sidebar" aria-label="主导航">
    <div class="traffic-light-spacer" aria-hidden="true" />
    <div class="brand-head"><span class="brand-title"><IconSvg name="logo" :size="18" /><span>assetry</span></span></div>
    <div ref="bodyRef" class="sidebar-body scroller" data-scroll-fade :data-fade-active="fadeActive ? 'on' : 'off'" :style="{ '--sf-start': fadeStart, '--sf-end': fadeEnd }" @scroll.passive="updateScrollFade">
      <nav class="nav-section" aria-label="空间"><button type="button" class="nav-row" :class="{ 'is-active': activeScope === 'assets' }" @click="emit('select-scope', 'assets')"><IconSvg name="spark" /><span class="row-label">资产</span><span class="row-count">{{ counts.assets }}</span></button><button type="button" class="nav-row" :class="{ 'is-active': activeScope === 'triage' }" @click="emit('select-scope', 'triage')"><IconSvg name="triage" /><span class="row-label">待整理</span><span class="row-count triage-badge">{{ triageCount ?? 0 }}</span></button><button type="button" class="nav-row" :class="{ 'is-active': activeScope === 'all' }" @click="emit('select-scope', 'all')"><IconSvg name="all" /><span class="row-label">全部</span><span class="row-count">{{ counts.all }}</span></button><button type="button" class="nav-row" :class="{ 'is-active': activeScope === 'collections' }" @click="emit('select-scope', 'collections')"><IconSvg name="bookmark" /><span class="row-label">收藏夹</span><span class="row-count">{{ counts.collections }}</span></button><button type="button" class="nav-row" :class="{ 'is-active': activeScope === 'untagged' }" @click="emit('select-scope', 'untagged')"><IconSvg name="untagged" /><span class="row-label">无标签</span><span class="row-count">{{ counts.untagged }}</span></button></nav>
      <section class="nav-section"><div class="section-head"><span>文件夹</span><span>{{ visibleMounts.length }}</span></div><div v-if="!visibleMounts.length" class="section-empty">{{ connected ? '暂无文件夹' : '未连接桌面端' }}</div><div v-for="mount in visibleMounts" :key="mount.uid" class="mount-wrap"><div class="nav-row mount-row" :class="{ 'is-active': activeScope === 'mount' && activeMountUid === mount.uid && !activeSubPath, 'is-offline': mount.state !== 'online' }"><button type="button" class="tree-toggle" :aria-label="`${expanded[mount.uid] ? '收起' : '展开'}${mount.name}子目录`" :aria-expanded="Boolean(expanded[mount.uid])" @click="toggleMount(mount.uid)"><IconSvg :name="expanded[mount.uid] ? 'chevron-down' : 'chevron-right'" :size="12" /></button><button type="button" class="mount-main" :title="mount.rootPath" @click="emit('select-mount', mount.uid)"><IconSvg :name="mount.kind === 'system_inbox' ? 'inbox' : expanded[mount.uid] ? 'folder-open' : 'folder'" /><span class="row-label">{{ mount.name }}</span></button><span v-if="mount.capability === 'read_only'" class="cap-badge">只读</span><span v-if="mount.state !== 'online'" class="cap-badge is-offline">离线</span><button type="button" class="row-action" :aria-label="`管理 ${mount.name}`" :aria-expanded="menuUid === mount.uid" @click="menuUid = menuUid === mount.uid ? '' : mount.uid"><IconSvg name="more" :size="12" /></button><span class="row-count">{{ mount.itemCount }}</span></div>
        <div v-if="menuUid === mount.uid" class="mount-actions"><button v-if="mount.state !== 'online'" type="button" @click="emit('relocate-mount', mount.uid); menuUid = ''"><IconSvg name="relink" />重新指定位置</button><button type="button" :disabled="libraryReadOnly" @click="emit('toggle-mount-capability', mount.uid, mount.capability === 'read_only' ? 'read_write' : 'read_only'); menuUid = ''"><IconSvg :name="mount.capability === 'read_only' ? 'unlock' : 'lock'" />{{ mount.capability === 'read_only' ? '设为可写' : '设为只读' }}</button><button type="button" @click="emit('rescan-mount', mount.uid); menuUid = ''"><IconSvg name="refresh" />重新扫描</button><button v-if="!mount.isSystem" type="button" class="is-danger" @click="emit('remove-mount', mount.uid); menuUid = ''"><IconSvg name="close" />移除</button></div>
        <div v-if="expanded[mount.uid]" class="subtree"><span v-if="loadingTreeMounts[mount.uid]" class="subtree-hint">读取子目录…</span><span v-else-if="!treeByMount[mount.uid]?.length" class="subtree-hint">无已索引子目录</span><template v-else><div v-for="node in treeByMount[mount.uid]" :key="node.path"><div class="nav-row sub-row" :class="{ 'is-active': activeScope === 'mount' && activeMountUid === mount.uid && activeSubPath === node.path }"><button v-if="node.children.length" type="button" class="tree-toggle" :aria-label="`${expandedPaths[`${mount.uid}:${node.path}`] ? '收起' : '展开'}${node.name}`" @click="expandedPaths[`${mount.uid}:${node.path}`] = !expandedPaths[`${mount.uid}:${node.path}`]"><IconSvg :name="expandedPaths[`${mount.uid}:${node.path}`] ? 'chevron-down' : 'chevron-right'" :size="12" /></button><button type="button" class="mount-main" :title="node.path" @click="emit('select-mount', mount.uid, node.path)"><IconSvg name="folder" /><span class="row-label">{{ node.name }}</span><span class="row-count">{{ node.totalCount }}</span></button></div><button v-for="child in expandedPaths[`${mount.uid}:${node.path}`] ? node.children : []" :key="child.path" type="button" class="nav-row sub-row is-third" :class="{ 'is-active': activeScope === 'mount' && activeMountUid === mount.uid && activeSubPath === child.path }" :title="child.path" @click="emit('select-mount', mount.uid, child.path)"><IconSvg name="folder" :size="12" /><span class="row-label">{{ child.name }}</span><span class="row-count">{{ child.totalCount }}</span></button></div></template></div>
      </div><button type="button" class="add-mount-btn" :disabled="libraryReadOnly" @click="emit('open-add-mount')"><IconSvg name="plus" />添加 / 新建文件夹</button></section>
      <section v-if="smartViews.length" class="nav-section"><div class="section-head"><span>智能视图</span><span>{{ smartViews.length }}</span></div><div v-for="preset in smartViews" :key="preset.id" class="nav-row"><button type="button" class="mount-main" @click="emit('apply-smart-view', preset)"><IconSvg name="filter" /><span class="row-label">{{ preset.name }}</span></button><button type="button" class="row-action" :aria-label="`删除智能视图 ${preset.name}`" @click="emit('delete-smart-view', preset.id)"><IconSvg name="close" :size="12" /></button></div></section>
      <section v-if="pluginPages?.length" class="nav-section"><div class="section-head"><span>扩展</span><span>{{ pluginPages.length }}</span></div><button v-for="entry in pluginPages" :key="entry.key" type="button" class="nav-row" :class="{ 'is-active': activePluginKey === entry.key }" :title="`${entry.pluginName} · ${entry.title}`" @click="emit('open-plugin-page', entry)"><IconSvg name="note" /><span class="row-label">{{ entry.title }}</span><span class="row-count">{{ entry.pluginName }}</span></button></section>
      <section class="nav-section"><button type="button" class="section-head section-toggle" :aria-expanded="tagsOpen" @click="tagsOpen = !tagsOpen"><IconSvg :name="tagsOpen ? 'chevron-down' : 'chevron-right'" :size="12" /><span>标签</span><span>{{ tags.length }}</span></button><div v-if="tagsOpen" class="tag-cloud"><span v-if="!tags.length" class="section-empty">暂无标签</span><button v-for="item in tags" :key="item.tag" type="button" :class="{ 'is-active': activeTags.includes(item.tag) }" @click="emit('toggle-global-tag', item.tag)">#{{ item.tag }}<span>{{ item.count }}</span></button></div></section>
    </div>
    <button type="button" class="account-card" aria-label="打开设置，快捷键 Command 逗号" @click="emit('open-settings')"><span class="account-avatar" :style="{ backgroundColor: avatarColor }">{{ initials }}</span><span class="account-copy"><strong>{{ preferences.displayName || '本地用户' }}</strong><span>{{ preferences.role || '本地档案' }}</span></span><IconSvg name="settings" /></button>
  </aside>
</template>

<style scoped>
/* Pond 侧栏：220px 默认可拖 180–320px（由 App --window-left-track 驱动），28px 行高、13px 字号、柔和圆角选中态。 */
.sidebar { width: 100%; height: 100%; background: var(--ds-background-secondary); display: flex; flex-direction: column; user-select: none; min-width: 0; }
.traffic-light-spacer { flex-shrink: 0; height: 28px; -webkit-app-region: drag; }
.brand-head { padding: 0 var(--ds-space-lg) var(--ds-space-md); display: flex; align-items: center; justify-content: space-between; flex-shrink: 0; -webkit-app-region: drag; }
.brand-title { display: flex; align-items: center; gap: 8px; color: var(--ds-accent); }
.brand-title span { font-size: var(--ds-text-title); font-weight: 600; letter-spacing: -.04em; color: var(--ds-foreground-primary); }
.sidebar-body { flex: 1; min-height: 0; overflow-y: auto; padding: var(--ds-space-sm) var(--ds-space-md) var(--ds-space-lg); display: flex; flex-direction: column; gap: var(--ds-space-2xl); }
.nav-section { display: flex; flex-direction: column; gap: var(--ds-space-2xs); }
.nav-row { --sidebar-fill: transparent; position: relative; isolation: isolate; min-height: var(--ds-size-sm); padding: 0 var(--ds-space-md); border-radius: var(--ds-radius-md); display: flex; align-items: center; gap: var(--ds-space-md); color: var(--ds-foreground-secondary); width: 100%; text-align: left; }
.nav-row::before { content: ''; position: absolute; inset: 1px 0; z-index: -1; background: var(--sidebar-fill); border-radius: inherit; transition: background var(--ds-duration-fast) var(--ds-easing-standard); }
.nav-row:hover { --sidebar-fill: var(--ds-surface-primary); color: var(--ds-foreground-primary); }
.nav-row.is-active { --sidebar-fill: var(--ds-surface-secondary); color: var(--ds-foreground-primary); font-weight: var(--ds-weight-semibold); }
.nav-row > :deep(.icon-svg) { color: var(--ds-foreground-tertiary); }
.nav-row.is-active > :deep(.icon-svg) { color: var(--ds-accent); }
/* 021：中文标签用系统 CJK 字体栈——用户自定义的装饰西文字体无中文字形时，行盒度量仍由它主导，会把中文字形顶偏数像素；字面本来就是回退的 CJK 字形，显式声明后度量归位、外观不变。 */
.row-label { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: 13px; line-height: 20px; }
/* 数字列：固定 28px 槽宽 + 右对齐，全侧栏（空间行/文件夹行/分区头/子行）右边缘竖切成一条线。 */
/* 数字列（020）：全侧栏统一 20px 高数字槽、行内竖向居中、右对齐；分区头与导航行同为 28px 高，
   数字中心与文字中心落在同一水平线，侧栏数字竖切成一条直线，不再逐行漂移。 */
.row-count { margin-left: auto; min-width: 28px; height: 20px; display: inline-flex; align-items: center; justify-content: flex-end; line-height: 1; text-box: trim-both cap alphabetic; font-family: var(--ds-font-mono); font-size: var(--ds-text-mini); color: var(--ds-foreground-tertiary); font-variant-numeric: tabular-nums; flex-shrink: 0; }
.triage-badge { min-width: 28px; height: 20px; padding: 0 var(--ds-space-sm); border-radius: var(--ds-radius-full); background: var(--ds-accent-tint); color: var(--ds-accent-foreground); justify-content: center; }
.section-head { display: flex; align-items: center; gap: 8px; height: var(--ds-size-sm); padding: 0 var(--ds-space-md); color: var(--ds-foreground-tertiary); font-size: var(--ds-text-small); font-weight: var(--ds-weight-medium); }
.section-head > span:not(:last-child) { font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; }
.section-head span:last-child { margin-left: auto; min-width: 28px; height: 20px; display: inline-flex; align-items: center; justify-content: flex-end; line-height: 1; text-box: trim-both cap alphabetic; font-family: var(--ds-font-mono); font-variant-numeric: tabular-nums; flex-shrink: 0; }
.section-toggle { width: 100%; text-align: left; }
.section-empty, .subtree-hint { color: var(--ds-foreground-tertiary); font-size: var(--ds-text-small); padding: 4px var(--ds-space-md); }
.mount-row { padding: 0 var(--ds-space-md) 0 var(--ds-space-2xs); gap: var(--ds-space-xs); }
/* 操作钮 DOM 已前移到数字列左侧：数字恒居行尾 28px 槽，悬停显隐操作钮不再顶偏数字右缘。 */
.mount-row .row-count { margin-left: 0; }
.mount-row.is-offline { opacity: .65; }
.tree-toggle { width: 20px; height: 24px; display: grid; place-items: center; color: var(--ds-foreground-tertiary); flex-shrink: 0; }
.mount-main { flex: 1; min-width: 0; display: flex; align-items: center; gap: var(--ds-space-md); height: var(--ds-size-sm); text-align: left; color: inherit; }
.row-action { width: 24px; height: 24px; border-radius: var(--ds-radius-sm); display: grid; place-items: center; color: var(--ds-foreground-tertiary); opacity: 0; }
.nav-row:hover .row-action, .nav-row:focus-within .row-action { opacity: 1; }
.row-action:hover { background: var(--ds-surface-tertiary); }
.cap-badge { color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); white-space: nowrap; }
.cap-badge.is-offline { color: var(--ds-gold-contrast); }
.mount-actions { display: flex; flex-wrap: wrap; gap: 4px; margin: 4px 4px 4px 24px; padding: 4px; border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-md); background: var(--ds-background-elevated); box-shadow: var(--ds-shadow-raised); }
.mount-actions button { display: inline-flex; align-items: center; gap: 4px; padding: 4px; font-size: var(--ds-text-mini); border-radius: var(--ds-radius-sm); color: var(--ds-foreground-secondary); }
.mount-actions button:hover:not(:disabled) { background: var(--ds-surface-primary); color: var(--ds-foreground-primary); }
.mount-actions .is-danger { color: var(--ds-danger-foreground); }
.subtree { display: flex; flex-direction: column; gap: var(--ds-space-2xs); padding-left: var(--ds-space-lg); }
.sub-row .mount-main { height: var(--ds-size-sm); }
.sub-row.is-third { padding-left: 28px; }
.add-mount-btn { display: flex; gap: 8px; align-items: center; min-height: var(--ds-size-sm); padding: 4px var(--ds-space-md); color: var(--ds-foreground-tertiary); font-size: var(--ds-text-small); border: var(--ds-border-width) dashed var(--ds-border-strong); border-radius: var(--ds-radius-md); margin-top: var(--ds-space-xs); }
.add-mount-btn:hover:not(:disabled) { color: var(--ds-accent); border-color: var(--ds-accent); }
.tag-cloud { display: flex; flex-wrap: wrap; gap: 4px; padding: 4px; }
.tag-cloud button { border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-full); background: var(--ds-surface-primary); padding: 4px 8px; color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); }
.tag-cloud button.is-active { background: var(--ds-accent-tint); border-color: var(--ds-accent); color: var(--ds-accent); }
.tag-cloud button span { margin-left: 4px; font-size: var(--ds-text-micro); font-variant-numeric: tabular-nums; }
.account-card { margin: var(--ds-space-md); padding: var(--ds-space-md); display: flex; align-items: center; gap: var(--ds-space-md); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-xl); background: var(--ds-background-elevated); color: var(--ds-foreground-primary); text-align: left; flex-shrink: 0; box-shadow: var(--ds-shadow-raised); transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), border-color var(--ds-duration-fast) var(--ds-easing-standard); }
.account-card:hover { background: var(--ds-surface-primary); }
.account-avatar { width: var(--ds-size-md); height: var(--ds-size-md); display: grid; place-items: center; border-radius: var(--ds-radius-full); color: #fff; flex-shrink: 0; font-size: var(--ds-text-small); }
.account-copy { min-width: 0; flex: 1; display: flex; flex-direction: column; gap: 2px; }
.account-copy strong { font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-small); line-height: 1.35; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.account-copy span { font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-mini); line-height: 1.35; color: var(--ds-foreground-tertiary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.account-card > :deep(.icon-svg) { color: var(--ds-foreground-tertiary); }
</style>
