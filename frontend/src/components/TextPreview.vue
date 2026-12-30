<script setup lang="ts">
import { onMounted, onBeforeUnmount, ref } from 'vue'
import type { ItemSummaryDTO, MarkdownASTDTO, TextFileDTO } from '../types/ipc'
import { assetryClient } from '../api/client'
import { copyToClipboard, isFontExt } from '../utils/format'
import MarkdownPreview from './MarkdownPreview'
const props = defineProps<{item: ItemSummaryDTO; readOnly: boolean}>()
const emit = defineEmits<{edit: [file: TextFileDTO]; navigate: [id: string]}>()
const font = isFontExt(props.item.ext), family = 'assetry-font-'+props.item.id.replace(/[^a-z0-9]/gi,'')
const markdown = /^\.?(md|markdown)$/i.test(props.item.ext)
const file = ref<TextFileDTO>(), text = ref(''), ast = ref<MarkdownASTDTO>(), message = ref('')
const weight = ref('400'), variable = ref(false)
let face: FontFace | undefined, disposed = false
function openUrl(url: string) { window.open(url,'_blank','noopener') }
async function render() {
  if (markdown) ast.value = await assetryClient.renderMarkdown({itemId:props.item.id,content:text.value})
}
onMounted(async () => {
  try {
    if (font) {
      face = new FontFace(family,'url("'+props.item.mediaUrl+'")')
      await face.load()
      if (disposed) return
      document.fonts.add(face)
      text.value = 'Aa 字体试排\n0123456789'
      if (props.item.sizeBytes > 12<<20) return
      const response = await fetch(props.item.mediaUrl)
      const data = new Uint8Array(await response.arrayBuffer())
      variable.value = new TextDecoder('latin1').decode(data.subarray(0,4096)).includes('fvar')
    } else {
      file.value = await assetryClient.readTextFile(props.item.id)
      text.value = file.value.content
      await render()
    }
  } catch (e) { message.value = '预览失败 · '+String(e) }
})
onBeforeUnmount(() => { disposed = true; if (face) document.fonts.delete(face) })
</script>
<template>
  <div class="text-content">
    <template v-if="font">
      <textarea v-model="text" aria-label="字体试排" :style="{fontFamily:family,fontVariationSettings: `'wght' ${weight}`}" />
      <select v-if="variable" v-model="weight" aria-label="字重"><option v-for="n in 9" :key="n">{{ n*100 }}</option></select>
      <button @click="copyToClipboard(text).then(ok => message=ok?'已复制':'复制失败').catch(e => message=String(e))">复制字符</button>
    </template>
    <template v-else-if="file">
      <MarkdownPreview v-if="ast" :ast="ast" :loading="false" error="" @navigate-item="emit('navigate',$event)" @open-external="openUrl" />
      <pre v-else>{{ text }}</pre>
      <button v-if="markdown && !readOnly" @click="emit('edit',file)">编辑</button>
    </template>
    <output>{{ message }}</output>
  </div>
</template>
<style scoped>
.text-content { max-height: 50vh; padding: 12px; border-radius: 12px; background: var(--ds-background-primary); overflow: auto; user-select: text; }
textarea { width: 100%; min-height: 180px; resize: vertical; }
textarea[aria-label="字体试排"] { font-size: 32px; }
pre { white-space: pre-wrap; overflow-wrap: anywhere; }
button { padding: 6px; color: var(--ds-accent-foreground); }
</style>
