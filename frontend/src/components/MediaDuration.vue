<script setup lang="ts">
import { ref, onMounted, onBeforeUnmount } from 'vue'
import { mediaTime } from '../utils/preview'
const props = defineProps<{ url: string }>()
const host = ref<HTMLElement>()
const duration = ref('')
let observer: IntersectionObserver
let probe: HTMLVideoElement | undefined
function release() {
  if (!probe) return
  probe.onloadedmetadata = probe.onerror = null
  probe.removeAttribute('src')
  probe.load()
  probe = undefined
}
onMounted(() => {
  observer = new IntersectionObserver(([entry]) => {
    if (!entry.isIntersecting || duration.value) return release()
    probe = document.createElement('video')
    probe.preload = 'metadata'
    probe.muted = true
    probe.onloadedmetadata = () => { duration.value = mediaTime(probe!.duration); release() }
    probe.onerror = release
    probe.src = props.url
  })
  observer.observe(host.value!)
})
onBeforeUnmount(() => { observer?.disconnect(); release() })
</script>
<template><span ref="host" class="media-time">{{ duration }}</span></template>
<style scoped>
.media-time { position: absolute; bottom: 6px; right: 6px; font-size: var(--ds-text-micro); border-radius: var(--ds-radius-sm); color: white; pointer-events: none; z-index: 3; }
.media-time:not(:empty) { padding: 2px 5px; background: rgb(0 0 0 / 55%); }
</style>
