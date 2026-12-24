<script setup lang="ts">
import IconSvg from './IconSvg.vue'

export type RailSection = 'library' | 'collections' | 'folders' | 'tags' | 'extensions'

defineProps<{
  activeSection: RailSection
  hasPlugins: boolean
  loading: boolean
  hasNoticeDot: boolean
  settingsOpen?: boolean
  homeActive?: boolean
}>()

const emit = defineEmits<{
  'select-section': [section: RailSection]
  'go-home': []
  refresh: []
  'open-settings': []
}>()
</script>
<template>
  <nav class="primary-rail" aria-label="主级导航">
    <button
      type="button"
      class="rail-brand"
      :class="{ 'is-active': homeActive && !settingsOpen }"
      :aria-pressed="Boolean(homeActive && !settingsOpen)"
      aria-label="assetry 资产树主页"
      data-tooltip="assetry"
      @click="emit('go-home')"
    >
      <IconSvg name="logo" :size="16" />
    </button>
    <hr class="rail-divider" aria-hidden="true" />
    <div class="rail-group" role="tablist" aria-orientation="vertical" aria-label="主级分类">
      <button
        type="button"
        role="tab"
        class="rail-btn"
        :class="{ 'is-active': !settingsOpen && !homeActive && activeSection === 'library' }"
        :aria-selected="!settingsOpen && !homeActive && activeSection === 'library'"
        aria-label="资产库"
        data-tooltip="资产库"
        @click="emit('select-section', 'library')"
      >
        <IconSvg name="library" :size="16" />
      </button>
      <button
        type="button"
        role="tab"
        class="rail-btn"
        :class="{ 'is-active': !settingsOpen && !homeActive && activeSection === 'collections' }"
        :aria-selected="!settingsOpen && !homeActive && activeSection === 'collections'"
        aria-label="收藏夹"
        data-tooltip="收藏"
        @click="emit('select-section', 'collections')"
      >
        <IconSvg name="bookmark" :size="16" />
      </button>
      <button
        type="button"
        role="tab"
        class="rail-btn"
        :class="{ 'is-active': !settingsOpen && !homeActive && activeSection === 'folders' }"
        :aria-selected="!settingsOpen && !homeActive && activeSection === 'folders'"
        aria-label="文件夹"
        data-tooltip="文件夹"
        @click="emit('select-section', 'folders')"
      >
        <IconSvg name="folder" :size="16" />
      </button>
      <button
        type="button"
        role="tab"
        class="rail-btn"
        :class="{ 'is-active': !settingsOpen && !homeActive && activeSection === 'tags' }"
        :aria-selected="!settingsOpen && !homeActive && activeSection === 'tags'"
        aria-label="标签"
        data-tooltip="标签"
        @click="emit('select-section', 'tags')"
      >
        <IconSvg name="tag" :size="16" />
      </button>
      <button
        v-if="hasPlugins"
        type="button"
        role="tab"
        class="rail-btn"
        :class="{ 'is-active': !settingsOpen && !homeActive && activeSection === 'extensions' }"
        :aria-selected="!settingsOpen && !homeActive && activeSection === 'extensions'"
        aria-label="扩展"
        data-tooltip="扩展"
        @click="emit('select-section', 'extensions')"
      >
        <IconSvg name="grid" :size="16" />
      </button>
    </div>
    <span class="rail-spacer" aria-hidden="true" />
    <div class="rail-footer">
      <button
        type="button"
        class="rail-btn"
        :class="{ 'is-spinning': loading }"
        aria-label="同步刷新"
        data-tooltip="刷新"
        @click="emit('refresh')"
      >
        <IconSvg name="refresh" :size="14" class="ds-refresh" />
        <span v-if="hasNoticeDot" class="rail-dot" aria-hidden="true" />
      </button>
      <button
        type="button"
        class="rail-btn"
        :class="{ 'is-active': settingsOpen }"
        :aria-pressed="Boolean(settingsOpen)"
        aria-label="打开设置"
        data-tooltip="设置"
        @click="emit('open-settings')"
      >
        <IconSvg name="settings" :size="18" />
      </button>
    </div>
  </nav>
</template>
<style scoped>
.primary-rail {
  position: relative;
  z-index: 45;
  width: 100%;
  height: 100%;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--ds-space-2xs);
  padding: var(--ds-space-sm) var(--ds-space-sm) var(--ds-space-md);
  background: transparent;
  overflow: visible;
  user-select: none;
}
.rail-brand {
  position: relative;
  width: var(--ds-size-sm);
  height: var(--ds-size-sm);
  flex-shrink: 0;
  border-radius: var(--ds-radius-md);
  background: var(--ds-accent);
  color: var(--ds-accent-contrast);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  transition: opacity var(--ds-duration-fast) var(--ds-easing-standard), transform var(--ds-duration-release) var(--ds-easing-spring-ui);
}
.rail-brand:hover { opacity: .9; }
.rail-brand.is-active { box-shadow: 0 0 0 2px var(--ds-background-secondary), 0 0 0 3.5px var(--ds-accent); }
.rail-divider {
  flex: none;
  width: 18px;
  height: 1px;
  margin: var(--ds-space-xs) 0;
  border: 0;
  background: var(--ds-border-strong);
}
.rail-group,
.rail-footer {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--ds-space-2xs);
}
.rail-spacer { flex: 1; }
.rail-btn {
  position: relative;
  width: var(--ds-size-md);
  height: var(--ds-size-md);
  flex-shrink: 0;
  border-radius: var(--ds-radius-md);
  color: var(--ds-foreground-tertiary);
  background: transparent;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  transition:
    background-color var(--ds-duration-fast) var(--ds-easing-standard),
    color var(--ds-duration-fast) var(--ds-easing-standard),
    box-shadow var(--ds-duration-fast) var(--ds-easing-standard),
    transform var(--ds-duration-release) var(--ds-easing-spring-ui);
}
.rail-btn:hover {
  background: var(--ds-surface-primary);
  color: var(--ds-foreground-primary);
}
.rail-btn.is-active {
  background: var(--ds-background-primary);
  color: var(--ds-foreground-primary);
  box-shadow: var(--ds-shadow-border), var(--ds-shadow-low);
}
[data-theme='dark'] .rail-btn.is-active {
  background: var(--ds-background-elevated);
  box-shadow: var(--ds-shadow-control);
}
/* Pond 悬浮短词气泡：仅显示主词，不展示快捷键 */
.primary-rail [data-tooltip]::after {
  content: attr(data-tooltip);
  position: absolute;
  left: calc(100% + 10px);
  top: 50%;
  transform: translate(-3px, -50%) scale(0.96);
  padding: var(--ds-space-xs) var(--ds-space-md);
  border-radius: var(--ds-radius-md);
  background: var(--ds-background-elevated);
  color: var(--ds-foreground-primary);
  box-shadow: var(--ds-shadow-menu);
  font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif;
  font-size: var(--ds-text-small);
  font-weight: var(--ds-weight-medium);
  line-height: var(--ds-leading-small);
  white-space: nowrap;
  opacity: 0;
  pointer-events: none;
  z-index: 60;
  transition: opacity var(--ds-duration-snap) var(--ds-easing-decelerate), transform var(--ds-duration-snap) var(--ds-easing-decelerate);
}
.primary-rail [data-tooltip]:hover::after,
.primary-rail [data-tooltip]:focus-visible::after {
  opacity: 1;
  transform: translate(0, -50%) scale(1);
}
.rail-dot {
  position: absolute;
  top: 6px;
  right: 6px;
  width: 6px;
  height: 6px;
  border-radius: var(--ds-radius-full);
  background: var(--ds-accent);
  box-shadow: 0 0 0 1.5px var(--ds-background-secondary);
}
@media (prefers-reduced-motion: reduce) {
  .primary-rail [data-tooltip]::after { transition: opacity var(--ds-duration-snap); transform: translateY(-50%); }
  .primary-rail [data-tooltip]:hover::after,
  .primary-rail [data-tooltip]:focus-visible::after { transform: translateY(-50%); }
}
html[data-motion-paused='true'] .primary-rail [data-tooltip]::after { transition: opacity var(--ds-duration-snap); transform: translateY(-50%); }
html[data-motion-paused='true'] .primary-rail [data-tooltip]:hover::after,
html[data-motion-paused='true'] .primary-rail [data-tooltip]:focus-visible::after { transform: translateY(-50%); }
@media (prefers-reduced-motion: no-preference) {
  html:not([data-motion-paused='true']) .rail-btn.is-spinning :deep(.ds-refresh) { animation: ds-rotate .8s linear infinite; }
  html:not([data-motion-paused='true']) .rail-btn:active,
  html:not([data-motion-paused='true']) .rail-brand:active { transform: scale(.94); transition-duration: var(--ds-duration-press); }
}
</style>
