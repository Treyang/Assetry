<script setup lang="ts">
import { ref } from 'vue'
import type { ItemGroupDTO } from '../types/ipc'
import { extractDomain, formatTimeShort, PLATFORM_OPTIONS } from '../utils/format'
import IconSvg from './IconSvg.vue'

defineProps<{
  groups: ItemGroupDTO[]
  selectedIds: Set<number>
  primarySelectedId: number | null
  activePlatform: string
  loading: boolean
}>()

const emit = defineEmits<{
  (e: 'update:platform', val: string): void
  (e: 'select-item', itemId: number, ev: MouseEvent | KeyboardEvent): void
  (e: 'open-item', itemId: number): void
  (e: 'context-menu', payload: { itemId: number; x: number; y: number }): void
}>()

const containerRef = ref<HTMLElement | null>(null)

defineExpose({
  getContainerEl(): HTMLElement | null {
    return containerRef.value
  },
  focusItem(itemId: number) {
    const el = containerRef.value?.querySelector<HTMLElement>(`[data-item-id="${itemId}"]`)
    if (el) {
      el.focus()
      el.scrollIntoView({ block: 'nearest' })
    }
  },
})

function coverImageUrl(group: ItemGroupDTO): string {
  return group.cover.thumbUrl || group.cover.mediaUrl || ''
}

function handleContextMenu(group: ItemGroupDTO, ev: MouseEvent) {
  ev.preventDefault()
  emit('context-menu', { itemId: group.cover.id, x: ev.clientX, y: ev.clientY })
}

function handleMenuButton(group: ItemGroupDTO, ev: MouseEvent) {
  const rect = (ev.currentTarget as HTMLElement).getBoundingClientRect()
  emit('context-menu', { itemId: group.cover.id, x: rect.left, y: rect.bottom + 4 })
}
</script>

<template>
  <div ref="containerRef" class="feed-scroller scroller" role="list" aria-label="收藏夹帖子流">
    <div class="feed-inner">
      <!-- 平台轻筛胶囊 -->
      <div class="platform-bar" role="tablist" aria-label="按平台筛选">
        <button
          v-for="opt in PLATFORM_OPTIONS"
          :key="opt.value || 'all'"
          type="button"
          class="platform-pill"
          :class="{ 'is-active': activePlatform === opt.value }"
          role="tab"
          :aria-selected="activePlatform === opt.value"
          @click="emit('update:platform', opt.value)"
        >
          {{ opt.label }}
        </button>
      </div>

      <div v-if="loading && groups.length === 0" class="feed-empty">
        正在读取收藏夹…
      </div>

      <div v-else-if="groups.length === 0" class="feed-empty">
        <IconSvg name="bookmark" :size="24" />
        <p class="empty-title">当前收藏夹暂无帖子</p>
        <p class="empty-sub">通过浏览器扩展收藏网页或同步 X 书签后，会以清爽帖子流呈现于此。</p>
      </div>

      <article
        v-for="(group, idx) in groups"
        :key="group.key || group.cover.id"
        class="post-card"
        :class="{ 'is-selected': selectedIds.has(group.cover.id) }"
        :data-item-id="group.cover.id"
        :tabindex="primarySelectedId === group.cover.id || (primarySelectedId === null && idx === 0) ? 0 : -1"
        role="listitem"
        @click="emit('select-item', group.cover.id, $event)"
        @dblclick="emit('open-item', group.cover.id)"
        @contextmenu="handleContextMenu(group, $event)"
      >
        <div class="post-main">
          <div class="post-meta-top">
            <span v-if="group.cover.sourceUrl" class="post-domain">
              <IconSvg name="link" :size="12" />
              <span>{{ extractDomain(group.cover.sourceUrl) }}</span>
            </span>
            <span class="post-time">{{ formatTimeShort(group.cover.createdAt || group.cover.updatedAt) }}</span>
            <span v-if="group.memberCount > 1" class="post-badge">{{ group.memberCount }} 媒体</span>
            <span v-if="group.hasVideo" class="post-badge">含视频</span>
          </div>

          <h3 class="post-title">{{ group.displayTitle || group.cover.title || '未命名收藏' }}</h3>

          <div class="post-foot">
            <div v-if="group.tags.length > 0" class="post-tags">
              <span v-for="t in group.tags.slice(0, 4)" :key="t" class="post-tag">#{{ t }}</span>
            </div>
            <button
              type="button"
              class="icon-btn post-menu-btn"
              :aria-label="`更多操作：${group.displayTitle || group.cover.title}`"
              @click.stop="handleMenuButton(group, $event)"
            >
              <IconSvg name="more" :size="14" />
            </button>
          </div>
        </div>

        <div v-if="coverImageUrl(group)" class="post-thumb">
          <img
            :src="coverImageUrl(group)"
            :alt="group.displayTitle || group.cover.title"
            loading="lazy"
            decoding="async"
          />
        </div>
      </article>
    </div>
  </div>
</template>

<style scoped>
.feed-scroller {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 18px 20px 56px;
  background: var(--paper);
}

.feed-inner {
  max-width: 720px;
  margin: 0 auto;
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.platform-bar {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
  margin-bottom: 4px;
}

.platform-pill {
  height: 27px;
  padding: 0 11px;
  border-radius: 999px;
  background: var(--surface);
  border: 1px solid var(--line);
  font-size: 12px;
  color: var(--muted);
  transition: background-color 120ms, border-color 120ms, color 120ms;
}

.platform-pill:hover {
  color: var(--ink);
  border-color: #c8c3b8;
}

.platform-pill.is-active {
  background: var(--ink);
  border-color: var(--ink);
  color: var(--surface);
}

.post-card {
  display: flex;
  gap: 16px;
  padding: 15px 16px;
  border-radius: var(--radius-lg);
  background: var(--surface);
  border: 1px solid var(--line);
  cursor: pointer;
  user-select: none;
  transition: border-color 140ms, box-shadow 160ms var(--ease), transform 140ms var(--ease);
}

.post-card:hover {
  border-color: #cac4b7;
  box-shadow: 0 6px 18px rgba(41, 41, 35, 0.06);
}

.post-card.is-selected {
  border-color: var(--accent);
  box-shadow: 0 0 0 2px var(--accent-ring);
}

.post-main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.post-meta-top {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 11.5px;
  color: var(--light-muted);
  flex-wrap: wrap;
}

.post-domain {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  color: var(--muted);
  font-weight: 500;
}

.post-badge {
  font-size: 10.5px;
  background: var(--soft);
  color: var(--ink-secondary);
  padding: 1px 6px;
  border-radius: 4px;
}

.post-title {
  margin: 0;
  font-size: 14px;
  font-weight: 560;
  line-height: 1.5;
  color: var(--ink);
  word-break: break-word;
}

.post-foot {
  margin-top: auto;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.post-tags {
  display: flex;
  align-items: center;
  gap: 5px;
  flex-wrap: wrap;
}

.post-tag {
  font-size: 11px;
  color: var(--muted);
  background: var(--paper);
  border: 1px solid var(--line-subtle);
  padding: 1px 7px;
  border-radius: 999px;
}

.post-menu-btn {
  margin-left: auto;
  width: 26px;
  height: 26px;
}

.post-thumb {
  width: 126px;
  height: 94px;
  flex: 0 0 126px;
  border-radius: 9px;
  overflow: hidden;
  background: var(--soft);
  border: 1px solid var(--line-subtle);
}

.post-thumb img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  display: block;
}

.feed-empty {
  min-height: 300px;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 8px;
  color: var(--muted);
  text-align: center;
}

.empty-title {
  margin: 0;
  font-size: 14px;
  font-weight: 560;
  color: var(--ink);
}

.empty-sub {
  margin: 0;
  max-width: 360px;
  font-size: 12.5px;
  line-height: 1.6;
}
</style>
