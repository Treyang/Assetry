<script setup lang="ts">
import { defineAsyncComponent, ref, onMounted, onBeforeUnmount } from 'vue'
import type { ItemSummaryDTO } from '../types/ipc'
import { previewFamily, readPreview } from '../utils/preview'
import { modelFrame } from '../utils/modelCards'
import DocumentPreview from './DocumentPreview.vue'
const ModelPreview = defineAsyncComponent(() => import('./ModelPreview.vue'))
const props = defineProps<{item: ItemSummaryDTO}>()
const face = ref<HTMLElement>(), visible = ref(!!modelFrame(props.item.mediaUrl)), excerpt = ref('')
let observer: IntersectionObserver, timer: number
const abort = new AbortController()
onMounted(() => {
  observer = new IntersectionObserver(([entry]) => {
    clearTimeout(timer)
    if (!entry.isIntersecting) { visible.value = false; return }
    timer = window.setTimeout(async () => {
      visible.value = true
      const item = props.item
      if (!previewFamily(item.ext) && !excerpt.value) {
        try {
          const bytes = await readPreview(item.mediaUrl,item.sizeBytes,abort.signal,512<<10)
          excerpt.value = new TextDecoder().decode(bytes.slice(0,1800))
        } catch (e) { if (!abort.signal.aborted) excerpt.value = String(e) }
      }
    },100)
  })
  observer.observe(face.value!)
})
onBeforeUnmount(() => { clearTimeout(timer); abort.abort(); observer?.disconnect() })
</script>
<template>
  <div ref="face" class="face">
    <template v-if="visible">
      <ModelPreview v-if="previewFamily(item.ext)==='model'" :item="item" compact />
      <DocumentPreview v-else-if="previewFamily(item.ext)" :item="item" compact />
      <pre v-else-if="excerpt">{{ excerpt }}</pre>
    </template>
  </div>
</template>
<style scoped>
.face { position: absolute; inset: 0; overflow: hidden; z-index: 1; pointer-events: none; }
.face > * { height: 100%; width: 100%; margin: 0; background: var(--ds-background-primary); }
.face pre { white-space: pre-wrap; overflow-wrap: anywhere; padding: 16px; font-size: var(--ds-text-small); }
.face :deep(table), .face :deep(p) { font-size: var(--ds-text-mini) !important; }
</style>
