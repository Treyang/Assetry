<script setup lang="ts">
import { computed, defineComponent, h, onBeforeUnmount, ref, watch } from 'vue'
import { assetryClient } from '../api/client'
import type { ItemGroupDTO, ItemSummaryDTO } from '../types/ipc'
import { blurHashToDataUrl, isValidBlurHash } from '../utils/blurhash'
import { useHeldImage } from '../composables/useHeldImage'
import { formatTimeShort, previewImageUrl } from '../utils/format'
import IconSvg from './IconSvg.vue'

const props = defineProps<{ visible: boolean; refreshKey?: string | number }>()
const emit = defineEmits<{ select: [itemId: string]; toast: [message: string] }>()
const items = ref<ItemGroupDTO[]>([]), collapsed = ref(false), loading = ref(false), dismissing = ref(''), initialReveal = ref(false)
let seq = 0, disposed = false, revealTimer = 0, hasRevealed = false
const visibleItems = computed(() => props.visible && !collapsed.value ? items.value.slice(0, 3) : [])

const HeldStripImage = defineComponent({
  name: 'HeldStripImage',
  props: { cover: { type: Object as () => ItemSummaryDTO, required: true } },
  setup(p) {
    const { displayedSrc, failed, handleError } = useHeldImage(computed(() => previewImageUrl(p.cover)), { fallback: computed(() => p.cover.kind === 'image' ? p.cover.mediaUrl : '') })
    return () => {
      const hash = p.cover.blurhash?.trim(); let ph = ''
      if (hash && isValidBlurHash(hash)) { try { ph = blurHashToDataUrl(hash) } catch {} }
      return h('span', { class: 'rediscover-image-stack' }, [
        ...(ph ? [h('img', { class: 'rediscover-blurhash', src: ph, alt: '', 'aria-hidden': 'true', draggable: false })] : []),
        ...(failed.value ? [] : [h('img', { class: 'rediscover-image', src: displayedSrc.value || undefined, alt: p.cover.title, loading: 'lazy', decoding: 'async', draggable: false, onError: handleError })]),
      ])
    }
  },
})

async function load() {
  const cur = ++seq
  if (!props.visible) { items.value = []; loading.value = false; return }
  loading.value = true
  try { const groups = await assetryClient.getRediscover(3); if (!disposed && cur === seq) items.value = groups.slice(0, 3) }
  catch (err) { if (!disposed && cur === seq) { items.value = []; emit('toast', err instanceof Error ? err.message : '每日重温读取失败') } }
  finally { if (cur === seq) loading.value = false }
}
async function dismiss(group: ItemGroupDTO) {
  if (dismissing.value) return
  dismissing.value = group.cover.id
  try {
    await assetryClient.dismissRediscover(group.cover.id); if (disposed) return
    items.value = items.value.filter((i) => i.cover.id !== group.cover.id)
    emit('toast', '已关闭这条重温，文件仍保留在库中')
  } catch (err) { emit('toast', err instanceof Error ? err.message : '关闭重温失败') }
  finally { dismissing.value = '' }
}
watch(() => [props.visible, props.refreshKey] as const, () => void load(), { immediate: true })
watch(() => [props.visible, items.value.length] as const, ([vis, count]) => {
  if (!vis) { initialReveal.value = false; return }
  if (count > 0 && !hasRevealed) { hasRevealed = true; initialReveal.value = true; window.clearTimeout(revealTimer); revealTimer = window.setTimeout(() => { initialReveal.value = false }, 700) }
}, { immediate: true })
onBeforeUnmount(() => { disposed = true; seq++; window.clearTimeout(revealTimer) })
</script>
<template>
  <section v-if="visible && items.length" class="rediscover-strip" aria-labelledby="rediscover-title">
    <header class="rediscover-heading"><button type="button" class="rediscover-toggle" :aria-expanded="!collapsed" aria-controls="rediscover-cards" @click="collapsed = !collapsed"><IconSvg name="refresh" /><span id="rediscover-title">今日重温</span><small v-if="collapsed">{{ items.length }}</small><IconSvg :name="collapsed ? 'chevron-right' : 'chevron-down'" /></button></header>
    <TransitionGroup v-if="!collapsed" id="rediscover-cards" name="rediscover" tag="div" class="rediscover-cards" :class="{ 'ds-stagger': initialReveal }">
      <article v-for="g in visibleItems" :key="g.key || g.cover.id" class="rediscover-card">
        <button type="button" class="rediscover-main" @click="emit('select', g.cover.id)"><span class="rediscover-thumb"><HeldStripImage v-if="previewImageUrl(g.cover)" :cover="g.cover" /><IconSvg v-else name="file-text" /></span><span class="rediscover-copy"><strong>{{ g.displayTitle || g.cover.title || '未命名条目' }}</strong><time :datetime="g.cover.createdAt">{{ formatTimeShort(g.cover.createdAt) }}</time></span></button>
        <button type="button" class="rediscover-dismiss" :disabled="dismissing === g.cover.id" :aria-label="`关闭重温：${g.displayTitle || g.cover.title}`" data-tooltip="关闭重温" @click="dismiss(g)"><IconSvg name="close" /></button>
      </article>
    </TransitionGroup>
    <span v-if="loading" class="sr-only" role="status">正在读取每日重温</span>
  </section>
</template>
<style scoped>
.rediscover-strip { flex-shrink: 0; padding: var(--ds-space-lg) var(--ds-space-xl) var(--ds-space-sm); background: var(--ds-background-primary); }
.rediscover-heading { margin-bottom: var(--ds-space-sm); }
.rediscover-toggle { display: flex; align-items: center; gap: var(--ds-space-sm); min-height: 24px; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); }
.rediscover-toggle > span:not(.icon-svg) { color: var(--ds-foreground-secondary); font-weight: var(--ds-weight-medium); } .rediscover-toggle > small { font-size: var(--ds-text-micro); font-variant-numeric: tabular-nums; }
.rediscover-cards { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: var(--ds-space-md); }
.rediscover-card { position: relative; min-width: 0; display: flex; align-items: center; border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-2xl); background: var(--ds-background-elevated); overflow: hidden; transition: opacity var(--ds-duration-snap) var(--ds-easing-standard), transform var(--ds-duration-snap) var(--ds-easing-standard), border-color var(--ds-duration-fast); }
.rediscover-card:hover, .rediscover-card:focus-within { border-color: var(--ds-border-strong); }
.rediscover-main { flex: 1; min-width: 0; min-height: 64px; display: flex; align-items: center; justify-content: flex-start; gap: var(--ds-space-md); padding: 12px 36px 12px 12px; text-align: left; }
.rediscover-thumb { position: relative; width: 48px; height: 48px; flex-shrink: 0; display: grid; place-items: center; overflow: hidden; border-radius: var(--ds-radius-md); background: var(--ds-surface-primary); color: var(--ds-accent); }
.rediscover-image-stack, :deep(.rediscover-image), :deep(.rediscover-blurhash) { position: absolute; inset: 0; width: 100%; height: 100%; }
:deep(.rediscover-image) { object-fit: cover; } :deep(.rediscover-blurhash) { object-fit: cover; filter: blur(8px); transform: scale(1.15); }
.rediscover-copy { min-width: 0; display: flex; flex-direction: column; gap: var(--ds-space-xs); }
.rediscover-copy strong { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--ds-foreground-primary); font-size: var(--ds-text-body); font-weight: var(--ds-weight-medium); }
.rediscover-copy time { color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); font-variant-numeric: tabular-nums; }
.rediscover-dismiss { position: absolute; top: var(--ds-space-sm); right: var(--ds-space-sm); width: 24px; height: 24px; display: grid; place-items: center; border-radius: var(--ds-radius-md); color: var(--ds-foreground-tertiary); opacity: 0; transition: opacity var(--ds-duration-fast), background-color var(--ds-duration-fast); }
.rediscover-card:hover .rediscover-dismiss, .rediscover-card:focus-within .rediscover-dismiss { opacity: 1; }
.rediscover-dismiss:hover { background: var(--ds-surface-secondary); color: var(--ds-foreground-primary); }
.rediscover-enter-active, .rediscover-leave-active { transition: opacity var(--ds-duration-snap) var(--ds-easing-standard), transform var(--ds-duration-snap) var(--ds-easing-standard); }
.rediscover-enter-from, .rediscover-leave-to { opacity: 0; transform: translateX(-8px) scale(.98); } .rediscover-leave-active { position: absolute; }
@media (hover: none) { .rediscover-dismiss { opacity: 1; } }
@media (prefers-reduced-motion: reduce) { .rediscover-card, .rediscover-enter-active, .rediscover-leave-active { transition: opacity var(--ds-duration-fast); } .rediscover-enter-from, .rediscover-leave-to { transform: none; } }
html[data-motion-paused='true'] :is(.rediscover-enter-active, .rediscover-leave-active) { transition: opacity var(--ds-duration-fast); }
html[data-motion-paused='true'] :is(.rediscover-enter-from, .rediscover-leave-to) { transform: none; }
@media (max-width: 720px) { .rediscover-cards { display: flex; overflow-x: auto; scroll-snap-type: x proximity; padding-bottom: var(--ds-space-xs); } .rediscover-card { flex: 0 0 min(240px, 78vw); scroll-snap-align: start; } }
</style>
