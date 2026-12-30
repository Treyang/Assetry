<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import type { ItemSummaryDTO } from '../types/ipc'
import { decodeAudioPeaks } from '../utils/waveform'
import { mediaTime } from '../utils/preview'
const props = defineProps<{ item: ItemSummaryDTO; compact?: boolean }>()
const media = ref<HTMLMediaElement>(), strip = ref<HTMLCanvasElement>(), error = ref(''), peaks = ref<number[]>([]), progress = ref(0)
let sampler: HTMLVideoElement | undefined
function disposeSampler() {
  if (!sampler) return
  sampler.onseeked = sampler.onerror = sampler.onloadedmetadata = null
  sampler.removeAttribute('src')
  sampler.load()
  sampler = undefined
}
function sample() {
  if (!strip.value || sampler) return
  const ctx = strip.value.getContext('2d'), v = document.createElement('video')
  if (!ctx) return
  sampler = v
  let frame = 0
  v.muted = true
  v.playsInline = true
  const seek = () => { v.currentTime = v.duration * (frame+.5)/8 }
  v.onloadedmetadata = () => Number.isFinite(v.duration) && v.duration ? seek() : disposeSampler()
  v.onseeked = () => {
    const scale = Math.max(96/v.videoWidth,72/v.videoHeight)
    ctx.drawImage(v,(v.videoWidth-96/scale)/2,(v.videoHeight-72/scale)/2,96/scale,72/scale,frame*96,0,96,72)
    if (++frame === 8) disposeSampler()
    else seek()
  }
  v.onerror = disposeSampler
  v.src = props.item.mediaUrl
}
function seek(e: MouseEvent) {
  const m = media.value
  if (!m || !Number.isFinite(m.duration)) return
  const box = (e.currentTarget as HTMLElement).getBoundingClientRect()
  m.currentTime = e.detail ? m.duration * Math.max(0, Math.min(1,(e.clientX-box.left)/box.width)) : 0
  if (props.item.kind === 'audio') void m.play().catch(err => error.value = String(err))
}
function update() { const m = media.value; progress.value = m?.duration ? m.currentTime/m.duration : 0 }
function pauseHidden() { if (document.hidden) media.value?.pause() }
function failed() { error.value = '无法播放，请检查文件或使用系统打开' }
onMounted(async () => {
  document.addEventListener('visibilitychange', pauseHidden)
  if (props.item.kind === 'audio' && props.item.sizeBytes < 24<<20) peaks.value = await decodeAudioPeaks(props.item.mediaUrl,48)
})
onBeforeUnmount(() => {
  document.removeEventListener('visibilitychange', pauseHidden)
  media.value?.pause()
  disposeSampler()
})
</script>
<template>
  <div class="player" :class="{compact}">
    <video v-if="item.kind==='video'" ref="media" :src="item.mediaUrl" :poster="item.thumbUrl" controls playsinline preload="metadata" @loadedmetadata="sample" @timeupdate="update" @error="failed" />
    <button v-if="!error && (item.kind==='video' || peaks.length)" class="timeline" :aria-label="item.kind==='audio'?'点击波形播放':'按画面定位'" @click.stop="seek" @pointerdown.stop @dblclick.stop>
      <canvas v-if="item.kind==='video'" ref="strip" width="768" height="72" />
      <span v-for="(peak,i) in peaks" :key="i" :style="{height: peak*100+'%'}" />
      <i :style="{left:progress*100+'%'}" />
    </button>
    <audio v-if="item.kind==='audio'" ref="media" :controls="!compact || !peaks.length" :src="item.mediaUrl" preload="metadata" aria-label="音频播放器" @timeupdate="update" @error="failed" />
    <small v-if="error">{{ error }}</small>
    <small v-else-if="compact && progress">{{ mediaTime(media?.currentTime || 0) }}</small>
  </div>
</template>
<style scoped>
.player { display: flex; flex-direction: column; gap: 6px; justify-content: center; border-radius: 12px; overflow: hidden; background: var(--ds-background-primary); }
.player.compact { height: 100%; padding: 0 8px; border-radius: 0; background: color-mix(in srgb, var(--ds-background-primary) 92%, transparent); }
audio, video, canvas { width: 100%; display: block; }
audio:not([controls]) { display: none; }
video { max-height: 46vh; background: black; }
.timeline { width: 100%; display: flex; align-items: center; gap: 2px; height: 48px; position: relative; overflow: hidden; }
.timeline span { flex: 1; min-height: 2px; background: var(--ds-foreground-secondary); }
.timeline i { position: absolute; height: 100%; width: 2px; background: var(--ds-accent); }
.timeline:has(canvas) { height: auto; }
</style>
