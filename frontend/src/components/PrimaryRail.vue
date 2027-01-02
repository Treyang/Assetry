<script setup lang="ts">
import { computed, nextTick, watch, onMounted, onUnmounted, ref } from 'vue'
import type { PluginSidebarEntry } from '../utils/pluginSlot'
import IconSvg from './IconSvg.vue'

export type RailSection = 'library' | 'collections' | 'screenshots' | 'extensions'

const props = defineProps<{
  activeSection: RailSection
  pages: PluginSidebarEntry[]
  activePluginKey?: string
  loading: boolean
  hasNoticeDot: boolean
  settingsOpen?: boolean
  homeActive?: boolean
}>()

const emit = defineEmits<{
  'select-section': [section: RailSection]
  'open-plugin-page': [page: PluginSidebarEntry]
  'go-home': []
  refresh: []
  'open-settings': []
}>()
const tray = ref<HTMLElement>()
const expanded = ref(false), pinned = ref(false)
function pin() {
  pinned.value = !pinned.value
  toggle(pinned.value)
}
watch(() => props.pages?.length, count => {
  if (!count) { pinned.value = false; toggle(false) }
})
const active = computed(() => props.settingsOpen ? undefined : props.pages?.find(page => page.key === props.activePluginKey))
function mask(page?: PluginSidebarEntry) {
  return page && /^data:image\/svg\+xml;base64,[\w+/]+=*$/.test(page.icon) ? { maskImage: 'url(' + page.icon + ')' } : null
}
let timer: ReturnType<typeof setTimeout>
function toggle(open: boolean, delay = 0) {
  clearTimeout(timer)
  if (pinned.value && !open) return
  if (delay) timer = setTimeout(() => toggle(open), delay)
  else expanded.value = open
}
function outside(e: Event) {
  if (!tray.value?.contains(e.target as Node)) toggle(false)
}
function escape(e: KeyboardEvent) {
  if (pinned.value || e.key !== 'Escape' || !expanded.value) return
  if (tray.value?.contains(document.activeElement)) tray.value.querySelector('button')?.focus()
  toggle(false)
  e.stopPropagation()
}
async function move(step: number) {
  toggle(true)
  await nextTick()
  const list = Array.from(tray.value?.querySelectorAll('button') ?? [])
  list[(list.indexOf(document.activeElement as HTMLButtonElement) + step + list.length) % list.length]?.focus()
}
onMounted(() => {
  document.addEventListener('pointerdown', outside, true)
  document.addEventListener('focusin', outside)
  document.addEventListener('keydown', escape, true)
})
onUnmounted(() => {
  clearTimeout(timer)
  document.removeEventListener('pointerdown', outside, true)
  document.removeEventListener('focusin', outside)
  document.removeEventListener('keydown', escape, true)
})
</script>
<template>
  <nav class="primary-rail" aria-label="独立栏">
    <button type="button" class="rail-brand" :class="{ 'is-active': homeActive && !settingsOpen }" :aria-pressed="Boolean(homeActive && !settingsOpen)" aria-label="AsseTry 资产树主页" data-tooltip="AsseTry" data-tooltip-pos="bottom" @click="emit('go-home')">
      <img :src="'./assetry.png'" alt="" width="36" height="36" draggable="false" />
    </button>
    <hr class="rail-divider" aria-hidden="true" />
    <div class="rail-group" role="tablist" aria-orientation="vertical" aria-label="主级分类">
      <button type="button" role="tab" class="rail-btn" :class="{ 'is-active': !settingsOpen && !homeActive && activeSection === 'library' }" :aria-selected="!settingsOpen && !homeActive && activeSection === 'library'" aria-label="资产库" data-tooltip="资产库" data-drop-screenshots-library="1" @click="emit('select-section', 'library')">
        <IconSvg name="library" :size="16" />
      </button>
      <button type="button" role="tab" class="rail-btn" :class="{ 'is-active': !settingsOpen && !homeActive && activeSection === 'collections' }" :aria-selected="!settingsOpen && !homeActive && activeSection === 'collections'" aria-label="收藏夹" data-tooltip="收藏" @click="emit('select-section', 'collections')">
        <IconSvg name="bookmark" :size="16" />
      </button>
      <button type="button" role="tab" class="rail-btn" :class="{ 'is-active': !settingsOpen && !homeActive && activeSection === 'screenshots' }" :aria-selected="!settingsOpen && !homeActive && activeSection === 'screenshots'" aria-label="截屏" data-tooltip="截屏" @click="emit('select-section', 'screenshots')">
        <IconSvg name="clothesline" :size="16" />
      </button>
      <div v-if="pages?.length" ref="tray" :style="{ '--tray-height': pages.length * 32 + 'px' }" class="extension-tray" :class="{ expanded }"
        @pointerenter="toggle(true, 120)" @pointerleave="toggle(false, 220)"
        @keydown.down.prevent="move(1)" @keydown.up.prevent="move(-1)">
        <button type="button" class="rail-btn" :class="{ 'is-active': active }" :aria-pressed="pinned"
          aria-label="扩展" :data-tooltip="active?.title || '扩展'" :aria-expanded="expanded" @click="pin">
          <span v-if="mask(active) && !expanded" class="page-icon"><span :style="mask(active)" /></span>
          <IconSvg v-else name="grid" :size="16" />
        </button>
        <div class="extension-list" :inert="!expanded">
          <button v-for="page in pages" :key="page.key" type="button" class="rail-btn" :aria-label="page.title"
            :data-tooltip="page.title" :aria-pressed="page.key === active?.key" @click="toggle(false); emit('open-plugin-page', page)">
            <span v-if="mask(page)" class="page-icon"><span :style="mask(page)" /></span>
            <IconSvg v-else name="grid" :size="16" />
          </button>
        </div>
      </div>
    </div>
    <span class="rail-spacer" aria-hidden="true" />
    <div class="rail-footer">
      <button type="button" class="rail-btn" :class="{ 'is-spinning': loading }" aria-label="同步刷新" data-tooltip="刷新" @click="emit('refresh')">
        <IconSvg name="refresh" :size="18" class="ds-refresh" />
        <span v-if="hasNoticeDot" class="rail-dot" aria-hidden="true" />
      </button>
      <button type="button" class="rail-btn" :class="{ 'is-active': settingsOpen }" :aria-pressed="Boolean(settingsOpen)" aria-label="打开设置" data-tooltip="设置" @click="emit('open-settings')">
        <IconSvg name="settings" :size="18" />
      </button>
    </div>
  </nav>
</template>
<style scoped>
.primary-rail { position: relative; z-index: 45; width: 44px; height: calc(100% + 8px); display: flex; flex-direction: column; align-items: center; gap: var(--ds-space-2xs); padding: 8px 0 0; background: transparent; overflow: visible; user-select: none; }
.rail-brand { position: relative; width: 32px; height: 32px; flex-shrink: 0; border-radius: var(--ds-radius-md); background: transparent; color: var(--ds-accent-contrast); display: inline-flex; align-items: center; justify-content: center; transition: opacity var(--ds-duration-fast) var(--ds-easing-standard), transform var(--ds-duration-release) var(--ds-easing-spring-ui); }
.rail-brand:hover { opacity: .9; }
.rail-brand.is-active { box-shadow: var(--ds-shadow-control), 0 2px 3px var(--ds-shadow-color); }
/* 与主界面顶部横向界线 (--window-bar-height: 48px) 精确共线：8px padding + 32px brand + 2px gap + 5.5px margin-top + 0.5px 半高 = 48px */
.rail-divider { flex: none; width: 18px; height: 1px; margin: 5.5px 0 var(--ds-space-xs); border: 0; background: var(--ds-border-strong); }
.rail-group,
.rail-footer { display: flex; flex-direction: column; align-items: center; gap: var(--ds-space-2xs); }
.rail-spacer { flex: 1; }
.rail-btn { position: relative; width: var(--ds-size-md); height: var(--ds-size-md); flex-shrink: 0; border-radius: var(--ds-radius-md); color: var(--ds-foreground-tertiary); background: transparent; display: inline-flex; align-items: center; justify-content: center; transition: background-color var(--ds-duration-fast) var(--ds-easing-standard), color var(--ds-duration-fast) var(--ds-easing-standard), box-shadow var(--ds-duration-fast) var(--ds-easing-standard), transform var(--ds-duration-release) var(--ds-easing-spring-ui); }
.rail-btn:hover { background: var(--ds-surface-primary); color: var(--ds-foreground-primary); }
.rail-btn.is-active { background: var(--ds-background-primary); color: var(--ds-foreground-primary); box-shadow: var(--ds-shadow-border), inset 0 1px 0 var(--ds-rail-highlight), 0 2px 3px var(--ds-shadow-color); }
:where([data-theme='dark']) .rail-btn.is-active { background: var(--ds-background-elevated); box-shadow: var(--ds-shadow-control); }
/* 截屏拖到「资产库」图标上的明确高亮态：与侧栏文件夹投放共用同一视觉语言 */
.rail-btn.is-drop-target { background: var(--ds-accent-tint); color: var(--ds-accent-foreground); box-shadow: inset 0 0 0 1px var(--ds-accent); }
/* Pond 悬浮短词气泡：仅显示主词，不展示快捷键 */
.rail-dot { position: absolute; top: 6px; right: 6px; width: 6px; height: 6px; border-radius: var(--ds-radius-full); background: var(--ds-accent); box-shadow: 0 0 0 1.5px var(--ds-background-secondary); }
@media (prefers-reduced-motion: no-preference) { html:not([data-motion-paused='true']) .rail-btn.is-spinning :deep(.ds-refresh) { animation: ds-rotate .8s linear infinite; }html:not([data-motion-paused='true']) .rail-btn:active, html:not([data-motion-paused='true']) .rail-brand:active { transform: scale(.94); transition-duration: var(--ds-duration-press); } }
.primary-rail::before, .rail-footer {
  border-radius: 10px;
  background: var(--ds-background-secondary);
  box-shadow: inset 0 0 0 var(--ds-border-width) var(--ds-border-subtle);
}
.primary-rail::before { content: ""; position: absolute; inset: 0 0 100px; z-index: -1; }
.rail-footer { width: 44px; height: 92px; justify-content: center; flex: none; }

/* 遮罩只裁切内层，外层与 Kubai 图标共享投影。 */
.rail-btn :deep(.icon-svg), .page-icon { filter: var(--ds-rail-icon); }
.rail-brand img { filter: drop-shadow(0 1px 1px var(--ds-shadow-color)); }
.page-icon, .page-icon > span { display: block; width: 16px; height: 16px; }
.page-icon > span { background: currentColor; mask-size: contain; mask-repeat: no-repeat; mask-position: center; }

.extension-tray { width: 36px; padding: var(--ds-space-2xs); border-radius: 9px; }
.extension-tray.expanded {
  --ds-rail-icon: var(--ds-rail-icon-light);
  background: linear-gradient(115deg, var(--ds-rail-rim), var(--ds-rail-tray) 44%, var(--ds-rail-base));
  box-shadow: inset 0 1px 0 var(--ds-rail-highlight), inset 0 -1px 1px var(--ds-rail-shade),
    0 1px 2px var(--ds-rail-shade), 0 4px 6px -2px var(--ds-shadow-color);
}
.extension-tray.expanded .rail-btn {
  color: var(--ds-rail-ink); background: transparent; box-shadow: none;
  outline-offset: -2px; outline-color: currentColor;
}
.extension-tray.expanded .rail-btn:hover { background: var(--ds-media-surface-secondary); }
.extension-tray.expanded > .rail-btn[aria-pressed=true] {
  background: var(--ds-media-surface-primary);
  box-shadow: inset 0 1px 2px var(--ds-rail-shade);
}
.extension-tray.expanded .extension-list .rail-btn[aria-pressed=true] {
  background: linear-gradient(155deg, var(--ds-rail-highlight), var(--ds-media-surface-secondary));
  box-shadow: inset 0 1px 0 var(--ds-rail-highlight), 0 1px 2px var(--ds-rail-shade);
}
.extension-list { display: flex; flex-direction: column; overflow: auto; scrollbar-width: none; max-height: 0; opacity: 0; }
.extension-tray.expanded .extension-list { max-height: min(calc(100vh - 300px), var(--tray-height)); opacity: 1; }
@media (prefers-reduced-motion: no-preference) {
  html:not([data-motion-paused='true']) .extension-tray { transition: box-shadow var(--ds-duration-release) ease; }
  html:not([data-motion-paused='true']) .extension-list { transition: max-height var(--ds-duration-release) ease, opacity var(--ds-duration-release) ease; }
}
</style>
