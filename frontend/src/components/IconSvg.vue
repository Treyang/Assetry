<script setup lang="ts">
defineProps<{
  name: 'logo' | 'all' | 'bookmark' | 'untagged' | 'folder' | 'folder-open' | 'inbox'
    | 'chevron-right' | 'chevron-down' | 'chevron-left' | 'plus' | 'search' | 'refresh' | 'panel-right'
    | 'spark' | 'tag' | 'trash' | 'undo' | 'close' | 'copy' | 'external' | 'finder'
    | 'eye' | 'note' | 'calendar' | 'move' | 'more' | 'check' | 'lock' | 'unlock'
    | 'file-text' | 'video' | 'music' | 'code' | 'link' | 'alert' | 'save' | 'filter' | 'archive' | 'globe'
    | 'settings' | 'tree' | 'gallery' | 'download' | 'play' | 'pause' | 'model' | 'palette'
    | 'sidebar' | 'folder-plus' | 'relink' | 'grid' | 'arrow-up-right'
    | 'view-masonry' | 'view-grid' | 'view-justified' | 'view-list' | 'sliders' | 'sort' | 'swatch' | 'triage' | 'panel-left'
  size?: number
}>()
</script>

<template>
  <svg class="icon-svg" :class="`icon-${name}`" :width="size ?? 16" :height="size ?? 16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
    <template v-if="name === 'logo'"><rect x="3.5" y="4.5" width="17" height="15" rx="4" /><path d="M3.5 9.5h17" /><circle class="accent-fill" cx="8" cy="14.5" r="1.6" /><path d="M12.5 14.5h4.5" /></template>
    <template v-else-if="name === 'all' || name === 'grid'"><rect x="3.5" y="3.5" width="7" height="7" rx="2" /><rect x="13.5" y="3.5" width="7" height="7" rx="2" /><rect x="3.5" y="13.5" width="7" height="7" rx="2" /><rect class="accent-fill" x="13.5" y="13.5" width="7" height="7" rx="2" /></template>
    <template v-else-if="name === 'bookmark'"><path d="M6 4.5h12a1 1 0 0 1 1 1v14.8l-7-4.2-7 4.2V5.5a1 1 0 0 1 1-1Z" /><path class="accent-stroke" d="m9 9 2 2 4-3" /></template>
    <template v-else-if="name === 'untagged' || name === 'tag'"><path d="M4 11.8V5.5A1.5 1.5 0 0 1 5.5 4h6.3l7.7 7.7a1.5 1.5 0 0 1 0 2.1l-5.7 5.7a1.5 1.5 0 0 1-2.1 0L4 11.8Z" /><circle class="accent-fill" cx="8.3" cy="8.3" r="1.2" /></template>
    <template v-else-if="name === 'folder' || name === 'folder-plus'"><path d="M3.5 6.8A1.8 1.8 0 0 1 5.3 5h4.3l2 2.2h7.1a1.8 1.8 0 0 1 1.8 1.8v8.2a1.8 1.8 0 0 1-1.8 1.8H5.3a1.8 1.8 0 0 1-1.8-1.8V6.8Z" /><path v-if="name === 'folder-plus'" class="accent-stroke" d="M12 10.5v5m-2.5-2.5h5" /></template>
    <template v-else-if="name === 'folder-open'"><path d="M3.5 7A1.8 1.8 0 0 1 5.3 5.2h4l1.8 2h7.4a1.5 1.5 0 0 1 1.5 1.5v1.8H5.3L3.5 17V7Z" /><path d="M3.5 17.2 5.4 10.5h15.1l-1.9 7a1.5 1.5 0 0 1-1.4 1.1H5a1.5 1.5 0 0 1-1.5-1.4Z" /></template>
    <template v-else-if="name === 'inbox'"><path d="M4 13.5 6.3 5.5h11.4l2.3 8v5a1.5 1.5 0 0 1-1.5 1.5h-13A1.5 1.5 0 0 1 4 18.5v-5Z" /><path d="M4 13.5h4.5l1.5 2.2h4l1.5-2.2H20" /></template>
    <template v-else-if="name === 'chevron-right'"><path d="m9.5 6.5 5.5 5.5-5.5 5.5" /></template>
    <template v-else-if="name === 'chevron-down'"><path d="m6.5 9.5 5.5 5.5 5.5-5.5" /></template>
    <template v-else-if="name === 'chevron-left'"><path d="m14.5 6.5-5.5 5.5 5.5 5.5" /></template>
    <template v-else-if="name === 'plus'"><path d="M12 5v14M5 12h14" /></template>
    <template v-else-if="name === 'search'"><g class="search-lens"><circle cx="11" cy="11" r="6.5" /><path d="m16 16 4 4" /></g></template>
    <template v-else-if="name === 'refresh'"><path d="M20 11a8 8 0 1 0 2 5.3" /><path d="M20 4.5v6.5h-6.5" /></template>
    <template v-else-if="name === 'panel-right' || name === 'sidebar'"><rect x="3.5" y="4.5" width="17" height="15" rx="3" /><path d="M14.5 4.5v15" /></template>
    <template v-else-if="name === 'spark'"><path d="m12 3 2.2 6.2 6.3 2.8-6.3 2.8L12 21l-2.2-6.2L3.5 12l6.3-2.8L12 3Z" /></template>
    <template v-else-if="name === 'trash'"><path d="M4.5 7h15M9.5 4.5h5" /><path d="M6.8 7 7.6 19a1.5 1.5 0 0 0 1.5 1.4h5.8a1.5 1.5 0 0 0 1.5-1.4L17.2 7M10 11v5m4-5v5" /></template>
    <template v-else-if="name === 'undo'"><path d="M8 7 4 11l4 4" /><path d="M4.5 11h9a5.5 5.5 0 1 1 0 11H11" /></template>
    <template v-else-if="name === 'close'"><path d="m6.5 6.5 11 11m0-11-11 11" /></template>
    <template v-else-if="name === 'copy'"><rect x="9" y="9" width="11" height="11" rx="2" /><path d="M5 15H4.8A1.8 1.8 0 0 1 3 13.2V4.8A1.8 1.8 0 0 1 4.8 3h8.4A1.8 1.8 0 0 1 15 4.8V5" /></template>
    <template v-else-if="name === 'external' || name === 'arrow-up-right'"><path d="M14 4.5h5.5V10M10.5 13.5l9-9" /><path v-if="name === 'external'" d="M18.5 13.5v4.5a1.5 1.5 0 0 1-1.5 1.5H6a1.5 1.5 0 0 1-1.5-1.5V7A1.5 1.5 0 0 1 6 5.5h4.5" /></template>
    <template v-else-if="name === 'finder'"><rect x="3.5" y="4.5" width="17" height="15" rx="3" /><path d="M12 4.5c-1.1 3.5-1.1 7.2 0 15M8.5 14.5c2 1.5 5 1.5 7 0" /><path class="accent-stroke" d="M8 8v1m8-1v1" /></template>
    <template v-else-if="name === 'eye'"><path d="M2.5 12s3.5-6.5 9.5-6.5 9.5 6.5 9.5 6.5-3.5 6.5-9.5 6.5S2.5 12 2.5 12Z" /><circle class="accent-stroke" cx="12" cy="12" r="2.6" /></template>
    <template v-else-if="name === 'note' || name === 'file-text'"><path d="M6 4.5h9l4 4v11a1 1 0 0 1-1 1H6a1 1 0 0 1-1-1v-14a1 1 0 0 1 1-1Z" /><path d="M14.5 4.5v4.5H19M8.5 13h7m-7 3.5h4.5" /></template>
    <template v-else-if="name === 'calendar'"><rect x="4" y="5.5" width="16" height="14.5" rx="3" /><path d="M8 3.5v3m8-3v3M4 10h16m-10 4h4" /></template>
    <template v-else-if="name === 'move'"><path d="M3.5 7A1.5 1.5 0 0 1 5 5.5h4l1.8 2h8.2a1.5 1.5 0 0 1 1.5 1.5v9A1.5 1.5 0 0 1 19 19.5H5A1.5 1.5 0 0 1 3.5 18V7Z" /><path d="M12 11v5m-2.5-2.5L12 11l2.5 2.5" /></template>
    <template v-else-if="name === 'more'"><circle cx="6" cy="12" r="1.25" class="solid-fill" /><circle cx="12" cy="12" r="1.25" class="solid-fill" /><circle cx="18" cy="12" r="1.25" class="solid-fill" /></template>
    <template v-else-if="name === 'check'"><path d="m5 12.5 4.5 4.5L19 7.5" /></template>
    <template v-else-if="name === 'lock' || name === 'unlock'"><rect x="5" y="11" width="14" height="9" rx="2.5" /><path :d="name === 'lock' ? 'M8 11V8a4 4 0 0 1 8 0v3' : 'M8 11V8a4 4 0 0 1 7.6-1.7'" /></template>
    <template v-else-if="name === 'video' || name === 'play'"><rect x="3.5" y="6" width="13" height="12" rx="3" /><path class="accent-stroke" d="m16.5 10.5 4-2.5v8l-4-2.5M9 9l4 3-4 3V9Z" /></template>
    <template v-else-if="name === 'music'"><path d="M9 17.5V6.8l10-2.3v10.7" /><circle cx="6.8" cy="17.5" r="2.3" /><circle cx="16.8" cy="15.2" r="2.3" /></template>
    <template v-else-if="name === 'archive'"><rect x="3.5" y="4.5" width="17" height="15" rx="2.5" /><path d="M3.5 9h17M12 9v2.5M12 14v2.5" /><path d="M10.2 16.5h3.6" /></template>
    <template v-else-if="name === 'globe'"><circle cx="12" cy="12" r="8.5" /><path d="M3.5 12h17M12 3.5c2.4 2.4 3.6 5.2 3.6 8.5s-1.2 6.1-3.6 8.5c-2.4-2.4-3.6-5.2-3.6-8.5S9.6 5.9 12 3.5Z" /></template>
    <template v-else-if="name === 'code'"><path d="m8.5 8-4 4 4 4m7-8 4 4-4 4m-2-10.5-3 13" /></template>
    <template v-else-if="name === 'link' || name === 'relink'"><path d="M10 14a4.2 4.2 0 0 0 6 0l2.5-2.5a4.2 4.2 0 0 0-6-6L11 7M14 10a4.2 4.2 0 0 0-6 0l-2.5 2.5a4.2 4.2 0 0 0 6 6L13 17" /></template>
    <template v-else-if="name === 'alert'"><path d="M12 4 21 19.5H3L12 4Z" /><path d="M12 10v4.2" /><circle class="solid-fill" cx="12" cy="16.8" r="1" /></template>
    <template v-else-if="name === 'save' || name === 'download'"><path d="M5 4.5h11.5l3 3V19a1 1 0 0 1-1 1h-13a1 1 0 0 1-1-1V5.5a1 1 0 0 1 1-1Z" /><path d="M8 4.5v5h7.5v-5M8 20v-6h8v6" /></template>
    <template v-else-if="name === 'filter'"><path d="M4 6h16l-6.2 7.2V19l-3.6-1.8v-4L4 6Z" /></template>
    <template v-else-if="name === 'settings'"><path d="m9.5 3.5.6 2.1 2 .9 2.2-.4 1.7 1.7-.4 2.2.9 2 2.1.6v2.4l-2.1.6-.9 2 .4 2.2-1.7 1.7-2.2-.4-2 .9-.6 2.1H7.1l-.6-2.1-2-.9-2.2.4-1.7-1.7.4-2.2-.9-2-2.1-.6v-2.4l2.1-.6.9-2L.6 7.8l1.7-1.7 2.2.4 2-.9.6-2.1h2.4Z" transform="translate(1 -1) scale(.92)" /><circle cx="12" cy="12" r="3" /></template>
    <template v-else-if="name === 'tree'"><g class="tree-branches"><path d="M12 21V9m0 5-6-5m6 1 6-5m-6 9 6-2" /><path d="M12 9 9 5m3 4 2-5" /></g><circle class="accent-stroke" cx="5" cy="7" r="2" /><circle class="accent-stroke" cx="18" cy="5" r="2" /><circle cx="19" cy="12" r="2" /><path d="M8 21h8" /></template>
    <template v-else-if="name === 'gallery'"><rect x="3.5" y="4.5" width="17" height="15" rx="3" /><circle class="accent-stroke" cx="8.5" cy="9.5" r="1.5" /><path d="m4.5 17 5-5 3.5 3 3-4 4 5" /></template>
    <template v-else-if="name === 'pause'"><path d="M8 5v14m8-14v14" /></template>
    <template v-else-if="name === 'model'"><circle cx="12" cy="5" r="2.5" /><circle class="accent-stroke" cx="5" cy="18" r="2.5" /><circle class="accent-stroke" cx="19" cy="18" r="2.5" /><path d="m10.8 7.2-4.6 8.6m7-8.6 4.6 8.6M7.5 18h9" /></template>
    <template v-else-if="name === 'palette'"><path d="M12 3.5a8.5 8.5 0 1 0 0 17h1.5a2 2 0 0 0 1-3.7 1.5 1.5 0 0 1 .8-2.8H18a2.5 2.5 0 0 0 2.5-2.5A8.5 8.5 0 0 0 12 3.5Z" /><circle class="accent-fill" cx="7.5" cy="10" r="1" /><circle class="solid-fill" cx="11" cy="7.5" r="1" /><circle class="solid-fill" cx="15.5" cy="8.5" r="1" /></template>
    <template v-else-if="name === 'view-masonry'"><rect x="3.5" y="4" width="7" height="10" rx="1.5" /><rect x="13.5" y="4" width="7" height="6.5" rx="1.5" /><rect x="3.5" y="16.5" width="7" height="4" rx="1.5" /><rect x="13.5" y="13" width="7" height="7.5" rx="1.5" /></template>
    <template v-else-if="name === 'view-grid'"><rect x="4" y="4" width="6.5" height="6.5" rx="1.5" /><rect x="13.5" y="4" width="6.5" height="6.5" rx="1.5" /><rect x="4" y="13.5" width="6.5" height="6.5" rx="1.5" /><rect x="13.5" y="13.5" width="6.5" height="6.5" rx="1.5" /></template>
    <template v-else-if="name === 'view-justified'"><rect x="3.5" y="4.5" width="9.5" height="6.5" rx="1.5" /><rect x="15.5" y="4.5" width="5" height="6.5" rx="1.5" /><rect x="3.5" y="13.5" width="5" height="6" rx="1.5" /><rect x="11" y="13.5" width="9.5" height="6" rx="1.5" /></template>
    <template v-else-if="name === 'view-list'"><path d="M8.5 6.5h12m-12 5.5h12m-12 5.5h12" /><circle cx="4.8" cy="6.5" r="1.1" class="solid-fill" /><circle cx="4.8" cy="12" r="1.1" class="solid-fill" /><circle cx="4.8" cy="17.5" r="1.1" class="solid-fill" /></template>
    <template v-else-if="name === 'sliders'"><path d="M4 7.5h7m4 0h5M4 16.5h3m4 0h9" /><circle cx="13" cy="7.5" r="2" /><circle cx="9" cy="16.5" r="2" /></template>
    <template v-else-if="name === 'sort'"><path d="M7 4.5v15m0 0-3.5-3.5M7 19.5l3.5-3.5M13 6.5h7m-7 5.5h5m-5 5.5h3" /></template>
    <template v-else-if="name === 'swatch'"><rect x="3.5" y="3.5" width="17" height="17" rx="3.5" /><path d="M3.5 12h17M12 3.5v17" /><circle class="accent-fill" cx="7.7" cy="7.7" r="1.4" /><circle cx="16.2" cy="16.2" r="1.4" class="solid-fill" /></template>
    <template v-else-if="name === 'triage'"><rect x="6.5" y="6.5" width="13" height="14" rx="2.5" /><rect x="4" y="4" width="13" height="14" rx="2.5" /><path d="m10.5 12 2 2 4-4" /></template>
    <template v-else-if="name === 'panel-left'"><rect x="3.5" y="4.5" width="17" height="15" rx="3" /><path d="M9.5 4.5v15" /></template>
  </svg>
</template>

<style scoped>
.icon-svg { flex: 0 0 auto; }
.accent-fill { fill: var(--ds-accent); stroke: none; opacity: .78; }
.accent-stroke { stroke: var(--ds-accent); }
.solid-fill { fill: currentColor; stroke: none; }
</style>
