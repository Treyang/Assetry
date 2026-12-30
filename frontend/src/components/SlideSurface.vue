<script setup lang="ts">
import { ref, watchEffect } from 'vue'
import { fitSlide } from '../utils/preview'
import type { Slide } from '../utils/slides'
const props = defineProps<{slide: Slide}>()
const frame = ref<HTMLElement>(), surface = ref<HTMLElement>()
watchEffect(cleanup => {
  const host = surface.value, viewport = frame.value, slide = props.slide
  if (!host || !viewport) return
  // WebKit 的 foreignObject 在嵌套定位时会跳过外层缩放。整页在一个普通图层内排版。
  function fit() {
    if (!host || !viewport) return
    const {x,y,scale} = fitSlide(viewport.clientWidth,viewport.clientHeight,slide.width,slide.height)
    host.style.transform = `translate(${x}px,${y}px) scale(${scale})`
  }
  const urls: string[] = [], observer = new ResizeObserver(fit)
  cleanup(() => { observer.disconnect(); host.replaceChildren(); urls.forEach(url => URL.revokeObjectURL(url)) })
  slide.paint(host, urls)
  fit()
  observer.observe(viewport)
})
</script>
<template>
  <div ref="frame" class="slide" :style="{aspectRatio:slide.width+'/'+slide.height}">
    <div ref="surface" class="surface" :style="{width:slide.width+'px',height:slide.height+'px'}" />
  </div>
</template>
<style scoped>
.slide { position: relative; width: 100%; overflow: hidden; }
.surface { position: absolute; inset: 0 auto auto 0; transform-origin: top left; overflow: hidden; color: black; line-height: normal; letter-spacing: normal; text-align: left; font-variant-numeric: normal; color-scheme: light; }
</style>
