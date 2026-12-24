<script setup lang="ts">
import { computed } from 'vue'
const props = defineProps<{
  name: 'logo' | 'library' | 'all' | 'bookmark' | 'untagged' | 'folder' | 'folder-open' | 'inbox' | 'chevron-right' | 'chevron-down' | 'chevron-left' | 'arrow-left' | 'arrow-right' | 'plus' | 'search' | 'refresh' | 'panel-right' | 'spark' | 'tag' | 'trash' | 'undo' | 'close' | 'copy' | 'external' | 'finder' | 'eye' | 'note' | 'calendar' | 'move' | 'more' | 'check' | 'lock' | 'unlock' | 'file-text' | 'video' | 'music' | 'code' | 'link' | 'alert' | 'save' | 'filter' | 'archive' | 'globe' | 'settings' | 'tree' | 'gallery' | 'download' | 'play' | 'pause' | 'model' | 'palette' | 'sidebar' | 'folder-plus' | 'relink' | 'grid' | 'arrow-up-right' | 'view-masonry' | 'view-grid' | 'view-justified' | 'view-list' | 'sliders' | 'sort' | 'swatch' | 'panel-left' | 'doc' | 'sheet' | 'slides' | 'pdf' | 'book' | 'clock'
  size?: number
}>()
const glyphSize = computed(() => props.size ?? 18)
const frameSize = computed(() => Math.max(24, glyphSize.value))
</script>
<template>
  <span class="icon-svg icon-frame" :class="`icon-${name}`" :style="{ width: `${frameSize}px`, height: `${frameSize}px` }" aria-hidden="true">
    <svg class="icon-glyph" :width="glyphSize" :height="glyphSize" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
      <template v-if="name === 'logo'"><rect x="3.75" y="3.75" width="16.5" height="16.5" rx="4.5" /><path d="M8.5 15.5V11a3.5 3.5 0 0 1 7 0v4.5" /><circle class="solid-fill" cx="12" cy="16.2" r="1.4" /></template>
      <template v-else-if="name === 'library'"><path d="M7.5 4.5h9M5.5 8h13" /><rect x="3.75" y="11" width="16.5" height="9" rx="2.5" /><path d="M9 15h6" /></template>
      <template v-else-if="name === 'all' || name === 'grid'"><rect x="3.5" y="3.5" width="7" height="7" rx="2" /><rect x="13.5" y="3.5" width="7" height="7" rx="2" /><rect x="3.5" y="13.5" width="7" height="7" rx="2" /><rect class="accent-fill" x="13.5" y="13.5" width="7" height="7" rx="2" /></template>
      <template v-else-if="name === 'bookmark'"><path d="M6 4.5h12a1 1 0 0 1 1 1v14.8l-7-4.2-7 4.2V5.5a1 1 0 0 1 1-1Z" /><path class="accent-stroke" d="m9 9 2 2 4-3" /></template>
      <template v-else-if="name === 'untagged' || name === 'tag'"><path d="M4 11.8V5.5A1.5 1.5 0 0 1 5.5 4h6.3l7.7 7.7a1.5 1.5 0 0 1 0 2.1l-5.7 5.7a1.5 1.5 0 0 1-2.1 0L4 11.8Z" /><circle class="accent-fill" cx="8.3" cy="8.3" r="1.2" /></template>
      <template v-else-if="name === 'folder' || name === 'folder-plus'"><path d="M3.5 6.8A1.8 1.8 0 0 1 5.3 5h4.3l2 2.2h7.1a1.8 1.8 0 0 1 1.8 1.8v8.2a1.8 1.8 0 0 1-1.8 1.8H5.3a1.8 1.8 0 0 1-1.8-1.8V6.8Z" /><path v-if="name === 'folder-plus'" class="accent-stroke" d="M12 10.5v5m-2.5-2.5h5" /></template>
      <template v-else-if="name === 'folder-open'"><path d="M5.2 5.5h3.9l1.9 2h7.8a1.7 1.7 0 0 1 1.7 1.7v1.1H5.1L3.4 17V7.2a1.7 1.7 0 0 1 1.8-1.7Z" /><path d="M4.2 10.8h15.6l-1.7 6.3a1.7 1.7 0 0 1-1.6 1.2H7.3a1.7 1.7 0 0 1-1.6-1.2L4.2 10.8Z" /></template>
      <template v-else-if="name === 'inbox'"><path d="M4 13.5 6.3 5.5h11.4l2.3 8v5a1.5 1.5 0 0 1-1.5 1.5h-13A1.5 1.5 0 0 1 4 18.5v-5Z" /><path d="M4 13.5h4.5l1.5 2.2h4l1.5-2.2H20" /></template>
      <template v-else-if="name === 'chevron-right'"><path d="m9.5 6.5 5.5 5.5-5.5 5.5" /></template>
      <template v-else-if="name === 'chevron-down'"><path d="m6.5 9.5 5.5 5.5 5.5-5.5" /></template>
      <template v-else-if="name === 'chevron-left'"><path d="m14.5 6.5-5.5 5.5 5.5 5.5" /></template>
      <template v-else-if="name === 'arrow-left'"><path d="M19 12H5m0 0 6-6m-6 6 6 6" /></template>
      <template v-else-if="name === 'arrow-right'"><path d="M5 12h14m0 0-6-6m6 6-6 6" /></template>
      <template v-else-if="name === 'plus'"><path d="M12 5v14M5 12h14" /></template>
      <template v-else-if="name === 'search'"><g class="search-lens"><circle cx="11" cy="11" r="6.5" /><path d="m16 16 4 4" /></g></template>
      <template v-else-if="name === 'refresh'"><path d="M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8" /><path d="M21 3v5h-5" /><path d="M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16" /><path d="M8 16H3v5" /></template>
      <template v-else-if="name === 'panel-right' || name === 'sidebar'"><rect x="3.5" y="4.5" width="17" height="15" rx="3" /><path d="M14.5 4.5v15" /></template>
      <template v-else-if="name === 'spark'"><path d="m12 3 2.2 6.2 6.3 2.8-6.3 2.8L12 21l-2.2-6.2L3.5 12l6.3-2.8L12 3Z" /></template>
      <template v-else-if="name === 'trash'"><path d="M4.5 7h15M9.5 4.5h5" /><path d="M6.8 7 7.6 19a1.5 1.5 0 0 0 1.5 1.4h5.8a1.5 1.5 0 0 0 1.5-1.4L17.2 7M10 11v5m4-5v5" /></template>
      <template v-else-if="name === 'undo'"><path d="M9 14 4 9l5-5" /><path d="M4 9h10.5a5.5 5.5 0 0 1 5.5 5.5 5.5 5.5 0 0 1-5.5 5.5H11" /></template>
      <template v-else-if="name === 'close'"><path d="m6.5 6.5 11 11m0-11-11 11" /></template>
      <template v-else-if="name === 'copy'"><rect x="9" y="9" width="11" height="11" rx="2" /><path d="M5 15H4.8A1.8 1.8 0 0 1 3 13.2V4.8A1.8 1.8 0 0 1 4.8 3h8.4A1.8 1.8 0 0 1 15 4.8V5" /></template>
      <template v-else-if="name === 'external' || name === 'arrow-up-right'"><path d="M14 4.5h5.5V10M10.5 13.5l9-9" /><path v-if="name === 'external'" d="M18.5 13.5v4.5a1.5 1.5 0 0 1-1.5 1.5H6a1.5 1.5 0 0 1-1.5-1.5V7A1.5 1.5 0 0 1 6 5.5h4.5" /></template>
      <template v-else-if="name === 'finder'"><rect x="3.5" y="4.5" width="17" height="15" rx="3" /><path d="M12 4.5c-1.1 3.5-1.1 7.2 0 15M8.5 14.5c2 1.5 5 1.5 7 0" /><circle class="solid-fill" cx="8.5" cy="9.5" r="1.1" /><circle class="solid-fill" cx="15.5" cy="9.5" r="1.1" /></template>
      <template v-else-if="name === 'eye'"><path d="M2.5 12s3.5-6.5 9.5-6.5 9.5 6.5 9.5 6.5-3.5 6.5-9.5 6.5S2.5 12 2.5 12Z" /><circle class="accent-stroke" cx="12" cy="12" r="2.6" /></template>
      <template v-else-if="name === 'note' || name === 'file-text'"><path d="M6 4.5h9l4 4v11a1 1 0 0 1-1 1H6a1 1 0 0 1-1-1v-14a1 1 0 0 1 1-1Z" /><path d="M14.5 4.5v4.5H19M8.5 13h7m-7 3.5h4.5" /></template>
      <template v-else-if="name === 'calendar'"><rect x="4" y="5.5" width="16" height="14.5" rx="3" /><path d="M8 3.5v3m8-3v3M4 10h16" /></template>
      <template v-else-if="name === 'move'"><path d="M4 14h16v4.5a1.5 1.5 0 0 1-1.5 1.5h-13A1.5 1.5 0 0 1 4 18.5V14Z" /><path d="M4 10.5h5.5M14.5 10.5H20" /><path d="M12 17v-6m-2.5 2.5L12 11l2.5 2.5" /></template>
      <template v-else-if="name === 'more'"><circle cx="6" cy="12" r="1.25" class="solid-fill" /><circle cx="12" cy="12" r="1.25" class="solid-fill" /><circle cx="18" cy="12" r="1.25" class="solid-fill" /></template>
      <template v-else-if="name === 'check'"><path d="m5 12.5 4.5 4.5L19 7.5" /></template>
      <template v-else-if="name === 'lock' || name === 'unlock'"><rect x="5" y="11" width="14" height="9" rx="2.5" /><path :d="name === 'lock' ? 'M8 11V8a4 4 0 0 1 8 0v3' : 'M8 11V8a4 4 0 0 1 7.6-1.7'" /></template>
      <template v-else-if="name === 'video'"><rect x="3" y="7" width="11" height="10" rx="2.5" /><path d="M14 10.5l6-3v9l-6-3" /></template>
      <template v-else-if="name === 'play'"><path d="m8 5.5 11 6.5-11 6.5Z" transform="translate(1.1 0)" /></template>
      <template v-else-if="name === 'music'"><path d="M9.1 17.5V6.8l10-2.3v10.7" /><circle cx="6.8" cy="17.5" r="2.3" /><circle cx="16.8" cy="15.2" r="2.3" /></template>
      <template v-else-if="name === 'archive'"><path d="M7 3.5h7l4 4V19a1.5 1.5 0 0 1-1.5 1.5h-9A1.5 1.5 0 0 1 7 19V3.5Z" /><path d="M14 3.5v4h4M10.5 10h3M11.5 12.5h2M10.5 15h3" /></template>
      <template v-else-if="name === 'globe'"><circle cx="12" cy="12" r="8.5" /><path d="M3.5 12h17M12 3.5c2.4 2.4 3.6 5.2 3.6 8.5s-1.2 6.1-3.6 8.5c-2.4-2.4-3.6-5.2-3.6-8.5S9.6 5.9 12 3.5Z" /></template>
      <template v-else-if="name === 'code'"><path d="m8.5 8-4 4 4 4m7-8 4 4-4 4m-2-10.5-3 13" /></template>
      <template v-else-if="name === 'link' || name === 'relink'"><path d="M10 14a4.2 4.2 0 0 0 6 0l2.5-2.5a4.2 4.2 0 0 0-6-6L11 7M14 10a4.2 4.2 0 0 0-6 0l-2.5 2.5a4.2 4.2 0 0 0 6 6L13 17" /></template>
      <template v-else-if="name === 'alert'"><path d="M12 4 21 19.5H3L12 4ZM12 10v4.2" /><circle class="solid-fill" cx="12" cy="16.8" r="1" /></template>
      <template v-else-if="name === 'save'"><path d="M5.5 4.5h10l3 3V19a1 1 0 0 1-1 1h-11a1 1 0 0 1-1-1V5.5a1 1 0 0 1 1-1Z" /><path d="M8.5 4.5v4.5H16V4.5M8 20v-5h8v5" /></template>
      <template v-else-if="name === 'download'"><path d="M5 16.5h14V19a1.5 1.5 0 0 1-1.5 1.5h-11A1.5 1.5 0 0 1 5 19v-2.5ZM12 4v12.5M9.5 13.5 12 16l2.5-2.5" /></template>
      <template v-else-if="name === 'filter'"><path d="M4 6h16l-6.2 7.2V19l-3.6-1.8v-4L4 6Z" /></template>
      <template v-else-if="name === 'settings'"><path d="M18.2 12L18.1 13.1L20 14.3L19.3 16L17.1 15.6L16.4 16.4L15.6 17.1L16 19.3L14.3 20L13.1 18.1L12 18.2L10.9 18.1L9.7 20L8 19.3L8.4 17.1L7.6 16.4L6.9 15.6L4.7 16L4 14.3L5.9 13.1L5.8 12L5.9 10.9L4 9.7L4.7 8L6.9 8.4L7.6 7.6L8.4 6.9L8 4.7L9.7 4L10.9 5.9L12 5.8L13.1 5.9L14.3 4L16 4.7L15.6 6.9L16.4 7.6L17.1 8.4L19.3 8L20 9.7L18.1 10.9Z" /><circle cx="12" cy="12" r="3" /></template>
      <template v-else-if="name === 'tree'"><circle cx="12" cy="5" r="2" /><circle cx="6" cy="12" r="2" /><circle cx="18" cy="12" r="2" /><path d="M12 7v3M6 14v4h12v-4M12 10v8" /></template>
      <template v-else-if="name === 'gallery'"><rect x="3.5" y="4.5" width="17" height="15" rx="3" /><circle class="accent-stroke" cx="8.5" cy="9.5" r="1.5" /><path d="m4.5 17 5-5 3.5 3 3-4 4 5" /></template>
      <template v-else-if="name === 'pause'"><path d="M8 5v14m8-14v14" /></template>
      <template v-else-if="name === 'model'"><circle cx="12" cy="5" r="2.5" /><circle cx="5" cy="18" r="2.5" /><circle cx="19" cy="18" r="2.5" /><path d="m10.6 7.2-4 8.3M13.4 7.2l4 8.3M7.5 18h9" /></template>
      <template v-else-if="name === 'palette'"><path d="M12 3.5a8.5 8.5 0 1 0 0 17h1.5a2 2 0 0 0 1-3.7 1.5 1.5 0 0 1 .8-2.8H18a2.5 2.5 0 0 0 2.5-2.5A8.5 8.5 0 0 0 12 3.5Z" /><circle class="accent-fill" cx="7.5" cy="10" r="1" /><circle class="solid-fill" cx="11" cy="7.5" r="1" /><circle class="solid-fill" cx="15.5" cy="8.5" r="1" /></template>
      <template v-else-if="name === 'view-masonry'"><rect x="3.5" y="4" width="7" height="10" rx="1.5" /><rect x="13.5" y="4" width="7" height="6.5" rx="1.5" /><rect x="3.5" y="16.5" width="7" height="4" rx="1.5" /><rect x="13.5" y="13" width="7" height="7.5" rx="1.5" /></template>
      <template v-else-if="name === 'view-grid'"><rect x="4" y="4" width="6.5" height="6.5" rx="1.5" /><rect x="13.5" y="4" width="6.5" height="6.5" rx="1.5" /><rect x="4" y="13.5" width="6.5" height="6.5" rx="1.5" /><rect x="13.5" y="13.5" width="6.5" height="6.5" rx="1.5" /></template>
      <template v-else-if="name === 'view-justified'"><rect x="3.5" y="4.5" width="9.5" height="6.5" rx="1.5" /><rect x="15.5" y="4.5" width="5" height="6.5" rx="1.5" /><rect x="3.5" y="13.5" width="5" height="6" rx="1.5" /><rect x="11" y="13.5" width="9.5" height="6" rx="1.5" /></template>
      <template v-else-if="name === 'view-list'"><path d="M8.5 6.5h12m-12 5.5h12m-12 5.5h12" /><circle cx="4.8" cy="6.5" r="1.1" class="solid-fill" /><circle cx="4.8" cy="12" r="1.1" class="solid-fill" /><circle cx="4.8" cy="17.5" r="1.1" class="solid-fill" /></template>
      <template v-else-if="name === 'sliders'"><path d="M4 7.5h7m4 0h5M4 16.5h3m4 0h9" /><circle cx="13" cy="7.5" r="2" /><circle cx="9" cy="16.5" r="2" /></template>
      <template v-else-if="name === 'sort'"><path d="M7 4.5v15m0 0-3.5-3.5M7 19.5l3.5-3.5M13 6.5h7m-7 5.5h5m-5 5.5h3" /></template>
      <template v-else-if="name === 'swatch'"><rect x="3.5" y="3.5" width="17" height="17" rx="3.5" /><path d="M3.5 12h17M12 3.5v17" /><circle class="accent-fill" cx="7.7" cy="7.7" r="1.4" /><circle cx="16.2" cy="16.2" r="1.4" class="solid-fill" /></template>
      <template v-else-if="name === 'panel-left'"><rect x="3.5" y="4.5" width="17" height="15" rx="3" /><path d="M9.5 4.5v15" /></template>
      <template v-else-if="name === 'clock'"><circle cx="12" cy="12" r="8.5" /><path d="M12 7.5v4.5l3 2" /></template>
      <template v-else-if="name === 'doc'"><path d="M7 3.5h7l4 4V19a1.5 1.5 0 0 1-1.5 1.5h-9A1.5 1.5 0 0 1 7 19V3.5Z" /><path d="M14 3.5v4h4M9.5 12h5m-5 3.5h5" /></template>
      <template v-else-if="name === 'sheet'"><rect x="6" y="3.5" width="12" height="17" rx="1.5" /><path d="M6 7.5h12M6 12h12M6 16h12M10 7.5v13M14 7.5v13" /></template>
      <template v-else-if="name === 'slides'"><rect x="3.5" y="5" width="17" height="11" rx="2" /><path d="M9 12.5 12 9l3 3.5M12 16v4M9 20.5h6" /></template>
      <template v-else-if="name === 'pdf'"><path d="M7 3.5h7l4 4V19a1.5 1.5 0 0 1-1.5 1.5h-9A1.5 1.5 0 0 1 7 19V3.5Z" /><path d="M14 3.5v4h4M13.5 11h2.5M13.5 13h2.5" /><rect x="9" y="10" width="3" height="3" rx="0.5" /></template>
      <template v-else-if="name === 'book'"><path d="M6 3.5h13v17H6zM9.5 3.5v17M12.5 9h4M12.5 12.5h4" /></template>
    </svg>
  </span>
</template>
<style scoped>
.icon-frame { flex: 0 0 auto; display: inline-flex; align-items: center; justify-content: center; }
.icon-glyph { flex: 0 0 auto; display: block; }
.accent-fill, .solid-fill { fill: currentColor; stroke: none; } .accent-stroke { stroke: currentColor; }
</style>
