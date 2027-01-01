<script setup lang="ts">
import { ref, watch } from 'vue'
import { assetryClient as api } from '../api/client'
import type { AssetVersionDTO, WorkFile, WorkPoint } from '../types/ipc'
import { readPreview } from '../utils/preview'

const props = defineProps<{ file?: WorkFile; version?: AssetVersionDTO; main?: string; points: WorkPoint[]; editable?: boolean }>()
const emit = defineEmits<{ mark: [point: WorkPoint] }>()
const image = ref(''), text = ref(''), problem = ref('')
watch(() => [props.file, props.version, props.main] as const, async ([file, version, main], _, cleanup) => {
  const controller = new AbortController()
  cleanup(() => controller.abort())
  const signal = controller.signal
  image.value = text.value = problem.value = ''
  try {
    if (version && main) {
      if (version.contentKind === 'image') image.value = version.mediaUrl || ''
      else if (version.contentKind === 'text') {
        const result = await api.readAssetVersionContent({ itemId: main, versionNum: version.versionNum })
        if (!signal.aborted) text.value = result.text
      } else problem.value = '此格式可导出后查看'
    } else if (file) {
      if (file.problem) { problem.value = file.problem; return }
      const item = await api.getItem(file.uid)
      if (signal.aborted) return
      if (item.kind === 'image') image.value = item.mediaUrl + '&work=' + file.hash
      else if (!item.relativePath) text.value = item.note || item.sourceUrl || item.title
      else if (['text','note','code'].includes(item.kind)) {
        const data = await readPreview(item.mediaUrl + '&work=' + file.hash, item.sizeBytes, signal, 2 << 20)
        if (!signal.aborted) text.value = new TextDecoder().decode(data)
      } else problem.value = '此格式可导出后查看'
    }
  } catch (e) { if (!signal.aborted) problem.value = String(e) }
}, { immediate: true })
function point(event: MouseEvent) {
  if (!props.editable) return
  const r = (event.currentTarget as HTMLElement).getBoundingClientRect()
  if (!r.width || !r.height) return
  const ratio = (v: number) => Math.max(0, Math.min(1, v))
  emit('mark', { x: ratio((event.clientX-r.left)/r.width), y: ratio((event.clientY-r.top)/r.height) })
}
</script>
<template>
  <figure>
    <figcaption>{{ version ? 'V' + version.versionNum : file?.name }}</figcaption>
    <div class="surface">
      <span v-if="problem">{{ problem }}</span>
      <div v-else-if="image" class="picture" :class="{ editable }" @click="point">
        <img :key="image" :src="image" :alt="file?.name || '历史版本'" draggable="false" @error="problem='图片无法读取，请重新核对'" />
        <i v-for="(p,i) in points" :key="i" :style="{ left: p.x * 100 + '%', top: p.y * 100 + '%' }" />
      </div>
      <pre v-else class="scroller">{{ text }}</pre>
    </div>
  </figure>
</template>
<style scoped>
figure { margin:0; display:grid; grid-template-rows:auto minmax(0,1fr); min-width:0; min-height:0; gap:8px }
figcaption { overflow:hidden; text-overflow:ellipsis; white-space:nowrap; text-align:center }
.surface { display:grid; place-items:center; grid-template: minmax(0,1fr) / minmax(0,1fr); container-type:size; min-height:0; color:var(--ds-foreground-secondary); background:var(--ds-background-secondary); border-radius:var(--ds-radius-md); overflow:hidden }
.picture { position:relative; line-height:0 }
.editable { cursor:crosshair }
img { display:block; max-width:100cqw; max-height:100cqh; width:auto; height:auto }
i { position:absolute; transform:translate(-50%,-50%); width:28px; height:28px; border:2px solid var(--ds-accent); border-radius:50%; box-shadow:0 0 0 1px var(--ds-background-primary); pointer-events:none }
pre,.surface>span { width:100%; max-height:100%; padding:12px; white-space:pre-wrap; overflow-wrap:anywhere; font:inherit; user-select:text; overflow:auto }
pre { height:100%; margin:0; line-height:1.65; color:var(--ds-foreground-primary) }
</style>
