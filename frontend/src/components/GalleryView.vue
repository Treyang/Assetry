<script setup lang="ts">
import { ref } from 'vue'
import type { ItemGroupDTO } from '../types/ipc'
import { formatTimeShort, kindDisplayLabel } from '../utils/format'
import IconSvg from './IconSvg.vue'

const props = defineProps<{
  groups: ItemGroupDTO[]
  selectedIds: Set<string>
  primarySelectedId: string | null
  loading: boolean
  connected: boolean
  hasActiveFilters: boolean
  isAssetsHome?: boolean
  totalLibraryCount?: number
}>()

const emit = defineEmits<{
  (e: 'select-item', itemId: string, ev: MouseEvent | KeyboardEvent): void
  (e: 'open-item', itemId: string): void
  (e: 'context-menu', payload: { itemId: string; x: number; y: number }): void
  (e: 'clear-filters'): void
  (e: 'view-all'): void
  (e: 'open-create-note'): void
}>()

const containerRef = ref<HTMLElement | null>(null)

defineExpose({
  getContainerEl(): HTMLElement | null {
    return containerRef.value
  },
  focusItem(itemId: string) {
    const el = containerRef.value?.querySelector<HTMLElement>(`[data-item-id="${itemId}"]`)
    if (el) {
      el.focus()
      el.scrollIntoView({ block: 'nearest', inline: 'nearest' })
    }
  },
})

function coverImageUrl(group: ItemGroupDTO): string {
  return group.cover.thumbUrl || group.cover.mediaUrl || ''
}

function isVisualMedia(group: ItemGroupDTO): boolean {
  const kind = group.cover.kind
  return Boolean(coverImageUrl(group)) && (kind === 'image' || kind === 'video' || group.cover.thumbUrl !== '')
}

function cardAspectRatio(group: ItemGroupDTO): string {
  const ratio = group.cover.aspectRatio
  if (Number.isFinite(ratio) && ratio > 0.35 && ratio < 3.2) {
    return String(ratio)
  }
  if (group.cover.pixelWidth > 0 && group.cover.pixelHeight > 0) {
    const computed = group.cover.pixelWidth / group.cover.pixelHeight
    return String(Math.min(2.4, Math.max(0.55, computed)))
  }
  return '4 / 3'
}

function fileIconName(kind: string) {
  switch (kind) {
    case 'video':
      return 'video'
    case 'audio':
      return 'music'
    case 'code':
      return 'code'
    case 'link':
    case 'web':
      return 'link'
    case 'note':
      return 'note'
    default:
      return 'file-text'
  }
}

function handleContextMenu(group: ItemGroupDTO, ev: MouseEvent) {
  ev.preventDefault()
  emit('context-menu', { itemId: group.cover.id, x: ev.clientX, y: ev.clientY })
}

function handleMenuButton(group: ItemGroupDTO, ev: MouseEvent) {
  const rect = (ev.currentTarget as HTMLElement).getBoundingClientRect()
  emit('context-menu', { itemId: group.cover.id, x: rect.left, y: rect.bottom + 4 })
}

function isSelected(itemId: string): boolean {
  return props.selectedIds.has(itemId)
}

function isRovingFocus(group: ItemGroupDTO, index: number): number {
  if (props.primarySelectedId !== null) {
    return group.cover.id === props.primarySelectedId ? 0 : -1
  }
  return index === 0 ? 0 : -1
}
</script>

<template>
  <div ref="containerRef" class="gallery-scroller scroller" role="grid" aria-label="资产画廊">
    <div v-if="loading && groups.length === 0" class="state-box">
      <p class="state-title">正在读取素材…</p>
    </div>

    <div v-else-if="groups.length === 0" class="state-box">
      <div class="state-orbit">
        <IconSvg :name="connected ? (isAssetsHome ? 'spark' : 'all') : 'alert'" :size="24" />
      </div>
      <p class="state-title">
        {{
          !connected
            ? '未连接到 assetry 桌面端'
            : !hasActiveFilters && isAssetsHome && (totalLibraryCount ?? 0) > 0
              ? '还没有精选资产'
              : '当前视图暂无条目'
        }}
      </p>
      <p class="state-desc">
        {{
          connected
            ? hasActiveFilters
              ? '没有匹配当前筛选条件的内容，可以清空筛选后再看。'
              : isAssetsHome && (totalLibraryCount ?? 0) > 0
                ? `库里已有 ${totalLibraryCount} 项内容，选中任意条目打开「标为资产」即可在此快速汇总。`
                : '直接把图片、文档或链接拖进窗口，或点右上角「记一条」开始沉淀。'
            : '当前处于纯浏览器预览态，请在 assetry 桌面窗口中打开以读写本地多文件夹库。'
        }}
      </p>
      <div class="state-actions">
        <button v-if="hasActiveFilters" type="button" class="btn btn-subtle" @click="emit('clear-filters')">
          清空筛选
        </button>
        <template v-else-if="connected">
          <button
            v-if="isAssetsHome && (totalLibraryCount ?? 0) > 0"
            type="button"
            class="btn btn-primary"
            @click="emit('view-all')"
          >
            <span>查看全部内容</span>
          </button>
          <button type="button" class="btn" :class="isAssetsHome && (totalLibraryCount ?? 0) > 0 ? 'btn-subtle' : 'btn-primary'" @click="emit('open-create-note')">
            <IconSvg name="plus" :size="13" />
            <span>记一条灵感</span>
          </button>
        </template>
      </div>
    </div>

    <div v-else class="masonry-grid">
      <article
        v-for="(group, idx) in groups"
        :key="group.key || group.cover.id"
        class="asset-card"
        :class="{
          'is-selected': isSelected(group.cover.id),
          'is-primary': primarySelectedId === group.cover.id,
          'is-missing': group.cover.missing,
        }"
        :data-item-id="group.cover.id"
        :tabindex="isRovingFocus(group, idx)"
        role="gridcell"
        :aria-selected="isSelected(group.cover.id)"
        @click="emit('select-item', group.cover.id, $event)"
        @dblclick="emit('open-item', group.cover.id)"
        @contextmenu="handleContextMenu(group, $event)"
      >
        <div
          class="card-media"
          :style="isVisualMedia(group) ? { aspectRatio: cardAspectRatio(group) } : undefined"
        >
          <img
            v-if="isVisualMedia(group)"
            :src="coverImageUrl(group)"
            :alt="group.displayTitle || group.cover.title"
            class="media-img"
            loading="lazy"
            decoding="async"
          />
          <div v-else class="doc-placeholder">
            <div class="doc-placeholder-top">
              <IconSvg :name="fileIconName(group.cover.kind)" :size="18" class="doc-icon" />
              <span class="doc-ext">{{ (group.cover.ext || kindDisplayLabel(group.cover.kind)).toUpperCase() }}</span>
            </div>
            <p class="doc-excerpt">{{ group.displayTitle || group.cover.title }}</p>
          </div>

          <!-- 多选高亮角标 -->
          <span v-if="isSelected(group.cover.id)" class="select-check" aria-hidden="true">
            <IconSvg name="check" :size="12" />
          </span>

          <!-- 左上角标记：精选 / 缺失 / 多图组 -->
          <div class="media-badges">
            <span v-if="group.cover.assetTier === 'asset'" class="badge is-asset" title="精选资产">
              ✦
            </span>
            <span v-if="group.memberCount > 1" class="badge">
              {{ group.memberCount }} 项
            </span>
            <span v-if="group.hasVideo || group.cover.kind === 'video'" class="badge">
              视频
            </span>
            <span v-if="group.cover.missing" class="badge is-warn" title="本地文件缺失">
              缺失
            </span>
          </div>

          <!-- 可发现的可见菜单触发按钮（兼顾键盘与右键） -->
          <button
            type="button"
            class="card-menu-btn"
            :aria-label="`更多操作：${group.displayTitle || group.cover.title}`"
            title="更多操作"
            @click.stop="handleMenuButton(group, $event)"
          >
            <IconSvg name="more" :size="14" />
          </button>
        </div>

        <div class="card-body">
          <div class="card-title-row">
            <span class="card-title" :title="group.displayTitle || group.cover.title">
              {{ group.displayTitle || group.cover.title || '未命名条目' }}
            </span>
            <span class="card-kind">{{ kindDisplayLabel(group.cover.kind, group.cover.ext) }}</span>
          </div>

          <div class="card-foot">
            <div v-if="group.tags.length > 0" class="card-tags">
              <span v-for="t in group.tags.slice(0, 2)" :key="t" class="mini-tag">#{{ t }}</span>
              <span v-if="group.tags.length > 2" class="mini-tag is-more">+{{ group.tags.length - 2 }}</span>
            </div>
            <span v-else class="card-time">{{ formatTimeShort(group.cover.updatedAt || group.cover.createdAt) }}</span>

            <span v-if="group.cover.hasPromptMeta" class="prompt-dot" title="含生图 Prompt 元数据">
              Prompt
            </span>
          </div>
        </div>
      </article>
    </div>
  </div>
</template>

<style scoped>
.gallery-scroller {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 18px 20px 56px;
  background: var(--paper);
}

.masonry-grid {
  columns: 4 205px;
  column-gap: 16px;
}

.asset-card {
  display: block;
  width: 100%;
  break-inside: avoid;
  margin: 0 0 18px;
  border-radius: 11px;
  cursor: pointer;
  user-select: none;
  outline-offset: 3px;
}

.card-media {
  position: relative;
  width: 100%;
  border-radius: 10px;
  overflow: hidden;
  background: var(--soft);
  border: 1px solid rgba(41, 41, 35, 0.08);
  transition: transform 180ms var(--ease), box-shadow 180ms var(--ease), border-color 140ms;
}

.asset-card:hover .card-media {
  transform: translateY(-2px);
  box-shadow: 0 8px 20px rgba(41, 41, 35, 0.09);
}

.asset-card.is-selected .card-media {
  border-color: var(--accent);
  box-shadow: 0 0 0 2px var(--accent), 0 8px 20px rgba(200, 90, 50, 0.16);
}

.media-img {
  display: block;
  width: 100%;
  height: 100%;
  object-fit: cover;
  background: var(--soft);
}

.doc-placeholder {
  min-height: 132px;
  padding: 14px;
  background: var(--surface);
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  gap: 10px;
}

.doc-placeholder-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  color: var(--muted);
}

.doc-icon {
  color: var(--accent);
}

.doc-ext {
  font-size: 10.5px;
  font-weight: 600;
  letter-spacing: 0.03em;
  padding: 1px 6px;
  border-radius: 4px;
  background: var(--soft);
  color: var(--ink-secondary);
}

.doc-excerpt {
  margin: 0;
  font-size: 13px;
  line-height: 1.5;
  color: var(--ink);
  display: -webkit-box;
  -webkit-line-clamp: 3;
  -webkit-box-orient: vertical;
  overflow: hidden;
  word-break: break-word;
}

.select-check {
  position: absolute;
  top: 8px;
  right: 8px;
  width: 22px;
  height: 22px;
  border-radius: 50%;
  background: var(--accent);
  color: var(--surface);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  box-shadow: 0 2px 6px rgba(41, 41, 35, 0.25);
  z-index: 2;
}

.media-badges {
  position: absolute;
  top: 8px;
  left: 8px;
  display: flex;
  align-items: center;
  gap: 4px;
  pointer-events: none;
}

.badge {
  height: 20px;
  padding: 0 6px;
  border-radius: 5px;
  background: rgba(41, 41, 35, 0.72);
  color: #f8f5ed;
  font-size: 10.5px;
  font-weight: 540;
  display: inline-flex;
  align-items: center;
  backdrop-filter: blur(4px);
}

.badge.is-asset {
  background: rgba(200, 90, 50, 0.9);
  color: #fcfbf8;
}

.badge.is-warn {
  background: rgba(166, 69, 56, 0.9);
}

.card-menu-btn {
  position: absolute;
  right: 8px;
  bottom: 8px;
  width: 26px;
  height: 26px;
  border-radius: 7px;
  background: rgba(252, 251, 248, 0.9);
  color: var(--ink);
  border: 1px solid rgba(41, 41, 35, 0.12);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  box-shadow: var(--shadow-sm);
  transition: background-color 120ms, transform 120ms;
}

.card-menu-btn:hover {
  background: var(--surface);
  transform: scale(1.05);
}

.card-body {
  padding: 8px 2px 0;
}

.card-title-row {
  display: flex;
  align-items: baseline;
  gap: 8px;
}

.card-title {
  flex: 1;
  min-width: 0;
  font-size: 12.5px;
  font-weight: 520;
  color: var(--ink);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.card-kind {
  font-size: 11px;
  color: var(--light-muted);
  flex-shrink: 0;
}

.card-foot {
  margin-top: 4px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  min-height: 18px;
}

.card-tags {
  display: flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
  overflow: hidden;
}

.mini-tag {
  font-size: 11px;
  color: var(--muted);
  background: var(--soft);
  padding: 0 6px;
  border-radius: 4px;
  line-height: 18px;
  white-space: nowrap;
}

.mini-tag.is-more {
  color: var(--light-muted);
}

.card-time {
  font-size: 11px;
  color: var(--light-muted);
}

.prompt-dot {
  font-size: 10px;
  color: var(--accent);
  background: var(--accent-soft);
  padding: 0 5px;
  line-height: 17px;
  border-radius: 4px;
  font-weight: 560;
  flex-shrink: 0;
}

.state-box {
  min-height: 360px;
  height: 100%;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  text-align: center;
  gap: 10px;
  padding: 24px;
}

.state-orbit {
  width: 56px;
  height: 56px;
  border-radius: 50%;
  border: 1px solid var(--line);
  background: var(--surface);
  color: var(--muted);
  display: grid;
  place-items: center;
}

.state-title {
  margin: 0;
  font-size: 14.5px;
  font-weight: 560;
  color: var(--ink);
}

.state-desc {
  margin: 0;
  max-width: 380px;
  font-size: 12.5px;
  color: var(--muted);
  line-height: 1.6;
}

.state-actions {
  margin-top: 6px;
}
</style>
