<script setup lang="ts">
import IconSvg from './IconSvg.vue'

export type RailSection = 'library' | 'collections' | 'tags' | 'extensions'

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
@media (prefers-reduced-motion: no-preference) {
  html:not([data-motion-paused='true']) .rail-btn.is-spinning :deep(.ds-refresh) { animation: ds-rotate .8s linear infinite; }
  html:not([data-motion-paused='true']) .rail-btn:active,
  html:not([data-motion-paused='true']) .rail-brand:active { transform: scale(.94); transition-duration: var(--ds-duration-press); }
}
</style>
