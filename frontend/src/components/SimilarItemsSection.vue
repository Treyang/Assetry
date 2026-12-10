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
const expanded = ref(false)
const items = ref<ItemGroupDTO[]>([])
const loading = ref(false)
const loaded = ref(false)
const error = ref('')
let seq = 0
let timer = 0
let disposed = false

const HeldSimilarImage = defineComponent({
  name: 'HeldSimilarImage',
  props: { cover: { type: Object as () => ItemSummaryDTO, required: true } },
  setup(imageProps) {
    const source = computed(() => previewImageUrl(imageProps.cover))
    // 不用依赖注入或 DOM 副作用；与检查器图片保持同一暂留策略。
    const fallback = computed(() => imageProps.cover.kind === 'image' ? imageProps.cover.mediaUrl : '')
    const { displayedSrc, failed } = useHeldImage(source, { fallback })
    return () => {
      const hash = imageProps.cover.blurhash?.trim()
      let placeholder = ''
      if (hash && isValidBlurHash(hash)) { try { placeholder = blurHashToDataUrl(hash) } catch { placeholder = '' } }
      return h('span', { class: 'similar-image-stack' }, [
        ...(placeholder ? [h('img', { class: 'similar-blurhash', src: placeholder, alt: '', 'aria-hidden': 'true' })] : []),
        ...(failed.value ? [] : [h('img', { class: 'similar-image', src: displayedSrc.value || undefined, alt: imageProps.cover.title, loading: 'lazy', decoding: 'async' })]),
      ])
    }
  },
})

async function load() {
  if (!props.itemId) return
  const currentSeq = ++seq
  loading.value = true
  error.value = ''
  try {
    const groups = await assetryClient.getSimilarItems({ itemId: props.itemId, space: 'auto', limit: 6 })
    if (!disposed && currentSeq === seq) { items.value = groups; loaded.value = true }
  } catch (cause) {
    if (!disposed && currentSeq === seq) {
      items.value = []
      loaded.value = true
      error.value = cause instanceof Error ? cause.message : '相似素材读取失败'
    }
  } finally { if (currentSeq === seq) loading.value = false }
}

function schedule() {
  window.clearTimeout(timer)
  seq++
  items.value = []
  loaded.value = false
  loading.value = false
  error.value = ''
  if (expanded.value && props.itemId) timer = window.setTimeout(() => void load(), 280)
}

watch(() => props.itemId, schedule, { immediate: true })
watch(expanded, schedule)
onBeforeUnmount(() => { disposed = true; seq++; window.clearTimeout(timer) })
</script>

<template>
  <section class="similar-section" aria-label="相似素材">
    <button type="button" class="similar-heading" :aria-expanded="expanded" aria-controls="similar-items-grid" @click="expanded = !expanded"><IconSvg :name="expanded ? 'chevron-down' : 'chevron-right'" :size="12" /><span>相似素材</span><small>{{ expanded ? '文本与图片语义' : '展开发现关联' }}</small></button>
    <div v-if="expanded" id="similar-items-grid" class="similar-body">
      <p v-if="loading" class="similar-hint" role="status">正在查找相似素材…</p>
      <p v-else-if="error" class="similar-error" role="alert">{{ error }}</p>
      <p v-else-if="loaded && !items.length" class="similar-hint">暂无相似素材</p>
      <div v-else class="similar-grid">
        <button v-for="group in items" :key="group.key || group.cover.id" type="button" class="similar-card" :title="group.displayTitle || group.cover.title" @click="emit('select', group.cover.id)">
          <span class="similar-thumb"><HeldSimilarImage v-if="previewImageUrl(group.cover)" :cover="group.cover" /><IconSvg v-else name="file-text" :size="18" /></span>
          <span>{{ group.displayTitle || group.cover.title || '未命名条目' }}</span>
        </button>
      </div>
    </div>
  </section>
</template>

<style scoped>
.similar-section { display: flex; flex-direction: column; gap: var(--ds-space-lg); }
.similar-heading { display: flex; align-items: center; gap: var(--ds-space-sm); min-height: 28px; color: var(--ds-foreground-secondary); text-align: left; }
.similar-heading > span { flex: 1; font-size: var(--ds-text-small); font-weight: var(--ds-weight-medium); }
.similar-heading > small { color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); }
.similar-body { min-height: 32px; }
.similar-grid { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: var(--ds-space-md); }
.similar-card { min-width: 0; display: flex; flex-direction: column; gap: var(--ds-space-xs); text-align: left; }
.similar-thumb { position: relative; width: 100%; aspect-ratio: 1; display: grid; place-items: center; overflow: hidden; border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-md); background: var(--ds-surface-primary); color: var(--ds-accent); transition: border-color var(--ds-duration-fast), box-shadow var(--ds-duration-fast); }
.similar-card:hover .similar-thumb, .similar-card:focus-visible .similar-thumb { border-color: var(--ds-accent); box-shadow: var(--ds-shadow-raised); }
.similar-image-stack, :deep(.similar-image), :deep(.similar-blurhash) { position: absolute; inset: 0; width: 100%; height: 100%; }
:deep(.similar-image) { object-fit: cover; }
:deep(.similar-blurhash) { object-fit: cover; filter: blur(8px); transform: scale(1.15); }
.similar-card > span:last-child { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--ds-foreground-secondary); font-size: var(--ds-text-micro); }
.similar-hint, .similar-error { margin: 0; font-size: var(--ds-text-mini); color: var(--ds-foreground-tertiary); }
.similar-error { color: var(--ds-danger-foreground); overflow-wrap: anywhere; }
</style>
