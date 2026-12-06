<script setup lang="ts">
import { computed, ref } from 'vue'
import type {
  ExtCountDTO,
  KindGroup,
  MountDTO,
  MountPluginSlotItem,
  ScopeType,
  TagCountDTO,
} from '../types/ipc'
import { KIND_GROUP_OPTIONS, kindGroupLabel } from '../utils/format'
import IconSvg from './IconSvg.vue'

const props = defineProps<{
  scopeTitle: string
  total: number
  scope: ScopeType
  assetsOnly: boolean
  query: string
  kindGroup: KindGroup
  scopePinned: boolean
  scopePillLabel: string
  activeSubPath: string
  activeMount?: MountDTO | null
  selectedExts: string[]
  selectedTags: string[]
  availableExts: ExtCountDTO[]
  topTags: TagCountDTO[]
  inspectorOpen: boolean
  loading: boolean
  /** M3 插件槽位预留：非空时在文件夹顶栏显示切换胶囊，空时不渲染任何假按钮 */
  pluginSlots?: MountPluginSlotItem[]
  activePluginId?: string
}>()

const emit = defineEmits<{
  (e: 'update:query', val: string): void
  (e: 'update:kindGroup', val: KindGroup): void
  (e: 'toggle-assets-only'): void
  (e: 'clear-scope-pin'): void
  (e: 'clear-sub-path'): void
  (e: 'toggle-ext', ext: string): void
  (e: 'toggle-tag', tag: string): void
  (e: 'clear-filters'): void
  (e: 'open-save-smart-view'): void
  (e: 'open-create-note'): void
  (e: 'refresh'): void
  (e: 'toggle-inspector'): void
  (e: 'select-plugin', pluginId: string): void
}>()

const searchInputRef = ref<HTMLInputElement | null>(null)
const showAllExts = ref(false)

defineExpose({
  focusSearch() {
    searchInputRef.value?.focus()
    searchInputRef.value?.select()
  },
})

const hasActiveFilter = computed(
  () =>
    props.query.trim().length > 0 ||
    props.kindGroup !== '' ||
    props.selectedExts.length > 0 ||
    props.selectedTags.length > 0,
)

const showSecondaryBar = computed(
  () =>
    props.kindGroup !== '' ||
    props.selectedExts.length > 0 ||
    props.selectedTags.length > 0 ||
    (props.query.trim().length > 0 && (props.availableExts.length > 0 || props.topTags.length > 0)),
)

const visibleExts = computed(() => {
  if (showAllExts.value) return props.availableExts
  return props.availableExts.slice(0, 6)
})

const hiddenExtCount = computed(() => Math.max(0, props.availableExts.length - 6))
</script>

<template>
  <header class="top-wrap">
    <div class="topbar">
      <!-- 左侧标题 + 精选轻筛 + M3 插件槽位预留 -->
      <div class="bar-left">
        <h1 class="scope-title" :title="scopeTitle">{{ scopeTitle }}</h1>
        <span class="scope-total">{{ total }}</span>

        <button
          v-if="scope !== 'collections'"
          type="button"
          class="assets-pill"
          :class="{ 'is-active': assetsOnly }"
          :aria-pressed="assetsOnly"
          title="仅看精选资产"
          @click="emit('toggle-assets-only')"
        >
          <IconSvg name="spark" :size="12" />
          <span>仅看精选</span>
        </button>

        <!-- M3 文件夹插件切换插槽（无插件时不渲染） -->
        <slot name="plugin-switch">
          <div v-if="pluginSlots && pluginSlots.length > 0" class="plugin-slot-group" role="tablist">
            <button
              type="button"
              class="plugin-tab"
              :class="{ 'is-active': !activePluginId }"
              @click="emit('select-plugin', '')"
            >
              默认视图
            </button>
            <button
              v-for="slotItem in pluginSlots"
              :key="slotItem.id"
              type="button"
              class="plugin-tab"
              :class="{ 'is-active': activePluginId === slotItem.id }"
              @click="emit('select-plugin', slotItem.id)"
            >
              {{ slotItem.title }}
            </button>
          </div>
        </slot>
      </div>

      <!-- 居中全库搜索框（内嵌 6 大类下拉 + 局部范围胶囊 + 存为智能视图） -->
      <div class="search-shell">
        <div class="kind-select-wrap" title="按 6 大类型筛选">
          <select
            class="kind-select"
            :value="kindGroup"
            aria-label="按类型筛选"
            @change="emit('update:kindGroup', ($event.target as HTMLSelectElement).value as KindGroup)"
          >
            <option v-for="opt in KIND_GROUP_OPTIONS" :key="opt.value" :value="opt.value">
              {{ opt.label }}
            </option>
          </select>
          <span class="kind-select-label" aria-hidden="true">
            {{ kindGroupLabel(kindGroup) }}
            <IconSvg name="chevron-down" :size="11" />
          </span>
        </div>

        <span class="search-divider" aria-hidden="true" />

        <button
          v-if="scopePinned && scopePillLabel"
          type="button"
          class="scope-chip"
          title="点击取消范围限制，切回全库搜索"
          @click="emit('clear-scope-pin')"
        >
          <span>{{ scopePillLabel }}</span>
          <IconSvg name="close" :size="11" />
        </button>

        <button
          v-if="activeSubPath"
          type="button"
          class="scope-chip is-subpath"
          title="点击返回目录根层级"
          @click="emit('clear-sub-path')"
        >
          <span>/{{ activeSubPath }}</span>
          <IconSvg name="close" :size="11" />
        </button>

        <IconSvg name="search" :size="14" class="search-icon" />

        <input
          ref="searchInputRef"
          type="search"
          class="search-input"
          :value="query"
          :placeholder="scopePinned ? `在「${scopePillLabel}」中搜索…` : '全库搜索标题、OCR、备注、标签…'"
          aria-label="搜索资产"
          @input="emit('update:query', ($event.target as HTMLInputElement).value)"
        />

        <button
          v-if="query"
          type="button"
          class="clear-query-btn"
          aria-label="清空搜索词"
          @click="emit('update:query', '')"
        >
          <IconSvg name="close" :size="12" />
        </button>

        <button
          v-if="hasActiveFilter"
          type="button"
          class="save-sv-btn"
          title="将当前筛选条件保存为智能视图"
          @click="emit('open-save-smart-view')"
        >
          存视图
        </button>
        <kbd v-else class="kbd-hint">⌘F</kbd>
      </div>

      <!-- 右侧操作组 -->
      <div class="bar-right">
        <button
          type="button"
          class="btn btn-primary"
          title="新建一条笔记"
          @click="emit('open-create-note')"
        >
          <IconSvg name="plus" :size="13" />
          <span>记一条</span>
        </button>

        <button
          type="button"
          class="icon-btn"
          :class="{ 'is-spinning': loading }"
          title="刷新当前视图"
          aria-label="刷新"
          @click="emit('refresh')"
        >
          <IconSvg name="refresh" :size="15" />
        </button>

        <button
          type="button"
          class="icon-btn"
          :class="{ 'is-active': inspectorOpen }"
          :aria-pressed="inspectorOpen"
          title="切换检查器 (I)"
          aria-label="切换右侧检查器"
          @click="emit('toggle-inspector')"
        >
          <IconSvg name="panel-right" :size="15" />
        </button>
      </div>
    </div>

    <!-- 动态二级筛选条（真实格式 chips + 高频标签 chips + 清空筛选） -->
    <div v-if="showSecondaryBar" class="secondary-bar">
      <div class="chip-group">
        <template v-if="availableExts.length > 0">
          <span class="chip-label">格式</span>
          <button
            v-for="item in visibleExts"
            :key="item.ext"
            type="button"
            class="filter-chip"
            :class="{ 'is-active': selectedExts.includes(item.ext) }"
            @click="emit('toggle-ext', item.ext)"
          >
            <span>{{ item.ext }}</span>
            <span class="chip-cnt">{{ item.count }}</span>
          </button>
          <button
            v-if="hiddenExtCount > 0"
            type="button"
            class="filter-chip is-more"
            @click="showAllExts = !showAllExts"
          >
            {{ showAllExts ? '收起' : `更多 +${hiddenExtCount}` }}
          </button>
        </template>

        <template v-if="topTags.length > 0">
          <span class="chip-label">标签</span>
          <button
            v-for="item in topTags.slice(0, 8)"
            :key="item.tag"
            type="button"
            class="filter-chip"
            :class="{ 'is-active': selectedTags.includes(item.tag) }"
            @click="emit('toggle-tag', item.tag)"
          >
            <span>#{{ item.tag }}</span>
            <span class="chip-cnt">{{ item.count }}</span>
          </button>
        </template>

        <span
          v-if="availableExts.length === 0 && topTags.length === 0 && kindGroup"
          class="empty-filter-hint"
        >
          当前范围下暂无「{{ kindGroupLabel(kindGroup) }}」文件
        </span>
      </div>

      <button
        v-if="hasActiveFilter"
        type="button"
        class="clear-all-btn"
        @click="emit('clear-filters')"
      >
        清空筛选
      </button>
    </div>
  </header>
</template>

<style scoped>
.top-wrap {
  flex-shrink: 0;
  background: var(--surface);
  border-bottom: 1px solid var(--line);
}

.topbar {
  height: var(--topbar-h);
  padding: 0 16px;
  display: flex;
  align-items: center;
  gap: 12px;
}

.bar-left {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  flex-shrink: 1;
}

.scope-title {
  margin: 0;
  font-size: 15px;
  font-weight: 620;
  letter-spacing: -0.02em;
  color: var(--ink);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 170px;
}

.scope-total {
  font-size: 12px;
  color: var(--light-muted);
  font-variant-numeric: tabular-nums;
}

.assets-pill {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 26px;
  padding: 0 9px;
  border-radius: 999px;
  border: 1px solid var(--line);
  background: var(--paper);
  color: var(--muted);
  font-size: 11.5px;
  font-weight: 520;
  flex-shrink: 0;
  transition: background-color 140ms, border-color 140ms, color 140ms;
}

.assets-pill:hover {
  background: var(--soft);
  color: var(--ink);
}

.assets-pill.is-active {
  background: var(--accent-soft);
  border-color: var(--accent);
  color: var(--accent);
}

.plugin-slot-group {
  display: inline-flex;
  align-items: center;
  background: var(--soft);
  border-radius: var(--radius-sm);
  padding: 2px;
  gap: 2px;
}

.plugin-tab {
  height: 22px;
  padding: 0 8px;
  border-radius: 4px;
  font-size: 11.5px;
  color: var(--muted);
}

.plugin-tab.is-active {
  background: var(--surface);
  color: var(--ink);
  box-shadow: var(--shadow-sm);
}

.search-shell {
  flex: 1;
  min-width: 200px;
  max-width: 520px;
  margin: 0 auto;
  height: 34px;
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 0 8px 0 4px;
  background: var(--paper);
  border: 1px solid var(--line);
  border-radius: var(--radius-md);
  transition: border-color 150ms, box-shadow 150ms, background-color 150ms;
}

.search-shell:focus-within {
  background: var(--surface);
  border-color: var(--accent);
  box-shadow: 0 0 0 3px var(--accent-ring);
}

.kind-select-wrap {
  position: relative;
  display: inline-flex;
  align-items: center;
  height: 26px;
  padding: 0 7px;
  border-radius: 6px;
  color: var(--ink-secondary);
  flex-shrink: 0;
}

.kind-select-wrap:hover {
  background: var(--soft);
}

.kind-select {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  opacity: 0;
  cursor: pointer;
}

.kind-select-label {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  font-size: 11.5px;
  font-weight: 520;
  pointer-events: none;
  white-space: nowrap;
}

.search-divider {
  width: 1px;
  height: 14px;
  background: var(--line);
  flex-shrink: 0;
}

.scope-chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 22px;
  padding: 0 7px;
  border-radius: 5px;
  background: var(--accent-soft);
  color: var(--accent);
  font-size: 11px;
  font-weight: 540;
  flex-shrink: 0;
  max-width: 120px;
}

.scope-chip span {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.scope-chip.is-subpath {
  background: var(--soft);
  color: var(--ink-secondary);
}

.search-icon {
  color: var(--light-muted);
  flex-shrink: 0;
}

.search-input {
  flex: 1;
  min-width: 60px;
  border: 0;
  background: transparent;
  font-size: 12.5px;
  color: var(--ink);
  outline: none;
}

.search-input::placeholder {
  color: var(--light-muted);
}

.search-input::-webkit-search-cancel-button {
  -webkit-appearance: none;
}

.clear-query-btn {
  width: 20px;
  height: 20px;
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--muted);
}

.clear-query-btn:hover {
  background: var(--soft);
  color: var(--ink);
}

.save-sv-btn {
  height: 22px;
  padding: 0 7px;
  border-radius: 5px;
  background: var(--soft);
  border: 1px solid var(--line);
  font-size: 11px;
  color: var(--ink-secondary);
  flex-shrink: 0;
}

.save-sv-btn:hover {
  background: var(--accent-soft);
  border-color: var(--accent);
  color: var(--accent);
}

.kbd-hint {
  font-family: inherit;
  font-size: 10.5px;
  color: var(--light-muted);
  border: 1px solid var(--line);
  background: var(--surface);
  border-radius: 4px;
  padding: 0 4px;
  line-height: 18px;
  flex-shrink: 0;
}

.bar-right {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.is-spinning svg {
  animation: spin 0.8s linear infinite;
}

@keyframes spin {
  to {
    transform: rotate(360deg);
  }
}

.secondary-bar {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 7px 16px;
  background: var(--paper);
  border-top: 1px solid var(--line-subtle);
  flex-wrap: wrap;
}

.chip-group {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
  flex: 1;
  min-width: 0;
}

.chip-label {
  font-size: 11px;
  color: var(--light-muted);
  margin-right: 2px;
}

.filter-chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 23px;
  padding: 0 8px;
  border-radius: 999px;
  background: var(--surface);
  border: 1px solid var(--line);
  font-size: 11.5px;
  color: var(--ink-secondary);
}

.filter-chip:hover {
  border-color: var(--accent);
  color: var(--ink);
}

.filter-chip.is-active {
  background: var(--accent-soft);
  border-color: var(--accent);
  color: var(--accent);
  font-weight: 560;
}

.filter-chip.is-more {
  border-style: dashed;
  color: var(--muted);
}

.chip-cnt {
  font-size: 10.5px;
  color: var(--light-muted);
  font-variant-numeric: tabular-nums;
}

.empty-filter-hint {
  font-size: 11.5px;
  color: var(--muted);
}

.clear-all-btn {
  font-size: 11.5px;
  color: var(--accent);
  padding: 3px 6px;
  border-radius: 5px;
  flex-shrink: 0;
}

.clear-all-btn:hover {
  background: var(--accent-soft);
}
</style>
