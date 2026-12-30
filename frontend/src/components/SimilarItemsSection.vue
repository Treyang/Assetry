<script setup lang="ts">
import { computed, defineComponent, h, onBeforeUnmount, ref, watch } from 'vue'
import { assetryClient } from '../api/client'
import type { ItemGroupDTO, ItemSummaryDTO } from '../types/ipc'
import { blurHashToDataUrl, isValidBlurHash } from '../utils/blurhash'
import { useHeldImage } from '../composables/useHeldImage'
import { previewImageUrl } from '../utils/format'
import IconSvg from './IconSvg.vue'

const props = defineProps<{ itemId: string }>()
const emit = defineEmits<{ select: [itemId: string] }>()
const expanded = ref(false), items = ref<ItemGroupDTO[]>([]), loading = ref(false), loaded = ref(false), error = ref('')
let seq = 0, timer = 0, disposed = false

const HeldSimilarImage = defineComponent({
  name: 'HeldSimilarImage',
  props: { cover: { type: Object as () => ItemSummaryDTO, required: true } },
  setup(p) {
    const { displayedSrc, failed, handleError } = useHeldImage(computed(() => previewImageUrl(p.cover)), { fallback: computed(() => p.cover.kind === 'image' ? p.cover.mediaUrl : '') })
    return () => {
      const hash = p.cover.blurhash?.trim(); let ph = ''
      if (hash && isValidBlurHash(hash)) { try { ph = blurHashToDataUrl(hash) } catch {} }
      return h('span', { class: 'similar-image-stack' }, [
        ...(ph ? [h('img', { class: 'similar-blurhash', src: ph, alt: '', 'aria-hidden': 'true', draggable: false })] : []),
        ...(failed.value ? [] : [h('img', { class: 'similar-image', src: displayedSrc.value || undefined, alt: p.cover.title, loading: 'lazy', decoding: 'async', draggable: false, onError: handleError })]),
      ])
    }
  },
})

async function load() {
  if (!props.itemId) return
  const cur = ++seq; loading.value = true; error.value = ''
  try { const g = await assetryClient.getSimilarItems({ itemId: props.itemId, space: 'auto', limit: 6 }); if (!disposed && cur === seq) { items.value = g; loaded.value = true } }
  catch (cause) { if (!disposed && cur === seq) { items.value = []; loaded.value = true; error.value = cause instanceof Error ? cause.message : '相似素材读取失败' } }
  finally { if (cur === seq) loading.value = false }
}
function schedule() {
  window.clearTimeout(timer); seq++; items.value = []; loaded.value = false; loading.value = false; error.value = ''
  if (expanded.value && props.itemId) timer = window.setTimeout(() => void load(), 280)
}
watch(() => props.itemId, schedule, { immediate: true })
watch(expanded, schedule)
onBeforeUnmount(() => { disposed = true; seq++; window.clearTimeout(timer) })
</script>
<template>
  <section class="similar-section" aria-label="相似素材">
    <button type="button" class="similar-heading" :aria-expanded="expanded" aria-controls="similar-items-grid" @click="expanded = !expanded"><IconSvg :name="expanded ? 'chevron-down' : 'chevron-right'" /><span>相似素材</span></button>
    <div v-if="expanded" id="similar-items-grid" class="similar-body">
      <p v-if="loading" class="similar-hint" role="status">正在查找相似素材…</p>
      <p v-else-if="error" class="similar-error" role="alert">{{ error }}</p>
      <p v-else-if="loaded && !items.length" class="similar-hint">暂无相似素材</p>
      <div v-else class="similar-grid"><button v-for="g in items" :key="g.key || g.cover.id" type="button" class="similar-card" :title="g.displayTitle || g.cover.title" @click="emit('select', g.cover.id)"><span class="similar-thumb"><HeldSimilarImage v-if="previewImageUrl(g.cover)" :cover="g.cover" /><IconSvg v-else name="file-text" :size="18" /></span><span>{{ g.displayTitle || g.cover.title || '未命名条目' }}</span></button></div>
    </div>
  </section>
</template>
<style scoped>
.similar-section { display: flex; flex-direction: column; gap: var(--ds-space-lg); }
.similar-heading { display: flex; align-items: center; justify-content: flex-start; gap: var(--ds-space-sm); min-height: 32px; color: var(--ds-foreground-primary); text-align: left; }
.similar-heading > span:not(.icon-svg) { flex: 1; font-size: var(--ds-text-small); font-weight: var(--ds-weight-semibold); }
.similar-body { min-height: 32px; } .similar-grid { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: var(--ds-space-sm); }
.similar-card { min-width: 0; display: flex; flex-direction: column; align-items: stretch; justify-content: flex-start; gap: var(--ds-space-xs); text-align: left; }
.similar-thumb { position: relative; width: 100%; aspect-ratio: 1; display: grid; place-items: center; overflow: hidden; border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-md); background: var(--ds-background-primary); color: var(--ds-accent); transition: border-color var(--ds-duration-fast); }
.similar-card:hover .similar-thumb, .similar-card:focus-visible .similar-thumb { border-color: var(--ds-accent); }
.similar-image-stack, :deep(.similar-image), :deep(.similar-blurhash) { position: absolute; inset: 0; width: 100%; height: 100%; }
:deep(.similar-image) { object-fit: cover; } :deep(.similar-blurhash) { object-fit: cover; filter: blur(8px); transform: scale(1.15); }
.similar-card > span:last-child { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--ds-foreground-secondary); font-size: var(--ds-text-micro); }
.similar-hint, .similar-error { margin: 0; font-size: var(--ds-text-mini); color: var(--ds-foreground-tertiary); } .similar-error { color: var(--ds-danger-foreground); overflow-wrap: anywhere; }
</style>
