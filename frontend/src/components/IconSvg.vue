<script setup lang="ts">
defineProps<{
  name:
    | 'logo'
    | 'all'
    | 'bookmark'
    | 'untagged'
    | 'folder'
    | 'folder-open'
    | 'inbox'
    | 'chevron-right'
    | 'chevron-down'
    | 'plus'
    | 'search'
    | 'refresh'
    | 'panel-right'
    | 'spark'
    | 'tag'
    | 'trash'
    | 'undo'
    | 'close'
    | 'copy'
    | 'external'
    | 'finder'
    | 'eye'
    | 'note'
    | 'calendar'
    | 'move'
    | 'more'
    | 'check'
    | 'lock'
    | 'unlock'
    | 'file-text'
    | 'video'
    | 'music'
    | 'code'
    | 'link'
    | 'alert'
    | 'save'
    | 'filter'
  size?: number
}>()
</script>

<template>
  <svg
    class="icon-svg"
    :width="size ?? 15"
    :height="size ?? 15"
    viewBox="0 0 24 24"
    fill="none"
    stroke="currentColor"
    stroke-width="1.75"
    stroke-linecap="round"
    stroke-linejoin="round"
    aria-hidden="true"
  >
    <template v-if="name === 'logo'">
      <rect x="3.5" y="4.5" width="17" height="15" rx="3.5" />
      <path d="M3.5 9.5h17" />
      <circle cx="8" cy="14.5" r="1.6" fill="currentColor" stroke="none" />
      <path d="M12.5 14.5h4.5" />
    </template>
    <template v-else-if="name === 'all'">
      <rect x="3.5" y="3.5" width="7" height="7" rx="1.6" />
      <rect x="13.5" y="3.5" width="7" height="7" rx="1.6" />
      <rect x="3.5" y="13.5" width="7" height="7" rx="1.6" />
      <rect x="13.5" y="13.5" width="7" height="7" rx="1.6" />
    </template>
    <template v-else-if="name === 'bookmark'">
      <path d="M6 4.5h12a1 1 0 0 1 1 1v14.8l-7-4.2-7 4.2V5.5a1 1 0 0 1 1-1Z" />
    </template>
    <template v-else-if="name === 'untagged'">
      <path d="M4.5 12.5V5.8A1.3 1.3 0 0 1 5.8 4.5h6.7l7 7-7 7-8-6Z" />
      <circle cx="8.5" cy="8.5" r="1.2" fill="currentColor" stroke="none" />
    </template>
    <template v-else-if="name === 'folder'">
      <path d="M3.5 6.8A1.8 1.8 0 0 1 5.3 5h4.3l2 2.2h7.1a1.8 1.8 0 0 1 1.8 1.8v8.2a1.8 1.8 0 0 1-1.8 1.8H5.3a1.8 1.8 0 0 1-1.8-1.8V6.8Z" />
    </template>
    <template v-else-if="name === 'folder-open'">
      <path d="M3.5 7A1.8 1.8 0 0 1 5.3 5.2h4l1.8 2h7.4a1.5 1.5 0 0 1 1.5 1.5v1.8H5.3L3.5 17V7Z" />
      <path d="M3.5 17.2 5.4 10.5h15.1l-1.9 7a1.5 1.5 0 0 1-1.4 1.1H5a1.5 1.5 0 0 1-1.5-1.4Z" />
    </template>
    <template v-else-if="name === 'inbox'">
      <path d="M4 13.5 6.3 5.5h11.4l2.3 8v5a1.5 1.5 0 0 1-1.5 1.5h-13A1.5 1.5 0 0 1 4 18.5v-5Z" />
      <path d="M4 13.5h4.5l1.5 2.2h4l1.5-2.2H20" />
    </template>
    <template v-else-if="name === 'chevron-right'">
      <path d="m9.5 6.5 5.5 5.5-5.5 5.5" />
    </template>
    <template v-else-if="name === 'chevron-down'">
      <path d="m6.5 9.5 5.5 5.5 5.5-5.5" />
    </template>
    <template v-else-if="name === 'plus'">
      <path d="M12 5v14M5 12h14" />
    </template>
    <template v-else-if="name === 'search'">
      <circle cx="11" cy="11" r="6.5" />
      <path d="m16 16 4 4" />
    </template>
    <template v-else-if="name === 'refresh'">
      <path d="M20 11a8 8 0 1 0 2 5.3" />
      <path d="M20 4.5v6.5h-6.5" />
    </template>
    <template v-else-if="name === 'panel-right'">
      <rect x="3.5" y="4.5" width="17" height="15" rx="2.5" />
      <path d="M14.5 4.5v15" />
    </template>
    <template v-else-if="name === 'spark'">
      <path d="m12 3 2.2 6.2L20.5 12l-6.3 2.8L12 21l-2.2-6.2L3.5 12l6.3-2.8L12 3Z" />
    </template>
    <template v-else-if="name === 'tag'">
      <path d="M4 11.8V5.5A1.5 1.5 0 0 1 5.5 4h6.3l7.7 7.7a1.5 1.5 0 0 1 0 2.1l-5.7 5.7a1.5 1.5 0 0 1-2.1 0L4 11.8Z" />
      <circle cx="8.3" cy="8.3" r="1.2" fill="currentColor" stroke="none" />
    </template>
    <template v-else-if="name === 'trash'">
      <path d="M4.5 7h15" />
      <path d="M9.5 4.5h5" />
      <path d="M6.8 7 7.6 19a1.5 1.5 0 0 0 1.5 1.4h5.8a1.5 1.5 0 0 0 1.5-1.4L17.2 7" />
    </template>
    <template v-else-if="name === 'undo'">
      <path d="M8 7 4 11l4 4" />
      <path d="M4.5 11h9a5.5 5.5 0 1 1 0 11H11" />
    </template>
    <template v-else-if="name === 'close'">
      <path d="m6.5 6.5 11 11M17.5 6.5l-11 11" />
    </template>
    <template v-else-if="name === 'copy'">
      <rect x="9" y="9" width="11" height="11" rx="2" />
      <path d="M5 15H4.8A1.8 1.8 0 0 1 3 13.2V4.8A1.8 1.8 0 0 1 4.8 3h8.4A1.8 1.8 0 0 1 15 4.8V5" />
    </template>
    <template v-else-if="name === 'external'">
      <path d="M14 4.5h5.5V10" />
      <path d="M10.5 13.5 19.5 4.5" />
      <path d="M18.5 13.5v4.5a1.5 1.5 0 0 1-1.5 1.5H6A1.5 1.5 0 0 1 4.5 18V7A1.5 1.5 0 0 1 6 5.5h4.5" />
    </template>
    <template v-else-if="name === 'finder'">
      <rect x="3.5" y="4.5" width="17" height="15" rx="3" />
      <path d="M12 4.5c-1.1 3.5-1.1 7.2 0 15" />
      <path d="M8.5 14.5c2 1.5 5 1.5 7 0" />
    </template>
    <template v-else-if="name === 'eye'">
      <path d="M2.5 12s3.5-6.5 9.5-6.5S21.5 12 21.5 12s-3.5 6.5-9.5 6.5S2.5 12 2.5 12Z" />
      <circle cx="12" cy="12" r="2.6" />
    </template>
    <template v-else-if="name === 'note'">
      <path d="M6 4.5h9l4 4v11a1 1 0 0 1-1 1H6a1 1 0 0 1-1-1v-14a1 1 0 0 1 1-1Z" />
      <path d="M14.5 4.5v4.5H19" />
      <path d="M8.5 13h7M8.5 16.5h4.5" />
    </template>
    <template v-else-if="name === 'calendar'">
      <rect x="4" y="5.5" width="16" height="14.5" rx="2" />
      <path d="M8 3.5v3M16 3.5v3M4 10h16" />
    </template>
    <template v-else-if="name === 'move'">
      <path d="M3.5 7A1.5 1.5 0 0 1 5 5.5h4l1.8 2h8.2A1.5 1.5 0 0 1 20.5 9v9a1.5 1.5 0 0 1-1.5 1.5H5A1.5 1.5 0 0 1 3.5 18V7Z" />
      <path d="M12 11v5M9.5 13.5 12 11l2.5 2.5" />
    </template>
    <template v-else-if="name === 'more'">
      <circle cx="6" cy="12" r="1.4" fill="currentColor" stroke="none" />
      <circle cx="12" cy="12" r="1.4" fill="currentColor" stroke="none" />
      <circle cx="18" cy="12" r="1.4" fill="currentColor" stroke="none" />
    </template>
    <template v-else-if="name === 'check'">
      <path d="m5 12.5 4.5 4.5L19 7.5" />
    </template>
    <template v-else-if="name === 'lock'">
      <rect x="5" y="11" width="14" height="9" rx="2" />
      <path d="M8 11V8a4 4 0 0 1 8 0v3" />
    </template>
    <template v-else-if="name === 'unlock'">
      <rect x="5" y="11" width="14" height="9" rx="2" />
      <path d="M8 11V8a4 4 0 0 1 7.6-1.7" />
    </template>
    <template v-else-if="name === 'file-text'">
      <path d="M6 3.5h8.5l4.5 4.5v12a1 1 0 0 1-1 1H6a1 1 0 0 1-1-1v-15.5a1 1 0 0 1 1-1Z" />
      <path d="M14 3.5v5h5M8.5 12.5h7M8.5 16h5" />
    </template>
    <template v-else-if="name === 'video'">
      <rect x="3.5" y="6" width="13" height="12" rx="2" />
      <path d="m16.5 10.5 4-2.5v8l-4-2.5v-3Z" />
    </template>
    <template v-else-if="name === 'music'">
      <path d="M9 17.5V6.8l10-2.3v10.7" />
      <circle cx="6.8" cy="17.5" r="2.3" />
      <circle cx="16.8" cy="15.2" r="2.3" />
    </template>
    <template v-else-if="name === 'code'">
      <path d="m8.5 8-4 4 4 4M15.5 8l4 4-4 4M13.5 5.5l-3 13" />
    </template>
    <template v-else-if="name === 'link'">
      <path d="M10 14a4.2 4.2 0 0 0 6 0l2.5-2.5a4.2 4.2 0 0 0-6-6L11 7" />
      <path d="M14 10a4.2 4.2 0 0 0-6 0l-2.5 2.5a4.2 4.2 0 0 0 6 6L13 17" />
    </template>
    <template v-else-if="name === 'alert'">
      <path d="M12 4 21 19.5H3L12 4Z" />
      <path d="M12 10v4.2" />
      <circle cx="12" cy="16.8" r="0.9" fill="currentColor" stroke="none" />
    </template>
    <template v-else-if="name === 'save'">
      <path d="M5 4.5h11.5L19.5 7.5V19a1 1 0 0 1-1 1h-13a1 1 0 0 1-1-1V5.5a1 1 0 0 1 1-1Z" />
      <path d="M8 4.5v5h7.5v-5M8 20v-6h8v6" />
    </template>
    <template v-else-if="name === 'filter'">
      <path d="M4 6h16l-6.2 7.2V19l-3.6-1.8v-4L4 6Z" />
    </template>
  </svg>
</template>

<style scoped>
.icon-svg {
  flex: 0 0 auto;
}
</style>
