<script setup lang="ts">
import SlideSurface from './SlideSurface.vue'
import { computed, inject, onMounted, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import type { ItemSummaryDTO } from '../types/ipc'
import type { PDFDocumentLoadingTask, PDFDocumentProxy, RenderTask } from 'pdfjs-dist'
import { extension, readPreview } from '../utils/preview'
import { readPages, type Page, type Cell } from '../utils/documents'
const props = defineProps<{ item: ItemSummaryDTO; compact?: boolean; enlarged?: boolean }>()
const emit = defineEmits<{ enlarge: [] }>()
const ext = extension(props.item.ext)
const pages = shallowRef<Page[]>([]), localIndex = ref(0), query = ref(''), message = ref(''), image = ref('')
const selected = shallowRef<Cell>(), font = ref(16), paper = ref(false), canvas = ref<HTMLCanvasElement>(), body = ref<HTMLElement>()
// 检查器和放大窗口共享同一版本文件的页码，卡面始终从首页开始。
const position = inject<{url:string; index:number} | null>('slidePosition', null)
const shared = !props.compact && ext === 'pptx' ? position : null
const index = computed({
  get: () => shared && shared.url === props.item.mediaUrl && shared.index < pages.value.length
    ? shared.index : localIndex.value,
  set: (value:number) => {
    if (shared) Object.assign(shared, {url:props.item.mediaUrl, index:value})
    else localIndex.value = value
  }
})
const current = computed(() => pages.value[index.value])
const abort = new AbortController()
let pdf: PDFDocumentProxy | undefined, task: PDFDocumentLoadingTask | undefined, render: RenderTask | undefined
let sequence = 0, searchSequence = 0
async function show() {
  const seq = ++sequence
  selected.value = undefined
  message.value = ''
  if (image.value) URL.revokeObjectURL(image.value)
  image.value = current.value?.image ? URL.createObjectURL(current.value.image) : ''
  body.value?.scrollTo(0,0)
  if (!pdf) return
  render?.cancel()
  try {
    const page = await pdf.getPage(index.value+1)
    if (seq !== sequence || !canvas.value) return
    const base = page.getViewport({scale:1})
    const viewport = page.getViewport({scale:(props.compact ? 500 : 1200)/Math.max(base.width,base.height)})
    canvas.value.width = viewport.width
    canvas.value.height = viewport.height
    render = page.render({canvas:canvas.value,viewport})
    await render.promise
    page.cleanup()
  } catch (e) { if (seq === sequence) message.value = String(e) }
}
watch(index,show)
async function find() {
  const q = query.value.trim().toLocaleLowerCase(), seq = ++searchSequence
  if (!q) return
  for (let n=1; n<=pages.value.length; n++) {
    const i = (index.value+n)%pages.value.length, p = pages.value[i]
    if (pdf && !p.text) {
      const page = await pdf.getPage(i+1)
      p.text = (await page.getTextContent()).items.map(v => 'str' in v ? v.str : '').join('')
      if (seq !== searchSequence || abort.signal.aborted) return
    }
    if (p.text.toLocaleLowerCase().includes(q) || p.rows?.some(row => row.some(cell => (cell.value+' '+(cell.formula || '')).toLocaleLowerCase().includes(q)))) {
      message.value = '第 '+(i+1)+' 页有匹配内容'
      index.value = i
      return
    }
  }
  message.value = '没有找到匹配内容'
}
onMounted(async () => {
  try {
    const data = await readPreview(props.item.mediaUrl, props.item.sizeBytes, abort.signal)
    if (ext === 'pdf') {
      const api = await import('pdfjs-dist')
      api.GlobalWorkerOptions.workerSrc = (await import('pdfjs-dist/build/pdf.worker.min.mjs?url')).default
      if (abort.signal.aborted) return
      task = api.getDocument({data, useSystemFonts:true, useWasm:false, maxImageSize: 24000000})
      pdf = await task.promise
      pages.value = Array.from({length:pdf.numPages},(_,i) => ({name:String(i+1),text:''}))
    } else {
      const docs = await readPages(data,ext)
      if (props.compact) {
        const first = docs[0]
        pages.value = first ? [{...first,text:first.text.slice(0,1000),rows:first.rows?.slice(0,12).map(row=>row.slice(0,8))}] : []
      } else pages.value = docs
    }
    if (abort.signal.aborted) return
    if (!pages.value.length) throw Error('文档没有可显示页面')
    await show()
  } catch (e) { if (!abort.signal.aborted) message.value = '预览失败 · '+String(e) }
})
const canEnlarge = computed(() => !!current.value?.slide && !props.compact && !props.enlarged)
function turn(delta: number) {
  index.value = Math.max(0, Math.min(pages.value.length - 1,index.value+delta))
}
defineExpose({turn})
onBeforeUnmount(() => {
  sequence++
  searchSequence++
  abort.abort()
  render?.cancel()
  void task?.destroy()
  if (image.value) URL.revokeObjectURL(image.value)
})
</script>
<template>
  <div class="document" :class="{paper,compact,enlarged,slides:ext==='pptx'}">
    <div v-if="!compact && pages.length" class="tools">
      <button v-if="index" @click="index--">上一页</button>
      <span>{{ index+1 }} / {{ pages.length }}</span>
      <button v-if="index+1<pages.length" @click="index++">下一页</button>
      <input v-model="query" type="search" aria-label="搜索文档" placeholder="搜索" @keydown.enter.stop="find().catch(e => message=String(e))">
      <template v-if="ext==='epub'"><button @click="font=Math.max(12,font-2)">小字</button><button @click="font=Math.min(32,font+2)">大字</button><button @click="paper=!paper">纸色</button></template>
    </div>
    <output v-if="message">{{ message }}</output>
    <output v-if="selected">{{ selected.formula ? '='+selected.formula+(selected.value ? ' · ' : '') : '' }}{{ selected.value }}</output>
    <div ref="body" class="sheet">
      <!-- 鼠标双击放大，键盘与辅助功能按标准按钮激活。 -->
      <button v-if="canEnlarge" class="slide-open" aria-label="放大当前幻灯片"
        @click="$event.detail === 0 && emit('enlarge')" @dblclick="emit('enlarge')" />
      <SlideSurface v-if="current?.slide" :slide="current.slide" />
      <canvas v-else-if="ext==='pdf'" ref="canvas" />
      <template v-else-if="current">
        <img v-if="image" :src="image" alt="" draggable="false">
        <table v-if="current.rows"><caption>{{ current.name }}</caption><tbody>
          <tr v-for="(row,r) in current.rows" :key="r"><td v-for="(cell,k) in row" :key="k" :class="{ chosen: selected === cell }" @click="selected=cell">{{ cell.value || (cell.formula ? '='+cell.formula : '') }}</td></tr>
        </tbody></table>
        <p v-else :style="{fontSize:font+'px'}">{{ current.text }}</p>
      </template>
    </div>
  </div>
</template>
<style scoped>
.document { display: flex; flex-direction: column; overflow: hidden; border-radius: 12px; background: var(--ds-background-primary); }
.sheet { max-height: 52vh; overflow: auto; user-select: text; }
.compact .sheet { height: 100%; max-height: none; overflow: hidden; }
.compact canvas, .compact img { width: 100%; height: 100%; object-fit: cover; object-position: top center; }
.slides .sheet { max-height: none; background: var(--ds-background-secondary); overflow: hidden; }
.slides:not(.compact,.enlarged) .sheet { position: relative; }
.slide-open { position: absolute; inset: 0; z-index: 1; width: 100%; height: 100%; background: transparent; cursor: zoom-in; }
.compact.slides .sheet { display: grid; align-items: center; height: 100%; }
.enlarged { height: 100%; }
.enlarged .sheet { flex: 1; min-height: 0; }
.enlarged .slide { height: 100%; }
.tools { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; padding: 8px; }
input { min-width: 64px; width: 68px; flex: 1; }
canvas, img { display: block; width: 100%; }
p,output { white-space: pre-wrap; overflow-wrap: anywhere; padding: 8px; line-height: 1.7; }
table { border-collapse: collapse; min-width: 100%; }
td { padding: 6px; border: 1px solid var(--ds-border-subtle); white-space: nowrap; }
.chosen { outline: 2px solid var(--ds-accent); outline-offset: -2px; }
.paper { background: #fff4da; color: #312411; }
</style>
