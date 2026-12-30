<script setup lang="ts">
import { ref, onMounted, onBeforeUnmount } from 'vue'
import type { ItemSummaryDTO } from '../types/ipc'
import { pairedURL } from '../utils/preview'
const props = defineProps<{ item: ItemSummaryDTO; compact?: boolean }>()
const emit = defineEmits<{ open: [] }>()
const image = ref(''), video = ref(''), info = ref<string[]>([]), error = ref('')
const bars = ref<number[]>([]), scale = ref(1)
const abort = new AbortController()
function histogram(e: Event) {
  if (props.compact) return
  const canvas = document.createElement('canvas')
  canvas.width = 256
  canvas.height = 180
  const ctx = canvas.getContext('2d')
  if (!ctx) return
  ctx.drawImage(e.target as HTMLImageElement,0,0,256,180)
  const rgb = ctx.getImageData(0,0,256,180).data
  const counts = new Array<number>(64).fill(0)
  for (let i=0;i<rgb.length;i+=4) counts[Math.floor((rgb[i]*.2126+rgb[i+1]*.7152+rgb[i+2]*.0722)/4)]++
  const peak = Math.max(...counts)
  bars.value = counts.map(v => v/peak)
}
onMounted(async () => {
  try {
    if (props.item.motionUid) {
      video.value = await pairedURL(props.item,abort.signal)
      if (video.value) return
    }
    const res = await fetch(props.item.mediaUrl+'&preview=photo',{signal:abort.signal})
    if (!res.ok) throw Error('无法解码该图像，请尝试系统打开')
    const data = await res.json()
    image.value = 'data:image/jpeg;base64,'+data.image
    info.value = data.info
  } catch (e) { if (!abort.signal.aborted) error.value = String(e) }
})
onBeforeUnmount(() => abort.abort())
</script>
<template>
  <div class="photo" :class="{ compact }">
    <video v-if="video" :src="video" :poster="item.thumbUrl" muted playsinline :controls="!compact" :autoplay="compact" :loop="compact" />
    <div v-else class="surface" @dblclick="emit('open')">
      <img v-if="image || item.thumbUrl" :src="image || item.thumbUrl" alt="" draggable="false" :style="{width:scale*100+'%'}" @load="image && histogram($event)" @wheel="e => { if(!compact){e.preventDefault();scale=Math.max(1,Math.min(6,scale-e.deltaY*.01))} }">
    </div>
    <template v-if="!compact">
      <div v-if="bars.length" class="histogram" aria-label="预览亮度直方图"><i v-for="(v,i) in bars" :key="i" :style="{height:v*100+'%'}" /></div>
      <small>{{ error || info.join(' · ') }}</small>
    </template>
  </div>
</template>
<style scoped>
.photo { background: var(--ds-background-secondary); overflow: hidden; }
.photo.compact, .photo.compact .surface { width: 100%; height: 100%; max-height: none; border-radius: 0; }
.photo.compact img, .photo.compact video { width: 100%; height: 100%; object-fit: cover; object-position: center; }
.surface { max-height: 48vh; overflow: auto; border-radius: 12px; }
img,video { width: 100%; display: block; }
.histogram { display: flex; align-items: end; gap: 1px; height: 48px; margin: 8px 0; }
.histogram i { flex: 1; background: var(--ds-foreground-secondary); }
</style>
